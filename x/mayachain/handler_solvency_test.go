package mayachain

import (
	"errors"

	se "github.com/cosmos/cosmos-sdk/types/errors"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	. "gopkg.in/check.v1"
)

type HandlerSolvencyTestSuite struct{}

var _ = Suite(&HandlerSolvencyTestSuite{})

func (s *HandlerSolvencyTestSuite) TestValidate(c *C) {
	ctx, mgr := setupManagerForTest(c)

	handler := NewSolvencyHandler(mgr)
	// msgSolvency signed by  none active node should be rejected
	msgSolvency, err := NewMsgSolvency(common.ETHChain,
		GetRandomPubKey(),
		common.NewCoins(
			common.NewCoin(common.ETHAsset, cosmos.NewUint(1024*common.One)),
		),
		1024,
		GetRandomBech32Addr())
	c.Assert(err, IsNil)
	c.Assert(handler.validate(ctx, *msgSolvency), NotNil)
	// active node
	var activeNodes [4]NodeAccount
	for i := 0; i < 4; i++ {
		node := GetRandomValidatorNode(NodeActive)
		activeNodes[i] = node
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, node), IsNil)
	}
	// msgSolvency signed by active node should be accepted
	msgSolvency.Signer = activeNodes[0].NodeAddress

	c.Assert(handler.validate(ctx, *msgSolvency), IsNil)
	result, err := handler.Run(ctx, msgSolvency)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// solvency voter should have been created
	voter, err := mgr.Keeper().GetSolvencyVoter(ctx, msgSolvency.Id, msgSolvency.Chain)
	c.Assert(err, IsNil)
	c.Assert(voter.Empty(), Equals, false)

	asgard := NewVault(1024, ActiveVault, AsgardVault, msgSolvency.PubKey, []string{
		common.ETHChain.String(),
		common.BTCChain.String(),
		common.BNBChain.String(),
		common.DASHChain.String(),
	}, nil)
	asgard.AddFunds(common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(1024*common.One))))
	c.Assert(mgr.Keeper().SetVault(ctx, asgard), IsNil)

	// second active node report solvency , it should be accepted
	// reach consensus , vault is solvent , everything continues
	msgSolvency.Signer = activeNodes[1].NodeAddress
	result, err = handler.Run(ctx, msgSolvency)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// third active node report solvency , it should be accepted
	msgSolvency.Signer = activeNodes[2].NodeAddress
	result, err = handler.Run(ctx, msgSolvency)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// vault suppose to have 1024 ETH, however only 100 left , vault is insolvent , chain should stop
	msgSolvency1, err := NewMsgSolvency(common.ETHChain,
		asgard.PubKey,
		common.NewCoins(
			common.NewCoin(common.ETHAsset, cosmos.NewUint(100*common.One)),
		),
		1024,
		GetRandomBech32Addr())
	c.Assert(err, IsNil)
	msgSolvency1.Signer = activeNodes[0].NodeAddress
	result, err = handler.Run(ctx, msgSolvency1)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	// minority , so the second voter should reach consensus
	msgSolvency1.Signer = activeNodes[1].NodeAddress
	result, err = handler.Run(ctx, msgSolvency1)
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
	msgSolvency2, err := NewMsgSolvency(common.ETHChain,
		asgard.PubKey,
		common.NewCoins(
			common.NewCoin(common.ETHAsset, cosmos.NewUint(1000*common.One)),
		),
		1024,
		GetRandomBech32Addr())

	c.Assert(err, IsNil)
	msgSolvency2.Signer = activeNodes[0].NodeAddress
	result, err = handler.Run(ctx, msgSolvency2)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)

	msgSolvency2.Signer = activeNodes[1].NodeAddress
	result, err = handler.Run(ctx, msgSolvency2)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	halt, err = mgr.Keeper().GetMimir(ctx, "SolvencyHaltETHChain")
	c.Assert(err, IsNil)
	c.Assert(halt, Equals, int64(-1))

	// tampered MsgSolvency should be rejected
	msgSolvency2.Coins = common.NewCoins(
		common.NewCoin(common.ETHAsset, cosmos.NewUint(1024*common.One)),
	)
	result, err = handler.Run(ctx, msgSolvency2)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, se.ErrUnknownRequest), Equals, true)
	c.Assert(result, IsNil)
}

func (s *HandlerSolvencyTestSuite) TestSolventReportRequiresSuperMajorityToUnhalt(c *C) {
	ctx, mgr := setupManagerForTest(c)
	handler := NewSolvencyHandler(mgr)

	activeNodes := make(NodeAccounts, 4)
	for i := range activeNodes {
		activeNodes[i] = GetRandomValidatorNode(NodeActive)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNodes[i]), IsNil)
	}

	vault := NewVault(1024, ActiveVault, AsgardVault, GetRandomPubKey(), []string{common.ETHChain.String()}, nil)
	vault.AddFunds(common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(1024*common.One))))
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)
	mgr.Keeper().SetMimir(ctx, "SolvencyHaltETHChain", 10)

	msg, err := NewMsgSolvency(
		common.ETHChain,
		vault.PubKey,
		vault.Coins,
		1024,
		activeNodes[0].NodeAddress,
	)
	c.Assert(err, IsNil)

	for i := 0; i < 2; i++ {
		msg.Signer = activeNodes[i].NodeAddress
		result, runErr := handler.Run(ctx, msg)
		c.Assert(runErr, IsNil)
		c.Assert(result, NotNil)
	}

	// Two of four is enough to halt, but not enough to clear a prior halt.
	halt, err := mgr.Keeper().GetMimir(ctx, "SolvencyHaltETHChain")
	c.Assert(err, IsNil)
	c.Assert(halt, Equals, int64(10))
	voter, err := mgr.Keeper().GetSolvencyVoter(ctx, msg.Id, msg.Chain)
	c.Assert(err, IsNil)
	c.Assert(voter.HasConsensus(activeNodes), Equals, true)
	c.Assert(voter.HasSuperMajority(activeNodes), Equals, false)
	c.Assert(voter.ConsensusBlockHeight, Equals, int64(0))

	msg.Signer = activeNodes[2].NodeAddress
	result, err := handler.Run(ctx, msg)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	halt, err = mgr.Keeper().GetMimir(ctx, "SolvencyHaltETHChain")
	c.Assert(err, IsNil)
	c.Assert(halt, Equals, int64(0))
}

func (s *HandlerSolvencyTestSuite) TestRejectsSolvencyReportOlderThanLastChainHeight(c *C) {
	ctx, mgr := setupManagerForTest(c)
	handler := NewSolvencyHandler(mgr)

	activeNodes := make(NodeAccounts, 4)
	for i := range activeNodes {
		activeNodes[i] = GetRandomValidatorNode(NodeActive)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNodes[i]), IsNil)
	}

	vault := NewVault(1024, ActiveVault, AsgardVault, GetRandomPubKey(), []string{common.ETHChain.String()}, nil)
	vault.AddFunds(common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(1024*common.One))))
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)
	c.Assert(mgr.Keeper().SetLastChainHeight(ctx, common.ETHChain, 1025), IsNil)

	stale, err := NewMsgSolvency(
		common.ETHChain,
		vault.PubKey,
		common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(100*common.One))),
		1024,
		activeNodes[0].NodeAddress,
	)
	c.Assert(err, IsNil)
	for i := 0; i < 2; i++ {
		stale.Signer = activeNodes[i].NodeAddress
		result, runErr := handler.Run(ctx, stale)
		c.Assert(runErr, IsNil)
		c.Assert(result, NotNil)
	}

	halt, err := mgr.Keeper().GetMimir(ctx, "SolvencyHaltETHChain")
	c.Assert(err, IsNil)
	c.Assert(halt, Equals, int64(-1))
	voter, err := mgr.Keeper().GetSolvencyVoter(ctx, stale.Id, stale.Chain)
	c.Assert(err, IsNil)
	c.Assert(voter.ConsensusBlockHeight, Equals, ctx.BlockHeight())

	// A report exactly at the last observed chain height is still actionable.
	current, err := NewMsgSolvency(
		common.ETHChain,
		vault.PubKey,
		common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(100*common.One))),
		1025,
		activeNodes[0].NodeAddress,
	)
	c.Assert(err, IsNil)
	for i := 0; i < 2; i++ {
		current.Signer = activeNodes[i].NodeAddress
		result, runErr := handler.Run(ctx, current)
		c.Assert(runErr, IsNil)
		c.Assert(result, NotNil)
	}
	halt, err = mgr.Keeper().GetMimir(ctx, "SolvencyHaltETHChain")
	c.Assert(err, IsNil)
	c.Assert(halt, Equals, ctx.BlockHeight())
}

func (s *HandlerSolvencyTestSuite) TestInsolvencyRefreshesHaltHeight(c *C) {
	ctx, mgr := setupManagerForTest(c)
	handler := NewSolvencyHandler(mgr)

	activeNodes := make(NodeAccounts, 4)
	for i := range activeNodes {
		activeNodes[i] = GetRandomValidatorNode(NodeActive)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNodes[i]), IsNil)
	}

	vault := NewVault(1024, ActiveVault, AsgardVault, GetRandomPubKey(), []string{common.ETHChain.String()}, nil)
	vault.AddFunds(common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(1024*common.One))))
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)
	mgr.Keeper().SetMimir(ctx, "SolvencyHaltETHChain", 10)

	insolvent, err := NewMsgSolvency(
		common.ETHChain,
		vault.PubKey,
		common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(100*common.One))),
		1024,
		activeNodes[0].NodeAddress,
	)
	c.Assert(err, IsNil)
	for i := 0; i < 2; i++ {
		insolvent.Signer = activeNodes[i].NodeAddress
		result, runErr := handler.Run(ctx, insolvent)
		c.Assert(runErr, IsNil)
		c.Assert(result, NotNil)
	}

	// Refreshing an old halt records this block's insolvency decision.
	halt, err := mgr.Keeper().GetMimir(ctx, "SolvencyHaltETHChain")
	c.Assert(err, IsNil)
	c.Assert(halt, Equals, ctx.BlockHeight())

	// Even a supermajority solvent voter cannot reverse that decision in the
	// same block; a later block can evaluate a fresh report normally.
	solvent, err := NewMsgSolvency(
		common.ETHChain,
		vault.PubKey,
		vault.Coins,
		1025,
		activeNodes[0].NodeAddress,
	)
	c.Assert(err, IsNil)
	for i := 0; i < 3; i++ {
		solvent.Signer = activeNodes[i].NodeAddress
		result, runErr := handler.Run(ctx, solvent)
		c.Assert(runErr, IsNil)
		c.Assert(result, NotNil)
	}
	halt, err = mgr.Keeper().GetMimir(ctx, "SolvencyHaltETHChain")
	c.Assert(err, IsNil)
	c.Assert(halt, Equals, ctx.BlockHeight())
}
