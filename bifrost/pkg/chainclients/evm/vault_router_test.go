package evm

import (
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	ethclient "github.com/ethereum/go-ethereum/ethclient"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type VaultRouterSuite struct{}

var _ = Suite(&VaultRouterSuite{})

// allowanceServer answers eth_call with 1e18 and records the contract each call went to.
func allowanceServer(c *C) (*httptest.Server, func() []string) {
	var mu sync.Mutex
	var targets []string
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		c.Assert(err, IsNil)
		var r struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		c.Assert(json.Unmarshal(body, &r), IsNil)
		switch r.Method {
		case "eth_call":
			var call struct {
				To string `json:"to"`
			}
			c.Assert(json.Unmarshal(r.Params[0], &call), IsNil)
			mu.Lock()
			targets = append(targets, strings.ToLower(call.To))
			mu.Unlock()
			_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x0000000000000000000000000000000000000000000000000de0b6b3a7640000"}`))
		case "eth_getBalance":
			_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x0"}`))
		default:
			c.Fatalf("unexpected rpc %s", r.Method)
		}
		c.Assert(err, IsNil)
	}))
	return server, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), targets...)
	}
}

// TestVaultBalancesUseVaultRouter: solvency reads each vault's token allowance from
// that vault's router, not from the first router bifrost knows about.
func (s *VaultRouterSuite) TestVaultBalancesUseVaultRouter(c *C) {
	server, targets := allowanceServer(c)
	defer server.Close()
	ethClient, err := ethclient.Dial(server.URL)
	c.Assert(err, IsNil)
	storage, err := blockscanner.NewBlockScannerStorage("", config.LevelDBOptions{})
	c.Assert(err, IsNil)
	tm, err := evm.NewTokenManager(storage.GetInternalDb(), "avax-tokenmeta-", common.AVAXAsset, defaultDecimals,
		time.Second, nil, ethClient, routerContractABI, erc20ContractABI)
	c.Assert(err, IsNil)
	erc20Addr := "0x333c3310824b7c685133F2BeDb2CA4b8b4DF633d"
	c.Assert(tm.SaveTokenMeta("TKN", erc20Addr, 18), IsNil)

	client := &EVMClient{
		cfg:        config.BifrostChainConfiguration{ChainID: common.AVAXChain},
		evmScanner: &EVMScanner{tokenManager: tm},
	}
	tkn, err := common.NewAsset("AVAX.TKN-0X333C3310824B7C685133F2BEDB2CA4B8B4DF633D")
	c.Assert(err, IsNil)
	oldRouter := "0x17ab05351fc94a1a67bf3f56ddbb941ae6c63e25"
	newRouter := "0xe65e9d372f8cacc7b6dfcd4af6507851ed31bb44"
	for _, router := range []string{oldRouter, newRouter} {
		vault := types2.Vault{
			Coins:   common.NewCoins(common.NewCoin(tkn, cosmos.NewUint(1))),
			Routers: []types2.ChainContract{{Chain: common.AVAXChain, Router: common.Address(router)}},
		}
		var coins common.Coins
		coins, err = client.GetVaultBalances("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da", nil, vault)
		c.Assert(err, IsNil)
		c.Assert(coins, HasLen, 1)
		c.Check(coins[0].Amount.Uint64(), Equals, uint64(common.One))
		got := targets()
		c.Assert(len(got) > 0, Equals, true)
		c.Check(got[len(got)-1], Equals, router)
	}

	// a token balance without a router is an error, never a guess
	_, err = client.GetBalance("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da", erc20Addr, nil, common.NoAddress)
	c.Assert(err, NotNil)
	// native balance needs no router
	b, err := client.GetBalance("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da", evm.NativeTokenAddr, big.NewInt(1), common.NoAddress)
	c.Assert(err, IsNil)
	c.Check(b.Sign(), Equals, 0)
}
