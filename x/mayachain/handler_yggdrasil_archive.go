package mayachain

import (
	"context"
	"errors"
	"fmt"

	"github.com/armon/go-metrics"
	"github.com/cosmos/cosmos-sdk/telemetry"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	kvTypes "gitlab.com/mayachain/mayanode/x/mayachain/keeper/types"
)

func (h YggdrasilHandler) handleV96(ctx cosmos.Context, msg MsgYggdrasil) (*cosmos.Result, error) {
	// update txOut record with our TxID that sent funds out of the pool
	txOut, err := h.mgr.Keeper().GetTxOut(ctx, msg.BlockHeight)
	if err != nil {
		return nil, ErrInternal(err, "unable to get txOut record")
	}

	shouldSlash := true

	// if ygg is returning funds, don't slash if they are sending to asgard vault
	if !msg.AddFunds {
		// check if the node account is active, it shouldn't be
		var na NodeAccount
		na, err = h.mgr.Keeper().GetNodeAccountByPubKey(ctx, msg.PubKey)
		if err != nil {
			ctx.Logger().Error("fail to get node account", "error", err)
		}
		if na.Status != NodeActive {
			var active Vaults
			active, err = h.mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
			if err != nil {
				ctx.Logger().Error("fail to get vaults", "error", err)
			}
			var retiring Vaults
			retiring, err = h.mgr.Keeper().GetAsgardVaultsByStatus(ctx, RetiringVault)
			if err != nil {
				ctx.Logger().Error("fail to get vaults", "error", err)
			}
			for _, v := range append(active, retiring...) {
				var addr common.Address
				addr, err = v.PubKey.GetAddress(msg.Tx.Chain)
				if err != nil {
					ctx.Logger().Error("fail to get address from pubkey", "error", err)
				}
				if !addr.IsEmpty() && addr.Equals(msg.Tx.ToAddress) {
					shouldSlash = false
					break
				}
			}
		}
	}

	for i, tx := range txOut.TxArray {
		// yggdrasil is the memo used by thorchain to identify fund migration
		// to a yggdrasil vault.
		// it use yggdrasil+/-:{block height} to mark a tx out caused by vault
		// rotation
		// this type of tx out is special , because it doesn't have relevant tx
		// in to trigger it, it is trigger by thorchain itself.
		fromAddress, _ := tx.VaultPubKey.GetAddress(tx.Chain)

		if tx.InHash.Equals(common.BlankTxID) &&
			tx.OutHash.IsEmpty() &&
			tx.ToAddress.Equals(msg.Tx.ToAddress) &&
			fromAddress.Equals(msg.Tx.FromAddress) {

			matchCoin := msg.Tx.Coins.Equals(common.Coins{tx.Coin})
			// when outbound is gas asset
			if !matchCoin && tx.Coin.Asset.Equals(tx.Chain.GetGasAsset()) {
				asset := tx.Chain.GetGasAsset()
				intendToSpend := tx.Coin.Amount.Add(tx.MaxGas.ToCoins().GetCoin(asset).Amount)
				actualSpend := msg.Tx.Coins.GetCoin(asset).Amount.Add(msg.Tx.Gas.ToCoins().GetCoin(asset).Amount)
				if intendToSpend.Equal(actualSpend) {
					maxGasAmt := tx.MaxGas.ToCoins().GetCoin(asset).Amount
					realGasAmt := msg.Tx.Gas.ToCoins().GetCoin(asset).Amount
					if maxGasAmt.GTE(realGasAmt) {
						ctx.Logger().Info("override match coin", "intend to spend", intendToSpend, "actual spend", actualSpend)
						matchCoin = true
					}
				}
			}

			// only need to check the coin if yggdrasil+
			if msg.AddFunds && !matchCoin {
				continue
			}

			txOut.TxArray[i].OutHash = msg.Tx.ID
			shouldSlash = false
			if err = h.mgr.Keeper().SetTxOut(ctx, txOut); nil != err {
				ctx.Logger().Error("fail to save tx out", "error", err)
			}
			break
		}
	}

	if shouldSlash {
		ctx.Logger().Info("slash node account, no matched tx out item", "outbound tx", msg.Tx)

		slashCtx := ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
			telemetry.NewLabel("reason", "failed_yggdrasil_return"),
			telemetry.NewLabel("chain", string(msg.Tx.Chain)),
		}))

		if err = h.slashV96(slashCtx, msg.PubKey, msg.Tx, false); err != nil {
			return nil, ErrInternal(err, "fail to slash account")
		}
	}

	vault, err := h.mgr.Keeper().GetVault(ctx, msg.PubKey)
	if err != nil && !errors.Is(err, kvTypes.ErrVaultNotFound) {
		return nil, fmt.Errorf("fail to get yggdrasil: %w", err)
	}
	if vault.IsType(UnknownVault) {
		vault.Status = ActiveVault
		vault.Type = YggdrasilVault
	}

	if err := h.mgr.Keeper().SetLastSignedHeight(ctx, msg.BlockHeight); err != nil {
		ctx.Logger().Info("fail to update last signed height", "error", err)
	}

	if msg.AddFunds {
		return h.handleYggdrasilFundV1(ctx, msg, vault)
	}
	return h.handleYggdrasilReturnV1(ctx, msg, vault, shouldSlash)
}
