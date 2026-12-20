package observer

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/exp/slices"

	"github.com/blang/semver"
	"github.com/cenkalti/backoff"
	lru "github.com/hashicorp/golang-lru"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/bifrost/exinfo"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	stypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

const maxTxArrayLen = 100

// signedTxOutCacheSize is the number of signed tx out observations to keep in memory
// to prevent duplicate observations. Based on historical data at the time of writing,
// the peak of Mayachain's L1 swaps was 10k per day.
const signedTxOutCacheSize = 10_000

// postedTxsCacheSize is the number of tx ids whose final observations are kept
// in Observer.postedTxs.
const postedTxsCacheSize = 10_000

// observerReporterStopTimeout bounds the final best-effort wait after the
// dispatcher has received its cancellation signal.
var observerReporterStopTimeout = 2 * constants.MayachainBlockTime

// errataRetryInterval paces the retries of errata that are still pending.
var errataRetryInterval = constants.MayachainBlockTime

// mempoolNotFinalVersion is the network version from which mempool observations
// (the BTC mempool scan and signer auto-observations) are no longer posted to
// MAYAChain as final. THORNode ports: 3886d30b3 (mempool txs are never final)
// and 42b7146a8 (auto observations allow a later block observation).
//
// A MAYA mempool deck has ConfirmationRequired 0, so its observation has
// BlockHeight == FinaliseHeight and is final, and the bridge sets FinaliseHeight =
// BlockHeight on every outbound anyway. From this version the vault-spend side of
// a mempool deck is posted once with one confirmation required and that
// FinaliseHeight restored (sendMempoolDeck). MAYAChain stores the votes and the
// ObservedLink without completing the outbound, so LackSigning does not move a
// payment the vault already broadcast to another vault. OnObservedTxIn is not
// called, so the block scan still reports the tx, as final, once mined.
//
// The switch is gated on the network version because nodes that still post the
// mempool observation as final also skip the later block observation (BTC
// OnObservedTxIn tracks the txid). Mixed behaviour would split the vote.
var mempoolNotFinalVersion = semver.MustParse("1.136.0")

type SignerCacheUpdater func(hash string) error

// Observer observer service
type Observer struct {
	logger              zerolog.Logger
	chains              map[common.Chain]chainclients.ChainClient
	stopChan            chan struct{}
	pubkeyMgr           *pubkeymanager.PubKeyManager
	onDeck              []types.TxIn
	lock                *sync.Mutex
	globalTxsQueue      chan types.TxIn
	globalErrataQueue   chan types.ErrataBlock
	m                   *metrics.Metrics
	errCounter          *prometheus.CounterVec
	mayachainBridge     mayaclient.MayachainBridge
	storage             *ObserverStorage
	tssKeysignMetricMgr *metrics.TssKeysignMetricMgr

	// signedTxOutCache is a cache to keep track of observations for outbounds which were
	// manually observed after completion of signing and should be filtered from future
	// mempool and block observations. It is only filled, and only honoured, while the
	// network runs a version below mempoolNotFinalVersion (see sendDeck).
	signedTxOutCache *lru.Cache

	// postedTxs keeps the items of the final observations posted to MAYAChain
	// (they leave the deck then), keyed by postedTxKey, so a scanner reporting
	// one of them again does not vote a second time (see dropDuplicates). It
	// is memory only: after a restart such a report is voted again.
	postedTxs *lru.Cache

	// exinfo runners wg
	wg *sync.WaitGroup
}

// NewObserver create a new instance of Observer for chain
func NewObserver(pubkeyMgr *pubkeymanager.PubKeyManager,
	chains map[common.Chain]chainclients.ChainClient,
	mayachainBridge mayaclient.MayachainBridge,
	m *metrics.Metrics, dataPath string,
	tssKeysignMetricMgr *metrics.TssKeysignMetricMgr,
) (*Observer, error) {
	logger := log.Logger.With().Str("module", "observer").Logger()

	cfg := config.GetBifrost()

	storage, err := NewObserverStorage(dataPath, cfg.ObserverLevelDB)
	if err != nil {
		return nil, fmt.Errorf("failed to create observer storage: %w", err)
	}
	if tssKeysignMetricMgr == nil {
		return nil, fmt.Errorf("tss keysign manager is nil")
	}

	signedTxOutCache, err := lru.New(signedTxOutCacheSize)
	if err != nil {
		return nil, fmt.Errorf("failed to create signed tx out cache: %w", err)
	}
	postedTxs, err := lru.New(postedTxsCacheSize)
	if err != nil {
		return nil, fmt.Errorf("failed to create posted txs cache: %w", err)
	}

	// Wire up the address lookup callback so the bridge can correctly derive
	// pool addresses for ed25519 chains like ADA
	mayachainBridge.SetAddressLookup(pubkeyMgr.GetPoolAddressForPubKey)

	return &Observer{
		logger:              logger,
		chains:              chains,
		stopChan:            make(chan struct{}),
		m:                   m,
		pubkeyMgr:           pubkeyMgr,
		lock:                &sync.Mutex{},
		globalTxsQueue:      make(chan types.TxIn),
		globalErrataQueue:   make(chan types.ErrataBlock),
		errCounter:          m.GetCounterVec(metrics.ObserverError),
		mayachainBridge:     mayachainBridge,
		storage:             storage,
		tssKeysignMetricMgr: tssKeysignMetricMgr,
		signedTxOutCache:    signedTxOutCache,
		postedTxs:           postedTxs,
		wg:                  &sync.WaitGroup{},
	}, nil
}

func (o *Observer) getChain(chainID common.Chain) (chainclients.ChainClient, error) {
	chain, ok := o.chains[chainID]
	if !ok {
		o.logger.Debug().Str("chain", chainID.String()).Msg("is not supported yet")
		return nil, errors.New("Not supported")
	}
	return chain, nil
}

func (o *Observer) getExInfoChains() map[common.Chain]exinfo.ChainClient {
	exInfoChains := make(map[common.Chain]exinfo.ChainClient, len(o.chains))
	for chain, client := range o.chains {
		exInfoChains[chain] = client
	}
	return exInfoChains
}

func (o *Observer) Start() error {
	exInfoDispatcher := exinfo.NewDispatcher(o.getExInfoChains(), o.mayachainBridge, o.errCounter, o.stopChan, o.wg)
	o.restoreDeck()
	for _, chain := range o.chains {
		chain.Start(o.globalTxsQueue, o.globalErrataQueue, exInfoDispatcher)
	}
	go o.processTxIns()
	go o.processErrataTx()
	go o.deck()
	return nil
}

// mempoolNotFinal reports whether the network has reached mempoolNotFinalVersion.
// On error the version is unknown and callers must not guess: posting a mempool
// observation as final would complete an outbound whose tx may never be mined.
func (o *Observer) mempoolNotFinal() (bool, error) {
	version, err := o.mayachainBridge.GetMayachainVersion()
	if err != nil {
		return false, fmt.Errorf("fail to get MAYAChain version: %w", err)
	}
	return version.GTE(mempoolNotFinalVersion), nil
}

// ObserveSigned is called when a tx is signed by the signer and returns an observation that should be immediately submitted.
// Observations passed to this method with 'allowFutureObservation' false will be cached in memory and skipped if they are later observed in the mempool or block.
func (o *Observer) ObserveSigned(txIn types.TxIn, allowFutureObservation bool) {
	// Once mempool decks are posted as not final, the block observation is the one
	// that completes the outbound, so it must not be filtered out. While the
	// version is unknown nothing is cached either: the deck is held until it is
	// known, and a missed filter only costs a duplicate vote.
	if !allowFutureObservation {
		notFinal, err := o.mempoolNotFinal()
		if err != nil {
			o.logger.Error().Err(err).Msg("network version unknown, not caching the signed tx out")
		}
		if err == nil && !notFinal {
			// add all transaction ids to the signed tx out cache
			for _, tx := range txIn.TxArray {
				o.signedTxOutCache.Add(tx.Tx, nil)
			}
		}
	}

	o.globalTxsQueue <- txIn
}

func (o *Observer) restoreDeck() {
	onDeckTxs, err := o.storage.GetOnDeckTxs()
	if err != nil {
		o.logger.Error().Err(err).Msg("fail to restore ondeck txs")
	}
	o.lock.Lock()
	defer o.lock.Unlock()
	o.onDeck = onDeckTxs
}

func (o *Observer) deck() {
	for {
		select {
		case <-o.stopChan:
			o.sendDeck()
			return
		case <-time.After(constants.MayachainBlockTime):
			o.sendDeck()
		}
	}
}

func (o *Observer) sendDeck() {
	o.lock.Lock()
	defer o.lock.Unlock()
	newDeck := make([]types.TxIn, 0)
	// finality checks call the chain RPCs under the observer lock: bound them per chain and
	// round, so a slow chain can't starve the others
	finalityDeadlines := make(map[common.Chain]time.Time)
	// the network version is asked once per round, and only for a mempool deck
	mempoolNotFinal := sync.OnceValues(o.mempoolNotFinal)
	o.logger.Debug().Msg("iterating over onDeck")
	for _, deck := range o.onDeck {
		// check if chain client has OnObservedTxIn method then call it
		chainClient, err := o.getChain(deck.Chain)
		o.logger.Debug().Msgf("Chain for deck is %s", deck.Chain.String())
		if err != nil {
			o.logger.Error().Err(err).Msg("fail to retrieve chain client")
			continue
		}
		// hold observations of a chain the network has not activated yet:
		// keep the deck untouched and retry once the chain is activated
		if activated, actErr := mayaclient.IsChainActivated(o.mayachainBridge, deck.Chain); actErr != nil || !activated {
			o.logger.Warn().Err(actErr).Stringer("chain", deck.Chain).Int("txs", len(deck.TxArray)).Msg("chain not activated, holding observations")
			newDeck = append(newDeck, deck)
			continue
		}
		// a txid cached before mempoolNotFinalVersion must not hide the block
		// observation once the network runs it: the signer's mempool deck may
		// then be posted as not final, leaving the block observation as the
		// only final vote of this node
		if !deck.Filtered && o.hasSignedTxOut(deck.TxArray) {
			notFinal, versionErr := mempoolNotFinal()
			if versionErr != nil {
				// hold the deck unfiltered until the version is known
				o.logger.Warn().Err(versionErr).Stringer("chain", deck.Chain).Int("txs", len(deck.TxArray)).Msg("network version unknown, holding observations of signed txs")
				newDeck = append(newDeck, deck)
				continue
			}
			if notFinal {
				// ObserveSigned caches nothing from this version on, so
				// every entry is a pre-activation one
				o.signedTxOutCache.Purge()
			}
		}
		// A mempool tx is never final; the block scan reports it once mined.
		if deck.MemPool {
			notFinal, versionErr := mempoolNotFinal()
			if versionErr != nil {
				// hold the deck untouched until the version is known
				o.logger.Warn().Err(versionErr).Stringer("chain", deck.Chain).Int("txs", len(deck.TxArray)).Msg("network version unknown, holding mempool observations")
				newDeck = append(newDeck, deck)
				continue
			}
			if notFinal {
				if rest := o.sendMempoolDeck(deck); len(rest.TxArray) > 0 {
					rest.Count = strconv.Itoa(len(rest.TxArray))
					newDeck = append(newDeck, rest)
				}
				continue
			}
		}
		// retried txIn will be filtered already, doesn't need to filter it again
		if !deck.Filtered {
			o.logger.Debug().Msgf("Deck is not filtered %s", deck.Chain.String())
			deck.TxArray = o.filterObservations(deck.Chain, deck.TxArray, deck.MemPool)
			deck.TxArray = o.filterBinanceMemoFlag(deck.Chain, deck.TxArray)
			deck.ConfirmationRequired = chainClient.GetConfirmationCount(deck)
		}
		newTxIn := types.TxIn{
			Chain:                deck.Chain,
			Filtered:             true,
			MemPool:              deck.MemPool,
			SentUnFinalised:      deck.SentUnFinalised,
			ConfirmationRequired: deck.ConfirmationRequired,
		}

		if !chainClient.ConfirmationCountReady(deck) {
			// TxIn doesn't have enough confirmation , add it back to queue, and try it later
			newTxIn.TxArray = append(newTxIn.TxArray, deck.TxArray...)
			// send not finalised tx to BASEChain, so BASEChain can aware this inbound tx
			if !deck.SentUnFinalised {
				result := o.chunkifyAndSendToThorchain(deck, chainClient, false)
				switch {
				case len(result.TxArray) == 0:
					// all had been sent to BASEChain , no left
					newTxIn.SentUnFinalised = true
				case len(result.TxArray) < len(newTxIn.TxArray):
					// only the unsent part is sent again; all items stay on deck
					// for their final observation
					settled, pending := splitUnfinalisedDeck(newTxIn, result.TxArray)
					if len(settled.TxArray) > 0 && len(pending.TxArray) > 0 {
						newDeck = append(newDeck, pending)
						newTxIn = settled
					}
				}
			}
		} else {
			// here all the tx either don't need confirmation counting or it already have enough
			deadline, ok := finalityDeadlines[deck.Chain]
			if !ok {
				deadline = time.Now().Add(constants.MayachainBlockTime)
				finalityDeadlines[deck.Chain] = deadline
			}
			ready, held := o.splitByFinality(deck, chainClient, deadline)
			newTxIn.TxArray = append(newTxIn.TxArray, held...)
			if len(ready) > 0 {
				deck.TxArray = ready
				o.logger.Debug().Msgf("Chunkifying and sending to tc %s", deck.Chain.String())
				result := o.chunkifyAndSendToThorchain(deck, chainClient, true)
				if len(result.TxArray) > 0 {
					newTxIn.TxArray = append(newTxIn.TxArray, result.TxArray...)
				}
			}
		}
		if len(newTxIn.TxArray) > 0 {
			newTxIn.Count = strconv.Itoa(len(newTxIn.TxArray))
			newDeck = append(newDeck, newTxIn)
		}
	}
	// filtered , but didn't send to mayachain yet, save to key value store
	// bifrost will trap exit signal , and when exit get triggered , it will call sendToDeck before it actually quit
	// thus it is fine to save the deck txin from here
	if err := o.storage.SetOnDeckTxs(newDeck); err != nil {
		o.logger.Error().Err(err).Msg("fail to save ondeck tx to key value store")
	}
	o.onDeck = newDeck
}

// finalityChecker is implemented by chain clients that can confirm, right before an
// observation is finalised, that its tx is still in the canonical chain. Confirmation
// counting is height arithmetic only: once a reorg orphans the block an observation came
// from, the tx can sit in the mempool or be replaced while the new fork keeps adding
// blocks, and the observation would still finalise.
//
// TxStatusConfirmed finalises the observation, TxStatusErrata drops it (the tx is gone,
// or the client observes it again at the height it was re-mined at; a client that
// dedups txids must forget the dropped one), and TxStatusUnknown keeps it on deck to
// be checked again.
type finalityChecker interface {
	CheckObservationFinality(item types.TxInItem, confirmationRequired int64) reorg.TxCheckStatus
}

// finalityCheckKey identifies the observation a finality check is about: the
// inbound and outbound copies of an internal tx share it, an observation of the same
// tx at another height or with another execution does not.
func finalityCheckKey(item *types.TxInItem) string {
	return fmt.Sprintf("%s|%d|%s|%s|%s|%s", item.Tx, item.BlockHeight, item.Sender, item.To, item.Memo, item.Coins)
}

// splitByFinality splits the items of a deck that has enough confirmations into the
// ones that can be finalised and the ones that have to wait. Items the chain client
// reports as no longer on chain are dropped. Past the deadline, items that still need
// a check wait for the next round.
func (o *Observer) splitByFinality(deck types.TxIn, chainClient chainclients.ChainClient, deadline time.Time) (ready, held []*types.TxInItem) {
	checker, ok := chainClient.(finalityChecker)
	if !ok || deck.MemPool {
		return deck.TxArray, nil
	}
	// an internal tx is on deck twice (inbound and outbound), check it once so both
	// copies get the same outcome. The outcome depends on the height and on what was
	// observed (an EVM tx re-mined at another height, or executed differently, is
	// another observation), so two observations of one tx are checked apart.
	statuses := make(map[string]reorg.TxCheckStatus)
	for _, item := range deck.TxArray {
		if item == nil {
			continue
		}
		key := finalityCheckKey(item)
		status, checked := statuses[key]
		if !checked {
			if time.Now().After(deadline) {
				held = append(held, item)
				continue
			}
			status = checker.CheckObservationFinality(*item, deck.ConfirmationRequired)
			statuses[key] = status
		}
		switch status {
		case reorg.TxStatusConfirmed:
			ready = append(ready, item)
		case reorg.TxStatusErrata:
			o.logger.Warn().
				Str("chain", deck.Chain.String()).
				Str("tx", item.Tx).
				Int64("height", item.BlockHeight).
				Msg("tx is no longer on chain at the observed height, dropping observation")
			o.errCounter.WithLabelValues("observation_not_on_chain", deck.Chain.String()).Inc()
		default:
			o.logger.Info().
				Str("chain", deck.Chain.String()).
				Str("tx", item.Tx).
				Int64("height", item.BlockHeight).
				Msg("tx not confirmed on chain yet, holding observation")
			held = append(held, item)
		}
	}
	return ready, held
}

// sendMempoolDeck posts the vault spends of a mempool deck once, as not final
// (see mempoolNotFinalVersion), and returns the txs that could not be sent.
// OnObservedTxIn is not called, so the block scan still reports the txs.
func (o *Observer) sendMempoolDeck(deck types.TxIn) types.TxIn {
	if !deck.Filtered {
		deck.TxArray = o.filterObservations(deck.Chain, deck.TxArray, deck.MemPool)
		deck.TxArray = o.filterBinanceMemoFlag(deck.Chain, deck.TxArray)
	}
	deck.Filtered = true
	deck.Finalised = false
	// one confirmation keeps FinaliseHeight above BlockHeight
	deck.ConfirmationRequired = 1
	rest := types.TxIn{
		Chain:                deck.Chain,
		Filtered:             true,
		MemPool:              true,
		ConfirmationRequired: deck.ConfirmationRequired,
	}
	for _, txIn := range o.chunkify(deck) {
		_, retry, err := o.signAndSendToMayachain(txIn, true)
		if err != nil {
			o.logger.Error().Err(err).Msg("fail to send mempool observations to MAYAChain")
			rest.TxArray = append(rest.TxArray, txIn.TxArray...)
			continue
		}
		// what MAYAChain rejected stays on deck as well
		rest.TxArray = append(rest.TxArray, retry...)
	}
	return rest
}

func (o *Observer) chunkifyAndSendToThorchain(deck types.TxIn, chainClient chainclients.ChainClient, finalised bool) types.TxIn {
	newTxIn := types.TxIn{
		Chain:                deck.Chain,
		Filtered:             true,
		MemPool:              deck.MemPool,
		SentUnFinalised:      deck.SentUnFinalised,
		ConfirmationRequired: deck.ConfirmationRequired,
	}
	deck.Finalised = finalised
	o.logger.Debug().Msg(fmt.Sprintf("Chunkifying and sending... %s", deck.Chain.String()))
	for _, txIn := range o.chunkify(deck) {
		observed, retry, err := o.signAndSendToMayachain(txIn, false)
		if err != nil {
			o.logger.Error().Err(err).Msg("fail to send to BASEChain")
			// tx failed to be forward to BASEChain will be added back to queue , and retry later
			newTxIn.TxArray = append(newTxIn.TxArray, txIn.TxArray...)
			continue
		}
		// what MAYAChain rejected stays on deck as well
		newTxIn.TxArray = append(newTxIn.TxArray, retry...)

		i, ok := chainClient.(interface {
			OnObservedTxIn(txIn types.TxInItem, blockHeight int64)
		})
		if ok {
			// only the items whose observation MAYAChain took: the chain client
			// records them as observed, and neither a filtered item nor a rejected
			// one reached MAYAChain
			for _, item := range observed {
				if item == nil {
					continue
				}
				i.OnObservedTxIn(*item, item.BlockHeight)
			}
		}
	}
	return newTxIn
}

func (o *Observer) processTxIns() {
	for {
		select {
		case <-o.stopChan:
			return
		case txIn := <-o.globalTxsQueue:
			// acked once the deck holding txIn is saved, not kept in the deck
			ack := txIn
			txIn.OnDeckSaved = nil
			o.lock.Lock()
			o.logger.Debug().Msg("processing txIn")
			o.logger.Debug().Msg(fmt.Sprintf("%s %d", txIn.Chain.String(), len(txIn.TxArray)))
			txIn.TxArray = o.dropDuplicates(txIn)
			if len(txIn.TxArray) == 0 && len(ack.TxArray) > 0 {
				// Every item is on the deck or posted already: the deck is
				// unchanged. The ack still waits for a synced save of the
				// deck, which holds the earlier copy even when that copy's own
				// save failed, so the duplicate's scanner moves its cursor
				// only once the observation is durable.
				var err error
				if ack.OnDeckSaved != nil {
					if err = o.storage.SetOnDeckTxsSync(o.onDeck); err != nil {
						o.logger.Err(err).Msg("fail to save ondeck tx")
					}
				}
				ack.AckOnDeckSaved(err)
				o.lock.Unlock()
				continue
			}
			found := false
			o.logger.Debug().Int("onDeck", len(o.onDeck)).Send()
			for i, in := range o.onDeck {
				if in.Chain != txIn.Chain {
					o.logger.Debug().Msg("skipping due to chain")
					continue
				}
				if in.MemPool != txIn.MemPool {
					o.logger.Debug().Msg("skipping due to mempool")
					continue
				}
				if in.Filtered != txIn.Filtered {
					o.logger.Debug().Msg("skipping due to filtered")
					continue
				}

				// If possible bundle the transactions from multiple blocks in a single TxIn
				if (!slices.Contains(common.ChainsThatCanBundleMultipleBlocks(), in.Chain)) && len(in.TxArray) > 0 && len(txIn.TxArray) > 0 {
					if in.TxArray[0].BlockHeight != txIn.TxArray[0].BlockHeight {
						continue
					}
				}
				o.onDeck[i].TxArray = append(o.onDeck[i].TxArray, txIn.TxArray...)
				found = true
				break
			}
			o.logger.Debug().Bool("found", found).Send()
			if !found {
				o.onDeck = append(o.onDeck, txIn)
			}
			// An acked save lets the scanner move its cursor (synced to disk),
			// so it is synced as well; other chains keep the unsynced write.
			save := o.storage.SetOnDeckTxs
			if ack.OnDeckSaved != nil {
				save = o.storage.SetOnDeckTxsSync
			}
			err := save(o.onDeck)
			if err != nil {
				o.logger.Err(err).Msg("fail to save ondeck tx")
			}
			ack.AckOnDeckSaved(err)
			o.lock.Unlock()
		}
	}
}

// dropDuplicates returns the items of txIn that are neither on the deck nor
// posted already (Observer.postedTxs). A vault-to-vault transfer (a migration
// during churn, or a deposit that lists another vault) is reported by the
// scans of both SOL vaults, maybe one pass apart: one observation must be
// voted once, as a second vote of the same signer costs an observe slash
// point on MAYAChain. THORNode drops such duplicates against its deck the same
// way (bifrost/observer/observe.go processObservedTx), and keeps a deck item
// until the observation is committed; MAYA removes it once posted, hence
// postedTxs. Items are compared within the same chain and mempool state. An
// unfiltered item also matches the filtered copies the observer made of the
// same observation (it fills ObservedVaultPubKey, and splits a vault-to-vault
// transfer into an outbound and an inbound copy), except in a mempool deck,
// where the signer's filtered observation may not cover every copy.
func (o *Observer) dropDuplicates(txIn types.TxIn) []*types.TxInItem {
	kept := make([]*types.TxInItem, 0, len(txIn.TxArray))
	for _, item := range txIn.TxArray {
		if item == nil || !(o.onDeckHas(txIn, item) || o.wasPosted(txIn, item)) {
			kept = append(kept, item)
			continue
		}
		o.logger.Warn().
			Str("id", item.Tx).
			Stringer("chain", txIn.Chain).
			Int64("height", item.BlockHeight).
			Str("from", item.Sender).
			Str("to", item.To).
			Str("memo", item.Memo).
			Stringer("coins", item.Coins).
			Msg("dropping duplicate observation tx")
	}
	return kept
}

// sameObservation reports whether item, from a txIn filtered or not as
// filtered says, is the observation other, from a deck entry or posted
// observation filtered or not as otherFiltered says.
func sameObservation(item *types.TxInItem, filtered bool, other *types.TxInItem, otherFiltered, memPool bool) bool {
	if filtered == otherFiltered {
		return item.Equals(other)
	}
	return !filtered && !memPool && item.EqualsIgnoreVault(other)
}

// onDeckHas reports whether the deck holds item of txIn already.
func (o *Observer) onDeckHas(txIn types.TxIn, item *types.TxInItem) bool {
	for _, in := range o.onDeck {
		if in.Chain != txIn.Chain || in.MemPool != txIn.MemPool {
			continue
		}
		for _, other := range in.TxArray {
			if other != nil && sameObservation(item, txIn.Filtered, other, in.Filtered, txIn.MemPool) {
				return true
			}
		}
	}
	return false
}

// postedTxKey is the Observer.postedTxs key of a tx on chain.
func postedTxKey(chain common.Chain, txID string) string {
	return chain.String() + "|" + txID
}

// wasPosted reports whether item of txIn was posted as a final observation
// (recordPosted). Mempool observations are not kept.
func (o *Observer) wasPosted(txIn types.TxIn, item *types.TxInItem) bool {
	if o.postedTxs == nil || txIn.MemPool {
		return false
	}
	v, ok := o.postedTxs.Get(postedTxKey(txIn.Chain, item.Tx))
	if !ok {
		return false
	}
	others, _ := v.([]*types.TxInItem)
	for _, other := range others {
		if sameObservation(item, txIn.Filtered, other, true, false) {
			return true
		}
	}
	return false
}

// recordPosted keeps in postedTxs the items of a final, filtered observation
// that MAYAChain took (signAndSendToMayachain's observed items). An item that was
// not sent, possibly for a transient reason such as a vault address lookup
// failure, is not recorded, so a later observation of it is still voted.
func (o *Observer) recordPosted(txIn types.TxIn, posted []*types.TxInItem) {
	if o.postedTxs == nil || txIn.MemPool || !txIn.Finalised {
		return
	}
	for _, item := range posted {
		if item == nil {
			continue
		}
		key := postedTxKey(txIn.Chain, item.Tx)
		var items []*types.TxInItem
		if v, ok := o.postedTxs.Get(key); ok {
			items, _ = v.([]*types.TxInItem)
		}
		if slices.ContainsFunc(items, item.Equals) {
			continue
		}
		cp := *item
		o.postedTxs.Add(key, append(slices.Clone(items), &cp))
	}
}

// chunkify  breaks the observations into 100 transactions per observation
func (o *Observer) chunkify(txIn types.TxIn) (result []types.TxIn) {
	// sort it by block height
	sort.SliceStable(txIn.TxArray, func(i, j int) bool {
		return txIn.TxArray[i].BlockHeight < txIn.TxArray[j].BlockHeight
	})
	for len(txIn.TxArray) > 0 {
		newTx := types.TxIn{
			Chain:                txIn.Chain,
			MemPool:              txIn.MemPool,
			Filtered:             txIn.Filtered,
			Finalised:            txIn.Finalised,
			SentUnFinalised:      txIn.SentUnFinalised,
			ConfirmationRequired: txIn.ConfirmationRequired,
		}
		if len(txIn.TxArray) > maxTxArrayLen {
			newTx.Count = fmt.Sprintf("%d", maxTxArrayLen)
			newTx.TxArray = txIn.TxArray[:maxTxArrayLen]
			txIn.TxArray = txIn.TxArray[maxTxArrayLen:]
		} else {
			newTx.Count = fmt.Sprintf("%d", len(txIn.TxArray))
			newTx.TxArray = txIn.TxArray
			txIn.TxArray = nil
		}
		result = append(result, newTx)
	}
	return result
}

// hasSignedTxOut reports whether any of items is in signedTxOutCache.
func (o *Observer) hasSignedTxOut(items []*types.TxInItem) bool {
	for _, item := range items {
		if item != nil && o.signedTxOutCache.Contains(item.Tx) {
			return true
		}
	}
	return false
}

func (o *Observer) filterObservations(chain common.Chain, items []*types.TxInItem, memPool bool) (txs []*types.TxInItem) {
	for _, txInItem := range items {
		// NOTE: the following could result in the same tx being added
		// twice, which is expected. We want to make sure we generate both
		// a inbound and outbound txn, if we both apply.

		isInternal := false
		outboundAdded := false
		// check if the from address is a valid pool
		if ok, cpi := o.pubkeyMgr.IsValidPoolAddress(txInItem.Sender, chain); ok {
			txInItem.ObservedVaultPubKey = cpi.PubKey
			o.logger.Debug().Msgf("appending tx for chain %s", chain.String())
			isInternal = true

			// skip the outbound observation if we signed and manually observed
			if !o.signedTxOutCache.Contains(txInItem.Tx) {
				txs = append(txs, txInItem)
				outboundAdded = true
			}
		}
		// check if the to address is a valid pool address
		// for inbound message , if it is still in mempool , it will be ignored unless it is internal transaction
		// internal tx means both from & to addresses belongs to the network. for example migrate/yggdrasil+
		if ok, cpi := o.pubkeyMgr.IsValidPoolAddress(txInItem.To, chain); ok && (!memPool || isInternal) {
			// If we already added this tx as outbound, we need to create a copy for the inbound
			// to avoid pointer aliasing where both observations would share the same ObservedVaultPubKey
			if outboundAdded {
				txCopy := *txInItem
				txCopy.ObservedVaultPubKey = cpi.PubKey
				o.logger.Debug().Msgf("appending tx for chain %s", chain.String())
				txs = append(txs, &txCopy)
			} else {
				txInItem.ObservedVaultPubKey = cpi.PubKey
				o.logger.Debug().Msgf("appending tx for chain %s", chain.String())
				txs = append(txs, txInItem)
			}
		}
	}
	return
}

// filterBinanceMemoFlag - on Binance chain , BEP12(https://github.com/binance-chain/BEPs/blob/master/BEP12.md#memo-check-script-for-transfer)
// it allow account to enable memo check flag, with the flag enabled , if a tx doesn't have memo, or doesn't have correct memo will be rejected by the chain ,
// unfortunately BASEChain won't be able to deal with these accounts , as BASEChain will not know what kind of memo it required to send the tx through
// given that Bifrost have to filter out those txes
// the logic has to be here as BASEChain is chain agnostic , customer can swap from BTC/ETH to BNB
func (o *Observer) filterBinanceMemoFlag(chain common.Chain, items []*types.TxInItem) (txs []*types.TxInItem) {
	// finds the destination address, and supports THORNames
	fetchAddr := func(memo string, bridge mayaclient.MayachainBridge) common.Address {
		m, err := mem.ParseMemo(common.LatestVersion, memo)
		if err != nil {
			o.logger.Error().Err(err).Msgf("Unable to parse memo: %s", memo)
			// don't return yet, in case a mayaname destination caused the error
		}
		if !m.GetDestination().IsEmpty() {
			return m.GetDestination()
		}

		// could not find an address, check MAYANames
		var raw string
		parts := strings.Split(memo, ":")
		switch m.(type) {
		case mem.AddLiquidityMemo:
			if len(parts) > 2 {
				raw = parts[2]
			}
		case mem.SwapMemo:
			if len(parts) > 2 {
				raw = parts[2]
			}
		}
		if len(raw) == 0 {
			return common.NoAddress
		}
		name, _ := bridge.GetMAYAName(raw)
		return name.GetAlias(common.BNBChain)
	}

	bnbClient, ok := o.chains[common.BNBChain]
	if !ok {
		txs = items
		return
	}
	for _, txInItem := range items {
		var addressesToCheck []string
		addr := fetchAddr(txInItem.Memo, o.mayachainBridge)
		version, err := o.mayachainBridge.GetMayachainVersion()
		if err != nil {
			o.logger.Error().Err(err).Msgf("fail to get version: err:%s", err)
		}
		if !addr.IsEmpty() && addr.IsChain(common.BNBChain, version) {
			addressesToCheck = append(addressesToCheck, addr.String())
		}
		// if it BNB chain let's check the from address as well
		if chain.Equals(common.BNBChain) {
			addressesToCheck = append(addressesToCheck, txInItem.Sender)
		}
		skip := false
		for _, item := range addressesToCheck {
			account, err := bnbClient.GetAccountByAddress(item, nil)
			if err != nil {
				o.logger.Error().Err(err).Msgf("fail to check account for %s", item)
				continue
			}
			if account.HasMemoFlag {
				skip = true
				break
			}
		}
		if !skip {
			txs = append(txs, txInItem)
		}
	}
	return
}

func (o *Observer) processErrataTx() {
	retryTicker := time.NewTicker(errataRetryInterval)
	defer retryTicker.Stop()
	// report the errata left pending by the previous run
	o.retryPendingErrata()
	for {
		select {
		case <-o.stopChan:
			return
		case <-retryTicker.C:
			o.retryPendingErrata()
		case errataBlock, more := <-o.globalErrataQueue:
			if !more {
				return
			}
			// filter
			o.filterErrataTx(errataBlock)
			o.logger.Info().Msgf("Received a errata block %+v from the Thorchain", errataBlock.Height)
			if err := o.storage.AddErrataBlock(errataBlock); err != nil {
				// still try once, without a retry
				o.logger.Error().Err(err).Msg("fail to save pending errata")
				for _, errataTx := range errataBlock.Txs {
					if err := o.sendErrataTxToMayachain(errataBlock.Height, errataTx.TxID, errataTx.Chain); err != nil {
						o.errCounter.WithLabelValues("fail_to_broadcast_errata_tx", "").Inc()
						o.logger.Error().Err(err).Msg("fail to broadcast errata tx")
					}
				}
				continue
			}
			o.retryPendingErrata()
		}
	}
}

// errataCommitTimeoutBlocks is how many MAYAChain blocks the tx carrying an
// errata vote may stay out of a block before it is taken for dropped from the
// mempool and the vote is sent again. A tx accepted into the mempool is
// normally in the next block; waiting longer keeps a slow tx from being voted
// twice, which costs observe slash points.
const errataCommitTimeoutBlocks = 10

// errataMaxResends caps how often a vote judged lost is sent again after the
// first send. A vote can fail deterministically (DeliverTx fails in its block
// every time, or MAYANode rejects it in CheckTx with code 6, which Broadcast
// reports as sent): the entry is then dropped instead of being voted forever.
const errataMaxResends = 3

// retryPendingErrata reports every pending errata tx to MAYAChain and keeps it
// pending until this node's vote is confirmed in a block. Before each attempt
// it asks MAYANode whether the errata still applies and drops the tx when it
// does not (see errataNoLongerApplies). A tx whose vote was accepted into the
// mempool is not sent again while it may still be committed (see
// errataVoteStatus). A lost vote is sent again at most errataMaxResends
// times, then the tx is dropped. A failed MAYANode query never drops a tx: the
// broadcast is still tried, and a failed version lookup or broadcast is
// retried on the next tick, without counting as a resend.
func (o *Observer) retryPendingErrata() {
	pending, err := o.storage.GetPendingErrata()
	if err != nil {
		o.logger.Error().Err(err).Msg("fail to load pending errata")
		return
	}
	for _, item := range pending {
		reason, err := o.errataNoLongerApplies(item.Tx)
		if err != nil {
			// the tx details query also fails for a tx MAYAChain has no voter for, so still report it
			o.logger.Info().Err(err).Stringer("chain", item.Tx.Chain).Stringer("txid", item.Tx.TxID).Msg("fail to check whether errata tx still applies")
		} else if reason != "" {
			o.errCounter.WithLabelValues("drop_pending_errata_tx", reason).Inc()
			o.logger.Warn().Stringer("chain", item.Tx.Chain).Stringer("txid", item.Tx.TxID).Str("reason", reason).Msg("errata tx no longer applies, dropping it")
			o.removePendingErrata(item.Tx)
			continue
		}
		resend := false
		if !item.BroadcastHash.IsEmpty() {
			status, last := o.errataVoteStatus(item)
			switch status {
			case errataVoteConfirmed:
				o.removePendingErrata(item.Tx)
				continue
			case errataVotePending:
				continue
			}
			if item.Resends >= errataMaxResends {
				o.errCounter.WithLabelValues("drop_pending_errata_tx", "resend_limit").Inc()
				o.logger.Error().
					Stringer("chain", item.Tx.Chain).
					Stringer("txid", item.Tx.TxID).
					Stringer("mayachain_hash", item.BroadcastHash).
					Int("resends", item.Resends).
					Bool("last_committed", last.Height > 0).
					Uint32("last_code", last.Code).
					Str("last_raw_log", last.RawLog).
					Msg("errata vote lost after every resend, dropping it")
				o.removePendingErrata(item.Tx)
				continue
			}
			resend = true
		}
		height, err := o.mayachainBridge.GetBlockHeight()
		if err != nil {
			o.logger.Error().Err(err).Stringer("chain", item.Tx.Chain).Stringer("txid", item.Tx.TxID).Msg("fail to get mayachain height, will retry errata tx")
			continue
		}
		hash, err := o.broadcastErrataTx(item.Height, item.Tx.TxID, item.Tx.Chain)
		if err != nil {
			o.errCounter.WithLabelValues("fail_to_broadcast_errata_tx", "").Inc()
			o.logger.Error().Err(err).Stringer("chain", item.Tx.Chain).Stringer("txid", item.Tx.TxID).Msg("fail to broadcast errata tx, will retry")
			continue
		}
		if hash.IsEmpty() {
			// the chain is not activated, nothing was sent
			o.removePendingErrata(item.Tx)
			continue
		}
		item.BroadcastHash = hash
		item.BroadcastHeight = height
		if resend {
			// only a vote MAYANode accepted counts; a failed broadcast does not
			item.Resends++
		}
		if err := o.storage.SetPendingErrata(item); err != nil {
			o.logger.Error().Err(err).Stringer("txid", item.Tx.TxID).Msg("fail to save pending errata")
		}
	}
}

func (o *Observer) removePendingErrata(tx types.ErrataTx) {
	if err := o.storage.RemovePendingErrata(tx); err != nil {
		o.logger.Error().Err(err).Stringer("txid", tx.TxID).Msg("fail to remove pending errata")
	}
}

type errataVote int

const (
	// errataVotePending: the vote may still be committed, do not send it again
	errataVotePending errataVote = iota
	// errataVoteConfirmed: the vote is in a block and was applied
	errataVoteConfirmed
	// errataVoteLost: the vote will not be applied, send it again (at most
	// errataMaxResends times)
	errataVoteLost
)

// errataVoteStatus asks MAYANode what became of the tx that carries this
// node's vote for a pending errata (item.BroadcastHash):
//   - in a block with code 0: the vote is recorded, confirmed;
//   - in a block with another code: the vote was not applied, lost;
//   - in no block more than errataCommitTimeoutBlocks blocks after the
//     broadcast: dropped from the mempool, lost;
//   - otherwise, including a failed query: pending. An unknown answer must not
//     cause a second vote, which would cost slash points.
//
// It also returns the committed tx, zero when the tx is in no block.
func (o *Observer) errataVoteStatus(item PendingErrata) (errataVote, mayaclient.CommittedTx) {
	logger := o.logger.With().Stringer("chain", item.Tx.Chain).Stringer("txid", item.Tx.TxID).Stringer("mayachain_hash", item.BroadcastHash).Logger()
	committed, err := o.mayachainBridge.GetCommittedTx(item.BroadcastHash)
	if err == nil {
		if committed.Code == 0 {
			logger.Info().Int64("mayachain_height", committed.Height).Msg("errata vote committed")
			return errataVoteConfirmed, committed
		}
		logger.Warn().Int64("mayachain_height", committed.Height).Uint32("code", committed.Code).Str("log", committed.RawLog).Msg("errata vote failed in its block")
		return errataVoteLost, committed
	}
	if !errors.Is(err, mayaclient.ErrTxNotCommitted) {
		logger.Info().Err(err).Msg("fail to check whether errata vote is committed")
		return errataVotePending, mayaclient.CommittedTx{}
	}
	height, err := o.mayachainBridge.GetBlockHeight()
	if err != nil {
		logger.Info().Err(err).Msg("fail to get mayachain height")
		return errataVotePending, mayaclient.CommittedTx{}
	}
	if height-item.BroadcastHeight <= errataCommitTimeoutBlocks {
		return errataVotePending, mayaclient.CommittedTx{}
	}
	logger.Warn().Int64("broadcast_height", item.BroadcastHeight).Int64("mayachain_height", height).Msg("errata vote not committed")
	return errataVoteLost, mayaclient.CommittedTx{}
}

// errataNoLongerApplies asks MAYANode whether an errata tx from this node can
// still change anything, and returns why not, or "" when it still applies:
//   - node_not_active: MAYANode only accepts an errata signed by an active node
//     (ErrataTxAnteHandler), so every broadcast is rejected until a later churn,
//     by which time the active nodes have voted on it. Observations are dropped
//     in the same case (signAndSendToMayachain).
//   - tx_reverted: the errata reached consensus and MAYAChain marked the
//     observed tx voter reverted; another errata for it is a no-op.
func (o *Observer) errataNoLongerApplies(tx types.ErrataTx) (string, error) {
	status, err := o.mayachainBridge.FetchNodeStatus()
	if err != nil {
		return "", fmt.Errorf("fail to get node status: %w", err)
	}
	if status != stypes.NodeStatus_Active {
		return "node_not_active", nil
	}
	details, err := o.mayachainBridge.GetTxDetails(tx.TxID)
	if err != nil {
		return "", fmt.Errorf("fail to get tx details: %w", err)
	}
	if details.Reverted != nil && *details.Reverted {
		return "tx_reverted", nil
	}
	return "", nil
}

// filterErrataTx with confirmation counting logic in place, all inbound tx to asgard will be parked and waiting for confirmation count to reach
// the target threshold before it get forward to BASEChain,  it is possible that when a re-org happened on BTC / ETH
// the transaction that has been re-org out ,still in bifrost memory waiting for confirmation, as such, it should be
// removed from ondeck tx queue, and not forward it to BASEChain
func (o *Observer) filterErrataTx(block types.ErrataBlock) {
	o.lock.Lock()
	defer o.lock.Unlock()
	for _, tx := range block.Txs {
		for deckIdx, txIn := range o.onDeck {
			idx := -1
			for i, item := range txIn.TxArray {
				if item.Tx == tx.TxID.String() {
					idx = i
					break
				}
			}
			if idx != -1 {
				o.logger.Info().Msgf("drop tx (%s) from ondeck memory due to errata", tx.TxID)
				o.onDeck[deckIdx].TxArray = append(txIn.TxArray[:idx], txIn.TxArray[idx+1:]...) // nolint
			}
		}
	}
}

// broadcastErrataTx sends this node's errata vote for txID and returns the
// MAYAChain tx carrying it, or an empty hash when the chain is not activated
// and nothing was sent.
func (o *Observer) broadcastErrataTx(height int64, txID common.TxID, chain common.Chain) (common.TxID, error) {
	activated, err := mayaclient.IsChainActivated(o.mayachainBridge, chain)
	if err != nil {
		return common.BlankTxID, fmt.Errorf("fail to check activation of %s: %w", chain, err)
	}
	if !activated {
		o.logger.Warn().Stringer("chain", chain).Stringer("txid", txID).Msg("chain not activated, dropping errata tx")
		return common.BlankTxID, nil
	}
	errataMsg := o.mayachainBridge.GetErrataMsg(txID, chain)
	strHeight := strconv.FormatInt(height, 10)
	hash, err := o.mayachainBridge.Broadcast(errataMsg)
	if err != nil {
		o.errCounter.WithLabelValues("fail_to_send_to_mayachain", strHeight).Inc()
		return common.BlankTxID, fmt.Errorf("fail to send the tx to mayachain: %w", err)
	}
	o.logger.Info().Int64("block", height).Str("mayachain hash", hash.String()).Msg("sign and send to mayachain successfully")
	return hash, nil
}

// sendErrataTxToMayachain sends this node's errata vote for txID once, without
// waiting for it to be committed.
func (o *Observer) sendErrataTxToMayachain(height int64, txID common.TxID, chain common.Chain) error {
	if _, err := o.broadcastErrataTx(height, txID, chain); err != nil {
		return err
	}
	return nil
}

// signAndSendToMayachain sends the observations of txIn to MAYAChain.
//
// observed holds the items the chain client should record as observed: exactly
// the ones whose observation MAYAChain took. retry holds the items that stay
// on deck: the ones whose vault address could not be resolved and the ones
// whose observation MAYAChain rejected. An observation that is given up can be
// an outbound that is then paid a second time. An item that the observer or
// the bridge filtered out is in neither: it can never be sent. A non-nil error
// means nothing was sent and the whole of txIn is to be retried.
//
// A node that is not active sends nothing, and all its items are returned as
// observed so the chain client keeps tracking them.
//
// With notFinal, only the vault spends of txIn are sent, and they keep the
// FinaliseHeight above BlockHeight (see notFinalVaultSpends).
func (o *Observer) signAndSendToMayachain(txIn types.TxIn, notFinal bool) (observed, retry []*types.TxInItem, err error) {
	nodeStatus, err := o.mayachainBridge.FetchNodeStatus()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get node status: %w", err)
	}
	if nodeStatus != stypes.NodeStatus_Active {
		return txIn.TxArray, nil, nil
	}
	txs, items, unresolvedItems, err := o.getMayachainTxInsWithItems(txIn)
	if err != nil {
		return nil, nil, fmt.Errorf("fail to convert txin to mayachain txin: %w", err)
	}
	retry = unresolvedItems

	msgs, accepted, unresolved, err := o.mayachainBridge.GetObservationsStdTx(txs)
	if err != nil {
		return nil, nil, fmt.Errorf("fail to sign the tx: %w", err)
	}
	for _, at := range unresolved {
		retry = append(retry, items[at])
	}
	if notFinal {
		msgs = notFinalVaultSpends(msgs, txIn.ConfirmationRequired)
	}
	if len(msgs) == 0 {
		return nil, retry, nil
	}
	err = o.broadcastObservations(msgs, txs[accepted[0]], len(accepted))
	switch {
	case err == nil:
		for _, at := range accepted {
			observed = append(observed, items[at])
		}
		if !notFinal {
			o.recordPosted(txIn, observed)
		}
		return observed, retry, nil
	case !errors.Is(err, mayaclient.ErrRejectedByMayachain):
		return nil, nil, err
	}

	// MAYAChain rejected the tx, so it took none of its observations. Send them
	// again one chain tx at a time, so that only the ones MAYAChain really
	// rejects are held back and the others still get through.
	observed, rejected := o.sendObservationsPerTx(txs, items, accepted, notFinal, txIn.ConfirmationRequired)
	if !notFinal {
		o.recordPosted(txIn, observed)
	}
	return observed, append(retry, rejected...), nil
}

// broadcastObservations sends msgs to MAYAChain as one tx. A failed send is
// retried for up to one block time, except a rejection by MAYAChain, which a
// retry of the same tx cannot change.
func (o *Observer) broadcastObservations(msgs []cosmos.Msg, first stypes.ObservedTx, count int) error {
	bf := backoff.NewExponentialBackOff()
	bf.MaxElapsedTime = constants.MayachainBlockTime
	return backoff.Retry(func() error {
		txID, err := o.mayachainBridge.BroadcastObservations(msgs...)
		if errors.Is(err, mayaclient.ErrRejectedByMayachain) {
			return backoff.Permanent(err)
		}
		if err != nil {
			return fmt.Errorf("fail to send the tx to mayachain: %w", err)
		}
		o.logger.Info().Str("mayachain hash", txID.String()).Int("tx_cnt", count).Str("memo", first.Tx.Memo).Stringer("chain", first.Tx.Chain).Stringer("coins", first.Tx.Coins).Msg("sign and send to mayachain successfully")
		return nil
	}, bf)
}

// sendObservationsPerTx sends the accepted observations of a batch that
// MAYAChain rejected, one MAYAChain tx per chain tx. The observations of one
// chain tx stay together: a vault to vault tx is on deck as an inbound and an
// outbound, and they are only told apart when they are built together.
//
// It returns the items MAYAChain took as observed and all the others as retry.
// Every accepted item ends up in one of the two: none of them was taken by
// MAYAChain when the batch was rejected, so none may be given up here.
//
// A chain tx is sent whole or not at all. The bridge accepted all of its txs
// when it built the batch, so building them again accepts all of them unless
// a vault address no longer resolves. Sending the part that is built would
// break up the two sides of a vault to same vault tx: they are told apart only
// by their order, so the side kept back would later go out as a second
// inbound, and the outbound would never be sent.
//
// The caller holds the observer lock. A send that fails for another reason than
// a rejection has already used its retry window, and MAYAChain is likely not
// reachable, so the chain txs that are left are kept for the next round instead
// of each waiting out a window of its own.
//
// With notFinal, each chain tx is sent as signAndSendToMayachain sends it: only
// its vault spends, not final. A chain tx without one is not sent.
func (o *Observer) sendObservationsPerTx(txs stypes.ObservedTxs, items []*types.TxInItem, accepted []int, notFinal bool, confirmations int64) (observed, retry []*types.TxInItem) {
	var order []common.TxID
	byTx := make(map[common.TxID][]int)
	for _, at := range accepted {
		id := txs[at].Tx.ID
		if _, ok := byTx[id]; !ok {
			order = append(order, id)
		}
		byTx[id] = append(byTx[id], at)
	}

	for n, id := range order {
		group := byTx[id]
		groupTxs := make(stypes.ObservedTxs, 0, len(group))
		for _, at := range group {
			groupTxs = append(groupTxs, txs[at])
		}
		// a batch of one chain tx was already sent in exactly this form
		err := mayaclient.ErrRejectedByMayachain
		if len(order) > 1 {
			var msgs []cosmos.Msg
			var groupAccepted []int
			msgs, groupAccepted, _, err = o.mayachainBridge.GetObservationsStdTx(groupTxs)
			if err == nil && len(groupAccepted) != len(group) {
				o.logger.Error().
					Stringer("chain", txs[group[0]].Tx.Chain).
					Stringer("tx", id).
					Int("txs", len(group)).
					Int("built", len(groupAccepted)).
					Msg("chain tx could not be built in full a second time, keeping it on deck unsent")
				for _, at := range group {
					retry = append(retry, items[at])
				}
				continue
			}
			if err == nil && notFinal {
				msgs = notFinalVaultSpends(msgs, confirmations)
				if len(msgs) == 0 {
					// no vault spend in this chain tx: nothing is posted before it is mined
					continue
				}
			}
			if err == nil {
				err = o.broadcastObservations(msgs, groupTxs[0], len(groupAccepted))
			}
		}
		if err != nil {
			chain := txs[group[0]].Tx.Chain
			rejected := errors.Is(err, mayaclient.ErrRejectedByMayachain)
			if rejected {
				o.errCounter.WithLabelValues("observation_rejected_by_mayachain", chain.String()).Inc()
			}
			o.logger.Error().Err(err).
				Stringer("chain", chain).
				Stringer("tx", id).
				Msg("observation was not accepted by mayachain, keeping it on deck")
			for _, at := range group {
				retry = append(retry, items[at])
			}
			if rejected {
				continue
			}
			for _, later := range order[n+1:] {
				for _, at := range byTx[later] {
					retry = append(retry, items[at])
				}
			}
			return observed, retry
		}
		for _, at := range group {
			observed = append(observed, items[at])
		}
	}
	return observed, retry
}

// splitUnfinalisedDeck splits a deck whose unfinalised send got through only
// in part. settled holds the items that are done with it and only wait for
// their confirmations, pending the ones that still have to be sent. Sending
// the whole deck again would repeat the items MAYAChain already took, and
// MAYAChain charges a node slash points for every repeated observation.
func splitUnfinalisedDeck(deck types.TxIn, unsent []*types.TxInItem) (settled, pending types.TxIn) {
	settled, pending = deck, deck
	settled.SentUnFinalised = true
	pending.SentUnFinalised = false
	isUnsent := make(map[*types.TxInItem]struct{}, len(unsent))
	for _, item := range unsent {
		isUnsent[item] = struct{}{}
	}
	settled.TxArray = make([]*types.TxInItem, 0, len(deck.TxArray))
	pending.TxArray = make([]*types.TxInItem, 0, len(unsent))
	for _, item := range deck.TxArray {
		if _, ok := isUnsent[item]; ok {
			pending.TxArray = append(pending.TxArray, item)
		} else {
			settled.TxArray = append(settled.TxArray, item)
		}
	}
	settled.Count = strconv.Itoa(len(settled.TxArray))
	pending.Count = strconv.Itoa(len(pending.TxArray))
	return settled, pending
}

// getMayachainTxIns convert to the type mayachain expected
// maybe in later MAYANode can just refactor this to use the type in mayachain
func (o *Observer) getMayachainTxIns(txIn types.TxIn) (stypes.ObservedTxs, error) {
	txs, _, _, err := o.getMayachainTxInsWithItems(txIn)
	return txs, err
}

// getMayachainTxInsWithItems is getMayachainTxIns that also returns, for each
// observed tx, the item it was built from, so that what MAYAChain takes can be
// traced back to the exact item.
//
// unresolved holds the items whose vault address could not be resolved on a
// chain where the pubkey manager looks it up (ed25519, such as ADA). They are
// not converted and have to stay on deck: the lookup can succeed once the
// vault's ed25519 key is loaded, and one of them can be an outbound. On other
// chains the address is derived from the key, a failure repeats every time,
// and the item is dropped. An error means nothing was converted and the whole
// of txIn is to be retried.
func (o *Observer) getMayachainTxInsWithItems(txIn types.TxIn) (txs stypes.ObservedTxs, items, unresolved []*types.TxInItem, err error) {
	txs = make(stypes.ObservedTxs, 0, len(txIn.TxArray))
	items = make([]*types.TxInItem, 0, len(txIn.TxArray))
	o.logger.Debug().Msgf("len %d", len(txIn.TxArray))
	if len(txIn.TxArray) == 0 {
		return txs, items, nil, nil
	}
	// Addresses are parsed by the rules of the network version. Parsed by other
	// rules a valid address can fail and its observation be lost, so without the
	// version the whole batch waits for the next round.
	version, err := o.mayachainBridge.GetMayachainVersion()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("fail to get mayachain version: %w", err)
	}
	// Each vault address is resolved once per batch, so that both sides of a vault
	// to same vault tx are converted or kept together.
	type vaultAddress struct {
		addr common.Address
		err  error
	}
	vaultAddresses := make(map[string]vaultAddress)
	for _, item := range txIn.TxArray {
		// TODO: Remove in the first release after 1.136.0 is active (see droppedObservations).
		if isDroppedObservation(txIn.Chain, item) {
			o.errCounter.WithLabelValues("dropped_observation", txIn.Chain.String()).Inc()
			o.logger.Warn().
				Stringer("chain", txIn.Chain).
				Str("tx", item.Tx).
				Msg("tx is on the list of dropped observations, not observing it")
			continue
		}
		if item.Coins.IsEmpty() {
			o.logger.Info().Msgf("item(%+v) , coins are empty , so ignore", item)
			continue
		}
		if len([]byte(item.Memo)) > constants.MaxMayaMemoSize {
			o.logger.Info().Msgf("tx (%s) memo (%s) too long", item.Tx, item.Memo)
			continue
		}

		if strings.EqualFold(item.Memo, "") {
			if txIn.Chain.Equals(common.ZECChain) {
				var zecMarker string
				if common.CurrentChainNetwork.SoftEquals(common.MainNet) {
					zecMarker = zec.MainNetParams.ShieldedSourceMarkerAddress
				} else {
					zecMarker = zec.RegtestNetParams.ShieldedSourceMarkerAddress
				}
				if item.Sender == zecMarker {
					o.logger.Error().Msgf("tx (%s) is zec shielded tx with empty memo, cannot refund", item.Tx)
					continue
				}
			}

			// Empty-memo inbounds are forwarded so that MAYAChain can refund the sender.
			// Chain clients are responsible for filtering vault-internal transactions
			// (consolidation, migration) before they reach the observer, so any
			// empty-memo item here is a user inbound that needs a refund.
			// The only exception is the ZEC shielded marker address (handled above).
			o.logger.Info().Msgf("tx (%s) memo is empty, allowing for refund path", item.Tx)
		}

		if len(item.To) == 0 {
			o.logger.Info().Msgf("tx (%s) to address is empty,ignore it", item.Tx)
			continue
		}
		o.logger.Debug().Str("tx-hash", item.Tx).Msg("txInItem")
		blockHeight := strconv.FormatInt(item.BlockHeight, 10)
		// NewTxIDV136 also accepts Solana signatures (base58, case preserved).
		// Bifrost only posts SOL once the network has activated it (1.136.0).
		txID, err := common.NewTxIDV136(item.Tx)
		if err != nil {
			o.errCounter.WithLabelValues("fail_to_parse_tx_hash", blockHeight).Inc()
			o.logger.Err(err).Msgf("fail to parse tx hash, %s is invalid", item.Tx)
			continue
		}
		sender, err := common.NewAddress(item.Sender, version)
		if err != nil {
			o.errCounter.WithLabelValues("fail_to_parse_sender", item.Sender).Inc()
			// log the error , and ignore the transaction, since the address is not valid
			o.logger.Err(err).Msgf("fail to parse sender, %s is invalid sender address", item.Sender)
			continue
		}

		to, err := common.NewAddress(item.To, version)
		if err != nil {
			o.errCounter.WithLabelValues("fail_to_parse_to", item.Sender).Inc()
			o.logger.Err(err).Msgf("fail to parse to, %s is invalid to address", item.To)
			continue
		}

		o.logger.Debug().Msgf("pool pubkey %s", item.ObservedVaultPubKey)
		resolved, ok := vaultAddresses[item.ObservedVaultPubKey.String()]
		if !ok {
			resolved.addr, resolved.err = o.pubkeyMgr.GetPoolAddressForPubKey(item.ObservedVaultPubKey, txIn.Chain)
			vaultAddresses[item.ObservedVaultPubKey.String()] = resolved
		}
		chainAddr := resolved.addr
		o.logger.Debug().Msgf("%s address %s", txIn.Chain.String(), chainAddr)
		if resolved.err != nil {
			o.errCounter.WithLabelValues("fail to parse observed pool address", item.ObservedVaultPubKey.String()).Inc()
			if txIn.Chain.GetSigningAlgo() == common.SigningAlgoEd25519 {
				o.logger.Err(resolved.err).Msgf("fail to parse observed pool address: %s, keeping the tx for a retry", item.ObservedVaultPubKey.String())
				unresolved = append(unresolved, item)
			} else {
				o.logger.Err(resolved.err).Msgf("fail to parse observed pool address: %s", item.ObservedVaultPubKey.String())
			}
			continue
		}
		// Mocknet-only simulation hook: let specially marked vault-adjacent txs
		// disappear before observation so tests can create wallet/vault deltas.
		if shouldIgnoreSimulationTx(item, chainAddr) {
			o.logger.Info().
				Str("tx", item.Tx).
				Stringer("chain", txIn.Chain).
				Str("memo", item.Memo).
				Str("sender", item.Sender).
				Str("to", item.To).
				Str("vault", chainAddr.String()).
				Msg("ignoring mocknet simulation tx")
			continue
		}
		height := item.BlockHeight
		if txIn.Finalised {
			height += txIn.ConfirmationRequired
		}
		// Strip out empty Gas in particular, as even one empty Gas will make a MsgObservedTxIn for instance fail validation.
		tx := stypes.NewObservedTx(
			common.NewTx(txID, sender, to, item.Coins.NoneEmpty(), item.Gas.NoneEmpty(), item.Memo),
			height,
			item.ObservedVaultPubKey,
			item.BlockHeight+txIn.ConfirmationRequired)
		tx.KeysignMs = o.tssKeysignMetricMgr.GetTssKeysignMetric(item.Tx)
		tx.Aggregator = item.Aggregator
		tx.AggregatorTarget = item.AggregatorTarget
		tx.AggregatorTargetLimit = item.AggregatorTargetLimit
		if err = validObservation(tx, chainAddr); err != nil {
			o.errCounter.WithLabelValues("invalid_observation", txIn.Chain.String()).Inc()
			o.logger.Error().Err(err).Str("tx", item.Tx).Stringer("chain", txIn.Chain).Msg("dropping invalid observation, the rest of the chunk is still sent")
			continue
		}
		txs = append(txs, tx)
		items = append(items, item)
	}
	return txs, items, unresolved, nil
}

// notFinalVaultSpends keeps the outbound (vault spend) messages of a not final
// observation and restores their FinaliseHeight. GetObservationsStdTx sets it to
// BlockHeight on every outbound after splitting inbound from outbound, and that
// split needs the two copies of a consolidation to be equal, so the value cannot
// be set apart before the call. The inbound side of a vault-to-vault transfer is
// left to the block scan: before the tx is mined MAYAChain only needs the
// spending vault's votes.
func notFinalVaultSpends(msgs []cosmos.Msg, confirmations int64) []cosmos.Msg {
	spends := make([]cosmos.Msg, 0, len(msgs))
	for _, msg := range msgs {
		out, ok := msg.(*stypes.MsgObservedTxOut)
		if !ok {
			continue
		}
		for i := range out.Txs {
			out.Txs[i].FinaliseHeight = out.Txs[i].BlockHeight + confirmations
		}
		spends = append(spends, out)
	}
	return spends
}

// validObservation applies the per-item checks of MsgObservedTxIn/Out
// ValidateBasic (the ante runs them at LatestVersion) and of the in/out split in
// GetObservationsStdTx. Without it one bad item fails the whole message with
// code 6, which Broadcast treats as success, and every other observation in the
// chunk is lost; a split failure re-queues the whole chunk forever.
func validObservation(tx stypes.ObservedTx, vaultAddr common.Address) error {
	if err := tx.Valid(common.LatestVersion); err != nil {
		return err
	}
	if tx.Tx.Chain.Equals(common.SOLChain) {
		// base58 is case sensitive: a case variant is a different account
		if tx.Tx.ToAddress != vaultAddr && tx.Tx.FromAddress != vaultAddr {
			return fmt.Errorf("vault address %s is neither the sender nor the recipient", vaultAddr)
		}
		return nil
	}
	if !tx.Tx.ToAddress.Equals(vaultAddr) && !tx.Tx.FromAddress.Equals(vaultAddr) {
		return fmt.Errorf("vault address %s is neither the sender nor the recipient", vaultAddr)
	}
	return nil
}

// Stop the observer
func (o *Observer) Stop() error {
	o.logger.Debug().Msg("request to stop observer")
	defer o.logger.Debug().Msg("observer stopped")

	for _, chain := range o.chains {
		chain.Stop()
	}

	close(o.stopChan)
	if !o.waitForReporterShutdown() {
		o.logger.Error().
			Dur("timeout", observerReporterStopTimeout).
			Msg("timed out waiting for exinfo dispatcher shutdown; continuing observer stop")
	}
	if err := o.pubkeyMgr.Stop(); err != nil {
		o.logger.Error().Err(err).Msg("fail to stop pool address manager")
	}
	if err := o.storage.Close(); err != nil {
		o.logger.Err(err).Msg("fail to close observer storage")
	}
	return o.m.Stop()
}

func (o *Observer) waitForReporterShutdown() bool {
	if o.wg == nil {
		return true
	}

	done := make(chan struct{})
	go func() {
		o.wg.Wait()
		close(done)
	}()

	timer := time.NewTimer(observerReporterStopTimeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}
