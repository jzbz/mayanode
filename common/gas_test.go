package common

import (
	"math/big"

	cosmos "gitlab.com/mayachain/mayanode/common/cosmos"
	. "gopkg.in/check.v1"
)

type GasSuite struct{}

var _ = Suite(&GasSuite{})

func (s *GasSuite) TestETHGasFee(c *C) {
	gas := GetEVMGasFee(ETHChain, big.NewInt(20), 4)
	amt := gas[0].Amount
	c.Check(
		amt.Equal(cosmos.NewUint(425440)),
		Equals,
		true,
		Commentf("%d", amt.Uint64()),
	)
	gas = MakeEVMGas(ETHChain, big.NewInt(20), 10000000000) // 10 GWEI
	amt = gas[0].Amount
	c.Check(
		amt.Equal(cosmos.NewUint(20)),
		Equals,
		true,
		Commentf("%d", amt.Uint64()),
	)
	// ETH TxID b89d5eb71765b42117bb1fa30d3a22f6d2bfdba9214da60d26f028bd94bcdb0c example
	gas = MakeEVMGas(ETHChain, big.NewInt(18000803458), 63707)
	// 18000803458 Wei gasPrice, 63,707 gas
	amt = gas[0].Amount
	c.Check(
		amt.Equal(cosmos.NewUint(114678)),
		// Should be rounded up to 114678, not down to 114677,
		// to increase rather than decrease solvency.
		Equals,
		true,
		Commentf("%d", amt.Uint64()),
	)

	// A 0-wei gas price (BSC system txs, sponsored bundles) or zero gas used
	// must still produce one unit of gas, or the observation fails Tx.Valid
	// once the empty gas coin is stripped.
	for _, tc := range []struct {
		price *big.Int
		used  uint64
	}{
		{price: big.NewInt(0), used: 21000},
		{price: big.NewInt(18000803458), used: 0},
		{price: big.NewInt(0), used: 0},
	} {
		gas = MakeEVMGas(ETHChain, tc.price, tc.used)
		c.Check(gas, HasLen, 1)
		c.Check(gas[0].Asset.Equals(ETHAsset), Equals, true)
		c.Check(gas[0].Amount.Equal(cosmos.OneUint()), Equals, true, Commentf("price %s used %d: %d", tc.price, tc.used, gas[0].Amount.Uint64()))
		c.Check(gas.NoneEmpty(), HasLen, 1)
	}
}

func (s *GasSuite) TestIsEmpty(c *C) {
	gas1 := Gas{
		{Asset: BNBAsset, Amount: cosmos.NewUint(11 * One)},
	}
	c.Check(gas1.IsEmpty(), Equals, false)
	c.Check(Gas{}.IsEmpty(), Equals, true)
}

func (s *GasSuite) TestCombineGas(c *C) {
	gas1 := Gas{
		{Asset: BNBAsset, Amount: cosmos.NewUint(11 * One)},
	}
	gas2 := Gas{
		{Asset: BNBAsset, Amount: cosmos.NewUint(14 * One)},
		{Asset: BTCAsset, Amount: cosmos.NewUint(20 * One)},
	}

	gas := gas1.Add(gas2...)

	// Confirm the slice lengths.
	c.Assert(gas1, HasLen, 1)
	c.Assert(gas2, HasLen, 2)
	c.Assert(gas, HasLen, 2)

	// Check gas contents.
	c.Check(gas[0].Asset.Equals(BNBAsset), Equals, true)
	c.Check(gas[0].Amount.Equal(cosmos.NewUint(25*One)), Equals, true, Commentf("%d", gas[0].Amount.Uint64()))
	c.Check(gas[1].Asset.Equals(BTCAsset), Equals, true)
	c.Check(gas[1].Amount.Equal(cosmos.NewUint(20*One)), Equals, true)

	// Check whether there is any influence on the Amounts of gas1 or gas2 by the combining.
	c.Check(gas1[0].Amount.Equal(cosmos.NewUint(11*One)), Equals, true, Commentf("%d", gas1[0].Amount.Uint64()))
	c.Check(gas2[0].Amount.Equal(cosmos.NewUint(14*One)), Equals, true, Commentf("%d", gas2[0].Amount.Uint64()))
	c.Check(gas2[1].Amount.Equal(cosmos.NewUint(20*One)), Equals, true, Commentf("%d", gas2[1].Amount.Uint64()))
	// gas1 and gas2 are unchanged by the combination, as they should be.

	// Check whether changes to gas can affect gas1 or gas2.
	gas[0].Amount = gas[0].Amount.MulUint64(2)
	gas[1].Amount = gas[1].Amount.MulUint64(2)
	c.Check(gas1[0].Amount.Equal(cosmos.NewUint(11*One)), Equals, true, Commentf("%d", gas1[0].Amount.Uint64()))
	c.Check(gas2[0].Amount.Equal(cosmos.NewUint(14*One)), Equals, true, Commentf("%d", gas2[0].Amount.Uint64()))
	c.Check(gas2[1].Amount.Equal(cosmos.NewUint(20*One)), Equals, true, Commentf("%d", gas2[1].Amount.Uint64()))
	// gas1 and gas2 are unaffected, as they should be.

	// Check whether changes to gas1 or gas2 can affect gas.
	c.Check(gas[0].Amount.Equal(cosmos.NewUint(50*One)), Equals, true, Commentf("%d", gas[0].Amount.Uint64()))
	c.Check(gas[1].Amount.Equal(cosmos.NewUint(40*One)), Equals, true, Commentf("%d", gas[0].Amount.Uint64()))
	gas1[0].Amount = gas1[0].Amount.MulUint64(2)
	gas2[0].Amount = gas2[0].Amount.MulUint64(2)
	gas2[1].Amount = gas2[1].Amount.MulUint64(2)
	c.Check(gas[0].Amount.Equal(cosmos.NewUint(50*One)), Equals, true, Commentf("%d", gas[0].Amount.Uint64()))
	c.Check(gas[1].Amount.Equal(cosmos.NewUint(40*One)), Equals, true, Commentf("%d", gas[0].Amount.Uint64()))
	// gas is unaffected, as it should be.
}

func (s *GasSuite) TestCalcGasPrice(c *C) {
	gasInfo := []cosmos.Uint{cosmos.NewUint(37500), cosmos.NewUint(30000)}
	tx := Tx{
		Coins: Coins{
			NewCoin(BNBAsset, cosmos.NewUint(80808080)),
		},
	}

	gas := CalcBinanceGasPrice(tx, BNBAsset, gasInfo)
	c.Check(gas.Equals(Gas{NewCoin(BNBAsset, cosmos.NewUint(37500))}), Equals, true)

	tx = Tx{
		Coins: Coins{
			NewCoin(BNBAsset, cosmos.NewUint(80808080)),
			NewCoin(BNBAsset, cosmos.NewUint(80808080)),
		},
	}

	gas = CalcBinanceGasPrice(tx, BNBAsset, gasInfo)
	c.Check(gas.Equals(Gas{NewCoin(BNBAsset, cosmos.NewUint(60000))}), Equals, true)
}

func (s *GasSuite) TestWithinMaxGas(c *C) {
	gasAsset := ETHAsset
	maxGas := Gas{NewCoin(gasAsset, cosmos.NewUint(100))}

	obs := func(amt uint64) Gas { return Gas{NewCoin(gasAsset, cosmos.NewUint(amt))} }

	for _, tc := range []struct {
		name       string
		observed   Gas
		maxGas     Gas
		multiplier uint64
		expect     bool
	}{
		// multiplier 0 and 1 both mean "the exact ceiling"
		{"zero multiplier treated as 1, under", obs(99), maxGas, 0, true},
		{"zero multiplier treated as 1, at", obs(100), maxGas, 0, true},
		{"zero multiplier treated as 1, over", obs(101), maxGas, 0, false},
		{"exact ceiling, at", obs(100), maxGas, 1, true},
		{"exact ceiling, over", obs(101), maxGas, 1, false},

		// token band (3x) — the headroom bifrost is configured to spend
		{"token band, well under", obs(150), maxGas, 3, true},
		{"token band, boundary", obs(300), maxGas, 3, true},
		{"token band, one over", obs(301), maxGas, 3, false},

		// aggregator band (10x)
		{"aggregator band, under", obs(950), maxGas, 10, true},
		{"aggregator band, boundary", obs(1000), maxGas, 10, true},
		{"aggregator band, one over", obs(1001), maxGas, 10, false},

		// an empty ceiling imposes no constraint
		{"empty maxGas imposes no ceiling", obs(1 << 40), Gas{}, 3, true},
		{"nil maxGas imposes no ceiling", obs(1 << 40), nil, 3, true},

		// a coin absent from the observed gas reads as zero, i.e. within
		{"observed missing the ceiling's asset", Gas{}, maxGas, 3, true},

		// every coin in maxGas must hold, not just the first
		{
			"multi-coin, second coin over",
			Gas{NewCoin(ETHAsset, cosmos.NewUint(100)), NewCoin(BTCAsset, cosmos.NewUint(400))},
			Gas{NewCoin(ETHAsset, cosmos.NewUint(100)), NewCoin(BTCAsset, cosmos.NewUint(100))},
			3, false,
		},
		{
			"multi-coin, both within",
			Gas{NewCoin(ETHAsset, cosmos.NewUint(300)), NewCoin(BTCAsset, cosmos.NewUint(300))},
			Gas{NewCoin(ETHAsset, cosmos.NewUint(100)), NewCoin(BTCAsset, cosmos.NewUint(100))},
			3, true,
		},
	} {
		c.Check(
			tc.observed.WithinMaxGas(tc.maxGas, tc.multiplier),
			Equals,
			tc.expect,
			Commentf("case: %s", tc.name),
		)
	}
}
