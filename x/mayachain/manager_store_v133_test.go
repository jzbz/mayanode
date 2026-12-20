//go:build !testnet && !stagenet && !regtest && !mocknet
// +build !testnet,!stagenet,!regtest,!mocknet

package mayachain

import (
	"encoding/json"
	"os"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// v133HaltFixture mirrors tools/dry-run-v133/fixture.go: the records
// migrateStoreV133 reads.
//   - testdata/v133_halt_fixture.json: halt snapshot h18,397,864, generated
//     with `dry-run-v133 --home=<halt snapshot> --export-fixture=<path>`.
//   - testdata/v133_current_fixture.json: mainnet at h18,603,505 (after 5
//     PoolCycles charged StagedPoolCost), built from the mayanode REST API.
type v133HaltFixture struct {
	Height          int64                     `json:"height"`
	HaltChainGlobal int64                     `json:"halt_chain_global"`
	Pools           []types.Pool              `json:"pools"`
	LinkLPs         []types.LiquidityProvider `json:"link_lps"`
	TradeAccounts   []types.TradeAccount      `json:"trade_accounts"`
	TradeUnits      []types.TradeUnit         `json:"trade_units"`
	AsgardCacao     cosmos.Uint               `json:"asgard_cacao"`
	ReserveCacao    cosmos.Uint               `json:"reserve_cacao"`
	AttackerCacao   cosmos.Uint               `json:"attacker_cacao"`
	SupplyCacao     cosmos.Uint               `json:"supply_cacao"`
	SynthSupply     map[string]cosmos.Uint    `json:"synth_supply"`
	AsgardSynthLink cosmos.Uint               `json:"asgard_synth_link"`
	HonestLPAddr    string                    `json:"honest_lp_addr"`
	AttackerAddr    string                    `json:"attacker_addr"`
}

// v133SupplyAfterBound is the ratified end supply (item 1c): 100M halt
// supply + GAP + K − Y − (30M + unmodelled cuts), in base units.
const v133SupplyAfterBound = uint64(1_088_537_057_291_954_513)

type StoreV133Suite struct{}

var _ = Suite(&StoreV133Suite{})

func v133SetCacao(c *C, ctx cosmos.Context, mgr *Mgrs, module string, amt cosmos.Uint) {
	k := mgr.Keeper()
	cur := k.GetRuneBalanceOfModule(ctx, module)
	if !cur.IsZero() {
		coin := common.NewCoin(common.BaseNative, cur)
		if module != ModuleName {
			c.Assert(k.SendFromModuleToModule(ctx, module, ModuleName, common.NewCoins(coin)), IsNil)
		}
		c.Assert(k.BurnFromModule(ctx, ModuleName, coin), IsNil)
	}
	if !amt.IsZero() {
		coin := common.NewCoin(common.BaseNative, amt)
		c.Assert(k.MintToModule(ctx, ModuleName, coin), IsNil)
		if module != ModuleName {
			c.Assert(k.SendFromModuleToModule(ctx, ModuleName, module, common.NewCoins(coin)), IsNil)
		}
	}
}

// v133SampleLPs are LP records seeded in a cut pool, an unmodelled cut
// pool and an untouched Staged pool, to check the S5d deposit-value scaling
// reaches every pool. The last one has zero deposit values.
func v133SampleLPs(c *C) []LiquidityProvider {
	mk := func(asset string, cacaoDV, assetDV uint64) LiquidityProvider {
		a, err := common.NewAsset(asset)
		c.Assert(err, IsNil)
		return LiquidityProvider{
			Asset:             a,
			CacaoAddress:      GetRandomBaseAddress(),
			AssetAddress:      GetRandomBTCAddress(),
			Units:             cosmos.NewUint(1_000),
			PendingCacao:      cosmos.ZeroUint(),
			PendingAsset:      cosmos.ZeroUint(),
			CacaoDepositValue: cosmos.NewUint(cacaoDV),
			AssetDepositValue: cosmos.NewUint(assetDV),
			WithdrawCounter:   cosmos.ZeroUint(),
		}
	}
	return []LiquidityProvider{
		mk("BTC.BTC", 1_000_000_007, 333),
		mk("ADA.ADA", 10_000_000_000, 99),
		mk("ARB.ARB-0X912CE59144191C1204E64559FE8253A0E49E6548", 5, 1),
		mk("ZEC.ZEC", 0, 0),
	}
}

func v133LoadFixture(c *C, path string) v133HaltFixture {
	SetupConfigForTest() // bech32 prefixes for the fixture's maya1 addresses
	raw, err := os.ReadFile(path)
	c.Assert(err, IsNil)
	var fx v133HaltFixture
	c.Assert(json.Unmarshal(raw, &fx), IsNil)
	c.Assert(fx.HaltChainGlobal > 0, Equals, true)
	return fx
}

// v133Seed builds a keeper holding the fixture state. stagedCycles > 0
// additionally charges that many PoolCycles of StagedPoolCost to every
// Staged pool the way cyclePools does (pool CACAO → Reserve).
func v133Seed(c *C, fx v133HaltFixture, stagedCycles uint64) (cosmos.Context, *Mgrs, map[string]Pool, []LiquidityProvider) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.133.0"))
	k := mgr.Keeper()
	ctx = ctx.WithBlockHeight(fx.Height + 1)

	k.SetMimir(ctx, "HaltChainGlobal", fx.HaltChainGlobal)
	for _, lp := range fx.LinkLPs {
		k.SetLiquidityProvider(ctx, lp)
	}
	for _, ta := range fx.TradeAccounts {
		k.SetTradeAccount(ctx, ta)
	}
	for _, tu := range fx.TradeUnits {
		k.SetTradeUnit(ctx, tu)
	}
	samples := v133SampleLPs(c)
	for _, lp := range samples {
		k.SetLiquidityProvider(ctx, lp)
	}

	asgard := fx.AsgardCacao
	reserve := fx.ReserveCacao
	pre := map[string]Pool{}
	cost := cosmos.NewUint(uint64(mgr.GetConstants().GetInt64Value(constants.StagedPoolCost)) * stagedCycles)
	for _, p := range fx.Pools {
		if stagedCycles > 0 && p.Status == PoolStaged && !p.BalanceCacao.IsZero() {
			fee := cosmos.MinUint(cost, p.BalanceCacao)
			p.BalanceCacao = p.BalanceCacao.Sub(fee)
			asgard = asgard.Sub(fee)
			reserve = reserve.Add(fee)
		}
		c.Assert(k.SetPool(ctx, p), IsNil)
		pre[p.Asset.String()] = p
	}

	// Balances: reset the test setup's funding, then mint the fixture's.
	v133SetCacao(c, ctx, mgr, AsgardName, asgard)
	v133SetCacao(c, ctx, mgr, ReserveName, reserve)
	v133SetCacao(c, ctx, mgr, ModuleName, cosmos.ZeroUint())
	attacker, err := cosmos.AccAddressFromBech32(fx.AttackerAddr)
	c.Assert(err, IsNil)
	coin := common.NewCoin(common.BaseNative, fx.AttackerCacao)
	c.Assert(k.MintToModule(ctx, ModuleName, coin), IsNil)
	c.Assert(k.SendFromModuleToAccount(ctx, ModuleName, attacker, common.NewCoins(coin)), IsNil)
	filler := GetRandomBech32Addr()
	cur := k.GetTotalSupply(ctx, common.BaseNative)
	c.Assert(fx.SupplyCacao.GTE(cur), Equals, true)
	if rest := fx.SupplyCacao.Sub(cur); !rest.IsZero() {
		rc := common.NewCoin(common.BaseNative, rest)
		c.Assert(k.MintToModule(ctx, ModuleName, rc), IsNil)
		c.Assert(k.SendFromModuleToAccount(ctx, ModuleName, filler, common.NewCoins(rc)), IsNil)
	}
	for denom, amt := range fx.SynthSupply {
		a, aerr := common.NewAsset(denom)
		c.Assert(aerr, IsNil)
		sc := common.NewCoin(a, amt)
		c.Assert(k.MintToModule(ctx, ModuleName, sc), IsNil)
		c.Assert(k.SendFromModuleToAccount(ctx, ModuleName, filler, common.NewCoins(sc)), IsNil)
	}
	supply := k.GetTotalSupply(ctx, common.BaseNative)
	c.Assert(supply.Equal(fx.SupplyCacao), Equals, true, Commentf("seeded supply %s", supply))
	return ctx, mgr, pre, samples
}

// v133RunAndCheck runs the mainnet v133 migration through the real store
// dispatcher and checks every pin, untouched pools, ARB.LINK removal, S9,
// the attacker burn, the supply identity/bound, the ILP-basis scaling and
// the minimum bond.
func v133RunAndCheck(c *C, fx v133HaltFixture, stagedCycles uint64) {
	ctx, mgr, pre, samples := v133Seed(c, fx, stagedCycles)
	k := mgr.Keeper()
	supplyBefore := k.GetTotalSupply(ctx, common.BaseNative)
	asgardBefore := k.GetRuneBalanceOfModule(ctx, AsgardName)

	// Expected supply, derived independently of the migration:
	// before + GAP + K − Y − (pool cut burn), with GAP = Σ(bc+pend) − asgard.
	sum := cosmos.ZeroUint()
	for _, name := range v133Pools {
		p := pre[name]
		sum = sum.Add(p.BalanceCacao).Add(p.PendingInboundCacao)
	}
	gap := sum.Sub(asgardBefore)
	kMakeGood := cosmos.ZeroUint()
	for _, lp := range fx.LinkLPs {
		if lp.CacaoAddress.String() == fx.HonestLPAddr {
			kMakeGood = lp.CacaoDepositValue
		}
	}
	burn := cosmos.NewUint(V133Burn30MBase + V133UnmodelledBurnBase)
	expectedSupply := supplyBefore.Add(gap).Add(kMakeGood).Sub(fx.AttackerCacao).Sub(burn)

	k.SetStoreVersion(ctx, 132)
	ctx = ctx.WithEventManager(cosmos.NewEventManager())
	c.Assert(newStoreMgr(mgr).Iterator(ctx), IsNil)
	c.Assert(k.GetStoreVersion(ctx), Equals, int64(133))

	// Indexer events for the seized positions, in fixed order: one withdraw
	// per removed ARB.LINK LP (attacker, then honest LP), then one
	// trade_account_withdraw per attacker trade account (params order).
	var withdrawFrom, tradeAssets []string
	for _, e := range ctx.EventManager().Events() {
		attrs := map[string]string{}
		for _, a := range e.Attributes {
			attrs[string(a.Key)] = string(a.Value)
		}
		switch e.Type {
		case types.WithdrawEventType:
			if attrs["pool"] == v133ARBLinkAsset {
				withdrawFrom = append(withdrawFrom, attrs["from"])
				// K is paid from the mint, not the pool: no double count.
				c.Check(attrs["emit_cacao"], Equals, "0")
				c.Check(attrs["emit_asset"], Equals, "0")
			}
		case types.TradeAccountWithdrawEventType:
			tradeAssets = append(tradeAssets, attrs["asset"])
		}
	}
	lpFrom := []string{}
	for _, lp := range fx.LinkLPs {
		if lp.CacaoAddress.String() == fx.AttackerAddr {
			lpFrom = append([]string{lp.GetAddress().String()}, lpFrom...)
		} else {
			lpFrom = append(lpFrom, lp.GetAddress().String())
		}
	}
	c.Check(withdrawFrom, DeepEquals, lpFrom)
	wantTrade := []string{}
	for _, ta := range fx.TradeAccounts {
		wantTrade = append(wantTrade, ta.Asset.String())
	}
	c.Check(tradeAssets, DeepEquals, wantTrade)

	cuts := v133AllPoolCuts()
	cut := map[string]V133PoolCut{}
	removedUSD := uint64(0)
	for _, ct := range cuts {
		cut[ct.Asset] = ct
		removedUSD += ct.RemovedUSDMicro
		a, aerr := common.NewAsset(ct.Asset)
		c.Assert(aerr, IsNil)
		c.Check(pre[ct.Asset].Status, Equals, PoolAvailable, Commentf("cut pool %s must be Available", ct.Asset))
		p, perr := k.GetPool(ctx, a)
		c.Assert(perr, IsNil)
		c.Check(p.BalanceCacao.Uint64(), Equals, ct.FinalCacaoBase, Commentf("pool %s cacao", ct.Asset))
		c.Check(p.BalanceAsset.Uint64(), Equals, ct.HaltBA-ct.AssetSubBase, Commentf("pool %s asset", ct.Asset))
		// No per-pool ILP keys: their "." fails MsgMimir validation.
		ilp, _ := k.GetMimir(ctx, "ILP-DISABLED-"+a.String())
		c.Check(ilp, Equals, int64(-1), Commentf("unexpected ILP-DISABLED %s", ct.Asset))
	}
	c.Assert(removedUSD < 1_100_000_000_000, Equals, true)

	// ILP stays on: no ILP mimir is written.
	fpl, ferr := k.GetMimir(ctx, constants.FullImpLossProtectionBlocks.String())
	c.Assert(ferr, IsNil)
	c.Check(fpl, Equals, int64(-1))

	// S5d: every LP record's deposit values (the ILP basis) keep 70%,
	// rounded down, in cut and untouched pools alike.
	for _, want := range samples {
		got, gerr := k.GetLiquidityProvider(ctx, want.Asset, want.CacaoAddress)
		c.Assert(gerr, IsNil)
		c.Check(got.CacaoDepositValue.Equal(want.CacaoDepositValue.MulUint64(7).QuoUint64(10)), Equals, true, Commentf("%s cacao DV %s", want.Asset, got.CacaoDepositValue))
		c.Check(got.AssetDepositValue.Equal(want.AssetDepositValue.MulUint64(7).QuoUint64(10)), Equals, true, Commentf("%s asset DV %s", want.Asset, got.AssetDepositValue))
		c.Check(got.Units.Equal(want.Units), Equals, true)
	}

	// Minimum bond lowered to 200k CACAO via a MsgMimir-valid key.
	mbKey := constants.MinimumBondInCacao.String()
	c.Check(mimirValidKeyV109(mbKey) && len(mbKey) <= 64, Equals, true)
	mb, merr := k.GetMimir(ctx, mbKey)
	c.Assert(merr, IsNil)
	c.Check(mb, Equals, int64(2_000_000_000_000_000))

	for _, name := range v133Pools {
		if _, ok := cut[name]; ok {
			continue
		}
		a, _ := common.NewAsset(name)
		p, perr := k.GetPool(ctx, a)
		c.Assert(perr, IsNil)
		c.Check(p.BalanceCacao.Equal(pre[name].BalanceCacao), Equals, true, Commentf("untouched %s cacao", name))
		c.Check(p.BalanceAsset.Equal(pre[name].BalanceAsset), Equals, true, Commentf("untouched %s asset", name))
	}

	linkAsset, _ := common.NewAsset(v133ARBLinkAsset)
	linkPool, _ := k.GetPool(ctx, linkAsset)
	c.Check(linkPool.IsEmpty(), Equals, true)

	after := cosmos.ZeroUint()
	for _, name := range v133Pools {
		a, _ := common.NewAsset(name)
		p, _ := k.GetPool(ctx, a)
		after = after.Add(p.BalanceCacao).Add(p.PendingInboundCacao)
	}
	c.Check(k.GetRuneBalanceOfModule(ctx, AsgardName).Equal(after), Equals, true)

	attacker, _ := cosmos.AccAddressFromBech32(fx.AttackerAddr)
	c.Check(k.GetBalance(ctx, attacker).AmountOf(common.BaseNative.Native()).IsZero(), Equals, true)
	supplyAfter := k.GetTotalSupply(ctx, common.BaseNative)
	c.Check(supplyAfter.Equal(expectedSupply), Equals, true, Commentf("supply %s want %s", supplyAfter, expectedSupply))
	c.Check(supplyAfter.LTE(cosmos.NewUint(v133SupplyAfterBound)), Equals, true, Commentf("supply %s above bound", supplyAfter))
}

// Halt snapshot (h18,397,864).
func (s *StoreV133Suite) TestMigrateStoreV133MainnetParams(c *C) {
	v133RunAndCheck(c, v133LoadFixture(c, "testdata/v133_halt_fixture.json"), 0)
}

// Current mainnet (h18,603,505): 5 PoolCycles have already charged
// StagedPoolCost to the Staged pools since the halt.
func (s *StoreV133Suite) TestMigrateStoreV133CurrentMainnet(c *C) {
	v133RunAndCheck(c, v133LoadFixture(c, "testdata/v133_current_fixture.json"), 0)
}

// Current mainnet plus 100 further PoolCycles of StagedPoolCost (~300 days):
// the pins must still hold because no Staged pool is in the cut table.
func (s *StoreV133Suite) TestMigrateStoreV133AfterManyPoolCycles(c *C) {
	v133RunAndCheck(c, v133LoadFixture(c, "testdata/v133_current_fixture.json"), 100)
}
