package zcash

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/btcsuite/btcd/btcjson"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type confirmedDustBridge struct {
	mayaclient.MayachainBridge
	pairs []mayaclient.PubKeyContractAddressPair
	err   error
	calls int
}

func (b *confirmedDustBridge) GetAsgardPubKeys() ([]mayaclient.PubKeyContractAddressPair, error) {
	b.calls++
	return b.pairs, b.err
}

type confirmedDustView struct {
	inputs       []rpc.Utxo
	transactions map[string]*btcjson.TxRawResult
	failures     map[string]rpcErrorResponse
	calls        map[string]int
	mu           sync.Mutex
}

func (s *ZcashSuite) confirmedDustRPC(c *C) (*confirmedDustView, func()) {
	pubkey, err := s.client.nodePubKey.Bytes()
	c.Assert(err, IsNil)
	script, err := createP2PKHScript(pubkey)
	c.Assert(err, IsNil)
	large := inputSelectionUTXO(strings.Repeat("aa", 32), 1400, 0)
	large.Value, large.Script = 1000000, script
	dust := inputSelectionUTXO(strings.Repeat("bb", 32), 1434, 0)
	dust.Value, dust.Script = 9000, script
	previousID := strings.Repeat("cc", 32)
	view := &confirmedDustView{
		inputs: []rpc.Utxo{dust, large},
		transactions: map[string]*btcjson.TxRawResult{
			dust.Txid: {
				Txid: dust.Txid,
				Vin:  []btcjson.Vin{{Txid: previousID, Vout: 1}},
				Vout: []btcjson.Vout{{N: 0, Value: 0.00009, ScriptPubKey: btcjson.ScriptPubKeyResult{Hex: script}}},
			},
			previousID: {
				Txid: previousID,
				Vout: []btcjson.Vout{{N: 0}, {N: 1, Value: 1, ScriptPubKey: btcjson.ScriptPubKeyResult{Hex: script}}},
			},
		},
		failures: make(map[string]rpcErrorResponse),
		calls:    make(map[string]int),
	}
	restore := s.lifecycleRPC(c, func(method string, params []json.RawMessage) (any, bool) {
		switch method {
		case "getblockcount":
			return int64(1450), true
		case "getaddressutxos":
			return view.inputs, true
		case "getrawtransaction":
			var id string
			c.Assert(json.Unmarshal(params[0], &id), IsNil)
			view.mu.Lock()
			defer view.mu.Unlock()
			view.calls[id]++
			if failure, ok := view.failures[id]; ok {
				return failure, true
			}
			if tx, ok := view.transactions[id]; ok {
				return tx, true
			}
			return rpcErrorResponse{-5, "unexpected dust proof transaction"}, true
		}
		return nil, false
	})
	return view, restore
}

func (s *ZcashSuite) TestConfirmedOwnDustFundsMigrationAndRetiredVaultRetry(c *C) {
	s.setNetVersion("1.135.0")
	view, restore := s.confirmedDustRPC(c)
	defer restore()
	originalBridge, originalWrapper, originalCache := s.client.bridge, s.client.ksWrapper, s.client.asgardCache.Load()
	defer func() {
		s.client.bridge, s.client.ksWrapper = originalBridge, originalWrapper
		s.client.asgardCache.Store(originalCache)
	}()
	membership := &confirmedDustBridge{MayachainBridge: originalBridge, err: errors.New("own change must not query membership")}
	s.client.bridge = &outboundHeightBridge{MayachainBridge: membership, sharedHeight: 1420}
	recorder := installLifecycleDigestSigner(s.client, originalWrapper.privateKey)
	selected, err := s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1009000), 1420)
	c.Assert(err, IsNil)
	c.Assert(inputSelectionKeys(selected), DeepEquals, inputSelectionKeys([]rpc.Utxo{view.inputs[1], view.inputs[0]}))
	restoreMimir := s.withShieldedMimir(map[string]int64{"MaxUTXOsToSpend": 2})
	consolidated, err := s.client.selectZecUtxos(s.client.nodePubKey, cosmos.ZeroUint(), 1420, true, 0)
	restoreMimir()
	c.Assert(err, IsNil)
	c.Assert(consolidated, DeepEquals, selected)

	for _, memo := range []string{"MIGRATE:1234", "YGGDRASIL-:1234"} {
		tx := s.lifecycleOutbound()
		tx.Memo = memo
		tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(959000)))
		first, checkpoint, _, signErr := s.client.SignTx(tx, 1234)
		c.Assert(signErr, IsNil, Commentf("memo %s", memo))
		c.Assert(len(first) > 0, Equals, true)
		c.Assert(len(checkpoint) > 0, Equals, true)
		calls := recorder.calls
		creatingCalls := view.calls[view.inputs[0].Txid]
		// No self-transaction metadata was stored. A retiring vault can vanish
		// from the current Asgard set without changing saved input ownership.
		s.client.asgardCache.Store(&utxo.AsgardCache{FetchedAt: time.Now()})
		tx.Checkpoint = checkpoint
		repeated, saved, _, retryErr := s.client.SignTx(tx, 1234)
		c.Assert(retryErr, IsNil)
		c.Assert(repeated, DeepEquals, first)
		c.Assert(saved, DeepEquals, checkpoint)
		c.Assert(recorder.calls, Equals, calls+2)
		c.Assert(view.calls[view.inputs[0].Txid], Equals, creatingCalls)
		s.client.cleanupPendingReservation(tx)
	}
	// A fresh full-balance plan also remains possible after retirement.
	selected, err = s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1009000), 1420)
	c.Assert(err, IsNil)
	c.Assert(selected, HasLen, 2)
	c.Assert(membership.calls, Equals, 0)
}

func (s *ZcashSuite) TestConfirmedDustExcludesExternalAndUnconfirmedChange(c *C) {
	view, restore := s.confirmedDustRPC(c)
	defer restore()
	originalBridge := s.client.bridge
	membership := &confirmedDustBridge{MayachainBridge: originalBridge}
	s.client.bridge = membership
	defer func() { s.client.bridge = originalBridge }()
	dust := view.inputs[0]
	previousID := strings.Repeat("cc", 32)
	creating := view.transactions[dust.Txid]
	validInputs := creating.Vin
	for _, inputs := range [][]btcjson.Vin{nil, {{Coinbase: "0101"}}} {
		creating.Vin = inputs
		selected, err := s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1009000), 1420)
		c.Assert(err, NotNil)
		c.Assert(selected, HasLen, 0)
		c.Assert(view.calls[previousID], Equals, 0)
	}
	creating.Vin = validInputs
	view.transactions[previousID].Vout[1].ScriptPubKey.Hex = "76a914" + strings.Repeat("11", 20) + "88ac"
	selected, err := s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1009000), 1420)
	c.Assert(err, NotNil)
	c.Assert(selected, HasLen, 0)
	c.Assert(view.calls[previousID], Equals, 1)
	c.Assert(membership.calls, Equals, 1)
	view.inputs[0].Height = 0
	view.calls = make(map[string]int)
	selected, err = s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1009000), 1420)
	c.Assert(err, NotNil)
	c.Assert(selected, HasLen, 0)
	c.Assert(view.calls[dust.Txid], Equals, 0)
}

func (s *ZcashSuite) TestConfirmedCrossVaultDustUsesFreshMembershipOnce(c *C) {
	s.setNetVersion("1.135.0")
	view, restore := s.confirmedDustRPC(c)
	defer restore()
	originalBridge, originalWrapper, originalCache := s.client.bridge, s.client.ksWrapper, s.client.asgardCache.Load()
	defer func() {
		s.client.bridge, s.client.ksWrapper = originalBridge, originalWrapper
		s.client.asgardCache.Store(originalCache)
	}()
	foreignKey := types2.GetRandomPubKey()
	foreignBytes, err := foreignKey.Bytes()
	c.Assert(err, IsNil)
	foreignScript, err := createP2PKHScript(foreignBytes)
	c.Assert(err, IsNil)
	view.transactions[strings.Repeat("cc", 32)].Vout[1].ScriptPubKey.Hex = foreignScript
	membership := &confirmedDustBridge{MayachainBridge: originalBridge, pairs: []mayaclient.PubKeyContractAddressPair{{PubKey: foreignKey}}}
	s.client.bridge = &outboundHeightBridge{MayachainBridge: membership, sharedHeight: 1420}
	s.client.asgardCache.Store(&utxo.AsgardCache{FetchedAt: time.Now()})
	dust := view.inputs[0]
	second := dust
	second.Vout = 1
	view.inputs = append(view.inputs, second)
	creating := view.transactions[dust.Txid]
	creating.Vout = append(creating.Vout, creating.Vout[0])
	creating.Vout[1].N = 1
	selected, err := s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1018000), 1420)
	c.Assert(err, IsNil)
	c.Assert(selected, HasLen, 3)
	c.Assert(membership.calls, Equals, 1)
	c.Assert(view.calls[dust.Txid], Equals, 1)

	// Unknown membership must not silently skip these inputs and fund the
	// outbound with another, larger input available later in the live list.
	alternate := view.inputs[1]
	alternate.Txid, alternate.Height = strings.Repeat("dd", 32), 1435
	view.inputs = append(view.inputs, alternate)
	membership.err = errors.New("membership unavailable")
	recorder := installLifecycleDigestSigner(s.client, originalWrapper.privateKey)
	tx := s.lifecycleOutbound()
	tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(959000)))
	payload, checkpoint, _, err := s.client.SignTx(tx, 1234)
	c.Assert(err, ErrorMatches, "(?s).*membership unavailable.*")
	c.Assert(payload, HasLen, 0)
	c.Assert(checkpoint, HasLen, 0)
	c.Assert(recorder.calls, Equals, 0)
	c.Assert(membership.calls, Equals, 2)
}

func (s *ZcashSuite) TestConfirmedDustProofFailuresDeferBeforeTSS(c *C) {
	s.setNetVersion("1.135.0")
	originalBridge, originalWrapper := s.client.bridge, s.client.ksWrapper
	defer func() { s.client.bridge, s.client.ksWrapper = originalBridge, originalWrapper }()
	s.client.bridge = &outboundHeightBridge{MayachainBridge: originalBridge, sharedHeight: 1420}
	recorder := installLifecycleDigestSigner(s.client, originalWrapper.privateKey)
	for _, failure := range []string{"creating-rpc", "creating-id", "candidate-id", "creating-output", "creating-script", "previous-rpc", "previous-id", "previous-output", "previous-script", "previous-push", "input-id"} {
		view, restore := s.confirmedDustRPC(c)
		dustID, previousID := view.inputs[0].Txid, strings.Repeat("cc", 32)
		switch failure {
		case "creating-rpc":
			view.failures[dustID] = rpcErrorResponse{-1, "unavailable creation history"}
		case "creating-id":
			view.transactions[dustID].Txid = strings.Repeat("dd", 32)
		case "candidate-id":
			view.inputs[0].Txid = "bb"
		case "creating-output":
			view.transactions[dustID].Vout[0].N = 1
		case "creating-script":
			view.transactions[dustID].Vout[0].ScriptPubKey.Hex = "zz"
		case "previous-rpc":
			view.failures[previousID] = rpcErrorResponse{-1, "unavailable previous output"}
		case "previous-id":
			view.transactions[previousID].Txid = strings.Repeat("dd", 32)
		case "previous-output":
			view.transactions[previousID].Vout = nil
		case "previous-script":
			view.transactions[previousID].Vout[1].ScriptPubKey.Hex = "zz"
		case "previous-push":
			view.transactions[previousID].Vout[1].ScriptPubKey.Hex = "4c"
		case "input-id":
			view.transactions[dustID].Vin[0].Txid = "cc"
		}
		tx := s.lifecycleOutbound()
		tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(959000)))
		payload, checkpoint, _, err := s.client.SignTx(tx, 1234)
		restore()
		c.Assert(err, NotNil, Commentf("proof failure %s", failure))
		c.Assert(payload, HasLen, 0)
		c.Assert(checkpoint, HasLen, 0)
		c.Assert(recorder.calls, Equals, 0)
	}
}

func (s *ZcashSuite) TestConfirmedDustProofCacheAndFundedPrefix(c *C) {
	view, restore := s.confirmedDustRPC(c)
	defer restore()
	originalBridge := s.client.bridge
	membership := &confirmedDustBridge{MayachainBridge: originalBridge, err: errors.New("irrelevant membership unavailable")}
	s.client.bridge = membership
	defer func() { s.client.bridge = originalBridge }()
	dust := view.inputs[0]
	// An already funded prefix must not depend on irrelevant later history.
	view.failures[dust.Txid] = rpcErrorResponse{-1, "irrelevant history unavailable"}
	selected, err := s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1000000), 1420)
	c.Assert(err, IsNil)
	c.Assert(selected, HasLen, 1)
	c.Assert(view.calls, HasLen, 0)
	delete(view.failures, dust.Txid)
	second := dust
	second.Vout = 1
	view.inputs = append(view.inputs, second)
	creating := view.transactions[dust.Txid]
	creating.Vout = append(creating.Vout, creating.Vout[0])
	creating.Vout[1].N = 1
	selected, err = s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1018000), 1420)
	c.Assert(err, IsNil)
	c.Assert(selected, HasLen, 3)
	c.Assert(view.calls[dust.Txid], Equals, 1)
	c.Assert(view.calls[strings.Repeat("cc", 32)], Equals, 1)
	c.Assert(membership.calls, Equals, 0)
}
