package mayachain

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// seedZECSigningHeightV135 seeds the ZEC signing reference before any activation-block
// outbounds are scheduled. Before V135, fee quorums did not advance LastChainHeight.
func seedZECSigningHeightV135(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to seed ZEC signing height in v135 migration", "error", err)
		}
	}()

	previous, err := mgr.Keeper().GetLastChainHeight(ctx, common.ZECChain)
	if err != nil {
		ctx.Logger().Error("fail to read ZEC height before activation", "error", err)
		return
	}
	height := previous
	// Restrict the one-time scan to ZEC; fee voters for other chains accumulate
	// independently and cannot supply the ZEC signing reference.
	iterator := mgr.Keeper().GetObservedNetworkFeeVoterIterator(ctx, common.ZECChain)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var voter ObservedNetworkFeeVoter
		if err := mgr.Keeper().Cdc().Unmarshal(iterator.Value(), &voter); err != nil {
			ctx.Logger().Error("fail to decode ZEC fee voter during activation", "error", err)
			return
		}
		// BlockHeight records the MAYA block where this report reached quorum.
		// Do not re-evaluate that historical quorum against today's validator set.
		if !voter.Chain.Equals(common.ZECChain) || voter.BlockHeight <= 0 || voter.BlockHeight > ctx.BlockHeight() || voter.ReportBlockHeight <= 0 {
			continue
		}
		if voter.ReportBlockHeight > height {
			height = voter.ReportBlockHeight
		}
	}
	// No iterator.Error() check here: store migrations run on a cache-wrapped
	// store, and the cachekv merge iterator returns "invalid cacheMergeIterator"
	// from Error() once it is exhausted, which would discard every scan.
	if height <= previous {
		return
	}
	if err := mgr.Keeper().SetLastChainHeight(ctx, common.ZECChain, height); err != nil {
		ctx.Logger().Error("fail to seed ZEC height from an approved fee report", "error", err)
		return
	}
	ctx.Logger().Info("seeded ZEC signing height from approved fee reports", "previous_height", previous, "height", height)
}
