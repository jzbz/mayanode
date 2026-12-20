package keeperv1

import (
	"fmt"

	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// Hardfork cleanup must also remove the legacy keeper interface methods and
// their migration, genesis, invariant, and pre-1.135 dispatch references.

// Legacy access is isolated for pre-1.135 versioned execution, migration and
// genesis round trips. The old owner keys and protobuf fields stay unchanged.
//
// Legacy/Deprecated: Use SetAffiliateCollector for normal versioned writes.
// Retained for pre-1.135 execution, migration, and legacy genesis handling.
func (k KVStore) SetLegacyAffiliateCollector(ctx cosmos.Context, collector AffiliateFeeCollector) {
	k.setAffiliateCollectorV1(ctx, collector)
}

func (k KVStore) setAffiliateCollectorV1(ctx cosmos.Context, collector AffiliateFeeCollector) {
	k.setAffiliateCollector(ctx, k.GetKey(ctx, prefixLegacyAffiliateCollector, collector.OwnerAddress.String()), collector)
}

// Legacy/Deprecated: Use GetAffiliateCollector with a MAYAName for named collectors.
// Retained for pre-1.135 execution, migration, and legacy genesis handling.
func (k KVStore) GetLegacyAffiliateCollector(ctx cosmos.Context, owner cosmos.AccAddress) (AffiliateFeeCollector, error) {
	record := NewAffiliateFeeCollector(owner, cosmos.ZeroUint())
	_, err := k.getAffiliateCollector(ctx, k.GetKey(ctx, prefixLegacyAffiliateCollector, record.OwnerAddress.String()), &record)
	return record, err
}

// Legacy/Deprecated: Use GetAffiliateCollectorIterator for named collectors.
// Retained for pre-1.135 execution, migration, and legacy genesis handling.
func (k KVStore) GetLegacyAffiliateCollectorIterator(ctx cosmos.Context) cosmos.Iterator {
	return k.getIterator(ctx, prefixLegacyAffiliateCollector)
}

// Legacy/Deprecated: Use GetAffiliateCollectors for named collectors.
// Retained for pre-1.135 execution, migration, and legacy genesis handling.
func (k KVStore) GetLegacyAffiliateCollectors(ctx cosmos.Context) ([]AffiliateFeeCollector, error) {
	switch {
	case k.GetVersion().GTE(semver.MustParse("1.135.0")): // zly/mayaname-affiliate-collectors
		return k.getLegacyAffiliateCollectorsV135(ctx)
	default:
		return k.getAffiliateCollectorsV1(ctx)
	}
}

// DeleteLegacyAffiliateCollector is used only after the migration has settled
// the owner-based claim successfully.
//
// Legacy/Deprecated: Only for cleanup after successful legacy collector migration.
func (k KVStore) DeleteLegacyAffiliateCollector(ctx cosmos.Context, owner cosmos.AccAddress) {
	k.del(ctx, k.GetKey(ctx, prefixLegacyAffiliateCollector, owner.String()))
}

// Legacy/Deprecated: Retained for pre-1.135 execution, migration, and legacy genesis handling.
func (k KVStore) getLegacyAffiliateCollectorsV135(ctx cosmos.Context) ([]AffiliateFeeCollector, error) {
	prefix := prefixLegacyAffiliateCollector
	var affCols []AffiliateFeeCollector
	iterator := k.getIterator(ctx, prefix)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var ac AffiliateFeeCollector
		err := k.Cdc().Unmarshal(iterator.Value(), &ac)
		if err != nil {
			return nil, dbError(ctx, "Unmarshal: ac", err)
		}
		key := ac.OwnerAddress.String()
		if ac.Name != "" || ac.OwnerAddress.Empty() {
			return nil, dbError(ctx, "invalid legacy affiliate collector", fmt.Errorf("key %q", iterator.Key()))
		}
		if string(iterator.Key()) != k.GetKey(ctx, prefix, key) {
			return nil, dbError(ctx, "affiliate collector key mismatch", fmt.Errorf("key %q", iterator.Key()))
		}
		if err := ac.Valid(k.GetVersion()); err != nil {
			return nil, dbError(ctx, "invalid affiliate collector", err)
		}
		affCols = append(affCols, ac)
	}
	return affCols, nil
}

func (k KVStore) getAffiliateCollectorsV1(ctx cosmos.Context) ([]AffiliateFeeCollector, error) {
	var affCols []AffiliateFeeCollector
	iterator := k.GetLegacyAffiliateCollectorIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var ac AffiliateFeeCollector
		err := k.Cdc().Unmarshal(iterator.Value(), &ac)
		if err != nil {
			return nil, dbError(ctx, "Unmarshal: ac", err)
		}
		affCols = append(affCols, ac)
	}
	return affCols, nil
}
