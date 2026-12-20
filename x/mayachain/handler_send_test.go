package mayachain

import (
	"strings"

	"gitlab.com/mayachain/mayanode/common"
	cosmos "gitlab.com/mayachain/mayanode/common/cosmos"

	. "gopkg.in/check.v1"
)

type HandlerSendSuiteV87 struct{}

var _ = Suite(&HandlerSendSuiteV87{})

func (s *HandlerSendSuiteV87) TestValidate(c *C) {
	ctx, k := setupKeeperForTest(c)

	addr1 := GetRandomBech32Addr()
	addr2 := GetRandomBech32Addr()

	msg := MsgSend{
		FromAddress: addr1,
		ToAddress:   addr2,
		Amount:      cosmos.NewCoins(cosmos.NewCoin("dummy", cosmos.NewInt(12))),
	}
	handler := NewSendHandler(NewDummyMgrWithKeeper(k))
	err := handler.validate(ctx, msg)
	c.Assert(err, IsNil)

	for _, moduleName := range []string{AsgardName, BondName, ReserveName, ModuleName} {
		msg.ToAddress = k.GetModuleAccAddress(moduleName)
		err = handler.validate(ctx, msg)
		c.Assert(err, NotNil, Commentf("cannot send to module: %s", moduleName))
	}

	founders, err := common.NewAddress(FOUNDERS, GetCurrentVersion())
	c.Assert(err, IsNil)
	foundersAcc, err := founders.AccAddress()
	c.Assert(err, IsNil)
	msg = MsgSend{
		FromAddress: foundersAcc,
		ToAddress:   addr2,
		Amount:      cosmos.NewCoins(cosmos.NewCoin("maya", cosmos.NewInt(12))),
	}
	err = handler.validate(ctx, msg)
	c.Assert(err.Error(), Equals, "cannot send maya from founders address")

	// invalid msg
	msg = MsgSend{}
	err = handler.validate(ctx, msg)
	c.Assert(err, NotNil)
}

func (s *HandlerSendSuiteV87) TestHandle(c *C) {
	ctx, k := setupKeeperForTest(c)

	addr1 := GetRandomBech32Addr()
	addr2 := GetRandomBech32Addr()

	funds, err := common.NewCoin(common.BaseNative, cosmos.NewUint(200*common.One)).Native()
	c.Assert(err, IsNil)
	err = k.AddCoins(ctx, addr1, cosmos.NewCoins(funds))
	c.Assert(err, IsNil)

	coin, err := common.NewCoin(common.BaseNative, cosmos.NewUint(12*common.One)).Native()
	c.Assert(err, IsNil)
	msg := MsgSend{
		FromAddress: addr1,
		ToAddress:   addr2,
		Amount:      cosmos.NewCoins(coin),
	}

	handler := NewSendHandler(NewDummyMgrWithKeeper(k))
	_, err = handler.handle(ctx, msg)
	c.Assert(err, IsNil)

	// invalid msg should result in a error
	result, err := handler.Run(ctx, NewMsgNetworkFee(ctx.BlockHeight(), common.BNBChain, 1, bnbSingleTxFee.Uint64(), GetRandomBech32Addr()))
	c.Assert(err, NotNil)
	c.Assert(result, IsNil)
	// insufficient funds
	coin, err = common.NewCoin(common.BaseNative, cosmos.NewUint(3000*common.One)).Native()
	c.Assert(err, IsNil)
	msg = MsgSend{
		FromAddress: addr1,
		ToAddress:   addr2,
		Amount:      cosmos.NewCoins(coin),
	}
	_, err = handler.handle(ctx, msg)
	c.Assert(err, NotNil)
}

func (s *MultipleAffiliatesSuite) TestNativeAssetGasSend(c *C) {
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

	//
	// Test native asset gas MsgSend
	//
	coins := common.Coins{common.NewCoin(common.MayaNative, cosmos.NewUint(150000))} // 15 maya
	cosmosCoins, err := coins.Native()
	c.Assert(err, IsNil)
	toAcc := GetRandomBech32Addr()
	msgSend := MsgSend{
		FromAddress: signer,
		ToAddress:   toAcc,
		Amount:      cosmosCoins,
	}
	handler := NewSendHandler(s.mgr)

	tryMsgSend := func() cosmos.Uint {
		// save original balances
		fromMayaPrevBalance := cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, signer).AmountOf(common.MayaNative.Native()).BigInt())
		toMayaPrevBalance := cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, toAcc).AmountOf(common.MayaNative.Native()).BigInt())
		// save pool balances before the send occurs
		// because the send itself will change the pool balances
		// as the native asset gas will be swapped from maya to cacao
		pool, err = s.mgr.Keeper().GetPool(s.ctx, common.MayaNative)
		c.Assert(err, IsNil)
		// process the MsgSend
		_, err = handler.Run(s.ctx, &msgSend)
		c.Assert(err, IsNil)
		// get current balances
		fromMayaBalance := cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, signer).AmountOf(common.MayaNative.Native()).BigInt())
		toCacaoBalance := cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, toAcc).AmountOf(common.BaseNative.Native()).BigInt())
		toMayaBalance := cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, toAcc).AmountOf(common.MayaNative.Native()).BigInt())
		c.Assert(toCacaoBalance, EqualUint, 0)                                  // no cacao receive
		c.Assert(toMayaBalance, EqualUint, toMayaPrevBalance.AddUint64(150000)) // 15 maya received.
		// verify sender paid gas in maya
		// sender's current balance should be less than (previous balance - sent amount)
		c.Assert(fromMayaBalance.LT(fromMayaPrevBalance.SubUint64(150000)), Equals, true)
		// Verify the difference is equivalent to the native gas amount.
		// The maximum acceptable discrepancy is the cacao value of
		// one single, smallest unit of maya, calculated at the current pool ratio.
		// This represents the maximum possible rounding (quantization) error.
		maxDiff := cosmos.NewUintFromBigInt(pool.BalanceCacao.Quo(pool.BalanceAsset).BigInt())
		gasInMaya := fromMayaPrevBalance.SubUint64(150000).Sub(fromMayaBalance)
		var swapper Swapper
		swapper, err = GetSwapper(s.mgr.Keeper().GetVersion())
		c.Assert(err, IsNil)
		mayaGasInCacao := swapper.CalcAssetEmission(pool.BalanceAsset, gasInMaya, pool.BalanceCacao)
		gasCacao := cosmos.NewUint(2000000000)
		isInTolerance := gasCacao.Sub(maxDiff).LTE(mayaGasInCacao) && mayaGasInCacao.LTE(gasCacao.Add(maxDiff))
		c.Assert(isInTolerance, Equals, true)
		return gasInMaya
	}

	// Test native asset gas MsgSend
	prevGasInMaya := tryMsgSend()

	//
	// -- Change the pool ratio and verify, gas was recalculated
	//
	// change the maya:cacao pool ratio from 1:200 to 1:100
	pool.BalanceAsset = cosmos.NewUint(10000 * common.One)         //    10,000 maya - 4 decimals
	pool.BalanceCacao = cosmos.NewUint(1000000 * 100 * common.One) // 1,000,000 cacao - 8+2 decimals
	err = s.mgr.Keeper().SetPool(s.ctx, pool)
	c.Assert(err, IsNil)
	// test native asset gas MsgSend
	curGasInMaya := tryMsgSend()
	// gas should be now ~double of the previous gas due to the pool ratio change
	c.Assert(curGasInMaya, EqualTo10Bps, prevGasInMaya.MulUint64(2))

	//
	// -- If pool is not available, native asset gas swaps & sends should be disabled
	//
	pool.Status = PoolStaged
	err = s.mgr.Keeper().SetPool(s.ctx, pool)
	c.Assert(err, IsNil)
	// try MsgSend - should fail as pool is staged
	_, err = handler.Run(s.ctx, &msgSend)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "insufficient funds to pay gas"), Equals, true)

	//
	// -- Test spam protection
	//
	pool.Status = PoolAvailable
	err = s.mgr.Keeper().SetPool(s.ctx, pool)
	c.Assert(err, IsNil)
	// fund account with 1.5 x of the gas fee in MAYA
	var nativeFeeInMaya cosmos.Uint
	nativeFeeInMaya, err = calculateNativeAssetGas(s.ctx, s.mgr, common.MayaNative)
	c.Assert(err, IsNil)
	signer = GetRandomBech32Addr()
	funds = common.NewCoin(common.MayaNative, nativeFeeInMaya.MulUint64(3).QuoUint64(2)) // 1.5 x
	FundAccountWith(c, s.ctx, s.mgr.Keeper(), signer, funds)
	// try MsgSend the 1 smallest unit of MAYA - should work
	coins = common.Coins{common.NewCoin(common.MayaNative, cosmos.OneUint())}
	cosmosCoins, err = coins.Native()
	c.Assert(err, IsNil)
	toAcc = GetRandomBech32Addr()
	msgSend = MsgSend{
		FromAddress: signer,
		ToAddress:   toAcc,
		Amount:      cosmosCoins,
	}
	_, err = handler.Run(s.ctx, &msgSend)
	c.Assert(err, IsNil)
	fromMayaBalance := cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, signer).AmountOf(common.MayaNative.Native()).BigInt())
	toMayaBalance := cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, toAcc).AmountOf(common.MayaNative.Native()).BigInt())
	// 0 < fromMayaBalance < nativeFeeInMaya
	c.Assert(!fromMayaBalance.IsZero() && fromMayaBalance.LT(nativeFeeInMaya), Equals, true)
	c.Assert(toMayaBalance, EqualUint, 1)
	// the transaction will revert due to insufficient Maya for gas
	// the entire Maya balance will be deducted
	_, err = handler.Run(s.ctx, &msgSend)
	c.Assert(err, NotNil)
	fromMayaBalance = cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, signer).AmountOf(common.MayaNative.Native()).BigInt())
	toMayaBalance = cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, toAcc).AmountOf(common.MayaNative.Native()).BigInt())
	c.Assert(strings.Contains(err.Error(), "insufficient funds"), Equals, true)
	c.Assert(fromMayaBalance.IsZero(), Equals, true) // the entire Maya balance was deducted
	c.Assert(toMayaBalance, EqualUint, 1)            // no change
	// try once more - expect no change
	_, err = handler.Run(s.ctx, &msgSend)
	c.Assert(err, NotNil)
	fromMayaBalance = cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, signer).AmountOf(common.MayaNative.Native()).BigInt())
	toMayaBalance = cosmos.NewUintFromBigInt(s.mgr.Keeper().GetBalance(s.ctx, toAcc).AmountOf(common.MayaNative.Native()).BigInt())
	c.Assert(strings.Contains(err.Error(), "insufficient funds"), Equals, true)
	c.Assert(fromMayaBalance.IsZero(), Equals, true) // no change
	c.Assert(toMayaBalance, EqualUint, 1)            // no change
}
