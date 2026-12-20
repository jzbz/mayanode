package mayachain

import (
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type BCHSuite struct{}

var _ = Suite(&BCHSuite{})

// Enforcement cannot be switched off again from outside package common. Every
// gated chain activates at 1.136.0, so 999.0.0 behaves like enforcement off.
func (s *BCHSuite) SetUpTest(c *C) {
	common.SetNetworkVersion(semver.MustParse("999.0.0"))
}

func (s *BCHSuite) TearDownTest(c *C) {
	common.SetNetworkVersion(semver.MustParse("999.0.0"))
}

const (
	// P2PKH CashAddr (mainnet, regtest) and the legacy base58 form of the same
	// hash, which is also a valid BTC address.
	bchCashAddrMain = "qzfuujzhpd2ugtp2lqt2a2aqdnlwzgj04cswjhml4x"
	bchCashAddrReg  = "qzfuujzhpd2ugtp2lqt2a2aqdnlwzgj04cwqq36m3u"
	bchLegacyAddr   = "1EUXSxuUVy2PC5enGXR1a3yxbEjNWMHuem"
	// BIP 173 P2WPKH addresses, mainnet and testnet
	btcBech32Main = "bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4"
	btcBech32Test = "tb1qw508d6qejxtdg4y5r3zarvary0c5xw7kxpjzsx"
)

func (s *BCHSuite) TestSupportChains(c *C) {
	c.Check(SUPPORT_CHAINS_VCURRENT.Has(common.BCHChain), Equals, true)
	c.Check(SUPPORT_CHAINS_V129.Has(common.BCHChain), Equals, false)
	c.Check(GetSupportChains(semver.MustParse("1.135.0")).Has(common.BCHChain), Equals, false)
	c.Check(GetSupportChains(semver.MustParse("1.136.0")).Has(common.BCHChain), Equals, true)
}

func (s *BCHSuite) TestGetRandomBCHAddress(c *C) {
	addr := GetRandomBCHAddress()
	c.Check(addr.IsChain(common.BCHChain, common.LatestVersion), Equals, true)
	c.Check(addr.GetChain(common.LatestVersion), Equals, common.BCHChain)
}

func bchAddLiquidityMsg(assetAddr common.Address) *MsgAddLiquidity {
	tx := common.NewTx(
		GetRandomTxHash(),
		GetRandomBCHAddress(),
		GetRandomBCHAddress(),
		common.Coins{common.NewCoin(common.BCHAsset, cosmos.NewUint(10*common.One))},
		common.Gas{common.NewCoin(common.BCHAsset, cosmos.NewUint(10000))},
		"+:BCH.BCH",
	)
	return NewMsgAddLiquidity(tx, common.BCHAsset, cosmos.ZeroUint(), cosmos.NewUint(10*common.One),
		GetRandomBaseAddress(), assetAddr, common.NoAddress, cosmos.ZeroUint(), GetRandomBech32Addr(), 1)
}

func bchAddLiquidityKeeper() *MockAddLiquidityKeeper {
	return &MockAddLiquidityKeeper{
		activeNodeAccount: GetRandomValidatorNode(NodeActive),
		currentPool: Pool{
			Asset:        common.BCHAsset,
			BalanceAsset: cosmos.NewUint(100 * common.One),
			BalanceCacao: cosmos.NewUint(100 * common.One),
			LPUnits:      cosmos.NewUint(100),
			Status:       PoolAvailable,
		},
		pol:        NewProtocolOwnedLiquidity(),
		polAddress: GetRandomBaseAddress(),
	}
}

// From 1.136.0 the asset address of a BCH LP must be a CashAddr. A legacy
// address (same bytes as BTC) would otherwise be stored and later route a
// withdraw through the swap path to BTC.BTC.
func (s *BCHSuite) TestAddLiquidityBCHAssetAddressV136(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.136.0"))
	mgr.K = bchAddLiquidityKeeper()
	handler := NewAddLiquidityHandler(mgr)

	cashAddr := GetRandomBCHAddress()
	c.Check(handler.validate(ctx, *bchAddLiquidityMsg(cashAddr)), IsNil)
	c.Check(handler.validate(ctx, *bchAddLiquidityMsg(common.Address(strings.ToUpper(cashAddr.String())))), IsNil)
	c.Check(handler.validate(ctx, *bchAddLiquidityMsg(common.NoAddress)), IsNil) // CACAO-only side

	for _, bad := range []common.Address{
		bchLegacyAddr,
		GetRandomBTCAddress(),
		common.Address("bitcoincash:" + bchCashAddrMain),
		GetRandomDASHAddress(),
	} {
		err := handler.validate(ctx, *bchAddLiquidityMsg(bad))
		c.Assert(err, NotNil, Commentf("%s", bad))
		c.Check(strings.Contains(err.Error(), "is not a BCH address"), Equals, true, Commentf("%s", err))
	}

	// A CashAddr of another network is not a BCH address of this network
	// (IsChain checks the network): a withdraw to it could never be signed.
	wrongBCH, wrongBTC := common.Address(bchCashAddrMain), common.Address(btcBech32Main)
	if common.CurrentChainNetwork == common.MainNet || common.CurrentChainNetwork == common.StageNet {
		wrongBCH, wrongBTC = bchCashAddrReg, btcBech32Test
	}
	err := handler.validate(ctx, *bchAddLiquidityMsg(wrongBCH))
	c.Assert(err, NotNil)
	c.Check(strings.Contains(err.Error(), "is not a BCH address"), Equals, true, Commentf("%s", err))

	// Other pools are untouched by the BCH check; the network check applies
	// to every chain.
	keeper := bchAddLiquidityKeeper()
	keeper.currentPool.Asset = common.BTCAsset
	mgr.K = keeper
	btcMsg := func(assetAddr common.Address) *MsgAddLiquidity {
		tx := common.NewTx(GetRandomTxHash(), GetRandomBTCAddress(), GetRandomBTCAddress(),
			common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(10*common.One))},
			common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(10000))}, "+:BTC.BTC")
		return NewMsgAddLiquidity(tx, common.BTCAsset, cosmos.ZeroUint(), cosmos.NewUint(10*common.One),
			GetRandomBaseAddress(), assetAddr, common.NoAddress, cosmos.ZeroUint(), GetRandomBech32Addr(), 1)
	}
	c.Check(handler.validate(ctx, *btcMsg(GetRandomBTCAddress())), IsNil)
	c.Check(wrongBTC.IsChain(common.BTCChain, semver.MustParse("1.136.0")), Equals, true)
	err = handler.validate(ctx, *btcMsg(wrongBTC))
	c.Assert(err, NotNil)
	c.Check(strings.Contains(err.Error(), "is not same network"), Equals, true, Commentf("%s", err))
}

// Before 1.136.0 the frozen validateV128 runs and has no BCH check.
func (s *BCHSuite) TestAddLiquidityBCHAssetAddressV135(c *C) {
	// built first: the 1.135.0 BeginBlock below deactivates BCH when another
	// test of this binary already enabled activation enforcement
	msg := bchAddLiquidityMsg(bchLegacyAddr)
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	mgr.K = bchAddLiquidityKeeper()
	handler := NewAddLiquidityHandler(mgr)
	c.Check(handler.validate(ctx, *msg), IsNil)
}

// Below 1.136.0 BCH is unknown, so its outbound memo limit is the default
// MaxMayaMemoSize, exactly as on a binary without BCH: a 100-byte memo passes
// at 1.135.0. From 1.136.0 the BCH limit (220) applies.
func (s *BCHSuite) TestOutboundMemoLengthBCHActivation(c *C) {
	makeMsg := func(memoLen int) (*MsgSwap, ObservedTx) {
		txID := GetRandomTxHash()
		suffix := strings.Repeat("a", memoLen-len("OUT:")-len(txID.String())-1)
		tx := common.NewTx(txID, GetRandomBTCAddress(), GetRandomBTCAddress(),
			common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))},
			common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(10000))},
			"=:BCH.BCH:"+bchCashAddrReg+"|"+suffix)
		msg := &MsgSwap{Tx: tx, TargetAsset: common.BCHAsset, Destination: bchCashAddrReg}
		observed := NewObservedTx(tx, 1, GetRandomPubKey(), 1)
		c.Assert(len(outboundMemo(observed.Tx.ID, observed.Tx.Memo)), Equals, memoLen)
		return msg, observed
	}
	msg100, tx100 := makeMsg(100)
	msg300, tx300 := makeMsg(300)

	common.EnableChainActivation()
	common.SetNetworkVersion(semver.MustParse("1.135.0"))
	c.Check(validateOutboundMemoLength(msg100, tx100), IsNil)
	c.Check(validateOutboundMemoLength(msg300, tx300), IsNil)

	common.SetNetworkVersion(semver.MustParse("1.136.0"))
	c.Check(validateOutboundMemoLength(msg100, tx100), IsNil)
	c.Check(validateOutboundMemoLength(msg300, tx300), NotNil)
}

func (s *BCHSuite) TestMigrateStoreV136BCHAliases(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	owner := GetRandomBech32Addr()
	valid := GetRandomBCHAddress()
	btc := GetRandomBTCAddress()

	names := []MAYAName{
		NewMAYAName("legacy", 1000, []MAYANameAlias{
			{Chain: common.BTCChain, Address: btc},
			{Chain: common.BCHChain, Address: bchLegacyAddr},
		}, common.EmptyAsset, owner, cosmos.ZeroUint(), nil),
		NewMAYAName("garbage", 1000, []MAYANameAlias{
			{Chain: common.Chain("bch"), Address: "not-an-address"},
		}, common.BCHAsset, owner, cosmos.ZeroUint(), nil),
		NewMAYAName("good", 1000, []MAYANameAlias{
			{Chain: common.BCHChain, Address: valid},
			{Chain: common.BTCChain, Address: btc},
		}, common.BCHAsset, owner, cosmos.ZeroUint(), nil),
		NewMAYAName("nobch", 1000, []MAYANameAlias{
			{Chain: common.BTCChain, Address: bchLegacyAddr}, // a BTC alias may be legacy
		}, common.BTCAsset, owner, cosmos.ZeroUint(), nil),
	}
	for _, mn := range names {
		k.SetMAYAName(ctx, mn)
	}

	migrateStoreV136BCHAliases(ctx, mgr)

	legacy, err := k.GetMAYAName(ctx, "legacy")
	c.Assert(err, IsNil)
	c.Check(legacy.Aliases, DeepEquals, []MAYANameAlias{{Chain: common.BTCChain, Address: btc}})

	garbage, err := k.GetMAYAName(ctx, "garbage")
	c.Assert(err, IsNil)
	c.Check(len(garbage.Aliases), Equals, 0)
	c.Check(garbage.PreferredAsset.IsEmpty(), Equals, true)

	good, err := k.GetMAYAName(ctx, "good")
	c.Assert(err, IsNil)
	c.Check(good.Aliases, DeepEquals, names[2].Aliases)
	c.Check(good.PreferredAsset.Equals(common.BCHAsset), Equals, true)

	nobch, err := k.GetMAYAName(ctx, "nobch")
	c.Assert(err, IsNil)
	c.Check(nobch.Aliases, DeepEquals, names[3].Aliases)
	c.Check(nobch.PreferredAsset.Equals(common.BTCAsset), Equals, true)

	// running it again changes nothing
	migrateStoreV136BCHAliases(ctx, mgr)
	again, err := k.GetMAYAName(ctx, "good")
	c.Assert(err, IsNil)
	c.Check(again.Aliases, DeepEquals, names[2].Aliases)
}

// Quotes never promise fewer than 6 BCH confirmations (the bifrost floor), and
// honour the BCH confirmation mimirs.
func (s *BCHSuite) TestQuoteInboundInfoBCHConfirmations(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	vault := NewVault(ctx.BlockHeight(), ActiveVault, AsgardVault, GetRandomPubKey(),
		common.Chains{common.BCHChain}.Strings(), []ChainContract{})
	c.Assert(k.SetVault(ctx, vault), IsNil)
	c.Assert(k.SetNodeAccount(ctx, GetRandomValidatorNode(NodeActive)), IsNil)

	confirmations := func(amount uint64) int64 {
		addr, _, conf, err := quoteInboundInfo(ctx, mgr, cosmos.NewUint(amount), common.BCHChain, common.BCHAsset)
		c.Assert(err, IsNil)
		c.Check(addr.IsChain(common.BCHChain, common.LatestVersion), Equals, true)
		return conf
	}

	c.Check(confirmations(1000), Equals, int64(6))              // floor
	c.Check(confirmations(1000*common.One), Equals, int64(320)) // 1000 / 3.125
	k.SetMimir(ctx, "MaxConfirmations-BCH", 72)                 // launch value
	c.Check(confirmations(1000*common.One), Equals, int64(72))  // capped
	k.SetMimir(ctx, "MaxConfirmations-BCH", 3)                  // below the floor
	c.Check(confirmations(1000*common.One), Equals, int64(6))   // floor wins
	k.SetMimir(ctx, "MaxConfirmations-BCH", 72)
	k.SetMimir(ctx, "ConfMultiplierBasisPoints-BCH", 5000)   // launch value
	c.Check(confirmations(30*common.One), Equals, int64(20)) // ceil(30 / (3.125 * 0.5))
}

// A swap memo's refund address is used for a refund only when it is a BCH
// address of this network. A CashAddr of another network parses, but the
// signer could not pay it and the outbound would stay in the queue: the
// refund goes to the sender instead.
func (s *BCHSuite) TestRefundBCHRefundAddressOtherNetwork(c *C) {
	w := getHandlerTestWrapper(c, 1, true, false)
	c.Assert(w.keeper.SetPool(w.ctx, Pool{
		Asset:        common.BCHAsset,
		BalanceCacao: cosmos.NewUint(100 * common.One),
		BalanceAsset: cosmos.NewUint(100 * common.One),
		Status:       PoolAvailable,
	}), IsNil)
	c.Assert(w.keeper.SaveNetworkFee(w.ctx, common.BCHChain, NewNetworkFee(common.BCHChain, 1000, 2)), IsNil)
	vault := GetRandomVault()
	c.Assert(w.keeper.SetVault(w.ctx, vault), IsNil)

	sender, refund := GetRandomBCHAddress(), GetRandomBCHAddress()
	otherNetwork := common.Address(bchCashAddrMain)
	if common.CurrentChainNetwork == common.MainNet || common.CurrentChainNetwork == common.StageNet {
		otherNetwork = bchCashAddrReg
	}
	c.Assert(otherNetwork.IsChain(common.BCHChain, w.mgr.GetVersion()), Equals, false)
	c.Assert(refund.IsChain(common.BCHChain, w.mgr.GetVersion()), Equals, true)

	for i, tc := range []struct {
		refund, want common.Address
	}{
		{refund, refund},
		{otherNetwork, sender},
	} {
		comment := Commentf("refund address %s", tc.refund)
		txin := NewObservedTx(
			common.Tx{
				ID:          GetRandomTxHash(),
				Chain:       common.BCHChain,
				Coins:       common.Coins{common.NewCoin(common.BCHAsset, cosmos.NewUint(common.One))},
				Memo:        "=:BTC.BTC:" + GetRandomBTCAddress().String() + "/" + tc.refund.String(),
				FromAddress: sender,
				ToAddress:   GetRandomBCHAddress(),
				Gas:         common.Gas{common.NewCoin(common.BCHAsset, cosmos.NewUint(10000))},
			},
			1024,
			vault.PubKey, 1024,
		)
		c.Assert(refundTx(w.ctx, txin, w.mgr, 0, "refund", ""), IsNil, comment)
		items, err := w.mgr.TxOutStore().GetOutboundItems(w.ctx)
		c.Assert(err, IsNil)
		c.Assert(items, HasLen, i+1, comment)
		c.Check(items[i].Chain, Equals, common.BCHChain, comment)
		c.Check(items[i].ToAddress, Equals, tc.want, comment)
	}
}

// A MAYAName BCH alias must be a BCH address of this network: one of another
// network is rejected as for any address of another chain.
func (s *BCHSuite) TestMAYANameBCHAliasNetwork(c *C) {
	otherNetwork := common.Address(bchCashAddrMain)
	if common.CurrentChainNetwork == common.MainNet || common.CurrentChainNetwork == common.StageNet {
		otherNetwork = bchCashAddrReg
	}
	version := semver.MustParse("1.136.0")
	msg := func(addr common.Address) *MsgManageMAYAName {
		return NewMsgManageMAYAName("bchname", common.BCHChain, addr, common.NewCoin(common.BaseAsset(), cosmos.NewUint(common.One)),
			0, common.EmptyAsset, cosmos.ZeroUint(), nil, nil, GetRandomBech32Addr(), GetRandomBech32Addr())
	}
	c.Check(msg(GetRandomBCHAddress()).ValidateBasicV135(version), IsNil)
	err := msg(otherNetwork).ValidateBasicV135(version)
	c.Assert(err, NotNil)
	c.Check(strings.Contains(err.Error(), "address and chain must match"), Equals, true, Commentf("%s", err))
}
