package ethereum

import (
	"math/big"
	"strings"

	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	ecrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	. "gopkg.in/check.v1"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/tokenlist"
)

type ETHDepositRouterScanSuite struct{}

var _ = Suite(&ETHDepositRouterScanSuite{})

// ethRouterVaults is a pubkey manager knowing two routers and one vault whose router
// is the first.
type ethRouterVaults struct {
	pubkeymanager.PubKeyValidator
	vault   string
	routers []common.Address
}

func (v ethRouterVaults) IsValidPoolAddress(addr string, chain common.Chain) (bool, common.ChainPoolInfo) {
	if strings.EqualFold(addr, v.vault) {
		return true, common.ChainPoolInfo{Chain: chain, PubKey: common.PubKey("vault"), PoolAddress: common.Address(addr)}
	}
	return false, common.EmptyChainPoolInfo
}

func (v ethRouterVaults) GetContracts(common.Chain) []common.Address { return v.routers }

func (v ethRouterVaults) GetContract(_ common.Chain, pk common.PubKey) common.Address {
	if pk == common.PubKey("vault") {
		return v.routers[0]
	}
	return common.NoAddress
}

// TestETHIgnoredDepositFromAnotherRouterKeepsValidDeposit: the scanner's router check
// used to cover every Deposit event from a known router, so a zero-amount or
// unparsable Deposit event from another router dropped a valid deposit through the
// vault's own router (MR !885 review). It also dropped native ETH deposited through
// another known router, which that router had already forwarded to the vault, so
// the ETH was neither credited nor refunded (MR !885 review). A positive ERC-20
// deposit credited through the other router, which stays there as allowance, is
// still dropped.
func (s *ETHDepositRouterScanSuite) TestETHIgnoredDepositFromAnotherRouterKeepsValidDeposit(c *C) {
	chainID := big.NewInt(1)
	signer := etypes.NewPragueSigner(chainID)
	vaultRouter := ecommon.HexToAddress("0xe65e9d372f8cacc7b6dfcd4af6507851ed31bb44")
	otherRouter := ecommon.HexToAddress("0x17ab05351fc94a1a67bf3f56ddbb941ae6c63e25")
	vault := ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da")

	vaultABI, _, err := evm.GetContractABI(routerContractABI, erc20ContractABI)
	c.Assert(err, IsNil)
	depositEvt, ok := vaultABI.Events["Deposit"]
	c.Assert(ok, Equals, true)
	// an ERC-20 the scanner resolves from its cache, without RPC
	usdc := "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48"
	usdcAsset, err := common.NewAsset("ETH.USDC-" + strings.ToUpper(usdc))
	c.Assert(err, IsNil)
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	tokens, err := evm.NewLevelDBTokenMeta(db, prefixTokenMeta)
	c.Assert(err, IsNil)
	c.Assert(tokens.SaveTokenMeta("USDC", usdc, 6), IsNil)

	depositAsset := func(router ecommon.Address, asset string, amount int64) *etypes.Log {
		data, packErr := depositEvt.Inputs.NonIndexed().Pack(big.NewInt(amount), "SWAP:ETH.ETH")
		c.Assert(packErr, IsNil)
		return &etypes.Log{
			Address: router,
			Topics: []ecommon.Hash{
				depositEvt.ID,
				ecommon.BytesToHash(vault.Bytes()),
				ecommon.BytesToHash(ecommon.HexToAddress(asset).Bytes()),
			},
			Data: data,
		}
	}
	deposit := func(router ecommon.Address, amount int64) *etypes.Log {
		return depositAsset(router, evm.NativeTokenAddr, amount)
	}
	unparsable := &etypes.Log{Address: otherRouter, Topics: []ecommon.Hash{depositEvt.ID}, Data: []byte{1, 2, 3}}

	e := ethGasTestScanner("1.136.0", chainID)
	e.vaultABI = vaultABI
	e.tokens = tokens
	e.whitelistTokens = []tokenlist.ERC20Token{{Address: usdc, Symbol: "USDC", Decimals: 6}}
	e.pubkeyMgr = ethRouterVaults{vault: vault.String(), routers: []common.Address{
		common.Address(vaultRouter.Hex()), common.Address(otherRouter.Hex()),
	}}

	userKey, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	tx, err := etypes.SignNewTx(userKey, signer, &etypes.LegacyTx{
		To: &vaultRouter, Value: big.NewInt(1e18), Gas: 100000, GasPrice: big.NewInt(25e9),
	})
	c.Assert(err, IsNil)
	observe := func(logs ...*etypes.Log) *stypes.TxInItem {
		item, scanErr := e.getTxInFromSmartContract(tx, &etypes.Receipt{
			Status: 1, GasUsed: 50000, EffectiveGasPrice: big.NewInt(25e9), Logs: logs,
		}, 0)
		c.Assert(scanErr, IsNil)
		return item
	}

	for _, ignored := range []*etypes.Log{deposit(otherRouter, 0), unparsable} {
		got := observe(deposit(vaultRouter, 1e18), ignored)
		c.Assert(got, NotNil)
		c.Check(strings.EqualFold(got.To, vault.String()), Equals, true)
		c.Check(got.Coins.GetCoin(common.ETHAsset).Amount.Uint64(), Equals, uint64(common.One))
		c.Assert(observe(ignored, deposit(vaultRouter, 1e18)), NotNil)
	}

	// native ETH through another known router is already in the vault: credited
	got := observe(deposit(otherRouter, 1e18))
	c.Assert(got, NotNil)
	c.Check(got.Coins.GetCoin(common.ETHAsset).Amount.Uint64(), Equals, uint64(common.One))
	got = observe(deposit(vaultRouter, 1e18), deposit(otherRouter, 1e10))
	c.Assert(got, NotNil)
	c.Check(got.Coins, HasLen, 2) // one coin per credited Deposit event

	// an ERC-20 deposit stays in the emitting router as allowance
	got = observe(depositAsset(vaultRouter, usdc, 1e6))
	c.Assert(got, NotNil)
	c.Check(got.Coins.GetCoin(usdcAsset).Amount.Uint64(), Equals, uint64(common.One))
	c.Check(observe(depositAsset(otherRouter, usdc, 1e6)), IsNil)
	c.Check(observe(deposit(vaultRouter, 1e18), depositAsset(otherRouter, usdc, 1e6)), IsNil)

	// native through another router next to an ERC-20 through the vault's own router
	got = observe(deposit(otherRouter, 1e18), depositAsset(vaultRouter, usdc, 1e6))
	c.Assert(got, NotNil)
	c.Check(got.Coins, HasLen, 2)
	c.Check(got.Coins.GetCoin(common.ETHAsset).Amount.Uint64(), Equals, uint64(common.One))
	c.Check(got.Coins.GetCoin(usdcAsset).Amount.Uint64(), Equals, uint64(common.One))
}
