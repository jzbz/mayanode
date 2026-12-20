package mayachain

import (
	"errors"
	"fmt"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/x/gov/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

// SendHandler handle MsgSend
type SendHandler struct {
	mgr Manager
}

// NewSendHandler create a new instance of SendHandler
func NewSendHandler(mgr Manager) SendHandler {
	return SendHandler{
		mgr: mgr,
	}
}

// Run the main entry point to process MsgSend
func (h SendHandler) Run(ctx cosmos.Context, m cosmos.Msg) (*cosmos.Result, error) {
	msg, ok := m.(*MsgSend)
	if !ok {
		return nil, errInvalidMessage
	}
	if err := h.validate(ctx, *msg); err != nil {
		ctx.Logger().Error("MsgSend failed validation", "error", err)
		return nil, err
	}
	result, err := h.handle(ctx, *msg)
	if err != nil {
		ctx.Logger().Error("fail to process MsgSend", "error", err)
	}
	return result, err
}

func (h SendHandler) validate(ctx cosmos.Context, msg MsgSend) error {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.111.0")):
		return h.validateV111(ctx, msg)
	case version.GTE(semver.MustParse("1.110.0")):
		return h.validateV110(ctx, msg)
	case version.GTE(semver.MustParse("1.87.0")):
		return h.validateV87(ctx, msg)
	case version.GTE(semver.MustParse("0.1.0")):
		return h.validateV1(ctx, msg)
	default:
		return errInvalidVersion
	}
}

func (h SendHandler) validateV111(ctx cosmos.Context, msg MsgSend) error {
	if err := msg.ValidateBasic(); err != nil {
		return err
	}

	if len(msg.Amount) != 1 {
		return errors.New("only one coin is allowed")
	}

	// disallow sends to modules, they should only be interacted with via deposit messages
	if IsModuleAccAddress(h.mgr.Keeper(), msg.ToAddress) {
		return errors.New("cannot use MsgSend for Module transactions, use MsgDeposit instead")
	}

	accFounders, err := cosmos.AccAddressFromBech32(FOUNDERS)
	if err != nil {
		return errors.New("fail to get founders account")
	}

	ctx.Logger().Info("validateV87", "msg.FromAddress", msg.FromAddress, "accFounders", accFounders, "msg.Amount", msg.Amount, "msg.Amount.AmountOf(common.MayaNative.Native())", msg.Amount.AmountOf(common.MayaNative.Native()), "cosmos.ZeroInt()", cosmos.ZeroInt())
	if msg.FromAddress.Equals(accFounders) && msg.Amount.AmountOf(common.MayaNative.Native()).GT(cosmos.ZeroInt()) {
		return errors.New("cannot send maya from founders address")
	}

	return nil
}

func (h SendHandler) handle(ctx cosmos.Context, msg MsgSend) (*cosmos.Result, error) {
	ctx.Logger().Info("receive MsgSend", "from", msg.FromAddress, "to", msg.ToAddress, "coins", msg.Amount)
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.127.0")): // MayaAutoBuyer
		return h.handleV127(ctx, msg)
	case version.GTE(semver.MustParse("1.124.0")): // gasless-tx
		return h.handleV124(ctx, msg)
	case version.GTE(semver.MustParse("0.1.0")):
		return h.handleV1(ctx, msg)
	default:
		return nil, errBadVersion
	}
}

func (h SendHandler) handleV127(ctx cosmos.Context, msg MsgSend) (*cosmos.Result, error) {
	if h.mgr.Keeper().IsChainHalted(ctx, common.BASEChain) {
		return nil, fmt.Errorf("unable to use MsgSend while chain is halted")
	}
	nativeTxFee := h.mgr.Keeper().GetNativeTxFee(ctx)
	gas := common.NewCoin(common.BaseNative, nativeTxFee)
	gasFee, err := gas.Native()
	if err != nil {
		return nil, ErrInternal(err, "fail to get gas fee")
	}

	// --- native asset gas fee processing - fetch gas coin
	if !h.mgr.Keeper().HasCoins(ctx, msg.FromAddress, cosmos.NewCoins(gasFee)) {
		// If not enough cacao to pay fee try to find another native coin
		if gas, err = fetchCosmosGasCoins(ctx, h.mgr, msg.Amount); err != nil {
			return nil, cosmos.ErrInsufficientCoins(err, "insufficient funds to pay gas")
		}
		gasFee, err = gas.Native()
		if err != nil {
			return nil, fmt.Errorf("fail to get gas fee: %w", err)
		}
	}

	// Verify sender has enough funds
	totalCoins := cosmos.NewCoins(gasFee).Add(msg.Amount...)
	if !h.mgr.Keeper().HasCoins(ctx, msg.FromAddress, totalCoins) {
		if !gas.Asset.IsNativeBase() {
			// Spam protection: If a wallet cannot pay the full gas fee, its entire remaining asset balance is confiscated and
			// sent to the reserve as a spam deterrent. The transaction will still fail.
			balance := h.mgr.Keeper().GetBalance(ctx, msg.FromAddress)
			if !balance.IsZero() {
				gas.Amount = cosmos.NewUintFromBigInt(balance.AmountOf(gasFee.Denom).BigInt())
				if sendErr := h.mgr.Keeper().SendFromAccountToModule(ctx, msg.FromAddress, ReserveName, common.NewCoins(gas)); sendErr != nil {
					denom := "empty"
					if len(msg.Amount) > 0 {
						denom = msg.Amount[0].Denom
					}
					ctx.Logger().Error("spam-confiscation send from account to module failed", "err", sendErr, "denom", denom, "amount", balance)
				}
			}
		}
		return nil, cosmos.ErrInsufficientCoins(err, "insufficient funds")
	}

	newGas := gas
	// --- native asset gas fee processing - if gas is not cacao send it to asgard to be swapped for cacao
	if !gas.Asset.IsNativeBase() {
		// first move the asset to asgard
		if err = h.mgr.Keeper().SendFromAccountToModule(ctx, msg.FromAddress, AsgardName, common.NewCoins(gas)); err != nil {
			return nil, ErrInternal(err, "fail to send gas from account to Asgard")
		}
		// swap gas it to cacao
		from, err := common.NewAddress(msg.FromAddress.String(), h.mgr.GetVersion())
		if err != nil {
			return nil, fmt.Errorf("fail to get from address: %w", err)
		}
		newGas, err = swapGas(ctx, h.mgr, from, gas)
		if err != nil {
			return nil, fmt.Errorf("unable to swap gas (%s): %w", gas, err)
		}
		// add swapped fee in cacao to account so it can be decucted as gas later
		if err = h.mgr.Keeper().SendFromModuleToAccount(ctx, AsgardName, msg.FromAddress, common.NewCoins(newGas)); err != nil {
			return nil, ErrInternal(err, "fail to send gas from account to Asgard")
		}
		ctx.Logger().Debug("swapped gas fee sent to asgard", "gas", gas, "newGas", newGas)
	}

	// Calculate Maya Fund and Maya Auto Buyer -->  gasFee = 89%, Maya Fund = 10%, Maya Auto Buyer = 1%
	newGas, mayaGas, mayaAutoBuyerGas := CalculateGasFeeDistribution(newGas, h.mgr)
	ctx.Logger().Debug("calculated gas fee", "newGas", newGas, "mayaGas", mayaGas, "mayaAutoBuyerGas", mayaAutoBuyerGas)

	// send newGas to reserve
	sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, msg.FromAddress, ReserveName, common.NewCoins(newGas))
	if sdkErr != nil {
		return nil, fmt.Errorf("unable to send gas to reserve: %w", sdkErr)
	}

	// send corresponding fees to Maya Fund
	sdkErr = h.mgr.Keeper().SendFromAccountToModule(ctx, msg.FromAddress, MayaFund, common.NewCoins(mayaGas))
	if sdkErr != nil {
		return nil, fmt.Errorf("unable to send gas to maya fund: %w", sdkErr)
	}

	// send corresponding fees to Maya Auto Buyer
	sdkErr = h.mgr.Keeper().SendFromAccountToModule(ctx, msg.FromAddress, MayaAutoBuyerName, common.NewCoins(mayaAutoBuyerGas))
	if sdkErr != nil {
		return nil, fmt.Errorf("unable to send gas to maya auto buyer: %w", sdkErr)
	}

	sdkErr = h.mgr.Keeper().SendCoins(ctx, msg.FromAddress, msg.ToAddress, msg.Amount)
	if sdkErr != nil {
		return nil, sdkErr
	}

	ctx.EventManager().EmitEvent(
		cosmos.NewEvent(
			cosmos.EventTypeMessage,
			cosmos.NewAttribute(cosmos.AttributeKeyModule, types.AttributeValueCategory),
		),
	)

	return &cosmos.Result{}, nil
}

// SendAnteHandler called by the ante handler to gate mempool entry
// and also during deliver. Store changes will persist if this function
// succeeds, regardless of the success of the transaction.
// This is a balance check only, mirroring what delivery will require (send
// amount plus native tx fee, in CACAO or an accepted alternate native
// asset); the actual fee deduction stays in the delivery handler. Multi-msg
// txs aggregate their requirements through a shared anteFundsTracker in
// AnteDecorator; this single-msg form is for direct use.
func SendAnteHandler(ctx cosmos.Context, v semver.Version, k keeper.Keeper, msg MsgSend) error {
	return newAnteFundsTracker(k, v).addSend(ctx, msg)
}
