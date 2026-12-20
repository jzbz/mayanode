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

type ChaosnetZecWriteDownSuite struct{}

var _ = Suite(&ChaosnetZecWriteDownSuite{})

func (s *ChaosnetZecWriteDownSuite) SetUpSuite(c *C) {
	SetupConfigForTest()
}

func (s *ChaosnetZecWriteDownSuite) TestMainnetZecWriteDowns(c *C) {
	c.Assert(mainnetZecWriteDowns, HasLen, 2)
	total := uint64(0)
	for _, wd := range mainnetZecWriteDowns {
		_, err := common.NewPubKey(wd.pubKey)
		c.Assert(err, IsNil, Commentf("pubkey %s", wd.pubKey))
		c.Assert(wd.target < wd.expected, Equals, true)
		total += wd.expected - wd.target
	}
	// c38ffc5d (8,157,707,904 + 90,000 fee) and 3979701d (170,000 + 90,000 fee).
	c.Assert(total, Equals, uint64(8_157_797_904+260_000))
}

// The scheduled migration writes the records down only once the network
// version is 1.135.5; below it, the KUJI/XRD cleanup runs as in 1.135.4, and
// from 1.136.0 there is no scheduled migration.
func (s *ChaosnetZecWriteDownSuite) TestScheduledMigrationGatedByVersion(c *C) {
	for _, tc := range []struct {
		version     string
		written     bool
		kujiCleared bool
	}{
		{"1.135.4", false, true},
		{"1.135.5", true, false},
		{"1.136.0", false, false},
	} {
		ctx, mgr := setupManagerForTest(c)
		mgr.currentVersion = semver.MustParse(tc.version)
		for _, wd := range mainnetZecWriteDowns {
			pk, err := common.NewPubKey(wd.pubKey)
			c.Assert(err, IsNil)
			vault := NewVault(1, ActiveVault, AsgardVault, pk, []string{common.ZECChain.String(), common.KUJIChain.String()}, nil)
			vault.AddFunds(common.NewCoins(
				common.NewCoin(common.ZECAsset, cosmos.NewUint(wd.expected)),
				common.NewCoin(common.KUJIAsset, cosmos.NewUint(5_000)),
			))
			c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)
		}

		mgr.Keeper().SetMimir(ctx, constants.MimirKeyScheduledMigration, ctx.BlockHeight())
		c.Assert(newScheduledMigrationMgr().EndBlock(ctx, mgr), IsNil)

		for _, wd := range mainnetZecWriteDowns {
			pk, err := common.NewPubKey(wd.pubKey)
			c.Assert(err, IsNil)
			vault, err := mgr.Keeper().GetVault(ctx, pk)
			c.Assert(err, IsNil)
			want := wd.expected
			if tc.written {
				want = wd.target
			}
			c.Assert(vault.GetCoin(common.ZECAsset).Amount.Uint64(), Equals, want, Commentf("version %s", tc.version))
			c.Assert(vault.GetCoin(common.KUJIAsset).Amount.IsZero(), Equals, tc.kujiCleared, Commentf("version %s", tc.version))
		}
	}
}
