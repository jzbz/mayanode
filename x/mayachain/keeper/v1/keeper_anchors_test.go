package keeperv1

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	. "gopkg.in/check.v1"
)

type KeeperAnchorsSuite struct{}

var _ = Suite(&KeeperAnchorsSuite{})

func (s *KeeperAnchorsSuite) TestDollarPricingWithCacaoPrecision(c *C) {
	ctx, k := setupKeeperForTest(c)

	// Setup two USD pools with realistic amounts
	// Pool 1: USDC pool with slightly higher CACAO price (5 CACAO : 1.05 USDC ratio)
	// This means 1 CACAO ≈ $0.21, or conversely we need ~4.76 CACAO for $1
	usdcAsset, err := common.NewAsset("ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48")
	c.Assert(err, IsNil)

	usdcPool := NewPool()
	usdcPool.Asset = usdcAsset
	usdcPool.Status = PoolAvailable
	// 500,000 CACAO (in 1e10 base units)
	usdcPool.BalanceCacao = cosmos.NewUint(500_000).MulUint64(common.CacaoOne)
	// 105,000 USDC (in 1e8 base units - MAYAChain stores all assets at 1e8)
	usdcPool.BalanceAsset = cosmos.NewUint(105_000).MulUint64(common.One)
	usdcPool.Decimals = 8
	c.Assert(k.SetPool(ctx, usdcPool), IsNil)

	// Pool 2: USDT pool with slightly lower CACAO price (5 CACAO : 0.95 USDT ratio)
	// This means 1 CACAO ≈ $0.19
	usdtAsset, err := common.NewAsset("ETH.USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7")
	c.Assert(err, IsNil)

	usdtPool := NewPool()
	usdtPool.Asset = usdtAsset
	usdtPool.Status = PoolAvailable
	// 500,000 CACAO (in 1e10 base units)
	usdtPool.BalanceCacao = cosmos.NewUint(500_000).MulUint64(common.CacaoOne)
	// 95,000 USDT (in 1e8 base units)
	usdtPool.BalanceAsset = cosmos.NewUint(95_000).MulUint64(common.One)
	usdtPool.Decimals = 8
	c.Assert(k.SetPool(ctx, usdtPool), IsNil)

	// Test DollarsPerRune - should return median of the two pools
	// Pool 1: 500k CACAO = 105k USDC → 1 CACAO = 0.21 USD → 21000000 in 1e8
	// Pool 2: 500k CACAO = 95k USDC → 1 CACAO = 0.19 USD → 19000000 in 1e8
	// Median: 0.20 USD → 20000000 in 1e8
	dollarsPerRune := k.DollarsPerRune(ctx)
	c.Logf("DollarsPerRune: %s (%.8f USD per CACAO)", dollarsPerRune.String(), float64(dollarsPerRune.Uint64())/1e8)

	// Should be close to $0.20 (20000000 in 1e8 terms)
	// Allow 5% tolerance due to median calculation
	expectedPrice := cosmos.NewUint(20_000_000) // $0.20 in 1e8
	tolerance := cosmos.NewUint(1_000_000)      // $0.01 tolerance
	c.Assert(dollarsPerRune.GTE(expectedPrice.Sub(tolerance)), Equals, true,
		Commentf("DollarsPerRune %s should be >= %s", dollarsPerRune, expectedPrice.Sub(tolerance)))
	c.Assert(dollarsPerRune.LTE(expectedPrice.Add(tolerance)), Equals, true,
		Commentf("DollarsPerRune %s should be <= %s", dollarsPerRune, expectedPrice.Add(tolerance)))

	// Test RunePerDollar - should return inverse
	// If 1 CACAO = $0.20, then 1 USD = 5.0 CACAO
	// In 1e8 terms: 500000000
	runePerDollar := k.RunePerDollar(ctx)
	c.Logf("RunePerDollar: %s (%.8f CACAO per USD)", runePerDollar.String(), float64(runePerDollar.Uint64())/1e8)

	// Calculate expected: (common.One * common.One) / dollarsPerRune
	expectedRunePerDollar := cosmos.NewUint(common.One).Mul(cosmos.NewUint(common.One)).Quo(dollarsPerRune)
	c.Assert(runePerDollar.Equal(expectedRunePerDollar), Equals, true,
		Commentf("RunePerDollar %s should equal calculated %s", runePerDollar, expectedRunePerDollar))

	// Additional verification: at ~$0.20 per CACAO, 1 USD should buy ~5.0 CACAO
	// 5.0 CACAO in 1e8 terms = 500000000
	expectedRunePerDollarApprox := cosmos.NewUint(500_000_000)
	toleranceRune := cosmos.NewUint(25_000_000) // 0.25 CACAO tolerance (5%)
	c.Assert(runePerDollar.GTE(expectedRunePerDollarApprox.Sub(toleranceRune)), Equals, true,
		Commentf("RunePerDollar %s should be >= %s", runePerDollar, expectedRunePerDollarApprox.Sub(toleranceRune)))
	c.Assert(runePerDollar.LTE(expectedRunePerDollarApprox.Add(toleranceRune)), Equals, true,
		Commentf("RunePerDollar %s should be <= %s", runePerDollar, expectedRunePerDollarApprox.Add(toleranceRune)))
}

func (s *KeeperAnchorsSuite) TestNativeTxFeeWithCacaoPrecision(c *C) {
	ctx, k := setupKeeperForTest(c)

	// Setup USD pool: 5 CACAO : 1 USDC ratio
	// This means 1 CACAO = $0.20 exactly
	usdcAsset, err := common.NewAsset("ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48")
	c.Assert(err, IsNil)

	usdcPool := NewPool()
	usdcPool.Asset = usdcAsset
	usdcPool.Status = PoolAvailable
	// 500,000 CACAO (in 1e10 base units)
	usdcPool.BalanceCacao = cosmos.NewUint(500_000).MulUint64(common.CacaoOne)
	// 100,000 USDC (in 1e8 base units)
	usdcPool.BalanceAsset = cosmos.NewUint(100_000).MulUint64(common.One)
	usdcPool.Decimals = 8
	c.Assert(k.SetPool(ctx, usdcPool), IsNil)

	// Set NativeTxFee to 0.2 CACAO
	c.Assert(k.SaveNetworkFee(ctx, common.BASEChain, NetworkFee{
		Chain:              common.BASEChain,
		TransactionSize:    1,
		TransactionFeeRate: 2000000000, // 0.2 CACAO in 1e10 base units
	}), IsNil)

	// Get the native tx fee
	fee := k.GetNativeTxFee(ctx)
	c.Logf("Native TX Fee: %s base units (%.10f CACAO)", fee.String(), float64(fee.Uint64())/float64(common.CacaoOne))

	// Verify it's exactly 0.2 CACAO
	expectedFee := cosmos.NewUint(common.CacaoOne).QuoUint64(5)
	c.Assert(fee.Equal(expectedFee), Equals, true,
		Commentf("Native TX fee %s should equal 0.2 CACAO (%s base units)", fee, expectedFee))

	// Verify the fee is exactly 2000000000 (0.2 * 1e10)
	c.Assert(fee.Uint64(), Equals, uint64(2_000_000_000),
		Commentf("Native TX fee should be exactly 2000000000 base units (0.2 CACAO)"))

	// Verify in USD terms: 0.2 CACAO at $0.20/CACAO = $0.04
	dollarsPerRune := k.DollarsPerRune(ctx)
	c.Logf("DollarsPerRune: %s (%.8f USD per CACAO)", dollarsPerRune.String(), float64(dollarsPerRune.Uint64())/1e8)

	// At 1 CACAO = $0.20, we expect 20000000 in 1e8 terms
	expectedDollarsPerRune := cosmos.NewUint(20_000_000)
	c.Assert(dollarsPerRune.Equal(expectedDollarsPerRune), Equals, true,
		Commentf("DollarsPerRune %s should equal $0.20 (%s in 1e8)", dollarsPerRune, expectedDollarsPerRune))

	// Calculate fee in USD: (fee / CacaoOne) * (dollarsPerRune / 1e8)
	// = (2000000000 / 1e10) * (20000000 / 1e8)
	// = 0.2 * 0.2 = 0.04 USD
	feeInCacao := float64(fee.Uint64()) / float64(common.CacaoOne)
	priceInUSD := float64(dollarsPerRune.Uint64()) / 1e8
	feeInUSD := feeInCacao * priceInUSD
	c.Logf("Fee in USD: $%.4f (%.1f CACAO * $%.2f per CACAO)", feeInUSD, feeInCacao, priceInUSD)

	// Verify fee is approximately $0.04 (use tolerance for floating point comparison)
	c.Assert(feeInUSD > 0.039 && feeInUSD < 0.041, Equals, true,
		Commentf("Fee should be approximately $0.04 USD, got $%.4f", feeInUSD))
}

func (s *KeeperAnchorsSuite) TestAnchorMedianWithCacaoPrecision(c *C) {
	ctx, k := setupKeeperForTest(c)

	// Test that AnchorMedian correctly handles CACAO 1e10 precision
	// Setup pool: 1 CACAO = $1 for simplicity
	usdcAsset, err := common.NewAsset("ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48")
	c.Assert(err, IsNil)

	usdcPool := NewPool()
	usdcPool.Asset = usdcAsset
	usdcPool.Status = PoolAvailable
	// 1,000,000 CACAO (in 1e10 base units)
	usdcPool.BalanceCacao = cosmos.NewUint(1_000_000).MulUint64(common.CacaoOne)
	// 1,000,000 USDC (in 1e8 base units)
	usdcPool.BalanceAsset = cosmos.NewUint(1_000_000).MulUint64(common.One)
	usdcPool.Decimals = 8
	c.Assert(k.SetPool(ctx, usdcPool), IsNil)

	// Call AnchorMedian
	usdAssets := []common.Asset{usdcAsset}
	anchorResult := k.AnchorMedian(ctx, usdAssets)

	c.Logf("AnchorMedian result: %s", anchorResult.String())

	// AnchorMedian should return a value in 1e8 * DollarMulti
	// With 1:1 ratio and DollarMulti = 1e9:
	// Input to RuneValueInAsset: DollarMulti * CacaoOne = 1e9 * 1e10 = 1e19
	// Pool calculation: (BalanceAsset * amt) / BalanceCacao
	// = (1M * 1e8 * 1e19) / (1M * 1e10)
	// = (1e8 * 1e19) / 1e10
	// = 1e17
	// So: 1M * 1e8 * 1e9 = 1e17
	expectedAnchor := cosmos.NewUint(1e17)
	c.Assert(anchorResult.Equal(expectedAnchor), Equals, true,
		Commentf("AnchorMedian %s should equal %s", anchorResult, expectedAnchor))

	// Verify DollarsPerRune is $1.00
	dollarsPerRune := k.DollarsPerRune(ctx)
	expectedPrice := cosmos.NewUint(100_000_000) // $1.00 in 1e8
	c.Assert(dollarsPerRune.Equal(expectedPrice), Equals, true,
		Commentf("DollarsPerRune %s should equal $1.00 (%s)", dollarsPerRune, expectedPrice))
}
