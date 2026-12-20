//go:build !testnet && !stagenet && !regtest && !mocknet
// +build !testnet,!stagenet,!regtest,!mocknet

package mayachain

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

type ScheduledMigrationChaosnetSuite struct{}

var _ = Suite(&ScheduledMigrationChaosnetSuite{})

// runArmedScheduledMigration seeds an Active asgard holding KUJI and BTC, arms
// `ScheduledMigration` at the current height, runs EndBlock at the given
// version and returns the vault afterwards.
func runArmedScheduledMigration(c *C, version string) Vault {
	ctx, mgr := setupManagerForTest(c)
	mgr.currentVersion = semver.MustParse(version)

	vault := GetRandomVault()
	vault.Status = ActiveVault
	vault.Coins = common.NewCoins(
		common.NewCoin(common.KUJIAsset, cosmos.NewUint(5000)),
		common.NewCoin(common.BTCAsset, cosmos.NewUint(12345)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	mgr.K.SetMimir(ctx, constants.MimirKeyScheduledMigration, ctx.BlockHeight())
	c.Assert(newScheduledMigrationMgr().EndBlock(ctx, mgr), IsNil)

	after, err := mgr.Keeper().GetVault(ctx, vault.PubKey)
	c.Assert(err, IsNil)
	return after
}

// From 1.136.0 the mainnet body is cleared: arming the Mimir changes nothing.
func (s *ScheduledMigrationChaosnetSuite) TestScheduledMigrationClearedAtV136(c *C) {
	vault := runArmedScheduledMigration(c, "1.136.0")
	c.Assert(vault.GetCoin(common.KUJIAsset).Amount.Uint64(), Equals, uint64(5000))
	c.Assert(vault.GetCoin(common.BTCAsset).Amount.Uint64(), Equals, uint64(12345))
}

// Below 1.135.5 the KUJI/XRD body still runs, so replaying a height at which the
// migration fired gives the same state.
func (s *ScheduledMigrationChaosnetSuite) TestScheduledMigrationV135BodyKeptForReplay(c *C) {
	vault := runArmedScheduledMigration(c, "1.135.0")
	c.Assert(vault.GetCoin(common.KUJIAsset).Amount.IsZero(), Equals, true)
	c.Assert(vault.GetCoin(common.BTCAsset).Amount.Uint64(), Equals, uint64(12345))
}
