package mayachain

import (
	"encoding/json"
	"errors"

	se "github.com/cosmos/cosmos-sdk/types/errors"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
	. "gopkg.in/check.v1"
)

type ExInfoSolvency types.ExInfoSolvency

const SolvencyExInfoReasonID = types.SolvencyExInfoReasonID

func (s *HandlerExInfoTestSuite) TestSolvencyValidate(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(10)
	handler := NewExInfoHandler(mgr)

	solvencyExInfo := ExInfoSolvency{
		PubKey: GetRandomPubKey(),
		Coins: common.NewCoins(
			common.NewCoin(common.ETHAsset, cosmos.NewUint(1024*common.One)),
		),
	}
	data, _ := json.Marshal(solvencyExInfo)
	exInfo := NewExInfo(SolvencyExInfoReasonID, 1024, common.ETHChain, string(data))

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
	// msgSolvency signed by active node should be accepted
	msgExInfo.Signer = activeNodes[0].NodeAddress

	c.Assert(handler.validate(ctx, *msgExInfo), IsNil)
	var result *cosmos.Result
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// exinfo voter should have been created
	var solvencyMsg *types.MsgSolvency
	solvencyMsg, err = NewMsgSolvency(msgExInfo.Chain, solvencyExInfo.PubKey, solvencyExInfo.Coins, msgExInfo.Height, msgExInfo.Signer)
	c.Assert(err, IsNil)
	voter, err := mgr.Keeper().GetSolvencyVoter(ctx, solvencyMsg.Id, solvencyMsg.Chain)
	c.Assert(err, IsNil)
	c.Assert(voter.Empty(), Equals, false)

	asgard := NewVault(1024, ActiveVault, AsgardVault, solvencyExInfo.PubKey, []string{
		common.ETHChain.String(),
		common.BTCChain.String(),
		common.BNBChain.String(),
		common.DASHChain.String(),
	}, nil)
	asgard.AddFunds(common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(1024*common.One))))
	c.Assert(mgr.Keeper().SetVault(ctx, asgard), IsNil)

	// second active node report exinfo , it should be accepted
	// reach consensus , vault is solvent , everything continues
	msgExInfo.Signer = activeNodes[1].NodeAddress
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// third active node report exinfo , it should be accepted
	msgExInfo.Signer = activeNodes[2].NodeAddress
	result, err = handler.Run(ctx, msgExInfo)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// vault suppose to have 1024 ETH, however only 100 left , vault is insolvent , chain should stop
	solvencyExInfo1 := ExInfoSolvency{
		PubKey: asgard.PubKey,
		Coins: common.NewCoins(
			common.NewCoin(common.ETHAsset, cosmos.NewUint(100*common.One)),
		),
	}
	data, _ = json.Marshal(solvencyExInfo1)
	exInfo1 := NewExInfo(SolvencyExInfoReasonID, 1024, common.ETHChain, string(data))
	var msgExInfo1 *MsgExInfo
	msgExInfo1, err = NewMsgExInfo(exInfo1, GetRandomBech32Addr())
	c.Assert(err, IsNil)
	msgExInfo1.Signer = activeNodes[0].NodeAddress
	result, err = handler.Run(ctx, msgExInfo1)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// minority , so the second voter should reach consensus
	msgExInfo1.Signer = activeNodes[1].NodeAddress
	result, err = handler.Run(ctx, msgExInfo1)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	halt, err := mgr.Keeper().GetMimir(ctx, "SolvencyHaltETHChain")
	c.Assert(err, IsNil)
	c.Assert(halt, Equals, ctx.BlockHeight())
	c.Assert(mgr.Keeper().DeleteMimir(ctx, "SolvencyHaltETHChain"), IsNil)

	// vault suppose to have 1024 ETH, however only 1000 left , but there are 20 ETH in the pending outbound queue
	// chain should not stopped
	txOut := NewTxOut(ctx.BlockHeight())
	txOut.TxArray = []TxOutItem{
		{
			Chain:       common.ETHChain,
			ToAddress:   "0x3a196410a0f5facd08fd7880a4b8551cd085c031",
			VaultPubKey: asgard.PubKey,
			Coin:        common.NewCoin(common.ETHAsset, cosmos.NewUint(20*common.One)),
			Memo:        "OUT:693c3337193b1185fb0a36d8b7ec3f612ad57e599fd25e7ad6ec887aae43b291",
			InHash:      "693c3337193b1185fb0a36d8b7ec3f612ad57e599fd25e7ad6ec887aae43b291",
		},
	}
	c.Assert(mgr.Keeper().SetTxOut(ctx, txOut), IsNil)
	ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 100)
	solvencyExInfo2 := ExInfoSolvency{
		PubKey: asgard.PubKey,
		Coins: common.NewCoins(
			common.NewCoin(common.ETHAsset, cosmos.NewUint(1000*common.One)),
		),
	}
	data, _ = json.Marshal(solvencyExInfo2)
	exInfo2 := NewExInfo(SolvencyExInfoReasonID, 1024, common.ETHChain, string(data))
	var msgExInfo2 *MsgExInfo
	msgExInfo2, err = NewMsgExInfo(exInfo2, GetRandomBech32Addr())
	c.Assert(err, IsNil)
	msgExInfo2.Signer = activeNodes[0].NodeAddress
	result, err = handler.Run(ctx, msgExInfo2)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	msgExInfo2.Signer = activeNodes[1].NodeAddress
	result, err = handler.Run(ctx, msgExInfo2)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	halt, err = mgr.Keeper().GetMimir(ctx, "SolvencyHaltETHChain")
	c.Assert(err, IsNil)
	c.Assert(halt, Equals, int64(-1))

	// tampered MsgSolvency should be rejected
	solvencyExInfo2 = ExInfoSolvency{
		PubKey: asgard.PubKey,
		Coins: common.NewCoins(
			common.NewCoin(common.ETHAsset, cosmos.NewUint(1024*common.One)),
		),
	}
	data, _ = json.Marshal(solvencyExInfo2)
	msgExInfo2.Data = string(data)
	result, err = handler.Run(ctx, msgExInfo2)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, se.ErrUnknownRequest), Equals, true)
	c.Assert(result, IsNil)
}
