package mayachain

import (
	"context"
	"fmt"
	"strings"

	"github.com/armon/go-metrics"
	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/telemetry"
	"github.com/cosmos/cosmos-sdk/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

// CommonOutboundTxHandler is the place where those common logic can be shared
// between multiple different kind of outbound tx handler
// at the moment, handler_refund, and handler_outbound_tx are largely the same
// , only some small difference
type CommonOutboundTxHandler struct {
	mgr Manager
}

// NewCommonOutboundTxHandler create a new instance of the CommonOutboundTxHandler
func NewCommonOutboundTxHandler(mgr Manager) CommonOutboundTxHandler {
	return CommonOutboundTxHandler{
		mgr: mgr,
	}
}

func (h CommonOutboundTxHandler) slashV96(ctx cosmos.Context, tx ObservedTx) error {
	toSlash := make(common.Coins, len(tx.Tx.Coins))
	copy(toSlash, tx.Tx.Coins)
	toSlash = toSlash.Adds_deprecated(tx.Tx.Gas.ToCoins())

	ctx = ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{ // nolint
		telemetry.NewLabel("reason", "failed_outbound"),
		telemetry.NewLabel("chain", string(tx.Tx.Chain)),
	}))

	return h.mgr.Slasher().SlashVaultToLP(ctx, tx.ObservedPubKey, toSlash, h.mgr, true)
}

// isFailedOutboundPlaceholder reports whether the observation is bifrost's
// report of a reverted outbound (getTxInFromFailedTransaction): a single
// 1-unit coin of the chain's gas asset with a self-referencing OUT memo. The
// coin never left the vault — only the gas did — so it is not a pool loss.
// MAYAChain never schedules a 1-unit gas-asset outbound (dust thresholds) and a
// memo cannot reference its own not-yet-signed txid, so the pattern cannot
// match a real transfer on any chain.
func isFailedOutboundPlaceholder(tx ObservedTx) bool {
	if len(tx.Tx.Coins) != 1 {
		return false
	}
	coin := tx.Tx.Coins[0]
	if !coin.Asset.Equals(tx.Tx.Chain.GetGasAsset()) || !coin.Amount.Equal(cosmos.OneUint()) {
		return false
	}
	return strings.EqualFold(tx.Tx.Memo, fmt.Sprintf("OUT:%s", tx.Tx.ID))
}

// slashV133 slashes the observing vault for an outbound that matched no
// TxOutItem. The penalty is sized on coins+gas — the vault irrevocably paid
// both — but the pools are reconciled for the coins only: this handler runs
// after addGasFees, so the GasManager already debits the gas from the pool at
// EndBlock, and debiting it again here charged the pool twice for one on-chain
// spend (and could suspend the gas pool and halt its chain on a gas-only
// failure). A failed-outbound placeholder coin is not a pool loss either.
func (h CommonOutboundTxHandler) slashV133(ctx cosmos.Context, tx ObservedTx) error {
	penalty := tx.Tx.Coins.Copy().Add(tx.Tx.Gas.ToCoins()...)
	poolLoss := common.Coins{}
	if !isFailedOutboundPlaceholder(tx) {
		poolLoss = tx.Tx.Coins.Copy()
	}

	ctx = ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{ // nolint
		telemetry.NewLabel("reason", "failed_outbound"),
		telemetry.NewLabel("chain", string(tx.Tx.Chain)),
	}))

	return h.mgr.Slasher().SlashVaultToLPWithPoolLoss(ctx, tx.ObservedPubKey, penalty, poolLoss, h.mgr, true)
}

func (h CommonOutboundTxHandler) handle(ctx cosmos.Context, tx ObservedTx, inTxID common.TxID) (*cosmos.Result, error) {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // compare SOL and TRON destinations exactly
		return h.handleV136(ctx, tx, inTxID)
	case version.GTE(semver.MustParse("1.135.0")): // compare BTC destinations by output script
		return h.handleV135(ctx, tx, inTxID)
	case version.GTE(semver.MustParse("1.133.0")): // all-height TxOutItem scan + sec/gap4-maxgas-evm + audit Issue B (non-gas-asset MaxGas ceiling)
		return h.handleV133(ctx, tx, inTxID)
	case version.GTE(semver.MustParse("1.129.0")): // zoly/fix-ed25519-vault-key-propagation -> add-cardano-chain
		return h.handleV129(ctx, tx, inTxID)
	case version.GTE(semver.MustParse("1.127.0")): // feat/tex-zec-new
		return h.handleV127(ctx, tx, inTxID)
	case version.GTE(semver.MustParse("1.124.0")):
		return h.handleV124(ctx, tx, inTxID)
	case version.GTE(semver.MustParse("1.96.0")):
		return h.handleV96(ctx, tx, inTxID)
	default:
		return nil, errBadVersion
	}
}

// outboundMaxGasMultipliers resolves the non-gas-asset gas headroom from the
// TokenOutboundMaxGasMultiplier / AggregatorOutboundMaxGasMultiplier constants
// (mimir first, constant fallback). Bifrost reads the same values when signing,
// so this is the single source of truth for Least Authority Issue B.
func (h CommonOutboundTxHandler) outboundMaxGasMultipliers(ctx cosmos.Context) OutboundMaxGasMultipliers {
	clamp := func(v int64) uint64 {
		if v < 1 {
			return 1
		}
		return uint64(v)
	}
	return OutboundMaxGasMultipliers{
		Token:      clamp(h.mgr.Keeper().GetConfigInt64(ctx, constants.TokenOutboundMaxGasMultiplier)),
		Aggregator: clamp(h.mgr.Keeper().GetConfigInt64(ctx, constants.AggregatorOutboundMaxGasMultiplier)),
	}
}

// handleV133 mirrors handleV129 and additionally enforces the scheduled
// MaxGas ceiling on non-gas-asset outbounds, closing the non-gas-asset
// overspend window described in Least Authority Issue B (Maya Protocol
// Integration initial audit, 2026-06-11). Same-asset gas cases keep the
// historical gas-asset branch reconciliation.
func (h CommonOutboundTxHandler) handleV133(ctx cosmos.Context, tx ObservedTx, inTxID common.TxID) (*cosmos.Result, error) {
	// note: Outbound tx usually it is related to an inbound tx except migration
	// thus here try to get the ObservedTxInVoter,  and set the tx out hash accordingly
	voter, err := h.mgr.Keeper().GetObservedTxInVoter(ctx, inTxID)
	if err != nil {
		return nil, ErrInternal(err, "fail to get observed tx voter")
	}
	multipliers := h.outboundMaxGasMultipliers(ctx)
	if voter.AddOutTxWithGasHeadroom(tx.Tx, h.mgr.GetVersion(), multipliers) {
		if err = h.mgr.EventMgr().EmitEvent(ctx, NewEventOutbound(inTxID, tx.Tx)); err != nil {
			return nil, ErrInternal(err, "fail to emit outbound event")
		}
	}
	h.mgr.Keeper().SetObservedTxInVoter(ctx, voter)

	if tx.Tx.Chain.Equals(common.BASEChain) {
		return &cosmos.Result{}, nil
	}

	shouldSlash := true
	signingTransPeriod := h.mgr.GetConstants().GetInt64Value(constants.SigningTransactionPeriod)
	// every Signing Transaction Period , THORNode will check whether a
	// TxOutItem had been sent by signer or not
	// if a txout item that is older than SigningTransactionPeriod, but has not
	// been sent out by signer , LackSigning will create a new TxOutItem
	// and mark the previous TxOutItem as complete.
	//
	// Check the blocks backwards
	// (assuming that most signed outbounds will have been scheduled more rather than less recently)
	// to the current height starting from inbound consensus height
	// or one signingTransPeriod ago, whichever is later.
	// (Scan every height instead of stepping by signingTransPeriod from
	// voter.OutboundHeight, which missed outbounds scheduled at other heights
	// and falsely slashed them as "missing tx out".)
	earliestHeight := ctx.BlockHeight() - signingTransPeriod
	if voter.Height > earliestHeight {
		earliestHeight = voter.Height
	}

	// A TxOutItem might be rescheduled (by LackSigning) rounded up to nearest multiple of RescheduleCoalesceBlocks,
	// so check backwards from that future nearest multiple.
	latestHeight := ctx.BlockHeight()
	rescheduleCoalesceBlocks := h.mgr.Keeper().GetConfigInt64(ctx, constants.RescheduleCoalesceBlocks)
	if rescheduleCoalesceBlocks > 1 {
		overBlocks := latestHeight % rescheduleCoalesceBlocks
		if overBlocks != 0 {
			latestHeight += rescheduleCoalesceBlocks - overBlocks
		}
	}

	for height := latestHeight; height >= earliestHeight; height-- {
		// update txOut record with our TxID that sent funds out of the pool
		var txOut *TxOut
		txOut, err = h.mgr.Keeper().GetTxOut(ctx, height)
		if err != nil {
			ctx.Logger().Error("unable to get txOut record", "error", err)
			return nil, cosmos.ErrUnknownRequest(err.Error())
		}

		for i, txOutItem := range txOut.TxArray {
			// Ensure ZEC destinations use the exact receiver string the bifrost signer emits
			if txOutItem.Chain.Equals(common.ZECChain) {
				if normalized := txOutItem.ToAddress.NormalizeZcashAddressForOutbound(h.mgr.GetVersion()); !normalized.Equals(txOutItem.ToAddress) {
					ctx.Logger().Info("normalize outbound address", "original", txOutItem.ToAddress, "normalized", normalized)
					txOutItem.ToAddress = normalized
				}
			}

			if !txOutItem.InHash.Equals(inTxID) || !txOutItem.OutHash.IsEmpty() {
				continue
			}
			if !tx.Tx.Chain.Equals(txOutItem.Chain) {
				ctx.Logger().Info("tx out match mismatch", "field", "chain", "expected", txOutItem.Chain, "observed", tx.Tx.Chain, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				continue
			}
			if !tx.Tx.ToAddress.Equals(txOutItem.ToAddress) {
				ctx.Logger().Info("tx out match mismatch", "field", "to_address", "expected", txOutItem.ToAddress, "observed", tx.Tx.ToAddress, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				continue
			}
			if !strings.EqualFold(tx.Aggregator, txOutItem.Aggregator) {
				ctx.Logger().Info("tx out match mismatch", "field", "aggregator", "expected", txOutItem.Aggregator, "observed", tx.Aggregator, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				continue
			}
			if !strings.EqualFold(tx.AggregatorTarget, txOutItem.AggregatorTargetAsset) {
				ctx.Logger().Info("tx out match mismatch", "field", "aggregator_target", "expected", txOutItem.AggregatorTargetAsset, "observed", tx.AggregatorTarget, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				continue
			}
			if !tx.ObservedPubKey.Equals(txOutItem.VaultPubKey) && !tx.ObservedPubKey.Equals(txOutItem.VaultPubKeyEddsa) {
				ctx.Logger().Info("tx out match mismatch", "field", "vault_pubkey", "expected", txOutItem.VaultPubKey, "observed", tx.ObservedPubKey, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				continue
			}

			matchCoin := tx.Tx.Coins.EqualsEx(common.Coins{txOutItem.Coin})
			if !matchCoin {
				p, err := h.mgr.Keeper().GetPool(ctx, txOutItem.Coin.Asset)
				if err != nil {
					ctx.Logger().Error("fail to get pool", "error", err)
				}
				if !p.IsEmpty() {
					matchCoin = tx.Tx.Coins.EqualsEx(common.Coins{
						common.NewCoin(txOutItem.Coin.Asset, cosmos.RoundToDecimal(txOutItem.Coin.Amount, p.Decimals)),
					})
				}
			}
			// when outbound is gas asset
			if !matchCoin && txOutItem.Coin.Asset.Equals(txOutItem.Chain.GetGasAsset()) {
				asset := txOutItem.Chain.GetGasAsset()
				intendToSpend := txOutItem.Coin.Amount.Add(txOutItem.MaxGas.ToCoins().GetCoin(asset).Amount)
				actualSpend := tx.Tx.Coins.GetCoin(asset).Amount.Add(tx.Tx.Gas.ToCoins().GetCoin(asset).Amount)
				if intendToSpend.Equal(actualSpend) {
					matchCoin = true
					maxGasAmt := txOutItem.MaxGas.ToCoins().GetCoin(asset).Amount
					realGasAmt := tx.Tx.Gas.ToCoins().GetCoin(asset).Amount
					ctx.Logger().Info("override match coin", "intend to spend", intendToSpend, "actual spend", actualSpend, "max_gas", maxGasAmt, "actual gas", realGasAmt)
					if maxGasAmt.GT(realGasAmt) {
						vault, err := h.mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
						if err != nil {
							ctx.Logger().Error("fail to get vault", "error", err)
						}
						if vault.Status != InactiveVault {
							diffGas := maxGasAmt.Sub(realGasAmt)
							h.mgr.GasMgr().AddGasAsset(txOutItem.Coin.Asset, common.Gas{
								common.NewCoin(asset, diffGas),
							}, false)
						}
					} else if maxGasAmt.LT(realGasAmt) {
						ctx.Logger().Info("slash node", "max gas", maxGasAmt, "real gas spend", realGasAmt, "gap", common.SafeSub(realGasAmt, maxGasAmt).String())
						matchCoin = false
					}
				} else {
					ctx.Logger().Info("tx out match mismatch", "field", "total_spend", "expected", intendToSpend, "observed", actualSpend, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				}
			}
			if txOutItem.Chain.IsEVM() {
				gasAsset := txOutItem.Chain.GetGasAsset()
				maxGasAmount := txOutItem.MaxGas.ToCoins().GetCoin(gasAsset).Amount
				gasAmount := tx.Tx.Gas.ToCoins().GetCoin(gasAsset).Amount
				maxGasCap, known := maxEVMGasForChain(ctx, h.mgr.Keeper(), txOutItem.Chain)
				if !known {
					ctx.Logger().Info("using default max gas cap for unlisted EVM chain", "chain", txOutItem.Chain, "max_gas_cap", maxGasCap.String())
				}
				// If the outbound spent at or above the cap while BASEChain instructed less, the signer overspent - slash it.
				if gasAmount.GTE(maxGasCap) && maxGasAmount.LT(maxGasCap) {
					ctx.Logger().Info("EVM chain transaction spent more than max gas cap, should be slashed", "chain", txOutItem.Chain, "gas", gasAmount.String(), "max gas cap", maxGasCap)
					matchCoin = false
				}
			}
			// Least Authority Issue B: enforce the scheduled MaxGas ceiling on
			// non-gas-asset outbounds, closing the window where a malicious
			// signer of e.g. an ERC20 transfer could burn excess ETH from
			// the vault without slashing. Same-asset gas outbounds (BTC on
			// BTC etc.) keep the historical behavior — their gas-asset
			// branch above already handles over/under-spend via the
			// intendToSpend / actualSpend reconciliation and slashes when
			// actual gas exceeds MaxGas without punishing an honest signer
			// whose real-network fee simply reflects the current gas rate.
			//
			// The ceiling is the scheduled MaxGas scaled by the on-chain headroom
			// for this outbound kind (TokenOutboundMaxGasMultiplier /
			// AggregatorOutboundMaxGasMultiplier, defaults 3x / 10x). Bifrost
			// signs against the same values, so comparing against the raw
			// MaxGas would slash honest signers and any other number would
			// let the two sides drift.
			if maxGasMultiplier := multipliers.For(txOutItem); matchCoin &&
				!txOutItem.Coin.Asset.Equals(txOutItem.Chain.GetGasAsset()) &&
				!tx.Tx.Gas.WithinMaxGas(txOutItem.MaxGas, maxGasMultiplier) {
				ctx.Logger().Info("slash node — outbound gas exceeds MaxGas ceiling",
					"max_gas", txOutItem.MaxGas, "observed_gas", tx.Tx.Gas,
					"multiplier", maxGasMultiplier,
					"inbound_txid", inTxID, "outbound_txid", tx.Tx.ID)
				matchCoin = false
			}

			if !matchCoin {
				ctx.Logger().Info("tx out match mismatch", "field", "coin", "expected", txOutItem.Coin, "observed", tx.Tx.Coins, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				continue
			}
			txOut.TxArray[i].OutHash = tx.Tx.ID
			shouldSlash = false
			if err := h.mgr.Keeper().SetTxOut(ctx, txOut); err != nil {
				ctx.Logger().Error("fail to save tx out", "error", err)
			}

			// reclaim clout spent
			outTxn := txOut.TxArray[i]
			spent := outTxn.CloutSpent
			if spent != nil && !spent.IsZero() {
				cloutOut, err := h.mgr.Keeper().GetSwapperClout(ctx, outTxn.ToAddress)
				if err != nil {
					ctx.Logger().Error("fail to get swapper clout destination address", "error", err)
				}
				voter, err = h.mgr.Keeper().GetObservedTxInVoter(ctx, outTxn.InHash)
				if err != nil {
					ctx.Logger().Error("fail to get txin for clout calculation", "error", err)
				}
				cloutIn, err := h.mgr.Keeper().GetSwapperClout(ctx, voter.Tx.Tx.FromAddress)
				if err != nil {
					ctx.Logger().Error("fail to get swapper clout destination address", "error", err)
				}

				clout1, clout2 := calcReclaim(cloutIn.Claimable(), cloutOut.Claimable(), *spent)

				cloutIn.Reclaim(clout1)
				cloutIn.LastReclaimHeight = ctx.BlockHeight()
				if err := h.mgr.Keeper().SetSwapperClout(ctx, cloutIn); err != nil {
					ctx.Logger().Error("fail to save swapper clout in", "error", err)
				}

				if cloutIn.Address.Equals(cloutOut.Address) {
					cloutOut.Reclaim(clout1)
				}

				cloutOut.Reclaim(clout2)
				cloutOut.LastReclaimHeight = ctx.BlockHeight()
				if err := h.mgr.Keeper().SetSwapperClout(ctx, cloutOut); err != nil {
					ctx.Logger().Error("fail to save swapper clout out", "error", err)
				}
			}

			break
		}
		// If the TxOutItem matching the observed outbound has been found,
		// do not check other blocks.
		if !shouldSlash {
			break
		}
	}

	if shouldSlash {
		ctx.Logger().Info("slash node account, no matched tx out item", "inbound txid", inTxID, "outbound tx", tx.Tx)

		if len(tx.Tx.Coins) != 1 || !tx.Tx.Coins[0].Amount.Equal(types.NewUint(1)) || !tx.Tx.Coins[0].Asset.Equals(common.ETHAsset) {
			msg := fmt.Sprintf("missing tx out in=%s", inTxID)
			if err := h.mgr.EventMgr().EmitEvent(ctx, NewEventSecurity(tx.Tx, msg)); err != nil {
				ctx.Logger().Error("fail to emit security event", "error", err)
			}
		}

		if err := h.slashV133(ctx, tx); err != nil {
			return nil, ErrInternal(err, "fail to slash account")
		}
	}

	if err := h.mgr.Keeper().SetLastSignedHeight(ctx, voter.FinalisedHeight); err != nil {
		ctx.Logger().Info("fail to update last signed height", "error", err)
	}

	return &cosmos.Result{}, nil
}

// handleV136 is handleV135 with the scheduled and observed destinations
// compared by common.SameOutboundDestinationV136: SOL and TRON destinations
// must match exactly (a SOL case variant is another valid account, so paying
// it is an unauthorized outbound and is slashed), and BTC still matches by
// output script.
func (h CommonOutboundTxHandler) handleV136(ctx cosmos.Context, tx ObservedTx, inTxID common.TxID) (*cosmos.Result, error) {
	// note: Outbound tx usually it is related to an inbound tx except migration
	// thus here try to get the ObservedTxInVoter,  and set the tx out hash accordingly
	voter, err := h.mgr.Keeper().GetObservedTxInVoter(ctx, inTxID)
	if err != nil {
		return nil, ErrInternal(err, "fail to get observed tx voter")
	}
	multipliers := h.outboundMaxGasMultipliers(ctx)
	if voter.AddOutTxWithGasHeadroom(tx.Tx, h.mgr.GetVersion(), multipliers) {
		if err = h.mgr.EventMgr().EmitEvent(ctx, NewEventOutbound(inTxID, tx.Tx)); err != nil {
			return nil, ErrInternal(err, "fail to emit outbound event")
		}
	}
	h.mgr.Keeper().SetObservedTxInVoter(ctx, voter)

	if tx.Tx.Chain.Equals(common.BASEChain) {
		return &cosmos.Result{}, nil
	}

	shouldSlash := true
	signingTransPeriod := h.mgr.GetConstants().GetInt64Value(constants.SigningTransactionPeriod)
	// every Signing Transaction Period , THORNode will check whether a
	// TxOutItem had been sent by signer or not
	// if a txout item that is older than SigningTransactionPeriod, but has not
	// been sent out by signer , LackSigning will create a new TxOutItem
	// and mark the previous TxOutItem as complete.
	//
	// Check the blocks backwards
	// (assuming that most signed outbounds will have been scheduled more rather than less recently)
	// to the current height starting from inbound consensus height
	// or one signingTransPeriod ago, whichever is later.
	// (Scan every height instead of stepping by signingTransPeriod from
	// voter.OutboundHeight, which missed outbounds scheduled at other heights
	// and falsely slashed them as "missing tx out".)
	earliestHeight := ctx.BlockHeight() - signingTransPeriod
	if voter.Height > earliestHeight {
		earliestHeight = voter.Height
	}

	// A TxOutItem might be rescheduled (by LackSigning) rounded up to nearest multiple of RescheduleCoalesceBlocks,
	// so check backwards from that future nearest multiple.
	latestHeight := ctx.BlockHeight()
	rescheduleCoalesceBlocks := h.mgr.Keeper().GetConfigInt64(ctx, constants.RescheduleCoalesceBlocks)
	if rescheduleCoalesceBlocks > 1 {
		overBlocks := latestHeight % rescheduleCoalesceBlocks
		if overBlocks != 0 {
			latestHeight += rescheduleCoalesceBlocks - overBlocks
		}
	}

	for height := latestHeight; height >= earliestHeight; height-- {
		// update txOut record with our TxID that sent funds out of the pool
		var txOut *TxOut
		txOut, err = h.mgr.Keeper().GetTxOut(ctx, height)
		if err != nil {
			ctx.Logger().Error("unable to get txOut record", "error", err)
			return nil, cosmos.ErrUnknownRequest(err.Error())
		}

		for i, txOutItem := range txOut.TxArray {
			if !txOutItem.InHash.Equals(inTxID) || !txOutItem.OutHash.IsEmpty() {
				continue
			}
			if !tx.Tx.Chain.Equals(txOutItem.Chain) {
				ctx.Logger().Info("tx out match mismatch", "field", "chain", "expected", txOutItem.Chain, "observed", tx.Tx.Chain, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				continue
			}
			receiver := txOutItem.ToAddress.OutboundReceiver(txOutItem.Chain, h.mgr.GetVersion())
			if !common.SameOutboundDestinationV136(txOutItem.Chain, receiver, tx.Tx.ToAddress) &&
				// From 1.135.5 a ZEC outbound also matches on the destination's
				// transparent receiver.
				!(txOutItem.Chain.Equals(common.ZECChain) && txOutItem.ToAddress.IsZcashTransparentOutboundTo(tx.Tx.ToAddress, h.mgr.GetVersion())) {
				ctx.Logger().Info("tx out match mismatch", "field", "to_address", "expected", receiver, "observed", tx.Tx.ToAddress, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				continue
			}
			if !strings.EqualFold(tx.Aggregator, txOutItem.Aggregator) {
				ctx.Logger().Info("tx out match mismatch", "field", "aggregator", "expected", txOutItem.Aggregator, "observed", tx.Aggregator, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				continue
			}
			if !strings.EqualFold(tx.AggregatorTarget, txOutItem.AggregatorTargetAsset) {
				ctx.Logger().Info("tx out match mismatch", "field", "aggregator_target", "expected", txOutItem.AggregatorTargetAsset, "observed", tx.AggregatorTarget, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				continue
			}
			if !tx.ObservedPubKey.Equals(txOutItem.VaultPubKey) && !tx.ObservedPubKey.Equals(txOutItem.VaultPubKeyEddsa) {
				ctx.Logger().Info("tx out match mismatch", "field", "vault_pubkey", "expected", txOutItem.VaultPubKey, "observed", tx.ObservedPubKey, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				continue
			}

			matchCoin := tx.Tx.Coins.EqualsEx(common.Coins{txOutItem.Coin})
			if !matchCoin {
				p, err := h.mgr.Keeper().GetPool(ctx, txOutItem.Coin.Asset)
				if err != nil {
					ctx.Logger().Error("fail to get pool", "error", err)
				}
				if !p.IsEmpty() {
					matchCoin = tx.Tx.Coins.EqualsEx(common.Coins{
						common.NewCoin(txOutItem.Coin.Asset, cosmos.RoundToDecimal(txOutItem.Coin.Amount, p.Decimals)),
					})
				}
			}
			// when outbound is gas asset
			if !matchCoin && txOutItem.Coin.Asset.Equals(txOutItem.Chain.GetGasAsset()) {
				asset := txOutItem.Chain.GetGasAsset()
				intendToSpend := txOutItem.Coin.Amount.Add(txOutItem.MaxGas.ToCoins().GetCoin(asset).Amount)
				actualSpend := tx.Tx.Coins.GetCoin(asset).Amount.Add(tx.Tx.Gas.ToCoins().GetCoin(asset).Amount)
				if intendToSpend.Equal(actualSpend) {
					matchCoin = true
					maxGasAmt := txOutItem.MaxGas.ToCoins().GetCoin(asset).Amount
					realGasAmt := tx.Tx.Gas.ToCoins().GetCoin(asset).Amount
					ctx.Logger().Info("override match coin", "intend to spend", intendToSpend, "actual spend", actualSpend, "max_gas", maxGasAmt, "actual gas", realGasAmt)
					if maxGasAmt.GT(realGasAmt) {
						vault, err := h.mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
						if err != nil {
							ctx.Logger().Error("fail to get vault", "error", err)
						}
						if vault.Status != InactiveVault {
							diffGas := maxGasAmt.Sub(realGasAmt)
							h.mgr.GasMgr().AddGasAsset(txOutItem.Coin.Asset, common.Gas{
								common.NewCoin(asset, diffGas),
							}, false)
						}
					} else if maxGasAmt.LT(realGasAmt) {
						ctx.Logger().Info("slash node", "max gas", maxGasAmt, "real gas spend", realGasAmt, "gap", common.SafeSub(realGasAmt, maxGasAmt).String())
						matchCoin = false
					}
				} else {
					ctx.Logger().Info("tx out match mismatch", "field", "total_spend", "expected", intendToSpend, "observed", actualSpend, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				}
			}
			if txOutItem.Chain.IsEVM() {
				gasAsset := txOutItem.Chain.GetGasAsset()
				maxGasAmount := txOutItem.MaxGas.ToCoins().GetCoin(gasAsset).Amount
				gasAmount := tx.Tx.Gas.ToCoins().GetCoin(gasAsset).Amount
				maxGasCap, known := maxEVMGasForChain(ctx, h.mgr.Keeper(), txOutItem.Chain)
				if !known {
					ctx.Logger().Info("using default max gas cap for unlisted EVM chain", "chain", txOutItem.Chain, "max_gas_cap", maxGasCap.String())
				}
				// If the outbound spent at or above the cap while BASEChain instructed less, the signer overspent - slash it.
				if gasAmount.GTE(maxGasCap) && maxGasAmount.LT(maxGasCap) {
					ctx.Logger().Info("EVM chain transaction spent more than max gas cap, should be slashed", "chain", txOutItem.Chain, "gas", gasAmount.String(), "max gas cap", maxGasCap)
					matchCoin = false
				}
			}
			// Least Authority Issue B: enforce the scheduled MaxGas ceiling on
			// non-gas-asset outbounds, closing the window where a malicious
			// signer of e.g. an ERC20 transfer could burn excess ETH from
			// the vault without slashing. Same-asset gas outbounds (BTC on
			// BTC etc.) keep the historical behavior — their gas-asset
			// branch above already handles over/under-spend via the
			// intendToSpend / actualSpend reconciliation and slashes when
			// actual gas exceeds MaxGas without punishing an honest signer
			// whose real-network fee simply reflects the current gas rate.
			//
			// The ceiling is the scheduled MaxGas scaled by the on-chain headroom
			// for this outbound kind (TokenOutboundMaxGasMultiplier /
			// AggregatorOutboundMaxGasMultiplier, defaults 3x / 10x). Bifrost
			// signs against the same values, so comparing against the raw
			// MaxGas would slash honest signers and any other number would
			// let the two sides drift.
			if maxGasMultiplier := multipliers.For(txOutItem); matchCoin &&
				!txOutItem.Coin.Asset.Equals(txOutItem.Chain.GetGasAsset()) &&
				!tx.Tx.Gas.WithinMaxGas(txOutItem.MaxGas, maxGasMultiplier) {
				ctx.Logger().Info("slash node — outbound gas exceeds MaxGas ceiling",
					"max_gas", txOutItem.MaxGas, "observed_gas", tx.Tx.Gas,
					"multiplier", maxGasMultiplier,
					"inbound_txid", inTxID, "outbound_txid", tx.Tx.ID)
				matchCoin = false
			}

			if !matchCoin {
				ctx.Logger().Info("tx out match mismatch", "field", "coin", "expected", txOutItem.Coin, "observed", tx.Tx.Coins, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				continue
			}
			txOut.TxArray[i].OutHash = tx.Tx.ID
			shouldSlash = false
			if err := h.mgr.Keeper().SetTxOut(ctx, txOut); err != nil {
				ctx.Logger().Error("fail to save tx out", "error", err)
			}

			// reclaim clout spent
			outTxn := txOut.TxArray[i]
			spent := outTxn.CloutSpent
			if spent != nil && !spent.IsZero() {
				cloutOut, err := h.mgr.Keeper().GetSwapperClout(ctx, outTxn.ToAddress)
				if err != nil {
					ctx.Logger().Error("fail to get swapper clout destination address", "error", err)
				}
				voter, err = h.mgr.Keeper().GetObservedTxInVoter(ctx, outTxn.InHash)
				if err != nil {
					ctx.Logger().Error("fail to get txin for clout calculation", "error", err)
				}
				cloutIn, err := h.mgr.Keeper().GetSwapperClout(ctx, voter.Tx.Tx.FromAddress)
				if err != nil {
					ctx.Logger().Error("fail to get swapper clout destination address", "error", err)
				}

				clout1, clout2 := calcReclaim(cloutIn.Claimable(), cloutOut.Claimable(), *spent)

				cloutIn.Reclaim(clout1)
				cloutIn.LastReclaimHeight = ctx.BlockHeight()
				if err := h.mgr.Keeper().SetSwapperClout(ctx, cloutIn); err != nil {
					ctx.Logger().Error("fail to save swapper clout in", "error", err)
				}

				if cloutIn.Address.Equals(cloutOut.Address) {
					cloutOut.Reclaim(clout1)
				}

				cloutOut.Reclaim(clout2)
				cloutOut.LastReclaimHeight = ctx.BlockHeight()
				if err := h.mgr.Keeper().SetSwapperClout(ctx, cloutOut); err != nil {
					ctx.Logger().Error("fail to save swapper clout out", "error", err)
				}
			}

			break
		}
		// If the TxOutItem matching the observed outbound has been found,
		// do not check other blocks.
		if !shouldSlash {
			break
		}
	}

	if shouldSlash {
		ctx.Logger().Info("slash node account, no matched tx out item", "inbound txid", inTxID, "outbound tx", tx.Tx)

		if len(tx.Tx.Coins) != 1 || !tx.Tx.Coins[0].Amount.Equal(types.NewUint(1)) || !tx.Tx.Coins[0].Asset.Equals(common.ETHAsset) {
			msg := fmt.Sprintf("missing tx out in=%s", inTxID)
			if err := h.mgr.EventMgr().EmitEvent(ctx, NewEventSecurity(tx.Tx, msg)); err != nil {
				ctx.Logger().Error("fail to emit security event", "error", err)
			}
		}

		if err := h.slashV133(ctx, tx); err != nil {
			return nil, ErrInternal(err, "fail to slash account")
		}
	}

	if err := h.mgr.Keeper().SetLastSignedHeight(ctx, voter.FinalisedHeight); err != nil {
		ctx.Logger().Info("fail to update last signed height", "error", err)
	}

	return &cosmos.Result{}, nil
}

// maxEVMGasForChain returns the absolute max gas cap for the given EVM chain.
// It first checks for a mimir override (key: MAXGAS-<CHAIN>), then falls back
// to hardcoded per-chain constants. If the chain is not explicitly listed, it
// returns DefaultMaxEVMGas and false to indicate a conservative default is used.
func maxEVMGasForChain(ctx cosmos.Context, k keeper.Keeper, chain common.Chain) (cosmos.Uint, bool) {
	// Check mimir override first.
	mimirVal, err := k.GetMimir(ctx, fmt.Sprintf("MAXGAS-%s", chain))
	if err == nil && mimirVal > 0 {
		return cosmos.NewUint(uint64(mimirVal)), true
	}
	switch chain {
	case common.ETHChain:
		return cosmos.NewUint(constants.MaxETHGas), true
	case common.ARBChain:
		return cosmos.NewUint(constants.MaxARBGas), true
	case common.AVAXChain:
		return cosmos.NewUint(constants.MaxAVAXGas), true
	case common.BSCChain:
		// unreachable for BSC before activation (callers require IsEVM); the guard
		// keeps the default answer anyway, as for any chain the binary does not know
		if chain.IsActivated() {
			return cosmos.NewUint(constants.MaxBSCGas), true
		}
		return cosmos.NewUint(constants.DefaultMaxEVMGas), false
	default:
		return cosmos.NewUint(constants.DefaultMaxEVMGas), false
	}
}

// calcReclaim attempts to split spent clout between two reclaimable clouts as equally as possible.
func calcReclaim(reclaimable1, reclaimable2, spent cosmos.Uint) (reclaim1, reclaim2 cosmos.Uint) {
	// Ensure that the spent clout doesn't exceed the total reclaimable clout
	totalReclaimable := reclaimable1.Add(reclaimable2)
	if spent.GT(totalReclaimable) {
		return reclaimable1, reclaimable2
	}

	// Split the spent clout in half
	halfSpent := spent.Quo(types.NewUint(2))

	// If either clout is less than half the spent amount, allocate all to that clout
	if reclaimable1.LT(halfSpent) {
		return reclaimable1, spent.Sub(reclaimable1)
	} else if reclaimable2.LT(halfSpent) {
		return spent.Sub(reclaimable2), reclaimable2
	}

	// Otherwise, split the spent clout equally
	return halfSpent, spent.Sub(halfSpent)
}
