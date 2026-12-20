package solana

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/syndtr/goleveldb/leveldb"
	"golang.org/x/sync/errgroup"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	btypes "gitlab.com/mayachain/mayanode/bifrost/exinfo"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/solana/rpc"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
)

const (
	baseFeePerSigLamports = 5000 // "base" fee per signature of a transaction

	transactionQueryLimit = 1000 // maximum signatures per getSignaturesForAddress page

	maxConcurrentTxQueries = 5 // maximum concurrent getTransaction calls

	defaultMaxSignaturePages = 50
	defaultMaxTxFetchPerScan = 2000
	defaultScanInterval      = 15 * time.Second
	defaultFeeUpdateInterval = 50
)

// errSignatureHistoryGap: the RPC history ends above the slot the vault is
// complete to (coveredSlot), so signatures between them may be unobservable
// from this RPC. The listing is a failure: the cursor must not move past
// signatures nobody fetched.
var errSignatureHistoryGap = errors.New("RPC signature history does not reach the vault cursor")

// systemTransferDiscriminator is the u32 little-endian instruction index of a
// System program Transfer (TransferWithSeed is 11, CreateAccount 0, ...).
const systemTransferDiscriminator = uint32(2)

// systemTransferDataLen is the length of Transfer instruction data: u32
// discriminator + u64 lamports.
const systemTransferDataLen = 12

// scannerEvent names for the SolScannerEvents metric.
const (
	eventNullTransaction   = "null_transaction"
	eventTxFetchError      = "tx_fetch_error"
	eventSignatureError    = "signature_list_error"
	eventMultiTransfer     = "multi_vault_transfer_rejected"
	eventMultipleMemos     = "multiple_memos"
	eventBadMemo           = "undecodable_memo"
	eventMemoTooLong       = "memo_too_long"
	eventCursorRecovery    = "cursor_recovery"
	eventCursorGap         = "cursor_gap"
	eventPageBudget        = "signature_page_budget"
	eventCheckpointReset   = "signature_checkpoint_reset"
	eventTxBudget          = "tx_fetch_budget"
	eventScanStatusError   = "scan_status_error"
	eventNotActivated      = "chain_not_activated"
	eventErroredSigSkipped = "errored_signature_skipped"
	// a vault transaction that is not a canonical outbound, reported as a
	// vault spend (MAYAChain slashes it)
	eventVaultUnexpectedTx = "vault_unexpected_tx"
	// a failed vault transaction, reported for the fee it burned
	eventVaultTxFailed = "vault_tx_failed"
	// a transaction that debited two or more vaults (reported as one spend,
	// from the vault that lost the most)
	eventMultiVaultDebit = "multiple_vaults_debited"
	// a transaction with a System Transfer from a vault that neither signed
	// nor lost lamports in it: dropped
	eventUnsignedVaultTransfer = "unsigned_vault_transfer_dropped"
	// a vault transaction whose balances do not cover its accounts
	eventBalanceMetaMismatch = "balance_meta_mismatch"
	// a transaction whose version is above the requested maximum: skipped
	eventUnsupportedTxVersion = "unsupported_tx_version_skipped"
)

////////////////////////////////////////////////////////////////////////////////////////
// SOLScanner
////////////////////////////////////////////////////////////////////////////////////////

// SOLScanner scans the signatures of every vault address at "finalized"
// commitment. Each vault keeps its own cursor and its own health: one vault's
// failing transaction never stops the other vaults.
type SOLScanner struct {
	cfg       config.BifrostBlockScannerConfiguration
	solCfg    config.SolanaBlockScannerConfiguration
	logger    zerolog.Logger
	db        blockscanner.ScannerStorageSolana
	m         *metrics.Metrics
	solRpc    *rpc.SolRPC
	pubKeyMgr pubkeymanager.PubKeyValidator
	bridge    mayaclient.MayachainBridge

	globalTxsQueue   chan stypes.TxIn
	exInfoDispatcher btypes.ExInfoDispatcher

	// fee rate
	networkFeeMu sync.Mutex
	feeRateCache []uint64
	lastFeeRate  atomic.Uint64
	netFeeInit   bool

	healthy *atomic.Bool

	// pageLimit is the getSignaturesForAddress page size (transactionQueryLimit;
	// smaller in tests).
	pageLimit int

	netFeeSlotMultiple uint64

	lastLog time.Time
	txCount int

	stopChan chan struct{}

	initialHeight map[string]struct{}
	lastHeight    uint64
	lastHeightMu  sync.RWMutex

	statusMu          sync.Mutex
	vaultScanStatuses map[string]blockscanner.SolanaAccountScanStatus
	vaultHealthy      map[string]bool
}

// NewSOLScanner create a new instance of SOLScanner.
func NewSOLScanner(
	stopChan chan struct{},
	cfg config.BifrostBlockScannerConfiguration,
	storage blockscanner.ScannerStorageSolana,
	bridge mayaclient.MayachainBridge,
	m *metrics.Metrics,
	solRPC *rpc.SolRPC,
	pubkeyMgr pubkeymanager.PubKeyValidator,
) (*SOLScanner, error) {
	if storage == nil {
		return nil, errors.New("storage is nil")
	}
	if pubkeyMgr == nil {
		return nil, errors.New("pubkey manager is nil")
	}
	if solRPC == nil {
		return nil, errors.New("rpc client is nil")
	}
	solCfg := cfg.Solana
	if solCfg.ScanInterval <= 0 {
		solCfg.ScanInterval = defaultScanInterval
	}
	if solCfg.FeeUpdateInterval == 0 {
		solCfg.FeeUpdateInterval = defaultFeeUpdateInterval
	}
	if solCfg.MaxSignaturePages <= 0 {
		solCfg.MaxSignaturePages = defaultMaxSignaturePages
	}
	// a page checkpoint leaves MaxSignaturePages-1 pages above it
	if solCfg.MaxSignaturePages < 2 {
		solCfg.MaxSignaturePages = 2
	}
	if solCfg.MaxTxFetchPerScan <= 0 {
		solCfg.MaxTxFetchPerScan = defaultMaxTxFetchPerScan
	}
	return &SOLScanner{
		cfg:               cfg,
		solCfg:            solCfg,
		logger:            log.Logger.With().Str("module", "sol_scanner").Stringer("chain", cfg.ChainID).Logger(),
		db:                storage,
		m:                 m,
		solRpc:            solRPC,
		pubKeyMgr:         pubkeyMgr,
		bridge:            bridge,
		feeRateCache:      make([]uint64, 0),
		stopChan:          stopChan,
		healthy:           &atomic.Bool{},
		pageLimit:         transactionQueryLimit,
		initialHeight:     make(map[string]struct{}),
		vaultScanStatuses: map[string]blockscanner.SolanaAccountScanStatus{},
		vaultHealthy:      map[string]bool{},
	}, nil
}

func (s *SOLScanner) event(name string) {
	if s.m == nil {
		return
	}
	if cv := s.m.GetCounterVec(metrics.SolScannerEvents); cv != nil {
		cv.WithLabelValues(name).Inc()
	}
}

// Start runs the scan loop until the stop channel is closed. Nothing is scanned
// or posted while SOL is not activated on MAYAChain or the chain is halted.
func (s *SOLScanner) Start() {
	initialSlot, ok := waitForInitialSlot(s.solRpc, s.stopChan, s.solCfg.ScanInterval, s.logger)
	if !ok {
		s.logger.Info().Msg("stopping SOL scanner")
		return
	}

	lastHeight, err := s.db.GetScanPos()
	if err != nil && !errors.Is(err, leveldb.ErrNotFound) {
		// A corrupt position must not silently restart from zero.
		s.logger.Error().Err(err).Msg("failed to get last scan pos, scanner not started")
		return
	}
	s.setLastHeight(lastHeight)
	s.netFeeSlotMultiple = initialSlot / s.solCfg.FeeUpdateInterval

	for {
		select {
		case <-s.stopChan:
			s.logger.Info().Msg("stopping SOL scanner")
			return
		default:
			if !s.scan() {
				select {
				case <-s.stopChan:
				case <-time.After(s.solCfg.ScanInterval):
				}
			}
		}
	}
}

// isPaused reports whether the scanner must not scan: SOL not activated (or
// the activation cannot be checked) or halted by mimir.
func (s *SOLScanner) isPaused() bool {
	return blockscanner.IsChainPaused(common.SOLChain, s.bridge, s.logger)
}

// vaultAddresses returns the SOL address of every known ed25519 vault key.
func (s *SOLScanner) vaultAddresses() []string {
	var addrs []string
	seen := map[string]struct{}{}
	for _, pk := range s.pubKeyMgr.GetAlgoPubKeys(common.SigningAlgoEd25519) {
		addr, err := pk.GetAddress(common.SOLChain)
		if err != nil || addr.IsEmpty() {
			s.logger.Debug().Err(err).Stringer("pubkey", pk).Msg("failed to get vault address")
			continue
		}
		if _, ok := seen[addr.String()]; ok {
			continue
		}
		seen[addr.String()] = struct{}{}
		addrs = append(addrs, addr.String())
	}
	sort.Strings(addrs)
	return addrs
}

// scan runs one scan pass. It returns false when the caller should wait the
// scan interval before the next pass.
func (s *SOLScanner) scan() bool {
	if s.isPaused() {
		s.healthy.Store(false)
		s.event(eventNotActivated)
		return false
	}

	currentSlot, err := s.solRpc.GetSlot()
	if err != nil {
		s.logger.Error().Err(err).Msg("failed to get current slot")
		s.healthy.Store(false)
		return false
	}

	if currentSlot >= (s.netFeeSlotMultiple+1)*s.solCfg.FeeUpdateInterval {
		if _, rate, feeErr := s.bridge.GetNetworkFee(common.SOLChain); feeErr == nil && rate > 0 {
			s.lastFeeRate.Store(rate)
		}
		// round down to the fee interval so every node samples the same slots
		s.netFeeSlotMultiple = currentSlot / s.solCfg.FeeUpdateInterval
		if feeErr := s.checkRecentBlocksAndUpdateNetworkFee(s.netFeeSlotMultiple * s.solCfg.FeeUpdateInterval); feeErr != nil {
			s.logger.Debug().Err(feeErr).Msg("network fee not updated")
		}
	}

	lastSlot := s.getLastHeight()
	if currentSlot <= lastSlot {
		return false
	}
	solanaBlockTime := time.Duration(common.SOLChain.ApproximateBlockMilliseconds()) * time.Millisecond
	if solanaBlockTime > 0 && lastSlot > 0 {
		lag := time.Duration(currentSlot-lastSlot) * solanaBlockTime
		if lag < s.solCfg.ScanInterval {
			return false
		}
	}

	vaultAddrs := s.vaultAddresses()
	vaultSet := make(map[string]struct{}, len(vaultAddrs))
	for _, a := range vaultAddrs {
		vaultSet[a] = struct{}{}
	}

	floor := newHistoryFloor(s.solRpc.GetFirstAvailableBlock, len(vaultAddrs))
	var wg sync.WaitGroup
	for _, vaultAddr := range vaultAddrs {
		wg.Add(1)
		go func(vaultAddr string, vf *vaultFloor) {
			defer wg.Done()
			ok, numTxs := s.scanVault(vaultAddr, currentSlot, vaultSet, vf)
			s.statusMu.Lock()
			s.vaultHealthy[vaultAddr] = ok
			s.txCount += numTxs
			s.statusMu.Unlock()
		}(vaultAddr, floor.vault())
	}
	wg.Wait()

	// The scanner is healthy when it completes passes. A failing vault only
	// marks itself unhealthy (SignTx then refuses to sign from any vault).
	s.healthy.Store(true)

	s.networkFeeMu.Lock()
	shouldInitNetworkFee := !s.netFeeInit && s.txCount > 0
	s.networkFeeMu.Unlock()
	if shouldInitNetworkFee {
		s.sendNetworkFeeIfNecessary(currentSlot)
	}

	if s.exInfoDispatcher != nil {
		s.exInfoDispatcher.Process(common.SOLChain, int64(currentSlot))
	}

	if time.Since(s.lastLog) > 5*time.Second {
		s.lastLog = time.Now()
		s.statusMu.Lock()
		unhealthy := 0
		for _, ok := range s.vaultHealthy {
			if !ok {
				unhealthy++
			}
		}
		s.logger.Info().Uint64("slot", currentSlot).Int("txs", s.txCount).Int("vaults", len(vaultAddrs)).Int("unhealthy_vaults", unhealthy).Msg("scan block")
		s.txCount = 0
		s.statusMu.Unlock()
	}

	if s.m != nil && lastSlot > 0 {
		if counter := s.m.GetCounter(metrics.TotalBlockScanned); counter != nil {
			counter.Add(float64(currentSlot - lastSlot))
		}
	}
	s.setLastHeight(currentSlot)
	if err := s.db.SetScanPos(currentSlot); err != nil {
		s.logger.Error().Err(err).Msg("failed to set scan position")
	}
	return true
}

// IsVaultHealthy reports whether the last scan of the vault succeeded. A vault
// never scanned yet is not healthy.
func (s *SOLScanner) IsVaultHealthy(vaultAddr string) bool {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	return s.vaultHealthy[vaultAddr]
}

// UnhealthyVault returns the address of a scanned vault (every known ed25519
// vault key, active or retiring) whose last scan is not healthy, or "" when
// all of them are.
func (s *SOLScanner) UnhealthyVault() string {
	addrs := s.vaultAddresses()
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	for _, addr := range addrs {
		if !s.vaultHealthy[addr] {
			return addr
		}
	}
	return ""
}

func (s *SOLScanner) loadScanStatus(vaultAddr string) (blockscanner.SolanaAccountScanStatus, error) {
	s.statusMu.Lock()
	st, ok := s.vaultScanStatuses[vaultAddr]
	s.statusMu.Unlock()
	if ok {
		return st, nil
	}
	st, err := s.db.GetScanStatus(vaultAddr)
	if err != nil && !errors.Is(err, leveldb.ErrNotFound) {
		return st, err
	}
	s.statusMu.Lock()
	s.vaultScanStatuses[vaultAddr] = st
	s.statusMu.Unlock()
	return st, nil
}

// scanVault lists the vault's new signatures (newest first, bounded by the
// cursor), then fetches and observes them oldest first, at most
// MaxTxFetchPerScan per pass. The cursor moves to the newest signature
// processed; it never skips one. Any failure leaves the cursor where the last
// fully processed signature is.
//
// A listing that does not reach the cursor within MaxSignaturePages pages is
// not an error: the oldest signature reached is saved as a page checkpoint and
// the next pass lists below it. Once a listing reaches the cursor, that window
// is processed oldest first and its checkpoint popped, so a backlog of any
// size is worked through without operator action.
//
// The vault is healthy only when the pass observed everything up to
// currentSlot: no failure, no fetch budget left over and no page checkpoint.
func (s *SOLScanner) scanVault(vaultAddr string, currentSlot uint64, vaultSet map[string]struct{}, floor *vaultFloor) (bool, int) {
	// the other vaults of the pass wait for this listing before the RPC
	// history floor is read
	defer floor.listed()
	status, err := s.loadScanStatus(vaultAddr)
	if err != nil {
		s.logger.Error().Err(err).Str("vault", vaultAddr).Msg("failed to get vault scan status")
		s.event(eventScanStatusError)
		return false, 0
	}

	cursor := status.LastSignature
	minContextSlot := status.LastSlot
	s.statusMu.Lock()
	_, scannedBefore := s.initialHeight[vaultAddr]
	s.statusMu.Unlock()
	if !scannedBefore && s.cfg.StartBlockHeight > 0 && cursor == "" {
		minContextSlot = uint64(s.cfg.StartBlockHeight)
	}

	upper := ""
	if n := len(status.PageCheckpoints); n > 0 {
		upper = status.PageCheckpoints[n-1]
	}
	sigs, checkpoint, err := s.listSignatures(vaultAddr, upper, cursor, status.LastSignatureSlot, coveredSlot(status), minContextSlot, floor)
	floor.listed()
	if err != nil {
		s.logger.Error().Err(err).Str("vault", vaultAddr).Str("before", upper).Msg("failed to list vault signatures")
		var re *rpc.RPCError
		if upper != "" && errors.As(err, &re) {
			// The RPC may refuse the checkpoint itself: list from the newest
			// signature again next pass. Only listing progress is lost.
			s.event(eventCheckpointReset)
			newStatus := status
			newStatus.PageCheckpoints = nil
			s.saveScanStatus(vaultAddr, newStatus)
		}
		return false, 0
	}
	if checkpoint != "" {
		newStatus := status
		newStatus.PageCheckpoints = append(slices.Clone(status.PageCheckpoints), checkpoint)
		s.logger.Warn().Str("vault", vaultAddr).Str("checkpoint", checkpoint).Int("checkpoints", len(newStatus.PageCheckpoints)).Msg("vault signature listing exceeds the page budget, continuing below the checkpoint next scan")
		s.saveScanStatus(vaultAddr, newStatus)
		return false, 0
	}

	// oldest first
	slices.Reverse(sigs)
	budget := s.solCfg.MaxTxFetchPerScan
	truncated := len(sigs) > budget
	if truncated {
		s.event(eventTxBudget)
		s.logger.Warn().Str("vault", vaultAddr).Int("pending", len(sigs)).Int("budget", budget).Msg("vault has more signatures than the per-scan budget, continuing next scan")
		sigs = sigs[:budget]
	}

	items, err := s.fetchTxInItems(sigs, vaultSet)
	newStatus := status
	processed := 0
	var reports []pendingReport
	for i, item := range items {
		if item.err != nil {
			break
		}
		// A vault-to-vault transfer is listed, and reported, by both vaults:
		// the observer drops the second report as a duplicate, and acks it
		// with a synced save of the deck holding the first one (or once the
		// first one is posted), so this vault's cursor never moves past an
		// observation that is not durable.
		if item.txIn != nil && s.globalTxsQueue != nil {
			saved := make(chan error, 1)
			select {
			case s.globalTxsQueue <- stypes.TxIn{
				Chain:       common.SOLChain,
				TxArray:     []*stypes.TxInItem{item.txIn},
				OnDeckSaved: saved,
			}:
			case <-s.stopChan:
				return false, processed
			}
			reports = append(reports, pendingReport{sig: sigs[i].Signature, saved: saved})
		}
		newStatus.LastSignature = sigs[i].Signature
		newStatus.LastSignatureSlot = sigs[i].Slot
		processed++
	}
	// The observer saves a report to its deck after receiving it: the cursor
	// must not move past a report before then, or a restart in between loses
	// it. Without the save the cursor stays and the reports are listed again:
	// the next pass (or a new process) reports them again.
	if !s.waitOnDeckSaved(vaultAddr, reports) {
		return false, processed
	}
	windowDone := err == nil && processed == len(sigs) && !truncated
	switch {
	case windowDone && upper != "":
		// everything older than the checkpoint is processed: the next pass
		// lists the window above it (the checkpoint signature included)
		newStatus.PageCheckpoints = slices.Clone(status.PageCheckpoints[:len(status.PageCheckpoints)-1])
	case windowDone:
		// up to date as of currentSlot only when nothing is left behind
		newStatus.LastSlot = currentSlot
	}

	if !scanStatusEqual(newStatus, status) {
		if !s.saveScanStatus(vaultAddr, newStatus) {
			return false, processed
		}
	}
	if err != nil {
		s.logger.Error().Err(err).Str("vault", vaultAddr).Int("processed", processed).Msg("failed to process vault transactions, retrying next scan")
		return false, processed
	}
	s.statusMu.Lock()
	s.initialHeight[vaultAddr] = struct{}{}
	s.statusMu.Unlock()
	return windowDone && upper == "", processed
}

// pendingReport is a report queued to the observer whose deck save is not
// acked yet.
type pendingReport struct {
	sig   string
	saved chan error
}

// waitOnDeckSaved waits until the observer saved the deck holding each report
// (for a report it dropped as a duplicate: holding the earlier copy, unless
// that one is posted already) and reports whether every save succeeded. It gives up when the
// scanner stops. On a failed or unacked save the cursor stays, so the next
// pass lists the signature again and reports it again; the observer drops that
// report if it still holds the first one.
func (s *SOLScanner) waitOnDeckSaved(vaultAddr string, reports []pendingReport) bool {
	ok := true
	for _, r := range reports {
		select {
		case err := <-r.saved:
			if err != nil {
				s.logger.Error().Err(err).Str("vault", vaultAddr).Str("signature", r.sig).Msg("observer failed to save the report, vault cursor not moved")
				ok = false
			}
		case <-s.stopChan:
			return false
		}
	}
	return ok
}

// saveScanStatus writes the vault's scan status to the store, then to the
// cache. It reports whether the write succeeded.
func (s *SOLScanner) saveScanStatus(vaultAddr string, status blockscanner.SolanaAccountScanStatus) bool {
	if err := s.db.SetScanStatus(vaultAddr, status); err != nil {
		s.logger.Error().Err(err).Str("vault", vaultAddr).Msg("failed to set vault scan status")
		return false
	}
	s.statusMu.Lock()
	s.vaultScanStatuses[vaultAddr] = status
	s.statusMu.Unlock()
	return true
}

func scanStatusEqual(a, b blockscanner.SolanaAccountScanStatus) bool {
	return a.LastSignature == b.LastSignature &&
		a.LastSignatureSlot == b.LastSignatureSlot &&
		a.LastSlot == b.LastSlot &&
		slices.Equal(a.PageCheckpoints, b.PageCheckpoints)
}

// pageBudgetCheckpoint is called when MaxSignaturePages full pages were listed
// without reaching the cursor. It returns the oldest signature of the
// second-to-last page: the window above it then holds MaxSignaturePages-1 full
// pages, so listing it again later fits the budget (the last request, which
// shows the window is complete, returns an empty page).
func (s *SOLScanner) pageBudgetCheckpoint(vaultAddr string, out []rpc.SignaturesForAddressResult) string {
	s.event(eventPageBudget)
	keep := (s.solCfg.MaxSignaturePages - 1) * s.pageLimit
	if keep <= 0 || keep > len(out) {
		keep = len(out) // unreachable: MaxSignaturePages >= 2 and every page was full
	}
	s.logger.Warn().Str("vault", vaultAddr).Int("pages", s.solCfg.MaxSignaturePages).Msg("signature page budget reached before the vault cursor")
	return out[keep-1].Signature
}

// historyFloor is the RPC's history floor (getFirstAvailableBlock), read at
// most once per scan pass and shared by the vaults of the pass: the floor
// belongs to the RPC, not to a vault. It is read only once every vault of the
// pass has finished listing: the floor only rises, so a floor read after a
// listing is at least the floor that listing ran against.
type historyFloor struct {
	read   func() (uint64, error)
	listed sync.WaitGroup
	once   sync.Once
	slot   uint64
	err    error
}

func newHistoryFloor(read func() (uint64, error), vaults int) *historyFloor {
	h := &historyFloor{read: read}
	h.listed.Add(vaults)
	return h
}

// vault returns the handle of one vault of the pass.
func (h *historyFloor) vault() *vaultFloor { return &vaultFloor{h: h} }

// vaultFloor is one vault's handle on the pass's historyFloor.
type vaultFloor struct {
	h    *historyFloor
	done sync.Once
}

// listed marks the vault's listing finished. Calls after the first are no-ops.
func (v *vaultFloor) listed() { v.done.Do(v.h.listed.Done) }

// get marks the vault's listing finished, waits until every vault of the pass
// finished listing and returns the floor, reading it on the first call.
func (v *vaultFloor) get() (uint64, error) {
	v.listed()
	v.h.listed.Wait()
	v.h.once.Do(func() { v.h.slot, v.h.err = v.h.read() })
	return v.h.slot, v.h.err
}

// historyGap records that the RPC history may not reach the slot the vault is
// complete to and returns errSignatureHistoryGap: the gap stays pending (the
// cursor, saved state and page checkpoints are kept, the vault unhealthy)
// until an RPC serves the history down to that slot again.
func (s *SOLScanner) historyGap(vaultAddr string, cursorSlot uint64, reason string, err error) error {
	s.event(eventCursorGap)
	s.logger.Error().Err(err).Str("vault", vaultAddr).Uint64("cursor_slot", cursorSlot).Str("reason", reason).Msg("RPC history may not reach the vault cursor, vault unhealthy until it does")
	return errSignatureHistoryGap
}

// coveredSlot is the slot the vault's history is proven processed to: every
// signature of the vault at or below it is processed, except, when it is the
// cursor's slot, the signatures of that slot newer than the cursor.
//
//   - LastSignatureSlot: signatures are processed oldest first, so every one
//     older than the cursor is processed (the cursor's slot may still hold
//     newer, unprocessed ones);
//   - LastSlot: set to the pass's finalized slot (read before the listing)
//     only when a pass listed from the newest signature down to the cursor,
//     with no page checkpoint, and processed every signature listed, without
//     a failure or a fetch budget cut. Every signature up to that slot was in
//     that listing, and finalized slots never gain signatures, so the vault
//     has no unprocessed signature at or below LastSlot (none between the
//     cursor and LastSlot at all). A later pass only moves the cursor forward.
//
// An idle vault's cursor slot stays where its last transaction was, but
// LastSlot follows every complete pass.
func coveredSlot(status blockscanner.SolanaAccountScanStatus) uint64 {
	return max(status.LastSignatureSlot, status.LastSlot)
}

// checkHistoryFloor is called when a listing with an until-cursor ended on a
// short page. An Agave RPC before 4.0 ignores an until or before signature it
// no longer holds: the listing then ends at the first block the RPC holds
// (or, for a before signature, is empty) without an error. covered is the
// vault's coveredSlot.
//
// The listing is complete when that first block is at or below covered: it
// returned every signature at or above the first block (below the before
// bound), and every unprocessed signature of the vault is at or above covered
// (coveredSlot), so none is skipped. In particular no deposit between the old
// cursor and the first block is skipped: the vault has no signature at all
// between the cursor slot and LastSlot, and a pruned until-cursor means the
// first block is above the cursor slot, so the listing holds no signature at
// or below the cursor either (none is observed twice). A pruned page
// checkpoint is an unprocessed signature, so its slot is at or above covered
// and the first block is above covered: a gap. When the first block is above
// covered, or unknown, it is a history gap.
func (s *SOLScanner) checkHistoryFloor(vaultAddr string, floor *vaultFloor, cursorSlot, covered uint64) error {
	first, err := floor.get()
	switch {
	case err != nil:
		return s.historyGap(vaultAddr, cursorSlot, "RPC history floor unknown", err)
	case covered == 0:
		return s.historyGap(vaultAddr, cursorSlot, "cursor slot unknown", nil)
	case first > covered:
		return s.historyGap(vaultAddr, cursorSlot, fmt.Sprintf("RPC history starts at slot %d, above the slot %d the vault is complete to", first, covered), nil)
	default:
		return nil
	}
}

// listSignatures returns the vault's signatures newer than cursor and older
// than upper ("" for the newest), newest first. When MaxSignaturePages pages
// do not reach the cursor it returns no signatures and a page checkpoint
// instead. A listing that ends on a short page is complete only when the RPC
// history still reaches the slot the vault is complete to (covered, see
// checkHistoryFloor). When the RPC no longer knows the cursor (e.g. -32020
// after its history was pruned), it pages back to the cursor's slot instead,
// never resetting to the tip; a history that ends above covered is an error
// (errSignatureHistoryGap).
func (s *SOLScanner) listSignatures(vaultAddr, upper, cursor string, cursorSlot, covered, minContextSlot uint64, floor *vaultFloor) ([]rpc.SignaturesForAddressResult, string, error) {
	var out []rpc.SignaturesForAddressResult
	before := upper
	for page := 0; page < s.solCfg.MaxSignaturePages; page++ {
		params := rpc.GetSignaturesForAddressUntilParams{
			Commitment: "finalized",
			Before:     before,
			Until:      cursor,
			Limit:      s.pageLimit,
		}
		// minContextSlot only without an until-cursor: with a cursor an idle
		// vault's context can exceed the cursor's slot and the RPC errors.
		if cursor == "" {
			params.MinContextSlot = minContextSlot
		}
		res, err := s.solRpc.GetSignaturesForAddressUntil(vaultAddr, params)
		if err != nil {
			var re *rpc.RPCError
			switch {
			case cursor != "" && cursorSlot > 0 && errors.As(err, &re):
				s.event(eventCursorRecovery)
				s.logger.Warn().Err(err).Str("vault", vaultAddr).Uint64("cursor_slot", cursorSlot).Msg("RPC rejected the signature cursor, listing back to the cursor slot")
				return s.listSignaturesToSlot(vaultAddr, upper, cursor, cursorSlot, covered, floor)
			case cursor != "" && rpc.IsFilterTransactionNotFound(err):
				// the RPC no longer holds the cursor and its slot is unknown
				return nil, "", s.historyGap(vaultAddr, cursorSlot, "RPC does not hold the cursor", err)
			}
			s.event(eventSignatureError)
			return nil, "", err
		}
		out = append(out, res...)
		if len(res) < s.pageLimit {
			if cursor != "" {
				if err := s.checkHistoryFloor(vaultAddr, floor, cursorSlot, covered); err != nil {
					return nil, "", err
				}
			}
			return out, "", nil
		}
		before = res[len(res)-1].Signature
	}
	return nil, s.pageBudgetCheckpoint(vaultAddr, out), nil
}

// listSignaturesToSlot pages newest to oldest (below upper) without an
// until-cursor and keeps the signatures at or above cursorSlot (except the
// cursor itself). Signatures of the cursor's slot may be observed again
// (harmless duplicates). Like listSignatures, it returns a page checkpoint
// when the budget runs out first. A listing that ends on a short page above
// cursorSlot (the RPC history ends there) is complete only when the RPC's
// first available block is at or below covered (checkHistoryFloor: an idle
// vault whose last transaction was pruned has nothing unprocessed below
// covered). When that block is above covered or unknown, or the RPC no longer
// holds the page checkpoint (-32020; it is newer than the cursor), it returns
// errSignatureHistoryGap (see historyGap).
func (s *SOLScanner) listSignaturesToSlot(vaultAddr, upper, cursor string, cursorSlot, covered uint64, floor *vaultFloor) ([]rpc.SignaturesForAddressResult, string, error) {
	var out []rpc.SignaturesForAddressResult
	before := upper
	for page := 0; page < s.solCfg.MaxSignaturePages; page++ {
		res, err := s.solRpc.GetSignaturesForAddressUntil(vaultAddr, rpc.GetSignaturesForAddressUntilParams{
			Commitment: "finalized",
			Before:     before,
			Limit:      s.pageLimit,
		})
		if err != nil {
			if rpc.IsFilterTransactionNotFound(err) {
				return nil, "", s.historyGap(vaultAddr, cursorSlot, "RPC does not hold the page checkpoint", err)
			}
			s.event(eventSignatureError)
			return nil, "", err
		}
		reached := false
		for _, r := range res {
			if r.Slot < cursorSlot || r.Signature == cursor {
				reached = true
				if r.Slot < cursorSlot {
					break
				}
				continue
			}
			out = append(out, r)
		}
		if reached {
			return out, "", nil
		}
		if len(res) < s.pageLimit {
			// The RPC history ends above the cursor slot: complete only when
			// it still reaches the slot the vault is complete to.
			if err := s.checkHistoryFloor(vaultAddr, floor, cursorSlot, covered); err != nil {
				return nil, "", err
			}
			return out, "", nil
		}
		before = res[len(res)-1].Signature
	}
	return nil, s.pageBudgetCheckpoint(vaultAddr, out), nil
}

type fetchedItem struct {
	txIn *stypes.TxInItem
	err  error
}

// fetchTxInItems fetches the transactions of sigs (oldest first) concurrently
// and returns one result per signature, in order. Errored signatures are
// fetched as well (a failed vault transaction still burned its fee). A null
// transaction is an error: it is retried, never dropped.
func (s *SOLScanner) fetchTxInItems(sigs []rpc.SignaturesForAddressResult, vaultSet map[string]struct{}) ([]fetchedItem, error) {
	items := make([]fetchedItem, len(sigs))
	var eg errgroup.Group
	eg.SetLimit(maxConcurrentTxQueries)
	for i := range sigs {
		i := i
		sig := sigs[i]
		// Failed transactions are fetched too: one a vault signed burned its
		// fee (getTxInItem reports it), any other is dropped there.
		eg.Go(func() error {
			tx, err := s.solRpc.GetTransaction(sig.Signature)
			if err != nil {
				if rpc.IsUnsupportedTransactionVersion(err) {
					// The RPC cannot return it in any format the scanner parses,
					// so it can never be credited. Retrying would hold the
					// vault's cursor (and its signing) forever.
					s.event(eventUnsupportedTxVersion)
					s.logger.Error().Err(err).Str("signature", sig.Signature).Msg("transaction version not supported, skipping it")
					return nil
				}
				if errors.Is(err, rpc.ErrTransactionNotFound) || errors.Is(err, rpc.ErrTransactionMetaMissing) {
					s.event(eventNullTransaction)
				} else {
					s.event(eventTxFetchError)
				}
				items[i].err = fmt.Errorf("failed to get transaction %s: %w", sig.Signature, err)
				return items[i].err
			}
			items[i].txIn = s.getTxInItem(tx, sig.Slot, vaultSet)
			return nil
		})
	}
	err := eg.Wait()
	return items, err
}

// --------------------------------- network fee ---------------------------------

// checkRecentBlocksAndUpdateNetworkFee samples the fees of the blocks before
// slot (rounded by the caller, so every node samples the same blocks).
func (s *SOLScanner) checkRecentBlocksAndUpdateNetworkFee(slot uint64) error {
	defer s.sendNetworkFeeIfNecessary(slot)

	numTxs := 0
	var firstSlot uint64
	if slot > s.solCfg.FeeSampleSlots {
		firstSlot = slot - s.solCfg.FeeSampleSlots
	}
	blocks, err := s.solRpc.GetBlockHeights(firstSlot, slot)
	if err != nil {
		return fmt.Errorf("failed to get confirmed blocks: %w", err)
	}
	slices.Reverse(blocks)
	for _, b := range blocks {
		block, err := s.solRpc.GetBlock(b)
		if err != nil {
			return fmt.Errorf("failed to get block %d: %w", b, err)
		}
		if block == nil {
			continue
		}
		numTxs += s.calculateFeeRatesFromTransactions(block.Transactions)
		if numTxs > s.cfg.GasCacheBlocks {
			break
		}
	}
	if numTxs < s.cfg.GasCacheBlocks {
		return fmt.Errorf("not enough transactions")
	}
	return nil
}

// GetHeight returns the current finalized slot.
func (s *SOLScanner) GetHeight() (int64, error) {
	height, err := s.solRpc.GetSlot()
	if err != nil {
		return -1, err
	}
	return int64(height), nil
}

func (s *SOLScanner) getLastHeight() uint64 {
	s.lastHeightMu.RLock()
	defer s.lastHeightMu.RUnlock()
	return s.lastHeight
}

func (s *SOLScanner) setLastHeight(height uint64) {
	s.lastHeightMu.Lock()
	defer s.lastHeightMu.Unlock()
	s.lastHeight = height
}

// ScanHeight returns the last scanned slot.
func (s *SOLScanner) ScanHeight() (int64, error) {
	if lastHeight := s.getLastHeight(); lastHeight > 0 {
		return int64(lastHeight), nil
	}
	lastSlot, err := s.db.GetScanPos()
	if err != nil && !errors.Is(err, leveldb.ErrNotFound) {
		return -1, err
	}
	return int64(lastSlot), nil
}

// IsHealthy reports whether the last scan pass completed.
func (s *SOLScanner) IsHealthy() bool {
	return s.healthy.Load()
}

func (s *SOLScanner) sendNetworkFeeIfNecessary(height uint64) {
	roundedFeeRate, post := func() (uint64, bool) {
		s.networkFeeMu.Lock()
		defer s.networkFeeMu.Unlock()
		if len(s.feeRateCache) == 0 {
			return 0, false
		}
		if len(s.feeRateCache) < s.cfg.GasCacheBlocks && s.netFeeInit {
			return 0, false
		}
		medianFeeRate := calculateMedian(s.feeRateCache)
		resolution := uint64(s.cfg.GasPriceResolution)
		if resolution == 0 {
			resolution = 1
		}
		rounded := ((medianFeeRate + (resolution / 2)) / resolution) * resolution
		if len(s.feeRateCache) > s.cfg.GasCacheBlocks {
			s.feeRateCache = s.feeRateCache[(len(s.feeRateCache) - s.cfg.GasCacheBlocks):]
		}
		if rounded == 0 {
			return 0, false
		}
		s.netFeeInit = true
		if rounded == s.lastFeeRate.Load() {
			return 0, false
		}
		return rounded, true
	}()
	if !post {
		return
	}
	// PostNetworkFee refuses chains not activated on MAYAChain.
	txID, err := s.bridge.PostNetworkFee(int64(height), common.SOLChain, 1, roundedFeeRate)
	if err != nil {
		s.logger.Error().Err(err).Msg("failed to post SOL network fee")
		return
	}
	s.lastFeeRate.Store(roundedFeeRate)
	s.logger.Info().Uint64("fee", roundedFeeRate).Uint64("height", height).Stringer("txid", txID).Msg("sent network fee to MAYAChain")
}

// calculateMedian returns the median of a copy of arr.
func calculateMedian(arr []uint64) uint64 {
	sorted := make([]uint64, len(arr))
	copy(sorted, arr)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 0 {
		return (sorted[n/2-1] + sorted[n/2]) / 2
	}
	return sorted[n/2]
}

// calculateFeeRatesFromTransactions samples the fee per signature of every
// successful transaction of a block.
func (s *SOLScanner) calculateFeeRatesFromTransactions(transactions []*rpc.TransactionResult) int {
	txFeeRates := []uint64{}
	for _, txn := range transactions {
		if txn == nil || txn.Meta == nil || len(txn.Transaction.Signatures) == 0 || txn.Meta.Fee == 0 {
			continue
		}
		if txn.Meta.Err != nil {
			continue
		}
		feeRate := txn.Meta.Fee / uint64(len(txn.Transaction.Signatures))
		if feeRate < baseFeePerSigLamports {
			feeRate = baseFeePerSigLamports
		}
		txFeeRates = append(txFeeRates, feeRate)
	}

	s.networkFeeMu.Lock()
	defer s.networkFeeMu.Unlock()
	switch {
	case len(txFeeRates) == 1:
		s.feeRateCache = append(s.feeRateCache, txFeeRates[0])
	case len(txFeeRates) > 1:
		s.feeRateCache = append(s.feeRateCache, calculateMedian(txFeeRates))
	default:
		s.feeRateCache = append(s.feeRateCache, baseFeePerSigLamports)
	}
	return len(txFeeRates)
}

// --------------------------------- extraction ---------------------------------

// systemTransfer is a decoded top-level System program Transfer.
type systemTransfer struct {
	from, to    string
	lamports    uint64
	numAccounts int
}

// decodeSystemTransfer decodes a System Transfer instruction: exactly 12 bytes,
// u32 little-endian discriminator 2, u64 little-endian lamports. Anything else
// (TransferWithSeed, CreateAccount, nonce instructions, ...) is not a transfer.
func decodeSystemTransfer(data []byte) (uint64, bool) {
	if len(data) != systemTransferDataLen {
		return 0, false
	}
	if binary.LittleEndian.Uint32(data[0:4]) != systemTransferDiscriminator {
		return 0, false
	}
	return binary.LittleEndian.Uint64(data[4:12]), true
}

// getTxInItem returns the observation of a transaction, or nil.
//
// A vault transaction is one where a vault is a required signer or loses
// lamports (meta pre/post balances, loaded addresses included); a vault named
// in an instruction alone does not make one (anybody can do that). It is
// always observed, failed or not:
//   - a successful canonical outbound (canonicalOutbound: the only shape the
//     MAYA signer builds) is reported as that transfer, with its memo and
//     without the dust filter;
//   - anything else (a failed outbound, extra or hidden transfers, CPI,
//     CreateAccount, Assign, priority fees, ...) is reported as a vault spend
//     of everything the vault lost (vaultSpendItem), which MAYAChain slashes.
//
// A vault transaction is never credited as an inbound. Any other transaction
// is an inbound candidate (validation/sol.md S1, S4, S9, S38, S39, D12):
//   - it must have succeeded;
//   - it must not hold a System Transfer from a vault (such a transfer needs
//     the vault's signature: the transaction is inconsistent and dropped);
//   - only top-level instructions count; inner instructions (CPI) are ignored;
//   - the amount is the System Transfer instruction's lamports, never a
//     balance delta;
//   - exactly one System Transfer must have a known vault address (exact,
//     case-sensitive comparison) as recipient; transfers that touch no vault
//     (e.g. tips) are ignored; more than one is rejected;
//   - the memo is the data of exactly one Memo (v1 or v2) instruction; none,
//     several, an undecodable or too long memo give an empty memo (refund);
//   - amounts below the dust threshold are ignored.
func (s *SOLScanner) getTxInItem(txn *rpc.TransactionResult, slot uint64, vaultSet map[string]struct{}) *stypes.TxInItem {
	if txn == nil || txn.Meta == nil || len(txn.Transaction.Signatures) == 0 {
		return nil
	}
	txID := txn.Transaction.Signatures[0]
	if !common.IsSOLTxSignature(txID) {
		s.logger.Error().Str("txID", txID).Msg("transaction signature is not a 64-byte base58 value")
		return nil
	}
	if slot == 0 {
		slot = txn.Slot
	}

	accounts := txn.Transaction.ResolvedAccounts(txn.Meta.LoadedAddresses)
	accountKeyAt := func(i int) (string, bool) {
		if i < 0 || i >= len(accounts) || accounts[i] == "" {
			return "", false
		}
		return accounts[i], true
	}
	isVault := func(addr string) bool {
		_, ok := vaultSet[addr]
		return ok
	}

	tl := decodeTopLevel(txn, accountKeyAt)
	vt := analyzeVaultTx(txn, accounts, isVault)
	if vt.isVaultTx() {
		t, canonical := canonicalOutbound(txn, accounts, vt, tl)
		if !canonical || txn.Meta.Err != nil {
			return s.vaultSpendItem(txn, txID, slot, accounts, vt, canonical, isVault)
		}
		// an outbound is observed whatever its amount: no dust filter
		return s.transferItem(txn, txID, slot, t, s.observedMemo(tl))
	}
	if txn.Meta.Err != nil {
		// a failed transaction moved nothing but its fee, paid by a non-vault
		s.event(eventErroredSigSkipped)
		return nil
	}

	var transfers []systemTransfer
	for _, t := range tl.transfers {
		if isVault(t.from) {
			// a System Transfer from a vault needs its signature
			s.event(eventUnsignedVaultTransfer)
			s.logger.Error().Str("txID", txID).Str("vault", t.from).Msg("dropped transaction with a transfer from a vault that did not sign it")
			return nil
		}
		if !isVault(t.to) {
			continue // e.g. a priority tip; never credited
		}
		transfers = append(transfers, t)
	}
	if len(transfers) == 0 {
		return nil
	}
	if len(transfers) > 1 {
		s.event(eventMultiTransfer)
		s.logger.Warn().Str("txID", txID).Int("transfers", len(transfers)).Msg("rejected transaction with more than one transfer touching a vault")
		return nil
	}
	t := transfers[0]
	if t.lamports == 0 || t.from == t.to {
		return nil
	}
	memo := s.observedMemo(tl)
	if amount := convertLamportsToMayachain(t.lamports); amount.LT(common.SOLChain.DustThreshold()) {
		s.logger.Debug().Str("txID", txID).Stringer("amount", amount).Msg("transfer amount below dust threshold")
		return nil
	}
	return s.transferItem(txn, txID, slot, t, memo)
}

// observedMemo applies the memo rules: exactly one valid Memo instruction
// within the memo limits, else an empty memo.
func (s *SOLScanner) observedMemo(tl topLevel) string {
	switch {
	case tl.memos == 0:
		return ""
	case tl.memos > 1:
		s.event(eventMultipleMemos)
		return ""
	case !tl.memoValid:
		s.event(eventBadMemo)
		return ""
	case len(tl.memo) > common.SOLChain.MaxMemoLength(common.NoAddress) || len(tl.memo) > constants.MaxMayaMemoSize:
		s.event(eventMemoTooLong)
		return ""
	}
	return tl.memo
}

// transferItem reports a System Transfer with the transaction fee as gas.
func (s *SOLScanner) transferItem(txn *rpc.TransactionResult, txID string, slot uint64, t systemTransfer, memo string) *stypes.TxInItem {
	solCoin := common.NewCoin(common.SOLAsset, convertLamportsToMayachain(t.lamports))
	solCoin.Decimals = 9
	gasCoin := common.NewCoin(common.SOLAsset, convertLamportsToMayachain(txn.Meta.Fee))
	gasCoin.Decimals = 9
	return &stypes.TxInItem{
		BlockHeight: int64(slot),
		Tx:          txID,
		Memo:        memo,
		Sender:      t.from,
		To:          t.to,
		Coins:       common.Coins{solCoin},
		Gas:         common.Gas{gasCoin},
	}
}

// convertLamportsToMayachain converts lamports (1e9) to 1e8 units, rounding
// down (in the vault's favour).
func convertLamportsToMayachain(lamports uint64) cosmos.Uint {
	v := new(big.Int).SetUint64(lamports)
	return cosmos.NewUintFromBigInt(v.Quo(v, big.NewInt(10)))
}
