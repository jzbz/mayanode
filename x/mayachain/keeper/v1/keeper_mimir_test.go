package keeperv1

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"
)

type KeeperMimirSuite struct{}

var _ = Suite(&KeeperMimirSuite{})

func (s *KeeperMimirSuite) TestMimir(c *C) {
	ctx, k := setupKeeperForTest(c)

	k.SetMimir(ctx, "foo", 14)

	val, err := k.GetMimir(ctx, "foo")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(14))

	val, err = k.GetMimir(ctx, "bogus")
	c.Assert(err, IsNil)
	c.Check(val, Equals, int64(-1))

	// test that releasing the kraken removes previously set key/values
	k.SetMimir(ctx, KRAKEN, 0)
	val, err = k.GetMimir(ctx, "foo")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(-1))

	// test that we cannot put the kraken back in the cage
	k.SetMimir(ctx, KRAKEN, -1)
	k.SetMimir(ctx, "foo", 33)
	val, err = k.GetMimir(ctx, "foo")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(-1))
	c.Check(k.GetMimirIterator(ctx), NotNil)

	addr := GetRandomBech32Addr()
	k.SetNodePauseChain(ctx, addr)
	pause := k.GetNodePauseChain(ctx, addr)
	c.Assert(pause, Equals, int64(18))
}

func (s *KeeperMimirSuite) TestIsOperationalMimir(c *C) {
	_, k := setupKeeperForTest(c)
	k.SetVersion(semver.MustParse("1.135.0"))

	for _, key := range []string{"HaltSigning", "HALTADATRADING", "StreamingSwapPause", "MintSynths", "StopSolvencyCheckETH"} {
		c.Check(k.IsOperationalMimir(key), Equals, true, Commentf("%s", key))
	}
	// Symbolic node votes are never operational, even when they contain HALT.
	for _, key := range []string{"ACCEPT_HALTKUJITRADING", "accept_haltrunetrading", "ACCEPT_PAUSE"} {
		c.Check(k.IsOperationalMimir(key), Equals, false, Commentf("%s", key))
	}
	// Pause tuning keys stay economic (thornode parity).
	for _, key := range []string{"NodePauseChainBlocks", "PAUSEONSLASHTHRESHOLD"} {
		c.Check(k.IsOperationalMimir(key), Equals, false, Commentf("%s", key))
	}
	c.Check(k.IsOperationalMimir("MaxSynthPerPoolDepth"), Equals, false)
	// Burning synths stops every synth redemption: economic (thornode parity).
	c.Check(k.IsOperationalMimir("BurnSynths"), Equals, false)
	// Fee parameters are economic (supermajority), not operational.
	c.Check(k.IsOperationalMimir("MaxAffiliateFeeBasisPoints"), Equals, false)
	c.Check(k.IsOperationalMimir("PreferredAssetOutboundFeeMultiplier"), Equals, false)

	// REVSHARE-<mayaname> is operational from 1.136.0
	c.Check(k.IsOperationalMimir("REVSHARE-foo"), Equals, false)
	k.SetVersion(semver.MustParse("1.136.0"))
	for _, key := range []string{"REVSHARE-foo", "revshare-bar_1", "HaltSigning"} {
		c.Check(k.IsOperationalMimir(key), Equals, true, Commentf("%s", key))
	}
	for _, key := range []string{"REVSHARE", "XREVSHARE-foo", "MaxSynthPerPoolDepth"} {
		c.Check(k.IsOperationalMimir(key), Equals, false, Commentf("%s", key))
	}

	// Before mimir-v2 nothing is operational.
	k.SetVersion(semver.MustParse("1.134.0"))
	c.Check(k.IsOperationalMimir("HaltSigning"), Equals, false)
}

func (s *KeeperMimirSuite) TestIsOperationalMimirSkipSignerCache(c *C) {
	_, k := setupKeeperForTest(c)

	// SkipSignerCache<chain> gates Bifrost's expired signer-cache
	// re-verification path. Every node must observe the same value at the same
	// height, so from 1.136.0 it is operational and settable by node votes.
	skipKeys := []string{"SkipSignerCacheBTC", "SkipSignerCacheETH", "skipsignercacheBTC", "SKIPSIGNERCACHEBTC", "SkipSIGNERcacheArb"}

	k.SetVersion(semver.MustParse("1.136.0"))
	for _, key := range skipKeys {
		c.Check(k.IsOperationalMimir(key), Equals, true, Commentf("%s", key))
	}
	// V135 behaviour is kept at 1.136.0.
	for _, key := range []string{"HaltSigning", "HALTADATRADING", "StreamingSwapPause", "MintSynths", "StopSolvencyCheckETH"} {
		c.Check(k.IsOperationalMimir(key), Equals, true, Commentf("%s", key))
	}
	for _, key := range []string{"ACCEPT_SKIPSIGNERCACHEBTC", "ACCEPT_HALTKUJITRADING", "NodePauseChainBlocks", "PAUSEONSLASHTHRESHOLD", "MaxSynthPerPoolDepth", "BurnSynths"} {
		c.Check(k.IsOperationalMimir(key), Equals, false, Commentf("%s", key))
	}

	// Not operational before 1.136.0.
	k.SetVersion(semver.MustParse("1.135.0"))
	for _, key := range skipKeys {
		c.Check(k.IsOperationalMimir(key), Equals, false, Commentf("%s", key))
	}
}

func (s *KeeperMimirSuite) TestPurgeOperationalNodeMimirsKeepsSymbolic(c *C) {
	ctx, k := setupKeeperForTest(c)
	k.SetVersion(semver.MustParse("1.135.0"))

	voter := GetRandomBech32Addr()
	c.Assert(k.SetNodeMimir(ctx, "HaltSigning", 1, voter), IsNil)
	c.Assert(k.SetNodeMimir(ctx, "ACCEPT_HALTKUJITRADING", 1, voter), IsNil)
	c.Assert(k.SetNodeMimir(ctx, "NodePauseChainBlocks", 720, voter), IsNil)

	k.PurgeOperationalNodeMimirs(ctx)

	nm, err := k.GetNodeMimirs(ctx, "HaltSigning")
	c.Assert(err, IsNil)
	c.Check(nm.Mimirs, HasLen, 0)
	nm, err = k.GetNodeMimirs(ctx, "ACCEPT_HALTKUJITRADING")
	c.Assert(err, IsNil)
	c.Check(nm.Mimirs, HasLen, 1)
	nm, err = k.GetNodeMimirs(ctx, "NodePauseChainBlocks")
	c.Assert(err, IsNil)
	c.Check(nm.Mimirs, HasLen, 1)
}

func (s *KeeperMimirSuite) TestAdminMimirLock(c *C) {
	ctx, k := setupKeeperForTest(c)
	c.Check(k.HasAdminMimirLock(ctx, "HaltTrading"), Equals, false)
	k.SetAdminMimirLock(ctx, "HaltTrading")
	c.Check(k.HasAdminMimirLock(ctx, "HALTTRADING"), Equals, true)
	k.DeleteAdminMimirLock(ctx, "haltTrading")
	c.Check(k.HasAdminMimirLock(ctx, "HaltTrading"), Equals, false)
}

func (s *KeeperMimirSuite) TestDeleteNodeMimir(c *C) {
	ctx, k := setupKeeperForTest(c)
	voter1 := GetRandomBech32Addr()
	voter2 := GetRandomBech32Addr()
	c.Assert(k.SetNodeMimir(ctx, "HaltSigning", 1, voter1), IsNil)
	c.Assert(k.SetNodeMimir(ctx, "HaltSigning", 1, voter2), IsNil)

	c.Assert(k.DeleteNodeMimir(ctx, "haltsigning", voter1), IsNil)
	nm, err := k.GetNodeMimirs(ctx, "HaltSigning")
	c.Assert(err, IsNil)
	c.Check(nm.Mimirs, HasLen, 1)
	c.Check(nm.Has("HALTSIGNING", voter2), Equals, true)

	c.Assert(k.DeleteNodeMimir(ctx, "HaltSigning", voter2), IsNil)
	nm, err = k.GetNodeMimirs(ctx, "HaltSigning")
	c.Assert(err, IsNil)
	c.Check(nm.Mimirs, HasLen, 0)
}
