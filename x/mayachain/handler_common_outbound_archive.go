package mayachain

import (
	"fmt"
	"strings"

	"github.com/cosmos/cosmos-sdk/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

func (h CommonOutboundTxHandler) handleV124(ctx cosmos.Context, tx ObservedTx, inTxID common.TxID) (*cosmos.Result, error) {
	// note: Outbound tx usually it is related to an inbound tx except migration
	// thus here try to get the ObservedTxInVoter,  and set the tx out hash accordingly
	voter, err := h.mgr.Keeper().GetObservedTxInVoter(ctx, inTxID)
	if err != nil {
		return nil, ErrInternal(err, "fail to get observed tx voter")
	}
	if voter.AddOutTx(tx.Tx, h.mgr.GetVersion()) {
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
	// been sent out by signer , then it will create a new TxOutItem
	// here THORNode will have to mark all the TxOutItem to complete one the tx
	// get processed
	outHeight := voter.OutboundHeight
	if outHeight == 0 {
		outHeight = voter.FinalisedHeight
	}
	for height := outHeight; height <= ctx.BlockHeight(); height += signingTransPeriod {

		if height < ctx.BlockHeight()-signingTransPeriod {
			ctx.Logger().Info("Expired outbound transaction, should slash")
			continue
		}

		// update txOut record with our TxID that sent funds out of the pool
		var txOut *TxOut
		txOut, err = h.mgr.Keeper().GetTxOut(ctx, height)
		if err != nil {
			ctx.Logger().Error("unable to get txOut record", "error", err)
			return nil, cosmos.ErrUnknownRequest(err.Error())
		}

		// Save TxOut back with the TxID only when the TxOut on the block height is
		// not empty
		for i, txOutItem := range txOut.TxArray {
			// withdraw , refund etc, one inbound tx might result two outbound
			// txes, THORNode have to correlate outbound tx back to the
			// inbound, and also txitem , thus THORNode could record both
			// outbound tx hash correctly given every tx item will only have
			// one coin in it , THORNode could use that to identify which tx it
			// is

			if txOutItem.InHash.Equals(inTxID) &&
				txOutItem.OutHash.IsEmpty() &&
				tx.Tx.Chain.Equals(txOutItem.Chain) &&
				tx.Tx.ToAddress.Equals(txOutItem.ToAddress) &&
				strings.EqualFold(tx.Aggregator, txOutItem.Aggregator) &&
				strings.EqualFold(tx.AggregatorTarget, txOutItem.AggregatorTargetAsset) &&
				tx.ObservedPubKey.Equals(txOutItem.VaultPubKey) {

				matchCoin := tx.Tx.Coins.EqualsEx(common.Coins{txOutItem.Coin})
				if !matchCoin {
					// In case the mismatch is caused by decimals , round the tx out item's amount , and compare it again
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
							// the outbound spend less than MaxGas
							diffGas := maxGasAmt.Sub(realGasAmt)
							h.mgr.GasMgr().AddGasAsset(common.EmptyAsset, common.Gas{
								common.NewCoin(asset, diffGas),
							}, false)
						} else if maxGasAmt.LT(realGasAmt) {
							// signer spend more than the maximum gas prescribed by BASEChain , slash it
							ctx.Logger().Info("slash node", "max gas", maxGasAmt, "real gas spend", realGasAmt, "gap", common.SafeSub(realGasAmt, maxGasAmt).String())
							matchCoin = false
						}
					}
				}
				if txOutItem.Chain.Equals(common.ETHChain) {
					maxGasAmount := txOutItem.MaxGas.ToCoins().GetCoin(common.ETHAsset).Amount
					gasAmount := tx.Tx.Gas.ToCoins().GetCoin(common.ETHAsset).Amount
					// If thornode instruct bifrost to spend more than MaxETHGas , then it should not be slashed.
					if gasAmount.GTE(cosmos.NewUint(constants.MaxETHGas)) && maxGasAmount.LT(cosmos.NewUint(constants.MaxETHGas)) {
						ctx.Logger().Info("ETH chain transaction spend more than MaxETHGas should be slashed", "gas", gasAmount.String(), "max gas", constants.MaxETHGas)
						matchCoin = false
					}
				}

				if !matchCoin {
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
						// cloutOut is about to overwrite cloutIn, so reincrement with clout1.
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
		}
	}

	if shouldSlash {
		ctx.Logger().Info("slash node account, no matched tx out item", "inbound txid", inTxID, "outbound tx", tx.Tx)

		// send security alert for events that are not eth burn
		if len(tx.Tx.Coins) != 1 || !tx.Tx.Coins[0].Amount.Equal(types.NewUint(1)) || !tx.Tx.Coins[0].Asset.Equals(common.ETHAsset) {
			msg := fmt.Sprintf("missing tx out in=%s", inTxID)
			if err := h.mgr.EventMgr().EmitEvent(ctx, NewEventSecurity(tx.Tx, msg)); err != nil {
				ctx.Logger().Error("fail to emit security event", "error", err)
			}
		}

		if err := h.slashV96(ctx, tx); err != nil {
			return nil, ErrInternal(err, "fail to slash account")
		}
	}

	if err := h.mgr.Keeper().SetLastSignedHeight(ctx, voter.FinalisedHeight); err != nil {
		ctx.Logger().Info("fail to update last signed height", "error", err)
	}

	return &cosmos.Result{}, nil
}

func (h CommonOutboundTxHandler) handleV96(ctx cosmos.Context, tx ObservedTx, inTxID common.TxID) (*cosmos.Result, error) {
	// note: Outbound tx usually it is related to an inbound tx except migration
	// thus here try to get the ObservedTxInVoter,  and set the tx out hash accordingly
	voter, err := h.mgr.Keeper().GetObservedTxInVoter(ctx, inTxID)
	if err != nil {
		return nil, ErrInternal(err, "fail to get observed tx voter")
	}
	if voter.AddOutTx(tx.Tx, h.mgr.GetVersion()) {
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
	// been sent out by signer , then it will create a new TxOutItem
	// here THORNode will have to mark all the TxOutItem to complete one the tx
	// get processed
	outHeight := voter.OutboundHeight
	if outHeight == 0 {
		outHeight = voter.FinalisedHeight
	}
	for height := outHeight; height <= ctx.BlockHeight(); height += signingTransPeriod {

		if height < ctx.BlockHeight()-signingTransPeriod {
			ctx.Logger().Info("Expired outbound transaction, should slash")
			continue
		}

		// update txOut record with our TxID that sent funds out of the pool
		var txOut *TxOut
		txOut, err = h.mgr.Keeper().GetTxOut(ctx, height)
		if err != nil {
			ctx.Logger().Error("unable to get txOut record", "error", err)
			return nil, cosmos.ErrUnknownRequest(err.Error())
		}

		// Save TxOut back with the TxID only when the TxOut on the block height is
		// not empty
		for i, txOutItem := range txOut.TxArray {
			// withdraw , refund etc, one inbound tx might result two outbound
			// txes, THORNode have to correlate outbound tx back to the
			// inbound, and also txitem , thus THORNode could record both
			// outbound tx hash correctly given every tx item will only have
			// one coin in it , THORNode could use that to identify which tx it
			// is

			if txOutItem.InHash.Equals(inTxID) &&
				txOutItem.OutHash.IsEmpty() &&
				tx.Tx.Chain.Equals(txOutItem.Chain) &&
				tx.Tx.ToAddress.Equals(txOutItem.ToAddress) &&
				strings.EqualFold(tx.Aggregator, txOutItem.Aggregator) &&
				strings.EqualFold(tx.AggregatorTarget, txOutItem.AggregatorTargetAsset) &&
				tx.ObservedPubKey.Equals(txOutItem.VaultPubKey) {

				matchCoin := tx.Tx.Coins.EqualsEx(common.Coins{txOutItem.Coin})
				if !matchCoin {
					// In case the mismatch is caused by decimals , round the tx out item's amount , and compare it again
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
							// the outbound spend less than MaxGas
							diffGas := maxGasAmt.Sub(realGasAmt)
							h.mgr.GasMgr().AddGasAsset(common.EmptyAsset, common.Gas{
								common.NewCoin(asset, diffGas),
							}, false)
						} else if maxGasAmt.LT(realGasAmt) {
							// signer spend more than the maximum gas prescribed by BASEChain , slash it
							ctx.Logger().Info("slash node", "max gas", maxGasAmt, "real gas spend", realGasAmt, "gap", common.SafeSub(realGasAmt, maxGasAmt).String())
							matchCoin = false
						}
					}
				}
				if txOutItem.Chain.Equals(common.ETHChain) {
					maxGasAmount := txOutItem.MaxGas.ToCoins().GetCoin(common.ETHAsset).Amount
					gasAmount := tx.Tx.Gas.ToCoins().GetCoin(common.ETHAsset).Amount
					// If thornode instruct bifrost to spend more than MaxETHGas , then it should not be slashed.
					if gasAmount.GTE(cosmos.NewUint(constants.MaxETHGas)) && maxGasAmount.LT(cosmos.NewUint(constants.MaxETHGas)) {
						ctx.Logger().Info("ETH chain transaction spend more than MaxETHGas should be slashed", "gas", gasAmount.String(), "max gas", constants.MaxETHGas)
						matchCoin = false
					}
				}

				if !matchCoin {
					continue
				}
				txOut.TxArray[i].OutHash = tx.Tx.ID
				shouldSlash = false
				if err := h.mgr.Keeper().SetTxOut(ctx, txOut); err != nil {
					ctx.Logger().Error("fail to save tx out", "error", err)
				}
				break

			}
		}
	}

	if shouldSlash {
		ctx.Logger().Info("slash node account, no matched tx out item", "inbound txid", inTxID, "outbound tx", tx.Tx)

		// send security alert for events that are not eth burn
		if len(tx.Tx.Coins) != 1 || !tx.Tx.Coins[0].Amount.Equal(types.NewUint(1)) || !tx.Tx.Coins[0].Asset.Equals(common.ETHAsset) {
			msg := fmt.Sprintf("missing tx out in=%s", inTxID)
			if err := h.mgr.EventMgr().EmitEvent(ctx, NewEventSecurity(tx.Tx, msg)); err != nil {
				ctx.Logger().Error("fail to emit security event", "error", err)
			}
		}

		if err := h.slashV96(ctx, tx); err != nil {
			return nil, ErrInternal(err, "fail to slash account")
		}
	}

	if err := h.mgr.Keeper().SetLastSignedHeight(ctx, voter.FinalisedHeight); err != nil {
		ctx.Logger().Info("fail to update last signed height", "error", err)
	}

	return &cosmos.Result{}, nil
}

func (h CommonOutboundTxHandler) handleV127(ctx cosmos.Context, tx ObservedTx, inTxID common.TxID) (*cosmos.Result, error) {
	// note: Outbound tx usually it is related to an inbound tx except migration
	// thus here try to get the ObservedTxInVoter,  and set the tx out hash accordingly
	voter, err := h.mgr.Keeper().GetObservedTxInVoter(ctx, inTxID)
	if err != nil {
		return nil, ErrInternal(err, "fail to get observed tx voter")
	}
	if voter.AddOutTx(tx.Tx, h.mgr.GetVersion()) {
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
	// been sent out by signer , then it will create a new TxOutItem
	// here THORNode will have to mark all the TxOutItem to complete one the tx
	// get processed
	outHeight := voter.OutboundHeight
	if outHeight == 0 {
		outHeight = voter.FinalisedHeight
	}
	for height := outHeight; height <= ctx.BlockHeight(); height += signingTransPeriod {

		if height < ctx.BlockHeight()-signingTransPeriod {
			ctx.Logger().Info("Expired outbound transaction, should slash")
			continue
		}

		// update txOut record with our TxID that sent funds out of the pool
		var txOut *TxOut
		txOut, err = h.mgr.Keeper().GetTxOut(ctx, height)
		if err != nil {
			ctx.Logger().Error("unable to get txOut record", "error", err)
			return nil, cosmos.ErrUnknownRequest(err.Error())
		}

		// Save TxOut back with the TxID only when the TxOut on the block height is
		// not empty
		for i, txOutItem := range txOut.TxArray {
			// withdraw , refund etc, one inbound tx might result two outbound
			// txes, THORNode have to correlate outbound tx back to the
			// inbound, and also txitem , thus THORNode could record both
			// outbound tx hash correctly given every tx item will only have
			// one coin in it , THORNode could use that to identify which tx it
			// is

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
			if !tx.ObservedPubKey.Equals(txOutItem.VaultPubKey) {
				ctx.Logger().Info("tx out match mismatch", "field", "vault_pubkey", "expected", txOutItem.VaultPubKey, "observed", tx.ObservedPubKey, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				continue
			}

			matchCoin := tx.Tx.Coins.EqualsEx(common.Coins{txOutItem.Coin})
			if !matchCoin {
				// In case the mismatch is caused by decimals , round the tx out item's amount , and compare it again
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
						// Don't reimburse gas difference if the outbound is from an InactiveVault.
						vault, err := h.mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
						if err != nil {
							ctx.Logger().Error("fail to get vault", "error", err)
						}
						if vault.Status != InactiveVault {
							// the outbound spend less than MaxGas
							diffGas := maxGasAmt.Sub(realGasAmt)
							h.mgr.GasMgr().AddGasAsset(txOutItem.Coin.Asset, common.Gas{
								common.NewCoin(asset, diffGas),
							}, false)
						}
					} else if maxGasAmt.LT(realGasAmt) {
						// signer spend more than the maximum gas prescribed by BASEChain , slash it
						ctx.Logger().Info("slash node", "max gas", maxGasAmt, "real gas spend", realGasAmt, "gap", common.SafeSub(realGasAmt, maxGasAmt).String())
						matchCoin = false
					}
				} else {
					ctx.Logger().Info("tx out match mismatch", "field", "total_spend", "expected", intendToSpend, "observed", actualSpend, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				}
			}
			if txOutItem.Chain.Equals(common.ETHChain) {
				maxGasAmount := txOutItem.MaxGas.ToCoins().GetCoin(common.ETHAsset).Amount
				gasAmount := tx.Tx.Gas.ToCoins().GetCoin(common.ETHAsset).Amount
				// If thornode instruct bifrost to spend more than MaxETHGas , then it should not be slashed.
				if gasAmount.GTE(cosmos.NewUint(constants.MaxETHGas)) && maxGasAmount.LT(cosmos.NewUint(constants.MaxETHGas)) {
					ctx.Logger().Info("ETH chain transaction spend more than MaxETHGas should be slashed", "gas", gasAmount.String(), "max gas", constants.MaxETHGas)
					matchCoin = false
				}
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
					// cloutOut is about to overwrite cloutIn, so reincrement with clout1.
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
	}

	if shouldSlash {
		ctx.Logger().Info("slash node account, no matched tx out item", "inbound txid", inTxID, "outbound tx", tx.Tx)

		// send security alert for events that are not eth burn
		if len(tx.Tx.Coins) != 1 || !tx.Tx.Coins[0].Amount.Equal(types.NewUint(1)) || !tx.Tx.Coins[0].Asset.Equals(common.ETHAsset) {
			msg := fmt.Sprintf("missing tx out in=%s", inTxID)
			if err := h.mgr.EventMgr().EmitEvent(ctx, NewEventSecurity(tx.Tx, msg)); err != nil {
				ctx.Logger().Error("fail to emit security event", "error", err)
			}
		}

		if err := h.slashV96(ctx, tx); err != nil {
			return nil, ErrInternal(err, "fail to slash account")
		}
	}

	if err := h.mgr.Keeper().SetLastSignedHeight(ctx, voter.FinalisedHeight); err != nil {
		ctx.Logger().Info("fail to update last signed height", "error", err)
	}

	return &cosmos.Result{}, nil
}

func (h CommonOutboundTxHandler) handleV129(ctx cosmos.Context, tx ObservedTx, inTxID common.TxID) (*cosmos.Result, error) {
	// note: Outbound tx usually it is related to an inbound tx except migration
	// thus here try to get the ObservedTxInVoter,  and set the tx out hash accordingly
	voter, err := h.mgr.Keeper().GetObservedTxInVoter(ctx, inTxID)
	if err != nil {
		return nil, ErrInternal(err, "fail to get observed tx voter")
	}
	if voter.AddOutTx(tx.Tx, h.mgr.GetVersion()) {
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
	// been sent out by signer , then it will create a new TxOutItem
	// here THORNode will have to mark all the TxOutItem to complete one the tx
	// get processed
	outHeight := voter.OutboundHeight
	if outHeight == 0 {
		outHeight = voter.FinalisedHeight
	}
	for height := outHeight; height <= ctx.BlockHeight(); height += signingTransPeriod {

		if height < ctx.BlockHeight()-signingTransPeriod {
			ctx.Logger().Info("Expired outbound transaction, should slash")
			continue
		}

		// update txOut record with our TxID that sent funds out of the pool
		var txOut *TxOut
		txOut, err = h.mgr.Keeper().GetTxOut(ctx, height)
		if err != nil {
			ctx.Logger().Error("unable to get txOut record", "error", err)
			return nil, cosmos.ErrUnknownRequest(err.Error())
		}

		// Save TxOut back with the TxID only when the TxOut on the block height is
		// not empty
		for i, txOutItem := range txOut.TxArray {
			// withdraw , refund etc, one inbound tx might result two outbound
			// txes, THORNode have to correlate outbound tx back to the
			// inbound, and also txitem , thus THORNode could record both
			// outbound tx hash correctly given every tx item will only have
			// one coin in it , THORNode could use that to identify which tx it
			// is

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
				// In case the mismatch is caused by decimals , round the tx out item's amount , and compare it again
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
						// Don't reimburse gas difference if the outbound is from an InactiveVault.
						vault, err := h.mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
						if err != nil {
							ctx.Logger().Error("fail to get vault", "error", err)
						}
						if vault.Status != InactiveVault {
							// the outbound spend less than MaxGas
							diffGas := maxGasAmt.Sub(realGasAmt)
							h.mgr.GasMgr().AddGasAsset(txOutItem.Coin.Asset, common.Gas{
								common.NewCoin(asset, diffGas),
							}, false)
						}
					} else if maxGasAmt.LT(realGasAmt) {
						// signer spend more than the maximum gas prescribed by BASEChain , slash it
						ctx.Logger().Info("slash node", "max gas", maxGasAmt, "real gas spend", realGasAmt, "gap", common.SafeSub(realGasAmt, maxGasAmt).String())
						matchCoin = false
					}
				} else {
					ctx.Logger().Info("tx out match mismatch", "field", "total_spend", "expected", intendToSpend, "observed", actualSpend, "inbound txid", inTxID, "outbound txid", tx.Tx.ID)
				}
			}
			if txOutItem.Chain.Equals(common.ETHChain) {
				maxGasAmount := txOutItem.MaxGas.ToCoins().GetCoin(common.ETHAsset).Amount
				gasAmount := tx.Tx.Gas.ToCoins().GetCoin(common.ETHAsset).Amount
				// If thornode instruct bifrost to spend more than MaxETHGas , then it should not be slashed.
				if gasAmount.GTE(cosmos.NewUint(constants.MaxETHGas)) && maxGasAmount.LT(cosmos.NewUint(constants.MaxETHGas)) {
					ctx.Logger().Info("ETH chain transaction spend more than MaxETHGas should be slashed", "gas", gasAmount.String(), "max gas", constants.MaxETHGas)
					matchCoin = false
				}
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
					// cloutOut is about to overwrite cloutIn, so reincrement with clout1.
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
	}

	if shouldSlash {
		ctx.Logger().Info("slash node account, no matched tx out item", "inbound txid", inTxID, "outbound tx", tx.Tx)

		// send security alert for events that are not eth burn
		if len(tx.Tx.Coins) != 1 || !tx.Tx.Coins[0].Amount.Equal(types.NewUint(1)) || !tx.Tx.Coins[0].Asset.Equals(common.ETHAsset) {
			msg := fmt.Sprintf("missing tx out in=%s", inTxID)
			if err := h.mgr.EventMgr().EmitEvent(ctx, NewEventSecurity(tx.Tx, msg)); err != nil {
				ctx.Logger().Error("fail to emit security event", "error", err)
			}
		}

		if err := h.slashV96(ctx, tx); err != nil {
			return nil, ErrInternal(err, "fail to slash account")
		}
	}

	if err := h.mgr.Keeper().SetLastSignedHeight(ctx, voter.FinalisedHeight); err != nil {
		ctx.Logger().Info("fail to update last signed height", "error", err)
	}

	return &cosmos.Result{}, nil
}

// handleV135 is handleV133 with the scheduled and observed destinations
// compared by output script for BTC: the chain daemon reports its canonical
// address spelling, so a destination scheduled under a different segwit HRP
// for the same witness program is still the authorized outbound.
func (h CommonOutboundTxHandler) handleV135(ctx cosmos.Context, tx ObservedTx, inTxID common.TxID) (*cosmos.Result, error) {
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
			scheduledTo := txOutItem.ToAddress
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
			if !common.SameOutboundDestination(txOutItem.Chain, txOutItem.ToAddress, tx.Tx.ToAddress) &&
				// From 1.135.5 a ZEC outbound also matches on the destination's
				// transparent receiver.
				!(txOutItem.Chain.Equals(common.ZECChain) && scheduledTo.IsZcashTransparentOutboundTo(tx.Tx.ToAddress, h.mgr.GetVersion())) {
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
