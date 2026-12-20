//go:build stagenet
// +build stagenet

package mayachain

import (
	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// processMigration is the stagenet body executed once when the
// `ScheduledMigration` Mimir-controlled height is reached.
//
// From 1.136.0 there is no scheduled migration, so arming the Mimir does
// nothing. Earlier versions keep the 1.135 body, so a node replaying a height
// at which it ran computes the same state.
func (m *ScheduledMigrationMgr) processMigration(ctx cosmos.Context, mgr Manager) error {
	if mgr.GetVersion().GTE(semver.MustParse("1.136.0")) {
		return nil
	}
	return processKujiXrdCleanupMigration(ctx, mgr)
}

// processKujiXrdCleanupMigration is the 1.135 body: the same KUJI/XRD
// residual cleanup as chaosnet, so the team could dress-rehearse it on
// stagenet before arming chaosnet.
func processKujiXrdCleanupMigration(ctx cosmos.Context, mgr Manager) error {
	mgrs, ok := mgr.(*Mgrs)
	if !ok {
		ctx.Logger().Error("scheduled migration kuji/xrd: manager is not *Mgrs; skipping")
		return nil
	}
	removeKujiXrdDecommissionedState(ctx, mgrs)
	return nil
}
