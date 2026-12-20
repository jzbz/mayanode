package keeperv1

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	. "gopkg.in/check.v1"
)

type KeeperHaltSuite struct{}

var _ = Suite(&KeeperHaltSuite{})

func (s *KeeperHaltSuite) TestIsTradingHalt(c *C) {
	ctx, k := setupKeeperForTest(c)
	txID := GetRandomTxHash()
	tx := common.NewTx(txID, GetRandomBTCAddress(), GetRandomBTCAddress(), common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(100))), common.Gas{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100)),
	}, "swap:BNB.BNB:"+GetRandomBNBAddress().String())
	m := &MsgSwap{Tx: tx, TargetAsset: common.BNBAsset}

	txAddLiquidity := common.NewTx(txID, GetRandomBTCAddress(), GetRandomBTCAddress(), common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(100))), common.Gas{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100)),
	}, "add:BTC.BTC:"+GetRandomBaseAddress().String())
	mAddExternal := &MsgAddLiquidity{Tx: txAddLiquidity, Asset: common.BTCAsset}

	txAddRUNE := common.NewTx(txID, GetRandomBaseAddress(), GetRandomBaseAddress(), common.NewCoins(common.NewCoin(common.BaseNative, cosmos.NewUint(100))), common.Gas{
		common.NewCoin(common.BaseNative, cosmos.NewUint(100)),
	}, "add:BTC.BTC:"+GetRandomBTCAddress().String())
	mAddRUNE := &MsgAddLiquidity{Tx: txAddRUNE, Asset: common.BTCAsset}

	k.SetMAYAName(ctx, MAYAName{
		Name:              "testtest",
		ExpireBlockHeight: ctx.BlockHeight() + 1024,
		Owner:             GetRandomBech32Addr(),
		PreferredAsset:    common.BNBAsset,
		Aliases: []MAYANameAlias{
			{
				Chain:   common.BNBChain,
				Address: GetRandomBNBAddress(),
			},
		},
	})
	txWithThorname := common.NewTx(txID, GetRandomBTCAddress(), GetRandomBTCAddress(), common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(100))), common.Gas{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100)),
	}, "swap:BNB.BNB:testtest")
	mWithThorname := &MsgSwap{Tx: txWithThorname, TargetAsset: common.BNBAsset}

	txSynth := common.NewTx(txID, GetRandomBaseAddress(), GetRandomBaseAddress(),
		common.NewCoins(common.NewCoin(common.BNBAsset.GetSyntheticAsset(), cosmos.NewUint(100))),
		common.Gas{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))},
		"swap:ETH.ETH:"+GetRandomBaseAddress().String())
	mRedeemSynth := &MsgSwap{Tx: txSynth, TargetAsset: common.BNBAsset}

	c.Assert(k.IsTradingHalt(ctx, m), Equals, false)
	c.Assert(k.IsTradingHalt(ctx, mAddExternal), Equals, false)
	c.Assert(k.IsTradingHalt(ctx, mAddRUNE), Equals, false)
	c.Assert(k.IsTradingHalt(ctx, mWithThorname), Equals, false)
	c.Assert(k.IsTradingHalt(ctx, mRedeemSynth), Equals, false)

	k.SetMimir(ctx, "HaltTrading", 1)
	c.Assert(k.IsTradingHalt(ctx, m), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mAddExternal), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mAddRUNE), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mWithThorname), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mRedeemSynth), Equals, true)
	c.Assert(k.DeleteMimir(ctx, "HaltTrading"), IsNil)

	k.SetMimir(ctx, "HaltBNBTrading", 1)
	c.Assert(k.IsTradingHalt(ctx, m), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mAddExternal), Equals, false)
	c.Assert(k.IsTradingHalt(ctx, mAddRUNE), Equals, false)
	c.Assert(k.IsTradingHalt(ctx, mWithThorname), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mRedeemSynth), Equals, true)
	c.Assert(k.DeleteMimir(ctx, "HaltBNBTrading"), IsNil)

	k.SetMimir(ctx, "HaltBTCTrading", 1)
	c.Assert(k.IsTradingHalt(ctx, m), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mAddExternal), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mAddRUNE), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mWithThorname), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mRedeemSynth), Equals, false)
	c.Assert(k.DeleteMimir(ctx, "HaltBTCTrading"), IsNil)

	k.SetMimir(ctx, "SolvencyHaltBTCChain", 1)
	c.Assert(k.IsTradingHalt(ctx, m), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mAddExternal), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mAddRUNE), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mWithThorname), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mRedeemSynth), Equals, false)
	c.Assert(k.DeleteMimir(ctx, "SolvencyHaltBTCChain"), IsNil)

	// Test per-pool halt trading
	k.SetMimir(ctx, "HaltTrading-BTC-BTC", 1)
	c.Assert(k.IsTradingHalt(ctx, m), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mAddExternal), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mAddRUNE), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mWithThorname), Equals, true)
	c.Assert(k.IsTradingHalt(ctx, mRedeemSynth), Equals, false)
	c.Assert(k.DeleteMimir(ctx, "HaltTrading-BTC-BTC"), IsNil)
}

func (s *KeeperHaltSuite) TestPausedLP(c *C) {
	ctx, k := setupKeeperForTest(c)

	c.Check(k.IsLPPaused(ctx, common.BNBChain), Equals, false)
	c.Check(k.IsLPPaused(ctx, common.BTCChain), Equals, false)

	k.SetMimir(ctx, "PauseLPBTC", 1)
	c.Check(k.IsLPPaused(ctx, common.BTCChain), Equals, true)

	k.SetMimir(ctx, "PauseLP", 1)
	c.Check(k.IsLPPaused(ctx, common.BNBChain), Equals, true)
}
