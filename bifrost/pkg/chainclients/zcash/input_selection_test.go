package zcash

import (
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	sharedtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func inputSelectionUTXO(txID string, height int64, vout uint32) rpc.Utxo {
	return rpc.Utxo{
		Txid:   txID,
		Vout:   vout,
		Script: "76a91422db56f1d0f603ca56d85c2cb7b65d18c2802d1488ac",
		Value:  2000000,
		Height: height,
	}
}

func inputSelectionKeys(inputs []rpc.Utxo) []string {
	keys := make([]string, len(inputs))
	for i, input := range inputs {
		keys[i] = formatUtxoKey(input.Txid, input.Vout)
	}
	return keys
}

type inputSelectionVersionBridge struct {
	*outboundHeightBridge
	version              semver.Version
	queriedVersionHeight int64
}

func (b *inputSelectionVersionBridge) GetMayachainVersionAtHeight(height int64) (semver.Version, error) {
	b.queriedVersionHeight = height
	return b.version, nil
}

func (s *ZcashSuite) TestConfirmedInputSelectionVersionGate(c *C) {
	// Current network activation must not change an older outbound's policy.
	s.setNetVersion("1.135.0")
	original := s.client.bridge
	bridge := &inputSelectionVersionBridge{
		outboundHeightBridge: &outboundHeightBridge{MayachainBridge: original, sharedHeight: 1420},
	}
	s.client.bridge = bridge
	defer func() { s.client.bridge = original }()
	restoreMimir := s.withShieldedMimir(map[string]int64{"MaxUTXOsToSpend": 3})
	defer restoreMimir()
	inputs := []rpc.Utxo{
		inputSelectionUTXO(strings.Repeat("aa", 32), 1400, 0),
		inputSelectionUTXO(strings.Repeat("bb", 32), 1410, 0),
		inputSelectionUTXO(strings.Repeat("cc", 32), 1420, 0),
	}
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getaddressutxos":
			return inputs, true
		case "getblockcount":
			return int64(1450), true
		}
		return nil, false
	})
	defer restore()
	info, err := zec.DeriveInboundShieldedInfo("letter advice cage absurd amount doctor acoustic avoid letter advice cage above", s.client.getChainCfg().Net)
	c.Assert(err, IsNil)
	for _, address := range []common.Address{types2.GetRandomZECAddress(), common.Address(info.SaplingReceiver), common.Address(info.Ua)} {
		for _, version := range []string{"1.132.2", "1.135.0"} {
			bridge.version = semver.MustParse(version)
			bridge.queriedHeight, bridge.queriedVersionHeight = 0, 0
			tx := s.lifecycleOutbound()
			tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(1000000)))
			tx.ToAddress = address
			ptx, _, buildErr := s.client.buildPtx(tx, 1234)
			c.Assert(buildErr, IsNil, Commentf("version %s, address %s", version, address))
			count, reference := 3, uint32(1450)
			var queriedHeight int64
			if version == "1.135.0" {
				count, reference, queriedHeight = 1, 1420, 1234
			}
			c.Assert(ptx.Inputs, HasLen, count)
			c.Assert(ptx.Height, Equals, reference+1)
			expiry := uint32(0)
			if version == "1.135.0" {
				expiry = reference + expiryHeightDelta
			}
			c.Assert(ptx.ExpiryHeight, Equals, expiry)
			c.Assert(bridge.queriedVersionHeight, Equals, int64(1234))
			c.Assert(bridge.queriedHeight, Equals, queriedHeight)
			s.client.cleanupPendingReservation(tx)
		}
	}
	// An intentional consolidation still consumes the configured input count.
	tx := s.lifecycleOutbound()
	tx.Memo = mem.NewConsolidateMemo().String()
	tx.ToAddress, err = s.client.nodePubKey.GetAddress(common.ZECChain)
	c.Assert(err, IsNil)
	tx.MaxGas = nil
	tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(6000000)))
	ptx, _, err := s.client.buildPtx(tx, 1234)
	c.Assert(err, IsNil)
	c.Assert(ptx.Inputs, HasLen, 3)
	s.client.cleanupPendingReservation(tx)
}

type inputSelectionStorage struct {
	storage
	pendingErr, spentErr error
}

func (s inputSelectionStorage) IsUtxoPending(key string) (bool, error) {
	if s.pendingErr != nil {
		return false, s.pendingErr
	}
	return s.storage.IsUtxoPending(key)
}

func (s inputSelectionStorage) IsUtxoSpent(key string) (bool, error) {
	if s.spentErr != nil {
		return false, s.spentErr
	}
	return s.storage.IsUtxoSpent(key)
}

func (s *ZcashSuite) TestConfirmedInputSelectionDefersUnknownReservations(c *C) {
	first := inputSelectionUTXO(strings.Repeat("aa", 32), 1400, 0)
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getaddressutxos":
			return []rpc.Utxo{first}, true
		case "getblockcount":
			return int64(1450), true
		}
		return nil, false
	})
	defer restore()
	original := s.client.temporalStorage
	defer func() { s.client.temporalStorage = original }()
	for _, broken := range []inputSelectionStorage{
		{storage: original, pendingErr: errors.New("reservation read failed")},
		{storage: original, spentErr: errors.New("spent read failed")},
	} {
		s.client.temporalStorage = broken
		selected, err := s.client.selectZecUtxos(s.client.nodePubKey, cosmos.NewUint(1000000), 1420, false, maxUTXOsToSpend)
		c.Assert(err, NotNil)
		c.Assert(selected, HasLen, 0)
	}
}

type consolidationGuardBridge struct {
	mayaclient.MayachainBridge
	values    map[string]int64
	failKey   string
	nodeReads int
}

func (b *consolidationGuardBridge) GetMimir(key string) (int64, error) {
	if key == b.failKey {
		return 0, errors.New("halt query unavailable")
	}
	return b.values[key], nil
}

func (b *consolidationGuardBridge) FetchNodeStatus() (types2.NodeStatus, error) {
	b.nodeReads++
	return types2.NodeStatus_Standby, nil
}

func (s *ZcashSuite) TestConsolidationRespectsSigningHalts(c *C) {
	original := s.client.bridge
	defer func() { s.client.bridge = original }()
	for _, tc := range []struct {
		values    map[string]int64
		failKey   string
		wantReads int
	}{
		{values: map[string]int64{"HALTSIGNING": 1}},
		{values: map[string]int64{"HALTSIGNINGZEC": 1000000}},
		{failKey: "HALTSIGNING"},
		{failKey: "HALTSIGNINGZEC"},
		{values: map[string]int64{"HALTSIGNING": -1, "HALTSIGNINGZEC": 0}, wantReads: 1},
	} {
		bridge := &consolidationGuardBridge{MayachainBridge: original, values: tc.values, failKey: tc.failKey}
		s.client.bridge = bridge
		s.client.consolidateInProgress.Store(true)
		s.client.wg.Add(1)
		s.client.consolidateUTXOs(1450)
		s.client.wg.Wait()
		c.Assert(bridge.nodeReads, Equals, tc.wantReads)
		c.Assert(s.client.consolidateInProgress.Load(), Equals, false)
	}
}

func (s *ZcashSuite) TestConfirmedInputSelectionIgnoresLaterDeposits(c *C) {
	// Reproduce the cluster's three/four/six-input views of one outbound.
	// A common old prefix already funds the payment, so later deposits do not
	// expand its input plan even though those deposits are eligible once confirmed.
	old := []rpc.Utxo{
		inputSelectionUTXO(strings.Repeat("aa", 32), 1400, 0),
		inputSelectionUTXO(strings.Repeat("bb", 32), 1410, 0),
		inputSelectionUTXO(strings.Repeat("cc", 32), 1420, 0),
	}
	later := []rpc.Utxo{
		inputSelectionUTXO(strings.Repeat("dd", 32), 1434, 0),
		inputSelectionUTXO(strings.Repeat("ee", 32), 1436, 0),
		inputSelectionUTXO(strings.Repeat("ff", 32), 1436, 1),
	}
	var view atomic.Value
	view.Store(old)
	var tip atomic.Int64
	tip.Store(1420)
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getaddressutxos":
			return view.Load(), true
		case "getblockcount":
			return tip.Load(), true
		}
		return nil, false
	})
	defer restore()

	for _, count := range []int{0, 1, 3} {
		candidates := append(append([]rpc.Utxo(nil), old...), later[:count]...)
		// The RPC response order and the local tip are independently variable.
		for i, j := 0, len(candidates)-1; i < j; i, j = i+1, j-1 {
			candidates[i], candidates[j] = candidates[j], candidates[i]
		}
		view.Store(candidates)
		tip.Store(1434 + int64(count))
		selected, err := s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(5000000), 1420)
		c.Assert(err, IsNil, Commentf("live candidate count %d", len(candidates)))
		c.Assert(selected, DeepEquals, old)
	}
}

func (s *ZcashSuite) TestConfirmedInputSelectionOrdersEveryOutpoint(c *C) {
	oldest := inputSelectionUTXO(strings.Repeat("cc", 32), 1400, 0)
	first := inputSelectionUTXO(strings.Repeat("aa", 32), 1420, 1)
	second := inputSelectionUTXO(strings.Repeat("aa", 32), 1420, 3)
	last := inputSelectionUTXO(strings.Repeat("bb", 32), 1420, 0)
	expected := []rpc.Utxo{oldest, first, second, last}
	var view atomic.Value
	view.Store(expected)
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getaddressutxos":
			return view.Load(), true
		case "getblockcount":
			return int64(1500), true
		}
		return nil, false
	})
	defer restore()

	for _, order := range [][]int{{3, 2, 1, 0}, {2, 0, 3, 1}, {1, 3, 0, 2}} {
		candidates := make([]rpc.Utxo, len(order))
		for i, index := range order {
			candidates[i] = expected[index]
			if i%2 == 0 {
				candidates[i].Txid = strings.ToUpper(candidates[i].Txid)
			}
		}
		view.Store(candidates)
		selected, err := s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(7000000), 1420)
		c.Assert(err, IsNil)
		c.Assert(inputSelectionKeys(selected), DeepEquals, inputSelectionKeys(expected))
		// Canonical IDs also keep checkpoint serialization independent of RPC casing.
		c.Assert(selected, DeepEquals, expected)
	}
}

func (s *ZcashSuite) TestConfirmedInputSelectionIgnoresLocalChangeUntilConfirmed(c *C) {
	confirmed := inputSelectionUTXO(strings.Repeat("bb", 32), 1410, 0)
	change := inputSelectionUTXO(strings.Repeat("aa", 32), 1400, 0)
	address, err := s.client.nodePubKey.GetAddress(common.ZECChain)
	c.Assert(err, IsNil)
	c.Assert(s.client.temporalStorage.SaveSelfUtxos([]utxo.SelfTransactionOutput{{
		UtxoKey: formatUtxoKey(change.Txid, change.Vout),
		TxID:    change.Txid,
		Vout:    change.Vout,
		Address: address.String(),
		Value:   change.Value,
		Script:  change.Script,
		Height:  change.Height,
	}}), IsNil)
	defer func() {
		c.Assert(s.client.temporalStorage.DeleteSelfUtxo(formatUtxoKey(change.Txid, change.Vout)), IsNil)
	}()

	var view atomic.Value
	view.Store([]rpc.Utxo{confirmed})
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getaddressutxos":
			return view.Load(), true
		case "getrawmempool":
			return []string{change.Txid}, true
		case "getblockcount":
			return int64(1500), true
		}
		return nil, false
	})
	defer restore()

	// Only the successful broadcaster knows this zero-confirmation change.
	selected, err := s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1000000), 1420)
	c.Assert(err, IsNil)
	c.Assert(selected, DeepEquals, []rpc.Utxo{confirmed})

	// A zero, negative or above-tip RPC height must not make local change spendable.
	for _, height := range []int64{0, -1, 1501} {
		candidate := change
		candidate.Height = height
		view.Store([]rpc.Utxo{candidate, confirmed})
		selected, err = s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1000000), 1420)
		c.Assert(err, IsNil)
		c.Assert(selected, DeepEquals, []rpc.Utxo{confirmed})
	}

	// Once the live RPC confirms change, it can fund the payment even when
	// created after the seed reference. Confirmation age comes from the live tip.
	for _, height := range []int64{1434, 1500} {
		change.Height = height
		view.Store([]rpc.Utxo{change, confirmed})
		selected, err = s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(3000000), 1420)
		c.Assert(err, IsNil)
		c.Assert(selected, DeepEquals, []rpc.Utxo{confirmed, change})
	}
}

func (s *ZcashSuite) TestConfirmedInputSelectionDefersLocalConflicts(c *C) {
	first := inputSelectionUTXO(strings.Repeat("aa", 32), 1400, 0)
	alternative := inputSelectionUTXO(strings.Repeat("bb", 32), 1410, 0)
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getaddressutxos":
			return []rpc.Utxo{alternative, first}, true
		case "getblockcount":
			return int64(1500), true
		}
		return nil, false
	})
	defer restore()
	firstKey := formatUtxoKey(first.Txid, first.Vout)
	otherKey := formatUtxoKey(alternative.Txid, alternative.Vout)
	target := cosmos.NewUint(1000000)

	// A local reservation on an input outside the canonical plan is irrelevant.
	c.Assert(s.client.temporalStorage.SavePendingTxUtxos("unused-input", []string{otherKey}, 1420, 0), IsNil)
	selected, err := s.client.getZecUtxoToSpend(s.client.nodePubKey, target, 1420)
	c.Assert(err, IsNil)
	c.Assert(selected, DeepEquals, []rpc.Utxo{first})
	c.Assert(s.client.temporalStorage.DeletePendingTxUtxos("unused-input"), IsNil)

	// A node that cannot spend the shared winner must wait, rather than sign
	// the alternative while its peers still sign the first output.
	c.Assert(s.client.temporalStorage.SavePendingTxUtxos("other-outbound", []string{firstKey}, 1420, 0), IsNil)
	selected, err = s.client.getZecUtxoToSpend(s.client.nodePubKey, target, 1420)
	c.Assert(err, NotNil)
	c.Assert(selected, HasLen, 0)
	c.Assert(s.client.temporalStorage.DeletePendingTxUtxos("other-outbound"), IsNil)
	selected, err = s.client.getZecUtxoToSpend(s.client.nodePubKey, target, 1420)
	c.Assert(err, IsNil)
	c.Assert(selected, DeepEquals, []rpc.Utxo{first})

	c.Assert(s.client.temporalStorage.SavePendingTxUtxos("spent-outbound", []string{firstKey}, 1420, 0), IsNil)
	_, _, err = s.client.temporalStorage.CommitPendingTxSpends("spent-outbound")
	c.Assert(err, IsNil)
	selected, err = s.client.getZecUtxoToSpend(s.client.nodePubKey, target, 1420)
	c.Assert(err, NotNil)
	c.Assert(selected, HasLen, 0)
}

func (s *ZcashSuite) TestConfirmedInputSelectionRejectsInvalidReference(c *C) {
	for _, height := range []int64{-1, 0} {
		selected, err := s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1000000), height)
		c.Assert(err, NotNil)
		c.Assert(selected, HasLen, 0)
	}
}

func (s *ZcashSuite) TestConfirmedInputSelectionDefersInsufficientOrLaggingView(c *C) {
	old := inputSelectionUTXO(strings.Repeat("aa", 32), 1400, 0)
	later := inputSelectionUTXO(strings.Repeat("bb", 32), 1434, 0)
	var tip atomic.Int64
	tip.Store(1450)
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getaddressutxos":
			return []rpc.Utxo{old, later}, true
		case "getblockcount":
			return tip.Load(), true
		}
		return nil, false
	})
	defer restore()

	// Even the complete confirmed live set cannot fund this payment.
	selected, err := s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(5000000), 1420)
	c.Assert(err, NotNil)
	c.Assert(selected, HasLen, 0)

	// Even a sufficient old input cannot prove a complete view when the node
	// serving it has not reached the agreed reference height.
	tip.Store(1419)
	selected, err = s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1000000), 1420)
	c.Assert(err, NotNil)
	c.Assert(selected, HasLen, 0)
	tip.Store(1420)
	selected, err = s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1000000), 1420)
	c.Assert(err, IsNil)
	c.Assert(selected, DeepEquals, []rpc.Utxo{old})
}

func (s *ZcashSuite) TestConfirmedInputSelectionBuildsIdenticalRecipientPayloads(c *C) {
	s.setNetVersion("1.135.0")
	originalBridge := s.client.bridge
	s.client.bridge = &outboundHeightBridge{MayachainBridge: originalBridge, sharedHeight: 1420}
	defer func() { s.client.bridge = originalBridge }()
	old := []rpc.Utxo{
		inputSelectionUTXO(strings.Repeat("aa", 32), 1400, 0),
		inputSelectionUTXO(strings.Repeat("bb", 32), 1410, 0),
		inputSelectionUTXO(strings.Repeat("cc", 32), 1420, 0),
	}
	var view atomic.Value
	view.Store(old)
	var tip atomic.Int64
	tip.Store(1425)
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getaddressutxos":
			return view.Load(), true
		case "getblockcount":
			return tip.Load(), true
		}
		return nil, false
	})
	defer restore()

	for _, recipient := range s.lifecycleRecipients(c) {
		tx := s.lifecycleOutbound()
		tx.ToAddress = recipient.address
		tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(5000000)))
		view.Store(old)
		tip.Store(1425)
		first, firstSeed, err := s.client.buildPtx(tx, 1234)
		c.Assert(err, IsNil, Commentf("recipient %s", recipient.name))
		c.Assert(first.Inputs, HasLen, 3)
		s.client.cleanupPendingReservation(tx)

		// Include newly confirmed deposits above the seed reference and reorder
		// the common three inputs. The already sufficient prefix stays unchanged.
		view.Store([]rpc.Utxo{
			inputSelectionUTXO(strings.Repeat("dd", 32), 1421, 0),
			old[2],
			inputSelectionUTXO(strings.Repeat("ee", 32), 1434, 0),
			old[1],
			inputSelectionUTXO(strings.Repeat("ff", 32), 1436, 0),
			old[0],
		})
		tip.Store(1437)
		second, secondSeed, err := s.client.buildPtx(tx, 1234)
		c.Assert(err, IsNil, Commentf("recipient %s after new deposits", recipient.name))
		c.Assert(second.Inputs, DeepEquals, first.Inputs)
		c.Assert(secondSeed, DeepEquals, firstSeed)
		c.Assert(second.Txid, DeepEquals, first.Txid)
		c.Assert(second.Sighashes, DeepEquals, first.Sighashes)
		s.client.cleanupPendingReservation(tx)
	}
}

func (s *ZcashSuite) TestConfirmedInputSelectionSpendsChangeAfterSeedReference(c *C) {
	// Reproduce the live cluster's starvation: the seed reference predates a
	// confirmed change output holding almost the whole vault balance.
	s.setNetVersion("1.135.0")
	originalBridge := s.client.bridge
	s.client.bridge = &outboundHeightBridge{MayachainBridge: originalBridge, sharedHeight: 1110}
	defer func() { s.client.bridge = originalBridge }()
	old := inputSelectionUTXO(strings.Repeat("aa", 32), 1100, 0)
	old.Value = 878237
	change := inputSelectionUTXO(strings.Repeat("bb", 32), 1113, 0)
	change.Value = 7880422081
	var tip atomic.Int64
	tip.Store(1141)
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getaddressutxos":
			return []rpc.Utxo{change, old}, true
		case "getblockcount":
			return tip.Load(), true
		}
		return nil, false
	})
	defer restore()

	selected, err := s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(38428362), 1110)
	c.Assert(err, IsNil)
	c.Assert(selected, DeepEquals, []rpc.Utxo{old, change})
	for _, recipient := range s.lifecycleRecipients(c) {
		tx := s.lifecycleOutbound()
		tx.ToAddress = recipient.address
		tx.Coins = common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(38378362)))
		tip.Store(1141)
		first, checkpoint, err := s.client.buildPtx(tx, 1234)
		c.Assert(err, IsNil, Commentf("recipient %s", recipient.name))
		c.Assert(first.Inputs, HasLen, 2)
		c.Assert(first.Height, Equals, uint32(1111))
		c.Assert(first.ExpiryHeight, Equals, uint32(1145))
		var saved zec.PartialTx
		c.Assert(json.Unmarshal(checkpoint, &saved), IsNil)
		c.Assert(saved.Height, Equals, uint32(1111))
		c.Assert(saved.ExpiryHeight, Equals, uint32(1145))
		c.Assert(saved.Inputs, HasLen, 2)
		s.client.cleanupPendingReservation(tx)

		// New confirmation counts must not refresh either seed height or expiry.
		tip.Store(1142)
		second, repeatedCheckpoint, err := s.client.buildPtx(tx, 1234)
		c.Assert(err, IsNil)
		c.Assert(repeatedCheckpoint, DeepEquals, checkpoint)
		c.Assert(second.Txid, DeepEquals, first.Txid)
		c.Assert(second.Sighashes, DeepEquals, first.Sighashes)
		s.client.cleanupPendingReservation(tx)
	}
}

func (s *ZcashSuite) TestConfirmedInputSelectionSeparatesPaymentAndConsolidation(c *C) {
	restoreMimir := s.withShieldedMimir(map[string]int64{"MaxUTXOsToSpend": 3})
	defer restoreMimir()
	candidates := []rpc.Utxo{
		inputSelectionUTXO(strings.Repeat("aa", 32), 1400, 0),
		inputSelectionUTXO(strings.Repeat("bb", 32), 1410, 0),
		inputSelectionUTXO(strings.Repeat("cc", 32), 1420, 0),
		inputSelectionUTXO(strings.Repeat("dd", 32), 1420, 1),
		inputSelectionUTXO(strings.Repeat("ee", 32), 1434, 0),
	}
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getaddressutxos":
			return candidates, true
		case "getblockcount":
			return int64(1435), true
		}
		return nil, false
	})
	defer restore()

	payment, err := s.client.getZecUtxoToSpend(s.client.nodePubKey, cosmos.NewUint(1000000), 1420)
	c.Assert(err, IsNil)
	c.Assert(payment, DeepEquals, candidates[:1])
	consolidation, err := s.client.selectZecUtxos(s.client.nodePubKey, cosmos.ZeroUint(), 1420, true, 0)
	c.Assert(err, IsNil)
	c.Assert(consolidation, DeepEquals, candidates[:3])

	// Selecting again with the total used by consolidation's build stage
	// reproduces its preliminary input plan, rather than reducing it to one.
	rebuilt, err := s.client.selectZecUtxos(s.client.nodePubKey, cosmos.NewUint(6000000), 1420, true, 0)
	c.Assert(err, IsNil)
	c.Assert(rebuilt, DeepEquals, consolidation)
}

func (s *ZcashSuite) TestFreshExpiredInputPlanRetiresBeforeUTXOLookup(c *C) {
	s.setNetVersion("1.135.0")
	originalBridge, originalWrapper := s.client.bridge, s.client.ksWrapper
	defer func() { s.client.bridge, s.client.ksWrapper = originalBridge, originalWrapper }()
	s.client.bridge = &lifecycleSeedBridge{MayachainBridge: originalBridge}
	recorder := installLifecycleDigestSigner(s.client, originalWrapper.privateKey)
	var utxoLookups atomic.Int64
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		switch method {
		case "getblockcount":
			return int64(205), true
		case "getaddressutxos":
			utxoLookups.Add(1)
			return rpcErrorResponse{-1, "UTXO service unavailable"}, true
		}
		return nil, false
	})
	defer restore()

	for _, recipient := range s.lifecycleRecipients(c) {
		tx := s.lifecycleOutbound()
		tx.ToAddress = recipient.address
		payload, checkpoint, observation, err := s.client.SignTx(tx, 1234)
		c.Assert(errors.Is(err, sharedtypes.ErrTxExpired), Equals, true, Commentf("%s: %v", recipient.name, err))
		c.Assert(payload, HasLen, 0)
		c.Assert(checkpoint, HasLen, 0)
		c.Assert(observation, IsNil)
		c.Assert(utxoLookups.Load(), Equals, int64(0))
		c.Assert(recorder.calls, Equals, 0)
		_, keys, lookupErr := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
		c.Assert(lookupErr, IsNil)
		c.Assert(keys, HasLen, 0)
	}
}

func (s *ZcashSuite) TestExpiredInputPlanPreservesUnknownReservation(c *C) {
	s.setNetVersion("1.135.0")
	originalBridge := s.client.bridge
	s.client.bridge = &lifecycleSeedBridge{MayachainBridge: originalBridge}
	defer func() { s.client.bridge = originalBridge }()
	restore := s.lifecycleRPC(c, func(method string, _ []json.RawMessage) (any, bool) {
		if method == "getblockcount" {
			return int64(205), true
		}
		return nil, false
	})
	defer restore()
	tx := s.lifecycleOutbound()
	reserved := []string{strings.Repeat("aa", 32) + ":0"}
	c.Assert(s.client.temporalStorage.SavePendingTxUtxos(pendingReservationKey(tx), reserved, 170, 0), IsNil)
	payload, checkpoint, observation, err := s.client.SignTx(tx, 1234)
	c.Assert(err, ErrorMatches, ".*reservation exists without checkpoint.*")
	c.Assert(errors.Is(err, sharedtypes.ErrTxExpired), Equals, false)
	c.Assert(payload, HasLen, 0)
	c.Assert(checkpoint, HasLen, 0)
	c.Assert(observation, IsNil)
	_, keys, lookupErr := s.client.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
	c.Assert(lookupErr, IsNil)
	c.Assert(keys, DeepEquals, reserved)
}
