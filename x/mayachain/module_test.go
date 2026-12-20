package mayachain

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

type ModuleSuite struct{}

var _ = Suite(&ModuleSuite{})

// mayachainStoreHash hashes every key and value of the mayachain store, so two
// nodes that processed the same block can be compared like their app hash.
func mayachainStoreHash(ctx cosmos.Context) string {
	h := sha256.New()
	iter := ctx.KVStore(keyThorchain).Iterator(nil, nil)
	defer iter.Close()
	var size [8]byte
	for ; iter.Valid(); iter.Next() {
		for _, b := range [][]byte{iter.Key(), iter.Value()} {
			binary.BigEndian.PutUint64(size[:], uint64(len(b)))
			_, _ = h.Write(size[:])
			_, _ = h.Write(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// upgradeBlock builds the state at the start of the block where the lowest
// active version moves from `from` to `to`: the network version stored by the
// previous block is `from` (none when storedVer is false), the store version is
// storeVer and the only active node already runs `to`. It returns that context,
// the managers of a node that processed the previous block in the same process,
// and a constructor for the managers of a node restarted just before this block.
func upgradeBlock(c *C, from, to semver.Version, storeVer int64, storedVer bool) (cosmos.Context, *Mgrs, func() *Mgrs) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	fresh := func() *Mgrs {
		return NewManagers(k, mgr.cdc, mgr.coinKeeper, mgr.accountKeeper, mgr.ibcTransferkeeper, mgr.storeKey)
	}

	na := GetRandomValidatorNode(NodeActive)
	na.Version = from.String()
	c.Assert(k.SetNodeAccount(ctx, na), IsNil)
	k.SetStoreVersion(ctx, storeVer)
	if storedVer {
		k.SetVersionWithCtx(ctx, from)
	} else {
		ctx.KVStore(keyThorchain).Delete([]byte("version//"))
	}

	// the running node loaded `from` while processing the previous block
	running := fresh()
	if from.GTE(semver.MustParse("1.96.0")) {
		prevCtx, _ := ctx.CacheContext()
		c.Assert(running.BeginBlock(prevCtx), IsNil)
	} else {
		// managers before 1.96.0 no longer build; the legacy path only reads the version
		running.currentVersion = from
	}
	c.Assert(running.GetVersion().String(), Equals, from.String())

	na.Version = to.String()
	c.Assert(k.SetNodeAccount(ctx, na), IsNil)
	_, hasVer := k.GetVersionWithCtx(ctx)
	c.Assert(hasVer, Equals, storedVer)
	return ctx, running, fresh
}

func (s *ModuleSuite) TestBeginBlockVersionRestartAtUpgradeBlock(c *C) {
	swVersion := constants.SWVersion
	defer func() { constants.SWVersion = swVersion }()

	from, to := semver.MustParse("1.135.0"), semver.MustParse("1.136.0")
	ctx, running, fresh := upgradeBlock(c, from, to, 135, true)
	constants.SWVersion = to

	runningCtx, _ := ctx.CacheContext()
	c.Assert(AppModule{mgr: running}.beginBlockVersion(runningCtx), IsNil)
	restartedCtx, _ := ctx.CacheContext()
	restarted := fresh()
	c.Assert(AppModule{mgr: restarted}.beginBlockVersion(restartedCtx), IsNil)

	c.Check(running.Keeper().GetStoreVersion(runningCtx), Equals, int64(136))
	c.Check(restarted.Keeper().GetStoreVersion(restartedCtx), Equals, int64(136))
	c.Check(restarted.GetVersion().String(), Equals, to.String())
	c.Check(mayachainStoreHash(restartedCtx), Equals, mayachainStoreHash(runningCtx))
}

func (s *ModuleSuite) TestBeginBlockVersionOldBinaryStopsAtUpgradeBlock(c *C) {
	swVersion := constants.SWVersion
	defer func() { constants.SWVersion = swVersion }()

	from, to := semver.MustParse("1.135.0"), semver.MustParse("1.136.0")
	ctx, running, fresh := upgradeBlock(c, from, to, 135, true)
	constants.SWVersion = from

	// a 1.135 binary restarted at the upgrade block must stop before applying it
	restartedCtx, _ := ctx.CacheContext()
	restarted := fresh()
	err := AppModule{mgr: restarted}.beginBlockVersion(restartedCtx)
	c.Assert(err, NotNil)
	c.Check(err, FitsTypeOf, unsupportedVersionError{})
	c.Check(restarted.Keeper().GetStoreVersion(restartedCtx), Equals, int64(135))

	// as must one that kept running
	runningCtx, _ := ctx.CacheContext()
	err = AppModule{mgr: running}.beginBlockVersion(runningCtx)
	c.Assert(err, NotNil)
	c.Check(err, FitsTypeOf, unsupportedVersionError{})
}

func (s *ModuleSuite) TestBeginBlockVersionRestartBeforeStoredVersion(c *C) {
	swVersion := constants.SWVersion
	defer func() { constants.SWVersion = swVersion }()

	// replaying the 1.96.0 upgrade block: no network version is stored yet,
	// so both nodes take the legacy path and still agree
	from, to := semver.MustParse("1.95.0"), semver.MustParse("1.96.0")
	ctx, running, fresh := upgradeBlock(c, from, to, 95, false)
	constants.SWVersion = to

	runningCtx, _ := ctx.CacheContext()
	c.Assert(AppModule{mgr: running}.beginBlockVersion(runningCtx), IsNil)
	restartedCtx, _ := ctx.CacheContext()
	restarted := fresh()
	c.Assert(AppModule{mgr: restarted}.beginBlockVersion(restartedCtx), IsNil)

	c.Check(running.Keeper().GetStoreVersion(runningCtx), Equals, int64(95))
	c.Check(restarted.Keeper().GetStoreVersion(restartedCtx), Equals, int64(95))
	storedVer, hasVer := restarted.Keeper().GetVersionWithCtx(restartedCtx)
	c.Check(hasVer, Equals, true)
	c.Check(storedVer.String(), Equals, to.String())
	c.Check(mayachainStoreHash(restartedCtx), Equals, mayachainStoreHash(runningCtx))
}
