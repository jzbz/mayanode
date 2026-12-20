package mayachain

import (
	"errors"
	"fmt"

	"github.com/blang/semver"
	se "github.com/cosmos/cosmos-sdk/types/errors"
	tmtypes "github.com/tendermint/tendermint/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

func (h DepositHandler) handleV127(ctx cosmos.Context, msg MsgDeposit) (*cosmos.Result, error) {
	version := h.mgr.GetVersion()

	if h.mgr.Keeper().IsChainHalted(ctx, common.BASEChain) {
		return nil, fmt.Errorf("unable to use MsgDeposit while chain is halted")
	}

	nativeTxFee := h.mgr.Keeper().GetNativeTxFee(ctx)
	gas := common.NewCoin(common.BaseNative, nativeTxFee)
	gasInCacao := gas
	gasFee, err := gas.Native()
	if err != nil {
		return nil, fmt.Errorf("fail to get gas fee: %w", err)
	}

	signer := msg.GetSigners()[0]
	asset := msg.Coins[0].Asset
	// initialize with empty coins
	coins := cosmos.Coins{}
	from, err := common.NewAddress(signer.String(), version)
	if err != nil {
		return nil, fmt.Errorf("fail to get from address: %w", err)
	}

	if asset.IsTradeAsset() {
		amountRequired := msg.Coins[0].Amount
		// --- If there is not enough CACAO in account to pay gas try to use trade asset as gas
		if !h.mgr.Keeper().HasCoins(ctx, signer, cosmos.NewCoins(gasFee)) {
			// Fetch Native asset gas fee for the sent trade asset
			if gas, err = fetchGasCoins(ctx, h.mgr, msg.Coins); err != nil {
				return nil, cosmos.ErrInsufficientCoins(err, "insufficient funds to pay gas")
			}
			// Add gas fee amount in trade asset to the amount required
			amountRequired = amountRequired.Add(gas.Amount)
			// No gas is paid in native asset, it will be swapped from trade asset to cacao
			gasFee.Amount = cosmos.NewInt(0)
		}
		// Verify sender has enough trade asset balance
		balance := h.mgr.TradeAccountManager().BalanceOf(ctx, asset, msg.Signer)
		if amountRequired.GT(balance) {
			ctx.Logger().Debug("TradeAccountManager", "signer", msg.Signer, "have", balance, "needed", amountRequired, "asset", asset)
			// Spam protection - if wallet has not enough asset to pay gas, deduct the whole amount (which is less than gas)
			// swap it to reserve
			if !balance.IsZero() {
				gas.Amount = balance
				_, _ = swapGas(ctx, h.mgr, from, gas)
				if _, swapErr := swapGas(ctx, h.mgr, from, gas); swapErr != nil {
					ctx.Logger().Error("spam-confiscation swap failed", "err", swapErr, "asset", asset, "amount", balance)
				}
			}
			return nil, se.ErrInsufficientFunds
		}
	} else {
		coins, err = msg.Coins.Native()
		if err != nil {
			return nil, ErrInternal(err, "coins are not native to BASEChain")
		}

		// --- If there is not enough CACAO in account to pay gas try to use other coins as gas
		if !h.mgr.Keeper().HasCoins(ctx, signer, cosmos.NewCoins(gasFee)) {
			// Fetch any of the native coins sent to use as gas (swap for CACAO)
			if gas, err = fetchGasCoins(ctx, h.mgr, msg.Coins); err != nil {
				return nil, cosmos.ErrInsufficientCoins(err, "insufficient funds to pay gas")
			}
			// Convert again as gas asset has been changed
			gasFee, err = gas.Native()
			if err != nil {
				return nil, fmt.Errorf("fail to get gas fee: %w", err)
			}
		}
	}

	// Verify sender has enough funds.
	// 1. When asset is trade asset 'coins' is empty.
	// 2. When asset is trade asset and gas is paid in the trade asset, `gasFee` is also empty, making `totalCoins` empty.
	//    In this scenario, `HasCoins(...)` returns `true` — which is the desired behavior,
	//    as no coins are required from the wallet when gas is paid in the trade asset.
	totalCoins := cosmos.NewCoins(gasFee).Add(coins...)
	if !h.mgr.Keeper().HasCoins(ctx, signer, totalCoins) {
		if !gas.Asset.IsNativeBase() && !asset.IsTradeAsset() {
			// Spam protection: If a wallet cannot pay the full gas fee, its entire remaining asset balance is confiscated and
			// sent to the reserve as a spam deterrent. The transaction will still fail.
			balance := h.mgr.Keeper().GetBalance(ctx, signer)
			if !balance.IsZero() {
				gas.Amount = cosmos.NewUintFromBigInt(balance.AmountOf(gasFee.Denom).BigInt())
				if sendErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, ReserveName, common.NewCoins(gas)); sendErr != nil {
					ctx.Logger().Error("spam-confiscation send from account to module failed", "err", sendErr, "asset", asset, "amount", balance)
				}
			}
		}
		return nil, cosmos.ErrInsufficientCoins(nil, "insufficient funds")
	}

	memo, _ := ParseMemoWithMAYANames(ctx, h.mgr.Keeper(), msg.Memo) // ignore err
	if memo.IsOutbound() || memo.IsInternal() {
		return nil, fmt.Errorf("cannot send inbound an outbound or internal transaction")
	}

	newGas := gas

	// gas is not cacao
	if !gas.Asset.IsNativeBase() {
		if !asset.IsTradeAsset() {
			// if not a trade asset, send gas to asgard to be swapped for cacao
			if err = h.mgr.Keeper().SendFromAccountToModule(ctx, signer, AsgardName, common.NewCoins(gas)); err != nil {
				return nil, ErrInternal(err, "fail to send gas from account to Asgard")
			}
		}
		// swap to cacao
		newGas, err = swapGas(ctx, h.mgr, from, gas)
		if err != nil {
			return nil, fmt.Errorf("unable to swap gas (%s): %w", gas, err)
		}
		// add swapped fee in cacao to user account so it can be decucted as gas later
		if err = h.mgr.Keeper().SendFromModuleToAccount(ctx, AsgardName, signer, common.NewCoins(newGas)); err != nil {
			return nil, ErrInternal(err, "fail to send gas from account to Asgard")
		}
		ctx.Logger().Debug("swapped gas fee sent to asgard", "gas", gas, "newGas", newGas)
	}

	mayaGas := common.NoCoin
	mayaAutoBuyerGas := common.NoCoin
	// Only calculate percentages if the msg is not bond, otherwise send 100% to Reserve
	switch memo.GetType() {
	case TxBond, TxUnBond, TxLeave:
		// 100% of newGas goes to Reserve
	default:
		// Calculate Maya Fund and Maya Auto Buyer -->  gasFee = 89%, Maya Fund = 10%, Maya Auto Buyer = 1%
		newGas, mayaGas, mayaAutoBuyerGas = CalculateGasFeeDistribution(newGas, h.mgr)
	}
	ctx.Logger().Debug("calculated gas fee", "newGas", newGas, "mayaGas", mayaGas, "mayaAutoBuyerGas", mayaAutoBuyerGas)

	// send newGas to reserve
	sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, ReserveName, common.NewCoins(newGas))
	if sdkErr != nil {
		return nil, fmt.Errorf("unable to send gas to reserve: %w", sdkErr)
	}
	// send corresponding fees to Maya Fund
	if !mayaGas.IsEmpty() {
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, MayaFund, common.NewCoins(mayaGas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to maya fund: %w", sdkErr)
		}
	}
	// send corresponding fees to Maya Auto Buyer
	if !mayaAutoBuyerGas.IsEmpty() {
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, MayaAutoBuyerName, common.NewCoins(mayaAutoBuyerGas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to maya auto buyer: %w", sdkErr)
		}
	}

	handler := NewInternalHandler(h.mgr)

	var targetModule string
	switch memo.GetType() {
	case TxBond, TxUnBond, TxLeave:
		targetModule = BondName
	case TxReserve, TxMAYAName:
		targetModule = ReserveName
	default:
		targetModule = AsgardName
	}
	coinsInMsg := msg.Coins
	if !coinsInMsg.IsEmpty() && !coinsInMsg[0].Asset.IsTradeAsset() {
		// send funds to target module
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, targetModule, msg.Coins)
		if sdkErr != nil {
			return nil, sdkErr
		}
	}

	to, err := h.mgr.Keeper().GetModuleAddress(targetModule)
	if err != nil {
		return nil, fmt.Errorf("fail to get to address: %w", err)
	}

	hash := tmtypes.Tx(ctx.TxBytes()).Hash()
	txID, err := common.NewTxID(fmt.Sprintf("%X", hash))
	if err != nil {
		return nil, fmt.Errorf("fail to get tx hash: %w", err)
	}
	tx := common.NewTx(txID, from, to, coinsInMsg, common.Gas{gasInCacao}, msg.Memo)
	tx.Chain = common.BASEChain

	// construct msg from memo
	txIn := ObservedTx{Tx: tx}
	txInVoter := NewObservedTxVoter(txIn.Tx.ID, []ObservedTx{txIn})
	txInVoter.Height = ctx.BlockHeight() // While FinalisedHeight may be overwritten, Height records the consensus height
	txInVoter.FinalisedHeight = ctx.BlockHeight()
	txInVoter.Tx = txIn
	h.mgr.Keeper().SetObservedTxInVoter(ctx, txInVoter)
	m, txErr := processOneTxIn(ctx, h.mgr.GetVersion(), h.mgr.Keeper(), txIn, msg.Signer)
	if txErr != nil {
		ctx.Logger().Error("fail to process native inbound tx", "error", txErr.Error(), "tx hash", tx.ID.String())
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if newErr := refundTx(ctx, txIn, h.mgr, CodeInvalidMemo, txErr.Error(), targetModule); nil != newErr {
			return nil, newErr
		}

		return &cosmos.Result{}, nil
	}

	if err = validateOutboundMemoLength(m, txIn); err != nil {
		ctx.Logger().Error("outbound memo too long", "error", err, "tx hash", tx.ID.String())
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if newErr := refundTx(ctx, txIn, h.mgr, CodeInvalidMemo, err.Error(), targetModule); newErr != nil {
			return nil, ErrInternal(newErr, "fail to refund")
		}
		return &cosmos.Result{}, nil
	}

	// check if we've halted trading
	_, isSwap := m.(*MsgSwap)
	_, isAddLiquidity := m.(*MsgAddLiquidity)
	if isSwap || isAddLiquidity {
		if isSwap && isLiquidityAuction(ctx, h.mgr.Keeper()) {
			if newErr := refundTx(ctx, txIn, h.mgr, se.ErrUnauthorized.ABCICode(), "cannot swap, liquidity auction enabled", targetModule); nil != newErr {
				return nil, ErrInternal(newErr, "liquidity auction enabled, fail to refund")
			}
			return &cosmos.Result{}, nil
		}

		if h.mgr.Keeper().IsTradingHalt(ctx, m) || h.mgr.Keeper().RagnarokInProgress(ctx) {
			if txIn.Tx.Coins.IsEmpty() {
				return &cosmos.Result{}, nil
			}
			if newErr := refundTx(ctx, txIn, h.mgr, se.ErrUnauthorized.ABCICode(), "trading halted", targetModule); nil != newErr {
				return nil, ErrInternal(newErr, "trading is halted, fail to refund")
			}
			return &cosmos.Result{}, nil
		}
	}

	// if its a swap, send it to our queue for processing later
	if isSwap {
		msg, ok := m.(*MsgSwap)
		if ok {
			h.addSwap(ctx, *msg)
		}
		return &cosmos.Result{}, nil
	}

	result, err := handler(ctx, m)
	if err != nil {
		code := uint32(1)
		var e se.Error
		if errors.As(err, &e) {
			code = e.ABCICode()
		}
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if err = refundTx(ctx, txIn, h.mgr, code, err.Error(), targetModule); err != nil {
			return nil, fmt.Errorf("fail to refund tx: %w", err)
		}
		return &cosmos.Result{}, nil
	}
	// for those Memo that will not have outbound at all , set the observedTx to done
	if !memo.GetType().HasOutbound() {
		txInVoter.SetDone()
		h.mgr.Keeper().SetObservedTxInVoter(ctx, txInVoter)
	}
	return result, nil
}

func (h DepositHandler) validateV111(ctx cosmos.Context, msg MsgDeposit) error {
	if err := msg.ValidateBasicV1(); err != nil {
		return err
	}

	if len(msg.Coins) != 1 {
		return errors.New("only one coin is allowed")
	}

	// TODO on hard fork move to Coin.Valid() and call that from ValidateBasic
	if err := msg.Coins[0].Asset.Valid(); err != nil {
		return fmt.Errorf("invalid coin: %w", err)
	}

	return nil
}

func (h DepositHandler) handleV110(ctx cosmos.Context, msg MsgDeposit) (*cosmos.Result, error) {
	version := h.mgr.GetVersion()
	var haltHeight int64
	var err error

	// FIXME Remove when a more critical change in handler_deposit.go is made
	switch {
	case version.GTE(semver.MustParse(("1.105.0"))):
		haltHeight, err = h.mgr.Keeper().GetMimir(ctx, "HaltMAYAChain")
		if err != nil {
			return nil, fmt.Errorf("failed to get mimir setting: %w", err)
		}
	default:
		haltHeight, err = h.mgr.Keeper().GetMimir(ctx, "HaltTHORChain")
		if err != nil {
			return nil, fmt.Errorf("failed to get mimir setting: %w", err)
		}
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
		return nil, fmt.Errorf("fail to get gas fee: %w", err)
	}

	coins, err := msg.Coins.Native()
	if err != nil {
		return nil, ErrInternal(err, "coins are native to BASEChain")
	}

	totalCoins := cosmos.NewCoins(gasFee).Add(coins...)
	if !h.mgr.Keeper().HasCoins(ctx, msg.GetSigners()[0], totalCoins) {
		return nil, cosmos.ErrInsufficientCoins(err, "insufficient funds")
	}

	memo, _ := ParseMemoWithMAYANames(ctx, h.mgr.Keeper(), msg.Memo) // ignore err
	if memo.IsOutbound() || memo.IsInternal() {
		return nil, fmt.Errorf("cannot send inbound an outbound or internal transaction")
	}

	// Only calculate percentages if the msg is not bond, otherwise send 100% to Reserve
	switch memo.GetType() {
	case TxBond, TxUnBond, TxLeave:
		// send gas to reserve
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, msg.GetSigners()[0], ReserveName, common.NewCoins(gas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to reserve: %w", sdkErr)
		}
	default:
		// Calculate Maya Fund -->  gasFee = 90%, Maya Fund = 10%
		newGas, mayaGas, _ := CalculateGasFeeDistribution(gas, h.mgr)

		// send gas to reserve
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, msg.GetSigners()[0], ReserveName, common.NewCoins(newGas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to reserve: %w", sdkErr)
		}

		// send corresponding fees to Maya Fund
		sdkErr = h.mgr.Keeper().SendFromAccountToModule(ctx, msg.GetSigners()[0], MayaFund, common.NewCoins(mayaGas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to maya fund: %w", sdkErr)
		}

	}

	hash := tmtypes.Tx(ctx.TxBytes()).Hash()
	txID, err := common.NewTxID(fmt.Sprintf("%X", hash))
	if err != nil {
		return nil, fmt.Errorf("fail to get tx hash: %w", err)
	}
	from, err := common.NewAddress(msg.GetSigners()[0].String(), version)
	if err != nil {
		return nil, fmt.Errorf("fail to get from address: %w", err)
	}

	handler := NewInternalHandler(h.mgr)

	var targetModule string
	switch memo.GetType() {
	case TxBond, TxUnBond, TxLeave:
		targetModule = BondName
	case TxReserve, TxMAYAName:
		targetModule = ReserveName
	default:
		targetModule = AsgardName
	}
	coinsInMsg := msg.Coins
	if !coinsInMsg.IsEmpty() {
		// send funds to target module
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, msg.GetSigners()[0], targetModule, msg.Coins)
		if sdkErr != nil {
			return nil, sdkErr
		}
	}

	to, err := h.mgr.Keeper().GetModuleAddress(targetModule)
	if err != nil {
		return nil, fmt.Errorf("fail to get to address: %w", err)
	}

	tx := common.NewTx(txID, from, to, coinsInMsg, common.Gas{gas}, msg.Memo)
	tx.Chain = common.BASEChain

	// construct msg from memo
	txIn := ObservedTx{Tx: tx}
	txInVoter := NewObservedTxVoter(txIn.Tx.ID, []ObservedTx{txIn})
	txInVoter.Height = ctx.BlockHeight() // While FinalisedHeight may be overwritten, Height records the consensus height
	txInVoter.FinalisedHeight = ctx.BlockHeight()
	txInVoter.Tx = txIn
	h.mgr.Keeper().SetObservedTxInVoter(ctx, txInVoter)
	m, txErr := processOneTxIn(ctx, h.mgr.GetVersion(), h.mgr.Keeper(), txIn, msg.Signer)
	if txErr != nil {
		ctx.Logger().Error("fail to process native inbound tx", "error", txErr.Error(), "tx hash", tx.ID.String())
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if newErr := refundTx(ctx, txIn, h.mgr, CodeInvalidMemo, txErr.Error(), targetModule); nil != newErr {
			return nil, newErr
		}

		return &cosmos.Result{}, nil
	}

	// check if we've halted trading
	_, isSwap := m.(*MsgSwap)
	_, isAddLiquidity := m.(*MsgAddLiquidity)
	if isSwap || isAddLiquidity {
		if isSwap && isLiquidityAuction(ctx, h.mgr.Keeper()) {
			if newErr := refundTx(ctx, txIn, h.mgr, se.ErrUnauthorized.ABCICode(), "cannot swap, liquidity auction enabled", targetModule); nil != newErr {
				return nil, ErrInternal(newErr, "liquidity auction enabled, fail to refund")
			}
			return &cosmos.Result{}, nil
		}

		if isTradingHalt_deprecated(ctx, m, h.mgr) || h.mgr.Keeper().RagnarokInProgress(ctx) {
			if txIn.Tx.Coins.IsEmpty() {
				return &cosmos.Result{}, nil
			}
			if newErr := refundTx(ctx, txIn, h.mgr, se.ErrUnauthorized.ABCICode(), "trading halted", targetModule); nil != newErr {
				return nil, ErrInternal(newErr, "trading is halted, fail to refund")
			}
			return &cosmos.Result{}, nil
		}
	}

	// if its a swap, send it to our queue for processing later
	if isSwap {
		msg, ok := m.(*MsgSwap)
		if ok {
			h.addSwap(ctx, *msg)
		}
		return &cosmos.Result{}, nil
	}

	result, err := handler(ctx, m)
	if err != nil {
		code := uint32(1)
		var e se.Error
		if errors.As(err, &e) {
			code = e.ABCICode()
		}
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if err = refundTx(ctx, txIn, h.mgr, code, err.Error(), targetModule); err != nil {
			return nil, fmt.Errorf("fail to refund tx: %w", err)
		}
		return &cosmos.Result{}, nil
	}
	// for those Memo that will not have outbound at all , set the observedTx to done
	if !memo.GetType().HasOutbound() {
		txInVoter.SetDone()
		h.mgr.Keeper().SetObservedTxInVoter(ctx, txInVoter)
	}
	return result, nil
}

func (h DepositHandler) handleV90(ctx cosmos.Context, msg MsgDeposit) (*cosmos.Result, error) {
	version := h.mgr.GetVersion()
	var haltHeight int64
	var err error

	// FIXME Remove when a more critical change in handler_deposit.go is made
	switch {
	case version.GTE(semver.MustParse(("1.105.0"))):
		haltHeight, err = h.mgr.Keeper().GetMimir(ctx, "HaltMAYAChain")
		if err != nil {
			return nil, fmt.Errorf("failed to get mimir setting: %w", err)
		}
	default:
		haltHeight, err = h.mgr.Keeper().GetMimir(ctx, "HaltTHORChain")
		if err != nil {
			return nil, fmt.Errorf("failed to get mimir setting: %w", err)
		}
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
		return nil, fmt.Errorf("fail to get gas fee: %w", err)
	}

	coins, err := msg.Coins.Native()
	if err != nil {
		return nil, ErrInternal(err, "coins are native to BASEChain")
	}

	totalCoins := cosmos.NewCoins(gasFee).Add(coins...)
	if !h.mgr.Keeper().HasCoins(ctx, msg.GetSigners()[0], totalCoins) {
		return nil, cosmos.ErrInsufficientCoins(err, "insufficient funds")
	}

	memo, _ := ParseMemoWithMAYANames(ctx, h.mgr.Keeper(), msg.Memo) // ignore err
	if memo.IsOutbound() || memo.IsInternal() {
		return nil, fmt.Errorf("cannot send inbound an outbound or internal transaction")
	}

	// Only calculate percentages if the msg is not bond, otherwise send 100% to Reserve
	switch memo.GetType() {
	case TxBond, TxUnBond, TxLeave:
		// send gas to reserve
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, msg.GetSigners()[0], ReserveName, common.NewCoins(gas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to reserve: %w", sdkErr)
		}
	default:
		// Calculate Maya Fund -->  gasFee = 90%, Maya Fund = 10%
		newGas, mayaGas, _ := CalculateGasFeeDistribution(gas, h.mgr)

		// send gas to reserve
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, msg.GetSigners()[0], ReserveName, common.NewCoins(newGas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to reserve: %w", sdkErr)
		}

		// send corresponding fees to Maya Fund
		sdkErr = h.mgr.Keeper().SendFromAccountToModule(ctx, msg.GetSigners()[0], MayaFund, common.NewCoins(mayaGas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to maya fund: %w", sdkErr)
		}

	}

	hash := tmtypes.Tx(ctx.TxBytes()).Hash()
	txID, err := common.NewTxID(fmt.Sprintf("%X", hash))
	if err != nil {
		return nil, fmt.Errorf("fail to get tx hash: %w", err)
	}
	from, err := common.NewAddress(msg.GetSigners()[0].String(), h.mgr.Keeper().GetVersion())
	if err != nil {
		return nil, fmt.Errorf("fail to get from address: %w", err)
	}

	handler := NewInternalHandler(h.mgr)

	var targetModule string
	switch memo.GetType() {
	case TxBond, TxUnBond, TxLeave:
		targetModule = BondName
	case TxReserve, TxMAYAName:
		targetModule = ReserveName
	default:
		targetModule = AsgardName
	}
	coinsInMsg := msg.Coins
	if !coinsInMsg.IsEmpty() {
		// send funds to target module
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, msg.GetSigners()[0], targetModule, msg.Coins)
		if sdkErr != nil {
			return nil, sdkErr
		}
	}

	to, err := h.mgr.Keeper().GetModuleAddress(targetModule)
	if err != nil {
		return nil, fmt.Errorf("fail to get to address: %w", err)
	}

	tx := common.NewTx(txID, from, to, coinsInMsg, common.Gas{gas}, msg.Memo)
	tx.Chain = common.BASEChain

	// construct msg from memo
	txIn := ObservedTx{Tx: tx}
	txInVoter := NewObservedTxVoter(txIn.Tx.ID, []ObservedTx{txIn})
	activeNodes, err := h.mgr.Keeper().ListActiveValidators(ctx)
	if err != nil {
		return nil, fmt.Errorf("fail to get all active nodes: %w", err)
	}
	for _, node := range activeNodes {
		txInVoter.Add(txIn, node.NodeAddress)
	}
	txInVoter.FinalisedHeight = ctx.BlockHeight()
	txInVoter.Tx = txInVoter.GetTx(activeNodes)
	h.mgr.Keeper().SetObservedTxInVoter(ctx, txInVoter)
	m, txErr := processOneTxIn(ctx, h.mgr.GetVersion(), h.mgr.Keeper(), txIn, msg.Signer)
	if txErr != nil {
		ctx.Logger().Error("fail to process native inbound tx", "error", txErr.Error(), "tx hash", tx.ID.String())
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if newErr := refundTx(ctx, txIn, h.mgr, CodeInvalidMemo, txErr.Error(), targetModule); nil != newErr {
			return nil, newErr
		}

		return &cosmos.Result{}, nil
	}

	// check if we've halted trading
	_, isSwap := m.(*MsgSwap)
	_, isAddLiquidity := m.(*MsgAddLiquidity)
	if isSwap || isAddLiquidity {
		if isSwap && isLiquidityAuction(ctx, h.mgr.Keeper()) {
			if newErr := refundTx(ctx, txIn, h.mgr, se.ErrUnauthorized.ABCICode(), "cannot swap, liquidity auction enabled", targetModule); nil != newErr {
				return nil, ErrInternal(newErr, "liquidity auction enabled, fail to refund")
			}
			return &cosmos.Result{}, nil
		}

		if isTradingHalt_deprecated(ctx, m, h.mgr) || h.mgr.Keeper().RagnarokInProgress(ctx) {
			if txIn.Tx.Coins.IsEmpty() {
				return &cosmos.Result{}, nil
			}
			if newErr := refundTx(ctx, txIn, h.mgr, se.ErrUnauthorized.ABCICode(), "trading halted", targetModule); nil != newErr {
				return nil, ErrInternal(newErr, "trading is halted, fail to refund")
			}
			return &cosmos.Result{}, nil
		}
	}

	// if its a swap, send it to our queue for processing later
	if isSwap {
		msg, ok := m.(*MsgSwap)
		if ok {
			h.addSwap(ctx, *msg)
		}
		return &cosmos.Result{}, nil
	}

	result, err := handler(ctx, m)
	if err != nil {
		code := uint32(1)
		var e se.Error
		if errors.As(err, &e) {
			code = e.ABCICode()
		}
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if err = refundTx(ctx, txIn, h.mgr, code, err.Error(), targetModule); err != nil {
			return nil, fmt.Errorf("fail to refund tx: %w", err)
		}
		return &cosmos.Result{}, nil
	}
	// for those Memo that will not have outbound at all , set the observedTx to done
	if !memo.GetType().HasOutbound() {
		txInVoter.SetDone()
		h.mgr.Keeper().SetObservedTxInVoter(ctx, txInVoter)
	}
	return result, nil
}

func (h DepositHandler) validateV1(ctx cosmos.Context, msg MsgDeposit) error {
	return msg.ValidateBasic()
}

func (h DepositHandler) addSwapV65(ctx cosmos.Context, msg MsgSwap) {
	amt := cosmos.ZeroUint()
	swapSourceAsset := msg.Tx.Coins[0].Asset
	if !msg.AffiliateBasisPoints.IsZero() && msg.AffiliateAddress.IsChain(common.BASEChain, h.mgr.GetVersion()) {
		amt = common.GetSafeShare(
			msg.AffiliateBasisPoints,
			cosmos.NewUint(10000),
			msg.Tx.Coins[0].Amount,
		)
		msg.Tx.Coins[0].Amount = common.SafeSub(msg.Tx.Coins[0].Amount, amt)
	}

	if err := h.mgr.Keeper().SetSwapQueueItem(ctx, msg, 0); err != nil {
		ctx.Logger().Error("fail to add swap to queue", "error", err)
	}

	if !amt.IsZero() {
		toAddress, err := msg.AffiliateAddress.AccAddress()
		if err != nil {
			ctx.Logger().Error("fail to convert address into AccAddress", "msg", msg.AffiliateAddress, "error", err)
			return
		}
		// since native transaction fee has been charged to inbound from address, thus for affiliated fee , the network doesn't need to charge it again
		coin := common.NewCoin(swapSourceAsset, amt)
		sdkErr := h.mgr.Keeper().SendFromModuleToAccount(ctx, AsgardName, toAddress, common.NewCoins(coin))
		if sdkErr != nil {
			ctx.Logger().Error("fail to send native asset to affiliate", "msg", msg.AffiliateAddress, "error", err, "asset", swapSourceAsset)
		}
	}
}

func (h DepositHandler) handleV123(ctx cosmos.Context, msg MsgDeposit) (*cosmos.Result, error) {
	version := h.mgr.GetVersion()
	var haltHeight int64
	var err error

	haltHeight, err = h.mgr.Keeper().GetMimir(ctx, "HaltMAYAChain")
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
		return nil, fmt.Errorf("fail to get gas fee: %w", err)
	}

	if msg.Coins[0].Asset.IsTradeAsset() {
		balance := h.mgr.TradeAccountManager().BalanceOf(ctx, msg.Coins[0].Asset, msg.Signer)
		if msg.Coins[0].Amount.GT(balance) {
			ctx.Logger().Info("TradeAccountManager", "signer", msg.Signer, "have", balance, "needed", msg.Coins[0].Amount, "asset", msg.Coins[0].Asset)
			return nil, se.ErrInsufficientFunds
		}
		if !h.mgr.Keeper().HasCoins(ctx, msg.GetSigners()[0], cosmos.NewCoins(gasFee)) {
			return nil, cosmos.ErrInsufficientCoins(err, "insufficient funds")
		}
	} else {
		var coins cosmos.Coins
		coins, err = msg.Coins.Native()
		if err != nil {
			return nil, ErrInternal(err, "coins are not native to MAYAChain")
		}

		totalCoins := cosmos.NewCoins(gasFee).Add(coins...)
		if !h.mgr.Keeper().HasCoins(ctx, msg.GetSigners()[0], totalCoins) {
			return nil, cosmos.ErrInsufficientCoins(err, "insufficient funds")
		}
	}

	memo, _ := ParseMemoWithMAYANames(ctx, h.mgr.Keeper(), msg.Memo) // ignore err
	if memo.IsOutbound() || memo.IsInternal() {
		return nil, fmt.Errorf("cannot send inbound an outbound or internal transaction")
	}

	// Only calculate percentages if the msg is not bond, otherwise send 100% to Reserve
	switch memo.GetType() {
	case TxBond, TxUnBond, TxLeave:
		// send gas to reserve
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, msg.GetSigners()[0], ReserveName, common.NewCoins(gas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to reserve: %w", sdkErr)
		}
	default:
		// Calculate Maya Fund -->  gasFee = 90%, Maya Fund = 10%
		newGas, mayaGas, _ := CalculateGasFeeDistribution(gas, h.mgr)

		// send gas to reserve
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, msg.GetSigners()[0], ReserveName, common.NewCoins(newGas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to reserve: %w", sdkErr)
		}

		// send corresponding fees to Maya Fund
		sdkErr = h.mgr.Keeper().SendFromAccountToModule(ctx, msg.GetSigners()[0], MayaFund, common.NewCoins(mayaGas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to maya fund: %w", sdkErr)
		}

	}

	hash := tmtypes.Tx(ctx.TxBytes()).Hash()
	txID, err := common.NewTxID(fmt.Sprintf("%X", hash))
	if err != nil {
		return nil, fmt.Errorf("fail to get tx hash: %w", err)
	}
	from, err := common.NewAddress(msg.GetSigners()[0].String(), version)
	if err != nil {
		return nil, fmt.Errorf("fail to get from address: %w", err)
	}

	handler := NewInternalHandler(h.mgr)

	var targetModule string
	switch memo.GetType() {
	case TxBond, TxUnBond, TxLeave:
		targetModule = BondName
	case TxReserve, TxMAYAName:
		targetModule = ReserveName
	default:
		targetModule = AsgardName
	}
	coinsInMsg := msg.Coins
	if !coinsInMsg.IsEmpty() && !coinsInMsg[0].Asset.IsTradeAsset() {
		// send funds to target module
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, msg.GetSigners()[0], targetModule, msg.Coins)
		if sdkErr != nil {
			return nil, sdkErr
		}
	}

	to, err := h.mgr.Keeper().GetModuleAddress(targetModule)
	if err != nil {
		return nil, fmt.Errorf("fail to get to address: %w", err)
	}

	tx := common.NewTx(txID, from, to, coinsInMsg, common.Gas{gas}, msg.Memo)
	tx.Chain = common.BASEChain

	// construct msg from memo
	txIn := ObservedTx{Tx: tx}
	txInVoter := NewObservedTxVoter(txIn.Tx.ID, []ObservedTx{txIn})
	txInVoter.Height = ctx.BlockHeight() // While FinalisedHeight may be overwritten, Height records the consensus height
	txInVoter.FinalisedHeight = ctx.BlockHeight()
	txInVoter.Tx = txIn
	h.mgr.Keeper().SetObservedTxInVoter(ctx, txInVoter)
	m, txErr := processOneTxIn(ctx, h.mgr.GetVersion(), h.mgr.Keeper(), txIn, msg.Signer)
	if txErr != nil {
		ctx.Logger().Error("fail to process native inbound tx", "error", txErr.Error(), "tx hash", tx.ID.String())
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if newErr := refundTx(ctx, txIn, h.mgr, CodeInvalidMemo, txErr.Error(), targetModule); nil != newErr {
			return nil, newErr
		}

		return &cosmos.Result{}, nil
	}

	// check if we've halted trading
	_, isSwap := m.(*MsgSwap)
	_, isAddLiquidity := m.(*MsgAddLiquidity)
	if isSwap || isAddLiquidity {
		if isSwap && isLiquidityAuction(ctx, h.mgr.Keeper()) {
			if newErr := refundTx(ctx, txIn, h.mgr, se.ErrUnauthorized.ABCICode(), "cannot swap, liquidity auction enabled", targetModule); nil != newErr {
				return nil, ErrInternal(newErr, "liquidity auction enabled, fail to refund")
			}
			return &cosmos.Result{}, nil
		}

		if isTradingHalt_deprecated(ctx, m, h.mgr) || h.mgr.Keeper().RagnarokInProgress(ctx) {
			if txIn.Tx.Coins.IsEmpty() {
				return &cosmos.Result{}, nil
			}
			if newErr := refundTx(ctx, txIn, h.mgr, se.ErrUnauthorized.ABCICode(), "trading halted", targetModule); nil != newErr {
				return nil, ErrInternal(newErr, "trading is halted, fail to refund")
			}
			return &cosmos.Result{}, nil
		}
	}

	// if its a swap, send it to our queue for processing later
	if isSwap {
		msg, ok := m.(*MsgSwap)
		if ok {
			h.addSwap(ctx, *msg)
		}
		return &cosmos.Result{}, nil
	}

	result, err := handler(ctx, m)
	if err != nil {
		code := uint32(1)
		var e se.Error
		if errors.As(err, &e) {
			code = e.ABCICode()
		}
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if err = refundTx(ctx, txIn, h.mgr, code, err.Error(), targetModule); err != nil {
			return nil, fmt.Errorf("fail to refund tx: %w", err)
		}
		return &cosmos.Result{}, nil
	}
	// for those Memo that will not have outbound at all , set the observedTx to done
	if !memo.GetType().HasOutbound() {
		txInVoter.SetDone()
		h.mgr.Keeper().SetObservedTxInVoter(ctx, txInVoter)
	}
	return result, nil
}

func (h DepositHandler) handleV124(ctx cosmos.Context, msg MsgDeposit) (*cosmos.Result, error) {
	version := h.mgr.GetVersion()

	if h.mgr.Keeper().IsChainHalted(ctx, common.BASEChain) {
		return nil, fmt.Errorf("unable to use MsgDeposit while chain is halted")
	}

	nativeTxFee := h.mgr.Keeper().GetNativeTxFee(ctx)
	gas := common.NewCoin(common.BaseNative, nativeTxFee)
	gasInCacao := gas
	gasFee, err := gas.Native()
	if err != nil {
		return nil, fmt.Errorf("fail to get gas fee: %w", err)
	}

	signer := msg.GetSigners()[0]
	asset := msg.Coins[0].Asset
	// initialize with empty coins
	coins := cosmos.Coins{}
	from, err := common.NewAddress(signer.String(), version)
	if err != nil {
		return nil, fmt.Errorf("fail to get from address: %w", err)
	}

	if asset.IsTradeAsset() {
		amountRequired := msg.Coins[0].Amount
		// --- If there is not enough CACAO in account to pay gas try to use trade asset as gas
		if !h.mgr.Keeper().HasCoins(ctx, signer, cosmos.NewCoins(gasFee)) {
			// Fetch Native asset gas fee for the sent trade asset
			if gas, err = fetchGasCoins(ctx, h.mgr, msg.Coins); err != nil {
				return nil, cosmos.ErrInsufficientCoins(err, "insufficient funds to pay gas")
			}
			// Add gas fee amount in trade asset to the amount required
			amountRequired = amountRequired.Add(gas.Amount)
			// No gas is paid in native asset, it will be swapped from trade asset to cacao
			gasFee.Amount = cosmos.NewInt(0)
		}
		// Verify sender has enough trade asset balance
		balance := h.mgr.TradeAccountManager().BalanceOf(ctx, asset, msg.Signer)
		if amountRequired.GT(balance) {
			ctx.Logger().Debug("TradeAccountManager", "signer", msg.Signer, "have", balance, "needed", amountRequired, "asset", asset)
			// Spam protection - if wallet has not enough asset to pay gas, deduct the whole amount (which is less than gas)
			// swap it to reserve
			if !balance.IsZero() {
				gas.Amount = balance
				_, _ = swapGas(ctx, h.mgr, from, gas)
				if _, swapErr := swapGas(ctx, h.mgr, from, gas); swapErr != nil {
					ctx.Logger().Error("spam-confiscation swap failed", "err", swapErr, "asset", asset, "amount", balance)
				}
			}
			return nil, se.ErrInsufficientFunds
		}
	} else {
		coins, err = msg.Coins.Native()
		if err != nil {
			return nil, ErrInternal(err, "coins are not native to BASEChain")
		}

		// --- If there is not enough CACAO in account to pay gas try to use other coins as gas
		if !h.mgr.Keeper().HasCoins(ctx, signer, cosmos.NewCoins(gasFee)) {
			// Fetch any of the native coins sent to use as gas (swap for CACAO)
			if gas, err = fetchGasCoins(ctx, h.mgr, msg.Coins); err != nil {
				return nil, cosmos.ErrInsufficientCoins(err, "insufficient funds to pay gas")
			}
			// Convert again as gas asset has been changed
			gasFee, err = gas.Native()
			if err != nil {
				return nil, fmt.Errorf("fail to get gas fee: %w", err)
			}
		}
	}

	// Verify sender has enough funds.
	// 1. When asset is trade asset 'coins' is empty.
	// 2. When asset is trade asset and gas is paid in the trade asset, `gasFee` is also empty, making `totalCoins` empty.
	//    In this scenario, `HasCoins(...)` returns `true` — which is the desired behavior,
	//    as no coins are required from the wallet when gas is paid in the trade asset.
	totalCoins := cosmos.NewCoins(gasFee).Add(coins...)
	if !h.mgr.Keeper().HasCoins(ctx, signer, totalCoins) {
		if !gas.Asset.IsNativeBase() && !asset.IsTradeAsset() {
			// Spam protection: If a wallet cannot pay the full gas fee, its entire remaining asset balance is confiscated and
			// sent to the reserve as a spam deterrent. The transaction will still fail.
			balance := h.mgr.Keeper().GetBalance(ctx, signer)
			if !balance.IsZero() {
				gas.Amount = cosmos.NewUintFromBigInt(balance.AmountOf(gasFee.Denom).BigInt())
				if sendErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, ReserveName, common.NewCoins(gas)); sendErr != nil {
					ctx.Logger().Error("spam-confiscation send from account to module failed", "err", sendErr, "asset", asset, "amount", balance)
				}
			}
		}
		return nil, cosmos.ErrInsufficientCoins(nil, "insufficient funds")
	}

	memo, _ := ParseMemoWithMAYANames(ctx, h.mgr.Keeper(), msg.Memo) // ignore err
	if memo.IsOutbound() || memo.IsInternal() {
		return nil, fmt.Errorf("cannot send inbound an outbound or internal transaction")
	}

	newGas := gas

	// gas is not cacao
	if !gas.Asset.IsNativeBase() {
		if !asset.IsTradeAsset() {
			// if not a trade asset, send gas to asgard to be swapped for cacao
			if err = h.mgr.Keeper().SendFromAccountToModule(ctx, signer, AsgardName, common.NewCoins(gas)); err != nil {
				return nil, ErrInternal(err, "fail to send gas from account to Asgard")
			}
		}
		// swap to cacao
		newGas, err = swapGas(ctx, h.mgr, from, gas)
		if err != nil {
			return nil, fmt.Errorf("unable to swap gas (%s): %w", gas, err)
		}
		// add swapped fee in cacao to user account so it can be decucted as gas later
		if err = h.mgr.Keeper().SendFromModuleToAccount(ctx, AsgardName, signer, common.NewCoins(newGas)); err != nil {
			return nil, ErrInternal(err, "fail to send gas from account to Asgard")
		}
		ctx.Logger().Debug("swapped gas fee sent to asgard", "gas", gas, "newGas", newGas)
	}

	mayaGas := common.NoCoin
	// Only calculate percentages if the msg is not bond, otherwise send 100% to Reserve
	switch memo.GetType() {
	case TxBond, TxUnBond, TxLeave:
		// 100% of newGas goes to Reserve
	default:
		// Calculate Maya Fund -->  gasFee = 90%, Maya Fund = 10%
		newGas, mayaGas, _ = CalculateGasFeeDistribution(newGas, h.mgr)
	}
	ctx.Logger().Debug("calculated gas fee", "newGas", newGas, "mayaGas", mayaGas)

	// send newGas to reserve
	sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, ReserveName, common.NewCoins(newGas))
	if sdkErr != nil {
		return nil, fmt.Errorf("unable to send gas to reserve: %w", sdkErr)
	}
	// send corresponding fees to Maya Fund
	if !mayaGas.IsEmpty() {
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, MayaFund, common.NewCoins(mayaGas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to maya fund: %w", sdkErr)
		}
	}

	handler := NewInternalHandler(h.mgr)

	var targetModule string
	switch memo.GetType() {
	case TxBond, TxUnBond, TxLeave:
		targetModule = BondName
	case TxReserve, TxMAYAName:
		targetModule = ReserveName
	default:
		targetModule = AsgardName
	}
	coinsInMsg := msg.Coins
	if !coinsInMsg.IsEmpty() && !coinsInMsg[0].Asset.IsTradeAsset() {
		// send funds to target module
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, targetModule, msg.Coins)
		if sdkErr != nil {
			return nil, sdkErr
		}
	}

	to, err := h.mgr.Keeper().GetModuleAddress(targetModule)
	if err != nil {
		return nil, fmt.Errorf("fail to get to address: %w", err)
	}

	hash := tmtypes.Tx(ctx.TxBytes()).Hash()
	txID, err := common.NewTxID(fmt.Sprintf("%X", hash))
	if err != nil {
		return nil, fmt.Errorf("fail to get tx hash: %w", err)
	}
	tx := common.NewTx(txID, from, to, coinsInMsg, common.Gas{gasInCacao}, msg.Memo)
	tx.Chain = common.BASEChain

	// construct msg from memo
	txIn := ObservedTx{Tx: tx}
	txInVoter := NewObservedTxVoter(txIn.Tx.ID, []ObservedTx{txIn})
	txInVoter.Height = ctx.BlockHeight() // While FinalisedHeight may be overwritten, Height records the consensus height
	txInVoter.FinalisedHeight = ctx.BlockHeight()
	txInVoter.Tx = txIn
	h.mgr.Keeper().SetObservedTxInVoter(ctx, txInVoter)
	m, txErr := processOneTxIn(ctx, h.mgr.GetVersion(), h.mgr.Keeper(), txIn, msg.Signer)
	if txErr != nil {
		ctx.Logger().Error("fail to process native inbound tx", "error", txErr.Error(), "tx hash", tx.ID.String())
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if newErr := refundTx(ctx, txIn, h.mgr, CodeInvalidMemo, txErr.Error(), targetModule); nil != newErr {
			return nil, newErr
		}

		return &cosmos.Result{}, nil
	}

	// check if we've halted trading
	_, isSwap := m.(*MsgSwap)
	_, isAddLiquidity := m.(*MsgAddLiquidity)
	if isSwap || isAddLiquidity {
		if isSwap && isLiquidityAuction(ctx, h.mgr.Keeper()) {
			if newErr := refundTx(ctx, txIn, h.mgr, se.ErrUnauthorized.ABCICode(), "cannot swap, liquidity auction enabled", targetModule); nil != newErr {
				return nil, ErrInternal(newErr, "liquidity auction enabled, fail to refund")
			}
			return &cosmos.Result{}, nil
		}

		if h.mgr.Keeper().IsTradingHalt(ctx, m) || h.mgr.Keeper().RagnarokInProgress(ctx) {
			if txIn.Tx.Coins.IsEmpty() {
				return &cosmos.Result{}, nil
			}
			if newErr := refundTx(ctx, txIn, h.mgr, se.ErrUnauthorized.ABCICode(), "trading halted", targetModule); nil != newErr {
				return nil, ErrInternal(newErr, "trading is halted, fail to refund")
			}
			return &cosmos.Result{}, nil
		}
	}

	// if its a swap, send it to our queue for processing later
	if isSwap {
		msg, ok := m.(*MsgSwap)
		if ok {
			h.addSwap(ctx, *msg)
		}
		return &cosmos.Result{}, nil
	}

	result, err := handler(ctx, m)
	if err != nil {
		code := uint32(1)
		var e se.Error
		if errors.As(err, &e) {
			code = e.ABCICode()
		}
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if err = refundTx(ctx, txIn, h.mgr, code, err.Error(), targetModule); err != nil {
			return nil, fmt.Errorf("fail to refund tx: %w", err)
		}
		return &cosmos.Result{}, nil
	}
	// for those Memo that will not have outbound at all , set the observedTx to done
	if !memo.GetType().HasOutbound() {
		txInVoter.SetDone()
		h.mgr.Keeper().SetObservedTxInVoter(ctx, txInVoter)
	}
	return result, nil
}

func (h DepositHandler) handleV129(ctx cosmos.Context, msg MsgDeposit) (*cosmos.Result, error) {
	version := h.mgr.GetVersion()

	if h.mgr.Keeper().IsChainHalted(ctx, common.BASEChain) {
		return nil, fmt.Errorf("unable to use MsgDeposit while chain is halted")
	}

	nativeTxFee := h.mgr.Keeper().GetNativeTxFee(ctx)
	gas := common.NewCoin(common.BaseNative, nativeTxFee)
	gasInCacao := gas
	gasFee, err := gas.Native()
	if err != nil {
		return nil, fmt.Errorf("fail to get gas fee: %w", err)
	}

	signer := msg.GetSigners()[0]
	asset := msg.Coins[0].Asset
	// initialize with empty coins
	coins := cosmos.Coins{}
	from, err := common.NewAddress(signer.String(), version)
	if err != nil {
		return nil, fmt.Errorf("fail to get from address: %w", err)
	}

	if asset.IsTradeAsset() {
		amountRequired := msg.Coins[0].Amount
		// --- If there is not enough CACAO in account to pay gas try to use trade asset as gas
		if !h.mgr.Keeper().HasCoins(ctx, signer, cosmos.NewCoins(gasFee)) {
			// Fetch Native asset gas fee for the sent trade asset
			if gas, err = fetchGasCoins(ctx, h.mgr, msg.Coins); err != nil {
				return nil, cosmos.ErrInsufficientCoins(err, "insufficient funds to pay gas")
			}
			// Add gas fee amount in trade asset to the amount required
			amountRequired = amountRequired.Add(gas.Amount)
			// No gas is paid in native asset, it will be swapped from trade asset to cacao
			gasFee.Amount = cosmos.NewInt(0)
		}
		// Verify sender has enough trade asset balance
		balance := h.mgr.TradeAccountManager().BalanceOf(ctx, asset, msg.Signer)
		if amountRequired.GT(balance) {
			ctx.Logger().Debug("TradeAccountManager", "signer", msg.Signer, "have", balance, "needed", amountRequired, "asset", asset)
			// Spam protection - if wallet has not enough asset to pay gas, deduct the whole amount (which is less than gas)
			// swap it to reserve
			if !balance.IsZero() {
				gas.Amount = balance
				_, _ = swapGas(ctx, h.mgr, from, gas)
				if _, swapErr := swapGas(ctx, h.mgr, from, gas); swapErr != nil {
					ctx.Logger().Error("spam-confiscation swap failed", "err", swapErr, "asset", asset, "amount", balance)
				}
			}
			return nil, se.ErrInsufficientFunds
		}
	} else {
		coins, err = msg.Coins.Native()
		if err != nil {
			return nil, ErrInternal(err, "coins are not native to BASEChain")
		}

		// --- If there is not enough CACAO in account to pay gas try to use other coins as gas
		if !h.mgr.Keeper().HasCoins(ctx, signer, cosmos.NewCoins(gasFee)) {
			// Fetch any of the native coins sent to use as gas (swap for CACAO)
			if gas, err = fetchGasCoins(ctx, h.mgr, msg.Coins); err != nil {
				return nil, cosmos.ErrInsufficientCoins(err, "insufficient funds to pay gas")
			}
			// Convert again as gas asset has been changed
			gasFee, err = gas.Native()
			if err != nil {
				return nil, fmt.Errorf("fail to get gas fee: %w", err)
			}
		}
	}

	// Verify sender has enough funds.
	// 1. When asset is trade asset 'coins' is empty.
	// 2. When asset is trade asset and gas is paid in the trade asset, `gasFee` is also empty, making `totalCoins` empty.
	//    In this scenario, `HasCoins(...)` returns `true` — which is the desired behavior,
	//    as no coins are required from the wallet when gas is paid in the trade asset.
	totalCoins := cosmos.NewCoins(gasFee).Add(coins...)
	if !h.mgr.Keeper().HasCoins(ctx, signer, totalCoins) {
		if !gas.Asset.IsNativeBase() && !asset.IsTradeAsset() {
			// Spam protection: If a wallet cannot pay the full gas fee, its entire remaining asset balance is confiscated and
			// sent to the reserve as a spam deterrent. The transaction will still fail.
			balance := h.mgr.Keeper().GetBalance(ctx, signer)
			if !balance.IsZero() {
				gas.Amount = cosmos.NewUintFromBigInt(balance.AmountOf(gasFee.Denom).BigInt())
				if sendErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, ReserveName, common.NewCoins(gas)); sendErr != nil {
					ctx.Logger().Error("spam-confiscation send from account to module failed", "err", sendErr, "asset", asset, "amount", balance)
				}
			}
		}
		return nil, cosmos.ErrInsufficientCoins(nil, "insufficient funds")
	}

	memo, _ := ParseMemoWithMAYANames(ctx, h.mgr.Keeper(), msg.Memo) // ignore err
	if memo.IsOutbound() || memo.IsInternal() {
		return nil, fmt.Errorf("cannot send inbound an outbound or internal transaction")
	}

	newGas := gas

	// gas is not cacao
	if !gas.Asset.IsNativeBase() {
		if !asset.IsTradeAsset() {
			// if not a trade asset, send gas to asgard to be swapped for cacao
			if err = h.mgr.Keeper().SendFromAccountToModule(ctx, signer, AsgardName, common.NewCoins(gas)); err != nil {
				return nil, ErrInternal(err, "fail to send gas from account to Asgard")
			}
		}
		// swap to cacao
		newGas, err = swapGas(ctx, h.mgr, from, gas)
		if err != nil {
			return nil, fmt.Errorf("unable to swap gas (%s): %w", gas, err)
		}
		// add swapped fee in cacao to user account so it can be decucted as gas later
		if err = h.mgr.Keeper().SendFromModuleToAccount(ctx, AsgardName, signer, common.NewCoins(newGas)); err != nil {
			return nil, ErrInternal(err, "fail to send gas from account to Asgard")
		}
		ctx.Logger().Debug("swapped gas fee sent to asgard", "gas", gas, "newGas", newGas)
	}

	mayaGas := common.NoCoin
	mayaAutoBuyerGas := common.NoCoin
	// Only calculate percentages if the msg is not bond, otherwise send 100% to Reserve
	switch memo.GetType() {
	case TxBond, TxUnBond, TxLeave, TxRebond:
		// 100% of newGas goes to Reserve
	default:
		// Calculate Maya Fund and Maya Auto Buyer -->  gasFee = 89%, Maya Fund = 10%, Maya Auto Buyer = 1%
		newGas, mayaGas, mayaAutoBuyerGas = CalculateGasFeeDistribution(newGas, h.mgr)
	}
	ctx.Logger().Debug("calculated gas fee", "newGas", newGas, "mayaGas", mayaGas, "mayaAutoBuyerGas", mayaAutoBuyerGas)

	// send newGas to reserve
	sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, ReserveName, common.NewCoins(newGas))
	if sdkErr != nil {
		return nil, fmt.Errorf("unable to send gas to reserve: %w", sdkErr)
	}
	// send corresponding fees to Maya Fund
	if !mayaGas.IsEmpty() {
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, MayaFund, common.NewCoins(mayaGas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to maya fund: %w", sdkErr)
		}
	}
	// send corresponding fees to Maya Auto Buyer
	if !mayaAutoBuyerGas.IsEmpty() {
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, MayaAutoBuyerName, common.NewCoins(mayaAutoBuyerGas))
		if sdkErr != nil {
			return nil, fmt.Errorf("unable to send gas to maya auto buyer: %w", sdkErr)
		}
	}

	handler := NewInternalHandler(h.mgr)

	var targetModule string
	switch memo.GetType() {
	case TxBond, TxUnBond, TxLeave, TxRebond:
		targetModule = BondName
	case TxReserve, TxMAYAName:
		targetModule = ReserveName
	default:
		targetModule = AsgardName
	}
	coinsInMsg := msg.Coins
	if !coinsInMsg.IsEmpty() && !coinsInMsg[0].Asset.IsTradeAsset() {
		// send funds to target module
		sdkErr := h.mgr.Keeper().SendFromAccountToModule(ctx, signer, targetModule, msg.Coins)
		if sdkErr != nil {
			return nil, sdkErr
		}
	}

	to, err := h.mgr.Keeper().GetModuleAddress(targetModule)
	if err != nil {
		return nil, fmt.Errorf("fail to get to address: %w", err)
	}

	hash := tmtypes.Tx(ctx.TxBytes()).Hash()
	txID, err := common.NewTxID(fmt.Sprintf("%X", hash))
	if err != nil {
		return nil, fmt.Errorf("fail to get tx hash: %w", err)
	}
	tx := common.NewTx(txID, from, to, coinsInMsg, common.Gas{gasInCacao}, msg.Memo)
	tx.Chain = common.BASEChain

	// construct msg from memo
	txIn := ObservedTx{Tx: tx}
	txInVoter := NewObservedTxVoter(txIn.Tx.ID, []ObservedTx{txIn})
	txInVoter.Height = ctx.BlockHeight() // While FinalisedHeight may be overwritten, Height records the consensus height
	txInVoter.FinalisedHeight = ctx.BlockHeight()
	txInVoter.Tx = txIn
	h.mgr.Keeper().SetObservedTxInVoter(ctx, txInVoter)
	m, txErr := processOneTxIn(ctx, h.mgr.GetVersion(), h.mgr.Keeper(), txIn, msg.Signer)
	if txErr != nil {
		ctx.Logger().Error("fail to process native inbound tx", "error", txErr.Error(), "tx hash", tx.ID.String())
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if newErr := refundTx(ctx, txIn, h.mgr, CodeInvalidMemo, txErr.Error(), targetModule); nil != newErr {
			return nil, newErr
		}

		return &cosmos.Result{}, nil
	}

	if err = validateOutboundMemoLength(m, txIn); err != nil {
		ctx.Logger().Error("outbound memo too long", "error", err, "tx hash", tx.ID.String())
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if newErr := refundTx(ctx, txIn, h.mgr, CodeInvalidMemo, err.Error(), targetModule); newErr != nil {
			return nil, ErrInternal(newErr, "fail to refund")
		}
		return &cosmos.Result{}, nil
	}

	// check if we've halted trading
	_, isSwap := m.(*MsgSwap)
	_, isAddLiquidity := m.(*MsgAddLiquidity)
	if isSwap || isAddLiquidity {
		if isSwap && isLiquidityAuction(ctx, h.mgr.Keeper()) {
			if newErr := refundTx(ctx, txIn, h.mgr, se.ErrUnauthorized.ABCICode(), "cannot swap, liquidity auction enabled", targetModule); nil != newErr {
				return nil, ErrInternal(newErr, "liquidity auction enabled, fail to refund")
			}
			return &cosmos.Result{}, nil
		}

		if h.mgr.Keeper().IsTradingHalt(ctx, m) || h.mgr.Keeper().RagnarokInProgress(ctx) {
			if txIn.Tx.Coins.IsEmpty() {
				return &cosmos.Result{}, nil
			}
			if newErr := refundTx(ctx, txIn, h.mgr, se.ErrUnauthorized.ABCICode(), "trading halted", targetModule); nil != newErr {
				return nil, ErrInternal(newErr, "trading is halted, fail to refund")
			}
			return &cosmos.Result{}, nil
		}
	}

	// if its a swap, send it to our queue for processing later
	if isSwap {
		msg, ok := m.(*MsgSwap)
		if ok {
			h.addSwap(ctx, *msg)
		}
		return &cosmos.Result{}, nil
	}

	result, err := handler(ctx, m)
	if err != nil {
		code := uint32(1)
		var e se.Error
		if errors.As(err, &e) {
			code = e.ABCICode()
		}
		if txIn.Tx.Coins.IsEmpty() {
			return &cosmos.Result{}, nil
		}
		if err = refundTx(ctx, txIn, h.mgr, code, err.Error(), targetModule); err != nil {
			return nil, fmt.Errorf("fail to refund tx: %w", err)
		}
		return &cosmos.Result{}, nil
	}
	// for those Memo that will not have outbound at all , set the observedTx to done
	if !memo.GetType().HasOutbound() {
		txInVoter.SetDone()
		h.mgr.Keeper().SetObservedTxInVoter(ctx, txInVoter)
	}
	return result, nil
}
