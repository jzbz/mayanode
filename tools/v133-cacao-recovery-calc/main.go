// tools/v133-cacao-recovery-calc — off-chain reproducer for the pinned
// per-pool cuts hard-coded into the v133 CACAO recovery store migration.
//
// USAGE
//
//	go run ./tools/v133-cacao-recovery-calc
//
// The calc script prints the exact per-pool constants the migration
// pins under `v133PinnedCuts` in `x/mayachain/manager_store_chaosnet_v133.go`
// so any change to the pins is audit-trailable to a re-runnable source.
//
// MODEL (Aaluxx, Itz-ratified 2026-09-25)
//
//	old_ratio_i    = preHackCacaoDepth_i / Σ preHackCacaoDepth
//	desired_i      = old_ratio_i × prePauseTVL × (price_pin_i / price_0818_i)
//	share_i        = desired_i / Σ desired
//	L              = curr_asset_usd_ARB.USDT / share_ARB.USDT
//	target_usd_i   = L × share_i
//	remove_usd_i   = max(0, curr_usd_i − target_usd_i)
//	CACAO_after    = Σ halt_bc − 30M
//	retained_usd_i = min(curr_usd_i, target_usd_i)
//	P_ref          = Σ retained_usd / CACAO_after          (one price for every pool)
//	final_cacao_i  = retained_usd_i / P_ref
//	cacao_cut_i    = halt_bc_i − final_cacao_i   (signed: negative = pool gains CACAO)
//	ZEC absorbs only the integer floor residual (a few base units).
//
// Common-price variant (review item 3a, Itz 2026-09-29) replaces the earlier
// equal-value variant that topped up deficit pools from ZEC.
//
// INPUTS (pinned)
//
//	Pre-hack CACAO depths @ h17,977,948  (block right before exploit)
//	Pre-pause asset balances @ h17,978,542 (freeze-check witness, not formula input)
//	Halt-snapshot balances @ h18,397,864 (current)
//	08-18 CoinGecko historic (/coins/{id}/history?date=18-08-2026)
//	Current-price pin at 2026-09-29T18:14:40Z (DefiLlama /prices/current, coingecko ids)
//
// All arithmetic is Fraction-exact via math/big.Rat to keep parity with
// the on-chain integer-rational implementation.
package main

import (
	"fmt"
	"math/big"
	"os"
	"sort"
	"strings"
)

// ─── PINNED INPUTS ──────────────────────────────────────────────────────

const (
	preHackHeight   = 17_977_948              // block before hack at h17,977,949
	prePauseHeight  = 17_978_542              // block before signing froze at 17,978,543
	haltHeight      = 18_397_864              // HaltChainGlobal effective (h18,397,861 + 3)
	burn30MBase     = 300_000_000_000_000_000 // 30,000,000 CACAO × 1e10 (CacaoOne)
	limitingPool    = "ARB.USDT-0XFD086BC7CD5C481DCC9C85EBE478A1C0B69FCBB9"
	pricePinTs      = "2026-09-29T18:14:40Z"
	pricePinSource  = "DefiLlama coins.llama.fi/prices/current (coingecko ids; CoinGecko API rate-limited), fetched 2026-09-29T18:16:27Z"
	histPriceSource = "CoinGecko /coins/{id}/history?date=18-08-2026"

	// LINK ragnarok — halt-height ARB.LINK state.
	linkBCAddBurn = 5_811_886_391_613_141 // ARB.LINK.BalanceCacao at halt (581,188.6392 CACAO)
	linkBAStays   = 117_529_941           // ARB.LINK.BalanceAsset at halt (1.175299 LINK)

	// Removed-asset cap. If Σ removed_usd exceeds this, the script exits
	// non-zero — the migration's own S0 guard will do the same.
	removedUSDCapE6 = 1_100_000_000_000 // $1,100,000.00 × 1e6
)

// pin is one row of the pinned dataset — pool asset key, CoinGecko id,
// halt-snapshot balances, pre-hack CACAO depth.
type pin struct {
	Asset     string
	CGID      string
	HaltBC    int64 // pool.BalanceCacao at halt (base units, 1e10)
	HaltBA    int64 // pool.BalanceAsset at halt (base units, 1e8)
	PreHackBC int64 // pool.BalanceCacao at preHackHeight (base units)
	P0818Num  int64 // 08-18 USD price × 1e6
	PPinNum   int64 // pinned current USD price × 1e6 (see pricePinTs)
}

// 9 modelled pools + all their pinned data. Order matches Itz's ratified set.
var modelled = []pin{
	{
		Asset: "ZEC.ZEC", CGID: "zcash",
		HaltBC: 206_779_402_443_146_258, HaltBA: 264_655_627_636,
		PreHackBC: 155_126_062_928_468_381,
		P0818Num:  513_920_000, PPinNum: 1_414_930_974,
	},
	{
		Asset: "BTC.BTC", CGID: "bitcoin",
		HaltBC: 340_182_559_866_600_510, HaltBA: 1_710_916_393,
		PreHackBC: 171_662_486_563_660_748,
		P0818Num:  64_491_350_000, PPinNum: 83_374_796_580,
	},
	{
		Asset: "ETH.ETH", CGID: "ethereum",
		HaltBC: 126_860_799_250_644_570, HaltBA: 20_092_633_838,
		PreHackBC: 63_829_524_735_233_840,
		P0818Num:  1_912_270_000, PPinNum: 2_682_582_115,
	},
	{
		Asset: "THOR.RUNE", CGID: "thorchain",
		HaltBC: 90_700_541_849_851_088, HaltBA: 74_053_553_403_436,
		PreHackBC: 48_915_559_813_514_848,
		P0818Num:  417_500, PPinNum: 749_514,
	},
	{
		Asset: "ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48", CGID: "usd-coin",
		HaltBC: 39_931_344_476_692_068, HaltBA: 12_288_438_739_292,
		PreHackBC: 20_296_212_536_216_755,
		P0818Num:  999_669, PPinNum: 999_874,
	},
	{
		Asset: "DASH.DASH", CGID: "dash",
		HaltBC: 9_431_188_568_856_263, HaltBA: 172_246_308_312,
		PreHackBC: 6_475_669_295_222_472,
		P0818Num:  30_460_000, PPinNum: 60_794_029,
	},
	{
		Asset: "ARB.ETH", CGID: "ethereum",
		HaltBC: 11_453_788_104_916_883, HaltBA: 1_953_422_450,
		PreHackBC: 5_047_603_134_845_507,
		P0818Num:  1_912_270_000, PPinNum: 2_682_582_115,
	},
	{
		Asset: "ETH.USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7", CGID: "tether",
		HaltBC: 11_148_317_386_476_337, HaltBA: 3_366_275_298_434,
		PreHackBC: 4_616_401_286_026_834,
		P0818Num:  999_246, PPinNum: 999_721,
	},
	{
		Asset: "ARB.USDT-0XFD086BC7CD5C481DCC9C85EBE478A1C0B69FCBB9", CGID: "tether",
		HaltBC: 4_896_589_100_068_726, HaltBA: 1_598_343_432_485,
		PreHackBC: 2_450_197_421_152_244,
		P0818Num:  999_246, PPinNum: 999_721,
	},
}

// ─── UNMODELLED POOLS (econ review item 5a, model owner 2026-09-29) ─────
//
// The 18 pools outside the share model are repriced to the SAME common
// P_ref with CACAO-only cuts: final_cacao_i = asset_usd_i / P_ref when that
// is below the halt BalanceCacao (CACAO-heavy pools). No asset is removed, so
// the $1.1M removed-USD cap is unaffected. Pools already at or above P_ref
// (CACAO-light) are left untouched: reaching P_ref would need a CACAO add or
// an asset removal. Staged pools are never cut (see unpin.Staged). The cut
// CACAO is burned from Asgard in S5b on top of 30M.
//
// Prices: DefiLlama current (coingecko ids) at the 2026-09-29 re-pin.
// ARB.GLD, ARB.LEO, ARB.YUM and MAYA.MAYA have no usable market price; per
// the model owner they are pinned at their pre-hack pool price minus 15%:
// price = 0.85 × (preHackBC/1e10)/(preHackBA/1e8) × CACAO_0818, with
// CACAO_0818 = USDC_0818 × ETH.USDC preHackBA / preHackBC (h17,977,948).
// ARB.TGT (thorwallet) is not on DefiLlama; its CoinGecko /simple/price of
// 2026-09-29 is used (its cut is ~22 CACAO).

// ETH.USDC pre-hack pool (h17,977,948) — anchors CACAO_0818 for the
// pre-hack-priced assets.
const (
	ethUSDCPreHackBC   = 20_296_212_536_216_755
	ethUSDCPreHackBA   = 23_453_448_048_091
	usdc0818Num        = 999_669 // matches modelled ETH.USDC P0818Num
	preHackDiscountNum = 85      // pre-hack price × 85/100
)

type unpin struct {
	Asset  string
	HaltBC int64
	HaltBA int64
	// Exactly one price source: PriceUSD (decimal string) or PreHackBC/BA.
	PriceUSD  string
	PreHackBC int64
	PreHackBA int64
	Source    string
	// Staged pools are never cut: cyclePools charges StagedPoolCost on them
	// every PoolCycle even under HaltChainGlobal, so a pinned HaltBC would
	// drift and trip the S0 pin check (os.Exit(10)) at the upgrade.
	Staged bool
}

var unmodelled = []unpin{
	{Asset: "ADA.ADA", HaltBC: 1_154_681_869_024_100, HaltBA: 3_581_072_903_408, PriceUSD: "0.24297431024385238", Source: "llama cardano 29-09-2026"},
	{Asset: "ARB.ARB-0X912CE59144191C1204E64559FE8253A0E49E6548", HaltBC: 18_162_689_241_646, HaltBA: 100_919_626_810, PriceUSD: "0.2064255226286391", Source: "llama arbitrum 29-09-2026", Staged: true},
	{Asset: "ARB.DAI-0XDA10009CBD5D07DD0CECC66161FC93D7C9000DA1", HaltBC: 7_323_359_696_997, HaltBA: 13_951_014_564, PriceUSD: "1.0000190962706679", Source: "llama dai 29-09-2026", Staged: true},
	{Asset: "ARB.GLD-0XAFD091F140C21770F4E5D53D26B2859AE97555AA", HaltBC: 178_022_602_549_808, HaltBA: 2_446_649_410_153_913, PreHackBC: 178_022_602_549_808, PreHackBA: 2_446_649_410_153_913, Source: "pre-hack pool −15%"},
	{Asset: "ARB.LEO-0X93864D81175095DD93360FFA2A529B8642F76A6E", HaltBC: 75_781_224_326_604, HaltBA: 9_362_955_376_708, PreHackBC: 75_790_224_326_604, PreHackBA: 9_362_955_376_708, Source: "pre-hack pool −15%", Staged: true},
	{Asset: "ARB.PEPE-0X25D887CE7A35172C62FEBFD67A1856F20FAEBB00", HaltBC: 5_298_615_105_645, HaltBA: 1_064_933_995_538_534, PriceUSD: "0.000004233034366196619", Source: "llama pepe 29-09-2026", Staged: true},
	{Asset: "ARB.TGT-0X429FED88F10285E61B12BDF00848315FBDFCC341", HaltBC: 4_564_449_555_090, HaltBA: 621_334_980_448, PriceUSD: "0.00751695", Source: "cg thorwallet simple/price 29-09-2026", Staged: true},
	{Asset: "ARB.USDC-0XAF88D065E77C8CC2239327C5EDB3A432268E5831", HaltBC: 2_059_621_937_659_000, HaltBA: 718_854_587_612, PriceUSD: "0.9998738088784159", Source: "llama usd-coin 29-09-2026"},
	{Asset: "ARB.WBTC-0X2F2A2543B76A4166549F7AAB2E75BEF0AEFC5B0F", HaltBC: 439_800_057_328_584, HaltBA: 2_172_780, PriceUSD: "83308.11603560197", Source: "llama wrapped-bitcoin 29-09-2026"},
	{Asset: "ARB.WSTETH-0X5979D7B546E38E414F7E9822514BE443A4800529", HaltBC: 116_798_442_673_853, HaltBA: 48_581_154, PriceUSD: "3335.7666241241327", Source: "llama wrapped-steth 29-09-2026"},
	{Asset: "ARB.YUM-0X9F41B34F42058A7B74672055A5FAE22C4B113FD1", HaltBC: 3_312_840_886_438_367, HaltBA: 993_789_070_722_943, PreHackBC: 3_312_840_886_438_367, PreHackBA: 993_789_070_722_943, Source: "pre-hack pool −15%"},
	{Asset: "ETH.LLD-0X054C9D4C6F4EA4E14391ADDD1812106C97D05690", HaltBC: 76_144_445_230_280, HaltBA: 135_344_770_123, PriceUSD: "0.20048324176557034", Source: "llama liberland-lld 29-09-2026", Staged: true},
	{Asset: "ETH.MOCA-0X53312F85BBA24C8CB99CFFC13BF82420157230D3", HaltBC: 7_961_867_709_210_676, HaltBA: 11_344_257_302_454, PriceUSD: "0.010530725504386317", Source: "llama mocaverse 29-09-2026"},
	{Asset: "ETH.PEPE-0X6982508145454CE325DDBE47A25D4EC3D2311933", HaltBC: 995_397_780_772, HaltBA: 2_318_933_634_455_253, PriceUSD: "0.000004233034366196619", Source: "llama pepe 29-09-2026", Staged: true},
	{Asset: "ETH.WSTETH-0X7F39C581F595B53C5CB19BD0B3F8DA6C935E2CA0", HaltBC: 438_855_829_375_215, HaltBA: 132_604_355, PriceUSD: "3335.7666241241327", Source: "llama wrapped-steth 29-09-2026"},
	{Asset: "MAYA.MAYA", HaltBC: 1_514_729_910_342_800, HaltBA: 19_069_669, PreHackBC: 864_292_264_266_615, PreHackBA: 33_420_869, Source: "pre-hack pool −15%"},
}

// decRat parses a plain decimal string ("0.000004421725") into an exact
// big.Rat via big.Int, avoiding Rat.SetString.
func decRat(s string) (*big.Rat, error) {
	whole, frac, _ := strings.Cut(s, ".")
	n, ok := new(big.Int).SetString(whole+frac, 10)
	if !ok || strings.ContainsAny(whole+frac, "+-eE") {
		return nil, fmt.Errorf("not a plain decimal")
	}
	den := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(len(frac))), nil)
	return new(big.Rat).SetFrac(n, den), nil
}

const priceDen = 1_000_000 // 1e6 fixed-point denominator for USD prices

// cut is the migration's per-pool output row — hard-coded into
// `v133PinnedCuts` in x/mayachain/manager_store_chaosnet_v133.go.
type cut struct {
	Asset           string
	HaltBC          int64
	HaltBA          int64
	CacaoAdd        *big.Int // pool.BalanceCacao += this (negative-cut pools)
	CacaoSub        *big.Int // pool.BalanceCacao −= this (positive-cut pools)
	AssetSub        *big.Int // pool.BalanceAsset −= this (asset-heavy pools)
	ShareMicro      int64    // share × 1e6 (for logging only, not authoritative)
	FinalCacao      *big.Int
	RemovedUSDMicro int64 // removed_usd × 1e6 (for the < $1.1M assertion)
	LocalPriceMicro int64 // post-migration implied CACAO USD × 1e6 (for report)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	// share_i = (preHackBC_i × ppin_i / p0818_i) / Σ (preHackBC_j × ppin_j / p0818_j)
	// Represented as Fraction (math/big.Rat) for exactness.
	desired := make(map[string]*big.Rat, len(modelled))
	totDesired := new(big.Rat)
	for _, p := range modelled {
		// preHackBC × (P_pin / P0818) = preHackBC × PPinNum × P0818Den / (P_pinDen × P0818Num)
		// Both dens equal priceDen (1e6), cancel out.
		num := new(big.Int).Mul(big.NewInt(p.PreHackBC), big.NewInt(p.PPinNum))
		den := big.NewInt(p.P0818Num)
		d := new(big.Rat).SetFrac(num, den)
		desired[p.Asset] = d
		totDesired.Add(totDesired, d)
	}
	share := make(map[string]*big.Rat, len(modelled))
	for a, d := range desired {
		share[a] = new(big.Rat).Quo(d, totDesired)
	}

	// curr_usd_i = (haltBA / 1e8) × ppin_i
	// L = curr_usd_LIM / share_LIM
	currUSD := make(map[string]*big.Rat, len(modelled))
	for _, p := range modelled {
		// haltBA × PPinNum / (1e8 × priceDen)
		num := new(big.Int).Mul(big.NewInt(p.HaltBA), big.NewInt(p.PPinNum))
		den := big.NewInt(100_000_000 * priceDen)
		currUSD[p.Asset] = new(big.Rat).SetFrac(num, den)
	}
	L := new(big.Rat).Quo(currUSD[limitingPool], share[limitingPool])

	// target_usd_i = L × share_i
	// remove_usd_i = max(0, curr_usd_i − target_usd_i)
	target := make(map[string]*big.Rat, len(modelled))
	remove := make(map[string]*big.Rat, len(modelled))
	shortfall := make(map[string]*big.Rat, len(modelled))
	for _, p := range modelled {
		t := new(big.Rat).Mul(L, share[p.Asset])
		target[p.Asset] = t
		delta := new(big.Rat).Sub(currUSD[p.Asset], t)
		if delta.Sign() > 0 {
			remove[p.Asset] = delta
			shortfall[p.Asset] = new(big.Rat)
		} else {
			remove[p.Asset] = new(big.Rat)
			shortfall[p.Asset] = new(big.Rat).Neg(delta)
		}
	}

	// CACAO_after = Σ halt_bc − 30M
	haltSum := new(big.Int)
	for _, p := range modelled {
		haltSum.Add(haltSum, big.NewInt(p.HaltBC))
	}
	cacaoAfter := new(big.Int).Sub(haltSum, big.NewInt(burn30MBase))

	// Common-price model (Itz 2026-09-29, review item 3a): every modelled pool
	// keeps retained_usd_i = min(curr_usd_i, target_usd_i) of asset and gets
	// CACAO sized so all pools price CACAO at one P_ref:
	//   P_ref         = Σ retained_usd / (CACAO_after / 1e10)
	//   final_cacao_i = retained_usd_i / P_ref = retained_usd_i × CACAO_after / Σ retained_usd
	retained := make(map[string]*big.Rat, len(modelled))
	totRetained := new(big.Rat)
	for _, p := range modelled {
		r := new(big.Rat).Sub(currUSD[p.Asset], remove[p.Asset])
		retained[p.Asset] = r
		totRetained.Add(totRetained, r)
	}
	pRef := new(big.Rat).Quo(totRetained, new(big.Rat).SetFrac(cacaoAfter, big.NewInt(10_000_000_000)))

	final := make(map[string]*big.Int, len(modelled))
	for _, p := range modelled {
		r := new(big.Rat).Quo(retained[p.Asset], totRetained)
		r.Mul(r, new(big.Rat).SetInt(cacaoAfter))
		final[p.Asset] = new(big.Int).Quo(r.Num(), r.Denom())
	}

	// cacao_cut_i = halt_bc_i − final_cacao_i (signed)
	cutMap := make(map[string]*big.Int, len(modelled))
	cutSum := new(big.Int)
	for _, p := range modelled {
		c := new(big.Int).Sub(big.NewInt(p.HaltBC), final[p.Asset])
		cutMap[p.Asset] = c
		cutSum.Add(cutSum, c)
	}
	// ZEC absorbs the integer floor residual (a few base units) so Σ cut = 30M base exact
	residual := new(big.Int).Sub(big.NewInt(burn30MBase), cutSum)
	zecCut := cutMap["ZEC.ZEC"]
	zecCut.Add(zecCut, residual)
	final["ZEC.ZEC"].Sub(final["ZEC.ZEC"], residual)
	// re-sum for the assert
	cutSum = new(big.Int)
	for _, p := range modelled {
		cutSum.Add(cutSum, cutMap[p.Asset])
	}
	if cutSum.Cmp(big.NewInt(burn30MBase)) != 0 {
		return fmt.Errorf("Σ cacao_cut %s != 30M base %d", cutSum, burn30MBase)
	}

	// removed_asset_base_i = removed_usd_i × 1e8 / ppin_i (round down)
	assetSub := make(map[string]*big.Int, len(modelled))
	removedUSDMicro := make(map[string]int64, len(modelled))
	totalRemovedUSDMicro := int64(0)
	for _, p := range modelled {
		// asset units = remove_usd / ppin = remove_usd × priceDen / ppinNum
		// base units = asset units × 1e8
		if remove[p.Asset].Sign() == 0 {
			assetSub[p.Asset] = new(big.Int)
			continue
		}
		r := new(big.Rat).Mul(remove[p.Asset], new(big.Rat).SetFrac64(priceDen, p.PPinNum))
		r.Mul(r, new(big.Rat).SetInt64(100_000_000))
		assetSub[p.Asset] = new(big.Int).Quo(r.Num(), r.Denom())

		// removed_usd × 1e6 for the cap assert
		usdMicro := new(big.Rat).Mul(remove[p.Asset], new(big.Rat).SetInt64(1_000_000))
		removedUSDMicro[p.Asset] = new(big.Int).Quo(usdMicro.Num(), usdMicro.Denom()).Int64()
		totalRemovedUSDMicro += removedUSDMicro[p.Asset]
	}
	if totalRemovedUSDMicro >= removedUSDCapE6 {
		return fmt.Errorf("Σ removed_usd = $%d.%06d ≥ cap $1,100,000.00",
			totalRemovedUSDMicro/1_000_000, totalRemovedUSDMicro%1_000_000)
	}

	// ─── unmodelled CACAO-only cuts at the common P_ref ────────────────
	cacao0818 := new(big.Rat).SetFrac(
		new(big.Int).Mul(big.NewInt(usdc0818Num), new(big.Int).Mul(big.NewInt(ethUSDCPreHackBA), big.NewInt(100))),
		new(big.Int).Mul(big.NewInt(priceDen), big.NewInt(ethUSDCPreHackBC)),
	)
	disc := big.NewRat(preHackDiscountNum, 100)
	type ucut struct {
		Asset                 string
		HaltBC, HaltBA        int64
		Sub, Final            *big.Int
		PriceUSD, ImpliedHalt *big.Rat
		Source                string
	}
	ucuts := []ucut{}
	unmodelledBurn := new(big.Int)
	for _, u := range unmodelled {
		var price *big.Rat
		if u.PriceUSD != "" {
			var err error
			price, err = decRat(u.PriceUSD)
			if err != nil {
				return fmt.Errorf("bad price %q for %s: %w", u.PriceUSD, u.Asset, err)
			}
		} else {
			// (preHackBC/1e10)/(preHackBA/1e8) = preHackBC / (preHackBA × 100)
			price = new(big.Rat).SetFrac(big.NewInt(u.PreHackBC), new(big.Int).Mul(big.NewInt(u.PreHackBA), big.NewInt(100)))
			price.Mul(price, cacao0818)
			price.Mul(price, disc)
		}
		assetUSD := new(big.Rat).Mul(new(big.Rat).SetFrac(big.NewInt(u.HaltBA), big.NewInt(100_000_000)), price)
		// target base = assetUSD / pRef × 1e10 (floor)
		t := new(big.Rat).Quo(assetUSD, pRef)
		t.Mul(t, new(big.Rat).SetInt64(10_000_000_000))
		target := new(big.Int).Quo(t.Num(), t.Denom())
		implied := new(big.Rat).Quo(assetUSD, new(big.Rat).SetFrac(big.NewInt(u.HaltBC), big.NewInt(10_000_000_000)))
		c := ucut{Asset: u.Asset, HaltBC: u.HaltBC, HaltBA: u.HaltBA, PriceUSD: price, ImpliedHalt: implied, Source: u.Source, Sub: new(big.Int), Final: big.NewInt(u.HaltBC)}
		if !u.Staged && target.Cmp(big.NewInt(u.HaltBC)) < 0 {
			c.Sub = new(big.Int).Sub(big.NewInt(u.HaltBC), target)
			c.Final = target
			unmodelledBurn.Add(unmodelledBurn, c.Sub)
		}
		ucuts = append(ucuts, c)
	}

	// Build the cut table for output. Split cacao cut into Add/Sub.
	cuts := make([]cut, 0, len(modelled))
	for _, p := range modelled {
		c := cut{
			Asset:  p.Asset,
			HaltBC: p.HaltBC, HaltBA: p.HaltBA,
			CacaoAdd:        new(big.Int),
			CacaoSub:        new(big.Int),
			AssetSub:        assetSub[p.Asset],
			FinalCacao:      final[p.Asset],
			RemovedUSDMicro: removedUSDMicro[p.Asset],
		}
		if cutMap[p.Asset].Sign() < 0 {
			c.CacaoAdd.Neg(cutMap[p.Asset])
		} else {
			c.CacaoSub.Set(cutMap[p.Asset])
		}
		// share × 1e6 (best-effort int display)
		s := new(big.Rat).Mul(share[p.Asset], new(big.Rat).SetInt64(1_000_000))
		c.ShareMicro = new(big.Int).Quo(s.Num(), s.Denom()).Int64()
		// local price after migration (USD × 1e6) = ppin × (haltBA − assetSub) / final_cacao × 1e10
		newBA := new(big.Int).Sub(big.NewInt(p.HaltBA), assetSub[p.Asset])
		lp := new(big.Rat).SetFrac(
			new(big.Int).Mul(newBA, big.NewInt(p.PPinNum)),
			new(big.Int).Mul(final[p.Asset], big.NewInt(priceDen)),
		)
		lp.Mul(lp, new(big.Rat).SetInt64(10_000_000_000))
		lp.Mul(lp, new(big.Rat).SetInt64(1_000_000))
		c.LocalPriceMicro = new(big.Int).Quo(lp.Num(), lp.Denom()).Int64()
		cuts = append(cuts, c)
	}
	sort.Slice(cuts, func(i, j int) bool { return cuts[i].Asset < cuts[j].Asset })

	// ─── OUTPUT ─────────────────────────────────────────────────────
	fmt.Println("# v133 CACAO recovery — pinned per-pool cuts")
	fmt.Println("# Regenerated via: go run ./tools/v133-cacao-recovery-calc")
	fmt.Printf("# Prices pin ts:  %s  (%s)\n", pricePinTs, pricePinSource)
	fmt.Printf("# Historic (08-18) src: %s (fetched at price pin)\n", histPriceSource)
	fmt.Printf("# preHack height:  %d\n", preHackHeight)
	fmt.Printf("# prePause height: %d (freeze witness)\n", prePauseHeight)
	fmt.Printf("# halt height:     %d\n", haltHeight)
	fmt.Printf("# Σ CACAO burned from Asgard: 30,000,000 CACAO (base %d)\n", burn30MBase)
	fmt.Printf("# LINK_BC_ADD_BURN: %d base (%.4f CACAO)\n", linkBCAddBurn, float64(linkBCAddBurn)/1e10)
	fmt.Printf("# LINK_BA_STAYS:    %d base (%.6f LINK)\n", linkBAStays, float64(linkBAStays)/1e8)

	// Aggregate reporting
	pRefFloat, _ := pRef.Float64()
	lFloat, _ := L.Float64()
	fmt.Printf("# L (limiting):   $%.4f\n", lFloat)
	fmt.Printf("# P_ref:          $%.6f / CACAO\n", pRefFloat)
	fmt.Printf("# Σ removed USD:  $%d.%06d  (cap $1,100,000.00)\n",
		totalRemovedUSDMicro/1_000_000, totalRemovedUSDMicro%1_000_000)
	fmt.Println()

	fmt.Println("# Per-pool table (Go literal form for x/mayachain/v133_pinned_cuts.go):")
	fmt.Println("var v133PinnedCuts = []v133PoolCut{")
	for _, c := range cuts {
		fmt.Printf("\t{\n\t\tAsset:            %q,\n\t\tHaltBC:           %d,\n\t\tHaltBA:           %d,\n\t\tCacaoAddBase:     %s,\n\t\tCacaoSubBase:     %s,\n\t\tAssetSubBase:     %s,\n\t\tFinalCacaoBase:   %s,\n\t\tRemovedUSDMicro:  %d,\n\t},\n",
			c.Asset, c.HaltBC, c.HaltBA, c.CacaoAdd, c.CacaoSub, c.AssetSub, c.FinalCacao, c.RemovedUSDMicro)
	}
	fmt.Println("}")
	fmt.Println()

	// Human-readable table for cross-check with runbook / Bitol
	fmt.Println("# Human-readable (all base units unless noted):")
	fmt.Printf("%-45s %10s %20s %20s %15s %20s\n",
		"pool", "share‰", "cacaoAdd", "cacaoSub", "assetSub", "final_cacao")
	for _, c := range cuts {
		fmt.Printf("%-45s %10d %20s %20s %15s %20s\n",
			c.Asset, c.ShareMicro, c.CacaoAdd.String(), c.CacaoSub.String(),
			c.AssetSub.String(), c.FinalCacao.String())
	}

	// Cross-check: Σ cut = 30M
	fmt.Printf("\n# Σ cacao_cut (Σ(Sub) − Σ(Add)) = %s base\n", cutSum)
	fmt.Printf("# Expected                       = %d base (30M CACAO exact)\n", burn30MBase)

	// Unmodelled CACAO-only cuts (item 5a).
	fmt.Println()
	fmt.Println("# Unmodelled pools — CACAO-only cuts to the common P_ref (item 5a)")
	fmt.Printf("# CACAO_0818 (ETH.USDC pre-hack anchor): $%s\n", cacao0818.FloatString(8))
	fmt.Println("var V133UnmodelledCuts = []V133PoolCut{")
	for _, c := range ucuts {
		if c.Sub.Sign() == 0 {
			continue
		}
		fmt.Printf("\t{\n\t\tAsset:          %q,\n\t\tHaltBC:         %d,\n\t\tHaltBA:         %d,\n\t\tCacaoSubBase:   %s,\n\t\tFinalCacaoBase: %s,\n\t},\n",
			c.Asset, c.HaltBC, c.HaltBA, c.Sub, c.Final)
	}
	fmt.Println("}")
	fmt.Printf("const V133UnmodelledBurnBase = uint64(%s)\n\n", unmodelledBurn)
	fmt.Printf("%-52s %22s %12s %14s %20s %20s  %s\n", "pool", "price_usd", "px_halt", "px_after", "cacao_sub", "final_cacao", "source")
	for _, c := range ucuts {
		after := new(big.Rat).Quo(new(big.Rat).Mul(new(big.Rat).SetFrac(big.NewInt(c.HaltBA), big.NewInt(100_000_000)), c.PriceUSD), new(big.Rat).SetFrac(c.Final, big.NewInt(10_000_000_000)))
		fmt.Printf("%-52s %22s %12s %14s %20s %20s  %s\n", c.Asset, c.PriceUSD.FloatString(12), c.ImpliedHalt.FloatString(6), after.FloatString(8), c.Sub, c.Final, c.Source)
	}
	fmt.Printf("\n# Σ unmodelled cacao_sub = %s base (%s CACAO)\n", unmodelledBurn, new(big.Rat).SetFrac(unmodelledBurn, big.NewInt(10_000_000_000)).FloatString(4))
	total := new(big.Int).Add(big.NewInt(burn30MBase), unmodelledBurn)
	fmt.Printf("# Σ total pool CACAO burn (30M + unmodelled) = %s base\n", total)

	return nil
}
