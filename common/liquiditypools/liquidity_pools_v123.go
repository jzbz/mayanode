//go:build !mocknet && !stagenet
// +build !mocknet,!stagenet

package liquiditypools

import (
	"gitlab.com/mayachain/mayanode/common"
)

var LiquidityPoolsV123 = common.Assets{
	common.BTCAsset,
	common.RUNEAsset,
	common.ETHAsset,
	common.DASHAsset,
	common.KUJIAsset,
	common.USDTAsset,
	common.USDCAsset,
	common.WSTETHAsset,
	common.AETHAsset,
	common.AWBTCAsset,
	common.ATGTAsset,
	common.AUSDTAsset,
	common.AUSDCAsset,
	common.XRDAsset,
	common.ZECAsset,
}
