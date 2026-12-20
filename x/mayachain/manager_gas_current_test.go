package mayachain

import (
	"strings"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

type GasManagerTestSuiteVCUR struct{}

var _ = Suite(&GasManagerTestSuiteVCUR{})

type gasManagerTestHelper struct {
	keeper.Keeper
	failGetNetwork bool
	failGetPool    bool
	failSetPool    bool
}

func newGasManagerTestHelper(k keeper.Keeper) *gasManagerTestHelper {
	return &gasManagerTestHelper{
		Keeper: k,
	}
}

func (GasManagerTestSuiteVCUR) TestGasManagerVCUR(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.K
	constAccessor := constants.GetConstantValues(GetCurrentVersion())
	gasMgr := newGasMgrVCUR(constAccessor, k)
	gasEvent := gasMgr.gasEvent
	c.Assert(gasMgr, NotNil)
	gasMgr.BeginBlock(mgr)
	c.Assert(gasEvent != gasMgr.gasEvent, Equals, true)

	pool := NewPool()
	pool.Asset = common.ETHAsset
	c.Assert(k.SetPool(ctx, pool), IsNil)
	pool.Asset = common.BTCAsset
	c.Assert(k.SetPool(ctx, pool), IsNil)

	gasMgr.AddGasAsset(common.EmptyAsset, common.Gas{
		common.NewCoin(common.AETHAsset, cosmos.NewUint(37500)),
		common.NewCoin(common.BTCAsset, cosmos.NewUint(1000)),
	}, true)
	c.Assert(gasMgr.GetGas(), HasLen, 2)
	gasMgr.AddGasAsset(common.EmptyAsset, common.Gas{
		common.NewCoin(common.AETHAsset, cosmos.NewUint(38500)),
		common.NewCoin(common.BTCAsset, cosmos.NewUint(2000)),
	}, true)
	c.Assert(gasMgr.GetGas(), HasLen, 2)
	gasMgr.AddGasAsset(common.EmptyAsset, common.Gas{
		common.NewCoin(common.ETHAsset, cosmos.NewUint(38500)),
	}, true)
	c.Assert(gasMgr.GetGas(), HasLen, 3)
	eventMgr := NewDummyEventMgr()
	gasMgr.EndBlock(ctx, k, eventMgr)
}

func (GasManagerTestSuiteVCUR) TestGetAssetOutboundFee(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	constAccessor := constants.GetConstantValues(GetCurrentVersion())
	gasMgr := newGasMgrVCUR(constAccessor, k)
	gasMgr.BeginBlock(mgr)

	// when there is no network fee available, 0 fee and nil error should be returned
	fee, err := gasMgr.GetAssetOutboundFee(ctx, common.AVAXAsset, true)
	c.Assert(fee.Uint64(), Equals, cosmos.ZeroUint().Uint64())
	c.Assert(err, IsNil)

	// should still return nil error if inRune is false
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.AVAXAsset, false)
	c.Assert(fee.Uint64(), Equals, cosmos.ZeroUint().Uint64())
	c.Assert(err, IsNil)

	// set network fee
	networkFee := NewNetworkFee(common.AVAXChain, 1, 10_000) // 10,000 nAVAX
	c.Assert(k.SaveNetworkFee(ctx, common.AVAXChain, networkFee), IsNil)

	// when there is a network fee available, but no gas asset pool, the fee should still be returned
	pool, _ := k.GetPool(ctx, common.AVAXAsset)
	c.Assert(pool.IsEmpty(), Equals, true)
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.AVAXAsset, false)
	c.Assert(fee.Uint64(), Equals, uint64(1000))
	c.Assert(err, IsNil)

	// conversion to rune requires a pool, so should return 0 and no error
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.AVAXAsset, true)
	c.Assert(fee.Uint64(), Equals, uint64(0))
	c.Assert(err, IsNil)

	// set pool
	c.Assert(k.SetPool(ctx, Pool{
		BalanceCacao: cosmos.NewUint(100 * common.One),
		BalanceAsset: cosmos.NewUint(100 * common.One),
		Asset:        common.AVAXAsset,
		Status:       PoolAvailable,
	}), IsNil)

	// conversion to rune should now work
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.AVAXAsset, true)
	c.Assert(fee.Uint64(), Equals, uint64(1000), Commentf("%d vs %d", fee.Uint64(), uint64(1000)))
	c.Assert(err, IsNil)

	// MAYA native assets (MAYA, AZTEC) - fee is 0
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.MayaNative, false)
	c.Assert(fee.Uint64(), Equals, uint64(0))
	c.Assert(err, IsNil)
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.AztecNative, false)
	c.Assert(fee.Uint64(), Equals, uint64(0))
	c.Assert(err, IsNil)

	// when asset is RUNEAsset it should calc based on fixed 0.02 rune
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.RUNEAsset, false)
	c.Assert(fee.Uint64(), Equals, uint64(2_000_000), Commentf("%d vs %d", fee.Uint64(), uint64(2_000_000)))
	c.Assert(err, IsNil)
	c.Assert(k.SetPool(ctx, Pool{
		BalanceCacao: cosmos.NewUint(10000 * common.One),
		BalanceAsset: cosmos.NewUint(100 * common.One),
		Asset:        common.RUNEAsset,
		Status:       PoolAvailable,
	}), IsNil)
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.RUNEAsset, true)
	c.Assert(fee.Uint64(), Equals, uint64(200_000_000), Commentf("%d vs %d", fee.Uint64(), uint64(200_000_000)))
	c.Assert(err, IsNil)

	// BTC chain
	networkFee = NewNetworkFee(common.BTCChain, 70, 50)
	c.Assert(k.SaveNetworkFee(ctx, common.BTCChain, networkFee), IsNil)

	// No gas pool set, but not needed if no conversion is needed, network fee should be returned
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.BTCAsset, false)
	c.Assert(err, IsNil)
	c.Assert(fee.Uint64(), Equals, uint64(70*50), Commentf("%d vs %d", fee.Uint64(), uint64(70*50)))

	c.Assert(k.SetPool(ctx, Pool{
		BalanceCacao: cosmos.NewUint(100 * common.One),
		BalanceAsset: cosmos.NewUint(100 * common.One),
		Asset:        common.BTCAsset,
		Status:       PoolAvailable,
	}), IsNil)
	fee, _ = gasMgr.GetAssetOutboundFee(ctx, common.BTCAsset, false)
	c.Assert(fee.Uint64(), Equals, uint64(70*50), Commentf("%d vs %d", fee.Uint64(), uint64(70*50)))

	// Synth asset (BTC/BTC)
	sBTC, err := common.NewAsset("BTC/BTC")
	c.Assert(err, IsNil)

	// change the pool balance
	c.Assert(k.SetPool(ctx, Pool{
		BalanceCacao: cosmos.NewUint(500 * common.One),
		BalanceAsset: cosmos.NewUint(100 * common.One),
		Asset:        common.BTCAsset,
		Status:       PoolAvailable,
	}), IsNil)
	synthAssetFee, err := gasMgr.GetAssetOutboundFee(ctx, sBTC, false)
	c.Assert(synthAssetFee.Uint64(), Equals, uint64(0))
	c.Assert(err, IsNil)

	// Trade asset
	tradeAsset, err := common.NewAsset("BTC~BTC")
	c.Assert(err, IsNil)
	tradeAssetFee, err := gasMgr.GetAssetOutboundFee(ctx, tradeAsset, false)
	c.Assert(tradeAssetFee.Uint64(), Equals, uint64(0))
	c.Assert(err, IsNil)

	// A trade asset with inRune true should return the fee in RUNE, not in the trade asset.
	runeFee, err := gasMgr.GetAssetOutboundFee(ctx, tradeAsset, true)
	c.Assert(err, IsNil)
	c.Assert(runeFee.String(), Equals, "0")

	// when MinimumL1OutboundFeeUSD set to something higher, it should override the network fee
	c.Assert(k.SetPool(ctx, Pool{
		BalanceCacao: cosmos.NewUint(500 * common.One),
		BalanceAsset: cosmos.NewUint(500 * common.One),
		Asset:        common.USDCAsset,
		Status:       PoolAvailable,
	}), IsNil)
	k.SetMimir(ctx, constants.MinimumL1OutboundFeeUSD.String(), 1_0000_0000)

	fee, _ = gasMgr.GetAssetOutboundFee(ctx, common.BTCAsset, false)
	c.Assert(fee.Uint64(), Equals, uint64(20000000), Commentf("%d", fee.Uint64()))

	// when network fee is higher than MinimumL1OutboundFeeUSD , then choose network fee
	networkFee = NewNetworkFee(common.BTCChain, 1000, 50000)
	c.Assert(k.SaveNetworkFee(ctx, common.BTCChain, networkFee), IsNil)
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.BTCAsset, false)
	c.Assert(fee.Uint64(), Equals, uint64(50000000))
	c.Assert(err, IsNil)

	// ARB chain
	networkFee = NewNetworkFee(common.ARBChain, 70_000, 100) // 70_000 (typical EVM tx gas) /  100 centigwei (1 gwei) - 1e11
	c.Assert(k.SaveNetworkFee(ctx, common.ARBChain, networkFee), IsNil)
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.AETHAsset, true)
	c.Assert(fee.Uint64(), Equals, cosmos.ZeroUint().Uint64())
	c.Assert(err, IsNil)
	c.Assert(k.SetPool(ctx, Pool{
		BalanceCacao: cosmos.NewUint(100 * common.One),
		BalanceAsset: cosmos.NewUint(100 * common.One),
		Asset:        common.AETHAsset,
		Status:       PoolAvailable,
	}), IsNil)
	// MinimumL1OutboundFeeUSD is set, so should use that
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.AETHAsset, true)
	c.Assert(fee.Uint64(), Equals, uint64(100000000))
	c.Assert(err, IsNil)

	// remove the MinimumL1OutboundFeeUSD mimir
	k.SetMimir(ctx, constants.MinimumL1OutboundFeeUSD.String(), 0)
	// ARB chain
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.AETHAsset, true)
	c.Assert(fee.Uint64(), Equals, uint64(70_000*100*1e-3)) // 1e11 -> 1e8
	c.Assert(err, IsNil)

	// KUJI chain
	networkFee = NewNetworkFee(common.KUJIChain, 200_000, 1000) // 200k gas at 0.001 KUJI per 1e6
	c.Assert(k.SaveNetworkFee(ctx, common.KUJIChain, networkFee), IsNil)
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.KUJIAsset, true)
	c.Assert(fee.Uint64(), Equals, cosmos.ZeroUint().Uint64())
	c.Assert(err, IsNil)
	c.Assert(k.SetPool(ctx, Pool{
		BalanceCacao: cosmos.NewUint(100 * common.One),
		BalanceAsset: cosmos.NewUint(100 * common.One),
		Asset:        common.KUJIAsset,
		Status:       PoolAvailable,
	}), IsNil)
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.KUJIAsset, true)
	c.Assert(fee.Uint64(), Equals, uint64(200_000*1000*1e2)) // 1e6 -> 1e8
	c.Assert(err, IsNil)

	// XRD chain
	networkFee = NewNetworkFee(common.XRDChain, 100_000, 1_000_000_000_000_000_000) // 100k cost units at 1 attoXRD per unit
	c.Assert(k.SaveNetworkFee(ctx, common.XRDChain, networkFee), IsNil)
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.XRDAsset, true)
	c.Assert(fee.Uint64(), Equals, cosmos.ZeroUint().Uint64())
	c.Assert(err, IsNil)
	c.Assert(k.SetPool(ctx, Pool{
		BalanceCacao: cosmos.NewUint(100 * common.One),
		BalanceAsset: cosmos.NewUint(100 * common.One),
		Asset:        common.XRDAsset,
		Status:       PoolAvailable,
	}), IsNil)
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.XRDAsset, true)
	c.Assert(fee.Uint64(), Equals, uint64(1_000_000_000_000_000_000*1e-10*100_000)) // 1e18 -> 1e8
	c.Assert(err, IsNil)

	// ZEC chain
	networkFee = NewNetworkFee(common.ZECChain, 70, 50)
	c.Assert(k.SaveNetworkFee(ctx, common.ZECChain, networkFee), IsNil)
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.ZECAsset, true)
	c.Assert(fee.Uint64(), Equals, cosmos.ZeroUint().Uint64())
	c.Assert(err, IsNil)
	c.Assert(k.SetPool(ctx, Pool{
		BalanceCacao: cosmos.NewUint(100 * common.One),
		BalanceAsset: cosmos.NewUint(100 * common.One),
		Asset:        common.ZECAsset,
		Status:       PoolAvailable,
	}), IsNil)
	fee, err = gasMgr.GetAssetOutboundFee(ctx, common.ZECAsset, true)
	c.Assert(fee.Uint64(), Equals, uint64(70*50))
	c.Assert(err, IsNil)
}

func (GasManagerTestSuiteVCUR) TestDifferentValidations(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	constAccessor := constants.GetConstantValues(GetCurrentVersion())
	gasMgr := newGasMgrVCUR(constAccessor, k)
	gasMgr.BeginBlock(mgr)
	helper := newGasManagerTestHelper(k)
	eventMgr := NewDummyEventMgr()
	gasMgr.EndBlock(ctx, helper, eventMgr)

	helper.failGetNetwork = true
	gasMgr.EndBlock(ctx, helper, eventMgr)
	helper.failGetNetwork = false

	helper.failGetPool = true
	gasMgr.AddGasAsset(common.EmptyAsset, common.Gas{
		common.NewCoin(common.AETHAsset, cosmos.NewUint(37500)),
		common.NewCoin(common.BTCAsset, cosmos.NewUint(1000)),
		common.NewCoin(common.ETHAsset, cosmos.ZeroUint()),
	}, true)

	gasMgr.EndBlock(ctx, helper, eventMgr)
	helper.failGetPool = false
	helper.failSetPool = true
	p := NewPool()
	p.Asset = common.AETHAsset
	p.BalanceAsset = cosmos.NewUint(common.One * 100)
	p.BalanceCacao = cosmos.NewUint(common.One * 100)
	p.Status = PoolAvailable
	c.Assert(helper.Keeper.SetPool(ctx, p), IsNil)
	gasMgr.AddGasAsset(common.EmptyAsset, common.Gas{
		common.NewCoin(common.AETHAsset, cosmos.NewUint(37500)),
	}, true)
	gasMgr.EndBlock(ctx, helper, eventMgr)
}

func (GasManagerTestSuiteVCUR) TestGetMaxGas(c *C) {
	ctx, k := setupKeeperForTest(c)
	constAccessor := constants.GetConstantValues(GetCurrentVersion())
	gasMgr := newGasMgrVCUR(constAccessor, k)

	gasCoin, err := gasMgr.GetMaxGas(ctx, common.ARBChain)
	c.Assert(gasCoin.Amount.IsZero(), Equals, true)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "network fee for chain(ARB) is invalid"), Equals, true)
	// Code relying on GetMaxGas should not proceed when not able to do a valid calculation.

	var transactionSize uint64 = 100_000
	var transactionFeeRate uint64 = 127 // 127 arb gas rate
	networkFee := NewNetworkFee(common.ARBChain, transactionSize, transactionFeeRate)
	c.Assert(k.SaveNetworkFee(ctx, common.ARBChain, networkFee), IsNil)
	gasCoin, err = gasMgr.GetMaxGas(ctx, common.ARBChain)
	c.Assert(err, IsNil)
	decimals := gasCoin.Asset.Chain.GetGasAssetDecimal()
	c.Assert(decimals, Equals, int64(8))
	c.Assert(gasCoin.Amount.Uint64(), Equals, uint64(100*(127*3/2)))

	networkFee = NewNetworkFee(common.ETHChain, 123, 127) // 127 gwei gas rate
	c.Assert(k.SaveNetworkFee(ctx, common.ETHChain, networkFee), IsNil)
	gasCoin, err = gasMgr.GetMaxGas(ctx, common.ETHChain)
	c.Assert(err, IsNil)
	c.Assert(gasCoin.Amount.String(), Equals, "2337")
	// 10 gwei (1e9) -> MAYAChain Amount (1e8) conversion
}

func (GasManagerTestSuiteVCUR) TestGetGasDetailsAndGasRate(c *C) {
	ctx, k := setupKeeperForTest(c)
	constAccessor := constants.GetConstantValues(GetCurrentVersion())
	gasMgr := newGasMgrVCUR(constAccessor, k)

	// BASEChain uses outbound tx fee directly with no multiplier.
	baseOutboundFee := k.GetOutboundTxFee(ctx)
	baseCoin, baseRate, err := gasMgr.GetGasDetails(ctx, common.BASEChain)
	c.Assert(err, IsNil)
	c.Assert(baseCoin.Asset.Equals(common.BaseNative), Equals, true)
	c.Assert(baseCoin.Amount.Equal(baseOutboundFee), Equals, true)
	c.Assert(baseCoin.Decimals, Equals, common.BASEChain.GetGasAssetDecimal())
	c.Assert(baseRate, Equals, int64(baseOutboundFee.Uint64()))
	c.Assert(gasMgr.GetGasRate(ctx, common.BASEChain).Equal(baseOutboundFee), Equals, true)

	// THORChain uses the provided network fee with no multiplier.
	thorNetworkFee := NewNetworkFee(common.THORChain, 3, 7)
	c.Assert(k.SaveNetworkFee(ctx, common.THORChain, thorNetworkFee), IsNil)
	thorCoin, thorRate, err := gasMgr.GetGasDetails(ctx, common.THORChain)
	c.Assert(err, IsNil)
	c.Assert(thorCoin.Asset.Equals(common.RUNEAsset), Equals, true)
	c.Assert(thorCoin.Amount.Uint64(), Equals, thorNetworkFee.TransactionSize*thorNetworkFee.TransactionFeeRate)
	c.Assert(thorCoin.Decimals, Equals, common.THORChain.GetGasAssetDecimal())
	c.Assert(thorRate, Equals, int64(thorNetworkFee.TransactionFeeRate))
	c.Assert(gasMgr.GetGasRate(ctx, common.THORChain).Uint64(), Equals, thorNetworkFee.TransactionFeeRate)

	// External chains apply a 1.5x multiplier and convert native gas units to 1e8.
	ethNetworkFee := NewNetworkFee(common.ETHChain, 21_000, 50) // 50 gwei -> bumped to 75 gwei
	c.Assert(k.SaveNetworkFee(ctx, common.ETHChain, ethNetworkFee), IsNil)
	ethCoin, ethRate, err := gasMgr.GetGasDetails(ctx, common.ETHChain)
	c.Assert(err, IsNil)
	c.Assert(ethRate, Equals, int64(75))
	c.Assert(ethCoin.Asset.Equals(common.ETHAsset), Equals, true)
	c.Assert(ethCoin.Amount.Uint64(), Equals, uint64(157_500)) // 75 * 21,000 * 1e8 / 1e9
	c.Assert(ethCoin.Decimals, Equals, common.ETHChain.GetGasAssetDecimal())
	c.Assert(gasMgr.GetGasRate(ctx, common.ETHChain).Uint64(), Equals, uint64(75))

	// Chains with non-8 decimal gas assets (e.g. KUJI) still round correctly.
	kujiNetworkFee := NewNetworkFee(common.KUJIChain, 123, 1000) // 1000 ukuji -> bumped to 1500
	c.Assert(k.SaveNetworkFee(ctx, common.KUJIChain, kujiNetworkFee), IsNil)
	kujiCoin, kujiRate, err := gasMgr.GetGasDetails(ctx, common.KUJIChain)
	c.Assert(err, IsNil)
	c.Assert(kujiRate, Equals, int64(1500))
	c.Assert(kujiCoin.Asset.Equals(common.KUJIAsset), Equals, true)
	c.Assert(kujiCoin.Amount.Uint64(), Equals, uint64(18_450_000)) // 1500 * 123 * 1e8 / 1e6
	c.Assert(kujiCoin.Decimals, Equals, common.KUJIChain.GetGasAssetDecimal())
	c.Assert(gasMgr.GetGasRate(ctx, common.KUJIChain).Uint64(), Equals, uint64(1500))

	// Missing network fee data should surface as an error (and GasRate falls back to zero).
	_, _, err = gasMgr.GetGasDetails(ctx, common.BTCChain)
	c.Assert(err, NotNil)
	c.Assert(gasMgr.GetGasRate(ctx, common.BTCChain).IsZero(), Equals, true)
}

func (GasManagerTestSuiteVCUR) TestOutboundFeeMultiplier(c *C) {
	ctx, k := setupKeeperForTest(c)
	constAccessor := constants.GetConstantValues(GetCurrentVersion())
	gasMgr := newGasMgrVCUR(constAccessor, k)

	targetSurplus := cosmos.NewUint(100_00000000) // 100 $RUNE
	minMultiplier := cosmos.NewUint(15_000)
	maxMultiplier := cosmos.NewUint(20_000)
	gasSpent := cosmos.ZeroUint()
	gasWithheld := cosmos.ZeroUint()

	// No surplus to start, should return maxMultiplier
	m := gasMgr.CalcOutboundFeeMultiplier(ctx, targetSurplus, gasSpent, gasWithheld, maxMultiplier, minMultiplier)
	c.Assert(m.Uint64(), Equals, maxMultiplier.Uint64())

	// More gas spent than withheld, use maxMultiplier
	gasSpent = cosmos.NewUint(1000)
	m = gasMgr.CalcOutboundFeeMultiplier(ctx, targetSurplus, gasSpent, gasWithheld, maxMultiplier, minMultiplier)
	c.Assert(m.Uint64(), Equals, maxMultiplier.Uint64())

	gasSpent = cosmos.NewUint(100_00000000)
	gasWithheld = cosmos.NewUint(110_00000000)
	m = gasMgr.CalcOutboundFeeMultiplier(ctx, targetSurplus, gasSpent, gasWithheld, maxMultiplier, minMultiplier)
	c.Assert(m.Uint64(), Equals, uint64(19_500), Commentf("%d", m.Uint64()))

	// 50% surplus vs target, reduce multiplier by 50%
	gasSpent = cosmos.NewUint(100_00000000)
	gasWithheld = cosmos.NewUint(150_00000000)
	m = gasMgr.CalcOutboundFeeMultiplier(ctx, targetSurplus, gasSpent, gasWithheld, maxMultiplier, minMultiplier)
	c.Assert(m.Uint64(), Equals, uint64(17_500), Commentf("%d", m.Uint64()))

	// 75% surplus vs target, reduce multiplier by 75%
	gasSpent = cosmos.NewUint(100_00000000)
	gasWithheld = cosmos.NewUint(175_00000000)
	m = gasMgr.CalcOutboundFeeMultiplier(ctx, targetSurplus, gasSpent, gasWithheld, maxMultiplier, minMultiplier)
	c.Assert(m.Uint64(), Equals, uint64(16_250), Commentf("%d", m.Uint64()))

	// 99% surplus vs target, reduce multiplier by 99%
	gasSpent = cosmos.NewUint(100_00000000)
	gasWithheld = cosmos.NewUint(199_00000000)
	m = gasMgr.CalcOutboundFeeMultiplier(ctx, targetSurplus, gasSpent, gasWithheld, maxMultiplier, minMultiplier)
	c.Assert(m.Uint64(), Equals, uint64(15_050), Commentf("%d", m.Uint64()))

	// 100% surplus vs target, reduce multiplier by 100%
	gasSpent = cosmos.NewUint(100_00000000)
	gasWithheld = cosmos.NewUint(200_00000000)
	m = gasMgr.CalcOutboundFeeMultiplier(ctx, targetSurplus, gasSpent, gasWithheld, maxMultiplier, minMultiplier)
	c.Assert(m.Uint64(), Equals, uint64(15_000), Commentf("%d", m.Uint64()))

	// 110% surplus vs target, still reduce multiplier by 100%
	gasSpent = cosmos.NewUint(100_00000000)
	gasWithheld = cosmos.NewUint(210_00000000)
	m = gasMgr.CalcOutboundFeeMultiplier(ctx, targetSurplus, gasSpent, gasWithheld, maxMultiplier, minMultiplier)
	c.Assert(m.Uint64(), Equals, uint64(15_000))

	// If min multiplier somehow gets set above max multiplier, multiplier should return old default (3x)
	maxMultiplier = cosmos.NewUint(10_000)
	m = gasMgr.CalcOutboundFeeMultiplier(ctx, targetSurplus, gasSpent, gasWithheld, maxMultiplier, minMultiplier)
	c.Assert(m.Uint64(), Equals, uint64(30_000), Commentf("%d", m.Uint64()))
}
