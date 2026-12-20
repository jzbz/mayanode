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
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

// DepositHandler is to process native messages on BASEChain
type DepositHandler struct {
	mgr Manager
}

// NewDepositHandler create a new instance of DepositHandler
func NewDepositHandler(mgr Manager) DepositHandler {
	return DepositHandler{
		mgr: mgr,
	}
}

// Run is the main entry of DepositHandler
func (h DepositHandler) Run(ctx cosmos.Context, m cosmos.Msg) (*cosmos.Result, error) {
	msg, ok := m.(*MsgDeposit)
	if !ok {
		return nil, errInvalidMessage
	}
	if err := h.validate(ctx, *msg); err != nil {
		ctx.Logger().Error("MsgDeposit failed validation", "error", err)
		return nil, err
	}
	result, err := h.handle(ctx, *msg)
	if err != nil {
		ctx.Logger().Error("fail to process MsgDeposit", "error", err)
		return nil, err
	}
	return result, nil
}

func (h DepositHandler) validate(ctx cosmos.Context, msg MsgDeposit) error {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.127.0")): // zoly/guard-out-memo-len
		return h.validateV127(ctx, msg, version)
	case version.GTE(semver.MustParse("1.111.0")):
		return h.validateV111(ctx, msg)
	case version.GTE(semver.MustParse("0.1.0")):
		return h.validateV1(ctx, msg)
	}
	return errInvalidVersion
}

func (h DepositHandler) validateV127(ctx cosmos.Context, msg MsgDeposit, version semver.Version) error {
	if err := msg.ValidateBasicVersioned(version); err != nil {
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

func (h DepositHandler) handle(ctx cosmos.Context, msg MsgDeposit) (*cosmos.Result, error) {
	ctx.Logger().Info("receive MsgDeposit", "from", msg.GetSigners()[0], "coins", msg.Coins, "memo", msg.Memo)
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // feat/zec-nu7: ZIP 316 Rev 2 memo limit
		return h.handleV136(ctx, msg, 0)
	case version.GTE(semver.MustParse("1.133.0")): // dedupe / auto-increment native txID per message
		return h.handleV133(ctx, msg, 0)
	case version.GTE(semver.MustParse("1.129.0")): // rebond
		return h.handleV129(ctx, msg)
	case version.GTE(semver.MustParse("1.127.0")): // zoly/guard-out-memo-len
		return h.handleV127(ctx, msg)
	case version.GTE(semver.MustParse("1.124.0")):
		return h.handleV124(ctx, msg)
	case version.GTE(semver.MustParse("1.123.0")): // trade-accounts
		return h.handleV123(ctx, msg)
	case version.GTE(semver.MustParse("1.110.0")):
		return h.handleV110(ctx, msg)
	case version.GTE(semver.MustParse("1.90.0")):
		return h.handleV90(ctx, msg)
	default:
		return nil, errInvalidVersion
	}
}

// handleV136 is handleV133 with the outbound memo limit taken from
// validateOutboundMemoLengthV136 (ZIP 316 Revision 2 shielded addresses).
func (h DepositHandler) handleV136(ctx cosmos.Context, msg MsgDeposit, idx uint16) (*cosmos.Result, error) {
	version := h.mgr.GetVersion()

	if h.mgr.Keeper().IsChainHalted(ctx, common.BASEChain) {
		return nil, fmt.Errorf("unable to use MsgDeposit while chain is halted")
	}

	// Resolve the native txID before any state is mutated (gas, module transfers),
	// so a collision retry can recurse without double-charging.
	hash := tmtypes.Tx(ctx.TxBytes()).Hash()
	txID, err := common.NewTxID(fmt.Sprintf("%X", hash))
	if idx > 0 {
		// A multi-message tx shares one tx hash, so give each
		// message its own txID (and thus its own ObservedTxInVoter) instead of
		// letting later messages overwrite the voter of earlier ones.
		ctx.Logger().Info("auto-increment txid", "idx", idx, "hash", fmt.Sprintf("%X", hash))
		txID, err = common.NewTxID(fmt.Sprintf("%X-%d", hash, idx))
	}
	if err != nil {
		return nil, fmt.Errorf("fail to get tx hash: %w", err)
	}
	// Never let a MsgDeposit reuse a txID that already has a voter.
	existingVoter, err := h.mgr.Keeper().GetObservedTxInVoter(ctx, txID)
	if err != nil {
		ctx.Logger().Error("GetObservedTxInVoter error", "idx", idx, "txID", txID.String(), "error", err)
		return nil, fmt.Errorf("fail to get existing voter: %w", err)
	}
	if len(existingVoter.Txs) > 0 {
		ctx.Logger().Info("txid collision detected, retrying with auto-incremented idx", "txID", txID.String(), "existingTxs", len(existingVoter.Txs), "idx", idx)
		maxRetries := uint16(h.mgr.Keeper().GetConfigInt64(ctx, constants.MaxDepositTxIDRetries))
		if idx >= maxRetries {
			return nil, fmt.Errorf("txid: %s already exist after max retries (%d)", txID.String(), maxRetries)
		}
		return h.handleV136(ctx, msg, idx+1)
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

	if err = validateOutboundMemoLengthV136(m, txIn, h.mgr.GetVersion(), zecSaplingOutputsDisabled(ctx, h.mgr.Keeper(), h.mgr.GetVersion())); err != nil {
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

func (h DepositHandler) handleV133(ctx cosmos.Context, msg MsgDeposit, idx uint16) (*cosmos.Result, error) {
	version := h.mgr.GetVersion()

	if h.mgr.Keeper().IsChainHalted(ctx, common.BASEChain) {
		return nil, fmt.Errorf("unable to use MsgDeposit while chain is halted")
	}

	// Resolve the native txID before any state is mutated (gas, module transfers),
	// so a collision retry can recurse without double-charging.
	hash := tmtypes.Tx(ctx.TxBytes()).Hash()
	txID, err := common.NewTxID(fmt.Sprintf("%X", hash))
	if idx > 0 {
		// A multi-message tx shares one tx hash, so give each
		// message its own txID (and thus its own ObservedTxInVoter) instead of
		// letting later messages overwrite the voter of earlier ones.
		ctx.Logger().Info("auto-increment txid", "idx", idx, "hash", fmt.Sprintf("%X", hash))
		txID, err = common.NewTxID(fmt.Sprintf("%X-%d", hash, idx))
	}
	if err != nil {
		return nil, fmt.Errorf("fail to get tx hash: %w", err)
	}
	// Never let a MsgDeposit reuse a txID that already has a voter.
	existingVoter, err := h.mgr.Keeper().GetObservedTxInVoter(ctx, txID)
	if err != nil {
		ctx.Logger().Error("GetObservedTxInVoter error", "idx", idx, "txID", txID.String(), "error", err)
		return nil, fmt.Errorf("fail to get existing voter: %w", err)
	}
	if len(existingVoter.Txs) > 0 {
		ctx.Logger().Info("txid collision detected, retrying with auto-incremented idx", "txID", txID.String(), "existingTxs", len(existingVoter.Txs), "idx", idx)
		maxRetries := uint16(h.mgr.Keeper().GetConfigInt64(ctx, constants.MaxDepositTxIDRetries))
		if idx >= maxRetries {
			return nil, fmt.Errorf("txid: %s already exist after max retries (%d)", txID.String(), maxRetries)
		}
		return h.handleV133(ctx, msg, idx+1)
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

func (h DepositHandler) addSwap(ctx cosmos.Context, msg MsgSwap) {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.112.0")):
		h.addSwapV112(ctx, msg)
	case version.GTE(semver.MustParse("0.65.0")):
		h.addSwapV65(ctx, msg)
	}
}

func (h DepositHandler) addSwapV112(ctx cosmos.Context, msg MsgSwap) {
	addSwapDirect(ctx, h.mgr, msg)
}

// DepositAnteHandler called by the ante handler to gate mempool entry
// and also during deliver. Store changes will persist if this function
// succeeds, regardless of the success of the transaction.
// This is a balance check only, mirroring what delivery will require
// (deposit amount plus native tx fee, from the bank or the trade ledger),
// plus the memo hard-rejects delivery applies before deducting any fee; the
// actual fee deduction stays in the delivery handler. Multi-msg txs
// aggregate their requirements through a shared anteFundsTracker in
// AnteDecorator; this single-msg form is for direct use.
func DepositAnteHandler(ctx cosmos.Context, v semver.Version, k keeper.Keeper, msg MsgDeposit) error {
	return newAnteFundsTracker(k, v).addDeposit(ctx, msg)
}
