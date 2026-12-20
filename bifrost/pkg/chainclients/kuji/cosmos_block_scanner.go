package kuji

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	rpcclient "github.com/cometbft/cometbft/rpc/client/http"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/grpc/tmservice"
	"github.com/cosmos/cosmos-sdk/codec"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	"github.com/cosmos/cosmos-sdk/x/auth/tx"

	ctypes "github.com/cosmos/cosmos-sdk/types"
	btypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/tendermint/tendermint/crypto/tmhash"
	tmtypes "github.com/tendermint/tendermint/proto/tendermint/types"
	"google.golang.org/grpc"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/kuji/wasm"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
)

const (
	// GasUpdatePeriodBlocks is the block interval at which we report gas fee changes.
	GasUpdatePeriodBlocks = 10

	// GasPriceFactor is a multiplier applied to the gas amount before dividing by the gas
	// limit to determine the gas price, and later used as a divisor on the final fee -
	// this avoid the integer division going to zero, and can be thought of as the
	// reciprocal of the gas price precision.
	GasPriceFactor = uint64(1e9)

	// GasPriceResolution is the resolution at which the gas price will be rounded up to.
	GasPriceResolution = uint64(100000) // ukuji per gas unit

	// GasLimit is the default gas limit we will use for all outbound transactions.
	GasLimit = 200000

	// GasCacheTransactions is the number of transactions over which we compute an average
	// (mean) gas price to use for outbound transactions. Note that only transactions
	// using the chain fee asset will be considered.
	GasCacheTransactions = 100
)

var (
	_                     ctypes.Msg = &wasm.MsgExecuteContract{}
	ErrInvalidScanStorage            = errors.New("scan storage is empty or nil")
	ErrInvalidMetrics                = errors.New("metrics is empty or nil")
	ErrEmptyTx                       = errors.New("empty tx")
)

// KujiBlockScanner is to scan the blocks
type KujiBlockScanner struct {
	cfg       config.BifrostBlockScannerConfiguration
	logger    zerolog.Logger
	db        blockscanner.ScannerStorage
	cdc       *codec.ProtoCodec
	txConfig  client.TxConfig
	txService *rpcclient.HTTP
	tmService tmservice.ServiceClient
	grpc      *grpc.ClientConn
	bridge    mayaclient.MayachainBridge

	// feeCache contains a rolling window of suggested gas fees which are computed as the
	// gas price paid in each observed transaction multiplied by the default GasLimit.
	// Fees are stored at 100x the values on the observed chain due to compensate for the
	// difference in base chain decimals (thorchain:1e8, kuji:1e6).
	feeCacheMu sync.RWMutex
	feeCache   []ctypes.Uint
	lastFee    atomic.Pointer[ctypes.Uint]
}

// NewKujiBlockScanner create a new instance of BlockScan
func NewKujiBlockScanner(cfg config.BifrostBlockScannerConfiguration,
	scanStorage blockscanner.ScannerStorage,
	bridge mayaclient.MayachainBridge,
	m *metrics.Metrics,
) (*KujiBlockScanner, error) {
	if scanStorage == nil {
		return nil, errors.New("scanStorage is nil")
	}
	if m == nil {
		return nil, errors.New("metrics is nil")
	}

	logger := log.Logger.With().Str("module", "blockscanner").Str("chain", cfg.ChainID.String()).Logger()

	// Bifrost only supports an "RPCHost" in its configuration.
	// We also need to access GRPC for Cosmos chains

	// Registry for decoding txs
	registry := bridge.GetContext().InterfaceRegistry

	// CHANGEME: if you need to be able to process messages containing non-standard messages
	// e.g. those not shipped with CosmosSDK by default, they need to be defined in the "proto" directory
	// And registered to the codec manually here.
	// In this case, we are saying a MsgExecuteContract can be decoded as a ctypes.Msg,
	// which is necessary when using the TxDecoder to decode the transaction bytes from Tendermint.
	registry.RegisterImplementations((*ctypes.Msg)(nil), &wasm.MsgExecuteContract{})

	btypes.RegisterInterfaces(registry)
	cdc := codec.NewProtoCodec(registry)

	grpcConn, err := getGRPCConn(cfg.CosmosGRPCHost, cfg.CosmosGRPCTLS)
	if err != nil {
		logger.Fatal().Err(err).Msg("fail to create grpc connection")
	}

	// Registry for encoding txs
	marshaler := codec.NewProtoCodec(registry)
	txConfig := tx.NewTxConfig(marshaler, []signingtypes.SignMode{signingtypes.SignMode_SIGN_MODE_DIRECT})
	tmService := tmservice.NewServiceClient(grpcConn)
	rpcClient, err := rpcclient.New(cfg.RPCHost, "/websocket")
	if err != nil {
		logger.Fatal().Err(err).Msg("fail to create tendemrint rpcclient")
	}

	scanner := &KujiBlockScanner{
		cfg:       cfg,
		logger:    logger,
		db:        scanStorage,
		cdc:       cdc,
		txConfig:  txConfig,
		txService: rpcClient,
		tmService: tmService,
		feeCache:  make([]ctypes.Uint, 0),
		grpc:      grpcConn,
		bridge:    bridge,
	}
	scanner.setLastFee(ctypes.NewUint(0))
	return scanner, nil
}

// GetHeight returns the height from the latest block minus 1
// NOTE: we must lag by one block due to a race condition fetching the block results
// Since the GetLatestBlockRequests tells what transactions will be in the block at T+1
func (c *KujiBlockScanner) GetHeight() (int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*10)
	defer cancel()
	resultHeight, err := c.tmService.GetLatestBlock(
		ctx,
		&tmservice.GetLatestBlockRequest{})
	if err != nil {
		return 0, err
	}
	if resultHeight == nil || resultHeight.Block == nil {
		return 0, fmt.Errorf("nil latest block response from RPC")
	}

	return resultHeight.Block.Header.Height - 1, nil
}

// GetNetworkFee returns current chain network fee according to Bifrost.
func (c *KujiBlockScanner) GetNetworkFee() (transactionSize, transactionFeeRate uint64) {
	return 1, c.getLastFee().Uint64()
}

// FetchMemPool returns nothing since we are only concerned about finalized transactions in Cosmos
func (c *KujiBlockScanner) FetchMemPool(height int64) (types.TxIn, error) {
	return types.TxIn{}, nil
}

// GetBlock returns a Tendermint block as a reference to a ResultBlock for a
// given height. As noted above, this is not necessarily the final state of transactions
// and must be checked again for success by getting the BlockResults in FetchTxs
func (c *KujiBlockScanner) GetBlock(height int64) (*tmtypes.Block, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*10)
	defer cancel()

	resultBlock, err := c.tmService.GetBlockByHeight(
		ctx,
		&tmservice.GetBlockByHeightRequest{Height: height})
	if err != nil {
		c.logger.Error().Int64("height", height).Msgf("failed to get block: %v", err)
		return nil, fmt.Errorf("failed to get block: %w", err)
	}
	if resultBlock == nil || resultBlock.Block == nil {
		c.logger.Error().Int64("height", height).Msg("received nil block from RPC")
		return nil, fmt.Errorf("received nil block from RPC for height %d", height)
	}

	return resultBlock.Block, nil
}

func (c *KujiBlockScanner) updateGasCache(tx ctypes.FeeTx) {
	fees := tx.GetFee()

	// only consider transactions that have a single fee
	if len(fees) != 1 {
		return
	}

	// only consider transactions with fee paid in uatom
	coin, err := fromKujiToMayachain(fees[0])
	if err != nil || !coin.Asset.Equals(c.cfg.ChainID.GetGasAsset()) {
		return
	}

	// sanity check to ensure fee is non-zero
	err = coin.Valid()
	if err != nil {
		c.logger.Err(err).Interface("fees", fees).Msg("transaction with zero fee")
		return
	}

	if tx.GetGas() == 0 {
		c.logger.Err(err).Interface("tx", tx).Msg("transaction with zero gas")
		return
	}

	// TODO: This conversion could be broken into a separate function for additional testing.
	// add the fee to our cache
	amount := coin.Amount.Mul(ctypes.NewUint(GasPriceFactor)) // multiply to handle price < 1
	price := amount.Quo(ctypes.NewUint(tx.GetGas()))          // divide by gas to get the price
	fee := price.Mul(ctypes.NewUint(GasLimit))                // tx fee for default gas limit
	fee = fee.Quo(ctypes.NewUint(GasPriceFactor))             // unroll the multiple
	c.feeCacheMu.Lock()

	// gas rate from MAYAChain decimals to gas rate units
	fee = c.cfg.ChainID.MayachainToNativeGas(fee)
	if fee.IsZero() {
		fee = cosmos.OneUint()
	}

	c.feeCache = append(c.feeCache, fee)

	// truncate gas prices older than our max cached transactions
	if len(c.feeCache) > GasCacheTransactions {
		c.feeCache = c.feeCache[(len(c.feeCache) - GasCacheTransactions):]
	}
	c.feeCacheMu.Unlock()
}

func (c *KujiBlockScanner) averageFee() ctypes.Uint {
	return c.averageFeeFromCache(c.snapshotFeeCache())
}

func (c *KujiBlockScanner) averageFeeFromCache(cache []ctypes.Uint) ctypes.Uint {
	// avoid divide by zero
	if len(cache) == 0 {
		return ctypes.NewUint(0)
	}

	c.logger.Debug().Str("fees", fmt.Sprintf("%v", cache)).Msg("averageFee")
	// compute mean
	sum := ctypes.NewUint(0)
	for _, val := range cache {
		sum = sum.Add(val)
	}
	mean := sum.QuoUint64(uint64(len(cache)))

	// round the price up to avoid fee noise
	resolution := ctypes.NewUint(GasPriceResolution)
	if mean.LTE(resolution) {
		return resolution
	}
	mean = mean.Sub(ctypes.NewUint(1))
	mean = mean.Quo(resolution)
	mean = mean.Add(ctypes.NewUint(1))
	mean = mean.Mul(resolution)
	c.logger.Debug().Uint64("mean", mean.Uint64()).Msg("averageFee")
	return mean
}

func (c *KujiBlockScanner) updateGasFees(height int64) error {
	cache := c.snapshotFeeCache()
	// post the gas fee over every cache period when we have a full gas cache
	if height%GasUpdatePeriodBlocks == 0 && len(cache) == GasCacheTransactions {
		gasFee := c.averageFeeFromCache(cache)

		// sanity check the fee is not zero
		if gasFee.IsZero() {
			return errors.New("suggested gas fee was zero")
		}

		// skip fee if less than 1 resolution away from the last
		lastFee := c.getLastFee()
		feeDelta := ctypes.MaxUint(lastFee, gasFee).Sub(ctypes.MinUint(lastFee, gasFee))
		if feeDelta.LTE(ctypes.NewUint(GasPriceResolution)) {
			return nil
		}

		// NOTE: We post the fee to the network as the transaction rate (in gas rate units),
		// and set the transaction size 1 to ensure the MaxGas in the generated TxOut
		// contains the correct fee. We previously could not pass the proper size and rate
		// without a deeper change to Thornode, as the rate on Cosmos chains can be less
		// than 1.
		feeTx, err := c.bridge.PostNetworkFee(height, c.cfg.ChainID, 1, gasFee.Uint64())
		if err != nil {
			return err
		}
		c.setLastFee(gasFee)
		c.logger.Info().
			Str("tx", feeTx.String()).
			Uint64("fee", gasFee.Uint64()).
			Int64("height", height).
			Msg("sent network fee to MAYAChain")
	}

	return nil
}

func (c *KujiBlockScanner) snapshotFeeCache() []ctypes.Uint {
	c.feeCacheMu.RLock()
	defer c.feeCacheMu.RUnlock()
	if len(c.feeCache) == 0 {
		return nil
	}
	snapshot := make([]ctypes.Uint, len(c.feeCache))
	copy(snapshot, c.feeCache)
	return snapshot
}

func (c *KujiBlockScanner) getLastFee() ctypes.Uint {
	feePtr := c.lastFee.Load()
	if feePtr == nil {
		return ctypes.NewUint(0)
	}
	return ctypes.NewUintFromBigInt(new(big.Int).Set(feePtr.BigInt()))
}

func (c *KujiBlockScanner) setLastFee(fee ctypes.Uint) {
	feeCopy := ctypes.NewUintFromBigInt(new(big.Int).Set(fee.BigInt()))
	c.lastFee.Store(&feeCopy)
}

func (c *KujiBlockScanner) processTxs(height int64, rawTxs [][]byte) ([]*types.TxInItem, error) {
	// Proto types for Cosmos chains that we are transacting with may not be included in this repo.
	// Therefore, it is necessary to include them in the "proto" directory and register them in
	// the cdc (codec) that is passed below. Registry occurs in the NewKujiBlockScanner function.
	decoder := tx.DefaultTxDecoder(c.cdc)

	// Fetch the block results so that we can ensure the transaction was successful before processing a TxInItem
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*10)
	defer cancel()
	blockResults, err := c.txService.BlockResults(ctx, &height)
	if err != nil {
		return []*types.TxInItem{}, fmt.Errorf("unable to get BlockResults: %w", err)
	}
	if blockResults == nil {
		return []*types.TxInItem{}, fmt.Errorf("nil BlockResults response from RPC for height %d", height)
	}

	var txIn []*types.TxInItem
	for i, rawTx := range rawTxs {
		hash := hex.EncodeToString(tmhash.Sum(rawTx))
		tx, err := decoder(rawTx)
		if err != nil {
			if strings.Contains(err.Error(), "unable to resolve type URL") {
				// One of the transaction message contains an unknown type. Although the
				// transaction may contain a valid MsgSend, we support transactions containing
				// only MsgSend and MsgExecuteContract. If the transaction contains MsgSend or
				// MsgExecuteContract log the error for debugging.
				c.logger.Debug().Str("tx", string(rawTx)).Err(err).Msg("unable to decode msg")
				if strings.Contains(err.Error(), "MsgSend") { // || strings.Contains(err.Error(), "MsgExecuteContract") { // TODO: When we support MsgExecuteContract, remove this check
					c.logger.Error().Str("tx", string(rawTx)).Err(err).Msg("unable to decode msg")
				}
			}
			continue
		}

		feeTx, _ := tx.(ctypes.FeeTx)
		fees := feeTx.GetFee()
		mem, _ := tx.(ctypes.TxWithMemo)
		memo := mem.GetMemo()
		c.updateGasCache(feeTx)

		for _, msg := range tx.GetMsgs() {
			if msg, isMsgSend := msg.(*btypes.MsgSend); isMsgSend {
				// Transaction contains a relevant MsgSend, check if the transaction was successful...
				if i >= len(blockResults.TxsResults) || blockResults.TxsResults[i] == nil || blockResults.TxsResults[i].Code != 0 {
					c.logger.Warn().Str("txhash", hash).Int64("height", height).Msg("inbound tx result missing or failed, ignoring...")
					continue
				}

				// Convert kuji coins to mayachain coins (taking into account asset decimal precision)
				coins := common.Coins{}
				for _, coin := range msg.Amount {
					cCoin, err := fromKujiToMayachain(coin)
					if err != nil {
						c.logger.Debug().Err(err).Interface("coins", c).Msg("unable to convert coin, not whitelisted. skipping...")
						continue
					}
					coins = append(coins, cCoin)
				}

				// Ignore the tx when no coins exist
				if coins.IsEmpty() {
					continue
				}

				// Convert kuji gas to mayachain coins (taking into account gas asset decimal precision)
				gasFees := common.Gas{}
				for _, fee := range fees {
					cCoin, err := fromKujiToMayachain(fee)
					if err != nil {
						c.logger.Debug().Err(err).Interface("fees", fees).Msg("unable to convert coin, not whitelisted. skipping...")
						continue
					}
					gasFees = append(gasFees, cCoin)
				}
				// BASEChain only supports gas paid in KUJI, if gas is paid in another asset
				// then fake gas as `0.000001 KUJI`, the fee is not used but cannot be empty
				if gasFees.IsEmpty() {
					gasFees = append(gasFees, common.NewCoin(c.cfg.ChainID.GetGasAsset(), cosmos.NewUint(1)))
				}
				txIn = append(txIn, &types.TxInItem{
					Tx:          hash,
					BlockHeight: height,
					Memo:        memo,
					Sender:      msg.FromAddress,
					To:          msg.ToAddress,
					Coins:       coins,
					Gas:         gasFees,
				})

				// If there are more than one TxIn item per transaction hash,
				// thornode will fail to process any after the first.
				// Therefore, limit to 1 MsgSend per transaction.
				break
			}
		}

	}

	return txIn, nil
}

func (c *KujiBlockScanner) FetchTxs(height, chainHeight int64) (types.TxIn, error) {
	block, err := c.GetBlock(height)
	if err != nil {
		return types.TxIn{}, err
	}
	// the block scanner should never receive a nil block
	if block == nil {
		return types.TxIn{}, fmt.Errorf("received nil block for height %d", height)
	}

	txs, err := c.processTxs(height, block.Data.Txs)
	if err != nil {
		return types.TxIn{}, err
	}

	txIn := types.TxIn{
		Count:    strconv.Itoa(len(txs)),
		Chain:    c.cfg.ChainID,
		TxArray:  txs,
		Filtered: false,
		MemPool:  false,
	}

	// skip reporting network fee if block more than flexibility blocks from tip
	if chainHeight-height > c.cfg.ObservationFlexibilityBlocks {
		return txIn, nil
	}

	err = c.updateGasFees(height)
	if err != nil {
		c.logger.Err(err).Int64("height", height).Msg("unable to update network fee")
	}

	return txIn, nil
}
