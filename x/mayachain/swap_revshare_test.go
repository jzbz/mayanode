package mayachain

import (
	"fmt"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

type SwapRevShareSuite struct{}

var _ = Suite(&SwapRevShareSuite{})

func (s *SwapRevShareSuite) SetUpSuite(c *C) {
	SetupConfigForTest()
}

// setupRevShareMAYAName registers MAYAName "tester" with a BASEChain alias
// and, when bps >= 0, a REVSHARE-tester mimir.
func setupRevShareMAYAName(c *C, ctx cosmos.Context, mgr *Mgrs, bps int64) MAYAName {
	owner := GetRandomBech32Addr()
	alias := GetRandomBaseAddress()
	mn := NewMAYAName("tester", ctx.BlockHeight()+1000, []MAYANameAlias{{Chain: common.BASEChain, Address: alias}}, common.EmptyAsset, owner, cosmos.ZeroUint(), nil)
	mgr.Keeper().SetMAYAName(ctx, mn)
	if bps >= 0 {
		mgr.Keeper().SetMimir(ctx, fmt.Sprintf(constants.MimirTemplateRevShareMAYAName, "tester"), bps)
	}
	return mn
}

func revShareAccrued(ctx cosmos.Context, mgr *Mgrs) map[string]uint64 {
	out := map[string]uint64{}
	for _, entry := range mgr.Keeper().GetAffiliateLiquidityFees(ctx) {
		out[entry.MAYAName] = entry.Fee.Uint64()
	}
	return out
}

func (s *SwapRevShareSuite) TestAttributeAffiliateLiquidityFee(c *C) {
	ctx, mgr := setupManagerForTest(c)
	mn := setupRevShareMAYAName(c, ctx, mgr, 1000)
	bnbAddr := GetRandomBNBAddress()
	other := GetRandomBNBAddress()
	collector := common.Address(mgr.Keeper().GetModuleAccAddress(AffiliateCollectorName).String())
	owner := common.Address(mn.Owner.String())
	alias := mn.GetAlias(common.BASEChain)
	swapper := newSwapperVCUR()

	memo := func(dest common.Address, affiliates string) string {
		return fmt.Sprintf("=:BNB.BNB:%s::%s:10", dest, affiliates)
	}
	for _, tc := range []struct {
		name        string
		memo        string
		target      common.Asset
		destination common.Address
		attributed  bool
	}{
		{"first affiliate is the MAYAName", memo(bnbAddr, "tester"), common.BNBAsset, bnbAddr, true},
		{"MAYAName is not the first affiliate", memo(bnbAddr, other.String()+"/tester"), common.BNBAsset, bnbAddr, false},
		{"MAYAName first of two", memo(bnbAddr, "tester/"+other.String()), common.BNBAsset, bnbAddr, true},
		{"unknown name", memo(bnbAddr, "nobody"), common.BNBAsset, bnbAddr, false},
		{"no affiliate", fmt.Sprintf("=:BNB.BNB:%s", bnbAddr), common.BNBAsset, bnbAddr, false},
		{"not a swap memo", "ADD:BNB.BNB", common.BNBAsset, bnbAddr, false},
		{"conversion to the affiliate collector", memo(bnbAddr, "tester"), common.BaseAsset(), collector, false},
		{"conversion to the owner", memo(bnbAddr, "tester"), common.BaseAsset(), owner, false},
		{"conversion to the alias", memo(bnbAddr, "tester"), common.BaseAsset(), alias, false},
		{"user swap to CACAO", memo(bnbAddr, "tester"), common.BaseAsset(), GetRandomBaseAddress(), true},
	} {
		mgr.Keeper().DeleteAffiliateLiquidityFees(ctx)
		swapper.attributeAffiliateLiquidityFee(ctx, mgr.Keeper(), tc.memo, tc.target, tc.destination, cosmos.NewUint(common.One))
		expected := map[string]uint64{}
		if tc.attributed {
			expected["tester"] = common.One
		}
		c.Check(revShareAccrued(ctx, mgr), DeepEquals, expected, Commentf(tc.name))
	}

	// a zero fee, a zero mimir and an expired name are not attributed
	mgr.Keeper().DeleteAffiliateLiquidityFees(ctx)
	swapper.attributeAffiliateLiquidityFee(ctx, mgr.Keeper(), memo(bnbAddr, "tester"), common.BNBAsset, bnbAddr, cosmos.ZeroUint())
	mgr.Keeper().SetMimir(ctx, "REVSHARE-tester", 0)
	swapper.attributeAffiliateLiquidityFee(ctx, mgr.Keeper(), memo(bnbAddr, "tester"), common.BNBAsset, bnbAddr, cosmos.NewUint(common.One))
	c.Check(revShareAccrued(ctx, mgr), DeepEquals, map[string]uint64{})
	mgr.Keeper().SetMimir(ctx, "REVSHARE-tester", 1000)
	mn.ExpireBlockHeight = 0
	mgr.Keeper().SetMAYAName(ctx, mn)
	mgr.Keeper().SetMimir(ctx, constants.MAYANameGracePeriodBlocks.String(), 0)
	swapper.attributeAffiliateLiquidityFee(ctx, mgr.Keeper(), memo(bnbAddr, "tester"), common.BNBAsset, bnbAddr, cosmos.NewUint(common.One))
	c.Check(revShareAccrued(ctx, mgr), DeepEquals, map[string]uint64{})
}

func (s *SwapRevShareSuite) TestSwapAttributesLiquidityFee(c *C) {
	ctx, mgr := setupManagerForTest(c)
	setupRevShareMAYAName(c, ctx, mgr, 1000)
	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceCacao = cosmos.NewUint(1111 * common.One)
	pool.BalanceAsset = cosmos.NewUint(34 * common.One)
	pool.LPUnits = pool.BalanceCacao
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
	c.Assert(mgr.Keeper().SetVault(ctx, GetRandomVault()), IsNil)

	addr := GetRandomBaseAddress()
	tx := common.NewTx(
		GetRandomTxHash(),
		addr,
		addr,
		common.NewCoins(common.NewCoin(common.BaseAsset(), cosmos.NewUint(50*common.One))),
		BNBGasFeeSingleton,
		fmt.Sprintf("=:BNB/BNB:%s::tester:10", addr),
	)
	tx.Chain = common.BNBChain
	_, evts, err := newSwapperVCUR().Swap(ctx, mgr.Keeper(), tx, common.BNBAsset.GetSyntheticAsset(), addr, cosmos.ZeroUint(), "", "", nil, StreamingSwap{}, cosmos.NewUint(1000_000), 20_000, mgr)
	c.Assert(err, IsNil)
	c.Assert(evts, HasLen, 1)
	fee := evts[0].LiquidityFeeInCacao.Uint64()
	c.Assert(fee > 0, Equals, true)
	c.Check(revShareAccrued(ctx, mgr), DeepEquals, map[string]uint64{"tester": fee})

	// V135 does not attribute
	mgr.Keeper().DeleteAffiliateLiquidityFees(ctx)
	tx.ID = GetRandomTxHash()
	_, _, err = newSwapperV135().Swap(ctx, mgr.Keeper(), tx, common.BNBAsset.GetSyntheticAsset(), addr, cosmos.ZeroUint(), "", "", nil, StreamingSwap{}, cosmos.NewUint(1000_000), 20_000, mgr)
	c.Assert(err, IsNil)
	c.Check(revShareAccrued(ctx, mgr), DeepEquals, map[string]uint64{})
}
