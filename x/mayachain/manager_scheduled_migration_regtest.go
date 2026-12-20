//go:build regtest
// +build regtest

package mayachain

import "gitlab.com/mayachain/mayanode/common/cosmos"

// scheduledMigrationTestSentinelKey is the Mimir key set by the regtest /
// mocknet `processMigration` so regression suites and unit tests can assert
// the dispatcher fired exactly once at the configured height. Mirrored in
// the mocknet build of this file so `make test` (which runs under -tags=mocknet)
// observes the same key.
const scheduledMigrationTestSentinelKey = "SCHEDULED-MIGRATION-SENTINEL"

// scheduledMigrationTestSentinelValue is the value written under the sentinel key.
const scheduledMigrationTestSentinelValue int64 = 123

// processMigration runs the regtest body when the dispatcher fires:
//
//  1. Sets a sentinel Mimir so the existing `scheduled-migration` regression
//     suite (which only tests the dispatcher itself) can assert "fired".
//  2. Calls `removeKujiXrdDecommissionedState` so the new
//     `remove-decommissioned-vault-coins` regression suite can assert the
//     same KUJI/XRD residual-cleanup logic that ships in the chaosnet body.
//
// Doing both keeps the regtest body a faithful proxy for the production
// chaosnet body while preserving the dispatcher-only test coverage. With
// no KUJI/XRD residuals in the default state, the helper call is a no-op
// for the dispatcher-only suite.
func (m *ScheduledMigrationMgr) processMigration(ctx cosmos.Context, mgr Manager) error {
	mgr.Keeper().SetMimir(ctx, scheduledMigrationTestSentinelKey, scheduledMigrationTestSentinelValue)
	if mgrs, ok := mgr.(*Mgrs); ok {
		removeKujiXrdDecommissionedState(ctx, mgrs)
	}
	return nil
}
