# P0 — Custom Ante Handler Port from THORNode (GAP-1+2)

**Tracking issue:** [work item #163](https://gitlab.com/mayachain/mayanode/-/work_items/163)
**Priority:** P0 (Critical)
**Status:** Design — not yet implemented

## 1. Problem statement

MAYANode currently wires the **stock Cosmos SDK ante handler**
(`ante.NewAnteHandler` in `app/app.go:282`). THORNode replaced this with a
custom ante chain (THORNode MR !2765 and follow-ups) that MAYANode never
ported. The consequences of the gap:

- **No message-type gating.** Any registered message type — including
  internal-only messages such as `MsgSwap`, `MsgAddLiquidity`, `MsgMigrate`,
  `MsgYggdrasil` — can enter the mempool as a natively-signed tx. They fail at
  delivery, but they occupy mempool space and block bandwidth for free.
- **No mempool-level fee check.** A tx declaring a zero fee passes the default
  `DeductFeeDecorator` (fee is whatever the tx declares). MAYAChain's real
  native fee is charged inside `handler_deposit` / `handler_send` at delivery
  time, which CheckTx never reaches. Result: free tx spam / DoS.
- **No mempool-level authorization.** Consensus messages (`MsgObservedTxIn`,
  `MsgTssPool`, `MsgSolvency`, …) from non-active-node signers are only
  rejected at delivery. An attacker can flood the mempool with them and starve
  genuine node observations ("node observation starvation").
- **No multiple-deposit-msg rejection.** Several `MsgDeposit` in one tx is the
  exact vector behind the 2026-08-18 exploit (multi-msg deposit clobbering the
  observed-tx voter). THORNode's ante rejects more than one deposit msg per tx.

## 2. Source material in THORNode

The THORNode repo is checked out at `/Users/luisduarte/MayaProject/thornode`
(currently `develop` @ `879b57f011`, v3.19.0+, Cosmos SDK v0.53.0). The ante
handler evolved across several eras; the correct porting base is the
**SDK v0.45 era**, which matches MAYANode's SDK (v0.45.9).

| Commit       | Date       | Content                                                                                                                                                                                                         |
| ------------ | ---------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `6742a98daa` | 2023-02-07 | `[ADD] ante handler plumbing` — introduces `app/ante_handler.go` (custom decorator chain) and `x/thorchain/ante.go` (`AnteDecorator` with msg-type switch, multiple-deposit rejection), version-gated at v1.106 |
| `b47da0b8a9` | 2023-06-27 | `[ante] add ante validation to external msg handlers` — adds the 15 per-message `*AnteHandler` functions to the existing handler files (8 consensus + 5 CLI + 2 native), gated at v1.114                        |
| `04bca25b54` | 2023-06-29 | `[ante] use infinite gas meter for transactions` — adds `InfiniteGasDecorator`                                                                                                                                  |

**Files to study at commit `04bca25b54`** (all SDK v0.45-compatible):

- `app/ante_handler.go` — custom `NewAnteHandler` chain ("modified copy of
  cosmos v0.45.1 NewAnteHandler")
- `x/thorchain/ante.go` — `AnteDecorator`, `InfiniteGasDecorator`,
  `rejectMultipleDepositMsgs`, `anteHandleMessage` switch
- `x/thorchain/handler_*.go` — the per-message `*AnteHandler` functions
- `x/thorchain/ante_test.go` — unit tests

**Current THORNode HEAD** (`x/thorchain/ante.go`, `app/ante.go`) is the
reference for _later_ hardening only (see §9): fee deduction moved into the
ante (`DeductNativeTxFeeFromAccount`), node tx priority
(`activeNodeAccountsSignerPriority`, `ctx.WithPriority`), secp256r1 key
rejection, duplicate-THORName rejection, wasm/ebifrost decorators. Most of
these depend on SDK ≥ v0.46 features or THORNode-only modules and are **not**
part of this P0.

## 3. Environment compatibility

|                    | MAYANode                               | THORNode @ porting base | THORNode HEAD  |
| ------------------ | -------------------------------------- | ----------------------- | -------------- |
| Cosmos SDK         | v0.45.9                                | ~v0.45.x                | v0.53.0        |
| Consensus          | Tendermint v0.34.21                    | Tendermint v0.34.x      | CometBFT v0.38 |
| `ctx.WithPriority` | **not available** (added in SDK v0.46) | not available           | available      |
| IBC                | ibc-go v2 wired (core + transfer)      | removed                 | removed        |
| CosmWasm           | absent                                 | absent                  | present        |

Conclusions:

- The SDK-0.45-era port base drops in almost directly: same decorator APIs
  (`NewRejectExtensionOptionsDecorator`, `NewMempoolFeeDecorator`, etc.),
  same `sdk.NewInfiniteGasMeter`, same handler layout, and MAYANode already
  has the helpers the per-msg antes rely on (`isSignedByActiveNodeAccounts`
  in `x/mayachain/helpers.go:695`, `keeper.GetVersionWithCtx`,
  `keeper.GetNativeTxFee`).
- **Node tx priority cannot be ported now**: SDK v0.45.9 has no per-tx
  priority plumbing from the ante handler to CheckTx. It becomes available
  when MAYANode upgrades to SDK ≥ v0.46 (see §9). The gating + fee-presence
  checks still close the spam vector; priority is the additional
  starvation defense that must wait.

## 4. Target architecture

### 4.1 Custom ante chain (`app/ante_handler.go`, new file)

Replace the stock `ante.NewAnteHandler` call in `app/app.go` with a custom
chain modeled on THORNode's SDK-0.45 `app/ante_handler.go`, in this order:

1. `SetUpContextDecorator` (must be first)
2. **`InfiniteGasDecorator`** (mayachain) — infinite gas meter so
   non-versioned changes can't cause consensus-splitting out-of-gas panics
3. `RejectExtensionOptionsDecorator`
4. `MempoolFeeDecorator`
5. `ValidateBasicDecorator`
6. `TxTimeoutHeightDecorator`
7. `ValidateMemoDecorator`
8. `ConsumeGasForTxSizeDecorator`
9. `DeductFeeDecorator`
10. **`AnteDecorator`** (mayachain) — the custom message gating, see 4.2
11. `SetPubKeyDecorator` → `ValidateSigCountDecorator` →
    `SigGasConsumeDecorator` → `SigVerificationDecorator` →
    `IncrementSequenceDecorator`

The constructor takes the mayachain keeper in addition to the standard
options, mirroring THORNode's `AnteHandlerOptions.THORChainKeeper`.

### 4.2 `x/mayachain/ante.go` (new file)

`AnteDecorator` responsibilities, in order (this is THORNode's actual order —
the version gate runs first):

1. **Version-gate** — read network version via `GetVersionWithCtx`; before
   the activation version (see §6) the decorator passes through unchanged,
   exactly as THORNode gated at v1.106/v1.114.
2. **Reject multiple deposit msgs** — at most one `MsgDeposit` per tx.
   Given the 2026-08-18 exploit, this is the single most important line of
   the port.
3. **Per-message ante dispatch** — a type switch over `tx.GetMsgs()` calling
   a msg-specific ante function for every message; **any message type not in
   the switch is rejected** (`invalid message type`). All messages in a tx
   must pass.

### 4.3 Per-message ante functions (added to existing `handler_*.go` files)

Follow THORNode's layout: each externally-submittable message gets a
`<Msg>AnteHandler(ctx, version, keeper, msg)` function in its handler file.
These are _additive_ functions (no change to existing `validate()`/`handle()`
logic), so the versioned-manager rule is not violated; version-awareness is
carried by the `version` parameter, as in THORNode.

Implementation note: THORNode extracted shared `validate*Auth` helpers out of
its handler validate functions and called them from both paths. The MAYA port
instead writes **self-contained** ante functions that mirror the auth checks
of the current validate versions without touching them - a deliberately
weaker coupling that keeps the diff purely additive. The ante checks are a
_subset_ of delivery-time validation (they must never reject a tx that
delivery would accept); delivery remains the source of truth.

## 5. Message inventory and gating policy

### 5.1 Consensus messages → require active-node signer

`MsgBan`, `MsgErrataTx`, `MsgNetworkFee`, `MsgObservedTxIn`,
`MsgObservedTxOut`, `MsgSolvency`, `MsgTssPool`\*, `MsgTssKeysignFail`
— ante rejects unless `isSignedByActiveNodeAccounts` (Tss follows THORNode's
special-casing, since keygen members may not all be active yet).

### 5.2 Node CLI messages → per-msg authorization

`MsgSetIPAddress`, `MsgMimir` (admin/node mimir auth, reuse
`validateMimirAuth`-equivalent), `MsgNodePauseChain`, `MsgSetNodeKeys`,
`MsgSetVersion`.

**MAYA-specific additions (no THORNode counterpart, need new ante funcs):**

- `MsgSetAztecAddress` — same shape as `MsgSetIPAddress` (node-account
  signer check).
- `MsgExInfo` — handler requires active-node signer
  (`handler_exinfo.go:99`); ante mirrors that.

**Not needed — `MsgForgiveSlash`:** verified NOT registered in
`x/mayachain/types/codec.go` (neither amino nor interface registry), so it
cannot be decoded from a natively-signed tx at all — it only exists via the
`FORGIVESLASH` deposit memo (`handler.go:252`). No ante func; if it is ever
codec-registered, the default-reject branch covers it until one is written.

### 5.3 User-facing native messages → delivery-funds check

`MsgDeposit`, `MsgSend` — the porting-base behavior is a **balance check
only** (no deduction; that remains in the delivery handlers), but it must
mirror **everything delivery will require**, not just the fee: a wallet
holding only the fee could otherwise pass CheckTx with a larger amount, fail
delivery before the fee is deducted, and spam block space for free with the
next sequence. The ante therefore checks, per signer and aggregated across
all `MsgSend`/`MsgDeposit` msgs of the tx in delivery order
(`anteFundsTracker`):

- **CACAO fee selected** (signer can pay it, mirroring delivery's fee
  selection): bank balance covers sent/deposited amounts plus the CACAO fee.
- **Alternate native asset fee** (no CACAO; `NativeAssetGasEnabled`): bank
  balance covers the amounts plus the fee priced in the sent asset
  (`AssetRequiredForCacaoOut` + `NativeAssetGasAddedBps` premium, skipping
  delivery's precision/pool-depth caps — a safe under-approximation).
- **Trade-asset deposits**: trade-ledger balance covers the deposit amount,
  plus the fee in the trade asset when no CACAO is held.
- **Memo hard-rejects**: deposits with outbound/internal memos, which
  delivery rejects before deducting any fee.
- Chain-halt and single-coin checks delivery applies before fee deduction.

**MAYA divergence:** MAYANode allows paying the native fee in an alternate
native asset when the account holds no CACAO (`handler_send.go:105-125`,
`handler_deposit.go:135-215`). The ante check must mirror that resolution,
otherwise legitimate alt-asset-fee users get locked out of the mempool. This
is the main place where the port is an adaptation, not a copy. The more
robust long-term fix — deducting the native fee in the ante itself, as newer
THORNode does (thornode !4621) — is deliberately out of scope here and
tracked as a follow-up (see §9).

### 5.4 Infrastructure messages → explicit pass-through

- **IBC messages** (client/connection/channel/`MsgTransfer`): MAYANode wires
  ibc-go v2 (THORNode had removed IBC before the ante existed). A
  default-reject switch would break IBC relaying. The IBC msg families must
  be explicitly passed through by the decorator (no mayachain-specific ante).
  MAYANode wires no IBC ante decorator today, so pass-through preserves
  current behavior exactly. Whether IBC should _also_ be gated is a separate
  decision out of scope for P0.
- `banktypes.MsgSend` and other std-SDK messages: bank-module sends are
  already disabled at the params level (`default_send_enabled: false`,
  `send_enabled: []` in genesis — verified in regression exports; confirm
  mainnet genesis matches), so today a raw bank send fails at **delivery**
  but still occupies mempool space — the exact spam shape this port closes.
  Reject at ante. Alternative for later: THORNode HEAD routes
  `*banktypes.MsgSend` through `SendAnteHandler` alongside its own `MsgSend`
  (`x/thorchain/ante.go:183`); adopt only if bank sends are ever re-enabled.

### 5.5 Internal messages → rejected by default

`MsgSwap`, `MsgAddLiquidity`, `MsgWithdrawLiquidity`, `MsgBond`, `MsgUnBond`,
`MsgReBond`, `MsgLeave`, `MsgDonate`, `MsgOutboundTx`, `MsgMigrate`,
`MsgRagnarok`, `MsgRefundTx`, `MsgYggdrasil`, `MsgReserveContributor`,
`MsgNoOp`, `MsgManageMAYAName`, `MsgTradeAccountDeposit`,
`MsgTradeAccountWithdrawal`
— these are constructed internally from observed txs / memos and must never
arrive as natively-signed txs. The default branch of the switch rejects
them. This is the message-type gating the issue calls for.
`MsgManageMAYAName` has no CLI tx command and is memo-driven (`~` memo), so
internal is correct — same treatment as THORNode HEAD, whose ante switch has
no `MsgManageTHORName` case either.

Note: `MsgConsolidate`, `MsgCacaoPoolDeposit`, `MsgCacaoPoolWithdraw`, and
`MsgForgiveSlash` are NOT codec-registered (verified against
`x/mayachain/types/codec.go`) — they cannot be submitted natively at all and
need no classification; the default-reject branch is a backstop if that ever
changes.

The classification above covers all 35 messages registered in
`x/mayachain/types/codec.go` (verified 2026-08-20): 8 consensus (§5.1) +
7 node CLI (§5.2) + 2 native (§5.3) + 18 internal (§5.5). Re-verify against
the codec at implementation time. Any message wrongly classified as internal
would brick a legitimate client — this classification is the highest-risk
step of the port and gets its own review.

## 6. Version gating and consensus safety

The ante handler runs in **both CheckTx and DeliverTx**, so its rejections
are consensus-visible. The port therefore activates behind a network-version
gate, mirroring THORNode:

- Below the activation version (target: **1.133.0**), `AnteDecorator` is a
  pass-through and the decorator chain otherwise matches stock SDK behavior.
  (Corrected at implementation time: mainnet runs **1.132.4** — confirmed via
  the mayanode API on 2026-08-20 — so 1.133.0 is the in-development release,
  and gating there matches THORNode's precedent of gating at the
  in-development version. The earlier 1.134.0 target assumed 1.133.0 was
  already live.)
- At/after the activation version, full gating applies.
- The chain replacement itself (`app/ante_handler.go`) ships in the same
  release. **Version-gate the `InfiniteGasDecorator` too** — THORNode did
  exactly this (its `InfiniteGasDecorator.AnteHandle` passes through below
  v1.115). With both custom decorators gated, the chain below the gate is
  byte-for-byte the stock SDK chain (same decorators, same order) and there
  is **no** consensus delta to verify below the gate. One caveat: THORNode's
  file is a "modified copy of cosmos **v0.45.1** `NewAnteHandler`"; MAYANode
  is on v0.45.9 — diff against v0.45.9's `x/auth/ante/ante.go` when copying
  (also note MAYANode wires no `FeegrantKeeper`, `app/app.go:282`; keep it
  nil as today).

Follow THORNode's two-stage precedent if it de-risks review: stage 1
(plumbing + multiple-deposit rejection), stage 2 (per-msg antes), each with
its own version gate — or collapse into one version since MAYANode ships
both at once with hindsight of THORNode's final shape.

## 7. Testing plan

- **Unit tests** — port `x/thorchain/ante_test.go` (at `04bca25b54`) to
  `x/mayachain/ante_test.go`; extend for MAYA-specific messages
  (`MsgSetAztecAddress`, `MsgExInfo`) and the alt-asset fee path.
  Table-driven case per registered message type: expected
  accept/reject/authorization result — the table doubles as the reviewable
  gating-policy spec.
- **Regression suite** (`test/regression/`) — new suite covering: multi-
  `MsgDeposit` tx rejected; internal msg (e.g. `MsgSwap`) natively signed
  rejected; consensus msg from non-active node rejected; deposit from
  fee-less account rejected; deposit paying fee in alternate native asset
  accepted; behavior identical below the version gate (fork-height
  export comparison).
- **Existing suites must stay green** — in particular anything driving txs
  through `MsgDeposit`/`MsgSend` and node-lifecycle suites; regenerate
  fixtures only where CheckTx ordering visibly changes.
- **Mocknet** — full happy-path: bifrost observation flow (observed txs
  still land), node CLI ops (set-version, set-ip-address, set-node-keys,
  mimir), user deposit/send with and without CACAO balance.
- **Stagenet soak** before mainnet version bump, with explicit checks that
  validator observation txs and churn traffic are unaffected.

## 8. Open questions (resolve before implementation)

1. **`banktypes.MsgSend` policy** — RESOLVED (pending mainnet-genesis
   confirmation): bank sends are param-disabled and already fail at delivery;
   reject in ante (see §5.4).
2. **IBC liveness** — is IBC actually relayed on mainnet/stagenet today? Note
   ibc-transfer's `SendEnabled` is mimir-controlled (`IBCSendEnabled`,
   `handler_mimir.go:236`), and MAYANode wires **no** IBC ante decorator
   today (no `ibcante` in `app/app.go`), so "pass-through" means exactly the
   current behavior. If dormant, pass-through is still the safe choice;
   document either way.
3. **Alt-asset fee matrix** — exact set of native denoms accepted for fee
   payment in `handler_send`/`handler_deposit`, so the ante check matches
   delivery-time behavior 1:1 (a mismatch either re-opens free spam or
   falsely rejects users).
4. **`MsgTssPool` signer nuance** — confirm MAYA's keygen membership rules
   match THORNode's `TssAnteHandler` assumptions (signers may be
   ready/standby nodes during churn, not only active).
5. **Simulation/regression determinism** — confirm the `InfiniteGasDecorator`
   doesn't change any exported gas values in existing fixtures.

## 9. Explicitly out of scope (follow-ups after P0)

Tracked as separate work, sourced from THORNode HEAD:

- **Node tx priority** (`activeNodeAccountsSignerPriority`,
  `ActiveNodePriority`) — blocked on SDK ≥ v0.46 upgrade; revisit with any
  SDK bump. Until then the priority half of GAP-2 remains open and should
  stay flagged on issue #275.
- **Fee deduction inside the ante** (`DeductNativeTxFeeFromAccount`) —
  THORNode's later model where CheckTx state deduction gates the mempool;
  adopt after the base port has soaked, needs the same alt-asset adaptation.
- **Duplicate MAYAName-msg rejection** (`rejectDuplicateTHORNameMsgs`) —
  only relevant if `MsgManageMAYAName` ever becomes externally submittable.
- **secp256r1 signer rejection** — evaluate applicability on SDK v0.45.9
  (the r1 key type registration arrived with later SDKs).

## 10. Deliverables checklist

- [x] `app/ante_handler.go` — custom decorator chain (new)
- [x] `app/app.go` — swap stock ante wiring for the custom chain
- [x] `x/mayachain/ante.go` — `AnteDecorator` + `InfiniteGasDecorator` (new)
- [x] `x/mayachain/handler_*.go` — per-message ante functions (15 THORNode
      ports + 2 MAYA-specific: `MsgSetAztecAddress`, `MsgExInfo`)
- [x] `x/mayachain/ante_test.go` — ported + extended unit tests (new)
- [x] `test/regression/suites/ante/` — new regression suite (plus a
      test-only `tx-swap` op in the harness to exercise internal-msg
      rejection)
- [x] version bump to 1.133.0 (`version`, both `openapi` files) so the gate
      is active in regression and ships with the next release
- [ ] Issue #275 updated: priority sub-item marked blocked-on-SDK-upgrade
