//go:build !testnet && !stagenet && !regtest && !mocknet
// +build !testnet,!stagenet,!regtest,!mocknet

package mayachain

// manager_store_chaosnet_v133.go — mainnet-only shim for the v133 CACAO
// recovery store migration. Populates a V133MigrationParams with mainnet
// constants and hands off to the shared body in
// manager_store_v133_shared.go.
//
// Aaluxx's share model, Itz-ratified 2026-09-25. See v133_pinned_cuts.go
// for the pinned per-pool cut table; see manager_store_v133_shared.go for
// the full S0-S9 flow.
//
// FAIL-HARD SEMANTICS. Any non-nil return from migrateStoreV133 propagates
// via x/mayachain/manager_store.go and x/mayachain/module.go:200-201 to
// os.Exit(10) on every validator. The BeginBlock context is NOT wrapped
// in a CacheContext by the dispatcher, so nothing commits and the block
// is never produced. On restart CometBFT replays the same block from
// identical pre-state and hits the same error. RECOVERY REQUIRES AN
// EMERGENCY BINARY SHIPPED TO EVERY OPERATOR — no on-chain remedy exists.

import (
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// v133Pools is the deterministic list of every pool record that holds CACAO
// (BalanceCacao or PendingInboundCacao > 0) at the halt, used for GAP and the
// S9 sum invariant. Iteration order is part of the app-hash gate.
//
// Verified complete by iterating every pool record in the h18,397,864
// snapshot (42 records): the ones left out are synth pools (no CACAO), the
// removed ARB.LINK (handled in S4) and empty Staged records with no pending
// CACAO. /mayachain/pools hides zero-LP-unit records, which is how
// MAYA.LEO-0X9386… (18.72 CACAO pending) and THOR.THOR.RUNE (2.69 CACAO
// pending) were initially missed; both are Staged with zero balances and are
// asserted as such in v133ExpectedStagedPools. Leaving any pending CACAO out
// would leave it unbacked in Asgard while S9 still passed.
var v133Pools = []string{
	"ADA.ADA",
	"ARB.ARB-0X912CE59144191C1204E64559FE8253A0E49E6548",
	"ARB.DAI-0XDA10009CBD5D07DD0CECC66161FC93D7C9000DA1",
	"ARB.ETH",
	"ARB.GLD-0XAFD091F140C21770F4E5D53D26B2859AE97555AA",
	"ARB.LEO-0X93864D81175095DD93360FFA2A529B8642F76A6E",
	"ARB.PEPE-0X25D887CE7A35172C62FEBFD67A1856F20FAEBB00",
	"ARB.TGT-0X429FED88F10285E61B12BDF00848315FBDFCC341",
	"ARB.USDC-0XAF88D065E77C8CC2239327C5EDB3A432268E5831",
	"ARB.USDT-0XFD086BC7CD5C481DCC9C85EBE478A1C0B69FCBB9",
	"ARB.WBTC-0X2F2A2543B76A4166549F7AAB2E75BEF0AEFC5B0F",
	"ARB.WSTETH-0X5979D7B546E38E414F7E9822514BE443A4800529",
	"ARB.YUM-0X9F41B34F42058A7B74672055A5FAE22C4B113FD1",
	"BSC.BNB",
	"BTC.BTC",
	"DASH.DASH",
	"ETH.ETH",
	"ETH.LLD-0X054C9D4C6F4EA4E14391ADDD1812106C97D05690",
	"ETH.MOCA-0X53312F85BBA24C8CB99CFFC13BF82420157230D3",
	"ETH.PEPE-0X6982508145454CE325DDBE47A25D4EC3D2311933",
	"ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48",
	"ETH.USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7",
	"ETH.WSTETH-0X7F39C581F595B53C5CB19BD0B3F8DA6C935E2CA0",
	"ETH.WSTETH-0X7FEC9ED4FD76621BA8BFF928DC4AE2C3C8AFAC82",
	"MAYA.LEO-0X93864D81175095DD93360FFA2A529B8642F76A6E",
	"MAYA.MAYA",
	"THOR.RUNE",
	"THOR.THOR.RUNE",
	"ZEC.ZEC",
}

// v133TradeAssets is the deterministic list of attacker trade-account assets
// zeroed in S3 and reasserted in S9.
var v133TradeAssets = []string{
	"ARB~ETH",
	"ARB~LINK-0XF97F4DF75117A78C1A5A0DBB814AF92458539FB4",
}

// v133ExpectedStagedPools is the hardcoded list of pools the migration
// assumes are Staged with BalanceCacao=0 AND BalanceAsset=0 at execution
// height. S0 asserts this positively — nemesis-audit M6/NM-003.
var v133ExpectedStagedPools = map[string]bool{
	"BSC.BNB": true,
	"ETH.WSTETH-0X7FEC9ED4FD76621BA8BFF928DC4AE2C3C8AFAC82": true,
	"MAYA.LEO-0X93864D81175095DD93360FFA2A529B8642F76A6E":   true,
	"THOR.THOR.RUNE": true,
}

const (
	v133ARBLinkAsset = "ARB.LINK-0XF97F4DF75117A78C1A5A0DBB814AF92458539FB4"
	v133AttackerAddr = "maya1dl3yrfpedyr5jfr0r86s2apjltnjqgszmwsv8x"
	v133HonestLPAddr = "maya17a2dfukaum4f0c2dxvjw37mn35c2yal2yq7wja"

	// v133TreasuryAddr is the maya-bech32 destination for CACAO make-good
	// exits under the current default (ScheduleAssetOutbounds=false). It
	// duplicates the constants.OverSolvencyAddress value that !857 adds
	// so !853 can merge stand-alone without depending on !857's landing
	// order. Byte-for-byte match with !857's constants_current.go:156.
	v133TreasuryAddr = "maya1t26kytvcyny49uxqz6peu8rq0zlrh8vxh7zxyk"
)

// migrateStoreV133 is the mainnet entrypoint invoked from the store-migration
// dispatcher. Populates a V133MigrationParams with mainnet constants and
// hands off to migrateStoreV133WithParams (untagged shared body). Any error
// return propagates to os.Exit(10) via the dispatcher — see docstring above.
func migrateStoreV133(ctx cosmos.Context, mgr *Mgrs) error {
	params := V133MigrationParams{
		Pools:                  v133Pools,
		ModelledPools:          v133AllPoolCuts(), // modelled + unmodelled (item 5a)
		SkipModelledCutApply:   false,
		ExpectedStagedPools:    v133ExpectedStagedPools,
		TradeAssets:            v133TradeAssets,
		ARBLinkAsset:           v133ARBLinkAsset,
		AttackerAddr:           v133AttackerAddr,
		HonestLPAddr:           v133HonestLPAddr,
		TreasuryAddr:           v133TreasuryAddr,
		Burn30MBase:            V133Burn30MBase + V133UnmodelledBurnBase, // 30M + item-5a unmodelled cuts
		LinkBCBurn:             V133LinkBCBurn,
		LinkBAStays:            V133LinkBAStays,
		ScheduleAssetOutbounds: false, // LOCKED FALSE (Itz 2026-09-26): asset residuals sweep via !857 oversolvency sweeper, not per-chain treasury sends
		HaltGateSkipOnMiss:     false, // mainnet fail-hard
		PoolPresenceSkipOnMiss: false, // mainnet fail-hard
		LogTag:                 "v133-mainnet",
	}
	return migrateStoreV133WithParams(ctx, mgr, params)
}
