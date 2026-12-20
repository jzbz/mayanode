package mayachain

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

const v136StalePending = 20_000_000 // mainnet BSC.BNB pending CACAO at 1.134.0

// seedStaleBSCPool writes the mainnet shape: a Staged BSC.BNB pool with zero
// balances and units, and one LP whose pending CACAO Asgard holds.
func seedStaleBSCPool(c *C, ctx cosmos.Context, mgr *Mgrs) LiquidityProvider {
	pool := NewPool()
	pool.Asset = common.BNBBEP20Asset
	pool.Status = PoolStaged
	pool.PendingInboundCacao = cosmos.NewUint(v136StalePending)
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	lp := LiquidityProvider{
		Asset:        common.BNBBEP20Asset,
		CacaoAddress: GetRandomBaseAddress(),
		AssetAddress: common.Address("0x0542dd27bfd07c6daf0f8b0b79ff44445fbb9add"),
		Units:        cosmos.ZeroUint(),
		PendingCacao: cosmos.NewUint(v136StalePending),
		PendingAsset: cosmos.ZeroUint(),
		PendingTxID:  GetRandomTxHash(),
	}
	mgr.Keeper().SetLiquidityProvider(ctx, lp)
	FundModule(c, ctx, mgr.Keeper(), AsgardName, v136StalePending)
	return lp
}

func countEvents(ctx cosmos.Context, typ string) int {
	n := 0
	for _, e := range ctx.EventManager().Events() {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func (s *StoreManagerTestSuite) TestMigrateStoreV136RemovesStaleBSCPool(c *C) {
	ctx, mgr := setupManagerForTest(c)
	lp := seedStaleBSCPool(c, ctx, mgr)
	acc, err := lp.CacaoAddress.AccAddress()
	c.Assert(err, IsNil)
	asgardBefore := mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName)

	// through the store-migration dispatcher (mocknet build: same cleanup as mainnet)
	c.Assert(newStoreMgr(mgr).migrate(ctx, 136), IsNil)

	pool, err := mgr.Keeper().GetPool(ctx, common.BNBBEP20Asset)
	c.Assert(err, IsNil)
	c.Check(pool.IsEmpty(), Equals, true)
	c.Check(mgr.Keeper().PoolExist(ctx, common.BNBBEP20Asset), Equals, false)
	iter := mgr.Keeper().GetLiquidityProviderIterator(ctx, common.BNBBEP20Asset)
	c.Check(iter.Valid(), Equals, false)
	c.Assert(iter.Close(), IsNil)

	// refund: Asgard -> LP, nothing minted or lost
	c.Check(mgr.Keeper().GetBalance(ctx, acc).AmountOf(common.BaseNative.Native()).Uint64(), Equals, uint64(v136StalePending))
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName).String(), Equals, common.SafeSub(asgardBefore, cosmos.NewUint(v136StalePending)).String())
	c.Check(countEvents(ctx, types.PendingLiquidity), Equals, 1)
	c.Check(countEvents(ctx, types.PoolEventType), Equals, 1)

	// running it again (no pool) is a no-op
	c.Assert(removeStalePendingPoolV136(ctx, mgr, common.BNBBEP20Asset), IsNil)
	c.Check(mgr.Keeper().GetBalance(ctx, acc).AmountOf(common.BaseNative.Native()).Uint64(), Equals, uint64(v136StalePending))
}

// Any state other than the stale shape is left alone.
func (s *StoreManagerTestSuite) TestMigrateStoreV136LeavesOtherPoolShapes(c *C) {
	type mutate func(ctx cosmos.Context, mgr *Mgrs, pool *Pool, lp *LiquidityProvider)
	cases := map[string]mutate{
		"available": func(_ cosmos.Context, _ *Mgrs, pool *Pool, _ *LiquidityProvider) { pool.Status = PoolAvailable },
		"cacao balance": func(_ cosmos.Context, _ *Mgrs, pool *Pool, _ *LiquidityProvider) {
			pool.BalanceCacao = cosmos.NewUint(1)
		},
		"asset balance": func(_ cosmos.Context, _ *Mgrs, pool *Pool, _ *LiquidityProvider) {
			pool.BalanceAsset = cosmos.NewUint(1)
		},
		"lp units": func(_ cosmos.Context, _ *Mgrs, pool *Pool, lp *LiquidityProvider) {
			pool.LPUnits = cosmos.NewUint(1)
			lp.Units = cosmos.NewUint(1)
		},
		"pending asset": func(_ cosmos.Context, _ *Mgrs, pool *Pool, lp *LiquidityProvider) {
			pool.PendingInboundAsset = cosmos.NewUint(1)
			lp.PendingAsset = cosmos.NewUint(1)
		},
		"pending mismatch": func(_ cosmos.Context, _ *Mgrs, pool *Pool, _ *LiquidityProvider) {
			pool.PendingInboundCacao = cosmos.NewUint(v136StalePending + 1)
		},
		"bad cacao address": func(_ cosmos.Context, _ *Mgrs, _ *Pool, lp *LiquidityProvider) {
			lp.CacaoAddress = common.Address("0x0542dd27bfd07c6daf0f8b0b79ff44445fbb9add")
		},
	}
	expected := map[string]string{
		"available":         ".*not Staged",
		"cacao balance":     ".*has balances",
		"asset balance":     ".*has balances",
		"lp units":          ".*has units",
		"pending asset":     ".*has pending asset",
		"pending mismatch":  ".*does not match.*",
		"bad cacao address": "invalid cacao address.*",
	}
	for name, mut := range cases {
		ctx, mgr := setupManagerForTest(c)
		lp := seedStaleBSCPool(c, ctx, mgr)
		pool, err := mgr.Keeper().GetPool(ctx, common.BNBBEP20Asset)
		c.Assert(err, IsNil)
		original := lp
		mut(ctx, mgr, &pool, &lp)
		c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
		if !original.CacaoAddress.Equals(lp.CacaoAddress) {
			mgr.Keeper().RemoveLiquidityProvider(ctx, original) // the key is the address
		}
		mgr.Keeper().SetLiquidityProvider(ctx, lp)
		asgardBefore := mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName)
		events := len(ctx.EventManager().Events())

		c.Check(removeStalePendingPoolV136(ctx, mgr, common.BNBBEP20Asset), ErrorMatches, expected[name], Commentf("%s", name))

		after, err := mgr.Keeper().GetPool(ctx, common.BNBBEP20Asset)
		c.Assert(err, IsNil)
		c.Check(after, DeepEquals, pool, Commentf("%s", name))
		lpAfter, err := mgr.Keeper().GetLiquidityProvider(ctx, common.BNBBEP20Asset, lp.GetAddress())
		c.Assert(err, IsNil)
		c.Check(lpAfter.PendingCacao.Equal(lp.PendingCacao), Equals, true, Commentf("%s", name))
		c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName).Equal(asgardBefore), Equals, true, Commentf("%s", name))
		c.Check(len(ctx.EventManager().Events()), Equals, events, Commentf("%s", name))
	}
}

// Asgard short of the pending CACAO: nothing is committed, and a later call (as a
// follow-up store migration would make) removes the pool once Asgard holds it.
func (s *StoreManagerTestSuite) TestMigrateStoreV136AsgardShortfall(c *C) {
	ctx, mgr := setupManagerForTest(c)
	lp := seedStaleBSCPool(c, ctx, mgr)
	asgard := mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName)
	c.Assert(mgr.Keeper().SendFromModuleToModule(ctx, AsgardName, ReserveName, common.NewCoins(common.NewCoin(common.BaseNative, asgard))), IsNil)

	c.Check(removeStalePendingPoolV136(ctx, mgr, common.BNBBEP20Asset), ErrorMatches, "asgard holds.*")
	c.Check(mgr.Keeper().PoolExist(ctx, common.BNBBEP20Asset), Equals, true)
	lpAfter, err := mgr.Keeper().GetLiquidityProvider(ctx, common.BNBBEP20Asset, lp.CacaoAddress)
	c.Assert(err, IsNil)
	c.Check(lpAfter.PendingCacao.Uint64(), Equals, uint64(v136StalePending))
	c.Check(countEvents(ctx, types.PendingLiquidity), Equals, 0)

	// the cause is corrected: calling it again refunds and removes the pool once
	c.Assert(mgr.Keeper().SendFromModuleToModule(ctx, ReserveName, AsgardName, common.NewCoins(common.NewCoin(common.BaseNative, asgard))), IsNil)
	c.Assert(removeStalePendingPoolV136(ctx, mgr, common.BNBBEP20Asset), IsNil)
	c.Check(mgr.Keeper().PoolExist(ctx, common.BNBBEP20Asset), Equals, false)
	acc, err := lp.CacaoAddress.AccAddress()
	c.Assert(err, IsNil)
	c.Check(mgr.Keeper().GetBalance(ctx, acc).AmountOf(common.BaseNative.Native()).Uint64(), Equals, uint64(v136StalePending))
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName).String(), Equals, common.SafeSub(asgard, cosmos.NewUint(v136StalePending)).String())
	c.Check(countEvents(ctx, types.PendingLiquidity), Equals, 1)
	c.Assert(removeStalePendingPoolV136(ctx, mgr, common.BNBBEP20Asset), IsNil)
	c.Check(mgr.Keeper().GetBalance(ctx, acc).AmountOf(common.BaseNative.Native()).Uint64(), Equals, uint64(v136StalePending))
}
