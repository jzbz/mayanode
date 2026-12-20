package mayachain

import (
	"os"

	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"

	. "gopkg.in/check.v1"
)

type GenesisTestSuite struct{}

var _ = Suite(&GenesisTestSuite{})

func (GenesisTestSuite) TestGenesis(c *C) {
	SetupConfigForTest()
	genesisState := DefaultGenesisState()
	c.Assert(ValidateGenesis(genesisState), IsNil)
	ctx, mgr := setupManagerForTest(c)
	gs := ExportGenesis(ctx, mgr.Keeper())
	c.Assert(ValidateGenesis(gs), IsNil)
	content, err := os.ReadFile("../../test/fixtures/genesis/genesis.json")
	c.Assert(err, IsNil)
	c.Assert(content, NotNil)
	ctx, mgr = setupManagerForTest(c)
	var state GenesisState
	c.Assert(ModuleCdc.UnmarshalJSON(content, &state), IsNil)
	result := InitGenesis(ctx, mgr.Keeper(), state)
	c.Assert(result, NotNil)
	gs1 := ExportGenesis(ctx, mgr.Keeper())
	c.Assert(len(gs1.Pools) > 0, Equals, true)
}

func (GenesisTestSuite) TestNamedCollectorGenesisImportWithAppKeeper(c *C) {
	for _, includeLegacy := range []bool{false, true} {
		ctx, mgr := setupManagerForTest(c)
		// Match app.New: genesis uses a fresh keeper without the managers' version refresh.
		appKeeper := keeper.NewKeeper(mgr.cdc, mgr.coinKeeper, mgr.accountKeeper, mgr.ibcTransferkeeper, mgr.storeKey)
		c.Assert(appKeeper.GetVersion().String(), Equals, "0.0.0")
		state := DefaultGenesisState()
		state.AffiliateCollectors = []AffiliateFeeCollector{
			{Name: "few", CacaoAmount: cosmos.NewUint(123)},
			{Name: "tan", CacaoAmount: cosmos.NewUint(456)},
		}
		owner := GetRandomBech32Addr()
		if includeLegacy {
			state.AffiliateCollectors = append(state.AffiliateCollectors, NewAffiliateFeeCollector(owner, cosmos.NewUint(789)))
		}
		c.Assert(ValidateGenesis(state), IsNil)
		InitGenesis(ctx, appKeeper, state)
		k := mgr.Keeper()
		assertNamedAffiliateBalance(c, ctx, k, "few", 123)
		assertNamedAffiliateBalance(c, ctx, k, "tan", 456)
		legacy, err := k.GetLegacyAffiliateCollectors(ctx)
		c.Assert(err, IsNil)
		if includeLegacy {
			c.Assert(legacy, HasLen, 1)
			c.Check(legacy[0], DeepEquals, NewAffiliateFeeCollector(owner, cosmos.NewUint(789)))
		} else {
			c.Check(legacy, HasLen, 0)
		}
		exported := ExportGenesis(ctx, appKeeper)
		c.Assert(ValidateGenesis(exported), IsNil)
		c.Check(exported.AffiliateCollectors, HasLen, len(state.AffiliateCollectors))
		ctx, mgr = setupManagerForTest(c)
		appKeeper = keeper.NewKeeper(mgr.cdc, mgr.coinKeeper, mgr.accountKeeper, mgr.ibcTransferkeeper, mgr.storeKey)
		InitGenesis(ctx, appKeeper, exported)
		c.Check(ExportGenesis(ctx, appKeeper).AffiliateCollectors, DeepEquals, exported.AffiliateCollectors)
		c.Check(appKeeper.GetVersion().String(), Equals, "0.0.0")
	}
}

func (GenesisTestSuite) TestNamedCollectorGenesisExportWithAppKeeper(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	collectors := []AffiliateFeeCollector{
		{Name: "few", CacaoAmount: cosmos.NewUint(123)},
		{Name: "tan", CacaoAmount: cosmos.NewUint(456)},
	}
	for _, collector := range collectors {
		k.SetAffiliateCollector(ctx, collector)
	}
	FundModule(c, ctx, k, AffiliateCollectorName, 579)
	appKeeper := keeper.NewKeeper(mgr.cdc, mgr.coinKeeper, mgr.accountKeeper, mgr.ibcTransferkeeper, mgr.storeKey)
	exported := ExportGenesis(ctx, appKeeper)
	c.Check(exported.AffiliateCollectors, DeepEquals, collectors)
	c.Assert(ValidateGenesis(exported), IsNil)
	c.Check(appKeeper.GetVersion().String(), Equals, "0.0.0")
}

func (GenesisTestSuite) TestModuleGenesisPublishesNetworkVersion(c *C) {
	SetupConfigForTest()
	ctx, mgr := setupManagerForTest(c)
	am := AppModule{mgr: mgr}

	common.SetNetworkVersion(semver.MustParse("0.0.1"))
	am.ExportGenesis(ctx, ModuleCdc)
	nv, ok := common.NetworkVersion()
	c.Assert(ok, Equals, true)
	c.Check(nv.String(), Equals, mgr.Keeper().GetLowestActiveVersion(ctx).String())

	common.SetNetworkVersion(semver.MustParse("0.0.1"))
	am.InitGenesis(ctx, ModuleCdc, ModuleCdc.MustMarshalJSON(&GenesisState{}))
	nv, ok = common.NetworkVersion()
	c.Assert(ok, Equals, true)
	c.Check(nv.String(), Equals, mgr.Keeper().GetLowestActiveVersion(ctx).String())
}
