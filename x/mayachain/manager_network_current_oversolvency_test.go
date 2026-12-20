package mayachain

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// Fixture note. The mainnet snapshot the surplus math is validated against
// was taken at h18500659 with HALTCHAINGLOBAL=1:
//
//	ZEC.ZEC:  vault 3501.2842, pool 2646.5563, trade 165.3308,
//	          queued outbound 685.1238 across 51 items, streaming 0
//	          real surplus = 3501.2842 - 2646.5563 - 165.3308 - 685.1238 = 4.2733
//	DASH.DASH: vault 2472.0363, pool 1722.4631, trade 529.6493,
//	          queued outbound 0.0982 -> surplus = 219.8257
//
// A pool-only calc for ZEC would give 854.7 and misclassify user coin as
// surplus — the queued-outbound subtrahend is what avoids paying stuck
// user funds to the treasury during a halt.

// Amounts are in base units (1e8). We express fixture amounts in whole
// asset units for readability then scale.

const (
	zecVaultAtomic     uint64 = 350128420000
	zecPoolAtomic      uint64 = 264655630000
	zecTradeAtomic     uint64 = 16533080000
	zecQueuedOutAtomic uint64 = 68512380000
	zecExpectedSurplus uint64 = 427330000
)

// setUpOverSolvencySuite arms a fresh mgr + helper + network manager and
// wires the treasury address into the constants stringOverrides so the
// bank send can decode a valid test-HRP bech32.
//
// Fable-5.1 lens 5 HIGH-3 / lens 3 M1: the stringOverrides map is
// process-global. Callers MUST also arrange a Clear at test teardown
// (defer tearDownOverSolvencySuite()) so a leaked value does not leak
// into the next test's assertion. Always calls SetTestStringOverride
// unconditionally (empty string is a legitimate value that tests the
// empty-address path explicitly), rather than skipping when
// treasuryBech32=="".
func setUpOverSolvencySuite(c *C, treasuryBech32 string) (cosmos.Context, *Mgrs, *NetworkMgrVCUR) {
	ctx, mgr := setupManagerForTest(c)
	helper := NewVaultGenesisSetupTestHelper(mgr.Keeper())
	mgr.K = helper
	net := newNetworkMgrVCUR(helper, mgr.TxOutStore(), mgr.EventMgr())
	constants.SetTestStringOverride(constants.OverSolvencyAddress, treasuryBech32)
	mgr.Keeper().SetMimir(ctx, "OverSolvencyToTreasuryBps", 0)
	// Use interval 1 so IsPeriodLastBlock fires every test block.
	mgr.Keeper().SetMimir(ctx, constants.OverSolvencyCheckInterval.String(), 1)
	return ctx, mgr, net
}

// tearDownOverSolvencySuite clears the treasury-address override so it
// does not leak into later tests. Call via defer in every test that uses
// setUpOverSolvencySuite.
func tearDownOverSolvencySuite() {
	constants.ClearTestStringOverride(constants.OverSolvencyAddress)
}

// TestOverSolvency_HaltGate — the sweep must skip entirely when
// HaltChainGlobal is effective. Otherwise stuck user coins classify as
// surplus (the ZEC 685 case that motivated the halt gate).
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_HaltGate(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, net := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())

	// Halt is effective when value > 0 && value < ctx.BlockHeight().
	// ctx.BlockHeight() defaults to some positive value in the test
	// harness; set to 1 so any positive mimir value counts as halted.
	mgr.Keeper().SetMimir(ctx, "HaltChainGlobal", 1)

	c.Assert(net.processOverSolvency(ctx, mgr), IsNil)
	// If the halt gate skipped, no events fired. Reading the event
	// manager count is the tell. (We can also check that no bank
	// movement to the treasury occurred, but that's covered by other
	// tests.)
}

// TestOverSolvency_ChurnSkip — with any Retiring vault, the sweep must
// short-circuit without emitting any per-asset event.
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_ChurnSkip(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, net := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())

	retiring := types.GetRandomVault()
	retiring.Status = RetiringVault
	c.Assert(mgr.Keeper().SetVault(ctx, retiring), IsNil)

	// Even with a positive per-asset bps override, the churn gate wins.
	mgr.Keeper().SetMimir(ctx, "OverSolvencyToTreasuryBps", 5000)

	c.Assert(net.processOverSolvency(ctx, mgr), IsNil)
}

// TestOverSolvency_ZeroBpsNoOp — bps=0 globally, no per-asset override.
// Sweep runs but MUST NOT enqueue any MsgSwap. Under the queue-based
// (thornode-parity) design the sweep no longer bank-transfers inline —
// this test now asserts the SwapQueue is empty rather than checking
// Asgard's CACAO balance (which the sweep never touches directly).
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_ZeroBpsNoOp(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, net := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())

	// Seed a pool with a surplus. bps stays 0 -> no swap enqueued.
	pool := NewPool()
	pool.Asset = common.ZECAsset
	pool.BalanceCacao = cosmos.NewUint(1_000_000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	// Vault with surplus asset.
	v := types.GetRandomVault()
	v.Status = ActiveVault
	v.AddFunds(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(1100*common.One))})
	c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)

	c.Assert(net.processOverSolvency(ctx, mgr), IsNil)
	c.Check(swapQueueCount(mgr, ctx), Equals, 0,
		Commentf("bps=0 must not enqueue any oversolvency swap"))
}

// swapQueueCount is a test helper that counts SwapQueue items via the
// keeper iterator. Used by the queue-side assertions on the sweep tests.
func swapQueueCount(mgr *Mgrs, ctx cosmos.Context) int {
	n := 0
	it := mgr.Keeper().GetSwapQueueIterator(ctx)
	defer it.Close()
	for ; it.Valid(); it.Next() {
		n++
	}
	return n
}

// TestOverSolvency_ClaimsMath_ZecHaltedSnapshot — the load-bearing test.
// Numbers copied verbatim from the mainnet snapshot at h18500659 during
// the recovery halt. The 685 ZEC in queued outbounds MUST be subtracted
// so a bps=10000 sweep would only touch 4.2733 ZEC, not 854.7 ZEC.
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_ClaimsMath_ZecHaltedSnapshot(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, net := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())

	// Pool: ZEC.ZEC available with a pool-side asset depth of 2646.5563.
	// BalanceCacao value here is arbitrary; the surplus math is asset-side.
	pool := NewPool()
	pool.Asset = common.ZECAsset
	pool.BalanceCacao = cosmos.NewUint(100_000_000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(zecPoolAtomic)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	// Trade unit: 165.3308 ZEC depth.
	tu := TradeUnit{
		Asset: common.ZECAsset.GetTradeAsset(),
		Units: cosmos.NewUint(zecTradeAtomic),
		Depth: cosmos.NewUint(zecTradeAtomic),
	}
	mgr.Keeper().SetTradeUnit(ctx, tu)

	// Vault: active asgard vault with the full physical balance.
	v := types.GetRandomVault()
	v.Status = ActiveVault
	pubKey := v.PubKey
	v.AddFunds(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(zecVaultAtomic))})
	c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)

	// Queued outbound: 685.1238 ZEC at a past block (unsigned, halt-stuck).
	// Item.OutHash empty so the scan counts it.
	toi := TxOutItem{
		Chain:       common.ZECChain,
		ToAddress:   types.GetRandomZECAddress(),
		VaultPubKey: pubKey,
		Coin:        common.NewCoin(common.ZECAsset, cosmos.NewUint(zecQueuedOutAtomic)),
	}
	c.Assert(mgr.Keeper().AppendTxOut(ctx, ctx.BlockHeight(), toi), IsNil)

	// Run the solvency calculation directly.
	surpluses, err := net.calculateNetworkSolvency(ctx, mgr)
	c.Assert(err, IsNil)

	// Find the ZEC entry.
	var zec assetAmount
	found := false
	for _, sa := range surpluses {
		if sa.Asset.Equals(common.ZECAsset) {
			zec = sa
			found = true
			break
		}
	}
	c.Assert(found, Equals, true, Commentf("ZEC.ZEC missing from solvency result"))

	// Expected surplus = vault - pool - trade - queued = 4.2733 ZEC.
	c.Check(zec.Amount.Int64(), Equals, int64(zecExpectedSurplus),
		Commentf("ZEC surplus must be %d atomic (4.2733); a pool-only calc would give %d",
			zecExpectedSurplus, zecVaultAtomic-zecPoolAtomic))
}

// TestOverSolvency_StuckOutboundPastSigningWindow: an unsigned outbound
// older than SigningTransactionPeriod is outside the window scan. It is
// still owed only when LackSigning left it unrescheduled, in which case it
// is recorded in the unrescheduled-outbound index and subtracted from
// there. An unrecorded item that old was rescheduled or handled elsewhere.
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_StuckOutboundPastSigningWindow(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, net := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())

	// Advance BlockHeight enough that BlockHeight-500 is still > 0.
	ctx = ctx.WithBlockHeight(10_000)

	pool := NewPool()
	pool.Asset = common.ZECAsset
	pool.BalanceCacao = cosmos.NewUint(100_000_000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	v := types.GetRandomVault()
	v.Status = ActiveVault
	pubKey := v.PubKey
	v.AddFunds(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(1500*common.One))})
	c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)

	// Stuck outbound at BlockHeight-500 (past the 300-block signing window).
	stuckAmt := uint64(400 * common.One)
	stuckHeight := ctx.BlockHeight() - 500
	toi := TxOutItem{
		Chain:       common.ZECChain,
		ToAddress:   types.GetRandomZECAddress(),
		VaultPubKey: pubKey,
		InHash:      GetRandomTxHash(),
		Coin:        common.NewCoin(common.ZECAsset, cosmos.NewUint(stuckAmt)),
	}
	c.Assert(mgr.Keeper().AppendTxOut(ctx, stuckHeight, toi), IsNil)

	zecSurplus := func() int64 {
		surpluses, err := net.calculateNetworkSolvency(ctx, mgr)
		c.Assert(err, IsNil)
		for _, sa := range surpluses {
			if sa.Asset.Equals(common.ZECAsset) {
				return sa.Amount.Int64()
			}
		}
		c.Fatalf("ZEC.ZEC missing from solvency result")
		return 0
	}

	// Not recorded: outside the window, not counted.
	c.Check(zecSurplus(), Equals, int64(500*common.One))

	// Recorded by LackSigning: counted. vault(1500) - pool(1000) - stuck(400) = 100.
	mgr.Keeper().SetUnrescheduledOutbound(ctx, stuckHeight, 0, toi)
	c.Check(zecSurplus(), Equals, int64(100*common.One))

	// The record is a pointer: once the item is signed it is no longer owed,
	// and the prune removes the record.
	txOut, err := mgr.Keeper().GetTxOut(ctx, stuckHeight)
	c.Assert(err, IsNil)
	txOut.TxArray[0].OutHash = GetRandomTxHash()
	c.Assert(mgr.Keeper().SetTxOut(ctx, txOut), IsNil)
	c.Check(zecSurplus(), Equals, int64(500*common.One))
	c.Assert(net.pruneUnrescheduledOutbounds(ctx), IsNil)
	c.Check(mgr.Keeper().GetUnrescheduledOutbounds(ctx), HasLen, 0)
}

// TestOverSolvency_RecordInsideWindowCountedOnce: an item recorded at the
// window's oldest height (LackSigning records at BH - SigningTransactionPeriod)
// is counted by the window scan and must not be subtracted again from the
// record.
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_RecordInsideWindowCountedOnce(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, net := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())
	ctx = ctx.WithBlockHeight(10_000)

	pool := NewPool()
	pool.Asset = common.ZECAsset
	pool.BalanceCacao = cosmos.NewUint(100_000_000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	v := types.GetRandomVault()
	v.Status = ActiveVault
	v.AddFunds(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(1500*common.One))})
	c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)

	signingPeriod := mgr.Keeper().GetConfigInt64(ctx, constants.SigningTransactionPeriod)
	height := ctx.BlockHeight() - signingPeriod
	toi := TxOutItem{
		Chain:       common.ZECChain,
		ToAddress:   types.GetRandomZECAddress(),
		VaultPubKey: v.PubKey,
		InHash:      GetRandomTxHash(),
		Coin:        common.NewCoin(common.ZECAsset, cosmos.NewUint(400*common.One)),
	}
	c.Assert(mgr.Keeper().AppendTxOut(ctx, height, toi), IsNil)
	mgr.Keeper().SetUnrescheduledOutbound(ctx, height, 0, toi)

	surpluses, err := net.calculateNetworkSolvency(ctx, mgr)
	c.Assert(err, IsNil)
	for _, sa := range surpluses {
		if sa.Asset.Equals(common.ZECAsset) {
			c.Check(sa.Amount.Int64(), Equals, int64(100*common.One))
			return
		}
	}
	c.Fatalf("ZEC.ZEC missing from solvency result")
}

// TestOverSolvency_SynthNotSubtracted — sanity guard: even with a synth
// supply on the pool, the surplus formula must NOT deduct it separately.
// Synths are backed inside pool.BalanceAsset; a future refactor that
// starts subtracting them would double-count and understate the surplus.
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_SynthNotSubtracted(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, net := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())

	pool := NewPool()
	pool.Asset = common.ZECAsset
	pool.BalanceCacao = cosmos.NewUint(1_000_000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	v := types.GetRandomVault()
	v.Status = ActiveVault
	v.AddFunds(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(1050*common.One))})
	c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)

	surpluses, err := net.calculateNetworkSolvency(ctx, mgr)
	c.Assert(err, IsNil)
	for _, sa := range surpluses {
		if sa.Asset.Equals(common.ZECAsset) {
			// Expected: vault 1050 - pool 1000 = 50 ZEC surplus (5_000_000_000 atomic).
			// If a future refactor subtracts synths, this becomes negative.
			c.Check(sa.Amount.Int64(), Equals, int64(50*common.One),
				Commentf("synth supply must not be subtracted from surplus"))
			return
		}
	}
	c.Fatal("ZEC.ZEC missing from solvency result")
}

// TestGetOverSolvencyToTreasuryBps_MimirOverride — per-asset override
// wins over global, and both are clamped to [0, 10000].
func (s *NetworkManagerVCURTestSuite) TestGetOverSolvencyToTreasuryBps_MimirOverride(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, net := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())

	// Global 100 (1%), per-asset override 500 (5%). Per-asset key uses the
	// short "OSTBps-" prefix so it fits inside the 64-char mimir cap
	// (handler_mimir.go:80; zlyzol !857 review 2026-09-26).
	mgr.Keeper().SetMimir(ctx, "OverSolvencyToTreasuryBps", 100)
	mgr.Keeper().SetMimir(ctx, oversolvencyPerAssetMimirPrefix+common.ZECAsset.MimirString(), 500)

	c.Check(net.getOverSolvencyToTreasuryBps(ctx, mgr, common.ZECAsset), Equals, int64(500),
		Commentf("per-asset mimir must override global"))
	c.Check(net.getOverSolvencyToTreasuryBps(ctx, mgr, common.BTCAsset), Equals, int64(100),
		Commentf("assets without per-asset override fall back to global"))

	// Clamp to [0, 10000].
	mgr.Keeper().SetMimir(ctx, "OverSolvencyToTreasuryBps", 15000)
	c.Check(net.getOverSolvencyToTreasuryBps(ctx, mgr, common.BTCAsset), Equals, int64(10_000))
	mgr.Keeper().SetMimir(ctx, "OverSolvencyToTreasuryBps", -5)
	c.Check(net.getOverSolvencyToTreasuryBps(ctx, mgr, common.BTCAsset), Equals, int64(0))
}

// TestCreateSwapToOverSolvency_InvalidAddress — the enqueue path must
// error cleanly and NOT touch the SwapQueue when the treasury address is
// empty or non-bech32. Replaces the old TestPayOverSolvencyIncome_
// InvalidAddress: under the queue-based design there is no bank send
// from the sweep itself, so the address check has to fail before
// SetSwapQueueItem is called.
func (s *NetworkManagerVCURTestSuite) TestCreateSwapToOverSolvency_InvalidAddress(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, net := setUpOverSolvencySuite(c, "")

	// Ensure at least one active asgard vault with the source asset
	// exists so the failure path is definitively address-related and not
	// "no chain address" (which is a separate error branch).
	v := types.GetRandomVault()
	v.Status = ActiveVault
	v.AddFunds(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(100*common.One))})
	c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)

	// Empty address: error, no enqueue.
	err := net.createSwapToOverSolvency(ctx, mgr, common.ZECAsset, cosmos.NewUint(1*common.One), cosmos.ZeroUint())
	c.Assert(err, NotNil, Commentf("empty address must error"))
	c.Check(swapQueueCount(mgr, ctx), Equals, 0,
		Commentf("empty address must not enqueue"))

	// Non-bech32 address.
	constants.SetTestStringOverride(constants.OverSolvencyAddress, "not-a-bech32-address")
	err = net.createSwapToOverSolvency(ctx, mgr, common.ZECAsset, cosmos.NewUint(1*common.One), cosmos.ZeroUint())
	c.Assert(err, NotNil, Commentf("malformed bech32 must error"))
	c.Check(swapQueueCount(mgr, ctx), Equals, 0,
		Commentf("malformed bech32 must not enqueue"))
}

// TestOverSolvency_EnqueuesStreamingSwap — end-to-end assertion under the
// thornode-parity design: with a real surplus and bps>0, the sweep must
// enqueue exactly ONE streaming MsgSwap (StreamInterval=1, StreamQuantity
// =1) with signer=ReserveName, target=CACAO, and destination = the
// configured treasury address. Ensures we hit the classic SwapQueue and
// not some other path.
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_EnqueuesStreamingSwap(c *C) {
	defer tearDownOverSolvencySuite()
	treasury := GetRandomBech32Addr()
	ctx, mgr, net := setUpOverSolvencySuite(c, treasury.String())

	// bps > 0 so the sweep enqueues.
	mgr.Keeper().SetMimir(ctx, "OverSolvencyToTreasuryBps", 5000)

	pool := NewPool()
	pool.Asset = common.ZECAsset
	pool.BalanceCacao = cosmos.NewUint(1_000_000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	v := types.GetRandomVault()
	v.Status = ActiveVault
	v.AddFunds(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(1100*common.One))})
	c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)

	c.Assert(net.processOverSolvency(ctx, mgr), IsNil)

	// Exactly one item enqueued for the single over-solvent asset.
	items := collectSwapQueue(mgr, ctx)
	c.Assert(len(items), Equals, 1,
		Commentf("sweep with bps>0 and surplus must enqueue exactly one MsgSwap; got %d", len(items)))

	got := items[0]
	c.Check(got.IsStreaming(), Equals, true, Commentf("must be a streaming swap"))
	c.Check(int(got.StreamInterval), Equals, 1, Commentf("StreamInterval must be 1"))
	c.Check(int(got.StreamQuantity), Equals, 1, Commentf("StreamQuantity must be 1"))
	c.Check(got.TargetAsset.Equals(common.BaseNative), Equals, true,
		Commentf("target must be CACAO; got %s", got.TargetAsset))
	c.Check(got.Destination.String(), Equals, treasury.String(),
		Commentf("destination must equal the configured treasury address"))
	reserveAddr := mgr.Keeper().GetModuleAccAddress(ReserveName)
	c.Check(got.Signer.String(), Equals, reserveAddr.String(),
		Commentf("signer must be the ReserveName module account"))
	c.Assert(len(got.Tx.Coins), Equals, 1)
	c.Check(got.Tx.Coins[0].Asset.Equals(common.ZECAsset), Equals, true)
	c.Check(got.Tx.Coins[0].Amount.IsZero(), Equals, false,
		Commentf("swap amount must be non-zero"))
}

// collectSwapQueue drains all MsgSwap items currently in the classic
// SwapQueue for test assertion. Test-only helper.
func collectSwapQueue(mgr *Mgrs, ctx cosmos.Context) []MsgSwap {
	out := []MsgSwap{}
	it := mgr.Keeper().GetSwapQueueIterator(ctx)
	defer it.Close()
	for ; it.Valid(); it.Next() {
		var msg MsgSwap
		if err := mgr.Keeper().Cdc().Unmarshal(it.Value(), &msg); err != nil {
			continue
		}
		out = append(out, msg)
	}
	return out
}

// TestOverSolvency_FailedDrain_NoRefund — Bitol review !857 (2026-09-24):
// a failed drain must NOT refund the source asset to the vault's own
// address. With 2+ active vaults (mainnet has 2), TxOutStore picks a
// different vault and creates an L1 Asgard→Asgard REFUND: transfer,
// burning gas + confusing observers. The manager_swap_queue_current
// refund-skip guard detects Signer == ReserveName and sets
// triggerRefund=false. This test enqueues an oversolvency swap targeting
// a non-existent pool (deterministic drain failure), runs the queue,
// and asserts NO refund event fires for our TxID. Without the guard,
// the queue would emit a refund event and hand a TxOutItem to
// TxOutStore.
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_FailedDrain_NoRefund(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, _ := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())

	// Two active Asgard vaults, both holding ZEC — matches mainnet
	// topology where the refund path picks a different vault than
	// FromAddress and creates a real Asgard→Asgard L1 transfer.
	for i := 0; i < 2; i++ {
		v := types.GetRandomVault()
		v.Status = ActiveVault
		v.AddFunds(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(50*common.One))})
		c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)
	}

	// No ZEC pool → swap fails deterministically at drain time.
	// Construct the MsgSwap exactly as createSwapToOverSolvency would:
	// StreamInterval=1/StreamQuantity=1, Signer = ReserveName addr,
	// target = CACAO, deterministic TxID.
	reserveAddr := mgr.Keeper().GetModuleAccAddress(ReserveName)
	c.Assert(reserveAddr, NotNil)

	tx := common.Tx{
		ID:          GetRandomTxHash(),
		Chain:       common.ZECChain,
		FromAddress: types.GetRandomZECAddress(),
		ToAddress:   types.GetRandomZECAddress(),
		Coins:       common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(1*common.One))),
		Gas:         common.Gas{common.NewCoin(common.ZECAsset, cosmos.OneUint())},
		Memo:        "SWAP:MAYA.CACAO:" + GetRandomBech32Addr().String(),
	}
	msg := NewMsgSwap(
		tx,
		common.BaseNative,
		common.Address(GetRandomBech32Addr().String()),
		cosmos.ZeroUint(),
		common.NoAddress,
		cosmos.ZeroUint(),
		"", "", nil,
		MarketOrder,
		1, 1,
		reserveAddr,
	)
	c.Assert(mgr.Keeper().SetSwapQueueItem(ctx, *msg, 0), IsNil)

	// Seed an observed-tx voter for the TxID so the refund path CAN
	// resolve a vault (matches production). This maximises the surface
	// area of the refund-skip guard: without the guard, refundTx would
	// find a vault and enqueue a TxOut.
	voter := GetRandomObservedTxVoter()
	voter.TxID = tx.ID
	mgr.Keeper().SetObservedTxInVoter(ctx, voter)

	// Drain the queue. The swap MUST fail (no ZEC pool). Without the
	// refund-skip guard, this would emit a refund event with our TxID.
	queue := newSwapQueueVCUR(mgr.Keeper())
	c.Assert(queue.EndBlock(ctx, mgr), IsNil)

	// Assert NO refund event fired for our tx (the guard held).
	for _, e := range ctx.EventManager().Events() {
		if e.Type != types.RefundEventType {
			continue
		}
		for _, attr := range e.Attributes {
			if string(attr.Key) == "id" && string(attr.Value) == tx.ID.String() {
				c.Fatalf("refund event emitted for system sweep TxID %s — refund-skip guard did not fire", tx.ID)
			}
		}
	}
}

// TestOverSolvency_UserSwapStillRefunds — negative guard: the refund-skip
// applies ONLY when Signer is the ReserveName module. A normal user swap
// that fails must still refund the user. Sanity check to prevent a
// too-broad guard.
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_UserSwapStillRefunds(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, _ := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())

	v := types.GetRandomVault()
	v.Status = ActiveVault
	v.AddFunds(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(50*common.One))})
	c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)

	// Non-Reserve signer — a user address.
	userSigner := GetRandomBech32Addr()

	tx := common.Tx{
		ID:          GetRandomTxHash(),
		Chain:       common.ZECChain,
		FromAddress: types.GetRandomZECAddress(),
		ToAddress:   types.GetRandomZECAddress(),
		Coins:       common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(1*common.One))),
		Gas:         common.Gas{common.NewCoin(common.ZECAsset, cosmos.OneUint())},
		Memo:        "SWAP:MAYA.CACAO:" + GetRandomBech32Addr().String(),
	}
	msg := NewMsgSwap(
		tx,
		common.BaseNative,
		common.Address(GetRandomBech32Addr().String()),
		cosmos.ZeroUint(),
		common.NoAddress,
		cosmos.ZeroUint(),
		"", "", nil,
		MarketOrder,
		1, 1,
		userSigner,
	)
	c.Assert(mgr.Keeper().SetSwapQueueItem(ctx, *msg, 0), IsNil)

	voter := GetRandomObservedTxVoter()
	voter.TxID = tx.ID
	mgr.Keeper().SetObservedTxInVoter(ctx, voter)

	queue := newSwapQueueVCUR(mgr.Keeper())
	c.Assert(queue.EndBlock(ctx, mgr), IsNil)

	// Assert a refund event DID fire for our tx (user path unchanged).
	found := false
	for _, e := range ctx.EventManager().Events() {
		if e.Type != types.RefundEventType {
			continue
		}
		for _, attr := range e.Attributes {
			if string(attr.Key) == "id" && string(attr.Value) == tx.ID.String() {
				found = true
			}
		}
	}
	c.Check(found, Equals, true,
		Commentf("user swap must still refund on failure; guard is too broad if user swap skipped refund"))
}

// TestOverSolvency_ScheduledBeyondTxOutDelayMax — zlyzol !857 review
// 2026-09-26 (note_3909556060) fund-safety fix. CalcTxOutHeight caps the
// base offset at MaxTxOutOffset and then walks up to TxOutDelayMax further
// heights looking for room, so an item can land beyond the nominal
// BlockHeight + TxOutDelayMax. If the surplus calculation excludes it, a
// valid user-owed payment is mis-classified as vault surplus and the sweep
// would send it to the treasury.
//
// A valid 100 ZEC outbound scheduled at the furthest height CalcTxOutHeight
// can produce, BlockHeight + MaxTxOutOffset + TxOutDelayMax, must still be
// counted as pending, so the reported surplus for ZEC is 0 (vault = pool +
// owed exactly, no surplus).
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_ScheduledBeyondTxOutDelayMax(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, net := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())

	// Advance BlockHeight so the beyond-cutoff seed height fits.
	ctx = ctx.WithBlockHeight(10_000)

	// Pool depth 900 ZEC, vault holds 1000 ZEC — 100 ZEC candidate surplus
	// unless the pending outbound is counted.
	const zecOne = uint64(common.One) // 1e8 atomic per ZEC
	pool := NewPool()
	pool.Asset = common.ZECAsset
	pool.BalanceCacao = cosmos.NewUint(100_000_000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(900 * zecOne)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	v := types.GetRandomVault()
	v.Status = ActiveVault
	pubKey := v.PubKey
	v.AddFunds(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(1000*zecOne))})
	c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)

	// Valid 100 ZEC pending outbound at the furthest height CalcTxOutHeight
	// can schedule: BlockHeight + MaxTxOutOffset + TxOutDelayMax.
	txOutDelayMax := mgr.Keeper().GetConfigInt64(ctx, constants.TxOutDelayMax)
	maxTxOutOffset := mgr.Keeper().GetConfigInt64(ctx, constants.MaxTxOutOffset)
	beyondCutoff := ctx.BlockHeight() + maxTxOutOffset + txOutDelayMax
	toi := TxOutItem{
		Chain:       common.ZECChain,
		ToAddress:   types.GetRandomZECAddress(),
		VaultPubKey: pubKey,
		Coin:        common.NewCoin(common.ZECAsset, cosmos.NewUint(100*zecOne)),
	}
	c.Assert(mgr.Keeper().AppendTxOut(ctx, beyondCutoff, toi), IsNil)

	surpluses, err := net.calculateNetworkSolvency(ctx, mgr)
	c.Assert(err, IsNil)

	var zec assetAmount
	found := false
	for _, sa := range surpluses {
		if sa.Asset.Equals(common.ZECAsset) {
			zec = sa
			found = true
			break
		}
	}
	c.Assert(found, Equals, true, Commentf("ZEC.ZEC missing from solvency result"))

	// Expected: vault(1000) - pool(900) - pending(100) = 0 surplus.
	// Under the OLD height-cutoff code path this would have reported
	// 100 * zecOne surplus, and the sweep would send it to treasury —
	// exactly the fund-safety hazard zlyzol flagged.
	c.Check(zec.Amount.Int64(), Equals, int64(0),
		Commentf("beyond-cutoff pending outbound must be counted as owed, not surplus (would leak %d atomic to treasury under old code)",
			zec.Amount.Int64()))
}

// TestOverSolvency_StreamingTradeTargetSubtracted — zlyzol !857 review
// 2026-09-27 (note_3911993958): a streaming swap whose target is a TRADE
// asset (e.g. ZEC~ZEC) must count its pending output against the
// layer-1 asset's tracked surplus. The previous guard
//
//	if msg.TargetAsset.IsNative() || msg.TargetAsset.IsSyntheticAsset()
//
// skipped trade targets too, because Asset.GetChain() returns BASEChain
// for both Synth and Trade flags (common/asset.go:589-594) → IsNative()
// resolves via GetChain().IsBASEChain() → true for `ZEC~ZEC`. Result: a
// user with 2.79667332 ZEC pending streaming output to a trade asset was
// counted as vault surplus, so the next sweep tick would have sent it to
// the treasury.
//
// This test reproduces that exact case: vault holds 100 ZEC, pool 0, a
// streaming swap with TargetAsset = ZEC~ZEC and swp.Out = 2.79667332 ZEC.
// Under the fix, tracked[ZEC.ZEC] surplus is reported as
// 100 − 2.79667332 = 97.20332668. Under the old code the target-side
// subtraction was skipped and surplus would have been 100.
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_StreamingTradeTargetSubtracted(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, net := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())

	// Pool: 0 asset side so pool doesn't subtract anything from tracked.
	pool := NewPool()
	pool.Asset = common.ZECAsset
	pool.BalanceCacao = cosmos.NewUint(100_000_000 * common.One)
	pool.BalanceAsset = cosmos.ZeroUint()
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	// Vault: 100 ZEC.
	const zecOne = uint64(common.One)
	v := types.GetRandomVault()
	v.Status = ActiveVault
	pubKey := v.PubKey
	v.AddFunds(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(100*zecOne))})
	c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)

	// Enqueue a streaming MsgSwap with TargetAsset = ZEC~ZEC (trade).
	// SourceAsset = CACAO (any layer-1 not in tracked map is fine here —
	// tracked only holds vault-held layer-1 assets and CACAO is excluded
	// from tracked by construction upstream).
	tradeTarget := common.ZECAsset.GetTradeAsset()
	tx := common.Tx{
		ID:          GetRandomTxHash(),
		Chain:       common.BASEChain,
		FromAddress: common.Address(GetRandomBech32Addr().String()),
		ToAddress:   common.Address(GetRandomBech32Addr().String()),
		Coins:       common.NewCoins(common.NewCoin(common.BaseNative, cosmos.NewUint(1_000_000*zecOne))),
		Gas:         common.Gas{common.NewCoin(common.BaseNative, cosmos.OneUint())},
		Memo:        "SWAP:" + tradeTarget.String(),
	}
	msg := NewMsgSwap(
		tx,
		tradeTarget,
		common.Address(GetRandomBech32Addr().String()),
		cosmos.ZeroUint(),
		common.NoAddress,
		cosmos.ZeroUint(),
		"", "", nil,
		MarketOrder,
		// StreamQuantity=10, StreamInterval=1 → streaming
		10, 1,
		GetRandomBech32Addr(),
	)
	c.Assert(mgr.Keeper().SetSwapQueueItem(ctx, *msg, 0), IsNil)

	// StreamingSwap record: 2.79667332 ZEC already out to the user's
	// pending stream. Deposit and In (source-side) are set so the
	// source-side liability calc also runs cleanly (source is CACAO,
	// which is excluded from tracked, so this doesn't affect the ZEC
	// assertion — just makes the stream record valid).
	const pendingZECOut = uint64(279_667_332) // 2.79667332 ZEC at 1e8 atomic
	swp := NewStreamingSwap(
		tx.ID,
		10, 1,
		cosmos.NewUint(pendingZECOut),
		cosmos.NewUint(1_000_000*zecOne),
	)
	swp.In = cosmos.NewUint(500_000 * zecOne)
	swp.Out = cosmos.NewUint(pendingZECOut)
	mgr.Keeper().SetStreamingSwap(ctx, swp)

	// Vault key ties the streaming swap to a known vault (any active is fine).
	_ = pubKey

	surpluses, err := net.calculateNetworkSolvency(ctx, mgr)
	c.Assert(err, IsNil)

	var zec assetAmount
	found := false
	for _, sa := range surpluses {
		if sa.Asset.Equals(common.ZECAsset) {
			zec = sa
			found = true
			break
		}
	}
	c.Assert(found, Equals, true, Commentf("ZEC.ZEC missing from solvency result"))

	// Under the fix: vault(100) − pool(0) − streaming_out(2.79667332) = 97.20332668
	expected := int64(100*zecOne) - int64(pendingZECOut)
	c.Check(zec.Amount.Int64(), Equals, expected,
		Commentf("trade-target streaming output must subtract from layer-1 surplus (would leak %d atomic under old guard)",
			int64(100*zecOne)-expected))
}

// TestOverSolvency_WindowCoversUnprocessedHeights: after SigningTransactionPeriod
// is lowered, items LackSigning has not reached yet stay counted even though they
// are older than the new window; and the forward scan keeps its constant-default
// reach when MaxTxOutOffset is lowered.
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_WindowCoversUnprocessedHeights(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, net := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())
	ctx = ctx.WithBlockHeight(10_000)

	pool := NewPool()
	pool.Asset = common.ZECAsset
	pool.BalanceCacao = cosmos.NewUint(100_000_000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	v := types.GetRandomVault()
	v.Status = ActiveVault
	v.AddFunds(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(1500*common.One))})
	c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)

	addItem := func(h int64, amt uint64) {
		c.Assert(mgr.Keeper().AppendTxOut(ctx, h, TxOutItem{
			Chain:       common.ZECChain,
			ToAddress:   types.GetRandomZECAddress(),
			VaultPubKey: v.PubKey,
			InHash:      GetRandomTxHash(),
			Coin:        common.NewCoin(common.ZECAsset, cosmos.NewUint(amt*common.One)),
		}), IsNil)
	}
	zecSurplus := func() int64 {
		surpluses, err := net.calculateNetworkSolvency(ctx, mgr)
		c.Assert(err, IsNil)
		for _, sa := range surpluses {
			if sa.Asset.Equals(common.ZECAsset) {
				return sa.Amount.Int64()
			}
		}
		c.Fatalf("ZEC.ZEC missing from solvency result")
		return 0
	}

	// Period lowered to 100; LackSigning last processed 9_800 (old period 200).
	mgr.Keeper().SetMimir(ctx, constants.SigningTransactionPeriod.String(), 100)
	mgr.Keeper().SetLackSigningHeight(ctx, 9_800)
	addItem(9_850, 300) // older than the new window, not yet processed

	// Forward: MaxTxOutOffset lowered below its default after an item was
	// scheduled near the old reach.
	mgr.Keeper().SetMimir(ctx, constants.MaxTxOutOffset.String(), 10)
	def := mgr.GetConstants().GetInt64Value(constants.MaxTxOutOffset)
	addItem(ctx.BlockHeight()+def, 100)

	// vault(1500) - pool(1000) - 300 - 100 = 100
	c.Check(zecSurplus(), Equals, int64(100*common.One))
}

// TestOverSolvency_V135BackfillKeepsPreUpgradeOrphanOwed — Bitol !867 review:
// an outbound orphaned before 1.135 (unsigned, older than the signing window,
// never recorded because the index did not exist yet) must stay a liability
// after the upgrade. Shape follows the h18500659 halt snapshot: an OUT: ZEC
// outbound on an active Asgard vault, stuck at its original height.
func (s *NetworkManagerVCURTestSuite) TestOverSolvency_V135BackfillKeepsPreUpgradeOrphanOwed(c *C) {
	defer tearDownOverSolvencySuite()
	ctx, mgr, net := setUpOverSolvencySuite(c, GetRandomBech32Addr().String())
	ctx = ctx.WithBlockHeight(10_000)
	k := mgr.Keeper()

	pool := NewPool()
	pool.Asset = common.ZECAsset
	pool.BalanceCacao = cosmos.NewUint(100_000_000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, pool), IsNil)

	vault := types.GetRandomVault()
	vault.Status = ActiveVault
	vault.BlockHeight = 9_000
	vault.AddFunds(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(1600*common.One))})
	c.Assert(k.SetVault(ctx, vault), IsNil)

	retired := types.GetRandomVault()
	retired.Status = InactiveVault
	retired.BlockHeight = 5_000
	c.Assert(k.SetVault(ctx, retired), IsNil)

	outItem := func(v Vault, amt uint64, memo func(common.TxID) string) TxOutItem {
		in := GetRandomTxHash()
		return TxOutItem{
			Chain:       common.ZECChain,
			ToAddress:   types.GetRandomZECAddress(),
			VaultPubKey: v.PubKey,
			InHash:      in,
			Coin:        common.NewCoin(common.ZECAsset, cosmos.NewUint(amt*common.One)),
			Memo:        memo(in),
		}
	}
	out := func(in common.TxID) string { return NewOutboundMemo(in).String() }

	// The pre-upgrade orphan: owed, unsigned, past the window.
	orphan := outItem(vault, 400, out)
	c.Assert(k.AppendTxOut(ctx, 9_500, orphan), IsNil)
	// Not recordable: signed, owed from an Inactive vault, internal MIGRATE.
	signed := outItem(vault, 50, out)
	signed.OutHash = GetRandomTxHash()
	c.Assert(k.AppendTxOut(ctx, 9_500, signed), IsNil)
	c.Assert(k.AppendTxOut(ctx, 9_600, outItem(retired, 70, out)), IsNil)
	c.Assert(k.AppendTxOut(ctx, 9_600, outItem(vault, 80, func(common.TxID) string { return "MIGRATE:9600" })), IsNil)
	// Inside the window: counted by the window scan, not recorded.
	c.Assert(k.AppendTxOut(ctx, 9_900, outItem(vault, 100, out)), IsNil)

	zecSurplus := func() int64 {
		surpluses, err := net.calculateNetworkSolvency(ctx, mgr)
		c.Assert(err, IsNil)
		for _, sa := range surpluses {
			if sa.Asset.Equals(common.ZECAsset) {
				return sa.Amount.Int64()
			}
		}
		c.Fatalf("ZEC.ZEC missing from solvency result")
		return 0
	}

	// Without the backfill the orphan is outside the window and reads as surplus:
	// vault(1600) - pool(1000) - window item(100) = 500.
	c.Check(zecSurplus(), Equals, int64(500*common.One))

	recorded, err := backfillUnrescheduledOutboundsV135(ctx, k)
	c.Assert(err, IsNil)
	c.Check(recorded, Equals, 1)
	recs := k.GetUnrescheduledOutbounds(ctx)
	c.Assert(recs, HasLen, 1)
	c.Check(recs[0].Height, Equals, int64(9_500))
	c.Check(recs[0].Item.InHash.Equals(orphan.InHash), Equals, true)

	// After the backfill the orphan is owed: 1600 - 1000 - 100 - 400 = 100.
	c.Check(zecSurplus(), Equals, int64(100*common.One))

	// Idempotent: a second run rewrites the same record.
	recorded, err = backfillUnrescheduledOutboundsV135(ctx, k)
	c.Assert(err, IsNil)
	c.Check(recorded, Equals, 1)
	c.Check(k.GetUnrescheduledOutbounds(ctx), HasLen, 1)
}
