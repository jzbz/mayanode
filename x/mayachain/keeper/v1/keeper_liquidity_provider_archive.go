package keeperv1

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

func (k KVStore) calcLPLiquidityBondV1(ctx cosmos.Context, bondAddr common.Address) (cosmos.Uint, error) {
	liquidity := cosmos.ZeroUint()
	lps, err := k.GetLiquidityProviderByAssets(ctx, GetLiquidityPools(k.GetVersion()), bondAddr)
	if err != nil {
		return cosmos.ZeroUint(), err
	}

	for _, lp := range lps {
		var pool Pool
		pool, err = k.GetPool(ctx, lp.Asset)
		if err != nil {
			return cosmos.ZeroUint(), err
		}

		liquidity = liquidity.Add(common.GetSafeShare(lp.Units, pool.LPUnits, pool.BalanceCacao))
		liquidity = liquidity.Add(pool.AssetValueInRune(common.GetSafeShare(lp.Units, pool.LPUnits, pool.BalanceAsset)))
	}
	return liquidity, nil
}

func (k KVStore) calcLPLiquidityBondV105(ctx cosmos.Context, bondAddr common.Address, nodeAddr cosmos.AccAddress) (cosmos.Uint, error) {
	liquidity := cosmos.ZeroUint()
	lps, err := k.GetLiquidityProviderByAssets(ctx, GetLiquidityPools(k.GetVersion()), bondAddr)
	if err != nil {
		return cosmos.ZeroUint(), err
	}

	for _, lp := range lps {
		units := cosmos.ZeroUint()
		// If the deprecated NodeBondAddress field is set, all the liquidity on this LP is bonded to the node
		if !lp.NodeBondAddress.Empty() && lp.NodeBondAddress.Equals(nodeAddr) {
			units = lp.Units
		} else {
			// Otherwise, find the node in the list of bonded nodes and calculate the share of liquidity bonded to this specific node
			for _, bond := range lp.BondedNodes {
				if bond.NodeAddress.Equals(nodeAddr) {
					units = bond.Units
					break
				}
			}
		}

		var pool Pool
		pool, err = k.GetPool(ctx, lp.Asset)
		if err != nil {
			return cosmos.ZeroUint(), err
		}
		liquidity = liquidity.Add(common.GetSafeShare(units, pool.LPUnits, pool.BalanceCacao))
		liquidity = liquidity.Add(pool.AssetValueInRune(common.GetSafeShare(units, pool.LPUnits, pool.BalanceAsset)))
	}
	return liquidity, nil
}
