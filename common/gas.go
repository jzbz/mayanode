package common

import (
	"math/big"
	"sort"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// Gas coins
type Gas Coins

var (
	bnbSingleTxFee = cosmos.NewUint(37500)
	bnbMultiTxFee  = cosmos.NewUint(30000)
	evmTransferFee = cosmos.NewUint(21000)
	evmGasPerByte  = cosmos.NewUint(68)
)

// BNBGasFeeSingleton fee charged by Binance for transfer with a single coin
var BNBGasFeeSingleton = Gas{
	{Asset: BNBAsset, Amount: bnbSingleTxFee},
}

// BNBGasFeeMulti gas fee for multi send
var BNBGasFeeMulti = Gas{
	{Asset: BNBAsset, Amount: bnbMultiTxFee},
}

// CalcBinanceGasPrice calculate gas price for Binance chain
func CalcBinanceGasPrice(tx Tx, asset Asset, units []cosmos.Uint) Gas {
	lenCoins := uint64(len(tx.Coins))
	if asset == BNBAsset {
		switch {
		case lenCoins == 0:
			return nil
		case lenCoins == 1:
			return Gas{NewCoin(BNBAsset, units[0])}
		case lenCoins > 1:
			return Gas{NewCoin(BNBAsset, units[1].MulUint64(lenCoins))}
		}
	}
	return nil
}

func GetEVMGasFee(chain Chain, gasPrice *big.Int, msgLen uint64) Gas {
	gasBytes := evmGasPerByte.MulUint64(msgLen)
	return Gas{
		{Asset: chain.GetGasAsset(), Amount: evmTransferFee.Add(gasBytes).Mul(cosmos.NewUintFromBigInt(gasPrice))},
	}
}

func MakeEVMGas(chain Chain, gasPrice *big.Int, gas uint64) Gas {
	unroundedGasAmt := cosmos.NewUint(gas).Mul(cosmos.NewUintFromBigInt(gasPrice))
	roundedGasAmt := unroundedGasAmt.QuoUint64(One * 100)
	// Round gas amount up rather than down, to increase rather than decrease
	// solvency. Zero (a 0-wei gas price, or no gas used) also becomes one unit:
	// an observation without gas fails Tx.Valid (THORNode e0b9b8901).
	if unroundedGasAmt.GT(roundedGasAmt.MulUint64(One*100)) || roundedGasAmt.IsZero() {
		roundedGasAmt = roundedGasAmt.Add(cosmos.NewUint(1))
	}

	return Gas{
		{Asset: chain.GetGasAsset(), Amount: roundedGasAmt},
	}
}

// WithinMaxGas reports whether g stays within the maxGas ceiling for every coin
// listed in maxGas, after scaling that ceiling by multiplier.
//
// multiplier expresses the headroom a signer is permitted above the scheduled
// MaxGas. A multiplier of 0 or 1 enforces the exact ceiling; larger values allow
// proportionally more. An empty maxGas imposes no ceiling and returns true.
//
// This lives on Gas so that both the mayachain handler and the types-level
// action matcher share one implementation of a consensus-critical comparison
// rather than keeping two copies that must stay byte-identical forever.
func (g Gas) WithinMaxGas(maxGas Gas, multiplier uint64) bool {
	if multiplier == 0 {
		multiplier = 1
	}
	observed := g.ToCoins()
	for _, maxGasCoin := range maxGas {
		ceiling := maxGasCoin.Amount.MulUint64(multiplier)
		if observed.GetCoin(maxGasCoin.Asset).Amount.GT(ceiling) {
			return false
		}
	}
	return true
}

// Valid return nil when it is valid, otherwise return an error
func (g Gas) Valid() error {
	for _, coin := range g {
		if err := coin.Valid(); err != nil {
			return err
		}
	}

	return nil
}

// IsEmpty return true as long as there is one coin in it that is not empty
func (g Gas) IsEmpty() bool {
	if len(g) == 0 {
		return true
	}
	for _, coin := range g {
		if !coin.IsEmpty() {
			return false
		}
	}
	return true
}

// Coins Add for Gas.
func (gas Gas) Add(addCoins ...Coin) Gas {
	return Gas(Coins(gas).Add(addCoins...))
}

// Coins SafeSub for Gas.
func (gas Gas) SafeSub(subCoins ...Coin) Gas {
	return Gas(Coins(gas).SafeSub(subCoins...))
}

// Add combines two gas objects into one, adding amounts where needed
// or appending new coins.
// **WARNING**: dangerous, returns self-reference and also self-modifies
func (g Gas) Adds_deprecated(g2 Gas) Gas {
	var newGasCoins Gas
	for _, gc2 := range g2 {
		matched := false
		for i, gc1 := range g {
			if gc1.Asset.Equals(gc2.Asset) {
				g[i].Amount = g[i].Amount.Add(gc2.Amount)
				matched = true
			}
		}
		if !matched {
			newGasCoins = append(newGasCoins, gc2)
		}
	}

	return append(g, newGasCoins...)
}

// Equals Check if two lists of coins are equal to each other. Order does not matter
func (g Gas) Equals(gas2 Gas) bool {
	if len(g) != len(gas2) {
		return false
	}

	// sort both lists
	sort.Slice(g[:], func(i, j int) bool {
		return g[i].Asset.String() < g[j].Asset.String()
	})
	sort.Slice(gas2[:], func(i, j int) bool {
		return gas2[i].Asset.String() < gas2[j].Asset.String()
	})

	for i := range g {
		if !g[i].Equals(gas2[i]) {
			return false
		}
	}

	return true
}

// ToCoins convert the gas to Coins
func (g Gas) ToCoins() Coins {
	coins := make(Coins, len(g))
	for i := range g {
		coins[i] = NewCoin(g[i].Asset, g[i].Amount)
	}
	return coins
}
