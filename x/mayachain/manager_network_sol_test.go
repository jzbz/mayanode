package mayachain

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

type NetworkManagerSOLSuite struct{}

var _ = Suite(&NetworkManagerSOLSuite{})

const (
	solMigrateHeight = 10_000
	solMigrateRounds = 5 // ChurnMigrateRounds
)

// setupSOLMigration returns a context at the given migration round (nth) of a
// retiring vault holding sol SOL, and an active vault to migrate to.
func setupSOLMigration(c *C, nth int64, sol uint64) (cosmos.Context, *Mgrs, Vault, Vault) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(solMigrateHeight)
	c.Assert(mgr.Keeper().SaveNetworkFee(ctx, common.SOLChain, NewNetworkFee(common.SOLChain, 1, 5000)), IsNil)
	p := NewPool()
	p.Asset = common.SOLAsset
	p.Status = PoolAvailable
	p.Decimals = 9
	p.BalanceCacao = cosmos.NewUint(1000 * common.CacaoOne)
	p.BalanceAsset = cosmos.NewUint(1000 * common.One)
	p.LPUnits = cosmos.NewUint(1000 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, p), IsNil)
	FundModule(c, ctx, mgr.Keeper(), ReserveName, 1000*common.CacaoOne)

	active := NewVault(ctx.BlockHeight(), ActiveVault, AsgardVault, GetRandomPubKey(), common.Chains{common.SOLChain}.Strings(), []ChainContract{})
	active.PubKeyEddsa = GetRandomEd25519PubKey()
	c.Assert(mgr.Keeper().SetVault(ctx, active), IsNil)

	retiring := NewVault(ctx.BlockHeight(), RetiringVault, AsgardVault, GetRandomPubKey(), common.Chains{common.SOLChain}.Strings(), []ChainContract{})
	retiring.PubKeyEddsa = GetRandomEd25519PubKey()
	// FundMigrationInterval differs between builds (40 blocks on mocknet)
	interval := mgr.Keeper().GetConfigInt64(ctx, constants.FundMigrationInterval)
	retiring.StatusSince = solMigrateHeight - (nth-1)*interval
	retiring.Coins = common.Coins{common.NewCoin(common.SOLAsset, cosmos.NewUint(sol))}
	c.Assert(mgr.Keeper().SetVault(ctx, retiring), IsNil)
	return ctx, mgr, active, retiring
}

func solMigrations(c *C, ctx cosmos.Context, mgr *Mgrs) []TxOutItem {
	items, err := mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	return items
}

// The final migration round keeps the SOL rent reserve in the retiring vault;
// the 1.135 network manager would drain it below the rent-exempt minimum.
func (s *NetworkManagerSOLSuite) TestFinalRoundKeepsRentReserve(c *C) {
	reserve := common.SOLChain.DustThreshold().Uint64()

	ctx, mgr, active, retiring := setupSOLMigration(c, solMigrateRounds, 10*common.One)
	net := newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(net.migrateFunds(ctx, mgr), IsNil)
	items := solMigrations(c, ctx, mgr)
	c.Assert(items, HasLen, 1)
	c.Check(items[0].VaultPubKey.Equals(retiring.PubKey), Equals, true)
	c.Check(items[0].VaultPubKeyEddsa.Equals(retiring.PubKeyEddsa), Equals, true)
	activeAddr, err := active.GetAddress(common.SOLChain)
	c.Assert(err, IsNil)
	c.Check(items[0].ToAddress.String(), Equals, activeAddr.String())
	c.Check(items[0].Coin.Amount.Uint64(), Equals, 10*common.One-solMaxGas-reserve)

	// frozen 1.135 behaviour, for comparison: everything but the gas
	ctx, mgr, _, _ = setupSOLMigration(c, solMigrateRounds, 10*common.One)
	old := newNetworkMgrV135(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(old.migrateFunds(ctx, mgr), IsNil)
	items = solMigrations(c, ctx, mgr)
	c.Assert(items, HasLen, 1)
	c.Check(items[0].Coin.Amount.Uint64(), Equals, uint64(10*common.One-solMaxGas))
}

// Partial rounds send a share of a large vault, which leaves far more than the
// reserve, so they are unchanged.
func (s *NetworkManagerSOLSuite) TestPartialRoundUnchanged(c *C) {
	ctx, mgr, _, _ := setupSOLMigration(c, 1, 10*common.One)
	net := newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(net.migrateFunds(ctx, mgr), IsNil)
	items := solMigrations(c, ctx, mgr)
	c.Assert(items, HasLen, 1)
	c.Check(items[0].Coin.Amount.Uint64(), Equals, uint64(10*common.One/solMigrateRounds-solMaxGas))
}

// After the final round only the reserve (plus unspent gas) is left. It is
// burned from the books, the pool subsidised from the Reserve, and no
// migration is scheduled.
func (s *NetworkManagerSOLSuite) TestReserveBurnedAfterFinalRound(c *C) {
	reserve := common.SOLChain.DustThreshold().Uint64()
	left := reserve + solMaxGas - 500 // reserve + max gas - actual fee
	ctx, mgr, _, retiring := setupSOLMigration(c, solMigrateRounds+1, left)
	poolBefore, err := mgr.Keeper().GetPool(ctx, common.SOLAsset)
	c.Assert(err, IsNil)

	net := newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(net.migrateFunds(ctx, mgr), IsNil)
	c.Check(solMigrations(c, ctx, mgr), HasLen, 0)

	v, err := mgr.Keeper().GetVault(ctx, retiring.PubKey)
	c.Assert(err, IsNil)
	c.Check(v.GetCoin(common.SOLAsset).Amount.IsZero(), Equals, true)
	poolAfter, err := mgr.Keeper().GetPool(ctx, common.SOLAsset)
	c.Assert(err, IsNil)
	c.Check(poolAfter.BalanceAsset.Uint64(), Equals, poolBefore.BalanceAsset.Uint64()-left)
	c.Check(poolAfter.BalanceCacao.GT(poolBefore.BalanceCacao), Equals, true)
}

// A final round that would leave less than the reserve but has no more than
// the reserve to send waits for the burn round instead of scheduling dust.
func (s *NetworkManagerSOLSuite) TestFinalRoundSkipsWhenOnlyReserveLeft(c *C) {
	reserve := common.SOLChain.DustThreshold().Uint64()
	ctx, mgr, _, retiring := setupSOLMigration(c, solMigrateRounds, 2*reserve)
	net := newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(net.migrateFunds(ctx, mgr), IsNil)
	c.Check(solMigrations(c, ctx, mgr), HasLen, 0)
	v, err := mgr.Keeper().GetVault(ctx, retiring.PubKey)
	c.Assert(err, IsNil)
	c.Check(v.GetCoin(common.SOLAsset).Amount.Uint64(), Equals, 2*reserve)
}

// assertSOLBurned runs migrateFunds on a retiring vault past the final round
// and checks that its whole SOL balance was burned from the books, the pool
// subsidised from the Reserve, and no migration scheduled.
func assertSOLBurned(c *C, balance uint64) {
	for _, nth := range []int64{solMigrateRounds + 1, solMigrateRounds + 4} {
		ctx, mgr, _, retiring := setupSOLMigration(c, nth, balance)
		poolBefore, err := mgr.Keeper().GetPool(ctx, common.SOLAsset)
		c.Assert(err, IsNil)

		net := newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())
		c.Assert(net.migrateFunds(ctx, mgr), IsNil)
		c.Check(solMigrations(c, ctx, mgr), HasLen, 0, Commentf("balance %d, round %d", balance, nth))

		v, err := mgr.Keeper().GetVault(ctx, retiring.PubKey)
		c.Assert(err, IsNil)
		c.Check(v.GetCoin(common.SOLAsset).Amount.IsZero(), Equals, true, Commentf("balance %d, round %d", balance, nth))
		poolAfter, err := mgr.Keeper().GetPool(ctx, common.SOLAsset)
		c.Assert(err, IsNil)
		c.Check(poolAfter.BalanceAsset.Uint64(), Equals, poolBefore.BalanceAsset.Uint64()-balance, Commentf("balance %d, round %d", balance, nth))
		c.Check(poolAfter.BalanceCacao.GT(poolBefore.BalanceCacao), Equals, true, Commentf("balance %d, round %d", balance, nth))
	}
}

// A balance above the reserve plus gas but too small to send once the reserve
// is kept (here 0.0015 SOL) can never be migrated: it is burned after the
// final round, like the bare reserve, instead of blocking churn forever.
func (s *NetworkManagerSOLSuite) TestSmallBalanceBurnedAfterFinalRound(c *C) {
	assertSOLBurned(c, 150_000) // 0.0015 SOL
}

// The normal leftover (reserve plus unspent gas) plus a 0.001 SOL deposit to
// the retiring vault is in the same range and is burned too.
func (s *NetworkManagerSOLSuite) TestLeftoverPlusDepositBurnedAfterFinalRound(c *C) {
	reserve := common.SOLChain.DustThreshold().Uint64()
	assertSOLBurned(c, reserve+solMaxGas-500+100_000)
}

// The burn waits while the retiring vault still has a pending outbound.
func (s *NetworkManagerSOLSuite) TestSmallBalanceNotBurnedWithPendingOutbound(c *C) {
	ctx, mgr, _, retiring := setupSOLMigration(c, solMigrateRounds+1, 150_000+10_000)
	c.Assert(mgr.Keeper().AppendTxOut(ctx, ctx.BlockHeight(), TxOutItem{
		Chain:       common.SOLChain,
		ToAddress:   GetRandomSOLAddress(),
		VaultPubKey: retiring.PubKey,
		Coin:        common.NewCoin(common.SOLAsset, cosmos.NewUint(10_000)),
	}), IsNil)

	net := newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(net.migrateFunds(ctx, mgr), IsNil)
	c.Check(solMigrations(c, ctx, mgr), HasLen, 1) // only the pending outbound
	v, err := mgr.Keeper().GetVault(ctx, retiring.PubKey)
	c.Assert(err, IsNil)
	c.Check(v.GetCoin(common.SOLAsset).Amount.Uint64(), Equals, uint64(160_000))
}
