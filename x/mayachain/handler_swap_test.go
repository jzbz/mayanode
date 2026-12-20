package mayachain

import (
	"errors"
	"fmt"
	"strings"

	"github.com/blang/semver"
	se "github.com/cosmos/cosmos-sdk/types/errors"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

type HandlerSwapSuite struct{}

var _ = Suite(&HandlerSwapSuite{})

type TestSwapHandleKeeper struct {
	keeper.KVStoreDummy
	pools             map[common.Asset]Pool
	activeNodeAccount NodeAccount
	synthSupply       cosmos.Uint
	mimir             map[string]int64
}

func (k *TestSwapHandleKeeper) GetConfigInt64(ctx cosmos.Context, key constants.ConstantName) int64 {
	val, _ := k.GetMimir(ctx, key.String())
	return val
}

func (k *TestSwapHandleKeeper) PoolExist(_ cosmos.Context, asset common.Asset) bool {
	asset = asset.GetLayer1Asset()
	_, ok := k.pools[asset]
	return ok
}

func (k *TestSwapHandleKeeper) GetPool(_ cosmos.Context, asset common.Asset) (Pool, error) {
	asset = asset.GetLayer1Asset()
	if pool, ok := k.pools[asset]; ok {
		return pool, nil
	}
	pool := NewPool()
	pool.Asset = asset
	return pool, nil
}

func (k *TestSwapHandleKeeper) GetPools(_ cosmos.Context) (pools Pools, err error) {
	for _, v := range k.pools {
		pools = append(pools, v)
	}
	return
}

func (k *TestSwapHandleKeeper) SetPool(_ cosmos.Context, pool Pool) error {
	asset := pool.Asset.GetLayer1Asset()
	k.pools[asset] = pool
	return nil
}

// IsActiveObserver see whether it is an active observer
func (k *TestSwapHandleKeeper) IsActiveObserver(_ cosmos.Context, addr cosmos.AccAddress) bool {
	return k.activeNodeAccount.NodeAddress.Equals(addr)
}

func (k *TestSwapHandleKeeper) GetNodeAccount(_ cosmos.Context, addr cosmos.AccAddress) (NodeAccount, error) {
	if k.activeNodeAccount.NodeAddress.Equals(addr) {
		return k.activeNodeAccount, nil
	}
	return NodeAccount{}, errors.New("not exist")
}

func (k *TestSwapHandleKeeper) AddToLiquidityFees(_ cosmos.Context, _ common.Asset, _ cosmos.Uint) error {
	return nil
}

func (k *TestSwapHandleKeeper) SendFromModuleToModule(_ cosmos.Context, _, _ string, _ common.Coins) error {
	return nil
}

func (k *TestSwapHandleKeeper) MintToModule(_ cosmos.Context, _ string, _ common.Coin) error {
	return nil
}

func (k *TestSwapHandleKeeper) GetTotalSupply(_ cosmos.Context, _ common.Asset) cosmos.Uint {
	return k.synthSupply
}

func (k *TestSwapHandleKeeper) GetMimir(ctx cosmos.Context, key string) (int64, error) {
	return k.mimir[key], nil
}

func (s *HandlerSwapSuite) TestValidation(c *C) {
	ctx, mgr := setupManagerForTest(c)
	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	pools := make(map[common.Asset]Pool)
	pools[pool.Asset] = pool
	keeper := &TestSwapHandleKeeper{
		pools:             pools,
		activeNodeAccount: GetRandomValidatorNode(NodeActive),
		synthSupply:       cosmos.ZeroUint(),
		mimir:             make(map[string]int64),
	}

	keeper.mimir[constants.MaxSynthPerPoolDepth.String()] = 5000

	mgr.K = keeper
	mgr.txOutStore = NewTxStoreDummy()

	handler := NewSwapHandler(mgr)

	txID := GetRandomTxHash()
	signerBNBAddr := GetRandomBNBAddress()
	observerAddr := keeper.activeNodeAccount.NodeAddress
	tx := common.NewTx(
		txID,
		signerBNBAddr,
		signerBNBAddr,
		common.Coins{
			common.NewCoin(common.BaseAsset(), cosmos.NewUint(common.One*100)),
		},
		BNBGasFeeSingleton,
		"",
	)
	msg := NewMsgSwap(tx, common.BNBAsset.GetSyntheticAsset(), GetRandomBaseAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, observerAddr)
	err := handler.validate(ctx, *msg)
	c.Assert(err, IsNil)

	// bad aggregator reference
	msg.Aggregator = "zzzzzz"
	c.Assert(handler.validate(ctx, *msg), NotNil)

	// check that minting synths halts after hitting pool limit
	keeper.synthSupply = cosmos.NewUint(common.One * 200)
	mgr.K = keeper
	err = handler.validate(ctx, *msg)
	c.Assert(err, NotNil)
}

func (s *HandlerSwapSuite) TestValidationWithStreamingSwap(c *C) {
	ctx, mgr := setupManagerForTest(c)
	mgr.Keeper().SetMimir(ctx, "MaxStreamingSwapLength", 3850)
	mgr.Keeper().SetMimir(ctx, "MinBPStreamingSwap", 4)
	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
	mgr.txOutStore = NewTxStoreDummy()

	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	handler := NewSwapHandler(mgr)

	txID := GetRandomTxHash()
	signerBNBAddr := GetRandomBNBAddress()
	observerAddr := na.NodeAddress
	tx := common.NewTx(
		txID,
		signerBNBAddr,
		signerBNBAddr,
		common.Coins{
			common.NewCoin(common.BaseAsset(), cosmos.NewUint(common.One*100)),
		},
		BNBGasFeeSingleton,
		"",
	)

	// happy path
	msg := NewMsgSwap(tx, common.BNBAsset.GetSyntheticAsset(), GetRandomBaseAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 10, 20, observerAddr)
	err := handler.validate(ctx, *msg)
	c.Assert(err, IsNil)

	// test mimir shutdown
	mgr.Keeper().SetMimir(ctx, "StreamingSwapPause", 1)
	err = handler.validate(ctx, *msg)
	c.Assert(err, NotNil)
	mgr.Keeper().SetMimir(ctx, "StreamingSwapPause", 0)

	// check that validation fails due to synth cap
	mgr.Keeper().SetMimir(ctx, "MaxSynthPerPoolDepth", 1)
	// first swap should fail as it include the total value of the streaming swap
	c.Assert(handler.validate(ctx, *msg), NotNil)
	// second swap should NOT fail as the synth cap is ignored
	swp := msg.GetStreamingSwap()
	swp.Count = 3
	mgr.Keeper().SetStreamingSwap(ctx, swp)
	c.Assert(handler.validate(ctx, *msg), IsNil)

	// test staged pool swap should fail
	pool.Status = types.PoolStatus_Staged
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
	msg = NewMsgSwap(tx, common.BNBAsset, GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 10, 20, observerAddr)
	err = handler.validate(ctx, *msg)
	c.Assert(err, IsNil)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, NotNil)
}

func (s *HandlerSwapSuite) TestValidateRejectsDestinationEqualsTargetContract(c *C) {
	ctx, mgr := setupManagerForTest(c)
	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	ethUSDC, err := common.NewAsset("ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48")
	c.Assert(err, IsNil)
	arbUSDC, err := common.NewAsset("ARB.USDC-0XAF88D065E77C8CC2239327C5EDB3A432268E5831")
	c.Assert(err, IsNil)

	// Available pools so a valid wallet-destination swap passes validation cleanly.
	for _, asset := range []common.Asset{ethUSDC, arbUSDC} {
		pool := NewPool()
		pool.Asset = asset
		pool.Status = PoolAvailable
		pool.BalanceAsset = cosmos.NewUint(100 * common.One)
		pool.BalanceCacao = cosmos.NewUint(100 * common.One)
		pool.LPUnits = cosmos.NewUint(100 * common.One)
		c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
	}

	handler := NewSwapHandler(mgr)
	signerAddr := GetRandomBaseAddress()
	observerAddr := na.NodeAddress

	buildMsg := func(target common.Asset, dest common.Address, memo string) *MsgSwap {
		tx := common.NewTx(
			GetRandomTxHash(), signerAddr, signerAddr,
			common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(common.One*100))},
			common.Gas{common.NewCoin(common.BaseAsset(), cosmos.NewUint(10000))},
			memo,
		)
		return NewMsgSwap(tx, target, dest, cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, observerAddr)
	}
	swapMemo := func(target common.Asset, dest common.Address) string {
		return "=:" + target.String() + ":" + dest.String()
	}

	cases := []struct {
		target   common.Asset
		contract common.Address
		wallet   common.Address
	}{
		{
			target:   ethUSDC,
			contract: common.Address("0xA0b86991c6218b36c1D19D4a2e9Eb0cE3606eB48"),
			wallet:   common.Address("0x90f2b1ae50e6018230e90a33f98c7844a0ab635a"),
		},
		{
			target:   arbUSDC,
			contract: common.Address("0xaf88d065e77c8cC2239327C5EDb3A432268e5831"),
			wallet:   common.Address("0x90f2b1ae50e6018230e90a33f98c7844a0ab635a"),
		},
	}

	for _, tc := range cases {
		// 1.136.0: destination == target asset's token contract is rejected,
		// for a swap memo and for a non-swap memo (e.g. a preferred-asset swap).
		mgr.currentVersion = semver.MustParse("1.136.0")
		err = handler.validate(ctx, *buildMsg(tc.target, tc.contract, swapMemo(tc.target, tc.contract)))
		c.Assert(err, NotNil, Commentf("%s", tc.target))
		c.Assert(strings.Contains(err.Error(), "token contract"), Equals, true, Commentf("got: %v", err))
		err = handler.validate(ctx, *buildMsg(tc.target, tc.contract, ""))
		c.Assert(err, NotNil, Commentf("%s", tc.target))
		c.Assert(strings.Contains(err.Error(), "token contract"), Equals, true, Commentf("got: %v", err))

		// the match ignores case.
		lower := common.Address(strings.ToLower(tc.contract.String()))
		err = handler.validate(ctx, *buildMsg(tc.target, lower, swapMemo(tc.target, lower)))
		c.Assert(err, NotNil, Commentf("%s", tc.target))
		c.Assert(strings.Contains(err.Error(), "token contract"), Equals, true, Commentf("got: %v", err))

		// a normal recipient wallet passes validation, so the guard does not
		// over-match ordinary addresses.
		c.Assert(handler.validate(ctx, *buildMsg(tc.target, tc.wallet, swapMemo(tc.target, tc.wallet))), IsNil, Commentf("%s", tc.target))

		// before 1.136.0 the guard does not apply.
		mgr.currentVersion = semver.MustParse("1.135.0")
		c.Assert(handler.validate(ctx, *buildMsg(tc.target, tc.contract, swapMemo(tc.target, tc.contract))), IsNil, Commentf("%s", tc.target))
	}

	// gas assets have no contract suffix and are unaffected.
	mgr.currentVersion = semver.MustParse("1.136.0")
	ethPool := NewPool()
	ethPool.Asset = common.ETHAsset
	ethPool.Status = PoolAvailable
	ethPool.BalanceAsset = cosmos.NewUint(100 * common.One)
	ethPool.BalanceCacao = cosmos.NewUint(100 * common.One)
	ethPool.LPUnits = cosmos.NewUint(100 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, ethPool), IsNil)
	wallet := common.Address("0x90f2b1ae50e6018230e90a33f98c7844a0ab635a")
	c.Assert(handler.validate(ctx, *buildMsg(common.ETHAsset, wallet, swapMemo(common.ETHAsset, wallet))), IsNil)
}

func (s *HandlerSwapSuite) TestValidateRejectsDestinationEqualsTargetTRC20Contract(c *C) {
	ctx, mgr := setupManagerForTest(c)
	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	// A TRC20 asset symbol is TICKER-UPPER(base58 contract).
	tronUSDT, err := common.NewAsset("TRON.USDT-TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t")
	c.Assert(err, IsNil)
	c.Assert(tronUSDT.String(), Equals, "TRON.USDT-TR7NHQJEKQXGTCI8Q8ZY4PL8OTSZGJLJ6T")
	tronMock, err := common.NewAsset("TRON.MOCK-TM2TMQAUSEIRF16CYFGZHV2BVXBEJY9IYR")
	c.Assert(err, IsNil)

	// Available pools so a valid wallet-destination swap passes validation cleanly.
	for _, asset := range []common.Asset{tronUSDT, tronMock, common.TRXAsset} {
		pool := NewPool()
		pool.Asset = asset
		pool.Status = PoolAvailable
		pool.BalanceAsset = cosmos.NewUint(100 * common.One)
		pool.BalanceCacao = cosmos.NewUint(100 * common.One)
		pool.LPUnits = cosmos.NewUint(100 * common.One)
		c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
	}

	handler := NewSwapHandler(mgr)
	signerAddr := GetRandomBaseAddress()
	observerAddr := na.NodeAddress

	buildMsg := func(target common.Asset, dest common.Address, memo string) *MsgSwap {
		tx := common.NewTx(
			GetRandomTxHash(), signerAddr, signerAddr,
			common.Coins{common.NewCoin(common.BaseAsset(), cosmos.NewUint(common.One*100))},
			common.Gas{common.NewCoin(common.BaseAsset(), cosmos.NewUint(10000))},
			memo,
		)
		return NewMsgSwap(tx, target, dest, cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, observerAddr)
	}
	swapMemo := func(target common.Asset, dest common.Address) string {
		return "=:" + target.String() + ":" + dest.String()
	}
	isContractErr := func(err error) bool {
		return err != nil && strings.Contains(err.Error(), "token contract")
	}

	wallet := common.Address("TNFBzWuCbv3B6XdT1nkaXmjYd2yVy6kTQx")
	c.Assert(common.IsValidTRONAddress(wallet.String()), Equals, true)

	cases := []struct {
		target   common.Asset
		contract common.Address // canonical, case-sensitive base58check
	}{
		{target: tronUSDT, contract: common.Address("TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t")},
		{target: tronMock, contract: common.Address("TM2TmqauSEiRf16CyFgzHV2BVxBejY9iyR")},
	}

	for _, tc := range cases {
		c.Assert(common.IsValidTRONAddress(tc.contract.String()), Equals, true, Commentf("%s", tc.contract))

		// 1.136.0: destination == target TRC20 contract (canonical base58) is
		// rejected, for a swap memo and for a non-swap memo (e.g. a
		// preferred-asset swap), although the symbol holds it upper-cased.
		mgr.currentVersion = semver.MustParse("1.136.0")
		err = handler.validate(ctx, *buildMsg(tc.target, tc.contract, swapMemo(tc.target, tc.contract)))
		c.Assert(isContractErr(err), Equals, true, Commentf("%s: got %v", tc.target, err))
		err = handler.validate(ctx, *buildMsg(tc.target, tc.contract, ""))
		c.Assert(isContractErr(err), Equals, true, Commentf("%s: got %v", tc.target, err))

		// the upper-cased spelling (as in the symbol) is not a valid TRON
		// address, but it is still refused rather than paid.
		upper := common.Address(strings.ToUpper(tc.contract.String()))
		c.Assert(common.IsValidTRONAddress(upper.String()), Equals, false)
		c.Assert(handler.validate(ctx, *buildMsg(tc.target, upper, swapMemo(tc.target, upper))), NotNil, Commentf("%s", tc.target))

		// a normal recipient wallet passes validation, so the guard does not
		// over-match ordinary addresses.
		c.Assert(handler.validate(ctx, *buildMsg(tc.target, wallet, swapMemo(tc.target, wallet))), IsNil, Commentf("%s", tc.target))

		// the contract of another TRC20 token is not this target's contract.
		for _, other := range cases {
			if other.target.Equals(tc.target) {
				continue
			}
			c.Assert(handler.validate(ctx, *buildMsg(tc.target, other.contract, swapMemo(tc.target, other.contract))), IsNil, Commentf("%s -> %s", tc.target, other.contract))
		}

		// before 1.136.0 the guard does not apply.
		mgr.currentVersion = semver.MustParse("1.135.0")
		c.Assert(handler.validate(ctx, *buildMsg(tc.target, tc.contract, swapMemo(tc.target, tc.contract))), IsNil, Commentf("%s", tc.target))
	}

	// the TRX gas asset has no contract suffix and is unaffected, whatever the
	// destination.
	mgr.currentVersion = semver.MustParse("1.136.0")
	for _, dest := range []common.Address{wallet, cases[0].contract} {
		c.Assert(handler.validate(ctx, *buildMsg(common.TRXAsset, dest, swapMemo(common.TRXAsset, dest))), IsNil, Commentf("%s", dest))
	}
}

func (s *HandlerSwapSuite) TestHandle(c *C) {
	ctx, mgr := setupManagerForTest(c)
	keeper := &TestSwapHandleKeeper{
		pools:             make(map[common.Asset]Pool),
		activeNodeAccount: GetRandomValidatorNode(NodeActive),
		synthSupply:       cosmos.ZeroUint(),
		mimir:             make(map[string]int64),
	}
	mgr.K = keeper
	mgr.txOutStore = NewTxStoreDummy()
	handler := NewSwapHandler(mgr)

	result, err := handler.Run(ctx, NewMsgMimir("what", 1, GetRandomBech32Addr()))
	c.Check(err, NotNil)
	c.Check(result, IsNil)
	c.Check(errors.Is(err, errInvalidMessage), Equals, true)

	mgr.Keeper().SetMimir(ctx, constants.L1SlipMinBps.String(), 10)

	txID := GetRandomTxHash()
	signerBNBAddr := GetRandomBNBAddress()
	observerAddr := keeper.activeNodeAccount.NodeAddress
	// no pool
	tx := common.NewTx(
		txID,
		signerBNBAddr,
		signerBNBAddr,
		common.Coins{
			common.NewCoin(common.BaseAsset(), cosmos.OneUint()),
		},
		BNBGasFeeSingleton,
		"",
	)
	msg := NewMsgSwap(tx, common.BNBAsset, signerBNBAddr, cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, observerAddr)

	pool := NewPool()
	pool.Asset = common.BTCAsset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	c.Assert(keeper.SetPool(ctx, pool), IsNil)
	pool = NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.NewUint(10000 * common.One)
	c.Assert(keeper.SetPool(ctx, pool), IsNil)

	// Fund Asgard module to cover liquidity fee transfers
	FundModule(c, ctx, keeper, AsgardName, 100000*common.One)

	// swap of only 0.00000001 would emit 0, thus rejected.
	_, err = handler.handle(ctx, *msg)
	c.Assert(err.Error(), Equals, "zero emit asset")

	tx = common.NewTx(txID, signerBNBAddr, signerBNBAddr,
		common.Coins{
			common.NewCoin(common.BaseAsset(), cosmos.NewUint(200*common.One)),
		},
		BNBGasFeeSingleton,
		"",
	)
	msgSwapPriceProtection := NewMsgSwap(tx, common.BNBAsset, signerBNBAddr, cosmos.NewUint(200*common.One), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, observerAddr)
	result, err = handler.handle(ctx, *msgSwapPriceProtection)
	c.Assert(err.Error(), Equals, errors.New("emit asset 192233756 less than price limit 20000000000").Error())
	c.Assert(result, IsNil)

	poolTCAN := NewPool()
	tCanAsset, err := common.NewAsset("BNB.TCAN-014")
	c.Assert(err, IsNil)
	poolTCAN.Asset = tCanAsset
	poolTCAN.BalanceAsset = cosmos.NewUint(334850000)
	poolTCAN.BalanceCacao = cosmos.NewUint(234950000000)
	c.Assert(keeper.SetPool(ctx, poolTCAN), IsNil)
	bnbAddr := GetRandomBNBAddress()
	m, err := ParseMemo(mgr.GetVersion(), "swap:BNB.BNB:"+bnbAddr.String()+":121893238")
	c.Assert(err, IsNil)
	txIn := NewObservedTx(
		common.NewTx(GetRandomTxHash(), signerBNBAddr, GetRandomBNBAddress(),
			common.Coins{
				common.NewCoin(tCanAsset, cosmos.NewUint(20000000)),
			},
			BNBGasFeeSingleton,
			"swap:BNB.BNB:"+signerBNBAddr.String()+":121893238",
		),
		1,
		GetRandomPubKey(), 1,
	)
	swapMemo, ok := m.(SwapMemo)
	c.Assert(ok, Equals, true)
	msgSwapFromTxIn, err := getMsgSwapFromMemo(swapMemo, txIn, observerAddr)
	c.Assert(err, IsNil)
	items, err := mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 0)

	c.Assert(keeper.SetPool(ctx, pool), IsNil) // reset the pool
	swapMsg, ok := msgSwapFromTxIn.(*MsgSwap)
	c.Assert(ok, Equals, true)
	_, err = handler.Run(ctx, swapMsg)
	c.Assert(err, IsNil)
	items, err = mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 1)

	result, err = handler.Run(ctx, msgSwapFromTxIn)
	c.Assert(err, NotNil)
	c.Assert(result, IsNil)
	msgSwap := NewMsgSwap(GetRandomTx(), common.EmptyAsset, GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	result, err = handler.Run(ctx, msgSwap)
	c.Assert(err, NotNil)
	c.Assert(result, IsNil)

	//	msgSwap2 := NewMsgSwap(GetRandomTx(), common.Rune67CAsset, GetRandomBNBAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, GetRandomBech32Addr())
	//	result, err = handler.Run(ctx, msgSwap2)
	//	c.Assert(err, NotNil)
	// When chain is in liquidity auction , swap should respect it
	keeper.mimir["LiquidityAuction"] = 19
	result, err = handler.Run(ctx, msgSwapFromTxIn)
	c.Assert(err.Error(), Equals, "liquidity auction is in progress, can't process swap")
	c.Assert(result, IsNil)
	keeper.mimir["LiquidityAuction"] = 0

	// When chain is halted , swap should respect it
	keeper.mimir["HaltTrading"] = 1
	result, err = handler.Run(ctx, msgSwapFromTxIn)
	c.Assert(err, NotNil)
	c.Assert(result, IsNil)
	keeper.mimir["HaltTrading"] = 0
}

func (s *HandlerSwapSuite) TestHandleStreamingSwap(c *C) {
	var err error
	ctx, mgr := setupManagerForTest(c)

	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
	mgr.txOutStore = NewTxStoreDummy()

	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	handler := NewSwapHandler(mgr)

	txID := GetRandomTxHash()
	signerBNBAddr := GetRandomBNBAddress()
	// no pool
	tx := common.NewTx(
		txID,
		signerBNBAddr,
		signerBNBAddr,
		common.Coins{
			common.NewCoin(common.BaseAsset(), cosmos.NewUint(2_123400000)),
		},
		BNBGasFeeSingleton,
		fmt.Sprintf("=:BNB.BNB:%s", signerBNBAddr),
	)
	msg := NewMsgSwap(tx, common.BNBAsset, signerBNBAddr, cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 3, 5, na.NodeAddress)
	swp := msg.GetStreamingSwap()
	swp.Deposit = tx.Coins[0].Amount
	mgr.Keeper().SetStreamingSwap(ctx, swp)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)

	// ensure we don't add items into txout for streaming swaps. That is
	// handled in the swap queue manager
	items, err := mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 0)

	swp, err = mgr.Keeper().GetStreamingSwap(ctx, txID)
	c.Assert(err, IsNil)
	c.Check(swp.In.String(), Equals, "707800000")
	c.Check(swp.Out.String(), Equals, "610709451")

	ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)
	swp, err = mgr.Keeper().GetStreamingSwap(ctx, txID)
	c.Assert(err, IsNil)
	c.Check(swp.In.String(), Equals, "1415600000")
	c.Check(swp.Out.String(), Equals, "1150955034")

	ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)
	swp, err = mgr.Keeper().GetStreamingSwap(ctx, txID)
	c.Assert(err, IsNil)
	c.Check(swp.In.String(), Equals, "2123400000")
	c.Check(swp.Out.String(), Equals, "1632259562")

	ctx = ctx.WithBlockHeight(ctx.BlockHeight() + 1)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, NotNil)
	swp, err = mgr.Keeper().GetStreamingSwap(ctx, txID)
	c.Assert(err, IsNil)
	c.Check(swp.In.String(), Equals, "2123400000")
	c.Check(swp.Out.String(), Equals, "1632259562")
}

func (s *HandlerSwapSuite) TestSwapSynthERC20(c *C) {
	ctx, mgr := setupManagerForTest(c)
	mgr.txOutStore = NewTxStoreDummy()
	handler := NewSwapHandler(mgr)

	pool := NewPool()
	asset, err := common.NewAsset("ETH.AAVE-0X7FC66500C84A76AD7E9C93437BFC5AC33E2DDAE9")
	c.Assert(err, IsNil)
	pool.Asset = asset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	c.Assert(mgr.K.SetPool(ctx, pool), IsNil)

	m, err := ParseMemo(mgr.GetVersion(), "=:ETH/AAVE-0X7FC66:thor1x0jkvqdh2hlpeztd5zyyk70n3efx6mhudkmnn2::thor1a427q3v96psuj4fnughdw8glt5r7j38lj7rkp8:100")
	c.Assert(err, IsNil)
	swapM, ok := m.(SwapMemo)
	c.Assert(ok, Equals, true)
	swapM.Asset = fuzzyAssetMatch(ctx, mgr.K, swapM.Asset)
	txIn := NewObservedTx(
		common.NewTx("832B575FC2E92057BE1E1D69277B5AF690ADDF3E98E76FFC67232F846D87CB45", "bnb1psc68r72zlj6uhqyqda6hl8l8028u3c7jnk6lp", "bnb1tsqqch9ak73e44aumfeqda6d2vhusple4ffydk",
			common.Coins{
				common.NewCoin(common.BNBAsset, cosmos.NewUint(20000000)),
			},
			BNBGasFeeSingleton,
			"=:ETH/AAVE-0X7FC66:thor1x0jkvqdh2hlpeztd5zyyk70n3efx6mhudkmnn2::thor1a427q3v96psuj4fnughdw8glt5r7j38lj7rkp8:100",
		),
		1,
		GetRandomPubKey(), 1,
	)
	observerAddr, err := GetRandomBaseAddress().AccAddress()
	c.Assert(err, IsNil)
	swapMemo, ok := m.(SwapMemo)
	c.Assert(ok, Equals, true)
	msgSwapFromTxIn, err := getMsgSwapFromMemo(swapMemo, txIn, observerAddr)
	c.Assert(err, IsNil)
	res, err := handler.Run(ctx, msgSwapFromTxIn)
	c.Assert(res, IsNil)
	c.Assert(err, NotNil)
}

func (s *HandlerSwapSuite) TestDoubleSwap(c *C) {
	ctx, mgr := setupManagerForTest(c)
	keeper := &TestSwapHandleKeeper{
		pools:             make(map[common.Asset]Pool),
		activeNodeAccount: GetRandomValidatorNode(NodeActive),
		synthSupply:       cosmos.ZeroUint(),
	}
	mgr.K = keeper
	mgr.txOutStore = NewTxStoreDummy()
	handler := NewSwapHandler(mgr)

	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	c.Assert(keeper.SetPool(ctx, pool), IsNil)

	poolTCAN := NewPool()
	tCanAsset, err := common.NewAsset("BNB.TCAN-014")
	c.Assert(err, IsNil)
	poolTCAN.Asset = tCanAsset
	poolTCAN.BalanceAsset = cosmos.NewUint(334850000)
	poolTCAN.BalanceCacao = cosmos.NewUint(234950000000)
	c.Assert(keeper.SetPool(ctx, poolTCAN), IsNil)

	signerBNBAddr := GetRandomBNBAddress()
	observerAddr := keeper.activeNodeAccount.NodeAddress

	// double swap - happy path
	m, err := ParseMemo(mgr.GetVersion(), "swap:BNB.BNB:"+signerBNBAddr.String())
	c.Assert(err, IsNil)
	txIn := NewObservedTx(
		common.NewTx(GetRandomTxHash(), signerBNBAddr, GetRandomBNBAddress(),
			common.Coins{
				common.NewCoin(tCanAsset, cosmos.NewUint(20000000000)),
			},
			BNBGasFeeSingleton,
			"swap:BNB.BNB:"+signerBNBAddr.String(),
		),
		1,
		GetRandomPubKey(), 1,
	)
	swapMemo, ok := m.(SwapMemo)
	c.Assert(ok, Equals, true)
	msgSwapFromTxIn, err := getMsgSwapFromMemo(swapMemo, txIn, observerAddr)
	c.Assert(err, IsNil)

	items, err := mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 0)

	_, err = handler.Run(ctx, msgSwapFromTxIn)
	c.Assert(err, IsNil)

	items, err = mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 1)
	// double swap , RUNE not enough to pay for transaction fee
	testnetBNBAddr := GetRandomBNBAddress()
	m1, err := ParseMemo(mgr.GetVersion(), "swap:BNB.BNB:"+testnetBNBAddr.String())
	c.Assert(err, IsNil)
	txIn1 := NewObservedTx(
		common.NewTx(GetRandomTxHash(), signerBNBAddr, GetRandomBNBAddress(),
			common.Coins{
				common.NewCoin(tCanAsset, cosmos.NewUint(100000)),
			},
			BNBGasFeeSingleton,
			"swap:BNB.BNB:"+testnetBNBAddr.String(),
		),
		1,
		GetRandomPubKey(), 1,
	)
	swapMemo1, ok := m1.(SwapMemo)
	c.Assert(ok, Equals, true)
	msgSwapFromTxIn1, err := getMsgSwapFromMemo(swapMemo1, txIn1, observerAddr)
	c.Assert(err, IsNil)
	mgr.TxOutStore().ClearOutboundItems(ctx)
	_, err = handler.Run(ctx, msgSwapFromTxIn1)
	c.Assert(err, IsNil)
	// This would actually error with ErrNotEnoughToPayFee from the txout manager,
	// but here mgr.txOutStore is a TxOutStoreDummy and without vaults set the happy path would also fail;
	// this test only checks the behaviour of the swap handler, not what happens after a TxOutItem is sent to the txout manager.

	items, err = mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 1)
}

func (s *HandlerSwapSuite) TestSwapOutDexIntegration(c *C) {
	ctx, mgr := setupManagerForTest(c)
	mgr.txOutStore = NewTxStoreDummy()
	handler := NewSwapHandler(mgr)

	pool := NewPool()
	asset, err := common.NewAsset("ETH.ETH")
	c.Assert(err, IsNil)
	pool.Asset = asset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	c.Assert(mgr.K.SetPool(ctx, pool), IsNil)

	c.Assert(mgr.K.SaveNetworkFee(ctx, common.ETHChain, NetworkFee{
		Chain:              common.ETHChain,
		TransactionSize:    10,
		TransactionFeeRate: 500_000, // scale to gas-rate units
	}), IsNil)

	swapMemo := "swap:ETH.ETH:" + types.GetRandomETHAddress().String() + "::::2f2386f3848:" + types.GetRandomETHAddress().String()
	m, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), swapMemo)
	c.Assert(err, IsNil)

	txIn := NewObservedTx(
		common.NewTx(GetRandomTxHash(), GetRandomBaseAddress(), GetRandomBaseAddress(),
			common.Coins{
				common.NewCoin(common.BaseNative, cosmos.NewUint(200000000000)),
			},
			common.Gas{
				common.NewCoin(common.BaseNative, cosmos.NewUint(2000000000)),
			},
			swapMemo,
		),
		1,
		GetRandomPubKey(), 1,
	)

	observerAddr, err := GetRandomBaseAddress().AccAddress()
	c.Assert(err, IsNil)
	swapM, ok := m.(SwapMemo)
	c.Assert(ok, Equals, true)
	msgSwapFromTxIn, err := getMsgSwapFromMemo(swapM, txIn, observerAddr)
	c.Assert(err, IsNil)
	// when SwapOut Dex integration has been disabled by mimir , it should return an error cause refund
	mgr.Keeper().SetMimir(ctx, constants.SwapOutDexAggregationDisabled.String(), 1)
	res, err := handler.Run(ctx, msgSwapFromTxIn)
	c.Assert(res, IsNil)
	c.Assert(err, NotNil)
	c.Assert(err.Error(), Equals, "swap out dex integration disabled")

	mgr.Keeper().SetMimir(ctx, constants.SwapOutDexAggregationDisabled.String(), 0)

	// when target asset address is empty , swap should fail
	swapM, ok = m.(SwapMemo)
	c.Assert(ok, Equals, true)
	swapM.DexTargetAddress = ""
	msgSwapFromTxIn, err = getMsgSwapFromMemo(swapM, txIn, observerAddr)
	c.Assert(err, IsNil)
	res, err = handler.Run(ctx, msgSwapFromTxIn)
	c.Assert(err, NotNil)
	c.Assert(res, IsNil)
	c.Assert(errors.Is(err, se.ErrUnknownRequest), Equals, true)
	c.Assert(strings.HasPrefix(err.Error(), "aggregator target asset address is empty"), Equals, true)

	// When the target asset is not ETH.ETH, it should fail
	swapM, ok = m.(SwapMemo)
	c.Assert(ok, Equals, true)
	AAVEAsset, err := common.NewAsset("ETH.AAVE-0X7FC66500C84A76AD7E9C93437BFC5AC33E2DDAE9")
	c.Assert(err, IsNil)
	swapM.Asset = AAVEAsset
	msgSwapFromTxIn, err = getMsgSwapFromMemo(swapM, txIn, observerAddr)
	c.Assert(err, IsNil)
	res, err = handler.Run(ctx, msgSwapFromTxIn)
	c.Assert(err, NotNil)
	c.Assert(res, IsNil)
	c.Assert(err.Error(), Equals, "target asset (ETH.AAVE-0X7FC66500C84A76AD7E9C93437BFC5AC33E2DDAE9) is not gas asset , can't use dex feature")

	// when specified aggregator is not white list , swap should fail
	swapM, ok = m.(SwapMemo)
	c.Assert(ok, Equals, true)
	swapM.DexAggregator = "whatever"
	msgSwapFromTxIn, err = getMsgSwapFromMemo(swapM, txIn, observerAddr)
	c.Assert(err, IsNil)
	res, err = handler.Run(ctx, msgSwapFromTxIn)
	c.Assert(err, NotNil)
	c.Assert(res, IsNil)
	c.Assert(err.Error(), Equals, "whatever aggregator not found")

	// when aggregator target address is not valid , but we don't care
	swapM, ok = m.(SwapMemo)
	c.Assert(ok, Equals, true)
	swapM.DexTargetAddress = "whatever"
	msgSwapFromTxIn, err = getMsgSwapFromMemo(swapM, txIn, observerAddr)
	c.Assert(err, IsNil)
	res, err = handler.Run(ctx, msgSwapFromTxIn)
	c.Assert(err, IsNil)
	c.Assert(res, NotNil)

	// when aggregator target address and target chain doesn't match , don't care
	swapM, ok = m.(SwapMemo)
	c.Assert(ok, Equals, true)
	swapM.DexTargetAddress = GetRandomBNBAddress().String()
	msgSwapFromTxIn, err = getMsgSwapFromMemo(swapM, txIn, observerAddr)
	c.Assert(err, IsNil)
	res, err = handler.Run(ctx, msgSwapFromTxIn)
	c.Assert(err, IsNil)
	c.Assert(res, NotNil)

	mgr.TxOutStore().ClearOutboundItems(ctx)
	// normal swap with DEX
	swapM, ok = m.(SwapMemo)
	c.Assert(ok, Equals, true)
	msgSwapFromTxIn, err = getMsgSwapFromMemo(swapM, txIn, observerAddr)
	c.Assert(err, IsNil)
	res, err = handler.Run(ctx, msgSwapFromTxIn)
	c.Assert(err, IsNil)
	c.Assert(res, NotNil)
	items, err := mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 1)
	c.Assert(items[0].Aggregator, Equals, "0x69800327b38A4CeF30367Dec3f64c2f2386f3848")
	c.Assert(items[0].AggregatorTargetAsset, Equals, swapM.DexTargetAddress)
	c.Assert(items[0].AggregatorTargetLimit, IsNil)
}

func (s *HandlerSwapSuite) TestProcessPreferredAssetSwap(c *C) {
	ctx, keeper := setupKeeperForTest(c)
	mgr := NewDummyMgrWithKeeper(keeper)
	handler := NewSwapHandler(mgr)

	baseAddr := types.GetRandomBaseAddress()
	baseAccAddr, _ := baseAddr.AccAddress()
	name := types.NewMAYAName("hello", 50, []types.MAYANameAlias{{Chain: common.BASEChain, Address: baseAddr}}, common.EmptyAsset, nil, cosmos.ZeroUint(), nil)
	name.Owner = baseAccAddr
	keeper.SetMAYAName(ctx, name)

	txID := GetRandomTxHash()
	baseAddr2 := types.GetRandomBaseAddress()

	tx := common.NewTx(
		txID,
		baseAddr2,
		baseAddr2,
		nil,
		nil,
		"",
	)

	// no coins passed in message, should error
	msg := NewMsgSwap(tx, common.BaseAsset(), GetRandomBaseAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, baseAccAddr)
	err := handler.processPreferredAssetSwap(ctx, *msg)
	c.Assert(err, NotNil)

	// no affiliate collector found for the signer
	tx.Coins = common.NewCoins(common.NewCoin(common.BaseNative, cosmos.NewUint(100)))
	msg = NewMsgSwap(tx, common.BaseAsset(), GetRandomBaseAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, baseAccAddr)
	err = handler.processPreferredAssetSwap(ctx, *msg)
	c.Assert(err, NotNil)

	// add affiliate collector
	affCol, err := keeper.GetLegacyAffiliateCollector(ctx, name.Owner)
	c.Assert(err, IsNil)
	affCol.CacaoAmount = cosmos.NewUint(100)
	keeper.SetLegacyAffiliateCollector(ctx, affCol)

	// FundModule
	FundModule(c, ctx, keeper, AffiliateCollectorName, 100)

	// processPreferredAssetSwap successfully
	err = handler.processPreferredAssetSwap(ctx, *msg)
	c.Assert(err, IsNil)

	// affCol should be empty
	affCol, err = keeper.GetLegacyAffiliateCollector(ctx, name.Owner)
	c.Assert(err, IsNil)
	c.Assert(affCol.CacaoAmount.IsZero(), Equals, true)
}

func (HandlerSwapSuite) TestValidateModuleAddresses(c *C) {
	ctx, mgr := setupManagerForTest(c)
	handler := NewSwapHandler(NewDummyMgrWithKeeper(mgr.Keeper()))

	pool := NewPool()
	pool.Asset = common.BNBAsset
	pool.BalanceAsset = cosmos.NewUint(100 * common.One)
	pool.BalanceCacao = cosmos.NewUint(100 * common.One)
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	signerAddr, _ := GetRandomBaseAddress().AccAddress()
	tx := GetRandomTx()

	// Test 1: Regular destiontion address should pass BNB -> CACAO
	tx.Coins = common.NewCoins(common.NewCoin(common.BNBAsset, cosmos.NewUint(100)))
	msg := NewMsgSwap(tx, common.BaseNative, GetRandomBaseAddress(), cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, signerAddr)
	err := handler.validate(ctx, *msg)
	c.Assert(err, IsNil)

	// Test 2: Swap with module address as destination should fail
	moduleAddr := mgr.Keeper().GetModuleAccAddress(ModuleName)
	moduleDestination, err := common.NewAddress(moduleAddr.String(), mgr.Keeper().GetVersion())
	c.Assert(err, IsNil)

	// Create memo with module address as destination
	memo := fmt.Sprintf("=:MAYA.CACAO:%s", moduleDestination.String())
	tx.Memo = memo

	msg = NewMsgSwap(tx, common.BaseNative, moduleDestination, cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, signerAddr)
	err = handler.validate(ctx, *msg)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "a network module cannot be the final destination of a swap memo"), Equals, true)

	// Test 3: Swap with module address as refund address should fail
	refundModuleAddr := mgr.Keeper().GetModuleAccAddress(AsgardName)
	refundModuleDestination, err := common.NewAddress(refundModuleAddr.String(), mgr.Keeper().GetVersion())
	c.Assert(err, IsNil)

	// Create memo with module address as refund address (format: =:MAYA.CACAO:destination/refund_address)
	validDestination := GetRandomBaseAddress()
	memo = fmt.Sprintf("=:MAYA.CACAO:%s/%s", GetRandomBaseAddress(), refundModuleDestination.String())
	tx.Memo = memo

	msg = NewMsgSwap(tx, common.BaseNative, validDestination, cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, signerAddr)
	_, err = handler.Run(ctx, msg)
	c.Assert(err, NotNil)
	c.Assert(strings.Contains(err.Error(), "a network module cannot be the refund address of a swap memo"), Equals, true)

	// Test 4: Valid swap with regular refund address should pass
	validRefundAddress := GetRandomBaseAddress()
	memo = fmt.Sprintf("=:MAYA.CACAO:%s/%s", validDestination.String(), validRefundAddress.String())
	tx.Memo = memo

	msg = NewMsgSwap(tx, common.BaseNative, validDestination, cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, MarketOrder, 0, 0, signerAddr)
	_, err = handler.Run(ctx, msg)
	c.Assert(err, IsNil)
}

func (s *HandlerSwapSuite) TestConversionLedgerFailureRollsBackNativeDelivery(c *C) {
	ctx, mgr, name := setupCollectorSwapExecution(c)
	k := mgr.Keeper()
	msg := collectorConversionForTest(mgr, name)
	pool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	beforeAsgard := k.GetRuneBalanceOfModule(ctx, AsgardName)
	beforeReserve := k.GetRuneBalanceOfModule(ctx, ReserveName)
	fault := &collectorSwapFailKeeper{Keeper: k, failRead: true}
	mgr.K = fault
	_, err = NewInternalHandler(mgr)(ctx, msg)
	c.Assert(err, ErrorMatches, ".*injected collector read failure.*")
	c.Assert(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).IsZero(), Equals, true)
	c.Assert(k.GetRuneBalanceOfModule(ctx, AsgardName).Equal(beforeAsgard), Equals, true)
	c.Assert(k.GetRuneBalanceOfModule(ctx, ReserveName).Equal(beforeReserve), Equals, true)
	afterPool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Assert(afterPool, DeepEquals, pool)
	fault.failRead = false
	_, err = NewInternalHandler(mgr)(ctx, msg)
	c.Assert(err, IsNil)
	collector, err := k.GetAffiliateCollector(ctx, name.Name)
	c.Assert(err, IsNil)
	c.Assert(collector.CacaoAmount.IsZero(), Equals, false)
	c.Assert(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Equal(collector.CacaoAmount), Equals, true)
}

func (s *HandlerSwapSuite) TestExternalModuleDestinationRejected(c *C) {
	for _, version := range []string{"1.134.0", "1.135.0"} {
		for _, streaming := range []bool{false, true} {
			ctx, mgr, name := setupCollectorSwapExecutionVersion(c, semver.MustParse(version))
			msg := collectorConversionForTest(mgr, name)
			msg.Tx.Memo = fmt.Sprintf("=:MAYA.CACAO:%s:0:few", msg.Destination)
			if streaming {
				msg.StreamInterval = 1
				msg.StreamQuantity = 3
				msg.Tx.Memo = fmt.Sprintf("=:MAYA.CACAO:%s:0/1/3:few", msg.Destination)
			}
			want := "external swap cannot target the affiliate collector module"
			if version == "1.134.0" {
				want = "a network module cannot be the final destination of a swap memo"
			}
			c.Assert(NewSwapHandler(mgr).validate(ctx, *msg), ErrorMatches, want)
		}
	}
}

type collectorFeeGasManager struct {
	GasManager
	fee cosmos.Uint
}

func (gm collectorFeeGasManager) GetAssetOutboundFee(ctx cosmos.Context, asset common.Asset, inCacao bool) (cosmos.Uint, error) {
	if asset.IsNativeBase() {
		return gm.fee, nil
	}
	return gm.GasManager.GetAssetOutboundFee(ctx, asset, inCacao)
}

func (s *HandlerSwapSuite) TestConversionAccountsForDeductedNativeFee(c *C) {
	ctx, mgr, name := setupCollectorSwapExecution(c)
	k := mgr.Keeper()
	// Exercise actual txout and bank settlement under a nonzero native fee.
	// Production MAYA currently exempts native outbounds from this fee.
	fee := cosmos.NewUint(1234)
	mgr.gasMgr = collectorFeeGasManager{GasManager: mgr.gasMgr, fee: fee}
	var err error
	mgr.txOutStore, err = GetTxOutStore(mgr.GetVersion(), k, mgr.eventMgr, mgr.gasMgr)
	c.Assert(err, IsNil)
	msg := collectorConversionForTest(mgr, name)
	beforePool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	beforeReserve := k.GetRuneBalanceOfModule(ctx, ReserveName)
	_, err = NewInternalHandler(mgr)(ctx, msg)
	c.Assert(err, IsNil)
	afterPool, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	gross := beforePool.BalanceCacao.Sub(afterPool.BalanceCacao)
	assertNamedAffiliateBalance(c, ctx, k, name.Name, gross.Sub(fee).Uint64())
	c.Assert(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Equal(gross.Sub(fee)), Equals, true)
	c.Assert(k.GetRuneBalanceOfModule(ctx, ReserveName).Sub(beforeReserve).Equal(fee), Equals, true)
}
