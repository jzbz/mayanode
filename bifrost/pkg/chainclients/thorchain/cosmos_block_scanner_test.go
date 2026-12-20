package thorchain

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"

	// tcTypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/thorchain/thorchain"
	mayachaintypes "gitlab.com/mayachain/mayanode/x/mayachain/types"

	abcitypes "github.com/cometbft/cometbft/abci/types"
	cometbfttypes "github.com/cometbft/cometbft/rpc/core/types"
	cmttypes "github.com/cometbft/cometbft/types"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	cKeys "github.com/cosmos/cosmos-sdk/crypto/keyring"
	ctypes "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/hashicorp/go-retryablehttp"

	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/kuji/wasm"
	"gitlab.com/mayachain/mayanode/config"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
)

// -------------------------------------------------------------------------------------
// Mock FeeTx
// -------------------------------------------------------------------------------------

type MockFeeTx struct {
	fee ctypes.Coins
	gas uint64
}

type emptyCometBFTRPC struct{}

func (m *emptyCometBFTRPC) Block(_ context.Context, height *int64) (*cometbfttypes.ResultBlock, error) {
	return &cometbfttypes.ResultBlock{
		Block: &cmttypes.Block{
			Header: cmttypes.Header{Height: *height},
		},
	}, nil
}

func (m *emptyCometBFTRPC) BlockResults(_ context.Context, height *int64) (*cometbfttypes.ResultBlockResults, error) {
	return &cometbfttypes.ResultBlockResults{Height: *height}, nil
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

func (b *recordingNetworkFeeBridge) GetMimir(string) (int64, error) {
	return FeeUpdatePeriodBlocks, nil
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
		ChainID:         "thorchain",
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

// TC has a fixed fee
// func (s *BlockScannerTestSuite) TestCalculateAverageGasFees(c *C) {
// 	cfg := config.BifrostBlockScannerConfiguration{ChainID: common.THORChain}
// 	blockScanner := CosmosBlockScanner{cfg: cfg}
//
// 	blockScanner.updateGasCache(&MockFeeTx{
// 		gas: GasLimit / 2,
// 		fee: ctypes.Coins{ctypes.NewCoin("rune", ctypes.NewInt(1000000))},
// 	})
// 	c.Check(len(blockScanner.feeCache), Equals, 1)
// 	c.Check(blockScanner.averageFee().Uint64(), Equals, uint64(2000000), Commentf("expected %s, got %d", blockScanner.averageFee().String(), 2000000))
//
// 	blockScanner.updateGasCache(&MockFeeTx{
// 		gas: GasLimit / 2,
// 		fee: ctypes.Coins{ctypes.NewCoin("rune", ctypes.NewInt(1000000))},
// 	})
// 	c.Check(len(blockScanner.feeCache), Equals, 2)
// 	c.Check(blockScanner.averageFee().Uint64(), Equals, uint64(2000000), Commentf("expected %s, got %d", blockScanner.averageFee().String(), 2000000))
//
// 	// two blocks at half fee should average to 75% of last
// 	blockScanner.updateGasCache(&MockFeeTx{
// 		gas: GasLimit,
// 		fee: ctypes.Coins{ctypes.NewCoin("rune", ctypes.NewInt(1000000))},
// 	})
// 	blockScanner.updateGasCache(&MockFeeTx{
// 		gas: GasLimit,
// 		fee: ctypes.Coins{ctypes.NewCoin("rune", ctypes.NewInt(1000000))},
// 	})
// 	c.Check(len(blockScanner.feeCache), Equals, 4)
// 	c.Check(blockScanner.averageFee().Uint64(), Equals, uint64(1500000), Commentf("expected %s, got %d", blockScanner.averageFee().String(), 1500000))
//
// 	// skip transactions with multiple coins
// 	blockScanner.updateGasCache(&MockFeeTx{
// 		gas: GasLimit,
// 		fee: ctypes.Coins{
// 			ctypes.NewCoin("rune", ctypes.NewInt(1000000)),
// 			ctypes.NewCoin("deletethis", ctypes.NewInt(1000000)),
// 		},
// 	})
// 	c.Check(len(blockScanner.feeCache), Equals, 4)
// 	c.Check(blockScanner.averageFee().Uint64(), Equals, uint64(1500000), Commentf("expected %s, got %d", blockScanner.averageFee().String(), 15000))
//
// 	// skip transactions with zero fee
// 	blockScanner.updateGasCache(&MockFeeTx{
// 		gas: GasLimit,
// 		fee: ctypes.Coins{
// 			ctypes.NewCoin("rune", ctypes.NewInt(0)),
// 		},
// 	})
// 	c.Check(len(blockScanner.feeCache), Equals, 4)
// 	c.Check(blockScanner.averageFee().Uint64(), Equals, uint64(1500000), Commentf("expected %s, got %d", blockScanner.averageFee().String(), 15000))
//
// 	// ensure we only cache the transaction limit number of blocks
// 	for i := 0; i < GasCacheTransactions; i++ {
// 		blockScanner.updateGasCache(&MockFeeTx{
// 			gas: GasLimit,
// 			fee: ctypes.Coins{
// 				ctypes.NewCoin("rune", ctypes.NewInt(1000000)),
// 			},
// 		})
// 	}
// 	c.Check(len(blockScanner.feeCache), Equals, GasCacheTransactions)
// 	c.Check(blockScanner.averageFee().Uint64(), Equals, uint64(1000000), Commentf("expected %s, got %d", blockScanner.averageFee().String(), 15000))
// }

func (s *BlockScannerTestSuite) TestFetchTxsSuppressesNetworkFeeDuringCatchUp(c *C) {
	var feeRequests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		feeRequests.Add(1)
		_, _ = w.Write([]byte(`{"native_tx_fee_rune":"7000"}`))
	}))
	defer server.Close()

	httpClient := retryablehttp.NewClient()
	httpClient.Logger = nil
	bridge := &recordingNetworkFeeBridge{}
	blockScanner := CosmosBlockScanner{
		cfg: config.BifrostBlockScannerConfiguration{
			ChainID:                      common.THORChain,
			ChainAPI:                     strings.TrimPrefix(server.URL, "http://"),
			ObservationFlexibilityBlocks: 10,
		},
		cdc:        codec.NewProtoCodec(codectypes.NewInterfaceRegistry()),
		rpc:        &emptyCometBFTRPC{},
		httpClient: httpClient,
		bridge:     bridge,
		logger:     log.Logger.With().Str("module", "blockscanner").Str("chain", common.THORChain.String()).Logger(),
	}
	blockScanner.setLastFee(ctypes.NewUint(5_000))

	txIn, err := blockScanner.FetchTxs(20, 1_000)
	c.Assert(err, IsNil)
	c.Check(txIn.Chain, Equals, common.THORChain)
	c.Check(txIn.Count, Equals, "0")
	c.Check(feeRequests.Load(), Equals, int64(0))
	c.Check(bridge.reports, HasLen, 0)
	c.Check(blockScanner.getLastFee().Uint64(), Equals, uint64(5_000))

	txIn, err = blockScanner.FetchTxs(30, 30)
	c.Assert(err, IsNil)
	c.Check(txIn.Chain, Equals, common.THORChain)
	c.Check(txIn.Count, Equals, "0")
	c.Check(feeRequests.Load(), Equals, int64(1))
	c.Assert(bridge.reports, HasLen, 1)
	c.Check(bridge.reports[0], DeepEquals, networkFeeReport{
		height:          30,
		chain:           common.THORChain,
		transactionSize: 1,
		transactionRate: 7_000,
	})
	c.Check(blockScanner.getLastFee().Uint64(), Equals, uint64(7_000))
}

func (s *BlockScannerTestSuite) TestGetBlock(c *C) {
	cfg := config.BifrostBlockScannerConfiguration{ChainID: common.THORChain}

	blockScanner := CosmosBlockScanner{
		cfg: cfg,
		rpc: &mockCometBFTRPC{},
	}

	block, err := blockScanner.GetBlock(1)

	c.Assert(err, IsNil)
	c.Assert(len(block.Data.Txs), Equals, 3)
	c.Assert(block.Header.Height, Equals, int64(162))
}

func (s *BlockScannerTestSuite) TestProcessTxs(c *C) {
	cfg := config.BifrostBlockScannerConfiguration{ChainID: common.THORChain}

	registry := s.bridge.GetContext().InterfaceRegistry
	registry.RegisterImplementations((*ctypes.Msg)(nil), &mayachaintypes.MsgSend{})
	registry.RegisterImplementations((*ctypes.Msg)(nil), &banktypes.MsgSend{})
	registry.RegisterImplementations((*ctypes.Msg)(nil), &wasm.MsgExecuteContract{})

	cdc := codec.NewProtoCodec(registry)

	blockScanner := CosmosBlockScanner{
		cfg:    cfg,
		rpc:    &mockCometBFTRPC{},
		cdc:    cdc,
		logger: log.Logger.With().Str("module", "blockscanner").Str("chain", common.THORChain.String()).Logger(),
	}

	block, err := blockScanner.GetBlock(3)
	c.Assert(err, IsNil)

	txInItems, err := blockScanner.processTxs(3, block.Data.Txs)
	c.Assert(err, IsNil)
	c.Assert(len(txInItems), Equals, 2)
	// c.Assert(len(txInItems), Equals, 2) // TODO: change when MsgExecuteContract is implemented

	// /types.MsgSend
	c.Assert(txInItems[0].Sender, Equals, "tthor13wrmhnh2qe98rjse30pl7u6jxszjjwl4f6yycr")
	c.Assert(txInItems[0].To, Equals, "tthor1f6z8lvkkj4u0f4g0cz6akzhydn6d9yv64t7ss7")

	// /cosmos.bank.v1beta1.MsgSend
	c.Assert(txInItems[1].To, Equals, "tthor1f6z8lvkkj4u0f4g0cz6akzhydn6d9yv64t7ss7")
	c.Assert(txInItems[1].Sender, Equals, "tthor13wrmhnh2qe98rjse30pl7u6jxszjjwl4f6yycr")
}

func (s *BlockScannerTestSuite) TestNilRPCResponses(c *C) {
	cfg := config.BifrostBlockScannerConfiguration{ChainID: common.THORChain}
	registry := s.bridge.GetContext().InterfaceRegistry
	registry.RegisterImplementations((*ctypes.Msg)(nil), &mayachaintypes.MsgSend{})
	registry.RegisterImplementations((*ctypes.Msg)(nil), &banktypes.MsgSend{})
	cdc := codec.NewProtoCodec(registry)

	rpc := &faultyCometBFTRPC{}
	blockScanner := CosmosBlockScanner{
		cfg:    cfg,
		rpc:    rpc,
		cdc:    cdc,
		logger: log.Logger.With().Str("module", "blockscanner").Str("chain", common.THORChain.String()).Logger(),
	}

	// nil block response / nil block
	for _, resp := range []*cometbfttypes.ResultBlock{nil, {}} {
		rpc.block = func() (*cometbfttypes.ResultBlock, error) { return resp, nil }
		_, err := blockScanner.GetHeight()
		c.Assert(err, NotNil)
		block, err := blockScanner.GetBlock(3)
		c.Assert(err, NotNil)
		c.Assert(block, IsNil)
		_, err = blockScanner.FetchTxs(3, 3)
		c.Assert(err, NotNil)
	}
	rpc.block = nil

	block, err := blockScanner.GetBlock(3)
	c.Assert(err, IsNil)

	// nil block results
	rpc.results = func() (*cometbfttypes.ResultBlockResults, error) { return nil, nil }
	_, err = blockScanner.processTxs(3, block.Data.Txs)
	c.Assert(err, NotNil)

	// missing or nil tx results are skipped instead of panicking
	for _, txsResults := range [][]*abcitypes.ExecTxResult{nil, {nil, nil, nil}} {
		rpc.results = func() (*cometbfttypes.ResultBlockResults, error) {
			return &cometbfttypes.ResultBlockResults{Height: 3, TxsResults: txsResults}, nil
		}
		var txInItems []*types.TxInItem
		txInItems, err = blockScanner.processTxs(3, block.Data.Txs)
		c.Assert(err, IsNil)
		c.Assert(txInItems, HasLen, 0)
	}
}
