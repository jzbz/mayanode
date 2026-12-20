package zcash

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/blang/semver"
	"github.com/btcsuite/btcd/btcec"
	"github.com/hashicorp/go-multierror"
	"github.com/rs/zerolog"

	"github.com/syndtr/goleveldb/leveldb"
	. "gopkg.in/check.v1"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	sharedtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/blame"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type consolidationTestClient struct {
	signErr, broadcastErr     error
	signed, checkpoint        []byte
	signCalls, broadcastCalls int
	receivedTx                stypes.TxOutItem
	receivedHeight            int64
	receivedBytes             []byte
}

func (c *consolidationTestClient) SignTx(tx stypes.TxOutItem, height int64) ([]byte, []byte, *stypes.TxInItem, error) {
	c.signCalls++
	c.receivedTx, c.receivedHeight = tx, height
	return c.signed, c.checkpoint, nil, c.signErr
}

func (c *consolidationTestClient) BroadcastTx(tx stypes.TxOutItem, payload []byte) (string, error) {
	c.broadcastCalls++
	c.receivedTx = tx
	c.receivedBytes = append([]byte(nil), payload...)
	return "known-transaction", c.broadcastErr
}

type consolidationFaultStorage struct {
	consolidationAttemptStorage
	getErr, setErr, deleteErr, reservationErr error
	writes                                    int
}

func (s *consolidationFaultStorage) GetConsolidationAttempt(vault string) ([]byte, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	return s.consolidationAttemptStorage.GetConsolidationAttempt(vault)
}

func (s *consolidationFaultStorage) SetConsolidationAttempt(vault string, body []byte) error {
	s.writes++
	if s.setErr != nil {
		return s.setErr
	}
	return s.consolidationAttemptStorage.SetConsolidationAttempt(vault, body)
}

func (s *consolidationFaultStorage) DeleteConsolidationAttempt(vault string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	return s.consolidationAttemptStorage.DeleteConsolidationAttempt(vault)
}

func (s *consolidationFaultStorage) DeletePendingTxUtxos(key string, expectedID ...string) error {
	if s.reservationErr != nil {
		return s.reservationErr
	}
	return s.consolidationAttemptStorage.DeletePendingTxUtxos(key, expectedID...)
}

func openConsolidationTestStore(t *testing.T, path string) (*utxo.TemporalStorage, *leveldb.DB) {
	t.Helper()
	db, err := leveldb.OpenFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := utxo.NewTemporalStorage(db, 0)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	return store, db
}

func testConsolidationAttempt() *consolidationAttempt {
	types2.SetupConfigForTest()
	return &consolidationAttempt{
		TxOutItem: stypes.TxOutItem{
			Chain: common.ZECChain, VaultPubKey: types2.GetRandomPubKey(),
			Memo: "consolidate", Coins: common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(100000))),
		},
		MayaHeight: 1234, Checkpoint: []byte("original consolidation seed"),
	}
}

func TestConsolidationRetrySurvivesRestart(t *testing.T) {
	for _, hasSignedBytes := range []bool{false, true} {
		t.Run(fmt.Sprintf("signed=%v", hasSignedBytes), func(t *testing.T) {
			path := t.TempDir()
			store, db := openConsolidationTestStore(t, path)
			attempt := testConsolidationAttempt()
			if err := saveConsolidationAttempt(store, attempt); err != nil {
				t.Fatal(err)
			}
			client := &consolidationTestClient{signErr: errors.New("TSS unavailable"), checkpoint: []byte("returned original seed"), broadcastErr: errors.New("ambiguous send")}
			if hasSignedBytes {
				client.signed = []byte("exact signed consolidation")
				client.signErr = nil
			}
			if err := replayConsolidation(store, attempt, client.SignTx, client.BroadcastTx); err == nil {
				t.Fatal("expected retryable error")
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			store, db = openConsolidationTestStore(t, path)
			defer db.Close()
			saved, err := loadConsolidationAttempt(store, attempt.TxOutItem.VaultPubKey)
			if err != nil || saved == nil {
				t.Fatalf("missing attempt: %+v %v", saved, err)
			}
			if !bytes.Equal(saved.Checkpoint, client.checkpoint) || saved.MayaHeight != 1234 {
				t.Fatalf("lost immutable attempt: %+v", saved)
			}
			if !bytes.Equal(saved.SignedTx, client.signed) {
				t.Fatal("lost exact signed bytes")
			}
			retry := &consolidationTestClient{signed: []byte("newly completed signature")}
			if err := replayConsolidation(store, saved, retry.SignTx, retry.BroadcastTx); err != nil {
				t.Fatal(err)
			}
			if hasSignedBytes {
				if retry.signCalls != 0 || !bytes.Equal(retry.receivedBytes, client.signed) {
					t.Fatal("saved signed transaction was replaced")
				}
			} else if retry.signCalls != 1 || retry.receivedHeight != 1234 {
				t.Fatal("checkpoint retry changed the signing round")
			}
			if !bytes.Equal(retry.receivedTx.Checkpoint, client.checkpoint) {
				t.Fatal("checkpoint was not passed into retry")
			}
			if body, err := store.GetConsolidationAttempt(attempt.TxOutItem.VaultPubKey.String()); err != nil || len(body) != 0 {
				t.Fatalf("completed attempt retained: %s %v", body, err)
			}
		})
	}
}

func TestConsolidationPersistenceFailurePreventsBroadcast(t *testing.T) {
	store, db := openConsolidationTestStore(t, t.TempDir())
	defer db.Close()
	attempt := testConsolidationAttempt()
	if err := saveConsolidationAttempt(store, attempt); err != nil {
		t.Fatal(err)
	}
	failing := &consolidationFaultStorage{consolidationAttemptStorage: store, setErr: errors.New("disk unavailable")}
	client := &consolidationTestClient{signed: []byte("signed payload"), checkpoint: []byte("returned checkpoint")}
	if err := replayConsolidation(failing, attempt, client.SignTx, client.BroadcastTx); err == nil {
		t.Fatal("expected write failure")
	}
	if client.broadcastCalls != 0 {
		t.Fatal("broadcast before durable signed-payload write")
	}
	saved, err := loadConsolidationAttempt(store, attempt.TxOutItem.VaultPubKey)
	if err != nil || saved == nil || len(saved.SignedTx) != 0 || !bytes.Equal(saved.Checkpoint, testConsolidationAttempt().Checkpoint) {
		t.Fatalf("old attempt lost: %+v %v", saved, err)
	}
	// A crash loses the fresh bytes, but the pre-sign checkpoint remains and
	// produces the same transaction instead of selecting new inputs.
	retry := &consolidationTestClient{signed: client.signed}
	if err := replayConsolidation(store, saved, retry.SignTx, retry.BroadcastTx); err != nil {
		t.Fatal(err)
	}
	if retry.receivedHeight != 1234 || retry.broadcastCalls != 1 {
		t.Fatal("failed to resume original attempt")
	}
}

func TestConsolidationExpiryAndDeletionFailure(t *testing.T) {
	for _, signed := range []bool{false, true} {
		store, db := openConsolidationTestStore(t, t.TempDir())
		attempt := testConsolidationAttempt()
		if signed {
			attempt.SignedTx = []byte("expired signed payload")
		}
		if err := saveConsolidationAttempt(store, attempt); err != nil {
			t.Fatal(err)
		}
		failing := &consolidationFaultStorage{consolidationAttemptStorage: store, deleteErr: errors.New("delete unavailable")}
		expired := fmt.Errorf("expired: %w", sharedtypes.ErrTxExpired)
		client := &consolidationTestClient{signErr: expired, broadcastErr: expired}
		if err := replayConsolidation(failing, attempt, client.SignTx, client.BroadcastTx); !errors.Is(err, sharedtypes.ErrTxExpired) {
			t.Fatalf("lost expiry: %v", err)
		}
		if failing.writes != 0 {
			t.Fatal("expiry rewrote retry state")
		}
		saved, err := loadConsolidationAttempt(store, attempt.TxOutItem.VaultPubKey)
		if err != nil || saved == nil {
			t.Fatal("failed deletion lost attempt")
		}
		failing.deleteErr = nil
		if err = replayConsolidation(failing, saved, client.SignTx, client.BroadcastTx); !errors.Is(err, sharedtypes.ErrTxExpired) {
			t.Fatal(err)
		}
		if body, err := store.GetConsolidationAttempt(attempt.TxOutItem.VaultPubKey.String()); err != nil || len(body) != 0 {
			t.Fatal("expired attempt was not retired")
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConsolidationUnknownStateBlocksReplacement(t *testing.T) {
	store, db := openConsolidationTestStore(t, t.TempDir())
	defer db.Close()
	vault := testConsolidationAttempt().TxOutItem.VaultPubKey
	for _, body := range [][]byte{[]byte("invalid json"), []byte(`{}`)} {
		if err := store.SetConsolidationAttempt(vault.String(), body); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConsolidationAttempt(store, vault); err == nil {
			t.Fatal("accepted corrupt attempt")
		}
		got, err := store.GetConsolidationAttempt(vault.String())
		if err != nil || !bytes.Equal(got, body) {
			t.Fatal("unknown attempt was erased")
		}
	}
	failing := &consolidationFaultStorage{consolidationAttemptStorage: store, getErr: errors.New("read unavailable")}
	if _, err := loadConsolidationAttempt(failing, vault); err == nil {
		t.Fatal("ignored read failure")
	}
}

type firstConsolidationWriteFailure struct {
	storage
	calls int
}

func (s *firstConsolidationWriteFailure) SetConsolidationAttempt(string, []byte) error {
	s.calls++
	return errors.New("first checkpoint write failed")
}

func (s *ZcashSuite) TestConsolidationPersistsCheckpointBeforeSigning(c *C) {
	oldStorage, oldSigner := s.client.temporalStorage, s.client.ksWrapper
	defer func() { s.client.temporalStorage = oldStorage; s.client.ksWrapper = oldSigner }()
	failing := &firstConsolidationWriteFailure{storage: oldStorage}
	s.client.temporalStorage = failing
	s.client.ksWrapper = nil // Any TSS/signing call before persistence would panic.
	tx := s.lifecycleOutbound()
	state, err := s.client.resolveSigningState(1234, semver.MustParse("1.132.0"))
	c.Assert(err, IsNil)
	c.Assert(s.client.signAndBroadcastConsolidation(tx, state, nil), NotNil)
	c.Assert(failing.calls, Equals, 1)
	_, keys, err := oldStorage.FindPendingTxHeight(pendingReservationKey(tx))
	c.Assert(err, IsNil)
	c.Assert(len(keys) > 0, Equals, true)
}

func (s *ZcashSuite) TestConsolidationOrphanReservationBlocksReplacement(c *C) {
	tx := s.lifecycleOutbound()
	key := pendingReservationKey(tx)
	originalKeys := []string{"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef:0"}
	c.Assert(s.client.temporalStorage.SavePendingTxUtxos(key, originalKeys, 123, 200), IsNil)
	err := s.client.signAndBroadcastConsolidation(tx, zecSigningState{mayaHeight: 1234}, nil)
	c.Assert(err, ErrorMatches, ".*reservation exists without checkpoint.*")
	height, keys, err := s.client.temporalStorage.FindPendingTxHeight(key)
	c.Assert(err, IsNil)
	c.Assert(height, Equals, int64(123))
	c.Assert(keys, DeepEquals, originalKeys)
	attempt, err := loadConsolidationAttempt(s.client.temporalStorage, tx.VaultPubKey)
	c.Assert(err, IsNil)
	c.Assert(attempt, IsNil)
}

type consolidationSelectionBridge struct {
	*lifecycleHeightBridge
	vault types2.Vault
}

func (b *consolidationSelectionBridge) FetchNodeStatus() (types2.NodeStatus, error) {
	return types2.NodeStatus_Active, nil
}

func (b *consolidationSelectionBridge) GetAsgards() (types2.Vaults, error) {
	return types2.Vaults{b.vault}, nil
}

func (s *ZcashSuite) TestConsolidationReusesSigningStateAndInputs(c *C) {
	s.setNetVersion("1.135.0")
	restoreMimir := s.withShieldedMimir(map[string]int64{"MaxUTXOsToSpend": 2, "HALTSIGNING": -1, "HALTSIGNINGZEC": -1})
	defer restoreMimir()
	originalBridge, originalWrapper := s.client.bridge, s.client.ksWrapper
	defer func() { s.client.bridge, s.client.ksWrapper = originalBridge, originalWrapper }()
	inputs := []rpc.Utxo{
		inputSelectionUTXO(strings.Repeat("aa", 32), 150, 0),
		inputSelectionUTXO(strings.Repeat("bb", 32), 160, 0),
	}
	for _, scenario := range []string{"additional input", "expired", "missing input"} {
		bridge := &consolidationSelectionBridge{
			lifecycleHeightBridge: &lifecycleHeightBridge{
				MayachainBridge: originalBridge, version: semver.MustParse("1.135.0"), latest: 1259, reference: 170,
			},
			vault: types2.Vault{PubKey: s.client.nodePubKey, BlockHeight: 1100, Membership: []string{s.client.nodePubKey.String()}},
		}
		s.client.bridge = bridge
		recorder := installLifecycleDigestSigner(s.client, originalWrapper.privateKey)
		var tip, inputReads, broadcasts atomic.Int64
		tip.Store(186)
		restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
			switch method {
			case "getblockcount":
				return tip.Load(), true
			case "getaddressutxos":
				if inputReads.Add(1) == 1 {
					if scenario == "expired" {
						tip.Store(205 + zecExpiryReorgMargin)
					}
					return inputs, true
				}
				if scenario == "missing input" {
					return inputs[:1], true
				}
				// A second selection would replace one input with this older UTXO.
				// Checkpoint validation may read this view, but cannot change the seed.
				return append([]rpc.Utxo{inputSelectionUTXO(strings.Repeat("cc", 32), 140, 0)}, inputs...), true
			case "getrawtransaction":
				return rpcErrorResponse{code: -5, message: "No such mempool or main chain transaction"}, true
			case "sendrawtransaction":
				broadcasts.Add(1)
				return rpcErrorResponse{code: -32603, message: "broadcast unavailable"}, true
			}
			return nil, false
		})
		s.client.wg.Add(1)
		s.client.consolidateInProgress.Store(true)
		s.client.consolidateUTXOs(186)
		restore()
		c.Assert(bridge.versionCalls, Equals, 1)
		c.Assert(bridge.historicalCalls, Equals, 1)
		attempt, err := loadConsolidationAttempt(s.client.temporalStorage, bridge.vault.PubKey)
		c.Assert(err, IsNil)
		if scenario == "expired" {
			c.Assert(attempt, IsNil)
			c.Assert(inputReads.Load(), Equals, int64(1))
			c.Assert(recorder.calls, Equals, 0)
			c.Assert(broadcasts.Load(), Equals, int64(0))
			continue
		}
		c.Assert(attempt, NotNil)
		c.Assert(inputReads.Load(), Equals, int64(2)) // selection, then checkpoint validation
		if scenario == "missing input" {
			c.Assert(attempt.SignedTx, HasLen, 0)
			c.Assert(recorder.calls, Equals, 0)
			c.Assert(broadcasts.Load(), Equals, int64(0))
		} else {
			c.Assert(len(attempt.SignedTx) > 0, Equals, true)
			c.Assert(recorder.calls, Equals, len(inputs))
			c.Assert(broadcasts.Load() > 0, Equals, true)
		}
		var ptx zec.PartialTx
		c.Assert(json.Unmarshal(attempt.Checkpoint, &ptx), IsNil)
		c.Assert(ptx.Inputs, HasLen, len(inputs))
		for i, input := range inputs {
			c.Assert(ptx.Inputs[i].Txid, Equals, input.Txid)
			c.Assert(ptx.Inputs[i].Vout, Equals, input.Vout)
		}
		c.Assert(ptx.Height, Equals, uint32(171))
		c.Assert(ptx.ExpiryHeight, Equals, uint32(205))
		for _, height := range recorder.digests {
			c.Assert(height, Equals, int64(0))
		}
		c.Assert(s.client.temporalStorage.DeleteConsolidationAttempt(bridge.vault.PubKey.String()), IsNil)
		s.client.cleanupPendingReservation(attempt.TxOutItem)
	}
}

func consolidationPartyError() error {
	return tss.NewKeysignError(types2.Blame{FailReason: blame.TssSyncFail})
}

func freshSelfConsolidation(t *testing.T) *consolidationAttempt {
	t.Helper()
	attempt := testConsolidationAttempt()
	key, _ := btcec.PrivKeyFromBytes(btcec.S256(), bytes.Repeat([]byte{7}, 32))
	pubkey, err := GetBech32AccountPubKey(key)
	if err != nil {
		t.Fatal(err)
	}
	attempt.TxOutItem.VaultPubKey = pubkey
	address, err := attempt.TxOutItem.VaultPubKey.GetAddress(common.ZECChain)
	if err != nil {
		t.Fatal(err)
	}
	attempt.TxOutItem.ToAddress = address
	attempt.fresh = true
	return attempt
}

func TestConsolidationPartyFailureReleasesFreshAttemptAcrossRestart(t *testing.T) {
	path := t.TempDir()
	store, db := openConsolidationTestStore(t, path)
	attempt := freshSelfConsolidation(t)
	key := pendingReservationKey(attempt.TxOutItem)
	if err := store.SavePendingTxUtxos(key, []string{"reserved-input:0"}, 1250, 1285); err != nil {
		t.Fatal(err)
	}
	if err := saveConsolidationAttempt(store, attempt); err != nil {
		t.Fatal(err)
	}
	client := &consolidationTestClient{signErr: &consolidationPartyFormationError{consolidationPartyError()}}
	if err := replayConsolidation(store, attempt, client.SignTx, client.BroadcastTx); err == nil {
		t.Fatal("party failure was hidden")
	}
	if client.broadcastCalls != 0 {
		t.Fatal("unstarted consolidation broadcast")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, db = openConsolidationTestStore(t, path)
	defer db.Close()
	saved, err := loadConsolidationAttempt(store, attempt.TxOutItem.VaultPubKey)
	if err != nil || saved != nil {
		t.Fatalf("failed first party attempt remained pinned: %+v %v", saved, err)
	}
	_, keys, err := store.FindPendingTxHeight(key)
	if err != nil || len(keys) != 0 {
		t.Fatalf("stale reservation prevents fresh reference: %v %v", keys, err)
	}
	// On the next block an advanced consensus round may be selected and signed.
	next := freshSelfConsolidation(t)
	next.MayaHeight = 1260
	next.Checkpoint = []byte("new committed round")
	if err := saveConsolidationAttempt(store, next); err != nil {
		t.Fatal(err)
	}
	retry := &consolidationTestClient{signed: []byte("new consolidation")}
	if err := replayConsolidation(store, next, retry.SignTx, retry.BroadcastTx); err != nil {
		t.Fatal(err)
	}
	if retry.receivedHeight != 1260 || !bytes.Equal(retry.receivedTx.Checkpoint, next.Checkpoint) || retry.broadcastCalls != 1 {
		t.Fatal("new round was not signed")
	}
}

func TestConsolidationPartyFailureRetainsAmbiguousOrExternalAttempts(t *testing.T) {
	for _, mode := range []string{"restart", "previous failure", "external destination", "case-altered destination", "outbound memo", "signed payload", "signed result", "terminal round", "unknown round", "transport"} {
		t.Run(mode, func(t *testing.T) {
			path := t.TempDir()
			store, db := openConsolidationTestStore(t, path)
			attempt := freshSelfConsolidation(t)
			failure := error(&consolidationPartyFormationError{consolidationPartyError()})
			switch mode {
			case "previous failure":
				attempt.fresh = false
			case "external destination":
				attempt.TxOutItem.ToAddress = common.Address("different-recipient")
			case "case-altered destination":
				attempt.TxOutItem.ToAddress = common.Address(strings.ToUpper(attempt.TxOutItem.ToAddress.String()))
			case "outbound memo":
				attempt.TxOutItem.Memo = "OUT:external-payment"
			case "signed payload":
				attempt.SignedTx = []byte("previously signed bytes")
			case "terminal round":
				failure = tss.NewKeysignError(types2.Blame{FailReason: blame.TssTimeout, Round: messages.KEYSIGN9})
			case "unknown round":
				failure = tss.NewKeysignError(types2.Blame{FailReason: blame.TssTimeout})
			case "transport":
				failure = errors.New("response lost")
			}
			if err := saveConsolidationAttempt(store, attempt); err != nil {
				t.Fatal(err)
			}
			if mode == "restart" {
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
				store, db = openConsolidationTestStore(t, path)
				var err error
				attempt, err = loadConsolidationAttempt(store, attempt.TxOutItem.VaultPubKey)
				if err != nil || attempt == nil || attempt.fresh {
					t.Fatalf("crash restored unproven fresh flag: %+v %v", attempt, err)
				}
			}
			defer db.Close()
			client := &consolidationTestClient{signErr: failure, broadcastErr: errors.New("ambiguous broadcast")}
			if mode == "signed result" {
				client.signed = []byte("newly returned signed payload")
			}
			if err := replayConsolidation(store, attempt, client.SignTx, client.BroadcastTx); err == nil {
				t.Fatal("expected retryable failure")
			}
			saved, err := loadConsolidationAttempt(store, attempt.TxOutItem.VaultPubKey)
			if err != nil || saved == nil || saved.MayaHeight != attempt.MayaHeight || !bytes.Equal(saved.Checkpoint, attempt.Checkpoint) || !bytes.Equal(saved.SignedTx, attempt.SignedTx) {
				t.Fatalf("unsafe attempt was erased or replaced: %+v %v", saved, err)
			}
			if mode == "signed payload" && (client.signCalls != 0 || !bytes.Equal(client.receivedBytes, attempt.SignedTx)) {
				t.Fatal("signed bytes were replaced")
			}
		})
	}
}

func TestConsolidationPartyFailureDeletionFaultsRetainJournal(t *testing.T) {
	for _, reservationFails := range []bool{true, false} {
		store, db := openConsolidationTestStore(t, t.TempDir())
		attempt := freshSelfConsolidation(t)
		if err := saveConsolidationAttempt(store, attempt); err != nil {
			t.Fatal(err)
		}
		failing := &consolidationFaultStorage{consolidationAttemptStorage: store}
		storageErr := errors.New("storage write failure")
		if reservationFails {
			failing.reservationErr = storageErr
		} else {
			failing.deleteErr = storageErr
		}
		client := &consolidationTestClient{signErr: &consolidationPartyFormationError{consolidationPartyError()}}
		if err := replayConsolidation(failing, attempt, client.SignTx, client.BroadcastTx); !errors.Is(err, storageErr) {
			t.Fatalf("storage error was ignored: %v", err)
		}
		saved, err := loadConsolidationAttempt(store, attempt.TxOutItem.VaultPubKey)
		if err != nil || saved == nil || attempt.fresh {
			t.Fatalf("failed deletion lost crash protection: %+v %v", saved, err)
		}
		// A subsequent party failure cannot erase a possibly earlier exposed seed.
		if retryErr := replayConsolidation(store, saved, client.SignTx, client.BroadcastTx); retryErr == nil {
			t.Fatal("expected party failure")
		}
		saved, err = loadConsolidationAttempt(store, attempt.TxOutItem.VaultPubKey)
		if err != nil || saved == nil {
			t.Fatal("retry erased failed-deletion journal")
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

type consolidationInputSigner struct {
	tss.ThorchainKeyManager
	errors []error
	key    *btcec.PrivateKey
}

func (s *consolidationInputSigner) RemoteSign(payload []byte, _ common.SigningAlgo, _ string, _ tss.SigningIntent) ([]byte, []byte, error) {
	if err := s.errors[int(payload[0])-1]; err != nil {
		return nil, nil, err
	}
	sig, err := s.key.Sign(payload)
	if err != nil {
		return nil, nil, err
	}
	result := make([]byte, 64)
	r, v := sig.R.Bytes(), sig.S.Bytes()
	copy(result[32-len(r):32], r)
	copy(result[64-len(v):], v)
	return result, nil, nil
}

func TestConsolidationAllInputsMustFailBeforePartyFormation(t *testing.T) {
	types2.SetupConfigForTest()
	party := consolidationPartyError()
	terminal := tss.NewKeysignError(types2.Blame{FailReason: blame.TssTimeout, Round: messages.KEYSIGN9})
	preterminal := tss.NewKeysignError(types2.Blame{FailReason: blame.TssTimeout, Round: messages.KEYSIGN7})
	// A request the local signing gate refused never reached TSS.
	refused := tss.UnauthorizedSignRequestError{Reason: "test"}
	unavailable := tss.SigningAuthorizationUnavailableError{Err: errors.New("bridge down")}
	for _, tc := range []struct {
		name string
		errs []error
		safe bool
	}{
		{"all parties", []error{party, fmt.Errorf("wrapped: %w", party)}, true},
		{"partial success", []error{nil, party}, false},
		{"terminal last", []error{party, terminal}, false},
		{"terminal first", []error{terminal, party}, false},
		{"preterminal in ceremony", []error{party, preterminal}, false},
		{"unknown error", []error{party, errors.New("transport")}, false},
		{"multierror terminal last", []error{multierror.Append(party, terminal), party}, false},
		{"multierror terminal first", []error{multierror.Append(terminal, party), party}, false},
		{"joined terminal", []error{errors.Join(party, terminal), party}, false},
		{"gate refused", []error{refused, fmt.Errorf("wrapped: %w", refused)}, true},
		{"gate unavailable", []error{unavailable, party}, true},
		{"gate refused then terminal", []error{refused, terminal}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, _ := btcec.PrivKeyFromBytes(btcec.S256(), bytes.Repeat([]byte{7}, 32))
			pubkey, err := GetBech32AccountPubKey(key)
			if err != nil {
				t.Fatal(err)
			}
			manager := &consolidationInputSigner{errors: tc.errs, key: key}
			client := &Client{ksWrapper: &KeySignWrapper{tssKeyManager: manager, logger: zerolog.Nop()}}
			ptx := zec.PartialTx{Sighashes: [][]byte{bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)}}
			for _, parallel := range []bool{false, true} {
				signatures, err := client.signPtxParallel(ptx, stypes.TxOutItem{VaultPubKey: pubkey}, 1240, parallel)
				var proof *consolidationPartyFormationError
				if errors.As(err, &proof) != tc.safe {
					t.Fatalf("parallel=%v safe=%v error=%v", parallel, tc.safe, err)
				}
				if tc.errs[0] == nil && len(signatures[0]) == 0 {
					t.Fatal("partial-success case did not produce a signature")
				}
			}
		})
	}
}

func (s *ZcashSuite) TestSavedConsolidationExpiryDoesNotNeedHistory(c *C) {
	s.setNetVersion("1.135.0")
	original := s.client.bridge
	defer func() { s.client.bridge = original }()
	bridge := &lifecycleSeedBridge{MayachainBridge: original}
	s.client.bridge = bridge
	tx := s.lifecycleOutbound()
	ptx, checkpoint, err := s.client.buildPtx(tx, 1234)
	c.Assert(err, IsNil)
	attempt := &consolidationAttempt{TxOutItem: tx, MayaHeight: 1234, Checkpoint: checkpoint}
	c.Assert(saveConsolidationAttempt(s.client.temporalStorage, attempt), IsNil)
	bridge.seedErr = errors.New("history pruned")
	var tip atomic.Int64
	tip.Store(205)
	var mined atomic.Bool
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getblockcount":
			return tip.Load(), true
		case "getrawtransaction":
			if mined.Load() {
				return map[string]any{"txid": hex.EncodeToString(ptx.Txid), "confirmations": 1, "blockhash": strings.Repeat("a", 64)}, true
			}
			return rpcErrorResponse{-5, "No such transaction"}, true
		}
		return nil, false
	})
	defer restore()
	versions := bridge.versionQueries
	exists, err := s.client.resumeConsolidation(tx.VaultPubKey)
	c.Assert(exists, Equals, true)
	c.Assert(err, NotNil)
	saved, err := loadConsolidationAttempt(s.client.temporalStorage, tx.VaultPubKey)
	c.Assert(err, IsNil)
	c.Assert(saved, NotNil)
	mined.Store(true)
	tip.Store(215)
	exists, err = s.client.resumeConsolidation(tx.VaultPubKey)
	c.Assert(exists, Equals, true)
	c.Assert(err, IsNil)
	c.Assert(bridge.versionQueries, Equals, versions)
	saved, err = loadConsolidationAttempt(s.client.temporalStorage, tx.VaultPubKey)
	c.Assert(err, IsNil)
	c.Assert(saved, IsNil)
	c.Assert(s.client.signerCacheManager.HasSigned(tx.CacheHash()), Equals, true)
}

// Legacy age pruning releases local UTXO markers, but does not prove that a
// saved zero-expiry checkpoint is dead. Its journal must still prevent rebuilding.
func (s *ZcashSuite) TestLegacyZeroExpiryJournalSurvivesAgePruning(c *C) {
	original := s.client.bridge
	defer func() { s.client.bridge = original }()
	s.setNetVersion("1.132.4")
	tx := s.lifecycleOutbound()
	ptx, checkpoint, err := s.client.buildPtx(tx, 1234)
	c.Assert(err, IsNil)
	c.Assert(ptx.ExpiryHeight, Equals, uint32(0))
	attempt := &consolidationAttempt{TxOutItem: tx, MayaHeight: 1234, Checkpoint: checkpoint}
	c.Assert(saveConsolidationAttempt(s.client.temporalStorage, attempt), IsNil)
	c.Assert(s.client.reconcileExpiredReservations(10000), IsNil)
	_, keys, err := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
	c.Assert(err, IsNil)
	c.Assert(keys, HasLen, 0)
	saved, err := loadConsolidationAttempt(s.client.temporalStorage, tx.VaultPubKey)
	c.Assert(err, IsNil)
	c.Assert(saved.Checkpoint, DeepEquals, checkpoint)
	bridge := &lifecycleSeedBridge{MayachainBridge: original, seedErr: errors.New("history unavailable")}
	s.client.bridge = bridge
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getaddressutxos":
			return []any{}, true
		case "getrawtransaction":
			return rpcErrorResponse{-5, "No such transaction"}, true
		}
		return nil, false
	})
	defer restore()
	exists, err := s.client.resumeConsolidation(tx.VaultPubKey)
	c.Assert(exists, Equals, true)
	c.Assert(err, NotNil)
	c.Assert(bridge.versionQueries, Equals, 0)
	saved, err = loadConsolidationAttempt(s.client.temporalStorage, tx.VaultPubKey)
	c.Assert(err, IsNil)
	c.Assert(saved.Checkpoint, DeepEquals, checkpoint)
	c.Assert(s.client.temporalStorage.DeleteConsolidationAttempt(tx.VaultPubKey.String()), IsNil)
}
