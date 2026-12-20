package mayachain

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	se "github.com/cosmos/cosmos-sdk/types/errors"
	tmtypes "github.com/tendermint/tendermint/types"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type HandlerDepositSuite struct{}

var _ = Suite(&HandlerDepositSuite{})

func (s *HandlerDepositSuite) TestValidate(c *C) {
	ctx, k := setupKeeperForTest(c)

	addr := GetRandomBech32Addr()

	coins := common.Coins{
		common.NewCoin(common.BaseNative, cosmos.NewUint(200*common.One)),
	}
	msg := NewMsgDeposit(coins, fmt.Sprintf("ADD:BNB.BNB:%s", GetRandomBaseAddress()), addr)

	handler := NewDepositHandler(NewDummyMgrWithKeeper(k))
	err := handler.validate(ctx, *msg)
	c.Assert(err, IsNil)

	// invalid msg
	msg = &MsgDeposit{}
	err = handler.validate(ctx, *msg)
	c.Assert(err, NotNil)
}

func (s *HandlerDepositSuite) TestHandle(c *C) {
	ctx, k := setupKeeperForTest(c)
	activeNode := GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, activeNode), IsNil)
	dummyMgr := NewDummyMgrWithKeeper(k)
	handler := NewDepositHandler(dummyMgr)

	addr := GetRandomBech32Addr()

	coins := common.Coins{
		common.NewCoin(common.BaseNative, cosmos.NewUint(200*common.One)),
	}

	funds, err := common.NewCoin(common.BaseNative, cosmos.NewUint(300*common.One)).Native()
	c.Assert(err, IsNil)
	err = k.AddCoins(ctx, addr, cosmos.NewCoins(funds))
	c.Assert(err, IsNil)
	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	pool.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, pool), IsNil)
	msg := NewMsgDeposit(coins, "ADD:BNB.BNB", addr)

	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)
	// ensure observe tx had been saved
	hash := tmtypes.Tx(ctx.TxBytes()).Hash()
	txID, err := common.NewTxID(fmt.Sprintf("%X", hash))
	c.Assert(err, IsNil)
	voter, err := k.GetObservedTxInVoter(ctx, txID)
	c.Assert(err, IsNil)
	c.Assert(voter.Tx.IsEmpty(), Equals, false)
	c.Assert(voter.Tx.Status, Equals, types.Status_done)
}

type HandlerDepositTestHelper struct {
	keeper.Keeper
}

func NewHandlerDepositTestHelper(k keeper.Keeper) *HandlerDepositTestHelper {
	return &HandlerDepositTestHelper{
		Keeper: k,
	}
}

func (s *HandlerDepositSuite) TestDifferentValidation(c *C) {
	acctAddr := GetRandomBech32Addr()
	testCases := []struct {
		name            string
		messageProvider func(c *C, ctx cosmos.Context, helper *HandlerDepositTestHelper) cosmos.Msg
		validator       func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerDepositTestHelper, name string)
	}{
		{
			name: "invalid message should result an error",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerDepositTestHelper) cosmos.Msg {
				return NewMsgNetworkFee(ctx.BlockHeight(), common.BNBChain, 1, bnbSingleTxFee.Uint64(), GetRandomBech32Addr())
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerDepositTestHelper, name string) {
				c.Check(err, NotNil, Commentf(name))
				c.Check(result, IsNil, Commentf(name))
				c.Check(errors.Is(err, errInvalidMessage), Equals, true, Commentf(name))
			},
		},
		{
			name: "coin is not on BASEChain should result in an error",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerDepositTestHelper) cosmos.Msg {
				return NewMsgDeposit(common.Coins{
					common.NewCoin(common.BNBAsset, cosmos.NewUint(100)),
				}, "hello", GetRandomBech32Addr())
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerDepositTestHelper, name string) {
				c.Check(err, NotNil, Commentf(name))
				c.Check(result, IsNil, Commentf(name))
			},
		},
		{
			name: "Insufficient funds should result in an error",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerDepositTestHelper) cosmos.Msg {
				return NewMsgDeposit(common.Coins{
					common.NewCoin(common.BaseNative, cosmos.NewUint(100)),
				}, "hello", GetRandomBech32Addr())
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerDepositTestHelper, name string) {
				c.Check(err, NotNil, Commentf(name))
				c.Check(result, IsNil, Commentf(name))
				c.Check(errors.Is(err, se.ErrInsufficientFunds), Equals, true, Commentf(name))
			},
		},
		{
			name: "invalid memo should refund",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerDepositTestHelper) cosmos.Msg {
				FundAccount(c, ctx, helper.Keeper, acctAddr, 100*common.One)
				vault := NewVault(ctx.BlockHeight(), ActiveVault, AsgardVault, GetRandomPubKey(), common.Chains{common.BNBChain, common.BASEChain}.Strings(), []ChainContract{})
				c.Check(helper.Keeper.SetVault(ctx, vault), IsNil)
				return NewMsgDeposit(common.Coins{
					common.NewCoin(common.BaseNative, cosmos.NewUint(2*common.One)),
				}, "hello", acctAddr)
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerDepositTestHelper, name string) {
				c.Check(err, IsNil, Commentf(name))
				c.Check(result, NotNil, Commentf(name))
				coins := common.NewCoin(common.BaseNative, cosmos.NewUint(68*common.One))
				coin, err := coins.Native()
				c.Check(err, IsNil)
				hasCoin := helper.Keeper.HasCoins(ctx, acctAddr, cosmos.NewCoins().Add(coin))
				c.Check(hasCoin, Equals, true)
			},
		},
	}
	for _, tc := range testCases {
		ctx, mgr := setupManagerForTest(c)
		helper := NewHandlerDepositTestHelper(mgr.Keeper())
		mgr.K = helper
		handler := NewDepositHandler(mgr)
		msg := tc.messageProvider(c, ctx, helper)
		result, err := handler.Run(ctx, msg)
		tc.validator(c, ctx, result, err, helper, tc.name)
	}
}

func (s *HandlerDepositSuite) TestAddSwap(c *C) {
	SetupConfigForTest()
	ctx, mgr := setupManagerForTest(c)
	handler := NewDepositHandler(mgr)
	affAddr := GetRandomBaseAddress()
	tx := common.NewTx(
		GetRandomTxHash(),
		GetRandomBaseAddress(),
		GetRandomBaseAddress(),
		common.Coins{common.NewCoin(common.BaseNative, cosmos.NewUint(common.One))},
		common.Gas{
			{Asset: common.BNBAsset, Amount: cosmos.NewUint(37500)},
		},
		fmt.Sprintf("=:BTC.BTC:%s", GetRandomBTCAddress().String()),
	)
	// no affiliate fee
	msg := NewMsgSwap(tx, common.BTCAsset, GetRandomBTCAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())

	handler.addSwap(ctx, *msg)
	swap, err := mgr.Keeper().GetSwapQueueItem(ctx, tx.ID, 0)
	c.Assert(err, IsNil)
	c.Assert(swap.String(), Equals, msg.String())

	tx.Memo = fmt.Sprintf("=:BTC.BTC:%s::%s:20000", GetRandomBTCAddress().String(), affAddr.String())

	// affiliate fee, with more than 10K as basis points
	msg1 := NewMsgSwap(tx, common.BTCAsset, GetRandomBTCAddress(), cosmos.ZeroUint(), GetRandomBaseAddress(), cosmos.NewUint(20000), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())

	// Check balance before swap
	affiliateFeeAddr, err := msg1.GetAffiliateAddress().AccAddress()
	c.Assert(err, IsNil)
	acct := mgr.Keeper().GetBalance(ctx, affiliateFeeAddr)
	c.Assert(acct.AmountOf(common.BaseNative.Native()).String(), Equals, "0")

	handler.addSwap(ctx, *msg1)
	swap, err = mgr.Keeper().GetSwapQueueItem(ctx, tx.ID, 0)
	c.Assert(err, IsNil)
	c.Assert(swap.Tx.Coins[0].Amount.IsZero(), Equals, false)
	// Check balance after swap, should be the same
	c.Assert(acct.AmountOf(common.BaseNative.Native()).String(), Equals, "0")

	// affiliate fee not taken on deposit
	tx.Memo = fmt.Sprintf("=:BTC.BTC:%s::%s:1000", GetRandomBTCAddress().String(), affAddr.String())
	tx.Coins[0].Amount = cosmos.NewUint(common.One)
	msg2 := NewMsgSwap(tx, common.BTCAsset, GetRandomBTCAddress(), cosmos.ZeroUint(), GetRandomBaseAddress(), cosmos.NewUint(1000), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	handler.addSwap(ctx, *msg2)
	swap, err = mgr.Keeper().GetSwapQueueItem(ctx, tx.ID, 0)
	c.Assert(err, IsNil)
	c.Assert(swap.Tx.Coins[0].Amount.IsZero(), Equals, false)
	c.Assert(swap.Tx.Coins[0].Amount.String(), Equals, cosmos.NewUint(common.One).String())

	affiliateFeeAddr2, err := msg2.GetAffiliateAddress().AccAddress()
	c.Assert(err, IsNil)
	acct2 := mgr.Keeper().GetBalance(ctx, affiliateFeeAddr2)
	c.Assert(acct2.AmountOf(common.BaseNative.Native()).String(), Equals, strconv.FormatInt(0, 10))

	// NONE CACAO , synth asset should be handled correctly

	synthAsset, err := common.NewAsset("BTC/BTC")
	c.Assert(err, IsNil)
	tx1 := common.NewTx(
		GetRandomTxHash(),
		GetRandomBaseAddress(),
		GetRandomBaseAddress(),
		common.Coins{common.NewCoin(synthAsset, cosmos.NewUint(common.One))},
		common.Gas{
			{Asset: common.BaseNative, Amount: cosmos.NewUint(200000)},
		},
		tx.Memo,
	)

	c.Assert(mgr.Keeper().MintToModule(ctx, ModuleName, tx1.Coins[0]), IsNil)
	c.Assert(mgr.Keeper().SendFromModuleToModule(ctx, ModuleName, AsgardName, tx1.Coins), IsNil)
	msg3 := NewMsgSwap(tx1, common.BTCAsset, GetRandomBTCAddress(), cosmos.ZeroUint(), GetRandomBaseAddress(), cosmos.NewUint(1000), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	handler.addSwap(ctx, *msg3)
	swap, err = mgr.Keeper().GetSwapQueueItem(ctx, tx1.ID, 0)
	c.Assert(err, IsNil)
	c.Assert(swap.Tx.Coins[0].Amount.IsZero(), Equals, false)
	c.Assert(swap.Tx.Coins[0].Amount.String(), Equals, cosmos.NewUint(common.One).String())

	// affiliate fee not taken on deposit
	affiliateFeeAddr3, err := msg3.GetAffiliateAddress().AccAddress()
	c.Assert(err, IsNil)
	acct3 := mgr.Keeper().GetBalance(ctx, affiliateFeeAddr3)
	c.Assert(acct3.AmountOf(synthAsset.Native()).String(), Equals, strconv.FormatInt(0, 10))
}

func (s *HandlerDepositSuite) TestTargetModule(c *C) {
	fee := common.NewCoin(common.BaseAsset(), cosmos.NewUint(20_00000000))
	gasFee := common.NewCoin(common.BaseAsset(), cosmos.NewUint(17_80000000)) // 89% of 20 CACAO (v1.127.0+ // zoly/tc/GasRate-in-gas_rate_units)
	mayaFee := common.NewCoin(common.BaseAsset(), cosmos.NewUint(2_00000000))
	acctAddr := GetRandomBech32Addr()
	mayaAcctAddr := GetRandomBech32Addr()
	testCases := []struct {
		name            string
		moduleName      string
		messageProvider func(c *C, ctx cosmos.Context) *MsgDeposit
		validator       func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, name string, balDelta cosmos.Uint)
	}{
		{
			name:       "85 percent of gas coins should go to reserve",
			moduleName: ReserveName,
			messageProvider: func(c *C, ctx cosmos.Context) *MsgDeposit {
				addr := GetRandomBaseAddress()
				coin := common.NewCoin(common.BaseAsset(), cosmos.NewUint(2000_00000000))
				return NewMsgDeposit(common.Coins{coin}, "name:test:MAYA:"+addr.String(), acctAddr)
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, name string, balDelta cosmos.Uint) {
				c.Check(err, IsNil, Commentf(name))
				c.Assert(cosmos.NewUint(2000_00000000).Add(gasFee.Amount).String(), Equals, balDelta.String(), Commentf(name))
			},
		},
		{
			name:       "10 percent of gas coins should go to maya fund",
			moduleName: MayaFund,
			messageProvider: func(c *C, ctx cosmos.Context) *MsgDeposit {
				addr := GetRandomBaseAddress()
				coin := common.NewCoin(common.BaseAsset(), cosmos.NewUint(2000_00000000))
				return NewMsgDeposit(common.Coins{coin}, "name:test:MAYA:"+addr.String(), mayaAcctAddr)
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, name string, balDelta cosmos.Uint) {
				c.Check(err, IsNil, Commentf(name))
				c.Assert(mayaFee.Amount.String(), Equals, balDelta.String(), Commentf(name))
			},
		},
	}
	for _, tc := range testCases {
		ctx, mgr := setupManagerForTest(c)
		handler := NewDepositHandler(mgr)
		msg := tc.messageProvider(c, ctx)
		totalCoins := common.NewCoins(msg.Coins[0])
		totalCoins = totalCoins.Add(fee)
		c.Assert(mgr.Keeper().MintToModule(ctx, ModuleName, totalCoins[0]), IsNil)
		c.Assert(mgr.Keeper().SendFromModuleToAccount(ctx, ModuleName, msg.Signer, totalCoins), IsNil)
		balBefore := mgr.Keeper().GetRuneBalanceOfModule(ctx, tc.moduleName)
		result, err := handler.Run(ctx, msg)
		balAfter := mgr.Keeper().GetRuneBalanceOfModule(ctx, tc.moduleName)
		balDelta := balAfter.Sub(balBefore)
		tc.validator(c, ctx, result, err, tc.name, balDelta)
	}
}

func (s *MultipleAffiliatesSuite) TestMultipleAffiliatesNoMayaAliasOrOwner(c *C) {
	s.errLogs.showLogs = true
	// investigating this:
	// =:e:0xf8856124ea157D6f26472E38224ee6744aD13AF3:720740882/5/40:_/ts:5/50

	addr := GetRandomBaseAddress()
	owner, _ := addr.AccAddress()
	mn := NewMAYAName("_", 50,
		[]MAYANameAlias{
			// no maya alias
			{
				Chain:   common.ETHChain,
				Address: "0x2d4f72825c5908b6fca5a624f1b412b6e1d79bb4",
			},
		},
		common.ETHAsset,
		owner,
		EmptyBps,
		nil,
	)
	s.mgr.Keeper().SetMAYAName(s.ctx, mn)

	addr = GetRandomBaseAddress()
	owner, _ = addr.AccAddress()
	mn = NewMAYAName("ts", 50,
		[]MAYANameAlias{
			{
				Chain:   common.BASEChain,
				Address: addr,
			},
			{
				Chain:   common.ETHChain,
				Address: "0x546e7b1f4b4df6cdb19fbddff325133ebfe04ba7",
			},
		},
		common.USDCAsset,
		owner,
		EmptyBps,
		nil,
	)
	s.mgr.Keeper().SetMAYAName(s.ctx, mn)

	memo := "=:e:0xf8856124ea157D6f26472E38224ee6744aD13AF3:720740882/5/40:_/ts:5/50"
	var err error
	var swaps swapItems

	swapAmt := cosmos.NewUint(100000 * common.One) // swap 10 cacao
	coins := common.Coins{common.NewCoin(common.BaseNative, swapAmt)}
	msg := NewMsgDeposit(coins, memo, s.signer)
	c.Assert(s.handleDeposit(msg), IsNil)
	// verify swap queue
	swaps, err = s.fetchQueue()
	c.Assert(err, IsNil)
	c.Assert(swaps, HasLen, 1) // main swap
	c.Assert(s.queue.EndBlock(s.ctx, s.mgr), IsNil)
	swaps, err = s.fetchQueue()
	c.Assert(err, IsNil)
	c.Assert(swaps, HasLen, 2) // two affiliate swaps
	c.Assert(s.queue.EndBlock(s.ctx, s.mgr), IsNil)
	s.clear()

	gasFee, err := s.mgr.gasMgr.GetAssetOutboundFee(s.ctx, common.BTCAsset, false)
	c.Assert(err, IsNil)
	s.tx.Gas = common.Gas{common.NewCoin(common.BTCAsset, gasFee)}
	s.tx.FromAddress = GetRandomBTCAddress()
	s.tx.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(21000000))}
	s.tx.Memo = memo
	// process the tx
	c.Assert(s.processTx(), IsNil)
	// verify swap queue
	swaps, err = s.fetchQueue()
	c.Assert(err, IsNil)
	c.Assert(swaps, HasLen, 1) // main swap
	c.Assert(s.queue.EndBlock(s.ctx, s.mgr), IsNil)
	swaps, err = s.fetchQueue()
	c.Assert(err, IsNil)
	c.Assert(swaps, HasLen, 2) // two affiliate swaps
	c.Assert(s.queue.EndBlock(s.ctx, s.mgr), IsNil)
	s.clear()

	mn = NewMAYAName("_2", 50,
		[]MAYANameAlias{
			// no maya alias
			{
				Chain:   common.ETHChain,
				Address: "0x2d4f72825c5908b6fca5a624f1b412b6e1d79bb4",
			},
		},
		common.ETHAsset,
		// no owner
		nil,
		EmptyBps,
		nil,
	)
	s.mgr.Keeper().SetMAYAName(s.ctx, mn)

	memo = "=:e:0xf8856124ea157D6f26472E38224ee6744aD13AF3:720740882/5/40:_2/ts:5/50"

	msg = NewMsgDeposit(coins, memo, s.signer)
	c.Assert(s.handleDeposit(msg), IsNil)
	// verify swap queue
	swaps, err = s.fetchQueue()
	c.Assert(err, IsNil)
	c.Assert(swaps, HasLen, 1) // main swap
	c.Assert(s.queue.EndBlock(s.ctx, s.mgr), IsNil)
	swaps, err = s.fetchQueue()
	c.Assert(err, IsNil)
	c.Assert(swaps, HasLen, 2) // two affiliate swaps
	c.Assert(s.queue.EndBlock(s.ctx, s.mgr), IsNil)
	s.clear()

	s.tx.Memo = memo
	// process the tx
	c.Assert(s.processTx(), IsNil)
	// verify swap queue
	swaps, err = s.fetchQueue()
	c.Assert(err, IsNil)
	c.Assert(swaps, HasLen, 1) // main swap
	c.Assert(s.queue.EndBlock(s.ctx, s.mgr), IsNil)
	swaps, err = s.fetchQueue()
	c.Assert(err, IsNil)
	c.Assert(swaps, HasLen, 2) // two affiliate swaps
	s.clear()
}

func (s *MultipleAffiliatesSuite) TestNativeAssetGasDeposit(c *C) {
	signer := GetRandomBech32Addr()
	funds := common.NewCoin(common.MayaNative, cosmos.NewUint(3000_000*10000))
	FundAccountWith(c, s.ctx, s.mgr.Keeper(), signer, funds)

	pool := NewPool()
	pool.Asset = common.MayaNative
	// maya:cacao = 1:200
	pool.BalanceAsset = cosmos.NewUint(5000 * common.One)          //     5,000 maya
	pool.BalanceCacao = cosmos.NewUint(1000000 * 100 * common.One) // 1,000,000 cacao - 8+2 decimals
	pool.Decimals = 4                                              // maya has 4 decimals
	pool.Status = PoolAvailable
	err := s.mgr.Keeper().SetPool(s.ctx, pool)
	c.Assert(err, IsNil)

	poolRune := NewPool()
	poolRune.Asset = common.RUNEAsset
	poolRune.BalanceCacao = cosmos.NewUint(10000 * common.One)
	// keep asset depth tiny so the native gas request would consume >0.1% of the pool
	poolRune.BalanceAsset = cosmos.NewUint(1000 * common.One)
	poolRune.LPUnits = cosmos.NewUint(10000 * common.One)
	c.Assert(s.mgr.Keeper().SetPool(s.ctx, poolRune), IsNil)

	var nativeFeeInRune cosmos.Uint
	// THOR.RUNE pool is too shallow for using for native gas so there is an error log
	nativeFeeInRune, err = calculateNativeAssetGas(s.ctx, s.mgr, common.RUNEAsset)
	c.Assert(err, NotNil)
	c.Assert(nativeFeeInRune, EqualUint, 0)
	c.Assert(strings.Contains(err.Error(), "native gas request 200400802 THOR.RUNE exceeds 0.1% of pool asset depth"), Equals, true)
	s.errLogs.Clear()

	// calculate the native asset gas fee for maya
	var nativeFeeInMaya cosmos.Uint
	nativeFeeInMaya, err = calculateNativeAssetGas(s.ctx, s.mgr, pool.Asset)
	c.Assert(err, IsNil)

	//
	// Test native asset gas MsgDeposit (swap maya -> cacao)
	//
	coins := common.Coins{common.NewCoin(common.MayaNative, cosmos.NewUint(150000))} // 15 maya
	msg := NewMsgDeposit(coins, fmt.Sprintf("=:c:%s", GetRandomBaseAddress()), signer)
	c.Assert(s.handleDeposit(msg), IsNil)

	//
	// -- Change the pool ratio and verify, gas was recalculated
	//
	// change the maya:cacao pool ratio from 1:200 to 1:100
	pool.BalanceAsset = cosmos.NewUint(10000 * common.One)         //    10,000 maya - 4 decimals
	pool.BalanceCacao = cosmos.NewUint(1000000 * 100 * common.One) // 1,000,000 cacao - 8+2 decimals
	err = s.mgr.Keeper().SetPool(s.ctx, pool)
	c.Assert(err, IsNil)
	// recalculate the native asset gas fee for maya
	err = s.mgr.NetworkMgr().EndBlock(s.ctx, s.mgr)
	c.Assert(err, IsNil)
	var newNativeFeeInMaya cosmos.Uint
	newNativeFeeInMaya, err = calculateNativeAssetGas(s.ctx, s.mgr, pool.Asset)
	c.Assert(err, IsNil)
	// gas should be now ~double of the previous gas due to the pool ratio change
	c.Check(newNativeFeeInMaya, EqualTo10Percent, nativeFeeInMaya.MulUint64(2))

	//
	// -- If pool is not available, native asset gas swaps & sends should be disabled
	//
	pool.Status = PoolStaged
	err = s.mgr.Keeper().SetPool(s.ctx, pool)
	c.Assert(err, IsNil)
	// recalculate the native asset gas fee for maya - should set zero==disabled for maya
	newNativeFeeInMaya, err = calculateNativeAssetGas(s.ctx, s.mgr, pool.Asset)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "pool MAYA.MAYA cannot provide native gas (unavailable or empty)"), Equals, true)
	c.Assert(newNativeFeeInMaya, EqualUint, 0)
	// try MsgDeposit - should fail as pool is staged
	err = s.handleDeposit(msg)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "insufficient funds to pay gas"), Equals, true)
	// cleanup
	s.mockTxOutStore.tois = nil
	s.clear()

	//
	// -- Test spam protection
	//
	pool.Status = PoolAvailable
	err = s.mgr.Keeper().SetPool(s.ctx, pool)
	c.Assert(err, IsNil)
	// fund account with 1.5 x of the gas fee in MAYA
	nativeFeeInMaya, err = calculateNativeAssetGas(s.ctx, s.mgr, common.MayaNative)
	c.Assert(err, IsNil)
	signer = GetRandomBech32Addr()
	funds = common.NewCoin(common.MayaNative, nativeFeeInMaya.MulUint64(3).QuoUint64(2)) // 1.5 x
	FundAccountWith(c, s.ctx, s.mgr.Keeper(), signer, funds)
	// try MsgSend the 1 smallest unit of MAYA - should work
	coins = common.Coins{common.NewCoin(common.MayaNative, cosmos.NewUint(1))}
	msg = NewMsgDeposit(coins, fmt.Sprintf("=:c:%s", GetRandomBaseAddress()), signer)
	err = s.handleDeposit(msg)
	c.Assert(err, IsNil)
	fromMayaBalance := cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, signer).AmountOf(common.MayaNative.Native()).BigInt())
	// 0 < fromMayaBalance < nativeFeeInMaya
	c.Assert(!fromMayaBalance.IsZero() && fromMayaBalance.LT(nativeFeeInMaya), Equals, true)
	// the transaction will revert due to insufficient Maya for gas
	// the entire Maya balance will be deducted
	msg = NewMsgDeposit(coins, fmt.Sprintf("=:c:%s", GetRandomBaseAddress()), signer)
	err = s.handleDeposit(msg)
	c.Assert(err, NotNil)
	fromMayaBalance = cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, signer).AmountOf(common.MayaNative.Native()).BigInt())
	c.Assert(strings.Contains(err.Error(), "insufficient funds"), Equals, true)
	c.Assert(fromMayaBalance.IsZero(), Equals, true) // the entire Maya balance was deducted
	// try once more - expect no change
	msg = NewMsgDeposit(coins, fmt.Sprintf("=:c:%s", GetRandomBaseAddress()), signer)
	err = s.handleDeposit(msg)
	c.Assert(err, NotNil)
	fromMayaBalance = cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, signer).AmountOf(common.MayaNative.Native()).BigInt())
	c.Assert(strings.Contains(err.Error(), "insufficient funds"), Equals, true)
	c.Assert(fromMayaBalance.IsZero(), Equals, true) // no change
	// cleanup
	s.mockTxOutStore.tois = nil
	s.clear()
}

func (s *MultipleAffiliatesSuite) TestTradeAssetNativeGasDeposit(c *C) {
	asset := common.BTCAsset
	tasset := asset.GetTradeAsset()

	fox := GetRandomBaseAddress()
	dogBtc := GetRandomBTCAddress()
	foxBtc := GetRandomBTCAddress()
	foxAcc, err := fox.AccAddress()
	c.Assert(err, IsNil)

	// Prepare Trade account
	// deposit btc 0.1 BTC
	amt := cosmos.NewUint(10000000)
	gasFee, err := s.mgr.gasMgr.GetAssetOutboundFee(s.ctx, asset, false)
	c.Assert(err, IsNil)
	s.tx.Gas = common.Gas{common.NewCoin(asset, gasFee)}
	s.tx.FromAddress = foxBtc
	s.tx.ToAddress = dogBtc
	s.tx.Coins = common.Coins{common.NewCoin(asset, amt)}
	s.tx.Memo = fmt.Sprintf("trade+:%s", fox)
	c.Assert(s.processTx(), IsNil)

	// verify Trade account balance
	tu := s.getTradeUnit(tasset, c)
	c.Assert(tu.Asset, Equals, tasset.String())
	c.Assert(tu.Units, EqualUint, amt)
	c.Assert(tu.Depth, EqualUint, amt)
	ta := s.getTradeAccount(fox, c)
	c.Assert(ta, HasLen, 1)
	c.Assert(ta[0].Asset, Equals, tasset.String())
	c.Assert(ta[0].Units, EqualUint, amt)
	c.Assert(ta[0].Owner, Equals, fox.String())

	// Verify fox has 0 cacao
	acct := s.mgr.Keeper().GetBalance(s.ctx, foxAcc)
	c.Assert(acct.AmountOf("cacao").String(), Equals, "0")

	// Test trade asset native gas MsgDeposit (swap BTC~BTC -> cacao)
	nativeFeeInBtc, err := calculateNativeAssetGas(s.ctx, s.mgr, tasset.GetLayer1Asset())
	c.Assert(err, IsNil)
	swapAmt := cosmos.NewUint(1000000) // 0.01 BTC
	coins := common.Coins{common.NewCoin(tasset, swapAmt)}
	msg := NewMsgDeposit(coins, fmt.Sprintf("=:c:%s", GetRandomBaseAddress()), foxAcc)
	c.Assert(s.handleDeposit(msg), IsNil)
	c.Assert(s.queueEndBlock(), IsNil)
	// Verify the swap succeeded
	c.Assert(s.mockTxOutStore.tois, HasLen, 1)
	s.mockTxOutStore.tois = nil

	// Verify trade unit and trade account unit amount
	// Should be the equal to the initial amount less the swapped amount and gas
	amt = amt.Sub(swapAmt).Sub(nativeFeeInBtc)
	tu = s.getTradeUnit(tasset, c)
	c.Assert(tu.Asset, Equals, tasset.String())
	c.Assert(tu.Units, EqualUint, amt)
	c.Assert(tu.Depth, EqualUint, amt)
	ta = s.getTradeAccount(fox, c)
	c.Assert(ta, HasLen, 1)
	c.Assert(ta[0].Asset, Equals, tasset.String())
	c.Assert(ta[0].Units, EqualUint, amt)
	c.Assert(ta[0].Owner, Equals, fox.String())

	// cleanup
	s.mockTxOutStore.tois = nil
	s.clear()

	//
	// -- Test spam protection - trade asset
	//
	// swap out all btc from trade account and leave only 1.5 x of the gas fee in btc
	swapOutAmt := amt.Sub(nativeFeeInBtc.MulUint64(3).QuoUint64(2)) // amt - 1.5 x gas
	coins = common.Coins{common.NewCoin(tasset, swapOutAmt)}
	msg = NewMsgDeposit(coins, fmt.Sprintf("=:c:%s", GetRandomBaseAddress()), foxAcc)
	c.Assert(s.handleDeposit(msg), IsNil)
	c.Assert(s.queueEndBlock(), IsNil)
	ta = s.getTradeAccount(fox, c)
	c.Assert(ta, HasLen, 1)
	leftAmt := cosmos.NewUintFromString(ta[0].Units)
	// 0 < fromMayleftAmtBalance < nativeFeeInBtc
	c.Assert(!leftAmt.IsZero() && leftAmt.LT(nativeFeeInBtc), Equals, true)
	// the transaction will revert due to insufficient trade asset btc for gas
	// the entire trade asset btc balance will be deducted
	coins = common.Coins{common.NewCoin(tasset, cosmos.OneUint())}
	msg = NewMsgDeposit(coins, fmt.Sprintf("=:c:%s", GetRandomBaseAddress()), foxAcc)
	err = s.handleDeposit(msg)
	c.Assert(strings.Contains(err.Error(), "insufficient funds"), Equals, true)
	ta = s.getTradeAccount(fox, c)
	c.Assert(ta, HasLen, 0) // the entire trade asset btc balance was deducted
	// try once more - expect no change
	msg = NewMsgDeposit(coins, fmt.Sprintf("=:c:%s", GetRandomBaseAddress()), foxAcc)
	err = s.handleDeposit(msg)
	c.Assert(strings.Contains(err.Error(), "insufficient funds"), Equals, true)
	ta = s.getTradeAccount(fox, c)
	c.Assert(ta, HasLen, 0) // no change
	// cleanup
	s.mockTxOutStore.tois = nil
	s.clear()
}
