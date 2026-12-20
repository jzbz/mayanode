# THOR.RUNE reconciliation fixtures

`thor-reconciliation-19309104.json` holds 71 mainnet MAYANode store records at
MAYA block **19,309,104**, decoded from their protobuf values: the affected
inbound and outbound voters, observed links, original and replacement signing
slots, vaults, RUNE pool, and the pending queue slots (including unrelated
items). The tests write them back through the keeper setters, without
fabricating observer signatures; re-encoded, all 71 values equal the stored
bytes. It is a selection of records, not a full chain export.

Each record can be checked with a height-pinned Tendermint ABCI query to
`/store/mayachain/key` (for example `txout//19304505`). The transfer evidence comes
from successful THOR transactions through block **28,701,453**. Match each
payout by external hash, sender, recipient, memo and base-unit amount; check
the separate gas debit in the transaction's `coin_spent` events. The declared
SDK fee alone is not the fee paid. One first payout (inbound `CE06A2D2…`) was
sent by a different vault than the one in its original MAYA slot.

The solvency JSON contains the real Bifrost reporter outputs for the three
wallets at that THOR height, using the contained reporter at commit
`f75f704afc6d2e4c0f121f9cb7e1a5992b72a186` (the patch set now in !906). The 1.135.4 run uses the
pre-migration books; the 1.136.0 run uses the corrected books. The independently
measured wallet amounts in base units are 26411963982817 (…3tcm),
10046008404846 (…8zt8) and 33299438882856 (…62ev). The 54800000-unit surplus
in the first wallet is separate from these payouts.

Run the `TestV136THOR` cases with the repository's mainnet build tag and
native-library linker flags. Before release, repeat the external transfer and
wallet reconciliation at new pinned heights, and rehearse the actual release
against the intended upgrade state. Holdings, fees, queues and signing slots
can change. A finalised first payout, an unexpected settlement, or a missing
obligation requires investigation before activation; skipping the migration
error would leave the books inconsistent with raw solvency reports. Votes below
quorum on a first payout, and the observed links any vote adds, are not an
error: one node can create them, and the migration replaces them.
