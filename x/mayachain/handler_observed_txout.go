package mayachain

import (
	"context"
	"fmt"
	"strings"

	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"

	"github.com/armon/go-metrics"
	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/telemetry"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// ObservedTxOutHandler process MsgObservedTxOut messages
type ObservedTxOutHandler struct {
	mgr Manager
}

// NewObservedTxOutHandler create a new instance of ObservedTxOutHandler
func NewObservedTxOutHandler(mgr Manager) ObservedTxOutHandler {
	return ObservedTxOutHandler{
		mgr: mgr,
	}
}

// Run is the main entry point for ObservedTxOutHandler
func (h ObservedTxOutHandler) Run(ctx cosmos.Context, m cosmos.Msg) (*cosmos.Result, error) {
	msg, ok := m.(*MsgObservedTxOut)
	if !ok {
		return nil, errInvalidMessage
	}
	if err := h.validate(ctx, *msg); err != nil {
		ctx.Logger().Error("MsgObserveTxOut failed validation", "error", err)
		return nil, err
	}
	result, err := h.handle(ctx, *msg)
	if err != nil {
		ctx.Logger().Error("fail to handle MsgObserveTxOut", "error", err)
	}
	return result, err
}

func (h ObservedTxOutHandler) validate(ctx cosmos.Context, msg MsgObservedTxOut) error {
	version := h.mgr.GetVersion()
	if version.GTE(semver.MustParse("0.1.0")) {
		return h.validateV1(ctx, msg)
	}
	return errInvalidVersion
}

func (h ObservedTxOutHandler) validateV1(ctx cosmos.Context, msg MsgObservedTxOut) error {
	if err := msg.ValidateBasic(); err != nil {
		return err
	}

	if !isSignedByActiveNodeAccounts(ctx, h.mgr.Keeper(), msg.GetSigners()) {
		return cosmos.ErrUnauthorized(fmt.Sprintf("%+v are not authorized", msg.GetSigners()))
	}

	return nil
}

func (h ObservedTxOutHandler) handle(ctx cosmos.Context, msg MsgObservedTxOut) (*cosmos.Result, error) {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // exact SOL self-send check
		return h.handleV136(ctx, msg)
	case version.GTE(semver.MustParse("1.133.0")): // atomic outbound-slash + vault SubFunds clamp detection + audit Issue A filter
		return h.handleV133(ctx, msg)
	case version.GTE(semver.MustParse("1.130.0")):
		return h.handleV130(ctx, msg)
	case version.GTE(semver.MustParse("1.127.0")):
		return h.handleV127(ctx, msg)
	case version.GTE(semver.MustParse("1.114.0")):
		return h.handleV114(ctx, msg)
	case version.GTE(semver.MustParse("1.112.0")):
		return h.handleV112(ctx, msg)
	case version.GTE(semver.MustParse("1.104.0")):
		return h.handleV104(ctx, msg)
	case version.GTE(semver.MustParse("1.96.0")):
		return h.handleV96(ctx, msg)
	default:
		return nil, errBadVersion
	}
}

func (h ObservedTxOutHandler) preflight(ctx cosmos.Context, voter ObservedTxVoter, nas NodeAccounts, tx ObservedTx, signer cosmos.AccAddress) (ObservedTxVoter, bool) {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // exact SOL ids/addresses and memo in the vote partition
		return h.preflightV136(ctx, voter, nas, tx, signer)
	case version.GTE(semver.MustParse("1.135.0")): // bind aggregator metadata to the consensus tally
		return h.preflightV135(ctx, voter, nas, tx, signer)
	case version.GTE(semver.MustParse("1.129.0")):
		return h.preflightV129(ctx, voter, nas, tx, signer)
	default:
		return h.preflightV89(ctx, voter, nas, tx, signer)
	}
}

func (h ObservedTxOutHandler) preflightV129(ctx cosmos.Context, voter ObservedTxVoter, nas NodeAccounts, tx ObservedTx, signer cosmos.AccAddress) (ObservedTxVoter, bool) {
	observeSlashPoints := h.mgr.GetConstants().GetInt64Value(constants.ObserveSlashPoints)
	observeFlex := h.mgr.GetConstants().GetInt64Value(constants.ObservationDelayFlexibility)
	ok := false

	slashCtx := ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
		telemetry.NewLabel("reason", "failed_observe_txout"),
		telemetry.NewLabel("chain", string(tx.Tx.Chain)),
	}))
	h.mgr.Slasher().IncSlashPoints(slashCtx, observeSlashPoints, signer)

	if err := h.mgr.Keeper().SetLastObserveHeight(ctx, tx.Tx.Chain, signer, tx.BlockHeight); err != nil {
		ctx.Logger().Error("fail to save last observe height", "error", err, "signer", signer, "chain", tx.Tx.Chain)
	}
	if !voter.Add(tx, signer) {
		// when the signer already sign it
		return voter, ok
	}
	// Outbound memos can have | data passthrough,
	// so linked TxID extracted with memo parsing and GetTxID
	// rather than strings.Split .
	if memo, err := ParseMemoWithMAYANames(ctx, h.mgr.Keeper(), tx.Tx.Memo); err != nil {
		ctx.Logger().Error("fail to parse outbound memo", "error", err, "memo", tx.Tx.Memo)
	} else if inhash := memo.GetTxID(); !inhash.IsEmpty() {
		h.mgr.Keeper().SetObservedLink(ctx, inhash, tx.Tx.ID)
	}
	if voter.HasFinalised(nas) {
		if voter.FinalisedHeight == 0 {
			ok = true
			voter.FinalisedHeight = ctx.BlockHeight()
			voter.Tx = voter.GetTx(nas)
			// tx has consensus now, so decrease the slashing point for all the signers whom voted for it
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, voter.Tx.GetSigners()...)

		} else if ctx.BlockHeight() <= (voter.FinalisedHeight+observeFlex) && voter.Tx.Equals(tx) {
			// event the tx had been processed , given the signer just a bit late , so we still take away their slash points
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, signer)
		}
	}
	h.mgr.Keeper().SetObservedTxOutVoter(ctx, voter)

	// Check to see if we have enough identical observations to process the transaction
	return voter, ok
}

// preflightV136 is preflightV135 with votes grouped and tallied on the
// observation compared exactly where case matters (ObservedTxVoter.AddV136,
// GetTxV136): a case variant of a SOL tx id or address, or of the memo, is a
// separate candidate and cannot take the honest signers' quorum. It also gives
// the observe slash point of a not-final observation back: once not-final
// consensus forms, as the inbound preflight does; at final consensus, when
// not-final consensus never formed; and for a node's first not-final vote that
// lands within ObservationDelayFlexibility of either consensus. A node's later
// not-final votes for the same tx keep their point.
func (h ObservedTxOutHandler) preflightV136(ctx cosmos.Context, voter ObservedTxVoter, nas NodeAccounts, tx ObservedTx, signer cosmos.AccAddress) (ObservedTxVoter, bool) {
	observeSlashPoints := h.mgr.GetConstants().GetInt64Value(constants.ObserveSlashPoints)
	observeFlex := h.mgr.GetConstants().GetInt64Value(constants.ObservationDelayFlexibility)
	ok := false

	slashCtx := ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
		telemetry.NewLabel("reason", "failed_observe_txout"),
		telemetry.NewLabel("chain", string(tx.Tx.Chain)),
	}))
	h.mgr.Slasher().IncSlashPoints(slashCtx, observeSlashPoints, signer)

	if err := h.mgr.Keeper().SetLastObserveHeight(ctx, tx.Tx.Chain, signer, tx.BlockHeight); err != nil {
		ctx.Logger().Error("fail to save last observe height", "error", err, "signer", signer, "chain", tx.Tx.Chain)
	}
	// Checked before AddV136, so this vote is not counted as its own earlier one.
	firstNotFinal := !tx.IsFinal() && !hasNotFinalVote(voter, tx, signer)
	if !voter.AddV136(tx, signer) {
		// when the signer already sign it
		return voter, ok
	}
	// Outbound memos can have | data passthrough,
	// so linked TxID extracted with memo parsing and GetTxID
	// rather than strings.Split .
	if memo, err := ParseMemoWithMAYANames(ctx, h.mgr.Keeper(), tx.Tx.Memo); err != nil {
		ctx.Logger().Error("fail to parse outbound memo", "error", err, "memo", tx.Tx.Memo)
	} else if inhash := memo.GetTxID(); !inhash.IsEmpty() {
		h.mgr.Keeper().SetObservedLink(ctx, inhash, tx.Tx.ID)
	}
	if voter.HasFinalisedV136(nas) {
		switch {
		case voter.FinalisedHeight == 0:
			ok = true
			voter.FinalisedHeight = ctx.BlockHeight()
			voter.Tx = voter.GetTxV136(nas)
			// tx has consensus now, so decrease the slashing point for all the signers whom voted for it
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, voter.Tx.GetSigners()...)
			if voter.Height == 0 {
				// Not-final consensus never formed, so nothing else gives back the
				// points of the not-final votes recorded so far.
				h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, notFinalConsensusSigners(voter)...)
			}
		case ctx.BlockHeight() <= (voter.FinalisedHeight+observeFlex) && voter.Tx.EqualsV136(tx):
			// event the tx had been processed , given the signer just a bit late , so we still take away their slash points
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, signer)
		case ctx.BlockHeight() <= (voter.FinalisedHeight+observeFlex) && firstNotFinal && voter.Tx.EqualsConsensusV136(tx):
			// The node's first not-final vote landed just after final consensus,
			// e.g. its mempool scan ran late.
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, signer)
		}
	}
	// From 1.136.0 bifrost posts a vault spend seen in the mempool as not final.
	// MAYAChain keeps it as evidence (the observed link stops LackSigning from
	// moving the outbound to another vault) but does not process it. Give the
	// observe slash point back once that observation reaches consensus, as for
	// inbounds; voter.Height records when. The final observation later gives back
	// the point of its own vote.
	if !ok && voter.FinalisedHeight == 0 && !tx.IsFinal() && voter.HasConsensusV136(nas) {
		if voter.Height == 0 {
			voter.Height = ctx.BlockHeight()
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, notFinalConsensusSigners(voter)...)
		} else if ctx.BlockHeight() <= (voter.Height+observeFlex) && firstNotFinal && voter.Tx.EqualsConsensusV136(tx) {
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, signer)
		}
	}
	h.mgr.Keeper().SetObservedTxOutVoter(ctx, voter)

	// Check to see if we have enough identical observations to process the transaction
	return voter, ok
}

// notFinalConsensusSigners returns, once each and in vote order, the signers of
// every not-final observation that matches the voter's consensus tx, final or
// not. Observers can report different block heights for a mempool tx, and AddV136
// keeps those votes in separate entries; a node with several of them gets one
// point back.
func notFinalConsensusSigners(voter ObservedTxVoter) []cosmos.AccAddress {
	var signers []cosmos.AccAddress
	seen := map[string]bool{}
	for _, item := range voter.Txs {
		if item.IsFinal() || !item.EqualsConsensusV136(voter.Tx) {
			continue
		}
		for _, signer := range item.GetSigners() {
			if !seen[signer.String()] {
				seen[signer.String()] = true
				signers = append(signers, signer)
			}
		}
	}
	return signers
}

// hasNotFinalVote reports whether signer already voted a not-final observation
// of tx, at any block height.
func hasNotFinalVote(voter ObservedTxVoter, tx ObservedTx, signer cosmos.AccAddress) bool {
	for _, item := range voter.Txs {
		if !item.IsFinal() && item.HasSigned(signer) && item.EqualsConsensusV136(tx) {
			return true
		}
	}
	return false
}

// preserveSlashHalts re-applies to the outer ctx any protective halt mimirs that
// the slash tripped inside the (now-discarded) slash cache. A large slash sets
// StopFundYggdrasil and Halt<Chain>Chain early in SlashVaultToLP, so a slash
// failure that discards the cache (pool-subsidy failures no longer propagate —
// they freeze the affected pool instead) would otherwise also drop those halts —
// exactly when they should stay in place, since the funds already left the vault.
func (h ObservedTxOutHandler) preserveSlashHalts(ctx, cacheCtx cosmos.Context, coins common.Coins) {
	keys := []string{mimirStopFundYggdrasil}
	seen := make(map[common.Chain]bool)
	for _, c := range coins {
		chain := c.Asset.GetChain()
		if seen[chain] {
			continue
		}
		seen[chain] = true
		keys = append(keys, fmt.Sprintf("Halt%sChain", chain))
	}
	for _, key := range keys {
		cacheVal, cerr := h.mgr.Keeper().GetMimir(cacheCtx, key)
		if cerr != nil || cacheVal <= 0 {
			continue
		}
		// Only re-apply when the cache actually set/changed it; leave an existing
		// outer value untouched.
		if outerVal, oerr := h.mgr.Keeper().GetMimir(ctx, key); oerr == nil && outerVal == cacheVal {
			continue
		}
		h.mgr.Keeper().SetMimir(ctx, key, cacheVal)
		if key != mimirStopFundYggdrasil {
			lockNetworkHaltMimir(ctx, h.mgr, key)
		}
		evt := NewEventSetMimir(strings.ToUpper(key), fmt.Sprintf("%d", cacheVal))
		if err := h.mgr.EventMgr().EmitEvent(ctx, evt); err != nil {
			ctx.Logger().Error("fail to emit set_mimir event", "error", err)
		}
	}
}

// handleV136 is handleV133 with the vault self-send check made exact for SOL:
// base58 is case sensitive, so a payment to a case variant of the vault
// address leaves the vault and must be debited.
func (h ObservedTxOutHandler) handleV136(ctx cosmos.Context, msg MsgObservedTxOut) (*cosmos.Result, error) {
	msg.Txs = filterPoisonedOutbounds(ctx, h.mgr.Keeper(), msg.Txs)

	activeNodeAccounts, err := h.mgr.Keeper().ListActiveValidators(ctx)
	if err != nil {
		return nil, wrapError(ctx, err, "fail to get list of active node accounts")
	}

	handler := NewInternalHandler(h.mgr)

	for _, tx := range msg.Txs {
		// slashObservedOutbound slashes the observing vault for an outbound that
		// is irrevocable (the funds already left the vault) but cannot be
		// reconciled to an authorized, scheduled outbound. Mirrors the memoless
		// /inbound slash below and THORChain !4895.
		// The slash penalty is always sized on coins+gas (toSlash): the vault
		// irrevocably paid both. The pools are reconciled for poolLoss only:
		// gasAccounted is true when addGasFees already ran for this observation,
		// so the gas is being reconciled by the GasManager (pool debit + Reserve
		// reimbursement at EndBlock) and including it in the pool loss would debit
		// the pool for the same gas twice (MR !835 review). The VAULT is always
		// debited for coins+gas (toDebit).
		slashObservedOutbound := func(reason string, gasAccounted bool) {
			toSlash := tx.Tx.Coins.Copy().Add(tx.Tx.Gas.ToCoins()...)
			poolLoss := tx.Tx.Coins.Copy()
			if !gasAccounted {
				poolLoss = poolLoss.Add(tx.Tx.Gas.ToCoins()...)
			}
			toDebit := tx.Tx.Coins.Copy().Add(tx.Tx.Gas.ToCoins()...)
			// Perform the slash, pool subsidy, and vault debit inside a cache so that a
			// slash failure discards every mutation (pool, bond-provider LP units, and
			// vault) atomically instead of committing partial state on the outer store.
			// Pool-subsidy failures do NOT discard the slash: subsidizePoolWithSlashBond
			// keeps the truthful accounting (asset debited, CACAO credit skipped) and
			// suspends any pool whose subsidy cannot be funded (chain-halting for gas /
			// unreadable / unwritable pools), so the discard below only fires on
			// failures before/after the subsidy stage.
			// debitVaultOuter records the irrevocable on-chain spend on the OUTER
			// store. The funds left the vault regardless of whether the slash
			// bookkeeping can commit, and the voter is marked done by the caller,
			// so a discarded cache must never also discard this debit — the vault
			// would keep claiming funds it no longer holds with no retry path
			// (MR !835 review).
			debitVaultOuter := func() {
				v, gerr := h.mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
				if gerr != nil {
					ctx.Logger().Error("fail to get vault for outer debit after slash failure", "error", gerr)
					return
				}
				detectVaultSubFundsClamp(ctx, h.mgr, v, tx, toDebit)
				v.SubFunds(toDebit)
				if serr := h.mgr.Keeper().SetVault(ctx, v); serr != nil {
					ctx.Logger().Error("fail to save vault after outer debit", "error", serr)
				}
			}
			cacheCtx, commit := ctx.CacheContext()
			slashCtx := cacheCtx.WithContext(context.WithValue(cacheCtx.Context(), constants.CtxMetricLabels, []metrics.Label{
				telemetry.NewLabel("reason", reason),
				telemetry.NewLabel("chain", string(tx.Tx.Chain)),
			}))
			if serr := h.mgr.Slasher().SlashVaultToLPWithPoolLoss(slashCtx, tx.ObservedPubKey, toSlash, poolLoss, h.mgr, true); serr != nil {
				ctx.Logger().Error("fail to slash vault for outbound, discarding partial slash state", "error", serr, "reason", reason)
				// The slash accounting is discarded, but any protective halt the slash
				// tripped (PauseOnSlashThreshold -> StopFundYggdrasil / Halt<Chain>Chain)
				// must still take effect on the outer store: the funds already left the
				// vault irrevocably, so the halt is exactly what we want to keep.
				h.preserveSlashHalts(ctx, cacheCtx, toSlash)
				debitVaultOuter()
				return
			}
			slashVault, gerr := h.mgr.Keeper().GetVault(cacheCtx, tx.ObservedPubKey)
			if gerr != nil {
				ctx.Logger().Error("fail to get vault for outbound slash, discarding slash", "error", gerr)
				h.preserveSlashHalts(ctx, cacheCtx, toSlash)
				debitVaultOuter()
				return
			}
			// Detect SafeSub clamping on the slash debit: bifrost reports the vault
			// sent toSlash, but if the tracked balance is below that, SubFunds clamps
			// to zero and the divergence becomes phantom credit on the vault. Run on
			// the outer ctx so the halt/security event survives a slash discard.
			detectVaultSubFundsClamp(ctx, h.mgr, slashVault, tx, toDebit)
			slashVault.SubFunds(toDebit)
			if serr := h.mgr.Keeper().SetVault(cacheCtx, slashVault); serr != nil {
				ctx.Logger().Error("fail to save vault after outbound slash, discarding slash", "error", serr)
				h.preserveSlashHalts(ctx, cacheCtx, toSlash)
				debitVaultOuter()
				return
			}
			commit()
			ctx.EventManager().EmitEvents(cacheCtx.EventManager().Events())
		}
		// check we are sending from a valid vault
		if !h.mgr.Keeper().VaultExists(ctx, tx.ObservedPubKey) {
			ctx.Logger().Info("Not valid Observed Pubkey", tx.ObservedPubKey)
			continue
		}
		if tx.KeysignMs > 0 {
			var keysignMetric *types.TssKeysignMetric
			keysignMetric, err = h.mgr.Keeper().GetTssKeysignMetric(ctx, tx.Tx.ID)
			if err != nil {
				ctx.Logger().Error("fail to get keysign metric", "error", err)
			} else {
				keysignMetric.AddNodeTssTime(msg.Signer, tx.KeysignMs)
				h.mgr.Keeper().SetTssKeysignMetric(ctx, keysignMetric)
			}
		}
		var voter ObservedTxVoter
		voter, err = h.mgr.Keeper().GetObservedTxOutVoter(ctx, tx.Tx.ID)
		if err != nil {
			ctx.Logger().Error("fail to get tx out voter", "error", err)
			continue
		}

		// check whether the tx has consensus
		voter, ok := h.preflight(ctx, voter, activeNodeAccounts, tx, msg.Signer)
		if !ok {
			if voter.FinalisedHeight == ctx.BlockHeight() {
				// we've already process the transaction, but we should still
				// update the observing addresses
				h.mgr.ObMgr().AppendObserver(tx.Tx.Chain, msg.GetSigners())
			}
			continue
		}
		ctx.Logger().Info("handleMsgObservedTxOut request", "Tx:", tx.String())

		// if memo isn't valid or its an inbound memo, and its funds moving
		// from a yggdrasil vault, slash the node
		memo, _ := ParseMemoWithMAYANames(ctx, h.mgr.Keeper(), tx.Tx.Memo)
		if memo.IsEmpty() || memo.IsInbound() {
			// memoless / inbound-memo outbound from one of our vaults: the funds left
			// irrevocably, so slash the vault (atomically, via the shared helper).
			slashObservedOutbound("sent_extra_funds", false)
			continue
		}

		txOut := voter.GetTx(activeNodeAccounts) // get consensus tx, in case our for loop is incorrect
		txOut.Tx.Memo = tx.Tx.Memo
		m, err := processOneTxIn(ctx, h.mgr.GetVersion(), h.mgr.Keeper(), txOut, msg.Signer)
		if err != nil {
			ctx.Logger().Error("fail to process txOut",
				"error", err,
				"tx", tx.Tx.String())
			// outbound funds already left the vault but cannot be reconciled to an
			// authorized outbound; slash the observing vault.
			slashObservedOutbound("invalid_outbound", false)
			// mark the voter done regardless (thornode does this unconditionally)
			// so the outbound is not re-scheduled/re-sent and the voter state
			// does not drift.
			voter.SetDone()
			h.mgr.Keeper().SetObservedTxOutVoter(ctx, voter)
			continue
		}

		// Apply Gas fees
		if err = addGasFees(ctx, h.mgr, tx); err != nil {
			ctx.Logger().Error("fail to add gas fee", "error", err)
			continue
		}

		// add addresses to observing addresses. This is used to detect
		// active/inactive observing node accounts
		h.mgr.ObMgr().AppendObserver(tx.Tx.Chain, txOut.GetSigners())

		// emit tss keysign metrics
		if tx.KeysignMs > 0 {
			var keysignMetric *types.TssKeysignMetric
			keysignMetric, err = h.mgr.Keeper().GetTssKeysignMetric(ctx, tx.Tx.ID)
			if err != nil {
				ctx.Logger().Error("fail to get tss keysign metric", "error", err, "hash", tx.Tx.ID)
			} else {
				evt := NewEventTssKeysignMetric(keysignMetric.TxID, keysignMetric.GetMedianTime())
				if err = h.mgr.EventMgr().EmitEvent(ctx, evt); err != nil {
					ctx.Logger().Error("fail to emit tss metric event", "error", err)
				}
			}
		}
		_, err = handler(ctx, m)
		if err != nil {
			ctx.Logger().Error("handler failed:", "error", err)
			slashObservedOutbound("failed_outbound", true)
			// mark the voter done regardless (thornode does this unconditionally)
			// so the outbound is not re-scheduled/re-sent and the voter state
			// does not drift.
			voter.SetDone()
			h.mgr.Keeper().SetObservedTxOutVoter(ctx, voter)
			continue
		}
		voter.SetDone()
		h.mgr.Keeper().SetObservedTxOutVoter(ctx, voter)
		// process the msg first , and then deduct the fund from vault last
		// If sending from one of our vaults, decrement coins
		vault, err := h.mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
		if err != nil {
			ctx.Logger().Error("fail to get vault", "error", err)
			continue
		}

		if !isVaultSelfSendV136(tx.Tx) {
			// Don't add to or subtract from vault balances when the sender and recipient are the same
			// (particularly avoid Consolidate SafeSub zeroing of vault balances).
			// Detect SafeSub clamping: an outbound observation should never debit
			// more than the vault's tracked balance. When it does, an earlier debit
			// was silently dropped (the L1 sent the funds, but MAYANode could not
			// fully account for it) and the vault now carries phantom credit. This
			// is a real solvency divergence - halt signing and trading on the chain
			// and emit a security event so operators can investigate.
			detectVaultSubFundsClamp(ctx, h.mgr, vault, tx, tx.Tx.Coins)
			vault.SubFunds(tx.Tx.Coins)
			vault.OutboundTxCount++
		}
		if vault.IsAsgard() && memo.IsType(TxMigrate) {
			// only remove the block height that had been specified in the memo
			vault.RemovePendingTxBlockHeights(memo.GetBlockHeight())
		}

		if !vault.HasFunds() && vault.Status == RetiringVault {
			// we have successfully removed all funds from a retiring vault,
			// mark it as inactive
			vault.Status = InactiveVault
		}
		// if the vault is frozen, then unfreeze it. Since we saw that a
		// transaction was signed
		for _, coin := range tx.Tx.Coins {
			for i := range vault.Frozen {
				if strings.EqualFold(coin.Asset.GetChain().String(), vault.Frozen[i]) {
					vault.Frozen = append(vault.Frozen[:i], vault.Frozen[i+1:]...)
					break
				}
			}
		}
		if err := h.mgr.Keeper().SetVault(ctx, vault); err != nil {
			ctx.Logger().Error("fail to save vault", "error", err)
			continue
		}
	}
	return &cosmos.Result{}, nil
}

// ObservedTxOutAnteHandler called by the ante handler to gate mempool entry
// and also during deliver. Store changes will persist if this function
// succeeds, regardless of the success of the transaction.
func ObservedTxOutAnteHandler(ctx cosmos.Context, v semver.Version, k keeper.Keeper, msg MsgObservedTxOut) error {
	if !isSignedByActiveNodeAccounts(ctx, k, msg.GetSigners()) {
		return cosmos.ErrUnauthorized(fmt.Sprintf("%+v are not authorized", msg.GetSigners()))
	}
	return nil
}
