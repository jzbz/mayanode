//go:build stagenet
// +build stagenet

package mayachain

var (
	ethUSDTAsset = `ETH.USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7`
	// ETH Router
	// https://etherscan.io/address/0x23d040e8816FF628c54D357612420260301cAE85
	ethOldRouter = `0xefcb6efd89013d1a825c4bfc5a781266bcc78021`
	// https://etherscan.io/address/0xB11a1735C2e3BCC5FC8c1d147fb64629d3d0caC5
	ethNewRouter = `0xe9495f24fF1E8DD8E803B6717Fb9264683CdD7bC`
	// AVAX Router
	avaxOldRouter = ``
	// https://snowtrace.io/address/0xd6a6c0b3bb4150a98a379811934e440989209db6#code
	avaxNewRouter = ``
	// ARB Router
	arbOldRouter = ``
	arbNewRouter = `0xe00d8f3dCA2ac474F4D7F177570f77de0774e754`
	// BSC Router: empty until deployed; the release that adds it must gate it
	// on the network version (see router_upgrade_info.go)
	bscOldRouter = ``
	bscNewRouter = ``

	// XRD Router
	xrdOldRouter = ``
	xrdNewRouter = `component_rdx1cqzmr7gjr2jz4x5g0ts4aq0m9nh7szzh0tyn0nur9nxqjjemupu2fr`
)
