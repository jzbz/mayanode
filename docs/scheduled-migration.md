<!-- markdownlint-disable MD024 -->

# Scheduled Migration

A scheduled migration runs build-tag-specific migration logic at an
operator-chosen block height, controlled by the `ScheduledMigration`
operational Mimir key. It exists to decouple **when the migration code
ships** from **when it runs** — store-version (`migrateStoreV<N>`) and
patch (`migrateStorePatch<N>_<P>`) migrations both fire at upgrade
boundaries, where the consensus / outbound-signing window can be tight.

Use a scheduled migration when the migration body needs to enqueue
outbounds or do work that must be observed by validators within a
bounded period — cross-vault TSS migrations, bulk recoveries, etc.

# When NOT to use this

- Pure schema migrations that don't enqueue outbounds — use
  `migrateStoreV<N>`.
- Hotfixes to in-block business logic — use a patch migration
  (`migrateStorePatch<N>_<P>`) or a versioned manager.
- Anything that needs to run at the upgrade boundary itself — the
  scheduled migration runs at an operator-chosen _later_ height.

# How it fires

The dispatcher (`x/mayachain/manager_scheduled_migration.go`) is a
single equality check, run as the **last** step of `EndBlock`:

```go
if scheduledHeight <= 0 { return nil }
if ctx.BlockHeight() != scheduledHeight { return nil }
return m.processMigration(ctx, mgr)
```

`scheduledHeight` is read from the `ScheduledMigration` Mimir; an unset
key returns `-1` and the comparison short-circuits. There is **no**
network-version gate on the dispatcher — it is enabled the moment a
binary containing it is running.

The body that runs is build-tag-selected at compile time:

| Build tag                      | File                                      | Default body               |
| ------------------------------ | ----------------------------------------- | -------------------------- |
| `chaosnet` (default / mainnet) | `manager_scheduled_migration_chaosnet.go` | `return nil` (empty stub)  |
| `stagenet`                     | `manager_scheduled_migration_stagenet.go` | `return nil` (empty stub)  |
| `regtest`                      | `manager_scheduled_migration_regtest.go`  | sentinel write (test-only) |
| `mocknet` / `testnet`          | `manager_scheduled_migration_mocknet.go`  | sentinel write (test-only) |

# Author workflow

For the release that targets a migration:

1. **Write the body** in the relevant build-tag file
   (`manager_scheduled_migration_chaosnet.go` for mainnet). Keep it
   tight — every state mutation runs in `EndBlock` and cannot be
   rolled back if it errors halfway through.
2. **Make the body idempotent.** Prefer state-assertion writes
   (`Set X = Y`) over delta writes (`X += Y`). If the same body runs
   twice, the second run must be a no-op.
3. **Use `common.SafeSub` over `cosmos.Uint.Sub`.** The latter panics
   on underflow; in `EndBlock` a panic halts block production. See
   thorchain security issue #2764.
4. **If the body calls `UnSafeAddTxOutItem`,** guard it with an
   idempotency check — verify the outbound hasn't already been
   queued by inspecting the relevant state. See thorchain security
   issue #2769.
5. **Ship the release.** The body is now baked into the binary but
   does not run — the Mimir is still unset (or `-1`).

For the **next** release after the migration has fired:

1. **Clear the body back to `return nil`.** This is what enforces
   "fire-at-most-once-per-binary." Without this step, a future
   operator who bumps the Mimir to a fresh future height will replay
   the same migration body. See thorchain's "Clear Migration"
   pattern around release 3.17.0 (commit `e30d41cfde`).
2. Add a release-checklist line that grep-asserts the chaosnet body
   is `return nil` for any release that does NOT intentionally ship
   a new migration.

# Operator workflow

After the release that ships the populated body has been deployed:

1. **Wait until _all_ validators are upgraded** and block production
   is stable. Mixed-binary firing is a consensus break: validators on
   the old binary do not have the dispatcher wired and will compute
   different state than validators on the new one.

2. **Pick a target height a few thousand blocks out.** This gives
   every validator time to see the Mimir before the firing block and
   gives you an abort window:

   ```bash
   mayanode tx mayachain mimir ScheduledMigration <future_block_height>
   ```

3. **Watch the firing block.** Verify expected state changes via
   the relevant queries and the migration's emitted events.

4. **In the very next release,** clear the `processMigration` body
   back to `return nil` (see Author workflow above).

5. **Optional cleanup:** set the Mimir back to `-1` to mark the
   dispatcher explicitly dormant:

   ```bash
   mayanode tx mayachain mimir ScheduledMigration -1
   ```

# Edges and footguns

- **Past-height schedule silently no-ops.** The dispatcher uses a
  strict `==` check; a height already in the past will never match.
  If you intend to schedule for block `5_000_000` and you typo
  `500_000`, the Mimir is set successfully and the migration never
  runs. **Mitigation:** double-check the height against
  `mayanode query mayachain block` before submitting.

- **Same-block firing is possible.** If you set the Mimir to the
  _current_ block height, the body fires in the same block as the
  Mimir transaction (`DeliverTx` runs before `EndBlock`). There is no
  abort window. **Always schedule into the future.**

- **No on-chain "fired" flag.** Re-firing prevention relies entirely
  on the next release clearing the body. If two consecutive releases
  both ship the populated body, an admin re-arming the Mimir to a
  fresh future height will replay the body.

- **State already finalized when the body runs.** The dispatcher is
  the **last** call in `EndBlock`. By the time `processMigration`
  runs, these have already committed for the current block:

  | Already committed       | Implication for the body                              |
  | ----------------------- | ----------------------------------------------------- |
  | `ValidatorMgr.EndBlock` | Validator-set changes lag by 1 block.                 |
  | `TxOutStore.EndBlock`   | New TxOutItems queue for the _next_ block (intended). |
  | `GasMgr.EndBlock`       | Cannot adjust this block's reported gas.              |
  | `emitEndBlockTelemetry` | State changes are absent from this block's telemetry. |

- **`EndBlock` errors do not roll back state.** A body that errors
  halfway through leaves partial state committed. Idempotency and
  `SafeSub` are the defenses; design the body so a re-run after a
  partial failure converges to the intended state.

# Architecture

Three layers, all in `x/mayachain/`:

1. **Mimir key** — `MimirKeyScheduledMigration = "ScheduledMigration"`
   in `constants/constants.go`.
2. **Build-tag-agnostic dispatcher** — `manager_scheduled_migration.go`
   reads the Mimir, compares to current height, dispatches to
   `processMigration`. Wired via the `Manager` interface, the `Mgrs`
   struct, the `BeginBlock` factory path, and as the last call in
   `module.go EndBlock`.
3. **Build-tagged `processMigration`** — empty stubs for chaosnet
   and stagenet (populate per-release); sentinel-write bodies for
   regtest and mocknet so unit tests and the regression suite can
   assert the dispatcher fired exactly once.

# Test coverage

Unit tests in `manager_scheduled_migration_test.go` (build-tagged
`mocknet || regtest || testnet`):

- `TestScheduledMigrationTriggersAtCorrectHeight` — fires exactly
  when `BlockHeight == scheduledHeight`, no-op before.
- `TestScheduledMigrationNoOpWhenUnset` — Mimir never set; every
  `EndBlock` is a no-op.
- `TestScheduledMigrationNegativeHeightNoOp` — Mimir explicitly
  set to `-1`; dispatcher's `<= 0` short-circuit skips.

Regression suite at `test/regression/suites/scheduled-migration/`
boots a regtest chain, sets `ScheduledMigration=5` via `tx-mimir`,
advances blocks one at a time, and asserts the sentinel is unset
before the firing height, set at the firing height, and unchanged
after (no re-fire on the same value).
