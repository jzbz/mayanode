package mayachain

import (
	"strings"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

type HandlerMimirV135Suite struct{}

var _ = Suite(&HandlerMimirV135Suite{})

func (s *HandlerMimirV135Suite) SetUpSuite(c *C) {
	SetupConfigForTest()
}

func setupMimirV135Nodes(c *C, ctx cosmos.Context, k keeper.Keeper, n int) []NodeAccount {
	FundModule(c, ctx, k, BondName, 100*common.One)
	nodes := make([]NodeAccount, n)
	for i := range nodes {
		na := GetRandomValidatorNode(NodeActive)
		c.Assert(k.SetNodeAccount(ctx, na), IsNil)
		FundAccount(c, ctx, k, na.NodeAddress, 500*common.One)
		nodes[i] = na
	}
	return nodes
}

func (s *HandlerMimirV135Suite) TestAdminOperationalValueWinsOverNodeVotes(c *C) {
	ctx, k := setupKeeperForTest(c)
	handler := NewMimirHandler(NewDummyMgrWithKeeper(k))
	nodes := setupMimirV135Nodes(c, ctx, k, 5)
	k.SetMimir(ctx, constants.OperationalVotesMin.String(), 3)
	admin, err := cosmos.AccAddressFromBech32(ADMINS[0])
	c.Assert(err, IsNil)

	// Admin halts trading.
	_, err = handler.Run(ctx, NewMsgMimir("HaltTrading", 1, admin))
	c.Assert(err, IsNil)
	c.Assert(k.HasAdminMimirLock(ctx, "HaltTrading"), Equals, true)

	// Enough node votes to unhalt do not override the admin halt.
	for _, na := range nodes[:4] {
		_, err = handler.Run(ctx, NewMsgMimir("HaltTrading", 0, na.NodeAddress))
		c.Assert(err, IsNil)
	}
	val, err := k.GetMimir(ctx, "HaltTrading")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(1))

	// Admin delete releases the key back to the nodes.
	_, err = handler.Run(ctx, NewMsgMimir("HaltTrading", -1, admin))
	c.Assert(err, IsNil)
	c.Assert(k.HasAdminMimirLock(ctx, "HaltTrading"), Equals, false)
	val, err = k.GetMimir(ctx, "HaltTrading")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(-1))

	// A node re-vote now applies the standing node plurality.
	_, err = handler.Run(ctx, NewMsgMimir("HaltTrading", 0, nodes[0].NodeAddress))
	c.Assert(err, IsNil)
	val, err = k.GetMimir(ctx, "HaltTrading")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(0))

	// Admin values on economic keys are not locked.
	_, err = handler.Run(ctx, NewMsgMimir("economic-mimir", 5, admin))
	c.Assert(err, IsNil)
	c.Assert(k.HasAdminMimirLock(ctx, "economic-mimir"), Equals, false)
}

func (s *HandlerMimirV135Suite) TestNegativeNodeVoteWithdraws(c *C) {
	ctx, k := setupKeeperForTest(c)
	handler := NewMimirHandler(NewDummyMgrWithKeeper(k))
	nodes := setupMimirV135Nodes(c, ctx, k, 3)

	_, err := handler.Run(ctx, NewMsgMimir("HaltSigning", 1, nodes[0].NodeAddress))
	c.Assert(err, IsNil)
	mimirs, err := k.GetNodeMimirs(ctx, "HaltSigning")
	c.Assert(err, IsNil)
	c.Assert(mimirs.Has("HALTSIGNING", nodes[0].NodeAddress), Equals, true)

	_, err = handler.Run(ctx, NewMsgMimir("HaltSigning", -1, nodes[0].NodeAddress))
	c.Assert(err, IsNil)
	mimirs, err = k.GetNodeMimirs(ctx, "HaltSigning")
	c.Assert(err, IsNil)
	c.Assert(mimirs.Has("HALTSIGNING", nodes[0].NodeAddress), Equals, false)
	c.Assert(mimirs.Mimirs, HasLen, 0)
}

func (s *HandlerMimirV135Suite) TestLongMimirKey(c *C) {
	ctx, k := setupKeeperForTest(c)
	handler := NewMimirHandler(NewDummyMgrWithKeeper(k))
	admin, err := cosmos.AccAddressFromBech32(ADMINS[0])
	c.Assert(err, IsNil)

	// COMPROMISEDVAULT-<75-char pubkey> is 92 chars.
	key := "COMPROMISEDVAULT-" + strings.Repeat("a", 75)
	_, err = handler.Run(ctx, NewMsgMimir(key, 1, admin))
	c.Assert(err, IsNil)
	val, err := k.GetMimir(ctx, key)
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(1))

	_, err = handler.Run(ctx, NewMsgMimir(strings.Repeat("a", 129), 1, admin))
	c.Assert(err, NotNil)
}

func (s *HandlerMimirV135Suite) TestNodeVotedIBCMimirSyncsParams(c *C) {
	ctx, k := setupKeeperForTest(c)
	handler := NewMimirHandler(NewDummyMgrWithKeeper(k))
	nodes := setupMimirV135Nodes(c, ctx, k, 3)
	params := k.GetIBCTransferParams(ctx)
	params.SendEnabled = true
	k.SetIBCTransferParams(ctx, params)

	// IBCSendEnabled is economic: all 3 votes form the supermajority.
	for _, na := range nodes {
		_, err := handler.Run(ctx, NewMsgMimir("IBCSendEnabled", 0, na.NodeAddress))
		c.Assert(err, IsNil)
	}
	val, err := k.GetMimir(ctx, "IBCSendEnabled")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(0))
	c.Assert(k.GetIBCTransferParams(ctx).SendEnabled, Equals, false)
}

func (s *HandlerMimirV135Suite) TestMainnetAdminMimirDenyList(c *C) {
	// Keys live mainnet sets by admin must stay admin-settable.
	for _, key := range []string{
		"ASGARDSIZE", "DESIREDVALIDATORSET", "INCENTIVECURVECONTROL", "MAXTXOUTOFFSET",
		"MINIMUMBONDINRUNE", "MINTXOUTVOLUMETHRESHOLD", "NUMBEROFNEWNODESPERCHURN",
		"STAGEDPOOLCOST", "TXOUTDELAYRATE", "TXOUTDELAYMAX", "RAGNAROK-KUJI-KUJI",
		"RAGNAROK-KUJI-USK", "RAGNAROK-XRD-XRD", "RagnarokWithBondEnabled",
		"FullImpLossProtectionBlocksTimes4", "HaltTrading", "OperationalVotesMin",
	} {
		c.Check(matchesMimirDenyList(mainnetAdminMimirDenyList, key), Equals, false, Commentf("%s", key))
	}
	// Keys only node votes may change.
	for _, key := range []string{
		"BlocksPerYear", "FULLIMPLOSSPROTECTIONBLOCKS", "MinimumNodesForBFT",
		"ObserveSlashPoints", "FailKeysignSlashPoints", "FailKeygenSlashPoints",
	} {
		c.Check(matchesMimirDenyList(mainnetAdminMimirDenyList, key), Equals, true, Commentf("%s", key))
	}
}

// Values set before 1.135 (by admin or by the network) carry no lock; the
// v135 store migration locks them, so node votes after the flip cannot lift them.
func (s *HandlerMimirV135Suite) TestPreFlipHaltLockedByMigration(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	nodes := setupMimirV135Nodes(c, ctx, k, 5)
	k.SetMimir(ctx, constants.OperationalVotesMin.String(), 3)
	handler := NewMimirHandler(mgr)

	// Written the pre-1.135 way: value only, no lock.
	k.SetMimir(ctx, "HaltTrading", 1)
	k.SetMimir(ctx, "HALTSIGNINGBTC", 100)
	k.SetMimir(ctx, "MaxSynthPerPoolDepth", 3500) // economic: not locked
	c.Assert(k.HasAdminMimirLock(ctx, "HaltTrading"), Equals, false)

	migrateStoreV135(ctx, mgr)
	c.Assert(k.HasAdminMimirLock(ctx, "HaltTrading"), Equals, true)
	c.Assert(k.HasAdminMimirLock(ctx, "HALTSIGNINGBTC"), Equals, true)
	c.Assert(k.HasAdminMimirLock(ctx, "MaxSynthPerPoolDepth"), Equals, false)

	for _, key := range []string{"HaltTrading", "HALTSIGNINGBTC"} {
		before, err := k.GetMimir(ctx, key)
		c.Assert(err, IsNil)
		for _, na := range nodes[:4] {
			_, err = handler.Run(ctx, NewMsgMimir(key, 0, na.NodeAddress))
			c.Assert(err, IsNil)
		}
		val, err := k.GetMimir(ctx, key)
		c.Assert(err, IsNil)
		c.Check(val, Equals, before, Commentf("%s", key))
	}
}

// Without the migration lock, the same votes would lift the halt.
func (s *HandlerMimirV135Suite) TestUnlockedHaltLiftedByVotes(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	nodes := setupMimirV135Nodes(c, ctx, k, 5)
	k.SetMimir(ctx, constants.OperationalVotesMin.String(), 3)
	handler := NewMimirHandler(mgr)
	k.SetMimir(ctx, "HaltTrading", 1)
	for _, na := range nodes[:3] {
		_, err := handler.Run(ctx, NewMsgMimir("HaltTrading", 0, na.NodeAddress))
		c.Assert(err, IsNil)
	}
	val, err := k.GetMimir(ctx, "HaltTrading")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(0))
}

// Admin re-sending the value already in force locks it.
func (s *HandlerMimirV135Suite) TestAdminReassertLocks(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	nodes := setupMimirV135Nodes(c, ctx, k, 5)
	k.SetMimir(ctx, constants.OperationalVotesMin.String(), 3)
	handler := NewMimirHandler(mgr)
	admin, err := cosmos.AccAddressFromBech32(ADMINS[0])
	c.Assert(err, IsNil)

	k.SetMimir(ctx, "HaltBTCChain", 1)
	_, err = handler.Run(ctx, NewMsgMimir("HaltBTCChain", 1, admin))
	c.Assert(err, IsNil)
	c.Assert(k.HasAdminMimirLock(ctx, "HaltBTCChain"), Equals, true)
	for _, na := range nodes[:4] {
		_, err = handler.Run(ctx, NewMsgMimir("HaltBTCChain", 0, na.NodeAddress))
		c.Assert(err, IsNil)
	}
	val, err := k.GetMimir(ctx, "HaltBTCChain")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(1))
}

// Keys the network manages itself are not decided by node votes.
func (s *HandlerMimirV135Suite) TestNetworkManagedKeysRejectNodeVotes(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	nodes := setupMimirV135Nodes(c, ctx, k, 3)
	handler := NewMimirHandler(mgr)
	admin, err := cosmos.AccAddressFromBech32(ADMINS[0])
	c.Assert(err, IsNil)

	k.SetMimir(ctx, "SolvencyHaltBTCChain", 50)
	for _, key := range []string{"SolvencyHaltBTCChain", "SOLVENCYHALTETHCHAIN", "StopSolvencyCheckBTC", "NodePauseChainGlobal"} {
		_, err = handler.Run(ctx, NewMsgMimir(key, 0, nodes[0].NodeAddress))
		c.Check(err, ErrorMatches, ".*set by the network.*", Commentf("%s", key))
		mimirs, getErr := k.GetNodeMimirs(ctx, key)
		c.Assert(getErr, IsNil)
		c.Check(mimirs.Mimirs, HasLen, 0, Commentf("%s", key))
	}
	val, err := k.GetMimir(ctx, "SolvencyHaltBTCChain")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(50))

	// Admin keeps control of them.
	_, err = handler.Run(ctx, NewMsgMimir("SolvencyHaltBTCChain", 0, admin))
	c.Assert(err, IsNil)
	val, err = k.GetMimir(ctx, "SolvencyHaltBTCChain")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(0))
}

// The clamp detector's halts are locked from 1.135, so node votes cannot lift them.
func (s *HandlerMimirV135Suite) TestClampHaltLocked(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	nodes := setupMimirV135Nodes(c, ctx, k, 5)
	k.SetMimir(ctx, constants.OperationalVotesMin.String(), 3)
	handler := NewMimirHandler(mgr)
	ctx = ctx.WithBlockHeight(77)

	setHaltMimirIfNotPreserved(ctx, mgr, "HALTSIGNINGBTC")
	c.Assert(k.HasAdminMimirLock(ctx, "HALTSIGNINGBTC"), Equals, true)
	for _, na := range nodes[:4] {
		_, err := handler.Run(ctx, NewMsgMimir("HALTSIGNINGBTC", 0, na.NodeAddress))
		c.Assert(err, IsNil)
	}
	val, err := k.GetMimir(ctx, "HALTSIGNINGBTC")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(77))
}

// Banning node mimir votes on NodePauseChainGlobal leaves the node pause path
// (MsgNodePauseChain, `make pause`) working with its per-node limits.
func (s *HandlerMimirV135Suite) TestNodePauseChainStillWorks(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	nodes := setupMimirV135Nodes(c, ctx, k, 3)
	ctx = ctx.WithBlockHeight(100)

	_, err := NewMimirHandler(mgr).Run(ctx, NewMsgMimir("NodePauseChainGlobal", 10_000, nodes[0].NodeAddress))
	c.Assert(err, ErrorMatches, ".*set by the network.*")

	pauseHandler := NewNodePauseChainHandler(mgr)
	_, err = pauseHandler.Run(ctx, NewMsgNodePauseChain(1, nodes[0].NodeAddress))
	c.Assert(err, IsNil)
	pause, err := k.GetMimir(ctx, "NodePauseChainGlobal")
	c.Assert(err, IsNil)
	blocks := mgr.GetConstants().GetInt64Value(constants.NodePauseChainBlocks)
	c.Assert(pause, Equals, ctx.BlockHeight()+blocks)

	// Another node extends, and a resume shortens it again.
	_, err = pauseHandler.Run(ctx, NewMsgNodePauseChain(1, nodes[1].NodeAddress))
	c.Assert(err, IsNil)
	pause, err = k.GetMimir(ctx, "NodePauseChainGlobal")
	c.Assert(err, IsNil)
	c.Assert(pause, Equals, ctx.BlockHeight()+2*blocks)
	_, err = pauseHandler.Run(ctx, NewMsgNodePauseChain(-1, nodes[2].NodeAddress))
	c.Assert(err, IsNil)
	pause, err = k.GetMimir(ctx, "NodePauseChainGlobal")
	c.Assert(err, IsNil)
	c.Assert(pause, Equals, ctx.BlockHeight()+blocks)

	// The same node cannot pause twice in one churn.
	_, err = pauseHandler.Run(ctx, NewMsgNodePauseChain(1, nodes[0].NodeAddress))
	c.Assert(err, NotNil)
}

// A theft-slash Halt<CHAIN>Chain halt needs admin to lift: node votes alone
// cannot unhalt it, whichever path wrote it.
func (s *HandlerMimirV135Suite) TestTheftSlashHaltNeedsAdmin(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	nodes := setupMimirV135Nodes(c, ctx, k, 5)
	k.SetMimir(ctx, constants.OperationalVotesMin.String(), 3)
	handler := NewMimirHandler(mgr)
	admin, err := cosmos.AccAddressFromBech32(ADMINS[0])
	c.Assert(err, IsNil)
	ctx = ctx.WithBlockHeight(55)

	// Failed theft-slash subsidy path.
	haltChainForFailedSubsidy(ctx, mgr, common.BTCAsset)
	// Outer-context re-apply of a slash halt set in a discarded cache context.
	cacheCtx, _ := ctx.CacheContext()
	k.SetMimir(cacheCtx, "HaltETHChain", ctx.BlockHeight())
	NewObservedTxOutHandler(mgr).preserveSlashHalts(ctx, cacheCtx, common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(1))))

	for _, key := range []string{"HaltBTCChain", "HaltETHChain"} {
		c.Assert(k.HasAdminMimirLock(ctx, key), Equals, true, Commentf("%s", key))
		for _, na := range nodes[:4] {
			_, err = handler.Run(ctx, NewMsgMimir(key, 0, na.NodeAddress))
			c.Assert(err, IsNil)
		}
		val, err := k.GetMimir(ctx, key)
		c.Assert(err, IsNil)
		c.Check(val, Equals, int64(55), Commentf("%s", key))

		// Admin clears it.
		_, err = handler.Run(ctx, NewMsgMimir(key, 0, admin))
		c.Assert(err, IsNil)
		val, err = k.GetMimir(ctx, key)
		c.Assert(err, IsNil)
		c.Check(val, Equals, int64(0), Commentf("%s", key))
	}
	// The stop-funding key is not operational and stays unlocked.
	c.Check(k.HasAdminMimirLock(ctx, mimirStopFundYggdrasil), Equals, false)
}
