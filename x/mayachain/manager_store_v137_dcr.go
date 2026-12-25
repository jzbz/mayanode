package mayachain

import (
	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// migrateStoreV137 performs the v1.137.0 store migration across all networks
// (mainnet, stagenet, mocknet, regtest).
func migrateStoreV137(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v137", "error", err)
		}
	}()
	migrateStoreV137DCRAliases(ctx, mgr)
	ctx.Logger().Info("Completed v137 store migration")
}

// migrateStoreV137DCRAliases deletes MAYAName DCR aliases that are not valid
// Decred addresses under the 1.137.0 rules (version-0 P2PKH/P2SH only:
// Ds/Dc on mainnet/stagenet, Ts/Tc on testnet, Rs/Rc on mocknet).
//
// Before 1.137.0, DCRChain was inactive and unknown to address validation, so
// MsgManageMAYAName accepted arbitrary strings as DCR aliases. Any such alias
// must be purged at the upgrade height before DCR pools open so invalid strings
// can never become DCR outbound destinations. If a MAYAName had DCR as its
// preferred asset and its DCR alias was removed, PreferredAsset is cleared too.
//
// The address check is pinned to 1.137.0 so replaying this block always uses
// the rules it ran with.
func migrateStoreV137DCRAliases(ctx cosmos.Context, mgr *Mgrs) {
	version := semver.MustParse("1.137.0")
	k := mgr.Keeper()

	var changed []MAYAName
	iter := k.GetMAYANameIterator(ctx)
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		var mn MAYAName
		if err := k.Cdc().Unmarshal(iter.Value(), &mn); err != nil {
			ctx.Logger().Error("fail to unmarshal MAYAName", "key", string(iter.Key()), "error", err)
			continue
		}
		kept := make([]MAYANameAlias, 0, len(mn.Aliases))
		removed := false
		for _, alias := range mn.Aliases {
			if alias.Chain.Equals(common.DCRChain) && !alias.Address.IsChain(common.DCRChain, version) {
				ctx.Logger().Info("remove invalid DCR MAYAName alias", "name", mn.Name, "address", alias.Address.String())
				removed = true
				continue
			}
			kept = append(kept, alias)
		}
		if !removed {
			continue
		}
		mn.Aliases = kept
		if mn.PreferredAsset.GetChain().Equals(common.DCRChain) && mn.GetAlias(common.DCRChain).IsEmpty() {
			mn.PreferredAsset = common.EmptyAsset
		}
		changed = append(changed, mn)
	}

	for _, mn := range changed {
		k.SetMAYAName(ctx, mn)
	}
	ctx.Logger().Info("v137 DCR MAYAName alias cleanup", "names_updated", len(changed))
}
