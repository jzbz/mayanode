package mayachain

import (
	"errors"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type TestCalcKeeper struct {
	keeper.KVStoreDummy
	value map[int64]cosmos.Uint
	mimir map[string]int64
}

func (k *TestCalcKeeper) GetPool(ctx cosmos.Context, asset common.Asset) (types.Pool, error) {
	pool := NewPool()
	pool.Asset = asset
	pool.BalanceCacao = cosmos.NewUint(90527581399649)
	pool.BalanceAsset = cosmos.NewUint(1402011488988)
	return pool, nil
}

func (k *TestCalcKeeper) GetMimir(ctx cosmos.Context, key string) (int64, error) {
	val, ok := k.mimir[key]
	if !ok {
		return -1, errors.New("mimir key not set")
	}
	return val, nil
}

func (k *TestCalcKeeper) GetConfigInt64(ctx cosmos.Context, key constants.ConstantName) int64 {
	val, err := k.GetMimir(ctx, key.String())
	if val < 0 || err != nil {
		val = k.GetConstants().GetInt64Value(key)
	}
	return val
}

func (k *TestCalcKeeper) GetTxOutValue(ctx cosmos.Context, height int64) (cosmos.Uint, cosmos.Uint, error) {
	val, ok := k.value[height]
	if !ok {
		return cosmos.ZeroUint(), cosmos.ZeroUint(), nil
	}
	return val, cosmos.ZeroUint(), nil
}

func (k *TestCalcKeeper) GetSwapperClout(ctx cosmos.Context, addr common.Address) (types.SwapperClout, error) {
	return types.NewSwapperClout(addr), nil
}

// using int64 so this can also represent deltas
type ModuleBalances struct {
	Asgard  int64
	Bond    int64
	Reserve int64
	Module  int64
}

func getModuleBalances(c *C, ctx cosmos.Context, k keeper.Keeper) ModuleBalances {
	return ModuleBalances{
		Asgard:  int64(k.GetRuneBalanceOfModule(ctx, AsgardName).Uint64()),
		Bond:    int64(k.GetRuneBalanceOfModule(ctx, BondName).Uint64()),
		Reserve: int64(k.GetRuneBalanceOfModule(ctx, ReserveName).Uint64()),
		Module:  int64(k.GetRuneBalanceOfModule(ctx, ModuleName).Uint64()),
	}
}

func testAndCheckModuleBalances(c *C, ctx cosmos.Context, k keeper.Keeper, runTest func(), expDeltas ModuleBalances) {
	before := getModuleBalances(c, ctx, k)
	runTest()
	after := getModuleBalances(c, ctx, k)

	c.Assert(expDeltas.Asgard, EqualTo10Bps, after.Asgard-before.Asgard)
	c.Assert(expDeltas.Bond, EqualTo10Bps, after.Bond-before.Bond)
	c.Assert(expDeltas.Reserve, EqualTo10Bps, after.Reserve-before.Reserve)
	c.Assert(expDeltas.Module, EqualTo10Bps, after.Module-before.Module)
}
