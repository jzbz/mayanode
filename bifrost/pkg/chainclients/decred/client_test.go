package decred

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blang/semver"
	"github.com/decred/dcrd/chaincfg/chainhash"
	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	dcrjson "github.com/decred/dcrd/dcrjson/v4"
	dcrtypes "github.com/decred/dcrd/rpc/jsonrpc/types/v4"
	"github.com/decred/dcrd/txscript/v4/stdaddr"
	"github.com/decred/dcrd/wire"
	"github.com/rs/zerolog"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	uberatomic "go.uber.org/atomic"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/decred/core"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/decred/rpc"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	mtypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type stubBridge struct {
	mayaclient.MayachainBridge
	mayaHeight int64
	asgards    mtypes.Vaults
	asgardErr  error
	mimirs     map[string]int64
	nodeStatus mtypes.NodeStatus
}

func (b *stubBridge) GetBlockHeight() (int64, error) {
	return b.mayaHeight, nil
}

func (b *stubBridge) GetAsgards() (mtypes.Vaults, error) {
	return b.asgards, b.asgardErr
}

func (b *stubBridge) GetAsgardPubKeys() ([]mayaclient.PubKeyContractAddressPair, error) {
	out := make([]mayaclient.PubKeyContractAddressPair, 0, len(b.asgards))
	for _, v := range b.asgards {
		out = append(out, mayaclient.PubKeyContractAddressPair{PubKey: v.PubKey})
	}
	return out, b.asgardErr
}

func (b *stubBridge) GetMimir(key string) (int64, error) {
	if b.mimirs != nil {
		return b.mimirs[key], nil
	}
	return 0, nil
}

func (b *stubBridge) FetchNodeStatus() (mtypes.NodeStatus, error) {
	return b.nodeStatus, nil
}

func (b *stubBridge) GetMayachainVersion() (semver.Version, error) {
	return semver.MustParse("1.137.0"), nil
}

func (b *stubBridge) PostNetworkFee(height int64, chain common.Chain, transactionSize, transactionRate uint64) (common.TxID, error) {
	return common.BlankTxID, nil
}

type stubRPC struct {
	mu           sync.Mutex
	tip          int64
	hashes       map[int64]string
	headers      map[string]*dcrtypes.GetBlockHeaderVerboseResult
	blocks       map[string]*dcrtypes.GetBlockVerboseResult
	txs          map[string]*dcrtypes.TxRawResult
	txouts       map[string]*dcrtypes.GetTxOutResult
	sendErr      error
	sentHex      []string
	getTxOutCnt  atomic.Int64
	blockHashErr error
}

var _ rpc.DCRRPC = (*stubRPC)(nil)

func newStubRPC() *stubRPC {
	return &stubRPC{
		hashes:  make(map[int64]string),
		headers: make(map[string]*dcrtypes.GetBlockHeaderVerboseResult),
		blocks:  make(map[string]*dcrtypes.GetBlockVerboseResult),
		txs:     make(map[string]*dcrtypes.TxRawResult),
		txouts:  make(map[string]*dcrtypes.GetTxOutResult),
	}
}

func (m *stubRPC) GetBlockCount(_ context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tip, nil
}

func (m *stubRPC) GetBestBlockHash(_ context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hashes[m.tip], nil
}

func (m *stubRPC) GetBlockHash(_ context.Context, height int64) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.blockHashErr != nil {
		return "", m.blockHashErr
	}
	h, ok := m.hashes[height]
	if !ok {
		return "", &dcrjson.RPCError{Code: dcrjson.ErrRPCBlockNotFound, Message: "Block not found"}
	}
	return h, nil
}

func (m *stubRPC) GetBlockHeaderVerbose(_ context.Context, hash string) (*dcrtypes.GetBlockHeaderVerboseResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	hdr, ok := m.headers[hash]
	if !ok {
		return nil, &dcrjson.RPCError{Code: dcrjson.ErrRPCBlockNotFound, Message: "Block not found"}
	}
	cp := *hdr
	return &cp, nil
}

func (m *stubRPC) GetBlockVerboseTx(_ context.Context, hash string) (*dcrtypes.GetBlockVerboseResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	blk, ok := m.blocks[hash]
	if !ok {
		return nil, &dcrjson.RPCError{Code: dcrjson.ErrRPCBlockNotFound, Message: "Block not found"}
	}
	cp := *blk
	return &cp, nil
}

func (m *stubRPC) GetBlockVerbose(ctx context.Context, hash string) (*dcrtypes.GetBlockVerboseResult, error) {
	return m.GetBlockVerboseTx(ctx, hash)
}

func (m *stubRPC) GetRawTransactionVerbose(_ context.Context, txid string) (*dcrtypes.TxRawResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tx, ok := m.txs[txid]
	if !ok {
		return nil, &dcrjson.RPCError{Code: dcrjson.ErrRPCNoTxInfo, Message: "No information available about transaction"}
	}
	cp := *tx
	return &cp, nil
}

func (m *stubRPC) GetTxOut(_ context.Context, txid string, vout uint32, _ int8, _ bool) (*dcrtypes.GetTxOutResult, error) {
	m.getTxOutCnt.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	key := core.OutPoint{TxID: txid, Vout: vout}.Key()
	res, ok := m.txouts[key]
	if !ok || res == nil {
		return nil, nil
	}
	cp := *res
	return &cp, nil
}

func (m *stubRPC) GetBlockSubsidy(_ context.Context, _ int64, _ uint16) (*dcrtypes.GetBlockSubsidyResult, error) {
	return &dcrtypes.GetBlockSubsidyResult{Total: 5_0000_0000}, nil
}

func (m *stubRPC) GetRawMempool(_ context.Context) ([]string, error) {
	return nil, nil
}

func (m *stubRPC) SendRawTransaction(_ context.Context, txHex string, _ bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sendErr != nil {
		return "", m.sendErr
	}
	m.sentHex = append(m.sentHex, txHex)
	raw, err := hex.DecodeString(txHex)
	if err != nil {
		return "", err
	}
	var msgTx wire.MsgTx
	if err := msgTx.Deserialize(bytes.NewReader(raw)); err != nil {
		return "", err
	}
	return msgTx.TxHash().String(), nil
}

func (m *stubRPC) GetBlockChainInfo(_ context.Context) (*dcrtypes.GetBlockChainInfoResult, error) {
	return &dcrtypes.GetBlockChainInfoResult{Blocks: m.tip}, nil
}

func newTestPrivAndPub(t *testing.T, seed byte) (*secp256k1.PrivateKey, common.PubKey, common.Address, []byte) {
	t.Helper()
	keyBytes := bytes.Repeat([]byte{seed}, 32)
	priv := secp256k1.PrivKeyFromBytes(keyBytes)
	pub, err := getBech32AccountPubKey(priv)
	if err != nil {
		t.Fatalf("getBech32AccountPubKey: %v", err)
	}
	addr, err := pub.GetAddress(common.DCRChain)
	if err != nil {
		t.Fatalf("pub.GetAddress(DCR): %v", err)
	}
	params := core.ChainParams(common.CurrentChainNetwork)
	script, err := core.DecodePayScriptV0(addr.String(), params, true)
	if err != nil {
		t.Fatalf("DecodePayScriptV0: %v", err)
	}
	return priv, pub, addr, script
}

func newAdapterTestClient(t *testing.T, priv *secp256k1.PrivateKey, mockRPC rpc.DCRRPC, bridge mayaclient.MayachainBridge, cfg config.BifrostChainConfiguration) *Client {
	t.Helper()
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	if err != nil {
		t.Fatalf("open mem leveldb: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	store, err := core.NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cacheMgr, err := signercache.NewSignerCacheManager(db)
	if err != nil {
		t.Fatalf("NewSignerCacheManager: %v", err)
	}
	ksWrapper, err := NewKeySignWrapper(priv, nil)
	if err != nil {
		t.Fatalf("NewKeySignWrapper: %v", err)
	}
	nodePub, err := getBech32AccountPubKey(priv)
	if err != nil {
		t.Fatalf("getBech32AccountPubKey: %v", err)
	}
	params := core.ChainParams(common.CurrentChainNetwork)
	if cfg.ChainID.IsEmpty() {
		cfg.ChainID = common.DCRChain
	}
	c := &Client{
		logger:                zerolog.Nop(),
		cfg:                   cfg,
		chain:                 common.DCRChain,
		params:                params,
		rpc:                   mockRPC,
		store:                 store,
		privateKey:            priv,
		ksWrapper:             ksWrapper,
		bridge:                bridge,
		nodePubKey:            nodePub,
		signerCacheManager:    cacheMgr,
		wg:                    &sync.WaitGroup{},
		signerLock:            &sync.Mutex{},
		vaultLocks:            make(map[string]*sync.Mutex),
		consolidateInProgress: uberatomic.NewBool(false),
		stopchan:              make(chan struct{}),
	}
	minRate, maxRate := c.feeRateBounds()
	c.lastFeeRate.Store(minRate)
	scanner, err := core.NewScanner(mockRPC, store, core.ScannerConfig{
		Params:               params,
		MaxReorgRescanBlocks: 20,
		MinSatsPerByte:       minRate,
		MaxSatsPerByte:       maxRate,
		MinConfirmations:     c.minConfirmations(),
		Logger:               zerolog.Nop(),
	}, &c.txBlockLock, nil)
	if err != nil {
		t.Fatalf("NewScanner: %v", err)
	}
	c.scanner = scanner
	c.finality = core.NewFinalityChecker(mockRPC, store, scanner.CurrentHeight, &c.txBlockLock, zerolog.Nop())
	t.Cleanup(c.finality.Stop)
	return c
}

func makeTestHash(b byte) string {
	var h chainhash.Hash
	for i := range h {
		h[i] = b
	}
	return h.String()
}

func TestComputeVaultBackfillFrom(t *testing.T) {
	// Brand-new vault (created 10 MAYA blocks ago = ~60s): uses 1-day floor (288 blocks), not 4,320.
	gotNew := computeVaultBackfillFrom(1_000_000, 1_000_010, 50_000, 0)
	if gotNew != 50_000-(1*2+minVaultBackfillLookback)+1 {
		t.Fatalf("new vault lookback mismatch: got %d", gotNew)
	}
	// Old vault (created 432,000 MAYA blocks ago = ~30 days): extends past 4,320 blocks automatically (RV-007).
	gotOld := computeVaultBackfillFrom(1_000_000, 1_432_000, 50_000, 0)
	if 50_000-gotOld+1 <= defaultVaultBackfillLookback {
		t.Fatalf("expected 30-day-old vault lookback > %d, got from=%d (span=%d)", defaultVaultBackfillLookback, gotOld, 50_000-gotOld+1)
	}
	// Missing vault creation height falls back to defaultVaultBackfillLookback (4,320).
	gotFallback := computeVaultBackfillFrom(0, 1_000_000, 50_000, 0)
	if gotFallback != 50_000-defaultVaultBackfillLookback+1 {
		t.Fatalf("fallback lookback mismatch: got %d", gotFallback)
	}
	// Explicit StartBlockHeight overrides dynamic calculation.
	if gotStart := computeVaultBackfillFrom(1_000_000, 1_432_000, 50_000, 49_500); gotStart != 49_500 {
		t.Fatalf("StartBlockHeight override mismatch: got %d", gotStart)
	}
}

func TestGroupRescannedByHeight(t *testing.T) {
	decks := groupRescannedByHeight([]core.ObservedTx{
		{BlockHeight: 102, Tx: "tx2a"},
		{BlockHeight: 100, Tx: "tx0a"},
		{BlockHeight: 102, Tx: "tx2b"},
		{BlockHeight: 101, Tx: "tx1a"},
	})
	if len(decks) != 3 {
		t.Fatalf("expected 3 per-height decks, got %d", len(decks))
	}
	if decks[0].TxArray[0].BlockHeight != 100 || len(decks[0].TxArray) != 1 ||
		decks[1].TxArray[0].BlockHeight != 101 || len(decks[1].TxArray) != 1 ||
		decks[2].TxArray[0].BlockHeight != 102 || len(decks[2].TxArray) != 2 {
		t.Fatalf("unexpected grouped decks: %+v", decks)
	}
}

func TestSignTxYggdrasilReturnFeeBoundsAndBroadcastNoStub(t *testing.T) {
	priv, vaultPub, vaultAddr, vaultScript := newTestPrivAndPub(t, 0x21)
	_, _, asgardAddr, asgardScript := newTestPrivAndPub(t, 0x22)

	mock := newStubRPC()
	mock.tip = 101
	bridge := &stubBridge{
		mayaHeight: 1000,
		asgards:    mtypes.Vaults{{PubKey: vaultPub, BlockHeight: 990}},
		nodeStatus: mtypes.NodeStatus_Active,
	}
	cfg := config.BifrostChainConfiguration{
		ChainID:           common.DCRChain,
		MinSatsPerByte:    20,
		MaxSatsPerByte:    120,
		SignerCacheExpiry: time.Hour,
		BlockScanner: config.BifrostBlockScannerConfiguration{
			ChainID:            common.DCRChain,
			HTTPRequestTimeout: 5 * time.Second,
		},
	}
	c := newAdapterTestClient(t, priv, mock, bridge, cfg)

	utxoTx := makeTestHash(0x31)
	if err := c.store.RecordApprovedBlockUTXOs(90, []core.UTXO{{
		TxID: utxoTx, Vout: 0, Tree: wire.TxTreeRegular, Address: vaultAddr.String(),
		Value: 5_0000_0000, ScriptPubKey: vaultScript, ScriptVersion: 0, Height: 90,
	}}, nil); err != nil {
		t.Fatalf("RecordApprovedBlockUTXOs: %v", err)
	}
	mock.txouts[core.OutPoint{TxID: utxoTx, Vout: 0}.Key()] = &dcrtypes.GetTxOutResult{
		Confirmations: 10,
		Value:         5.0,
		ScriptPubKey:  dcrtypes.ScriptPubKeyResult{Version: 0, Hex: hex.EncodeToString(vaultScript)},
	}

	// 1. RV-010 & RV-008: SignTx with TxYggdrasilReturn pays asgardAddr (not vaultAddr) and honors MinSatsPerByte=20.
	yggItem := stypes.TxOutItem{
		Chain:       common.DCRChain,
		ToAddress:   asgardAddr,
		VaultPubKey: vaultPub,
		Coins:       common.NewCoins(common.NewCoin(common.DCRAsset, cosmos.NewUint(5_0000_0000))),
		Memo:        "YGGDRASIL-:1000",
		GasRate:     10, // below configured MinSatsPerByte=20 -> must be raised to 20
	}
	rawTx, _, txIn, err := c.SignTx(yggItem, 1000)
	if err != nil || len(rawTx) == 0 || txIn == nil {
		t.Fatalf("SignTx YggdrasilReturn failed: len=%d txIn=%+v err=%v", len(rawTx), txIn, err)
	}
	var signedMsg wire.MsgTx
	if err := signedMsg.Deserialize(bytes.NewReader(rawTx)); err != nil {
		t.Fatalf("Deserialize signed tx: %v", err)
	}
	if !bytes.Equal(signedMsg.TxOut[0].PkScript, asgardScript) {
		t.Fatalf("SignTx YggdrasilReturn paid wrong destination (expected Asgard, not source vault)")
	}
	feeAtoms := uint64(5_0000_0000 - signedMsg.TxOut[0].Value)
	if feeAtoms < uint64(len(rawTx))*20 {
		t.Fatalf("expected fee >= 20 atoms/B (size=%d), got %d", len(rawTx), feeAtoms)
	}

	// 2. RV-011: BroadcastTx must NOT create an empty-BlockHash BlockMeta stub.
	txHash, err := c.BroadcastTx(yggItem, rawTx)
	if err != nil || txHash != signedMsg.TxHash().String() {
		t.Fatalf("BroadcastTx: hash=%q err=%v", txHash, err)
	}
	if bm, err := c.store.GetBlockMeta(100); err != nil || bm != nil {
		t.Fatalf("BroadcastTx must not write unmined tx into BlockMeta[100], got %+v, %v", bm, err)
	}
	// Duplicate broadcast returns txHash idempotently without error.
	mock.sendErr = &dcrjson.RPCError{Code: dcrjson.ErrRPCDuplicateTx, Message: "transaction already exists"}
	if dupHash, err := c.BroadcastTx(yggItem, rawTx); err != nil || dupHash != txHash {
		t.Fatalf("duplicate BroadcastTx failed: hash=%q err=%v", dupHash, err)
	}
	mock.sendErr = nil
}

func TestGetAccountByAddressBackfillsAndFailsClosed(t *testing.T) {
	priv, vaultPub, vaultAddr, vaultScript := newTestPrivAndPub(t, 0x25)
	mock := newStubRPC()
	mock.tip = 11 // ApprovedHeight = 10
	h9, h10, h11 := makeTestHash(0x09), makeTestHash(0x0a), makeTestHash(0x0b)
	txFund := makeTestHash(0x41)
	mock.hashes[9], mock.hashes[10], mock.hashes[11] = h9, h10, h11
	mock.headers[h11] = &dcrtypes.GetBlockHeaderVerboseResult{Hash: h11, PreviousHash: h10, Height: 11, Confirmations: 2, VoteBits: 1}
	mock.blocks[h10] = &dcrtypes.GetBlockVerboseResult{
		Hash: h10, PreviousHash: h9, Height: 10,
		RawTx: []dcrtypes.TxRawResult{{
			Txid: txFund,
			Vin:  []dcrtypes.Vin{{Txid: makeTestHash(0x01), Vout: 0, Tree: wire.TxTreeRegular}},
			Vout: []dcrtypes.Vout{{N: 0, Value: 4.25, Version: 0, ScriptPubKey: dcrtypes.ScriptPubKeyResult{Hex: hex.EncodeToString(vaultScript)}}},
		}},
	}
	mock.txouts[core.OutPoint{TxID: txFund, Vout: 0}.Key()] = &dcrtypes.GetTxOutResult{
		Confirmations: 2,
		Value:         4.25,
		ScriptPubKey:  dcrtypes.ScriptPubKeyResult{Version: 0, Hex: hex.EncodeToString(vaultScript)},
	}

	bridge := &stubBridge{
		mayaHeight: 500,
		asgards:    mtypes.Vaults{{PubKey: vaultPub, BlockHeight: 495}},
	}
	cfg := config.BifrostChainConfiguration{
		ChainID: common.DCRChain,
		BlockScanner: config.BifrostBlockScannerConfiguration{
			ChainID:            common.DCRChain,
			StartBlockHeight:   10,
			HTTPRequestTimeout: 5 * time.Second,
		},
	}

	// 1. Fail-closed: if backfill RPC fails on an un-backfilled vault, GetAccountByAddress MUST return error (not 0 DCR).
	mock.blockHashErr = errors.New("dcrd unavailable")
	cFail := newAdapterTestClient(t, priv, mock, bridge, cfg)
	if _, err := cFail.GetAccountByAddress(vaultAddr.String(), nil); err == nil {
		t.Fatalf("expected error from GetAccountByAddress when vault backfill fails")
	}

	// 2. When RPC succeeds, GetAccountByAddress backfills automatically and returns the real 4.25 DCR balance.
	mock.blockHashErr = nil
	acct, err := cFail.GetAccountByAddress(vaultAddr.String(), nil)
	if err != nil {
		t.Fatalf("GetAccountByAddress after backfill: %v", err)
	}
	if got := acct.Coins.GetCoin(common.DCRAsset).Amount.Uint64(); got != 4_2500_0000 {
		t.Fatalf("expected 4.25 DCR after auto-backfill, got %d atoms", got)
	}
}

func TestConsolidateUTXOsShortCircuitsBelowThreshold(t *testing.T) {
	priv, vaultPub, vaultAddr, vaultScript := newTestPrivAndPub(t, 0x29)
	mock := newStubRPC()
	bridge := &stubBridge{
		mayaHeight: 1000,
		asgards:    mtypes.Vaults{{PubKey: vaultPub, Membership: []string{vaultPub.String()}}},
		nodeStatus: mtypes.NodeStatus_Active,
		mimirs:     map[string]int64{"MaxUTXOsToSpend": 10},
	}
	c := newAdapterTestClient(t, priv, mock, bridge, config.BifrostChainConfiguration{ChainID: common.DCRChain})

	// Seed 9 unspent UTXOs (< 10): consolidateUTXOs must issue ZERO gettxout RPCs (RV-032).
	var utxos []core.UTXO
	for i := 0; i < 9; i++ {
		utxos = append(utxos, core.UTXO{
			TxID: makeTestHash(byte(0x50 + i)), Vout: 0, Tree: wire.TxTreeRegular,
			Address: vaultAddr.String(), Value: 1_0000_0000, ScriptPubKey: vaultScript,
			ScriptVersion: 0, Height: int64(10 + i),
		})
	}
	if err := c.store.RecordApprovedBlockUTXOs(20, utxos, nil); err != nil {
		t.Fatalf("RecordApprovedBlockUTXOs: %v", err)
	}

	c.consolidateInProgress.Store(true)
	c.wg.Add(1)
	c.consolidateUTXOs()

	if calls := mock.getTxOutCnt.Load(); calls != 0 {
		t.Fatalf("expected 0 gettxout RPCs when indexed UTXO count (9) < MaxUTXOsToSpend (10), got %d", calls)
	}
	if _, err := stdaddr.DecodeAddress(vaultAddr.String(), c.params); err != nil {
		t.Fatalf("sanity decode vault addr: %v", err)
	}
}
