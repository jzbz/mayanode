# MAYAName affiliate collectors (1.135)

Affiliate collectors are keyed by the lowercase MAYAName from version 1.135.
Names owned by the same account have independent CACAO balances and preferred
asset payouts. `/mayachain/mayaname/{name}` reports that name's balance.

## Upgrade

The version 135 store migration reads the legacy owner ledger once:

- An owner with exactly one stored name keeps the balance in that name, including
  an expired name, provided its spelling meets current registration rules.
- Owners with multiple names, no names, or a name that cannot be registered under
  current rules receive their balance in native CACAO without an outbound fee.
- Balances owned by module accounts move to Reserve.
- Existing named claims are retained. Reserve covers any shortfall in the
  collector module or receives its surplus before migration payouts.

Reconciliation, credits, payments, legacy-key deletion and migration events are
atomic. If migration fails, these changes roll back and the failure is logged.
As with earlier store migrations, the store version advances even on failure,
so recovery requires an explicit migration retry. Repeating a completed migration
has no effect. Registration time, aliases, preferred assets and subaffiliates
remain intact.

The legacy ledger cannot identify which of an owner's names earned historical
fees. Any historical reconciliation beyond the stored owner claims is a separate
off-chain task.

## Ownership and pending swaps

Transferring a name pays its available collector balance to the previous owner.
Re-registering after expiry **and MAYA's grace period** does the same, even when
the previous owner registers again. Settlement and the registration change
succeed together. Ordinary alias updates do not settle the balance. New module
account owners are rejected; existing ownership can still make alias updates.

Pending conversion earnings and restored failed payouts continue to belong to
the name, even if its owner changes or it expires. Native conversion credits
equal the amount actually delivered after the native outbound fee. Failed
preferred-asset swaps restore their complete CACAO principal without a refund
fee. Failed restoration retains the queue item for retry.

MAYA currently charges zero for native outbounds. Collector conversions are
nonstreaming internal swaps; user streaming swaps continue to accrue affiliate
fees through these internal swaps.

From 1.136, a preferred-asset payout streams (interval 1, automatic quantity)
whenever the automatic quantity would split it into more than one sub-swap, so
a large collector balance no longer meets a shallow pool as one market swap.
Each sub-swap is about `L1SlipMinBps` + `StreamingSwapMinBPFee` basis points of
the pool depth. A stream has at most `StreamingSwapMaxLength` sub-swaps, one
per block; it lasts longer while trading is halted or `StreamingSwapPause` is
set, because those blocks are skipped. Smaller payouts, and payouts to an asset
in ragnarok, remain single swaps. While `StreamingSwapPause` is set, payouts
that would stream stay in the collector.

The alias and preferred asset are fixed when the payout is queued, and the
alias receives one outbound when the stream completes. While a payout streams,
`affiliate_collector_cacao` no longer includes it; it is listed under
`/mayachain/swaps/streaming`. A failed sub-swap does not stop the stream, and
the last sub-swap also swaps what earlier failures left. CACAO the stream does
not swap (the whole deposit if the first sub-swap fails, otherwise what a
failed last sub-swap leaves) belongs to the owner that queued the payout:

- If the name still has that owner, the CACAO returns to the name's collector.
- If the name changed owner, or expired past its grace period, the CACAO is
  paid to that owner's account, like the output. A module account owner keeps
  the claim in the name's collector.

If returning the CACAO fails, the completed stream stays queued and the return
is retried in later blocks; its outbound is not scheduled again. Once the
sub-swaps have run, a failed outbound cannot restore the CACAO; the output stays
in the vault, as for user streaming swaps.

Fees that accrue while a payout streams can start another, independent
payout for the same name.

## Compatibility and implementation scope

Before 1.135, versioned execution retains the owner ledger. Protobuf field 1
(`owner_address`) is marked deprecated and remains readable for these paths and old genesis files; field 3
(`name`) identifies a new collector. Named records use a separate store prefix.
Genesis accepts either identity, rejects duplicate keys and invalid amounts, and
exports both ledgers until migration removes the old one.

The migration scans stored names and collectors once, with memory proportional
to their count. Normal collector operations use keyed lookups; there is no new
per-block scan.

The active keeper API and collector helpers follow THORNode's name-based
implementation. Historical Maya execution uses explicitly named legacy keeper
methods. The migration lives in `manager_store_common.go` and runs through
Maya's version 135 store migration; Maya does not use THORNode's SDK module
migration framework. The older Cosmos SDK also requires explicit forwarding of
cached events after committing state.

THORNode's advanced swap queue and associated solvency change have no Maya
counterpart and are outside this port.
