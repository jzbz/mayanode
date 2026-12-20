//go:build !testnet && !stagenet && !regtest && !mocknet
// +build !testnet,!stagenet,!regtest,!mocknet

package mayachain

import (
	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// processMigration is the chaosnet (mainnet) body executed once when the
// `ScheduledMigration` Mimir-controlled height is reached.
//
// From 1.136.0 there is no scheduled migration, so arming the Mimir does
// nothing. Earlier versions keep the body of the release that shipped them, so
// a node replaying a height at which one ran computes the same state:
//   - 1.135.5 up to 1.136.0: the ZEC vault record write-down;
//   - below 1.135.5: the KUJI/XRD cleanup shipped from 1.129.3 to 1.135.4.
func (m *ScheduledMigrationMgr) processMigration(ctx cosmos.Context, mgr Manager) error {
	version := mgr.GetVersion()
	if version.GTE(semver.MustParse("1.136.0")) {
		return nil
	}
	if version.GTE(zecWriteDownMinVersion) {
		return processZecVaultWriteDownMigration(ctx, mgr)
	}
	return processKujiXrdCleanupMigration(ctx, mgr)
}

// processKujiXrdCleanupMigration is the body shipped from 1.129.3 to 1.135.4.
// It removes residual
// KUJI / XRD asset balances on every Active and Retiring asgard and drops any
// pending KUJI / XRD entries from the TxOut store. The KUJI and XRD bifrost
// daemons have been decommissioned, so the residuals can no longer be
// migrated or refunded on-chain — writing them off lets the retiring vault
// complete its lifecycle without the migration scheduler queuing outbounds
// against funds that can no longer be signed.
func processKujiXrdCleanupMigration(ctx cosmos.Context, mgr Manager) error {
	mgrs, ok := mgr.(*Mgrs)
	if !ok {
		ctx.Logger().Error("scheduled migration kuji/xrd: manager is not *Mgrs; skipping")
		return nil
	}
	removeKujiXrdDecommissionedState(ctx, mgrs)
	return nil
}

// mainnetZecWriteDowns corrects the ZEC records of the two vaults whose
// payouts to Sapling addresses had no transparent output and were never
// observed (2026-12-16 incident):
//   - …7sks62ev: tx c38ffc5d6f774ebc8fd4bc60877f723ee1b3b67df625dabfeaa2226c0095571a
//     at ZEC height 3,681,237, 8,157,707,904 paid + 90,000 fee.
//   - …jsm28zt8: tx 3979701d74c56feaf3cbe9676f34dc7d9eb0459a387ceacb7070d501f5de5076
//     at ZEC height 3,680,703, 170,000 paid + 90,000 fee.
//
// Targets are the on-chain balances while ZEC is halted: no vault spend after
// ZEC height 3,681,293, and deposits made during the halt are not yet observed.
var mainnetZecWriteDowns = []zecVaultWriteDown{
	{
		pubKey:   "mayapub1addwnpepqwfr3pv4lta4p9vk8v9348tqzlxxt0fvdfm3lupgfp8wl7n6zgw7sks62ev",
		expected: 117_826_301_446,
		target:   109_668_503_542,
	},
	{
		pubKey:   "mayapub1addwnpepqg23aru50fek4rkyxzh6dnxesw2fl4jjl3vuz3r6ytqffrv79shjsm28zt8",
		expected: 89_776_299_216,
		target:   89_776_039_216,
	},
}

// processZecVaultWriteDownMigration is the 1.135.5 body.
func processZecVaultWriteDownMigration(ctx cosmos.Context, mgr Manager) error {
	writeDownZecVaultRecords(ctx, mgr, mainnetZecWriteDowns, "scheduled migration zec vault records")
	return nil
}
