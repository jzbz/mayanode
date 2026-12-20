package mayachain

import (
	"fmt"
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	keeperv1 "gitlab.com/mayachain/mayanode/x/mayachain/keeper/v1"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type HelperSuite struct{}

var _ = Suite(&HelperSuite{})

type TestRefundBondKeeper struct {
	keeper.KVStoreDummy
	ygg      Vault
	pool     Pool
	failPool bool
	na       NodeAccount
	naBond   cosmos.Uint
	bp       BondProviders
	lp       LiquidityProvider
	polLP    LiquidityProvider
	vaults   Vaults
	modules  map[string]int64
	consts   constants.ConstantValues
}

type TestHelpersKeeper struct {
	keeper.KVStoreDummy
	nas types.NodeAccounts
}

func (k *TestRefundBondKeeper) GetConfigInt64(ctx cosmos.Context, key constants.ConstantName) int64 {
	return k.consts.GetInt64Value(key)
}

func (k *TestRefundBondKeeper) GetAsgardVaultsByStatus(_ cosmos.Context, _ VaultStatus) (Vaults, error) {
	return k.vaults, nil
}

func (k *TestRefundBondKeeper) VaultExists(_ cosmos.Context, pk common.PubKey) bool {
	return true
}

func (k *TestRefundBondKeeper) GetVault(_ cosmos.Context, pk common.PubKey) (Vault, error) {
	if k.ygg.PubKey.Equals(pk) {
		return k.ygg, nil
	}
	return Vault{}, errKaboom
}

func (k *TestRefundBondKeeper) GetLeastSecure(ctx cosmos.Context, vaults Vaults, signingTransPeriod int64) Vault {
	return vaults[0]
}

func (k *TestRefundBondKeeper) GetPool(_ cosmos.Context, asset common.Asset) (Pool, error) {
	if k.pool.Asset.Equals(asset) && !k.failPool {
		return k.pool, nil
	}
	return NewPool(), errKaboom
}

func (k *TestRefundBondKeeper) SetNodeAccount(_ cosmos.Context, na NodeAccount) error {
	k.na = na
	return nil
}

func (k *TestRefundBondKeeper) SetPool(_ cosmos.Context, p Pool) error {
	if k.pool.Asset.Equals(p.Asset) {
		k.pool = p
		return nil
	}
	return errKaboom
}

func (k *TestRefundBondKeeper) DeleteVault(_ cosmos.Context, key common.PubKey) error {
	if k.ygg.PubKey.Equals(key) {
		k.ygg = NewVault(1, InactiveVault, AsgardVault, GetRandomPubKey(), common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	}
	return nil
}

func (k *TestRefundBondKeeper) SetVault(ctx cosmos.Context, vault Vault) error {
	if k.ygg.PubKey.Equals(vault.PubKey) {
		k.ygg = vault
	}
	return nil
}

func (k *TestRefundBondKeeper) SetBondProviders(ctx cosmos.Context, bp BondProviders) error {
	k.bp = bp
	return nil
}

func (k *TestRefundBondKeeper) GetBondProviders(ctx cosmos.Context, add cosmos.AccAddress) (BondProviders, error) {
	return k.bp, nil
}

func (k *TestRefundBondKeeper) SendFromModuleToModule(_ cosmos.Context, from, to string, coins common.Coins) error {
	k.modules[from] -= int64(coins[0].Amount.Uint64())
	k.modules[to] += int64(coins[0].Amount.Uint64())
	return nil
}

func (k *TestRefundBondKeeper) CalcNodeLiquidityBond(_ cosmos.Context, na NodeAccount) (cosmos.Uint, error) {
	return k.naBond, nil
}

func (k *TestHelpersKeeper) CalcNodeLiquidityBond(_ cosmos.Context, na NodeAccount) (cosmos.Uint, error) {
	for _, nodeAccount := range k.nas {
		if nodeAccount.BondAddress.Equals(na.BondAddress) {
			return nodeAccount.Bond, nil
		}
	}
	return cosmos.ZeroUint(), nil
}

func (k *TestRefundBondKeeper) CalcLPLiquidityBond(_ cosmos.Context, bondAddr common.Address, nodeAddr cosmos.AccAddress) (cosmos.Uint, error) {
	var lp LiquidityProvider
	switch bondAddr.String() {
	case k.lp.CacaoAddress.String():
		lp = k.lp
	case bondAddr.String():
		lp = k.polLP
	default:
		lp = k.lp
	}
	baseValue := common.GetSafeShare(lp.Units, k.pool.LPUnits, k.pool.BalanceCacao)
	baseValue = baseValue.Add(k.pool.AssetValueInRune(common.GetSafeShare(lp.Units, k.pool.LPUnits, k.pool.BalanceAsset)))
	return baseValue, nil
}

func (k *TestRefundBondKeeper) SetLiquidityProvider(_ cosmos.Context, lp LiquidityProvider) {
	k.lp = lp
}

func (k *TestRefundBondKeeper) SetLiquidityProviders(_ cosmos.Context, lps LiquidityProviders) {
	for _, lp := range lps {
		switch lp.CacaoAddress.String() {
		case k.lp.CacaoAddress.String():
			k.lp = lp
		case k.polLP.CacaoAddress.String():
			k.polLP = lp
		default:
			k.lp = lp
		}
	}
}

func (k *TestRefundBondKeeper) GetLiquidityProvider(_ cosmos.Context, asset common.Asset, addr common.Address) (LiquidityProvider, error) {
	switch addr.String() {
	case k.lp.CacaoAddress.String():
		return k.lp, nil
	case k.polLP.CacaoAddress.String():
		return k.polLP, nil
	default:
		return k.lp, nil
	}
}

func (k *TestRefundBondKeeper) GetLiquidityProviderByAssets(_ cosmos.Context, assets common.Assets, addr common.Address) (LiquidityProviders, error) {
	return LiquidityProviders{k.lp}, nil
}

func (k *TestRefundBondKeeper) GetModuleAddress(module string) (common.Address, error) {
	return k.polLP.CacaoAddress, nil
}

func (s *HelperSuite) TestSubsidizePoolWithSlashBond(c *C) {
	ctx, mgr := setupManagerForTest(c)
	na := GetRandomValidatorNode(NodeActive)
	bp := NewBondProviders(na.NodeAddress)
	acc, err := na.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true
	c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	ygg := GetRandomVault()
	c.Assert(subsidizePoolsWithSlashBond(ctx, ygg.Coins, ygg, cosmos.NewUint(100*common.One), cosmos.ZeroUint(), mgr), IsNil)
	poolBNB := NewPool()
	poolBNB.Asset = common.BNBAsset
	poolBNB.BalanceCacao = cosmos.NewUint(100 * common.One)
	poolBNB.BalanceAsset = cosmos.NewUint(100 * common.One)
	poolBNB.LPUnits = cosmos.NewUint(100 * common.One)
	poolBNB.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, poolBNB), IsNil)

	poolTCAN := NewPool()
	tCanAsset, err := common.NewAsset("BNB.TCAN-014")
	c.Assert(err, IsNil)
	poolTCAN.Asset = tCanAsset
	poolTCAN.BalanceCacao = cosmos.NewUint(200 * common.One)
	poolTCAN.BalanceAsset = cosmos.NewUint(200 * common.One)
	poolTCAN.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, poolTCAN), IsNil)

	poolBTC := NewPool()
	poolBTC.Asset = common.BTCAsset
	poolBTC.BalanceAsset = cosmos.NewUint(300 * common.One)
	poolBTC.BalanceCacao = cosmos.NewUint(300 * common.One)
	poolBTC.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, poolBTC), IsNil)
	ygg.Type = YggdrasilVault
	ygg.Coins = common.Coins{
		common.NewCoin(common.BNBAsset, cosmos.NewUint(1*common.One)),            // 1
		common.NewCoin(tCanAsset, cosmos.NewUint(common.One).QuoUint64(2)),       // 0.5 TCAN
		common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One).QuoUint64(4)), // 0.25 BTC
	}
	totalRuneStolen, err := getTotalYggValueInRune(ctx, mgr.Keeper(), ygg)
	c.Assert(err, IsNil)

	slashAmt := totalRuneStolen.MulUint64(3).QuoUint64(2)
	fmt.Println(slashAmt.Uint64())
	// add slash to pol
	polAddress, err := mgr.Keeper().GetModuleAddress(ReserveName)
	c.Assert(err, IsNil)
	polLP, err := mgr.Keeper().GetLiquidityProvider(ctx, common.BNBAsset, polAddress)
	c.Assert(err, IsNil)
	polLP.Units = polLP.Units.Add(slashAmt)
	mgr.Keeper().SetLiquidityProvider(ctx, polLP)
	mgr.Keeper().SetMimir(ctx, "POL-BNB-BNB", 1)

	asgard := GetRandomVault()
	asgard.Membership = append(asgard.Membership, na.PubKeySet.Secp256k1.String())
	c.Assert(mgr.Keeper().SetVault(ctx, asgard), IsNil)

	asgardBeforeSlash := mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName)
	reserveBeforeSlash := mgr.Keeper().GetRuneBalanceOfModule(ctx, ReserveName)
	poolsBeforeSlash := poolBNB.BalanceCacao.Add(poolTCAN.BalanceCacao).Add(poolBTC.BalanceCacao)

	c.Assert(subsidizePoolsWithSlashBond(ctx, ygg.Coins, ygg, totalRuneStolen, slashAmt, mgr), IsNil)

	bnbStolen := ygg.GetCoin(common.BNBAsset).Amount
	// we're really only adding 1/2 of the stolen BNB to the BNB pool, the other half is withdrawn
	amountBNBForBNBPool := poolBNB.AssetValueInRune(bnbStolen).QuoUint64(2)
	runeBNB := poolBNB.BalanceCacao.Add(amountBNBForBNBPool).SubUint64(353808)
	bnbPoolAsset := poolBNB.BalanceAsset.Sub(cosmos.NewUint(common.One))
	poolBNB, err = mgr.Keeper().GetPool(ctx, common.BNBAsset)
	c.Assert(err, IsNil)
	c.Assert(poolBNB.BalanceCacao.Equal(runeBNB), Equals, true, Commentf("expected %d, got %d", runeBNB.Uint64(), poolBNB.BalanceCacao.Uint64()))
	c.Assert(poolBNB.BalanceAsset.Equal(bnbPoolAsset), Equals, true)

	amountRuneForTCANPool := poolTCAN.AssetValueInRune(ygg.GetCoin(tCanAsset).Amount)
	runeTCAN := poolTCAN.BalanceCacao.Add(amountRuneForTCANPool)
	tcanPoolAsset := poolTCAN.BalanceAsset.Sub(cosmos.NewUint(common.One).QuoUint64(2))
	poolTCAN, err = mgr.Keeper().GetPool(ctx, tCanAsset)
	c.Assert(err, IsNil)
	c.Assert(poolTCAN.BalanceCacao.Equal(runeTCAN), Equals, true)
	c.Assert(poolTCAN.BalanceAsset.Equal(tcanPoolAsset), Equals, true)

	amountRuneForBTCPool := poolBTC.AssetValueInRune(ygg.GetCoin(common.BTCAsset).Amount)
	runeBTC := poolBTC.BalanceCacao.Add(amountRuneForBTCPool)
	btcPoolAsset := poolBTC.BalanceAsset.Sub(ygg.GetCoin(common.BTCAsset).Amount)
	poolBTC, err = mgr.Keeper().GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Assert(poolBTC.BalanceCacao.Equal(runeBTC), Equals, true, Commentf("expected %d, got %d", runeBTC.Uint64(), poolBTC.BalanceCacao.Uint64()))
	c.Assert(poolBTC.BalanceAsset.Equal(btcPoolAsset), Equals, true, Commentf("expected %d, got %d", btcPoolAsset.Uint64(), poolBTC.BalanceAsset.Uint64()))

	asgardAfterSlash := mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName)
	reserveAfterSlash := mgr.Keeper().GetRuneBalanceOfModule(ctx, ReserveName)
	poolsAfterSlash := runeBNB.Add(runeTCAN).Add(runeBTC)

	// subsidized BASE should move from reserve to asgard
	// FIXME
	c.Assert(poolsAfterSlash.Sub(poolsBeforeSlash).SubUint64(1).Uint64(), Equals, asgardAfterSlash.Sub(asgardBeforeSlash).Uint64(), Commentf("expected %d, got %d", poolsAfterSlash.Sub(poolsBeforeSlash).Uint64(), asgardAfterSlash.Sub(asgardBeforeSlash).Uint64()))
	c.Assert(asgardAfterSlash.Sub(asgardBeforeSlash).Uint64(), Equals, reserveBeforeSlash.Sub(reserveAfterSlash).Uint64(), Commentf("expected %d, got %d", asgardAfterSlash.Sub(asgardBeforeSlash).Uint64(), reserveBeforeSlash.Sub(reserveAfterSlash).Uint64()))

	ygg1 := GetRandomVault()
	ygg1.Type = YggdrasilVault
	ygg1.Coins = common.Coins{
		common.NewCoin(tCanAsset, cosmos.NewUint(common.One*2)),       // 2 TCAN
		common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One*4)), // 4 BTC
	}
	totalRuneStolen, err = getTotalYggValueInRune(ctx, mgr.Keeper(), ygg1)
	c.Assert(err, IsNil)
	slashAmt = cosmos.NewUint(100 * common.One)
	c.Assert(subsidizePoolsWithSlashBond(ctx, ygg1.Coins, ygg1, totalRuneStolen, slashAmt, mgr), IsNil)

	amountRuneForTCANPool = poolTCAN.AssetValueInRune(ygg1.GetCoin(tCanAsset).Amount)
	runeTCAN = poolTCAN.BalanceCacao.Add(amountRuneForTCANPool)
	poolTCAN, err = mgr.Keeper().GetPool(ctx, tCanAsset)
	c.Assert(err, IsNil)
	c.Assert(poolTCAN.BalanceCacao.Equal(runeTCAN), Equals, true)

	amountRuneForBTCPool = poolBTC.AssetValueInRune(ygg1.GetCoin(common.BTCAsset).Amount)
	runeBTC = poolBTC.BalanceCacao.Add(amountRuneForBTCPool)
	poolBTC, err = mgr.Keeper().GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Assert(poolBTC.BalanceCacao.Equal(runeBTC), Equals, true)

	ygg2 := GetRandomVault()
	ygg2.Type = YggdrasilVault
	ygg2.Coins = common.Coins{
		common.NewCoin(tCanAsset, cosmos.NewUint(0)),
	}
	totalRuneStolen, err = getTotalYggValueInRune(ctx, mgr.Keeper(), ygg2)
	c.Assert(err, IsNil)
	c.Assert(subsidizePoolsWithSlashBond(ctx, ygg2.Coins, ygg2, totalRuneStolen, slashAmt, mgr), IsNil)

	// Skip subsidy if rune value of coin is 0 - can happen with an old, empty pool
	poolETH := NewPool()
	poolETH.Asset = common.ETHAsset
	poolETH.BalanceAsset = cosmos.ZeroUint()
	poolETH.BalanceCacao = cosmos.NewUint(300 * common.One)
	poolETH.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, poolETH), IsNil)

	ygg3 := GetRandomVault()
	ygg3.Type = YggdrasilVault
	ygg3.Coins = common.Coins{
		common.NewCoin(common.ETHAsset, cosmos.NewUint(100)),
	}

	c.Assert(subsidizePoolsWithSlashBond(ctx, ygg3.Coins, ygg3, totalRuneStolen, slashAmt, mgr), IsNil)
	poolETH, err = mgr.Keeper().GetPool(ctx, common.ETHAsset)
	c.Assert(err, IsNil)
	c.Assert(poolETH.BalanceCacao.Equal(cosmos.NewUint(300*common.One)), Equals, true)
}

// TestSubsidizePoolWithSlashBondZeroCacaoPool covers a real theft (bond was slashed)
// into a zero-CACAO / positive-asset pool: AssetValueInRune (and thus totalBaseStolen)
// is zero, so there is no CACAO to subsidise — but the stolen asset still left the
// vault, so the pool's asset side must still be debited or the pool overstates
// reserves the vaults no longer back.
func (s *HelperSuite) TestSubsidizePoolWithSlashBondZeroCacaoPool(c *C) {
	ctx, mgr := setupManagerForTest(c)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, GetRandomValidatorNode(NodeActive)), IsNil)

	pool := NewPool()
	pool.Asset = common.BTCAsset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.ZeroUint()
	pool.LPUnits = cosmos.NewUint(100 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	ygg := GetRandomVault()
	ygg.Type = YggdrasilVault
	stolen := cosmos.NewUint(10 * common.One)
	ygg.Coins = common.Coins{common.NewCoin(common.BTCAsset, stolen)}

	// RUNE value of the theft is zero for a zero-CACAO pool; bond WAS slashed.
	totalBaseStolen := pool.AssetValueInRune(stolen)
	c.Assert(totalBaseStolen.IsZero(), Equals, true)
	slashAmt := cosmos.NewUint(100 * common.One)

	reserveBefore := mgr.Keeper().GetRuneBalanceOfModule(ctx, ReserveName)
	c.Assert(subsidizePoolsWithSlashBond(ctx, ygg.Coins, ygg, totalBaseStolen, slashAmt, mgr), IsNil)

	after, err := mgr.Keeper().GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	// Asset side debited by the stolen amount; no CACAO subsidy, no Reserve movement.
	c.Check(after.BalanceAsset.Equal(pool.BalanceAsset.Sub(stolen)), Equals, true,
		Commentf("expected asset %s, got %s", pool.BalanceAsset.Sub(stolen), after.BalanceAsset))
	c.Check(after.BalanceCacao.IsZero(), Equals, true, Commentf("cacao should stay zero, got %s", after.BalanceCacao))
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, ReserveName).Equal(reserveBefore), Equals, true)
}

// TestSubsidizePoolWithSlashBondNoBondUncompensatedDebit pins the zero-slash
// semantics (MR !835 review): slashedAmount == 0 with real stolen value still
// reconciles the pool — the stolen asset is debited, no CACAO is credited, and
// the pool is suspended for review. Only a zero-slash with nothing of value
// stolen (the gas-only failed-outbound case, already accounted by the
// GasManager) skips reconciliation entirely.
func (s *HelperSuite) TestSubsidizePoolWithSlashBondNoBondUncompensatedDebit(c *C) {
	ctx, mgr := setupManagerForTest(c)

	pool := NewPool()
	pool.Asset = common.BTCAsset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	pool.LPUnits = cosmos.NewUint(100 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	ygg := GetRandomVault()
	ygg.Type = YggdrasilVault
	stolen := cosmos.NewUint(10 * common.One)
	ygg.Coins = common.Coins{common.NewCoin(common.BTCAsset, stolen)}
	totalBaseStolen := pool.AssetValueInRune(stolen)
	reserveBefore := mgr.Keeper().GetRuneBalanceOfModule(ctx, ReserveName)

	// slashedAmount == 0 with real stolen value -> uncompensated reconciliation.
	c.Assert(subsidizePoolsWithSlashBond(ctx, ygg.Coins, ygg, totalBaseStolen, cosmos.ZeroUint(), mgr), IsNil)

	after, err := mgr.Keeper().GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(after.BalanceAsset.Equal(pool.BalanceAsset.Sub(stolen)), Equals, true,
		Commentf("stolen asset must be debited even with no bond slashed, got %s", after.BalanceAsset))
	c.Check(after.BalanceCacao.Equal(pool.BalanceCacao), Equals, true,
		Commentf("no CACAO may be credited without a funded subsidy, got %s", after.BalanceCacao))
	c.Check(after.Status, Equals, PoolSuspended)
	c.Check(mgr.Keeper().GetRuneBalanceOfModule(ctx, ReserveName).Equal(reserveBefore), Equals, true,
		Commentf("the Reserve must not pay when no bond was recovered"))

	// Zero-slash with nothing of value stolen: nothing to reconcile, pool untouched.
	pool2 := NewPool()
	pool2.Asset = common.ETHAsset
	pool2.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool2.BalanceCacao = cosmos.NewUint(100 * common.One)
	pool2.LPUnits = cosmos.NewUint(100 * common.One)
	pool2.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool2), IsNil)
	c.Assert(subsidizePoolsWithSlashBond(ctx, ygg.Coins, ygg, cosmos.ZeroUint(), cosmos.ZeroUint(), mgr), IsNil)
	after2, err := mgr.Keeper().GetPool(ctx, common.ETHAsset)
	c.Assert(err, IsNil)
	c.Check(after2.BalanceAsset.Equal(pool2.BalanceAsset), Equals, true)
	c.Check(after2.Status, Equals, PoolAvailable)
}

func (s *HelperSuite) TestPausedLP(c *C) {
	ctx, mgr := setupManagerForTest(c)

	c.Check(isLPPaused_deprecated(ctx, common.BNBChain, mgr), Equals, false)
	c.Check(isLPPaused_deprecated(ctx, common.BTCChain, mgr), Equals, false)

	mgr.Keeper().SetMimir(ctx, "PauseLPBTC", 1)
	c.Check(isLPPaused_deprecated(ctx, common.BTCChain, mgr), Equals, true)

	mgr.Keeper().SetMimir(ctx, "PauseLP", 1)
	c.Check(isLPPaused_deprecated(ctx, common.BNBChain, mgr), Equals, true)
}

func (s *HelperSuite) TestRefundBondError(c *C) {
	ctx, _ := setupKeeperForTest(c)
	// active node should not refund bond
	pk := GetRandomPubKey()
	na := GetRandomValidatorNode(NodeActive)
	na.PubKeySet.Secp256k1 = pk
	na.Reward = cosmos.NewUint(100 * common.One)
	acc, err := na.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(na.NodeAddress)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true
	tx := GetRandomTx()
	tx.FromAddress = GetRandomBaseAddress()
	keeper1 := &TestRefundBondKeeper{
		modules: make(map[string]int64),
		consts:  constants.GetConstantValues(GetCurrentVersion()),
		naBond:  cosmos.NewUint(100 * common.One),
		na:      na,
		bp:      bp,
		lp: LiquidityProvider{
			Asset:        common.BNBAsset,
			CacaoAddress: na.BondAddress,
			AssetAddress: GetRandomBNBAddress(),
			Units:        cosmos.NewUint(100 * common.One),
		},
		pool: types.Pool{
			Asset:        common.BNBAsset,
			BalanceAsset: cosmos.NewUint(100 * common.One),
			BalanceCacao: cosmos.NewUint(100 * common.One),
			LPUnits:      cosmos.NewUint(100 * common.One),
			Status:       PoolAvailable,
		},
	}
	mgr := NewDummyMgrWithKeeper(keeper1)
	c.Assert(refundBond(ctx, tx, na.NodeAddress, common.BNBAsset, cosmos.NewUint(100*common.One), &na, mgr), IsNil)
	c.Assert(refundBond(ctx, tx, na.NodeAddress, common.BNBAsset, cosmos.ZeroUint(), &na, mgr), IsNil)
	c.Assert(refundBond(ctx, tx, na.NodeAddress, common.EmptyAsset, cosmos.ZeroUint(), &na, mgr), IsNil)

	// fail to get vault should return an error
	na.UpdateStatus(NodeStandby, ctx.BlockHeight())
	keeper1.na = na
	mgr.K = keeper1
	c.Assert(refundBond(ctx, tx, na.NodeAddress, common.EmptyAsset, cosmos.ZeroUint(), &na, mgr), NotNil)

	// if the vault is not a yggdrasil pool , it should return an error
	ygg := NewVault(ctx.BlockHeight(), ActiveVault, AsgardVault, pk, common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	ygg.Coins = common.Coins{}
	keeper1.ygg = ygg
	mgr.K = keeper1
	c.Assert(refundBond(ctx, tx, na.NodeAddress, common.EmptyAsset, cosmos.ZeroUint(), &na, mgr), NotNil)

	// fail to get pool should fail
	ygg = NewVault(ctx.BlockHeight(), ActiveVault, YggdrasilVault, pk, common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	ygg.Coins = common.Coins{
		common.NewCoin(common.BaseAsset(), cosmos.NewUint(27*common.One)),
		common.NewCoin(common.BNBAsset, cosmos.NewUint(27*common.One)),
	}
	keeper1.ygg = ygg
	mgr.K = keeper1
	mgr.slasher = BlankSlasherManager{}
	keeper1.failPool = true
	c.Assert(refundBond(ctx, tx, na.NodeAddress, common.BNBAsset, cosmos.NewUint(100*common.One), &na, mgr), NotNil)

	// when ygg asset in RUNE is more then bond , thorchain should slash the node account with all their bond
	keeper1.failPool = false
	keeper1.pool.BalanceCacao = cosmos.NewUint(10 * common.One)
	keeper1.pool.BalanceAsset = cosmos.NewUint(10 * common.One)
	mgr.K = keeper1
	c.Assert(refundBond(ctx, tx, na.NodeAddress, common.BNBAsset, cosmos.NewUint(100*common.One), &na, mgr), IsNil)
	// make sure no tx has been generated for refund
	items, err := mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Check(items, HasLen, 0)

	// return error when asset is empty but units is not zero
	c.Assert(refundBond(ctx, tx, na.NodeAddress, common.EmptyAsset, cosmos.NewUint(1), &na, mgr), NotNil)
	// make sure no tx has been generated for refund
	items, err = mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Check(items, HasLen, 0)
}

func (s *HelperSuite) TestRefundBondHappyPath(c *C) {
	ctx, mgr := setupManagerForTest(c)
	na := GetRandomValidatorNode(NodeActive)
	na.Reward = cosmos.NewUint(12098 * common.One)
	naBond := cosmos.NewUint(23376 * common.One)
	// setup active node
	na = GetRandomValidatorNode(NodeActive)
	acc, err := na.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(na.NodeAddress)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)
	SetupLiquidityBondForTest(c, ctx, mgr.Keeper(), common.ETHAsset, na.BondAddress, na, naBond)

	// setup asgard vault needed for nativeTxOut
	asgard := NewVault(ctx.BlockHeight(), ActiveVault, AsgardVault, na.PubKeySet.Secp256k1, common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	c.Assert(mgr.Keeper().SetVault(ctx, asgard), IsNil)

	// setup to slash standby node
	reward := cosmos.NewUint(12098 * common.One)
	standByNode := GetRandomValidatorNode(NodeStandby)
	standByNode.Reward = reward
	FundModule(c, ctx, mgr.Keeper(), BondName, reward.Uint64())
	acc, err = standByNode.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp = NewBondProviders(standByNode.NodeAddress)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, standByNode), IsNil)
	c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)
	SetupLiquidityBondForTest(c, ctx, mgr.Keeper(), common.BTCAsset, standByNode.BondAddress, standByNode, naBond)

	ygg := NewVault(ctx.BlockHeight(), ActiveVault, YggdrasilVault, standByNode.PubKeySet.Secp256k1, common.Chains{common.BNBChain}.Strings(), []ChainContract{})

	ygg.Coins = common.Coins{
		common.NewCoin(common.BNBAsset, cosmos.NewUint(55*common.One)),
	}
	c.Assert(mgr.Keeper().SetVault(ctx, ygg), IsNil)

	// setup bnb pool
	poolUnits := cosmos.NewUint(23789 * common.One)
	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceCacao = poolUnits
	pool.BalanceAsset = cosmos.NewUint(167 * common.One)
	pool.LPUnits = poolUnits
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	mgr.slasher, err = GetSlasher(mgr.currentVersion, mgr.Keeper(), mgr.eventMgr)
	c.Assert(err, IsNil)
	tx := GetRandomTx()
	tx.FromAddress, _ = common.NewAddress(standByNode.BondAddress.String(), GetCurrentVersion())
	c.Assert(err, IsNil)
	err = refundBond(ctx, tx, standByNode.NodeAddress, common.BNBAsset, poolUnits, &standByNode, mgr)
	c.Assert(err, IsNil)
	items, err := mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 0)

	slashedLPUnits := cosmos.NewUint(587602544910)
	polAddress, err := mgr.Keeper().GetModuleAddress(ReserveName)
	c.Assert(err, IsNil)
	polLP, err := mgr.Keeper().GetLiquidityProvider(ctx, common.BTCAsset, polAddress)
	c.Assert(err, IsNil)
	c.Assert(slashedLPUnits.Uint64(), Equals, polLP.Units.Uint64(), Commentf("expected %d, got %d", slashedLPUnits.Uint64(), polLP.Units.Uint64()))
	// we have pool units equal rune balance we can avoid calculating slash to units
	lp, err := mgr.Keeper().GetLiquidityProvider(ctx, common.BTCAsset, standByNode.BondAddress)
	c.Assert(err, IsNil)
	expectedUnits := naBond.Sub(slashedLPUnits)
	c.Assert(lp.Units.Uint64(), Equals, expectedUnits.Uint64(), Commentf("expected %d, got %d", expectedUnits, lp.Units.Uint64()))
}

func (s *HelperSuite) TestRefundBondDisableRequestToLeaveNode(c *C) {
	ctx, mgr := setupManagerForTest(c)
	naBond := cosmos.NewUint(23376 * common.One)
	// setup active node
	na := GetRandomValidatorNode(NodeActive)
	acc, err := na.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(na.NodeAddress)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)
	SetupLiquidityBondForTest(c, ctx, mgr.Keeper(), common.ETHAsset, na.BondAddress, na, naBond)

	// setup asgard vault needed for nativeTxOut
	asgard := NewVault(ctx.BlockHeight(), ActiveVault, AsgardVault, na.PubKeySet.Secp256k1, common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	c.Assert(mgr.Keeper().SetVault(ctx, asgard), IsNil)

	// setup to slash standby node
	reward := cosmos.NewUint(12098 * common.One)
	standByNode := GetRandomValidatorNode(NodeStandby)
	standByNode.Reward = reward
	standByNode.RequestedToLeave = true
	FundModule(c, ctx, mgr.Keeper(), BondName, reward.Uint64())
	acc, err = standByNode.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp = NewBondProviders(standByNode.NodeAddress)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, standByNode), IsNil)
	c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)
	SetupLiquidityBondForTest(c, ctx, mgr.Keeper(), common.BTCAsset, standByNode.BondAddress, standByNode, naBond)

	ygg := NewVault(ctx.BlockHeight(), ActiveVault, YggdrasilVault, standByNode.PubKeySet.Secp256k1, common.Chains{common.BNBChain}.Strings(), []ChainContract{})

	ygg.Coins = common.Coins{
		common.NewCoin(common.BNBAsset, cosmos.NewUint(55*common.One)),
	}
	c.Assert(mgr.Keeper().SetVault(ctx, ygg), IsNil)

	// setup bnb pool
	poolUnits := cosmos.NewUint(23789 * common.One)
	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceCacao = poolUnits
	pool.BalanceAsset = cosmos.NewUint(167 * common.One)
	pool.LPUnits = poolUnits
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	mgr.slasher, err = GetSlasher(mgr.currentVersion, mgr.Keeper(), mgr.eventMgr)
	c.Assert(err, IsNil)
	tx := GetRandomTx()
	tx.FromAddress, _ = common.NewAddress(standByNode.BondAddress.String(), GetCurrentVersion())
	c.Assert(err, IsNil)
	err = refundBond(ctx, tx, standByNode.NodeAddress, common.BTCAsset, naBond, &standByNode, mgr)
	c.Assert(err, IsNil)
	items, err := mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 0)

	slashedLPUnits := cosmos.NewUint(587602544910)
	polAddress, err := mgr.Keeper().GetModuleAddress(ReserveName)
	c.Assert(err, IsNil)
	polLP, err := mgr.Keeper().GetLiquidityProvider(ctx, common.BTCAsset, polAddress)
	c.Assert(err, IsNil)
	c.Assert(polLP.Units.Uint64(), Equals, slashedLPUnits.Uint64(), Commentf("expected %d, got %d", slashedLPUnits.Uint64(), polLP.Units.Uint64()))
	// we have pool units equal rune balance we can avoid calculating slash to units
	lp, err := mgr.Keeper().GetLiquidityProvider(ctx, common.BTCAsset, standByNode.BondAddress)
	c.Assert(err, IsNil)
	expectedUnits := naBond.Sub(slashedLPUnits)
	c.Assert(lp.Units.Uint64(), Equals, expectedUnits.Uint64(), Commentf("expected %d, got %d", expectedUnits, lp.Units.Uint64()))

	// check node account is disabled
	standByNode, err = mgr.Keeper().GetNodeAccount(ctx, standByNode.NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(standByNode.Status, Equals, NodeDisabled)
}

func (s *HelperSuite) TestDollarsPerRune(c *C) {
	ctx, k := setupKeeperForTest(c)
	mgr := NewDummyMgrWithKeeper(k)
	pool := NewPool()
	pool.Asset = common.USDCAsset
	pool.Status = PoolAvailable
	pool.BalanceCacao = cosmos.NewUint(8551507810366700)
	pool.BalanceAsset = cosmos.NewUint(709802235538353)
	c.Assert(k.SetPool(ctx, pool), IsNil)

	runeUSDPrice := telem(mgr.Keeper().RunePerDollar(ctx))
	c.Assert(runeUSDPrice, Equals, float32(0.12047733))
}

func (s *HelperSuite) TestTelem(c *C) {
	value := cosmos.NewUint(12047733)
	c.Assert(value.Uint64(), Equals, uint64(12047733))
	c.Assert(telem(value), Equals, float32(0.12047733))
}

type addGasFeesKeeperHelper struct {
	keeper.Keeper
	errGetNetwork bool
	errSetNetwork bool
	errGetPool    bool
	errSetPool    bool
}

func newAddGasFeesKeeperHelper(keeper keeper.Keeper) *addGasFeesKeeperHelper {
	return &addGasFeesKeeperHelper{
		Keeper: keeper,
	}
}

func (h *addGasFeesKeeperHelper) GetNetwork(ctx cosmos.Context) (Network, error) {
	if h.errGetNetwork {
		return Network{}, errKaboom
	}
	return h.Keeper.GetNetwork(ctx)
}

func (h *addGasFeesKeeperHelper) SetNetwork(ctx cosmos.Context, data Network) error {
	if h.errSetNetwork {
		return errKaboom
	}
	return h.Keeper.SetNetwork(ctx, data)
}

func (h *addGasFeesKeeperHelper) SetPool(ctx cosmos.Context, pool Pool) error {
	if h.errSetPool {
		return errKaboom
	}
	return h.Keeper.SetPool(ctx, pool)
}

func (h *addGasFeesKeeperHelper) GetPool(ctx cosmos.Context, asset common.Asset) (Pool, error) {
	if h.errGetPool {
		return Pool{}, errKaboom
	}
	return h.Keeper.GetPool(ctx, asset)
}

type addGasFeeTestHelper struct {
	ctx cosmos.Context
	na  NodeAccount
	mgr Manager
}

func newAddGasFeeTestHelper(c *C) addGasFeeTestHelper {
	ctx, mgr := setupManagerForTest(c)
	keeper := newAddGasFeesKeeperHelper(mgr.Keeper())
	mgr.K = keeper
	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	poolBTC := NewPool()
	poolBTC.Asset = common.BTCAsset
	poolBTC.BalanceAsset = cosmos.NewUint(100 * common.One)
	poolBTC.BalanceCacao = cosmos.NewUint(100 * common.One)
	poolBTC.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, poolBTC), IsNil)

	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	yggVault := NewVault(ctx.BlockHeight(), ActiveVault, YggdrasilVault, na.PubKeySet.Secp256k1, common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	c.Assert(mgr.Keeper().SetVault(ctx, yggVault), IsNil)
	version := GetCurrentVersion()
	constAccessor := constants.GetConstantValues(version)
	mgr.gasMgr = newGasMgrVCUR(constAccessor, keeper)
	return addGasFeeTestHelper{
		ctx: ctx,
		mgr: mgr,
		na:  na,
	}
}

func (s *HelperSuite) TestAddGasFees(c *C) {
	testCases := []struct {
		name        string
		txCreator   func(helper addGasFeeTestHelper) ObservedTx
		runner      func(helper addGasFeeTestHelper, tx ObservedTx) error
		expectError bool
		validator   func(helper addGasFeeTestHelper, c *C)
	}{
		{
			name: "empty Gas should just return nil",
			txCreator: func(helper addGasFeeTestHelper) ObservedTx {
				return GetRandomObservedTx()
			},

			expectError: false,
		},
		{
			name: "normal BNB gas",
			txCreator: func(helper addGasFeeTestHelper) ObservedTx {
				tx := ObservedTx{
					Tx: common.Tx{
						ID:          GetRandomTxHash(),
						Chain:       common.BNBChain,
						FromAddress: GetRandomBNBAddress(),
						ToAddress:   GetRandomBNBAddress(),
						Coins: common.Coins{
							common.NewCoin(common.BNBAsset, cosmos.NewUint(5*common.One)),
							common.NewCoin(common.BaseAsset(), cosmos.NewUint(8*common.One)),
						},
						Gas: common.Gas{
							common.NewCoin(common.BNBAsset, BNBGasFeeSingleton[0].Amount),
						},
						Memo: "",
					},
					Status:         types.Status_done,
					OutHashes:      nil,
					BlockHeight:    helper.ctx.BlockHeight(),
					Signers:        []string{helper.na.NodeAddress.String()},
					ObservedPubKey: helper.na.PubKeySet.Secp256k1,
				}
				return tx
			},
			runner: func(helper addGasFeeTestHelper, tx ObservedTx) error {
				return addGasFees(helper.ctx, helper.mgr, tx)
			},
			expectError: false,
			validator: func(helper addGasFeeTestHelper, c *C) {
				expected := common.NewCoin(common.BNBAsset, BNBGasFeeSingleton[0].Amount)
				c.Assert(helper.mgr.GasMgr().GetGas(), HasLen, 1)
				c.Assert(helper.mgr.GasMgr().GetGas()[0].Equals(expected), Equals, true)
			},
		},
		{
			name: "normal BTC gas",
			txCreator: func(helper addGasFeeTestHelper) ObservedTx {
				tx := ObservedTx{
					Tx: common.Tx{
						ID:          GetRandomTxHash(),
						Chain:       common.BTCChain,
						FromAddress: GetRandomBTCAddress(),
						ToAddress:   GetRandomBTCAddress(),
						Coins: common.Coins{
							common.NewCoin(common.BTCAsset, cosmos.NewUint(5*common.One)),
						},
						Gas: common.Gas{
							common.NewCoin(common.BTCAsset, cosmos.NewUint(2000)),
						},
						Memo: "",
					},
					Status:         types.Status_done,
					OutHashes:      nil,
					BlockHeight:    helper.ctx.BlockHeight(),
					Signers:        []string{helper.na.NodeAddress.String()},
					ObservedPubKey: helper.na.PubKeySet.Secp256k1,
				}
				return tx
			},
			runner: func(helper addGasFeeTestHelper, tx ObservedTx) error {
				return addGasFees(helper.ctx, helper.mgr, tx)
			},
			expectError: false,
			validator: func(helper addGasFeeTestHelper, c *C) {
				expected := common.NewCoin(common.BTCAsset, cosmos.NewUint(2000))
				c.Assert(helper.mgr.GasMgr().GetGas(), HasLen, 1)
				c.Assert(helper.mgr.GasMgr().GetGas()[0].Equals(expected), Equals, true)
			},
		},
	}
	for _, tc := range testCases {
		helper := newAddGasFeeTestHelper(c)
		tx := tc.txCreator(helper)
		var err error
		if tc.runner == nil {
			err = addGasFees(helper.ctx, helper.mgr, tx)
		} else {
			err = tc.runner(helper, tx)
		}

		if err != nil && !tc.expectError {
			c.Errorf("test case: %s,didn't expect error however it got : %s", tc.name, err)
			c.FailNow()
		}
		if err == nil && tc.expectError {
			c.Errorf("test case: %s, expect error however it didn't", tc.name)
			c.FailNow()
		}
		if !tc.expectError && tc.validator != nil {
			tc.validator(helper, c)
			continue
		}
	}
}

func (s *HelperSuite) TestEmitPoolStageCostEvent(c *C) {
	ctx, mgr := setupManagerForTest(c)
	emitPoolBalanceChangedEvent(ctx,
		NewPoolMod(common.BTCAsset, cosmos.NewUint(1000), false, cosmos.ZeroUint(), false), "test", mgr)
	found := false
	for _, e := range ctx.EventManager().Events() {
		if strings.EqualFold(e.Type, types.PoolBalanceChangeEventType) {
			found = true
			break
		}
	}
	c.Assert(found, Equals, true)
}

func (s *HelperSuite) TestIsSynthMintPause(c *C) {
	ctx, mgr := setupManagerForTest(c)

	mgr.Keeper().SetMimir(ctx, constants.MaxSynthPerPoolDepth.String(), 1500)

	pool := types.Pool{
		Asset:        common.BTCAsset,
		BalanceAsset: cosmos.NewUint(100 * common.One),
		BalanceCacao: cosmos.NewUint(100 * common.One),
	}
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	coins := cosmos.NewCoins(cosmos.NewCoin("btc/btc", cosmos.NewInt(29*common.One))) // 29% utilization
	c.Assert(mgr.coinKeeper.MintCoins(ctx, ModuleName, coins), IsNil)

	c.Assert(isSynthMintPaused(ctx, mgr, common.BTCAsset, cosmos.ZeroUint()), IsNil)

	// A swap that outputs 0.5 synth BTC would not surpass the synth utilization cap (29% -> 29.5%)
	c.Assert(isSynthMintPaused(ctx, mgr, common.BTCAsset, cosmos.NewUint(0.5*common.One)), IsNil)
	// A swap that outputs 1 synth BTC would not surpass the synth utilization cap (29% -> 30%)
	c.Assert(isSynthMintPaused(ctx, mgr, common.BTCAsset, cosmos.NewUint(1*common.One)), IsNil)
	// A swap that outputs 1.1 synth BTC would surpass the synth utilization cap (29% -> 30.1%)
	c.Assert(isSynthMintPaused(ctx, mgr, common.BTCAsset, cosmos.NewUint(1.1*common.One)), NotNil)

	coins = cosmos.NewCoins(cosmos.NewCoin("btc/btc", cosmos.NewInt(1*common.One))) // 30% utilization
	c.Assert(mgr.coinKeeper.MintCoins(ctx, ModuleName, coins), IsNil)

	c.Assert(isSynthMintPaused(ctx, mgr, common.BTCAsset, cosmos.ZeroUint()), IsNil)

	coins = cosmos.NewCoins(cosmos.NewCoin("btc/btc", cosmos.NewInt(1*common.One))) // 31% utilization
	c.Assert(mgr.coinKeeper.MintCoins(ctx, ModuleName, coins), IsNil)

	c.Assert(isSynthMintPaused(ctx, mgr, common.BTCAsset, cosmos.ZeroUint()), NotNil)
}

func (s *HelperSuite) TestIsTradingHalt_deprecated(c *C) {
	ctx, mgr := setupManagerForTest(c)
	txID := GetRandomTxHash()
	tx := common.NewTx(txID, GetRandomBTCAddress(), GetRandomBTCAddress(), common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(100))), common.Gas{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100)),
	}, "swap:BNB.BNB:"+GetRandomBNBAddress().String())
	memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), tx.Memo)
	c.Assert(err, IsNil)
	swapMemo, ok := memo.(SwapMemo)
	c.Assert(ok, Equals, true)
	m, err := getMsgSwapFromMemo(swapMemo, NewObservedTx(tx, ctx.BlockHeight(), GetRandomPubKey(), ctx.BlockHeight()), GetRandomBech32Addr())
	c.Assert(err, IsNil)

	txAddLiquidity := common.NewTx(txID, GetRandomBTCAddress(), GetRandomBTCAddress(), common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(100))), common.Gas{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100)),
	}, "add:BTC.BTC:"+GetRandomBaseAddress().String())
	memoAddExternal, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), txAddLiquidity.Memo)
	c.Assert(err, IsNil)
	addExtMemo, ok := memoAddExternal.(AddLiquidityMemo)
	c.Assert(ok, Equals, true)
	mAddExternal, err := getMsgAddLiquidityFromMemo(ctx,
		addExtMemo,
		NewObservedTx(txAddLiquidity, ctx.BlockHeight(), GetRandomPubKey(), ctx.BlockHeight()),
		GetRandomBech32Addr(), 0)

	c.Assert(err, IsNil)
	txAddRUNE := common.NewTx(txID, GetRandomBaseAddress(), GetRandomBaseAddress(), common.NewCoins(common.NewCoin(common.BaseNative, cosmos.NewUint(100))), common.Gas{
		common.NewCoin(common.BaseNative, cosmos.NewUint(100)),
	}, "add:BTC.BTC:"+GetRandomBTCAddress().String())
	memoAddRUNE, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), txAddRUNE.Memo)
	c.Assert(err, IsNil)
	addRuneMemo, ok := memoAddRUNE.(AddLiquidityMemo)
	c.Assert(ok, Equals, true)
	mAddRUNE, err := getMsgAddLiquidityFromMemo(ctx,
		addRuneMemo,
		NewObservedTx(txAddRUNE, ctx.BlockHeight(), GetRandomPubKey(), ctx.BlockHeight()),
		GetRandomBech32Addr(), 0)
	c.Assert(err, IsNil)

	mgr.Keeper().SetMAYAName(ctx, MAYAName{
		Name:              "testtest",
		ExpireBlockHeight: ctx.BlockHeight() + 1024,
		Owner:             GetRandomBech32Addr(),
		PreferredAsset:    common.BNBAsset,
		Aliases: []MAYANameAlias{
			{
				Chain:   common.BNBChain,
				Address: GetRandomBNBAddress(),
			},
		},
	})
	txWithThorname := common.NewTx(txID, GetRandomBTCAddress(), GetRandomBTCAddress(), common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(100))), common.Gas{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100)),
	}, "swap:BNB.BNB:testtest")
	memoWithThorname, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), txWithThorname.Memo)
	c.Assert(err, IsNil)
	swapMemoThorname, ok := memoWithThorname.(SwapMemo)
	c.Assert(ok, Equals, true)
	mWithThorname, err := getMsgSwapFromMemo(swapMemoThorname, NewObservedTx(txWithThorname, ctx.BlockHeight(), GetRandomPubKey(), ctx.BlockHeight()), GetRandomBech32Addr())
	c.Assert(err, IsNil)

	txSynth := common.NewTx(txID, GetRandomBaseAddress(), GetRandomBaseAddress(),
		common.NewCoins(common.NewCoin(common.BNBAsset.GetSyntheticAsset(), cosmos.NewUint(100))),
		common.Gas{common.NewCoin(common.BNBAsset, cosmos.NewUint(100))},
		"swap:ETH.ETH:"+GetRandomBaseAddress().String())
	memoRedeemSynth, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), txSynth.Memo)
	c.Assert(err, IsNil)
	swapMemoSynth, ok := memoRedeemSynth.(SwapMemo)
	c.Assert(ok, Equals, true)
	mRedeemSynth, err := getMsgSwapFromMemo(swapMemoSynth, NewObservedTx(txSynth, ctx.BlockHeight(), GetRandomPubKey(), ctx.BlockHeight()), GetRandomBech32Addr())
	c.Assert(err, IsNil)

	c.Assert(isTradingHalt_deprecated(ctx, m, mgr), Equals, false)
	c.Assert(isTradingHalt_deprecated(ctx, mAddExternal, mgr), Equals, false)
	c.Assert(isTradingHalt_deprecated(ctx, mAddRUNE, mgr), Equals, false)
	c.Assert(isTradingHalt_deprecated(ctx, mWithThorname, mgr), Equals, false)
	c.Assert(isTradingHalt_deprecated(ctx, mRedeemSynth, mgr), Equals, false)

	mgr.Keeper().SetMimir(ctx, "HaltTrading", 1)
	c.Assert(isTradingHalt_deprecated(ctx, m, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mAddExternal, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mAddRUNE, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mWithThorname, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mRedeemSynth, mgr), Equals, true)
	c.Assert(mgr.Keeper().DeleteMimir(ctx, "HaltTrading"), IsNil)

	mgr.Keeper().SetMimir(ctx, "HaltBNBTrading", 1)
	c.Assert(isTradingHalt_deprecated(ctx, m, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mAddExternal, mgr), Equals, false)
	c.Assert(isTradingHalt_deprecated(ctx, mAddRUNE, mgr), Equals, false)
	c.Assert(isTradingHalt_deprecated(ctx, mWithThorname, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mRedeemSynth, mgr), Equals, true)
	c.Assert(mgr.Keeper().DeleteMimir(ctx, "HaltBNBTrading"), IsNil)

	mgr.Keeper().SetMimir(ctx, "HaltBTCTrading", 1)
	c.Assert(isTradingHalt_deprecated(ctx, m, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mAddExternal, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mAddRUNE, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mWithThorname, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mRedeemSynth, mgr), Equals, false)
	c.Assert(mgr.Keeper().DeleteMimir(ctx, "HaltBTCTrading"), IsNil)

	mgr.Keeper().SetMimir(ctx, "SolvencyHaltBTCChain", 1)
	c.Assert(isTradingHalt_deprecated(ctx, m, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mAddExternal, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mAddRUNE, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mWithThorname, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mRedeemSynth, mgr), Equals, false)
	c.Assert(mgr.Keeper().DeleteMimir(ctx, "SolvencyHaltBTCChain"), IsNil)

	// Test per-pool halt trading
	mgr.Keeper().SetMimir(ctx, "HaltTrading-BTC-BTC", 1)
	c.Assert(isTradingHalt_deprecated(ctx, m, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mAddExternal, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mAddRUNE, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mWithThorname, mgr), Equals, true)
	c.Assert(isTradingHalt_deprecated(ctx, mRedeemSynth, mgr), Equals, false)
	c.Assert(mgr.Keeper().DeleteMimir(ctx, "HaltTrading-BTC-BTC"), IsNil)
}

func (s *HelperSuite) TestUpdateTxOutGas(c *C) {
	ctx, mgr := setupManagerForTest(c)

	// Create ObservedVoter and add a TxOut
	txVoter := GetRandomObservedTxVoter()
	txOut := GetRandomTxOutItem()
	txVoter.Actions = append(txVoter.Actions, txOut)
	mgr.Keeper().SetObservedTxInVoter(ctx, txVoter)

	// Try to set new gas, should return error as TxOut InHash doesn't match
	newGas := common.Gas{common.NewCoin(common.RUNEAsset, cosmos.NewUint(2000000))}
	err := updateTxOutGas(ctx, mgr.K, txOut, newGas)
	c.Assert(err.Error(), Equals, fmt.Sprintf("fail to find tx out in ObservedTxVoter %s", txOut.InHash))

	// Update TxOut InHash to match, should update gas
	txOut.InHash = txVoter.TxID
	txVoter.Actions[1] = txOut
	mgr.Keeper().SetObservedTxInVoter(ctx, txVoter)

	// Err should be Nil
	err = updateTxOutGas(ctx, mgr.K, txOut, newGas)
	c.Assert(err, IsNil)

	// Keeper should have updated gas of TxOut in Actions
	txVoter, err = mgr.Keeper().GetObservedTxInVoter(ctx, txVoter.TxID)
	c.Assert(err, IsNil)

	didUpdate := false
	for _, item := range txVoter.Actions {
		if item.Equals(txOut) && item.MaxGas.Equals(newGas) {
			didUpdate = true
			break
		}
	}

	c.Assert(didUpdate, Equals, true)
}

func (s *HelperSuite) TestIsPeriodLastBlock(c *C) {
	ctx, _ := setupManagerForTest(c)
	var blockVar uint64

	blockVar = 10
	ctx = ctx.WithBlockHeight(10)
	result := IsPeriodLastBlock(ctx, blockVar)
	c.Assert(result, Equals, true)

	blockVar = 100
	ctx = ctx.WithBlockHeight(100)
	result = IsPeriodLastBlock(ctx, blockVar)
	c.Assert(result, Equals, true)

	blockVar = 90
	ctx = ctx.WithBlockHeight(89)
	result = IsPeriodLastBlock(ctx, blockVar)
	c.Assert(result, Equals, false)

	blockVar = 100
	ctx = ctx.WithBlockHeight(101)
	result = IsPeriodLastBlock(ctx, blockVar)
	c.Assert(result, Equals, false)
}

func (s *HelperSuite) TestCalculateGasFeeDistribution(c *C) {
	_, mgr := setupManagerForTest(c)
	inGas := common.NewCoin(common.BaseNative, cosmos.NewUint(100))

	// Test V1 - 90% gas, 10% maya fund, 0% maya auto buyer
	outGas, mayaGas, mayaAutoBuyerGas := CalculateGasFeeDistributionV1(inGas, mgr)
	c.Assert(outGas.Amount.Equal(cosmos.NewUint(90)), Equals, true)
	c.Assert(mayaGas.Amount.Equal(cosmos.NewUint(10)), Equals, true)
	c.Assert(mayaAutoBuyerGas.IsEmpty(), Equals, true)

	// Test V125 - 89% gas, 10% maya fund, 1% maya auto buyer
	inGasV2 := common.NewCoin(common.BaseNative, cosmos.NewUint(100))
	outGasV2, mayaGasV2, mayaAutoBuyerGasV2 := CalculateGasFeeDistributionV127(inGasV2, mgr)
	c.Assert(outGasV2.Amount.Equal(cosmos.NewUint(89)), Equals, true)
	c.Assert(mayaGasV2.Amount.Equal(cosmos.NewUint(10)), Equals, true)
	c.Assert(mayaAutoBuyerGasV2.Amount.Equal(cosmos.NewUint(1)), Equals, true)
}

func (s *HelperSuite) TestRemoveBondAddress(c *C) {
	ctx, mgr := setupManagerForTest(c)
	addr := GetRandomBaseAddress()

	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.Status = PoolAvailable
	btcPool.BalanceCacao = cosmos.NewUint(10000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(10000 * common.One)
	btcPool.LPUnits = cosmos.NewUint(10000 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	btcLP := LiquidityProvider{
		Asset:        common.BTCAsset,
		CacaoAddress: addr,
		AssetAddress: GetRandomBTCAddress(),
		PendingCacao: cosmos.ZeroUint(),
		Units:        cosmos.NewUint(2000 * common.One),
	}
	mgr.Keeper().SetLiquidityProvider(ctx, btcLP)

	c.Assert(removeBondAddress(ctx, mgr, addr), IsNil)

	liquidityPools := GetLiquidityPools(mgr.GetVersion())
	liquidityProviders, err := mgr.Keeper().GetLiquidityProviderByAssets(ctx, liquidityPools, addr)
	c.Assert(err, IsNil)

	for _, liquidityProvider := range liquidityProviders {
		c.Assert(liquidityProvider.NodeBondAddress, IsNil)
	}
}

func (s *HelperSuite) TestisWithDrawDaysLimit(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(50)
	cv := mgr.GetConstants()

	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.Status = PoolAvailable
	btcPool.BalanceCacao = cosmos.NewUint(10000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(10000 * common.One)
	btcPool.LPUnits = cosmos.NewUint(10000 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	btcLPDefaultTier := LiquidityProvider{
		Asset:        common.BTCAsset,
		CacaoAddress: GetRandomBaseAddress(),
		AssetAddress: GetRandomBTCAddress(),
		PendingCacao: cosmos.ZeroUint(),
		Units:        cosmos.NewUint(2000 * common.One),
	}
	mgr.Keeper().SetLiquidityProvider(ctx, btcLPDefaultTier)

	// test with default tier and no liquidity auction
	c.Assert(isWithinWithdrawDaysLimit(ctx, mgr, cv, btcLPDefaultTier.CacaoAddress), Equals, false)

	mgr.Keeper().SetMimir(ctx, constants.LiquidityAuction.String(), 100)

	btcLPTier1 := LiquidityProvider{
		Asset:        common.BTCAsset,
		CacaoAddress: GetRandomBaseAddress(),
		AssetAddress: GetRandomBTCAddress(),
		PendingCacao: cosmos.ZeroUint(),
		Units:        cosmos.NewUint(2000 * common.One),
	}
	mgr.Keeper().SetLiquidityProvider(ctx, btcLPTier1)
	c.Assert(mgr.Keeper().SetLiquidityAuctionTier(ctx, btcLPTier1.CacaoAddress, 1), IsNil)

	// test with tier 1 and ctx block = 50, LA = 100
	c.Assert(isWithinWithdrawDaysLimit(ctx, mgr, cv, btcLPTier1.CacaoAddress), Equals, false)
	ctx = ctx.WithBlockHeight(101)

	btcLPTier2 := LiquidityProvider{
		Asset:        common.BTCAsset,
		CacaoAddress: GetRandomBaseAddress(),
		AssetAddress: GetRandomBTCAddress(),
		PendingCacao: cosmos.ZeroUint(),
		Units:        cosmos.NewUint(2000 * common.One),
	}
	mgr.Keeper().SetLiquidityProvider(ctx, btcLPTier2)
	c.Assert(mgr.Keeper().SetLiquidityAuctionTier(ctx, btcLPTier2.CacaoAddress, 2), IsNil)

	// test with tier 2 and ctx block = 100
	c.Assert(isWithinWithdrawDaysLimit(ctx, mgr, cv, btcLPTier2.CacaoAddress), Equals, true)

	btcLPTier3 := LiquidityProvider{
		Asset:        common.BTCAsset,
		CacaoAddress: GetRandomBaseAddress(),
		AssetAddress: GetRandomBTCAddress(),
		PendingCacao: cosmos.ZeroUint(),
		Units:        cosmos.NewUint(2000 * common.One),
	}
	mgr.Keeper().SetLiquidityProvider(ctx, btcLPTier3)
	c.Assert(mgr.Keeper().SetLiquidityAuctionTier(ctx, btcLPTier3.CacaoAddress, 3), IsNil)

	// Test with tier 3 and ctx block = 100
	c.Assert(isWithinWithdrawDaysLimit(ctx, mgr, cv, btcLPTier3.CacaoAddress), Equals, true)

	withdrawDaysTier1 := mgr.Keeper().GetConfigInt64(ctx, constants.WithdrawDaysTier1)
	withdrawDaysTier2 := mgr.Keeper().GetConfigInt64(ctx, constants.WithdrawDaysTier2)
	withdrawDaysTier3 := mgr.Keeper().GetConfigInt64(ctx, constants.WithdrawDaysTier3)
	blocksPerDay := cv.GetInt64Value(constants.BlocksPerDay)
	liquidityAuction, err := mgr.Keeper().GetMimir(ctx, constants.LiquidityAuction.String())
	c.Assert(err, IsNil)

	// Tier 1 days off
	ctx = ctx.WithBlockHeight(liquidityAuction + withdrawDaysTier1*blocksPerDay + 1)
	c.Assert(isWithinWithdrawDaysLimit(ctx, mgr, cv, btcLPTier1.CacaoAddress), Equals, false)
	// Tier 2 days off
	ctx = ctx.WithBlockHeight(liquidityAuction + withdrawDaysTier2*blocksPerDay + 1)
	c.Assert(isWithinWithdrawDaysLimit(ctx, mgr, cv, btcLPTier2.CacaoAddress), Equals, false)
	// Tier 3 days off
	ctx = ctx.WithBlockHeight(liquidityAuction + withdrawDaysTier3*blocksPerDay + 1)
	c.Assert(isWithinWithdrawDaysLimit(ctx, mgr, cv, btcLPTier3.CacaoAddress), Equals, false)
}

func (s *HelperSuite) TestGetWithdrawLimit(c *C) {
	ctx, mgr := setupManagerForTest(c)
	cv := mgr.GetConstants()

	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.Status = PoolAvailable
	btcPool.BalanceCacao = cosmos.NewUint(10000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(10000 * common.One)
	btcPool.LPUnits = cosmos.NewUint(10000 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	btcLPNoTier := LiquidityProvider{
		Asset:        common.BTCAsset,
		CacaoAddress: GetRandomBaseAddress(),
		AssetAddress: GetRandomBTCAddress(),
		PendingCacao: cosmos.ZeroUint(),
		Units:        cosmos.NewUint(2000 * common.One),
	}
	mgr.Keeper().SetLiquidityProvider(ctx, btcLPNoTier)
	// No tier, can withdraw without limit
	withdrawLimit, err := getWithdrawLimit(ctx, mgr, cv, btcLPNoTier.CacaoAddress)
	c.Assert(err, IsNil)
	c.Assert(withdrawLimit, Equals, int64(10000))

	btcLPTier1 := LiquidityProvider{
		Asset:        common.BTCAsset,
		CacaoAddress: GetRandomBaseAddress(),
		AssetAddress: GetRandomBTCAddress(),
		PendingCacao: cosmos.ZeroUint(),
		Units:        cosmos.NewUint(2000 * common.One),
	}
	mgr.Keeper().SetLiquidityProvider(ctx, btcLPTier1)
	c.Assert(mgr.Keeper().SetLiquidityAuctionTier(ctx, btcLPTier1.CacaoAddress, 1), IsNil)
	// Test tier 1 with value of WithdrawLimitTier1
	withdrawLimit, err = getWithdrawLimit(ctx, mgr, cv, btcLPTier1.CacaoAddress)
	c.Assert(err, IsNil)
	c.Assert(withdrawLimit, Equals, int64(50))

	btcLPTier2 := LiquidityProvider{
		Asset:        common.BTCAsset,
		CacaoAddress: GetRandomBaseAddress(),
		AssetAddress: GetRandomBTCAddress(),
		PendingCacao: cosmos.ZeroUint(),
		Units:        cosmos.NewUint(2000 * common.One),
	}
	mgr.Keeper().SetLiquidityProvider(ctx, btcLPTier2)
	c.Assert(mgr.Keeper().SetLiquidityAuctionTier(ctx, btcLPTier2.CacaoAddress, 2), IsNil)
	// Test tier 2 withvalue of WithdrawLimitTier2
	withdrawLimit, err = getWithdrawLimit(ctx, mgr, cv, btcLPTier2.CacaoAddress)
	c.Assert(err, IsNil)
	c.Assert(withdrawLimit, Equals, int64(150))

	btcLPTier3 := LiquidityProvider{
		Asset:        common.BTCAsset,
		CacaoAddress: GetRandomBaseAddress(),
		AssetAddress: GetRandomBTCAddress(),
		PendingCacao: cosmos.ZeroUint(),
		Units:        cosmos.NewUint(2000 * common.One),
	}
	mgr.Keeper().SetLiquidityProvider(ctx, btcLPTier3)
	c.Assert(mgr.Keeper().SetLiquidityAuctionTier(ctx, btcLPTier3.CacaoAddress, 3), IsNil)
	// Test tier 3 with value of WithdrawLimitTier3
	withdrawLimit, err = getWithdrawLimit(ctx, mgr, cv, btcLPTier3.CacaoAddress)
	c.Assert(err, IsNil)
	c.Assert(withdrawLimit, Equals, int64(450))
}

func (s *HelperSuite) TestUpdateTxOutGasRate(c *C) {
	ctx, mgr := setupManagerForTest(c)

	// Create ObservedVoter and add a TxOut
	txVoter := GetRandomObservedTxVoter()
	txOut := GetRandomTxOutItem()
	txVoter.Actions = append(txVoter.Actions, txOut)
	mgr.Keeper().SetObservedTxInVoter(ctx, txVoter)

	// Try to set new gas rate, should return error as TxOut InHash doesn't match
	newGasRate := int64(25)
	err := updateTxOutGasRate(ctx, mgr.K, txOut, newGasRate)
	c.Assert(err.Error(), Equals, fmt.Sprintf("fail to find tx out in ObservedTxVoter %s", txOut.InHash))

	// Update TxOut InHash to match, should update gas
	txOut.InHash = txVoter.TxID
	txVoter.Actions[1] = txOut
	mgr.Keeper().SetObservedTxInVoter(ctx, txVoter)

	// Err should be Nil
	err = updateTxOutGasRate(ctx, mgr.K, txOut, newGasRate)
	c.Assert(err, IsNil)

	// Now that the actions have been updated (dependent on Equals which checks GasRate),
	// update the GasRate in the outbound queue item.
	txOut.GasRate = newGasRate

	// Keeper should have updated gas of TxOut in Actions
	txVoter, err = mgr.Keeper().GetObservedTxInVoter(ctx, txVoter.TxID)
	c.Assert(err, IsNil)

	didUpdate := false
	for _, item := range txVoter.Actions {
		if item.Equals(txOut) && item.GasRate == newGasRate {
			didUpdate = true
			break
		}
	}

	c.Assert(didUpdate, Equals, true)
}

func (s *HelperSuite) TestPOLPoolValue(c *C) {
	ctx, mgr := setupManagerForTest(c)

	polAddress, err := mgr.Keeper().GetModuleAddress(ReserveName)
	c.Assert(err, IsNil)

	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceCacao = cosmos.NewUint(2000 * common.One)
	btcPool.BalanceAsset = cosmos.NewUint(20 * common.One)
	btcPool.LPUnits = cosmos.NewUint(1600)
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	coin := common.NewCoin(common.BTCAsset.GetSyntheticAsset(), cosmos.NewUint(10*common.One))
	c.Assert(mgr.Keeper().MintToModule(ctx, ModuleName, coin), IsNil)

	lps := LiquidityProviders{
		{
			Asset:             btcPool.Asset,
			CacaoAddress:      GetRandomBNBAddress(),
			AssetAddress:      GetRandomBTCAddress(),
			LastAddHeight:     5,
			Units:             btcPool.LPUnits.QuoUint64(2),
			PendingCacao:      cosmos.ZeroUint(),
			PendingAsset:      cosmos.ZeroUint(),
			AssetDepositValue: cosmos.ZeroUint(),
			CacaoDepositValue: cosmos.ZeroUint(),
		},
		{
			Asset:             btcPool.Asset,
			CacaoAddress:      polAddress,
			AssetAddress:      common.NoAddress,
			LastAddHeight:     10,
			Units:             btcPool.LPUnits.QuoUint64(2),
			PendingCacao:      cosmos.ZeroUint(),
			PendingAsset:      cosmos.ZeroUint(),
			AssetDepositValue: cosmos.ZeroUint(),
			CacaoDepositValue: cosmos.ZeroUint(),
		},
	}
	for _, lp := range lps {
		mgr.Keeper().SetLiquidityProvider(ctx, lp)
	}

	value, err := polPoolValue(ctx, mgr)
	c.Assert(err, IsNil)
	c.Check(value.Uint64(), Equals, uint64(150023441162), Commentf("%d", value.Uint64()))
}

func (s *HelperSuite) TestSecurityBond(c *C) {
	ctx, _ := setupManagerForTest(c)
	nas := make(NodeAccounts, 0)
	keeper := &TestHelpersKeeper{
		nas: nas,
	}
	mgr := NewDummyMgrWithKeeper(keeper)
	c.Assert(getEffectiveSecurityBond(ctx, mgr, nas).Uint64(), Equals, uint64(0), Commentf("%d", getEffectiveSecurityBond(ctx, mgr, nas).Uint64()))

	nas = NodeAccounts{
		NodeAccount{Bond: cosmos.NewUint(10), BondAddress: GetRandomBaseAddress()},
	}
	keeper = &TestHelpersKeeper{
		nas: nas,
	}
	mgr = NewDummyMgrWithKeeper(keeper)
	c.Assert(getEffectiveSecurityBond(ctx, mgr, nas).Uint64(), Equals, uint64(10), Commentf("%d", getEffectiveSecurityBond(ctx, mgr, nas).Uint64()))

	nas = NodeAccounts{
		NodeAccount{Bond: cosmos.NewUint(10), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(20), BondAddress: GetRandomBaseAddress()},
	}
	keeper = &TestHelpersKeeper{
		nas: nas,
	}
	mgr = NewDummyMgrWithKeeper(keeper)
	c.Assert(getEffectiveSecurityBond(ctx, mgr, nas).Uint64(), Equals, uint64(30), Commentf("%d", getEffectiveSecurityBond(ctx, mgr, nas).Uint64()))

	nas = NodeAccounts{
		NodeAccount{Bond: cosmos.NewUint(10), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(20), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(30), BondAddress: GetRandomBaseAddress()},
	}
	keeper = &TestHelpersKeeper{
		nas: nas,
	}
	mgr = NewDummyMgrWithKeeper(keeper)
	c.Assert(getEffectiveSecurityBond(ctx, mgr, nas).Uint64(), Equals, uint64(30), Commentf("%d", getEffectiveSecurityBond(ctx, mgr, nas).Uint64()))

	nas = NodeAccounts{
		NodeAccount{Bond: cosmos.NewUint(10), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(20), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(30), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(40), BondAddress: GetRandomBaseAddress()},
	}
	keeper = &TestHelpersKeeper{
		nas: nas,
	}
	mgr = NewDummyMgrWithKeeper(keeper)
	c.Assert(getEffectiveSecurityBond(ctx, mgr, nas).Uint64(), Equals, uint64(60), Commentf("%d", getEffectiveSecurityBond(ctx, mgr, nas).Uint64()))

	nas = NodeAccounts{
		NodeAccount{Bond: cosmos.NewUint(10), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(20), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(30), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(40), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(50), BondAddress: GetRandomBaseAddress()},
	}
	keeper = &TestHelpersKeeper{
		nas: nas,
	}
	mgr = NewDummyMgrWithKeeper(keeper)
	c.Assert(getEffectiveSecurityBond(ctx, mgr, nas).Uint64(), Equals, uint64(100), Commentf("%d", getEffectiveSecurityBond(ctx, mgr, nas).Uint64()))

	nas = NodeAccounts{
		NodeAccount{Bond: cosmos.NewUint(10), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(20), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(30), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(40), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(50), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(60), BondAddress: GetRandomBaseAddress()},
	}
	keeper = &TestHelpersKeeper{
		nas: nas,
	}
	mgr = NewDummyMgrWithKeeper(keeper)
	c.Assert(getEffectiveSecurityBond(ctx, mgr, nas).Uint64(), Equals, uint64(100), Commentf("%d", getEffectiveSecurityBond(ctx, mgr, nas).Uint64()))
}

func (s *HelperSuite) TestGetHardBondCap(c *C) {
	ctx, _ := setupManagerForTest(c)
	nas := make(NodeAccounts, 0)
	keeper := &TestHelpersKeeper{
		nas: nas,
	}
	mgr := NewDummyMgrWithKeeper(keeper)
	c.Assert(getHardBondCap(ctx, mgr, nas).Uint64(), Equals, uint64(0), Commentf("%d", getHardBondCap(ctx, mgr, nas).Uint64()))

	nas = NodeAccounts{
		NodeAccount{Bond: cosmos.NewUint(10), BondAddress: GetRandomBaseAddress()},
	}
	keeper = &TestHelpersKeeper{
		nas: nas,
	}
	mgr = NewDummyMgrWithKeeper(keeper)
	c.Assert(getHardBondCap(ctx, mgr, nas).Uint64(), Equals, uint64(10), Commentf("%d", getHardBondCap(ctx, mgr, nas).Uint64()))

	nas = NodeAccounts{
		NodeAccount{Bond: cosmos.NewUint(10), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(20), BondAddress: GetRandomBaseAddress()},
	}
	keeper = &TestHelpersKeeper{
		nas: nas,
	}
	mgr = NewDummyMgrWithKeeper(keeper)
	c.Assert(getHardBondCap(ctx, mgr, nas).Uint64(), Equals, uint64(20), Commentf("%d", getHardBondCap(ctx, mgr, nas).Uint64()))

	nas = NodeAccounts{
		NodeAccount{Bond: cosmos.NewUint(10), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(20), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(30), BondAddress: GetRandomBaseAddress()},
	}
	keeper = &TestHelpersKeeper{
		nas: nas,
	}
	mgr = NewDummyMgrWithKeeper(keeper)
	c.Assert(getHardBondCap(ctx, mgr, nas).Uint64(), Equals, uint64(20), Commentf("%d", getHardBondCap(ctx, mgr, nas).Uint64()))

	nas = NodeAccounts{
		NodeAccount{Bond: cosmos.NewUint(10), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(20), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(30), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(40), BondAddress: GetRandomBaseAddress()},
	}
	keeper = &TestHelpersKeeper{
		nas: nas,
	}
	mgr = NewDummyMgrWithKeeper(keeper)
	c.Assert(getHardBondCap(ctx, mgr, nas).Uint64(), Equals, uint64(30), Commentf("%d", getHardBondCap(ctx, mgr, nas).Uint64()))

	nas = NodeAccounts{
		NodeAccount{Bond: cosmos.NewUint(10), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(20), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(30), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(40), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(50), BondAddress: GetRandomBaseAddress()},
	}
	keeper = &TestHelpersKeeper{
		nas: nas,
	}
	mgr = NewDummyMgrWithKeeper(keeper)
	c.Assert(getHardBondCap(ctx, mgr, nas).Uint64(), Equals, uint64(40), Commentf("%d", getHardBondCap(ctx, mgr, nas).Uint64()))

	nas = NodeAccounts{
		NodeAccount{Bond: cosmos.NewUint(10), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(20), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(30), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(40), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(50), BondAddress: GetRandomBaseAddress()},
		NodeAccount{Bond: cosmos.NewUint(60), BondAddress: GetRandomBaseAddress()},
	}
	keeper = &TestHelpersKeeper{
		nas: nas,
	}
	mgr = NewDummyMgrWithKeeper(keeper)
	c.Assert(getHardBondCap(ctx, mgr, nas).Uint64(), Equals, uint64(40), Commentf("%d", getHardBondCap(ctx, mgr, nas).Uint64()))
}

func (HandlerSuite) TestIsSignedByActiveNodeAccounts(c *C) {
	ctx, mgr := setupManagerForTest(c)

	r := isSignedByActiveNodeAccounts(ctx, mgr.Keeper(), []cosmos.AccAddress{})
	c.Check(r, Equals, false,
		Commentf("empty signers should return false"))

	nodeAddr := GetRandomBech32Addr()
	r = isSignedByActiveNodeAccounts(ctx, mgr.Keeper(), []cosmos.AccAddress{nodeAddr})
	c.Check(r, Equals, false,
		Commentf("empty node account should return false"))

	nodeAccount1 := GetRandomValidatorNode(NodeWhiteListed)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, nodeAccount1), IsNil)
	r = isSignedByActiveNodeAccounts(ctx, mgr.Keeper(), []cosmos.AccAddress{nodeAccount1.NodeAddress})
	c.Check(r, Equals, false,
		Commentf("non-active node account should return false"))

	nodeAccount1.Status = NodeActive
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, nodeAccount1), IsNil)
	r = isSignedByActiveNodeAccounts(ctx, mgr.Keeper(), []cosmos.AccAddress{nodeAccount1.NodeAddress})
	c.Check(r, Equals, true,
		Commentf("active node account should return true"))

	r = isSignedByActiveNodeAccounts(ctx, mgr.Keeper(), []cosmos.AccAddress{nodeAccount1.NodeAddress, nodeAddr})
	c.Check(r, Equals, false,
		Commentf("should return false if any signer is not an active validator"))

	nodeAccount1.Type = NodeTypeVault
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, nodeAccount1), IsNil)
	r = isSignedByActiveNodeAccounts(ctx, mgr.Keeper(), []cosmos.AccAddress{nodeAccount1.NodeAddress})
	c.Check(r, Equals, false,
		Commentf("non-validator node should return false"))

	asgardAddr := mgr.Keeper().GetModuleAccAddress(AsgardName)
	r = isSignedByActiveNodeAccounts(ctx, mgr.Keeper(), []cosmos.AccAddress{asgardAddr})
	c.Check(r, Equals, true,
		Commentf("asgard module address should return true"))
}

func (s *HelperSuite) TestIsLiquidityAuction(c *C) {
	ctx, mgr := setupManagerForTest(c)

	// default value is -1
	c.Assert(isLiquidityAuction(ctx, mgr.Keeper()), Equals, false)

	mgr.Keeper().SetMimir(ctx, constants.LiquidityAuction.String(), 50)
	c.Assert(isLiquidityAuction(ctx, mgr.Keeper()), Equals, true)

	ctx = ctx.WithBlockHeight(51)
	c.Assert(isLiquidityAuction(ctx, mgr.Keeper()), Equals, false)
}

func (HandlerSuite) TestWillSwapSucceed(c *C) {
	ctx, mgr := setupManagerForTest(c)

	// Set up some pools
	pool := NewPool()
	pool.Asset = common.BTCAsset
	pool.Status = PoolAvailable
	pool.BalanceCacao = cosmos.NewUint(100_000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.Decimals = 8
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	pool2 := NewPool()
	pool2.Asset = common.ETHAsset
	pool2.Status = PoolAvailable
	pool2.BalanceCacao = cosmos.NewUint(100_000 * common.One)
	pool2.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool2.Decimals = 8
	c.Assert(mgr.Keeper().SetPool(ctx, pool2), IsNil)

	// Set Network fees
	networkFee := NewNetworkFee(common.ETHChain, 1, 1000)
	c.Assert(mgr.Keeper().SaveNetworkFee(ctx, common.ETHChain, networkFee), IsNil)

	networkFee = NewNetworkFee(common.BTCChain, 1000, 10)
	c.Assert(mgr.Keeper().SaveNetworkFee(ctx, common.BTCChain, networkFee), IsNil)

	tx := common.NewTx(
		GetRandomTxHash(),
		GetRandomBTCAddress(),
		GetRandomBTCAddress(),
		common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))},
		common.Gas{
			{Asset: common.BTCAsset, Amount: cosmos.NewUint(37500)},
		},
		"",
	)

	// swap from BTC to ETH

	willSwapOutputExceedLimitAndFeesWrapper := func(ctx cosmos.Context, mgr Manager, msg MsgSwap) bool {
		success, _ := willSwapOutputExceedLimitAndFees(ctx, mgr, msg)
		return success
	}
	// no limit, should succeed
	msg := NewMsgSwap(tx, common.ETHAsset, GetRandomBTCAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	c.Assert(willSwapOutputExceedLimitAndFeesWrapper(ctx, mgr, *msg), Equals, true)

	// no limit, but small swap, should fail
	tx.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(1))}
	msg = NewMsgSwap(tx, common.ETHAsset, GetRandomBTCAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	c.Assert(willSwapOutputExceedLimitAndFeesWrapper(ctx, mgr, *msg), Equals, false)

	// limit too high, should fail
	tx.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))}
	msg = NewMsgSwap(tx, common.ETHAsset, GetRandomBTCAddress(), cosmos.NewUint(100*common.One), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	c.Assert(willSwapOutputExceedLimitAndFeesWrapper(ctx, mgr, *msg), Equals, false)

	// limit not too high, should succeed
	tx.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))}
	msg = NewMsgSwap(tx, common.ETHAsset, GetRandomBTCAddress(), cosmos.NewUint(1*common.One), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	c.Assert(willSwapOutputExceedLimitAndFeesWrapper(ctx, mgr, *msg), Equals, true)

	cacaoTx := common.NewTx(
		GetRandomTxHash(),
		GetRandomTHORAddress(),
		GetRandomTHORAddress(),
		common.Coins{common.NewCoin(common.BaseNative, cosmos.NewUint(common.One*50))},
		common.Gas{
			{Asset: common.BaseNative, Amount: cosmos.NewUint(20000)},
		},
		"",
	)

	// swaps from CACAO

	// swap from CACAO no limit, should succeed
	msg = NewMsgSwap(cacaoTx, common.BTCAsset, GetRandomBTCAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	c.Assert(willSwapOutputExceedLimitAndFeesWrapper(ctx, mgr, *msg), Equals, true)

	// swap from CACAO, no limit, but small swap, should fail
	cacaoTx.Coins = common.Coins{common.NewCoin(common.BaseNative, cosmos.NewUint(1))}
	msg = NewMsgSwap(cacaoTx, common.BTCAsset, GetRandomBTCAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	c.Assert(willSwapOutputExceedLimitAndFeesWrapper(ctx, mgr, *msg), Equals, false)

	// swap from CACAO, limit too high, should fail
	cacaoTx.Coins = common.Coins{common.NewCoin(common.BaseNative, cosmos.NewUint(common.One*50))}
	msg = NewMsgSwap(cacaoTx, common.BTCAsset, GetRandomBTCAddress(), cosmos.NewUint(100*common.One), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	c.Assert(willSwapOutputExceedLimitAndFeesWrapper(ctx, mgr, *msg), Equals, false)

	// swap from CACAO, limit not too high, should succeed
	msg = NewMsgSwap(cacaoTx, common.BTCAsset, GetRandomBTCAddress(), cosmos.NewUint(0.01*common.One), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	c.Assert(willSwapOutputExceedLimitAndFeesWrapper(ctx, mgr, *msg), Equals, true)

	// swaps to CACAO

	// swap to CACAO, no limit, should succeed
	msg = NewMsgSwap(tx, common.BaseNative, GetRandomTHORAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	c.Assert(willSwapOutputExceedLimitAndFeesWrapper(ctx, mgr, *msg), Equals, true)

	// swap to CACAO, limit too high, should fail
	tx.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))}
	msg = NewMsgSwap(tx, common.BaseNative, GetRandomTHORAddress(), cosmos.NewUint(100_000*common.One), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	c.Assert(willSwapOutputExceedLimitAndFeesWrapper(ctx, mgr, *msg), Equals, false)

	// swap to CACAO, limit not too high, should succeed
	tx.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))}
	msg = NewMsgSwap(tx, common.BaseNative, GetRandomTHORAddress(), cosmos.NewUint(1*common.One), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	c.Assert(willSwapOutputExceedLimitAndFeesWrapper(ctx, mgr, *msg), Equals, true)
}

func (s *HelperSuite) TestAffiliateShareCalculating(c *C) {
	ctx, mgr := setupManagerForTest(c)

	// happy path
	mgr.Keeper().SetMAYAName(ctx, NewMAYAName("subaffOfAff1", 50, nil, common.EmptyAsset, nil, cosmos.ZeroUint(), nil))
	mgr.Keeper().SetMAYAName(ctx, NewMAYAName("aff1", 50, nil, common.EmptyAsset, nil, cosmos.ZeroUint(), []types.MAYANameSubaffiliate{
		{Name: "subaffOfAff1", Bps: cosmos.NewUint(4000)},
	}))
	mgr.Keeper().SetMAYAName(ctx, NewMAYAName("aff2", 50, nil, common.EmptyAsset, nil, cosmos.ZeroUint(), nil))
	mgr.Keeper().SetMAYAName(ctx, NewMAYAName("main", 50, nil, common.EmptyAsset, nil, cosmos.ZeroUint(), []types.MAYANameSubaffiliate{
		{Name: "aff1", Bps: cosmos.NewUint(3000)},
		{Name: "aff2", Bps: cosmos.NewUint(2000)},
	}))
	shares := calculateAffiliateShares(ctx, mgr, cosmos.NewUint(10000), []string{"main"}, []cosmos.Uint{cosmos.NewUint(100)}, cosmos.ZeroUint())
	c.Assert(shares, HasLen, 4)
	// 40% of 30% (of aff1) goes to subaffOfAff1 (=12%)
	c.Assert(shares[0].mayaname.Name, Equals, "subaffofaff1") // v135 canonicalizes payout names
	c.Assert(shares[0].amount.Uint64(), Equals, uint64(12))
	// remaining 60% of 30% goes to aff1 (=18%)
	c.Assert(shares[1].mayaname.Name, Equals, "aff1")
	c.Assert(shares[1].amount.Uint64(), Equals, uint64(18))
	// 20% goes to aff2
	c.Assert(shares[2].mayaname.Name, Equals, "aff2")
	c.Assert(shares[2].amount.Uint64(), Equals, uint64(20))
	// remaining 50% to main
	c.Assert(shares[3].mayaname.Name, Equals, "main")
	c.Assert(shares[3].amount.Uint64(), Equals, uint64(50))

	// sub affiliates together are greater than 100%, ignore the second sub affiliate
	mgr.Keeper().SetMAYAName(ctx, NewMAYAName("aff1", 50, nil, common.EmptyAsset, nil, cosmos.ZeroUint(), nil))
	mgr.Keeper().SetMAYAName(ctx, NewMAYAName("aff2", 50, nil, common.EmptyAsset, nil, cosmos.ZeroUint(), nil))
	mgr.Keeper().SetMAYAName(ctx, NewMAYAName("aff3", 50, nil, common.EmptyAsset, nil, cosmos.ZeroUint(), nil))
	mgr.Keeper().SetMAYAName(ctx, NewMAYAName("main", 50, nil, common.EmptyAsset, nil, cosmos.ZeroUint(), []types.MAYANameSubaffiliate{
		{Name: "aff1", Bps: cosmos.NewUint(3000)},
		{Name: "aff2", Bps: cosmos.NewUint(2000)},
		{Name: "aff3", Bps: cosmos.NewUint(9000)},
	}))
	shares = calculateAffiliateShares(ctx, mgr, cosmos.NewUint(10000), []string{"main"}, []cosmos.Uint{cosmos.NewUint(100)}, cosmos.ZeroUint())
	c.Assert(shares, HasLen, 3)
	// 30% goes to aff2
	c.Assert(shares[0].mayaname.Name, Equals, "aff1")
	c.Assert(shares[0].amount.Uint64(), Equals, uint64(30))
	// 20% goes to aff2
	c.Assert(shares[1].mayaname.Name, Equals, "aff2")
	c.Assert(shares[1].amount.Uint64(), Equals, uint64(20))
	// remaining 50% to main
	c.Assert(shares[2].mayaname.Name, Equals, "main")
	c.Assert(shares[2].amount.Uint64(), Equals, uint64(50))
}

func (s *HelperSuite) TestAffiliateShareCalculating2(c *C) {
	ctx, mgr := setupManagerForTest(c)

	mgr.Keeper().SetMAYAName(ctx, NewMAYAName("frog", 999, nil, common.EmptyAsset, nil, cosmos.ZeroUint(), nil))
	mgr.Keeper().SetMAYAName(ctx, NewMAYAName("fox", 999, nil, common.EmptyAsset, nil, cosmos.ZeroUint(), []types.MAYANameSubaffiliate{
		{Name: "frog", Bps: cosmos.NewUint(4000)},
	}))
	mgr.Keeper().SetMAYAName(ctx, NewMAYAName("pig", 999, nil, common.EmptyAsset, nil, cosmos.ZeroUint(), nil))
	mgr.Keeper().SetMAYAName(ctx, NewMAYAName("cat", 999, nil, common.EmptyAsset, nil, cosmos.NewUint(150), []types.MAYANameSubaffiliate{
		{Name: "fox", Bps: cosmos.NewUint(3000)},
		{Name: "pig", Bps: cosmos.NewUint(3000)},
	}))
	amt := uint64(5000000000)
	mainBps := uint64(75)
	shares := calculateAffiliateShares(ctx, mgr, cosmos.NewUint(amt), []string{"cat"}, []cosmos.Uint{cosmos.NewUint(mainBps)}, cosmos.ZeroUint())
	c.Assert(shares, HasLen, 4)
	grossFee := amt * mainBps / 100_00

	// 40% of 30% of the fee
	expected := grossFee * 40_00 * 30_00 / 100_00 / 100_00
	c.Assert(shares[0].mayaname.Name, Equals, "frog")
	c.Assert(shares[0].amount.Uint64(), Equals, expected) // 4500000
	// 60% of 30% of the fee
	expected = grossFee * 60_00 * 30_00 / 100_00 / 100_00
	c.Assert(shares[1].mayaname.Name, Equals, "fox")
	c.Assert(shares[1].amount.Uint64(), Equals, expected) // 6750000
	// 30% goes to pig
	expected = grossFee * 30_00 / 100_00
	c.Assert(shares[2].mayaname.Name, Equals, "pig")
	c.Assert(shares[2].amount.Uint64(), Equals, expected) // 11250000
	// remaining 40% to cat
	expected = grossFee * 40_00 / 100_00
	c.Assert(shares[3].mayaname.Name, Equals, "cat")
	c.Assert(shares[3].amount.Uint64(), Equals, expected) // 15000000
}

func (s *HelperSuite) TestIsModuleAccAddress(c *C) {
	_, k := setupKeeperForTest(c)

	nonModuleAdd, err := GetRandomBaseAddress().AccAddress()
	c.Assert(err, IsNil)
	c.Assert(IsModuleAccAddress(k, nonModuleAdd), Equals, false)

	modules := []string{
		ModuleName,
		DefaultCodespace,
		ReserveName,
		AsgardName,
		BondName,
		AffiliateCollectorName,
		MayaFund,
		CACAOPoolName,
		MayaAutoBuyerName,
		POLReserveName,
	}

	for _, module := range modules {
		moduleAccAdd := k.GetModuleAccAddress(module)
		c.Assert(IsModuleAccAddress(k, moduleAccAdd), Equals, true)
	}
}

func (s *HelperSuite) TestcalculateMinAddedSwapFeeBps(c *C) {
	ctx, k := setupKeeperForTest(c)
	mgr := NewDummyMgrWithKeeper(k)

	k.SetMimir(ctx, constants.L1SlipMinBps.String(), 5)
	k.SetMimir(ctx, constants.StreamingSwapMinBPFee.String(), 5)

	//  Single swap (non-streaming, non-double)
	fee := calculateMinAddedSwapFeeBps(ctx, mgr, false, false, false)
	c.Assert(fee, Equals, uint64(5), Commentf("Single swap should have 5 bps fee"))

	// Double swap (non-streaming)
	fee = calculateMinAddedSwapFeeBps(ctx, mgr, false, true, false)
	c.Assert(fee, Equals, uint64(10), Commentf("Double swap should have 10 bps fee"))

	// Single streaming swap
	fee = calculateMinAddedSwapFeeBps(ctx, mgr, true, false, false)
	c.Assert(fee, Equals, uint64(10), Commentf("Single streaming swap should have 10 bps fee"))

	// Double streaming swap
	fee = calculateMinAddedSwapFeeBps(ctx, mgr, true, true, false)
	c.Assert(fee, Equals, uint64(20), Commentf("Double streaming swap should have 20 bps fee"))

	k.SetMimir(ctx, constants.TradeAccountsSlipMinBps.String(), 10)
	fee = calculateMinAddedSwapFeeBps(ctx, mgr, false, false, true)
	c.Assert(fee, Equals, uint64(10), Commentf("Single swap for trade accounts should have 10 bps fee"))
}

////////////////////////////////////////////////////////////////////////////////////////
// Memo Limit Helpers Tests
////////////////////////////////////////////////////////////////////////////////////////

type MemoLimitsSuite struct{}

var _ = Suite(&MemoLimitsSuite{})

func (s *MemoLimitsSuite) TestMemoSuffix(c *C) {
	testCases := []struct {
		name     string
		memo     string
		expected string
	}{
		{"with suffix", "SWAP|AFFILIATE", "AFFILIATE"},
		{"multiple pipes", "SWAP|AFF|EXTRA", "AFF|EXTRA"},
		{"no suffix", "SWAP", ""},
		{"empty suffix", "SWAP|", ""},
	}
	for _, tc := range testCases {
		c.Check(memoSuffix(tc.memo), Equals, tc.expected, Commentf(tc.name))
	}
}

func (s *MemoLimitsSuite) TestOutboundMemoPreservesSuffix(c *C) {
	inHash := GetRandomTxHash()
	suffix := "AFF:123"
	inboundMemo := fmt.Sprintf("=:BTC.BTC:%s|%s", GetRandomBTCAddress(), suffix)

	outMemo := outboundMemo(inHash, inboundMemo)
	expectedPrefix := fmt.Sprintf("OUT:%s|", inHash)
	c.Assert(strings.HasPrefix(outMemo, expectedPrefix), Equals, true)
	c.Assert(strings.HasSuffix(outMemo, suffix), Equals, true)
}

func (s *MemoLimitsSuite) TestTrimMemoToChainLimit(c *C) {
	SetupConfigForTest()

	// trims suffix before base
	{
		inHash := GetRandomTxHash()
		base := NewOutboundMemo(inHash).String()
		suffix := strings.Repeat("a", 32)
		memo := base + "|" + suffix
		dest := GetRandomBTCAddress()

		trimmed, trimmedFlag := trimMemoToChainLimit(memo, common.BTCChain, dest)
		c.Assert(trimmedFlag, Equals, true)
		c.Assert(len([]byte(trimmed)) <= common.BTCChain.MaxMemoLength(dest), Equals, true)
		c.Assert(strings.HasPrefix(trimmed, base+"|"), Equals, true)
	}

	// truncates when base exceeds limit
	{
		dest := GetRandomBTCAddress()
		limit := common.BTCChain.MaxMemoLength(dest)
		base := strings.Repeat("b", limit+8)
		memo := base + "|extra"

		trimmed, trimmedFlag := trimMemoToChainLimit(memo, common.BTCChain, dest)
		c.Assert(trimmedFlag, Equals, true)
		c.Assert(len(trimmed), Equals, limit)
		c.Assert(trimmed, Equals, base[:limit])
	}

	// truncates simple memo without delimiter
	{
		dest := GetRandomBTCAddress()
		limit := common.BTCChain.MaxMemoLength(dest)
		memo := strings.Repeat("c", limit+5)

		trimmed, trimmedFlag := trimMemoToChainLimit(memo, common.BTCChain, dest)
		c.Assert(trimmedFlag, Equals, true)
		c.Assert(len(trimmed), Equals, limit)
	}
}

// Orchard + transparent unified addresses without a Sapling receiver, in
// Revision 0 and Revision 2. Bifrost pays them on the transparent receiver.
const (
	zecOrchardTransparentRev0 = "uregtest1ukvcfgkumc9jxw3079csdr4jrztlx5ckjx6pngz0qzg0cpq22ppg83wfvfvvplkm7t0znj397qxy7ema9q4fsnexj0u7nvch28cz6dmueveakmfv5tsgmw5wl4fs8evvhvm2qmr2an7"
	zecOrchardTransparentRev2 = "turegtest1kp7xnerj6x0fs0vxay7qwu64skv2ev2x8xr8adl888z54yk34zve4tvajr0qkeps6nepfmwju2a2zh7qwq8fx93pazephwwnslsfcugyp55ydx329n7e8nxp3gthwptf4fvsuwqwan4"
)

// From 1.136.0 a ZIP 316 Revision 2 shielded destination keeps a 512-byte
// memo, while an Orchard + transparent destination is trimmed to the 80-byte
// OP_RETURN of its transparent receiver.
func (s *MemoLimitsSuite) TestTrimMemoToChainLimitV136Rev2(c *C) {
	SetupConfigForTest()
	v136 := semver.MustParse("1.136.0")
	dest := common.Address("zuregtest1u7r9cawfwhseyp6ygw6a929yex9vdk0ya9mwcsnmd95y4lw47qj7r6nzwd0q37t58j7588mekek2j8l2ss2vsythh703d88rl7agfawl4d9mwum80ejz8hvwufxuwa249np7hzqwz60md6zxs2epp3mjtnfj87zucm4kth6s05t7y5yk")
	base := NewOutboundMemo(GetRandomTxHash()).String()
	memo := base + "|" + strings.Repeat("a", 300)

	trimmed, flag := trimMemoToChainLimitV136(memo, common.ZECChain, dest, v136, false)
	c.Assert(flag, Equals, false)
	c.Assert(trimmed, Equals, memo)

	for _, a := range []string{zecOrchardTransparentRev0, zecOrchardTransparentRev2} {
		trimmed, flag = trimMemoToChainLimitV136(memo, common.ZECChain, common.Address(a), v136, false)
		c.Check(flag, Equals, true, Commentf("%s", a[:12]))
		c.Check(len(trimmed), Equals, 80, Commentf("%s", a[:12]))
	}
}

func (s *MemoLimitsSuite) TestMsgDepositMemoLengthValidation(c *C) {
	SetupConfigForTest()

	coins := common.Coins{
		common.NewCoin(common.BaseNative, cosmos.NewUint(common.One)),
	}
	signer := GetRandomBech32Addr()

	validMemo := strings.Repeat("m", constants.MaxMayaMemoSize)
	c.Assert(NewMsgDeposit(coins, validMemo, signer).ValidateBasic(), IsNil)

	longMemo := strings.Repeat("x", constants.MaxMayaMemoSize+1)
	c.Assert(NewMsgDeposit(coins, longMemo, signer).ValidateBasic(), NotNil)
}

func (s *MemoLimitsSuite) TestMsgObservedTxInMemoLengthValidation(c *C) {
	SetupConfigForTest()

	pk := GetRandomPubKey()
	toAddr, err := pk.GetAddress(common.BASEChain)
	c.Assert(err, IsNil)

	longMemo := strings.Repeat("z", constants.MaxMayaMemoSize+1)
	tx := common.NewTx(
		GetRandomTxHash(),
		GetRandomBaseAddress(),
		toAddr,
		common.Coins{common.NewCoin(common.BaseNative, cosmos.NewUint(1))},
		common.Gas{},
		longMemo,
	)
	observed := NewObservedTx(tx, 1, pk, 1)
	msg := NewMsgObservedTxIn(ObservedTxs{observed}, GetRandomBech32Addr())

	err = msg.ValidateBasic()
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "memo must not exceed"), Equals, true)
}

func (s *MemoLimitsSuite) TestValidateOutboundMemoLengthAcrossChains(c *C) {
	SetupConfigForTest()

	transparentZEC := common.Address("tmPqRmAf3fPtBBCbHigHbXCt4dP9B9LA5ua")
	shieldedZEC := common.Address("uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04")

	testCases := []struct {
		name      string
		target    common.Asset
		dest      common.Address
		suffixLen int
		expectErr bool
	}{
		{
			name:      "btc swap rejects long outbound memo",
			target:    common.BTCAsset,
			dest:      GetRandomBTCAddress(),
			suffixLen: 20,
			expectErr: true,
		},
		{
			name:      "btc swap within limit passes",
			target:    common.BTCAsset,
			dest:      GetRandomBTCAddress(),
			suffixLen: 4,
			expectErr: false,
		},
		{
			name:      "eth swap allows longer memo",
			target:    common.ETHAsset,
			dest:      GetRandomETHAddress(),
			suffixLen: 340,
			expectErr: false,
		},
		{
			name:      "maya swap enforces max memo length",
			target:    common.BaseNative,
			dest:      GetRandomBaseAddress(),
			suffixLen: 445, // keeps inbound memo valid but outbound memo exceeds 512 bytes
			expectErr: true,
		},
		{
			name:      "zec transparent enforces short memo",
			target:    common.ZECAsset,
			dest:      transparentZEC,
			suffixLen: 20,
			expectErr: true,
		},
		{
			name:      "zec shielded/unified allows larger memo",
			target:    common.ZECAsset,
			dest:      shieldedZEC,
			suffixLen: 250,
			expectErr: false,
		},
	}

	for _, tc := range testCases {
		msg := &MsgSwap{TargetAsset: tc.target, Destination: tc.dest}
		inboundMemo := fmt.Sprintf("=:%s:%s|%s", tc.target.String(), tc.dest, strings.Repeat("s", tc.suffixLen))
		if len([]byte(inboundMemo)) > constants.MaxMayaMemoSize {
			c.Fatalf("inbound memo length %d exceeds allowed max, adjust test data", len([]byte(inboundMemo)))
		}
		tx := ObservedTx{Tx: common.Tx{ID: GetRandomTxHash(), Memo: inboundMemo}}

		err := validateOutboundMemoLength(msg, tx)
		if tc.expectErr {
			c.Check(err, NotNil, Commentf(tc.name))
		} else {
			c.Check(err, IsNil, Commentf(tc.name))
		}
	}
}

// From 1.136.0 a ZIP 316 Revision 2 shielded destination gets the shielded
// memo limit. An Orchard + transparent destination does not: a 92-byte
// OUT:<SOL tx id> memo is rejected up front instead of leaving an outbound
// Bifrost cannot build (OP_RETURN memo > 80 bytes).
func (s *MemoLimitsSuite) TestValidateOutboundMemoLengthV136Rev2(c *C) {
	SetupConfigForTest()
	v136 := semver.MustParse("1.136.0")

	dest := common.Address("zuregtest1u7r9cawfwhseyp6ygw6a929yex9vdk0ya9mwcsnmd95y4lw47qj7r6nzwd0q37t58j7588mekek2j8l2ss2vsythh703d88rl7agfawl4d9mwum80ejz8hvwufxuwa249np7hzqwz60md6zxs2epp3mjtnfj87zucm4kth6s05t7y5yk")
	msg := &MsgSwap{TargetAsset: common.ZECAsset, Destination: dest}
	inboundMemo := fmt.Sprintf("=:%s:%s|%s", common.ZECAsset.String(), dest, strings.Repeat("s", 100))
	tx := ObservedTx{Tx: common.Tx{ID: GetRandomTxHash(), Memo: inboundMemo}}

	c.Check(validateOutboundMemoLengthV136(msg, tx, v136, false), IsNil)
	c.Check(validateOutboundMemoLength(msg, tx), NotNil)

	// OUT:<88-character SOL tx id> is 92 bytes.
	solTx := ObservedTx{Tx: common.Tx{ID: common.TxID(strings.Repeat("1", 88))}}
	c.Assert(len(outboundMemo(solTx.Tx.ID, solTx.Tx.Memo)), Equals, 92)
	c.Check(validateOutboundMemoLengthV136(msg, solTx, v136, false), IsNil)
	for _, a := range []string{zecOrchardTransparentRev0, zecOrchardTransparentRev2} {
		otMsg := &MsgSwap{TargetAsset: common.ZECAsset, Destination: common.Address(a)}
		c.Check(validateOutboundMemoLengthV136(otMsg, solTx, v136, false), ErrorMatches, "outbound memo length 92 exceeds ZEC max 80", Commentf("%s", a[:12]))
		c.Check(outboundMemoBaseExceedsLimit(outboundMemo(solTx.Tx.ID, ""), common.ZECChain, common.Address(a), v136, false), Equals, true, Commentf("%s", a[:12]))
	}
	// The pre-1.136 rule gave the Revision 0 one the shielded limit.
	c.Check(validateOutboundMemoLength(&MsgSwap{TargetAsset: common.ZECAsset, Destination: common.Address(zecOrchardTransparentRev0)}, solTx), IsNil)
}

// The swap quote gives a shielded ZEC sender the shielded memo only when
// Bifrost reads shielded memos.
func (s *MemoLimitsSuite) TestZECShieldedMemoReadable(c *C) {
	ctx, mgr := setupManagerForTest(c)
	c.Check(zecShieldedMemoReadable(ctx, mgr), Equals, true)

	mgr.Keeper().SetMimir(ctx, constants.ZECShieldedMemoTrialDecryption.String(), 0)
	c.Check(zecShieldedMemoReadable(ctx, mgr), Equals, false)

	mgr.Keeper().SetMimir(ctx, constants.ZECShieldedMemoTrialDecryption.String(), 1)
	mgr.Keeper().SetMimir(ctx, constants.ZECShieldedMemoEnabled.String(), 0)
	c.Check(zecShieldedMemoReadable(ctx, mgr), Equals, false)
}

func (s *HelperSuite) TestDetectVaultSubFundsClamp(c *C) {
	// a debit larger than the vault's tracked balance means an earlier debit was
	// silently dropped, so signing and trading must halt on that chain
	ctx, mgr := setupManagerForTest(c)
	vault := GetRandomVault()
	vault.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))}
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	tx := GetRandomObservedTx()
	tx.Tx.Chain = common.BTCChain
	tx.Tx.ID = GetRandomTxHash()

	haltSigning, err := mgr.Keeper().GetMimir(ctx, "HALTSIGNINGBTC")
	c.Assert(err, IsNil)
	c.Check(haltSigning <= 0, Equals, true)

	// debiting more than the vault holds trips the detector
	overDebit := common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(2*common.One)))
	detectVaultSubFundsClamp(ctx, mgr, vault, tx, overDebit)

	haltSigning, err = mgr.Keeper().GetMimir(ctx, "HALTSIGNINGBTC")
	c.Assert(err, IsNil)
	c.Check(haltSigning, Equals, ctx.BlockHeight(), Commentf("signing should be halted on BTC"))

	haltTrading, err := mgr.Keeper().GetMimir(ctx, "HaltBTCTrading")
	c.Assert(err, IsNil)
	c.Check(haltTrading, Equals, ctx.BlockHeight(), Commentf("trading should be halted on BTC"))
}

func (s *HelperSuite) TestDetectVaultSubFundsClampNoOpWhenSolvent(c *C) {
	ctx, mgr := setupManagerForTest(c)
	vault := GetRandomVault()
	vault.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(2*common.One))}
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	tx := GetRandomObservedTx()
	tx.Tx.Chain = common.BTCChain

	// a debit the vault can cover must not halt anything
	okDebit := common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)))
	detectVaultSubFundsClamp(ctx, mgr, vault, tx, okDebit)

	haltSigning, err := mgr.Keeper().GetMimir(ctx, "HALTSIGNINGBTC")
	c.Assert(err, IsNil)
	c.Check(haltSigning <= 0, Equals, true, Commentf("solvent debit should not halt signing"))

	haltTrading, err := mgr.Keeper().GetMimir(ctx, "HaltBTCTrading")
	c.Assert(err, IsNil)
	c.Check(haltTrading <= 0, Equals, true, Commentf("solvent debit should not halt trading"))

	// an exactly-equal debit clamps to zero without dropping anything, so it is
	// not a divergence either
	exactDebit := common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(2*common.One)))
	detectVaultSubFundsClamp(ctx, mgr, vault, tx, exactDebit)
	haltSigning, err = mgr.Keeper().GetMimir(ctx, "HALTSIGNINGBTC")
	c.Assert(err, IsNil)
	c.Check(haltSigning <= 0, Equals, true, Commentf("exact debit should not halt signing"))
}

func (s *HelperSuite) TestDetectVaultSubFundsClampAggregatesDuplicateAssets(c *C) {
	// two entries of the same asset, each individually affordable but jointly
	// exceeding the balance, must still be detected
	ctx, mgr := setupManagerForTest(c)
	vault := GetRandomVault()
	vault.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))}
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	tx := GetRandomObservedTx()
	tx.Tx.Chain = common.BTCChain

	split := common.Coins{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(6*common.One/10)),
		common.NewCoin(common.BTCAsset, cosmos.NewUint(6*common.One/10)),
	}
	detectVaultSubFundsClamp(ctx, mgr, vault, tx, split)

	haltSigning, err := mgr.Keeper().GetMimir(ctx, "HALTSIGNINGBTC")
	c.Assert(err, IsNil)
	c.Check(haltSigning, Equals, ctx.BlockHeight(), Commentf("aggregated debit should halt signing"))
}

func (s *HelperSuite) TestSetHaltMimirIfNotPreserved(c *C) {
	ctx, mgr := setupManagerForTest(c)

	// an operator's indefinite manual halt (1) is preserved, never overwritten
	// with a block height
	mgr.Keeper().SetMimir(ctx, "HALTSIGNINGBTC", 1)
	setHaltMimirIfNotPreserved(ctx, mgr, "HALTSIGNINGBTC")
	val, err := mgr.Keeper().GetMimir(ctx, "HALTSIGNINGBTC")
	c.Assert(err, IsNil)
	c.Check(val, Equals, int64(1), Commentf("manual indefinite halt must be preserved"))

	// a halt scheduled for a future block is overwritten: the divergence is
	// happening now, so the halt must take effect now
	future := ctx.BlockHeight() + 1000
	mgr.Keeper().SetMimir(ctx, "HALTSIGNINGETH", future)
	setHaltMimirIfNotPreserved(ctx, mgr, "HALTSIGNINGETH")
	val, err = mgr.Keeper().GetMimir(ctx, "HALTSIGNINGETH")
	c.Assert(err, IsNil)
	c.Check(val, Equals, ctx.BlockHeight(), Commentf("future halt should be pulled forward"))
}

type affiliateCollectorIntegrationGasManager struct {
	GasManager
	fee uint64
}

func (g affiliateCollectorIntegrationGasManager) GetAssetOutboundFee(_ cosmos.Context, _ common.Asset, _ bool) (cosmos.Uint, error) {
	return cosmos.NewUint(g.fee), nil
}

func newAffiliateCollectorMAYAName(name string, owner cosmos.AccAddress, expiry int64) MAYAName {
	return NewMAYAName(name, expiry, []MAYANameAlias{{Chain: common.BTCChain, Address: GetRandomBTCAddress()}}, common.BTCAsset, owner, cosmos.ZeroUint(), nil)
}

func setupAffiliateCollectorPartners(c *C) (cosmos.Context, *Mgrs, MAYAName, MAYAName) {
	ctx, mgr := setupManagerForTest(c)
	mgr.gasMgr = affiliateCollectorIntegrationGasManager{GasManager: mgr.GasMgr(), fee: 100}
	// MAYA uses one network-wide payout multiplier and a lower default affiliate cap.
	mgr.Keeper().SetMimir(ctx, constants.PreferredAssetOutboundFeeMultiplier.String(), 1)
	mgr.Keeper().SetMimir(ctx, constants.MaxAffiliateFeeBasisPoints.String(), 1000)
	owner := GetRandomBech32Addr()
	partners := make([]MAYAName, 2)
	for i, name := range []string{"few", "tan"} {
		partners[i] = NewMAYAName(name, 1000, []MAYANameAlias{
			{Chain: common.BASEChain, Address: common.Address(owner.String())},
			{Chain: common.BTCChain, Address: GetRandomBTCAddress()},
		}, common.BTCAsset, owner, cosmos.ZeroUint(), nil)
		mgr.Keeper().SetMAYAName(ctx, partners[i])
	}
	pool := NewPool()
	pool.Asset = common.BTCAsset
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.LPUnits = cosmos.NewUint(100 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
	return ctx, mgr, partners[0], partners[1]
}

func assertNamedAffiliateBalance(c *C, ctx cosmos.Context, k keeper.Keeper, name string, amount uint64) {
	collector, err := k.GetAffiliateCollector(ctx, name)
	c.Assert(err, IsNil)
	c.Check(collector.CacaoAmount.String(), Equals, cosmos.NewUint(amount).String(), Commentf("collector %s", name))
}

func assertAffiliateIntegrationInvariant(c *C, ctx cosmos.Context, k keeper.Keeper) {
	for _, route := range k.InvariantRoutes() {
		if route.Route == "affiliate_collector" {
			messages, broken := route.Invariant(ctx)
			c.Assert(broken, Equals, false, Commentf("affiliate collector invariant: %v", messages))
			return
		}
	}
	c.Fatal("affiliate collector invariant route missing")
}

func affiliateIntegrationQueuedSwaps(c *C, ctx cosmos.Context, k keeper.Keeper) []MsgSwap {
	var swaps []MsgSwap
	iterator := k.GetSwapQueueIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var msg MsgSwap
		c.Assert(k.Cdc().Unmarshal(iterator.Value(), &msg), IsNil)
		swaps = append(swaps, msg)
	}
	return swaps
}

type collectorSwapFailKeeper struct {
	keeper.Keeper
	failRead, failTransfer, failQueue bool
	emitQueueEvent                    bool
}

func (k *collectorSwapFailKeeper) GetAffiliateCollector(ctx cosmos.Context, name string) (AffiliateFeeCollector, error) {
	if k.failRead {
		return AffiliateFeeCollector{}, fmt.Errorf("injected collector read failure")
	}
	return k.Keeper.GetAffiliateCollector(ctx, name)
}

func (k *collectorSwapFailKeeper) SendFromModuleToModule(ctx cosmos.Context, from, to string, coins common.Coins) error {
	if k.failTransfer {
		return fmt.Errorf("injected collector transfer failure")
	}
	return k.Keeper.SendFromModuleToModule(ctx, from, to, coins)
}

func (k *collectorSwapFailKeeper) SetSwapQueueItem(ctx cosmos.Context, msg MsgSwap, index int) error {
	if err := k.Keeper.SetSwapQueueItem(ctx, msg, index); err != nil {
		return err
	}
	if k.failQueue || k.emitQueueEvent {
		ctx.EventManager().EmitEvent(cosmos.NewEvent("collector_test_queue"))
	}
	if k.failQueue {
		return fmt.Errorf("injected collector queue failure")
	}
	return nil
}

func setupCollectorSwapExecution(c *C) (cosmos.Context, *Mgrs, MAYAName) {
	return setupCollectorSwapExecutionVersion(c, semver.MustParse("1.135.0"))
}

func setupCollectorSwapExecutionVersion(c *C, version semver.Version) (cosmos.Context, *Mgrs, MAYAName) {
	ctx, mgr := setupManagerForTestVersion(c, version)
	pool := NewPool()
	pool.Asset = common.BTCAsset
	pool.BalanceCacao = cosmos.NewUint(1000000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.LPUnits = cosmos.NewUint(1000000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
	c.Assert(mgr.Keeper().SaveNetworkFee(ctx, common.BTCChain, NewNetworkFee(common.BTCChain, 70, 500)), IsNil)
	vault := GetRandomVault()
	vault.Coins = common.NewCoins(common.NewCoin(common.BTCAsset, pool.BalanceAsset))
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)
	name := NewMAYAName("few", ctx.BlockHeight()+1000, []MAYANameAlias{{Chain: common.BTCChain, Address: GetRandomBTCAddress()}}, common.BTCAsset, GetRandomBech32Addr(), cosmos.ZeroUint(), nil)
	mgr.Keeper().SetMAYAName(ctx, name)
	mgr.Keeper().SetMimir(ctx, constants.MAYANameGracePeriodBlocks.String(), 0)
	// Keep accrued conversions in the ledger so fee accounting is directly visible.
	mgr.Keeper().SetMimir(ctx, constants.PreferredAssetOutboundFeeMultiplier.String(), 1000000000)
	return ctx, mgr, name
}

func collectorConversionForTest(mgr Manager, name MAYAName) *MsgSwap {
	tx := common.NewTx(GetRandomTxHash(), GetRandomBTCAddress(), GetRandomBTCAddress(),
		common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))),
		common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(1000))},
		fmt.Sprintf("=:MAYA.CACAO::0:%s", name.Name))
	return NewMsgSwap(tx, common.BaseNative, common.Address(mgr.Keeper().GetModuleAccAddress(AffiliateCollectorName).String()),
		cosmos.ZeroUint(), common.Address(name.Owner.String()), cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, name.Owner)
}

func fundNamedCollector(c *C, ctx cosmos.Context, k keeper.Keeper, name string, amount uint64) AffiliateFeeCollector {
	collector, err := k.GetAffiliateCollector(ctx, name)
	c.Assert(err, IsNil)
	collector.CacaoAmount = cosmos.NewUint(amount)
	k.SetAffiliateCollector(ctx, collector)
	FundModule(c, ctx, k, AffiliateCollectorName, amount)
	return collector
}

// Both MAYANames share an owner and preferred asset, but have different beneficiaries.
// Each threshold and queued payout must depend only on that MAYAName's earnings.
func (s *HelperSuite) TestSameOwnerFeesAndPreferredPayoutsStaySeparate(c *C) {
	ctx, mgr, few, tan := setupAffiliateCollectorPartners(c)
	k := mgr.Keeper()
	beforeAsgard := k.GetRuneBalanceOfModule(ctx, AsgardName)
	tx := GetRandomTx()
	tx.Coins = common.NewCoins(common.NewCoin(common.BaseNative, cosmos.NewUint(1000)))
	memo := fmt.Sprintf("=:MAYA.CACAO:%s::few/tan:600/300", GetRandomBaseAddress())
	fees, err := skimAffiliateFees(ctx, mgr, tx, GetRandomBech32Addr(), memo)
	c.Assert(err, IsNil)
	c.Assert(fees.String(), Equals, "90")
	assertNamedAffiliateBalance(c, ctx, k, "FEW", 60)
	assertNamedAffiliateBalance(c, ctx, k, "tan", 30)
	c.Assert(affiliateIntegrationQueuedSwaps(c, ctx, k), HasLen, 0)
	assertAffiliateIntegrationInvariant(c, ctx, k)

	// Exactly reaching the threshold does not trigger a payout.
	index := 0
	c.Assert(addToAffiliateCollector(ctx, mgr, cosmos.NewUint(40), few, &index, AsgardName), IsNil)
	assertNamedAffiliateBalance(c, ctx, k, "few", 100)
	c.Assert(affiliateIntegrationQueuedSwaps(c, ctx, k), HasLen, 0)

	c.Assert(addToAffiliateCollector(ctx, mgr, cosmos.NewUint(1), few, &index, AsgardName), IsNil)
	assertNamedAffiliateBalance(c, ctx, k, "few", 0)
	assertNamedAffiliateBalance(c, ctx, k, "tan", 30)
	c.Assert(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).String(), Equals, "30")
	assertAffiliateIntegrationInvariant(c, ctx, k)

	c.Assert(addToAffiliateCollector(ctx, mgr, cosmos.NewUint(71), tan, &index, AsgardName), IsNil)
	assertNamedAffiliateBalance(c, ctx, k, "tan", 0)
	swaps := affiliateIntegrationQueuedSwaps(c, ctx, k)
	c.Assert(swaps, HasLen, 2)
	seen := make(map[string]bool)
	for _, swap := range swaps {
		c.Check(swap.Tx.Coins[0].Amount.String(), Equals, "101")
		c.Check(swap.TargetAsset.Equals(common.BTCAsset), Equals, true)
		switch swap.Tx.Memo {
		case PreferredAssetSwapMemoPrefix + "-few":
			c.Check(swap.Destination.Equals(few.GetAlias(common.BTCChain)), Equals, true)
		case PreferredAssetSwapMemoPrefix + "-tan":
			c.Check(swap.Destination.Equals(tan.GetAlias(common.BTCChain)), Equals, true)
		default:
			c.Fatalf("unexpected payout memo %s", swap.Tx.Memo)
		}
		seen[swap.Tx.Memo] = true
	}
	c.Check(seen, HasLen, 2)
	c.Check(k.GetRuneBalanceOfModule(ctx, AsgardName).Equal(beforeAsgard), Equals, true)
	assertAffiliateIntegrationInvariant(c, ctx, k)
}

func (s *HelperSuite) TestPayoutAdmissionFailureRollsBackQueueAndVoter(c *C) {
	for _, failure := range []string{"queue", "transfer"} {
		ctx, mgr, name := setupCollectorSwapExecution(c)
		k := mgr.Keeper()
		amount := cosmos.NewUint(100 * common.One)
		collector := fundNamedCollector(c, ctx, k, name.Name, amount.Uint64())
		fault := &collectorSwapFailKeeper{Keeper: k, failQueue: failure == "queue", failTransfer: failure == "transfer"}
		mgr.K = fault
		c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), NotNil)
		c.Assert(affiliateIntegrationQueuedSwaps(c, ctx, k), HasLen, 0)
		assertNamedAffiliateBalance(c, ctx, k, name.Name, amount.Uint64())
		c.Assert(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Equal(amount), Equals, true)
		fault.failQueue, fault.failTransfer = false, false
		// An orphaned voter would reject this exact retry as already existing.
		c.Assert(triggerPreferredAssetSwap(ctx, mgr, name, collector, 1), IsNil)
		c.Assert(affiliateIntegrationQueuedSwaps(c, ctx, k), HasLen, 1)
		assertNamedAffiliateBalance(c, ctx, k, name.Name, cosmos.ZeroUint().Uint64())
	}
}

func (s *HelperSuite) TestLegacyAndNamedCollectorVersionBoundary(c *C) {
	for _, version := range []string{"1.134.0", "1.135.0"} {
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(version))
		k := mgr.Keeper()
		name := MAYAName{Name: "one", Owner: GetRandomBech32Addr(), PreferredAsset: common.BTCAsset}
		legacy, err := k.GetLegacyAffiliateCollector(ctx, name.Owner)
		c.Assert(err, IsNil)
		legacy.CacaoAmount = cosmos.NewUint(42)
		k.SetLegacyAffiliateCollector(ctx, legacy)
		kv, ok := k.(keeperv1.KVStore)
		c.Assert(ok, Equals, true)
		namedKeeper := kv.WithVersion(semver.MustParse("1.135.0"))
		named, err := namedKeeper.GetAffiliateCollector(ctx, name.Name)
		c.Assert(err, IsNil)
		named.CacaoAmount = cosmos.NewUint(84)
		namedKeeper.SetAffiliateCollector(ctx, named)
		actual, err := getAffiliateCollectorForMAYAName(ctx, mgr, name)
		c.Assert(err, IsNil)
		swapper, err := GetSwapper(mgr.GetVersion())
		c.Assert(err, IsNil)
		queue, err := GetSwapQueue(mgr.GetVersion(), k)
		c.Assert(err, IsNil)
		if version == "1.134.0" {
			c.Assert(swapper, FitsTypeOf, &SwapperV128{})
			c.Assert(queue, FitsTypeOf, &SwapQueueV133{})
			c.Assert(actual.CacaoAmount.Uint64(), Equals, uint64(42))
		} else {
			c.Assert(swapper, FitsTypeOf, &SwapperV135{})
			c.Assert(queue, FitsTypeOf, &SwapQueueVCUR{})
			c.Assert(actual.CacaoAmount.Uint64(), Equals, uint64(84))
		}
	}
}

func (s *HelperSuite) TestPayoutCacheVersionBoundary(c *C) {
	for _, version := range []string{"1.118.0", "1.134.9", "1.135.0"} {
		for _, failure := range []string{"", "queue", "transfer"} {
			ctx, mgr, name := setupCollectorSwapExecutionVersion(c, semver.MustParse(version))
			k := mgr.Keeper()
			collector, err := getAffiliateCollectorForMAYAName(ctx, mgr, name)
			c.Assert(err, IsNil)
			amount := cosmos.NewUint(100 * common.One)
			collector.CacaoAmount = amount
			k.SetAffiliateCollector(ctx, collector)
			FundModule(c, ctx, k, AffiliateCollectorName, amount.Uint64())
			fault := &collectorSwapFailKeeper{Keeper: k, failQueue: failure == "queue", failTransfer: failure == "transfer", emitQueueEvent: true}
			mgr.K = fault
			eventsBefore := len(ctx.EventManager().Events())
			err = triggerPreferredAssetSwap(ctx, mgr, name, collector, 1)
			stored, readErr := getAffiliateCollectorForMAYAName(ctx, mgr, name)
			c.Assert(readErr, IsNil)
			if failure == "" {
				c.Assert(err, IsNil)
				c.Check(stored.CacaoAmount.IsZero(), Equals, true)
				c.Check(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).IsZero(), Equals, true)
			} else {
				c.Assert(err, NotNil)
				c.Check(stored.CacaoAmount.Equal(amount), Equals, true)
				c.Check(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Equal(amount), Equals, true)
			}
			queued := affiliateIntegrationQueuedSwaps(c, ctx, k)
			if failure != "" && version == "1.135.0" {
				c.Check(queued, HasLen, 0)
				c.Check(len(ctx.EventManager().Events()), Equals, eventsBefore)
			} else {
				// Legacy failures keep the same partial writes as before 1.135.
				c.Assert(queued, HasLen, 1)
				voter, voterErr := k.GetObservedTxInVoter(ctx, queued[0].Tx.ID)
				c.Assert(voterErr, IsNil)
				c.Check(voter.Txs, HasLen, 1)
				queueEvents := 0
				for _, event := range ctx.EventManager().Events()[eventsBefore:] {
					if event.Type == "collector_test_queue" {
						queueEvents++
					}
				}
				c.Check(queueEvents, Equals, 1)
			}
		}
	}
}

func (s *HelperSuite) TestUncachedPayoutUsesCallerContext(c *C) {
	ctx, mgr, name := setupCollectorSwapExecution(c)
	k := mgr.Keeper()
	collector := fundNamedCollector(c, ctx, k, name.Name, 100*common.One)
	cacheCtx, commit := ctx.CacheContext()
	c.Assert(triggerPreferredAssetSwapV135Uncached(cacheCtx, mgr, name, collector, 1), IsNil)
	c.Check(affiliateIntegrationQueuedSwaps(c, ctx, k), HasLen, 0)
	c.Check(affiliateIntegrationQueuedSwaps(c, cacheCtx, k), HasLen, 1)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, collector.CacaoAmount.Uint64())
	assertNamedAffiliateBalance(c, cacheCtx, k, name.Name, 0)
	commit()
	c.Check(affiliateIntegrationQueuedSwaps(c, ctx, k), HasLen, 1)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, 0)
}

func (s *HelperSuite) TestCollectorDepositFailureRollsBackTransfer(c *C) {
	ctx, mgr, name := setupCollectorSwapExecution(c)
	k := mgr.Keeper()
	beforeAsgard := k.GetRuneBalanceOfModule(ctx, AsgardName)
	beforeCollector := k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName)
	events := ctx.EventManager().Events()
	fault := &collectorSwapFailKeeper{Keeper: k, failRead: true}
	mgr.K = fault
	index := 1
	c.Assert(addToAffiliateCollector(ctx, mgr, cosmos.NewUint(42), name, &index, AsgardName), NotNil)
	c.Check(k.GetRuneBalanceOfModule(ctx, AsgardName).Equal(beforeAsgard), Equals, true)
	c.Check(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Equal(beforeCollector), Equals, true)
	c.Check(ctx.EventManager().Events(), DeepEquals, events)
	fault.failRead = false
	c.Assert(addToAffiliateCollector(ctx, mgr, cosmos.NewUint(42), name, &index, AsgardName), IsNil)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, 42)
}
