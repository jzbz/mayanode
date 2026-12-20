package mayachain

import (
	"errors"
	"fmt"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// removeStalePendingPoolV136 deletes a pool that was created before its chain was
// supported and only ever received pending CACAO, refunding that CACAO to each
// liquidity provider. On mainnet BSC.BNB is such a pool (Staged, zero balances,
// zero units, 20000000 pending CACAO from one LP, checked at 1.134.0); activating
// BSC must not turn that record into the starting state of the real pool.
//
// It only acts on exactly that shape, otherwise it changes nothing and returns an
// error: the pool is Staged with no CACAO or asset balance, no LP or synth units,
// no synth supply and no pending asset; every LP record has no units and no
// pending asset; the LPs' pending CACAO adds up to the pool's PendingInboundCacao,
// which Asgard holds. A missing pool is not an error (nothing to do).
//
// Every write runs in a cache context and is committed only when all refunds
// succeed. Each refund emits a pending_liquidity withdraw event; the pool removal
// emits a pool event with status Suspended (the status ragnarok emits when it
// removes a pool).
func removeStalePendingPoolV136(ctx cosmos.Context, mgr *Mgrs, asset common.Asset) error {
	k := mgr.Keeper()
	pool, err := k.GetPool(ctx, asset)
	if err != nil {
		return fmt.Errorf("fail to get pool %s: %w", asset, err)
	}
	if pool.IsEmpty() {
		return nil
	}
	switch {
	case pool.Status != PoolStaged:
		return fmt.Errorf("pool %s is %s, not Staged", asset, pool.Status)
	case !pool.BalanceCacao.IsZero() || !pool.BalanceAsset.IsZero():
		return fmt.Errorf("pool %s has balances", asset)
	case !pool.LPUnits.IsZero() || !pool.SynthUnits.IsZero():
		return fmt.Errorf("pool %s has units", asset)
	case !pool.PendingInboundAsset.IsZero():
		return fmt.Errorf("pool %s has pending asset", asset)
	case !k.GetTotalSupply(ctx, asset.GetSyntheticAsset()).IsZero():
		return fmt.Errorf("pool %s has synth supply", asset)
	}

	var lps []LiquidityProvider
	totalPending := cosmos.ZeroUint()
	iterator := k.GetLiquidityProviderIterator(ctx, asset)
	for ; iterator.Valid(); iterator.Next() {
		var lp LiquidityProvider
		if err = k.Cdc().Unmarshal(iterator.Value(), &lp); err != nil {
			_ = iterator.Close()
			return fmt.Errorf("fail to unmarshal liquidity provider: %w", err)
		}
		if !lp.Units.IsZero() || !lp.PendingAsset.IsZero() {
			_ = iterator.Close()
			return fmt.Errorf("liquidity provider %s of %s has units or pending asset", lp.CacaoAddress, asset)
		}
		totalPending = totalPending.Add(lp.PendingCacao)
		lps = append(lps, lp)
	}
	if err = iterator.Close(); err != nil {
		return fmt.Errorf("fail to close liquidity provider iterator: %w", err)
	}
	if !totalPending.Equal(pool.PendingInboundCacao) {
		return fmt.Errorf("pool %s pending cacao %s does not match its liquidity providers' %s", asset, pool.PendingInboundCacao, totalPending)
	}
	if asgard := k.GetRuneBalanceOfModule(ctx, AsgardName); asgard.LT(totalPending) {
		return fmt.Errorf("asgard holds %s cacao, less than the %s pending in %s", asgard, totalPending, asset)
	}

	cacheCtx, commit := ctx.CacheContext()
	for _, lp := range lps {
		if !lp.PendingCacao.IsZero() {
			if lp.CacaoAddress.IsEmpty() {
				return errors.New("liquidity provider with pending cacao has no cacao address")
			}
			var acc cosmos.AccAddress
			acc, err = lp.CacaoAddress.AccAddress()
			if err != nil {
				return fmt.Errorf("invalid cacao address %s: %w", lp.CacaoAddress, err)
			}
			if err = k.SendFromModuleToAccount(cacheCtx, AsgardName, acc, common.NewCoins(common.NewCoin(common.BaseNative, lp.PendingCacao))); err != nil {
				return fmt.Errorf("fail to refund %s cacao to %s: %w", lp.PendingCacao, lp.CacaoAddress, err)
			}
			evt := NewEventPendingLiquidity(asset, WithdrawPendingLiquidity, lp.CacaoAddress, lp.PendingCacao, lp.AssetAddress, cosmos.ZeroUint(), common.TxID(""), common.TxID(""))
			if err = mgr.EventMgr().EmitEvent(cacheCtx, evt); err != nil {
				return fmt.Errorf("fail to emit pending liquidity event: %w", err)
			}
		}
		k.RemoveLiquidityProvider(cacheCtx, lp)
	}
	if err = mgr.EventMgr().EmitEvent(cacheCtx, NewEventPool(asset, PoolSuspended)); err != nil {
		return fmt.Errorf("fail to emit pool event: %w", err)
	}
	k.RemovePool(cacheCtx, asset)
	commit()
	ctx.EventManager().EmitEvents(cacheCtx.EventManager().Events())
	ctx.Logger().Info("removed stale pending pool", "pool", asset, "refunded_cacao", totalPending, "liquidity_providers", len(lps))
	return nil
}

// migrateStoreV136RemoveStaleBSCPool removes the BSC.BNB pool record created
// before BSC was supported (see removeStalePendingPoolV136). Errors are logged:
// the pool is left as it is and the migration carries on, so the chain does not
// halt over a 0.002 CACAO record. Every failure is a property of the state
// (unexpected shape, an LP address that cannot receive, Asgard short), so retrying
// it each block would not help; the launch runbook (docs/chains/bsc.md) checks the
// pool is gone before BSC is unhalted, and a later store migration can call
// removeStalePendingPoolV136 again, which does nothing once the pool is gone.
func migrateStoreV136RemoveStaleBSCPool(ctx cosmos.Context, mgr *Mgrs) {
	if err := removeStalePendingPoolV136(ctx, mgr, common.BNBBEP20Asset); err != nil {
		ctx.Logger().Error("fail to remove stale BSC.BNB pool", "error", err)
	}
}
