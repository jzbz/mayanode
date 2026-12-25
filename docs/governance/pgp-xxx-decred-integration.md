# PGP-xxx: Decred (DCR) Native Layer-1 Integration

|                         |                                                                                                                     |
| ----------------------- | ------------------------------------------------------------------------------------------------------------------- |
| **Number**              | TBD (to be confirmed by a maintainer in the draft merge request; never reused)                                      |
| **Author(s)**           | jzbz                                                                                                                |
| **Sponsor**             | TBD (node address suffix and block height of `ACCEPT_PGP-xxx` vote)                                                 |
| **Type**                | Code                                                                                                                |
| **Status**              | Draft                                                                                                               |
| **Created**             | 2026-12-19                                                                                                          |
| **Discussion**          | TBD (link to the dedicated PGP thread once sponsored)                                                               |
| **Vote keys / release** | `ACCEPT_PGP-xxx` = `1`; target release `v1.137.0` (`common/chain_activation.go`)                                    |
| **Result**              | TBD                                                                                                                 |

## 1. Summary

Integrate **Decred (`DCR`)** natively as a Layer-1 UTXO chain on MAYAChain (`DCR.DCR`, 8 decimals, `1 DCR = 100,000,000 atoms`), activated behind the rolling-upgrade activation table (`common/chain_activation.go`) at network version **`1.137.0`**. The integration adds a standalone pure-Go Bifrost chain client (`bifrost/pkg/chainclients/decred/`) built directly on official `github.com/decred/dcrd` modules (zero Rust FFI / zero Cgo), a single-container `decred-daemon` chart (`dcrd --txindex`, ~25–30 GB disk, 2–4 GB RAM), a two-layer defense against Decred's hybrid PoW/PoS stakeholder block disapproval (`VoteBits`), and full native 255-byte `OP_RETURN` memo support.

## 2. Motivation

Maya Protocol has established itself as the premier cross-chain native liquidity venue for sovereign, UTXO-based Layer-1 assets (`BTC`, `ZEC`, `DASH`, `BCH`, `ADA`). Decred shares the same self-sovereign, community-governed ethos and brings several concrete advantages to MAYAChain:

- **Mature, Decentralized Hybrid PoW/PoS L1:** Launched in February 2016 (10+ years of uninterrupted mainnet history, ~1.14M blocks), combining BLAKE3 Proof-of-Work with a live ~40,960-ticket Proof-of-Stake voting layer (post-DCP-0012 subsidy split: 1% PoW / 89% PoS / 10% decentralized treasury).
- **Minimal Validator Footprint:** A full `dcrd --txindex` node uses ~25–30 GB of disk (`50Gi` PVC) and 2–4 GB of RAM — roughly one-tenth the storage of Maya's `zebra-daemon` (`500Gi`) or `cardano-daemon` (`300Gi`, 4 containers).
- **Best-in-Class UTXO `OP_RETURN` Capacity:** `dcrd` natively relays 0-atom version-0 `OP_RETURN` outputs up to 256 bytes (`MaxDataCarrierSizeV0 = 256`, capped at 255 bytes in MAYAChain to stay on canonical 1-byte `OP_PUSHDATA1`), more than 3× BTC/DASH/transparent-ZEC's 80-byte limit. Complex Maya memos — including swaps directly between `DCR` and shielded Zcash Unified Addresses (`u1...`) or Cardano Shelley addresses (`addr1...`) with streaming parameters and affiliates — fit cleanly in a single prunable `OP_RETURN`.
- **Zero Custom TSS / FFI Maintenance Burden:** Decred standard `Ds...` P2PKH addresses use secp256k1 ECDSA and plug directly into MAYAChain's existing `go-tss` ECDSA signing stack, while `decred/dcrd` is written in pure Go and compiles directly into `mayanode` with zero native library builds.

## 3. Specification

Full chain behavior and operator runbook are specified in [`docs/chains/decred.md`](../chains/decred.md). Key protocol parameters:

- **Chain & Gas Asset:** `common.DCRChain = Chain("DCR")`, `common.DCRAsset = Asset{Chain: DCRChain, Symbol: "DCR", Ticker: "DCR"}`, `8` decimals, no asset short code (matching v1.136.0 chains `BCH`, `BSC`, `TRON`, `SOL`).
- **Activation Version:** `1.137.0` in `common/chain_activation.go`. All unversioned predicates in `common/chain.go` and `common/pubkey.go` gate on `c.IsActivated()`; versioned address parsing (`NewAddressV137`, `IsChainV137`, `getChainV137`, `getNetworkV137`) and store migration (`migrateStoreV137DCRAliases`) activate at `1.137.0`.
- **Cryptographic Hashing & Vault Address Derivation:** Decred uses 14-round BLAKE-256 (`BLAKE-256r14`) for `TxHash()`, `BlockHash()`, `OP_HASH160 = RIPEMD160(BLAKE256(x))`, double-BLAKE-256 Base58Check checksums, and `CalcSignatureHash`. `PubKey.GetAddress(DCRChain)` derives `Ds...` (MainNet/StageNet), `Ts...` (TestNet), and `Rs...` (MockNet/RegNet) directly from raw 33-byte compressed `pk.Bytes()` via `stdaddr.NewAddressPubKeyEcdsaSecp256k1V0Raw` (never `pk.Address().Bytes()`).
- **Accepted Destination Addresses:** Canonical version-0 P2PKH ECDSA (`Ds...`/`Ts...`/`Rs...`) and P2SH (`Dc...`/`Tc...`/`Rc...`) only. Ed25519 (`De...`), Schnorr (`DS...`), bare P2PK (`Dk...`), and stake/treasury scripts are rejected.
- **Script Version & Dual Tree Invariants:** Only `TxTreeRegular` (`B.RawTx`, excluding coinbase and ignoring `B.RawSTx`) and `vout.Version == 0` outputs are observed, indexed, or counted for solvency.
- **Two-Layer `VoteBits` Defense:**
  1. **Layer 1 (Approval-Bound Scanning):** `GetHeight()` returns `max(0, bestHeight - 1)`. `FetchTxs(h)` verifies voting block `V = B[h+1]`, records `BlockMeta[h].BlockHash = V.Hash` and `PreviousHash = V.PreviousHash` so any PoW reorg or voting-block replacement triggers `processReorg`/`reConfirmTx`, and emits zero observations if `(V.VoteBits & 0x0001) == 0`.
  2. **Layer 2 (`CheckObservationFinality`):** Implements `observer.finalityChecker` using bounded non-blocking async lookups (`defaultConfirmationLookupTimeout = 1s`, matching `bitcoincash`) that verify `header(C).Confirmations >= 1`, `header(C.NextHash).Confirmations >= 1`, `(header(C.NextHash).VoteBits & 0x0001) == 1`, and `approvedConfs >= confirmationRequired`, untracking dropped transactions on `TxStatusErrata`.
- **Confirmation Parameters (Launch Defaults):**
  - Denominator: deterministic total block subsidy (`standalone.SubsidyCache.CalcBlockSubsidy(height)`, ~4.95 DCR across PoW+PoS+Treasury; `DefaultCoinbase() = 5.0`), never miner-controlled fees and never the 1% PoW-only coinbase.
  - `bifrost.chains.dcr.min_confirmations = 1` (on top of 1-block PoS vote delay = 2 blocks above inclusion / 2 PoS-approved blocks / 3 raw blocks ≈ 15 min).
  - `ConfMultiplierBasisPoints-DCR = 100000` (10× total subsidy ≈ 50 DCR per confirmation).
  - `MaxConfirmations-DCR = 2` (2 blocks above inclusion = 1 PoS vote + 1 extra = 3 raw blocks ≈ 15 min).
  - `querier_quotes.go`: `confFloor = 2`, `MaxConfirmations-DCR` cap enforced (matches Bifrost total blocks above inclusion).
- **Fee & Dust Policy:**
  - `DustThreshold() = 10_000` atoms (`0.0001 DCR`, safely above `dcrd`'s 6,030-atom P2PKH dust rule; outputs `< 10,000` atoms ignored).
  - `DefaultMinRelayFeeAtomsPerKB = 10_000` atoms / 1,000 B (`10 atoms/byte`, daemon-independent constant).
  - `EstimateAverageTxSize = 1500` bytes (so `MaxGas = (3/2) × 1500 × feeRate = 22,500` atoms at `10 atoms/B` covers up to 10-input P2PKH outbounds above `dcrd`'s minimum relay fee).
  - `min_sats_per_byte = 10`, `max_sats_per_byte = 500`.
  - Low-S consensus normalization (`s.IsOverHalfOrder() → s.Negate()`), `ecdsa.Verify`, and full `txscript.NewEngine` execution (NULLFAIL fatal) on every signed input prior to broadcast (`sendrawtransaction <hex> true`).
- **UTXO Backend (Option 1 — Single Container):** Single `decred/dcrd` container built from pinned `release-v2.1.7` source commit `e07b56553d6d6af84aa139e33b4f6368c55c9d2d` (`--txindex`, HTTPS TLS `rpc.cert` with `--altdnsnames`) paired with Bifrost's local LevelDB `vaultUTXOStore` (with dynamic vault-age, chunked/resumable `BackfillVaultsFrom` and fail-closed solvency backfill) and bounded-parallel consensus O(1) `gettxout <txid> <vout> 0 false` verification (mirroring Maya's Cardano `vault_utxos.go`). Signer-cache recovery under `SkipSignerCacheDCR` uses `SignTxCacheCheck`, `SetSignedWithTTL`, and `core.VerifyTxPresence` (`VoteBits`-aware).
- **Memos:** Outbounds capped at `MaxMemoLength = 255` bytes (canonical `OP_PUSHDATA1` inside `dcrd`'s 256-byte `MaxDataCarrierSizeV0`). Inbounds concatenate version-0 0-atom `OP_RETURN` outputs in output order up to MAYAChain's 512-byte `MaxMayaMemoSize` (ignoring non-zero-value `OP_RETURN` outputs). Non-printable ASCII bytes outside `0x20..0x7e` are treated as empty memo (incrementing `observer_errors_total{error_name="memo_non_printable"}`) so deposits are refunded rather than stranded.

## 4. Rationale and alternatives

- **UTXO backend (Single-container `dcrd --txindex` + LevelDB `vaultUTXOStore` vs. dual-container watch-only `dcrwallet` sidecar vs. `dcrdata-rs` indexer):** Single-container `dcrd --txindex` + `vaultUTXOStore` + `gettxout` keeps validator ops to one official `decred/dcrd` binary (~25–30 GB) with zero wallet bootstrap or `importpubkey` rescan races. Watch-only `dcrwallet` remains a documented fallback if node operators prefer `RegisterPublicKey` + `listunspent`.
- **Max memo length (`255` vs. `256` bytes):** Capping at `255` bytes avoids the single-byte `OP_PUSHDATA2` encoding edge case at 256 bytes while accommodating every Maya swap/LP/shielded-ZEC/Cardano memo in a single canonical `OP_PUSHDATA1` output.
- **No asset short code:** Follows Maya's `v1.136.0` convention (`BCH`, `BSC`, `TRON`, `SOL`) and avoids collision with `DASH` (`d`/`dd`); 255-byte `OP_RETURN` memos make short codes unnecessary for `DCR`.

## 5. Impact

- **Node Operators:** Adds one lightweight `decred-daemon` pod (`dcrd --txindex`, `50Gi` PVC, 2–4 GB RAM, `disabled: true` by default until `1.137.0` activation).
- **LPs & Bond Providers:** Opens native `DCR.DCR` ↔ `MAYA.CACAO` dual and asymmetric liquidity pools, expanding cross-chain volume across Maya's UTXO/privacy lineup.
- **Users & Front Ends:** Enables native L1 swaps between `DCR` and `BTC`/`ZEC`/`DASH`/`ADA`/`BCH`/`ETH`/`CACAO`/etc. Day-1 wallet UX is supported via Decred Koban (`decred:` URI + `OP_RETURN` + Trezor/Ledger), SwapKit/XChainJS (backed by `dcr-ts` and redundant `data.dcr.pw`/`dcrdata.org` APIs), and `dcrwallet` CLI (`fundrawtransaction`); Vultisig integration is planned once `trustwallet/wallet-core`'s `src/Decred/` module is patched for `output_op_return` memos and canonical `transaction_id` hashing (note that the separate Trust Wallet consumer app discontinued native DCR support on 2026-09-15).
- **Midgard:** Zero schema or core indexer changes required.

## 6. Security considerations

- **Stakeholder Disapproval (`VoteBits`):** Mitigated by the two-layer defense (Layer 1 approval-bound scanner + voting-block `BlockMeta`; Layer 2 non-blocking `CheckObservationFinality` checking `header(C.NextHash).VoteBits & 1 == 1`) plus `VoteBits`-aware `VerifyTxPresence` for `SkipSignerCacheDCR`, verified against a live 7-scenario `dcrd v2.1.7` regnet `chaingen` disapproval, cold-backfill, and consolidation suite.
- **Script Version & Tree Spoofing:** Strictly enforcing `vout.Version == 0` and scanning `B.RawTx` only prevents anyone-can-spend non-zero script-version deposits and stake-tree spoofing.
- **PubKey Derivation Burn Prevention:** Explicitly computing `RIPEMD160(BLAKE256(pk.Bytes()))` via `stdaddr.NewAddressPubKeyEcdsaSecp256k1V0Raw` (tested explicitly against SHA-256 inequality) prevents unspendable Asgard vaults.
- **TSS Keysign Determinism & Concurrency:** Pinning `DefaultMinRelayFeeAtomsPerKB = 10_000`, `min_confirmations`, `min_sats_per_byte`, `max_sats_per_byte`, deterministic `(height, txid, vout)` UTXO selection, and exporting `GetVaultLock(vaultPubKey string) *sync.Mutex` prevents keysign splits and outbound/consolidation races.
- **Rolling-Upgrade Safety & Halts:** Every unversioned predicate gates on `common/chain_activation.go`; `migrateStoreV137DCRAliases` purges invalid pre-activation `DCR` MAYAName aliases; `DCR` is excluded from `haltchain_known_thorchain_chains`; `HaltDCRChain`, `HaltDCRTrading`, `HaltSigningDCR`, and `PauseLPDCR` launch locked until pool seeding.

## 7. Implementation and feasibility

Implementation touches standard, well-isolated surfaces in `mayanode` and `node-launcher`:

- `mayanode/common/`: `chain_activation.go`, `chain.go`, `asset.go`, `address.go` (`V137`), `pubkey.go`, plus activation/address/pubkey/fuzz tests.
- `mayanode/x/mayachain/`: `support_chains_*_{v136,current}.go`, `manager_store_v137_dcr.go`, `handler_add_liquidity.go`, `querier_quotes.go`.
- `mayanode/bifrost/`: standalone `pkg/chainclients/decred/` (`rpc/`, `core/`, `client.go`, `signer.go`, `tss_signable.go`, `key_sign_wrapper.go`, plus adapter unit tests), `loadchains.go`, `exinfo/reporter_solvency.go`, `config/{config.go,default.yaml}`, `build/docker/{docker-compose.yml,mocknet/decred/}`, plus `test/simulation/pkg/decred/` and `test/regression/suites/dcr/`.
- `node-launcher`: `ci/images/decred-daemon/` (pinned `dcrd` `release-v2.1.7` commit `e07b56553d6d6af84aa139e33b4f6368c55c9d2d`), `decred-daemon/` Helm chart (`50Gi` PVC, TLS `rpc.cert`), `bifrost/`, `mayanode-stack/`, `scripts/core.sh`.

All required `decred/dcrd` Go sub-modules (`wire`, `txscript/v4`, `chaincfg/v3`, `dcrjson/v4`, `rpc/jsonrpc/types/v4`, `blockchain/standalone/v2`) are pure Go and compile cleanly against `mayanode`'s existing `secp256k1/v4@v4.2.0` replace directive. Verified on an x86_64 Linux desktop with `-race`: `decred/rpc` (`95.8%`), `decred/core` (`85.5%`, combined `86.9%`), live 7-scenario `dcrd v2.1.7` regnet disapproval/backfill/consolidation suite, live `regnet-voter` + `test/simulation/pkg/decred/wallet` E2E (`255`-byte `OP_RETURN`), `test/regression/suites/dcr/` YAML suites, and live read-only mainnet SDK smoke tests against `data.dcr.pw` and `dcrdata.org` (`@xchainjs/xchain-decred` and SwapKit `Chain.Decred`). Requires a `v1.137.0` release and Maya CI verification (including `tss-lib-private` build access).

## 8. Voting

- **Sponsorship:** Any 1 Active node casts `ACCEPT_PGP-xxx = 1` once a maintainer confirms the PGP number.
- **Discussion Window:** Minimum 14 days from sponsorship.
- **Acceptance Threshold:** At least two-thirds (rounded up) of Active nodes holding a standing vote of `ACCEPT_PGP-xxx = 1` at `/mayachain/mimir/nodes_all` when the vote window closes.
- **Operator Command:**
  ```bash
  mayanode tx mayachain mimir ACCEPT_PGP-xxx 1 --from <node_key> --chain-id mayachain-mainnet-v1
  ```
- **Admin Mimir Keys at Launch:** Pre-release lock via `HaltDCRChain=1`, `HaltDCRTrading=1`, `PauseLPDCR=1`, `ConfMultiplierBasisPoints-DCR=100000`, `MaxConfirmations-DCR=2` (following [`docs/chains/decred.md`](../chains/decred.md)).

## 9. Duration, success measures and renewal

Code integration (not time-limited). Post-launch health is tracked through standard MAYAChain pool depth, solvency reports, swap volume, and active LP participation.

## 10. Disclosure of interests

The author is a Decred ecosystem developer and maintainer of Decred tooling (`dcr-ts`, `dcr-koban`, `data.dcr.pw`, `dcroxide`) and benefits from broader native liquidity and cross-chain utility for Decred.

## 11. References

- [`docs/chains/decred.md`](../chains/decred.md)
- [`docs/chains/bitcoincash.md`](../chains/bitcoincash.md)
- [`docs/newchain.md`](../newchain.md)
- [`decred/dcrd`](https://github.com/decred/dcrd)
- [`decred/dcrwallet`](https://github.com/decred/dcrwallet)

## 12. Changelog

- **2026-12-19:** Initial Draft PGP created.
- **2026-12-20:** Pinned `dcrd` to `release-v2.1.7` (`e07b56553d6d6af84aa139e33b4f6368c55c9d2d`) source build with HTTPS TLS; added `SignTxCacheCheck`/`SetSignedWithTTL`/`VerifyTxPresence`, cold-join `BackfillVaults`, strict round-7 checkpoint non-rebuild safety, mocknet `regnet-voter`, `test/simulation/`, and `test/regression/`; expanded `decred/rpc` + `decred/core` coverage to `95.8%` / `85.5%` (`86.9%` combined) and verified the live 7-scenario `dcrd v2.1.7` regnet suite plus live mainnet SDK smoke tests.
