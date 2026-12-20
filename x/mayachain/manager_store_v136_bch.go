package mayachain

import (
	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// migrateStoreV136BCHAliases deletes MAYAName BCH aliases that are not BCH
// addresses under the 1.136.0 rules (CashAddr only).
//
// From 1.112.0 to 1.135.x BCHChain was unknown to the address functions, and
// IsChain answered true for any address on an unknown chain, so
// MsgManageMAYAName accepted any string as a BCH alias, including legacy base58,
// which is byte-identical to a BTC address. Such an alias must not become a
// BCH destination now that BCH is supported. A BCH preferred asset whose alias
// is removed is cleared too (none can exist: it needs a BCH pool).
//
// The address check is pinned to 1.136.0 so replaying this block always uses
// the rules it ran with.
func migrateStoreV136BCHAliases(ctx cosmos.Context, mgr *Mgrs) {
	version := semver.MustParse("1.136.0")
	k := mgr.Keeper()

	var changed []MAYAName
	iter := k.GetMAYANameIterator(ctx)
	for ; iter.Valid(); iter.Next() {
		var mn MAYAName
		if err := k.Cdc().Unmarshal(iter.Value(), &mn); err != nil {
			ctx.Logger().Error("fail to unmarshal MAYAName", "key", string(iter.Key()), "error", err)
			continue
		}
		kept := make([]MAYANameAlias, 0, len(mn.Aliases))
		removed := false
		for _, alias := range mn.Aliases {
			if alias.Chain.Equals(common.BCHChain) && !alias.Address.IsChain(common.BCHChain, version) {
				ctx.Logger().Info("remove invalid BCH MAYAName alias", "name", mn.Name, "address", alias.Address.String())
				removed = true
				continue
			}
			kept = append(kept, alias)
		}
		if !removed {
			continue
		}
		mn.Aliases = kept
		if mn.PreferredAsset.GetChain().Equals(common.BCHChain) && mn.GetAlias(common.BCHChain).IsEmpty() {
			mn.PreferredAsset = common.EmptyAsset
		}
		changed = append(changed, mn)
	}
	iter.Close()

	for _, mn := range changed {
		k.SetMAYAName(ctx, mn)
	}
	ctx.Logger().Info("v136 BCH MAYAName alias cleanup", "names_updated", len(changed))
}
