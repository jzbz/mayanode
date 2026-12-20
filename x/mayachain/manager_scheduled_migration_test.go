//go:build mocknet || regtest || testnet
// +build mocknet regtest testnet

package mayachain

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/constants"
)

type ScheduledMigrationMgrSuite struct{}

var _ = Suite(&ScheduledMigrationMgrSuite{})

func (s *ScheduledMigrationMgrSuite) TestScheduledMigrationTriggersAtCorrectHeight(c *C) {
	ctx, mgr := setupManagerForTest(c)

	// Schedule the migration for the next block.
	scheduledHeight := ctx.BlockHeight() + 1
	mgr.K.SetMimir(ctx, constants.MimirKeyScheduledMigration, scheduledHeight)

	// Sentinel must remain unset: the configured height is one block in the
	// future, so EndBlock at the current height is a no-op.
	c.Assert(mgr.scheduledMigrationManager.EndBlock(ctx, mgr), IsNil)

	mimirValue, err := mgr.K.GetMimir(ctx, scheduledMigrationTestSentinelKey)
	c.Assert(err, IsNil)
	c.Assert(mimirValue, Equals, int64(-1),
		Commentf("sentinel must remain unset before the scheduled height"))

	// Advance to the scheduled height and run EndBlock — sentinel must be set.
	ctx = ctx.WithBlockHeight(scheduledHeight)

	c.Assert(mgr.scheduledMigrationManager.EndBlock(ctx, mgr), IsNil)

	mimirValue, err = mgr.K.GetMimir(ctx, scheduledMigrationTestSentinelKey)
	c.Assert(err, IsNil)
	c.Assert(mimirValue, Equals, scheduledMigrationTestSentinelValue,
		Commentf("sentinel must be written when the scheduled height is reached"))
}

func (s *ScheduledMigrationMgrSuite) TestScheduledMigrationNoOpWhenUnset(c *C) {
	ctx, mgr := setupManagerForTest(c)

	// No Mimir set: every EndBlock call must be a no-op.
	c.Assert(mgr.scheduledMigrationManager.EndBlock(ctx, mgr), IsNil)

	mimirValue, err := mgr.K.GetMimir(ctx, scheduledMigrationTestSentinelKey)
	c.Assert(err, IsNil)
	c.Assert(mimirValue, Equals, int64(-1))
}

func (s *ScheduledMigrationMgrSuite) TestScheduledMigrationNegativeHeightNoOp(c *C) {
	ctx, mgr := setupManagerForTest(c)

	// Setting the Mimir to -1 is the operator-facing "explicit dormant"
	// signal. The dispatcher has no special-case for it — it just relies on
	// `BlockHeight() != -1` (block height is always >= 0) to skip.
	mgr.K.SetMimir(ctx, constants.MimirKeyScheduledMigration, -1)

	c.Assert(mgr.scheduledMigrationManager.EndBlock(ctx, mgr), IsNil)

	mimirValue, err := mgr.K.GetMimir(ctx, scheduledMigrationTestSentinelKey)
	c.Assert(err, IsNil)
	c.Assert(mimirValue, Equals, int64(-1))
}
