package mayachain

import (
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

// ScheduledMigrationMgr executes operator-scheduled, build-tag-specific
// migration logic at the block height stored in the `ScheduledMigration`
// Mimir key.
//
// Why this exists: store-version migrations and patch migrations both run at
// upgrade boundaries, where the consensus / outbound-signing window can be
// tight. When a migration needs to enqueue outbounds (or do work that must
// be observed/serviced by validators within a bounded period), running it at
// the upgrade boundary risks the outbounds being dropped before validators
// converge. Decoupling the migration from the upgrade — letting operators
// flip a Mimir to schedule it once the network has settled — gives a much
// wider, controllable window.
//
// Workflow:
//
//  1. The release ships with `processMigration` populated for each build tag
//     (chaosnet / stagenet / regtest / mocknet) — see the build-tagged files
//     in this directory.
//  2. After the upgrade is rolled out and the network is healthy, an admin
//     submits `MsgMimir` setting `ScheduledMigration = <target_block_height>`.
//  3. EndBlock at that exact block height invokes `processMigration` once.
//
// Re-firing protection: the dispatcher itself is just a single `==` check
// — bumping the `ScheduledMigration` Mimir to a fresh future height after a
// run will fire `processMigration` again at the new height. The accepted
// pattern (mirroring thorchain) is therefore release-discipline:
//
//   - The release that targets a migration ships the populated body.
//   - The *next* release MUST clear the body (see thorchain "Clear Migration"
//     PRs, e.g. release 3.17.0). MAYANode replays history with versioned
//     code, so clear it behind a version gate, not by deleting it: keep the
//     old body in its own function for earlier versions and return nil
//     from the new version, as the chaosnet and stagenet bodies do at 1.136.0.
//     A new migration adds its own gate above the existing ones, as the
//     chaosnet ZEC write-down does at 1.135.5.
//   - Arm the Mimir only once every active node runs the release that ships
//     the body. Below its gate the previous body runs.
//
// Until the body is cleared, an operator who re-arms the Mimir will replay
// the same migration. Authors should also write `processMigration` to be
// idempotent where practical — prefer state assertions ("set X to Y")
// over deltas ("add Y to X") and use `common.SafeSub` over `cosmos.Uint.Sub`
// (the latter panics on underflow — see thorchain security issue #2764).
type ScheduledMigrationMgr struct{}

// newScheduledMigrationMgr creates a new instance of ScheduledMigrationMgr.
//
// The manager intentionally holds no state of its own — every `EndBlock`
// invocation receives the live `mgr Manager`, which avoids retaining a
// reference to a partially-constructed `*Mgrs` from `BeginBlock`.
func newScheduledMigrationMgr() *ScheduledMigrationMgr {
	return &ScheduledMigrationMgr{}
}

// EndBlock processes the scheduled migration if the current block height
// matches the value stored under the `ScheduledMigration` Mimir key.
//
// Mimir semantics:
//   - GetMimir returns (-1, nil) for an unset key. The explicit
//     `scheduledHeight <= 0` short-circuit below makes the "unset/dormant"
//     contract code-visible rather than relying on the implicit Cosmos SDK
//     invariant that BlockHeight() is always positive at EndBlock; it also
//     covers the "operator typoed a past or zero height" footgun.
//   - Any non-nil error indicates a real store-level failure and is logged
//     and returned so the caller in module.go surfaces it to operators
//     instead of masking it.
//
// Mirrors thorchain commit 15ab1c254c
// "[security] propagate GetMimir error in scheduled migration EndBlock".
func (m *ScheduledMigrationMgr) EndBlock(ctx cosmos.Context, mgr Manager) error {
	scheduledHeight, err := mgr.Keeper().GetMimir(ctx, constants.MimirKeyScheduledMigration)
	if err != nil {
		ctx.Logger().Error("fail to get scheduled migration mimir", "error", err)
		return err
	}
	if scheduledHeight <= 0 {
		return nil
	}
	if ctx.BlockHeight() != scheduledHeight {
		return nil
	}

	ctx.Logger().Info("processing scheduled migration", "height", ctx.BlockHeight())
	return m.processMigration(ctx, mgr)
}

// noOpScheduledMigrationMgr is the pre-activation impl returned by
// `GetScheduledMigrationManager` for chain versions below the release in which
// the dispatcher first became consensus-active. It keeps the
// `ScheduledMigrationManager` invariant non-nil so call sites in module.go
// don't need a guard, while ensuring older versions never invoke
// `processMigration` even if the Mimir key is set.
type noOpScheduledMigrationMgr struct{}

func newNoOpScheduledMigrationMgr() *noOpScheduledMigrationMgr {
	return &noOpScheduledMigrationMgr{}
}

func (*noOpScheduledMigrationMgr) EndBlock(_ cosmos.Context, _ Manager) error { return nil }
