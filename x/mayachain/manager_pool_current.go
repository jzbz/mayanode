package mayachain

import (
	"fmt"

	"github.com/armon/go-metrics"
	"github.com/cosmos/cosmos-sdk/telemetry"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

type PoolMgrVCUR struct {
	keeper keeper.Keeper
}

func newPoolMgrVCUR(k keeper.Keeper) *PoolMgrVCUR {
	return &PoolMgrVCUR{
		keeper: k,
	}
}

// EndBlock cycle pools if required and if ragnarok is not in progress
func (pm *PoolMgrVCUR) EndBlock(ctx cosmos.Context, mgr Manager) error {
	poolCycle, err := mgr.Keeper().GetMimir(ctx, constants.PoolCycle.String())
	if poolCycle < 0 || err != nil {
		poolCycle = mgr.GetConstants().GetInt64Value(constants.PoolCycle)
	}
	// Enable a pool every poolCycle
	if ctx.BlockHeight()%poolCycle == 0 && !mgr.Keeper().RagnarokInProgress(ctx) {
		maxAvailablePools, err := mgr.Keeper().GetMimir(ctx, constants.MaxAvailablePools.String())
		if maxAvailablePools < 0 || err != nil {
			maxAvailablePools = mgr.GetConstants().GetInt64Value(constants.MaxAvailablePools)
		}
		minCacaoPoolDepth, err := mgr.Keeper().GetMimir(ctx, constants.MinCacaoPoolDepth.String())
		if minCacaoPoolDepth < 0 || err != nil {
			minCacaoPoolDepth = mgr.GetConstants().GetInt64Value(constants.MinCacaoPoolDepth)
		}
		stagedPoolCost, err := mgr.Keeper().GetMimir(ctx, constants.StagedPoolCost.String())
		if stagedPoolCost < 0 || err != nil {
			stagedPoolCost = mgr.GetConstants().GetInt64Value(constants.StagedPoolCost)
		}
		if err := pm.cyclePools(ctx, maxAvailablePools, minCacaoPoolDepth, stagedPoolCost, mgr); err != nil {
			ctx.Logger().Error("Unable to enable a pool", "error", err)
		}
	}
	pm.cleanupPendingLiquidity(ctx, mgr)
	return nil
}

// cyclePools update the set of Available and Staged pools
// Available non-gas pools not meeting the fee quota since last cycle, or not
// meeting availability requirements, are demoted to Staged.
// Staged pools are charged a fee and those with with zero cacao depth and
// non-zero asset depth are removed along with their liquidity providers, and
// remaining assets are abandoned.
// The valid Staged pool with the highest cacao depth is promoted to Available.
// If there are more than the maximum available pools, the Available pool with
// with the lowest cacao depth is demoted to Staged
func (pm *PoolMgrVCUR) cyclePools(ctx cosmos.Context, maxAvailablePools, minCacaoPoolDepth, stagedPoolCost int64, mgr Manager) error {
	var availblePoolCount int64
	onDeck := NewPool()        // currently staged pool that could get promoted
	choppingBlock := NewPool() // currently available pool that is on the chopping block to being demoted
	minCacaoDepth := cosmos.NewUint(uint64(minCacaoPoolDepth))
	minPoolLiquidityFee := mgr.Keeper().GetConfigInt64(ctx, constants.MinimumPoolLiquidityFee)
	// quick func to check the validity of a pool
	validPool := func(pool Pool) bool {
		if pool.BalanceAsset.IsZero() || pool.BalanceCacao.IsZero() || pool.BalanceCacao.LT(minCacaoDepth) {
			return false
		}
		return true
	}

	// quick func to save a pool status and emit event
	setPool := func(pool Pool) error {
		poolEvt := NewEventPool(pool.Asset, pool.Status)
		if err := mgr.EventMgr().EmitEvent(ctx, poolEvt); err != nil {
			return fmt.Errorf("fail to emit pool event: %w", err)
		}

		switch pool.Status {
		case PoolAvailable:
			ctx.Logger().Info("New available pool", "pool", pool.Asset)
		case PoolStaged:
			ctx.Logger().Info("Pool demoted to staged status", "pool", pool.Asset)
		}
		pool.StatusSince = ctx.BlockHeight()
		return mgr.Keeper().SetPool(ctx, pool)
	}

	iterator := mgr.Keeper().GetPoolIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var pool Pool
		if err := mgr.Keeper().Cdc().Unmarshal(iterator.Value(), &pool); err != nil {
			return err
		}
		// skip all cycling on synthetic pools
		if pool.Asset.IsSyntheticAsset() {
			continue
		}
		if pool.Asset.IsGasAsset() {
			continue
		}
		switch pool.Status {
		case PoolAvailable:
			// any available pools that have no asset, no cacao, or less than
			// min cacao, moves back to staged status
			if validPool(pool) &&
				pm.poolMeetTradingVolumeCriteria(ctx, mgr, pool, cosmos.NewUint(uint64(minPoolLiquidityFee))) {
				availblePoolCount += 1
			} else {
				pool.Status = PoolStaged
				if err := setPool(pool); err != nil {
					return err
				}
			}
			// reset the pool rolling liquidity fee to zero
			mgr.Keeper().ResetRollingPoolLiquidityFee(ctx, pool.Asset)
			if pool.BalanceCacao.LT(choppingBlock.BalanceCacao) || choppingBlock.IsEmpty() {
				// omit pools that are gas assets from being on the chopping
				// block, removing these pool requires a chain ragnarok, and
				// cannot be handled individually
				choppingBlock = pool
			}
		case PoolStaged:
			// deduct staged pool cacao fee
			fee := cosmos.NewUint(uint64(stagedPoolCost))
			if fee.GT(pool.BalanceCacao) {
				fee = pool.BalanceCacao
			}
			if !fee.IsZero() {
				pool.BalanceCacao = common.SafeSub(pool.BalanceCacao, fee)
				if err := mgr.Keeper().SetPool(ctx, pool); err != nil {
					ctx.Logger().Error("fail to save pool", "pool", pool.Asset, "err", err)
				}

				if err := mgr.Keeper().AddPoolFeeToReserve(ctx, fee); err != nil {
					ctx.Logger().Error("fail to add cacao to reserve", "from pool", pool.Asset, "err", err)
				}

				emitPoolBalanceChangedEvent(ctx,
					NewPoolMod(pool.Asset, fee, false, cosmos.ZeroUint(), false),
					"pool stage cost",
					mgr)
			}
			// check if the cacao balance is zero, and asset balance IS NOT
			// zero. This is because we don't want to abandon a pool that is in
			// the process of being created (race condition). We can safely
			// assume, if a pool has asset, but no cacao, it should be
			// abandoned.
			if pool.BalanceCacao.IsZero() && !pool.BalanceAsset.IsZero() {
				// the staged pool no longer has any cacao, abandon the pool
				// and liquidity provider, and burn the asset (via zero'ing
				// the vaults for the asset, and churning away from the
				// tokens)
				ctx.Logger().Info("burning pool", "pool", pool.Asset)

				// remove LPs
				pm.removeLiquidityProviders(ctx, pool.Asset, mgr)

				// delete the pool
				mgr.Keeper().RemovePool(ctx, pool.Asset)

				poolEvent := NewEventPool(pool.Asset, PoolSuspended)
				if err := mgr.EventMgr().EmitEvent(ctx, poolEvent); err != nil {
					ctx.Logger().Error("fail to emit pool event", "error", err)
				}
				// remove asset from Vault
				pm.removeAssetFromVault(ctx, pool.Asset, mgr)

			} else if validPool(pool) && onDeck.BalanceCacao.LT(pool.BalanceCacao) {
				onDeck = pool
			}
		}
	}

	if availblePoolCount >= maxAvailablePools {
		// if we've hit our max available pools, and the onDeck pool is less
		// than the chopping block pool, then we do make no changes, by
		// resetting the variables
		if onDeck.BalanceCacao.LTE(choppingBlock.BalanceCacao) {
			onDeck = NewPool()        // reset
			choppingBlock = NewPool() // reset
		}
	} else {
		// since we haven't hit the max number of available pools, there is no
		// available pool on the chopping block
		choppingBlock = NewPool() // reset
	}

	if !onDeck.IsEmpty() {
		onDeck.Status = PoolAvailable
		if err := setPool(onDeck); err != nil {
			return err
		}
	}

	if !choppingBlock.IsEmpty() {
		choppingBlock.Status = PoolStaged
		if err := setPool(choppingBlock); err != nil {
			return err
		}
	}

	return nil
}

// poolMeetTradingVolumeCriteria check if pool generated the minimum amount of fees since last cycle
func (pm *PoolMgrVCUR) poolMeetTradingVolumeCriteria(ctx cosmos.Context, mgr Manager, pool Pool, minPoolLiquidityFee cosmos.Uint) bool {
	if minPoolLiquidityFee.IsZero() {
		return true
	}
	blockPoolLiquidityFee, err := mgr.Keeper().GetRollingPoolLiquidityFee(ctx, pool.Asset)
	if err != nil {
		ctx.Logger().Error("fail to get rolling pool liquidity from key value store", "error", err)
		// when we failed to get rolling liquidity fee from key value store for some reason, return true here
		// thus the pool will not be demoted
		return true
	}
	return cosmos.NewUint(blockPoolLiquidityFee).GTE(minPoolLiquidityFee)
}

// removeAssetFromVault set asset balance to zero for all vaults holding the asset
func (pm *PoolMgrVCUR) removeAssetFromVault(ctx cosmos.Context, asset common.Asset, mgr Manager) {
	// zero vaults with the pool asset
	vaultIter := mgr.Keeper().GetVaultIterator(ctx)
	defer vaultIter.Close()
	for ; vaultIter.Valid(); vaultIter.Next() {
		var vault Vault
		if err := mgr.Keeper().Cdc().Unmarshal(vaultIter.Value(), &vault); err != nil {
			ctx.Logger().Error("fail to unmarshal vault", "error", err)
			continue
		}
		if vault.HasAsset(asset) {
			for i, coin := range vault.Coins {
				if asset.Equals(coin.Asset) {
					vault.Coins[i].Amount = cosmos.ZeroUint()
					if err := mgr.Keeper().SetVault(ctx, vault); err != nil {
						ctx.Logger().Error("fail to save vault", "error", err)
					}
					break
				}
			}
		}
	}
}

// removeLiquidityProviders remove all lps for the given asset pool
func (pm *PoolMgrVCUR) removeLiquidityProviders(ctx cosmos.Context, asset common.Asset, mgr Manager) {
	iterator := mgr.Keeper().GetLiquidityProviderIterator(ctx, asset)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var lp LiquidityProvider
		if err := mgr.Keeper().Cdc().Unmarshal(iterator.Value(), &lp); err != nil {
			ctx.Logger().Error("fail to unmarshal liquidity provider", "error", err)
			continue
		}
		withdrawEvt := NewEventWithdraw(
			asset,
			lp.Units,
			int64(0),
			cosmos.ZeroDec(),
			common.Tx{FromAddress: lp.GetAddress()},
			cosmos.ZeroUint(),
			cosmos.ZeroUint(),
			cosmos.ZeroUint(),
		)
		if err := mgr.EventMgr().EmitEvent(ctx, withdrawEvt); err != nil {
			ctx.Logger().Error("fail to emit pool withdraw event", "error", err)
		}
		mgr.Keeper().RemoveLiquidityProvider(ctx, lp)
	}
}

func (pm *PoolMgrVCUR) cleanupPendingLiquidity(ctx cosmos.Context, mgr Manager) {
	checkTVLCapForPendingLiquidity := mgr.Keeper().GetConfigInt64(ctx, constants.CheckTVLCapForPendingLiquidity)
	if checkTVLCapForPendingLiquidity > 0 && atTVLCap(ctx, nil, mgr) {
		ctx.Logger().Info("cleaning pending liquidity skipped due to TVL cap")
		return
	}

	var pools Pools
	iterator := mgr.Keeper().GetPoolIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var pool Pool
		err := mgr.Keeper().Cdc().Unmarshal(iterator.Value(), &pool)
		if err != nil {
			ctx.Logger().Error("fail to unmarshal pool for cleanup pending liquidity", "error", err)
			continue
		}
		if pool.Asset.IsSyntheticAsset() {
			continue
		}
		if !pool.IsAvailable() && !pool.IsStaged() {
			continue
		}
		// no need to commit pending liquidity when there is none, quick exit
		if pool.PendingInboundCacao.IsZero() && pool.PendingInboundAsset.IsZero() {
			continue
		}
		if mgr.Keeper().IsChainHalted(ctx, pool.Asset.GetChain()) || mgr.Keeper().IsLPPaused(ctx, pool.Asset.GetChain()) {
			continue
		}
		pools = append(pools, pool)
	}

	if len(pools) == 0 {
		return
	}

	pendingLiquidityAgeLimit := mgr.Keeper().GetConfigInt64(ctx, constants.PendingLiquidityAgeLimit)
	if pendingLiquidityAgeLimit <= 0 {
		return
	}

	// process each pool within ageLimit evenly (in terms of blocks between
	// each pool). For example, if ageLimit is 100 blocks, and we have 5 pools,
	// we want to clean a pool every ~20 blocks, but each pool is only cleaned
	// once every 100 blocks (just a different 100 blocks)
	separator := pendingLiquidityAgeLimit / int64(len(pools))
	for i, pool := range pools {
		height := ctx.BlockHeight() % pendingLiquidityAgeLimit
		cleanPoolHeight := separator * int64(i)
		switch cleanPoolHeight {
		case 0:
			if height > 0 {
				continue
			}
		default:
			if height%cleanPoolHeight != 0 {
				continue
			}
		}
		if err := pm.commitPendingLiquidity(ctx, pool, mgr); err != nil {
			ctx.Logger().Error("fail to clean pending liquidity", "pool", pool.Asset, "error", err)
		}
	}
}

// commitPendingLiquidity - for aged pending liquidity, commit it to the pool
func (pm *PoolMgrVCUR) commitPendingLiquidity(ctx cosmos.Context, pool Pool, mgr Manager) error {
	ctx.Logger().Info("cleaning pending liquidity in pool", "pool", pool.Asset)
	// track stats
	var count int
	cleanedCacao := cosmos.ZeroUint()
	cleanedAsset := cosmos.ZeroUint()

	// no need to commit pending liquidity when there is none, quick exit
	if pool.PendingInboundCacao.IsZero() && pool.PendingInboundAsset.IsZero() {
		return nil
	}

	// get a signer of the txn
	nodeAccounts, err := mgr.Keeper().ListActiveValidators(ctx)
	if err != nil {
		return err
	}
	if len(nodeAccounts) == 0 {
		return fmt.Errorf("dev err: no active node accounts")
	}
	signer := nodeAccounts[0].NodeAddress

	handler := NewInternalHandler(mgr)
	pendingLiquidityAgeLimit := mgr.Keeper().GetConfigInt64(ctx, constants.PendingLiquidityAgeLimit)

	iterator := mgr.Keeper().GetLiquidityProviderIterator(ctx, pool.Asset)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var lp LiquidityProvider
		if err := mgr.Keeper().Cdc().Unmarshal(iterator.Value(), &lp); err != nil {
			ctx.Logger().Error("fail to unmarshal liquidity provider", "error", err)
			continue
		}

		// check if this LP has any pending liquidity, quick exit if it doesn't
		if lp.PendingCacao.IsZero() && lp.PendingAsset.IsZero() {
			continue
		}

		if lp.AssetAddress.IsEmpty() || lp.CacaoAddress.IsEmpty() {
			continue
		}

		// check if last add height is within our pendingLiquidityAgeLimit
		if ctx.BlockHeight()-lp.LastAddHeight <= pendingLiquidityAgeLimit {
			continue
		}

		cacaoAdd := cosmos.ZeroUint()
		assetAdd := cosmos.ZeroUint()
		tx := common.Tx{
			ID:        common.BlankTxID,
			ToAddress: common.NoAddress,
			Memo:      "MAYA-PENDING-LIQUIDITY-ADD",
		}

		if !lp.PendingAsset.IsZero() {
			tx.FromAddress = lp.AssetAddress
			tx.Chain = pool.Asset.GetChain()
			tx.Coins = common.NewCoins(common.NewCoin(pool.Asset, assetAdd))
		}
		if !lp.PendingCacao.IsZero() {
			tx.FromAddress = lp.CacaoAddress
			tx.Chain = common.BASEChain
			tx.Coins = common.NewCoins(common.NewCoin(common.BaseAsset(), cacaoAdd))
		}

		msg := NewMsgAddLiquidity(tx, lp.Asset, cacaoAdd, assetAdd, lp.CacaoAddress, lp.AssetAddress, common.NoAddress, cosmos.ZeroUint(), signer, 1)
		_, err := handler(ctx, msg)
		if err != nil {
			ctx.Logger().Error("failed to commit pending liquidity", "asset", lp.Asset, "maya address", lp.CacaoAddress, "asset address", lp.AssetAddress, "pending cacao", lp.PendingCacao, "pending asset", lp.PendingAsset, "error", err)
			// since we failed to clear pending liquidity, lets add it to the
			// running total for the pool
			continue
		}

		count += 1
		cleanedCacao = cleanedCacao.Add(lp.PendingCacao)
		cleanedAsset = cleanedAsset.Add(lp.PendingAsset)
	}
	ctx.Logger().Info("cleaned pending liquidity", "pool", pool.Asset, "count", count, "cleared cacao", cleanedCacao.String(), "cleared asset", cleanedAsset.String())

	// add telemetry
	telemetry.IncrCounterWithLabels(
		[]string{"mayanode", "pool", "pending", "clear", "count"},
		float32(count),
		[]metrics.Label{telemetry.NewLabel("pool", pool.Asset.String())},
	)
	telemetry.IncrCounterWithLabels(
		[]string{"mayanode", "pool", "pending", "clear", "cacao"},
		telem(cleanedCacao),
		[]metrics.Label{telemetry.NewLabel("pool", pool.Asset.String())},
	)
	telemetry.IncrCounterWithLabels(
		[]string{"mayanode", "pool", "pending", "clear", "asset"},
		telem(cleanedAsset),
		[]metrics.Label{telemetry.NewLabel("pool", pool.Asset.String())},
	)

	return nil
}
