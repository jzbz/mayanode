package mayachain

import (
	"fmt"
	"strings"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	. "gopkg.in/check.v1"
)

type HandlerReBondSuite struct{}

type TestReBondKeeper struct {
	keeper.KVStoreDummy
	activeNodeAccount   NodeAccount
	failGetNodeAccount  NodeAccount
	notEmptyNodeAccount NodeAccount
	jailNodeAccount     NodeAccount
}

func (k *TestReBondKeeper) GetNodeAccount(_ cosmos.Context, addr cosmos.AccAddress) (NodeAccount, error) {
	if k.activeNodeAccount.NodeAddress.Equals(addr) {
		return k.activeNodeAccount, nil
	}
	if k.failGetNodeAccount.NodeAddress.Equals(addr) {
		return NodeAccount{}, fmt.Errorf("fail to get node account")
	}
	if k.notEmptyNodeAccount.NodeAddress.Equals(addr) {
		return k.notEmptyNodeAccount, nil
	}
	if k.jailNodeAccount.NodeAddress.Equals(addr) {
		return k.jailNodeAccount, nil
	}
	return NodeAccount{}, nil
}

var _ = Suite(&HandlerReBondSuite{})

// setupRebondTestBase sets up keeper, HaltRebond=0, node account, vault, bond module funded,
// and node operator LP for BNB.
func setupRebondTestBase(c *C) (cosmos.Context, keeper.Keeper, NodeAccount, common.Asset) {
	ctx, k := setupKeeperForTest(c)
	k.SetMimir(ctx, "HaltRebond", 0)
	nodeAccount := GetRandomValidatorNode(NodeStandby)
	nodeAccount.Bond = cosmos.NewUint(250 * common.One)
	c.Assert(k.SetNodeAccount(ctx, nodeAccount), IsNil)
	vault := GetRandomVault()
	c.Assert(k.SetVault(ctx, vault), IsNil)
	FundModule(c, ctx, k, BondName, nodeAccount.Bond.Uint64())
	asset := common.BNBAsset
	bondProviders := NewBondProviders(nodeAccount.NodeAddress)
	acc, err := nodeAccount.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bondProviders.Providers = append(bondProviders.Providers, NewBondProvider(acc))
	c.Assert(k.SetBondProviders(ctx, bondProviders), IsNil)
	_, _ = SetupLiquidityBondForTestV105(c, ctx, k, asset, nodeAccount.BondAddress, nodeAccount, nodeAccount.Bond)
	return ctx, k, nodeAccount, asset
}

// setupRebondLP creates an LP for addr with totalUnits and bondedUnits bonded to the node
// (so free units = totalUnits - bondedUnits). Use bondedUnits < totalUnits when the provider
// must receive rebonded units.
func setupRebondLP(c *C, ctx cosmos.Context, k keeper.Keeper, asset common.Asset, addr common.Address, na NodeAccount, totalUnits, bondedUnits cosmos.Uint) {
	_, _ = SetupLiquidityBondForTestV105(c, ctx, k, asset, addr, na, bondedUnits)
	if bondedUnits.Equal(totalUnits) {
		return
	}
	extra := totalUnits.Sub(bondedUnits)
	lp, err := k.GetLiquidityProvider(ctx, asset, addr)
	c.Assert(err, IsNil)
	pool, err := k.GetPool(ctx, asset)
	c.Assert(err, IsNil)
	lp.Units = lp.Units.Add(extra)
	pool.BalanceCacao = pool.BalanceCacao.Add(extra)
	pool.BalanceAsset = pool.BalanceAsset.Add(extra)
	pool.LPUnits = pool.LPUnits.Add(extra)
	c.Assert(k.SetPool(ctx, pool), IsNil)
	k.SetLiquidityProvider(ctx, lp)
}

func (HandlerReBondSuite) TestReBondHandlerValidate(c *C) {
	ctx, k, nodeAccount, asset := setupRebondTestBase(c)

	address1 := GetRandomBech32Addr()
	address2 := GetRandomBech32Addr()
	address3 := GetRandomBech32Addr()

	// address2: 150 total, 100 bonded -> 50 free, so it can receive 15+5+30=50 from address1 and match expected 115/120/150
	bondProviders, err := k.GetBondProviders(ctx, nodeAccount.NodeAddress)
	c.Assert(err, IsNil)
	bondProviders.Providers = append(bondProviders.Providers, NewBondProvider(address2))
	c.Assert(k.SetBondProviders(ctx, bondProviders), IsNil)
	setupRebondLP(c, ctx, k, asset, common.Address(address2.String()), nodeAccount, cosmos.NewUint(150*common.One), cosmos.NewUint(100*common.One))

	handler := NewReBondHandler(NewDummyMgrWithKeeper(k))

	txIn := common.NewTx(
		GetRandomTxHash(),
		GetRandomETHAddress(),
		GetRandomETHAddress(),
		common.Coins{
			common.NewCoin(common.BaseAsset(), cosmos.ZeroUint()),
		},
		common.Gas{
			common.NewCoin(common.ETHAsset, cosmos.NewUint(10000)),
		},
		"",
	)

	// rebond 1 unit from address1 to address2 -> fail because address1 is not whitelisted yet
	msg := NewMsgReBond(txIn, nodeAccount.NodeAddress, address2, address1, asset, cosmos.NewUint(common.One))
	_, err = handler.Run(ctx, msg)
	c.Assert(err, NotNil)

	// Whitelist address1
	bondProviders, err = k.GetBondProviders(ctx, nodeAccount.NodeAddress)
	c.Assert(err, IsNil)
	bondProviders.Providers = append(bondProviders.Providers, NewBondProvider(address1))
	c.Assert(k.SetBondProviders(ctx, bondProviders), IsNil)

	// rebond 1 unit from address1 to address2 -> fail because address1 has no LP bond yet
	msg = NewMsgReBond(txIn, nodeAccount.NodeAddress, address2, address1, asset, cosmos.NewUint(common.One))
	_, err = handler.Run(ctx, msg)
	c.Assert(err, NotNil)

	// Bond 50 units from address1 (create LP for address1)
	setupRebondLP(c, ctx, k, asset, common.Address(address1.String()), nodeAccount, cosmos.NewUint(50*common.One), cosmos.NewUint(50*common.One))

	// rebond 15 units from address1 to address2
	msg = NewMsgReBond(txIn, nodeAccount.NodeAddress, address2, address1, asset, cosmos.NewUint(15*common.One))
	_, err = handler.Run(ctx, msg)
	c.Assert(err, IsNil)

	lp1, err := k.GetLiquidityProvider(ctx, asset, common.Address(address1.String()))
	c.Assert(err, IsNil)
	lp2, err := k.GetLiquidityProvider(ctx, asset, common.Address(address2.String()))
	c.Assert(err, IsNil)
	c.Assert(lp1.GetUnitsBondedToNode(nodeAccount.NodeAddress).Uint64(), Equals, uint64(35*common.One))
	c.Assert(lp2.GetUnitsBondedToNode(nodeAccount.NodeAddress).Uint64(), Equals, uint64(115*common.One))

	haltRebond := k.GetConfigInt64(ctx, constants.HaltRebond)
	c.Assert(haltRebond, Equals, int64(0))

	k.SetMimir(ctx, "HaltRebond", 1)

	haltRebond = k.GetConfigInt64(ctx, constants.HaltRebond)
	c.Assert(haltRebond, Equals, int64(1))

	// rebond 5 units from address1 to address2 -> fail because mimir disabled
	msg = NewMsgReBond(txIn, nodeAccount.NodeAddress, address2, address1, asset, cosmos.NewUint(5*common.One))
	_, err = handler.Run(ctx, msg)
	c.Assert(err, NotNil)

	k.SetMimir(ctx, "HaltRebond", 0)

	// rebond 5 units from address1 to address2 -> ok, enabled again
	msg = NewMsgReBond(txIn, nodeAccount.NodeAddress, address2, address1, asset, cosmos.NewUint(5*common.One))
	_, err = handler.Run(ctx, msg)
	c.Assert(err, IsNil)

	lp1, err = k.GetLiquidityProvider(ctx, asset, common.Address(address1.String()))
	c.Assert(err, IsNil)
	lp2, err = k.GetLiquidityProvider(ctx, asset, common.Address(address2.String()))
	c.Assert(err, IsNil)
	c.Assert(lp1.GetUnitsBondedToNode(nodeAccount.NodeAddress).Uint64(), Equals, uint64(30*common.One))
	c.Assert(lp2.GetUnitsBondedToNode(nodeAccount.NodeAddress).Uint64(), Equals, uint64(120*common.One))

	// rebond 50 units from node address to address1 -> fail, node address is not allowed to rebond
	msg = NewMsgReBond(txIn, nodeAccount.NodeAddress, address1, nodeAccount.NodeAddress, asset, cosmos.NewUint(50*common.One))
	_, err = handler.Run(ctx, msg)
	c.Assert(err, NotNil)

	// rebond remaining 30 units from address1 to address2 (exact amount)
	msg = NewMsgReBond(txIn, nodeAccount.NodeAddress, address2, address1, asset, cosmos.NewUint(30*common.One))
	_, err = handler.Run(ctx, msg)
	c.Assert(err, IsNil)

	bondProviders, err = k.GetBondProviders(ctx, nodeAccount.NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(bondProviders.Has(address1), Equals, false)
	lp2, err = k.GetLiquidityProvider(ctx, asset, common.Address(address2.String()))
	c.Assert(err, IsNil)
	c.Assert(lp2.GetUnitsBondedToNode(nodeAccount.NodeAddress).Uint64(), Equals, uint64(150*common.One))

	// Whitelist address1 again; address1's LP still has 50 units (0 bonded). Add 30 free units so it can receive 4×20 in the loop.
	bondProviders.Providers = append(bondProviders.Providers, NewBondProvider(address1))
	c.Assert(k.SetBondProviders(ctx, bondProviders), IsNil)
	lp1, err = k.GetLiquidityProvider(ctx, asset, common.Address(address1.String()))
	c.Assert(err, IsNil)
	pool, err := k.GetPool(ctx, asset)
	c.Assert(err, IsNil)
	extra := cosmos.NewUint(30 * common.One)
	lp1.Units = lp1.Units.Add(extra)
	pool.BalanceCacao = pool.BalanceCacao.Add(extra)
	pool.BalanceAsset = pool.BalanceAsset.Add(extra)
	pool.LPUnits = pool.LPUnits.Add(extra)
	c.Assert(k.SetPool(ctx, pool), IsNil)
	k.SetLiquidityProvider(ctx, lp1)

	// rebond should be allowed on any node status
	for _, status := range []NodeStatus{
		NodeStandby,
		NodeReady,
		NodeActive,
		NodeDisabled,
	} {
		nodeAccount, err = k.GetNodeAccount(ctx, nodeAccount.NodeAddress)
		c.Assert(err, IsNil)

		nodeAccount.Status = status
		c.Assert(k.SetNodeAccount(ctx, nodeAccount), IsNil)

		msg = NewMsgReBond(txIn, nodeAccount.NodeAddress, address1, address2, asset, cosmos.NewUint(20*common.One))
		_, err = handler.Run(ctx, msg)
		c.Assert(err, IsNil)
	}

	lp1, err = k.GetLiquidityProvider(ctx, asset, common.Address(address1.String()))
	c.Assert(err, IsNil)
	lp2, err = k.GetLiquidityProvider(ctx, asset, common.Address(address2.String()))
	c.Assert(err, IsNil)
	c.Assert(lp1.GetUnitsBondedToNode(nodeAccount.NodeAddress).Uint64(), Equals, uint64(80*common.One))
	c.Assert(lp2.GetUnitsBondedToNode(nodeAccount.NodeAddress).Uint64(), Equals, uint64(70*common.One))

	// address1 has 80 bonded (0 free); add 70 free units so it can receive the full 70 rebond
	lp1, err = k.GetLiquidityProvider(ctx, asset, common.Address(address1.String()))
	c.Assert(err, IsNil)
	pool, err = k.GetPool(ctx, asset)
	c.Assert(err, IsNil)
	extra = cosmos.NewUint(70 * common.One)
	lp1.Units = lp1.Units.Add(extra)
	pool.BalanceCacao = pool.BalanceCacao.Add(extra)
	pool.BalanceAsset = pool.BalanceAsset.Add(extra)
	pool.LPUnits = pool.LPUnits.Add(extra)
	c.Assert(k.SetPool(ctx, pool), IsNil)
	k.SetLiquidityProvider(ctx, lp1)

	// rebond all 70 units from address2 to address1
	msg = NewMsgReBond(txIn, nodeAccount.NodeAddress, address1, address2, asset, cosmos.NewUint(70*common.One))
	_, err = handler.Run(ctx, msg)
	c.Assert(err, IsNil)

	lp1, err = k.GetLiquidityProvider(ctx, asset, common.Address(address1.String()))
	c.Assert(err, IsNil)
	bondProviders, err = k.GetBondProviders(ctx, nodeAccount.NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(lp1.GetUnitsBondedToNode(nodeAccount.NodeAddress).Uint64(), Equals, uint64(150*common.One))
	c.Assert(bondProviders.Has(address2), Equals, false)

	// rebond 1 unit from address1 to address2 -> fail: address2 is not whitelisted anymore
	msg = NewMsgReBond(txIn, nodeAccount.NodeAddress, address2, address1, asset, cosmos.NewUint(common.One))
	_, err = handler.Run(ctx, msg)
	c.Assert(err, NotNil)

	// rebond 1 unit from address1 to address3, signed by address2 -> fail (address2 has no bond)
	msg = NewMsgReBond(txIn, nodeAccount.NodeAddress, address3, address2, asset, cosmos.NewUint(common.One))
	_, err = handler.Run(ctx, msg)
	c.Assert(err, NotNil)

	// Whitelist address3 and give them an LP with 1 free unit so they can receive rebond
	bondProviders.Providers = append(bondProviders.Providers, NewBondProvider(address3))
	c.Assert(k.SetBondProviders(ctx, bondProviders), IsNil)
	setupRebondLP(c, ctx, k, asset, common.Address(address3.String()), nodeAccount, cosmos.NewUint(2*common.One), cosmos.NewUint(common.One))

	// rebond 1 unit from address1 to address3
	msg = NewMsgReBond(txIn, nodeAccount.NodeAddress, address3, address1, asset, cosmos.NewUint(common.One))
	_, err = handler.Run(ctx, msg)
	c.Assert(err, IsNil)

	lp1, err = k.GetLiquidityProvider(ctx, asset, common.Address(address1.String()))
	c.Assert(err, IsNil)
	lp3, err := k.GetLiquidityProvider(ctx, asset, common.Address(address3.String()))
	c.Assert(err, IsNil)
	got1 := lp1.GetUnitsBondedToNode(nodeAccount.NodeAddress)
	exp1 := cosmos.NewUint(149 * common.One)
	c.Assert(got1.Uint64(), Equals, uint64(149*common.One), Commentf("address1 bonded units: got %s, expected %s", got1.String(), exp1.String()))
	got3 := lp3.GetUnitsBondedToNode(nodeAccount.NodeAddress)
	exp3 := cosmos.NewUint(2 * common.One) // address3 had 1 from setup + 1 rebonded from address1
	c.Assert(got3.Uint64(), Equals, uint64(2*common.One), Commentf("address3 bonded units: got %s, expected %s", got3.String(), exp3.String()))

	nodeAccount, err = k.GetNodeAccount(ctx, nodeAccount.NodeAddress)
	c.Assert(err, IsNil)

	// node bond didn't change
	c.Assert(nodeAccount.Bond.Uint64(), Equals, uint64(250*common.One))
}

func (HandlerReBondSuite) TestReBondHandlerFaultyMsg(c *C) {
	ctx, k := setupKeeperForTest(c)

	nodeAccount := GetRandomValidatorNode(NodeStandby)
	c.Assert(k.SetNodeAccount(ctx, nodeAccount), IsNil)

	vault := GetRandomVault()
	c.Assert(k.SetVault(ctx, vault), IsNil)

	FundModule(c, ctx, k, BondName, nodeAccount.Bond.Uint64())

	handler := NewReBondHandler(NewDummyMgrWithKeeper(k))

	asset := common.BNBAsset
	testMsgs := []MsgReBond{
		{
			TxIn:                   GetRandomTx(),
			NodeAddress:            nil,
			NewBondProviderAddress: GetRandomBech32Addr(),
			Signer:                 nodeAccount.NodeAddress,
			Asset:                  asset,
			Units:                  cosmos.NewUint(1),
		},
		{
			TxIn:                   GetRandomTx(),
			NodeAddress:            GetRandomBech32Addr(),
			NewBondProviderAddress: nil,
			Signer:                 nodeAccount.NodeAddress,
			Asset:                  asset,
			Units:                  cosmos.NewUint(1),
		},
		{
			TxIn:                   GetRandomTx(),
			NodeAddress:            GetRandomBech32Addr(),
			NewBondProviderAddress: GetRandomBech32Addr(),
			Signer:                 nodeAccount.NodeAddress,
			Asset:                  asset,
			Units:                  cosmos.ZeroUint(),
		},
		{
			TxIn:                   GetRandomTx(),
			NodeAddress:            GetRandomBech32Addr(),
			NewBondProviderAddress: GetRandomBech32Addr(),
			Signer:                 nil,
			Asset:                  asset,
			Units:                  cosmos.NewUint(1),
		},
	}

	for _, msg := range testMsgs {
		_, err := handler.Run(ctx, &msg)
		c.Assert(err, NotNil)
	}
}

// TestReBondHandlerPaysProviderRewardBeforeRemoval ensures that when a full rebond
// removes the old provider (remaining bond zero), any pending bond provider reward
// is paid out before the provider record is removed.
func (HandlerReBondSuite) TestReBondHandlerPaysProviderRewardBeforeRemoval(c *C) {
	ctx, k, nodeAccount, asset := setupRebondTestBase(c)
	rewardAmount := cosmos.NewUint(50 * common.One)
	FundModule(c, ctx, k, BondName, rewardAmount.Uint64()) // extra for reward payout

	address1 := GetRandomBech32Addr()
	address2 := GetRandomBech32Addr()

	bondProviders, err := k.GetBondProviders(ctx, nodeAccount.NodeAddress)
	c.Assert(err, IsNil)
	bondProviders.Providers = append(bondProviders.Providers, NewBondProvider(address2))
	p1 := NewBondProvider(address1)
	p1.Reward = &rewardAmount
	bondProviders.Providers = append(bondProviders.Providers, p1)
	c.Assert(k.SetBondProviders(ctx, bondProviders), IsNil)

	// address2: 100 units total, 50 bonded -> 50 free, so it can receive the 50-unit rebond from address1
	setupRebondLP(c, ctx, k, asset, common.Address(address2.String()), nodeAccount, cosmos.NewUint(100*common.One), cosmos.NewUint(50*common.One))
	setupRebondLP(c, ctx, k, asset, common.Address(address1.String()), nodeAccount, cosmos.NewUint(50*common.One), cosmos.NewUint(50*common.One))

	balanceBefore := cosmos.NewUint(k.GetBalance(ctx, address1).AmountOf(common.BaseAsset().Native()).Uint64())
	c.Assert(balanceBefore.IsZero(), Equals, true)

	handler := NewReBondHandler(NewDummyMgrWithKeeper(k))
	txIn := common.NewTx(
		GetRandomTxHash(),
		GetRandomETHAddress(),
		GetRandomETHAddress(),
		common.Coins{common.NewCoin(common.BaseAsset(), cosmos.ZeroUint())},
		common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(10000))},
		"",
	)
	// Full rebond: all 50 units from address1 to address2 -> address1 removed after reward payout
	msg := NewMsgReBond(txIn, nodeAccount.NodeAddress, address2, address1, asset, cosmos.NewUint(50*common.One))
	_, err = handler.Run(ctx, msg)
	c.Assert(err, IsNil)

	bondProviders, err = k.GetBondProviders(ctx, nodeAccount.NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(bondProviders.Has(address1), Equals, false)

	balanceAfter := cosmos.NewUint(k.GetBalance(ctx, address1).AmountOf(common.BaseAsset().Native()).Uint64())
	c.Assert(balanceAfter.Uint64(), Equals, rewardAmount.Uint64(), Commentf("address1 should have received bond provider reward %s", rewardAmount.String()))
}

// TestReBondHandlerRejectsWhenNewProviderHasInsufficientFreeUnits ensures rebond fails when
// the new bond provider has an LP position but insufficient free (unbonded) units to receive the rebond.
func (HandlerReBondSuite) TestReBondHandlerRejectsWhenNewProviderHasInsufficientFreeUnits(c *C) {
	ctx, k, nodeAccount, asset := setupRebondTestBase(c)

	address1 := GetRandomBech32Addr()
	address2 := GetRandomBech32Addr()

	bondProviders, err := k.GetBondProviders(ctx, nodeAccount.NodeAddress)
	c.Assert(err, IsNil)
	bondProviders.Providers = append(bondProviders.Providers, NewBondProvider(address1), NewBondProvider(address2))
	c.Assert(k.SetBondProviders(ctx, bondProviders), IsNil)

	setupRebondLP(c, ctx, k, asset, common.Address(address1.String()), nodeAccount, cosmos.NewUint(50*common.One), cosmos.NewUint(50*common.One))
	// address2: 100 units all bonded -> 0 free units, so rebond to address2 must fail
	setupRebondLP(c, ctx, k, asset, common.Address(address2.String()), nodeAccount, cosmos.NewUint(100*common.One), cosmos.NewUint(100*common.One))

	handler := NewReBondHandler(NewDummyMgrWithKeeper(k))
	txIn := common.NewTx(
		GetRandomTxHash(),
		GetRandomETHAddress(),
		GetRandomETHAddress(),
		common.Coins{common.NewCoin(common.BaseAsset(), cosmos.ZeroUint())},
		common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(10000))},
		"",
	)
	// Rebond 10 units from address1 to address2; address2 has 0 free units -> must fail
	msg := NewMsgReBond(txIn, nodeAccount.NodeAddress, address2, address1, asset, cosmos.NewUint(10*common.One))
	_, err = handler.Run(ctx, msg)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "insufficient free LP units"), Equals, true)

	// State unchanged: address1 still has 50 bonded, address2 still has 100 bonded (assert keeper read before state)
	lp1, err := k.GetLiquidityProvider(ctx, asset, common.Address(address1.String()))
	c.Assert(err, IsNil)
	lp2, err := k.GetLiquidityProvider(ctx, asset, common.Address(address2.String()))
	c.Assert(err, IsNil)
	c.Assert(lp1.GetUnitsBondedToNode(nodeAccount.NodeAddress).Uint64(), Equals, uint64(50*common.One))
	c.Assert(lp2.GetUnitsBondedToNode(nodeAccount.NodeAddress).Uint64(), Equals, uint64(100*common.One))
}

func (HandlerReBondSuite) TestReBondSetsBondedFlag(c *C) {
	testReBondBondedFlag(c, func(h *ReBondHandler, ctx cosmos.Context, msg MsgReBond) error {
		return h.handleV134(ctx, msg)
	}, true)
}

// TestReBondV129KeepsBondedFlag pins the shipped V129 behavior: the rebond
// target's Bonded flag is left unchanged, so historical replay is identical.
func (HandlerReBondSuite) TestReBondV129KeepsBondedFlag(c *C) {
	testReBondBondedFlag(c, func(h *ReBondHandler, ctx cosmos.Context, msg MsgReBond) error {
		return h.handleV129(ctx, msg)
	}, false)
}

func testReBondBondedFlag(c *C, handle func(*ReBondHandler, cosmos.Context, MsgReBond) error, expectBonded bool) {
	ctx, k, nodeAccount, asset := setupRebondTestBase(c)

	oldAddr := GetRandomBech32Addr()
	newAddr := GetRandomBech32Addr()

	bondProviders, err := k.GetBondProviders(ctx, nodeAccount.NodeAddress)
	c.Assert(err, IsNil)
	bondProviders.Providers = append(bondProviders.Providers, NewBondProvider(oldAddr), NewBondProvider(newAddr))
	bondProviders.BondLiquidity(oldAddr)
	c.Assert(k.SetBondProviders(ctx, bondProviders), IsNil)

	setupRebondLP(c, ctx, k, asset, common.Address(oldAddr.String()), nodeAccount, cosmos.NewUint(50*common.One), cosmos.NewUint(50*common.One))
	setupRebondLP(c, ctx, k, asset, common.Address(newAddr.String()), nodeAccount, cosmos.NewUint(100*common.One), cosmos.NewUint(50*common.One))

	// newAddr starts with Bonded=false
	bp, err := k.GetBondProviders(ctx, nodeAccount.NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(bp.Get(newAddr).Bonded, Equals, false)

	// bond before rebond: CalcNodeLiquidityBond excludes newAddr (Bonded=false)
	bondBefore, err := k.CalcNodeLiquidityBond(ctx, nodeAccount)
	c.Assert(err, IsNil)

	handler := NewReBondHandler(NewDummyMgrWithKeeper(k))
	txIn := common.NewTx(
		GetRandomTxHash(),
		GetRandomETHAddress(),
		GetRandomETHAddress(),
		common.Coins{common.NewCoin(common.BaseAsset(), cosmos.ZeroUint())},
		common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(10000))},
		"",
	)

	msg := NewMsgReBond(txIn, nodeAccount.NodeAddress, newAddr, oldAddr, asset, cosmos.NewUint(20*common.One))
	c.Assert(handler.validate(ctx, *msg), IsNil)
	c.Assert(handle(handler, ctx, *msg), IsNil)

	bp, err = k.GetBondProviders(ctx, nodeAccount.NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(bp.Get(newAddr).Bonded, Equals, expectBonded)
	if !expectBonded {
		return
	}

	// CalcNodeLiquidityBond must now include newAddr's bond
	bondAfter, err := k.CalcNodeLiquidityBond(ctx, nodeAccount)
	c.Assert(err, IsNil)
	c.Assert(bondAfter.GT(bondBefore), Equals, true,
		Commentf("node bond must increase after rebond includes new provider: before=%s after=%s", bondBefore, bondAfter))
}
