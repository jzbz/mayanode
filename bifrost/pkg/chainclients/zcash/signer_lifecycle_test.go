package zcash

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/blang/semver"
	"github.com/btcsuite/btcd/btcec"
	"github.com/btcsuite/btcd/wire"
	"github.com/syndtr/goleveldb/leveldb"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	sharedtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type outboundHeightBridge struct {
	mayaclient.MayachainBridge
	sharedHeight  int64
	queriedHeight int64
}

func (b *outboundHeightBridge) GetLastObservedInHeightAtHeight(chain common.Chain, height int64) (int64, error) {
	if chain != common.ZECChain {
		return 0, errors.New("unexpected chain")
	}
	b.queriedHeight = height
	return b.sharedHeight, nil
}

// lifecycleRPC retains the suite's real UTXO fixtures and overrides only the
// live tip and transaction status relevant to the retry being exercised.
func (s *ZcashSuite) lifecycleRPC(c *C, override func(string, []json.RawMessage) (any, bool)) func() {
	target, err := url.Parse(s.zcashServer.URL)
	c.Assert(err, IsNil)
	proxy := httputil.NewSingleHostReverseProxy(target)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, readErr := io.ReadAll(r.Body)
		c.Assert(readErr, IsNil)
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
			ID     json.RawMessage   `json:"id"`
		}
		c.Assert(json.Unmarshal(body, &req), IsNil)
		if value, ok := override(req.Method, req.Params); ok {
			w.Header().Set("Content-Type", "application/json")
			if rpcErr, isErr := value.(rpcErrorResponse); isErr {
				c.Assert(json.NewEncoder(w).Encode(map[string]any{"id": req.ID, "result": nil, "error": map[string]any{"code": rpcErr.code, "message": rpcErr.message}}), IsNil)
			} else {
				c.Assert(json.NewEncoder(w).Encode(map[string]any{"id": req.ID, "result": value, "error": nil}), IsNil)
			}
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		proxy.ServeHTTP(w, r)
	}))
	restore := s.withRPCClientFromServer(c, srv)
	var once sync.Once
	return func() { once.Do(func() { restore(); srv.Close() }) }
}

func (s *ZcashSuite) lifecycleOutbound() stypes.TxOutItem {
	return stypes.TxOutItem{
		Chain:       common.ZECChain,
		VaultPubKey: s.client.nodePubKey,
		ToAddress:   types2.GetRandomZECAddress(),
		Coins:       common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(100))),
		MaxGas:      common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(50000))},
		Memo:        "OUT:" + testOutboundTxIDHex,
		InHash:      common.TxID(testOutboundTxIDHex),
	}
}

func (s *ZcashSuite) TestSharedSeedIgnoresLocalTip(c *C) {
	s.setNetVersion("1.135.0")
	original := s.client.bridge
	bridge := &outboundHeightBridge{MayachainBridge: original, sharedHeight: 170}
	s.client.bridge = bridge
	defer func() { s.client.bridge = original }()
	var tip atomic.Int64
	tip.Store(186)
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		if method == "getblockcount" {
			return tip.Load(), true
		}
		return nil, false
	})
	defer restore()
	shielded, err := zec.DeriveInboundShieldedInfo("letter advice cage absurd amount doctor acoustic avoid letter advice cage above", s.client.getChainCfg().Net)
	c.Assert(err, IsNil)
	for _, recipient := range []common.Address{s.lifecycleOutbound().ToAddress, common.Address(shielded.SaplingReceiver), common.Address(shielded.Ua)} {
		tx := s.lifecycleOutbound()
		tx.ToAddress = recipient
		tip.Store(186)
		first, firstSeed, buildErr := s.client.buildPtx(tx, 1234)
		c.Assert(buildErr, IsNil)
		c.Assert(first.Height, Equals, uint32(171))
		c.Assert(first.ExpiryHeight, Equals, uint32(205))
		c.Assert(bridge.queriedHeight, Equals, int64(1234))
		s.client.cleanupPendingReservation(tx)
		tip.Store(187)
		second, secondSeed, buildErr := s.client.buildPtx(tx, 1234)
		c.Assert(buildErr, IsNil)
		c.Assert(secondSeed, DeepEquals, firstSeed)
		c.Assert(second.Txid, DeepEquals, first.Txid)
		c.Assert(second.Sighashes, DeepEquals, first.Sighashes)
		s.client.cleanupPendingReservation(tx)
	}
}

// Fresh builds resolve history; saved checkpoints replay without historical RPC.
type lifecycleSeedBridge struct {
	mayaclient.MayachainBridge
	seedErr        error
	seedQueries    int
	versionQueries int
}

func (b *lifecycleSeedBridge) GetMayachainVersionAtHeight(int64) (semver.Version, error) {
	b.versionQueries++
	return semver.MustParse("1.135.0"), nil
}

func (b *lifecycleSeedBridge) GetLastObservedInHeightAtHeight(chain common.Chain, height int64) (int64, error) {
	if chain != common.ZECChain || height != 1234 {
		return 0, errors.New("unexpected signing reference")
	}
	b.seedQueries++
	return 170, b.seedErr
}

func (s *ZcashSuite) TestFreshSigningResolvesHistoricalStateOnce(c *C) {
	s.setNetVersion("1.135.0")
	original := s.client.bridge
	defer func() { s.client.bridge = original }()
	bridge := &lifecycleSeedBridge{MayachainBridge: original}
	s.client.bridge = bridge
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		if method == "getblockcount" {
			return int64(186), true
		}
		return nil, false
	})
	defer restore()
	for _, recipient := range s.lifecycleRecipients(c) {
		bridge.seedQueries, bridge.versionQueries = 0, 0
		tx := s.lifecycleOutbound()
		tx.ToAddress = recipient.address
		signed, checkpoint, observation, err := s.client.SignTx(tx, 1234)
		c.Assert(err, IsNil, Commentf(recipient.name))
		c.Assert(observation, NotNil)
		c.Assert(bridge.versionQueries, Equals, 1)
		c.Assert(bridge.seedQueries, Equals, 1)
		var ptx zec.PartialTx
		c.Assert(json.Unmarshal(checkpoint, &ptx), IsNil)
		c.Assert(ptx.Height, Equals, uint32(171))
		c.Assert(ptx.ExpiryHeight, Equals, uint32(205))
		_, expiry, headerErr := zecWireHeader(signed)
		c.Assert(headerErr, IsNil)
		c.Assert(expiry, Equals, ptx.ExpiryHeight)
		s.client.cleanupPendingReservation(tx)
	}
}

// Record the actual digests and committed heights sent through the remote
// signing path; use the fixture vault key to produce valid ECDSA signatures.
type lifecycleDigestSigner struct {
	tss.ThorchainKeyManager
	privateKey *btcec.PrivateKey
	mu         sync.Mutex
	digests    map[string]int64
	calls      int
}

func (r *lifecycleDigestSigner) RemoteSign(digest []byte, algo common.SigningAlgo, vault string, intent tss.SigningIntent) ([]byte, []byte, error) {
	return r.RemoteSignAtHeight(digest, algo, vault, 0, intent)
}

func (r *lifecycleDigestSigner) RemoteSignAtHeight(digest []byte, _ common.SigningAlgo, _ string, height int64, _ tss.SigningIntent) ([]byte, []byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.digests[hex.EncodeToString(digest)] = height
	signature, err := r.privateKey.Sign(digest)
	if err != nil {
		return nil, nil, err
	}
	raw := make([]byte, 64)
	signature.R.FillBytes(raw[:32])
	signature.S.FillBytes(raw[32:])
	return raw, nil, nil
}

func installLifecycleDigestSigner(client *Client, key *btcec.PrivateKey) *lifecycleDigestSigner {
	recorder := &lifecycleDigestSigner{privateKey: key, digests: make(map[string]int64)}
	// A different local public key forces the remote path for the fixture vault.
	client.ksWrapper = &KeySignWrapper{tssKeyManager: recorder}
	return recorder
}

type lifecycleRecipient struct {
	name             string
	address          common.Address
	shieldedReceiver string
}

func (s *ZcashSuite) lifecycleRecipients(c *C) []lifecycleRecipient {
	info, err := zec.DeriveInboundShieldedInfo("letter advice cage absurd amount doctor acoustic avoid letter advice cage above", s.client.getChainCfg().Net)
	c.Assert(err, IsNil)
	return []lifecycleRecipient{
		{"transparent", s.lifecycleOutbound().ToAddress, ""},
		{"sapling", common.Address(info.SaplingReceiver), info.SaplingReceiver},
		{"unified", common.Address(info.Ua), info.SaplingReceiver},
	}
}

func (s *ZcashSuite) assertLifecyclePayload(c *C, payload []byte, ptx zec.PartialTx, recipient lifecycleRecipient) {
	_, expiry, err := zecWireHeader(payload)
	c.Assert(err, IsNil)
	c.Assert(expiry, Equals, ptx.ExpiryHeight)
	canonical, err := zec.TxidFromRaw(payload)
	c.Assert(err, IsNil)
	c.Assert(canonical, Equals, hex.EncodeToString(ptx.Txid))
	if recipient.shieldedReceiver != "" {
		outputs, decryptErr := zec.DecryptShieldedOutputs(payload, s.client.getChainCfg().Net, ptx.Height)
		c.Assert(decryptErr, IsNil)
		c.Assert(outputs, HasLen, 1)
		c.Assert(outputs[0].Pool, Equals, zec.ShieldedPoolSapling)
		c.Assert(outputs[0].Address, Equals, recipient.shieldedReceiver)
		c.Assert(outputs[0].Amount, Equals, ptx.Outputs[0].Amount)
		c.Assert(outputs[0].Memo, Equals, ptx.Outputs[0].Memo)
	}
}

// Read the v5 transparent and Sapling fields to locate the binding signature,
// rather than assuming an offset from the end. This deliberately supports only
// these outbound fixtures (transparent inputs, Sapling outputs, no Orchard).
// Layout matches pinned librustzcash's transaction/components/sapling.rs
// read_v5_bundle: output descriptions, value balance, proofs, binding signature.
func lifecycleSaplingBody(c *C, payload []byte) []byte {
	c.Assert(len(payload) >= 20, Equals, true)
	c.Assert(binary.LittleEndian.Uint32(payload[:4]), Equals, uint32(0x80000005))
	reader := bytes.NewReader(payload)
	skip := func(size int64) {
		_, err := io.CopyN(io.Discard, reader, size)
		c.Assert(err, IsNil)
	}
	count := func() uint64 {
		n, err := wire.ReadVarInt(reader, 0)
		c.Assert(err, IsNil)
		c.Assert(n <= 100, Equals, true)
		return n
	}
	script := func() {
		_, err := wire.ReadVarBytes(reader, 0, 10000, "fixture script")
		c.Assert(err, IsNil)
	}
	skip(20)
	for inputs := count(); inputs > 0; inputs-- {
		skip(32 + 4) // previous outpoint
		script()
		skip(4) // sequence
	}
	for outputs := count(); outputs > 0; outputs-- {
		skip(8) // value
		script()
	}
	c.Assert(count(), Equals, uint64(0)) // Sapling spends
	saplingOutputs := count()
	c.Assert(saplingOutputs > 0, Equals, true)
	// cv, cmu, ephemeral key, encrypted note, outgoing ciphertext.
	skip(int64(saplingOutputs) * (32 + 32 + 32 + 580 + 80))
	skip(8)                           // Sapling value balance
	skip(int64(saplingOutputs) * 192) // output Groth16 proofs
	bindingStart := len(payload) - reader.Len()
	skip(64)
	c.Assert(count(), Equals, uint64(0)) // Orchard actions
	c.Assert(reader.Len(), Equals, 0)
	body := append([]byte(nil), payload...)
	clear(body[bindingStart : bindingStart+64])
	return body
}

func (s *ZcashSuite) TestCheckpointRetryKeepsSeedAndReservation(c *C) {
	s.setNetVersion("1.135.0")
	originalBridge, originalStorage, originalWrapper := s.client.bridge, s.client.temporalStorage, s.client.ksWrapper
	defer func() {
		s.client.bridge, s.client.temporalStorage, s.client.ksWrapper = originalBridge, originalStorage, originalWrapper
	}()
	for _, recipient := range s.lifecycleRecipients(c) {
		for _, nonExpiring := range []bool{false, true} {
			bridge := &lifecycleSeedBridge{MayachainBridge: originalBridge}
			s.client.bridge = bridge
			dbPath := c.MkDir()
			db, openErr := leveldb.OpenFile(dbPath, nil)
			c.Assert(openErr, IsNil)
			store, storeErr := utxo.NewTemporalStorage(db, 0)
			c.Assert(storeErr, IsNil)
			s.client.temporalStorage = store
			var tip atomic.Int64
			tip.Store(186)
			restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
				if method == "getblockcount" {
					return tip.Load(), true
				}
				return nil, false
			})
			defer restore()
			tx := s.lifecycleOutbound()
			tx.ToAddress = recipient.address
			ptx, seed, buildErr := s.client.buildPtx(tx, 1234)
			c.Assert(buildErr, IsNil, Commentf(recipient.name))
			if nonExpiring {
				s.client.cleanupPendingReservation(tx)
				ptx.ExpiryHeight = 0
				pubKey, keyErr := tx.VaultPubKey.Bytes()
				c.Assert(keyErr, IsNil)
				ptx, buildErr = zec.BuildPtxChecked(pubKey, ptx, s.client.getChainCfg().Net)
				c.Assert(buildErr, IsNil)
				seed, buildErr = json.Marshal(ptx)
				c.Assert(buildErr, IsNil)
			}
			tx.Checkpoint = seed
			firstSigner := installLifecycleDigestSigner(s.client, originalWrapper.privateKey)
			first, firstSeed, observation, signErr := s.client.SignTx(tx, 1234)
			c.Assert(signErr, IsNil)
			c.Assert(observation, NotNil)
			c.Assert(firstSeed, DeepEquals, seed)
			s.assertLifecyclePayload(c, first, ptx, recipient)
			for _, digest := range ptx.Sighashes {
				c.Assert(firstSigner.digests[hex.EncodeToString(digest)], Equals, int64(0))
			}
			c.Assert(firstSigner.calls, Equals, len(ptx.Sighashes))
			reservationHeight, keys, lookupErr := store.FindPendingTxHeight(pendingReservationKey(tx))
			c.Assert(lookupErr, IsNil)
			c.Assert(reservationHeight, Equals, int64(ptx.Height)-1)
			c.Assert(keys, HasLen, len(ptx.Inputs))
			c.Assert(db.Close(), IsNil)

			// Reopen the on-disk reservation and instantiate a fresh client. No
			// in-memory signer, height, UTXO or transaction-build cache survives.
			reopenedDB, reopenErr := leveldb.OpenFile(dbPath, nil)
			c.Assert(reopenErr, IsNil)
			defer reopenedDB.Close()
			reopenedStore, reopenErr := utxo.NewTemporalStorage(reopenedDB, 0)
			c.Assert(reopenErr, IsNil)
			persistedHeight, persistedKeys, persistedErr := reopenedStore.FindPendingTxHeight(pendingReservationKey(tx))
			c.Assert(persistedErr, IsNil)
			c.Assert(persistedHeight, Equals, reservationHeight)
			c.Assert(persistedKeys, DeepEquals, keys)
			restarted, restartErr := NewClient(s.keys, s.cfg, nil, bridge, s.m)
			c.Assert(restartErr, IsNil)
			restarted.client.Shutdown()
			restarted.client = s.client.client
			restarted.temporalStorage = reopenedStore
			secondSigner := installLifecycleDigestSigner(restarted, originalWrapper.privateKey)
			bridge.seedErr = errors.New("historical seed state pruned")
			freshTx := tx
			freshTx.Checkpoint = nil
			freshTx.Memo = "OUT:" + strings.Repeat("a", 64)
			_, _, _, freshErr := restarted.SignTx(freshTx, 1234)
			c.Assert(freshErr, ErrorMatches, ".*historical seed state pruned")
			c.Assert(secondSigner.calls, Equals, 0)
			queriesBeforeReplay := bridge.seedQueries
			s.setNetVersion("1.136.0")
			tip.Store(204)
			if nonExpiring {
				tip.Store(10000)
			}
			second, secondSeed, secondObservation, retryErr := restarted.SignTx(tx, 1234)
			c.Assert(retryErr, IsNil, Commentf("%s nonExpiring=%v", recipient.name, nonExpiring))
			if recipient.shieldedReceiver == "" {
				c.Assert(bytes.Equal(second, first), Equals, true)
			} else {
				// Re-signing randomizes Sapling's binding authorization. Its
				// encrypted body, proofs and transparent signatures stay fixed.
				c.Assert(bytes.Equal(lifecycleSaplingBody(c, second), lifecycleSaplingBody(c, first)), Equals, true)
			}
			c.Assert(secondSeed, DeepEquals, seed)
			c.Assert(secondObservation.Tx, Equals, observation.Tx)
			c.Assert(secondObservation.Gas, DeepEquals, observation.Gas)
			c.Assert(secondSigner.digests, DeepEquals, firstSigner.digests)
			c.Assert(secondSigner.calls, Equals, firstSigner.calls)
			c.Assert(bridge.seedQueries, Equals, queriesBeforeReplay)
			c.Assert(reopenedStore.PrunePendingTxUtxos(tip.Load()), IsNil)
			retainedHeight, retained, lookupErr := reopenedStore.FindPendingTxHeight(pendingReservationKey(tx))
			c.Assert(lookupErr, IsNil)
			c.Assert(retainedHeight, Equals, reservationHeight)
			c.Assert(retained, DeepEquals, keys)
			s.assertLifecyclePayload(c, second, ptx, recipient)
			restore()
			c.Assert(reopenedDB.Close(), IsNil)
		}
	}
}

func (s *ZcashSuite) TestExpiredBroadcastReconcilesCanonicalIdentity(c *C) {
	s.setNetVersion("1.135.0")
	originalBridge := s.client.bridge
	s.client.bridge = &lifecycleSeedBridge{MayachainBridge: originalBridge}
	defer func() { s.client.bridge = originalBridge }()
	for _, recipient := range s.lifecycleRecipients(c) {
		for _, scenario := range []string{"absent", "mempool", "confirmed", "timeout", "null", "mismatched", "no-block", "orphan"} {
			if recipient.name != "transparent" && scenario != "absent" && scenario != "confirmed" && scenario != "timeout" && scenario != "orphan" {
				continue
			}
			s.pruneAllTemporalState(c)
			tx := s.lifecycleOutbound()
			tx.InHash = common.TxID(strings.Repeat("b", 64))
			tx.ToAddress = recipient.address
			ptx, _, err := s.client.buildPtx(tx, 1234)
			c.Assert(err, IsNil)
			s.client.cleanupPendingReservation(tx)
			ptx.ExpiryHeight = 200
			pubKey, err := tx.VaultPubKey.Bytes()
			c.Assert(err, IsNil)
			ptx, err = zec.BuildPtxChecked(pubKey, ptx, s.client.getChainCfg().Net)
			c.Assert(err, IsNil)
			payload, err := s.client.signPtx(ptx, tx, 1234)
			c.Assert(err, IsNil)
			s.assertLifecyclePayload(c, payload, ptx, recipient)
			canonicalID := hex.EncodeToString(ptx.Txid)
			c.Assert(s.client.reservePartialTx(tx, ptx), IsNil)
			var sends atomic.Int64
			restore := s.lifecycleRPC(c, func(method string, params []json.RawMessage) (any, bool) {
				switch method {
				case "getblockcount":
					return int64(200) + zecExpiryReorgMargin, true
				case "decoderawtransaction":
					c.Error("canonical identity must not depend on decoderawtransaction")
					return rpcErrorResponse{-32601, "Method not found"}, true
				case "getrawtransaction":
					var requested string
					c.Assert(json.Unmarshal(params[0], &requested), IsNil)
					c.Assert(requested, Equals, canonicalID)
					switch scenario {
					case "absent":
						return rpcErrorResponse{-5, "No such mempool or main chain transaction"}, true
					case "timeout":
						return rpcErrorResponse{-1, "backend unavailable"}, true
					case "null":
						return nil, true
					case "mismatched":
						return map[string]any{"txid": strings.Repeat("0", 64), "confirmations": 1, "blockhash": strings.Repeat("a", 64)}, true
					case "no-block":
						return map[string]any{"txid": canonicalID, "confirmations": 1}, true
					case "orphan":
						return map[string]any{"txid": canonicalID, "confirmations": -1}, true
					case "confirmed":
						return map[string]any{"txid": canonicalID, "confirmations": 1, "blockhash": strings.Repeat("a", 64)}, true
					default:
						return map[string]any{"txid": canonicalID, "confirmations": 0}, true
					}
				case "sendrawtransaction":
					sends.Add(1)
					return canonicalID, true
				}
				return nil, false
			})
			defer restore()

			id, err := s.client.BroadcastTx(tx, payload)
			c.Assert(sends.Load(), Equals, int64(0), Commentf(scenario))
			_, keys, lookupErr := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
			c.Assert(lookupErr, IsNil)
			switch scenario {
			case "absent", "mempool":
				c.Assert(errors.Is(err, sharedtypes.ErrTxExpired), Equals, true, Commentf("%s: %v", scenario, err))
				c.Assert(keys, HasLen, 0)
			case "confirmed":
				c.Assert(err, IsNil)
				c.Assert(id, Equals, canonicalID)
				c.Assert(keys, HasLen, 0)
			default:
				c.Assert(err, NotNil)
				c.Assert(errors.Is(err, sharedtypes.ErrTxExpired), Equals, false)
				c.Assert(keys, HasLen, len(ptx.Inputs))
			}
			restore()
		}
	}
}

func (s *ZcashSuite) TestSharedReferenceCannotChooseLocalUpgradeBranch(c *C) {
	// Regtest NU6.3 activates at6. A shared target5 remains on NU6.2 even
	// when the next locally mineable block6 belongs to NU6.3.
	err := s.client.checkPartialTxValidity(zec.PartialTx{Height: 5, ExpiryHeight: 40}, 5)
	c.Assert(errors.Is(err, sharedtypes.ErrTxExpired), Equals, true)
	// A node behind a future target must wait, rather than retire the attempt.
	err = s.client.checkPartialTxValidity(zec.PartialTx{Height: 6, ExpiryHeight: 40}, 4)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, sharedtypes.ErrTxExpired), Equals, false)
}

func (s *ZcashSuite) TestPostSigningHeightFailurePreservesBytes(c *C) {
	for _, outcome := range []string{"tip-unavailable", "expired", "lookup-unavailable"} {
		s.pruneAllTemporalState(c)
		s.setNetVersion("1.135.0")
		original := s.client.bridge
		defer func() { s.client.bridge = original }()
		s.client.bridge = &outboundHeightBridge{MayachainBridge: original, sharedHeight: 186}
		var heightCalls atomic.Int64
		restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
			switch method {
			case "getblockcount":
				if heightCalls.Add(1) <= 2 {
					return int64(186), true
				}
				if outcome == "tip-unavailable" {
					return rpcErrorResponse{-1, "tip unavailable"}, true
				}
				return int64(221) + zecExpiryReorgMargin, true
			case "getrawtransaction":
				if outcome == "lookup-unavailable" {
					return rpcErrorResponse{-1, "lookup unavailable"}, true
				}
				return rpcErrorResponse{-5, "No such mempool or main chain transaction"}, true
			}
			return nil, false
		})
		defer restore()
		tx := s.lifecycleOutbound()
		payload, checkpoint, observation, err := s.client.SignTx(tx, 1234)
		_, keys, lookupErr := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
		c.Assert(lookupErr, IsNil)
		c.Assert(len(checkpoint) > 0, Equals, true, Commentf(outcome))
		switch outcome {
		case "expired":
			c.Assert(errors.Is(err, sharedtypes.ErrTxExpired), Equals, true, Commentf("%s: %v", outcome, err))
			c.Assert(len(payload) > 0, Equals, true)
			c.Assert(observation, IsNil)
			c.Assert(keys, HasLen, 0)
		case "lookup-unavailable":
			c.Assert(err, NotNil)
			c.Assert(errors.Is(err, sharedtypes.ErrTxExpired), Equals, false)
			c.Assert(len(payload) > 0, Equals, true)
			c.Assert(observation, IsNil)
			c.Assert(len(keys) > 0, Equals, true)
		default:
			c.Assert(err, IsNil)
			c.Assert(len(payload) > 0, Equals, true)
			c.Assert(observation, NotNil)
			c.Assert(len(keys) > 0, Equals, true)
		}
		restore()
		s.client.bridge = original
	}
}

func (s *ZcashSuite) TestSigningRequiresLiveTip(c *C) {
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		if method == "getblockcount" {
			return rpcErrorResponse{-1, "tip unavailable"}, true
		}
		return nil, false
	})
	defer restore()
	oldHeight := s.client.currentBlockHeight.Load()
	defer s.client.currentBlockHeight.Store(oldHeight)
	s.client.currentBlockHeight.Store(10000)
	payload, _, observation, err := s.client.SignTx(s.lifecycleOutbound(), 1234)
	c.Assert(err, NotNil)
	c.Assert(payload, HasLen, 0)
	c.Assert(observation, IsNil)
}

// Adapt THORNode's stale-anchor/checkpoint cases, including MAYA's shielded
// destinations. The recording signer proves retirement occurs before any share.
func (s *ZcashSuite) TestExpiryRejectsFreshAndRestoredAttemptBeforeSigning(c *C) {
	s.setNetVersion("1.135.0")
	originalBridge, originalWrapper := s.client.bridge, s.client.ksWrapper
	defer func() { s.client.bridge, s.client.ksWrapper = originalBridge, originalWrapper }()
	for _, recipient := range s.lifecycleRecipients(c) {
		for _, restored := range []bool{false, true} {
			for _, expiredTip := range []int64{205, 214, 215} {
				s.pruneAllTemporalState(c)
				bridge := &lifecycleSeedBridge{MayachainBridge: originalBridge}
				s.client.bridge = bridge
				recorder := installLifecycleDigestSigner(s.client, originalWrapper.privateKey)
				var tip atomic.Int64
				tip.Store(186)
				var lookups atomic.Int64
				restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
					switch method {
					case "getblockcount":
						return tip.Load(), true
					case "getrawtransaction":
						lookups.Add(1)
						return rpcErrorResponse{-5, "No such mempool or main chain transaction"}, true
					}
					return nil, false
				})
				defer restore()
				tx := s.lifecycleOutbound()
				tx.InHash = common.TxID(strings.Repeat("d", 64))
				tx.ToAddress = recipient.address
				if restored {
					ptx, checkpoint, buildErr := s.client.buildPtx(tx, 1234)
					c.Assert(buildErr, IsNil)
					c.Assert(ptx.ExpiryHeight, Equals, uint32(205))
					tx.Checkpoint = checkpoint
					bridge.seedErr = errors.New("historical seed state pruned")
				}
				tip.Store(expiredTip)
				payload, checkpoint, observation, signErr := s.client.SignTx(tx, 1234)
				c.Assert(signErr, NotNil)
				c.Assert(errors.Is(signErr, sharedtypes.ErrTxExpired), Equals, !restored || expiredTip >= 205+zecExpiryReorgMargin, Commentf("%s restored=%v tip=%d: %v", recipient.name, restored, expiredTip, signErr))
				c.Assert(payload, HasLen, 0)
				c.Assert(observation, IsNil)
				c.Assert(recorder.calls, Equals, 0)
				if restored {
					c.Assert(checkpoint, DeepEquals, tx.Checkpoint)
					c.Assert(lookups.Load(), Equals, int64(1))
					var ptx zec.PartialTx
					c.Assert(json.Unmarshal(checkpoint, &ptx), IsNil)
					for _, input := range ptx.Inputs {
						spent, spentErr := s.client.temporalStorage.IsUtxoSpent(formatUtxoKey(input.Txid, input.Vout))
						c.Assert(spentErr, IsNil)
						c.Assert(spent, Equals, false)
					}
				} else {
					c.Assert(checkpoint, HasLen, 0)
					c.Assert(lookups.Load(), Equals, int64(0))
				}
				_, keys, lookupErr := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
				c.Assert(lookupErr, IsNil)
				if restored && expiredTip < 205+zecExpiryReorgMargin {
					c.Assert(len(keys) > 0, Equals, true)
				} else {
					c.Assert(keys, HasLen, 0)
				}
				restore()
			}
		}
	}
}

func (s *ZcashSuite) TestLastValidPayloadExpiryControlsReservationPruning(c *C) {
	s.setNetVersion("1.135.0")
	originalBridge := s.client.bridge
	s.client.bridge = &lifecycleSeedBridge{MayachainBridge: originalBridge}
	defer func() { s.client.bridge = originalBridge }()
	for _, recipient := range s.lifecycleRecipients(c) {
		s.pruneAllTemporalState(c)
		restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
			if method == "getblockcount" {
				return int64(204), true
			}
			return nil, false
		})
		defer restore()
		tx := s.lifecycleOutbound()
		tx.InHash = common.TxID(strings.Repeat("c", 64))
		tx.ToAddress = recipient.address
		payload, checkpoint, observation, signErr := s.client.SignTx(tx, 1234)
		c.Assert(signErr, IsNil, Commentf(recipient.name))
		c.Assert(observation, NotNil)
		var ptx zec.PartialTx
		c.Assert(json.Unmarshal(checkpoint, &ptx), IsNil)
		pubKey, keyErr := tx.VaultPubKey.Bytes()
		c.Assert(keyErr, IsNil)
		ptx, keyErr = zec.BuildPtxChecked(pubKey, ptx, s.client.getChainCfg().Net)
		c.Assert(keyErr, IsNil)
		s.assertLifecyclePayload(c, payload, ptx, recipient)
		_, expiry, headerErr := zecWireHeader(payload)
		c.Assert(headerErr, IsNil)
		c.Assert(expiry, Equals, uint32(205))
		_, keys, lookupErr := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
		c.Assert(lookupErr, IsNil)
		c.Assert(keys, HasLen, len(ptx.Inputs))
		// FetchTxs supplies scanned height minus the reorg allowance. The
		// serialized last-valid block, not local retry age, sets the cutoff.
		c.Assert(s.client.temporalStorage.PrunePendingTxUtxos(int64(expiry)-1), IsNil)
		for _, key := range keys {
			pending, pendingErr := s.client.temporalStorage.IsUtxoPending(key)
			c.Assert(pendingErr, IsNil)
			c.Assert(pending, Equals, true)
		}
		c.Assert(s.client.temporalStorage.PrunePendingTxUtxos(int64(expiry)), IsNil)
		for _, key := range keys {
			pending, pendingErr := s.client.temporalStorage.IsUtxoPending(key)
			c.Assert(pendingErr, IsNil)
			c.Assert(pending, Equals, false)
		}
		restore()
	}
}

// Captured by running v1.132.4's buildPtx (70bae5116), with only its reservation
// API adapted to this tree. Digests were independently checked with the released
// native archive and bindings. Fixed regtest inputs and the public snapshot
// wallet make the transparent ZIP-244 digest reproducible; the legacy builder
// reported a noncanonical Txid, so only its signing digests must match.
func (s *ZcashSuite) TestPreActivationReleasedDigest(c *C) {
	s.setNetVersion("1.132.4")
	var golden struct {
		Txout      stypes.TxOutItem
		Checkpoint json.RawMessage
		Txid       string
		Sighashes  [][]byte
	}
	const releasedVector = `{
  "checkpoint": {
    "Height": 187,
    "Txid": null,
    "Inputs": [
      {
        "Txid": "2a57431ffb39c1bcecb3aae4df4bc4389792da967e113421fa98b2edd593e02e",
        "Height": 151,
        "Vout": 1,
        "Script": "76a91422db56f1d0f603ca56d85c2cb7b65d18c2802d1488ac",
        "Value": 5000000000
      },
      {
        "Txid": "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9",
        "Height": 182,
        "Vout": 0,
        "Script": "76a91422db56f1d0f603ca56d85c2cb7b65d18c2802d1488ac",
        "Value": 1500000000
      }
    ],
    "Outputs": [
      {
        "Address": "tmLqsSEy6cDjcTnRUd3ENKu1wWAckuiVUFx",
        "Amount": 100,
        "Memo": "OUT:e56420fd3c149e25c9795dcc93aa97d4af780d221ae5f7d47d3063b15cf6977f",
        "Script": ""
      },
      {
        "Address": "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN",
        "Amount": 6499974900,
        "Memo": "",
        "Script": ""
      }
    ],
    "Fee": 25000,
    "Sighashes": null,
    "ExpiryHeight": 0,
    "Version": 0
  },
  "sighashes": [
    "7cyr6p8Z1kcXKS7SR03TfGQ4xByLrQzddOsU6JyLzKA=",
    "REsaMyT6wH7DDWvmTVyyOIo/hjRrR1wfNBp2/N7M5eo="
  ],
  "source": "v1.132.4 Go buildPtx and released native simulation archive",
  "txid": "cb21aa1255db27e50d7652f1d3720a3c656acc0f483ddfa97ceede73973f1136",
  "txout": {
    "chain": "ZEC",
    "to": "tmLqsSEy6cDjcTnRUd3ENKu1wWAckuiVUFx",
    "vault_pubkey": "tmayapub1addwnpepqwg0u7w3wxdtvqmfe8n3quu6a7ua0k6pzue65ugmgeakqge0glvp7t0p3ng",
    "coins": [
      {
        "asset": "ZEC.ZEC",
        "amount": "100"
      }
    ],
    "memo": "OUT:e56420fd3c149e25c9795dcc93aa97d4af780d221ae5f7d47d3063b15cf6977f",
    "max_gas": [
      {
        "asset": "ZEC.ZEC",
        "amount": "50000"
      }
    ],
    "gas_rate": 0,
    "in_hash": "e56420fd3c149e25c9795dcc93aa97d4af780d221ae5f7d47d3063b15cf6977f",
    "out_hash": "",
    "aggregator": "",
    "height": 0
  },
  "vault": "tmayapub1addwnpepqwg0u7w3wxdtvqmfe8n3quu6a7ua0k6pzue65ugmgeakqge0glvp7t0p3ng",
  "source_commit": "70bae51164791494036217fb4743fef05b4cd240",
  "legacy_builder_txid": "ff3979a8eee5762afbf5293521d2da20447e5fa5f6cff02c9f0fafb48f1ca645",
  "released_native_sha256": "355c48577aac3248e9d460fa090e6d50afaa755180f3ba1598d114f0c082d8dc"
}`
	c.Assert(json.Unmarshal([]byte(releasedVector), &golden), IsNil)
	ptx, checkpoint, err := s.client.buildPtx(golden.Txout, 1234)
	c.Assert(err, IsNil)
	c.Assert(hex.EncodeToString(ptx.Txid), Equals, golden.Txid)
	c.Assert(ptx.Sighashes, DeepEquals, golden.Sighashes)
	var got, expected zec.PartialTx
	c.Assert(json.Unmarshal(checkpoint, &got), IsNil)
	c.Assert(json.Unmarshal(golden.Checkpoint, &expected), IsNil)
	// The released checkpoint predates the recorded branch id; the new field is
	// the node's branch for the target height and leaves the digest unchanged.
	wantBranch, err := s.client.branchIDForHeight(expected.Height)
	c.Assert(err, IsNil)
	c.Assert(got.BranchId, Equals, wantBranch)
	expected.BranchId = wantBranch
	c.Assert(got, DeepEquals, expected)
}

// The queue may disappear at the shared signer's age cutoff. Only reservation
// and cache databases survive this restart; no saved TxOutItem is replayed.
func (s *ZcashSuite) TestDroppedAttemptRestartReconciliation(c *C) {
	s.setNetVersion("1.135.0")
	originalBridge, originalStore, originalCache := s.client.bridge, s.client.temporalStorage, s.client.signerCacheManager
	defer func() {
		s.client.bridge, s.client.temporalStorage, s.client.signerCacheManager = originalBridge, originalStore, originalCache
	}()
	for _, accepted := range []bool{false, true} {
		for _, outcome := range []string{"absent", "mempool", "mined", "uncertain"} {
			path := c.MkDir()
			db, err := leveldb.OpenFile(path, nil)
			c.Assert(err, IsNil)
			store, err := utxo.NewTemporalStorage(db, 0)
			c.Assert(err, IsNil)
			cache, err := signercache.NewSignerCacheManager(db)
			c.Assert(err, IsNil)
			s.client.temporalStorage, s.client.signerCacheManager = store, cache
			bridge := &lifecycleSeedBridge{MayachainBridge: originalBridge}
			s.client.bridge = bridge
			tx := s.lifecycleOutbound()
			ptx, _, err := s.client.buildPtx(tx, 1234)
			c.Assert(err, IsNil)
			id := hex.EncodeToString(ptx.Txid)
			if accepted {
				c.Assert(s.client.recordSignedAttempt(tx, id, ptx.ExpiryHeight), IsNil)
			}
			c.Assert(db.Close(), IsNil)
			db, err = leveldb.OpenFile(path, nil)
			c.Assert(err, IsNil)
			store, err = utxo.NewTemporalStorage(db, 0)
			c.Assert(err, IsNil)
			cache, err = signercache.NewSignerCacheManager(db)
			c.Assert(err, IsNil)
			s.client.temporalStorage, s.client.signerCacheManager = store, cache
			var lookups atomic.Int64
			restore := s.lifecycleRPC(c, func(method string, params []json.RawMessage) (any, bool) {
				if method != "getrawtransaction" {
					return nil, false
				}
				lookups.Add(1)
				var requested string
				c.Assert(json.Unmarshal(params[0], &requested), IsNil)
				c.Assert(requested, Equals, id)
				switch outcome {
				case "absent":
					return rpcErrorResponse{-5, "No such mempool or main chain transaction"}, true
				case "uncertain":
					return rpcErrorResponse{-1, "RPC unavailable"}, true
				case "mined":
					return map[string]any{"txid": id, "confirmations": 10, "blockhash": strings.Repeat("a", 64)}, true
				default:
					return map[string]any{"txid": id, "confirmations": 0}, true
				}
			})
			for _, tip := range []int64{205, 214} {
				c.Assert(s.client.reconcileExpiredReservations(tip), IsNil)
				c.Assert(lookups.Load(), Equals, int64(0))
				c.Assert(cache.HasSigned(tx.CacheHash()), Equals, accepted)
				pending, lookupErr := store.IsUtxoPending(formatUtxoKey(ptx.Inputs[0].Txid, ptx.Inputs[0].Vout))
				c.Assert(lookupErr, IsNil)
				c.Assert(pending, Equals, !accepted)
			}
			err = s.client.reconcileExpiredReservations(215)
			c.Assert(err != nil, Equals, outcome == "uncertain")
			c.Assert(lookups.Load(), Equals, int64(1))
			_, keys, err := store.FindPendingTxHeight(pendingReservationKey(tx))
			c.Assert(err, IsNil)
			if outcome == "uncertain" && !accepted {
				c.Assert(len(keys) > 0, Equals, true)
			} else {
				c.Assert(keys, HasLen, 0)
			}
			c.Assert(cache.HasSigned(tx.CacheHash()), Equals, outcome == "mined" || (accepted && outcome == "uncertain"))
			if outcome == "mined" {
				// MAYA has not observed anything in this test. Deduplication still
				// blocks a fresh payment with this same logical outbound key.
				_, _, _, signErr := s.client.SignTx(tx, 1534)
				c.Assert(signErr, NotNil)
			}
			if outcome == "absent" || outcome == "mempool" {
				replacement, _, buildErr := s.client.buildPtx(tx, 1234)
				c.Assert(buildErr, IsNil)
				c.Assert(len(replacement.Inputs) > 0, Equals, true)
			}
			restore()
			c.Assert(db.Close(), IsNil)
		}
	}
}

type pinnedDestinationBridge struct{ *lifecycleSeedBridge }

func (*pinnedDestinationBridge) GetMayachainVersion() (semver.Version, error) {
	return semver.Version{}, errors.New("live version must not select destination policy")
}

func (s *ZcashSuite) TestActivatedDestinationUsesPinnedVersion(c *C) {
	original := s.client.bridge
	defer func() { s.client.bridge = original }()
	s.client.bridge = &pinnedDestinationBridge{&lifecycleSeedBridge{MayachainBridge: original}}
	for _, recipient := range s.lifecycleRecipients(c) {
		tx := s.lifecycleOutbound()
		tx.ToAddress = recipient.address
		_, _, err := s.client.buildPtx(tx, 1234)
		c.Assert(err, IsNil)
		s.client.cleanupPendingReservation(tx)
	}
}

func (s *ZcashSuite) TestSignedCacheWaitsForMarginAndReliableLookup(c *C) {
	for _, outcome := range []string{"mined", "absent", "uncertain"} {
		tx := s.lifecycleOutbound()
		id := strings.Repeat("a", 64)
		c.Assert(s.client.signerCacheManager.SetSignedWithExpiry(tx.CacheHash(), tx.CacheVault(s.client.GetChain()), id, 205), IsNil)
		var lookups atomic.Int64
		restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
			if method != "getrawtransaction" {
				return nil, false
			}
			lookups.Add(1)
			switch outcome {
			case "mined":
				return map[string]any{"txid": id, "confirmations": 1, "blockhash": strings.Repeat("b", 64)}, true
			case "absent":
				return rpcErrorResponse{-5, "No such transaction"}, true
			default:
				return rpcErrorResponse{-1, "RPC unavailable"}, true
			}
		})
		signed, err := s.client.reconcileSignedCache(tx, 214)
		c.Assert(err, IsNil)
		c.Assert(signed, Equals, true)
		c.Assert(lookups.Load(), Equals, int64(0))
		signed, err = s.client.reconcileSignedCache(tx, 215)
		c.Assert(err != nil, Equals, outcome == "uncertain")
		c.Assert(signed, Equals, outcome != "absent")
		c.Assert(s.client.signerCacheManager.HasSigned(tx.CacheHash()), Equals, outcome != "absent")
		restore()
	}
}

func (s *ZcashSuite) TestFailedPaymentCacheWriteKeepsReservation(c *C) {
	tx := s.lifecycleOutbound()
	ptx, _, err := s.client.buildPtx(tx, 1234)
	c.Assert(err, IsNil)
	db, err := leveldb.OpenFile(c.MkDir(), nil)
	c.Assert(err, IsNil)
	cache, err := signercache.NewSignerCacheManager(db)
	c.Assert(err, IsNil)
	c.Assert(db.Close(), IsNil)
	original := s.client.signerCacheManager
	s.client.signerCacheManager = cache
	defer func() { s.client.signerCacheManager = original }()
	err = s.client.recordSignedAttempt(tx, hex.EncodeToString(ptx.Txid), ptx.ExpiryHeight)
	c.Assert(err, NotNil)
	_, keys, err := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
	c.Assert(err, IsNil)
	c.Assert(keys, HasLen, len(ptx.Inputs))
}
