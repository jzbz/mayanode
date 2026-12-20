package observer

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/blang/semver"
	sdk "github.com/cosmos/cosmos-sdk/types"
	lru "github.com/hashicorp/golang-lru"
	"github.com/mr-tron/base58"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	stypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// voteBridge counts the observations broadcast to MAYAChain per tx, height
// and vault.
type voteBridge struct {
	activationBridge
	statusErr error
	votes     map[string]int
}

func (b *voteBridge) FetchNodeStatus() (stypes.NodeStatus, error) {
	if b.statusErr != nil {
		return stypes.NodeStatus_Unknown, b.statusErr
	}
	return b.activationBridge.FetchNodeStatus()
}

func (b *voteBridge) GetObservationsStdTx(txs stypes.ObservedTxs) ([]cosmos.Msg, []int, []int, error) {
	if len(txs) == 0 {
		return nil, nil, nil, nil
	}
	accepted := make([]int, len(txs))
	for i := range txs {
		accepted[i] = i
	}
	return []cosmos.Msg{stypes.NewMsgObservedTxIn(txs, nil)}, accepted, nil, nil
}

func (b *voteBridge) BroadcastObservations(msgs ...sdk.Msg) (common.TxID, error) {
	return b.Broadcast(msgs...)
}

func (b *voteBridge) Broadcast(msgs ...sdk.Msg) (common.TxID, error) {
	for _, msg := range msgs {
		if m, ok := msg.(*stypes.MsgObservedTxIn); ok {
			for _, tx := range m.Txs {
				b.votes[fmt.Sprintf("%s/%d/%s", tx.Tx.ID, tx.BlockHeight, tx.ObservedPubKey)]++
			}
		}
	}
	return common.TxID("ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789"), nil
}

// totalVotes returns the number of votes broadcast, and fails if any
// observation was voted more than once.
func (b *voteBridge) totalVotes(c *C) int {
	total := 0
	for k, n := range b.votes {
		c.Check(n, Equals, 1, Commentf("observation %s voted %d times", k, n))
		total += n
	}
	return total
}

// dedupFixture is an observer of SOL with the vaults A and B, posting to a
// voteBridge from a journal-syncing leveldb (syncStorage).
type dedupFixture struct {
	o      *Observer
	bridge *voteBridge
	stor   *syncStorage
	vaultA common.PubKey
	addrA  string
	vaultB common.PubKey
	addrB  string
	user   string
}

func newDedupFixture(c *C) *dedupFixture {
	o, stor := newSyncObserver(c)
	bridge := &voteBridge{activationBridge: activationBridge{version: semver.MustParse("1.136.0")}, votes: map[string]int{}}
	o.mayachainBridge = bridge
	pkm, err := pubkeymanager.NewPubKeyManager(bridge, nil)
	c.Assert(err, IsNil)
	o.pubkeyMgr = pkm
	o.tssKeysignMetricMgr = metrics.NewTssKeysignMetricMgr()
	o.signedTxOutCache, err = lru.New(signedTxOutCacheSize)
	c.Assert(err, IsNil)
	o.postedTxs, err = lru.New(postedTxsCacheSize)
	c.Assert(err, IsNil)
	f := &dedupFixture{o: o, bridge: bridge, stor: stor, user: base58.Encode(bytesOf(7))}
	f.vaultA, f.addrA = f.addVault(c)
	f.vaultB, f.addrB = f.addVault(c)
	return f
}

func (f *dedupFixture) addVault(c *C) (common.PubKey, string) {
	secp := stypes.GetRandomPubKey()
	eddsa := stypes.GetRandomEd25519PubKey()
	f.o.pubkeyMgr.AddPubKey(secp, eddsa, false)
	addr, err := eddsa.GetAddress(common.SOLChain)
	c.Assert(err, IsNil)
	return secp, addr.String()
}

// item is a SOL transfer as a vault scan reports it (unfiltered).
func (f *dedupFixture) item(sig, from, to string) *types.TxInItem {
	return &types.TxInItem{
		BlockHeight: 100,
		Tx:          sig,
		Memo:        "MIGRATE:10",
		Sender:      from,
		To:          to,
		Coins:       common.Coins{common.NewCoin(common.SOLAsset, cosmos.NewUint(100_000_000))},
		Gas:         common.Gas{common.NewCoin(common.SOLAsset, cosmos.NewUint(500))},
	}
}

// report sends a vault scan's report of items and returns the deck save ack.
func (f *dedupFixture) report(c *C, items ...*types.TxInItem) error {
	saved := make(chan error, 1)
	f.o.globalTxsQueue <- types.TxIn{Chain: common.SOLChain, TxArray: items, OnDeckSaved: saved}
	return waitAck(c, saved)
}

// copyOf is an equal item at another address, as the other vault's scan
// reports it.
func copyOf(item *types.TxInItem) *types.TxInItem {
	cp := *item
	return &cp
}

func (f *dedupFixture) deckItems() int {
	f.o.lock.Lock()
	defer f.o.lock.Unlock()
	n := 0
	for _, in := range f.o.onDeck {
		n += len(in.TxArray)
	}
	return n
}

func storedItems(c *C, o *Observer) int {
	stored, err := o.storage.GetOnDeckTxs()
	c.Assert(err, IsNil)
	n := 0
	for _, in := range stored {
		n += len(in.TxArray)
	}
	return n
}

// Review (sol_scanner.go:478): vault A reports a migration A -> B and the
// deck save fails, B reports the same migration. The duplicate is dropped,
// and its ack waits for a synced save of the deck that still holds A's copy,
// so B moves its cursor only once the migration is durable. After a restart
// the deck holds it once and it is voted once.
func (s *ObserverActivationSuite) TestDuplicateReportAckedAfterSyncedSave(c *C) {
	f := newDedupFixture(c)
	defer close(f.o.stopChan)
	sig := solSignature(c, 88)
	migration := f.item(sig, f.addrA, f.addrB)

	f.stor.syncErr.Store(true)
	c.Assert(f.report(c, migration), NotNil, Commentf("A's failed save is acked as failed"))
	f.stor.syncErr.Store(false)
	base := f.stor.syncs.Load()
	c.Assert(f.report(c, copyOf(migration)), IsNil)
	c.Check(f.stor.syncs.Load(), Equals, base+1, Commentf("the duplicate is acked after a synced save"))
	c.Check(f.deckItems(), Equals, 1)
	c.Check(storedItems(c, f.o), Equals, 1)

	// restart: a new observer restores the saved deck
	o2 := &Observer{}
	*o2 = *f.o
	o2.onDeck = nil
	o2.restoreDeck()
	c.Assert(o2.onDeck, HasLen, 1)
	c.Check(o2.onDeck[0].TxArray, HasLen, 1)
	o2.sendDeck()
	c.Check(f.bridge.totalVotes(c), Equals, 2, Commentf("one outbound vote for A, one inbound vote for B"))
}

// A failed synced save of the duplicate is acked as failed too: B keeps its
// cursor.
func (s *ObserverActivationSuite) TestDuplicateReportAcksSyncError(c *C) {
	f := newDedupFixture(c)
	defer close(f.o.stopChan)
	migration := f.item(solSignature(c, 88), f.addrA, f.addrB)
	c.Assert(f.report(c, migration), IsNil)
	f.stor.syncErr.Store(true)
	c.Check(f.report(c, copyOf(migration)), NotNil)
	c.Check(f.deckItems(), Equals, 1)
}

// The second vault may report the migration after the deck holding the first
// report was posted (its scan lagged a pass): it is not voted again.
func (s *ObserverActivationSuite) TestDuplicateReportAfterPostNotVoted(c *C) {
	f := newDedupFixture(c)
	defer close(f.o.stopChan)
	migration := f.item(solSignature(c, 88), f.addrA, f.addrB)
	c.Assert(f.report(c, migration), IsNil)
	f.o.sendDeck()
	c.Check(f.bridge.totalVotes(c), Equals, 2)
	c.Check(f.deckItems(), Equals, 0)

	c.Assert(f.report(c, copyOf(migration)), IsNil)
	c.Check(f.deckItems(), Equals, 0)
	f.o.sendDeck()
	c.Check(f.bridge.totalVotes(c), Equals, 2, Commentf("duplicate voted after the first report was posted"))

	// another observation of the same tx is still voted
	other := copyOf(migration)
	other.BlockHeight++
	c.Assert(f.report(c, other), IsNil)
	f.o.sendDeck()
	c.Check(f.bridge.totalVotes(c), Equals, 4)
}

// A deck whose post failed is kept filtered (with the vault filled in and the
// migration split into an outbound and an inbound copy): the unfiltered
// duplicate of the other vault still matches it.
func (s *ObserverActivationSuite) TestDuplicateReportOfFilteredDeck(c *C) {
	f := newDedupFixture(c)
	defer close(f.o.stopChan)
	migration := f.item(solSignature(c, 88), f.addrA, f.addrB)
	c.Assert(f.report(c, migration), IsNil)
	f.bridge.statusErr = errors.New("mayanode unreachable")
	f.o.sendDeck()
	c.Assert(f.o.onDeck, HasLen, 1)
	c.Check(f.o.onDeck[0].Filtered, Equals, true)
	c.Check(f.deckItems(), Equals, 2)

	c.Assert(f.report(c, copyOf(migration)), IsNil)
	c.Check(f.deckItems(), Equals, 2)
	f.bridge.statusErr = nil
	f.o.sendDeck()
	c.Check(f.bridge.totalVotes(c), Equals, 2)
}

// A duplicate whose original is in another chunk of the deck (100
// observations per chunk) is not voted: GetObservationsStdTx only drops
// duplicates within one chunk.
func (s *ObserverActivationSuite) TestDuplicateReportAcrossChunks(c *C) {
	f := newDedupFixture(c)
	defer close(f.o.stopChan)
	items := make([]*types.TxInItem, 0, maxTxArrayLen+50)
	for i := 0; i < maxTxArrayLen+50; i++ {
		items = append(items, f.item(solSigN(c, i), f.user, f.addrB))
	}
	c.Assert(f.report(c, items...), IsNil)
	fresh := f.item(solSigN(c, maxTxArrayLen+50), f.user, f.addrB)
	c.Assert(f.report(c, copyOf(items[10]), fresh), IsNil)
	c.Check(f.deckItems(), Equals, maxTxArrayLen+51)
	f.o.sendDeck()
	c.Check(f.bridge.totalVotes(c), Equals, maxTxArrayLen+51)
}

// Only exact duplicates of the same chain and mempool state are dropped: a
// mempool and a block observation of a tx are both kept, so are two
// observations of a tx at different heights, and an unfiltered mempool item
// is not matched against the signer's filtered mempool observation (which may
// not cover the inbound side of a vault-to-vault transfer).
func (s *ObserverActivationSuite) TestDuplicateReportScope(c *C) {
	f := newDedupFixture(c)
	defer close(f.o.stopChan)
	item := f.item(solSignature(c, 88), f.addrA, f.addrB)

	send := func(txIn types.TxIn) {
		saved := make(chan error, 1)
		txIn.OnDeckSaved = saved
		f.o.globalTxsQueue <- txIn
		c.Assert(waitAck(c, saved), IsNil)
	}
	send(types.TxIn{Chain: common.SOLChain, TxArray: []*types.TxInItem{item}})
	send(types.TxIn{Chain: common.SOLChain, MemPool: true, TxArray: []*types.TxInItem{copyOf(item)}})
	signed := copyOf(item)
	signed.ObservedVaultPubKey = f.vaultA
	send(types.TxIn{Chain: common.SOLChain, MemPool: true, Filtered: true, TxArray: []*types.TxInItem{signed}})
	later := copyOf(item)
	later.BlockHeight++
	send(types.TxIn{Chain: common.SOLChain, TxArray: []*types.TxInItem{later}})
	c.Check(f.deckItems(), Equals, 4)

	// exact duplicates of each are dropped
	send(types.TxIn{Chain: common.SOLChain, TxArray: []*types.TxInItem{copyOf(item), copyOf(later)}})
	send(types.TxIn{Chain: common.SOLChain, MemPool: true, TxArray: []*types.TxInItem{copyOf(item)}})
	send(types.TxIn{Chain: common.SOLChain, MemPool: true, Filtered: true, TxArray: []*types.TxInItem{copyOf(signed)}})
	c.Check(f.deckItems(), Equals, 4)

	// so is one in a report without an ack (another chain's scanner), and
	// the acked duplicate still syncs the deck once
	base := f.stor.syncs.Load()
	f.o.globalTxsQueue <- types.TxIn{Chain: common.SOLChain, TxArray: []*types.TxInItem{copyOf(item)}}
	send(types.TxIn{Chain: common.SOLChain, TxArray: []*types.TxInItem{copyOf(item)}})
	c.Check(f.stor.syncs.Load(), Equals, base+1)
	c.Check(f.deckItems(), Equals, 4)
}

// solSigN returns a distinct SOL signature (87 or 88 characters) for n.
func solSigN(c *C, n int) string {
	for i := 0; i < 1_000; i++ {
		h1 := sha256.Sum256([]byte{byte(n), byte(n >> 8), byte(i), 1})
		h2 := sha256.Sum256([]byte{byte(n), byte(n >> 8), byte(i), 2})
		if s := base58.Encode(append(h1[:], h2[:]...)); len(s) >= 87 {
			return s
		}
	}
	c.Fatalf("no signature for %d", n)
	return ""
}

// Only the items MAYAChain took are recorded as posted: an item that was not sent
// (for instance after a transient vault lookup failure) is voted when it is
// observed again (MR !889 review). Nothing is recorded for a deck that is not
// final.
func (s *ObserverActivationSuite) TestRecordPostedOnlySentItems(c *C) {
	f := newDedupFixture(c)
	defer close(f.o.stopChan)
	sent := f.item(solSigN(c, 1), f.user, f.addrA)
	dropped := f.item(solSigN(c, 2), f.user, f.addrA)
	for _, item := range []*types.TxInItem{sent, dropped} {
		item.ObservedVaultPubKey = f.vaultA
	}
	txIn := types.TxIn{Chain: common.SOLChain, Finalised: true, Filtered: true, TxArray: []*types.TxInItem{sent, dropped}}

	notFinal := txIn
	notFinal.Finalised = false
	f.o.recordPosted(notFinal, []*types.TxInItem{sent})
	c.Check(f.o.wasPosted(txIn, sent), Equals, false)

	f.o.recordPosted(txIn, []*types.TxInItem{sent})
	c.Check(f.o.wasPosted(txIn, sent), Equals, true)
	c.Check(f.o.wasPosted(txIn, dropped), Equals, false)
}
