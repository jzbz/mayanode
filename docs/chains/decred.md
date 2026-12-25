# Decred (DCR)

Decred is a hybrid Proof-of-Work / Proof-of-Stake UTXO chain. Its gas asset is
`DCR.DCR` (8 decimals, `1 DCR = 100,000,000 atoms`). It is activated at network
version **1.137.0** (`common/chain_activation.go`): below that version every
chain predicate, the address parser, and `PubKey.GetAddress` treat `DCR` as an
unknown chain, exactly as a 1.136 binary does, and bifrost does not scan,
observe, or keygen DCR.

## Addresses

- Only canonical version-0 **ECDSA secp256k1 P2PKH** (`Ds…` on mainnet/stagenet,
  `Ts…` on testnet3, `Rs…` on regnet/mocknet) and **P2SH** (`Dc…` / `Tc…` / `Rc…`)
  Base58Check addresses with double-BLAKE-256 checksums are accepted (`IsChainV137`,
  `NewAddressV137`).
- Rejected: Ed25519 P2PKH (`De…`/`Te…`/`Re…`), Schnorr P2PKH (`DS…`/`TS…`/`RS…`),
  bare P2PK (`Dk…`/`Tk…`/`Rk…`, which has a non-canonical Ed25519 identifier
  alias), cross-network addresses, and stake/treasury scripts (`0xba..0xbd`,
  `0xc1..0xc3`).
- **Vault address derivation (`common/pubkey.go`):** Decred `OP_HASH160` is
  `RIPEMD160(BLAKE256(pk))` (14-round BLAKE-256r14), never Bitcoin's
  `RIPEMD160(SHA256(pk))`. Vault addresses are derived directly from raw 33-byte
  compressed `pk.Bytes()` via `stdaddr.NewAddressPubKeyEcdsaSecp256k1V0Raw`
  (never `pk.Address().Bytes()`).
- A DCR LP asset address must satisfy `IsChain(common.DCRChain, version)`
  (`validateV137` in `handler_add_liquidity.go`).
- The 1.137.0 store migration (`migrateStoreV137DCRAliases`) deletes any
  pre-activation MAYAName `DCR` aliases that fail `IsChainV137`, because prior
  to activation `IsChain` accepted arbitrary strings for unknown chains.

## Inbounds

- Send DCR to the `inbound_addresses` address (`Ds…`) with the ASCII memo in
  one or more version-0 **0-atom** `OP_RETURN` (`STNullData`) outputs. Outbounds
  are capped at **255 bytes** (`MaxMemoLength = 255`, staying within canonical
  `OP_PUSHDATA1` inside `dcrd`'s 256-byte `MaxDataCarrierSizeV0`); inbounds
  concatenate multiple 0-atom version-0 `OP_RETURN` outputs in output order up
  to MAYAChain's 512-byte `MaxMayaMemoSize` (non-zero-value `OP_RETURN` outputs
  are ignored).
- Every output is checked for **`vout.Version == 0`**. In Decred consensus any
  non-zero script version succeeds unconditionally (anyone-can-spend); outputs
  with `vout.Version != 0` are never credited, parsed as memos, or counted in
  solvency.
- Only regular-tree transactions (`TxTreeRegular`, `B.RawTx` excluding coinbase)
  are scanned. Stake-tree transactions (`TxTreeStake`, `B.RawSTx`) are ignored.
- Because `dcrwallet` randomizes change output positions, vault outputs and
  `OP_RETURN` outputs are scanned independently across all `vout` entries.
- Multiple version-0 `STNullData` outputs are concatenated in output order. If
  any byte in the extracted memo falls outside printable ASCII (`0x20..0x7e`),
  the memo is read as empty (incrementing
  `observer_errors_total{error_name="memo_non_printable"}`) so the deposit is
  observed and refunded instead of stranded in the vault.
- The sender is `vin[0]`'s funding output, which must be a single-key version-0
  P2PKH or P2SH output; multi-sig or stake-tree inputs are ignored.
- Dust (`< 10,000` atoms = `0.0001 DCR`) is ignored (for inbounds, `VaultUTXOStore`
  indexing, and solvency balances; outputs `>= 10,000` atoms are accepted).
- Inbounds are observed from vote-approved blocks only (no 0-conf). Vault spends
  in the mempool are tracked in a mempool deck so MAYAChain recognizes broadcast
  outbounds before mining.

## Hybrid PoW/PoS Block Approval (`VoteBits`)

In Decred, block `B[h]`'s `TxTreeRegular` is unvoted when mined and is approved
or disapproved by the PoS ticket votes in its child block `B[h+1]`
(`B[h+1].VoteBits & 0x0001`). If bit 0 is `0`, `B[h]` remains in the main chain
(its header hash is unchanged), but every regular transaction in `B[h]` is
invalidated and returned to the mempool. Furthermore, `dcrd --txindex` keeps
reporting disapproved transactions with positive `confirmations` in
`getrawtransaction` until they are re-mined.

Bifrost defends against stake disapproval with two independent layers:

1. **Layer 1 — Approval-Bound Scanning & Voting-Block `BlockMeta`:**
   - `GetHeight()` returns `max(0, bestHeight - 1)` so an unvoted tip block is
     never scanned as mined.
   - `FetchTxs(h)` fetches voting block `V = B[h+1]`, stores
     `BlockMeta[h].BlockHash = V.Hash` and `PreviousHash = V.PreviousHash`
     (`hash(B[h])`), and emits no transactions if `(V.VoteBits & 0x0001) == 0`.
   - Any PoW reorg **or** voting-block replacement `B[h+1] -> B[h+1]'` flipping
     `VoteBits` mismatches `BlockMeta[h].BlockHash`, triggering `processReorg` /
     `reConfirmTx` + `ErrataTx` + rescan automatically.
2. **Layer 2 — Observer `CheckObservationFinality`:**
   - Implements `observer.finalityChecker` using non-blocking async lookups
     bounded by `defaultConfirmationLookupTimeout = 1s` (matching `bitcoincash`
     so MAYAChain's global observer deck lock is never stalled).
   - Verifies containing block `C` has `Confirmations >= 1`, `C.NextHash != ""`,
     voting block `next(C)` has `Confirmations >= 1` and
     `(VoteBits & 0x0001) == 1`, and `approvedConfs >= confirmationRequired`;
     otherwise untracks the tx (`dropGoneTx`) and returns `reorg.TxStatusErrata`.

## Confirmations

Bifrost uses only Decred's deterministic **total block subsidy**
(`standalone.SubsidyCache.CalcBlockSubsidy(height)`, ~4.95 DCR across the
post-DCP-0012 1% PoW / 89% PoS / 10% Treasury split; never miner-controlled
fees and never the 1% PoW-only coinbase):

- `totalBlocks = min(floor(totalTxValue / (totalSubsidy * ConfMultiplierBasisPoints-DCR / 10000)), MaxConfirmations-DCR)` (total blocks above inclusion; `M` blocks above inclusion = `M + 1` raw blocks).
- `extraConfirmations = max(max(totalBlocks - 1, 0), min_confirmations)` on top
  of the mandatory 1-block PoS vote delay.
- `bifrost.chains.dcr.min_confirmations` defaults to **`1`** on top of the
  1-block PoS vote delay (`2` blocks above inclusion = `2` PoS-approved blocks
  = `3` raw blocks ≈ 15 min).
- Launch Mimir values: `ConfMultiplierBasisPoints-DCR = 100000` (10× total
  subsidy ≈ 50 DCR per confirmation), `MaxConfirmations-DCR = 2` (`2` blocks
  above inclusion = `2` PoS-approved blocks = `3` raw blocks ≈ 15 min).
- Quote API (`x/mayachain/querier_quotes.go`) uses `confFloor = 2` and caps at
  `MaxConfirmations-DCR`, matching Bifrost's total blocks above inclusion.
- Vault spends need `0` additional confirmations once vote-approved (`1` block
  above inclusion = `2` raw blocks).

## Outbounds & UTXO Backend

- **Single-Container `dcrd --txindex` + LevelDB `vaultUTXOStore`:** Because
  `dcrd` has no built-in wallet or address index, Bifrost tracks spendable
  approved version-0 vault UTXOs (`confirmations >= 2`, `>= 10,000` atoms for
  external outputs) in a local LevelDB store (backed by `FetchTxs` + automatic
  chunked, resumable `BackfillVaultsFrom` sized dynamically from each vault's
  MAYAChain creation height with a 2× safety margin and 288-block / ~1-day
  floor, or `start_block_height`, falling back to `4,320` blocks if vault age is
  unavailable) and verifies every selected input against `dcrd`'s consensus UTXO
  set via bounded-parallel O(1) `gettxout <txid> <vout> 0 false` (which natively
  excludes disapproved blocks). `GetAccountByAddress` ensures backfill completes
  before returning a balance (failing closed on error during halts).
- **Round-7 Checkpoints & VoteBits-Aware Signer Cache:** Round-7 checkpoints
  verify every checkpointed input live via `gettxout`; a spent input aborts
  `SignTx` without rebuilding a replacement transaction, while transient RPC
  errors preserve the checkpoint. Broadcast receipts are recorded via
  `SetSignedWithTTL` (with outpoint-bound keys for consolidations) and checked
  via `SignTxCacheCheck` using `core.VerifyTxPresence`, which verifies
  `VoteBits & 0x0001 == 1` (and double-checks mempool on disapproval) before
  treating an expired `SkipSignerCacheDCR` broadcast as absent.
- **Signing & Verification:** P2PKH inputs signed with `SigHashAll` (`0x01`)
  over BLAKE-256 `CalcSignatureHash` (`prefixHash := msgTx.TxHash()`), mandatory
  consensus low-S normalization (`s.IsOverHalfOrder() -> s.Negate()`),
  `ecdsa.Verify`, canonical BIP-66 DER, and full `txscript.NewEngine` execution
  (NULLFAIL fatal) on every input before broadcast. `tx.Version = 1` and
  `tx.Expiry = 0` (`wire.NoExpiryValue`).
- **Fee & Size Math:** No SegWit discount (`15` B base + `166` B per P2PKH
  input + `36` B P2PKH / `34` B P2SH output + `OP_RETURN`). Change below
  `10,000` atoms (safely above `dcrd`'s `6,030`-atom P2PKH dust rule) is left
  to the miner fee.
- **Network Fee & `MaxGas`:** `EstimateAverageTxSize = 1500` bytes so
  `MaxGas = (3/2) * 1500 * feeRate` (`22,500` atoms at `10 atoms/B`) covers up
  to 10-input (`maxUTXOsToSpend = 10`, ~2,005 B) P2PKH outbounds above `dcrd`'s
  `10 atoms/byte` minimum relay fee. Market fee rates are measured directly from
  non-vault regular transactions via consensus witness `vin.AmountIn` (zero
  extra parent-tx RPCs), clamped to `[min_sats_per_byte, max_sats_per_byte]`
  (`10..500`), and broadcast via `sendrawtransaction <hex> true`.
- **Per-Vault Locking & Consolidation:** Exports
  `GetVaultLock(vaultPubKey string) *sync.Mutex` for Bifrost `Signer` to
  serialize outbounds against `consolidateUTXOs`. Consolidation honors
  `HALTSIGNING`, `HALTSIGNINGDCR`, and `IsChainActivated(DCRChain)`.

## Settings That Must Match on Every Node

- `DefaultMinRelayFeeAtomsPerKB = 10_000` atoms / 1,000 B (`10 atoms/byte`): pinned
  daemon-independently in Bifrost so per-node `dcrd.conf` changes never cause
  TSS keysign splits.
- `bifrost.chains.dcr.min_confirmations` (default `1`).
- `bifrost.chains.dcr.min_sats_per_byte` (default `10`) and
  `max_sats_per_byte` (default `500`).

## Operations Runbook

1. Before `1.137.0` binaries are published: admin-set `HaltDCRChain=1`,
   `HaltDCRTrading=1`, `PauseLPDCR=1`, `ConfMultiplierBasisPoints-DCR=100000`,
   and `MaxConfirmations-DCR=2`.
2. Node operators deploy `decred-daemon` (source-built `dcrd` `release-v2.1.7`,
   commit `e07b56553d6d6af84aa139e33b4f6368c55c9d2d`, `--txindex`, `50Gi` PVC,
   HTTPS TLS `rpc.cert` with `--altdnsnames` mounted into `bifrost`) while
   keeping `BIFROST_CHAINS_DCR_DISABLED=true` (default) until
   `/mayachain/version` reports `current >= 1.137.0`.
3. At the `1.137.0` upgrade height, `migrateStoreV137DCRAliases` runs. Operators
   flip `BIFROST_CHAINS_DCR_DISABLED=false`; the next churn creates Asgard
   vaults with BLAKE-256 `Ds…` addresses.
4. Unhalt scanning (`HaltDCRChain=0`) and verify tip sync, `MsgNetworkFee`, and
   solvency reporting.
5. Unhalt trading (`HaltDCRTrading=0`) and open LP (`PauseLPDCR=0`) with
   conservative pool caps **before** seeding `DCR.DCR` ↔ `MAYA.CACAO` (sending
   LP deposits while halted/paused strands funds because refunds require CACAO
   in the pool).
6. `DCR` is excluded from `haltchain_known_thorchain_chains`.
