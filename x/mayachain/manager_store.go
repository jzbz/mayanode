package mayachain

import (
	"fmt"

	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

// StoreManager define the method as the entry point for store upgrade
type StoreManager interface {
	Iterator(_ cosmos.Context) error
}

// StoreMgr implement StoreManager interface
type StoreMgr struct {
	mgr *Mgrs
}

// newStoreMgr create a new instance of StoreMgr
func newStoreMgr(mgr *Mgrs) *StoreMgr {
	return &StoreMgr{
		mgr: mgr,
	}
}

// Iterator implement StoreManager interface decide whether it need to upgrade store
func (smgr *StoreMgr) Iterator(ctx cosmos.Context) error {
	version := smgr.mgr.GetVersion()

	if version.Major > constants.SWVersion.Major || version.Minor > constants.SWVersion.Minor {
		return fmt.Errorf("out of date software: have %s, network running %s", constants.SWVersion, version)
	}

	storeVer := smgr.mgr.Keeper().GetStoreVersion(ctx)
	if storeVer < 0 {
		return fmt.Errorf("unable to get store version: %d", storeVer)
	}
	ctx.Logger().Info("Store migration check", "current_store_version", storeVer, "target_version", version.Minor)
	if uint64(storeVer) < version.Minor {
		ctx.Logger().Info("Store migration needed", "from", storeVer, "to", version.Minor)
		for i := uint64(storeVer + 1); i <= version.Minor; i++ {
			if err := smgr.migrate(ctx, i); err != nil {
				return err
			}
		}
	} else {
		ctx.Logger().Debug("No store migration needed", "store_version", storeVer, "minor_version", version.Minor)
	}

	smgr.iteratePatch(ctx, version)
	return nil
}

func (smgr *StoreMgr) migrate(ctx cosmos.Context, i uint64) error {
	ctx.Logger().Info("Migrating store to new version", "version", i)
	// add the logic to migrate store here when it is needed

	switch i {
	case 96:
		migrateStoreV96(ctx, smgr.mgr)
	case 102:
		migrateStoreV102(ctx, smgr.mgr)
	case 104:
		migrateStoreV104(ctx, smgr.mgr)
	case 105:
		migrateStoreV105(ctx, smgr.mgr)
	case 106:
		migrateStoreV106(ctx, smgr.mgr)
	case 107:
		migrateStoreV107(ctx, smgr.mgr)
	case 108:
		migrateStoreV108(ctx, smgr.mgr)
	case 109:
		migrateStoreV109(ctx, smgr.mgr)
	case 110:
		migrateStoreV110(ctx, smgr.mgr)
	case 111:
		migrateStoreV111(ctx, smgr.mgr)
	case 112:
		migrateStoreV112(ctx, smgr.mgr)
	case 113:
		migrateStoreV113(ctx, smgr.mgr)
	case 114:
		migrateStoreV114(ctx, smgr.mgr)
	case 115:
		migrateStoreV115(ctx, smgr.mgr)
	case 116:
		migrateStoreV116(ctx, smgr.mgr)
	case 117:
		migrateStoreV117(ctx, smgr.mgr)
	case 118:
		migrateStoreV118(ctx, smgr.mgr)
	case 119:
		migrateStoreV119(ctx, smgr.mgr)
	case 120:
		migrateStoreV120(ctx, smgr.mgr)
	case 121:
		migrateStoreV121(ctx, smgr.mgr)
	case 122:
		migrateStoreV122(ctx, smgr.mgr)
	case 123:
		migrateStoreV123(ctx, smgr.mgr)
	case 124:
		migrateStoreV124(ctx, smgr.mgr)
	case 125:
		migrateStoreV125(ctx, smgr.mgr)
	case 126:
		migrateStoreV126(ctx, smgr.mgr)
	case 127:
		migrateStoreV127(ctx, smgr.mgr)
	case 129:
		migrateStoreV129(ctx, smgr.mgr)
	case 130:
		migrateStoreV130(ctx, smgr.mgr)
	case 131:
		migrateStoreV131(ctx, smgr.mgr)
	// v133 case is INTENTIONALLY DIFFERENT from every earlier case above:
	// migrateStoreV133 returns an error and this switch propagates it up,
	// where module.go:200-201 turns it into os.Exit(10) on every validator.
	// This is by design — the v133 CACAO recovery migration moves user
	// funds atomically and cannot commit partially; fail-hard is safer than
	// silently advancing SetStoreVersion past a broken run. All migrations
	// v96-v131 above are void-return by convention; v133 is a deliberate
	// fork of that convention, NOT an oversight to be normalized back in a
	// later "cleanup" refactor. See migrateStoreV133's docstring for the
	// full fail-hard semantics and the emergency-binary recovery path.
	// (Fable-5.1/ar-arch F1 / AR-H1 — 2026-09-15.)
	case 133:
		if err := migrateStoreV133(ctx, smgr.mgr); err != nil {
			ctx.Logger().Error("v133 migration failed — store version NOT advanced; os.Exit(10) will follow on every validator (see migrateStoreV133 docstring)", "error", err)
			return err
		}
	case 134:
		migrateStoreV134(ctx, smgr.mgr)
	case 135:
		migrateStoreV135(ctx, smgr.mgr)
	// v136 fails hard like v133: the THOR.RUNE reconciliation debits vaults
	// and cannot commit partially or be skipped.
	case 136:
		if err := migrateStoreV136(ctx, smgr.mgr); err != nil {
			ctx.Logger().Error("v136 migration failed — store version NOT advanced; os.Exit(10) will follow on every validator", "error", err)
			return err
		}
	case 137:
		migrateStoreV137(ctx, smgr.mgr)
	}

	if i == 135 {
		// The migration keeps the established void-return pattern, but its financial
		// postcondition must hold before advancing the store version. Any remaining
		// legacy record means rollback or failure; return through the existing fatal
		// migration path so the next startup retries before named accounting runs.
		iterator := smgr.mgr.Keeper().GetLegacyAffiliateCollectorIterator(ctx)
		incomplete := iterator.Valid()
		iterator.Close()
		if incomplete {
			return fmt.Errorf("cannot complete store migration v135: legacy affiliate collectors remain")
		}
	}

	smgr.mgr.Keeper().SetStoreVersion(ctx, int64(i))
	return nil
}
