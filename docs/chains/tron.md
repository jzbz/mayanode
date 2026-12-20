# TRON

TRON (`TRON`, gas asset `TRON.TRX`, 6 decimals) is added in network version 1.136.0
together with whitelisted TRC20 tokens (mainnet: USDT
`TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t`). There is no router contract.

## Addresses

- Only canonical base58check addresses (`T...`, 34 characters, version byte `0x41`) are
  accepted, with the checksum verified and the exact case. The hex forms `41...` and
  `0x...` are refused.
- A vault's TRON address is the account id of its secp256k1 key (the same 20 bytes as its
  EVM address).
- From 1.136.0, observed TRON outbounds are matched to the scheduled outbound by the
  exact address string (common outbound, migrate and ragnarok handlers, and the inbound
  voter's action match, `matchActionItemV136`), and observation votes are grouped by it.
  Only the canonical spelling is accepted and bifrost reports every address re-encoded
  from its bytes, so honest observations always match exactly.
- The Yggdrasil handler still compares TRON addresses case-insensitively. This has no
  practical impact: a TRON address string is canonical base58check, and a case variant
  breaks its checksum, so it is never a valid TRON address.

## Inbounds

- TRX: a `TransferContract` to the inbound address with the memo in the transaction
  data (`raw_data.data`).
- TRC20 (whitelisted tokens only): a `TriggerSmartContract` calling
  `transfer(inbound_address, amount)` on the token, with the memo in the transaction
  data. The amount credited is the amount of the token's `Transfer` event, never more
  than the call asked for.
- Not credited, and lost: `transferFrom`, contract-internal transfers, TRC10 tokens,
  multi-contract transactions, transactions that send TRX along with a token call, and
  TRX inbounds below 0.1 TRX.
- Bifrost scans solidified (irreversible) blocks only, about one minute behind the tip;
  no additional confirmations are needed.

## Outbounds (bifrost)

- Bifrost builds every transaction locally (hand-written protobuf encoder) from the
  outbound and consensus data, and never signs bytes built by a TRON node:
  - reference block: the MAYAChain-agreed TRON height at the outbound height (kept moving
    by the network-fee heartbeat), rounded down;
  - timestamp: the MAYAChain block time of the outbound height; expiration 20 minutes
    later, inside the 25-minute signing period (see the signing period below);
  - TRC20 `fee_limit`: MaxGas x1 in sun, capped by `block_scanner.max_gas_limit`.
- The decoded bytes are verified against the outbound before signing and on every
  checkpoint restore. Signed transactions are broadcast with `/wallet/broadcasthex`.
- Before signing a TRC20 transfer bifrost dry-runs it (`triggerconstantcontract`): a
  revert (for example a blacklisted vault or recipient), not enough energy for the fee
  limit, or vault TRX below the fee limit means it does not sign; MAYAChain reschedules.
  A TRX outbound to a contract account is not signed either.
- The signer cache key of an outbound does not change when MAYAChain reschedules it, so
  a recorded attempt decides for every later vault this node signs the outbound for. The
  rescheduled outbound is signed again only after the old transaction is past its
  expiration on the solidified chain and failed there: its result names a failure
  (`REVERT`, `OUT_OF_ENERGY`, ...) and, for a TRC20 transfer, so does its receipt. When the
  primary's result or receipt is missing, empty, unknown or disagreeing, the secondary API
  (`secondary_chain_api`, if set) is asked at once, with the scanner's checks (its receipt
  is this transaction, in a block where the primary holds it): a definitive failure there
  signs again, a definitive success keeps the attempt signed. Any other answer, or no
  secondary, keeps the attempt signed.
- "Not found" is unknown, never by itself a reason to sign again: an index can lag the
  solidified chain (a load-balanced provider) while the scanner is still minutes behind,
  so an attempt that paid can be missing from it. If the primary has no record of the old
  transaction (`gettransactionbyid` answers `{}`), the secondary is asked too. An error
  there keeps the attempt signed; found there, the attempt is classified as the
  primary's block at the secondary's receipt height holds it (alert
  `tron_attempt_absent_on_primary`; a block that does not hold it keeps the attempt
  signed). Absent on both, or on the primary without a secondary, the attempt stays
  signed until an index shows it failed or the `SkipSignerCacheTRON` escape hatch is set
  (runbook below). The outbound is then skipped, not failed (`signer_error`
  `tron_attempt_unknown`): the signer moves on to the vault's later outbounds, and
  MAYAChain reschedules the skipped one as usual.
- An attempt is recorded in the signer cache as soon as it is signed, before the signer
  gets its bytes, and again before every broadcast. The signer gives up on stored signed
  bytes `SigningTransactionPeriod` - `reschedule_buffer_blocks` blocks after the outbound
  height (about 15 minutes by default), before the attempt's 20-minute validity ends, and
  another node of the keysign may broadcast the same bytes, so a record made only by a
  successful broadcast could be missing for an attempt that paid. A broadcast that this
  node's endpoint rejects keeps the record: once expired, an attempt that no index holds
  is unknown (above).
- Right before an attempt leaves the node (returned by `SignTx`, or sent with
  `broadcasthex`), the signer cache is checked again: if the outbound has been recorded
  as paid by another attempt meanwhile (for example the old attempt, observed after the
  escape hatch cleared it), the new attempt is not released or broadcast and is retired
  without being observed as a payment.
- A vault payment of an outbound that the scanner observes in a solidified block, also
  the node's own attempt, is recorded in the signer cache for good and never looked up
  again.
- Signed bytes that the signer retries go through `BroadcastTx` only, which checks them
  too: an expired attempt in no index stays recorded (another node may have broadcast
  it) when it is retired; an expired attempt, or a duplicate broadcast, that failed on
  the solidified chain is retired and its record dropped. An attempt signed, or about to
  be broadcast, while another attempt of the same outbound is recorded replaces it only
  if the recorded one failed on the solidified chain. Otherwise the new attempt is not
  released or broadcast, the recorded one is kept without expiry, this node never signs
  the outbound again, and bifrost reports `signer_error` `tron_attempt_conflict`
  (runbook below).

## Configuration

- `rpc_host` / `TRON_HOST`: java-tron full-node HTTP API (`/wallet`, port 8090).
- `block_scanner.chain_api` / `TRON_SOLIDITY_HOST`: solidity HTTP API (`/walletsolidity`,
  port 8091).
- `block_scanner.secondary_chain_api` / `TRON_SECONDARY_SOLIDITY_HOST` (optional, empty by
  default): the solidity HTTP API of a second, independent node or provider (for example
  `https://api.trongrid.io`). It is asked only for a vault transfer whose result stays
  unsettled on `chain_api` (see the runbook below), and by the signer about an expired
  attempt before it signs a rescheduled outbound again (see Outbounds). Like the primary, any credential must
  be in the URL (userinfo or path); bifrost sends no API-key header and logs only
  `scheme://host`. A URL that is invalid or equal to `chain_api` is ignored with the alert
  `tron_secondary_invalid`.
- `block_scanner.whitelist_tokens` / `TRON_WHITELIST_TOKENS`: may only narrow the TRON
  token list; on-chain `decimals()`/`symbol()` must match it (a mismatch drops the token).
  The client loads without contacting the node; each token's metadata is read by the
  scanner, retried with backoff. Until a token is verified, blocks with a transfer of it
  to or from a vault are retried (held, never skipped), its outbounds are not signed,
  no network fee is estimated and solvency balances are not reported. TRX is unaffected.
- `block_scanner.reference_address` / `TRON_REFERENCE_ADDRESS`: a funded account that
  holds every whitelisted token, identical on all nodes; used for the energy estimate of
  the network fee. Required when TRC20 tokens are whitelisted: without it the client
  still loads and observes, but logs an alert and estimates no network fee (the
  heartbeat keeps posting the last good rate, if any).
- The client ships `disabled: true` and does nothing until MAYAChain runs 1.136.0
  (`docs/newchain.md`, chain activation).
- MAYANode must keep the blocks of pending outbounds (`min-retain-blocks = 0`, the
  default): the MAYAChain block time is read from them.

## Runbook

- Launch: `HaltTRONChain=1`, then enable the daemon and bifrost client, churn, then unhalt
  the chain and `HaltTRONTrading`.
- USDT issuer blacklist: if a vault is blacklisted every USDT outbound dry-run reverts and
  inbounds to it freeze. Set `HaltTRONTrading` (and `HaltSigningTRON` if needed) and
  migrate via churn.
- Energy price spike: fee estimates follow the chain parameters every minute; if
  `fee_limit` hits `max_gas_limit` outbounds are not signed until MaxGas follows.
- Signing period: governance must not lower `SigningTransactionPeriod` below 300 blocks
  while TRON is active. An outbound is rescheduled to another vault that many blocks
  after its height, and that vault's nodes do not know the first vault's attempt, so the
  reschedule window (`SigningTransactionPeriod` x 5s - 5 minutes) must cover the
  20-minute validity of every attempt, or both vaults could pay. Bifrost reads the live
  value (mimir, else the constant) before every TRON signing and refuses to sign while
  the window is shorter (`signer_error` `tron_signing_period_below_validity`) or the
  value cannot be read (`tron_signing_period_unknown`); outbounds wait until it is
  raised again.

### Signer error `tron_attempt_unknown`: escape hatch `SkipSignerCacheTRON`

An outbound is skipped because this node's previous attempt expired and neither the
primary nor the secondary (if set) has it. It may have paid: the attempt stays signed.
The vault's other outbounds are not held. The log line `previous TRON attempt expired and
is not found` names the attempt in its `txid` field. The same outbound usually waits on
every node that signed that attempt, and is reported again on every reschedule.

1. Check the txid on the primary, the secondary and an explorer (tronscan.org), with the
   `curl` commands below. If it is on chain, repair or replace the endpoint that misses it
   (`TRON_SOLIDITY_HOST`, `TRON_SECONDARY_SOLIDITY_HOST`): a failed attempt is then signed
   again, a paid one is observed.
2. Only when every source agrees that the attempt is not on chain, and its expiration is
   past, open the escape hatch: `SkipSignerCacheTRON=1`. It is an operational mimir (from
   1.136.0): `OperationalVotesMin` node votes, or the admin, set it. While it is positive,
   an expired attempt in no index is treated as absent, and the outbound is signed again
   at its next reschedule. It changes nothing for an attempt that can still land, that an
   endpoint holds, whose lookup fails, or that the node observed paid.
3. Close it as soon as the outbound is signed (`SkipSignerCacheTRON=0`): while it is open,
   an attempt that paid but is missing from an index would be paid again.

A mimir that cannot be read keeps the attempt signed.

How this differs from THORNode: the key is the same (`SkipSignerCache<CHAIN>`, the
`MimirTemplateSkipSignerCache` template), the rule is not. On THORNode develop the mimir
lets an expired entry be signed again when the recorded transaction is not found, and
MAYAChain's TRON hatch keeps that meaning for an attempt in no index. THORNode !5310 (not
merged) keeps the mimir as the gate for every re-sign but changes what it allows: only a
solidified receipt that proves a failure signs again, so "not found" never does, even
with the mimir set. MAYAChain differs from both: a failure proven on the solidified chain (its
result, and for TRC20 its receipt) signs again without the mimir, and the mimir only
decides about an attempt that no index holds.

### Signer error `tron_attempt_conflict`

Two attempts of one outbound were signed (a retried broadcast of older signed bytes, or
two vaults signing the same outbound during churn), and the recorded one is not a
solidified failure. The new one is not released or broadcast by this node, but another
node of its keysign may have broadcast it. Either may pay, so bifrost keeps the
recorded one without expiry and never signs that outbound again on this node; the escape
hatch does not release it. The log names both txids (`conflicts with recorded attempt`).
Check both on an explorer and reconcile the outbound with the team: bifrost has no switch
that clears this record.

### Alert `tron_result_not_final`

A vault transfer, or a TRC20 inbound, has a missing, empty or unknown result or receipt,
or the two disagree. Bifrost reports it neither as a payment nor as a failure: reported
as a failure, an outbound that paid would be paid again by another vault; reported as a
payment, a failed outbound would be booked as paid. The block is retried (every
`block_height_discover_back_off`, 5s by default), TRON scanning stops at that height and
the scanner is unhealthy, so TRON signing pauses. A missing or mismatched receipt
(another id or height) of a vault transfer is retried the same way, without the alert.

Settled results, by the rules the scanner and the signer share:

- paid: TRX `contractRet` `SUCCESS`; TRC20 `contractRet` `SUCCESS`, receipt `result`
  `SUCCESS` and no `"result": "FAILED"`;
- failed (observed as `OUT:<txid>` with 1 unit, the fee debited): `contractRet` names a
  java-tron failure (`REVERT`, `OUT_OF_ENERGY`, `OUT_OF_TIME`, `TRANSFER_FAILED`, ...)
  and, for TRC20, so does the receipt `result`;
- anything else (`""`, `DEFAULT`, `UNKNOWN`, a receipt without `result`, a result and a
  receipt that disagree) is not final.

Secondary endpoint. When `secondary_chain_api` is set and the same vault transfer has
kept its block retried 36 times in a row (about 3 minutes at the default backoff),
bifrost asks the secondary for the transaction (`/walletsolidity/gettransactionbyid`,
for its `contractRet`) and its receipt (`/walletsolidity/gettransactioninfobyid`), and
classifies them by the rules above. The answer is used only when it is paid or failed
and the receipt is this transaction at the scanned height; bifrost then alerts
`tron_result_settled_by_secondary` with both answers and the memo observed, and scanning
continues. Any other answer (not final, an error, not found, another id or height)
keeps the block retried and is logged with both answers; it is asked again at each
retry. Inbounds are never settled this way. The signer asks the secondary too, without
waiting, before it signs a rescheduled outbound again (see Outbounds); it alerts
`tron_attempt_settled_by_secondary` when the secondary decides. Each node decides from its own endpoints and
the observation still needs consensus, so it helps when enough nodes have a healthy
primary or a secondary.

What the secondary can and cannot settle: `contractRet` and the receipt are consensus
data, so an honest second node returns the same answer as an honest primary. It
settles answers that are incomplete or wrong on the primary only: an empty `contractRet`
or `DEFAULT`, a receipt that is missing, empty or without `result`, a receipt of another
transaction or height. A transfer whose result is `UNKNOWN` (java-tron's unclassified VM
error), or whose result and receipt disagree on chain, is `UNKNOWN` or disagreeing on
every node and stays stopped.

Check the transaction manually on the primary, the secondary and an explorer
(tronscan.org) and compare `contractRet`, `receipt.result`, `blockNumber` and `id`:

```bash
curl -s -X POST "$TRON_SOLIDITY_HOST/walletsolidity/gettransactionbyid" -d '{"value":"<txid>"}'
curl -s -X POST "$TRON_SOLIDITY_HOST/walletsolidity/gettransactioninfobyid" -d '{"value":"<txid>"}'
```

To unblock:

- the primary serves an incomplete answer: repair it, or point `TRON_SOLIDITY_HOST` at a
  healthy solidity node and restart bifrost, or set `TRON_SECONDARY_SOLIDITY_HOST`;
  scanning continues from the held height;
- while investigating, `HaltSigningTRON` (or `HaltTRONChain`, which also pauses
  scanning) keeps the network from acting on TRON;
- a permanent `UNKNOWN` or disagreeing result on a vault transfer: bifrost has no switch
  that settles it, and none should be improvised. Do not skip the block with
  `TRON_START_BLOCK_HEIGHT`: the vault spend and every inbound of the block would never
  be observed, and an outbound that paid would be rescheduled and paid again. Keep TRON
  halted and reconcile the vault with the team (a code or governance change).
