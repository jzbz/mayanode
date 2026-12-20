package ethereum

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/ethclient"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type ETHVaultRouterSuite struct{}

var _ = Suite(&ETHVaultRouterSuite{})

func (s *ETHVaultRouterSuite) TestGetBalanceUsesGivenRouter(c *C) {
	var target string
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		c.Assert(err, IsNil)
		var r struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		c.Assert(json.Unmarshal(body, &r), IsNil)
		c.Assert(r.Method, Equals, "eth_call")
		var call struct {
			To string `json:"to"`
		}
		c.Assert(json.Unmarshal(r.Params[0], &call), IsNil)
		target = strings.ToLower(call.To)
		_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x0000000000000000000000000000000000000000000000000de0b6b3a7640000"}`))
		c.Assert(err, IsNil)
	}))
	defer server.Close()
	ethClient, err := ethclient.Dial(server.URL)
	c.Assert(err, IsNil)
	vaultABI, _, err := evm.GetContractABI(routerContractABI, erc20ContractABI)
	c.Assert(err, IsNil)
	client := &Client{
		cfg:      config.BifrostChainConfiguration{ChainID: common.ETHChain, BlockScanner: config.BifrostBlockScannerConfiguration{HTTPRequestTimeout: time.Second}},
		client:   ethClient,
		vaultABI: vaultABI,
	}
	erc20 := "0x3b7FA4dd21c6f9BA3ca375217EAD7CAb9D6bF483"
	vault := types2.Vault{Routers: []types2.ChainContract{{Chain: common.ETHChain, Router: "0x17aB05351fC94a1a67Bf3f56DdbB941aE6c63E25"}}}
	router := client.vaultRouter(vault)
	c.Check(router.String(), Equals, "0x17aB05351fC94a1a67Bf3f56DdbB941aE6c63E25")

	b, err := client.GetBalance("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da", erc20, nil, router)
	c.Assert(err, IsNil)
	c.Check(b.String(), Equals, "1000000000000000000")
	c.Check(target, Equals, "0x17ab05351fc94a1a67bf3f56ddbb941ae6c63e25")

	_, err = client.GetBalance("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da", erc20, nil, common.NoAddress)
	c.Assert(err, NotNil)
}
