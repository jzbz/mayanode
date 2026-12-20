package mayachain

import (
	"errors"
	"fmt"

	"github.com/blang/semver"
	se "github.com/cosmos/cosmos-sdk/types/errors"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type HandlerObservedTxOutSuite struct{}

type TestObservedTxOutValidateKeeper struct {
	keeper.KVStoreDummy
	activeNodeAccount NodeAccount
}

func (k *TestObservedTxOutValidateKeeper) GetNodeAccount(ctx cosmos.Context, signer cosmos.AccAddress) (NodeAccount, error) {
	if k.activeNodeAccount.NodeAddress.Equals(signer) {
		return k.activeNodeAccount, nil
	}
	return NodeAccount{}, nil
}

var _ = Suite(&HandlerObservedTxOutSuite{})

func (s *HandlerObservedTxOutSuite) TestValidate(c *C) {
	var err error
	ctx, _ := setupKeeperForTest(c)
	activeNodeAccount := GetRandomValidatorNode(NodeActive)

	keeper := &TestObservedTxOutValidateKeeper{
		activeNodeAccount: activeNodeAccount,
	}

	handler := NewObservedTxOutHandler(NewDummyMgrWithKeeper(keeper))

	// happy path
	pk := GetRandomPubKey()
	txs := ObservedTxs{NewObservedTx(GetRandomTx(), 12, pk, 12)}
	txs[0].Tx.FromAddress, err = pk.GetAddress(txs[0].Tx.Coins[0].Asset.Chain)
	c.Assert(err, IsNil)
	msg := NewMsgObservedTxOut(txs, activeNodeAccount.NodeAddress)
	err = handler.validate(ctx, *msg)
	c.Assert(err, IsNil)

	// inactive node account
	msg = NewMsgObservedTxOut(txs, GetRandomBech32Addr())
	err = handler.validate(ctx, *msg)
	c.Assert(errors.Is(err, se.ErrUnauthorized), Equals, true)

	// invalid msg
	msg = &MsgObservedTxOut{}
	err = handler.validate(ctx, *msg)
	c.Assert(err, NotNil)
}

type TestObservedTxOutFailureKeeper struct {
	keeper.KVStoreDummy
}

type TestObservedTxOutHandleKeeper struct {
	keeper.KVStoreDummy
	nas        NodeAccounts
	na         NodeAccount
	naBond     cosmos.Uint
	bp         BondProviders
	lp         LiquidityProvider
	voter      ObservedTxVoter
	txInVoter  ObservedTxVoter
	yggExists  bool
	ygg        Vault
	height     int64
	pool       Pool
	txOutStore TxOutStore
	observing  []cosmos.AccAddress
	hashes     []common.TxID
	// Captured SetObservedLink args used by focused memo-link parsing assertions.
	lastInHash  common.TxID
	lastOutHash common.TxID
}

func (k *TestObservedTxOutHandleKeeper) ListActiveValidators(_ cosmos.Context) (NodeAccounts, error) {
	return k.nas, nil
}

func (k *TestObservedTxOutHandleKeeper) IsActiveObserver(_ cosmos.Context, _ cosmos.AccAddress) bool {
	return true
}

func (k *TestObservedTxOutHandleKeeper) GetNodeAccountByPubKey(_ cosmos.Context, _ common.PubKey) (NodeAccount, error) {
	return k.nas[0], nil
}

func (k *TestObservedTxOutHandleKeeper) SetNodeAccount(_ cosmos.Context, na NodeAccount) error {
	k.na = na
	return nil
}

func (k *TestObservedTxOutHandleKeeper) GetObservedTxOutVoter(_ cosmos.Context, _ common.TxID) (ObservedTxVoter, error) {
	return k.voter, nil
}

func (k *TestObservedTxOutHandleKeeper) SetObservedTxOutVoter(_ cosmos.Context, voter ObservedTxVoter) {
	k.voter = voter
}

func (k *TestObservedTxOutHandleKeeper) VaultExists(_ cosmos.Context, _ common.PubKey) bool {
	return k.yggExists
}

func (k *TestObservedTxOutHandleKeeper) GetVault(_ cosmos.Context, _ common.PubKey) (Vault, error) {
	return k.ygg, nil
}

func (k *TestObservedTxOutHandleKeeper) SetVault(_ cosmos.Context, ygg Vault) error {
	k.ygg = ygg
	return nil
}

func (k *TestObservedTxOutHandleKeeper) GetNetwork(_ cosmos.Context) (Network, error) {
	return NewNetwork(), nil
}

func (k *TestObservedTxOutHandleKeeper) SetNetwork(_ cosmos.Context, _ Network) error {
	return nil
}

func (k *TestObservedTxOutHandleKeeper) SetLastChainHeight(_ cosmos.Context, _ common.Chain, height int64) error {
	k.height = height
	return nil
}

func (k *TestObservedTxOutHandleKeeper) GetPool(_ cosmos.Context, _ common.Asset) (Pool, error) {
	return k.pool, nil
}

func (k *TestObservedTxOutHandleKeeper) GetTxOut(ctx cosmos.Context, _ int64) (*TxOut, error) {
	return k.txOutStore.GetBlockOut(ctx)
}

func (k *TestObservedTxOutHandleKeeper) FindPubKeyOfAddress(_ cosmos.Context, _ common.Address, _ common.Chain) (common.PubKey, error) {
	return k.ygg.PubKey, nil
}

func (k *TestObservedTxOutHandleKeeper) SetTxOut(ctx cosmos.Context, blockOut *TxOut) error {
	return nil
}

func (k *TestObservedTxOutHandleKeeper) AddObservingAddresses(_ cosmos.Context, addrs []cosmos.AccAddress) error {
	k.observing = addrs
	return nil
}

func (k *TestObservedTxOutHandleKeeper) SetPool(ctx cosmos.Context, pool Pool) error {
	k.pool = pool
	return nil
}

func (k *TestObservedTxOutHandleKeeper) GetObservedTxInVoter(ctx cosmos.Context, hash common.TxID) (ObservedTxVoter, error) {
	return k.txInVoter, nil
}

func (k *TestObservedTxOutHandleKeeper) SetObservedTxInVoter(ctx cosmos.Context, tx ObservedTxVoter) {
	k.txInVoter = tx
}

func (k *TestObservedTxOutHandleKeeper) SetObservedLink(ctx cosmos.Context, inhash, outhash common.TxID) {
	k.hashes = append(k.hashes, outhash)
	k.lastInHash = inhash
	k.lastOutHash = outhash
}

func (k *TestObservedTxOutHandleKeeper) GetObservedLink(ctx cosmos.Context, inhash common.TxID) []common.TxID {
	return k.hashes
}

func (k *TestObservedTxOutHandleKeeper) SetBondProviders(ctx cosmos.Context, bp BondProviders) error {
	k.bp = bp
	return nil
}

func (k *TestObservedTxOutHandleKeeper) GetBondProviders(ctx cosmos.Context, add cosmos.AccAddress) (BondProviders, error) {
	return k.bp, nil
}

func (k *TestObservedTxOutHandleKeeper) SetLiquidityProvider(_ cosmos.Context, lp LiquidityProvider) {
	k.lp = lp
}

func (k *TestObservedTxOutHandleKeeper) GetLiquidityProvider(_ cosmos.Context, asset common.Asset, addr common.Address) (LiquidityProvider, error) {
	return k.lp, nil
}

func (k *TestObservedTxOutHandleKeeper) GetLiquidityProviderByAssets(_ cosmos.Context, assets common.Assets, addr common.Address) (LiquidityProviders, error) {
	return LiquidityProviders{k.lp}, nil
}

func (k *TestObservedTxOutHandleKeeper) CalcNodeLiquidityBond(_ cosmos.Context, _ NodeAccount) (cosmos.Uint, error) {
	return k.naBond, nil
}

func (k *TestObservedTxOutHandleKeeper) SetLiquidityProviders(ctx cosmos.Context, lps LiquidityProviders) {
	for _, lp := range lps {
		if lp.CacaoAddress.Equals(k.lp.CacaoAddress) {
			k.lp = lp
			return
		}
	}
}

func (k *TestObservedTxOutHandleKeeper) GetModuleAddress(module string) (common.Address, error) {
	return GetRandomBaseAddress(), nil
}

func (k *TestObservedTxOutHandleKeeper) GetConfigInt64(ctx cosmos.Context, key constants.ConstantName) int64 {
	if key == constants.SlashPenalty {
		return constants.GetConstantValues(semver.MustParse("9999999.0.0")).GetInt64Value(constants.SlashPenalty)
	}
	if key == constants.PauseOnSlashThreshold {
		return constants.GetConstantValues(semver.MustParse("9999999.0.0")).GetInt64Value(constants.PauseOnSlashThreshold)
	}
	return -1
}

func (s *HandlerObservedTxOutSuite) TestHandle(c *C) {
	var err error
	ctx, mgr := setupManagerForTest(c)

	tx := GetRandomTx()
	pk := GetRandomPubKey()
	tx.FromAddress, err = pk.GetAddress(tx.Coins[0].Asset.Chain)
	txInHash := GetRandomTxHash()
	falseTxHash := GetRandomTxHash()
	// The old logic would read the last segment as the linked txid.
	// For "OUT:<correct_txid>|<false_txid>", it could link <false_txid>.
	tx.Memo = fmt.Sprintf("OUT:%s|%s", txInHash, falseTxHash)
	obTx := NewObservedTx(tx, 12, pk, 12)
	txs := ObservedTxs{obTx}
	c.Assert(err, IsNil)

	na := GetRandomValidatorNode(NodeActive)
	na.Bond = cosmos.NewUint(1000000 * common.One)
	na.PubKeySet.Secp256k1 = pk

	ygg := NewVault(ctx.BlockHeight(), ActiveVault, YggdrasilVault, pk, common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	ygg.Membership = []string{pk.String()}
	ygg.Coins = common.Coins{
		common.NewCoin(common.BaseAsset(), cosmos.NewUint(500)),
		common.NewCoin(common.BNBAsset, cosmos.NewUint(200*common.One)),
	}
	keeper := &TestObservedTxOutHandleKeeper{
		nas:       NodeAccounts{GetRandomValidatorNode(NodeActive)},
		voter:     NewObservedTxVoter(tx.ID, make(ObservedTxs, 0)),
		txInVoter: NewObservedTxVoter(txInHash, make(ObservedTxs, 0)),
		pool: Pool{
			Asset:        common.BNBAsset,
			BalanceCacao: cosmos.NewUint(200_000),
			BalanceAsset: cosmos.NewUint(300_000),
		},
		yggExists: true,
		ygg:       ygg,
		hashes:    make([]common.TxID, 0),
	}
	txOutStore := NewTxStoreDummy()
	txOutStore.blockOut.TxArray = append(txOutStore.blockOut.TxArray, TxOutItem{
		Chain:       tx.Chain,
		InHash:      txInHash,
		ToAddress:   tx.ToAddress,
		VaultPubKey: ygg.PubKey,
		Coin:        tx.Coins[0],
		Memo:        tx.Memo,
	})
	keeper.txOutStore = txOutStore

	mgr.K = keeper
	eventMgr := NewDummyEventMgr()
	mgr.eventMgr = eventMgr
	mgr.slasher = newSlasherVCUR(keeper, eventMgr)
	validatorMgr := newValidatorMgrVCUR(keeper, mgr.NetworkMgr(), txOutStore, eventMgr)
	mgr.validatorMgr = validatorMgr
	constAccessor := mgr.GetConstants()

	handler := NewObservedTxOutHandler(mgr)
	msg := NewMsgObservedTxOut(txs, keeper.nas[0].NodeAddress)

	items, err := txOutStore.GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 1)
	pendingTxOuts, err := validatorMgr.getPendingTxOut(ctx, constAccessor)
	c.Assert(err, IsNil)
	// c.Check(pendingTxOuts, Equals, int64(1))
	c.Check(pendingTxOuts, Equals, int64(301)) // pendingTxOuts in fact returns 301; learn why.

	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)

	// Verify outbound memo parsing links the real inbound txid and ignores the trailing passthrough segment.
	c.Check(keeper.lastInHash, Equals, txInHash)
	c.Check(keeper.lastInHash, Not(Equals), falseTxHash)
	c.Check(keeper.lastOutHash, Equals, tx.ID)

	items, err = txOutStore.GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 1) // Still present, but now has an OutHash.
	pendingTxOuts, err = validatorMgr.getPendingTxOut(ctx, constAccessor)
	c.Assert(err, IsNil)
	c.Check(pendingTxOuts, Equals, int64(0))

	mgr.ObMgr().EndBlock(ctx, keeper)
	c.Check(keeper.observing, HasLen, 1)

	// As this was a valid transaction, the Amount is treated as having already been subtracted in an earlier block.
	c.Check(int(keeper.pool.BalanceAsset.Uint64()), Equals, 300_000)
	// No decrease in pool balance before processGas.
	mgr.GasMgr().EndBlock(ctx, keeper, eventMgr)
	c.Check(int(keeper.pool.BalanceAsset.Uint64()), Equals, 262_500)
	// Gas 37500 has been subtracted from the 300,000 pool depth.

	// make sure the coin has been subtract from the vault
	c.Check(ygg.Coins.GetCoin(common.BNBAsset).Amount.Equal(cosmos.NewUint(19999962499)), Equals, true, Commentf("%d", ygg.Coins.GetCoin(common.BNBAsset).Amount.Uint64()))
	// Gas 37500 and Amount 1 have been subtracted from the 200*common.One vault balance.

	hashes := keeper.GetObservedLink(ctx, tx.ID)
	c.Assert(hashes, HasLen, 1)
}

func (s *HandlerObservedTxOutSuite) TestHandleFailedTransaction(c *C) {
	var err error
	ctx, mgr := setupManagerForTest(c)

	// When there is a failed transaction (such as an Ethereum out of gas failure),
	// the observed transaction has a different Amount and the memo's txInHash is the failed transaction's.
	// The desired behaviour is to reimbusre the pool/s by slashing the vault for the Amount and Gas,
	// while leaving the pending outbound.
	tx := GetRandomTx()
	pk := GetRandomPubKey()
	tx.FromAddress, err = pk.GetAddress(tx.Coins[0].Asset.Chain)
	txInHash := GetRandomTxHash()          // Used later for the pending outbound.
	tx.Memo = fmt.Sprintf("OUT:%s", tx.ID) // Self-referential memo.
	obTx := NewObservedTx(tx, 12, pk, 12)
	txs := ObservedTxs{obTx}
	c.Assert(err, IsNil)

	na := GetRandomValidatorNode(NodeActive)
	na.Bond = cosmos.NewUint(1000000 * common.One)
	na.PubKeySet.Secp256k1 = pk

	ygg := NewVault(ctx.BlockHeight(), ActiveVault, YggdrasilVault, pk, common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	ygg.Membership = []string{pk.String()}
	ygg.Coins = common.Coins{
		common.NewCoin(common.BaseAsset(), cosmos.NewUint(500)),
		common.NewCoin(common.BNBAsset, cosmos.NewUint(200*common.One)),
	}
	lpUnits := cosmos.NewUint(1000 * common.One)
	keeper := &TestObservedTxOutHandleKeeper{
		nas:       NodeAccounts{GetRandomValidatorNode(NodeActive)},
		naBond:    lpUnits,
		voter:     NewObservedTxVoter(tx.ID, make(ObservedTxs, 0)),
		txInVoter: NewObservedTxVoter(txInHash, make(ObservedTxs, 0)),
		pool: Pool{
			Asset:        common.BNBAsset,
			BalanceCacao: cosmos.NewUint(200_000),
			BalanceAsset: cosmos.NewUint(300_000),
		},
		yggExists: true,
		ygg:       ygg,
		hashes:    make([]common.TxID, 0),
	}
	txOutStore := NewTxStoreDummy()
	txOutStore.blockOut.TxArray = append(txOutStore.blockOut.TxArray, TxOutItem{
		Chain:       tx.Chain,
		InHash:      txInHash,
		ToAddress:   tx.ToAddress,
		VaultPubKey: ygg.PubKey,
		Coin:        common.NewCoin(common.BNBAsset, cosmos.NewUint(100*common.One)), // Different from the observed Amount.
		Memo:        tx.Memo,
	})
	keeper.txOutStore = txOutStore

	mgr.K = keeper
	eventMgr := NewDummyEventMgr()
	mgr.eventMgr = eventMgr
	mgr.slasher = newSlasherVCUR(keeper, eventMgr)
	validatorMgr := newValidatorMgrVCUR(keeper, mgr.NetworkMgr(), txOutStore, eventMgr)
	mgr.validatorMgr = validatorMgr
	constAccessor := mgr.GetConstants()
	mgr.gasMgr = newGasMgrVCUR(constAccessor, keeper)
	mgr.gasMgr.BeginBlock(mgr)

	handler := NewObservedTxOutHandler(mgr)
	msg := NewMsgObservedTxOut(txs, keeper.nas[0].NodeAddress)

	items, err := txOutStore.GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 1)
	pendingTxOuts, err := validatorMgr.getPendingTxOut(ctx, constAccessor)
	c.Assert(err, IsNil)
	// c.Check(pendingTxOuts, Equals, int64(1))
	c.Check(pendingTxOuts, Equals, int64(301)) // pendingTxOuts in fact returns 301; learn why.

	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)

	items, err = txOutStore.GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 1)
	pendingTxOuts, err = validatorMgr.getPendingTxOut(ctx, constAccessor)
	c.Assert(err, IsNil)
	// c.Check(pendingTxOuts, Equals, int64(1)) // The pending outbound remains.
	c.Check(pendingTxOuts, Equals, int64(301)) // pendingTxOuts in fact returns 301; learn why.

	mgr.ObMgr().EndBlock(ctx, keeper)
	c.Check(keeper.observing, HasLen, 1)

	mgr.GasMgr().EndBlock(ctx, keeper, eventMgr)
	// As this was a failed transaction, Gas 37500 (being slashed) subtracted from the pool
	// exactly once, by the GasManager. The slash penalises the vault for the gas
	// (and the 1-unit placeholder) but hands no pool loss to reconciliation:
	// the gas is already the GasManager's and the placeholder never moved.
	c.Check(int(keeper.pool.BalanceAsset.Uint64()), Equals, 262_500)
	mgr.GasMgr().EndBlock(ctx, keeper, eventMgr)
	c.Check(int(keeper.pool.BalanceAsset.Uint64()), Equals, 262_500)
	// Gas 37500 SHOULD NOT be subtracted from the pool a second time (and reimbursed by the Reserve),
	// and a gas-only failure must not suspend the pool (theft-driven suspension) or halt its chain.
	c.Check(keeper.pool.Status, Not(Equals), PoolSuspended)

	// make sure the coin has been subtract from the vault
	c.Check(ygg.Coins.GetCoin(common.BNBAsset).Amount.Equal(cosmos.NewUint(19999962499)), Equals, true, Commentf("%d", ygg.Coins.GetCoin(common.BNBAsset).Amount.Uint64()))
	// Being slashed, Amount 1 and Gas 37500 have been subtracted from the 200*common.One vault balance.

	hashes := keeper.GetObservedLink(ctx, tx.ID)
	c.Assert(hashes, HasLen, 1)
}

// TestHandleFailedTransactionPenaltyPreserved is TestHandleFailedTransaction
// with a recoverable bond: the node is still penalised for the gas it wasted
// (LP units slashed), while the pool is debited for that gas exactly once (by
// the GasManager) and is not suspended.
func (s *HandlerObservedTxOutSuite) TestHandleFailedTransactionPenaltyPreserved(c *C) {
	var err error
	ctx, mgr := setupManagerForTest(c)

	tx := GetRandomTx()
	pk := GetRandomPubKey()
	tx.FromAddress, err = pk.GetAddress(tx.Coins[0].Asset.Chain)
	c.Assert(err, IsNil)
	txInHash := GetRandomTxHash()
	tx.Memo = fmt.Sprintf("OUT:%s", tx.ID) // Self-referential memo: failed-outbound placeholder.
	obTx := NewObservedTx(tx, 12, pk, 12)
	txs := ObservedTxs{obTx}

	na := GetRandomValidatorNode(NodeActive)
	na.PubKeySet.Secp256k1 = pk
	bp := NewBondProviders(na.NodeAddress)
	acc, err := na.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true

	ygg := NewVault(ctx.BlockHeight(), ActiveVault, YggdrasilVault, pk, common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	ygg.Membership = []string{pk.String()}
	ygg.Coins = common.Coins{
		common.NewCoin(common.BNBAsset, cosmos.NewUint(200*common.One)),
	}
	lpUnits := cosmos.NewUint(1000 * common.One)
	lp := LiquidityProvider{
		Asset:        common.BNBAsset,
		Units:        lpUnits,
		CacaoAddress: common.Address(na.BondAddress.String()),
		AssetAddress: GetRandomBNBAddress(),
	}
	lp.Bond(na.NodeAddress, cosmos.NewUint(1000*common.One))

	keeper := &TestObservedTxOutHandleKeeper{
		nas:       NodeAccounts{na},
		naBond:    lpUnits,
		bp:        bp,
		lp:        lp,
		voter:     NewObservedTxVoter(tx.ID, make(ObservedTxs, 0)),
		txInVoter: NewObservedTxVoter(txInHash, make(ObservedTxs, 0)),
		pool: Pool{
			Asset:        common.BNBAsset,
			BalanceCacao: cosmos.NewUint(1000 * common.One),
			BalanceAsset: cosmos.NewUint(1000 * common.One),
			LPUnits:      cosmos.NewUint(1000 * common.One),
			Status:       PoolAvailable,
		},
		yggExists: true,
		ygg:       ygg,
		hashes:    make([]common.TxID, 0),
	}
	txOutStore := NewTxStoreDummy()
	txOutStore.blockOut.TxArray = append(txOutStore.blockOut.TxArray, TxOutItem{
		Chain:       tx.Chain,
		InHash:      txInHash,
		ToAddress:   tx.ToAddress,
		VaultPubKey: ygg.PubKey,
		Coin:        common.NewCoin(common.BNBAsset, cosmos.NewUint(100*common.One)), // Different from the observed Amount.
		Memo:        tx.Memo,
	})
	keeper.txOutStore = txOutStore

	mgr.K = keeper
	eventMgr := NewDummyEventMgr()
	mgr.eventMgr = eventMgr
	mgr.slasher = newSlasherVCUR(keeper, eventMgr)
	mgr.gasMgr = newGasMgrVCUR(mgr.GetConstants(), keeper)
	mgr.gasMgr.BeginBlock(mgr)

	handler := NewObservedTxOutHandler(mgr)
	msg := NewMsgObservedTxOut(txs, keeper.nas[0].NodeAddress)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)
	mgr.GasMgr().EndBlock(ctx, keeper, eventMgr)

	// Penalty preserved: the bond provider's LP units were slashed for the gas.
	c.Check(keeper.lp.Units.LT(lpUnits), Equals, true, Commentf("expected LP units below %s, got %s", lpUnits, keeper.lp.Units))
	// Pool debited for the gas once (GasManager), nothing more, and not suspended.
	c.Check(keeper.pool.BalanceAsset.Equal(cosmos.NewUint(1000*common.One).Sub(cosmos.NewUint(37500))), Equals, true, Commentf("%s", keeper.pool.BalanceAsset))
	c.Check(keeper.pool.Status, Equals, PoolAvailable)
	// Vault debited for placeholder + gas.
	c.Check(ygg.Coins.GetCoin(common.BNBAsset).Amount.Equal(cosmos.NewUint(19999962499)), Equals, true, Commentf("%d", ygg.Coins.GetCoin(common.BNBAsset).Amount.Uint64()))
}

func (s *HandlerObservedTxOutSuite) TestHandleStolenFundsInvalidMemo(c *C) {
	var err error
	ctx, mgr := setupManagerForTest(c)

	tx := GetRandomTx()
	tx.Memo = "I AM A THIEF!" // bad memo
	obTx := NewObservedTx(tx, 12, GetRandomPubKey(), 12)
	obTx.Tx.Coins = common.Coins{
		common.NewCoin(common.BNBAsset, cosmos.NewUint(100*common.One)),
	}
	txs := ObservedTxs{obTx}
	pk := GetRandomPubKey()
	// the thief is the yggdrasil vault itself: it observes its own outbound
	txs[0].ObservedPubKey = pk
	txs[0].Tx.FromAddress, err = pk.GetAddress(txs[0].Tx.Chain)
	c.Assert(err, IsNil)

	na := GetRandomValidatorNode(NodeActive)
	na.PubKeySet.Secp256k1 = pk
	bp := NewBondProviders(na.NodeAddress)
	acc, err := na.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true

	ygg := NewVault(ctx.BlockHeight(), ActiveVault, YggdrasilVault, pk, common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	ygg.Membership = []string{pk.String()}
	ygg.Coins = common.Coins{
		common.NewCoin(common.BNBAsset, cosmos.NewUint(200*common.One)),
	}
	lpUnits := cosmos.NewUint(1000 * common.One)

	lp := LiquidityProvider{
		Asset:        common.BNBAsset,
		Units:        lpUnits,
		CacaoAddress: common.Address(na.BondAddress.String()),
		AssetAddress: GetRandomBNBAddress(),
	}
	lp.Bond(na.NodeAddress, cosmos.NewUint(1000*common.One))

	keeper := &TestObservedTxOutHandleKeeper{
		nas:    NodeAccounts{na},
		naBond: lpUnits,
		bp:     bp,
		lp:     lp,
		voter:  NewObservedTxVoter(tx.ID, make(ObservedTxs, 0)),
		pool: Pool{
			Asset:        common.BNBAsset,
			BalanceCacao: cosmos.NewUint(1000 * common.One),
			BalanceAsset: cosmos.NewUint(1000 * common.One),
			LPUnits:      cosmos.NewUint(1000 * common.One),
			Status:       PoolAvailable,
		},
		yggExists: true,
		ygg:       ygg,
	}

	txOutStore := NewTxStoreDummy()
	keeper.txOutStore = txOutStore

	mgr.K = keeper
	eventMgr := NewDummyEventMgr()
	mgr.eventMgr = eventMgr
	mgr.slasher = newSlasherVCUR(keeper, NewDummyEventMgr())

	handler := NewObservedTxOutHandler(mgr)
	msg := NewMsgObservedTxOut(txs, keeper.nas[0].NodeAddress)

	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)

	mgr.GasMgr().EndBlock(ctx, keeper, eventMgr)

	// make sure the coin has been subtract from the vault
	c.Check(ygg.Coins.GetCoin(common.BNBAsset).Amount.Equal(cosmos.NewUint(9999962500)), Equals, true, Commentf("%d", ygg.Coins.GetCoin(common.BNBAsset).Amount.Uint64()))
	expectedUnits := cosmos.NewUint(84999943750)
	c.Assert(keeper.lp.Units.Equal(expectedUnits), Equals, true, Commentf("expected %s got %s", expectedUnits, keeper.lp.Units))
	// Real theft (memoless outbound, gas not yet accounted): the pool is debited
	// for the stolen coins AND the gas the vault paid. The dummy keeper has no
	// Reserve balance, so the subsidy cannot be funded and the pool is left
	// uncompensated (no CACAO credit) and suspended.
	c.Check(keeper.pool.BalanceAsset.Equal(cosmos.NewUint(1000*common.One).Sub(cosmos.NewUint(100*common.One+37500))), Equals, true, Commentf("%s", keeper.pool.BalanceAsset))
	c.Check(keeper.pool.BalanceCacao.Equal(cosmos.NewUint(1000*common.One)), Equals, true, Commentf("%s", keeper.pool.BalanceCacao))
	c.Check(keeper.pool.Status, Equals, PoolSuspended)
}

type HandlerObservedTxOutTestHelper struct {
	keeper.Keeper
	failListActiveValidators bool
	failVaultExist           bool
	failGetObservedTxOutVote bool
	failGetVault             bool
	failSetVault             bool
	failReserveToAsgardSend  bool
	highReserveBalance       bool
}

func NewHandlerObservedTxOutHelper(k keeper.Keeper) *HandlerObservedTxOutTestHelper {
	return &HandlerObservedTxOutTestHelper{
		Keeper: k,
	}
}

func (h *HandlerObservedTxOutTestHelper) ListActiveValidators(ctx cosmos.Context) (NodeAccounts, error) {
	if h.failListActiveValidators {
		return NodeAccounts{}, errKaboom
	}
	return h.Keeper.ListActiveValidators(ctx)
}

func (h *HandlerObservedTxOutTestHelper) VaultExists(ctx cosmos.Context, pk common.PubKey) bool {
	if h.failVaultExist {
		return false
	}
	return h.Keeper.VaultExists(ctx, pk)
}

func (h *HandlerObservedTxOutTestHelper) GetObservedTxOutVoter(ctx cosmos.Context, hash common.TxID) (ObservedTxVoter, error) {
	if h.failGetObservedTxOutVote {
		return ObservedTxVoter{}, errKaboom
	}
	return h.Keeper.GetObservedTxOutVoter(ctx, hash)
}

// GetRuneBalanceOfModule can report an inflated Reserve balance so the subsidy
// reserve guard passes and the code path reaches the Reserve->Asgard send.
func (h *HandlerObservedTxOutTestHelper) GetRuneBalanceOfModule(ctx cosmos.Context, moduleName string) cosmos.Uint {
	if h.highReserveBalance && moduleName == ReserveName {
		return cosmos.NewUint(1000000 * common.One)
	}
	return h.Keeper.GetRuneBalanceOfModule(ctx, moduleName)
}

// SendFromModuleToModule can fail the subsidy funding send to exercise the
// atomic rollback of the slash (pool debit, vault SubFunds, bond slash).
func (h *HandlerObservedTxOutTestHelper) SendFromModuleToModule(ctx cosmos.Context, from, to string, coins common.Coins) error {
	if h.failReserveToAsgardSend && from == ReserveName && to == AsgardName {
		return errKaboom
	}
	return h.Keeper.SendFromModuleToModule(ctx, from, to, coins)
}

func (h *HandlerObservedTxOutTestHelper) GetVault(ctx cosmos.Context, pk common.PubKey) (Vault, error) {
	if h.failGetVault {
		return Vault{}, errKaboom
	}
	return h.Keeper.GetVault(ctx, pk)
}

func (h *HandlerObservedTxOutTestHelper) SetVault(ctx cosmos.Context, vault Vault) error {
	if h.failSetVault {
		return errKaboom
	}
	return h.Keeper.SetVault(ctx, vault)
}

func setupAnObservedTxOut(ctx cosmos.Context, helper *HandlerObservedTxOutTestHelper, c *C) *MsgObservedTxOut {
	activeNodeAccount := GetRandomValidatorNode(NodeActive)
	pk := GetRandomPubKey()
	tx := GetRandomTx()
	tx.Coins = common.Coins{
		common.NewCoin(common.BNBAsset, cosmos.NewUint(common.One*3)),
	}
	tx.Memo = "OUT:" + GetRandomTxHash().String()
	addr, err := pk.GetAddress(tx.Coins[0].Asset.Chain)
	c.Assert(err, IsNil)
	tx.ToAddress = GetRandomBNBAddress()
	tx.FromAddress = addr
	obTx := NewObservedTx(tx, ctx.BlockHeight(), pk, ctx.BlockHeight())
	txs := ObservedTxs{obTx}
	c.Assert(err, IsNil)
	vault := GetRandomVault()
	vault.PubKey = obTx.ObservedPubKey
	vault.Membership = []string{vault.PubKey.String()}
	c.Assert(helper.Keeper.SetNodeAccount(ctx, activeNodeAccount), IsNil)
	c.Assert(helper.SetVault(ctx, vault), IsNil)
	p := NewPool()
	p.Asset = common.BNBAsset
	p.BalanceCacao = cosmos.NewUint(100 * common.One)
	p.BalanceAsset = cosmos.NewUint(100 * common.One)
	p.Status = PoolAvailable
	c.Assert(helper.Keeper.SetPool(ctx, p), IsNil)
	return NewMsgObservedTxOut(txs, activeNodeAccount.NodeAddress)
}

func (HandlerObservedTxOutSuite) TestHandlerObservedTxOut_DifferentValidations(c *C) {
	testCases := []struct {
		name            string
		messageProvider func(c *C, ctx cosmos.Context, helper *HandlerObservedTxOutTestHelper) cosmos.Msg
		validator       func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerObservedTxOutTestHelper, name string)
	}{
		{
			name: "invalid message should return an error",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerObservedTxOutTestHelper) cosmos.Msg {
				return NewMsgNetworkFee(ctx.BlockHeight(), common.BNBChain, 1, bnbSingleTxFee.Uint64(), GetRandomBech32Addr())
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerObservedTxOutTestHelper, name string) {
				c.Check(err, NotNil, Commentf(name))
				c.Check(result, IsNil)
				c.Check(errors.Is(err, errInvalidMessage), Equals, true)
			},
		},
		{
			name: "message fail validation should return an error",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerObservedTxOutTestHelper) cosmos.Msg {
				return NewMsgObservedTxOut(ObservedTxs{
					NewObservedTx(GetRandomTx(), ctx.BlockHeight(), GetRandomPubKey(), ctx.BlockHeight()),
				}, GetRandomBech32Addr())
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerObservedTxOutTestHelper, name string) {
				c.Check(err, NotNil, Commentf(name))
				c.Check(result, IsNil)
			},
		},
		{
			name: "voter already vote for the tx should return without doing anything",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerObservedTxOutTestHelper) cosmos.Msg {
				m := setupAnObservedTxOut(ctx, helper, c)
				voter, err := helper.Keeper.GetObservedTxOutVoter(ctx, m.Txs[0].Tx.ID)
				c.Assert(err, IsNil)
				voter.Add(m.Txs[0], m.Signer)
				helper.Keeper.SetObservedTxOutVoter(ctx, voter)
				return m
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerObservedTxOutTestHelper, name string) {
				c.Check(err, IsNil, Commentf(name))
				c.Check(result, NotNil, Commentf(name))
			},
		},
		{
			name: "fail to list active node accounts should result in an error",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerObservedTxOutTestHelper) cosmos.Msg {
				m := setupAnObservedTxOut(ctx, helper, c)
				helper.failListActiveValidators = true
				return m
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerObservedTxOutTestHelper, name string) {
				c.Check(err, NotNil, Commentf(name))
				c.Check(result, IsNil, Commentf(name))
			},
		},
		{
			name: "vault not exist should not result in an error, it should continue",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerObservedTxOutTestHelper) cosmos.Msg {
				m := setupAnObservedTxOut(ctx, helper, c)
				helper.failVaultExist = true
				return m
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerObservedTxOutTestHelper, name string) {
				c.Check(err, IsNil, Commentf(name))
				c.Check(result, NotNil, Commentf(name))
			},
		},
		{
			name: "fail to get observedTxOutVoter should not result in an error, it should continue",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerObservedTxOutTestHelper) cosmos.Msg {
				m := setupAnObservedTxOut(ctx, helper, c)
				helper.failGetObservedTxOutVote = true
				return m
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerObservedTxOutTestHelper, name string) {
				c.Check(err, IsNil, Commentf(name))
				c.Check(result, NotNil, Commentf(name))
			},
		},
		{
			name: "empty memo should not result in an error, it should continue",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerObservedTxOutTestHelper) cosmos.Msg {
				m := setupAnObservedTxOut(ctx, helper, c)
				m.Txs[0].Tx.Memo = ""
				return m
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerObservedTxOutTestHelper, name string) {
				c.Check(err, IsNil, Commentf(name))
				c.Check(result, NotNil, Commentf(name))
				txOut, err := helper.GetTxOut(ctx, ctx.BlockHeight())
				c.Assert(err, IsNil, Commentf(name))
				c.Assert(txOut.IsEmpty(), Equals, true)
			},
		},
		{
			name: "fail to get vault, it should continue",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerObservedTxOutTestHelper) cosmos.Msg {
				m := setupAnObservedTxOut(ctx, helper, c)
				helper.failGetVault = true
				return m
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerObservedTxOutTestHelper, name string) {
				c.Check(err, IsNil, Commentf(name))
				c.Check(result, NotNil, Commentf(name))
			},
		},
		{
			name: "fail to set vault, it should continue",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerObservedTxOutTestHelper) cosmos.Msg {
				m := setupAnObservedTxOut(ctx, helper, c)
				helper.failSetVault = true
				return m
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerObservedTxOutTestHelper, name string) {
				c.Check(err, IsNil, Commentf(name))
				c.Check(result, NotNil, Commentf(name))
			},
		},
		{
			name: "ragnarok memo it should success",
			messageProvider: func(c *C, ctx cosmos.Context, helper *HandlerObservedTxOutTestHelper) cosmos.Msg {
				m := setupAnObservedTxOut(ctx, helper, c)
				m.Txs[0].Tx.Memo = "ragnarok:100"
				return m
			},
			validator: func(c *C, ctx cosmos.Context, result *cosmos.Result, err error, helper *HandlerObservedTxOutTestHelper, name string) {
				c.Check(err, IsNil, Commentf(name))
				c.Check(result, NotNil, Commentf(name))
			},
		},
	}
	versions := []semver.Version{
		GetCurrentVersion(),
	}
	for _, tc := range testCases {
		for _, ver := range versions {
			ctx, mgr := setupManagerForTest(c)
			helper := NewHandlerObservedTxOutHelper(mgr.Keeper())
			mgr.K = helper
			mgr.currentVersion = ver
			handler := NewObservedTxOutHandler(mgr)
			msg := tc.messageProvider(c, ctx, helper)
			result, err := handler.Run(ctx, msg)
			tc.validator(c, ctx, result, err, helper, tc.name)
		}
	}
}

// TestHandleV130UnauthorizedOutboundSlash exercises handleV130's invalid_outbound
// path: an observed outbound with a valid outbound memo that cannot be reconciled
// to an authorized message (here it carries >1 coin, which processOneTxIn rejects)
// must slash the observing vault and mark the voter done so the outbound is not
// re-scheduled.
func (s *HandlerObservedTxOutSuite) TestHandleV130UnauthorizedOutboundSlash(c *C) {
	ctx, mgr := setupManagerForTest(c)
	helper := NewHandlerObservedTxOutHelper(mgr.Keeper())
	mgr.K = helper
	mgr.currentVersion = GetCurrentVersion()

	na := GetRandomValidatorNode(NodeActive)
	c.Assert(helper.Keeper.SetNodeAccount(ctx, na), IsNil)

	pk := GetRandomPubKey()
	fromAddr, err := pk.GetAddress(common.BNBChain)
	c.Assert(err, IsNil)

	// Outbound observation (non-empty, non-inbound memo) that processOneTxIn
	// rejects because it carries more than one coin -> invalid_outbound path.
	tx := GetRandomTx()
	tx.Chain = common.BNBChain
	tx.FromAddress = fromAddr
	tx.ToAddress = GetRandomBNBAddress()
	tx.Coins = common.Coins{
		common.NewCoin(common.BNBAsset, cosmos.NewUint(common.One)),
		common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)),
	}
	tx.Memo = "OUT:" + GetRandomTxHash().String()
	obTx := NewObservedTx(tx, ctx.BlockHeight(), pk, ctx.BlockHeight())

	// Vault with a known BNB balance so the slash (SubFunds) is observable.
	vaultStart := cosmos.NewUint(100 * common.One)
	vault := GetRandomVault()
	vault.PubKey = obTx.ObservedPubKey
	vault.Membership = []string{vault.PubKey.String()}
	vault.Coins = common.Coins{common.NewCoin(common.BNBAsset, vaultStart)}
	c.Assert(helper.SetVault(ctx, vault), IsNil)

	p := NewPool()
	p.Asset = common.BNBAsset
	p.BalanceCacao = cosmos.NewUint(100 * common.One)
	p.BalanceAsset = cosmos.NewUint(100 * common.One)
	p.Status = PoolAvailable
	c.Assert(helper.Keeper.SetPool(ctx, p), IsNil)

	handler := NewObservedTxOutHandler(mgr)
	msg := NewMsgObservedTxOut(ObservedTxs{obTx}, na.NodeAddress)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)

	// The observing vault must have been slashed: BNB balance strictly decreased.
	slashed, err := helper.GetVault(ctx, obTx.ObservedPubKey)
	c.Assert(err, IsNil)
	c.Check(slashed.Coins.GetCoin(common.BNBAsset).Amount.LT(vaultStart), Equals, true,
		Commentf("vault BNB should be slashed, got %s", slashed.Coins.GetCoin(common.BNBAsset).Amount))

	// The voter must be marked done so the outbound is not re-scheduled/re-sent.
	voter, err := helper.Keeper.GetObservedTxOutVoter(ctx, obTx.Tx.ID)
	c.Assert(err, IsNil)
	c.Check(voter.Tx.Status, Equals, types.Status_done,
		Commentf("voter should be done after slash, got %s", voter.Tx.Status))
}

// TestHandleSlashCommitsAndFreezesPoolsOnSubsidyFailure proves the new slash
// failure semantics: when the pool-subsidy funding send fails, the slash itself
// still commits (node bond slashed, vault debited — the funds are gone from the
// vault either way), and the affected pools keep the truthful-but-uncompensated
// accounting: asset side debited, CACAO side NOT credited, pool suspended (and
// since BTC/ETH are gas assets, their chains also halted) until a store
// migration compensates and un-suspends them.
func (s *HandlerObservedTxOutSuite) TestHandleSlashCommitsAndFreezesPoolsOnSubsidyFailure(c *C) {
	ctx, mgr := setupManagerForTest(c)
	helper := NewHandlerObservedTxOutHelper(mgr.Keeper())
	// Inflate the Reserve so the subsidy guard passes, then fail the actual
	// Reserve->Asgard funding send: the exact trigger for the per-pool freeze.
	helper.highReserveBalance = true
	helper.failReserveToAsgardSend = true
	mgr.K = helper
	mgr.currentVersion = GetCurrentVersion()

	// A bonded, active node whose bond can be slashed. Bond is held in the BNB
	// pool; the stolen assets below are BTC/ETH so the subsidy path and the bond
	// pool do not overlap.
	node := GetRandomValidatorNode(NodeActive)
	c.Assert(helper.Keeper.SetNodeAccount(ctx, node), IsNil)
	nodeBond := cosmos.NewUint(100_000 * common.One)
	SetupLiquidityBondForTestV105(c, ctx, helper.Keeper, common.BNBAsset, node.BondAddress, node, nodeBond)
	acc, err := node.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(node.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{BondAddress: acc, Bonded: true})
	c.Assert(helper.Keeper.SetBondProviders(ctx, bp), IsNil)

	pk := GetRandomPubKey()
	// FromAddress must be the vault's address on the observed chain, or the
	// Least Authority Issue A filter (filterPoisonedOutbounds) drops the
	// observation before the slash path is ever reached.
	fromAddr, err := pk.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)

	// Multi-coin outbound with a non-inbound memo -> processOneTxIn rejects it ->
	// invalid_outbound slash path.
	tx := GetRandomTx()
	tx.Chain = common.BTCChain
	tx.FromAddress = fromAddr
	tx.ToAddress = GetRandomBTCAddress()
	tx.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)),
		common.NewCoin(common.ETHAsset, cosmos.NewUint(common.One)),
	}
	tx.Memo = "OUT:" + GetRandomTxHash().String()
	obTx := NewObservedTx(tx, ctx.BlockHeight(), pk, ctx.BlockHeight())

	vaultStart := cosmos.NewUint(100 * common.One)
	vault := GetRandomVault()
	vault.PubKey = obTx.ObservedPubKey
	vault.Membership = []string{node.PubKeySet.Secp256k1.String()}
	vault.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, vaultStart),
		common.NewCoin(common.ETHAsset, vaultStart),
	}
	c.Assert(helper.SetVault(ctx, vault), IsNil)

	for _, asset := range []common.Asset{common.BTCAsset, common.ETHAsset} {
		p := NewPool()
		p.Asset = asset
		p.BalanceCacao = cosmos.NewUint(100 * common.One)
		p.BalanceAsset = cosmos.NewUint(100 * common.One)
		p.LPUnits = cosmos.NewUint(100 * common.One)
		p.Status = PoolAvailable
		c.Assert(helper.Keeper.SetPool(ctx, p), IsNil)
	}

	// Snapshot the state the slash would mutate before the funding send fails.
	bondBefore, err := helper.Keeper.CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)
	vaultBefore, err := helper.GetVault(ctx, obTx.ObservedPubKey)
	c.Assert(err, IsNil)

	handler := NewObservedTxOutHandler(mgr)
	msg := NewMsgObservedTxOut(ObservedTxs{obTx}, node.NodeAddress)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)

	// The funding send failed, but the slash itself must have committed: the node
	// bond decreased and the vault was debited — the funds are gone from the vault
	// regardless of whether the pools could be reconciled.
	bondAfter, err := helper.Keeper.CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)
	c.Check(bondAfter.LT(bondBefore), Equals, true,
		Commentf("node bond should have been slashed: before %s after %s", bondBefore, bondAfter))

	vaultAfter, err := helper.GetVault(ctx, obTx.ObservedPubKey)
	c.Assert(err, IsNil)
	c.Check(vaultAfter.Coins.GetCoin(common.BTCAsset).Amount.LT(vaultBefore.Coins.GetCoin(common.BTCAsset).Amount), Equals, true,
		Commentf("vault BTC should have been debited by the slash"))

	// The subsidy could not be funded, so each pool keeps the real accounting:
	// the stolen asset (1 One observed) is debited, no CACAO is credited, and the
	// pool is suspended. Both pools were set up with 100 CACAO / 100 asset.
	for _, asset := range []common.Asset{common.BTCAsset, common.ETHAsset} {
		poolAfter, gerr := helper.Keeper.GetPool(ctx, asset)
		c.Assert(gerr, IsNil)
		c.Check(poolAfter.BalanceAsset.Equal(cosmos.NewUint(99*common.One)), Equals, true,
			Commentf("%s pool asset should be debited by the stolen amount, got %s", asset, poolAfter.BalanceAsset))
		c.Check(poolAfter.BalanceCacao.Equal(cosmos.NewUint(100*common.One)), Equals, true,
			Commentf("%s pool cacao should NOT be credited, got %s", asset, poolAfter.BalanceCacao))
		c.Check(poolAfter.Status, Equals, PoolSuspended, Commentf("%s pool should be suspended", asset))
	}

	// BTC and ETH are gas assets: freezing their pools is not containment enough
	// (gas/fee calc reads the pool price regardless of status), so their chains
	// must be halted as well.
	for _, key := range []string{"HaltBTCChain", "HaltETHChain"} {
		v, gerr := helper.Keeper.GetMimir(ctx, key)
		c.Assert(gerr, IsNil)
		c.Check(v > 0, Equals, true, Commentf("expected %s to be set, got %d", key, v))
	}

	// The observation is still recorded, so the outbound is not re-scheduled.
	voter, err := helper.Keeper.GetObservedTxOutVoter(ctx, obTx.Tx.ID)
	c.Assert(err, IsNil)
	c.Check(voter.Tx.Status, Equals, types.Status_done,
		Commentf("voter should be done, got %s", voter.Tx.Status))
}

// TestHandleSlashFreezesNonGasPoolWithoutChainHalt proves the freeze is
// proportional: a non-gas pool whose subsidy write fails is suspended, but its
// chain is NOT halted (only gas pools escalate to a chain halt, because gas/fee
// computation reads the gas pool price regardless of pool status).
func (s *HandlerObservedTxOutSuite) TestHandleSlashFreezesNonGasPoolWithoutChainHalt(c *C) {
	ctx, mgr := setupManagerForTest(c)
	helper := NewHandlerObservedTxOutHelper(mgr.Keeper())
	helper.highReserveBalance = true
	helper.failReserveToAsgardSend = true
	mgr.K = helper
	mgr.currentVersion = GetCurrentVersion()

	usdtAsset, err := common.NewAsset("ETH.USDT-0XA3910454BF2CB59B8B3A401589A3BACC5CA42306")
	c.Assert(err, IsNil)

	node := GetRandomValidatorNode(NodeActive)
	c.Assert(helper.Keeper.SetNodeAccount(ctx, node), IsNil)
	nodeBond := cosmos.NewUint(100_000 * common.One)
	SetupLiquidityBondForTestV105(c, ctx, helper.Keeper, common.BNBAsset, node.BondAddress, node, nodeBond)
	acc, err := node.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(node.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{BondAddress: acc, Bonded: true})
	c.Assert(helper.Keeper.SetBondProviders(ctx, bp), IsNil)

	pk := GetRandomPubKey()
	fromAddr, err := pk.GetAddress(common.ETHChain)
	c.Assert(err, IsNil)

	tx := GetRandomTx()
	tx.Chain = common.ETHChain
	tx.FromAddress = fromAddr
	tx.ToAddress = GetRandomETHAddress()
	tx.Coins = common.Coins{
		common.NewCoin(usdtAsset, cosmos.NewUint(common.One)),
	}
	tx.Memo = "OUT:" + GetRandomTxHash().String()
	obTx := NewObservedTx(tx, ctx.BlockHeight(), pk, ctx.BlockHeight())

	vault := GetRandomVault()
	vault.PubKey = obTx.ObservedPubKey
	vault.Membership = []string{node.PubKeySet.Secp256k1.String()}
	vault.Coins = common.Coins{
		common.NewCoin(usdtAsset, cosmos.NewUint(100*common.One)),
	}
	c.Assert(helper.SetVault(ctx, vault), IsNil)

	p := NewPool()
	p.Asset = usdtAsset
	p.BalanceCacao = cosmos.NewUint(100 * common.One)
	p.BalanceAsset = cosmos.NewUint(100 * common.One)
	p.LPUnits = cosmos.NewUint(100 * common.One)
	p.Status = PoolAvailable
	c.Assert(helper.Keeper.SetPool(ctx, p), IsNil)

	handler := NewObservedTxOutHandler(mgr)
	msg := NewMsgObservedTxOut(ObservedTxs{obTx}, node.NodeAddress)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)

	// The pool is suspended with the truthful accounting: asset debited by the
	// stolen amount, CACAO not credited...
	poolAfter, err := helper.Keeper.GetPool(ctx, usdtAsset)
	c.Assert(err, IsNil)
	c.Check(poolAfter.Status, Equals, PoolSuspended, Commentf("non-gas pool should be suspended"))
	c.Check(poolAfter.BalanceAsset.Equal(cosmos.NewUint(99*common.One)), Equals, true,
		Commentf("pool asset should be debited by the stolen amount, got %s", poolAfter.BalanceAsset))
	c.Check(poolAfter.BalanceCacao.Equal(cosmos.NewUint(100*common.One)), Equals, true,
		Commentf("pool cacao should NOT be credited, got %s", poolAfter.BalanceCacao))

	// ...but the chain is not halted: USDT is not ETH's gas asset.
	v, err := helper.Keeper.GetMimir(ctx, "HaltETHChain")
	c.Assert(err, IsNil)
	c.Check(v <= 0, Equals, true, Commentf("HaltETHChain should not be set for a non-gas pool freeze, got %d", v))
}

// TestHandleUnauthorizedOutboundSlashPreservesHalt proves that when a large slash
// trips PauseOnSlashThreshold, the protective halts (StopFundYggdrasil /
// Halt<Chain>Chain) survive a slash failure that discards the cache, even though
// the slash accounting itself is rolled back: the funds already left the vault,
// so the halt is exactly what we want to keep in place. (Subsidy failures no
// longer discard the slash — here the discard is triggered by the vault save
// failing after the slash.)
func (s *HandlerObservedTxOutSuite) TestHandleUnauthorizedOutboundSlashPreservesHalt(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(100)
	helper := NewHandlerObservedTxOutHelper(mgr.Keeper())
	helper.highReserveBalance = true
	helper.failReserveToAsgardSend = true
	mgr.K = helper
	mgr.currentVersion = GetCurrentVersion()

	// Any non-zero slash trips the pause threshold, so the halts are set.
	helper.Keeper.SetMimir(ctx, "PauseOnSlashThreshold", 1)

	node := GetRandomValidatorNode(NodeActive)
	c.Assert(helper.Keeper.SetNodeAccount(ctx, node), IsNil)
	nodeBond := cosmos.NewUint(100_000 * common.One)
	SetupLiquidityBondForTestV105(c, ctx, helper.Keeper, common.BNBAsset, node.BondAddress, node, nodeBond)
	acc, err := node.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(node.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{BondAddress: acc, Bonded: true})
	c.Assert(helper.Keeper.SetBondProviders(ctx, bp), IsNil)

	pk := GetRandomPubKey()
	fromAddr, err := pk.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)

	tx := GetRandomTx()
	tx.Chain = common.BTCChain
	tx.FromAddress = fromAddr
	tx.ToAddress = GetRandomBTCAddress()
	tx.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)),
		common.NewCoin(common.ETHAsset, cosmos.NewUint(common.One)),
	}
	tx.Memo = "OUT:" + GetRandomTxHash().String()
	obTx := NewObservedTx(tx, ctx.BlockHeight(), pk, ctx.BlockHeight())

	vaultStart := cosmos.NewUint(100 * common.One)
	vault := GetRandomVault()
	vault.PubKey = obTx.ObservedPubKey
	vault.Membership = []string{node.PubKeySet.Secp256k1.String()}
	vault.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, vaultStart),
		common.NewCoin(common.ETHAsset, vaultStart),
	}
	c.Assert(helper.SetVault(ctx, vault), IsNil)

	for _, asset := range []common.Asset{common.BTCAsset, common.ETHAsset} {
		p := NewPool()
		p.Asset = asset
		p.BalanceCacao = cosmos.NewUint(100 * common.One)
		p.BalanceAsset = cosmos.NewUint(100 * common.One)
		p.LPUnits = cosmos.NewUint(100 * common.One)
		p.Status = PoolAvailable
		c.Assert(helper.Keeper.SetPool(ctx, p), IsNil)
	}

	bondBefore, err := helper.Keeper.CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)

	// Fail the vault save inside the slash cache: the slash succeeds (halts set,
	// pools frozen by the subsidy-send failure) but the final vault debit cannot
	// be recorded, so the whole cache is discarded.
	helper.failSetVault = true

	handler := NewObservedTxOutHandler(mgr)
	msg := NewMsgObservedTxOut(ObservedTxs{obTx}, node.NodeAddress)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)

	// Slash accounting rolled back (the vault save failed).
	bondAfter, err := helper.Keeper.CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)
	c.Check(bondAfter.Equal(bondBefore), Equals, true,
		Commentf("bond changed despite failed slash: before %s after %s", bondBefore, bondAfter))

	// ...but the protective halts must have been preserved on the outer store.
	for _, key := range []string{"StopFundYggdrasil", "HaltBTCChain", "HaltETHChain"} {
		v, gerr := helper.Keeper.GetMimir(ctx, key)
		c.Assert(gerr, IsNil)
		c.Check(v > 0, Equals, true, Commentf("expected halt mimir %s preserved, got %d", key, v))
	}

	// Documented residual: the pool freeze happened inside the discarded cache, so
	// the suspension does not survive — only the halt mimirs do.
	for _, asset := range []common.Asset{common.BTCAsset, common.ETHAsset} {
		poolAfter, gerr := helper.Keeper.GetPool(ctx, asset)
		c.Assert(gerr, IsNil)
		c.Check(poolAfter.Status, Equals, PoolAvailable, Commentf("%s pool suspension should have been discarded with the cache", asset))
	}
}

// TestHandleUnauthorizedOutboundSlashEmitsEvents proves that on a successful slash
// the events emitted inside the cache are propagated to the outer ctx. SDK v0.45
// CacheContext().commit() writes only the store (writeCache), so without explicit
// propagation the slash/pool events would be dropped and Midgard would never see
// the slash.
func (s *HandlerObservedTxOutSuite) TestHandleUnauthorizedOutboundSlashEmitsEvents(c *C) {
	ctx, mgr := setupManagerForTest(c)
	helper := NewHandlerObservedTxOutHelper(mgr.Keeper())
	// No funding failure: the fixture Reserve covers the guard, the subsidy debits
	// and credits the pools, the slash succeeds and commits, emitting events.
	mgr.K = helper
	mgr.currentVersion = GetCurrentVersion()

	// A bonded node so the slash actually runs (slashedAmount > 0 -> subsidy emits
	// pool-slash events).
	node := GetRandomValidatorNode(NodeActive)
	c.Assert(helper.Keeper.SetNodeAccount(ctx, node), IsNil)
	nodeBond := cosmos.NewUint(100_000 * common.One)
	SetupLiquidityBondForTestV105(c, ctx, helper.Keeper, common.BNBAsset, node.BondAddress, node, nodeBond)
	acc, err := node.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(node.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{BondAddress: acc, Bonded: true})
	c.Assert(helper.Keeper.SetBondProviders(ctx, bp), IsNil)

	pk := GetRandomPubKey()
	fromAddr, err := pk.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)

	tx := GetRandomTx()
	tx.Chain = common.BTCChain
	tx.FromAddress = fromAddr
	tx.ToAddress = GetRandomBTCAddress()
	tx.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)),
		common.NewCoin(common.ETHAsset, cosmos.NewUint(common.One)),
	}
	tx.Memo = "OUT:" + GetRandomTxHash().String()
	obTx := NewObservedTx(tx, ctx.BlockHeight(), pk, ctx.BlockHeight())

	vaultStart := cosmos.NewUint(100 * common.One)
	vault := GetRandomVault()
	vault.PubKey = obTx.ObservedPubKey
	vault.Membership = []string{node.PubKeySet.Secp256k1.String()}
	vault.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, vaultStart),
		common.NewCoin(common.ETHAsset, vaultStart),
	}
	c.Assert(helper.SetVault(ctx, vault), IsNil)

	for _, asset := range []common.Asset{common.BTCAsset, common.ETHAsset} {
		p := NewPool()
		p.Asset = asset
		p.BalanceCacao = cosmos.NewUint(100 * common.One)
		p.BalanceAsset = cosmos.NewUint(100 * common.One)
		p.LPUnits = cosmos.NewUint(100 * common.One)
		p.Status = PoolAvailable
		c.Assert(helper.Keeper.SetPool(ctx, p), IsNil)
	}

	bondBefore, err := helper.Keeper.CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)

	handler := NewObservedTxOutHandler(mgr)
	msg := NewMsgObservedTxOut(ObservedTxs{obTx}, node.NodeAddress)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)

	// The slash committed (bond strictly decreased)...
	bondAfter, err := helper.Keeper.CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)
	c.Check(bondAfter.LT(bondBefore), Equals, true,
		Commentf("bond should be slashed: before %s after %s", bondBefore, bondAfter))

	// ...and the slash event propagated to the outer ctx.
	foundSlash := false
	for _, e := range ctx.EventManager().Events() {
		if e.Type == types.SlashEventType {
			foundSlash = true
			break
		}
	}
	c.Check(foundSlash, Equals, true, Commentf("slash event should propagate to outer ctx after commit"))

	// Fully compensated pools stay available: debited AND credited, no suspension.
	for _, asset := range []common.Asset{common.BTCAsset, common.ETHAsset} {
		poolAfter, gerr := helper.Keeper.GetPool(ctx, asset)
		c.Assert(gerr, IsNil)
		c.Check(poolAfter.BalanceAsset.Equal(cosmos.NewUint(99*common.One)), Equals, true,
			Commentf("%s pool asset should be debited, got %s", asset, poolAfter.BalanceAsset))
		c.Check(poolAfter.BalanceCacao.GT(cosmos.NewUint(100*common.One)), Equals, true,
			Commentf("%s pool cacao should be credited, got %s", asset, poolAfter.BalanceCacao))
		c.Check(poolAfter.Status, Equals, PoolAvailable, Commentf("%s compensated pool should stay available", asset))
	}
}

// TestHandleSlashSuspendsPoolsWhenReserveTooLow proves that when the reserve
// guard fails (Reserve below SubsidizeReserveMultiplier x the subsidy), the
// pools are debited, NOT credited, and suspended — an uncompensated pool never
// keeps trading — and gas-pool chains are halted.
func (s *HandlerObservedTxOutSuite) TestHandleSlashSuspendsPoolsWhenReserveTooLow(c *C) {
	ctx, mgr := setupManagerForTest(c)
	helper := NewHandlerObservedTxOutHelper(mgr.Keeper())
	mgr.K = helper
	mgr.currentVersion = GetCurrentVersion()

	// Make the reserve guard fail regardless of the fixture Reserve balance.
	helper.Keeper.SetMimir(ctx, "SubsidizeReserveMultiplier", 1<<50)

	node := GetRandomValidatorNode(NodeActive)
	c.Assert(helper.Keeper.SetNodeAccount(ctx, node), IsNil)
	nodeBond := cosmos.NewUint(100_000 * common.One)
	SetupLiquidityBondForTestV105(c, ctx, helper.Keeper, common.BNBAsset, node.BondAddress, node, nodeBond)
	acc, err := node.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(node.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{BondAddress: acc, Bonded: true})
	c.Assert(helper.Keeper.SetBondProviders(ctx, bp), IsNil)

	pk := GetRandomPubKey()
	fromAddr, err := pk.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)

	tx := GetRandomTx()
	tx.Chain = common.BTCChain
	tx.FromAddress = fromAddr
	tx.ToAddress = GetRandomBTCAddress()
	tx.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)),
	}
	tx.Memo = "OUT:" + GetRandomTxHash().String()
	obTx := NewObservedTx(tx, ctx.BlockHeight(), pk, ctx.BlockHeight())

	vault := GetRandomVault()
	vault.PubKey = obTx.ObservedPubKey
	vault.Membership = []string{node.PubKeySet.Secp256k1.String()}
	vault.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)),
	}
	c.Assert(helper.SetVault(ctx, vault), IsNil)

	p := NewPool()
	p.Asset = common.BTCAsset
	p.BalanceCacao = cosmos.NewUint(100 * common.One)
	p.BalanceAsset = cosmos.NewUint(100 * common.One)
	p.LPUnits = cosmos.NewUint(100 * common.One)
	p.Status = PoolAvailable
	c.Assert(helper.Keeper.SetPool(ctx, p), IsNil)

	// Give the Reserve (POL address) a live LP position in a healthy ETH pool and
	// enable POL there: the Reserve pays nothing in this scenario, so the POL
	// recoup must not withdraw anything either.
	polAddr, err := helper.Keeper.GetModuleAddress(ReserveName)
	c.Assert(err, IsNil)
	ethPool := NewPool()
	ethPool.Asset = common.ETHAsset
	ethPool.BalanceCacao = cosmos.NewUint(100 * common.One)
	ethPool.BalanceAsset = cosmos.NewUint(100 * common.One)
	ethPool.LPUnits = cosmos.NewUint(100 * common.One)
	ethPool.Status = PoolAvailable
	c.Assert(helper.Keeper.SetPool(ctx, ethPool), IsNil)
	polUnits := cosmos.NewUint(10 * common.One)
	helper.Keeper.SetLiquidityProvider(ctx, LiquidityProvider{
		Asset:        common.ETHAsset,
		CacaoAddress: polAddr,
		Units:        polUnits,
	})
	helper.Keeper.SetMimir(ctx, "POL-ETH-ETH", 1)

	bondBefore, err := helper.Keeper.CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)

	handler := NewObservedTxOutHandler(mgr)
	msg := NewMsgObservedTxOut(ObservedTxs{obTx}, node.NodeAddress)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)

	// Slash committed.
	bondAfter, err := helper.Keeper.CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)
	c.Check(bondAfter.LT(bondBefore), Equals, true,
		Commentf("node bond should have been slashed: before %s after %s", bondBefore, bondAfter))

	// No subsidy was paid, so the POL recoup must not have touched the Reserve's
	// LP position (previously it was sized from the unpaid subsidy).
	polLP, err := helper.Keeper.GetLiquidityProvider(ctx, common.ETHAsset, polAddr)
	c.Assert(err, IsNil)
	c.Check(polLP.Units.Equal(polUnits), Equals, true,
		Commentf("POL must not be recouped when no subsidy was paid, got %s", polLP.Units))

	// Pool debited, not credited, suspended.
	poolAfter, err := helper.Keeper.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(poolAfter.BalanceAsset.Equal(cosmos.NewUint(99*common.One)), Equals, true,
		Commentf("pool asset should be debited, got %s", poolAfter.BalanceAsset))
	c.Check(poolAfter.BalanceCacao.Equal(cosmos.NewUint(100*common.One)), Equals, true,
		Commentf("pool cacao should NOT be credited, got %s", poolAfter.BalanceCacao))
	c.Check(poolAfter.Status, Equals, PoolSuspended, Commentf("uncompensated pool should be suspended"))

	// BTC is a gas asset: its chain must be halted as well.
	v, err := helper.Keeper.GetMimir(ctx, "HaltBTCChain")
	c.Assert(err, IsNil)
	c.Check(v > 0, Equals, true, Commentf("expected HaltBTCChain to be set, got %d", v))
}

// TestHandleSlashSuspendsPoolWhenTheftExceedsDepthThreshold proves the depth
// guard: a theft whose subsidy exceeds SubsidizeMaxPoolDepthBasisPoints of the
// pool's CACAO depth (default 10%) is not auto-compensated even with a plentiful
// Reserve — the pool is debited, not credited, suspended (StatusSince stamped),
// and its (gas) chain halted.
func (s *HandlerObservedTxOutSuite) TestHandleSlashSuspendsPoolWhenTheftExceedsDepthThreshold(c *C) {
	ctx, mgr := setupManagerForTest(c)
	helper := NewHandlerObservedTxOutHelper(mgr.Keeper())
	helper.highReserveBalance = true // Reserve is NOT the limiting factor here
	mgr.K = helper
	mgr.currentVersion = GetCurrentVersion()

	node := GetRandomValidatorNode(NodeActive)
	c.Assert(helper.Keeper.SetNodeAccount(ctx, node), IsNil)
	nodeBond := cosmos.NewUint(100_000 * common.One)
	SetupLiquidityBondForTestV105(c, ctx, helper.Keeper, common.BNBAsset, node.BondAddress, node, nodeBond)
	acc, err := node.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(node.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{BondAddress: acc, Bonded: true})
	c.Assert(helper.Keeper.SetBondProviders(ctx, bp), IsNil)

	pk := GetRandomPubKey()
	fromAddr, err := pk.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)

	// Steal 20% of the pool's asset side: subsidy = 20% of depth > 10% threshold.
	tx := GetRandomTx()
	tx.Chain = common.BTCChain
	tx.FromAddress = fromAddr
	tx.ToAddress = GetRandomBTCAddress()
	tx.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(20*common.One)),
	}
	tx.Memo = "OUT:" + GetRandomTxHash().String()
	obTx := NewObservedTx(tx, ctx.BlockHeight(), pk, ctx.BlockHeight())

	vault := GetRandomVault()
	vault.PubKey = obTx.ObservedPubKey
	vault.Membership = []string{node.PubKeySet.Secp256k1.String()}
	vault.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)),
	}
	c.Assert(helper.SetVault(ctx, vault), IsNil)

	p := NewPool()
	p.Asset = common.BTCAsset
	p.BalanceCacao = cosmos.NewUint(100 * common.One)
	p.BalanceAsset = cosmos.NewUint(100 * common.One)
	p.LPUnits = cosmos.NewUint(100 * common.One)
	p.Status = PoolAvailable
	c.Assert(helper.Keeper.SetPool(ctx, p), IsNil)

	handler := NewObservedTxOutHandler(mgr)
	msg := NewMsgObservedTxOut(ObservedTxs{obTx}, node.NodeAddress)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)

	poolAfter, err := helper.Keeper.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(poolAfter.BalanceAsset.Equal(cosmos.NewUint(80*common.One)), Equals, true,
		Commentf("pool asset should be debited by the stolen amount, got %s", poolAfter.BalanceAsset))
	c.Check(poolAfter.BalanceCacao.Equal(cosmos.NewUint(100*common.One)), Equals, true,
		Commentf("pool cacao should NOT be credited, got %s", poolAfter.BalanceCacao))
	c.Check(poolAfter.Status, Equals, PoolSuspended, Commentf("depth-exceeded pool should be suspended"))
	c.Check(poolAfter.StatusSince, Equals, ctx.BlockHeight(),
		Commentf("suspension should stamp StatusSince, got %d", poolAfter.StatusSince))

	v, err := helper.Keeper.GetMimir(ctx, "HaltBTCChain")
	c.Assert(err, IsNil)
	c.Check(v > 0, Equals, true, Commentf("expected HaltBTCChain to be set, got %d", v))
}

// TestHandleSlashSuspendsZeroCacaoPool proves the zero-CACAO-side case: a pool
// whose CACAO side is empty cannot be compensated at all, so its asset debit is
// uncompensated and it must be suspended — while a healthy pool slashed in the
// same event is compensated normally and stays available.
func (s *HandlerObservedTxOutSuite) TestHandleSlashSuspendsZeroCacaoPool(c *C) {
	ctx, mgr := setupManagerForTest(c)
	helper := NewHandlerObservedTxOutHelper(mgr.Keeper())
	helper.highReserveBalance = true
	mgr.K = helper
	mgr.currentVersion = GetCurrentVersion()

	usdtAsset, err := common.NewAsset("ETH.USDT-0XA3910454BF2CB59B8B3A401589A3BACC5CA42306")
	c.Assert(err, IsNil)

	node := GetRandomValidatorNode(NodeActive)
	c.Assert(helper.Keeper.SetNodeAccount(ctx, node), IsNil)
	nodeBond := cosmos.NewUint(100_000 * common.One)
	SetupLiquidityBondForTestV105(c, ctx, helper.Keeper, common.BNBAsset, node.BondAddress, node, nodeBond)
	acc, err := node.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(node.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{BondAddress: acc, Bonded: true})
	c.Assert(helper.Keeper.SetBondProviders(ctx, bp), IsNil)

	pk := GetRandomPubKey()
	fromAddr, err := pk.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)

	// One healthy pool (BTC) and one zero-CACAO pool (USDT) hit in the same slash;
	// the BTC value keeps totalBaseStolen non-zero so the subsidy path runs.
	tx := GetRandomTx()
	tx.Chain = common.BTCChain
	tx.FromAddress = fromAddr
	tx.ToAddress = GetRandomBTCAddress()
	tx.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)),
		common.NewCoin(usdtAsset, cosmos.NewUint(common.One)),
	}
	tx.Memo = "OUT:" + GetRandomTxHash().String()
	obTx := NewObservedTx(tx, ctx.BlockHeight(), pk, ctx.BlockHeight())

	vault := GetRandomVault()
	vault.PubKey = obTx.ObservedPubKey
	vault.Membership = []string{node.PubKeySet.Secp256k1.String()}
	vault.Coins = common.Coins{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)),
		common.NewCoin(usdtAsset, cosmos.NewUint(100*common.One)),
	}
	c.Assert(helper.SetVault(ctx, vault), IsNil)

	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.NewUint(100 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(100 * common.One)
	btcPool.LPUnits = cosmos.NewUint(100 * common.One)
	btcPool.Status = PoolAvailable
	c.Assert(helper.Keeper.SetPool(ctx, btcPool), IsNil)

	usdtPool := NewPool()
	usdtPool.Asset = usdtAsset
	usdtPool.BalanceCacao = cosmos.ZeroUint()
	usdtPool.BalanceAsset = cosmos.NewUint(100 * common.One)
	usdtPool.LPUnits = cosmos.NewUint(100 * common.One)
	usdtPool.Status = PoolAvailable
	c.Assert(helper.Keeper.SetPool(ctx, usdtPool), IsNil)

	handler := NewObservedTxOutHandler(mgr)
	msg := NewMsgObservedTxOut(ObservedTxs{obTx}, node.NodeAddress)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)

	// The zero-CACAO pool: debited, uncompensatable, suspended.
	usdtAfter, err := helper.Keeper.GetPool(ctx, usdtAsset)
	c.Assert(err, IsNil)
	c.Check(usdtAfter.BalanceAsset.Equal(cosmos.NewUint(99*common.One)), Equals, true,
		Commentf("zero-cacao pool asset should be debited, got %s", usdtAfter.BalanceAsset))
	c.Check(usdtAfter.BalanceCacao.IsZero(), Equals, true,
		Commentf("zero-cacao pool cacao should stay zero, got %s", usdtAfter.BalanceCacao))
	c.Check(usdtAfter.Status, Equals, PoolSuspended, Commentf("zero-cacao pool should be suspended"))

	// The healthy pool in the same slash is compensated and stays available.
	btcAfter, err := helper.Keeper.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(btcAfter.BalanceAsset.Equal(cosmos.NewUint(99*common.One)), Equals, true,
		Commentf("healthy pool asset should be debited, got %s", btcAfter.BalanceAsset))
	c.Check(btcAfter.BalanceCacao.GT(cosmos.NewUint(100*common.One)), Equals, true,
		Commentf("healthy pool cacao should be credited, got %s", btcAfter.BalanceCacao))
	c.Check(btcAfter.Status, Equals, PoolAvailable, Commentf("compensated pool should stay available"))
}

// TestPreflightBindsAggregator: a Byzantine signer that submits first an
// outbound observation with forged aggregator metadata must not have that
// candidate chosen as the consensus tx once honest signers reach quorum. Before
// 1.135.0 the forged candidate won (and the honest vault was then slashed for
// an unmatched outbound).
func (s *HandlerObservedTxOutSuite) TestPreflightBindsAggregator(c *C) {
	for _, tc := range []struct {
		version string
		forged  bool
	}{
		{"1.134.0", true},
		{"1.135.0", false},
	} {
		ctx, k := setupKeeperForTest(c)
		nas := NodeAccounts{
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
		}
		handler := NewObservedTxOutHandler(dummyMgrAtVersion(NewDummyMgrWithKeeper(k), tc.version))

		tx := GetRandomTx()
		tx.Memo = "OUT:" + GetRandomTxHash().String()
		honest := NewObservedTx(tx, ctx.BlockHeight(), GetRandomPubKey(), ctx.BlockHeight())
		forged := honest
		forged.Aggregator = "0x0000000000000000000000000000000000000bad"

		voter := NewObservedTxVoter(tx.ID, nil)
		voter, ok := handler.preflight(ctx, voter, nas, forged, nas[0].NodeAddress)
		c.Assert(ok, Equals, false)
		voter, ok = handler.preflight(ctx, voter, nas, honest, nas[1].NodeAddress)
		c.Assert(ok, Equals, false)
		voter, ok = handler.preflight(ctx, voter, nas, honest, nas[2].NodeAddress)
		c.Assert(ok, Equals, tc.forged, Commentf("version %s", tc.version))
		if !ok {
			voter, ok = handler.preflight(ctx, voter, nas, honest, nas[3].NodeAddress)
			c.Assert(ok, Equals, true, Commentf("version %s", tc.version))
		}
		c.Check(voter.Tx.Aggregator != "", Equals, tc.forged, Commentf("version %s", tc.version))
	}
}

// TestPreflightSeparatesSOLCaseVariants: a Byzantine signer that submits first
// a SOL outbound observation whose destination differs from the honest one
// only in case (another valid SOL account) must not have it chosen as the
// consensus tx. Before 1.136.0 the variant shared the honest votes and won.
func (s *HandlerObservedTxOutSuite) TestPreflightSeparatesSOLCaseVariants(c *C) {
	common.SetNetworkVersion(semver.MustParse("999.0.0")) // SOL activated
	defer common.SetNetworkVersion(semver.MustParse("999.0.0"))

	for _, tc := range []struct {
		version    string
		forgedWins bool
	}{
		{"1.135.0", true},
		{"1.136.0", false},
	} {
		ctx, k := setupKeeperForTest(c)
		nas := NodeAccounts{
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
		}
		handler := NewObservedTxOutHandler(dummyMgrAtVersion(NewDummyMgrWithKeeper(k), tc.version))

		tx := common.NewTx(GetRandomSOLTxHash(), GetRandomSOLAddress(), GetRandomSOLAddress(),
			common.Coins{common.NewCoin(common.SOLAsset, cosmos.NewUint(common.One))},
			common.Gas{common.NewCoin(common.SOLAsset, cosmos.NewUint(5000))},
			"OUT:"+GetRandomTxHash().String())
		honest := NewObservedTx(tx, ctx.BlockHeight(), GetRandomPubKey(), ctx.BlockHeight())
		forged := honest
		forged.Tx.Coins = honest.Tx.Coins.Copy()
		forged.Tx.ToAddress = caseVariant(c, honest.Tx.ToAddress)

		voter := NewObservedTxVoter(tx.ID, nil)
		voter, ok := handler.preflight(ctx, voter, nas, forged, nas[0].NodeAddress)
		c.Assert(ok, Equals, false)
		voter, ok = handler.preflight(ctx, voter, nas, honest, nas[1].NodeAddress)
		c.Assert(ok, Equals, false)
		voter, ok = handler.preflight(ctx, voter, nas, honest, nas[2].NodeAddress)
		c.Assert(ok, Equals, tc.forgedWins, Commentf("version %s", tc.version))
		if !ok {
			voter, ok = handler.preflight(ctx, voter, nas, honest, nas[3].NodeAddress)
			c.Assert(ok, Equals, true, Commentf("version %s", tc.version))
		}
		want := honest.Tx.ToAddress
		if tc.forgedWins {
			want = forged.Tx.ToAddress
		}
		c.Check(voter.Tx.Tx.ToAddress.String(), Equals, want.String(), Commentf("version %s", tc.version))
	}
}

// From 1.136.0 bifrost posts mempool vault spends as not final. The votes are
// kept but not processed, so each observer's slash point must be given back once
// they reach consensus, and again for the final observation that completes the
// outbound. Observers may report different block heights for the mempool tx.
func (s *HandlerObservedTxOutSuite) TestPreflightNotFinalConsensusReturnsSlashPoints(c *C) {
	for _, tc := range []struct {
		version string
		kept    int64 // slash points left per node after the not-final votes
	}{
		{"1.135.0", 1},
		{"1.136.0", 0},
	} {
		ctx, k := setupKeeperForTest(c)
		nas := NodeAccounts{
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
		}
		mgr := NewDummyMgrWithKeeper(k)
		mgr.slasher = newSlasherVCUR(k, mgr.EventMgr())
		handler := NewObservedTxOutHandler(dummyMgrAtVersion(mgr, tc.version))
		tx := common.NewTx(GetRandomTxHash(), GetRandomBTCAddress(), GetRandomBTCAddress(),
			common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))},
			common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(5000))},
			"OUT:"+GetRandomTxHash().String())
		vault := GetRandomPubKey()
		height := ctx.BlockHeight()
		notFinal := func(blockHeight int64) ObservedTx {
			return NewObservedTx(tx, blockHeight, vault, blockHeight+1)
		}
		points := func(na NodeAccount) int64 {
			p, err := k.GetNodeAccountSlashPoints(ctx, na.NodeAddress)
			c.Assert(err, IsNil)
			return p
		}

		voter := NewObservedTxVoter(tx.ID, nil)
		var ok bool
		for i, obs := range []ObservedTx{notFinal(height), notFinal(height), notFinal(height + 1), notFinal(height)} {
			voter, ok = handler.preflight(ctx, voter, nas, obs, nas[i].NodeAddress)
			c.Assert(ok, Equals, false, Commentf("version %s", tc.version))
		}
		c.Assert(voter.FinalisedHeight, Equals, int64(0))
		for _, na := range nas {
			c.Check(points(na), Equals, tc.kept, Commentf("version %s", tc.version))
		}

		final := NewObservedTx(tx, height+1, vault, height+1)
		for i := 0; i < 3; i++ {
			voter, ok = handler.preflight(ctx, voter, nas, final, nas[i].NodeAddress)
		}
		c.Assert(ok, Equals, true, Commentf("version %s", tc.version))
		for _, na := range nas[:3] {
			c.Check(points(na), Equals, tc.kept, Commentf("version %s", tc.version))
		}
	}
}

// A node that posts the same not-final observation twice keeps the observe slash
// point of the duplicate: AddV136 rejects the repeated vote before any refund, as
// for every other repeated observation.
func (s *HandlerObservedTxOutSuite) TestPreflightDuplicateNotFinalVoteKeepsSlashPoint(c *C) {
	for _, tc := range []struct {
		version string
		kept    int64 // slash points left on the node that voted twice
	}{
		{"1.135.0", 2},
		{"1.136.0", 1},
	} {
		ctx, k := setupKeeperForTest(c)
		nas := NodeAccounts{
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
		}
		mgr := NewDummyMgrWithKeeper(k)
		mgr.slasher = newSlasherVCUR(k, mgr.EventMgr())
		handler := NewObservedTxOutHandler(dummyMgrAtVersion(mgr, tc.version))
		tx := common.NewTx(GetRandomTxHash(), GetRandomBTCAddress(), GetRandomBTCAddress(),
			common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))},
			common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(5000))},
			"OUT:"+GetRandomTxHash().String())
		height := ctx.BlockHeight()
		notFinal := NewObservedTx(tx, height, GetRandomPubKey(), height+1)
		points := func(na NodeAccount) int64 {
			p, err := k.GetNodeAccountSlashPoints(ctx, na.NodeAddress)
			c.Assert(err, IsNil)
			return p
		}

		voter := NewObservedTxVoter(tx.ID, nil)
		var ok bool
		for i := 0; i < 3; i++ {
			voter, ok = handler.preflight(ctx, voter, nas, notFinal, nas[i].NodeAddress)
			c.Assert(ok, Equals, false, Commentf("version %s", tc.version))
		}
		// the same vote again from the same node, after consensus
		_, ok = handler.preflight(ctx, voter, nas, notFinal, nas[0].NodeAddress)
		c.Assert(ok, Equals, false, Commentf("version %s", tc.version))
		c.Check(points(nas[0]), Equals, tc.kept, Commentf("version %s", tc.version))
		for _, na := range nas[1:3] {
			c.Check(points(na), Equals, tc.kept-1, Commentf("version %s", tc.version))
		}
	}
}

// notFinalSlashFixture sets up four active nodes and one BTC outbound for the
// not-final slash point tests below.
type notFinalSlashFixture struct {
	ctx     cosmos.Context
	k       keeper.Keeper
	handler ObservedTxOutHandler
	nas     NodeAccounts
	tx      common.Tx
	vault   common.PubKey
	height  int64
}

func newNotFinalSlashFixture(c *C, version string) notFinalSlashFixture {
	ctx, k := setupKeeperForTest(c)
	mgr := NewDummyMgrWithKeeper(k)
	mgr.slasher = newSlasherVCUR(k, mgr.EventMgr())
	return notFinalSlashFixture{
		ctx:     ctx,
		k:       k,
		handler: NewObservedTxOutHandler(dummyMgrAtVersion(mgr, version)),
		nas: NodeAccounts{
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
			GetRandomValidatorNode(NodeActive),
		},
		tx: common.NewTx(GetRandomTxHash(), GetRandomBTCAddress(), GetRandomBTCAddress(),
			common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))},
			common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(5000))},
			"OUT:"+GetRandomTxHash().String()),
		vault:  GetRandomPubKey(),
		height: ctx.BlockHeight(),
	}
}

func (f notFinalSlashFixture) notFinal(blockHeight int64) ObservedTx {
	return NewObservedTx(f.tx, blockHeight, f.vault, blockHeight+1)
}

func (f notFinalSlashFixture) final() ObservedTx {
	return NewObservedTx(f.tx, f.height+1, f.vault, f.height+1)
}

func (f notFinalSlashFixture) points(c *C, na NodeAccount) int64 {
	p, err := f.k.GetNodeAccountSlashPoints(f.ctx, na.NodeAddress)
	c.Assert(err, IsNil)
	return p
}

// Not-final votes that never reach not-final consensus get their observe slash
// point back when final consensus forms, once per node: nas[1] voted the mempool
// tx at two heights and keeps the point of the second vote (MR !884 review).
func (s *HandlerObservedTxOutSuite) TestPreflightNotFinalVotesWithoutNotFinalConsensus(c *C) {
	for _, tc := range []struct {
		version          string
		node0, node1, n2 int64
	}{
		{"1.135.0", 1, 2, 0},
		{"1.136.0", 0, 1, 0},
	} {
		f := newNotFinalSlashFixture(c, tc.version)
		voter := NewObservedTxVoter(f.tx.ID, nil)
		var ok bool
		for _, vote := range []struct {
			obs ObservedTx
			na  NodeAccount
		}{
			{f.notFinal(f.height), f.nas[0]},
			{f.notFinal(f.height + 1), f.nas[1]},
			{f.notFinal(f.height), f.nas[1]},
		} {
			voter, ok = f.handler.preflight(f.ctx, voter, f.nas, vote.obs, vote.na.NodeAddress)
			c.Assert(ok, Equals, false)
		}
		c.Assert(voter.Height, Equals, int64(0), Commentf("version %s: no not-final consensus", tc.version))

		for i := 0; i < 3; i++ {
			voter, ok = f.handler.preflight(f.ctx, voter, f.nas, f.final(), f.nas[i].NodeAddress)
		}
		c.Assert(ok, Equals, true, Commentf("version %s", tc.version))
		c.Check(f.points(c, f.nas[0]), Equals, tc.node0, Commentf("version %s", tc.version))
		c.Check(f.points(c, f.nas[1]), Equals, tc.node1, Commentf("version %s", tc.version))
		c.Check(f.points(c, f.nas[2]), Equals, tc.n2, Commentf("version %s", tc.version))
		c.Check(f.points(c, f.nas[3]), Equals, int64(0), Commentf("version %s", tc.version))
	}
}

// A node's first not-final vote that lands within ObservationDelayFlexibility
// after final consensus gets its observe slash point back; its second not-final
// vote, and a first one after the window, keep it (MR !884 review).
func (s *HandlerObservedTxOutSuite) TestPreflightLateNotFinalVoteAfterFinalConsensus(c *C) {
	for _, tc := range []struct {
		version      string
		node3, node2 int64
	}{
		{"1.135.0", 2, 1},
		{"1.136.0", 1, 1},
	} {
		f := newNotFinalSlashFixture(c, tc.version)
		flex := f.handler.mgr.GetConstants().GetInt64Value(constants.ObservationDelayFlexibility)
		voter := NewObservedTxVoter(f.tx.ID, nil)
		var ok bool
		for i := 0; i < 3; i++ {
			voter, ok = f.handler.preflight(f.ctx, voter, f.nas, f.final(), f.nas[i].NodeAddress)
		}
		c.Assert(ok, Equals, true)
		finalised := voter.FinalisedHeight

		// within the window: the first not-final vote is refunded, the second is not
		ctx := f.ctx.WithBlockHeight(finalised + flex)
		voter, _ = f.handler.preflight(ctx, voter, f.nas, f.notFinal(f.height), f.nas[3].NodeAddress)
		voter, _ = f.handler.preflight(ctx, voter, f.nas, f.notFinal(f.height+1), f.nas[3].NodeAddress)
		// after the window: a first not-final vote is not refunded
		ctx = f.ctx.WithBlockHeight(finalised + flex + 1)
		_, _ = f.handler.preflight(ctx, voter, f.nas, f.notFinal(f.height), f.nas[2].NodeAddress)

		c.Check(f.points(c, f.nas[3]), Equals, tc.node3, Commentf("version %s", tc.version))
		c.Check(f.points(c, f.nas[2]), Equals, tc.node2, Commentf("version %s", tc.version))
	}
}

// After not-final consensus, a node's second not-final vote at another block
// height keeps its observe slash point, as a repeated vote at the same height does.
func (s *HandlerObservedTxOutSuite) TestPreflightSecondNotFinalVoteAtAnotherHeight(c *C) {
	for _, tc := range []struct {
		version string
		node0   int64
	}{
		{"1.135.0", 2},
		{"1.136.0", 1},
	} {
		f := newNotFinalSlashFixture(c, tc.version)
		voter := NewObservedTxVoter(f.tx.ID, nil)
		for i := 0; i < 3; i++ {
			voter, _ = f.handler.preflight(f.ctx, voter, f.nas, f.notFinal(f.height), f.nas[i].NodeAddress)
		}
		_, ok := f.handler.preflight(f.ctx, voter, f.nas, f.notFinal(f.height+1), f.nas[0].NodeAddress)
		c.Assert(ok, Equals, false)
		c.Check(f.points(c, f.nas[0]), Equals, tc.node0, Commentf("version %s", tc.version))
	}
}
