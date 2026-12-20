package mayachain

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

func (h RagnarokHandler) handleV96(ctx cosmos.Context, msg MsgRagnarok) (*cosmos.Result, error) {
	// for ragnarok on thorchain ,
	if msg.Tx.Tx.Chain.Equals(common.BASEChain) {
		return &cosmos.Result{}, nil
	}
	shouldSlash := true
	signingTransPeriod := h.mgr.GetConstants().GetInt64Value(constants.SigningTransactionPeriod)
	decrementedPendingRagnarok := false
	for height := msg.BlockHeight; height <= ctx.BlockHeight(); height += signingTransPeriod {
		// update txOut record with our TxID that sent funds out of the pool
		txOut, err := h.mgr.Keeper().GetTxOut(ctx, height)
		if err != nil {
			return nil, ErrInternal(err, "unable to get txOut record")
		}
		for i, tx := range txOut.TxArray {
			// ragnarok is the memo used by thorchain to identify fund returns to
			// bonders, LPs, and reserve contributors.
			// it use ragnarok:{block height} to mark a tx out caused by the ragnarok protocol
			// this type of tx out is special, because it doesn't have relevant tx
			// in to trigger it, it is trigger by thorchain itself.

			fromAddress, _ := tx.VaultPubKey.GetAddress(tx.Chain)

			if tx.InHash.Equals(common.BlankTxID) &&
				tx.OutHash.IsEmpty() &&
				tx.ToAddress.Equals(msg.Tx.Tx.ToAddress) &&
				fromAddress.Equals(msg.Tx.Tx.FromAddress) {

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
	}

	if shouldSlash {
		if err := h.slashV96(ctx, msg.Tx); err != nil {
			return nil, ErrInternal(err, "fail to slash account")
		}
	}

	if err := h.mgr.Keeper().SetLastSignedHeight(ctx, msg.BlockHeight); err != nil {
		ctx.Logger().Info("fail to update last signed height", "error", err)
	}

	return &cosmos.Result{}, nil
}

func (h RagnarokHandler) handleV130(ctx cosmos.Context, msg MsgRagnarok) (*cosmos.Result, error) {
	// for ragnarok on thorchain ,
	if msg.Tx.Tx.Chain.Equals(common.BASEChain) {
		return &cosmos.Result{}, nil
	}
	shouldSlash := true
	signingTransPeriod := h.mgr.GetConstants().GetInt64Value(constants.SigningTransactionPeriod)
	decrementedPendingRagnarok := false
	for height := msg.BlockHeight; height <= ctx.BlockHeight(); height += signingTransPeriod {
		// update txOut record with our TxID that sent funds out of the pool
		txOut, err := h.mgr.Keeper().GetTxOut(ctx, height)
		if err != nil {
			return nil, ErrInternal(err, "unable to get txOut record")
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
				tx.ToAddress.Equals(msg.Tx.Tx.ToAddress) &&
				fromAddress.Equals(msg.Tx.Tx.FromAddress) {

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
	}

	if shouldSlash {
		if err := h.slashV96(ctx, msg.Tx); err != nil {
			return nil, ErrInternal(err, "fail to slash account")
		}
	}

	if err := h.mgr.Keeper().SetLastSignedHeight(ctx, msg.BlockHeight); err != nil {
		ctx.Logger().Info("fail to update last signed height", "error", err)
	}

	return &cosmos.Result{}, nil
}

func (h RagnarokHandler) handleV133(ctx cosmos.Context, msg MsgRagnarok) (*cosmos.Result, error) {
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
				(tx.ToAddress.Equals(msg.Tx.Tx.ToAddress) ||
					// From 1.135.5 a ZEC ragnarok outbound also matches on the
					// transparent receiver of a unified destination.
					(tx.Chain.Equals(common.ZECChain) && tx.ToAddress.IsZcashTransparentOutboundTo(msg.Tx.Tx.ToAddress, h.mgr.GetVersion()))) &&
				fromAddress.Equals(msg.Tx.Tx.FromAddress) {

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
