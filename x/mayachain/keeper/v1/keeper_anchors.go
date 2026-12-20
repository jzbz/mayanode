package keeperv1

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

// RunePerDollar gets in 1e8 terms the amount of Rune that is equal to 1 USD (in other words, 1 USD's price in Rune)
func (k KVStore) RunePerDollar(ctx cosmos.Context) cosmos.Uint {
	// get the usd price of a rune, this is being returned in 1e8 number
	runePriceInUSD := k.DollarsPerRune(ctx)

	// in order to calculate the runes per USD, it is needed to address 1e8 conversion
	return common.GetUncappedShare(
		// one single unit (1e8) of USD
		cosmos.NewUint(common.One),
		// one rune has total assets of USD equal to runePriceInUSD
		runePriceInUSD, cosmos.NewUint(common.One),
	)
}

// DollarsPerRune gets in 1e8 terms the amount of USD that is equal to 1 RUNE (in other words, 1 RUNE's price in USD)
func (k KVStore) DollarsPerRune(ctx cosmos.Context) cosmos.Uint {
	// check for mimir override
	dollarsPerRune, err := k.GetMimir(ctx, "DollarsPerRune")
	if err == nil && dollarsPerRune > 0 {
		return cosmos.NewUint(uint64(dollarsPerRune))
	}

	// get USD anchor assets
	usdAssets := common.GetUSDAssets()

	// anchorMedian returns a 1e8*constants.DollarMulti number,
	// so divide by constants.DollarMulti in order to return a 1e8 number
	// (consistent with a DollarsPerRune Mimir key being 1e8).
	return k.AnchorMedian(ctx, usdAssets).QuoUint64(constants.DollarMulti)
}

func (k KVStore) AnchorMedian(ctx cosmos.Context, assets []common.Asset) cosmos.Uint {
	p := make([]cosmos.Uint, 0)
	for _, asset := range assets {
		if k.IsGlobalTradingHalted(ctx) || k.IsChainTradingHalted(ctx, asset.Chain) {
			continue
		}
		pool, err := k.GetPool(ctx, asset)
		if err != nil {
			ctx.Logger().Error("fail to get usd pool", "asset", asset.String(), "error", err)
			continue
		}
		if !pool.IsAvailable() {
			continue
		}
		if pool.BalanceCacao.IsZero() || pool.BalanceAsset.IsZero() {
			continue
		}
		value := pool.RuneValueInAsset(cosmos.NewUint(constants.DollarMulti * common.CacaoOne))

		if !value.IsZero() {
			p = append(p, value)
		}
	}
	return common.GetMedianUint(p)
}
