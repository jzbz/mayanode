//go:build mocknet
// +build mocknet

package mayachain

import "gitlab.com/mayachain/mayanode/common"

// Supported chains for mocknet at 1.136.0 (frozen).
var SUPPORT_CHAINS_V136 = common.Chains{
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
	common.BSCChain,
	common.BCHChain,
	common.TRONChain,
	common.SOLChain,
	// Smoke
	// common.AVAXChain,
	// common.BNBChain,
	// common.GAIAChain,
}
