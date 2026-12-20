package mayachain

import (
	"fmt"

	"github.com/blang/semver"
	"github.com/hashicorp/go-multierror"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

// TradeAccountWithdrawalHandler is handler to process MsgTradeAccountWithdrawal
type TradeAccountWithdrawalHandler struct {
	mgr Manager
}

// NewTradeAccountWithdrawalHandler create a new instance of TradeAccountWithdrawalHandler
func NewTradeAccountWithdrawalHandler(mgr Manager) TradeAccountWithdrawalHandler {
	return TradeAccountWithdrawalHandler{
		mgr: mgr,
	}
}

// Run is the main entry point for TradeAccountWithdrawalHandler
func (h TradeAccountWithdrawalHandler) Run(ctx cosmos.Context, m cosmos.Msg) (*cosmos.Result, error) {
	msg, ok := m.(*MsgTradeAccountWithdrawal)
	if !ok {
		return nil, errInvalidMessage
	}
	if err := h.validate(ctx, *msg); err != nil {
		ctx.Logger().Error("MsgTradeAccountWithdrawal failed validation", "error", err)
		return nil, err
	}
	err := h.handle(ctx, *msg)
	if err != nil {
		ctx.Logger().Error("fail to process MsgTradeAccountWithdrawal", "error", err)
	}
	return &cosmos.Result{}, err
}

func (h TradeAccountWithdrawalHandler) validate(ctx cosmos.Context, msg MsgTradeAccountWithdrawal) error {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.127.0")):
		return h.validateV127(ctx, msg)
	case version.GTE(semver.MustParse("1.123.0")): // trade-accounts
		return h.validateV123(ctx, msg)
	default:
		return errBadVersion
	}
}

func (h TradeAccountWithdrawalHandler) validateV127(ctx cosmos.Context, msg MsgTradeAccountWithdrawal) error {
	tradeAccountsEnabled := h.mgr.Keeper().GetConfigInt64(ctx, constants.TradeAccountsEnabled)
	tradeAccountsWithdrawEnabled := h.mgr.Keeper().GetConfigInt64(ctx, constants.TradeAccountsWithdrawEnabled)
	if tradeAccountsEnabled <= 0 {
		return fmt.Errorf("trade accounts are disabled")
	}
	if tradeAccountsWithdrawEnabled <= 0 {
		ctx.Logger().Debug("Trade account withdrawals are disabled")
		return fmt.Errorf("trade accounts withdrawals are disabled")
	}

	// Validate that the address network matches the current chain network
	layer1Asset := msg.Asset.GetLayer1Asset()
	if !common.CurrentChainNetwork.SoftEquals(msg.AssetAddress.GetNetwork(h.mgr.GetVersion(), layer1Asset.GetChain())) {
		return fmt.Errorf("address(%s) is not same network", msg.AssetAddress)
	}

	// From 1.135.5, while ZEC Sapling outputs are disabled, a ZEC withdrawal
	// needs a destination with a transparent receiver.
	if err := validateZcashOutboundDestination(ctx, h.mgr, layer1Asset, msg.AssetAddress); err != nil {
		return err
	}

	return msg.ValidateBasicVersioned(h.mgr.GetVersion())
}

func (h TradeAccountWithdrawalHandler) handle(ctx cosmos.Context, msg MsgTradeAccountWithdrawal) error {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.133.0")): // use msg.Tx.ID (per-message txID) for InHash
		return h.handleV133(ctx, msg)
	case version.GTE(semver.MustParse("1.123.0")): // trade-accounts
		return h.handleV123(ctx, msg)
	default:
		return errBadVersion
	}
}

// handleV133 process MsgTradeAccountWithdrawal
func (h TradeAccountWithdrawalHandler) handleV133(ctx cosmos.Context, msg MsgTradeAccountWithdrawal) error {
	withdraw, err := h.mgr.TradeAccountManager().Withdrawal(ctx, msg.Asset, msg.Amount, msg.Signer, msg.AssetAddress, msg.Tx.ID)
	if err != nil {
		return err
	}
	if withdraw.IsZero() {
		return fmt.Errorf("nothing to withdraw")
	}

	layer1Asset := msg.Asset.GetLayer1Asset()

	// Use the inbound tx ID assigned by the deposit handler rather than re-hashing
	// ctx.TxBytes(): with per-message txIDs the two differ for
	// every message but the first, and the outbound must be keyed to the voter
	// that will be used to match it on observation.
	toi := TxOutItem{
		Chain:     layer1Asset.GetChain(),
		InHash:    msg.Tx.ID,
		ToAddress: msg.AssetAddress,
		Coin:      common.NewCoin(layer1Asset, withdraw),
	}

	ok, err := h.mgr.TxOutStore().TryAddTxOutItem(ctx, h.mgr, toi, cosmos.ZeroUint())
	if err != nil {
		return multierror.Append(errFailAddOutboundTx, err)
	}
	if !ok {
		return errFailAddOutboundTx
	}

	return nil
}
