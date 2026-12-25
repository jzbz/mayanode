package decred

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"sync"
	stdsync "sync/atomic"
	"time"

	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/decred/dcrd/chaincfg/chainhash"
	"github.com/decred/dcrd/chaincfg/v3"
	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"go.uber.org/atomic"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	bbtypes "gitlab.com/mayachain/mayanode/bifrost/exinfo"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/decred/core"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/decred/rpc"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	tssp "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	mtypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

const (
	rpcMaxRetries = 10

	// defaultVaultBackfillLookback is the fallback lookback when vault creation
	// height cannot be resolved from MAYAChain (~15 days of 5-minute Decred blocks).
	defaultVaultBackfillLookback int64 = 4320

	// minVaultBackfillLookback ensures even a newly-created vault scans at least
	// ~1 day of recent approved blocks (288 * 5m = 24h) to absorb clock/cadence skew.
	minVaultBackfillLookback int64 = 288
)

// Client is Maya Protocol's Bifrost ChainClient for Decred (DCR).
//
// It wraps the decoupled pure-Go decred/rpc and decred/core packages, enforcing:
//   - Single-container dcrd --txindex (HTTPS TLS via rpc.cert) + LevelDB VaultUTXOStore + consensus gettxout
//   - Two-layer hybrid PoW/PoS VoteBits defense (Layer 1 approval-bound scanner + voting-block BlockMeta;
//     Layer 2 async 1s-bounded CheckObservationFinality re-verifying VoteBits bit 0)
//   - Mandatory BLAKE-256r14 address derivation, vout.Version == 0, Low-S normalization, and txscript verification
//   - Deterministic subsidy-only confirmation counting (1% PoW + 89% PoS + 10% Treasury total subsidy)
//   - Runtime-asserted per-vault mutex (GetVaultLock) serializing outbounds and UTXO consolidation
type Client struct {
	logger                zerolog.Logger
	cfg                   config.BifrostChainConfiguration
	m                     *metrics.Metrics
	chain                 common.Chain
	params                *chaincfg.Params
	rpc                   rpc.DCRRPC
	store                 *core.Store
	scanner               *core.Scanner
	finality              *core.FinalityChecker
	privateKey            *secp256k1.PrivateKey
	ksWrapper             *KeySignWrapper
	blockScanner          *blockscanner.BlockScanner
	bridge                mayaclient.MayachainBridge
	globalTxsQueue        chan<- types.TxIn
	globalErrataQueue     chan<- types.ErrataBlock
	nodePubKey            common.PubKey
	asgardCache           stdsync.Pointer[utxo.AsgardCache]
	tssKeySigner          *tss.KeySign
	signerCacheManager    *signercache.CacheManager
	wg                    *sync.WaitGroup
	lastFeeRate           stdsync.Uint64
	signerLock            *sync.Mutex
	vaultLocks            map[string]*sync.Mutex
	txBlockLock           sync.Mutex
	backfillMu            sync.Mutex
	backfillCtx           context.Context
	backfillCancel        context.CancelFunc
	consolidateInProgress *atomic.Bool
	stopchan              chan struct{}
	stopOnce              sync.Once
}

var _ blockscanner.BlockScannerFetcher = (*Client)(nil)

// NewClient constructs a new Decred Bifrost ChainClient.
func NewClient(
	thorKeys *mayaclient.Keys,
	cfg config.BifrostChainConfiguration,
	server *tssp.TssServer,
	bridge mayaclient.MayachainBridge,
	m *metrics.Metrics,
) (*Client, error) {
	logger := log.Logger.With().Str("module", "decred").Logger()
	if cfg.ChainID.IsEmpty() {
		cfg.ChainID = common.DCRChain
	}

	timeout := cfg.BlockScanner.HTTPRequestTimeout
	if timeout <= 0 {
		timeout = rpc.DefaultRPCTimeout
	}

	rpcClient, err := rpc.NewClient(rpc.Config{
		Host:        cfg.RPCHost,
		User:        cfg.UserName,
		Pass:        cfg.Password,
		TLSCertPath: cfg.TLSCertPath,
		Timeout:     timeout,
		MaxRetries:  rpcMaxRetries,
		Logger:      logger,
	})
	if err != nil {
		return nil, fmt.Errorf("fail to create decred rpc client: %w", err)
	}

	tssKm, err := tss.NewKeySign(server, bridge)
	if err != nil {
		return nil, fmt.Errorf("fail to create tss signer: %w", err)
	}

	thorPrivateKey, err := thorKeys.GetPrivateKey()
	if err != nil {
		return nil, fmt.Errorf("fail to get BASEChain private key: %w", err)
	}
	dcrPrivKey, err := getDCRPrivateKey(thorPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("fail to convert private key for DCR: %w", err)
	}
	ksWrapper, err := NewKeySignWrapper(dcrPrivKey, tssKm)
	if err != nil {
		return nil, fmt.Errorf("fail to create decred keysign wrapper: %w", err)
	}

	tmPubKey, err := codec.ToTmPubKeyInterface(thorPrivateKey.PubKey())
	if err != nil {
		return nil, fmt.Errorf("fail to get tendermint pubkey: %w", err)
	}
	nodePubKey, err := common.NewPubKeyFromCrypto(tmPubKey)
	if err != nil {
		return nil, fmt.Errorf("fail to get node pubkey: %w", err)
	}

	params := core.ChainParams(common.CurrentChainNetwork)
	backfillCtx, backfillCancel := context.WithCancel(context.Background())
	c := &Client{
		logger:                logger,
		cfg:                   cfg,
		m:                     m,
		chain:                 cfg.ChainID,
		params:                params,
		rpc:                   rpcClient,
		privateKey:            dcrPrivKey,
		ksWrapper:             ksWrapper,
		bridge:                bridge,
		nodePubKey:            nodePubKey,
		tssKeySigner:          tssKm,
		wg:                    &sync.WaitGroup{},
		signerLock:            &sync.Mutex{},
		vaultLocks:            make(map[string]*sync.Mutex),
		backfillCtx:           backfillCtx,
		backfillCancel:        backfillCancel,
		consolidateInProgress: atomic.NewBool(false),
		stopchan:              make(chan struct{}),
	}

	minRate, maxRate := c.feeRateBounds()
	c.lastFeeRate.Store(minRate)

	var path string
	if len(c.cfg.BlockScanner.DBPath) > 0 {
		path = fmt.Sprintf("%s/%s", c.cfg.BlockScanner.DBPath, c.cfg.BlockScanner.ChainID)
	}
	storage, err := blockscanner.NewBlockScannerStorage(path, c.cfg.ScannerLevelDB)
	if err != nil {
		return nil, fmt.Errorf("fail to create blockscanner storage: %w", err)
	}

	c.store, err = core.NewStore(storage.GetInternalDb())
	if err != nil {
		return nil, fmt.Errorf("fail to create decred store: %w", err)
	}

	c.scanner, err = core.NewScanner(c.rpc, c.store, core.ScannerConfig{
		Params:               params,
		MaxReorgRescanBlocks: c.cfg.BlockScanner.MaxReorgRescanBlocks,
		MinSatsPerByte:       minRate,
		MaxSatsPerByte:       maxRate,
		MinConfirmations:     c.minConfirmations(),
		Logger:               logger,
		OnMetric:             c.incObserverError,
	}, &c.txBlockLock, func() {
		if c.finality != nil {
			c.finality.NotifyReorg()
		}
	})
	if err != nil {
		return nil, fmt.Errorf("fail to create decred core scanner: %w", err)
	}

	c.finality = core.NewFinalityChecker(c.rpc, c.store, c.scanner.CurrentHeight, &c.txBlockLock, logger)

	c.blockScanner, err = blockscanner.NewBlockScanner(c.cfg.BlockScanner, storage, m, bridge, c)
	if err != nil {
		return nil, fmt.Errorf("fail to create block scanner: %w", err)
	}

	c.signerCacheManager, err = signercache.NewSignerCacheManager(storage.GetInternalDb())
	if err != nil {
		return nil, fmt.Errorf("fail to create signer cache manager: %w", err)
	}

	return c, nil
}

// Start launches the TSS keysign worker and the approval-bound block scanner.
func (c *Client) Start(globalTxsQueue chan types.TxIn, globalErrataQueue chan types.ErrataBlock, exInfoDispatcher bbtypes.ExInfoDispatcher) {
	c.globalTxsQueue = globalTxsQueue
	c.globalErrataQueue = globalErrataQueue
	c.tssKeySigner.Start()
	c.blockScanner.Start(globalTxsQueue, exInfoDispatcher)
}

// Stop gracefully halts TSS keysign, the block scanner, finality waiters, and consolidation.
func (c *Client) Stop() {
	if c.backfillCancel != nil {
		c.backfillCancel()
	}
	c.tssKeySigner.Stop()
	c.blockScanner.Stop()
	if c.finality != nil {
		c.finality.Stop()
	}
	c.stopOnce.Do(func() {
		close(c.stopchan)
	})
	c.wg.Wait()
}

// GetConfig returns the chain configuration.
func (c *Client) GetConfig() config.BifrostChainConfiguration {
	return c.cfg
}

// GetChain returns common.DCRChain.
func (c *Client) GetChain() common.Chain {
	return common.DCRChain
}

// GetHeight returns the highest PoS-approved height (max(0, tip - 1)) so the
// shared BlockScanner never scans an unvoted Decred tip block.
func (c *Client) GetHeight() (int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.rpcTimeout())
	defer cancel()
	return c.scanner.ApprovedHeight(ctx)
}

// GetNetworkFee returns (EstimateAverageTxSize=1500, lastFeeRate).
func (c *Client) GetNetworkFee() (transactionSize, transactionFeeRate uint64) {
	return core.EstimateAverageTxSize, c.lastFeeRate.Load()
}

// GetBlockScannerHeight returns the block scanner's last scanned height.
func (c *Client) GetBlockScannerHeight() (int64, error) {
	return c.blockScanner.PreviousHeight(), nil
}

// GetLatestTxForVault returns the latest observed inbound and broadcast txids for vault.
func (c *Client) GetLatestTxForVault(vault string) (string, string, error) {
	lastObserved, err := c.signerCacheManager.GetLatestRecordedTx(types.InboundCacheKey(vault, c.GetChain().String()))
	if err != nil {
		return "", "", err
	}
	lastBroadcasted, err := c.signerCacheManager.GetLatestRecordedTx(types.BroadcastCacheKey(vault, c.GetChain().String()))
	return lastObserved, lastBroadcasted, err
}

// IsBlockScannerHealthy reports block scanner health.
func (c *Client) IsBlockScannerHealthy() bool {
	return c.blockScanner.IsHealthy()
}

// GetGasEstimateForSolvency returns the solvency gas buffer (3 * EstimateAverageTxSize * feeRate).
func (c *Client) GetGasEstimateForSolvency() cosmos.Uint {
	return cosmos.NewUint(3 * core.EstimateAverageTxSize * c.lastFeeRate.Load())
}

// GetAddress derives the vault's BLAKE-256 P2PKH Decred address (Ds/Ts/Rs).
func (c *Client) GetAddress(poolPubKey common.PubKey) string {
	addr, err := poolPubKey.GetAddress(common.DCRChain)
	if err != nil {
		c.logger.Error().Err(err).Str("pool_pub_key", poolPubKey.String()).Msg("fail to get DCR pool address")
		return ""
	}
	return addr.String()
}

// GetAccount returns the live consensus-verified, PoS-approved (confirmations >= 2)
// version-0 DCR balance for pkey from VaultUTXOStore + dcrd gettxout.
func (c *Client) GetAccount(pkey common.PubKey, height *big.Int) (common.Account, error) {
	if height != nil {
		c.logger.Debug().Msg("height was provided to DCR GetAccount and will be ignored (live consensus UTXO set)")
	}
	if pkey.IsEmpty() {
		return common.Account{}, errors.New("pubkey can't be empty")
	}
	dcrAddr, err := pkey.GetAddress(common.DCRChain)
	if err != nil {
		return common.Account{}, fmt.Errorf("fail to get DCR address for pubkey(%s): %w", pkey, err)
	}
	if dcrAddr.IsEmpty() {
		return common.Account{}, fmt.Errorf("no DCR address for pubkey(%s)", pkey)
	}
	return c.GetAccountByAddress(dcrAddr.String(), nil)
}

// GetVaultAccount resolves the vault's secp256k1 key and queries its DCR balance.
func (c *Client) GetVaultAccount(vault mtypes.Vault, height *big.Int) (common.Account, error) {
	pubKey, err := vault.AlgoPubKey(c.GetChain())
	if err != nil {
		return common.Account{}, err
	}
	return c.GetAccount(pubKey, height)
}

// GetAccountByAddress returns the live consensus-verified, PoS-approved
// (confirmations >= 2) version-0 DCR balance for address. If address has not yet
// completed VaultUTXOStore backfill (e.g., runner-triggered solvency during a
// chain/solvency halt on a fresh validator DB), it attempts backfill first and
// fails closed on error rather than reporting a false 0 DCR balance.
func (c *Client) GetAccountByAddress(address string, _ *big.Int) (common.Account, error) {
	bh, err := c.store.GetVaultBackfillHeight(address)
	if err != nil {
		return common.Account{}, fmt.Errorf("fail to check DCR backfill status for %s: %w", address, err)
	}
	if bh == 0 {
		approvedHeight, hErr := c.GetHeight()
		if hErr != nil {
			return common.Account{}, fmt.Errorf("fail to get DCR approved height for backfill of %s: %w", address, hErr)
		}
		if approvedHeight >= 1 {
			if bfErr := c.ensureAddressesBackfilled([]string{address}, approvedHeight); bfErr != nil {
				return common.Account{}, fmt.Errorf("DCR vault %s backfill incomplete: %w", address, bfErr)
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), c.rpcTimeout())
	defer cancel()

	utxos, err := c.store.GetVerifiedUTXOs(ctx, c.rpc, address, core.MinSpendableConfirmations)
	if err != nil {
		return common.Account{}, fmt.Errorf("fail to get verified DCR UTXOs for %s: %w", address, err)
	}
	var total uint64
	for _, u := range utxos {
		if u.Value > 0 {
			total += uint64(u.Value)
		}
	}
	return common.NewAccount(0, 0, common.Coins{
		common.NewCoin(common.DCRAsset, cosmos.NewUint(total)),
	}, false), nil
}

// OnObservedTxIn records observed inbound/outbound metadata and updates the
// signer cache for observed outbounds (mirrors Maya bitcoin/client.go).
func (c *Client) OnObservedTxIn(txIn types.TxInItem, blockHeight int64) {
	if _, err := chainhash.NewHashFromStr(txIn.Tx); err != nil {
		c.logger.Error().Err(err).Str("txid", txIn.Tx).Msg("invalid DCR tx hash in OnObservedTxIn")
		return
	}
	if _, err := c.store.TrackObservedTx(txIn.Tx, blockHeight); err != nil {
		c.logger.Err(err).Str("txid", txIn.Tx).Msg("fail to track observed DCR tx")
	}

	var vaultAddr string
	if !txIn.ObservedVaultPubKey.IsEmpty() {
		if addr, err := txIn.ObservedVaultPubKey.GetAddress(common.DCRChain); err == nil {
			vaultAddr = addr.String()
		}
	}
	if err := c.store.UpdateBlockMeta(blockHeight, func(bm *core.BlockMeta) {
		if vaultAddr != "" && txIn.Sender == vaultAddr {
			bm.AddSelfTransaction(txIn.Tx)
		} else {
			bm.AddCustomerTransaction(txIn.Tx)
		}
	}); err != nil {
		c.logger.Err(err).Int64("height", blockHeight).Str("txid", txIn.Tx).Msg("fail to update block meta on observed tx")
	}

	m, err := mem.ParseMemo(common.LatestVersion, txIn.Memo)
	if err != nil {
		c.logger.Debug().Err(err).Str("memo", txIn.Memo).Msg("fail to parse DCR memo in OnObservedTxIn")
		return
	}
	if !m.IsOutbound() || m.GetTxID().IsEmpty() {
		return
	}
	if err := c.signerCacheManager.SetSigned(txIn.CacheHash(c.GetChain(), m.GetTxID().String()), txIn.CacheVault(c.GetChain()), txIn.Tx); err != nil {
		c.logger.Err(err).Str("txid", txIn.Tx).Msg("fail to update DCR signer cache on observed outbound")
	}
}

// FetchMemPool scans dcrd's mempool strictly for vault-originated spends.
func (c *Client) FetchMemPool(height int64) (types.TxIn, error) {
	txIn := types.TxIn{
		Chain:   common.DCRChain,
		MemPool: true,
	}
	vaults, err := c.vaultResolver()
	if err != nil {
		return txIn, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.rpcTimeout())
	defer cancel()

	obs, err := c.scanner.FetchMemPoolVaultSpends(ctx, height, vaults)
	if err != nil {
		return txIn, err
	}
	txIn.TxArray = toTxInItems(obs)
	txIn.Count = strconv.Itoa(len(txIn.TxArray))
	return txIn, nil
}

// FetchTxs scans the PoS-approved block at fetchHeight, handles voting-block
// reorgs/disapprovals, posts ErrataBlocks/rescans, reports network fees, and
// schedules UTXO consolidation when at the chain tip.
func (c *Client) FetchTxs(fetchHeight, chainHeight int64) (types.TxIn, error) {
	txIn := types.TxIn{
		Chain: common.DCRChain,
	}
	vaults, err := c.vaultResolver()
	if err != nil {
		return txIn, fmt.Errorf("%w: %w", btypes.ErrRetryableBlockScan, err)
	}

	if err := c.ensureVaultsBackfilled(vaults, fetchHeight-1); err != nil {
		return txIn, fmt.Errorf("%w: fail to backfill DCR vault UTXOs: %w", btypes.ErrRetryableBlockScan, err)
	}

	// Individual RPC calls remain bounded by c.rpcTimeout(); give FetchApprovedBlock
	// a larger aggregate budget so multi-block reorg rescans (up to MaxReorgRescanBlocks)
	// do not time out mid-walk.
	scanTimeout := c.rpcTimeout() * 4
	if scanTimeout < 5*time.Minute {
		scanTimeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), scanTimeout)
	defer cancel()

	res, err := c.scanner.FetchApprovedBlock(ctx, fetchHeight, vaults)
	if err != nil {
		return txIn, err
	}

	// Emit errata transactions discovered during PoW reorg or VoteBits disapproval.
	if len(res.ErrataTxs) > 0 && c.globalErrataQueue != nil {
		errataBlock := types.ErrataBlock{
			Height: fetchHeight,
			Txs:    make([]types.ErrataTx, 0, len(res.ErrataTxs)),
		}
		for _, e := range res.ErrataTxs {
			errataBlock.Txs = append(errataBlock.Txs, types.ErrataTx{
				TxID:  common.TxID(e.TxID),
				Chain: common.DCRChain,
			})
		}
		c.globalErrataQueue <- errataBlock
	}

	// Re-submit any newly discovered transactions from replacement blocks as one
	// types.TxIn deck per block height (lowest first), matching BCH sendRescanned
	// so GetConfirmationCount and ConfirmationCountReady evaluate each height cleanly.
	if len(res.RescannedTxs) > 0 && c.globalTxsQueue != nil {
		for _, deck := range groupRescannedByHeight(res.RescannedTxs) {
			c.globalTxsQueue <- deck
		}
	}

	if res.MarketFeeRate > 0 {
		c.lastFeeRate.Store(c.scanner.ClampFeeRate(res.MarketFeeRate))
	}

	if chainHeight-fetchHeight <= c.cfg.BlockScanner.ObservationFlexibilityBlocks {
		if feeErr := c.sendNetworkFee(fetchHeight); feeErr != nil {
			c.logger.Err(feeErr).Int64("height", fetchHeight).Msg("fail to post DCR network fee")
		}
	}

	txIn.TxArray = toTxInItems(res.ObservedTxs)
	txIn.Count = strconv.Itoa(len(txIn.TxArray))

	if !c.consolidateInProgress.Load() && chainHeight-fetchHeight <= 1 {
		if c.consolidateInProgress.CompareAndSwap(false, true) {
			c.wg.Add(1)
			go c.consolidateUTXOs()
		}
	}

	return txIn, nil
}

// GetConfirmationCount returns the additional voted-block confirmations required
// for txIn using deterministic total Decred block subsidy (PoW + PoS + Treasury).
func (c *Client) GetConfirmationCount(txIn types.TxIn) int64 {
	if len(txIn.TxArray) == 0 || txIn.MemPool {
		return 0
	}
	blockHeight := txIn.TxArray[0].BlockHeight
	vaults, err := c.vaultResolver()
	if err != nil {
		// Fail closed: without vault list, count every tx as inbound.
		c.logger.Err(err).Msg("fail to get asgard addresses for confirmation count; failing closed")
		vaults = nil
	}

	confMul, err := utxo.GetConfMulBasisPoint(c.GetChain().String(), c.bridge)
	if err != nil {
		c.logger.Err(err).Msg("fail to get ConfMultiplierBasisPoints-DCR mimir")
	}

	var maxConf uint64
	if maxVal, mErr := c.bridge.GetMimir(fmt.Sprintf("MaxConfirmations-%s", c.GetChain().String())); mErr == nil && maxVal > 0 {
		maxConf = uint64(maxVal)
	}

	obs := fromTxInItems(txIn.TxArray)
	confirm := c.scanner.RequiredConfirmations(obs, blockHeight, vaults, int64(confMul.Uint64()), maxConf)
	c.logger.Info().Int64("block_height", blockHeight).Int64("confirmation_required", confirm).Msg("computed DCR confirmations")
	return confirm
}

// ConfirmationCountReady checks approved-height depth and pre-starts async
// Layer-2 VoteBits finality lookups for every item in a ready deck.
func (c *Client) ConfirmationCountReady(txIn types.TxIn) bool {
	if len(txIn.TxArray) == 0 || txIn.MemPool {
		return true
	}
	blockHeight := txIn.TxArray[0].BlockHeight
	confirm := txIn.ConfirmationRequired
	if (c.scanner.CurrentHeight() - blockHeight) < confirm {
		return false
	}
	for _, item := range txIn.TxArray {
		if item != nil {
			c.finality.StartTxDepth(item.Tx, item.BlockHeight)
		}
	}
	return true
}

// CheckObservationFinality implements Maya Observer's finalityChecker interface
// (bifrost/observer/observe.go:381). Bound to 1s so it never stalls Maya's global
// observer deck lock, while enforcing live PoS VoteBits approval on dcrd.
func (c *Client) CheckObservationFinality(item types.TxInItem, confirmationRequired int64) reorg.TxCheckStatus {
	return c.finality.CheckObservationFinality(item.Tx, item.BlockHeight, confirmationRequired)
}

// GetVaultLock implements the runtime-asserted per-vault locker checked by
// Bifrost Signer (bifrost/signer/sign.go:707–715). Serializes outbound SignTx +
// BroadcastTx against consolidateUTXOs for each vault pubkey.
func (c *Client) GetVaultLock(vaultPubKey string) *sync.Mutex {
	c.signerLock.Lock()
	defer c.signerLock.Unlock()
	l, ok := c.vaultLocks[vaultPubKey]
	if !ok {
		l = &sync.Mutex{}
		c.vaultLocks[vaultPubKey] = l
	}
	return l
}

// -----------------------------------------------------------------------------
// Internal helpers
// -----------------------------------------------------------------------------

type addrSetResolver struct {
	set  map[string]struct{}
	list []string
}

func (r *addrSetResolver) IsVaultAddress(addr string) bool {
	_, ok := r.set[addr]
	return ok
}

func (r *addrSetResolver) VaultAddresses() []string {
	return r.list
}

func (c *Client) vaultResolver() (core.VaultResolver, error) {
	addrs, err := utxo.GetAsgardAddressesCached(&c.asgardCache, common.DCRChain, c.bridge, constants.MayachainBlockTime)
	if err != nil && len(addrs) == 0 {
		return nil, err
	}
	r := &addrSetResolver{
		set:  make(map[string]struct{}, len(addrs)),
		list: make([]string, 0, len(addrs)),
	}
	for _, a := range addrs {
		s := a.String()
		if s == "" {
			continue
		}
		if _, dup := r.set[s]; !dup {
			r.set[s] = struct{}{}
			r.list = append(r.list, s)
		}
	}
	return r, nil
}

// ensureVaultsBackfilled populates VaultUTXOStore once per newly-seen active vault
// address so validators joining mid-churn recover pre-join PoS-approved UTXOs
// before reporting solvency or building outbound transactions.
func (c *Client) ensureVaultsBackfilled(vaults core.VaultResolver, toApprovedHeight int64) error {
	if vaults == nil || toApprovedHeight < 1 {
		return nil
	}
	return c.ensureAddressesBackfilled(vaults.VaultAddresses(), toApprovedHeight)
}

func (c *Client) ensureAddressesBackfilled(addrs []string, toApprovedHeight int64) error {
	if len(addrs) == 0 || toApprovedHeight < 1 {
		return nil
	}
	missing := make(map[string]struct{})
	for _, addr := range addrs {
		if addr == "" {
			continue
		}
		h, err := c.store.GetVaultBackfillHeight(addr)
		if err != nil {
			return fmt.Errorf("check vault backfill height for %s: %w", addr, err)
		}
		if h == 0 {
			missing[addr] = struct{}{}
		}
	}
	if len(missing) == 0 {
		return nil
	}

	c.backfillMu.Lock()
	defer c.backfillMu.Unlock()

	for addr := range missing {
		h, err := c.store.GetVaultBackfillHeight(addr)
		if err != nil {
			return fmt.Errorf("re-check vault backfill height for %s: %w", addr, err)
		}
		if h > 0 {
			delete(missing, addr)
		}
	}
	if len(missing) == 0 {
		return nil
	}

	// Resolve per-vault creation height from MAYAChain so brand-new vaults avoid
	// unnecessary 15-day scans while vaults surviving long halts/churn pauses
	// backfill past 4,320 blocks automatically.
	var mayaHeight int64
	vaultCreatedAt := make(map[string]int64)
	if c.bridge != nil && c.cfg.BlockScanner.StartBlockHeight <= 0 {
		if mh, err := c.bridge.GetBlockHeight(); err == nil && mh > 0 {
			mayaHeight = mh
			if asgards, aErr := c.bridge.GetAsgards(); aErr == nil {
				for _, v := range asgards {
					if v.BlockHeight <= 0 {
						continue
					}
					dcrAddr, addrErr := v.PubKey.GetAddress(common.DCRChain)
					if addrErr != nil || dcrAddr.IsEmpty() {
						continue
					}
					key := dcrAddr.String()
					if prev, ok := vaultCreatedAt[key]; !ok || v.BlockHeight < prev {
						vaultCreatedAt[key] = v.BlockHeight
					}
				}
			}
		}
	}

	perVaultFrom := make(map[string]int64, len(missing))
	minFrom := toApprovedHeight
	for addr := range missing {
		fromH := computeVaultBackfillFrom(
			vaultCreatedAt[addr],
			mayaHeight,
			toApprovedHeight,
			c.cfg.BlockScanner.StartBlockHeight,
		)
		perVaultFrom[addr] = fromH
		if fromH < minFrom {
			minFrom = fromH
		}
	}

	timeout := c.rpcTimeout()
	if timeout < 2*time.Minute {
		timeout = 2 * time.Minute
	}
	parentCtx := c.backfillCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	c.logger.Info().
		Int("vaults", len(perVaultFrom)).
		Int64("min_from_height", minFrom).
		Int64("to_height", toApprovedHeight).
		Msg("backfilling DCR VaultUTXOStore for newly seen vault(s)")

	return c.store.BackfillVaultsFrom(ctx, c.rpc, c.params, perVaultFrom, toApprovedHeight)
}

// computeVaultBackfillFrom derives the starting Decred block height for a vault's
// backfill from its MAYAChain creation height (converting 6s MAYA blocks to 5m
// Decred blocks with a 2x safety margin and a 1-day minimum floor). Falls back
// to defaultVaultBackfillLookback when vault creation height is unavailable.
func computeVaultBackfillFrom(vaultBlockHeight, mayaHeight, toApprovedHeight, startBlockHeight int64) int64 {
	var fromHeight int64
	switch {
	case startBlockHeight > 0:
		fromHeight = startBlockHeight
	case vaultBlockHeight > 0 && mayaHeight >= vaultBlockHeight:
		mayaAge := mayaHeight - vaultBlockHeight
		mayaSec := int64(constants.MayachainBlockTime / time.Second)
		if mayaSec <= 0 {
			mayaSec = 6
		}
		dcrSec := int64(300)
		estDCRBlocks := (mayaAge*mayaSec + dcrSec - 1) / dcrSec
		lookback := estDCRBlocks*2 + minVaultBackfillLookback
		fromHeight = toApprovedHeight - lookback + 1
	default:
		fromHeight = toApprovedHeight - defaultVaultBackfillLookback + 1
	}
	if fromHeight < 1 {
		fromHeight = 1
	}
	if fromHeight > toApprovedHeight {
		fromHeight = toApprovedHeight
	}
	return fromHeight
}

func groupRescannedByHeight(obs []core.ObservedTx) []types.TxIn {
	if len(obs) == 0 {
		return nil
	}
	byHeight := make(map[int64][]core.ObservedTx)
	var heights []int64
	for _, o := range obs {
		if _, seen := byHeight[o.BlockHeight]; !seen {
			heights = append(heights, o.BlockHeight)
		}
		byHeight[o.BlockHeight] = append(byHeight[o.BlockHeight], o)
	}
	sort.Slice(heights, func(i, j int) bool { return heights[i] < heights[j] })
	decks := make([]types.TxIn, 0, len(heights))
	for _, h := range heights {
		items := toTxInItems(byHeight[h])
		decks = append(decks, types.TxIn{
			Chain:   common.DCRChain,
			TxArray: items,
			Count:   strconv.Itoa(len(items)),
		})
	}
	return decks
}

func (c *Client) sendNetworkFee(height int64) error {
	feeRate := c.lastFeeRate.Load()
	if feeRate == 0 {
		feeRate, _ = c.feeRateBounds()
	}
	txid, err := c.bridge.PostNetworkFee(height, common.DCRChain, core.EstimateAverageTxSize, feeRate)
	if err != nil {
		return fmt.Errorf("fail to post DCR network fee: %w", err)
	}
	c.logger.Debug().Str("txid", txid.String()).Int64("height", height).Uint64("fee_rate", feeRate).Msg("posted DCR network fee")
	return nil
}

func (c *Client) minConfirmations() int64 {
	if c.cfg.MinConfirmations > 0 {
		return c.cfg.MinConfirmations
	}
	return core.DefaultMinConfirmations
}

func (c *Client) feeRateBounds() (uint64, uint64) {
	minRate := c.cfg.MinSatsPerByte
	if minRate == 0 {
		minRate = core.DefaultMinSatsPerByte
	}
	maxRate := c.cfg.MaxSatsPerByte
	if maxRate == 0 {
		maxRate = core.DefaultMaxSatsPerByte
	}
	if maxRate < minRate {
		maxRate = minRate
	}
	return minRate, maxRate
}

func (c *Client) rpcTimeout() time.Duration {
	if c.cfg.BlockScanner.HTTPRequestTimeout > 0 {
		return c.cfg.BlockScanner.HTTPRequestTimeout
	}
	return rpc.DefaultRPCTimeout
}

func (c *Client) incObserverError(name string) {
	if c.m == nil {
		return
	}
	if counter := c.m.GetCounterVec(metrics.ObserverError); counter != nil {
		counter.WithLabelValues(name, common.DCRChain.String()).Inc()
	}
}

func (c *Client) incSignerError(name string) {
	if c.m == nil {
		return
	}
	if counter := c.m.GetCounterVec(metrics.SignerError); counter != nil {
		counter.WithLabelValues(name, common.DCRChain.String()).Inc()
	}
}

func toTxInItems(obs []core.ObservedTx) []*types.TxInItem {
	if len(obs) == 0 {
		return nil
	}
	items := make([]*types.TxInItem, 0, len(obs))
	for _, o := range obs {
		items = append(items, &types.TxInItem{
			BlockHeight: o.BlockHeight,
			Tx:          o.Tx,
			Sender:      o.Sender,
			To:          o.To,
			Coins:       o.Coins,
			Memo:        o.Memo,
			Gas:         o.Gas,
		})
	}
	return items
}

func fromTxInItems(items []*types.TxInItem) []core.ObservedTx {
	out := make([]core.ObservedTx, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		out = append(out, core.ObservedTx{
			BlockHeight: item.BlockHeight,
			Tx:          item.Tx,
			Sender:      item.Sender,
			To:          item.To,
			Coins:       item.Coins,
			Memo:        item.Memo,
			Gas:         item.Gas,
		})
	}
	return out
}
