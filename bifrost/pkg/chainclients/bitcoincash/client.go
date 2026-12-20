package bitcoincash

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync"
	stdsync "sync/atomic"
	"time"

	"github.com/btcsuite/btcd/btcjson"
	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/gcash/bchd/bchec"
	"github.com/gcash/bchd/chaincfg/chainhash"
	"github.com/gcash/bchutil"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"go.uber.org/atomic"

	tssp "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/tss"
	txscript "gitlab.com/mayachain/mayanode/bifrost/txscript/bchd-txscript"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	baseutxorpc "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/utxo/rpc"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	bbtypes "gitlab.com/mayachain/mayanode/bifrost/exinfo"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	mtypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

const (
	MaximumConfirmation = 99999999
	// EstimateAverageTxSize is the transaction size posted with the network fee.
	// P2PKH inputs are about 148 bytes (BTC P2WPKH inputs are 68 vbytes), so a
	// BCH outbound with a few inputs, change and a memo stays below 1500 bytes.
	EstimateAverageTxSize = 1500
	// EstimatedFeeRate is the fee rate (sats per byte) used before the first
	// network fee is computed.
	EstimatedFeeRate = 1

	// defaultMinConfirmations is the confirmation floor used when the config
	// leaves bifrost.chains.bch.min_confirmations unset.
	defaultMinConfirmations = 6
	// defaultMinSatsPerByte / defaultMaxSatsPerByte clamp the network fee rate
	// when the config leaves min/max_sats_per_byte unset. The floor is 2, as
	// THORNode's BCH min_sats_per_vbyte: at 1, MAYAChain's MaxGas (the rate
	// times 3/2, rounded down, for 1500 bytes) is 1500 sats, below the 1
	// sat/byte relay minimum of a ten-input outbound (about 1630 bytes).
	defaultMinSatsPerByte = 2
	defaultMaxSatsPerByte = 50
	// defaultRPCTimeout bounds each RPC call when the config sets no timeout.
	// Verbose getblock of a large block is slow, so it is generous.
	defaultRPCTimeout = 2 * time.Minute
	rpcMaxRetries     = 10
	// maxMempoolScanPerTry bounds the mempool txs looked up per scan, as the
	// BTC client's MaxMempoolScanPerTry.
	maxMempoolScanPerTry = 500
	// defaultConfirmationLookupTimeout bounds how long CheckObservationFinality
	// waits for the node. The observer calls it under the lock it holds for
	// the decks of every chain, and an RPC call can take rpcMaxRetries times
	// the RPC timeout. A lookup that finishes later is kept for the next
	// call, so the timeout bounds the lock hold, not the node's answer time.
	defaultConfirmationLookupTimeout = time.Second
	// unprovenTxGraceBlocks is how many scanner heights after an observed tx
	// with no known block is first found in neither the chain nor the
	// mempool a lookup must still find it so before it is dropped (see
	// observationFinality).
	unprovenTxGraceBlocks = 2

	// metric labels
	metricTokenOutputIgnored = "cashtoken_output_ignored"
	metricTokenUTXOExcluded  = "cashtoken_utxo_excluded" //nolint:gosec // G101: metric label, not a credential
	metricMemoNonPrintable   = "memo_non_printable"
	// metricKeysignPartyNotFormed counts outbounds whose unsigned tx was
	// discarded because the keysign party never formed.
	metricKeysignPartyNotFormed = "keysign_party_not_formed"
)

// Client observes the Bitcoin Cash chain and signs and broadcasts its outbounds.
//
// It is a copy of the bitcoin client adapted to Bitcoin Cash: P2PKH vaults,
// SIGHASH_FORKID signatures (bchd-txscript), CashAddr without prefix,
// CashTokens outputs never credited and never spent, a confirmation count based
// on the block subsidy only with a configured floor, and a sender lookup only
// for transactions that can involve a vault.
type Client struct {
	logger                zerolog.Logger
	cfg                   config.BifrostChainConfiguration
	m                     *metrics.Metrics
	rpc                   *bchRPC
	chain                 common.Chain
	privateKey            *bchec.PrivateKey
	blockScanner          *blockscanner.BlockScanner
	temporalStorage       *utxo.TemporalStorage
	ksWrapper             *KeySignWrapper
	bridge                mayaclient.MayachainBridge
	globalTxsQueue        chan<- types.TxIn
	globalErrataQueue     chan<- types.ErrataBlock
	nodePubKey            common.PubKey
	currentBlockHeight    *atomic.Int64
	asgardCache           stdsync.Pointer[utxo.AsgardCache]
	asgardFetchFailedAt   stdsync.Int64 // unix nanos of the last failed refresh, 0 after a success
	minRelayFeeSats       stdsync.Uint64
	tssKeySigner          *tss.KeySign
	wg                    *sync.WaitGroup
	lastFeeRate           stdsync.Uint64
	signerLock            *sync.Mutex
	vaultLocks            map[string]*sync.Mutex
	consolidateInProgress *atomic.Bool
	tokenUTXOsSeen        sync.Map // "txid:vout" of the token UTXOs already logged and counted
	// blockMetaLock serialises the read-modify-write of block metas
	// (updateBlockMeta): the observer, the signer and the block scan update
	// them from different goroutines.
	blockMetaLock sync.Mutex
	// txBlockLock serialises the block scan's tracking of an observed tx and
	// of the block it found it in (temporalStorage TxBlock) with
	// dropGoneTx, which untracks a tx only while that block is the one it
	// checked.
	txBlockLock sync.Mutex
	// unprovenTxs are the observed txs that the node places neither in a
	// block of the active chain nor in the mempool, and that have no block
	// the scanner found them in (txid -> scanner height of the lookup that
	// first found them so); see observationFinality.
	unprovenTxs sync.Map
	// depthLookups are the finality lookups in flight or finished and not
	// claimed yet (txid -> *depthLookup), at most one per tx;
	// confirmationLookupTimeout bounds the wait for them
	depthLookups              sync.Map
	confirmationLookupTimeout time.Duration
	// reorgs counts the re-orgs the block scan found: the answer of a depth
	// lookup started before one is not used
	reorgs             stdsync.Uint64
	signerCacheManager *signercache.CacheManager
	stopchan           chan struct{}
}

// NewClient generates a new Client
func NewClient(thorKeys *mayaclient.Keys, cfg config.BifrostChainConfiguration, server *tssp.TssServer, bridge mayaclient.MayachainBridge, m *metrics.Metrics) (*Client, error) {
	logger := log.Logger.With().Str("module", "bitcoincash").Logger()
	timeout := cfg.BlockScanner.HTTPRequestTimeout
	if timeout <= 0 {
		timeout = defaultRPCTimeout
	}
	rpcClient, err := baseutxorpc.NewClient(cfg.RPCHost, cfg.UserName, cfg.Password, rpcMaxRetries, logger, timeout)
	if err != nil {
		return nil, fmt.Errorf("fail to create bitcoin cash rpc client: %w", err)
	}
	tssKm, err := tss.NewKeySign(server, bridge)
	if err != nil {
		return nil, fmt.Errorf("fail to create tss signer: %w", err)
	}
	thorPrivateKey, err := thorKeys.GetPrivateKey()
	if err != nil {
		return nil, fmt.Errorf("fail to get BASEChain private key: %w", err)
	}

	bchPrivateKey, err := getBCHPrivateKey(thorPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("fail to convert private key for BCH: %w", err)
	}
	ksWrapper, err := NewKeySignWrapper(bchPrivateKey, tssKm)
	if err != nil {
		return nil, fmt.Errorf("fail to create keysign wrapper: %w", err)
	}

	temp, err := codec.ToTmPubKeyInterface(thorPrivateKey.PubKey())
	if err != nil {
		return nil, fmt.Errorf("fail to get tm pub key: %w", err)
	}
	nodePubKey, err := common.NewPubKeyFromCrypto(temp)
	if err != nil {
		return nil, fmt.Errorf("fail to get the node pubkey: %w", err)
	}

	c := &Client{
		logger:                logger,
		cfg:                   cfg,
		m:                     m,
		chain:                 cfg.ChainID,
		rpc:                   &bchRPC{c: rpcClient},
		privateKey:            bchPrivateKey,
		ksWrapper:             ksWrapper,
		bridge:                bridge,
		nodePubKey:            nodePubKey,
		tssKeySigner:          tssKm,
		wg:                    &sync.WaitGroup{},
		signerLock:            &sync.Mutex{},
		vaultLocks:            make(map[string]*sync.Mutex),
		stopchan:              make(chan struct{}),
		consolidateInProgress: atomic.NewBool(false),
		currentBlockHeight:    atomic.NewInt64(0),

		confirmationLookupTimeout: defaultConfirmationLookupTimeout,
	}
	c.minRelayFeeSats.Store(1000) // relayfee in sats per kB: 1000 is the default
	// until the first block fee is read, within the configured bounds
	c.lastFeeRate.Store(c.networkFeeRate(EstimatedFeeRate))

	var path string // if not set later, will in memory storage
	if len(c.cfg.BlockScanner.DBPath) > 0 {
		path = fmt.Sprintf("%s/%s", c.cfg.BlockScanner.DBPath, c.cfg.BlockScanner.ChainID)
	}
	storage, err := blockscanner.NewBlockScannerStorage(path, c.cfg.ScannerLevelDB)
	if err != nil {
		return c, fmt.Errorf("fail to create blockscanner storage: %w", err)
	}

	c.blockScanner, err = blockscanner.NewBlockScanner(c.cfg.BlockScanner, storage, m, bridge, c)
	if err != nil {
		return c, fmt.Errorf("fail to create block scanner: %w", err)
	}

	c.temporalStorage, err = utxo.NewTemporalStorage(storage.GetInternalDb(), c.cfg.MempoolTxIDCacheSize)
	if err != nil {
		return c, fmt.Errorf("fail to create temporal storage: %w", err)
	}

	if err = c.registerAddressInWalletAsWatch(c.nodePubKey); err != nil {
		return nil, fmt.Errorf("fail to register (%s): %w", c.nodePubKey, err)
	}
	signerCacheManager, err := signercache.NewSignerCacheManager(storage.GetInternalDb())
	if err != nil {
		return nil, fmt.Errorf("fail to create signer cache manager,err: %w", err)
	}
	c.signerCacheManager = signerCacheManager
	c.updateNetworkInfo()
	return c, nil
}

// Start starts the block scanner
func (c *Client) Start(globalTxsQueue chan types.TxIn, globalErrataQueue chan types.ErrataBlock, exInfoDispatcher bbtypes.ExInfoDispatcher) {
	c.globalTxsQueue = globalTxsQueue
	c.globalErrataQueue = globalErrataQueue
	c.tssKeySigner.Start()
	c.blockScanner.Start(globalTxsQueue, exInfoDispatcher)
}

// Stop stops the block scanner
func (c *Client) Stop() {
	c.tssKeySigner.Stop()
	c.blockScanner.Stop()
	close(c.stopchan)
	// wait for consolidate utxo to exit
	c.wg.Wait()
}

// GetConfig - get the chain configuration
func (c *Client) GetConfig() config.BifrostChainConfiguration {
	return c.cfg
}

// GetChain returns BCH Chain
func (c *Client) GetChain() common.Chain {
	return common.BCHChain
}

// GetHeight returns current block height
func (c *Client) GetHeight() (int64, error) {
	return c.rpc.getBlockCount()
}

// GetNetworkFee returns current chain network fee according to Bifrost.
func (c *Client) GetNetworkFee() (transactionSize, transactionFeeRate uint64) {
	return EstimateAverageTxSize, c.lastFeeRate.Load()
}

// GetBlockScannerHeight returns blockscanner height
func (c *Client) GetBlockScannerHeight() (int64, error) {
	return c.blockScanner.PreviousHeight(), nil
}

func (c *Client) GetLatestTxForVault(vault string) (string, string, error) {
	lastObserved, err := c.signerCacheManager.GetLatestRecordedTx(types.InboundCacheKey(vault, c.GetChain().String()))
	if err != nil {
		return "", "", err
	}
	lastBroadCasted, err := c.signerCacheManager.GetLatestRecordedTx(types.BroadcastCacheKey(vault, c.GetChain().String()))
	return lastObserved, lastBroadCasted, err
}

func (c *Client) IsBlockScannerHealthy() bool {
	return c.blockScanner.IsHealthy()
}

// GetGasEstimateForSolvency returns gas estimate for solvency report
func (c *Client) GetGasEstimateForSolvency() cosmos.Uint {
	return cosmos.NewUint(3 * EstimateAverageTxSize * c.lastFeeRate.Load())
}

// GetAddress returns address from pubkey
func (c *Client) GetAddress(poolPubKey common.PubKey) string {
	addr, err := poolPubKey.GetAddress(common.BCHChain)
	if err != nil {
		c.logger.Error().Err(err).Str("pool_pub_key", poolPubKey.String()).Msg("fail to get pool address")
		return ""
	}
	return addr.String()
}

// minConfirmations is the confirmation floor for inbounds. It is part of every
// observation (it sets the finalise height), so it must be the same on every
// node.
func (c *Client) minConfirmations() int64 {
	if c.cfg.MinConfirmations > 0 {
		return c.cfg.MinConfirmations
	}
	return defaultMinConfirmations
}

func (c *Client) feeRateBounds() (uint64, uint64) {
	minRate := c.cfg.MinSatsPerByte
	if minRate == 0 {
		minRate = defaultMinSatsPerByte
	}
	maxRate := c.cfg.MaxSatsPerByte
	if maxRate == 0 {
		maxRate = defaultMaxSatsPerByte
	}
	if maxRate < minRate {
		maxRate = minRate
	}
	return minRate, maxRate
}

// getUTXOs returns the unspent outputs of the vault, without the outputs that
// carry CashTokens. Those are never credited and never spent: the vendored
// bchd-txscript cannot sign them (its sighash omits the token prefix), so one
// such input would make every transaction that selects it invalid.
func (c *Client) getUTXOs(minConfirm, maximumConfirm int, pkey common.PubKey) ([]unspentResult, error) {
	bchAddress, err := pkey.GetAddress(common.BCHChain)
	if err != nil {
		return nil, fmt.Errorf("fail to get BCH Address for pubkey(%s): %w", pkey, err)
	}
	if bchAddress.IsEmpty() {
		return nil, fmt.Errorf("no BCH address for pubkey(%s)", pkey)
	}
	unspent, err := c.rpc.listUnspent(minConfirm, maximumConfirm, bchAddress.String())
	if err != nil {
		return nil, err
	}
	result := make([]unspentResult, 0, len(unspent))
	for _, item := range unspent {
		if item.hasTokens() {
			// every call lists them again: log and count each one once
			if _, seen := c.tokenUTXOsSeen.LoadOrStore(fmt.Sprintf("%s:%d", item.TxID, item.Vout), struct{}{}); !seen {
				c.logger.Warn().Str("txid", item.TxID).Uint32("vout", item.Vout).Msg("vault UTXO carries CashTokens, excluded from spending and balance")
				c.incSignerError(metricTokenUTXOExcluded)
			}
			continue
		}
		result = append(result, item)
	}
	return result, nil
}

// GetAccount returns account with balance for an address
func (c *Client) GetAccount(pkey common.PubKey, height *big.Int) (common.Account, error) {
	if height != nil {
		c.logger.Error().Msg("height was provided but will be ignored")
	}

	acct := common.Account{}
	if pkey.IsEmpty() {
		return acct, errors.New("pubkey can't be empty")
	}
	utxos, err := c.getUTXOs(0, MaximumConfirmation, pkey)
	if err != nil {
		return acct, fmt.Errorf("fail to get UTXOs: %w", err)
	}
	var total uint64
	for _, item := range utxos {
		if !c.isValidUTXO(item.ScriptPubKey) {
			continue
		}
		if item.Confirmations == 0 {
			// pending tx in mempool, only count sends from asgard
			if !c.isSelfTransaction(item.TxID) && !c.isFromAsgard(item.TxID) {
				continue
			}
		}
		amt, err := toSats(item.Amount)
		if err != nil {
			return acct, fmt.Errorf("fail to convert amount of %s:%d: %w", item.TxID, item.Vout, err)
		}
		total += amt
	}
	return common.NewAccount(0, 0,
		common.Coins{
			common.NewCoin(common.BCHAsset, cosmos.NewUint(total)),
		}, false), nil
}

// GetVaultAccount resolves the key selected for this chain before querying the vault.
func (c *Client) GetVaultAccount(vault mtypes.Vault, height *big.Int) (common.Account, error) {
	pubKey, err := vault.AlgoPubKey(c.GetChain())
	if err != nil {
		return common.Account{}, err
	}
	return c.GetAccount(pubKey, height)
}

func (c *Client) GetAccountByAddress(string, *big.Int) (common.Account, error) {
	return common.Account{}, nil
}

// getAsgardAddresses returns the vault addresses, cached for one MAYAChain
// block. When a refresh fails, the last known addresses are used (THORNode
// e91742a061): one failed MAYANode call must not make every tx of a block look
// unrelated. After a failure the stale list is kept for one more block time
// before the next refresh, so a MAYANode outage costs one call per block, not
// one per output scanned. An error is returned only when no address is known.
func (c *Client) getAsgardAddresses() ([]common.Address, error) {
	cache := c.asgardCache.Load()
	if cache != nil {
		if time.Since(cache.FetchedAt) < constants.MayachainBlockTime {
			return cache.Addresses, nil
		}
		if failedAt := c.asgardFetchFailedAt.Load(); failedAt != 0 && time.Since(time.Unix(0, failedAt)) < constants.MayachainBlockTime {
			return cache.Addresses, nil
		}
	}

	newAddresses, err := utxo.GetAsgardAddresses(c.cfg.ChainID, c.bridge)
	if err != nil {
		c.asgardFetchFailedAt.Store(time.Now().UnixNano())
		if cache != nil {
			c.logger.Warn().Err(err).Time("fetched_at", cache.FetchedAt).Msg("fail to refresh asgard addresses, using the last known ones")
			return cache.Addresses, nil
		}
		return nil, fmt.Errorf("fail to get asgards: %w", err)
	}
	c.asgardFetchFailedAt.Store(0)

	if len(newAddresses) > 0 {
		c.asgardCache.Store(&utxo.AsgardCache{
			Addresses: newAddresses,
			FetchedAt: time.Now(),
		})
		// Use the newly fetched addresses
		return newAddresses, nil
	}

	if cache != nil {
		// Keep using the last known addresses when the fetch returns empty
		return cache.Addresses, nil
	}

	// Return empty slice if no asgard address found
	return []common.Address{}, nil
}

func (c *Client) isAsgardAddress(addressToCheck string) bool {
	if addressToCheck == "" {
		return false
	}
	asgards, err := c.getAsgardAddresses()
	if err != nil {
		c.logger.Err(err).Msg("fail to get asgard addresses")
		return false
	}
	for _, addr := range asgards {
		if strings.EqualFold(addr.String(), addressToCheck) {
			return true
		}
	}
	return false
}

// OnObservedTxIn gets called from observer when we have a valid observation
// For bitcoin cash chain client we want to save the utxo we can spend later to sign
func (c *Client) OnObservedTxIn(txIn types.TxInItem, blockHeight int64) {
	hash, err := chainhash.NewHashFromStr(txIn.Tx)
	if err != nil {
		c.logger.Error().Err(err).Str("txID", txIn.Tx).Msg("fail to add spendable utxo to storage")
		return
	}
	// The tx is not tracked as observed here: the block scan tracks what a
	// block reports. Mempool and signer observations are not final, so tracking them
	// would make the block scan skip the final observation of the same tx.
	isSelf := c.isAsgardAddress(txIn.Sender)
	if err = c.updateBlockMeta(blockHeight, func(blockMeta *utxo.BlockMeta) {
		if isSelf {
			c.logger.Debug().Msgf("add hash %s as self transaction,block height:%d", hash.String(), blockHeight)
			blockMeta.AddSelfTransaction(hash.String())
		} else {
			// add the transaction to block meta
			blockMeta.AddCustomerTransaction(hash.String())
		}
	}); err != nil {
		c.logger.Err(err).Msgf("fail to record observed tx in block meta, block height(%d)", blockHeight)
	}
	// update the signer cache
	m, err := mem.ParseMemo(common.LatestVersion, txIn.Memo)
	if err != nil {
		c.logger.Err(err).Msgf("fail to parse memo: %s", txIn.Memo)
		return
	}
	if !m.IsOutbound() {
		return
	}
	if m.GetTxID().IsEmpty() {
		return
	}
	if err := c.signerCacheManager.SetSigned(txIn.CacheHash(c.GetChain(), m.GetTxID().String()), txIn.CacheVault(c.GetChain()), txIn.Tx); err != nil {
		c.logger.Err(err).Msg("fail to update signer cache")
	}
}

// updateBlockMeta applies update to the stored block meta of height (a new
// one when there is none) and saves it. The read, the update and the save
// are one step under blockMetaLock, so concurrent updates of the same height
// (the observer's OnObservedTxIn, the signer's BroadcastTx, the block scan)
// never overwrite each other with a stale copy.
func (c *Client) updateBlockMeta(height int64, update func(*utxo.BlockMeta)) error {
	c.blockMetaLock.Lock()
	defer c.blockMetaLock.Unlock()
	blockMeta, err := c.temporalStorage.GetBlockMeta(height)
	if err != nil {
		return fmt.Errorf("fail to get block meta of height %d: %w", height, err)
	}
	if blockMeta == nil {
		blockMeta = utxo.NewBlockMeta("", height, "")
	}
	update(blockMeta)
	if err = c.temporalStorage.SaveBlockMeta(height, blockMeta); err != nil {
		return fmt.Errorf("fail to save block meta of height %d: %w", height, err)
	}
	return nil
}

// reorgRescan is a re-org found at a block: the new blocks above the common
// ancestor, rescanned but not committed yet.
type reorgRescan struct {
	// txIns are the observations of the rescanned blocks, lowest first
	txIns []types.TxIn
	// blocks are the rescanned blocks, without their transactions
	blocks []*blockResult
	// errata are the txs that left the chain, per height
	errata []types.ErrataBlock
}

// blockHash returns the hash of the rescanned block at height.
func (r *reorgRescan) blockHash(height int64) string {
	for _, b := range r.blocks {
		if b.Height == height {
			return b.Hash
		}
	}
	return ""
}

// processReorg detects a re-org at block (its previous hash differs from the
// stored block meta) and handles it in two passes. First the heights above
// the common ancestor are rescanned, which records the new block of every
// observed tx found again; then every customer tx recorded at every
// re-orged height is looked up again (confirmTx). It returns nil when there
// is no re-org.
//
// Nothing is changed until commitReorg: the block metas still hold the old
// hashes and the rescanned txs are tracked as observed only once handed to
// the observer (sendRescanned), so when this or anything later in FetchTxs
// fails, the retry of the block detects the re-org again and reports them. A
// lookup without a definitive answer is such a failure: the height is not
// recorded as handled until every tx it held is confirmed or reported.
func (c *Client) processReorg(block *blockResult) (*reorgRescan, error) {
	previousHeight := block.Height - 1
	prevBlockMeta, err := c.temporalStorage.GetBlockMeta(previousHeight)
	if err != nil {
		return nil, fmt.Errorf("fail to get block meta of height(%d) : %w", previousHeight, err)
	}
	if prevBlockMeta == nil {
		return nil, nil
	}
	// the block's previous hash need to be the same as the block hash chain client recorded in block meta
	// blockMetas[PreviousHeight].BlockHash == Block.PreviousHash
	if strings.EqualFold(prevBlockMeta.BlockHash, block.PreviousHash) {
		return nil, nil
	}

	c.logger.Info().Msgf("re-org detected, current block height:%d ,previous block hash is : %s , however block meta at height: %d, block hash is %s", block.Height, block.PreviousHash, prevBlockMeta.Height, prevBlockMeta.BlockHash)
	c.reorgs.Add(1)
	heights, err := c.reorgedHeights(block.Height)
	if err != nil {
		return nil, fmt.Errorf("fail to find the re-orged blocks: %w", err)
	}

	rescan := &reorgRescan{blocks: make([]*blockResult, 0, len(heights))}
	for _, height := range heights {
		c.logger.Info().Msgf("rescan block height: %d", height)
		b, err := c.rpc.getBlock(height)
		if err != nil {
			return nil, fmt.Errorf("fail to get re-orged block %d: %w", height, err)
		}
		txIn, err := c.extractTxs(b)
		if err != nil {
			return nil, fmt.Errorf("fail to extract txs from re-orged block %d: %w", height, err)
		}
		// keep only what the block metas need, not the transactions
		rescan.blocks = append(rescan.blocks, &blockResult{Hash: b.Hash, Height: b.Height, PreviousHash: b.PreviousHash})
		if len(txIn.TxArray) > 0 {
			rescan.txIns = append(rescan.txIns, txIn)
		}
	}
	// after the rescan: it records the new block of a re-orged tx it finds
	// again, which confirmTx checks while the txindex lags
	for _, height := range heights {
		errataTxs, err := c.reConfirmTxs(height)
		if err != nil {
			return nil, err
		}
		if len(errataTxs) > 0 {
			rescan.errata = append(rescan.errata, types.ErrataBlock{Height: height, Txs: errataTxs})
		}
	}
	return rescan, nil
}

// sendRescanned sends each rescanned block to the observer as its own deck,
// lowest first and before the current block's deck that FetchTxs returns. A
// deck's confirmation count and readiness use the height of its first tx
// and the value of all its txs: one deck mixing heights would make a newer
// deposit final too early, and its finalise height would differ from that of
// a node that scanned the new blocks directly.
//
// A deck is tracked as observed once it is sent, so a deck not sent is never
// tracked: on a failure the re-org is not committed and a retry reports it.
// A sent deck whose tracking fails is reported again by the retry, the same
// observation.
func (c *Client) sendRescanned(rescan *reorgRescan) error {
	if rescan == nil {
		return nil
	}
	for _, txIn := range rescan.txIns {
		height := txIn.TxArray[0].BlockHeight
		if c.globalTxsQueue == nil {
			return fmt.Errorf("%w: no tx queue to report re-orged block %d", btypes.ErrRetryableBlockScan, height)
		}
		select {
		case c.globalTxsQueue <- txIn:
		case <-c.stopchan:
			return fmt.Errorf("stopped before re-orged block %d was reported", height)
		}
		if err := c.trackObservedTxs(txIn, rescan.blockHash(height)); err != nil {
			return fmt.Errorf("%w: fail to track the txs of re-orged block %d: %w", btypes.ErrRetryableBlockScan, height, err)
		}
	}
	return nil
}

// commitReorg reports the txs that left the chain and records the new blocks
// in the block metas of the re-orged heights. Each stored meta is updated in
// place (new hashes, errata txs removed), not replaced by the copy read in
// processReorg: the rescanned decks were already handed to the observer, and
// what it recorded since (OnObservedTxIn) must stay.
func (c *Client) commitReorg(rescan *reorgRescan) {
	if rescan == nil {
		return
	}
	for _, errata := range rescan.errata {
		c.globalErrataQueue <- errata
	}
	for _, b := range rescan.blocks {
		var gone []types.ErrataTx
		for _, errata := range rescan.errata {
			if errata.Height == b.Height {
				gone = errata.Txs
			}
		}
		if err := c.updateBlockMeta(b.Height, func(meta *utxo.BlockMeta) {
			meta.PreviousHash = b.PreviousHash
			meta.BlockHash = b.Hash
			for _, tx := range gone {
				meta.RemoveCustomerTransaction(tx.TxID.String())
			}
		}); err != nil {
			c.logger.Err(err).Int64("height", b.Height).Msg("fail to save block meta of re-orged block")
		}
	}
}

// reorgedHeights walks back from height-1, at most MaxReorgRescanBlocks, and
// returns the heights whose stored block hash differs from the chain's, lowest
// first: the blocks above the common ancestor (THORNode client_internal.go
// reConfirmTx). It only calls getblockhash, so a one-block re-org costs one
// verbose block download, not one per stored block meta.
func (c *Client) reorgedHeights(height int64) ([]int64, error) {
	earliest := height - c.cfg.BlockScanner.MaxReorgRescanBlocks
	if earliest < 1 {
		earliest = 1
	}
	var heights []int64
	// the current block has no block meta yet: start from the previous one
	for h := height - 1; h >= earliest; h-- {
		blockMeta, err := c.temporalStorage.GetBlockMeta(h)
		if err != nil {
			return nil, fmt.Errorf("fail to get block meta %d from local storage: %w", h, err)
		}
		if blockMeta == nil {
			break // nothing recorded below this height
		}
		hash, err := c.rpc.getBlockHash(h)
		if err != nil {
			return nil, fmt.Errorf("fail to get block hash %d: %w", h, err)
		}
		if strings.EqualFold(blockMeta.BlockHash, hash) {
			break // common ancestor: everything below is unchanged
		}
		heights = append(heights, h)
	}
	// lowest first
	for i, j := 0, len(heights)-1; i < j; i, j = i+1, j-1 {
		heights[i], heights[j] = heights[j], heights[i]
	}
	return heights, nil
}

// reConfirmTxs runs after a re-org for one re-orged height. Every customer tx
// recorded at that height is looked up again: a tx that no longer exists on
// chain or in the mempool is returned as an errata tx (commitReorg removes it
// from the block meta). A lookup that fails without a definitive answer is an
// error, and nothing is reported for the height.
func (c *Client) reConfirmTxs(height int64) ([]types.ErrataTx, error) {
	blockMeta, err := c.temporalStorage.GetBlockMeta(height)
	if err != nil {
		return nil, fmt.Errorf("fail to get block meta %d from local storage: %w", height, err)
	}
	if blockMeta == nil {
		return nil, nil
	}
	var errataTxs []types.ErrataTx
	for _, tx := range blockMeta.CustomerTransactions {
		if _, err := chainhash.NewHashFromStr(tx); err != nil {
			c.logger.Info().Msgf("%s invalid transaction hash", tx)
			continue
		}
		switch c.confirmTx(tx) {
		case reorg.TxStatusConfirmed:
			c.logger.Info().Msgf("block height: %d, tx: %s still exist", blockMeta.Height, tx)
		case reorg.TxStatusErrata:
			// this means the tx doesn't exist in chain ,thus should errata it
			errataTxs = append(errataTxs, types.ErrataTx{
				TxID:  common.TxID(tx),
				Chain: common.BCHChain,
			})
		default:
			// a non-definitive RPC/node failure: no errata yet, and the height
			// must be checked again
			return nil, fmt.Errorf("fail to re-confirm tx %s of re-orged block %d", tx, height)
		}
	}
	return errataTxs, nil
}

// confirmTx checks, after a re-org, that a tx recorded at a re-orged height
// still exists: in a block of the active chain, or in the mempool.
//
// getrawtransaction looks in the mempool first, so a tx it finds with a
// block hash and no confirmations is only in a block off the active chain:
// Bitcoin Cash Node's txindex keeps the entries of the blocks that left the
// chain. Such a stale entry counts as not found, with two checks first, as
// a wrong errata cannot be taken back: the rescan of the new blocks (run
// before, see processReorg) records the block it finds the tx in again,
// and that block must not be in the active chain; and the txindex must have
// the node's tip (txIndexSynced), or a block it has not indexed yet may
// mine the tx. While it lags the re-org is not committed and is checked
// again.
func (c *Client) confirmTx(txID string) reorg.TxCheckStatus {
	tx, err := c.rpc.getRawTransactionVerbose(txID)
	switch {
	case err == nil && (tx.Confirmations > 0 || tx.BlockHash == ""):
		return reorg.TxStatusConfirmed
	case err != nil && !reorg.IsUTXOTxNotFoundErr(err):
		c.logger.Warn().Err(err).Msgf("fail to confirm tx (%s) from chain; skipping errata for now", txID)
		return reorg.TxStatusUnknown
	}
	stale := err == nil

	// double check mempool for definitive not-found responses only
	inMempool, mempoolErr := c.lookupMempool(txID)
	if mempoolErr != nil {
		c.logger.Warn().Err(mempoolErr).Msgf("fail to get tx(%s) from mempool after not-found RPC response; skipping errata for now", txID)
		return reorg.TxStatusUnknown
	}
	if inMempool {
		return reorg.TxStatusConfirmed
	}
	if !stale {
		return reorg.TxStatusErrata
	}
	known, err := c.temporalStorage.GetTxBlock(txID)
	if err != nil {
		c.logger.Warn().Err(err).Msgf("fail to get the block of tx (%s); skipping errata for now", txID)
		return reorg.TxStatusUnknown
	}
	if known != nil {
		hash, hashErr := c.rpc.getBlockHash(known.Height)
		if hashErr != nil {
			c.logger.Warn().Err(hashErr).Msgf("fail to get the block hash at height %d for tx (%s); skipping errata for now", known.Height, txID)
			return reorg.TxStatusUnknown
		}
		if strings.EqualFold(hash, known.BlockHash) {
			c.logger.Info().Str("txid", txID).Int64("height", known.Height).Msg("re-orged tx is in a block of the new chain, the txindex lags")
			return reorg.TxStatusConfirmed
		}
	}
	synced, err := c.txIndexSynced()
	if err != nil || !synced {
		c.logger.Warn().Err(err).Str("txid", txID).Msg("txindex finds re-orged tx only in a block off the chain, but lags behind the node's tip; skipping errata for now")
		return reorg.TxStatusUnknown
	}
	c.logger.Warn().Str("txid", txID).Str("stale_block", tx.BlockHash).Msg("re-orged tx is only in a block off the chain and not in the mempool")
	return reorg.TxStatusErrata
}

// txIndexSynced reports whether the node's txindex has the block at the
// node's tip. While Bitcoin Cash Node is not synced (after a restart or a
// reindex), getrawtransaction answers from an index that can lag behind the
// chain, and gives the entry of a block that left the chain for a tx mined
// again since. The tip block's coinbase is in the index once the index has
// that block.
func (c *Client) txIndexSynced() (bool, error) {
	hash, err := c.rpc.getBestBlockHash()
	if err != nil {
		return false, fmt.Errorf("fail to get the best block hash: %w", err)
	}
	txIDs, err := c.rpc.getBlockTxIDs(hash)
	if err != nil {
		return false, fmt.Errorf("fail to get the txs of block %s: %w", hash, err)
	}
	if len(txIDs) == 0 {
		return false, fmt.Errorf("block %s has no coinbase", hash)
	}
	coinbase, err := c.rpc.getRawTransactionVerbose(txIDs[0])
	if err != nil {
		if reorg.IsUTXOTxNotFoundErr(err) {
			return false, nil
		}
		return false, fmt.Errorf("fail to get the coinbase of block %s: %w", hash, err)
	}
	return coinbase.Confirmations > 0, nil
}

func (c *Client) lookupMempool(txID string) (bool, error) {
	entry, err := c.rpc.getMempoolEntry(txID)
	if err == nil {
		return len(entry) > 0 && string(entry) != "null", nil
	}

	var rpcErr *btcjson.RPCError
	if errors.As(err, &rpcErr) {
		if rpcErr.Code == btcjson.ErrRPCMethodNotFound.Code {
			return c.isInRawMempoolWithErr(txID)
		}
		if reorg.IsUTXOTxNotInMempoolErr(rpcErr) {
			return false, nil
		}
	}

	return false, err
}

func (c *Client) isInRawMempoolWithErr(txID string) (bool, error) {
	txIDs, err := c.rpc.getRawMempool()
	if err != nil {
		return false, err
	}
	for _, id := range txIDs {
		if strings.EqualFold(id, txID) {
			return true, nil
		}
	}
	return false, nil
}

// FetchMemPool reports the vault spends waiting in the mempool, in a deck with
// MemPool set. The observer posts them as not final, and the block scan
// reports them final once mined: MAYAChain then knows that an outbound was
// broadcast and is not rescheduled to another vault while it can still
// confirm. Inbounds are not reported: they are observed from blocks only.
//
// A tx is looked at once (the mempool cache); one that cannot be read, or
// whose funding lookup can recover, is looked at again on the next scan. A tx
// is a vault spend when input 0 pushes a vault key (no RPC) and its funding
// output pays the vault (getSender).
func (c *Client) FetchMemPool(height int64) (types.TxIn, error) {
	txIn := types.TxIn{
		Chain:   c.GetChain(),
		MemPool: true,
	}
	txIDs, err := c.rpc.getRawMempool()
	if err != nil {
		return txIn, fmt.Errorf("fail to get tx hashes from mempool: %w", err)
	}
	// forget the txs that left the mempool, so the cache does not grow
	inMempool := make(map[string]struct{}, len(txIDs))
	for _, txID := range txIDs {
		inMempool[strings.ToLower(txID)] = struct{}{}
	}
	if err = c.temporalStorage.PruneMempoolTx(func(txID string) bool {
		_, ok := inMempool[strings.ToLower(txID)]
		return !ok
	}); err != nil {
		c.logger.Err(err).Msg("fail to prune stale mempool cache")
	}

	looked := 0
	for _, txID := range txIDs {
		// yield, so the block scan is not held up by a large mempool
		if looked >= maxMempoolScanPerTry {
			break
		}
		added, err := c.temporalStorage.TrackMempoolTx(txID)
		if err != nil {
			c.logger.Err(err).Str("txid", txID).Msg("fail to add mempool tx to the cache")
			continue
		}
		if !added {
			continue
		}
		looked++
		tx, err := c.rpc.getRawTransactionVerbose(txID)
		if err != nil {
			// it may have left the mempool; look again on the next scan
			c.logger.Err(err).Str("txid", txID).Msg("fail to get mempool tx")
			c.untrackMempoolTx(txID)
			continue
		}
		if !c.vaultSpendCandidate(tx) {
			continue
		}
		item, err := c.getTxIn(tx, height)
		if err != nil {
			if btypes.IsRetryableBlockScanError(err) {
				c.untrackMempoolTx(txID)
			}
			c.logger.Warn().Err(err).Str("txid", txID).Msg("fail to get TxInItem of mempool tx")
			continue
		}
		if item.IsEmpty() || item.Coins.IsEmpty() || !c.isAsgardAddress(item.Sender) {
			continue
		}
		txIn.TxArray = append(txIn.TxArray, item)
	}
	txIn.Count = strconv.Itoa(len(txIn.TxArray))
	return txIn, nil
}

func (c *Client) untrackMempoolTx(txID string) {
	if err := c.temporalStorage.UntrackMempoolTx(txID); err != nil {
		c.logger.Err(err).Str("txid", txID).Msg("fail to remove tx from mempool cache")
	}
}

// FetchTxs retrieves txs for a block height
func (c *Client) FetchTxs(height, chainHeight int64) (types.TxIn, error) {
	txIn := types.TxIn{
		Chain:   common.BCHChain,
		TxArray: nil,
	}
	block, err := c.rpc.getBlock(height)
	if err != nil {
		var rpcErr *btcjson.RPCError
		if errors.As(err, &rpcErr) && (rpcErr.Code == btcjson.ErrRPCInvalidParameter || rpcErr.Code == btcjson.ErrRPCOutOfRange) {
			return txIn, btypes.ErrUnavailableBlock
		}
		return txIn, fmt.Errorf("fail to get block: %w", err)
	}

	// if somehow the block is not valid
	if block.Hash == "" && block.PreviousHash == "" {
		return txIn, fmt.Errorf("fail to get block %d: empty block", height)
	}
	// The vault list decides which txs are observed. Without it every tx of
	// the block would look unrelated and the block would be skipped for good:
	// retry the block instead. A stale list is used when the refresh fails.
	if _, err = c.getAsgardAddresses(); err != nil {
		return txIn, fmt.Errorf("%w: %w", btypes.ErrRetryableBlockScan, err)
	}
	c.currentBlockHeight.Store(height)
	rescan, err := c.processReorg(block)
	if err != nil {
		// nothing was changed: retry the block, which detects the re-org again
		return txIn, fmt.Errorf("%w: fail to process bitcoin cash re-org: %w", btypes.ErrRetryableBlockScan, err)
	}
	// The current block is read before anything is tracked or the re-org is
	// committed: if it fails, the retry detects the re-org again and reports
	// every tx.
	txInBlock, err := c.extractTxs(block)
	if err != nil {
		return types.TxIn{}, fmt.Errorf("fail to extract txIn from block: %w", err)
	}
	err = c.updateBlockMeta(block.Height, func(blockMeta *utxo.BlockMeta) {
		blockMeta.PreviousHash = block.PreviousHash
		blockMeta.BlockHash = block.Hash
	})
	if err != nil {
		return types.TxIn{}, fmt.Errorf("fail to save block meta into storage: %w", err)
	}
	if err = c.sendRescanned(rescan); err != nil {
		return types.TxIn{}, err
	}
	// returned to the block scanner, which hands it to the observer
	if err = c.trackObservedTxs(txInBlock, block.Hash); err != nil {
		return types.TxIn{}, fmt.Errorf("%w: fail to track observed txs: %w", btypes.ErrRetryableBlockScan, err)
	}
	c.commitReorg(rescan)
	pruneHeight := height - c.cfg.BlockScanner.MaxReorgRescanBlocks
	if pruneHeight > 0 {
		defer func() {
			if err = c.temporalStorage.PruneBlockMeta(pruneHeight, c.canDeleteBlock); err != nil {
				c.logger.Err(err).Msgf("fail to prune block meta, height(%d)", pruneHeight)
			}
			if err = c.temporalStorage.PruneObservedTxBeforeHeight(pruneHeight); err != nil {
				c.logger.Err(err).Msgf("fail to prune observed txs, height(%d)", pruneHeight)
			}
			if err = c.temporalStorage.PruneTxBlocksBeforeHeight(pruneHeight); err != nil {
				c.logger.Err(err).Msgf("fail to prune tx blocks, height(%d)", pruneHeight)
			}
		}()
	}

	if len(txInBlock.TxArray) > 0 {
		txIn.TxArray = append(txIn.TxArray, txInBlock.TxArray...)
	}
	c.updateNetworkInfo()

	// report network fee if within flexibility blocks of tip
	if chainHeight-height <= c.cfg.BlockScanner.ObservationFlexibilityBlocks {
		if err := c.sendNetworkFee(height); err != nil {
			c.logger.Err(err).Msg("fail to send network fee")
		}
	}

	txIn.Count = strconv.Itoa(len(txIn.TxArray))
	if !c.consolidateInProgress.Load() {
		// try to consolidate UTXOs
		c.wg.Add(1)
		c.consolidateInProgress.Store(true)
		go c.consolidateUTXOs()
	}
	return txIn, nil
}

func (c *Client) canDeleteBlock(blockMeta *utxo.BlockMeta) bool {
	if blockMeta == nil {
		return true
	}
	for _, tx := range blockMeta.SelfTransactions {
		if result, err := c.rpc.getMempoolEntry(tx); err == nil && len(result) > 0 && string(result) != "null" {
			c.logger.Info().Msgf("tx: %s still in mempool , block can't be deleted", tx)
			return false
		}
	}
	return true
}

func (c *Client) updateNetworkInfo() {
	networkInfo, err := c.rpc.getNetworkInfo()
	if err != nil {
		c.logger.Err(err).Msg("fail to get network info")
		return
	}
	amt, err := bchutil.NewAmount(networkInfo.RelayFee)
	if err != nil {
		c.logger.Err(err).Msg("fail to get minimum relay fee")
		return
	}
	if amt <= 0 {
		return
	}
	c.minRelayFeeSats.Store(uint64(amt))
}

// networkFeeRate turns a block's average fee rate into the rate posted to
// MAYAChain: at least the node's relay fee rate (relayfee is per kB, rounded up
// to sats per byte), and clamped to the configured bounds, so a miner cannot
// push the outbound fee of every node with one block of self-paid fees.
func (c *Client) networkFeeRate(avgFeeRate uint64) uint64 {
	feeRate := avgFeeRate
	if relayRate := c.relayFeeSats(1); feeRate < relayRate {
		feeRate = relayRate
	}
	minRate, maxRate := c.feeRateBounds()
	if feeRate < minRate {
		feeRate = minRate
	}
	if feeRate > maxRate {
		feeRate = maxRate
	}
	return feeRate
}

func (c *Client) sendNetworkFee(height int64) error {
	avgFeeRate, err := c.rpc.getBlockStatsFeeRate(height)
	if err != nil {
		return fmt.Errorf("fail to get block stats: %w", err)
	}
	// blocks without transactions say nothing about the fee rate
	if avgFeeRate == 0 {
		return nil
	}
	feeRate := c.networkFeeRate(avgFeeRate)

	if c.m != nil {
		c.m.GetGauge(metrics.GasPrice(common.BCHChain)).Set(float64(feeRate))
		if c.lastFeeRate.Load() != feeRate {
			c.m.GetCounter(metrics.GasPriceChange(common.BCHChain)).Inc()
		}
	}

	c.lastFeeRate.Store(feeRate)
	txid, err := c.bridge.PostNetworkFee(height, common.BCHChain, uint64(EstimateAverageTxSize), feeRate)
	if err != nil {
		return fmt.Errorf("fail to post network fee to mayanode: %w", err)
	}
	c.logger.Debug().Str("txid", txid.String()).Msg("send network fee to MAYANode successfully")
	return nil
}

// addressesFromScript returns the CashAddr (no prefix, lower case) a
// scriptPubKey pays. Only P2PKH and P2SH have an address; a P2PK script is
// given the P2PKH address of its key, which names a sender only (outputs are
// matched with receiverAddress). The address is derived from the script
// bytes, never taken from the RPC, so every node reports the same string.
func (c *Client) addressesFromScript(scriptHex string) []string {
	buf, err := hex.DecodeString(scriptHex)
	if err != nil || len(buf) == 0 {
		return nil
	}
	class, addrs, _, err := txscript.ExtractPkScriptAddrs(buf, c.getChainCfg())
	if err != nil || len(addrs) != 1 {
		return nil
	}
	switch class {
	case txscript.PubKeyHashTy, txscript.ScriptHashTy:
		return []string{strings.ToLower(addrs[0].EncodeAddress())}
	case txscript.PubKeyTy:
		pk, ok := addrs[0].(*bchutil.AddressPubKey)
		if !ok {
			return nil
		}
		// AddressPubKey.AddressPubKeyHash keeps only a legacy network id and
		// encodes with the mainnet prefix: derive the CashAddr for this network.
		pkh, err := bchutil.NewAddressPubKeyHash(bchutil.Hash160(pk.ScriptAddress()), c.getChainCfg())
		if err != nil {
			return nil
		}
		return []string{strings.ToLower(pkh.EncodeAddress())}
	default:
		return nil
	}
}

func (c *Client) getAddressesFromScriptPubKey(scriptPubKey scriptPubKeyResult) []string {
	return c.addressesFromScript(scriptPubKey.Hex)
}

// receiverAddress returns the CashAddr an output pays, or "" for a script the
// vaults cannot receive on. Only P2PKH and P2SH count: a P2PK output to a
// vault key is not returned by the watch-only wallet (it imports the P2PKH
// address) and the signer has no funding script for it, so crediting it would
// leave MAYAChain's vault balance above what the vault can spend. P2PK stays
// accepted for the sender (getSender).
func (c *Client) receiverAddress(scriptPubKey scriptPubKeyResult) string {
	buf, err := hex.DecodeString(scriptPubKey.Hex)
	if err != nil || len(buf) == 0 {
		return ""
	}
	switch txscript.GetScriptClass(buf) {
	case txscript.PubKeyHashTy, txscript.ScriptHashTy:
	default:
		return ""
	}
	addresses := c.addressesFromScript(scriptPubKey.Hex)
	if len(addresses) != 1 {
		return ""
	}
	return addresses[0]
}

// isValidUTXO reports whether a script is spendable by a single key: one
// address and one signature, never bare multisig.
func (c *Client) isValidUTXO(hexPubKey string) bool {
	buf, err := hex.DecodeString(hexPubKey)
	if err != nil {
		c.logger.Err(err).Msgf("fail to decode hex string,%s", hexPubKey)
		return false
	}
	scriptType, addresses, requireSigs, err := txscript.ExtractPkScriptAddrs(buf, c.getChainCfg())
	if err != nil {
		c.logger.Err(err).Msg("fail to extract pub key script")
		return false
	}
	switch scriptType {
	case txscript.MultiSigTy:
		return false

	default:
		return len(addresses) == 1 && requireSigs == 1
	}
}

func (c *Client) getTxIn(tx *txResult, height int64) (*types.TxInItem, error) {
	if c.ignoreTx(tx, height) {
		c.logger.Debug().Int64("height", height).Str("tx", tx.Txid).Msg("ignore tx not matching format")
		return nil, nil
	}
	sender, err := c.getSender(tx)
	if err != nil {
		return nil, fmt.Errorf("fail to get sender from tx: %w", err)
	}
	memo, err := c.getMemo(tx)
	if err != nil {
		return nil, fmt.Errorf("fail to get memo from tx: %w", err)
	}
	if len([]byte(memo)) > constants.MaxMayaMemoSize {
		return nil, fmt.Errorf("memo (%s) longer than max allow length(%d)", memo, constants.MaxMayaMemoSize)
	}
	m, err := mem.ParseMemo(common.LatestVersion, memo)
	if err != nil {
		c.logger.Debug().Msgf("fail to parse memo: %s,err : %s", memo, err)
	}
	output, err := c.getOutput(sender, tx, m.IsType(mem.TxConsolidate))
	if err != nil {
		if errors.Is(err, btypes.ErrFailOutputMatchCriteria) {
			c.logger.Debug().Int64("height", height).Str("tx", tx.Txid).Msg("ignore tx not matching format")
			return nil, nil
		}
		return nil, fmt.Errorf("fail to get output from tx: %w", err)
	}
	toAddr := c.receiverAddress(output.ScriptPubKey)
	if toAddr == "" {
		return nil, fmt.Errorf("fail to get addresses from script pub key")
	}
	// If a UTXO is outbound , there is no need to validate the UTXO against mutisig
	if c.isAsgardAddress(toAddr) {
		if !c.isValidUTXO(output.ScriptPubKey.Hex) {
			return nil, fmt.Errorf("invalid utxo")
		}
	}

	amt, err := toSats(output.Value)
	if err != nil {
		return nil, fmt.Errorf("fail to parse amount: %w", err)
	}

	gas, err := c.getGas(tx)
	if err != nil {
		return nil, fmt.Errorf("fail to get gas from tx: %w", err)
	}
	return &types.TxInItem{
		BlockHeight: height,
		Tx:          tx.Txid,
		Sender:      sender,
		To:          toAddr,
		Coins: common.Coins{
			common.NewCoin(common.BCHAsset, cosmos.NewUint(amt)),
		},
		Memo: memo,
		Gas:  gas,
	}, nil
}

// vaultSpendCandidate reports whether input 0 can spend a vault output. Vaults
// are P2PKH, so their spends end the scriptSig with the vault public key.
// This needs no RPC; getSender confirms it from the funding transaction.
func (c *Client) vaultSpendCandidate(tx *txResult) bool {
	if len(tx.Vin) == 0 || tx.Vin[0].ScriptSig == nil {
		return false
	}
	script, err := hex.DecodeString(tx.Vin[0].ScriptSig.Hex)
	if err != nil || len(script) == 0 {
		return false
	}
	pushes, err := txscript.PushedData(script)
	if err != nil || len(pushes) == 0 {
		return false
	}
	pubKey := pushes[len(pushes)-1]
	if len(pubKey) != 33 && len(pubKey) != 65 {
		return false
	}
	addr, err := bchutil.NewAddressPubKeyHash(bchutil.Hash160(pubKey), c.getChainCfg())
	if err != nil {
		return false
	}
	return c.isAsgardAddress(addr.EncodeAddress())
}

// isRelevant is a filter that needs no RPC call, applied before getTxIn. It
// only drops transactions getTxIn would drop: those whose input 0 cannot spend
// a vault output (so the sender is not a vault) and that pay no vault, or pay
// the vault no more than dust. A block full of unrelated transactions then
// costs no getrawtransaction call.
func (c *Client) isRelevant(tx *txResult) bool {
	if c.vaultSpendCandidate(tx) {
		return true
	}
	for _, vout := range tx.Vout {
		if strings.EqualFold(vout.ScriptPubKey.Type, "nulldata") {
			continue
		}
		amt, err := toSats(vout.Value)
		if err != nil || amt == 0 {
			continue
		}
		if !c.isAsgardAddress(c.receiverAddress(vout.ScriptPubKey)) {
			continue
		}
		if vout.hasTokens() {
			c.logger.Warn().Str("txid", tx.Txid).Uint32("vout", vout.N).Msg("output to a vault carries CashTokens, not credited")
			c.incObserverError(metricTokenOutputIgnored)
			continue
		}
		// getOutput takes the first output to a vault; the sender is not a vault
		return amt > c.chain.DustThreshold().Uint64()
	}
	return false
}

// extractTxs extracts txs from a block to type TxIn
func (c *Client) extractTxs(block *blockResult) (types.TxIn, error) {
	txIn := types.TxIn{
		Chain:   c.GetChain(),
		MemPool: false,
	}
	var txItems []*types.TxInItem
	found := utxo.TxBlock{Height: block.Height, BlockHash: block.Hash}
	for idx := range block.Tx {
		tx := &block.Tx[idx]
		// an observed tx found again (mined again after a re-org): this is
		// the block it is in now, whether or not it is reported again
		if err := c.updateTxBlock(tx.Txid, found); err != nil {
			return types.TxIn{}, fmt.Errorf("%w: fail to update the block of tx %s: %w", btypes.ErrRetryableBlockScan, tx.Txid, err)
		}
		if !c.isRelevant(tx) {
			continue
		}
		txInItem, err := c.getTxIn(tx, block.Height)
		if err != nil {
			if btypes.IsRetryableBlockScanError(err) {
				return types.TxIn{}, fmt.Errorf("fail to get TxInItem of tx %s: %w", tx.Txid, err)
			}
			c.logger.Warn().Err(err).Str("txid", tx.Txid).Int64("height", block.Height).Msg("fail to get TxInItem, tx skipped")
			continue
		}
		if txInItem.IsEmpty() {
			continue
		}
		if txInItem.Coins.IsEmpty() {
			continue
		}
		if txInItem.Coins[0].Amount.LTE(c.chain.DustThreshold()) {
			c.logger.Info().Msgf("tx: %s is dust, ignore", txInItem.Tx)
			continue
		}
		// a tx not tracked yet is tracked by FetchTxs once it is reported
		observed, err := c.observedBefore(txInItem.Tx, found)
		if err != nil {
			return types.TxIn{}, fmt.Errorf("%w: fail to check observed tx %s: %w", btypes.ErrRetryableBlockScan, txInItem.Tx, err)
		}
		if observed {
			c.logger.Info().Msgf("tx: %s had been report before, ignore", txInItem.Tx)
			continue
		}
		txItems = append(txItems, txInItem)
	}
	txIn.TxArray = txItems
	txIn.Count = strconv.Itoa(len(txItems))
	return txIn, nil
}

// observedBefore reports whether txID is tracked as observed already. For
// such a tx it records found as the block the scan found it in, as one step
// under txBlockLock (see dropGoneTx): it is the evidence
// CheckObservationFinality checks while the node's txindex does not show the
// tx in the chain.
func (c *Client) observedBefore(txID string, found utxo.TxBlock) (bool, error) {
	c.txBlockLock.Lock()
	defer c.txBlockLock.Unlock()
	observed, err := c.temporalStorage.IsObservedTx(txID)
	if err != nil || !observed {
		return false, err
	}
	return true, c.temporalStorage.SaveTxBlock(txID, found)
}

// trackObservedTxs tracks the txs of txIn, found in the block blockHash, as
// observed and records that block for each, in one write under txBlockLock
// (see dropGoneTx). FetchTxs calls it once the txs are reported, so a scan
// that fails before has tracked nothing and its retry reports every tx.
func (c *Client) trackObservedTxs(txIn types.TxIn, blockHash string) error {
	txs := make([]utxo.ObservedTx, 0, len(txIn.TxArray))
	for _, item := range txIn.TxArray {
		txs = append(txs, utxo.ObservedTx{
			TxID:   item.Tx,
			Height: item.BlockHeight,
			Block:  &utxo.TxBlock{Height: item.BlockHeight, BlockHash: blockHash},
		})
	}
	c.txBlockLock.Lock()
	defer c.txBlockLock.Unlock()
	_, err := c.temporalStorage.TrackObservedTxs(txs...)
	return err
}

// updateTxBlock records found as the block of txID when a block is recorded
// for it already, so the last block the scan found an observed tx in is the
// one recorded, even when the scan does not report it again.
func (c *Client) updateTxBlock(txID string, found utxo.TxBlock) error {
	c.txBlockLock.Lock()
	defer c.txBlockLock.Unlock()
	known, err := c.temporalStorage.GetTxBlock(txID)
	if err != nil || known == nil || *known == found {
		return err
	}
	c.logger.Info().Str("txid", txID).Int64("height", found.Height).Int64("previous_height", known.Height).Msg("observed tx found in another block")
	return c.temporalStorage.SaveTxBlock(txID, found)
}

// ignoreTx checks if we can already ignore a tx according to preset rules
// Allow up to 10 Vouts with value and 2 OP_RETURN Vouts (for getMemo appending).
func (c *Client) ignoreTx(tx *txResult, height int64) bool {
	if len(tx.Vin) == 0 || len(tx.Vout) == 0 || len(tx.Vout) > 12 {
		return true
	}
	// LockTime <= current height doesn't affect spendability,
	// and most wallets for users doing Memoless Savers deposits automatically set LockTime to the current height.
	if tx.LockTime > uint32(height) {
		return true
	}
	if tx.Vin[0].Txid == "" {
		return true
	}

	countWithOutput := 0
	for _, vout := range tx.Vout {
		amount, err := toSats(vout.Value)
		if err != nil {
			return true
		}
		if amount > 0 {
			countWithOutput++
		}
	}
	// none of the output has any value
	if countWithOutput == 0 {
		return true
	}
	// there are more than ten outputs with value in them, not THORChain format
	if countWithOutput > 10 {
		return true
	}
	return false
}

// getOutput retrieve the correct output for both inbound
// outbound tx.
// logic is if sender is a vault then prefer the first Vout with value,
// else prefer the first Vout with value that's to a vault.
// An output that carries CashTokens is never selected.
func (c *Client) getOutput(sender string, tx *txResult, consolidate bool) (voutResult, error) {
	isSenderAsgard := c.isAsgardAddress(sender)
	for _, vout := range tx.Vout {
		if strings.EqualFold(vout.ScriptPubKey.Type, "nulldata") {
			continue
		}
		amount, err := toSats(vout.Value)
		if err != nil {
			c.logger.Err(err).Msg("fail to convert vout value to amount")
			continue
		}
		if amount == 0 {
			continue
		}
		if vout.hasTokens() {
			continue
		}
		receiver := c.receiverAddress(vout.ScriptPubKey)
		if receiver == "" {
			// no address the vaults can receive on (P2PK, multisig, nonstandard)
			continue
		}
		// To be observed, either the sender or receiver must be an observed vault;
		// if the sender is a vault then assume the first Vout is the output (and a later Vout could be change).
		// If the sender isn't a vault, then do do not for instance
		// return a change address Vout as the output if before the vault-inbound Vout.
		if !isSenderAsgard && !c.isAsgardAddress(receiver) {
			continue
		}

		if consolidate && receiver == sender {
			return vout, nil
		}
		if !consolidate && receiver != sender {
			return vout, nil
		}
	}
	return voutResult{}, btypes.ErrFailOutputMatchCriteria
}

// getSender returns sender address for a tx, using vin:0
func (c *Client) getSender(tx *txResult) (string, error) {
	if len(tx.Vin) == 0 {
		return "", fmt.Errorf("no vin available in tx")
	}
	if _, err := chainhash.NewHashFromStr(tx.Vin[0].Txid); err != nil {
		return "", fmt.Errorf("fail to get tx hash from tx id string,err: %w", err)
	}
	vinTx, err := c.rpc.getRawTransactionVerbose(tx.Vin[0].Txid)
	if err != nil {
		return "", lookupError("fail to query raw tx from node", err)
	}
	vout, err := prevOutput(vinTx, tx.Vin[0].Vout)
	if err != nil {
		return "", err
	}
	// Bare multisig [victim, attacker] signed by the attacker would otherwise be
	// attributed to the victim (THORNode 928fbdfa9). P2SH multisig resolves to
	// its own single script address and stays accepted.
	if !c.isValidUTXO(vout.ScriptPubKey.Hex) {
		return "", fmt.Errorf("sender utxo must be single-sig")
	}
	addresses := c.getAddressesFromScriptPubKey(vout.ScriptPubKey)
	if len(addresses) == 0 {
		return "", fmt.Errorf("no address available in vout")
	}
	return addresses[0], nil
}

// lookupError classifies a failed funding-tx lookup, as the ZEC client's
// wrapPrevoutRPCError does. An explicit answer of the node (not found, no
// txindex, invalid parameter) does not change on a retry: only the tx is
// skipped. Warmup and internal errors, and errors that are not a JSON-RPC
// answer (transport, timeout), can recover: the block is retried, so the
// deposit is not lost.
//
// Bitcoin Cash Node answers -5 (RPC_INVALID_ADDRESS_OR_KEY) for a tx it does
// not have, but also while its tx index is still catching up
// (rawtransaction.cpp, f_txindex_ready false). Only the -5 answers that
// definitively say the tx does not exist, or that the node has no tx index,
// skip the tx; any other -5 is retried.
func lookupError(action string, err error) error {
	var rpcErr *btcjson.RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code != btcjson.ErrRPCInWarmup && rpcErr.Code != btcjson.ErrRPCInternal.Code &&
		(rpcErr.Code != btcjson.ErrRPCInvalidAddressOrKey || isDefinitiveTxLookupAnswer(rpcErr)) {
		return fmt.Errorf("%s: %w", action, err)
	}
	return fmt.Errorf("%w: %s: %w", btypes.ErrRetryableBlockScan, action, err)
}

// isDefinitiveTxLookupAnswer reports whether a -5 getrawtransaction answer
// stays the same on a retry: the tx is not in the mempool nor in the chain
// with the index synced, or the node runs without -txindex.
func isDefinitiveTxLookupAnswer(rpcErr *btcjson.RPCError) bool {
	return reorg.IsUTXOTxNotFoundErr(rpcErr) || strings.Contains(strings.ToLower(rpcErr.Message), "use -txindex")
}

func txIDsOf(txIn types.TxIn) []string {
	ids := make([]string, 0, len(txIn.TxArray))
	for _, item := range txIn.TxArray {
		ids = append(ids, item.Tx)
	}
	return ids
}

// prevOutput returns output idx of the funding tx vinTx. A nil tx, an index past
// the last output or an output whose n differs is an error, never a panic or a
// different output.
func prevOutput(vinTx *txResult, idx uint32) (voutResult, error) {
	if vinTx == nil {
		return voutResult{}, fmt.Errorf("prevout tx not found")
	}
	if uint64(idx) >= uint64(len(vinTx.Vout)) {
		return voutResult{}, fmt.Errorf("prevout index %d out of range, tx %s has %d outputs", idx, vinTx.Txid, len(vinTx.Vout))
	}
	vout := vinTx.Vout[idx]
	if vout.N != idx {
		return voutResult{}, fmt.Errorf("prevout index %d does not match output n %d of tx %s", idx, vout.N, vinTx.Txid)
	}
	return vout, nil
}

// getMemo returns the memo of a tx: the data of its OP_RETURN outputs, in
// output order. A memo with a byte outside printable ASCII is returned empty,
// as THORNode's getMemo does: the tx is still observed and MAYAChain refunds
// it, instead of leaving the deposit in the vault with no record.
func (c *Client) getMemo(tx *txResult) (string, error) {
	var opReturns string
	for _, vOut := range tx.Vout {
		if !strings.EqualFold(vOut.ScriptPubKey.Type, "nulldata") {
			continue
		}
		buf, err := hex.DecodeString(vOut.ScriptPubKey.Hex)
		if err != nil {
			c.logger.Err(err).Msg("fail to hex decode scriptPubKey")
			continue
		}
		asm, err := txscript.DisasmString(buf)
		if err != nil {
			c.logger.Err(err).Msg("fail to disasm script pubkey")
			continue
		}
		opReturnFields := strings.Fields(asm)
		if len(opReturnFields) == 2 {
			decoded, err := hex.DecodeString(opReturnFields[1])
			if err != nil {
				c.logger.Err(err).Msgf("fail to decode OP_RETURN string: %s", opReturnFields[1])
				continue
			}
			opReturns += string(decoded)
		}
	}
	for i := 0; i < len(opReturns); i++ {
		if opReturns[i] < 0x20 || opReturns[i] > 0x7e {
			c.logger.Info().Str("txid", tx.Txid).Msgf("memo has non-printable byte 0x%02x at %d, observed with an empty memo", opReturns[i], i)
			c.incObserverError(metricMemoNonPrintable)
			return "", nil
		}
	}
	return opReturns, nil
}

// getGas returns gas for a tx (sum vin - sum vout)
func (c *Client) getGas(tx *txResult) (common.Gas, error) {
	var sumVin uint64
	for _, vin := range tx.Vin {
		if _, err := chainhash.NewHashFromStr(vin.Txid); err != nil {
			return common.Gas{}, fmt.Errorf("fail to get tx hash from tx id string")
		}
		vinTx, err := c.rpc.getRawTransactionVerbose(vin.Txid)
		if err != nil {
			return common.Gas{}, lookupError("fail to query raw tx from bitcoin cash node", err)
		}

		prev, err := prevOutput(vinTx, vin.Vout)
		if err != nil {
			return nil, err
		}
		amount, err := toSats(prev.Value)
		if err != nil {
			return nil, err
		}
		sumVin += amount
	}
	var sumVout uint64
	for _, vout := range tx.Vout {
		amount, err := toSats(vout.Value)
		if err != nil {
			return nil, err
		}
		sumVout += amount
	}
	if sumVout > sumVin {
		return nil, fmt.Errorf("outputs (%d) exceed inputs (%d)", sumVout, sumVin)
	}
	totalGas := sumVin - sumVout
	return common.Gas{
		common.NewCoin(common.BCHAsset, cosmos.NewUint(totalGas)),
	}, nil
}

// registerAddressInWalletAsWatch imports the address of the given pubkey into
// the node's wallet as watch-only, so listunspent returns its outputs.
// Bitcoin Cash Node loads a default wallet: no createwallet.
func (c *Client) registerAddressInWalletAsWatch(pkey common.PubKey) error {
	addr, err := pkey.GetAddress(common.BCHChain)
	if err != nil {
		return fmt.Errorf("fail to get BCH address from pubkey(%s): %w", pkey, err)
	}
	if addr.IsEmpty() {
		return fmt.Errorf("no BCH address for pubkey(%s)", pkey)
	}
	c.logger.Info().Msgf("import address: %s", addr.String())
	return c.rpc.importAddress(addr.String(), false)
}

// RegisterPublicKey register the given pubkey to bitcoin cash wallet
func (c *Client) RegisterPublicKey(pkey common.PubKey) error {
	return c.registerAddressInWalletAsWatch(pkey)
}

// blockSubsidy returns the block subsidy at height in satoshis: 50 BCH halved
// every SubsidyReductionInterval blocks.
func (c *Client) blockSubsidy(height int64) uint64 {
	interval := int64(c.getChainCfg().SubsidyReductionInterval)
	if interval <= 0 || height < 0 {
		return 0
	}
	halvings := height / interval
	if halvings >= 64 {
		return 0
	}
	return uint64(50*bchutil.SatoshiPerBitcoin) >> uint(halvings)
}

// getBlockRequiredConfirmation returns how many blocks the inbounds of txIn
// wait for: their value divided by the block subsidy times the
// ConfMultiplierBasisPoints-BCH mimir, capped by MaxConfirmations-BCH, and never
// below the configured floor. A deck with no inbound value (vault spends) needs
// none.
//
// Only the subsidy counts. The BTC client divides by the coinbase value, fees
// included, of the deposit's own block; the miner of that block sets the fees
// (it gets self-paid fees back) and could cut the required confirmations to one.
func (c *Client) getBlockRequiredConfirmation(txIn types.TxIn, height int64) (int64, error) {
	floor := c.minConfirmations()
	asgardAddresses, err := c.getAsgardAddresses()
	if err != nil {
		// Fail closed, as THORNode does: with no vault list, vault spends count
		// as inbound value too, which can only raise the confirmations.
		c.logger.Err(err).Msg("fail to get asgard addresses, counting every tx value")
		asgardAddresses = nil
	}
	totalTxValue := txIn.GetTotalTransactionValue(common.BCHAsset, asgardAddresses)
	// Vault spends and internal txs carry no inbound value: as on BTC they need
	// no confirmations, and the floor only protects inbounds.
	if totalTxValue.IsZero() {
		return 0, nil
	}
	subsidy := c.blockSubsidy(height)
	if subsidy == 0 {
		cbValue, cbErr := bchutil.NewAmount(c.GetChain().DefaultCoinbase())
		if cbErr != nil || cbValue <= 0 {
			return floor, fmt.Errorf("fail to get default coinbase value: %w", cbErr)
		}
		subsidy = uint64(cbValue)
	}
	confMul, err := utxo.GetConfMulBasisPoint(c.GetChain().String(), c.bridge)
	if err != nil {
		c.logger.Err(err).Msgf("fail to get conf multiplier mimir value for %s", c.GetChain().String())
	}
	confValue := common.GetUncappedShare(confMul, cosmos.NewUint(constants.MaxBasisPts), cosmos.NewUint(subsidy))
	if confValue.IsZero() {
		confValue = cosmos.OneUint()
	}
	confirm := totalTxValue.Quo(confValue).Uint64()
	confirm, err = utxo.MaxConfAdjustment(confirm, c.GetChain().String(), c.bridge)
	if err != nil {
		c.logger.Err(err).Msgf("fail to get max conf value adjustment for %s", c.GetChain().String())
	}
	result := int64(confirm)
	if result < floor {
		result = floor
	}
	c.logger.Info().Msgf("totalTxValue:%s,subsidy:%d,confirmation:%d", totalTxValue, subsidy, result)
	return result, nil
}

// GetConfirmationCount return the number of blocks the tx need to wait before processing in BASEChain
func (c *Client) GetConfirmationCount(txIn types.TxIn) int64 {
	if len(txIn.TxArray) == 0 {
		return 0
	}
	// MemPool items doesn't need confirmation
	if txIn.MemPool {
		return 0
	}
	blockHeight := txIn.TxArray[0].BlockHeight
	confirm, err := c.getBlockRequiredConfirmation(txIn, blockHeight)
	c.logger.Info().Msgf("confirmation required: %d", confirm)
	if err != nil {
		c.logger.Err(err).Msg("fail to get block confirmation ")
	}
	return confirm
}

// ConfirmationCountReady will be called by observer before send the txIn to mayachain
// confirmation counting is on block level , refer to https://medium.com/coinmonks/1confvalue-a-simple-pow-confirmation-rule-of-thumb-a8d9c6c483dd for detail
//
// It is height arithmetic only. Whether each tx is still in the chain, deep
// enough, is checked by CheckObservationFinality, which the observer calls
// next for a ready deck. Its lookups are started here, so the lookups of a
// deck run together.
func (c *Client) ConfirmationCountReady(txIn types.TxIn) bool {
	if len(txIn.TxArray) == 0 {
		return true
	}
	// MemPool items doesn't need confirmation
	if txIn.MemPool {
		return true
	}
	blockHeight := txIn.TxArray[0].BlockHeight
	confirm := txIn.ConfirmationRequired
	c.logger.Info().Msgf("confirmation required: %d", confirm)
	// every tx in txIn already have at least 1 confirmation
	if (c.currentBlockHeight.Load() - blockHeight) < confirm {
		return false
	}
	for _, item := range txIn.TxArray {
		if item != nil {
			c.startTxDepth(*item)
		}
	}
	return true
}

// CheckObservationFinality is called by the observer before it finalises an
// observation, after ConfirmationCountReady says its deck has the
// confirmations; see observationFinality for the answer. The lookup runs on
// its own (startTxDepth) and is waited for at most
// confirmationLookupTimeout: one not answered in time keeps the observation
// on deck, and the next call uses its answer.
func (c *Client) CheckObservationFinality(item types.TxInItem, confirmationRequired int64) reorg.TxCheckStatus {
	lookup := c.startTxDepth(item)
	expired := make(chan struct{})
	timer := time.AfterFunc(c.confirmationLookupTimeout, func() { close(expired) })
	defer timer.Stop()
	depth, answered := c.claimTxDepth(item.Tx, lookup, expired)
	return c.observationFinality(item, depth, answered, confirmationRequired)
}

// observationFinality turns the node's answer about an observed tx into the
// observer's decision. TxStatusConfirmed finalises the observation,
// TxStatusUnknown keeps it on deck, and TxStatusErrata drops it: the
// observation is not final, so no errata is sent, and the tx is untracked,
// so the block scan reports it again if a block it scans later mines it.
//
// A tx in a block of the active chain is final once it has more than
// confirm confirmations, counted from the block it is in now: a tx re-orged
// out and mined again higher waits for its own confirmations, and
// finalises at the observed height, as on BTC (the scan does not report a
// tracked tx twice). A tx in the mempool waits until it is mined again.
//
// A tx the node has in neither (getrawtransaction does not find it, or
// finds it only in a block off the active chain, as Bitcoin Cash Node's
// txindex keeps the entries of a block that left the chain; and it is not
// in the mempool) is not taken as gone on the txindex's word: the index can
// lag behind the block scan, as it serves stale entries while the node is
// not synced (after a restart or a reindex). While the node's tip is above
// the scanner height, a block the scan has not reached may mine the tx: the
// observation waits for the scan. A tx it finds there is then finalised at
// its observed height, as by a node whose index does not lag, instead of
// dropped and reported again at another height. Once the scan is at the
// tip, the block the scan last found the tx in (temporalStorage TxBlock,
// updated each time the scan finds it again, and kept across restarts)
// decides:
//   - it is still at its height in the active chain: the tx is in the chain
//     and the index is behind. The observation waits, however long the
//     index lags, and finalises once the index shows the tx deep enough.
//   - it was replaced at its height (re-orged out): the scan, at the tip,
//     has found the tx in no block of the active chain since. It is
//     dropped; should a later block mine it, the scan reports it again
//     from there.
//   - none is recorded (pruned max_reorg_rescan_blocks heights after it was
//     found, as for a deposit that needs more confirmations): the block at
//     the observed height is asked for the tx directly, which does not use
//     the txindex. Found there, the block is recorded (kept for as long as
//     a record of the current scanner height) and the observation waits as
//     above. Otherwise nothing tells a gone tx from one the scan
//     found in another block whose record was pruned, and the tx is
//     dropped once a lookup started unprovenTxGraceBlocks scanner heights
//     after the first one that found it so still finds it so.
//
// A lookup without a definitive answer keeps the observation on deck.
func (c *Client) observationFinality(item types.TxInItem, depth txDepthResult, answered bool, confirm int64) reorg.TxCheckStatus {
	switch {
	case !answered:
		c.logger.Warn().Str("txid", item.Tx).Dur("timeout", c.confirmationLookupTimeout).Msg("node did not answer the confirmations of observed tx in time, checking again later")
		return reorg.TxStatusUnknown
	case depth.err != nil:
		c.logger.Warn().Err(depth.err).Str("txid", item.Tx).Msg("fail to check the confirmations of observed tx")
		return reorg.TxStatusUnknown
	case depth.confirmations > 0:
		c.unprovenTxs.Delete(item.Tx)
		if int64(depth.confirmations)-1 >= confirm {
			return reorg.TxStatusConfirmed
		}
		return reorg.TxStatusUnknown
	case depth.inMempool:
		c.unprovenTxs.Delete(item.Tx)
		c.logger.Warn().Str("txid", item.Tx).Int64("height", item.BlockHeight).Msg("observed tx is not in the chain (re-orged out), waiting until it is mined again")
		return reorg.TxStatusUnknown
	case depth.scanBehind:
		c.logger.Warn().Str("txid", item.Tx).Int64("height", item.BlockHeight).Int64("scanner_height", depth.height).Msg("observed tx is in neither the chain nor the mempool, but the scan is behind the node's tip: waiting for it")
		return reorg.TxStatusUnknown
	case depth.known != nil && depth.knownOnChain:
		c.unprovenTxs.Delete(item.Tx)
		c.logger.Warn().Str("txid", item.Tx).Int64("block_height", depth.known.Height).Str("block_hash", depth.known.BlockHash).Msg("txindex does not show observed tx in the chain, but the block the scan found it in still is: waiting for the index")
		return reorg.TxStatusUnknown
	case depth.known != nil:
		c.logger.Warn().Str("txid", item.Tx).Int64("height", item.BlockHeight).Int64("block_height", depth.known.Height).Msg("observed tx is in neither the chain nor the mempool, and the block the scan found it in left the chain")
		return c.dropGoneTx(item.Tx, depth.known)
	}
	first, seen := c.unprovenTxs.LoadOrStore(item.Tx, depth.height)
	firstHeight, _ := first.(int64)
	if !seen || depth.height < firstHeight+unprovenTxGraceBlocks {
		c.logger.Warn().Str("txid", item.Tx).Int64("height", item.BlockHeight).Msg("observed tx is in neither the chain nor the mempool, and in no known block: checking again after the next blocks")
		return reorg.TxStatusUnknown
	}
	c.logger.Warn().Str("txid", item.Tx).Int64("height", item.BlockHeight).Int64("since", firstHeight).Msg("observed tx is still in neither the chain nor the mempool, and in no known block")
	return c.dropGoneTx(item.Tx, nil)
}

// dropGoneTx untracks a tx observationFinality found gone, and forgets its
// block, so the block scan reports the tx again if a block mines it later,
// and returns TxStatusErrata. When the block recorded for the tx is not the
// one checked (the scan found the tx again since the lookup), or a write
// fails, nothing is dropped: TxStatusUnknown, checked again.
func (c *Client) dropGoneTx(txID string, checked *utxo.TxBlock) reorg.TxCheckStatus {
	c.txBlockLock.Lock()
	defer c.txBlockLock.Unlock()
	known, err := c.temporalStorage.GetTxBlock(txID)
	if err != nil {
		c.logger.Err(err).Str("txid", txID).Msg("fail to get the block of observed tx, checking again later")
		return reorg.TxStatusUnknown
	}
	if (known == nil) != (checked == nil) || (known != nil && *known != *checked) {
		c.logger.Info().Str("txid", txID).Msg("the block scan found observed tx again, checking again")
		return reorg.TxStatusUnknown
	}
	if err = c.temporalStorage.UntrackObservedTx(txID); err != nil {
		c.logger.Err(err).Str("txid", txID).Msg("fail to untrack observed tx, checking again later")
		return reorg.TxStatusUnknown
	}
	if known != nil {
		if err = c.temporalStorage.DeleteTxBlock(txID); err != nil {
			// harmless: the scan records the block again if it finds the tx
			c.logger.Err(err).Str("txid", txID).Msg("fail to forget the block of dropped tx")
		}
	}
	c.unprovenTxs.Delete(txID)
	return reorg.TxStatusErrata
}

// txDepthResult is the node's answer about an observed tx (see
// observationFinality): its confirmations (0 when it is in no block of the
// active chain), whether it is in the mempool, and, when it is in neither,
// the block the scan last found it in (known, nil when none is recorded)
// and whether that block is still at its height in the active chain
// (knownOnChain). scanBehind is set, instead of those, while the node's tip
// is above the scanner height. err is the error of a lookup without a
// definitive answer, height the scanner height when the lookup started.
type txDepthResult struct {
	confirmations uint64
	inMempool     bool
	known         *utxo.TxBlock
	knownOnChain  bool
	scanBehind    bool
	height        int64
	err           error
}

// depthLookup is a lookupTxDepth in flight or finished; result and finished
// are set before done is closed. reorgs is the client's re-org count when it
// started.
type depthLookup struct {
	done     chan struct{}
	reorgs   uint64
	finished time.Time
	result   txDepthResult
}

// maxDepthResultAge is how long the answer of a depth lookup that finished
// after its caller gave up stays usable: until the observer's next round,
// which runs every MayachainBlockTime. An older answer may predate a re-org
// the scan has not processed yet, so it is looked up again.
var maxDepthResultAge = 2 * constants.MayachainBlockTime

// errStaleDepthLookup is the answer of a depth lookup that started before a
// re-org the scan found, or finished too long ago (maxDepthResultAge): the
// tx may have left the block it was found in since.
var errStaleDepthLookup = errors.New("the lookup predates a re-org or is too old, looking up again")

// startTxDepth returns the lookup of the tx of item: the one in flight, or
// finished, not claimed yet and still fresh (depthLookupFresh), or a new
// one. The RPC calls take no deadline from the caller, so the lookup runs in
// its own goroutine and keeps running after the caller gave up waiting. It
// stays in depthLookups until a caller claims its result (claimTxDepth), so
// a node that does not answer costs at most one goroutine per tx, and a node
// slower than confirmationLookupTimeout has its answers used by the next
// call instead of thrown away. A finished lookup that is not fresh is
// replaced by a new one.
func (c *Client) startTxDepth(item types.TxInItem) *depthLookup {
	lookup := &depthLookup{done: make(chan struct{}), reorgs: c.reorgs.Load()}
	for {
		existing, loaded := c.depthLookups.LoadOrStore(item.Tx, lookup)
		if !loaded {
			break
		}
		if prev, ok := existing.(*depthLookup); ok && (!prev.isDone() || c.depthLookupFresh(prev)) {
			return prev
		}
		if c.depthLookups.CompareAndSwap(item.Tx, existing, lookup) {
			break
		}
	}
	go func() {
		lookup.result = c.lookupTxDepth(item)
		lookup.finished = time.Now()
		close(lookup.done)
	}()
	return lookup
}

func (l *depthLookup) isDone() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

// depthLookupFresh reports whether the answer of a finished lookup can be
// used: no re-org was found since it started, and it finished at most
// maxDepthResultAge ago. Its confirmations are then still those of the tx,
// or fewer than it has now.
func (c *Client) depthLookupFresh(l *depthLookup) bool {
	return l.reorgs == c.reorgs.Load() && time.Since(l.finished) <= maxDepthResultAge
}

// claimTxDepth waits for lookup until expired is closed, and returns false
// when it did not finish in time. A finished lookup is removed from
// depthLookups, so the next call for the tx starts a new one. The answer of
// one that is not fresh (it was in flight during a re-org) is
// errStaleDepthLookup.
func (c *Client) claimTxDepth(txID string, lookup *depthLookup, expired <-chan struct{}) (txDepthResult, bool) {
	select {
	case <-lookup.done: // finished: claimed even once expired
	default:
		select {
		case <-lookup.done:
		case <-expired:
			return txDepthResult{}, false
		case <-c.stopchan:
			return txDepthResult{}, false
		}
	}
	c.depthLookups.CompareAndDelete(txID, lookup)
	if !c.depthLookupFresh(lookup) {
		return txDepthResult{err: errStaleDepthLookup}, true
	}
	return lookup.result, true
}

// lookupTxDepth asks the node about the tx of item (see txDepthResult). Not
// found is double checked against the mempool, as confirmTx does.
// getrawtransaction looks in the mempool first, so a tx found with a block
// hash and no confirmations is in no mempool and in a block off the active
// chain (a stale txindex entry): the mempool is checked as well, in case it
// entered it since. A tx in neither is checked against the block the scan
// last found it in.
func (c *Client) lookupTxDepth(item types.TxInItem) txDepthResult {
	result := txDepthResult{height: c.currentBlockHeight.Load()}
	tx, err := c.rpc.getRawTransactionVerbose(item.Tx)
	switch {
	case err == nil && tx.Confirmations > 0:
		result.confirmations = tx.Confirmations
		return result
	case err == nil && tx.BlockHash == "":
		result.inMempool = true
		return result
	case err != nil && !reorg.IsUTXOTxNotFoundErr(err):
		result.err = err
		return result
	}
	if result.inMempool, err = c.lookupMempool(item.Tx); err != nil {
		result.err = fmt.Errorf("fail to check the mempool: %w", err)
		return result
	}
	if result.inMempool {
		return result
	}
	tip, err := c.rpc.getBlockCount()
	if err != nil {
		result.err = fmt.Errorf("fail to get the node's tip: %w", err)
		return result
	}
	if tip > result.height {
		result.scanBehind = true
		return result
	}
	known, err := c.temporalStorage.GetTxBlock(item.Tx)
	if err != nil {
		result.err = fmt.Errorf("fail to get the block of the tx: %w", err)
		return result
	}
	if known == nil {
		return c.lookupObservedBlock(item, result)
	}
	hash, err := c.rpc.getBlockHash(known.Height)
	if err != nil {
		result.err = fmt.Errorf("fail to get the block hash at height %d: %w", known.Height, err)
		return result
	}
	result.known = known
	result.knownOnChain = strings.EqualFold(hash, known.BlockHash)
	return result
}

// lookupObservedBlock asks the block of the active chain at the observed
// height of a tx with no recorded block whether it holds the tx
// (getrawtransaction with a block hash, which does not use the txindex).
// When it does, it is recorded as the tx's block, unless the scan recorded
// one meanwhile.
func (c *Client) lookupObservedBlock(item types.TxInItem, result txDepthResult) txDepthResult {
	hash, err := c.rpc.getBlockHash(item.BlockHeight)
	if err != nil {
		result.err = fmt.Errorf("fail to get the block hash at height %d: %w", item.BlockHeight, err)
		return result
	}
	if _, err = c.rpc.getRawTransactionInBlock(item.Tx, hash); err != nil {
		if !isTxNotInBlockErr(err) {
			result.err = fmt.Errorf("fail to look for the tx in block %s: %w", hash, err)
		}
		return result
	}
	// kept as long as a record written by the scan at this height, not pruned
	// by the next scan
	found := utxo.TxBlock{Height: item.BlockHeight, BlockHash: hash, RecordedAt: result.height}
	c.txBlockLock.Lock()
	known, err := c.temporalStorage.GetTxBlock(item.Tx)
	if err == nil && known == nil {
		err = c.temporalStorage.SaveTxBlock(item.Tx, found)
	}
	c.txBlockLock.Unlock()
	if err != nil {
		// the answer stands, the record is only kept for the next lookups
		c.logger.Err(err).Str("txid", item.Tx).Msg("fail to record the block of observed tx")
	}
	result.known = &found
	result.knownOnChain = true
	return result
}

// isTxNotInBlockErr reports whether err is Bitcoin Cash Node's definitive
// answer to a getrawtransaction with a block hash that the block does not
// hold the tx (rawtransaction.cpp).
func isTxNotInBlockErr(err error) bool {
	var rpcErr *btcjson.RPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == btcjson.ErrRPCInvalidAddressOrKey &&
		strings.Contains(strings.ToLower(rpcErr.Message), "no such transaction found in the provided block")
}

// GetVaultLock returns a mutex for the given vault pubkey. This is primarily used to
// ensure transactions from the signer do not conflict with consolidate transactions.
func (c *Client) GetVaultLock(vaultPubKey string) *sync.Mutex {
	c.signerLock.Lock()
	defer c.signerLock.Unlock()
	l, ok := c.vaultLocks[vaultPubKey]
	if !ok {
		newLock := &sync.Mutex{}
		c.vaultLocks[vaultPubKey] = newLock
		return newLock
	}
	return l
}

func (c *Client) incObserverError(name string) {
	if c.m == nil {
		return
	}
	if counter := c.m.GetCounterVec(metrics.ObserverError); counter != nil {
		counter.WithLabelValues(name, common.BCHChain.String()).Inc()
	}
}

func (c *Client) incSignerError(name string) {
	if c.m == nil {
		return
	}
	if counter := c.m.GetCounterVec(metrics.SignerError); counter != nil {
		counter.WithLabelValues(name, common.BCHChain.String()).Inc()
	}
}

// toSats converts a BCH amount from the RPC into satoshis.
func toSats(value float64) (uint64, error) {
	amt, err := bchutil.NewAmount(value)
	if err != nil {
		return 0, err
	}
	if amt < 0 {
		return 0, fmt.Errorf("negative amount %f", value)
	}
	return uint64(amt), nil
}
