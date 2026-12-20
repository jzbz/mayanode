package cardano

import (
	stded25519 "crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/fxamacker/cbor/v2"
	"github.com/rs/zerolog"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	"github.com/tendermint/tendermint/crypto/ed25519"
	"github.com/tendermint/tendermint/crypto/secp256k1"
	"go.uber.org/atomic"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/cardano-go"
	cardanorpc "gitlab.com/mayachain/cardano-go/rpcclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	ttypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func TestPackage(t *testing.T) { TestingT(t) }

type CardanoSuite struct{}

var _ = Suite(&CardanoSuite{})

func (s *CardanoSuite) SetUpSuite(c *C) {
	ttypes.SetupConfigForTest()
}

var errNotImplemented = errors.New("not implemented")

type mockCardanoRPC struct {
	getBlockByHeightFn   func(height uint64) (*cardanorpc.BlockResponse, error)
	getTransactionFn     func(hash string) (*cardanorpc.GetTransactionOut, error)
	getUtxosForAddressFn func(in *cardanorpc.GetUtxosForAddressIn) (cardanorpc.GetUtxosForAddressOut, error)
	broadcastTxFn        func(in *cardanorpc.BroadcastTxIn) (*cardanorpc.BroadcastTxOut, error)
	getStatusFn          func() (*cardanorpc.GetStatusOut, error)
	getHeightFn          func() (*cardanorpc.GetHeightOut, error)
	getBlockByHashFn     func(hash string) (*cardanorpc.BlockResponse, error)
}

func (m *mockCardanoRPC) GetHeight() (*cardanorpc.GetHeightOut, error) {
	if m.getHeightFn != nil {
		return m.getHeightFn()
	}
	return &cardanorpc.GetHeightOut{Height: 1}, nil
}

func (m *mockCardanoRPC) GetTransaction(hash string) (*cardanorpc.GetTransactionOut, error) {
	if m.getTransactionFn != nil {
		return m.getTransactionFn(hash)
	}
	return nil, errNotImplemented
}

func (m *mockCardanoRPC) BroadcastTx(in *cardanorpc.BroadcastTxIn) (*cardanorpc.BroadcastTxOut, error) {
	if m.broadcastTxFn != nil {
		return m.broadcastTxFn(in)
	}
	return &cardanorpc.BroadcastTxOut{}, nil
}

func (m *mockCardanoRPC) GetUtxosForAddress(in *cardanorpc.GetUtxosForAddressIn) (cardanorpc.GetUtxosForAddressOut, error) {
	if m.getUtxosForAddressFn != nil {
		return m.getUtxosForAddressFn(in)
	}
	return nil, errNotImplemented
}

func (m *mockCardanoRPC) GetStatus() (*cardanorpc.GetStatusOut, error) {
	if m.getStatusFn != nil {
		return m.getStatusFn()
	}
	return &cardanorpc.GetStatusOut{}, nil
}

func (m *mockCardanoRPC) GetBlockByHash(hash string) (*cardanorpc.BlockResponse, error) {
	if m.getBlockByHashFn != nil {
		return m.getBlockByHashFn(hash)
	}
	return nil, errNotImplemented
}

func (m *mockCardanoRPC) GetBlockByHeight(height uint64) (*cardanorpc.BlockResponse, error) {
	if m.getBlockByHeightFn != nil {
		return m.getBlockByHeightFn(height)
	}
	return nil, errNotImplemented
}

func (m *mockCardanoRPC) GetBackfillStatus() (*cardano.BackfillProgress, error) {
	return nil, errNotImplemented
}

func (m *mockCardanoRPC) GetLatestBlock() (*cardanorpc.BlockResponse, error) {
	return nil, errNotImplemented
}

func (m *mockCardanoRPC) GetTransactionBlock(hash string) (*cardanorpc.BlockResponse, error) {
	return nil, errNotImplemented
}

func (m *mockCardanoRPC) EstimateFee(in *cardanorpc.TransactionEstimateFeeIn) (*cardanorpc.TransactionEstimateFeeOut, error) {
	return nil, errNotImplemented
}

func (m *mockCardanoRPC) PubkeyToAddress(in *cardanorpc.PublicKeyToAddress) (*cardanorpc.PubkeyToAddressOut, error) {
	return nil, errNotImplemented
}

func newEd25519PubKey(c *C, seed string) (ed25519.PrivKey, common.PubKey, string) {
	priv := ed25519.GenPrivKeyFromSecret([]byte(seed))
	pubKey := priv.PubKey()
	tmp, err := codec.FromTmPubKeyInterface(pubKey)
	c.Assert(err, IsNil)
	pubBech32, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeAccPub, tmp)
	c.Assert(err, IsNil)
	commonPubKey, err := common.NewPubKey(pubBech32)
	c.Assert(err, IsNil)

	addr, err := cardano.EncodeAddress(pubKey.Bytes(), cardano.NetworkMainNet, cardano.AddressTypePayment)
	c.Assert(err, IsNil)
	addrStr, err := addr.Bech32String(cardano.NetworkMainNet)
	c.Assert(err, IsNil)
	return priv, commonPubKey, addrStr
}

func (s *CardanoSuite) TestGetChain(c *C) {
	// Create a minimal client to test GetChain
	// Note: We can't create a full client without RPC, but GetChain
	// is a simple method that returns a constant
	client := &Client{}
	chain := client.GetChain()
	c.Assert(chain, Equals, common.ADAChain)
}

func (s *CardanoSuite) TestMemoSplit(c *C) {
	// Test short memo - should not be split
	shortMemo := Memo("SWAP:ETH.ETH:0x1234")
	splits := shortMemo.Split()
	c.Assert(splits, HasLen, 1)
	c.Assert(splits[0], Equals, "SWAP:ETH.ETH:0x1234")

	// Test memo exactly 64 bytes - should not be split
	exactMemo := Memo("1234567890123456789012345678901234567890123456789012345678901234")
	c.Assert(len(exactMemo), Equals, 64)
	splits = exactMemo.Split()
	c.Assert(splits, HasLen, 1)
	c.Assert(splits[0], Equals, string(exactMemo))

	// Test memo longer than 64 bytes - should be split
	longMemo := Memo("SWAP:ETH.0xc54c1512696F3EA7956bd9aD410818eEcADCFfff:0xc54c1512696F3EA7956bd9aD410818eEcADCFfff:10000000000")
	splits = longMemo.Split()
	c.Assert(len(splits) > 1, Equals, true)

	// Verify all splits are MaxMemoSegmentSize or less
	for i, split := range splits {
		if i < len(splits)-1 {
			c.Assert(len(split), Equals, MaxMemoSegmentSize)
		} else {
			c.Assert(len(split) <= MaxMemoSegmentSize, Equals, true)
		}
	}

	// Verify concatenation gives original memo
	var reconstructed string
	for _, split := range splits {
		reconstructed += split
	}
	c.Assert(reconstructed, Equals, string(longMemo))

	// Test empty memo
	emptyMemo := Memo("")
	splits = emptyMemo.Split()
	c.Assert(splits, HasLen, 1)
	c.Assert(splits[0], Equals, "")
}

func (s *CardanoSuite) TestConstants(c *C) {
	// Verify important constants are set correctly
	c.Assert(MaxAsgardAddresses, Equals, 100)
	c.Assert(MinTransactionValue, Equals, uint64(1_000_000))
	c.Assert(MinUTXOConfirmation, Equals, 1)
	c.Assert(MaxUTXOConfirmation, Equals, uint64(99999999))
	c.Assert(MaxUTXOsToSpend, Equals, 15)
	c.Assert(MaxMemoSegmentSize, Equals, 64)
}

func TestCardanoClientGetGasEstimateForSolvency(t *testing.T) {
	client := &Client{}
	client.networkFeeSize.Store(EstimateAverageTxSize)
	client.networkFeeRate.Store(503)

	actual := client.GetGasEstimateForSolvency()
	expected := cosmos.NewUint(52_815_000)
	if !actual.Equal(expected) {
		t.Fatalf("expected %s, got %s", expected, actual)
	}
}

func (s *CardanoSuite) TestIsBlockScannerHealthy(c *C) {
	// Note: IsBlockScannerHealthy() delegates to blockScanner.IsHealthy()
	// which requires a fully initialized BlockScanner with RPC connection.
	// A nil blockScanner will panic, so we verify the method exists and
	// document that integration tests with a mock RPC server would be needed
	// for full coverage.
	//
	// For now, we verify that a Client with nil blockScanner would need
	// proper initialization before calling IsBlockScannerHealthy().
	client := &Client{}
	c.Assert(client.blockScanner, IsNil)

	// The client struct has a blockScanner field that must be initialized
	// This test verifies the field exists and is of the correct type
}

func (s *CardanoSuite) TestGetAsgardAddressUsesCache(c *C) {
	cachedAddr := common.Address("addr1qcached")
	client := &Client{
		logger: zerolog.New(io.Discard),
	}
	client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{cachedAddr},
		FetchedAt: time.Now(),
	})

	first, err := client.getAsgardAddresses()
	c.Assert(err, IsNil)
	c.Assert(first, HasLen, 1)
	c.Assert(first[0], Equals, cachedAddr)

	// Ensure the cache itself is still present and used.
	cache := client.asgardCache.Load()
	c.Assert(cache, NotNil)
	c.Assert(cache.Addresses[0], Equals, cachedAddr)

	second, err := client.getAsgardAddresses()
	c.Assert(err, IsNil)
	c.Assert(second, HasLen, 1)
	c.Assert(second[0], Equals, cachedAddr)
}

func (s *CardanoSuite) TestCalculateTxFee_MinBuffer(c *C) {
	client := &Client{
		fees: &cardanorpc.ProtocolOut{
			MinFeeConstant:    0,
			MinFeeCoefficient: 0,
		},
	}
	tx := stypes.TxOutItem{
		Chain: common.ADAChain,
		Memo:  "SWAP:ADA.ADA:addr1",
	}

	fee := client.calculateTxFee(tx, 1)
	c.Assert(fee, Equals, uint64(500))
}

func (s *CardanoSuite) TestCalculateTxFee_MemoIncreasesFee(c *C) {
	client := &Client{
		fees: &cardanorpc.ProtocolOut{
			MinFeeConstant:    1,
			MinFeeCoefficient: 2,
		},
	}

	noMemo := stypes.TxOutItem{
		Chain: common.ADAChain,
		Memo:  "",
	}
	withMemo := stypes.TxOutItem{
		Chain: common.ADAChain,
		Memo:  "SWAP:ADA.ADA:addr1qxy2kgdygjrsqtzq2n0yrf2493p83kkfjhx0wlh",
	}

	feeNoMemo := client.calculateTxFee(noMemo, 1)
	feeWithMemo := client.calculateTxFee(withMemo, 1)
	c.Assert(feeWithMemo > feeNoMemo, Equals, true)
}

func (s *CardanoSuite) TestSignTx_LocalEd25519(c *C) {
	// Set up signer cache
	memStore := storage.NewMemStorage()
	db, err := leveldb.Open(memStore, nil)
	c.Assert(err, IsNil)
	cacheMgr, err := signercache.NewSignerCacheManager(db)
	c.Assert(err, IsNil)
	defer func() { c.Assert(db.Close(), IsNil) }()

	// Generate vault ed25519 key and address
	vaultPriv, vaultPubKey, _ := newEd25519PubKey(c, "vault-key")
	_, _, toAddr := newEd25519PubKey(c, "to-address")

	// Generate secp256k1 pubkey for vault identifier
	secpPriv := secp256k1.GenPrivKey()
	secpPub := secpPriv.PubKey()
	tmp, err := codec.FromTmPubKeyInterface(secpPub)
	c.Assert(err, IsNil)
	secpBech32, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeAccPub, tmp)
	c.Assert(err, IsNil)
	vaultPubKeySecp, err := common.NewPubKey(secpBech32)
	c.Assert(err, IsNil)

	// Mock RPC returning a single large UTXO
	mockRPC := &mockCardanoRPC{
		getUtxosForAddressFn: func(_ *cardanorpc.GetUtxosForAddressIn) (cardanorpc.GetUtxosForAddressOut, error) {
			return cardanorpc.GetUtxosForAddressOut{
				{
					TxHash: "abcd",
					Index:  0,
					Amount: 5_000_000,
				},
			}, nil
		},
	}

	client := &Client{
		rpc:                mockRPC,
		network:            cardano.NetworkMainNet,
		signerCacheManager: cacheMgr,
		signerLock:         &sync.Mutex{},
		vaultSignerLocks:   make(map[string]*sync.Mutex),
		currentBlockHeight: atomic.NewUint64(100),
		fees: &cardanorpc.ProtocolOut{
			MinFeeConstant:    1,
			MinFeeCoefficient: 2,
		},
		nodePrivKeyEddsa: stded25519.PrivateKey(vaultPriv.Bytes()),
		nodePubKeyEddsa:  vaultPubKey,
		logger:           zerolog.New(io.Discard),
	}

	txOut := stypes.TxOutItem{
		Chain:            common.ADAChain,
		ToAddress:        common.Address(toAddr),
		VaultPubKey:      vaultPubKeySecp,
		VaultPubKeyEddsa: vaultPubKey,
		Coins:            common.Coins{common.NewCoin(common.ADAAsset, cosmos.NewUint(200_000_000))}, // 2 ADA in protocol units (8 decimals)
		Memo:             "OUT:ABC123",
	}

	signedTx, _, observable, err := client.SignTx(txOut, 1)
	c.Assert(err, IsNil)
	c.Assert(len(signedTx) > 0, Equals, true)
	c.Assert(observable, NotNil)
	c.Assert(observable.To, Equals, txOut.ToAddress.String())

	// Decode and verify outputs match expected amounts
	decoded := &cardano.TxSubmission{}
	err = cbor.Unmarshal(signedTx, decoded)
	c.Assert(err, IsNil)
	c.Assert(len(decoded.Body.Outputs) >= 1, Equals, true)

	expectedFee := client.calculateTxFee(txOut, 1)
	expectedChange := uint64(5_000_000) - uint64(2_000_000) - expectedFee
	c.Assert(len(decoded.Body.Outputs), Equals, 2)

	out0, ok := decoded.Body.Outputs[0].Subtype.(*cardano.TransactionOutputG)
	c.Assert(ok, Equals, true)
	out1, ok := decoded.Body.Outputs[1].Subtype.(*cardano.TransactionOutputG)
	c.Assert(ok, Equals, true)
	c.Assert(out0.Amount, Equals, uint64(2_000_000))
	c.Assert(out1.Amount, Equals, expectedChange)
}

// TestSignTx_RejectsNonPaymentDestination verifies the M1 guard: an outbound to a
// non-payment Cardano destination (script or stake/reward address) can never produce a
// spendable output, so SignTx must skip it by returning without an error. Returning an
// error would make the signer retry the tx forever (and restart the signing list),
// since the failure is permanent.
func (s *CardanoSuite) TestSignTx_RejectsNonPaymentDestination(c *C) {
	memStore := storage.NewMemStorage()
	db, err := leveldb.Open(memStore, nil)
	c.Assert(err, IsNil)
	cacheMgr, err := signercache.NewSignerCacheManager(db)
	c.Assert(err, IsNil)
	defer func() { c.Assert(db.Close(), IsNil) }()

	vaultPriv, vaultPubKey, _ := newEd25519PubKey(c, "vault-key")

	client := &Client{
		network:            cardano.NetworkMainNet,
		signerCacheManager: cacheMgr,
		signerLock:         &sync.Mutex{},
		vaultSignerLocks:   make(map[string]*sync.Mutex),
		currentBlockHeight: atomic.NewUint64(100),
		nodePrivKeyEddsa:   stded25519.PrivateKey(vaultPriv.Bytes()),
		nodePubKeyEddsa:    vaultPubKey,
		logger:             zerolog.New(io.Discard),
	}

	// Real mainnet non-payment addresses: an enterprise script address and a
	// stake/reward address. Both decode cleanly but are not spendable outputs.
	for _, dest := range []string{
		"addr1w8phkx6acpnf78fuvxn0mkew3l0fd058hzquvz7w36x4gtcyjy7wx",  // script
		"stake1uyehkck0lajq8gr28t9uxnuvgcqrc6070x3k9r8048z8y5gh6ffgw", // stake reward
	} {
		txOut := stypes.TxOutItem{
			Chain:            common.ADAChain,
			ToAddress:        common.Address(dest),
			VaultPubKey:      vaultPubKey, // unused before the guard returns
			VaultPubKeyEddsa: vaultPubKey,
			Coins:            common.Coins{common.NewCoin(common.ADAAsset, cosmos.NewUint(200_000_000))},
			Memo:             "OUT:ABC123",
		}

		signedTx, checkpoint, observable, signErr := client.SignTx(txOut, 1)
		c.Check(signErr, IsNil, Commentf("dest %s must be skipped without error, not retried", dest))
		c.Check(len(signedTx), Equals, 0, Commentf("dest %s must not be signed", dest))
		c.Check(checkpoint, IsNil)
		c.Check(observable, IsNil)
	}
}

func (s *CardanoSuite) TestFetchTxs_InboundAndOutbound(c *C) {
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, userAddr := newEd25519PubKey(c, "user")

	block := &cardanorpc.BlockResponse{
		Height: 101,
		Hash:   "block-hash-101",
		Transactions: []cardanorpc.TxResponse{
			{
				Hash: "tx-inbound",
				Inputs: []cardanorpc.TxInput{
					{Hash: "input-user", Index: 0},
				},
				Outputs: []cardanorpc.TxOutput{
					{Address: asgardAddr, Amount: 5_000_000},
					{Address: userAddr, Amount: 1_000_000},
				},
				Memo: "SWAP:ADA.ADA:addr1",
				Fee:  200,
			},
			{
				Hash: "tx-outbound",
				Inputs: []cardanorpc.TxInput{
					{Hash: "input-asgard", Index: 0},
				},
				Outputs: []cardanorpc.TxOutput{
					{Address: userAddr, Amount: 3_000_000},
					{Address: asgardAddr, Amount: 2_000_000},
				},
				Memo: "OUT:ABC123",
				Fee:  150,
			},
		},
	}

	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(height uint64) (*cardanorpc.BlockResponse, error) {
			if height != 101 {
				return nil, errors.New("unexpected height")
			}
			return block, nil
		},
		getTransactionFn: func(hash string) (*cardanorpc.GetTransactionOut, error) {
			switch hash {
			case "input-user":
				return &cardanorpc.GetTransactionOut{
					Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 10_000_000}},
				}, nil
			case "input-asgard":
				return &cardanorpc.GetTransactionOut{
					Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 10_000_000}},
				}, nil
			default:
				return nil, errors.New("unknown input tx")
			}
		},
	}

	fees := &cardanorpc.ProtocolOut{
		MinFeeConstant:    1,
		MinFeeCoefficient: 2,
	}

	// Create temporary storage
	db, err := leveldb.OpenFile(c.MkDir(), nil)
	c.Assert(err, IsNil)
	defer db.Close()

	temporalStorage, err := utxo.NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	client := &Client{
		rpc:                   mockRPC,
		network:               cardano.NetworkMainNet,
		currentBlockHeight:    atomic.NewUint64(0),
		fees:                  fees,
		consolidateInProgress: atomic.NewBool(true),
		logger:                zerolog.New(io.Discard),
		temporalStorage:       temporalStorage,
		cfg: config.BifrostChainConfiguration{
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 5,
			},
		},
	}
	client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{common.Address(asgardAddr)},
		FetchedAt: time.Now(),
	})

	client.setNetworkFeeCache()
	client.lastFeeRate.Store(client.networkFeeRate.Load())

	// Use chainHeight > fetchHeight + flexibility blocks to skip network fee reporting in test
	out, err := client.FetchTxs(101, 200)
	c.Assert(err, IsNil)
	c.Assert(len(out.TxArray), Equals, 2)

	var inbound, outbound *stypes.TxInItem
	for _, item := range out.TxArray {
		switch item.Tx {
		case "tx-inbound":
			inbound = item
		case "tx-outbound":
			outbound = item
		}
	}
	c.Assert(inbound, NotNil)
	c.Assert(outbound, NotNil)

	c.Assert(inbound.Sender, Equals, userAddr)
	c.Assert(inbound.To, Equals, asgardAddr)
	// Amounts are reported in protocol units (8 decimals): lovelace × 100.
	c.Assert(inbound.Coins.GetCoin(common.ADAAsset).Amount.Uint64(), Equals, uint64(500_000_000)) // 5 ADA: 5_000_000 lovelace × 100
	c.Assert(inbound.Gas[0].Amount.Uint64(), Equals, uint64(20_000))                              // 200 lovelace × 100

	c.Assert(outbound.Sender, Equals, asgardAddr)
	c.Assert(outbound.To, Equals, userAddr)
	c.Assert(outbound.Coins.GetCoin(common.ADAAsset).Amount.Uint64(), Equals, uint64(300_000_000)) // 3 ADA: 3_000_000 lovelace × 100
	c.Assert(outbound.Gas[0].Amount.Uint64(), Equals, uint64(15_000))                              // 150 lovelace × 100
}

func (s *CardanoSuite) TestFetchTxs_SkipsPhase2FailedTx(c *C) {
	// Defense in depth: bifrost must never observe a phase-2-failed tx as an
	// inbound, even if the sidecar were to serve one (its declared outputs are
	// discarded on-chain — treating them as real is the phantom-inbound bug). A tx
	// with Valid=nil (older sidecar predating the field) must still be observed, so
	// we never blind-skip on version skew.
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, userAddr := newEd25519PubKey(c, "user")
	valFalse := false
	valTrue := true

	block := &cardanorpc.BlockResponse{
		Height: 202,
		Hash:   "block-hash-202",
		Transactions: []cardanorpc.TxResponse{
			// Phase-2-failed tx whose declared output goes to the vault: a phantom
			// inbound if wrongly observed. Must be skipped by the Valid guard.
			{
				Hash:    "tx-failed",
				Valid:   &valFalse,
				Inputs:  []cardanorpc.TxInput{{Hash: "input-failed", Index: 0}},
				Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 5_000_000}, {Address: userAddr, Amount: 1_000_000}},
				Memo:    "SWAP:ADA.ADA:addr1",
				Fee:     200,
			},
			// Explicitly valid inbound: must be observed.
			{
				Hash:    "tx-valid",
				Valid:   &valTrue,
				Inputs:  []cardanorpc.TxInput{{Hash: "input-user", Index: 0}},
				Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 5_000_000}, {Address: userAddr, Amount: 1_000_000}},
				Memo:    "SWAP:ADA.ADA:addr1",
				Fee:     200,
			},
			// Valid=nil (older sidecar, field absent): must still be observed.
			{
				Hash:    "tx-nil-valid",
				Valid:   nil,
				Inputs:  []cardanorpc.TxInput{{Hash: "input-user2", Index: 0}},
				Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 4_000_000}, {Address: userAddr, Amount: 1_000_000}},
				Memo:    "SWAP:ADA.ADA:addr1",
				Fee:     200,
			},
		},
	}

	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(height uint64) (*cardanorpc.BlockResponse, error) {
			if height != 202 {
				return nil, errors.New("unexpected height")
			}
			return block, nil
		},
		getTransactionFn: func(_ string) (*cardanorpc.GetTransactionOut, error) {
			// Every input resolves to a user address. input-failed is included so
			// that, if the guard regressed, tx-failed would surface as a phantom
			// inbound in TxArray and fail this test.
			return &cardanorpc.GetTransactionOut{
				Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 10_000_000}},
			}, nil
		},
	}

	fees := &cardanorpc.ProtocolOut{MinFeeConstant: 1, MinFeeCoefficient: 2}

	db, err := leveldb.OpenFile(c.MkDir(), nil)
	c.Assert(err, IsNil)
	defer db.Close()
	temporalStorage, err := utxo.NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	client := &Client{
		rpc:                   mockRPC,
		network:               cardano.NetworkMainNet,
		currentBlockHeight:    atomic.NewUint64(0),
		fees:                  fees,
		consolidateInProgress: atomic.NewBool(true),
		logger:                zerolog.New(io.Discard),
		temporalStorage:       temporalStorage,
		cfg: config.BifrostChainConfiguration{
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 5,
			},
		},
	}
	client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{common.Address(asgardAddr)},
		FetchedAt: time.Now(),
	})
	client.setNetworkFeeCache()
	client.lastFeeRate.Store(client.networkFeeRate.Load())

	out, err := client.FetchTxs(202, 300)
	c.Assert(err, IsNil)

	observed := map[string]bool{}
	for _, item := range out.TxArray {
		observed[item.Tx] = true
	}
	c.Assert(observed["tx-failed"], Equals, false, Commentf("phase-2-failed tx must never be observed"))
	c.Assert(observed["tx-valid"], Equals, true, Commentf("explicitly valid tx must be observed"))
	c.Assert(observed["tx-nil-valid"], Equals, true, Commentf("Valid=nil tx must still be observed (no blind-skip)"))
	c.Assert(len(out.TxArray), Equals, 2)
}

func (s *CardanoSuite) TestFetchTxs_VaultToVaultMigrate(c *C) {
	// Reproduces the stagenet incident where MIGRATE txs (retiring vault ->
	// new vault) were silently dropped because every output was an asgard
	// address. Both vaults must be observable so mayanode's handler_migrate
	// can clear the retiring vault's accounting.
	_, _, retiringAddr := newEd25519PubKey(c, "asgard-retiring")
	_, _, newAddr := newEd25519PubKey(c, "asgard-new")

	block := &cardanorpc.BlockResponse{
		Height: 101,
		Hash:   "block-hash-101",
		Transactions: []cardanorpc.TxResponse{
			// Single-output MIGRATE: only output is the new vault.
			{
				Hash: "tx-migrate-single",
				Inputs: []cardanorpc.TxInput{
					{Hash: "input-retiring-1", Index: 0},
				},
				Outputs: []cardanorpc.TxOutput{
					{Address: newAddr, Amount: 5_450_448},
				},
				Memo: "MIGRATE:7285564",
				Fee:  198_760,
			},
			// MIGRATE with change back to sender: first output is new vault,
			// second is change back to retiring vault. Sender must skip its
			// own change and pick the other asgard output.
			{
				Hash: "tx-migrate-with-change",
				Inputs: []cardanorpc.TxInput{
					{Hash: "input-retiring-2", Index: 0},
				},
				Outputs: []cardanorpc.TxOutput{
					{Address: newAddr, Amount: 885_129},
					{Address: retiringAddr, Amount: 4_649_208},
				},
				Memo: "MIGRATE:7285214",
				Fee:  172_311,
			},
			// MIGRATE with change ordered first: ensures the sender's own
			// address is skipped regardless of output ordering.
			{
				Hash: "tx-migrate-change-first",
				Inputs: []cardanorpc.TxInput{
					{Hash: "input-retiring-3", Index: 0},
				},
				Outputs: []cardanorpc.TxOutput{
					{Address: retiringAddr, Amount: 4_000_000},
					{Address: newAddr, Amount: 1_000_000},
				},
				Memo: "MIGRATE:7285600",
				Fee:  180_000,
			},
		},
	}

	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(height uint64) (*cardanorpc.BlockResponse, error) {
			if height != 101 {
				return nil, errors.New("unexpected height")
			}
			return block, nil
		},
		getTransactionFn: func(hash string) (*cardanorpc.GetTransactionOut, error) {
			// Every input traces back to the retiring vault.
			return &cardanorpc.GetTransactionOut{
				Outputs: []cardanorpc.TxOutput{{Address: retiringAddr, Amount: 10_000_000}},
			}, nil
		},
	}

	fees := &cardanorpc.ProtocolOut{
		MinFeeConstant:    1,
		MinFeeCoefficient: 2,
	}

	db, err := leveldb.OpenFile(c.MkDir(), nil)
	c.Assert(err, IsNil)
	defer db.Close()

	temporalStorage, err := utxo.NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	client := &Client{
		rpc:                   mockRPC,
		network:               cardano.NetworkMainNet,
		currentBlockHeight:    atomic.NewUint64(0),
		fees:                  fees,
		consolidateInProgress: atomic.NewBool(true),
		logger:                zerolog.New(io.Discard),
		temporalStorage:       temporalStorage,
		cfg: config.BifrostChainConfiguration{
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 5,
			},
		},
	}
	client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{common.Address(retiringAddr), common.Address(newAddr)},
		FetchedAt: time.Now(),
	})

	client.setNetworkFeeCache()
	client.lastFeeRate.Store(client.networkFeeRate.Load())

	out, err := client.FetchTxs(101, 200)
	c.Assert(err, IsNil)
	c.Assert(len(out.TxArray), Equals, 3)

	byHash := make(map[string]*stypes.TxInItem, len(out.TxArray))
	for _, item := range out.TxArray {
		byHash[item.Tx] = item
	}

	single := byHash["tx-migrate-single"]
	c.Assert(single, NotNil)
	c.Assert(single.Sender, Equals, retiringAddr)
	c.Assert(single.To, Equals, newAddr)
	c.Assert(single.Memo, Equals, "MIGRATE:7285564")
	c.Assert(single.Coins.GetCoin(common.ADAAsset).Amount.Uint64(), Equals, uint64(545_044_800)) // 5_450_448 × 100

	withChange := byHash["tx-migrate-with-change"]
	c.Assert(withChange, NotNil)
	c.Assert(withChange.Sender, Equals, retiringAddr)
	c.Assert(withChange.To, Equals, newAddr)
	c.Assert(withChange.Memo, Equals, "MIGRATE:7285214")
	c.Assert(withChange.Coins.GetCoin(common.ADAAsset).Amount.Uint64(), Equals, uint64(88_512_900)) // 885_129 × 100

	changeFirst := byHash["tx-migrate-change-first"]
	c.Assert(changeFirst, NotNil)
	c.Assert(changeFirst.Sender, Equals, retiringAddr)
	c.Assert(changeFirst.To, Equals, newAddr)
	c.Assert(changeFirst.Coins.GetCoin(common.ADAAsset).Amount.Uint64(), Equals, uint64(100_000_000)) // 1_000_000 × 100
}

func (s *CardanoSuite) TestFetchTxs_OutputLimit(c *C) {
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, userAddr := newEd25519PubKey(c, "user")

	// 10 valued outputs: vault + 9 change (at the new max, matching Bitcoin).
	outputsAtMax := make([]cardanorpc.TxOutput, 0, 10)
	outputsAtMax = append(outputsAtMax, cardanorpc.TxOutput{Address: asgardAddr, Amount: 5_000_000})
	for i := 0; i < 9; i++ {
		outputsAtMax = append(outputsAtMax, cardanorpc.TxOutput{Address: userAddr, Amount: 100_000})
	}

	// 11 valued outputs: should be ignored.
	outputsOverMax := make([]cardanorpc.TxOutput, 0, 11)
	outputsOverMax = append(outputsOverMax, cardanorpc.TxOutput{Address: asgardAddr, Amount: 5_000_000})
	for i := 0; i < 10; i++ {
		outputsOverMax = append(outputsOverMax, cardanorpc.TxOutput{Address: userAddr, Amount: 100_000})
	}

	block := &cardanorpc.BlockResponse{
		Height: 101,
		Hash:   "block-hash-101",
		Transactions: []cardanorpc.TxResponse{
			{
				Hash:    "tx-at-max-outputs",
				Inputs:  []cardanorpc.TxInput{{Hash: "input-user", Index: 0}},
				Outputs: outputsAtMax,
				Memo:    "SWAP:ADA.ADA:addr1",
				Fee:     200,
			},
			{
				Hash:    "tx-over-max-outputs",
				Inputs:  []cardanorpc.TxInput{{Hash: "input-user", Index: 0}},
				Outputs: outputsOverMax,
				Memo:    "SWAP:ADA.ADA:addr1",
				Fee:     200,
			},
		},
	}

	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(height uint64) (*cardanorpc.BlockResponse, error) {
			if height != 101 {
				return nil, errors.New("unexpected height")
			}
			return block, nil
		},
		getTransactionFn: func(hash string) (*cardanorpc.GetTransactionOut, error) {
			if hash == "input-user" {
				return &cardanorpc.GetTransactionOut{
					Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 20_000_000}},
				}, nil
			}
			return nil, errors.New("unknown input tx")
		},
	}

	db, err := leveldb.OpenFile(c.MkDir(), nil)
	c.Assert(err, IsNil)
	defer db.Close()

	temporalStorage, err := utxo.NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	client := &Client{
		rpc:                   mockRPC,
		network:               cardano.NetworkMainNet,
		currentBlockHeight:    atomic.NewUint64(0),
		fees:                  &cardanorpc.ProtocolOut{MinFeeConstant: 1, MinFeeCoefficient: 2},
		consolidateInProgress: atomic.NewBool(true),
		logger:                zerolog.New(io.Discard),
		temporalStorage:       temporalStorage,
		cfg: config.BifrostChainConfiguration{
			BlockScanner: config.BifrostBlockScannerConfiguration{
				ObservationFlexibilityBlocks: 5,
			},
		},
	}
	client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{common.Address(asgardAddr)},
		FetchedAt: time.Now(),
	})
	client.setNetworkFeeCache()
	client.lastFeeRate.Store(client.networkFeeRate.Load())

	out, err := client.FetchTxs(101, 200)
	c.Assert(err, IsNil)
	c.Assert(len(out.TxArray), Equals, 1)
	c.Assert(out.TxArray[0].Tx, Equals, "tx-at-max-outputs")
	c.Assert(out.TxArray[0].To, Equals, asgardAddr)
	c.Assert(out.TxArray[0].Coins.GetCoin(common.ADAAsset).Amount.Uint64(), Equals, uint64(500_000_000))
}

func (s *CardanoSuite) TestFetchTxs_VaultConsolidation(c *C) {
	// Reproduces the mainnet ADA churn stall: consolidateUTXOs sends the vault's
	// UTXOs back to the vault itself (memo "consolidate", every output to the
	// sender). FetchTxs skipped these, so MAYAChain never debited their fees and
	// the retiring vault's ledger ended 1.536122 ADA above its on-chain balance,
	// which made its full-sweep MIGRATE fail with "insufficient balance" forever.
	_, _, vaultAddr := newEd25519PubKey(c, "asgard-consolidating")
	_, _, otherVaultAddr := newEd25519PubKey(c, "asgard-other")
	_, _, userAddr := newEd25519PubKey(c, "user")

	block := &cardanorpc.BlockResponse{
		Height: 101,
		Hash:   "block-hash-101",
		Transactions: []cardanorpc.TxResponse{
			// Single-output consolidation (mainnet 5c635d9db689…: 1 output, fee 324364).
			{
				Hash:    "tx-consolidate-single",
				Inputs:  []cardanorpc.TxInput{{Hash: "input-vault-1", Index: 0}},
				Outputs: []cardanorpc.TxOutput{{Address: vaultAddr, Amount: 1_453_654_176}},
				Memo:    "consolidate",
				Fee:     324_364,
			},
			// Two-output consolidation (mainnet 4ea39412330a…: both outputs to the vault).
			{
				Hash:   "tx-consolidate-two-outputs",
				Inputs: []cardanorpc.TxInput{{Hash: "input-vault-2", Index: 0}},
				Outputs: []cardanorpc.TxOutput{
					{Address: vaultAddr, Amount: 606_702_596},
					{Address: vaultAddr, Amount: 22_904_483},
				},
				Memo: "CONSOLIDATE",
				Fee:  188_131,
			},
			// A vault self-send without the CONSOLIDATE memo must still not be reported.
			{
				Hash:    "tx-self-send-no-memo",
				Inputs:  []cardanorpc.TxInput{{Hash: "input-vault-3", Index: 0}},
				Outputs: []cardanorpc.TxOutput{{Address: vaultAddr, Amount: 5_000_000}},
				Memo:    "",
				Fee:     170_000,
			},
			// ...nor one carrying a different memo.
			{
				Hash:    "tx-self-send-other-memo",
				Inputs:  []cardanorpc.TxInput{{Hash: "input-vault-4", Index: 0}},
				Outputs: []cardanorpc.TxOutput{{Address: vaultAddr, Amount: 5_000_000}},
				Memo:    "MIGRATE:7285564",
				Fee:     170_000,
			},
			// A CONSOLIDATE memo with an output leaving the vault is not a
			// consolidation: it keeps the existing outbound classification.
			{
				Hash:   "tx-consolidate-memo-external-output",
				Inputs: []cardanorpc.TxInput{{Hash: "input-vault-5", Index: 0}},
				Outputs: []cardanorpc.TxOutput{
					{Address: userAddr, Amount: 2_000_000},
					{Address: vaultAddr, Amount: 3_000_000},
				},
				Memo: "consolidate",
				Fee:  171_000,
			},
			// A user paying a vault with the CONSOLIDATE memo stays an inbound.
			{
				Hash:    "tx-user-consolidate-memo",
				Inputs:  []cardanorpc.TxInput{{Hash: "input-user-1", Index: 0}},
				Outputs: []cardanorpc.TxOutput{{Address: vaultAddr, Amount: 4_000_000}},
				Memo:    "consolidate",
				Fee:     172_000,
			},
			// Vault -> other vault MIGRATE is unaffected by the new branch.
			{
				Hash:    "tx-migrate",
				Inputs:  []cardanorpc.TxInput{{Hash: "input-vault-6", Index: 0}},
				Outputs: []cardanorpc.TxOutput{{Address: otherVaultAddr, Amount: 7_000_000}},
				Memo:    "MIGRATE:7285600",
				Fee:     180_000,
			},
		},
	}

	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(height uint64) (*cardanorpc.BlockResponse, error) {
			if height != 101 {
				return nil, errors.New("unexpected height")
			}
			return block, nil
		},
		getTransactionFn: func(hash string) (*cardanorpc.GetTransactionOut, error) {
			if strings.HasPrefix(hash, "input-user") {
				return &cardanorpc.GetTransactionOut{
					Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 10_000_000}},
				}, nil
			}
			return &cardanorpc.GetTransactionOut{
				Outputs: []cardanorpc.TxOutput{{Address: vaultAddr, Amount: 10_000_000}},
			}, nil
		},
	}

	db, err := leveldb.OpenFile(c.MkDir(), nil)
	c.Assert(err, IsNil)
	defer db.Close()
	temporalStorage, err := utxo.NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	client := &Client{
		rpc:                   mockRPC,
		network:               cardano.NetworkMainNet,
		currentBlockHeight:    atomic.NewUint64(0),
		fees:                  &cardanorpc.ProtocolOut{MinFeeConstant: 1, MinFeeCoefficient: 2},
		consolidateInProgress: atomic.NewBool(true),
		logger:                zerolog.New(io.Discard),
		temporalStorage:       temporalStorage,
		cfg: config.BifrostChainConfiguration{
			BlockScanner: config.BifrostBlockScannerConfiguration{ObservationFlexibilityBlocks: 5, MaxReorgRescanBlocks: 10},
		},
	}
	client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{common.Address(vaultAddr), common.Address(otherVaultAddr)},
		FetchedAt: time.Now(),
	})
	client.setNetworkFeeCache()
	client.lastFeeRate.Store(client.networkFeeRate.Load())

	out, err := client.FetchTxs(101, 200)
	c.Assert(err, IsNil)
	byHash := make(map[string]*stypes.TxInItem, len(out.TxArray))
	for _, item := range out.TxArray {
		byHash[item.Tx] = item
	}
	c.Assert(len(out.TxArray), Equals, 5, Commentf("%v", byHash))

	single := byHash["tx-consolidate-single"]
	c.Assert(single, NotNil)
	c.Check(single.Sender, Equals, vaultAddr)
	c.Check(single.To, Equals, vaultAddr)
	c.Check(single.Memo, Equals, "consolidate")
	c.Check(single.Coins.GetCoin(common.ADAAsset).Amount.Uint64(), Equals, uint64(145_365_417_600)) // 1_453_654_176 × 100
	c.Check(single.Gas.ToCoins().GetCoin(common.ADAAsset).Amount.Uint64(), Equals, uint64(32_436_400))

	two := byHash["tx-consolidate-two-outputs"]
	c.Assert(two, NotNil)
	c.Check(two.Sender, Equals, vaultAddr)
	c.Check(two.To, Equals, vaultAddr)
	// the reported amount is every output back to the vault, so the inbound credit
	// equals the outbound debit and only the fee leaves the ledger
	c.Check(two.Coins.GetCoin(common.ADAAsset).Amount.Uint64(), Equals, uint64((606_702_596+22_904_483)*100))
	c.Check(two.Gas.ToCoins().GetCoin(common.ADAAsset).Amount.Uint64(), Equals, uint64(18_813_100))

	c.Check(byHash["tx-self-send-no-memo"], IsNil)
	c.Check(byHash["tx-self-send-other-memo"], IsNil)

	external := byHash["tx-consolidate-memo-external-output"]
	c.Assert(external, NotNil)
	c.Check(external.To, Equals, userAddr)
	c.Check(external.Coins.GetCoin(common.ADAAsset).Amount.Uint64(), Equals, uint64(200_000_000))

	userIn := byHash["tx-user-consolidate-memo"]
	c.Assert(userIn, NotNil)
	c.Check(userIn.Sender, Equals, userAddr)
	c.Check(userIn.To, Equals, vaultAddr)

	migrate := byHash["tx-migrate"]
	c.Assert(migrate, NotNil)
	c.Check(migrate.To, Equals, otherVaultAddr)

	// a re-scan of the same block reports nothing twice (sidecar height oscillation)
	again, err := client.FetchTxs(101, 200)
	c.Assert(err, IsNil)
	c.Check(len(again.TxArray), Equals, 0)
}

func (s *CardanoSuite) TestConsolidationOutput(c *C) {
	vault := "addr1vyqnx906342cukj8ukfvps5vr24emnam7nrz0hr9cjc807say5nlw"
	other := "addr1vxwujquw0fh7xg232n8ew8cf7etx0vzpg06ymtwjk606ywser9v8e"
	tx := func(memo string, outs ...cardanorpc.TxOutput) cardanorpc.TxResponse {
		return cardanorpc.TxResponse{Memo: memo, Outputs: outs}
	}
	got := consolidationOutput(tx("consolidate", cardanorpc.TxOutput{Address: vault, Amount: 7}, cardanorpc.TxOutput{Address: vault, Amount: 3}), vault)
	c.Assert(got, NotNil)
	c.Check(got.Address, Equals, vault)
	c.Check(got.Amount, Equals, uint64(10))

	c.Check(consolidationOutput(tx("", cardanorpc.TxOutput{Address: vault, Amount: 7}), vault), IsNil)
	c.Check(consolidationOutput(tx("not a memo", cardanorpc.TxOutput{Address: vault, Amount: 7}), vault), IsNil)
	c.Check(consolidationOutput(tx("OUT:ABCD", cardanorpc.TxOutput{Address: vault, Amount: 7}), vault), IsNil)
	c.Check(consolidationOutput(tx("consolidate", cardanorpc.TxOutput{Address: other, Amount: 7}), vault), IsNil)
	c.Check(consolidationOutput(tx("consolidate", cardanorpc.TxOutput{Address: vault, Amount: 7}, cardanorpc.TxOutput{Address: other, Amount: 1}), vault), IsNil)
	c.Check(consolidationOutput(tx("consolidate"), vault), IsNil)
	c.Check(consolidationOutput(tx("consolidate", cardanorpc.TxOutput{Address: vault, Amount: 0}), vault), IsNil)
}

// newFetchTxsTestClient returns a Client wired for FetchTxs tests: the given RPC
// mock, an in-memory temporal storage, and asgardAddr as the only vault address.
func newFetchTxsTestClient(c *C, rpc cardanorpc.RpcClient, asgardAddr string) *Client {
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	temporalStorage, err := utxo.NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	client := &Client{
		rpc:                   rpc,
		network:               cardano.NetworkMainNet,
		currentBlockHeight:    atomic.NewUint64(0),
		fees:                  &cardanorpc.ProtocolOut{MinFeeConstant: 1, MinFeeCoefficient: 2},
		consolidateInProgress: atomic.NewBool(true),
		logger:                zerolog.New(io.Discard),
		temporalStorage:       temporalStorage,
		vaultUTXOs:            newVaultUTXOStore(db),
		cfg: config.BifrostChainConfiguration{
			BlockScanner: config.BifrostBlockScannerConfiguration{ObservationFlexibilityBlocks: 5, MaxReorgRescanBlocks: 10},
		},
	}
	client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{common.Address(asgardAddr)},
		FetchedAt: time.Now(),
	})
	// Unless the test drives seeding itself, start from a complete vault index so
	// only the lookup filter is under test.
	if m, ok := rpc.(*mockCardanoRPC); !ok || m.getUtxosForAddressFn == nil {
		c.Assert(client.vaultUTXOs.seed(common.Address(asgardAddr), nil, 0), IsNil)
	}
	client.setNetworkFeeCache()
	client.lastFeeRate.Store(client.networkFeeRate.Load())
	return client
}

func (s *CardanoSuite) TestFetchTxs_SkipsSenderLookupForUnrelatedTxs(c *C) {
	// The sender lookup fetches a whole block on the sidecar, so it must only run
	// for txs that can involve a vault: an output paying a vault, or a
	// vault-originated protocol memo. Unrelated txs, including ones carrying a
	// CIP-20 message, must not trigger it.
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, userAddr := newEd25519PubKey(c, "user")
	_, _, otherAddr := newEd25519PubKey(c, "other")
	outHash := strings.Repeat("ab", 32)

	block := &cardanorpc.BlockResponse{
		Height: 101,
		Hash:   "block-hash-101",
		Transactions: []cardanorpc.TxResponse{
			// unrelated, no memo
			{Hash: "tx-unrelated", Inputs: []cardanorpc.TxInput{{Hash: "input-unrelated"}}, Outputs: []cardanorpc.TxOutput{{Address: otherAddr, Amount: 1_000_000}}},
			// unrelated, CIP-20 message
			{Hash: "tx-cip20", Inputs: []cardanorpc.TxInput{{Hash: "input-cip20"}}, Outputs: []cardanorpc.TxOutput{{Address: otherAddr, Amount: 1_000_000}}, Memo: "Minswap: Swap Exact In Order"},
			// unrelated, inbound-type memo but paying no vault
			{Hash: "tx-swap-no-vault", Inputs: []cardanorpc.TxInput{{Hash: "input-swap-no-vault"}}, Outputs: []cardanorpc.TxOutput{{Address: otherAddr, Amount: 1_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
			// vault inbound
			{Hash: "tx-inbound", Inputs: []cardanorpc.TxInput{{Hash: "input-user"}}, Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 5_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr, Fee: 200},
			// vault outbound with no change output: only its memo marks it
			{Hash: "tx-outbound", Inputs: []cardanorpc.TxInput{{Hash: "input-asgard"}}, Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 3_000_000}}, Memo: "OUT:" + outHash, Fee: 150},
		},
	}

	var lookups []string
	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(uint64) (*cardanorpc.BlockResponse, error) { return block, nil },
		getTransactionFn: func(hash string) (*cardanorpc.GetTransactionOut, error) {
			lookups = append(lookups, hash)
			switch hash {
			case "input-user":
				return &cardanorpc.GetTransactionOut{Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 10_000_000}}}, nil
			case "input-asgard":
				return &cardanorpc.GetTransactionOut{Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 10_000_000}}}, nil
			default:
				return nil, errors.New("unexpected lookup")
			}
		},
	}
	client := newFetchTxsTestClient(c, mockRPC, asgardAddr)

	out, err := client.FetchTxs(101, 200)
	c.Assert(err, IsNil)
	c.Assert(lookups, DeepEquals, []string{"input-user", "input-asgard"})
	c.Assert(len(out.TxArray), Equals, 2)
	c.Assert(out.TxArray[0].Tx, Equals, "tx-inbound")
	c.Assert(out.TxArray[0].Sender, Equals, userAddr)
	c.Assert(out.TxArray[0].To, Equals, asgardAddr)
	c.Assert(out.TxArray[1].Tx, Equals, "tx-outbound")
	c.Assert(out.TxArray[1].Sender, Equals, asgardAddr)
	c.Assert(out.TxArray[1].To, Equals, userAddr)
}

func (s *CardanoSuite) TestFetchTxs_TransientLookupErrorFailsBlock(c *C) {
	// A transient sidecar error on any candidate must fail the whole block so the
	// scanner retries it, and must not mark the block's earlier txs as observed:
	// the retry has to report all of them.
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, userAddr := newEd25519PubKey(c, "user")

	block := &cardanorpc.BlockResponse{
		Height: 101,
		Hash:   "block-hash-101",
		Transactions: []cardanorpc.TxResponse{
			{Hash: "tx-inbound-1", Inputs: []cardanorpc.TxInput{{Hash: "input-1"}}, Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 5_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
			{Hash: "tx-inbound-2", Inputs: []cardanorpc.TxInput{{Hash: "input-2"}}, Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 6_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
		},
	}

	sidecarDown := true
	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(uint64) (*cardanorpc.BlockResponse, error) { return block, nil },
		getTransactionFn: func(hash string) (*cardanorpc.GetTransactionOut, error) {
			if hash == "input-2" && sidecarDown {
				return nil, &cardano.RpcError{Msg: "internal server error", Details: "protocol is shutting down"}
			}
			return &cardanorpc.GetTransactionOut{Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 10_000_000}}}, nil
		},
	}
	client := newFetchTxsTestClient(c, mockRPC, asgardAddr)

	out, err := client.FetchTxs(101, 200)
	c.Assert(err, NotNil)
	c.Assert(err.Error(), Matches, ".*fail to get input tx input-2.*protocol is shutting down.*")
	c.Assert(len(out.TxArray), Equals, 0)

	sidecarDown = false
	out, err = client.FetchTxs(101, 200)
	c.Assert(err, IsNil)
	c.Assert(len(out.TxArray), Equals, 2)
	c.Assert(out.TxArray[0].Tx, Equals, "tx-inbound-1")
	c.Assert(out.TxArray[1].Tx, Equals, "tx-inbound-2")
}

func (s *CardanoSuite) TestFetchTxs_InputNotFoundSkipsTx(c *C) {
	// A definitive "transaction not found" cannot be fixed by retrying, so that tx
	// is skipped and the rest of the block is still reported.
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, userAddr := newEd25519PubKey(c, "user")

	block := &cardanorpc.BlockResponse{
		Height: 101,
		Hash:   "block-hash-101",
		Transactions: []cardanorpc.TxResponse{
			{Hash: "tx-unresolvable", Inputs: []cardanorpc.TxInput{{Hash: "input-missing"}}, Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 5_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
			{Hash: "tx-inbound", Inputs: []cardanorpc.TxInput{{Hash: "input-user"}}, Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 6_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
		},
	}
	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(uint64) (*cardanorpc.BlockResponse, error) { return block, nil },
		getTransactionFn: func(hash string) (*cardanorpc.GetTransactionOut, error) {
			if hash == "input-missing" {
				return nil, &cardano.RpcError{Msg: "transaction not found"}
			}
			return &cardanorpc.GetTransactionOut{Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 10_000_000}}}, nil
		},
	}
	client := newFetchTxsTestClient(c, mockRPC, asgardAddr)

	out, err := client.FetchTxs(101, 200)
	c.Assert(err, IsNil)
	c.Assert(len(out.TxArray), Equals, 1)
	c.Assert(out.TxArray[0].Tx, Equals, "tx-inbound")
}

func (s *CardanoSuite) TestFetchTxs_SenderLookupRetriesAreBounded(c *C) {
	// The sidecar answers deterministic failures with the same generic 500 as
	// transient ones, so a lookup that never succeeds must not wedge the scanner:
	// the block fails MaxSenderLookupRetries times, then completes without that tx.
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, userAddr := newEd25519PubKey(c, "user")

	block := func(height uint64) *cardanorpc.BlockResponse {
		return &cardanorpc.BlockResponse{
			Height: height,
			Hash:   "block-hash",
			Transactions: []cardanorpc.TxResponse{
				{Hash: "tx-poison", Inputs: []cardanorpc.TxInput{{Hash: "input-poison"}}, Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 5_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
				{Hash: "tx-inbound", Inputs: []cardanorpc.TxInput{{Hash: "input-user"}}, Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 6_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
			},
		}
	}
	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(height uint64) (*cardanorpc.BlockResponse, error) { return block(height), nil },
		getTransactionFn: func(hash string) (*cardanorpc.GetTransactionOut, error) {
			if hash == "input-poison" {
				return nil, &cardano.RpcError{Msg: "internal server error"}
			}
			return &cardanorpc.GetTransactionOut{Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 10_000_000}}}, nil
		},
	}
	client := newFetchTxsTestClient(c, mockRPC, asgardAddr)

	for i := 0; i < MaxSenderLookupRetries; i++ {
		out, err := client.FetchTxs(101, 200)
		c.Assert(err, NotNil)
		c.Assert(err.Error(), Matches, ".*fail to get input tx input-poison.*internal server error.*")
		c.Assert(len(out.TxArray), Equals, 0)
	}
	out, err := client.FetchTxs(101, 200)
	c.Assert(err, IsNil)
	c.Assert(len(out.TxArray), Equals, 1)
	c.Assert(out.TxArray[0].Tx, Equals, "tx-inbound")

	// The budget is per height: the next block retries again.
	_, err = client.FetchTxs(102, 200)
	c.Assert(err, NotNil)
}

func (s *CardanoSuite) TestFetchTxs_MemolessVaultSpendObserved(c *C) {
	// A vault spend that pays only a non-vault address and carries no protocol
	// memo (a drain with compromised keys) must still be observed as an outbound
	// from the vault, so MAYAChain slashes it. It is recognised by spending a vault
	// UTXO: one loaded when the vault was first seen, or one created by a scanned
	// block. The second is exactly what the sidecar's tip UTXO set no longer
	// contains once the scanner reaches the spending block.
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, userAddr := newEd25519PubKey(c, "user")
	_, _, attackerAddr := newEd25519PubKey(c, "attacker")

	blocks := map[uint64]*cardanorpc.BlockResponse{
		101: {Height: 101, Hash: "block-hash-101", Transactions: []cardanorpc.TxResponse{
			{Hash: "tx-fund", Inputs: []cardanorpc.TxInput{{Hash: "input-user"}}, Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 1_000_000}, {Address: asgardAddr, Amount: 50_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
		}},
		102: {Height: 102, Hash: "block-hash-102", Transactions: []cardanorpc.TxResponse{
			// spends the vault UTXO tx-fund created in block 101, no memo
			{Hash: "tx-drain-1", Inputs: []cardanorpc.TxInput{{Hash: "tx-fund", Index: 1}}, Outputs: []cardanorpc.TxOutput{{Address: attackerAddr, Amount: 49_000_000}}, Fee: 170},
			// spends a vault UTXO that predates the index, CIP-20 message only
			{Hash: "tx-drain-2", Inputs: []cardanorpc.TxInput{{Hash: "seeded-utxo", Index: 2}}, Outputs: []cardanorpc.TxOutput{{Address: attackerAddr, Amount: 7_000_000}}, Memo: "gm", Fee: 170},
			{Hash: "tx-flaky", Inputs: []cardanorpc.TxInput{{Hash: "input-flaky"}}, Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 5_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
		}},
	}
	flaky := true
	var seeded []string
	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(height uint64) (*cardanorpc.BlockResponse, error) { return blocks[height], nil },
		getUtxosForAddressFn: func(in *cardanorpc.GetUtxosForAddressIn) (cardanorpc.GetUtxosForAddressOut, error) {
			addr, err := in.Address.Bech32String(cardano.NetworkMainNet)
			c.Assert(err, IsNil)
			seeded = append(seeded, addr)
			// the tip set: tx-fund#1 is already spent there
			return cardanorpc.GetUtxosForAddressOut{{TxHash: "seeded-utxo", Index: 2, Address: asgardAddr, Amount: 7_000_000}}, nil
		},
		getTransactionFn: func(hash string) (*cardanorpc.GetTransactionOut, error) {
			switch hash {
			case "tx-fund":
				return &cardanorpc.GetTransactionOut{Outputs: blocks[101].Transactions[0].Outputs}, nil
			case "seeded-utxo":
				return &cardanorpc.GetTransactionOut{Outputs: []cardanorpc.TxOutput{{}, {}, {Address: asgardAddr, Amount: 7_000_000}}}, nil
			case "input-flaky":
				if flaky {
					return nil, &cardano.RpcError{Msg: "internal server error"}
				}
			}
			return &cardanorpc.GetTransactionOut{Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 100_000_000}}}, nil
		},
	}
	client := newFetchTxsTestClient(c, mockRPC, asgardAddr)

	out, err := client.FetchTxs(101, 200)
	c.Assert(err, IsNil)
	c.Assert(len(out.TxArray), Equals, 1)
	c.Assert(seeded, DeepEquals, []string{asgardAddr})

	// A failed attempt at block 102 must not lose its vault inputs for the retry.
	_, err = client.FetchTxs(102, 200)
	c.Assert(err, NotNil)
	flaky = false
	out, err = client.FetchTxs(102, 200)
	c.Assert(err, IsNil)
	c.Assert(len(out.TxArray), Equals, 3)
	c.Assert(out.TxArray[0].Tx, Equals, "tx-drain-1")
	c.Assert(out.TxArray[0].Sender, Equals, asgardAddr)
	c.Assert(out.TxArray[0].To, Equals, attackerAddr)
	c.Assert(out.TxArray[0].Memo, Equals, "")
	c.Assert(out.TxArray[1].Tx, Equals, "tx-drain-2")
	c.Assert(out.TxArray[1].Sender, Equals, asgardAddr)
	c.Assert(out.TxArray[1].To, Equals, attackerAddr)
	c.Assert(out.TxArray[2].Tx, Equals, "tx-flaky")
	// each vault address is seeded once
	c.Assert(seeded, DeepEquals, []string{asgardAddr})
}

func (s *CardanoSuite) TestVaultUTXOStore_PruneKeepsUnspentAndRecentSpends(c *C) {
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	store := newVaultUTXOStore(db)
	in := func(hash string) cardanorpc.TxInput { return cardanorpc.TxInput{Hash: hash} }

	for _, h := range []string{"unspent", "old-spend", "recent-spend"} {
		c.Assert(store.add(h, 0), IsNil)
	}
	c.Assert(store.markSpent([]cardanorpc.TxInput{in("old-spend")}, 90), IsNil)
	c.Assert(store.markSpent([]cardanorpc.TxInput{in("recent-spend")}, 100), IsNil)
	// a rescan of the creating block does not clear the spent mark
	c.Assert(store.add("old-spend", 0), IsNil)
	c.Assert(store.pruneSpentBefore(100), IsNil)

	for hash, want := range map[string]bool{"unspent": true, "old-spend": false, "recent-spend": true} {
		has, hasErr := store.has(in(hash))
		c.Assert(hasErr, IsNil)
		c.Assert(has, Equals, want, Commentf(hash))
	}
}

// failingAsgardBridge is a bridge whose vault query always fails.
type failingAsgardBridge struct {
	mayaclient.MayachainBridge
}

func (failingAsgardBridge) GetAsgardPubKeys() ([]mayaclient.PubKeyContractAddressPair, error) {
	return nil, errors.New("mayanode unreachable")
}

func (s *CardanoSuite) TestFetchTxs_AsgardFetchFailureWithoutCacheFailsBlock(c *C) {
	// Without the vault set every output would look non-vault and the block's
	// inbounds would be dropped, so a failed fetch with nothing cached must fail
	// the block instead.
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, userAddr := newEd25519PubKey(c, "user")

	block := &cardanorpc.BlockResponse{
		Height: 101,
		Hash:   "block-hash-101",
		Transactions: []cardanorpc.TxResponse{
			{Hash: "tx-inbound", Inputs: []cardanorpc.TxInput{{Hash: "input-user"}}, Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 5_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
		},
	}
	var lookups int
	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(uint64) (*cardanorpc.BlockResponse, error) { return block, nil },
		getTransactionFn: func(string) (*cardanorpc.GetTransactionOut, error) {
			lookups++
			return &cardanorpc.GetTransactionOut{Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 10_000_000}}}, nil
		},
	}
	client := newFetchTxsTestClient(c, mockRPC, asgardAddr)
	client.bridge = failingAsgardBridge{}
	// no vault set cached yet, so FetchTxs has to query the bridge
	client.asgardCache.Store(nil)

	out, err := client.FetchTxs(101, 200)
	c.Assert(err, NotNil)
	c.Assert(err.Error(), Matches, ".*fail to get asgard addresses at height 101.*mayanode unreachable.*")
	c.Assert(len(out.TxArray), Equals, 0)
	c.Assert(lookups, Equals, 0)
}

func (s *CardanoSuite) TestFetchTxs_AsgardFetchFailureWithStaleCacheFailsBlock(c *C) {
	// A stale vault set can miss a vault that became active since the last
	// refresh, so a failed fetch fails the block even while a vault set is cached.
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, userAddr := newEd25519PubKey(c, "user")

	block := &cardanorpc.BlockResponse{
		Height: 101,
		Hash:   "block-hash-101",
		Transactions: []cardanorpc.TxResponse{
			{Hash: "tx-inbound", Inputs: []cardanorpc.TxInput{{Hash: "input-user"}}, Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 5_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
		},
	}
	var lookups int
	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(uint64) (*cardanorpc.BlockResponse, error) { return block, nil },
		getTransactionFn: func(string) (*cardanorpc.GetTransactionOut, error) {
			lookups++
			return &cardanorpc.GetTransactionOut{Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 10_000_000}}}, nil
		},
	}
	client := newFetchTxsTestClient(c, mockRPC, asgardAddr)
	client.bridge = failingAsgardBridge{}
	// expire the cached vault set so FetchTxs has to query the bridge
	client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{common.Address(asgardAddr)},
		FetchedAt: time.Now().Add(-time.Hour),
	})

	out, err := client.FetchTxs(101, 200)
	c.Assert(err, NotNil)
	c.Assert(err.Error(), Matches, ".*fail to get asgard addresses at height 101.*mayanode unreachable.*")
	c.Assert(len(out.TxArray), Equals, 0)
	c.Assert(lookups, Equals, 0)
}

func (s *CardanoSuite) TestFetchTxs_DepositToNewVaultRetriedAfterAsgardRecovery(c *C) {
	// A deposit to a vault that became active after the last successful refresh
	// must not be skipped: the block fails until the vault set is refreshed, and
	// the retry observes the deposit.
	_, _, oldVault := newEd25519PubKey(c, "asgard-old")
	_, _, newVault := newEd25519PubKey(c, "asgard-new")
	_, _, userAddr := newEd25519PubKey(c, "user")

	block := &cardanorpc.BlockResponse{
		Height: 101,
		Hash:   "block-hash-101",
		Transactions: []cardanorpc.TxResponse{
			{Hash: "tx-inbound", Inputs: []cardanorpc.TxInput{{Hash: "input-user"}}, Outputs: []cardanorpc.TxOutput{{Address: newVault, Amount: 5_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
		},
	}
	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(uint64) (*cardanorpc.BlockResponse, error) { return block, nil },
		getTransactionFn: func(string) (*cardanorpc.GetTransactionOut, error) {
			return &cardanorpc.GetTransactionOut{Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 10_000_000}}}, nil
		},
	}
	client := newFetchTxsTestClient(c, mockRPC, oldVault)
	client.bridge = failingAsgardBridge{}
	// the last refresh predates the new vault and has expired
	client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{common.Address(oldVault)},
		FetchedAt: time.Now().Add(-time.Hour),
	})

	out, err := client.FetchTxs(101, 200)
	c.Assert(err, NotNil)
	c.Assert(err.Error(), Matches, ".*fail to get asgard addresses at height 101.*mayanode unreachable.*")
	c.Assert(len(out.TxArray), Equals, 0)

	// MAYANode recovers and the refreshed vault set holds both vaults
	client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{common.Address(oldVault), common.Address(newVault)},
		FetchedAt: time.Now(),
	})
	out, err = client.FetchTxs(101, 200)
	c.Assert(err, IsNil)
	c.Assert(len(out.TxArray), Equals, 1)
	c.Assert(out.TxArray[0].Tx, Equals, "tx-inbound")
	c.Assert(out.TxArray[0].To, Equals, newVault)
}

func (s *CardanoSuite) TestGetAsgardAddressesKeepsStaleCacheOnError(c *C) {
	// A failed asgard read must return the last known addresses, not drop them.
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, userAddr := newEd25519PubKey(c, "user")
	client := newFetchTxsTestClient(c, &mockCardanoRPC{}, asgardAddr)
	client.bridge = failingAsgardBridge{}
	stale := []common.Address{common.Address(asgardAddr)}
	client.asgardCache.Store(&utxo.AsgardCache{Addresses: stale, FetchedAt: time.Now().Add(-time.Hour)})

	addresses, err := client.getAsgardAddresses()
	c.Assert(err, NotNil)
	c.Assert(addresses, DeepEquals, stale)
	c.Assert(client.asgardCache.Load().Addresses, DeepEquals, stale)
	c.Assert(client.isAsgardAddress(asgardAddr), Equals, true)
	c.Assert(client.isAsgardAddress(userAddr), Equals, false)

	// without any cached list nothing is a vault
	client.asgardCache.Store(nil)
	addresses, err = client.getAsgardAddresses()
	c.Assert(err, NotNil)
	c.Assert(addresses, HasLen, 0)
	c.Assert(client.isAsgardAddress(asgardAddr), Equals, false)
}

func (s *CardanoSuite) TestOnObservedTxInUsesStaleAsgardCache(c *C) {
	// A vault spend observed while MAYANode cannot be read must still be tracked
	// as a self transaction, not as a customer one.
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, userAddr := newEd25519PubKey(c, "user")
	client := newFetchTxsTestClient(c, &mockCardanoRPC{}, asgardAddr)
	client.bridge = failingAsgardBridge{}
	client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{common.Address(asgardAddr)},
		FetchedAt: time.Now().Add(-time.Hour),
	})

	client.OnObservedTxIn(stypes.TxInItem{Tx: "tx-vault-spend", Sender: asgardAddr, To: userAddr}, 101)
	client.OnObservedTxIn(stypes.TxInItem{Tx: "tx-customer", Sender: userAddr, To: asgardAddr}, 101)

	blockMeta, err := client.temporalStorage.GetBlockMeta(101)
	c.Assert(err, IsNil)
	c.Assert(blockMeta, NotNil)
	c.Assert(blockMeta.SelfTransactions, DeepEquals, []string{"tx-vault-spend"})
	c.Assert(blockMeta.CustomerTransactions, DeepEquals, []string{"tx-customer"})
	c.Assert(client.isSelfTransaction("tx-vault-spend"), Equals, true)
}

func (s *CardanoSuite) TestFetchTxs_SenderLookupRetriesArePerTx(c *C) {
	// One tx giving up must not use up the retries of another tx in the same
	// block: a vault inbound that fails once after that is still retried.
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, userAddr := newEd25519PubKey(c, "user")

	blk := &cardanorpc.BlockResponse{
		Height: 101,
		Hash:   "block-hash",
		Transactions: []cardanorpc.TxResponse{
			{Hash: "tx-poison", Inputs: []cardanorpc.TxInput{{Hash: "input-poison"}}, Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 5_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
			{Hash: "tx-inbound", Inputs: []cardanorpc.TxInput{{Hash: "input-flaky"}}, Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 6_000_000}}, Memo: "SWAP:ADA.ADA:" + userAddr},
		},
	}
	flakyFailures := 0
	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(uint64) (*cardanorpc.BlockResponse, error) { return blk, nil },
		getTransactionFn: func(hash string) (*cardanorpc.GetTransactionOut, error) {
			switch hash {
			case "input-poison":
				return nil, &cardano.RpcError{Msg: "internal server error"}
			case "input-flaky":
				if flakyFailures == 0 {
					flakyFailures++
					return nil, &cardano.RpcError{Msg: "internal server error"}
				}
			}
			return &cardanorpc.GetTransactionOut{Outputs: []cardanorpc.TxOutput{{Address: userAddr, Amount: 10_000_000}}}, nil
		},
	}
	client := newFetchTxsTestClient(c, mockRPC, asgardAddr)

	for i := 0; i < MaxSenderLookupRetries; i++ {
		_, err := client.FetchTxs(101, 200)
		c.Assert(err, NotNil)
	}
	// tx-poison gives up; tx-inbound now fails for the first time and is retried.
	_, err := client.FetchTxs(101, 200)
	c.Assert(err, NotNil)
	c.Assert(err.Error(), Matches, ".*input-flaky.*")
	out, err := client.FetchTxs(101, 200)
	c.Assert(err, IsNil)
	c.Assert(len(out.TxArray), Equals, 1)
	c.Assert(out.TxArray[0].Tx, Equals, "tx-inbound")
}

func (s *CardanoSuite) TestFetchTxs_IncompleteVaultIndexLooksUpEveryTx(c *C) {
	// The seed is the vault's UTXO set at the tip, so a UTXO created before the
	// scanned height and spent before the seed is not in the index. Until the
	// scanner passes the seed horizon, and while a seed keeps failing, every tx
	// with inputs gets the sender lookup so such a spend is still observed.
	_, _, asgardAddr := newEd25519PubKey(c, "asgard")
	_, _, attackerAddr := newEd25519PubKey(c, "attacker")
	_, _, otherAddr := newEd25519PubKey(c, "other")

	blocks := map[uint64]*cardanorpc.BlockResponse{}
	for h := uint64(100); h <= 130; h++ {
		blocks[h] = &cardanorpc.BlockResponse{Height: h, Hash: fmt.Sprintf("block-%d", h), Transactions: []cardanorpc.TxResponse{
			// spends an old vault UTXO that is gone from the tip set; no memo
			{Hash: fmt.Sprintf("tx-drain-%d", h), Inputs: []cardanorpc.TxInput{{Hash: "old-vault-utxo"}}, Outputs: []cardanorpc.TxOutput{{Address: attackerAddr, Amount: 9_000_000}}, Fee: 170},
			// unrelated
			{Hash: fmt.Sprintf("tx-other-%d", h), Inputs: []cardanorpc.TxInput{{Hash: "input-other"}}, Outputs: []cardanorpc.TxOutput{{Address: otherAddr, Amount: 1_000_000}}},
		}}
	}
	seedFails := true
	var lookups []string
	mockRPC := &mockCardanoRPC{
		getBlockByHeightFn: func(height uint64) (*cardanorpc.BlockResponse, error) { return blocks[height], nil },
		getHeightFn:        func() (*cardanorpc.GetHeightOut, error) { return &cardanorpc.GetHeightOut{Height: 110}, nil },
		getUtxosForAddressFn: func(*cardanorpc.GetUtxosForAddressIn) (cardanorpc.GetUtxosForAddressOut, error) {
			if seedFails {
				return nil, &cardano.RpcError{Msg: "internal server error"}
			}
			return cardanorpc.GetUtxosForAddressOut{}, nil
		},
		getTransactionFn: func(hash string) (*cardanorpc.GetTransactionOut, error) {
			lookups = append(lookups, hash)
			if hash == "old-vault-utxo" {
				return &cardanorpc.GetTransactionOut{Outputs: []cardanorpc.TxOutput{{Address: asgardAddr, Amount: 9_000_170}}}, nil
			}
			return &cardanorpc.GetTransactionOut{Outputs: []cardanorpc.TxOutput{{Address: otherAddr, Amount: 2_000_000}}}, nil
		},
	}
	client := newFetchTxsTestClient(c, mockRPC, asgardAddr)

	// Seed fails: the index is incomplete, so the drain is still looked up.
	out, err := client.FetchTxs(100, 200)
	c.Assert(err, IsNil)
	c.Assert(len(out.TxArray), Equals, 1)
	c.Assert(out.TxArray[0].Tx, Equals, "tx-drain-100")
	c.Assert(out.TxArray[0].Sender, Equals, asgardAddr)

	// Seed succeeds at sidecar height 110: horizon 110 + 10 (reorg window).
	seedFails = false
	for _, h := range []int64{101, 120} {
		out, err = client.FetchTxs(h, 200)
		c.Assert(err, IsNil)
		c.Assert(len(out.TxArray), Equals, 1, Commentf("height %d", h))
		c.Assert(out.TxArray[0].Sender, Equals, asgardAddr)
	}

	// Past the horizon the index is trusted: unindexed inputs are not looked up.
	lookups = nil
	out, err = client.FetchTxs(121, 200)
	c.Assert(err, IsNil)
	c.Assert(len(out.TxArray), Equals, 0)
	c.Assert(lookups, HasLen, 0)
}
