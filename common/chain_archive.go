package common

import (
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// GetGasAssetDecimal for the gas asset of given chain , what kind of precision it is using
// BASEChain is using 1E8, if an external chain's gas asset is larger than 1E8, just return cosmos.DefaultCoinDecimals
func (c Chain) GetGasAssetDecimalV1() int64 {
	switch c {
	case BASEChain, THORChain:
		return 8
	case KUJIChain:
		return 6
	default:
		return cosmos.DefaultCoinDecimals
	}
}
