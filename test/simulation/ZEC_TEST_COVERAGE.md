# ZEC test coverage and THORNode parity

## Scope

Reference: THORNode develop commit
`3e480170f548d27c2a4c2f56a1083f1be3d4b5f6`, including
[MR 5058](https://gitlab.com/thorchain/thornode/-/merge_requests/5058).
The port adapts the existing tests to MAYA's v5 transactions, shielded receivers,
historical MAYA heights, and current retry policy. These additions change test
harnesses only; they add no consensus state. The optional cluster scenario below
uses existing mocknet configuration and external mining/broadcast controls.

| THORNode case                                                                              | MAYA coverage                                                                               | Adaptation                                                                                                                                       |
| ------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------ |
| Shared expiry and checkpoint retry (`utxo/zcash_expiry_test.go`)                           | `bifrost/pkg/chainclients/zcash/signer_lifecycle_test.go`: shared-seed and checkpoint tests | Transparent, Sapling and full UA; fresh client and reopened database; unavailable seed history; live TSS height and matching digests             |
| Static fee refresh                                                                         | `network_fee_test.go`: heartbeat and failed fee-post tests                                  | Ten-block MAYA heartbeat; changed fees report immediately; failed post does not advance the cached rate                                          |
| Invalid historical seed / local-tip independence                                           | `tx_lifecycle_test.go` and `signer_lifecycle_test.go`                                       | Committed MAYA height and historical version; no local-tip fallback                                                                              |
| Expiry before/during signing                                                               | `signer_lifecycle_test.go`: pre-sign matrix and post-sign failure cases                     | Fresh/restored transparent, Sapling and UA; no keysign at/past expiry; unknown post-sign status preserves bytes                                  |
| Last-valid block and reservation pruning                                                   | `signer_lifecycle_test.go and temporal_storage_expiry_test.go`                              | Serialized expiry plus ten ZEC blocks; mined/unmined/uncertain lookup, durable transaction identity and restart                                  |
| Expired broadcast reconciliation                                                           | `TestExpiredBroadcastReconcilesCanonicalIdentity`                                           | Real Rust-built transparent, Sapling and UA payloads; confirmed/absent/ambiguous responses and canonical ZIP-244 ID                              |
| Terminal expiry in signer                                                                  | `bifrost/signer/sign_expiry_test.go`                                                        | Retirement, store deletion failures, no automatic observation, saved bytes before broadcast                                                      |
| Reservation restart and atomicity                                                          | `bifrost/pkg/chainclients/shared/utxo/temporal_storage_expiry_test.go`                      | Persisted ownership, restart, pruning and failed storage writes; address-independent coverage                                                    |
| Isolated funding with lost acceptance (`test/simulation/pkg/utxo/zec_integration_test.go`) | Same relative file, `TestZecIsolatedFunding`                                                | Forty distinct transfers, two exact 100-ZEC balances; HTTP proxy hides an accepted response and first lookup, requiring identical bytes on retry |
| MAYA shielded extension                                                                    | Same integration test                                                                       | Four additional Sapling/full-UA receipts, exact decrypted values, lost acceptance for each payload and Rust-derived canonical IDs                |
| MAYA shielded-source extension                                                             | `chain/zec/go/e2e_retry_test.go`                                                            | Real Sapling and Orchard round trips; both sends lose acceptance responses; exact proof replay, confirmed payment and replay after confirmation  |
| MAYA actor retry extension                                                                 | `test/simulation/actors/zec_shielded_retry_test.go`                                         | Saved payload survives operation failure; retry bypasses witness/proof rebuilding; confirmation retry does not broadcast again                   |

See the [ZEC 1.133 rollout notes](../../chain/zec/README.md#zec-1133-signing-rollout)
for upgrade order, cleanup policy, and earlier MR test deployments.

## Intentional differences

- After 1.133 activation, MAYA expires outbound attempts after 35 ZEC blocks.
  Before activation fresh payments retain the released zero expiry; new
  consolidations wait for activation. A golden vector captured from the
  v1.132.4 Go builder checks the pre-activation digest and seed.
- Signing and broadcasting stop when the local tip reaches expiry. Retirement,
  cache clearing and reservation pruning require expiry plus ten ZEC blocks and
  a reliable lookup showing the original unmined. A mined original records a
  successful-payment cache marker before releasing its reservation. Uncertain
  lookups retain evidence.
- Legacy reservations and spent markers with missing/zero expiry retain the
  released configurable age rule (default 72 blocks). This inherited exception does not prove a legacy
  transaction invalid. Saved zero-expiry checkpoints replay exactly; a saved
  consolidation journal is not deleted by age pruning.
- Restoring an unsigned Sapling checkpoint may regenerate the randomized Sapling
  binding signature. Tests compare every other serialized field, canonical
  ZIP-244 identity, transparent signing digests, expiry and decrypted payment.
  The test signer uses deterministic ECDSA; independent real TSS authorizations
  may also differ without changing the candidate. Retrying an already-signed
  transaction must preserve **all** bytes.
- After NU6.3, the ordinary simulation uses a usable Sapling receiver in a full
  UA. Orchard funding remains in the E2E setup: fund before activation, spend
  after activation. The standard simulation activation schedule is unchanged.

## Running the optional live tests

From the repository root, with Docker and the matching committed native libraries:

```sh
sh test/simulation/zec_integration_test.sh
GOTOOLCHAIN=go1.24.0 sh chain/zec/go/e2e_full_test.sh
```

The first command owns one uniquely named Zebra container, binds an automatically
assigned localhost RPC port, and cleans up that container on exit. It uses the
existing simulation startup script and simulation archive. To supply your own
**fresh isolated** Zebra using that miner and schedule, set
`ZEC_SIM_INTEGRATION_RPC_URL` and run `TestZecIsolatedFunding` with the repository's
simulation CGO flags. Without that variable the integration test skips.

The second command requires Rust 1.98.x and a `protoc` with proto3 optional-field
support. Older `protoc` installations can use a `PROTOC` wrapper that adds
`--experimental_allow_proto3_optional`. It runs all four Rust/Go FFI round trips. Its Go flows also inject
lost acceptance and lookup responses. It builds the existing Rust `e2e` feature
for the test-only activation override and never replaces the production or
simulation archives. Its existing Compose setup uses ports 18232/18233.
Both live harnesses are optional developer checks, not additional CI gates.

### Unconfirmed expiry through replacement payment

With a local mocknet image built from the working tree:

```sh
ZEC_SCENARIO=expiry THOR_BLOCK_TIME=1s ZEC_BLOCK_TIME=1 \
  ./test/simulation/zec_churn/launch.sh
```

This optional four-validator scenario holds a transparent Asgard payment until
its 35-block expiry plus the ten-block retirement margin. It verifies expiry-specific retirement and removal from
signer storage, Zebra's rejection of the original bytes for expiry, normal MAYA
rescheduling at 300-block intervals, a fresh signed replacement, and exactly one
confirmed and observed payment after two further signing periods. The captured
attempt must match the requested inbound hash, recipient and shared vault.
See [the harness README](zec_churn/README.md) for the isolated fixture settings
and saved evidence. This scenario is not a CI gate.

Set ZEC_EARLY_DROP=1 with the same expiry command to exercise the shared
signer dropping the item after 150 MAYA blocks while ZEC mining stays paused.
The harness verifies that its reservation persists across a rolling Bifrost restart,
then mines past expiry plus ten, checks background cleanup directly in the
database, and requires the normal replacement payment.

The accepted-but-unmined cache case is covered by RPC-backed client tests,
including reopened databases; the live cluster gate rejects the original
broadcast. The TSS recovery tests inject an unavailable leader using the
existing selection rule and exercise overlapping calls across a 20-block
boundary. They do not simulate a real network partition.

## Deferred coverage

The live expiry scenario keeps validator membership fixed and uses a transparent
recipient. Combining expiry with validator churn or shielded replacement payments remains
outside that scenario. A transaction accepted into Zebra's mempool and then
expiring unmined is not covered by the live cluster gate.

The existing policy overlap also remains: 35 ZEC blocks are approximately
44 minutes, while 300 MAYA blocks are approximately 25 minutes. Tests added here
do not change rescheduling policy or prove that a replacement waits until every
original transaction is invalid.
