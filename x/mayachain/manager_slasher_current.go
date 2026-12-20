package mayachain

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/armon/go-metrics"
	"github.com/cosmos/cosmos-sdk/telemetry"
	abci "github.com/tendermint/tendermint/abci/types"
	"github.com/tendermint/tendermint/crypto"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// maxRecoveryTxIDNonce bounds the free-key search in generateRecoveryTxID so a
// misbehaving swap queue lookup cannot spin EndBlock.
const maxRecoveryTxIDNonce = 100

// errRecoveryTxIDExhausted marks a recovery that found no free swap ID. The ID
// includes the block height, so LackSigning reschedules the item to retry at a
// later height instead of stranding it.
var errRecoveryTxIDExhausted = errors.New("recovery swap id space exhausted")

// SlasherVCUR is v88 implementation of slasher
type SlasherVCUR struct {
	keeper   keeper.Keeper
	eventMgr EventManager
}

type nodeAddressValidatorAddressPair struct {
	nodeAddress      cosmos.AccAddress
	validatorAddress crypto.Address
}

// newSlasherVCUR create a new instance of Slasher
func newSlasherVCUR(keeper keeper.Keeper, eventMgr EventManager) *SlasherVCUR {
	return &SlasherVCUR{keeper: keeper, eventMgr: eventMgr}
}

// BeginBlock called when a new block get proposed to detect whether there are duplicate vote
func (s *SlasherVCUR) BeginBlock(ctx cosmos.Context, req abci.RequestBeginBlock, constAccessor constants.ConstantValues) {
	var doubleSignEvidence []abci.Evidence
	// Iterate through any newly discovered evidence of infraction
	// Slash any validators (and since-unbonded liquidity within the unbonding period)
	// who contributed to valid infractions
	for _, evidence := range req.ByzantineValidators {
		switch evidence.Type {
		case abci.EvidenceType_DUPLICATE_VOTE:
			doubleSignEvidence = append(doubleSignEvidence, evidence)
		default:
			ctx.Logger().Error("ignored unknown evidence type", "type", evidence.Type)
		}
	}

	// Identify validators which didn't sign the previous block
	var missingSignAddresses []crypto.Address
	for _, voteInfo := range req.LastCommitInfo.Votes {
		if voteInfo.SignedLastBlock {
			continue
		}
		missingSignAddresses = append(missingSignAddresses, voteInfo.Validator.Address)
	}

	// Do not continue if there is no action to take.
	if len(doubleSignEvidence)+len(missingSignAddresses) == 0 {
		return
	}

	// Derive Active node validator addresses once.
	nas, err := s.keeper.ListActiveValidators(ctx)
	if err != nil {
		ctx.Logger().Error("fail to list active validators", "error", err)
		return
	}
	var validatorAddresses []nodeAddressValidatorAddressPair
	for _, na := range nas {
		pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeConsPub, na.ValidatorConsPubKey)
		if err != nil {
			ctx.Logger().Error("fail to derive validator address", "error", err)
			continue
		}
		var pair nodeAddressValidatorAddressPair
		pair.nodeAddress = na.NodeAddress
		pair.validatorAddress = pk.Address()
		validatorAddresses = append(validatorAddresses, pair)
	}

	// Act on double signs.
	for _, evidence := range doubleSignEvidence {
		if err := s.HandleDoubleSign(ctx, evidence.Validator.Address, evidence.Height, constAccessor, validatorAddresses); err != nil {
			ctx.Logger().Error("fail to slash for double signing a block", "error", err)
		}
	}

	// Act on missing signs.
	for _, missingSignAddress := range missingSignAddresses {
		if err := s.HandleMissingSign(ctx, missingSignAddress, constAccessor, validatorAddresses); err != nil {
			ctx.Logger().Error("fail to slash for missing signing a block", "error", err)
		}
	}
}

// HandleDoubleSign - slashes a validator for signing two blocks at the same
// block height
// https://blog.cosmos.network/consensus-compare-casper-vs-tendermint-6df154ad56ae
func (s *SlasherVCUR) HandleDoubleSign(ctx cosmos.Context, addr crypto.Address, infractionHeight int64, constAccessor constants.ConstantValues, validatorAddresses []nodeAddressValidatorAddressPair) error {
	// check if we're recent enough to slash for this behavior
	maxAge := constAccessor.GetInt64Value(constants.DoubleSignMaxAge)
	if (ctx.BlockHeight() - infractionHeight) > maxAge {
		ctx.Logger().Info("double sign detected but too old to be slashed", "infraction height", fmt.Sprintf("%d", infractionHeight), "address", addr.String())
		return nil
	}

	doubleBlockSignSlashPoints, err := s.keeper.GetMimir(ctx, constants.DoubleBlockSignSlashPoints.String())
	if doubleBlockSignSlashPoints < 0 || err != nil {
		doubleBlockSignSlashPoints = constAccessor.GetInt64Value(constants.DoubleBlockSignSlashPoints)
	}
	for _, pair := range validatorAddresses {
		if addr.String() != pair.validatorAddress.String() {
			continue
		}

		na, err := s.keeper.GetNodeAccount(ctx, pair.nodeAddress)
		if err != nil {
			return err
		}

		slashCtx := ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
			telemetry.NewLabel("address", na.NodeAddress.String()),
			telemetry.NewLabel("reason", "double_block_sign"),
		}))
		if err := s.keeper.IncNodeAccountSlashPoints(slashCtx, na.NodeAddress, doubleBlockSignSlashPoints); err != nil {
			ctx.Logger().Error("fail to increase node account slash point", "error", err, "address", na.NodeAddress.String())
		}

		return s.keeper.SetNodeAccount(ctx, na)
	}

	return fmt.Errorf("could not find active node account with validator address: %s", addr)
}

// HandleMissingSign - slashes a validator for not signing a block
func (s *SlasherVCUR) HandleMissingSign(ctx cosmos.Context, addr crypto.Address, constAccessor constants.ConstantValues, validatorAddresses []nodeAddressValidatorAddressPair) error {
	missBlockSignSlashPoints, err := s.keeper.GetMimir(ctx, constants.MissBlockSignSlashPoints.String())
	if missBlockSignSlashPoints < 0 || err != nil {
		missBlockSignSlashPoints = constAccessor.GetInt64Value(constants.MissBlockSignSlashPoints)
	}

	for _, pair := range validatorAddresses {
		if addr.String() != pair.validatorAddress.String() {
			continue
		}

		na, err := s.keeper.GetNodeAccount(ctx, pair.nodeAddress)
		if err != nil {
			return err
		}

		slashCtx := ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
			telemetry.NewLabel("address", na.NodeAddress.String()),
			telemetry.NewLabel("reason", "miss_block_sign"),
		}))
		if err := s.keeper.IncNodeAccountSlashPoints(slashCtx, na.NodeAddress, missBlockSignSlashPoints); err != nil {
			ctx.Logger().Error("fail to increase node account slash points", "error", err, "address", na.NodeAddress.String())
		}

		return s.keeper.SetNodeAccount(ctx, na)
	}

	return fmt.Errorf("could not find active node account with validator address: %s", addr)
}

// LackObserving Slash node accounts that didn't observe a single inbound txn
func (s *SlasherVCUR) LackObserving(ctx cosmos.Context, constAccessor constants.ConstantValues) error {
	signingTransPeriod, err := s.keeper.GetMimir(ctx, constants.SigningTransactionPeriod.String())
	if signingTransPeriod < 0 || err != nil {
		signingTransPeriod = constAccessor.GetInt64Value(constants.SigningTransactionPeriod)
	}
	height := ctx.BlockHeight()
	if height < signingTransPeriod {
		return nil
	}
	heightToCheck := height - signingTransPeriod
	tx, err := s.keeper.GetTxOut(ctx, heightToCheck)
	if err != nil {
		return fmt.Errorf("fail to get txout for block height(%d): %w", heightToCheck, err)
	}
	// no txout , return
	if tx == nil || tx.IsEmpty() {
		return nil
	}
	for _, item := range tx.TxArray {
		if item.InHash.IsEmpty() {
			continue
		}
		if item.InHash.Equals(common.BlankTxID) {
			continue
		}
		if err := s.slashNotObserving(ctx, item.InHash, constAccessor); err != nil {
			ctx.Logger().Error("fail to slash not observing", "error", err)
		}
	}

	return nil
}

func (s *SlasherVCUR) slashNotObserving(ctx cosmos.Context, txHash common.TxID, constAccessor constants.ConstantValues) error {
	voter, err := s.keeper.GetObservedTxInVoter(ctx, txHash)
	if err != nil {
		return fmt.Errorf("fail to get observe txin voter (%s): %w", txHash.String(), err)
	}

	if len(voter.Txs) == 0 {
		return nil
	}

	nodes, err := s.keeper.ListActiveValidators(ctx)
	if err != nil {
		return fmt.Errorf("unable to get list of active accounts: %w", err)
	}
	if len(voter.Txs) > 0 {
		tx := voter.Tx
		if !tx.IsEmpty() && len(tx.Signers) > 0 {
			height := voter.Height
			if tx.IsFinal() {
				height = voter.FinalisedHeight
			}
			// as long as the node has voted one of the tx , regardless finalised or not , it should not be slashed
			var allSigners []cosmos.AccAddress
			for _, item := range voter.Txs {
				allSigners = append(allSigners, item.GetSigners()...)
			}
			s.checkSignerAndSlash(ctx, nodes, height, allSigners, constAccessor)
		}
	}
	return nil
}

func (s *SlasherVCUR) checkSignerAndSlash(ctx cosmos.Context, nodes NodeAccounts, blockHeight int64, signers []cosmos.AccAddress, constAccessor constants.ConstantValues) {
	for _, na := range nodes {
		// the node is active after the tx finalised
		if na.ActiveBlockHeight > blockHeight {
			continue
		}
		found := false
		for _, addr := range signers {
			if na.NodeAddress.Equals(addr) {
				found = true
				break
			}
		}
		// this na is not found, therefore it should be slashed
		if !found {
			lackOfObservationPenalty, err := s.keeper.GetMimir(ctx, constants.LackOfObservationPenalty.String())
			if lackOfObservationPenalty < 0 || err != nil {
				lackOfObservationPenalty = constAccessor.GetInt64Value(constants.LackOfObservationPenalty)
			}
			slashCtx := ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
				telemetry.NewLabel("reason", "not_observing"),
			}))
			if err := s.keeper.IncNodeAccountSlashPoints(slashCtx, na.NodeAddress, lackOfObservationPenalty); err != nil {
				ctx.Logger().Error("fail to inc slash points", "error", err)
			}
		}
	}
}

// recordUnrescheduled records an unsigned outbound left at its height so solvency
// accounting keeps counting it after its signing window. memo is the item's parsed
// memo, or nil to parse it here. Internal (migrate, consolidate) outbounds are left
// to their own mechanism.
//
// Only items owed from a vault whose coins solvency accounting counts are recorded:
// the vault must be an Asgard vault that exists and is not Inactive. An Inactive
// vault's balance is not summed in solvency accounting (e.g. a refund of an inbound
// to a retired vault is paid from that vault), so subtracting what it owes would
// count the debt against funds that were never added. Active and Retiring vaults
// are counted, and a recorded item's funds move with the vault's migration to the
// active set.
func (s *SlasherVCUR) recordUnrescheduled(ctx cosmos.Context, height int64, index int, toi TxOutItem, memo mem.Memo) {
	if !isRecordableUnrescheduledOutbound(ctx, s.keeper, toi, memo) {
		return
	}
	s.keeper.SetUnrescheduledOutbound(ctx, height, index, toi)
}

// LackSigning slash account that fail to sign tx. It processes the height
// SigningTransactionPeriod blocks back and, when that period was lowered, every
// height skipped since the last processed one, so no height is left unprocessed
// (neither rescheduled nor recorded for solvency accounting).
func (s *SlasherVCUR) LackSigning(ctx cosmos.Context, mgr Manager) error {
	signingTransPeriod := mgr.Keeper().GetConfigInt64(ctx, constants.SigningTransactionPeriod)
	if ctx.BlockHeight() < signingTransPeriod {
		return nil
	}
	target := ctx.BlockHeight() - signingTransPeriod
	from := target
	last, found := s.keeper.GetLackSigningHeight(ctx)
	if found && last+1 < target {
		from = last + 1
	}
	var resultErr error
	for height := from; height <= target; height++ {
		if err := s.lackSigningAtHeight(ctx, mgr, height, signingTransPeriod); err != nil {
			resultErr = err
		}
	}
	if !found || target > last {
		s.keeper.SetLackSigningHeight(ctx, target)
	}
	return resultErr
}

// lackSigningAtHeight reschedules, recovers or records the unsigned outbounds
// scheduled at height.
func (s *SlasherVCUR) lackSigningAtHeight(ctx cosmos.Context, mgr Manager, height, signingTransPeriod int64) error {
	var resultErr error
	var err error
	var txs *TxOut
	txs, err = s.keeper.GetTxOut(ctx, height)
	if err != nil {
		return fmt.Errorf("fail to get txout from block height(%d): %w", height, err)
	}
	for i, tx := range txs.TxArray {
		if !common.CurrentChainNetwork.SoftEquals(tx.ToAddress.GetNetwork(mgr.GetVersion(), tx.Chain)) {
			if tx.OutHash.IsEmpty() {
				// never signed or rescheduled; keep it in solvency accounting
				s.recordUnrescheduled(ctx, height, i, tx, nil)
			}
			continue // skip this transaction
		}
		// OUTHASH ONE-SHOT INVARIANT (load-bearing): this gate only processes txout items
		// whose OutHash is still empty. Every path below that handles an item (reschedule to
		// a new vault, or queue a treasury/reverse-swap recovery) MUST set
		// txs.TxArray[i].OutHash = common.BlankTxID (a non-empty sentinel) so the item is not
		// reprocessed on the next LackSigning tick. If this gate or those sentinel writes are
		// changed independently, every tick would re-queue another recovery/reschedule ->
		// duplicate payouts. Keep this gate and the BlankTxID writes below in sync.
		if tx.OutHash.IsEmpty() {
			// Slash node account for not sending funds
			var vault Vault
			vault, err = s.keeper.GetVault(ctx, tx.VaultPubKey)
			if err != nil {
				// in some edge cases, when a txout item had been schedule to be send out by an yggdrasil vault
				// however the node operator decide to quit by sending a leave command, which will result in the vault get removed
				// if that happen , txout item should be scheduled to send out using asgard, thus when if fail to get vault , just
				// log the error, and continue
				ctx.Logger().Error("Unable to get vault", "error", err, "vault pub key", tx.VaultPubKey.String())
			}

			// if the vault is frozen, reschedule to same vault with no changes
			frozen := false
			if len(vault.Frozen) > 0 {
				var chains common.Chains
				chains, err = common.NewChains(vault.Frozen)
				if err != nil {
					ctx.Logger().Error("failed to convert chains", "error", err)
				}
				if chains.Has(tx.Coin.Asset.GetChain()) {
					etx := common.Tx{
						ID:        tx.InHash,
						Chain:     tx.Chain,
						ToAddress: tx.ToAddress,
						Coins:     []common.Coin{tx.Coin},
						Gas:       tx.MaxGas,
						Memo:      tx.Memo,
					}
					eve := NewEventSecurity(etx, "frozen vault reschedule")
					if err = mgr.EventMgr().EmitEvent(ctx, eve); err != nil {
						ctx.Logger().Error("fail to emit security event", "error", err)
					}
					frozen = true
				}
			}

			// slash if its a yggdrasil vault, and the chain isn't halted
			if vault.IsYggdrasil() && !mgr.Keeper().IsChainHalted(ctx, tx.Chain) {
				var na NodeAccount
				na, err = s.keeper.GetNodeAccountByPubKey(ctx, tx.VaultPubKey)
				if err != nil {
					ctx.Logger().Error("Unable to get node account", "error", err, "vault pub key", tx.VaultPubKey.String())
					continue
				}
				slashPoints := signingTransPeriod * 2

				slashCtx := ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
					telemetry.NewLabel("reason", "not_signing"),
				}))
				if err = s.keeper.IncNodeAccountSlashPoints(slashCtx, na.NodeAddress, slashPoints); err != nil {
					ctx.Logger().Error("fail to inc slash points", "error", err, "node addr", na.NodeAddress.String())
				}
				if err = mgr.EventMgr().EmitEvent(ctx, NewEventSlashPoint(na.NodeAddress, slashPoints, fmt.Sprintf("fail to sign out tx after %d blocks", signingTransPeriod))); err != nil {
					ctx.Logger().Error("fail to emit slash point event")
				}
				releaseHeight := ctx.BlockHeight() + (signingTransPeriod * 2)
				reason := "fail to send yggdrasil transaction"
				if err = s.keeper.SetNodeAccountJail(ctx, na.NodeAddress, releaseHeight, reason); err != nil {
					ctx.Logger().Error("fail to set node account jail", "node address", na.NodeAddress, "reason", reason, "error", err)
				}
			}

			memo, _ := ParseMemoWithMAYANames(ctx, s.keeper, tx.Memo) // ignore err
			if memo.IsInternal() {
				// there is a different mechanism for rescheduling outbound
				// transactions for migration transactions
				continue
			}
			var voter ObservedTxVoter
			if !memo.IsType(TxRagnarok) {
				voter, err = s.keeper.GetObservedTxInVoter(ctx, tx.InHash)
				if err != nil {
					ctx.Logger().Error("fail to get observed tx voter", "error", err)
					resultErr = fmt.Errorf("failed to get observed tx voter: %w", err)
					// Not rescheduled: keep it owed in solvency accounting.
					s.recordUnrescheduled(ctx, height, i, tx, memo)
					continue
				}
			}

			// if vault is inactive, do not reassign the outbound txn to
			// another vault. This check must be done before treasury recovery
			// to prevent attempting recovery from retired vaults.
			if vault.Status == InactiveVault {
				ctx.Logger().Info("cannot reassign outbound from inactive vault", "hash", tx.InHash)
				continue
			}

			// From 1.135.5, while ZEC Sapling outputs are disabled, a user-facing
			// ZEC outbound scheduled before the switch can be impossible to sign
			// (zecBlocked): its destination has no transparent receiver, or its
			// memo is longer than the 80-byte OP_RETURN of one (it was trimmed
			// for a shielded memo). The signer refuses it on every reschedule.
			// Recover it through the max-attempts path below (reverse swap to the
			// sender, else treasury) once zecSaplingOutputsRecoveryReady
			// (zecUnpayable): every attempt signed for it before the switch has
			// expired on Zcash, and ZEC trading is not halted. Until then it is
			// rescheduled as before, also when MaxOutboundAttempts is reached:
			// the generic recovery would skip both checks.
			zecBlocked := tx.Chain.Equals(common.ZECChain) && memo.IsOutbound() && !memo.IsType(TxRagnarok) &&
				zecSaplingOutputsDisabled(ctx, mgr.Keeper(), mgr.GetVersion())
			if zecBlocked {
				_, payable := tx.ToAddress.ZcashTransparentReceiver(mgr.GetVersion())
				memoFits := len([]byte(tx.Memo)) <= common.ZECChain.MaxOutboundMemoLengthV1355(tx.ToAddress, mgr.GetVersion(), true)
				zecBlocked = !payable || !memoFits
			}
			zecUnpayable := zecBlocked && zecSaplingOutputsRecoveryReady(ctx, mgr)
			maxOutboundAttempts := mgr.Keeper().GetConfigInt64(ctx, constants.MaxOutboundAttempts)
			if (maxOutboundAttempts > 0 && !zecBlocked) || zecUnpayable {
				age := ctx.BlockHeight() - voter.FinalisedHeight
				attempts := age / signingTransPeriod
				if zecUnpayable {
					ctx.Logger().Info("ZEC outbound cannot be paid on a transparent receiver, recovering it", "hash", tx.InHash, "to_address", tx.ToAddress)
				}
				if zecUnpayable || attempts >= maxOutboundAttempts {
					// Skip treasury recovery if there's already an outbound associated or
					// at least one observation of the outbound (outbound is in progress).
					//
					// KNOWN RESIDUAL (double-spend race): bifrost already short-circuits a
					// second broadcast on non-empty OutHash (bifrost/signer/sign.go, both at
					// sign entry and via a re-fetch of the keysign from mayanode). The window
					// this guard cannot fully close is: bifrost broadcasts -> observation lag
					// -> recovery fires here while neither voter.OutTxs nor the ObservedLink
					// has recorded the outbound yet -> the observation lands afterwards ->
					// double payout (original outbound + recovery swap). This requires the
					// observation to lag by more than MaxOutboundAttempts * SigningTransactionPeriod
					// blocks (recovery only triggers at attempts >= MaxOutboundAttempts above),
					// which is far larger than any real observation lag, so probability is low.
					//
					// An unpayable ZEC outbound is held back only by an outbound that
					// may be its own payout (zecPayoutInProgress): a paid affiliate
					// fee, partial refund or other leg of the same inbound does not
					// pay it.
					var hasOutboundAssociated, hasOutboundObservation bool
					if zecUnpayable {
						hasOutboundAssociated = s.zecPayoutInProgress(ctx, mgr, voter, tx)
					} else {
						hasOutboundAssociated = len(voter.OutTxs) > 0
						hasOutboundObservation = len(mgr.Keeper().GetObservedLink(ctx, tx.InHash)) > 0
					}
					if hasOutboundAssociated || hasOutboundObservation {
						ctx.Logger().Info("skipping treasury recovery, outbound in progress",
							"hash", tx.InHash,
							"has_outbound", hasOutboundAssociated,
							"has_observation", hasOutboundObservation)
						// Not rescheduled and never revisited (LackSigning is one-shot per
						// height): keep it owed. len(voter.OutTxs) > 0 is also true once a
						// sibling outbound of the same inbound completes. If this item's own
						// outbound later lands and matches, its OutHash is set and the prune
						// drops the record.
						s.recordUnrescheduled(ctx, height, i, txs.TxArray[i], memo)
						continue
					}

					// For user-facing outbounds (refund, outbound), send to treasury recovery.
					//
					// Ragnarok is deliberately excluded even though TxType.IsOutbound()
					// includes it: the voter above is only fetched for non-ragnarok memos, so
					// for ragnarok it is the zero value. That makes voter.FinalisedHeight 0
					// (attempts == whole chain height, so the max-attempts branch is entered on
					// the first missed signing period) and makes the in-progress guard above
					// (len(voter.OutTxs)) permanently false. Routing ragnarok here would swap a
					// pool-ragnarok payout to CACAO and send it to the treasury almost
					// immediately. Fall through to the drop branch, which is the pre-existing
					// v129 behaviour for ragnarok.
					zecRetry := false
					if memo.IsOutbound() && !memo.IsType(TxRagnarok) {
						var treasuryErr error
						if zecUnpayable {
							treasuryErr = s.sendUnpayableZECOutbound(ctx, mgr, tx, vault, memo)
						} else {
							treasuryErr = s.sendFailedOutboundToTreasury(ctx, mgr, tx, vault, memo)
						}
						switch {
						case errors.Is(treasuryErr, errRecoveryTxIDExhausted):
							// Every recovery ID for this height is taken; reschedule so
							// recovery is retried at a later height with fresh IDs.
							ctx.Logger().Info("recovery swap ids exhausted, rescheduling for retry", "hash", tx.InHash)
							retryHeight := ctx.BlockHeight()
							if coalesce := mgr.Keeper().GetConfigInt64(ctx, constants.RescheduleCoalesceBlocks); coalesce > 1 {
								if overBlocks := retryHeight % coalesce; overBlocks != 0 {
									retryHeight += coalesce - overBlocks
								}
							}
							if err = mgr.TxOutStore().UnSafeAddTxOutItem(ctx, mgr, tx, retryHeight); err != nil {
								ctx.Logger().Error("fail to add outbound to queue for recovery retry", "error", err)
								resultErr = fmt.Errorf("failed to add outbound to queue for recovery retry: %w", err)
								// Left unsigned at its height: keep it owed.
								s.recordUnrescheduled(ctx, height, i, txs.TxArray[i], memo)
							} else {
								// OUTHASH ONE-SHOT INVARIANT: the rescheduled copy carries the retry.
								txs.TxArray[i].OutHash = common.BlankTxID
							}
						case treasuryErr != nil && zecUnpayable:
							// The recovery swap would be refused now (it is
							// validated before it is queued): reschedule the
							// outbound below and retry the recovery later,
							// rather than leave the claim unrescheduled.
							ctx.Logger().Error("fail to recover unpayable ZEC outbound, rescheduling", "error", treasuryErr, "hash", tx.InHash)
							zecRetry = true
						case treasuryErr != nil:
							ctx.Logger().Error("failed to send outbound to treasury recovery", "error", treasuryErr, "hash", tx.InHash)
							// Left unsigned at its height: keep it owed.
							s.recordUnrescheduled(ctx, height, i, txs.TxArray[i], memo)
						default:
							// OUTHASH ONE-SHOT INVARIANT: mark handled so the gate above
							// (tx.OutHash.IsEmpty) skips this item next tick and the recovery
							// swap is queued exactly once.
							txs.TxArray[i].OutHash = common.BlankTxID
						}
					} else {
						// For non-outbound transactions (shouldn't happen often), just log and drop
						ctx.Logger().Info("txn dropped, too many attempts (non-outbound)", "hash", tx.InHash)
						s.recordUnrescheduled(ctx, height, i, txs.TxArray[i], memo)
					}
					if !zecRetry {
						continue
					}
				}
			}

			if !frozen && s.needsNewVault(ctx, mgr, vault, signingTransPeriod, voter.FinalisedHeight, tx) {
				var active Vaults
				active, err = s.keeper.GetAsgardVaultsByStatus(ctx, ActiveVault)
				if err != nil {
					return fmt.Errorf("fail to get active asgard vaults: %w", err)
				}

				// Deduct the asset's pending outbound funds to represent only the available funds.
				pendingOutbounds := mgr.Keeper().GetPendingOutbounds(ctx, tx.Coin.Asset)
				for i := range active {
					active[i].DeductVaultPendingOutbounds(pendingOutbounds)
				}

				available := active
				mainCoin := tx.Coin
				var (
					maxGasCoin common.Coin
					gasRate    int64
				)
				maxGasCoin, gasRate, err = mgr.GasMgr().GetGasDetails(ctx, tx.Chain)
				if err != nil {
					ctx.Logger().Error("fail to get gas details", "error", err)
				}
				if mainCoin.Asset.Equals(maxGasCoin.Asset) {
					// If the main coin and the gas coin are the same asset,
					// ensure the assigned vault has enough available for both.
					mainCoin.Amount = mainCoin.Amount.Add(maxGasCoin.Amount)
				} else {
					// If the gas coin isn't the main asset,
					// directly ensure the assigned vault has enough available for it.
					available = active.Has(maxGasCoin)
				}
				available = available.Has(mainCoin)

				if len(available) == 0 {
					// we need to give it somewhere to send from, even if that
					// asgard doesn't have enough funds. This is because if we
					// don't the transaction will just be dropped on the floor,
					// which is bad. Instead it may try to send from an asgard that
					// doesn't have enough funds, fail, and then get rescheduled
					// again later. Maybe by then the network will have enough
					// funds to satisfy.
					// TODO add split logic to send it out from multiple asgards in
					// this edge case.
					ctx.Logger().Error("unable to determine asgard vault to send funds, trying first asgard")
					if len(active) > 0 {
						// Fall back on the vault with the most available funds.
						vault = active.SortBy(mainCoin.Asset)[0]
					}
				} else {
					// each time we reschedule a transaction, we take the age of
					// the transaction, and move it to an vault that has less funds
					// than last time. This is here to ensure that if an asgard
					// vault becomes unavailable, the network will reschedule the
					// transaction on a different asgard vault.
					age := ctx.BlockHeight() - voter.FinalisedHeight
					if vault.IsYggdrasil() {
						// since the last attempt was a yggdrasil vault, lets
						// artificially inflate the age to ensure that the first
						// attempt is the largest asgard vault with funds
						age -= signingTransPeriod
						if age < 0 {
							age = 0
						}
					}
					rep := int(age / signingTransPeriod)
					if vault.PubKey.Equals(available[rep%len(available)].PubKey) {
						// looks like the new vault is going to be the same as the
						// old vault, increment rep to ensure a differ asgard is
						// chosen (if there is more than one option)
						rep++
					}
					vault = available[rep%len(available)]
				}
				if !memo.IsType(TxRagnarok) {
					// update original tx action in observed tx
					// check observedTx has done status. Skip if it does already.
					voterTx := voter.GetTx(NodeAccounts{})
					if voterTx.IsDone(len(voter.Actions)) {
						if len(voterTx.OutHashes) > 0 && len(voterTx.GetOutHashes()) > 0 {
							txs.TxArray[i].OutHash = voterTx.GetOutHashes()[0]
						}
						continue
					}

					// update the actions in the voter with the new vault key pair
					for i, action := range voter.Actions {
						if action.Equals(tx) {
							voter.Actions[i].VaultPubKey = vault.PubKey
							voter.Actions[i].VaultPubKeyEddsa = vault.PubKeyEddsa
						}
					}
					s.keeper.SetObservedTxInVoter(ctx, voter)

				}
				// Save the tx to as a new tx, select Asgard to send it this time.
				tx.VaultPubKey = vault.PubKey
				tx.VaultPubKeyEddsa = vault.PubKeyEddsa

				// update max gas
				if !maxGasCoin.IsEmpty() {
					tx.MaxGas = common.Gas{maxGasCoin}
					// Update MaxGas in ObservedTxVoter action as well
					if err = updateTxOutGas(ctx, s.keeper, tx, common.Gas{maxGasCoin}); err != nil {
						ctx.Logger().Error("Failed to update MaxGas of action in ObservedTxVoter", "hash", tx.InHash, "error", err)
					}
				}
				// Equals checks GasRate so update actions GasRate too (before updating in the queue item)
				// for future updates of MaxGas, which must match for matchActionItem in AddOutTx.
				if err = updateTxOutGasRate(ctx, s.keeper, tx, gasRate); err != nil {
					ctx.Logger().Error("Failed to update GasRate of action in ObservedTxVoter", "hash", tx.InHash, "error", err)
				}
				tx.GasRate = gasRate
			}

			// if a pool with the asset name doesn't exist, skip rescheduling
			// (except for Ragnarok outbounds, which should be allowed to settle
			// even after the pool has been removed).
			if !tx.Coin.Asset.IsBase() && !s.keeper.PoolExist(ctx, tx.Coin.Asset) {
				if memo.IsType(TxRagnarok) {
					ctx.Logger().Info("outbound ragnarok tx for asset with no pool, allowing to proceed", "asset", tx.Coin.Asset.String(), "hash", tx.InHash)
				} else {
					ctx.Logger().Error("fail to add outbound to queue", "error", "coin is not cacao and does not have an associated pool")
					// Left unsigned at its height: keep it owed. Record the stored item,
					// not tx, which may already carry a reassigned vault and gas.
					s.recordUnrescheduled(ctx, height, i, txs.TxArray[i], memo)
					continue
				}
			}

			// round up to next coalesce block
			rescheduleHeight := ctx.BlockHeight()
			rescheduleCoalesceBlocks := mgr.Keeper().GetConfigInt64(ctx, constants.RescheduleCoalesceBlocks)
			if rescheduleCoalesceBlocks > 1 {
				// Only round up when not already on a coalesce boundary: the
				// unconditional form pushed an outbound a full coalesce period
				// into the future whenever the height was already a multiple.
				if overBlocks := rescheduleHeight % rescheduleCoalesceBlocks; overBlocks != 0 {
					rescheduleHeight += rescheduleCoalesceBlocks - overBlocks
				}
			}

			err = mgr.TxOutStore().UnSafeAddTxOutItem(ctx, mgr, tx, rescheduleHeight)
			if err != nil {
				ctx.Logger().Error("fail to add outbound to queue", "error", err)
				resultErr = fmt.Errorf("failed to add outbound to queue: %w", err)
				// Left unsigned at its height: keep it owed. Record the stored item,
				// not tx, which may already carry a reassigned vault and gas.
				s.recordUnrescheduled(ctx, height, i, txs.TxArray[i], memo)
				continue
			}
			// because the txout item has been rescheduled, thus mark the replaced tx out item as already send out, even it is not
			// in this way bifrost will not send it out again cause node to be slashed.
			// OUTHASH ONE-SHOT INVARIANT: this non-empty sentinel is what the gate above
			// (tx.OutHash.IsEmpty) checks so the rescheduled item is not processed again.
			txs.TxArray[i].OutHash = common.BlankTxID
		}
	}
	if !txs.IsEmpty() {
		if err = s.keeper.SetTxOut(ctx, txs); err != nil {
			return fmt.Errorf("fail to save tx out : %w", err)
		}
	}

	return resultErr
}

// getOriginalSwapDetails retrieves the original swap transaction details for a failed outbound
// Returns the original transaction, swap memo, and any error encountered
func (s *SlasherVCUR) getOriginalSwapDetails(ctx cosmos.Context, mgr Manager, inboundHash common.TxID) (ObservedTx, SwapMemo, error) {
	voter, err := mgr.Keeper().GetObservedTxInVoter(ctx, inboundHash)
	if err != nil {
		return ObservedTx{}, SwapMemo{}, fmt.Errorf("could not get observed tx voter: %w", err)
	}

	if voter.Tx.Tx.ID.IsEmpty() {
		return ObservedTx{}, SwapMemo{}, fmt.Errorf("voter tx ID is empty")
	}

	// Defensive: callers (sendFailedOutboundToTreasury, sendFailedSwapReverseSwap)
	// index voter.Tx.Tx.Coins[0] unconditionally. LackSigning runs in the EndBlocker,
	// so an out-of-range access here would panic and halt the chain. A real swap voter
	// always has coins, but guard the empty case rather than trust it.
	if len(voter.Tx.Tx.Coins) == 0 {
		return ObservedTx{}, SwapMemo{}, fmt.Errorf("original tx has no coins")
	}

	originalMemo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), voter.Tx.Tx.Memo)
	if err != nil {
		return ObservedTx{}, SwapMemo{}, fmt.Errorf("could not parse original memo: %w", err)
	}

	if !originalMemo.IsType(TxSwap) {
		return ObservedTx{}, SwapMemo{}, fmt.Errorf("original tx is not a swap (type: %s)", originalMemo.GetType())
	}

	swapMemo, ok := originalMemo.(SwapMemo)
	if !ok {
		return ObservedTx{}, SwapMemo{}, fmt.Errorf("could not cast to SwapMemo")
	}

	return voter.Tx, swapMemo, nil
}

// generateRecoveryTxID creates a unique transaction ID for a recovery swap by hashing
// the original transaction ID with the recovery type suffix, block height and the
// failed TxOutItem's identity. The block height and recovery type prevent collisions
// with the original swap in the swap queue, especially important for streaming swaps
// that may still be in progress when the recovery is triggered. The TxOutItem identity
// distinguishes sibling items that share one inbound hash (split outbounds, multi-coin
// refunds) and are recovered in the same block. Should the ID still be taken in the
// swap queue (e.g. byte-identical TxOutItems), a nonce is mixed in until a free key is
// found, so a queued recovery swap is never silently overwritten.
func (s *SlasherVCUR) generateRecoveryTxID(ctx cosmos.Context, mgr Manager, originalTxID common.TxID, recoveryType string, toi TxOutItem) (common.TxID, error) {
	base := fmt.Sprintf("%s:%s:%d:%s", originalTxID.String(), recoveryType, ctx.BlockHeight(), s.recoveryItemHash(toi))
	for nonce := 0; nonce < maxRecoveryTxIDNonce; nonce++ {
		hashInput := base
		if nonce > 0 {
			hashInput = fmt.Sprintf("%s:%d", base, nonce)
		}
		txID := common.TxID(fmt.Sprintf("%X", crypto.Sha256([]byte(hashInput))))
		if !mgr.Keeper().HasSwapQueueItem(ctx, txID, 0) {
			return txID, nil
		}
	}
	return "", fmt.Errorf("no free %s recovery swap id for %s: %w", recoveryType, originalTxID, errRecoveryTxIDExhausted)
}

// recoveryItemHash identifies a TxOutItem for recovery swap ID derivation.
func (s *SlasherVCUR) recoveryItemHash(toi TxOutItem) string {
	str := fmt.Sprintf("%s|%s|%s|%s|%s|%s", toi.Chain, toi.ToAddress, toi.VaultPubKey, toi.Coin, toi.Memo, toi.InHash)
	return fmt.Sprintf("%X", crypto.Sha256([]byte(str)))
}

// queueRecoverySwap is a helper function that queues a swap for failed outbound recovery.
// It handles the common logic of creating a swap transaction and emitting the appropriate events.
func (s *SlasherVCUR) queueRecoverySwap(
	ctx cosmos.Context,
	mgr Manager,
	toi TxOutItem,
	vault Vault,
	txID common.TxID,
	targetAsset common.Asset,
	destination common.Address,
	memo string,
	recoveryType string,
) error {
	// Get vault's address for the chain of this coin for tracking purposes.
	// Use Vault.GetAddress (NOT vault.PubKey.GetAddress): it dispatches on
	// Chain.GetSigningAlgo and resolves ed25519 chains via PubKeyEddsa. ADA is
	// ed25519 (common/chain.go), and common/pubkey.go rejects address derivation
	// from a secp256k1 key for it, so vault.PubKey.GetAddress(ADAChain) always
	// errors -- which would abort every ADA recovery (reverse swap and treasury
	// fallback alike) over an address used only for tracking.
	vaultAddr, err := vault.GetAddress(toi.Coin.Asset.GetChain())
	if err != nil {
		return fmt.Errorf("failed to get vault address for chain %s: %w", toi.Coin.Asset.GetChain(), err)
	}

	// Generate a unique transaction ID for the recovery swap to prevent collisions
	// with the original swap and with sibling recoveries in the queue
	recoveryTxID, err := s.generateRecoveryTxID(ctx, mgr, txID, recoveryType, toi)
	if err != nil {
		return err
	}

	// Create Tx for the swap.
	// Design notes:
	// - ID uses a uniquely generated hash to prevent swap queue collisions with the original transaction.
	// - Chain MUST be BASEChain (do not change to toi.Coin.Asset.GetChain()). This is a
	//   gasless internal swap (Gas is empty), and swap execution runs the tx through
	//   Swapper.validateMessage -> common.Tx.Valid(), which requires a gas coin for every
	//   non-BASEChain tx (see common/tx.go: `!tx.Chain.Equals(BASEChain) && len(tx.Gas) == 0`).
	//   Setting Chain to the coin's external chain would fail that check and abort the
	//   recovery swap. Known tradeoff: external indexers keying recovery swap/EventSwap on
	//   tx.Chain will bucket BTC/ETH recoveries under BASEChain; the EventFailedOutboundRecovery
	//   carries toi.Coin, so the source asset/chain is still recoverable from events.
	// - FromAddress uses the external chain address (e.g., BTC address) for tracking
	//   purposes. The swap handler only uses FromAddress for validation checks (e.g.,
	//   NoopAddress comparisons) and doesn't enforce chain-address consistency.
	// - Gas is empty because this is an internal operation (see the Chain note above for why
	//   that ties Chain to BASEChain).
	// - Coins contains the external chain asset (e.g., BTC) because the vault holds
	//   these funds in MAYAChain's accounting, and we're swapping from that asset.
	recoveryTx := common.Tx{
		ID:          recoveryTxID,
		Chain:       common.BASEChain,
		FromAddress: vaultAddr,
		ToAddress:   vaultAddr,
		Coins:       common.Coins{toi.Coin},
		Memo:        memo,
		Gas:         common.Gas{},
	}

	// Get Asgard module address for signer
	asgardAddr := mgr.Keeper().GetModuleAccAddress(AsgardName)

	// Create swap message. Maya uses a single swap queue (no advanced queue).
	swapMsg := NewMsgSwap(
		recoveryTx,
		targetAsset,       // target asset
		destination,       // destination
		cosmos.ZeroUint(), // tradeTarget (market order)
		common.NoAddress,  // no affiliate
		cosmos.ZeroUint(), // no affiliate fee
		"",                // no aggregator
		"",                // no agg target
		nil,               // no agg limit
		MarketOrder,       // swap type
		0,                 // quantity (let handler decide)
		1,                 // interval
		asgardAddr,        // Asgard module account as signer
	)

	// The swap queue does not validate on insert, so an invalid swap would only
	// fail on execution. Reject it here so the caller can fall back.
	if err := swapMsg.ValidateBasicVersioned(mgr.GetVersion()); err != nil {
		return fmt.Errorf("invalid %s recovery swap: %w", recoveryType, err)
	}
	// From 1.135.5, while ZEC Sapling outputs are disabled, a ZEC recovery swap
	// also passes the swap handler's validation first (in a discarded cache
	// context): a swap it refuses would be refunded to the vault address this
	// tx carries, dropping the claim. The caller retries or falls back. A
	// trading halt only delays the swap: it is queued, and the swap queue holds
	// it until trading resumes (zecRecoverySwapHeld), counted as owed.
	if toi.Coin.Asset.GetChain().Equals(common.ZECChain) && zecSaplingOutputsDisabled(ctx, mgr.Keeper(), mgr.GetVersion()) {
		cacheCtx, _ := ctx.CacheContext()
		if err := NewSwapHandler(mgr).validate(cacheCtx, *swapMsg); err != nil && !zecRecoverySwapHeld(ctx, mgr, swapMsg) {
			return fmt.Errorf("%s recovery swap would be refused: %w", recoveryType, err)
		}
	}

	// Add to swap queue
	if err := mgr.Keeper().SetSwapQueueItem(ctx, *swapMsg, 0); err != nil {
		return fmt.Errorf("failed to add %s recovery swap to queue: %w", recoveryType, err)
	}

	ctx.Logger().Info("recovery swap queued",
		"original_hash", txID,
		"recovery_hash", recoveryTxID,
		"recovery_type", recoveryType,
		"from_asset", toi.Coin.Asset,
		"to_asset", targetAsset,
		"destination", destination)

	// Emit failed outbound recovery event
	recoveryEvent := NewEventFailedOutboundRecovery(
		txID,
		toi.Coin,
		recoveryType,
		destination,
		memo,
	)
	if err := mgr.EventMgr().EmitEvent(ctx, recoveryEvent); err != nil {
		ctx.Logger().Error("failed to emit recovery event", "error", err)
	}

	return nil
}

// sendFailedSwapReverseSwap creates a reverse swap to refund the original sender when a swap outbound fails
func (s *SlasherVCUR) sendFailedSwapReverseSwap(ctx cosmos.Context, mgr Manager, toi TxOutItem, vault Vault, originalTx ObservedTx, swapMemo SwapMemo) error {
	ctx.Logger().Info("attempting reverse swap for failed swap outbound", "hash", toi.InHash, "coin", toi.Coin)

	// Determine destination address: use custom refund address if specified, otherwise original sender
	destination := originalTx.Tx.FromAddress
	if !swapMemo.GetRefundAddress().IsEmpty() {
		// Validate that refund address is on the correct chain
		if swapMemo.GetRefundAddress().IsChain(originalTx.Tx.Coins[0].Asset.GetChain(), mgr.GetVersion()) {
			destination = swapMemo.GetRefundAddress()
			ctx.Logger().Info("using custom refund address for reverse swap", "address", destination)
		} else {
			ctx.Logger().Info("custom refund address chain mismatch, using original sender",
				"refund_address", swapMemo.GetRefundAddress(),
				"expected_chain", originalTx.Tx.Coins[0].Asset.GetChain())
		}
	}
	// From 1.135.5, while ZEC Sapling outputs are disabled, a ZEC reverse swap
	// can only pay a transparent receiver: fall back from a refund address
	// without one to the sender, as refundTxV127 does, and to the treasury
	// (the caller's fallback) when the sender has none either.
	targetAsset := originalTx.Tx.Coins[0].Asset
	if err := validateZcashOutboundDestination(ctx, mgr, targetAsset, destination); err != nil {
		sender := originalTx.Tx.FromAddress
		if sender.IsShieldedSourceMarkerAddress() || validateZcashOutboundDestination(ctx, mgr, targetAsset, sender) != nil {
			return fmt.Errorf("reverse swap destination: %w", err)
		}
		ctx.Logger().Info("refund address has no transparent receiver, reverse swap to the sender", "refund_address", destination, "sender", sender)
		destination = sender
	}

	// Queue reverse swap to original asset
	memo := fmt.Sprintf("=:%s:%s", targetAsset, destination)
	return s.queueRecoverySwap(ctx, mgr, toi, vault, toi.InHash, targetAsset, destination, memo, "reverse_swap")
}

// zecPayoutInProgress reports whether an outbound of toi's inbound that has
// completed (voter.OutTxs) or been observed (the observed link) may be the
// payout of toi, an unpayable ZEC outbound about to be recovered: recovering
// it then could pay it twice. An outbound on another chain, of another asset
// or to another destination (a paid affiliate fee, a partial refund, another
// leg of the inbound) cannot be. The destination is compared as the outbound
// handler matches it (SameOutboundDestination after Zcash normalisation, or
// the destination's transparent receiver).
//
// Several actions of the inbound can pay toi's destination (a payout split
// across vaults, a multi-coin refund). Outbounds that may pay it are counted
// against those actions: only when there are at least as many of them as
// actions can toi's payout be among them. An observation whose details cannot
// be read is counted as one that may pay toi.
func (s *SlasherVCUR) zecPayoutInProgress(ctx cosmos.Context, mgr Manager, voter ObservedTxVoter, toi TxOutItem) bool {
	version := mgr.GetVersion()
	paysToi := func(out common.Tx) bool {
		if !out.Chain.Equals(toi.Chain) || out.Coins.GetCoin(toi.Coin.Asset).IsEmpty() {
			return false
		}
		return common.SameOutboundDestination(toi.Chain, toi.ToAddress, out.ToAddress) ||
			common.SameOutboundDestination(toi.Chain, toi.ToAddress.NormalizeZcashAddressForOutbound(version), out.ToAddress) ||
			toi.ToAddress.IsZcashTransparentOutboundTo(out.ToAddress, version)
	}
	paying := map[string]bool{}
	for _, out := range voter.OutTxs {
		if paysToi(out) {
			paying[out.ID.String()] = true
		}
	}
	for _, hash := range mgr.Keeper().GetObservedLink(ctx, toi.InHash) {
		if paying[hash.String()] {
			continue
		}
		outVoter, err := mgr.Keeper().GetObservedTxOutVoter(ctx, hash)
		if err != nil || len(outVoter.Txs) == 0 {
			ctx.Logger().Info("unreadable outbound observation, may pay the ZEC outbound", "hash", toi.InHash, "observed", hash)
			paying[hash.String()] = true
			continue
		}
		for _, observed := range outVoter.Txs {
			if paysToi(observed.Tx) {
				paying[hash.String()] = true
				break
			}
		}
	}
	if len(paying) == 0 {
		return false
	}
	actions := 0
	for _, action := range voter.Actions {
		if action.Chain.Equals(toi.Chain) && action.Coin.Asset.Equals(toi.Coin.Asset) &&
			common.SameOutboundDestination(toi.Chain, action.ToAddress, toi.ToAddress) {
			actions++
		}
	}
	return len(paying) >= actions
}

// sendUnpayableZECOutbound recovers a ZEC outbound that cannot be paid while
// ZEC Sapling outputs are disabled. A MAYAName preferred-asset payout (its
// inbound memo is MAYA-PREFERRED-ASSET-<name>) is swapped back to CACAO and
// paid to the MAYAName owner, so the affiliate keeps the fees the payout took
// from its collector; when the name no longer exists it goes to the treasury.
// Any other outbound takes sendFailedOutboundToTreasury (reverse swap to the
// sender, else treasury).
func (s *SlasherVCUR) sendUnpayableZECOutbound(ctx cosmos.Context, mgr Manager, toi TxOutItem, vault Vault, memo mem.Memo) error {
	voter, err := mgr.Keeper().GetObservedTxInVoter(ctx, toi.InHash)
	if err == nil {
		if name, ok := strings.CutPrefix(voter.Tx.Tx.Memo, PreferredAssetSwapMemoPrefix+"-"); ok && name != "" &&
			mgr.Keeper().MAYANameExists(ctx, name) {
			mn, mnErr := mgr.Keeper().GetMAYAName(ctx, name)
			if mnErr == nil && !mn.Owner.Empty() {
				owner := common.Address(mn.Owner.String())
				nativeAsset := common.BaseAsset()
				return s.queueRecoverySwap(ctx, mgr, toi, vault, toi.InHash, nativeAsset, owner,
					fmt.Sprintf("=:%s:%s", nativeAsset, owner), "preferred_asset_owner")
			}
		}
	}
	return s.sendFailedOutboundToTreasury(ctx, mgr, toi, vault, memo)
}

// sendFailedOutboundToTreasury creates a swap to convert failed outbound assets to CACAO
// and send them to the treasury address when MaxOutboundAttempts is reached.
// For swap outbounds, attempts to perform a reverse swap instead.
func (s *SlasherVCUR) sendFailedOutboundToTreasury(ctx cosmos.Context, mgr Manager, toi TxOutItem, vault Vault, memo mem.Memo) error {
	ctx.Logger().Info("max attempts reached for outbound", "hash", toi.InHash, "coin", toi.Coin)

	// Extract the inbound hash from the memo (format: "OUT:<hash>" or "REFUND:<hash>")
	inboundHash := toi.InHash
	if memo.IsType(TxOutbound) {
		if outboundMemo, ok := memo.(OutboundMemo); ok {
			if !outboundMemo.GetTxID().IsEmpty() {
				inboundHash = outboundMemo.GetTxID()
			}
		}
	} else if memo.IsType(TxRefund) {
		if refundMemo, ok := memo.(RefundMemo); ok {
			if !refundMemo.GetTxID().IsEmpty() {
				inboundHash = refundMemo.GetTxID()
			}
		}
		// As an additional safety measure, explicitly parse REFUND:<hash> format
		// from the memo string in case the typed memo didn't extract it
		if inboundHash.Equals(toi.InHash) && strings.HasPrefix(toi.Memo, "REFUND:") {
			parts := strings.SplitN(toi.Memo, ":", 2)
			if len(parts) == 2 && len(parts[1]) > 0 {
				if txID, err := common.NewTxID(parts[1]); err == nil && !txID.IsEmpty() {
					inboundHash = txID
				}
			}
		}
	}

	// Try to get the original transaction to check if this was a swap. If it was, the
	// preferred recovery is a reverse swap back to the original sender in the original
	// asset. Otherwise (or when the reverse swap would be degenerate, see below), we
	// route to treasury as the expected outcome.
	originalTx, swapMemo, err := s.getOriginalSwapDetails(ctx, mgr, inboundHash)
	if err == nil {
		// Refund-of-swap edge case: the failed outbound is a REFUND of a swap inbound,
		// so toi.Coin.Asset is the original deposit asset, and the would-be reverse
		// swap target derived from the original swap is that same asset. A source==target
		// swap is rejected by the swap handler; per THORChain !4315 the expected recovery
		// for refund / non-swap outbounds is treasury, so route there directly without
		// flagging a false reverse-swap failure.
		if originalTx.Tx.Coins[0].Asset.Equals(toi.Coin.Asset) {
			ctx.Logger().Info("refund of swap detected, routing to treasury recovery (expected path)",
				"hash", inboundHash,
				"asset", toi.Coin.Asset)
		} else {
			// True failed swap outbound - attempt the reverse swap.
			ctx.Logger().Info("detected failed swap outbound, attempting reverse swap",
				"hash", inboundHash,
				"original_asset", originalTx.Tx.Coins[0].Asset,
				"failed_asset", toi.Coin.Asset)

			reverseErr := s.sendFailedSwapReverseSwap(ctx, mgr, toi, vault, originalTx, swapMemo)
			if reverseErr == nil {
				// Reverse swap succeeded
				return nil
			}
			// ID exhaustion is transient: hand it back so the caller reschedules
			// and the sender is refunded at a later height, not the treasury.
			if errors.Is(reverseErr, errRecoveryTxIDExhausted) {
				return reverseErr
			}
			// Reverse swap genuinely failed, fall back to treasury recovery.
			ctx.Logger().Error("reverse swap failed, falling back to treasury recovery",
				"error", reverseErr,
				"hash", inboundHash)
		}
	}

	// Either not a swap, or reverse swap failed - proceed with treasury recovery
	ctx.Logger().Info("sending to treasury recovery", "hash", inboundHash, "coin", toi.Coin)

	// Queue swap to treasury (failed asset -> CACAO -> treasury)
	nativeAsset := common.BaseAsset()
	return s.queueRecoverySwap(ctx, mgr, toi, vault, inboundHash, nativeAsset, common.TreasuryAddress, fmt.Sprintf("=:%s:%s", nativeAsset, common.TreasuryAddress), "treasury")
}

// IncSlashPoints will increase the given account's slash points
func (s *SlasherVCUR) IncSlashPoints(ctx cosmos.Context, point int64, addresses ...cosmos.AccAddress) {
	for _, addr := range addresses {
		if err := s.keeper.IncNodeAccountSlashPoints(ctx, addr, point); err != nil {
			ctx.Logger().Error("fail to increase node account slash point", "error", err, "address", addr.String())
		}
	}
}

// DecSlashPoints will decrease the given account's slash points
func (s *SlasherVCUR) DecSlashPoints(ctx cosmos.Context, point int64, addresses ...cosmos.AccAddress) {
	for _, addr := range addresses {
		if err := s.keeper.DecNodeAccountSlashPoints(ctx, addr, point); err != nil {
			ctx.Logger().Error("fail to decrease node account slash point", "error", err, "address", addr.String())
		}
	}
}

// SlashVaultToLP slashes a vault the membership's LPUnits that are bonded.
// The same coins size the penalty and the pool reconciliation; use
// SlashVaultToLPWithPoolLoss when part of the loss is already reconciled
// elsewhere (e.g. gas the GasManager accounts for).
func (s *SlasherVCUR) SlashVaultToLP(ctx cosmos.Context, vaultPK common.PubKey, coins common.Coins, mgr Manager, subsidize bool) error {
	return s.SlashVaultToLPWithPoolLoss(ctx, vaultPK, coins, coins, mgr, subsidize)
}

// SlashVaultToLPWithPoolLoss slashes the vault membership's bonded LPUnits for
// the CACAO value of penaltyCoins (times SlashPenalty) and reconciles the pools
// only for poolLossCoins. Gas of a failed or unauthorised outbound belongs in
// the penalty (the vault irrevocably paid it) but, once addGasFees has run, the
// GasManager already debits it from the pool at EndBlock, so passing it in
// poolLossCoins as well would debit the pool twice for one on-chain spend and
// could suspend a gas pool / halt its chain for a gas-only failure (MR !835
// review). poolLossCoins is expected to be a subset of penaltyCoins.
func (s *SlasherVCUR) SlashVaultToLPWithPoolLoss(ctx cosmos.Context, vaultPK common.PubKey, penaltyCoins, poolLossCoins common.Coins, mgr Manager, subsidize bool) error {
	coins := penaltyCoins
	if coins.IsEmpty() {
		return nil
	}

	vault, err := s.keeper.GetVault(ctx, vaultPK)
	if err != nil {
		return fmt.Errorf("fail to get slash vault (pubkey %s), %w", vaultPK, err)
	}

	// Get total bond of membership of the vault.
	membership := vault.GetMembership()
	totalBond := cosmos.ZeroUint()
	for _, member := range membership {
		na, err := s.keeper.GetNodeAccountByPubKey(ctx, member)
		if err != nil {
			ctx.Logger().Error("fail to get node account bond", "pk", member, "error", err)
			continue
		}
		naBond, err := s.keeper.CalcNodeLiquidityBond(ctx, na)
		if err != nil {
			ctx.Logger().Error("fail to get node account bond", "pk", member, "error", err)
			continue
		}

		totalBond = totalBond.Add(naBond)
	}

	totalBaseToSlash := cosmos.ZeroUint()
	totalBaseStolen := cosmos.ZeroUint()
	for _, coin := range coins {
		if coin.IsEmpty() {
			continue
		}
		pool, err := s.keeper.GetPool(ctx, coin.Asset)
		if err != nil {
			ctx.Logger().Error("fail to get pool for slash", "asset", coin.Asset, "error", err)
			continue
		}
		// BASEChain doesn't have a pool for the asset
		if pool.IsEmpty() {
			ctx.Logger().Error("cannot slash for an empty pool", "asset", coin.Asset)
			continue
		}

		stolenAssetValue := coin.Amount
		vaultAmount := vault.GetCoin(coin.Asset).Amount
		if stolenAssetValue.GT(vaultAmount) {
			stolenAssetValue = vaultAmount
		}
		if stolenAssetValue.GT(pool.BalanceAsset) {
			stolenAssetValue = pool.BalanceAsset
		}

		// stolenBaseValue is the value in RUNE of the missing funds
		stolenBaseValue := pool.AssetValueInRune(stolenAssetValue)
		totalBaseStolen = totalBaseStolen.Add(stolenBaseValue)

		if stolenBaseValue.IsZero() {
			continue
		}

		penaltyPts := mgr.Keeper().GetConfigInt64(ctx, constants.SlashPenalty)
		// total slash amount is penaltyPts the RUNE value of the missing funds
		totalBaseToSlash = totalBaseToSlash.Add(common.GetUncappedShare(cosmos.NewUint(uint64(penaltyPts)), cosmos.NewUint(100_00), stolenBaseValue))
		pauseOnSlashThreshold := mgr.Keeper().GetConfigInt64(ctx, constants.PauseOnSlashThreshold)
		if pauseOnSlashThreshold > 0 && totalBaseToSlash.GTE(cosmos.NewUint(uint64(pauseOnSlashThreshold))) {
			// set mimirs to pause the chain and ygg funding
			s.keeper.SetMimir(ctx, mimirStopFundYggdrasil, ctx.BlockHeight())
			mimirEvent := NewEventSetMimir(strings.ToUpper(mimirStopFundYggdrasil), strconv.FormatInt(ctx.BlockHeight(), 10))
			if err := mgr.EventMgr().EmitEvent(ctx, mimirEvent); err != nil {
				ctx.Logger().Error("fail to emit set_mimir event", "error", err)
			}

			key := fmt.Sprintf("Halt%sChain", coin.Asset.GetChain())
			s.keeper.SetMimir(ctx, key, ctx.BlockHeight())
			lockNetworkHaltMimir(ctx, mgr, key)
			mimirEvent = NewEventSetMimir(strings.ToUpper(key), strconv.FormatInt(ctx.BlockHeight(), 10))
			if err := mgr.EventMgr().EmitEvent(ctx, mimirEvent); err != nil {
				ctx.Logger().Error("fail to emit set_mimir event", "error", err)
			}
		}
	}

	totalBaseSlashed := cosmos.ZeroUint()
	for _, member := range membership {
		na, err := s.keeper.GetNodeAccountByPubKey(ctx, member)
		if err != nil {
			ctx.Logger().Error("fail to get node account for slash", "pk", member, "error", err)
			continue
		}
		naBond, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, na)
		if err != nil {
			ctx.Logger().Error("fail to get node account bond", "error", err)
			continue
		}
		if naBond.IsZero() {
			ctx.Logger().Info("validator's bond is zero, can't be slashed", "node address", na.NodeAddress.String())
			continue
		}
		slashAmountRune := common.GetSafeShare(naBond, totalBond, totalBaseToSlash)
		if slashAmountRune.GT(naBond) {
			ctx.Logger().Info("slash amount is larger than bond", "slash amount", slashAmountRune, "bond", naBond)
			slashAmountRune = naBond
		}
		// need to count total slashed bond again , because the node might not have enough bond left
		ctx.Logger().Info("slash node account", "node address", na.NodeAddress.String(), "amount", slashAmountRune.String(), "total slash amount", totalBaseToSlash)
		naBond = common.SafeSub(naBond, slashAmountRune)

		// slash the node account
		slashedAmount, _, err := s.SlashNodeAccountLP(ctx, na, slashAmountRune)
		if err != nil {
			ctx.Logger().Error("fail to slash node account", "error", err)
			continue
		}

		totalBaseSlashed = totalBaseSlashed.Add(slashedAmount)
		for _, coin := range coins {
			metricLabels, _ := ctx.Context().Value(constants.CtxMetricLabels).([]metrics.Label)
			slashAmountRuneFloat, _ := new(big.Float).SetInt(slashAmountRune.BigInt()).Float32()
			telemetry.IncrCounterWithLabels(
				[]string{"mayanode", "bond_slash"},
				slashAmountRuneFloat,
				append(
					metricLabels,
					telemetry.NewLabel("address", na.NodeAddress.String()),
					telemetry.NewLabel("coin_symbol", coin.Asset.Symbol.String()),
					telemetry.NewLabel("coin_chain", string(coin.Asset.Chain)),
					telemetry.NewLabel("vault_type", vault.Type.String()),
					telemetry.NewLabel("vault_status", vault.Status.String()),
				),
			)
		}

		// Ban the node account. Ensure we don't ban more than 1/3rd of any
		// given active or retiring vault
		if vault.IsYggdrasil() {
			// TODO: temporally disabling banning for the theft of funds. This
			// is to give the code time to prove itself reliable before the it
			// starts booting nodes out of the system
			toBan := false // TODO flip this to true
			if naBond.IsZero() {
				toBan = true
			}
			for _, vaultPk := range na.GetSignerMembership() {
				// Use a separate variable: overwriting `vault` here would hand
				// subsidizePoolsWithSlashBond below the last membership vault
				// instead of the slashed vault, and its cap-by-vault-holdings
				// would then wrongly zero the subsidy (MR !835 review).
				memberVault, verr := s.keeper.GetVault(ctx, vaultPk)
				if verr != nil {
					ctx.Logger().Error("fail to get vault", "error", verr)
					continue
				}
				if memberVault.Status != ActiveVault && memberVault.Status != RetiringVault {
					continue
				}
				activeMembers := 0
				for _, pk := range memberVault.GetMembership() {
					member, _ := s.keeper.GetNodeAccountByPubKey(ctx, pk)
					if member.Status == NodeActive {
						activeMembers++
					}
				}
				if !HasSuperMajority(activeMembers, len(memberVault.GetMembership())) {
					toBan = false
					break
				}
			}
			if toBan {
				na.ForcedToLeave = true
				na.LeaveScore = 1 // Set Leave Score to 1, which means the nodes is bad
			}
		}
	}

	if subsidize {
		return subsidizePoolsWithSlashBond(ctx, poolLossCoins, vault, totalBaseStolen, totalBaseSlashed, mgr)
	}
	return nil
}

// SlashNodeAccountLP slashes a node account based its LP units.
// We take the percentage that the slash represents from the total bond
// of the node and slash that percentage of the LP units to each of the
func (s *SlasherVCUR) SlashNodeAccountLP(ctx cosmos.Context, na NodeAccount, slash cosmos.Uint) (cosmos.Uint, []types.PoolAmt, error) {
	if slash.IsZero() {
		return cosmos.ZeroUint(), nil, nil
	}

	for _, genesis := range GenesisNodes {
		add, err := common.NewAddress(genesis, s.keeper.GetVersion())
		if err != nil {
			ctx.Logger().Error("fail to process genesis node address", "error", err)
			continue
		}
		if na.BondAddress.Equals(add) {
			return cosmos.ZeroUint(), nil, nil
		}
	}

	var slashedAmountsPerPool []types.PoolAmt
	totalSlashed := cosmos.ZeroUint()
	naBond, err := s.keeper.CalcNodeLiquidityBond(ctx, na)
	if err != nil {
		return totalSlashed, slashedAmountsPerPool, ErrInternal(err, "fail to get node account bond")
	}

	polAddress, err := s.keeper.GetModuleAddress(ReserveName)
	if err != nil {
		return totalSlashed, slashedAmountsPerPool, err
	}

	if naBond.IsZero() {
		ctx.Logger().Info("validator's bond is zero, can't be slashed", "node address", na.NodeAddress.String())
		return totalSlashed, slashedAmountsPerPool, errors.New("validator's bond is zero, can't be slashed")
	}

	if slash.GT(naBond) {
		ctx.Logger().Info("slash amount is larger than bond", "slash amount", slash, "bond", naBond)
		slash = naBond
	}

	bp, err := s.keeper.GetBondProviders(ctx, na.NodeAddress)
	if err != nil {
		return totalSlashed, slashedAmountsPerPool, ErrInternal(err, "fail to get node bond providers")
	}

	// Snapshot CACAO pool state once before the loop to avoid stale TotalUnits()
	// after per-iteration mutations inflate reported slash values for later providers.
	cacaoPool, errCacaoPool := s.keeper.GetCACAOPool(ctx)
	cacaoPoolBalance := s.keeper.GetRuneBalanceOfModule(ctx, CACAOPoolName)
	cacaoPoolTotalUnitsSnapshot := cosmos.ZeroUint()
	if errCacaoPool == nil {
		cacaoPoolTotalUnitsSnapshot = cacaoPool.TotalUnits()
	}

	// It will be at least the length of providers
	liquidityPools := GetLiquidityPools(s.keeper.GetVersion())
	for _, b := range bp.Providers {
		var lps LiquidityProviders
		lps, err = s.keeper.GetLiquidityProviderByAssets(ctx, liquidityPools, common.Address(b.BondAddress.String()))
		if err != nil {
			ctx.Logger().Error("fail to get lps for bond provider", "error", err)
			continue
		}
		// Slash corresponding lpunits proportionally to LP.
		for _, lp := range lps {
			var pool types.Pool
			pool, err = s.keeper.GetPool(ctx, lp.Asset)
			if err != nil {
				ctx.Logger().Error("fail to get pool", "error", err)
				continue
			}
			if pool.IsAvailable() {
				var polLP LiquidityProvider
				polLP, err = s.keeper.GetLiquidityProvider(ctx, pool.Asset, polAddress)
				if err != nil {
					ctx.Logger().Error("fail to get pool liquidity provider", "error", err)
					continue
				}

				bondedUnits := lp.GetUnitsBondedToNode(na.NodeAddress)
				// Sanity check
				if bondedUnits.IsZero() {
					continue
				}

				// Remove the slash percentage from the LP units
				slashLPUnits := common.GetSafeShare(slash, naBond, bondedUnits)
				slashedAmount := common.GetSafeShare(slashLPUnits, pool.LPUnits, pool.BalanceCacao)
				slashedAmount = slashedAmount.Add(pool.AssetValueInRune(common.GetSafeShare(slashLPUnits, pool.LPUnits, pool.BalanceAsset)))
				slashedAmountsPerPool = append(slashedAmountsPerPool, types.PoolAmt{
					Asset:  pool.Asset,
					Amount: slashedAmount.BigInt().Int64(),
				})
				totalSlashed = totalSlashed.Add(slashedAmount)

				// Take away corresponding lp units due to slash
				// and add them to the POL
				lp.Unbond(na.NodeAddress, slashLPUnits)
				lp.Units = lp.Units.Sub(slashLPUnits)
				polLP.Units = polLP.Units.Add(slashLPUnits)

				slashLiquidityEvt := types.NewEventSlashLiquidity(na.NodeAddress, pool.Asset, lp.CacaoAddress, slashLPUnits)

				err = s.eventMgr.EmitEvent(ctx, slashLiquidityEvt)
				if err != nil {
					ctx.Logger().Error("fail to emit slash liquidity event", "error", err)
				}

				s.keeper.SetLiquidityProviders(ctx, LiquidityProviders{lp, polLP})
			}
		}

		// Slash CACAO pool bonded units proportionally.
		// Skip when bondWeight <= 0: if CACAO pool has zero bonding power it should
		// bear zero slash liability. Otherwise naBond excludes CACAO value yet the
		// formula would still destroy real CACAO pool units (NM-009).
		// NOTE: When bondWeight=0 all slash liability shifts to LP bonders.
		// Governance should avoid setting bondWeight=0 while CACAO pool bonds
		// contribute meaningful capital to nodes.
		bondWeight := s.keeper.GetConfigInt64(ctx, constants.CACAOPoolBondWeight)
		if bondWeight <= 0 {
			continue
		}
		if bondWeight > 10000 {
			bondWeight = 10000
		}

		var cp CACAOProvider
		cp, err = s.keeper.GetCACAOProvider(ctx, b.BondAddress)
		if err != nil {
			ctx.Logger().Error("fail to get cacao provider for bond provider", "error", err)
			continue
		}
		if cp.IsEmpty() {
			continue
		}
		cpBondedUnits := cp.GetUnitsBondedToNode(na.NodeAddress)
		if cpBondedUnits.IsZero() {
			continue
		}

		// Slash CACAO pool units proportionally to the slash/naBond ratio,
		// scaled by bondWeight so the slash is proportional to the provider's
		// weighted contribution to naBond (not their raw units).
		slashCPUnits := common.GetSafeShare(slash, naBond, cpBondedUnits)
		slashCPUnits = slashCPUnits.MulUint64(uint64(bondWeight)).QuoUint64(10000)
		if slashCPUnits.IsZero() {
			continue
		}

		// Calculate the CACAO value of the slashed units for reporting.
		// bondWeight is already applied to the unit count above, so use
		// the raw value here to avoid double-weighting.
		if errCacaoPool != nil {
			ctx.Logger().Error("fail to get cacao pool for slash", "error", errCacaoPool)
			continue
		}
		slashedValue := common.GetSafeShare(slashCPUnits, cacaoPoolTotalUnitsSnapshot, cacaoPoolBalance)
		slashedAmountsPerPool = append(slashedAmountsPerPool, types.PoolAmt{
			Asset:  common.BaseNative,
			Amount: slashedValue.BigInt().Int64(),
		})
		totalSlashed = totalSlashed.Add(slashedValue)

		// Remove slashed units from the provider and transfer them to the
		// reserve (protocol-owned) portion of the CACAO pool — analogous to
		// the LP→POL transfer for regular liquidity pools.
		cp.Unbond(na.NodeAddress, slashCPUnits)
		cp.Units = common.SafeSub(cp.Units, slashCPUnits)
		s.keeper.SetCACAOProvider(ctx, cp)

		// Move slashed units from PoolUnits to ReserveUnits so the protocol
		// captures the value. TotalUnits() is unchanged, preserving per-unit
		// pricing for remaining participants.
		cacaoPool.PoolUnits = common.SafeSub(cacaoPool.PoolUnits, slashCPUnits)
		cacaoPool.ReserveUnits = cacaoPool.ReserveUnits.Add(slashCPUnits)

		slashLiquidityEvt := types.NewEventSlashLiquidity(na.NodeAddress, common.BaseNative, common.Address(b.BondAddress.String()), slashCPUnits)
		err = s.eventMgr.EmitEvent(ctx, slashLiquidityEvt)
		if err != nil {
			ctx.Logger().Error("fail to emit cacao pool slash liquidity event", "error", err)
		}
	}

	// Persist CACAO pool state before cleanup so CalcLPLiquidityBond reads
	// fresh PoolUnits (reduced by slash) rather than the pre-slash snapshot.
	if errCacaoPool == nil {
		s.keeper.SetCACAOPool(ctx, cacaoPool)
	}

	// Clean up fully-slashed bond providers whose bond is now zero.
	// After slash, provider-side state (LP.BondedNodes / CP.BondedNodes) is updated,
	// but BondProviders.Bonded is not — leaving ghost entries that block Remove() and
	// count against MaxBondProviders. Fix: Unbond + Remove any provider with zero remaining bond.
	// NOTE: Collect addresses first, then remove — mutating bp.Providers during range skips elements.
	var toRemove []cosmos.AccAddress
	for _, b := range bp.Providers {
		if !b.HasBonded() {
			continue
		}
		var remainingBond cosmos.Uint
		remainingBond, err = s.keeper.CalcLPLiquidityBond(ctx, common.Address(b.BondAddress.String()), na.NodeAddress)
		if err != nil {
			ctx.Logger().Error("fail to calc remaining bond for slash cleanup", "error", err)
			continue
		}
		if remainingBond.IsZero() {
			// CalcLPLiquidityBond applies bondWeight to CACAO pool bonds.
			// When bondWeight=0, CACAO-only providers show zero bond but still
			// have real units bonded — don't clean them up.
			cp, cpErr := s.keeper.GetCACAOProvider(ctx, b.BondAddress)
			if cpErr == nil && !cp.IsEmpty() && !cp.GetUnitsBondedToNode(na.NodeAddress).IsZero() {
				continue
			}
			toRemove = append(toRemove, b.BondAddress)
		}
	}
	for _, addr := range toRemove {
		bp.Unbond(addr)
		bp.Remove(addr)
	}
	if len(toRemove) > 0 {
		err = s.keeper.SetBondProviders(ctx, bp)
		if err != nil {
			ctx.Logger().Error("fail to save bond providers after slash cleanup", "error", err)
		}
	}

	return totalSlashed, slashedAmountsPerPool, nil
}

func (s *SlasherVCUR) needsNewVault(ctx cosmos.Context, mgr Manager, vault Vault, signingTransPeriod, startHeight int64, tx TxOutItem) bool {
	outhashes := mgr.Keeper().GetObservedLink(ctx, tx.InHash)
	if len(outhashes) == 0 {
		return true
	}

	for _, hash := range outhashes {
		voter, err := mgr.Keeper().GetObservedTxOutVoter(ctx, hash)
		if err != nil {
			ctx.Logger().Error("fail to get txout voter", "hash", hash, "error", err)
			continue
		}

		if voter.FinalisedHeight > 0 {
			// Finalised observed txouts should have nothing to do with unfulfilled TxOutItems.
			// This finalised txout might for instance be from an output
			// that was split into multiple outbounds from initially-different vaults.
			continue
		}

		// in the event there are multiple outbounds for a given inhash, we
		// focus on the matching pubkey
		signers := make(map[string]bool, 0)
		for _, tx1 := range voter.Txs {
			if !tx1.ObservedPubKey.Equals(tx.VaultPubKey) && !tx1.ObservedPubKey.Equals(tx.VaultPubKeyEddsa) ||
				len(tx1.Tx.Coins) != 1 ||
				!tx1.Tx.Coins[0].Asset.Equals(tx.Coin.Asset) {
				continue
			}
			for _, tx := range voter.Txs {
				if !tx.Tx.ID.Equals(hash) {
					continue
				}
				for _, signer := range tx.Signers {
					signers[signer] = true
				}
			}
		}
		if len(signers) > 0 {
			var count int
			for _, member := range vault.Membership {
				pk, err := common.NewPubKey(member)
				if err != nil {
					ctx.Logger().Error("fail to parse pubkey", "error", err)
					continue
				}

				addy, err := pk.GetAddress(common.BASEChain)
				if err != nil {
					ctx.Logger().Error("fail to get address from pubkey", "error", err)
					continue
				}

				if _, ok := signers[addy.String()]; ok {
					count++
				}
			}
			// if a simple majority of vault members have observed the outbound,
			// then we should not reschedule. If a vault says it sent it, it
			// sent it and shouldn't get another vault to send it (potentially
			// a second time)
			if count > 0 && HasSimpleMajority(count, len(vault.Membership)) {
				return false
			}

			maxHeight := startHeight + ((int64(len(signers)) + 1) * signingTransPeriod)
			return maxHeight < ctx.BlockHeight()
		}

	}

	return true
}
