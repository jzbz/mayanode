package evm

import (
	"math/big"
	"strings"

	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	. "gopkg.in/check.v1"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type DepositRouterSuite struct{}

var _ = Suite(&DepositRouterSuite{})

var (
	routerNew = ecommon.HexToAddress("0xE65e9d372F8cAcc7b6dfcd4af6507851Ed31bb44")
	routerOld = ecommon.HexToAddress("0x17aB05351fC94a1a67Bf3f56DdbB941aE6c63E25")
)

type fakeVaults struct {
	vaults  map[string]common.PubKey // lower-case address -> pubkey
	routers map[common.PubKey]common.Address
}

func (f fakeVaults) IsValidPoolAddress(addr string, chain common.Chain) (bool, common.ChainPoolInfo) {
	pk, ok := f.vaults[strings.ToLower(addr)]
	if !ok {
		return false, common.EmptyChainPoolInfo
	}
	return true, common.ChainPoolInfo{Chain: chain, PubKey: pk, PoolAddress: common.Address(addr)}
}

func (f fakeVaults) GetContract(_ common.Chain, pk common.PubKey) common.Address {
	if r, ok := f.routers[pk]; ok {
		return r
	}
	return common.NoAddress
}

func knownRouters(addr *ecommon.Address, _ bool) bool {
	return *addr == routerNew || *addr == routerOld
}

func (s *DepositRouterSuite) TestCheckDepositRouter(c *C) {
	activePK := types2.GetRandomPubKey()
	retiredPK := types2.GetRandomPubKey()
	routerlessPK := types2.GetRandomPubKey()
	activeVault := "0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da"
	retiredVault := "0x3fd2d4ce97b082d4bce3f9fee2a3d60668d2f473"
	routerlessVault := "0x58e99c9c4a20f5f054c737389fdd51d7ed9c7d2a"
	vaults := fakeVaults{
		vaults: map[string]common.PubKey{activeVault: activePK, retiredVault: retiredPK, routerlessVault: routerlessPK},
		routers: map[common.PubKey]common.Address{
			activePK:  common.Address(routerNew.Hex()),
			retiredPK: common.Address(routerOld.Hex()),
		},
	}
	user := "0x8db97c7cece249c2b98bdc0226cc4c2a57bf52fc"
	check := func(sender, to string, routers ...ecommon.Address) error {
		return CheckDepositRouter(common.ETHChain, &stypes.TxInItem{Sender: sender, To: to}, routers, vaults)
	}

	// deposit through the vault's own router
	c.Check(check(user, activeVault, routerNew), IsNil)
	c.Check(check(user, retiredVault, routerOld), IsNil)
	// no credited deposit (e.g. only ignored Deposit events): nothing to check
	c.Check(check(user, activeVault), IsNil)

	// deposit through the old router targeting the current vault (the attack)
	c.Check(check(user, activeVault, routerOld), NotNil)
	// one good and one cross-router deposit summed into the same item
	c.Check(check(user, activeVault, routerNew, routerOld), NotNil)
	c.Check(check(user, strings.ToUpper(activeVault[:2])+activeVault[2:], routerOld), NotNil)

	// vault-initiated transfers (migrations) cross routers legitimately
	c.Check(check(retiredVault, activeVault, routerOld), IsNil)
	// not to a vault, vault without a router, or nothing parsed: nothing to check
	c.Check(check(user, user, routerOld), IsNil)
	c.Check(check(user, routerlessVault, routerOld), IsNil)
	c.Check(check(user, "", routerOld), IsNil)
	c.Check(CheckDepositRouter(common.ETHChain, nil, nil, vaults), IsNil)
}

// TestOnlyCreditedDepositsAreRouterChecked: the router check used to cover every
// Deposit event from a known router, including ones the parser ignores (zero amount,
// unparsable, unsupported asset), so such an event from another router rejected a
// valid deposit (MR !885 review). Only the routers of credited ERC-20 deposits are
// checked now; an ERC-20 deposit credited through the wrong router is still rejected.
// Native deposits return no router: every MAYA router forwards the native coin to the
// vault, so one through another known router is credited (MR !885 review).
func (t *SmartContractLogParserTestSuite) TestOnlyCreditedDepositsAreRouterChecked(c *C) {
	parser := NewSmartContractLogParser(knownRouters, mockAssetResolver, mockTokenDecimalResolver, mockAmountConverter, t.abi, common.ETHAsset, 0)
	vaultPK := types2.GetRandomPubKey()
	vault := "0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da"
	user := "0x8db97c7cece249c2b98bdc0226cc4c2a57bf52fc"
	vaults := fakeVaults{
		vaults:  map[string]common.PubKey{vault: vaultPK},
		routers: map[common.PubKey]common.Address{vaultPK: common.Address(routerNew.Hex())},
	}
	const memo = "SWAP:ETH.ETH"
	deposit := func(router ecommon.Address, asset string, amount int64) *etypes.Log {
		return t.getDepositEvent(router.Hex(), vault, asset, big.NewInt(amount), memo)
	}
	unparsable := &etypes.Log{Address: routerOld, Topics: []ecommon.Hash{ecommon.HexToHash(depositEvent)}, Data: []byte{1, 2, 3}}
	parse := func(logs ...*etypes.Log) (*stypes.TxInItem, []ecommon.Address) {
		item := &stypes.TxInItem{Sender: user}
		_, _, routers, err := parser.GetTxInItemDeposits(logs, item)
		c.Assert(err, IsNil)
		return item, routers
	}

	// a valid deposit next to Deposit events from another router that are ignored
	for _, ignored := range []*etypes.Log{
		deposit(routerOld, tknTestToken, 0), // zero amount
		unparsable,
		deposit(routerOld, errAssetToken, 5), // unsupported asset
	} {
		for _, logs := range [][]*etypes.Log{
			{deposit(routerNew, tknTestToken, 1024), ignored},
			{ignored, deposit(routerNew, tknTestToken, 1024)},
		} {
			item, routers := parse(logs...)
			c.Assert(item.Coins, HasLen, 1)
			c.Check(item.Coins[0].Amount.Uint64(), Equals, uint64(1024))
			c.Check(routers, DeepEquals, []ecommon.Address{routerNew})
			c.Check(CheckDepositRouter(common.ETHChain, item, routers, vaults), IsNil)
		}
	}

	// ERC-20 deposits credited through the wrong router are still rejected
	item, routers := parse(deposit(routerOld, tknTestToken, 1024))
	c.Check(routers, DeepEquals, []ecommon.Address{routerOld})
	c.Check(CheckDepositRouter(common.ETHChain, item, routers, vaults), NotNil)
	item, routers = parse(deposit(routerNew, tknTestToken, 1024), deposit(routerOld, tknTestToken, 1))
	c.Check(routers, DeepEquals, []ecommon.Address{routerNew, routerOld})
	c.Check(CheckDepositRouter(common.ETHChain, item, routers, vaults), NotNil)
	item, routers = parse(deposit(routerNew, NativeTokenAddr, 1024), deposit(routerOld, tknTestToken, 1))
	c.Check(routers, DeepEquals, []ecommon.Address{routerOld})
	c.Check(CheckDepositRouter(common.ETHChain, item, routers, vaults), NotNil)

	// native deposits return no router to check, whichever known router emitted them
	for _, router := range []ecommon.Address{routerNew, routerOld} {
		item, routers = parse(deposit(router, NativeTokenAddr, 1024))
		c.Assert(item.Coins, HasLen, 1)
		c.Check(item.Coins[0].Amount.Uint64(), Equals, uint64(1024))
		c.Check(routers, HasLen, 0)
		c.Check(CheckDepositRouter(common.ETHChain, item, routers, vaults), IsNil)
	}
	// native through another router next to an ERC-20 through the vault's own router
	item, routers = parse(deposit(routerOld, NativeTokenAddr, 1024), deposit(routerNew, tknTestToken, 7))
	c.Check(item.Coins, HasLen, 2)
	c.Check(routers, DeepEquals, []ecommon.Address{routerNew})
	c.Check(CheckDepositRouter(common.ETHChain, item, routers, vaults), IsNil)

	// a router is listed once; spoofed Deposit topics from non-routers are not credited
	_, routers = parse(deposit(routerNew, tknTestToken, 1), deposit(routerNew, tknTestToken, 2), deposit(aggregator, tknTestToken, 3))
	c.Check(routers, DeepEquals, []ecommon.Address{routerNew})

	// a deposit whose coins a later router event replaces does not contribute
	item, routers = parse(deposit(routerOld, tknTestToken, 1024),
		t.getTransferOutEvent(routerNew.Hex(), user, vault, NativeTokenAddr, big.NewInt(7), "OUT:"+types2.GetRandomTxHash().String()))
	c.Check(item.Coins, HasLen, 1)
	c.Check(item.Coins[0].Amount.Uint64(), Equals, uint64(7))
	c.Check(routers, HasLen, 0)

	// a transferOut of an unknown asset stops parsing but keeps the deposits before it,
	// so their routers are still returned
	emptyAsset := "0x1111111111111111111111111111111111111111"
	stopping := NewSmartContractLogParser(knownRouters, func(token string) (common.Asset, error) {
		if strings.EqualFold(token, emptyAsset) {
			return common.EmptyAsset, nil
		}
		return mockAssetResolver(token)
	}, mockTokenDecimalResolver, mockAmountConverter, t.abi, common.ETHAsset, 0)
	item = &stypes.TxInItem{Sender: user}
	_, _, routers, err := stopping.GetTxInItemDeposits([]*etypes.Log{
		deposit(routerOld, tknTestToken, 1024),
		t.getTransferOutEvent(routerNew.Hex(), user, vault, emptyAsset, big.NewInt(7), "OUT:"+types2.GetRandomTxHash().String()),
	}, item)
	c.Assert(err, IsNil)
	c.Check(item.Coins, HasLen, 1)
	c.Check(routers, DeepEquals, []ecommon.Address{routerOld})
	c.Check(CheckDepositRouter(common.ETHChain, item, routers, vaults), NotNil)
}
