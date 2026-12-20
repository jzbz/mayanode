package cardano

import (
	"math/big"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// fromADAToMayachain converts a native lovelace amount (6 decimals) to a MAYAChain
// protocol coin (8 decimals), setting the Decimals field to the native precision.
func fromADAToMayachain(lovelace uint64) common.Coin {
	decimals := common.ADAChain.GetGasAssetDecimal() // 6
	amount := new(big.Int).SetUint64(lovelace)
	if decimals < common.BASEChainDecimals {
		// Native precision is less than protocol precision — multiply up.
		decimalDiff := common.BASEChainDecimals - decimals
		amount.Mul(amount, new(big.Int).Exp(big.NewInt(10), big.NewInt(decimalDiff), nil))
	}
	return common.Coin{
		Asset:    common.ADAAsset,
		Amount:   cosmos.NewUintFromBigInt(amount),
		Decimals: decimals,
	}
}

// fromMayachainToADA converts a MAYAChain protocol coin (8 decimals) to a native
// lovelace amount (6 decimals).
func fromMayachainToADA(coin common.Coin) uint64 {
	decimals := common.ADAChain.GetGasAssetDecimal() // 6
	amount := coin.Amount.BigInt()
	if decimals < common.BASEChainDecimals {
		// Native precision is less than protocol precision — divide down.
		decimalDiff := common.BASEChainDecimals - decimals
		amount.Quo(amount, new(big.Int).Exp(big.NewInt(10), big.NewInt(decimalDiff), nil))
	}
	return amount.Uint64()
}
