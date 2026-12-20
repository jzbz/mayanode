package tron

import (
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"

	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	btypes "gitlab.com/mayachain/mayanode/bifrost/exinfo"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	tssp "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/common/tokenlist"
	"gitlab.com/mayachain/mayanode/config"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	mtypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// defaultFeeLimitCapSun caps the fee_limit of TRC20 outbounds when the chain
// configuration does not set block_scanner.max_gas_limit: 200 TRX.
const defaultFeeLimitCapSun = 200_000_000

// tssSigner is the part of tss.KeySign the client uses.
type tssSigner interface {
	RemoteSignAtHeight(msg []byte, algo common.SigningAlgo, poolPubKey string, height int64, intent tss.SigningIntent) ([]byte, []byte, error)
	Start()
	Stop()
}

// Client is the TRON chain client. It observes solidified blocks, and builds
// every outbound transaction locally (protowire encoder) from the TxOutItem and
// consensus data, verifies it, signs it with TSS and broadcasts it with
// /wallet/broadcasthex. No bytes built by a TRON node are ever signed.
type Client struct {
	logger       zerolog.Logger
	cfg          config.BifrostChainConfiguration
	bridge       mayaclient.MayachainBridge
	api          *tronAPI
	scanner      *tronScanner
	blockScanner *blockscanner.BlockScanner
	signerCache  *signercache.CacheManager
	tss          tssSigner
	whitelist    *whitelist
	feeLimitCap  int64
	metrics      *metrics.Metrics

	nodePubKey  common.PubKey
	nodePrivKey *ecdsa.PrivateKey

	// vaultLocks serializes SignTx per vault (ZEC pattern). There is no
	// client-wide lock: a node waiting in one vault's keysign must still be
	// able to join another vault's keysign (retiring and active vaults sign
	// TRON at the same time during churn).
	vaultLocksMu sync.Mutex
	vaultLocks   map[string]*sync.Mutex
	// cacheMu orders the observer's signer-cache records (OnObservedTxIn)
	// against the signer clearing a failed attempt (reconcileSignedCache), so
	// a payment recorded while the attempt is checked is never cleared or
	// missed.
	cacheMu  sync.Mutex
	wg       sync.WaitGroup
	stopchan chan struct{}
}

// NewClient creates the TRON chain client. The full-node HTTP API is
// rpc_host (/wallet), the solidity HTTP API is block_scanner.chain_api
// (/walletsolidity).
func NewClient(
	keys *mayaclient.Keys,
	cfg config.BifrostChainConfiguration,
	server *tssp.TssServer,
	bridge mayaclient.MayachainBridge,
	m *metrics.Metrics,
	pubkeyMgr pubkeymanager.PubKeyValidator,
) (*Client, error) {
	if !cfg.ChainID.Equals(common.TRONChain) {
		return nil, fmt.Errorf("TRON client cannot run chain %s", cfg.ChainID)
	}
	if keys == nil || bridge == nil || m == nil {
		return nil, errors.New("TRON client needs keys, bridge and metrics")
	}
	api, err := newTronAPI(cfg.RPCHost, cfg.BlockScanner.ChainAPI, cfg.BlockScanner.HTTPRequestTimeout)
	if err != nil {
		return nil, err
	}
	logger := log.Logger.With().Str("module", "tron").Logger()

	// No node call at construction: TRC20 metadata is verified lazily by the
	// scanner, so an unreachable or syncing node never stops the client (and
	// TRX with it).
	wl, dropped := newWhitelist(cfg.BlockScanner.WhitelistTokens,
		tokenlist.GetTRONTokenList(common.LatestVersion).Tokens, allowUnlistedTokens, onChainMetadata(api))
	for _, e := range dropped {
		logger.Error().Err(e).Msg("TRC20 whitelist entry dropped")
	}

	priv, err := keys.GetPrivateKey()
	if err != nil {
		return nil, fmt.Errorf("fail to get private key: %w", err)
	}
	ecdsaKey, err := evm.GetPrivateKey(priv)
	if err != nil {
		return nil, fmt.Errorf("fail to convert private key: %w", err)
	}
	tmPub, err := codec.ToTmPubKeyInterface(priv.PubKey())
	if err != nil {
		return nil, fmt.Errorf("fail to get tm pub key: %w", err)
	}
	nodePubKey, err := common.NewPubKeyFromCrypto(tmPub)
	if err != nil {
		return nil, fmt.Errorf("fail to get node pub key: %w", err)
	}

	c := &Client{
		logger:      logger,
		cfg:         cfg,
		bridge:      bridge,
		api:         api,
		whitelist:   wl,
		feeLimitCap: defaultFeeLimitCapSun,
		metrics:     m,
		nodePubKey:  nodePubKey,
		nodePrivKey: ecdsaKey,
		stopchan:    make(chan struct{}),
	}
	if cfg.BlockScanner.MaxGasLimit > 0 && cfg.BlockScanner.MaxGasLimit <= 1<<62 {
		c.feeLimitCap = int64(cfg.BlockScanner.MaxGasLimit)
	}

	c.scanner, err = newTronScanner(cfg.BlockScanner, api, bridge, pubkeyMgr, wl, m)
	if err != nil {
		return nil, err
	}
	keySign, err := tss.NewKeySign(server, bridge)
	if err != nil {
		return nil, fmt.Errorf("fail to create tss signer: %w", err)
	}
	c.tss = keySign

	var path string
	if len(cfg.BlockScanner.DBPath) > 0 {
		path = fmt.Sprintf("%s/%s", cfg.BlockScanner.DBPath, cfg.BlockScanner.ChainID)
	}
	storage, err := blockscanner.NewBlockScannerStorage(path, cfg.ScannerLevelDB)
	if err != nil {
		return nil, fmt.Errorf("fail to create scan storage: %w", err)
	}
	c.blockScanner, err = blockscanner.NewBlockScanner(cfg.BlockScanner, storage, m, bridge, c.scanner)
	if err != nil {
		return nil, fmt.Errorf("fail to create block scanner: %w", err)
	}
	c.signerCache, err = signercache.NewSignerCacheManager(storage.GetInternalDb())
	if err != nil {
		return nil, fmt.Errorf("fail to create signer cache manager: %w", err)
	}
	return c, nil
}

// Start the client. The shared block scanner treats TRON as paused until
// MAYAChain activates it (mayaclient.IsChainActivated), so nothing is scanned,
// posted or signed before 1.136.0.
func (c *Client) Start(globalTxsQueue chan stypes.TxIn, _ chan stypes.ErrataBlock, exInfoDispatcher btypes.ExInfoDispatcher) {
	c.tss.Start()
	c.blockScanner.Start(globalTxsQueue, exInfoDispatcher)
}

// Stop the client.
func (c *Client) Stop() {
	c.tss.Stop()
	c.blockScanner.Stop()
	close(c.stopchan)
	c.wg.Wait()
}

func (c *Client) IsBlockScannerHealthy() bool { return c.blockScanner.IsHealthy() }

func (c *Client) GetChain() common.Chain { return common.TRONChain }

func (c *Client) GetConfig() config.BifrostChainConfiguration { return c.cfg }

// GetHeight returns the latest solidified TRON block.
func (c *Client) GetHeight() (int64, error) { return c.scanner.GetHeight() }

func (c *Client) GetBlockScannerHeight() (int64, error) { return c.blockScanner.PreviousHeight(), nil }

// GetLatestTxForVault returns the last observed and broadcast tx of a vault.
func (c *Client) GetLatestTxForVault(vault string) (string, string, error) {
	lastObserved, err := c.signerCache.GetLatestRecordedTx(stypes.InboundCacheKey(vault, c.GetChain().String()))
	if err != nil {
		return "", "", err
	}
	lastBroadcast, err := c.signerCache.GetLatestRecordedTx(stypes.BroadcastCacheKey(vault, c.GetChain().String()))
	return lastObserved, lastBroadcast, err
}

// GetGasEstimateForSolvency returns the current network fee in MAYAChain units.
func (c *Client) GetGasEstimateForSolvency() cosmos.Uint {
	_, rate := c.scanner.GetNetworkFee()
	return common.TRONChain.NativeGasToMayachain(cosmos.NewUint(rate))
}

// GetAddress returns the TRON address of a pubkey.
func (c *Client) GetAddress(pubKey common.PubKey) string {
	addr, err := pubKey.GetAddress(common.TRONChain)
	if err != nil {
		c.logger.Err(err).Stringer("pubkey", pubKey).Msg("fail to get TRON address")
		return ""
	}
	return addr.String()
}

func (c *Client) GetAccount(pubKey common.PubKey, height *big.Int) (common.Account, error) {
	addr, err := pubKey.GetAddress(common.TRONChain)
	if err != nil {
		return common.Account{}, err
	}
	return c.GetAccountByAddress(addr.String(), height)
}

func (c *Client) GetVaultAccount(vault mtypes.Vault, height *big.Int) (common.Account, error) {
	pk, err := vault.AlgoPubKey(common.TRONChain)
	if err != nil {
		return common.Account{}, err
	}
	return c.GetAccount(pk, height)
}

// GetAccountByAddress returns TRX and whitelisted TRC20 balances on the
// solidified state; height is ignored (java-tron has no historical balances,
// and solidified state matches what the scanner has observed or will next).
// Any lookup failure is an error, never a zero balance; so is a whitelisted
// token whose metadata is not verified yet (its balance is unknown).
func (c *Client) GetAccountByAddress(address string, _ *big.Int) (common.Account, error) {
	raw, err := common.DecodeTRONAddress(address)
	if err != nil {
		return common.Account{}, err
	}
	c.whitelist.verify()
	if pending := c.whitelist.pending(); len(pending) > 0 {
		return common.Account{}, fmt.Errorf("TRC20 %s not verified yet, balances unknown", pending[0].Address)
	}
	acct, err := c.api.GetAccountSolid(address)
	if err != nil {
		return common.Account{}, err
	}
	trx := common.NewCoin(common.TRXAsset, cosmos.NewUint(uint64(acct.Balance)).MulUint64(sunToMaya))
	trx.Decimals = 6
	coins := common.Coins{trx}
	for _, t := range c.whitelist.all() {
		param := make([]byte, 32)
		copy(param[12:], raw[1:])
		res, err := c.api.TriggerConstantSolid(address, t.Address, "balanceOf(address)", fmt.Sprintf("%x", param))
		if err != nil {
			return common.Account{}, err
		}
		if res.reverted() || len(res.ConstantResult) != 1 || len(res.ConstantResult[0]) != 64 {
			return common.Account{}, fmt.Errorf("balanceOf(%s) on %s failed", address, t.Address)
		}
		value, ok := new(big.Int).SetString(res.ConstantResult[0], 16)
		if !ok {
			return common.Account{}, fmt.Errorf("invalid balanceOf result %q", res.ConstantResult[0])
		}
		amount, err := mayaAmountFromToken(value, t.Decimals)
		if err != nil {
			return common.Account{}, err
		}
		coin := common.NewCoin(t.Asset, amount)
		coin.Decimals = int64(t.Decimals)
		coins = coins.Add(coin)
	}
	return common.NewAccount(0, 0, coins, false), nil
}

// GetConfirmationCount: solidified blocks are irreversible.
func (c *Client) GetConfirmationCount(_ stypes.TxIn) int64 { return 0 }

func (c *Client) ConfirmationCountReady(_ stypes.TxIn) bool { return true }

// OnObservedTxIn records an observed vault payment of an outbound in the
// signer cache, like the EVM clients do. When MAYAChain moves an outbound to
// another vault after one vault paid it, the nodes of the new vault saw that
// payment, so they do not pay it again: the attempt has already landed, so
// waiting for it to expire does not help. A failed attempt is observed as
// OUT:<its own txid>, which names no outbound, and is not recorded.
//
// The payment is recorded without expiry, also when it is this node's own
// attempt: it is in a solidified block (the observer calls this for block
// observations; from 1.136.0, which TRON needs, the signer's mempool deck is
// posted without it), so it is final, and reconcileSignedCache must never
// clear it on a later "not found" from a lagging API.
func (c *Client) OnObservedTxIn(txIn stypes.TxInItem, _ int64) {
	m, err := mem.ParseMemo(common.LatestVersion, txIn.Memo)
	if err != nil || !m.IsOutbound() || m.GetTxID().IsEmpty() {
		return
	}
	inHash := m.GetTxID().String()
	if strings.EqualFold(inHash, txIn.Tx) {
		return
	}
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	if err := c.signerCache.SetSignedWithExpiry(txIn.CacheHash(common.TRONChain, inHash), txIn.CacheVault(common.TRONChain), txIn.Tx, 0); err != nil {
		c.logger.Err(err).Str("txid", txIn.Tx).Msg("fail to record an observed TRON outbound in the signer cache")
	}
}

// vaultLock returns the signing lock of a vault.
func (c *Client) vaultLock(vault common.PubKey) *sync.Mutex {
	c.vaultLocksMu.Lock()
	defer c.vaultLocksMu.Unlock()
	if c.vaultLocks == nil {
		c.vaultLocks = map[string]*sync.Mutex{}
	}
	l, ok := c.vaultLocks[vault.String()]
	if !ok {
		l = &sync.Mutex{}
		c.vaultLocks[vault.String()] = l
	}
	return l
}

func (c *Client) signerError(name string) {
	if c.metrics != nil {
		c.metrics.GetCounterVec(metrics.SignerError).WithLabelValues(name, common.TRONChain.String()).Inc()
	}
}

func (c *Client) vaultAddress(pk common.PubKey) ([]byte, string, error) {
	addr, err := pk.GetAddress(common.TRONChain)
	if err != nil {
		return nil, "", err
	}
	raw, err := common.DecodeTRONAddress(addr.String())
	if err != nil {
		return nil, "", err
	}
	return raw, addr.String(), nil
}
