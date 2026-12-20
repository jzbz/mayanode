package mayachain

import (
	"strings"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

type NetworkManagerVCURTestSuite struct{}

var _ = Suite(&NetworkManagerVCURTestSuite{})

func (s *NetworkManagerVCURTestSuite) SetUpSuite(c *C) {
	SetupConfigForTest()
}

func (s *NetworkManagerVCURTestSuite) TestUpdateNetwork(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ver := GetCurrentVersion()
	constAccessor := constants.GetConstantValues(ver)
	helper := NewVaultGenesisSetupTestHelper(mgr.Keeper())
	mgr.K = helper
	networkMgr := newNetworkMgrVCUR(helper, mgr.TxOutStore(), mgr.EventMgr())

	helper.Keeper.SetMimir(ctx, constants.CACAOPoolRewardsEnabled.String(), 0)

	// fail to get Network should return error
	helper.failGetNetwork = true
	c.Assert(networkMgr.UpdateNetwork(ctx, constAccessor, mgr.gasMgr, mgr.eventMgr), NotNil)
	helper.failGetNetwork = false

	// TotalReserve is zero , should not doing anything
	vd := NewNetwork()
	err := mgr.Keeper().SetNetwork(ctx, vd)
	c.Assert(err, IsNil)
	c.Assert(networkMgr.UpdateNetwork(ctx, constAccessor, mgr.GasMgr(), mgr.EventMgr()), IsNil)

	c.Assert(networkMgr.UpdateNetwork(ctx, constAccessor, mgr.GasMgr(), mgr.EventMgr()), IsNil)

	p := NewPool()
	p.Asset = common.BNBAsset
	p.BalanceCacao = cosmos.NewUint(common.One * 100)
	p.BalanceAsset = cosmos.NewUint(common.One * 100)
	p.Status = PoolAvailable
	c.Assert(helper.SetPool(ctx, p), IsNil)
	// no active node , thus no bond
	c.Assert(networkMgr.UpdateNetwork(ctx, constAccessor, mgr.GasMgr(), mgr.EventMgr()), IsNil)

	// with liquidity fee , and bonds
	c.Assert(helper.Keeper.AddToLiquidityFees(ctx, common.BNBAsset, cosmos.NewUint(50*common.One)), IsNil)

	reserveBalanceBefore := helper.Keeper.GetRuneBalanceOfModule(ctx, ReserveName)
	mayaBalanceBefore := helper.Keeper.GetRuneBalanceOfModule(ctx, MayaFund)
	bondBalanceBefore := helper.Keeper.GetRuneBalanceOfModule(ctx, BondName)
	autoBuyerBalanceBefore := helper.Keeper.GetRuneBalanceOfModule(ctx, MayaAutoBuyerName)

	c.Assert(networkMgr.UpdateNetwork(ctx, constAccessor, mgr.GasMgr(), mgr.EventMgr()), IsNil)

	reserveBalanceAfter := helper.Keeper.GetRuneBalanceOfModule(ctx, ReserveName)
	mayaBalanceAfter := helper.Keeper.GetRuneBalanceOfModule(ctx, MayaFund)
	bondBalanceAfter := helper.Keeper.GetRuneBalanceOfModule(ctx, BondName)
	autoBuyerBalanceAfter := helper.Keeper.GetRuneBalanceOfModule(ctx, MayaAutoBuyerName)

	// Distribution: 75% bonds, 10% maya fund, 9% reserve, 1% maya auto buyer, 5% pol reserve (CACAO pool disabled)
	// Total fees: 50 CACAO -> bonds: 37.5, maya fund: 5, reserve: 4.5, auto buyer: 0.5, pol reserve: 2.5
	c.Check(reserveBalanceAfter.Sub(reserveBalanceBefore).Uint64(), Equals, uint64(450000000), Commentf("reserve should get 9%% = 4.5 CACAO"))
	c.Check(mayaBalanceAfter.Sub(mayaBalanceBefore).Uint64(), Equals, uint64(5*common.One), Commentf("maya fund should get 10%% = 5 CACAO"))
	c.Assert(bondBalanceAfter.Sub(bondBalanceBefore).Uint64(), Equals, uint64(3750000000), Commentf("bonds should get 75%% = 37.5 CACAO"))
	c.Check(helper.Keeper.GetRuneBalanceOfModule(ctx, POLReserveName).Uint64(), Equals, uint64(250000000), Commentf("pol reserve should get 5%% = 2.5 CACAO"))
	c.Check(autoBuyerBalanceAfter.Sub(autoBuyerBalanceBefore).Uint64(), Equals, uint64(50000000), Commentf("auto buyer should get 1%% = 0.5 CACAO"))

	// add bond
	na := GetRandomValidatorNode(NodeActive)
	c.Assert(helper.Keeper.SetNodeAccount(ctx, na), IsNil)
	SetupLiquidityBondForTest(c, ctx, mgr.Keeper(), common.BTCAsset, na.BondAddress, na, cosmos.NewUint(100*common.One))
	na1 := GetRandomValidatorNode(NodeActive)
	c.Assert(helper.Keeper.SetNodeAccount(ctx, na1), IsNil)
	SetupLiquidityBondForTest(c, ctx, mgr.Keeper(), common.BTCAsset, na1.BondAddress, na1, cosmos.NewUint(100*common.One))
	c.Assert(networkMgr.UpdateNetwork(ctx, constAccessor, mgr.GasMgr(), mgr.EventMgr()), IsNil)

	// fail to get total liquidity fee should result an error
	helper.failGetTotalLiquidityFee = true
	if common.BaseAsset().Equals(common.BaseNative) {
		FundModule(c, ctx, helper, ReserveName, 100*common.One)
	}
	c.Assert(networkMgr.UpdateNetwork(ctx, constAccessor, mgr.GasMgr(), mgr.EventMgr()), NotNil)
	helper.failGetTotalLiquidityFee = false

	helper.failToListActiveAccounts = true
	c.Assert(networkMgr.UpdateNetwork(ctx, constAccessor, mgr.GasMgr(), mgr.EventMgr()), NotNil)
}

func (s *NetworkManagerVCURTestSuite) TestCalcBlockRewards(c *C) {
	ctx, k := setupKeeperForTest(c)
	mgr := NewDummyMgrWithKeeper(k)
	networkMgr := newNetworkMgrVCUR(k, mgr.TxOutStore(), mgr.EventMgr())

	bondR, bondShare := networkMgr.calcBlockRewards(ctx, cosmos.NewUint(1000*common.One), cosmos.NewUint(751*common.One), cosmos.NewUint(100*common.One))
	c.Check(bondR.Uint64(), Equals, uint64(99_60000000), Commentf("%d", bondR.Uint64()))
	c.Check(bondShare.Uint64(), Equals, uint64(9960), Commentf("%d", bondShare.Uint64()))

	// bonded should always be less or equal to total liquidity since bond is liquidity
	bondR, bondShare = networkMgr.calcBlockRewards(ctx, cosmos.NewUint(1000*common.One), cosmos.NewUint(2000*common.One), cosmos.NewUint(1000*common.One))
	c.Check(bondR.Uint64(), Equals, uint64(1000*common.One), Commentf("%d", bondR.Uint64()))
	c.Check(bondShare.Uint64(), Equals, uint64(10_000), Commentf("%d", bondShare.Uint64()))

	// no fees
	bondR, bondShare = networkMgr.calcBlockRewards(ctx, cosmos.NewUint(1000*common.One), cosmos.NewUint(900*common.One), cosmos.NewUint(0*common.One))
	c.Check(bondR.Uint64(), Equals, uint64(0), Commentf("%d", bondR.Uint64()))
	c.Check(bondShare.Uint64(), Equals, uint64(4000), Commentf("%d", bondShare.Uint64()))

	// really over bonded pays correctly, but practically 0%
	bondR, bondShare = networkMgr.calcBlockRewards(ctx, cosmos.NewUint(1000*common.One), cosmos.NewUint(999_99999999), cosmos.NewUint(1000*common.One))
	c.Check(bondR.Uint64(), Equals, uint64(4), Commentf("%d", bondR.Uint64()))
	c.Check(bondShare.Uint64(), Equals, uint64(0), Commentf("%d", bondShare.Uint64()))

	bondR, bondShare = networkMgr.calcBlockRewards(ctx, cosmos.NewUint(2000*common.One), cosmos.NewUint(1000*common.One), cosmos.NewUint(1000*common.One))
	c.Check(bondR.Uint64(), Equals, uint64(1000*common.One), Commentf("%d", bondR.Uint64()))
	c.Check(bondShare.Uint64(), Equals, uint64(10_000), Commentf("%d", bondShare.Uint64()))

	// IncentiveCurveControl mimir set to 9000 (90%)
	networkMgr.k.SetMimir(ctx, "IncentiveCurveControl", 9000)
	bondR, bondShare = networkMgr.calcBlockRewards(ctx, cosmos.NewUint(1000*common.One), cosmos.NewUint(900*common.One), cosmos.NewUint(100*common.One))
	c.Check(bondR.Uint64(), Equals, uint64(90*common.One), Commentf("%d", bondR.Uint64()))
	c.Check(bondShare.Uint64(), Equals, uint64(9000), Commentf("%d", bondShare.Uint64()))

	// IncentiveCurveControl mimir set to 10001 (out of range)
	// Should get 40% of the fees since 4(1-0.9) = 0.4
	networkMgr.k.SetMimir(ctx, "IncentiveCurveControl", 10001)
	bondR, bondShare = networkMgr.calcBlockRewards(ctx, cosmos.NewUint(1000*common.One), cosmos.NewUint(900*common.One), cosmos.NewUint(100*common.One))
	c.Check(bondR.Uint64(), Equals, uint64(40*common.One), Commentf("%d", bondR.Uint64()))
	c.Check(bondShare.Uint64(), Equals, uint64(4000), Commentf("%d", bondShare.Uint64()))
}

func (s *NetworkManagerVCURTestSuite) TestCalcPoolDeficit(c *C) {
	pool1Fees := cosmos.NewUint(1000)
	pool2Fees := cosmos.NewUint(3000)
	totalFees := cosmos.NewUint(4000)

	mgr := NewDummyMgr()
	networkMgr := newNetworkMgrVCUR(keeper.KVStoreDummy{}, mgr.TxOutStore(), mgr.EventMgr())

	lpDeficit := cosmos.NewUint(1120)
	amt1 := networkMgr.calcPoolDeficit(lpDeficit, totalFees, pool1Fees)
	amt2 := networkMgr.calcPoolDeficit(lpDeficit, totalFees, pool2Fees)

	c.Check(amt1.Equal(cosmos.NewUint(280)), Equals, true, Commentf("%d", amt1.Uint64()))
	c.Check(amt2.Equal(cosmos.NewUint(840)), Equals, true, Commentf("%d", amt2.Uint64()))
}

type VaultManagerTestHelpKeeper struct {
	keeper.Keeper
	failToGetAsgardVaults      bool
	failToListActiveAccounts   bool
	failToSetVault             bool
	failGetRetiringAsgardVault bool
	failGetActiveAsgardVault   bool
	failToSetPool              bool
	failGetNetwork             bool
	failGetTotalLiquidityFee   bool
	failGetPools               bool
}

func NewVaultGenesisSetupTestHelper(k keeper.Keeper) *VaultManagerTestHelpKeeper {
	return &VaultManagerTestHelpKeeper{
		Keeper: k,
	}
}

func (h *VaultManagerTestHelpKeeper) GetNetwork(ctx cosmos.Context) (Network, error) {
	if h.failGetNetwork {
		return Network{}, errKaboom
	}
	return h.Keeper.GetNetwork(ctx)
}

func (h *VaultManagerTestHelpKeeper) GetAsgardVaults(ctx cosmos.Context) (Vaults, error) {
	if h.failToGetAsgardVaults {
		return Vaults{}, errKaboom
	}
	return h.Keeper.GetAsgardVaults(ctx)
}

func (h *VaultManagerTestHelpKeeper) ListActiveValidators(ctx cosmos.Context) (NodeAccounts, error) {
	if h.failToListActiveAccounts {
		return NodeAccounts{}, errKaboom
	}
	return h.Keeper.ListActiveValidators(ctx)
}

func (h *VaultManagerTestHelpKeeper) SetVault(ctx cosmos.Context, v Vault) error {
	if h.failToSetVault {
		return errKaboom
	}
	return h.Keeper.SetVault(ctx, v)
}

func (h *VaultManagerTestHelpKeeper) GetAsgardVaultsByStatus(ctx cosmos.Context, vs VaultStatus) (Vaults, error) {
	if h.failGetRetiringAsgardVault && vs == RetiringVault {
		return Vaults{}, errKaboom
	}
	if h.failGetActiveAsgardVault && vs == ActiveVault {
		return Vaults{}, errKaboom
	}
	return h.Keeper.GetAsgardVaultsByStatus(ctx, vs)
}

func (h *VaultManagerTestHelpKeeper) SetPool(ctx cosmos.Context, p Pool) error {
	if h.failToSetPool {
		return errKaboom
	}
	return h.Keeper.SetPool(ctx, p)
}

func (h *VaultManagerTestHelpKeeper) GetTotalLiquidityFees(ctx cosmos.Context, height uint64) (cosmos.Uint, error) {
	if h.failGetTotalLiquidityFee {
		return cosmos.ZeroUint(), errKaboom
	}
	return h.Keeper.GetTotalLiquidityFees(ctx, height)
}

func (h *VaultManagerTestHelpKeeper) GetPools(ctx cosmos.Context) (Pools, error) {
	if h.failGetPools {
		return Pools{}, errKaboom
	}
	return h.Keeper.GetPools(ctx)
}

func (*NetworkManagerVCURTestSuite) TestProcessGenesisSetup(c *C) {
	ctx, mgr := setupManagerForTest(c)
	helper := NewVaultGenesisSetupTestHelper(mgr.Keeper())
	ctx = ctx.WithBlockHeight(1)
	mgr.K = helper
	networkMgr := newNetworkMgrVCUR(helper, mgr.TxOutStore(), mgr.EventMgr())
	// no active account
	c.Assert(networkMgr.EndBlock(ctx, mgr), NotNil)

	nodeAccount := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, nodeAccount), IsNil)
	c.Assert(networkMgr.EndBlock(ctx, mgr), IsNil)
	// make sure asgard vault get created
	vaults, err := mgr.Keeper().GetAsgardVaults(ctx)
	c.Assert(err, IsNil)
	c.Assert(vaults, HasLen, 1)

	// fail to get asgard vaults should return an error
	helper.failToGetAsgardVaults = true
	c.Assert(networkMgr.EndBlock(ctx, mgr), NotNil)
	helper.failToGetAsgardVaults = false

	// vault already exist , it should not do anything , and should not error
	c.Assert(networkMgr.EndBlock(ctx, mgr), IsNil)

	ctx, mgr = setupManagerForTest(c)
	helper = NewVaultGenesisSetupTestHelper(mgr.Keeper())
	ctx = ctx.WithBlockHeight(1)
	mgr.K = helper
	networkMgr = newNetworkMgrVCUR(helper, mgr.TxOutStore(), mgr.EventMgr())
	helper.failToListActiveAccounts = true
	c.Assert(networkMgr.EndBlock(ctx, mgr), NotNil)
	helper.failToListActiveAccounts = false

	helper.failToSetVault = true
	c.Assert(networkMgr.EndBlock(ctx, mgr), NotNil)
	helper.failToSetVault = false

	helper.failGetRetiringAsgardVault = true
	ctx = ctx.WithBlockHeight(1084)
	c.Assert(networkMgr.migrateFunds(ctx, mgr), NotNil)
	helper.failGetRetiringAsgardVault = false

	helper.failGetActiveAsgardVault = true
	c.Assert(networkMgr.migrateFunds(ctx, mgr), NotNil)
	helper.failGetActiveAsgardVault = false
}

func (*NetworkManagerVCURTestSuite) TestGetTotalActiveBond(c *C) {
	ctx, mgr := setupManagerForTest(c)
	helper := NewVaultGenesisSetupTestHelper(mgr.Keeper())
	mgr.K = helper
	networkMgr := newNetworkMgrVCUR(helper, mgr.TxOutStore(), mgr.EventMgr())
	helper.failToListActiveAccounts = true
	bond, err := networkMgr.getTotalActiveBond(ctx)
	c.Assert(err, NotNil)
	c.Assert(bond.Equal(cosmos.ZeroUint()), Equals, true)
	helper.failToListActiveAccounts = false
	na := GetRandomValidatorNode(NodeActive)
	bp := NewBondProviders(na.NodeAddress)
	acc, err := na.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true
	SetupLiquidityBondForTest(c, ctx, helper.Keeper, common.BNBAsset, na.BondAddress, na, cosmos.NewUint(100*common.One))
	c.Assert(helper.Keeper.SetBondProviders(ctx, bp), IsNil)
	c.Assert(helper.Keeper.SetNodeAccount(ctx, na), IsNil)
	bond, err = networkMgr.getTotalActiveBond(ctx)
	c.Assert(err, IsNil)
	c.Assert(bond.Uint64() > 0, Equals, true)
}

func (*NetworkManagerVCURTestSuite) TestGetTotalLiquidityRune(c *C) {
	ctx, mgr := setupManagerForTest(c)
	helper := NewVaultGenesisSetupTestHelper(mgr.Keeper())
	mgr.K = helper
	networkMgr := newNetworkMgrVCUR(helper, mgr.TxOutStore(), mgr.EventMgr())
	p := NewPool()
	p.Asset = common.BNBAsset
	p.BalanceCacao = cosmos.NewUint(common.One * 100)
	p.BalanceAsset = cosmos.NewUint(common.One * 100)
	p.Status = PoolAvailable
	c.Assert(helper.SetPool(ctx, p), IsNil)
	pools, totalLiquidity, err := networkMgr.getTotalProvidedLiquidityRune(ctx)
	c.Assert(err, IsNil)
	c.Assert(pools, HasLen, 1)
	c.Assert(totalLiquidity.Equal(p.BalanceCacao), Equals, true)
}

// func (*NetworkManagerVCURTestSuite) TestPayPoolRewards(c *C) {
// 	ctx, mgr := setupManagerForTest(c)
// 	helper := NewVaultGenesisSetupTestHelper(mgr.Keeper())
// 	mgr.K = helper
// 	networkMgr := newNetworkMgrVCUR(helper, mgr.TxOutStore(), mgr.EventMgr())
// 	p := NewPool()
// 	p.Asset = common.BNBAsset
// 	p.BalanceCacao = cosmos.NewUint(common.One * 100)
// 	p.BalanceAsset = cosmos.NewUint(common.One * 100)
// 	p.Status = PoolAvailable
// 	c.Assert(helper.SetPool(ctx, p), IsNil)
// 	c.Assert(networkMgr.payPoolRewards(ctx, []cosmos.Uint{cosmos.NewUint(100 * common.One)}, Pools{p}), IsNil)
// 	helper.failToSetPool = true
// 	c.Assert(networkMgr.payPoolRewards(ctx, []cosmos.Uint{cosmos.NewUint(100 * common.One)}, Pools{p}), NotNil)
// }

// func (*NetworkManagerVCURTestSuite) TestFindChainsToRetire(c *C) {
// 	ctx, mgr := setupManagerForTest(c)
// 	helper := NewVaultGenesisSetupTestHelper(mgr.Keeper())
// 	mgr.K = helper
// 	networkMgr := newNetworkMgrVCUR(helper, mgr.TxOutStore(), mgr.EventMgr())
// 	// fail to get active asgard vault
// 	helper.failGetActiveAsgardVault = true
// 	chains, err := networkMgr.findChainsToRetire(ctx)
// 	c.Assert(err, NotNil)
// 	c.Assert(chains, HasLen, 0)
// 	helper.failGetActiveAsgardVault = false

// 	// fail to get retire asgard vault
// 	helper.failGetRetiringAsgardVault = true
// 	chains, err = networkMgr.findChainsToRetire(ctx)
// 	c.Assert(err, NotNil)
// 	c.Assert(chains, HasLen, 0)
// 	helper.failGetRetiringAsgardVault = false
// }

func (*NetworkManagerVCURTestSuite) TestRecallChainFunds(c *C) {
	ctx, mgr := setupManagerForTest(c)
	helper := NewVaultGenesisSetupTestHelper(mgr.Keeper())
	mgr.K = helper
	networkMgr := newNetworkMgrVCUR(helper, mgr.TxOutStore(), mgr.EventMgr())
	helper.failToListActiveAccounts = true
	c.Assert(networkMgr.RecallChainFunds(ctx, common.BNBChain, mgr, common.PubKeys{}), NotNil)
	helper.failToListActiveAccounts = false

	helper.failGetActiveAsgardVault = true
	c.Assert(networkMgr.RecallChainFunds(ctx, common.BNBChain, mgr, common.PubKeys{}), NotNil)
	helper.failGetActiveAsgardVault = false
}

func (s *NetworkManagerVCURTestSuite) TestRecoverPoolDeficit(c *C) {
	ctx, mgr := setupManagerForTest(c)
	helper := NewVaultGenesisSetupTestHelper(mgr.Keeper())
	mgr.K = helper
	networkMgr := newNetworkMgrVCUR(helper, mgr.TxOutStore(), mgr.EventMgr())

	pools := Pools{
		Pool{
			Asset:        common.BNBAsset,
			BalanceCacao: cosmos.NewUint(common.One * 2000),
			BalanceAsset: cosmos.NewUint(common.One * 2000),
			Status:       PoolAvailable,
		},
	}
	c.Assert(helper.Keeper.SetPool(ctx, pools[0]), IsNil)

	totalLiquidityFees := cosmos.NewUint(50 * common.One)
	c.Assert(helper.Keeper.AddToLiquidityFees(ctx, common.BNBAsset, totalLiquidityFees), IsNil)

	lpDeficit := cosmos.NewUint(totalLiquidityFees.Uint64())

	bondBefore := helper.Keeper.GetRuneBalanceOfModule(ctx, BondName)
	asgardBefore := helper.Keeper.GetRuneBalanceOfModule(ctx, AsgardName)
	reserveBefore := helper.Keeper.GetRuneBalanceOfModule(ctx, ReserveName)

	poolAmts, err := networkMgr.deductPoolRewardDeficit(ctx, pools, totalLiquidityFees, lpDeficit)
	c.Assert(err, IsNil)
	c.Assert(len(poolAmts), Equals, 1)

	bondAfter := helper.Keeper.GetRuneBalanceOfModule(ctx, BondName)
	asgardAfter := helper.Keeper.GetRuneBalanceOfModule(ctx, AsgardName)
	reserveAfter := helper.Keeper.GetRuneBalanceOfModule(ctx, ReserveName)

	// bond module is not touched
	c.Assert(bondAfter.String(), Equals, bondBefore.String())

	// deficit moves from asgard to reserve
	c.Assert(asgardAfter.String(), Equals, asgardBefore.Sub(lpDeficit).String())
	c.Assert(reserveAfter.String(), Equals, reserveBefore.Add(lpDeficit).String())

	// deficit rune is deducted from the pool record
	pool, err := helper.Keeper.GetPool(ctx, common.BNBAsset)
	c.Assert(err, IsNil)
	c.Assert(pool.BalanceCacao.String(), Equals, pools[0].BalanceCacao.Sub(lpDeficit).String())
}

func (s *NetworkManagerVCURTestSuite) TestCalcSynthYield(c *C) {
	ctx, mgr := setupManagerForTest(c)
	// net := newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())

	// mint synths
	coin := common.NewCoin(common.BTCAsset.GetSyntheticAsset(), cosmos.NewUint(10*common.One))
	c.Assert(mgr.Keeper().MintToModule(ctx, ModuleName, coin), IsNil)
	c.Assert(mgr.Keeper().SendFromModuleToModule(ctx, ModuleName, AsgardName, common.NewCoins(coin)), IsNil)

	spool := NewPool()
	spool.Asset = common.BTCAsset.GetSyntheticAsset()
	spool.BalanceAsset = coin.Amount
	spool.LPUnits = cosmos.NewUint(100)
	c.Assert(mgr.Keeper().SetPool(ctx, spool), IsNil)

	// first pool
	pool := NewPool()
	pool.Asset = common.BTCAsset
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.LPUnits = cosmos.NewUint(100)
	pool.Status = PoolAvailable
	pool.CalcUnits(mgr.GetVersion(), coin.Amount)
	luvi := pool.GetLUVI()
	mgr.Keeper().SetPoolLUVI(ctx, pool.Asset, luvi)

	pool.BalanceCacao = cosmos.NewUint(200 * common.One)
	pool.BalanceAsset = cosmos.NewUint(200 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	// earnings := net.calcSynthYield(ctx, mgr, 5000, spool)
	// c.Assert(earnings.Uint64(), Equals, uint64(257142857), Commentf("%d", earnings.Uint64()))
}

func (s *NetworkManagerVCURTestSuite) TestRagnarokPool(c *C) {
	ctx, k := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(100000)
	na := GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, na), IsNil)
	activeVault := GetRandomVault()
	activeVault.StatusSince = ctx.BlockHeight() - 10
	activeVault.Coins = common.Coins{
		common.NewCoin(common.ETHAsset, cosmos.NewUint(100*common.One)),
	}
	c.Assert(k.SetVault(ctx, activeVault), IsNil)
	retireVault := GetRandomVault()
	retireVault.Chains = common.Chains{common.ETHChain, common.BTCChain}.Strings()
	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(10 * common.One)
	btcPool.LPUnits = cosmos.NewUint(1600)
	btcPool.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, btcPool), IsNil)
	ethPool := NewPool()
	ethPool.Asset = common.ETHAsset
	ethPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	ethPool.BalanceAsset = cosmos.NewUint(10 * common.One)
	ethPool.LPUnits = cosmos.NewUint(1600)
	ethPool.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, ethPool), IsNil)
	addr := GetRandomBaseAddress()
	lps := LiquidityProviders{
		{
			Asset:             common.BTCAsset,
			CacaoAddress:      addr,
			AssetAddress:      GetRandomBTCAddress(),
			LastAddHeight:     5,
			Units:             btcPool.LPUnits.QuoUint64(2),
			PendingCacao:      cosmos.ZeroUint(),
			PendingAsset:      cosmos.ZeroUint(),
			AssetDepositValue: cosmos.ZeroUint(),
			CacaoDepositValue: cosmos.ZeroUint(),
		},
		{
			Asset:             common.BTCAsset,
			CacaoAddress:      GetRandomBaseAddress(),
			AssetAddress:      GetRandomBTCAddress(),
			LastAddHeight:     10,
			Units:             btcPool.LPUnits.QuoUint64(2),
			PendingCacao:      cosmos.ZeroUint(),
			PendingAsset:      cosmos.ZeroUint(),
			AssetDepositValue: cosmos.ZeroUint(),
			CacaoDepositValue: cosmos.ZeroUint(),
		},
	}
	k.SetLiquidityProvider(ctx, lps[0])
	k.SetLiquidityProvider(ctx, lps[1])
	mgr := NewDummyMgrWithKeeper(k)
	networkMgr := newNetworkMgrVCUR(k, mgr.TxOutStore(), mgr.EventMgr())

	ctx = ctx.WithBlockHeight(1)
	// block height not correct , doesn't take any actions
	err := networkMgr.checkPoolRagnarok(ctx, mgr)
	c.Assert(err, IsNil)
	for _, a := range []common.Asset{common.BTCAsset, common.ETHAsset} {
		tempPool, getErr := k.GetPool(ctx, a)
		c.Assert(getErr, IsNil)
		c.Assert(tempPool.Status, Equals, PoolAvailable)
	}
	interval := mgr.GetConstants().GetInt64Value(constants.FundMigrationInterval)
	// mimir didn't set , it should not take any actions
	ctx = ctx.WithBlockHeight(interval * 5)
	err = networkMgr.checkPoolRagnarok(ctx, mgr)
	c.Assert(err, IsNil)

	// happy path
	networkMgr.k.SetMimir(ctx, "RagnarokProcessNumOfLPPerIteration", 1)
	networkMgr.k.SetMimir(ctx, "RAGNAROK-BTC-BTC", 1)
	// first round
	err = networkMgr.checkPoolRagnarok(ctx, mgr)
	c.Assert(err, IsNil)
	items, _ := mgr.txOutStore.GetOutboundItems(ctx)
	c.Assert(items, HasLen, 1, Commentf("%d", len(items)))

	ctx = ctx.WithBlockHeight(interval * 6)
	err = networkMgr.checkPoolRagnarok(ctx, mgr)
	c.Assert(err, IsNil)
	items, _ = mgr.txOutStore.GetOutboundItems(ctx)
	c.Assert(items, HasLen, 2, Commentf("%d", len(items)))

	tempPool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Assert(tempPool.Status, Equals, PoolStaged)

	ctx = ctx.WithBlockHeight(interval * 7)
	err = networkMgr.checkPoolRagnarok(ctx, mgr)
	c.Assert(err, IsNil)
	items, _ = mgr.txOutStore.GetOutboundItems(ctx)
	c.Assert(items, HasLen, 2, Commentf("%d", len(items)))

	tempPool, err = k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Assert(tempPool.Status, Equals, PoolSuspended)

	tempPool, err = k.GetPool(ctx, common.ETHAsset)
	c.Assert(err, IsNil)
	c.Assert(tempPool.Status, Equals, PoolAvailable)

	// when there are none gas token pool , and it is active , gas asset token pool should not be ragnarok
	usdcPool := NewPool()
	usdcAsset, err := common.NewAsset("ETH.USDC-0X9999999999999999999999999999999999999999")
	c.Assert(err, IsNil)
	usdcPool.Asset = usdcAsset
	usdcPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	usdcPool.BalanceAsset = cosmos.NewUint(10 * common.One)
	usdcPool.LPUnits = cosmos.NewUint(1600)
	usdcPool.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, usdcPool), IsNil)

	networkMgr.k.SetMimir(ctx, "RAGNAROK-ETH-ETH", 1)
	err = networkMgr.checkPoolRagnarok(ctx, mgr)
	c.Assert(err, IsNil)
	tempPool, err = k.GetPool(ctx, common.ETHAsset)
	c.Assert(err, IsNil)
	c.Assert(tempPool.Status, Equals, PoolAvailable)
}

func (s *NetworkManagerVCURTestSuite) TestRagnarokUnbondLPForRagnarok(c *C) {
	ctx, k := setupKeeperForTest(c)
	na := GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, na), IsNil)

	bondAddr := GetRandomBaseAddress()
	lp, _ := SetupLiquidityBondForTest(c, ctx, k, common.BTCAsset, bondAddr, na, cosmos.NewUint(100*common.One))

	nodeOpAcc, err := na.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	providerAcc, err := bondAddr.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(na.NodeAddress)
	bp.Providers = append(bp.Providers, NewBondProvider(nodeOpAcc))
	bp.Providers = append(bp.Providers, NewBondProvider(providerAcc))
	bp.BondLiquidity(providerAcc)
	c.Assert(k.SetBondProviders(ctx, bp), IsNil)

	mgr := NewDummyMgrWithKeeper(k)
	networkMgr := newNetworkMgrVCUR(k, mgr.TxOutStore(), mgr.EventMgr())

	pool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	networkMgr.unbondLPForRagnarok(ctx, pool, &lp)

	updatedLP, err := k.GetLiquidityProvider(ctx, common.BTCAsset, bondAddr)
	c.Assert(err, IsNil)
	c.Assert(updatedLP.GetRemainingUnits().Equal(updatedLP.Units), Equals, true)
	c.Assert(len(updatedLP.BondedNodes), Equals, 0)

	updatedBP, err := k.GetBondProviders(ctx, na.NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(updatedBP.Has(providerAcc), Equals, false)
}

func (s *NetworkManagerVCURTestSuite) TestRagnarokWithBondEnabledGate(c *C) {
	ctx, k := setupKeeperForTest(c)
	na := GetRandomValidatorNode(NodeActive)
	bondAddr := GetRandomBaseAddress()
	c.Assert(k.SetNodeAccount(ctx, na), IsNil)
	SetupLiquidityBondForTest(c, ctx, k, common.BTCAsset, bondAddr, na, cosmos.NewUint(100*common.One))

	mgr := NewDummyMgrWithKeeper(k)
	networkMgr := newNetworkMgrVCUR(k, mgr.TxOutStore(), mgr.EventMgr())

	pool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)

	err = networkMgr.ragnarokPool(ctx, mgr, pool)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "bonded liquidity exists"), Equals, true)

	k.SetMimir(ctx, constants.RagnarokWithBondEnabled.String(), 1)
	err = networkMgr.ragnarokPool(ctx, mgr, pool)
	c.Assert(err, IsNil)
}

func (s *NetworkManagerVCURTestSuite) TestRagnarokLPNotRemovedOnWithdrawFailure(c *C) {
	ctx, k := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(100000)

	// Setup active node
	na := GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, na), IsNil)

	// Setup vault
	activeVault := GetRandomVault()
	activeVault.StatusSince = ctx.BlockHeight() - 10
	activeVault.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)),
	}
	c.Assert(k.SetVault(ctx, activeVault), IsNil)

	// Setup BTC pool
	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.ZeroUint() // ensure withdraw failure via zero pool CACAO instead of bonded unit
	btcPool.BalanceAsset = cosmos.NewUint(10 * common.One)
	btcPool.LPUnits = cosmos.NewUint(1600)
	btcPool.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, btcPool), IsNil)

	// Create an LP; withdrawal will fail due to zero CACAO balance in the pool.
	lpAddr := GetRandomBaseAddress()
	lp := LiquidityProvider{
		Asset:             common.BTCAsset,
		CacaoAddress:      lpAddr,
		AssetAddress:      GetRandomBTCAddress(),
		LastAddHeight:     5,
		Units:             cosmos.NewUint(800),
		PendingCacao:      cosmos.ZeroUint(),
		PendingAsset:      cosmos.ZeroUint(),
		AssetDepositValue: cosmos.ZeroUint(),
		CacaoDepositValue: cosmos.ZeroUint(),
	}
	k.SetLiquidityProvider(ctx, lp)

	mgr := NewDummyMgrWithKeeper(k)
	networkMgr := newNetworkMgrVCUR(k, mgr.TxOutStore(), mgr.EventMgr())

	// Enable ragnarok for BTC pool, but RagnarokForceRemoveLP is 0 (default).
	interval := mgr.GetConstants().GetInt64Value(constants.FundMigrationInterval)
	ctx = ctx.WithBlockHeight(interval * 5)
	networkMgr.k.SetMimir(ctx, "RagnarokProcessNumOfLPPerIteration", 1)
	networkMgr.k.SetMimir(ctx, "RAGNAROK-BTC-BTC", 1)

	// Verify LP exists before ragnarok
	lpBefore, err := k.GetLiquidityProvider(ctx, common.BTCAsset, lpAddr)
	c.Assert(err, IsNil)
	c.Assert(lpBefore.Units.Uint64(), Equals, uint64(800))

	// Run ragnarok - withdrawal will fail due to zero pool CACAO.
	err = networkMgr.checkPoolRagnarok(ctx, mgr)
	c.Assert(err, IsNil)

	// LP should NOT be removed because RagnarokForceRemoveLP is 0.
	lpAfter, err := k.GetLiquidityProvider(ctx, common.BTCAsset, lpAddr)
	c.Assert(err, IsNil)
	c.Assert(lpAfter.Units.Uint64(), Equals, uint64(800), Commentf("LP should still exist with same units"))
}

func (s *NetworkManagerVCURTestSuite) TestRagnarokLPForceRemovedOnWithdrawFailure(c *C) {
	ctx, k := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(100000)

	// Setup active node
	na := GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, na), IsNil)

	// Setup vault
	activeVault := GetRandomVault()
	activeVault.StatusSince = ctx.BlockHeight() - 10
	activeVault.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)),
	}
	c.Assert(k.SetVault(ctx, activeVault), IsNil)

	// Setup BTC pool
	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.ZeroUint() // ensure withdraw failure via zero pool CACAO instead of bonded unit
	btcPool.BalanceAsset = cosmos.NewUint(10 * common.One)
	btcPool.LPUnits = cosmos.NewUint(1600)
	btcPool.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, btcPool), IsNil)

	// Create an LP; withdrawal will fail due to zero CACAO balance in the pool.
	lpAddr := GetRandomBaseAddress()
	lp := LiquidityProvider{
		Asset:             common.BTCAsset,
		CacaoAddress:      lpAddr,
		AssetAddress:      GetRandomBTCAddress(),
		LastAddHeight:     5,
		Units:             cosmos.NewUint(800),
		PendingCacao:      cosmos.ZeroUint(),
		PendingAsset:      cosmos.ZeroUint(),
		AssetDepositValue: cosmos.ZeroUint(),
		CacaoDepositValue: cosmos.ZeroUint(),
	}
	k.SetLiquidityProvider(ctx, lp)

	mgr := NewDummyMgrWithKeeper(k)
	networkMgr := newNetworkMgrVCUR(k, mgr.TxOutStore(), mgr.EventMgr())

	// Enable ragnarok for BTC pool AND enable RagnarokForceRemoveLP.
	interval := mgr.GetConstants().GetInt64Value(constants.FundMigrationInterval)
	ctx = ctx.WithBlockHeight(interval * 5)
	networkMgr.k.SetMimir(ctx, "RagnarokProcessNumOfLPPerIteration", 1)
	networkMgr.k.SetMimir(ctx, "RAGNAROK-BTC-BTC", 1)
	networkMgr.k.SetMimir(ctx, "RagnarokForceRemoveLP", 1) // Enable force removal

	// Verify LP exists before ragnarok
	lpBefore, err := k.GetLiquidityProvider(ctx, common.BTCAsset, lpAddr)
	c.Assert(err, IsNil)
	c.Assert(lpBefore.Units.Uint64(), Equals, uint64(800))

	// Run ragnarok - withdrawal will fail but LP will be force removed.
	err = networkMgr.checkPoolRagnarok(ctx, mgr)
	c.Assert(err, IsNil)

	// LP should be removed because RagnarokForceRemoveLP is > 0
	lpAfter, err := k.GetLiquidityProvider(ctx, common.BTCAsset, lpAddr)
	c.Assert(err, IsNil)
	c.Assert(lpAfter.Units.IsZero(), Equals, true, Commentf("LP should be removed (units zeroed)"))
}

func (s *NetworkManagerVCURTestSuite) TestCleanupAsgardIndex(c *C) {
	ctx, k := setupKeeperForTest(c)
	vault1 := NewVault(1084, ActiveVault, AsgardVault, GetRandomPubKey(), common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	c.Assert(k.SetVault(ctx, vault1), IsNil)
	vault2 := NewVault(1084, RetiringVault, AsgardVault, GetRandomPubKey(), common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	c.Assert(k.SetVault(ctx, vault2), IsNil)
	vault3 := NewVault(1084, InitVault, AsgardVault, GetRandomPubKey(), common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	c.Assert(k.SetVault(ctx, vault3), IsNil)
	vault4 := NewVault(1084, InactiveVault, AsgardVault, GetRandomPubKey(), common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	c.Assert(k.SetVault(ctx, vault4), IsNil)
	mgr := NewDummyMgrWithKeeper(k)
	networkMgr := newNetworkMgrVCUR(k, mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr.cleanupAsgardIndex(ctx), IsNil)
	containsVault := func(vaults Vaults, pubKey common.PubKey) bool {
		for _, item := range vaults {
			if item.PubKey.Equals(pubKey) {
				return true
			}
		}
		return false
	}
	asgards, err := k.GetAsgardVaults(ctx)
	c.Assert(err, IsNil)
	c.Assert(containsVault(asgards, vault1.PubKey), Equals, true)
	c.Assert(containsVault(asgards, vault2.PubKey), Equals, true)
	c.Assert(containsVault(asgards, vault3.PubKey), Equals, true)
	c.Assert(containsVault(asgards, vault4.PubKey), Equals, false)
}

func (*NetworkManagerVCURTestSuite) TestPOLLiquidityAdd(c *C) {
	ctx, mgr := setupManagerForTest(c)

	net := newNetworkMgrVCUR(mgr.Keeper(), NewTxStoreDummy(), NewDummyEventMgr())
	max := cosmos.NewUint(100)

	polAddress, err := mgr.Keeper().GetModuleAddress(ReserveName)
	c.Assert(err, IsNil)
	asgardAddress, err := mgr.Keeper().GetModuleAddress(AsgardName)
	c.Assert(err, IsNil)
	na := GetRandomValidatorNode(NodeActive)
	signer := na.NodeAddress
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.NewUint(2000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(20 * common.One)
	btcPool.LPUnits = cosmos.NewUint(1600)
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	// hit max
	util := cosmos.NewUint(1500)
	target := cosmos.NewUint(1000)
	c.Assert(net.addPOLLiquidity(ctx, btcPool, polAddress, asgardAddress, signer, max, util, target, mgr), IsNil)
	lp, err := mgr.Keeper().GetLiquidityProvider(ctx, btcPool.Asset, polAddress)
	c.Assert(err, IsNil)
	c.Check(lp.Units.Uint64(), Equals, uint64(7), Commentf("%d", lp.Units.Uint64()))

	// doesn't hit max
	util = cosmos.NewUint(1050)
	c.Assert(net.addPOLLiquidity(ctx, btcPool, polAddress, asgardAddress, signer, max, util, target, mgr), IsNil)
	lp, err = mgr.Keeper().GetLiquidityProvider(ctx, btcPool.Asset, polAddress)
	c.Assert(err, IsNil)
	c.Check(lp.Units.Uint64(), Equals, uint64(10), Commentf("%d", lp.Units.Uint64()))

	// no change needed
	util = cosmos.NewUint(1000)
	c.Assert(net.addPOLLiquidity(ctx, btcPool, polAddress, asgardAddress, signer, max, util, target, mgr), IsNil)
	lp, err = mgr.Keeper().GetLiquidityProvider(ctx, btcPool.Asset, polAddress)
	c.Assert(err, IsNil)
	c.Check(lp.Units.Uint64(), Equals, uint64(10), Commentf("%d", lp.Units.Uint64()))

	// not enough balance in the reserve module
	max = cosmos.NewUint(10000)
	util = cosmos.NewUint(50_000)
	btcPool.BalanceCacao = cosmos.NewUint(90000000000 * common.One)
	c.Assert(net.addPOLLiquidity(ctx, btcPool, polAddress, asgardAddress, signer, max, util, target, mgr), IsNil)
	lp, err = mgr.Keeper().GetLiquidityProvider(ctx, btcPool.Asset, polAddress)
	c.Assert(err, IsNil)
	c.Check(lp.Units.Uint64(), Equals, uint64(10), Commentf("%d", lp.Units.Uint64()))
}

func (*NetworkManagerVCURTestSuite) TestPOLLiquidityWithdraw(c *C) {
	ctx, mgr := setupManagerForTest(c)

	net := newNetworkMgrVCUR(mgr.Keeper(), NewTxStoreDummy(), NewDummyEventMgr())
	max := cosmos.NewUint(100)

	polAddress, err := mgr.Keeper().GetModuleAddress(ReserveName)
	c.Assert(err, IsNil)
	asgardAddress, err := mgr.Keeper().GetModuleAddress(AsgardName)
	c.Assert(err, IsNil)
	na := GetRandomValidatorNode(NodeActive)
	signer := na.NodeAddress
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	vault := GetRandomVault()
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.NewUint(2000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(20 * common.One)
	btcPool.LPUnits = cosmos.NewUint(1600)
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	lps := LiquidityProviders{
		{
			Asset:             btcPool.Asset,
			CacaoAddress:      GetRandomBNBAddress(),
			AssetAddress:      GetRandomBTCAddress(),
			LastAddHeight:     5,
			Units:             btcPool.LPUnits.QuoUint64(2),
			PendingCacao:      cosmos.ZeroUint(),
			PendingAsset:      cosmos.ZeroUint(),
			AssetDepositValue: cosmos.ZeroUint(),
			CacaoDepositValue: cosmos.ZeroUint(),
		},
		{
			Asset:             btcPool.Asset,
			CacaoAddress:      polAddress,
			AssetAddress:      common.NoAddress,
			LastAddHeight:     10,
			Units:             btcPool.LPUnits.QuoUint64(2),
			PendingCacao:      cosmos.ZeroUint(),
			PendingAsset:      cosmos.ZeroUint(),
			AssetDepositValue: cosmos.ZeroUint(),
			CacaoDepositValue: cosmos.ZeroUint(),
		},
	}
	for _, lp := range lps {
		mgr.Keeper().SetLiquidityProvider(ctx, lp)
	}

	// hit max
	util := cosmos.NewUint(500)
	target := cosmos.NewUint(1000)
	c.Assert(net.removePOLLiquidity(ctx, btcPool, polAddress, asgardAddress, signer, max, util, target, mgr), IsNil)
	lp, err := mgr.Keeper().GetLiquidityProvider(ctx, btcPool.Asset, polAddress)
	c.Assert(err, IsNil)
	c.Check(lp.Units.Uint64(), Equals, uint64(792), Commentf("%d", lp.Units.Uint64()))
	// To withdraw max 1% (100 basis points) of the pool RUNE depth, asymmetrically withdraw as RUNE 0.5% of all pool units.
	// 0.5% of 1600 is 8; 800 minus 8 is 792.

	// doesn't hit max
	util = cosmos.NewUint(950)
	c.Assert(net.removePOLLiquidity(ctx, btcPool, polAddress, asgardAddress, signer, max, util, target, mgr), IsNil)
	lp, err = mgr.Keeper().GetLiquidityProvider(ctx, btcPool.Asset, polAddress)
	c.Assert(err, IsNil)
	c.Check(lp.Units.Uint64(), Equals, uint64(788), Commentf("%d", lp.Units.Uint64()))
	// To withdraw 0.5% of the pool RUNE depth, asymmetrically withdraw as RUNE 0.25% of all pool units.
	// 0.25% of 1592 is 3.98 which rounds to 4; 792 minus 4 is 788.

	// no change needed
	util = cosmos.NewUint(1000)
	c.Assert(net.removePOLLiquidity(ctx, btcPool, polAddress, asgardAddress, signer, max, util, target, mgr), IsNil)
	lp, err = mgr.Keeper().GetLiquidityProvider(ctx, btcPool.Asset, polAddress)
	c.Assert(err, IsNil)
	c.Check(lp.Units.Uint64(), Equals, uint64(788), Commentf("%d", lp.Units.Uint64()))
}

func (s *NetworkManagerVCURTestSuite) TestAutoBuyerSwapCacaoToMaya(c *C) {
	ctx, mgr := setupManagerForTest(c)
	net := newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())

	// Setup MAYA pool, 10,000 CACAO : 500 MAYA
	mayaPoolCacao := cosmos.NewUint(10_000 * common.One)
	mayaPoolMaya := cosmos.NewUint(500_0000)

	mayaPool := NewPool()
	mayaPool.Asset = common.MayaNative
	mayaPool.BalanceCacao = mayaPoolCacao
	mayaPool.BalanceAsset = mayaPoolMaya
	mayaPool.LPUnits = cosmos.NewUint(100)
	mayaPool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, mayaPool), IsNil)

	// Fund Asgard module with MAYA tokens (so it can send them to MayaAutoBuyer)
	mayaCoin := common.NewCoin(common.MayaNative, mayaPoolMaya)
	c.Assert(mgr.Keeper().MintToModule(ctx, ModuleName, mayaCoin), IsNil)
	c.Assert(mgr.Keeper().SendFromModuleToModule(ctx, ModuleName, AsgardName, common.NewCoins(mayaCoin)), IsNil)

	// Fund MayaAutoBuyer module with CACAO
	cacaoAmount := cosmos.NewUint(100 * common.One)
	FundModule(c, ctx, mgr.Keeper(), MayaAutoBuyerName, cacaoAmount.Uint64())

	// Test 1: Swap should work when not halted
	// Ensure swap is not halted
	mgr.Keeper().SetMimir(ctx, constants.MayaAutoBuyerSwapHalt.String(), 0)

	autoBuyerCacaoBalanceBefore := mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaAutoBuyerName)
	c.Assert(autoBuyerCacaoBalanceBefore.Equal(cacaoAmount), Equals, true)
	asgardCacaoBalanceBefore := mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName)

	err := net.autoBuyerSwapCacaoToMaya(ctx, mgr)
	c.Assert(err, IsNil)

	// Verify CACAO was transferred from MayaAutoBuyer to Asgard
	autoBuyerCacaoAfter := mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaAutoBuyerName)
	asgardCacaoBalanceAfter := mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName)
	c.Assert(autoBuyerCacaoAfter.LT(autoBuyerCacaoBalanceBefore), Equals, true, Commentf("MayaAutoBuyer CACAO should decrease"))
	c.Assert(asgardCacaoBalanceAfter.GT(asgardCacaoBalanceBefore), Equals, true, Commentf("Asgard CACAO should increase"))

	// Verify pool balances updated correctly
	mayaPoolAfter, err := mgr.Keeper().GetPool(ctx, common.MayaNative)
	c.Assert(err, IsNil)
	c.Assert(mayaPoolAfter.BalanceCacao.GT(mayaPool.BalanceCacao), Equals, true, Commentf("Pool CACAO should increase"))
	c.Assert(mayaPoolAfter.BalanceAsset.LT(mayaPool.BalanceAsset), Equals, true, Commentf("Pool MAYA should decrease"))

	// Test 2: Swap should be skipped when halted
	mgr.Keeper().SetMimir(ctx, constants.MayaAutoBuyerSwapHalt.String(), 1)
	FundModule(c, ctx, mgr.Keeper(), MayaAutoBuyerName, cacaoAmount.Uint64())
	autoBuyerBalanceBefore2 := mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaAutoBuyerName)

	err = net.autoBuyerSwapCacaoToMaya(ctx, mgr)
	c.Assert(err, IsNil)

	// Balance should remain the same when halted
	autoBuyerBalanceAfter2 := mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaAutoBuyerName)
	c.Assert(autoBuyerBalanceBefore2.Equal(autoBuyerBalanceAfter2), Equals, true)

	// Test 3: Swap should be skipped when no balance
	mgr.Keeper().SetMimir(ctx, constants.MayaAutoBuyerSwapHalt.String(), 0)

	// Drain MayaAutoBuyer balance to ensure it's empty
	autoBuyerBalance := mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaAutoBuyerName)
	if !autoBuyerBalance.IsZero() {
		err = mgr.Keeper().SendFromModuleToModule(ctx, MayaAutoBuyerName, ModuleName, common.NewCoins(common.NewCoin(common.BaseNative, autoBuyerBalance)))
		c.Assert(err, IsNil)
	}

	// Verify balance is actually zero
	autoBuyerBalanceEmpty := mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaAutoBuyerName)
	c.Assert(autoBuyerBalanceEmpty.IsZero(), Equals, true, Commentf("MayaAutoBuyer should have zero balance"))

	// Pool balances before swap
	poolBefore, err := mgr.Keeper().GetPool(ctx, common.MayaNative)
	c.Assert(err, IsNil)

	err = net.autoBuyerSwapCacaoToMaya(ctx, mgr)
	c.Assert(err, IsNil)

	// Verify pool balances didn't change (no swap occurred)
	poolAfter, err := mgr.Keeper().GetPool(ctx, common.MayaNative)
	c.Assert(err, IsNil)
	c.Assert(poolAfter.BalanceCacao.Equal(poolBefore.BalanceCacao), Equals, true, Commentf("Pool CACAO should not change when no balance"))
	c.Assert(poolAfter.BalanceAsset.Equal(poolBefore.BalanceAsset), Equals, true, Commentf("Pool MAYA should not change when no balance"))
}

func (s *NetworkManagerVCURTestSuite) TestDistributeMayaFundAsgardSplit(c *C) {
	ctx, mgr := setupManagerForTest(c)
	net := newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())

	const fundCacao = 100 * common.One  // 100 CACAO in MayaFund per sub-test
	const asgardMaya = 100 * common.One // Asgard holds 100% of MAYA supply

	// Allow full distribution regardless of threshold.
	mgr.Keeper().SetMimir(ctx, constants.MinCacaoForMayaFundDist.String(), 1)

	// Mint Asgard's MAYA tokens once; they persist across sub-tests.
	mayaCoin := common.NewCoin(common.MayaNative, cosmos.NewUint(asgardMaya))
	c.Assert(mgr.Keeper().MintToModule(ctx, ModuleName, mayaCoin), IsNil)
	c.Assert(mgr.Keeper().SendFromModuleToModule(ctx, ModuleName, AsgardName, common.NewCoins(mayaCoin)), IsNil)

	// setup drains CACAO from MayaFund/Asgard/AutoBuyer and re-funds MayaFund,
	// giving each sub-test a clean balance slate while keeping the MAYA supply intact.
	setup := func() {
		for _, mod := range []string{MayaFund, AsgardName, MayaAutoBuyerName} {
			if bal := mgr.Keeper().GetRuneBalanceOfModule(ctx, mod); !bal.IsZero() {
				drain := common.NewCoins(common.NewCoin(common.BaseNative, bal))
				c.Assert(mgr.Keeper().SendFromModuleToModule(ctx, mod, ModuleName, drain), IsNil)
			}
		}
		FundModule(c, ctx, mgr.Keeper(), MayaFund, fundCacao)
	}

	// Sub-test 1: default 50% — half to AutoBuyer, half to Asgard.
	setup()
	mgr.Keeper().SetMimir(ctx, constants.MayaFundAsgardAutoBuyerPerc.String(), 50)
	net.DistributeMayaFund(ctx, mgr)
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName).Uint64(), Equals, uint64(fundCacao/2),
		Commentf("Asgard should receive 50%% of its share"))
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaAutoBuyerName).Uint64(), Equals, uint64(fundCacao/2),
		Commentf("AutoBuyer should receive 50%% of Asgard's share"))
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaFund).IsZero(), Equals, true,
		Commentf("MayaFund should be fully drained"))

	// Sub-test 2: 100% to AutoBuyer — Asgard receives nothing.
	setup()
	mgr.Keeper().SetMimir(ctx, constants.MayaFundAsgardAutoBuyerPerc.String(), 100)
	net.DistributeMayaFund(ctx, mgr)
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName).IsZero(), Equals, true,
		Commentf("Asgard should receive nothing when perc=100"))
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaAutoBuyerName).Uint64(), Equals, uint64(fundCacao),
		Commentf("AutoBuyer should receive Asgard's full share when perc=100"))
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaFund).IsZero(), Equals, true,
		Commentf("MayaFund should be fully drained"))

	// Sub-test 3: 0% to AutoBuyer — Asgard receives everything.
	setup()
	mgr.Keeper().SetMimir(ctx, constants.MayaFundAsgardAutoBuyerPerc.String(), 0)
	net.DistributeMayaFund(ctx, mgr)
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName).Uint64(), Equals, uint64(fundCacao),
		Commentf("Asgard should receive full share when perc=0"))
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaAutoBuyerName).IsZero(), Equals, true,
		Commentf("AutoBuyer should receive nothing when perc=0"))
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaFund).IsZero(), Equals, true,
		Commentf("MayaFund should be fully drained"))
}

// TestOverSolvencyPerAssetMimirKeyLength — zlyzol !857 review 2026-09-26:
// per-asset OverSolvency-sweep-Bps mimir keys must fit inside the 64-char
// budget enforced by handler_mimir.go:80 (`len(msg.Key) > 64`). The full
// key shape is `<oversolvencyPerAssetMimirPrefix><Chain>-<Symbol>`, and
// the previous 25-char prefix "OverSolvencyToTreasuryBps-" pushed
// ETH.USDC's key to 77 chars — meaning its per-asset sweep bps could not
// be set separately from the global rate.
//
// This test asserts the SUPERSET of currently-live pool assets (mainnet
// !853 snapshot) each produce a per-asset key of ≤ 64 chars under the
// shortened prefix. The list is inlined rather than imported from
// x/mayachain/manager_store_chaosnet_v133.go so this test runs under the
// regtest build tag (which excludes that mainnet-only file). New pools
// added upstream should be appended here — a future asset with a longer
// ticker or contract trips this test at build time rather than silently
// at operations time when an admin's per-asset override is rejected.
func (s *NetworkManagerVCURTestSuite) TestOverSolvencyPerAssetMimirKeyLength(c *C) {
	const mimirKeyMax = 64 // matches handler_mimir.go:80 gate

	// Superset of the 27-pool mainnet asset list + ARB.LINK — mirrors
	// v133Pools + v133ARBLinkAsset in the !853 mainnet shim. Includes the
	// longest currently-live ticker/contract shapes: ETH.USDC (42-char
	// contract), ETH.WSTETH-0X7F… (variant), and both ARB.WSTETH addresses.
	poolAssets := []string{
		"ADA.ADA",
		"ARB.ARB-0X912CE59144191C1204E64559FE8253A0E49E6548",
		"ARB.DAI-0XDA10009CBD5D07DD0CECC66161FC93D7C9000DA1",
		"ARB.ETH",
		"ARB.GLD-0XAFD091F140C21770F4E5D53D26B2859AE97555AA",
		"ARB.LEO-0X93864D81175095DD93360FFA2A529B8642F76A6E",
		"ARB.LINK-0XF97F4DF75117A78C1A5A0DBB814AF92458539FB4",
		"ARB.PEPE-0X25D887CE7A35172C62FEBFD67A1856F20FAEBB00",
		"ARB.TGT-0X429FED88F10285E61B12BDF00848315FBDFCC341",
		"ARB.USDC-0XAF88D065E77C8CC2239327C5EDB3A432268E5831",
		"ARB.USDT-0XFD086BC7CD5C481DCC9C85EBE478A1C0B69FCBB9",
		"ARB.WBTC-0X2F2A2543B76A4166549F7AAB2E75BEF0AEFC5B0F",
		"ARB.WSTETH-0X5979D7B546E38E414F7E9822514BE443A4800529",
		"ARB.YUM-0X9F41B34F42058A7B74672055A5FAE22C4B113FD1",
		"BSC.BNB",
		"BTC.BTC",
		"DASH.DASH",
		"ETH.ETH",
		"ETH.LLD-0X054C9D4C6F4EA4E14391ADDD1812106C97D05690",
		"ETH.MOCA-0X53312F85BBA24C8CB99CFFC13BF82420157230D3",
		"ETH.PEPE-0X6982508145454CE325DDBE47A25D4EC3D2311933",
		"ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48",
		"ETH.USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7",
		"ETH.WSTETH-0X7F39C581F595B53C5CB19BD0B3F8DA6C935E2CA0",
		"ETH.WSTETH-0X7FEC9ED4FD76621BA8BFF928DC4AE2C3C8AFAC82",
		"MAYA.MAYA",
		"THOR.RUNE",
		"ZEC.ZEC",
	}

	for _, name := range poolAssets {
		asset, err := common.NewAsset(name)
		c.Assert(err, IsNil, Commentf("bad pool asset %q", name))
		key := oversolvencyPerAssetMimirPrefix + asset.MimirString()
		if len(key) > mimirKeyMax {
			c.Errorf("per-asset OverSolvency-sweep-Bps mimir key %q for pool %s is %d chars — exceeds handler_mimir.go's 64-char limit (%d)",
				key, name, len(key), mimirKeyMax)
			continue
		}
		if len(key) == 0 || strings.HasPrefix(key, "-") {
			c.Errorf("per-asset OverSolvency-sweep-Bps mimir key %q for pool %s has an empty or invalid leading char", key, name)
		}
	}
}
