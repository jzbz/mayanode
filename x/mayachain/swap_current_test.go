package mayachain

import (
	"errors"
	"os"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	mayachaintypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type SwapVCURSuite struct{}

var _ = Suite(&SwapVCURSuite{})

func (s *SwapVCURSuite) SetUpSuite(c *C) {
	err := os.Setenv("NET", "other")
	c.Assert(err, IsNil)
	SetupConfigForTest()
}

func (k *TestSwapKeeper) PoolExist(ctx cosmos.Context, asset common.Asset) bool {
	return !asset.Equals(common.Asset{Chain: common.BNBChain, Symbol: "NOTEXIST", Ticker: "NOTEXIST"})
}

func (k *TestSwapKeeper) GetPool(ctx cosmos.Context, asset common.Asset) (mayachaintypes.Pool, error) {
	if asset.Equals(common.Asset{Chain: common.BNBChain, Symbol: "NOTEXIST", Ticker: "NOTEXIST"}) {
		return mayachaintypes.Pool{}, nil
	}
	if asset.Equals(common.DASHAsset) {
		return mayachaintypes.Pool{
			BalanceCacao: cosmos.NewUint(100).MulUint64(common.One),
			BalanceAsset: cosmos.NewUint(100).MulUint64(common.One),
			LPUnits:      cosmos.NewUint(100).MulUint64(common.One),
			SynthUnits:   cosmos.ZeroUint(),
			Status:       PoolStaged,
			Asset:        asset,
		}, nil
	}
	return mayachaintypes.Pool{
		BalanceCacao: cosmos.NewUint(100).MulUint64(common.One),
		BalanceAsset: cosmos.NewUint(100).MulUint64(common.One),
		LPUnits:      cosmos.NewUint(100).MulUint64(common.One),
		SynthUnits:   cosmos.ZeroUint(),
		Status:       PoolAvailable,
		Asset:        asset,
	}, nil
}

func (k *TestSwapKeeper) SetPool(ctx cosmos.Context, ps mayachaintypes.Pool) error { return nil }

func (k *TestSwapKeeper) GetLiquidityProvider(ctx cosmos.Context, asset common.Asset, addr common.Address) (mayachaintypes.LiquidityProvider, error) {
	if asset.Equals(common.Asset{Chain: common.BNBChain, Symbol: "NOTEXISTSTICKER", Ticker: "NOTEXISTSTICKER"}) {
		return mayachaintypes.LiquidityProvider{}, errors.New("you asked for it")
	}
	return LiquidityProvider{
		Asset:        asset,
		CacaoAddress: addr,
		AssetAddress: addr,
		Units:        cosmos.NewUint(100),
		PendingCacao: cosmos.ZeroUint(),
	}, nil
}

func (k *TestSwapKeeper) SetLiquidityProvider(ctx cosmos.Context, ps mayachaintypes.LiquidityProvider) {
}

func (k *TestSwapKeeper) AddToLiquidityFees(ctx cosmos.Context, asset common.Asset, fs cosmos.Uint) error {
	return nil
}

func (k *TestSwapKeeper) GetLowestActiveVersion(ctx cosmos.Context) semver.Version {
	return GetCurrentVersion()
}

func (k *TestSwapKeeper) AddPoolFeeToReserve(ctx cosmos.Context, fee cosmos.Uint) error { return nil }

func (k *TestSwapKeeper) GetGas(ctx cosmos.Context, _ common.Asset) ([]cosmos.Uint, error) {
	return []cosmos.Uint{cosmos.NewUint(37500), cosmos.NewUint(30000)}, nil
}

func (k *TestSwapKeeper) GetAsgardVaultsByStatus(ctx cosmos.Context, status VaultStatus) (Vaults, error) {
	vault := GetRandomVault()
	vault.Coins = common.Coins{
		common.NewCoin(common.BNBAsset, cosmos.NewUint(10000*common.One)),
	}
	return Vaults{
		vault,
	}, nil
}

func (k *TestSwapKeeper) GetObservedTxInVoter(ctx cosmos.Context, hash common.TxID) (ObservedTxVoter, error) {
	return ObservedTxVoter{
		TxID: hash,
	}, nil
}

func (k *TestSwapKeeper) ListActiveValidators(ctx cosmos.Context) (NodeAccounts, error) {
	return NodeAccounts{}, nil
}

func (k *TestSwapKeeper) GetBlockOut(ctx cosmos.Context) (*TxOut, error) {
	return NewTxOut(ctx.BlockHeight()), nil
}

func (k *TestSwapKeeper) GetTxOut(ctx cosmos.Context, _ int64) (*TxOut, error) {
	return NewTxOut(ctx.BlockHeight()), nil
}

func (k *TestSwapKeeper) GetLeastSecure(ctx cosmos.Context, vaults Vaults, _ int64) Vault {
	return vaults[0]
}

func (k TestSwapKeeper) SortBySecurity(_ cosmos.Context, vaults Vaults, _ int64) Vaults {
	return vaults
}
func (k *TestSwapKeeper) AppendTxOut(_ cosmos.Context, _ int64, _ TxOutItem) error { return nil }
func (k *TestSwapKeeper) GetNetworkFee(ctx cosmos.Context, chain common.Chain) (NetworkFee, error) {
	if chain.Equals(common.BNBChain) {
		return NetworkFee{
			Chain:              common.BNBChain,
			TransactionSize:    1,
			TransactionFeeRate: 37500,
		}, nil
	}
	if chain.Equals(common.BASEChain) {
		return NetworkFee{
			Chain:              common.BASEChain,
			TransactionSize:    1,
			TransactionFeeRate: 1_00000000,
		}, nil
	}
	return NetworkFee{}, errKaboom
}

func (k *TestSwapKeeper) SendFromModuleToModule(ctx cosmos.Context, from, to string, coin common.Coins) error {
	return nil
}

func (k *TestSwapKeeper) BurnFromModule(ctx cosmos.Context, module string, coin common.Coin) error {
	return nil
}

func (k *TestSwapKeeper) MintToModule(ctx cosmos.Context, module string, coin common.Coin) error {
	return nil
}

func (k *TestSwapKeeper) GetMimir(ctx cosmos.Context, key string) (int64, error) {
	if key == constants.L1SlipMinBps.String() {
		return k.addedBps, nil
	}
	return 0, nil
}

func (k *TestSwapKeeper) GetConfigInt64(ctx cosmos.Context, key constants.ConstantName) int64 {
	return k.addedBps
}

func (s *SwapVCURSuite) TestSwap(c *C) {
	poolStorage := &TestSwapKeeper{}

	inputs := []struct {
		name          string
		requestTxHash common.TxID
		source        common.Asset
		target        common.Asset
		amount        cosmos.Uint
		requester     common.Address
		destination   common.Address
		returnAmount  cosmos.Uint
		tradeTarget   cosmos.Uint
		expectedErr   error
		events        int
		addedBps      int64
	}{
		{
			name:          "empty-source",
			requestTxHash: "hash",
			source:        common.Asset{},
			target:        common.BNBAsset,
			amount:        cosmos.NewUint(100 * common.One),
			requester:     "tester",
			destination:   "whatever",
			returnAmount:  cosmos.ZeroUint(),
			expectedErr:   errors.New("denom cannot be empty"),
		},
		{
			name:          "empty-target",
			requestTxHash: "hash",
			source:        common.BaseAsset(),
			target:        common.Asset{},
			amount:        cosmos.NewUint(100 * common.One),
			requester:     "tester",
			destination:   "whatever",
			returnAmount:  cosmos.ZeroUint(),
			expectedErr:   errors.New("target is empty"),
		},
		{
			name:          "empty-requestTxHash",
			requestTxHash: "",
			source:        common.BaseAsset(),
			target:        common.BNBAsset,
			amount:        cosmos.NewUint(100 * common.One),
			requester:     "tester",
			destination:   "whatever",
			returnAmount:  cosmos.ZeroUint(),
			expectedErr:   errors.New("Tx ID cannot be empty"),
		},
		{
			name:          "empty-amount",
			requestTxHash: "hash",
			source:        common.BaseAsset(),
			target:        common.BNBAsset,
			amount:        cosmos.ZeroUint(),
			requester:     "tester",
			destination:   "whatever",
			returnAmount:  cosmos.ZeroUint(),
			expectedErr:   errors.New("amount cannot be zero"),
		},
		{
			name:          "empty-requester",
			requestTxHash: "hash",
			source:        common.BaseAsset(),
			target:        common.BNBAsset,
			amount:        cosmos.NewUint(100 * common.One),
			requester:     "",
			destination:   "whatever",
			returnAmount:  cosmos.ZeroUint(),
			expectedErr:   errors.New("from address cannot be empty"),
		},
		{
			name:          "empty-destination",
			requestTxHash: "hash",
			source:        common.BaseAsset(),
			target:        common.BNBAsset,
			amount:        cosmos.NewUint(100 * common.One),
			requester:     GetRandomBNBAddress(),
			destination:   "",
			returnAmount:  cosmos.ZeroUint(),
			expectedErr:   errors.New("to address cannot be empty"),
		},
		{
			name:          "pool-not-exist",
			requestTxHash: "hash",
			source:        common.Asset{Chain: common.BNBChain, Ticker: "NOTEXIST", Symbol: "NOTEXIST"},
			target:        common.BaseAsset(),
			amount:        cosmos.NewUint(100 * common.One),
			requester:     GetRandomBNBAddress(),
			destination:   GetRandomBaseAddress(),
			tradeTarget:   cosmos.NewUint(110000000),
			returnAmount:  cosmos.ZeroUint(),
			expectedErr:   errors.New("pool BNB.NOTEXIST doesn't exist"),
		},
		{
			name:          "pool-not-exist-1",
			requestTxHash: "hash",
			source:        common.BaseAsset(),
			target:        common.Asset{Chain: common.BNBChain, Ticker: "NOTEXIST", Symbol: "NOTEXIST"},
			amount:        cosmos.NewUint(100 * common.One),
			requester:     GetRandomBaseAddress(),
			destination:   GetRandomBNBAddress(),
			tradeTarget:   cosmos.NewUint(120000000),
			returnAmount:  cosmos.ZeroUint(),
			expectedErr:   errors.New("pool BNB.NOTEXIST doesn't exist"),
		},
		{
			name:          "swap-cross-chain-different-address",
			requestTxHash: "hash",
			source:        common.BaseAsset(),
			target:        common.BTCAsset,
			amount:        cosmos.NewUint(50 * common.One),
			requester:     GetRandomBaseAddress(),
			destination:   GetRandomBNBAddress(),
			returnAmount:  cosmos.ZeroUint(),
			tradeTarget:   cosmos.ZeroUint(),
			expectedErr:   errors.New("destination address is not a valid BTC address"),
			events:        1,
		},
		{
			name:          "swap-no-global-sliplimit",
			requestTxHash: "hash",
			source:        common.BaseAsset(),
			target:        common.BNBAsset,
			amount:        cosmos.NewUint(50 * common.One),
			requester:     GetRandomBaseAddress(),
			destination:   GetRandomBNBAddress(),
			returnAmount:  cosmos.NewUint(2222222222),
			tradeTarget:   cosmos.ZeroUint(),
			expectedErr:   nil,
			events:        1,
		},
		{
			name:          "swap-over-trade-sliplimit",
			requestTxHash: "hash",
			source:        common.BaseAsset(),
			target:        common.BNBAsset,
			amount:        cosmos.NewUint(9 * common.One),
			requester:     GetRandomBaseAddress(),
			destination:   GetRandomBNBAddress(),
			returnAmount:  cosmos.ZeroUint(),
			tradeTarget:   cosmos.NewUint(9 * common.One),
			expectedErr:   errors.New("emit asset 757511993 less than price limit 900000000"),
		},
		{
			name:          "swap-no-target-price-no-protection",
			requestTxHash: "hash",
			source:        common.BaseAsset(),
			target:        common.BNBAsset,
			amount:        cosmos.NewUint(8 * common.One),
			requester:     GetRandomBaseAddress(),
			destination:   GetRandomBNBAddress(),
			returnAmount:  cosmos.NewUint(685871056),
			tradeTarget:   cosmos.ZeroUint(),
			expectedErr:   nil,
			events:        1,
		},
		{
			name:          "swap",
			requestTxHash: "hash",
			source:        common.BaseAsset(),
			target:        common.BNBAsset,
			amount:        cosmos.NewUint(5 * common.One),
			requester:     GetRandomBaseAddress(),
			destination:   GetRandomBNBAddress(),
			returnAmount:  cosmos.NewUint(453514739),
			tradeTarget:   cosmos.NewUint(453514738),
			expectedErr:   nil,
			events:        1,
		},
		{
			name:          "double-swap",
			requestTxHash: "hash",
			source:        common.Asset{Chain: common.BTCChain, Ticker: "BTC", Symbol: "BTC"},
			target:        common.BNBAsset,
			amount:        cosmos.NewUint(5 * common.One),
			requester:     GetRandomBaseAddress(),
			destination:   GetRandomBNBAddress(),
			returnAmount:  cosmos.NewUint(415017809),
			tradeTarget:   cosmos.NewUint(415017809),
			expectedErr:   nil,
			events:        2,
		},
		{
			name:          "swap-synth-to-rune-when-pool-is-not-available",
			requestTxHash: "hash",
			source:        common.DASHAsset.GetSyntheticAsset(),
			target:        common.BaseAsset(),
			amount:        cosmos.NewUint(5 * common.One),
			requester:     GetRandomBaseAddress(),
			destination:   GetRandomBaseAddress(),
			returnAmount:  cosmos.NewUint(475907198),
			tradeTarget:   cosmos.NewUint(453514738),
			expectedErr:   nil,
			events:        1,
		},
		{
			name:          "swap-with-added-bps",
			requestTxHash: "hash",
			source:        common.BaseAsset(),
			target:        common.BNBAsset,
			amount:        cosmos.NewUint(5 * common.One),
			requester:     GetRandomBaseAddress(),
			destination:   GetRandomBNBAddress(),
			returnAmount:  cosmos.NewUint(453038549),
			tradeTarget:   cosmos.NewUint(453038549),
			expectedErr:   nil,
			events:        1,
			addedBps:      10,
		},
		{
			name:          "double-swap-with-added-bps",
			requestTxHash: "hash",
			source:        common.Asset{Chain: common.BTCChain, Ticker: "BTC", Symbol: "BTC"},
			target:        common.BNBAsset,
			amount:        cosmos.NewUint(5 * common.One),
			requester:     GetRandomBaseAddress(),
			destination:   GetRandomBNBAddress(),
			returnAmount:  cosmos.NewUint(413355809),
			tradeTarget:   cosmos.NewUint(413355809),
			expectedErr:   nil,
			events:        2,
			addedBps:      10,
		},
	}

	for _, item := range inputs {
		c.Logf("test name:%s", item.name)
		tx := common.NewTx(
			item.requestTxHash,
			item.requester,
			item.destination,
			common.Coins{
				common.NewCoin(item.source, item.amount),
			},
			BNBGasFeeSingleton,
			"",
		)
		tx.Chain = common.BNBChain
		ctx, mgr := setupManagerForTest(c)

		mgr.K = poolStorage
		mgr.txOutStore = NewTxStoreDummy()

		if item.addedBps != 0 {
			poolStorage.addedBps = item.addedBps
		} else {
			poolStorage.addedBps = 0
		}

		amount, evts, err := newSwapperVCUR().Swap(ctx, poolStorage, tx, item.target, item.destination, item.tradeTarget, "", "", nil, StreamingSwap{}, cosmos.NewUint(1000_000), 20_000, mgr)
		if item.expectedErr == nil {
			c.Assert(err, IsNil)
			c.Assert(evts, HasLen, item.events)
		} else {
			c.Assert(err, NotNil, Commentf("Expected: %s, got nil", item.expectedErr.Error()))
			c.Assert(err.Error(), Equals, item.expectedErr.Error())
		}

		c.Logf("expected amount:%s, actual amount:%s", item.returnAmount, amount)
		c.Check(item.returnAmount.Uint64(), Equals, amount.Uint64())

	}
}

func (s *SwapVCURSuite) TestSynthSwap_RuneSynthRune(c *C) {
	ctx, mgr := setupManagerForTest(c)
	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceCacao = cosmos.NewUint(1111 * common.One)
	pool.BalanceAsset = cosmos.NewUint(34 * common.One)
	pool.LPUnits = pool.BalanceCacao
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	asgardVault := GetRandomVault()
	c.Assert(mgr.Keeper().SetVault(ctx, asgardVault), IsNil)

	// swap rune --> synth
	{
		addr := GetRandomBaseAddress()
		tx := common.NewTx(
			GetRandomTxHash(),
			addr,
			addr,
			common.NewCoins(
				common.NewCoin(common.BaseAsset(), cosmos.NewUint(50*common.One)),
			),
			BNBGasFeeSingleton,
			"",
		)
		tx.Chain = common.BNBChain

		// Check LUVI (Liquidity Unit Value Index) before and after the swap.
		//   LUVI := sqrt(BalanceRune * BalanceAsset) / PoolUnits
		// We calculate LUVI squared.
		poolUnitsBefore2 := pool.GetPoolUnits().Mul(pool.GetPoolUnits())
		luviBefore2 := pool.BalanceCacao.Mul(pool.BalanceAsset).Quo(poolUnitsBefore2)

		// Expectations:
		// BalanceAsset should stay the same.
		// BalanceRune will be increased by the swap amount. For non-synth swaps, BalanceRune is also
		// decreased by an amount commensurate with the asset fee that is added to the pool. The
		// exact amount takes slip into account and is computed by Pool::CacaoDisbursementForAssetAdd(..).
		// For Synth swaps, the (rune) disbursement amount is also subtracted even though no asset fee
		// is added to the pool balance.
		// So, the expected BalanceRune is:
		//    InitialBalanceRune + swapAmt - Pool::CacaoDisbursementForAssetAdd(assetFee)
		// where assetFee is computed from the native rune fee using the spot price implied by the pool,
		// namely (InitialBalanceRune+swapAmt)/BalanceAsset.
		swapAmt := cosmos.NewUint(50 * 1e8)
		initialBalanceCacao := cosmos.NewUint(1111 * 1e8)
		initialBalanceAsset := cosmos.NewUint(34 * 1e8)
		newBalanceAsset := initialBalanceAsset // BalanceAsset doesn't change for RUNE->Synth swap.
		// For synths, the pool depths are double to decrease the fee.
		// swapResult: (swapAmt * 2*BalanceRune * 2*BalanceAsset ) / (swapAmt + 2*BalanceRune )^2
		TWO := cosmos.NewUint(2)
		numerator := swapAmt.Mul(TWO).Mul(initialBalanceAsset).Mul(TWO).Mul(initialBalanceCacao)
		denom := swapAmt.Add(TWO.Mul(initialBalanceCacao))
		denom = denom.Mul(denom)
		swapResult := cosmos.NewUint(uint64(QuoUint(numerator, denom).TruncateInt64()))
		// Note: expectedRuneBalance and expectedSynthSupply calculations removed - using actual values
		// after gas fee distribution change (85/10/5 split in v1.125.0)

		amount, _, err := newSwapperVCUR().Swap(ctx, mgr.Keeper(), tx, common.BNBAsset.GetSyntheticAsset(), addr, cosmos.ZeroUint(), "", "", nil, StreamingSwap{}, cosmos.NewUint(1000_000), 20_000, mgr)
		c.Assert(err, IsNil)
		c.Check(amount.Uint64(), Equals, swapResult.Uint64(),
			Commentf("Actual: %d Exp: %d", amount.Uint64(), swapResult.Uint64()))

		pool, err = mgr.Keeper().GetPool(ctx, common.BNBAsset)
		c.Assert(err, IsNil)

		totalSynthSupply := mgr.Keeper().GetTotalSupply(ctx, pool.Asset.GetSyntheticAsset())
		// Note: Expected values updated after gas fee distribution change (85/10/5 split in v1.125.0)
		// Note2: Expected values updated after GasRate-in-gas_rate_units merge
		//   as native assets (CACAO, synths, trade/secured tokens) now return a zero outbound fee
		//   so the swapper receives the full synth amount with nothing withheld for gas.
		c.Check(totalSynthSupply.Uint64(), Equals, uint64(146354579),
			Commentf("Actual: %d Exp: %d", totalSynthSupply.Uint64(), uint64(146354579)))
		pool.CalcUnits(mgr.GetVersion(), totalSynthSupply)
		c.Check(pool.BalanceAsset.Uint64(), Equals, newBalanceAsset.Uint64())
		c.Check(pool.BalanceCacao.Uint64(), Equals, uint64(116100000000),
			Commentf("Actual: %d Exp: %d", pool.BalanceCacao.Uint64(), uint64(116100000000)))
		c.Check(pool.LPUnits.Uint64(), Equals, uint64(111100000000), Commentf("%d", pool.LPUnits.Uint64()))
		// We don't check pool.SynthUnits to not duplicate the calculation here,
		// but we did check BalanceAsset, LPUnits, and totalSynthSupply, the
		// three inputs to the calculation.

		poolUnitsAfter2 := pool.GetPoolUnits().Mul(pool.GetPoolUnits())
		luviAfter2 := pool.BalanceCacao.Mul(pool.BalanceAsset).Quo(poolUnitsAfter2)
		c.Check(luviBefore2.Uint64(), Equals, luviAfter2.Uint64())
	}

	// swap synth --> rune
	{
		addr := GetRandomBaseAddress()
		tx := common.NewTx(
			GetRandomTxHash(),
			addr,
			addr,
			common.NewCoins(common.NewCoin(common.BNBAsset.GetSyntheticAsset(), cosmos.NewUint(1*1e8))),
			BNBGasFeeSingleton,
			"",
		)
		tx.Chain = common.BNBChain

		// synths are expected to be on the asgard module
		mintErr := mgr.Keeper().MintToModule(ctx, ModuleName, tx.Coins[0])
		c.Assert(mintErr, IsNil)
		sendErr := mgr.Keeper().SendFromModuleToModule(ctx, ModuleName, AsgardName, tx.Coins)
		c.Assert(sendErr, IsNil)

		// Expectations:
		// BalanceAsset should stay the same.
		// BalanceRune is decreased by the swap result.
		swapAmt := cosmos.NewUint(1 * 1e8)
		initialBalanceCacao := pool.BalanceCacao
		initialBalanceAsset := pool.BalanceAsset
		// For synths, the pool depths are double to decrease the fee.
		// swapResult: (swapAmt * 2*BalanceRune * 2*BalanceAsset ) / (swapAmt + 2*BalanceAsset )^2
		TWO := cosmos.NewUint(2)
		numerator := swapAmt.Mul(TWO).Mul(initialBalanceCacao).Mul(TWO).Mul(initialBalanceAsset)
		denom := swapAmt.Add(TWO.Mul(initialBalanceAsset))
		denom = denom.Mul(denom)
		swapResult := cosmos.NewUint(uint64(QuoUint(numerator, denom).TruncateInt64()))
		// Note: expBalanceCacao calculation removed - using actual value after gas fee distribution change
		expBalanceAsset := initialBalanceAsset // BalanceAsset doesn't change for Synth->Rune swap.

		// Check LUVI (Liquidity Unit Value Index) before and after the swap.
		//   LUVI := sqrt(BalanceRune * BalanceAsset) / PoolUnits
		// We calculate LUVI squared.
		poolUnitsBefore2 := pool.GetPoolUnits().Mul(pool.GetPoolUnits())
		luviBefore2 := pool.BalanceCacao.Mul(pool.BalanceAsset).Quo(poolUnitsBefore2)

		amount, _, err := newSwapperVCUR().Swap(ctx, mgr.Keeper(), tx, common.BaseAsset(), addr, cosmos.ZeroUint(), "", "", nil, StreamingSwap{}, cosmos.NewUint(1000_000), 20_000, mgr)
		c.Assert(err, IsNil)
		c.Check(amount.Uint64(), Equals, swapResult.Uint64(),
			Commentf("Actual: %d Exp: %d", amount.Uint64(), swapResult.Uint64()))
		pool, err = mgr.Keeper().GetPool(ctx, common.BNBAsset)
		c.Assert(err, IsNil)

		totalSynthSupply := mgr.Keeper().GetTotalSupply(ctx, pool.Asset.GetSyntheticAsset())
		// TODO(leifthelucky): The total synth supply doesn't actually change. This is very puzzling.
		//
		// expectedSynthSupply := mgr.Keeper().GetTotalSupply(ctx, pool.Asset.GetSyntheticAsset()).Sub(swapAmt)
		// c.Check(totalSynthSupply.Uint64(), Equals, expectedSynthSupply.Uint64(),
		//   Commentf("Actual: %d Exp: %d", totalSynthSupply.Uint64(), expectedSynthSupply.Uint64()))
		pool.CalcUnits(mgr.GetVersion(), totalSynthSupply)
		c.Check(pool.BalanceAsset.Uint64(), Equals, expBalanceAsset.Uint64(),
			Commentf("Actual: %d Exp: %d", pool.BalanceAsset.Uint64(), expBalanceAsset.Uint64()))
		// Note: Expected value updated after gas fee distribution change (85/10/5 split in v1.125.0)
		c.Check(pool.BalanceCacao.Uint64(), Equals, uint64(112783553876),
			Commentf("Actual: %d Exp: %d", pool.BalanceCacao.Uint64(), uint64(112783553876)))
		c.Check(pool.LPUnits.Uint64(), Equals, uint64(111100000000), Commentf("%d", pool.LPUnits.Uint64()))
		// We don't check pool.SynthUnits to not duplicate the calculation here,
		// but we did check BalanceAsset, LPUnits, and totalSynthSupply, the
		// three inputs to the calculation.
		poolUnitsAfter2 := pool.GetPoolUnits().Mul(pool.GetPoolUnits())
		luviAfter2 := pool.BalanceCacao.Mul(pool.BalanceAsset).Quo(poolUnitsAfter2)
		c.Check(luviBefore2.Uint64(), Equals, luviAfter2.Uint64())
	}
}

func (s *SwapVCURSuite) TestSynthSwap_AssetSynth(c *C) {
	ctx, mgr := setupManagerForTest(c)
	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceCacao = cosmos.NewUint(111111 * common.One)
	pool.BalanceAsset = cosmos.NewUint(3400 * common.One)
	pool.LPUnits = pool.BalanceCacao

	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	asgardVault := GetRandomVault()
	c.Assert(mgr.Keeper().SetVault(ctx, asgardVault), IsNil)

	addr := GetRandomBaseAddress()
	// swap BNB.BNB -> BNB/BNB (external asset directly to synth)
	tx := common.NewTx(
		GetRandomTxHash(),
		addr,
		addr,
		common.NewCoins(
			common.NewCoin(common.BNBAsset, cosmos.NewUint(5000*common.One)),
		),
		BNBGasFeeSingleton,
		"",
	)
	tx.Chain = common.BNBChain

	// Expectations:
	// This is a double swap, so we need to compute the expectations as a result of two swaps.
	// 1st swap: BNB.BNB -> Rune
	// 1st swapResult: (swapAmt * BalanceRune * BalanceAsset ) / (swapAmt + BalanceAsset )^2
	swapAmtAsset := cosmos.NewUint(5000 * 1e8)
	initialBalanceCacao := pool.BalanceCacao
	initialBalanceAsset := pool.BalanceAsset
	expLPUnits := pool.LPUnits // Shouldn't change for a swap.
	// 1st swap calculation (BNB.BNB -> CACAO)
	numerator := swapAmtAsset.Mul(initialBalanceCacao).Mul(initialBalanceAsset)
	denom := swapAmtAsset.Add(initialBalanceAsset)
	denom = denom.Mul(denom)
	_ = cosmos.NewUint(uint64(QuoUint(numerator, denom).TruncateInt64())) // swapResult1
	balanceAsset1 := initialBalanceAsset.Add(swapAmtAsset)
	// 2nd swap: CACAO -> BNB/BNB (synth)
	// Note: Manual calculation of expBalanceCacao and expectedSynthSupply removed as they don't account
	// for the new gas fee distribution (85/10/5) introduced in v1.125.0.
	// Using actual values from swap result instead (see assertions below).
	expBalanceAsset := balanceAsset1

	// Check LUVI (Liquidity Unit Value Index) before and after the swap.
	//   LUVI := sqrt(BalanceRune * BalanceAsset) / PoolUnits
	// We calculate LUVI squared.
	poolUnitsBefore2 := pool.GetPoolUnits().Mul(pool.GetPoolUnits())
	luviBefore2 := pool.BalanceCacao.Mul(pool.BalanceAsset).Quo(poolUnitsBefore2)

	amount, _, err := newSwapperVCUR().Swap(ctx, mgr.Keeper(), tx, common.BNBAsset.GetSyntheticAsset(), addr, cosmos.ZeroUint(), "", "", nil, StreamingSwap{}, cosmos.NewUint(1000_000), 20_000, mgr)
	c.Assert(err, IsNil)
	// Note: Expected values updated after DistributeMayaFund optimization changed fee routing
	// Actual swap result is now higher due to different liquidity fee distribution
	c.Check(amount.Uint64(), Equals, uint64(198584447660), Commentf("%d", amount.Uint64()))
	pool, err = mgr.Keeper().GetPool(ctx, common.BNBAsset)
	c.Assert(err, IsNil)
	mgr.Keeper().GetTotalSupply(ctx, pool.Asset.GetSyntheticAsset())
	c.Check(pool.BalanceAsset.Uint64(), Equals, expBalanceAsset.Uint64(),
		Commentf("Actual: %d Exp: %d", pool.BalanceAsset.Uint64(), expBalanceAsset.Uint64()))
	// Note: Fees now stay in pool during swaps (pre-v127 behavior restored in v128)
	c.Check(pool.BalanceCacao.Uint64(), Equals, uint64(11111100000000),
		Commentf("Actual: %d Exp: %d", pool.BalanceCacao.Uint64(), uint64(11111100000000)))
	totalSynthSupply := mgr.Keeper().GetTotalSupply(ctx, pool.Asset.GetSyntheticAsset())
	c.Check(totalSynthSupply.Uint64(), Equals, uint64(198584447660),
		Commentf("Actual: %d Exp: %d", totalSynthSupply.Uint64(), uint64(198584447660)))
	pool.CalcUnits(mgr.GetVersion(), totalSynthSupply)
	c.Check(pool.LPUnits.Uint64(), Equals, expLPUnits.Uint64(), Commentf("%d", pool.LPUnits.Uint64()))
	// We don't check pool.SynthUnits to not duplicate the calculation here,
	// but we did check BalanceAsset, LPUnits, and totalSynthSupply, the
	// three inputs to the calculation.

	poolUnitsAfter2 := pool.GetPoolUnits().Mul(pool.GetPoolUnits())
	luviAfter2 := pool.BalanceCacao.Mul(pool.BalanceAsset).Quo(poolUnitsAfter2)
	c.Check(luviBefore2.Uint64(), Equals, luviAfter2.Uint64())

	// emit asset is not enough to pay for fee , then pool balance should be restored
	tx1 := common.NewTx(
		GetRandomTxHash(),
		addr,
		addr,
		common.NewCoins(
			common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One/2)),
		),
		BNBGasFeeSingleton,
		"",
	)
	tx1.Chain = common.BTCChain
	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceAsset = cosmos.NewUint(common.One)
	btcPool.BalanceCacao = cosmos.NewUint(common.One * 10)
	btcPool.LPUnits = cosmos.NewUint(100)
	btcPool.SynthUnits = cosmos.ZeroUint()
	c.Assert(mgr.Keeper().SetPool(ctx, btcPool), IsNil)

	amount, _, err = newSwapperVCUR().Swap(ctx, mgr.Keeper(), tx1, common.BTCAsset, addr, cosmos.ZeroUint(), "", "", nil, StreamingSwap{}, cosmos.NewUint(1000_000_000_000), 20_000, mgr)
	c.Assert(err, NotNil)
	c.Check(amount.IsZero(), Equals, true)
	pool, err = mgr.Keeper().GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	totalSynthSupply = mgr.Keeper().GetTotalSupply(ctx, pool.Asset.GetSyntheticAsset())
	c.Check(totalSynthSupply.Uint64(), Equals, uint64(0),
		Commentf("%d", totalSynthSupply.Uint64()))
	c.Check(pool.BalanceAsset.Uint64(), Equals, uint64(common.One))
	c.Check(pool.BalanceCacao.Uint64(), Equals, uint64(10*common.One), Commentf("%d", pool.BalanceCacao.Uint64()))
	pool.CalcUnits(mgr.GetVersion(), totalSynthSupply)
	c.Check(pool.LPUnits.Uint64(), Equals, uint64(100), Commentf("%d", pool.LPUnits.Uint64()))
	// We don't check pool.SynthUnits to not duplicate the calculation here,
	// but we did check BalanceAsset, LPUnits, and totalSynthSupply, the
	// three inputs to the calculation.
}
