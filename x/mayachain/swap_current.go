package mayachain

import (
	"errors"
	"fmt"
	"strings"

	"github.com/armon/go-metrics"
	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/telemetry"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

type SwapperVCUR struct{}

func newSwapperVCUR() *SwapperVCUR {
	return &SwapperVCUR{}
}

// validateMessage is trying to validate the legitimacy of the incoming message and decide whether THORNode can handle it
func (s *SwapperVCUR) validateMessage(tx common.Tx, target common.Asset, destination common.Address, version semver.Version) error {
	if err := tx.Valid(version); err != nil {
		return err
	}
	if target.IsEmpty() {
		return errors.New("target is empty")
	}
	if destination.IsEmpty() {
		return errors.New("destination is empty")
	}
	if tx.Coins[0].Asset.IsTradeAsset() && !target.IsTradeAsset() && !target.IsBase() {
		return errors.New("swaps from trade asset to L1 incur slip, use trade-")
	}
	if target.IsTradeAsset() && !tx.Coins[0].Asset.IsTradeAsset() && !tx.Coins[0].Asset.IsBase() {
		return errors.New("swaps from L1 to trade asset incur slip, use trade+")
	}

	return nil
}

func (s *SwapperVCUR) Swap(ctx cosmos.Context,
	keeper keeper.Keeper,
	tx common.Tx,
	target common.Asset,
	destination common.Address,
	swapTarget cosmos.Uint,
	dexAgg string,
	dexAggTargetAsset string,
	dexAggLimit *cosmos.Uint,
	swp StreamingSwap,
	_ cosmos.Uint, synthVirtualDepthMult int64, mgr Manager,
) (cosmos.Uint, []*EventSwap, error) {
	var swapEvents []*EventSwap

	if err := s.validateMessage(tx, target, destination, keeper.GetVersion()); err != nil {
		return cosmos.ZeroUint(), swapEvents, err
	}
	source := tx.Coins[0].Asset

	if source.IsSyntheticAsset() {
		burnHeight, _ := keeper.GetMimir(ctx, "BurnSynths")
		if burnHeight > 0 && ctx.BlockHeight() > burnHeight {
			return cosmos.ZeroUint(), swapEvents, fmt.Errorf("burning synthetics has been disabled")
		}
	}
	if target.IsSyntheticAsset() {
		mintHeight, _ := keeper.GetMimir(ctx, "MintSynths")
		if mintHeight > 0 && ctx.BlockHeight() > mintHeight {
			return cosmos.ZeroUint(), swapEvents, fmt.Errorf("minting synthetics has been disabled")
		}
	}

	if !destination.IsNoop() && !destination.IsChain(target.GetChain(), keeper.GetVersion()) {
		return cosmos.ZeroUint(), swapEvents, fmt.Errorf("destination address is not a valid %s address", target.GetChain())
	}
	if source.Equals(target) {
		return cosmos.ZeroUint(), swapEvents, fmt.Errorf("cannot swap from %s --> %s, assets match", source, target)
	}
	isStreaming := swp.Interval > 0
	isDoubleSwap := isDoubleSwap(source, target)
	if isDoubleSwap {
		var swapErr error
		var swapEvt *EventSwap
		var amt cosmos.Uint
		// Here we use a swapTarget of 0 because the target is for the next swap asset in a double swap
		amt, swapEvt, swapErr = s.swapOne(ctx, keeper, tx, common.BaseAsset(), destination, cosmos.ZeroUint(), synthVirtualDepthMult, isStreaming, isDoubleSwap, mgr)
		if swapErr != nil {
			return cosmos.ZeroUint(), swapEvents, swapErr
		}
		tx.Coins = common.Coins{common.NewCoin(common.BaseAsset(), amt)}
		tx.Gas = nil
		swapEvents = append(swapEvents, swapEvt)
	}
	assetAmount, swapEvt, swapErr := s.swapOne(ctx, keeper, tx, target, destination, swapTarget, synthVirtualDepthMult, isStreaming, isDoubleSwap, mgr)
	if swapErr != nil {
		return cosmos.ZeroUint(), swapEvents, swapErr
	}
	swapEvents = append(swapEvents, swapEvt)
	if !swapTarget.IsZero() && assetAmount.LT(swapTarget) {
		// **NOTE** this error string is utilized by the order book manager to
		// catch the error. DO NOT change this error string without updating
		// the order book manager as well
		return cosmos.ZeroUint(), swapEvents, fmt.Errorf("emit asset %s less than price limit %s", assetAmount, swapTarget)
	}
	// emit asset is zero
	if assetAmount.IsZero() {
		return cosmos.ZeroUint(), swapEvents, errors.New("zero emit asset")
	}

	// Thanks to CacheContext, the swap event can be emitted before handling outbounds,
	// since if there's a later error the event emission will not take place.
	for _, evt := range swapEvents {
		if swp.Quantity > evt.StreamingSwapQuantity {
			evt.StreamingSwapQuantity = swp.Quantity
			evt.StreamingSwapCount = swp.Count + 1 // first swap count is "zero"
		} else {
			evt.StreamingSwapQuantity = 1
			evt.StreamingSwapCount = 1
		}

		if err := mgr.EventMgr().EmitEvent(ctx, evt); err != nil {
			ctx.Logger().Error("fail to emit swap event", "error", err)
		}
		telemetry.IncrCounterWithLabels(
			[]string{"mayanode", "swap", "count"},
			float32(1),
			[]metrics.Label{telemetry.NewLabel("pool", evt.Pool.String())},
		)
		telemetry.IncrCounterWithLabels(
			[]string{"mayanode", "swap", "slip"},
			telem(evt.SwapSlip),
			[]metrics.Label{telemetry.NewLabel("pool", evt.Pool.String())},
		)
		telemetry.IncrCounterWithLabels(
			[]string{"mayanode", "swap", "liquidity_fee"},
			telem(evt.LiquidityFeeInCacao),
			[]metrics.Label{telemetry.NewLabel("pool", evt.Pool.String())},
		)
	}

	if !destination.IsNoop() {
		toi := TxOutItem{
			Chain:                 target.GetChain(),
			InHash:                tx.ID,
			ToAddress:             destination,
			Coin:                  common.NewCoin(target, assetAmount),
			Aggregator:            dexAgg,
			AggregatorTargetAsset: dexAggTargetAsset,
			AggregatorTargetLimit: dexAggLimit,
		}

		// Named collector delivery is handled together with its ledger update.
		collectorAddress := common.Address(keeper.GetModuleAccAddress(AffiliateCollectorName).String())
		collectorOutput := (target.IsNativeBase() && destination.Equals(collectorAddress)) ||
			(tx.FromAddress.Equals(collectorAddress) && strings.HasPrefix(tx.Memo, PreferredAssetSwapMemoPrefix+"-"))
		// Streaming swap outbounds are handled in the swap queue manager.
		if !collectorOutput && swp.Valid() != nil {
			ok, err := mgr.TxOutStore().TryAddTxOutItem(ctx, mgr, toi, swapTarget)
			if err != nil {
				return assetAmount, swapEvents, ErrInternal(err, "fail to add outbound tx")
			}
			if !ok {
				return assetAmount, swapEvents, errFailAddOutboundTx
			}
		}
	}

	return assetAmount, swapEvents, nil
}

func (s *SwapperVCUR) swapOne(ctx cosmos.Context,
	keeper keeper.Keeper, tx common.Tx,
	target common.Asset,
	destination common.Address,
	swapTarget cosmos.Uint,
	synthVirtualDepthMult int64,
	isStreaming bool,
	isDoubleSwap bool,
	mgr Manager,
) (amt cosmos.Uint, evt *EventSwap, swapErr error) {
	tradeAccountsEnabled := mgr.Keeper().GetConfigInt64(ctx, constants.TradeAccountsEnabled)
	tradeAccountsDepositEnabled := mgr.Keeper().GetConfigInt64(ctx, constants.TradeAccountsDepositEnabled)
	tradeAccountsWithdrawEnabled := mgr.Keeper().GetConfigInt64(ctx, constants.TradeAccountsWithdrawEnabled)

	source := tx.Coins[0].Asset
	amount := tx.Coins[0].Amount

	ctx.Logger().Info("swapping", "from", tx.FromAddress, "coins", tx.Coins[0], "target", target, "to", destination)

	// Set asset to our pool asset
	var poolAsset common.Asset
	if source.IsBase() {
		poolAsset = target.GetLayer1Asset()
	} else {
		poolAsset = source.GetLayer1Asset()
	}

	if source.IsTradeAsset() {
		if tradeAccountsEnabled <= 0 {
			return cosmos.ZeroUint(), evt, fmt.Errorf("trade accounts are disabled")
		}
		if tradeAccountsWithdrawEnabled <= 0 {
			return cosmos.ZeroUint(), evt, fmt.Errorf("trade accounts withdrawals are disabled")
		}
		fromAcc, err := cosmos.AccAddressFromBech32(tx.FromAddress.String())
		if err != nil {
			return cosmos.ZeroUint(), evt, ErrInternal(err, "fail to parse from address")
		}
		amount, err = mgr.TradeAccountManager().Withdrawal(ctx, source, amount, fromAcc, common.NoAddress, tx.ID)
		if err != nil {
			return cosmos.ZeroUint(), evt, ErrInternal(err, "fail to withdraw from trade")
		}
	}

	if target.IsTradeAsset() && tradeAccountsDepositEnabled <= 0 {
		return cosmos.ZeroUint(), evt, fmt.Errorf("trade accounts deposits are disabled")
	}

	swapEvt := NewEventSwap(
		poolAsset,
		swapTarget,
		cosmos.ZeroUint(),
		cosmos.ZeroUint(),
		cosmos.ZeroUint(),
		tx,
		common.NoCoin,
		cosmos.ZeroUint(),
	)

	// Update swap event input with source and amount details,
	// notably for if the Trade/Secured amount withdrawn is less than the transaction-specified amount.
	// For streaming swaps, InTx already only represents the sub-swap amount, not the original inbound.
	swapEvt.InTx.Coins = common.NewCoins(common.NewCoin(source, amount))

	// Check if pool exists
	if !keeper.PoolExist(ctx, poolAsset) {
		err := fmt.Errorf("pool %s doesn't exist", poolAsset)
		return cosmos.ZeroUint(), evt, err
	}

	pool, err := keeper.GetPool(ctx, poolAsset)
	if err != nil {
		return cosmos.ZeroUint(), evt, ErrInternal(err, fmt.Sprintf("fail to get pool(%s)", poolAsset))
	}
	// sanity check: ensure we're never swapping with the vault
	// (technically is actually the yield bearing synth vault)
	if pool.Asset.IsVaultAsset() {
		return cosmos.ZeroUint(), evt, ErrInternal(err, fmt.Sprintf("dev error: swapping with a vault(%s) is not allowed", pool.Asset))
	}
	synthSupply := keeper.GetTotalSupply(ctx, pool.Asset.GetSyntheticAsset())
	pool.CalcUnits(keeper.GetVersion(), synthSupply)

	// pool must be available unless source is synthetic
	// synths may be redeemed regardless of pool status
	if !source.IsSyntheticAsset() && !pool.IsAvailable() {
		return cosmos.ZeroUint(), evt, fmt.Errorf("pool(%s) is not available", pool.Asset)
	}

	// Get our X, x, Y values
	var X, Y cosmos.Uint
	if source.IsBase() {
		X = pool.BalanceCacao
		Y = pool.BalanceAsset
	} else {
		Y = pool.BalanceCacao
		X = pool.BalanceAsset
	}
	x := amount

	// give virtual pool depth if we're swapping with a synthetic asset
	if source.IsSyntheticAsset() || target.IsSyntheticAsset() {
		X = common.GetUncappedShare(cosmos.NewUint(uint64(synthVirtualDepthMult)), cosmos.NewUint(10_000), X)
		Y = common.GetUncappedShare(cosmos.NewUint(uint64(synthVirtualDepthMult)), cosmos.NewUint(10_000), Y)
	}

	// check our X,x,Y values are valid
	if x.IsZero() {
		return cosmos.ZeroUint(), evt, errSwapFailInvalidAmount
	}
	if X.IsZero() || Y.IsZero() {
		return cosmos.ZeroUint(), evt, errSwapFailInvalidBalance
	}

	liquidityFee := s.CalcLiquidityFee(X, x, Y)

	isTradeAccountsSwap := isTradeAccountsSwap(source, target)
	slipFeeAddedBasisPoints := calculateMinAddedSwapFeeBps(ctx, mgr, isStreaming, isDoubleSwap, isTradeAccountsSwap)
	swapSlip := s.CalcSwapSlip(X, x, cosmos.NewUint(slipFeeAddedBasisPoints))
	emitAssets := s.CalcAssetEmission(X, x, Y)

	if slipFeeAddedBasisPoints > 0 {
		spotAmount := common.GetSafeShare(x, X.Add(x), Y)
		addedBasisPointsAmount := common.GetSafeShare(cosmos.NewUint(slipFeeAddedBasisPoints), cosmos.NewUint(10000), spotAmount)
		emitAssets = common.SafeSub(emitAssets, addedBasisPointsAmount)
	}
	emitAssets = cosmos.RoundToDecimal(emitAssets, pool.Decimals)
	swapEvt.LiquidityFee = liquidityFee

	if source.IsBase() {
		swapEvt.LiquidityFeeInCacao = pool.AssetValueInRune(liquidityFee)
	} else {
		// because the output asset is CACAO, so liqualidtyFee is already in CACAO
		swapEvt.LiquidityFeeInCacao = liquidityFee
	}
	swapEvt.SwapSlip = swapSlip
	swapEvt.EmitAsset = common.NewCoin(target, emitAssets)

	// do MAYANode have enough balance to swap?
	if emitAssets.GTE(Y) {
		return cosmos.ZeroUint(), evt, errSwapFailNotEnoughBalance
	}

	ctx.Logger().Info("pre swap", "pool", pool.Asset, "cacao", pool.BalanceCacao, "asset", pool.BalanceAsset, "lp units", pool.LPUnits, "synth units", pool.SynthUnits)

	// Burning of input synth or derived pool input (Asset or CACAO).
	// TODO: Add pool.Asset.IsDerivedAsset() condition after integrating Derived Asset
	if source.IsSyntheticAsset() {
		burnCoin := tx.Coins[0]
		if err := mgr.Keeper().SendFromModuleToModule(ctx, AsgardName, ModuleName, common.NewCoins(burnCoin)); err != nil {
			ctx.Logger().Error("fail to move coins during swap", "error", err)
			return cosmos.ZeroUint(), evt, err
		} else if err := mgr.Keeper().BurnFromModule(ctx, ModuleName, burnCoin); err != nil {
			ctx.Logger().Error("fail to burn coins during swap", "error", err)
		} // else {
		// TODO: Add minting event after integrating Derived Asset
		// burnEvt := NewEventMintBurn(BurnSupplyType, burnCoin.Asset.Native(), burnCoin.Amount, "swap")
		// if err := mgr.EventMgr().EmitEvent(ctx, burnEvt); err != nil {
		// 	ctx.Logger().Error("fail to emit burn event", "error", err)
		// }
		// }
	}

	// Minting of output synth or derived pool output (Asset or CACAO).
	// TODO: Add pool.Asset.IsDerivedAsset() condition after integrating Derived Asset
	if target.IsSyntheticAsset() &&
		!emitAssets.IsZero() {
		// If the source isn't CACAO, the target should be CACAO.
		mintCoin := common.NewCoin(target, emitAssets)
		if err := mgr.Keeper().MintToModule(ctx, ModuleName, mintCoin); err != nil {
			ctx.Logger().Error("fail to mint coins during swap", "error", err)
			return cosmos.ZeroUint(), evt, err
		} else {
			// TODO: Add minting event after integrating Derived Asset
			// mintEvt := NewEventMintBurn(MintSupplyType, mintCoin.Asset.Native(), mintCoin.Amount, "swap")
			// if err := mgr.EventMgr().EmitEvent(ctx, mintEvt); err != nil {
			// 	ctx.Logger().Error("fail to emit mint event", "error", err)
			// }

			if err := mgr.Keeper().SendFromModuleToModule(ctx, ModuleName, AsgardName, common.NewCoins(mintCoin)); err != nil {
				ctx.Logger().Error("fail to move coins during swap", "error", err)
				return cosmos.ZeroUint(), evt, err
			}
		}
	}

	// Use pool fields here rather than X and Y as synthVirtualDepthMult could affect X and Y.
	// Only alter BalanceAsset when the non-CACAO asset isn't a synth.
	if source.IsBase() {
		pool.BalanceCacao = pool.BalanceCacao.Add(x)
		if !target.IsSyntheticAsset() {
			pool.BalanceAsset = common.SafeSub(pool.BalanceAsset, emitAssets)
		}
	} else {
		// The target should be CACAO.
		pool.BalanceCacao = common.SafeSub(pool.BalanceCacao, emitAssets)
		if !source.IsSyntheticAsset() {
			pool.BalanceAsset = pool.BalanceAsset.Add(x)
		}
	}
	if source.IsSyntheticAsset() || target.IsSyntheticAsset() {
		synthSupply = keeper.GetTotalSupply(ctx, pool.Asset.GetSyntheticAsset())
		pool.CalcUnits(keeper.GetVersion(), synthSupply)
	}

	ctx.Logger().Info("post swap", "pool", pool.Asset, "cacao", pool.BalanceCacao, "asset", pool.BalanceAsset, "lp units", pool.LPUnits, "synth units", pool.SynthUnits, "emit asset", emitAssets)

	// MAYA pool: deduct liq fee from pool and route to MayaAutoBuyer for the auto-buy mechanism.
	// Other pools: fees stay in pool (taken by deductPoolRewardDeficit at end of block).
	if !swapEvt.LiquidityFeeInCacao.IsZero() {
		if pool.Asset.Equals(common.MayaNative) {
			pool.BalanceCacao = common.SafeSub(pool.BalanceCacao, swapEvt.LiquidityFeeInCacao)
			liqFeeCoin := common.NewCoin(common.BaseNative, swapEvt.LiquidityFeeInCacao)
			if err := mgr.Keeper().SendFromModuleToModule(ctx, AsgardName, MayaAutoBuyerName, common.NewCoins(liqFeeCoin)); err != nil {
				ctx.Logger().Error("fail to move liquidity fee to maya auto buyer", "error", err)
				return cosmos.ZeroUint(), evt, err
			}
		} else {
			if err := keeper.AddToLiquidityFees(ctx, pool.Asset, swapEvt.LiquidityFeeInCacao); err != nil {
				return cosmos.ZeroUint(), evt, fmt.Errorf("fail to add to liquidity fees: %w", err)
			}
			s.attributeAffiliateLiquidityFee(ctx, keeper, tx.Memo, target, destination, swapEvt.LiquidityFeeInCacao)
		}
	}

	if err := keeper.SetPool(ctx, pool); err != nil {
		return cosmos.ZeroUint(), evt, fmt.Errorf("fail to set pool")
	}

	// if target is trade account, check whether swaps to trade assets are enabled
	if target.IsTradeAsset() {
		if tradeAccountsEnabled <= 0 {
			return cosmos.ZeroUint(), evt, fmt.Errorf("trade accounts are disabled")
		}
	}

	// apply swapper clout
	availableClout := swapEvt.LiquidityFeeInCacao
	for i, addr := range []common.Address{tx.FromAddress, destination} {
		if addr.IsEmpty() {
			ctx.Logger().Error("dev error: address is empty for clout calculation")
			continue
		}
		clout, err := keeper.GetSwapperClout(ctx, addr)
		if err != nil {
			ctx.Logger().Error("fail to get swapper clout destination address", "error", err)
			continue
		}
		if i == 0 {
			clout.Score = clout.Score.Add(availableClout.QuoUint64(2))
			availableClout = common.SafeSub(availableClout, availableClout.QuoUint64(2))
		} else {
			clout.Score = clout.Score.Add(availableClout)
		}
		if err := keeper.SetSwapperClout(ctx, clout); err != nil {
			ctx.Logger().Error("fail to save swapper clout", "error", err)
		}
	}

	return emitAssets, swapEvt, nil
}

// attributeAffiliateLiquidityFee adds the swap's liquidity fee to the REVSHARE
// accumulator of the first memo affiliate, if it is an existing MAYAName
// with a positive REVSHARE-<mayaname> mimir.
// Internal affiliate fee conversions to CACAO are skipped: their fee was
// already attributed on the user swap that paid the affiliate. Such swaps go
// to the affiliate collector module or to the MAYAName's BASEChain alias or
// owner. Attribution errors are logged and never fail the swap.
func (s *SwapperVCUR) attributeAffiliateLiquidityFee(ctx cosmos.Context, k keeper.Keeper, memo string, target common.Asset, destination common.Address, fee cosmos.Uint) {
	if fee.IsZero() {
		return
	}
	mn, ok := resolveFirstAffiliateMAYAName(ctx, k, memo)
	if !ok {
		return
	}
	// Only names with a REVSHARE mimir accrue, so other affiliates add no
	// state writes or events. The payout reads the mimir again at end of block.
	if bps, err := k.GetMimirWithRef(ctx, constants.MimirTemplateRevShareMAYAName, mn.Name); err != nil || bps <= 0 {
		return
	}
	if destination.Equals(common.Address(k.GetModuleAccAddress(AffiliateCollectorName).String())) {
		return
	}
	if target.IsNativeBase() &&
		(destination.Equals(common.Address(mn.Owner.String())) || destination.Equals(mn.GetAlias(common.BASEChain))) {
		return
	}
	if err := k.AddAffiliateLiquidityFee(ctx, mn.Name, fee); err != nil {
		ctx.Logger().Error("fail to attribute affiliate liquidity fee", "mayaname", mn.Name, "error", err)
	}
}

// calculate the number of assets sent to the address (includes liquidity fee)
// nolint
func (s *SwapperVCUR) CalcAssetEmission(X, x, Y cosmos.Uint) cosmos.Uint {
	// ( x * X * Y ) / ( x + X )^2
	numerator := x.Mul(X).Mul(Y)
	denominator := x.Add(X).Mul(x.Add(X))
	if denominator.IsZero() {
		return cosmos.ZeroUint()
	}
	return numerator.Quo(denominator)
}

// CalculateLiquidityFee the fee of the swap
// nolint
func (s *SwapperVCUR) CalcLiquidityFee(X, x, Y cosmos.Uint) cosmos.Uint {
	// ( x^2 *  Y ) / ( x + X )^2
	numerator := x.Mul(x).Mul(Y)
	denominator := x.Add(X).Mul(x.Add(X))
	if denominator.IsZero() {
		return cosmos.ZeroUint()
	}
	return numerator.Quo(denominator)
}

// CalcSwapSlip - calculate the swap slip, expressed in basis points (10000)
// nolint
func (s *SwapperVCUR) CalcSwapSlip(Xi, xi cosmos.Uint, slipFeeAddedBasisPoints cosmos.Uint) cosmos.Uint {
	// Cast to DECs
	xD := cosmos.NewDecFromBigInt(xi.BigInt())
	XD := cosmos.NewDecFromBigInt(Xi.BigInt())
	dec10k := cosmos.NewDec(10000)
	// x / (x + X)
	denD := xD.Add(XD)
	if denD.IsZero() {
		return cosmos.ZeroUint()
	}
	swapSlipD := xD.Quo(denD)                                     // Division with DECs
	swapSlip := swapSlipD.Mul(dec10k)                             // Adds 5 0's
	swapSlipUint := cosmos.NewUint(uint64(swapSlip.RoundInt64())) // Casts back to Uint as Basis Points

	swapSlipUint = swapSlipUint.Add(slipFeeAddedBasisPoints) // Add slip fee basis point. default 10 = 0.1%

	return swapSlipUint
}

// resolveFirstAffiliateMAYAName parses a swap memo and returns its first
// affiliate when that affiliate is an existing MAYAName with an owner. The
// name is lower-cased, the form the affiliate collectors use.
func resolveFirstAffiliateMAYAName(ctx cosmos.Context, k keeper.Keeper, memo string) (MAYAName, bool) {
	parsed, err := ParseMemoWithMAYANames(ctx, k, memo)
	if err != nil {
		return MAYAName{}, false
	}
	sm, ok := parsed.(SwapMemo)
	if !ok {
		return MAYAName{}, false
	}
	affiliates := sm.GetAffiliates()
	if len(affiliates) == 0 || !k.MAYANameExists(ctx, affiliates[0]) {
		return MAYAName{}, false
	}
	mn, err := k.GetMAYAName(ctx, affiliates[0])
	if err != nil || mn.Owner.Empty() {
		return MAYAName{}, false
	}
	mn.Name = strings.ToLower(mn.Name)
	return mn, true
}
