# Solana (SOL)

Native SOL is supported from network version **1.136.0**. SPL tokens are not
supported.

## Protocol rules

| Item                          | Value                                                  |
| ----------------------------- | ------------------------------------------------------ |
| Chain / asset                 | `SOL` / `SOL.SOL` (no short code)                      |
| Signing                       | Ed25519 (the vault's EdDSA TSS key)                    |
| Vault address                 | base58 of the vault `pub_key_eddsa` (32 bytes)         |
| Decimals                      | chain 9 (lamports); MAYAChain 8 (1 unit = 10 lamports) |
| Gas units                     | `lamport`, 1e9 per SOL                                 |
| Dust threshold / rent reserve | 100,000 units = 0.001 SOL                              |
| Block time used by MAYAChain  | 300 ms                                                 |
| Max memo length               | 512 bytes (MAYAChain default)                          |

### Addresses

A SOL address is any base58 string that decodes to exactly 32 bytes (program
derived addresses are valid recipients). Base58 is **case sensitive** and has no
checksum: a case variant of a valid address is a different valid address.

- From 1.136.0 `NewAddress` checks SOL before the ZEC prefix guard, so SOL
  addresses that start with `t1`, `t3`, `tm`, `tn`, `tex`, `u1`, `zc` or `zt` (in
  any case) are accepted.
- Program and sysvar accounts (System, Memo, Compute Budget, Token,
  Token-2022, Associated Token, loaders, Vote, Stake, the incinerator,
  `Sysvar*`) are never valid destinations (`IsChain(SOL)` is false).
- MAYAChain refuses an outbound to a case variant of a vault address, and drops
  observations to or from one. Bifrost compares SOL vault addresses exactly.
- Observed SOL outbounds are matched to their scheduled outbound by the exact
  destination string (common outbound, migrate and ragnarok handlers, and the
  inbound voter's action match). An outbound that pays a case variant of the
  scheduled destination pays another account: it is left unmatched and the
  vault is slashed. TRON is matched exactly too; the other chains keep their
  comparison (case-insensitive, BTC segwit by witness program).

### Transaction ids

A SOL tx id is the base58 transaction signature (64 bytes, 86-88 characters),
kept exactly as observed (never upper-cased). Store keys are still upper-cased
(as for every chain); two signatures that differ only in case are not a
practical concern because signatures cannot be ground.

`OUT:` / `REFUND:` memos with a SOL id parse from 1.136.0 only.

### Inbounds

Bifrost observes **finalized** transactions only, and credits a transaction
when:

- it succeeded (`meta.err` is null);
- it is not a vault transaction (see below): a transaction a vault signed or
  lost lamports in is never credited as an inbound;
- exactly one top-level System Program `Transfer` has the vault as its
  destination; the amount is read from the instruction data, never from
  balance changes;
- the memo comes from exactly one Memo Program instruction (v1 or v2). Zero or
  several memo instructions, or an undecodable memo, give an empty memo (refund).

Not credited, and lost: SPL / Token-2022 transfers, transfers made by another
program (CPI, smart-contract wallets), `TransferWithSeed`, two or more System
transfers to the vault in one transaction, and amounts below the dust
threshold.

### Vault transactions

A transaction is a vault transaction when a vault address is a required
signer (a static account key below `header.numRequiredSignatures`) or when a
vault's lamport balance dropped in it (`meta.preBalances` /
`meta.postBalances`, addresses loaded from lookup tables included). A vault
that is only named in an instruction does not make one: anybody can list a
vault as a writable non-signer, e.g. in a System `Transfer` from the vault that
fails on chain for the missing signature, and the vault's nodes must not be
slashed for it. Bifrost observes every vault transaction, failed ones included
(it fetches errored signatures too; a failed transaction that is not a vault
transaction is dropped, and so is a successful one with a System `Transfer`
from a vault, which needs the vault's signature).

A vault transaction is reported as an outbound transfer only when it has the
one shape the signer builds (`types.NewTransferTransaction`), checked as an
explicit allow-list:

- one signature, and the fee payer (account 0) is the vault;
- no address lookup table;
- top-level instructions: at most one Memo instruction and exactly one System
  `Transfer` (two accounts) from that vault of at least 10 lamports (1 unit),
  and nothing else (no Compute Budget instruction, no other System
  instruction); no inner instructions;
- the vault's balance dropped by exactly the transferred lamports plus
  `meta.fee`;
- it succeeded.

It is then reported as that transfer (amount from the instruction, gas
`meta.fee`, the memo rules of inbounds), whatever its amount: the dust
threshold applies to inbounds only.

Any other vault transaction (a failed outbound, a second transfer, a
`CreateAccount` or `Assign`, a CPI, a Compute Budget priority fee, a balance
drop without the vault's signature after an `Assign`, ...) is reported as a
**vault spend**, like the failed or unexpected vault transactions of the EVM
and TRON clients:

| Field  | Value                                                                                                                                  |
| ------ | -------------------------------------------------------------------------------------------------------------------------------------- |
| Memo   | `OUT:<own signature>`                                                                                                                  |
| Sender | the vault that lost the most besides the fee (tie: the fee payer, then lowest index), else the fee payer vault, else a vault signer    |
| Coins  | SOL all vaults lost together besides the fee, rounded up to 1e8 units, at least 1 unit                                                 |
| Gas    | `meta.fee` rounded up to 1e8 units when a vault paid it, else 1 unit                                                                   |
| To     | the first non-vault account whose balance increased, else the first writable non-vault account, else the System Program; never a vault |

MAYAChain finds no scheduled outbound for the memo's tx id, so it slashes the
vault's nodes for coins plus gas and debits the vault for both; nobody is
credited. Rounding up keeps a vault's books from staying above its balance on
chain; canonical outbounds stay exact (rounded down). A failed canonical
outbound is reported the same way, gas only (1 unit plus the fee), and its
outbound stays scheduled. When two or more vaults lost lamports in one
transaction (their signers colluded), the loss of all of them is reported as
one spend from the vault that lost the most, so the whole theft is slashed
against that vault's signers (the `multiple_vaults_debited` scanner event and
an error log). The report depends on the transaction only, so every vault that
lists it reports the same item and the observer keeps one. Only the sender's
books are debited: the other vaults' books stay above their balance on chain by
their share (the sender's below it by the same) until the solvency checks or
operators reconcile them. Every vault spend raises the `vault_unexpected_tx`
`sol_scanner_events` counter and an error log; a failed canonical outbound
raises `vault_tx_failed` and a warning instead.

A new honest shape (a durable nonce, a keep-alive, an SPL transfer) must be
added to the allow-list as its own shape: until then it is a vault spend.

### Outbounds

- One System transfer plus one Memo instruction, signed by the vault's EdDSA
  key, with a deterministic recent blockhash so every TSS party signs the same
  bytes. Keysign is pinned to the outbound's MAYAChain height. The blockhash is
  that of the newest finalized slot whose block time is at or before the
  keysign block time minus the anchor margin (see below).
- Every vault keeps the 0.001 SOL rent reserve: outbounds (including Ragnarok)
  never spend it. Migration leaves it in the retiring vault and burns it from
  the books (the pool is subsidised from the Reserve).
- SOL outputs below the dust threshold are dropped.

### Unsupported routes

`OUT:<SOL tx id>` is up to 92 bytes, more than the 80-byte memo of **BTC, DASH
and transparent ZEC**. Swaps from SOL to those destinations are refunded in SOL
(minus the outbound fee), and the swap quote returns
`route unsupported: ...`. SOL to shielded ZEC works (512 bytes). A short
outbound memo alias is planned for V137.

## Activation and launch

SOL is in the chain activation table (`common/chain_activation.go`): before
1.136.0 every SOL case behaves as for an unknown chain. Launch sequence:

1. Before the 1.136 release, set `HaltSOLChain=1` (admin mimir).
2. Node operators keep `BIFROST_CHAINS_SOL_DISABLED=true` until
   `/mayachain/version` reports `current >= 1.136.0`, then enable the client
   with a **self-hosted** Agave RPC (do not share an RPC provider between
   validators: observations must come from independent sources) that meets
   the [RPC requirements](#rpc-requirements).
3. A churn adds SOL to the new vaults (keygen consensus).
4. Unhalt the chain, then trading.

## Blockhash anchor margin

Bifrost derives the blockhash from the outbound's MAYAChain keysign height:
`target = blocktime(keysign height) - margin`, anchor = the newest finalized
slot with block time `<= target`. A transaction stays valid for 150 blocks
after its anchor (`lastValidBlockHeight = anchor block height + 150`). The
margin must cover the finalized tip's age and the spread between nodes' RPCs
(a node whose finalized tip has not passed `target` abstains and retries), and
every second of it comes out of the validity window:

```text
budget for keysign + broadcast = 150 x slot time - margin - pickup
                               = ~30-32 s (200-214 ms slots) - 7 s - ~5 s (one MAYAChain block)
                               = ~18-20 s
```

- Default 7 s. Solana's finalized tip is ~2-3 s old on mainnet (p99 ~2.3 s
  measured in Nov 2026), far below the ~13 s of earlier releases.
- `SOLAnchorMarginSeconds` (mimir, read by bifrost only) overrides it. Bifrost
  reads it from the state committed at the keysign height, the same height
  whose block time is `t`, so every party uses the same margin whatever its
  latest state. The reply must carry `X-Mayachain-Query-Height` equal to the
  keysign height; on any read error the node does not sign and keeps the
  outbound for retry (`sol_keysign_abstain{reason="anchor_margin_mimir_error"}`).
  Unset or `<= 0` = default; other values are clamped to [4, 30].
- The margin is part of the signed bytes. Once SOL is active, the compiled
  default must never change in a plain release (nodes on the old and new
  binaries would sign different bytes and every SOL keysign would fail): pin
  the current value with `SOLAnchorMarginSeconds` first, upgrade the fleet,
  then change the default.

### Stagenet gate (before mainnet activation)

Measure on the stagenet validators' own RPCs:

- finalized age: `now - getBlockTime(getSlot(finalized))`, p50 / p99;
- the processed-to-finalized slot gap: `getSlot(processed) - getSlot(finalized)`;
- the EdDSA keysign p95, from `keysign_ms` of SOL `ObservedTx`.

Keep 7 s if the finalized-age p99 is at most ~4 s and the keysign p95 fits the
budget above. If the finalized-age p99 is above ~4 s, set
`SOLAnchorMarginSeconds=10` (and check the keysign p95 against the smaller
budget).

## RPC requirements

Bifrost lists each vault's transactions with `getSignaturesForAddress`, from
the newest signature down to the vault's cursor (the last signature it
observed). The listing can only be trusted when the RPC still holds the
history the vault has not been scanned through yet:

- Run **Agave 4.0 or later**, or an archival (BigTable-backed) RPC. Agave 4.0
  answers `-32020` when it no longer holds the cursor or a page checkpoint;
  earlier versions silently list down to their first available block instead.
- The RPC's history retention must exceed the longest expected Bifrost
  downtime and SOL chain halt (more precisely, the longest time between two
  complete scans of a vault). An idle vault is not a problem: each complete
  scan proves the vault complete up to the slot of that scan, even when its
  last transaction is older than the RPC's history.

A vault is complete up to the higher of its cursor slot and the finalized slot
of its last complete scan (a scan that listed from the newest signature down
to the cursor, with no page checkpoint left, and processed every signature it
listed). No signature the vault has not processed is older than that slot.
A listing that ends on a short page (also the listing back to the cursor slot
after `-32020`) is complete only when `getFirstAvailableBlock` (read once per
scan pass, after every vault has listed) is at or below that slot: the listing
then holds every unprocessed signature. When the floor is above that slot or
cannot be read, or when the RPC answers `-32020` for a page checkpoint (or for
a cursor whose slot is unknown), the vault has a history gap: nothing is
observed for it, its cursor, page checkpoints and saved state stay unchanged,
the `cursor_gap` scanner event is counted, and the vault is unhealthy. An
unhealthy vault stops SOL signing from every vault.

Recovery: temporarily point the node at an archival RPC (or any RPC whose
first available block is at or below the slot the vault is complete to) until
the vault's scan completes again (the missing signatures are observed first,
oldest first), then switch back.

Limitations: the floor check cannot see a hole in the middle of the ledger (a
node restarted from a newer snapshot keeps its old floor), nor a load balancer
whose backends have different floors; prefer a single RPC node to a load balancer.
