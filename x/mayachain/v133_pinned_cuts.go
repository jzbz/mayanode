package mayachain

// v133_pinned_cuts.go — pinned per-pool cut table for the CACAO recovery
// store migration (v133). Aaluxx's share-model, Itz-ratified 2026-09-25.
//
// Regenerate via: `go run ./tools/v133-cacao-recovery-calc`
//
// Prices pin ts:  2026-09-29T18:14:40Z (DefiLlama /prices/current, coingecko ids;
//                 re-pinned 2026-09-29, CoinGecko API was rate-limited)
// Historic src:  CoinGecko /coins/{id}/history?date=18-08-2026 (fetched at pin)
// preHack height: 17977948 (pre-attack CACAO depths)
// prePause height: 17978542 (freeze witness)
// halt height:    18397864 (snapshot balances)
//
// Model summary (common-price variant, Itz 2026-09-29, econ review item 3a):
// target_usd_i = L × share_i, where share_i is the pre-hack CACAO depth ×
// (P_pin / P_0818) weight and L is set by ARB.USDT. Each modelled pool keeps
// retained_usd_i = min(curr_usd_i, target_usd_i) of asset (asset above target
// is removed), and its CACAO is sized to retained_usd_i / P_ref with
// P_ref = Σ retained_usd / CACAO_after, so ALL modelled pools price CACAO at
// the same P_ref after S5. ZEC ends above its halt BalanceCacao because of its
// share uplift (ZEC price ratio 2.75x); it also absorbs the integer floor
// residual, which is only a few base units. ARB.LINK is separately ragnaroked
// — its CACAO burned entirely, pool removed, asset stays in vault as
// over-solvency (swept via !857's oversolvency sweeper post-unhalt;
// Itz 2026-09-26 — no per-chain treasury addresses for this migration).
//
// UNITS: all "Base" fields are unsigned base units.
//   pool.BalanceCacao is 1e10-precision (CacaoOne) — Maya uses 10 decimals.
//   pool.BalanceAsset uses the asset's on-chain precision (typically 1e8).
//
// Off-chain math bounds (asserted by the calc script; documented here so a
// future reviewer sees them without needing to re-derive):
//   Σ CacaoSubBase − Σ CacaoAddBase == V133Burn30MBase (30M CACAO exact)
//   Σ RemovedUSDMicro <  $1,100,000 × 1e6 (i.e. Σ removed asset USD < $1.1M)
//   L (ARB.USDT) = $5,695,484.60
//   P_ref        = $0.103510 / CACAO (common to all repriced pools)
//   Σ removed USD = $990,976.85

// V133PoolCut is one row of the pinned per-pool cut table. Regenerate via
// `go run ./tools/v133-cacao-recovery-calc`.
type V133PoolCut struct {
	Asset string

	// HaltBC / HaltBA are the halt-snapshot BalanceCacao / BalanceAsset. S0
	// asserts pool.BalanceCacao == HaltBC and pool.BalanceAsset == HaltBA and
	// fails hard on any drift — the pins are snapshot-locked and a drift
	// means we are not at the expected halt state.
	HaltBC uint64
	HaltBA uint64

	// CacaoAddBase is added to pool.BalanceCacao at S5 (ZEC only under this
	// pin — its share uplift, not a rounding residual). CacaoSubBase is
	// subtracted from it. Exactly one of the two is nonzero per pool (or both zero — no pool in the modelled set is a
	// no-op).
	CacaoAddBase uint64
	CacaoSubBase uint64

	// AssetSubBase is subtracted from pool.BalanceAsset at S5 (asset-heavy
	// pools only). The asset stays in the Asgard vault as over-solvency
	// (swept via !857 post-unhalt; Itz 2026-09-26 ruled no per-chain
	// treasury addresses — ScheduleAssetOutbounds LOCKED FALSE).
	AssetSubBase uint64

	// FinalCacaoBase is pool.BalanceCacao after the Add/Sub. S5 asserts the
	// arithmetic result equals this exactly (belt-and-braces).
	FinalCacaoBase uint64

	// RemovedUSDMicro is the removed asset side's USD × 1e6, retained for
	// the < $1.1M invariant audit. Not used at runtime.
	RemovedUSDMicro uint64
}

// V133PinnedCuts is the pinned per-pool cut table (Aaluxx model, Itz
// ratified 2026-09-25). Regenerated via `go run ./tools/v133-cacao-recovery-calc`.
//
// Σ CacaoSubBase − Σ CacaoAddBase == V133Burn30MBase for this modelled
// table. S0 asserts the combined modelled + unmodelled table
// (v133AllPoolCuts) against V133Burn30MBase + V133UnmodelledBurnBase.
var V133PinnedCuts = []V133PoolCut{
	{
		Asset:           "ARB.ETH",
		HaltBC:          11453788104916883,
		HaltBA:          1953422450,
		CacaoAddBase:    0,
		CacaoSubBase:    6994663708477448,
		AssetSubBase:    232832307,
		FinalCacaoBase:  4459124396439435,
		RemovedUSDMicro: 6245917832,
	},
	{
		Asset:           "ARB.USDT-0XFD086BC7CD5C481DCC9C85EBE478A1C0B69FCBB9",
		HaltBC:          4896589100068726,
		HaltBA:          1598343432485,
		CacaoAddBase:    0,
		CacaoSubBase:    3352870814060501,
		AssetSubBase:    0,
		FinalCacaoBase:  1543718286008225,
		RemovedUSDMicro: 0,
	},
	{
		Asset:           "BTC.BTC",
		HaltBC:          340182559866600510,
		HaltBA:          1710916393,
		CacaoAddBase:    0,
		CacaoSubBase:    202371933205826376,
		AssetSubBase:    0,
		FinalCacaoBase:  137810626660774134,
		RemovedUSDMicro: 0,
	},
	{
		Asset:           "DASH.DASH",
		HaltBC:          9431188568856263,
		HaltBA:          172246308312,
		CacaoAddBase:    0,
		CacaoSubBase:    1292090849295012,
		AssetSubBase:    33667697425,
		FinalCacaoBase:  8139097719561251,
		RemovedUSDMicro: 20467949736,
	},
	{
		Asset:           "ETH.ETH",
		HaltBC:          126860799250644570,
		HaltBA:          20092633838,
		CacaoAddBase:    0,
		CacaoSubBase:    74788227457132351,
		AssetSubBase:    0,
		FinalCacaoBase:  52072571793512219,
		RemovedUSDMicro: 0,
	},
	{
		Asset:           "ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48",
		HaltBC:          39931344476692068,
		HaltBA:          12288438739292,
		CacaoAddBase:    0,
		CacaoSubBase:    28061060277736235,
		AssetSubBase:    0,
		FinalCacaoBase:  11870284198955833,
		RemovedUSDMicro: 0,
	},
	{
		Asset:           "ETH.USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7",
		HaltBC:          11148317386476337,
		HaltBA:          3366275298434,
		CacaoAddBase:    0,
		CacaoSubBase:    8239807639763683,
		AssetSubBase:    354846662709,
		FinalCacaoBase:  2908509746712654,
		RemovedUSDMicro: 3547476604,
	},
	{
		Asset:           "THOR.RUNE",
		HaltBC:          90700541849851088,
		HaltBA:          74053553403436,
		CacaoAddBase:    0,
		CacaoSubBase:    37078322513000981,
		AssetSubBase:    0,
		FinalCacaoBase:  53622219336850107,
		RemovedUSDMicro: 0,
	},
	{
		Asset:           "ZEC.ZEC",
		HaltBC:          206779402443146258,
		HaltBA:          264655627636,
		CacaoAddBase:    62178976465292587,
		CacaoSubBase:    0,
		AssetSubBase:    67898401196,
		FinalCacaoBase:  268958378908438845,
		RemovedUSDMicro: 960715509379,
	},
}

// V133Burn30MBase is the total physical CACAO burn from AsgardName in S5b:
// 30M CACAO × 1e10 CacaoOne. Does NOT include LINK_BC_ADD_BURN (that's
// tracked separately for S9 supply-identity clarity).
const V133Burn30MBase = uint64(300_000_000_000_000_000)

// V133LinkBCBurn is ARB.LINK's halt-snapshot BalanceCacao — burned entirely
// in S4 in addition to the 30M V133Burn30MBase, alongside pool removal.
// LINK asset (V133LinkBAStays) stays in Asgard as over-solvency, swept
// via !857's oversolvency sweeper post-unhalt (Itz 2026-09-26 final).
const V133LinkBCBurn = uint64(5_811_886_391_613_141)

// V133LinkBAStays is ARB.LINK's halt-snapshot BalanceAsset — unaffected by
// the ragnarok on the CACAO side; asset stays in Asgard's ARB vault as
// over-solvency (!857 sweeper target post-unhalt; Itz 2026-09-26 final —
// ScheduleAssetOutbounds LOCKED FALSE, no per-chain treasury addresses).
const V133LinkBAStays = uint64(117_529_941)

// V133UnmodelledCuts reprices the CACAO-heavy pools outside the share model
// to the same common P_ref with CACAO-only cuts (econ review item 5a, model
// owner 2026-09-29): FinalCacaoBase = asset_usd / P_ref. No asset is removed.
// Pools already at or above P_ref are not listed and stay untouched. Staged
// pools are never listed: cyclePools charges them StagedPoolCost every
// PoolCycle even under HaltChainGlobal, so a pinned HaltBC would drift and
// trip the S0 pin check. Prices:
// DefiLlama current (2026-09-29 re-pin); ARB.GLD/ARB.LEO/ARB.YUM/MAYA.MAYA at their
// pre-hack pool price minus 15% (see tools/v133-cacao-recovery-calc). S0
// pin-drift asserts cover these rows exactly like the modelled ones.
var V133UnmodelledCuts = []V133PoolCut{
	{
		Asset:          "ADA.ADA",
		HaltBC:         1154681869024100,
		HaltBA:         3581072903408,
		CacaoSubBase:   314075544613353,
		FinalCacaoBase: 840606324410747,
	},
	{
		Asset:          "ARB.GLD-0XAFD091F140C21770F4E5D53D26B2859AE97555AA",
		HaltBC:         178022602549808,
		HaltBA:         2446649410153913,
		CacaoSubBase:   9149249237890,
		FinalCacaoBase: 168873353311918,
	},
	{
		Asset:          "ARB.USDC-0XAF88D065E77C8CC2239327C5EDB3A432268E5831",
		HaltBC:         2059621937659000,
		HaltBA:         718854587612,
		CacaoSubBase:   1365228874173565,
		FinalCacaoBase: 694393063485435,
	},
	{
		Asset:          "ARB.WBTC-0X2F2A2543B76A4166549F7AAB2E75BEF0AEFC5B0F",
		HaltBC:         439800057328584,
		HaltBA:         2172780,
		CacaoSubBase:   264927282615704,
		FinalCacaoBase: 174872774712880,
	},
	{
		Asset:          "ARB.YUM-0X9F41B34F42058A7B74672055A5FAE22C4B113FD1",
		HaltBC:         3312840886438367,
		HaltBA:         993789070722943,
		CacaoSubBase:   170259318318955,
		FinalCacaoBase: 3142581568119412,
	},
	{
		Asset:          "ETH.MOCA-0X53312F85BBA24C8CB99CFFC13BF82420157230D3",
		HaltBC:         7961867709210676,
		HaltBA:         11344257302454,
		CacaoSubBase:   7846455037793674,
		FinalCacaoBase: 115412671417002,
	},
	{
		Asset:          "ETH.WSTETH-0X7F39C581F595B53C5CB19BD0B3F8DA6C935E2CA0",
		HaltBC:         438855829375215,
		HaltBA:         132604355,
		CacaoSubBase:   11516780324283,
		FinalCacaoBase: 427339049050932,
	},
	{
		Asset:          "MAYA.MAYA",
		HaltBC:         1514729910342800,
		HaltBA:         19069669,
		CacaoSubBase:   1046917192619519,
		FinalCacaoBase: 467812717723281,
	},
}

// V133UnmodelledBurnBase is Σ V133UnmodelledCuts.CacaoSubBase, burned from
// Asgard in S5b on top of V133Burn30MBase.
const V133UnmodelledBurnBase = uint64(11028529279696943)

// v133AllPoolCuts is the full S0/S5 cut table: modelled + unmodelled.
func v133AllPoolCuts() []V133PoolCut {
	out := make([]V133PoolCut, 0, len(V133PinnedCuts)+len(V133UnmodelledCuts))
	out = append(out, V133PinnedCuts...)
	return append(out, V133UnmodelledCuts...)
}

// V133MinimumBondBase is the MinimumBondInRune admin mimir the migration
// sets (S5e): 200,000 CACAO (Itz 2026-09-29). Post-cut, the lowest active
// node bond on mainnet is ~228.6k CACAO, so all 40 active nodes stay
// eligible and 14 of 17 standby nodes remain above the minimum.
const V133MinimumBondBase = int64(200_000 * 10_000_000_000)

// V133DepositValueKeepBps is the share of every LP record's deposit values
// (the ILP basis) kept by S5d: 70% (Itz / model owner 2026-09-29).
const V133DepositValueKeepBps = uint64(7000)
