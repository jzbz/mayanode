package mayachain

import (
	. "gopkg.in/check.v1"
)

var _ = Suite(&HandlerNodePauseChainSuite{})

type HandlerNodePauseChainSuite struct{}

func (s *HandlerNodePauseChainSuite) TestValidate(c *C) {
	ctx, k := setupKeeperForTest(c)

	node := GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, node), IsNil)

	handler := NewNodePauseChainHandler(NewDummyMgrWithKeeper(k))
	// happy path
	msg := NewMsgNodePauseChain(300, node.NodeAddress)
	err := handler.validate(ctx, *msg)
	c.Assert(err, IsNil)

	// invalid msg
	msg = &MsgNodePauseChain{}
	err = handler.validate(ctx, *msg)
	c.Assert(err, NotNil)
}

func (s *HandlerNodePauseChainSuite) TestHandle(c *C) {
	ctx, k := setupKeeperForTest(c)

	node := GetRandomValidatorNode(NodeActive)
	node2 := GetRandomValidatorNode(NodeActive)
	node3 := GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, node), IsNil)
	c.Assert(k.SetNodeAccount(ctx, node2), IsNil)
	c.Assert(k.SetNodeAccount(ctx, node3), IsNil)

	handler := NewNodePauseChainHandler(NewDummyMgrWithKeeper(k))

	// happy path
	msg := NewMsgNodePauseChain(300, node.NodeAddress)
	err := handler.handle(ctx, *msg)
	c.Assert(err, IsNil)
	pause, err := k.GetMimir(ctx, "NodePauseChainGlobal")
	c.Assert(err, IsNil)
	c.Check(pause, Equals, int64(738))

	msg = NewMsgNodePauseChain(1, node2.NodeAddress)
	err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)
	pause, err = k.GetMimir(ctx, "NodePauseChainGlobal")
	c.Assert(err, IsNil)
	c.Check(pause, Equals, int64(1458))

	msg = NewMsgNodePauseChain(-1, node3.NodeAddress)
	err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)
	pause, err = k.GetMimir(ctx, "NodePauseChainGlobal")
	c.Assert(err, IsNil)
	c.Check(pause, Equals, int64(738))

	msg = NewMsgNodePauseChain(1, node2.NodeAddress)
	err = handler.handle(ctx, *msg)
	c.Assert(err, NotNil)
	pause, err = k.GetMimir(ctx, "NodePauseChainGlobal")
	c.Assert(err, IsNil)
	c.Check(pause, Equals, int64(738))
}

func (s *HandlerNodePauseChainSuite) TestHandleV134ChurnBlock(c *C) {
	ctx, k := setupKeeperForTest(c)
	handler := NewNodePauseChainHandler(NewDummyMgrWithKeeper(k))

	node := GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, node), IsNil)

	// the vault rotated in the previous block
	vault := GetRandomVault()
	vault.Status = ActiveVault
	vault.StatusSince = ctx.BlockHeight() - 1
	c.Assert(k.SetVault(ctx, vault), IsNil)
	c.Assert(handler.handleV134(ctx, *NewMsgNodePauseChain(1, node.NodeAddress)), IsNil)
	c.Check(k.GetNodePauseChain(ctx, node.NodeAddress), Equals, ctx.BlockHeight())

	// a pause/resume in the churn block itself is rejected, so it never
	// stores a height equal to the churn height
	ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 100)
	vault.StatusSince = ctx.BlockHeight()
	c.Assert(k.SetVault(ctx, vault), IsNil)
	node2 := GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, node2), IsNil)
	c.Assert(handler.handleV134(ctx, *NewMsgNodePauseChain(1, node2.NodeAddress)), NotNil)
	c.Check(k.GetNodePauseChain(ctx, node2.NodeAddress), Equals, int64(-1))

	// next block of the new epoch: both nodes may act once
	ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1)
	c.Assert(handler.handleV134(ctx, *NewMsgNodePauseChain(1, node.NodeAddress)), IsNil)
	c.Assert(handler.handleV134(ctx, *NewMsgNodePauseChain(1, node2.NodeAddress)), IsNil)
	c.Assert(handler.handleV134(ctx, *NewMsgNodePauseChain(1, node.NodeAddress)), NotNil)
}

func (s *HandlerNodePauseChainSuite) TestHandleV134PausedBeforeChurnInSameBlock(c *C) {
	ctx, k := setupKeeperForTest(c)
	handler := NewNodePauseChainHandler(NewDummyMgrWithKeeper(k))

	node := GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, node), IsNil)

	// pause lands in block H before the final keygen tx: still the old epoch
	vault := GetRandomVault()
	vault.Status = ActiveVault
	vault.StatusSince = ctx.BlockHeight() - 500
	c.Assert(k.SetVault(ctx, vault), IsNil)
	c.Assert(handler.handleV134(ctx, *NewMsgNodePauseChain(1, node.NodeAddress)), IsNil)

	// the keygen later in block H rotates the vault: the node must be able to
	// pause/resume again in the new epoch
	vault.StatusSince = ctx.BlockHeight()
	c.Assert(k.SetVault(ctx, vault), IsNil)
	ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1)
	c.Assert(handler.handleV134(ctx, *NewMsgNodePauseChain(-1, node.NodeAddress)), IsNil)
}

func (s *HandlerNodePauseChainSuite) TestHandleV134NoActiveVaults(c *C) {
	ctx, k := setupKeeperForTest(c)
	handler := NewNodePauseChainHandler(NewDummyMgrWithKeeper(k))

	node := GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, node), IsNil)

	// no active vault: lastChurn is -1 and an unset node height is also -1,
	// so a node that never paused/resumed is not blocked (V87 and V134)
	c.Check(k.GetNodePauseChain(ctx, node.NodeAddress), Equals, int64(-1))
	c.Assert(handler.handleV134(ctx, *NewMsgNodePauseChain(1, node.NodeAddress)), IsNil)
	c.Assert(handler.handleV134(ctx, *NewMsgNodePauseChain(1, node.NodeAddress)), NotNil)
}
