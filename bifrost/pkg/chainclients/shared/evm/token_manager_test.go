package evm

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/tokenlist"
	. "gopkg.in/check.v1"
)

//go:embed abi/router.json
var routerContractABI string

//go:embed abi/erc20.json
var erc20ContractABI string

type TokenManagerTestSuite struct {
	prefix string
	client *ethclient.Client
}

var testWhiteList = []tokenlist.ERC20Token{
	{
		Address: "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48",
		Symbol:  "USDC",
	},
	{
		Address: "0xB0b86991c6218b36c1d19D4a2e9Eb0cE3606eB49",
		Symbol:  "TKN",
	},
	{
		Address: "0x1f9840a85d5aF5bf1D1762F925BDADdC4201F984",
		Symbol:  "UNI",
	},
}

func TestPackage(t *testing.T) { TestingT(t) }

var _ = Suite(&TokenManagerTestSuite{})

func getTestEthClient(c *C) (*ethclient.Client, error) {
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		c.Assert(err, IsNil)
		type RPCRequest struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      interface{}     `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		var rpcRequest RPCRequest
		err = json.Unmarshal(body, &rpcRequest)
		c.Assert(err, IsNil)
		if rpcRequest.Method == "eth_chainId" {
			_, err := rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x539"}`))
			c.Assert(err, IsNil)
		}
		if rpcRequest.Method == "eth_gasPrice" {
			_, err := rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x1"}`))
			c.Assert(err, IsNil)
		}
		if rpcRequest.Method == "eth_call" {
			symbolInput := "0x95d89b41"
			decimalsInput := "0x313ce567"

			// Symbol Call
			if strings.Contains(string(rpcRequest.Params), symbolInput) {
				// TKN
				_, err := rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x544B4E"}`))
				c.Assert(err, IsNil)

				// Decimal call
			} else if strings.Contains(string(rpcRequest.Params), decimalsInput) {
				// 18, ABI-encoded (a failed decimals() lookup no longer defaults to 18)
				_, err := rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x0000000000000000000000000000000000000000000000000000000000000012"}`))
				c.Assert(err, IsNil)
				return
			}
			_, err := rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x0"}`))
			c.Assert(err, IsNil)
		}
	}))
	return ethclient.Dial(server.URL)
}

func (s *TokenManagerTestSuite) SetUpSuite(c *C) {
	ethClient, err := getTestEthClient(c)
	c.Assert(err, IsNil)
	s.client = ethClient
	s.prefix = "eth-tokenmeta-"
}

func (s *TokenManagerTestSuite) TestSaveAndGet(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)
	manager, err := NewTokenManager(db, s.prefix, common.ETHAsset, 18, time.Second, testWhiteList, s.client, routerContractABI, erc20ContractABI)
	c.Assert(err, IsNil)

	// Test non-whitelisted token gets rejected
	tether := "0xdAC17F958D2ee523a2206206994597C13D831ec7"
	_, err = manager.GetTokenMeta(tether)
	c.Assert(err.Error(), Equals, "token: 0xdAC17F958D2ee523a2206206994597C13D831ec7 is not whitelisted")

	// Test whitelisted token gets saved
	usdc := "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48"
	meta, err := manager.GetTokenMeta(usdc)
	c.Assert(err, IsNil)
	c.Assert(meta.Decimal, Equals, uint64(18))
	c.Assert(meta.Symbol, Equals, "TKN")
}

func (s *TokenManagerTestSuite) TestConvertAmounts(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)
	manager, err := NewTokenManager(db, s.prefix, common.ETHAsset, 18, time.Second, testWhiteList, s.client, routerContractABI, erc20ContractABI)
	c.Assert(err, IsNil)

	err = manager.SaveTokenMeta("0xB0b86991c6218b36c1d19D4a2e9Eb0cE3606eB49", "TKN", 9)
	c.Assert(err, IsNil)

	convertedAmt := manager.ConvertSigningAmount(big.NewInt(123), "0xB0b86991c6218b36c1d19D4a2e9Eb0cE3606eB49")
	c.Assert(convertedAmt.Int64(), Equals, int64(1230000000000))
}

func (s *TokenManagerTestSuite) TestGetDecimals(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)
	manager, err := NewTokenManager(db, s.prefix, common.ETHAsset, 18, time.Second, testWhiteList, s.client, routerContractABI, erc20ContractABI)
	c.Assert(err, IsNil)

	err = manager.SaveTokenMeta("TKN", "0xB0b86991c6218b36c1d19D4a2e9Eb0cE3606eB49", 9)
	c.Assert(err, IsNil)

	err = manager.SaveTokenMeta("USDC", "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48", 6)
	c.Assert(err, IsNil)

	decimals := manager.GetTokenDecimalsForTHORChain(NativeTokenAddr)
	c.Assert(decimals, Equals, int64(0))

	decimals = manager.GetTokenDecimalsForTHORChain("0xB0b86991c6218b36c1d19D4a2e9Eb0cE3606eB49")
	c.Assert(decimals, Equals, int64(0))

	decimals = manager.GetTokenDecimalsForTHORChain("0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48")
	c.Assert(decimals, Equals, int64(6))
}

func (s *TokenManagerTestSuite) TestSanitiseSymbol(c *C) {
	// Test normal symbols remain unchanged
	c.Assert(sanitiseSymbol("USDC", "0xA0b86991c6218b36c1d19D4a2e9Eb0cE3606eB48"), Equals, "USDC")
	c.Assert(sanitiseSymbol("ETH", "0x0000000000000000000000000000000000000000"), Equals, "ETH")

	// Test special character replacements for regular tokens
	// reserved and invalid characters are removed, so the asset parses (THORNode 89c6fc0f64)
	other := "0x1234567890123456789012345678901234567890"
	for in, want := range map[string]string{
		"TOKEN.TEST": "TOKENTEST",
		"TOKEN-TEST": "TOKENTEST",
		"USD+":       "USD",
		"DAI.e":      "DAIe",
		"TOKEN*TEST": "TOKENTEST", // cached by an older bifrost
		"TOKEN#TEST": "TOKENTEST", // cached by an older bifrost
	} {
		sym := sanitiseSymbol(in, other)
		c.Check(sym, Equals, want, Commentf("%s", in))
		asset, err := common.NewAsset(fmt.Sprintf("AVAX.%s-%s", sym, strings.ToUpper(other)))
		c.Assert(err, IsNil, Commentf("%s", in))
		c.Check(asset.Ticker.String(), Equals, strings.ToUpper(want))
	}

	// Test USDT on Arbitrum with special ₮ character
	arbUsdtAddress := "0xFd086bC7CD5C481DCC9C85ebE478A1C0b69FCbb9"
	c.Assert(sanitiseSymbol("USD₮0", arbUsdtAddress), Equals, "USDT")
	c.Assert(sanitiseSymbol("USD₮", arbUsdtAddress), Equals, "USDT")
	c.Assert(sanitiseSymbol("usd₮0", arbUsdtAddress), Equals, "USDT") // case insensitive

	// Test with Ŧ (different from ₮)
	c.Assert(sanitiseSymbol("USDŦ", arbUsdtAddress), Equals, "USDŦ")
	c.Assert(sanitiseSymbol("usdŦ0", arbUsdtAddress), Equals, "usdŦ0") // case insensitive

	// Test that USD₮ on other addresses is not changed to USDT
	otherAddress := "0x0000000000000000000000000000000000000001"
	c.Assert(sanitiseSymbol("USD₮0", otherAddress), Equals, "USD₮0")

	// Test that normal USDT on ARB address is not changed
	c.Assert(sanitiseSymbol("USDT", arbUsdtAddress), Equals, "USDT")
}
