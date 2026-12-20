package mayachain

import (
	"fmt"

	"github.com/blang/semver"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type RouterUpgradeControllerTestSuite struct{}

var _ = Suite(&RouterUpgradeControllerTestSuite{})

func (s *RouterUpgradeControllerTestSuite) SetUpSuite(c *C) {
	SetupConfigForTest()
}

func (s *RouterUpgradeControllerTestSuite) TestUpgradeProcess(c *C) {
	// create vault
	// create pool
	// create
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(1024)
	c.Assert(mgr.Keeper().SaveNetworkFee(ctx, common.ETHChain, NetworkFee{
		Chain:              common.ETHChain,
		TransactionSize:    80000,
		TransactionFeeRate: 100, // 10 gwei legacy -> 100 gwei gas-rate units
	}), IsNil)
	c.Assert(mgr.Keeper().SaveNetworkFee(ctx, common.AVAXChain, NetworkFee{
		Chain:              common.AVAXChain,
		TransactionSize:    80000,
		TransactionFeeRate: 100, // 10 nAVAX legacy -> 100 nAVAX gas-rate units
	}), IsNil)
	activeNodes := make(NodeAccounts, 4)
	for i := 0; i < 4; i++ {
		activeNodes[i] = GetRandomValidatorNode(NodeActive)
		bp := NewBondProviders(activeNodes[i].NodeAddress)
		acc, err := activeNodes[i].BondAddress.AccAddress()
		c.Assert(err, IsNil)
		bp.Providers = append(bp.Providers, NewBondProvider(acc))
		bp.Providers[0].Bonded = true
		SetupLiquidityBondForTest(c, ctx, mgr.Keeper(), common.BNBAsset, activeNodes[i].BondAddress, activeNodes[i], cosmos.NewUint(100*common.One))
		c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNodes[i]), IsNil)
	}
	oldContractAddr, err := common.NewAddress(ethOldRouter, mgr.GetVersion())
	c.Assert(err, IsNil)
	oldChainContract := ChainContract{
		Chain:  common.ETHChain,
		Router: oldContractAddr,
	}
	mgr.Keeper().SetChainContract(ctx, oldChainContract)
	usdtAsset, err := common.NewAsset(ethUSDTAsset)
	c.Assert(err, IsNil)

	funds := common.Coins{
		common.NewCoin(common.ETHAsset, cosmos.NewUint(100*common.One)),
		common.NewCoin(usdtAsset, cosmos.NewUint(100*common.One)),
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)),
		common.NewCoin(common.DASHAsset, cosmos.NewUint(100*common.One)),
		common.NewCoin(common.DASHAsset, cosmos.NewUint(100*common.One)),
		common.NewCoin(common.BNBAsset, cosmos.NewUint(100*common.One)),
	}

	activeVault := NewVault(ctx.BlockHeight(), types.VaultStatus_ActiveVault, AsgardVault, GetRandomPubKey(), []string{
		common.ETHChain.String(), common.BNBChain.String(), common.BTCChain.String(),
		common.DASHChain.String(), common.DASHChain.String(), common.AVAXChain.String(),
	}, []ChainContract{oldChainContract})
	activeVault.AddFunds(funds)
	c.Assert(mgr.Keeper().SetVault(ctx, activeVault), IsNil)
	for _, acct := range activeNodes {
		yggVault := NewVault(ctx.BlockHeight(), types.VaultStatus_ActiveVault, YggdrasilVault, acct.PubKeySet.Secp256k1, []string{
			common.ETHChain.String(), common.BNBChain.String(), common.BTCChain.String(),
			common.DASHChain.String(), common.DASHChain.String(), common.AVAXAsset.String(),
		}, []ChainContract{oldChainContract})
		yggVault.AddFunds(funds)
		c.Assert(mgr.Keeper().SetVault(ctx, yggVault), IsNil)
	}
	controller := NewRouterUpgradeController(mgr)

	// nothing should happen
	controller.Process(ctx)
	txOut, err := mgr.TxOutStore().GetBlockOut(ctx)
	c.Assert(err, IsNil)
	// make sure it is empty, means it didn't recall funds , didn't make any outbound
	c.Assert(txOut.IsEmpty(), Equals, true)

	// make sure contract has not changed
	asgards, err := mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	c.Assert(err, IsNil)
	c.Assert(asgards[0].GetContract(common.ETHChain), Equals, oldChainContract)

	asgards, err = mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	c.Assert(err, IsNil)
	c.Assert(asgards[0].GetContract(common.ETHChain), Equals, oldChainContract)

	// update contract
	ctx = ctx.WithBlockHeight(3048)
	mgr.Keeper().SetMimir(ctx, fmt.Sprintf(MimirUpgradeContractTemplate, "ETH"), 1)
	controller.Process(ctx)
	asgards, err = mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	c.Assert(err, IsNil)
	// contract on asgard should have not been changed
	// contract will be update for the next asgard, when churn
	c.Assert(asgards[0].GetContract(common.ETHChain), Equals, oldChainContract)

	upgradeContractMimir, err := mgr.Keeper().GetMimir(ctx, fmt.Sprintf(MimirUpgradeContractTemplate, "ETH"))
	c.Assert(err, IsNil)
	c.Assert(upgradeContractMimir, Equals, int64(-1))

	// Test second chain

	// There is no router for AVAX yet, test adding a new one
	emptyChainContract := ChainContract{
		Chain:  "",
		Router: "",
	}
	avaxOldRouter = ""
	avaxNewRouter = "0xcbEAF3BDe82155F56486Fb5a1072cb8baAf547cc"

	// update contract
	ctx = ctx.WithBlockHeight(3048)
	mgr.Keeper().SetMimir(ctx, fmt.Sprintf(MimirUpgradeContractTemplate, "AVAX"), 1)
	controller.Process(ctx)
	asgards, err = mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	c.Assert(err, IsNil)
	// contract on asgard should have not been changed
	// contract will be update for the next asgard, when churn
	c.Assert(asgards[0].GetContract(common.AVAXChain), Equals, emptyChainContract)

	upgradeContractMimir, err = mgr.Keeper().GetMimir(ctx, fmt.Sprintf(MimirUpgradeContractTemplate, "AVAX"))
	c.Assert(err, IsNil)
	c.Assert(upgradeContractMimir, Equals, int64(-1))

	// add avax funds
	avaxUSDT, _ := common.NewAsset("AVAX.USDT-0XC7198437980C041C805A1EDCBA50C1CE5DB95118")
	avaxFunds := common.Coins{
		common.NewCoin(common.AVAXAsset, cosmos.NewUint(100*common.One)),
		common.NewCoin(avaxUSDT, cosmos.NewUint(100*common.One)),
	}
	asgards, _ = mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	asgards[0].AddFunds(avaxFunds)
	c.Assert(mgr.Keeper().SetVault(ctx, asgards[0]), IsNil)

	// test updating router
	avaxOldRouter = "0xcbEAF3BDe82155F56486Fb5a1072cb8baAf547cc"
	avaxNewRouter = "0x17aB05351fC94a1a67Bf3f56DdbB941aE6c63E25"

	ctx = ctx.WithBlockHeight(6048)
	mgr.Keeper().SetMimir(ctx, fmt.Sprintf(MimirUpgradeContractTemplate, "AVAX"), 1)
	controller.Process(ctx)
	asgards, err = mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	c.Assert(err, IsNil)
	// contract on asgard should have not been changed
	// contract will be update for the next asgard, when churn
	c.Assert(asgards[0].GetContract(common.AVAXChain), Equals, emptyChainContract)
}

func (s *RouterUpgradeControllerTestSuite) TestBSCRouterChain(c *C) {
	r := NewRouterUpgradeController(nil)
	chains, err := r.getRouterChains(semver.MustParse("1.135.0"))
	c.Assert(err, IsNil)
	c.Check(common.Chains(chains).Has(common.BSCChain), Equals, false)
	chains, err = r.getRouterChains(semver.MustParse("1.136.0"))
	c.Assert(err, IsNil)
	c.Check(chains, DeepEquals, []common.Chain{common.ETHChain, common.AVAXChain, common.ARBChain, common.XRDChain, common.BSCChain})

	oldRouter, newRouter, err := r.getChainOldAndNewRouters(common.BSCChain)
	c.Assert(err, IsNil)
	c.Check(oldRouter, Equals, bscOldRouter)
	c.Check(newRouter, Equals, bscNewRouter)
}

// TestBSCRouterUpgradeMimir: like ARB, the first BSC router is set by
// MimirUpgradeContractBSC with an empty old router, and only from 1.136.0.
func (s *RouterUpgradeControllerTestSuite) TestBSCRouterUpgradeMimir(c *C) {
	savedOld, savedNew := bscOldRouter, bscNewRouter
	bscOldRouter, bscNewRouter = ``, `0x3fd2d4ce97b082d4bce3f9fee2a3d60668d2f473`
	defer func() { bscOldRouter, bscNewRouter = savedOld, savedNew }()
	mimirKey := fmt.Sprintf(MimirUpgradeContractTemplate, common.BSCChain)

	// 1.135.0: BSC is not a router chain, the mimir is left alone
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	mgr.Keeper().SetMimir(ctx, mimirKey, 1)
	NewRouterUpgradeController(mgr).Process(ctx)
	cc, err := mgr.Keeper().GetChainContract(ctx, common.BSCChain)
	c.Assert(err, IsNil)
	c.Check(cc.IsEmpty(), Equals, true)
	val, err := mgr.Keeper().GetMimir(ctx, mimirKey)
	c.Assert(err, IsNil)
	c.Check(val, Equals, int64(1))

	// 1.136.0: the router is set and the mimir cleared
	ctx, mgr = setupManagerForTestVersion(c, semver.MustParse("1.136.0"))
	mgr.Keeper().SetMimir(ctx, mimirKey, 1)
	NewRouterUpgradeController(mgr).Process(ctx)
	cc, err = mgr.Keeper().GetChainContract(ctx, common.BSCChain)
	c.Assert(err, IsNil)
	c.Check(cc.Router.String(), Equals, bscNewRouter)
	val, err = mgr.Keeper().GetMimir(ctx, mimirKey)
	c.Assert(err, IsNil)
	c.Check(val, Equals, int64(-1))
}

// TestRouterUpgradeEmptyNewRouter: from 1.136.0 an upgrade mimir for a router
// chain whose new router is empty is deleted, so it cannot stay set until a
// later release fills in the address. Below 1.136.0 it is left set.
func (s *RouterUpgradeControllerTestSuite) TestRouterUpgradeEmptyNewRouter(c *C) {
	savedBSCOld, savedBSCNew := bscOldRouter, bscNewRouter
	savedAVAXOld, savedAVAXNew := avaxOldRouter, avaxNewRouter
	bscOldRouter, bscNewRouter = ``, ``
	avaxOldRouter, avaxNewRouter = ``, ``
	defer func() {
		bscOldRouter, bscNewRouter = savedBSCOld, savedBSCNew
		avaxOldRouter, avaxNewRouter = savedAVAXOld, savedAVAXNew
	}()

	for _, chain := range []common.Chain{common.BSCChain, common.AVAXChain} {
		mimirKey := fmt.Sprintf(MimirUpgradeContractTemplate, chain)

		// 1.135.0: the mimir stays set
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
		mgr.Keeper().SetMimir(ctx, mimirKey, 1)
		NewRouterUpgradeController(mgr).Process(ctx)
		cc, err := mgr.Keeper().GetChainContract(ctx, chain)
		c.Assert(err, IsNil)
		c.Check(cc.IsEmpty(), Equals, true, Commentf("%s", chain))
		val, err := mgr.Keeper().GetMimir(ctx, mimirKey)
		c.Assert(err, IsNil)
		c.Check(val, Equals, int64(1), Commentf("%s", chain))

		// 1.136.0: the mimir is deleted and no contract is set
		ctx, mgr = setupManagerForTestVersion(c, semver.MustParse("1.136.0"))
		mgr.Keeper().SetMimir(ctx, mimirKey, 1)
		NewRouterUpgradeController(mgr).Process(ctx)
		cc, err = mgr.Keeper().GetChainContract(ctx, chain)
		c.Assert(err, IsNil)
		c.Check(cc.IsEmpty(), Equals, true, Commentf("%s", chain))
		val, err = mgr.Keeper().GetMimir(ctx, mimirKey)
		c.Assert(err, IsNil)
		c.Check(val, Equals, int64(-1), Commentf("%s", chain))
	}
}

// TestRouterUpgradeStuckMimir: from 1.136.0 an upgrade mimir is deleted when
// the new router is already the chain's router, or when the old router is not
// the chain's router, so it cannot stay set. Below 1.136.0 it is left set.
func (s *RouterUpgradeControllerTestSuite) TestRouterUpgradeStuckMimir(c *C) {
	savedOld, savedNew := ethOldRouter, ethNewRouter
	ethOldRouter, ethNewRouter = `0x3fd2d4ce97b082d4bce3f9fee2a3d60668d2f473`, `0x5fbdb2315678afecb367f032d93f642f64180aa3`
	defer func() { ethOldRouter, ethNewRouter = savedOld, savedNew }()
	mimirKey := fmt.Sprintf(MimirUpgradeContractTemplate, common.ETHChain)
	other := `0xe7f1725e7734ce288f8367e1bb143e90bb3f0512`

	for _, current := range []string{ethNewRouter, other} {
		for version, want := range map[string]int64{"1.135.0": 1, "1.136.0": -1} {
			ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(version))
			addr, err := common.NewAddress(current, mgr.GetVersion())
			c.Assert(err, IsNil)
			mgr.Keeper().SetChainContract(ctx, ChainContract{Chain: common.ETHChain, Router: addr})
			mgr.Keeper().SetMimir(ctx, mimirKey, 1)
			NewRouterUpgradeController(mgr).Process(ctx)
			cc, err := mgr.Keeper().GetChainContract(ctx, common.ETHChain)
			c.Assert(err, IsNil)
			c.Check(cc.Router.String(), Equals, current, Commentf("%s, current %s", version, current))
			val, err := mgr.Keeper().GetMimir(ctx, mimirKey)
			c.Assert(err, IsNil)
			c.Check(val, Equals, want, Commentf("%s, current %s", version, current))
		}
	}
}
