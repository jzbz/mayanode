package zcash

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	stdsync "sync/atomic"

	"github.com/blang/semver"
	"github.com/pkg/errors"

	"github.com/btcsuite/btcd/chaincfg/chainhash"
	"github.com/btcsuite/btcutil"

	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"go.uber.org/atomic"

	tssp "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/tss"

	"github.com/btcsuite/btcd/btcec"
	"github.com/btcsuite/btcd/btcjson"

	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	tmcrypto "github.com/tendermint/tendermint/crypto"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	stypes "gitlab.com/mayachain/mayanode/bifrost/exinfo"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/txscript"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	mtypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// BlockCacheSize the number of block meta that get store in storage.
const (
	BlockCacheSize      = 100
	MaximumConfirmation = 99999999
	MaxAsgardAddresses  = 100
	maxUTXOsToSpend     = 10
	MinUTXOConfirmation = 1  // MinUTXOConfirmation UTXO that has less confirmation then this will not be spent , unless it is yggdrasil
	expiryHeightDelta   = 35 // Preserve MAYA's existing maximum transaction lifetime.

	// networkFeeReportInterval is the ZEC-block interval for periodic fee reports.
	// From MAYA 1.133, quorum-approved reports also advance the ZEC height used
	// for signing expiry, even with unchanged fees and no new deposits.
	networkFeeReportInterval = 10

	// defaultZECMaxTrialDecryptionsPerBlock is the fallback ceiling on
	// Sapling/Orchard trial decryptions per block used when the Mimir key
	// ZECMaxTrialDecryptionsPerBlock is unset or non-positive. Mirrors
	// constants/constants_current.go so an operator that never sets the mimir
	// still gets bounded work (Least Authority Issue E).
	defaultZECMaxTrialDecryptionsPerBlock int64 = 100
)

type decryptedShieldedOutput struct {
	address string
	memo    string
	amount  uint64
}

type zcashPrevoutKey struct {
	txid  string
	index uint32
}

type zcashPrevout struct {
	value        float64
	scriptPubKey btcjson.ScriptPubKeyResult
}

const zcashPrevoutCacheLimit = 8192

// Package level hooks so tests can override
var (
	decryptSaplingMemo     = zec.DecryptSaplingMemo
	decryptOrchardMemo     = zec.DecryptOrchardMemo
	decryptShieldedOutputs = zec.DecryptShieldedOutputs
)

// Client observes zcash chain and allows to sign and broadcast tx
type Client struct {
	// Scanner-owned flags cache config only within one extract pass.
	shieldedConfigInBlock    bool
	shieldedConfigLoaded     bool
	prevoutCacheMu           sync.Mutex
	prevoutCache             map[zcashPrevoutKey]zcashPrevout
	prevoutCacheOrder        []zcashPrevoutKey
	prevoutCacheNext         int
	logger                   zerolog.Logger
	cfg                      config.BifrostChainConfiguration
	m                        *metrics.Metrics
	chain                    common.Chain
	blockScanner             *blockscanner.BlockScanner
	temporalStorage          storage
	bridge                   mayaclient.MayachainBridge
	globalErrataQueue        chan<- types.ErrataBlock
	nodePubKey               common.PubKey
	nodeAddress              common.Address
	currentBlockHeight       *atomic.Int64
	asgardCache              stdsync.Pointer[utxo.AsgardCache]
	shieldedMemoEnabled      bool
	shieldedMemoTrialEnabled bool
	shieldedMemoUA           string
	shieldedUIVK             string
	shieldedSaplingIVKBytes  []byte
	shieldedOrchardIVKBytes  []byte
	shieldedTrialLimit       int64
	shieldedTrialsThisBlock  int64
	lastShieldedTrialHeight  int64
	tssKeySigner             *tss.KeySign
	wg                       *sync.WaitGroup
	lastFeeRate              stdsync.Uint64
	signerLock               *sync.Mutex
	vaultLocks               map[string]*sync.Mutex
	consolidateInProgress    *atomic.Bool
	signerCacheManager       *signercache.CacheManager
	stopchan                 chan struct{}
	ksWrapper                *KeySignWrapper
	client                   *rpc.ZcashClient
}

// NewClient generates a new Client
func NewClient(
	thorKeys *mayaclient.Keys,
	cfg config.BifrostChainConfiguration,
	server *tssp.TssServer,
	bridge mayaclient.MayachainBridge,
	m *metrics.Metrics,
) (*Client, error) {
	logger := log.Logger.With().Str("module", "zcash").Logger()

	rpcClient, err := rpc.NewZcashClient(cfg.RPCHost, cfg.UserName, cfg.Password, 10, logger)
	if err != nil {
		logger.Fatal().Err(err).Msg("Failed to create Zcash rpc client")
	}

	tssKm, err := tss.NewKeySign(server, bridge)
	if err != nil {
		return nil, fmt.Errorf("fail to create tss signer: %w", err)
	}
	var thorPrivateKey cryptotypes.PrivKey
	thorPrivateKey, err = thorKeys.GetPrivateKey()
	if err != nil {
		return nil, fmt.Errorf("fail to get MAYAChain private key: %w", err)
	}

	var ksWrapper *KeySignWrapper
	var zecPrivateKey *btcec.PrivateKey
	zecPrivateKey, err = getZECPrivateKey(thorPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("fail to convert private key for ZEC: %w", err)
	}
	ksWrapper, err = NewKeySignWrapper(zecPrivateKey, tssKm)
	if err != nil {
		return nil, fmt.Errorf("fail to create keysign wrapper: %w", err)
	}

	var temp tmcrypto.PubKey
	temp, err = codec.ToTmPubKeyInterface(thorPrivateKey.PubKey())
	if err != nil {
		return nil, fmt.Errorf("fail to get tm pub key: %w", err)
	}

	var nodePubKey common.PubKey
	nodePubKey, err = common.NewPubKeyFromCrypto(temp)
	if err != nil {
		return nil, fmt.Errorf("fail to get the node pubkey: %w", err)
	}

	var nodeAddress common.Address
	nodeAddress, err = nodePubKey.GetAddress(common.ZECChain)
	if err != nil {
		return nil, fmt.Errorf("fail to get vault address: %w", err)
	}

	err = zec.InitZec()
	if err != nil {
		return nil, fmt.Errorf("fail to initialize zec library: %w", err)
	}

	c := &Client{
		logger:                logger,
		cfg:                   cfg,
		m:                     m,
		chain:                 cfg.ChainID,
		client:                rpcClient,
		ksWrapper:             ksWrapper,
		bridge:                bridge,
		nodePubKey:            nodePubKey,
		nodeAddress:           nodeAddress,
		tssKeySigner:          tssKm,
		wg:                    &sync.WaitGroup{},
		signerLock:            &sync.Mutex{},
		vaultLocks:            make(map[string]*sync.Mutex),
		stopchan:              make(chan struct{}),
		consolidateInProgress: atomic.NewBool(false),
		currentBlockHeight:    atomic.NewInt64(0),
	}
	estimatedFeeRate, err := getMaxGasForInputs(maxUTXOsToSpend, zec.Zip317Original)
	if err != nil {
		return nil, fmt.Errorf("fail to estimate initial fee rate: %w", err)
	}
	c.lastFeeRate.Store(estimatedFeeRate)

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

	signerCacheManager, err := signercache.NewSignerCacheManager(storage.GetInternalDb())
	if err != nil {
		return nil, fmt.Errorf("fail to create signer cache manager,err: %w", err)
	}
	c.signerCacheManager = signerCacheManager

	return c, nil
}

// Start starts the block scanner
func (c *Client) Start(globalTxsQueue chan types.TxIn, globalErrataQueue chan types.ErrataBlock, exInfoDispatcher stypes.ExInfoDispatcher) {
	c.globalErrataQueue = globalErrataQueue
	c.tssKeySigner.Start()
	c.logger.Info().Msgf("Starting ZCASH blockscanner")
	c.blockScanner.Start(globalTxsQueue, exInfoDispatcher)
	c.wg.Add(1)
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

// GetChain returns ZEC Chain
func (c *Client) GetChain() common.Chain {
	return common.ZECChain
}

// GetHeight returns current block height
func (c *Client) GetHeight() (int64, error) {
	height, err := c.client.GetLatestHeight()
	if err != nil {
		return 0, err
	}
	return height, nil
}

// GetNetworkFee returns current chain network fee according to Bifrost.
func (c *Client) GetNetworkFee() (transactionSize, transactionFeeRate uint64) {
	return 1, c.lastFeeRate.Load()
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
	return cosmos.NewUint(3 * c.lastFeeRate.Load())
}

// GetAddress returns address from pubkey
func (c *Client) GetAddress(pubKey common.PubKey) string {
	address, err := pubKey.GetAddress(common.ZECChain)
	if err != nil {
		c.logger.Error().Err(err).Msgf("fail to get pubkey address")
		return ""
	}
	return address.String()
}

// GetAccount returns account with balance for an address
func (c *Client) GetAccount(pkey common.PubKey, height *big.Int) (common.Account, error) {
	if height != nil {
		c.logger.Error().Msg("height was provided but will be ignored")
	}
	address := c.GetAddress(pkey)
	return c.GetAccountByAddress(address, height)
}

// GetVaultAccount resolves the key selected for this chain before querying the vault.
func (c *Client) GetVaultAccount(vault mtypes.Vault, height *big.Int) (common.Account, error) {
	pubKey, err := vault.AlgoPubKey(c.GetChain())
	if err != nil {
		return common.Account{}, err
	}
	return c.GetAccount(pubKey, height)
}

func (c *Client) GetAccountByAddress(address string, _ *big.Int) (common.Account, error) {
	account := common.Account{}
	balance, err := c.client.GetAddressBalance(address)
	if err != nil {
		return account, err
	}

	coins := common.Coins{
		common.NewCoin(common.ZECAsset, cosmos.NewUint(balance)),
	}
	account = common.Account{
		Coins: coins,
	}

	return account, nil
}

// getAsgardAddresses returns the asgard vault addresses. When MAYAChain cannot be
// read it returns the last known addresses (if any) together with the error.
func (c *Client) getAsgardAddresses() ([]common.Address, error) {
	return utxo.GetAsgardAddressesCached(&c.asgardCache, c.cfg.ChainID, c.bridge, constants.MayachainBlockTime)
}

// fetchShieldedMemoConfiguration fetches and caches the shielded memo configuration from the inbound_addresses endpoint
func (c *Client) fetchShieldedMemoConfiguration() error {
	// Fetch fresh configuration from the endpoint
	inboundAddr, err := c.bridge.GetInboundAddressForChain(common.ZECChain)
	if err != nil {
		return fmt.Errorf("fail to get inbound address for ZEC: %w", err)
	}

	// Update cache with new values
	if inboundAddr != nil && inboundAddr.ShieldedMemoConfig != nil {
		c.shieldedMemoEnabled = inboundAddr.ShieldedMemoConfig.Enabled
		if c.shieldedMemoEnabled {
			var shieldedMemoUA, shieldedUIVK string
			if inboundAddr.ShieldedMemoConfig.UnifiedAddress != nil {
				shieldedMemoUA = *inboundAddr.ShieldedMemoConfig.UnifiedAddress
			}
			if inboundAddr.ShieldedMemoConfig.Uivk != nil {
				shieldedUIVK = *inboundAddr.ShieldedMemoConfig.Uivk
			}
			// proceed only if changed
			if c.shieldedMemoUA != shieldedMemoUA || c.shieldedUIVK != shieldedUIVK {
				c.shieldedSaplingIVKBytes = nil
				c.shieldedOrchardIVKBytes = nil
				var parsed zec.ShieldedIvks
				err = func() error {
					if shieldedMemoUA == "" || shieldedUIVK == "" {
						return fmt.Errorf("incomplete configuration of inbound shielded_memo_config for ZEC, shieldedMemoUA: %s, shieldedUIVK: %s", shieldedMemoUA, shieldedUIVK)
					}
					network := c.getChainCfg().Net
					var matches bool
					matches, err = zec.UivkMatchesUnifiedAddress(shieldedUIVK, shieldedMemoUA, network)
					if err != nil {
						return fmt.Errorf("fail to match UIVK with UA: %w", err)
					}
					if !matches {
						return fmt.Errorf("UIVK doesn't match UA in shielded_memo_config")
					}
					parsed, err = zec.DeriveIvksFromUivk(shieldedUIVK, network)
					if err != nil {
						return fmt.Errorf("fail to derive Sapling and Orchard IVKs from UIVK: %w", err)
					}

					return nil
				}()
				if err != nil {
					c.logger.Error().Err(err).Msg("fail to derive IVKs from UIVK in shielded_memo_config")
					c.shieldedMemoEnabled = false
					return fmt.Errorf("fail to derive IVKs from UIVK in shielded_memo_config: %w", err)
				} else {
					// happy path
					c.shieldedMemoUA = shieldedMemoUA
					c.shieldedUIVK = shieldedUIVK
					if c.shieldedSaplingIVKBytes, err = hex.DecodeString(parsed.SaplingIvk); err != nil {
						return fmt.Errorf("invalid sapling IVK (hex decode): %w", err)
					}
					if c.shieldedOrchardIVKBytes, err = hex.DecodeString(parsed.OrchardIvk); err != nil {
						return fmt.Errorf("invalid orchard IVK (hex decode): %w", err)
					}
				}
			}
		} else {
			// disable if shielded memo config is unavailable
			c.shieldedMemoEnabled = false
		}

		// Least Authority Issue E: gate trial decryption separately from
		// shieldedMemoEnabled. Trial decryption is the expensive,
		// attacker-controllable work, so operators can switch it off via the
		// ZECShieldedMemoTrialDecryption mimir while keeping memo support up.
		// Mayanode resolves that mimir (with constant fallback) into
		// trial_decryption_enabled on the inbound address, so there is a
		// single authoritative value and no raw-mimir sentinel to interpret.
		c.shieldedMemoTrialEnabled = c.shieldedMemoEnabled && inboundAddr.ShieldedMemoConfig.TrialDecryptionEnabled

		// update trial decryption config if shielded memo enabled
		if c.shieldedMemoEnabled {
			limit, err := c.bridge.GetMimir(constants.ZECMaxTrialDecryptionsPerBlock.String())
			if err != nil {
				return fmt.Errorf("fail to get %s mimir: %w", constants.ZECMaxTrialDecryptionsPerBlock, err)
			}
			// Least Authority Issue E: unset/negative Mimir must resolve to the
			// advertised default (100) rather than 0 (which is documented as
			// "unlimited" and would let an attacker-funded shielded transaction
			// force unbounded Orchard/Sapling trial-decryption work).
			if limit <= 0 {
				limit = defaultZECMaxTrialDecryptionsPerBlock
			}
			c.shieldedTrialLimit = limit
		}

		c.logger.Info().
			Bool("enabled", c.shieldedMemoEnabled).
			Str("ua", c.shieldedMemoUA).
			Str("uivk_len", fmt.Sprintf("%d", len(c.shieldedUIVK))).
			Msg("refreshed shielded memo configuration")
	}

	return nil
}

// errShieldedTrialLimitExhausted makes the scanner retry the same height.
// Completed trials are persisted so each retry spends its budget on new txs.
var errShieldedTrialLimitExhausted = fmt.Errorf("shielded memo trial limit reached for current scan pass: %w", btypes.ErrBlockScanInProgress)

// errZcashScanRetry means a transaction could not be classified completely.
// FetchTxs must fail the whole block so the scanner retries it instead of
// advancing past a possibly valid deposit.
var errZcashScanRetry = fmt.Errorf("%w: zcash scan must be retried", btypes.ErrRetryableBlockScan)

// Keep the narrower name for shielded memo failures and existing call sites.
var errShieldedMemoRetry = errZcashScanRetry

// errSenderNotVault marks a getSender failure that is structural, not a fetch
// failure: the first transparent input resolved but is not a single transparent
// address (bare multisig, no address, or an unparsable txid). Our vaults always
// spend single-sig transparent inputs, so such a tx cannot be our outbound. The
// ignore path drops it rather than retrying, so an adversarial tx cannot wedge
// the scanner. A prevout that simply could not be fetched is NOT this error.
var errSenderNotVault = errors.New("sender is not a single transparent vault input")

// consumeShieldedTrialAttempt charges one unit of the per-block trial budget.
// It is called once per TRANSACTION (not per decryption attempt), so the
// budget boundary is tx-aligned: a transaction either gets its full
// Orchard+Sapling trial or none, which keeps exhaustion deterministic for
// every node scanning the same block contents.
func (c *Client) consumeShieldedTrialAttempt(height int64) error {
	if c.lastShieldedTrialHeight != height {
		c.shieldedTrialsThisBlock = 0
		c.lastShieldedTrialHeight = height
	}
	if !c.shieldedMemoTrialEnabled { // sanity check - callers must gate on shieldedMemoTrialEnabled first
		return fmt.Errorf("cannot consume shielded trial attempt when shielded trial decryption is disabled")
	}
	if c.shieldedTrialLimit > 0 && c.shieldedTrialsThisBlock >= c.shieldedTrialLimit {
		return errShieldedTrialLimitExhausted
	}
	c.shieldedTrialsThisBlock++
	return nil
}

func (c *Client) isAsgardAddress(addressToCheck string) bool {
	addresses, err := c.getAsgardAddresses()
	if err != nil {
		c.logger.Err(err).Msgf("fail to get asgard addresses")
		// keep matching against the last known addresses, if there are any
		if len(addresses) == 0 {
			return false
		}
	}
	for _, addr := range addresses {
		if strings.EqualFold(addr.String(), addressToCheck) {
			return true
		}
	}
	return false
}

// isFromAsgard returns true if the tx is from asgard and false if not or on error.
func (c *Client) isFromAsgard(txID string) bool {
	// Get the transaction
	tx, err := c.client.GetRawTransactionVerboseZec(txID)
	if err != nil {
		c.logger.Error().Err(err).Str("txid", txID).Msg("fail to get tx")
		return false
	}

	// get the sender
	sender, err := c.getSender(tx)
	if err != nil {
		c.logger.Error().Err(err).Str("txid", txID).Msg("fail to get sender")
		return false
	}

	// check if the sender is an asgard address
	return c.isAsgardAddress(sender)
}

// OnObservedTxIn gets called from observer when we have a valid observation
// For zcash chain client, the observer is on the Rust side and records
// the UTXO/Shielded notes in its database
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

func (c *Client) processReorg(block *rpc.BlockWithTx) ([]types.TxIn, error) {
	previousHeight := block.Height - 1
	prevBlockMeta, err := c.temporalStorage.GetBlockMeta(previousHeight)
	if err != nil {
		return nil, fmt.Errorf("fail to get block meta of height(%d) : %w", previousHeight, err)
	}
	if prevBlockMeta != nil && !strings.EqualFold(prevBlockMeta.BlockHash, block.PreviousHash) {
		if _, reorgErr := c.reConfirmTx(block.Height); reorgErr != nil {
			return nil, reorgErr
		}
	}
	// Hashes may already have been refreshed by an earlier, exhausted fetch.
	// Persisted pending flags retain those rescans across retries and restarts.
	blockHeights, err := c.temporalStorage.GetPendingZcashRescans()
	if err != nil {
		return nil, err
	}
	var txIns []types.TxIn
	for _, item := range blockHeights {
		c.logger.Info().Msgf("rescan block height: %d", item)
		b, err := c.getBlock(item)
		if err != nil {
			return nil, fmt.Errorf("fail to get rescan block %d: %w", item, err)
		}
		txIn, err := c.extractTxs(b)
		if err != nil {
			return nil, fmt.Errorf("fail to extract rescan block %d: %w", item, err)
		}

		if len(txIn.TxArray) == 0 {
			continue
		}
		txIns = append(txIns, txIn)
	}
	return txIns, nil
}

// reConfirmTx walks backward from the provided reorg height until a common ancestor is found.
// For every diverged block, transactions that no longer exist are sent as errata and the
// block meta hash is refreshed from the current chain.
func (c *Client) reConfirmTx(height int64) ([]int64, error) {
	var rescanBlockHeights []int64
	var updatedMetas []*utxo.BlockMeta
	var errataBlocks []types.ErrataBlock

	earliestHeight := height - c.cfg.BlockScanner.MaxReorgRescanBlocks
	if earliestHeight < 1 {
		earliestHeight = 1
	}

	// The current block isn't yet in storage, so start at previous height.
	for i := height - 1; i >= earliestHeight; i-- {
		blockMeta, err := c.temporalStorage.GetBlockMeta(i)
		if err != nil {
			return nil, fmt.Errorf("fail to get block meta %d from local storage: %w", i, err)
		}
		if blockMeta == nil {
			continue
		}

		r, err := c.getBlock(blockMeta.Height)
		if err != nil {
			return nil, fmt.Errorf("fail to get reorg block %d: %w", blockMeta.Height, err)
		}

		// We reached the common ancestor.
		if strings.EqualFold(blockMeta.BlockHash, r.Hash) {
			break
		}

		c.logger.Info().Msgf("re-confirming transactions for height: %d", blockMeta.Height)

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
					Chain: c.cfg.ChainID,
				})
				blockMeta.RemoveCustomerTransaction(tx)
			case reorg.TxStatusUnknown:
				// Non-definitive RPC/node failures should not trigger errata.
				continue
			}
		}
		if len(errataTxs) > 0 {
			errataBlocks = append(errataBlocks, types.ErrataBlock{Height: blockMeta.Height, Txs: errataTxs})
		}

		rescanBlockHeights = append(rescanBlockHeights, blockMeta.Height)

		// Refresh block hash metadata from canonical chain.
		blockMeta.PreviousHash = r.PreviousHash
		blockMeta.BlockHash = r.Hash
		updatedMetas = append(updatedMetas, blockMeta)
	}
	// Discover the entire divergent range before publishing refreshed hashes.
	// Otherwise a mid-walk failure makes the predecessor look canonical and a
	// retry would skip the undiscovered ancestor suffix forever.
	// Preserve enqueue-before-save: a crash may repeat an errata, but cannot
	// erase it from metadata before the observer receives it.
	for _, errata := range errataBlocks {
		c.globalErrataQueue <- errata
	}
	if err := c.temporalStorage.SaveBlockMetas(updatedMetas); err != nil {
		return nil, fmt.Errorf("fail to persist reorg range: %w", err)
	}
	return rescanBlockHeights, nil
}

// confirmTx checks if a tx is valid on chain post reorg.
func (c *Client) confirmTx(txHash *chainhash.Hash) reorg.TxCheckStatus {
	// GetRawTransaction, it should check transaction in mempool as well
	_, err := c.client.GetRawTransactionVerbose(txHash.String())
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
	tx, err := c.client.GetRawTransactionVerbose(item.Tx)
	if err != nil {
		if !isZecTxNotFoundErr(err) {
			c.logger.Warn().Err(err).Msgf("fail to get tx (%s); holding observation", item.Tx)
			return reorg.TxStatusUnknown
		}
		// only definitive once the node has the observed block
		if _, err = c.client.GetBlockHash(item.BlockHeight); err != nil {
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
	case int64(tx.Confirmations) < confirmationRequired:
		// re-mined higher than observed, wait for its own confirmations
		return reorg.TxStatusUnknown
	}
	// a re-mined tx isn't observed twice (FetchTxs keeps only txids CompleteZcashScan
	// newly records), so it finalises from here, at the observed height: every node that
	// observed it there votes the same
	return reorg.TxStatusConfirmed
}

// forgetObservedTx lets a dropped observation be observed again if its tx is mined later
func (c *Client) forgetObservedTx(txID string) {
	if err := c.temporalStorage.UntrackObservedTx(txID); err != nil {
		c.logger.Err(err).Msgf("fail to untrack observed tx: %s", txID)
	}
}

// isZecTxNotFoundErr is reorg.IsUTXOTxNotFoundErr, plus zebrad's answer for a tx it
// has in neither its mempool nor its chain, which comes as a JSON-RPC error over HTTP 200
func isZecTxNotFoundErr(err error) bool {
	if reorg.IsUTXOTxNotFoundErr(err) {
		return true
	}
	var codedErr interface{ ErrorCode() int }
	return errors.As(err, &codedErr) &&
		codedErr.ErrorCode() == int(btcjson.ErrRPCNoTxInfo) &&
		strings.Contains(strings.ToLower(err.Error()), "no such mempool or main chain transaction")
}

// FetchMemPool retrieves txs from mempool
func (c *Client) FetchMemPool(height int64) (types.TxIn, error) {
	return types.TxIn{}, nil
}

// FetchTxs retrieves txs for a block height
func (c *Client) FetchTxs(height, chainHeight int64) (types.TxIn, error) {
	c.shieldedConfigInBlock = true
	c.shieldedConfigLoaded = false
	defer func() { c.shieldedConfigInBlock = false; c.shieldedConfigLoaded = false }()
	txIn := types.TxIn{
		Chain:   c.GetChain(),
		TxArray: nil,
	}
	c.logger.Debug().Msgf("fetch txs for block height: %d", height)
	block, err := c.getBlock(height)
	if err != nil {
		// if rpcErr, ok := err.(*btcjson.RPCError); ok && rpcErr.Code == btcjson.ErrRPCInvalidParameter {
		// 	// this means the tx had been broadcast to chain, it must be another signer finished quicker then us
		// 	return txIn, btypes.ErrUnavailableBlock
		// }
		return txIn, fmt.Errorf("fail to get block: %w", err)
	}
	blockHeight := block.Height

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
	c.logger.Debug().Msgf("stored block height: %d", height)
	c.currentBlockHeight.Store(height)
	reScannedTxs, err := c.processReorg(block)
	if err != nil {
		return types.TxIn{}, fmt.Errorf("fail to process zcash re-org: %w", err)
	}
	if len(reScannedTxs) > 0 {
		for _, item := range reScannedTxs {
			if len(item.TxArray) == 0 {
				continue
			}
			txIn.TxArray = append(txIn.TxArray, item.TxArray...)
		}
	}

	blockMeta, err := c.temporalStorage.GetBlockMeta(blockHeight)
	if err != nil {
		return txIn, fmt.Errorf("fail to get block meta from storage: %w", err)
	}
	if blockMeta == nil {
		blockMeta = utxo.NewBlockMeta(block.PreviousHash, blockHeight, block.Hash)
	} else {
		blockMeta.PreviousHash = block.PreviousHash
		blockMeta.BlockHash = block.Hash
	}

	if err = c.temporalStorage.SaveBlockMeta(blockHeight, blockMeta); err != nil {
		return txIn, fmt.Errorf("fail to save block meta into storage: %w", err)
	}

	txInBlock, err := c.extractTxs(block)
	if err != nil {
		return types.TxIn{}, fmt.Errorf("fail to get txs from blocks: %w", err)
	}
	if len(txInBlock.TxArray) > 0 {
		txIn.TxArray = append(txIn.TxArray, txInBlock.TxArray...)
	}

	observed := make(map[string]int64)
	for _, item := range txIn.TxArray {
		observed[item.Tx] = item.BlockHeight
	}
	newlyObserved, err := c.temporalStorage.CompleteZcashScan(observed)
	if err != nil {
		return types.TxIn{}, fmt.Errorf("fail to complete zcash scan: %w", err)
	}
	// Successful block completion makes cached prevouts unnecessary. Failed
	// scans intentionally retain them so the same height retry avoids repeated
	// parent-transaction RPC calls.
	c.clearPrevoutCache()
	items := txIn.TxArray[:0]
	for _, item := range txIn.TxArray {
		if newlyObserved[item.Tx] {
			items = append(items, item)
			delete(newlyObserved, item.Tx)
		}
	}
	txIn.TxArray = items

	blockMetaPruneHeight := height - c.cfg.BlockScanner.MaxReorgRescanBlocks
	expiryPruneHeight := height - int64(expiryHeightDelta)
	if blockMetaPruneHeight > 0 || expiryPruneHeight > 0 {
		defer func(blockMetaPruneHeight, expiryPruneHeight int64) {
			if blockMetaPruneHeight > 0 {
				if pruneErr := c.temporalStorage.PruneBlockMeta(blockMetaPruneHeight, c.canDeleteBlock); pruneErr != nil {
					c.logger.Err(pruneErr).Msgf("fail to prune block meta, height(%d)", blockMetaPruneHeight)
				}
				if pruneErr := c.temporalStorage.PruneShieldedMemoResults(blockMetaPruneHeight); pruneErr != nil {
					c.logger.Err(pruneErr).Msg("fail to prune shielded memo results")
				}
				if err = c.temporalStorage.PruneObservedTxBeforeHeight(blockMetaPruneHeight); err != nil {
					c.logger.Err(err).Msgf("fail to prune observed txs, height(%d)", blockMetaPruneHeight)
				}
			}
			if expiryPruneHeight > 0 {
				if reconcileErr := c.reconcileExpiredReservations(height); reconcileErr != nil {
					c.logger.Err(reconcileErr).Msgf("fail to reconcile expired ZEC reservations, height(%d)", height)
				}
				if selfErr := c.temporalStorage.PruneSelfUtxos(expiryPruneHeight); selfErr != nil {
					c.logger.Err(selfErr).Msgf("fail to prune self-change utxos, height(%d)", expiryPruneHeight)
				}
			}
		}(blockMetaPruneHeight, expiryPruneHeight)
	}

	if err := c.sendNetworkFee(height, chainHeight); err != nil {
		c.logger.Err(err).Int64("height", height).Msg("fail to send network fee")
	}

	txIn.Count = strconv.Itoa(len(txIn.TxArray))
	if !c.consolidateInProgress.Load() {
		// try to consolidate UTXOs
		c.wg.Add(1)
		c.consolidateInProgress.Store(true)
		go c.consolidateUTXOs(height)
	}

	// debug log:
	for _, txInItem := range txIn.TxArray {
		c.logger.Debug().
			Int64("Height", txInItem.BlockHeight).
			Str("Memo", txInItem.Memo).
			Str("Sender", txInItem.Sender).
			Str("To", txInItem.To).
			Stringer("Coins", txInItem.Coins).
			Stringer("Gas", txInItem.Gas.ToCoins()).
			Msg("Fetched ZEC TxInItem")
	}

	return txIn, nil
}

func (c *Client) getBlock(height int64) (block *rpc.BlockWithTx, err error) {
	hash, err := c.client.GetBlockHashAsHash(height)
	if err != nil {
		return
	}
	return c.client.GetBlockVerboseTxHash(hash)
}

func (c *Client) canDeleteBlock(blockMeta *utxo.BlockMeta) bool {
	if blockMeta == nil {
		return true
	}
	for _, tx := range blockMeta.SelfTransactions {
		if c.isInMempool(tx) {
			c.logger.Info().Msgf("tx: %s still in mempool , block can't be deleted", tx)
			return false
		}
	}
	return true
}

func (c *Client) isInMempool(txid string) bool {
	result, err := c.lookupMempool(txid)
	if err == nil {
		return result
	}
	c.logger.Err(err).Msgf("fail to get tx(%s) from mempool", txid)
	return false
}

func (c *Client) lookupMempool(txid string) (bool, error) {
	result, err := c.client.GetMempoolEntry(txid)
	if err == nil {
		return result != nil, nil
	}

	if rpcErr, ok := err.(*btcjson.RPCError); ok {
		if rpcErr.Code == btcjson.ErrRPCMethodNotFound.Code {
			return c.isInRawMempoolWithErr(txid)
		}
		if reorg.IsUTXOTxNotInMempoolErr(rpcErr) {
			return false, nil
		}
	}

	return false, err
}

func (c *Client) isInRawMempoolWithErr(txid string) (bool, error) {
	txids, err := c.client.GetRawMempool()
	if err != nil {
		return false, err
	}
	for _, id := range txids {
		if strings.EqualFold(id, txid) {
			return true, nil
		}
	}
	return false, nil
}

// getMaxGasForInputs covers transparent and shielded destinations at the
// given input count. The signer may need more inputs for a fragmented vault.
func getMaxGasForInputs(inCount uint64, rule zec.Zip317FeeRule) (uint64, error) {
	// Payment, change, and up to 92 serialized bytes for an 80-byte OP_RETURN
	// memo fit in five transparent output actions.
	transparentFee, err := rule.CalculateFee(inCount, 5, 0)
	if err != nil {
		return 0, fmt.Errorf("fail to calculate transparent fee: %w", err)
	}
	// A shielded payout includes two padded shielded actions and may include
	// one transparent change output. Its memo is part of the shielded bundle.
	shieldedFee, err := rule.CalculateFee(inCount, 1, 2)
	if err != nil {
		return 0, fmt.Errorf("fail to calculate shielded fee: %w", err)
	}
	return max(transparentFee, shieldedFee), nil
}

// Stable fees still publish a heartbeat so consensus can advance the ZEC height.
func (c *Client) sendNetworkFee(height, chainHeight int64) error {
	heartbeat := height%networkFeeReportInterval == 0
	maxLag := c.cfg.BlockScanner.ObservationFlexibilityBlocks
	// A batch scan can reach a scheduled vote after the usual near-tip window.
	// Allow the fixed-height vote until the next heartbeat height.
	if heartbeat {
		maxLag = max(maxLag, networkFeeReportInterval-1)
	}
	if chainHeight-height > maxLag {
		return nil
	}

	version, err := c.bridge.GetMayachainVersion()
	if err != nil {
		return fmt.Errorf("fail to get MAYA version for ZEC fee report: %w", err)
	}
	rule := zip317FeeRule(version, c.getChainCfg().Net, height+1)
	feeRate, err := getMaxGasForInputs(uint64(c.getMaximumUtxosToSpend()), rule)
	if err != nil {
		return fmt.Errorf("fail to calculate network fee rate: %w", err)
	}
	// Publish even unchanged ZIP-317 fees at every agreed-height interval.
	if c.lastFeeRate.Load() != feeRate || heartbeat {
		c.m.GetCounter(metrics.GasPriceChange(common.ZECChain)).Inc()
		txid, err := c.bridge.PostNetworkFee(height, common.ZECChain, 1, feeRate)
		if err != nil {
			return fmt.Errorf("fail to post network fee to thornode: %w", err)
		}
		c.lastFeeRate.Store(feeRate)
		c.logger.Debug().Int64("height", height).Str("txid", txid.String()).Msg("send network fee to THORNode successfully")
	}
	return nil
}

// isValidUTXO checks if the UTXO is valid for Zcash, considering transparent outputs only.
// It decodes the scriptPubKey hex and uses ExtractPkScriptAddrs to validate the script.
// Note:  This implementation does NOT handle shielded outputs (Sapling, Orchard).
func (c *Client) isValidUTXO(hexPubKey string) bool {
	buf, err := hex.DecodeString(hexPubKey)
	if err != nil {
		c.logger.Error().Err(err).Msgf("failed to decode hex string: %s", hexPubKey)
		return false
	}

	addresses, err := txscript.ExtractPkScriptAddrs(buf, c.getChainCfg())
	if err != nil {
		c.logger.Err(err).Msg("failed to extract pub key script")
		return false
	}

	// Valid transparent UTXOs should have exactly one address associated with them.
	return len(addresses) == 1
}

func (c *Client) getValidUTXOAddress(hexPubKey string) (bool, string) {
	buf, err := hex.DecodeString(hexPubKey)
	if err != nil {
		c.logger.Error().Err(err).Msgf("failed to decode hex string: %s", hexPubKey)
		return false, ""
	}

	addresses, err := txscript.ExtractPkScriptAddrs(buf, c.getChainCfg())
	if err != nil {
		c.logger.Err(err).Msg("failed to extract pub key script")
		return false, ""
	}

	// Valid transparent UTXOs should have exactly one address associated with them.
	if len(addresses) != 1 {
		return false, ""
	}
	return true, addresses[0]
}

// getTxIn converts VaultTx to TxInItem
func (c *Client) getTxIn(tx *rpc.TxVerbose, height int64, version semver.Version) (*types.TxInItem, error) {
	shouldIgnore, ignoreReason, ignoreErr := c.ignoreTx(tx, height)
	if ignoreErr != nil {
		return nil, fmt.Errorf("fail to decide whether to ignore tx '%s': %w", tx.Txid, ignoreErr)
	}
	if shouldIgnore {
		c.logger.Debug().Int64("height", height).Str("tx", tx.Txid).Msg("ignore tx not matching format, " + ignoreReason)
		return nil, nil
	}
	sender, err := c.getSender(tx)
	if err != nil {
		return nil, fmt.Errorf("fail to get sender from tx '%s': %w", tx.Txid, err)
	}
	if sender == "" {
		sender = c.getChainCfg().ShieldedSourceMarkerAddress
	}
	// Shielded inbound dust is never observed, so it must not consume trial work.
	// Preserve outbound recipient recovery even when the transparent change is dust.
	if tx.IsShielded() && !c.isAsgardAddress(sender) && !c.hasNonDustVaultOutput(tx) {
		return nil, nil
	}
	// Outbound (Asgard sender) skips IVK shielded memo decrypt here, memo is recovered via zero-OVK later.
	// Inbound uses the inbound IVK to try decrypting the shielded memo now.
	memo, err := c.getMemo(tx, height, c.isAsgardAddress(sender))
	if err != nil {
		return nil, fmt.Errorf("fail to get memo from tx: %w", err)
	}
	if len([]byte(memo)) > constants.MaxMayaMemoSize {
		return nil, fmt.Errorf("memo (%s) longer than max allow length(%d)", memo, constants.MaxMayaMemoSize)
	}
	m, err := mem.ParseMemo(common.LatestVersion, memo)
	if err != nil {
		c.logger.Debug().Msgf("fail to parse memo: '%s', err : %s", memo, err)
	}
	// Output selection may decrypt shielded recipient + memo for outbound shielded txs.
	output, shieldedInfo, err := c.getOutput(sender, tx, m.IsType(mem.TxConsolidate), height)
	if err != nil {
		if errors.Is(err, btypes.ErrFailOutputMatchCriteria) {
			// A spend from a vault that is not a consolidation is an outbound.
			// Dropping it means MAYA never sees it and may reschedule and pay it
			// again, so make the drop loud and countable.
			if c.isAsgardAddress(sender) && !m.IsType(mem.TxConsolidate) {
				c.logger.Error().Int64("height", height).Str("tx", tx.Txid).Str("sender", sender).
					Msg("ZEC vault spend has no matchable output: outbound NOT observed, double-payout risk")
				if counter := c.m.GetCounter(metrics.VaultSpendUnobserved(common.ZECChain)); counter != nil {
					counter.Inc()
				}
				return nil, nil
			}
			c.logger.Debug().Int64("height", height).Str("tx", tx.Hash).Msg("ignore tx not matching format")
			return nil, nil
		}
		return nil, fmt.Errorf("fail to get output from tx: %w", err)
	}
	addresses := c.getAddressesFromScriptPubKey(output.ScriptPubKey)
	if len(addresses) == 0 {
		if shieldedInfo == nil || shieldedInfo.address == "" {
			return nil, fmt.Errorf("no valid recipient address found (transparent scriptPubKey empty and shielded decryption yielded no address)")
		}
		addresses = []string{shieldedInfo.address}
	}
	toAddr := addresses[0]
	// If a UTXO is outbound , there is no need to validate the UTXO against mutisig
	if c.isAsgardAddress(toAddr) {
		if !c.isValidUTXO(output.ScriptPubKey.Hex) {
			return nil, fmt.Errorf("invalid utxo")
		}
	}

	var amount cosmos.Uint
	if shieldedInfo != nil {
		amount = cosmos.NewUint(shieldedInfo.amount)
		// For outbound shielded txs (sender is Asgard) the memo is recovered via zero-OVK here.
		if shieldedInfo.memo != "" {
			memo = shieldedInfo.memo
			if len([]byte(memo)) > constants.MaxMayaMemoSize {
				return nil, fmt.Errorf("memo (%s) longer than max allow length(%d)", memo, constants.MaxMayaMemoSize)
			}
		}
	} else {
		amount, err = zec.ZecToUint(output.Value)
		if err != nil {
			return nil, fmt.Errorf("fail to parse float64: %w", err)
		}
	}

	gas, err := c.getGas(tx, version)
	if err != nil {
		return nil, fmt.Errorf("fail to get gas for tx '%s': %w", tx.Txid, err)
	}

	txInItem := &types.TxInItem{
		BlockHeight: height,
		Tx:          tx.Txid,
		Sender:      sender,
		To:          toAddr,
		Coins: common.Coins{
			common.NewCoin(common.ZECAsset, amount),
		},
		Memo: memo,
		Gas:  gas,
	}
	return txInItem, nil
}

// extractTxs extracts txs from a block to type TxIn
func (c *Client) extractTxs(txBlock *rpc.BlockWithTx) (types.TxIn, error) {
	ownsConfig := !c.shieldedConfigInBlock
	if ownsConfig {
		c.shieldedConfigInBlock = true
		c.shieldedConfigLoaded = false
		defer func() { c.shieldedConfigInBlock = false; c.shieldedConfigLoaded = false }()
	}
	txIn := types.TxIn{
		Chain:   c.GetChain(),
		MemPool: false,
	}

	// Resolve the network version once for the whole block. getGas gates its fee
	// formula on it, and a per-transaction query would turn any transient mayanode
	// failure into a permanent loss: getTxIn's error is logged and skipped by the
	// loop below, after which the block completes and the scanner advances its
	// cursor, so the skipped transaction is never revisited. Failing the block
	// instead leaves FetchTxs returning an error, and the block scanner retries the
	// same height without advancing.
	version, err := c.bridge.GetMayachainVersion()
	if err != nil {
		return types.TxIn{}, fmt.Errorf("fail to get mayachain version: %w", err)
	}

	c.shieldedTrialsThisBlock = 0
	var txItems []*types.TxInItem
	for i := range txBlock.Tx {
		txInItem, err := c.getTxIn(&txBlock.Tx[i], txBlock.Height, version)
		if err != nil {
			if errors.Is(err, errShieldedTrialLimitExhausted) || errors.Is(err, errShieldedMemoRetry) {
				return types.TxIn{}, err
			}
			c.logger.Err(err).Msg("fail to get TxInItem")
			continue
		}
		if txInItem == nil || txInItem.IsEmpty() {
			continue
		}
		if txInItem.Coins.IsEmpty() {
			continue
		}
		if txInItem.Coins[0].Amount.LT(cosmos.NewUint(c.chain.DustThreshold().Uint64())) {
			continue
		}
		txItems = append(txItems, txInItem)
	}
	txIn.TxArray = txItems
	txIn.Count = strconv.Itoa(len(txItems))
	return txIn, nil
}

// ignoreTx checks if we should ignore a Zcash transaction
// Allow up to 10 Vouts with value and 2 OP_RETURN Vouts (for getMemo appending).
// A non-nil error means the decision could not be made (e.g. a sender-prevout RPC
// failed); the caller must retry the block rather than drop the transaction.
func (zc *Client) ignoreTx(tx *rpc.TxVerbose, height int64) (bool, string, error) {
	if tx.IsShielded() {
		return zc.ignoreShieldedTx(tx, height)
	}

	// Transparent-only checks
	// Basic validation
	if len(tx.Vin) == 0 {
		return true, "0 vins", nil
	}
	if len(tx.Vout) == 0 {
		return true, "0 vouts", nil
	}

	// // Special handling for shielded transactions
	// if tx.Version >= 4 { // Sapling+
	// 	// We can't properly validate shielded components without full context
	// 	return false, ""
	// }

	// Standard transparent transaction checks
	if len(tx.Vout) > 12 {
		return true, "more than 12 vouts", nil
	}

	if tx.LockTime > uint32(height) {
		return true, "locktime has been set", nil
	}

	if tx.Vin[0].Txid == "" {
		return true, "missing txid - coinbase", nil
	}

	countWithOutput := 0
	for _, vout := range tx.Vout {
		amount, err := zec.ZecToUint(vout.Value)
		if err != nil {
			return true, "invalid vout value", nil
		}
		if !amount.IsZero() {
			countWithOutput++
		}
	}

	if countWithOutput == 0 {
		return true, "vout total is 0", nil
	}
	if countWithOutput > 10 {
		return true, "more than 10 vouts with value", nil
	}

	return false, "", nil
}

// ignoreShieldedTx checks if we should ignore a Zcash transaction
func (zc *Client) ignoreShieldedTx(tx *rpc.TxVerbose, height int64) (bool, string, error) {
	if len(tx.Vin) > 0 && tx.Vin[0].IsCoinBase() {
		return true, "coinbase transaction", nil
	}
	if tx.HasSprout() {
		return true, "ignore sprout tx", nil
	}
	// Allow shielded transactions when they match the "shielded -> transparent inbound" pattern
	hasInbound := false
	for idx, vout := range tx.Vout {
		amount, err := zec.ZecToUint(vout.Value)
		if err != nil {
			zc.logger.Debug().
				Err(err).
				Str("txid", tx.Txid).
				Int("vout_index", idx).
				Float64("vout_value", vout.Value).
				Msg("skip shielded vout with invalid amount")
			continue
		}
		if amount.IsZero() {
			continue
		}
		addrs := zc.getAddressesFromScriptPubKey(vout.ScriptPubKey)
		if len(addrs) == 1 && zc.isAsgardAddress(addrs[0]) {
			hasInbound = true
		}
	}
	if hasInbound {
		return false, "", nil
	}
	// A shielded tx that spends a vault input is an Asgard outbound (or
	// consolidation) paying a shielded recipient with no transparent change.
	// It must be observed: if bifrost drops it, MAYA never sees the outbound,
	// treats it as unsigned, and reschedules it, which pays the recipient a
	// second time. Resolve the sender from the first transparent input.
	if len(tx.Vin) > 0 && tx.Vin[0].Txid != "" {
		sender, err := zc.getSender(tx)
		switch {
		case err == nil:
			if zc.isAsgardAddress(sender) {
				return false, "", nil
			}
			// Resolved to a non-vault sender: a third party's shielded spend,
			// safe to drop.
		case errors.Is(err, errSenderNotVault):
			// The input provably is not a single transparent vault UTXO (bare
			// multisig, unparsable, or no address). Our vaults always spend
			// single-sig transparent inputs, so this cannot be our outbound.
			// Drop it, and never let an adversarial tx wedge the scanner.
		default:
			// The prevout could not be fetched (RPC down, txindex disabled, tx
			// pruned). This could be our own vault spend, so force a block
			// retry rather than dropping it and risking a double payout. A
			// persistent error (not found, no txindex) stalls this node's ZEC
			// scan until it is fixed: the backend must serve every mined parent.
			return false, "", fmt.Errorf("%w: resolve sender for shielded tx '%s': %v", errZcashScanRetry, tx.Txid, err)
		}
	}
	return true, "shielded tx without asgard vout", nil
}

func (c *Client) getAddressesFromScriptPubKey(scriptPubKey rpc.ScriptPubKey) []string {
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
	extractedAddresses, err := txscript.ExtractPkScriptAddrs(buf, c.getChainCfg())
	if err != nil {
		c.logger.Err(err).Msg("fail to extract addresses from script pub key")
		return nil

	}
	return extractedAddresses
}

// getOutput retrieves the correct output from a Zcash transaction for inbound/outbound scenarios.
//
// logic is if sender is a vault then prefer the first Vout with value,
// else prefer the first Vout with value that's to a vault
func (c *Client) getOutput(sender string, tx *rpc.TxVerbose, consolidate bool, height int64) (rpc.Vout, *decryptedShieldedOutput, error) {
	// for Shielded spends sender is empty / unknown
	isSenderAsgard := len(sender) > 0 && c.isAsgardAddress(sender)
	for _, vout := range tx.Vout {
		if strings.EqualFold(vout.ScriptPubKey.Type, "nulldata") {
			continue
		}
		amount, err := zec.ZecToUint(vout.Value)
		if err != nil {
			c.logger.Err(err).Msg("fail to convert vout value to amount")
			continue
		}
		if amount.IsZero() {
			continue
		}
		addresses := c.getAddressesFromScriptPubKey(vout.ScriptPubKey)
		if len(addresses) != 1 {
			// If more than one address, ignore this Vout.
			// TODO check what we do if get multiple addresses
			continue
		}
		receiver := addresses[0]
		// To be observed, either the sender or receiver must be an observed vault.
		// If the sender is a vault, assume the first paying Vout is the outbound leg (later Vouts may be change).
		// If the sender is not a vault, skip all change Vouts until we reach the inbound vault output.
		if !isSenderAsgard && !c.isAsgardAddress(receiver) {
			continue
		}

		if consolidate && receiver == sender {
			return vout, nil, nil
		}
		if !consolidate && receiver != sender {
			return vout, nil, nil
		}
	}
	if isSenderAsgard && !consolidate && tx.IsShielded() {
		if info, err := c.decryptShieldedRecipient(tx, height); err == nil {
			value := float64(info.amount) / float64(zec.ZatoshisPerZEC)
			script := rpc.ScriptPubKey{
				Type:      "shielded",
				Addresses: []string{info.address},
			}
			return rpc.Vout{
				Value:        value,
				ScriptPubKey: script,
			}, info, nil
		} else {
			c.logger.Warn().Err(err).Str("txid", tx.Txid).Msg("failed to decrypt shielded recipient")
		}
	}
	return rpc.Vout{}, nil, btypes.ErrFailOutputMatchCriteria
}

func (c *Client) getPrevoutOutput(txid string, index uint32) (zcashPrevout, error) {
	key := zcashPrevoutKey{txid: txid, index: index}
	c.prevoutCacheMu.Lock()
	if prevout, ok := c.prevoutCache[key]; ok {
		c.prevoutCacheMu.Unlock()
		return prevout, nil
	}
	c.prevoutCacheMu.Unlock()

	parent, err := c.client.GetRawTransactionVerbose(txid)
	if err != nil {
		return zcashPrevout{}, err
	}
	if uint64(index) >= uint64(len(parent.Vout)) {
		return zcashPrevout{}, fmt.Errorf("prevout index %d exceeds transaction output count %d", index, len(parent.Vout))
	}
	vout := parent.Vout[index]
	// an output whose n differs from its position would be attributed silently
	if vout.N != index {
		return zcashPrevout{}, fmt.Errorf("prevout index %d does not match output n %d of tx %s", index, vout.N, txid)
	}
	prevout := zcashPrevout{value: vout.Value, scriptPubKey: vout.ScriptPubKey}
	prevout.scriptPubKey.Addresses = append([]string(nil), vout.ScriptPubKey.Addresses...)

	c.prevoutCacheMu.Lock()
	defer c.prevoutCacheMu.Unlock()
	if existing, ok := c.prevoutCache[key]; ok {
		return existing, nil
	}
	if c.prevoutCache == nil {
		c.prevoutCache = make(map[zcashPrevoutKey]zcashPrevout, zcashPrevoutCacheLimit)
	}
	if len(c.prevoutCacheOrder) < zcashPrevoutCacheLimit {
		c.prevoutCacheOrder = append(c.prevoutCacheOrder, key)
	} else {
		oldest := c.prevoutCacheOrder[c.prevoutCacheNext]
		delete(c.prevoutCache, oldest)
		c.prevoutCacheOrder[c.prevoutCacheNext] = key
		c.prevoutCacheNext = (c.prevoutCacheNext + 1) % zcashPrevoutCacheLimit
	}
	c.prevoutCache[key] = prevout
	return prevout, nil
}

func (c *Client) clearPrevoutCache() {
	c.prevoutCacheMu.Lock()
	c.prevoutCache = nil
	c.prevoutCacheOrder = nil
	c.prevoutCacheNext = 0
	c.prevoutCacheMu.Unlock()
}

func wrapPrevoutRPCError(action string, err error) error {
	var rpcErr *btcjson.RPCError
	if errors.As(err, &rpcErr) {
		// Explicit server rejections (including deterministic not-found and
		// txindex-disabled responses) cannot recover by rescanning this block.
		// Warmup/internal failures can recover; malformed block lookups should
		// continue to skip only the affected transaction.
		if rpcErr.Code != btcjson.ErrRPCInWarmup && rpcErr.Code != btcjson.ErrRPCInternal.Code {
			return fmt.Errorf("%s: %w", action, err)
		}
	}
	return fmt.Errorf("%w: %s: %w", errZcashScanRetry, action, err)
}

// getSender returns sender address for a tx, using vin:0
func (c *Client) getSender(tx *rpc.TxVerbose) (string, error) {
	if len(tx.Vin) > 0 && tx.Vin[0].IsCoinBase() {
		return "", nil
	}
	if tx.IsShielded() && len(tx.Vin) == 0 {
		// Fully shielded spends have no transparent vin we can trace; leave sender unknown
		return "", nil
	}
	if len(tx.Vin) == 0 {
		return "", fmt.Errorf("%w: no vin available in tx", errSenderNotVault)
	}
	txHash, err := chainhash.NewHashFromStr(tx.Vin[0].Txid)
	if err != nil {
		return "", fmt.Errorf("%w: fail to get tx hash from tx id string: %v", errSenderNotVault, err)
	}
	prevout, err := c.getPrevoutOutput(txHash.String(), tx.Vin[0].Vout)
	if err != nil {
		return "", wrapPrevoutRPCError("fail to query sender prevout from zcash", err)
	}
	// The sender UTXO must resolve to exactly one transparent address. This
	// rejects bare multisig, which RPC nodes may report as one address per
	// pubkey, letting addresses[0] spoof the first key's owner.
	if !c.isValidUTXO(prevout.scriptPubKey.Hex) {
		return "", fmt.Errorf("%w: sender utxo must be single-sig", errSenderNotVault)
	}
	// Convert btcjson.ScriptPubKeyResult to rpc.ScriptPubKey
	scriptPubKey := rpc.ScriptPubKey{
		Asm:       prevout.scriptPubKey.Asm,
		Hex:       prevout.scriptPubKey.Hex,
		ReqSigs:   prevout.scriptPubKey.ReqSigs,
		Type:      prevout.scriptPubKey.Type,
		Addresses: prevout.scriptPubKey.Addresses,
	}
	addresses := c.getAddressesFromScriptPubKey(scriptPubKey)
	if len(addresses) == 0 {
		return "", fmt.Errorf("%w: no address available in vout", errSenderNotVault)
	}
	return addresses[0], nil
}

func (c *Client) decryptShieldedRecipient(tx *rpc.TxVerbose, height int64) (*decryptedShieldedOutput, error) {
	if len(tx.Hex) == 0 {
		return nil, fmt.Errorf("tx hex missing")
	}
	txBytes, err := hex.DecodeString(tx.Hex)
	if err != nil {
		return nil, fmt.Errorf("fail to decode tx hex: %w", err)
	}

	outputs, err := decryptShieldedOutputs(txBytes, c.getChainCfg().Net, uint32(height))
	if err != nil {
		return nil, fmt.Errorf("shielded output decrypt failed: %w", err)
	}
	if len(outputs) == 0 {
		return nil, btypes.ErrFailOutputMatchCriteria
	}
	if len(outputs) > 1 {
		c.logger.Error().Str("txid", tx.Txid).Int("shielded_outputs", len(outputs)).
			Msg("multiple shielded outputs decrypted - this should not happen - using first")
	}
	out := outputs[0]
	info := &decryptedShieldedOutput{
		address: strings.TrimSpace(out.Address),
		amount:  out.Amount,
		memo:    strings.TrimSpace(out.Memo),
	}
	return info, nil
}

func (c *Client) decryptShieldedMemo(height int64, txid string, txBytes, ivkBytes []byte, decryptMemo func(txBytes, ivkBytes []byte, minedHeight uint32, network zec.Network) (string, error)) (string, error) {
	network := c.getChainCfg().Net
	var err error
	memo := ""
	if memo, err = decryptMemo(txBytes, ivkBytes, uint32(height), network); err != nil {
		return "", fmt.Errorf("shielded memo decrypt failed: %w", err)
	} else if memo != "" {
		memo = strings.TrimSpace(memo)
	}
	c.logger.Info().Str("txid", txid).Str("memo", memo).Msg("extracted shielded memo")
	return memo, nil
}

// extractShieldedMemo attempts to decrypt memo from shielded outputs using UIVK
func (c *Client) extractShieldedMemo(tx *rpc.TxVerbose, height int64) (string, error) {
	if !tx.HasSapling() && !tx.HasOrchard() && !tx.HasIronwood() {
		return "", nil
	}
	if !c.shieldedConfigInBlock || !c.shieldedConfigLoaded {
		if err := c.fetchShieldedMemoConfiguration(); err != nil {
			return "", fmt.Errorf("%w: fail to refresh shielded memo configuration: %v", errShieldedMemoRetry, err)
		}
		c.shieldedConfigLoaded = c.shieldedConfigInBlock
	}
	// Shielded memo disabled or IVKs not configured
	if !c.shieldedMemoEnabled || (len(c.shieldedSaplingIVKBytes) == 0 || len(c.shieldedOrchardIVKBytes) == 0) {
		return "", nil
	}
	// Least Authority Issue E: honor ZECShieldedMemoTrialDecryption as a
	// separate gate. Operators can disable trial decryption (which is the
	// expensive attacker-controllable work) while still surfacing the shielded
	// memo config to integrators via the querier.
	if !c.shieldedMemoTrialEnabled {
		return "", nil
	}

	// Bind the result to every decryption input. Re-mining at a different height,
	// changed IVKs or different tx bytes cannot reuse a stale result.
	input, err := json.Marshal([]interface{}{height, tx.Txid, tx.Hex, tx.HasSapling(), tx.HasOrchard(), tx.HasIronwood(), c.shieldedSaplingIVKBytes, c.shieldedOrchardIVKBytes, c.getChainCfg().Net})
	if err != nil {
		return "", fmt.Errorf("%w: encode trial input: %v", errShieldedMemoRetry, err)
	}
	key := fmt.Sprintf("%x", sha256.Sum256(input))
	cached, err := c.temporalStorage.GetShieldedMemoResult(key)
	if err != nil {
		return "", fmt.Errorf("%w: load trial result: %v", errShieldedMemoRetry, err)
	}
	if cached != nil {
		if cached.Error != "" {
			return "", errors.New(cached.Error)
		}
		return cached.Memo, nil
	}
	if err := c.consumeShieldedTrialAttempt(height); err != nil {
		if errors.Is(err, errShieldedTrialLimitExhausted) {
			c.m.GetCounter(metrics.ShieldedTrialExhausted(common.ZECChain)).Inc()
		}
		return "", err
	}
	memo, trialErr := c.trialShieldedMemo(tx, height)
	result := utxo.ShieldedMemoResult{Height: height, Memo: memo}
	// Only pure local decoding/decryption errors are cached. Query and storage
	// failures never become terminal results.
	if trialErr != nil {
		result.Error = trialErr.Error()
	}
	if err := c.temporalStorage.SaveShieldedMemoResult(key, result); err != nil {
		return "", fmt.Errorf("%w: persist trial result: %v", errShieldedMemoRetry, err)
	}
	return memo, trialErr
}

func (c *Client) trialShieldedMemo(tx *rpc.TxVerbose, height int64) (string, error) {
	txBytes, err := hex.DecodeString(tx.Hex)
	if err != nil {
		return "", fmt.Errorf("fail to decode tx hex: %w", err)
	}

	// Try Orchard decryption first. Ironwood notes share the Orchard note format and
	// are handled by the same FFI entry point, which probes both bundles.
	if tx.HasOrchard() || tx.HasIronwood() {
		if memo, err := c.decryptShieldedMemo(height, tx.Txid, txBytes, c.shieldedOrchardIVKBytes, decryptOrchardMemo); err != nil {
			return "", fmt.Errorf("fail to decrypt orchard memo: %w", err)
		} else if memo != "" {
			memo = strings.TrimSpace(memo)
			return memo, nil
		}
	}

	// Try Sapling if Orchard didn't work
	if tx.HasSapling() {
		if memo, err := c.decryptShieldedMemo(height, tx.Txid, txBytes, c.shieldedSaplingIVKBytes, decryptSaplingMemo); err != nil {
			return "", fmt.Errorf("fail to decrypt sapling memo: %w", err)
		} else if memo != "" {
			memo = strings.TrimSpace(memo)
			return memo, nil
		}
	}

	return "", nil // No shielded memo found
}

func (c *Client) extractOpReturnMemo(tx *rpc.TxVerbose) (string, error) {
	var opreturns string
	for _, vout := range tx.Vout {
		if strings.EqualFold(vout.ScriptPubKey.Type, "nulldata") {
			opreturn := strings.Fields(vout.ScriptPubKey.Asm)
			if len(opreturn) == 2 {
				opreturns += opreturn[1]
			}
		}
	}
	if opreturns == "" {
		return "", nil
	}
	decoded, err := hex.DecodeString(opreturns)
	if err != nil {
		return "", fmt.Errorf("fail to decode OP_RETURN string: %s", opreturns)
	}
	return string(decoded), nil
}

// getMemo returns the memo/OP_RETURN data from a Zcash transaction.
// For outbound (sender is Asgard) we skip shielded IVK decryption.
// (memo will be recovered from the shielded recipient via OVK later in getOutput)
func (c *Client) getMemo(tx *rpc.TxVerbose, height int64, isSenderAsgard bool) (string, error) {
	if memo, err := c.extractOpReturnMemo(tx); err != nil {
		return "", err
	} else if memo != "" {
		return memo, nil
	}

	if isSenderAsgard {
		return "", nil
	}

	if memo, err := c.extractShieldedMemo(tx, height); err != nil {
		return "", err
	} else if memo != "" {
		return memo, nil
	}

	return "", nil
}

// getGas calculates the transaction fee for a Zcash transaction.
//
// ZIP 225 defines each pool's valueBalance as spends minus outputs, so a positive
// balance is value leaving that shielded pool into the transparent value pool and a
// negative balance is value entering it. Value conservation over the whole tx is
//
//	sum(transparent_inputs) + valueBalanceSapling
//	  + valueBalanceOrchard + valueBalanceIronwood
//	    = sum(transparent_outputs) + fee
//
// which rearranges to
//
//	fee = sum(transparent_inputs) - sum(transparent_outputs) + shieldedDelta
//
// and reduces to the plain transparent difference when no shielded pool is used.
func (c *Client) getGas(tx *rpc.TxVerbose, version semver.Version) (common.Gas, error) {
	// Sum transparent inputs by looking up referenced prevouts
	sumVin := cosmos.ZeroUint()
	for _, vin := range tx.Vin {
		// skip coinbase vins or malformed entries
		if vin.IsCoinBase() || len(strings.TrimSpace(vin.Txid)) == 0 {
			continue
		}
		txHash, err := chainhash.NewHashFromStr(vin.Txid)
		if err != nil {
			return common.Gas{}, fmt.Errorf("fail to get tx hash from tx id string")
		}
		prevout, err := c.getPrevoutOutput(txHash.String(), vin.Vout)
		if err != nil {
			return common.Gas{}, wrapPrevoutRPCError("fail to query gas prevout from zcash", err)
		}
		amount, err := zec.ZecToUint(prevout.value)
		if err != nil {
			return nil, err
		}
		sumVin = sumVin.Add(amount)
	}

	// Sum transparent outputs
	sumVout := cosmos.ZeroUint()
	for _, vout := range tx.Vout {
		amount, err := zec.ZecToUint(vout.Value)
		if err != nil {
			return nil, err
		}
		sumVout = sumVout.Add(amount)
	}

	// Combine Sapling, Orchard and Ironwood value balances (signed). These represent
	// the net amount entering the transparent pool from shielded pools (negative
	// values mean value is moving into shielded, positive means it is leaving
	// shielded). Omitting Ironwood makes every v6 unshielding tx look like it has a
	// negative fee, which then clamps to zero.
	shieldedDelta := tx.ValueBalanceZat + tx.ShieldedValueBalanceZat()

	vinU := sumVin.Uint64()
	voutU := sumVout.Uint64()
	// sanity checks - gas should never exceed MaxInt64
	if vinU > uint64(math.MaxInt64) {
		vinU = uint64(math.MaxInt64)
	}
	if voutU > uint64(math.MaxInt64) {
		voutU = uint64(math.MaxInt64)
	}

	// Gas is consensus-visible: it travels in the observed tx and Tx.Equals compares
	// it, so a validator computing a different fee for the same tx votes for a
	// different observation and neither side reaches supermajority. Bifrost also
	// never re-reports a tx it has already tracked, so a split during a rolling
	// upgrade would strand that inbound permanently rather than resolve itself.
	// Gate on the network version so the whole fleet switches formula at one
	// consensus point instead of per-binary as operators upgrade. The version is
	// resolved once per block by extractTxs, which fails the whole block rather
	// than letting a query failure silently drop individual transactions.
	var feeZat int64
	if version.GTE(semver.MustParse("1.132.2")) {
		// ZIP 225 balance equation. Earlier revisions subtracted shieldedDelta and only
		// tried the correct sign when transparent inputs were present, so any tx funded
		// purely from a shielded pool computed a negative fee, clamped it to zero and
		// silently fell through to the ZIP-317 estimate below.
		feeZat = int64(vinU) - int64(voutU) + shieldedDelta
	} else {
		// Pre-1.132.2 formula, preserved verbatim. Note this agrees with the corrected
		// one for transparent-only transactions, where shieldedDelta is zero; only
		// shielded-involving transactions actually diverge across the flip.
		feeZat = int64(vinU) - int64(voutU) - shieldedDelta
		if vinU > 0 {
			altFee := int64(vinU) - int64(voutU) + shieldedDelta
			switch {
			case altFee < 0:
				// ignore negative alternative
			case feeZat <= 0 || altFee < feeZat:
				feeZat = altFee
			}
		}
	}
	if feeZat < 0 {
		feeZat = 0
	}

	// If shielded and computed fee is zero, fall back to a ZIP-317 estimate
	// sized to the observed transparent input count.
	if feeZat == 0 && tx.IsShielded() {
		inputCount := uint64(len(tx.Vin))
		if inputCount == 0 {
			inputCount = 1
		}
		// This fallback is part of the recorded observation. Keep its value
		// stable when the fee for newly signed vault transactions changes.
		fallbackFee, ferr := getMaxGasForInputs(inputCount, zec.Zip317Original)
		if ferr != nil {
			// vin count comes from RPC-provided transaction data; reject
			// instead of estimating a fee from a clamped count.
			return nil, fmt.Errorf("fail to estimate fallback fee for %d inputs: %w", inputCount, ferr)
		}
		return common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(fallbackFee))}, nil
	}

	return common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(uint64(feeZat)))}, nil
}

// registerAddressInWalletAsWatch make a RPC call to import the address relevant to the given pubkey
// in wallet as watch only , so as when bifrost call ListUnspent , it will return appropriate result
func (c *Client) registerAddressInWalletAsWatch(pkey common.PubKey) error {
	return nil
}

// RegisterPublicKey register the given pubkey to zcash wallet
func (c *Client) RegisterPublicKey(pkey common.PubKey) error {
	return c.registerAddressInWalletAsWatch(pkey)
}

func (c *Client) getCoinbaseValue(blockHeight int64) (int64, error) {
	hash, err := c.client.GetBlockHashAsHash(blockHeight)
	if err != nil {
		return 0, fmt.Errorf("fail to get block hash:%w", err)
	}
	result, err := c.client.GetBlockVerboseTxHash(hash)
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
	totalTxValue := txIn.GetTotalTransactionValue(common.ZECAsset, asgardAddresses)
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
	c.logger.Info().Msgf("totalTxValue: %s, total fee and Subsidy: %d, confirmation: %d", totalTxValue, totalFeeAndSubsidy, confirm)
	return int64(confirm), nil
}

// GetConfirmationCount return the number of blocks the tx need to wait before processing in BASEChain
func (c *Client) GetConfirmationCount(txIn types.TxIn) int64 {
	// It is hardcoded to 15 to align with major CEX
	// The current tx volume is too low to use it as a
	// measure of confirmation required
	// In the future, this may need to be revisited
	// return 15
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
	if txIn.MemPool {
		c.logger.Warn().Msgf("Calling ConfirmationCountReady on Mempool tx SHOULD be avoided")
		return true
	}

	currentHeight := int(c.currentBlockHeight.Load())
	confirmed := true
	confirmationsNeeded := int(c.GetConfirmationCount(txIn))
	for _, tx := range txIn.TxArray {
		height := int(tx.BlockHeight)
		confirmations := currentHeight - height + 1
		c.logger.Info().Msgf("confirmations %d %d", confirmations, confirmationsNeeded)
		if confirmations < confirmationsNeeded {
			confirmed = false
			break
		}
	}
	return confirmed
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

func (c *Client) hasNonDustVaultOutput(tx *rpc.TxVerbose) bool {
	for _, output := range tx.Vout {
		amount, err := zec.ZecToUint(output.Value)
		if err != nil || amount.LT(c.chain.DustThreshold()) {
			continue
		}
		addresses := c.getAddressesFromScriptPubKey(output.ScriptPubKey)
		if len(addresses) == 1 && c.isAsgardAddress(addresses[0]) {
			return true
		}
	}
	return false
}
