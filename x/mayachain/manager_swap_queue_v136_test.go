package mayachain

import (
	"fmt"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	keeperv1 "gitlab.com/mayachain/mayanode/x/mayachain/keeper/v1"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type SwapQueueV136Suite struct{}

var _ = Suite(&SwapQueueV136Suite{})

// setupStreamingPayout prepares a named collector whose preferred asset pool
// has the given CACAO depth, with the mainnet streaming mimirs.
func setupStreamingPayout(c *C, version string, poolCacao uint64) (cosmos.Context, *Mgrs, MAYAName) {
	ctx, mgr, name := setupCollectorSwapExecutionVersion(c, semver.MustParse(version))
	k := mgr.Keeper()
	pool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	pool.BalanceCacao = cosmos.NewUint(poolCacao)
	c.Assert(k.SetPool(ctx, pool), IsNil)
	k.SetMimir(ctx, constants.StreamingSwapMinBPFee.String(), 5)
	k.SetMimir(ctx, constants.L1SlipMinBps.String(), 0)
	return ctx, mgr, name
}

func queuedPayout(c *C, ctx cosmos.Context, k keeper.Keeper) MsgSwap {
	queued := affiliateIntegrationQueuedSwaps(c, ctx, k)
	c.Assert(queued, HasLen, 1)
	return queued[0]
}

func runSwapQueue(c *C, ctx cosmos.Context, mgr *Mgrs) {
	queue, err := GetSwapQueue(mgr.GetVersion(), mgr.Keeper())
	c.Assert(err, IsNil)
	c.Assert(queue.EndBlock(ctx, mgr), IsNil)
}

// runStreamToCompletion runs one queue end block per height until the queue is
// empty, calling between(i) before each sub-swap i (0-based).
func runStreamToCompletion(c *C, ctx cosmos.Context, mgr *Mgrs, between func(cosmos.Context, int)) cosmos.Context {
	k := mgr.Keeper()
	for i := 0; i < 50; i++ {
		if len(affiliateIntegrationQueuedSwaps(c, ctx, k)) == 0 {
			return ctx
		}
		ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1)
		if between != nil {
			between(ctx, i)
		}
		runSwapQueue(c, ctx, mgr)
	}
	c.Fatal("stream did not complete")
	return ctx
}

func assertQueueInvariants(c *C, ctx cosmos.Context, k keeper.Keeper) {
	for _, route := range k.InvariantRoutes() {
		if route.Route == "affiliate_collector" || route.Route == "streaming_swaps" {
			messages, broken := route.Invariant(ctx)
			c.Assert(broken, Equals, false, Commentf("%s invariant: %v", route.Route, messages))
		}
	}
}

func (s SwapQueueV136Suite) TestVersionRouting(c *C) {
	queue, err := GetSwapQueue(semver.MustParse("1.136.0"), keeper.KVStoreDummy{})
	c.Assert(err, IsNil)
	c.Assert(queue, FitsTypeOf, &SwapQueueV136{})
	queue, err = GetSwapQueue(semver.MustParse("1.135.0"), keeper.KVStoreDummy{})
	c.Assert(err, IsNil)
	c.Assert(queue, FitsTypeOf, &SwapQueueVCUR{})
}

// Mainnet E0370BD1...: 112,788 CACAO into a pool with ~187k CACAO depth was
// swapped in one go at 1.135. From 1.136 it streams in ~5 bps sub-swaps.
func (s SwapQueueV136Suite) TestLargePayoutStreams(c *C) {
	depth := uint64(187_000 * common.One)
	amount := uint64(112_788 * common.One)

	// 1.135: one market swap
	ctx, mgr, name := setupStreamingPayout(c, "1.135.0", depth)
	collector := fundNamedCollector(c, ctx, mgr.Keeper(), name.Name, amount)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	msg := queuedPayout(c, ctx, mgr.Keeper())
	c.Check(msg.IsStreaming(), Equals, false)
	c.Check(msg.StreamQuantity, Equals, uint64(0))

	// 1.136: streaming, auto quantity
	ctx, mgr, name = setupStreamingPayout(c, "1.136.0", depth)
	k := mgr.Keeper()
	collector = fundNamedCollector(c, ctx, k, name.Name, amount)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	msg = queuedPayout(c, ctx, k)
	c.Assert(msg.IsStreaming(), Equals, true)
	c.Check(msg.StreamInterval, Equals, uint64(1))
	c.Check(msg.StreamQuantity, Equals, uint64(0))
	c.Check(msg.Tx.Coins[0].Amount.Uint64(), Equals, amount)
	c.Check(msg.Destination.Equals(name.GetAlias(common.BTCChain)), Equals, true)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, 0)

	runSwapQueue(c, ctx, mgr)
	swp, err := k.GetStreamingSwap(ctx, msg.Tx.ID)
	c.Assert(err, IsNil)
	// min sub-swap = 5 bps of 187,000 = 93.5 CACAO; 112,788 / 93.5 = 1206
	c.Check(swp.Quantity, Equals, uint64(1206))
	c.Check(swp.Count, Equals, uint64(1))
	c.Check(swp.In.Uint64(), Equals, amount/1206)
	c.Check(swp.Out.IsZero(), Equals, false)
	c.Check(k.HasSwapQueueItem(ctx, msg.Tx.ID, 1), Equals, true)
	voter, err := k.GetObservedTxInVoter(ctx, msg.Tx.ID)
	c.Assert(err, IsNil)
	c.Check(voter.Actions, HasLen, 0)
	assertQueueInvariants(c, ctx, k)
}

func (s SwapQueueV136Suite) TestSmallPayoutStaysSingleSwap(c *C) {
	ctx, mgr, name := setupStreamingPayout(c, "1.136.0", 1_000_000*common.One)
	k := mgr.Keeper()
	collector := fundNamedCollector(c, ctx, k, name.Name, 100*common.One)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	msg := queuedPayout(c, ctx, k)
	c.Check(msg.IsStreaming(), Equals, false)
	runSwapQueue(c, ctx, mgr)
	c.Check(k.HasSwapQueueItem(ctx, msg.Tx.ID, 1), Equals, false)
	voter, err := k.GetObservedTxInVoter(ctx, msg.Tx.ID)
	c.Assert(err, IsNil)
	c.Assert(voter.Actions, HasLen, 1)
	c.Check(voter.Actions[0].ToAddress.Equals(name.GetAlias(common.BTCChain)), Equals, true)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, 0)
	c.Check(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).IsZero(), Equals, true)

	// a small payout that fails still restores the whole input
	ctx, mgr, name = setupStreamingPayout(c, "1.136.0", 1_000_000*common.One)
	k = mgr.Keeper()
	collector = fundNamedCollector(c, ctx, k, name.Name, 1000)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	payout := queuedPayout(c, ctx, k)
	c.Check(payout.IsStreaming(), Equals, false)
	runSwapQueue(c, ctx, mgr)
	c.Check(affiliateIntegrationQueuedSwaps(c, ctx, k), HasLen, 0)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, 1000)
	c.Check(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Uint64(), Equals, uint64(1000))
}

// 2,500 CACAO into 1M CACAO depth: 5 sub-swaps of 500 CACAO.
func (s SwapQueueV136Suite) TestStreamingPayoutCompletesOnce(c *C) {
	ctx, mgr, name := setupStreamingPayout(c, "1.136.0", 1_000_000*common.One)
	k := mgr.Keeper()
	amount := uint64(2500 * common.One)
	collector := fundNamedCollector(c, ctx, k, name.Name, amount)
	beforeAsgard := k.GetRuneBalanceOfModule(ctx, AsgardName)
	beforePool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	msg := queuedPayout(c, ctx, k)
	c.Assert(msg.IsStreaming(), Equals, true)

	var last StreamingSwap
	ctx = runStreamToCompletion(c, ctx, mgr, func(ctx cosmos.Context, i int) {
		if i > 0 {
			last, err = k.GetStreamingSwap(ctx, msg.Tx.ID)
			c.Assert(err, IsNil)
			c.Check(last.Quantity, Equals, uint64(5))
			c.Check(last.Count, Equals, uint64(i))
			// no payout until the stream completes
			voter, voterErr := k.GetObservedTxInVoter(ctx, msg.Tx.ID)
			c.Assert(voterErr, IsNil)
			c.Check(voter.Actions, HasLen, 0)
		}
		assertQueueInvariants(c, ctx, k)
	})
	c.Check(last.Count, Equals, uint64(4))
	c.Check(k.StreamingSwapExists(ctx, msg.Tx.ID), Equals, false)

	voter, err := k.GetObservedTxInVoter(ctx, msg.Tx.ID)
	c.Assert(err, IsNil)
	c.Assert(voter.Actions, HasLen, 1)
	c.Check(voter.Actions[0].ToAddress.Equals(name.GetAlias(common.BTCChain)), Equals, true)
	c.Check(voter.Actions[0].Coin.Asset.Equals(common.BTCAsset), Equals, true)
	c.Check(voter.Actions[0].Coin.Amount.IsZero(), Equals, false)
	c.Check(voter.StreamingRefund, IsNil)
	c.Check(countEvents(ctx, types.StreamingSwapEventType), Equals, 1)

	assertNamedAffiliateBalance(c, ctx, k, name.Name, 0)
	c.Check(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).IsZero(), Equals, true)
	// all CACAO went into the pool; asgard only moved what the pool shows
	afterPool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	asgardDelta := k.GetRuneBalanceOfModule(ctx, AsgardName).Sub(beforeAsgard)
	c.Check(afterPool.BalanceCacao.Sub(beforePool.BalanceCacao).String(), Equals, asgardDelta.String())
	assertQueueInvariants(c, ctx, k)

	// nothing left to pay on later blocks
	ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1)
	runSwapQueue(c, ctx, mgr)
	after, err := k.GetObservedTxInVoter(ctx, msg.Tx.ID)
	c.Assert(err, IsNil)
	c.Check(after.Actions, DeepEquals, voter.Actions)
}

// Sub-swaps 2 and 5 fail. The last sub-swap would also swap what earlier
// failures left, so its failure leaves a remainder: the stream pays what it
// swapped and returns the rest to the collector of the MAYAName that earned it.
func (s SwapQueueV136Suite) TestStreamingPayoutRemainderReturnsToCollector(c *C) {
	ctx, mgr, name := setupStreamingPayout(c, "1.136.0", 1_000_000*common.One)
	k := mgr.Keeper()
	other := name
	other.Name = "other"
	k.SetMAYAName(ctx, other)
	fundNamedCollector(c, ctx, k, other.Name, 123)
	amount := uint64(2500 * common.One)
	collector := fundNamedCollector(c, ctx, k, name.Name, amount)
	beforeAsgard := k.GetRuneBalanceOfModule(ctx, AsgardName)
	beforePool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	msg := queuedPayout(c, ctx, k)
	c.Assert(msg.IsStreaming(), Equals, true)

	setStatus := func(ctx cosmos.Context, status PoolStatus) {
		pool, poolErr := k.GetPool(ctx, common.BTCAsset)
		c.Assert(poolErr, IsNil)
		pool.Status = status
		c.Assert(k.SetPool(ctx, pool), IsNil)
	}
	ctx = runStreamToCompletion(c, ctx, mgr, func(ctx cosmos.Context, i int) {
		switch i {
		case 1, 4:
			setStatus(ctx, PoolStaged)
		case 2:
			setStatus(ctx, PoolAvailable)
		}
	})

	sub := amount / 5
	remainder := 2 * sub
	assertNamedAffiliateBalance(c, ctx, k, name.Name, remainder)
	assertNamedAffiliateBalance(c, ctx, k, other.Name, 123)
	c.Check(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Uint64(), Equals, remainder+123)

	voter, err := k.GetObservedTxInVoter(ctx, msg.Tx.ID)
	c.Assert(err, IsNil)
	c.Assert(voter.Actions, HasLen, 1)
	c.Check(voter.Actions[0].ToAddress.Equals(name.GetAlias(common.BTCChain)), Equals, true)
	c.Assert(voter.StreamingRefund, NotNil)
	c.Check(voter.StreamingRefund.Amount.Uint64(), Equals, remainder)
	c.Check(voter.StreamingRefund.Partial, Equals, true)
	c.Check(voter.OutTxs, HasLen, 0)
	c.Check(countEvents(ctx, types.StreamingSwapEventType), Equals, 1)

	// the swapped part entered the pool, the remainder left asgard again
	afterPool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	poolDelta := afterPool.BalanceCacao.Sub(beforePool.BalanceCacao)
	c.Check(k.GetRuneBalanceOfModule(ctx, AsgardName).Sub(beforeAsgard).String(), Equals, poolDelta.String())
	c.Check(k.StreamingSwapExists(ctx, msg.Tx.ID), Equals, false)
	assertQueueInvariants(c, ctx, k)
}

// The first sub-swap fails after the handler resized the inbound: the whole
// deposit, not the sub-swap size, returns to the collector.
func (s SwapQueueV136Suite) TestStreamingPayoutFirstFailureRestoresDeposit(c *C) {
	ctx, mgr, name := setupStreamingPayout(c, "1.136.0", 1_000_000*common.One)
	k := mgr.Keeper()
	amount := uint64(2500 * common.One)
	collector := fundNamedCollector(c, ctx, k, name.Name, amount)
	beforeAsgard := k.GetRuneBalanceOfModule(ctx, AsgardName)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	msg := queuedPayout(c, ctx, k)
	c.Assert(msg.IsStreaming(), Equals, true)
	pool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	pool.Status = PoolStaged
	c.Assert(k.SetPool(ctx, pool), IsNil)

	runSwapQueue(c, ctx, mgr)
	c.Check(affiliateIntegrationQueuedSwaps(c, ctx, k), HasLen, 0)
	c.Check(k.StreamingSwapExists(ctx, msg.Tx.ID), Equals, false)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, amount)
	c.Check(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Uint64(), Equals, amount)
	c.Check(k.GetRuneBalanceOfModule(ctx, AsgardName).String(), Equals, beforeAsgard.String())
	after, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(after, DeepEquals, pool)
	assertQueueInvariants(c, ctx, k)
}

// A failed cleanup keeps the stream queued and commits nothing.
func (s SwapQueueV136Suite) TestStreamingPayoutFailedCleanupRetries(c *C) {
	ctx, mgr, name := setupStreamingPayout(c, "1.136.0", 1_000_000*common.One)
	k := mgr.Keeper()
	amount := uint64(2500 * common.One)
	collector := fundNamedCollector(c, ctx, k, name.Name, amount)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	msg := queuedPayout(c, ctx, k)
	pool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	pool.Status = PoolStaged
	c.Assert(k.SetPool(ctx, pool), IsNil)
	fault := &collectorSwapFailKeeper{Keeper: k, failTransfer: true}
	mgr.K = fault
	c.Assert(newSwapQueueV136(fault).EndBlock(ctx, mgr), IsNil)
	c.Check(k.HasSwapQueueItem(ctx, msg.Tx.ID, 1), Equals, true)
	c.Check(k.StreamingSwapExists(ctx, msg.Tx.ID), Equals, false)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, 0)
	fault.failTransfer = false
	ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1)
	c.Assert(newSwapQueueV136(fault).EndBlock(ctx, mgr), IsNil)
	c.Check(k.HasSwapQueueItem(ctx, msg.Tx.ID, 1), Equals, false)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, amount)
}

// Fees keep accruing while a payout streams. A second payout for the same
// MAYAName is an independent stream with its own deposit and output, and
// neither touches what the collector accrues meanwhile.
func (s SwapQueueV136Suite) TestConcurrentStreamsForOneName(c *C) {
	ctx, mgr, name := setupStreamingPayout(c, "1.136.0", 1_000_000*common.One)
	k := mgr.Keeper()
	collector := fundNamedCollector(c, ctx, k, name.Name, 2500*common.One)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1)
	runSwapQueue(c, ctx, mgr)

	collector = fundNamedCollector(c, ctx, k, name.Name, 1600*common.One)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 2), IsNil)
	queued := affiliateIntegrationQueuedSwaps(c, ctx, k)
	c.Assert(queued, HasLen, 2)
	c.Check(queued[0].Tx.ID.Equals(queued[1].Tx.ID), Equals, false)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, 0)
	fundNamedCollector(c, ctx, k, name.Name, 77)

	ctx = runStreamToCompletion(c, ctx, mgr, func(ctx cosmos.Context, _ int) {
		assertQueueInvariants(c, ctx, k)
	})
	for _, msg := range queued {
		voter, err := k.GetObservedTxInVoter(ctx, msg.Tx.ID)
		c.Assert(err, IsNil)
		c.Assert(voter.Actions, HasLen, 1)
		c.Check(voter.Actions[0].ToAddress.Equals(name.GetAlias(common.BTCChain)), Equals, true)
		c.Check(voter.StreamingRefund, IsNil)
	}
	c.Check(countEvents(ctx, types.StreamingSwapEventType), Equals, 2)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, 77)
	c.Check(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Uint64(), Equals, uint64(77))
	assertQueueInvariants(c, ctx, k)
}

func (s SwapQueueV136Suite) TestPausedStreamingDefersPayout(c *C) {
	ctx, mgr, name := setupStreamingPayout(c, "1.136.0", 1_000_000*common.One)
	k := mgr.Keeper()
	amount := uint64(2500 * common.One)
	collector := fundNamedCollector(c, ctx, k, name.Name, amount)
	k.SetMimir(ctx, constants.StreamingSwapPause.String(), 1)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), NotNil)
	c.Check(affiliateIntegrationQueuedSwaps(c, ctx, k), HasLen, 0)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, amount)
	c.Check(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Uint64(), Equals, amount)

	// small payouts do not need streaming and still go out
	ctx, mgr, name = setupStreamingPayout(c, "1.136.0", 1_000_000*common.One)
	k = mgr.Keeper()
	collector = fundNamedCollector(c, ctx, k, name.Name, 100*common.One)
	k.SetMimir(ctx, constants.StreamingSwapPause.String(), 1)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	payout := queuedPayout(c, ctx, k)
	c.Check(payout.IsStreaming(), Equals, false)
}

func (s SwapQueueV136Suite) TestRagnarokPayoutStaysSingleSwap(c *C) {
	ctx, mgr, name := setupStreamingPayout(c, "1.136.0", 1_000_000*common.One)
	k := mgr.Keeper()
	collector := fundNamedCollector(c, ctx, k, name.Name, 2500*common.One)
	k.SetMimir(ctx, "RAGNAROK-"+common.BTCAsset.MimirString(), 1)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	payout := queuedPayout(c, ctx, k)
	c.Check(payout.IsStreaming(), Equals, false)
}

// The streaming payout keeps the asgard module solvent for its in-flight CACAO.
func (s SwapQueueV136Suite) TestStreamingPayoutAsgardInvariant(c *C) {
	ctx, mgr, name := setupStreamingPayout(c, "1.136.0", 1_000_000*common.One)
	k := mgr.Keeper()
	kv, ok := k.(keeperv1.KVStore)
	c.Assert(ok, Equals, true)
	// the test setup does not back every pool; the gap must not move
	initial, _ := keeperv1.AsgardInvariant(kv)(ctx)

	collector := fundNamedCollector(c, ctx, k, name.Name, 2500*common.One)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	ctx = runStreamToCompletion(c, ctx, mgr, func(ctx cosmos.Context, i int) {
		p, poolErr := k.GetPool(ctx, common.BTCAsset)
		c.Assert(poolErr, IsNil)
		// sub-swaps 3 and 5 (the last) fail
		if i == 2 || i == 4 {
			p.Status = PoolStaged
		} else {
			p.Status = PoolAvailable
		}
		c.Assert(k.SetPool(ctx, p), IsNil)
		msgs, _ := keeperv1.AsgardInvariant(kv)(ctx)
		c.Assert(msgs, DeepEquals, initial)
	})
	msgs, _ := keeperv1.AsgardInvariant(kv)(ctx)
	c.Assert(msgs, DeepEquals, initial)
	c.Check(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).IsZero(), Equals, false)
	assertQueueInvariants(c, ctx, k)
}

// ---------------------------------------------------------------------------
// State changes while a payout streams
// ---------------------------------------------------------------------------

// midStream holds a 5 sub-swap payout of 2,500 CACAO into 1M CACAO depth.
type midStream struct {
	ctx     cosmos.Context
	mgr     *Mgrs
	k       keeper.Keeper
	name    MAYAName
	msg     MsgSwap
	amount  uint64
	asgard0 []string
}

func startMidStream(c *C) *midStream {
	ctx, mgr, name := setupStreamingPayout(c, "1.136.0", 1_000_000*common.One)
	k := mgr.Keeper()
	kv, ok := k.(keeperv1.KVStore)
	c.Assert(ok, Equals, true)
	initial, _ := keeperv1.AsgardInvariant(kv)(ctx)
	amount := uint64(2500 * common.One)
	collector := fundNamedCollector(c, ctx, k, name.Name, amount)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	msg := queuedPayout(c, ctx, k)
	c.Assert(msg.IsStreaming(), Equals, true)
	c.Assert(msg.Signer.Equals(name.Owner), Equals, true)
	return &midStream{ctx: ctx, mgr: mgr, k: k, name: name, msg: msg, amount: amount, asgard0: initial}
}

// check asserts the asgard, streaming swap and affiliate collector invariants.
func (s *midStream) check(c *C, ctx cosmos.Context) {
	kv, ok := s.k.(keeperv1.KVStore)
	c.Assert(ok, Equals, true)
	msgs, _ := keeperv1.AsgardInvariant(kv)(ctx)
	c.Assert(msgs, DeepEquals, s.asgard0)
	assertQueueInvariants(c, ctx, s.k)
}

// run executes one queue end block per height with hook(i) before sub-swap
// attempt i, checking the invariants before and after every block.
func (s *midStream) run(c *C, hook func(cosmos.Context, int)) {
	for i := 0; i < 60; i++ {
		if len(affiliateIntegrationQueuedSwaps(c, s.ctx, s.k)) == 0 {
			return
		}
		s.ctx = s.ctx.WithBlockHeight(s.ctx.BlockHeight() + 1)
		if hook != nil {
			hook(s.ctx, i)
		}
		s.check(c, s.ctx)
		runSwapQueue(c, s.ctx, s.mgr)
		s.check(c, s.ctx)
	}
	c.Fatal("stream did not complete")
}

func (s *midStream) stream(c *C) StreamingSwap {
	swp, err := s.k.GetStreamingSwap(s.ctx, s.msg.Tx.ID)
	c.Assert(err, IsNil)
	return swp
}

func (s *midStream) setPoolStatus(c *C, ctx cosmos.Context, status PoolStatus) {
	pool, err := s.k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	pool.Status = status
	c.Assert(s.k.SetPool(ctx, pool), IsNil)
}

// assertPaidOnce checks the single outbound of the stream.
func (s *midStream) assertPaidOnce(c *C, to common.Address) {
	voter, err := s.k.GetObservedTxInVoter(s.ctx, s.msg.Tx.ID)
	c.Assert(err, IsNil)
	c.Assert(voter.Actions, HasLen, 1)
	c.Check(voter.Actions[0].ToAddress.Equals(to), Equals, true)
	c.Check(voter.Actions[0].Coin.Asset.Equals(common.BTCAsset), Equals, true)
	c.Check(s.k.StreamingSwapExists(s.ctx, s.msg.Tx.ID), Equals, false)
	c.Check(affiliateIntegrationQueuedSwaps(c, s.ctx, s.k), HasLen, 0)
}

func (s *midStream) assertCollector(c *C, amount uint64) {
	assertNamedAffiliateBalance(c, s.ctx, s.k, s.name.Name, amount)
	c.Check(s.k.GetRuneBalanceOfModule(s.ctx, AffiliateCollectorName).Uint64(), Equals, amount)
}

func cacaoBalance(ctx cosmos.Context, k keeper.Keeper, addr cosmos.AccAddress) uint64 {
	return k.GetBalance(ctx, addr).AmountOf(common.BaseNative.Native()).Uint64()
}

// StreamingSwapPause after the first sub-swap holds the stream; it resumes
// unchanged once unpaused.
func (s SwapQueueV136Suite) TestPauseMidStream(c *C) {
	m := startMidStream(c)
	paused := 0
	m.run(c, func(ctx cosmos.Context, i int) {
		switch {
		case i == 1:
			m.k.SetMimir(ctx, constants.StreamingSwapPause.String(), 1)
		case i >= 2 && i <= 4:
			c.Check(m.stream(c).Count, Equals, uint64(1))
			paused++
		case i == 5:
			m.k.SetMimir(ctx, constants.StreamingSwapPause.String(), 0)
		}
	})
	c.Check(paused, Equals, 3)
	m.assertPaidOnce(c, m.name.GetAlias(common.BTCChain))
	m.assertCollector(c, 0)
}

// A trading halt after the first sub-swap holds the stream without failing it.
func (s SwapQueueV136Suite) TestTradingHaltMidStream(c *C) {
	m := startMidStream(c)
	m.run(c, func(ctx cosmos.Context, i int) {
		switch {
		case i == 1:
			m.k.SetMimir(ctx, "HaltTrading", 1)
		case i >= 2 && i <= 4:
			swp := m.stream(c)
			c.Check(swp.Count, Equals, uint64(1))
			c.Check(swp.FailedSwaps, HasLen, 0)
		case i == 5:
			c.Assert(m.k.DeleteMimir(ctx, "HaltTrading"), IsNil)
		}
	})
	m.assertPaidOnce(c, m.name.GetAlias(common.BTCChain))
	m.assertCollector(c, 0)
}

// Ragnarok of the target pool or of CACAO after two sub-swaps fails the rest;
// the remainder returns to the unchanged owner's collector.
func (s SwapQueueV136Suite) TestRagnarokMidStream(c *C) {
	for _, asset := range []common.Asset{common.BTCAsset, common.BaseAsset()} {
		m := startMidStream(c)
		m.run(c, func(ctx cosmos.Context, i int) {
			if i == 2 {
				m.k.SetMimir(ctx, "RAGNAROK-"+asset.MimirString(), 1)
			}
		})
		m.assertPaidOnce(c, m.name.GetAlias(common.BTCChain))
		voter, err := m.k.GetObservedTxInVoter(m.ctx, m.msg.Tx.ID)
		c.Assert(err, IsNil)
		c.Assert(voter.StreamingRefund, NotNil)
		remainder := m.amount - 2*(m.amount/5)
		c.Check(voter.StreamingRefund.Amount.Uint64(), Equals, remainder)
		m.assertCollector(c, remainder)
	}
}

// An owner transfer during the stream: the output goes to the alias fixed at
// admission, so the unswapped remainder goes to the owner that queued the
// payout, not to the name's new owner. Without a transfer it returns to the
// collector.
func (s SwapQueueV136Suite) TestOwnerTransferMidStream(c *C) {
	for _, transfer := range []bool{true, false} {
		m := startMidStream(c)
		oldOwner := m.name.Owner
		newOwner := GetRandomBech32Addr()
		before := cacaoBalance(m.ctx, m.k, oldOwner)
		m.run(c, func(ctx cosmos.Context, i int) {
			switch i {
			case 1:
				name, err := m.k.GetMAYAName(ctx, m.name.Name)
				c.Assert(err, IsNil)
				if transfer {
					name.Owner = newOwner
				} else {
					// alias update only
					name.SetAlias(common.BASEChain, GetRandomBaseAddress())
				}
				m.k.SetMAYAName(ctx, name)
			case 4:
				// fail the last sub-swap to leave a remainder
				m.setPoolStatus(c, ctx, PoolStaged)
			}
		})
		m.assertPaidOnce(c, m.name.GetAlias(common.BTCChain))
		remainder := m.amount - 4*(m.amount/5)
		if transfer {
			c.Check(cacaoBalance(m.ctx, m.k, oldOwner)-before, Equals, remainder)
			c.Check(cacaoBalance(m.ctx, m.k, newOwner), Equals, uint64(0))
			m.assertCollector(c, 0)
		} else {
			c.Check(cacaoBalance(m.ctx, m.k, oldOwner), Equals, before)
			m.assertCollector(c, remainder)
		}
		voter, err := m.k.GetObservedTxInVoter(m.ctx, m.msg.Tx.ID)
		c.Assert(err, IsNil)
		c.Assert(voter.StreamingRefund, NotNil)
		c.Check(voter.StreamingRefund.Amount.Uint64(), Equals, remainder)
		m.check(c, m.ctx)
	}
}

// A transfer before the first sub-swap, which then fails: the whole deposit
// goes to the owner that queued the payout.
func (s SwapQueueV136Suite) TestOwnerTransferBeforeFirstSubSwap(c *C) {
	m := startMidStream(c)
	oldOwner := m.name.Owner
	before := cacaoBalance(m.ctx, m.k, oldOwner)
	name, err := m.k.GetMAYAName(m.ctx, m.name.Name)
	c.Assert(err, IsNil)
	name.Owner = GetRandomBech32Addr()
	m.k.SetMAYAName(m.ctx, name)
	m.setPoolStatus(c, m.ctx, PoolStaged)
	m.run(c, nil)
	c.Check(cacaoBalance(m.ctx, m.k, oldOwner)-before, Equals, m.amount)
	m.assertCollector(c, 0)
	voter, err := m.k.GetObservedTxInVoter(m.ctx, m.msg.Tx.ID)
	c.Assert(err, IsNil)
	c.Check(voter.Actions, HasLen, 0)
}

// Expiry past the grace period (0 in this setup) during the stream: the
// remainder goes to the owner that queued the payout.
func (s SwapQueueV136Suite) TestExpiryMidStream(c *C) {
	m := startMidStream(c)
	owner := m.name.Owner
	before := cacaoBalance(m.ctx, m.k, owner)
	m.run(c, func(ctx cosmos.Context, i int) {
		switch i {
		case 1:
			name, err := m.k.GetMAYAName(ctx, m.name.Name)
			c.Assert(err, IsNil)
			name.ExpireBlockHeight = ctx.BlockHeight() - 1
			m.k.SetMAYAName(ctx, name)
		case 4:
			m.setPoolStatus(c, ctx, PoolStaged)
		}
	})
	m.assertPaidOnce(c, m.name.GetAlias(common.BTCChain))
	remainder := m.amount - 4*(m.amount/5)
	c.Check(cacaoBalance(m.ctx, m.k, owner)-before, Equals, remainder)
	m.assertCollector(c, 0)
}

// A preferred asset change during the stream does not redirect it: the output
// goes to the alias fixed at admission and the remainder to the collector.
func (s SwapQueueV136Suite) TestPreferredAssetChangeMidStream(c *C) {
	m := startMidStream(c)
	btcAlias := m.name.GetAlias(common.BTCChain)
	m.run(c, func(ctx cosmos.Context, i int) {
		switch i {
		case 1:
			name, err := m.k.GetMAYAName(ctx, m.name.Name)
			c.Assert(err, IsNil)
			name.PreferredAsset = common.ETHAsset
			name.SetAlias(common.ETHChain, GetRandomETHAddress())
			name.SetAlias(common.BTCChain, GetRandomBTCAddress())
			m.k.SetMAYAName(ctx, name)
		case 4:
			m.setPoolStatus(c, ctx, PoolStaged)
		}
	})
	m.assertPaidOnce(c, btcAlias)
	m.assertCollector(c, m.amount-4*(m.amount/5))
}

// A failed settlement keeps the completed stream queued: nothing is committed,
// the outbound is not scheduled twice, and the next block settles it.
func (s SwapQueueV136Suite) TestFailedSettlementRetries(c *C) {
	m := startMidStream(c)
	fault := &restoreFailKeeper{Keeper: m.k}
	m.mgr.K = fault
	m.run(c, func(ctx cosmos.Context, i int) {
		switch i {
		case 4:
			m.setPoolStatus(c, ctx, PoolStaged)
			fault.fail = true
		case 5:
			// the stream completed, but settling the remainder failed
			swp := m.stream(c)
			c.Check(swp.Count, Equals, swp.Quantity)
			voter, err := m.k.GetObservedTxInVoter(ctx, m.msg.Tx.ID)
			c.Assert(err, IsNil)
			c.Check(voter.Actions, HasLen, 1)
			c.Check(voter.StreamingRefund, IsNil)
			assertNamedAffiliateBalance(c, ctx, m.k, m.name.Name, 0)
			c.Check(countEvents(ctx, types.StreamingSwapEventType), Equals, 0)
			fault.fail = false
		}
	})
	m.assertPaidOnce(c, m.name.GetAlias(common.BTCChain))
	m.assertCollector(c, m.amount-4*(m.amount/5))
	c.Check(countEvents(m.ctx, types.StreamingSwapEventType), Equals, 1)
}

// restoreFailKeeper fails only the Asgard -> affiliate collector transfer of a
// preferred asset swap restore.
type restoreFailKeeper struct {
	keeper.Keeper
	fail bool
}

func (k *restoreFailKeeper) SendFromModuleToModule(ctx cosmos.Context, from, to string, coins common.Coins) error {
	if k.fail && from == AsgardName && to == AffiliateCollectorName {
		return fmt.Errorf("injected restore failure")
	}
	return k.Keeper.SendFromModuleToModule(ctx, from, to, coins)
}
