# tools/dry-run-v133

Offline, read-only harness for the v133 CACAO recovery store migration
(`migrateStoreV133` at `x/mayachain/manager_store_chaosnet_v133.go`).

## Safety rails

- No comet, no p2p, no ABCI listener. The binary opens the LevelDB
  directly through the same code path a validator uses (via
  `app.New(...)`) but never calls `StartCmd` or any listener.
- Every write the migration performs lands in a `CacheMultiStore` whose
  write function is never invoked. The underlying `application.db` is
  byte-identical before and after.
- `//go:build dryrunv133` on every file that participates. The binary is
  not compiled into any validator artifact; `go build ./...` skips it
  and `go build -tags dryrunv133 ./...` includes it.
- LevelDB's exclusive OS lock means a running mayanode will refuse to
  yield the DB, so if `mayanode start` is up, this tool aborts on open.

## Build

Requires the same CGO libraries as a normal mayanode build (`lib/libzec.a`,
`lib/libradix_engine_toolkit_uniffi.a`). Same shape as `make build`:

```sh
CGO_LDFLAGS="-static-libgcc -static-libstdc++ -Wl,--allow-multiple-definition \
  $(pwd)/lib/libzec.a $(pwd)/lib/libradix_engine_toolkit_uniffi.a \
  -lm -ldl -lpthread" \
CGO_ENABLED=1 \
go build -tags dryrunv133 -o ./bin/dry-run-v133 ./tools/dry-run-v133
```

## Run

```sh
./bin/dry-run-v133 --home=/path/to/mayanode/home --label=run1 > run1.json
./bin/dry-run-v133 --home=/path/to/mayanode/home --label=run2 > run2.json

# determinism: reports must match, ignoring the label, timestamp, and runtime
jq 'del(.label, .timestamp, .runtime_seconds)' run1.json > /tmp/a.json
jq 'del(.label, .timestamp, .runtime_seconds)' run2.json > /tmp/b.json
diff /tmp/a.json /tmp/b.json          # (a) full report byte-diff
jq -r .post_migration_cache_state_hash_sha256 run1.json  # (b) hash-only check
jq -r .post_migration_cache_state_hash_sha256 run2.json
```

The two runs happen **sequentially**, not in parallel. LevelDB acquires
an exclusive OS lock, so two concurrent processes against the same
`application.db` cannot both open it. Determinism is proven by re-open →
re-read → re-run producing byte-identical output.

## Flags

- `--home` — parent of `data/application.db` (e.g. `~/.mayanode`).
- `--height` — override the block height in the mock header (default:
  latest committed height on the snapshot).
- `--chain-id` — chain-id stamped in the mock header (default:
  `mayachain-mainnet-v1`).
- `--target-version` — `mgr.currentVersion` under which the migration
  runs (default: `1.133.0`).
- `--pretend-halted` — seed `HaltChainGlobal=1` mimir inside the cache
  before running the migration. Use ONLY if the snapshot pre-dates the
  real halt being set on mainnet. Cache-only; disk untouched.
- `--label` — string echoed into the report; use `run1` / `run2` for the
  determinism check.
- `--log` — `info|debug|error|off`. `off` is quiet.
- `--json-only` — silence stderr entirely; emit only the JSON on stdout.

## Report shape (top level, see `report` struct in main.go)

```text
label, timestamp, home_path, chain_id, height, target_version,
snapshot_latest_committed_height,
migration_ok, migration_error?, runtime_seconds, model,
pools[27]: {asset, class, balance_cacao_before/after/delta,
            balance_asset_before/after/delta,
            pending_inbound_cacao_after,
            pin_cacao_add, pin_cacao_sub, pin_asset_sub, pin_final_cacao},
arb_link_pool: {before/after fields},
attacker_cacao_before/after, asgard_cacao_before/after,
total_supply_before/after, supply_delta_signed,
Y_attacker_burn, burn_30M, link_bc_burn, physical_burn_total_from_asgard,
M_mint_gap_plus_link_bc, honest_lp_make_good_K,
BC_sum_27pool_cacao, PEND_sum_pending_inbound, GAP_derived,
S9_pool_sum_plus_pending_after, S9_asgard_after, S9_invariant_holds,
post_migration_cache_state_hash_sha256
```

The last field is the determinism witness — a SHA-256 over the sorted
post-migration state the migration touches (all 27 pool balances, the
ARB.LINK pool, attacker + asgard bank balances, supply, M/Y/K, S9
invariant flag). Two runs against the same snapshot MUST produce the
same hex here.
