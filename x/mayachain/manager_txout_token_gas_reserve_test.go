package mayachain

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type TxOutTokenGasReserveSuite struct{}

var _ = Suite(&TxOutTokenGasReserveSuite{})

// SetUpSuite sets the address prefixes before any vault key is made, since
// some tests build vaults before setupManagerForTest.
func (s *TxOutTokenGasReserveSuite) SetUpSuite(c *C) {
	SetupConfigForTest()
}

var (
	tokenGasReserveV135 = semver.MustParse("1.135.0")
	tokenGasReserveV136 = semver.MustParse("1.136.0")
)

// tokenGasReserveTo is the outbound destination. GetRandomETHAddress and
// GetRandomVault seed their randomness with the time, so calls in the same
// nanosecond return the same key: a random destination could equal a vault's
// address, and the vault would then be skipped.
const tokenGasReserveTo = common.Address("0x00000000000000000000000000000000000dead0")

var tokenGasReserveSeen = map[common.PubKey]bool{}

// tokenGasReserveVault returns GetRandomVault with a pubkey no earlier call
// returned.
func tokenGasReserveVault() Vault {
	for {
		v := GetRandomVault()
		if !tokenGasReserveSeen[v.PubKey] {
			tokenGasReserveSeen[v.PubKey] = true
			return v
		}
	}
}

func tokenGasReserveUSDT(c *C) common.Asset {
	usdt, err := common.NewAsset("ETH.USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7")
	c.Assert(err, IsNil)
	return usdt
}

// tokenGasReserveVaults returns a vault holding 100 ETH and 1000 USDT and a
// vault holding only ethInGasOnly ETH.
func tokenGasReserveVaults(usdt common.Asset, ethInGasOnly uint64) (Vault, Vault) {
	withTokens := tokenGasReserveVault()
	withTokens.Coins = common.Coins{
		common.NewCoin(common.ETHAsset, cosmos.NewUint(100*common.One)),
		common.NewCoin(usdt, cosmos.NewUint(1000*common.One)),
	}
	gasOnly := tokenGasReserveVault()
	gasOnly.Coins = common.Coins{
		common.NewCoin(common.ETHAsset, cosmos.NewUint(ethInGasOnly*common.One)),
	}
	return withTokens, gasOnly
}

func tokenGasReserveETHOut(amount cosmos.Uint) TxOutItem {
	return TxOutItem{
		Chain:     common.ETHChain,
		ToAddress: tokenGasReserveTo,
		InHash:    GetRandomTxHash(),
		Coin:      common.NewCoin(common.ETHAsset, amount),
	}
}

// discoverWithReserve runs vault selection as prepareTxOutItem does from
// 1.136.0: with tokenGasReserve above zero it uses
// discoverOutboundsWithTokenGasReserve (no other pending outbounds here, so
// both vault views are the same), otherwise discoverOutbounds.
func discoverWithReserve(c *C, tokenGasReserve int64, fee cosmos.Uint, maxGas common.Coin, toi TxOutItem, vaults Vaults) ([]TxOutItem, cosmos.Uint) {
	ctx, mgr := setupManagerForTest(c)
	tos := newTxOutStorageVCUR(mgr.Keeper(), mgr.GetConstants(), mgr.EventMgr(), mgr.GasMgr())
	if tokenGasReserve > 0 {
		return tos.discoverOutboundsWithTokenGasReserve(ctx, fee, maxGas, toi, vaults, vaults, tokenGasReserve)
	}
	return tos.discoverOutbounds(ctx, fee, maxGas, toi, vaults)
}

// TestDiscoverOutboundsTokenGasReserve proves that with the reserve on, a
// gas-asset outbound leaves reserve x MaxGas per token in a vault that holds
// tokens and spills the rest onto other vaults, and that it changes nothing
// when off or for token outbounds.
func (s *TxOutTokenGasReserveSuite) TestDiscoverOutboundsTokenGasReserve(c *C) {
	usdt := tokenGasReserveUSDT(c)
	maxGas := common.NewCoin(common.ETHAsset, cosmos.NewUint(common.One))
	fee := cosmos.NewUint(1000)

	// Off: the token vault pays 95 of its 100 ETH alone, as before.
	withTokens, gasOnly := tokenGasReserveVaults(usdt, 50)
	outputs, remaining := discoverWithReserve(c, 0, fee, maxGas, tokenGasReserveETHOut(cosmos.NewUint(95*common.One)), Vaults{withTokens, gasOnly})
	c.Assert(remaining.IsZero(), Equals, true)
	c.Assert(outputs, HasLen, 1)
	c.Check(outputs[0].VaultPubKey.Equals(withTokens.PubKey), Equals, true)
	c.Check(outputs[0].Coin.Amount.Equal(cosmos.NewUint(95*common.One)), Equals, true)

	// On (10): the token vault keeps 1 MaxGas for this outbound plus 10 for its
	// USDT, so it pays 89 and the gas-only vault pays the other 6.
	outputs, remaining = discoverWithReserve(c, 10, fee, maxGas, tokenGasReserveETHOut(cosmos.NewUint(95*common.One)), Vaults{withTokens, gasOnly})
	c.Assert(remaining.IsZero(), Equals, true)
	c.Assert(outputs, HasLen, 2)
	c.Check(outputs[0].VaultPubKey.Equals(withTokens.PubKey), Equals, true)
	c.Check(outputs[0].Coin.Amount.Equal(cosmos.NewUint(89*common.One)), Equals, true)
	c.Check(outputs[1].VaultPubKey.Equals(gasOnly.PubKey), Equals, true)
	c.Check(outputs[1].Coin.Amount.Equal(cosmos.NewUint(6*common.One)), Equals, true)

	// On, but the vaults cannot pay 95 with the reserve held back (89 + 2):
	// the reserve is dropped and the token vault pays it all, as before.
	withTokens, gasOnly = tokenGasReserveVaults(usdt, 3)
	outputs, remaining = discoverWithReserve(c, 10, fee, maxGas, tokenGasReserveETHOut(cosmos.NewUint(95*common.One)), Vaults{withTokens, gasOnly})
	c.Assert(remaining.IsZero(), Equals, true)
	c.Assert(outputs, HasLen, 1)
	c.Check(outputs[0].VaultPubKey.Equals(withTokens.PubKey), Equals, true)
	c.Check(outputs[0].Coin.Amount.Equal(cosmos.NewUint(95*common.One)), Equals, true)

	// On, but the reserve split would leave the gas-only vault a tail smaller
	// than the fee plus dust, which prepareTxOutItem drops after the inbound was
	// debited: the reserve is dropped and the token vault pays it all.
	withTokens, gasOnly = tokenGasReserveVaults(usdt, 50)
	tail := tokenGasReserveETHOut(cosmos.NewUint(89 * common.One).Add(fee.QuoUint64(2)))
	ctx, mgr := setupManagerForTest(c)
	tos := newTxOutStorageVCUR(mgr.Keeper(), mgr.GetConstants(), mgr.EventMgr(), mgr.GasMgr())
	split, _ := tos.allocateOutbounds(fee, maxGas, tail, Vaults{withTokens, gasOnly}, 10)
	c.Assert(split, HasLen, 2)
	c.Check(tos.hasUnpayableFragment(split, fee, common.ETHChain.DustThreshold()), Equals, true)
	outputs, remaining = tos.discoverOutboundsWithTokenGasReserve(ctx, fee, maxGas, tail, Vaults{withTokens, gasOnly}, Vaults{withTokens, gasOnly}, 10)
	c.Assert(remaining.IsZero(), Equals, true)
	c.Assert(outputs, HasLen, 1)
	c.Check(outputs[0].VaultPubKey.Equals(withTokens.PubKey), Equals, true)
	c.Check(outputs[0].Coin.Amount.Equal(tail.Coin.Amount), Equals, true)

	// A tail that clears the fee plus dust keeps the reserve split. ETH dust
	// is 0 on MAYANode and an output equal to the fee is dropped, so the
	// smallest such tail is fee + dust + 1.
	clearTail := fee.Add(common.ETHChain.DustThreshold()).AddUint64(1)
	tail = tokenGasReserveETHOut(cosmos.NewUint(89 * common.One).Add(clearTail))
	outputs, remaining = tos.discoverOutboundsWithTokenGasReserve(ctx, fee, maxGas, tail, Vaults{withTokens, gasOnly}, Vaults{withTokens, gasOnly}, 10)
	c.Assert(remaining.IsZero(), Equals, true)
	c.Assert(outputs, HasLen, 2)
	c.Check(outputs[1].VaultPubKey.Equals(gasOnly.PubKey), Equals, true)
	c.Check(outputs[1].Coin.Amount.Equal(clearTail), Equals, true)

	// A tail of exactly the fee (ETH dust is 0) falls back to one output.
	tail = tokenGasReserveETHOut(cosmos.NewUint(89 * common.One).Add(fee))
	outputs, remaining = tos.discoverOutboundsWithTokenGasReserve(ctx, fee, maxGas, tail, Vaults{withTokens, gasOnly}, Vaults{withTokens, gasOnly}, 10)
	c.Assert(remaining.IsZero(), Equals, true)
	c.Assert(outputs, HasLen, 1)
	c.Check(outputs[0].VaultPubKey.Equals(withTokens.PubKey), Equals, true)

	// On: a token outbound holds nothing back.
	tokenOut := tokenGasReserveETHOut(cosmos.ZeroUint())
	tokenOut.Coin = common.NewCoin(usdt, cosmos.NewUint(1000*common.One))
	outputs, remaining = discoverWithReserve(c, 10, fee, maxGas, tokenOut, Vaults{withTokens})
	c.Assert(remaining.IsZero(), Equals, true)
	c.Assert(outputs, HasLen, 1)
	c.Check(outputs[0].Coin.Amount.Equal(cosmos.NewUint(1000*common.One)), Equals, true)
}

// TestDiscoverOutboundsTokenGasReserveFallbackMatchesMimirOff proves that when
// the reserve pass cannot fill the outbound, the fallback selects exactly as
// with the Mimir off, even where that selection itself splits off a fragment
// below the fee.
func (s *TxOutTokenGasReserveSuite) TestDiscoverOutboundsTokenGasReserveFallbackMatchesMimirOff(c *C) {
	usdt := tokenGasReserveUSDT(c)
	maxGas := common.NewCoin(common.ETHAsset, cosmos.NewUint(common.One))
	fee := cosmos.NewUint(1000)
	// The token vault can give 99 ETH without the reserve and 89 with it, the
	// gas-only vault 2, so the reserve pass falls short and the fallback runs.
	// Asking for 99 + fee/2 leaves the gas-only vault a fee/2 fragment.
	toi := tokenGasReserveETHOut(cosmos.NewUint(99 * common.One).Add(fee.QuoUint64(2)))
	withTokens, gasOnly := tokenGasReserveVaults(usdt, 3)

	off, remaining := discoverWithReserve(c, 0, fee, maxGas, toi, Vaults{withTokens, gasOnly})
	c.Assert(remaining.IsZero(), Equals, true)
	c.Assert(off, HasLen, 2)
	c.Check(off[0].VaultPubKey.Equals(withTokens.PubKey), Equals, true)
	c.Check(off[1].VaultPubKey.Equals(gasOnly.PubKey), Equals, true)
	c.Check(off[1].Coin.Amount.Equal(fee.QuoUint64(2)), Equals, true)

	on, remaining := discoverWithReserve(c, 10, fee, maxGas, toi, Vaults{withTokens, gasOnly})
	c.Assert(remaining.IsZero(), Equals, true)
	c.Assert(on, DeepEquals, off)
}

// TestDiscoverOutboundsReserveFallbackMultiFragmentMatchesMimirOff is the
// multi-fragment case: two vaults whose whole balance less MaxGas is below the
// fee both take a fragment. The fallback leaves the split exactly as with the
// Mimir off and never gives an output more than its vault can pay.
func (s *TxOutTokenGasReserveSuite) TestDiscoverOutboundsReserveFallbackMultiFragmentMatchesMimirOff(c *C) {
	maxGas := common.NewCoin(common.ETHAsset, cosmos.NewUint(960000)) // 0.0096 ETH
	fee := cosmos.NewUint(1920000)                                    // 0.0192 ETH
	smallBalance := cosmos.NewUint(2870000)                           // 0.0287 ETH
	fragment := common.SafeSub(smallBalance, maxGas.Amount)           // 0.0191 ETH
	mainCapacity := common.SafeSub(cosmos.NewUint(100*common.One), maxGas.Amount)
	toi := tokenGasReserveETHOut(mainCapacity.Add(fragment.MulUint64(2))) // 100.0286 ETH
	vaults := Vaults{}
	for _, balance := range []cosmos.Uint{cosmos.NewUint(100 * common.One), smallBalance, smallBalance} {
		v := tokenGasReserveVault()
		v.Coins = common.Coins{common.NewCoin(common.ETHAsset, balance)}
		vaults = append(vaults, v)
	}

	off, remaining := discoverWithReserve(c, 0, fee, maxGas, toi, vaults)
	c.Assert(remaining.IsZero(), Equals, true)
	c.Assert(off, HasLen, 3)
	c.Check(off[0].Coin.Amount.Equal(mainCapacity), Equals, true)
	c.Check(off[1].Coin.Amount.Equal(fragment), Equals, true)
	c.Check(off[2].Coin.Amount.Equal(fragment), Equals, true)

	on, remaining := discoverWithReserve(c, 10, fee, maxGas, toi, vaults)
	c.Assert(remaining.IsZero(), Equals, true)
	c.Assert(on, DeepEquals, off)
}

func (s *TxOutTokenGasReserveSuite) TestNonGasTokenCount(c *C) {
	usdt := tokenGasReserveUSDT(c)
	usdc, err := common.NewAsset("ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48")
	c.Assert(err, IsNil)
	arbUSDC, err := common.NewAsset("ARB.USDC-0XAF88D065E77C8CC2239327C5EDB3A432268E5831")
	c.Assert(err, IsNil)
	vault := tokenGasReserveVault()
	vault.Coins = common.Coins{
		common.NewCoin(common.ETHAsset, cosmos.NewUint(common.One)),
		common.NewCoin(usdt, cosmos.NewUint(common.One)),
		common.NewCoin(usdc, cosmos.ZeroUint()),
		common.NewCoin(common.AETHAsset, cosmos.NewUint(common.One)),
		common.NewCoin(arbUSDC, cosmos.NewUint(common.One)),
		common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)),
	}
	tos := newTxOutStorageVCUR(keeper.KVStoreDummy{}, constants.GetConstantValues(tokenGasReserveV136), nil, nil)
	c.Check(tos.nonGasTokenCount(vault, common.ETHChain), Equals, uint64(1))
	c.Check(tos.nonGasTokenCount(vault, common.ARBChain), Equals, uint64(1))
	c.Check(tos.nonGasTokenCount(vault, common.BTCChain), Equals, uint64(0))
	c.Check(tos.nonGasTokenCount(vault, common.KUJIChain), Equals, uint64(0))
}

// TestVaultTokenGasReserveConstant proves the constant is registered and
// defaults to 0 (off), so the reserve runs only when a Mimir sets it.
func (s *TxOutTokenGasReserveSuite) TestVaultTokenGasReserveConstant(c *C) {
	c.Check(constants.VaultTokenGasReserve.String(), Equals, "VaultTokenGasReserve")
	c.Check(constants.GetConstantValues(tokenGasReserveV136).GetInt64Value(constants.VaultTokenGasReserve), Equals, int64(0))
	c.Check(constants.GetConstantValues(semver.MustParse("1.129.0")).GetInt64Value(constants.VaultTokenGasReserve), Equals, int64(0))
}

// tokenGasReservePrepare sets up two ETH vaults (and pools for ETH and USDT),
// optionally queues an ETH outbound that commits all of the first vault's gas,
// then runs prepareTxOutItem for toi at version. mimir < 0 leaves the Mimir
// unset, so the constant default applies.
type tokenGasReservePrepareResult struct {
	first, second Vault
	outputs       []TxOutItem
	err           error
}

func tokenGasReservePrepare(c *C, version semver.Version, mimir int64, firstCoins, secondCoins common.Coins, queueGasOnFirst bool, toi func(inHash common.TxID, maxGas common.Coin) TxOutItem) tokenGasReservePrepareResult {
	usdt := tokenGasReserveUSDT(c)
	w := getHandlerTestWrapper(c, 1, true, true)
	k := keeper.AtVersion(w.keeper, version)
	c.Assert(k.GetVersion().Equals(version), Equals, true)
	if mimir >= 0 {
		k.SetMimir(w.ctx, constants.VaultTokenGasReserve.String(), mimir)
	}
	for _, asset := range []common.Asset{common.ETHAsset, usdt} {
		pool := NewPool()
		pool.Asset = asset
		pool.Status = PoolAvailable
		pool.BalanceAsset = cosmos.NewUint(100000 * common.One)
		pool.BalanceCacao = cosmos.NewUint(100000 * common.One)
		pool.LPUnits = cosmos.NewUint(100000 * common.One)
		c.Assert(k.SetPool(w.ctx, pool), IsNil)
	}

	// Any active vault left by the wrapper must not take the outbound.
	existing, err := k.GetAsgardVaultsByStatus(w.ctx, ActiveVault)
	c.Assert(err, IsNil)
	for _, v := range existing {
		v.Status = InactiveVault
		c.Assert(k.SetVault(w.ctx, v), IsNil)
	}

	first := tokenGasReserveVault()
	first.Chains = common.Chains{common.ETHChain}.Strings()
	first.Coins = firstCoins
	c.Assert(k.SetVault(w.ctx, first), IsNil)
	second := tokenGasReserveVault()
	second.Chains = common.Chains{common.ETHChain}.Strings()
	second.Coins = secondCoins
	c.Assert(k.SetVault(w.ctx, second), IsNil)

	if queueGasOnFirst {
		// All of first's ETH is committed to a queued ETH outbound.
		eth := first.GetCoin(common.ETHAsset).Amount
		c.Assert(k.AppendTxOut(w.ctx, w.ctx.BlockHeight(), TxOutItem{
			Chain:       common.ETHChain,
			ToAddress:   GetRandomETHAddress(),
			VaultPubKey: first.PubKey,
			InHash:      GetRandomTxHash(),
			Coin:        common.NewCoin(common.ETHAsset, common.SafeSub(eth, cosmos.NewUint(common.One))),
			MaxGas:      common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(common.One))},
		}), IsNil)
	}

	inTxID := GetRandomTxHash()
	k.SetObservedTxInVoter(w.ctx, NewObservedTxVoter(inTxID, ObservedTxs{
		ObservedTx{
			Tx:             GetRandomTx(),
			Status:         types.Status_incomplete,
			BlockHeight:    1,
			Signers:        []string{w.activeNodeAccount.NodeAddress.String()},
			FinaliseHeight: 1,
		},
	}))
	maxGas, err := w.mgr.GasMgr().GetMaxGas(w.ctx, common.ETHChain)
	c.Assert(err, IsNil)
	c.Assert(maxGas.Amount.IsZero(), Equals, false)
	tos := newTxOutStorageVCUR(k, constants.GetConstantValues(version), w.mgr.EventMgr(), w.mgr.GasMgr())
	outputs, _, err := tos.prepareTxOutItem(w.ctx, toi(inTxID, maxGas))
	return tokenGasReservePrepareResult{first: first, second: second, outputs: outputs, err: err}
}

// TestPrepareTxOutItemCountsPendingGasOutbounds proves that from 1.136.0 with
// VaultTokenGasReserve on, a token outbound's gas check subtracts the gas
// already committed to queued ETH outbounds from the same vault. Before
// 1.136.0, with the Mimir off, and for Ragnarok, selection is unchanged.
func (s *TxOutTokenGasReserveSuite) TestPrepareTxOutItemCountsPendingGasOutbounds(c *C) {
	usdt := tokenGasReserveUSDT(c)
	// first has more USDT, so it is tried first, but all its ETH is committed
	// to a queued ETH outbound.
	firstCoins := common.Coins{
		common.NewCoin(common.ETHAsset, cosmos.NewUint(10*common.One)),
		common.NewCoin(usdt, cosmos.NewUint(1000*common.One)),
	}
	secondCoins := common.Coins{
		common.NewCoin(common.ETHAsset, cosmos.NewUint(10*common.One)),
		common.NewCoin(usdt, cosmos.NewUint(600*common.One)),
	}
	usdtOut := func(amount uint64, memo string) func(common.TxID, common.Coin) TxOutItem {
		return func(inHash common.TxID, _ common.Coin) TxOutItem {
			return TxOutItem{
				Chain:     common.ETHChain,
				ToAddress: tokenGasReserveTo,
				InHash:    inHash,
				Coin:      common.NewCoin(usdt, cosmos.NewUint(amount*common.One)),
				Memo:      memo,
			}
		}
	}
	// run returns which vault the 600 USDT outbound was assigned to.
	run := func(version semver.Version, mimir int64) string {
		r := tokenGasReservePrepare(c, version, mimir, firstCoins, secondCoins, true, usdtOut(600, ""))
		c.Assert(r.err, IsNil)
		c.Assert(r.outputs, HasLen, 1)
		switch {
		case r.outputs[0].VaultPubKey.Equals(r.first.PubKey):
			return "first"
		case r.outputs[0].VaultPubKey.Equals(r.second.PubKey):
			return "second"
		}
		return r.outputs[0].VaultPubKey.String()
	}

	// Before 1.136.0 the Mimir and the default are ignored.
	c.Check(run(tokenGasReserveV135, 1), Equals, "first")
	c.Check(run(tokenGasReserveV135, -1), Equals, "first")
	// 1.136.0 with the Mimir at 0 or unset (default 0): the queued ETH
	// outbound is ignored.
	c.Check(run(tokenGasReserveV136, 0), Equals, "first")
	c.Check(run(tokenGasReserveV136, -1), Equals, "first")
	// 1.136.0 with the Mimir on: first has no ETH left after its queue, so
	// second pays.
	c.Check(run(tokenGasReserveV136, 1), Equals, "second")

	// Ragnarok selects as with the Mimir off: first still pays its 1000 USDT
	// share and second the remaining 200.
	for _, mimir := range []int64{0, 1} {
		r := tokenGasReservePrepare(c, tokenGasReserveV136, mimir, firstCoins, secondCoins, true, usdtOut(1200, NewRagnarokMemo(1).String()))
		c.Assert(r.err, IsNil)
		c.Assert(r.outputs, HasLen, 2, Commentf("mimir %d", mimir))
		c.Check(r.outputs[0].VaultPubKey.Equals(r.first.PubKey), Equals, true)
		c.Check(r.outputs[0].Coin.Amount.Equal(cosmos.NewUint(1000*common.One)), Equals, true)
		c.Check(r.outputs[1].VaultPubKey.Equals(r.second.PubKey), Equals, true)
		c.Check(r.outputs[1].Coin.Amount.Equal(cosmos.NewUint(200*common.One)), Equals, true)
	}
}

// TestPrepareTxOutItemTokenGasReserveGate proves the reserve on a gas-asset
// outbound end to end: from 1.136.0 the token vault keeps reserve x MaxGas for
// its USDT and the gas-only vault pays the rest when the Mimir sets it; before
// 1.136.0, or with the Mimir at 0 or unset (default 0), the token vault pays it
// all.
func (s *TxOutTokenGasReserveSuite) TestPrepareTxOutItemTokenGasReserveGate(c *C) {
	usdt := tokenGasReserveUSDT(c)
	withTokens := common.Coins{
		common.NewCoin(common.ETHAsset, cosmos.NewUint(100*common.One)),
		common.NewCoin(usdt, cosmos.NewUint(1000*common.One)),
	}
	gasOnly := common.Coins{common.NewCoin(common.ETHAsset, cosmos.NewUint(50*common.One))}
	// The request is all the token vault can send less one MaxGas, so it pays
	// it whole without the reserve, and with the reserve leaves reserve x
	// MaxGas (more than the fee) to the gas-only vault.
	ethOut := func(inHash common.TxID, maxGas common.Coin) TxOutItem {
		toi := tokenGasReserveETHOut(common.SafeSub(cosmos.NewUint(100*common.One), maxGas.Amount))
		toi.InHash = inHash
		return toi
	}

	for _, tc := range []struct {
		version semver.Version
		mimir   int64
		split   bool
	}{
		{tokenGasReserveV135, 1000, false},
		{tokenGasReserveV135, -1, false},
		{tokenGasReserveV136, 0, false},
		{tokenGasReserveV136, -1, false},
		{tokenGasReserveV136, 10, true},
		{tokenGasReserveV136, 1000, true},
	} {
		comment := Commentf("version %s mimir %d", tc.version, tc.mimir)
		r := tokenGasReservePrepare(c, tc.version, tc.mimir, withTokens, gasOnly, false, ethOut)
		c.Assert(r.err, IsNil, comment)
		c.Assert(r.outputs[0].VaultPubKey.Equals(r.first.PubKey), Equals, true, comment)
		if !tc.split {
			c.Check(r.outputs, HasLen, 1, comment)
			continue
		}
		c.Assert(r.outputs, HasLen, 2, comment)
		c.Check(r.outputs[1].VaultPubKey.Equals(r.second.PubKey), Equals, true, comment)
		// The token vault keeps at least MaxGas plus the reserve.
		maxGas := r.outputs[0].MaxGas.ToCoins().GetCoin(common.ETHAsset).Amount
		kept := common.SafeSub(cosmos.NewUint(100*common.One), r.outputs[0].Coin.Amount)
		c.Check(kept.GTE(maxGas.MulUint64(uint64(tc.mimir+1))), Equals, true, comment)
	}
}
