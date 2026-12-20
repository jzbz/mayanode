package observer

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/blang/semver"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"
	stypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type ObserverErrataSuite struct {
	retryInterval time.Duration
}

var _ = Suite(&ObserverErrataSuite{})

func (s *ObserverErrataSuite) SetUpTest(c *C) {
	s.retryInterval = errataRetryInterval
	errataRetryInterval = 10 * time.Millisecond
}

func (s *ObserverErrataSuite) TearDownTest(c *C) {
	errataRetryInterval = s.retryInterval
}

// errataBridge fails the first versionFailures version lookups (-1: all of
// them) and records the errata it broadcasts. The node status, the tx details,
// the broadcast and the committed tx lookup answer as configured; by default
// the node is active, the tx is not reverted, the broadcast succeeds and the
// broadcast tx is committed with code 0. It is used from the observer's
// errata goroutine, so its state is guarded.
type errataBridge struct {
	mayaclient.MayachainBridge
	mu              sync.Mutex
	versionFailures int
	versionCalls    int
	notActive       bool
	statusErr       error
	reverted        bool
	detailsErr      error
	broadcastErr    error
	lookups         int
	broadcasts      []common.TxID
	height          int64
	neverCommit     bool   // the broadcast tx is in no block
	commitCode      uint32 // the code of the committed broadcast tx
	commitErr       error  // the committed tx lookup fails
	commitLookups   int
}

func (b *errataBridge) GetBlockHeight() (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.height, nil
}

func (b *errataBridge) GetCommittedTx(txHash common.TxID) (mayaclient.CommittedTx, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.commitLookups++
	switch {
	case b.commitErr != nil:
		return mayaclient.CommittedTx{}, b.commitErr
	case b.neverCommit:
		return mayaclient.CommittedTx{}, mayaclient.ErrTxNotCommitted
	}
	return mayaclient.CommittedTx{Height: b.height, Code: b.commitCode}, nil
}

func (b *errataBridge) set(f func(b *errataBridge)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f(b)
}

func (b *errataBridge) GetMayachainVersion() (semver.Version, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.versionCalls++
	if b.versionFailures < 0 || b.versionCalls <= b.versionFailures {
		return semver.Version{}, errors.New("mayanode unreachable")
	}
	return semver.MustParse("1.136.0"), nil
}

func (b *errataBridge) FetchNodeStatus() (stypes.NodeStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lookups++
	if b.statusErr != nil {
		return stypes.NodeStatus_Unknown, b.statusErr
	}
	if b.notActive {
		return stypes.NodeStatus_Standby, nil
	}
	return stypes.NodeStatus_Active, nil
}

func (b *errataBridge) GetTxDetails(txID common.TxID) (openapi.TxDetailsResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lookups++
	if b.detailsErr != nil {
		return openapi.TxDetailsResponse{}, b.detailsErr
	}
	id := txID.String()
	reverted := b.reverted
	return openapi.TxDetailsResponse{TxId: &id, Reverted: &reverted}, nil
}

func (b *errataBridge) GetErrataMsg(txID common.TxID, chain common.Chain) sdk.Msg {
	return &stypes.MsgErrataTx{TxID: txID, Chain: chain}
}

func (b *errataBridge) Broadcast(msgs ...sdk.Msg) (common.TxID, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, msg := range msgs {
		if errata, ok := msg.(*stypes.MsgErrataTx); ok {
			b.broadcasts = append(b.broadcasts, errata.TxID)
		}
	}
	if b.broadcastErr != nil {
		return common.BlankTxID, b.broadcastErr
	}
	// every broadcast is a new MAYAChain tx
	return common.TxID(fmt.Sprintf("%064X", len(b.broadcasts))), nil
}

func (b *errataBridge) calls() (int, []common.TxID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.versionCalls, append([]common.TxID(nil), b.broadcasts...)
}

func (b *errataBridge) lookupCalls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lookups
}

func newErrataObserver(c *C, bridge *errataBridge, path string) *Observer {
	storage, err := NewObserverStorage(path, config.LevelDBOptions{})
	c.Assert(err, IsNil)
	return &Observer{
		logger:            log.With().Str("module", "observer-errata-test").Logger(),
		lock:              &sync.Mutex{},
		stopChan:          make(chan struct{}),
		globalErrataQueue: make(chan types.ErrataBlock),
		mayachainBridge:   bridge,
		storage:           storage,
		errCounter: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "observer_errata_test_errors_total",
			Help: "observer errors in the errata tests",
		}, []string{"error_name", "additional"}),
	}
}

// waitFor polls cond until it holds or a second has passed.
func waitFor(cond func() bool) bool {
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return cond()
}

var errataTxID = common.TxID("0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF")

func errataBlockFor(chain common.Chain) types.ErrataBlock {
	return types.ErrataBlock{
		Height: 10,
		Txs:    []types.ErrataTx{{TxID: errataTxID, Chain: chain}},
	}
}

func (s *ObserverErrataSuite) TestErrataRetriedAfterVersionError(c *C) {
	bridge := &errataBridge{versionFailures: 1}
	o := newErrataObserver(c, bridge, "")
	go o.processErrataTx()
	defer close(o.stopChan)

	o.globalErrataQueue <- errataBlockFor("BSC")
	c.Assert(waitFor(func() bool {
		_, sent := bridge.calls()
		return len(sent) > 0
	}), Equals, true, Commentf("errata never broadcast after the version lookup recovered"))

	// broadcast exactly once, and nothing left to retry
	time.Sleep(5 * errataRetryInterval)
	calls, sent := bridge.calls()
	c.Check(calls >= 2, Equals, true)
	c.Check(sent, DeepEquals, []common.TxID{errataTxID})
}

func (s *ObserverErrataSuite) TestPendingErrataSurvivesRestart(c *C) {
	path := filepath.Join(c.MkDir(), "observer")

	// the first observer cannot read the version and stops with the errata pending
	down := &errataBridge{versionFailures: -1}
	o := newErrataObserver(c, down, path)
	go o.processErrataTx()
	o.globalErrataQueue <- errataBlockFor("BSC")
	c.Assert(waitFor(func() bool {
		calls, _ := down.calls()
		return calls > 0
	}), Equals, true)
	close(o.stopChan)
	time.Sleep(5 * errataRetryInterval)
	c.Assert(o.storage.Close(), IsNil)
	_, sent := down.calls()
	c.Check(sent, HasLen, 0)

	// a new observer on the same storage sends it once MAYANode answers
	up := &errataBridge{}
	o = newErrataObserver(c, up, path)
	go o.processErrataTx()
	defer close(o.stopChan)
	c.Assert(waitFor(func() bool {
		_, upSent := up.calls()
		return len(upSent) > 0
	}), Equals, true, Commentf("pending errata not sent after restart"))
	time.Sleep(5 * errataRetryInterval)
	_, sent = up.calls()
	c.Check(sent, DeepEquals, []common.TxID{errataTxID})
}

// pendingErrataTxIDs returns the txids still waiting in the outbox.
func pendingErrataTxIDs(c *C, o *Observer) []common.TxID {
	pending, err := o.storage.GetPendingErrata()
	c.Assert(err, IsNil)
	var ids []common.TxID
	for _, item := range pending {
		ids = append(ids, item.Tx.TxID)
	}
	return ids
}

func (s *ObserverErrataSuite) TestPendingErrataDroppedWhenNoLongerApplies(c *C) {
	unreachable := errors.New("mayanode unreachable")
	for _, bridge := range []*errataBridge{
		// MAYAChain already reverted the tx: the errata was applied
		{reverted: true, broadcastErr: unreachable},
		// MAYANode rejects errata from a node that is not active
		{notActive: true, broadcastErr: unreachable},
	} {
		// left pending by a previous run whose broadcast kept failing
		o := newErrataObserver(c, bridge, "")
		c.Assert(o.storage.AddErrataBlock(errataBlockFor(common.BTCChain)), IsNil)

		o.retryPendingErrata()
		_, sent := bridge.calls()
		c.Check(sent, HasLen, 0, Commentf("errata broadcast although it no longer applies"))
		c.Check(pendingErrataTxIDs(c, o), HasLen, 0, Commentf("errata still pending although it no longer applies"))
		c.Assert(o.storage.Close(), IsNil)
	}
}

func (s *ObserverErrataSuite) TestPendingErrataKeptWhenLookupFails(c *C) {
	unreachable := errors.New("mayanode unreachable")
	for _, bridge := range []*errataBridge{
		{statusErr: unreachable, broadcastErr: unreachable},
		{detailsErr: unreachable, broadcastErr: unreachable},
		// a failed lookup must not hide an answer that would drop the entry
		{statusErr: unreachable, reverted: true, broadcastErr: unreachable},
	} {
		o := newErrataObserver(c, bridge, "")
		c.Assert(o.storage.AddErrataBlock(errataBlockFor(common.BTCChain)), IsNil)

		o.retryPendingErrata()
		o.retryPendingErrata()
		c.Check(bridge.lookupCalls() > 0, Equals, true, Commentf("MAYANode never asked"))
		c.Check(pendingErrataTxIDs(c, o), DeepEquals, []common.TxID{errataTxID})

		// once MAYANode answers and the broadcast goes through, the errata is
		// reported, and removed once the next retry finds the vote committed
		bridge.mu.Lock()
		bridge.statusErr, bridge.detailsErr, bridge.reverted, bridge.broadcastErr = nil, nil, false, nil
		bridge.mu.Unlock()
		o.retryPendingErrata()
		o.retryPendingErrata()
		c.Check(pendingErrataTxIDs(c, o), HasLen, 0)
		_, sent := bridge.calls()
		c.Check(sent[len(sent)-1], Equals, errataTxID)
		c.Assert(o.storage.Close(), IsNil)
	}
}

func (s *ObserverErrataSuite) TestPendingErrataResentWhileItApplies(c *C) {
	bridge := &errataBridge{broadcastErr: errors.New("mayanode unreachable")}
	o := newErrataObserver(c, bridge, "")
	c.Assert(o.storage.AddErrataBlock(errataBlockFor(common.BTCChain)), IsNil)

	for i := 0; i < 3; i++ {
		o.retryPendingErrata()
	}
	c.Check(bridge.lookupCalls() >= 3, Equals, true, Commentf("MAYANode not asked before each retry"))
	_, sent := bridge.calls()
	c.Check(sent, DeepEquals, []common.TxID{errataTxID, errataTxID, errataTxID})
	c.Check(pendingErrataTxIDs(c, o), DeepEquals, []common.TxID{errataTxID})
	c.Assert(o.storage.Close(), IsNil)
}

// The broadcast only says MAYANode took the vote into its mempool. A vote that
// never reaches a block must stay pending, across a restart too, and be sent
// again once it cannot be committed any more; once it is committed, retries
// stop.
func (s *ObserverErrataSuite) TestErrataVoteKeptUntilCommittedAcrossRestart(c *C) {
	path := filepath.Join(c.MkDir(), "observer")

	// the broadcast succeeds but the tx never reaches a block
	first := &errataBridge{height: 100, neverCommit: true}
	o := newErrataObserver(c, first, path)
	c.Assert(o.storage.AddErrataBlock(errataBlockFor(common.BTCChain)), IsNil)
	o.retryPendingErrata()
	_, sent := first.calls()
	c.Assert(sent, DeepEquals, []common.TxID{errataTxID})
	c.Check(pendingErrataTxIDs(c, o), DeepEquals, []common.TxID{errataTxID}, Commentf("vote dropped before it was committed"))
	// while it may still be committed, it is not voted again
	first.set(func(b *errataBridge) { b.height++ })
	o.retryPendingErrata()
	_, sent = first.calls()
	c.Check(sent, HasLen, 1)
	// the same errata reported again keeps the vote already sent
	c.Assert(o.storage.AddErrataBlock(errataBlockFor(common.BTCChain)), IsNil)
	o.retryPendingErrata()
	_, sent = first.calls()
	c.Check(sent, HasLen, 1)
	c.Assert(o.storage.Close(), IsNil)

	// restart: the vote is still pending and is sent again once the tx can no
	// longer be committed
	second := &errataBridge{height: 101, neverCommit: true}
	o = newErrataObserver(c, second, path)
	o.retryPendingErrata()
	_, sent = second.calls()
	c.Check(sent, HasLen, 0, Commentf("vote sent again while the first may still be committed"))
	c.Check(pendingErrataTxIDs(c, o), DeepEquals, []common.TxID{errataTxID})

	second.set(func(b *errataBridge) { b.height = 100 + errataCommitTimeoutBlocks + 1 })
	o.retryPendingErrata()
	_, sent = second.calls()
	c.Check(sent, DeepEquals, []common.TxID{errataTxID}, Commentf("lost vote not sent again after a restart"))
	c.Check(pendingErrataTxIDs(c, o), DeepEquals, []common.TxID{errataTxID})

	// the new vote is committed: the errata is done and no more votes are sent
	second.set(func(b *errataBridge) { b.neverCommit = false })
	o.retryPendingErrata()
	c.Check(pendingErrataTxIDs(c, o), HasLen, 0)
	second.set(func(b *errataBridge) { b.height += 2 * errataCommitTimeoutBlocks })
	o.retryPendingErrata()
	_, sent = second.calls()
	c.Check(sent, HasLen, 1)
	c.Assert(o.storage.Close(), IsNil)
}

func (s *ObserverErrataSuite) TestErrataVoteResentWhenItFailsInItsBlock(c *C) {
	bridge := &errataBridge{height: 100, commitCode: 99}
	o := newErrataObserver(c, bridge, "")
	c.Assert(o.storage.AddErrataBlock(errataBlockFor(common.BTCChain)), IsNil)
	o.retryPendingErrata()
	o.retryPendingErrata()
	_, sent := bridge.calls()
	c.Check(sent, DeepEquals, []common.TxID{errataTxID, errataTxID})
	c.Check(pendingErrataTxIDs(c, o), DeepEquals, []common.TxID{errataTxID})

	bridge.set(func(b *errataBridge) { b.commitCode = 0 })
	o.retryPendingErrata()
	c.Check(pendingErrataTxIDs(c, o), HasLen, 0)
	_, sent = bridge.calls()
	c.Check(sent, HasLen, 2)
	c.Assert(o.storage.Close(), IsNil)
}

func (s *ObserverErrataSuite) TestErrataVoteNotResentWhenCommitLookupFails(c *C) {
	bridge := &errataBridge{height: 100, commitErr: errors.New("tx indexing is disabled")}
	o := newErrataObserver(c, bridge, "")
	c.Assert(o.storage.AddErrataBlock(errataBlockFor(common.BTCChain)), IsNil)
	o.retryPendingErrata()
	bridge.set(func(b *errataBridge) { b.height += 2 * errataCommitTimeoutBlocks })
	o.retryPendingErrata()
	o.retryPendingErrata()
	_, sent := bridge.calls()
	c.Check(sent, DeepEquals, []common.TxID{errataTxID}, Commentf("vote sent again although its tx may be committed"))
	c.Check(pendingErrataTxIDs(c, o), DeepEquals, []common.TxID{errataTxID})

	// it is still dropped once the errata reached consensus
	bridge.set(func(b *errataBridge) { b.reverted = true })
	o.retryPendingErrata()
	c.Check(pendingErrataTxIDs(c, o), HasLen, 0)
	c.Assert(o.storage.Close(), IsNil)
}

// A vote that is lost every time is sent 1+errataMaxResends times and then
// dropped, whether its tx fails in its block or never reaches one (e.g. a
// code 6 CheckTx rejection, which Broadcast reports as sent).
func (s *ObserverErrataSuite) TestErrataVoteResendsCapped(c *C) {
	for _, bridge := range []*errataBridge{
		{height: 100, commitCode: 99},
		{height: 100, neverCommit: true},
	} {
		path := filepath.Join(c.MkDir(), "observer")
		o := newErrataObserver(c, bridge, path)
		c.Assert(o.storage.AddErrataBlock(errataBlockFor(common.BTCChain)), IsNil)
		for i := 0; i < 3*(errataMaxResends+1); i++ {
			if i == errataMaxResends {
				// the count survives a restart
				c.Assert(o.storage.Close(), IsNil)
				o = newErrataObserver(c, bridge, path)
			}
			o.retryPendingErrata()
			// past the commit window on every retry
			bridge.set(func(b *errataBridge) { b.height += errataCommitTimeoutBlocks + 1 })
		}
		_, sent := bridge.calls()
		c.Check(sent, HasLen, 1+errataMaxResends, Commentf("neverCommit=%v", bridge.neverCommit))
		c.Check(pendingErrataTxIDs(c, o), HasLen, 0, Commentf("neverCommit=%v", bridge.neverCommit))
		c.Assert(o.storage.Close(), IsNil)
	}
}

// A broadcast that fails sends nothing, so it does not count as a resend.
func (s *ObserverErrataSuite) TestErrataFailedBroadcastNotCountedAsResend(c *C) {
	bridge := &errataBridge{height: 100, commitCode: 99}
	o := newErrataObserver(c, bridge, "")
	c.Assert(o.storage.AddErrataBlock(errataBlockFor(common.BTCChain)), IsNil)
	o.retryPendingErrata() // first send, fails in its block
	bridge.set(func(b *errataBridge) { b.broadcastErr = errors.New("mayanode unreachable") })
	for i := 0; i < 2*errataMaxResends; i++ {
		o.retryPendingErrata()
	}
	c.Check(pendingErrataTxIDs(c, o), DeepEquals, []common.TxID{errataTxID})
	pending, err := o.storage.GetPendingErrata()
	c.Assert(err, IsNil)
	c.Check(pending[0].Resends, Equals, 0)

	// once broadcasts go through again, all errataMaxResends resends remain
	bridge.set(func(b *errataBridge) { b.broadcastErr = nil })
	for i := 0; i < 2*errataMaxResends; i++ {
		o.retryPendingErrata()
	}
	_, sent := bridge.calls()
	accepted := 1 + errataMaxResends
	failed := 2 * errataMaxResends
	c.Check(sent, HasLen, accepted+failed)
	c.Check(pendingErrataTxIDs(c, o), HasLen, 0)
	c.Assert(o.storage.Close(), IsNil)
}
