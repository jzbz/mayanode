package mayachain

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type HandlerTssMultiGroupSuite struct{}

var _ = Suite(&HandlerTssMultiGroupSuite{})

func (s *HandlerTssMultiGroupSuite) SetUpSuite(c *C) {
	SetupConfigForTest()
}

type tssGroup struct {
	members []NodeAccount
	pubKeys common.PubKeys
}

func newTssGroup(c *C, ctx cosmos.Context, mgr Manager, statuses ...NodeStatus) tssGroup {
	var g tssGroup
	for _, status := range statuses {
		na := GetRandomValidatorNode(status)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
		g.members = append(g.members, na)
		g.pubKeys = append(g.pubKeys, na.PubKeySet.Secp256k1)
	}
	return g
}

func nodeStatus(c *C, ctx cosmos.Context, mgr Manager, na NodeAccount) NodeStatus {
	got, err := mgr.Keeper().GetNodeAccount(ctx, na.NodeAddress)
	c.Assert(err, IsNil)
	return got.Status
}

func isJailed(c *C, ctx cosmos.Context, mgr Manager, na NodeAccount) bool {
	j, err := mgr.Keeper().GetNodeAccountJail(ctx, na.NodeAddress)
	c.Assert(err, IsNil)
	return j.ReleaseHeight > ctx.BlockHeight()
}

// setupTwoKeygenChurn builds one churn with two keygen groups. Each group has
// three active members and one ready joiner; group C will fail its keygen while
// group A is still running.
func setupTwoKeygenChurn(c *C) (cosmos.Context, *DummyMgr, tssGroup, tssGroup) {
	ctx, k := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(1023)
	mgr := NewDummyMgrWithKeeper(k)
	groupA := newTssGroup(c, ctx, mgr, NodeActive, NodeActive, NodeActive, NodeReady)
	groupC := newTssGroup(c, ctx, mgr, NodeActive, NodeActive, NodeActive, NodeReady)
	keygenBlock := NewKeygenBlock(ctx.BlockHeight())
	keygenBlock.Keygens = []Keygen{
		{Type: AsgardKeygen, Members: groupA.pubKeys.Strings()},
		{Type: AsgardKeygen, Members: groupC.pubKeys.Strings()},
	}
	k.SetKeygenBlock(ctx, keygenBlock)
	return ctx, mgr, groupA, groupC
}

// failGroup has every member of g except the blamed one vote the same failed
// keygen until it reaches consensus.
func failGroup(c *C, ctx cosmos.Context, handle func(cosmos.Context, MsgTssPool) (*cosmos.Result, error), g tssGroup, blamed NodeAccount) {
	b := Blame{
		FailReason: "keygen timeout",
		BlameNodes: []Node{{Pubkey: blamed.PubKeySet.Secp256k1.String()}},
	}
	for _, na := range g.members {
		if na.NodeAddress.Equals(blamed.NodeAddress) {
			continue
		}
		msg, err := NewMsgTssPoolV2(g.pubKeys.Strings(), common.EmptyPubKey, nil, AsgardKeygen, ctx.BlockHeight(), []Blame{b}, common.Chains{common.BaseAsset().Chain}.Strings(), na.NodeAddress, 1024, common.EmptyPubKey, nil)
		c.Assert(err, IsNil)
		_, err = handle(ctx, *msg)
		c.Assert(err, IsNil)
	}
}

func successMsg(c *C, ctx cosmos.Context, g tssGroup, poolPk, poolPkEddsa common.PubKey, signer NodeAccount) MsgTssPool {
	msg, err := NewMsgTssPoolV2(g.pubKeys.Strings(), poolPk, nil, AsgardKeygen, ctx.BlockHeight(), nil, common.Chains{common.BaseAsset().Chain}.Strings(), signer.NodeAddress, 1024, poolPkEddsa, []byte("backup"))
	c.Assert(err, IsNil)
	return *msg
}

// Before the fix: group C's failed keygen demotes group A's ready joiner too,
// so its MsgTssPool is refused and it is late-jailed by A's success.
func (s *HandlerTssMultiGroupSuite) TestFailedKeygenDemotesOtherGroupsV124(c *C) {
	ctx, mgr, groupA, groupC := setupTwoKeygenChurn(c)
	handler := NewTssHandler(mgr)
	joinerA, joinerC := groupA.members[3], groupC.members[3]

	failGroup(c, ctx, handler.handleV124, groupC, groupC.members[0])
	c.Assert(nodeStatus(c, ctx, mgr, joinerC), Equals, NodeStandby)
	c.Assert(nodeStatus(c, ctx, mgr, joinerA), Equals, NodeStandby)

	// The demoted joiner's vote is refused by the ante handler.
	poolPk, poolPkEddsa := GetRandomPubKey(), GetRandomPubKey()
	err := TssAnteHandler(ctx, mgr.GetVersion(), mgr.Keeper(), successMsg(c, ctx, groupA, poolPk, poolPkEddsa, joinerA))
	c.Assert(err, ErrorMatches, ".*invalid signer status\\(Standby\\).*")

	// Group A's active members reach 2/3 and the joiner is jailed as late.
	for _, na := range groupA.members[:3] {
		_, err = handler.handleV124(ctx, successMsg(c, ctx, groupA, poolPk, poolPkEddsa, na))
		c.Assert(err, IsNil)
	}
	c.Assert(isJailed(c, ctx, mgr, joinerA), Equals, true)
}

// After the fix: only the failed keygen's members are demoted, group A's
// joiner stays ready, can still vote, and is not left jailed.
func (s *HandlerTssMultiGroupSuite) TestFailedKeygenOnlyDemotesItsOwnMembers(c *C) {
	ctx, mgr, groupA, groupC := setupTwoKeygenChurn(c)
	handler := NewTssHandler(mgr)
	joinerA, joinerC := groupA.members[3], groupC.members[3]

	failGroup(c, ctx, handler.handleV135, groupC, groupC.members[0])
	c.Assert(nodeStatus(c, ctx, mgr, joinerC), Equals, NodeStandby)
	c.Assert(nodeStatus(c, ctx, mgr, joinerA), Equals, NodeReady)

	poolPk, poolPkEddsa := GetRandomPubKey(), GetRandomPubKey()
	joinerMsg := successMsg(c, ctx, groupA, poolPk, poolPkEddsa, joinerA)
	err := TssAnteHandler(ctx, mgr.GetVersion(), mgr.Keeper(), joinerMsg)
	if err != nil {
		c.Assert(err, Not(ErrorMatches), ".*invalid signer status.*")
	}

	// Active members reach 2/3 first; the joiner's later vote clears the
	// late-signer jail, as for any slow member.
	for _, na := range groupA.members[:3] {
		_, err = handler.handleV135(ctx, successMsg(c, ctx, groupA, poolPk, poolPkEddsa, na))
		c.Assert(err, IsNil)
	}
	_, err = handler.handleV135(ctx, joinerMsg)
	c.Assert(err, IsNil)
	c.Assert(isJailed(c, ctx, mgr, joinerA), Equals, false)
	c.Assert(nodeStatus(c, ctx, mgr, joinerA), Equals, NodeReady)
}

// A ready member that demotes itself to standby (re-sending its own node keys)
// and withholds its MsgTssPool is still jailed as a late signer once the
// keygen reaches 2/3, and no vault is created without its vote.
func (s *HandlerTssMultiGroupSuite) TestSelfDemotedMemberIsLateJailed(c *C) {
	ctx, mgr, groupA, _ := setupTwoKeygenChurn(c)
	handler := NewTssHandler(mgr)
	joiner := groupA.members[3]

	FundAccount(c, ctx, mgr.Keeper(), joiner.NodeAddress, 100*common.One)
	_, err := NewSetNodeKeysHandler(mgr).Run(ctx, NewMsgSetNodeKeys(joiner.PubKeySet, joiner.ValidatorConsPubKey, joiner.NodeAddress))
	c.Assert(err, IsNil)
	c.Assert(nodeStatus(c, ctx, mgr, joiner), Equals, NodeStandby)

	poolPk, poolPkEddsa := GetRandomPubKey(), GetRandomPubKey()
	for _, na := range groupA.members[:3] {
		_, err = handler.handleV135(ctx, successMsg(c, ctx, groupA, poolPk, poolPkEddsa, na))
		c.Assert(err, IsNil)
	}
	c.Assert(isJailed(c, ctx, mgr, joiner), Equals, true)
	initVaults, err := mgr.Keeper().GetAsgardVaultsByStatus(ctx, InitVault)
	c.Assert(err, IsNil)
	c.Assert(initVaults, HasLen, 0)
}
