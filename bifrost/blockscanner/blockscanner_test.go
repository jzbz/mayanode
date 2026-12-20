package blockscanner

import (
	_ "embed"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cosmos/cosmos-sdk/crypto/hd"
	ckeys "github.com/cosmos/cosmos-sdk/crypto/keyring"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain"
)

func TestPackage(t *testing.T) { TestingT(t) }

var m *metrics.Metrics

type BlockScannerTestSuite struct {
	m      *metrics.Metrics
	bridge mayaclient.MayachainBridge
	cfg    config.BifrostClientConfiguration
	keys   *mayaclient.Keys
}

var _ = Suite(&BlockScannerTestSuite{})

type reporterDispatchCall struct {
	chain  common.Chain
	height int64
}

type recordingReporterDispatcher struct {
	calls     []reporterDispatchCall
	onProcess func(common.Chain, int64)
}

func (d *recordingReporterDispatcher) Process(chain common.Chain, height int64) {
	d.calls = append(d.calls, reporterDispatchCall{chain: chain, height: height})
	if d.onProcess != nil {
		d.onProcess(chain, height)
	}
}

type failingScanPositionStorage struct {
	ScannerStorage
	err error
}

func (s *failingScanPositionStorage) SetScanPos(int64) error {
	return s.err
}

var (
	testMetricsOnce sync.Once
	testMetricsErr  error
)

// setupTestMetrics creates the package metrics once: they register with the
// global prometheus registry, so every suite must share one instance.
func setupTestMetrics(c *C) {
	testMetricsOnce.Do(func() {
		m, testMetricsErr = metrics.NewMetrics(config.BifrostMetricsConfiguration{
			Enabled:      false,
			ListenPort:   9090,
			ReadTimeout:  time.Second,
			WriteTimeout: time.Second,
			Chains:       common.Chains{common.BNBChain},
		})
	})
	c.Assert(testMetricsErr, IsNil)
	c.Assert(m, NotNil)
}

func (s *BlockScannerTestSuite) SetUpSuite(c *C) {
	var err error
	setupTestMetrics(c)
	mayachain.SetupConfigForTest()
	cfg := config.BifrostClientConfiguration{
		ChainID:         "mayachain",
		ChainHost:       "localhost",
		SignerName:      "bob",
		SignerPasswd:    "password",
		ChainHomeFolder: ".",
	}
	kb := ckeys.NewInMemory()
	_, _, err = kb.NewMnemonic(cfg.SignerName, ckeys.English, cmd.BASEChainHDPath, cfg.SignerPasswd, hd.Secp256k1)
	c.Assert(err, IsNil)

	s.cfg = cfg
	s.keys = mayaclient.NewKeysWithKeybase(kb, cfg.SignerName, cfg.SignerPasswd)
	s.bridge, err = mayaclient.NewMayachainBridge(s.cfg, s.m, s.keys)
	c.Assert(err, IsNil)
}

func (s *BlockScannerTestSuite) TearDownSuite(c *C) {
}

func (s *BlockScannerTestSuite) TestNewBlockScanner(c *C) {
	mss := NewMockScannerStorage()
	cbs, err := NewBlockScanner(config.BifrostBlockScannerConfiguration{
		RPCHost:          "",
		StartBlockHeight: 1, // avoids querying thorchain for block height
	}, mss, nil, nil, DummyFetcher{})
	c.Check(cbs, IsNil)
	c.Check(err, NotNil)
	cbs, err = NewBlockScanner(config.BifrostBlockScannerConfiguration{
		RPCHost:          "localhost",
		StartBlockHeight: 1, // avoids querying thorchain for block height
	}, mss, nil, nil, DummyFetcher{})
	c.Check(cbs, IsNil)
	c.Check(err, NotNil)
	cbs, err = NewBlockScanner(config.BifrostBlockScannerConfiguration{
		RPCHost:          "localhost",
		StartBlockHeight: 1, // avoids querying thorchain for block height
	}, mss, m, s.bridge, DummyFetcher{})
	c.Check(cbs, NotNil)
	c.Check(err, IsNil)
}

func (s *BlockScannerTestSuite) TestDispatchReporterOnlyNearChainTip(c *C) {
	dispatcher := &recordingReporterDispatcher{}
	scanner := &BlockScanner{
		cfg: config.BifrostBlockScannerConfiguration{
			ChainID:                      common.ETHChain,
			ObservationFlexibilityBlocks: 10,
		},
		exInfoDispatcher: dispatcher,
	}

	scanner.dispatchReporter(89, 100)
	scanner.dispatchReporter(90, 100)
	scanner.dispatchReporter(100, 100)

	c.Assert(dispatcher.calls, DeepEquals, []reporterDispatchCall{
		{chain: common.ETHChain, height: 90},
		{chain: common.ETHChain, height: 100},
	})
}

func (s *BlockScannerTestSuite) TestReporterDispatchRequiresDurableScanPosition(c *C) {
	storage := NewMockScannerStorage()
	var persistedAtDispatch int64
	var persistErr error
	dispatcher := &recordingReporterDispatcher{
		onProcess: func(common.Chain, int64) {
			persistedAtDispatch, persistErr = storage.GetScanPos()
		},
	}
	scanner := &BlockScanner{
		cfg: config.BifrostBlockScannerConfiguration{
			ChainID:                      common.ETHChain,
			ObservationFlexibilityBlocks: 10,
		},
		scannerStorage:   storage,
		exInfoDispatcher: dispatcher,
	}

	err := scanner.persistScanPositionAndDispatchReporter(100, 100)
	c.Assert(err, IsNil)
	c.Assert(persistErr, IsNil)
	c.Check(persistedAtDispatch, Equals, int64(100))
	c.Check(dispatcher.calls, DeepEquals, []reporterDispatchCall{
		{chain: common.ETHChain, height: 100},
	})
}

func (s *BlockScannerTestSuite) TestReporterDispatchSkippedOnScanPositionFailure(c *C) {
	expectedErr := errors.New("forced scan position failure")
	dispatcher := &recordingReporterDispatcher{}
	scanner := &BlockScanner{
		cfg: config.BifrostBlockScannerConfiguration{
			ChainID:                      common.ETHChain,
			ObservationFlexibilityBlocks: 10,
		},
		scannerStorage: &failingScanPositionStorage{
			ScannerStorage: NewMockScannerStorage(),
			err:            expectedErr,
		},
		exInfoDispatcher: dispatcher,
	}

	err := scanner.persistScanPositionAndDispatchReporter(100, 100)
	c.Check(err, Equals, expectedErr)
	c.Check(dispatcher.calls, HasLen, 0)
}

//go:embed test-data/block_result.json
var blockResult string

//go:embed test-data/block_bad_result.json
var blockBadResult string

//go:embed test-data/last_block_result.json
var lastBlockResult string

func (s *BlockScannerTestSuite) TestBlockScanner(c *C) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.RequestURI, mayaclient.MimirEndpoint):
			buf, err := os.ReadFile("../../test/fixtures/endpoints/mimir/mimir.json")
			c.Assert(err, IsNil)
			_, err = w.Write(buf)
			c.Assert(err, IsNil)
		case strings.HasPrefix(r.RequestURI, "/block"): // trying to get block
			if _, err := w.Write([]byte(blockResult)); err != nil {
				c.Error(err)
			}
		}
	})
	mss := NewMockScannerStorage()
	server := httptest.NewServer(h)
	defer server.Close()
	originalBlockTime := constants.MayachainBlockTime
	defer func() { constants.MayachainBlockTime = originalBlockTime }()
	constants.MayachainBlockTime = 1 * time.Second
	bridge, err := mayaclient.NewMayachainBridge(config.BifrostClientConfiguration{
		ChainID:         "mayachain",
		ChainHost:       server.Listener.Addr().String(),
		ChainRPC:        server.Listener.Addr().String(),
		SignerName:      "bob",
		SignerPasswd:    "password",
		ChainHomeFolder: ".",
	}, s.m, s.keys)
	c.Assert(err, IsNil)

	cbs, err := NewBlockScanner(config.BifrostBlockScannerConfiguration{
		RPCHost:                    server.URL,
		StartBlockHeight:           1, // avoids querying thorchain for block height
		BlockScanProcessors:        1,
		HTTPRequestTimeout:         time.Second,
		HTTPRequestReadTimeout:     time.Second * 30,
		HTTPRequestWriteTimeout:    time.Second * 30,
		MaxHTTPRequestRetry:        3,
		BlockHeightDiscoverBackoff: time.Second,
		BlockRetryInterval:         time.Second,
		ChainID:                    common.BNBChain,
	}, mss, m, bridge, DummyFetcher{})
	c.Check(cbs, NotNil)
	c.Check(err, IsNil)
	var counter int
	go func() {
		for item := range cbs.GetMessages() {
			_ = item
			counter++
		}
	}()
	globalChan := make(chan types.TxIn)
	cbs.Start(globalChan, nil)
	time.Sleep(100 * time.Millisecond)
	cbs.Stop()
}

func (s *BlockScannerTestSuite) TestBadBlock(c *C) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.Logf("================>:%s", r.RequestURI)
		switch {
		case strings.HasPrefix(r.RequestURI, mayaclient.MimirEndpoint):
			buf, err := os.ReadFile("../../test/fixtures/endpoints/mimir/mimir.json")
			c.Assert(err, IsNil)
			_, err = w.Write(buf)
			c.Assert(err, IsNil)
		case strings.HasPrefix(r.RequestURI, "/block"): // trying to get block
			if _, err := w.Write([]byte(blockBadResult)); err != nil {
				c.Error(err)
			}
		}
	})
	mss := NewMockScannerStorage()
	server := httptest.NewTLSServer(h)
	defer server.Close()
	bridge, err := mayaclient.NewMayachainBridge(config.BifrostClientConfiguration{
		ChainID:         "mayachain",
		ChainHost:       server.Listener.Addr().String(),
		ChainRPC:        server.Listener.Addr().String(),
		SignerName:      "bob",
		SignerPasswd:    "password",
		ChainHomeFolder: ".",
	}, s.m, s.keys)
	c.Assert(err, IsNil)
	cbs, err := NewBlockScanner(config.BifrostBlockScannerConfiguration{
		RPCHost:                    server.URL,
		StartBlockHeight:           1, // avoids querying thorchain for block height
		BlockScanProcessors:        1,
		HTTPRequestTimeout:         time.Second,
		HTTPRequestReadTimeout:     time.Second * 30,
		HTTPRequestWriteTimeout:    time.Second * 30,
		MaxHTTPRequestRetry:        3,
		BlockHeightDiscoverBackoff: time.Second,
		BlockRetryInterval:         time.Second,
		ChainID:                    common.BNBChain,
	}, mss, m, bridge, DummyFetcher{})
	c.Check(cbs, NotNil)
	c.Check(err, IsNil)
	cbs.Start(make(chan types.TxIn), nil)
	time.Sleep(100 * time.Millisecond)
	cbs.Stop()
}

func (s *BlockScannerTestSuite) TestBadConnection(c *C) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.RequestURI, mayaclient.MimirEndpoint) {
			buf, err := os.ReadFile("../../test/fixtures/endpoints/mimir/mimir.json")
			c.Assert(err, IsNil)
			_, err = w.Write(buf)
			c.Assert(err, IsNil)
		}
	})
	mss := NewMockScannerStorage()
	server := httptest.NewServer(h)
	defer server.Close()
	bridge, err := mayaclient.NewMayachainBridge(config.BifrostClientConfiguration{
		ChainID:         "mayachain",
		ChainHost:       server.Listener.Addr().String(),
		ChainRPC:        server.Listener.Addr().String(),
		SignerName:      "bob",
		SignerPasswd:    "password",
		ChainHomeFolder: ".",
	}, s.m, s.keys)
	c.Assert(err, IsNil)

	cbs, err := NewBlockScanner(config.BifrostBlockScannerConfiguration{
		RPCHost:                    "localhost:23450",
		StartBlockHeight:           1, // avoids querying thorchain for block height
		BlockScanProcessors:        1,
		HTTPRequestTimeout:         time.Second,
		HTTPRequestReadTimeout:     time.Second,
		HTTPRequestWriteTimeout:    time.Second,
		MaxHTTPRequestRetry:        3,
		BlockHeightDiscoverBackoff: time.Second,
		BlockRetryInterval:         time.Second,
		ChainID:                    common.BNBChain,
	}, mss, m, bridge, DummyFetcher{})
	c.Check(cbs, NotNil)
	c.Check(err, IsNil)
	cbs.Start(make(chan types.TxIn), nil)
	time.Sleep(100 * time.Millisecond)
	cbs.Stop()
}

func (s *BlockScannerTestSuite) TestIsChainPaused(c *C) {
	mimirMap := map[string]int{
		"HaltBNBChain":         0,
		"SolvencyHaltBNBChain": 0,
		"HaltChainGlobal":      0,
		"NodePauseChainGlobal": 0,
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.Logf("================>:%s", r.RequestURI)
		switch {
		case strings.HasPrefix(r.RequestURI, mayaclient.LastBlockEndpoint):
			if _, err := w.Write([]byte(lastBlockResult)); err != nil {
				c.Error(err)
			}
		case strings.HasPrefix(r.RequestURI, mayaclient.MimirEndpoint):
			parts := strings.Split(r.RequestURI, "/key/")
			mimirKey := parts[1]

			mimirValue := 0
			if val, found := mimirMap[mimirKey]; found {
				mimirValue = val
			}

			if _, err := w.Write([]byte(strconv.Itoa(mimirValue))); err != nil {
				c.Error(err)
			}
		}
	})

	// setup scanner
	mss := NewMockScannerStorage()
	server := httptest.NewServer(h)
	defer server.Close()
	bridge, err := mayaclient.NewMayachainBridge(config.BifrostClientConfiguration{
		ChainID:         "mayachain",
		ChainHost:       server.Listener.Addr().String(),
		ChainRPC:        server.Listener.Addr().String(),
		SignerName:      "bob",
		SignerPasswd:    "password",
		ChainHomeFolder: ".",
	}, s.m, s.keys)
	c.Assert(err, IsNil)

	cbs, err := NewBlockScanner(config.BifrostBlockScannerConfiguration{
		RPCHost:                    server.URL,
		StartBlockHeight:           1, // avoids querying thorchain for block height
		BlockScanProcessors:        1,
		HTTPRequestTimeout:         time.Second,
		HTTPRequestReadTimeout:     time.Second * 30,
		HTTPRequestWriteTimeout:    time.Second * 30,
		MaxHTTPRequestRetry:        3,
		BlockHeightDiscoverBackoff: time.Second,
		BlockRetryInterval:         time.Second,
		ChainID:                    common.BNBChain,
	}, mss, m, bridge, DummyFetcher{})
	c.Check(cbs, NotNil)
	c.Check(err, IsNil)

	originalBlockTime := constants.MayachainBlockTime
	defer func() { constants.MayachainBlockTime = originalBlockTime }()
	constants.MayachainBlockTime = 1 * time.Second

	// Should not be paused
	isHalted := cbs.isChainPaused()
	c.Assert(isHalted, Equals, false)

	// Setting Halt<chain>Chain should pause
	mimirMap["HaltBNBChain"] = 2
	// Wait for one block's time so as to replace the cache with an updated query.
	time.Sleep(constants.MayachainBlockTime)
	isHalted = cbs.isChainPaused()
	c.Assert(isHalted, Equals, true)
	mimirMap["HaltBNBChain"] = 0

	// Setting SolvencyHalt<chain>Chain should pause
	mimirMap["SolvencyHaltBNBChain"] = 2
	// Wait for one block's time so as to replace the cache with an updated query.
	time.Sleep(constants.MayachainBlockTime)
	isHalted = cbs.isChainPaused()
	c.Assert(isHalted, Equals, true)
	mimirMap["SolvencyHaltBNBChain"] = 0

	// Setting HaltChainGlobal should pause
	mimirMap["HaltChainGlobal"] = 2
	// Wait for one block's time so as to replace the cache with an updated query.
	time.Sleep(constants.MayachainBlockTime)
	isHalted = cbs.isChainPaused()
	c.Assert(isHalted, Equals, true)
	mimirMap["HaltChainGlobal"] = 0

	// Setting NodePauseChainGlobal should pause
	mimirMap["NodePauseChainGlobal"] = 4 // node pause only halts for an hour, so pause height needs to be larger than thor height
	// Wait for one block's time so as to replace the cache with an updated query.
	time.Sleep(constants.MayachainBlockTime)
	isHalted = cbs.isChainPaused()
	c.Assert(isHalted, Equals, true)
}

// TestNetworkFeeCheckBlocks: the stale network fee is compared (and rebroadcast)
// about once per hour, not once per day.
func (s *BlockScannerTestSuite) TestNetworkFeeCheckBlocks(c *C) {
	c.Check(networkFeeCheckBlocks(common.BTCChain.ApproximateBlockMilliseconds()), Equals, int64(6))
	c.Check(networkFeeCheckBlocks(common.ETHChain.ApproximateBlockMilliseconds()), Equals, int64(300))
	c.Check(networkFeeCheckBlocks(450), Equals, int64(8000))
	c.Check(networkFeeCheckBlocks(7), Equals, int64(514286)) // rounds up
}
