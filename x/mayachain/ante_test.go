package mayachain

import (
	"strings"

	"github.com/blang/semver"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	ibctransfertypes "github.com/cosmos/ibc-go/v2/modules/apps/transfer/types"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type AnteTestSuite struct{}

var _ = Suite(&AnteTestSuite{})

// anteTestTx is a minimal sdk.Tx for driving AnteDecorator.AnteHandle
type anteTestTx struct {
	msgs []cosmos.Msg
}

func (t anteTestTx) GetMsgs() []cosmos.Msg { return t.msgs }
func (t anteTestTx) ValidateBasic() error  { return nil }

func (s *AnteTestSuite) TestRejectMultipleDepositMsgs(c *C) {
	ctx, k := setupKeeperForTest(c)
	_ = ctx

	ad := NewAnteDecorator(k)

	msgs := []cosmos.Msg{
		&types.MsgSend{},
		&types.MsgBan{},
	}

	// no deposit msgs is ok
	c.Assert(ad.rejectMultipleDepositMsgs(msgs), IsNil)

	// one deposit msg is ok
	msgs = append(msgs, &types.MsgDeposit{})
	c.Assert(ad.rejectMultipleDepositMsgs(msgs), IsNil)

	// two deposit msgs is not ok
	msgs = append(msgs, &types.MsgDeposit{})
	c.Assert(ad.rejectMultipleDepositMsgs(msgs), NotNil)
}

func (s *AnteTestSuite) TestAnteHandleMessage(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")

	ad := NewAnteDecorator(k)
	tracker := newAnteFundsTracker(k, version)

	// internal msgs must be rejected as invalid message type
	internalMsgs := []cosmos.Msg{
		&types.MsgSwap{},
		&types.MsgAddLiquidity{},
		&types.MsgWithdrawLiquidity{},
		&types.MsgBond{},
		&types.MsgUnBond{},
		&types.MsgLeave{},
		&types.MsgDonate{},
		&types.MsgOutboundTx{},
		&types.MsgMigrate{},
		&types.MsgRagnarok{},
		&types.MsgRefundTx{},
		&types.MsgYggdrasil{},
		&types.MsgReserveContributor{},
		&types.MsgNoOp{},
		&types.MsgManageMAYAName{},
		&types.MsgTradeAccountDeposit{},
		&types.MsgTradeAccountWithdrawal{},
	}
	for _, msg := range internalMsgs {
		err := ad.anteHandleMessage(ctx, version, k, tracker, msg)
		c.Assert(err, NotNil, Commentf("%T should be rejected", msg))
		c.Assert(strings.Contains(err.Error(), "invalid message type"), Equals, true, Commentf("%T", msg))
	}

	// non-mayachain msgs (eg bank sends) are rejected as invalid message type
	err := ad.anteHandleMessage(ctx, version, k, tracker, &banktypes.MsgSend{})
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "invalid message type"), Equals, true)

	// IBC msgs are explicitly passed through
	err = ad.anteHandleMessage(ctx, version, k, tracker, &ibctransfertypes.MsgTransfer{})
	c.Assert(err, IsNil)

	// external msgs reach their per-msg ante: an unauthorized signer is
	// rejected, but never as an invalid message type
	err = ad.anteHandleMessage(ctx, version, k, tracker, &types.MsgBan{Signer: types.GetRandomBech32Addr()})
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "invalid message type"), Equals, false)
}

func (s *AnteTestSuite) TestAnteVersionGate(c *C) {
	ctx, k := setupKeeperForTest(c)

	ad := NewAnteDecorator(k)
	next := func(ctx cosmos.Context, tx sdk.Tx, simulate bool) (cosmos.Context, error) {
		return ctx, nil
	}
	tx := anteTestTx{msgs: []cosmos.Msg{&types.MsgSwap{}}}

	// no network version stored - pass through, even for internal msgs
	_, err := ad.AnteHandle(ctx, tx, false, next)
	c.Assert(err, IsNil)

	// below activation version - pass through
	k.SetVersionWithCtx(ctx, semver.MustParse("1.132.0"))
	_, err = ad.AnteHandle(ctx, tx, false, next)
	c.Assert(err, IsNil)

	// at activation version - internal msg rejected
	k.SetVersionWithCtx(ctx, semver.MustParse("1.133.0"))
	_, err = ad.AnteHandle(ctx, tx, false, next)
	c.Assert(err, NotNil)

	// at activation version - multiple deposits rejected
	tx = anteTestTx{msgs: []cosmos.Msg{&types.MsgDeposit{}, &types.MsgDeposit{}}}
	_, err = ad.AnteHandle(ctx, tx, false, next)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "only one deposit msg per tx"), Equals, true)
}

func (s *AnteTestSuite) TestInfiniteGasDecorator(c *C) {
	ctx, k := setupKeeperForTest(c)

	d := NewInfiniteGasDecorator(k)
	tx := anteTestTx{}

	var nextCtx cosmos.Context
	next := func(ctx cosmos.Context, tx sdk.Tx, simulate bool) (cosmos.Context, error) {
		nextCtx = ctx
		return ctx, nil
	}

	// below activation version the gas meter is untouched
	gasCtx := ctx.WithGasMeter(sdk.NewGasMeter(1000))
	_, err := d.AnteHandle(gasCtx, tx, false, next)
	c.Assert(err, IsNil)
	c.Assert(nextCtx.GasMeter().Limit(), Equals, uint64(1000))

	// at activation version the gas meter is infinite
	k.SetVersionWithCtx(ctx, semver.MustParse("1.133.0"))
	_, err = d.AnteHandle(gasCtx, tx, false, next)
	c.Assert(err, IsNil)
	c.Assert(nextCtx.GasMeter().Limit(), Equals, uint64(0))
}

func (s *AnteTestSuite) TestInfiniteGasDecoratorKeepsIBCMetered(c *C) {
	ctx, k := setupKeeperForTest(c)
	k.SetVersionWithCtx(ctx, semver.MustParse("1.133.0"))

	d := NewInfiniteGasDecorator(k)

	var nextCtx cosmos.Context
	next := func(ctx cosmos.Context, tx sdk.Tx, simulate bool) (cosmos.Context, error) {
		nextCtx = ctx
		return ctx, nil
	}
	gasCtx := ctx.WithGasMeter(sdk.NewGasMeter(1000))

	// an IBC msg keeps the finite meter set by SetUpContextDecorator
	tx := anteTestTx{msgs: []cosmos.Msg{&ibctransfertypes.MsgTransfer{}}}
	_, err := d.AnteHandle(gasCtx, tx, false, next)
	c.Assert(err, IsNil)
	c.Assert(nextCtx.GasMeter().Limit(), Equals, uint64(1000))

	// mixing the two is rejected: a bundled IBC msg must not be able to pull
	// mayachain delivery onto the finite meter, and must not restore the
	// infinite meter for the IBC msg either
	tx = anteTestTx{msgs: []cosmos.Msg{&types.MsgSend{}, &ibctransfertypes.MsgTransfer{}}}
	_, err = d.AnteHandle(gasCtx, tx, false, next)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "cannot mix IBC and non-IBC messages"), Equals, true)

	// order does not matter
	tx = anteTestTx{msgs: []cosmos.Msg{&ibctransfertypes.MsgTransfer{}, &types.MsgSend{}}}
	_, err = d.AnteHandle(gasCtx, tx, false, next)
	c.Assert(err, NotNil)

	// several IBC msgs together are still pure IBC - finite meter, accepted
	tx = anteTestTx{msgs: []cosmos.Msg{&ibctransfertypes.MsgTransfer{}, &ibctransfertypes.MsgTransfer{}}}
	_, err = d.AnteHandle(gasCtx, tx, false, next)
	c.Assert(err, IsNil)
	c.Assert(nextCtx.GasMeter().Limit(), Equals, uint64(1000))

	// a tx with no IBC msg still gets the infinite meter
	tx = anteTestTx{msgs: []cosmos.Msg{&types.MsgSend{}}}
	_, err = d.AnteHandle(gasCtx, tx, false, next)
	c.Assert(err, IsNil)
	c.Assert(nextCtx.GasMeter().Limit(), Equals, uint64(0))
}

func (s *AnteTestSuite) TestActiveNodeAnteHandlers(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")

	activeNode := types.GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, activeNode), IsNil)
	standbyNode := types.GetRandomValidatorNode(NodeStandby)
	c.Assert(k.SetNodeAccount(ctx, standbyNode), IsNil)

	// active node accepted, standby node and unknown signer rejected
	c.Assert(BanAnteHandler(ctx, version, k, types.MsgBan{Signer: activeNode.NodeAddress}), IsNil)
	c.Assert(BanAnteHandler(ctx, version, k, types.MsgBan{Signer: standbyNode.NodeAddress}), NotNil)
	c.Assert(BanAnteHandler(ctx, version, k, types.MsgBan{Signer: types.GetRandomBech32Addr()}), NotNil)

	c.Assert(SolvencyAnteHandler(ctx, version, k, types.MsgSolvency{Signer: activeNode.NodeAddress}), IsNil)
	c.Assert(SolvencyAnteHandler(ctx, version, k, types.MsgSolvency{Signer: standbyNode.NodeAddress}), NotNil)

	c.Assert(NodePauseChainAnteHandler(ctx, version, k, types.MsgNodePauseChain{Signer: activeNode.NodeAddress}), IsNil)
	c.Assert(NodePauseChainAnteHandler(ctx, version, k, types.MsgNodePauseChain{Signer: types.GetRandomBech32Addr()}), NotNil)
}

func (s *AnteTestSuite) TestMimirAnteHandler(c *C) {
	ctx, k := setupKeeperForTest(c)

	activeNode := types.GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, activeNode), IsNil)

	// Before mimir-v2 (validateV124): active nodes may only set symbolic keys.
	version := semver.MustParse("1.134.0")

	// active node with symbolic key accepted
	msg := types.MsgMimir{Key: "ACCEPT_FOO", Value: 1, Signer: activeNode.NodeAddress}
	c.Assert(MimirAnteHandler(ctx, version, k, msg), IsNil)

	// active node with non-symbolic key rejected
	msg = types.MsgMimir{Key: "HALTTRADING", Value: 1, Signer: activeNode.NodeAddress}
	c.Assert(MimirAnteHandler(ctx, version, k, msg), NotNil)

	// unknown signer rejected
	msg = types.MsgMimir{Key: "ACCEPT_FOO", Value: 1, Signer: types.GetRandomBech32Addr()}
	c.Assert(MimirAnteHandler(ctx, version, k, msg), NotNil)

	// From mimir-v2 (validateV135): active nodes may vote on any key, so the
	// ante must not reject an operational-mimir vote the handler accepts.
	version = semver.MustParse("1.135.0")

	msg = types.MsgMimir{Key: "HALTTRADING", Value: 1, Signer: activeNode.NodeAddress}
	c.Assert(MimirAnteHandler(ctx, version, k, msg), IsNil)

	msg = types.MsgMimir{Key: "ACCEPT_FOO", Value: 1, Signer: activeNode.NodeAddress}
	c.Assert(MimirAnteHandler(ctx, version, k, msg), IsNil)

	// unknown signer rejected
	msg = types.MsgMimir{Key: "HALTTRADING", Value: 1, Signer: types.GetRandomBech32Addr()}
	c.Assert(MimirAnteHandler(ctx, version, k, msg), NotNil)
}

func (s *AnteTestSuite) TestNodeKeeperAnteHandlers(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")

	node := types.GetRandomValidatorNode(NodeStandby)
	c.Assert(k.SetNodeAccount(ctx, node), IsNil)

	// a fresh tracker per call - each of these stands for its own tx
	tr := func() *anteFundsTracker { return newAnteFundsTracker(k, version) }

	// node without funds is rejected on the fee check
	c.Assert(IPAddressAnteHandler(ctx, version, k, tr(), types.MsgSetIPAddress{Signer: node.NodeAddress}), NotNil)
	c.Assert(VersionAnteHandler(ctx, version, k, tr(), types.MsgSetVersion{Signer: node.NodeAddress}), NotNil)
	c.Assert(SetNodeKeysAnteHandler(ctx, version, k, tr(), types.MsgSetNodeKeys{Signer: node.NodeAddress}), NotNil)
	c.Assert(SetAztecAddressAnteHandler(ctx, version, k, tr(), types.MsgSetAztecAddress{Signer: node.NodeAddress}), NotNil)

	// funded node passes
	FundAccount(c, ctx, k, node.NodeAddress, 100_00000000)
	c.Assert(IPAddressAnteHandler(ctx, version, k, tr(), types.MsgSetIPAddress{Signer: node.NodeAddress}), IsNil)
	c.Assert(VersionAnteHandler(ctx, version, k, tr(), types.MsgSetVersion{Signer: node.NodeAddress}), IsNil)
	c.Assert(SetNodeKeysAnteHandler(ctx, version, k, tr(), types.MsgSetNodeKeys{Signer: node.NodeAddress}), IsNil)
	c.Assert(SetAztecAddressAnteHandler(ctx, version, k, tr(), types.MsgSetAztecAddress{Signer: node.NodeAddress}), IsNil)

	// non-node signer is always rejected
	c.Assert(IPAddressAnteHandler(ctx, version, k, tr(), types.MsgSetIPAddress{Signer: types.GetRandomBech32Addr()}), NotNil)
	c.Assert(SetNodeKeysAnteHandler(ctx, version, k, tr(), types.MsgSetNodeKeys{Signer: types.GetRandomBech32Addr()}), NotNil)
}

func (s *AnteTestSuite) TestDepositAndSendAnteHandlers(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")

	signer := types.GetRandomBech32Addr()
	depositMsg := types.MsgDeposit{
		Coins:  common.Coins{common.NewCoin(common.BaseNative, cosmos.NewUint(1_00000000))},
		Memo:   "noop",
		Signer: signer,
	}
	sendMsg := types.MsgSend{
		FromAddress: signer,
		ToAddress:   types.GetRandomBech32Addr(),
		Amount:      cosmos.NewCoins(cosmos.NewCoin(common.BaseNative.Native(), cosmos.NewInt(1_00000000))),
	}

	// broke signer is rejected
	c.Assert(DepositAnteHandler(ctx, version, k, depositMsg), NotNil)
	c.Assert(SendAnteHandler(ctx, version, k, sendMsg), NotNil)

	// signer holding the CACAO fee passes
	FundAccount(c, ctx, k, signer, 100_00000000)
	c.Assert(DepositAnteHandler(ctx, version, k, depositMsg), IsNil)
	c.Assert(SendAnteHandler(ctx, version, k, sendMsg), IsNil)
}

func (s *AnteTestSuite) TestDepositAnteHandlerAltAssetFee(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")

	// signer holds only native MAYA, no CACAO
	signer := types.GetRandomBech32Addr()
	mayaCoin := common.NewCoin(common.MayaNative, cosmos.NewUint(4000))
	c.Assert(k.MintToModule(ctx, ModuleName, mayaCoin), IsNil)
	c.Assert(k.SendFromModuleToAccount(ctx, ModuleName, signer, common.NewCoins(mayaCoin)), IsNil)

	msg := types.MsgDeposit{
		Coins:  common.Coins{common.NewCoin(common.MayaNative, cosmos.NewUint(1000))},
		Memo:   "noop",
		Signer: signer,
	}

	// alt-asset gas disabled - rejected
	c.Assert(DepositAnteHandler(ctx, version, k, msg), NotNil)

	// enable alt-asset gas and provide a MAYA pool deep enough to price the fee
	k.SetMimir(ctx, "NativeAssetGasEnabled", 1)
	pool := types.NewPool()
	pool.Asset = common.MayaNative.GetLayer1Asset()
	pool.BalanceCacao = cosmos.NewUint(10_000_000_00000000)
	pool.BalanceAsset = cosmos.NewUint(1_000_000)
	pool.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, pool), IsNil)

	err := DepositAnteHandler(ctx, version, k, msg)
	c.Assert(err, IsNil, Commentf("%v", err))

	// depositing nearly the whole balance leaves nothing for the fee - rejected
	msg.Coins = common.Coins{common.NewCoin(common.MayaNative, cosmos.NewUint(3999))}
	c.Assert(DepositAnteHandler(ctx, version, k, msg), NotNil)
}

func (s *AnteTestSuite) TestDepositAnteHandlerTradeAssetFee(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")

	// signer holds no bank coins at all; their balance is in the trade ledger
	signer := types.GetRandomBech32Addr()
	btcTrade, err := common.NewAsset("BTC~BTC")
	c.Assert(err, IsNil)
	c.Assert(btcTrade.IsTradeAsset(), Equals, true)

	msg := types.MsgDeposit{
		Coins:  common.Coins{common.NewCoin(btcTrade, cosmos.NewUint(1000000))},
		Memo:   "=:c:" + types.GetRandomBaseAddress().String(),
		Signer: signer,
	}

	// alt-asset gas disabled - rejected
	c.Assert(DepositAnteHandler(ctx, version, k, msg), NotNil)

	// enable alt-asset gas, provide the layer-1 pool and a trade-ledger balance
	k.SetMimir(ctx, "NativeAssetGasEnabled", 1)
	pool := types.NewPool()
	pool.Asset = common.BTCAsset
	pool.BalanceCacao = cosmos.NewUint(1_000_000_000_000_000)
	pool.BalanceAsset = cosmos.NewUint(10_000_000_000)
	pool.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, pool), IsNil)

	k.SetTradeUnit(ctx, types.TradeUnit{Asset: btcTrade, Units: cosmos.NewUint(100_000_000), Depth: cosmos.NewUint(100_000_000)})

	// no trade account yet - still rejected
	c.Assert(DepositAnteHandler(ctx, version, k, msg), NotNil)

	// trade-ledger balance covers the deposit amount plus the fee - accepted
	k.SetTradeAccount(ctx, types.TradeAccount{Asset: btcTrade, Units: cosmos.NewUint(100_000_000), Owner: signer})
	err = DepositAnteHandler(ctx, version, k, msg)
	c.Assert(err, IsNil, Commentf("%v", err))

	// depositing the full trade balance leaves nothing for the fee - rejected
	msg.Coins = common.Coins{common.NewCoin(btcTrade, cosmos.NewUint(100_000_000))}
	c.Assert(DepositAnteHandler(ctx, version, k, msg), NotNil)

	// with CACAO in the bank for the fee, the full-balance deposit passes
	FundAccount(c, ctx, k, signer, 100_0000000000)
	err = DepositAnteHandler(ctx, version, k, msg)
	c.Assert(err, IsNil, Commentf("%v", err))
}

func (s *AnteTestSuite) TestSendAnteHandlerRequiresAmountPlusFee(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")

	signer := types.GetRandomBech32Addr()
	fee := k.GetNativeTxFee(ctx)
	// fund exactly the fee
	FundAccount(c, ctx, k, signer, fee.Uint64())

	msg := types.MsgSend{
		FromAddress: signer,
		ToAddress:   types.GetRandomBech32Addr(),
		Amount:      cosmos.NewCoins(cosmos.NewCoin(common.BaseNative.Native(), cosmos.NewInt(1_0000000000))),
	}

	// a fee-only balance cannot cover the send amount as well - this is the
	// free block-space spam vector: pass CheckTx on the fee alone, fail
	// delivery before the fee is deducted, repeat with the next sequence
	c.Assert(SendAnteHandler(ctx, version, k, msg), NotNil)

	// fund the amount as well - accepted
	FundAccount(c, ctx, k, signer, 1_0000000000)
	c.Assert(SendAnteHandler(ctx, version, k, msg), IsNil)
}

func (s *AnteTestSuite) TestDepositAnteHandlerRequiresAmountPlusFee(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")

	signer := types.GetRandomBech32Addr()
	fee := k.GetNativeTxFee(ctx)
	FundAccount(c, ctx, k, signer, fee.Uint64())

	msg := types.MsgDeposit{
		Coins:  common.Coins{common.NewCoin(common.BaseNative, cosmos.NewUint(1_0000000000))},
		Memo:   "noop",
		Signer: signer,
	}

	// fee-only balance cannot cover the deposit amount as well
	c.Assert(DepositAnteHandler(ctx, version, k, msg), NotNil)

	// fund the amount as well - accepted
	FundAccount(c, ctx, k, signer, 1_0000000000)
	c.Assert(DepositAnteHandler(ctx, version, k, msg), IsNil)
}

func (s *AnteTestSuite) TestDepositAnteHandlerRejectsOutboundInternalMemos(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")

	signer := types.GetRandomBech32Addr()
	FundAccount(c, ctx, k, signer, 100_0000000000)

	msg := types.MsgDeposit{
		Coins:  common.Coins{common.NewCoin(common.BaseNative, cosmos.NewUint(1_0000000000))},
		Memo:   "noop",
		Signer: signer,
	}
	c.Assert(DepositAnteHandler(ctx, version, k, msg), IsNil)

	// delivery hard-rejects outbound and internal memos before deducting any
	// fee, so the ante rejects them at mempool entry
	for _, memo := range []string{
		"MIGRATE:100",
		"OUT:" + types.GetRandomTxHash().String(),
		"REFUND:" + types.GetRandomTxHash().String(),
		"CONSOLIDATE",
	} {
		msg.Memo = memo
		err := DepositAnteHandler(ctx, version, k, msg)
		c.Assert(err, NotNil, Commentf("memo %q should be rejected", memo))
		c.Assert(strings.Contains(err.Error(), "outbound or internal"), Equals, true, Commentf("memo %q", memo))
	}
}

func (s *AnteTestSuite) TestAnteHandleAggregatesMultiMsgFunds(c *C) {
	ctx, k := setupKeeperForTest(c)
	k.SetVersionWithCtx(ctx, semver.MustParse("1.133.0"))

	ad := NewAnteDecorator(k)
	next := func(ctx cosmos.Context, tx sdk.Tx, simulate bool) (cosmos.Context, error) {
		return ctx, nil
	}

	signer := types.GetRandomBech32Addr()
	FundAccount(c, ctx, k, signer, 100_0000000000) // 100 CACAO

	send := func(amt int64) *types.MsgSend {
		return &types.MsgSend{
			FromAddress: signer,
			ToAddress:   types.GetRandomBech32Addr(),
			Amount:      cosmos.NewCoins(cosmos.NewCoin(common.BaseNative.Native(), cosmos.NewInt(amt))),
		}
	}

	// one 60 CACAO send is affordable
	_, err := ad.AnteHandle(ctx, anteTestTx{msgs: []cosmos.Msg{send(60_0000000000)}}, false, next)
	c.Assert(err, IsNil)

	// two 60 CACAO sends are each affordable alone but not combined - the
	// per-tx tracker aggregates their requirements and rejects the tx
	_, err = ad.AnteHandle(ctx, anteTestTx{msgs: []cosmos.Msg{send(60_0000000000), send(60_0000000000)}}, false, next)
	c.Assert(err, NotNil)

	// two sends within the combined balance pass
	_, err = ad.AnteHandle(ctx, anteTestTx{msgs: []cosmos.Msg{send(40_0000000000), send(40_0000000000)}}, false, next)
	c.Assert(err, IsNil)
}

func (s *AnteTestSuite) TestAnteHandleIntraTxFundChain(c *C) {
	ctx, k := setupKeeperForTest(c)
	k.SetVersionWithCtx(ctx, semver.MustParse("1.133.0"))

	ad := NewAnteDecorator(k)
	next := func(ctx cosmos.Context, tx sdk.Tx, simulate bool) (cosmos.Context, error) {
		return ctx, nil
	}

	// A holds plenty, B holds only the fee; A sends 10 CACAO to B and B
	// forwards the 10 CACAO to C in the same tx. Delivery executes in order
	// (B is credited before its send runs), so the ante must credit B's
	// intra-tx inflow rather than falsely reject the chain.
	a := types.GetRandomBech32Addr()
	b := types.GetRandomBech32Addr()
	cAddr := types.GetRandomBech32Addr()
	fee := k.GetNativeTxFee(ctx)
	FundAccount(c, ctx, k, a, 100_0000000000)
	FundAccount(c, ctx, k, b, fee.Uint64())

	amount := cosmos.NewCoins(cosmos.NewCoin(common.BaseNative.Native(), cosmos.NewInt(10_0000000000)))
	tx := anteTestTx{msgs: []cosmos.Msg{
		&types.MsgSend{FromAddress: a, ToAddress: b, Amount: amount},
		&types.MsgSend{FromAddress: b, ToAddress: cAddr, Amount: amount},
	}}
	_, err := ad.AnteHandle(ctx, tx, false, next)
	c.Assert(err, IsNil, Commentf("%v", err))

	// with the msgs reversed, B spends before being credited - delivery would
	// fail msg1, so the ante rejects
	tx = anteTestTx{msgs: []cosmos.Msg{
		&types.MsgSend{FromAddress: b, ToAddress: cAddr, Amount: amount},
		&types.MsgSend{FromAddress: a, ToAddress: b, Amount: amount},
	}}
	_, err = ad.AnteHandle(ctx, tx, false, next)
	c.Assert(err, NotNil)
}

func (s *AnteTestSuite) TestSendAnteHandlerValidateMirrors(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")

	signer := types.GetRandomBech32Addr()
	FundAccount(c, ctx, k, signer, 100_0000000000)

	// sends to module accounts are rejected before any fee is deducted at
	// delivery - the ante mirrors that
	asgard, err := k.GetModuleAddress(AsgardName)
	c.Assert(err, IsNil)
	asgardAcc, err := cosmos.AccAddressFromBech32(asgard.String())
	c.Assert(err, IsNil)
	msg := types.MsgSend{
		FromAddress: signer,
		ToAddress:   asgardAcc,
		Amount:      cosmos.NewCoins(cosmos.NewCoin(common.BaseNative.Native(), cosmos.NewInt(1_0000000000))),
	}
	err = SendAnteHandler(ctx, version, k, msg)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "use MsgDeposit instead"), Equals, true)

	// the founders address cannot send native MAYA
	accFounders, err := cosmos.AccAddressFromBech32(FOUNDERS)
	c.Assert(err, IsNil)
	mayaCoin := common.NewCoin(common.MayaNative, cosmos.NewUint(1000))
	c.Assert(k.MintToModule(ctx, ModuleName, mayaCoin), IsNil)
	c.Assert(k.SendFromModuleToAccount(ctx, ModuleName, accFounders, common.NewCoins(mayaCoin)), IsNil)
	FundAccount(c, ctx, k, accFounders, 100_0000000000)
	msg = types.MsgSend{
		FromAddress: accFounders,
		ToAddress:   types.GetRandomBech32Addr(),
		Amount:      cosmos.NewCoins(cosmos.NewCoin(common.MayaNative.Native(), cosmos.NewInt(100))),
	}
	err = SendAnteHandler(ctx, version, k, msg)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "founders"), Equals, true)
}

func (s *AnteTestSuite) TestDepositAnteHandlerAltAssetFeeDepthCap(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")

	// signer holds only native MAYA, no CACAO
	signer := types.GetRandomBech32Addr()
	mayaCoin := common.NewCoin(common.MayaNative, cosmos.NewUint(4000))
	c.Assert(k.MintToModule(ctx, ModuleName, mayaCoin), IsNil)
	c.Assert(k.SendFromModuleToAccount(ctx, ModuleName, signer, common.NewCoins(mayaCoin)), IsNil)
	k.SetMimir(ctx, "NativeAssetGasEnabled", 1)

	// a pool so shallow that the fee exceeds 0.1% of the asset depth is
	// rejected by delivery's fetchGasCoins before any fee is deducted - the
	// ante mirrors that cap instead of admitting a fee-free failure
	pool := types.NewPool()
	pool.Asset = common.MayaNative.GetLayer1Asset()
	pool.BalanceCacao = cosmos.NewUint(100_000_000_000)
	pool.BalanceAsset = cosmos.NewUint(100_000) // fee ~2000 > 0.1% of depth
	pool.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, pool), IsNil)

	msg := types.MsgDeposit{
		Coins:  common.Coins{common.NewCoin(common.MayaNative, cosmos.NewUint(1000))},
		Memo:   "noop",
		Signer: signer,
	}
	c.Assert(DepositAnteHandler(ctx, version, k, msg), NotNil)
}

func (s *AnteTestSuite) TestSendDepositAnteHandlersChainHalted(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")

	signer := types.GetRandomBech32Addr()
	FundAccount(c, ctx, k, signer, 100_0000000000)

	sendMsg := types.MsgSend{
		FromAddress: signer,
		ToAddress:   types.GetRandomBech32Addr(),
		Amount:      cosmos.NewCoins(cosmos.NewCoin(common.BaseNative.Native(), cosmos.NewInt(1_0000000000))),
	}
	depositMsg := types.MsgDeposit{
		Coins:  common.Coins{common.NewCoin(common.BaseNative, cosmos.NewUint(1_0000000000))},
		Memo:   "noop",
		Signer: signer,
	}
	c.Assert(SendAnteHandler(ctx, version, k, sendMsg), IsNil)
	c.Assert(DepositAnteHandler(ctx, version, k, depositMsg), IsNil)

	// delivery rejects both while BASEChain is halted, before deducting any
	// fee - the ante mirrors that
	k.SetMimir(ctx, "HaltChainGlobal", 1)
	c.Assert(SendAnteHandler(ctx, version, k, sendMsg), NotNil)
	c.Assert(DepositAnteHandler(ctx, version, k, depositMsg), NotNil)
}

func (s *AnteTestSuite) TestAnteKeeperAtVersion(c *C) {
	_, k := setupKeeperForTest(c)

	// simulate the ante of a future binary re-pinning to the stored network
	// version: version-routed keeper methods must resolve at the pinned
	// version, with a non-nil constants accessor
	network := semver.MustParse("999.0.0")
	kAt := keeper.AtVersion(k, network)
	c.Assert(kAt.GetVersion().String(), Equals, network.String())
	c.Assert(kAt.GetConstants(), NotNil)

	// AtVersion returns a copy - the original keeper keeps its version
	c.Assert(k.GetVersion().String(), Not(Equals), network.String())
}

func (s *AnteTestSuite) TestAnteNativeAssetFeeMatchesDelivery(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	version := mgr.GetVersion()
	asset := common.ETHAsset

	// the ante's anteNativeAssetFee must agree with delivery's
	// calculateNativeAssetGas on both the accept/reject decision and the
	// priced fee for every pool shape, or the ante admits txs delivery
	// rejects (free-fail spam) or rejects txs delivery would accept
	cases := []struct {
		name       string
		cacao      uint64
		assetDepth uint64
		status     types.PoolStatus
		premiumBps int64 // -1 leaves the NativeAssetGasAddedBps mimir unset
	}{
		{"deep balanced pool", 1_000_000 * common.One, 10_000 * common.One, PoolAvailable, -1},
		{"deep pool with premium", 1_000_000 * common.One, 10_000 * common.One, PoolAvailable, 5000},
		{"shallow pool", 100 * common.One, 1 * common.One, PoolAvailable, -1},
		{"staged pool", 1_000_000 * common.One, 10_000 * common.One, PoolStaged, -1},
		{"asset-heavy extreme ratio", 10 * common.One, 1_000_000 * common.One, PoolAvailable, -1},
		{"cacao-heavy extreme ratio", 100_000_000 * common.One, 1 * common.One, PoolAvailable, -1},
		{"empty asset side", 1_000_000 * common.One, 0, PoolAvailable, -1},
	}

	for _, tc := range cases {
		pool := NewPool()
		pool.Asset = asset
		pool.BalanceCacao = cosmos.NewUint(tc.cacao)
		pool.BalanceAsset = cosmos.NewUint(tc.assetDepth)
		pool.Status = tc.status
		c.Assert(k.SetPool(ctx, pool), IsNil, Commentf("%s", tc.name))
		if tc.premiumBps >= 0 {
			k.SetMimir(ctx, constants.NativeAssetGasAddedBps.String(), tc.premiumBps)
		} else {
			c.Assert(k.DeleteMimir(ctx, constants.NativeAssetGasAddedBps.String()), IsNil)
		}

		nativeFee := anteNativeTxFee(ctx, k, version)
		anteFee, ok := anteNativeAssetFee(ctx, k, version, asset, nativeFee)
		deliveryFee, err := calculateNativeAssetGas(ctx, mgr, asset)

		c.Assert(ok, Equals, err == nil, Commentf("%s: ante ok=%v, delivery err=%v", tc.name, ok, err))
		if ok {
			c.Assert(anteFee.String(), Equals, deliveryFee.String(), Commentf("%s", tc.name))
		}
	}
}

// TestNodeFeeMsgsAggregateAcrossTx covers the multi-msg free-fail vector: each
// fee-bearing node msg is charged its own fee at delivery, so a tx carrying
// several of them must be rejected unless the signer can cover every fee. If
// they each passed on the same balance, delivery would pay the first and fail
// the rest - and a failed msg rolls back every msg's state, fee transfers
// included, while the ante's sequence increment is already committed, leaving
// the tx endlessly repeatable for free.
func (s *AnteTestSuite) TestNodeFeeMsgsAggregateAcrossTx(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")
	k.SetVersionWithCtx(ctx, version)

	node := types.GetRandomValidatorNode(NodeStandby)
	c.Assert(k.SetNodeAccount(ctx, node), IsNil)

	fee := k.GetNativeTxFee(ctx)
	c.Assert(fee.IsZero(), Equals, false)

	ad := NewAnteDecorator(k)
	next := func(ctx cosmos.Context, tx sdk.Tx, simulate bool) (cosmos.Context, error) {
		return ctx, nil
	}
	twoMsgs := anteTestTx{msgs: []cosmos.Msg{
		&types.MsgSetIPAddress{Signer: node.NodeAddress, IPAddress: "1.1.1.1"},
		&types.MsgSetVersion{Signer: node.NodeAddress, Version: version.String()},
	}}

	// exactly one fee: enough for either msg alone, not for both together
	FundAccount(c, ctx, k, node.NodeAddress, fee.Uint64())
	oneMsg := anteTestTx{msgs: []cosmos.Msg{
		&types.MsgSetIPAddress{Signer: node.NodeAddress, IPAddress: "1.1.1.1"},
	}}
	_, err := ad.AnteHandle(ctx, oneMsg, false, next)
	c.Assert(err, IsNil, Commentf("one fee must cover one fee-bearing node msg"))

	_, err = ad.AnteHandle(ctx, twoMsgs, false, next)
	c.Assert(err, NotNil, Commentf("one fee must not cover two fee-bearing node msgs"))

	// topping up to two fees lets the same tx through
	FundAccount(c, ctx, k, node.NodeAddress, fee.Uint64())
	_, err = ad.AnteHandle(ctx, twoMsgs, false, next)
	c.Assert(err, IsNil, Commentf("two fees must cover two fee-bearing node msgs"))
}

// TestNodeFeeMsgAggregatesWithDeposit covers the mixed case: a node msg and a
// MsgDeposit in one tx each need their own fee, so they must not both pass on
// the same balance either.
func (s *AnteTestSuite) TestNodeFeeMsgAggregatesWithDeposit(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")
	k.SetVersionWithCtx(ctx, version)

	node := types.GetRandomValidatorNode(NodeStandby)
	c.Assert(k.SetNodeAccount(ctx, node), IsNil)

	fee := k.GetNativeTxFee(ctx)
	ad := NewAnteDecorator(k)
	next := func(ctx cosmos.Context, tx sdk.Tx, simulate bool) (cosmos.Context, error) {
		return ctx, nil
	}

	// one fee only: the node msg claims it, leaving nothing for the deposit
	FundAccount(c, ctx, k, node.NodeAddress, fee.Uint64())
	mixed := anteTestTx{msgs: []cosmos.Msg{
		&types.MsgSetIPAddress{Signer: node.NodeAddress, IPAddress: "1.1.1.1"},
		&types.MsgDeposit{Signer: node.NodeAddress, Coins: common.NewCoins(common.NewCoin(common.BaseNative, cosmos.ZeroUint())), Memo: "noop"},
	}}
	_, err := ad.AnteHandle(ctx, mixed, false, next)
	c.Assert(err, NotNil, Commentf("one fee must not cover a node msg plus a deposit"))
}

// TestDepositAnteHandlerRejectsInvalidAsset mirrors delivery's validateV127
// asset check. MsgDeposit.ValidateBasic only checks IsNative (the chain), so an
// invalid symbol reaches the ante: without the guard it panics in
// Coins.Native() (cosmos.NewCoin rejects the malformed denom), and an asset
// that survives the conversion passes the ante only to fail in delivery,
// paying no fee.
func (s *AnteTestSuite) TestDepositAnteHandlerRejectsInvalidAsset(c *C) {
	ctx, k := setupKeeperForTest(c)
	version := semver.MustParse("1.133.0")

	signer := types.GetRandomBech32Addr()
	FundAccount(c, ctx, k, signer, 100_00000000)

	for _, sym := range []string{"FOO-BAR!", "", "A B"} {
		asset := common.Asset{
			Chain:  common.BASEChain,
			Symbol: common.Symbol(sym),
			Ticker: common.Ticker(sym),
		}
		// the chain check ValidateBasic relies on still passes these
		c.Assert(asset.IsNative(), Equals, true, Commentf("symbol %q", sym))
		c.Assert(asset.Valid(), NotNil, Commentf("symbol %q", sym))

		msg := types.MsgDeposit{
			Signer: signer,
			Coins:  common.NewCoins(common.NewCoin(asset, cosmos.NewUint(1))),
			Memo:   "noop",
		}
		c.Assert(msg.ValidateBasic(), IsNil, Commentf("symbol %q", sym))

		tracker := newAnteFundsTracker(k, version)
		err := tracker.addDeposit(ctx, msg)
		c.Assert(err, NotNil, Commentf("symbol %q must be rejected", sym))
		c.Assert(strings.Contains(err.Error(), "invalid coin"), Equals, true,
			Commentf("symbol %q: %s", sym, err))
	}

	// a valid native asset is unaffected
	msg := types.MsgDeposit{
		Signer: signer,
		Coins:  common.NewCoins(common.NewCoin(common.BaseNative, cosmos.NewUint(1))),
		Memo:   "noop",
	}
	c.Assert(newAnteFundsTracker(k, version).addDeposit(ctx, msg), IsNil)
}
