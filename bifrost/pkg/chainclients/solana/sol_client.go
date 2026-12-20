package solana

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

	cosmoscryptoed25519 "github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/hashicorp/go-multierror"
	"github.com/mr-tron/base58"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/syndtr/goleveldb/leveldb"
	"golang.org/x/sync/singleflight"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	btypes "gitlab.com/mayachain/mayanode/bifrost/exinfo"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	sharedtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/solana/rpc"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/solana/types"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	tssp "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	mtypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// Ported from THORNode bifrost/pkg/chainclients/solana at c3d15b5dd (no durable
// nonce, no keep-alive), adapted to MAYANode: pinned EdDSA keysign at the
// outbound's MAYAChain height, keysign failures posted with the vault's secp key,
// no instant observation, signer-cache expiry by the transaction's last valid
// block height, a rent-exempt reserve on every outbound and the chain
// activation gate (SOL is active from network version 1.136.0).

const (
	// rentExemptMinimumLamports is the rent-exempt minimum of a 0-byte System
	// account (890,880 lamports). An outbound that would leave the vault with a
	// balance in (0, minimum) is rejected by Solana ("insufficient funds for
	// rent"), so bifrost refuses to sign it.
	rentExemptMinimumLamports = uint64(890_880)

	// signerCacheExpiryMarginBlocks is added to the last valid block height of
	// a signed transaction before its signer-cache entry may be reconciled.
	signerCacheExpiryMarginBlocks = uint64(32)

	// anchorKeyPrefix stores, per broadcast signature, the anchor of its
	// recent blockhash (slot and block height).
	anchorKeyPrefix = "sol-anchor-v1-"
)

// broadcastLookupDelay is the time to wait after a broadcast error before
// querying the chain to see if the transaction landed anyway. A variable so
// tests can override it.
var broadcastLookupDelay = 3 * time.Second

// errNotSelectedForKeysign is returned by signMessage when this node is not
// part of the keysign committee (empty signature from go-tss).
var errNotSelectedForKeysign = errors.New("not selected for keysign")

// pinnedKeySigner is the go-tss capability SOL requires: a keysign pinned to the
// outbound's MAYAChain height, so every party joins the same round.
type pinnedKeySigner interface {
	RemoteSignAtHeight(msg []byte, algo common.SigningAlgo, poolPubKey string, height int64, intent tss.SigningIntent) ([]byte, []byte, error)
}

// startStopper is implemented by *tss.KeySign.
type startStopper interface {
	Start()
	Stop()
}

// SOLClient is a client for the Solana blockchain
type SOLClient struct {
	logger             zerolog.Logger
	cfg                config.BifrostChainConfiguration
	localAddress       string // SOL address of the node's own ed25519 key ("" if unavailable)
	localKey           ed25519.PrivateKey
	scanner            *SOLScanner
	storage            blockscanner.ScannerStorageSolana
	bridge             mayaclient.MayachainBridge
	tssKeyManager      tss.ThorchainKeyManager
	pubkeyMgr          pubkeymanager.PubKeyValidator
	wg                 *sync.WaitGroup
	stopchan           chan struct{}
	signerCacheManager *signercache.CacheManager
	rpcClient          *rpc.SolRPC
	m                  *metrics.Metrics

	// consensusHashes memoizes successful anchor derivations by keysign height.
	// A height -> (blockhash, slot, block height) mapping is immutable, so every
	// SignTx for the same height reuses one derivation. Errors and abstentions
	// are never stored.
	consensusHashMu     sync.Mutex
	consensusHashes     map[int64]consensusAnchor
	consensusHashNewest int64
	consensusHashGroup  singleflight.Group

	// resignDeadHash remembers blockhashes whose expiry was confirmed at or
	// beyond their anchor slot, so other items using the same expired hash are
	// dropped without another keysign.
	resignDeadMu   sync.Mutex
	resignDeadHash map[string]struct{}
}

// consensusAnchor is the recent blockhash every TSS party embeds for one
// keysign height, with the finalized slot and block height it comes from.
type consensusAnchor struct {
	hash        string
	slot        int64
	blockHeight uint64
}

// lastValidBlockHeight is the last block height a transaction carrying this
// anchor's blockhash can be included at.
func (a consensusAnchor) lastValidBlockHeight() uint64 {
	return a.blockHeight + solMaxProcessingAgeBlocks
}

// NewSOLClient creates a new instance of a SOLClient
func NewSOLClient(
	mayaKeys *mayaclient.Keys,
	cfg config.BifrostChainConfiguration,
	server *tssp.TssServer,
	bridge mayaclient.MayachainBridge,
	m *metrics.Metrics,
	pubkeyMgr pubkeymanager.PubKeyValidator,
) (*SOLClient, error) {
	if mayaKeys == nil {
		return nil, errors.New("maya keys empty")
	}
	if bridge == nil {
		return nil, errors.New("mayachain bridge is nil")
	}
	if pubkeyMgr == nil {
		return nil, errors.New("pubkey manager is nil")
	}

	tssKm, err := tss.NewKeySign(server, bridge)
	if err != nil {
		return nil, fmt.Errorf("failed to create tss signer: %w", err)
	}

	c := &SOLClient{
		logger:        log.With().Str("module", "sol").Stringer("chain", cfg.ChainID).Logger(),
		cfg:           cfg,
		bridge:        bridge,
		tssKeyManager: tssKm,
		pubkeyMgr:     pubkeyMgr,
		wg:            &sync.WaitGroup{},
		stopchan:      make(chan struct{}),
		rpcClient:     rpc.NewSolRPC(cfg.RPCHost, cfg.BlockScanner.HTTPRequestTimeout),
		m:             m,
	}

	// The node's own ed25519 key signs locally when it is the vault (single
	// node mocknet). Not fatal: TSS signing works without it.
	if priv, keyErr := mayaKeys.GetPrivateKeyEDDSA(); keyErr != nil {
		c.logger.Warn().Err(keyErr).Msg("fail to get ed25519 private key, local signing disabled")
	} else {
		c.setLocalKey(priv)
	}

	var path string // in-memory storage when empty
	if len(cfg.BlockScanner.DBPath) > 0 {
		path = fmt.Sprintf("%s/%s", cfg.BlockScanner.DBPath, cfg.BlockScanner.ChainID)
	}
	storage, err := blockscanner.NewBlockScannerStorageSolana(path, cfg.ScannerLevelDB)
	if err != nil {
		return nil, fmt.Errorf("fail to create blockscanner storage: %w", err)
	}
	c.storage = storage
	c.signerCacheManager, err = signercache.NewSignerCacheManager(storage.GetInternalDb())
	if err != nil {
		return nil, fmt.Errorf("fail to create signer cache manager: %w", err)
	}

	c.scanner, err = NewSOLScanner(c.stopchan, cfg.BlockScanner, storage, bridge, m, c.rpcClient, pubkeyMgr)
	if err != nil {
		return nil, fmt.Errorf("fail to create solana scanner: %w", err)
	}
	return c, nil
}

//nolint:staticcheck // SA1019: mayaclient.Keys returns the node's ed25519 key as the cosmos PrivKey type
func (c *SOLClient) setLocalKey(priv *cosmoscryptoed25519.PrivKey) {
	if priv == nil || len(priv.Key) != ed25519.PrivateKeySize {
		return
	}
	key := priv.Key
	pub, ok := key.Public().(ed25519.PublicKey)
	if !ok {
		return
	}
	c.localKey = key
	c.localAddress = base58.Encode(pub)
}

// Start starts the chain client.
func (c *SOLClient) Start(globalTxsQueue chan stypes.TxIn, _ chan stypes.ErrataBlock, exInfoDispatcher btypes.ExInfoDispatcher) {
	c.scanner.globalTxsQueue = globalTxsQueue
	c.scanner.exInfoDispatcher = exInfoDispatcher
	if ss, ok := c.tssKeyManager.(startStopper); ok {
		ss.Start()
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.scanner.Start()
	}()
}

// Stop stops the chain client.
func (c *SOLClient) Stop() {
	if ss, ok := c.tssKeyManager.(startStopper); ok {
		ss.Stop()
	}
	close(c.stopchan)
	c.wg.Wait()
	if c.storage != nil {
		if err := c.storage.Close(); err != nil {
			c.logger.Err(err).Msg("fail to close solana storage")
		}
	}
}

// IsBlockScannerHealthy reports whether the scanner completed its last pass.
// Per-vault health is checked by SignTx.
func (c *SOLClient) IsBlockScannerHealthy() bool {
	return c.scanner.IsHealthy()
}

// GetConfig returns the chain configuration.
func (c *SOLClient) GetConfig() config.BifrostChainConfiguration {
	return c.cfg
}

// GetChain returns the chain.
func (c *SOLClient) GetChain() common.Chain {
	return common.SOLChain
}

// GetHeight returns the current finalized slot.
func (c *SOLClient) GetHeight() (int64, error) {
	return c.scanner.GetHeight()
}

// GetBlockScannerHeight returns the last scanned slot.
func (c *SOLClient) GetBlockScannerHeight() (int64, error) {
	return c.scanner.ScanHeight()
}

func (c *SOLClient) GetLatestTxForVault(vault string) (string, string, error) {
	lastObserved, err := c.signerCacheManager.GetLatestRecordedTx(stypes.InboundCacheKey(vault, c.GetChain().String()))
	if err != nil {
		return "", "", err
	}
	lastBroadCasted, err := c.signerCacheManager.GetLatestRecordedTx(stypes.BroadcastCacheKey(vault, c.GetChain().String()))
	return lastObserved, lastBroadCasted, err
}

// GetAddress returns the SOL address of a vault's ed25519 key ("" for a secp key).
func (c *SOLClient) GetAddress(poolPubKey common.PubKey) string {
	addr, err := poolPubKey.GetAddress(common.SOLChain)
	if err != nil {
		c.logger.Debug().Err(err).Str("pool_pub_key", poolPubKey.String()).Msg("fail to get pool address")
		return ""
	}
	return addr.String()
}

// GetAccount returns the finalized balance of the SOL address of an ed25519 key.
func (c *SOLClient) GetAccount(pk common.PubKey, height *big.Int) (common.Account, error) {
	addr, err := pk.GetAddress(common.SOLChain)
	if err != nil {
		return common.Account{}, fmt.Errorf("fail to get address from pubkey(%s): %w", pk, err)
	}
	return c.GetAccountByAddress(addr.String(), height)
}

// GetVaultAccount uses the vault's ed25519 key. Solana balances are read at the
// latest finalized slot; a historical height is not supported.
//
// While the scanner is running, a vault whose last scan did not observe
// everything (failure or backlog) is refused: an outbound that landed but is
// not observed yet would make it look insolvent. The solvency reporter counts
// the error as a partial check and skips the vault (THORNode marks the whole
// scanner unhealthy instead, which would stop every SOL vault from signing).
// When the scanner itself is not healthy (halted chain, RPC down), only the
// solvency runner reports, and it needs every balance to clear a halt; vault
// health is not refreshed while the chain is halted, so it is not checked.
func (c *SOLClient) GetVaultAccount(vault mtypes.Vault, height *big.Int) (common.Account, error) {
	pubKey, err := vault.AlgoPubKey(c.GetChain())
	if err != nil {
		return common.Account{}, err
	}
	if c.scanner.IsHealthy() {
		addr, err := pubKey.GetAddress(common.SOLChain)
		if err != nil {
			return common.Account{}, fmt.Errorf("fail to get address from pubkey(%s): %w", pubKey, err)
		}
		if !c.scanner.IsVaultHealthy(addr.String()) {
			return common.Account{}, fmt.Errorf("SOL scan of vault %s is not healthy, balance not reported", addr)
		}
	}
	return c.GetAccount(pubKey, height)
}

// GetAccountByAddress returns the finalized SOL balance in 1e8 units. An RPC
// failure is an error, never a zero balance.
func (c *SOLClient) GetAccountByAddress(addr string, _ *big.Int) (common.Account, error) {
	lamports, err := c.rpcClient.GetBalance(addr, "finalized", 0)
	if err != nil {
		return common.Account{}, fmt.Errorf("fail to get balance: %w", err)
	}
	amount := cosmos.NewUintFromBigInt(new(big.Int).Quo(lamports, big.NewInt(10))) // 1e9 -> 1e8
	return common.Account{Coins: common.Coins{common.NewCoin(common.SOLAsset, amount)}}, nil
}

// GetGasEstimateForSolvency returns the fee of three outbounds (one signature
// each) at the current network fee rate, in 1e8 units.
func (c *SOLClient) GetGasEstimateForSolvency() cosmos.Uint {
	native := cosmos.NewUint(3).MulUint64(c.scanner.lastFeeRate.Load())
	return common.SOLChain.NativeGasToMayachain(native)
}

// --------------------------------- sign ---------------------------------

// countAbstain increments the SOL keysign-abstain metric by reason. Nil-safe.
func (c *SOLClient) countAbstain(reason string) {
	if c.m == nil {
		return
	}
	if cv := c.m.GetCounterVec(metrics.SolKeysignAbstain); cv != nil {
		cv.WithLabelValues(reason).Inc()
	}
}

// dropForReschedule abandons an outbound that can never be signed at this
// keysign height. The (nil,nil,nil,nil) result makes the signer remove the item;
// MAYAChain reschedules it at a fresh height. Returning an error instead would
// retain the item, and as the lowest-height SOL item of its vault it would block
// every later SOL outbound of that vault.
func (c *SOLClient) dropForReschedule(tx stypes.TxOutItem, reason string, ev *zerolog.Event, msg string) ([]byte, []byte, *stypes.TxInItem, error) {
	ev.Interface("tx", tx).Str("reason", reason).Msg(msg)
	c.countAbstain(reason)
	return nil, nil, nil, nil
}

// SignTx signs an outbound. The signed transaction is broadcast by the signer;
// it is observed by the finalized scanner, never instantly (the observation is
// always nil).
func (c *SOLClient) SignTx(tx stypes.TxOutItem, height int64) ([]byte, []byte, *stypes.TxInItem, error) {
	if !tx.Chain.Equals(common.SOLChain) {
		return nil, nil, nil, errors.New("tx chain is not solana")
	}
	if tx.VaultPubKeyEddsa.IsEmpty() {
		return nil, nil, nil, errors.New("vault ed25519 public key is empty")
	}
	if height <= 0 {
		return nil, nil, nil, fmt.Errorf("invalid keysign height %d", height)
	}
	active, err := mayaclient.IsChainActivated(c.bridge, common.SOLChain)
	if err != nil || !active {
		c.countAbstain("chain_not_activated")
		return nil, nil, nil, fmt.Errorf("SOL is not activated on MAYAChain (err: %v)", err)
	}

	// Permanent problems of the item itself: drop it.
	if !tx.ToAddress.IsChain(common.SOLChain, common.LatestVersion) {
		return c.dropForReschedule(tx, "invalid_destination", c.logger.Error(), "SOL outbound destination is not a valid recipient")
	}
	if len(tx.Coins) != 1 || !tx.Coins[0].Asset.Equals(common.SOLAsset) || tx.Coins[0].Amount.IsZero() {
		return c.dropForReschedule(tx, "invalid_coins", c.logger.Error(), "SOL outbound must carry exactly one non-zero SOL.SOL coin")
	}
	vaultAddr, err := tx.VaultPubKeyEddsa.GetAddress(common.SOLChain)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("fail to get vault address: %w", err)
	}
	if tx.ToAddress.String() == vaultAddr.String() {
		return c.dropForReschedule(tx, "self_send", c.logger.Error(), "SOL outbound to its own vault")
	}

	// The vault's outbounds must be observable before anything is signed: if
	// this vault's scan is failing, a broadcast could land unobserved and be
	// paid again after the reschedule.
	if !c.scanner.IsVaultHealthy(vaultAddr.String()) {
		c.countAbstain("vault_scan_unhealthy")
		return nil, nil, nil, fmt.Errorf("SOL scan of vault %s is not healthy, not signing", vaultAddr)
	}
	// So must every other vault's: this outbound may have been rescheduled
	// here from a vault that already paid it while its scan was stuck.
	if addr := c.scanner.UnhealthyVault(); addr != "" {
		c.countAbstain("other_vault_scan_unhealthy")
		return nil, nil, nil, fmt.Errorf("SOL scan of vault %s is not healthy, not signing from any vault", addr)
	}

	if skip, cacheErr := c.reconcileSignerCache(tx); cacheErr != nil {
		return nil, nil, nil, cacheErr
	} else if skip {
		return nil, nil, nil, nil
	}

	// A System transfer to an executable (program) or sysvar-owned account
	// fails on chain: it would be signed, fail, expire and be rescheduled
	// forever, holding the vault's signing slot each time. The static
	// blacklist of IsChainV136 only knows the well-known programs.
	if c.recipientNotCreditable(tx.ToAddress.String()) {
		return c.dropForReschedule(tx, "recipient_not_creditable", c.logger.Error(),
			"SOL outbound destination is a program or sysvar account, not signing")
	}

	// Deterministic blockhash: derived from the CONSENSUS keysign height, never
	// from the node's scanner, so every member signs identical bytes.
	anchor, err := c.cachedConsensusBlockHash(height)
	if err != nil {
		if errors.Is(err, errAnchorExpired) {
			return c.dropForReschedule(tx, "anchor_expired_dropped", c.logger.Warn().Err(err),
				"SOL consensus anchor is past MAX_PROCESSING_AGE, dropping for reschedule")
		}
		if errors.Is(err, errAnchorMarginUnavailable) {
			c.countAbstain("anchor_margin_mimir_error")
		} else {
			c.countAbstain("derive_error")
		}
		return nil, nil, nil, fmt.Errorf("fail to derive consensus blockhash: %w", err)
	}
	if anchor.hash == "" {
		c.countAbstain("no_consensus_blockhash")
		return nil, nil, nil, errors.New("no consensus blockhash for SOL height yet; retaining outbound for retry")
	}
	if c.isResignDeadHash(anchor.hash) {
		return c.dropForReschedule(tx, "blockhash_dead_resign_dropped", c.logger.Warn().Str("blockhash", anchor.hash),
			"consensus blockhash expiry already confirmed, dropping for reschedule")
	}
	// Per-node participation gate (never changes the signed bytes): is the hash
	// still usable at the processed tip? Fail closed on error.
	valid, err := c.rpcClient.IsBlockhashValid(anchor.hash, "processed", uint64(anchor.slot))
	if err != nil {
		c.countAbstain("blockhash_valid_rpc_error")
		return nil, nil, nil, fmt.Errorf("cannot verify SOL blockhash validity (fail closed): %w", err)
	}
	if !valid {
		return c.dropForReschedule(tx, "blockhash_expired_dropped", c.logger.Warn().Int64("anchor_slot", anchor.slot),
			"consensus blockhash expired at processed tip, dropping for reschedule")
	}

	solTx, lamports, err := c.CreateTx(tx, anchor.hash)
	if err != nil {
		return c.dropForReschedule(tx, "create_tx_error", c.logger.Error().Err(err), "fail to create SOL transaction")
	}

	// Rent-exempt reserve: never leave the vault between 0 and the rent-exempt
	// minimum (every outbound, not only migrations and ragnarok).
	if reason, rentErr := c.checkRentReserve(vaultAddr.String(), lamports); rentErr != nil {
		c.countAbstain("balance_rpc_error")
		return nil, nil, nil, fmt.Errorf("fail to check vault balance: %w", rentErr)
	} else if reason != "" {
		return c.dropForReschedule(tx, reason, c.logger.Error().Uint64("lamports", lamports),
			"SOL outbound would break the vault's rent-exempt reserve, not signing")
	}

	message, err := solTx.Message.Serialize()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("fail to serialize message: %w", err)
	}
	// go-tss converts the message to a big.Int, which drops leading zero bytes.
	// A legacy message starts with its required-signature count (1).
	if len(message) == 0 || message[0] == 0 {
		return nil, nil, nil, errors.New("SOL message starts with a zero byte, refusing to sign")
	}

	sig, err := c.signMessage(message, tx, vaultAddr.String(), height)
	if err != nil {
		if errors.Is(err, errNotSelectedForKeysign) {
			return nil, nil, nil, nil
		}
		var keysignError tss.KeysignError
		if errors.As(err, &keysignError) && len(keysignError.Blame.BlameNodes) > 0 {
			// handler_tss_keysign looks the vault up by its secp key.
			txID, postErr := c.bridge.PostKeysignFailure(keysignError.Blame, height, tx.Memo, tx.Coins, tx.VaultPubKey)
			if postErr != nil {
				return nil, nil, nil, multierror.Append(err, postErr)
			}
			c.logger.Info().Str("tx_id", txID.String()).Msg("post keysign failure to MAYAChain")
		}
		return nil, nil, nil, fmt.Errorf("fail to sign tx: %w", err)
	}
	if err = solTx.AddSignature(sig); err != nil {
		return nil, nil, nil, fmt.Errorf("fail to add signature: %w", err)
	}
	signedBytes, err := solTx.Serialize()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("fail to serialize signed tx: %w", err)
	}
	if len(signedBytes) > types.MaxTransactionSize {
		return c.dropForReschedule(tx, "tx_too_large", c.logger.Error().Int("size", len(signedBytes)), "signed SOL transaction exceeds the size limit")
	}

	// Remember the anchor of this signature so the broadcast can record its
	// expiry, also after a restart.
	if err := c.storeAnchor(base58.Encode(sig), anchor); err != nil {
		return nil, nil, nil, fmt.Errorf("fail to store blockhash anchor: %w", err)
	}

	// No instant observation: the finalized scanner observes the outbound.
	return signedBytes, nil, nil, nil
}

// solSysvarOwner owns the sysvar accounts, which cannot be credited.
const solSysvarOwner = "Sysvar1111111111111111111111111111111111111"

// recipientNotCreditable reports whether the recipient is an existing account
// that a System transfer cannot credit: an executable (program) account or a
// sysvar-owned account (THORNode durablePreSignReject). An RPC failure fails
// open: the check must not become a liveness gate.
func (c *SOLClient) recipientNotCreditable(to string) bool {
	meta, err := c.rpcClient.GetAccountMeta(to)
	if err != nil {
		c.logger.Warn().Err(err).Str("to", to).Msg("fail to read the SOL outbound recipient, not filtering")
		return false
	}
	return meta.Exists && (meta.Executable || meta.Owner == solSysvarOwner)
}

// signMessage signs locally when the vault is the node's own key (single node
// mocknet) and otherwise with a TSS keysign pinned to the outbound's MAYAChain
// height. There is no unpinned fallback.
func (c *SOLClient) signMessage(message []byte, tx stypes.TxOutItem, vaultAddr string, height int64) ([]byte, error) {
	var sig []byte
	if c.localKey != nil && c.localAddress == vaultAddr {
		sig = ed25519.Sign(c.localKey, message)
	} else {
		signer, ok := c.tssKeyManager.(pinnedKeySigner)
		if !ok {
			c.countAbstain("tss_not_pinnable")
			return nil, errors.New("TSS key manager does not support keysign pinned to a MAYAChain height")
		}
		var err error
		sig, _, err = signer.RemoteSignAtHeight(message, common.SigningAlgoEd25519, tx.VaultPubKeyEddsa.String(), height, tss.NewTxOutSigningIntent(tx, height))
		if err != nil {
			return nil, err
		}
		// go-tss answers an empty (non-nil) signature to nodes outside the
		// keysign committee.
		if len(sig) == 0 {
			return nil, errNotSelectedForKeysign
		}
	}
	vaultKey, err := types.PublicKeyFromString(vaultAddr)
	if err != nil {
		return nil, err
	}
	if len(sig) != ed25519.SignatureSize || !ed25519.Verify(vaultKey.Bytes(), message, sig) {
		return nil, errors.New("signature verification failed")
	}
	return sig, nil
}

// checkRentReserve returns a non-empty reason when sending lamports (plus the
// fee) would leave the vault with a balance in (0, rent-exempt minimum) or
// below zero. The balance is read at "confirmed" so an outbound broadcast
// moments ago is already deducted.
func (c *SOLClient) checkRentReserve(vaultAddr string, lamports uint64) (string, error) {
	balance, err := c.rpcClient.GetBalance(vaultAddr, "confirmed", 0)
	if err != nil {
		return "", err
	}
	spend := new(big.Int).SetUint64(lamports)
	spend.Add(spend, new(big.Int).SetUint64(baseFeePerSigLamports))
	remaining := new(big.Int).Sub(balance, spend)
	switch {
	case remaining.Sign() < 0:
		return "insufficient_balance", nil
	case remaining.Sign() > 0 && remaining.Cmp(new(big.Int).SetUint64(rentExemptMinimumLamports)) < 0:
		return "rent_reserve", nil
	}
	return "", nil
}

// CreateTx builds a System transfer from the vault with the outbound memo
// (Memo v2), and returns it with the transferred lamports.
func (c *SOLClient) CreateTx(tx stypes.TxOutItem, recentBlockhash string) (types.Transaction, uint64, error) {
	if recentBlockhash == "" {
		return types.Transaction{}, 0, errors.New("recent blockhash is empty")
	}
	if tx.Memo != "" {
		memo, err := mem.ParseMemo(common.LatestVersion, tx.Memo)
		if err != nil {
			return types.Transaction{}, 0, fmt.Errorf("fail to parse memo(%s): %w", tx.Memo, err)
		}
		if memo.IsInbound() {
			return types.Transaction{}, 0, errors.New("inbound memo should not be used for outbound tx")
		}
	}
	if len(tx.Coins) != 1 {
		return types.Transaction{}, 0, fmt.Errorf("only support one coin per transaction, received: %d", len(tx.Coins))
	}

	vaultAddr, err := tx.VaultPubKeyEddsa.GetAddress(common.SOLChain)
	if err != nil {
		return types.Transaction{}, 0, fmt.Errorf("fail to get vault address: %w", err)
	}
	vaultPubKey, err := types.PublicKeyFromString(vaultAddr.String())
	if err != nil {
		return types.Transaction{}, 0, fmt.Errorf("fail to create vault public key: %w", err)
	}
	toPubkey, err := types.PublicKeyFromString(tx.ToAddress.String())
	if err != nil {
		return types.Transaction{}, 0, fmt.Errorf("fail to create to public key: %w", err)
	}
	if toPubkey == vaultPubKey {
		return types.Transaction{}, 0, errors.New("SOL outbound to its own vault")
	}

	lamports := convertToLamports(tx.Coins[0].Amount)
	if lamports.Sign() <= 0 || !lamports.IsUint64() {
		return types.Transaction{}, 0, fmt.Errorf("invalid lamport amount %s", lamports)
	}

	solTx := types.NewTransferTransaction(vaultPubKey, toPubkey, lamports.Uint64(), tx.Memo, recentBlockhash)
	unsigned, err := solTx.Serialize()
	if err != nil {
		return types.Transaction{}, 0, fmt.Errorf("fail to serialize tx: %w", err)
	}
	if len(unsigned) > types.MaxTransactionSize {
		return types.Transaction{}, 0, fmt.Errorf("SOL transaction of %d bytes exceeds %d", len(unsigned), types.MaxTransactionSize)
	}
	return solTx, lamports.Uint64(), nil
}

// convertToLamports converts a 1e8 amount to lamports (1e9).
func convertToLamports(amount cosmos.Uint) *big.Int {
	return new(big.Int).Mul(amount.BigInt(), big.NewInt(10))
}

// --------------------------------- signer cache ---------------------------------

// sigLookup is the on-chain state of a broadcast signature.
type sigLookup int

const (
	sigAmbiguous sigLookup = iota // unknown: retain the cache entry
	sigFound                      // landed and succeeded: never re-sign
	sigNotFound                   // definitively absent or failed: re-sign
)

// reconcileSignerCache returns skip=true when the outbound was already signed
// and must not be signed again. A cache entry is cleared, so the outbound is
// signed again, only when all of these hold (validation D3):
//   - the finalized block height is past the transaction's last valid block
//     height (plus a margin), so it can never be included any more;
//   - getSignatureStatuses (searching the history) and finalized getTransaction
//     both answer null, or the transaction landed and failed;
//   - the RPC still retains the history back to the transaction's anchor slot.
//
// Anything else (an RPC error, a pruned history, a missing anchor) is ambiguous
// and the entry is kept.
func (c *SOLClient) reconcileSignerCache(tx stypes.TxOutItem) (bool, error) {
	hash := tx.CacheHash()
	if !c.signerCacheManager.HasSigned(hash) {
		return false, nil
	}
	expiry, err := c.signerCacheManager.GetSignedExpiry(hash)
	if err != nil {
		return true, fmt.Errorf("fail to read signer cache expiry: %w", err)
	}
	if expiry == nil || *expiry == 0 {
		c.logger.Info().Interface("tx", tx).Msg("SOL outbound already signed and observed, skipping")
		return true, nil
	}
	finalized, err := c.rpcClient.GetBlockHeight()
	if err != nil {
		c.logger.Warn().Err(err).Msg("fail to get finalized block height, keeping signer cache entry")
		return true, nil
	}
	if finalized <= uint64(*expiry) {
		c.logger.Info().Uint64("finalized", finalized).Uint32("expiry", *expiry).Msg("SOL outbound signed and not expired yet, skipping")
		return true, nil
	}
	txID, err := c.signerCacheManager.GetTransactionHash(hash)
	if err != nil {
		return true, fmt.Errorf("fail to read signer cache transaction: %w", err)
	}
	if txID == "" {
		c.logger.Error().Interface("tx", tx).Msg("SOL signer cache entry without a transaction id, keeping it")
		return true, nil
	}
	switch c.lookupSignature(txID) {
	case sigNotFound:
		c.logger.Warn().Str("sig", txID).Interface("tx", tx).Msg("expired SOL signature never landed, signing again")
		if err := c.signerCacheManager.ClearSignedTransaction(hash, txID); err != nil {
			return true, fmt.Errorf("fail to clear signer cache: %w", err)
		}
		return false, nil
	case sigFound:
		c.logger.Info().Str("sig", txID).Msg("SOL signature landed, skipping")
	default:
		c.logger.Warn().Str("sig", txID).Msg("SOL signature state is ambiguous, keeping signer cache entry")
	}
	return true, nil
}

// lookupSignature decides whether an expired signature is on chain.
func (c *SOLClient) lookupSignature(sig string) sigLookup {
	status, err := c.rpcClient.GetSignatureStatus(sig)
	if err != nil {
		return sigAmbiguous
	}
	if status != nil {
		if status.Err == nil {
			return sigFound
		}
		// Landed but failed: the transfer never happened. Final only once the
		// failed transaction is finalized.
		if status.ConfirmationStatus == "finalized" {
			return sigNotFound
		}
		return sigAmbiguous
	}
	result, err := c.rpcClient.GetTransaction(sig)
	switch {
	case err == nil && result.Meta.Err == nil:
		return sigFound
	case err == nil:
		return sigNotFound
	case !errors.Is(err, rpc.ErrTransactionNotFound):
		return sigAmbiguous
	}
	// Both null. That is definitive only if the RPC still has the history the
	// transaction could have landed in.
	anchor, ok, err := c.loadAnchor(sig)
	if err != nil || !ok {
		return sigAmbiguous
	}
	floor, err := c.rpcClient.GetFirstAvailableBlock()
	if err != nil || floor > uint64(anchor.slot) {
		return sigAmbiguous
	}
	return sigNotFound
}

// storedAnchor is the leveldb value of a signature's blockhash anchor.
type storedAnchor struct {
	Slot        int64  `json:"slot"`
	BlockHeight uint64 `json:"block_height"`
	Blockhash   string `json:"blockhash"`
}

func (c *SOLClient) storeAnchor(sig string, a consensusAnchor) error {
	buf, err := json.Marshal(storedAnchor{Slot: a.slot, BlockHeight: a.blockHeight, Blockhash: a.hash})
	if err != nil {
		return err
	}
	return c.storage.GetInternalDb().Put([]byte(anchorKeyPrefix+sig), buf, nil)
}

func (c *SOLClient) loadAnchor(sig string) (consensusAnchor, bool, error) {
	buf, err := c.storage.GetInternalDb().Get([]byte(anchorKeyPrefix+sig), nil)
	if errors.Is(err, leveldb.ErrNotFound) {
		return consensusAnchor{}, false, nil
	}
	if err != nil {
		return consensusAnchor{}, false, err
	}
	var a storedAnchor
	if err := json.Unmarshal(buf, &a); err != nil {
		return consensusAnchor{}, false, err
	}
	return consensusAnchor{hash: a.Blockhash, slot: a.Slot, blockHeight: a.BlockHeight}, true, nil
}

// recordBroadcast marks the outbound as signed until the signature's last valid
// block height (plus a margin). Without a known anchor the entry never expires
// (safe: the outbound is never signed twice).
func (c *SOLClient) recordBroadcast(txOutItem stypes.TxOutItem, sig string) {
	var expiry uint32
	anchor, ok, err := c.loadAnchor(sig)
	switch {
	case err != nil || !ok:
		c.logger.Warn().Err(err).Str("sig", sig).Msg("no blockhash anchor for SOL signature, signer cache entry never expires")
	case anchor.lastValidBlockHeight()+signerCacheExpiryMarginBlocks > math.MaxUint32:
		c.logger.Warn().Str("sig", sig).Msg("SOL block height exceeds uint32, signer cache entry never expires")
	default:
		expiry = uint32(anchor.lastValidBlockHeight() + signerCacheExpiryMarginBlocks)
	}
	if err := c.signerCacheManager.SetSignedWithExpiry(txOutItem.CacheHash(), txOutItem.CacheVault(c.GetChain()), sig, expiry); err != nil {
		c.logger.Err(err).Interface("txOutItem", txOutItem).Msg("fail to mark tx out item as signed")
	}
}

// --------------------------------- consensus blockhash ---------------------------------

const (
	// solFinalizationMarginSeconds is the default anchor margin: the target time
	// steps back this far from the consensus MAYAChain keysign block time so the
	// chosen SOL slot is finalized on every node's RPC. The finalized tip's age
	// (now - blockTime) is ~2-3 s on mainnet (p99 ~2.3 s, Nov 2026); 7 s leaves
	// room for node spread and RPC lag. Every second of margin comes out of the
	// 150-block validity window (~30-32 s at ~200-214 ms slots) left for pickup,
	// keysign and broadcast. MimirKeySOLAnchorMarginSeconds overrides it at the
	// keysign height (anchorMarginAtHeight).
	//
	// The margin is part of the signed bytes (it picks the blockhash), so every
	// TSS party must use the same value. Once SOL is active, NEVER change this
	// default in a plain release: nodes on the old and new binaries would derive
	// different blockhashes and every SOL keysign would fail. Pin the current
	// value with the mimir first, upgrade the fleet, then change the default.
	solFinalizationMarginSeconds = int64(7)

	// solAnchorMarginMinSeconds floors the mimir override: below the fleet's
	// finalization lag nodes cannot bracket the target and abstain.
	solAnchorMarginMinSeconds = int64(4)

	// solAnchorMarginMaxSeconds caps the mimir override: a larger margin leaves
	// too little of the 150-block window for keysign and broadcast.
	solAnchorMarginMaxSeconds = int64(30)

	// solConsensusInitialLookbackSlots is the first getBlocks lookback below the
	// finalized tip; the search gallops wider until the target is bracketed.
	solConsensusInitialLookbackSlots = int64(400)

	// solConsensusMaxLookbackSlots caps the galloping expansion.
	solConsensusMaxLookbackSlots = int64(6400)

	// solConsensusMaxProbes bounds the getBlockTime probes per derivation.
	solConsensusMaxProbes = 32

	// solConsensusCacheWindow bounds the anchor memo by keysign heights.
	solConsensusCacheWindow = int64(128)

	// solMaxProcessingAgeBlocks mirrors Solana's MAX_PROCESSING_AGE in BLOCKS.
	solMaxProcessingAgeBlocks = 150
)

var (
	// errTooManyProbes caps the getBlockTime fan-out inside consensusBlockHash.
	errTooManyProbes = errors.New("consensus blockhash search exceeded probe budget")

	// errAnchorExpired reports a keysign height whose anchor is provably more
	// than MAX_PROCESSING_AGE finalized blocks old.
	errAnchorExpired = errors.New("SOL consensus anchor is past MAX_PROCESSING_AGE")

	// errAnchorMarginUnavailable reports that the anchor margin mimir could not
	// be read at the keysign height; the outbound is kept for retry.
	errAnchorMarginUnavailable = errors.New("SOL anchor margin mimir unavailable at keysign height")
)

// anchorMarginAtHeight returns the anchor margin in seconds from
// MimirKeySOLAnchorMarginSeconds read at the keysign height, so every party
// derives the same target whatever its latest state. A read error is returned
// (never a guessed margin): the caller keeps the outbound and retries.
func (c *SOLClient) anchorMarginAtHeight(height int64) (int64, error) {
	v, err := c.bridge.GetMimirAtHeight(constants.MimirKeySOLAnchorMarginSeconds, height)
	if err != nil {
		return 0, fmt.Errorf("%w: %s at height %d: %w", errAnchorMarginUnavailable, constants.MimirKeySOLAnchorMarginSeconds, height, err)
	}
	return clampAnchorMargin(v), nil
}

// clampAnchorMargin maps a raw mimir value to the margin used: unset (-1) or
// <= 0 is the compiled default (never the floor), the rest is clamped to
// [solAnchorMarginMinSeconds, solAnchorMarginMaxSeconds].
func clampAnchorMargin(v int64) int64 {
	switch {
	case v <= 0:
		return solFinalizationMarginSeconds
	case v < solAnchorMarginMinSeconds:
		return solAnchorMarginMinSeconds
	case v > solAnchorMarginMaxSeconds:
		return solAnchorMarginMaxSeconds
	default:
		return v
	}
}

// cachedConsensusBlockHash is consensusBlockHash memoized by keysign height.
func (c *SOLClient) cachedConsensusBlockHash(height int64) (consensusAnchor, error) {
	if e, ok := c.lookupConsensusBlockHash(height); ok {
		return e, nil
	}
	v, err, _ := c.consensusHashGroup.Do(strconv.FormatInt(height, 10), func() (interface{}, error) {
		if e, ok := c.lookupConsensusBlockHash(height); ok {
			return e, nil
		}
		e, err := c.consensusBlockHash(height)
		if err != nil {
			return nil, err
		}
		if e.hash != "" {
			c.storeConsensusBlockHash(height, e)
		}
		return e, nil
	})
	if err != nil {
		return consensusAnchor{}, err
	}
	e, ok := v.(consensusAnchor)
	if !ok {
		return consensusAnchor{}, fmt.Errorf("unexpected consensus blockhash cache value %T", v)
	}
	return e, nil
}

func (c *SOLClient) lookupConsensusBlockHash(height int64) (consensusAnchor, bool) {
	c.consensusHashMu.Lock()
	defer c.consensusHashMu.Unlock()
	e, ok := c.consensusHashes[height]
	return e, ok
}

func (c *SOLClient) storeConsensusBlockHash(height int64, e consensusAnchor) {
	c.consensusHashMu.Lock()
	defer c.consensusHashMu.Unlock()
	if c.consensusHashes == nil {
		c.consensusHashes = make(map[int64]consensusAnchor)
	}
	c.consensusHashes[height] = e
	if height > c.consensusHashNewest {
		c.consensusHashNewest = height
	}
	floor := c.consensusHashNewest - solConsensusCacheWindow
	for h := range c.consensusHashes {
		if h < floor {
			delete(c.consensusHashes, h)
		}
	}
}

const maxResignDeadHashes = 512

func (c *SOLClient) markResignDead(blockhash string) {
	c.resignDeadMu.Lock()
	defer c.resignDeadMu.Unlock()
	if c.resignDeadHash == nil {
		c.resignDeadHash = make(map[string]struct{})
	}
	if len(c.resignDeadHash) >= maxResignDeadHashes {
		for k := range c.resignDeadHash {
			delete(c.resignDeadHash, k)
			break
		}
	}
	c.resignDeadHash[blockhash] = struct{}{}
}

func (c *SOLClient) isResignDeadHash(blockhash string) bool {
	c.resignDeadMu.Lock()
	defer c.resignDeadMu.Unlock()
	_, dead := c.resignDeadHash[blockhash]
	return dead
}

// consensusBlockHash derives the SOL blockhash every signer embeds from the
// CONSENSUS MAYAChain keysign height, so all TSS parties sign identical bytes.
//
//   - t = GetBlockTimestamp(height) is consensus data; target = t - margin,
//     margin = SOLAnchorMarginSeconds mimir at the same height (clamped).
//   - S* = the greatest FINALIZED slot with blockTime <= target is a global
//     property of the finalized chain.
//   - A hash is returned only when the node's finalized window brackets target
//     (oldest listed blockTime <= target < newest listed blockTime); otherwise
//     ("", nil) and SignTx retries.
//   - errAnchorExpired only when the finalized listing proves more than
//     solMaxProcessingAgeBlocks blocks were produced after S*.
func (c *SOLClient) consensusBlockHash(height int64) (consensusAnchor, error) {
	// The margin is a pure function of the keysign height (mimir at a committed
	// height never changes), so the per-height memo stays valid across a
	// governance change.
	margin, err := c.anchorMarginAtHeight(height)
	if err != nil {
		return consensusAnchor{}, err
	}
	t, err := c.bridge.GetBlockTimestamp(height)
	if err != nil {
		return consensusAnchor{}, fmt.Errorf("fail to get consensus block timestamp: %w", err)
	}
	target := t.Unix() - margin

	tip, err := c.rpcClient.GetSlot()
	if err != nil {
		return consensusAnchor{}, fmt.Errorf("fail to get finalized slot: %w", err)
	}

	times := make(map[uint64]int64)
	probes := 0
	blockTimeAt := func(slot uint64) (int64, bool, error) {
		if v, hit := times[slot]; hit {
			return v, true, nil
		}
		if probes >= solConsensusMaxProbes {
			return 0, false, errTooManyProbes
		}
		probes++
		p, err := c.rpcClient.GetBlockTime(slot)
		if err != nil {
			return 0, false, err
		}
		if p == nil {
			return 0, false, nil
		}
		times[slot] = *p
		return *p, true, nil
	}

	lookback := solConsensusInitialLookbackSlots
	var (
		historyFloor     uint64
		haveHistoryFloor bool
	)
	for {
		startI := int64(tip) - lookback
		if startI < 0 {
			startI = 0
		}
		slots, err := c.rpcClient.GetBlockHeights(uint64(startI), tip)
		if err != nil {
			return consensusAnchor{}, fmt.Errorf("fail to get finalized slot range: %w", err)
		}
		if len(slots) == 0 {
			if lookback >= solConsensusMaxLookbackSlots {
				return consensusAnchor{}, nil
			}
			lookback *= 2
			continue
		}

		// Upper witness: the newest finalized slot must be strictly past target.
		newest := slots[len(slots)-1]
		newestTime, ok, err := blockTimeAt(newest)
		if err != nil {
			return consensusAnchor{}, err
		}
		if !ok || newestTime <= target {
			return consensusAnchor{}, nil
		}

		// Lower witness: the window must reach back to <= target.
		oldest := slots[0]
		oldestTime, ok, err := blockTimeAt(oldest)
		if err != nil {
			return consensusAnchor{}, err
		}
		if !ok || oldestTime > target {
			if !haveHistoryFloor {
				floor, floorErr := c.rpcClient.GetFirstAvailableBlock()
				if floorErr != nil {
					c.logger.Debug().Err(floorErr).Msg("fail to get SOL first available block, continuing bounded search")
					floor = 0
				}
				historyFloor, haveHistoryFloor = floor, true
			}
			atHistoryFloor := uint64(startI) <= historyFloor
			if atHistoryFloor || lookback >= solConsensusMaxLookbackSlots {
				// Every listed block postdates S* (oldestTime > target), so more
				// than MAX_PROCESSING_AGE of them prove the anchor expired.
				if ok && len(slots) > solMaxProcessingAgeBlocks {
					return consensusAnchor{}, fmt.Errorf("%w: keysign height %d anchors below the %d finalized blocks at or under slot tip %d", errAnchorExpired, height, len(slots), tip)
				}
				return consensusAnchor{}, nil
			}
			lookback *= 2
			continue
		}

		// target is bracketed: binary-search the rightmost slot <= target.
		lo, hi := 0, len(slots)-1
		best := slots[0]
		for lo <= hi {
			mid := int(uint(lo+hi) >> 1)
			bt, btOK, btErr := blockTimeAt(slots[mid])
			if btErr != nil {
				return consensusAnchor{}, btErr
			}
			if !btOK {
				return consensusAnchor{}, fmt.Errorf("no block time for finalized slot %d", slots[mid])
			}
			if bt <= target {
				best = slots[mid]
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		}

		block, err := c.rpcClient.GetBlockAnchor(best)
		if err != nil {
			return consensusAnchor{}, fmt.Errorf("fail to fetch consensus blockhash for slot %d: %w", best, err)
		}
		if best > math.MaxInt64 {
			return consensusAnchor{}, fmt.Errorf("slot %d out of range", best)
		}
		return consensusAnchor{hash: block.Blockhash, slot: int64(best), blockHeight: block.BlockHeight}, nil
	}
}

// --------------------------------- broadcast ---------------------------------

// BroadcastTx broadcasts the signed transaction and returns its signature.
func (c *SOLClient) BroadcastTx(txOutItem stypes.TxOutItem, rawTx []byte) (string, error) {
	knownSig, haveSig := txSigFromRawTx(rawTx)
	txSig, err := c.rpcClient.BroadcastTx(base64.StdEncoding.EncodeToString(rawTx))
	if err != nil {
		c.logger.Err(err).Str("memo", txOutItem.Memo).Msg("broadcast error, checking if tx landed on chain")
		time.Sleep(broadcastLookupDelay)

		// The RPC may have failed after accepting the transaction.
		if haveSig {
			if result, lookupErr := c.rpcClient.GetTransactionConfirmed(knownSig); lookupErr == nil && result.Meta.Err == nil {
				c.logger.Warn().Str("memo", txOutItem.Memo).Str("txid", knownSig).Msg("tx found on chain despite broadcast error")
				c.recordBroadcast(txOutItem, knownSig)
				return knownSig, nil
			}
		}
		// A lagging backend can reject a still-valid hash. Drop the signed bytes
		// only when a caught-up processing bank confirms the hash expired.
		if isBlockhashNotFound(err) {
			blockhash, expiryErr := c.confirmedExpiredBlockhash(txOutItem, rawTx)
			switch {
			case expiryErr != nil:
				c.logger.Warn().Err(expiryErr).Str("memo", txOutItem.Memo).Msg("cannot confirm SOL blockhash expiry; retaining signed tx for retry")
			case blockhash != "":
				c.logger.Warn().Err(err).Str("memo", txOutItem.Memo).Msg("SOL blockhash expiry confirmed; dropping signed tx for reschedule")
				c.markResignDead(blockhash)
				return "", fmt.Errorf("%w: %v", sharedtypes.ErrTxExpired, err)
			}
		}
		return "", fmt.Errorf("failed to broadcast tx: %w", err)
	}
	if haveSig && txSig != knownSig {
		c.logger.Warn().Str("rpc_sig", txSig).Str("sig", knownSig).Msg("RPC returned a different signature than the signed bytes")
		txSig = knownSig
	}
	c.logger.Info().Str("memo", txOutItem.Memo).Str("txid", txSig).Msg("broadcast tx")
	c.recordBroadcast(txOutItem, txSig)
	return txSig, nil
}

// confirmedExpiredBlockhash returns the signed transaction's blockhash only
// when its expiry is confirmed at a processing bank at or past its anchor.
func (c *SOLClient) confirmedExpiredBlockhash(txOutItem stypes.TxOutItem, rawTx []byte) (string, error) {
	blockhash, ok := txBlockhashFromRawTx(rawTx)
	if !ok || txOutItem.Height <= 0 {
		return "", errors.New("signed SOL transaction is missing its blockhash or signing height")
	}
	anchor, err := c.cachedConsensusBlockHash(txOutItem.Height)
	if err != nil {
		return "", fmt.Errorf("fail to derive signed SOL blockhash anchor: %w", err)
	}
	if anchor.hash != blockhash || anchor.slot <= 0 {
		return "", errors.New("signed SOL blockhash does not match its consensus anchor")
	}
	valid, err := c.rpcClient.IsBlockhashValid(blockhash, "processed", uint64(anchor.slot))
	if err != nil {
		return "", err
	}
	if valid {
		return "", nil
	}
	return blockhash, nil
}

func isBlockhashNotFound(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "blockhash not found")
}

// txBlockhashFromRawTx reads the blockhash of a single-signature legacy
// transaction built by bifrost. Truncated or unsupported encodings are rejected.
func txBlockhashFromRawTx(rawTx []byte) (string, bool) {
	const messageOffset = 1 + ed25519.SignatureSize
	const accountsOffset = messageOffset + 3 // legacy message header
	if len(rawTx) <= accountsOffset || rawTx[0] != 1 || rawTx[messageOffset] != 1 {
		return "", false
	}
	accountCount, prefixLen := binary.Uvarint(rawTx[accountsOffset:])
	if prefixLen <= 0 || prefixLen > 3 || accountCount == 0 || accountCount > 256 {
		return "", false
	}
	const hashSize = 32
	hashOffset := accountsOffset + prefixLen + int(accountCount)*ed25519.PublicKeySize
	if hashOffset+hashSize >= len(rawTx) {
		return "", false
	}
	return base58.Encode(rawTx[hashOffset : hashOffset+hashSize]), true
}

// txSigFromRawTx extracts the base58 signature of a single-signature
// transaction: [0x01][64-byte signature][message...].
func txSigFromRawTx(rawTx []byte) (string, bool) {
	const sigOffset = 1
	const sigLen = 64
	if len(rawTx) < sigOffset+sigLen || rawTx[0] != 1 {
		return "", false
	}
	return base58.Encode(rawTx[sigOffset : sigOffset+sigLen]), true
}

// --------------------------------- observe ---------------------------------

// OnObservedTxIn marks an observed outbound as signed, permanently.
func (c *SOLClient) OnObservedTxIn(txIn stypes.TxInItem, _ int64) {
	m, err := mem.ParseMemo(common.LatestVersion, txIn.Memo)
	if err != nil {
		c.logger.Debug().Err(err).Str("memo", txIn.Memo).Msg("fail to parse memo")
		return
	}
	if !m.IsOutbound() || m.GetTxID().IsEmpty() {
		return
	}
	// expiry 0: never reconciled, the outbound is final.
	if err := c.signerCacheManager.SetSignedWithExpiry(txIn.CacheHash(c.GetChain(), m.GetTxID().String()), txIn.CacheVault(c.GetChain()), txIn.Tx, 0); err != nil {
		c.logger.Err(err).Msg("fail to update signer cache")
	}
}

// GetConfirmationCount returns 0: everything is observed at "finalized".
func (c *SOLClient) GetConfirmationCount(_ stypes.TxIn) int64 {
	return 0
}

// ConfirmationCountReady returns true: everything is observed at "finalized".
func (c *SOLClient) ConfirmationCountReady(_ stypes.TxIn) bool {
	return true
}
