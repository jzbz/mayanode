package exinfo

import (
	"encoding/json"
	"fmt"
	"math/big"
	"sync/atomic"

	"github.com/rs/zerolog/log"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type solvencyReporter struct {
	baseReporter
	lastSolvencyCheckHeight atomic.Int64
}

func newSolvencyReporter(client ChainClient, mayachainBridge MayachainBridge) *solvencyReporter {
	logger := log.Logger.With().Str("module", "solvency_reporter").Str("chain", string(client.GetChain())).Logger()
	return &solvencyReporter{
		baseReporter: baseReporter{
			logger:          logger,
			client:          client,
			mayachainBridge: mayachainBridge,
		},
	}
}

func (r *solvencyReporter) String() string {
	return "solvency_reporter"
}

func (r *solvencyReporter) getLastSolvencyCheckHeight() int64 {
	return r.lastSolvencyCheckHeight.Load()
}

func (r *solvencyReporter) setLastSolvencyCheckHeight(height int64) {
	r.lastSolvencyCheckHeight.Store(height)
}

func (r *solvencyReporter) Collect(from triggeredFrom, height int64) (ExInfoBatch, error) {
	chain := r.client.GetChain()
	// report insolvent asgard vaults,
	// or else the runner can report all if the chain is halted and all are solvent
	currentGasFee := r.client.GetGasEstimateForSolvency()
	if r.requiresNonZeroGas() && currentGasFee.IsZero() {
		return nil, fmt.Errorf("solvency gas estimate is unavailable for %s", chain)
	}
	asgardVaults, err := r.mayachainBridge.GetAsgards()
	if err != nil {
		return nil, fmt.Errorf("fail to get asgards: %w", err)
	}
	if height <= 0 {
		return nil, fmt.Errorf("invalid exinfo height: %d", height)
	}

	// Only vaults funded on this chain participate in its solvency decision.
	// This prevents unrelated Asgards from blocking the all-solvent unhalt path.
	chainVaults := make(types.Vaults, 0, len(asgardVaults))
	for _, asgard := range asgardVaults {
		if asgard.HasFundsForChain(chain) {
			chainVaults = append(chainVaults, asgard)
		}
	}

	msgs := make(ExInfoBatch, 0, len(chainVaults))
	solventMsgs := make(ExInfoBatch, 0, len(chainVaults))
	processedVaults := 0
	hasFailure := false
	reportHeight, ok := r.reportHeight(height)
	if !ok {
		return nil, fmt.Errorf("invalid exinfo height after cadence normalization: %d", height)
	}
	queryHeight := big.NewInt(reportHeight)
	if r.client.GetChain().Equals(common.ADAChain) || r.client.GetChain().Equals(common.SOLChain) || r.client.GetChain().Equals(common.DCRChain) {
		// Cardano and Decred balance lookups are against the current consensus UTXO
		// set; Solana balances are read at the latest finalized slot
		queryHeight = nil
	}
	for _, asgard := range chainVaults {
		var acct common.Account
		acct, err = r.client.GetVaultAccount(asgard, queryHeight)
		if err != nil {
			hasFailure = true
			r.logger.Err(err).Stringer("vault", asgard.PubKey).Msg("fail to get vault-scoped account balance")
			continue
		}
		// TODO: Remove in the first release after 1.136.0 is active (see solvencyAllowances).
		// the report and the local check below both use the same coins; the
		// allowance leaves a known slack, accepted until 1.136.0 (see
		// solvencyAllowances for the decision and the alternatives)
		acct.Coins, err = r.withSolvencyAllowance(asgard.PubKey, acct.Coins)
		if err != nil {
			hasFailure = true
			r.logger.Err(err).Stringer("vault", asgard.PubKey).Msg("not reporting the vault")
			continue
		}

		var exInfo ExInfo
		exInfo, err = r.createExInfo(asgard.PubKey, acct.Coins, reportHeight)
		if err != nil {
			hasFailure = true
			r.logger.Err(err).Stringer("chain", chain).Msg("fail to create exinfo")
			continue
		}
		processedVaults++
		if r.isVaultSolvent(acct, asgard, currentGasFee) {
			solventMsgs = append(solventMsgs, exInfo) // Solvent-vault message
		} else {
			msgs = append(msgs, exInfo) // Insolvent-vault message
		}
	}

	// Only if the runner is checking while the block scanner is unhealthy
	// (e.g. solvency-halted) and all vaults are solvent,
	// report that all the vaults are solvent.
	// If there are any insolvent vaults, report only them.
	// Not reporting both solvent and insolvent vaults is to avoid noise (spam):
	// Reporting both could halt-and-unhalt SolvencyHalt in the same MAYA block
	// (resetting its height), plus making it harder to know at a glance from solvency reports which vaults were insolvent.
	//
	// Note: only report "all solvent" when every vault was successfully checked,
	// to avoid clearing a solvency halt on partial data.
	solvent := false
	// An empty chain-vault set is incomplete: it must not consume the cadence window.
	allVaultsProcessed := len(chainVaults) > 0 && processedVaults == len(chainVaults)
	if from == fromRunner &&
		!r.client.IsBlockScannerHealthy() &&
		allVaultsProcessed &&
		len(solventMsgs) == processedVaults {
		msgs = solventMsgs
		solvent = true
	}

	for i := range msgs {
		r.logger.Info().
			Stringer("asgard_exinfo", msgs[i]).
			Bool("solvent", solvent).
			Msg("reporting solvency")
	}

	// A partial check with progress advances once so a persistent bad vault does
	// not cause every healthy vault to be queried on every eligible block. Empty
	// and all-failed checks remain retryable in the current cadence bucket.
	partialFailureWithProgress := processedVaults > 0 && hasFailure
	if allVaultsProcessed || partialFailureWithProgress {
		r.setLastSolvencyCheckHeight(reportHeight)
	}

	return msgs, nil
}

// reportHeight maps a raw chain height to the shared solvency cadence boundary.
// Validators sampling different tips in the same bucket must query and report the
// same height, otherwise the height-dependent MsgSolvency ID fragments consensus.
func (r *solvencyReporter) reportHeight(height int64) (int64, bool) {
	blocks := r.solvencyBlocks()
	if blocks <= 0 || height <= 0 {
		return 0, false
	}

	reportHeight := (height / blocks) * blocks
	return reportHeight, reportHeight > 0
}

// ShouldResolveHeight rejects inactive runner work before querying the chain tip.
func (r *solvencyReporter) ShouldResolveHeight(from triggeredFrom) bool {
	return from != fromRunner || r.shouldReportFromRunner()
}

// ShouldReport decides whether this trigger should collect Maya solvency ExInfo.
func (r *solvencyReporter) ShouldReport(from triggeredFrom, rawHeight int64) bool {
	if rawHeight <= 0 {
		r.logger.Warn().
			Stringer("from", from).
			Int64("height", rawHeight).
			Msg("skip solvency exinfo report: invalid raw height")
		return false
	}
	if from == fromRunner && !r.shouldReportFromRunner() {
		return false
	}
	// when block scanner is not healthy, only report from runner
	isHealthy := r.client.IsBlockScannerHealthy()
	if !isHealthy && from == fromBlockScanner {
		return false
	}
	if !r.shouldReportAtHeight(rawHeight) {
		return false
	}
	if r.requiresNonZeroGas() && r.client.GetGasEstimateForSolvency().IsZero() {
		// Block time on Cosmos-based chains generally hovers around 6 seconds (10
		// blocks/min). Since the last fee is used as a buffer we also want to ensure that is
		// non-zero (enough blocks have been seen) before checking insolvency to avoid false
		// positives.
		return false
	}
	if from == fromBlockScanner {
		chainHeight, err := r.client.GetHeight()
		if err != nil {
			r.logger.Err(err).Msg("fail to get chain height")
			return false
		}
		// Skip reports whose scanner height is too far behind the external-chain tip.
		if chainHeight-rawHeight > r.client.GetConfig().BlockScanner.ObservationFlexibilityBlocks {
			return false
		}
	}

	return true
}

// requiresNonZeroGas returns true for chains that must wait until fee/gas
// estimation is initialized before solvency checks are meaningful.
func (r *solvencyReporter) requiresNonZeroGas() bool {
	switch r.client.GetChain() {
	case common.THORChain, common.KUJIChain, common.TRONChain:
		// TRON: the fee is unknown until the first fee update after start-up
		return true
	default:
		return false
	}
}

// shouldReportAtHeight reports once a raw trigger height maps to a later
// canonical cadence boundary than the last completed report.
func (r *solvencyReporter) shouldReportAtHeight(height int64) bool {
	reportHeight, ok := r.reportHeight(height)
	if !ok {
		return false
	}
	return reportHeight > r.getLastSolvencyCheckHeight()
}

// solvencyBlocks returns the effective cadence interval for the current chain.
// It prefers the configured `solvency_blocks` value when present and otherwise
// falls back to the legacy per-chain defaults.
func (r *solvencyReporter) solvencyBlocks() int64 {
	solvencyBlocks := r.client.GetConfig().SolvencyBlocks
	if solvencyBlocks > 0 {
		return solvencyBlocks
	}

	switch r.client.GetChain() {
	case common.BNBChain:
		return 900
	case common.ETHChain:
		return 20
	case common.THORChain, common.KUJIChain, common.ZECChain:
		return 10
	case common.XRDChain:
		return 1000
	case common.DASHChain, common.ADAChain:
		return 5
	case common.BTCChain, common.BCHChain, common.DCRChain:
		return 2
	default:
		return 1
	}
}

// shouldReportFromRunner gates runner-triggered reporting by the active Mimir halt state.
// The runner only takes over once MAYAChain considers a halt active, because the
// block scanner pauses on active chain/solvency halts. Manual Halt<Chain>Chain == 1
// is excluded to avoid auto-unhalt/reporting during an explicit operator halt.
func (r *solvencyReporter) shouldReportFromRunner() bool {
	var err error
	var haltHeight, solvencyHaltHeight int64

	// check whether the chain is halted via mimir or not
	mimir := fmt.Sprintf("Halt%sChain", r.client.GetChain())
	haltHeight, err = r.mayachainBridge.GetMimir(mimir)
	if err != nil {
		r.logger.Err(err).Msgf("fail to get mimir '%s'", mimir)
		return false
	}

	// check whether the chain is halted via solvency check
	mimir = fmt.Sprintf("SolvencyHalt%sChain", r.client.GetChain())
	solvencyHaltHeight, err = r.mayachainBridge.GetMimir(mimir)
	if err != nil {
		r.logger.Err(err).Msgf("fail to get mimir '%s'", mimir)
		return false
	}

	// Manual halt `== 1` is an explicit operator pause; do not auto-report from the runner.
	// If neither halt type is configured, the block scanner remains responsible for reporting.
	if haltHeight <= 1 && solvencyHaltHeight <= 0 {
		return false
	}

	mayaHeight, err := r.mayachainBridge.GetBlockHeight()
	if err != nil {
		r.logger.Err(err).Msg("fail to get mayachain block height")
		return false
	}

	// Case 2: a solvency halt is active, so runner should triggered reporting
	if solvencyHaltHeight > 0 && mayaHeight >= solvencyHaltHeight {
		return true
	}
	// Case 3: no solvency halt is active, but a regular chain halt is active
	if haltHeight > 1 && mayaHeight >= haltHeight {
		return true
	}
	return false
}

// isVaultSolvent checks whether the chain-specific portion of the vault is solvent.
// Vaults contain assets for all chains, so filter to the caller's chain before comparing
// the account balances.
func (r *solvencyReporter) isVaultSolvent(account common.Account, vault types.Vault, currentGasFee cosmos.Uint) bool {
	chain := r.client.GetChain()

	// mayanode allow 10x of MaxGas as the gap
	currentGasFee10x := currentGasFee.MulUint64(10)

	// Compare against vault expectations (treat absent wallet asset as zero).
	// This common reporter iterates vault coins (chain-filtered), so a vault
	// asset missing from the wallet is treated as insolvent.
	for _, asgardCoin := range vault.Coins {
		// Ignore assets from other chains
		if !asgardCoin.Asset.Chain.Equals(chain) {
			continue
		}

		walletAmt := cosmos.ZeroUint()
		walletCoin := account.Coins.GetCoin(asgardCoin.Asset)
		if walletCoin.IsEmpty() {
			r.logger.Info().Stringer("asset", asgardCoin.Asset).Stringer("amount", asgardCoin.Amount).Msg("asset exist in vault , but not in wallet, insolvent")
		} else {
			walletAmt = walletCoin.Amount
		}
		if walletAmt.GTE(asgardCoin.Amount) {
			continue
		}
		gap := asgardCoin.Amount.Sub(walletAmt)
		if asgardCoin.Asset.IsGasAsset() && gap.LT(currentGasFee10x) {
			continue
		}
		r.logger.Info().
			Stringer("chain", chain).
			Stringer("asset", asgardCoin.Asset).
			Stringer("asgard_amount", asgardCoin.Amount).
			Stringer("wallet_amount", walletAmt).
			Stringer("gap", gap).
			Msg("insolvency detected")
		return false
	}
	r.logger.Debug().
		Stringer("chain", chain).
		Stringer("vault", vault.Coins).
		Stringer("wallet", account.Coins).
		Stringer("currentGasFee10x", currentGasFee10x).
		Msg("vault is solvent")
	return true
}

func (r *solvencyReporter) createExInfo(pubKey common.PubKey, coins common.Coins, height int64) (ExInfo, error) {
	exInfoSolvency := types.ExInfoSolvency{
		PubKey: pubKey,
		Coins:  coins,
	}
	buf, err := json.Marshal(exInfoSolvency)
	if err != nil {
		return ExInfo{}, fmt.Errorf("fail to marshal solvency exinfo to json: %w", err)
	}

	exInfo := ExInfo{
		Height:   height,
		ReasonID: types.SolvencyExInfoReasonID,
		Chain:    r.client.GetChain(),
		Data:     string(buf),
	}
	return exInfo, nil
}
