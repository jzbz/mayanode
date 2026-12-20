package mayachain

import (
	"encoding/json"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	. "gopkg.in/check.v1"
)

type HandlerExInfoTestSuite struct{}

var _ = Suite(&HandlerExInfoTestSuite{})

func (s *HandlerExInfoTestSuite) TestTHORChainExInfoHalt(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(10)
	handler := NewExInfoHandler(mgr)

	haltExInfo := ExInfoHaltChain{
		Halt: true,
	}
	data, _ := json.Marshal(haltExInfo)
	exInfo := NewExInfo(HaltChainExInfoReasonID, 10, common.THORChain, string(data))

	// msgExInfo signed by a non-active node should be rejected
	msgExInfo, err := NewMsgExInfo(exInfo, GetRandomBech32Addr())
	c.Assert(err, IsNil)
	c.Assert(handler.validate(ctx, *msgExInfo), NotNil)
	// active node
	var activeNodes [4]NodeAccount
	for i := range 4 {
		node := GetRandomValidatorNode(NodeActive)
		activeNodes[i] = node
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, node), IsNil)
	}

	// *********** HALT *************
	// msgExInfo signed by active node should be accepted
	msgExInfo.Signer = activeNodes[0].NodeAddress
	c.Assert(handler.validate(ctx, *msgExInfo), IsNil)
	var result *cosmos.Result
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// exinfo voter should have been created
	voter, err := mgr.Keeper().GetHaltChainExInfoVoter(ctx, msgExInfo.ID, msgExInfo.ReasonID, msgExInfo.Chain)
	c.Assert(err, IsNil)
	c.Assert(voter.Empty(), Equals, false)

	// second active node report exinfo , it should be accepted
	msgExInfo.Signer = activeNodes[1].NodeAddress
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// third active node report exinfo , it should be accepted, trading on THORChain should be stopped
	msgExInfo.Signer = activeNodes[2].NodeAddress
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	mimir, err := mgr.Keeper().GetMimir(ctx, "HaltTHORTrading")
	c.Assert(err, IsNil)
	c.Assert(mimir, DeepEquals, int64(10))

	// *********** UNHALT *************
	// process unhalt msgExInfo
	haltExInfo.Halt = false
	data, _ = json.Marshal(haltExInfo)
	exInfo.Data = string(data)
	msgExInfo, err = NewMsgExInfo(exInfo, GetRandomBech32Addr())
	c.Assert(err, IsNil)

	// msgExInfo signed by active node should be accepted
	msgExInfo.Signer = activeNodes[0].NodeAddress
	c.Assert(handler.validate(ctx, *msgExInfo), IsNil)
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// exinfo voter should have been created
	voter, err = mgr.Keeper().GetHaltChainExInfoVoter(ctx, msgExInfo.ID, msgExInfo.ReasonID, msgExInfo.Chain)
	c.Assert(err, IsNil)
	c.Assert(voter.Empty(), Equals, false)

	// second active node report exinfo , it should be accepted
	msgExInfo.Signer = activeNodes[1].NodeAddress
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// third active node report exinfo , it should be accepted, trading on THORChain should be enabled
	msgExInfo.Signer = activeNodes[2].NodeAddress
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	mimir, err = mgr.Keeper().GetMimir(ctx, "HaltTHORTrading")
	c.Assert(err, IsNil)
	c.Assert(mimir, DeepEquals, int64(0))

	// *********** MANUALLY HALTED *************
	// For each of these combinations where the mimir(s) are also set to 1, the exinfo should be ignored
	haltMimirsSet := [][]string{
		{"HaltTHORChain"},
		{"HaltTHORTrading"},
		{"HaltTHORChain", "HaltTHORTrading"},
	}
	for _, haltMimirs := range haltMimirsSet {
		// reset both mimir first
		mgr.Keeper().SetMimir(ctx, "HaltTHORChain", 0)
		mgr.Keeper().SetMimir(ctx, "HaltTHORTrading", 0)

		// HaltTHORChain / HaltTHORTrading == 1 means THORChain has been halted manually - halt msgExInfo should not be able to change HaltTHORTrading
		for _, haltMimir := range haltMimirs {
			mgr.Keeper().SetMimir(ctx, haltMimir, 1)
		}

		// save the current value
		var prevMimir int64
		prevMimir, err = mgr.Keeper().GetMimir(ctx, "HaltTHORTrading")
		c.Assert(err, IsNil)

		// signal unhalt on Thornode
		haltExInfo.Halt = false
		data, _ = json.Marshal(haltExInfo)
		exInfo.Data = string(data)
		msgExInfo, err = NewMsgExInfo(exInfo, GetRandomBech32Addr())
		c.Assert(err, IsNil)

		// msgExInfo signed by active node should be accepted
		msgExInfo.Signer = activeNodes[0].NodeAddress
		c.Assert(handler.validate(ctx, *msgExInfo), IsNil)
		result, err = handler.Run(ctx, msgExInfo)
		c.Assert(err, IsNil)
		c.Assert(result, NotNil)

		// exinfo voter should have been created
		voter, err = mgr.Keeper().GetHaltChainExInfoVoter(ctx, msgExInfo.ID, msgExInfo.ReasonID, msgExInfo.Chain)
		c.Assert(err, IsNil)
		c.Assert(voter.Empty(), Equals, false)

		// second active node report exinfo , it should be accepted
		msgExInfo.Signer = activeNodes[1].NodeAddress
		result, err = handler.Run(ctx, msgExInfo)
		c.Assert(err, IsNil)
		c.Assert(result, NotNil)

		// third active node report exinfo , it should be accepted, but because THORChain has been halted manually, we don't change mimir
		msgExInfo.Signer = activeNodes[2].NodeAddress
		result, err = handler.Run(ctx, msgExInfo)
		c.Assert(err, IsNil)
		c.Assert(result, NotNil)
		mimir, err = mgr.Keeper().GetMimir(ctx, "HaltTHORTrading")
		c.Assert(err, IsNil)
		// mimir should remain 1 as it was manually set
		c.Assert(mimir, DeepEquals, prevMimir)
	}
}

func (s *HandlerExInfoTestSuite) TestAvaxExInfoHalt(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(10)
	handler := NewExInfoHandler(mgr)

	haltExInfo := ExInfoHaltChain{
		Halt: true,
	}
	data, _ := json.Marshal(haltExInfo)
	exInfo := NewExInfo(HaltChainExInfoReasonID, 10, common.AVAXChain, string(data))

	// msgExInfo signed by a none active node should be rejected
	msgExInfo, err := NewMsgExInfo(exInfo, nil)
	c.Assert(err, IsNil)
	c.Assert(handler.validate(ctx, *msgExInfo), NotNil)
	// active node
	var activeNodes [4]NodeAccount
	for i := range 4 {
		node := GetRandomValidatorNode(NodeActive)
		activeNodes[i] = node
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, node), IsNil)
	}

	// *********** HALT *************
	// msgExInfo signed by active node should be accepted
	msgExInfo.Signer = activeNodes[0].NodeAddress
	c.Assert(handler.validate(ctx, *msgExInfo), IsNil)
	result, err := handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// exinfo voter should have been created
	voter, err := mgr.Keeper().GetHaltChainExInfoVoter(ctx, msgExInfo.ID, msgExInfo.ReasonID, msgExInfo.Chain)
	c.Assert(err, IsNil)
	c.Assert(voter.Empty(), Equals, false)

	// second active node report exinfo , it should be accepted
	msgExInfo.Signer = activeNodes[1].NodeAddress
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// third active node report exinfo , it should be accepted, AvaxChainAgg should be stopped
	msgExInfo.Signer = activeNodes[2].NodeAddress
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	mimir, err := mgr.Keeper().GetMimir(ctx, "HaltAvaxChainAgg")
	c.Assert(err, IsNil)
	c.Assert(mimir, DeepEquals, int64(10))

	// *********** UNHALT *************
	// process unhalt msgExInfo
	haltExInfo.Halt = false
	data, _ = json.Marshal(haltExInfo)
	exInfo = NewExInfo(HaltChainExInfoReasonID, 10, common.AVAXChain, string(data))
	msgExInfo, err = NewMsgExInfo(exInfo, nil)
	c.Assert(err, IsNil)

	// msgExInfo signed by active node should be accepted
	msgExInfo.Signer = activeNodes[0].NodeAddress
	c.Assert(handler.validate(ctx, *msgExInfo), IsNil)
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// exinfo voter should have been created
	voter, err = mgr.Keeper().GetHaltChainExInfoVoter(ctx, msgExInfo.ID, msgExInfo.ReasonID, msgExInfo.Chain)
	c.Assert(err, IsNil)
	c.Assert(voter.Empty(), Equals, false)

	// second active node report exinfo , it should be accepted
	msgExInfo.Signer = activeNodes[1].NodeAddress
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// third active node report exinfo , it should be accepted, AvaxChainAgg should be stopped
	msgExInfo.Signer = activeNodes[2].NodeAddress
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	mimir, err = mgr.Keeper().GetMimir(ctx, "HaltAvaxChainAgg")
	c.Assert(err, IsNil)
	c.Assert(mimir, DeepEquals, int64(0))

	// *********** MANUALLY HALTED *************
	// HaltAvaxChainAgg == 1 means AvaxChainAgg has been halted manually - halt msgExInfo should not be able to change that
	mgr.Keeper().SetMimir(ctx, "HaltAvaxChainAgg", 1)
	haltExInfo.Halt = false
	data, _ = json.Marshal(haltExInfo)
	exInfo = NewExInfo(HaltChainExInfoReasonID, 10, common.AVAXChain, string(data))
	msgExInfo, err = NewMsgExInfo(exInfo, nil)
	c.Assert(err, IsNil)

	// msgExInfo signed by active node should be accepted
	msgExInfo.Signer = activeNodes[0].NodeAddress
	c.Assert(handler.validate(ctx, *msgExInfo), IsNil)
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// exinfo voter should have been created
	voter, err = mgr.Keeper().GetHaltChainExInfoVoter(ctx, msgExInfo.ID, msgExInfo.ReasonID, msgExInfo.Chain)
	c.Assert(err, IsNil)
	c.Assert(voter.Empty(), Equals, false)

	// second active node report exinfo , it should be accepted
	msgExInfo.Signer = activeNodes[1].NodeAddress
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// third active node report exinfo , it should be accepted, but because AvaxChainAgg has been halted manually, we don't change mimir
	msgExInfo.Signer = activeNodes[2].NodeAddress
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	mimir, err = mgr.Keeper().GetMimir(ctx, "HaltAvaxChainAgg")
	c.Assert(err, IsNil)
	// mimir should remain 1 as it was manually set
	c.Assert(mimir, DeepEquals, int64(1))
}

func (s *HandlerExInfoTestSuite) TestVlidateExInfo(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(10)
	handler := NewExInfoHandler(mgr)

	// invalid Data
	exInfo := NewExInfo(HaltChainExInfoReasonID, 10, common.THORChain, "this is invalid data")
	msgExInfo, err := NewMsgExInfo(exInfo, GetRandomBech32Addr())
	c.Assert(err, IsNil)
	err = handler.validate(ctx, *msgExInfo)
	c.Assert(err, NotNil)
	_, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, NotNil)
	// invalid InfoId
	haltExInfo := ExInfoHaltChain{
		Halt: true,
	}
	data, _ := json.Marshal(haltExInfo)
	// *********** REJECT INVALID MSG *************
	invalidReasonID := int64(500)
	exInfo = NewExInfo(invalidReasonID, 10, common.THORChain, string(data))
	msgExInfo, err = NewMsgExInfo(exInfo, GetRandomBech32Addr())
	c.Assert(err, IsNil)
	err = handler.validate(ctx, *msgExInfo)
	c.Assert(err, NotNil)
	_, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, NotNil)
	// invalid chain
	exInfo = NewExInfo(invalidReasonID, 10, "InvalidChain_TooLong", string(data))
	msgExInfo, err = NewMsgExInfo(exInfo, GetRandomBech32Addr())
	c.Assert(err, IsNil)
	err = handler.validate(ctx, *msgExInfo)
	c.Assert(err, NotNil)
	_, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, NotNil)
}
