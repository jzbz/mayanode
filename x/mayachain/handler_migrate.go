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

// MigrateHandler is a handler to process MsgMigrate
type MigrateHandler struct {
	mgr Manager
}

// NewMigrateHandler create a new instance of MigrateHandler
func NewMigrateHandler(mgr Manager) MigrateHandler {
	return MigrateHandler{
		mgr: mgr,
	}
}

// Run is the main entry point of Migrate handler
func (h MigrateHandler) Run(ctx cosmos.Context, m cosmos.Msg) (*cosmos.Result, error) {
	msg, ok := m.(*MsgMigrate)
	if !ok {
		return nil, errInvalidMessage
	}
	if err := h.validate(ctx, *msg); err != nil {
		return nil, err
	}
	return h.handle(ctx, *msg)
}

func (h MigrateHandler) validate(ctx cosmos.Context, msg MsgMigrate) error {
	version := h.mgr.GetVersion()
	if version.GTE(semver.MustParse("0.1.0")) {
		return h.validateV1(ctx, msg)
	}
	return errInvalidVersion
}

func (h MigrateHandler) validateV1(ctx cosmos.Context, msg MsgMigrate) error {
	if err := msg.ValidateBasic(); nil != err {
		return err
	}
	return nil
}

func (h MigrateHandler) handle(ctx cosmos.Context, msg MsgMigrate) (*cosmos.Result, error) {
	ctx.Logger().Info("receive MsgMigrate", "request tx hash", msg.Tx.Tx.ID)
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // compare SOL and TRON addresses exactly
		return h.handleV136(ctx, msg)
	case version.GTE(semver.MustParse("1.130.0")):
		return h.handleV130(ctx, msg)
	case version.GTE(semver.MustParse("1.96.0")):
		return h.handleV96(ctx, msg)
	default:
		return nil, errBadVersion
	}
}

func (h MigrateHandler) slashV96(ctx cosmos.Context, tx ObservedTx) error {
	toSlash := make(common.Coins, len(tx.Tx.Coins))
	copy(toSlash, tx.Tx.Coins)
	toSlash = toSlash.Adds_deprecated(tx.Tx.Gas.ToCoins())

	ctx = ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
		telemetry.NewLabel("reason", "failed_migration"),
		telemetry.NewLabel("chain", string(tx.Tx.Chain)),
	}))

	return h.mgr.Slasher().SlashVaultToLP(ctx, tx.ObservedPubKey, toSlash, h.mgr, true)
}

// slash dispatches to the slash flavour of the current network version.
func (h MigrateHandler) slash(ctx cosmos.Context, tx ObservedTx) error {
	if h.mgr.GetVersion().GTE(semver.MustParse("1.133.0")) {
		return h.slashV133(ctx, tx)
	}
	return h.slashV96(ctx, tx)
}

// slashV133 sizes the penalty on coins+gas but reconciles the pools for the
// coins only: this handler runs after addGasFees, so the GasManager already
// debits the gas from the pool at EndBlock and debiting it here as well would
// charge the pool twice for one on-chain spend (MR !835 review).
func (h MigrateHandler) slashV133(ctx cosmos.Context, tx ObservedTx) error {
	penalty := tx.Tx.Coins.Copy().Add(tx.Tx.Gas.ToCoins()...)
	poolLoss := tx.Tx.Coins.Copy()

	ctx = ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
		telemetry.NewLabel("reason", "failed_migration"),
		telemetry.NewLabel("chain", string(tx.Tx.Chain)),
	}))

	return h.mgr.Slasher().SlashVaultToLPWithPoolLoss(ctx, tx.ObservedPubKey, penalty, poolLoss, h.mgr, true)
}

// handleV136 is handleV130 with the destination and source addresses compared
// by common.AddressEqualsV136: a SOL or TRON migrate must pay the exact new
// vault address. A SOL case variant is another valid account, so a migrate
// to it would debit the retiring vault without crediting the new one; it is
// left unmatched and slashed.
func (h MigrateHandler) handleV136(ctx cosmos.Context, msg MsgMigrate) (*cosmos.Result, error) {
	// update txOut record with our TxID that sent funds out of the pool
	txOut, err := h.mgr.Keeper().GetTxOut(ctx, msg.BlockHeight)
	if err != nil {
		ctx.Logger().Error("unable to get txOut record", "error", err)
		return nil, cosmos.ErrUnknownRequest(err.Error())
	}

	shouldSlash := true
	for i, tx := range txOut.TxArray {
		if !msg.Tx.Tx.Chain.Equals(tx.Chain) {
			continue
		}
		// migrate is the memo used by thorchain to identify fund migration between asgard vault.
		// it use migrate:{block height} to mark a tx out caused by vault rotation
		// this type of tx out is special , because it doesn't have relevant tx in to trigger it, it is trigger by thorchain itself.
		// Resolve the source address from the pubkey matching the chain's
		// signing algorithm. Ed25519 chains (ADA) derive from VaultPubKeyEddsa;
		// the secp256k1 VaultPubKey yields an empty address, which made every
		// ADA migrate fail this from-address match and slash the vault.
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
			common.AddressEqualsV136(tx.Chain, tx.ToAddress, msg.Tx.Tx.ToAddress) &&
			common.AddressEqualsV136(tx.Chain, fromAddress, msg.Tx.Tx.FromAddress) {

			matchCoin := msg.Tx.Tx.Coins.Contains(tx.Coin)
			// when outbound is gas asset
			if !matchCoin && tx.Coin.Asset.Equals(tx.Chain.GetGasAsset()) {
				asset := tx.Chain.GetGasAsset()
				intendToSpend := tx.Coin.Amount.Add(tx.MaxGas.ToCoins().GetCoin(asset).Amount)
				actualSpend := msg.Tx.Tx.Coins.GetCoin(asset).Amount.Add(msg.Tx.Tx.Gas.ToCoins().GetCoin(asset).Amount)
				if intendToSpend.Equal(actualSpend) {
					maxGasAmt := tx.MaxGas.ToCoins().GetCoin(asset).Amount
					realGasAmt := msg.Tx.Tx.Gas.ToCoins().GetCoin(asset).Amount
					if maxGasAmt.GTE(realGasAmt) {
						ctx.Logger().Info("override match coin", "intend to spend", intendToSpend, "actual spend", actualSpend)
						matchCoin = true
					}
					// although here might detect there some some discrepancy between MaxGas , and actual gas
					// but migrate is internal tx , asset didn't leave the network , thus doesn't need to update pool
				}
			}
			if !matchCoin {
				continue
			}
			txOut.TxArray[i].OutHash = msg.Tx.Tx.ID
			shouldSlash = false

			if err = h.mgr.Keeper().SetTxOut(ctx, txOut); nil != err {
				return nil, ErrInternal(err, "fail to save tx out")
			}
			break

		}
	}

	if shouldSlash {
		ctx.Logger().Info("slash node account,migration has no matched txout", "outbound tx", msg.Tx.Tx)
		if err := h.slash(ctx, msg.Tx); err != nil {
			return nil, ErrInternal(err, "fail to slash account")
		}
	}

	if err := h.mgr.Keeper().SetLastSignedHeight(ctx, msg.BlockHeight); err != nil {
		ctx.Logger().Info("fail to update last signed height", "error", err)
	}

	return &cosmos.Result{}, nil
}
