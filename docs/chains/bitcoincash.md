# Bitcoin Cash (BCH)

Bitcoin Cash is a UTXO chain. Its gas asset is `BCH.BCH` (8 decimals). It is
activated at network version **1.136.0** (`common/chain_activation.go`): below
that version every chain predicate, the address parser and `PubKey.GetAddress`
treat `BCH` as an unknown chain, exactly as a 1.135 binary does, and bifrost
does not scan, observe or keygen BCH.

## Addresses

- Only **CashAddr without the network prefix**, P2PKH (`q…`) or P2SH (`p…`)
  with a 20-byte hash, are BCH addresses (`IsChainV136`). Upper or lower case
  is accepted, mixed case is not; addresses are stored lower case
  (`NewAddressV136`), so one address has one LP/MAYAName key.
- Rejected: legacy base58 (`1…`/`3…`, byte-identical to BTC addresses: they
  are BTC addresses for MAYAChain), the `bitcoincash:` prefixed form (memos
  split on `:`), token-aware CashAddr (`z…`/`r…`), P2SH32 and raw public keys.
  `bchutil.DecodeAddress` maps unknown version bytes, the token-aware ones
  included, to P2PKH, so the decoded hash is re-encoded and compared.
- Vault addresses are P2PKH CashAddr of the vault key (regtest prefix on
  mocknet, testnet3 on testnet). A swap to BCH with a legacy destination is
  refunded. A BCH LP asset address must be a CashAddr (`validateV136` of the
  add-liquidity handler); a legacy one would send a withdraw down the swap path
  to BTC.
- The 1.136.0 store migration deletes MAYAName BCH aliases that are not
  CashAddr: from 1.112.0 to 1.135.x `IsChain` accepted any address for the then
  unknown BCH chain.

## Inbounds

- Send to the `inbound_addresses` BCH address with the memo in one OP_RETURN
  (up to 220 bytes; outbound memos are capped at 220, `MaxMemoLength`).
- The sender is input 0's funding output. It must be single-key (P2PKH, P2PK
  or P2SH): a deposit whose first input spends bare multisig is not observed
  and not refunded.
- **CashTokens:** an output to a vault that carries tokens is never credited
  (the BCH it carries is lost to the sender), and a vault UTXO with tokens is
  never spent, never counted in the balance and never consolidated. Bifrost's
  vendored bchd-txscript predates CashTokens: its sighash omits the token
  prefix, so spending such a UTXO would make every transaction that selects it
  invalid. Both cases are counted
  (`observer_errors_total{error_name="cashtoken_output_ignored"}`,
  `signer_errors_total{error_name="cashtoken_utxo_excluded"}`).
- A memo with a byte outside printable ASCII is read as an empty memo, so the
  deposit is observed and refunded
  (`observer_errors_total{error_name="memo_non_printable"}`); dust
  (≤ 10 000 sats) is ignored.
- Inbounds are observed from blocks only (no 0-conf; BCH has no RBF but
  double spends are trivial). Vault spends waiting in the mempool are reported
  in a mempool deck, posted as not final, so MAYAChain knows the outbound was
  broadcast and does not move it to another vault while it can still confirm;
  the block scan reports it final once mined.

## Confirmations

Bifrost waits `value / (block subsidy × ConfMultiplierBasisPoints-BCH / 10000)`
blocks, capped by `MaxConfirmations-BCH` and never fewer than
`bifrost.chains.bch.min_confirmations` (default 6). Only the block subsidy
(3.125 BCH until height 1 050 000) counts: the coinbase value used for BTC
includes the fees of the deposit's own block, which its miner controls. BCH has
a small share of SHA-256 hashrate, so reorgs are cheap to rent. Vault spends
need no confirmations. The floor is part of every observation (the finalise
height): it must be the same on every node.

Launch values: `ConfMultiplierBasisPoints-BCH=5000`, `MaxConfirmations-BCH=72`.
The quote API uses the same floor (6) and cap.

## Outbounds

- P2PKH inputs signed with `SIGHASH_ALL|SIGHASH_FORKID` (replay protection
  against BTC), low-S, every input verified by the script engine before
  broadcast; a NULLFAIL is an error, never treated as signed.
- The fee is the MAYAChain gas rate times an upper bound of the serialized size
  (148-byte inputs; no witness discount on BCH). Change below 546 sats is left
  to the fee. `createwallet` is never called (Bitcoin Cash Node loads a default
  wallet); vault addresses are imported with `importaddress`.
- Broadcast uses `sendrawtransaction <hex> true` (`allowhighfees`, as THORNode):
  the node's absolute `-maxtxfee` (0.1 BCH) does not apply; the fee is bounded
  by MaxGas and a signer-side cap of about 9765 sats per byte.
- Network fee: the block's average fee rate, at least the node's relay fee
  rate and clamped to `min_sats_per_byte`..`max_sats_per_byte` (2..50), with a
  1500-byte average transaction. The floor is 2 (THORNode's BCH
  `min_sats_per_vbyte`): at 1, MAYAChain's MaxGas (the rate times 3/2, rounded
  down, for 1500 bytes) is below the relay minimum of a ten-input outbound. The
  signer never pays less than `relayfee` (per kB) for the size of the tx, and
  selects no more inputs than MaxGas pays the relay fee for. Both bounds are
  voted on and must be the same on every node (see below).
- Consolidation honours `HALTSIGNING` and `HALTSIGNINGBCH`.

## Settings that must be the same on every node

Every node must build the same observation, network fee vote and outbound
transaction; a node with a different value is out of the vote or drops out of
the keysign.

- `bifrost.chains.bch.min_confirmations` (default 6): part of every
  observation (the finalise height).
- `bifrost.chains.bch.min_sats_per_byte` and `max_sats_per_byte` (defaults 2
  and 50): clamp the network fee rate that is voted on.
- Bitcoin Cash Node `-minrelaytxfee` (default 1000 sat/kB, reported as
  `relayfee` by `getnetworkinfo`): the floor of the network fee rate, the
  floor of the fee the signer pays, and the cap on the inputs it selects (the
  most whose relay fee MaxGas covers). A node with another value builds a
  different transaction and drops out of the keysign. Keep the default.

## Operations runbook

1. Before 1.136.0 binaries are published: admin mimir `HaltBCHChain=1`,
   `HaltBCHTrading=1`, `PauseLPBCH=1`; set `ConfMultiplierBasisPoints-BCH=5000`
   and `MaxConfirmations-BCH=72`.
2. Node operators run Bitcoin Cash Node (`-txindex`, a loaded wallet) and keep
   `BCH_DISABLED` unset (`bifrost.chains.bch.disabled: true` is the default)
   until `/mayachain/version` reports `current >= 1.136.0`. Large (ABLA) blocks
   need memory and the 120 s RPC timeout of the default config.
3. Set `BCH_DISABLED=false`. The next churn creates vaults with BCH (keygen
   supermajority); bifrost does not offer BCH in keygen before 1.136.0.
4. Unhalt the chain (`HaltBCHChain=0`) and let bifrost scan to the tip. Then
   unhalt trading (`HaltBCHTrading=0`) and open LP (`PauseLPBCH=0`) with
   conservative pool depth caps, before the pool is seeded. While trading is
   halted or LP is paused an add-liquidity is rejected, and its BCH stays in
   the vault without a refund: a refund needs CACAO in the pool.
5. BCH is no longer in `haltchain_known_thorchain_chains`: THORChain's BCH
   halts do not halt MAYAChain's BCH.
