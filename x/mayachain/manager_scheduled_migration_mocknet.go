//go:build testnet || (mocknet && !regtest)
// +build testnet mocknet,!regtest

package mayachain

import "gitlab.com/mayachain/mayanode/common/cosmos"

// scheduledMigrationTestSentinelKey is the Mimir key set by the mocknet /
// regtest `processMigration` so unit tests and regression suites can assert
// the dispatcher fired exactly once. Mirrored in the regtest build of this
// file (the `make test` target builds with -tags=mocknet, so unit tests see
// this constant).
const scheduledMigrationTestSentinelKey = "SCHEDULED-MIGRATION-SENTINEL"

// scheduledMigrationTestSentinelValue is the value written under the sentinel key.
const scheduledMigrationTestSentinelValue int64 = 123

// processMigration runs the mocknet/testnet body when the dispatcher fires:
//
//  1. Sets a sentinel Mimir so unit tests (`make test`, run under
//     -tags=mocknet) can assert the dispatcher fired.
//  2. Calls `removeKujiXrdDecommissionedState`, mirroring the production
//     chaosnet body so mocknet replays exercise the real migration ahead
//     of chaosnet rollout.
//
// With no KUJI/XRD residuals in the default mocknet state, the helper call
// is a no-op for unit tests that only care about the sentinel.
func (m *ScheduledMigrationMgr) processMigration(ctx cosmos.Context, mgr Manager) error {
	mgr.Keeper().SetMimir(ctx, scheduledMigrationTestSentinelKey, scheduledMigrationTestSentinelValue)
	if mgrs, ok := mgr.(*Mgrs); ok {
		removeKujiXrdDecommissionedState(ctx, mgrs)
	}
	return nil
}
