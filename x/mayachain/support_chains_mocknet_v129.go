//go:build mocknet
// +build mocknet

package mayachain

import "gitlab.com/mayachain/mayanode/common"

// Supported chains for mocknet
var SUPPORT_CHAINS_V129 = common.Chains{
	common.ARBChain,
	common.BASEChain,
	common.BTCChain,
	common.DASHChain,
	common.ETHChain,
	common.KUJIChain,
	common.THORChain,
	common.XRDChain,
	common.ZECChain,
	common.ADAChain,
	// Smoke
	// common.AVAXChain,
	// common.BNBChain,
	// common.GAIAChain,
}
