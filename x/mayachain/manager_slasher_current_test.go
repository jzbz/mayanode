package mayachain

import (
	"errors"
	"fmt"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper/types"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

type SlashingVCURSuite struct{}

var _ = Suite(&SlashingVCURSuite{})

type TestSlashingLackKeeper struct {
	keeper.KVStoreDummy
	txOut                      *TxOut
	na                         NodeAccount
	vaults                     Vaults
	voter                      ObservedTxVoter
	failGetTxOut               bool
	failGetVault               bool
	failGetNodeAccountByPubKey bool
	failSetNodeAccount         bool
	failGetAsgardByStatus      bool
	failGetObservedTxVoter     bool
	failSetTxOut               bool
	slashPts                   map[string]int64
	rescheduleCoalesceBlocks   int64
	pools                      map[common.Asset]Pool
}

func (k *TestSlashingLackKeeper) PoolExist(ctx cosmos.Context, asset common.Asset) bool {
	return k.pools[asset].IsEmpty()
}

// GetConfigInt64 mirrors the real keeper by returning the constant default for the
// requested config (no mimir overrides in this dummy). LackSigning reads
// SigningTransactionPeriod via the keeper, so it must resolve to the real default.
func (k *TestSlashingLackKeeper) GetConfigInt64(ctx cosmos.Context, key constants.ConstantName) int64 {
	// opt-in override so a test can exercise coalesced rescheduling; the
	// constant defaults to 0, which disables the rounding entirely
	if key == constants.RescheduleCoalesceBlocks && k.rescheduleCoalesceBlocks != 0 {
		return k.rescheduleCoalesceBlocks
	}
	return constants.GetConstantValues(GetCurrentVersion()).GetInt64Value(key)
}

func (k *TestSlashingLackKeeper) GetObservedTxInVoter(_ cosmos.Context, _ common.TxID) (ObservedTxVoter, error) {
	if k.failGetObservedTxVoter {
		return ObservedTxVoter{}, errKaboom
	}
	return k.voter, nil
}

func (k *TestSlashingLackKeeper) SetObservedTxInVoter(_ cosmos.Context, voter ObservedTxVoter) {
	k.voter = voter
}

func (k *TestSlashingLackKeeper) GetVault(_ cosmos.Context, pk common.PubKey) (Vault, error) {
	if k.failGetVault {
		return Vault{}, errKaboom
	}
	return k.vaults[0], nil
}

func (k *TestSlashingLackKeeper) GetAsgardVaultsByStatus(_ cosmos.Context, _ VaultStatus) (Vaults, error) {
	if k.failGetAsgardByStatus {
		return nil, errKaboom
	}
	return k.vaults, nil
}

func (k *TestSlashingLackKeeper) GetTxOut(_ cosmos.Context, _ int64) (*TxOut, error) {
	if k.failGetTxOut {
		return nil, errKaboom
	}
	return k.txOut, nil
}

func (k *TestSlashingLackKeeper) SetTxOut(_ cosmos.Context, tx *TxOut) error {
	if k.failSetTxOut {
		return errKaboom
	}
	k.txOut = tx
	return nil
}

func (k *TestSlashingLackKeeper) IncNodeAccountSlashPoints(_ cosmos.Context, addr cosmos.AccAddress, pts int64) error {
	if _, ok := k.slashPts[addr.String()]; !ok {
		k.slashPts[addr.String()] = 0
	}
	k.slashPts[addr.String()] += pts
	return nil
}

func (k *TestSlashingLackKeeper) GetNodeAccountByPubKey(_ cosmos.Context, _ common.PubKey) (NodeAccount, error) {
	if k.failGetNodeAccountByPubKey {
		return NodeAccount{}, errKaboom
	}
	return k.na, nil
}

func (k *TestSlashingLackKeeper) SetNodeAccount(_ cosmos.Context, na NodeAccount) error {
	if k.failSetNodeAccount {
		return errKaboom
	}
	k.na = na
	return nil
}

type TestSlashObservingKeeper struct {
	keeper.KVStoreDummy
	addrs                     []cosmos.AccAddress
	nas                       NodeAccounts
	failGetObservingAddress   bool
	failListActiveNodeAccount bool
	failSetNodeAccount        bool
	slashPts                  map[string]int64
}

func (k *TestSlashObservingKeeper) GetObservingAddresses(_ cosmos.Context) ([]cosmos.AccAddress, error) {
	if k.failGetObservingAddress {
		return nil, errKaboom
	}
	return k.addrs, nil
}

func (k *TestSlashObservingKeeper) ClearObservingAddresses(_ cosmos.Context) {
	k.addrs = nil
}

func (k *TestSlashObservingKeeper) IncNodeAccountSlashPoints(_ cosmos.Context, addr cosmos.AccAddress, pts int64) error {
	if _, ok := k.slashPts[addr.String()]; !ok {
		k.slashPts[addr.String()] = 0
	}
	k.slashPts[addr.String()] += pts
	return nil
}

func (k *TestSlashObservingKeeper) ListActiveValidators(_ cosmos.Context) (NodeAccounts, error) {
	if k.failListActiveNodeAccount {
		return nil, errKaboom
	}
	return k.nas, nil
}

func (k *TestSlashObservingKeeper) SetNodeAccount(_ cosmos.Context, na NodeAccount) error {
	if k.failSetNodeAccount {
		return errKaboom
	}
	for i := range k.nas {
		if k.nas[i].NodeAddress.Equals(na.NodeAddress) {
			k.nas[i] = na
			return nil
		}
	}
	return errors.New("node account not found")
}

func (s *SlashingVCURSuite) SetUpSuite(_ *C) {
	SetupConfigForTest()
}

func (s *SlashingVCURSuite) TestObservingSlashing(c *C) {
	var err error
	ctx, k := setupKeeperForTest(c)
	naActiveAfterTx := GetRandomValidatorNode(NodeActive)
	naActiveAfterTx.ActiveBlockHeight = 1030
	nas := NodeAccounts{
		GetRandomValidatorNode(NodeActive),
		GetRandomValidatorNode(NodeActive),
		GetRandomValidatorNode(NodeStandby),
		naActiveAfterTx,
	}
	for _, item := range nas {
		c.Assert(k.SetNodeAccount(ctx, item), IsNil)
	}
	height := int64(1024)
	txOut := NewTxOut(height)
	txHash := GetRandomTxHash()
	observedTx := GetRandomObservedTx()
	txVoter := NewObservedTxVoter(txHash, []ObservedTx{
		observedTx,
	})
	txVoter.FinalisedHeight = 1024
	txVoter.Add(observedTx, nas[0].NodeAddress)
	txVoter.Tx = txVoter.Txs[0]
	k.SetObservedTxInVoter(ctx, txVoter)

	txOut.TxArray = append(txOut.TxArray, TxOutItem{
		Chain:       common.BNBChain,
		InHash:      txHash,
		ToAddress:   GetRandomBNBAddress(),
		VaultPubKey: GetRandomPubKey(),
		Coin:        common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
		Memo:        "whatever",
	})

	c.Assert(k.SetTxOut(ctx, txOut), IsNil)

	ctx = ctx.WithBlockHeight(height + 300)
	ver := GetCurrentVersion()
	constAccessor := constants.GetConstantValues(ver)

	slasher := newSlasherVCUR(k, NewDummyEventMgr())
	// should slash na2 only
	lackOfObservationPenalty := constAccessor.GetInt64Value(constants.LackOfObservationPenalty)
	err = slasher.LackObserving(ctx, constAccessor)
	c.Assert(err, IsNil)
	slashPoint, err := k.GetNodeAccountSlashPoints(ctx, nas[0].NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(slashPoint, Equals, int64(0))

	slashPoint, err = k.GetNodeAccountSlashPoints(ctx, nas[1].NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(slashPoint, Equals, lackOfObservationPenalty)

	// standby node should not be slashed
	slashPoint, err = k.GetNodeAccountSlashPoints(ctx, nas[2].NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(slashPoint, Equals, int64(0))

	// if node is active after the tx get observed , it should not be slashed
	slashPoint, err = k.GetNodeAccountSlashPoints(ctx, nas[3].NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(slashPoint, Equals, int64(0))

	ctx = ctx.WithBlockHeight(height + 301)
	err = slasher.LackObserving(ctx, constAccessor)

	c.Assert(err, IsNil)
	slashPoint, err = k.GetNodeAccountSlashPoints(ctx, nas[0].NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(slashPoint, Equals, int64(0))

	slashPoint, err = k.GetNodeAccountSlashPoints(ctx, nas[1].NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(slashPoint, Equals, lackOfObservationPenalty)
}

func (s *SlashingVCURSuite) TestLackObservingErrors(c *C) {
	ctx, _ := setupKeeperForTest(c)

	nas := NodeAccounts{
		GetRandomValidatorNode(NodeActive),
		GetRandomValidatorNode(NodeActive),
	}
	keeper := &TestSlashObservingKeeper{
		nas:      nas,
		addrs:    []cosmos.AccAddress{nas[0].NodeAddress},
		slashPts: make(map[string]int64),
	}
	ver := GetCurrentVersion()
	constAccessor := constants.GetConstantValues(ver)
	slasher := newSlasherVCUR(keeper, NewDummyEventMgr())
	err := slasher.LackObserving(ctx, constAccessor)
	c.Assert(err, IsNil)
}

func (s *SlashingVCURSuite) TestNodeSignSlashErrors(c *C) {
	testCases := []struct {
		name        string
		condition   func(keeper *TestSlashingLackKeeper)
		shouldError bool
	}{
		{
			name: "fail to get tx out should return an error",
			condition: func(keeper *TestSlashingLackKeeper) {
				keeper.failGetTxOut = true
			},
			shouldError: true,
		},
		{
			name: "fail to get vault should return an error",
			condition: func(keeper *TestSlashingLackKeeper) {
				keeper.failGetVault = true
			},
			shouldError: false,
		},
		{
			name: "fail to get node account by pub key should return an error",
			condition: func(keeper *TestSlashingLackKeeper) {
				keeper.failGetNodeAccountByPubKey = true
			},
			shouldError: false,
		},
		{
			name: "fail to get asgard vault by status should return an error",
			condition: func(keeper *TestSlashingLackKeeper) {
				keeper.failGetAsgardByStatus = true
			},
			shouldError: true,
		},
		{
			name: "fail to get observed tx voter should return an error",
			condition: func(keeper *TestSlashingLackKeeper) {
				keeper.failGetObservedTxVoter = true
			},
			shouldError: true,
		},
		{
			name: "fail to set tx out should return an error",
			condition: func(keeper *TestSlashingLackKeeper) {
				keeper.failSetTxOut = true
			},
			shouldError: true,
		},
		{
			name: "inactive vault should be skipped",
			condition: func(keeper *TestSlashingLackKeeper) {
				keeper.vaults[0].Status = types2.VaultStatus_InactiveVault
			},
			shouldError: false,
		},
	}
	for _, item := range testCases {
		c.Logf("name:%s", item.name)
		ctx, _ := setupKeeperForTest(c)
		ctx = ctx.WithBlockHeight(201) // set blockheight
		ver := GetCurrentVersion()
		constAccessor := constants.GetConstantValues(ver)
		na := GetRandomValidatorNode(NodeActive)
		inTx := common.NewTx(
			GetRandomTxHash(),
			GetRandomBNBAddress(),
			GetRandomBNBAddress(),
			common.Coins{
				common.NewCoin(common.BNBAsset, cosmos.NewUint(320000000)),
				common.NewCoin(common.BaseAsset(), cosmos.NewUint(420000000)),
			},
			nil,
			"SWAP:BNB.BNB",
		)

		txOutItem := TxOutItem{
			Chain:       common.BNBChain,
			InHash:      inTx.ID,
			VaultPubKey: na.PubKeySet.Secp256k1,
			ToAddress:   GetRandomBNBAddress(),
			Coin: common.NewCoin(
				common.BNBAsset, cosmos.NewUint(3980500*common.One),
			),
		}
		txOut := NewTxOut(3)
		txOut.TxArray = append(txOut.TxArray, txOutItem)

		ygg := GetRandomVault()
		ygg.Type = YggdrasilVault
		keeper := &TestSlashingLackKeeper{
			txOut:  txOut,
			na:     na,
			vaults: Vaults{ygg},
			voter: ObservedTxVoter{
				Actions: []TxOutItem{txOutItem},
			},
			slashPts: make(map[string]int64),
		}
		signingTransactionPeriod := constAccessor.GetInt64Value(constants.SigningTransactionPeriod)
		ctx = ctx.WithBlockHeight(3 + signingTransactionPeriod)
		slasher := newSlasherVCUR(keeper, NewDummyEventMgr())
		item.condition(keeper)
		if item.shouldError {
			c.Assert(slasher.LackSigning(ctx, NewDummyMgr()), NotNil)
		} else {
			c.Assert(slasher.LackSigning(ctx, NewDummyMgr()), IsNil)
		}
	}
}

func (s *SlashingVCURSuite) TestNotSigningSlash(c *C) {
	ctx, _ := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(201) // set blockheight
	txOutStore := NewTxStoreDummy()
	ver := GetCurrentVersion()
	constAccessor := constants.GetConstantValues(ver)
	na := GetRandomValidatorNode(NodeActive)
	inTx := common.NewTx(
		GetRandomTxHash(),
		GetRandomBNBAddress(),
		GetRandomBNBAddress(),
		common.Coins{
			common.NewCoin(common.BNBAsset, cosmos.NewUint(320000000)),
			common.NewCoin(common.BaseAsset(), cosmos.NewUint(420000000)),
		},
		nil,
		"SWAP:BNB.BNB",
	)

	txOutItem := TxOutItem{
		Chain:       common.BNBChain,
		InHash:      inTx.ID,
		VaultPubKey: na.PubKeySet.Secp256k1,
		ToAddress:   GetRandomBNBAddress(),
		Coin: common.NewCoin(
			common.BNBAsset, cosmos.NewUint(3980500*common.One),
		),
	}
	txOut := NewTxOut(3)
	txOut.TxArray = append(txOut.TxArray, txOutItem)

	ygg := GetRandomVault()
	ygg.Type = YggdrasilVault
	ygg.Coins = common.Coins{
		common.NewCoin(common.BNBAsset, cosmos.NewUint(5000000*common.One)),
	}
	keeper := &TestSlashingLackKeeper{
		txOut:  txOut,
		na:     na,
		vaults: Vaults{ygg},
		voter: ObservedTxVoter{
			Actions: []TxOutItem{txOutItem},
		},
		slashPts: make(map[string]int64),
	}
	signingTransactionPeriod := constAccessor.GetInt64Value(constants.SigningTransactionPeriod)
	ctx = ctx.WithBlockHeight(3 + signingTransactionPeriod)
	// Use the test keeper as the manager keeper so LackSigning reads
	// SigningTransactionPeriod (via GetConfigInt64) as the real constant default.
	mgr := NewDummyMgrWithKeeper(keeper)
	mgr.txOutStore = txOutStore
	slasher := newSlasherVCUR(keeper, NewDummyEventMgr())
	c.Assert(slasher.LackSigning(ctx, mgr), IsNil)

	c.Check(keeper.slashPts[na.NodeAddress.String()], Equals, int64(600), Commentf("%+v\n", na))

	outItems, err := txOutStore.GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(outItems, HasLen, 1)
	c.Assert(outItems[0].VaultPubKey.Equals(keeper.vaults[0].PubKey), Equals, true)
	c.Assert(outItems[0].Memo, Equals, "")
	c.Assert(keeper.voter.Actions, HasLen, 1)
	// ensure we've updated our action item
	c.Assert(keeper.voter.Actions[0].VaultPubKey.Equals(outItems[0].VaultPubKey), Equals, true)
	c.Assert(keeper.txOut.TxArray[0].OutHash.IsEmpty(), Equals, false)
}

func (s *SlashingVCURSuite) TestNewSlasher(c *C) {
	nas := NodeAccounts{
		GetRandomValidatorNode(NodeActive),
		GetRandomValidatorNode(NodeActive),
	}
	keeper := &TestSlashObservingKeeper{
		nas:      nas,
		addrs:    []cosmos.AccAddress{nas[0].NodeAddress},
		slashPts: make(map[string]int64),
	}
	slasher := newSlasherVCUR(keeper, NewDummyEventMgr())
	c.Assert(slasher, NotNil)
}

func (s *SlashingVCURSuite) TestDoubleSign(c *C) {
	ctx, _ := setupManagerForTest(c)
	constAccessor := constants.GetConstantValues(GetCurrentVersion())

	na := GetRandomValidatorNode(NodeActive)

	keeper := &TestDoubleSlashKeeper{
		na:          na,
		network:     NewNetwork(),
		slashPoints: make(map[string]int64),
		mimir:       make(map[string]int64),
	}
	slasher := newSlasherVCUR(keeper, NewDummyEventMgr())

	pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeConsPub, na.ValidatorConsPubKey)
	c.Assert(err, IsNil)

	var pair nodeAddressValidatorAddressPair
	pair.nodeAddress = na.NodeAddress
	pair.validatorAddress = pk.Address()

	c.Assert(keeper.slashPoints[na.NodeAddress.String()], Equals, int64(0))
	keeper.mimir["DoubleBlockSignSlashPoints"] = 1
	err = slasher.HandleDoubleSign(ctx, pk.Address(), 0, constAccessor, []nodeAddressValidatorAddressPair{pair})
	c.Assert(err, IsNil)
	c.Assert(keeper.slashPoints[na.NodeAddress.String()], Equals, int64(1))
}

func (s *SlashingVCURSuite) TestMissingSign(c *C) {
	ctx, mgr := setupManagerForTest(c)
	constAccessor := constants.GetConstantValues(GetCurrentVersion())

	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())

	pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeConsPub, na.ValidatorConsPubKey)
	c.Assert(err, IsNil)

	var pair nodeAddressValidatorAddressPair
	pair.nodeAddress = na.NodeAddress
	pair.validatorAddress = pk.Address()

	err = slasher.HandleMissingSign(ctx, pk.Address(), constAccessor, []nodeAddressValidatorAddressPair{pair})
	c.Assert(err, IsNil)

	missBlockSignSlashPoints := constAccessor.GetInt64Value(constants.MissBlockSignSlashPoints)
	slashPoints, err := mgr.Keeper().GetNodeAccountSlashPoints(ctx, na.NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(slashPoints, Equals, missBlockSignSlashPoints)
}

func (s *SlashingVCURSuite) TestIncreaseDecreaseSlashPoints(c *C) {
	ctx, _ := setupKeeperForTest(c)

	na := GetRandomValidatorNode(NodeActive)
	naBond := cosmos.NewUint(100 * common.One)
	bp := NewBondProviders(na.NodeAddress)
	acc, err := na.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true

	keeper := &TestDoubleSlashKeeper{
		na:     na,
		naBond: naBond,
		bp:     bp,
		lp: LiquidityProvider{
			Asset:        common.BNBAsset,
			Units:        naBond,
			CacaoAddress: common.Address(na.BondAddress.String()),
			AssetAddress: GetRandomBNBAddress(),
		},
		network:     NewNetwork(),
		slashPoints: make(map[string]int64),
	}
	slasher := newSlasherVCUR(keeper, NewDummyEventMgr())
	addr := GetRandomBech32Addr()
	slasher.IncSlashPoints(ctx, 1, addr)
	slasher.DecSlashPoints(ctx, 1, addr)
	c.Assert(keeper.slashPoints[addr.String()], Equals, int64(0))
}

// TestSlashVaultToLPWithPoolLoss: the penalty is sized on penaltyCoins while
// the pool is reconciled for poolLossCoins only.
func (s *SlashingVCURSuite) TestSlashVaultToLPWithPoolLoss(c *C) {
	ctx, mgr := setupManagerForTest(c)
	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())

	node := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, node), IsNil)
	nodeBond := cosmos.NewUint(100_000 * common.One)
	SetupLiquidityBondForTestV105(c, ctx, mgr.Keeper(), common.BNBAsset, node.BondAddress, node, nodeBond)
	acc, err := node.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(node.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{BondAddress: acc, Bonded: true})
	c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)

	vault := GetRandomVault()
	vault.Type = YggdrasilVault
	vault.Status = types2.VaultStatus_ActiveVault
	vault.PubKey = node.PubKeySet.Secp256k1
	vault.Membership = []string{node.PubKeySet.Secp256k1.String()}
	vault.Coins = common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(2000*common.One)))
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	btcPool.LPUnits = cosmos.NewUint(1000 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	// Penalty on 100 BTC (e.g. 60 coins + 40 gas the GasManager reconciles), pool loss 60 BTC.
	penalty := common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)))
	poolLoss := common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(60*common.One)))
	expectedSubsidy := btcPool.AssetValueInRune(cosmos.NewUint(60 * common.One))
	c.Assert(slasher.SlashVaultToLPWithPoolLoss(ctx, vault.PubKey, penalty, poolLoss, mgr, true), IsNil)

	// 1.5x the CACAO value of the full penalty (1:1 pool) is slashed from the bond.
	calcNodeBond, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)
	slash := cosmos.NewUint(100 * common.One).MulUint64(3).QuoUint64(2)
	expectedBond := nodeBond.MulUint64(2).Sub(slash)
	c.Assert(calcNodeBond.Uint64(), Equals, expectedBond.Uint64(), Commentf("expected %d, got %d", expectedBond.Uint64(), calcNodeBond.Uint64()))

	// Only the pool loss is debited from (and subsidised into) the pool.
	after, err := mgr.Keeper().GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(after.BalanceAsset.Equal(cosmos.NewUint(940*common.One)), Equals, true, Commentf("%s", after.BalanceAsset))
	c.Check(after.BalanceCacao.Equal(btcPool.BalanceCacao.Add(expectedSubsidy)), Equals, true, Commentf("expected %s, got %s", btcPool.BalanceCacao.Add(expectedSubsidy), after.BalanceCacao))
	c.Check(after.Status, Not(Equals), PoolSuspended)

	// An empty pool loss keeps the penalty and leaves the pool untouched.
	bondBefore := calcNodeBond
	c.Assert(slasher.SlashVaultToLPWithPoolLoss(ctx, vault.PubKey, penalty, common.Coins{}, mgr, true), IsNil)
	calcNodeBond, err = mgr.Keeper().CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)
	c.Check(calcNodeBond.LT(bondBefore), Equals, true, Commentf("penalty must still apply with no pool loss"))
	after2, err := mgr.Keeper().GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(after2.BalanceAsset.Equal(after.BalanceAsset), Equals, true)
	c.Check(after2.BalanceCacao.Equal(after.BalanceCacao), Equals, true)
	c.Check(after2.Status, Not(Equals), PoolSuspended)
}

func (s *SlashingVCURSuite) TestSlashVault(c *C) {
	ctx, mgr := setupManagerForTest(c)
	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
	// when coins are empty , it should return nil
	c.Assert(slasher.SlashVaultToLP(ctx, GetRandomPubKey(), common.NewCoins(), mgr, true), IsNil)

	// when vault is not available , it should return an error
	err := slasher.SlashVaultToLP(ctx, GetRandomPubKey(), common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))), mgr, true)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, types.ErrVaultNotFound), Equals, true)

	// create a node
	node := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, node), IsNil)
	nodeBond := cosmos.NewUint(100_000 * common.One)
	SetupLiquidityBondForTestV105(c, ctx, mgr.Keeper(), common.BNBAsset, node.BondAddress, node, nodeBond)
	acc, err := node.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(node.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{
		BondAddress: acc,
		Bonded:      true,
	})
	c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)

	vault := GetRandomVault()
	vault.Type = YggdrasilVault
	vault.Status = types2.VaultStatus_ActiveVault
	vault.PubKey = node.PubKeySet.Secp256k1
	vault.Membership = []string{
		node.PubKeySet.Secp256k1.String(),
	}
	vault.Coins = common.NewCoins(
		common.NewCoin(common.BTCAsset, cosmos.NewUint(2000*common.One)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	// setup btc pool
	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	btcPool.LPUnits = cosmos.NewUint(1000 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	stolen := common.NewCoin(common.BTCAsset, cosmos.NewUint(1000*common.One))
	err = slasher.SlashVaultToLP(ctx, vault.PubKey, common.NewCoins(stolen), mgr, true)
	c.Assert(err, IsNil)
	calcNodeBond, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)

	slash := stolen.Amount.MulUint64(3).QuoUint64(2)
	expectedBond := nodeBond.MulUint64(2).Sub(slash)
	c.Assert(expectedBond.Uint64(), Equals, calcNodeBond.Uint64(), Commentf("expected %d, got %d", expectedBond.Uint64(), calcNodeBond.Uint64()))

	// Test without pol withdraw (asgard not setup so no toi)
	polAddress, err := mgr.Keeper().GetModuleAddress(ReserveName)
	c.Assert(err, IsNil)
	polLP, err := mgr.Keeper().CalcTotalBondableLiquidity(ctx, polAddress)
	c.Assert(err, IsNil)
	c.Assert(polLP.Uint64(), Equals, slash.Uint64(), Commentf("expected %d, got %d", slash.Sub(stolen.Amount).Uint64(), polLP.Uint64()))

	// add one more node , slash asgard
	node1 := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, node1), IsNil)
	node1Bond := cosmos.NewUint(100_000 * common.One)
	SetupLiquidityBondForTestV105(c, ctx, mgr.Keeper(), common.BNBAsset, node1.BondAddress, node1, node1Bond)
	acc, err = node1.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp = NewBondProviders(node1.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{
		BondAddress: acc,
		Bonded:      true,
	})
	c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)

	// Reset btc pool
	btcPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	btcPool.LPUnits = cosmos.NewUint(1000 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	// Setup vault.
	vault1 := GetRandomVault()
	vault1.Type = AsgardVault
	vault1.Status = types2.VaultStatus_ActiveVault
	vault1.PubKey = GetRandomPubKey()
	vault1.Membership = []string{
		node.PubKeySet.Secp256k1.String(),
		node1.PubKeySet.Secp256k1.String(),
	}
	vault1.Coins = common.NewCoins(
		common.NewCoin(common.BTCAsset, cosmos.NewUint(2000*common.One)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault1), IsNil)

	mgr.Keeper().SetMimir(ctx, "PauseOnSlashThreshold", 1)

	// Slash action.
	err = slasher.SlashVaultToLP(ctx, vault1.PubKey, common.NewCoins(stolen), mgr, true)
	c.Assert(err, IsNil)

	nodeBondAfterSlash, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)
	node1BondAfterSlash, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, node1)
	c.Assert(err, IsNil)

	// approx. 3000 * common.One from first and this second slash
	c.Assert(nodeBondAfterSlash.Uint64(), Equals, uint64(19775282308656), Commentf("expected %d, got %d", 19775282308656, nodeBondAfterSlash.Uint64()))
	c.Assert(node1BondAfterSlash.Uint64(), Equals, uint64(19924717691342), Commentf("expected %d, got %d", 19924717691342, node1BondAfterSlash.Uint64()))

	slashed := cosmos.NewUint(400_000 * common.One).Sub(nodeBondAfterSlash).Sub(node1BondAfterSlash)
	// Test without pol withdraw (asgard not setup so no toi)
	polLP, err = mgr.Keeper().CalcTotalBondableLiquidity(ctx, polAddress)
	c.Assert(err, IsNil)
	c.Assert(polLP.Uint64(), Equals, slashed.Uint64(), Commentf("expected %d, got %d", slashed.Uint64(), polLP.Uint64()))

	val, err := mgr.Keeper().GetMimir(ctx, mimirStopFundYggdrasil)
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(18), Commentf("%d", val))

	val, err = mgr.Keeper().GetMimir(ctx, "HaltBTCChain")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(18), Commentf("%d", val))
}

type TestSlashNodeAccountLPKeeper struct {
	keeper.Keeper
	failCalcBond                     bool
	zeroBond                         bool
	failGetPolAddr                   bool
	failGetBondProviders             bool
	failGetLiquidityProviderByAssets bool
	failGetPool                      bool
	failGetLP                        bool
}

func (k *TestSlashNodeAccountLPKeeper) CalcNodeLiquidityBond(ctx cosmos.Context, na NodeAccount) (cosmos.Uint, error) {
	if k.failCalcBond {
		return cosmos.ZeroUint(), errKaboom
	}
	if k.zeroBond {
		return cosmos.ZeroUint(), nil
	}
	return k.Keeper.CalcNodeLiquidityBond(ctx, na)
}

func (k *TestSlashNodeAccountLPKeeper) GetModuleAddress(module string) (common.Address, error) {
	if k.failGetPolAddr {
		return common.NoAddress, errKaboom
	}
	return k.Keeper.GetModuleAddress(ReserveName)
}

func (k *TestSlashNodeAccountLPKeeper) GetBondProviders(ctx cosmos.Context, nodeAddr cosmos.AccAddress) (BondProviders, error) {
	if k.failGetBondProviders {
		return BondProviders{}, errKaboom
	}
	return k.Keeper.GetBondProviders(ctx, nodeAddr)
}

func (k *TestSlashNodeAccountLPKeeper) GetLiquidityProviderByAssets(ctx cosmos.Context, assets common.Assets, assetAddr common.Address) (LiquidityProviders, error) {
	if k.failGetLiquidityProviderByAssets {
		return LiquidityProviders{}, errKaboom
	}
	return k.Keeper.GetLiquidityProviderByAssets(ctx, assets, assetAddr)
}

func (k *TestSlashNodeAccountLPKeeper) GetPool(ctx cosmos.Context, asset common.Asset) (Pool, error) {
	if k.failGetPool {
		return Pool{}, errKaboom
	}
	return k.Keeper.GetPool(ctx, asset)
}

func (k *TestSlashNodeAccountLPKeeper) GetLiquidityProvider(ctx cosmos.Context, asset common.Asset, lpAddr common.Address) (LiquidityProvider, error) {
	if k.failGetLP {
		return LiquidityProvider{}, errKaboom
	}
	return k.Keeper.GetLiquidityProvider(ctx, asset, lpAddr)
}

func (s *SlashingVCURSuite) TestSlashNodeAccountLP(c *C) {
	ctx, mgr := setupManagerForTest(c)
	keeper := &TestSlashNodeAccountLPKeeper{
		Keeper: mgr.Keeper(),
	}

	slasher := newSlasherVCUR(keeper, mgr.EventMgr())
	// when slash is zero
	amt, poolAmts, err := slasher.SlashNodeAccountLP(ctx, GetRandomValidatorNode(NodeActive), cosmos.ZeroUint())
	c.Assert(err, IsNil)
	c.Assert(amt.IsZero(), Equals, true)
	c.Assert(poolAmts, IsNil)

	// when node is genesis node it should return nil
	acc, err := cosmos.AccAddressFromBech32(GenesisNodes[0])
	c.Assert(err, IsNil)
	add, err := common.NewAddress(GenesisNodes[0], GetCurrentVersion())
	c.Assert(err, IsNil)
	na := GetRandomValidatorNode(NodeActive)
	na.NodeAddress = acc
	na.BondAddress = add
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	amt, poolAmts, err = slasher.SlashNodeAccountLP(ctx, na, cosmos.NewUint(1))
	c.Assert(err, IsNil)
	c.Assert(amt.IsZero(), Equals, true)
	c.Assert(poolAmts, IsNil)

	// error on calc bond should return error
	na = GetRandomValidatorNode(NodeActive)
	keeper.failCalcBond = true
	amt, _, err = slasher.SlashNodeAccountLP(ctx, na, cosmos.NewUint(1))
	c.Assert(err, NotNil)
	c.Assert(amt.IsZero(), Equals, true)
	keeper.failCalcBond = false

	// error on get pol address should return error
	keeper.failGetPolAddr = true
	amt, poolAmts, err = slasher.SlashNodeAccountLP(ctx, na, cosmos.NewUint(1))
	c.Assert(err, NotNil)
	c.Assert(amt.IsZero(), Equals, true)
	c.Assert(poolAmts, IsNil)
	keeper.failGetPolAddr = false

	// node without bond should return an error
	keeper.zeroBond = true
	amt, poolAmts, err = slasher.SlashNodeAccountLP(ctx, na, cosmos.NewUint(1))
	c.Assert(err, NotNil)
	c.Assert(amt.IsZero(), Equals, true)
	c.Assert(poolAmts, IsNil)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	keeper.zeroBond = false

	// initialize btc pool
	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.LPUnits = cosmos.NewUint(90 * common.One)
	btcPool.BalanceCacao = cosmos.NewUint(90 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(90 * common.One)
	c.Assert(keeper.Keeper.SetPool(ctx, btcPool), IsNil)

	// slash is greater than bond should slash all bond
	nodeBond := cosmos.NewUint(10 * common.One)
	bp := NewBondProviders(na.NodeAddress)
	acc, err = na.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp.Providers = append(bp.Providers, BondProvider{
		BondAddress: acc,
		Bonded:      true,
	})
	c.Assert(keeper.Keeper.SetBondProviders(ctx, bp), IsNil)
	c.Assert(keeper.Keeper.SetNodeAccount(ctx, na), IsNil)
	SetupLiquidityBondForTestV105(c, ctx, keeper.Keeper, common.BTCAsset, na.BondAddress, na, nodeBond)
	amt, poolAmts, err = slasher.SlashNodeAccountLP(ctx, na, cosmos.NewUint(101*common.One))
	c.Assert(err, IsNil)
	c.Assert(amt.Uint64(), Equals, uint64(20*common.One))
	c.Assert(poolAmts, HasLen, 1)
	nodeBond, err = keeper.CalcNodeLiquidityBond(ctx, na)
	c.Log("node bond", nodeBond.Uint64())
	c.Assert(err, IsNil)
	c.Assert(nodeBond.IsZero(), Equals, true)

	// Re-establish bond provider after full slash cleanup set Bonded=false
	bp = NewBondProviders(na.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{
		BondAddress: acc,
		Bonded:      true,
	})
	c.Assert(keeper.Keeper.SetBondProviders(ctx, bp), IsNil)

	// fail to get liquidity provider by assets should continue
	keeper.failGetLiquidityProviderByAssets = true
	btcPool.Asset = common.BTCAsset
	btcPool.LPUnits = cosmos.NewUint(90 * common.One)
	btcPool.BalanceCacao = cosmos.NewUint(90 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(90 * common.One)
	nodeBond = cosmos.NewUint(10 * common.One)
	c.Assert(keeper.Keeper.SetPool(ctx, btcPool), IsNil)
	SetupLiquidityBondForTestV105(c, ctx, keeper.Keeper, common.BTCAsset, na.BondAddress, na, nodeBond)
	amt, poolAmts, err = slasher.SlashNodeAccountLP(ctx, na, cosmos.NewUint(3*common.One))
	c.Assert(err, IsNil)
	c.Assert(amt.IsZero(), Equals, true)
	c.Assert(poolAmts, IsNil)
	nodeBond, err = keeper.CalcNodeLiquidityBond(ctx, na)
	c.Assert(err, IsNil)
	c.Assert(nodeBond.Uint64(), Equals, uint64(20*common.One), Commentf("expected %d, got %d", 10*common.One, nodeBond.Uint64()))
	keeper.failGetLiquidityProviderByAssets = false

	// fail to get pool should continue to next asset
	keeper.failGetPool = true
	amt, poolAmts, err = slasher.SlashNodeAccountLP(ctx, na, cosmos.NewUint(3*common.One))
	c.Assert(err, IsNil)
	c.Assert(amt.IsZero(), Equals, true)
	c.Assert(poolAmts, IsNil)
	nodeBond, err = keeper.CalcNodeLiquidityBond(ctx, na)
	c.Assert(err, IsNil)
	c.Assert(nodeBond.Uint64(), Equals, uint64(20*common.One))
	keeper.failGetPool = false

	// fail to get LP should skip that asset
	keeper.failGetLP = true
	amt, poolAmts, err = slasher.SlashNodeAccountLP(ctx, na, cosmos.NewUint(3*common.One))
	c.Assert(err, IsNil)
	c.Assert(amt.IsZero(), Equals, true)
	c.Assert(poolAmts, IsNil)
	nodeBond, err = keeper.CalcNodeLiquidityBond(ctx, na)
	c.Assert(err, IsNil)
	c.Assert(nodeBond.Uint64(), Equals, uint64(20*common.One))
	keeper.failGetLP = false

	// happy path
	amt, poolAmts, err = slasher.SlashNodeAccountLP(ctx, na, cosmos.NewUint(3*common.One))
	c.Assert(err, IsNil)
	c.Assert(amt.Uint64(), Equals, uint64(3*common.One))
	c.Assert(len(poolAmts), Equals, 1)
	c.Assert(poolAmts[0].Amount, Equals, int64(3*common.One))
	lp, err := keeper.Keeper.GetLiquidityProvider(ctx, common.BTCAsset, na.BondAddress)
	c.Assert(err, IsNil)
	c.Assert(lp.Units.Uint64(), Equals, uint64(8_50000000), Commentf("expected %d, got %d", 7*common.One, lp.Units.Uint64()))
}

func (s *SlashingVCURSuite) TestNetworkShouldNotSlashMorethanVaultAmount(c *C) {
	ctx, mgr := setupManagerForTest(c)
	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())

	// create a node
	node := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, node), IsNil)
	nodeBond := cosmos.NewUint(1000000 * common.One)
	SetupLiquidityBondForTestV105(c, ctx, mgr.Keeper(), common.BNBAsset, node.BondAddress, node, nodeBond)
	acc, err := node.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(node.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{
		BondAddress: acc,
		Bonded:      true,
	})
	c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)

	vault := GetRandomVault()
	vault.Type = YggdrasilVault
	vault.Status = types2.VaultStatus_ActiveVault
	vault.PubKey = node.PubKeySet.Secp256k1
	vault.Membership = []string{
		node.PubKeySet.Secp256k1.String(),
	}
	vault.Coins = common.NewCoins(
		common.NewCoin(common.BTCAsset, cosmos.NewUint(1000*common.One/2)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	// setup btc pool
	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	btcPool.LPUnits = cosmos.NewUint(1000 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	// vault only has 0.5 BTC , however the outbound is 1 BTC , make sure we don't over slash the vault
	err = slasher.SlashVaultToLP(ctx, vault.PubKey, common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(1000*common.One))), mgr, true)
	c.Assert(err, IsNil)
	nodeTemp, err := mgr.Keeper().GetNodeAccountByPubKey(ctx, vault.PubKey)
	c.Assert(err, IsNil)
	calcNodeBond, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, nodeTemp)
	c.Assert(err, IsNil)
	expectedBond := cosmos.NewUint(1999250 * common.One)
	c.Assert(calcNodeBond.Uint64(), Equals, expectedBond.Uint64(), Commentf("expected %d, got %d", expectedBond.Uint64(), calcNodeBond.Uint64()))

	// add one more node , slash asgard
	node1 := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, node1), IsNil)
	node1Bond := cosmos.NewUint(1_000_000 * common.One)
	SetupLiquidityBondForTestV105(c, ctx, mgr.Keeper(), common.BTCAsset, node1.BondAddress, node1, node1Bond)
	acc, err = node1.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp = NewBondProviders(node1.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{
		BondAddress: acc,
		Bonded:      true,
	})
	c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)

	vault1 := GetRandomVault()
	vault1.Type = AsgardVault
	vault1.Status = types2.VaultStatus_ActiveVault
	vault1.PubKey = GetRandomPubKey()
	vault1.Membership = []string{
		node.PubKeySet.Secp256k1.String(),
		node1.PubKeySet.Secp256k1.String(),
	}
	vault1.Coins = common.NewCoins(
		common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One/2)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault1), IsNil)

	nodeBeforeSlash, err := mgr.Keeper().GetNodeAccount(ctx, node.NodeAddress)
	c.Assert(err, IsNil)
	nodeBondBeforeSlash, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, nodeBeforeSlash)
	c.Assert(err, IsNil)
	node1BondBeforeSlash, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, node1)
	c.Assert(err, IsNil)
	mgr.Keeper().SetMimir(ctx, "PauseOnSlashThreshold", 1)

	// reset btc pool
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	btcPool.LPUnits = cosmos.NewUint(1000 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	// Slash action.
	err = slasher.SlashVaultToLP(ctx, vault1.PubKey, common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))), mgr, true)
	c.Assert(err, IsNil)

	nodeBondAfterSlash, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)
	node1BondAfterSlash, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, node1)
	c.Assert(err, IsNil)

	c.Check(nodeBondBeforeSlash.GT(nodeBondAfterSlash), Equals, true, Commentf("Difference of %d", nodeBondBeforeSlash.Sub(nodeBondAfterSlash).Uint64()))
	c.Check(node1BondBeforeSlash.GT(node1BondAfterSlash), Equals, true, Commentf("Difference of %d", node1BondBeforeSlash.Sub(node1BondAfterSlash).Uint64()))

	val, err := mgr.Keeper().GetMimir(ctx, mimirStopFundYggdrasil)
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(18), Commentf("%d", val))

	val, err = mgr.Keeper().GetMimir(ctx, "HaltBTCChain")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(18), Commentf("%d", val))
	// Only admin lifts a theft-slash halt.
	c.Assert(mgr.Keeper().HasAdminMimirLock(ctx, "HaltBTCChain"), Equals, true)

	node2 := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, node2), IsNil)
	SetupLiquidityBondForTestV105(c, ctx, mgr.Keeper(), common.BTCAsset, node.BondAddress, node, cosmos.NewUint(1000*common.One))

	vault = GetRandomYggVault()
	vault.Status = types2.VaultStatus_ActiveVault
	vault.PubKey = node.PubKeySet.Secp256k1
	vault.Membership = []string{
		node2.PubKeySet.Secp256k1.String(),
	}
	vault.Coins = common.NewCoins(
		common.NewCoin(common.BTCAsset, cosmos.NewUint(4000*common.One)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	err = slasher.SlashVaultToLP(ctx, vault.PubKey, common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(2000*common.One))), mgr, true)
	c.Assert(err, IsNil)
}

func (s *SlashingVCURSuite) TestNeedsNewVault(c *C) {
	ctx, mgr := setupManagerForTest(c)

	inhash := GetRandomTxHash()
	outhash := GetRandomTxHash()
	pk1 := GetRandomPubKey()
	pk2 := GetRandomPubKey()
	pk3 := GetRandomPubKey()
	sig1, _ := pk1.GetMayaAddress()
	sig2, _ := pk2.GetMayaAddress()
	sig3, _ := pk3.GetMayaAddress()
	pk := GetRandomPubKey()
	tx := GetRandomTx()
	tx.ID = outhash
	obs := NewObservedTx(tx, 0, pk, 0)
	obs.ObservedPubKey = pk
	obs.Signers = []string{sig1.String(), sig2.String(), sig3.String()}
	vault := GetRandomVault()
	vault.Membership = []string{pk1.String(), pk2.String(), pk3.String()}

	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())

	c.Assert(len(tx.Coins), Equals, 1)
	toi := TxOutItem{
		InHash:      inhash,
		Coin:        tx.Coins[0],
		VaultPubKey: pk,
	}

	c.Check(slasher.needsNewVault(ctx, mgr, vault, 300, 1, toi), Equals, true)

	vault.Membership = []string{pk1.String(), pk2.String(), pk3.String()}

	voter := NewObservedTxVoter(outhash, []ObservedTx{obs})
	mgr.Keeper().SetObservedTxOutVoter(ctx, voter)

	mgr.Keeper().SetObservedLink(ctx, inhash, outhash)

	c.Check(slasher.needsNewVault(ctx, mgr, vault, 300, 1, toi), Equals, false)
	ctx = ctx.WithBlockHeight(600)
	c.Check(slasher.needsNewVault(ctx, mgr, vault, 300, 1, toi), Equals, false)
	ctx = ctx.WithBlockHeight(900)
	c.Check(slasher.needsNewVault(ctx, mgr, vault, 300, 1, toi), Equals, false)

	// test that more than 2/3rd will always return false
	ctx = ctx.WithBlockHeight(999999999)
	c.Check(slasher.needsNewVault(ctx, mgr, vault, 300, 1, toi), Equals, false)
}

func (s *SlashingVCURSuite) TestNeedsNewVaultEdDSA(c *C) {
	ctx, mgr := setupManagerForTest(c)

	inhash := GetRandomTxHash()
	outhash := GetRandomTxHash()
	pk1 := GetRandomPubKey()
	pk2 := GetRandomPubKey()
	pk3 := GetRandomPubKey()
	sig1, _ := pk1.GetMayaAddress()
	sig2, _ := pk2.GetMayaAddress()
	sig3, _ := pk3.GetMayaAddress()

	// Use separate ECDSA and EdDSA keys for the vault, as would be the case for SOL.
	ecdsaPK := GetRandomPubKey()
	eddsaPK := GetRandomPubKey()

	tx := GetRandomTx()
	tx.ID = outhash
	obs := NewObservedTx(tx, 0, eddsaPK, 0)
	obs.ObservedPubKey = eddsaPK // observation uses the EdDSA key (as SOL bifrost would)
	obs.Signers = []string{sig1.String(), sig2.String(), sig3.String()}

	vault := GetRandomVault()
	vault.Membership = []string{pk1.String(), pk2.String(), pk3.String()}

	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())

	c.Assert(len(tx.Coins), Equals, 1)
	toi := TxOutItem{
		InHash:           inhash,
		Coin:             tx.Coins[0],
		VaultPubKey:      ecdsaPK, // ECDSA key on the toi
		VaultPubKeyEddsa: eddsaPK, // EdDSA key on the toi
	}

	// No observation yet, should need new vault.
	c.Check(slasher.needsNewVault(ctx, mgr, vault, 300, 1, toi), Equals, true)

	voter := NewObservedTxVoter(outhash, []ObservedTx{obs})
	mgr.Keeper().SetObservedTxOutVoter(ctx, voter)
	mgr.Keeper().SetObservedLink(ctx, inhash, outhash)

	// Observation exists with EdDSA key matching toi.VaultPubKeyEddsa,
	// even though it doesn't match toi.VaultPubKey (ECDSA). Should NOT need new vault.
	c.Check(slasher.needsNewVault(ctx, mgr, vault, 300, 1, toi), Equals, false)

	// Confirm it still returns false at later block heights.
	ctx = ctx.WithBlockHeight(999999999)
	c.Check(slasher.needsNewVault(ctx, mgr, vault, 300, 1, toi), Equals, false)
}

// firstQueuedSwap returns the first MsgSwap found in the (single) swap queue.
// Maya has no advanced swap queue, so only the standard queue is checked.
func firstQueuedSwap(ctx cosmos.Context, mgr *Mgrs) (bool, MsgSwap) {
	var msg MsgSwap
	iter := mgr.Keeper().GetSwapQueueIterator(ctx)
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		if err := mgr.Keeper().Cdc().Unmarshal(iter.Value(), &msg); err == nil {
			return true, msg
		}
	}
	return false, msg
}

func (s *SlashingVCURSuite) TestTreasuryRecoveryForMaxAttempts(c *C) {
	ctx, mgr := setupManagerForTest(c)

	// Setup a node and vault
	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	vault := GetRandomVault()
	vault.Type = AsgardVault
	vault.Status = types2.VaultStatus_ActiveVault
	vault.PubKey = na.PubKeySet.Secp256k1
	vault.Membership = []string{na.PubKeySet.Secp256k1.String()}
	vault.Coins = common.NewCoins(
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	// Setup pool
	pool := NewPool()
	pool.Asset = common.BTCAsset
	pool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	// Create tx out item
	inHash := GetRandomTxHash()
	txOutItem := TxOutItem{
		Chain:       common.BTCChain,
		InHash:      inHash,
		VaultPubKey: na.PubKeySet.Secp256k1,
		ToAddress:   GetRandomBTCAddress(),
		Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(1*common.One)),
		Memo:        fmt.Sprintf("OUT:%s", inHash.String()),
	}

	// Parse the memo
	memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), txOutItem.Memo)
	c.Assert(err, IsNil)
	c.Assert(memo.IsOutbound(), Equals, true, Commentf("Memo should be outbound"))

	// Directly call sendFailedOutboundToTreasury
	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
	err = slasher.sendFailedOutboundToTreasury(ctx, mgr, txOutItem, vault, memo)
	c.Assert(err, IsNil, Commentf("sendFailedOutboundToTreasury should not error"))

	hasSwap, _ := firstQueuedSwap(ctx, mgr)
	c.Assert(hasSwap, Equals, true, Commentf("Expected a swap to be queued for treasury recovery"))
}

func (s *SlashingVCURSuite) TestTreasuryRecoveryWithDifferentMemoTypes(c *C) {
	ctx, mgr := setupManagerForTest(c)

	testCases := []struct {
		name          string
		memo          string
		shouldRecover bool
	}{
		{
			name:          "outbound memo should recover",
			memo:          fmt.Sprintf("OUT:%s", GetRandomTxHash()),
			shouldRecover: true,
		},
		{
			name:          "refund memo should recover",
			memo:          fmt.Sprintf("REFUND:%s", GetRandomTxHash()),
			shouldRecover: true,
		},
		{
			name:          "ragnarok memo should recover",
			memo:          fmt.Sprintf("RAGNAROK:%d", 12345),
			shouldRecover: true,
		},
		{
			name:          "migrate memo should not recover (internal)",
			memo:          fmt.Sprintf("MIGRATE:%d", 12345),
			shouldRecover: false,
		},
	}

	for _, tc := range testCases {
		c.Logf("Test case: %s", tc.name)

		// Setup vault
		na := GetRandomValidatorNode(NodeActive)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

		vault := GetRandomVault()
		vault.Type = AsgardVault
		vault.Status = types2.VaultStatus_ActiveVault
		vault.PubKey = na.PubKeySet.Secp256k1
		vault.Membership = []string{na.PubKeySet.Secp256k1.String()}
		vault.Coins = common.NewCoins(
			common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)),
		)
		c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

		// Setup pool for non-CACAO assets
		pool := NewPool()
		pool.Asset = common.BTCAsset
		pool.BalanceCacao = cosmos.NewUint(1000 * common.One)
		pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
		pool.Status = PoolAvailable
		c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

		// Create tx out item
		inHash := GetRandomTxHash()
		txOutItem := TxOutItem{
			Chain:       common.BTCChain,
			InHash:      inHash,
			VaultPubKey: na.PubKeySet.Secp256k1,
			ToAddress:   GetRandomBTCAddress(),
			Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(1*common.One)),
			Memo:        tc.memo,
		}

		// Parse memo
		parsedMemo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), txOutItem.Memo)
		c.Assert(err, IsNil)

		// Check if memo matches expected outbound type
		c.Assert(parsedMemo.IsOutbound(), Equals, tc.shouldRecover, Commentf("Memo type mismatch for %s", tc.name))

		// If this should recover, test the sendFailedOutboundToTreasury function
		if tc.shouldRecover {
			slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
			err = slasher.sendFailedOutboundToTreasury(ctx, mgr, txOutItem, vault, parsedMemo)
			c.Assert(err, IsNil, Commentf("sendFailedOutboundToTreasury should not error for %s", tc.name))

			hasSwap, _ := firstQueuedSwap(ctx, mgr)
			c.Assert(hasSwap, Equals, true, Commentf("Expected swap to be queued for %s", tc.name))
		}
	}
}

func (s *SlashingVCURSuite) TestReverseSwapForFailedSwapOutbound(c *C) {
	ctx, mgr := setupManagerForTest(c)

	// Setup a node and vault
	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	vault := GetRandomVault()
	vault.Type = AsgardVault
	vault.Status = types2.VaultStatus_ActiveVault
	vault.PubKey = na.PubKeySet.Secp256k1
	vault.Membership = []string{na.PubKeySet.Secp256k1.String()}
	vault.Coins = common.NewCoins(
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)),
		common.NewCoin(common.ETHAsset, cosmos.NewUint(100*common.One)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	// Setup pools for both assets
	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	btcPool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	ethPool := NewPool()
	ethPool.Asset = common.ETHAsset
	ethPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	ethPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	ethPool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, ethPool), IsNil)

	// Create original swap transaction: ETH -> BTC
	inHash := GetRandomTxHash()
	ethAddr := GetRandomETHAddress()
	btcAddr := GetRandomBTCAddress()
	swapMemo := fmt.Sprintf("=:BTC.BTC:%s", btcAddr.String())

	originalTx := common.Tx{
		ID:          inHash,
		Chain:       common.ETHChain,
		FromAddress: ethAddr,
		ToAddress:   GetRandomETHAddress(), // vault address
		Coins:       common.Coins{common.NewCoin(common.ETHAsset, cosmos.NewUint(10*common.One))},
		Memo:        swapMemo,
		Gas:         common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(1000000))},
	}

	observedTx := NewObservedTx(originalTx, ctx.BlockHeight(), vault.PubKey, ctx.BlockHeight())
	observedTx.Status = types2.Status_done

	// Save the observed tx voter
	voter := NewObservedTxVoter(inHash, []ObservedTx{observedTx})
	voter.FinalisedHeight = ctx.BlockHeight()
	voter.Tx = observedTx
	mgr.Keeper().SetObservedTxInVoter(ctx, voter)

	// Create the failed outbound (BTC output that couldn't be sent)
	txOutItem := TxOutItem{
		Chain:       common.BTCChain,
		InHash:      inHash,
		VaultPubKey: na.PubKeySet.Secp256k1,
		ToAddress:   btcAddr,
		Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(1*common.One)),
		Memo:        fmt.Sprintf("OUT:%s", inHash.String()),
	}

	// Parse the outbound memo
	memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), txOutItem.Memo)
	c.Assert(err, IsNil)
	c.Assert(memo.IsOutbound(), Equals, true)

	// Call sendFailedOutboundToTreasury - it should detect this is a swap and do a reverse swap
	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
	err = slasher.sendFailedOutboundToTreasury(ctx, mgr, txOutItem, vault, memo)
	c.Assert(err, IsNil, Commentf("sendFailedOutboundToTreasury should not error"))

	// Verify a reverse swap was queued: BTC -> ETH back to original sender
	hasSwap, queuedSwap := firstQueuedSwap(ctx, mgr)
	c.Assert(hasSwap, Equals, true, Commentf("Expected reverse swap to be queued"))
	c.Assert(queuedSwap.Tx.Coins[0].Asset.Equals(common.BTCAsset), Equals, true,
		Commentf("Swap should be from BTC (failed asset)"))
	c.Assert(queuedSwap.TargetAsset.Equals(common.ETHAsset), Equals, true,
		Commentf("Swap should be to ETH (original asset)"))
	c.Assert(queuedSwap.Destination.Equals(ethAddr), Equals, true,
		Commentf("Swap should send back to original sender"))
	c.Assert(queuedSwap.TradeTarget.IsZero(), Equals, true,
		Commentf("Reverse swap should have no slip limit"))
}

func (s *SlashingVCURSuite) TestReverseSwapWithCustomRefundAddress(c *C) {
	ctx, mgr := setupManagerForTest(c)

	// Setup a node and vault
	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	vault := GetRandomVault()
	vault.Type = AsgardVault
	vault.Status = types2.VaultStatus_ActiveVault
	vault.PubKey = na.PubKeySet.Secp256k1
	vault.Membership = []string{na.PubKeySet.Secp256k1.String()}
	vault.Coins = common.NewCoins(
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)),
		common.NewCoin(common.ETHAsset, cosmos.NewUint(100*common.One)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	// Setup pools
	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	btcPool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	ethPool := NewPool()
	ethPool.Asset = common.ETHAsset
	ethPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	ethPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	ethPool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, ethPool), IsNil)

	// Create original swap transaction with custom refund address: ETH -> BTC
	inHash := GetRandomTxHash()
	ethAddr := GetRandomETHAddress()
	customRefundAddr := GetRandomETHAddress()
	btcAddr := GetRandomBTCAddress()
	// Format: =:ASSET:DESTINATION/REFUND:LIMIT
	swapMemo := fmt.Sprintf("=:BTC.BTC:%s/%s", btcAddr.String(), customRefundAddr.String())

	originalTx := common.Tx{
		ID:          inHash,
		Chain:       common.ETHChain,
		FromAddress: ethAddr,
		ToAddress:   GetRandomETHAddress(),
		Coins:       common.Coins{common.NewCoin(common.ETHAsset, cosmos.NewUint(10*common.One))},
		Memo:        swapMemo,
		Gas:         common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(1000000))},
	}

	observedTx := NewObservedTx(originalTx, ctx.BlockHeight(), vault.PubKey, ctx.BlockHeight())
	observedTx.Status = types2.Status_done

	voter := NewObservedTxVoter(inHash, []ObservedTx{observedTx})
	voter.FinalisedHeight = ctx.BlockHeight()
	voter.Tx = observedTx
	mgr.Keeper().SetObservedTxInVoter(ctx, voter)

	// Create the failed outbound
	txOutItem := TxOutItem{
		Chain:       common.BTCChain,
		InHash:      inHash,
		VaultPubKey: na.PubKeySet.Secp256k1,
		ToAddress:   btcAddr,
		Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(1*common.One)),
		Memo:        fmt.Sprintf("OUT:%s", inHash.String()),
	}

	memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), txOutItem.Memo)
	c.Assert(err, IsNil)

	// Call sendFailedOutboundToTreasury
	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
	err = slasher.sendFailedOutboundToTreasury(ctx, mgr, txOutItem, vault, memo)
	c.Assert(err, IsNil)

	// Verify the reverse swap uses the custom refund address
	hasSwap, queuedSwap := firstQueuedSwap(ctx, mgr)
	c.Assert(hasSwap, Equals, true, Commentf("Expected reverse swap to be queued"))
	c.Assert(queuedSwap.Destination.Equals(customRefundAddr), Equals, true,
		Commentf("Reverse swap should use custom refund address"))
}

func (s *SlashingVCURSuite) TestReverseSwapFallbackToTreasury(c *C) {
	ctx, mgr := setupManagerForTest(c)

	// Setup a node and vault
	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	vault := GetRandomVault()
	vault.Type = AsgardVault
	vault.Status = types2.VaultStatus_ActiveVault
	vault.PubKey = na.PubKeySet.Secp256k1
	vault.Membership = []string{na.PubKeySet.Secp256k1.String()}
	vault.Coins = common.NewCoins(
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	// Setup only BTC pool (no ETH pool for reverse swap)
	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	btcPool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	// Create failed outbound WITHOUT an original observed tx
	// This simulates a case where we can't retrieve the original transaction
	inHash := GetRandomTxHash()
	txOutItem := TxOutItem{
		Chain:       common.BTCChain,
		InHash:      inHash,
		VaultPubKey: na.PubKeySet.Secp256k1,
		ToAddress:   GetRandomBTCAddress(),
		Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(1*common.One)),
		Memo:        fmt.Sprintf("OUT:%s", inHash.String()),
	}

	memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), txOutItem.Memo)
	c.Assert(err, IsNil)

	// Call sendFailedOutboundToTreasury - should fall back to treasury since no original tx
	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
	err = slasher.sendFailedOutboundToTreasury(ctx, mgr, txOutItem, vault, memo)
	c.Assert(err, IsNil)

	// Verify a treasury recovery swap was queued (BTC -> CACAO to treasury)
	hasSwap, queuedSwap := firstQueuedSwap(ctx, mgr)
	c.Assert(hasSwap, Equals, true, Commentf("Expected treasury recovery swap to be queued"))
	c.Assert(queuedSwap.TargetAsset.Equals(common.BaseAsset()), Equals, true,
		Commentf("Treasury recovery should swap to CACAO"))
	c.Assert(queuedSwap.Destination.Equals(common.TreasuryAddress), Equals, true,
		Commentf("Treasury recovery should send to treasury address"))
}

// TestLackSigningRagnarokNotRoutedToTreasury pins the ragnarok carve-out in
// LackSigning. LackSigning only loads the ObservedTxVoter for non-ragnarok memos, so
// for a ragnarok outbound the voter is the zero value: voter.FinalisedHeight is 0,
// which makes `attempts` the whole chain height (always >= MaxOutboundAttempts), and
// len(voter.OutTxs) is always 0, which defeats the outbound-in-progress guard. Without
// the carve-out a ragnarok payout would be swapped to CACAO and sent to the treasury
// after a single missed signing period. It must be dropped instead (v129 behaviour).
func (s *SlashingVCURSuite) TestLackSigningRagnarokNotRoutedToTreasury(c *C) {
	ctx, mgr := setupManagerForTest(c)

	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	vault := GetRandomVault()
	vault.Type = AsgardVault
	vault.Status = types2.VaultStatus_ActiveVault
	vault.PubKey = na.PubKeySet.Secp256k1
	vault.Membership = []string{na.PubKeySet.Secp256k1.String()}
	vault.Coins = common.NewCoins(
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	pool := NewPool()
	pool.Asset = common.BTCAsset
	pool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	// Enable the recovery path.
	mgr.Keeper().SetMimir(ctx, constants.MaxOutboundAttempts.String(), 1)
	signingTransPeriod := mgr.Keeper().GetConfigInt64(ctx, constants.SigningTransactionPeriod)

	// Schedule an unsigned ragnarok outbound, then advance so LackSigning inspects it.
	txOutHeight := ctx.BlockHeight()
	txOut := NewTxOut(txOutHeight)
	txOut.TxArray = append(txOut.TxArray, TxOutItem{
		Chain:       common.BTCChain,
		InHash:      GetRandomTxHash(),
		VaultPubKey: vault.PubKey,
		ToAddress:   GetRandomBTCAddress(),
		Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(1*common.One)),
		Memo:        fmt.Sprintf("RAGNAROK:%d", txOutHeight),
	})
	c.Assert(mgr.Keeper().SetTxOut(ctx, txOut), IsNil)
	ctx = ctx.WithBlockHeight(txOutHeight + signingTransPeriod)

	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
	c.Assert(slasher.LackSigning(ctx, mgr), IsNil)

	hasSwap, _ := firstQueuedSwap(ctx, mgr)
	c.Assert(hasSwap, Equals, false,
		Commentf("Ragnarok outbound must not be swapped to CACAO and sent to the treasury"))
}

// adaRecoveryVault builds an Asgard vault carrying both a secp256k1 PubKey and an
// ed25519 PubKeyEddsa, mirroring a real ADA-capable vault, and returns the vault
// together with a valid ADA address derived from its ed25519 key.
func adaRecoveryVault(c *C, na NodeAccount) (Vault, common.Address) {
	vault := GetRandomVault()
	vault.Type = AsgardVault
	vault.Status = types2.VaultStatus_ActiveVault
	vault.PubKey = na.PubKeySet.Secp256k1
	vault.PubKeyEddsa = GetRandomEd25519PubKey()
	vault.Membership = []string{na.PubKeySet.Secp256k1.String()}

	// Sanity check the premise of these tests: the secp256k1 key cannot derive an
	// ADA address, only the ed25519 key can.
	_, err := vault.PubKey.GetAddress(common.ADAChain)
	c.Assert(err, NotNil, Commentf("secp256k1 key must not derive an ADA address"))
	vaultADAAddr, err := vault.GetAddress(common.ADAChain)
	c.Assert(err, IsNil, Commentf("Vault.GetAddress must resolve ADA via PubKeyEddsa"))

	return vault, vaultADAAddr
}

// TestReverseSwapForFailedADAOutbound is the regression test for the ed25519 vault
// address bug: queueRecoverySwap derived the vault address from vault.PubKey
// (secp256k1), which common/pubkey.go rejects for ADA. Every ADA recovery therefore
// failed with "ADA address derivation requires ed25519 pubkey" -- both the reverse
// swap and the treasury fallback -- leaving the user's funds stranded in the vault
// with the txout item orphaned (see mainnet tx D2D265FE...B7CEA, DASH->ADA).
func (s *SlashingVCURSuite) TestReverseSwapForFailedADAOutbound(c *C) {
	ctx, mgr := setupManagerForTest(c)

	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	vault, vaultADAAddr := adaRecoveryVault(c, na)
	vault.Coins = common.NewCoins(
		common.NewCoin(common.ADAAsset, cosmos.NewUint(100*common.One)),
		common.NewCoin(common.DASHAsset, cosmos.NewUint(100*common.One)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	adaPool := NewPool()
	adaPool.Asset = common.ADAAsset
	adaPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	adaPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	adaPool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, adaPool), IsNil)

	dashPool := NewPool()
	dashPool.Asset = common.DASHAsset
	dashPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	dashPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	dashPool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, dashPool), IsNil)

	// Original swap: DASH -> ADA
	inHash := GetRandomTxHash()
	dashAddr := GetRandomDASHAddress()
	adaAddr, err := GetRandomEd25519PubKey().GetAddress(common.ADAChain)
	c.Assert(err, IsNil)

	originalTx := common.Tx{
		ID:          inHash,
		Chain:       common.DASHChain,
		FromAddress: dashAddr,
		ToAddress:   GetRandomDASHAddress(),
		Coins:       common.Coins{common.NewCoin(common.DASHAsset, cosmos.NewUint(1*common.One))},
		Memo:        fmt.Sprintf("=:ADA.ADA:%s", adaAddr.String()),
		Gas:         common.Gas{common.NewCoin(common.DASHAsset, cosmos.NewUint(10000))},
	}

	observedTx := NewObservedTx(originalTx, ctx.BlockHeight(), vault.PubKey, ctx.BlockHeight())
	observedTx.Status = types2.Status_done
	voter := NewObservedTxVoter(inHash, []ObservedTx{observedTx})
	voter.FinalisedHeight = ctx.BlockHeight()
	voter.Tx = observedTx
	mgr.Keeper().SetObservedTxInVoter(ctx, voter)

	// The ADA outbound that never got signed.
	txOutItem := TxOutItem{
		Chain:            common.ADAChain,
		InHash:           inHash,
		VaultPubKey:      vault.PubKey,
		VaultPubKeyEddsa: vault.PubKeyEddsa,
		ToAddress:        adaAddr,
		Coin:             common.NewCoin(common.ADAAsset, cosmos.NewUint(1*common.One)),
		Memo:             fmt.Sprintf("OUT:%s", inHash.String()),
	}

	memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), txOutItem.Memo)
	c.Assert(err, IsNil)
	c.Assert(memo.IsOutbound(), Equals, true)

	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
	err = slasher.sendFailedOutboundToTreasury(ctx, mgr, txOutItem, vault, memo)
	c.Assert(err, IsNil, Commentf("ADA recovery must not fail on vault address derivation"))

	// Reverse swap ADA -> DASH, back to the original sender.
	hasSwap, queuedSwap := firstQueuedSwap(ctx, mgr)
	c.Assert(hasSwap, Equals, true, Commentf("Expected reverse swap to be queued"))
	c.Assert(queuedSwap.Tx.Coins[0].Asset.Equals(common.ADAAsset), Equals, true,
		Commentf("Swap should be from ADA (failed asset)"))
	c.Assert(queuedSwap.TargetAsset.Equals(common.DASHAsset), Equals, true,
		Commentf("Swap should be to DASH (original asset)"))
	c.Assert(queuedSwap.Destination.Equals(dashAddr), Equals, true,
		Commentf("Swap should send back to original sender"))
	// The tracking address on the recovery tx must be the ed25519-derived vault address.
	c.Assert(queuedSwap.Tx.FromAddress.Equals(vaultADAAddr), Equals, true,
		Commentf("Recovery tx should be tagged with the ed25519 vault address"))
}

// TestTreasuryRecoveryForFailedADAOutbound covers the treasury fallback for an ADA
// outbound whose original inbound cannot be retrieved -- the second call site of the
// ed25519 vault address derivation.
func (s *SlashingVCURSuite) TestTreasuryRecoveryForFailedADAOutbound(c *C) {
	ctx, mgr := setupManagerForTest(c)

	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	vault, _ := adaRecoveryVault(c, na)
	vault.Coins = common.NewCoins(
		common.NewCoin(common.ADAAsset, cosmos.NewUint(100*common.One)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	adaPool := NewPool()
	adaPool.Asset = common.ADAAsset
	adaPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	adaPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	adaPool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, adaPool), IsNil)

	adaAddr, err := GetRandomEd25519PubKey().GetAddress(common.ADAChain)
	c.Assert(err, IsNil)

	// No observed inbound voter for this hash, so recovery falls back to treasury.
	inHash := GetRandomTxHash()
	txOutItem := TxOutItem{
		Chain:            common.ADAChain,
		InHash:           inHash,
		VaultPubKey:      vault.PubKey,
		VaultPubKeyEddsa: vault.PubKeyEddsa,
		ToAddress:        adaAddr,
		Coin:             common.NewCoin(common.ADAAsset, cosmos.NewUint(1*common.One)),
		Memo:             fmt.Sprintf("OUT:%s", inHash.String()),
	}

	memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), txOutItem.Memo)
	c.Assert(err, IsNil)

	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
	err = slasher.sendFailedOutboundToTreasury(ctx, mgr, txOutItem, vault, memo)
	c.Assert(err, IsNil, Commentf("ADA treasury recovery must not fail on vault address derivation"))

	hasSwap, queuedSwap := firstQueuedSwap(ctx, mgr)
	c.Assert(hasSwap, Equals, true, Commentf("Expected treasury recovery swap to be queued"))
	c.Assert(queuedSwap.Tx.Coins[0].Asset.Equals(common.ADAAsset), Equals, true,
		Commentf("Swap should be from ADA (failed asset)"))
	c.Assert(queuedSwap.TargetAsset.Equals(common.BaseAsset()), Equals, true,
		Commentf("Treasury recovery should swap to CACAO"))
	c.Assert(queuedSwap.Destination.Equals(common.TreasuryAddress), Equals, true,
		Commentf("Treasury recovery should send to treasury address"))
}

// TestRefundOfSwapRoutesToTreasury covers the edge case rss@rss8_8 flagged on
// MR review: when an outbound's memo is REFUND and the original inbound IS a swap,
// the reverse-swap target asset (the original deposit asset) is the same as the
// refund's coin asset. A source==target swap would be rejected by the swap handler,
// so sendFailedOutboundToTreasury must skip the reverse-swap attempt entirely and
// route to treasury -- this is the expected outcome per THORChain !4315 for refund /
// non-swap outbounds, not a failure fallback.
func (s *SlashingVCURSuite) TestRefundOfSwapRoutesToTreasury(c *C) {
	ctx, mgr := setupManagerForTest(c)

	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	vault := GetRandomVault()
	vault.Type = AsgardVault
	vault.Status = types2.VaultStatus_ActiveVault
	vault.PubKey = na.PubKeySet.Secp256k1
	vault.Membership = []string{na.PubKeySet.Secp256k1.String()}
	vault.Coins = common.NewCoins(
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	btcPool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	// Set up the original inbound voter: a BTC->ETH swap (the inbound asset is BTC).
	inHash := GetRandomTxHash()
	btcAddr := GetRandomBTCAddress()
	originalTx := common.Tx{
		ID:          inHash,
		Chain:       common.BTCChain,
		FromAddress: btcAddr,
		ToAddress:   GetRandomBTCAddress(),
		Coins:       common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(1*common.One))},
		Memo:        fmt.Sprintf("=:ETH.ETH:%s", GetRandomETHAddress()),
		Gas:         common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(10000))},
	}
	observedTx := NewObservedTx(originalTx, ctx.BlockHeight(), vault.PubKey, ctx.BlockHeight())
	observedTx.Status = types2.Status_done
	voter := NewObservedTxVoter(inHash, []ObservedTx{observedTx})
	voter.FinalisedHeight = ctx.BlockHeight()
	voter.Tx = observedTx
	mgr.Keeper().SetObservedTxInVoter(ctx, voter)

	// The failed outbound is the refund: same chain & asset as the original deposit
	// (BTC.BTC), with a REFUND:<inHash> memo.
	refundOut := TxOutItem{
		Chain:       common.BTCChain,
		InHash:      inHash,
		VaultPubKey: na.PubKeySet.Secp256k1,
		ToAddress:   btcAddr,
		Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(1*common.One)),
		Memo:        fmt.Sprintf("REFUND:%s", inHash.String()),
	}
	memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), refundOut.Memo)
	c.Assert(err, IsNil)
	c.Assert(memo.IsType(TxRefund), Equals, true)

	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
	c.Assert(slasher.sendFailedOutboundToTreasury(ctx, mgr, refundOut, vault, memo), IsNil)

	// Exactly one swap queued, and it must be the treasury path (BTC -> CACAO ->
	// treasury), NOT a degenerate BTC -> BTC reverse swap.
	hasSwap, queuedSwap := firstQueuedSwap(ctx, mgr)
	c.Assert(hasSwap, Equals, true, Commentf("expected a recovery swap to be queued"))
	c.Assert(queuedSwap.Tx.Coins[0].Asset.Equals(common.BTCAsset), Equals, true,
		Commentf("swap source must be the failed outbound asset"))
	c.Assert(queuedSwap.TargetAsset.Equals(common.BaseAsset()), Equals, true,
		Commentf("treasury fallback should target CACAO, not the same BTC asset"))
	c.Assert(queuedSwap.Destination.Equals(common.TreasuryAddress), Equals, true,
		Commentf("treasury fallback should send to TreasuryAddress"))
	c.Assert(queuedSwap.TargetAsset.Equals(queuedSwap.Tx.Coins[0].Asset), Equals, false,
		Commentf("source and target must not be the same asset"))
}

// txOutStoreHeightRecorder records the height each rescheduled outbound is
// queued for, which the plain dummy discards.
type txOutStoreHeightRecorder struct {
	*TxOutStoreDummy
	heights []int64
}

func newTxOutStoreHeightRecorder() *txOutStoreHeightRecorder {
	return &txOutStoreHeightRecorder{TxOutStoreDummy: NewTxStoreDummy()}
}

func (t *txOutStoreHeightRecorder) UnSafeAddTxOutItem(ctx cosmos.Context, mgr Manager, toi TxOutItem, height int64) error {
	t.heights = append(t.heights, height)
	return t.TxOutStoreDummy.UnSafeAddTxOutItem(ctx, mgr, toi, height)
}

// TestLackSigningRescheduleCoalesceBoundary covers thornode !3483: when the
// current height is already a multiple of RescheduleCoalesceBlocks the
// outbound must be rescheduled for this height, not pushed a full coalesce
// period into the future.
func (s *SlashingVCURSuite) TestLackSigningRescheduleCoalesceBoundary(c *C) {
	run := func(coalesce int64) int64 {
		ctx, _ := setupKeeperForTest(c)
		ctx = ctx.WithBlockHeight(201)
		txOutStore := newTxOutStoreHeightRecorder()
		constAccessor := constants.GetConstantValues(GetCurrentVersion())
		na := GetRandomValidatorNode(NodeActive)
		inTx := common.NewTx(
			GetRandomTxHash(),
			GetRandomBNBAddress(),
			GetRandomBNBAddress(),
			common.Coins{
				common.NewCoin(common.BNBAsset, cosmos.NewUint(320000000)),
				common.NewCoin(common.BaseAsset(), cosmos.NewUint(420000000)),
			},
			nil,
			"SWAP:BNB.BNB",
		)
		txOutItem := TxOutItem{
			Chain:       common.BNBChain,
			InHash:      inTx.ID,
			VaultPubKey: na.PubKeySet.Secp256k1,
			ToAddress:   GetRandomBNBAddress(),
			Coin: common.NewCoin(
				common.BNBAsset, cosmos.NewUint(3980500*common.One),
			),
		}
		txOut := NewTxOut(3)
		txOut.TxArray = append(txOut.TxArray, txOutItem)

		ygg := GetRandomVault()
		ygg.Type = YggdrasilVault
		ygg.Coins = common.Coins{
			common.NewCoin(common.BNBAsset, cosmos.NewUint(5000000*common.One)),
		}
		keeper := &TestSlashingLackKeeper{
			txOut:  txOut,
			na:     na,
			vaults: Vaults{ygg},
			voter: ObservedTxVoter{
				Actions: []TxOutItem{txOutItem},
			},
			slashPts:                 make(map[string]int64),
			rescheduleCoalesceBlocks: coalesce,
		}
		signingTransactionPeriod := constAccessor.GetInt64Value(constants.SigningTransactionPeriod)
		ctx = ctx.WithBlockHeight(3 + signingTransactionPeriod)
		mgr := NewDummyMgrWithKeeper(keeper)
		mgr.txOutStore = txOutStore
		slasher := newSlasherVCUR(keeper, NewDummyEventMgr())
		c.Assert(slasher.LackSigning(ctx, mgr), IsNil)
		c.Assert(len(txOutStore.heights), Equals, 1,
			Commentf("expected exactly one reschedule (coalesce=%d)", coalesce))
		return txOutStore.heights[0]
	}

	// block height is 3 + SigningTransactionPeriod (303)
	const blockHeight = int64(303)

	// 303 is already a multiple of 3: must reschedule for this very height,
	// not 303 + 3. This is the regression being ported.
	c.Check(run(3), Equals, blockHeight,
		Commentf("a height already on the coalesce boundary must not be pushed forward"))

	// 303 is not a multiple of 10: round up to 310
	c.Check(run(10), Equals, int64(310),
		Commentf("a height off the boundary must round up to the next multiple"))

	// coalesce <= 1 disables rounding entirely (the MAYA default is 0)
	c.Check(run(1), Equals, blockHeight, Commentf("coalesce <= 1 must not round"))
}

func countQueuedSwaps(ctx cosmos.Context, mgr *Mgrs) int {
	n := 0
	iter := mgr.Keeper().GetSwapQueueIterator(ctx)
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		n++
	}
	return n
}

// recoveryFixture stores an active BTC vault and pool and returns the vault
// plus a failed outbound TxOutItem paid from it.
func recoveryFixture(c *C, ctx cosmos.Context, mgr *Mgrs) (Vault, TxOutItem) {
	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	vault := GetRandomVault()
	vault.Type = AsgardVault
	vault.Status = types2.VaultStatus_ActiveVault
	vault.PubKey = na.PubKeySet.Secp256k1
	vault.Membership = []string{na.PubKeySet.Secp256k1.String()}
	vault.Coins = common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)))
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	pool := NewPool()
	pool.Asset = common.BTCAsset
	pool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	inHash := GetRandomTxHash()
	return vault, TxOutItem{
		Chain:       common.BTCChain,
		InHash:      inHash,
		VaultPubKey: na.PubKeySet.Secp256k1,
		ToAddress:   GetRandomBTCAddress(),
		Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(1*common.One)),
		Memo:        fmt.Sprintf("OUT:%s", inHash.String()),
	}
}

// TestTreasuryRecoverySiblingsDoNotCollide: sibling TxOutItems sharing one
// inbound hash and recovered in the same block each get their own recovery
// swap. Before 1.135.0 they shared one swap ID and all but one were lost.
func (s *SlashingVCURSuite) TestTreasuryRecoverySiblingsDoNotCollide(c *C) {
	type treasuryRecoverer interface {
		sendFailedOutboundToTreasury(cosmos.Context, Manager, TxOutItem, Vault, mem.Memo) error
	}
	for _, tc := range []struct {
		name       string
		newSlasher func(keeper.Keeper, EventManager) treasuryRecoverer
		want       int
	}{
		{"v133", func(k keeper.Keeper, e EventManager) treasuryRecoverer { return newSlasherV133(k, e) }, 1},
		{"vcur", func(k keeper.Keeper, e EventManager) treasuryRecoverer { return newSlasherVCUR(k, e) }, 3},
	} {
		ctx, mgr := setupManagerForTest(c)
		slasher := tc.newSlasher(mgr.Keeper(), mgr.EventMgr())
		vault, first := recoveryFixture(c, ctx, mgr)
		split := first
		split.Coin = common.NewCoin(common.BTCAsset, cosmos.NewUint(2*common.One))
		identical := first // byte-identical sibling: resolved by the nonce probe

		memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), first.Memo)
		c.Assert(err, IsNil)
		for _, toi := range []TxOutItem{first, split, identical} {
			c.Assert(slasher.sendFailedOutboundToTreasury(ctx, mgr, toi, vault, memo), IsNil, Commentf(tc.name))
		}
		c.Check(countQueuedSwaps(ctx, mgr), Equals, tc.want, Commentf(tc.name))
	}
}

// TestRecoveryTxIDExhaustion: once every probed ID for the height is taken,
// generateRecoveryTxID reports exhaustion instead of overwriting a queued swap.
func (s *SlashingVCURSuite) TestRecoveryTxIDExhaustion(c *C) {
	ctx, mgr := setupManagerForTest(c)
	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
	_, toi := recoveryFixture(c, ctx, mgr)

	seen := map[common.TxID]bool{}
	for i := 0; i < maxRecoveryTxIDNonce; i++ {
		id, err := slasher.generateRecoveryTxID(ctx, mgr, toi.InHash, "treasury", toi)
		c.Assert(err, IsNil)
		c.Assert(seen[id], Equals, false)
		seen[id] = true
		msg := NewMsgSwap(common.Tx{ID: id}, common.BaseAsset(), GetRandomBaseAddress(), cosmos.ZeroUint(),
			common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 1, GetRandomBech32Addr())
		c.Assert(mgr.Keeper().SetSwapQueueItem(ctx, *msg, 0), IsNil)
	}
	_, err := slasher.generateRecoveryTxID(ctx, mgr, toi.InHash, "treasury", toi)
	c.Assert(errors.Is(err, errRecoveryTxIDExhausted), Equals, true)
}

// TestLackSigningReschedulesOnRecoveryIDExhaustion: when no free recovery swap
// ID is left at this height, the failed outbound is rescheduled (to retry
// recovery later) rather than stranded, and no queued swap is overwritten.
func (s *SlashingVCURSuite) TestLackSigningReschedulesOnRecoveryIDExhaustion(c *C) {
	ctx, mgr := setupManagerForTest(c)
	vault, toi := recoveryFixture(c, ctx, mgr)
	mgr.Keeper().SetMimir(ctx, constants.MaxOutboundAttempts.String(), 1)
	signingTransPeriod := mgr.Keeper().GetConfigInt64(ctx, constants.SigningTransactionPeriod)

	txOutHeight := ctx.BlockHeight()
	toi.VaultPubKey = vault.PubKey
	txOut := NewTxOut(txOutHeight)
	txOut.TxArray = append(txOut.TxArray, toi)
	c.Assert(mgr.Keeper().SetTxOut(ctx, txOut), IsNil)
	ctx = ctx.WithBlockHeight(txOutHeight + signingTransPeriod)

	slasher := newSlasherVCUR(mgr.Keeper(), mgr.EventMgr())
	for i := 0; i < maxRecoveryTxIDNonce; i++ {
		id, err := slasher.generateRecoveryTxID(ctx, mgr, toi.InHash, "treasury", toi)
		c.Assert(err, IsNil)
		msg := NewMsgSwap(common.Tx{ID: id}, common.BaseAsset(), GetRandomBaseAddress(), cosmos.ZeroUint(),
			common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 1, GetRandomBech32Addr())
		c.Assert(mgr.Keeper().SetSwapQueueItem(ctx, *msg, 0), IsNil)
	}

	c.Assert(slasher.LackSigning(ctx, mgr), IsNil)
	c.Check(countQueuedSwaps(ctx, mgr), Equals, maxRecoveryTxIDNonce)

	stored, err := mgr.Keeper().GetTxOut(ctx, txOutHeight)
	c.Assert(err, IsNil)
	c.Check(stored.TxArray[0].OutHash.Equals(common.BlankTxID), Equals, true)

	rescheduled := false
	coalesce := mgr.Keeper().GetConfigInt64(ctx, constants.RescheduleCoalesceBlocks)
	for h := ctx.BlockHeight(); h <= ctx.BlockHeight()+coalesce; h++ {
		out, err := mgr.Keeper().GetTxOut(ctx, h)
		c.Assert(err, IsNil)
		for _, item := range out.TxArray {
			if item.InHash.Equals(toi.InHash) && item.OutHash.IsEmpty() {
				rescheduled = true
			}
		}
	}
	c.Check(rescheduled, Equals, true)
}

// TestLackSigningRecordsUnrescheduled: an outbound LackSigning cannot
// reschedule because its pool is gone stays unsigned at its height; it is
// recorded in the unrescheduled-outbound index so solvency accounting keeps
// counting it. The same item owed from an Inactive vault is not recorded:
// that vault's balance is not counted either.
func (s *SlashingVCURSuite) TestLackSigningRecordsUnrescheduled(c *C) {
	run := func(status VaultStatus) (*TxOut, []keeper.UnrescheduledOutbound) {
		ctx, k := setupKeeperForTest(c)
		signingPeriod := k.GetConfigInt64(ctx, constants.SigningTransactionPeriod)
		height := int64(10)
		ctx = ctx.WithBlockHeight(height + signingPeriod)

		vault := GetRandomVault()
		vault.Type = AsgardVault
		vault.Status = status
		vault.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(10*common.One))}
		c.Assert(k.SetVault(ctx, vault), IsNil)

		inHash := GetRandomTxHash()
		item := TxOutItem{
			Chain:       common.BTCChain,
			InHash:      inHash,
			VaultPubKey: vault.PubKey,
			ToAddress:   GetRandomBTCAddress(),
			Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)),
			Memo:        NewOutboundMemo(inHash).String(),
		}
		c.Assert(k.AppendTxOut(ctx, height, item), IsNil)
		voter := NewObservedTxVoter(inHash, nil)
		voter.FinalisedHeight = height
		voter.Actions = []TxOutItem{item}
		k.SetObservedTxInVoter(ctx, voter)
		// no BTC pool: LackSigning cannot reschedule

		mgr := NewDummyMgrWithKeeper(k)
		slasher := newSlasherVCUR(k, NewDummyEventMgr())
		c.Assert(slasher.LackSigning(ctx, mgr), IsNil)

		txOut, err := k.GetTxOut(ctx, height)
		c.Assert(err, IsNil)
		return txOut, k.GetUnrescheduledOutbounds(ctx)
	}

	txOut, recs := run(ActiveVault)
	c.Assert(txOut.TxArray, HasLen, 1)
	c.Check(txOut.TxArray[0].OutHash.IsEmpty(), Equals, true)
	c.Assert(recs, HasLen, 1)
	c.Check(recs[0].Height, Equals, int64(10))
	c.Check(recs[0].Index, Equals, 0)
	c.Check(recs[0].Item.Equals(txOut.TxArray[0]), Equals, true)
	_, live := liveUnrescheduledOutbound(recs[0], txOut)
	c.Check(live, Equals, true)

	txOut, recs = run(InactiveVault)
	c.Check(txOut.TxArray[0].OutHash.IsEmpty(), Equals, true)
	c.Check(recs, HasLen, 0)
}

// TestLackSigningRecordsInProgressSkip: with MaxOutboundAttempts reached and a
// sibling outbound already on the voter, LackSigning skips treasury recovery and
// leaves the item unsigned; it must record it so solvency keeps counting it.
func (s *SlashingVCURSuite) TestLackSigningRecordsInProgressSkip(c *C) {
	ctx, k := setupKeeperForTest(c)
	signingPeriod := k.GetConfigInt64(ctx, constants.SigningTransactionPeriod)
	height := int64(10)
	ctx = ctx.WithBlockHeight(height + signingPeriod)
	k.SetMimir(ctx, constants.MaxOutboundAttempts.String(), 1)

	vault := GetRandomVault()
	vault.Type = AsgardVault
	vault.Status = ActiveVault
	vault.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(10*common.One))}
	c.Assert(k.SetVault(ctx, vault), IsNil)

	inHash := GetRandomTxHash()
	item := TxOutItem{
		Chain:       common.BTCChain,
		InHash:      inHash,
		VaultPubKey: vault.PubKey,
		ToAddress:   GetRandomBTCAddress(),
		Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)),
		Memo:        NewRefundMemo(inHash).String(),
	}
	c.Assert(k.AppendTxOut(ctx, height, item), IsNil)
	voter := NewObservedTxVoter(inHash, nil)
	voter.FinalisedHeight = height
	voter.Actions = []TxOutItem{item}
	voter.OutTxs = common.Txs{common.NewTx(GetRandomTxHash(), GetRandomBTCAddress(), GetRandomBTCAddress(), common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(common.One))}, nil, "")}
	k.SetObservedTxInVoter(ctx, voter)

	mgr := NewDummyMgrWithKeeper(k)
	slasher := newSlasherVCUR(k, NewDummyEventMgr())
	c.Assert(slasher.LackSigning(ctx, mgr), IsNil)

	txOut, err := k.GetTxOut(ctx, height)
	c.Assert(err, IsNil)
	c.Check(txOut.TxArray[0].OutHash.IsEmpty(), Equals, true)
	recs := k.GetUnrescheduledOutbounds(ctx)
	c.Assert(recs, HasLen, 1)
	c.Check(recs[0].Height, Equals, height)
}

// TestLackSigningCatchesUpSkippedHeights: when SigningTransactionPeriod is
// lowered, the heights between the last processed one and the new target are
// processed too, and the last processed height advances to the target.
func (s *SlashingVCURSuite) TestLackSigningCatchesUpSkippedHeights(c *C) {
	ctx, k := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(1000)
	k.SetMimir(ctx, constants.SigningTransactionPeriod.String(), 100)
	target := int64(900)
	k.SetLackSigningHeight(ctx, 896) // period was 104 one block ago

	vault := GetRandomVault()
	vault.Type = AsgardVault
	vault.Status = ActiveVault
	c.Assert(k.SetVault(ctx, vault), IsNil)

	for h := int64(897); h <= target; h++ {
		inHash := GetRandomTxHash()
		item := TxOutItem{
			Chain:       common.BTCChain,
			InHash:      inHash,
			VaultPubKey: vault.PubKey,
			ToAddress:   GetRandomBTCAddress(),
			Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)),
			Memo:        NewOutboundMemo(inHash).String(),
		}
		c.Assert(k.AppendTxOut(ctx, h, item), IsNil)
		voter := NewObservedTxVoter(inHash, nil)
		voter.FinalisedHeight = h
		voter.Actions = []TxOutItem{item}
		k.SetObservedTxInVoter(ctx, voter)
	}
	// no BTC pool: every processed height leaves its item recorded

	mgr := NewDummyMgrWithKeeper(k)
	slasher := newSlasherVCUR(k, NewDummyEventMgr())
	c.Assert(slasher.LackSigning(ctx, mgr), IsNil)

	recs := k.GetUnrescheduledOutbounds(ctx)
	c.Assert(recs, HasLen, 4)
	last, found := k.GetLackSigningHeight(ctx)
	c.Check(found, Equals, true)
	c.Check(last, Equals, target)
}
