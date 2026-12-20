package evm

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/ethereum/go-ethereum/accounts/abi"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	ethclient "github.com/ethereum/go-ethereum/ethclient"
	"github.com/hashicorp/go-multierror"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	tssp "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/tss"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	btypes "gitlab.com/mayachain/mayanode/bifrost/exinfo"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/aggregators"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	mtypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// EVMClient
////////////////////////////////////////////////////////////////////////////////////////

// EVMClient is a generic client for interacting with EVM chains.
type EVMClient struct {
	logger             zerolog.Logger
	cfg                config.BifrostChainConfiguration
	localPubKey        common.PubKey
	kw                 *evm.KeySignWrapper
	ethClient          *ethclient.Client
	evmScanner         *EVMScanner
	bridge             mayaclient.MayachainBridge
	blockScanner       *blockscanner.BlockScanner
	vaultABI           *abi.ABI
	pubkeyMgr          pubkeymanager.PubKeyValidator
	poolMgr            mayaclient.PoolManager
	tssKeySigner       *tss.KeySign
	wg                 *sync.WaitGroup
	stopchan           chan struct{}
	signerCacheManager *signercache.CacheManager
	finality           *finalityTracker

	// pendingLiabilities tracks signed but unconfirmed transaction amounts (value + maxGas)
	// keyed by vault address -> nonce -> amount in Wei.
	pendingLiabilities map[string]map[uint64]*big.Int
	liabilityMu        sync.Mutex

	// signingReady is set to true once pending liabilities have been reconstructed.
	// SignTx will reject requests until this is true to prevent overspending.
	signingReady atomic.Bool
}

// NewEVMClient creates a new EVMClient.
func NewEVMClient(
	thorKeys *mayaclient.Keys,
	cfg config.BifrostChainConfiguration,
	server *tssp.TssServer,
	bridge mayaclient.MayachainBridge,
	m *metrics.Metrics,
	pubkeyMgr pubkeymanager.PubKeyValidator,
	poolMgr mayaclient.PoolManager,
) (*EVMClient, error) {
	// check required arguments
	if thorKeys == nil {
		return nil, fmt.Errorf("failed to create EVM client, maya keys empty")
	}
	if bridge == nil {
		return nil, errors.New("mayachain bridge is nil")
	}
	if pubkeyMgr == nil {
		return nil, errors.New("pubkey manager is nil")
	}
	if poolMgr == nil {
		return nil, errors.New("pool manager is nil")
	}

	// create keys
	tssKm, err := tss.NewKeySign(server, bridge)
	if err != nil {
		return nil, fmt.Errorf("failed to create tss signer: %w", err)
	}

	priv, err := thorKeys.GetPrivateKey()
	if err != nil {
		return nil, fmt.Errorf("failed to get private key: %w", err)
	}

	temp, err := codec.ToTmPubKeyInterface(priv.PubKey())
	if err != nil {
		return nil, fmt.Errorf("failed to get tm pub key: %w", err)
	}
	pk, err := common.NewPubKeyFromCrypto(temp)
	if err != nil {
		return nil, fmt.Errorf("failed to get pub key: %w", err)
	}
	evmPrivateKey, err := evm.GetPrivateKey(priv)
	if err != nil {
		return nil, err
	}

	clog := log.With().Str("module", "evm").Stringer("chain", cfg.ChainID).Logger()

	// create the rpc client, with an Authorization header if one is configured
	rpcAuth := evm.RPCAuth{
		Bearer:   cfg.AuthorizationBearer,
		UserName: cfg.UserName,
		Password: cfg.Password,
	}
	clog.Info().Str("rpc_auth", rpcAuth.Mode()).Msg("initializing evm rpc client")
	if rpcAuth.IgnoredBasicAuth() {
		clog.Warn().Msg("only one of username and password is set: no basic auth is sent to the evm rpc")
	}
	ethClient, err := evm.DialEthClient(cfg.RPCHost, rpcAuth)
	if err != nil {
		return nil, err
	}

	rpcClient, err := evm.NewEthRPC(ethClient, cfg.BlockScanner.HTTPRequestTimeout, cfg.ChainID.String())
	if err != nil {
		return nil, fmt.Errorf("fail to create %s rpc client: %w", cfg.ChainID, err)
	}

	// get chain id and pin it: never sign with whatever chain id the rpc reports
	rpcChainID, err := getChainID(ethClient, cfg.BlockScanner.HTTPRequestTimeout)
	if err != nil {
		return nil, err
	}
	chainID, err := evm.ResolveChainID(cfg.ChainID, cfg.ExpectedChainID, rpcChainID)
	if err != nil {
		return nil, fmt.Errorf("fail to verify chain id: %w", err)
	}

	// create keysign wrapper
	keysignWrapper, err := evm.NewKeySignWrapper(evmPrivateKey, pk, tssKm, chainID, cfg.ChainID.String())
	if err != nil {
		return nil, fmt.Errorf("fail to create %s key sign wrapper: %w", cfg.ChainID, err)
	}

	// load vault abi
	vaultABI, _, err := evm.GetContractABI(routerContractABI, erc20ContractABI)
	if err != nil {
		return nil, fmt.Errorf("fail to get contract abi: %w", err)
	}

	// TODO: Do we need to call this?
	pubkeyMgr.GetPubKeys()

	c := &EVMClient{
		logger:             clog,
		cfg:                cfg,
		ethClient:          ethClient,
		localPubKey:        pk,
		kw:                 keysignWrapper,
		bridge:             bridge,
		vaultABI:           vaultABI,
		pubkeyMgr:          pubkeyMgr,
		poolMgr:            poolMgr,
		tssKeySigner:       tssKm,
		wg:                 &sync.WaitGroup{},
		stopchan:           make(chan struct{}),
		pendingLiabilities: make(map[string]map[uint64]*big.Int),
	}

	// initialize storage
	var path string // if not set later, will in memory storage
	if len(c.cfg.BlockScanner.DBPath) > 0 {
		path = fmt.Sprintf("%s/%s", c.cfg.BlockScanner.DBPath, c.cfg.BlockScanner.ChainID)
	}
	storage, err := blockscanner.NewBlockScannerStorage(path, c.cfg.ScannerLevelDB)
	if err != nil {
		return c, fmt.Errorf("fail to create blockscanner storage: %w", err)
	}
	signerCacheManager, err := signercache.NewSignerCacheManager(storage.GetInternalDb())
	if err != nil {
		return nil, fmt.Errorf("fail to create signer cache manager")
	}
	c.signerCacheManager = signerCacheManager

	// create block scanner
	c.evmScanner, err = NewEVMScanner(
		c.cfg.BlockScanner,
		storage,
		chainID,
		ethClient,
		rpcClient,
		c.bridge,
		m,
		pubkeyMgr,
		signerCacheManager,
	)
	if err != nil {
		return c, fmt.Errorf("fail to create evm block scanner: %w", err)
	}

	// resolve the finality rule; a chain without one refuses to start rather than
	// crashing (or guessing) on its first observation
	c.finality, err = newFinalityTracker(c.cfg, rpcClient)
	if err != nil {
		return c, fmt.Errorf("fail to resolve finality: %w", err)
	}
	if c.finality.fallbackReason != nil {
		c.logger.Warn().Err(c.finality.fallbackReason).
			Int64("confirmations", c.finality.confirmationsRequired()).
			Msg("rpc does not serve the finalized block tag, falling back to confirmations")
	}

	// initialize block scanner
	c.blockScanner, err = blockscanner.NewBlockScanner(
		c.cfg.BlockScanner, storage, m, c.bridge, c.evmScanner,
	)
	if err != nil {
		return c, fmt.Errorf("fail to create block scanner: %w", err)
	}

	// TODO: Is this necessary?
	localNodeAddress, err := c.localPubKey.GetAddress(cfg.ChainID)
	if err != nil {
		c.logger.Err(err).Stringer("chain", cfg.ChainID).Msg("failed to get local node address")
	}
	c.logger.Info().
		Stringer("chain", cfg.ChainID).
		Stringer("address", localNodeAddress).
		Msg("local node address")

	return c, nil
}

// getPendingLiability returns the sum of all pending (signed but unconfirmed) liabilities
// for the given vault address at nonces other than signingNonce, and prunes entries for
// nonces that have already been confirmed. The reservation at signingNonce is left out
// because the transaction being signed competes with it: only one transaction per nonce
// can be mined, so a re-sign of a dropped outbound must not pay for its own old copy.
func (c *EVMClient) getPendingLiability(vaultAddr string, confirmedNonce, signingNonce uint64) *big.Int {
	c.liabilityMu.Lock()
	defer c.liabilityMu.Unlock()

	total := big.NewInt(0)
	vaultLiabilities, exists := c.pendingLiabilities[vaultAddr]
	if !exists {
		return total
	}

	// Prune confirmed nonces and sum pending liabilities
	for nonce, amount := range vaultLiabilities {
		if nonce < confirmedNonce {
			delete(vaultLiabilities, nonce)
			continue
		}
		if nonce == signingNonce {
			continue
		}
		total.Add(total, amount)
	}
	return total
}

// recordLiability records the liability (value + estimated fee) for a signed transaction.
// A nonce holds one reservation: when a transaction is signed again at a nonce that
// already has one, the larger amount is kept, as either copy may be the one mined.
func (c *EVMClient) recordLiability(vaultAddr string, nonce uint64, amount *big.Int) {
	c.liabilityMu.Lock()
	defer c.liabilityMu.Unlock()

	if c.pendingLiabilities[vaultAddr] == nil {
		c.pendingLiabilities[vaultAddr] = make(map[uint64]*big.Int)
	}
	if existing, ok := c.pendingLiabilities[vaultAddr][nonce]; ok && existing.Cmp(amount) > 0 {
		return
	}
	c.pendingLiabilities[vaultAddr][nonce] = amount
}

// reconstructLiabilities scans the pending block on startup to reconstruct
// in-memory liability tracking for transactions that were signed before a restart.
// It sets signingReady to true once complete, allowing SignTx to proceed.
func (c *EVMClient) reconstructLiabilities() {
	defer c.wg.Done()

	// Get all vault addresses this node is a signer for
	vaultAddresses := make([]string, 0)
	for _, pk := range c.pubkeyMgr.GetAlgoPubKeys(c.cfg.ChainID.GetSigningAlgo()) {
		addr, err := pk.GetAddress(c.cfg.ChainID)
		if err != nil {
			c.logger.Warn().Err(err).Str("pubkey", pk.String()).Msg("failed to get vault address")
			continue
		}
		vaultAddresses = append(vaultAddresses, addr.String())
	}

	if len(vaultAddresses) == 0 {
		c.logger.Info().Msg("no vault addresses found, skipping liability reconstruction")
		c.signingReady.Store(true)
		return
	}

	// WaitGroup for local reconstruction routine
	var reconWg sync.WaitGroup
	// at least one worker: with an unbuffered semaphore the first send blocks
	// forever and signing never becomes ready
	concurrency := max(c.cfg.ReconstructLiabilitiesConcurrency, 1)
	sem := make(chan struct{}, concurrency)
	c.logger.Info().
		Int("vault_count", len(vaultAddresses)).
		Int("concurrency", concurrency).
		Msg("starting liability reconstruction for vaults")

	for _, vaultAddr := range vaultAddresses {
		sem <- struct{}{}
		reconWg.Add(1)
		go func(vAddr string) {
			c.logger.Info().Str("vault", vAddr).Msg("starting liability reconstruction for vault")
			defer func() { <-sem }()
			defer reconWg.Done()
			const maxRetries = 12 // ~60 seconds total (12 * 5s)
			retryCount := 0
			for {
				select {
				case <-c.stopchan:
					return
				default:
				}

				ready, err := c.reconstructVaultLiability(vAddr)
				if err != nil {
					c.logger.Warn().Err(err).Str("vault", vAddr).Msg("failed to reconstruct liability, retrying")
				} else if ready {
					return
				}

				retryCount++
				if retryCount >= maxRetries {
					c.logger.Warn().
						Str("vault", vAddr).
						Int("retries", retryCount).
						Msg("could not fully reconstruct liabilities, proceeding anyway")
					return
				}

				// Wait before retrying
				select {
				case <-c.stopchan:
					return
				case <-time.After(5 * time.Second):
				}
			}
		}(vaultAddr)
	}

	// Wait for all vaults to be ready
	reconWg.Wait()

	select {
	case <-c.stopchan:
		return
	default:
		c.logger.Info().Msg("liability reconstruction complete, client ready for signing")
		c.signingReady.Store(true)
	}
}

// reconstructVaultLiability checks a single vault's pending transactions and reconstructs liabilities.
// Returns (ready, error) - ready is true if the vault is safe to sign, false if we need to wait.
func (c *EVMClient) reconstructVaultLiability(vaultAddr string) (bool, error) {
	ctx, cancel := c.getTimeoutContext()
	defer cancel()

	addr := ecommon.HexToAddress(vaultAddr)

	// Get confirmed and pending nonces
	confirmedNonce, err := c.ethClient.NonceAt(ctx, addr, nil)
	if err != nil {
		return false, fmt.Errorf("failed to get confirmed nonce: %w", err)
	}

	ctx2, cancel2 := c.getTimeoutContext()
	defer cancel2()
	pendingNonce, err := c.ethClient.PendingNonceAt(ctx2, addr)
	if err != nil {
		return false, fmt.Errorf("failed to get pending nonce: %w", err)
	}

	pendingCount := pendingNonce - confirmedNonce
	if pendingCount == 0 {
		// No pending transactions, vault is ready
		return true, nil
	}

	c.logger.Info().
		Str("vault", vaultAddr).
		Uint64("confirmedNonce", confirmedNonce).
		Uint64("pendingNonce", pendingNonce).
		Uint64("pendingCount", pendingCount).
		Msg("detected pending transactions on startup")

	// Fetch pending block to find our transactions
	// BlockByNumber with nil returns the pending block
	ctx3, cancel3 := c.getTimeoutContext()
	defer cancel3()
	pendingBlock, err := c.ethClient.BlockByNumber(ctx3, nil)
	if err != nil {
		return false, fmt.Errorf("failed to get pending block: %w", err)
	}

	foundCount := uint64(0)
	for _, tx := range pendingBlock.Transactions() {
		// Get sender address using the scanner's signer
		sender, err := etypes.Sender(c.evmScanner.eipSigner, tx)
		if err != nil {
			continue
		}

		if !strings.EqualFold(sender.Hex(), vaultAddr) {
			continue
		}

		// This is our transaction - record the liability
		nonce := tx.Nonce()
		if nonce >= confirmedNonce && nonce < pendingNonce {
			// Calculate liability: value + max gas cost
			liability := new(big.Int).Set(tx.Value())
			maxGasCost := new(big.Int).Mul(tx.GasFeeCap(), big.NewInt(int64(tx.Gas())))
			liability.Add(liability, maxGasCost)

			c.recordLiability(vaultAddr, nonce, liability)
			foundCount++

			c.logger.Info().
				Str("vault", vaultAddr).
				Uint64("nonce", nonce).
				Str("liability", liability.String()).
				Msg("reconstructed liability from pending transaction")
		}
	}

	if foundCount < pendingCount {
		c.logger.Warn().
			Str("vault", vaultAddr).
			Uint64("expected", pendingCount).
			Uint64("found", foundCount).
			Msg("cannot see all pending transactions, waiting for confirmation")
		return false, nil
	}

	return true, nil
}

// Start starts the chain client with the given queues.
func (c *EVMClient) Start(globalTxsQueue chan stypes.TxIn, globalErrataQueue chan stypes.ErrataBlock, exInfoDispatcher btypes.ExInfoDispatcher) {
	c.evmScanner.globalErrataQueue = globalErrataQueue
	c.tssKeySigner.Start()
	c.blockScanner.Start(globalTxsQueue, exInfoDispatcher)
	c.wg.Add(1)
	go c.unstuck()
	c.wg.Add(1)
	go c.reconstructLiabilities()
}

// Stop stops the chain client.
func (c *EVMClient) Stop() {
	c.tssKeySigner.Stop()
	c.blockScanner.Stop()
	close(c.stopchan)
	c.wg.Wait()
}

// IsBlockScannerHealthy returns true if the block scanner is healthy.
func (c *EVMClient) IsBlockScannerHealthy() bool {
	return c.blockScanner.IsHealthy()
}

// --------------------------------- config ---------------------------------

// GetConfig returns the chain configuration.
func (c *EVMClient) GetConfig() config.BifrostChainConfiguration {
	return c.cfg
}

// GetChain returns the chain.
func (c *EVMClient) GetChain() common.Chain {
	return c.cfg.ChainID
}

// --------------------------------- status ---------------------------------

// GetHeight returns the current height of the chain.
func (c *EVMClient) GetHeight() (int64, error) {
	return c.evmScanner.GetHeight()
}

// GetBlockScannerHeight returns blockscanner height
func (c *EVMClient) GetBlockScannerHeight() (int64, error) {
	return c.blockScanner.PreviousHeight(), nil
}

func (c *EVMClient) GetLatestTxForVault(vault string) (string, string, error) {
	lastObserved, err := c.signerCacheManager.GetLatestRecordedTx(stypes.InboundCacheKey(vault, c.GetChain().String()))
	if err != nil {
		return "", "", err
	}
	lastBroadCasted, err := c.signerCacheManager.GetLatestRecordedTx(stypes.BroadcastCacheKey(vault, c.GetChain().String()))
	return lastObserved, lastBroadCasted, err
}

// GetGasEstimateForSolvency returns the gas estimate for solvency checks.
func (c *EVMClient) GetGasEstimateForSolvency() cosmos.Uint {
	return evm.SolvencyGasEstimate(
		c.cfg.ChainID,
		c.cfg.BlockScanner.MaxGasLimit,
		c.evmScanner.lastReportedGasPrice.Load(),
	)
}

// GetAddress returns the address for the given public key.
func (c *EVMClient) GetAddress(poolPubKey common.PubKey) string {
	addr, err := poolPubKey.GetAddress(c.cfg.ChainID)
	if err != nil {
		c.logger.Error().Err(err).Str("pool_pub_key", poolPubKey.String()).Msg("fail to get pool address")
		return ""
	}
	return addr.String()
}

// GetAccount returns the account for the given public key.
func (c *EVMClient) GetAccount(pk common.PubKey, height *big.Int) (common.Account, error) {
	addr := c.GetAddress(pk)
	nonce, err := c.evmScanner.GetNonce(addr)
	if err != nil {
		return common.Account{}, err
	}
	coins, err := c.GetBalances(addr, height, c.getSmartContractAddr(pk))
	if err != nil {
		return common.Account{}, err
	}
	account := common.NewAccount(int64(nonce), 0, coins, false)
	return account, nil
}

// GetVaultAccount returns balances for exactly the assets tracked by the
// protocol vault, independent of node-local token metadata discovery.
func (c *EVMClient) GetVaultAccount(vault mtypes.Vault, height *big.Int) (common.Account, error) {
	accountPubKey, err := vault.AlgoPubKey(c.GetChain())
	if err != nil {
		return common.Account{}, err
	}
	addr := c.GetAddress(accountPubKey)
	nonce, err := c.evmScanner.GetNonce(addr)
	if err != nil {
		return common.Account{}, err
	}
	coins, err := c.GetVaultBalances(addr, height, vault)
	if err != nil {
		return common.Account{}, err
	}
	return common.NewAccount(int64(nonce), 0, coins, false), nil
}

// GetAccountByAddress returns the account for the given address.
func (c *EVMClient) GetAccountByAddress(address string, height *big.Int) (common.Account, error) {
	nonce, err := c.evmScanner.GetNonce(address)
	if err != nil {
		return common.Account{}, err
	}
	coins, err := c.GetBalances(address, height, c.getSmartContractByAddress(common.Address(address)))
	if err != nil {
		return common.Account{}, err
	}
	account := common.NewAccount(int64(nonce), 0, coins, false)
	return account, nil
}

/* Gas-related methods */

func (c *EVMClient) getSmartContractAddr(pubkey common.PubKey) common.Address {
	return c.pubkeyMgr.GetContract(c.cfg.ChainID, pubkey)
}

func (c *EVMClient) getSmartContractByAddress(addr common.Address) common.Address {
	for _, pk := range c.pubkeyMgr.GetAlgoPubKeys(c.cfg.ChainID.GetSigningAlgo()) {
		evmAddr, err := pk.GetAddress(c.cfg.ChainID)
		if err != nil {
			c.logger.Warn().
				Err(err).
				Str("chain", c.cfg.ChainID.String()).
				Str("address", addr.String()).
				Str("pubkey", pk.String()).
				Msg("fail to get address for pubkey")
			continue
		}
		if evmAddr.Equals(addr) {
			return c.pubkeyMgr.GetContract(c.cfg.ChainID, pk)
		}
	}
	return common.NoAddress
}

func (c *EVMClient) getTokenAddressFromAsset(asset common.Asset) string {
	if asset.Equals(c.cfg.ChainID.GetGasAsset()) {
		return evm.NativeTokenAddr
	}
	allParts := strings.Split(asset.Symbol.String(), "-")
	return allParts[len(allParts)-1]
}

// --------------------------------- balances ---------------------------------

// vaultRouter returns the router holding the vault's token allowances: the router the
// protocol recorded for the vault (identical on every node), else the pubkey
// manager's view of it.
func (c *EVMClient) vaultRouter(vault mtypes.Vault) common.Address {
	if router := vault.GetContract(c.cfg.ChainID).Router; !router.IsEmpty() {
		return router
	}
	return c.getSmartContractAddr(vault.PubKey)
}

// GetBalance returns the balance of the provided address. Token balances are the
// vault's allowance in router, which must be the vault's own router: after a router
// upgrade the first known router is not necessarily the vault's.
func (c *EVMClient) GetBalance(addr, token string, height *big.Int, router common.Address) (*big.Int, error) {
	if evm.IsNative(token) {
		return c.evmScanner.tokenManager.GetBalance(addr, token, height, "")
	}
	if router.IsEmpty() {
		return nil, fmt.Errorf("no router for %s on %s", addr, c.cfg.ChainID)
	}
	return c.evmScanner.tokenManager.GetBalance(addr, token, height, router.String())
}

// GetBalances returns the balances of the provided address, reading token
// allowances from router.
func (c *EVMClient) GetBalances(addr string, height *big.Int, router common.Address) (common.Coins, error) {
	// for all the tokens the chain client has dealt with before
	tokens, err := c.evmScanner.GetTokens()
	if err != nil {
		return nil, fmt.Errorf("fail to get all the tokens: %w", err)
	}
	coins := common.Coins{}
	for _, token := range tokens {
		var balance *big.Int
		balance, err = c.GetBalance(addr, token.Address, height, router)
		if err != nil {
			c.logger.Err(err).Str("token", token.Address).Msg("fail to get balance for token")
			continue
		}
		asset := c.cfg.ChainID.GetGasAsset()
		if !strings.EqualFold(token.Address, evm.NativeTokenAddr) {
			asset, err = c.evmScanner.tokenManager.GetAssetFromTokenAddress(token.Address)
			if err != nil {
				c.logger.Err(err).Str("token", token.Address).Msg("fail to get asset from token address")
				return nil, err
			}
		}
		bal := c.evmScanner.tokenManager.ConvertAmount(token.Address, balance)
		coins = append(coins, common.NewCoin(asset, bal))
	}

	return coins.Distinct(), nil
}

// GetVaultBalances queries a stable, sorted set of assets from the protocol
// vault so all validators build the same solvency coin list.
func (c *EVMClient) GetVaultBalances(addr string, height *big.Int, vault mtypes.Vault) (common.Coins, error) {
	assets := make([]common.Asset, 0, len(vault.Coins))
	seen := make(map[string]struct{}, len(vault.Coins))
	for _, coin := range vault.Coins {
		if !coin.Asset.Chain.Equals(c.cfg.ChainID) {
			continue
		}
		key := coin.Asset.String()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		assets = append(assets, coin.Asset)
	}
	sort.Slice(assets, func(i, j int) bool {
		return assets[i].String() < assets[j].String()
	})

	router := c.vaultRouter(vault)
	coins := make(common.Coins, 0, len(assets))
	for _, asset := range assets {
		tokenAddr := c.getTokenAddressFromAsset(asset)
		balance, err := c.GetBalance(addr, tokenAddr, height, router)
		if err != nil {
			return nil, fmt.Errorf("fail to get vault balance for token %s: %w", tokenAddr, err)
		}
		amount := c.evmScanner.tokenManager.ConvertAmount(tokenAddr, balance)
		coins = append(coins, common.NewCoin(asset, amount))
	}
	return coins, nil
}

// --------------------------------- gas ---------------------------------

// GetGasFee returns the gas fee based on the current gas price.
func (c *EVMClient) GetGasFee(gas uint64) common.Gas {
	return common.GetEVMGasFee(c.cfg.ChainID, c.GetGasPrice(), gas)
}

// GetGasPrice returns the current gas price.
func (c *EVMClient) GetGasPrice() *big.Int {
	gasPrice := c.evmScanner.GetGasPrice()
	return gasPrice
}

// --------------------------------- build transaction ---------------------------------

// getOutboundTxData generates the tx data and tx value of the outbound Router Contract call, and checks if the router contract has been updated
func (c *EVMClient) getOutboundTxData(txOutItem stypes.TxOutItem, memo mem.Memo, contractAddr common.Address) ([]byte, bool, *big.Int, error) {
	var data []byte
	var err error
	var tokenAddr string
	value := big.NewInt(0)
	evmValue := big.NewInt(0)
	hasRouterUpdated := false

	if len(txOutItem.Coins) == 1 {
		coin := txOutItem.Coins[0]
		tokenAddr = c.getTokenAddressFromAsset(coin.Asset)
		value = value.Add(value, coin.Amount.BigInt())
		value = c.evmScanner.tokenManager.ConvertSigningAmount(value, tokenAddr)
		if strings.EqualFold(tokenAddr, evm.NativeTokenAddr) {
			evmValue = value
		}
	}

	toAddr := ecommon.HexToAddress(txOutItem.ToAddress.String())

	switch memo.GetType() {
	case mem.TxOutbound, mem.TxRefund, mem.TxRagnarok:
		if txOutItem.Aggregator == "" {
			data, err = c.vaultABI.Pack("transferOut", toAddr, ecommon.HexToAddress(tokenAddr), value, txOutItem.Memo)
			if err != nil {
				return nil, hasRouterUpdated, nil, fmt.Errorf("fail to create data to call smart contract(transferOut): %w", err)
			}
		} else {
			memoType := memo.GetType()
			if memoType == mem.TxRefund || memoType == mem.TxRagnarok {
				return nil, hasRouterUpdated, nil, fmt.Errorf("%s can't use transferOutAndCall", memoType)
			}
			c.logger.Info().Msgf("aggregator target asset address: %s", txOutItem.AggregatorTargetAsset)
			if evmValue.Uint64() == 0 {
				return nil, hasRouterUpdated, nil, fmt.Errorf("transferOutAndCall can only be used when outbound asset is native")
			}
			targetLimit := txOutItem.AggregatorTargetLimit
			if targetLimit == nil {
				zeroLimit := cosmos.ZeroUint()
				targetLimit = &zeroLimit
			}
			aggAddr := ecommon.HexToAddress(txOutItem.Aggregator)
			targetAddr := ecommon.HexToAddress(txOutItem.AggregatorTargetAsset)
			// when address can't be round trip , the tx out item will be dropped
			if !strings.EqualFold(aggAddr.String(), txOutItem.Aggregator) {
				c.logger.Error().Msgf("aggregator address can't roundtrip , ignore tx (%s != %s)", txOutItem.Aggregator, aggAddr.String())
				return nil, hasRouterUpdated, nil, nil
			}
			if !strings.EqualFold(targetAddr.String(), txOutItem.AggregatorTargetAsset) {
				c.logger.Error().Msgf("aggregator target asset address can't roundtrip , ignore tx (%s != %s)", txOutItem.AggregatorTargetAsset, targetAddr.String())
				return nil, hasRouterUpdated, nil, nil
			}
			data, err = c.vaultABI.Pack("transferOutAndCall", aggAddr, targetAddr, toAddr, targetLimit.BigInt(), txOutItem.Memo)
			if err != nil {
				return nil, hasRouterUpdated, nil, fmt.Errorf("fail to create data to call smart contract(transferOutAndCall): %w", err)
			}
		}
	case mem.TxMigrate, mem.TxYggdrasilFund:
		if txOutItem.Aggregator != "" || txOutItem.AggregatorTargetAsset != "" {
			return nil, hasRouterUpdated, nil, fmt.Errorf("migration / yggdrasil+ can't use aggregator")
		}
		if strings.EqualFold(tokenAddr, evm.NativeTokenAddr) {
			data, err = c.vaultABI.Pack("transferOut", toAddr, ecommon.HexToAddress(tokenAddr), value, txOutItem.Memo)
			if err != nil {
				return nil, hasRouterUpdated, nil, fmt.Errorf("fail to create data to call smart contract(transferOut): %w", err)
			}
		} else {
			newSmartContractAddr := c.getSmartContractByAddress(txOutItem.ToAddress)
			if newSmartContractAddr.IsEmpty() {
				return nil, hasRouterUpdated, nil, fmt.Errorf("fail to get new smart contract address")
			}
			data, err = c.vaultABI.Pack("transferAllowance", ecommon.HexToAddress(newSmartContractAddr.String()), toAddr, ecommon.HexToAddress(tokenAddr), value, txOutItem.Memo)
			if err != nil {
				return nil, hasRouterUpdated, nil, fmt.Errorf("fail to create data to call smart contract(transferAllowance): %w", err)
			}
		}
	case mem.TxYggdrasilReturn:
		if txOutItem.Aggregator != "" || txOutItem.AggregatorTargetAsset != "" {
			return nil, hasRouterUpdated, nil, fmt.Errorf("yggdrasil- can't use aggregator")
		}
		newSmartContractAddr := c.getSmartContractByAddress(txOutItem.ToAddress)
		if newSmartContractAddr.IsEmpty() {
			return nil, hasRouterUpdated, nil, fmt.Errorf("fail to get new smart contract address")
		}
		hasRouterUpdated = !newSmartContractAddr.Equals(contractAddr)

		var coins []evm.RouterCoin
		for _, item := range txOutItem.Coins {
			assetAddr := c.getTokenAddressFromAsset(item.Asset)
			assetAmt := c.evmScanner.tokenManager.ConvertSigningAmount(item.Amount.BigInt(), assetAddr)
			if strings.EqualFold(assetAddr, evm.NativeTokenAddr) {
				evmValue = assetAmt
				continue
			}
			coins = append(coins, evm.RouterCoin{
				Asset:  ecommon.HexToAddress(assetAddr),
				Amount: assetAmt,
			})
		}
		data, err = c.vaultABI.Pack("returnVaultAssets", ecommon.HexToAddress(newSmartContractAddr.String()), toAddr, coins, txOutItem.Memo)
		if err != nil {
			return nil, hasRouterUpdated, nil, fmt.Errorf("fail to create data to call smart contract(transferVaultAssets): %w", err)
		}
	}
	return data, hasRouterUpdated, evmValue, nil
}

func (c *EVMClient) buildOutboundTx(txOutItem stypes.TxOutItem, memo mem.Memo, nonce uint64) (*etypes.Transaction, error) {
	contractAddr := c.getSmartContractAddr(txOutItem.VaultPubKey)
	if contractAddr.IsEmpty() {
		// we may be churning from a vault that does not have a contract
		// try getting the toAddress (new vault) contract instead
		if memo.GetType() == mem.TxMigrate {
			contractAddr = c.getSmartContractByAddress(txOutItem.ToAddress)
		}
		if contractAddr.IsEmpty() {
			if c.cfg.ChainID != common.ARBChain {
				return nil, fmt.Errorf("can't sign tx, fail to get smart contract address")
			}

			// If chain is ARB we will not get a contract address, we will use the to_address from the tx
			contractAddr = txOutItem.ToAddress
		}
	}

	fromAddr, err := txOutItem.VaultPubKey.GetAddress(c.cfg.ChainID)
	if err != nil {
		return nil, fmt.Errorf("fail to get EVM address for pub key(%s): %w", txOutItem.VaultPubKey, err)
	}

	txData, _, evmValue, err := c.getOutboundTxData(txOutItem, memo, contractAddr)
	if err != nil {
		return nil, fmt.Errorf("failed to get outbound tx data %w", err)
	}
	if evmValue == nil {
		evmValue = cosmos.ZeroUint().BigInt()
	}

	// Convert TxOutItem gas rate units to Wei.
	_, gasRateUnitsPerOne := c.cfg.ChainID.GetGasUnits()
	toiGasRateWei := cosmos.NewUint(uint64(txOutItem.GasRate)).MulUint64(common.WeiPerOne).Quo(gasRateUnitsPerOne).BigInt()

	gasRate := c.GetGasPrice()
	if c.cfg.BlockScanner.FixedGasRate > 0 || gasRate.Cmp(big.NewInt(0)) == 0 {
		// if chain gas is zero we are still filling our gas price buffer, use outbound rate
		gasRate = toiGasRateWei
	} else {
		// Thornode uses a gas rate 1.5x the reported network fee for the rate and computed
		// max gas to ensure the rate is sufficient when it is signed later. Since we now know
		// the more recent rate, we will use our current rate with a lower bound on 2/3 the
		// outbound rate (the original rate we reported to Thornode in the network fee).
		lowerBound := toiGasRateWei
		lowerBound.Mul(lowerBound, big.NewInt(2))
		lowerBound.Div(lowerBound, big.NewInt(3))

		// Round the current rate to the configured gas_price_resolution, exactly like
		// the scanner rounds the network fee it reports (see ethereum.go for why a
		// hardcoded bucket strands outbounds once gas drops below it).
		resolutionWei := evm.GasPriceResolutionWei(c.cfg.ChainID, c.cfg.BlockScanner.GasPriceResolution)
		gasRate = evm.RoundGasRateToResolution(gasRate, resolutionWei)

		// if the gas rate is less than the lower bound, use the lower bound
		if gasRate.Cmp(lowerBound) < 0 {
			gasRate = lowerBound
		}
	}

	c.logger.Info().
		Stringer("inHash", txOutItem.InHash).
		Str("outboundRate", toiGasRateWei.String()).
		Str("currentRate", c.GetGasPrice().String()).
		Str("effectiveRate", gasRate.String()).
		Msg("gas rate")

	// outbound tx always send to smart contract address
	estimatedEVMValue := big.NewInt(0)
	if evmValue.Uint64() > 0 {
		// when the EVM value is non-zero, here override it with a fixed value to estimate gas
		// when EVM value is non-zero, if we send the real value for estimate gas, sometimes it will fail, for many reasons, a few I saw during test
		// 1. insufficient fund
		// 2. gas required exceeds allowance
		// as long as we pass in an EVM value , which we almost guarantee it will not exceed the EVM balance , so we can avoid the above two errors
		estimatedEVMValue = estimatedEVMValue.SetInt64(21000)
	}
	createdTx := etypes.NewTransaction(nonce, ecommon.HexToAddress(contractAddr.String()), estimatedEVMValue, c.cfg.BlockScanner.MaxGasLimit, gasRate, txData)
	estimatedGas, err := c.evmScanner.ethRpc.EstimateGas(fromAddr.String(), createdTx)
	if err != nil {
		// in an edge case that vault doesn't have enough fund to fulfill an outbound transaction , it will fail to estimate gas
		// the returned error is `execution reverted`
		// when this fail , chain client should skip the outbound and move on to the next. The network will reschedule the outbound
		// after 300 blocks
		c.logger.Err(err).Msg("fail to estimate gas")
		return nil, nil
	}

	scheduledMaxFee := big.NewInt(0)
	for _, coin := range txOutItem.MaxGas {
		scheduledMaxFee.Add(scheduledMaxFee, common.ConvertMayachainAmountToWei(coin.Amount.BigInt()))
	}

	if txOutItem.Aggregator != "" {
		var gasLimitForAggregator uint64
		gasLimitForAggregator, err = aggregators.FetchDexAggregatorGasLimit(
			common.LatestVersion, c.cfg.ChainID, txOutItem.Aggregator,
		)
		if err != nil {
			c.logger.Err(err).
				Str("aggregator", txOutItem.Aggregator).
				Msg("fail to get aggregator gas limit, aborting to let mayanode reschdule")
			return nil, nil
		}

		// if the estimate gas is over the max, abort and let mayanode reschedule for now
		if estimatedGas > gasLimitForAggregator {
			c.logger.Warn().
				Stringer("in_hash", txOutItem.InHash).
				Stringer("rate", gasRate).
				Uint64("estimated_gas", estimatedGas).
				Uint64("aggregator_gas_limit", gasLimitForAggregator).
				Msg("swap out gas limit exceeded, aborting to let mayanode reschedule")
			return nil, nil
		}

		// set limit to aggregator gas limit
		estimatedGas = gasLimitForAggregator

		// Headroom above the scheduled MaxGas comes from the chain, not local
		// config: consensus validates observed gas against the same value
		// (Least Authority Issue B), so a locally tuned multiplier could only
		// get this signer slashed or reopen the overspend gap.
		multiplier, err := c.bridge.GetConfigInt64(constants.AggregatorOutboundMaxGasMultiplier)
		if err != nil {
			c.logger.Err(err).Stringer("in_hash", txOutItem.InHash).Msg("fail to resolve aggregator max gas multiplier, aborting to let mayanode reschedule")
			return nil, nil
		}
		// Clamp to >= 1 exactly like the consensus-side check does, so a
		// zeroed mimir cannot make the signer compute a 0 fee ceiling (and
		// abort every outbound) while consensus still accepts 1x.
		if multiplier < 1 {
			multiplier = 1
		}
		scheduledMaxFee = scheduledMaxFee.Mul(scheduledMaxFee, big.NewInt(multiplier))
	} else if len(txOutItem.Coins) > 0 && !txOutItem.Coins[0].Asset.IsGasAsset() {
		multiplier, err := c.bridge.GetConfigInt64(constants.TokenOutboundMaxGasMultiplier)
		if err != nil {
			c.logger.Err(err).Stringer("in_hash", txOutItem.InHash).Msg("fail to resolve token max gas multiplier, aborting to let mayanode reschedule")
			return nil, nil
		}
		if multiplier < 1 {
			multiplier = 1
		}
		scheduledMaxFee = scheduledMaxFee.Mul(scheduledMaxFee, big.NewInt(multiplier))
	}

	// determine max gas units based on scheduled max gas (fee) and current rate
	maxGasUnits := new(big.Int).Div(scheduledMaxFee, gasRate).Uint64()

	// if estimated gas is more than the planned gas, abort and let thornode reschedule
	if estimatedGas > maxGasUnits {
		c.logger.Warn().
			Stringer("in_hash", txOutItem.InHash).
			Stringer("rate", gasRate).
			Uint64("estimated_gas_units", estimatedGas).
			Uint64("max_gas_units", maxGasUnits).
			Str("scheduled_max_fee", scheduledMaxFee.String()).
			Msg("max gas exceeded, aborting to let mayanode reschedule")
		return nil, nil
	}

	createdTx = etypes.NewTransaction(
		nonce, ecommon.HexToAddress(contractAddr.String()), evmValue, maxGasUnits, gasRate, txData,
	)

	return createdTx, nil
}

// --------------------------------- sign ---------------------------------

// verifyBroadcast is the signer cache VerifyOnChainFunc: it reports whether the
// recorded broadcast txID is mined or pending. It uses TransactionByHash, which
// also sees mempool txs (a receipt exists only once mined), so a pending tx is
// never taken as absent. Only ethereum.NotFound means absent; any other RPC
// error is ambiguous.
func (c *EVMClient) verifyBroadcast(txID string) signercache.LookupResult {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	onchainTx, _, err := c.ethClient.TransactionByHash(ctx, ecommon.HexToHash(txID))
	switch {
	case err == nil && onchainTx != nil:
		// mined or pending: re-signing would pay twice at another nonce
		return signercache.LookupFound
	case reorg.IsEVMTxNotFoundErr(err):
		return signercache.LookupNotFound
	default:
		return signercache.LookupAmbiguous
	}
}

// SignTx returns the signed transaction.
func (c *EVMClient) SignTx(tx stypes.TxOutItem, height int64) ([]byte, []byte, *stypes.TxInItem, error) {
	// Wait for liability reconstruction to complete before signing
	if !c.signingReady.Load() {
		return nil, nil, nil, fmt.Errorf("client still initializing, cannot sign yet")
	}
	if !tx.Chain.Equals(c.cfg.ChainID) {
		return nil, nil, nil, fmt.Errorf("chain %s is not support by evm chain client", tx.Chain)
	}

	check := c.signerCacheManager.SignTxCacheCheck(tx.CacheHash(),
		signercache.SkipSignerCacheGate(c.bridge, c.GetChain()), c.verifyBroadcast)
	check.Log(c.logger, tx)
	if check.SkipSign {
		return nil, nil, nil, nil
	}

	if tx.ToAddress.IsEmpty() {
		return nil, nil, nil, fmt.Errorf("to address is empty")
	}
	if tx.VaultPubKey.IsEmpty() {
		return nil, nil, nil, fmt.Errorf("vault public key is empty")
	}
	// the outbound is built from Coins[0]; an item without coins (a yggdrasil
	// return from an empty vault) must fail here rather than panic
	if len(tx.Coins) == 0 {
		return nil, nil, nil, fmt.Errorf("coins is empty")
	}

	memo, err := mem.ParseMemo(common.LatestVersion, tx.Memo)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("fail to parse memo(%s):%w", tx.Memo, err)
	}

	if memo.IsInbound() {
		return nil, nil, nil, fmt.Errorf("inbound memo should not be used for outbound tx")
	}

	if len(tx.Memo) == 0 {
		return nil, nil, nil, fmt.Errorf("can't sign tx when it doesn't have memo")
	}

	// the nonce is stored as the transaction checkpoint, if it is set deserialize it
	// so we only retry with the same nonce to avoid double spend
	var nonce uint64
	var fromAddr common.Address
	fromAddr, err = tx.VaultPubKey.GetAddress(c.cfg.ChainID)
	if tx.Checkpoint != nil {
		if err = json.Unmarshal(tx.Checkpoint, &nonce); err != nil {
			return nil, nil, nil, fmt.Errorf("fail to unmarshal checkpoint: %w", err)
		}
		c.logger.Warn().Stringer("in_hash", tx.InHash).Uint64("nonce", nonce).Msg("using checkpoint nonce")
	} else {
		if err != nil {
			return nil, nil, nil, fmt.Errorf("fail to get %s address for pub key(%s): %w", c.GetChain().String(), tx.VaultPubKey, err)
		}
		nonce, err = c.evmScanner.GetNonce(fromAddr.String())
		if err != nil {
			return nil, nil, nil, fmt.Errorf("fail to fetch account(%s) nonce: %w", fromAddr, err)
		}

		// abort signing if the pending nonce is too far in the future
		var finalizedNonce uint64
		finalizedNonce, err = c.evmScanner.ethRpc.GetNonceFinalized(fromAddr.String())
		if err != nil {
			return nil, nil, nil, fmt.Errorf("fail to fetch account(%s) finalized nonce: %w", fromAddr, err)
		}
		if (nonce - finalizedNonce) > c.cfg.MaxPendingNonces {
			c.logger.Warn().
				Uint64("nonce", nonce).
				Uint64("finalizedNonce", finalizedNonce).
				Msg("pending nonce too far in future")
			return nil, nil, nil, fmt.Errorf("pending nonce too far in future")
		}
	}

	// serialize nonce for later
	nonceBytes, err := json.Marshal(nonce)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("fail to marshal nonce: %w", err)
	}

	outboundTx, err := c.buildOutboundTx(tx, memo, nonce)
	if err != nil {
		c.logger.Err(err).Msg("fail to build outbound tx")
		return nil, nil, nil, err
	}

	// if transaction is nil, abort to allow mayanode reschedule
	if outboundTx == nil {
		return nil, nil, nil, nil
	}

	// before signing, confirm the vault has enough gas asset
	gasBalance, err := c.GetBalance(fromAddr.String(), evm.NativeTokenAddr, nil, common.NoAddress)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("fail to get gas asset balance: %w", err)
	}

	// Subtract pending liabilities (signed but unconfirmed transactions at other nonces)
	// from the balance
	confirmedNonce, _ := c.evmScanner.ethRpc.GetNonceFinalized(fromAddr.String())
	pendingLiability := c.getPendingLiability(fromAddr.String(), confirmedNonce, nonce)
	effectiveBalance := new(big.Int).Sub(gasBalance, pendingLiability)

	// Calculate required balance (value + estimated fee)
	evmValue := outboundTx.Value()
	estimatedFee := new(big.Int).Mul(big.NewInt(int64(outboundTx.Gas())), outboundTx.GasPrice())
	requiredBalance := new(big.Int).Add(evmValue, estimatedFee)

	if effectiveBalance.Cmp(requiredBalance) < 0 {
		return nil, nil, nil, fmt.Errorf("insufficient gas asset balance: effective %s (latest %s - liability %s) < required %s",
			effectiveBalance.String(), gasBalance.String(), pendingLiability.String(), requiredBalance.String())
	}

	rawTx, err := c.sign(outboundTx, tx.VaultPubKey, height, tx)
	if err != nil || len(rawTx) == 0 {
		return nil, nonceBytes, nil, fmt.Errorf("fail to sign message: %w", err)
	}

	// Record the liability for this signed transaction (value + estimated fee)
	c.recordLiability(fromAddr.String(), nonce, requiredBalance)

	// create the observation to be sent by the signer before broadcast
	chainHeight, err := c.GetHeight()
	if err != nil { // fall back to the scanner height, thornode voter does not use height
		chainHeight = c.evmScanner.currentBlockHeight.Load()
	}

	coin := tx.Coins[0]
	gas := common.MakeEVMGas(c.GetChain(), outboundTx.GasPrice(), outboundTx.Gas())
	// This is the maximum gas, using the gas limit for instant-observation
	// rather than the GasUsed which can only be gotten from the receipt when scanning.

	signedTx := &etypes.Transaction{}
	if err = signedTx.UnmarshalJSON(rawTx); err != nil {
		return nil, rawTx, nil, fmt.Errorf("fail to unmarshal signed tx: %w", err)
	}

	var txIn *stypes.TxInItem

	if err == nil {
		txIn = stypes.NewTxInItem(
			chainHeight,
			signedTx.Hash().Hex()[2:],
			tx.Memo,
			fromAddr.String(),
			tx.ToAddress.String(),
			common.NewCoins(
				coin,
			),
			gas,
			tx.VaultPubKey,
			"",
			"",
			nil,
		)
	}

	return rawTx, nil, txIn, nil
}

// sign is design to sign a given message with keysign party and keysign wrapper
func (c *EVMClient) sign(tx *etypes.Transaction, poolPubKey common.PubKey, height int64, txOutItem stypes.TxOutItem) ([]byte, error) {
	// The intent ties the EVM transaction hash to the scheduled TxOut.
	rawBytes, err := c.kw.Sign(tx, poolPubKey, tss.NewTxOutSigningIntent(txOutItem, height))
	if err == nil && rawBytes != nil {
		return rawBytes, nil
	}
	var keysignError tss.KeysignError
	if errors.As(err, &keysignError) {
		if len(keysignError.Blame.BlameNodes) == 0 {
			// TSS doesn't know which node to blame
			return nil, fmt.Errorf("fail to sign tx: %w", err)
		}
		// key sign error forward the keysign blame to mayachain
		txID, errPostKeysignFail := c.bridge.PostKeysignFailure(keysignError.Blame, height, txOutItem.Memo, txOutItem.Coins, txOutItem.VaultPubKey)
		if errPostKeysignFail != nil {
			return nil, multierror.Append(err, errPostKeysignFail)
		}
		c.logger.Info().Str("tx_id", txID.String()).Msg("post keysign failure to mayachain")
	}
	return nil, fmt.Errorf("fail to sign tx: %w", err)
}

// --------------------------------- broadcast ---------------------------------

// BroadcastTx broadcasts the transaction and returns the transaction hash.
func (c *EVMClient) BroadcastTx(txOutItem stypes.TxOutItem, hexTx []byte) (string, error) {
	// decode the transaction
	tx := &etypes.Transaction{}
	if err := tx.UnmarshalJSON(hexTx); err != nil {
		return "", err
	}
	txID := tx.Hash().String()

	// get context with default timeout
	ctx, cancel := c.getTimeoutContext()
	defer cancel()

	// send the transaction
	if err := c.ethClient.SendTransaction(ctx, tx); !isAcceptableError(err) {
		c.logger.Error().Str("txid", txID).Err(err).Msg("failed to send transaction")
		return "", err
	}
	c.logger.Info().Str("memo", txOutItem.Memo).Str("txid", txID).Msg("broadcast tx")

	// update the signer cache
	if err := c.signerCacheManager.SetSignedWithTTL(txOutItem.CacheHash(), txOutItem.CacheVault(c.GetChain()), txID, c.cfg.SignerCacheExpiry); err != nil {
		c.logger.Err(err).Interface("txOutItem", txOutItem).Msg("fail to mark tx out item as signed")
	}

	blockHeight, err := c.bridge.GetBlockHeight()
	if err != nil {
		c.logger.Err(err).Msg("fail to get current MAYAChain block height")
		// at this point , the tx already broadcast successfully , don't return an error
		// otherwise will cause the same tx to retry
	} else if err = c.AddSignedTxItem(txID, blockHeight, txOutItem.VaultPubKey.String(), &txOutItem); err != nil {
		c.logger.Err(err).Str("hash", txID).Msg("fail to add signed tx item")
	}

	return txID, nil
}

// --------------------------------- observe ---------------------------------

// OnObservedTxIn is called when a new observed tx is received.
func (c *EVMClient) OnObservedTxIn(txIn stypes.TxInItem, blockHeight int64) {
	m, err := mem.ParseMemo(common.LatestVersion, txIn.Memo)
	if err != nil {
		// Debug log only as ParseMemo error is expected for MAYAName inbounds.
		c.logger.Debug().Err(err).Str("memo", txIn.Memo).Msg("fail to parse memo")
		return
	}
	if !m.IsOutbound() {
		return
	}
	if m.GetTxID().IsEmpty() {
		return
	}
	if err = c.signerCacheManager.SetSigned(txIn.CacheHash(c.GetChain(), m.GetTxID().String()), txIn.CacheVault(c.GetChain()), txIn.Tx); err != nil {
		c.logger.Err(err).Msg("fail to update signer cache")
	}
}

// CheckObservationFinality is called by the observer before it finalises an
// observation, once its confirmations are counted. On a chain whose finality rule
// waits (BSC: the finalized tag, mocknet: confirmations) a deposit can be reorged
// out and replaced with the same nonce before the scanner sees the reorg, and the
// finalised height alone would still let it through, so the tx is looked up again.
// Chains with instant finality (ARB, AVAX) finalise as they are scanned.
func (c *EVMClient) CheckObservationFinality(item stypes.TxInItem, _ int64) reorg.TxCheckStatus {
	if c.finality == nil {
		c.logger.Error().Msg("finality rule not initialised")
		return reorg.TxStatusUnknown
	}
	if c.finality.policy.mode == finalityInstant {
		return reorg.TxStatusConfirmed
	}
	return c.evmScanner.checkObservationFinality(item)
}

// GetConfirmationCount returns the confirmation count for the given tx. It is a
// per-chain constant (0 for instant finality) because it becomes part of the observed
// finalise height that every node must agree on.
func (c *EVMClient) GetConfirmationCount(txIn stypes.TxIn) int64 {
	if c.finality == nil {
		c.logger.Error().Msg("finality rule not initialised")
		return 0
	}
	return c.finality.confirmationsRequired()
}

// ConfirmationCountReady returns true if the confirmation count is ready. Any failure
// keeps the observation pending (it is retried on the next pass) instead of crashing.
func (c *EVMClient) ConfirmationCountReady(txIn stypes.TxIn) bool {
	if c.finality == nil {
		c.logger.Error().Msg("finality rule not initialised, holding observation")
		return false
	}
	ready, err := c.finality.ready(txIn, c.evmScanner.currentBlockHeight.Load())
	if err != nil {
		c.logger.Err(err).Msg("fail to evaluate finality, holding observation")
		return false
	}
	return ready
}

// --------------------------------- helpers ---------------------------------

func (c *EVMClient) getTimeoutContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), c.cfg.BlockScanner.HTTPRequestTimeout)
}
