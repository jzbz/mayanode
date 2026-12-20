//go:build !mocknet && !stagenet
// +build !mocknet,!stagenet

package liquiditypools

import (
	"gitlab.com/mayachain/mayanode/common"
)

var LiquidityPoolsV110 = common.Assets{
	common.BTCAsset,
	common.RUNEAsset,
	common.ETHAsset,
	common.DASHAsset,
	common.KUJIAsset,
	common.USDTAsset,
	common.USDCAsset,
	common.USKAssetV1,
	common.WSTETHAsset,
	common.AETHAsset,
	common.AWBTCAsset,
	common.ATGTAsset,
	common.AUSDTAsset,
	common.AUSDCAsset,
}
