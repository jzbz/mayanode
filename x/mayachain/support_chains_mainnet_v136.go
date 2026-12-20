//go:build !testnet && !mocknet && !stagenet
// +build !testnet,!mocknet,!stagenet

package mayachain

import "gitlab.com/mayachain/mayanode/common"

// Supported chains for mainnet at 1.136.0 (frozen).
var SUPPORT_CHAINS_V136 = common.Chains{
	common.BASEChain,
	common.BTCChain,
	common.DASHChain,
	common.ETHChain,
	common.KUJIChain,
	common.THORChain,
	common.ARBChain,
	common.XRDChain,
	common.ZECChain,
	common.ADAChain,
	common.BSCChain,
	common.BCHChain,
	common.TRONChain,
	common.SOLChain,
}
