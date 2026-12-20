package wallet

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/decred/dcrd/chaincfg/v3"
	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	dcrtypes "github.com/decred/dcrd/rpc/jsonrpc/types/v4"
	"github.com/decred/dcrd/txscript/v4/stdaddr"
	"github.com/decred/dcrd/wire"
	"github.com/rs/zerolog"

	dcrrpc "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/decred/rpc"
)

type mockDCRRPC struct {
	mu          sync.Mutex
	tipHeight   int64
	hashes      map[int64]string
	headers     map[string]*dcrtypes.GetBlockHeaderVerboseResult
	blocks      map[string]*dcrtypes.GetBlockVerboseResult
	txouts      map[string]*dcrtypes.GetTxOutResult
	broadcasts  []string
	broadcastFn func(hexTx string) (string, error)
}

var _ dcrrpc.DCRRPC = (*mockDCRRPC)(nil)

func newMockRPC() *mockDCRRPC {
	return &mockDCRRPC{
		hashes:  make(map[int64]string),
		headers: make(map[string]*dcrtypes.GetBlockHeaderVerboseResult),
		blocks:  make(map[string]*dcrtypes.GetBlockVerboseResult),
		txouts:  make(map[string]*dcrtypes.GetTxOutResult),
	}
}

func (m *mockDCRRPC) addBlock(height int64, hash string, voteBits uint16, txs ...dcrtypes.TxRawResult) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if height > m.tipHeight {
		m.tipHeight = height
	}
	m.hashes[height] = hash
	m.headers[hash] = &dcrtypes.GetBlockHeaderVerboseResult{
		Hash:     hash,
		Height:   uint32(height),
		VoteBits: voteBits,
	}
	m.blocks[hash] = &dcrtypes.GetBlockVerboseResult{
		Hash:     hash,
		Height:   height,
		VoteBits: voteBits,
		RawTx:    txs,
	}
}

func (m *mockDCRRPC) GetBlockCount(_ context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tipHeight, nil
}

func (m *mockDCRRPC) GetBestBlockHash(_ context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hashes[m.tipHeight], nil
}

func (m *mockDCRRPC) GetBlockHash(_ context.Context, height int64) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.hashes[height]
	if !ok {
		return "", errors.New("block height not found")
	}
	return h, nil
}

func (m *mockDCRRPC) GetBlockHeaderVerbose(_ context.Context, hash string) (*dcrtypes.GetBlockHeaderVerboseResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	hdr, ok := m.headers[hash]
	if !ok {
		return nil, errors.New("header not found")
	}
	return hdr, nil
}

func (m *mockDCRRPC) GetBlockVerboseTx(_ context.Context, hash string) (*dcrtypes.GetBlockVerboseResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	blk, ok := m.blocks[hash]
	if !ok {
		return nil, errors.New("block not found")
	}
	return blk, nil
}

func (m *mockDCRRPC) GetBlockVerbose(ctx context.Context, hash string) (*dcrtypes.GetBlockVerboseResult, error) {
	return m.GetBlockVerboseTx(ctx, hash)
}

func (m *mockDCRRPC) GetRawTransactionVerbose(_ context.Context, _ string) (*dcrtypes.TxRawResult, error) {
	return nil, errors.New("not implemented")
}

func (m *mockDCRRPC) GetTxOut(_ context.Context, txid string, vout uint32, _ int8, _ bool) (*dcrtypes.GetTxOutResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.txouts[outpointKey(txid, vout)], nil
}

func (m *mockDCRRPC) GetBlockSubsidy(_ context.Context, _ int64, _ uint16) (*dcrtypes.GetBlockSubsidyResult, error) {
	return &dcrtypes.GetBlockSubsidyResult{Total: 5_0000_0000}, nil
}

func (m *mockDCRRPC) GetRawMempool(_ context.Context) ([]string, error) {
	return nil, nil
}

func (m *mockDCRRPC) SendRawTransaction(_ context.Context, hexTx string, _ bool) (string, error) {
	m.mu.Lock()
	m.broadcasts = append(m.broadcasts, hexTx)
	fn := m.broadcastFn
	m.mu.Unlock()
	if fn != nil {
		return fn(hexTx)
	}
	raw, err := hex.DecodeString(hexTx)
	if err != nil {
		return "", err
	}
	msgTx := wire.NewMsgTx()
	if err := msgTx.Deserialize(strings.NewReader(string(raw))); err != nil {
		return "", err
	}
	return msgTx.TxHash().String(), nil
}

func (m *mockDCRRPC) GetBlockChainInfo(_ context.Context) (*dcrtypes.GetBlockChainInfoResult, error) {
	return &dcrtypes.GetBlockChainInfoResult{Chain: "regnet", Blocks: m.tipHeight}, nil
}

func testKey(seed byte) (*secp256k1.PrivateKey, string, string) {
	var k [32]byte
	for i := range k {
		k[i] = seed + byte(i+1)
	}
	priv := secp256k1.PrivKeyFromBytes(k[:])
	pubAddr, err := stdaddr.NewAddressPubKeyEcdsaSecp256k1V0Raw(priv.PubKey().SerializeCompressed(), chaincfg.RegNetParams())
	if err != nil {
		panic(err)
	}
	pkh := pubAddr.AddressPubKeyHash()
	_, script := pkh.PaymentScript()
	return priv, pkh.String(), hex.EncodeToString(script)
}

func makeVout(addr, scriptHex string, valDCR float64, n uint32) dcrtypes.Vout {
	return dcrtypes.Vout{
		Value: valDCR,
		N:     n,
		ScriptPubKey: dcrtypes.ScriptPubKeyResult{
			Hex:       scriptHex,
			Version:   0,
			Addresses: []string{addr},
		},
	}
}

func TestWalletVoteBitsFilteringAndReorgRescan(t *testing.T) {
	params := chaincfg.RegNetParams()
	priv, addr, scriptHex := testKey(0x11)
	rpc := newMockRPC()

	for h := int64(1); h < params.StakeValidationHeight; h++ {
		rpc.addBlock(h, "h"+string(rune('a'+h%20))+hex.EncodeToString([]byte{byte(h)}), 0x0001)
	}

	txApproved := strings.Repeat("aa", 32)
	txDisapproved := strings.Repeat("bb", 32)

	rpc.addBlock(144, "hash144", 0x0001, dcrtypes.TxRawResult{
		Txid: txApproved,
		Vout: []dcrtypes.Vout{makeVout(addr, scriptHex, 5.0, 0)},
	})
	rpc.txouts[outpointKey(txApproved, 0)] = &dcrtypes.GetTxOutResult{Value: 5.0, Confirmations: 3}

	rpc.addBlock(145, "hash145", 0x0001, dcrtypes.TxRawResult{
		Txid: txDisapproved,
		Vout: []dcrtypes.Vout{makeVout(addr, scriptHex, 9.0, 0)},
	})
	rpc.txouts[outpointKey(txDisapproved, 0)] = &dcrtypes.GetTxOutResult{Value: 9.0, Confirmations: 2}
	rpc.addBlock(146, "hash146", 0x0000)

	w, err := New(Config{
		RPC:     rpc,
		Params:  params,
		PrivKey: priv,
		Logger:  zerolog.Nop(),
	})
	if err != nil {
		t.Fatalf("New wallet: %v", err)
	}

	bal, err := w.GetBalance(context.Background(), "")
	if err != nil {
		t.Fatalf("GetBalance: %v", err)
	}
	if bal != 5_0000_0000 {
		t.Fatalf("balance = %d, want 500000000 (disapproved block 145 must be excluded)", bal)
	}

	// Reorg approving block 145.
	rpc.addBlock(145, "hash145_alt", 0x0001, dcrtypes.TxRawResult{
		Txid: txDisapproved,
		Vout: []dcrtypes.Vout{makeVout(addr, scriptHex, 9.0, 0)},
	})
	rpc.addBlock(146, "hash146_alt", 0x0001)

	balAfterReorg, err := w.GetBalance(context.Background(), "")
	if err != nil {
		t.Fatalf("GetBalance after reorg: %v", err)
	}
	if balAfterReorg != 14_0000_0000 {
		t.Fatalf("balance after reorg = %d, want 1400000000", balAfterReorg)
	}
}

func TestWalletSupports255ByteShieldedZECMemoAndRollback(t *testing.T) {
	params := chaincfg.RegNetParams()
	priv, addr, scriptHex := testKey(0x44)
	_, destAddr, _ := testKey(0x55)
	rpc := newMockRPC()

	tx1 := strings.Repeat("33", 32)
	tx2 := strings.Repeat("44", 32)
	rpc.addBlock(1, "h1", 0x0001,
		dcrtypes.TxRawResult{Txid: tx1, Vout: []dcrtypes.Vout{makeVout(addr, scriptHex, 10.0, 0)}},
		dcrtypes.TxRawResult{Txid: tx2, Vout: []dcrtypes.Vout{makeVout(addr, scriptHex, 8.0, 0)}},
	)
	rpc.txouts[outpointKey(tx1, 0)] = &dcrtypes.GetTxOutResult{Value: 10.0, Confirmations: 5}
	rpc.txouts[outpointKey(tx2, 0)] = &dcrtypes.GetTxOutResult{Value: 8.0, Confirmations: 5}

	w, err := New(Config{
		RPC:          rpc,
		Params:       params,
		PrivKey:      priv,
		MaxMemoBytes: 255,
		Logger:       zerolog.Nop(),
	})
	if err != nil {
		t.Fatalf("New wallet: %v", err)
	}

	// Exact 255-byte Maya memo (fits canonical 1-byte OP_PUSHDATA1 for shielded ZEC Unified Addresses).
	memo255 := "=:ZEC.ZEC:uregtest1" + strings.Repeat("q", 236)
	if len(memo255) != 255 {
		t.Fatalf("test memo len = %d, want 255", len(memo255))
	}
	signed1, err := w.SignTransfer(context.Background(), destAddr, 3_0000_0000, memo255, 0)
	if err != nil {
		t.Fatalf("SignTransfer 255B memo: %v", err)
	}

	// 256-byte memo must be rejected.
	if _, err := w.SignTransfer(context.Background(), destAddr, 1_0000_0000, memo255+"x", 0); err == nil {
		t.Fatal("expected error for 256-byte memo")
	}

	// Sequential transfer uses second unreserved UTXO, and broadcast error rolls it back.
	signed2, err := w.SignTransfer(context.Background(), destAddr, 3_0000_0000, "=:MAYA.CACAO:tmaya1abc", 20_000)
	if err != nil {
		t.Fatalf("SignTransfer 2: %v", err)
	}

	var m1, m2 wire.MsgTx
	if err := m1.Deserialize(strings.NewReader(string(signed1))); err != nil {
		t.Fatalf("deserialize tx1: %v", err)
	}
	if err := m2.Deserialize(strings.NewReader(string(signed2))); err != nil {
		t.Fatalf("deserialize tx2: %v", err)
	}
	if m1.TxIn[0].PreviousOutPoint.Hash == m2.TxIn[0].PreviousOutPoint.Hash {
		t.Fatalf("sequential transfers reused the same input %s", m1.TxIn[0].PreviousOutPoint.Hash)
	}

	rpc.broadcastFn = func(_ string) (string, error) {
		return "", errors.New("RPC error -27: already have transaction")
	}
	txid1, err := w.Broadcast(context.Background(), signed1)
	if err != nil || txid1 != m1.TxHash().String() {
		t.Fatalf("Broadcast already-have failed: txid=%s err=%v", txid1, err)
	}

	rpc.broadcastFn = func(_ string) (string, error) {
		return "", errors.New("temporary network failure")
	}
	if _, err := w.Broadcast(context.Background(), signed2); err == nil {
		t.Fatal("expected broadcast failure")
	}
	if _, err := w.SignTransfer(context.Background(), destAddr, 3_0000_0000, "retry", 0); err != nil {
		t.Fatalf("retry after rollback failed: %v", err)
	}
}
