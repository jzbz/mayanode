package mayachain

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

type POLReserveVCURTestSuite struct{}

var _ = Suite(&POLReserveVCURTestSuite{})

func (s *POLReserveVCURTestSuite) SetUpSuite(c *C) {
	SetupConfigForTest()
}

var polReserveTestUSDT = common.Asset{Chain: common.ETHChain, Symbol: "USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7", Ticker: "USDT"}

// setupPOLReserveTest creates an active validator and three available pools
// of equal depth: BTC.BTC and ETH.ETH (gas, eligible by default) and ETH.USDT
// (not eligible unless whitelisted).
func setupPOLReserveTest(c *C) (cosmos.Context, *Mgrs, *NetworkMgrVCUR) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(101)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, GetRandomValidatorNode(NodeActive)), IsNil)
	for _, asset := range []common.Asset{common.BTCAsset, common.ETHAsset, polReserveTestUSDT} {
		pool := NewPool()
		pool.Asset = asset
		pool.Status = PoolAvailable
		pool.BalanceCacao = cosmos.NewUint(1000 * common.One)
		pool.BalanceAsset = cosmos.NewUint(10 * common.One)
		pool.LPUnits = cosmos.NewUint(1000 * common.One)
		c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
	}
	FundModule(c, ctx, mgr.Keeper(), POLReserveName, 500*common.One)
	mgr.Keeper().SetMimir(ctx, constants.POLReserveMaxDeployment.String(), 200*common.One)
	return ctx, mgr, newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())
}

func addPOLReserveTestFees(c *C, ctx cosmos.Context, mgr *Mgrs, fees map[common.Asset]uint64) {
	for asset, fee := range fees {
		c.Assert(mgr.Keeper().AddToLiquidityFees(ctx, asset, cosmos.NewUint(fee)), IsNil)
	}
}

func polReserveDeposited(c *C, ctx cosmos.Context, mgr *Mgrs, asset common.Asset) uint64 {
	deposit, err := mgr.Keeper().GetPOLReserveDeposit(ctx, asset)
	c.Assert(err, IsNil)
	return deposit.CacaoDeposited.Uint64()
}

func (s *POLReserveVCURTestSuite) TestPOLReserveCycleDeploysToBestPool(c *C) {
	ctx, mgr, net := setupPOLReserveTest(c)
	addPOLReserveTestFees(c, ctx, mgr, map[common.Asset]uint64{common.BTCAsset: common.One, common.ETHAsset: 3 * common.One})

	c.Assert(net.POLReserveCycle(ctx, mgr), IsNil)

	// ETH has the highest fee yield on equal depth; the deployment is capped
	c.Check(polReserveDeposited(c, ctx, mgr, common.ETHAsset), Equals, uint64(200*common.One))
	c.Check(polReserveDeposited(c, ctx, mgr, common.BTCAsset), Equals, uint64(0))
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, POLReserveName).Uint64(), Equals, uint64(300*common.One))
	polReserveAddress, err := mgr.Keeper().GetModuleAddress(POLReserveName)
	c.Assert(err, IsNil)
	lp, err := mgr.Keeper().GetLiquidityProvider(ctx, common.ETHAsset, polReserveAddress)
	c.Assert(err, IsNil)
	c.Check(lp.Units.IsZero(), Equals, false)

	// a balance below the cap is deployed in full
	mgr.Keeper().SetMimir(ctx, constants.POLReserveMaxDeployment.String(), 1000*common.One)
	c.Assert(net.POLReserveCycle(ctx, mgr), IsNil)
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, POLReserveName).IsZero(), Equals, true)

	// nothing left to deploy
	c.Assert(net.POLReserveCycle(ctx, mgr), IsNil)
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, POLReserveName).IsZero(), Equals, true)
}

func (s *POLReserveVCURTestSuite) TestPOLReserveCycleEligibility(c *C) {
	ctx, mgr, net := setupPOLReserveTest(c)
	addPOLReserveTestFees(c, ctx, mgr, map[common.Asset]uint64{
		common.BTCAsset:    common.One,
		common.ETHAsset:    3 * common.One,
		polReserveTestUSDT: 9 * common.One,
	})

	// USDT has the most fees but is not eligible; a blacklisted ETH is skipped
	mgr.Keeper().SetMimir(ctx, "POLReserveBlacklist-"+common.ETHAsset.MimirString(), 1)
	c.Assert(net.POLReserveCycle(ctx, mgr), IsNil)
	c.Check(polReserveDeposited(c, ctx, mgr, common.BTCAsset), Equals, uint64(200*common.One))
	c.Check(polReserveDeposited(c, ctx, mgr, polReserveTestUSDT), Equals, uint64(0))

	// a whitelisted stablecoin pool becomes eligible
	mgr.Keeper().SetMimir(ctx, "POLReserveWhitelist-"+polReserveTestUSDT.MimirString(), 1)
	c.Assert(net.POLReserveCycle(ctx, mgr), IsNil)
	c.Check(polReserveDeposited(c, ctx, mgr, polReserveTestUSDT), Equals, uint64(200*common.One))
}

func (s *POLReserveVCURTestSuite) TestPOLReserveCycleSkips(c *C) {
	ctx, mgr, net := setupPOLReserveTest(c)
	addPOLReserveTestFees(c, ctx, mgr, map[common.Asset]uint64{common.ETHAsset: common.One})

	// deployment disabled: fees are still tracked
	mgr.Keeper().SetMimir(ctx, constants.POLReserveMaxDeployment.String(), 0)
	c.Assert(net.POLReserveCycle(ctx, mgr), IsNil)
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, POLReserveName).Uint64(), Equals, uint64(500*common.One))
	fee, err := mgr.Keeper().GetPOLReserveEffectiveFee(ctx, common.ETHAsset)
	c.Assert(err, IsNil)
	c.Check(fee, Equals, uint64(common.One))

	// global trading halt
	mgr.Keeper().SetMimir(ctx, constants.POLReserveMaxDeployment.String(), 200*common.One)
	mgr.Keeper().SetMimir(ctx, "HaltTrading", 1)
	c.Assert(net.POLReserveCycle(ctx, mgr), IsNil)
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, POLReserveName).Uint64(), Equals, uint64(500*common.One))
	mgr.Keeper().SetMimir(ctx, "HaltTrading", 0)

	// chain trading halt and LP pause skip the pool
	mgr.Keeper().SetMimir(ctx, "HaltETHTrading", 1)
	c.Assert(net.POLReserveCycle(ctx, mgr), IsNil)
	c.Check(polReserveDeposited(c, ctx, mgr, common.ETHAsset), Equals, uint64(0))
	mgr.Keeper().SetMimir(ctx, "HaltETHTrading", 0)
	mgr.Keeper().SetMimir(ctx, "PauseLPETH", 1)
	c.Assert(net.POLReserveCycle(ctx, mgr), IsNil)
	c.Check(polReserveDeposited(c, ctx, mgr, common.ETHAsset), Equals, uint64(0))
	mgr.Keeper().SetMimir(ctx, "PauseLPETH", 0)

	// a staged pool is skipped
	pool, err := mgr.Keeper().GetPool(ctx, common.ETHAsset)
	c.Assert(err, IsNil)
	pool.Status = PoolStaged
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
	c.Assert(net.POLReserveCycle(ctx, mgr), IsNil)
	c.Check(polReserveDeposited(c, ctx, mgr, common.ETHAsset), Equals, uint64(0))
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, POLReserveName).Uint64(), Equals, uint64(500*common.One))
}

func (s *POLReserveVCURTestSuite) TestPOLReserveCycleRanksOnLastPoolCycle(c *C) {
	ctx, mgr, net := setupPOLReserveTest(c)
	mgr.Keeper().SetMimir(ctx, constants.POLReserveMaxDeployment.String(), 0)
	mgr.Keeper().SetMimir(ctx, constants.PoolCycle.String(), 102)

	// cycle 1: ETH earns more
	addPOLReserveTestFees(c, ctx, mgr, map[common.Asset]uint64{common.BTCAsset: common.One, common.ETHAsset: 3 * common.One})
	c.Assert(net.POLReserveCycle(ctx, mgr), IsNil)

	// the cycle ends at height 102; BTC earns more in the new cycle
	ctx = ctx.WithBlockHeight(102)
	c.Assert(net.POLReserveCycle(ctx, mgr), IsNil)
	ctx = ctx.WithBlockHeight(103)
	addPOLReserveTestFees(c, ctx, mgr, map[common.Asset]uint64{common.BTCAsset: 5 * common.One})

	// the completed cycle still decides: ETH is funded
	mgr.Keeper().SetMimir(ctx, constants.POLReserveMaxDeployment.String(), 200*common.One)
	c.Assert(net.POLReserveCycle(ctx, mgr), IsNil)
	c.Check(polReserveDeposited(c, ctx, mgr, common.ETHAsset), Equals, uint64(200*common.One))
	c.Check(polReserveDeposited(c, ctx, mgr, common.BTCAsset), Equals, uint64(0))
}

func (s *POLReserveVCURTestSuite) TestUpdateNetworkPOLReserveShare(c *C) {
	for _, tc := range []struct {
		bps               int64
		bond, polReserve  uint64
		reserve, mayaFund uint64
		autoBuyer         uint64
	}{
		// default: 75% bond/LP, 5% pol_reserve, 10% maya fund, 9% reserve
		// (cacao pool rewards disabled), 1% auto buyer
		{bps: -1, bond: 3750000000, polReserve: 250000000, reserve: 450000000, mayaFund: 500000000, autoBuyer: 50000000},
		{bps: 0, bond: 4000000000, polReserve: 0, reserve: 450000000, mayaFund: 500000000, autoBuyer: 50000000},
		// clamped to 8000: nothing left for bond/LP
		{bps: 9000, bond: 0, polReserve: 4000000000, reserve: 450000000, mayaFund: 500000000, autoBuyer: 50000000},
	} {
		ctx, mgr := setupManagerForTest(c)
		ver := GetCurrentVersion()
		constAccessor := constants.GetConstantValues(ver)
		helper := NewVaultGenesisSetupTestHelper(mgr.Keeper())
		mgr.K = helper
		networkMgr := newNetworkMgrVCUR(helper, mgr.TxOutStore(), mgr.EventMgr())
		helper.Keeper.SetMimir(ctx, constants.CACAOPoolRewardsEnabled.String(), 0)
		if tc.bps >= 0 {
			helper.Keeper.SetMimir(ctx, constants.POLReserveSystemIncomeBps.String(), tc.bps)
		}
		c.Assert(mgr.Keeper().SetNetwork(ctx, NewNetwork()), IsNil)

		p := NewPool()
		p.Asset = common.BNBAsset
		p.BalanceCacao = cosmos.NewUint(common.One * 100)
		p.BalanceAsset = cosmos.NewUint(common.One * 100)
		p.Status = PoolAvailable
		c.Assert(helper.SetPool(ctx, p), IsNil)
		c.Assert(helper.Keeper.AddToLiquidityFees(ctx, common.BNBAsset, cosmos.NewUint(50*common.One)), IsNil)

		before := map[string]cosmos.Uint{}
		modules := []string{BondName, POLReserveName, ReserveName, MayaFund, MayaAutoBuyerName}
		for _, name := range modules {
			before[name] = helper.Keeper.GetRuneBalanceOfModule(ctx, name)
		}
		c.Assert(networkMgr.UpdateNetwork(ctx, constAccessor, mgr.GasMgr(), mgr.EventMgr()), IsNil)
		delta := func(name string) uint64 {
			return helper.Keeper.GetRuneBalanceOfModule(ctx, name).Sub(before[name]).Uint64()
		}
		c.Check(delta(BondName), Equals, tc.bond, Commentf("bps %d", tc.bps))
		c.Check(delta(POLReserveName), Equals, tc.polReserve, Commentf("bps %d", tc.bps))
		c.Check(delta(ReserveName), Equals, tc.reserve, Commentf("bps %d", tc.bps))
		c.Check(delta(MayaFund), Equals, tc.mayaFund, Commentf("bps %d", tc.bps))
		c.Check(delta(MayaAutoBuyerName), Equals, tc.autoBuyer, Commentf("bps %d", tc.bps))
	}
}
