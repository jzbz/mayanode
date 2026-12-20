package exinfo

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/blang/semver"
	"github.com/cenkalti/backoff"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// reporter map for each chain
func createReporters(client ChainClient, mayachainBridge MayachainBridge) Reporters {
	// all chains report solvency
	reporters := Reporters{newSolvencyReporter(client, mayachainBridge)}

	// add other exinfo reporters
	switch client.GetChain() {
	case common.THORChain:
		// THORChain reports halt chain
		return append(reporters, newHaltChainReporter(client, mayachainBridge))
	default:
		return reporters
	}
}

type reportTask struct {
	from   triggeredFrom
	height int64
}

const chainTaskQueueSize = 64

type dispatcher struct {
	ctx             context.Context
	logger          zerolog.Logger
	exInfoQueue     chan ExInfoBatch
	stopper         chan struct{}
	wg              *sync.WaitGroup
	chains          map[common.Chain]ChainClient
	mayachainBridge mayaclient.MayachainBridge
	errCounter      *prometheus.CounterVec
	reporters       map[common.Chain]Reporters
	chainTaskQueues map[common.Chain]chan reportTask
}

// NewDispatcher creates a new ExInfo dispatcher instance for the provided chains
func NewDispatcher(chains map[common.Chain]ChainClient, mayachainBridge MayachainBridge, errCounter *prometheus.CounterVec, stopper chan struct{}, wg *sync.WaitGroup) ExInfoDispatcher {
	logger := log.Logger.With().Str("module", "exinfo_reporter").Logger()
	exInfoQueueSize := len(chains)
	if exInfoQueueSize < 1 {
		exInfoQueueSize = 1
	}
	// Keep one batch slot per configured chain so collectors are less coupled to
	// Mayachain RPC latency while keeping the queue tightly bounded.
	exInfoQueue := make(chan ExInfoBatch, exInfoQueueSize)
	reporters := make(map[common.Chain]Reporters, len(chains))
	chainTaskQueues := make(map[common.Chain]chan reportTask, len(chains))
	for _, client := range chains {
		chain := client.GetChain()
		reporters[chain] = createReporters(client, mayachainBridge)
		chainTaskQueues[chain] = make(chan reportTask, chainTaskQueueSize)
	}

	d := &dispatcher{
		ctx:             context.Background(),
		logger:          logger,
		stopper:         stopper,
		wg:              wg,
		chains:          chains,
		mayachainBridge: mayachainBridge,
		errCounter:      errCounter,
		exInfoQueue:     exInfoQueue,
		reporters:       reporters,
		chainTaskQueues: chainTaskQueues,
	}
	if stopper != nil {
		ctx, cancel := context.WithCancel(d.ctx)
		d.ctx = ctx
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			<-stopper
			cancel()
		}()
	}

	d.start()

	return d
}

func (d *dispatcher) start() {
	for chain, taskQueue := range d.chainTaskQueues {
		d.wg.Add(1)
		go d.processChainQueue(chain, taskQueue)
	}
	d.wg.Add(1)
	if len(d.chains) > 0 {
		d.wg.Add(1)
		go d.runner()
	}
	go d.processExInfoQueue()
}

func (d *dispatcher) processExInfoQueue() {
	d.logger.Info().Msg("exinfo dispatcher (processExInfoQueue) started")
	defer func() {
		d.wg.Done()
		d.logger.Info().Msg("exinfo dispatcher (processExInfoQueue) stopped")
	}()

	for {
		select {
		case <-d.stopper:
			return
		case exInfoBatch, more := <-d.exInfoQueue:
			if !more {
				return
			}
			// send all exinfo reports to mayachain
			d.sendCollectedToMayachain(exInfoBatch)
		}
	}
}

func (d *dispatcher) Process(chain common.Chain, height int64) {
	d.enqueueProcess(chain, fromBlockScanner, height)
}

func (d *dispatcher) processChainQueue(chain common.Chain, taskQueue <-chan reportTask) {
	defer d.wg.Done()

	logger := d.logger.With().Stringer("chain", chain).Logger()
	logger.Debug().Msg("chain exinfo worker started")
	defer logger.Debug().Msg("chain exinfo worker stopped")

	for {
		select {
		case <-d.stopper:
			return
		case task := <-taskQueue:
			d.processInternal(chain, task.from, task.height)
		}
	}
}

func (d *dispatcher) enqueueProcess(chain common.Chain, from triggeredFrom, height int64) {
	taskQueue, ok := d.chainTaskQueues[chain]
	if !ok {
		d.logger.Error().
			Stringer("chain", chain).
			Stringer("from", from).
			Int64("height", height).
			Msg("internal error: chain task queue not found")
		return
	}

	task := reportTask{from: from, height: height}
	select {
	case taskQueue <- task:
		return
	case <-d.stopper:
		return
	default:
	}

	// Backpressure policy:
	// - runner ticks are periodic and can be dropped when busy;
	// - block-scanner triggers should prefer the latest height, so on overflow
	//   we best-effort remove one queued task and enqueue the latest.
	//
	// This is intentionally lossy: the queue can change between the failed send
	// above and the drain below, so the dropped task is not guaranteed to be the
	// one that made the queue look full or to be truly stale.
	if from == fromRunner {
		d.logger.Debug().
			Stringer("chain", chain).
			Int("queue_len", len(taskQueue)).
			Msg("dropping runner task: chain task queue is full")
		return
	}

	select {
	case <-taskQueue:
	default:
	}
	select {
	case taskQueue <- task:
		d.logger.Warn().
			Stringer("chain", chain).
			Stringer("from", from).
			Int64("height", height).
			Msg("chain task queue full: best-effort dropped one queued task and enqueued latest")
	case <-d.stopper:
	default:
		d.logger.Warn().
			Stringer("chain", chain).
			Stringer("from", from).
			Int64("height", height).
			Msg("chain task queue full: dropping task")
	}
}

// processInternal processes one reporting task.
// This method is invoked by a dedicated per-chain worker, so ShouldReport and Collect
// are serialized per chain by design.
func (d *dispatcher) processInternal(chain common.Chain, from triggeredFrom, height int64) {
	logger := d.logger.With().Stringer("chain", chain).Stringer("from", from).Int64("height", height).Logger()

	reporters, ok := d.reporters[chain]
	if !ok {
		logger.Error().Msg("internal error: reporters not found for chain")
		return
	}
	// never report (solvency, halts) for a chain the network has not activated
	activated, err := mayaclient.IsChainActivated(d.mayachainBridge, chain)
	if err != nil {
		logger.Warn().Err(err).Msg("fail to check chain activation, skipping exinfo reports")
		return
	}
	if !activated {
		logger.Debug().Msg("chain not activated, skipping exinfo reports")
		return
	}
	if height <= 0 {
		eligibleReporters := make(Reporters, 0, len(reporters))
		for _, reporter := range reporters {
			if reporter.ShouldResolveHeight(from) {
				eligibleReporters = append(eligibleReporters, reporter)
			}
		}
		if len(eligibleReporters) == 0 {
			return
		}
		reporters = eligibleReporters
	}

	rawHeight, err := d.resolveTaskHeight(chain, from, height)
	if err != nil {
		logger.Err(err).Msg("failed to resolve report height")
		return
	}
	var allExInfo ExInfoBatch
	for _, reporter := range reporters {
		// Re-evaluate after height resolution so a halt cleared during the RPC is respected.
		if !reporter.ShouldReport(from, rawHeight) {
			continue
		}
		// collect all exinfo reports
		reportedExInfo, collectErr := reporter.Collect(from, rawHeight)
		if collectErr != nil {
			logger.Err(collectErr).Stringer("reporter", reporter).Msg("fail to collect reports")
			continue
		}
		allExInfo = append(allExInfo, reportedExInfo...)
	}
	if len(allExInfo) > 0 {
		// An explicit timer can be stopped immediately on enqueue or shutdown.
		timer := time.NewTimer(constants.MayachainBlockTime)
		defer func() {
			if timer.Stop() {
				return
			}
			select {
			case <-timer.C:
			default:
			}
		}()

		select {
		case d.exInfoQueue <- allExInfo:
			// Successfully sent the batch (or buffered until the consumer is ready)
		case <-d.stopper:
			logger.Debug().Msg("dispatcher stopped, dropping exinfo batch")
			return
		case <-timer.C:
			if d.errCounter != nil {
				d.errCounter.WithLabelValues("fail_to_enqueue_exinfo", chain.String()).Inc()
			}
			logger.Error().Msg("fail to send exinfo batch to queue: timeout")
		}
	}
}

func (d *dispatcher) resolveTaskHeight(chain common.Chain, from triggeredFrom, height int64) (int64, error) {
	resolvedHeight := height
	if resolvedHeight <= 0 {
		client, ok := d.chains[chain]
		if !ok {
			return 0, fmt.Errorf("chain client not found")
		}

		switch from {
		case fromRunner:
			h, err := client.GetHeight()
			if err != nil {
				return 0, fmt.Errorf("failed to get chain height: %w", err)
			}
			resolvedHeight = h
		case fromBlockScanner:
			h, err := client.GetBlockScannerHeight()
			if err != nil {
				return 0, fmt.Errorf("failed to get block scanner height: %w", err)
			}
			resolvedHeight = h
		default:
			return 0, fmt.Errorf("unknown trigger source: %s", from)
		}
	}

	return resolvedHeight, nil
}

// sendCollectedToMayachain broadcasts each collected report. Active-node
// eligibility is enforced by the MsgExInfo handler, so a duplicate status RPC
// here must not discard a batch whose cadence was already consumed.
func (d *dispatcher) sendCollectedToMayachain(allExInfo ExInfoBatch) {
	for _, exInfo := range allExInfo {
		if !types.IsValidExInfoReason(exInfo.ReasonID, semver.MustParse("999.0.0")) {
			d.logger.Error().Int64("ReasonID", exInfo.ReasonID).Msg("invalid ExInfo ReasonID")
			continue
		}
		if err := d.sendExInfoToMayachain(exInfo); err != nil {
			if d.errCounter != nil {
				d.errCounter.WithLabelValues("fail_to_broadcast_exinfo", "").Inc()
			}
			d.logger.Error().Err(err).Msg("fail to broadcast exinfo tx")
			continue
		}
		d.logger.Info().Stringer("exinfo", exInfo).Msg("exinfo (MsgExInfo) sent to mayachain")
	}
}

// solvencyExInfoVersion is the network version from which solvency reports are
// accepted as MsgExInfo. Before it the network only accepts MsgSolvency, so a
// node running this bifrost during the rollout must keep sending MsgSolvency or
// its vote is rejected and solvency halts can lose consensus.
var solvencyExInfoVersion = semver.MustParse("1.135.0")

// buildExInfoMsg returns the message to broadcast for an ExInfo report.
func (d *dispatcher) buildExInfoMsg(exInfo ExInfo) (sdk.Msg, error) {
	if exInfo.ReasonID == types.SolvencyExInfoReasonID && !d.networkAcceptsSolvencyExInfo() {
		var solvency types.ExInfoSolvency
		if err := json.Unmarshal([]byte(exInfo.Data), &solvency); err != nil {
			return nil, fmt.Errorf("fail to unmarshal solvency exinfo data: %w", err)
		}
		// GetSolvencyMsg builds the same MsgSolvency as the 1.134 bifrost
		// (empty coins dropped), so the vote matches older nodes' reports.
		msg := d.mayachainBridge.GetSolvencyMsg(exInfo.Height, exInfo.Chain, solvency.PubKey, solvency.Coins)
		if msg == nil {
			return nil, fmt.Errorf("fail to create solvency message")
		}
		return msg, nil
	}
	msg := d.mayachainBridge.GetExInfoMsg(exInfo)
	if msg == nil {
		return nil, fmt.Errorf("fail to create exinfo message")
	}
	return msg, nil
}

// networkAcceptsSolvencyExInfo reports whether the network accepts solvency as
// MsgExInfo. On a lookup error it answers false: MsgSolvency is accepted at
// every version, while MsgExInfo solvency is rejected before 1.135.0.
func (d *dispatcher) networkAcceptsSolvencyExInfo() bool {
	version, err := d.mayachainBridge.GetMayachainVersion()
	if err != nil {
		d.logger.Warn().Err(err).Msg("fail to get network version, sending solvency as MsgSolvency")
		return false
	}
	return version.GTE(solvencyExInfoVersion)
}

func (d *dispatcher) sendExInfoToMayachain(exInfo ExInfo) error {
	msg, err := d.buildExInfoMsg(exInfo)
	if err != nil {
		return err
	}
	err = msg.ValidateBasic()
	if err != nil {
		return err
	}
	bf := backoff.NewExponentialBackOff()
	bf.MaxElapsedTime = constants.MayachainBlockTime
	parentCtx := d.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(parentCtx, constants.MayachainBlockTime)
	defer cancel()

	return backoff.Retry(func() error {
		txID, err := d.mayachainBridge.BroadcastWithContext(ctx, msg)
		if err != nil {
			strHeight := strconv.FormatInt(exInfo.Height, 10)
			if d.errCounter != nil {
				d.errCounter.WithLabelValues("fail_to_send_to_mayachain", strHeight).Inc()
			}
			return fmt.Errorf("fail to send the MsgExInfo to mayachain: %w", err)
		}
		d.logger.Info().Int64("block", exInfo.Height).Stringer("mayachain hash", txID).Stringer("ExInfo", exInfo).Msg("sign and send MsgExInfo to mayachain successfully")
		return nil
	}, backoff.WithContext(bf, ctx))
}
