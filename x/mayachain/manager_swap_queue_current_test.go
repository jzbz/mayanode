package mayachain

import (
	"fmt"
	"strings"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	types "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type SwapQueueVCURSuite struct{}

var _ = Suite(&SwapQueueVCURSuite{})

func (s SwapQueueVCURSuite) TestGetTodoNum(c *C) {
	queue := newSwapQueueVCUR(keeper.KVStoreDummy{})

	c.Check(queue.getTodoNum(50, 10, 100), Equals, int64(25))     // halves it
	c.Check(queue.getTodoNum(11, 10, 100), Equals, int64(5))      // halves it
	c.Check(queue.getTodoNum(10, 10, 100), Equals, int64(10))     // does all of them
	c.Check(queue.getTodoNum(1, 10, 100), Equals, int64(1))       // does all of them
	c.Check(queue.getTodoNum(0, 10, 100), Equals, int64(0))       // does none
	c.Check(queue.getTodoNum(10000, 10, 100), Equals, int64(100)) // does max 100
	c.Check(queue.getTodoNum(200, 10, 100), Equals, int64(100))   // does max 100
}

func (s SwapQueueVCURSuite) TestScoreMsgs(c *C) {
	ctx, k := setupKeeperForTest(c)
	_, mgr := setupManagerForTest(c)

	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceCacao = cosmos.NewUint(143166 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	c.Assert(k.SetPool(ctx, pool), IsNil)
	pool = NewPool()
	pool.Asset = common.BTCAsset
	pool.BalanceCacao = cosmos.NewUint(73708333 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	c.Assert(k.SetPool(ctx, pool), IsNil)
	pool = NewPool()
	pool.Asset = common.ETHAsset
	pool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolStaged
	c.Assert(k.SetPool(ctx, pool), IsNil)

	queue := newSwapQueueVCUR(k)

	// check that we sort by liquidity ok
	msgs := []*MsgSwap{
		NewMsgSwap(common.Tx{
			ID:    common.TxID("5E1DF027321F1FE37CA19B9ECB11C2B4ABEC0D8322199D335D9CE4C39F85F115"),
			Coins: common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(2*common.One))},
		}, common.BNBAsset, GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
		NewMsgSwap(common.Tx{
			ID:    common.TxID("53C1A22436B385133BDD9157BB365DB7AAC885910D2FA7C9DC3578A04FFD4ADC"),
			Coins: common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(50*common.One))},
		}, common.BaseAsset(), GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
		NewMsgSwap(common.Tx{
			ID:    common.TxID("6A470EB9AFE82981979A5EEEED3296E1E325597794BD5BFB3543A372CAF435E5"),
			Coins: common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(1*common.One))},
		}, common.BNBAsset, GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
		NewMsgSwap(common.Tx{
			ID:    common.TxID("5EE9A7CCC55A3EBAFA0E542388CA1B909B1E3CE96929ED34427B96B7CCE9F8E8"),
			Coins: common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(100*common.One))},
		}, common.BNBAsset, GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
		NewMsgSwap(common.Tx{
			ID:    common.TxID("0FF2A521FB11FFEA4DFE3B7AD4066FF0A33202E652D846F8397EFC447C97A91B"),
			Coins: common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(10*common.One))},
		}, common.BNBAsset, GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),

		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(150*common.One))},
		}, common.BaseAsset(), GetRandomBaseAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),

		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(151*common.One))},
		}, common.BaseAsset(), GetRandomBaseAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),

		// synthetics can be redeemed on unavailable pools, should score
		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.ETHAsset.GetSyntheticAsset(), cosmos.NewUint(3*common.One))},
		}, common.BaseAsset(), GetRandomBaseAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
	}

	swaps := make(swapItems, len(msgs))
	for i, msg := range msgs {
		swaps[i] = swapItem{
			msg:  *msg,
			fee:  cosmos.ZeroUint(),
			slip: cosmos.ZeroUint(),
		}
	}
	swaps, err := queue.scoreMsgs(ctx, swaps, 10_000, mgr)
	c.Assert(err, IsNil)
	swaps = swaps.Sort()
	c.Check(swaps, HasLen, 8)
	c.Check(swaps[0].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(151*common.One)), Equals, true, Commentf("%d", swaps[0].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[1].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(150*common.One)), Equals, true, Commentf("%d", swaps[1].msg.Tx.Coins[0].Amount.Uint64()))
	// 50 BNB is worth more than 100 RUNE
	c.Check(swaps[2].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(50*common.One)), Equals, true, Commentf("%d", swaps[2].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[3].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(3*common.One)), Equals, true, Commentf("%d", swaps[3].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[4].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(100*common.One)), Equals, true, Commentf("%d", swaps[4].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[5].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(10*common.One)), Equals, true, Commentf("%d", swaps[5].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[6].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(2*common.One)), Equals, true, Commentf("%d", swaps[6].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[7].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(1*common.One)), Equals, true, Commentf("%d", swaps[7].msg.Tx.Coins[0].Amount.Uint64()))

	// check that slip is taken into account
	msgs = []*MsgSwap{
		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(2*common.One))},
		}, common.BaseAsset(), GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(50*common.One))},
		}, common.BaseAsset(), GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(1*common.One))},
		}, common.BaseAsset(), GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(100*common.One))},
		}, common.BaseAsset(), GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(10*common.One))},
		}, common.BaseAsset(), GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(2*common.One))},
		}, common.BaseAsset(), GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(50*common.One))},
		}, common.BaseAsset(), GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(1*common.One))},
		}, common.BaseAsset(), GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One))},
		}, common.BaseAsset(), GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(10*common.One))},
		}, common.BaseAsset(), GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),

		NewMsgSwap(common.Tx{
			ID:    GetRandomTxHash(),
			Coins: common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(10*common.One))},
		}, common.BNBAsset, GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
			"", "", nil,
			MarketOrder,
			0, 0,
			GetRandomBech32Addr()),
	}

	swaps = make(swapItems, len(msgs))
	for i, msg := range msgs {
		swaps[i] = swapItem{
			msg:  *msg,
			fee:  cosmos.ZeroUint(),
			slip: cosmos.ZeroUint(),
		}
	}
	swaps, err = queue.scoreMsgs(ctx, swaps, 10_000, mgr)
	c.Assert(err, IsNil)
	swaps = swaps.Sort()
	c.Assert(swaps, HasLen, 11)

	c.Check(swaps[0].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(10*common.One)), Equals, true, Commentf("%d", swaps[0].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[0].msg.Tx.Coins[0].Asset.Equals(common.BTCAsset), Equals, true)

	c.Check(swaps[1].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(100*common.One)), Equals, true, Commentf("%d", swaps[1].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[1].msg.Tx.Coins[0].Asset.Equals(common.BTCAsset), Equals, true)

	c.Check(swaps[2].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(100*common.One)), Equals, true, Commentf("%d", swaps[2].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[2].msg.Tx.Coins[0].Asset.Equals(common.BNBAsset), Equals, true)

	c.Check(swaps[3].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(50*common.One)), Equals, true, Commentf("%d", swaps[3].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[3].msg.Tx.Coins[0].Asset.Equals(common.BTCAsset), Equals, true)

	c.Check(swaps[4].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(50*common.One)), Equals, true, Commentf("%d", swaps[4].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[4].msg.Tx.Coins[0].Asset.Equals(common.BNBAsset), Equals, true)

	c.Check(swaps[5].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(10*common.One)), Equals, true, Commentf("%d", swaps[5].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[5].msg.Tx.Coins[0].Asset.Equals(common.BTCAsset), Equals, true)

	c.Check(swaps[6].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(10*common.One)), Equals, true, Commentf("%d", swaps[6].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[6].msg.Tx.Coins[0].Asset.Equals(common.BNBAsset), Equals, true)

	c.Check(swaps[7].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(2*common.One)), Equals, true, Commentf("%d", swaps[7].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[7].msg.Tx.Coins[0].Asset.Equals(common.BTCAsset), Equals, true)

	c.Check(swaps[8].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(2*common.One)), Equals, true, Commentf("%d", swaps[8].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[8].msg.Tx.Coins[0].Asset.Equals(common.BNBAsset), Equals, true)

	c.Check(swaps[9].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(1*common.One)), Equals, true, Commentf("%d", swaps[9].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[9].msg.Tx.Coins[0].Asset.Equals(common.BTCAsset), Equals, true)

	c.Check(swaps[10].msg.Tx.Coins[0].Amount.Equal(cosmos.NewUint(1*common.One)), Equals, true, Commentf("%d", swaps[10].msg.Tx.Coins[0].Amount.Uint64()))
	c.Check(swaps[10].msg.Tx.Coins[0].Asset.Equals(common.BNBAsset), Equals, true)
}

func (s SwapQueueVCURSuite) TestScoreMsgsStreamingSwap(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()

	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceCacao = cosmos.NewUint(143166 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	c.Assert(k.SetPool(ctx, pool), IsNil)

	queue := newSwapQueueVCUR(k)

	// Helper to score a single swap and return its fee
	scoreSingle := func(msg *MsgSwap) swapItem {
		items := swapItems{
			{msg: *msg, fee: cosmos.ZeroUint(), slip: cosmos.ZeroUint()},
		}
		items, err := queue.scoreMsgs(ctx, items, 10_000, mgr)
		c.Assert(err, IsNil)
		return items[0]
	}

	// --- Case 1: Streaming swap scored by sub-swap size, not full deposit ---
	nonStreamingMsg := NewMsgSwap(common.Tx{
		ID:    common.TxID("5E1DF027321F1FE37CA19B9ECB11C2B4ABEC0D8322199D335D9CE4C39F85F115"),
		Coins: common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(100*common.One))},
	}, common.BNBAsset, GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
		"", "", nil,
		MarketOrder,
		0, 0,
		GetRandomBech32Addr())

	// Streaming 100 CACAO -> BNB with Quantity=10 (effective = 100/10 = 10)
	streamingMsg := NewMsgSwap(common.Tx{
		ID:    common.TxID("53C1A22436B385133BDD9157BB365DB7AAC885910D2FA7C9DC3578A04FFD4ADC"),
		Coins: common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(100*common.One))},
	}, common.BNBAsset, GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
		"", "", nil,
		MarketOrder,
		10, 1, // Quantity=10, Interval=1
		GetRandomBech32Addr())

	nonStreamingItem := scoreSingle(nonStreamingMsg)
	streamingItem := scoreSingle(streamingMsg)

	// Streaming swap fee (effective 10 CACAO) must be less than non-streaming (effective 100 CACAO)
	c.Check(streamingItem.fee.LT(nonStreamingItem.fee), Equals, true,
		Commentf("streaming fee %s should be less than non-streaming fee %s", streamingItem.fee, nonStreamingItem.fee))

	// --- Case 2: Persisted streaming swap with progress ---
	streamingMsg2 := NewMsgSwap(common.Tx{
		ID:    common.TxID("6A470EB9AFE82981979A5EEEED3296E1E325597794BD5BFB3543A372CAF435E5"),
		Coins: common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(100*common.One))},
	}, common.BNBAsset, GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
		"", "", nil,
		MarketOrder,
		10, 1,
		GetRandomBech32Addr())

	// Persist a streaming swap with Count=5 (effective = 100/5 = 20)
	swp := streamingMsg2.GetStreamingSwap()
	swp.Count = 5
	k.SetStreamingSwap(ctx, swp)

	streamingItem2 := scoreSingle(streamingMsg2)

	// Persisted streaming (effective 20) should have lower fee than non-streaming (effective 100)
	c.Check(streamingItem2.fee.LT(nonStreamingItem.fee), Equals, true,
		Commentf("persisted streaming fee %s should be less than non-streaming fee %s", streamingItem2.fee, nonStreamingItem.fee))
	// Persisted streaming (effective 20) should have higher fee than new streaming (effective 10)
	c.Check(streamingItem2.fee.GT(streamingItem.fee), Equals, true,
		Commentf("persisted streaming fee %s should be greater than new streaming fee %s", streamingItem2.fee, streamingItem.fee))

	// --- Case 3: Quantity=1 streaming has same fee as regular swap ---
	streamingMsg3 := NewMsgSwap(common.Tx{
		ID:    common.TxID("5EE9A7CCC55A3EBAFA0E542388CA1B909B1E3CE96929ED34427B96B7CCE9F8E8"),
		Coins: common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(100*common.One))},
	}, common.BNBAsset, GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(),
		"", "", nil,
		MarketOrder,
		1, 1, // Quantity=1 — effective = 100/1 = 100
		GetRandomBech32Addr())

	streamingItem3 := scoreSingle(streamingMsg3)

	// Same effective amount -> same liquidity fee (slip differs due to streaming min BP fee, that's expected)
	c.Check(streamingItem3.fee.Equal(nonStreamingItem.fee), Equals, true,
		Commentf("Quantity=1 streaming fee %s should equal non-streaming fee %s", streamingItem3.fee, nonStreamingItem.fee))
}

func (s SwapQueueVCURSuite) TestStreamingSwapSelection(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	queue := newSwapQueueVCUR(k)

	bnbAddr := GetRandomBNBAddress()
	txID := GetRandomTxHash()
	tx := common.NewTx(
		txID,
		bnbAddr,
		bnbAddr,
		common.NewCoins(common.NewCoin(common.BaseAsset(), cosmos.NewUint(common.One*100))),
		BNBGasFeeSingleton,
		"",
	)

	// happy path
	msg := NewMsgSwap(tx, common.BNBAsset.GetSyntheticAsset(), GetRandomBaseAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 10, 20, GetRandomBech32Addr())
	c.Assert(k.SetSwapQueueItem(ctx, *msg, 0), IsNil)

	// no saved streaming swap, should swap now
	items, err := queue.FetchQueue(ctx, mgr)
	c.Assert(err, IsNil)
	c.Check(items, HasLen, 1)

	// save streaming swap data, should have same result
	swp := msg.GetStreamingSwap()
	k.SetStreamingSwap(ctx, swp)
	items, err = queue.FetchQueue(ctx, mgr)
	c.Assert(err, IsNil)
	c.Check(items, HasLen, 1)

	// last height is this block, no result
	swp.LastHeight = ctx.BlockHeight()
	k.SetStreamingSwap(ctx, swp)
	items, err = queue.FetchQueue(ctx, mgr)
	c.Assert(err, IsNil)
	c.Check(items, HasLen, 0)

	// last height is halfway there
	ctx = ctx.WithBlockHeight(ctx.BlockHeight() + (int64(swp.Interval) / 2))
	items, err = queue.FetchQueue(ctx, mgr)
	c.Assert(err, IsNil)
	c.Check(items, HasLen, 0)

	// last height is interval blocks ago
	ctx = ctx.WithBlockHeight(swp.LastHeight + int64(swp.Interval))
	items, err = queue.FetchQueue(ctx, mgr)
	c.Assert(err, IsNil)
	c.Check(items, HasLen, 1)
}

// Case B: streaming completes with remainder (Deposit > In), triggers partial-refund event
func (s SwapQueueVCURSuite) TestStreamingRefundCases(c *C) {
	tcs := []struct {
		name    string
		prep    func(cosmos.Context, keeper.Keeper, *MsgSwap) StreamingSwap
		partial bool
	}{
		{
			name: "Case A: first sub-swap fails (no In/Out), triggers immediate refund event - expect a refund to be emitted immediately (first attempt fails, no In/Out)",
			prep: func(ctx cosmos.Context, k keeper.Keeper, msg *MsgSwap) StreamingSwap {
				return msg.GetStreamingSwap()
			},
			partial: false,
		},
		{
			name: "Case B: streaming completes with remainder (Deposit > In), triggers partial-refund event",
			prep: func(ctx cosmos.Context, k keeper.Keeper, msg *MsgSwap) StreamingSwap {
				// Prepare streaming state so that next EndBlock completes the stream with a remainder
				swp := msg.GetStreamingSwap()
				swp.Quantity = 2
				swp.Count = 1 // next increment -> done
				swp.Interval = 1
				swp.LastHeight = ctx.BlockHeight() - 1
				swp.Deposit = cosmos.NewUint(100 * common.One)
				swp.In = cosmos.NewUint(60 * common.One)  // only part swapped
				swp.Out = cosmos.NewUint(10 * common.One) // arbitrary non-zero
				k.SetStreamingSwap(ctx, swp)
				return swp
			},
			partial: true,
		},
	}
	for _, tc := range tcs {
		c.Logf("name:%s", tc.name)
		ctx, mgr := setupManagerForTest(c)
		k := mgr.Keeper()
		queue := newSwapQueueVCUR(k)

		src := common.BTCAsset.GetTradeAsset()
		dst := common.ETHAsset.GetTradeAsset()
		from := GetRandomBaseAddress()
		txid := GetRandomTxHash()
		tx := common.NewTx(
			txid,
			from,
			from,
			common.NewCoins(common.NewCoin(src, cosmos.NewUint(100*common.One))),
			common.Gas{},
			fmt.Sprintf("=:%s:%s", dst, from),
		)
		// Ensure source/target L1 pools exist so price-limit validation can be hit during swap
		p := NewPool()
		p.Asset = common.BTCAsset
		p.BalanceCacao = cosmos.NewUint(100_000 * common.One)
		p.BalanceAsset = cosmos.NewUint(1_000 * common.One)
		c.Assert(k.SetPool(ctx, p), IsNil)
		p = NewPool()
		p.Asset = common.ETHAsset
		p.BalanceCacao = cosmos.NewUint(100_000 * common.One)
		p.BalanceAsset = cosmos.NewUint(1_000 * common.One)
		c.Assert(k.SetPool(ctx, p), IsNil)

		// Deposit trade asset
		dummyTx := common.Tx{ID: "test"}
		asset := src.GetLayer1Asset()
		acc, err := from.AccAddress()
		c.Assert(err, IsNil)
		msgTADeposit := NewMsgTradeAccountDeposit(asset, cosmos.NewUint(500), acc, acc, dummyTx)
		h := NewTradeAccountDepositHandler(mgr)
		_, err = h.Run(ctx, msgTADeposit)
		c.Assert(err, IsNil)

		// Streaming swap with quantity=2 interval=1 will attempt first sub-swap now;
		// set an out-of-reach TradeTarget so the emit is < price limit
		tradeTarget := cosmos.NewUint(1_000_000_000_000)
		msg := NewMsgSwap(tx, dst, GetRandomBaseAddress(), tradeTarget, common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 2, 1, GetRandomBech32Addr())
		c.Assert(k.SetSwapQueueItem(ctx, *msg, 0), IsNil)

		// Prepare streaming swap params for the specific test case
		swp := tc.prep(ctx, k, msg)

		// voter := GetRandomObservedTxVoter()
		// height := int64(1024)
		// txOut := NewTxOut(height)
		// txHash := GetRandomTxHash()
		// observedTx := GetRandomObservedTx()

		// txVoter := NewObservedTxVoter(txHash, []ObservedTx{
		// 	observedTx,
		// })
		// txVoter.FinalisedHeight = 1024
		// txVoter.Add(observedTx, nas[0].NodeAddress)
		// txVoter.Tx = txVoter.Txs[0]
		// k.SetObservedTxInVoter(ctx, txVoter)

		voter := GetRandomObservedTxVoter()
		voter.TxID = swp.TxID
		k.SetObservedTxInVoter(ctx, voter)

		// Run queue to completion
		err = queue.EndBlock(ctx, mgr)
		c.Assert(err, IsNil)

		// Assert a refund event for this tx id exists
		events := ctx.EventManager().Events()
		found := false
		for _, e := range events {
			if e.Type == types.RefundEventType {
				for _, attr := range e.Attributes {
					if string(attr.Key) == "id" && string(attr.Value) == txid.String() {
						found = true
						break
					}
				}
			}
		}
		c.Assert(found, Equals, true, Commentf("partial refund event not found for %s", txid.String()))

		// Assert voter refund metadata matches the remainder and last error
		voter, err = k.GetObservedTxInVoter(ctx, txid)
		c.Assert(err, IsNil)
		c.Assert(voter.StreamingRefund, NotNil)
		c.Assert(voter.StreamingRefund.Height > 0, Equals, true)
		c.Assert(voter.StreamingRefund.Amount, NotNil)
		c.Assert(voter.StreamingRefund.Amount.IsZero(), Equals, false)
		c.Assert(voter.StreamingRefund.Partial, Equals, tc.partial)
		if tc.partial {
			// partial refund
			c.Assert(voter.StreamingRefund.Amount.LT(tx.Coins[0].Amount), Equals, true)
		} else {
			// full refund
			c.Assert(voter.StreamingRefund.Amount.Equal(tx.Coins[0].Amount), Equals, true)
		}
		c.Assert(strings.Contains(voter.StreamingRefund.Reason, "less than price limit"), Equals, true)
	}
}

func (s SwapQueueVCURSuite) TestConversionCreditsActualDeliveryAfterOwnerChangeAndExpiry(c *C) {
	for _, spelling := range []string{"FEW", "MAYASWAP.FI", strings.Repeat("a", 31)} {
		ctx, mgr, name := setupCollectorSwapExecution(c)
		k := mgr.Keeper()
		name.Name = spelling
		msg := collectorConversionForTest(mgr, name)
		name.Owner = GetRandomBech32Addr()
		name.ExpireBlockHeight = ctx.BlockHeight() - 1
		k.SetMAYAName(ctx, name)
		beforePool, err := k.GetPool(ctx, common.BTCAsset)
		c.Assert(err, IsNil)
		beforeAsgard := k.GetRuneBalanceOfModule(ctx, AsgardName)
		beforeReserve := k.GetRuneBalanceOfModule(ctx, ReserveName)
		c.Assert(k.SetSwapQueueItem(ctx, *msg, 1), IsNil)
		c.Assert(newSwapQueueVCUR(k).EndBlock(ctx, mgr), IsNil)
		c.Assert(k.HasSwapQueueItem(ctx, msg.Tx.ID, 1), Equals, false)
		collector, err := k.GetAffiliateCollector(ctx, name.Name)
		c.Assert(err, IsNil)
		c.Assert(collector.CacaoAmount.IsZero(), Equals, false)
		c.Assert(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Equal(collector.CacaoAmount), Equals, true)
		fee := k.GetRuneBalanceOfModule(ctx, ReserveName).Sub(beforeReserve)
		// MAYA intentionally charges no native outbound fee.
		c.Assert(fee.IsZero(), Equals, true)
		afterPool, err := k.GetPool(ctx, common.BTCAsset)
		c.Assert(err, IsNil)
		grossOutput := beforePool.BalanceCacao.Sub(afterPool.BalanceCacao)
		c.Assert(collector.CacaoAmount.Equal(grossOutput.Sub(fee)), Equals, true)
		c.Assert(beforeAsgard.Sub(k.GetRuneBalanceOfModule(ctx, AsgardName)).Equal(collector.CacaoAmount.Add(fee)), Equals, true)
		c.Assert(k.GetBalance(ctx, name.Owner).AmountOf(common.BaseNative.Native()).IsZero(), Equals, true)
		c.Assert(newSwapQueueVCUR(k).EndBlock(ctx, mgr), IsNil)
		assertNamedAffiliateBalance(c, ctx, k, name.Name, collector.CacaoAmount.Uint64())
	}
}

func (s SwapQueueVCURSuite) TestFailedPayoutRestoresExpiredNameAndRetries(c *C) {
	ctx, mgr, name := setupCollectorSwapExecution(c)
	k := mgr.Keeper()
	amount := cosmos.NewUint(100 * common.One)
	collector := fundNamedCollector(c, ctx, k, name.Name, amount.Uint64())
	other := name
	other.Name = "other"
	k.SetMAYAName(ctx, other)
	fundNamedCollector(c, ctx, k, other.Name, 123)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	queued := affiliateIntegrationQueuedSwaps(c, ctx, k)
	c.Assert(queued, HasLen, 1)
	name.Owner = GetRandomBech32Addr()
	name.ExpireBlockHeight = ctx.BlockHeight() - 1
	k.SetMAYAName(ctx, name)
	k.SetMimir(ctx, "HaltTrading", 1)
	fault := &collectorSwapFailKeeper{Keeper: k, failTransfer: true}
	mgr.K = fault
	c.Assert(newSwapQueueVCUR(fault).EndBlock(ctx, mgr), IsNil)
	c.Assert(k.HasSwapQueueItem(ctx, queued[0].Tx.ID, 1), Equals, true)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, cosmos.ZeroUint().Uint64())
	assertNamedAffiliateBalance(c, ctx, k, other.Name, cosmos.NewUint(123).Uint64())
	fault.failTransfer = false
	c.Assert(newSwapQueueVCUR(fault).EndBlock(ctx, mgr), IsNil)
	c.Assert(k.HasSwapQueueItem(ctx, queued[0].Tx.ID, 1), Equals, false)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, amount.Uint64())
	assertNamedAffiliateBalance(c, ctx, k, other.Name, cosmos.NewUint(123).Uint64())
	c.Assert(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Equal(amount.AddUint64(123)), Equals, true)
	c.Assert(newSwapQueueVCUR(fault).EndBlock(ctx, mgr), IsNil)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, amount.Uint64())
}

func (s SwapQueueVCURSuite) TestPreferredPayoutExecutesOnce(c *C) {
	ctx, mgr, name := setupCollectorSwapExecution(c)
	k := mgr.Keeper()
	collector := fundNamedCollector(c, ctx, k, name.Name, 100*common.One)
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	queued := affiliateIntegrationQueuedSwaps(c, ctx, k)
	c.Assert(queued, HasLen, 1)
	c.Assert(newSwapQueueVCUR(k).EndBlock(ctx, mgr), IsNil)
	c.Assert(k.HasSwapQueueItem(ctx, queued[0].Tx.ID, 1), Equals, false)
	voter, err := k.GetObservedTxInVoter(ctx, queued[0].Tx.ID)
	c.Assert(err, IsNil)
	c.Assert(voter.Actions, HasLen, 1)
	c.Assert(voter.Actions[0].ToAddress.Equals(name.GetAlias(common.BTCChain)), Equals, true)
	c.Assert(voter.Actions[0].Coin.Amount.IsZero(), Equals, false)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, cosmos.ZeroUint().Uint64())
	c.Assert(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).IsZero(), Equals, true)
	c.Assert(newSwapQueueVCUR(k).EndBlock(ctx, mgr), IsNil)
	after, err := k.GetObservedTxInVoter(ctx, queued[0].Tx.ID)
	c.Assert(err, IsNil)
	c.Assert(after.Actions, DeepEquals, voter.Actions)
}

func (s SwapQueueVCURSuite) TestPreferredPayoutBelowFeeRestoresWholeInput(c *C) {
	ctx, mgr, name := setupCollectorSwapExecution(c)
	k := mgr.Keeper()
	amount := cosmos.NewUint(1000)
	collector := fundNamedCollector(c, ctx, k, name.Name, amount.Uint64())
	c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
	queued := affiliateIntegrationQueuedSwaps(c, ctx, k)
	c.Assert(queued, HasLen, 1)
	beforePool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Assert(newSwapQueueVCUR(k).EndBlock(ctx, mgr), IsNil)
	c.Assert(k.HasSwapQueueItem(ctx, queued[0].Tx.ID, 1), Equals, false)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, amount.Uint64())
	c.Assert(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Equal(amount), Equals, true)
	afterPool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Assert(afterPool, DeepEquals, beforePool)
}
