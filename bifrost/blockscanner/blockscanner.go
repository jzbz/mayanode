package blockscanner

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	stypes "gitlab.com/mayachain/mayanode/bifrost/exinfo"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
)

// BlockScannerFetcher define the methods a block scanner need to implement
type BlockScannerFetcher interface {
	// FetchMemPool scan the mempool
	FetchMemPool(height int64) (types.TxIn, error)
	// FetchTxs scan block with the given height
	FetchTxs(fetchHeight, chainHeight int64) (types.TxIn, error)
	// GetHeight return current block height
	GetHeight() (int64, error)
	// GetNetworkFee returns current network fee details
	GetNetworkFee() (transactionSize, transactionFeeRate uint64)
}

type Block struct {
	Height int64
	Txs    []string
}

// BlockScanner is used to discover block height
type BlockScanner struct {
	cfg              config.BifrostBlockScannerConfiguration
	logger           zerolog.Logger
	wg               *sync.WaitGroup
	scanChan         chan int64
	stopChan         chan struct{}
	scannerStorage   ScannerStorage
	metrics          *metrics.Metrics
	previousBlock    int64
	localRetryHeight int64
	localRetryCount  uint64
	globalTxsQueue   chan types.TxIn
	exInfoDispatcher stypes.ExInfoDispatcher
	errorCounter     *prometheus.CounterVec
	mayachainBridge  mayaclient.MayachainBridge
	chainScanner     BlockScannerFetcher
	healthy          *atomic.Bool
}

// NewBlockScanner create a new instance of BlockScanner
func NewBlockScanner(cfg config.BifrostBlockScannerConfiguration, scannerStorage ScannerStorage, m *metrics.Metrics, mayachainBridge mayaclient.MayachainBridge, chainScanner BlockScannerFetcher) (*BlockScanner, error) {
	var err error
	if scannerStorage == nil {
		return nil, errors.New("scannerStorage is nil")
	}
	if m == nil {
		return nil, errors.New("metrics instance is nil")
	}
	if mayachainBridge == nil {
		return nil, errors.New("thorchain bridge is nil")
	}

	logger := log.Logger.With().Str("module", "blockscanner").Str("chain", cfg.ChainID.String()).Logger()
	scanner := &BlockScanner{
		cfg:             cfg,
		logger:          logger,
		wg:              &sync.WaitGroup{},
		stopChan:        make(chan struct{}),
		scanChan:        make(chan int64),
		scannerStorage:  scannerStorage,
		metrics:         m,
		errorCounter:    m.GetCounterVec(metrics.CommonBlockScannerError),
		mayachainBridge: mayachainBridge,
		chainScanner:    chainScanner,
		healthy:         &atomic.Bool{},
	}

	scanner.previousBlock, err = scanner.FetchLastHeight()
	logger.Info().Int64("block height", scanner.previousBlock).Msg("block scanner last fetch height")
	return scanner, err
}

// IsHealthy return if the block scanner is healthy or not
func (b *BlockScanner) IsHealthy() bool {
	return b.healthy.Load()
}

func (b *BlockScanner) PreviousHeight() int64 {
	return atomic.LoadInt64(&b.previousBlock)
}

// GetMessages return the channel
func (b *BlockScanner) GetMessages() <-chan int64 {
	return b.scanChan
}

// Start block scanner
func (b *BlockScanner) Start(globalTxsQueue chan types.TxIn, exInfoDispatcher stypes.ExInfoDispatcher) {
	b.globalTxsQueue = globalTxsQueue
	b.exInfoDispatcher = exInfoDispatcher
	currentPos, err := b.scannerStorage.GetScanPos()
	if err != nil {
		b.logger.Error().Err(err).Msgf("fail to get current block scan pos, %s will start from %d", b.cfg.ChainID, b.previousBlock)
	} else if currentPos > b.previousBlock {
		b.previousBlock = currentPos
	}
	b.wg.Add(2)
	go b.scanBlocks()
	go b.scanMempool()
}

func (b *BlockScanner) scanMempool() {
	b.logger.Debug().Msg("start to scan mempool")
	defer b.logger.Debug().Msg("stop scan mempool")
	defer b.wg.Done()

	for {
		select {
		case <-b.stopChan:
			return
		default:
			// a chain the network has not activated is not scanned at all
			if !b.isChainActivated() {
				time.Sleep(constants.MayachainBlockTime)
				continue
			}
			// mempool scan will continue even the chain get halted , thus the network can still aware of outbound transaction
			// during chain halt
			preBlockHeight := atomic.LoadInt64(&b.previousBlock)
			currentBlock := preBlockHeight + 1
			txInMemPool, err := b.chainScanner.FetchMemPool(currentBlock)
			if err != nil {
				b.logger.Error().Err(err).Msg("fail to fetch MemPool")
			}
			if len(txInMemPool.TxArray) > 0 {
				select {
				case <-b.stopChan:
					return
				case b.globalTxsQueue <- txInMemPool:
				}
			} else {
				// nothing in the mempool or for some chain like BNB & ETH, which doesn't need to scan
				// mempool , back off here
				sleep := constants.MayachainBlockTime
				// Dash mocknet blocks can be mined every second; poll faster so InstantSend-locked
				// txs don't get mined out of the mempool before the next scan.
				if common.CurrentChainNetwork == common.MockNet && b.cfg.ChainID.Equals(common.DASHChain) {
					sleep = 250 * time.Millisecond
				}
				time.Sleep(sleep)
			}
		}
	}
}

// isChainActivated reports whether the network has activated the chain; until
// it has, the chain is not scanned at all (blocks or mempool) and the scan
// position does not advance. Fails closed when the version cannot be read.
func (b *BlockScanner) isChainActivated() bool {
	return isChainActivated(b.cfg.ChainID, b.mayachainBridge, b.logger)
}

// Checks current mimir settings to determine if the current chain is paused
// either globally or specifically
func (b *BlockScanner) isChainPaused() bool {
	return IsChainPaused(b.cfg.ChainID, b.mayachainBridge, b.logger)
}

func isChainActivated(chain common.Chain, bridge mayaclient.MayachainBridge, logger zerolog.Logger) bool {
	activated, err := mayaclient.IsChainActivated(bridge, chain)
	if err != nil {
		logger.Error().Err(err).Msg("fail to check chain activation, treating chain as paused")
		return false
	}
	if !activated {
		logger.Debug().Msg("chain not activated on MAYAChain, treating chain as paused")
	}
	return activated
}

// IsChainPaused reports whether bifrost must not scan the chain: the chain is
// not activated on MAYAChain yet (or its activation cannot be checked), or it
// is halted by mimir (Halt<chain>Chain, SolvencyHalt<chain>Chain,
// HaltChainGlobal, NodePauseChainGlobal). Chain clients with their own scanner
// (e.g. Solana) call it before every scan.
func IsChainPaused(chain common.Chain, bridge mayaclient.MayachainBridge, logger zerolog.Logger) bool {
	if !isChainActivated(chain, bridge, logger) {
		return true
	}

	var haltHeight, solvencyHaltHeight, nodeHaltHeight, thorHeight int64

	// Check if chain has been halted via mimir
	haltHeight, err := bridge.GetMimir(fmt.Sprintf("Halt%sChain", chain))
	if err != nil {
		logger.Error().Err(err).Msgf("fail to get mimir setting %s", fmt.Sprintf("Halt%sChain", chain))
	}
	// Check if chain has been halted by auto solvency checks
	solvencyHaltHeight, err = bridge.GetMimir(fmt.Sprintf("SolvencyHalt%sChain", chain))
	if err != nil {
		logger.Error().Err(err).Msgf("fail to get mimir %s", fmt.Sprintf("SolvencyHalt%sChain", chain))
	}
	// Check if all chains halted globally
	globalHaltHeight, err := bridge.GetMimir("HaltChainGlobal")
	if err != nil {
		logger.Error().Err(err).Msg("fail to get mimir setting HaltChainGlobal")
	}
	if globalHaltHeight > haltHeight {
		haltHeight = globalHaltHeight
	}
	// Check if a node paused all chains
	nodeHaltHeight, err = bridge.GetMimir("NodePauseChainGlobal")
	if err != nil {
		logger.Error().Err(err).Msg("fail to get mimir setting NodePauseChainGlobal")
	}
	thorHeight, err = bridge.GetBlockHeight()
	if err != nil {
		logger.Error().Err(err).Msg("fail to get BASEChain block height")
	}

	if nodeHaltHeight > 0 && thorHeight < nodeHaltHeight {
		haltHeight = 1
	}

	return (haltHeight > 0 && thorHeight > haltHeight) || (solvencyHaltHeight > 0 && thorHeight > solvencyHaltHeight)
}

// scanBlocks
func (b *BlockScanner) scanBlocks() {
	b.logger.Debug().Stringer("chain", b.cfg.ChainID).Msg("start to scan blocks")
	defer b.logger.Debug().Stringer("chain", b.cfg.ChainID).Msg("stop scan blocks")
	defer b.wg.Done()

	lastMimirCheck := time.Now().Add(-constants.MayachainBlockTime)
	isChainPaused := false

	// start up to grab those blocks
	for {
		select {
		case <-b.stopChan:
			return
		default:
			preBlockHeight := atomic.LoadInt64(&b.previousBlock)
			currentBlock := preBlockHeight + 1
			// check if mimir has disabled this chain
			if time.Since(lastMimirCheck) >= constants.MayachainBlockTime {
				isChainPaused = b.isChainPaused()
				lastMimirCheck = time.Now()
			}

			// Chain is paused, mark as unhealthy
			if isChainPaused {
				b.healthy.Store(false)
				time.Sleep(constants.MayachainBlockTime)
				continue
			}

			chainHeight, err := b.chainScanner.GetHeight()
			if err != nil {
				b.logger.Error().Err(err).Msg("fail to get chain block height")
				time.Sleep(b.cfg.BlockHeightDiscoverBackoff)
				continue
			}
			if chainHeight < currentBlock {
				b.logger.Debug().Msgf("chain height %d is less than current block %d", chainHeight, currentBlock)
				time.Sleep(b.cfg.BlockHeightDiscoverBackoff)
				continue
			}
			txIn, err := b.chainScanner.FetchTxs(currentBlock, chainHeight)
			if err != nil {
				if errors.Is(err, btypes.ErrBlockScanInProgress) {
					// Progress is local and persisted. Keep signing health tied to the last
					// completed height, never merely to the block currently being processed.
					b.updateScanHealth(chainHeight, preBlockHeight)
					if b.localRetryHeight != currentBlock {
						b.localRetryHeight = currentBlock
						b.localRetryCount = 0
					}
					b.localRetryCount++
					if b.localRetryCount == 1 || b.localRetryCount%100 == 0 {
						b.logger.Warn().Int64("block height", currentBlock).Uint64("retry slices", b.localRetryCount).Msg("block scan yielded after bounded local work")
					}
					timer := time.NewTimer(100 * time.Millisecond)
					select {
					case <-b.stopChan:
						timer.Stop()
						return
					case <-timer.C:
					}
					continue
				}
				if btypes.IsRetryableBlockScanError(err) {
					// Retryable transaction lookups can represent real deposits that
					// must not be skipped. Keep the completed-height cursor unchanged,
					// but cap RPC retry frequency and make the degraded scan visible.
					b.logger.Warn().Err(err).Int64("block height", currentBlock).Msg("retryable block scan error; retrying after bounded backoff")
					b.healthy.Store(false)
					delay := b.cfg.BlockHeightDiscoverBackoff
					if delay <= 0 || delay > 5*time.Second {
						delay = 5 * time.Second
					}
					timer := time.NewTimer(delay)
					select {
					case <-b.stopChan:
						timer.Stop()
						return
					case <-timer.C:
					}
					continue
				}
				// This height is at or below the reported tip but was not scanned (a
				// missing receipt, say). Retrying it must not keep the signing health
				// of an earlier block: the scanner no longer observes new transactions.
				// An unavailable block is expected and retried quietly, never skipped.
				b.healthy.Store(false)
				if !errors.Is(err, btypes.ErrUnavailableBlock) {
					b.logger.Error().Err(err).Int64("block height", currentBlock).Msg("fail to get RPCBlock")
				}
				time.Sleep(b.cfg.BlockHeightDiscoverBackoff)
				continue
			}

			// health reflects this block before the network fee check reads it
			b.updateScanHealth(chainHeight, currentBlock)

			ms := b.cfg.ChainID.ApproximateBlockMilliseconds()
			if ms == 0 {
				b.logger.Error().Str("chain", b.cfg.ChainID.String()).Msg("ApproximateBlockMilliseconds returned 0, cannot calculate network fee cadence")
			} else if currentBlock%networkFeeCheckBlocks(ms) == 0 {
				b.updateStaleNetworkFee(currentBlock)
			}

			// determine how often we print a info log line for scanner
			// progress. General goal is about once per minute
			// commented out to reduce log spam caused by extremely short XRD block time in regtest
			// enable this one , so we could see how far it is behind
			// if currentBlock%mod == 0 || !b.healthy.Load() {
			// 	b.logger.Info().Int64("block height", currentBlock).Int("txs", len(txIn.TxArray)).Msg("scan block")
			// }
			atomic.AddInt64(&b.previousBlock, 1)
			b.localRetryHeight = 0
			b.localRetryCount = 0

			// commented out to reduce log spam caused by extremely short XRD block time in regtest
			// b.logger.Debug().Msgf("the gap is %d , healthy: %+v", chainHeight-currentBlock, b.healthy)

			b.metrics.GetCounter(metrics.TotalBlockScanned).Inc()
			if len(txIn.TxArray) > 0 {
				select {
				case <-b.stopChan:
					return
				case b.globalTxsQueue <- txIn:
				}
			}
			if err := b.persistScanPositionAndDispatchReporter(currentBlock, chainHeight); err != nil {
				b.logger.Error().Err(err).Msg("fail to save block scan pos")
				// alert!!
				continue
			}
		}
	}
}

// persistScanPositionAndDispatchReporter makes reporter work conditional on the
// scanned block being durable. A persistence failure must not enqueue ExInfo
// for a block the scanner has not committed.
func (b *BlockScanner) persistScanPositionAndDispatchReporter(currentBlock, chainHeight int64) error {
	if err := b.scannerStorage.SetScanPos(currentBlock); err != nil {
		return err
	}
	b.dispatchReporter(currentBlock, chainHeight)
	return nil
}

// dispatchReporter skips blocks already known to be stale during catch-up. The
// reporter rechecks the chain tip when the queued task is processed.
func (b *BlockScanner) dispatchReporter(currentBlock, chainHeight int64) {
	if b.exInfoDispatcher == nil || chainHeight-currentBlock > b.cfg.ObservationFlexibilityBlocks {
		return
	}
	b.exInfoDispatcher.Process(b.cfg.ChainID, currentBlock)
}

// networkFeeCheckBlocks is how many blocks of blockMs apart the scanner compares
// the MAYANode network fee with its own and rebroadcasts a stale one: about once
// per hour (THORNode 1df4d86490; it was once per day, so a fee vote that missed
// consensus could leave MAYAChain on a stale fee for up to 24 hours).
func networkFeeCheckBlocks(blockMs int64) int64 {
	return (networkFeeCheckInterval.Milliseconds() + blockMs - 1) / blockMs
}

const networkFeeCheckInterval = time.Hour

// updateStaleNetworkFee broadcasts a network fee observation if the local scanner fee
// does not match the fee published to MAYANode. This can be called periodically to
// ensure fee changes find consensus despite raciness on the observation height.
func (b *BlockScanner) updateStaleNetworkFee(currentBlock int64) {
	// Only broadcast MsgNetworkFee if the chain isn't MAYAChain
	// and the scanner is healthy.
	if b.cfg.ChainID.Equals(common.BASEChain) || !b.healthy.Load() {
		return
	}

	transactionSize, transactionFeeRate := b.chainScanner.GetNetworkFee()
	mayaTransactionSize, mayaTransactionFeeRate, err := b.mayachainBridge.GetNetworkFee(b.cfg.ChainID)
	if err != nil {
		b.logger.Error().Err(err).Msg("fail to get mayanode network fee")
		return
	}
	// Do not broadcast a regularly-timed network fee if the MAYANode network fee is already consistent with the scanner's.
	if mayaTransactionSize == transactionSize && mayaTransactionFeeRate == transactionFeeRate {
		return
	}

	feeTxID, err := b.mayachainBridge.PostNetworkFee(currentBlock, b.cfg.ChainID, transactionSize, transactionFeeRate)
	if err != nil {
		b.logger.Error().Err(err).Msg("fail to send timed chain network fee to MAYAChain")
		return
	}

	b.logger.Info().
		Str("tx", feeTxID.String()).
		Int64("height", currentBlock).
		Uint64("size", transactionSize).
		Uint64("rate", transactionFeeRate).
		Msg("sent timed network fee to MAYAChain")
}

// FetchLastHeight determines the height to start scanning:
//  1. Use the config start height if set.
//  2. If last consensus inbound height (lastblock) is available:
//     a) Use local scanner storage height if available, up to the max lag from lastblock.
//     b) Otherwise, use lastblock.
//  3. Otherwise, use local scanner storage height if available.
//  4. Otherwise, use the last height from the chain itself.
func (b *BlockScanner) FetchLastHeight() (int64, error) {
	// get scanner storage height
	currentPos, _ := b.scannerStorage.GetScanPos() // ignore error

	// 1. Use the config start height if set.
	if b.cfg.StartBlockHeight > 0 {
		return b.cfg.StartBlockHeight, nil
	}

	// wait for thorchain to be caught up first
	if err := b.mayachainBridge.WaitToCatchUp(); err != nil {
		return 0, err
	}

	if b.mayachainBridge != nil {
		var height int64
		if b.cfg.ChainID.Equals(common.BASEChain) {
			height, _ = b.mayachainBridge.GetBlockHeight()
		} else {
			height, _ = b.mayachainBridge.GetLastObservedInHeight(b.cfg.ChainID)
		}
		if height > 0 {

			// 2.a) Use local scanner storage height if available, up to the max lag from lastblock.
			if currentPos > 0 {
				// calculate the max lag
				maxLagBlocks := b.cfg.MaxResumeBlockLag.Milliseconds() / b.cfg.ChainID.ApproximateBlockMilliseconds()

				// return the position up to the max block lag behind the consensus height
				if height <= currentPos+maxLagBlocks {
					return currentPos, nil
				} else {
					return height - maxLagBlocks, nil
				}
			}

			// 2.b) Otherwise, use lastblock.
			return height, nil
		}
	}

	//  3. Otherwise, use local scanner storage height if available.
	if currentPos > 0 {
		return currentPos, nil
	}

	//  4. Otherwise, use the last height from the chain itself.
	return b.chainScanner.GetHeight()
}

func (b *BlockScanner) Stop() {
	b.logger.Debug().Msg("receive stop request")
	defer b.logger.Debug().Msg("common block scanner stopped")
	close(b.stopChan)
	b.wg.Wait()
}

// updateScanHealth uses completed progress and the existing lag policy for both
// successful scans and resumable local work. Falling behind still stops signing.
func (b *BlockScanner) updateScanHealth(chainHeight, scannedHeight int64) {
	ms := b.cfg.ChainID.ApproximateBlockMilliseconds()
	lagDuration := time.Duration((chainHeight-scannedHeight)*ms) * time.Millisecond
	b.healthy.Store(chainHeight-scannedHeight <= 3 || lagDuration < b.cfg.MaxHealthyLag)
}
