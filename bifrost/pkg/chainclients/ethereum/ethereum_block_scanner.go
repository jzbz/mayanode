package ethereum

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/blang/semver"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/semaphore"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	tokenlist "gitlab.com/mayachain/mayanode/common/tokenlist"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	memo "gitlab.com/mayachain/mayanode/x/mayachain/memo"
)

const (
	ethToken        = "0x0000000000000000000000000000000000000000"
	symbolMethod    = "symbol"
	decimalMethod   = "decimals"
	defaultDecimals = 18 // on ETH , consolidate all decimals to 18, in Wei
	tenGwei         = 10000000000
	// prefixTokenMeta declares prefix to use in leveldb to avoid conflicts
	prefixTokenMeta    = `eth-tokenmeta-` // nolint gosec:G101 not a hardcoded credential
	prefixBlockMeta    = `eth-blockmeta-`
	prefixSignedTxItem = `signed-txitem-`
)

// ETHScanner is a scanner that understand how to interact with ETH chain ,and scan block , parse smart contract etc
type ETHScanner struct {
	cfg                  config.BifrostBlockScannerConfiguration
	logger               zerolog.Logger
	db                   blockscanner.ScannerStorage
	m                    *metrics.Metrics
	errCounter           *prometheus.CounterVec
	gasPriceChanged      bool
	gasPrice             atomic.Pointer[big.Int]
	lastReportedGasPrice atomic.Uint64
	client               *ethclient.Client
	blockMetaAccessor    evm.BlockMetaAccessor
	globalErrataQueue    chan<- stypes.ErrataBlock
	vaultABI             *abi.ABI
	erc20ABI             *abi.ABI
	tokens               *evm.LevelDBTokenMeta
	bridge               mayaclient.MayachainBridge
	pubkeyMgr            pubkeymanager.PubKeyValidator
	eipSigner            etypes.Signer
	currentBlockHeight   atomic.Int64
	gasCache             []*big.Int
	whitelistTokens      []tokenlist.ERC20Token
	signerCacheManager   *signercache.CacheManager
}

// NewETHScanner create a new instance of ETHScanner
func NewETHScanner(cfg config.BifrostBlockScannerConfiguration,
	storage blockscanner.ScannerStorage,
	chainID *big.Int,
	client *ethclient.Client,
	bridge mayaclient.MayachainBridge,
	m *metrics.Metrics,
	pubkeyMgr pubkeymanager.PubKeyValidator,
	signerCacheManager *signercache.CacheManager,
) (*ETHScanner, error) {
	if storage == nil {
		return nil, errors.New("storage is nil")
	}
	if m == nil {
		return nil, errors.New("metrics manager is nil")
	}
	if client == nil {
		return nil, errors.New("ETH client is nil")
	}
	if pubkeyMgr == nil {
		return nil, errors.New("pubkey manager is nil")
	}
	blockMetaAccessor, err := evm.NewLevelDBBlockMetaAccessor(prefixBlockMeta, prefixSignedTxItem, storage.GetInternalDb())
	if err != nil {
		return nil, fmt.Errorf("fail to create block meta accessor: %w", err)
	}
	tokens, err := evm.NewLevelDBTokenMeta(storage.GetInternalDb(), prefixTokenMeta)
	if err != nil {
		return nil, fmt.Errorf("fail to create token meta db: %w", err)
	}
	err = tokens.SaveTokenMeta("ETH", ethToken, defaultDecimals)
	if err != nil {
		return nil, err
	}
	vaultABI, erc20ABI, err := evm.GetContractABI(routerContractABI, erc20ContractABI)
	if err != nil {
		return nil, fmt.Errorf("fail to create contract abi: %w", err)
	}

	scanner := &ETHScanner{
		cfg:                cfg,
		logger:             log.Logger.With().Str("module", "block_scanner").Str("chain", common.ETHChain.String()).Logger(),
		errCounter:         m.GetCounterVec(metrics.BlockScanError(common.ETHChain)),
		client:             client,
		db:                 storage,
		m:                  m,
		gasPriceChanged:    false,
		blockMetaAccessor:  blockMetaAccessor,
		tokens:             tokens,
		bridge:             bridge,
		vaultABI:           vaultABI,
		erc20ABI:           erc20ABI,
		eipSigner:          etypes.NewPragueSigner(chainID),
		pubkeyMgr:          pubkeyMgr,
		gasCache:           make([]*big.Int, 0),
		whitelistTokens:    tokenlist.GetETHTokenList(semver.MustParse("9999.0.0")).Tokens,
		signerCacheManager: signerCacheManager,
	}
	scanner.storeGasPrice(big.NewInt(initialGasPrice))
	return scanner, nil
}

// GetGasPrice returns current gas price
func (e *ETHScanner) GetGasPrice() *big.Int {
	if e.cfg.FixedGasRate > 0 {
		return big.NewInt(e.cfg.FixedGasRate)
	}
	return e.loadGasPrice()
}

func (e *ETHScanner) loadGasPrice() *big.Int {
	pricePtr := e.gasPrice.Load()
	if pricePtr == nil {
		return big.NewInt(0)
	}
	return new(big.Int).Set(pricePtr)
}

func (e *ETHScanner) storeGasPrice(price *big.Int) {
	if price == nil {
		e.gasPrice.Store(nil)
		return
	}
	priceCopy := new(big.Int).Set(price)
	e.gasPrice.Store(priceCopy)
}

func (e *ETHScanner) getContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), e.cfg.HTTPRequestTimeout)
}

// GetHeight return latest block height
func (e *ETHScanner) GetHeight() (int64, error) {
	ctx, cancel := e.getContext()
	defer cancel()
	height, err := e.client.BlockNumber(ctx)
	if err != nil {
		return -1, fmt.Errorf("fail to get block height: %w", err)
	}
	return int64(height), nil
}

// FetchMemPool get tx from mempool
func (e *ETHScanner) FetchMemPool(_ int64) (stypes.TxIn, error) {
	return stypes.TxIn{}, nil
}

// GetNetworkFee returns current chain network fee according to Bifrost.
func (e *ETHScanner) GetNetworkFee() (transactionSize, transactionFeeRate uint64) {
	return e.cfg.MaxGasLimit, e.lastReportedGasPrice.Load()
}

// GetTokens return all the token meta data
func (e *ETHScanner) GetTokens() ([]*types.TokenMeta, error) {
	return e.tokens.GetTokens()
}

// FetchTxs query the ETH chain to get txs in the given block height
func (e *ETHScanner) FetchTxs(height, chainHeight int64) (stypes.TxIn, error) {
	block, err := e.getRPCBlock(height)
	if err != nil {
		return stypes.TxIn{}, err
	}
	txIn, err := e.processBlock(block)
	if err != nil {
		e.logger.Error().Err(err).Int64("height", height).Msg("fail to search tx in block")
		return stypes.TxIn{}, fmt.Errorf("fail to process block: %d, err:%w", height, err)
	}
	// blockMeta need to be saved , even there is no transactions found on this block at the time of scan
	// because at the time of scan , so the block hash will be stored, and it can be used to detect re-org
	blockMeta := types.NewBlockMeta(block.Header(), txIn)
	if err = e.blockMetaAccessor.SaveBlockMeta(blockMeta.Height, blockMeta); err != nil {
		e.logger.Err(err).Msgf("fail to save block meta of height: %d ", blockMeta.Height)
	}

	e.currentBlockHeight.Store(height)
	pruneHeight := height - e.cfg.MaxReorgRescanBlocks
	if pruneHeight > 0 {
		defer func() {
			if err = e.blockMetaAccessor.PruneBlockMeta(pruneHeight); err != nil {
				e.logger.Err(err).Msgf("fail to prune block meta, height(%d)", pruneHeight)
			}
		}()
	}

	// skip reporting network fee if block more than flexibility blocks from tip
	if chainHeight-height > e.cfg.ObservationFlexibilityBlocks {
		return txIn, nil
	}

	// gas rate from wei to gas rate units
	gasPrice := e.GetGasPrice()
	_, gasRateUnitsPerOne := e.cfg.ChainID.GetGasUnits()
	gasRate := cosmos.NewUintFromBigInt(gasPrice).Mul(gasRateUnitsPerOne).QuoUint64(common.WeiPerOne).Uint64()
	if gasRate == 0 {
		gasRate = 1
	}

	// post to thorchain if there is a fee and it has changed
	lastReportedGasPrice := e.lastReportedGasPrice.Load()
	if gasPrice.Cmp(big.NewInt(0)) != 0 && gasRate != lastReportedGasPrice {
		if _, err = e.bridge.PostNetworkFee(height, common.ETHChain, e.cfg.MaxGasLimit, gasRate); err != nil {
			e.logger.Err(err).Msg("fail to post ETH chain single transfer fee to MAYANode")
		} else {
			e.lastReportedGasPrice.Store(gasRate)
		}
	}
	return txIn, nil
}

// updateGasPriceV3 records base fee + 25th percentile priority fee, rounded up 10 gwei.
func (e *ETHScanner) updateGasPriceV3(baseFee *big.Int, priorityFees []*big.Int) {
	// skip empty blocks
	if len(priorityFees) == 0 {
		return
	}

	// find the 25th percentile priority fee in the block
	sort.Slice(priorityFees, func(i, j int) bool { return priorityFees[i].Cmp(priorityFees[j]) == -1 })
	priorityFee := priorityFees[len(priorityFees)/4]

	// consider gas price as base fee + 25th percentile priority fee
	gasPriceWei := new(big.Int).Add(baseFee, priorityFee)

	// round the price up to nearest configured resolution, converting gas rate units to wei
	_, gasRateUnitsPerOne := e.cfg.ChainID.GetGasUnits()
	resolution := cosmos.NewUint(uint64(e.cfg.GasPriceResolution)).MulUint64(common.WeiPerOne).Quo(gasRateUnitsPerOne).BigInt()
	gasPriceWei.Add(gasPriceWei, new(big.Int).Sub(resolution, big.NewInt(1)))
	gasPriceWei = gasPriceWei.Div(gasPriceWei, resolution)
	gasPriceWei = gasPriceWei.Mul(gasPriceWei, resolution)

	// add to the cache
	e.gasCache = append(e.gasCache, gasPriceWei)
	if len(e.gasCache) > e.cfg.GasCacheBlocks {
		e.gasCache = e.gasCache[(len(e.gasCache) - e.cfg.GasCacheBlocks):]
	}

	e.updateGasPriceFromCache()
}

func (e *ETHScanner) updateGasPriceFromCache() {
	// skip update unless cache is full
	if len(e.gasCache) < e.cfg.GasCacheBlocks {
		return
	}

	// compute the mean of cache
	sum := new(big.Int)
	for _, fee := range e.gasCache {
		sum.Add(sum, fee)
	}
	mean := new(big.Int).Quo(sum, big.NewInt(int64(e.cfg.GasCacheBlocks)))

	// compute the standard deviation of cache
	std := new(big.Int)
	for _, fee := range e.gasCache {
		v := new(big.Int).Sub(fee, mean)
		v.Mul(v, v)
		std.Add(std, v)
	}
	std.Quo(std, big.NewInt(int64(e.cfg.GasCacheBlocks)))
	std.Sqrt(std)

	// mean + 3x standard deviation over cache blocks
	gasPrice := mean.Add(mean, std.Mul(std, big.NewInt(3)))
	e.storeGasPrice(gasPrice)

	// record metrics
	gasPriceFloat, _ := new(big.Float).SetInt64(gasPrice.Int64()).Float64()
	e.m.GetGauge(metrics.GasPrice(common.ETHChain)).Set(gasPriceFloat)
	e.m.GetCounter(metrics.GasPriceChange(common.ETHChain)).Inc()
}

// processBlock extracts transactions from block
func (e *ETHScanner) processBlock(block *etypes.Block) (stypes.TxIn, error) {
	height := int64(block.NumberU64())
	txIn := stypes.TxIn{
		Chain:           common.ETHChain,
		TxArray:         nil,
		Filtered:        false,
		MemPool:         false,
		SentUnFinalised: false,
		Finalised:       false,
	}
	reorgedTxIns, pending, err := e.processReorg(block.Header())
	if err != nil {
		e.logger.Error().Err(err).Msgf("fail to process reorg for block %d", height)
		return txIn, err
	}
	for _, item := range reorgedTxIns {
		txIn.TxArray = append(txIn.TxArray, item.TxArray...)
	}

	if block.Transactions().Len() > 0 {
		var txInBlock stypes.TxIn
		txInBlock, err = e.extractTxs(block)
		if err != nil {
			return txIn, err
		}
		if len(txInBlock.TxArray) > 0 {
			txIn.TxArray = append(txIn.TxArray, txInBlock.TxArray...)
		}
	}

	// txIn now holds every pending rescan: this block delivers them
	if err = evm.MarkRescanDelivered(e.blockMetaAccessor, pending, height); err != nil {
		return txIn, err
	}

	// update the gas price only once the block was processed, so a retried block is
	// not sampled twice
	var priorityFees []*big.Int
	for _, tx := range block.Transactions() {
		tipCap := tx.GasTipCap()
		if tipCap == nil {
			tipCap = big.NewInt(0)
		}
		priorityFees = append(priorityFees, tipCap)
	}
	e.updateGasPriceV3(block.BaseFee(), priorityFees)
	return txIn, nil
}

func (e *ETHScanner) extractTxs(block *etypes.Block) (stypes.TxIn, error) {
	txInbound := stypes.TxIn{
		Chain:    common.ETHChain,
		Filtered: false,
		MemPool:  false,
	}

	// at least one worker: a semaphore smaller than one Acquire never grants it
	sem := semaphore.NewWeighted(max(e.cfg.Concurrency, 1))
	mu := sync.Mutex{}
	wg := sync.WaitGroup{}
	var retryErr error // first error that must fail (and retry) the whole block

	processTx := func(tx *etypes.Transaction) {
		defer wg.Done()
		if err := sem.Acquire(context.Background(), 1); err != nil {
			e.logger.Err(err).Msg("fail to acquire semaphore")
			return
		}
		defer sem.Release(1)

		if tx.To() == nil {
			return
		}

		// Best effort remove the tx from the signed txs (ok if it does not exist).
		// Just try to remove the transaction hash from key value store
		// it doesn't matter whether the transaction is ours or not , success or failure
		// as long as the transaction id matches
		hash := tx.Hash().String()
		if err := e.blockMetaAccessor.RemoveSignedTxItem(hash); err != nil {
			e.logger.Err(err).Msgf("fail to remove signed tx item, hash:%s", hash)
		}

		txInItem, err := e.fromTxToTxIn(block, tx)
		if err != nil {
			e.logger.Error().Err(err).Str("hash", tx.Hash().Hex()).Msg("fail to get one tx from server")
			if errors.Is(err, evm.ErrRetryBlock) {
				mu.Lock()
				if retryErr == nil {
					retryErr = err
				}
				mu.Unlock()
			}
			return
		}
		if txInItem == nil {
			return
		}
		// sometimes if a transaction failed due to gas problem , it will have no `to` address
		if len(txInItem.To) == 0 {
			return
		}
		if len([]byte(txInItem.Memo)) > constants.MaxMayaMemoSize {
			return
		}
		txInItem.BlockHeight = block.Number().Int64()
		mu.Lock()
		txInbound.TxArray = append(txInbound.TxArray, txInItem)
		mu.Unlock()
		e.logger.Debug().Str("hash", tx.Hash().Hex()).Msgf("%s got %d tx", e.cfg.ChainID, 1)
	}

	// process txs in parallel
	for _, tx := range block.Transactions() {
		if tx.Type() == etypes.BlobTxType {
			continue
		}

		wg.Add(1)
		go processTx(tx)
	}
	wg.Wait()
	if retryErr != nil {
		return stypes.TxIn{}, retryErr
	}

	if len(txInbound.TxArray) == 0 {
		e.logger.Info().Int64("block", int64(block.NumberU64())).Msg("no tx need to be processed in this block")
		return stypes.TxIn{}, nil
	}
	txInbound.Count = strconv.Itoa(len(txInbound.TxArray))
	e.logger.Debug().Int64("block", int64(block.NumberU64())).Msgf("there are %s tx in this block need to process", txInbound.Count)
	return txInbound, nil
}

func (e *ETHScanner) onObservedTxIn(txIn stypes.TxInItem, blockHeight int64) {
	blockMeta, err := e.blockMetaAccessor.GetBlockMeta(blockHeight)
	if err != nil {
		e.logger.Err(err).Msgf("fail to get block meta on block height(%d)", blockHeight)
		return
	}

	if blockMeta == nil {
		e.logger.Error().Msgf("block meta for height:%d is nil", blockHeight)
		return
	}
	for _, item := range blockMeta.Transactions {
		if item.Hash == txIn.Tx {
			return
		}
	}

	blockMeta.Transactions = append(blockMeta.Transactions, types.TransactionMeta{
		Hash:        txIn.Tx,
		BlockHeight: blockHeight,
	})
	if err := e.blockMetaAccessor.SaveBlockMeta(blockHeight, blockMeta); err != nil {
		e.logger.Err(err).Msgf("fail to save block meta to storage,block height(%d)", blockHeight)
	}
}

// processReorg will compare block's parent hash and the block hash we have in store.
// When a reorg is detected, the blocks it replaced become pending rescans, stored
// before the new block hashes (which hide the reorg from later blocks). Every
// pending rescan is rescanned and its observations returned, with the pending
// rescans for the caller to mark delivered once the block succeeds. Any failure
// fails the block with the rescans kept pending, so the retry, or the next start,
// rescans them.
func (e *ETHScanner) processReorg(block *etypes.Header) ([]stypes.TxIn, *types.PendingRescan, error) {
	pending, err := evm.LoadPendingRescan(e.blockMetaAccessor, block.Number.Int64())
	if err != nil {
		return nil, nil, err
	}
	previousHeight := block.Number.Int64() - 1
	prevBlockMeta, err := e.blockMetaAccessor.GetBlockMeta(previousHeight)
	if err != nil {
		return nil, nil, fmt.Errorf("fail to get block meta of height(%d) : %w", previousHeight, err)
	}
	// the block's previous hash need to be the same as the block hash chain client recorded in block meta
	// blockMetas[PreviousHeight].BlockHash == Block.PreviousHash
	if prevBlockMeta != nil && !strings.EqualFold(prevBlockMeta.BlockHash, block.ParentHash.Hex()) {
		e.logger.Info().Msgf("re-org detected, current block height:%d ,previous block hash is : %s , however block meta at height: %d, block hash is %s", block.Number.Int64(), block.ParentHash.Hex(), prevBlockMeta.Height, prevBlockMeta.BlockHash)
		if err = e.reprocessTxs(pending); err != nil {
			return nil, nil, fmt.Errorf("fail to reprocess all txs: %w", err)
		}
	}
	var txIns []stypes.TxIn
	for _, item := range pending.Heights {
		e.logger.Info().Msgf("rescan block height: %d", item)
		rescanned, err := e.getRPCBlock(item)
		if err != nil {
			return nil, nil, fmt.Errorf("fail to get rescanned block %d: %w", item, err)
		}
		if rescanned.Transactions().Len() == 0 {
			continue
		}
		txIn, err := e.extractTxs(rescanned)
		if err != nil {
			return nil, nil, fmt.Errorf("fail to extract txs from rescanned block %d: %w", item, err)
		}
		if len(txIn.TxArray) > 0 {
			txIns = append(txIns, txIn)
		}
	}
	return txIns, pending, nil
}

// reprocessTx will be kicked off only when chain client detected a re-org on ethereum chain
// it will read through all the block meta data from local storage, and go through all the txs.
// For each transaction, it will send a RPC request to ethereuem chain, double check whether the TX exist or not
// if the tx still exist, then it is all good, if a transaction previous we detected, however doesn't exist anymore, that means
// the transaction had been removed from chain, chain client should report to thorchain
// The block heights that need to be rescanned are added to pending, which is stored
// before the updated block metas.
func (e *ETHScanner) reprocessTxs(pending *types.PendingRescan) error {
	blockMetas, err := e.blockMetaAccessor.GetBlockMetas()
	if err != nil {
		return fmt.Errorf("fail to get block metas from local storage: %w", err)
	}
	updated := make([]*types.BlockMeta, 0, len(blockMetas))
	for _, blockMeta := range blockMetas {
		metaTxs := make([]types.TransactionMeta, 0)
		var errataTxs []stypes.ErrataTx
		for _, tx := range blockMeta.Transactions {
			switch e.checkTransaction(tx.Hash) {
			case reorg.TxStatusConfirmed:
				e.logger.Debug().Msgf("block height: %d, tx: %s still exist", blockMeta.Height, tx.Hash)
				metaTxs = append(metaTxs, tx)
			case reorg.TxStatusErrata:
				// this means the tx doesn't exist in chain ,thus should errata it
				errataTxs = append(errataTxs, stypes.ErrataTx{
					TxID:  common.TxID(tx.Hash),
					Chain: common.ETHChain,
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
		// Let's get the block again to fix the block hash
		block, headerErr := e.getHeader(blockMeta.Height)
		if headerErr != nil {
			e.logger.Err(headerErr).Msgf("fail to get block verbose tx result: %d", blockMeta.Height)
			pending.Add(blockMeta.Height)
			continue
		}
		if !strings.EqualFold(blockMeta.BlockHash, block.Hash().Hex()) {
			// if the block hash is different as previously recorded , then the block should be rescanned
			pending.Add(blockMeta.Height)
		}
		blockMeta.PreviousHash = block.ParentHash.Hex()
		blockMeta.BlockHash = block.Hash().Hex()
		blockMeta.Transactions = metaTxs
		updated = append(updated, blockMeta)
	}
	// store the heights to rescan before the new block hashes: once those are saved
	// the reorg is no longer detected
	if err = e.blockMetaAccessor.SavePendingRescan(pending); err != nil {
		return fmt.Errorf("fail to save pending rescans: %w", err)
	}
	for _, blockMeta := range updated {
		if err := e.blockMetaAccessor.SaveBlockMeta(blockMeta.Height, blockMeta); err != nil {
			e.logger.Err(err).Msgf("fail to save block meta of height: %d ", blockMeta.Height)
		}
	}
	return nil
}

func (e *ETHScanner) checkTransaction(hash string) reorg.TxCheckStatus {
	ctx, cancel := e.getContext()
	defer cancel()
	tx, pending, err := e.client.TransactionByHash(ctx, ecommon.HexToHash(hash))
	if err != nil {
		if reorg.IsEVMTxNotFoundErr(err) {
			e.logger.Info().Err(err).Msgf("tx: %s not found", hash)
			return reorg.TxStatusErrata
		}
		e.logger.Warn().Err(err).Msgf("fail to check tx: %s; skipping errata for now", hash)
		return reorg.TxStatusUnknown
	}
	if tx == nil {
		e.logger.Warn().Msgf("tx lookup returned nil for tx: %s; skipping errata for now", hash)
		return reorg.TxStatusUnknown
	}
	// pending transactions may fail, but we should only errata when there is certainty
	if pending {
		e.logger.Warn().Msgf("tx: %s is in pending status", hash)
		return reorg.TxStatusUnknown
	}

	// ensure the tx was successful
	receipt, err := e.getReceipt(hash)
	if err != nil {
		e.logger.Warn().Err(err).Msgf("fail to get receipt for tx: %s", hash)
		return reorg.TxStatusUnknown
	}
	if receipt.Status == etypes.ReceiptStatusSuccessful {
		return reorg.TxStatusConfirmed
	}
	return reorg.TxStatusErrata
}

// checkObservationFinality checks that an observed tx is still mined in the canonical
// chain at the height it was observed at. The reorg path keeps txs it can't classify
// (pending, RPC failures), and only another reorg would re-check them.
func (e *ETHScanner) checkObservationFinality(item stypes.TxInItem) reorg.TxCheckStatus {
	hash := ecommon.HexToHash(item.Tx)
	receipt, err := e.getReceipt(hash.Hex())
	if err != nil {
		if !reorg.IsEVMTxNotFoundErr(err) {
			e.logger.Warn().Err(err).Msgf("fail to get receipt for tx: %s; holding observation", item.Tx)
			return reorg.TxStatusUnknown
		}
		// no receipt: the tx is pending, or the node doesn't know it anymore
		ctx, cancel := e.getContext()
		defer cancel()
		_, pending, txErr := e.client.TransactionByHash(ctx, hash)
		switch {
		case txErr == nil && pending:
			e.logger.Debug().Msgf("tx: %s is pending", item.Tx)
			return reorg.TxStatusUnknown
		case txErr == nil:
			// mined between the two lookups, check again next round
			return reorg.TxStatusUnknown
		case reorg.IsEVMTxNotFoundErr(txErr):
			// only definitive once the node has the observed block, a lagging node
			// doesn't know the tx yet
			if _, err = e.getHeader(item.BlockHeight); err != nil {
				return reorg.TxStatusUnknown
			}
			return reorg.TxStatusErrata
		default:
			e.logger.Warn().Err(txErr).Msgf("fail to check tx: %s; holding observation", item.Tx)
			return reorg.TxStatusUnknown
		}
	}
	if receipt == nil || receipt.BlockNumber == nil {
		return reorg.TxStatusUnknown
	}
	if receipt.BlockNumber.Int64() != item.BlockHeight {
		// re-mined at another height, which the scanner observes on its own: safe only
		// while the ETH scanner keeps no seen-tx store, reprocessTxs rescans changed blocks
		e.logger.Warn().Msgf("tx: %s observed at height %d is now in block %d", item.Tx, item.BlockHeight, receipt.BlockNumber.Int64())
		return reorg.TxStatusErrata
	}
	header, err := e.getHeader(item.BlockHeight)
	if err != nil {
		e.logger.Warn().Err(err).Msgf("fail to get header at height %d; holding observation", item.BlockHeight)
		return reorg.TxStatusUnknown
	}
	if header.Hash() != receipt.BlockHash {
		// the node answered from two different forks, check again next round
		return reorg.TxStatusUnknown
	}
	return reorg.TxStatusConfirmed
}

func (e *ETHScanner) getReceipt(hash string) (*etypes.Receipt, error) {
	ctx, cancel := e.getContext()
	defer cancel()
	return e.client.TransactionReceipt(ctx, ecommon.HexToHash(hash))
}

func (e *ETHScanner) getHeader(height int64) (*etypes.Header, error) {
	ctx, cancel := e.getContext()
	defer cancel()
	return e.client.HeaderByNumber(ctx, big.NewInt(height))
}

func (e *ETHScanner) getBlock(height int64) (*etypes.Block, error) {
	ctx, cancel := e.getContext()
	defer cancel()
	return e.client.BlockByNumber(ctx, big.NewInt(height))
}

func (e *ETHScanner) getRPCBlock(height int64) (*etypes.Block, error) {
	block, err := e.getBlock(height)
	if err == ethereum.NotFound {
		return nil, btypes.ErrUnavailableBlock
	}
	if err != nil {
		return nil, fmt.Errorf("fail to fetch block: %w", err)
	}
	return block, nil
}

func (e *ETHScanner) getDecimals(token string) (uint64, error) {
	if IsETH(token) {
		return defaultDecimals, nil
	}
	to := ecommon.HexToAddress(token)
	input, err := e.erc20ABI.Pack(decimalMethod)
	if err != nil {
		return defaultDecimals, fmt.Errorf("fail to pack decimal method: %w", err)
	}
	ctx, cancel := e.getContext()
	defer cancel()
	res, err := e.client.CallContract(ctx, ethereum.CallMsg{
		To:   &to,
		Data: input,
	}, nil)
	if err != nil {
		return defaultDecimals, fmt.Errorf("fail to call smart contract get decimals: %w", err)
	}
	output, err := e.erc20ABI.Unpack(decimalMethod, res)
	if err != nil {
		return defaultDecimals, fmt.Errorf("fail to unpack decimal method call result: %w", err)
	}
	switch output[0].(type) {
	case uint8:
		decimals, ok := abi.ConvertType(output[0], new(uint8)).(*uint8)
		if !ok {
			return defaultDecimals, fmt.Errorf("dev error: fail to cast uint8")
		}
		return uint64(*decimals), nil
	case *big.Int:
		decimals, ok := abi.ConvertType(output[0], new(*big.Int)).(*big.Int)
		if !ok {
			return defaultDecimals, fmt.Errorf("dev error: fail to cast big.Int")
		}
		return decimals.Uint64(), nil
	}
	return defaultDecimals, fmt.Errorf("%s is %T fail to parse it", output[0], output[0])
}

// Remove the characters NewSymbol rejects ("+", and "*"/"#" written into the
// token meta cache by older bifrosts) and the ones the asset string reserves
// ("." and "-"), so the asset of any whitelisted token parses (THORNode
// 89c6fc0f64). Mapping "." and "-" to "*" and "#" produced symbols NewSymbol
// rejects, so such a token could never be credited.
var symbolReplacer = strings.NewReplacer(".", "", "-", "", "+", "", "*", "", "#", "", `\u0000`, "", "\u0000", "")

func sanitiseSymbol(symbol string) string {
	return symbolReplacer.Replace(symbol)
}

func (e *ETHScanner) getSymbol(token string) (string, error) {
	if IsETH(token) {
		return "ETH", nil
	}
	to := ecommon.HexToAddress(token)
	input, err := e.erc20ABI.Pack(symbolMethod)
	if err != nil {
		return "", nil
	}
	ctx, cancel := e.getContext()
	defer cancel()
	res, err := e.client.CallContract(ctx, ethereum.CallMsg{
		To:   &to,
		Data: input,
	}, nil)
	if err != nil {
		return "", fmt.Errorf("fail to call to smart contract and get symbol: %w", err)
	}
	var symbol string
	output, err := e.erc20ABI.Unpack(symbolMethod, res)
	if err != nil {
		symbol = string(res)
		e.logger.Err(err).Msgf("fail to unpack symbol method call,token address: %s , symbol: %s", token, symbol)
		return sanitiseSymbol(symbol), nil
	}
	// nolint
	symbol = *abi.ConvertType(output[0], new(string)).(*string)
	return sanitiseSymbol(symbol), nil
}

// isToValidContractAddress this method make sure the transaction to address is to BASEChain router or a whitelist address
func (e *ETHScanner) isToValidContractAddress(addr *ecommon.Address, includeWhiteList bool) bool {
	// get the smart contract used by thornode
	contractAddresses := e.pubkeyMgr.GetContracts(common.ETHChain)
	if includeWhiteList || useWhitelistSmartContract {
		contractAddresses = append(contractAddresses, whitelistSmartContractAddress...)
	}
	// combine the whitelist smart contract address
	for _, item := range contractAddresses {
		if strings.EqualFold(item.String(), addr.String()) {
			return true
		}
	}
	return false
}

func (e *ETHScanner) getTokenMeta(token string) (types.TokenMeta, error) {
	tokenMeta, err := e.tokens.GetTokenMeta(token)
	if err != nil {
		return types.TokenMeta{}, fmt.Errorf("fail to get token meta: %w", err)
	}
	listed, isWhiteListToken := evm.FindListedToken(e.whitelistTokens, token)
	// a cached entry whose decimals disagree with the token list (e.g. a failed
	// decimals() lookup cached as 18 by an older bifrost) is corrected
	if !tokenMeta.IsEmpty() && isWhiteListToken && listed.Decimals > 0 && tokenMeta.Decimal != uint64(listed.Decimals) {
		e.logger.Warn().Str("token", token).Uint64("cached", tokenMeta.Decimal).Int("listed", listed.Decimals).Msg("cached token decimals differ from token list, correcting")
		tokenMeta.Decimal = uint64(listed.Decimals)
		if err = e.tokens.SaveTokenMeta(tokenMeta.Symbol, tokenMeta.Address, tokenMeta.Decimal); err != nil {
			return types.TokenMeta{}, fmt.Errorf("fail to save token meta: %w", err)
		}
	}
	if tokenMeta.IsEmpty() {
		if !isWhiteListToken {
			return types.TokenMeta{}, fmt.Errorf("token: %s is not whitelisted", token)
		}
		symbol, err := e.getSymbol(token)
		if err != nil {
			return types.TokenMeta{}, fmt.Errorf("fail to get symbol: %w", err)
		}
		// nothing is cached on failure: the next lookup retries instead of assuming 18
		decimals, err := evm.ResolveTokenDecimals(listed.Decimals, func() (uint64, error) { return e.getDecimals(token) }, e.logger.With().Str("token", token).Logger())
		if err != nil {
			return types.TokenMeta{}, err
		}
		e.logger.Info().Msgf("token:%s, decimals: %d", token, decimals)
		tokenMeta = types.NewTokenMeta(symbol, token, decimals)
		if err = e.tokens.SaveTokenMeta(symbol, token, decimals); err != nil {
			return types.TokenMeta{}, fmt.Errorf("fail to save token meta: %w", err)
		}
	}
	return tokenMeta, nil
}

// convertAmount will convert the amount to 1e8 , the decimals used by BASEChain
func (e *ETHScanner) convertAmount(token string, amt *big.Int) cosmos.Uint {
	if IsETH(token) {
		return cosmos.NewUintFromBigInt(amt).QuoUint64(common.One * 100)
	}
	decimals := uint64(defaultDecimals)
	tokenMeta, err := e.getTokenMeta(token)
	if err != nil {
		e.logger.Err(err).Msgf("fail to get token meta for token address: %s", token)
	}
	if !tokenMeta.IsEmpty() {
		decimals = tokenMeta.Decimal
	}
	if decimals != defaultDecimals {
		var value big.Int
		amt = amt.Mul(amt, value.Exp(big.NewInt(10), big.NewInt(defaultDecimals), nil))
		amt = amt.Div(amt, value.Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil))
	}
	return cosmos.NewUintFromBigInt(amt).QuoUint64(common.One * 100)
}

// return value 0 means use the default value which is common.BASEChainDecimals, use 1e8 as precision
func (e *ETHScanner) getTokenDecimalsForBASEChain(token string) int64 {
	if IsETH(token) {
		return 0
	}
	tokenMeta, err := e.getTokenMeta(token)
	if err != nil {
		e.logger.Err(err).Msgf("fail to get token meta for token address: %s", token)
	}
	if tokenMeta.IsEmpty() {
		return 0
	}
	// when the token's precision is more than BASEChain , that's fine , just use BASEChainDecimals
	if tokenMeta.Decimal >= common.BASEChainDecimals {
		return 0
	}
	return int64(tokenMeta.Decimal)
}

func (e *ETHScanner) getAssetFromTokenAddress(token string) (common.Asset, error) {
	if IsETH(token) {
		return common.ETHAsset, nil
	}
	tokenMeta, err := e.getTokenMeta(token)
	if err != nil {
		return common.EmptyAsset, fmt.Errorf("fail to get token meta: %w", err)
	}
	if tokenMeta.IsEmpty() {
		return common.EmptyAsset, fmt.Errorf("token metadata is empty")
	}
	// sanitise the cached symbol too: older bifrosts cached "*"/"#" substitutes
	return common.NewAsset(fmt.Sprintf("ETH.%s-%s", sanitiseSymbol(tokenMeta.Symbol), strings.ToUpper(tokenMeta.Address)))
}

// getTxInFromSmartContract returns txInItem
func (e *ETHScanner) getTxInFromSmartContract(tx *etypes.Transaction, receipt *etypes.Receipt, maxLogs int64) (*stypes.TxInItem, error) {
	e.logger.Debug().Msg("parse tx from smart contract")
	txInItem := &stypes.TxInItem{
		Tx: tx.Hash().Hex()[2:],
	}
	sender, err := e.eipSigner.Sender(tx)
	if err != nil {
		return nil, fmt.Errorf("fail to get sender: %w", err)
	}
	txInItem.Sender = strings.ToLower(sender.String())
	// 1 is Transaction success state
	if receipt.Status != 1 {
		e.logger.Info().Msgf("tx(%s) state: %d means failed , ignore", tx.Hash().String(), receipt.Status)
		return nil, nil
	}
	p := evm.NewSmartContractLogParser(e.isToValidContractAddress,
		e.getAssetFromTokenAddress,
		e.getTokenDecimalsForBASEChain,
		e.convertAmount,
		e.vaultABI,
		common.ETHAsset,
		maxLogs)
	version, err := e.bridge.GetMayachainVersion()
	if err != nil {
		return nil, evm.RetryBlockError("fail to get mayachain version: %v", err)
	}
	// A deposit that is dust in MAYAChain units adds no coin and no sender, so with
	// UseDepositSender it must not set the memo or the vault either.
	if evm.UseDepositSender(version) {
		p.IgnoreDustDeposits()
	}
	// txInItem will be changed in p.GetTxInItem function, so if the function return an error
	// txInItem should be abandoned
	isVaultTransfer, credited, depositRouters, err := p.GetTxInItemDeposits(receipt.Logs, txInItem)
	if err != nil {
		return nil, fmt.Errorf("fail to parse logs, err: %w", err)
	}
	if isVaultTransfer {
		contractAddresses := e.pubkeyMgr.GetContracts(common.ETHChain)
		isDirectlyToRouter := false
		for _, item := range contractAddresses {
			if strings.EqualFold(item.String(), tx.To().String()) {
				isDirectlyToRouter = true
				break
			}
		}
		if isDirectlyToRouter {
			// it is important to keep this part outside the above loop, as when we do router upgrade , which might generate multiple deposit event , along with tx that has eth value in it
			ethValue := cosmos.NewUintFromBigInt(tx.Value())
			if !ethValue.IsZero() {
				ethValue = e.convertAmount(ethToken, tx.Value())
				if txInItem.Coins.GetCoin(common.ETHAsset).IsEmpty() && !ethValue.IsZero() {
					txInItem.Coins = append(txInItem.Coins, common.NewCoin(common.ETHAsset, ethValue))
				}
			}
		}
	}
	// a deposit must come through the target vault's own router
	if err = evm.CheckDepositRouter(common.ETHChain, txInItem, depositRouters, e.pubkeyMgr); err != nil {
		e.logger.Warn().Err(err).Str("tx", txInItem.Tx).Str("sender", txInItem.Sender).Msg("deposit targets vault via wrong router, ignoring")
		return nil, nil
	}
	// Observed gas: legacy 10 gwei floor before 1.133, tx gas price from 1.133, receipt
	// effective gas price from 1.136; zero rounds up to one unit.
	txGasPrice := evm.ObservedTxGasPrice(tx, receipt, big.NewInt(tenGwei), version)
	e.logger.Debug().Msgf("tx: %s, gas price: %s, gas used: %d,receipt status:%d", txInItem.Tx, txGasPrice.String(), receipt.GasUsed, receipt.Status)
	txInItem.Gas = evm.MakeObservedEVMGas(common.ETHChain, txGasPrice, receipt.GasUsed)
	if txInItem.Coins.IsEmpty() {
		e.logger.Debug().Msgf("there is no coin in this tx, ignore, %+v", txInItem)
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
	e.logger.Debug().Msgf("tx in item: %+v", txInItem)
	return txInItem, nil
}

// isRouterAddress reports whether addr is a MAYAChain router, without the whitelisted
// aggregators.
func (e *ETHScanner) isRouterAddress(addr *ecommon.Address) bool {
	return e.isToValidContractAddress(addr, false)
}

func (e *ETHScanner) getTxInFromTransaction(tx *etypes.Transaction, receipt *etypes.Receipt) (*stypes.TxInItem, error) {
	txInItem := &stypes.TxInItem{
		Tx: tx.Hash().Hex()[2:],
	}
	asset := common.ETHAsset
	sender, err := e.eipSigner.Sender(tx)
	if err != nil {
		return nil, fmt.Errorf("fail to get sender: %w", err)
	}
	txInItem.Sender = strings.ToLower(sender.String())
	txInItem.To = strings.ToLower(tx.To().String())
	// this is native , thus memo is data field
	data := tx.Data()
	if len(data) > 0 {
		var memo []byte
		memo, err = hex.DecodeString(string(data))
		if err != nil {
			txInItem.Memo = string(data)
		} else {
			txInItem.Memo = string(memo)
		}
	}
	ethValue := e.convertAmount(ethToken, tx.Value())
	txInItem.Coins = append(txInItem.Coins, common.NewCoin(asset, ethValue))
	// TODO: remove version check after v118
	version, err := e.bridge.GetMayachainVersion()
	if err != nil {
		return nil, evm.RetryBlockError("fail to get mayachain version: %v", err)
	}
	// Observed gas: legacy 10 gwei floor before 1.133, tx gas price from 1.133, receipt
	// effective gas price from 1.136; zero rounds up to one unit.
	txGasPrice := evm.ObservedTxGasPrice(tx, receipt, big.NewInt(tenGwei), version)
	if version.GTE(semver.MustParse("1.118.0")) {
		txInItem.Gas = evm.MakeObservedEVMGas(common.ETHChain, txGasPrice, receipt.GasUsed)
	} else {
		txInItem.Gas = evm.MakeObservedEVMGas(common.ETHChain, txGasPrice, tx.Gas())
	}
	if txInItem.Coins.IsEmpty() {
		if txInItem.Sender == txInItem.To {
			// When the Sender and To is the same then there's no balance chance whatever the Coins,
			// and for Tx-received Valid() a non-zero Amount is needed to observe
			// the transaction fees (MAYAChain gas cost) of unstuck.go's cancel transactions.
			observableAmount := common.ETHChain.DustThreshold().Add(cosmos.OneUint()) // Adding 1 for if DustThreshold is 0.
			txInItem.Coins = common.NewCoins(common.NewCoin(common.ETHAsset, observableAmount))

			// remove the outbound from signer cache so it can be re-attempted
			if e.signerCacheManager != nil {
				e.signerCacheManager.RemoveSigned(tx.Hash().Hex())
			}
		} else {
			e.logger.Debug().Msgf("there is no coin in this tx, ignore, %+v", txInItem)
			return nil, nil
		}
	}
	return txInItem, nil
}

func (e *ETHScanner) fromTxToTxIn(block *etypes.Block, tx *etypes.Transaction) (*stypes.TxInItem, error) {
	if tx == nil || tx.To() == nil {
		return nil, nil
	}
	// a transaction mined in block always has a receipt: a missing (not found) or
	// mismatched one fails the block so it is retried, instead of dropping the tx
	receipt, err := e.getReceipt(tx.Hash().Hex())
	if err != nil {
		return nil, evm.RetryBlockError("fail to get transaction receipt of %s: %v", tx.Hash(), err)
	}
	if err = evm.CheckReceipt(common.ETHChain, block, tx, receipt); err != nil {
		return nil, err
	}
	if receipt.Status != 1 {
		// a transaction that is failed
		// remove the Signer cache , so the tx out item can be retried
		if e.signerCacheManager != nil {
			e.signerCacheManager.RemoveSigned(tx.Hash().String())
		}
		e.logger.Debug().Msgf("tx(%s) state: %d means failed , ignore", tx.Hash().String(), receipt.Status)
		return e.getTxInFromFailedTransaction(tx, receipt)
	}

	disableWhitelist, err := e.bridge.GetMimir(constants.EVMDisableContractWhitelist.String())
	if err != nil {
		e.logger.Err(err).Msgf("fail to get %s", constants.EVMDisableContractWhitelist.String())
		disableWhitelist = 0
	}

	if disableWhitelist == 1 {
		// parse tx without whitelist
		destination := tx.To()
		isToVault, _ := e.pubkeyMgr.IsValidPoolAddress(destination.String(), common.ETHChain)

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
	if isToVault, _ := e.pubkeyMgr.IsValidPoolAddress(tx.To().String(), common.ETHChain); isToVault || e.isFromVault(tx) {
		return e.getTxInFromTransaction(tx, receipt)
	}
	return nil, nil
}

// isFromVault reports whether tx was sent by a vault. A tx whose sender cannot be
// recovered is treated as not from a vault, so it is ignored.
func (e *ETHScanner) isFromVault(tx *etypes.Transaction) bool {
	sender, err := e.eipSigner.Sender(tx)
	if err != nil {
		return false
	}
	ok, _ := e.pubkeyMgr.IsValidPoolAddress(sender.String(), common.ETHChain)
	return ok
}

// getTxInFromFailedTransaction when a transaction failed due to out of gas, this method will check whether the transaction is an outbound
// it fake a txInItem if the failed transaction is an outbound , and report it back to THORNode , thus the gas fee can be subsidised
// need to know that this will also cause the yggdrasil / asgard that send out the outbound to be slashed 1.5x gas
// it is for security purpose
func (e *ETHScanner) getTxInFromFailedTransaction(tx *etypes.Transaction, receipt *etypes.Receipt) (*stypes.TxInItem, error) {
	if receipt.Status == 1 {
		e.logger.Info().Str("hash", tx.Hash().String()).Msg("success transaction should not get into getTxInFromFailedTransaction")
		return nil, nil
	}
	fromAddr, err := e.eipSigner.Sender(tx)
	if err != nil {
		e.logger.Err(err).Msg("fail to get from address")
		return nil, nil
	}
	ok, cif := e.pubkeyMgr.IsValidPoolAddress(fromAddr.String(), common.ETHChain)
	if !ok || cif.IsEmpty() {
		return nil, nil
	}
	txHash := tx.Hash().Hex()[2:]

	// TODO: remove version check after v118
	version, err := e.bridge.GetMayachainVersion()
	if err != nil {
		// fail the block so it is retried: returning nothing would drop the
		// vault's gas spend for this failed outbound on this node for good
		return nil, evm.RetryBlockError("fail to get mayachain version: %v", err)
	}
	// Observed gas: legacy 10 gwei floor before 1.133, tx gas price from 1.133, receipt
	// effective gas price from 1.136; zero rounds up to one unit.
	txGasPrice := evm.ObservedTxGasPrice(tx, receipt, big.NewInt(tenGwei), version)
	if version.GTE(semver.MustParse("1.118.0")) {
		return &stypes.TxInItem{
			Tx:     txHash,
			Memo:   memo.NewOutboundMemo(common.TxID(txHash)).String(),
			Sender: strings.ToLower(fromAddr.String()),
			To:     strings.ToLower(tx.To().String()),
			Coins:  common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(1))),
			Gas:    evm.MakeObservedEVMGas(common.ETHChain, txGasPrice, receipt.GasUsed),
		}, nil
	} else {
		return &stypes.TxInItem{
			Tx:     txHash,
			Memo:   memo.NewOutboundMemo(common.TxID(txHash)).String(),
			Sender: strings.ToLower(fromAddr.String()),
			To:     strings.ToLower(tx.To().String()),
			Coins:  common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(1))),
			Gas:    evm.MakeObservedEVMGas(common.ETHChain, txGasPrice, tx.Gas()),
		}, nil
	}
}
