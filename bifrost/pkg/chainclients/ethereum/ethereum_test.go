package ethereum

import (
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	cKeys "github.com/cosmos/cosmos-sdk/crypto/keyring"
	"github.com/magiconair/properties/assert"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func TestETHPackage(t *testing.T) { TestingT(t) }

type EthereumSuite struct {
	thordir  string
	thorKeys *mayaclient.Keys
	bridge   mayaclient.MayachainBridge
	m        *metrics.Metrics
	server   *httptest.Server
	mimir    map[string]int64 // served by the mock bridge at /mayachain/mimir/key/<key>
}

var _ = Suite(&EthereumSuite{})

var m *metrics.Metrics

func GetMetricForTest(c *C) *metrics.Metrics {
	if m == nil {
		var err error
		m, err = metrics.NewMetrics(config.BifrostMetricsConfiguration{
			Enabled:      false,
			ListenPort:   9000,
			ReadTimeout:  time.Second,
			WriteTimeout: time.Second,
			Chains:       common.Chains{common.ETHChain},
		})
		c.Assert(m, NotNil)
		c.Assert(err, IsNil)
	}
	return m
}

func (s *EthereumSuite) SetUpTest(c *C) {
	s.m = GetMetricForTest(c)
	c.Assert(s.m, NotNil)
	types2.SetupConfigForTest()
	c.Assert(os.Setenv("NET", "testnet"), IsNil)

	s.mimir = map[string]int64{}
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if key := strings.TrimPrefix(req.RequestURI, mayaclient.MimirEndpoint+"/key/"); key != req.RequestURI {
			if v, ok := s.mimir[key]; ok {
				_, err := rw.Write([]byte(strconv.FormatInt(v, 10)))
				c.Assert(err, IsNil)
				return
			}
		}
		switch req.RequestURI {
		case mayaclient.MayachainConstants:
			_, err := rw.Write([]byte(`{"int_64_values":{"TokenOutboundMaxGasMultiplier":3,"AggregatorOutboundMaxGasMultiplier":10}}`))
			c.Assert(err, IsNil)
		case mayaclient.ChainVersionEndpoint:
			_, err := rw.Write([]byte(`{"current":"` + types2.GetCurrentVersion().String() + `"}`))
			c.Assert(err, IsNil)
		case mayaclient.PubKeysEndpoint:
			priKey, _ := s.thorKeys.GetPrivateKey()
			tm, _ := codec.ToTmPubKeyInterface(priKey.PubKey())
			pk, err := common.NewPubKeyFromCrypto(tm)
			c.Assert(err, IsNil)
			content, err := os.ReadFile("../../../../test/fixtures/endpoints/vaults/pubKeys.json")
			c.Assert(err, IsNil)
			var pubKeysVault openapi.VaultPubkeysResponse
			c.Assert(json.Unmarshal(content, &pubKeysVault), IsNil)
			chain := common.ETHChain.String()
			router := "0xE65e9d372F8cAcc7b6dfcd4af6507851Ed31bb44"
			pubKeysVault.Asgard = append(pubKeysVault.Asgard, openapi.VaultInfo{
				PubKey: pk.String(),
				Routers: []openapi.VaultRouter{
					{
						Chain:  &chain,
						Router: &router,
					},
				},
			})
			buf, err := json.MarshalIndent(pubKeysVault, "", "	")
			c.Assert(err, IsNil)
			_, err = rw.Write(buf)
			c.Assert(err, IsNil)
		case mayaclient.InboundAddressesEndpoint:
			httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/inbound_addresses/inbound_addresses.json")
		case mayaclient.AsgardVault:
			httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/vaults/asgard.json")
		case mayaclient.LastBlockEndpoint:
			httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/lastblock/root.json")
		case mayaclient.NodeAccountEndpoint:
			httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/nodeaccount/template.json")
		case "/mayachain/mimir/key/MaxUTXOsToSpend":
			_, err := rw.Write([]byte(`-1`))
			c.Assert(err, IsNil)
		case "/mayachain/mimir/key/ConfMultiplierBasisPoints-ETH":
			_, err := rw.Write([]byte(fmt.Sprintf("%d", shared.ETHChainConfig.ConfMultiplierBasisPoints)))
			c.Assert(err, IsNil)
		case "/mayachain/mimir/key/MaxConfirmations-ETH":
			_, err := rw.Write([]byte(fmt.Sprintf("%d", shared.ETHChainConfig.MaxConfirmations)))
			c.Assert(err, IsNil)
		default:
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
			if rpcRequest.Method == "eth_getBalance" {
				var params []interface{}
				err = json.Unmarshal(rpcRequest.Params, &params)
				c.Assert(err, IsNil)
				// check if it is asking for pending balance
				if len(params) > 1 {
					if val, ok := params[1].(string); ok && val == "pending" {
						// Return 5 ETH for pending requests
						// standard tests (send 1-2 ETH) will pass.
						// regression test (send 6 ETH) will fail (correctly).
						_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x4563918244F40000"}`))
						c.Assert(err, IsNil)
						return
					}
				}
				_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x8ac7230489e80000"}`))
				c.Assert(err, IsNil)
			}
			if rpcRequest.Method == "eth_getTransactionCount" {
				_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x0"}`))
				c.Assert(err, IsNil)
			}
			if rpcRequest.Method == "eth_chainId" {
				_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0xf"}`))
				c.Assert(err, IsNil)
			}
			if rpcRequest.Method == "eth_gasPrice" {
				_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x1"}`))
				c.Assert(err, IsNil)
			}
			if rpcRequest.Method == "eth_estimateGas" {
				_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x493df"}`))
				c.Assert(err, IsNil)
			}
			if rpcRequest.Method == "eth_getBlockByNumber" {
				_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"difficulty":"0x2","extraData":"0xd88301090e846765746888676f312e31342e32856c696e757800000000000000ef855333e6b03b825c2f1381f111e278232688e21ba8c36aa35689505d9470704420825b302cd70cc6610f1334a3d7c801ac4b8871bd9f0692c1c96f0f60ee0f01","gasLimit":"0x7a1200","gasUsed":"0xfbc9","hash":"0x45f139a64f563e12f61824a4b44edc2c955818d176b160538ae24f566a006c00","logsBloom":"0x00000000000000000002000000000000000000100000000000000000000000000000000000000000000000000000000000000800000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000400000000000800000000080000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000001000000000000004000000000000000000000000000000000400000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000","miner":"0x0000000000000000000000000000000000000000","mixHash":"0x0000000000000000000000000000000000000000000000000000000000000000","nonce":"0x0000000000000000","number":"0x7","parentHash":"0x2f202f8aa7355e77bfbdcd63c08f7c4e43e0bcca61b45fe6a2bdb950d777fa38","receiptsRoot":"0xe1cf0352843e29447633b9f1710e443f2582691e4278febf322c0bb7f86202cc","sha3Uncles":"0x1dcc4de8dec75d7aab85b567b6ccd41ad312451b948a7413f0a142fd40d49347","size":"0x38c","stateRoot":"0x303f9a24ba76fa8f350d36f4cef139e6be023f95646e2602cf9e6f939f91beea","timestamp":"0x5fde861b","totalDifficulty":"0xf","transactions":[{"blockHash":"0x45f139a64f563e12f61824a4b44edc2c955818d176b160538ae24f566a006c00","blockNumber":"0x7","from":"0xfb337706200a55009e6bbd41e4dc164d59bc9aa2","gas":"0x17cdc","gasPrice":"0x1","hash":"0x042602a2dff77111f3e711ab7c81adbcbc9a2d87973f4afb8dc0f2856021ec74","input":"0x31a053cf000000000000000000000000fd5111db462a68cfd6df19fb110dc8e9116a90e9000000000000000000000000000000000000000000000000000000000000004000000000000000000000000000000000000000000000000000000000000000444f55543a3841313034343144354241424535443444434138443531324646363236313039394135343741393739394536334337323238384530453742303534313444433200000000000000000000000000000000000000000000000000000000","nonce":"0x0","to":"0xe65e9d372f8cacc7b6dfcd4af6507851ed31bb44","transactionIndex":"0x0","value":"0xd6d8","v":"0x41","r":"0xbce697be8572d1543cd8c191c409cee2b4999a538e707286b5e14f7e8ff442b8","s":"0x4b8f8e8a14fb60dbe981f6ddbb31300bbc2ce8753ad6b82bdce8147280cd8e43"}],"transactionsRoot":"0xd42e9b932bffb89da313a7f9370d83c2fb4082a2d8ff162b70dcb36330a476db","uncles":[]}}`))
				c.Assert(err, IsNil)
			}
			if rpcRequest.Method == "eth_sendRawTransaction" {
				_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x88df016429689c079f3b2f6ad39fa052532c56795b733da78a91ebe6a713944b"}`))
				c.Assert(err, IsNil)
			}
			if rpcRequest.Method == "eth_getTransactionReceipt" {
				_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{
				"transactionHash":"0x88df016429689c079f3b2f6ad39fa052532c56795b733da78a91ebe6a713944b",
				"transactionIndex":"0x0",
				"blockNumber":"0x1",
				"blockHash":"0x78bfef68fccd4507f9f4804ba5c65eb2f928ea45b3383ade88aaa720f1209cba",
				"cumulativeGasUsed":"0xc350",
				"contractAddress":"0x2a65aca4d5fc5b5c859090a6c34d164135398226",
				"gasUsed":"0x4dc",
				"logsBloom":"0x00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000",
				"logs":[],
				"status":"0x1"
			}}`))
				c.Assert(err, IsNil)
			}
			if rpcRequest.Method == "eth_blockNumber" {
				_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x7"}`))
				c.Assert(err, IsNil)
			}
			if rpcRequest.Method == "eth_getBlockByNumber" {
				_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{
				"difficulty": "0x31962a3fc82b",
				"extraData": "0x4477617266506f6f6c",
				"gasLimit": "0x47c3d8",
				"gasUsed": "0x0",
				"hash": "0x78bfef68fccd4507f9f4804ba5c65eb2f928ea45b3383ade88aaa720f1209cba",
				"logsBloom": "0x00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000",
				"miner": "0x2a65aca4d5fc5b5c859090a6c34d164135398226",
				"nonce": "0xa5e8fb780cc2cd5e",
				"number": "0x1",
				"parentHash": "0x8b535592eb3192017a527bbf8e3596da86b3abea51d6257898b2ced9d3a83826",
				"receiptsRoot": "0x56e81f171bcc55a6ff8345e692c0f86e5b48e01b996cadc001622fb5e363b421",
				"sha3Uncles": "0x1dcc4de8dec75d7aab85b567b6ccd41ad312451b948a7413f0a142fd40d49347",
				"size": "0x20e",
				"stateRoot": "0xdc6ed0a382e50edfedb6bd296892690eb97eb3fc88fd55088d5ea753c48253dc",
				"timestamp": "0x579f4981",
				"totalDifficulty": "0x25cff06a0d96f4bee",
				"transactions": [],
				"transactionsRoot": "0x56e81f171bcc55a6ff8345e692c0f86e5b48e01b996cadc001622fb5e363b421",
				"uncles": [
		]}}`))
				c.Assert(err, IsNil)
			}
			if rpcRequest.Method == "eth_call" {
				switch string(rpcRequest.Params) {
				case `[{"from":"0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da","input":"0x03b6a6730000000000000000000000009f4aab49a9cd8fc54dcb3701846f608a6f2c44da0000000000000000000000003b7fa4dd21c6f9ba3ca375217ead7cab9d6bf483","to":"0xe65e9d372f8cacc7b6dfcd4af6507851ed31bb44"},"latest"]`:
					_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x0000000000000000000000000000000000000000000000000000000000000012"}`))
					c.Assert(err, IsNil)
				case `[{"data":"0x95d89b41","from":"0x0000000000000000000000000000000000000000","to":"0x3b7fa4dd21c6f9ba3ca375217ead7cab9d6bf483"},"latest"]`:
					_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x00000000000000000000000000000000000000000000000000000000000000200000000000000000000000000000000000000000000000000000000000000003544b4e0000000000000000000000000000000000000000000000000000000000"}`))
					c.Assert(err, IsNil)
				default:
					// Return a small valid value for other token balance/metadata calls.
					_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x0000000000000000000000000000000000000000000000000000000000000012"}`))
					c.Assert(err, IsNil)
				}
			}
		}
	}))
	s.server = server
	cfg := config.BifrostClientConfiguration{
		ChainID:         "mayachain",
		ChainHost:       server.Listener.Addr().String(),
		SignerName:      "bob",
		SignerPasswd:    "password",
		ChainHomeFolder: s.thordir,
	}

	kb := cKeys.NewInMemory()
	_, _, err := kb.NewMnemonic(cfg.SignerName, cKeys.English, cmd.BASEChainHDPath, cfg.SignerPasswd, hd.Secp256k1)
	c.Assert(err, IsNil)
	s.thorKeys = mayaclient.NewKeysWithKeybase(kb, cfg.SignerName, cfg.SignerPasswd)
	s.bridge, err = mayaclient.NewMayachainBridge(cfg, s.m, s.thorKeys)
	c.Assert(err, IsNil)
}

func (s *EthereumSuite) TearDownTest(c *C) {
	c.Assert(os.Unsetenv("NET"), IsNil)

	if err := os.RemoveAll(s.thordir); err != nil {
		c.Error(err)
	}
}

func (s *EthereumSuite) TestNewClient(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	poolMgr := mayaclient.NewPoolMgr(s.bridge)

	// bridge is nil
	e, err := NewClient(s.thorKeys, config.BifrostChainConfiguration{}, nil, nil, s.m, pubkeyMgr, poolMgr)
	c.Assert(e, IsNil)
	c.Assert(err, NotNil)

	// pubkey manager is nil
	e, err = NewClient(s.thorKeys, config.BifrostChainConfiguration{}, nil, s.bridge, s.m, nil, poolMgr)
	c.Assert(e, IsNil)
	c.Assert(err, NotNil)

	// pubkey manager is nil
	e, err = NewClient(s.thorKeys, config.BifrostChainConfiguration{}, nil, s.bridge, s.m, pubkeyMgr, nil)
	c.Assert(e, IsNil)
	c.Assert(err, NotNil)
	// pubkey manager is nil
	e, err = NewClient(nil, config.BifrostChainConfiguration{}, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(e, IsNil)
	c.Assert(err, NotNil)
}

func (s *EthereumSuite) TestConvertSigningAmount(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	poolMgr := mayaclient.NewPoolMgr(s.bridge)
	e, err := NewClient(s.thorKeys, config.BifrostChainConfiguration{
		ExpectedChainID: 15, // mock rpc eth_chainId
		RPCHost:         "http://" + s.server.Listener.Addr().String(),
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:   1, // avoids querying thorchain for block height
			HTTPRequestTimeout: time.Second,
		},
	}, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(err, IsNil)
	c.Assert(e, NotNil)
	c.Assert(e.ethScanner.tokens.SaveTokenMeta("TKN", "0x3b7FA4dd21c6f9BA3ca375217EAD7CAb9D6bF483", 18), IsNil)
	c.Assert(e.ethScanner.tokens.SaveTokenMeta("TKX", "0x3b7FA4dd21c6f9BA3ca375217EAD7CAb9D6bF482", 8), IsNil)
	result := e.convertSigningAmount(big.NewInt(100), "0x3b7FA4dd21c6f9BA3ca375217EAD7CAb9D6bF483")
	c.Assert(result.Uint64(), Equals, uint64(100*common.One*100))
	result = e.convertSigningAmount(big.NewInt(100000000), "0x3b7FA4dd21c6f9BA3ca375217EAD7CAb9D6bF482")
	c.Assert(result.Uint64(), Equals, uint64(100000000))
}

func TestGetTokenAddressFromAsset(t *testing.T) {
	token := getTokenAddressFromAsset(common.ETHAsset)
	assert.Equal(t, token, ethToken)
	a, err := common.NewAsset("ETH.TKN-0x3b7FA4dd21c6f9BA3ca375217EAD7CAb9D6bF483")
	assert.Equal(t, err, nil)
	token = getTokenAddressFromAsset(a)
	assert.Equal(t, token, "0X3B7FA4DD21C6F9BA3CA375217EAD7CAB9D6BF483")
}

func (s *EthereumSuite) TestClient(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	poolMgr := mayaclient.NewPoolMgr(s.bridge)
	e, err := NewClient(s.thorKeys, config.BifrostChainConfiguration{}, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(e, IsNil)
	c.Assert(err, NotNil)
	e2, err2 := NewClient(s.thorKeys, config.BifrostChainConfiguration{
		ExpectedChainID: 15, // mock rpc eth_chainId
		RPCHost:         "http://" + s.server.Listener.Addr().String(),
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:   1, // avoids querying thorchain for block height
			HTTPRequestTimeout: time.Second,
		},
		ChainID: common.ETHChain, // Important for determining gas rate units.
	}, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(err2, IsNil)
	c.Assert(e2, NotNil)
	e2.signingReady.Store(true) // Mark ready for tests that don't call Start()
	c.Assert(pubkeyMgr.Start(), IsNil)
	defer func() { c.Assert(pubkeyMgr.Stop(), IsNil) }()
	c.Check(e2.GetChain(), Equals, common.ETHChain)
	height, err := e2.GetHeight()
	c.Assert(err, IsNil)
	c.Check(height, Equals, int64(7))
	gasPrice := e2.GetGasPrice()
	c.Check(gasPrice.Uint64(), Equals, uint64(initialGasPrice))

	acct, err := e2.GetAccount(types2.GetRandomPubKey(), nil)
	c.Assert(err, IsNil)
	c.Check(acct.Sequence, Equals, int64(0))
	c.Check(acct.Coins[0].Amount.Uint64(), Equals, uint64(10*common.One))
	pk := types2.GetRandomPubKey()
	addr := e2.GetAddress(pk)
	c.Check(len(addr), Equals, 42)
	_, err = e2.BroadcastTx(stypes.TxOutItem{}, []byte(`{
		"from":"0xa7d9ddbe1f17865597fbd27ec712455208b6b76d",
		"gas":"0xc350",
		"gasPrice":"0x4a817c800",
		"input":"0x68656c6c6f21",
		"nonce":"0x15",
		"to":"0xf02c1c8e6114b1dbe8937a39260b5b0a374432bb",
		"transactionIndex":"0x41",
		"value":"0xf3dbb76162000",
		"v":"0x25",
		"r":"0x1b5e176d927f8e9ab405058b2d2457392da3e20f328b16ddabcebc33eaac5fea",
		"s":"0x4ba69724e8f69de52f0125ad8b3c5c2cef33019bac3249e2c0a2192766d1721c"
	}`))
	c.Assert(err, IsNil)
	input := []byte(`{
    "height": 1,
    "tx_array": [
        {
            "vault_pub_key": "tmayapub1addwnpepq2mza4j4vplyjw295pkq8j2dan627lz6vufeu22pjx5vnnyjted5vgs8xc7",
            "chain": "ETH",
			"from_address":"0xa7d9ddbe1f17865597fbd27ec712455208b6b76d",
            "to_address": "0xde0b295669a9fd93d5f28d9ec85e40f4cb697bae",
            "coin": {
                "asset": "ETH.ETH",
                "amount": "194765912"
            },
            "max_gas": [
                {
                    "asset": "ETH.ETH",
                    "amount": "600000"
                }
            ],
			"gas_rate":10
        }
    ]
}`) // gas_rate is 10 gwei
	var txOut stypes.TxOut
	err = json.Unmarshal(input, &txOut)
	c.Assert(err, IsNil)

	txOut.TxArray[0].VaultPubKey = e2.kw.GetPubKey()
	c.Logf(txOut.TxArray[0].VaultPubKey.String())
	c.Logf(e2.kw.GetPubKey().String())
	out := txOut.TxArray[0].TxOutItem(txOut.Height)
	out.Chain = common.ETHChain
	out.Memo = "OUT:B6BD1A69831B9CCC0A1E9939E9AFBFCA144C427B3F61E176EBDCB14E57981C1B"
	r, _, obs, err := e2.SignTx(out, 1)
	c.Assert(err, IsNil)
	c.Assert(r, NotNil)
	c.Assert(obs, NotNil)
	fromAddr, err := out.VaultPubKey.GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	c.Assert(obs.Sender, Equals, fromAddr.String())

	_, err = e2.BroadcastTx(out, r)
	c.Assert(err, IsNil)
}

func (s *EthereumSuite) TestGetAccount(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	poolMgr := mayaclient.NewPoolMgr(s.bridge)
	e, err := NewClient(s.thorKeys, config.BifrostChainConfiguration{
		ExpectedChainID: 15, // mock rpc eth_chainId
		RPCHost:         "http://" + s.server.Listener.Addr().String(),
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:   1, // avoids querying thorchain for block height
			HTTPRequestTimeout: time.Second,
		},
	}, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(err, IsNil)
	c.Assert(e, NotNil)
	c.Assert(pubkeyMgr.Start(), IsNil)
	defer func() { c.Assert(pubkeyMgr.Stop(), IsNil) }()
	acct, err := e.GetAccountByAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da", nil)
	c.Assert(err, IsNil)
	c.Assert(acct.Sequence, Equals, int64(0))
	b, err := e.GetBalance("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da", "0x3b7FA4dd21c6f9BA3ca375217EAD7CAb9D6bF483", nil, "0xE65e9d372F8cAcc7b6dfcd4af6507851Ed31bb44")
	c.Assert(err, IsNil)
	c.Assert(b, NotNil)
}

func (s *EthereumSuite) TestGetVaultBalancesUsesVaultCoins(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	poolMgr := mayaclient.NewPoolMgr(s.bridge)
	e, err := NewClient(s.thorKeys, config.BifrostChainConfiguration{
		ExpectedChainID: 15, // mock rpc eth_chainId
		ChainID:         common.ETHChain,
		RPCHost:         "http://" + s.server.Listener.Addr().String(),
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:   1,
			HTTPRequestTimeout: time.Second,
		},
	}, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(err, IsNil)
	c.Assert(e, NotNil)
	c.Assert(pubkeyMgr.Start(), IsNil)
	defer func() { c.Assert(pubkeyMgr.Stop(), IsNil) }()

	// Node-local token metadata must not expand the solvency coin set.
	c.Assert(e.ethScanner.tokens.SaveTokenMeta("RAZE", "0x5EAA69B29F99C84FE5DE8200340B4E9B4AB38EAC", 18), IsNil)
	c.Assert(e.ethScanner.tokens.SaveTokenMeta("FLIP", "0x826180541412D574CF1336D22C0C0A287822678A", 18), IsNil)

	tkn, err := common.NewAsset("ETH.TKN-0X3B7FA4DD21C6F9BA3CA375217EAD7CAB9D6BF483")
	c.Assert(err, IsNil)
	usdc, err := common.NewAsset("ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48")
	c.Assert(err, IsNil)
	vault := types2.Vault{Coins: common.NewCoins(
		common.NewCoin(usdc, cosmos.NewUint(1)),
		common.NewCoin(common.BTCAsset, cosmos.NewUint(1)),
		common.NewCoin(common.ETHAsset, cosmos.NewUint(1)),
		common.NewCoin(tkn, cosmos.NewUint(1)),
		common.NewCoin(usdc, cosmos.NewUint(2)),
	), Routers: []types2.ChainContract{{Chain: common.ETHChain, Router: "0xE65e9d372F8cAcc7b6dfcd4af6507851Ed31bb44"}}}

	coins, err := e.GetVaultBalances("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da", nil, vault)
	c.Assert(err, IsNil)
	c.Assert(coins, HasLen, 3)
	c.Assert(coins[0].Asset.Equals(common.ETHAsset), Equals, true)
	c.Assert(coins[0].Amount.Uint64(), Equals, uint64(10*common.One))
	c.Assert(coins[1].Asset.Equals(tkn), Equals, true)
	c.Assert(coins[1].Amount.IsZero(), Equals, true)
	c.Assert(coins[2].Asset.Equals(usdc), Equals, true)
	c.Assert(coins[2].Amount.IsZero(), Equals, true)
}

func (s *EthereumSuite) TestSignETHTx(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	poolMgr := mayaclient.NewPoolMgr(s.bridge)
	e, err := NewClient(s.thorKeys, config.BifrostChainConfiguration{
		ExpectedChainID: 15, // mock rpc eth_chainId
		RPCHost:         "http://" + s.server.Listener.Addr().String(),
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:   1, // avoids querying thorchain for block height
			HTTPRequestTimeout: time.Second,
			MaxGasLimit:        80000,
		},
		ChainID: common.ETHChain, // Important for determining gas rate units.
	}, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(err, IsNil)
	c.Assert(e, NotNil)
	e.signingReady.Store(true) // Mark ready for tests that don't call Start()
	c.Assert(pubkeyMgr.Start(), IsNil)
	defer func() { c.Assert(pubkeyMgr.Stop(), IsNil) }()
	pubkeys := pubkeyMgr.GetAlgoPubKeys(common.SigningAlgoSecp256k1)
	addr, err := pubkeys[len(pubkeys)-1].GetAddress(common.ETHChain)
	c.Assert(err, IsNil)

	// Not ETH chain
	result, _, obs, err := e.SignTx(stypes.TxOutItem{
		Chain:       common.BTCChain,
		ToAddress:   addr,
		VaultPubKey: "",
	}, 1)
	c.Assert(err, NotNil)
	c.Assert(result, IsNil)
	c.Assert(obs, IsNil)

	// to address is empty
	result, _, obs, err = e.SignTx(stypes.TxOutItem{
		Chain:       common.ETHChain,
		VaultPubKey: "",
	}, 1)
	c.Assert(err, NotNil)
	c.Assert(result, IsNil)
	c.Assert(obs, IsNil)

	// vault pub key is empty
	result, _, obs, err = e.SignTx(stypes.TxOutItem{
		Chain:       common.ETHChain,
		ToAddress:   addr,
		VaultPubKey: "",
	}, 1)
	c.Assert(err, NotNil)
	c.Assert(result, IsNil)
	c.Assert(obs, IsNil)

	// memo is empty
	result, _, obs, err = e.SignTx(stypes.TxOutItem{
		Chain:       common.ETHChain,
		ToAddress:   addr,
		VaultPubKey: e.localPubKey,
	}, 1)
	c.Assert(err, NotNil)
	c.Assert(result, IsNil)
	c.Assert(obs, IsNil)

	// memo can't be parsed
	result, _, obs, err = e.SignTx(stypes.TxOutItem{
		Chain:       common.ETHChain,
		ToAddress:   addr,
		VaultPubKey: e.localPubKey,
		Memo:        "whatever",
	}, 1)
	c.Assert(err, NotNil)
	c.Assert(result, IsNil)
	c.Assert(obs, IsNil)

	// memo is inbound
	result, _, obs, err = e.SignTx(stypes.TxOutItem{
		Chain:       common.ETHChain,
		ToAddress:   addr,
		VaultPubKey: e.localPubKey,
		Memo:        "swap:ETH.ETH",
	}, 1)
	c.Assert(err, NotNil)
	c.Assert(result, IsNil)
	c.Assert(obs, IsNil)

	// Outbound
	result, _, obs, err = e.SignTx(stypes.TxOutItem{
		Chain:       common.ETHChain,
		ToAddress:   addr,
		VaultPubKey: e.localPubKey,
		Coins: common.Coins{
			common.NewCoin(common.ETHAsset, cosmos.NewUint(common.One)),
		},
		MaxGas: common.Gas{
			common.NewCoin(common.ETHAsset, cosmos.NewUint(e.cfg.BlockScanner.MaxGasLimit*8)),
		},
		GasRate: 10, // 10 gwei
		Memo:    "OUT:4D91ADAFA69765E7805B5FF2F3A0BA1DBE69E37A1CFCD20C48B99C528AA3EE87",
	}, 1)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	c.Assert(obs, NotNil)
	fromAddr, err := e.localPubKey.GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	c.Assert(obs.Sender, Equals, fromAddr.String())

	asset, err := common.NewAsset("ETH.TKN-0X3B7FA4DD21C6F9BA3CA375217EAD7CAB9D6BF483")
	c.Assert(err, IsNil)

	// Outbound
	result, _, obs, err = e.SignTx(stypes.TxOutItem{
		Chain:       common.ETHChain,
		ToAddress:   addr,
		VaultPubKey: e.localPubKey,
		Coins: common.Coins{
			common.NewCoin(asset, cosmos.NewUint(common.One)),
		},
		MaxGas: common.Gas{
			common.NewCoin(common.ETHAsset, cosmos.NewUint(e.cfg.BlockScanner.MaxGasLimit*8)),
		},
		GasRate: 1,
		Memo:    "OUT:4D91ADAFA69765E7805B5FF2F3A0BA1DBE69E37A1CFCD20C48B99C528AA3EE87",
	}, 1)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	c.Assert(obs, NotNil)
	fromAddr, err = e.localPubKey.GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	c.Assert(obs.Sender, Equals, fromAddr.String())

	// refund
	result, _, obs, err = e.SignTx(stypes.TxOutItem{
		Chain:       common.ETHChain,
		ToAddress:   addr,
		VaultPubKey: e.localPubKey,
		Coins: common.Coins{
			common.NewCoin(common.ETHAsset, cosmos.NewUint(common.One)),
		},
		MaxGas: common.Gas{
			common.NewCoin(common.ETHAsset, cosmos.NewUint(e.cfg.BlockScanner.MaxGasLimit*8)),
		},
		GasRate: 1,
		Memo:    "REFUND:4D91ADAFA69765E7805B5FF2F3A0BA1DBE69E37A1CFCD20C48B99C528AA3EE87",
	}, 1)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	c.Assert(obs, NotNil)
	fromAddr, err = e.localPubKey.GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	c.Assert(obs.Sender, Equals, fromAddr.String())

	// refund
	result, _, obs, err = e.SignTx(stypes.TxOutItem{
		Chain:       common.ETHChain,
		ToAddress:   addr,
		VaultPubKey: e.localPubKey,
		Coins: common.Coins{
			common.NewCoin(asset, cosmos.NewUint(common.One)),
		},
		MaxGas: common.Gas{
			common.NewCoin(common.ETHAsset, cosmos.NewUint(e.cfg.BlockScanner.MaxGasLimit*8)),
		},
		GasRate: 1,
		Memo:    "OUT:4D91ADAFA69765E7805B5FF2F3A0BA1DBE69E37A1CFCD20C48B99C528AA3EE87",
	}, 1)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	c.Assert(obs, NotNil)
	fromAddr, err = e.localPubKey.GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	c.Assert(obs.Sender, Equals, fromAddr.String())

	// migrate
	result, _, obs, err = e.SignTx(stypes.TxOutItem{
		Chain:       common.ETHChain,
		ToAddress:   addr,
		VaultPubKey: e.localPubKey,
		Coins: common.Coins{
			common.NewCoin(common.ETHAsset, cosmos.NewUint(common.One)),
		},
		MaxGas: common.Gas{
			common.NewCoin(common.ETHAsset, cosmos.NewUint(e.cfg.BlockScanner.MaxGasLimit*8)),
		},
		GasRate: 1,
		Memo:    "MIGRATE:1024",
	}, 1)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	c.Assert(obs, NotNil)
	fromAddr, err = e.localPubKey.GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	c.Assert(obs.Sender, Equals, fromAddr.String())

	// migrate
	result, _, obs, err = e.SignTx(stypes.TxOutItem{
		Chain:       common.ETHChain,
		ToAddress:   addr,
		VaultPubKey: e.localPubKey,
		Coins: common.Coins{
			common.NewCoin(asset, cosmos.NewUint(common.One)),
		},
		MaxGas: common.Gas{
			common.NewCoin(common.ETHAsset, cosmos.NewUint(e.cfg.BlockScanner.MaxGasLimit*8)),
		},
		GasRate: 1,
		Memo:    "MIGRATE:1024",
	}, 1)
	c.Assert(err, IsNil)
	c.Assert(result, NotNil)
	c.Assert(obs, NotNil)
	fromAddr, err = e.localPubKey.GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	c.Assert(obs.Sender, Equals, fromAddr.String())
}

func (s *EthereumSuite) TestSignTxChecksMemLiability(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	poolMgr := mayaclient.NewPoolMgr(s.bridge)
	e, err := NewClient(s.thorKeys, config.BifrostChainConfiguration{
		ExpectedChainID: 15, // mock rpc eth_chainId
		RPCHost:         "http://" + s.server.Listener.Addr().String(),
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:   1,
			HTTPRequestTimeout: time.Second,
		},
		ChainID: common.ETHChain,
	}, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(err, IsNil)
	c.Assert(e, NotNil)
	e.signingReady.Store(true) // Mark ready for tests that don't call Start()
	c.Assert(pubkeyMgr.Start(), IsNil)
	defer func() { c.Assert(pubkeyMgr.Stop(), IsNil) }()

	// Test: In-Memory Liability Tracking
	// The mock for eth_getBalance returns 10 ETH for "latest".
	// First Transaction (5 ETH + ~1.5 ETH fee) should SUCCEED and record liability.
	// Second Transaction (5 ETH + ~1.5 ETH fee) should FAIL because:
	//   EffectiveBalance = LatestBalance(10) - Liability(~6.5) = ~3.5 ETH < Required(~6.5 ETH)

	txOutItem1 := stypes.TxOutItem{
		Chain:       common.ETHChain,
		ToAddress:   types2.GetRandomETHAddress(),
		VaultPubKey: e.localPubKey,
		Coins:       common.Coins{common.NewCoin(common.ETHAsset, cosmos.NewUint(5*common.One))}, // 5 ETH
		Memo:        "MIGRATE:100",
		GasRate:     5,
		MaxGas:      common.Gas(common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(common.One)))),
	}

	// First transaction should succeed
	rawTx1, _, _, err := e.SignTx(txOutItem1, 100)
	c.Assert(err, IsNil, Commentf("First SignTx should succeed"))
	c.Assert(rawTx1, NotNil)

	// Verify liability was recorded
	c.Assert(len(e.pendingLiabilities[e.kw.GetPubKey().String()]) > 0 || len(e.pendingLiabilities) > 0, Equals, true, Commentf("Liability should be recorded"))

	// Second transaction, at the next nonce (the mock always reports nonce 0), should
	// fail due to accumulated liability
	nextNonce, err := json.Marshal(uint64(1))
	c.Assert(err, IsNil)
	txOutItem2 := stypes.TxOutItem{
		Checkpoint:  nextNonce,
		Chain:       common.ETHChain,
		ToAddress:   types2.GetRandomETHAddress(),
		VaultPubKey: e.localPubKey,
		Coins:       common.Coins{common.NewCoin(common.ETHAsset, cosmos.NewUint(5*common.One))}, // 5 ETH
		Memo:        "MIGRATE:101",
		GasRate:     5,
		MaxGas:      common.Gas(common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(common.One)))),
	}

	rawTx2, _, _, err := e.SignTx(txOutItem2, 101)
	c.Assert(err, NotNil, Commentf("Second SignTx should fail due to liability"))
	c.Assert(err.Error(), Matches, "insufficient gas asset balance.*")
	c.Assert(rawTx2, IsNil)
}

func (s *EthereumSuite) TestGetAsgardAddresses(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	poolMgr := mayaclient.NewPoolMgr(s.bridge)
	e, err := NewClient(s.thorKeys, config.BifrostChainConfiguration{
		ExpectedChainID: 15, // mock rpc eth_chainId
		RPCHost:         "http://" + s.server.Listener.Addr().String(),
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:   1, // avoids querying thorchain for block height
			HTTPRequestTimeout: time.Second,
		},
	}, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(err, IsNil)
	c.Assert(e, NotNil)
	c.Assert(pubkeyMgr.Start(), IsNil)
	defer func() { c.Assert(pubkeyMgr.Stop(), IsNil) }()
	addresses, err := e.getAsgardAddresses()
	c.Assert(err, IsNil)
	c.Assert(addresses, NotNil)
}

func (s *EthereumSuite) TestGetConfirmationCount(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	poolMgr := mayaclient.NewPoolMgr(s.bridge)
	e, err := NewClient(s.thorKeys, config.BifrostChainConfiguration{
		ExpectedChainID: 15, // mock rpc eth_chainId
		RPCHost:         "http://" + s.server.Listener.Addr().String(),
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:   1, // avoids querying thorchain for block height
			HTTPRequestTimeout: time.Second,
		},
	}, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(err, IsNil)
	c.Assert(e, NotNil)
	c.Assert(pubkeyMgr.Start(), IsNil)
	defer func() {
		c.Assert(pubkeyMgr.Stop(), IsNil)
	}()

	asgardAddresses, err := e.getAsgardAddresses()
	c.Assert(err, IsNil)
	pubkey := types2.GetRandomPubKey()
	addr, err := pubkey.GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	c.Assert(e.GetConfirmationCount(stypes.TxIn{}), Equals, int64(0))
	c.Assert(e.GetConfirmationCount(stypes.TxIn{
		Chain: common.ETHChain,
		TxArray: []*stypes.TxInItem{
			{
				BlockHeight:         1,
				Tx:                  "4D91ADAFA69765E7805B5FF2F3A0BA1DBE69E37A1CFCD20C48B99C528AA3EE87",
				Memo:                "Not Sure",
				Sender:              addr.String(),
				To:                  addr.String(),
				ObservedVaultPubKey: pubkey,
			},
		},
		MemPool: true,
	}), Equals, int64(0))

	c.Assert(e.GetConfirmationCount(stypes.TxIn{
		Chain: common.ETHChain,
		TxArray: []*stypes.TxInItem{
			{
				BlockHeight: 1,
				Tx:          "4D91ADAFA69765E7805B5FF2F3A0BA1DBE69E37A1CFCD20C48B99C528AA3EE87",
				Memo:        "Not Sure",
				Sender:      addr.String(),
				To:          asgardAddresses[0].String(),
				Coins: common.Coins{
					common.NewCoin(common.ETHAsset, cosmos.NewUint(1000000)),
				},
				ObservedVaultPubKey: pubkey,
			},
		},
		MemPool: false,
	}), Equals, int64(2))
	c.Assert(e.GetConfirmationCount(stypes.TxIn{
		Chain: common.ETHChain,
		TxArray: []*stypes.TxInItem{
			{
				BlockHeight: 1,
				Tx:          "4D91ADAFA69765E7805B5FF2F3A0BA1DBE69E37A1CFCD20C48B99C528AA3EE87",
				Memo:        "Not Sure",
				Sender:      addr.String(),
				To:          asgardAddresses[0].String(),
				Coins: common.Coins{
					common.NewCoin(common.ETHAsset, cosmos.NewUint(3e8)),
				},
				ObservedVaultPubKey: pubkey,
			},
		},
		MemPool: false,
	}), Equals, int64(2))

	// test conf multiplier basis points
	c.Assert(e.GetConfirmationCount(stypes.TxIn{
		Chain: common.ETHChain,
		TxArray: []*stypes.TxInItem{
			{
				BlockHeight: 1,
				Tx:          "4D91ADAFA69765E7805B5FF2F3A0BA1DBE69E37A1CFCD20C48B99C528AA3EE87",
				Memo:        "Not Sure",
				Sender:      addr.String(),
				To:          asgardAddresses[0].String(),
				Coins: common.Coins{
					common.NewCoin(common.ETHAsset, cosmos.NewUint(3e9)),
				},
				ObservedVaultPubKey: pubkey,
			},
		},
		MemPool: false,
	}), Equals, int64(2))

	// test max confirmations
	c.Assert(e.GetConfirmationCount(stypes.TxIn{
		Chain: common.ETHChain,
		TxArray: []*stypes.TxInItem{
			{
				BlockHeight: 1,
				Tx:          "4D91ADAFA69765E7805B5FF2F3A0BA1DBE69E37A1CFCD20C48B99C528AA3EE87",
				Memo:        "Not Sure",
				Sender:      addr.String(),
				To:          asgardAddresses[0].String(),
				Coins: common.Coins{
					common.NewCoin(common.ETHAsset, cosmos.NewUint(8e9)),
				},
				ObservedVaultPubKey: pubkey,
			},
		},
		MemPool: false,
	}), Equals, int64(2))
}

// TestSignTxHeadroomFollowsOnChainMultiplier: the gas headroom bifrost signs a
// non-gas-asset outbound with is the on-chain TokenOutboundMaxGasMultiplier
// (mimir, else constant), the same value consensus validates against, so the
// two cannot drift (MR !812 review). The mock estimates 299,999 gas units;
// this suite signs at an effective 20 gwei, so MaxGas of 400,000 (1e8 units)
// is 200,000 units, which only covers the estimate once multiplied by 3.
func (s *EthereumSuite) TestSignTxHeadroomFollowsOnChainMultiplier(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	poolMgr := mayaclient.NewPoolMgr(s.bridge)
	e, err := NewClient(s.thorKeys, config.BifrostChainConfiguration{
		ExpectedChainID: 15, // mock rpc eth_chainId
		ChainID:         common.ETHChain,
		RPCHost:         "http://" + s.server.Listener.Addr().String(),
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:   1,
			HTTPRequestTimeout: time.Second,
			MaxGasLimit:        80000,
		},
	}, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(err, IsNil)
	e.signingReady.Store(true)
	c.Assert(pubkeyMgr.Start(), IsNil)
	defer func() { c.Assert(pubkeyMgr.Stop(), IsNil) }()
	pubkeys := pubkeyMgr.GetPubKeys()
	addr, err := pubkeys[len(pubkeys)-1].GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	asset, err := common.NewAsset("ETH.TKN-0X3B7FA4DD21C6F9BA3CA375217EAD7CAB9D6BF483")
	c.Assert(err, IsNil)

	item := func(memo string) stypes.TxOutItem {
		return stypes.TxOutItem{
			Chain:       common.ETHChain,
			ToAddress:   addr,
			VaultPubKey: e.localPubKey,
			Coins:       common.Coins{common.NewCoin(asset, cosmos.NewUint(common.One))},
			MaxGas:      common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(400000))},
			GasRate:     1,
			Memo:        memo,
		}
	}

	// mimir lowers the headroom to 1x: the estimate no longer fits, signer aborts
	s.mimir["TokenOutboundMaxGasMultiplier"] = 1
	mayaclient.FlushHTTPResponseCache()
	raw, _, _, err := e.SignTx(item("OUT:4D91ADAFA69765E7805B5FF2F3A0BA1DBE69E37A1CFCD20C48B99C528AA3EE87"), 1)
	c.Assert(err, IsNil)
	c.Assert(raw, IsNil, Commentf("with a 1x headroom the estimated gas exceeds the ceiling and signing must abort"))

	// mimir unset (-1): the constant default of 3x applies and the tx signs
	s.mimir["TokenOutboundMaxGasMultiplier"] = -1
	mayaclient.FlushHTTPResponseCache()
	raw, _, _, err = e.SignTx(item("OUT:4D91ADAFA69765E7805B5FF2F3A0BA1DBE69E37A1CFCD20C48B99C528AA3EE88"), 2)
	c.Assert(err, IsNil)
	c.Assert(raw, NotNil, Commentf("with the constant 3x headroom the estimate fits and the tx signs"))
}

// TestNewClientRejectsUnexpectedChainID: the mock rpc reports chain id 15, which is
// not ETH's built-in id, so the client refuses to start unless 15 is pinned.
func (s *EthereumSuite) TestNewClientRejectsUnexpectedChainID(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	poolMgr := mayaclient.NewPoolMgr(s.bridge)
	cfg := config.BifrostChainConfiguration{
		RPCHost: "http://" + s.server.Listener.Addr().String(),
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:   1,
			HTTPRequestTimeout: time.Second,
		},
	}
	_, err = NewClient(s.thorKeys, cfg, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(err, NotNil)
	c.Check(strings.Contains(err.Error(), "chain id"), Equals, true)

	cfg.ExpectedChainID = 15
	e, err := NewClient(s.thorKeys, cfg, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(err, IsNil)
	c.Check(e.chainID.Int64(), Equals, int64(15))
	c.Check(e.kw.ChainID().Int64(), Equals, int64(15))
}
