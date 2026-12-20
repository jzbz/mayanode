package evm

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync/atomic"

	_ "embed"

	"github.com/blang/semver"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	ecommon "github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	etypes "github.com/ethereum/go-ethereum/core/types"
	ethclient "github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm/types"
	evmtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/common/tokenlist"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/aggregators"
	memo "gitlab.com/mayachain/mayanode/x/mayachain/memo"
)

////////////////////////////////////////////////////////////////////////////////////////
// EVMScanner
////////////////////////////////////////////////////////////////////////////////////////

type EVMScanner struct {
	cfg                  config.BifrostBlockScannerConfiguration
	logger               zerolog.Logger
	db                   blockscanner.ScannerStorage
	m                    *metrics.Metrics
	errCounter           *prometheus.CounterVec
	gasPriceChanged      bool
	gasPrice             atomic.Pointer[big.Int]
	lastReportedGasPrice atomic.Uint64
	ethClient            *ethclient.Client
	ethRpc               *evm.EthRPC
	blockMetaAccessor    evm.BlockMetaAccessor
	globalErrataQueue    chan<- stypes.ErrataBlock
	bridge               mayaclient.MayachainBridge
	pubkeyMgr            pubkeymanager.PubKeyValidator
	eipSigner            etypes.Signer
	currentBlockHeight   atomic.Int64
	gasCache             []*big.Int
	whitelistTokens      []tokenlist.ERC20Token
	whitelistContracts   []common.Address
	signerCacheManager   *signercache.CacheManager
	tokenManager         *evm.TokenManager

	vaultABI *abi.ABI
	erc20ABI *abi.ABI
}

// NewEVMScanner create a new instance of EVMScanner.
func NewEVMScanner(cfg config.BifrostBlockScannerConfiguration,
	storage blockscanner.ScannerStorage,
	chainID *big.Int,
	ethClient *ethclient.Client,
	ethRpc *evm.EthRPC,
	bridge mayaclient.MayachainBridge,
	m *metrics.Metrics,
	pubkeyMgr pubkeymanager.PubKeyValidator,
	signerCacheManager *signercache.CacheManager,
) (*EVMScanner, error) {
	// check required arguments
	if storage == nil {
		return nil, errors.New("storage is nil")
	}
	if m == nil {
		return nil, errors.New("metrics manager is nil")
	}
	if ethClient == nil {
		return nil, errors.New("ETH RPC client is nil")
	}
	if pubkeyMgr == nil {
		return nil, errors.New("pubkey manager is nil")
	}

	// set storage prefixes
	prefixBlockMeta := fmt.Sprintf("%s-blockmeta-", strings.ToLower(cfg.ChainID.String()))
	prefixSignedMeta := fmt.Sprintf("%s-signedtx-", strings.ToLower(cfg.ChainID.String()))
	prefixTokenMeta := fmt.Sprintf("%s-tokenmeta-", strings.ToLower(cfg.ChainID.String()))

	// create block meta accessor
	blockMetaAccessor, err := evm.NewLevelDBBlockMetaAccessor(
		prefixBlockMeta, prefixSignedMeta, storage.GetInternalDb(),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create block meta accessor: %w", err)
	}

	// load ABIs
	vaultABI, erc20ABI, err := evm.GetContractABI(routerContractABI, erc20ContractABI)
	if err != nil {
		return nil, fmt.Errorf("failed to create contract abi: %w", err)
	}

	// load token list
	allTokens := tokenlist.GetEVMTokenList(cfg.ChainID, common.LatestVersion).Tokens
	var whitelistTokens []tokenlist.ERC20Token
	for _, addr := range cfg.WhitelistTokens {
		// find matching token in token list
		found := false
		for _, tok := range allTokens {
			if strings.EqualFold(addr, tok.Address) {
				whitelistTokens = append(whitelistTokens, tok)
				found = true
				break
			}
		}

		// all whitelisted tokens must be in the chain token list
		if !found {
			return nil, fmt.Errorf("whitelist token %s not found in token list", addr)
		}
	}

	// create token manager - storage is scoped to chain so assets should not collide
	tokenManager, err := evm.NewTokenManager(
		storage.GetInternalDb(),
		prefixTokenMeta,
		cfg.ChainID.GetGasAsset(),
		defaultDecimals,
		cfg.HTTPRequestTimeout,
		whitelistTokens,
		ethClient,
		routerContractABI,
		erc20ContractABI,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create token helper: %w", err)
	}

	// store the token metadata for the chain gas asset
	err = tokenManager.SaveTokenMeta(
		cfg.ChainID.GetGasAsset().Symbol.String(), evm.NativeTokenAddr, defaultDecimals,
	)
	if err != nil {
		return nil, err
	}

	// load whitelist contracts for the chain
	whitelistContracts := []common.Address{}
	for _, agg := range aggregators.DexAggregators(common.LatestVersion) {
		if agg.Chain.Equals(cfg.ChainID) {
			whitelistContracts = append(whitelistContracts, common.Address(agg.Address))
		}
	}

	scanner := &EVMScanner{
		cfg:                cfg,
		logger:             log.Logger.With().Stringer("chain", cfg.ChainID).Logger(),
		errCounter:         m.GetCounterVec(metrics.BlockScanError(cfg.ChainID)),
		ethRpc:             ethRpc,
		ethClient:          ethClient,
		db:                 storage,
		m:                  m,
		gasPriceChanged:    false,
		blockMetaAccessor:  blockMetaAccessor,
		bridge:             bridge,
		vaultABI:           vaultABI,
		erc20ABI:           erc20ABI,
		eipSigner:          newScannerSigner(cfg.ChainID, chainID),
		pubkeyMgr:          pubkeyMgr,
		gasCache:           make([]*big.Int, 0),
		whitelistTokens:    whitelistTokens,
		whitelistContracts: whitelistContracts,
		signerCacheManager: signerCacheManager,
		tokenManager:       tokenManager,
	}
	scanner.storeGasPrice(big.NewInt(0))
	return scanner, nil
}

// newScannerSigner returns the signer used to recover inbound senders. It must accept
// every transaction type the chain can include: Prague adds EIP-7702 set-code (type 4)
// transactions on top of London/Cancun types, and ARB additionally wraps the
// Arbitrum-specific system transaction types. A sender that cannot be recovered
// drops the whole transaction, so an outdated signer silently loses deposits.
func newScannerSigner(chain common.Chain, chainID *big.Int) etypes.Signer {
	signer := etypes.NewPragueSigner(chainID)
	if chain.Equals(common.ARBChain) {
		return etypes.NewArbitrumSigner(signer)
	}
	return signer
}

// --------------------------------- exported ---------------------------------

// GetGasPrice returns the current gas price.
func (e *EVMScanner) GetGasPrice() *big.Int {
	if e.cfg.FixedGasRate > 0 {
		return big.NewInt(e.cfg.FixedGasRate)
	}
	return e.loadGasPrice()
}

func (e *EVMScanner) loadGasPrice() *big.Int {
	pricePtr := e.gasPrice.Load()
	if pricePtr == nil {
		return big.NewInt(0)
	}
	return new(big.Int).Set(pricePtr)
}

func (e *EVMScanner) storeGasPrice(price *big.Int) {
	if price == nil {
		e.gasPrice.Store(nil)
		return
	}
	priceCopy := new(big.Int).Set(price)
	e.gasPrice.Store(priceCopy)
}

// GetHeight returns the current block height.
func (e *EVMScanner) GetHeight() (int64, error) {
	height, err := e.ethRpc.GetBlockHeight()
	if err != nil {
		return -1, err
	}
	return height, nil
}

// GetNetworkFee returns current chain network fee according to Bifrost.
func (e *EVMScanner) GetNetworkFee() (transactionSize, transactionFeeRate uint64) {
	return e.cfg.MaxGasLimit, e.lastReportedGasPrice.Load()
}

// GetNonce returns the nonce (including pending) for the given address.
func (e *EVMScanner) GetNonce(addr string) (uint64, error) {
	return e.ethRpc.GetNonce(addr)
}

// FetchMemPool returns all transactions in the mempool.
func (e *EVMScanner) FetchMemPool(_ int64) (stypes.TxIn, error) {
	return stypes.TxIn{}, nil
}

// GetTokens returns all token meta data.
func (e *EVMScanner) GetTokens() ([]*evmtypes.TokenMeta, error) {
	return e.tokenManager.GetTokens()
}

// FetchTxs extracts all relevant transactions from the block at the provided height.
func (e *EVMScanner) FetchTxs(height, chainHeight int64) (stypes.TxIn, error) {
	// log height every 100 blocks
	if height%100 == 0 {
		e.logger.Info().Int64("height", height).Msg("fetching txs for height")
	}

	// process all transactions in the block
	e.currentBlockHeight.Store(height)
	block, err := e.ethRpc.GetBlock(height)
	if err != nil {
		return stypes.TxIn{}, err
	}
	txIn, err := e.processBlock(block)
	if err != nil {
		e.logger.Error().Err(err).Int64("height", height).Msg("failed to search tx in block")
		return stypes.TxIn{}, fmt.Errorf("failed to process block: %d, err:%w", height, err)
	}

	// if reorgs are possible on this chain store block meta for handling
	if e.cfg.MaxReorgRescanBlocks > 0 {
		blockMeta := evmtypes.NewBlockMeta(block.Header(), txIn)
		if err = e.blockMetaAccessor.SaveBlockMeta(height, blockMeta); err != nil {
			e.logger.Err(err).Int64("height", height).Msg("fail to save block meta")
		}
		pruneHeight := height - e.cfg.MaxReorgRescanBlocks
		if pruneHeight > 0 {
			defer func() {
				if err = e.blockMetaAccessor.PruneBlockMeta(pruneHeight); err != nil {
					e.logger.Err(err).Int64("height", height).Msg("fail to prune block meta")
				}
			}()
		}
	}

	// skip reporting network fee if block more than flexibility blocks from tip
	if chainHeight-height > e.cfg.ObservationFlexibilityBlocks {
		return txIn, nil
	}

	// report network fee
	e.reportNetworkFee(height)

	return txIn, nil
}

// --------------------------------- extraction ---------------------------------

func (e *EVMScanner) processBlock(block *etypes.Block) (stypes.TxIn, error) {
	txIn := stypes.TxIn{
		Chain:           e.cfg.ChainID,
		TxArray:         nil,
		Filtered:        false,
		MemPool:         false,
		SentUnFinalised: false,
		Finalised:       false,
	}

	// process reorg if possible on this chain, empty blocks included: FetchTxs saves
	// the meta of every block, and once an empty block's meta is saved on top of a
	// replaced parent no later block detects that reorg
	var pending *evmtypes.PendingRescan
	if e.cfg.MaxReorgRescanBlocks > 0 {
		var reorgedTxIns []stypes.TxIn
		var err error
		reorgedTxIns, pending, err = e.processReorg(block.Header())
		if err != nil {
			e.logger.Error().Err(err).Msgf("fail to process reorg for block %d", block.NumberU64())
			return txIn, err
		}
		for _, item := range reorgedTxIns {
			txIn.TxArray = append(txIn.TxArray, item.TxArray...)
		}
	}

	// collect all relevant transactions from the block (skipping empty blocks) and
	// the receipt gas prices
	var receiptGasPrices []*big.Int
	if block.Transactions().Len() > 0 {
		txInBlock, gasPrices, err := e.getTxIn(block)
		if err != nil {
			return txIn, err
		}
		if len(txInBlock.TxArray) > 0 {
			txIn.TxArray = append(txIn.TxArray, txInBlock.TxArray...)
		}
		receiptGasPrices = gasPrices
	}

	// txIn now holds every pending rescan: this block delivers them
	if err := evm.MarkRescanDelivered(e.blockMetaAccessor, pending, block.Number().Int64()); err != nil {
		return txIn, err
	}

	// update the gas price only once the block was processed, so a retried block is
	// not sampled twice
	if block.Transactions().Len() > 0 {
		e.updateGasPrice(e.gasOracleInput(block, receiptGasPrices))
	}
	return txIn, nil
}

// gasOracleInput returns the per-tx prices that feed the gas price oracle for block.
// From EffectiveGasPriceVersion they are the receipt effective prices (nil and zero
// excluded); before it, tx.GasPrice() as older bifrosts report, so the network fee
// every node votes on stays identical during a rolling upgrade.
func (e *EVMScanner) gasOracleInput(block *etypes.Block, receiptGasPrices []*big.Int) []*big.Int {
	version, err := e.bridge.GetMayachainVersion()
	if err != nil {
		e.logger.Err(err).Uint64("block", block.NumberU64()).Msg("fail to get mayachain version, skipping gas price sample")
		return nil
	}
	if version.GTE(evm.EffectiveGasPriceVersion) {
		return evm.GasOraclePrices(receiptGasPrices)
	}
	prices := make([]*big.Int, 0, block.Transactions().Len())
	for _, tx := range block.Transactions() {
		if price := tx.GasPrice(); price != nil {
			prices = append(prices, new(big.Int).Set(price))
		}
	}
	return prices
}

func (e *EVMScanner) getTxInOptimized(method string, block *etypes.Block) (stypes.TxIn, []*big.Int, error) {
	// Use custom method name as it varies between implementation
	// It should be akin to: "fetch all transaction receipts within a block", e.g. getBlockReceipts
	// This has shown to be more efficient than getTransactionReceipt in a batch call
	txInbound := stypes.TxIn{
		Chain:    e.cfg.ChainID,
		Filtered: false,
		MemPool:  false,
	}

	var err error
	var receipts []*etypes.Receipt
	blockNumStr := hexutil.EncodeBig(block.Number())
	ctx, cancel := context.WithTimeout(context.Background(), e.cfg.HTTPRequestTimeout)
	defer cancel()

	err = e.ethClient.Client().CallContext(
		ctx,
		&receipts,
		method,
		blockNumStr,
	)
	if err != nil {
		e.logger.Error().Err(err).Msg("failed to fetch block receipts")
		return stypes.TxIn{}, nil, err
	}

	// the response must hold exactly one valid receipt per transaction; a truncated
	// or mismatched response fails the block so it is retried, instead of silently
	// missing the deposits whose receipts are absent
	receiptByHash, err := evm.MatchBlockReceipts(e.cfg.ChainID, block, receipts)
	if err != nil {
		e.logger.Error().Err(err).Uint64("block", block.NumberU64()).Msg("incomplete block receipts")
		return stypes.TxIn{}, nil, err
	}

	// Cache whitelist toggle once per block to avoid per-receipt RPCs.
	disableWhitelist := e.getDisableWhitelist()

	gasPrices := make([]*big.Int, 0, len(receipts))
	for _, txForReceipt := range block.Transactions() {
		hash := txForReceipt.Hash().String()
		receipt := receiptByHash[txForReceipt.Hash()]

		// every receipt (not only relevant txs) feeds the gas price oracle
		gasPrices = append(gasPrices, receipt.EffectiveGasPrice)

		// skip blob transactions
		if txForReceipt.Type() == etypes.BlobTxType {
			continue
		}

		// Best effort remove the tx from the signed txs (ok if it does not exist).
		if err = e.blockMetaAccessor.RemoveSignedTxItem(hash); err != nil {
			e.logger.Err(err).Str("tx hash", hash).Msg("failed to remove signed tx item")
		}

		// tx without to address is not valid
		if txForReceipt.To() == nil {
			continue
		}

		// extract the txInItem
		var txInItem *stypes.TxInItem
		txInItem, err = e.receiptToTxInItem(txForReceipt, receipt, disableWhitelist)
		if err != nil {
			if errors.Is(err, evm.ErrRetryBlock) {
				return stypes.TxIn{}, nil, err
			}
			e.logger.Error().Err(err).Str("txHash", hash).Msg("failed to convert receipt to txInItem")
			continue
		}

		// skip invalid items
		if txInItem == nil {
			continue
		}
		if len(txInItem.To) == 0 {
			continue
		}
		if len([]byte(txInItem.Memo)) > constants.MaxMayaMemoSize {
			continue
		}

		// add the txInItem to the txInbound
		txInItem.BlockHeight = block.Number().Int64()
		txInbound.TxArray = append(txInbound.TxArray, txInItem)
	}

	if len(txInbound.TxArray) == 0 {
		e.logger.Debug().Uint64("block", block.NumberU64()).Msg("no tx need to be processed in this block")
		return stypes.TxIn{}, gasPrices, nil
	}
	txInbound.Count = strconv.Itoa(len(txInbound.TxArray))
	return txInbound, gasPrices, nil
}

// getTxIn extracts the relevant transactions of block and returns, alongside, the
// effective gas price of every receipt it fetched (for the gas price oracle).
func (e *EVMScanner) getTxIn(block *etypes.Block) (stypes.TxIn, []*big.Int, error) {
	// Use optimized batch receipt fetching for supported chains
	if e.cfg.ChainID == common.ARBChain || e.cfg.ChainID == common.BSCChain {
		return e.getTxInOptimized("eth_getBlockReceipts", block)
	}

	txInbound := stypes.TxIn{
		Chain:    e.cfg.ChainID,
		Filtered: false,
		MemPool:  false,
	}

	// collect all relevant transactions from the block into batches
	batches := [][]*etypes.Transaction{}
	batch := []*etypes.Transaction{}
	for _, tx := range block.Transactions() {
		if tx == nil || tx.To() == nil {
			continue
		}

		// skip blob transactions
		if tx.Type() == etypes.BlobTxType {
			continue
		}

		// Best effort remove the tx from the signed txs (ok if it does not exist).
		hash := tx.Hash().String()
		if err := e.blockMetaAccessor.RemoveSignedTxItem(hash); err != nil {
			e.logger.Err(err).Str("tx hash", hash).Msg("failed to remove signed tx item")
		}

		batch = append(batch, tx)
		if len(batch) >= e.cfg.TransactionBatchSize {
			batches = append(batches, batch)
			batch = []*etypes.Transaction{}
		}
	}
	if len(batch) > 0 {
		batches = append(batches, batch)
	}

	// Cache whitelist toggle once per block to avoid per-transaction RPCs.
	disableWhitelist := e.getDisableWhitelist()

	var gasPrices []*big.Int

	// process all batches
	for _, batch := range batches {
		// create the batch rpc request
		var rpcBatch []rpc.BatchElem
		for _, tx := range batch {
			rpcBatch = append(rpcBatch, rpc.BatchElem{
				Method: "eth_getTransactionReceipt",
				Args:   []interface{}{tx.Hash().String()},
				Result: &etypes.Receipt{},
			})
		}

		ctx, cancel := context.WithTimeout(context.Background(), e.cfg.HTTPRequestTimeout)
		defer cancel()

		// send the batch rpc request
		err := e.ethClient.Client().BatchCallContext(ctx, rpcBatch)
		if err != nil {
			e.logger.Error().Int("size", len(batch)).Err(err).Msg("failed to batch fetch transaction receipts")
			return stypes.TxIn{}, nil, err
		}

		// process the batch rpc response
		for i, elem := range rpcBatch {
			// a mined transaction always has a receipt: a missing one (not found,
			// rpc error, null result) fails the block so it is retried
			if elem.Error != nil {
				e.logger.Error().Err(elem.Error).Str("txHash", batch[i].Hash().String()).Msg("failed to fetch transaction receipt")
				return stypes.TxIn{}, nil, evm.RetryBlockError("receipt for tx %s: %v", batch[i].Hash(), elem.Error)
			}

			// get the receipt
			receipt, ok := elem.Result.(*etypes.Receipt)
			if !ok {
				return stypes.TxIn{}, nil, evm.RetryBlockError("unexpected receipt type %T for tx %s", elem.Result, batch[i].Hash())
			}
			if err = evm.CheckReceipt(e.cfg.ChainID, block, batch[i], receipt); err != nil {
				e.logger.Error().Err(err).Msg("invalid transaction receipt")
				return stypes.TxIn{}, nil, err
			}

			// every receipt (not only relevant txs) feeds the gas price oracle
			gasPrices = append(gasPrices, receipt.EffectiveGasPrice)

			// extract the txInItem
			txInItem, err := e.receiptToTxInItem(batch[i], receipt, disableWhitelist)
			if err != nil {
				if errors.Is(err, evm.ErrRetryBlock) {
					return stypes.TxIn{}, nil, err
				}
				e.logger.Error().Err(err).Msg("failed to convert receipt to txInItem")
				continue
			}

			// skip invalid items
			if txInItem == nil {
				continue
			}
			if len(txInItem.To) == 0 {
				continue
			}
			if len([]byte(txInItem.Memo)) > constants.MaxMayaMemoSize {
				continue
			}

			// add the txInItem to the txInbound
			txInItem.BlockHeight = block.Number().Int64()
			txInbound.TxArray = append(txInbound.TxArray, txInItem)
		}
	}

	if len(txInbound.TxArray) == 0 {
		e.logger.Debug().Uint64("block", block.NumberU64()).Msg("no tx need to be processed in this block")
		return stypes.TxIn{}, gasPrices, nil
	}
	txInbound.Count = strconv.Itoa(len(txInbound.TxArray))
	return txInbound, gasPrices, nil
}

// TODO: This is only used by unit tests now, but covers receiptToTxInItem internally -
// refactor so this logic is only in test code.
func (e *EVMScanner) getTxInItem(tx *etypes.Transaction) (*stypes.TxInItem, error) {
	if tx == nil || tx.To() == nil {
		return nil, nil
	}

	receipt, err := e.ethRpc.GetReceipt(tx.Hash().Hex())
	if err != nil {
		if errors.Is(err, ethereum.NotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get transaction receipt: %w", err)
	}

	// Cache whitelist toggle before parsing receipt.
	disableWhitelist := e.getDisableWhitelist()

	return e.receiptToTxInItem(tx, receipt, disableWhitelist)
}

func (e *EVMScanner) receiptToTxInItem(tx *etypes.Transaction, receipt *etypes.Receipt, disableWhitelist int64) (*stypes.TxInItem, error) {
	if receipt.Status != 1 {
		e.logger.Debug().Stringer("txid", tx.Hash()).Uint64("status", receipt.Status).Msg("tx failed")

		// remove failed transactions from signer cache so they are retried
		if e.signerCacheManager != nil {
			e.signerCacheManager.RemoveSigned(tx.Hash().String())
		}

		return e.getTxInFromFailedTransaction(tx, receipt)
	}

	if disableWhitelist == 1 {
		// parse tx without whitelist
		destination := tx.To()
		isToVault, _ := e.pubkeyMgr.IsValidPoolAddress(destination.String(), e.cfg.ChainID)

		switch {
		case isToVault:
			// Tx to a vault
			return e.getTxInFromTransaction(tx, receipt)
		case e.isToValidContractAddress(destination, true):
			// Deposit directly to router
			return e.getTxInFromSmartContract(tx, receipt, 0)
		case e.isFromVault(tx):
			// Tx from a vault (outbound, cancel)
			return e.getTxInFromTransaction(tx, receipt)
		case evm.IsSmartContractCall(tx, receipt):
			// Tx to a different contract, attempt to parse with max allowable logs
			return e.getTxInFromSmartContract(tx, receipt, int64(e.cfg.MaxContractTxLogs))
		default:
			// ignore a tx that involves no vault
			return nil, nil
		}
	}

	// parse tx with whitelist
	if e.isToValidContractAddress(tx.To(), true) {
		return e.getTxInFromSmartContract(tx, receipt, 0)
	}
	// Only a tx to or from a vault is relevant. Any other tx would be stored in block
	// meta and re-checked over RPC (and possibly errata'd) on every reorg, only for
	// the observer to drop it.
	if isToVault, _ := e.pubkeyMgr.IsValidPoolAddress(tx.To().String(), e.cfg.ChainID); isToVault || e.isFromVault(tx) {
		return e.getTxInFromTransaction(tx, receipt)
	}
	return nil, nil
}

// isFromVault reports whether tx was sent by a vault. A tx whose sender cannot be
// recovered is treated as not from a vault, so it is ignored.
func (e *EVMScanner) isFromVault(tx *etypes.Transaction) bool {
	sender, err := e.eipSigner.Sender(tx)
	if err != nil {
		return false
	}
	ok, _ := e.pubkeyMgr.IsValidPoolAddress(sender.String(), e.cfg.ChainID)
	return ok
}

func (e *EVMScanner) getDisableWhitelist() int64 {
	// Cache whitelist toggle before parsing receipt.
	disableWhitelist, err := e.bridge.GetMimir(constants.EVMDisableContractWhitelist.String())
	if err != nil {
		e.logger.Err(err).Msgf("fail to get %s", constants.EVMDisableContractWhitelist.String())
		disableWhitelist = 0
	}
	return disableWhitelist
}

// checkObservationFinality re-checks, before the observer finalises an observation,
// that its transaction is still mined in the block it was observed in (as the ETH
// client does). A deposit reorged out and replaced with the same nonce before the
// scanner saw the reorg is otherwise finalised once the finalized height or the
// confirmations reach its old height.
//
// Re-mined at another height is an errata: the scanner observes it there, since this
// scanner keeps no seen-tx store and reprocessTxs rescans the blocks that changed.
// Re-mined at the same height, it must also execute as observed (see
// checkCanonicalExecution).
func (e *EVMScanner) checkObservationFinality(item stypes.TxInItem) reorg.TxCheckStatus {
	hash := ecommon.HexToHash(item.Tx)
	receipt, err := e.ethRpc.GetReceipt(hash.Hex())
	if err != nil {
		if !reorg.IsEVMTxNotFoundErr(err) {
			e.logger.Warn().Err(err).Str("tx", item.Tx).Msg("fail to get receipt; holding observation")
			return reorg.TxStatusUnknown
		}
		// no receipt: the tx is pending, or the node doesn't know it anymore
		ctx, cancel := context.WithTimeout(context.Background(), e.cfg.HTTPRequestTimeout)
		defer cancel()
		_, pending, txErr := e.ethClient.TransactionByHash(ctx, hash)
		switch {
		case txErr == nil && pending:
			e.logger.Debug().Str("tx", item.Tx).Msg("tx is pending")
			return reorg.TxStatusUnknown
		case txErr == nil:
			// mined between the two lookups, check again next round
			return reorg.TxStatusUnknown
		case reorg.IsEVMTxNotFoundErr(txErr):
			// only definitive once the node has the observed block, a lagging node
			// doesn't know the tx yet
			if _, err = e.ethRpc.GetHeader(item.BlockHeight); err != nil {
				return reorg.TxStatusUnknown
			}
			return reorg.TxStatusErrata
		default:
			e.logger.Warn().Err(txErr).Str("tx", item.Tx).Msg("fail to check tx; holding observation")
			return reorg.TxStatusUnknown
		}
	}
	if receipt == nil || receipt.BlockNumber == nil {
		return reorg.TxStatusUnknown
	}
	if receipt.BlockNumber.Int64() != item.BlockHeight {
		e.logger.Warn().Str("tx", item.Tx).Int64("observed_height", item.BlockHeight).
			Int64("height", receipt.BlockNumber.Int64()).Msg("tx is now in another block")
		return reorg.TxStatusErrata
	}
	if evm.BlockHashVerifiable(e.cfg.ChainID) {
		header, err := e.ethRpc.GetHeader(item.BlockHeight)
		if err != nil || header == nil {
			e.logger.Warn().Err(err).Int64("height", item.BlockHeight).Msg("fail to get header; holding observation")
			return reorg.TxStatusUnknown
		}
		if header.Hash() != receipt.BlockHash {
			// the node answered from two different forks, check again next round
			return reorg.TxStatusUnknown
		}
	}
	return e.checkCanonicalExecution(hash, receipt, item)
}

// checkCanonicalExecution observes the tx again from its canonical receipt and
// confirms item only if that gives the same observation. A tx re-mined at the same
// height can execute differently on the new fork: a router deposit that now
// reverts transferred nothing, and a vault spend that now fails paid nothing. A
// vault's failed outbound is observed the same way on both forks (its gas spend),
// so it stays confirmed. The gas is not compared: the same tx can pay another
// effective gas price in another block.
func (e *EVMScanner) checkCanonicalExecution(hash ecommon.Hash, receipt *etypes.Receipt, item stypes.TxInItem) reorg.TxCheckStatus {
	ctx, cancel := context.WithTimeout(context.Background(), e.cfg.HTTPRequestTimeout)
	defer cancel()
	tx, pending, err := e.ethClient.TransactionByHash(ctx, hash)
	if err != nil || pending || tx == nil {
		e.logger.Warn().Err(err).Str("tx", item.Tx).Bool("pending", pending).Msg("fail to get tx; holding observation")
		return reorg.TxStatusUnknown
	}
	var canonical *stypes.TxInItem
	if tx.To() != nil { // the scanner never observes a contract creation
		canonical, err = e.receiptToTxInItem(tx, receipt, e.getDisableWhitelist())
		if err != nil {
			e.logger.Warn().Err(err).Str("tx", item.Tx).Msg("fail to observe tx again; holding observation")
			return reorg.TxStatusUnknown
		}
	}
	if canonical == nil || !sameObservation(*canonical, item) {
		e.logger.Warn().Str("tx", item.Tx).Int64("height", item.BlockHeight).Uint64("status", receipt.Status).
			Msg("tx executed differently in the canonical block")
		return reorg.TxStatusErrata
	}
	return reorg.TxStatusConfirmed
}

// sameObservation tells whether two observations of a tx move the same funds with
// the same memo.
func sameObservation(a, b stypes.TxInItem) bool {
	return strings.EqualFold(a.Tx, b.Tx) &&
		strings.EqualFold(a.Sender, b.Sender) &&
		strings.EqualFold(a.To, b.To) &&
		a.Memo == b.Memo &&
		a.Coins.NoneEmpty().EqualsEx(b.Coins.NoneEmpty())
}

// --------------------------------- reorg ---------------------------------

// processReorg compares the block's parent hash with the stored block hash. When a
// reorg is detected, the blocks it replaced become pending rescans, stored before
// the new block hashes (which hide the reorg from later blocks). Every pending
// rescan is rescanned and its observations returned, with the pending rescans for
// the caller to mark delivered once the block succeeds. Any failure fails the block
// with the rescans kept pending, so the retry, or the next start, rescans them.
func (e *EVMScanner) processReorg(header *etypes.Header) ([]stypes.TxIn, *evmtypes.PendingRescan, error) {
	pending, err := evm.LoadPendingRescan(e.blockMetaAccessor, header.Number.Int64())
	if err != nil {
		return nil, nil, err
	}

	previousHeight := header.Number.Int64() - 1
	prevBlockMeta, err := e.blockMetaAccessor.GetBlockMeta(previousHeight)
	if err != nil {
		return nil, nil, fmt.Errorf("fail to get block meta of height(%d) : %w", previousHeight, err)
	}

	// re-org if the stored block hash at previous height (when stored) is not the
	// current block parent
	if prevBlockMeta != nil && !strings.EqualFold(prevBlockMeta.BlockHash, header.ParentHash.Hex()) {
		e.logger.Info().
			Int64("height", previousHeight).
			Str("stored_hash", prevBlockMeta.BlockHash).
			Str("current_parent_hash", header.ParentHash.Hex()).
			Msg("reorg detected")

		// send erratas and add the block heights to rescan
		if err = e.reprocessTxs(pending); err != nil {
			return nil, nil, fmt.Errorf("fail to reprocess all txs: %w", err)
		}
	}

	// rescan heights
	var txIns []stypes.TxIn
	for _, rescanHeight := range pending.Heights {
		e.logger.Info().Msgf("rescan block height: %d", rescanHeight)
		block, err := e.ethRpc.GetBlock(rescanHeight)
		if err != nil {
			return nil, nil, fmt.Errorf("fail to get rescanned block %d: %w", rescanHeight, err)
		}
		if block.Transactions().Len() == 0 {
			continue
		}
		txIn, _, err := e.getTxIn(block) // rescanned blocks were already sampled for gas
		if err != nil {
			return nil, nil, fmt.Errorf("fail to extract txs from rescanned block %d: %w", rescanHeight, err)
		}
		if len(txIn.TxArray) > 0 {
			txIns = append(txIns, txIn)
		}
	}
	return txIns, pending, nil
}

// reprocessTx is initiated when the chain client detects a reorg. It reads block
// metadata from local storage and processes all transactions, sending an RPC request to
// check each transaction's existence. If a transaction no longer exists, the chain
// client reports this to Thorchain.
//
// The block heights to be rescanned are added to pending, which is stored before the
// updated block metas.
func (e *EVMScanner) reprocessTxs(pending *evmtypes.PendingRescan) error {
	blockMetas, err := e.blockMetaAccessor.GetBlockMetas()
	if err != nil {
		return fmt.Errorf("fail to get block metas from local storage: %w", err)
	}
	updated := make([]*evmtypes.BlockMeta, 0, len(blockMetas))
	for _, blockMeta := range blockMetas {
		metaTxs := make([]types.TransactionMeta, 0)
		var errataTxs []stypes.ErrataTx
		for _, tx := range blockMeta.Transactions {
			switch e.ethRpc.CheckTransactionStatus(tx.Hash) {
			case reorg.TxStatusConfirmed:
				e.logger.Debug().Msgf("height: %d, tx: %s still exists", blockMeta.Height, tx.Hash)
				metaTxs = append(metaTxs, tx)
			case reorg.TxStatusErrata:
				// send an errata if the transaction no longer exists on chain
				errataTxs = append(errataTxs, stypes.ErrataTx{
					TxID:  common.TxID(tx.Hash),
					Chain: e.cfg.ChainID,
				})
			case reorg.TxStatusUnknown:
				// Non-definitive RPC/node failures should not trigger errata.
				metaTxs = append(metaTxs, tx)
			}
		}
		if len(errataTxs) > 0 {
			e.globalErrataQueue <- stypes.ErrataBlock{
				Height: blockMeta.Height,
				Txs:    errataTxs,
			}
		}

		// fetch the header header to determine if the hash has changed and requires rescan
		var header *etypes.Header
		header, err = e.ethRpc.GetHeader(blockMeta.Height)
		if err != nil {
			e.logger.Err(err).
				Int64("height", blockMeta.Height).
				Msg("fail to get block header to check for reorg")

			// err on the side of caution and rescan the block
			pending.Add(blockMeta.Height)
			continue
		}

		// if the block hash is different than previously recorded, rescan the block
		if !strings.EqualFold(blockMeta.BlockHash, header.Hash().Hex()) {
			pending.Add(blockMeta.Height)
		}

		blockMeta.PreviousHash = header.ParentHash.Hex()
		blockMeta.BlockHash = header.Hash().Hex()
		blockMeta.Transactions = metaTxs
		updated = append(updated, blockMeta)
	}

	// store the heights to rescan before the new block hashes: once those are saved
	// the reorg is no longer detected
	if err = e.blockMetaAccessor.SavePendingRescan(pending); err != nil {
		return fmt.Errorf("fail to save pending rescans: %w", err)
	}

	// save the updated block metas
	for _, blockMeta := range updated {
		if err = e.blockMetaAccessor.SaveBlockMeta(blockMeta.Height, blockMeta); err != nil {
			e.logger.Err(err).Int64("height", blockMeta.Height).Msg("fail to save block meta")
		}
	}
	return nil
}

// --------------------------------- gas ---------------------------------

// updateGasPrice calculates and stores the current gas price to reported to mayanode.
// The cache only ever holds private copies: the median is rounded in place below, and
// rounding an aliased cache entry (or a caller's receipt value) would corrupt it.
func (e *EVMScanner) updateGasPrice(prices []*big.Int) {
	// drop nil entries defensively; they cannot be ordered
	valid := make([]*big.Int, 0, len(prices))
	for _, price := range prices {
		if price != nil {
			valid = append(valid, price)
		}
	}

	// find the median gas price in the block, skipping empty blocks
	gasPrice := evm.MedianGasPrice(valid)
	if gasPrice == nil {
		return
	}

	// add to the cache
	e.gasCache = append(e.gasCache, gasPrice)
	if len(e.gasCache) > e.cfg.GasCacheBlocks {
		e.gasCache = e.gasCache[(len(e.gasCache) - e.cfg.GasCacheBlocks):]
	}

	// skip update unless cache is full
	if len(e.gasCache) < e.cfg.GasCacheBlocks {
		return
	}

	// compute the median of the median prices in the cache (a copy, never a cache entry)
	medians := make([]*big.Int, len(e.gasCache))
	copy(medians, e.gasCache)
	median := evm.MedianGasPrice(medians)

	// round the price up to nearest configured resolution, converting gas rate units to wei
	_, gasRateUnitsPerOne := e.cfg.ChainID.GetGasUnits()
	resolution := cosmos.NewUint(uint64(e.cfg.GasPriceResolution)).MulUint64(common.WeiPerOne).Quo(gasRateUnitsPerOne).BigInt()
	median.Add(median, new(big.Int).Sub(resolution, big.NewInt(1)))
	median = median.Div(median, resolution)
	median = median.Mul(median, resolution)
	e.storeGasPrice(median)

	// record metrics
	gasPriceFloat, _ := new(big.Float).SetInt64(median.Int64()).Float64()
	e.m.GetGauge(metrics.GasPrice(e.cfg.ChainID)).Set(gasPriceFloat)
	e.m.GetCounter(metrics.GasPriceChange(e.cfg.ChainID)).Inc()
}

// reportNetworkFee reports current network fee to mayanode
func (e *EVMScanner) reportNetworkFee(height int64) {
	gasPrice := e.GetGasPrice()

	// skip posting if there is not yet a fee
	if gasPrice.Cmp(big.NewInt(0)) == 0 {
		return
	}

	// gas rate from wei to gas rate units
	_, gasRateUnitsPerOne := e.cfg.ChainID.GetGasUnits()
	gasRate := cosmos.NewUintFromBigInt(gasPrice).Mul(gasRateUnitsPerOne).QuoUint64(common.WeiPerOne).Uint64()
	if gasRate == 0 {
		gasRate = 1
	}

	// skip fee if less than 1 resolution away from the last
	lastReportedGasPrice := e.lastReportedGasPrice.Load()
	var feeDelta uint64
	if gasRate >= lastReportedGasPrice {
		feeDelta = gasRate - lastReportedGasPrice
	} else {
		feeDelta = lastReportedGasPrice - gasRate
	}
	if lastReportedGasPrice != 0 && feeDelta <= uint64(e.cfg.GasPriceResolution) {
		skip := true

		// every 100 blocks send the fee if none is set
		if height%100 == 0 {
			hasNetworkFee, err := e.bridge.HasNetworkFee(e.cfg.ChainID)
			skip = err != nil || hasNetworkFee
		}

		if skip {
			return
		}
	}

	// // gas price to 1e8
	// var mcGasPrice *big.Int
	// if e.cfg.ChainID.Equals(common.ARBChain) {
	// 	// we use milligwei for arbitrum
	// 	mcGasPrice = new(big.Int).Div(gasPrice, big.NewInt(10_000_000))
	// } else {
	// 	mcGasPrice = new(big.Int).Div(gasPrice, big.NewInt(common.One*100))
	// }

	// post to mayachain
	e.logger.Info().Uint64("last_gas_price", lastReportedGasPrice).Uint64("gas_price", gasPrice.Uint64()).Msg("posting network fee")
	if _, err := e.bridge.PostNetworkFee(height, e.cfg.ChainID, e.cfg.MaxGasLimit, gasRate); err != nil {
		e.logger.Err(err).Msg("failed to post EVM chain single transfer fee to MAYANode")
	} else {
		e.lastReportedGasPrice.Store(gasRate)
	}
}

// --------------------------------- parse transaction ---------------------------------

func (e *EVMScanner) getTxInFromTransaction(tx *etypes.Transaction, receipt *etypes.Receipt) (*stypes.TxInItem, error) {
	txInItem := &stypes.TxInItem{
		Tx: tx.Hash().Hex()[2:], // drop the "0x" prefix
	}

	sender, err := e.eipSigner.Sender(tx)
	if err != nil {
		return nil, fmt.Errorf("failed to get sender: %w", err)
	}
	txInItem.Sender = strings.ToLower(sender.String())
	txInItem.To = strings.ToLower(tx.To().String())

	// on native transactions the memo is hex encoded in the data field
	data := tx.Data()
	if len(data) > 0 {
		memo, decodeErr := hex.DecodeString(string(data))
		if decodeErr != nil {
			txInItem.Memo = string(data)
		} else {
			txInItem.Memo = string(memo)
		}
	}

	nativeValue := e.tokenManager.ConvertAmount(evm.NativeTokenAddr, tx.Value())
	txInItem.Coins = append(txInItem.Coins, common.NewCoin(e.cfg.ChainID.GetGasAsset(), nativeValue))
	version, err := e.bridge.GetMayachainVersion()
	if err != nil {
		return nil, evm.RetryBlockError("fail to get mayachain version: %v", err)
	}
	// Observed gas: legacy 10 gwei floor before 1.133, tx gas price from 1.133, receipt
	// effective gas price from 1.136; zero rounds up to one unit.
	txGasPrice := evm.ObservedTxGasPrice(tx, receipt, big.NewInt(tenGwei), version)
	txInItem.Gas = evm.MakeObservedEVMGas(e.cfg.ChainID, txGasPrice, receipt.GasUsed)
	txInItem.Gas[0].Asset = e.cfg.ChainID.GetGasAsset()

	if e.isNativeDust(txInItem) {
		e.logger.Debug().Str("hash", tx.Hash().Hex()).Msg("dropping native transfer below the dust threshold")
		return nil, nil
	}

	if txInItem.Coins.IsEmpty() {
		if txInItem.Sender == txInItem.To {
			// When the Sender and To is the same then there's no balance chance whatever the Coins,
			// and for Tx-received Valid() a non-zero Amount is needed to observe
			// the transaction fees (THORChain gas cost) of unstuck.go's cancel transactions.
			txInItem.Coins = common.NewCoins(cancelObservationCoin(e.cfg.ChainID, version))

			// remove the outbound from signer cache so it can be re-attempted
			e.signerCacheManager.RemoveSigned(tx.Hash().Hex())
		} else {
			e.logger.Debug().Msgf("there is no coin in this tx, ignore, %+v", txInItem)
			return nil, nil
		}
	}

	return txInItem, nil
}

// cancelCoinVersion is the network version from which a cancel transaction
// (unstuck.go) is observed in the gas asset of the scanner's chain, as in THORNode.
// Before it every EVM chain observed ETH.ETH, so a cancel on BSC, ARB or AVAX entered
// consensus as an ETH transaction: it set ETH's last observed height to this chain's
// height, and the vault's ETH balance paid for it. Every node must build the same
// observation, so the switch follows the network version.
var cancelCoinVersion = semver.MustParse("1.136.0")

// cancelObservationCoin is the coin a cancel transaction is observed with. A cancel
// moves no value, but an observation needs a non-zero amount to pass Tx.Valid; one is
// added to the dust threshold for chains whose threshold is zero.
func cancelObservationCoin(chain common.Chain, version semver.Version) common.Coin {
	if version.LT(cancelCoinVersion) {
		return common.NewCoin(common.ETHAsset, common.ETHChain.DustThreshold().Add(cosmos.OneUint()))
	}
	return common.NewCoin(chain.GetGasAsset(), chain.DustThreshold().Add(cosmos.OneUint()))
}

// isNativeDust reports whether a native transfer is below the chain's dust threshold
// and was not sent by a vault (outbounds and cancel transactions are always
// observed). Of the chains this client serves only BSC has a threshold
// (0.0001 BNB, THORNode parity): an inbound costs about $0.001 there, so dust is
// cheap spam. ARB and AVAX have a zero threshold and are unaffected.
func (e *EVMScanner) isNativeDust(txInItem *stypes.TxInItem) bool {
	dust := e.cfg.ChainID.DustThreshold()
	if dust.IsZero() || len(txInItem.Coins) != 1 ||
		!txInItem.Coins[0].Asset.Equals(e.cfg.ChainID.GetGasAsset()) ||
		txInItem.Coins[0].Amount.GTE(dust) {
		return false
	}
	fromVault, _ := e.pubkeyMgr.IsValidPoolAddress(txInItem.Sender, e.cfg.ChainID)
	return !fromVault
}

// isToValidContractAddress this method make sure the transaction to address is to
// MAYAChain router or a whitelist address
func (e *EVMScanner) isToValidContractAddress(addr *ecommon.Address, includeWhiteList bool) bool {
	if addr == nil {
		return false
	}
	// get the smart contract used by mayanode
	contractAddresses := e.pubkeyMgr.GetContracts(e.cfg.ChainID)
	if includeWhiteList {
		contractAddresses = append(contractAddresses, e.whitelistContracts...)
	}

	// combine the whitelist smart contract address
	for _, item := range contractAddresses {
		if strings.EqualFold(item.String(), addr.String()) {
			return true
		}
	}
	return false
}

// getTxInFromSmartContract returns txInItem
func (e *EVMScanner) getTxInFromSmartContract(tx *etypes.Transaction, receipt *etypes.Receipt, maxLogs int64) (*stypes.TxInItem, error) {
	txInItem := &stypes.TxInItem{
		Tx: tx.Hash().Hex()[2:], // drop the "0x" prefix
	}
	sender, err := e.eipSigner.Sender(tx)
	if err != nil {
		return nil, fmt.Errorf("failed to get sender: %w", err)
	}
	txInItem.Sender = strings.ToLower(sender.String())
	// 1 is Transaction success state
	if receipt.Status != 1 {
		e.logger.Debug().Stringer("txid", tx.Hash()).Uint64("status", receipt.Status).Msg("tx failed")
		return nil, nil
	}
	p := evm.NewSmartContractLogParser(e.isToValidContractAddress,
		e.tokenManager.GetAssetFromTokenAddress,
		e.tokenManager.GetTokenDecimalsForTHORChain,
		e.tokenManager.ConvertAmount,
		e.vaultABI,
		e.cfg.ChainID.GetGasAsset(),
		maxLogs,
	)

	version, err := e.bridge.GetMayachainVersion()
	if err != nil {
		return nil, evm.RetryBlockError("fail to get mayachain version: %v", err)
	}
	// A deposit that is dust in MAYAChain units adds no coin and no sender, so with
	// UseDepositSender it must not set the memo or the vault either.
	if evm.UseDepositSender(version) {
		p.IgnoreDustDeposits()
	}
	// txInItem will be changed in p.getTxInItem function, so if the function return an
	// error txInItem should be abandoned
	isVaultTransfer, credited, depositRouters, err := p.GetTxInItemDeposits(receipt.Logs, txInItem)
	if err != nil {
		return nil, fmt.Errorf("failed to parse logs, err: %w", err)
	}
	if isVaultTransfer {
		contractAddresses := e.pubkeyMgr.GetContracts(e.cfg.ChainID)
		isDirectlyToRouter := false
		for _, item := range contractAddresses {
			if strings.EqualFold(item.String(), tx.To().String()) {
				isDirectlyToRouter = true
				break
			}
		}
		if isDirectlyToRouter {
			// it is important to keep this part outside the above loop, as when we do router
			// upgrade, which might generate multiple deposit event, along with tx that has
			// native value in it
			nativeValue := cosmos.NewUintFromBigInt(tx.Value())
			if !nativeValue.IsZero() {
				nativeValue = e.tokenManager.ConvertAmount(evm.NativeTokenAddr, tx.Value())
				if txInItem.Coins.GetCoin(e.cfg.ChainID.GetGasAsset()).IsEmpty() && !nativeValue.IsZero() {
					txInItem.Coins = append(txInItem.Coins, common.NewCoin(e.cfg.ChainID.GetGasAsset(), nativeValue))
				}
			}
		}
	}
	// a deposit must come through the target vault's own router
	if err = evm.CheckDepositRouter(e.cfg.ChainID, txInItem, depositRouters, e.pubkeyMgr); err != nil {
		e.logger.Warn().Err(err).Str("tx", txInItem.Tx).Str("sender", txInItem.Sender).Msg("deposit targets vault via wrong router, ignoring")
		return nil, nil
	}
	// Observed gas: legacy floor (10 gwei, 1 centigwei on ARB) before 1.133, tx gas price
	// from 1.133, receipt effective gas price from 1.136; zero rounds up to one unit.
	legacyFloor := big.NewInt(tenGwei)
	if e.cfg.ChainID.Equals(common.ARBChain) {
		legacyFloor = big.NewInt(centiGwei)
	}
	txGasPrice := evm.ObservedTxGasPrice(tx, receipt, legacyFloor, version)
	e.logger.Debug().Str("tx hash", txInItem.Tx).Str("gas price", txGasPrice.String()).Uint64("gas used", receipt.GasUsed).Uint64("tx status", receipt.Status).Msg("txInItem parsed from smart contract")
	txInItem.Gas = evm.MakeObservedEVMGas(e.cfg.ChainID, txGasPrice, receipt.GasUsed)
	if txInItem.Coins.IsEmpty() {
		return nil, nil
	}
	if evm.UseDepositSender(version) {
		depositSender, ok := evm.DepositSender(tx, receipt.Logs, credited, sender, e.isRouterAddress)
		if !ok {
			e.logger.Warn().Str("tx", txInItem.Tx).Msg("router deposits in an ERC-4337 bundle have no single UserOperation sender, ignore")
			return nil, nil
		}
		if depositSender != sender {
			txInItem.Sender = strings.ToLower(depositSender.String())
		}
	}
	return txInItem, nil
}

// isRouterAddress reports whether addr is a MAYAChain router, without the whitelisted
// aggregators.
func (e *EVMScanner) isRouterAddress(addr *ecommon.Address) bool {
	return e.isToValidContractAddress(addr, false)
}

// getTxInFromFailedTransaction when a transaction failed due to out of gas, this method
// will check whether the transaction is an outbound it fake a txInItem if the failed
// transaction is an outbound , and report it back to mayanode, thus the gas fee can be
// subsidised need to know that this will also cause the yggdrasil / asgard that send
// out the outbound to be slashed 1.5x gas it is for security purpose
func (e *EVMScanner) getTxInFromFailedTransaction(tx *etypes.Transaction, receipt *etypes.Receipt) (*stypes.TxInItem, error) {
	if receipt.Status == 1 {
		e.logger.Info().Str("hash", tx.Hash().String()).Msg("success transaction should not get into getTxInFromFailedTransaction")
		return nil, nil
	}
	fromAddr, err := e.eipSigner.Sender(tx)
	if err != nil {
		e.logger.Err(err).Msg("failed to get from address")
		return nil, nil
	}
	ok, cif := e.pubkeyMgr.IsValidPoolAddress(fromAddr.String(), e.cfg.ChainID)
	if !ok || cif.IsEmpty() {
		return nil, nil
	}
	version, err := e.bridge.GetMayachainVersion()
	if err != nil {
		// fail the block so it is retried: returning nothing would drop the
		// vault's gas spend for this failed outbound on this node for good
		return nil, evm.RetryBlockError("fail to get mayachain version: %v", err)
	}
	// Observed gas: legacy 10 gwei floor before 1.133, tx gas price from 1.133, receipt
	// effective gas price from 1.136; zero rounds up to one unit.
	txGasPrice := evm.ObservedTxGasPrice(tx, receipt, big.NewInt(tenGwei), version)
	txHash := tx.Hash().Hex()[2:]

	return &stypes.TxInItem{
		Tx:     txHash,
		Memo:   memo.NewOutboundMemo(common.TxID(txHash)).String(),
		Sender: strings.ToLower(fromAddr.String()),
		To:     strings.ToLower(tx.To().String()),
		Coins:  common.NewCoins(common.NewCoin(e.cfg.ChainID.GetGasAsset(), cosmos.NewUint(1))),
		Gas:    evm.MakeObservedEVMGas(e.cfg.ChainID, txGasPrice, receipt.GasUsed),
	}, nil
}
