//go:build dryrunv133
// +build dryrunv133

// Package hook for the offline v133 CACAO recovery dry-run harness at
// tools/dry-run-v133/. This file is intentionally NOT compiled into the
// validator binary — the `dryrunv133` build tag is set only by that
// tool's build command. It exposes exactly what the harness needs:
//
//   - migrateStoreV133 (the mainnet entry point)
//   - the hardcoded 29-pool list, expected-staged classification,
//     modelled-pool pin table, and trade-asset list
//   - the addresses and per-pool constants the harness reports on
//   - a way to force mgr.currentVersion without running mgr.BeginBlock,
//     which would otherwise re-resolve the version from node accounts and
//     load version-scoped sub-managers we do not need for the migration
//
// Do NOT add anything else here. If the harness grows past this surface,
// prefer widening the harness with its own reads over exporting more of
// x/mayachain — the dry-run should feel like an OUTSIDE observer.
package mayachain

import (
	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

// RunV133Dryrun invokes the private migrateStoreV133 exactly as the store
// dispatcher does at manager_store.go:129-131. Return value is the
// migration's error (nil == success). The caller is responsible for
// running this inside a CacheContext whose write function it never calls,
// so no writes ever hit the underlying store.
func RunV133Dryrun(ctx cosmos.Context, mgr *Mgrs) error {
	return migrateStoreV133(ctx, mgr)
}

// ForceMgrVersionForDryrun overrides mgr.currentVersion and its constants
// accessor without invoking BeginBlock. BeginBlock would re-resolve the
// version from GetLowestActiveVersion(ctx), which reads node accounts on
// the snapshot and would pin the run to whatever mainnet is live at (e.g.
// 1.131), preventing us from exercising the 1.133 migration in isolation.
//
// Also initialises the sub-managers the v133 migration actually calls.
// The migration's non-Keeper/non-Version accesses are `mgr.EventMgr()`
// (used by pool_balance_change / pool-status event emissions in S4/S5).
// On-chain those managers are wired by BeginBlock; the harness skips
// BeginBlock for the reason above, so `mgr.eventMgr` would stay nil and
// any Emit call would panic on nil-pointer deref. This hooks the same
// init BeginBlock would have run, minus the version re-resolution.
func ForceMgrVersionForDryrun(mgr *Mgrs, v semver.Version) {
	mgr.currentVersion = v
	mgr.constAccessor = constants.GetConstantValues(v)
	// nolint:errcheck // if this fails the caller panics on mgr.EventMgr().EmitEvent — same signal
	mgr.eventMgr, _ = GetEventManager(v)
}

// V133Pools returns a copy of v133Pools so the harness's pre/post state
// capture reads the same 29 pools the migration iterates.
func V133Pools() []string {
	out := make([]string, len(v133Pools))
	copy(out, v133Pools)
	return out
}

// V133TradeAssets returns a copy of v133TradeAssets.
func V133TradeAssets() []string {
	out := make([]string, len(v133TradeAssets))
	copy(out, v133TradeAssets)
	return out
}

// V133ModelledPools returns a copy of V133PinnedCuts, the Aaluxx-model
// pinned per-pool cut table applied at S5.
func V133ModelledPools() []V133PoolCut {
	return v133AllPoolCuts()
}

// V133IsExpectedStaged reports whether the given asset key is in the
// expected-Staged set (pools with BalanceCacao == BalanceAsset == 0 at
// execution height under the offline classification).
func V133IsExpectedStaged(asset string) bool {
	return v133ExpectedStagedPools[asset]
}

// V133Constants exposes the addresses, ARB.LINK key, treasury address,
// and the Aaluxx-model aggregate burn/mint constants so the harness can
// report them without duplicating the numbers.
func V133Constants() (attackerAddr, honestLPAddr, arbLinkAsset, treasuryAddr string,
	burn30M, linkBCBurn, linkBAStays uint64,
) {
	return v133AttackerAddr, v133HonestLPAddr, v133ARBLinkAsset, v133TreasuryAddr,
		V133Burn30MBase + V133UnmodelledBurnBase, V133LinkBCBurn, V133LinkBAStays
}
