package mayachain

import (
	"fmt"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

type HandlerRagnarokSuite struct{}

var _ = Suite(&HandlerRagnarokSuite{})

type TestRagnarokKeeper struct {
	keeper.KVStoreDummy
	activeNodeAccount NodeAccount
	vault             Vault
}

func (k *TestRagnarokKeeper) GetNodeAccount(_ cosmos.Context, addr cosmos.AccAddress) (NodeAccount, error) {
	if k.activeNodeAccount.NodeAddress.Equals(addr) {
		return k.activeNodeAccount, nil
	}
	return NodeAccount{}, nil
}

func (HandlerRagnarokSuite) TestRagnarok(c *C) {
	ctx, _ := setupKeeperForTest(c)

	keeper := &TestRagnarokKeeper{
		activeNodeAccount: GetRandomValidatorNode(NodeActive),
		vault:             GetRandomVault(),
	}

	handler := NewRagnarokHandler(NewDummyMgrWithKeeper(keeper))

	// invalid message should result errors
	msg := NewMsgNetworkFee(ctx.BlockHeight(), common.BNBChain, 1, bnbSingleTxFee.Uint64(), GetRandomBech32Addr())
	result, err := handler.Run(ctx, msg)
	c.Check(result, IsNil, Commentf("invalid message should result an error"))
	c.Check(err, NotNil, Commentf("invalid message should result an error"))
	addr, err := keeper.vault.PubKey.GetAddress(common.BNBChain)
	c.Assert(err, IsNil)

	tx := NewObservedTx(common.Tx{
		ID:          GetRandomTxHash(),
		Chain:       common.BNBChain,
		Coins:       common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(1*common.One))},
		Memo:        "",
		FromAddress: GetRandomBNBAddress(),
		ToAddress:   addr,
		Gas:         BNBGasFeeSingleton,
	}, 12, GetRandomPubKey(), 12)

	msgRagnarok := NewMsgRagnarok(tx, 1, keeper.activeNodeAccount.NodeAddress)
	err = handler.validate(ctx, *msgRagnarok)
	c.Assert(err, IsNil)

	// invalid msg
	msgRagnarok = &MsgRagnarok{}
	err = handler.validate(ctx, *msgRagnarok)
	c.Assert(err, NotNil)
	result, err = handler.Run(ctx, msgRagnarok)
	c.Check(err, NotNil, Commentf("invalid message should fail validation"))
	c.Check(result, IsNil, Commentf("invalid message should fail validation"))
}

type TestRagnarokKeeperHappyPath struct {
	keeper.KVStoreDummy
	activeNodeAccount     NodeAccount
	activeNodeAccountBond cosmos.Uint
	bp                    BondProviders
	lp                    LiquidityProvider
	newVault              Vault
	retireVault           Vault
	txout                 *TxOut
	decoyTxout            *TxOut
	pool                  Pool
}

func (k *TestRagnarokKeeperHappyPath) GetTxOut(ctx cosmos.Context, blockHeight int64) (*TxOut, error) {
	if k.txout != nil && k.txout.Height == blockHeight {
		return k.txout, nil
	}
	if k.decoyTxout != nil && k.decoyTxout.Height == blockHeight {
		return k.decoyTxout, nil
	}
	// Mirror production KVStore.GetTxOut: a height with no scheduled txout yields an
	// empty record with a nil error, it does not fail. Returning an error here would
	// let the scan pass only via the defensive error-skip branch instead of the real
	// walk over empty heights.
	return NewTxOut(blockHeight), nil
}

func (k *TestRagnarokKeeperHappyPath) SetTxOut(ctx cosmos.Context, blockOut *TxOut) error {
	if k.txout.Height == blockOut.Height {
		k.txout = blockOut
		return nil
	}
	return errKaboom
}

func (k *TestRagnarokKeeperHappyPath) GetVault(_ cosmos.Context, pk common.PubKey) (Vault, error) {
	if pk.Equals(k.retireVault.PubKey) {
		return k.retireVault, nil
	}
	if pk.Equals(k.newVault.PubKey) {
		return k.newVault, nil
	}
	return Vault{}, fmt.Errorf("vault not found")
}

func (k *TestRagnarokKeeperHappyPath) GetNodeAccountByPubKey(_ cosmos.Context, _ common.PubKey) (NodeAccount, error) {
	return k.activeNodeAccount, nil
}

func (k *TestRagnarokKeeperHappyPath) SetNodeAccount(_ cosmos.Context, na NodeAccount) error {
	k.activeNodeAccount = na
	return nil
}

func (k *TestRagnarokKeeperHappyPath) GetPool(_ cosmos.Context, _ common.Asset) (Pool, error) {
	return k.pool, nil
}

func (k *TestRagnarokKeeperHappyPath) SetPool(_ cosmos.Context, p Pool) error {
	k.pool = p
	return nil
}

func (k *TestRagnarokKeeperHappyPath) CalcNodeLiquidityBond(_ cosmos.Context, _ NodeAccount) (cosmos.Uint, error) {
	return k.activeNodeAccountBond, nil
}

func (k *TestRagnarokKeeperHappyPath) SetBondProviders(ctx cosmos.Context, bp BondProviders) error {
	k.bp = bp
	return nil
}

func (k *TestRagnarokKeeperHappyPath) GetBondProviders(ctx cosmos.Context, add cosmos.AccAddress) (BondProviders, error) {
	return k.bp, nil
}

func (k *TestRagnarokKeeperHappyPath) SetLiquidityProviders(_ cosmos.Context, lps LiquidityProviders) {
	for _, lp := range lps {
		if lp.CacaoAddress.Equals(k.lp.CacaoAddress) {
			k.lp = lp
			return
		}
	}
}

func (k *TestRagnarokKeeperHappyPath) GetLiquidityProvider(_ cosmos.Context, asset common.Asset, addr common.Address) (LiquidityProvider, error) {
	if k.lp.CacaoAddress.Equals(addr) {
		return k.lp, nil
	}
	return LiquidityProvider{
		Asset:        k.lp.Asset,
		CacaoAddress: GetRandomBaseAddress(),
		AssetAddress: GetRandomBNBAddress(),
		Units:        cosmos.ZeroUint(),
	}, nil
}

func (k *TestRagnarokKeeperHappyPath) GetLiquidityProviderByAssets(_ cosmos.Context, assets common.Assets, addr common.Address) (LiquidityProviders, error) {
	return LiquidityProviders{k.lp}, nil
}

func (k *TestRagnarokKeeperHappyPath) GetModuleAddress(module string) (common.Address, error) {
	return GetRandomBaseAddress(), nil
}

func (k *TestRagnarokKeeperHappyPath) ListActiveValidators(_ cosmos.Context) (NodeAccounts, error) {
	return NodeAccounts{k.activeNodeAccount}, nil
}

func (k *TestRagnarokKeeperHappyPath) GetConfigInt64(ctx cosmos.Context, key constants.ConstantName) int64 {
	if key == constants.SlashPenalty {
		return constants.GetConstantValues(semver.MustParse("9999999.0.0")).GetInt64Value(constants.SlashPenalty)
	}
	if key == constants.PauseOnSlashThreshold {
		return constants.GetConstantValues(semver.MustParse("9999999.0.0")).GetInt64Value(constants.PauseOnSlashThreshold)
	}
	return -1
}

func (HandlerRagnarokSuite) TestRagnarokHappyPath(c *C) {
	ctx, _ := setupKeeperForTest(c)
	retireVault := GetRandomVault()

	newVault := GetRandomVault()
	txout := NewTxOut(1)
	newVaultAddr, err := newVault.PubKey.GetAddress(common.BNBChain)
	c.Assert(err, IsNil)
	txout.TxArray = append(txout.TxArray, TxOutItem{
		Chain:       common.BNBChain,
		InHash:      common.BlankTxID,
		ToAddress:   newVaultAddr,
		VaultPubKey: retireVault.PubKey,
		Coin:        common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
		Memo:        NewRagnarokMemo(1).String(),
	})
	keeper := &TestRagnarokKeeperHappyPath{
		activeNodeAccount: GetRandomValidatorNode(NodeActive),
		newVault:          newVault,
		retireVault:       retireVault,
		txout:             txout,
	}
	addr, err := keeper.retireVault.PubKey.GetAddress(common.BNBChain)
	c.Assert(err, IsNil)
	handler := NewRagnarokHandler(NewDummyMgrWithKeeper(keeper))
	tx := NewObservedTx(common.Tx{
		ID:    GetRandomTxHash(),
		Chain: common.BNBChain,
		Coins: common.Coins{
			common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
		},
		Memo:        NewRagnarokMemo(1).String(),
		FromAddress: addr,
		ToAddress:   newVaultAddr,
		Gas:         BNBGasFeeSingleton,
	}, 1, retireVault.PubKey, 1)

	msgRagnarok := NewMsgRagnarok(tx, 1, keeper.activeNodeAccount.NodeAddress)
	_, err = handler.handle(ctx, *msgRagnarok)
	c.Assert(err, IsNil)
	c.Assert(keeper.txout.TxArray[0].OutHash.Equals(tx.Tx.ID), Equals, true)

	// fail to get tx out
	msgRagnarok1 := NewMsgRagnarok(tx, 1024, keeper.activeNodeAccount.NodeAddress)
	result, err := handler.handle(ctx, *msgRagnarok1)
	c.Assert(err, NotNil)
	c.Assert(result, IsNil)
}

// TestRagnarokMatchesNonPeriodHeight is the ragnarok sibling of the outbound
// matcher fix: a ragnarok outbound whose TxOut item was recorded at a height
// other than msg.BlockHeight + n*SigningTransactionPeriod (e.g. rescheduled one
// block later) must still be matched to its observed send, not falsely slashed.
func (HandlerRagnarokSuite) TestRagnarokMatchesNonPeriodHeight(c *C) {
	ctx, _ := setupKeeperForTest(c)
	retireVault := GetRandomVault()
	newVault := GetRandomVault()
	newVaultAddr, err := newVault.PubKey.GetAddress(common.BNBChain)
	c.Assert(err, IsNil)

	// TxOut item stored at height 2, while the ragnarok is anchored at height 1.
	// The old matcher stepped 1, 1+300, ... and never inspected height 2.
	txout := NewTxOut(2)
	txout.TxArray = append(txout.TxArray, TxOutItem{
		Chain:       common.BNBChain,
		InHash:      common.BlankTxID,
		ToAddress:   newVaultAddr,
		VaultPubKey: retireVault.PubKey,
		Coin:        common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
		Memo:        NewRagnarokMemo(1).String(),
	})
	// A decoy outbound at height 4 (between the scan start and the real item at
	// height 2) that does NOT match this ragnarok: the scan must walk past it and
	// keep looking, proving it inspects the full range rather than stopping early.
	decoy := NewTxOut(4)
	decoy.TxArray = append(decoy.TxArray, TxOutItem{
		Chain:       common.BNBChain,
		InHash:      common.BlankTxID,
		ToAddress:   GetRandomBNBAddress(),
		VaultPubKey: retireVault.PubKey,
		Coin:        common.NewCoin(common.BNBAsset, cosmos.NewUint(4096)),
		Memo:        NewRagnarokMemo(1).String(),
	})
	keeper := &TestRagnarokKeeperHappyPath{
		activeNodeAccount: GetRandomValidatorNode(NodeActive),
		newVault:          newVault,
		retireVault:       retireVault,
		txout:             txout,
		decoyTxout:        decoy,
	}
	addr, err := keeper.retireVault.PubKey.GetAddress(common.BNBChain)
	c.Assert(err, IsNil)
	handler := NewRagnarokHandler(NewDummyMgrWithKeeper(keeper))
	tx := NewObservedTx(common.Tx{
		ID:          GetRandomTxHash(),
		Chain:       common.BNBChain,
		Coins:       common.Coins{common.NewCoin(common.BNBAsset, cosmos.NewUint(1024))},
		Memo:        NewRagnarokMemo(1).String(),
		FromAddress: addr,
		ToAddress:   newVaultAddr,
		Gas:         BNBGasFeeSingleton,
	}, 2, retireVault.PubKey, 2)

	// observed several blocks after the scheduled height
	obsCtx := ctx.WithBlockHeight(6)
	msgRagnarok := NewMsgRagnarok(tx, 1, keeper.activeNodeAccount.NodeAddress)
	_, err = handler.handle(obsCtx, *msgRagnarok)
	c.Assert(err, IsNil)
	// matched at the non-period height 2, so its out hash is recorded and it is not slashed
	c.Assert(keeper.txout.TxArray[0].OutHash.Equals(tx.Tx.ID), Equals, true)
}

func (HandlerRagnarokSuite) TestSlash(c *C) {
	ctx, _ := setupKeeperForTest(c)
	retireVault := GetRandomVault()

	newVault := GetRandomVault()
	txout := NewTxOut(1)
	newVaultAddr, err := newVault.PubKey.GetAddress(common.BNBChain)
	c.Assert(err, IsNil)

	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	pool.LPUnits = cosmos.NewUint(100 * common.One)

	na := GetRandomValidatorNode(NodeActive)
	naBond := cosmos.NewUint(100 * common.One)

	bp := NewBondProviders(na.NodeAddress)
	acc, err := na.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true

	retireVault.Membership = []string{
		na.PubKeySet.Secp256k1.String(),
	}
	retireVault.Coins = common.NewCoins(common.NewCoin(common.BNBAsset, cosmos.NewUint(common.One)))
	lp := LiquidityProvider{
		Asset:        common.BNBAsset,
		Units:        naBond,
		CacaoAddress: common.Address(na.BondAddress.String()),
		AssetAddress: GetRandomBNBAddress(),
	}
	lp.Bond(na.NodeAddress, cosmos.NewUint(100*common.One))
	keeper := &TestRagnarokKeeperHappyPath{
		activeNodeAccount:     na,
		activeNodeAccountBond: naBond,
		bp:                    bp,
		lp:                    lp,
		newVault:              newVault,
		retireVault:           retireVault,
		txout:                 txout,
		pool:                  pool,
	}
	addr, err := keeper.retireVault.PubKey.GetAddress(common.BNBChain)
	c.Assert(err, IsNil)

	mgr := NewDummyMgrWithKeeper(keeper)
	mgr.slasher = newSlasherVCUR(keeper, NewDummyEventMgr())
	handler := NewRagnarokHandler(mgr)

	tx := NewObservedTx(common.Tx{
		ID:    GetRandomTxHash(),
		Chain: common.BNBChain,
		Coins: common.Coins{
			common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
		},
		Memo:        NewRagnarokMemo(1).String(),
		FromAddress: addr,
		ToAddress:   newVaultAddr,
		Gas:         BNBGasFeeSingleton,
	}, 1, retireVault.PubKey, 1)

	msgRagnarok := NewMsgRagnarok(tx, 1, keeper.activeNodeAccount.NodeAddress)
	_, err = handler.handle(ctx, *msgRagnarok)
	c.Assert(err, IsNil)
	expectedUnits := cosmos.NewUint(9999942214)
	c.Assert(keeper.lp.Units, DeepEquals, expectedUnits, Commentf("expected %s, got %s", expectedUnits, keeper.lp.Units))
}

// TestRagnarokSOLDestinationComparedExactly: a SOL ragnarok outbound that pays
// a case variant of the scheduled address pays another valid account. From
// 1.136.0 it is left unmatched and the vault is slashed; before the gate it
// was marked done.
func (HandlerRagnarokSuite) TestRagnarokSOLDestinationComparedExactly(c *C) {
	scheduled := GetRandomSOLAddress()
	variant := caseVariant(c, scheduled)

	for _, tc := range []struct {
		version  string
		observed common.Address
		matched  bool
	}{
		{"1.135.0", scheduled, true},
		{"1.135.0", variant, true}, // the pre-1.136.0 behaviour, unchanged
		{"1.136.0", scheduled, true},
		{"1.136.0", variant, false},
	} {
		ctx, k := setupKeeperForTest(c)
		mgr := NewDummyMgrWithKeeper(k)
		slasher := &recordingSlasher{}
		mgr.slasher = slasher
		k.SetRagnarokPending(ctx, 1)
		vaultEddsa := GetRandomEd25519PubKey()
		fromAddr, err := vaultEddsa.GetAddress(common.SOLChain)
		c.Assert(err, IsNil)
		coin := common.NewCoin(common.SOLAsset, cosmos.NewUint(100000000))
		gas := common.Gas{common.NewCoin(common.SOLAsset, cosmos.NewUint(5000))}
		memo := fmt.Sprintf("RAGNAROK:%d", ctx.BlockHeight())
		item := TxOutItem{
			Chain:            common.SOLChain,
			ToAddress:        scheduled,
			VaultPubKey:      GetRandomPubKey(),
			VaultPubKeyEddsa: vaultEddsa,
			Coin:             coin,
			Memo:             memo,
			MaxGas:           gas,
			InHash:           common.BlankTxID,
		}
		c.Assert(k.SetTxOut(ctx, &TxOut{Height: ctx.BlockHeight(), TxArray: []TxOutItem{item}}), IsNil)
		tx := common.NewTx(GetRandomSOLTxHash(), fromAddr, tc.observed, common.Coins{coin}, gas, memo)
		msg := NewMsgRagnarok(NewObservedTx(tx, ctx.BlockHeight(), vaultEddsa, ctx.BlockHeight()), ctx.BlockHeight(), GetRandomBech32Addr())

		_, err = NewRagnarokHandler(dummyMgrAtVersion(mgr, tc.version)).handle(ctx, *msg)
		c.Assert(err, IsNil)
		comment := Commentf("version %s observed %s", tc.version, tc.observed)
		c.Check(outHashSet(c, ctx, k, ctx.BlockHeight()), Equals, tc.matched, comment)
		pending, err := k.GetRagnarokPending(ctx)
		c.Assert(err, IsNil)
		if tc.matched {
			c.Check(slasher.slashed, HasLen, 0, comment)
			c.Check(pending, Equals, int64(0), comment)
		} else {
			c.Check(slasher.slashed, HasLen, 1, comment)
			c.Check(pending, Equals, int64(1), comment)
		}
	}
}

func (HandlerRagnarokSuite) TestRagnarokZecDestination(c *C) {
	vault := GetRandomVault()
	from, err := vault.GetAddress(common.ZECChain)
	c.Assert(err, IsNil)
	for _, fixture := range zecDestinationFixtures(c) {
		for _, version := range []string{"1.134.0", "1.135.0", "1.135.4", "1.135.5", "1.135.9", "1.136.0"} {
			// From 1.135.5 handleV133 also matches the transparent receiver of
			// the scheduled destination (the TEX fixture's observed address).
			transparent, ok := fixture.scheduled.ZcashTransparentReceiver(semver.MustParse(version))
			want := version == "1.136.0" ||
				(semver.MustParse(version).GTE(semver.MustParse("1.135.5")) && ok && transparent.Equals(fixture.observed))
			checkRagnarokAddresses(c, version, common.ZECChain, vault, fixture.scheduled, from, fixture.observed, want)
			checkRagnarokAddresses(c, version, common.ZECChain, vault, fixture.scheduled, from, GetRandomZECAddress(), false)
		}
	}
}

func (HandlerRagnarokSuite) TestRagnarokExactBase58Addresses(c *C) {
	vault := GetRandomVault()
	vault.PubKeyEddsa = GetRandomEd25519PubKey()
	for _, chain := range []common.Chain{common.SOLChain, common.TRONChain} {
		from, err := vault.GetAddress(chain)
		c.Assert(err, IsNil)
		var to, otherFrom, otherTo common.Address
		if chain.Equals(common.SOLChain) {
			to = GetRandomSOLAddress()
			otherFrom, otherTo = caseVariant(c, from), caseVariant(c, to)
		} else {
			to = GetRandomTRONAddress()
			otherFrom, otherTo = common.Address("t"+from.String()[1:]), common.Address("t"+to.String()[1:])
		}
		checkRagnarokAddresses(c, "1.136.0", chain, vault, to, from, to, true)
		checkRagnarokAddresses(c, "1.136.0", chain, vault, to, from, otherTo, false)
		checkRagnarokAddresses(c, "1.136.0", chain, vault, to, otherFrom, to, false)
	}
}

func checkRagnarokAddresses(c *C, version string, chain common.Chain, vault Vault, scheduled, observedFrom, observedTo common.Address, wantMatch bool) {
	ctx, k := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(5)
	coin := common.NewCoin(chain.GetGasAsset(), cosmos.NewUint(1024))
	gas := common.Gas{common.NewCoin(chain.GetGasAsset(), cosmos.NewUint(1))}
	item := TxOutItem{
		Chain: chain, InHash: common.BlankTxID, ToAddress: scheduled,
		VaultPubKey: vault.PubKey, VaultPubKeyEddsa: vault.PubKeyEddsa,
		Coin: coin, MaxGas: gas, Memo: NewRagnarokMemo(1).String(),
	}
	c.Assert(k.SetTxOut(ctx, &TxOut{Height: 1, TxArray: []TxOutItem{item}}), IsNil)
	k.SetRagnarokPending(ctx, 2)
	slasher := &recordingSlasher{}
	dummy := NewDummyMgrWithKeeper(k)
	dummy.slasher = slasher
	signingKey, err := txOutSourcePubKey(item)
	c.Assert(err, IsNil)
	txID := GetRandomTxHash()
	if chain.Equals(common.SOLChain) {
		txID = GetRandomSOLTxHash()
	}
	tx := common.NewTx(txID, observedFrom, observedTo, common.Coins{coin}, gas, item.Memo)
	msg := NewMsgRagnarok(NewObservedTx(tx, 1, signingKey, 1), 1, GetRandomBech32Addr())
	_, err = NewRagnarokHandler(dummyMgrAtVersion(dummy, version)).Run(ctx, msg)
	c.Assert(err, IsNil)
	stored, err := k.GetTxOut(ctx, 1)
	c.Assert(err, IsNil)
	c.Assert(stored.TxArray, HasLen, 1)
	pending, err := k.GetRagnarokPending(ctx)
	c.Assert(err, IsNil)
	comment := Commentf("version %s, chain %s, from %s, to %s", version, chain, observedFrom, observedTo)
	c.Check(stored.TxArray[0].OutHash.Equals(tx.ID), Equals, wantMatch, comment)
	c.Check(stored.TxArray[0].ToAddress, Equals, scheduled, comment)
	if wantMatch {
		c.Check(pending, Equals, int64(1), comment)
		c.Check(slasher.slashed, HasLen, 0, comment)
	} else {
		c.Check(pending, Equals, int64(2), comment)
		c.Check(slasher.slashed, HasLen, 1, comment)
	}
}
