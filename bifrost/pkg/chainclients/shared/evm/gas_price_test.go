package evm

import (
	"math/big"

	"github.com/blang/semver"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

type GasPriceSuite struct{}

var _ = Suite(&GasPriceSuite{})

func (s *GasPriceSuite) TestGasPriceResolutionWei(c *C) {
	// ETH gas-rate unit is gwei: 1 gwei resolution == 1e9 wei, 10 gwei == 1e10 wei.
	c.Check(GasPriceResolutionWei(common.ETHChain, 1).String(), Equals, "1000000000")
	c.Check(GasPriceResolutionWei(common.ETHChain, 10).String(), Equals, "10000000000")
	// ARB gas-rate unit is centigwei (1e7 wei): the 10 centigwei default == 1e8 wei.
	c.Check(GasPriceResolutionWei(common.ARBChain, 10).String(), Equals, "100000000")
	// Non-positive resolution is treated as one unit.
	c.Check(GasPriceResolutionWei(common.ETHChain, 0).String(), Equals, "1000000000")
}

func (s *GasPriceSuite) TestRoundGasRateToResolution(c *C) {
	oneGwei := big.NewInt(1_000_000_000)
	// 1.7 gwei rounds up to 2 gwei at a 1 gwei resolution.
	c.Check(RoundGasRateToResolution(big.NewInt(1_703_834_841), oneGwei).String(), Equals, "2000000000")
	// exact multiples are unchanged
	c.Check(RoundGasRateToResolution(big.NewInt(3_000_000_000), oneGwei).String(), Equals, "3000000000")
	// never below one resolution step
	c.Check(RoundGasRateToResolution(big.NewInt(1), oneGwei).String(), Equals, "1000000000")
	c.Check(RoundGasRateToResolution(big.NewInt(0), oneGwei).String(), Equals, "1000000000")
	// the historical 10 gwei bucket: 1.7 gwei becomes 10 gwei
	tenGwei := big.NewInt(10_000_000_000)
	c.Check(RoundGasRateToResolution(big.NewInt(1_703_834_841), tenGwei).String(), Equals, "10000000000")
	// nil / zero resolution is a no-op
	c.Check(RoundGasRateToResolution(big.NewInt(1_703_834_841), nil).String(), Equals, "1703834841")
	c.Check(RoundGasRateToResolution(big.NewInt(1_703_834_841), big.NewInt(0)).String(), Equals, "1703834841")
	// input is not mutated
	in := big.NewInt(1_703_834_841)
	_ = RoundGasRateToResolution(in, oneGwei)
	c.Check(in.String(), Equals, "1703834841")
}

func (s *GasPriceSuite) TestObservedGasPrice(c *C) {
	tenGwei := big.NewInt(10_000_000_000)
	twoGwei := big.NewInt(2_000_000_000)
	old := semver.MustParse("1.132.4")
	cur := semver.MustParse("1.133.0")
	// pre-1.133: floored at the legacy 10 gwei
	c.Check(ObservedGasPrice(twoGwei, tenGwei, old).String(), Equals, "10000000000")
	c.Check(ObservedGasPrice(big.NewInt(15_000_000_000), tenGwei, old).String(), Equals, "15000000000")
	// 1.133+: the real gas price is observed
	c.Check(ObservedGasPrice(twoGwei, tenGwei, cur).String(), Equals, "2000000000")
	c.Check(ObservedGasPrice(big.NewInt(15_000_000_000), tenGwei, cur).String(), Equals, "15000000000")
	// nil floor never floors
	c.Check(ObservedGasPrice(twoGwei, nil, old).String(), Equals, "2000000000")
	// input is not mutated
	_ = ObservedGasPrice(twoGwei, tenGwei, old)
	c.Check(twoGwei.String(), Equals, "2000000000")
}

func (s *GasPriceSuite) TestObservedTxGasPrice(c *C) {
	chainID := big.NewInt(1)
	to := ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da")
	// dynamic fee tx: fee cap 100 gwei, effective price paid 26 gwei
	tx := etypes.NewTx(&etypes.DynamicFeeTx{
		ChainID: chainID, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(100e9), Gas: 50000, To: &to,
	})
	effective := big.NewInt(26e9)
	receipt := &etypes.Receipt{EffectiveGasPrice: effective, GasUsed: 21000}
	tenGwei := big.NewInt(10e9)

	pre := semver.MustParse("1.135.0")
	cur := semver.MustParse("1.136.0")
	// before 1.136 the historical tx.GasPrice() (fee cap) is kept
	c.Check(ObservedTxGasPrice(tx, receipt, tenGwei, pre).String(), Equals, "100000000000")
	// from 1.136 the price actually paid is used
	got := ObservedTxGasPrice(tx, receipt, tenGwei, cur)
	c.Check(got.String(), Equals, "26000000000")
	// the result does not alias the receipt
	got.SetInt64(1)
	c.Check(effective.String(), Equals, "26000000000")
	// a receipt without effectiveGasPrice falls back to tx.GasPrice()
	c.Check(ObservedTxGasPrice(tx, &etypes.Receipt{}, tenGwei, cur).String(), Equals, "100000000000")
	c.Check(ObservedTxGasPrice(tx, nil, tenGwei, cur).String(), Equals, "100000000000")
	// the legacy floor still applies to very old versions
	legacy := etypes.NewTransaction(0, to, big.NewInt(0), 21000, big.NewInt(1e9), nil)
	c.Check(ObservedTxGasPrice(legacy, receipt, tenGwei, semver.MustParse("1.132.0")).String(), Equals, "10000000000")
}

func (s *GasPriceSuite) TestMakeObservedEVMGas(c *C) {
	// zero price: plain MakeEVMGas yields an empty gas coin that invalidates the
	// whole observation message; the observed gas is rounded up to one unit
	gas := MakeObservedEVMGas(common.ETHChain, big.NewInt(0), 21000)
	c.Assert(gas, HasLen, 1)
	c.Check(gas[0].Asset.Equals(common.ETHAsset), Equals, true)
	c.Check(gas[0].Amount.Uint64(), Equals, uint64(1))
	c.Check(MakeObservedEVMGas(common.ARBChain, nil, 21000)[0].Amount.Uint64(), Equals, uint64(1))
	c.Check(MakeObservedEVMGas(common.ARBChain, big.NewInt(1e9), 0)[0].Amount.Uint64(), Equals, uint64(1))
	// non-zero values are unchanged (21000 * 26 gwei = 54600 in 1e8)
	c.Check(MakeObservedEVMGas(common.ETHChain, big.NewInt(26e9), 21000)[0].Amount.Uint64(), Equals, uint64(54600))
	c.Check(MakeObservedEVMGas(common.ETHChain, big.NewInt(26e9), 21000)[0].Amount.Equal(
		common.MakeEVMGas(common.ETHChain, big.NewInt(26e9), 21000)[0].Amount), Equals, true)
}

func (s *GasPriceSuite) TestGasOraclePricesAndMedian(c *C) {
	a, b := big.NewInt(5), big.NewInt(3)
	prices := GasOraclePrices([]*big.Int{nil, big.NewInt(0), a, big.NewInt(-1), b})
	c.Assert(prices, HasLen, 2)
	// copies, never the inputs
	prices[0].SetInt64(99)
	c.Check(a.Int64(), Equals, int64(5))

	c.Check(MedianGasPrice(nil), IsNil)
	in := []*big.Int{big.NewInt(7), big.NewInt(1), big.NewInt(4)}
	m := MedianGasPrice(in)
	c.Check(m.Int64(), Equals, int64(4))
	m.SetInt64(0)
	for _, p := range in {
		c.Check(p.Sign() > 0, Equals, true)
	}
	// upper median for an even count
	c.Check(MedianGasPrice([]*big.Int{big.NewInt(1), big.NewInt(2), big.NewInt(3), big.NewInt(4)}).Int64(), Equals, int64(3))
}
