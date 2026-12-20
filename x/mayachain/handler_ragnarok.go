package mayachain

import (
	"context"

	"github.com/armon/go-metrics"
	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/telemetry"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

// RagnarokHandler process MsgRagnarok
type RagnarokHandler struct {
	mgr Manager
}

// NewRagnarokHandler create a new instance of RagnarokHandler
func NewRagnarokHandler(mgr Manager) RagnarokHandler {
	return RagnarokHandler{
		mgr: mgr,
	}
}

// Run is the main entry point of ragnarok handler
func (h RagnarokHandler) Run(ctx cosmos.Context, m cosmos.Msg) (*cosmos.Result, error) {
	msg, ok := m.(*MsgRagnarok)
	if !ok {
		return nil, errInvalidMessage
	}
	if err := h.validate(ctx, *msg); err != nil {
		ctx.Logger().Error("MsgRagnarok failed validation", "error", err)
		return nil, err
	}
	result, err := h.handle(ctx, *msg)
	if err != nil {
		ctx.Logger().Error("fail to process MsgRagnarok", "error", err)
	}
	return result, err
}

func (h RagnarokHandler) validate(ctx cosmos.Context, msg MsgRagnarok) error {
	version := h.mgr.GetVersion()
	if version.GTE(semver.MustParse("0.1.0")) {
		return h.validateV1(ctx, msg)
	}
	return errInvalidVersion
}

func (h RagnarokHandler) validateV1(ctx cosmos.Context, msg MsgRagnarok) error {
	return msg.ValidateBasic()
}

func (h RagnarokHandler) handle(ctx cosmos.Context, msg MsgRagnarok) (*cosmos.Result, error) {
	ctx.Logger().Info("receive MsgRagnarok", "request tx hash", msg.Tx.Tx.ID)
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // compare SOL and TRON addresses exactly
		return h.handleV136(ctx, msg)
	case version.GTE(semver.MustParse("1.133.0")): // full-height scan for rescheduled ragnarok outbounds
		return h.handleV133(ctx, msg)
	case version.GTE(semver.MustParse("1.130.0")):
		return h.handleV130(ctx, msg)
	case version.GTE(semver.MustParse("1.96.0")):
		return h.handleV96(ctx, msg)
	default:
		return nil, errBadVersion
	}
}

func (h RagnarokHandler) slashV96(ctx cosmos.Context, tx ObservedTx) error {
	toSlash := make(common.Coins, len(tx.Tx.Coins))
	copy(toSlash, tx.Tx.Coins)
	toSlash = toSlash.Adds_deprecated(tx.Tx.Gas.ToCoins())

	ctx = ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
		telemetry.NewLabel("reason", "failed_ragnarok"),
		telemetry.NewLabel("chain", string(tx.Tx.Chain)),
	}))

	return h.mgr.Slasher().SlashVaultToLP(ctx, tx.ObservedPubKey, toSlash, h.mgr, true)
}

// slash dispatches to the slash flavour of the current network version.
func (h RagnarokHandler) slash(ctx cosmos.Context, tx ObservedTx) error {
	if h.mgr.GetVersion().GTE(semver.MustParse("1.133.0")) {
		return h.slashV133(ctx, tx)
	}
	return h.slashV96(ctx, tx)
}

// slashV133 sizes the penalty on coins+gas but reconciles the pools for the
// coins only: this handler runs after addGasFees, so the GasManager already
// debits the gas from the pool at EndBlock and debiting it here as well would
// charge the pool twice for one on-chain spend (MR !835 review).
func (h RagnarokHandler) slashV133(ctx cosmos.Context, tx ObservedTx) error {
	penalty := tx.Tx.Coins.Copy().Add(tx.Tx.Gas.ToCoins()...)
	poolLoss := tx.Tx.Coins.Copy()

	ctx = ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
		telemetry.NewLabel("reason", "failed_ragnarok"),
		telemetry.NewLabel("chain", string(tx.Tx.Chain)),
	}))

	return h.mgr.Slasher().SlashVaultToLPWithPoolLoss(ctx, tx.ObservedPubKey, penalty, poolLoss, h.mgr, true)
}

// handleV136 is handleV133 with the destination and source addresses compared
// by common.AddressEqualsV136: a SOL or TRON ragnarok outbound must pay the
// exact scheduled address. A SOL case variant is another valid account, so
// paying it is left unmatched and slashed.
func (h RagnarokHandler) handleV136(ctx cosmos.Context, msg MsgRagnarok) (*cosmos.Result, error) {
	// for ragnarok on thorchain ,
	if msg.Tx.Tx.Chain.Equals(common.BASEChain) {
		return &cosmos.Result{}, nil
	}
	shouldSlash := true
	signingTransPeriod := h.mgr.GetConstants().GetInt64Value(constants.SigningTransactionPeriod)
	decrementedPendingRagnarok := false
	// Scan every height from the current block back to the ragnarok's scheduled
	// height instead of stepping by signingTransPeriod, so a ragnarok outbound
	// rescheduled to a RescheduleCoalesceBlocks boundary is still matched rather
	// than being falsely slashed as missing (the ragnarok sibling of the outbound
	// matcher fix).
	earliestHeight := ctx.BlockHeight() - signingTransPeriod
	if msg.BlockHeight > earliestHeight {
		earliestHeight = msg.BlockHeight
	}
	latestHeight := ctx.BlockHeight()
	if rescheduleCoalesceBlocks := h.mgr.Keeper().GetConfigInt64(ctx, constants.RescheduleCoalesceBlocks); rescheduleCoalesceBlocks > 1 {
		if over := latestHeight % rescheduleCoalesceBlocks; over != 0 {
			latestHeight += rescheduleCoalesceBlocks - over
		}
	}
	for height := latestHeight; height >= earliestHeight; height-- {
		// update txOut record with our TxID that sent funds out of the pool
		txOut, err := h.mgr.Keeper().GetTxOut(ctx, height)
		if err != nil {
			// a single unreadable height must not abort the whole scan; skip it
			ctx.Logger().Error("unable to get txOut record", "height", height, "error", err)
			continue
		}
		for i, tx := range txOut.TxArray {
			// ragnarok is the memo used by thorchain to identify fund returns to
			// bonders, LPs, and reserve contributors.
			// it use ragnarok:{block height} to mark a tx out caused by the ragnarok protocol
			// this type of tx out is special, because it doesn't have relevant tx
			// in to trigger it, it is trigger by thorchain itself.
			// Resolve the source address from the pubkey matching the chain's
			// signing algorithm. Ed25519 chains (ADA) derive from
			// VaultPubKeyEddsa; the secp256k1 VaultPubKey yields an empty
			// address, which made every ADA ragnarok fail this match and slash.
			sourcePubKey, addrErr := txOutSourcePubKey(tx)
			if addrErr != nil {
				ctx.Logger().Error("fail to resolve source vault pubkey", "chain", tx.Chain, "error", addrErr)
				continue
			}
			fromAddress, addrErr := sourcePubKey.GetAddress(tx.Chain)
			if addrErr != nil {
				ctx.Logger().Error("fail to get address from pubkey", "chain", tx.Chain, "error", addrErr)
				continue
			}

			if tx.InHash.Equals(common.BlankTxID) &&
				tx.OutHash.IsEmpty() &&
				common.AddressEqualsV136(tx.Chain, fromAddress, msg.Tx.Tx.FromAddress) &&
				(common.AddressEqualsV136(tx.Chain, tx.ToAddress.OutboundReceiver(tx.Chain, h.mgr.GetVersion()), msg.Tx.Tx.ToAddress) ||
					// From 1.135.5 a ZEC ragnarok outbound also matches on the
					// destination's transparent receiver.
					(tx.Chain.Equals(common.ZECChain) && tx.ToAddress.IsZcashTransparentOutboundTo(msg.Tx.Tx.ToAddress, h.mgr.GetVersion()))) {

				matchCoin := msg.Tx.Tx.Coins.Equals(common.Coins{tx.Coin})
				// when outbound is gas asset
				if !matchCoin && tx.Coin.Asset.Equals(tx.Chain.GetGasAsset()) {
					asset := tx.Chain.GetGasAsset()
					intendToSpend := tx.Coin.Amount.Add(tx.MaxGas.ToCoins().GetCoin(asset).Amount)
					actualSpend := msg.Tx.Tx.Coins.GetCoin(asset).Amount.Add(msg.Tx.Tx.Gas.ToCoins().GetCoin(asset).Amount)
					if intendToSpend.Equal(actualSpend) {
						maxGasAmt := tx.MaxGas.ToCoins().GetCoin(asset).Amount
						realGasAmt := msg.Tx.Tx.Gas.ToCoins().GetCoin(asset).Amount
						if maxGasAmt.GTE(realGasAmt) {
							matchCoin = true
							ctx.Logger().Info("override match coin", "intend to spend", intendToSpend, "actual spend", actualSpend, "max gas", maxGasAmt, "actual gas", realGasAmt)
						}
						// the network didn't charge fee when it is ragnarok , thus it doesn't need to adjust gas
					}
				}
				if !matchCoin {
					continue
				}
				txOut.TxArray[i].OutHash = msg.Tx.Tx.ID
				shouldSlash = false
				if err := h.mgr.Keeper().SetTxOut(ctx, txOut); nil != err {
					return nil, ErrInternal(err, "fail to save tx out")
				}
				if !decrementedPendingRagnarok {
					pending, err := h.mgr.Keeper().GetRagnarokPending(ctx)
					if err != nil {
						ctx.Logger().Error("fail to get ragnarok pending", "error", err)
					} else {
						h.mgr.Keeper().SetRagnarokPending(ctx, pending-1)
						ctx.Logger().Info("remaining ragnarok transaction", "count", pending-1)
					}
					decrementedPendingRagnarok = true
				}
				break

			}
		}
		// stop scanning once the matching TxOut item has been found
		if !shouldSlash {
			break
		}
	}

	if shouldSlash {
		if err := h.slash(ctx, msg.Tx); err != nil {
			return nil, ErrInternal(err, "fail to slash account")
		}
	}

	if err := h.mgr.Keeper().SetLastSignedHeight(ctx, msg.BlockHeight); err != nil {
		ctx.Logger().Info("fail to update last signed height", "error", err)
	}

	return &cosmos.Result{}, nil
}
