package static

import "gitlab.com/mayachain/mayanode/common"

////////////////////////////////////////////////////////////////////////////////////////
// Config
////////////////////////////////////////////////////////////////////////////////////////

var Chains = []common.Chain{
	common.ARBChain,
	common.ADAChain,
	common.BTCChain,
	common.DASHChain,
	common.ETHChain,
	// common.KUJIChain, // Removed from simulation tests
	common.THORChain,
	common.ZECChain,
	// appended so the chains above keep their ragnarok test path (see ragnarok.go)
	common.BSCChain,
	common.BCHChain,
	common.SOLChain,
}
