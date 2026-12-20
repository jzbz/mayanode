package observer

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	cKeys "github.com/cosmos/cosmos-sdk/crypto/keyring"
	lru "github.com/hashicorp/golang-lru"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/rs/zerolog/log"
	ctypes "gitlab.com/thorchain/binance-sdk/common/types"
	txType "gitlab.com/thorchain/binance-sdk/types/tx"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/binance"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/bitcoin"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/bitcoincash"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/ethereum"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain"
	mayachainTypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func TestPackage(t *testing.T) { TestingT(t) }

type ObserverSuite struct {
	m        *metrics.Metrics
	thordir  string
	thorKeys *mayaclient.Keys
	bridge   mayaclient.MayachainBridge
	b        *binance.Binance
}

var _ = Suite(&ObserverSuite{})

const binanceNodeInfo = `{"node_info":{"protocol_version":{"p2p":7,"block":10,"app":0},"id":"7bbe02b44f45fb8f73981c13bb21b19b30e2658d","listen_addr":"10.201.42.4:27146","network":"Binance-Chain-Ganges","version":"0.31.5","channels":"3640202122233038","moniker":"Kita","other":{"tx_index":"on","rpc_address":"tcp://0.0.0.0:27147"}},"sync_info":{"latest_block_hash":"BFADEA1DC558D23CB80564AA3C08C863929E4CC93E43C4925D96219114489DC0","latest_app_hash":"1115D879135E2492A947CF3EB9FE055B9813581084EFE3686A6466C2EC12DB7A","latest_block_height":0,"latest_block_time":"2019-08-25T00:54:02.906908056Z","catching_up":false},"validator_info":{"address":"E0DD72609CC106210D1AA13936CB67B93A0AEE21","pub_key":[4,34,67,57,104,143,1,46,100,157,228,142,36,24,128,9,46,170,143,106,160,244,241,75,252,249,224,199,105,23,192,182],"voting_power":100000000000}}`

var status = fmt.Sprintf(`{ "jsonrpc": "2.0", "id": "", "result": %s}`, binanceNodeInfo)

const accountInfo string = `{
  "jsonrpc": "2.0",
  "id": "",
  "result": {
    "response": {
      "value": "S9xMJwr/CAoUgT5JOfFWeyGXBP/CrU31i94BCHkSDAoHMDAwLTBFMRCiUhIOCgdBQUEtRUI4EJCFogQSEQoIQUdSSS1CRDIQouubj/8CEg4KCEFMSVMtOTVCEIXFPRIRCgdBTk4tNDU3EICQprf5pQISEgoIQVRPTS0yMEMQgIDpg7HeFhIOCgdBVlQtQjc0EIqg/h4SDQoHQkMxLTNBMRCQv28SDQoDQk5CELLzuMXDvhASEQoHQk5OLTQxMRCAkKa3+aUCEhAKCUJUQy5CLTkxOBDwqf41EhIKCUJUTUdMLUM3MhDxx52H+gUSEQoHQ05OLTIxMBCAkKa3+aUCEhUKCkNPU01PUy01ODcQ8Ybm677a6FgSDwoIQ09USS1EMTMQyK7iBBINCgdEQzEtNEI4EJC/bxIRCghEVUlULTMxQxDU+fGWwwMSDgoHRURVLUREMBCM+9lCEg8KB0ZSSS1ENUYQyaiJ9SkSDgoHSUFBLUM4MRDk18AEEg4KB0lCQi04REUQ5NfABBIOCgdJQ0MtNkVGEOTXwAQSDgoHSURELTUxNhDk18AEEg4KB0lFRS1EQ0EQ5NfABBIOCgdJRkYtODA0EOTXwAQSDgoHSUdHLTAxMxDk18AEEg4KB0lISC1ENEUQ5NfABBIOCgdJSUktMjVDEOTXwAQSDgoHSUpKLTY1RRDk18AEEhIKCktPR0U0OC0zNUQQgMivoCUSDQoHTEMxLTdGQxCQv28SDwoHTENRLUFDNRDO5ZyDIhIQCgdNRkgtOUI1ENb6yYbSJBIKCghOQVNDLTEzNxINCgdOQzEtMjc5EJC/bxINCgdOQzItMjQ5EO6TVhIPCgdPQ0ItQjk1EIDIr6AlEhAKB1BJQy1GNDAQouubj/8CEg4KB1BQQy0wMEEQtLDpYRIRCgdRQlgtQUY1EICi/KevmgESDQoHUkJULUNCNxCFxT0SDQoHUkMxLTk0MxCQv28SDQoHUkMxLUExRRCQv28SDQoHUkMxLUY0ORCQv28SDgoHU1ZDLUExNBCi99oIEg0KB1RDMS1GNDMQkL9vEg8KB1RFRC1ERjIQwP3LzgUSEwoIVEVTVC0wNzUQgICE/qbe4RESEAoIVEVTVC01OTkQgJzNymQSEwoIVEVTVC03OEYQgICE/qbe4RESEwoIVEVTVC1EM0YQgICE/qbe4RESDgoHVEZBLTNCNBD8590CEg8KB1RHVC05RkMQ7KCu73sSDgoHVFNULUQ1NxCAhK9fEg4KB1RTVy02RkQQgMLXLxIPCgdVQ1gtQ0M4EIHPg5sFEg8KB1VETy02MzgQwYbx4xISEwoKVVNEVC5CLUI3QxDsxNuFhQQSEAoJV1dXNzYtQThGEJC+mQISDgoHWFNYLTA3MhC1o/AEEg4KB1lMQy1EOEIQ5aq0ZBIPCgdaQ0ItQjM2EIDkl9ASEg4KCVpFQlJBLTE2RBDoBxIOCgdaWlotMjFFEPTl1QYaJuta6YchAhOb3ZXecsIqwqKw+HhTscyi6K35xYpKaJx10yYwE0QaINLlGCh3"
    }
  }
}`

const accountInfoWithMemoFlag string = `
{
  "jsonrpc": "2.0",
  "id": "",
  "result": {
    "response": {
      "value": "S9xMJwpDChQmefkgNkKwoDDRn/aGeQyZIQ0TKhom61rphyEDAZiSiqsU7aoacPPMYg+1FOYq1cFAi/52RJ5moAaoWLcg9VEoASgB"
    }
  }
}`

func (s *ObserverSuite) NewMockBinanceInstance(c *C, jsonData string) {
	var err error
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		c.Logf("requestUri:%s", req.RequestURI)
		if strings.EqualFold(req.RequestURI, "/abci_query?path=%22%2Faccount%2Ftbnb1yeuljgpkg2c2qvx3nlmgv7gvnyss6ye2u8rasf%22") { // nolint
			_, err = rw.Write([]byte(accountInfoWithMemoFlag))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/abci_query?") {
			if _, err = rw.Write([]byte(accountInfo)); err != nil {
				c.Error(err)
			}
		} else if strings.HasPrefix(req.RequestURI, "/status") {
			if _, err = rw.Write([]byte(status)); err != nil {
				c.Error(err)
			}
		} else if req.RequestURI == "/abci_info" {
			_, err = rw.Write([]byte(`{ "jsonrpc": "2.0", "id": "", "result": { "response": { "data": "BNBChain", "last_block_height": "0", "last_block_app_hash": "pwx4TJjXu3yaF6dNfLQ9F4nwAhjIqmzE8fNa+RXwAzQ=" } } }`))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/block") {
			_, err = rw.Write([]byte(`{ "jsonrpc": "2.0", "id": "", "result": { "block": { "header": { "height": "1" } } } }`))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/tx_search") {
			_, err = rw.Write([]byte(jsonData))
			c.Assert(err, IsNil)
		}
	}))

	blockHeightDiscoverBackoff, _ := time.ParseDuration("1s")
	blockRetryInterval, _ := time.ParseDuration("10s")
	httpRequestTimeout, _ := time.ParseDuration("30s")
	s.b, err = binance.NewBinance(s.thorKeys, config.BifrostChainConfiguration{RPCHost: server.URL, BlockScanner: config.BifrostBlockScannerConfiguration{
		RPCHost:                    server.URL,
		BlockScanProcessors:        1,
		BlockHeightDiscoverBackoff: blockHeightDiscoverBackoff,
		BlockRetryInterval:         blockRetryInterval,
		ChainID:                    common.BNBChain,
		HTTPRequestTimeout:         httpRequestTimeout,
		HTTPRequestReadTimeout:     httpRequestTimeout,
		HTTPRequestWriteTimeout:    httpRequestTimeout,
		MaxHTTPRequestRetry:        10,
		StartBlockHeight:           1, // avoids querying mayachain for block height
		EnforceBlockHeight:         true,
	}}, nil, s.bridge, s.m)
	c.Assert(err, IsNil)
	c.Assert(s.b, NotNil)
}

func (s *ObserverSuite) SetUpSuite(c *C) {
	var err error
	s.m, err = metrics.NewMetrics(config.BifrostMetricsConfiguration{
		Enabled:      false,
		ListenPort:   9000,
		ReadTimeout:  time.Second,
		WriteTimeout: time.Second,
		Chains:       common.Chains{common.BNBChain},
	})
	c.Assert(s.m, NotNil)
	c.Assert(err, IsNil)

	ns := strconv.Itoa(time.Now().Nanosecond())
	types2.SetupConfigForTest()
	ctypes.Network = ctypes.TestNetwork
	c.Assert(os.Setenv("NET", "testnet"), IsNil)

	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.RequestURI, "/errata") { // nolint
			_, err = rw.Write([]byte(`{ "jsonrpc": "2.0", "id": "E7FDA9DE4D0AD37D823813CB5BC0D6E69AB0D41BB666B65B965D12D24A3AE83C", "result": { "height": "1", "txhash": "AAAA000000000000000000000000000000000000000000000000000000000000", "logs": [{"success": "true", "log": ""}] } }`))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, mayaclient.MimirEndpoint) {
			var buf []byte
			buf, err = os.ReadFile("../../test/fixtures/endpoints/mimir/mimir.json")
			c.Assert(err, IsNil)
			_, err = rw.Write(buf)
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/mayachain/lastblock/BNB") {
			_, err = rw.Write([]byte(`[{ "chain": "BNB", "lastobservedin": 0, "lastsignedout": 0, "mayachain": 0 }]`))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/mayachain/lastblock") {
			_, err = rw.Write([]byte(`[{ "chain": "BASEChain", "lastobservedin": 0, "lastsignedout": 0, "mayachain": 0 }]`))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/auth/accounts/") {
			_, err = rw.Write([]byte(`{ "jsonrpc": "2.0", "id": "", "result": { "height": "0", "result": { "value": { "account_number": "0", "sequence": "0" } } } |`))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/mayachain/vaults/pubkeys") {
			_, err = rw.Write([]byte(`{ "jsonrpc": "2.0", "id": "", "result": { "asgard": ["tmayapub1addwnpepq2jgpsw2lalzuk7sgtmyakj7l6890f5cfpwjyfp8k4y4t7cw2vk8vvgpt43"], "yggdrasil": ["tmayapub1addwnpepqdqvd4r84lq9m54m5kk9sf4k6kdgavvch723pcgadulxd6ey9u70kujkcf2"] } }`))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/mayachain/keysign") {
			_, err = rw.Write([]byte(`{"chains":{}}`))
			c.Assert(err, IsNil)
		} else if strings.HasSuffix(req.RequestURI, "/signers") {
			_, err = rw.Write([]byte(`[
  "tmayapub1addwnpepqflvfv08t6qt95lmttd6wpf3ss8wx63e9vf6fvyuj2yy6nnyna5769e5dlr",
  "tmayapub1addwnpepq2flfr96skc5lkwdv0n5xjsnhmuju20x3zndgu42zd8dtkrud9m2vmzp38f",
  "tmayapub1addwnpepqwhnus6xs4208d4ynm05lv493amz3fexfjfx4vptntedd7k0ajlcu40le0r"
]`))
			c.Assert(err, IsNil)

		} else if req.RequestURI == "/mayachain/mayaname/all-good" {
			_, err = rw.Write([]byte(`{
				"name": "all-good",
				"expire_block_height": 10000,
				"owner": "tmaya1tdfqy34uptx207scymqsy4k5uzfmry5sffuam7",
				"aliases": [
					{"chain": "BNB", "address": "tbnb1yycn4mh6ffwpjf584t8lpp7c27ghu03gpvqkfjw"}
				]
			}`))
			c.Assert(err, IsNil)
		} else if req.RequestURI == "/mayachain/mayaname/unknown" {
			_, err = rw.Write([]byte(`{"error": "internal"}`))
			c.Assert(err, IsNil)
		} else if req.RequestURI == "/mayachain/mayaname/bnb-memo" {
			_, err = rw.Write([]byte(`{
				"name": "bnb-memo",
				"expire_block_height": 10000,
				"owner": "tmaya1tdfqy34uptx207scymqsy4k5uzfmry5sffuam7",
				"aliases": [
					{"chain": "BNB", "address": "tbnb1yeuljgpkg2c2qvx3nlmgv7gvnyss6ye2u8rasf"}
				]
			}`))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/") {
			_, err = rw.Write([]byte(`{ "jsonrpc": "2.0", "id": 0, "result": { "height": "1", "hash": "E7FDA9DE4D0AD37D823813CB5BC0D6E69AB0D41BB666B65B965D12D24A3AE83C", "logs": [{"success": "true", "log": ""}] } }`))
			c.Assert(err, IsNil)
		} else {
			c.Errorf("invalid server query: %s", req.RequestURI)
		}
	}))

	s.thordir = filepath.Join(os.TempDir(), ns, ".thorcli")
	cfg := config.BifrostClientConfiguration{
		ChainID:         "mayachain",
		ChainHost:       server.Listener.Addr().String(),
		ChainRPC:        server.Listener.Addr().String(),
		SignerName:      "bob",
		SignerPasswd:    "password",
		ChainHomeFolder: s.thordir,
	}

	kb := cKeys.NewInMemory()
	_, _, err = kb.NewMnemonic(cfg.SignerName, cKeys.English, cmd.BASEChainHDPath, cfg.SignerPasswd, hd.Secp256k1)
	c.Assert(err, IsNil)
	s.thorKeys = mayaclient.NewKeysWithKeybase(kb, cfg.SignerName, cfg.SignerPasswd)

	c.Assert(s.thorKeys, NotNil)
	s.bridge, err = mayaclient.NewMayachainBridge(cfg, s.m, s.thorKeys)
	c.Assert(s.bridge, NotNil)
	c.Assert(err, IsNil)
	priv, err := s.thorKeys.GetPrivateKey()
	c.Assert(err, IsNil)
	tmp, err := codec.ToTmPubKeyInterface(priv.PubKey())
	c.Assert(err, IsNil)
	pk, err := common.NewPubKeyFromCrypto(tmp)
	c.Assert(err, IsNil)
	txOut := getTxOutFromJSONInput(`{ "height": 0, "tx_array": [ { "vault_pub_key":"", "to_address": "tbnb186nvjtqk4kkea3f8a30xh4vqtkrlu2rm9xgly3", "memo": "migrate", "coin":  { "asset": "BNB", "amount": "194765912" }  } ]}`, c)
	txOut.TxArray[0].VaultPubKey = pk
	out := txOut.TxArray[0].TxOutItem(txOut.Height)

	s.NewMockBinanceInstance(c, "")

	r, _, _, err := s.b.SignTx(out, 1440)
	c.Assert(err, IsNil)
	c.Assert(r, NotNil)
	buf, err := hex.DecodeString(string(r))
	c.Assert(err, IsNil)
	var t txType.StdTx
	err = txType.Cdc.UnmarshalBinaryLengthPrefixed(buf, &t)
	c.Assert(err, IsNil)
	bin, _ := txType.Cdc.MarshalBinaryLengthPrefixed(t)
	encodedTx := base64.StdEncoding.EncodeToString(bin)
	jsonData := `{ "jsonrpc": "2.0", "id": "", "result": { "txs": [ { "hash": "10C4E872A5DC842BE72AC8DE9C6A13F97DF6D345336F01B87EBA998F5A3BC36D", "height": "1", "tx": "` + encodedTx + `" } ], "total_count": "1" } }`

	s.NewMockBinanceInstance(c, jsonData)
}

func (s *ObserverSuite) TearDownSuite(c *C) {
	c.Assert(os.Unsetenv("NET"), IsNil)

	if err := os.RemoveAll(s.thordir); err != nil {
		c.Error(err)
	}

	if err := os.RemoveAll("observer/observer_data"); err != nil {
		c.Error(err)
	}

	if err := os.RemoveAll("observer/var"); err != nil {
		c.Error(err)
	}
}

func (s *ObserverSuite) TestProcess(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	obs, err := NewObserver(pubkeyMgr, map[common.Chain]chainclients.ChainClient{common.BNBChain: s.b}, s.bridge, s.m, "", metrics.NewTssKeysignMetricMgr())
	c.Assert(obs, NotNil)
	c.Assert(err, IsNil)
	err = obs.Start()
	c.Assert(err, IsNil)
	time.Sleep(time.Second * 2)
	metric, err := s.m.GetCounterVec(metrics.ObserverError).GetMetricWithLabelValues("fail_to_send_to_mayachain", "1")
	c.Assert(err, IsNil)
	c.Check(int(testutil.ToFloat64(metric)), Equals, 0)

	err = obs.Stop()
	c.Assert(err, IsNil)
}

func TestObserverReporterShutdownIsBounded(t *testing.T) {
	origTimeout := observerReporterStopTimeout
	defer func() { observerReporterStopTimeout = origTimeout }()
	observerReporterStopTimeout = 25 * time.Millisecond

	wg := &sync.WaitGroup{}
	wg.Add(1)
	obs := &Observer{wg: wg}

	if obs.waitForReporterShutdown() {
		t.Fatal("expected reporter shutdown wait to time out")
	}
	wg.Done()
	if !obs.waitForReporterShutdown() {
		t.Fatal("expected completed reporter shutdown wait to succeed")
	}
}

func getTxOutFromJSONInput(input string, c *C) types.TxOut {
	var txOut types.TxOut
	err := json.Unmarshal([]byte(input), &txOut)
	c.Check(err, IsNil)
	return txOut
}

func (s *ObserverSuite) TestErrataTx(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	obs, err := NewObserver(pubkeyMgr, nil, s.bridge, s.m, "", metrics.NewTssKeysignMetricMgr())
	c.Assert(obs, NotNil)
	c.Assert(err, IsNil)
	c.Assert(obs.sendErrataTxToMayachain(25, mayachain.GetRandomTxHash(), common.BNBChain), IsNil)
}

// TODO Remove along with unused chains (https://gitlab.com/mayachain/mayanode/-/issues/51)
// func (s *ObserverSuite) TestFilterMemoFlag(c *C) {
// 	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
// 	c.Assert(err, IsNil)
// 	obs, err := NewObserver(pubkeyMgr, map[common.Chain]chainclients.ChainClient{
// 		common.BNBChain: s.b,
// 	}, s.bridge, s.m, "", metrics.NewTssKeysignMetricMgr())
// 	c.Assert(obs, NotNil)
// 	c.Assert(err, IsNil)
//
// 	// swap destination
// 	result := obs.filterBinanceMemoFlag(common.BNBChain, []*types.TxInItem{
// 		{
// 			BlockHeight: 1024,
// 			Tx:          "tx1",
// 			Memo:        "swap:BNB.RUNE-67C:tbnb1yeuljgpkg2c2qvx3nlmgv7gvnyss6ye2u8rasf",
// 			Sender:      mayachain.GetRandomBNBAddress().String(),
// 			To:          mayachain.GetRandomBNBAddress().String(),
// 			Coins: common.Coins{
// 				common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
// 			},
// 			Gas:                 nil,
// 			ObservedVaultPubKey: mayachain.GetRandomPubKey(),
// 		},
// 	})
// 	c.Assert(result, HasLen, 0)
//
// 	// sender has memo flag
// 	result = obs.filterBinanceMemoFlag(common.BNBChain, []*types.TxInItem{
// 		{
// 			BlockHeight: 1024,
// 			Tx:          "tx1",
// 			Memo:        "swap:BNB.RUNE-67C:" + mayachain.GetRandomBNBAddress().String(),
// 			Sender:      "tbnb1yeuljgpkg2c2qvx3nlmgv7gvnyss6ye2u8rasf",
// 			To:          mayachain.GetRandomBNBAddress().String(),
// 			Coins: common.Coins{
// 				common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
// 			},
// 			Gas:                 nil,
// 			ObservedVaultPubKey: mayachain.GetRandomPubKey(),
// 		},
// 	})
// 	c.Assert(result, HasLen, 0)
//
// 	// swap from BTC chain to BNB chain
// 	result = obs.filterBinanceMemoFlag(common.BTCChain, []*types.TxInItem{
// 		{
// 			BlockHeight: 1024,
// 			Tx:          "tx1",
// 			Memo:        "swap:BNB.RUNE-67C:tbnb1yeuljgpkg2c2qvx3nlmgv7gvnyss6ye2u8rasf",
// 			Sender:      mayachain.GetRandomBNBAddress().String(),
// 			To:          mayachain.GetRandomBNBAddress().String(),
// 			Coins: common.Coins{
// 				common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
// 			},
// 			Gas:                 nil,
// 			ObservedVaultPubKey: mayachain.GetRandomPubKey(),
// 		},
// 	})
// 	c.Assert(result, HasLen, 0)
//
// 	// normal swap
// 	result = obs.filterBinanceMemoFlag(common.BTCChain, []*types.TxInItem{
// 		{
// 			BlockHeight: 1024,
// 			Tx:          "tx1",
// 			Memo:        "swap:BNB.RUNE-67C",
// 			Sender:      mayachain.GetRandomBNBAddress().String(),
// 			To:          mayachain.GetRandomBNBAddress().String(),
// 			Coins: common.Coins{
// 				common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
// 			},
// 			Gas:                 nil,
// 			ObservedVaultPubKey: mayachain.GetRandomPubKey(),
// 		},
// 	})
// 	c.Assert(result, HasLen, 1)
//
// 	// mayaname resolves to a good bnb address, should pass filter
// 	result = obs.filterBinanceMemoFlag(common.BNBChain, []*types.TxInItem{
// 		{
// 			BlockHeight: 1024,
// 			Tx:          "tx1",
// 			Memo:        "swap:BNB.RUNE-67C:all-good",
// 			Sender:      mayachain.GetRandomBNBAddress().String(),
// 			To:          mayachain.GetRandomBNBAddress().String(),
// 			Coins: common.Coins{
// 				common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
// 			},
// 			Gas:                 nil,
// 			ObservedVaultPubKey: mayachain.GetRandomPubKey(),
// 		},
// 	})
// 	c.Assert(result, HasLen, 1)
//
// 	// mayaname is not known, should pass filter
// 	result = obs.filterBinanceMemoFlag(common.BNBChain, []*types.TxInItem{
// 		{
// 			BlockHeight: 1024,
// 			Tx:          "tx1",
// 			Memo:        "swap:BNB.RUNE-67C:unknown",
// 			Sender:      mayachain.GetRandomBNBAddress().String(),
// 			To:          mayachain.GetRandomBNBAddress().String(),
// 			Coins: common.Coins{
// 				common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
// 			},
// 			Gas:                 nil,
// 			ObservedVaultPubKey: mayachain.GetRandomPubKey(),
// 		},
// 	})
// 	c.Assert(result, HasLen, 1)
//
// 	// mayaname resolves to a bnb addr that requires a memo, should be filtered
// 	result = obs.filterBinanceMemoFlag(common.BNBChain, []*types.TxInItem{
// 		{
// 			BlockHeight: 1024,
// 			Tx:          "tx1",
// 			Memo:        "swap:BNB.LOK-3C0:bnb-memo",
// 			Sender:      mayachain.GetRandomBNBAddress().String(),
// 			To:          mayachain.GetRandomBNBAddress().String(),
// 			Coins: common.Coins{
// 				common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
// 			},
// 			Gas:                 nil,
// 			ObservedVaultPubKey: mayachain.GetRandomPubKey(),
// 		},
// 	})
// 	c.Assert(result, HasLen, 0)
//
// 	// mayaname resolves to a bnb addr that requires a memo, should be filtered
// 	result = obs.filterBinanceMemoFlag(common.BNBChain, []*types.TxInItem{
// 		{
// 			BlockHeight: 1024,
// 			Tx:          "tx1",
// 			Memo:        "ADD:BNB.BNB:bnb-memo",
// 			Sender:      mayachain.GetRandomBNBAddress().String(),
// 			To:          mayachain.GetRandomBNBAddress().String(),
// 			Coins: common.Coins{
// 				common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
// 			},
// 			Gas:                 nil,
// 			ObservedVaultPubKey: mayachain.GetRandomPubKey(),
// 		},
// 	})
// 	c.Assert(result, HasLen, 0)
//
// 	// when there is no binance client , the check will be ignored
// 	obs, err = NewObserver(pubkeyMgr, nil, s.bridge, s.m, "", metrics.NewTssKeysignMetricMgr())
// 	c.Assert(obs, NotNil)
// 	c.Assert(err, IsNil)
// 	result = obs.filterBinanceMemoFlag(common.BNBChain, []*types.TxInItem{
// 		{
// 			BlockHeight: 1024,
// 			Tx:          "tx1",
// 			Memo:        "swap:BNB.RUNE-67C:tbnb1yeuljgpkg2c2qvx3nlmgv7gvnyss6ye2u8rasf",
// 			Sender:      mayachain.GetRandomBNBAddress().String(),
// 			To:          mayachain.GetRandomBNBAddress().String(),
// 			Coins: common.Coins{
// 				common.NewCoin(common.BNBAsset, cosmos.NewUint(1024)),
// 			},
// 			Gas:                 nil,
// 			ObservedVaultPubKey: mayachain.GetRandomPubKey(),
// 		},
// 	})
// 	c.Assert(result, HasLen, 1)
// }

// TestFilterObservationsPointerAliasing tests that when a transaction
// is added twice (as both outbound and inbound, like MIGRATE txs),
// the two observations have independent ObservedVaultPubKey values
// and don't suffer from pointer aliasing.
func (s *ObserverSuite) TestFilterObservationsPointerAliasing(c *C) {
	// Create two random vault pubkeys - one for retiring vault, one for active
	retiringVaultPubKey := mayachainTypes.GetRandomPubKey()
	activeVaultPubKey := mayachainTypes.GetRandomPubKey()

	// Derive the actual BTC addresses from the pubkeys
	retiringCPI, err := common.NewChainPoolInfo(common.BTCChain, retiringVaultPubKey)
	c.Assert(err, IsNil)
	activeCPI, err := common.NewChainPoolInfo(common.BTCChain, activeVaultPubKey)
	c.Assert(err, IsNil)

	retiringVaultAddr := retiringCPI.PoolAddress.String()
	activeVaultAddr := activeCPI.PoolAddress.String()

	// Create a mock pubkey manager
	mockPkMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)

	// Add our test vaults to the pubkey manager
	mockPkMgr.AddPubKey(retiringVaultPubKey, common.EmptyPubKey, true)
	mockPkMgr.AddPubKey(activeVaultPubKey, common.EmptyPubKey, true)

	// Create a cache for signed tx outs
	cache, cacheErr := lru.New(100)
	c.Assert(cacheErr, IsNil)

	obs := &Observer{
		pubkeyMgr:        mockPkMgr,
		logger:           log.With().Str("module", "observer-test").Logger(),
		signedTxOutCache: cache,
	}

	// Create a MIGRATE transaction: FROM retiring vault TO active vault
	migrateTx := &types.TxInItem{
		BlockHeight: 100,
		Tx:          "migratetxhash",
		Memo:        "MIGRATE:100",
		Sender:      retiringVaultAddr, // FROM retiring vault (outbound)
		To:          activeVaultAddr,   // TO active vault (inbound)
		Coins: common.Coins{
			common.NewCoin(common.BTCAsset, cosmos.NewUint(100000000)),
		},
	}

	// Call filterObservations - this should add the tx twice:
	// once as outbound (retiring vault) and once as inbound (active vault)
	items := []*types.TxInItem{migrateTx}
	result := obs.filterObservations(common.BTCChain, items, false)

	// We should get 2 observations
	c.Assert(len(result), Equals, 2, Commentf("Expected 2 observations for MIGRATE tx"))

	// Extract the ObservedVaultPubKey from both observations
	firstPubKey := result[0].ObservedVaultPubKey
	secondPubKey := result[1].ObservedVaultPubKey

	// CRITICAL: The two observations should have DIFFERENT vault pubkeys
	// First should be retiring vault (outbound), second should be active vault (inbound)
	c.Assert(firstPubKey.Equals(secondPubKey), Equals, false,
		Commentf("MIGRATE tx observations should have different vault pubkeys (pointer aliasing bug)"))

	// Verify the pubkeys are the expected ones
	c.Assert(firstPubKey.Equals(retiringVaultPubKey), Equals, true,
		Commentf("First observation should have retiring vault pubkey"))
	c.Assert(secondPubKey.Equals(activeVaultPubKey), Equals, true,
		Commentf("Second observation should have active vault pubkey"))
}

// TestFilterObservationsADAConsolidation checks a Cardano UTXO consolidation
// (vault -> same vault, memo CONSOLIDATE) is reported twice for the same vault:
// as an outbound, so MAYAChain debits coins+gas, and as an inbound, which credits
// the coins back. Net effect on the vault ledger is exactly the fee, the same as
// BTC/DASH consolidations.
func (s *ObserverSuite) TestFilterObservationsADAConsolidation(c *C) {
	vaultPubKey := mayachainTypes.GetRandomPubKey()
	vaultEddsa := mayachainTypes.GetRandomEd25519PubKey()
	adaAddr, err := vaultEddsa.GetAddress(common.ADAChain)
	c.Assert(err, IsNil)

	pkMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	pkMgr.AddPubKey(vaultPubKey, vaultEddsa, true)

	cache, err := lru.New(100)
	c.Assert(err, IsNil)
	obs := &Observer{
		pubkeyMgr:        pkMgr,
		logger:           log.With().Str("module", "observer-test").Logger(),
		signedTxOutCache: cache,
	}

	consolidation := &types.TxInItem{
		BlockHeight: 100,
		Tx:          "consolidatetxhash",
		Memo:        "consolidate",
		Sender:      adaAddr.String(),
		To:          adaAddr.String(),
		Coins:       common.Coins{common.NewCoin(common.ADAAsset, cosmos.NewUint(145_365_417_600))},
		Gas:         common.Gas{common.NewCoin(common.ADAAsset, cosmos.NewUint(32_436_400))},
	}
	result := obs.filterObservations(common.ADAChain, []*types.TxInItem{consolidation}, false)
	c.Assert(len(result), Equals, 2, Commentf("consolidation must be observed as outbound and inbound"))
	for _, r := range result {
		c.Check(r.ObservedVaultPubKey.Equals(vaultPubKey), Equals, true)
		c.Check(r.Sender, Equals, r.To)
		c.Check(r.Memo, Equals, "consolidate")
	}
	// independent copies: the inbound must not alias the outbound
	c.Check(result[0] != result[1], Equals, true)
}

type observerTestBridge struct {
	mayaclient.MayachainBridge
}

func (b observerTestBridge) GetMayachainVersion() (semver.Version, error) {
	return types2.GetCurrentVersion(), nil
}

func (s *ObserverSuite) newObserverForGetThorchainTxInsTests(c *C) *Observer {
	bridge := observerTestBridge{MayachainBridge: s.bridge}

	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(bridge, s.m)
	c.Assert(err, IsNil)

	obs, err := NewObserver(pubkeyMgr, nil, bridge, s.m, "", metrics.NewTssKeysignMetricMgr())
	c.Assert(err, IsNil)
	c.Assert(obs, NotNil)

	return obs
}

func (s *ObserverSuite) TestGetThorchainTxIns_EmptyMemoBTCIncluded(c *C) {
	obs := s.newObserverForGetThorchainTxInsTests(c)
	vaultPubKey := types2.GetRandomPubKey()
	vaultAddr, err := vaultPubKey.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)

	txIn := types.TxIn{
		Chain: common.BTCChain,
		TxArray: []*types.TxInItem{
			{
				BlockHeight:         100,
				Tx:                  types2.GetRandomTxHash().String(),
				Memo:                "",
				Sender:              types2.GetRandomBTCAddress().String(),
				To:                  vaultAddr.String(),
				Coins:               common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(1_000_000))},
				Gas:                 common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(1_000))},
				ObservedVaultPubKey: vaultPubKey,
			},
		},
	}

	txs, err := obs.getMayachainTxIns(txIn)
	c.Assert(err, IsNil)
	c.Assert(len(txs), Equals, 1)
	c.Assert(txs[0].Tx.Memo, Equals, "")
}

// sendTestBridge builds the observation messages with the real bridge and
// records what is broadcast instead of sending it. Like MAYAChain it can reject
// a tx as invalid, which the real bridge reports as ErrRejectedByMayachain.
type sendTestBridge struct {
	mayaclient.MayachainBridge
	status       types2.NodeStatus
	broadcastErr error
	// reject tells whether MAYAChain rejects a tx with these messages
	reject func(msgs []cosmos.Msg) bool
	// failFromAttempt makes every send from that attempt on fail as if MAYAChain
	// could not be reached; 0 turns it off
	failFromAttempt int
	// rebuild changes what the bridge builds on every call after the first
	rebuild func(txIns types2.ObservedTxs, msgs []cosmos.Msg, accepted []int) ([]cosmos.Msg, []int)
	builds  int
	// versionErr makes the network version unavailable
	versionErr error
	// attempts counts every tx handed in and attempted holds its tx ids,
	// broadcasts holds the accepted ones
	attempts   int
	attempted  [][]string
	broadcasts [][]cosmos.Msg
}

func (b *sendTestBridge) GetObservationsStdTx(txIns types2.ObservedTxs) ([]cosmos.Msg, []int, []int, error) {
	b.builds++
	msgs, accepted, unresolved, err := b.MayachainBridge.GetObservationsStdTx(txIns)
	if err == nil && b.rebuild != nil && b.builds > 1 {
		msgs, accepted = b.rebuild(txIns, msgs, accepted)
	}
	return msgs, accepted, unresolved, err
}

// msgTxIDs returns the tx ids of the observations in msgs.
func msgTxIDs(msgs []cosmos.Msg) []string {
	var ids []string
	for _, msg := range msgs {
		switch m := msg.(type) {
		case *types2.MsgObservedTxIn:
			for _, tx := range m.Txs {
				ids = append(ids, tx.Tx.ID.String())
			}
		case *types2.MsgObservedTxOut:
			for _, tx := range m.Txs {
				ids = append(ids, tx.Tx.ID.String())
			}
		}
	}
	return ids
}

func (b *sendTestBridge) GetMayachainVersion() (semver.Version, error) {
	if b.versionErr != nil {
		return semver.Version{}, b.versionErr
	}
	return types2.GetCurrentVersion(), nil
}

// observedDirections counts, per tx id, the inbound and the outbound
// observations across every tx that MAYAChain took.
func observedDirections(c *C, broadcasts [][]cosmos.Msg) (inbound, outbound map[string]int) {
	inbound, outbound = map[string]int{}, map[string]int{}
	for _, msgs := range broadcasts {
		in, out := observedTxIDs(c, msgs)
		for _, id := range in {
			inbound[id]++
		}
		for _, id := range out {
			outbound[id]++
		}
	}
	return inbound, outbound
}

func (b *sendTestBridge) FetchNodeStatus() (types2.NodeStatus, error) {
	return b.status, nil
}

func (b *sendTestBridge) BroadcastObservations(msgs ...cosmos.Msg) (common.TxID, error) {
	b.attempts++
	b.attempted = append(b.attempted, msgTxIDs(msgs))
	if b.broadcastErr != nil {
		return common.BlankTxID, b.broadcastErr
	}
	if b.failFromAttempt > 0 && b.attempts >= b.failFromAttempt {
		return common.BlankTxID, fmt.Errorf("mayachain cannot be reached")
	}
	if b.reject != nil && b.reject(msgs) {
		return types2.GetRandomTxHash(), fmt.Errorf("%w: code 6", mayaclient.ErrRejectedByMayachain)
	}
	b.broadcasts = append(b.broadcasts, msgs)
	return types2.GetRandomTxHash(), nil
}

// Broadcast is not for observations: it reports a tx MAYAChain rejected as sent.
func (b *sendTestBridge) Broadcast(...cosmos.Msg) (common.TxID, error) {
	return common.BlankTxID, fmt.Errorf("observations must go through BroadcastObservations")
}

// observedTxIDs returns the tx ids of the inbound and outbound observations in msgs.
func observedTxIDs(c *C, msgs []cosmos.Msg) (inbound, outbound []string) {
	for _, msg := range msgs {
		switch m := msg.(type) {
		case *types2.MsgObservedTxIn:
			c.Assert(m.ValidateBasic(), IsNil)
			for _, tx := range m.Txs {
				inbound = append(inbound, tx.Tx.ID.String())
			}
		case *types2.MsgObservedTxOut:
			c.Assert(m.ValidateBasic(), IsNil)
			for _, tx := range m.Txs {
				outbound = append(outbound, tx.Tx.ID.String())
			}
		default:
			c.Fatalf("unexpected message type %T", msg)
		}
	}
	return inbound, outbound
}

// callbackTestChainClient records the items the observer reports as observed.
type callbackTestChainClient struct {
	chainclients.ChainClient
	observed []string
	// waiting makes the client report that confirmations are still missing
	waiting bool
}

func (f *callbackTestChainClient) OnObservedTxIn(txIn types.TxInItem, _ int64) {
	f.observed = append(f.observed, txIn.Tx)
}

func (f *callbackTestChainClient) ConfirmationCountReady(types.TxIn) bool { return !f.waiting }

func (s *ObserverSuite) newSendTestObserver(c *C, status types2.NodeStatus) (*Observer, *sendTestBridge, *callbackTestChainClient) {
	bridge := &sendTestBridge{MayachainBridge: s.bridge, status: status}
	client := &callbackTestChainClient{}
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(bridge, s.m)
	c.Assert(err, IsNil)
	obs, err := NewObserver(pubkeyMgr, map[common.Chain]chainclients.ChainClient{common.THORChain: client}, bridge, s.m, "", metrics.NewTssKeysignMetricMgr())
	c.Assert(err, IsNil)
	return obs, bridge, client
}

// thorItem builds a THOR item of amount RUNE observed for the vault.
func thorItem(vault common.PubKey, from, to common.Address, amount uint64, memo string) *types.TxInItem {
	return &types.TxInItem{
		BlockHeight:         100,
		Tx:                  types2.GetRandomTxHash().String(),
		Memo:                memo,
		Sender:              from.String(),
		To:                  to.String(),
		Coins:               common.Coins{common.NewCoin(common.RUNEAsset, cosmos.NewUint(amount))},
		Gas:                 common.Gas{common.NewCoin(common.RUNEAsset, cosmos.NewUint(2_000_000))},
		ObservedVaultPubKey: vault,
	}
}

// A THORChain tx with two identical MsgSend messages is scanned as two identical
// items. A deck that holds them next to a vault outbound of the same block must
// drain, also after a restart, and the outbound must be sent to MAYAChain.
func (s *ObserverSuite) TestSendDeck_DuplicateItemsDoNotBlockTheBlock(c *C) {
	obs, bridge, client := s.newSendTestObserver(c, types2.NodeStatus_Active)
	vault := types2.GetRandomPubKey()
	vaultAddr, err := vault.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	userAddr, err := types2.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)

	dust := thorItem(vault, userAddr, vaultAddr, 100_000, "")
	dustCopy := *dust
	refund := thorItem(vault, vaultAddr, userAddr, 303_809_434_059, "REFUND:A00305B179AD955C78E41D3FF68FBD0B8BA4FA86C724217A0EC8D7747B111892")

	// the deck as a node has it on disk, read back as on a restart
	c.Assert(obs.storage.SetOnDeckTxs([]types.TxIn{{
		Chain:    common.THORChain,
		Filtered: true,
		TxArray:  []*types.TxInItem{dust, &dustCopy, refund},
	}}), IsNil)
	obs.restoreDeck()
	c.Assert(obs.onDeck, HasLen, 1)
	c.Assert(obs.onDeck[0].TxArray, HasLen, 3)

	obs.sendDeck()

	// one MAYAChain tx with the deposit once and the outbound
	c.Assert(bridge.broadcasts, HasLen, 1)
	inbound, outbound := observedTxIDs(c, bridge.broadcasts[0])
	c.Assert(inbound, DeepEquals, []string{dust.Tx})
	c.Assert(outbound, DeepEquals, []string{refund.Tx})

	// nothing is left to retry, in memory or on disk
	c.Assert(obs.onDeck, HasLen, 0)
	stored, err := obs.storage.GetOnDeckTxs()
	c.Assert(err, IsNil)
	c.Assert(stored, HasLen, 0)

	// one callback per observation that was sent: the dropped copy gets none
	c.Assert(client.observed, DeepEquals, []string{dust.Tx, refund.Tx})
}

// The chain client records an item as observed only when its observation was
// sent: a filtered item never reached MAYAChain.
func (s *ObserverSuite) TestChunkifyAndSend_OnlySentItemsAreReportedObserved(c *C) {
	vault := types2.GetRandomPubKey()
	vaultAddr, err := vault.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	userAddr, err := types2.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	otherAddr, err := types2.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)

	deposit := thorItem(vault, userAddr, vaultAddr, 500_000_000, "SWAP:MAYA.CACAO")
	payout := thorItem(vault, vaultAddr, userAddr, 303_809_434_059, "OUT:A8AD9EB1830CD0A95AA6B6102A3DA59FEF5CA0CC00A57025C3C28D71BC6DEF40")
	// MAYAChain rejects an observation without gas
	noGas := thorItem(vault, userAddr, vaultAddr, 500_000_000, "SWAP:MAYA.CACAO")
	noGas.Gas = nil
	// neither from nor to the observed vault
	stranger := thorItem(vault, userAddr, otherAddr, 500_000_000, "")
	deck := func(items ...*types.TxInItem) types.TxIn {
		return types.TxIn{Chain: common.THORChain, Filtered: true, TxArray: items}
	}

	// the only inbound is invalid: the outbound still goes out, alone
	obs, bridge, client := s.newSendTestObserver(c, types2.NodeStatus_Active)
	retry := obs.chunkifyAndSendToThorchain(deck(noGas, stranger, payout), client, true)
	c.Assert(retry.TxArray, HasLen, 0)
	c.Assert(bridge.broadcasts, HasLen, 1)
	c.Assert(bridge.broadcasts[0], HasLen, 1)
	inbound, outbound := observedTxIDs(c, bridge.broadcasts[0])
	c.Assert(inbound, HasLen, 0)
	c.Assert(outbound, DeepEquals, []string{payout.Tx})
	c.Assert(client.observed, DeepEquals, []string{payout.Tx})

	// dropped items ahead of the sent ones do not shift who is reported observed
	obs, bridge, client = s.newSendTestObserver(c, types2.NodeStatus_Active)
	retry = obs.chunkifyAndSendToThorchain(deck(stranger, noGas, deposit, payout), client, true)
	c.Assert(retry.TxArray, HasLen, 0)
	c.Assert(bridge.broadcasts, HasLen, 1)
	inbound, outbound = observedTxIDs(c, bridge.broadcasts[0])
	c.Assert(inbound, DeepEquals, []string{deposit.Tx})
	c.Assert(outbound, DeepEquals, []string{payout.Tx})
	c.Assert(client.observed, DeepEquals, []string{deposit.Tx, payout.Tx})

	// nothing can be sent: no MAYAChain tx, nothing observed, nothing to retry
	obs, bridge, client = s.newSendTestObserver(c, types2.NodeStatus_Active)
	retry = obs.chunkifyAndSendToThorchain(deck(noGas, stranger), client, true)
	c.Assert(retry.TxArray, HasLen, 0)
	c.Assert(bridge.broadcasts, HasLen, 0)
	c.Assert(client.observed, HasLen, 0)

	// the send fails: every item stays for a retry and none is observed
	blockTime := constants.MayachainBlockTime
	constants.MayachainBlockTime = 10 * time.Millisecond
	defer func() { constants.MayachainBlockTime = blockTime }()
	obs, bridge, client = s.newSendTestObserver(c, types2.NodeStatus_Active)
	bridge.broadcastErr = fmt.Errorf("mayachain is down")
	retry = obs.chunkifyAndSendToThorchain(deck(deposit, noGas, payout), client, true)
	c.Assert(retry.TxArray, HasLen, 3)
	c.Assert(client.observed, HasLen, 0)

	// a node that is not active sends nothing and keeps tracking every item
	obs, bridge, client = s.newSendTestObserver(c, types2.NodeStatus_Standby)
	retry = obs.chunkifyAndSendToThorchain(deck(deposit, noGas, payout), client, true)
	c.Assert(retry.TxArray, HasLen, 0)
	c.Assert(bridge.broadcasts, HasLen, 0)
	c.Assert(client.observed, DeepEquals, []string{deposit.Tx, noGas.Tx, payout.Tx})
}

// A tx that MAYAChain rejects took none of its observations. They must not be
// given up: they are sent again one chain tx at a time, what MAYAChain still
// rejects stays on deck, and only what it took is reported as observed.
func (s *ObserverSuite) TestRejectedObservationsStayOnDeck(c *C) {
	vault := types2.GetRandomPubKey()
	vaultAddr, err := vault.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	userAddr, err := types2.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)

	deposit := thorItem(vault, userAddr, vaultAddr, 500_000_000, "SWAP:MAYA.CACAO")
	payout := thorItem(vault, vaultAddr, userAddr, 303_809_434_059, "OUT:A8AD9EB1830CD0A95AA6B6102A3DA59FEF5CA0CC00A57025C3C28D71BC6DEF40")
	poison := thorItem(vault, userAddr, vaultAddr, 700_000_000, "SWAP:MAYA.CACAO")
	// a vault to same vault tx is on deck as an outbound and an inbound
	consolidateOut := thorItem(vault, vaultAddr, vaultAddr, 100_000_000, "consolidate")
	consolidateIn := *consolidateOut
	deck := func(items ...*types.TxInItem) types.TxIn {
		return types.TxIn{Chain: common.THORChain, Filtered: true, TxArray: items}
	}
	// MAYAChain rejects every tx that carries the poison observation
	rejectPoison := func(msgs []cosmos.Msg) bool {
		inbound, outbound := observedTxIDs(c, msgs)
		for _, id := range append(inbound, outbound...) {
			if id == poison.Tx {
				return true
			}
		}
		return false
	}

	// one rejected observation does not take the others down with it
	obs, bridge, client := s.newSendTestObserver(c, types2.NodeStatus_Active)
	bridge.reject = rejectPoison
	retry := obs.chunkifyAndSendToThorchain(deck(deposit, poison, consolidateOut, &consolidateIn, payout), client, true)
	c.Assert(retry.TxArray, DeepEquals, []*types.TxInItem{poison})
	// the batch, then one tx per chain tx
	c.Assert(bridge.attempts, Equals, 5)
	c.Assert(bridge.broadcasts, HasLen, 3)
	inbound, outbound := observedTxIDs(c, bridge.broadcasts[0])
	c.Assert(inbound, DeepEquals, []string{deposit.Tx})
	c.Assert(outbound, HasLen, 0)
	// the two sides of the vault to same vault tx stay in one tx
	inbound, outbound = observedTxIDs(c, bridge.broadcasts[1])
	c.Assert(inbound, DeepEquals, []string{consolidateOut.Tx})
	c.Assert(outbound, DeepEquals, []string{consolidateOut.Tx})
	inbound, outbound = observedTxIDs(c, bridge.broadcasts[2])
	c.Assert(inbound, HasLen, 0)
	c.Assert(outbound, DeepEquals, []string{payout.Tx})
	c.Assert(client.observed, DeepEquals, []string{deposit.Tx, consolidateOut.Tx, consolidateOut.Tx, payout.Tx})

	// a rejected batch of one chain tx is kept as it is, without a second send
	obs, bridge, client = s.newSendTestObserver(c, types2.NodeStatus_Active)
	bridge.reject = rejectPoison
	retry = obs.chunkifyAndSendToThorchain(deck(poison), client, true)
	c.Assert(retry.TxArray, DeepEquals, []*types.TxInItem{poison})
	c.Assert(bridge.attempts, Equals, 1)
	c.Assert(bridge.broadcasts, HasLen, 0)
	c.Assert(client.observed, HasLen, 0)

	// it stays on deck through sendDeck, in memory and on disk, and goes out
	// once MAYAChain takes it
	obs, bridge, client = s.newSendTestObserver(c, types2.NodeStatus_Active)
	bridge.reject = rejectPoison
	obs.onDeck = []types.TxIn{deck(deposit, poison, payout)}
	obs.sendDeck()
	c.Assert(obs.onDeck, HasLen, 1)
	c.Assert(obs.onDeck[0].TxArray, DeepEquals, []*types.TxInItem{poison})
	stored, err := obs.storage.GetOnDeckTxs()
	c.Assert(err, IsNil)
	c.Assert(stored, HasLen, 1)
	c.Assert(stored[0].TxArray, HasLen, 1)
	c.Assert(stored[0].TxArray[0].Tx, Equals, poison.Tx)
	c.Assert(client.observed, DeepEquals, []string{deposit.Tx, payout.Tx})

	bridge.reject = nil
	obs.sendDeck()
	c.Assert(obs.onDeck, HasLen, 0)
	c.Assert(client.observed, DeepEquals, []string{deposit.Tx, payout.Tx, poison.Tx})

	// everything rejected: everything stays, nothing is observed
	obs, bridge, client = s.newSendTestObserver(c, types2.NodeStatus_Active)
	bridge.reject = func([]cosmos.Msg) bool { return true }
	retry = obs.chunkifyAndSendToThorchain(deck(deposit, payout), client, true)
	c.Assert(retry.TxArray, DeepEquals, []*types.TxInItem{deposit, payout})
	c.Assert(bridge.broadcasts, HasLen, 0)
	c.Assert(client.observed, HasLen, 0)
}

// When a rejected batch is sent again one chain tx at a time, the bridge builds
// each chain tx a second time. A chain tx it cannot build in full then stays on
// deck whole and unsent, so the two sides of a vault to same vault tx never
// part: MAYAChain gets exactly one inbound and one outbound for it.
func (s *ObserverSuite) TestRejectedBatchRebuildKeepsEveryItem(c *C) {
	vault := types2.GetRandomPubKey()
	vaultAddr, err := vault.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	userAddr, err := types2.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)

	deposit := thorItem(vault, userAddr, vaultAddr, 500_000_000, "SWAP:MAYA.CACAO")
	payout := thorItem(vault, vaultAddr, userAddr, 303_809_434_059, "OUT:A8AD9EB1830CD0A95AA6B6102A3DA59FEF5CA0CC00A57025C3C28D71BC6DEF40")
	poison := thorItem(vault, userAddr, vaultAddr, 700_000_000, "SWAP:MAYA.CACAO")
	consolidateOut := thorItem(vault, vaultAddr, vaultAddr, 100_000_000, "consolidate")
	consolidateIn := *consolidateOut
	deck := func(items ...*types.TxInItem) types.TxIn {
		return types.TxIn{Chain: common.THORChain, Filtered: true, TxArray: items}
	}
	rejectPoison := func(msgs []cosmos.Msg) bool {
		for _, id := range msgTxIDs(msgs) {
			if id == poison.Tx {
				return true
			}
		}
		return false
	}

	// the second build returns nothing for the payout
	obs, bridge, client := s.newSendTestObserver(c, types2.NodeStatus_Active)
	bridge.reject = rejectPoison
	bridge.rebuild = func(txIns types2.ObservedTxs, msgs []cosmos.Msg, accepted []int) ([]cosmos.Msg, []int) {
		if txIns[0].Tx.ID.String() == payout.Tx {
			return nil, nil
		}
		return msgs, accepted
	}
	retry := obs.chunkifyAndSendToThorchain(deck(deposit, poison, payout), client, true)
	c.Assert(retry.TxArray, DeepEquals, []*types.TxInItem{poison, payout})
	c.Assert(client.observed, DeepEquals, []string{deposit.Tx})
	c.Assert(bridge.broadcasts, HasLen, 1)

	// the second build returns only one side of a vault to same vault tx
	obs, bridge, client = s.newSendTestObserver(c, types2.NodeStatus_Active)
	bridge.reject = rejectPoison
	bridge.rebuild = func(txIns types2.ObservedTxs, msgs []cosmos.Msg, accepted []int) ([]cosmos.Msg, []int) {
		if txIns[0].Tx.ID.String() == consolidateOut.Tx {
			return msgs[:1], accepted[:1]
		}
		return msgs, accepted
	}
	retry = obs.chunkifyAndSendToThorchain(deck(consolidateOut, &consolidateIn, poison), client, true)
	c.Assert(retry.TxArray, DeepEquals, []*types.TxInItem{consolidateOut, &consolidateIn, poison})
	c.Assert(client.observed, HasLen, 0)
	c.Assert(bridge.broadcasts, HasLen, 0)

	// the next round builds it in full and sends it
	bridge.rebuild = nil
	bridge.reject = nil
	retry = obs.chunkifyAndSendToThorchain(deck(retry.TxArray...), client, true)
	c.Assert(retry.TxArray, HasLen, 0)
	inbound, outbound := observedDirections(c, bridge.broadcasts)
	c.Assert(inbound[consolidateOut.Tx], Equals, 1)
	c.Assert(outbound[consolidateOut.Tx], Equals, 1)
	c.Assert(inbound[poison.Tx], Equals, 1)
	c.Assert(client.observed, DeepEquals, []string{consolidateOut.Tx, consolidateOut.Tx, poison.Tx})
}

// An item whose ed25519 vault address cannot be resolved stays on deck, round
// after round, and goes out once the address resolves: it can be an outbound,
// and an outbound MAYAChain never sees is paid again.
func (s *ObserverSuite) TestUnresolvedVaultAddressStaysOnDeck(c *C) {
	vault := types2.GetRandomPubKey()
	vaultEddsa := types2.GetRandomEd25519PubKey()
	vaultAddr, err := vaultEddsa.GetAddress(common.ADAChain)
	c.Assert(err, IsNil)
	userAddr, err := types2.GetRandomEd25519PubKey().GetAddress(common.ADAChain)
	c.Assert(err, IsNil)
	payout := &types.TxInItem{
		BlockHeight:         100,
		Tx:                  types2.GetRandomTxHash().String(),
		Memo:                "OUT:A8AD9EB1830CD0A95AA6B6102A3DA59FEF5CA0CC00A57025C3C28D71BC6DEF40",
		Sender:              vaultAddr.String(),
		To:                  userAddr.String(),
		Coins:               common.Coins{common.NewCoin(common.ADAAsset, cosmos.NewUint(145_365_417_600))},
		Gas:                 common.Gas{common.NewCoin(common.ADAAsset, cosmos.NewUint(32_436_400))},
		ObservedVaultPubKey: vault,
	}

	// the pubkey manager does not know the vault's ed25519 key yet
	obs, bridge, client := s.newSendTestObserver(c, types2.NodeStatus_Active)
	deck := types.TxIn{Chain: common.ADAChain, Filtered: true, TxArray: []*types.TxInItem{payout}}
	for round := 0; round < 2; round++ {
		deck = obs.chunkifyAndSendToThorchain(deck, client, true)
		c.Assert(deck.TxArray, DeepEquals, []*types.TxInItem{payout})
		c.Assert(bridge.broadcasts, HasLen, 0)
		c.Assert(client.observed, HasLen, 0)
	}

	// once it does, the payout goes out once, as an outbound
	obs.pubkeyMgr.AddPubKey(vault, vaultEddsa, true)
	deck = obs.chunkifyAndSendToThorchain(deck, client, true)
	c.Assert(deck.TxArray, HasLen, 0)
	c.Assert(bridge.broadcasts, HasLen, 1)
	inbound, outbound := observedTxIDs(c, bridge.broadcasts[0])
	c.Assert(inbound, HasLen, 0)
	c.Assert(outbound, DeepEquals, []string{payout.Tx})
	c.Assert(client.observed, DeepEquals, []string{payout.Tx})

	// on THOR the vault address is derived from the key: an item whose key
	// cannot be derived fails the same way every round and is dropped
	thorUser, err := types2.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	thorVault, err := types2.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	badKey := thorItem(common.PubKey("not-a-pubkey"), thorUser, thorVault, 500_000_000, "SWAP:MAYA.CACAO")
	deck = obs.chunkifyAndSendToThorchain(types.TxIn{Chain: common.THORChain, Filtered: true, TxArray: []*types.TxInItem{badKey}}, client, true)
	c.Assert(deck.TxArray, HasLen, 0)
	c.Assert(bridge.broadcasts, HasLen, 1)
}

// Without the network version the addresses cannot be parsed by its rules, so
// the whole batch waits for the next round instead of losing items.
func (s *ObserverSuite) TestMissingNetworkVersionKeepsTheBatch(c *C) {
	vault := types2.GetRandomPubKey()
	vaultAddr, err := vault.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	userAddr, err := types2.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	deposit := thorItem(vault, userAddr, vaultAddr, 500_000_000, "SWAP:MAYA.CACAO")
	payout := thorItem(vault, vaultAddr, userAddr, 303_809_434_059, "OUT:A8AD9EB1830CD0A95AA6B6102A3DA59FEF5CA0CC00A57025C3C28D71BC6DEF40")
	deck := types.TxIn{Chain: common.THORChain, Filtered: true, TxArray: []*types.TxInItem{deposit, payout}}

	obs, bridge, client := s.newSendTestObserver(c, types2.NodeStatus_Active)
	bridge.versionErr = fmt.Errorf("mayachain cannot be reached")
	retry := obs.chunkifyAndSendToThorchain(deck, client, true)
	c.Assert(retry.TxArray, DeepEquals, []*types.TxInItem{deposit, payout})
	c.Assert(bridge.attempts, Equals, 0)
	c.Assert(client.observed, HasLen, 0)

	bridge.versionErr = nil
	retry = obs.chunkifyAndSendToThorchain(retry, client, true)
	c.Assert(retry.TxArray, HasLen, 0)
	c.Assert(client.observed, DeepEquals, []string{deposit.Tx, payout.Tx})
}

// A send that fails because MAYAChain cannot be reached ends the one by one
// sends: the observer lock is held meanwhile, and every further chain tx would
// wait out a retry window of its own.
func (s *ObserverSuite) TestRejectedBatchStopsWhenMayachainIsUnreachable(c *C) {
	vault := types2.GetRandomPubKey()
	vaultAddr, err := vault.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	userAddr, err := types2.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)

	poison := thorItem(vault, userAddr, vaultAddr, 700_000_000, "SWAP:MAYA.CACAO")
	first := thorItem(vault, userAddr, vaultAddr, 500_000_000, "SWAP:MAYA.CACAO")
	second := thorItem(vault, userAddr, vaultAddr, 600_000_000, "SWAP:MAYA.CACAO")
	third := thorItem(vault, vaultAddr, userAddr, 303_809_434_059, "OUT:A8AD9EB1830CD0A95AA6B6102A3DA59FEF5CA0CC00A57025C3C28D71BC6DEF40")

	blockTime := constants.MayachainBlockTime
	constants.MayachainBlockTime = 10 * time.Millisecond
	defer func() { constants.MayachainBlockTime = blockTime }()

	obs, bridge, client := s.newSendTestObserver(c, types2.NodeStatus_Active)
	bridge.reject = func(msgs []cosmos.Msg) bool {
		for _, id := range msgTxIDs(msgs) {
			if id == poison.Tx {
				return true
			}
		}
		return false
	}
	// the batch and the poison tx are rejected, then MAYAChain goes away
	bridge.failFromAttempt = 3
	retry := obs.chunkifyAndSendToThorchain(types.TxIn{
		Chain:    common.THORChain,
		Filtered: true,
		TxArray:  []*types.TxInItem{poison, first, second, third},
	}, client, true)

	// nothing was taken, so everything stays, in order
	c.Assert(retry.TxArray, DeepEquals, []*types.TxInItem{poison, first, second, third})
	c.Assert(client.observed, HasLen, 0)
	c.Assert(bridge.broadcasts, HasLen, 0)
	// the chain txs after the failed one were not tried
	c.Assert(bridge.attempted[0], HasLen, 4)
	for _, ids := range bridge.attempted[1:] {
		c.Assert(ids, HasLen, 1)
		c.Assert(ids[0] == second.Tx || ids[0] == third.Tx, Equals, false)
	}
}

// While a deck waits for confirmations all its items stay on deck for the final
// observation. Only the part MAYAChain did not take is sent again: a repeated
// observation costs the node slash points.
func (s *ObserverSuite) TestSendDeck_UnfinalisedPartIsNotSentAgain(c *C) {
	vault := types2.GetRandomPubKey()
	vaultAddr, err := vault.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	userAddr, err := types2.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)

	deposit := thorItem(vault, userAddr, vaultAddr, 500_000_000, "SWAP:MAYA.CACAO")
	payout := thorItem(vault, vaultAddr, userAddr, 303_809_434_059, "OUT:A8AD9EB1830CD0A95AA6B6102A3DA59FEF5CA0CC00A57025C3C28D71BC6DEF40")
	poison := thorItem(vault, userAddr, vaultAddr, 700_000_000, "SWAP:MAYA.CACAO")

	obs, bridge, client := s.newSendTestObserver(c, types2.NodeStatus_Active)
	client.waiting = true
	bridge.reject = func(msgs []cosmos.Msg) bool {
		for _, id := range msgTxIDs(msgs) {
			if id == poison.Tx {
				return true
			}
		}
		return false
	}
	obs.onDeck = []types.TxIn{{Chain: common.THORChain, Filtered: true, TxArray: []*types.TxInItem{deposit, poison, payout}}}
	onDeck := func() (items int, pending []*types.TxInItem) {
		for _, deck := range obs.onDeck {
			items += len(deck.TxArray)
			if !deck.SentUnFinalised {
				pending = append(pending, deck.TxArray...)
			}
		}
		return items, pending
	}

	// the batch is rejected, the deposit and the payout get through on their own
	obs.sendDeck()
	c.Assert(bridge.attempts, Equals, 4)
	c.Assert(bridge.broadcasts, HasLen, 2)
	items, pending := onDeck()
	c.Assert(items, Equals, 3)
	c.Assert(pending, DeepEquals, []*types.TxInItem{poison})
	c.Assert(client.observed, DeepEquals, []string{deposit.Tx, payout.Tx})

	// the next rounds send the rejected item only
	obs.sendDeck()
	obs.sendDeck()
	c.Assert(bridge.attempts, Equals, 6)
	c.Assert(bridge.attempted[4], DeepEquals, []string{poison.Tx})
	c.Assert(bridge.attempted[5], DeepEquals, []string{poison.Tx})
	c.Assert(bridge.broadcasts, HasLen, 2)
	items, pending = onDeck()
	c.Assert(items, Equals, 3)
	c.Assert(pending, DeepEquals, []*types.TxInItem{poison})

	// once MAYAChain takes it nothing is left to send before the confirmations
	bridge.reject = nil
	obs.sendDeck()
	c.Assert(bridge.attempts, Equals, 7)
	c.Assert(bridge.broadcasts, HasLen, 3)
	obs.sendDeck()
	c.Assert(bridge.attempts, Equals, 7)
	items, pending = onDeck()
	c.Assert(items, Equals, 3)
	c.Assert(pending, HasLen, 0)

	// with the confirmations in, every item gets its final observation
	client.waiting = false
	obs.sendDeck()
	c.Assert(obs.onDeck, HasLen, 0)
	var final []string
	for _, msgs := range bridge.broadcasts[3:] {
		final = append(final, msgTxIDs(msgs)...)
	}
	sort.Strings(final)
	want := []string{deposit.Tx, payout.Tx, poison.Tx}
	sort.Strings(want)
	c.Assert(final, DeepEquals, want)
}

// Deposits from the incident address follow normal observation, including an
// empty memo that MAYAChain can refund. The signer alone holds THOR payouts to
// this address; observing an existing vault payout must still work.
func (s *ObserverSuite) TestIncidentAddressDepositsAreObserved(c *C) {
	const incidentAddress = "thor1h8mws2f67hd4ylxctezpvp9n238l0mer7t239r"
	vault := types2.GetRandomPubKey()
	vaultAddr, err := vault.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	userAddr, err := types2.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)

	incidentDeposit := thorItem(vault, common.Address(incidentAddress), vaultAddr, 300_000_000_000, "SWAP:MAYA.CACAO")
	incidentRefund := thorItem(vault, common.Address(strings.ToUpper(incidentAddress)), vaultAddr, 100_000, "")
	deposit := thorItem(vault, userAddr, vaultAddr, 500_000_000, "SWAP:MAYA.CACAO")
	payout := thorItem(vault, vaultAddr, common.Address(incidentAddress), 303_809_434_059, "REFUND:A00305B179AD955C78E41D3FF68FBD0B8BA4FA86C724217A0EC8D7747B111892")

	// All deposits and the existing payout are observed in a mixed batch.
	obs, bridge, client := s.newSendTestObserver(c, types2.NodeStatus_Active)
	retry := obs.chunkifyAndSendToThorchain(types.TxIn{
		Chain:    common.THORChain,
		Filtered: true,
		TxArray:  []*types.TxInItem{incidentDeposit, deposit, incidentRefund, payout},
	}, client, true)
	c.Assert(retry.TxArray, HasLen, 0)
	c.Assert(bridge.broadcasts, HasLen, 1)
	inbound, outbound := observedTxIDs(c, bridge.broadcasts[0])
	c.Assert(inbound, DeepEquals, []string{incidentDeposit.Tx, deposit.Tx, incidentRefund.Tx})
	c.Assert(outbound, DeepEquals, []string{payout.Tx})
	c.Assert(client.observed, DeepEquals, []string{incidentDeposit.Tx, deposit.Tx, incidentRefund.Tx, payout.Tx})

	// A batch containing only deposits from this address is also sent.
	obs, bridge, client = s.newSendTestObserver(c, types2.NodeStatus_Active)
	retry = obs.chunkifyAndSendToThorchain(types.TxIn{
		Chain:    common.THORChain,
		Filtered: true,
		TxArray:  []*types.TxInItem{incidentDeposit, incidentRefund},
	}, client, true)
	c.Assert(retry.TxArray, HasLen, 0)
	c.Assert(bridge.broadcasts, HasLen, 1)
	inbound, outbound = observedTxIDs(c, bridge.broadcasts[0])
	c.Assert(inbound, DeepEquals, []string{incidentDeposit.Tx, incidentRefund.Tx})
	c.Assert(outbound, HasLen, 0)
	c.Assert(client.observed, DeepEquals, []string{incidentDeposit.Tx, incidentRefund.Tx})
}

// The observation of a tx on the drop list is not sent, whoever paid whom.
// Everything else in the same block still goes out.
//
// TODO: Remove with droppedObservations (first release after 1.136.0 is active).
func (s *ObserverSuite) TestDroppedObservationsAreNotSent(c *C) {
	const droppedPayout = "8A53A7A978FCF641765364013A0E99600E06C3FE25E75CDA6C62EFF7A59DB978"
	c.Assert(droppedObservations[common.THORChain], HasLen, 15)

	vault := types2.GetRandomPubKey()
	vaultAddr, err := vault.GetAddress(common.THORChain)
	c.Assert(err, IsNil)
	userAddr, err := types2.GetRandomPubKey().GetAddress(common.THORChain)
	c.Assert(err, IsNil)

	oldPayout := thorItem(vault, vaultAddr, userAddr, 303_809_434_059, "REFUND:A00305B179AD955C78E41D3FF68FBD0B8BA4FA86C724217A0EC8D7747B111892")
	oldPayout.Tx = droppedPayout
	oldPayoutLower := *oldPayout
	oldPayoutLower.Tx = strings.ToLower(droppedPayout)
	payout := thorItem(vault, vaultAddr, userAddr, 303_809_434_059, "OUT:A8AD9EB1830CD0A95AA6B6102A3DA59FEF5CA0CC00A57025C3C28D71BC6DEF40")
	deposit := thorItem(vault, userAddr, vaultAddr, 500_000_000, "SWAP:MAYA.CACAO")

	// the tx id on its own chain decides
	for id := range droppedObservations[common.THORChain] {
		c.Assert(isDroppedObservation(common.THORChain, &types.TxInItem{Tx: id}), Equals, true)
	}
	c.Assert(isDroppedObservation(common.THORChain, &oldPayoutLower), Equals, true)
	c.Assert(isDroppedObservation(common.BTCChain, oldPayout), Equals, false)
	c.Assert(isDroppedObservation(common.THORChain, payout), Equals, false)
	c.Assert(isDroppedObservation(common.THORChain, nil), Equals, false)

	obs, bridge, client := s.newSendTestObserver(c, types2.NodeStatus_Active)
	retry := obs.chunkifyAndSendToThorchain(types.TxIn{
		Chain:    common.THORChain,
		Filtered: true,
		TxArray:  []*types.TxInItem{oldPayout, deposit, &oldPayoutLower, payout},
	}, client, true)
	c.Assert(retry.TxArray, HasLen, 0)
	c.Assert(bridge.broadcasts, HasLen, 1)
	inbound, outbound := observedTxIDs(c, bridge.broadcasts[0])
	c.Assert(inbound, DeepEquals, []string{deposit.Tx})
	c.Assert(outbound, DeepEquals, []string{payout.Tx})
	c.Assert(client.observed, DeepEquals, []string{deposit.Tx, payout.Tx})

	// a deck that holds nothing else drains without a MAYAChain tx
	obs, bridge, client = s.newSendTestObserver(c, types2.NodeStatus_Active)
	obs.onDeck = []types.TxIn{{Chain: common.THORChain, Filtered: true, TxArray: []*types.TxInItem{oldPayout}}}
	obs.sendDeck()
	c.Assert(obs.onDeck, HasLen, 0)
	c.Assert(bridge.attempts, Equals, 0)
	c.Assert(client.observed, HasLen, 0)
}

func (s *ObserverSuite) TestGetThorchainTxIns_EmptyMemoZECTransparentIncluded(c *C) {
	obs := s.newObserverForGetThorchainTxInsTests(c)
	vaultPubKey := types2.GetRandomPubKey()
	vaultAddr, err := vaultPubKey.GetAddress(common.ZECChain)
	c.Assert(err, IsNil)

	txIn := types.TxIn{
		Chain: common.ZECChain,
		TxArray: []*types.TxInItem{
			{
				BlockHeight:         200,
				Tx:                  types2.GetRandomTxHash().String(),
				Memo:                "",
				Sender:              types2.GetRandomZECAddress().String(),
				To:                  vaultAddr.String(),
				Coins:               common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(1_000_000))},
				Gas:                 common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(1_000))},
				ObservedVaultPubKey: vaultPubKey,
			},
		},
	}

	txs, err := obs.getMayachainTxIns(txIn)
	c.Assert(err, IsNil)
	c.Assert(len(txs), Equals, 1)
	c.Assert(txs[0].Tx.Memo, Equals, "")
}

func (s *ObserverSuite) TestGetThorchainTxIns_EmptyMemoZECShieldedMarkerSkipped(c *C) {
	obs := s.newObserverForGetThorchainTxInsTests(c)
	vaultPubKey := types2.GetRandomPubKey()
	vaultAddr, err := vaultPubKey.GetAddress(common.ZECChain)
	c.Assert(err, IsNil)

	zecMarker := zec.RegtestNetParams.ShieldedSourceMarkerAddress
	if common.CurrentChainNetwork.SoftEquals(common.MainNet) {
		zecMarker = zec.MainNetParams.ShieldedSourceMarkerAddress
	}

	txIn := types.TxIn{
		Chain: common.ZECChain,
		TxArray: []*types.TxInItem{
			{
				BlockHeight:         300,
				Tx:                  types2.GetRandomTxHash().String(),
				Memo:                "",
				Sender:              zecMarker,
				To:                  vaultAddr.String(),
				Coins:               common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(1_000_000))},
				Gas:                 common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(1_000))},
				ObservedVaultPubKey: vaultPubKey,
			},
		},
	}

	txs, err := obs.getMayachainTxIns(txIn)
	c.Assert(err, IsNil)
	c.Assert(len(txs), Equals, 0)
}

// the chain clients have to keep matching the observer's interface, or the check is skipped
var (
	_ finalityChecker = (*bitcoin.Client)(nil)
	_ finalityChecker = (*bitcoincash.Client)(nil)
	_ finalityChecker = (*ethereum.Client)(nil)
	_ finalityChecker = (*zcash.Client)(nil)
)

type finalityTestChainClient struct {
	chainclients.ChainClient
	statuses map[string]reorg.TxCheckStatus
	calls    map[string]int
}

func (f *finalityTestChainClient) CheckObservationFinality(item types.TxInItem, _ int64) reorg.TxCheckStatus {
	f.calls[item.Tx]++
	return f.statuses[item.Tx]
}

func (s *ObserverSuite) TestSplitByFinality(c *C) {
	obs := &Observer{
		logger:     log.With().Str("module", "observer-test").Logger(),
		errCounter: s.m.GetCounterVec(metrics.ObserverError),
	}
	confirmed := &types.TxInItem{Tx: "confirmed", BlockHeight: 10}
	pending := &types.TxInItem{Tx: "pending", BlockHeight: 10}
	gone := &types.TxInItem{Tx: "gone", BlockHeight: 10}
	// an internal tx is on deck as both outbound and inbound
	internalOut := &types.TxInItem{Tx: "internal", BlockHeight: 10}
	internalIn := &types.TxInItem{Tx: "internal", BlockHeight: 10}
	client := &finalityTestChainClient{
		statuses: map[string]reorg.TxCheckStatus{
			"confirmed": reorg.TxStatusConfirmed,
			"pending":   reorg.TxStatusUnknown,
			"gone":      reorg.TxStatusErrata,
			"internal":  reorg.TxStatusUnknown,
		},
		calls: make(map[string]int),
	}
	deck := types.TxIn{
		Chain:   common.ETHChain,
		TxArray: []*types.TxInItem{confirmed, pending, gone, internalOut, internalIn, nil},
	}

	deadline := time.Now().Add(time.Minute)
	ready, held := obs.splitByFinality(deck, client, deadline)
	c.Assert(ready, DeepEquals, []*types.TxInItem{confirmed})
	c.Assert(held, DeepEquals, []*types.TxInItem{pending, internalOut, internalIn})
	c.Assert(client.calls["internal"], Equals, 1)

	// once the round's budget is spent the rest waits, unchecked
	client.calls = make(map[string]int)
	ready, held = obs.splitByFinality(deck, client, time.Now().Add(-time.Second))
	c.Assert(ready, HasLen, 0)
	c.Assert(held, DeepEquals, []*types.TxInItem{confirmed, pending, gone, internalOut, internalIn})
	c.Assert(client.calls, HasLen, 0)

	// mempool observations don't wait for a block
	deck.MemPool = true
	ready, held = obs.splitByFinality(deck, client, deadline)
	c.Assert(ready, DeepEquals, deck.TxArray)
	c.Assert(held, HasLen, 0)

	// chain clients without the check finalise on confirmation counting alone
	deck.MemPool = false
	ready, held = obs.splitByFinality(deck, s.b, deadline)
	c.Assert(ready, DeepEquals, deck.TxArray)
	c.Assert(held, HasLen, 0)
}

// heightFinalityClient confirms an observation only at the height its tx is on now.
type heightFinalityClient struct {
	chainclients.ChainClient
	heights map[string]int64
	calls   int
}

func (f *heightFinalityClient) CheckObservationFinality(item types.TxInItem, _ int64) reorg.TxCheckStatus {
	f.calls++
	if f.heights[item.Tx] == item.BlockHeight {
		return reorg.TxStatusConfirmed
	}
	return reorg.TxStatusErrata
}

// TestSplitByFinalityRemined: a BSC deck bundles blocks, so it can hold a tx observed
// at height 10, reorged out and re-mined at 11. The stale observation is dropped and
// the one at 11 is posted: its outcome is not taken from the stale one.
func (s *ObserverSuite) TestSplitByFinalityRemined(c *C) {
	obs := &Observer{
		logger:     log.With().Str("module", "observer-test").Logger(),
		errCounter: s.m.GetCounterVec(metrics.ObserverError),
	}
	coins := common.Coins{common.NewCoin(common.BNBBEP20Asset, cosmos.NewUint(1e8))}
	stale := &types.TxInItem{Tx: "remined", BlockHeight: 10, Sender: "user", To: "vault", Coins: coins}
	remined := &types.TxInItem{Tx: "remined", BlockHeight: 11, Sender: "user", To: "vault", Coins: coins}
	// the copies of an internal tx differ only in the vault they are observed for
	internalOut := &types.TxInItem{Tx: "internal", BlockHeight: 11, ObservedVaultPubKey: types2.GetRandomPubKey()}
	internalIn := &types.TxInItem{Tx: "internal", BlockHeight: 11, ObservedVaultPubKey: types2.GetRandomPubKey()}
	client := &heightFinalityClient{heights: map[string]int64{"remined": 11, "internal": 11}}
	deck := types.TxIn{
		Chain:   common.BSCChain,
		TxArray: []*types.TxInItem{stale, remined, internalOut, internalIn},
	}

	ready, held := obs.splitByFinality(deck, client, time.Now().Add(time.Minute))
	c.Assert(ready, DeepEquals, []*types.TxInItem{remined, internalOut, internalIn})
	c.Assert(held, HasLen, 0)
	c.Assert(client.calls, Equals, 3)
}
