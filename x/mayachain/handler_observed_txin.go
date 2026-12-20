package mayachain

import (
	"context"
	"fmt"
	"sort"

	"github.com/armon/go-metrics"
	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/telemetry"
	se "github.com/cosmos/cosmos-sdk/types/errors"

	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

// ObservedTxInHandler to handle MsgObservedTxIn
type ObservedTxInHandler struct {
	mgr Manager
}

// NewObservedTxInHandler create a new instance of ObservedTxInHandler
func NewObservedTxInHandler(mgr Manager) ObservedTxInHandler {
	return ObservedTxInHandler{
		mgr: mgr,
	}
}

// Run is the main entry point of ObservedTxInHandler
func (h ObservedTxInHandler) Run(ctx cosmos.Context, m cosmos.Msg) (*cosmos.Result, error) {
	msg, ok := m.(*MsgObservedTxIn)
	if !ok {
		return nil, errInvalidMessage
	}
	ctx.Logger().Debug("got MsgObservedTxIn")
	err := h.validate(ctx, *msg)
	if err != nil {
		ctx.Logger().Error("MsgObservedTxIn failed validation", "error", err)
		return nil, err
	}

	result, err := h.handle(ctx, *msg)
	if err != nil {
		ctx.Logger().Error("fail to handle MsgObservedTxIn message", "error", err)
	}
	return result, err
}

func (h ObservedTxInHandler) validate(ctx cosmos.Context, msg MsgObservedTxIn) error {
	version := h.mgr.GetVersion()
	if version.GTE(semver.MustParse("0.1.0")) {
		return h.validateV1(ctx, msg)
	}
	return errInvalidVersion
}

func (h ObservedTxInHandler) validateV1(ctx cosmos.Context, msg MsgObservedTxIn) error {
	if err := msg.ValidateBasic(); err != nil {
		return err
	}

	if !isSignedByActiveNodeAccounts(ctx, h.mgr.Keeper(), msg.GetSigners()) {
		return cosmos.ErrUnauthorized(fmt.Sprintf("%+v are not authorized", msg.GetSigners()))
	}

	return nil
}

func (h ObservedTxInHandler) handle(ctx cosmos.Context, msg MsgObservedTxIn) (*cosmos.Result, error) {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // exact SOL self-send check
		return h.handleV136(ctx, msg)
	case version.GTE(semver.MustParse("1.135.0")): // bind aggregator metadata to the consensus tally
		return h.handleV135(ctx, msg)
	case version.GTE(semver.MustParse("1.133.0")):
		return h.handleV133(ctx, msg)
	case version.GTE(semver.MustParse("1.127.0")): // zoly/guard-out-memo-len
		return h.handleV127(ctx, msg)
	case version.GTE(semver.MustParse("1.124.0")):
		return h.handleV124(ctx, msg)
	case version.GTE(semver.MustParse("1.112.0")):
		return h.handleV112(ctx, msg)
	case version.GTE(semver.MustParse("1.89.0")):
		return h.handleV89(ctx, msg)
	case version.GTE(semver.MustParse("0.78.0")):
		return h.handleV78(ctx, msg)
	}
	return nil, errBadVersion
}

// handleV136 is handleV135 (Least Authority Issue A filter, consensus tallied
// with the aggregator metadata) with the vault self-send check made exact for
// SOL: base58 is case sensitive, so a case variant of the vault address is
// another account. Consensus is read with HasFinalisedV136 and
// consensusBlockHeightV136, matching the vote partition of preflightV136.
func (h ObservedTxInHandler) handleV136(ctx cosmos.Context, msg MsgObservedTxIn) (*cosmos.Result, error) {
	msg.Txs = filterPoisonedInbounds(ctx, h.mgr.Keeper(), msg.Txs)

	activeNodeAccounts, err := h.mgr.Keeper().ListActiveValidators(ctx)
	if err != nil {
		return nil, wrapError(ctx, err, "fail to get list of active node accounts")
	}
	handler := NewInternalHandler(h.mgr)
	for _, tx := range msg.Txs {
		// check we are sending to a valid vault
		if !h.mgr.Keeper().VaultExists(ctx, tx.ObservedPubKey) {
			ctx.Logger().Info("Not valid Observed Pubkey", "observed pub key", tx.ObservedPubKey)
			continue
		}

		voter, err := h.mgr.Keeper().GetObservedTxInVoter(ctx, tx.Tx.ID)
		if err != nil {
			ctx.Logger().Error("fail to get tx in voter", "error", err)
			continue
		}

		voter, isConsensus := h.preflight(ctx, voter, activeNodeAccounts, tx, msg.Signer)
		if !isConsensus {
			if voter.Height == ctx.BlockHeight() || voter.FinalisedHeight == ctx.BlockHeight() {
				// we've already process the transaction, but we should still
				// update the observing addresses
				h.mgr.ObMgr().AppendObserver(tx.Tx.Chain, msg.GetSigners())
			}
			continue
		}

		// all logic after this is upon consensus

		ctx.Logger().Info("handleMsgObservedTxIn request", "Tx:", tx.String())
		if voter.Reverted {
			ctx.Logger().Info("tx had been reverted", "Tx", tx.String())
			continue
		}

		vault, err := h.mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
		if err != nil {
			ctx.Logger().Error("fail to get vault", "error", err)
			continue
		}

		voter.Tx.Tx.Memo = tx.Tx.Memo

		hasFinalised := voter.HasFinalisedV136(activeNodeAccounts)
		// memo errors are ignored here and will be caught later in processing,
		// after vault update, voter setup, etc and the coin will be refunded
		memo, _ := ParseMemoWithMAYANames(ctx, h.mgr.Keeper(), tx.Tx.Memo)

		// Update vault balances from inbounds with Migrate memos immediately,
		// to minimise any gap between outbound and inbound observations.
		// TODO: In future somehow update both balances in a single action,
		// so the ActiveVault balance increase is guaranteed to never be early nor late?
		if hasFinalised || memo.IsType(TxMigrate) {
			if vault.IsAsgard() && !voter.UpdatedVault {
				if !isVaultSelfSendV136(tx.Tx) {
					// Don't add to or subtract from vault balances when the sender and recipient are the same
					// (particularly avoid Consolidate SafeSub zeroing of vault balances).
					vault.AddFunds(tx.Tx.Coins)
					vault.InboundTxCount++
				}
				voter.UpdatedVault = true
			}

			if vault.IsYggdrasil() && memo.IsType(TxYggdrasilFund) {
				// only add the fund to yggdrasil vault when the memo is yggdrasil+
				// no one should send fund to yggdrasil vault , if somehow scammer / airdrop send fund to yggdrasil vault
				// those will be ignored
				// also only asgard will send fund to yggdrasil , thus doesn't need to have confirmation counting
				var fromAsgard bool
				fromAsgard, err = h.isFromAsgard(ctx, tx)
				if err != nil {
					ctx.Logger().Error("fail to determinate whether fund is from asgard or not, let's assume it is not", "error", err)
				}
				// make sure only funds replenished from asgard will be added to vault
				if !voter.UpdatedVault && fromAsgard {
					vault.AddFunds(tx.Tx.Coins)
					voter.UpdatedVault = true
				}
				vault.RemovePendingTxBlockHeights(memo.GetBlockHeight())
			}
		}

		// Never take the external chain height from the quorum-crossing signer's
		// own observation: block heights are not part of the consensus identity,
		// so it is attacker-chosen and the watermark is monotonic.
		if height := consensusBlockHeightV136(voter, activeNodeAccounts); height > 0 {
			if err = h.mgr.Keeper().SetLastChainHeight(ctx, tx.Tx.Chain, height); err != nil {
				ctx.Logger().Error("fail to set last chain height", "error", err)
			}
		} else {
			ctx.Logger().Info("no matching observation for consensus block height, skipping last chain height update", "chain", tx.Tx.Chain, "tx", tx.Tx.ID)
		}

		// save the changes in Tx Voter to key value store
		h.mgr.Keeper().SetObservedTxInVoter(ctx, voter)
		if err = h.mgr.Keeper().SetVault(ctx, vault); err != nil {
			ctx.Logger().Error("fail to set vault", "error", err)
			continue
		}

		if !vault.IsAsgard() {
			ctx.Logger().Info("Vault is not an Asgard vault, transaction ignored.")
			continue
		}

		if memo.IsOutbound() || memo.IsInternal() {
			// do not process outbound handlers here, or internal handlers
			continue
		}

		// add addresses to observing addresses. This is used to detect
		// active/inactive observing node accounts

		h.mgr.ObMgr().AppendObserver(tx.Tx.Chain, voter.Tx.GetSigners())

		if !hasFinalised {
			ctx.Logger().Info("transaction pending confirmation counting", "hash", voter.TxID)
			continue
		}

		if vault.Status == InactiveVault {
			ctx.Logger().Error("observed tx on inactive vault", "tx", tx.String())
			if newErr := refundTx(ctx, tx, h.mgr, CodeInvalidVault, "observed inbound tx to an inactive vault", ""); newErr != nil {
				ctx.Logger().Error("fail to refund", "error", newErr)
			}
			continue
		}

		// construct msg from memo
		m, txErr := processOneTxIn(ctx, h.mgr.GetVersion(), h.mgr.Keeper(), voter.Tx, msg.Signer)
		if txErr != nil {
			ctx.Logger().Error("fail to process inbound tx", "error", txErr.Error(), "tx hash", tx.Tx.ID.String())
			if newErr := refundTx(ctx, tx, h.mgr, CodeInvalidMemo, txErr.Error(), ""); nil != newErr {
				ctx.Logger().Error("fail to refund", "error", newErr)
			}
			continue
		}

		if err = validateOutboundMemoLengthV136(m, voter.Tx, h.mgr.GetVersion(), zecSaplingOutputsDisabled(ctx, h.mgr.Keeper(), h.mgr.GetVersion())); err != nil {
			ctx.Logger().Error("outbound memo too long", "error", err, "tx hash", tx.Tx.ID.String())
			if newErr := refundTx(ctx, tx, h.mgr, CodeInvalidMemo, err.Error(), ""); nil != newErr {
				ctx.Logger().Error("fail to refund", "error", newErr)
			}
			continue
		}

		// check if we've halted trading
		swapMsg, isSwap := m.(*MsgSwap)
		_, isAddLiquidity := m.(*MsgAddLiquidity)

		if isSwap || isAddLiquidity {
			if h.mgr.Keeper().IsTradingHalt(ctx, m) || h.mgr.Keeper().RagnarokInProgress(ctx) {
				if newErr := refundTx(ctx, tx, h.mgr, se.ErrUnauthorized.ABCICode(), "trading halted", ""); nil != newErr {
					ctx.Logger().Error("fail to refund for halted trading", "error", newErr)
				}
				continue
			}
		}

		// if its a swap, send it to our queue for processing later
		if isSwap {
			h.addSwap(ctx, *swapMsg)
			continue
		}

		_, err = handler(ctx, m)
		if err != nil {
			if err = refundTx(ctx, tx, h.mgr, CodeTxFail, err.Error(), ""); err != nil {
				ctx.Logger().Error("fail to refund", "error", err)
			}
			continue
		}

		// if an outbound is not expected, mark the voter as done
		if !memo.GetType().HasOutbound() {
			// retrieve the voter from store in case the handler caused a change
			voter, err = h.mgr.Keeper().GetObservedTxInVoter(ctx, tx.Tx.ID)
			if err != nil {
				return nil, fmt.Errorf("fail to get voter")
			}
			voter.SetDone()
			h.mgr.Keeper().SetObservedTxInVoter(ctx, voter)
		}
	}
	return &cosmos.Result{}, nil
}

func (h ObservedTxInHandler) preflight(ctx cosmos.Context, voter ObservedTxVoter, nas NodeAccounts, tx ObservedTx, signer cosmos.AccAddress) (ObservedTxVoter, bool) {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // exact SOL ids/addresses and memo in the vote partition
		return h.preflightV136(ctx, voter, nas, tx, signer)
	case version.GTE(semver.MustParse("1.135.0")): // bind aggregator metadata to the consensus tally
		return h.preflightV135(ctx, voter, nas, tx, signer)
	case version.GTE(semver.MustParse("1.110.0")):
		return h.preflightV110(ctx, voter, nas, tx, signer)
	default:
		return h.preflightV1(ctx, voter, nas, tx, signer)
	}
}

func (h ObservedTxInHandler) preflightV110(ctx cosmos.Context, voter ObservedTxVoter, nas NodeAccounts, tx ObservedTx, signer cosmos.AccAddress) (ObservedTxVoter, bool) {
	observeSlashPoints := h.mgr.GetConstants().GetInt64Value(constants.ObserveSlashPoints)
	observeFlex := h.mgr.GetConstants().GetInt64Value(constants.ObservationDelayFlexibility)

	slashCtx := ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
		telemetry.NewLabel("reason", "failed_observe_txin"),
		telemetry.NewLabel("chain", string(tx.Tx.Chain)),
	}))
	h.mgr.Slasher().IncSlashPoints(slashCtx, observeSlashPoints, signer)

	ok := false
	if err := h.mgr.Keeper().SetLastObserveHeight(ctx, tx.Tx.Chain, signer, tx.BlockHeight); err != nil {
		ctx.Logger().Error("fail to save last observe height", "error", err, "signer", signer, "chain", tx.Tx.Chain)
	}
	if !voter.Add(tx, signer) {
		return voter, ok
	}
	if voter.HasFinalised(nas) {
		if voter.FinalisedHeight == 0 {
			ok = true
			voter.Height = ctx.BlockHeight() // Always record the consensus height of the finalised Tx
			voter.FinalisedHeight = ctx.BlockHeight()
			voter.Tx = voter.GetTx(nas)
			// tx has consensus now, so decrease the slashing points for all the signers whom had voted for it
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, voter.Tx.GetSigners()...)
		} else if ctx.BlockHeight() <= (voter.FinalisedHeight+observeFlex) && voter.Tx.Equals(tx) {
			// event the tx had been processed , given the signer just a bit late , so still take away their slash points
			// but only when the tx signer are voting is the tx that already reached consensus
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, signer)
		}
	}
	if !ok && voter.HasConsensus(nas) && !tx.IsFinal() && voter.FinalisedHeight == 0 {
		if voter.Height == 0 {
			ok = true
			voter.Height = ctx.BlockHeight()
			// this is the tx that has consensus
			voter.Tx = voter.GetTx(nas)

			// tx has consensus now, so decrease the slashing points for all the signers whom had voted for it
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, voter.Tx.GetSigners()...)
		} else if ctx.BlockHeight() <= (voter.Height+observeFlex) && voter.Tx.Equals(tx) {
			// event the tx had been processed , given the signer just a bit late , so still take away their slash points
			// but only when the tx signer are voting is the tx that already reached consensus
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, signer)
		}
	}

	h.mgr.Keeper().SetObservedTxInVoter(ctx, voter)

	// Check to see if we have enough identical observations to process the transaction
	return voter, ok
}

// preflightV136 is preflightV135 with votes grouped and tallied on the
// observation compared exactly where case matters (ObservedTxVoter.AddV136,
// GetTxV136): a case variant of a SOL tx id or address, or of the memo, is a
// separate candidate and cannot take the honest signers' quorum.
func (h ObservedTxInHandler) preflightV136(ctx cosmos.Context, voter ObservedTxVoter, nas NodeAccounts, tx ObservedTx, signer cosmos.AccAddress) (ObservedTxVoter, bool) {
	observeSlashPoints := h.mgr.GetConstants().GetInt64Value(constants.ObserveSlashPoints)
	observeFlex := h.mgr.GetConstants().GetInt64Value(constants.ObservationDelayFlexibility)

	slashCtx := ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
		telemetry.NewLabel("reason", "failed_observe_txin"),
		telemetry.NewLabel("chain", string(tx.Tx.Chain)),
	}))
	h.mgr.Slasher().IncSlashPoints(slashCtx, observeSlashPoints, signer)

	ok := false
	if err := h.mgr.Keeper().SetLastObserveHeight(ctx, tx.Tx.Chain, signer, tx.BlockHeight); err != nil {
		ctx.Logger().Error("fail to save last observe height", "error", err, "signer", signer, "chain", tx.Tx.Chain)
	}
	if !voter.AddV136(tx, signer) {
		return voter, ok
	}
	if voter.HasFinalisedV136(nas) {
		if voter.FinalisedHeight == 0 {
			ok = true
			voter.Height = ctx.BlockHeight() // Always record the consensus height of the finalised Tx
			voter.FinalisedHeight = ctx.BlockHeight()
			voter.Tx = voter.GetTxV136(nas)
			// tx has consensus now, so decrease the slashing points for all the signers whom had voted for it
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, voter.Tx.GetSigners()...)
		} else if ctx.BlockHeight() <= (voter.FinalisedHeight+observeFlex) && voter.Tx.EqualsV136(tx) {
			// event the tx had been processed , given the signer just a bit late , so still take away their slash points
			// but only when the tx signer are voting is the tx that already reached consensus
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, signer)
		}
	}
	if !ok && voter.HasConsensusV136(nas) && !tx.IsFinal() && voter.FinalisedHeight == 0 {
		if voter.Height == 0 {
			ok = true
			voter.Height = ctx.BlockHeight()
			// this is the tx that has consensus
			voter.Tx = voter.GetTxV136(nas)

			// tx has consensus now, so decrease the slashing points for all the signers whom had voted for it
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, voter.Tx.GetSigners()...)
		} else if ctx.BlockHeight() <= (voter.Height+observeFlex) && voter.Tx.EqualsV136(tx) {
			// event the tx had been processed , given the signer just a bit late , so still take away their slash points
			// but only when the tx signer are voting is the tx that already reached consensus
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, signer)
		}
	}

	h.mgr.Keeper().SetObservedTxInVoter(ctx, voter)

	// Check to see if we have enough identical observations to process the transaction
	return voter, ok
}

// consensusBlockHeight returns a Byzantine-safe external chain BlockHeight for
// the voter's consensus tx: the lower median of the heights reported by the
// unique active node signers of the observations sharing its consensus
// identity (EqualsConsensus) and finality.
//
// EqualsConsensus deliberately ignores BlockHeight, so any single signer's
// height is attacker-chosen and must never reach the monotonic LastChainHeight
// watermark directly. Honest signers strictly outnumber Byzantine ones in a
// group that reached supermajority, so the median always falls within the
// range honest signers reported: it can be neither inflated to a poisoned
// value nor dragged down to stall the watermark. A median rather than exact
// agreement is needed because honest nodes may legitimately report different
// heights.
//
// Returns 0 only when no observation matches. Signers are deduplicated by first
// appearance in Txs and the heights sorted, so the result is deterministic.
func consensusBlockHeight(voter ObservedTxVoter, nas NodeAccounts) int64 {
	consensusTx := voter.Tx
	seen := make(map[string]struct{})
	heights := make([]int64, 0, len(nas))
	for _, other := range voter.Txs {
		if other.IsFinal() != consensusTx.IsFinal() || !other.EqualsConsensus(consensusTx) {
			continue
		}
		for _, s := range other.GetSigners() {
			if !nas.IsNodeKeys(s) {
				continue
			}
			if _, ok := seen[s.String()]; ok {
				continue
			}
			seen[s.String()] = struct{}{}
			heights = append(heights, other.BlockHeight)
		}
	}
	if len(heights) == 0 {
		return 0
	}
	sort.Slice(heights, func(i, j int) bool { return heights[i] < heights[j] })
	// Lower median: no averaging (which could overflow), and always a height
	// some signer actually reported.
	return heights[(len(heights)-1)/2]
}

// consensusBlockHeightV136 is consensusBlockHeight over the observations that
// share the consensus identity of GetTxV136 (EqualsConsensusV136).
func consensusBlockHeightV136(voter ObservedTxVoter, nas NodeAccounts) int64 {
	consensusTx := voter.Tx
	seen := make(map[string]struct{})
	heights := make([]int64, 0, len(nas))
	for _, other := range voter.Txs {
		if other.IsFinal() != consensusTx.IsFinal() || !other.EqualsConsensusV136(consensusTx) {
			continue
		}
		for _, s := range other.GetSigners() {
			if !nas.IsNodeKeys(s) {
				continue
			}
			if _, ok := seen[s.String()]; ok {
				continue
			}
			seen[s.String()] = struct{}{}
			heights = append(heights, other.BlockHeight)
		}
	}
	if len(heights) == 0 {
		return 0
	}
	sort.Slice(heights, func(i, j int) bool { return heights[i] < heights[j] })
	// Lower median: no averaging (which could overflow), and always a height
	// some signer actually reported.
	return heights[(len(heights)-1)/2]
}

func (h ObservedTxInHandler) addSwap(ctx cosmos.Context, msg MsgSwap) {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.112.0")):
		h.addSwapV112(ctx, msg)
	case version.GTE(semver.MustParse("0.63.0")):
		h.addSwapV63(ctx, msg)
	}
}

func (h ObservedTxInHandler) addSwapV112(ctx cosmos.Context, msg MsgSwap) {
	addSwapDirect(ctx, h.mgr, msg)
}

func (h ObservedTxInHandler) isFromAsgard(ctx cosmos.Context, tx ObservedTx) (bool, error) {
	asgardVaults, err := h.mgr.Keeper().GetAsgardVaults(ctx)
	if err != nil {
		return false, err
	}
	return asgardVaults.HasAddress(tx.Tx.Chain, tx.Tx.FromAddress)
}

// ObservedTxInAnteHandler called by the ante handler to gate mempool entry
// and also during deliver. Store changes will persist if this function
// succeeds, regardless of the success of the transaction.
func ObservedTxInAnteHandler(ctx cosmos.Context, v semver.Version, k keeper.Keeper, msg MsgObservedTxIn) error {
	if !isSignedByActiveNodeAccounts(ctx, k, msg.GetSigners()) {
		return cosmos.ErrUnauthorized(fmt.Sprintf("%+v are not authorized", msg.GetSigners()))
	}
	return nil
}
