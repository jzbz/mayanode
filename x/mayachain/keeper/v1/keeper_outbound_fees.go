package keeperv1

import (
	"github.com/blang/semver"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

// GetOutboundFeeWithheldCacao - record of CACAO collected by the Reserve for an Asset's outbound fees
func (k KVStore) GetOutboundFeeWithheldCacao(ctx cosmos.Context, outAsset common.Asset) (cosmos.Uint, error) {
	var record uint64
	_, err := k.getUint64(ctx, k.GetKey(ctx, prefixOutboundFeeWithheldCacao, outAsset.String()), &record)
	// change for v129 onward
	if k.GetVersion().GTE(semver.MustParse("1.129.0")) {
		if err != nil {
			return cosmos.ZeroUint(), err
		}
		withheld := cosmos.NewUint(record)

		// If the withheld amount is zero, return the default (equilibrium surplus) without
		// persisting, so Get remains read-only. The value is initialized on first Add.
		if withheld.IsZero() {
			return k.GetSurplusForTargetMultiplier(ctx, cosmos.NewUint(10_000)), nil
		}

		return withheld, nil
	}
	return cosmos.NewUint(record), err
}

// AddToOutboundFeeWithheldCacao - add to record of CACAO collected by the Reserve for an Asset's outbound fees
func (k KVStore) AddToOutboundFeeWithheldCacao(ctx cosmos.Context, outAsset common.Asset, withheld cosmos.Uint) error {
	outboundFeeWithheldCacao, err := k.GetOutboundFeeWithheldCacao(ctx, outAsset)
	if err != nil {
		return err
	}

	outboundFeeWithheldCacao = outboundFeeWithheldCacao.Add(withheld)
	k.setUint64(ctx, k.GetKey(ctx, prefixOutboundFeeWithheldCacao, outAsset.String()), outboundFeeWithheldCacao.Uint64())
	return nil
}

func (k KVStore) GetSurplusForTargetMultiplier(ctx cosmos.Context, targetMultiplierBps cosmos.Uint) cosmos.Uint {
	// Calculate the surplus level at which the multiplier reaches targetMultiplierBps.
	// The multiplier formula is:
	//
	//	multiplier = max - ((surplus / target) * (max - min))
	//
	// To find the equilibrium surplus where multiplier = 100% (i.e., 10_000 bps):
	//
	//	10_000 = max - ((surplus / target) * (max - min))
	//
	// Rearranged:
	//
	//	(max - 10_000) = (surplus / target) * (max - min)
	//	surplus = ((max - 10_000) / (max - min)) * target

	targetSurplus := cosmos.NewUint(uint64(k.GetConfigInt64(ctx, constants.TargetOutboundFeeSurplusRune)))
	maxMultiplier := cosmos.NewUint(uint64(k.GetConfigInt64(ctx, constants.MaxOutboundFeeMultiplierBasisPoints)))
	minMultiplier := cosmos.NewUint(uint64(k.GetConfigInt64(ctx, constants.MinOutboundFeeMultiplierBasisPoints)))

	if targetMultiplierBps.LT(minMultiplier) {
		targetMultiplierBps = minMultiplier
	}

	if targetMultiplierBps.GT(maxMultiplier) {
		targetMultiplierBps = maxMultiplier
	}

	deltaToTarget := maxMultiplier.Sub(targetMultiplierBps)
	maxMinusMin := maxMultiplier.Sub(minMultiplier)

	if maxMinusMin.IsZero() {
		return targetSurplus
	}

	// Convert to cosmos.Dec to avoid integer division.
	deltaToTargetDec, err := cosmos.NewDecFromStr(deltaToTarget.String())
	if err != nil {
		return cosmos.ZeroUint()
	}

	maxMinusMinDec, err := cosmos.NewDecFromStr(maxMinusMin.String())
	if err != nil {
		return cosmos.ZeroUint()
	}

	targetSurplusDec, err := cosmos.NewDecFromStr(targetSurplus.String())
	if err != nil {
		return cosmos.ZeroUint()
	}

	// Perform decimal division: (deltaToTarget / maxMinusMin) * targetSurplus
	ratio := deltaToTargetDec.Quo(maxMinusMinDec)
	equilibriumSurplusDec := ratio.Mul(targetSurplusDec)
	equilibriumSurplus := cosmos.NewUintFromBigInt(equilibriumSurplusDec.RoundInt().BigInt())

	return equilibriumSurplus
}

// GetOutboundFeeWithheldCacaoIterator to iterate through all Assets' OutboundFeeWithheldCacao
// (e.g. for hard-fork GenesisState export)
func (k KVStore) GetOutboundFeeWithheldCacaoIterator(ctx cosmos.Context) cosmos.Iterator {
	return k.getIterator(ctx, prefixOutboundFeeWithheldCacao)
}

// GetOutboundFeeSpentCacao - record of CACAO spent by the Reserve for an Asset's outbounds' gas costs
func (k KVStore) GetOutboundFeeSpentCacao(ctx cosmos.Context, outAsset common.Asset) (cosmos.Uint, error) {
	var record uint64
	_, err := k.getUint64(ctx, k.GetKey(ctx, prefixOutboundFeeSpentCacao, outAsset.String()), &record)
	return cosmos.NewUint(record), err
}

// AddToOutboundFeeSpentCacao - add to record of CACAO spent by the Reserve for an Asset's outbounds' gas costs
func (k KVStore) AddToOutboundFeeSpentCacao(ctx cosmos.Context, outAsset common.Asset, spent cosmos.Uint) error {
	outboundFeeSpentCacao, err := k.GetOutboundFeeSpentCacao(ctx, outAsset)
	if err != nil {
		return err
	}

	outboundFeeSpentCacao = outboundFeeSpentCacao.Add(spent)
	k.setUint64(ctx, k.GetKey(ctx, prefixOutboundFeeSpentCacao, outAsset.String()), outboundFeeSpentCacao.Uint64())
	return nil
}

// GetOutboundFeeSpentCacaoIterator to iterate through all Assets' OutboundFeeSpentCacao
// (e.g. for hard-fork GenesisState export)
func (k KVStore) GetOutboundFeeSpentCacaoIterator(ctx cosmos.Context) cosmos.Iterator {
	return k.getIterator(ctx, prefixOutboundFeeSpentCacao)
}
