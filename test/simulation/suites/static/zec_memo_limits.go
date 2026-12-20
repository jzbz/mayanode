package static

import (
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/test/simulation/actors"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

func ZecMemoLimits() *Actor {
	a := &Actor{
		Name: "ZEC Memo Limits",
	}

	// ZIP 2006 (NU6.3/Ironwood): the Orchard pool is spend-only, so shielded
	// source scenarios use Sapling.
	sapling := zec.Sapling
	transparent := zec.Transparent
	unified := zec.Unified

	// ZEC transparent -> BTC (baseline success)
	a.Children = append(a.Children,
		actors.NewZECMemoLimitSwapActor(common.ZECAsset, common.BTCAsset, nil, 0, false),
	)

	// ZEC shielded -> BTC (short success, long refunded)
	a.Children = append(a.Children,
		actors.NewZECMemoShieldedSwapActor(common.BTCAsset, sapling, 0, false),
		actors.NewZECMemoShieldedSwapActor(common.BTCAsset, sapling, 64, true),
		actors.NewZECMemoShieldedSwapActorWithRefund(common.BTCAsset, sapling, 64, true, zec.Transparent),
	)

	// ZEC shielded -> ETH (short + long success)
	a.Children = append(a.Children,
		actors.NewZECMemoShieldedSwapActor(common.ETHChain.GetGasAsset(), sapling, 0, false),
		actors.NewZECMemoShieldedSwapActor(common.ETHChain.GetGasAsset(), sapling, 200, false),
	)

	// ETH -> ZEC transparent (happy + refund on long memo)
	a.Children = append(a.Children,
		actors.NewZECMemoLimitSwapActor(common.ETHChain.GetGasAsset(), common.ZECAsset, &transparent, 0, false),
		actors.NewZECMemoLimitSwapActor(common.ETHChain.GetGasAsset(), common.ZECAsset, &transparent, 64, true),
	)

	// ETH -> ZEC shielded (short + long success)
	a.Children = append(a.Children,
		actors.NewZECMemoLimitSwapActor(common.ETHChain.GetGasAsset(), common.ZECAsset, &unified, 0, false),
		actors.NewZECMemoLimitSwapActor(common.ETHChain.GetGasAsset(), common.ZECAsset, &unified, 200, false),
	)

	return a
}
