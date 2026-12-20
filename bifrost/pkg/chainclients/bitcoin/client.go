package bitcoin

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync"
	stdsync "sync/atomic"
	"time"

	"github.com/btcsuite/btcd/btcec"
	"github.com/btcsuite/btcd/btcjson"
	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcd/rpcclient"
	"github.com/btcsuite/btcutil"
	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"go.uber.org/atomic"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"

	tssp "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/tss"
	"gitlab.com/mayachain/mayanode/bifrost/txscript/txscript"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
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
	MaxAsgardAddresses  = 100
	// EstimateAverageTxSize for BASEChain the estimate tx size is hard code to 1000 here , as most of time it will spend 1 input, have 3 output
	// which is average at 250 vbytes , however asgard will consolidate UTXOs , which will take up to 1000 vbytes
	EstimateAverageTxSize = 1000
	MaxMempoolScanPerTry  = 500
	EstimatedFeeRate      = 4 // Default fee rate in sat/vbyte
)

// Client observes bitcoin chain and allows to sign and broadcast tx
type Client struct {
	logger                zerolog.Logger
	cfg                   config.BifrostChainConfiguration
	m                     *metrics.Metrics
	client                *rpcclient.Client
	chain                 common.Chain
	privateKey            *btcec.PrivateKey
	blockScanner          *blockscanner.BlockScanner
	temporalStorage       *utxo.TemporalStorage
	ksWrapper             *KeySignWrapper
	bridge                mayaclient.MayachainBridge
	globalErrataQueue     chan<- types.ErrataBlock
	nodePubKey            common.PubKey
	currentBlockHeight    *atomic.Int64
	asgardCache           stdsync.Pointer[utxo.AsgardCache]
	minRelayFeeSats       stdsync.Uint64
	tssKeySigner          *tss.KeySign
	wg                    *sync.WaitGroup
	lastFeeRate           stdsync.Uint64
	signerLock            *sync.Mutex
	vaultLocks            map[string]*sync.Mutex
	consolidateInProgress *atomic.Bool
	signerCacheManager    *signercache.CacheManager
	stopchan              chan struct{}
}

// NewClient generates a new Client
func NewClient(thorKeys *mayaclient.Keys, cfg config.BifrostChainConfiguration, server *tssp.TssServer, bridge mayaclient.MayachainBridge, m *metrics.Metrics) (*Client, error) {
	client, err := rpcclient.New(&rpcclient.ConnConfig{
		Host:         cfg.RPCHost,
		User:         cfg.UserName,
		Pass:         cfg.Password,
		DisableTLS:   cfg.DisableTLS,
		HTTPPostMode: cfg.HTTPostMode,
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("fail to create bitcoin rpc client: %w", err)
	}
	// bound every daemon call: the signer holds the vault lock across RPC calls, and
	// one call that never returns would block all later calls of this client
	if cfg.HTTPostMode {
		if err = utxo.SetRPCClientTimeout(client, utxo.RPCTimeout(cfg.BlockScanner.HTTPRequestTimeout)); err != nil {
			return nil, fmt.Errorf("fail to set bitcoin rpc timeout: %w", err)
		}
	} else {
		log.Warn().Str("chain", cfg.ChainID.String()).Msg("rpc client not in HTTP POST mode, daemon calls have no deadline")
	}
	tssKm, err := tss.NewKeySign(server, bridge)
	if err != nil {
		return nil, fmt.Errorf("fail to create tss signer: %w", err)
	}
	thorPrivateKey, err := thorKeys.GetPrivateKey()
	if err != nil {
		return nil, fmt.Errorf("fail to get BASEChain private key: %w", err)
	}

	btcPrivateKey, err := getBTCPrivateKey(thorPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("fail to convert private key for BTC: %w", err)
	}
	ksWrapper, err := NewKeySignWrapper(btcPrivateKey, tssKm)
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
		logger:                log.Logger.With().Str("module", "bitcoin").Logger(),
		cfg:                   cfg,
		m:                     m,
		chain:                 cfg.ChainID,
		client:                client,
		privateKey:            btcPrivateKey,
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
	}
	c.lastFeeRate.Store(EstimatedFeeRate) // initialize to 4 sat/vbyte to prevent zero gas fee in early solvency reports
	c.minRelayFeeSats.Store(1000)         // 1000 sats is the default minimal relay fee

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

// GetChain returns BTC Chain
func (c *Client) GetChain() common.Chain {
	return common.BTCChain
}

// GetHeight returns current block height
func (c *Client) GetHeight() (int64, error) {
	return c.client.GetBlockCount()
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
	addr, err := poolPubKey.GetAddress(common.BTCChain)
	if err != nil {
		c.logger.Error().Err(err).Str("pool_pub_key", poolPubKey.String()).Msg("fail to get pool address")
		return ""
	}
	return addr.String()
}

// getUTXOs send a request to bitcond RPC endpoint to query all the UTXO
func (c *Client) getUTXOs(minConfirm, maximumConfirm int, pkey common.PubKey) ([]btcjson.ListUnspentResult, error) {
	btcAddress, err := pkey.GetAddress(common.BTCChain)
	if err != nil {
		return nil, fmt.Errorf("fail to get BTC Address for pubkey(%s): %w", pkey, err)
	}
	addr, err := btcutil.DecodeAddress(btcAddress.String(), c.getChainCfg())
	if err != nil {
		return nil, fmt.Errorf("fail to decode BTC address(%s): %w", btcAddress.String(), err)
	}
	return c.client.ListUnspentMinMaxAddresses(minConfirm, maximumConfirm, []btcutil.Address{
		addr,
	})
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
	// sum in satoshis: a float64 sum of RPC amounts can be off by one satoshi
	var totalAmt btcutil.Amount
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
		amt, amtErr := btcutil.NewAmount(item.Amount)
		if amtErr != nil {
			return acct, fmt.Errorf("fail to convert amount of %s:%d: %w", item.TxID, item.Vout, amtErr)
		}
		totalAmt += amt
	}
	return common.NewAccount(0, 0,
		common.Coins{
			common.NewCoin(common.BTCAsset, cosmos.NewUint(uint64(totalAmt))),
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

// getAsgardAddresses returns the asgard vault addresses. When MAYAChain cannot be
// read it returns the last known addresses (if any) together with the error.
func (c *Client) getAsgardAddresses() ([]common.Address, error) {
	return utxo.GetAsgardAddressesCached(&c.asgardCache, c.cfg.ChainID, c.bridge, constants.MayachainBlockTime)
}

func (c *Client) isAsgardAddress(addressToCheck string) bool {
	asgards, err := c.getAsgardAddresses()
	if err != nil {
		c.logger.Err(err).Msg("fail to get asgard addresses")
		// keep matching against the last known addresses, if there are any
		if len(asgards) == 0 {
			return false
		}
	}
	for _, addr := range asgards {
		if strings.EqualFold(addr.String(), addressToCheck) {
			return true
		}
	}
	return false
}

// OnObservedTxIn gets called from observer when we have a valid observation
// For bitcoin chain client we want to save the utxo we can spend later to sign
func (c *Client) OnObservedTxIn(txIn types.TxInItem, blockHeight int64) {
	hash, err := chainhash.NewHashFromStr(txIn.Tx)
	if err != nil {
		c.logger.Error().Err(err).Str("txID", txIn.Tx).Msg("fail to add spendable utxo to storage")
		return
	}
	blockMeta, err := c.temporalStorage.GetBlockMeta(blockHeight)
	if err != nil {
		c.logger.Err(err).Msgf("fail to get block meta on block height(%d)", blockHeight)
		return
	}
	if blockMeta == nil {
		blockMeta = utxo.NewBlockMeta("", blockHeight, "")
	}
	if _, err = c.temporalStorage.TrackObservedTx(txIn.Tx, blockHeight); err != nil {
		c.logger.Err(err).Msgf("fail to add hash (%s) to observed tx cache", txIn.Tx)
	}
	if c.isAsgardAddress(txIn.Sender) {
		c.logger.Debug().Msgf("add hash %s as self transaction,block height:%d", hash.String(), blockHeight)
		blockMeta.AddSelfTransaction(hash.String())
	} else {
		// add the transaction to block meta
		blockMeta.AddCustomerTransaction(hash.String())
	}
	if err = c.temporalStorage.SaveBlockMeta(blockHeight, blockMeta); err != nil {
		c.logger.Err(err).Msgf("fail to save block meta to storage,block height(%d)", blockHeight)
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

// blockHashUpdate is the new hash of a block meta at a height a re-org replaced.
type blockHashUpdate struct {
	height       int64
	previousHash string
	hash         string
}

// reorgRescan is what processReorg found: the txs of the rescanned blocks, and
// the block hashes to save once the scan of the block that found the re-org
// succeeds (commitReorg).
type reorgRescan struct {
	txIns   []types.TxIn
	updates []blockHashUpdate
}

// processReorg detects a re-org at block (its previous hash differs from the
// stored block meta), looks up the customer txs of every stored block again
// (reConfirmTx) and rescans the heights whose block was replaced. It returns nil
// when there is no re-org.
//
// The new block hashes are not saved here and the rescanned txs are not tracked
// as observed: FetchTxs does both once the block is scanned, so when this or
// anything later in FetchTxs fails, the retry of the block, after a restart
// too, detects the re-org again and rescans.
func (c *Client) processReorg(block *btcjson.GetBlockVerboseTxResult) (*reorgRescan, error) {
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
	blockHeights, updates, err := c.reConfirmTx()
	if err != nil {
		return nil, fmt.Errorf("fail to reprocess all txs: %w", err)
	}
	rescan := &reorgRescan{updates: updates}
	// a rescanned block that cannot be read fails the scan: its txs would be
	// lost otherwise
	for _, item := range blockHeights {
		c.logger.Info().Msgf("rescan block height: %d", item)
		b, err := c.getBlock(item)
		if err != nil {
			return nil, fmt.Errorf("fail to get block %d to rescan: %w", item, err)
		}
		txIn, err := c.extractTxs(b)
		if err != nil {
			return nil, fmt.Errorf("fail to rescan block %d: %w", item, err)
		}

		if len(txIn.TxArray) == 0 {
			continue
		}
		rescan.txIns = append(rescan.txIns, txIn)
	}
	return rescan, nil
}

// commitReorg saves the block hashes of the heights a re-org replaced, once the
// scan that rescanned them succeeded.
func (c *Client) commitReorg(rescan *reorgRescan) {
	if rescan == nil {
		return
	}
	for _, update := range rescan.updates {
		blockMeta, err := c.temporalStorage.GetBlockMeta(update.height)
		if err != nil || blockMeta == nil {
			c.logger.Err(err).Int64("height", update.height).Msg("fail to get block meta to save the re-org hash")
			continue
		}
		blockMeta.PreviousHash = update.previousHash
		blockMeta.BlockHash = update.hash
		if err := c.temporalStorage.SaveBlockMeta(update.height, blockMeta); err != nil {
			c.logger.Err(err).Int64("height", update.height).Msg("fail to save block meta of re-orged height")
		}
	}
}

// reConfirmTx will be kicked off only when chain client detected a re-org on bitcoin chain
// it will read through all the block meta data from local storage , and go through all the UTXOs.
// For each UTXO , it will send a RPC request to bitcoin chain , double check whether the TX exist or not
// if the tx still exist , then it is all good, if a transaction previous we detected , however doesn't exist anymore , that means
// the transaction had been removed from chain,  chain client should report to mayachain
//
// It returns the heights to rescan and their new block hashes, which the caller
// saves once the rescan succeeded. Only a tx found missing is saved here, removed
// from its block meta, as its errata is sent. A block that cannot be read fails
// the call, as the txs of a replaced block would otherwise not be rescanned.
func (c *Client) reConfirmTx() ([]int64, []blockHashUpdate, error) {
	blockMetas, err := c.temporalStorage.GetBlockMetas()
	if err != nil {
		return nil, nil, fmt.Errorf("fail to get block metas from local storage: %w", err)
	}
	var rescanBlockHeights []int64
	var updates []blockHashUpdate
	for _, blockMeta := range blockMetas {
		var errataTxs []types.ErrataTx
		for _, tx := range blockMeta.CustomerTransactions {
			h, err := chainhash.NewHashFromStr(tx)
			if err != nil {
				c.logger.Info().Msgf("%s invalid transaction hash", tx)
				continue
			}
			switch c.confirmTx(h) {
			case reorg.TxStatusConfirmed:
				c.logger.Info().Msgf("block height: %d, tx: %s still exist", blockMeta.Height, tx)
				continue
			case reorg.TxStatusErrata:
				// this means the tx doesn't exist in chain ,thus should errata it
				errataTxs = append(errataTxs, types.ErrataTx{
					TxID:  common.TxID(tx),
					Chain: common.BTCChain,
				})
				blockMeta.RemoveCustomerTransaction(tx)
			case reorg.TxStatusUnknown:
				// Non-definitive RPC/node failures should not trigger errata.
				continue
			}
		}
		if len(errataTxs) > 0 {
			c.globalErrataQueue <- types.ErrataBlock{
				Height: blockMeta.Height,
				Txs:    errataTxs,
			}
			// the removed txs only: the block hash is saved by commitReorg
			if err := c.temporalStorage.SaveBlockMeta(blockMeta.Height, blockMeta); err != nil {
				c.logger.Err(err).Msgf("fail to save block meta of height: %d ", blockMeta.Height)
			}
		}
		// Let's get the block again to fix the block hash
		r, err := c.getBlock(blockMeta.Height)
		if err != nil {
			return nil, nil, fmt.Errorf("fail to get block %d: %w", blockMeta.Height, err)
		}
		if !strings.EqualFold(blockMeta.BlockHash, r.Hash) {
			rescanBlockHeights = append(rescanBlockHeights, blockMeta.Height)
		}
		if !strings.EqualFold(blockMeta.BlockHash, r.Hash) || !strings.EqualFold(blockMeta.PreviousHash, r.PreviousHash) {
			updates = append(updates, blockHashUpdate{height: blockMeta.Height, previousHash: r.PreviousHash, hash: r.Hash})
		}
	}
	return rescanBlockHeights, updates, nil
}

// confirmTx check a tx is valid on chain post reorg
func (c *Client) confirmTx(txHash *chainhash.Hash) reorg.TxCheckStatus {
	// GetRawTransaction, it should check transaction in mempool as well
	_, err := c.client.GetRawTransaction(txHash)
	if err == nil {
		// exist , all good
		return reorg.TxStatusConfirmed
	}
	if !reorg.IsUTXOTxNotFoundErr(err) {
		c.logger.Warn().Err(err).Msgf("fail to confirm tx (%s) from chain; skipping errata for now", txHash)
		return reorg.TxStatusUnknown
	}

	// double check mempool for definitive not-found responses only
	inMempool, mempoolErr := c.lookupMempool(txHash.String())
	if mempoolErr != nil {
		c.logger.Warn().Err(mempoolErr).Msgf("fail to get tx(%s) from mempool after not-found RPC response; skipping errata for now", txHash)
		return reorg.TxStatusUnknown
	}
	if inMempool {
		return reorg.TxStatusConfirmed
	}
	return reorg.TxStatusErrata
}

// CheckObservationFinality is called by the observer before it finalises an
// observation, after confirmation counting says it is ready. A tx that is only in the
// mempool, or only in a block that left the active chain, is not ready: the reorg path
// keeps both and confirmation counting is height arithmetic.
func (c *Client) CheckObservationFinality(item types.TxInItem, confirmationRequired int64) reorg.TxCheckStatus {
	txHash, err := chainhash.NewHashFromStr(item.Tx)
	if err != nil {
		c.logger.Err(err).Msgf("invalid tx hash: %s", item.Tx)
		return reorg.TxStatusUnknown
	}
	tx, err := c.client.GetRawTransactionVerbose(txHash)
	if err != nil {
		if !reorg.IsUTXOTxNotFoundErr(err) {
			c.logger.Warn().Err(err).Msgf("fail to get tx (%s); holding observation", item.Tx)
			return reorg.TxStatusUnknown
		}
		// only definitive if it isn't moving back into the mempool, and the node has
		// the observed block
		if inMempool, mempoolErr := c.lookupMempool(item.Tx); mempoolErr != nil || inMempool {
			return reorg.TxStatusUnknown
		}
		if _, hashErr := c.client.GetBlockHash(item.BlockHeight); hashErr != nil {
			return reorg.TxStatusUnknown
		}
		c.forgetObservedTx(item.Tx)
		return reorg.TxStatusErrata
	}
	switch {
	case tx.BlockHash == "":
		c.logger.Debug().Msgf("tx: %s is in the mempool", item.Tx)
		return reorg.TxStatusUnknown
	case tx.Confirmations == 0:
		// only in a block outside the active chain (a mempool copy would be returned first)
		c.forgetObservedTx(item.Tx)
		return reorg.TxStatusErrata
	case int64(tx.Confirmations) <= confirmationRequired:
		// re-mined higher than observed, wait for its own confirmations
		return reorg.TxStatusUnknown
	}
	// a re-mined tx isn't observed twice (see extractTxs), so it finalises from here, at
	// the observed height: every node that observed it there votes the same
	return reorg.TxStatusConfirmed
}

// forgetObservedTx lets a dropped observation be observed again if its tx is mined later
func (c *Client) forgetObservedTx(txID string) {
	if err := c.temporalStorage.UntrackObservedTx(txID); err != nil {
		c.logger.Err(err).Msgf("fail to untrack observed tx: %s", txID)
	}
}

func (c *Client) lookupMempool(txID string) (bool, error) {
	entry, err := c.client.GetMempoolEntry(txID)
	if err == nil {
		return entry != nil, nil
	}

	if rpcErr, ok := err.(*btcjson.RPCError); ok {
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
	txIDs, err := c.client.GetRawMempool()
	if err != nil {
		return false, err
	}
	for _, id := range txIDs {
		if strings.EqualFold(id.String(), txID) {
			return true, nil
		}
	}
	return false, nil
}

func (c *Client) removeFromMemPoolCache(hash string) {
	if err := c.temporalStorage.UntrackMempoolTx(hash); err != nil {
		c.logger.Err(err).Msgf("fail to remove %s from mempool cache", hash)
	}
}

func (c *Client) tryAddToMemPoolCache(hash string) bool {
	exist, err := c.temporalStorage.TrackMempoolTx(hash)
	if err != nil {
		c.logger.Err(err).Msgf("fail to add mempool hash to key value store")
	}
	return exist
}

func (c *Client) getMemPool(height int64) (types.TxIn, error) {
	hashes, err := c.client.GetRawMempool()
	if err != nil {
		return types.TxIn{}, fmt.Errorf("fail to get tx hashes from mempool: %w", err)
	}
	txIn := types.TxIn{
		Chain:   c.GetChain(),
		MemPool: true,
	}
	maxWorker := c.cfg.ParallelMempoolScan
	if maxWorker == 0 {
		// set default worker to 5
		maxWorker = 5
	}
	sem := semaphore.NewWeighted(int64(maxWorker))
	g, _ := errgroup.WithContext(context.Background())
	total := 0
	lock := &sync.Mutex{}
	for _, h := range hashes {
		// this hash had been processed before , ignore it
		if !c.tryAddToMemPoolCache(h.String()) {
			c.logger.Debug().Msgf("%s had been processed , ignore", h.String())
			continue
		}
		// closure
		txHash := h
		g.Go(func() error {
			ctx := context.TODO()
			if err := sem.Acquire(ctx, 1); err != nil {
				return fmt.Errorf("fail to acquire semaphore: %w", err)
			}
			defer sem.Release(1)
			defer func(startTime time.Time) {
				c.logger.Debug().Msgf("time to scan one tx in mempool: %s", time.Since(startTime).String())
			}(time.Now())
			c.logger.Debug().Msgf("process hash %s", txHash.String())
			result, err := c.client.GetRawTransactionVerbose(txHash)
			if err != nil {
				// if the client fail to get the transaction , it could be the transaction removed , of the local node fail to
				// respond with the transaction, it is safe to ignore it , and continue with the rest
				c.logger.Err(err).Msgf("fail to get raw transaction verbose with hash(%s)", txHash.String())
				return nil
			}
			txInItem, err := c.getTxIn(result, height, true)
			if err != nil {
				c.logger.Debug().Err(err).Msg("fail to get TxInItem")
				return nil
			}
			if txInItem.IsEmpty() {
				return nil
			}
			lock.Lock()
			defer lock.Unlock()
			txIn.TxArray = append(txIn.TxArray, txInItem)
			return nil
		})
		total++
		// even it didn't finish scan all the mempool tx, but still yield here , so as block scanner can continue to scan a committed block
		if total >= MaxMempoolScanPerTry {
			break
		}
	}
	if err := g.Wait(); err != nil {
		c.logger.Err(err).Msgf("fail to scan mempool")
	}
	txIn.Count = strconv.Itoa(len(txIn.TxArray))
	return txIn, nil
}

// FetchMemPool retrieves txs from mempool
func (c *Client) FetchMemPool(height int64) (types.TxIn, error) {
	return c.getMemPool(height)
}

// FetchTxs retrieves txs for a block height
func (c *Client) FetchTxs(height, chainHeight int64) (types.TxIn, error) {
	txIn := types.TxIn{
		Chain:   common.BTCChain,
		TxArray: nil,
	}
	block, err := c.getBlock(height)
	if err != nil {
		if rpcErr, ok := err.(*btcjson.RPCError); ok && rpcErr.Code == btcjson.ErrRPCInvalidParameter {
			return txIn, btypes.ErrUnavailableBlock
		}
		return txIn, fmt.Errorf("fail to get block: %w", err)
	}

	// if somehow the block is not valid
	if block.Hash == "" && block.PreviousHash == "" {
		return txIn, fmt.Errorf("fail to get block: %w", err)
	}

	// Every tx is matched against the asgard addresses. If MAYAChain cannot be read,
	// every inbound would look unrelated without a cached list, and an inbound to a
	// vault that became active since the last refresh would with a stale one. The
	// block would be skipped for good, so retry it instead.
	if _, asgardErr := c.getAsgardAddresses(); asgardErr != nil {
		return txIn, fmt.Errorf("%w: fail to get asgard addresses: %w", btypes.ErrRetryableBlockScan, asgardErr)
	}
	c.currentBlockHeight.Store(height)
	rescan, err := c.processReorg(block)
	if err != nil {
		// the block metas keep the old hashes: the retry detects the re-org again
		return txIn, fmt.Errorf("%w: fail to process bitcoin re-org: %w", btypes.ErrRetryableBlockScan, err)
	}
	var reScannedTxs []types.TxIn
	if rescan != nil {
		reScannedTxs = rescan.txIns
	}
	if len(reScannedTxs) > 0 {
		for _, item := range reScannedTxs {
			if len(item.TxArray) == 0 {
				continue
			}
			txIn.TxArray = append(txIn.TxArray, item.TxArray...)
		}
	}

	blockMeta, err := c.temporalStorage.GetBlockMeta(block.Height)
	if err != nil {
		return types.TxIn{}, fmt.Errorf("fail to get block meta from storage: %w", err)
	}
	if blockMeta == nil {
		blockMeta = utxo.NewBlockMeta(block.PreviousHash, block.Height, block.Hash)
	} else {
		blockMeta.PreviousHash = block.PreviousHash
		blockMeta.BlockHash = block.Hash
	}

	if err = c.temporalStorage.SaveBlockMeta(block.Height, blockMeta); err != nil {
		return types.TxIn{}, fmt.Errorf("fail to save block meta into storage: %w", err)
	}
	pruneHeight := height - c.cfg.BlockScanner.MaxReorgRescanBlocks
	if pruneHeight > 0 {
		defer func() {
			if err = c.temporalStorage.PruneBlockMeta(pruneHeight, c.canDeleteBlock); err != nil {
				c.logger.Err(err).Msgf("fail to prune block meta, height(%d)", pruneHeight)
			}
			if err = c.temporalStorage.PruneObservedTxBeforeHeight(pruneHeight); err != nil {
				c.logger.Err(err).Msgf("fail to prune observed txs, height(%d)", pruneHeight)
			}
		}()
	}

	txInBlock, err := c.extractTxs(block)
	if err != nil {
		return types.TxIn{}, fmt.Errorf("fail to extract txIn from block: %w", err)
	}
	// The txs are tracked as observed only now, in one write, and then the
	// re-org is saved: a scan that failed before has written neither, so its
	// retry rescans and reports every tx.
	txIn.TxArray, err = c.temporalStorage.TrackObservedTxIns(append(txIn.TxArray, txInBlock.TxArray...))
	if err != nil {
		return types.TxIn{}, fmt.Errorf("%w: fail to track observed txs: %w", btypes.ErrRetryableBlockScan, err)
	}
	c.commitReorg(rescan)
	c.updateNetworkInfo()

	// report network fee if within flexibility blocks of tip
	if chainHeight-height <= c.cfg.BlockScanner.ObservationFlexibilityBlocks {
		if err := c.sendNetworkFee(height); err != nil {
			c.logger.Err(err).Msg("fail to send network fee")
		}
	}

	txIn.Count = strconv.Itoa(len(txIn.TxArray))
	// claim the flag atomically: a Load then Store lets two callers both start a
	// consolidation (THORNode !4594)
	if c.consolidateInProgress.CompareAndSwap(false, true) {
		// try to consolidate UTXOs
		c.wg.Add(1)
		go c.consolidateUTXOs()
	}
	return txIn, nil
}

func (c *Client) canDeleteBlock(blockMeta *utxo.BlockMeta) bool {
	if blockMeta == nil {
		return true
	}
	for _, tx := range blockMeta.SelfTransactions {
		if result, err := c.client.GetMempoolEntry(tx); err == nil && result != nil {
			c.logger.Info().Msgf("tx: %s still in mempool , block can't be deleted", tx)
			return false
		}
	}
	return true
}

func (c *Client) updateNetworkInfo() {
	networkInfo, err := c.client.GetNetworkInfo()
	if err != nil {
		c.logger.Err(err).Msg("fail to get network info")
		return
	}
	amt, err := btcutil.NewAmount(networkInfo.RelayFee)
	if err != nil {
		c.logger.Err(err).Msg("fail to get minimum relay fee")
		return
	}
	c.minRelayFeeSats.Store(uint64(amt.ToUnit(btcutil.AmountSatoshi)))
}

// maxNetworkFeeRate is the highest fee rate (sats/vbyte) posted as network fee. It is
// the rate at which buildTx caps the fee of a signed tx (0.1 BTC per kvB), so the
// posted rate never asks users for gas that the signer would not pay.
const maxNetworkFeeRate = uint64(defaultMaxBTCFeeRate) / 1024

// networkFeeRate turns a block's average fee rate into the rate posted to MAYAChain:
// at least the minimum relay fee for an average tx and at most maxNetworkFeeRate.
// Without the cap a miner filling one block with self-paid high-fee txs sets the
// outbound fee of every user until the next fee update.
func (c *Client) networkFeeRate(avgFeeRate uint64) uint64 {
	feeRate := avgFeeRate
	minRelayFeeSats := c.minRelayFeeSats.Load()
	if EstimateAverageTxSize*feeRate < minRelayFeeSats {
		feeRate = minRelayFeeSats / EstimateAverageTxSize
		if feeRate*EstimateAverageTxSize < minRelayFeeSats {
			feeRate++
		}
	}
	if feeRate > maxNetworkFeeRate {
		c.logger.Warn().Uint64("fee_rate", feeRate).Uint64("max", maxNetworkFeeRate).Msg("block fee rate above the maximum, posting the maximum")
		feeRate = maxNetworkFeeRate
	}
	return feeRate
}

func (c *Client) sendNetworkFee(height int64) error {
	result, err := c.client.GetBlockStats(height, nil)
	if err != nil {
		return fmt.Errorf("fail to get block stats")
	}
	// fee rate and tx size should not be 0
	if result.AverageFeeRate == 0 {
		return nil
	}
	feeRate := c.networkFeeRate(uint64(result.AverageFeeRate))

	c.m.GetGauge(metrics.GasPrice(common.BTCChain)).Set(float64(feeRate))
	if c.lastFeeRate.Load() != feeRate {
		c.m.GetCounter(metrics.GasPriceChange(common.BTCChain)).Inc()
	}

	c.lastFeeRate.Store(feeRate)
	txid, err := c.bridge.PostNetworkFee(height, common.BTCChain, uint64(EstimateAverageTxSize), feeRate)
	if err != nil {
		return fmt.Errorf("fail to post network fee to thornode: %w", err)
	}
	c.logger.Debug().Str("txid", txid.String()).Msg("send network fee to THORNode successfully")
	return nil
}

// getBlock retrieves block from chain for a block height
func (c *Client) getBlock(height int64) (*btcjson.GetBlockVerboseTxResult, error) {
	hash, err := c.client.GetBlockHash(height)
	if err != nil {
		return &btcjson.GetBlockVerboseTxResult{}, err
	}
	return c.client.GetBlockVerboseTx(hash)
}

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

func (c *Client) isRBFEnabled(tx *btcjson.TxRawResult) bool {
	for _, vin := range tx.Vin {
		if vin.Sequence < (0xffffffff - 1) {
			return true
		}
	}
	return false
}

func (c *Client) getTxIn(tx *btcjson.TxRawResult, height int64, isMemPool bool) (*types.TxInItem, error) {
	if c.ignoreTx(tx, height) {
		c.logger.Debug().Int64("height", height).Str("tx", tx.Hash).Msg("ignore tx not matching format")
		return nil, nil
	}
	// RBF enabled transaction will not be observed until it get committed to block
	if c.isRBFEnabled(tx) && isMemPool {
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
			c.logger.Debug().Int64("height", height).Str("tx", tx.Hash).Msg("ignore tx not matching format")
			return nil, nil
		}
		return nil, fmt.Errorf("fail to get output from tx: %w", err)
	}
	addresses := c.getAddressesFromScriptPubKey(output.ScriptPubKey)
	if len(addresses) == 0 {
		return nil, fmt.Errorf("fail to get addresses from script pub key")
	}
	toAddr := addresses[0]
	// If a UTXO is outbound , there is no need to validate the UTXO against mutisig
	if c.isAsgardAddress(toAddr) {
		if !c.isValidUTXO(output.ScriptPubKey.Hex) {
			return nil, fmt.Errorf("invalid utxo")
		}
	}

	amount, err := btcutil.NewAmount(output.Value)
	if err != nil {
		return nil, fmt.Errorf("fail to parse float64: %w", err)
	}
	amt := uint64(amount.ToUnit(btcutil.AmountSatoshi))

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
			common.NewCoin(common.BTCAsset, cosmos.NewUint(amt)),
		},
		Memo: memo,
		Gas:  gas,
	}, nil
}

// extractTxs extracts txs from a block to type TxIn
func (c *Client) extractTxs(block *btcjson.GetBlockVerboseTxResult) (types.TxIn, error) {
	txIn := types.TxIn{
		Chain:   c.GetChain(),
		MemPool: false,
	}
	var txItems []*types.TxInItem
	for idx, tx := range block.Tx {
		// mempool transaction get committed to block , thus remove it from mempool cache
		c.removeFromMemPoolCache(tx.Hash)
		txInItem, err := c.getTxIn(&block.Tx[idx], block.Height, false)
		if err != nil {
			// a funding tx the node could not look up now may be a deposit's
			if btypes.IsRetryableBlockScanError(err) {
				return types.TxIn{}, fmt.Errorf("fail to get TxInItem of tx %s: %w", tx.Txid, err)
			}
			c.logger.Debug().Err(err).Msg("fail to get TxInItem")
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
		// tracked as observed by FetchTxs once the block is scanned
		observed, err := c.temporalStorage.IsObservedTx(txInItem.Tx)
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

// ignoreTx checks if we can already ignore a tx according to preset rules
// Allow up to 10 Vouts with value and 2 OP_RETURN Vouts (for getMemo appending).
func (c *Client) ignoreTx(tx *btcjson.TxRawResult, height int64) bool {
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
		amount, err := btcutil.NewAmount(vout.Value)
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

func (c *Client) getAddressesFromScriptPubKey(scriptPubKey btcjson.ScriptPubKeyResult) []string {
	addresses := scriptPubKey.Addresses
	if len(addresses) > 0 {
		return addresses
	}

	if len(scriptPubKey.Hex) == 0 {
		return nil
	}
	buf, err := hex.DecodeString(scriptPubKey.Hex)
	if err != nil {
		c.logger.Err(err).Msg("fail to hex decode script pub key")
		return nil
	}
	_, extractedAddresses, _, err := txscript.ExtractPkScriptAddrs(buf, c.getChainCfg())
	if err != nil {
		c.logger.Err(err).Msg("fail to extract addresses from script pub key")
		return nil
	}
	for _, item := range extractedAddresses {
		addresses = append(addresses, item.String())
	}
	return addresses
}

// getOutput retrieve the correct output for both inbound
// outbound tx.
// logic is if sender is a vault then prefer the first Vout with value,
// else prefer the first Vout with value that's to a vault
func (c *Client) getOutput(sender string, tx *btcjson.TxRawResult, consolidate bool) (btcjson.Vout, error) {
	isSenderAsgard := c.isAsgardAddress(sender)
	for _, vout := range tx.Vout {
		if strings.EqualFold(vout.ScriptPubKey.Type, "nulldata") {
			continue
		}
		amount, err := btcutil.NewAmount(vout.Value)
		if err != nil {
			c.logger.Err(err).Msg("fail to convert vout value to amount")
			continue
		}
		if amount <= 0 {
			continue
		}
		addresses := c.getAddressesFromScriptPubKey(vout.ScriptPubKey)
		if len(addresses) != 1 {
			// If more than one address, ignore this Vout.
			// TODO check what we do if get multiple addresses
			continue
		}
		receiver := addresses[0]
		// To be observed, either the sender or receiver must be an observed THORChain vault;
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
	return btcjson.Vout{}, btypes.ErrFailOutputMatchCriteria
}

// getSender returns sender address for a btc tx, using vin:0
func (c *Client) getSender(tx *btcjson.TxRawResult) (string, error) {
	if len(tx.Vin) == 0 {
		return "", fmt.Errorf("no vin available in tx")
	}
	txHash, err := chainhash.NewHashFromStr(tx.Vin[0].Txid)
	if err != nil {
		return "", fmt.Errorf("fail to get tx hash from tx id string,err: %w", err)
	}
	vinTx, err := c.client.GetRawTransactionVerbose(txHash)
	if err != nil {
		return "", lookupError("fail to query raw tx from btcd", err)
	}
	vout, err := prevOutput(vinTx, tx.Vin[0].Vout)
	if err != nil {
		return "", err
	}
	// Bare multisig [victim, attacker] signed by the attacker would otherwise be
	// attributed to addresses[0], the victim (THORNode 928fbdfa9). P2SH and P2WSH
	// multisig resolve to their own single script address and stay accepted.
	if !c.isValidUTXO(vout.ScriptPubKey.Hex) {
		return "", fmt.Errorf("sender utxo must be single-sig")
	}
	addresses := c.getAddressesFromScriptPubKey(vout.ScriptPubKey)
	if len(addresses) == 0 {
		return "", fmt.Errorf("no address available in vout")
	}
	return addresses[0], nil
}

// lookupError classifies a failed funding-tx lookup (utxo.LookupError): only
// an answer of the node that stays the same on a retry skips the tx.
func lookupError(action string, err error) error {
	var rpcErr *btcjson.RPCError
	if !errors.As(err, &rpcErr) {
		rpcErr = nil
	}
	return utxo.LookupError(action, err, rpcErr)
}

// prevOutput returns output idx of the funding tx vinTx. A nil tx, an index past
// the last output or an output whose n differs is an error, never a panic or a
// different output.
func prevOutput(vinTx *btcjson.TxRawResult, idx uint32) (btcjson.Vout, error) {
	if vinTx == nil {
		return btcjson.Vout{}, fmt.Errorf("prevout tx not found")
	}
	if uint64(idx) >= uint64(len(vinTx.Vout)) {
		return btcjson.Vout{}, fmt.Errorf("prevout index %d out of range, tx %s has %d outputs", idx, vinTx.Txid, len(vinTx.Vout))
	}
	vout := vinTx.Vout[idx]
	if vout.N != idx {
		return btcjson.Vout{}, fmt.Errorf("prevout index %d does not match output n %d of tx %s", idx, vout.N, vinTx.Txid)
	}
	return vout, nil
}

// getMemo returns memo for a btc tx, using vout OP_RETURN
func (c *Client) getMemo(tx *btcjson.TxRawResult) (string, error) {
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
	return opReturns, nil
}

// getGas returns gas for a btc tx (sum vin - sum vout)
func (c *Client) getGas(tx *btcjson.TxRawResult) (common.Gas, error) {
	var sumVin uint64
	for _, vin := range tx.Vin {
		txHash, err := chainhash.NewHashFromStr(vin.Txid)
		if err != nil {
			return common.Gas{}, fmt.Errorf("fail to get tx hash from tx id string")
		}
		vinTx, err := c.client.GetRawTransactionVerbose(txHash)
		if err != nil {
			return common.Gas{}, lookupError("fail to query raw tx from bitcoin node", err)
		}

		prev, err := prevOutput(vinTx, vin.Vout)
		if err != nil {
			return nil, err
		}
		amount, err := btcutil.NewAmount(prev.Value)
		if err != nil {
			return nil, err
		}
		sumVin += uint64(amount.ToUnit(btcutil.AmountSatoshi))
	}
	var sumVout uint64
	for _, vout := range tx.Vout {
		amount, err := btcutil.NewAmount(vout.Value)
		if err != nil {
			return nil, err
		}
		sumVout += uint64(amount.ToUnit(btcutil.AmountSatoshi))
	}
	if sumVout > sumVin {
		return nil, fmt.Errorf("outputs (%d) exceed inputs (%d)", sumVout, sumVin)
	}
	totalGas := sumVin - sumVout
	return common.Gas{
		common.NewCoin(common.BTCAsset, cosmos.NewUint(totalGas)),
	}, nil
}

// registerAddressInWalletAsWatch make a RPC call to import the address relevant to the given pubkey
// in wallet as watch only , so as when bifrost call ListUnspent , it will return appropriate result
func (c *Client) registerAddressInWalletAsWatch(pkey common.PubKey) error {
	addr, err := pkey.GetAddress(common.BTCChain)
	if err != nil {
		return fmt.Errorf("fail to get BTC address from pubkey(%s): %w", pkey, err)
	}
	err = c.createWallet("")
	if err != nil {
		return err
	}
	c.logger.Info().Msgf("import address: %s", addr.String())
	return c.client.ImportAddressRescan(addr.String(), "", false)
}

func (c *Client) createWallet(name string) error {
	walletNameJSON, err := json.Marshal(name)
	if err != nil {
		return err
	}
	falseJSON, err := json.Marshal(false)
	if err != nil {
		return err
	}

	_, err = c.client.RawRequest("createwallet", []json.RawMessage{
		walletNameJSON,
		falseJSON,
		falseJSON,
		json.RawMessage([]byte("\"\"")),
		falseJSON,
		falseJSON,
	})
	if err != nil {
		// ignore code -4 which means wallet already exists
		if strings.HasPrefix(err.Error(), "-4") {
			return nil
		}
		return err
	}
	return nil
}

// RegisterPublicKey register the given pubkey to bitcoin wallet
func (c *Client) RegisterPublicKey(pkey common.PubKey) error {
	return c.registerAddressInWalletAsWatch(pkey)
}

func (c *Client) getCoinbaseValue(blockHeight int64) (int64, error) {
	hash, err := c.client.GetBlockHash(blockHeight)
	if err != nil {
		return 0, fmt.Errorf("fail to get block hash:%w", err)
	}
	result, err := c.client.GetBlockVerboseTx(hash)
	if err != nil {
		return 0, fmt.Errorf("fail to get block verbose tx: %w", err)
	}
	for _, tx := range result.Tx {
		if len(tx.Vin) == 1 && tx.Vin[0].IsCoinBase() {
			total := float64(0)
			for _, opt := range tx.Vout {
				total += opt.Value
			}
			amt, err := btcutil.NewAmount(total)
			if err != nil {
				return 0, fmt.Errorf("fail to parse amount: %w", err)
			}
			return int64(amt), nil
		}
	}
	return 0, fmt.Errorf("fail to get coinbase value")
}

// getBlockRequiredConfirmation find out how many confirmation the given txIn need to have before it can be send to BASEChain
func (c *Client) getBlockRequiredConfirmation(txIn types.TxIn, height int64) (int64, error) {
	// On error this is the last known list, or none. Fail closed either way: a
	// vault spend left out of the list counts as inbound value and only raises the
	// confirmations required, while returning early would require none.
	asgardAddresses, err := c.getAsgardAddresses()
	if err != nil {
		c.logger.Err(err).Msg("fail to get asgard addresses")
	}
	totalTxValue := txIn.GetTotalTransactionValue(common.BTCAsset, asgardAddresses)
	totalFeeAndSubsidy, err := c.getCoinbaseValue(height)
	if err != nil {
		c.logger.Err(err).Msg("fail to get coinbase value")
	}
	confMul, err := utxo.GetConfMulBasisPoint(c.GetChain().String(), c.bridge)
	if err != nil {
		c.logger.Err(err).Msgf("fail to get conf multiplier mimir value for %s", c.GetChain().String())
	}
	if totalFeeAndSubsidy == 0 {
		var cbValue btcutil.Amount
		cbValue, err = btcutil.NewAmount(c.cfg.ChainID.DefaultCoinbase())
		if err != nil {
			return 0, fmt.Errorf("fail to get default coinbase value: %w", err)
		}
		totalFeeAndSubsidy = int64(cbValue)
	}
	confValue := common.GetUncappedShare(confMul, cosmos.NewUint(constants.MaxBasisPts), cosmos.SafeUintFromInt64(totalFeeAndSubsidy))
	confirm := totalTxValue.Quo(confValue).Uint64()
	confirm, err = utxo.MaxConfAdjustment(confirm, c.GetChain().String(), c.bridge)
	if err != nil {
		c.logger.Err(err).Msgf("fail to get max conf value adjustment for %s", c.GetChain().String())
	}
	c.logger.Info().Msgf("totalTxValue:%s,total fee and Subsidy:%d,confirmation:%d", totalTxValue, totalFeeAndSubsidy, confirm)
	return int64(confirm), nil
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
		return 0
	}
	return confirm
}

// ConfirmationCountReady will be called by observer before send the txIn to mayachain
// confirmation counting is on block level , refer to https://medium.com/coinmonks/1confvalue-a-simple-pow-confirmation-rule-of-thumb-a8d9c6c483dd for detail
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
	return (c.currentBlockHeight.Load() - blockHeight) >= confirm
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
