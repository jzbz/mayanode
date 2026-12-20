package mayachain

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type RevShareVCURTestSuite struct{}

var _ = Suite(&RevShareVCURTestSuite{})

func (s *RevShareVCURTestSuite) SetUpSuite(c *C) {
	SetupConfigForTest()
}

func revShareEvents(ctx cosmos.Context) []map[string]string {
	var out []map[string]string
	for _, evt := range ctx.EventManager().Events() {
		if evt.Type != types.RevShareEventType {
			continue
		}
		attrs := map[string]string{}
		for _, attr := range evt.Attributes {
			attrs[string(attr.Key)] = string(attr.Value)
		}
		out = append(out, attrs)
	}
	return out
}

func (s *RevShareVCURTestSuite) TestUpdateNetworkRevShare(c *C) {
	for _, tc := range []struct {
		name              string
		bps               int64
		payout            uint64
		bond, polReserve  uint64
		reserve, mayaFund uint64
		autoBuyer         uint64
	}{
		// no REVSHARE: same split as without the feature
		{name: "zero mimir", bps: 0, payout: 0, bond: 3750000000, polReserve: 250000000, reserve: 450000000, mayaFund: 500000000, autoBuyer: 50000000},
		// 50% of the 40 CACAO attributed: the split works on the 30 left
		{name: "half", bps: 5000, payout: 2000000000, bond: 2250000000, polReserve: 150000000, reserve: 270000000, mayaFund: 300000000, autoBuyer: 30000000},
		// values above the cap pay the cap
		{name: "capped", bps: 9000, payout: 2000000000, bond: 2250000000, polReserve: 150000000, reserve: 270000000, mayaFund: 300000000, autoBuyer: 30000000},
	} {
		ctx, mgr := setupManagerForTest(c)
		ver := GetCurrentVersion()
		constAccessor := constants.GetConstantValues(ver)
		helper := NewVaultGenesisSetupTestHelper(mgr.Keeper())
		mgr.K = helper
		networkMgr := newNetworkMgrVCUR(helper, mgr.TxOutStore(), mgr.EventMgr())
		helper.Keeper.SetMimir(ctx, constants.CACAOPoolRewardsEnabled.String(), 0)
		c.Assert(mgr.Keeper().SetNetwork(ctx, NewNetwork()), IsNil)
		mn := setupRevShareMAYAName(c, ctx, mgr, tc.bps)

		p := NewPool()
		p.Asset = common.BNBAsset
		p.BalanceCacao = cosmos.NewUint(common.One * 100)
		p.BalanceAsset = cosmos.NewUint(common.One * 100)
		p.Status = PoolAvailable
		c.Assert(helper.SetPool(ctx, p), IsNil)
		c.Assert(helper.Keeper.AddToLiquidityFees(ctx, common.BNBAsset, cosmos.NewUint(50*common.One)), IsNil)
		c.Assert(helper.Keeper.AddAffiliateLiquidityFee(ctx, "tester", cosmos.NewUint(40*common.One)), IsNil)

		before := map[string]cosmos.Uint{}
		modules := []string{BondName, POLReserveName, ReserveName, MayaFund, MayaAutoBuyerName, AffiliateCollectorName}
		for _, name := range modules {
			before[name] = helper.Keeper.GetRuneBalanceOfModule(ctx, name)
		}
		c.Assert(networkMgr.UpdateNetwork(ctx, constAccessor, mgr.GasMgr(), mgr.EventMgr()), IsNil)
		delta := func(name string) uint64 {
			return helper.Keeper.GetRuneBalanceOfModule(ctx, name).Sub(before[name]).Uint64()
		}
		c.Check(delta(AffiliateCollectorName), Equals, tc.payout, Commentf(tc.name))
		c.Check(delta(BondName), Equals, tc.bond, Commentf(tc.name))
		c.Check(delta(POLReserveName), Equals, tc.polReserve, Commentf(tc.name))
		c.Check(delta(ReserveName), Equals, tc.reserve, Commentf(tc.name))
		c.Check(delta(MayaFund), Equals, tc.mayaFund, Commentf(tc.name))
		c.Check(delta(MayaAutoBuyerName), Equals, tc.autoBuyer, Commentf(tc.name))

		// the pool returns every share, REVSHARE included
		pool, err := helper.GetPool(ctx, common.BNBAsset)
		c.Assert(err, IsNil)
		lpIncome := uint64(50*common.One) - tc.payout - tc.bond - tc.polReserve - tc.reserve - tc.mayaFund - tc.autoBuyer
		c.Check(pool.BalanceCacao.Uint64(), Equals, 100*common.One-(50*common.One-lpIncome), Commentf(tc.name))

		collector, err := helper.Keeper.GetAffiliateCollector(ctx, "tester")
		c.Assert(err, IsNil)
		c.Check(collector.CacaoAmount.Uint64(), Equals, tc.payout, Commentf(tc.name))
		bps := tc.bps
		if bps > constants.RevShareMaxBps {
			bps = constants.RevShareMaxBps
		}
		c.Check(revShareEvents(ctx), DeepEquals, []map[string]string{{
			"mayaname":    "tester",
			"owner":       mn.Owner.String(),
			"accrued_fee": "4000000000",
			"bps":         cosmos.NewUint(uint64(bps)).String(),
			"payout":      cosmos.NewUint(tc.payout).String(),
		}}, Commentf(tc.name))

		// EndBlock releases the collector to the alias (no preferred asset)
		// and clears the accumulator
		networkMgr.flushRevShare(ctx, mgr)
		c.Check(helper.Keeper.GetAffiliateLiquidityFees(ctx), HasLen, 0)
		collector, err = helper.Keeper.GetAffiliateCollector(ctx, "tester")
		c.Assert(err, IsNil)
		c.Check(collector.CacaoAmount.IsZero(), Equals, true, Commentf(tc.name))
		aliasAcc, err := mn.GetAlias(common.BASEChain).AccAddress()
		c.Assert(err, IsNil)
		c.Check(helper.Keeper.GetBalance(ctx, aliasAcc).AmountOf(common.BaseNative.Native()).Uint64(), Equals, tc.payout, Commentf(tc.name))
	}
}

func (s *RevShareVCURTestSuite) TestPayRevShareSkipsUnpayable(c *C) {
	ctx, mgr := setupManagerForTest(c)
	networkMgr := newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())
	FundModule(c, ctx, mgr.Keeper(), ReserveName, 100*common.One)

	// a name that no longer exists still emits an event, with no owner and no payout
	mgr.Keeper().SetMimir(ctx, "REVSHARE-gone", 5000)
	c.Assert(mgr.Keeper().AddAffiliateLiquidityFee(ctx, "gone", cosmos.NewUint(10*common.One)), IsNil)
	// an empty Reserve cannot pay
	setupRevShareMAYAName(c, ctx, mgr, 5000)
	c.Assert(mgr.Keeper().AddAffiliateLiquidityFee(ctx, "tester", cosmos.NewUint(10*common.One)), IsNil)

	reserve := mgr.Keeper().GetRuneBalanceOfModule(ctx, ReserveName)
	c.Assert(mgr.Keeper().SendFromModuleToModule(ctx, ReserveName, BondName, common.NewCoins(common.NewCoin(common.BaseNative, reserve))), IsNil)
	total := networkMgr.payRevShare(ctx, mgr.EventMgr())
	c.Check(total.IsZero(), Equals, true)
	evts := revShareEvents(ctx)
	c.Assert(evts, HasLen, 2)
	c.Check(evts[0]["mayaname"], Equals, "gone")
	c.Check(evts[0]["owner"], Equals, "")
	c.Check(evts[0]["payout"], Equals, "0")
	c.Check(evts[1]["mayaname"], Equals, "tester")
	c.Check(evts[1]["payout"], Equals, "0")
	collector, err := mgr.Keeper().GetAffiliateCollector(ctx, "tester")
	c.Assert(err, IsNil)
	c.Check(collector.CacaoAmount.IsZero(), Equals, true)

	// EndBlock clears the accumulator even when nothing was paid
	networkMgr.flushRevShare(ctx, mgr)
	c.Check(mgr.Keeper().GetAffiliateLiquidityFees(ctx), HasLen, 0)
}
