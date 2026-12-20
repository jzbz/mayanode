package mayachain

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/blang/semver"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

var WhitelistedArbs_deprecated = []string{ // treasury addresses
	"maya1a7gg93dgwlulsrqf6qtage985ujhpu068zllw7",
	"thor1a7gg93dgwlulsrqf6qtage985ujhpu0684pncw",
	"bc1qztdn5395243l3zwskwdxaghgrgs8swy5fjrhls",
	"0xef1c6f153afaf86424fd984728d32535902f1c3d",
	"bnb13sjakc98xrjz4we6d8a546xvlvrzver3pdfhap",
}

var WhitelistedArbsV107_deprecated = []string{ // treasury addresses
	"maya1a7gg93dgwlulsrqf6qtage985ujhpu068zllw7",
	"thor1a7gg93dgwlulsrqf6qtage985ujhpu0684pncw",
	"bc1qztdn5395243l3zwskwdxaghgrgs8swy5fjrhls",
	"0xef1c6f153afaf86424fd984728d32535902f1c3d",
	"bnb13sjakc98xrjz4we6d8a546xvlvrzver3pdfhap",
	"XmjZcjdymUo79tJikPJxKQWQuRVbcqkFp5",
	"kujira1a7gg93dgwlulsrqf6qtage985ujhpu06s66sqm",
}

func calculateNativeAssetGasV1(ctx cosmos.Context, mgr Manager, asset common.Asset) (cosmos.Uint, error) {
	nativeFee := mgr.GasMgr().GetFeeDeprecated(ctx, common.BASEChain, common.BaseNative)

	// Disable native asset gas fee for invalid or unavailable pool asset
	pool, err := mgr.Keeper().GetPool(ctx, asset.GetLayer1Asset())
	if err != nil {
		return cosmos.ZeroUint(), fmt.Errorf("fail to get pool: %w", err)
	}
	if pool.BalanceCacao.IsZero() || pool.BalanceAsset.IsZero() || !pool.IsAvailable() {
		return cosmos.ZeroUint(), fmt.Errorf("pool %s cannot provide native gas (unavailable or empty)", pool.Asset)
	}

	feeInAsset, err := pool.AssetRequiredForCacaoOut(nativeFee)
	if err != nil {
		return cosmos.ZeroUint(), fmt.Errorf("fail to determine native asset gas fee: %w", err)
	}
	if feeInAsset.IsZero() {
		return cosmos.ZeroUint(), fmt.Errorf("fail to calculate native asset gas fee, BalanceCacao: %s, BalanceAsset: %s, asset: %s", pool.BalanceCacao, pool.BalanceAsset, pool.Asset)
	}

	emit := pool.CacaoDisbursementForAssetAdd(feeInAsset)

	ctx.Logger().Info("calculated native asset gas fee", "value", feeInAsset, "asset", pool.Asset)

	// The maximum acceptable discrepancy is the CACAO value of one smallest asset unit.
	// Uses ceil(BalanceCacao / BalanceAsset) to avoid zero when BalanceAsset > BalanceCacao.
	// This represents the maximum possible rounding (quantization) error.
	maxDiff := pool.BalanceCacao.Add(pool.BalanceAsset.Sub(cosmos.OneUint())).Quo(pool.BalanceAsset)

	// Calculate the absolute difference between target fee and emitted fee
	var diff cosmos.Uint
	if nativeFee.GTE(emit) {
		diff = nativeFee.Sub(emit)
	} else {
		diff = emit.Sub(nativeFee)
	}

	// If the discrepancy is larger than the value of one asset unit, the calculation is invalid
	if diff.GT(maxDiff) {
		ctx.Logger().Error("calculated native asset gas fee is outside acceptable precision",
			"asset", pool.Asset,
			"target_fee", nativeFee,
			"emitted_fee", emit,
			"fee_in_asset", feeInAsset,
			"discrepancy", diff,
			"max_allowed_discrepancy", maxDiff,
		)
		return cosmos.ZeroUint(), fmt.Errorf("calculated native asset gas fee is outside acceptable precision asset=%s", pool.Asset)
	}

	nativeAssetGasAddedBps := uint64(max(0, mgr.GetConfigInt64(ctx, constants.NativeAssetGasAddedBps)))
	nativeAssetGasAddedBps = min(nativeAssetGasAddedBps, 90000) // sanity cap: max 10x of the normal gas fee
	feeInAssetWithPremium := feeInAsset.MulUint64(nativeAssetGasAddedBps + 10000).QuoUint64(10000)

	const maxNativeGasAssetFractionDenominator = 1000 // cap gas swaps at 0.1% of pool asset depth
	if feeInAssetWithPremium.MulUint64(maxNativeGasAssetFractionDenominator).GT(pool.BalanceAsset) {
		ctx.Logger().Error("pool too shallow for native gas",
			"asset", pool.Asset,
			"base_fee", feeInAsset,
			"fee_with_premium", feeInAssetWithPremium,
			"asset_depth", pool.BalanceAsset,
		)
		return cosmos.ZeroUint(), fmt.Errorf("native gas request %s %s exceeds 0.1%% of pool asset depth %s", feeInAssetWithPremium, pool.Asset, pool.BalanceAsset)
	}

	ctx.Logger().Info("calculated native asset gas fee", "base_fee", feeInAsset, "fee_with_premium", feeInAssetWithPremium, "asset", pool.Asset)

	return feeInAssetWithPremium, nil
}

func isSynthMintPaused108(ctx cosmos.Context, mgr Manager, targetAsset common.Asset, outputAmt cosmos.Uint) error {
	maxSynths, err := mgr.Keeper().GetMimir(ctx, constants.MaxSynthPerPoolDepth.String())
	if maxSynths < 0 || err != nil {
		maxSynths = mgr.GetConstants().GetInt64Value(constants.MaxSynthPerPoolDepth)
	}

	synthSupply := mgr.Keeper().GetTotalSupply(ctx, targetAsset.GetSyntheticAsset())
	var pool Pool
	pool, err = mgr.Keeper().GetPool(ctx, targetAsset.GetLayer1Asset())
	if err != nil {
		return ErrInternal(err, "fail to get pool")
	}

	if pool.BalanceAsset.IsZero() {
		return fmt.Errorf("pool(%s) has zero asset balance", pool.Asset.String())
	}

	synthSupplyAfterSwap := synthSupply.Add(outputAmt)
	coverage := int64(synthSupplyAfterSwap.MulUint64(MaxWithdrawBasisPoints).Quo(pool.BalanceAsset.MulUint64(2)).Uint64())
	if coverage > maxSynths {
		return fmt.Errorf("synth quantity is too high relative to asset depth of related pool (%d/%d)", coverage, maxSynths)
	}

	return nil
}

// DollarInRune gets the amount of rune that is equal to 1 USD
func DollarInRuneV98(ctx cosmos.Context, mgr Manager) cosmos.Uint {
	// check for mimir override
	dollarInRune, err := mgr.Keeper().GetMimir(ctx, "DollarInRune")
	if err == nil && dollarInRune > 0 {
		return cosmos.NewUint(uint64(dollarInRune))
	}

	busd, _ := common.NewAsset("BNB.BUSD-BD1")
	usdc, _ := common.NewAsset("ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48")
	usdt, _ := common.NewAsset("ETH.USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7")
	usdAssets := common.Assets{busd, usdc, usdt}

	usd := make([]cosmos.Uint, 0)
	for _, asset := range usdAssets {
		if isGlobalTradingHalted_deprecated(ctx, mgr) || isChainTradingHalted_deprecated(ctx, mgr, asset.Chain) {
			continue
		}
		var pool Pool
		pool, err = mgr.Keeper().GetPool(ctx, asset)
		if err != nil {
			ctx.Logger().Error("fail to get usd pool", "asset", asset.String(), "error", err)
			continue
		}
		if pool.Status != PoolAvailable {
			continue
		}
		value := pool.AssetValueInRune(cosmos.NewUint(common.One))
		if !value.IsZero() {
			usd = append(usd, value)
		}
	}

	if len(usd) == 0 {
		return cosmos.ZeroUint()
	}

	sort.SliceStable(usd, func(i, j int) bool {
		return usd[i].Uint64() < usd[j].Uint64()
	})

	// calculate median of our USD figures
	var median cosmos.Uint
	if len(usd)%2 > 0 {
		// odd number of figures in our slice. Take the middle figure. Since
		// slices start with an index of zero, just need to length divide by two.
		medianSpot := len(usd) / 2
		median = usd[medianSpot]
	} else {
		// even number of figures in our slice. Average the middle two figures.
		pt1 := usd[len(usd)/2-1]
		pt2 := usd[len(usd)/2]
		median = pt1.Add(pt2).QuoUint64(2)
	}
	return median
}

func getMaxSwapQuantityV110(ctx cosmos.Context, mgr Manager, sourceAsset, targetAsset common.Asset, swp StreamingSwap) (uint64, error) {
	if swp.Interval == 0 {
		return 0, nil
	}
	// collect pools involved in this swap
	var pools Pools
	totalCacaoDepth := cosmos.ZeroUint()
	for _, asset := range []common.Asset{sourceAsset, targetAsset} {
		if asset.IsNativeBase() {
			continue
		}

		pool, err := mgr.Keeper().GetPool(ctx, asset.GetLayer1Asset())
		if err != nil {
			ctx.Logger().Error("fail to fetch pool", "error", err)
			return 0, err
		}
		pools = append(pools, pool)
		totalCacaoDepth = totalCacaoDepth.Add(pool.BalanceCacao)
	}
	if len(pools) == 0 {
		return 0, fmt.Errorf("dev error: no pools selected during a streaming swap")
	}
	var virtualDepth cosmos.Uint
	switch len(pools) {
	case 1:
		// single swap, virtual depth is the same size as the single pool
		virtualDepth = totalCacaoDepth
	case 2:
		// double swap, dynamically calculate a virtual pool that is between the
		// depth of pool1 and pool2. This calculation should result in a
		// consistent swap fee (in bps) no matter the depth of the pools. The
		// larger the difference between the pools, the more the virtual pool
		// skews towards the smaller pool. This results in less rewards given
		// to the larger pool, and more rewards given to the smaller pool.

		// (2*r1*r2) / (r1+r2)
		r1 := pools[0].BalanceCacao
		r2 := pools[1].BalanceCacao
		num := r1.Mul(r2).MulUint64(2)
		denom := r1.Add(r2)
		if denom.IsZero() {
			return 0, fmt.Errorf("dev error: both pools have no rune balance")
		}
		virtualDepth = num.Quo(denom)
	default:
		return 0, fmt.Errorf("dev error: unsupported number of pools in a streaming swap: %d", len(pools))
	}
	if !sourceAsset.IsNativeBase() {
		// since the inbound asset is not rune, the virtual depth needs to be
		// recalculated to be the asset side
		virtualDepth = common.GetUncappedShare(virtualDepth, pools[0].BalanceCacao, pools[0].BalanceAsset)
	}
	// we multiply by 100 to ensure we can support decimal points (ie 5bps / 2 / 2 == 1.25)
	minBP := mgr.Keeper().GetConfigInt64(ctx, constants.StreamingSwapMinBPFee) * constants.StreamingSwapMinBPFeeMulti
	minBP /= int64(len(pools)) // since multiple swaps are executed, then minBP should be adjusted
	if minBP == 0 {
		return 0, fmt.Errorf("streaming swaps are not allowed with a min BP of zero")
	}
	// constants.StreamingSwapMinBPFee is in 10k basis point x 10, so we add an
	// addition zero here (_0)
	minSize := common.GetSafeShare(cosmos.SafeUintFromInt64(minBP), cosmos.SafeUintFromInt64(10_000*constants.StreamingSwapMinBPFeeMulti), virtualDepth)
	if minSize.IsZero() {
		return 1, nil
	}
	maxSwapQuantity := swp.Deposit.Quo(minSize)

	// make sure maxSwapQuantity doesn't infringe on max length that a
	// streaming swap can exist
	var maxLength int64
	if sourceAsset.IsNative() && targetAsset.IsNative() {
		maxLength = mgr.Keeper().GetConfigInt64(ctx, constants.StreamingSwapMaxLengthNative)
	} else {
		maxLength = mgr.Keeper().GetConfigInt64(ctx, constants.StreamingSwapMaxLength)
	}
	if swp.Interval == 0 {
		return 1, nil
	}
	maxSwapInMaxLength := uint64(maxLength) / swp.Interval
	if maxSwapQuantity.GT(cosmos.NewUint(maxSwapInMaxLength)) {
		return maxSwapInMaxLength, nil
	}

	// sanity check that max swap quantity is not zero
	if maxSwapQuantity.IsZero() {
		return 1, nil
	}

	return maxSwapQuantity.Uint64(), nil
}

// isTradingHalt is to check the given msg against the key value store to decide it can be processed
// if trade is halt across all chain , then the message should be refund
// if trade for the target chain is halt , then the message should be refund as well
// isTradingHalt has been used in two handlers , thus put it here
func isTradingHalt_deprecated(ctx cosmos.Context, msg cosmos.Msg, mgr Manager) bool {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.123.0")):
		return isTradingHaltV123(ctx, msg, mgr)
	case version.GTE(semver.MustParse("0.65.0")):
		return isTradingHaltV65(ctx, msg, mgr)
	default:
		return false
	}
}

func getWhitelistedArbs_deprecated(ctx cosmos.Context, mgr Manager) []string {
	version := mgr.GetVersion()
	if version.GTE(semver.MustParse("1.107.0")) {
		return WhitelistedArbsV107_deprecated
	}

	return WhitelistedArbs_deprecated
}

func isTradingHaltV123(ctx cosmos.Context, msg cosmos.Msg, mgr Manager) bool {
	switch m := msg.(type) {
	case *MsgSwap:
		whitelistedArbs := getWhitelistedArbs_deprecated(ctx, mgr)
		for _, raw := range whitelistedArbs {
			address, err := common.NewAddress(strings.TrimSpace(raw), mgr.GetVersion())
			if err != nil {
				ctx.Logger().Error("fail to parse address for trading halt check", "address", raw, "error", err)
				continue
			}
			if address.Equals(m.Tx.FromAddress) {
				return false
			}
		}
		source := common.EmptyChain
		sourceAsset := common.EmptyAsset
		if len(m.Tx.Coins) > 0 {
			sourceAsset = m.Tx.Coins[0].Asset
			source = sourceAsset.GetLayer1Asset().Chain
		}
		target := m.TargetAsset.GetLayer1Asset().Chain
		targetAsset := m.TargetAsset
		if !sourceAsset.IsEmpty() && isPoolTradingHalted_deprecated(ctx, mgr, sourceAsset) {
			ctx.Logger().Info("trading is halted for source asset", "asset", sourceAsset.String())
			return true
		}
		if !targetAsset.IsEmpty() && isPoolTradingHalted_deprecated(ctx, mgr, targetAsset) {
			ctx.Logger().Info("trading is halted for target asset", "asset", targetAsset.String())
			return true
		}

		return isChainTradingHalted_deprecated(ctx, mgr, source) || isChainTradingHalted_deprecated(ctx, mgr, target) || isGlobalTradingHalted_deprecated(ctx, mgr)
	case *MsgAddLiquidity:
		if isPoolTradingHalted_deprecated(ctx, mgr, m.Asset) {
			ctx.Logger().Info("trading is halted for asset", "asset", m.Asset.String())
			return true
		}
		return isChainTradingHalted_deprecated(ctx, mgr, m.Asset.Chain) || isGlobalTradingHalted_deprecated(ctx, mgr)
	default:
		return isGlobalTradingHalted_deprecated(ctx, mgr)
	}
}

// isGlobalTradingHalted check whether trading has been halt at global level
func isGlobalTradingHalted_deprecated(ctx cosmos.Context, mgr Manager) bool {
	haltTrading, err := mgr.Keeper().GetMimir(ctx, "HaltTrading")
	if err == nil && ((haltTrading > 0 && haltTrading < ctx.BlockHeight()) || mgr.Keeper().RagnarokInProgress(ctx)) {
		return true
	}
	return false
}

// isChainTradingHalted check whether trading on the given chain is halted
func isChainTradingHalted_deprecated(ctx cosmos.Context, mgr Manager, chain common.Chain) bool {
	mimirKey := fmt.Sprintf("Halt%sTrading", chain)
	haltChainTrading, err := mgr.Keeper().GetMimir(ctx, mimirKey)
	if err == nil && (haltChainTrading > 0 && haltChainTrading < ctx.BlockHeight()) {
		ctx.Logger().Info("trading is halt", "chain", chain)
		return true
	}
	// further to check whether the chain is halted
	return isChainHalted_deprecated(ctx, mgr, chain)
}

func isPoolTradingHalted_deprecated(ctx cosmos.Context, mgr Manager, asset common.Asset) bool {
	mimirKey := fmt.Sprintf("HaltTrading-%s", asset.MimirString())
	haltPoolTrading, err := mgr.Keeper().GetMimir(ctx, mimirKey)
	if err == nil && (haltPoolTrading > 0 && haltPoolTrading < ctx.BlockHeight()) {
		ctx.Logger().Info("pool trading is halt", "asset", asset.String())
		return true
	}
	return false
}

func isChainHalted_deprecated(ctx cosmos.Context, mgr Manager, chain common.Chain) bool {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.87.0")):
		return isChainHaltedV87(ctx, mgr, chain)
	case version.GTE(semver.MustParse("0.65.0")):
		return isChainHaltedV65(ctx, mgr, chain)
	}
	return false
}

// isChainHalted check whether the given chain is halt
// chain halt is different as halt trading , when a chain is halt , there is no observation on the given chain
// outbound will not be signed and broadcast
func isChainHaltedV87(ctx cosmos.Context, mgr Manager, chain common.Chain) bool {
	haltChain, err := mgr.Keeper().GetMimir(ctx, "HaltChainGlobal")
	if err == nil && (haltChain > 0 && haltChain < ctx.BlockHeight()) {
		ctx.Logger().Info("global is halt")
		return true
	}

	haltChain, err = mgr.Keeper().GetMimir(ctx, "NodePauseChainGlobal")
	if err == nil && haltChain > ctx.BlockHeight() {
		ctx.Logger().Info("node global is halt")
		return true
	}

	haltMimirKey := fmt.Sprintf("Halt%sChain", chain)
	haltChain, err = mgr.Keeper().GetMimir(ctx, haltMimirKey)
	if err == nil && (haltChain > 0 && haltChain < ctx.BlockHeight()) {
		ctx.Logger().Info("chain is halt via admin or double-spend check", "chain", chain)
		return true
	}

	solvencyHaltMimirKey := fmt.Sprintf("SolvencyHalt%sChain", chain)
	haltChain, err = mgr.Keeper().GetMimir(ctx, solvencyHaltMimirKey)
	if err == nil && (haltChain > 0 && haltChain < ctx.BlockHeight()) {
		ctx.Logger().Info("chain is halt via solvency check", "chain", chain)
		return true
	}
	return false
}

// isChainHalted check whether the given chain is halt
// chain halt is different as halt trading , when a chain is halt , there is no observation on the given chain
// outbound will not be signed and broadcast
func isChainHaltedV65(ctx cosmos.Context, mgr Manager, chain common.Chain) bool {
	haltChain, err := mgr.Keeper().GetMimir(ctx, "HaltChainGlobal")
	if err == nil && (haltChain > 0 && haltChain < ctx.BlockHeight()) {
		ctx.Logger().Info("global is halt")
		return true
	}

	haltChain, err = mgr.Keeper().GetMimir(ctx, "NodePauseChainGlobal")
	if err == nil && haltChain > ctx.BlockHeight() {
		ctx.Logger().Info("node global is halt")
		return true
	}

	mimirKey := fmt.Sprintf("Halt%sChain", chain)
	haltChain, err = mgr.Keeper().GetMimir(ctx, mimirKey)
	if err == nil && (haltChain > 0 && haltChain < ctx.BlockHeight()) {
		ctx.Logger().Info("chain is halt", "chain", chain)
		return true
	}
	return false
}

func isLPPaused_deprecated(ctx cosmos.Context, chain common.Chain, mgr Manager) bool {
	version := mgr.GetVersion()
	if version.GTE(semver.MustParse("0.1.0")) {
		return isLPPausedV1(ctx, chain, mgr)
	}
	return false
}

func isLPPausedV1(ctx cosmos.Context, chain common.Chain, mgr Manager) bool {
	// check if global LP is paused
	pauseLPGlobal, err := mgr.Keeper().GetMimir(ctx, "PauseLP")
	if err == nil && pauseLPGlobal > 0 && pauseLPGlobal < ctx.BlockHeight() {
		return true
	}

	var pauseLP int64
	pauseLP, err = mgr.Keeper().GetMimir(ctx, fmt.Sprintf("PauseLP%s", chain))
	if err == nil && pauseLP > 0 && pauseLP < ctx.BlockHeight() {
		ctx.Logger().Info("chain has paused LP actions", "chain", chain)
		return true
	}
	return false
}

func isModuleAccAddressV118(keeper keeper.Keeper, accAddr cosmos.AccAddress) bool {
	return accAddr.Equals(keeper.GetModuleAccAddress(AsgardName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(BondName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(ReserveName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(ModuleName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(MayaFund)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(CACAOPoolName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(AffiliateCollectorName))
}

func isModuleAccAddressV112(keeper keeper.Keeper, accAddr cosmos.AccAddress) bool {
	return accAddr.Equals(keeper.GetModuleAccAddress(AsgardName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(BondName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(ReserveName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(ModuleName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(MayaFund)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(AffiliateCollectorName))
}

func isModuleAccAddressV110(keeper keeper.Keeper, accAddr cosmos.AccAddress) bool {
	return accAddr.Equals(keeper.GetModuleAccAddress(AsgardName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(BondName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(ReserveName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(ModuleName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(MayaFund))
}

func isTradingHaltV65(ctx cosmos.Context, msg cosmos.Msg, mgr Manager) bool {
	switch m := msg.(type) {
	case *MsgSwap:
		whitelistedArbs := getWhitelistedArbs_deprecated(ctx, mgr)
		for _, raw := range whitelistedArbs {
			address, err := common.NewAddress(strings.TrimSpace(raw), mgr.GetVersion())
			if err != nil {
				ctx.Logger().Error("fail to parse address for trading halt check", "address", raw, "error", err)
				continue
			}
			if address.Equals(m.Tx.FromAddress) {
				return false
			}
		}
		source := common.EmptyChain
		if len(m.Tx.Coins) > 0 {
			source = m.Tx.Coins[0].Asset.GetLayer1Asset().Chain
		}
		target := m.TargetAsset.GetLayer1Asset().Chain
		return isChainTradingHalted_deprecated(ctx, mgr, source) || isChainTradingHalted_deprecated(ctx, mgr, target) || isGlobalTradingHalted_deprecated(ctx, mgr)
	case *MsgAddLiquidity:
		return isChainTradingHalted_deprecated(ctx, mgr, m.Asset.Chain) || isGlobalTradingHalted_deprecated(ctx, mgr)
	default:
		return isGlobalTradingHalted_deprecated(ctx, mgr)
	}
}

func refundTxV110(ctx cosmos.Context, tx ObservedTx, mgr Manager, refundCode uint32, refundReason, sourceModuleName string) error {
	// If THORNode recognize one of the coins, and therefore able to refund
	// withholding fees, refund all coins.

	refundCoins := make(common.Coins, 0)
	for _, coin := range tx.Tx.Coins {
		if coin.Asset.IsBase() && coin.Asset.GetChain().Equals(common.ETHChain) {
			continue
		}
		pool, err := mgr.Keeper().GetPool(ctx, coin.Asset.GetLayer1Asset())
		if err != nil {
			return fmt.Errorf("fail to get pool: %w", err)
		}

		// Only attempt an outbound if a fee can be taken from the coin.
		if coin.Asset.IsNativeBase() || !pool.BalanceCacao.IsZero() {
			toi := TxOutItem{
				Chain:       coin.Asset.GetChain(),
				InHash:      tx.Tx.ID,
				ToAddress:   tx.Tx.FromAddress,
				VaultPubKey: tx.ObservedPubKey,
				Coin:        coin,
				Memo:        NewRefundMemo(tx.Tx.ID).String(),
				ModuleName:  sourceModuleName,
			}

			success, err := mgr.TxOutStore().TryAddTxOutItem(ctx, mgr, toi, cosmos.ZeroUint())
			if err != nil {
				ctx.Logger().Error("fail to prepare outbound tx", "error", err)
				// concatenate the refund failure to refundReason
				refundReason = fmt.Sprintf("%s; fail to refund (%s): %s", refundReason, toi.Coin.String(), err)

				unrefundableCoinCleanup(ctx, mgr, toi, "failed_refund")
			}
			if success {
				refundCoins = append(refundCoins, toi.Coin)
			}
		}
		// Zombie coins are just dropped.
	}

	// For refund events, emit the event after the txout attempt in order to include the 'fail to refund' reason if unsuccessful.
	eventRefund := NewEventRefund(refundCode, refundReason, tx.Tx, common.NewFee(common.Coins{}, cosmos.ZeroUint()))
	if len(refundCoins) > 0 {
		// create a new TX based on the coins thorchain refund , some of the coins thorchain doesn't refund
		// coin thorchain doesn't have pool with , likely airdrop
		newTx := common.NewTx(tx.Tx.ID, tx.Tx.FromAddress, tx.Tx.ToAddress, tx.Tx.Coins, tx.Tx.Gas, tx.Tx.Memo)
		eventRefund = NewEventRefund(refundCode, refundReason, newTx, common.Fee{}) // fee param not used in downstream event
	}
	if err := mgr.EventMgr().EmitEvent(ctx, eventRefund); err != nil {
		return fmt.Errorf("fail to emit refund event: %w", err)
	}

	return nil
}

func refundBondV109(
	ctx cosmos.Context,
	tx common.Tx,
	acc cosmos.AccAddress,
	asset common.Asset,
	units cosmos.Uint,
	nodeAcc *NodeAccount,
	mgr Manager,
) error {
	if nodeAcc.Status == NodeActive {
		ctx.Logger().Info("node still active, cannot refund bond", "node address", nodeAcc.NodeAddress, "node pub key", nodeAcc.PubKeySet.Secp256k1)
		return nil
	}

	// ensures nodes don't return bond while being churned into the network
	// (removing their bond last second)
	if nodeAcc.Status == NodeReady {
		ctx.Logger().Info("node ready, cannot refund bond", "node address", nodeAcc.NodeAddress, "node pub key", nodeAcc.PubKeySet.Secp256k1)
		return nil
	}

	nodeBond, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, *nodeAcc)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get node liquidity bond (%s)", nodeAcc.NodeAddress))
	}

	ygg := Vault{}
	if mgr.Keeper().VaultExists(ctx, nodeAcc.PubKeySet.Secp256k1) {
		ygg, err = mgr.Keeper().GetVault(ctx, nodeAcc.PubKeySet.Secp256k1)
		if err != nil {
			return err
		}
		if !ygg.IsYggdrasil() {
			return errors.New("this is not a Yggdrasil vault")
		}
	}

	bp, err := mgr.Keeper().GetBondProviders(ctx, nodeAcc.NodeAddress)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get bond providers(%s)", nodeAcc.NodeAddress))
	}

	// Calculate total value (in rune) the Yggdrasil pool has
	yggRune, err := getTotalYggValueInRune(ctx, mgr.Keeper(), ygg)
	if err != nil {
		return fmt.Errorf("fail to get total ygg value in RUNE: %w", err)
	}

	if nodeBond.LT(yggRune) {
		ctx.Logger().Error("Node Account left with more funds in their Yggdrasil vault than their bond's value", "address", nodeAcc.NodeAddress, "ygg-value", yggRune, "bond", nodeBond)
	}
	// slash yggdrasil remains
	penaltyPts := mgr.Keeper().GetConfigInt64(ctx, constants.SlashPenalty)
	slashRune := common.GetUncappedShare(cosmos.NewUint(uint64(penaltyPts)), cosmos.NewUint(10_000), yggRune)
	if slashRune.GT(nodeBond) {
		slashRune = nodeBond
	}

	slashedAmount, _, err := mgr.Slasher().SlashNodeAccountLP(ctx, *nodeAcc, slashRune)
	if err != nil {
		return ErrInternal(err, "fail to slash node account")
	}

	if slashedAmount.LT(slashRune) {
		ctx.Logger().Error("slashed amount is less than slash rune", "slashed amount", slashedAmount, "slash rune", slashRune)
	}

	provider := bp.Get(acc)

	assets := []common.Asset{asset}
	if asset.IsEmpty() {
		if !units.IsZero() {
			return fmt.Errorf("units must be zero when asset is empty")
		}

		// if asset is empty, it means we are refunding all the bonds
		liquidityPools := GetLiquidityPools(mgr.GetVersion())
		assets = liquidityPools
	}

	if !provider.IsEmpty() && !nodeBond.IsZero() {
		var totalLPBonded cosmos.Uint
		var lps types.LiquidityProviders
		lps, err = mgr.Keeper().GetLiquidityProviderByAssets(ctx, assets, common.Address(acc.String()))
		if err != nil {
			return ErrInternal(err, fmt.Sprintf("fail to get liquidity provider %s, %s", acc, asset))
		}
		totalWithdrawnBondInCacao := cosmos.ZeroUint()
		for _, lp := range lps {
			withdrawUnits := units
			if withdrawUnits.IsZero() || withdrawUnits.GT(lp.Units) {
				withdrawUnits = lp.GetUnitsBondedToNode(nodeAcc.NodeAddress)
			}

			var withdrawnBondInCacao cosmos.Uint
			withdrawnBondInCacao, err = calcLiquidityInCacao(ctx, mgr, lp.Asset, withdrawUnits)
			if err != nil {
				return fmt.Errorf("fail to calc liquidity in CACAO: %w", err)
			}

			totalWithdrawnBondInCacao = totalWithdrawnBondInCacao.Add(withdrawnBondInCacao)
			// get total lp bonded value before unbonding lp
			totalLPBonded, err = mgr.Keeper().CalcLPLiquidityBond(ctx, common.Address(acc.String()), nodeAcc.NodeAddress)
			if err != nil {
				return fmt.Errorf("fail to calc lp liquidity bond: %w", err)
			}

			lp.Unbond(nodeAcc.NodeAddress, withdrawUnits)

			mgr.Keeper().SetLiquidityProvider(ctx, lp)

			// emit bond unlocked event
			fakeTx := common.Tx{}
			fakeTx.ID = common.BlankTxID
			fakeTx.FromAddress = nodeAcc.BondAddress
			fakeTx.ToAddress = common.Address(acc.String())
			unbondEvent := NewEventBondV105(lp.Asset, withdrawUnits, BondReturned, tx)
			if err = mgr.EventMgr().EmitEvent(ctx, unbondEvent); err != nil {
				ctx.Logger().Error("fail to emit unbond event", "error", err)
			}
		}

		if !totalWithdrawnBondInCacao.IsZero() {
			// If we are unbonding all of the units, remove the bond provider
			if totalLPBonded.Equal(totalWithdrawnBondInCacao) {
				bp.Unbond(provider.BondAddress)
			}
		}

		// calculate rewards for bond provider and payout
		if provider.HasRewards() {
			err = payBondProviderReward(ctx, mgr, provider, bp)
			if err != nil {
				return fmt.Errorf("fail to pay bond provider reward: %w", err)
			}
		}
	}

	if nodeAcc.RequestedToLeave {
		// when node already request to leave , it can't come back , here means the node already unbond
		// so set the node to disabled status
		nodeAcc.UpdateStatus(NodeDisabled, ctx.BlockHeight())
	}
	if err = mgr.Keeper().SetNodeAccount(ctx, *nodeAcc); err != nil {
		ctx.Logger().Error(fmt.Sprintf("fail to save node account(%s)", nodeAcc), "error", err)
		return err
	}
	if err = mgr.Keeper().SetBondProviders(ctx, bp); err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to save bond providers(%s)", bp.NodeAddress.String()))
	}

	if err = subsidizePoolsWithSlashBond(ctx, ygg.Coins, ygg, yggRune, slashedAmount, mgr); err != nil {
		ctx.Logger().Error("fail to subsidize pools with slash bond", "error", err)
	}
	// at this point , all coins in yggdrasil vault has been accounted for , and node already been slashed
	ygg.SubFunds(ygg.Coins)
	if err = mgr.Keeper().SetVault(ctx, ygg); err != nil {
		ctx.Logger().Error("fail to save yggdrasil vault", "error", err)
		return err
	}

	if err = mgr.Keeper().DeleteVault(ctx, ygg.PubKey); err != nil {
		return err
	}

	// Output bond events for the slashed and returned bond.
	if !slashRune.IsZero() {
		fakeTx := common.Tx{}
		fakeTx.ID = common.BlankTxID
		fakeTx.FromAddress = nodeAcc.BondAddress
		if err := mgr.EventMgr().EmitBondEvent(ctx, mgr, common.BaseNative, slashRune, BondCost, fakeTx); err != nil {
			ctx.Logger().Error("fail to emit bond event", "error", err)
		}
	}
	return nil
}

func refundBondV108(
	ctx cosmos.Context,
	tx common.Tx,
	acc cosmos.AccAddress,
	asset common.Asset,
	units cosmos.Uint,
	nodeAcc *NodeAccount,
	mgr Manager,
) error {
	if nodeAcc.Status == NodeActive {
		ctx.Logger().Info("node still active, cannot refund bond", "node address", nodeAcc.NodeAddress, "node pub key", nodeAcc.PubKeySet.Secp256k1)
		return nil
	}

	// ensures nodes don't return bond while being churned into the network
	// (removing their bond last second)
	if nodeAcc.Status == NodeReady {
		ctx.Logger().Info("node ready, cannot refund bond", "node address", nodeAcc.NodeAddress, "node pub key", nodeAcc.PubKeySet.Secp256k1)
		return nil
	}

	nodeBond, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, *nodeAcc)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get node liquidity bond (%s)", nodeAcc.NodeAddress))
	}

	ygg := Vault{}
	if mgr.Keeper().VaultExists(ctx, nodeAcc.PubKeySet.Secp256k1) {
		ygg, err = mgr.Keeper().GetVault(ctx, nodeAcc.PubKeySet.Secp256k1)
		if err != nil {
			return err
		}
		if !ygg.IsYggdrasil() {
			return errors.New("this is not a Yggdrasil vault")
		}
	}

	bp, err := mgr.Keeper().GetBondProviders(ctx, nodeAcc.NodeAddress)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get bond providers(%s)", nodeAcc.NodeAddress))
	}

	// Calculate total value (in rune) the Yggdrasil pool has
	yggRune, err := getTotalYggValueInRune(ctx, mgr.Keeper(), ygg)
	if err != nil {
		return fmt.Errorf("fail to get total ygg value in RUNE: %w", err)
	}

	if nodeBond.LT(yggRune) {
		ctx.Logger().Error("Node Account left with more funds in their Yggdrasil vault than their bond's value", "address", nodeAcc.NodeAddress, "ygg-value", yggRune, "bond", nodeBond)
	}
	// slash yggdrasil remains
	penaltyPts := fetchConfigInt64(ctx, mgr, constants.SlashPenalty)
	slashRune := common.GetUncappedShare(cosmos.NewUint(uint64(penaltyPts)), cosmos.NewUint(10_000), yggRune)
	if slashRune.GT(nodeBond) {
		slashRune = nodeBond
	}

	slashedAmount, _, err := mgr.Slasher().SlashNodeAccountLP(ctx, *nodeAcc, slashRune)
	if err != nil {
		return ErrInternal(err, "fail to slash node account")
	}

	if slashedAmount.LT(slashRune) {
		ctx.Logger().Error("slashed amount is less than slash rune", "slashed amount", slashedAmount, "slash rune", slashRune)
	}

	provider := bp.Get(acc)

	assets := []common.Asset{asset}
	if asset.IsEmpty() {
		if !units.IsZero() {
			return fmt.Errorf("units must be zero when asset is empty")
		}

		// if asset is empty, it means we are refunding all the bonds
		liquidityPools := GetLiquidityPools(mgr.GetVersion())
		assets = liquidityPools
	}

	if !provider.IsEmpty() && !nodeBond.IsZero() {
		var totalLPBonded cosmos.Uint
		lps, err := mgr.Keeper().GetLiquidityProviderByAssets(ctx, assets, common.Address(acc.String()))
		if err != nil {
			return ErrInternal(err, fmt.Sprintf("fail to get liquidity provider %s, %s", acc, asset))
		}
		totalWithdrawnBondInCacao := cosmos.ZeroUint()
		for _, lp := range lps {
			withdrawUnits := units
			if withdrawUnits.IsZero() || withdrawUnits.GT(lp.Units) {
				withdrawUnits = lp.GetUnitsBondedToNode(nodeAcc.NodeAddress)
			}

			var withdrawnBondInCacao cosmos.Uint
			withdrawnBondInCacao, err = calcLiquidityInCacao(ctx, mgr, asset, withdrawUnits)
			if err != nil {
				return fmt.Errorf("fail to calc liquidity in CACAO: %w", err)
			}

			totalWithdrawnBondInCacao = totalWithdrawnBondInCacao.Add(withdrawnBondInCacao)
			// get total lp bonded value before unbonding lp
			totalLPBonded, err = mgr.Keeper().CalcLPLiquidityBond(ctx, common.Address(acc.String()), nodeAcc.NodeAddress)
			if err != nil {
				return fmt.Errorf("fail to calc lp liquidity bond: %w", err)
			}

			lp.Unbond(nodeAcc.NodeAddress, withdrawUnits)

			mgr.Keeper().SetLiquidityProvider(ctx, lp)

			// emit bond unlocked event
			fakeTx := common.Tx{}
			fakeTx.ID = common.BlankTxID
			fakeTx.FromAddress = nodeAcc.BondAddress
			fakeTx.ToAddress = common.Address(acc.String())
			unbondEvent := NewEventBondV105(lp.Asset, withdrawUnits, BondReturned, tx)
			if err = mgr.EventMgr().EmitEvent(ctx, unbondEvent); err != nil {
				ctx.Logger().Error("fail to emit unbond event", "error", err)
			}
		}

		if !totalWithdrawnBondInCacao.IsZero() {
			// If we are unbonding all of the units, remove the bond provider
			if totalLPBonded.Equal(totalWithdrawnBondInCacao) {
				bp.Unbond(provider.BondAddress)
			}
		}

		// calculate rewards for bond provider and payout
		if provider.HasRewards() {
			err = payBondProviderReward(ctx, mgr, provider, bp)
			if err != nil {
				return fmt.Errorf("fail to pay bond provider reward: %w", err)
			}
		}
	}

	if nodeAcc.RequestedToLeave {
		// when node already request to leave , it can't come back , here means the node already unbond
		// so set the node to disabled status
		nodeAcc.UpdateStatus(NodeDisabled, ctx.BlockHeight())
	}
	if err := mgr.Keeper().SetNodeAccount(ctx, *nodeAcc); err != nil {
		ctx.Logger().Error(fmt.Sprintf("fail to save node account(%s)", nodeAcc), "error", err)
		return err
	}
	if err := mgr.Keeper().SetBondProviders(ctx, bp); err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to save bond providers(%s)", bp.NodeAddress.String()))
	}

	if err := subsidizePoolsWithSlashBond(ctx, ygg.Coins, ygg, yggRune, slashedAmount, mgr); err != nil {
		ctx.Logger().Error("fail to subsidize pools with slash bond", "error", err)
	}
	// at this point , all coins in yggdrasil vault has been accounted for , and node already been slashed
	ygg.SubFunds(ygg.Coins)
	if err := mgr.Keeper().SetVault(ctx, ygg); err != nil {
		ctx.Logger().Error("fail to save yggdrasil vault", "error", err)
		return err
	}

	if err := mgr.Keeper().DeleteVault(ctx, ygg.PubKey); err != nil {
		return err
	}

	// Output bond events for the slashed and returned bond.
	if !slashRune.IsZero() {
		fakeTx := common.Tx{}
		fakeTx.ID = common.BlankTxID
		fakeTx.FromAddress = nodeAcc.BondAddress
		if err := mgr.EventMgr().EmitBondEvent(ctx, mgr, common.BaseNative, slashRune, BondCost, fakeTx); err != nil {
			ctx.Logger().Error("fail to emit bond event", "error", err)
		}
	}
	return nil
}

func refundBondV107(
	ctx cosmos.Context,
	tx common.Tx,
	acc cosmos.AccAddress,
	asset common.Asset,
	units cosmos.Uint,
	nodeAcc *NodeAccount,
	mgr Manager,
) error {
	if nodeAcc.Status == NodeActive {
		ctx.Logger().Info("node still active, cannot refund bond", "node address", nodeAcc.NodeAddress, "node pub key", nodeAcc.PubKeySet.Secp256k1)
		return nil
	}

	// ensures nodes don't return bond while being churned into the network
	// (removing their bond last second)
	if nodeAcc.Status == NodeReady {
		ctx.Logger().Info("node ready, cannot refund bond", "node address", nodeAcc.NodeAddress, "node pub key", nodeAcc.PubKeySet.Secp256k1)
		return nil
	}

	nodeBond, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, *nodeAcc)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get node liquidity bond (%s)", nodeAcc.NodeAddress))
	}

	ygg := Vault{}
	if mgr.Keeper().VaultExists(ctx, nodeAcc.PubKeySet.Secp256k1) {
		ygg, err = mgr.Keeper().GetVault(ctx, nodeAcc.PubKeySet.Secp256k1)
		if err != nil {
			return err
		}
		if !ygg.IsYggdrasil() {
			return errors.New("this is not a Yggdrasil vault")
		}
	}

	bp, err := mgr.Keeper().GetBondProviders(ctx, nodeAcc.NodeAddress)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get bond providers(%s)", nodeAcc.NodeAddress))
	}

	// Calculate total value (in rune) the Yggdrasil pool has
	yggRune, err := getTotalYggValueInRune(ctx, mgr.Keeper(), ygg)
	if err != nil {
		return fmt.Errorf("fail to get total ygg value in RUNE: %w", err)
	}

	if nodeBond.LT(yggRune) {
		ctx.Logger().Error("Node Account left with more funds in their Yggdrasil vault than their bond's value", "address", nodeAcc.NodeAddress, "ygg-value", yggRune, "bond", nodeBond)
	}
	// slash yggdrasil remains
	penaltyPts := fetchConfigInt64(ctx, mgr, constants.SlashPenalty)
	slashRune := common.GetUncappedShare(cosmos.NewUint(uint64(penaltyPts)), cosmos.NewUint(10_000), yggRune)
	if slashRune.GT(nodeBond) {
		slashRune = nodeBond
	}

	slashedAmount, _, err := mgr.Slasher().SlashNodeAccountLP(ctx, *nodeAcc, slashRune)
	if err != nil {
		return ErrInternal(err, "fail to slash node account")
	}

	if slashedAmount.LT(slashRune) {
		ctx.Logger().Error("slashed amount is less than slash rune", "slashed amount", slashedAmount, "slash rune", slashRune)
	}

	provider := bp.Get(acc)

	assets := []common.Asset{asset}
	if asset.IsEmpty() {
		if !units.IsZero() {
			return fmt.Errorf("units must be zero when asset is empty")
		}

		// if asset is empty, it means we are refunding all the bonds
		liquidityPools := GetLiquidityPools(mgr.GetVersion())
		assets = liquidityPools
	}

	if !provider.IsEmpty() && !nodeBond.IsZero() {
		lps, err := mgr.Keeper().GetLiquidityProviderByAssets(ctx, assets, common.Address(acc.String()))
		if err != nil {
			return ErrInternal(err, fmt.Sprintf("fail to get liquidity provider %s, %s", acc, asset))
		}
		totalWithdrawnBondInCacao := cosmos.ZeroUint()
		for _, lp := range lps {
			withdrawUnits := units
			if withdrawUnits.IsZero() || withdrawUnits.GT(lp.Units) {
				withdrawUnits = lp.GetUnitsBondedToNode(nodeAcc.NodeAddress)
			}

			var withdrawnBondInCacao cosmos.Uint
			withdrawnBondInCacao, err = calcLiquidityInCacao(ctx, mgr, asset, withdrawUnits)
			if err != nil {
				return fmt.Errorf("fail to calc liquidity in CACAO: %w", err)
			}

			totalWithdrawnBondInCacao = totalWithdrawnBondInCacao.Add(withdrawnBondInCacao)
			lp.Unbond(nodeAcc.NodeAddress, withdrawUnits)

			mgr.Keeper().SetLiquidityProvider(ctx, lp)

			// emit bond unlocked event
			fakeTx := common.Tx{}
			fakeTx.ID = common.BlankTxID
			fakeTx.FromAddress = nodeAcc.BondAddress
			fakeTx.ToAddress = common.Address(acc.String())
			unbondEvent := NewEventBondV105(lp.Asset, withdrawUnits, BondReturned, tx)
			if err = mgr.EventMgr().EmitEvent(ctx, unbondEvent); err != nil {
				ctx.Logger().Error("fail to emit unbond event", "error", err)
			}
		}

		if !totalWithdrawnBondInCacao.IsZero() {
			// If we are unbonding all of the units, remove the bond provider
			var totalLPBonded cosmos.Uint
			totalLPBonded, err = mgr.Keeper().CalcLPLiquidityBond(ctx, common.Address(acc.String()), nodeAcc.NodeAddress)
			if err != nil {
				return fmt.Errorf("fail to calc lp liquidity bond: %w", err)
			}
			if totalLPBonded.Equal(totalWithdrawnBondInCacao) {
				bp.Unbond(provider.BondAddress)
			}

		}

		// calculate rewards for bond provider and payout
		if provider.HasRewards() {
			err = payBondProviderReward(ctx, mgr, provider, bp)
			if err != nil {
				return fmt.Errorf("fail to pay bond provider reward: %w", err)
			}
		}
	}

	if nodeAcc.RequestedToLeave {
		// when node already request to leave , it can't come back , here means the node already unbond
		// so set the node to disabled status
		nodeAcc.UpdateStatus(NodeDisabled, ctx.BlockHeight())
	}
	if err := mgr.Keeper().SetNodeAccount(ctx, *nodeAcc); err != nil {
		ctx.Logger().Error(fmt.Sprintf("fail to save node account(%s)", nodeAcc), "error", err)
		return err
	}
	if err := mgr.Keeper().SetBondProviders(ctx, bp); err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to save bond providers(%s)", bp.NodeAddress.String()))
	}

	if err := subsidizePoolsWithSlashBond(ctx, ygg.Coins, ygg, yggRune, slashedAmount, mgr); err != nil {
		ctx.Logger().Error("fail to subsidize pools with slash bond", "error", err)
	}
	// at this point , all coins in yggdrasil vault has been accounted for , and node already been slashed
	ygg.SubFunds(ygg.Coins)
	if err := mgr.Keeper().SetVault(ctx, ygg); err != nil {
		ctx.Logger().Error("fail to save yggdrasil vault", "error", err)
		return err
	}

	if err := mgr.Keeper().DeleteVault(ctx, ygg.PubKey); err != nil {
		return err
	}

	// Output bond events for the slashed and returned bond.
	if !slashRune.IsZero() {
		fakeTx := common.Tx{}
		fakeTx.ID = common.BlankTxID
		fakeTx.FromAddress = nodeAcc.BondAddress
		if err := mgr.EventMgr().EmitBondEvent(ctx, mgr, common.BaseNative, slashRune, BondCost, fakeTx); err != nil {
			ctx.Logger().Error("fail to emit bond event", "error", err)
		}
	}
	return nil
}

func refundBondV105(
	ctx cosmos.Context,
	tx common.Tx,
	acc cosmos.AccAddress,
	asset common.Asset,
	units cosmos.Uint,
	nodeAcc *NodeAccount,
	mgr Manager,
) error {
	if nodeAcc.Status == NodeActive {
		ctx.Logger().Info("node still active, cannot refund bond", "node address", nodeAcc.NodeAddress, "node pub key", nodeAcc.PubKeySet.Secp256k1)
		return nil
	}

	// ensures nodes don't return bond while being churned into the network
	// (removing their bond last second)
	if nodeAcc.Status == NodeReady {
		ctx.Logger().Info("node ready, cannot refund bond", "node address", nodeAcc.NodeAddress, "node pub key", nodeAcc.PubKeySet.Secp256k1)
		return nil
	}

	nodeBond, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, *nodeAcc)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get node liquidity bond (%s)", nodeAcc.NodeAddress))
	}

	ygg := Vault{}
	if mgr.Keeper().VaultExists(ctx, nodeAcc.PubKeySet.Secp256k1) {
		ygg, err = mgr.Keeper().GetVault(ctx, nodeAcc.PubKeySet.Secp256k1)
		if err != nil {
			return err
		}
		if !ygg.IsYggdrasil() {
			return errors.New("this is not a Yggdrasil vault")
		}
	}

	bp, err := mgr.Keeper().GetBondProviders(ctx, nodeAcc.NodeAddress)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get bond providers(%s)", nodeAcc.NodeAddress))
	}

	// Calculate total value (in rune) the Yggdrasil pool has
	yggRune, err := getTotalYggValueInRune(ctx, mgr.Keeper(), ygg)
	if err != nil {
		return fmt.Errorf("fail to get total ygg value in RUNE: %w", err)
	}

	if nodeBond.LT(yggRune) {
		ctx.Logger().Error("Node Account left with more funds in their Yggdrasil vault than their bond's value", "address", nodeAcc.NodeAddress, "ygg-value", yggRune, "bond", nodeBond)
	}
	// slash yggdrasil remains
	penaltyPts := fetchConfigInt64(ctx, mgr, constants.SlashPenalty)
	slashRune := common.GetUncappedShare(cosmos.NewUint(uint64(penaltyPts)), cosmos.NewUint(10_000), yggRune)
	if slashRune.GT(nodeBond) {
		slashRune = nodeBond
	}

	slashedAmount, _, err := mgr.Slasher().SlashNodeAccountLP(ctx, *nodeAcc, slashRune)
	if err != nil {
		return ErrInternal(err, "fail to slash node account")
	}

	if slashedAmount.LT(slashRune) {
		ctx.Logger().Error("slashed amount is less than slash rune", "slashed amount", slashedAmount, "slash rune", slashRune)
	}

	provider := bp.Get(acc)

	assets := []common.Asset{asset}
	if asset.IsEmpty() {
		if !units.IsZero() {
			return fmt.Errorf("units must be zero when asset is empty")
		}

		// if asset is empty, it means we are refunding all the bonds
		liquidityPools := GetLiquidityPools(mgr.GetVersion())
		assets = liquidityPools
	}

	if !provider.IsEmpty() && !nodeBond.IsZero() {
		lps, err := mgr.Keeper().GetLiquidityProviderByAssets(ctx, assets, common.Address(acc.String()))
		if err != nil {
			return ErrInternal(err, fmt.Sprintf("fail to get liquidity provider %s, %s", acc, asset))
		}
		totalWithdrawnBondInCacao := cosmos.ZeroUint()
		for _, lp := range lps {
			withdrawUnits := units
			if withdrawUnits.IsZero() || withdrawUnits.GT(lp.Units) {
				withdrawUnits = lp.GetUnitsBondedToNode(nodeAcc.NodeAddress)
			}

			withdrawnBondInCacao, err := calcLiquidityInCacao(ctx, mgr, asset, withdrawUnits)
			if err != nil {
				return fmt.Errorf("fail to calc liquidity in CACAO: %w", err)
			}

			totalWithdrawnBondInCacao = totalWithdrawnBondInCacao.Add(withdrawnBondInCacao)
			lp.Unbond(nodeAcc.NodeAddress, withdrawUnits)

			mgr.Keeper().SetLiquidityProvider(ctx, lp)

			// emit bond returned event
			fakeTx := common.Tx{}
			fakeTx.ID = common.BlankTxID
			fakeTx.FromAddress = nodeAcc.BondAddress
			fakeTx.ToAddress = common.Address(acc.String())
			unbondEvent := NewEventBondV105(lp.Asset, withdrawUnits, BondReturned, tx)
			if err := mgr.EventMgr().EmitEvent(ctx, unbondEvent); err != nil {
				ctx.Logger().Error("fail to emit unbond event", "error", err)
			}
		}

		if !totalWithdrawnBondInCacao.IsZero() {
			// If we are unbonding all of the units, remove the bond provider
			totalLPBonded, err := mgr.Keeper().CalcLPLiquidityBond(ctx, common.Address(acc.String()), nodeAcc.NodeAddress)
			if err != nil {
				return fmt.Errorf("fail to calc lp liquidity bond: %w", err)
			}
			if totalLPBonded.Equal(totalWithdrawnBondInCacao) {
				bp.Unbond(provider.BondAddress)
			}

			// calculate rewards for bond provider
			// Rewards * (withdrawnBondInCACAO / NodeBond)
			if !nodeAcc.Reward.IsZero() {
				toAddress, err := common.NewAddress(provider.BondAddress.String(), GetCurrentVersion())
				if err != nil {
					return fmt.Errorf("fail to parse bond address: %w", err)
				}

				bondRewards := common.GetSafeShare(totalWithdrawnBondInCacao, nodeBond, nodeAcc.Reward)
				nodeAcc.Reward = common.SafeSub(nodeAcc.Reward, bondRewards)

				// refund bond rewards
				txOutItem := TxOutItem{
					Chain:      common.BaseAsset().Chain,
					ToAddress:  toAddress,
					InHash:     tx.ID,
					Coin:       common.NewCoin(common.BaseAsset(), bondRewards),
					ModuleName: BondName,
				}
				_, err = mgr.TxOutStore().TryAddTxOutItem(ctx, mgr, txOutItem, cosmos.ZeroUint())
				if err != nil {
					return fmt.Errorf("fail to add outbound tx: %w", err)
				}

				bondEvent := NewEventBondV105(common.BaseNative, bondRewards, BondReturned, tx)
				if err := mgr.EventMgr().EmitEvent(ctx, bondEvent); err != nil {
					ctx.Logger().Error("fail to emit bond event", "error", err)
				}
			}
		}
	}

	if nodeAcc.RequestedToLeave {
		// when node already request to leave , it can't come back , here means the node already unbond
		// so set the node to disabled status
		nodeAcc.UpdateStatus(NodeDisabled, ctx.BlockHeight())
	}
	if err := mgr.Keeper().SetNodeAccount(ctx, *nodeAcc); err != nil {
		ctx.Logger().Error(fmt.Sprintf("fail to save node account(%s)", nodeAcc), "error", err)
		return err
	}
	if err := mgr.Keeper().SetBondProviders(ctx, bp); err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to save bond providers(%s)", bp.NodeAddress.String()))
	}

	if err := subsidizePoolsWithSlashBond(ctx, ygg.Coins, ygg, yggRune, slashedAmount, mgr); err != nil {
		ctx.Logger().Error("fail to subsidize pools with slash bond", "error", err)
	}
	// at this point , all coins in yggdrasil vault has been accounted for , and node already been slashed
	ygg.SubFunds(ygg.Coins)
	if err := mgr.Keeper().SetVault(ctx, ygg); err != nil {
		ctx.Logger().Error("fail to save yggdrasil vault", "error", err)
		return err
	}

	if err := mgr.Keeper().DeleteVault(ctx, ygg.PubKey); err != nil {
		return err
	}

	// Output bond events for the slashed and returned bond.
	if !slashRune.IsZero() {
		fakeTx := common.Tx{}
		fakeTx.ID = common.BlankTxID
		fakeTx.FromAddress = nodeAcc.BondAddress
		if err := mgr.EventMgr().EmitBondEvent(ctx, mgr, common.BaseNative, slashRune, BondCost, fakeTx); err != nil {
			ctx.Logger().Error("fail to emit bond event", "error", err)
		}
	}
	return nil
}

func refundTxV47(ctx cosmos.Context, tx ObservedTx, mgr Manager, refundCode uint32, refundReason, nativeRuneModuleName string) error {
	// If THORNode recognize one of the coins, and therefore able to refund
	// withholding fees, refund all coins.

	addEvent := func(refundCoins common.Coins) error {
		eventRefund := NewEventRefund(refundCode, refundReason, tx.Tx, common.NewFee(common.Coins{}, cosmos.ZeroUint()))
		if len(refundCoins) > 0 {
			// create a new TX based on the coins thorchain refund , some of the coins thorchain doesn't refund
			// coin thorchain doesn't have pool with , likely airdrop
			newTx := common.NewTx(tx.Tx.ID, tx.Tx.FromAddress, tx.Tx.ToAddress, tx.Tx.Coins, tx.Tx.Gas, tx.Tx.Memo)

			// all the coins in tx.Tx should belongs to the same chain
			transactionFee := mgr.GasMgr().GetFeeDeprecated(ctx, tx.Tx.Chain, common.BaseAsset())
			fee := getFeeDeprecated(tx.Tx.Coins, refundCoins, transactionFee)
			eventRefund = NewEventRefund(refundCode, refundReason, newTx, fee)
		}
		if err := mgr.EventMgr().EmitEvent(ctx, eventRefund); err != nil {
			return fmt.Errorf("fail to emit refund event: %w", err)
		}
		return nil
	}

	// for BASEChain transactions, create the event before we txout. For other
	// chains, do it after. The reason for this is we need to make sure the
	// first event (refund) is created, before we create the outbound events
	// (second). Because its BASEChain, its safe to assume all the coins are
	// safe to send back. Where as for external coins, we cannot make this
	// assumption (ie coins we don't have pools for and therefore, don't know
	// the value of it relative to rune)
	if tx.Tx.Chain.Equals(common.BASEChain) {
		if err := addEvent(tx.Tx.Coins); err != nil {
			return err
		}
	}
	refundCoins := make(common.Coins, 0)
	for _, coin := range tx.Tx.Coins {
		if coin.Asset.IsBase() && coin.Asset.GetChain().Equals(common.ETHChain) {
			continue
		}
		pool, err := mgr.Keeper().GetPool(ctx, coin.Asset)
		if err != nil {
			return fmt.Errorf("fail to get pool: %w", err)
		}

		if coin.Asset.IsBase() || !pool.BalanceCacao.IsZero() {
			toi := TxOutItem{
				Chain:       coin.Asset.GetChain(),
				InHash:      tx.Tx.ID,
				ToAddress:   tx.Tx.FromAddress,
				VaultPubKey: tx.ObservedPubKey,
				Coin:        coin,
				Memo:        NewRefundMemo(tx.Tx.ID).String(),
				ModuleName:  nativeRuneModuleName,
			}

			success, err := mgr.TxOutStore().TryAddTxOutItem(ctx, mgr, toi, cosmos.ZeroUint())
			if err != nil {
				ctx.Logger().Error("fail to prepare outbund tx", "error", err)
				// concatenate the refund failure to refundReason
				refundReason = fmt.Sprintf("%s; fail to refund (%s): %s", refundReason, toi.Coin.String(), err)
			}
			if success {
				refundCoins = append(refundCoins, toi.Coin)
			}
		}
		// Zombie coins are just dropped.
	}
	if !tx.Tx.Chain.Equals(common.BASEChain) {
		if err := addEvent(refundCoins); err != nil {
			return err
		}
	}

	return nil
}

func refundTxV104(ctx cosmos.Context, tx ObservedTx, mgr Manager, refundCode uint32, refundReason, nativeRuneModuleName string) error {
	// If THORNode recognize one of the coins, and therefore able to refund
	// withholding fees, refund all coins.

	addEvent := func(refundCoins common.Coins) error {
		eventRefund := NewEventRefund(refundCode, refundReason, tx.Tx, common.NewFee(common.Coins{}, cosmos.ZeroUint()))
		if len(refundCoins) > 0 {
			// create a new TX based on the coins thorchain refund , some of the coins thorchain doesn't refund
			// coin thorchain doesn't have pool with , likely airdrop
			newTx := common.NewTx(tx.Tx.ID, tx.Tx.FromAddress, tx.Tx.ToAddress, tx.Tx.Coins, tx.Tx.Gas, tx.Tx.Memo)

			// all the coins in tx.Tx should belongs to the same chain
			transactionFee := mgr.GasMgr().GetFeeDeprecated(ctx, tx.Tx.Chain, common.BaseAsset())
			fee := getFeeDeprecated(tx.Tx.Coins, refundCoins, transactionFee)
			eventRefund = NewEventRefund(refundCode, refundReason, newTx, fee)
		}
		if err := mgr.EventMgr().EmitEvent(ctx, eventRefund); err != nil {
			return fmt.Errorf("fail to emit refund event: %w", err)
		}
		return nil
	}

	// for BASEChain transactions, create the event before we txout. For other
	// chains, do it after. The reason for this is we need to make sure the
	// first event (refund) is created, before we create the outbound events
	// (second). Because its BASEChain, its safe to assume all the coins are
	// safe to send back. Where as for external coins, we cannot make this
	// assumption (ie coins we don't have pools for and therefore, don't know
	// the value of it relative to rune)
	if tx.Tx.Chain.Equals(common.BASEChain) {
		if err := addEvent(tx.Tx.Coins); err != nil {
			return err
		}
	}
	refundCoins := make(common.Coins, 0)
	for _, coin := range tx.Tx.Coins {
		if coin.Asset.IsBase() && coin.Asset.GetChain().Equals(common.ETHChain) {
			continue
		}
		pool, err := mgr.Keeper().GetPool(ctx, coin.Asset.GetLayer1Asset())
		if err != nil {
			return fmt.Errorf("fail to get pool: %w", err)
		}

		if coin.Asset.IsBase() || !pool.BalanceCacao.IsZero() {
			toi := TxOutItem{
				Chain:       coin.Asset.GetChain(),
				InHash:      tx.Tx.ID,
				ToAddress:   tx.Tx.FromAddress,
				VaultPubKey: tx.ObservedPubKey,
				Coin:        coin,
				Memo:        NewRefundMemo(tx.Tx.ID).String(),
				ModuleName:  nativeRuneModuleName,
			}

			var success bool
			success, err = mgr.TxOutStore().TryAddTxOutItem(ctx, mgr, toi, cosmos.ZeroUint())
			if err != nil {
				ctx.Logger().Error("fail to prepare outbund tx", "error", err)
				// concatenate the refund failure to refundReason
				refundReason = fmt.Sprintf("%s; fail to refund (%s): %s", refundReason, toi.Coin.String(), err)
			}
			if success {
				refundCoins = append(refundCoins, toi.Coin)
			}
		}
		// Zombie coins are just dropped.
	}
	if !tx.Tx.Chain.Equals(common.BASEChain) {
		if err := addEvent(refundCoins); err != nil {
			return err
		}
	}

	return nil
}

func refundBondV92(ctx cosmos.Context, tx common.Tx, acc cosmos.AccAddress, nodeAcc *NodeAccount, mgr Manager) error {
	if nodeAcc.Status == NodeActive {
		ctx.Logger().Info("node still active, cannot refund bond", "node address", nodeAcc.NodeAddress, "node pub key", nodeAcc.PubKeySet.Secp256k1)
		return nil
	}

	// ensures nodes don't return bond while being churned into the network
	// (removing their bond last second)
	if nodeAcc.Status == NodeReady {
		ctx.Logger().Info("node ready, cannot refund bond", "node address", nodeAcc.NodeAddress, "node pub key", nodeAcc.PubKeySet.Secp256k1)
		return nil
	}

	nodeBond, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, *nodeAcc)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get node liquidity bond (%s)", nodeAcc.NodeAddress))
	}

	ygg := Vault{}
	if mgr.Keeper().VaultExists(ctx, nodeAcc.PubKeySet.Secp256k1) {
		ygg, err = mgr.Keeper().GetVault(ctx, nodeAcc.PubKeySet.Secp256k1)
		if err != nil {
			return err
		}
		if !ygg.IsYggdrasil() {
			return errors.New("this is not a Yggdrasil vault")
		}
	}

	bp, err := mgr.Keeper().GetBondProviders(ctx, nodeAcc.NodeAddress)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get bond providers(%s)", nodeAcc.NodeAddress))
	}

	// Calculate total value (in rune) the Yggdrasil pool has
	yggRune, err := getTotalYggValueInRune(ctx, mgr.Keeper(), ygg)
	if err != nil {
		return fmt.Errorf("fail to get total ygg value in RUNE: %w", err)
	}

	if nodeBond.LT(yggRune) {
		ctx.Logger().Error("Node Account left with more funds in their Yggdrasil vault than their bond's value", "address", nodeAcc.NodeAddress, "ygg-value", yggRune, "bond", nodeBond)
	}
	// slash yggdrasil remains
	penaltyPts := fetchConfigInt64(ctx, mgr, constants.SlashPenalty)
	slashRune := common.GetUncappedShare(cosmos.NewUint(uint64(penaltyPts)), cosmos.NewUint(10_000), yggRune)
	if slashRune.GT(nodeBond) {
		slashRune = nodeBond
	}

	slashedAmount, _, err := mgr.Slasher().SlashNodeAccountLP(ctx, *nodeAcc, slashRune)
	if err != nil {
		return ErrInternal(err, "fail to slash node account")
	}

	if slashedAmount.LT(slashRune) {
		ctx.Logger().Error("slashed amount is less than slash rune", "slashed amount", slashedAmount, "slash rune", slashRune)
	}

	provider := bp.Get(acc)

	nodeBond, err = mgr.Keeper().CalcNodeLiquidityBond(ctx, *nodeAcc)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get node liquidity bond (%s)", nodeAcc.NodeAddress))
	}

	providerBond, err := mgr.Keeper().CalcLPLiquidityBond(ctx, common.Address(provider.BondAddress.String()), nodeAcc.NodeAddress)
	if err != nil {
		return ErrInternal(err, "fail to get bond provider liquidity")
	}

	if !provider.IsEmpty() && !nodeBond.IsZero() && !providerBond.IsZero() {

		bp.Unbond(provider.BondAddress)

		toAddress, err := common.NewAddress(provider.BondAddress.String(), GetCurrentVersion())
		if err != nil {
			return fmt.Errorf("fail to parse bond address: %w", err)
		}

		// calculate rewards for bond provider
		//  Rewards * (ProviderBond / NodeBond)
		if !nodeAcc.Reward.IsZero() {
			bondRewards := common.GetSafeShare(providerBond, nodeBond, nodeAcc.Reward)
			nodeAcc.Reward = common.SafeSub(nodeAcc.Reward, bondRewards)

			// refund bond
			txOutItem := TxOutItem{
				Chain:      common.BaseAsset().Chain,
				ToAddress:  toAddress,
				InHash:     tx.ID,
				Coin:       common.NewCoin(common.BaseAsset(), bondRewards),
				ModuleName: BondName,
			}
			_, err = mgr.TxOutStore().TryAddTxOutItem(ctx, mgr, txOutItem, cosmos.ZeroUint())
			if err != nil {
				return fmt.Errorf("fail to add outbound tx: %w", err)
			}

			bondEvent := NewEventBond(bondRewards, BondReturned, tx)
			if err := mgr.EventMgr().EmitEvent(ctx, bondEvent); err != nil {
				ctx.Logger().Error("fail to emit bond event", "error", err)
			}
		}
	}

	if nodeAcc.RequestedToLeave {
		// when node already request to leave , it can't come back , here means the node already unbond
		// so set the node to disabled status
		nodeAcc.UpdateStatus(NodeDisabled, ctx.BlockHeight())
	}
	if err := mgr.Keeper().SetNodeAccount(ctx, *nodeAcc); err != nil {
		ctx.Logger().Error(fmt.Sprintf("fail to save node account(%s)", nodeAcc), "error", err)
		return err
	}
	if err := mgr.Keeper().SetBondProviders(ctx, bp); err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to save bond providers(%s)", bp.NodeAddress.String()))
	}

	if err := subsidizePoolsWithSlashBond(ctx, ygg.Coins, ygg, yggRune, slashedAmount, mgr); err != nil {
		ctx.Logger().Error("fail to subsidize pools with slash bond", "error", err)
	}
	// at this point , all coins in yggdrasil vault has been accounted for , and node already been slashed
	ygg.SubFunds(ygg.Coins)
	if err := mgr.Keeper().SetVault(ctx, ygg); err != nil {
		ctx.Logger().Error("fail to save yggdrasil vault", "error", err)
		return err
	}

	if err := mgr.Keeper().DeleteVault(ctx, ygg.PubKey); err != nil {
		return err
	}

	// Output bond events for the slashed and returned bond.
	if !slashRune.IsZero() {
		fakeTx := common.Tx{}
		fakeTx.ID = common.BlankTxID
		fakeTx.FromAddress = nodeAcc.BondAddress
		bondEvent := NewEventBond(slashRune, BondCost, fakeTx)
		if err := mgr.EventMgr().EmitEvent(ctx, bondEvent); err != nil {
			ctx.Logger().Error("fail to emit bond event", "error", err)
		}
	}
	return nil
}

// addGasFees to vault
// addGasFees to vault
func addGasFeesV127(ctx cosmos.Context, mgr Manager, tx ObservedTx) error {
	if tx.Tx.Gas.IsEmpty() {
		return nil
	}

	// If the transaction wasn't from a known vault, then no relevance for known vaults or pools.
	if !mgr.Keeper().VaultExists(ctx, tx.ObservedPubKey) {
		return nil
	}

	// Since a known vault has spent gas, definitely deduct that gas from the vault's balance
	vault, err := mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
	if err != nil {
		return err
	}

	vault.SubFunds(tx.Tx.Gas.ToCoins())
	if err := mgr.Keeper().SetVault(ctx, vault); err != nil {
		return err
	}

	// If the vault is an InactiveVault doing an automatic refund,
	// any balance is not represented in the pools,
	// so the Reserve should not reimburse the gas pool.
	if vault.Status == InactiveVault {
		return nil
	}

	// when ragnarok is in progress, if the tx is for gas coin then don't reimburse the pool with reserve
	// liquidity providers they need to pay their own gas
	// if the outbound coin is not gas asset, then reserve will reimburse it , otherwise the gas asset pool will be in a loss
	if mgr.Keeper().RagnarokInProgress(ctx) {
		gasAsset := tx.Tx.Chain.GetGasAsset()
		if !tx.Tx.Coins.GetCoin(gasAsset).IsEmpty() {
			return nil
		}
	}

	// Add the gas to the gas manager to be reimbursed by the Reserve.
	outAsset := common.EmptyAsset
	if len(tx.Tx.Coins) != 0 {
		// Use the first Coin's Asset to indicate the associated outbound Asset for this Gas.
		outAsset = tx.Tx.Coins[0].Asset
	}
	mgr.GasMgr().AddGasAsset(outAsset, tx.Tx.Gas, true)
	return nil
}

func addGasFeesV108(ctx cosmos.Context, mgr Manager, tx ObservedTx) error {
	if len(tx.Tx.Gas) == 0 {
		return nil
	}
	gasFee := tx.Tx.Gas
	// if tx is from THORChain get fee from chain, otherwise use from Tx Gas
	if tx.Tx.Chain.Equals(common.THORChain) {
		gasFeeAmt := mgr.GasMgr().GetGasRate(ctx, tx.Tx.Chain)
		gasFeeCoin := common.NewCoin(tx.Tx.Chain.GetGasAsset(), gasFeeAmt)
		gasFee = common.Gas{gasFeeCoin}
	}
	if mgr.Keeper().RagnarokInProgress(ctx) {
		// when ragnarok is in progress, if the tx is for gas coin then doesn't subsidise the pool with reserve
		// liquidity providers they need to pay their own gas
		// if the outbound coin is not gas asset, then reserve will subsidise it , otherwise the gas asset pool will be in a loss
		gasAsset := tx.Tx.Chain.GetGasAsset()
		if tx.Tx.Coins.GetCoin(gasAsset).IsEmpty() {
			mgr.GasMgr().AddGasAsset(common.EmptyAsset, gasFee, true)
		}
	} else {
		mgr.GasMgr().AddGasAsset(common.EmptyAsset, gasFee, true)
	}
	// Subtract from the vault
	if mgr.Keeper().VaultExists(ctx, tx.ObservedPubKey) {
		vault, err := mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
		if err != nil {
			return err
		}

		vault.SubFunds(gasFee.ToCoins())

		if err = mgr.Keeper().SetVault(ctx, vault); err != nil {
			return err
		}
	}
	return nil
}

// addGasFees to vault
func addGasFeesV1(ctx cosmos.Context, mgr Manager, tx ObservedTx) error {
	if len(tx.Tx.Gas) == 0 {
		return nil
	}
	if mgr.Keeper().RagnarokInProgress(ctx) {
		// when ragnarok is in progress, if the tx is for gas coin then doesn't subsidise the pool with reserve
		// liquidity providers they need to pay their own gas
		// if the outbound coin is not gas asset, then reserve will subsidise it , otherwise the gas asset pool will be in a loss
		gasAsset := tx.Tx.Chain.GetGasAsset()
		if tx.Tx.Coins.GetCoin(gasAsset).IsEmpty() {
			mgr.GasMgr().AddGasAsset(common.EmptyAsset, tx.Tx.Gas, true)
		}
	} else {
		mgr.GasMgr().AddGasAsset(common.EmptyAsset, tx.Tx.Gas, true)
	}
	// Subtract from the vault
	if mgr.Keeper().VaultExists(ctx, tx.ObservedPubKey) {
		vault, err := mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
		if err != nil {
			return err
		}

		vault.SubFunds(tx.Tx.Gas.ToCoins())

		if err := mgr.Keeper().SetVault(ctx, vault); err != nil {
			return err
		}
	}
	return nil
}

func addSwapDirectV112(ctx cosmos.Context, mgr Manager, msg MsgSwap) {
	if msg.Tx.Coins.IsEmpty() {
		return
	}

	totalAffFee := msg.GetTotalAffiliateFee()
	if !totalAffFee.IsZero() {
		// Distribute affiliate fees
		totalAffiliateFee, err := skimAffiliateFees(ctx, mgr, msg.Tx, msg.Signer, msg.Tx.Memo)
		if err != nil {
			ctx.Logger().Error("fail to skim affiliate fees", "error", err)
		}
		// Reduce main swap amount by total distributed affiliate fee
		msg.Tx.Coins[0].Amount = common.SafeSub(msg.Tx.Coins[0].Amount, totalAffiliateFee)
	}

	// Queue the main swap
	if err := mgr.Keeper().SetSwapQueueItem(ctx, msg, 0); err != nil {
		ctx.Logger().Error("fail to add swap to queue", "error", err)
	}
}

func getPreferredAssetSwapThresholdV118(ctx cosmos.Context, mgr Manager, preferredAsset common.Asset) cosmos.Uint {
	// trigger the preferred asset swap if accrued CACAO is greater than the value of
	// PreferredAssetOutboundFeeMultiplier (default = 100) x current outbound fee of preferred asset chain
	if preferredAsset.IsEmpty() || preferredAsset.IsNativeBase() {
		return cosmos.ZeroUint()
	}
	ofCacao := mgr.GasMgr().GetFeeDeprecated(ctx, preferredAsset.Chain, common.BaseNative)
	multiplier := mgr.Keeper().GetConfigInt64(ctx, constants.PreferredAssetOutboundFeeMultiplier)
	threshold := ofCacao.Mul(cosmos.NewUint(uint64(multiplier)))
	ctx.Logger().Debug("getPreferredAssetSwapThreshold", "preferredAsset", preferredAsset, "ofCacao", ofCacao, "multiplier", multiplier, "threshold", threshold)
	return threshold
}

func getPreferredAssetSwapThresholdV1(ctx cosmos.Context, mgr Manager, preferredAsset common.Asset) cosmos.Uint {
	// trigger the preferred asset swap if accrued CACAO is greater than the value of
	// PreferredAssetOutboundFeeMultiplier (default = 100) x current outbound fee of preferred asset chain
	if preferredAsset.IsEmpty() {
		return cosmos.ZeroUint()
	}
	ofCacao := mgr.GasMgr().GetFeeDeprecated(ctx, preferredAsset.Chain, common.BaseNative)
	multiplier := fetchConfigInt64(ctx, mgr, constants.PreferredAssetOutboundFeeMultiplier)
	threshold := ofCacao.Mul(cosmos.NewUint(uint64(multiplier)))
	ctx.Logger().Debug("getPreferredAssetSwapThreshold", "preferredAsset", preferredAsset, "ofCacao", ofCacao, "multiplier", multiplier, "threshold", threshold)
	return threshold
}

func refundTxV112(ctx cosmos.Context, tx ObservedTx, mgr Manager, refundCode uint32, refundReason, nativeRuneModuleName string) error {
	// If THORNode recognize one of the coins, and therefore able to refund
	// withholding fees, refund all coins.

	refundCoins := make(common.Coins, 0)
	for _, coin := range tx.Tx.Coins {
		if coin.Asset.IsBase() && coin.Asset.GetChain().Equals(common.ETHChain) {
			continue
		}
		pool, err := mgr.Keeper().GetPool(ctx, coin.Asset.GetLayer1Asset())
		if err != nil {
			return fmt.Errorf("fail to get pool: %w", err)
		}

		// Only attempt an outbound if a fee can be taken from the coin.
		if coin.Asset.IsBase() || !pool.BalanceCacao.IsZero() {
			toAddr := tx.Tx.FromAddress
			memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), tx.Tx.Memo)
			if err == nil && memo.IsType(TxSwap) && !memo.GetRefundAddress().IsEmpty() && !coin.Asset.GetChain().IsBASEChain() {
				// If the memo specifies a refund address, send the refund to that address. If
				// refund memo can't be parsed or is invalid for the refund chain, it will
				// default back to the sender address
				if memo.GetRefundAddress().IsChain(coin.Asset.GetChain(), mgr.GetVersion()) {
					toAddr = memo.GetRefundAddress()
				}
			}

			toi := TxOutItem{
				Chain:       coin.Asset.GetChain(),
				InHash:      tx.Tx.ID,
				ToAddress:   toAddr,
				VaultPubKey: tx.ObservedPubKey,
				Coin:        coin,
				Memo:        NewRefundMemo(tx.Tx.ID).String(),
				ModuleName:  nativeRuneModuleName,
			}

			success, err := mgr.TxOutStore().TryAddTxOutItem(ctx, mgr, toi, cosmos.ZeroUint())
			if err != nil {
				ctx.Logger().Error("fail to prepare outbound tx", "error", err)
				// concatenate the refund failure to refundReason
				refundReason = fmt.Sprintf("%s; fail to refund (%s): %s", refundReason, toi.Coin.String(), err)

				unrefundableCoinCleanup(ctx, mgr, toi, "failed_refund")
			}
			if success {
				refundCoins = append(refundCoins, toi.Coin)
			}
		}
		// Zombie coins are just dropped.
	}

	// For refund events, emit the event after the txout attempt in order to include the 'fail to refund' reason if unsuccessful.
	eventRefund := NewEventRefund(refundCode, refundReason, tx.Tx, common.NewFee(common.Coins{}, cosmos.ZeroUint()))
	if len(refundCoins) > 0 {
		// create a new TX based on the coins thorchain refund , some of the coins thorchain doesn't refund
		// coin thorchain doesn't have pool with , likely airdrop
		newTx := common.NewTx(tx.Tx.ID, tx.Tx.FromAddress, tx.Tx.ToAddress, tx.Tx.Coins, tx.Tx.Gas, tx.Tx.Memo)
		// all the coins in tx.Tx should belongs to the same chain
		transactionFee := mgr.GasMgr().GetFeeDeprecated(ctx, tx.Tx.Chain, common.BaseNative)
		fee := getFeeDeprecated(tx.Tx.Coins, refundCoins, transactionFee)
		eventRefund = NewEventRefund(refundCode, refundReason, newTx, fee)
	}
	if err := mgr.EventMgr().EmitEvent(ctx, eventRefund); err != nil {
		return fmt.Errorf("fail to emit refund event: %w", err)
	}

	return nil
}

func refundTxV123(ctx cosmos.Context, tx ObservedTx, mgr Manager, refundCode uint32, refundReason, nativeRuneModuleName string) error {
	// If THORNode recognize one of the coins, and therefore able to refund
	// withholding fees, refund all coins.

	refundCoins := make(common.Coins, 0)
	for _, coin := range tx.Tx.Coins {
		// Do not emit Trade Asset refund event or attempt refund txout,
		// as Trade Asset withdrawals take place in the internal handlers
		// (state changes and event emission only if the internal handler succeeds)
		// and not in the deposit handler.
		if coin.Asset.IsTradeAsset() {
			continue
		}

		if coin.Asset.IsBase() && coin.Asset.GetChain().Equals(common.ETHChain) {
			continue
		}
		pool, err := mgr.Keeper().GetPool(ctx, coin.Asset.GetLayer1Asset())
		if err != nil {
			return fmt.Errorf("fail to get pool: %w", err)
		}

		// Only attempt an outbound if a fee can be taken from the coin.
		if coin.Asset.IsBase() || !pool.BalanceCacao.IsZero() {
			toAddr := tx.Tx.FromAddress
			memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), tx.Tx.Memo)
			if err == nil && memo.IsType(TxSwap) && !memo.GetRefundAddress().IsEmpty() && !coin.Asset.GetChain().IsBASEChain() {
				// If the memo specifies a refund address, send the refund to that address. If
				// refund memo can't be parsed or is invalid for the refund chain, it will
				// default back to the sender address
				if memo.GetRefundAddress().IsChain(coin.Asset.GetChain(), mgr.GetVersion()) {
					toAddr = memo.GetRefundAddress()
				}
			}

			toi := TxOutItem{
				Chain:       coin.Asset.GetChain(),
				InHash:      tx.Tx.ID,
				ToAddress:   toAddr,
				VaultPubKey: tx.ObservedPubKey,
				Coin:        coin,
				Memo:        NewRefundMemo(tx.Tx.ID).String(),
				ModuleName:  nativeRuneModuleName,
			}

			success, err := mgr.TxOutStore().TryAddTxOutItem(ctx, mgr, toi, cosmos.ZeroUint())
			if err != nil {
				ctx.Logger().Error("fail to prepare outbound tx", "error", err)
				// concatenate the refund failure to refundReason
				refundReason = fmt.Sprintf("%s; fail to refund (%s): %s", refundReason, toi.Coin.String(), err)

				unrefundableCoinCleanup(ctx, mgr, toi, "failed_refund")
			}
			if success {
				refundCoins = append(refundCoins, toi.Coin)
			}
		}
		// Zombie coins are just dropped.
	}

	// For refund events, emit the event after the txout attempt in order to include the 'fail to refund' reason if unsuccessful.
	eventRefund := NewEventRefund(refundCode, refundReason, tx.Tx, common.NewFee(common.Coins{}, cosmos.ZeroUint()))
	if len(refundCoins) > 0 {
		// create a new TX based on the coins thorchain refund , some of the coins thorchain doesn't refund
		// coin thorchain doesn't have pool with , likely airdrop
		newTx := common.NewTx(tx.Tx.ID, tx.Tx.FromAddress, tx.Tx.ToAddress, tx.Tx.Coins, tx.Tx.Gas, tx.Tx.Memo)
		// all the coins in tx.Tx should belongs to the same chain
		transactionFee := mgr.GasMgr().GetFeeDeprecated(ctx, tx.Tx.Chain, common.BaseNative)
		fee := getFeeDeprecated(tx.Tx.Coins, refundCoins, transactionFee)
		eventRefund = NewEventRefund(refundCode, refundReason, newTx, fee)
	}
	if err := mgr.EventMgr().EmitEvent(ctx, eventRefund); err != nil {
		return fmt.Errorf("fail to emit refund event: %w", err)
	}

	return nil
}

func unrefundableCoinCleanupV122(ctx cosmos.Context, mgr Manager, toi TxOutItem, burnReason string) {
	coin := toi.Coin

	// if coin.Asset.IsTradeAsset() {
	// 	return
	// }

	sourceModuleName := toi.GetModuleName() // Ensure that non-"".

	// For context in emitted events, retrieve the original transaction that prompted the cleanup.
	// If there is no retrievable transaction, leave those fields empty.
	voter, err := mgr.Keeper().GetObservedTxInVoter(ctx, toi.InHash)
	if err != nil {
		ctx.Logger().Error("fail to get observed tx in", "error", err, "hash", toi.InHash.String())
		return
	}
	tx := voter.Tx.Tx
	// For emitted events' amounts (such as EventDonate), replace the Coins with the coin being cleaned up.
	tx.Coins = common.NewCoins(toi.Coin)

	// Select course of action according to coin type:
	// External coin, native coin which isn't CACAO, or native CACAO (not from the Reserve).
	switch {
	case !coin.Asset.IsNative():
		// If unable to refund external-chain coins, add them to their pools
		// (so they aren't left in the vaults with no reflection in the pools).
		// Failed-refund external coins have earlier been established to have existing pools with non-zero BalanceCacao.

		ctx.Logger().Error("fail to refund non-native tx, leaving coins in vault", "toi.InHash", toi.InHash, "toi.Coin", toi.Coin)
		return
	case sourceModuleName != ReserveName:
		// If unable to refund MAYA.CACAO, send it to the Reserve.
		err := mgr.Keeper().SendFromModuleToModule(ctx, sourceModuleName, ReserveName, common.NewCoins(coin))
		if err != nil {
			ctx.Logger().Error("fail to send native coin to Reserve during cleanup", "error", err)
			return
		}

		reserveContributor := NewReserveContributor(tx.FromAddress, coin.Amount)
		reserveEvent := NewEventReserve(reserveContributor, tx)
		if err := mgr.EventMgr().EmitEvent(ctx, reserveEvent); err != nil {
			ctx.Logger().Error("fail to emit reserve event", "error", err)
		}
	default:
		// If not satisfying the other conditions this coin should be a native coin in the Reserve,
		// so leave it there.
	}
}

func atTVLCapV110(ctx cosmos.Context, coins common.Coins, mgr Manager) bool {
	vaults, err := mgr.Keeper().GetAsgardVaults(ctx)
	if err != nil {
		ctx.Logger().Error("fail to get vaults for atTVLCap", "error", err)
		return true
	}

	// coins must be copied to a new variable to avoid modifying the original
	coins = coins.Copy()
	for _, vault := range vaults {
		if vault.IsAsgard() && (vault.IsActive() || vault.IsRetiring()) {
			coins = coins.Adds_deprecated(vault.Coins)
		}
	}

	cacaoCoin := coins.GetCoin(common.BaseAsset())
	totalCacaoValue := cacaoCoin.Amount
	for _, coin := range coins {
		if coin.IsEmpty() {
			continue
		}
		asset := coin.Asset
		// while asgard vaults don't contain native assets, the `coins`
		// parameter might
		if asset.IsSyntheticAsset() {
			asset = asset.GetLayer1Asset()
		}
		var pool Pool
		pool, err = mgr.Keeper().GetPool(ctx, asset)
		if err != nil {
			ctx.Logger().Error("fail to get pool for atTVLCap", "asset", coin.Asset, "error", err)
			continue
		}
		if !pool.IsAvailable() && !pool.IsStaged() {
			continue
		}
		if pool.BalanceCacao.IsZero() || pool.BalanceAsset.IsZero() {
			continue
		}
		totalCacaoValue = totalCacaoValue.Add(pool.AssetValueInRune(coin.Amount))
	}

	// get effectiveSecurity
	nodeAccounts, err := mgr.Keeper().ListActiveValidators(ctx)
	if err != nil {
		ctx.Logger().Error("fail to get validators to calculate TVL cap", "error", err)
		return true
	}
	effectiveSecurity := getEffectiveSecurityBond(ctx, mgr, nodeAccounts)

	if totalCacaoValue.GT(effectiveSecurity) {
		ctx.Logger().Debug("reached TVL cap", "total cacao value", totalCacaoValue.String(), "effective security", effectiveSecurity.String())
		return true
	}
	return false
}

// CalculateGasFeeDistributionV1 - gasFee = 90%, Maya Fund = 10%
func CalculateGasFeeDistributionV1(gas common.Coin, mgr Manager) (common.Coin, common.Coin, common.Coin) {
	mayaFundPerc := mgr.GetConstants().GetInt64Value(constants.MayaFundPerc)
	mayaGasAmt := gas.Amount.MulUint64(uint64(mayaFundPerc)).Quo(cosmos.NewUint(100))
	gas.Amount = gas.Amount.Sub(mayaGasAmt)
	mayaGas := common.NewCoin(gas.Asset, mayaGasAmt)
	mayaAutoBuyer := common.NoCoin

	return gas, mayaGas, mayaAutoBuyer
}

// Deprecated: use Keeper.RunePerDollar
func DollarInRuneDeprecated(ctx cosmos.Context, mgr Manager) cosmos.Uint {
	// v124 adopted height
	if ctx.BlockHeight() < 13_416_040 {
		return DollarInRuneV98(ctx, mgr)
	}
	return DollarInRuneV124(ctx, mgr)
}

// DollarInRune gets the amount of rune that is equal to 1 USD
func DollarInRuneV124(ctx cosmos.Context, mgr Manager) cosmos.Uint {
	// check for mimir override
	dollarInRune, err := mgr.Keeper().GetMimir(ctx, "DollarInRune")
	if err == nil && dollarInRune > 0 {
		return cosmos.NewUint(uint64(dollarInRune))
	}

	busd, _ := common.NewAsset("BNB.BUSD-BD1")
	usdc, _ := common.NewAsset("ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48")
	usdt, _ := common.NewAsset("ETH.USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7")
	usdAssets := common.Assets{busd, usdc, usdt}

	usd := make([]cosmos.Uint, 0)
	for _, asset := range usdAssets {
		if mgr.Keeper().IsGlobalTradingHalted(ctx) || mgr.Keeper().IsChainTradingHalted(ctx, asset.Chain) {
			continue
		}
		var pool Pool
		pool, err = mgr.Keeper().GetPool(ctx, asset)
		if err != nil {
			ctx.Logger().Error("fail to get usd pool", "asset", asset.String(), "error", err)
			continue
		}
		if pool.Status != PoolAvailable {
			continue
		}
		value := pool.AssetValueInRune(cosmos.NewUint(common.One))
		if !value.IsZero() {
			usd = append(usd, value)
		}
	}

	if len(usd) == 0 {
		return cosmos.ZeroUint()
	}

	sort.SliceStable(usd, func(i, j int) bool {
		return usd[i].Uint64() < usd[j].Uint64()
	})

	// calculate median of our USD figures
	var median cosmos.Uint
	if len(usd)%2 > 0 {
		// odd number of figures in our slice. Take the middle figure. Since
		// slices start with an index of zero, just need to length divide by two.
		medianSpot := len(usd) / 2
		median = usd[medianSpot]
	} else {
		// even number of figures in our slice. Average the middle two figures.
		pt1 := usd[len(usd)/2-1]
		pt2 := usd[len(usd)/2]
		median = pt1.Add(pt2).QuoUint64(2)
	}
	return median
}

// Deprecated:
func getFeeDeprecated(input, output common.Coins, transactionFee cosmos.Uint) common.Fee {
	var fee common.Fee
	assetTxCount := 0
	for _, out := range output {
		if !out.Asset.IsBase() {
			assetTxCount++
		}
	}
	for _, in := range input {
		outCoin := common.NoCoin
		for _, out := range output {
			if out.Asset.Equals(in.Asset) {
				outCoin = out
				break
			}
		}
		if outCoin.IsEmpty() {
			if !in.Amount.IsZero() {
				fee.Coins = append(fee.Coins, common.NewCoin(in.Asset, in.Amount))
			}
		} else {
			if !in.Amount.Sub(outCoin.Amount).IsZero() {
				fee.Coins = append(fee.Coins, common.NewCoin(in.Asset, in.Amount.Sub(outCoin.Amount)))
			}
		}
	}
	fee.PoolDeduct = transactionFee.MulUint64(uint64(assetTxCount))
	return fee
}

func willSwapOutputExceedLimitAndFeesV1(ctx cosmos.Context, mgr Manager, msg MsgSwap) (willSucceed bool, reason string) {
	swapper, err := GetSwapper(mgr.GetVersion())
	if err != nil {
		panic(err)
	}

	source := msg.Tx.Coins[0]
	target := common.NewCoin(msg.TargetAsset, msg.TradeTarget)

	var emit cosmos.Uint
	switch {
	case !source.Asset.IsNativeBase() && !target.Asset.IsNativeBase():
		sourcePool, err := mgr.Keeper().GetPool(ctx, source.Asset.GetLayer1Asset())
		if err != nil {
			return false, err.Error()
		}
		targetPool, err := mgr.Keeper().GetPool(ctx, target.Asset.GetLayer1Asset())
		if err != nil {
			return false, err.Error()
		}
		emit = swapper.CalcAssetEmission(sourcePool.BalanceAsset, source.Amount, sourcePool.BalanceCacao)
		emit = swapper.CalcAssetEmission(targetPool.BalanceCacao, emit, targetPool.BalanceAsset)
	case source.Asset.IsNativeBase():
		pool, err := mgr.Keeper().GetPool(ctx, target.Asset.GetLayer1Asset())
		if err != nil {
			return false, err.Error()
		}
		emit = swapper.CalcAssetEmission(pool.BalanceCacao, source.Amount, pool.BalanceAsset)
	case target.Asset.IsNativeBase():
		pool, err := mgr.Keeper().GetPool(ctx, source.Asset.GetLayer1Asset())
		if err != nil {
			return false, err.Error()
		}
		emit = swapper.CalcAssetEmission(pool.BalanceAsset, source.Amount, pool.BalanceCacao)
	}

	// Check that the swap will emit more than the limit amount + outbound fee
	transactionFeeAsset := mgr.GasMgr().GetFeeDeprecated(ctx, msg.TargetAsset.Chain, msg.TargetAsset)
	emitExceedFee := emit.GT(target.Amount.Add(transactionFeeAsset))
	if !emitExceedFee {
		reason = fmt.Sprintf("swap output is less than transaction fee, source amount: %s, source asset: %s, target asset: %s, emit: %s, transaction fee in target asset: %s",
			source.Amount, source.Asset, target.Asset, emit, transactionFeeAsset)
	}
	return emitExceedFee, reason
}

func refundTxV124(ctx cosmos.Context, tx ObservedTx, mgr Manager, refundCode uint32, refundReason, nativeRuneModuleName string) error {
	// If THORNode recognize one of the coins, and therefore able to refund
	// withholding fees, refund all coins.

	refundCoins := make(common.Coins, 0)
	for _, coin := range tx.Tx.Coins {
		// Do not emit Trade Asset refund event or attempt refund txout,
		// as Trade Asset withdrawals take place in the internal handlers
		// (state changes and event emission only if the internal handler succeeds)
		// and not in the deposit handler.
		if coin.Asset.IsTradeAsset() {
			continue
		}

		if coin.Asset.IsBase() && coin.Asset.GetChain().Equals(common.ETHChain) {
			continue
		}
		pool, err := mgr.Keeper().GetPool(ctx, coin.Asset.GetLayer1Asset())
		if err != nil {
			return fmt.Errorf("fail to get pool: %w", err)
		}

		// Only attempt an outbound if a fee can be taken from the coin.
		if coin.Asset.IsBase() || !pool.BalanceCacao.IsZero() {
			toAddr := tx.Tx.FromAddress
			memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), tx.Tx.Memo)
			if err == nil && memo.IsType(TxSwap) && !memo.GetRefundAddress().IsEmpty() && !coin.Asset.GetChain().IsBASEChain() {
				// If the memo specifies a refund address, send the refund to that address. If
				// refund memo can't be parsed or is invalid for the refund chain, it will
				// default back to the sender address
				if memo.GetRefundAddress().IsChain(coin.Asset.GetChain(), mgr.GetVersion()) {
					toAddr = memo.GetRefundAddress()
				}
			}
			if coin.Asset.GetChain().Equals(common.ZECChain) {
				if toAddr.IsShieldedSourceMarkerAddress() {
					ctx.Logger().Error("can't refund ZEC from shielded source without a transparent refund address")
					return errors.New("can't refund ZEC from shielded source without a transparent refund address")
				}
				// sanity check - this shouldn't happen
				if !toAddr.IsOrHasTransparentZcashAddress(mgr.GetVersion()) {
					ctx.Logger().Error("can't refund ZEC to shielded refund address")
					return errors.New("can't refund ZEC to shielded refund address")
				}
				ctx.Logger().Info("refund ZEC", "refund_address", toAddr)
			}

			var vault Vault
			if !tx.ObservedPubKey.IsEmpty() {
				vault, err = mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
				if err != nil {
					return fmt.Errorf("fail to get vault: %w", err)
				}
			}

			toi := TxOutItem{
				Chain:                 coin.Asset.GetChain(),
				ToAddress:             toAddr,
				VaultPubKey:           vault.PubKey,
				VaultPubKeyEddsa:      vault.PubKeyEddsa,
				Coin:                  coin,
				Memo:                  NewRefundMemo(tx.Tx.ID).String(),
				MaxGas:                []common.Coin{},
				GasRate:               0,
				InHash:                tx.Tx.ID,
				OutHash:               "",
				ModuleName:            nativeRuneModuleName,
				Aggregator:            "",
				AggregatorTargetAsset: "",
				AggregatorTargetLimit: &cosmos.Uint{},
			}

			success, err := mgr.TxOutStore().TryAddTxOutItem(ctx, mgr, toi, cosmos.ZeroUint())
			if err != nil {
				ctx.Logger().Error("fail to prepare outbound tx", "error", err)
				// concatenate the refund failure to refundReason
				refundReason = fmt.Sprintf("%s; fail to refund (%s): %s", refundReason, toi.Coin.String(), err)

				unrefundableCoinCleanup(ctx, mgr, toi, "failed_refund")
			}
			if success {
				refundCoins = append(refundCoins, toi.Coin)
			}
		}
		// Zombie coins are just dropped.
	}

	// For refund events, emit the event after the txout attempt in order to include the 'fail to refund' reason if unsuccessful.
	eventRefund := NewEventRefund(refundCode, refundReason, tx.Tx, common.NewFee(common.Coins{}, cosmos.ZeroUint()))
	if len(refundCoins) > 0 {
		// create a new TX based on the coins thorchain refund , some of the coins thorchain doesn't refund
		// coin thorchain doesn't have pool with , likely airdrop
		newTx := common.NewTx(tx.Tx.ID, tx.Tx.FromAddress, tx.Tx.ToAddress, tx.Tx.Coins, tx.Tx.Gas, tx.Tx.Memo)
		// all the coins in tx.Tx should belongs to the same chain
		transactionFee := mgr.GasMgr().GetFeeDeprecated(ctx, tx.Tx.Chain, common.BaseNative)
		fee := getFeeDeprecated(tx.Tx.Coins, refundCoins, transactionFee)
		eventRefund = NewEventRefund(refundCode, refundReason, newTx, fee)
	}
	if err := mgr.EventMgr().EmitEvent(ctx, eventRefund); err != nil {
		return fmt.Errorf("fail to emit refund event: %w", err)
	}

	return nil
}

func subsidizePoolWithSlashBondV92(ctx cosmos.Context, coins common.Coins, vault Vault, totalBaseStolen cosmos.Uint, slashedAmount cosmos.Uint, mgr Manager) error {
	// Should never happen, but this prevents a divide-by-zero panic in case it does
	if totalBaseStolen.IsZero() || slashedAmount.IsZero() {
		ctx.Logger().Info("no stolen assets, no need to subsidize pools", "vault", vault.PubKey.String(), "type", vault.Type, "stolen", totalBaseStolen)
		return nil
	}

	polAddress, err := mgr.Keeper().GetModuleAddress(ReserveName)
	if err != nil {
		return err
	}

	// Calc the liquidity POL has on liquidity pools. Since these are the pools
	// we slashed the liquidity to the nodes
	polLiquidity, err := mgr.Keeper().CalcTotalBondableLiquidity(ctx, polAddress)
	if err != nil {
		return err
	}

	if polLiquidity.LT(totalBaseStolen) {
		ctx.Logger().Error("vault has more stolen assets than POL", "vault", vault.PubKey.String(), "type", vault.Type, "stolen", totalBaseStolen, "pol", polLiquidity)
		totalBaseStolen = polLiquidity
	}

	type fund struct {
		asset         common.Asset
		stolenAsset   cosmos.Uint
		subsidiseRune cosmos.Uint
	}
	subsidize := make([]fund, 0)
	for _, coin := range coins {
		if coin.IsEmpty() {
			continue
		}
		if coin.Asset.IsBase() {
			continue
		}
		f := fund{
			asset:         coin.Asset,
			stolenAsset:   cosmos.ZeroUint(),
			subsidiseRune: cosmos.ZeroUint(),
		}

		var pool Pool
		pool, err = mgr.Keeper().GetPool(ctx, coin.Asset)
		if err != nil {
			return err
		}
		f.stolenAsset = f.stolenAsset.Add(coin.Amount)
		runeValue := pool.AssetValueInRune(coin.Amount)
		if runeValue.IsZero() {
			ctx.Logger().Info("rune value of stolen asset is 0", "pool", pool.Asset, "asset amount", coin.Amount.String())
			continue
		}
		f.subsidiseRune = f.subsidiseRune.Add(runeValue)
		subsidize = append(subsidize, f)
	}

	// Check the balance of Reserve to see if  we just withdraw or withdraw and subsidize
	reserveBalance := mgr.Keeper().GetRuneBalanceOfModule(ctx, ReserveName)
	subsidizeReserveMultiplier := uint64(mgr.Keeper().GetConfigInt64(ctx, constants.SubsidizeReserveMultiplier))
	if reserveBalance.GT(totalBaseStolen.MulUint64(subsidizeReserveMultiplier)) {
		var pool Pool
		for _, f := range subsidize {
			pool, err = mgr.Keeper().GetPool(ctx, f.asset)
			if err != nil {
				ctx.Logger().Error("fail to get pool", "asset", f.asset, "error", err)
				continue
			}
			if pool.IsEmpty() {
				continue
			}

			pool.BalanceCacao = pool.BalanceCacao.Add(f.subsidiseRune)
			pool.BalanceAsset = common.SafeSub(pool.BalanceAsset, f.stolenAsset)

			if err = mgr.Keeper().SetPool(ctx, pool); err != nil {
				ctx.Logger().Error("fail to save pool", "asset", pool.Asset, "error", err)
				continue
			}

			// the value of the stolen assets is now on POL (reserve), so
			// we subsidize from directly from the reserve taking into account
			// that the value is stored in there
			runeToAsgard := common.NewCoin(common.BaseAsset(), f.subsidiseRune)
			if !runeToAsgard.Amount.IsZero() {
				if err = mgr.Keeper().SendFromModuleToModule(ctx, ReserveName, AsgardName, common.NewCoins(runeToAsgard)); err != nil {
					ctx.Logger().Error("fail to send subsidy from bond to asgard", "error", err)
					return err
				}
			}

			poolSlashAmt := []PoolAmt{
				{
					Asset:  pool.Asset,
					Amount: 0 - int64(f.stolenAsset.Uint64()),
				},
				{
					Asset:  common.BaseAsset(),
					Amount: int64(f.subsidiseRune.Uint64()),
				},
			}
			eventSlash := NewEventSlash(pool.Asset, poolSlashAmt)
			if err = mgr.EventMgr().EmitEvent(ctx, eventSlash); err != nil {
				ctx.Logger().Error("fail to emit slash event", "error", err)
			}
		}
	}

	handler := NewInternalHandler(mgr)

	asgardAddress, err := mgr.Keeper().GetModuleAddress(AsgardName)
	if err != nil {
		return err
	}

	nodeAccounts, err := mgr.Keeper().ListActiveValidators(ctx)
	if err != nil {
		return err
	}
	if len(nodeAccounts) == 0 {
		return fmt.Errorf("dev err: no active node accounts")
	}
	signer := nodeAccounts[0].NodeAddress

	// These is where nodes where slashed so we will take
	// the 1 from the 1.5X, withdraw it and send it to the pool
	liquidityPools := GetLiquidityPools(mgr.GetVersion())
	for _, asset := range liquidityPools {
		// The POL key for the ETH.ETH pool would be POL-ETH-ETH .
		key := "POL-" + asset.MimirString()
		var val int64
		val, err = mgr.Keeper().GetMimir(ctx, key)
		if err != nil {
			ctx.Logger().Error("fail to manage POL in pool", "pool", asset.String(), "error", err)
			continue
		}
		// -1 is unset default behaviour; 0 is off (paused); 1 is on; 2 (elsewhere) is forced withdraw.
		switch val {
		case -1:
			continue // unset default behaviour:  pause POL movements
		case 0:
			continue // off behaviour:  pause POL movements
		case 1:
			// on behaviour:  POL is enabled
		}

		// If subsidized from a LiquidityPool in which we already had liquidity
		// we only want to withdraw the difference between the stolen and the slash (.5X out of the 1.5X slashed) amount
		// else we would just be withdrawing what we subsidized
		part := totalBaseStolen
		for _, f := range subsidize {
			if f.asset.Equals(asset) {
				part = f.subsidiseRune.QuoUint64(2)
			}
		}

		basisPts := common.GetSafeShare(part, polLiquidity, cosmos.NewUint(10_000))
		coin := common.NewCoins(common.NewCoin(common.BaseAsset(), cosmos.OneUint()))
		tx := common.NewTx(common.BlankTxID, polAddress, asgardAddress, coin, nil, "MAYA-POL-REMOVE")
		msg := NewMsgWithdrawLiquidity(
			tx,
			polAddress,
			basisPts,
			asset,
			common.BaseAsset(),
			signer,
		)
		_, err = handler(ctx, msg)
		if err != nil {
			ctx.Logger().Error("fail to withdraw pol for subsidize", "error", err)
		}
	}

	return nil
}
