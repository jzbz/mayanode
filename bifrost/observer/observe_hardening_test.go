package observer

import (
	"errors"
	"fmt"
	"sync"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	stypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// hardeningTestBridge pins the network version and counts how often the observer
// tries to post (signAndSendToMayachain starts with FetchNodeStatus). It reports
// the node as standby so nothing is broadcast.
type hardeningTestBridge struct {
	mayaclient.MayachainBridge
	version semver.Version
	mu      *sync.Mutex
	posts   *int
}

func (b hardeningTestBridge) GetMayachainVersion() (semver.Version, error) {
	return b.version, nil
}

func (b hardeningTestBridge) FetchNodeStatus() (stypes.NodeStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	*b.posts++
	return stypes.NodeStatus_Standby, nil
}

// mempoolTestChainClient behaves like the BTC client: mempool decks need no
// confirmations, and OnObservedTxIn marks the tx as reported.
type mempoolTestChainClient struct {
	chainclients.ChainClient
	observed []string
}

func (c *mempoolTestChainClient) GetConfirmationCount(types.TxIn) int64 { return 0 }

func (c *mempoolTestChainClient) ConfirmationCountReady(types.TxIn) bool { return true }

func (c *mempoolTestChainClient) OnObservedTxIn(txIn types.TxInItem, _ int64) {
	c.observed = append(c.observed, txIn.Tx)
}

func (s *ObserverSuite) newHardeningObserver(c *C, version string, chain common.Chain, client chainclients.ChainClient) (*Observer, *int) {
	posts := 0
	bridge := hardeningTestBridge{
		MayachainBridge: s.bridge,
		version:         semver.MustParse(version),
		mu:              &sync.Mutex{},
		posts:           &posts,
	}
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(bridge, s.m)
	c.Assert(err, IsNil)
	chains := map[common.Chain]chainclients.ChainClient{}
	if client != nil {
		chains[chain] = client
	}
	obs, err := NewObserver(pubkeyMgr, chains, bridge, s.m, "", metrics.NewTssKeysignMetricMgr())
	c.Assert(err, IsNil)
	return obs, &posts
}

func mempoolDeck(chain common.Chain, asset common.Asset, txID string) types.TxIn {
	return types.TxIn{
		Count:    "1",
		Chain:    chain,
		MemPool:  true,
		Filtered: true,
		TxArray: []*types.TxInItem{{
			BlockHeight:         100,
			Tx:                  txID,
			Memo:                "OUT:" + stypes.GetRandomTxHash().String(),
			Sender:              stypes.GetRandomBTCAddress().String(),
			To:                  stypes.GetRandomBTCAddress().String(),
			Coins:               common.Coins{common.NewCoin(asset, cosmos.NewUint(1_000_000))},
			Gas:                 common.Gas{common.NewCoin(asset, cosmos.NewUint(1_000))},
			ObservedVaultPubKey: stypes.GetRandomPubKey(),
		}},
	}
}

// postingTestBridge reports the node as active and records what the observer
// broadcasts. GetObservationsStdTx is the real bridge's.
type postingTestBridge struct {
	mayaclient.MayachainBridge
	version    semver.Version
	versionErr error
	statusErr  error
	broadcasts [][]cosmos.Msg
	// reject makes MAYAChain reject an observation tx with these messages;
	// attempted holds every observation tx sent, rejected or not
	reject    func(msgs []cosmos.Msg) bool
	attempted [][]cosmos.Msg
}

func (b *postingTestBridge) GetMayachainVersion() (semver.Version, error) {
	return b.version, b.versionErr
}

func (b *postingTestBridge) FetchNodeStatus() (stypes.NodeStatus, error) {
	return stypes.NodeStatus_Active, b.statusErr
}

func (b *postingTestBridge) Broadcast(msgs ...cosmos.Msg) (common.TxID, error) {
	b.broadcasts = append(b.broadcasts, msgs)
	return stypes.GetRandomTxHash(), nil
}

func (b *postingTestBridge) BroadcastObservations(msgs ...cosmos.Msg) (common.TxID, error) {
	b.attempted = append(b.attempted, msgs)
	if b.reject != nil && b.reject(msgs) {
		return stypes.GetRandomTxHash(), fmt.Errorf("%w: code 6", mayaclient.ErrRejectedByMayachain)
	}
	return b.Broadcast(msgs...)
}

// posted returns the observations of the i-th broadcast, split by message type.
func (b *postingTestBridge) posted(c *C, i int) (in, out stypes.ObservedTxs) {
	c.Assert(len(b.broadcasts) > i, Equals, true)
	for _, msg := range b.broadcasts[i] {
		switch m := msg.(type) {
		case *stypes.MsgObservedTxIn:
			in = append(in, m.Txs...)
		case *stypes.MsgObservedTxOut:
			out = append(out, m.Txs...)
		default:
			c.Fatalf("unexpected message %T", msg)
		}
	}
	return in, out
}

// newPostingObserver returns an observer on a postingTestBridge at version that
// knows vaults as pool addresses.
func (s *ObserverSuite) newPostingObserver(c *C, version string, client chainclients.ChainClient, vaults ...common.PubKey) (*Observer, *postingTestBridge) {
	bridge := &postingTestBridge{MayachainBridge: s.bridge, version: semver.MustParse(version)}
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(bridge, s.m)
	c.Assert(err, IsNil)
	for _, vault := range vaults {
		pubkeyMgr.AddPubKey(vault, common.EmptyPubKey, false)
	}
	chains := map[common.Chain]chainclients.ChainClient{common.BTCChain: client}
	obs, err := NewObserver(pubkeyMgr, chains, bridge, s.m, "", metrics.NewTssKeysignMetricMgr())
	c.Assert(err, IsNil)
	return obs, bridge
}

// vaultSpendDeck is a deck with one BTC payment from vault to to, as the BTC
// mempool scan (memPool) or block scan reports it, before filtering.
func vaultSpendDeck(c *C, memPool bool, vault common.PubKey, to, txID string) types.TxIn {
	vaultAddr, err := vault.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)
	return types.TxIn{
		Count:   "1",
		Chain:   common.BTCChain,
		MemPool: memPool,
		TxArray: []*types.TxInItem{{
			BlockHeight: 100,
			Tx:          txID,
			Memo:        "OUT:" + stypes.GetRandomTxHash().String(),
			Sender:      vaultAddr.String(),
			To:          to,
			Coins:       common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(1_000_000))},
			Gas:         common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(1_000))},
		}},
	}
}

// From mempoolNotFinalVersion on, the vault spend of a mempool deck is posted
// once as not final: MAYAChain records the outbound vote and its ObservedLink, so
// LackSigning keeps the item on the vault that paid, without completing it.
// OnObservedTxIn is not called, so the BTC client does not mark the tx as
// reported and the block scan posts the final observation once mined.
func (s *ObserverSuite) TestMempoolDeckNeverPostedAsFinal(c *C) {
	client := &mempoolTestChainClient{}
	vault := stypes.GetRandomPubKey()
	obs, bridge := s.newPostingObserver(c, "1.136.0", client, vault)
	txID := stypes.GetRandomTxHash().String()
	to := stypes.GetRandomBTCAddress().String()
	obs.onDeck = []types.TxIn{vaultSpendDeck(c, true, vault, to, txID)}

	obs.sendDeck()

	c.Assert(bridge.broadcasts, HasLen, 1)
	in, out := bridge.posted(c, 0)
	c.Check(in, HasLen, 0)
	c.Assert(out, HasLen, 1)
	c.Check(out[0].Tx.ID.String(), Equals, txID)
	c.Check(out[0].BlockHeight, Equals, int64(100))
	c.Check(out[0].FinaliseHeight, Equals, int64(101), Commentf("a mempool tx must not be posted as final"))
	c.Check(out[0].IsFinal(), Equals, false)
	c.Check(client.observed, HasLen, 0, Commentf("a mempool tx must stay observable by the block scan"))
	c.Check(obs.onDeck, HasLen, 0, Commentf("a posted mempool deck must not be re-queued"))

	obs.sendDeck()
	c.Check(bridge.broadcasts, HasLen, 1, Commentf("a mempool deck is posted once"))

	// once mined, the block scan reports the same tx and it is posted as final
	obs.onDeck = []types.TxIn{vaultSpendDeck(c, false, vault, to, txID)}
	obs.sendDeck()

	c.Assert(bridge.broadcasts, HasLen, 2)
	in, out = bridge.posted(c, 1)
	c.Check(in, HasLen, 0)
	c.Assert(out, HasLen, 1)
	c.Check(out[0].Tx.ID.String(), Equals, txID)
	c.Check(out[0].IsFinal(), Equals, true)
	c.Check(client.observed, DeepEquals, []string{txID})
	c.Check(obs.onDeck, HasLen, 0)
}

// A signer auto-observation goes the same way: posted once as not final, and
// the block scan observation of the tx is not filtered out by signedTxOutCache.
func (s *ObserverSuite) TestAutoObservationPostedNotFinalThenBlockFinal(c *C) {
	client := &mempoolTestChainClient{}
	vault := stypes.GetRandomPubKey()
	obs, bridge := s.newPostingObserver(c, "1.136.0", client, vault)
	txID := stypes.GetRandomTxHash().String()
	to := stypes.GetRandomBTCAddress().String()
	signed := vaultSpendDeck(c, true, vault, to, txID)
	signed.Filtered = true
	signed.TxArray[0].ObservedVaultPubKey = vault

	done := make(chan struct{})
	go func() {
		obs.onDeck = append(obs.onDeck, <-obs.globalTxsQueue)
		close(done)
	}()
	obs.ObserveSigned(signed, false)
	<-done
	obs.sendDeck()

	c.Assert(bridge.broadcasts, HasLen, 1)
	_, out := bridge.posted(c, 0)
	c.Assert(out, HasLen, 1)
	c.Check(out[0].IsFinal(), Equals, false)
	c.Check(client.observed, HasLen, 0)

	obs.onDeck = []types.TxIn{vaultSpendDeck(c, false, vault, to, txID)}
	obs.sendDeck()

	c.Assert(bridge.broadcasts, HasLen, 2)
	_, out = bridge.posted(c, 1)
	c.Assert(out, HasLen, 1)
	c.Check(out[0].IsFinal(), Equals, true)
}

// Only the vault-spend side of a vault-to-vault transfer seen in the mempool is
// posted; the receiving vault's side waits for the block scan.
func (s *ObserverSuite) TestMempoolInternalTransferPostsVaultSpendOnly(c *C) {
	client := &mempoolTestChainClient{}
	from := stypes.GetRandomPubKey()
	to := stypes.GetRandomPubKey()
	toAddr, err := to.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)
	obs, bridge := s.newPostingObserver(c, "1.136.0", client, from, to)
	txID := stypes.GetRandomTxHash().String()
	obs.onDeck = []types.TxIn{vaultSpendDeck(c, true, from, toAddr.String(), txID)}

	obs.sendDeck()

	c.Assert(bridge.broadcasts, HasLen, 1)
	in, out := bridge.posted(c, 0)
	c.Check(in, HasLen, 0)
	c.Assert(out, HasLen, 1)
	c.Check(out[0].ObservedPubKey.Equals(from), Equals, true)
	c.Check(out[0].IsFinal(), Equals, false)
}

// When MAYAChain rejects a mempool batch, the observer sends it again one chain
// tx at a time, and that resend is still not final and posts only vault spends:
// the rejected spend stays on deck, the other spend is posted, and the inbound
// to the vault is not posted before it is mined.
func (s *ObserverSuite) TestMempoolDeckRejectedResendStaysNotFinal(c *C) {
	client := &mempoolTestChainClient{}
	vault := stypes.GetRandomPubKey()
	vaultAddr, err := vault.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)
	obs, bridge := s.newPostingObserver(c, "1.136.0", client, vault)
	rejectedID := stypes.GetRandomTxHash().String()
	postedID := stypes.GetRandomTxHash().String()
	deck := vaultSpendDeck(c, true, vault, stypes.GetRandomBTCAddress().String(), rejectedID)
	deck.TxArray = append(deck.TxArray,
		vaultSpendDeck(c, true, vault, stypes.GetRandomBTCAddress().String(), postedID).TxArray[0],
		&types.TxInItem{
			BlockHeight: 100,
			Tx:          stypes.GetRandomTxHash().String(),
			Memo:        "ADD:BTC.BTC",
			Sender:      stypes.GetRandomBTCAddress().String(),
			To:          vaultAddr.String(),
			Coins:       common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(1_000_000))},
			Gas:         common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(1_000))},
		})
	deck.Count = "3"
	obs.onDeck = []types.TxIn{deck}
	bridge.reject = func(msgs []cosmos.Msg) bool {
		for _, msg := range msgs {
			if out, ok := msg.(*stypes.MsgObservedTxOut); ok {
				for _, tx := range out.Txs {
					if tx.Tx.ID.String() == rejectedID {
						return true
					}
				}
			}
		}
		return false
	}

	obs.sendDeck()

	// the batch, then each chain tx with a vault spend
	c.Assert(bridge.attempted, HasLen, 3)
	for _, msgs := range bridge.attempted {
		for _, msg := range msgs {
			out, ok := msg.(*stypes.MsgObservedTxOut)
			c.Assert(ok, Equals, true, Commentf("%T posted from a mempool deck", msg))
			for _, tx := range out.Txs {
				c.Check(tx.IsFinal(), Equals, false)
			}
		}
	}
	c.Assert(bridge.broadcasts, HasLen, 1)
	in, out := bridge.posted(c, 0)
	c.Check(in, HasLen, 0)
	c.Assert(out, HasLen, 1)
	c.Check(out[0].Tx.ID.String(), Equals, postedID)
	c.Check(client.observed, HasLen, 0)
	c.Assert(obs.onDeck, HasLen, 1)
	c.Check(obs.onDeck[0].MemPool, Equals, true)
	c.Assert(obs.onDeck[0].TxArray, HasLen, 1)
	c.Check(obs.onDeck[0].TxArray[0].Tx, Equals, rejectedID)
}

// A mempool deck that could not be sent is kept, already filtered, and sent on
// the next round.
func (s *ObserverSuite) TestMempoolDeckRequeuedWhenSendFails(c *C) {
	client := &mempoolTestChainClient{}
	vault := stypes.GetRandomPubKey()
	obs, bridge := s.newPostingObserver(c, "1.136.0", client, vault)
	txID := stypes.GetRandomTxHash().String()
	obs.onDeck = []types.TxIn{vaultSpendDeck(c, true, vault, stypes.GetRandomBTCAddress().String(), txID)}

	bridge.statusErr = errors.New("mayanode unreachable")
	obs.sendDeck()
	c.Check(bridge.broadcasts, HasLen, 0)
	c.Assert(obs.onDeck, HasLen, 1)
	c.Check(obs.onDeck[0].MemPool, Equals, true)
	c.Check(obs.onDeck[0].Filtered, Equals, true)
	c.Check(obs.onDeck[0].TxArray, HasLen, 1)

	bridge.statusErr = nil
	obs.sendDeck()
	c.Assert(bridge.broadcasts, HasLen, 1)
	_, out := bridge.posted(c, 0)
	c.Assert(out, HasLen, 1)
	c.Check(out[0].IsFinal(), Equals, false)
	c.Check(client.observed, HasLen, 0)
	c.Check(obs.onDeck, HasLen, 0)
}

// While the network version cannot be read, a mempool deck is held: posting it
// as final would complete the outbound on an unmined tx and mark it as reported.
func (s *ObserverSuite) TestMempoolDeckHeldWhileVersionUnknown(c *C) {
	client := &mempoolTestChainClient{}
	vault := stypes.GetRandomPubKey()
	obs, bridge := s.newPostingObserver(c, "1.136.0", client, vault)
	txID := stypes.GetRandomTxHash().String()
	obs.onDeck = []types.TxIn{vaultSpendDeck(c, true, vault, stypes.GetRandomBTCAddress().String(), txID)}

	bridge.versionErr = errors.New("mayanode unreachable")
	obs.sendDeck()
	c.Check(bridge.broadcasts, HasLen, 0)
	c.Check(client.observed, HasLen, 0)
	c.Assert(obs.onDeck, HasLen, 1)
	c.Check(obs.onDeck[0].MemPool, Equals, true)

	bridge.versionErr = nil
	obs.sendDeck()
	c.Assert(bridge.broadcasts, HasLen, 1)
	_, out := bridge.posted(c, 0)
	c.Assert(out, HasLen, 1)
	c.Check(out[0].IsFinal(), Equals, false)
	c.Check(client.observed, HasLen, 0)
	c.Check(obs.onDeck, HasLen, 0)
}

// While the network version cannot be read, ObserveSigned does not cache the
// txid, so the block observation is not filtered out.
func (s *ObserverSuite) TestObserveSignedNotCachedWhileVersionUnknown(c *C) {
	obs, bridge := s.newPostingObserver(c, "1.135.0", &mempoolTestChainClient{})
	bridge.versionErr = errors.New("mayanode unreachable")
	txID := stypes.GetRandomTxHash().String()
	done := make(chan struct{})
	go func() {
		<-obs.globalTxsQueue
		close(done)
	}()
	obs.ObserveSigned(mempoolDeck(common.BTCChain, common.BTCAsset, txID), false)
	<-done
	c.Check(obs.signedTxOutCache.Contains(txID), Equals, false)
}

// Before mempoolNotFinalVersion the legacy behaviour is kept, so a node does not
// vote differently from not-yet-upgraded nodes.
func (s *ObserverSuite) TestMempoolDeckLegacyBeforeActivation(c *C) {
	client := &mempoolTestChainClient{}
	vault := stypes.GetRandomPubKey()
	obs, bridge := s.newPostingObserver(c, "1.135.0", client, vault)
	txID := stypes.GetRandomTxHash().String()
	obs.onDeck = []types.TxIn{vaultSpendDeck(c, true, vault, stypes.GetRandomBTCAddress().String(), txID)}

	obs.sendDeck()

	c.Assert(bridge.broadcasts, HasLen, 1)
	_, out := bridge.posted(c, 0)
	c.Assert(out, HasLen, 1)
	c.Check(out[0].IsFinal(), Equals, true)
	c.Check(client.observed, DeepEquals, []string{txID})
	c.Check(obs.onDeck, HasLen, 0)
}

// Block decks are unaffected.
func (s *ObserverSuite) TestBlockDeckStillPostedAfterActivation(c *C) {
	client := &mempoolTestChainClient{}
	obs, posts := s.newHardeningObserver(c, "1.136.0", common.BTCChain, client)
	txID := stypes.GetRandomTxHash().String()
	deck := mempoolDeck(common.BTCChain, common.BTCAsset, txID)
	deck.MemPool = false
	obs.onDeck = []types.TxIn{deck}

	obs.sendDeck()

	c.Check(*posts, Equals, 1)
	c.Check(client.observed, DeepEquals, []string{txID})
}

// A signer auto-observation must not suppress the block observation once the
// mempool deck it creates is posted as not final (THOR 42b7146a8).
func (s *ObserverSuite) TestObserveSignedAllowsBlockObservationAfterActivation(c *C) {
	for _, tc := range []struct {
		version string
		cached  bool
	}{
		{version: "1.135.0", cached: true},
		{version: "1.136.0", cached: false},
	} {
		obs, _ := s.newHardeningObserver(c, tc.version, common.BTCChain, nil)
		txID := stypes.GetRandomTxHash().String()
		done := make(chan struct{})
		go func() {
			<-obs.globalTxsQueue
			close(done)
		}()
		obs.ObserveSigned(mempoolDeck(common.BTCChain, common.BTCAsset, txID), false)
		<-done
		c.Check(obs.signedTxOutCache.Contains(txID), Equals, tc.cached, Commentf("version %s", tc.version))
	}
}

// observeSignedAt runs ObserveSigned for a signer auto-observation of txID
// while the bridge reports version, and returns the deck it queued.
func observeSignedAt(c *C, obs *Observer, bridge *postingTestBridge, version string, vault common.PubKey, to, txID string) types.TxIn {
	bridge.version = semver.MustParse(version)
	signed := vaultSpendDeck(c, true, vault, to, txID)
	signed.Filtered = true
	signed.TxArray[0].ObservedVaultPubKey = vault
	queued := make(chan types.TxIn, 1)
	go func() { queued <- <-obs.globalTxsQueue }()
	obs.ObserveSigned(signed, false)
	return <-queued
}

// finalOutbounds returns the txids posted as final outbound observations.
func finalOutbounds(c *C, bridge *postingTestBridge) (txIDs []string) {
	for i := range bridge.broadcasts {
		_, out := bridge.posted(c, i)
		for _, tx := range out {
			if tx.IsFinal() {
				txIDs = append(txIDs, tx.Tx.ID.String())
			}
		}
	}
	return txIDs
}

// A txid cached by ObserveSigned before mempoolNotFinalVersion must not hide the
// block observation once sendDeck runs at that version: the signer's mempool
// deck is then posted as not final, so the block observation is this node's
// only final vote. Covered with the mempool deck sent before the block deck and
// with the block deck processed first.
func (s *ObserverSuite) TestPreActivationSignedTxOutDoesNotHideBlockObservation(c *C) {
	for _, blockFirst := range []bool{false, true} {
		comment := Commentf("block deck first: %v", blockFirst)
		client := &mempoolTestChainClient{}
		vault := stypes.GetRandomPubKey()
		obs, bridge := s.newPostingObserver(c, "1.135.0", client, vault)
		txID := stypes.GetRandomTxHash().String()
		to := stypes.GetRandomBTCAddress().String()

		signed := observeSignedAt(c, obs, bridge, "1.135.0", vault, to, txID)
		c.Assert(obs.signedTxOutCache.Contains(txID), Equals, true, comment)

		// the network reaches mempoolNotFinalVersion before the deck is sent
		bridge.version = mempoolNotFinalVersion
		block := vaultSpendDeck(c, false, vault, to, txID)
		if blockFirst {
			obs.onDeck = []types.TxIn{block, signed}
			obs.sendDeck()
		} else {
			obs.onDeck = []types.TxIn{signed}
			obs.sendDeck()
			c.Assert(bridge.broadcasts, HasLen, 1, comment)
			_, out := bridge.posted(c, 0)
			c.Assert(out, HasLen, 1, comment)
			c.Check(out[0].IsFinal(), Equals, false, comment)
			c.Check(finalOutbounds(c, bridge), HasLen, 0, comment)

			obs.onDeck = []types.TxIn{block}
			obs.sendDeck()
		}

		c.Check(finalOutbounds(c, bridge), DeepEquals, []string{txID}, comment)
		c.Check(client.observed, DeepEquals, []string{txID}, comment)
		c.Check(obs.onDeck, HasLen, 0, comment)
		c.Check(obs.signedTxOutCache.Contains(txID), Equals, false, comment)
	}
}

// Before mempoolNotFinalVersion the cache still filters the block observation,
// and while the version is unknown a block deck that hits the cache is held
// unfiltered rather than guessed either way.
func (s *ObserverSuite) TestSignedTxOutCacheBeforeActivationAndVersionUnknown(c *C) {
	client := &mempoolTestChainClient{}
	vault := stypes.GetRandomPubKey()
	obs, bridge := s.newPostingObserver(c, "1.135.0", client, vault)
	to := stypes.GetRandomBTCAddress().String()

	// pre-activation: the legacy filter is kept
	txID := stypes.GetRandomTxHash().String()
	observeSignedAt(c, obs, bridge, "1.135.0", vault, to, txID)
	obs.onDeck = []types.TxIn{vaultSpendDeck(c, false, vault, to, txID)}
	obs.sendDeck()
	c.Check(bridge.broadcasts, HasLen, 0)
	c.Check(obs.onDeck, HasLen, 0)
	c.Check(obs.signedTxOutCache.Contains(txID), Equals, true)

	// version unknown: the block deck is held untouched
	txID = stypes.GetRandomTxHash().String()
	observeSignedAt(c, obs, bridge, "1.135.0", vault, to, txID)
	bridge.versionErr = errors.New("mayanode unreachable")
	obs.onDeck = []types.TxIn{vaultSpendDeck(c, false, vault, to, txID)}
	obs.sendDeck()
	c.Check(bridge.broadcasts, HasLen, 0)
	c.Assert(obs.onDeck, HasLen, 1)
	c.Check(obs.onDeck[0].Filtered, Equals, false)

	// once the version is known to be activated the held deck is posted as final
	bridge.versionErr = nil
	bridge.version = mempoolNotFinalVersion
	obs.sendDeck()
	c.Check(finalOutbounds(c, bridge), DeepEquals, []string{txID})
	c.Check(obs.onDeck, HasLen, 0)
	c.Check(obs.signedTxOutCache.Len(), Equals, 0)
}

// One invalid item must be dropped on its own. Before, a zero-gas item (stripped
// to no gas) failed ValidateBasic for the whole MsgObservedTxIn, which Broadcast
// swallows as code 6, and an item whose vault is neither sender nor recipient
// made GetObservationsStdTx fail, re-queueing the whole chunk forever.
func (s *ObserverSuite) TestInvalidObservationDroppedIndividually(c *C) {
	obs := s.newObserverForGetThorchainTxInsTests(c)
	vaultPubKey := stypes.GetRandomPubKey()
	vaultAddr, err := vaultPubKey.GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	item := func(gas common.Gas, to string) *types.TxInItem {
		return &types.TxInItem{
			BlockHeight:         100,
			Tx:                  stypes.GetRandomTxHash().String(),
			Memo:                "SWAP:BTC.BTC:" + stypes.GetRandomBTCAddress().String(),
			Sender:              stypes.GetRandomETHAddress().String(),
			To:                  to,
			Coins:               common.Coins{common.NewCoin(common.ETHAsset, cosmos.NewUint(1_000_000))},
			Gas:                 gas,
			ObservedVaultPubKey: vaultPubKey,
		}
	}
	good := common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(1_000))}
	txIn := types.TxIn{
		Chain: common.ETHChain,
		TxArray: []*types.TxInItem{
			item(good, vaultAddr.String()),
			item(common.Gas{common.NewCoin(common.ETHAsset, cosmos.ZeroUint())}, vaultAddr.String()),
			item(good, stypes.GetRandomETHAddress().String()),
			item(good, vaultAddr.String()),
		},
	}

	txs, err := obs.getMayachainTxIns(txIn)
	c.Assert(err, IsNil)
	c.Assert(txs, HasLen, 2)
	c.Check(txs[0].Tx.ID.String(), Equals, txIn.TxArray[0].Tx)
	c.Check(txs[1].Tx.ID.String(), Equals, txIn.TxArray[3].Tx)

	msgs, _, _, err := s.bridge.GetObservationsStdTx(txs)
	c.Assert(err, IsNil)
	c.Assert(msgs, HasLen, 1)
	c.Assert(msgs[0].ValidateBasic(), IsNil)
}
