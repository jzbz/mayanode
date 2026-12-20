//go:build stagenet
// +build stagenet

package mayachain

import (
	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// iteratePatch runs patch-level store migrations on stagenet.
// It encodes the current target as minor*1000+patch and compares against the
// last-run patch version stored under prefixStorePatchVersion.
//
// Example: version 1.129.1 → target key 129001.
// When a node upgrades from 1.129.0 to 1.129.1, storeVer==129000 (or 0 if no
// patch migration has ever run) and target==129001, so migrateStorePatch129_1
// is executed exactly once.
func (smgr *StoreMgr) iteratePatch(ctx cosmos.Context, version semver.Version) {
	target := version.Minor*1000 + version.Patch
	if target == 0 {
		return
	}

	patchVer := uint64(smgr.mgr.Keeper().GetStorePatchVersion(ctx))

	// If no patch migration has ever run, baseline to the current minor version
	// so we don't iterate thousands of historical no-op slots.
	if patchVer == 0 {
		patchVer = version.Minor * 1000
	}

	if patchVer >= target {
		ctx.Logger().Debug("No patch migration needed", "patch_store_version", patchVer, "target", target)
		return
	}

	ctx.Logger().Info("Patch migration needed", "from", patchVer, "to", target)
	for i := patchVer + 1; i <= target; i++ {
		smgr.migratePatch(ctx, i)
	}
}

// migratePatch dispatches a single patch-level migration by its encoded key
// (minor*1000 + patch). Add new cases here when a stagenet patch migration is needed.
func (smgr *StoreMgr) migratePatch(ctx cosmos.Context, i uint64) {
	ctx.Logger().Info("Migrating store patch version", "version", i)
	switch i {
	case 129001:
		migrateStorePatch129_1(ctx, smgr.mgr)
	}
	smgr.mgr.Keeper().SetStorePatchVersion(ctx, int64(i))
}

// migrateStorePatch129_1 rescales all stored ADA amounts from 6-decimal lovelace
// to 8-decimal MAYAChain protocol units (multiply by 100).
//
// Before bifrost fix (branch fix/cardano-ada-decimal-scaling), the Cardano client
// reported amounts as raw lovelace values wrapped in cosmos.Uint.  After the fix,
// amounts are scaled to 8 decimals (×100) before being sent to MAYAChain, which is
// consistent with how every other non-8-decimal chain is handled.
//
// State touched:
//   - Pool.BalanceAsset for ADA.ADA
//   - Vault.Coins[ADA.ADA].Amount for all vaults
//   - LiquidityProvider.PendingAsset and AssetDepositValue for all ADA LPs
func migrateStorePatch129_1(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store patch 129.1", "error", err)
		}
	}()

	const scaleFactor = uint64(100) // 10^(8-6): lovelace → protocol units

	// --- Pool ---
	pool, err := mgr.Keeper().GetPool(ctx, common.ADAAsset)
	if err != nil {
		ctx.Logger().Error("patch 129.1: fail to get ADA pool", "error", err)
	} else {
		changed := false
		if !pool.BalanceAsset.IsZero() {
			pool.BalanceAsset = pool.BalanceAsset.MulUint64(scaleFactor)
			changed = true
		}
		if !pool.PendingInboundAsset.IsZero() {
			pool.PendingInboundAsset = pool.PendingInboundAsset.MulUint64(scaleFactor)
			changed = true
		}
		if changed {
			if err := mgr.Keeper().SetPool(ctx, pool); err != nil {
				ctx.Logger().Error("patch 129.1: fail to set ADA pool", "error", err)
			} else {
				ctx.Logger().Info("patch 129.1: rescaled ADA pool asset amounts",
					"balance_asset", pool.BalanceAsset, "pending_inbound_asset", pool.PendingInboundAsset)
			}
		}
	}

	// --- Vaults ---
	vaultIterator := mgr.Keeper().GetVaultIterator(ctx)
	defer vaultIterator.Close()
	for ; vaultIterator.Valid(); vaultIterator.Next() {
		var vault Vault
		if err := mgr.Keeper().Cdc().Unmarshal(vaultIterator.Value(), &vault); err != nil {
			ctx.Logger().Error("patch 129.1: fail to unmarshal vault", "error", err)
			continue
		}
		changed := false
		for i, coin := range vault.Coins {
			if coin.Asset.Equals(common.ADAAsset) && !coin.Amount.IsZero() {
				vault.Coins[i].Amount = coin.Amount.MulUint64(scaleFactor)
				changed = true
			}
		}
		if changed {
			if err := mgr.Keeper().SetVault(ctx, vault); err != nil {
				ctx.Logger().Error("patch 129.1: fail to set vault", "vault", vault.PubKey, "error", err)
			} else {
				ctx.Logger().Info("patch 129.1: rescaled ADA coins in vault", "vault", vault.PubKey)
			}
		}
	}

	// --- Liquidity Providers ---
	lpIterator := mgr.Keeper().GetLiquidityProviderIterator(ctx, common.ADAAsset)
	defer lpIterator.Close()
	for ; lpIterator.Valid(); lpIterator.Next() {
		var lp LiquidityProvider
		if err := mgr.Keeper().Cdc().Unmarshal(lpIterator.Value(), &lp); err != nil {
			ctx.Logger().Error("patch 129.1: fail to unmarshal LP", "error", err)
			continue
		}
		changed := false
		if !lp.PendingAsset.IsZero() {
			lp.PendingAsset = lp.PendingAsset.MulUint64(scaleFactor)
			changed = true
		}
		if !lp.AssetDepositValue.IsZero() {
			lp.AssetDepositValue = lp.AssetDepositValue.MulUint64(scaleFactor)
			changed = true
		}
		if changed {
			mgr.Keeper().SetLiquidityProvider(ctx, lp)
			ctx.Logger().Info("patch 129.1: rescaled ADA LP amounts",
				"cacao_addr", lp.CacaoAddress, "asset_addr", lp.AssetAddress)
		}
	}

	ctx.Logger().Info("patch 129.1: ADA decimal migration complete")
}
