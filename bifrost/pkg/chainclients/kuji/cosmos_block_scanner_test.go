package kuji

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"

	rpcclient "github.com/cometbft/cometbft/rpc/client/http"
	"github.com/cosmos/cosmos-sdk/client/grpc/tmservice"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	cKeys "github.com/cosmos/cosmos-sdk/crypto/keyring"
	ctypes "github.com/cosmos/cosmos-sdk/types"
	btypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	"github.com/rs/zerolog/log"
	tmtypes "github.com/tendermint/tendermint/proto/tendermint/types"
	"google.golang.org/grpc"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/kuji/wasm"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/cmd"
)

// -------------------------------------------------------------------------------------
// Mock FeeTx
// -------------------------------------------------------------------------------------

type MockFeeTx struct {
	fee ctypes.Coins
	gas uint64
}

type emptyTmServiceClient struct {
	tmservice.ServiceClient
}

func (m *emptyTmServiceClient) GetBlockByHeight(_ context.Context, in *tmservice.GetBlockByHeightRequest, _ ...grpc.CallOption) (*tmservice.GetBlockByHeightResponse, error) {
	return &tmservice.GetBlockByHeightResponse{
		Block: &tmtypes.Block{
			Header: tmtypes.Header{Height: in.Height},
		},
	}, nil
}

type networkFeeReport struct {
	height          int64
	chain           common.Chain
	transactionSize uint64
	transactionRate uint64
}

type recordingNetworkFeeBridge struct {
	mayaclient.MayachainBridge
	reports []networkFeeReport
}

func (b *recordingNetworkFeeBridge) PostNetworkFee(height int64, chain common.Chain, transactionSize, transactionRate uint64) (common.TxID, error) {
	b.reports = append(b.reports, networkFeeReport{
		height:          height,
		chain:           chain,
		transactionSize: transactionSize,
		transactionRate: transactionRate,
	})
	return common.BlankTxID, nil
}

func (m *MockFeeTx) GetMsgs() []ctypes.Msg {
	return nil
}

func (m *MockFeeTx) ValidateBasic() error {
	return nil
}

func (m *MockFeeTx) GetGas() uint64 {
	return m.gas
}

func (m *MockFeeTx) GetFee() ctypes.Coins {
	return m.fee
}

func (m *MockFeeTx) FeePayer() ctypes.AccAddress {
	return nil
}

func (m *MockFeeTx) FeeGranter() ctypes.AccAddress {
	return nil
}

// -------------------------------------------------------------------------------------
// Tests
// -------------------------------------------------------------------------------------

type BlockScannerTestSuite struct {
	m      *metrics.Metrics
	bridge mayaclient.MayachainBridge
	keys   *mayaclient.Keys
}

var _ = Suite(&BlockScannerTestSuite{})

func (s *BlockScannerTestSuite) SetUpSuite(c *C) {
	s.m = GetMetricForTest(c)
	c.Assert(s.m, NotNil)
	cfg := config.BifrostClientConfiguration{
		ChainID:         "mayachain",
		ChainHost:       "localhost",
		SignerName:      "bob",
		SignerPasswd:    "password",
		ChainHomeFolder: "",
	}

	kb := cKeys.NewInMemory()
	_, _, err := kb.NewMnemonic(cfg.SignerName, cKeys.English, cmd.BASEChainHDPath, cfg.SignerPasswd, hd.Secp256k1)
	c.Assert(err, IsNil)
	thorKeys := mayaclient.NewKeysWithKeybase(kb, cfg.SignerName, cfg.SignerPasswd)
	c.Assert(err, IsNil)
	s.bridge, err = mayaclient.NewMayachainBridge(cfg, s.m, thorKeys)
	c.Assert(err, IsNil)
	s.keys = thorKeys
}

func (s *BlockScannerTestSuite) TestCalculateAverageGasFees(c *C) {
	cfg := config.BifrostBlockScannerConfiguration{ChainID: common.KUJIChain}
	blockScanner := KujiBlockScanner{cfg: cfg}

	blockScanner.updateGasCache(&MockFeeTx{
		gas: GasLimit / 2,
		fee: ctypes.Coins{ctypes.NewCoin("ukuji", ctypes.NewInt(10_000_000))},
	})
	c.Check(len(blockScanner.feeCache), Equals, 1)
	c.Check(blockScanner.averageFee().String(), Equals, fmt.Sprintf("%d", uint64(20_000_000)))

	blockScanner.updateGasCache(&MockFeeTx{
		gas: GasLimit / 2,
		fee: ctypes.Coins{ctypes.NewCoin("ukuji", ctypes.NewInt(10_000_000))},
	})
	c.Check(len(blockScanner.feeCache), Equals, 2)
	c.Check(blockScanner.averageFee().String(), Equals, fmt.Sprintf("%d", uint64(20_000_000)))

	// two blocks at half fee should average to 75% of last
	blockScanner.updateGasCache(&MockFeeTx{
		gas: GasLimit,
		fee: ctypes.Coins{ctypes.NewCoin("ukuji", ctypes.NewInt(10_000_000))},
	})
	blockScanner.updateGasCache(&MockFeeTx{
		gas: GasLimit,
		fee: ctypes.Coins{ctypes.NewCoin("ukuji", ctypes.NewInt(10_000_000))},
	})
	c.Check(len(blockScanner.feeCache), Equals, 4)
	// mean is ~15m native gas units
	c.Check(blockScanner.averageFee().String(), Equals, fmt.Sprintf("%d", uint64(15_000_000)))

	// skip transactions with multiple coins
	blockScanner.updateGasCache(&MockFeeTx{
		gas: GasLimit,
		fee: ctypes.Coins{
			ctypes.NewCoin("ukuji", ctypes.NewInt(10_000_000)),
			ctypes.NewCoin("uusd", ctypes.NewInt(10_000_000)),
		},
	})
	c.Check(len(blockScanner.feeCache), Equals, 4)
	c.Check(blockScanner.averageFee().String(), Equals, fmt.Sprintf("%d", uint64(15_000_000)))

	// skip transactions with fees not in ukuji
	blockScanner.updateGasCache(&MockFeeTx{
		gas: GasLimit,
		fee: ctypes.Coins{
			ctypes.NewCoin("uusd", ctypes.NewInt(10_000_000)),
		},
	})
	c.Check(len(blockScanner.feeCache), Equals, 4)
	c.Check(blockScanner.averageFee().String(), Equals, fmt.Sprintf("%d", uint64(15_000_000)))

	// skip transactions with zero fee
	blockScanner.updateGasCache(&MockFeeTx{
		gas: GasLimit,
		fee: ctypes.Coins{
			ctypes.NewCoin("uusd", ctypes.NewInt(0)),
		},
	})
	c.Check(len(blockScanner.feeCache), Equals, 4)
	c.Check(blockScanner.averageFee().String(), Equals, fmt.Sprintf("%d", uint64(15_000_000)))

	// ensure we only cache the transaction limit number of blocks
	for i := 0; i < GasCacheTransactions; i++ {
		blockScanner.updateGasCache(&MockFeeTx{
			gas: GasLimit,
			fee: ctypes.Coins{
				ctypes.NewCoin("ukuji", ctypes.NewInt(10_000_000)),
			},
		})
	}
	c.Check(len(blockScanner.feeCache), Equals, GasCacheTransactions)
	// all cached entries will be ~10m native gas units
	c.Check(blockScanner.averageFee().String(), Equals, fmt.Sprintf("%d", uint64(10_000_000)))
}

func (s *BlockScannerTestSuite) TestFetchTxsSuppressesNetworkFeeDuringCatchUp(c *C) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"height":"1","txs_results":[]}}`, request.ID)
	}))
	defer server.Close()

	rpcClient, err := rpcclient.NewWithClient(server.URL, "/websocket", server.Client())
	c.Assert(err, IsNil)

	const (
		lastFee    = uint64(500_000)
		pendingFee = uint64(700_000)
	)
	feeCache := make([]ctypes.Uint, GasCacheTransactions)
	for i := range feeCache {
		feeCache[i] = ctypes.NewUint(pendingFee)
	}

	bridge := &recordingNetworkFeeBridge{}
	blockScanner := KujiBlockScanner{
		cfg: config.BifrostBlockScannerConfiguration{
			ChainID:                      common.KUJIChain,
			ObservationFlexibilityBlocks: 10,
		},
		tmService: &emptyTmServiceClient{},
		txService: rpcClient,
		cdc:       codec.NewProtoCodec(codectypes.NewInterfaceRegistry()),
		bridge:    bridge,
		feeCache:  feeCache,
		logger:    log.Logger.With().Str("module", "blockscanner").Str("chain", common.KUJIChain.String()).Logger(),
	}
	blockScanner.setLastFee(ctypes.NewUint(lastFee))

	txIn, err := blockScanner.FetchTxs(20, 1_000)
	c.Assert(err, IsNil)
	c.Check(txIn.Chain, Equals, common.KUJIChain)
	c.Check(txIn.Count, Equals, "0")
	c.Check(bridge.reports, HasLen, 0)
	c.Check(blockScanner.getLastFee().Uint64(), Equals, lastFee)

	txIn, err = blockScanner.FetchTxs(30, 30)
	c.Assert(err, IsNil)
	c.Check(txIn.Chain, Equals, common.KUJIChain)
	c.Check(txIn.Count, Equals, "0")
	c.Assert(bridge.reports, HasLen, 1)
	c.Check(bridge.reports[0], DeepEquals, networkFeeReport{
		height:          30,
		chain:           common.KUJIChain,
		transactionSize: 1,
		transactionRate: pendingFee,
	})
	c.Check(blockScanner.getLastFee().Uint64(), Equals, pendingFee)
}

func (s *BlockScannerTestSuite) TestGetBlock(c *C) {
	cfg := config.BifrostBlockScannerConfiguration{ChainID: common.KUJIChain}
	mockRPC := NewMockTmServiceClient()

	blockScanner := KujiBlockScanner{
		cfg:       cfg,
		tmService: mockRPC,
	}

	block, err := blockScanner.GetBlock(1)

	c.Assert(err, IsNil)
	c.Assert(len(block.Data.Txs), Equals, 2)
	c.Assert(block.Header.Height, Equals, int64(14211349))
}

func (s *BlockScannerTestSuite) TestProcessTxs(c *C) {
	cfg := config.BifrostBlockScannerConfiguration{ChainID: common.KUJIChain}
	mockTmServiceClient := NewMockTmServiceClient()

	registry := s.bridge.GetContext().InterfaceRegistry
	registry.RegisterImplementations((*ctypes.Msg)(nil), &wasm.MsgExecuteContract{})
	btypes.RegisterInterfaces(registry)
	cdc := codec.NewProtoCodec(registry)

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonFile, err := os.Open("./test-data/tx_results_by_height.json")
		if err != nil {
			c.Fatal("unable to load tx_results_by_height.json")
		}
		defer jsonFile.Close()

		res, _ := io.ReadAll(jsonFile)
		if _, err := w.Write(res); err != nil {
			c.Fatal("unable to write /block_result", err)
		}
	})
	server := httptest.NewServer(h)
	defer server.Close()

	rpcClient, err := rpcclient.NewWithClient(server.URL, "/websocket", server.Client())
	if err != nil {
		c.Fatal("fail to create tendermint rpcclient")
	}

	blockScanner := KujiBlockScanner{
		cfg:       cfg,
		tmService: mockTmServiceClient,
		txService: rpcClient,
		cdc:       cdc,
		logger:    log.Logger.With().Str("module", "blockscanner").Str("chain", common.KUJIChain.String()).Logger(),
	}

	block, err := blockScanner.GetBlock(1)
	c.Assert(err, IsNil)

	txInItems, err := blockScanner.processTxs(1, block.Data.Txs)
	c.Assert(err, IsNil)

	// proccessTxs should filter out everything besides the valid MsgSend
	c.Assert(len(txInItems), Equals, 1)
}

// nilBlockTmServiceClient returns empty block responses, as a buggy, pruned or
// malicious RPC node could.
type nilBlockTmServiceClient struct {
	tmservice.ServiceClient
	nilResponse bool
}

func (m *nilBlockTmServiceClient) GetLatestBlock(ctx context.Context, in *tmservice.GetLatestBlockRequest, opts ...grpc.CallOption) (*tmservice.GetLatestBlockResponse, error) {
	if m.nilResponse {
		return nil, nil
	}
	return &tmservice.GetLatestBlockResponse{}, nil
}

func (m *nilBlockTmServiceClient) GetBlockByHeight(ctx context.Context, in *tmservice.GetBlockByHeightRequest, opts ...grpc.CallOption) (*tmservice.GetBlockByHeightResponse, error) {
	if m.nilResponse {
		return nil, nil
	}
	return &tmservice.GetBlockByHeightResponse{}, nil
}

func (s *BlockScannerTestSuite) TestNilBlockResponses(c *C) {
	cfg := config.BifrostBlockScannerConfiguration{ChainID: common.KUJIChain}
	for _, nilResponse := range []bool{true, false} {
		blockScanner := KujiBlockScanner{
			cfg:       cfg,
			tmService: &nilBlockTmServiceClient{nilResponse: nilResponse},
			logger:    log.Logger.With().Str("module", "blockscanner").Str("chain", common.KUJIChain.String()).Logger(),
		}
		_, err := blockScanner.GetHeight()
		c.Assert(err, NotNil)
		block, err := blockScanner.GetBlock(1)
		c.Assert(err, NotNil)
		c.Assert(block, IsNil)
		_, err = blockScanner.FetchTxs(1, 1)
		c.Assert(err, NotNil)
	}
}

func (s *BlockScannerTestSuite) TestProcessTxsMissingTxResults(c *C) {
	cfg := config.BifrostBlockScannerConfiguration{ChainID: common.KUJIChain}
	registry := s.bridge.GetContext().InterfaceRegistry
	registry.RegisterImplementations((*ctypes.Msg)(nil), &wasm.MsgExecuteContract{})
	btypes.RegisterInterfaces(registry)
	cdc := codec.NewProtoCodec(registry)

	// the block holds a valid MsgSend, but its tx result is missing or null
	for _, txsResults := range []string{`[]`, `null`, `[null]`} {
		body := `{"jsonrpc":"2.0","id":0,"result":{"height":"15394346","txs_results":` + txsResults + `}}`
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := w.Write([]byte(body)); err != nil {
				c.Fatal("unable to write /block_result", err)
			}
		}))
		rpcClient, err := rpcclient.NewWithClient(server.URL, "/websocket", server.Client())
		c.Assert(err, IsNil)

		blockScanner := KujiBlockScanner{
			cfg:       cfg,
			tmService: NewMockTmServiceClient(),
			txService: rpcClient,
			cdc:       cdc,
			logger:    log.Logger.With().Str("module", "blockscanner").Str("chain", common.KUJIChain.String()).Logger(),
		}
		block, err := blockScanner.GetBlock(1)
		c.Assert(err, IsNil)

		txInItems, err := blockScanner.processTxs(1, block.Data.Txs)
		c.Assert(err, IsNil, Commentf("txs_results: %s", txsResults))
		c.Assert(txInItems, HasLen, 0, Commentf("txs_results: %s", txsResults))
		server.Close()
	}
}
