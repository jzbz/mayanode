package dash

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/cosmos/cosmos-sdk/crypto/hd"
	cKeys "github.com/cosmos/cosmos-sdk/crypto/keyring"
	ctypes "gitlab.com/mayachain/binance-sdk/common/types"
	"gitlab.com/mayachain/dashd-go/btcjson"
	"gitlab.com/mayachain/dashd-go/rpcclient"
	dashtxscript "gitlab.com/mayachain/dashd-go/txscript"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	ttypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

const (
	bob      = "bob"
	password = "password"

	testAsgardAddress               common.Address = "XdbTQvYZyWapEewYfYKp62X3utk8EWU7E5"
	testInstantSendCycleBlockHeight int64          = 1500000
)

func TestPackage(t *testing.T) { TestingT(t) }

type DashSuite struct {
	client  *Client
	bridge  mayaclient.MayachainBridge
	cfg     config.BifrostChainConfiguration
	m       *metrics.Metrics
	kb      cKeys.Keyring
	mayadir string
}

var _ = Suite(
	&DashSuite{},
)

var (
	m       *metrics.Metrics
	server  *httptest.Server
	client  *Client
	bridge  mayaclient.MayachainBridge
	keybase cKeys.Keyring
)

// highValuePoolMgr forces a large USD quote so high-value thresholds are triggered.
type highValuePoolMgr struct{}

func (highValuePoolMgr) GetValue(source, target common.Asset, amount cosmos.Uint) (cosmos.Uint, error) {
	return amount.MulUint64(100), nil // 1 DASH -> 100 USD-equivalent
}

func GetMetricForTest(c *C) *metrics.Metrics {
	if m == nil {
		var err error
		m, err = metrics.NewMetrics(config.BifrostMetricsConfiguration{
			Enabled:      false,
			ListenPort:   9000,
			ReadTimeout:  time.Second / 10,
			WriteTimeout: time.Second / 10,
			Chains:       common.Chains{common.DASHChain},
		})
		c.Assert(m, NotNil)
		c.Assert(err, IsNil)
	}
	return m
}

// SetUpSuite initializes all shared resources between tests
func (s *DashSuite) SetUpSuite(c *C) {
	// Initialize shared HTTP server once for all tests
	server = httptest.NewServer(mockHttpResponses(c))

	// Create a shared in-memory keybase
	keybase = cKeys.NewInMemory()
	_, _, err := keybase.NewMnemonic(bob, cKeys.English, cmd.BASEChainHDPath, password, hd.Secp256k1)
	c.Assert(err, IsNil)
	s.kb = keybase

	// Initialize metrics once
	s.m = GetMetricForTest(c)

	// Set up shared config for all tests
	s.cfg = config.BifrostChainConfiguration{
		ChainID:     "DASH",
		UserName:    "bob",
		Password:    "password",
		DisableTLS:  true,
		HTTPostMode: true,
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:     1,
			MaxReorgRescanBlocks: 1,
		},
	}
	s.cfg.RPCHost = server.Listener.Addr().String()

	// Set up the initial network configuration once
	ttypes.SetupConfigForTest()
	ctypes.Network = ctypes.TestNetwork

	// Create a directory for maya bridge
	ns := strconv.Itoa(time.Now().Nanosecond())
	s.mayadir = filepath.Join(os.TempDir(), ns, ".mayacli")

	// Set up maya bridge config
	cfg := config.BifrostClientConfiguration{
		ChainID:         "mayachain",
		ChainHost:       server.Listener.Addr().String(),
		SignerName:      "bob",
		SignerPasswd:    "password",
		ChainHomeFolder: s.mayadir,
	}

	// Create shared bridge and client to be reused across tests
	mayaKeys := mayaclient.NewKeysWithKeybase(s.kb, cfg.SignerName, cfg.SignerPasswd)
	bridge, err = mayaclient.NewMayachainBridge(cfg, s.m, mayaKeys)
	c.Assert(err, IsNil)

	client, err = NewClient(mayaKeys, s.cfg, nil, bridge, s.m)
	c.Assert(err, IsNil)
	c.Assert(client, NotNil)

	// Set the shared instances on the suite
	s.bridge = bridge
	s.client = client

	s.client.poolMgr = highValuePoolMgr{}
}

func (s *DashSuite) TearDownSuite(c *C) {
	if server != nil {
		server.Close()
		server = nil
	}

	if err := os.RemoveAll(s.mayadir); err != nil {
		c.Error(err)
	}
}

func (s *DashSuite) SetUpTest(c *C) {
	// The suite shares one client: start every test without an asgard list, so a
	// failed refresh remembered by one test does not leak into the next.
	s.client.asgardCache.Store(nil)
	c.Assert(s.client.temporalStorage.PruneObservedTxBeforeHeight(1e18), IsNil)
	c.Assert(s.client.temporalStorage.PruneMempoolTx(func(string) bool { return true }), IsNil)
}

type instantSendTestSetup struct {
	instantSendUSDThreshold uint64
	minFeeRateSatPerVByte   float64
	maxMempoolAge           time.Duration
	asgardAddresses         []common.Address
}

// dashTestRPCRequest is the minimal JSON-RPC request shape needed by the local
// Dash RPC server used for InstantSend cache/cap tests.
type dashTestRPCRequest struct {
	Method string            `json:"method"`
	Params []json.RawMessage `json:"params"`
	ID     any               `json:"id"`
}

func (s *DashSuite) setupInstantSendTest(c *C, setup instantSendTestSetup) func() {
	origInstantSendCfg := s.client.instantSendCfg
	origAsgardCache := s.client.asgardCache.Load()
	origCurrentBlockHeight := s.client.currentBlockHeight.Load()

	s.client.instantSendCfg.Enabled = true
	s.client.instantSendCfg.USDThreshold = setup.instantSendUSDThreshold
	s.client.instantSendCfg.MinFeeRateSatPerVByte = setup.minFeeRateSatPerVByte
	s.client.instantSendCfg.MaxMempoolAge = setup.maxMempoolAge
	s.client.currentBlockHeight.Store(testInstantSendCycleBlockHeight + 1)

	c.Assert(s.client.temporalStorage.PruneObservedTxBeforeHeight(1e18), IsNil)                 // clear all observed txs
	c.Assert(s.client.temporalStorage.PruneMempoolTx(func(string) bool { return true }), IsNil) // clear all tracked mempool txids

	asgardAddresses := setup.asgardAddresses
	if len(asgardAddresses) == 0 {
		asgardAddresses = []common.Address{testAsgardAddress}
	}
	s.client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: asgardAddresses,
		FetchedAt: time.Now(),
	})

	return func() {
		s.client.asgardCache.Store(origAsgardCache)
		s.client.instantSendCfg = origInstantSendCfg
		s.client.currentBlockHeight.Store(origCurrentBlockHeight)
	}
}

// useDashRPCServer swaps the suite client onto a local JSON-RPC server so tests
// can assert exact Dash RPC call order without relying on live daemon behavior.
func (s *DashSuite) useDashRPCServer(c *C, handler func(method string, params []json.RawMessage) any) func() {
	rpcServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()

		var req dashTestRPCRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			c.Fatalf("decode rpc request: %v", err)
		}

		result := handler(req.Method, req.Params)
		var rpcErr *btcjson.RPCError
		if err, ok := result.(*btcjson.RPCError); ok {
			rpcErr = err
			result = nil
		}
		resp := map[string]any{
			"jsonrpc": "1.0",
			"id":      req.ID,
			"result":  result,
			"error":   rpcErr,
		}
		if err := json.NewEncoder(w).Encode(resp); err != nil {
			c.Fatalf("encode rpc response: %v", err)
		}
	}))

	rpc, err := rpcclient.New(&rpcclient.ConnConfig{
		Host:         rpcServer.Listener.Addr().String(),
		User:         bob,
		Pass:         password,
		DisableTLS:   true,
		HTTPPostMode: true,
	}, nil)
	c.Assert(err, IsNil)

	origClient := s.client.client
	origCfg := s.client.cfg
	s.client.client = rpc

	return func() {
		s.client.client = origClient
		s.client.cfg = origCfg
		rpc.Shutdown()
		rpcServer.Close()
	}
}

// dashTestMempoolEntry emits the Dash Core 23+ nested fee shape so tests cover
// the compatibility path added for newer Dash nodes.
func dashTestMempoolEntry(baseFee float64) map[string]any {
	return map[string]any{
		"size":   200,
		"vsize":  200,
		"weight": 800,
		"fees": map[string]any{
			"base": baseFee,
		},
		"time":   time.Now().Unix(),
		"height": 123,
	}
}

// dashUnlockedRawTx returns a valid raw-transaction response that deliberately
// lacks InstantSend locks, letting tests stop before getislocks should be used.
func dashUnlockedRawTx(txid string) map[string]any {
	return map[string]any{
		"txid":                 txid,
		"hash":                 txid,
		"version":              2,
		"locktime":             0,
		"confirmations":        0,
		"instantlock":          false,
		"instantlock_internal": false,
	}
}

func dashLockedRawTx(txid string) map[string]any {
	tx := dashUnlockedRawTx(txid)
	tx["instantlock"] = true
	return tx
}

func (s *DashSuite) TestGetBlock(c *C) {
	block, err := s.client.getBlock(1696761)
	c.Assert(err, IsNil)
	c.Assert(block.Hash, Equals, "0000000000000002cb2f0d030e9744cd6d93b913b80958b232e4f0b84d828ecf")
	c.Assert(block.Tx[0].Txid, Equals, "cc80c1b9768195613e67703c6aca3df45f0705f585da8498d1ffaef3b746352a")
	c.Assert(block.Tx, HasLen, 9)
}

func (s *DashSuite) TestMedianUSDValueForDash(c *C) {
	price, err := s.client.medianUSDValueForDash(cosmos.NewUint(common.One))
	c.Assert(err, IsNil)
	c.Assert(price.Equal(cosmos.NewUint(100*common.One)), Equals, true) // 1 DASH -> 100 USD
}

func (s *DashSuite) TestDashMempoolEntryFeeRateMilliSatPerVByte(c *C) {
	tests := []struct {
		name  string
		entry dashMempoolEntry
		want  uint64
	}{
		{
			name: "legacy top-level fee",
			entry: dashMempoolEntry{
				Vsize: 250,
				Fee:   0.0001,
			},
			want: 40000,
		},
		{
			name: "fractional fee rate",
			entry: dashMempoolEntry{
				Vsize: 250,
				Fees: dashMempoolFees{
					Base: 0.00000375,
				},
			},
			want: 1500,
		},
		{
			name: "dash core nested fee",
			entry: dashMempoolEntry{
				Vsize: 240,
				Fees: dashMempoolFees{
					Base: 0.00015,
				},
			},
			want: 62500,
		},
		{
			name: "floor fractional millisat",
			entry: dashMempoolEntry{
				Vsize: 3,
				Fee:   0.00000002,
			},
			want: 666,
		},
		{
			name: "do not round slightly below threshold",
			entry: dashMempoolEntry{
				Vsize: 10000,
				Fee:   0.00014996,
			},
			want: 1499,
		},
		{
			name: "zero vsize",
			entry: dashMempoolEntry{
				Vsize: 0,
				Fee:   0.0001,
			},
			want: 0,
		},
		{
			name: "negative fee",
			entry: dashMempoolEntry{
				Vsize: 250,
				Fee:   -0.0001,
			},
			want: 0,
		},
	}

	for _, tt := range tests {
		got := tt.entry.FeeRateMilliSatPerVByte()
		if got != tt.want {
			c.Fatalf("FeeRateMilliSatPerVByte() = %d, want %d (%s)", got, tt.want, tt.name)
		}
	}
}

func (s *DashSuite) TestAllowInstantSendPolicyBoundaries(c *C) {
	client := Client{
		instantSendCfg: config.DashInstantSendConfiguration{
			USDThreshold:          10,
			MinFeeRateSatPerVByte: 1.5,
		},
	}
	thresholdUSD := cosmos.NewUint(10).MulUint64(common.One)

	allow, reason := client.allowInstantSend(1499, 0, true, cosmos.ZeroUint())
	c.Assert(allow, Equals, false)
	c.Assert(reason, Equals, "fee rate too low: 1.499 sat/vB < 1.500 sat/vB")

	allow, reason = client.allowInstantSend(1500, 0, false, thresholdUSD)
	c.Assert(allow, Equals, false)
	c.Assert(reason, Equals, "usd value 10.000000 >= threshold 10")

	allow, reason = client.allowInstantSend(1500, 0, false, thresholdUSD.Sub(cosmos.NewUint(1)))
	c.Assert(allow, Equals, true)
	c.Assert(reason, Equals, "")
}

// TestInstantSendBlockedByHighValueThreshold ensures high-value IS txs fall back to blocks.
func (s *DashSuite) TestInstantSendBlockedByHighValueThreshold(c *C) {
	// const txid = "b4c78aac6d5003f969d78c74920b0a47cc92d852ddc7a11d28141a71dafbe632"
	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{
		instantSendUSDThreshold: 1, // force a high USD quote so the tx exceeds the threshold
		minFeeRateSatPerVByte:   0,
		maxMempoolAge:           0,
	})
	defer cleanup()

	txIn, err := s.client.getInstantSendLocks(200)
	c.Assert(err, IsNil)
	// Should be skipped because USD value exceeds the tiny threshold.
	c.Assert(txIn.TxArray, HasLen, 0)
	c.Assert(txIn.Count, Equals, "0")
}

// TestInstantSendBlocksThresholdBoundary documents the strict threshold rule:
// InstantSend is only allowed below the configured USD threshold.
func (s *DashSuite) TestInstantSendBlocksThresholdBoundary(c *C) {
	client := Client{
		instantSendCfg: config.DashInstantSendConfiguration{
			USDThreshold: 10,
		},
	}
	allow, reason := client.allowInstantSend(0, 0, false, cosmos.NewUint(10*common.One))
	c.Assert(allow, Equals, false)
	c.Assert(reason, Equals, "usd value 10.000000 >= threshold 10")
}

// TestUpdateInstantSendCfgMimirOverrides ensures mimir values override the static
// config and that unset/non-positive values leave the gates untouched.
func (s *DashSuite) TestUpdateInstantSendCfgMimirOverrides(c *C) {
	origCfg := s.client.instantSendCfg
	origMimir := make(map[string]int64, len(mockMimirValues))
	maps.Copy(origMimir, mockMimirValues)
	defer func() {
		s.client.instantSendCfg = origCfg
		maps.Copy(mockMimirValues, origMimir)
	}()

	s.client.instantSendCfg = config.DashInstantSendConfiguration{}.WithDefaults()
	s.client.instantSendCfg.Enabled = true
	s.client.instantSendCfg.USDThreshold = 5000
	s.client.instantSendCfg.MinFeeRateSatPerVByte = 8.0

	// The bridge caches endpoint responses for a block time; flush between
	// mock mimir changes so each updateInstantSendCfg call sees fresh values.
	refresh := func() {
		mayaclient.FlushHTTPResponseCache()
		s.client.updateInstantSendCfg()
	}

	// All keys unset (-1): nothing changes.
	refresh()
	c.Assert(s.client.instantSendCfg.Enabled, Equals, true)
	c.Assert(s.client.instantSendCfg.USDThreshold, Equals, uint64(5000))
	c.Assert(s.client.instantSendCfg.MinFeeRateSatPerVByte, Equals, 8.0)
	c.Assert(s.client.instantSendCfg.MaxMempoolAge, Equals, 2*time.Minute)

	// Positive overrides apply.
	mockMimirValues[DashInstantSendUSDThresholdMimirKey] = 10000
	mockMimirValues[DashInstantSendMinFeeRateMimirKey] = 2000 // 2 sat/vbyte
	mockMimirValues[DashInstantSendMaxMempoolAgeMimirKey] = 300
	refresh()
	c.Assert(s.client.instantSendCfg.USDThreshold, Equals, uint64(10000))
	c.Assert(s.client.instantSendCfg.MinFeeRateSatPerVByte, Equals, 2.0)
	c.Assert(s.client.instantSendCfg.MaxMempoolAge, Equals, 5*time.Minute)

	// Zero is ignored for fee rate and age: those gates cannot be disabled via mimir.
	mockMimirValues[DashInstantSendMinFeeRateMimirKey] = 0
	mockMimirValues[DashInstantSendMaxMempoolAgeMimirKey] = 0
	refresh()
	c.Assert(s.client.instantSendCfg.MinFeeRateSatPerVByte, Equals, 2.0)
	c.Assert(s.client.instantSendCfg.MaxMempoolAge, Equals, 5*time.Minute)

	// Disabling via mimir short-circuits before the other gates are read.
	mockMimirValues[DashInstantSendEnabledMimirKey] = 0
	mockMimirValues[DashInstantSendMinFeeRateMimirKey] = 9000
	refresh()
	c.Assert(s.client.instantSendCfg.Enabled, Equals, false)
	c.Assert(s.client.instantSendCfg.MinFeeRateSatPerVByte, Equals, 2.0)
}

func (s *DashSuite) TestFetchTxs(c *C) {
	var vaultPubKey common.PubKey
	var err error
	if common.CurrentChainNetwork == common.MainNet {
		vaultPubKey, err = common.NewPubKey("mayapub1addwnpepqw0anseu8gqs52equc5phn980d78p2c8q7t2pwl92eg4lflr92hmu9xl2za") // from PubKeys-Mainnet.json
	} else {
		vaultPubKey, err = common.NewPubKey("tmayapub1addwnpepqflvfv08t6qt95lmttd6wpf3ss8wx63e9vf6fvyuj2yy6nnyna5769e5dlr") // from PubKeys.json
	}
	c.Assert(err, IsNil, Commentf(vaultPubKey.String()))
	vaultAddress, err := vaultPubKey.GetAddress(s.client.GetChain())
	c.Assert(err, IsNil)
	vaultAddressString := vaultAddress.String()

	txs, err := s.client.FetchTxs(0, 0)
	c.Assert(err, IsNil)
	c.Assert(txs.Chain, Equals, common.DASHChain)
	c.Assert(txs.Count, Equals, "3")
	c.Assert(txs.TxArray[0].BlockHeight, Equals, int64(1500000))
	c.Assert(txs.TxArray[0].Tx, Equals, "257cf06031508e0c98281dce36b8053025b4c940a9babf129ef09055871e4576")
	c.Assert(txs.TxArray[0].Sender, Equals, "XfzcD6HBSkYzW35Z5yaCnpMkdngp1d1uzA")
	c.Assert(txs.TxArray[0].To, Equals, vaultAddressString)
	c.Assert(txs.TxArray[0].Coins.Equals(common.Coins{common.NewCoin(common.DASHAsset, cosmos.NewUint(101483085))}), Equals, true)
	c.Assert(txs.TxArray[0].Gas.Equals(common.Gas{common.NewCoin(common.DASHAsset, cosmos.NewUint(100000))}), Equals, true)
	c.Assert(txs.TxArray, HasLen, 3)
}

func (s *DashSuite) TestFetchTxsDoesNotToggleObservedTxCache(c *C) {
	c.Assert(s.client.temporalStorage.PruneObservedTxBeforeHeight(1e18), IsNil)

	block, err := s.client.getBlock(0)
	c.Assert(err, IsNil)
	// the block scan tracks the reported txs, so a scan of the block again
	// reports none of them
	scan := func() (types.TxIn, error) { return s.client.FetchTxs(block.Height, block.Height) }

	firstScan, err := scan()
	c.Assert(err, IsNil)
	c.Assert(firstScan.TxArray, HasLen, 3)
	c.Assert(firstScan.TxArray[0].Tx, Equals, "257cf06031508e0c98281dce36b8053025b4c940a9babf129ef09055871e4576")

	secondScan, err := scan()
	c.Assert(err, IsNil)
	c.Assert(secondScan.TxArray, HasLen, 0)

	thirdScan, err := scan()
	c.Assert(err, IsNil)
	c.Assert(thirdScan.TxArray, HasLen, 0)
}

func (s *DashSuite) TestGetSender(c *C) {
	tx := btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "9d340b9f72976b1a85679e0b617d46a442ae654fc964eaeea4928e56841c94cb",
				Vout: 0,
			},
		},
	}
	sender, err := s.client.getSender(&tx)
	c.Assert(err, IsNil)
	c.Assert(sender, Equals, "XtCRm5UTh6fzC2ekSKZv3xRc31VFp6rT3r")

	tx.Vin[0].Vout = 1
	sender, err = s.client.getSender(&tx)
	c.Assert(err, IsNil)
	c.Assert(sender, Equals, "XfzcD6HBSkYzW35Z5yaCnpMkdngp1d1uzA")
}

func (s *DashSuite) TestGetSenderRejectsBareMultisig(c *C) {
	// 1-of-2 bare multisig: OP_1 <victim> <attacker> OP_2 OP_CHECKMULTISIG
	victim, err := hex.DecodeString("0281feb90c058c3436f8bc361930ae99fcfb530a699cdad141d7244bfcad521a1f")
	c.Assert(err, IsNil)
	attacker, err := hex.DecodeString("02c6047f9441ed7d6d3045406e95c07cd85c778e4b8cef3ca7abac09b95c709ee5")
	c.Assert(err, IsNil)
	script, err := dashtxscript.NewScriptBuilder().
		AddOp(dashtxscript.OP_1).AddData(victim).AddData(attacker).
		AddOp(dashtxscript.OP_2).AddOp(dashtxscript.OP_CHECKMULTISIG).Script()
	c.Assert(err, IsNil)
	scriptType, addrs, _, err := dashtxscript.ExtractPkScriptAddrs(script, s.client.getChainCfg())
	c.Assert(err, IsNil)
	c.Assert(scriptType, Equals, dashtxscript.MultiSigTy)
	// legacy dashd verbose output lists one P2PKH address per pubkey
	legacyAddresses := make([]string, 0, len(addrs))
	for _, a := range addrs {
		legacyAddresses = append(legacyAddresses, a.String())
	}

	const prevTxID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	rpcCleanup := s.useDashRPCServer(c, func(method string, params []json.RawMessage) any {
		if method != "getrawtransaction" {
			c.Fatalf("unexpected method: %s", method)
		}
		return btcjson.TxRawResult{
			Txid: prevTxID,
			Vout: []btcjson.Vout{{
				Value: 0.1,
				N:     0,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Hex:       hex.EncodeToString(script),
					Type:      "multisig",
					ReqSigs:   1,
					Addresses: legacyAddresses,
				},
			}},
		}
	})
	defer rpcCleanup()

	tx := btcjson.TxRawResult{Vin: []btcjson.Vin{{Txid: prevTxID, Vout: 0}}}
	sender, err := s.client.getSender(&tx)
	c.Assert(err, NotNil)
	c.Assert(err.Error(), Equals, "sender utxo must be single-sig")
	c.Assert(sender, Equals, "")
}

func (s *DashSuite) TestGetMemo(c *C) {
	script, err := dashtxscript.NullDataScript([]byte("thorchain:consolidate"))
	c.Assert(err, IsNil)
	tx := btcjson.TxRawResult{
		Vout: []btcjson.Vout{
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Hex:       hex.EncodeToString(script),
					ReqSigs:   0,
					Type:      "nulldata",
					Addresses: nil,
				},
			},
		},
	}
	memo, err := s.client.getMemo(&tx)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "thorchain:consolidate")

	part1 := "swap:eth.0xc54c1512696F3EA7956bd9aD410818eEcADCFfff:0xc54c1512696F3EA7956bd9aD41"
	part2 := "0818eEcADCFfff:10000000000"
	script1, err := dashtxscript.NullDataScript([]byte(part1))
	c.Assert(err, IsNil)
	script2, err := dashtxscript.NullDataScript([]byte(part2))
	c.Assert(err, IsNil)
	tx = btcjson.TxRawResult{
		Vout: []btcjson.Vout{
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Hex:  hex.EncodeToString(script1),
					Type: "nulldata",
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Hex:  hex.EncodeToString(script2),
					Type: "nulldata",
				},
			},
		},
	}
	memo, err = s.client.getMemo(&tx)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "swap:eth.0xc54c1512696F3EA7956bd9aD410818eEcADCFfff:0xc54c1512696F3EA7956bd9aD410818eEcADCFfff:10000000000")

	tx = btcjson.TxRawResult{
		Vout: []btcjson.Vout{},
	}
	memo, err = s.client.getMemo(&tx)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "")
}

func (s *DashSuite) TestGetMemoNew(c *C) {
	// Prefer Hex even if asm is present or formatted strangely.
	noopScript, err := dashtxscript.NullDataScript([]byte("NOOP"))
	c.Assert(err, IsNil)
	tx := btcjson.TxRawResult{
		Vout: []btcjson.Vout{
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 1347374926", // Dash Core may render short pushdata as a decimal script-number
					Hex:  hex.EncodeToString(noopScript),
					Type: "nulldata",
				},
			},
		},
	}
	memo, err := s.client.getMemo(&tx)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "NOOP")

	part1 := "swap:eth.0xc54c1512696F3EA7956bd9aD410818eEcADCFfff:0xc54c1512696F3EA7956bd9aD41"
	part2 := "0818eEcADCFfff:10000000000"
	script1, err := dashtxscript.NullDataScript([]byte(part1))
	c.Assert(err, IsNil)
	script2, err := dashtxscript.NullDataScript([]byte(part2))
	c.Assert(err, IsNil)
	tx = btcjson.TxRawResult{
		Vout: []btcjson.Vout{
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Hex:  hex.EncodeToString(script1),
					Type: "nulldata",
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Hex:  hex.EncodeToString(script2),
					Type: "nulldata",
				},
			},
		},
	}
	memo, err = s.client.getMemo(&tx)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "swap:eth.0xc54c1512696F3EA7956bd9aD410818eEcADCFfff:0xc54c1512696F3EA7956bd9aD410818eEcADCFfff:10000000000")

	// No nulldata vouts yields empty memo.
	tx = btcjson.TxRawResult{Vout: []btcjson.Vout{}}
	memo, err = s.client.getMemo(&tx)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "")
}

// TestGetInstantSendLocks surfaces an IS tx once and ignores it on subsequent scans.
func (s *DashSuite) TestGetInstantSendLocks(c *C) {
	const txid = "b4c78aac6d5003f969d78c74920b0a47cc92d852ddc7a11d28141a71dafbe632"
	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{
		instantSendUSDThreshold: 10,
		minFeeRateSatPerVByte:   0,
		maxMempoolAge:           0,
	})
	defer cleanup()

	txIn, err := s.client.getInstantSendLocks(123)
	c.Assert(err, IsNil)
	c.Assert(txIn.Finalised, Equals, true)
	c.Assert(txIn.TxArray, HasLen, 1)
	c.Assert(txIn.Count, Equals, "1")
	c.Assert(txIn.TxArray[0].Tx, Equals, txid)
	c.Assert(txIn.TxArray[0].BlockHeight, Equals, int64(1500000))

	// second pass should be suppressed by tracked mempool/observed tx state
	txInAgain, err := s.client.getInstantSendLocks(124)
	c.Assert(err, IsNil)
	c.Assert(txInAgain.TxArray, HasLen, 0)
	c.Assert(txInAgain.Count, Equals, "0")
}

// TestGetInstantSendLocksFallbackForOldDaemon keeps InstantSend compatible with
// Dash daemons that expose instantlock flags but do not have getislocks.
func (s *DashSuite) TestGetInstantSendLocksFallbackForOldDaemon(c *C) {
	const txid = "b4c78aac6d5003f969d78c74920b0a47cc92d852ddc7a11d28141a71dafbe632"
	const prevTxID = "5da79b6f016521a92b6ed45803f99950649efdeb495fd27e3e7d309ac611336c"

	var txFixture struct {
		Result map[string]any `json:"result"`
	}
	c.Assert(json.Unmarshal(getCachedFixture("/dash/tx.json", c), &txFixture), IsNil)
	var prevTxFixture struct {
		Result map[string]any `json:"result"`
	}
	c.Assert(json.Unmarshal(getCachedFixture("/dash/tx-5da7.json", c), &prevTxFixture), IsNil)

	getISLocksCalls := 0
	rpcCleanup := s.useDashRPCServer(c, func(method string, params []json.RawMessage) any {
		switch method {
		case "getrawmempool":
			return map[string]any{
				txid: dashTestMempoolEntry(0.00002),
			}
		case "getrawtransaction":
			var requestedTxID string
			c.Assert(json.Unmarshal(params[0], &requestedTxID), IsNil)
			switch requestedTxID {
			case txid:
				return txFixture.Result
			case prevTxID:
				return prevTxFixture.Result
			default:
				c.Fatalf("unexpected raw tx lookup: %s", requestedTxID)
			}
		case "getislocks":
			getISLocksCalls++
			return btcjson.ErrRPCMethodNotFound
		default:
			c.Fatalf("unexpected method: %s", method)
		}
		return nil
	})
	defer rpcCleanup()

	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{
		instantSendUSDThreshold: 10,
		minFeeRateSatPerVByte:   0,
		maxMempoolAge:           0,
	})
	defer cleanup()

	txIn, err := s.client.getInstantSendLocks(777)
	c.Assert(err, IsNil)
	c.Assert(getISLocksCalls, Equals, 1)
	c.Assert(txIn.Finalised, Equals, true)
	c.Assert(txIn.TxArray, HasLen, 1)
	c.Assert(txIn.Count, Equals, "1")
	c.Assert(txIn.TxArray[0].Tx, Equals, txid)
	c.Assert(txIn.TxArray[0].BlockHeight, Equals, int64(777))
}

// TestGetInstantSendLocksSkipsDust ensures the InstantSend mempool path applies
// the same dust threshold as block observation: a below-dust inbound must never
// be reported, otherwise mayanode credits the vault with an amount the signer
// refuses to spend and spend-all outbounds (migrates) come up permanently short.
func (s *DashSuite) TestGetInstantSendLocksSkipsDust(c *C) {
	const txid = "b4c78aac6d5003f969d78c74920b0a47cc92d852ddc7a11d28141a71dafbe632"
	const prevTxID = "5da79b6f016521a92b6ed45803f99950649efdeb495fd27e3e7d309ac611336c"

	var txFixture struct {
		Result map[string]any `json:"result"`
	}
	c.Assert(json.Unmarshal(getCachedFixture("/dash/tx.json", c), &txFixture), IsNil)
	// pay a below-dust amount (1010 duffs < 10000 dust threshold) to the vault
	vouts, ok := txFixture.Result["vout"].([]any)
	c.Assert(ok, Equals, true)
	vout0, ok := vouts[0].(map[string]any)
	c.Assert(ok, Equals, true)
	vout0["value"] = 0.00001010
	var prevTxFixture struct {
		Result map[string]any `json:"result"`
	}
	c.Assert(json.Unmarshal(getCachedFixture("/dash/tx-5da7.json", c), &prevTxFixture), IsNil)

	rpcCleanup := s.useDashRPCServer(c, func(method string, params []json.RawMessage) any {
		switch method {
		case "getrawmempool":
			return map[string]any{
				txid: dashTestMempoolEntry(0.00002),
			}
		case "getrawtransaction":
			var requestedTxID string
			c.Assert(json.Unmarshal(params[0], &requestedTxID), IsNil)
			switch requestedTxID {
			case txid:
				return txFixture.Result
			case prevTxID:
				return prevTxFixture.Result
			default:
				c.Fatalf("unexpected raw tx lookup: %s", requestedTxID)
			}
		case "getislocks":
			return btcjson.ErrRPCMethodNotFound
		default:
			c.Fatalf("unexpected method: %s", method)
		}
		return nil
	})
	defer rpcCleanup()

	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{
		instantSendUSDThreshold: 10,
		minFeeRateSatPerVByte:   0,
		maxMempoolAge:           0,
	})
	defer cleanup()

	txIn, err := s.client.getInstantSendLocks(777)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 0)
	c.Assert(txIn.Count, Equals, "0")

	// Below-dust is terminal: the txid stays reserved in the mempool cache so it
	// is not refetched on every scan.
	added, err := s.client.temporalStorage.TrackMempoolTx(txid)
	c.Assert(err, IsNil)
	c.Assert(added, Equals, false)

	// And it must not have been marked observed — once mined, the block path's
	// own dust filter is the authority.
	exist, err := s.client.temporalStorage.TrackObservedTx(txid, 777)
	c.Assert(err, IsNil)
	c.Assert(exist, Equals, true)
}

// TestGetInstantSendLocksMempoolAge blocks IS for txs that linger too long in mempool.
func (s *DashSuite) TestGetInstantSendLocksMempoolAge(c *C) {
	const txid = "b4c78aac6d5003f969d78c74920b0a47cc92d852ddc7a11d28141a71dafbe632"
	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{
		instantSendUSDThreshold: 10,
		minFeeRateSatPerVByte:   0,
		maxMempoolAge:           time.Nanosecond,
	})
	defer cleanup()

	txIn, err := s.client.getInstantSendLocks(125)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 0)
	c.Assert(txIn.Count, Equals, "0")

	// Policy failures should not be cached as processed, so a later eligible scan can retry.
	added, err := s.client.temporalStorage.TrackMempoolTx(txid)
	c.Assert(err, IsNil)
	c.Assert(added, Equals, true)

	// Ensure the tx wasn't marked observed; it should simply be skipped due to age.
	exist, err := s.client.temporalStorage.TrackObservedTx(txid, 125)
	c.Assert(err, IsNil)
	c.Assert(exist, Equals, true)
}

// TestGetInstantSendLocksRetriesPolicyFailures verifies failed policy checks do
// not strand a txid in the mempool cache forever.
func (s *DashSuite) TestGetInstantSendLocksRetriesPolicyFailures(c *C) {
	const txid = "b4c78aac6d5003f969d78c74920b0a47cc92d852ddc7a11d28141a71dafbe632"
	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{
		instantSendUSDThreshold: 10,
		minFeeRateSatPerVByte:   0,
		maxMempoolAge:           time.Nanosecond,
	})
	defer cleanup()

	txIn, err := s.client.getInstantSendLocks(125)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 0)

	s.client.instantSendCfg.MaxMempoolAge = 0
	txIn, err = s.client.getInstantSendLocks(126)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 1)
	c.Assert(txIn.TxArray[0].Tx, Equals, txid)
}

// TestGetInstantSendLocksSkipsCachedBeforeRawTxFetch guards the performance
// fix: cached txids must not trigger another expensive raw-transaction RPC.
func (s *DashSuite) TestGetInstantSendLocksSkipsCachedBeforeRawTxFetch(c *C) {
	cached := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	fresh := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	var rawLookups []string

	rpcCleanup := s.useDashRPCServer(c, func(method string, params []json.RawMessage) any {
		switch method {
		case "getrawmempool":
			return map[string]any{
				cached: dashTestMempoolEntry(0.00002),
				fresh:  dashTestMempoolEntry(0.00002),
			}
		case "getrawtransaction":
			var txid string
			c.Assert(json.Unmarshal(params[0], &txid), IsNil)
			if txid == cached {
				c.Fatalf("cached tx should not be fetched again")
			}
			rawLookups = append(rawLookups, txid)
			return dashUnlockedRawTx(txid)
		case "getislocks":
			c.Fatalf("unlocked tx should not fetch instantsend locks")
		default:
			c.Fatalf("unexpected method: %s", method)
		}
		return nil
	})
	defer rpcCleanup()
	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{})
	defer cleanup()
	s.client.cfg.TransactionBatchSize = 10
	s.client.cfg.ParallelMempoolScan = 1
	c.Assert(s.client.tryAddToMemPoolCache(cached), Equals, true)

	txIn, err := s.client.getInstantSendLocks(123)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 0)
	c.Assert(rawLookups, DeepEquals, []string{fresh})
}

// TestGetInstantSendLocksCapsMempoolWork proves the per-cycle cap is applied
// before worker launch and before raw-transaction lookups.
func (s *DashSuite) TestGetInstantSendLocksCapsMempoolWork(c *C) {
	txA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	txB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	txC := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	rawLookups := 0

	rpcCleanup := s.useDashRPCServer(c, func(method string, params []json.RawMessage) any {
		switch method {
		case "getrawmempool":
			return map[string]any{
				txA: dashTestMempoolEntry(0.00002),
				txB: dashTestMempoolEntry(0.00002),
				txC: dashTestMempoolEntry(0.00002),
			}
		case "getrawtransaction":
			var txid string
			c.Assert(json.Unmarshal(params[0], &txid), IsNil)
			rawLookups++
			if rawLookups > 1 {
				c.Fatalf("expected per-cycle cap to allow only one raw tx lookup")
			}
			return dashUnlockedRawTx(txid)
		case "getislocks":
			c.Fatalf("unlocked tx should not fetch instantsend locks")
		default:
			c.Fatalf("unexpected method: %s", method)
		}
		return nil
	})
	defer rpcCleanup()
	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{})
	defer cleanup()
	s.client.cfg.TransactionBatchSize = 1
	s.client.cfg.ParallelMempoolScan = 1

	txIn, err := s.client.getInstantSendLocks(123)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 0)
	c.Assert(rawLookups, Equals, 1)
}

// TestGetInstantSendLocksBatchesLockLookup confirms InstantSend lock lookups
// are batched after the raw transaction flags identify locked candidates.
func (s *DashSuite) TestGetInstantSendLocksBatchesLockLookup(c *C) {
	txA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	txB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	var lockBatches [][]string

	rpcCleanup := s.useDashRPCServer(c, func(method string, params []json.RawMessage) any {
		switch method {
		case "getrawmempool":
			return map[string]any{
				txA: dashTestMempoolEntry(0.00002),
				txB: dashTestMempoolEntry(0.00002),
			}
		case "getrawtransaction":
			var txid string
			c.Assert(json.Unmarshal(params[0], &txid), IsNil)
			switch txid {
			case txA, txB:
				return dashLockedRawTx(txid)
			default:
				c.Fatalf("unexpected raw tx lookup: %s", txid)
			}
		case "getislocks":
			var requested []string
			c.Assert(json.Unmarshal(params[0], &requested), IsNil)
			lockBatches = append(lockBatches, requested)
			locks := make([]any, len(requested))
			for i := range requested {
				locks[i] = "None"
			}
			return locks
		default:
			c.Fatalf("unexpected method: %s", method)
		}
		return nil
	})
	defer rpcCleanup()
	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{})
	defer cleanup()
	s.client.cfg.TransactionBatchSize = 10
	s.client.cfg.ParallelMempoolScan = 2

	txIn, err := s.client.getInstantSendLocks(testInstantSendCycleBlockHeight + 1)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 0)
	c.Assert(lockBatches, HasLen, 1)
	c.Assert(lockBatches[0], HasLen, 2)
	seen := map[string]bool{}
	for _, txid := range lockBatches[0] {
		seen[txid] = true
	}
	c.Assert(seen[txA], Equals, true)
	c.Assert(seen[txB], Equals, true)
}

// TestGetInstantSendLocksCachesCycleBlockHeight confirms txs locked in the
// same quorum cycle share one cycle-block height lookup.
func (s *DashSuite) TestGetInstantSendLocksCachesCycleBlockHeight(c *C) {
	txA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	txB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	cycleHash := "0000000000000002cb2f0d030e9744cd6d93b913b80958b232e4f0b84d828ecf"
	getBlockCalls := 0

	rpcCleanup := s.useDashRPCServer(c, func(method string, params []json.RawMessage) any {
		switch method {
		case "getrawmempool":
			return map[string]any{
				txA: dashTestMempoolEntry(0.00002),
				txB: dashTestMempoolEntry(0.00002),
			}
		case "getrawtransaction":
			var txid string
			c.Assert(json.Unmarshal(params[0], &txid), IsNil)
			switch txid {
			case txA, txB:
				return dashLockedRawTx(txid)
			default:
				c.Fatalf("unexpected raw tx lookup: %s", txid)
			}
		case "getislocks":
			var requested []string
			c.Assert(json.Unmarshal(params[0], &requested), IsNil)
			locks := make([]any, len(requested))
			for i, txid := range requested {
				locks[i] = map[string]any{
					"txid":      txid,
					"inputs":    []map[string]any{},
					"cycleHash": cycleHash,
					"signature": "signature",
					"hex":       "010203",
				}
			}
			return locks
		case "getblock":
			getBlockCalls++
			return map[string]any{
				"hash":          cycleHash,
				"confirmations": 1,
				"height":        testInstantSendCycleBlockHeight,
				"tx":            []any{},
			}
		default:
			c.Fatalf("unexpected method: %s", method)
		}
		return nil
	})
	defer rpcCleanup()
	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{})
	defer cleanup()
	s.client.cfg.TransactionBatchSize = 10
	s.client.cfg.ParallelMempoolScan = 2

	txIn, err := s.client.getInstantSendLocks(testInstantSendCycleBlockHeight + 1)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 0)
	c.Assert(getBlockCalls, Equals, 1)
}

func (s *DashSuite) TestInstantSendRejectsFutureCycleHeight(c *C) {
	const txid = "b4c78aac6d5003f969d78c74920b0a47cc92d852ddc7a11d28141a71dafbe632"
	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{
		instantSendUSDThreshold: 10,
		minFeeRateSatPerVByte:   0,
		maxMempoolAge:           0,
	})
	defer cleanup()
	s.client.currentBlockHeight.Store(testInstantSendCycleBlockHeight - 1)

	txIn, err := s.client.getInstantSendLocks(testInstantSendCycleBlockHeight - 1)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 0)
	c.Assert(txIn.Count, Equals, "0")

	added, err := s.client.temporalStorage.TrackObservedTx(txid, testInstantSendCycleBlockHeight-1)
	c.Assert(err, IsNil)
	c.Assert(added, Equals, true)
}

func (s *DashSuite) TestInstantSendRejectsStaleCycleHeight(c *C) {
	const txid = "b4c78aac6d5003f969d78c74920b0a47cc92d852ddc7a11d28141a71dafbe632"
	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{
		instantSendUSDThreshold: 10,
		minFeeRateSatPerVByte:   0,
		maxMempoolAge:           0,
	})
	defer cleanup()
	s.client.currentBlockHeight.Store(testInstantSendCycleBlockHeight + 2)

	txIn, err := s.client.getInstantSendLocks(testInstantSendCycleBlockHeight + 2)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 0)
	c.Assert(txIn.Count, Equals, "0")

	added, err := s.client.temporalStorage.TrackObservedTx(txid, testInstantSendCycleBlockHeight+2)
	c.Assert(err, IsNil)
	c.Assert(added, Equals, true)
}

// TestInstantSendTracksObservedTx confirms TrackObservedTx prevents duplicate observations.
func (s *DashSuite) TestInstantSendTracksObservedTx(c *C) {
	const txid = "b4c78aac6d5003f969d78c74920b0a47cc92d852ddc7a11d28141a71dafbe632"
	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{
		instantSendUSDThreshold: 10,
		minFeeRateSatPerVByte:   0,
		maxMempoolAge:           0,
	})
	defer cleanup()

	txIn, err := s.client.getInstantSendLocks(126)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 1)
	c.Assert(txIn.TxArray[0].Tx, Equals, txid)

	// TrackObservedTx inside getInstantSendLocks should make a subsequent call return false.
	exist, err := s.client.temporalStorage.TrackObservedTx(txid, 126)
	c.Assert(err, IsNil)
	c.Assert(exist, Equals, false)
}

// TestInstantSendUsesFallbackPriceWhenPoolMgrUnavailable verifies mocknet/testnet can
// price DASH for IS threshold checks even when pool data is unavailable.
func (s *DashSuite) TestInstantSendUsesFallbackPriceWhenPoolMgrUnavailable(c *C) {
	const txid = "b4c78aac6d5003f969d78c74920b0a47cc92d852ddc7a11d28141a71dafbe632"
	cleanup := s.setupInstantSendTest(c, instantSendTestSetup{
		instantSendUSDThreshold: 3, // allow under 50 USD/DASH fallback
		minFeeRateSatPerVByte:   0,
		maxMempoolAge:           0,
	})
	defer cleanup()

	origPoolMgr := s.client.poolMgr
	s.client.poolMgr = nil
	defer func() { s.client.poolMgr = origPoolMgr }()

	txIn, err := s.client.getInstantSendLocks(126)
	c.Assert(err, IsNil)
	if common.CurrentChainNetwork != common.MockNet && common.CurrentChainNetwork != common.TestNet {
		// On mainnet/stagenet we require pool pricing for USD thresholds.
		c.Assert(txIn.TxArray, HasLen, 0)
		c.Assert(txIn.Count, Equals, "0")
		return
	}

	c.Assert(txIn.TxArray, HasLen, 1)
	c.Assert(txIn.Count, Equals, "1")
	c.Assert(txIn.TxArray[0].Tx, Equals, txid)
}

func (s *DashSuite) TestIgnoreTx(c *C) {
	var currentHeight int64 = 100

	// tx with LockTime later than current height, so should be ignored
	tx := btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 0.12345678,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:       "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
					Type:      "nulldata",
				},
			},
		},
		LockTime: uint32(currentHeight) + 1,
	}
	ignored, _ := s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// tx with LockTime equal to current height, so should not be ignored
	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 0.12345678,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:       "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
					Type:      "nulldata",
				},
			},
		},
		LockTime: uint32(currentHeight),
	}
	ignored, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)

	// valid tx that will NOT be ignored
	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 0.12345678,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:       "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
					Type:      "nulldata",
				},
			},
		},
	}
	ignored, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)

	// invalid tx missing Vout
	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []btcjson.Vout{},
	}
	ignored, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// invalid tx missing vout[0].Value == no coins
	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 0,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	ignored, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// invalid tx missing vin[0].Txid means coinbase
	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "",
				Vout: 0,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	ignored, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// invalid tx missing vin
	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{},
		Vout: []btcjson.Vout{
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	ignored, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// invalid tx > 10 vout with coins we only expect 10 max
	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	ignored, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// valid tx == 2 vout with coins, 1 to vault, 1 with change back to user
	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	ignored, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)
	// memo at first output should not ignore
	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []btcjson.Vout{
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
		},
	}
	ignored, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)

	// memo in the middle , should not ignore
	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
					},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
		},
	}
	ignored, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)
}

func (s *DashSuite) TestGetGas(c *C) {
	// vin[0] returns value 0.05020000
	tx := btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "5da79b6f016521a92b6ed45803f99950649efdeb495fd27e3e7d309ac611336c",
				Vout: 0,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 0.01234567,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"XuhjXrjKBJumufDkPFP9heunnMrgXoHoqx"},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm: "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
				},
			},
		},
	}
	gas, err := s.client.getGas(&tx)
	c.Assert(err, IsNil)
	c.Assert(gas.Equals(common.Gas{common.NewCoin(common.DASHAsset, cosmos.NewUint(3785433))}), Equals, true)

	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "5da79b6f016521a92b6ed45803f99950649efdeb495fd27e3e7d309ac611336c",
				Vout: 0,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 0.00195384,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				Value: 0.00496556,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm: "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
				},
			},
		},
	}
	gas, err = s.client.getGas(&tx)
	c.Assert(err, IsNil)
	c.Assert(gas.Equals(common.Gas{common.NewCoin(common.DASHAsset, cosmos.NewUint(4328060))}), Equals, true)
}

func (s *DashSuite) TestGetChain(c *C) {
	chain := s.client.GetChain()
	c.Assert(chain, Equals, common.DASHChain)
}

func (s *DashSuite) TestGetHeight(c *C) {
	height, err := s.client.GetHeight()
	c.Assert(err, IsNil)
	c.Assert(height, Equals, int64(1906205))
}

func (s *DashSuite) TestOnObservedTxIn(c *C) {
	pkey := ttypes.GetRandomPubKey()
	txIn := types.TxIn{
		Count: "1",
		Chain: common.DASHChain,
		TxArray: []*types.TxInItem{
			{
				BlockHeight: 1,
				Tx:          "31f8699ce9028e9cd37f8a6d58a79e614a96e3fdd0f58be5fc36d2d95484716f",
				Sender:      "bc1q2gjc0rnhy4nrxvuklk6ptwkcs9kcr59mcl2q9j",
				To:          "bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
				Coins: common.Coins{
					common.NewCoin(common.DASHAsset, cosmos.NewUint(123456789)),
				},
				Memo:                "MEMO",
				ObservedVaultPubKey: pkey,
			},
		},
	}
	blockMeta := utxo.NewBlockMeta("000000001ab8a8484eb89f04b87d90eb88e2cbb2829e84eb36b966dcb28af90b", 1, "00000000ffa57c95f4f226f751114e9b24fdf8dbe2dbc02a860da9320bebd63e")
	c.Assert(s.client.temporalStorage.SaveBlockMeta(blockMeta.Height, blockMeta), IsNil)
	s.client.OnObservedTxIn(*txIn.TxArray[0], 1)
	blockMeta, err := s.client.temporalStorage.GetBlockMeta(1)
	c.Assert(err, IsNil)
	c.Assert(blockMeta, NotNil)

	txIn = types.TxIn{
		Count: "1",
		Chain: common.DASHChain,
		TxArray: []*types.TxInItem{
			{
				BlockHeight: 2,
				Tx:          "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Sender:      "bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
				To:          "bc1q2gjc0rnhy4nrxvuklk6ptwkcs9kcr59mcl2q9j",
				Coins: common.Coins{
					common.NewCoin(common.DASHAsset, cosmos.NewUint(123456)),
				},
				Memo:                "MEMO",
				ObservedVaultPubKey: pkey,
			},
		},
	}
	blockMeta = utxo.NewBlockMeta("000000001ab8a8484eb89f04b87d90eb88e2cbb2829e84eb36b966dcb28af90b", 2, "00000000ffa57c95f4f226f751114e9b24fdf8dbe2dbc02a860da9320bebd63e")
	c.Assert(s.client.temporalStorage.SaveBlockMeta(blockMeta.Height, blockMeta), IsNil)
	s.client.OnObservedTxIn(*txIn.TxArray[0], 2)
	blockMeta, err = s.client.temporalStorage.GetBlockMeta(2)
	c.Assert(err, IsNil)
	c.Assert(blockMeta, NotNil)

	txIn = types.TxIn{
		Count: "2",
		Chain: common.DASHChain,
		TxArray: []*types.TxInItem{
			{
				BlockHeight: 3,
				Tx:          "44ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Sender:      "bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
				To:          "bc1q2gjc0rnhy4nrxvuklk6ptwkcs9kcr59mcl2q9j",
				Coins: common.Coins{
					common.NewCoin(common.DASHAsset, cosmos.NewUint(12345678)),
				},
				Memo:                "MEMO",
				ObservedVaultPubKey: pkey,
			},
			{
				BlockHeight: 3,
				Tx:          "54ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Sender:      "bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
				To:          "bc1q2gjc0rnhy4nrxvuklk6ptwkcs9kcr59mcl2q9j",
				Coins: common.Coins{
					common.NewCoin(common.DASHAsset, cosmos.NewUint(123456)),
				},
				Memo:                "MEMO",
				ObservedVaultPubKey: pkey,
			},
		},
	}
	blockMeta = utxo.NewBlockMeta("000000001ab8a8484eb89f04b87d90eb88e2cbb2829e84eb36b966dcb28af90b", 3, "00000000ffa57c95f4f226f751114e9b24fdf8dbe2dbc02a860da9320bebd63e")
	c.Assert(s.client.temporalStorage.SaveBlockMeta(blockMeta.Height, blockMeta), IsNil)
	for _, item := range txIn.TxArray {
		s.client.OnObservedTxIn(*item, 3)
	}

	blockMeta, err = s.client.temporalStorage.GetBlockMeta(3)
	c.Assert(err, IsNil)
	c.Assert(blockMeta, NotNil)
}

func (s *DashSuite) TestGetOutput(c *C) {
	var vaultPubKey common.PubKey
	var err error
	if common.CurrentChainNetwork == common.MainNet {
		vaultPubKey, err = common.NewPubKey("mayapub1addwnpepqw0anseu8gqs52equc5phn980d78p2c8q7t2pwl92eg4lflr92hmu9xl2za") // from PubKeys-Mainnet.json
	} else {
		vaultPubKey, err = common.NewPubKey("tmayapub1addwnpepqflvfv08t6qt95lmttd6wpf3ss8wx63e9vf6fvyuj2yy6nnyna5769e5dlr") // from PubKeys.json
	}
	c.Assert(err, IsNil, Commentf(vaultPubKey.String()))
	vaultAddress, err := vaultPubKey.GetAddress(s.client.GetChain())
	c.Assert(err, IsNil)
	vaultAddressString := vaultAddress.String()

	tx := btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "5b0876dcc027d2f0c671fc250460ee388df39697c3ff082007b6ddd9cb9a7513",
				Vout: 1,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 0.00195384,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{vaultAddressString},
				},
			},
			{
				Value: 1.49655603,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835"},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	out, err := s.client.getOutput(vaultAddressString, &tx, false)
	c.Assert(err, IsNil, Commentf(vaultAddressString))
	c.Assert(out.ScriptPubKey.Addresses[0], Equals, "tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835")
	c.Assert(out.Value, Equals, 1.49655603)

	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "5b0876dcc027d2f0c671fc250460ee388df39697c3ff082007b6ddd9cb9a7513",
				Vout: 1,
			},
		},
		Vout: []btcjson.Vout{
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
			{
				Value: 0.00195384,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{vaultAddressString},
				},
			},
			{
				Value: 1.49655603,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835"},
				},
			},
		},
	}
	out, err = s.client.getOutput(vaultAddressString, &tx, false)
	c.Assert(err, IsNil)
	c.Assert(out.ScriptPubKey.Addresses[0], Equals, "tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835")
	c.Assert(out.Value, Equals, 1.49655603)

	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "5b0876dcc027d2f0c671fc250460ee388df39697c3ff082007b6ddd9cb9a7513",
				Vout: 1,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 0.00195384,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{vaultAddressString},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
			{
				Value: 1.49655603,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835"},
				},
			},
		},
	}
	out, err = s.client.getOutput(vaultAddressString, &tx, false)
	c.Assert(err, IsNil)
	c.Assert(out.ScriptPubKey.Addresses[0], Equals, "tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835")
	c.Assert(out.Value, Equals, 1.49655603)

	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "5b0876dcc027d2f0c671fc250460ee388df39697c3ff082007b6ddd9cb9a7513",
				Vout: 1,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 1.49655603,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835"},
				},
			},
			{
				Value: 0.00195384,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{vaultAddressString},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	out, err = s.client.getOutput(vaultAddressString, &tx, false)
	c.Assert(err, IsNil)
	c.Assert(out.ScriptPubKey.Addresses[0], Equals, "tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835")
	c.Assert(out.Value, Equals, 1.49655603)

	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "5b0876dcc027d2f0c671fc250460ee388df39697c3ff082007b6ddd9cb9a7513",
				Vout: 1,
			},
		},
		Vout: []btcjson.Vout{
			{
				Value: 1.49655603,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{vaultAddressString},
				},
			},
			{
				Value: 0.00195384,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{vaultAddressString},
				},
			},
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	out, err = s.client.getOutput(vaultAddressString, &tx, true)
	c.Assert(err, IsNil)
	c.Assert(out.ScriptPubKey.Addresses[0], Equals, vaultAddressString)
	c.Assert(out.Value, Equals, 1.49655603)

	tx = btcjson.TxRawResult{
		Vin: []btcjson.Vin{
			{
				Txid: "5b0876dcc027d2f0c671fc250460ee388df39697c3ff082007b6ddd9cb9a7513",
				Vout: 1,
			},
		},
		Vout: []btcjson.Vout{
			{
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
			{
				Value: 0.00195384,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				Value: 1.49655603,
				ScriptPubKey: btcjson.ScriptPubKeyResult{
					Addresses: []string{vaultAddressString},
				},
			},
		},
	}
	out, err = s.client.getOutput("tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835", &tx, false)
	c.Assert(err, IsNil, Commentf(vaultAddressString))
	c.Assert(out.ScriptPubKey.Addresses[0], Equals, vaultAddressString)
	c.Assert(out.Value, Equals, 1.49655603)
}

// TestGetISLocksChunking verifies that getISLocks splits large txid lists into
// ≤100-txid batches, reassembling the results in input order. dashd rejects
// calls with >100 txids (-8: "Up to 100 txids only"), which previously
// deadlocked the Dash goroutine when the mempool exceeded 100 entries.
func (s *DashSuite) TestGetISLocksChunking(c *C) {
	const totalTxids = 250
	txids := make([]string, totalTxids)
	for i := range txids {
		txids[i] = fmt.Sprintf("%064x", i)
	}

	var callCount int
	var callSizes []int
	rpcCleanup := s.useDashRPCServer(c, func(method string, params []json.RawMessage) any {
		if method != "getislocks" {
			c.Fatalf("unexpected method: %s", method)
		}
		var ids []string
		c.Assert(json.Unmarshal(params[0], &ids), IsNil)
		c.Assert(len(ids) <= getISLocksMaxBatchSize, Equals, true,
			Commentf("batch %d has %d txids, exceeds limit %d", callCount, len(ids), getISLocksMaxBatchSize))
		callCount++
		callSizes = append(callSizes, len(ids))
		results := make([]string, len(ids))
		for i := range results {
			results[i] = "None"
		}
		return results
	})
	defer rpcCleanup()

	locks, err := s.client.getISLocks(txids)
	c.Assert(err, IsNil)
	c.Assert(len(locks), Equals, totalTxids)
	for i, l := range locks {
		c.Assert(l, IsNil, Commentf("lock %d should be nil", i))
	}
	// 250 txids / 100 per batch = 3 calls (100 + 100 + 50).
	c.Assert(callCount, Equals, 3)
	c.Assert(callSizes, DeepEquals, []int{100, 100, 50})
}
