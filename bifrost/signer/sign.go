package signer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/blang/semver"
	"github.com/cenkalti/backoff"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/app"
	tssp "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/tss"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/observer"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signing"
	chainclienttypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/types"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain"
	ttypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

const signFlowTag = "[SIGNFLOW]"

// signAndBroadcastTimeout bounds a single sign and broadcast of a tx out item
var signAndBroadcastTimeout = 5 * time.Minute

// Signer will pull the tx out from thorchain and then forward it to chain
type Signer struct {
	logger                zerolog.Logger
	cfg                   config.BifrostSignerConfiguration
	wg                    *sync.WaitGroup
	mayachainBridge       mayaclient.MayachainBridge
	stopChan              chan struct{}
	blockScanner          *blockscanner.BlockScanner
	thorchainBlockScanner *ThorchainBlockScan
	chains                map[common.Chain]chainclients.ChainClient
	storage               SignerStorage
	m                     *metrics.Metrics
	errCounter            *prometheus.CounterVec
	tssKeygen             *tss.KeyGen
	pubkeyMgr             pubkeymanager.PubKeyValidator
	constantsProvider     *ConstantsProvider
	localPubKeyECDSA      common.PubKey
	localPubKeyEDDSA      common.PubKey
	tssKeysignMetricMgr   *metrics.TssKeysignMetricMgr
	observer              *observer.Observer
	pipeline              *pipeline
}

// NewSigner create a new instance of signer
func NewSigner(cfg config.BifrostSignerConfiguration,
	mayachainBridge mayaclient.MayachainBridge,
	thorKeys *mayaclient.Keys,
	pubkeyMgr pubkeymanager.PubKeyValidator,
	tssServer *tssp.TssServer,
	chains map[common.Chain]chainclients.ChainClient,
	m *metrics.Metrics,
	tssKeysignMetricMgr *metrics.TssKeysignMetricMgr,
	obs *observer.Observer,
) (*Signer, error) {
	storage, err := NewSignerStore(cfg.SignerDbPath, cfg.LevelDB, mayachainBridge.GetConfig().SignerPasswd)
	if err != nil {
		return nil, fmt.Errorf("fail to create thorchain scan storage: %w", err)
	}
	if tssKeysignMetricMgr == nil {
		return nil, fmt.Errorf("fail to create signer , tss keysign metric manager is nil")
	}
	var na *ttypes.NodeAccount
	for i := 0; i < 300; i++ { // wait for 5 min before timing out
		na, err = mayachainBridge.GetNodeAccount(thorKeys.GetSignerInfo().GetAddress().String())
		if err != nil {
			return nil, fmt.Errorf("fail to get node account from thorchain,err:%w", err)
		}

		if !na.PubKeySet.Secp256k1.IsEmpty() {
			break
		}
		time.Sleep(constants.MayachainBlockTime)
		log.Info().Msg("Waiting for node account to be registered...")
	}
	for _, item := range na.GetSignerMembership() {
		pubkeyMgr.AddPubKey(item, common.EmptyPubKey, true)
	}
	if na.PubKeySet.Secp256k1.IsEmpty() {
		return nil, fmt.Errorf("unable to find pubkey for this node account. exiting... ")
	}

	pubkeyMgr.AddNodePubKey(na.PubKeySet.Secp256k1, common.SigningAlgoSecp256k1)

	if !na.PubKeySet.Ed25519.IsEmpty() {
		pubkeyMgr.AddNodePubKey(na.PubKeySet.Ed25519, common.SigningAlgoEd25519)
	}

	cfg.BlockScanner.ChainID = common.BASEChain // hard code to basechain

	// Create pubkey manager and add our private key (Yggdrasil pubkey)
	thorchainBlockScanner, err := NewThorchainBlockScan(cfg.BlockScanner, storage, mayachainBridge, m, pubkeyMgr)
	if err != nil {
		return nil, fmt.Errorf("fail to create thorchain block scan: %w", err)
	}

	blockScanner, err := blockscanner.NewBlockScanner(cfg.BlockScanner, storage, m, mayachainBridge, thorchainBlockScanner)
	if err != nil {
		return nil, fmt.Errorf("fail to create block scanner: %w", err)
	}

	kg, err := tss.NewTssKeyGen(thorKeys, tssServer, mayachainBridge)
	if err != nil {
		return nil, fmt.Errorf("fail to create Tss Key gen,err:%w", err)
	}
	constantProvider := NewConstantsProvider(mayachainBridge)
	return &Signer{
		logger:                log.With().Str("module", "signer").Logger(),
		cfg:                   cfg,
		wg:                    &sync.WaitGroup{},
		stopChan:              make(chan struct{}),
		blockScanner:          blockScanner,
		thorchainBlockScanner: thorchainBlockScanner,
		chains:                chains,
		m:                     m,
		storage:               storage,
		errCounter:            m.GetCounterVec(metrics.SignerError),
		pubkeyMgr:             pubkeyMgr,
		mayachainBridge:       mayachainBridge,
		tssKeygen:             kg,
		constantsProvider:     constantProvider,
		localPubKeyECDSA:      na.PubKeySet.Secp256k1,
		localPubKeyEDDSA:      na.PubKeySet.Ed25519,
		tssKeysignMetricMgr:   tssKeysignMetricMgr,
		observer:              obs,
	}, nil
}

func (s *Signer) getChain(chainID common.Chain) (chainclients.ChainClient, error) {
	chain, ok := s.chains[chainID]
	if !ok {
		s.logger.Debug().Str("chain", chainID.String()).Msg("is not supported yet")
		return nil, errors.New("not supported")
	}
	return chain, nil
}

// Start signer process
func (s *Signer) Start() error {
	s.wg.Add(1)
	go s.processTxnOut(s.thorchainBlockScanner.GetTxOutMessages(), 1)

	s.wg.Add(1)
	go s.processKeygen(s.thorchainBlockScanner.GetKeygenMessages())

	s.wg.Add(1)
	go s.signTransactions()

	s.blockScanner.Start(nil, nil)
	return nil
}

func (s *Signer) shouldSign(tx types.TxOutItem) bool {
	return s.pubkeyMgr.HasPubKey(tx.VaultPubKey) || s.pubkeyMgr.HasPubKey(tx.VaultPubKeyEddsa)
}

// signTransactions - looks for work to do by getting a list of all unsigned
// transactions stored in the storage
func (s *Signer) signTransactions() {
	s.logger.Info().Msg("start to sign transactions")
	defer s.logger.Info().Msg("stop to sign transactions")
	defer s.wg.Done()
	for {
		select {
		case <-s.stopChan:
			return
		default:
			// When BASEChain is catching up , bifrost might get stale data from mayanode , thus it shall pause signing
			catchingUp, err := s.mayachainBridge.IsCatchingUp()
			if err != nil {
				s.logger.Error().Err(err).Msg("fail to get mayachain sync status")
				time.Sleep(constants.MayachainBlockTime)
				break // this will break select
			}
			if !catchingUp {
				s.processTransactions()
			}
			time.Sleep(1 * time.Second)
		}
	}
}

// runWithContext runs fn and returns when it finishes or ctx is done. The
// returned wait function blocks until fn has returned and yields its results,
// so a caller that gave up on ctx can still wait for the attempt to finish and
// act on its outcome.
func runWithContext(ctx context.Context, fn func() ([]byte, *types.TxInItem, error)) ([]byte, *types.TxInItem, func() ([]byte, *types.TxInItem, error), error) {
	done := make(chan struct{})
	var checkpoint []byte
	var txIn *types.TxInItem
	var fnErr error
	go func() {
		defer close(done)
		checkpoint, txIn, fnErr = fn()
	}()
	wait := func() ([]byte, *types.TxInItem, error) {
		<-done
		return checkpoint, txIn, fnErr
	}
	select {
	case <-ctx.Done():
		return nil, nil, wait, ctx.Err()
	case <-done:
		return checkpoint, txIn, wait, fnErr
	}
}

func (s *Signer) processTransactions() {
	signerConcurrency, err := s.mayachainBridge.GetMimir(constants.SignerConcurrency.String())
	if err != nil {
		s.logger.Error().Err(err).Msg("fail to get signer concurrency mimir")
		return
	}

	// default to 10 if unset
	if signerConcurrency <= 0 {
		signerConcurrency = 10
	}

	// if previously set to different concurrency, drain existing signings
	if s.pipeline != nil && s.pipeline.concurrency != signerConcurrency {
		s.pipeline.Wait()
		s.pipeline = nil
	}

	// if not set, or set to different concurrency, create new pipeline
	if s.pipeline == nil {
		s.pipeline, err = newPipeline(signerConcurrency)
		if err != nil {
			s.logger.Error().Err(err).Msg("fail to create new pipeline")
			return
		}
	}

	// process transactions
	s.pipeline.SpawnSignings(s, s.mayachainBridge)
}

// processTxnOut processes outbound TxOuts and save them to storage
func (s *Signer) processTxnOut(ch <-chan types.TxOut, idx int) {
	s.logger.Info().Int("idx", idx).Msg("start to process tx out")
	defer s.logger.Info().Int("idx", idx).Msg("stop to process tx out")
	defer s.wg.Done()
	for {
		select {
		case <-s.stopChan:
			return
		case txOut, more := <-ch:
			if !more {
				return
			}
			s.logger.Info().Msgf("Received a TxOut Array of %v from the Thorchain", txOut)
			items := make([]TxOutStoreItem, 0, len(txOut.TxArray))

			for i, tx := range txOut.TxArray {
				items = append(items, NewTxOutStoreItem(txOut.Height, tx.TxOutItem(txOut.Height), int64(i)))
			}
			if err := s.storage.Batch(items); err != nil {
				s.logger.Error().Err(err).Msg("fail to save tx out items to storage")
			}
		}
	}
}

func (s *Signer) processKeygen(ch <-chan ttypes.KeygenBlock) {
	s.logger.Info().Msg("start to process keygen")
	defer s.logger.Info().Msg("stop to process keygen")
	defer s.wg.Done()
	for {
		select {
		case <-s.stopChan:
			return
		case keygenBlock, more := <-ch:
			if !more {
				return
			}
			s.logger.Info().Interface("keygenBlock", keygenBlock).Msg("received a keygen block from mayachain")
			s.processKeygenBlock(keygenBlock)
		}
	}
}

func (s *Signer) scheduleKeygenRetry(keygenBlock ttypes.KeygenBlock) bool {
	churnRetryInterval, err := s.mayachainBridge.GetMimir(constants.ChurnRetryInterval.String())
	if err != nil {
		s.logger.Error().Err(err).Msg("fail to get churn retry mimir")
		return false
	}
	if churnRetryInterval <= 0 {
		churnRetryInterval = constants.NewConstantValue010().GetInt64Value(constants.ChurnRetryInterval)
	}
	keygenRetryInterval, err := s.mayachainBridge.GetMimir(constants.KeygenRetryInterval.String())
	if err != nil {
		s.logger.Error().Err(err).Msg("fail to get keygen retries mimir")
		return false
	}
	if keygenRetryInterval <= 0 {
		return false
	}

	// sanity check the retry interval is at least 1.5x the timeout
	retryIntervalDuration := time.Duration(keygenRetryInterval) * constants.MayachainBlockTime
	if retryIntervalDuration <= s.cfg.KeygenTimeout*3/2 {
		s.logger.Error().
			Stringer("retryInterval", retryIntervalDuration).
			Stringer("keygenTimeout", s.cfg.KeygenTimeout).
			Msg("retry interval too short")
		return false
	}

	height, err := s.mayachainBridge.GetBlockHeight()
	if err != nil {
		s.logger.Error().Err(err).Msg("fail to get last chain height")
		return false
	}

	// target retry height is the next keygen retry interval over the keygen block height
	targetRetryHeight := (keygenRetryInterval - ((height - keygenBlock.Height) % keygenRetryInterval)) + height

	// skip trying close to churn retry
	if targetRetryHeight > keygenBlock.Height+churnRetryInterval-keygenRetryInterval {
		return false
	}

	go func() {
		// every block, try to start processing again
		for {
			time.Sleep(constants.MayachainBlockTime)
			height, err := s.mayachainBridge.GetBlockHeight()
			if err != nil {
				s.logger.Error().Err(err).Msg("fail to get last chain height")
			}
			if height >= targetRetryHeight {
				s.logger.Info().
					Interface("keygenBlock", keygenBlock).
					Int64("currentHeight", height).
					Msg("retrying keygen")
				s.processKeygenBlock(keygenBlock)
				return
			}
		}
	}()

	s.logger.Info().
		Interface("keygenBlock", keygenBlock).
		Int64("retryHeight", targetRetryHeight).
		Msg("scheduled keygen retry")

	return true
}

func (s *Signer) processKeygenBlock(keygenBlock ttypes.KeygenBlock) {
	s.logger.Info().Interface("keygenBlock", keygenBlock).Msg("processing keygen block")

	// NOTE: in practice there is only one keygen in the keygen block
	for _, keygenReq := range keygenBlock.Keygens {
		var err error
		keygenStart := time.Now()
		pubKey, blame, err := s.tssKeygen.GenerateNewKey(keygenBlock.Height, keygenReq.GetMembers())
		if len(blame) > 0 {
			for _, b := range blame {
				s.logger.Error().
					Str("reason", b.FailReason).
					Interface("nodes", b.BlameNodes).
					Msg("keygen blame")
			}
		}
		keygenTime := time.Since(keygenStart).Milliseconds()

		if err != nil {
			s.errCounter.WithLabelValues("fail_to_keygen_pubkey", "").Inc()
			s.logger.Error().Err(err).Msg("fail to generate new pubkey")
		}

		// re-enqueue the keygen block to retry if we failed to generate a key
		if pubKey.Secp256k1.IsEmpty() || pubKey.Ed25519.IsEmpty() {
			if s.scheduleKeygenRetry(keygenBlock) {
				return
			}
			s.logger.Error().Interface("keygenBlock", keygenBlock).Msg("done with keygen retries")
		}

		if err := s.sendKeygenToMayachain(keygenBlock.Height, pubKey.Secp256k1, blame, keygenReq.GetMembers(), keygenReq.Type, keygenTime, pubKey.Ed25519); err != nil {
			s.errCounter.WithLabelValues("fail_to_broadcast_keygen", "").Inc()
			s.logger.Error().Err(err).Msg("fail to broadcast keygen")
		}

		// monitor the new pubkey and any new members
		// Add as grouped entry with both secp256k1 and ed25519 pubkeys
		if !pubKey.Secp256k1.IsEmpty() {
			s.pubkeyMgr.AddPubKey(pubKey.Secp256k1, pubKey.Ed25519, true)
		}
		for _, pk := range keygenReq.GetMembers() {
			s.pubkeyMgr.AddPubKey(pk, common.EmptyPubKey, false)
		}
	}
}

// keygenActivationBackOff paces the MAYAChain version lookups that decide which
// chains a keygen vote includes. A vote cannot be corrected once sent, so a
// failed lookup is retried rather than read as "not activated". The window
// matches the default TSS keygen timeout: 60 MAYAChain blocks, far inside
// ChurnRetryInterval (720 blocks), after which the network retries the churn
// with a new keygen anyway. A MAYANode that stays unreachable that long would
// not accept the vote's broadcast either.
var keygenActivationBackOff = func() backoff.BackOff {
	bf := backoff.NewExponentialBackOff()
	bf.InitialInterval = time.Second
	bf.MaxInterval = constants.MayachainBlockTime
	bf.MaxElapsedTime = 5 * time.Minute
	return bf
}

// keygenChains returns the chains this node votes to include in a new vault:
// MAYAChain and every configured chain that is not retiring and that the
// network has activated. It retries failed version lookups and returns an
// error if the activation of a chain is still unknown after the retry window.
func (s *Signer) keygenChains() (common.Chains, error) {
	var chains common.Chains
	err := backoff.Retry(func() error {
		select {
		case <-s.stopChan:
			return backoff.Permanent(errors.New("signer stopped"))
		default:
		}
		chains = common.Chains{common.BASEChain}
		for name, chain := range s.chains {
			if chain.GetConfig().OptToRetire {
				continue
			}
			// a chain the network has not activated must never enter a vault
			activated, err := mayaclient.IsChainActivated(s.mayachainBridge, name)
			if err != nil {
				s.logger.Warn().Err(err).Stringer("chain", name).Msg("fail to check chain activation for keygen, retrying")
				return err
			}
			if !activated {
				s.logger.Warn().Stringer("chain", name).Msg("chain not activated, excluded from keygen")
				continue
			}
			chains = append(chains, name)
		}
		return nil
	}, keygenActivationBackOff())
	if err != nil {
		return nil, fmt.Errorf("fail to check chain activation, keygen vote not sent: %w", err)
	}
	return chains, nil
}

func (s *Signer) sendKeygenToMayachain(height int64, poolPk common.PubKey, blame []ttypes.Blame, input common.PubKeys, keygenType ttypes.KeygenType, keygenTime int64, poolPubKeyEddsa common.PubKey) error {
	// collect supported chains in the configuration
	chains, err := s.keygenChains()
	if err != nil {
		return err
	}

	// make a best effort to add encrypted keyshares to the message
	var (
		keyshares      []byte
		keysharesEddsa []byte
	)
	version, err := s.mayachainBridge.GetMayachainVersion()
	if s.cfg.BackupKeyshares && err == nil {
		// TODO: Remove if/else condition after v1.124.0
		if version.LT(semver.MustParse("1.124.0")) {
			keyshares, err = tss.EncryptKeyshares(
				filepath.Join(app.DefaultNodeHome(), fmt.Sprintf("localstate-%s.json", poolPk)),
				os.Getenv("SIGNER_SEED_PHRASE"),
			)
			if err != nil {
				s.logger.Error().Err(err).Msg("fail to encrypt keyshares")
			}
		} else {
			if !poolPk.IsEmpty() {
				keyshares, err = tss.EncryptKeyshares(
					filepath.Join(app.DefaultNodeHome(), fmt.Sprintf("localstate-%s.json", poolPk)),
					os.Getenv("SIGNER_SEED_PHRASE"),
				)
				if err != nil {
					s.logger.Error().Err(err).Msg("fail to encrypt secp256k1 keyshares")
				}
			}
			if !poolPubKeyEddsa.IsEmpty() {
				keysharesEddsa, err = tss.EncryptKeyshares(
					filepath.Join(app.DefaultNodeHome(), fmt.Sprintf("localstate-%s.json", poolPubKeyEddsa)),
					os.Getenv("SIGNER_SEED_PHRASE"),
				)
				if err != nil {
					s.logger.Error().Err(err).Msg("fail to encrypt eddsa keyshares")
				}
			}
		}
	}
	keygenMsg, err := s.mayachainBridge.GetKeygenStdTx(poolPk, keyshares, blame, input, keygenType, chains, height, keygenTime, poolPubKeyEddsa, keysharesEddsa)
	if err != nil {
		return fmt.Errorf("fail to get keygen id: %w", err)
	}
	strHeight := strconv.FormatInt(height, 10)

	bf := backoff.NewExponentialBackOff()
	// TODO: verify if we should increase this
	bf.MaxElapsedTime = time.Minute
	return backoff.Retry(func() error {
		txID, err := s.mayachainBridge.Broadcast(keygenMsg)
		if err != nil {
			s.logger.Warn().Err(err).Msg("fail to send keygen tx to mayachain")
			s.errCounter.WithLabelValues("fail_to_send_to_mayachain", strHeight).Inc()
			return fmt.Errorf("fail to send the tx to mayachain: %w", err)
		}
		s.logger.Info().Stringer("txid", txID).Int64("block", height).Msg("sent keygen tx to mayachain")
		return nil
	}, bf)
}

// signAndBroadcast will sign the tx and broadcast it to the corresponding chain. On
// SignTx error for the chain client, if we receive checkpoint bytes we also return them
// with the error so they can be set on the TxOutStoreItem and re-used on a subsequent
// retry to avoid double spend. The second returned value is an optional observation
// that should be submitted to THORChain.
func (s *Signer) signAndBroadcast(item TxOutStoreItem) ([]byte, *types.TxInItem, error) {
	height := item.Height
	tx := item.TxOutItem

	s.logger.Debug().
		Str("tag", signFlowTag).
		Int64("height", height).
		Stringer("chain", tx.Chain).
		Stringer("vault_pubkey", tx.VaultPubKey).
		Str("memo", tx.Memo).
		Msg("signAndBroadcast invoked")

	// TODO: Remove in the first release after 1.136.0 is active (see blockedOutboundRecipients).
	// Checked first, before anything that could sign, rebroadcast stored signed
	// bytes or retry a keysign for the item.
	if isBlockedOutbound(tx) {
		s.logger.Warn().
			Str("tag", signFlowTag).
			Int64("height", height).
			Stringer("chain", tx.Chain).
			Stringer("vault_pubkey", tx.VaultPubKey).
			Stringer("to", tx.ToAddress).
			Stringer("in_hash", tx.InHash).
			Msg("outbound is blocked from signing, discarding it")
		return nil, nil, nil // return nil and discard item
	}

	// set the checkpoint on the tx out item if it was stored
	if item.Checkpoint != nil {
		tx.Checkpoint = item.Checkpoint
	}

	blockHeight, err := s.mayachainBridge.GetBlockHeight()
	if err != nil {
		s.logger.Error().Err(err).Msgf("fail to get block height")
		return nil, nil, err
	}
	var signingTransactionPeriod int64
	signingTransactionPeriod, err = s.constantsProvider.GetInt64Value(blockHeight, constants.SigningTransactionPeriod)
	s.logger.Debug().Msgf("signing transaction period:%d", signingTransactionPeriod)
	if err != nil {
		s.logger.Error().Err(err).Msgf("fail to get constant value for(%s)", constants.SigningTransactionPeriod)
		return nil, nil, err
	}

	// if in round 7 retry, discard outbound if over the max outbound attempts
	inactiveVaultRound7Retry := false
	if item.Round7Retry {
		mimirKey := constants.MaxOutboundAttempts.String()
		var maxOutboundAttemptsMimir int64
		maxOutboundAttemptsMimir, err = s.mayachainBridge.GetMimir(mimirKey)
		if err != nil {
			s.logger.Err(err).Msgf("fail to get %s", mimirKey)
			return nil, nil, err
		} else {
			attempt := (blockHeight - height) / signingTransactionPeriod
			if attempt > maxOutboundAttemptsMimir {
				s.logger.Warn().
					Int64("outbound_height", height).
					Int64("current_height", blockHeight).
					Int64("attempt", attempt).
					Msg("round 7 retry outbound tx has reached max outbound attempts")
				return nil, nil, nil
			}
		}

		// determine if the round 7 retry is for an inactive vault
		var vault ttypes.Vault
		vault, err = s.mayachainBridge.GetVault(item.TxOutItem.VaultPubKey.String())
		if err != nil {
			log.Err(err).
				Stringer("vault_pubkey", item.TxOutItem.VaultPubKey).
				Msg("failed to get tx out item vault")
			return nil, nil, err
		}
		inactiveVaultRound7Retry = vault.Status == ttypes.VaultStatus_InactiveVault
	}

	// if not in round 7 retry or the round 7 retry is on an inactive vault, discard
	// outbound if within configured blocks of reschedule
	if !item.Round7Retry || inactiveVaultRound7Retry {
		if blockHeight-signingTransactionPeriod > height-s.cfg.RescheduleBufferBlocks {
			s.logger.Error().Msgf("tx was created at block height(%d), now it is (%d), it is older than (%d) blocks, skip it", height, blockHeight, signingTransactionPeriod)
			return nil, nil, nil
		}
	}

	var chain chainclients.ChainClient
	chain, err = s.getChain(tx.Chain)
	if err != nil {
		s.logger.Error().Err(err).Msgf("not supported %s", tx.Chain.String())
		return nil, nil, err
	}
	halted, haltedGlobally, err := signing.CheckSigningHalt(s.mayachainBridge, tx.Chain)
	if err != nil {
		s.logger.Err(err).Msg("fail to check signing halt")
		return nil, nil, err
	}
	if halted {
		if haltedGlobally {
			s.logger.Info().Msg("signing has been halted globally")
		} else {
			s.logger.Info().Msgf("signing for %s is halted", tx.Chain)
		}
		return nil, nil, nil
	}
	if !s.shouldSign(tx) {
		s.logger.Info().Str("signer_address", chain.GetAddress(tx.VaultPubKey)).Msg("different pool address, ignore")
		return nil, nil, nil
	}

	if len(tx.ToAddress) == 0 {
		s.logger.Info().Msg("To address is empty, MAYANode don't know where to send the fund , ignore")
		return nil, nil, nil // return nil and discard item
	}

	// don't sign if the block scanner is unhealthy. This is because the
	// network may not be able to detect the outbound transaction, and
	// therefore reschedule the transaction to another signer. In a disaster
	// scenario, the network could broadcast a transaction several times,
	// bleeding funds.
	if !chain.IsBlockScannerHealthy() {
		return nil, nil, fmt.Errorf("the block scanner for chain %s is unhealthy, not signing transactions due to it", chain.GetChain())
	}

	// Check if we're sending all funds back , given we don't have memo in txoutitem anymore, so it rely on the coins field to be empty
	// In this scenario, we should chose the coins to send ourselves
	if tx.Coins.IsEmpty() {
		tx, err = s.handleYggReturn(height, tx)
		if err != nil {
			s.logger.Error().Err(err).Msg("failed to handle yggdrasil return")
			return nil, nil, err
		}
	}

	start := time.Now()
	defer func() {
		if h := s.m.GetHistograms(metrics.SignAndBroadcastDuration(chain.GetChain())); h != nil {
			h.Observe(time.Since(start).Seconds())
		}
	}()

	if !tx.OutHash.IsEmpty() {
		s.logger.Info().Str("OutHash", tx.OutHash.String()).Msg("tx had been sent out before")
		return nil, nil, nil // return nil and discard item
	}

	// We get the keysign object from thorchain again to ensure it hasn't
	// been signed already, and we can skip. This helps us not get stuck on
	// a task that we'll never sign, because 2/3rds already has and will
	// never be available to sign again.
	txOut, err := s.mayachainBridge.GetKeysign(height, tx.VaultPubKey.String())
	if err != nil {
		s.logger.Error().Err(err).Msg("fail to get keysign items")
		return nil, nil, err
	}
	for _, txArray := range txOut.TxArray {
		if txArray.TxOutItem(height).Equals(tx) && !txArray.OutHash.IsEmpty() {
			// already been signed, we can skip it
			s.logger.Info().Str("tx_id", tx.OutHash.String()).Msgf("already signed. skipping...")
			return nil, nil, nil
		}
	}

	// If this is a UTXO chain (implements GetVaultLock()), lock the vault around sign and broadcast to avoid
	// consolidate transactions from using the same UTXOs.
	if locker, ok := chain.(interface{ GetVaultLock(string) *sync.Mutex }); ok {
		vaultLock := locker.GetVaultLock(tx.VaultPubKey.String())
		if vaultLock == nil {
			s.logger.Error().Msgf("fail to get signer lock for vault pub key: %s", tx.VaultPubKey)
			return nil, nil, fmt.Errorf("fail to get signer lock for vault pub key: %s", tx.VaultPubKey)
		}
		vaultLock.Lock()
		defer vaultLock.Unlock()
	}

	// If SignedTx is set, we already signed and should only retry broadcast.
	var signedTx, checkpoint []byte
	var elapse time.Duration
	var observation *types.TxInItem
	if len(item.SignedTx) > 0 {
		s.logger.Info().Str("tag", signFlowTag).Str("chain", tx.Chain.String()).Str("memo", tx.Memo).Msg("retrying broadcast of already signed tx")
		signedTx = item.SignedTx
		observation = item.Observation
	} else {
		startKeySign := time.Now()
		s.logger.Debug().
			Str("tag", signFlowTag).
			Stringer("chain", tx.Chain).
			Stringer("to_addr", tx.ToAddress).
			Int64("height", height).
			Msg("calling chain.SignTx")
		signedTx, checkpoint, observation, err = chain.SignTx(tx, height)
		if err != nil {
			s.logger.Error().Str("tag", signFlowTag).Err(err).Msg("fail to sign tx")
			if tx.Chain.Equals(common.ZECChain) && !errors.Is(err, chainclienttypes.ErrTxExpired) {
				terminalRound := tss.HasTerminalRound(err)
				if len(checkpoint) > 0 || len(signedTx) > 0 || terminalRound {
					// A reserved ZEC attempt must retain its original checkpoint even
					// when failure occurs before the terminal TSS round. If signing
					// completed before a later error, preserve those exact bytes too.
					if len(checkpoint) > 0 {
						item.Checkpoint = checkpoint
					}
					if len(signedTx) > 0 {
						item.SignedTx = signedTx
						item.Observation = observation
					}
					item.Round7Retry = item.Round7Retry || terminalRound
					if storeErr := s.storage.Set(item); storeErr != nil {
						err = errors.Join(err, fmt.Errorf("fail to persist ZEC signing checkpoint: %w", storeErr))
					}
				}
			}
			return checkpoint, nil, err
		}
		elapse = time.Since(startKeySign)
		s.logger.Debug().
			Str("tag", signFlowTag).
			Stringer("chain", tx.Chain).
			Dur("elapsed", elapse).
			Msg("chain.SignTx completed")

		// The first broadcast and every saved-payload retry must carry the
		// checkpoint that produced these exact bytes, including its target height.
		if tx.Chain.Equals(common.ZECChain) && len(checkpoint) > 0 {
			tx.Checkpoint = checkpoint
			item.Checkpoint = checkpoint
		}
		item.SignedTx = signedTx
		item.Observation = observation
		if storeErr := s.storage.Set(item); storeErr != nil {
			s.logger.Error().Err(storeErr).Msg("fail to persist signed tx before broadcast")
			if tx.Chain.Equals(common.ZECChain) {
				return checkpoint, nil, fmt.Errorf("fail to persist ZEC signed transaction before broadcast: %w", storeErr)
			}
		}
	}

	// looks like the transaction is already signed
	if len(signedTx) == 0 {
		s.logger.Warn().Msgf("signed transaction is empty")
		return nil, nil, nil
	}

	// broadcast the transaction
	var hash string
	hash, err = chain.BroadcastTx(tx, signedTx)
	if err != nil {
		s.logger.Error().Str("tag", signFlowTag).Err(err).Str("memo", tx.Memo).Msg("fail to broadcast tx to chain")

		if errors.Is(err, chainclienttypes.ErrTxExpired) {
			return nil, nil, err
		}

		// store the signed tx for the next retry
		item.SignedTx = signedTx
		item.Observation = observation
		if storeErr := s.storage.Set(item); storeErr != nil {
			s.logger.Error().Str("tag", signFlowTag).Err(storeErr).Msg("fail to update tx out store item with signed tx")
		}

		return nil, observation, err
	}

	s.logger.Info().
		Str("tag", signFlowTag).
		Stringer("chain", tx.Chain).
		Str("tx_hash", hash).
		Msg("broadcasted tx to chain")

	if s.isTssKeysign(tx.VaultPubKey) || s.isTssKeysign(tx.VaultPubKeyEddsa) {
		s.tssKeysignMetricMgr.SetTssKeysignMetric(hash, elapse.Milliseconds())
	}

	return nil, observation, nil
}

func (s *Signer) handleYggReturn(height int64, tx types.TxOutItem) (types.TxOutItem, error) {
	chain, err := s.getChain(tx.Chain)
	if err != nil {
		s.logger.Error().Err(err).Msgf("not supported %s", tx.Chain.String())
		return tx, err
	}
	isValid, _ := s.pubkeyMgr.IsValidPoolAddress(tx.ToAddress.String(), tx.Chain)
	if !isValid {
		errInvalidPool := fmt.Errorf("yggdrasil return should return to a valid pool address,%s is not valid", tx.ToAddress.String())
		s.logger.Error().Err(errInvalidPool).Msg("invalid yggdrasil return address")
		return tx, errInvalidPool
	}
	// it is important to set the memo field to `yggdrasil-` , thus chain client can use it to decide leave some gas coin behind to pay the fees
	tx.Memo = mayachain.NewYggdrasilReturn(height).String()
	var acct common.Account
	// For ed25519 chains (e.g., ADA), use VaultPubKeyEddsa for address derivation.
	pk := tx.VaultPubKey
	if tx.Chain.GetSigningAlgo() == common.SigningAlgoEd25519 {
		if tx.VaultPubKeyEddsa.IsEmpty() {
			return tx, fmt.Errorf("missing ed25519 vault pubkey for %s", tx.Chain.String())
		}
		pk = tx.VaultPubKeyEddsa
	}
	acct, err = chain.GetAccount(pk, nil)
	if err != nil {
		return tx, fmt.Errorf("fail to get chain account info: %w", err)
	}
	tx.Coins = make(common.Coins, 0)
	for _, coin := range acct.Coins {
		asset, err := common.NewAsset(coin.Asset.String())
		asset.Chain = tx.Chain
		if err != nil {
			return tx, fmt.Errorf("fail to parse asset: %w", err)
		}
		if coin.Amount.Uint64() > 0 {
			amount := coin.Amount
			tx.Coins = append(tx.Coins, common.NewCoin(asset, amount))
		}
	}
	// Yggdrasil return should pay whatever gas is necessary
	tx.MaxGas = common.Gas{}
	return tx, nil
}

func (s *Signer) isTssKeysign(pubKey common.PubKey) bool {
	return !s.localPubKeyECDSA.Equals(pubKey) && !s.localPubKeyEDDSA.Equals(pubKey)
}

// Stop the signer process
func (s *Signer) Stop() error {
	s.logger.Info().Msg("receive request to stop signer")
	defer s.logger.Info().Msg("signer stopped successfully")
	close(s.stopChan)
	s.wg.Wait()
	if err := s.m.Stop(); err != nil {
		s.logger.Error().Err(err).Msg("fail to stop metric server")
	}
	s.blockScanner.Stop()
	return s.storage.Close()
}

////////////////////////////////////////////////////////////////////////////////////////
// pipelineSigner Interface
////////////////////////////////////////////////////////////////////////////////////////

func (s *Signer) isStopped() bool {
	select {
	case <-s.stopChan:
		return true
	default:
		return false
	}
}

func (s *Signer) storageList() []TxOutStoreItem {
	return s.storage.List()
}

func (s *Signer) processTransaction(item TxOutStoreItem) {
	s.logger.Info().
		Str("tag", signFlowTag).
		Int64("height", item.Height).
		Int("status", int(item.Status)).
		Interface("tx", item.TxOutItem).
		Msg("Signing transaction")

	// a single keysign should not take longer than 5 minutes , regardless TSS or local
	ctx, cancel := context.WithTimeout(context.Background(), signAndBroadcastTimeout)
	checkpoint, obs, waitAttempt, err := runWithContext(ctx, func() ([]byte, *types.TxInItem, error) {
		return s.signAndBroadcast(item)
	})
	if errors.Is(err, context.DeadlineExceeded) {
		// The attempt keeps running after the deadline and may still broadcast.
		// Hold this vault/chain lane until it returns so a retry of the same
		// item cannot sign a second, different transaction concurrently.
		s.logger.Error().Str("tag", signFlowTag).Str("chain", item.TxOutItem.Chain.String()).Interface("tx", item.TxOutItem).Msg("sign and broadcast timed out, holding lane until the attempt finishes")
		// Act on the attempt's own outcome: a failure must persist the checkpoint
		// it built, so the retry reuses the same inputs, and a late success must
		// not be signed again.
		checkpoint, obs, err = waitAttempt()
	}
	if errors.Is(err, chainclienttypes.ErrTxExpired) {
		// Only a definitive expiry retires this attempt, including stored signed
		// bytes and terminal-round retries. It must never auto-observe success.
		s.logger.Warn().Str("tag", signFlowTag).Err(err).Interface("tx", item.TxOutItem).
			Msg("retiring expired transaction; awaiting MAYAChain rescheduling")
		if removeErr := s.storage.Remove(item); removeErr != nil {
			s.logger.Error().Str("tag", signFlowTag).Err(removeErr).Msg("fail to remove expired tx out store item")
		}
		cancel()
		return
	}
	if err != nil {
		// Always persist the checkpoint of the built tx when there is one, not only on
		// terminal-round failures. Otherwise a non-terminal keysign failure (blame,
		// timeout, ...) discards it, the retry rebuilds with a fresh input selection, and
		// the same outbound can end up with two valid txs spending disjoint inputs.
		// In tradeoff, we accept a higher likelihood of temporarily stuck outbounds.
		// a UTXO tx joins the errors of its inputs: any terminal one counts
		isTerminalRound := tss.HasTerminalRound(err)
		// ZEC saves its checkpoint, retry flag and any signed bytes together in
		// signAndBroadcast; rewriting this caller's older copy could erase them.
		if !item.TxOutItem.Chain.Equals(common.ZECChain) && (checkpoint != nil || isTerminalRound) {
			item.Checkpoint = checkpoint
			// mark the txout on terminal-round failure to block other txs for the chain / pubkey
			if isTerminalRound {
				s.logger.Error().Str("tag", signFlowTag).Err(err).Interface("tx", item.TxOutItem).Msg("terminal round signing error")
				item.Round7Retry = true
			}
			if storeErr := s.storage.Set(item); storeErr != nil {
				s.logger.Error().Str("tag", signFlowTag).Err(storeErr).Msg("fail to persist checkpoint after sign failure")
			}
		}

		// a timed out keysign is logged and retried like any other failure, a
		// stuck chain client or keysign must not take the whole bifrost down
		s.logger.Error().Str("tag", signFlowTag).Str("chain", item.TxOutItem.Chain.String()).Interface("tx", item.TxOutItem).Err(err).Msg("fail to sign and broadcast tx out store item")
		cancel()
		return
		// The 'item' for loop should not be items[0],
		// because problems which return 'nil, nil' should be skipped over instead of blocking others.
		// When signAndBroadcast returns an error (such as from a keysign timeout),
		// a 'return' and not a 'continue' should be used so that nodes can all restart the list,
		// for when the keysign failure was from a loss of list synchrony.
		// Otherwise, out-of-sync lists would cycle one timeout at a time, maybe never resynchronising.
	}
	cancel()

	// if enabled and the observation is non-nil, instant observe the outbound
	if s.cfg.AutoObserve && obs != nil {
		s.observer.ObserveSigned(types.TxIn{
			Count:                "1",
			Chain:                item.TxOutItem.Chain,
			TxArray:              []*types.TxInItem{obs},
			MemPool:              true,
			Filtered:             true,
			SentUnFinalised:      false,
			Finalised:            false,
			ConfirmationRequired: 0,
		}, allowFutureObservation(item.TxOutItem.Chain))
	}

	// We have a successful broadcast! Remove the item from our store
	if err = s.storage.Remove(item); err != nil {
		s.logger.Error().Str("tag", signFlowTag).Err(err).Msg("fail to update tx out store item")
	}
}

// allowFutureObservation reports whether the block observation of an outbound
// must still be posted after its instant (auto-observe) observation. EVM and
// TRON instant observations carry the scheduled gas, not the fee actually
// burned, and a TRON outbound can still fail on chain (OUT_OF_ENERGY), which
// the block scan reports as a separate vault spend.
func allowFutureObservation(chain common.Chain) bool {
	return chain.IsEVM() || chain.Equals(common.TRONChain)
}
