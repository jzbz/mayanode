package keeperv1

import (
	"fmt"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

func (k KVStore) setPOLReserveDeposit(ctx cosmos.Context, key string, record POLReserveDeposit) {
	store := ctx.KVStore(k.storeKey)
	buf := k.cdc.MustMarshal(&record)
	if buf == nil {
		store.Delete([]byte(key))
	} else {
		store.Set([]byte(key), buf)
	}
}

func (k KVStore) getPOLReserveDeposit(ctx cosmos.Context, key string, record *POLReserveDeposit) (bool, error) {
	store := ctx.KVStore(k.storeKey)
	if !store.Has([]byte(key)) {
		return false, nil
	}

	bz := store.Get([]byte(key))
	if err := k.cdc.Unmarshal(bz, record); err != nil {
		return true, dbError(ctx, fmt.Sprintf("Unmarshal kvstore: (%T) %s", record, key), err)
	}
	return true, nil
}

// GetPOLReserveDeposit returns the CACAO the pol_reserve module has added to the given pool
func (k KVStore) GetPOLReserveDeposit(ctx cosmos.Context, asset common.Asset) (POLReserveDeposit, error) {
	record := NewPOLReserveDeposit(asset)
	_, err := k.getPOLReserveDeposit(ctx, k.GetKey(ctx, prefixPOLReserve, asset.String()), &record)
	return record, err
}

// SetPOLReserveDeposit saves the pol_reserve deposit record of a pool
func (k KVStore) SetPOLReserveDeposit(ctx cosmos.Context, record POLReserveDeposit) error {
	k.setPOLReserveDeposit(ctx, k.GetKey(ctx, prefixPOLReserve, record.Asset.String()), record)
	return nil
}

// GetPOLReserveDepositIterator iterates every pol_reserve deposit record (genesis export)
func (k KVStore) GetPOLReserveDepositIterator(ctx cosmos.Context) cosmos.Iterator {
	return k.getIterator(ctx, prefixPOLReserve)
}

// IsPOLReserveEligiblePool reports whether the pol_reserve module may deploy
// into the given pool. Precedence: POLReserveBlacklist-<ASSET> > 0 excludes,
// POLReserveWhitelist-<ASSET> > 0 includes, otherwise gas assets are eligible.
// THORNode also includes TOR anchor pools by default; MAYAChain has no TOR
// anchors, so other pools (e.g. stablecoins) need the whitelist mimir.
func (k KVStore) IsPOLReserveEligiblePool(ctx cosmos.Context, asset common.Asset) bool {
	key := asset.MimirString()
	if v, err := k.GetMimir(ctx, "POLReserveBlacklist-"+key); err == nil && v > 0 {
		return false
	}
	if v, err := k.GetMimir(ctx, "POLReserveWhitelist-"+key); err == nil && v > 0 {
		return true
	}
	return asset.IsGasAsset()
}

// AddPOLReserveCycleFee adds a pool's liquidity fee to the current pool-cycle
// accumulator used to rank pools for pol_reserve deployment.
func (k KVStore) AddPOLReserveCycleFee(ctx cosmos.Context, asset common.Asset, fee uint64) {
	if fee == 0 {
		return
	}
	key := k.GetKey(ctx, prefixPOLReserveCycleFee, asset.String())
	var current uint64
	if _, err := k.getUint64(ctx, key, &current); err != nil {
		ctx.Logger().Error("fail to get pol reserve cycle fee", "asset", asset, "error", err)
		return
	}
	k.setUint64(ctx, key, current+fee)
}

// RotatePOLReserveCycleFee moves a pool's current-cycle fee into the
// previous-cycle snapshot and starts a new cycle at zero.
func (k KVStore) RotatePOLReserveCycleFee(ctx cosmos.Context, asset common.Asset) {
	key := k.GetKey(ctx, prefixPOLReserveCycleFee, asset.String())
	var current uint64
	if _, err := k.getUint64(ctx, key, &current); err != nil {
		ctx.Logger().Error("fail to get pol reserve cycle fee", "asset", asset, "error", err)
		return
	}
	k.setUint64(ctx, k.GetKey(ctx, prefixPOLReservePrevCycleFee, asset.String()), current)
	k.setUint64(ctx, key, 0)
}

// GetPOLReserveEffectiveFee returns the fee used to rank a pool for
// pol_reserve deployment: the previous complete pool cycle when it is
// non-zero, otherwise the fees collected so far in the current cycle.
func (k KVStore) GetPOLReserveEffectiveFee(ctx cosmos.Context, asset common.Asset) (uint64, error) {
	var prev uint64
	if _, err := k.getUint64(ctx, k.GetKey(ctx, prefixPOLReservePrevCycleFee, asset.String()), &prev); err != nil {
		return 0, err
	}
	if prev > 0 {
		return prev, nil
	}
	var current uint64
	_, err := k.getUint64(ctx, k.GetKey(ctx, prefixPOLReserveCycleFee, asset.String()), &current)
	return current, err
}
