package mayachain

import (
	"errors"
	"fmt"

	"github.com/cosmos/cosmos-sdk/x/gov/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

func (h SendHandler) validateV1(ctx cosmos.Context, msg MsgSend) error {
	if err := msg.ValidateBasic(); err != nil {
		return err
	}

	// check if we're sending to asgard, bond modules. If we are, forward to the native tx handler
	if msg.ToAddress.Equals(h.mgr.Keeper().GetModuleAccAddress(AsgardName)) || msg.ToAddress.Equals(h.mgr.Keeper().GetModuleAccAddress(BondName)) {
		return errors.New("cannot use MsgSend for Asgard or Bond transactions, use MsgDeposit instead")
	}

	return nil
}

func (h SendHandler) validateV87(ctx cosmos.Context, msg MsgSend) error {
	if err := msg.ValidateBasic(); err != nil {
		return err
	}

	// disallow sends to modules, they should only be interacted with via deposit messages
	if msg.ToAddress.Equals(h.mgr.Keeper().GetModuleAccAddress(AsgardName)) ||
		msg.ToAddress.Equals(h.mgr.Keeper().GetModuleAccAddress(BondName)) ||
		msg.ToAddress.Equals(h.mgr.Keeper().GetModuleAccAddress(ReserveName)) ||
		msg.ToAddress.Equals(h.mgr.Keeper().GetModuleAccAddress(ModuleName)) ||
		msg.ToAddress.Equals(h.mgr.Keeper().GetModuleAccAddress(MayaFund)) {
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

func (h SendHandler) validateV110(ctx cosmos.Context, msg MsgSend) error {
	if err := msg.ValidateBasic(); err != nil {
		return err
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

func (h SendHandler) handleV1(ctx cosmos.Context, msg MsgSend) (*cosmos.Result, error) {
	haltHeight, err := h.mgr.Keeper().GetMimir(ctx, "HaltBASEChain")
	if err != nil {
		return nil, fmt.Errorf("failed to get mimir setting: %w", err)
	}
	if haltHeight > 0 && ctx.BlockHeight() > haltHeight {
		return nil, fmt.Errorf("mimir has halted MAYAChain transactions")
	}

	nativeTxFee, err := h.mgr.Keeper().GetMimir(ctx, constants.NativeTransactionFee.String())
	if err != nil || nativeTxFee < 0 {
		nativeTxFee = h.mgr.GetConstants().GetInt64Value(constants.NativeTransactionFee)
	}

	gas := common.NewCoin(common.BaseNative, cosmos.NewUint(uint64(nativeTxFee)))
	gasFee, err := gas.Native()
	if err != nil {
		return nil, ErrInternal(err, "fail to get gas fee")
	}

	totalCoins := cosmos.NewCoins(gasFee).Add(msg.Amount...)

	if !h.mgr.Keeper().HasCoins(ctx, msg.FromAddress, totalCoins) {
		return nil, cosmos.ErrInsufficientCoins(err, "insufficient funds")
	}

	// Calculate Maya Fund -->  gasFee = 90%, Maya Fund = 10%
	newGas, mayaGas, _ := CalculateGasFeeDistribution(gas, h.mgr)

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

func (h SendHandler) handleV124(ctx cosmos.Context, msg MsgSend) (*cosmos.Result, error) {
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

	// Calculate Maya Fund -->  gasFee = 90%, Maya Fund = 10%
	newGas, mayaGas, _ := CalculateGasFeeDistribution(newGas, h.mgr)
	ctx.Logger().Debug("calculated gas fee", "newGas", newGas, "mayaGas", mayaGas)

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
