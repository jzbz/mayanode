package mayachain

// manager_store_v133_shared.go — untagged. Shared v133 CACAO recovery flow
// consumed by BOTH mainnet (manager_store_chaosnet_v133.go) and regtest
// (manager_store_regtest.go). Bitol !853 review !28 asked that the regtest
// exercise the ACTUAL recovery code path, not a hand-rolled scaled twin
// that could silently diverge from what mainnet ships. This file is the
// answer: one S0-S9 body, parameterised for env-specific inputs.
//
// Aaluxx's share model, Itz-ratified 2026-09-25. See v133_pinned_cuts.go
// for the pinned per-pool table and the off-chain calc that produced it.
//
// FAIL-HARD SEMANTICS on the mainnet build tag: any non-nil return
// propagates to os.Exit(10) on every validator via the dispatcher. Design
// this function as atomic-or-nothing; every fmt.Errorf is a chain-brick
// trigger. The regtest twin traps early via ParamsForRegtest returning nil
// on unseeded state (unrelated regression suite).

import (
	"fmt"
	"strconv"
	"strings"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

// V133MigrationParams parameterises migrateStoreV133WithParams. Populated
// with mainnet constants by chaosnet's shim; populated with regtest-scaled
// values by the regtest fixture. Any field required by the shared body but
// left zero-valued is treated as a fail-hard.
type V133MigrationParams struct {
	// Pools is the full deterministic list of pool assets whose
	// BalanceCacao + PendingInboundCacao must reconcile against the
	// AsgardName bank balance at S9. Mainnet: the 27 surviving pools (25
	// Available + 2 Staged with pending). Regtest: the seeded fixture pools.
	Pools []string

	// ModelledPools is the pinned per-pool cut table. Under Aaluxx's model,
	// each entry names a pool to which specific CACAO/asset deltas apply at
	// S5. Empty for regtest scaled runs — see SkipModelledCutApply.
	ModelledPools []V133PoolCut

	// SkipModelledCutApply, when true, causes S5 to log the intended cuts
	// but not apply them (and S5b's physical burn to be skipped too). Used
	// by the regtest fixture where genesis balances do not match mainnet
	// pins; the scaled twin still exercises S0/S1/S2/S3/S4/S6/S7/S8/S8b/S9
	// primitives even without the cut/burn step.
	SkipModelledCutApply bool

	// ExpectedStagedPools lists pools that must be Staged with
	// BalanceCacao == BalanceAsset == 0 at execution height. A drift here
	// means the offline classification is stale — fail-hard rather than
	// silently apply snapshot-baked cuts to a pool no longer at zero.
	ExpectedStagedPools map[string]bool

	// TradeAssets is the deterministic list of attacker trade-account
	// assets zeroed in S3.
	TradeAssets []string

	// ARBLinkAsset is the retiring ARB.LINK pool asset string. Under
	// Aaluxx's model this pool is REMOVED (not merely Suspended) and its
	// BalanceCacao physically burned alongside the 30M sweep.
	ARBLinkAsset string

	// AttackerAddr / HonestLPAddr are bech32 addresses (mainnet: maya1...;
	// regtest: tmaya1...).
	AttackerAddr string
	HonestLPAddr string

	// TreasuryAddr is the maya-bech32 destination for CACAO make-good and,
	// if ScheduleAssetOutbounds is enabled, per-chain asset outbounds. Must
	// be lowercase bech32. Mainnet uses OverSolvencyAddress from !857
	// (constants_current.go); regtest uses a tmaya1 test address.
	TreasuryAddr string

	// Burn30MBase is the total CACAO to burn physically from AsgardName in
	// S5b in addition to LinkBCBurn. Mainnet: V133Burn30MBase (30M CACAO).
	// Regtest: scaled to match the fixture's ModelledPools deltas, or 0 if
	// SkipModelledCutApply is set.
	Burn30MBase uint64

	// LinkBCBurn is the ARB.LINK pool's halt-snapshot BalanceCacao. Burned
	// from AsgardName in S4 (aggregated into the S5b physical-burn step to
	// avoid two round-trips). Mainnet: V133LinkBCBurn. Regtest: the seeded
	// ARB.LINK pool's BalanceCacao (or 0 if the fixture zeroes it before
	// migration).
	LinkBCBurn uint64

	// LinkBAStays is the ARB.LINK pool's halt-snapshot BalanceAsset. Not
	// used at runtime under the final ruling (Itz 2026-09-26: asset stays
	// in vault as over-solvency, swept via !857); retained so the log line
	// names the exact balance an operator will find in the ARB vault
	// post-migration.
	LinkBAStays uint64

	// ScheduleAssetOutbounds is retained as a kill-switch but LOCKED FALSE
	// on mainnet under Itz's final decision (2026-09-26): the non-CACAO
	// excess left in Asgard vaults by S5's AssetSub cuts is intentionally
	// left as over-solvency and swept via !857's oversolvency sweeper. No
	// per-chain treasury addresses are wired for this migration. The flag
	// still exists so a future reviewer can see the switched-off code path
	// documented at S5c.
	ScheduleAssetOutbounds bool

	// HaltGateSkipOnMiss, when true, returns nil (not error) if
	// HaltChainGlobal is not effectively halted at execution height. Used
	// by regtest suites that share a manager_store_regtest.go file — the
	// migration must be inert under unrelated regression runs.
	HaltGateSkipOnMiss bool

	// PoolPresenceSkipOnMiss, when true, returns nil (not error) if the
	// ARB.LINK pool record is absent (regtest: unrelated fixture).
	PoolPresenceSkipOnMiss bool

	// SkipS9Invariants, when true, disables the S9 pool_sum == asgard and
	// supply-identity asserts. The attacker-balance and trade-account
	// asserts still run. Regtest uses this because the fixture doesn't
	// preserve the full 29-pool ledger; the twin runs its own asgard-delta
	// assert as a post-migration wrapper check. Mainnet passes false —
	// these invariants are the load-bearing correctness gates.
	SkipS9Invariants bool

	// OverrideMintM, when non-nil, replaces the derived M = GAP + LinkBCBurn
	// with an explicit value. Used by the regtest fixture which does not
	// seed the mainnet 29-pool ledger from which GAP would derive (any
	// derived M under regtest state would be nonsensical). Mainnet passes
	// nil — derivation from live state is required for the supply identity
	// to hold.
	OverrideMintM *cosmos.Uint

	// SkipGapDerivation, when true, disables the S0 asgard.GT(sum) check
	// and the gap25/M derivation. Set alongside OverrideMintM under regtest
	// where the fixture's asgard balance is unrelated to the seeded pools.
	SkipGapDerivation bool

	// LogTag is a short label emitted in every ctx.Logger() call so the
	// mainnet-vs-regtest lineage of any log line is unambiguous.
	LogTag string
}

// migrateStoreV133WithParams executes the v133 CACAO recovery store
// migration under Aaluxx's share model, parameterised by env-specific
// inputs. Called from mainnet's migrateStoreV133 (chaosnet) and regtest's
// migrateStoreV133 (both files pass a filled V133MigrationParams).
//
// Under Aaluxx's model (Itz-ratified 2026-09-25):
//
//	S0  preconditions + pin-drift asserts
//	S1  zero attacker LP in ARB.LINK
//	S2  zero honest LP + capture make-good
//	S3  zero attacker trade accounts
//	S4  ARB.LINK ragnarok — burn synth, RemovePool base+synth
//	S5  apply pinned per-pool cuts (CacaoAdd/CacaoSub + AssetSub; index-only)
//	S8  mint M + K into Asgard (M = GAP25 + LinkBCBurn under Aaluxx)
//	S5b physical burn of (Burn30MBase + LinkBCBurn) from Asgard
//	S7  burn attacker Y (cosmos-native, does NOT credit Asgard)
//	S8b send make-good K from Asgard to honest LP
//	S9  postconditions — 29-pool_sum + PEND == Asgard; supply identity
//
// M formula (Aaluxx): M = GAP25 + LinkBCBurn. The extra LinkBCBurn term
// exists because Aaluxx PHYSICALLY BURNS the ARB.LINK pool's BalanceCacao
// out of Asgard (v9 basis left it in Asgard as orphan surplus), so the
// mint must replace what the LINK-burn removed from the Asgard side of
// the S9 invariant.
//
// Δsupply = M − Y − Burn30MBase − LinkBCBurn = GAP25 − Y − Burn30MBase.
func migrateStoreV133WithParams(ctx cosmos.Context, mgr *Mgrs, params V133MigrationParams) (retErr error) {
	defer func() {
		if r := recover(); r != nil {
			retErr = fmt.Errorf("v133 migration panic (%s): %v (this will os.Exit(10) every validator — see fn docstring)", params.LogTag, r)
			ctx.Logger().Error("v133 store migration ABORTED on panic — network-wide os.Exit(10) will follow", "error", retErr, "tag", params.LogTag)
		}
	}()

	if params.LogTag == "" {
		params.LogTag = "v133"
	}
	logInfo := func(msg string, kv ...interface{}) {
		ctx.Logger().Info(params.LogTag+": "+msg, kv...)
	}
	logError := func(msg string, kv ...interface{}) {
		ctx.Logger().Error(params.LogTag+": "+msg, kv...)
	}

	keeper := mgr.Keeper()
	version := mgr.GetVersion()

	// ---------------------------------------------------------------
	// S0 — Preconditions + pin-drift asserts
	// ---------------------------------------------------------------
	logInfo("S0: preconditions")

	// HaltChainGlobal effective check (v > 0 && v < height). The regtest
	// twin sets HaltGateSkipOnMiss so a shared regression run that doesn't
	// exercise this migration returns nil, not error.
	haltGlobal, _ := keeper.GetMimir(ctx, "HaltChainGlobal")
	if haltGlobal <= 0 || haltGlobal >= ctx.BlockHeight() {
		if params.HaltGateSkipOnMiss {
			logInfo("HaltChainGlobal not effective — skipping migration (unrelated regression run)",
				"haltGlobal", haltGlobal, "height", ctx.BlockHeight())
			return nil
		}
		return fmt.Errorf("S0: HaltChainGlobal not effectively halted at block height %d (got %d)", ctx.BlockHeight(), haltGlobal)
	}

	if len(params.Pools) == 0 && !params.SkipS9Invariants {
		return fmt.Errorf("S0: params.Pools is empty — the S9 sum invariant requires the deterministic pool list")
	}

	// Parse the full pool list (deterministic order for S9 invariant).
	poolAssets := make([]common.Asset, len(params.Pools))
	for i, s := range params.Pools {
		a, err := common.NewAsset(s)
		if err != nil {
			return fmt.Errorf("S0: bad pool asset %q: %w", s, err)
		}
		poolAssets[i] = a
	}

	// Parse ARB.LINK.
	arbLinkAsset, err := common.NewAsset(params.ARBLinkAsset)
	if err != nil {
		return fmt.Errorf("S0: bad ARB.LINK asset %q: %w", params.ARBLinkAsset, err)
	}

	// Read all pools; sum bc + pend; positively assert staged-zero + status.
	bc := cosmos.ZeroUint()
	pend := cosmos.ZeroUint()
	pools := make([]Pool, len(params.Pools))
	poolIndex := make(map[string]int, len(params.Pools))
	for i, asset := range poolAssets {
		p, perr := keeper.GetPool(ctx, asset)
		if perr != nil {
			return fmt.Errorf("S0: fail to get pool %s: %w", asset, perr)
		}
		if p.IsEmpty() {
			return fmt.Errorf("S0: pool %s is empty", asset)
		}
		poolName := params.Pools[i]
		if params.ExpectedStagedPools[poolName] {
			if p.Status != PoolStaged {
				return fmt.Errorf("S0: expected-staged pool %s has status %s (want Staged); classification drift, refusing to proceed", poolName, p.Status)
			}
			if !p.BalanceCacao.IsZero() {
				return fmt.Errorf("S0: expected-staged pool %s BalanceCacao=%s is nonzero; classification drift, refusing to apply snapshot-baked cuts", poolName, p.BalanceCacao)
			}
			if !p.BalanceAsset.IsZero() {
				return fmt.Errorf("S0: expected-staged pool %s BalanceAsset=%s is nonzero; classification drift, refusing to apply snapshot-baked cuts", poolName, p.BalanceAsset)
			}
		}
		pools[i] = p
		poolIndex[poolName] = i
		bc = bc.Add(p.BalanceCacao)
		pend = pend.Add(p.PendingInboundCacao)
	}

	// Read ARB.LINK pool.
	arbLinkPool, err := keeper.GetPool(ctx, arbLinkAsset)
	if err != nil {
		return fmt.Errorf("S0: fail to get ARB.LINK pool: %w", err)
	}
	if arbLinkPool.IsEmpty() {
		if params.PoolPresenceSkipOnMiss {
			logInfo("ARB.LINK pool not seeded — skipping migration (unrelated regression run)")
			return nil
		}
		return fmt.Errorf("S0: ARB.LINK pool is empty at %q — asset key drift?", params.ARBLinkAsset)
	}

	// Pin-drift assertion — the load-bearing S0 gate under Aaluxx.
	//
	// Only pools in the cut table are pinned, and the table holds Available
	// pools only: cyclePools charges StagedPoolCost to Staged pools every
	// PoolCycle even under HaltChainGlobal, so a pinned Staged pool would
	// drift and fail this gate. Available pools do not move while halted.
	// TestMigrateStoreV133CurrentMainnet / ...AfterManyPoolCycles cover this.
	//
	// For each modelled pool, assert its live BalanceCacao / BalanceAsset
	// exactly match the pinned HaltBC / HaltBA in V133PinnedCuts. Any drift
	// means we are NOT at the expected halt state — the pinned deltas
	// (CacaoAdd/CacaoSub/AssetSub) were sized for the halt snapshot and
	// would apply the wrong amounts. Fail-hard rather than mis-apply. Also
	// enforces that Σ CacaoSub − Σ CacaoAdd == params.Burn30MBase (the 30M
	// invariant asserted off-chain by the calc script; re-asserted on-chain
	// as belt-and-braces).
	if !params.SkipModelledCutApply && len(params.ModelledPools) > 0 {
		cutSubSum := cosmos.ZeroUint()
		cutAddSum := cosmos.ZeroUint()
		for _, cut := range params.ModelledPools {
			idx, ok := poolIndex[cut.Asset]
			if !ok {
				return fmt.Errorf("S0: modelled pool %s is not in params.Pools — pin-list drift", cut.Asset)
			}
			p := pools[idx]
			liveBC := p.BalanceCacao.BigInt().Uint64()
			liveBA := p.BalanceAsset.BigInt().Uint64()
			// Use uint64 comparison — pin values fit; runtime values that
			// don't fit in uint64 already trigger p.BalanceCacao.BigInt()
			// overflow and would be caught earlier. Overflow-safe form:
			// compare via cosmos.Uint. Uint64 form is used for readability
			// in the error message; the equality holds iff the underlying
			// big.Int values match.
			pinBC := cosmos.NewUint(cut.HaltBC)
			pinBA := cosmos.NewUint(cut.HaltBA)
			if !p.BalanceCacao.Equal(pinBC) {
				return fmt.Errorf("S0: pin drift on pool %s BalanceCacao: live=%s pin=%d (u64_view live=%d) — snapshot lock violated, refusing to apply pinned cuts", cut.Asset, p.BalanceCacao.String(), cut.HaltBC, liveBC)
			}
			if !p.BalanceAsset.Equal(pinBA) {
				return fmt.Errorf("S0: pin drift on pool %s BalanceAsset: live=%s pin=%d (u64_view live=%d) — snapshot lock violated, refusing to apply pinned cuts", cut.Asset, p.BalanceAsset.String(), cut.HaltBA, liveBA)
			}
			cutSubSum = cutSubSum.Add(cosmos.NewUint(cut.CacaoSubBase))
			cutAddSum = cutAddSum.Add(cosmos.NewUint(cut.CacaoAddBase))
		}
		// Σ CacaoSub − Σ CacaoAdd must equal Burn30MBase exactly.
		netSub := common.SafeSub(cutSubSum, cutAddSum)
		burn30M := cosmos.NewUint(params.Burn30MBase)
		if !netSub.Equal(burn30M) {
			return fmt.Errorf("S0: Σ CacaoSub (%s) − Σ CacaoAdd (%s) = %s != Burn30MBase (%s) — pinned table + burn constant drift, calc script must be re-run",
				cutSubSum, cutAddSum, netSub, burn30M)
		}
		// LINK pin-drift check (Aaluxx extension).
		if arbLinkPool.BalanceCacao.BigInt().Uint64() != params.LinkBCBurn {
			return fmt.Errorf("S0: pin drift on ARB.LINK BalanceCacao: live=%s pin=%d — LINK ragnarok is snapshot-locked, refusing to apply",
				arbLinkPool.BalanceCacao.String(), params.LinkBCBurn)
		}
		if arbLinkPool.BalanceAsset.BigInt().Uint64() != params.LinkBAStays {
			return fmt.Errorf("S0: pin drift on ARB.LINK BalanceAsset: live=%s pin=%d — LINK ragnarok is snapshot-locked, refusing to apply",
				arbLinkPool.BalanceAsset.String(), params.LinkBAStays)
		}
	}

	// Asgard bank CACAO balance.
	asgard := keeper.GetRuneBalanceOfModule(ctx, AsgardName)

	// Attacker CACAO balance (Y).
	attackerAcc, err := sdk.AccAddressFromBech32(params.AttackerAddr)
	if err != nil {
		return fmt.Errorf("S0: bad attacker address: %w", err)
	}
	attackerBal := keeper.GetBalance(ctx, attackerAcc)
	yAmt := cosmos.ZeroUint()
	for _, c := range attackerBal {
		if c.Denom == common.BaseNative.Native() {
			yAmt = cosmos.NewUintFromBigInt(c.Amount.BigInt())
			break
		}
	}
	if yAmt.IsZero() {
		logInfo("S0: attacker CACAO balance already zero (dust'd or already seized); proceeding with Y=0")
	}

	// Live total supply — for the S9 supply identity assertion.
	supply := keeper.GetTotalSupply(ctx, common.BaseNative)
	if supply.IsZero() {
		return fmt.Errorf("S0: total CACAO supply is zero")
	}

	// GAP25 derivation. Non-negotiable under mainnet: read at ONE height;
	// derive; never re-quote from a second read. Skipped under regtest
	// (SkipGapDerivation) — the fixture asgard balance is unrelated to
	// its seeded pools, and M is provided via OverrideMintM.
	sum := bc.Add(pend)
	physicalBurn := cosmos.NewUint(params.Burn30MBase).Add(cosmos.NewUint(params.LinkBCBurn))
	gap := cosmos.ZeroUint()
	mm := cosmos.ZeroUint()
	if params.OverrideMintM != nil {
		mm = *params.OverrideMintM
	}
	if !params.SkipGapDerivation {
		if asgard.GT(sum) {
			return fmt.Errorf("S0: asgard CACAO (%s) exceeds bc+pend (%s); the params.Pools list is incomplete or a non-list CACAO claim sits on asgard (a pool staged between snapshot and halt, an in-flight streaming swap targeting CACAO, or a queued CACAO TxOut item)", asgard, sum)
		}
		gap = common.SafeSub(sum, asgard)
		// M formula (Aaluxx): M = GAP25 + LinkBCBurn.
		//
		// Under the v9 basis, M = GAP25 sufficed because ARB.LINK's
		// BalanceCacao was NOT physically burned — it stayed in Asgard as
		// orphan surplus while the 29-pool ledger dropped LINK from its
		// sum. Under Aaluxx, LINK's CACAO IS physically burned in the
		// aggregated S5b step; the mint must replace what LINK-burn
		// removed from the Asgard side of the S9 invariant.
		//
		// Δsupply = M − Y − Burn30MBase − LinkBCBurn = GAP25 − Y − Burn30MBase.
		if params.OverrideMintM == nil {
			mm = gap.Add(cosmos.NewUint(params.LinkBCBurn))
		}
		// Bounds check — post-mint Asgard must cover the physical burn.
		// Post-S8: asgard' = asgard + M + K = sum + LinkBCBurn + K
		// S5b debits (Burn30MBase + LinkBCBurn):
		//   sum + LinkBCBurn + K >= Burn30MBase + LinkBCBurn
		//   ⇒ sum + K >= Burn30MBase
		// K is tiny; conservative strict check is sum >= Burn30MBase.
		burn30M := cosmos.NewUint(params.Burn30MBase)
		if sum.LT(burn30M) {
			return fmt.Errorf("S0: bc+pend (%s) < Burn30MBase (%s); physical burn in S5b would underflow even after S8 mint, cannot proceed",
				sum, burn30M)
		}
	} else {
		logInfo("S0: SkipGapDerivation — using OverrideMintM (regtest)")
	}

	logInfo("S0: derived (Aaluxx basis)",
		"bc", bc.String(), "pend", pend.String(), "asgard", asgard.String(),
		"Y_burn", yAmt.String(), "GAP", gap.String(),
		"burn30M", cosmos.NewUint(params.Burn30MBase).String(),
		"link_bc_burn", cosmos.NewUint(params.LinkBCBurn).String(),
		"physical_burn_total", physicalBurn.String(),
		"M_mint_gap_plus_link_bc", mm.String(),
		"supply_delta_expected", "M − Y − burn30M − link_bc_burn (== GAP − Y − burn30M)")

	// ---------------------------------------------------------------
	// S1 — Zero attacker LP in ARB.LINK
	// ---------------------------------------------------------------
	logInfo("S1: zero attacker LP in ARB.LINK")
	attackerLP, err := keeper.GetLiquidityProvider(ctx, arbLinkAsset, common.Address(params.AttackerAddr))
	if err != nil {
		return fmt.Errorf("S1: fail to get attacker LP: %w", err)
	}
	if attackerLP.Units.IsZero() {
		if params.PoolPresenceSkipOnMiss {
			logInfo("S1: attacker LP has 0 units, skipping (regtest may run without a seeded attacker LP)")
		} else {
			return fmt.Errorf("S1: attacker LP has 0 units — lookup key wrong or already removed")
		}
	} else {
		arbLinkPool.LPUnits = common.SafeSub(arbLinkPool.LPUnits, attackerLP.Units)
		v133EmitLPRemoved(ctx, mgr, arbLinkAsset, attackerLP, "S1")
		attackerLP.Units = cosmos.ZeroUint()
		keeper.RemoveLiquidityProvider(ctx, attackerLP)
	}

	// ---------------------------------------------------------------
	// S2 — Zero honest LP + capture make-good
	// ---------------------------------------------------------------
	logInfo("S2: zero honest LP in ARB.LINK")
	honestLP, err := keeper.GetLiquidityProvider(ctx, arbLinkAsset, common.Address(params.HonestLPAddr))
	if err != nil {
		return fmt.Errorf("S2: fail to get honest LP: %w", err)
	}
	honestLPMakeGood := cosmos.ZeroUint()
	var honestLPRefundAcc cosmos.AccAddress
	var honestLPRefundAddr common.Address
	if !honestLP.Units.IsZero() {
		honestLPMakeGood = honestLP.CacaoDepositValue
		honestLPRefundAddr = honestLP.GetAddress()
		honestLPRefundAcc, err = honestLPRefundAddr.AccAddress()
		if err != nil {
			return fmt.Errorf("S2: honest LP refund address %q not a mayachain acc: %w", honestLPRefundAddr, err)
		}
		logInfo("S2 make-good captured",
			"honest_lp_units", honestLP.Units.String(),
			"cacao_deposit_value", honestLPMakeGood.String(),
			"refund_address", honestLPRefundAddr.String())
		arbLinkPool.LPUnits = common.SafeSub(arbLinkPool.LPUnits, honestLP.Units)
		// The honest LP is made whole in CACAO (K) at S8b, paid from the S8
		// mint rather than the pool, so the withdraw event carries no CACAO.
		v133EmitLPRemoved(ctx, mgr, arbLinkAsset, honestLP, "S2")
		honestLP.Units = cosmos.ZeroUint()
		keeper.RemoveLiquidityProvider(ctx, honestLP)
	} else if !params.PoolPresenceSkipOnMiss {
		return fmt.Errorf("S2: honest LP has 0 units — lookup key wrong or already removed")
	}

	// ---------------------------------------------------------------
	// S3 — Zero attacker trade accounts
	// ---------------------------------------------------------------
	logInfo("S3: zero attacker trade accounts")
	for _, taAssetStr := range params.TradeAssets {
		tradeAsset, taerr := common.NewAsset(taAssetStr)
		if taerr != nil {
			return fmt.Errorf("S3: bad trade asset %q: %w", taAssetStr, taerr)
		}
		tradeAcc, tacerr := keeper.GetTradeAccount(ctx, attackerAcc, tradeAsset)
		if tacerr != nil {
			return fmt.Errorf("S3: fail to get trade account %s: %w", taAssetStr, tacerr)
		}
		if tradeAcc.Units.IsZero() {
			logInfo("S3: attacker trade account already zero, skipping", "asset", taAssetStr)
			continue
		}
		attackerUnits := tradeAcc.Units
		tradeUnit, tuerr := keeper.GetTradeUnit(ctx, tradeAsset)
		if tuerr != nil {
			return fmt.Errorf("S3: fail to get trade unit %s: %w", taAssetStr, tuerr)
		}
		attackerDepthShare := cosmos.ZeroUint()
		if !tradeUnit.Units.IsZero() {
			attackerDepthShare = attackerUnits.Mul(tradeUnit.Depth).Quo(tradeUnit.Units)
		}
		logInfo("S3: zeroing attacker trade", "asset", taAssetStr,
			"attacker_units", attackerUnits.String(), "attacker_depth_share", attackerDepthShare.String(),
			"total_units_before", tradeUnit.Units.String(), "total_depth_before", tradeUnit.Depth.String())
		tradeAcc.Units = cosmos.ZeroUint()
		tradeAcc.LastAddHeight = ctx.BlockHeight()
		keeper.SetTradeAccount(ctx, tradeAcc)
		tradeUnit.Units = common.SafeSub(tradeUnit.Units, attackerUnits)
		tradeUnit.Depth = common.SafeSub(tradeUnit.Depth, attackerDepthShare)
		keeper.SetTradeUnit(ctx, tradeUnit)
		// Let indexers (Midgard) drop the seized trade balance. Nothing is
		// sent anywhere: no asset address, blank tx id.
		evtTrade := NewEventTradeAccountWithdraw(attackerDepthShare, tradeAsset, common.NoAddress, common.Address(attackerAcc.String()), common.BlankTxID)
		if e := mgr.EventMgr().EmitEvent(ctx, evtTrade); e != nil {
			logError("S3: fail to emit trade_account_withdraw", "asset", taAssetStr, "error", e)
		}
	}

	// ---------------------------------------------------------------
	// S4 — ARB.LINK ragnarok (burn synth + RemovePool; CACAO burned in S5b)
	// ---------------------------------------------------------------
	//
	// Under Aaluxx, ARB.LINK is REMOVED (not merely Suspended). Its
	// BalanceCacao is index-only-zeroed here and physically burned from
	// Asgard in the aggregated S5b step (Burn30MBase + LinkBCBurn). Its
	// BalanceAsset stays in the ARB TSS vault as governance surplus
	// (LinkBAStays); the physical LINK ERC20 can only leave via an
	// observer+signer outbound, which the ScheduleAssetOutbounds switch
	// gates. Under the current default (switch off), the ~1.18 LINK is a
	// runbook item, not a migration diff.
	arbLinkSynth := arbLinkAsset.GetSyntheticAsset()
	synthTotalSupplyBefore := keeper.GetTotalSupply(ctx, arbLinkSynth)
	asgardSynthBalance := keeper.GetBalanceOfModule(ctx, AsgardName, arbLinkSynth.Native())
	logInfo("S4: retire ARB.LINK",
		"bal_cacao", arbLinkPool.BalanceCacao.String(),
		"bal_asset_untouched_in_arb_vault", arbLinkPool.BalanceAsset.String(),
		"synth_total_supply", synthTotalSupplyBefore.String(),
		"asgard_module_synth_balance", asgardSynthBalance.String(),
		"link_asset_disposal", "vault-surplus (ScheduleAssetOutbounds="+fmt.Sprintf("%v", params.ScheduleAssetOutbounds)+")")

	if !asgardSynthBalance.IsZero() {
		synthCoin := common.NewCoin(arbLinkSynth, asgardSynthBalance)
		if sberr := keeper.SendFromModuleToModule(ctx, AsgardName, ModuleName, common.NewCoins(synthCoin)); sberr != nil {
			return fmt.Errorf("S4: fail to move ARB.LINK synth Asgard->Module for burn: %w", sberr)
		}
		if bberr := keeper.BurnFromModule(ctx, ModuleName, synthCoin); bberr != nil {
			return fmt.Errorf("S4: fail to burn ARB.LINK synth: %w", bberr)
		}
		logInfo("S4: burned module-held ARB.LINK synth",
			"burned", asgardSynthBalance.String())
	}
	synthTotalSupplyAfter := keeper.GetTotalSupply(ctx, arbLinkSynth)
	if !synthTotalSupplyAfter.IsZero() {
		logInfo("S4: user-held ARB.LINK synth remains (orphaned)",
			"residual_synth_supply", synthTotalSupplyAfter.String())
	}

	if !arbLinkPool.LPUnits.IsZero() {
		return fmt.Errorf("S4: arbLinkPool.LPUnits=%s is nonzero after attacker+honestLP subtraction; unexpected additional LP position exists — refusing to force-zero and RemovePool", arbLinkPool.LPUnits)
	}

	preZeroCacao := arbLinkPool.BalanceCacao
	preZeroAsset := arbLinkPool.BalanceAsset
	arbLinkPool.BalanceCacao = cosmos.ZeroUint()
	arbLinkPool.BalanceAsset = cosmos.ZeroUint()
	arbLinkPool.SynthUnits = cosmos.ZeroUint()
	arbLinkPool.LPUnits = cosmos.ZeroUint()
	arbLinkPool.Status = PoolSuspended
	if sperr := keeper.SetPool(ctx, arbLinkPool); sperr != nil {
		return fmt.Errorf("S4: fail to save zeroed ARB.LINK pool: %w", sperr)
	}
	if e := mgr.EventMgr().EmitEvent(ctx, NewEventPool(arbLinkAsset, PoolSuspended)); e != nil {
		logError("S4: fail to emit pool status change (Suspended)", "error", e)
	}
	if !preZeroCacao.IsZero() || !preZeroAsset.IsZero() {
		evtRetire := NewEventPoolBalanceChanged(
			NewPoolMod(arbLinkAsset, preZeroCacao, false, preZeroAsset, false),
			"v133 cacao recovery: ARB.LINK pool ragnarok (Aaluxx)",
		)
		if e := mgr.EventMgr().EmitEvent(ctx, evtRetire); e != nil {
			logError("S4: fail to emit pool_balance_change (ragnarok)", "error", e)
		}
	}
	keeper.RemovePool(ctx, arbLinkAsset)
	keeper.RemovePool(ctx, arbLinkSynth)

	// ---------------------------------------------------------------
	// S5 — Apply pinned per-pool cuts (Aaluxx, INDEX-ONLY)
	// ---------------------------------------------------------------
	//
	// For each modelled pool, apply:
	//   pool.BalanceCacao := pool.BalanceCacao + CacaoAddBase − CacaoSubBase
	//   pool.BalanceAsset := pool.BalanceAsset − AssetSubBase
	// Asserts pool.BalanceCacao after == FinalCacaoBase (paranoid double-
	// check; the calc script computed FinalCacaoBase from HaltBC + deltas).
	//
	// The un-modelled pools (mainnet: 18 of the 27) are untouched — the
	// v133Pools iteration order still needs them for the S9 sum invariant.
	if !params.SkipModelledCutApply && len(params.ModelledPools) > 0 {
		logInfo("S5: applying pinned per-pool cuts (Aaluxx)", "modelled_count", len(params.ModelledPools))
		for _, cut := range params.ModelledPools {
			idx := poolIndex[cut.Asset]
			beforeCacao := pools[idx].BalanceCacao
			beforeAsset := pools[idx].BalanceAsset

			cacaoAdd := cosmos.NewUint(cut.CacaoAddBase)
			cacaoSub := cosmos.NewUint(cut.CacaoSubBase)
			assetSub := cosmos.NewUint(cut.AssetSubBase)

			pools[idx].BalanceCacao = pools[idx].BalanceCacao.Add(cacaoAdd)
			pools[idx].BalanceCacao = common.SafeSub(pools[idx].BalanceCacao, cacaoSub)
			pools[idx].BalanceAsset = common.SafeSub(pools[idx].BalanceAsset, assetSub)

			// Paranoid double-check.
			finalPin := cosmos.NewUint(cut.FinalCacaoBase)
			if !pools[idx].BalanceCacao.Equal(finalPin) {
				return fmt.Errorf("S5: pool %s post-cut BalanceCacao %s != FinalCacaoBase pin %d — arithmetic drift, refusing to continue",
					cut.Asset, pools[idx].BalanceCacao.String(), cut.FinalCacaoBase)
			}

			logInfo("S5 apply",
				"pool", cut.Asset,
				"cacao_add", cacaoAdd.String(),
				"cacao_sub", cacaoSub.String(),
				"asset_sub", assetSub.String(),
				"cacao_before", beforeCacao.String(), "cacao_after", pools[idx].BalanceCacao.String(),
				"asset_before", beforeAsset.String(), "asset_after", pools[idx].BalanceAsset.String())

			// Emit pool_balance_change events for Midgard-maya reconciliation
			// (Bitol !853 review !2). CACAO side: net movement is
			// (Sub − Add); flag isAdd=true if Add > Sub (ZEC only).
			var cacaoDelta cosmos.Uint
			cacaoIsAdd := false
			if cacaoAdd.GT(cacaoSub) {
				cacaoDelta = common.SafeSub(cacaoAdd, cacaoSub)
				cacaoIsAdd = true
			} else {
				cacaoDelta = common.SafeSub(cacaoSub, cacaoAdd)
			}
			if !cacaoDelta.IsZero() {
				evtCacao := NewEventPoolBalanceChanged(
					NewPoolMod(pools[idx].Asset, cacaoDelta, cacaoIsAdd, cosmos.ZeroUint(), false),
					"v133 cacao recovery: Aaluxx per-pool cacao delta (index-only)",
				)
				if e := mgr.EventMgr().EmitEvent(ctx, evtCacao); e != nil {
					logError("S5: fail to emit pool_balance_change (cacao)", "pool", cut.Asset, "error", e)
				}
			}
			if !assetSub.IsZero() {
				evtAsset := NewEventPoolBalanceChanged(
					NewPoolMod(pools[idx].Asset, cosmos.ZeroUint(), false, assetSub, false),
					"v133 cacao recovery: Aaluxx per-pool asset sub (index-only; asset stays in vault as governance surplus)",
				)
				if e := mgr.EventMgr().EmitEvent(ctx, evtAsset); e != nil {
					logError("S5: fail to emit pool_balance_change (asset)", "pool", cut.Asset, "error", e)
				}
			}
		}

		// S5d — reduce the ILP basis (model-owner approach, Itz decision).
		// ILP stays on (FullImpLossProtectionBlocks untouched). Every LP
		// record's CacaoDepositValue and AssetDepositValue, the basis ILP
		// coverage is measured from, is scaled by V133DepositValueKeepBps
		// (70%, rounded down) across ALL pools, lowering the insured amount.
		// Records are collected first and written after the iterators close;
		// pool and LP iteration are store-key ordered, so the pass is
		// deterministic. Deposit values are not carried by any event and
		// Midgard does not index them (genesis import only), so no event is
		// emitted.
		touched, cacaoBefore, cacaoAfter, err := v133ScaleDepositValues(ctx, keeper, V133DepositValueKeepBps)
		if err != nil {
			return fmt.Errorf("S5d: %w", err)
		}
		logInfo("S5d: LP deposit values scaled", "keep_bps", V133DepositValueKeepBps,
			"lp_records_touched", touched, "cacao_deposit_value_before", cacaoBefore.String(),
			"cacao_deposit_value_after", cacaoAfter.String())

		// S5e — lower the minimum node bond (Itz decision). Node bonds are
		// LP value in the cut pools, so the cuts lower them (active bond
		// ~48.8M → ~20.7M CACAO on mainnet); at the old 320k minimum 11 of
		// 40 active nodes and most standby nodes would fail the bond check
		// once churn resumes. At 200k every active node stays eligible.
		// Admin mimir, settable through MsgMimir, so governance can change
		// it; set before churn is re-enabled.
		minBondKey := constants.MinimumBondInCacao.String()
		keeper.SetMimir(ctx, minBondKey, V133MinimumBondBase)
		if e := mgr.EventMgr().EmitEvent(ctx, NewEventSetMimir(strings.ToUpper(minBondKey), strconv.FormatInt(V133MinimumBondBase, 10))); e != nil {
			logError("S5e: fail to emit set_mimir", "key", minBondKey, "error", e)
		}
		logInfo("S5e: minimum bond set", "key", minBondKey, "value", V133MinimumBondBase)
	} else {
		logInfo("S5: SKIPPED (regtest fixture or empty modelled list)")
	}

	// ---------------------------------------------------------------
	// S8 — Mint M + K into Asgard (RUNS BEFORE S5b so Asgard can absorb the burn)
	// ---------------------------------------------------------------
	//
	// Step ordering (Itz reorder 2026-09-25): S8 runs BEFORE any Asgard
	// debit (S5b, S8b). Under the pre-reorder design, S5b/S5c/S8b spent
	// from Asgard first and S8 minted afterwards, which briefly drove the
	// Asgard balance negative on the mainnet snapshot. Mint-first fixes
	// that. Supply ops commute, so S9's supply identity is unchanged.
	//
	// M = GAP + LinkBCBurn under Aaluxx (see docstring). Mint via
	// ModuleName because AsgardName has NO Minter permission
	// (app/app.go:95: `mayachain.AsgardName: {}`; only ModuleName carries
	// {Minter, Burner}). Then SendFromModuleToModule → AsgardName.
	mintTotal := mm.Add(honestLPMakeGood)
	logInfo("S8: mint (M + make-good) to asgard via ModuleName",
		"M", mm.String(),
		"honest_lp_make_good", honestLPMakeGood.String(),
		"mint_total", mintTotal.String())
	if !mintTotal.IsZero() {
		mintCoin := common.NewCoin(common.BaseNative, mintTotal)
		if merr := keeper.MintToModule(ctx, ModuleName, mintCoin); merr != nil {
			return fmt.Errorf("S8: fail to mint to ModuleName: %w", merr)
		}
		if sterr := keeper.SendFromModuleToModule(ctx, ModuleName, AsgardName, common.NewCoins(mintCoin)); sterr != nil {
			return fmt.Errorf("S8: fail to transfer minted coin ModuleName->AsgardName: %w", sterr)
		}
	}

	// ---------------------------------------------------------------
	// S5b — Physical burn of (Burn30MBase + LinkBCBurn) from Asgard
	// ---------------------------------------------------------------
	//
	// Under Aaluxx, S5's pool virtual cacao decrement is matched by a
	// physical burn from AsgardName here. Aggregated with LinkBCBurn (the
	// ARB.LINK pool's halt-snapshot BalanceCacao, index-only zeroed in S4)
	// so a single Asgard→Module→Burn round-trip covers both. Two-step
	// path because AsgardName is `{}` (no Burner) at app/app.go:95.
	switch {
	case params.SkipModelledCutApply:
		logInfo("S5b: SKIPPED (matched to S5 skip)")
	case physicalBurn.IsZero():
		logInfo("S5b: SKIPPED (physical_burn = 0)")
	default:
		logInfo("S5b: physical burn of Burn30MBase + LinkBCBurn from Asgard",
			"physical_burn", physicalBurn.String(),
			"reason", "Aaluxx: pool virtual cuts matched by real cosmos burn (incl. LINK ragnarok)")
		physicalBurnCoin := common.NewCoin(common.BaseNative, physicalBurn)
		if sberr := keeper.SendFromModuleToModule(ctx, AsgardName, ModuleName, common.NewCoins(physicalBurnCoin)); sberr != nil {
			return fmt.Errorf("S5b: fail to move Asgard→Module for physical burn: %w", sberr)
		}
		if bberr := keeper.BurnFromModule(ctx, ModuleName, physicalBurnCoin); bberr != nil {
			return fmt.Errorf("S5b: fail to burn Burn30MBase+LinkBCBurn from ModuleName: %w", bberr)
		}
	}

	// ---------------------------------------------------------------
	// S5c — Asset outbound scheduling (kill-switch, LOCKED FALSE on mainnet)
	// ---------------------------------------------------------------
	//
	// Itz final ruling (2026-09-26): no per-chain treasury addresses are
	// wired for this migration. The cut asset sides stay in the Asgard L1
	// vault as OVER-SOLVENCY, to be swept via !857's oversolvency sweeper
	// on the ongoing post-unhalt cadence. This block only LOGS each
	// pool's asset-side residual for the runbook.
	//
	// The ScheduleAssetOutbounds kill-switch is retained but MUST NOT be
	// enabled on mainnet — the code path is intentionally unimplemented
	// (no per-chain routing table). Regtest keeps it false too. Setting
	// it to true fails fast to prevent silent no-op.
	if params.ScheduleAssetOutbounds {
		return fmt.Errorf("S5c: ScheduleAssetOutbounds=true is not supported — Itz 2026-09-26 ruling: asset residuals sweep via !857 oversolvency sweeper, not per-chain treasury sends")
	}
	for _, cut := range params.ModelledPools {
		if cut.AssetSubBase == 0 {
			continue
		}
		logInfo("S5c: asset residual in vault (over-solvency, !857 sweeper target)",
			"pool", cut.Asset,
			"amount_base", cut.AssetSubBase,
			"disposition", "leave in Asgard vault; !857 oversolvency sweeper picks it up post-unhalt (Itz 2026-09-26)")
	}
	if params.LinkBAStays > 0 {
		logInfo("S5c: LINK residual in vault (governance surplus)",
			"asset", params.ARBLinkAsset,
			"amount_base", params.LinkBAStays,
			"disposition", "leave in Asgard ARB vault; !857 oversolvency sweeper picks it up post-unhalt (Itz 2026-09-26)")
	}

	// ---------------------------------------------------------------
	// S6 — Persist pool writes (LP units unchanged; SynthUnits recomputed)
	// ---------------------------------------------------------------
	logInfo("S6: persist pool writes (LPUnits unchanged)")
	for i, pool := range pools {
		synthSupply := keeper.GetTotalSupply(ctx, pool.Asset.GetSyntheticAsset())
		pools[i].CalcUnits(version, synthSupply)
		if err := keeper.SetPool(ctx, pools[i]); err != nil {
			return fmt.Errorf("S6: fail to save pool %s: %w", pool.Asset, err)
		}
	}

	// ---------------------------------------------------------------
	// S7 — BURN Y: attacker CACAO → ModuleName → BurnFromModule
	// ---------------------------------------------------------------
	if !yAmt.IsZero() {
		logInfo("S7: burn attacker CACAO (cosmos-native, supply decrement)", "Y", yAmt.String())
		burnCoin := common.NewCoin(common.BaseNative, yAmt)
		if err := keeper.SendFromAccountToModule(ctx, attackerAcc, ModuleName, common.NewCoins(burnCoin)); err != nil {
			return fmt.Errorf("S7: fail to move attacker CACAO to ModuleName for burn: %w", err)
		}
		if err := keeper.BurnFromModule(ctx, ModuleName, burnCoin); err != nil {
			return fmt.Errorf("S7: fail to burn attacker CACAO from ModuleName: %w", err)
		}
	} else {
		logInfo("S7: attacker CACAO balance is zero — nothing to burn")
	}

	// ---------------------------------------------------------------
	// S8b — Make-good: send captured CacaoDepositValue → honest LP
	// ---------------------------------------------------------------
	if !honestLPMakeGood.IsZero() {
		refundCoin := common.NewCoin(common.BaseNative, honestLPMakeGood)
		if err := keeper.SendFromModuleToAccount(ctx, AsgardName, honestLPRefundAcc, common.NewCoins(refundCoin)); err != nil {
			return fmt.Errorf("S8b: fail to send honest-LP make-good from asgard: %w", err)
		}
		logInfo("S8b: honest LP make-good sent",
			"to", honestLPRefundAddr.String(),
			"amount", honestLPMakeGood.String())
	} else {
		logInfo("S8b: honest LP CacaoDepositValue is zero — skipping make-good")
	}

	// ---------------------------------------------------------------
	// S9 — Postconditions
	// ---------------------------------------------------------------
	logInfo("S9: postconditions")

	asgardAfter := keeper.GetRuneBalanceOfModule(ctx, AsgardName)
	actualSupplyAfter := keeper.GetTotalSupply(ctx, common.BaseNative)
	poolSumAfter := cosmos.ZeroUint()

	if !params.SkipS9Invariants {
		for _, asset := range poolAssets {
			p, perr := keeper.GetPool(ctx, asset)
			if perr != nil {
				return fmt.Errorf("S9: fail to re-read pool %s: %w", asset, perr)
			}
			poolSumAfter = poolSumAfter.Add(p.BalanceCacao).Add(p.PendingInboundCacao)
		}
		if !poolSumAfter.Equal(asgardAfter) {
			return fmt.Errorf("S9: pool sum+pending (%s) != asgard (%s), diff=%s (Aaluxx basis)",
				poolSumAfter, asgardAfter, common.SafeSub(asgardAfter, poolSumAfter))
		}

		// Supply identity: actualSupplyAfter == supply − Y + M + K − physicalBurn
		// where physicalBurn = Burn30MBase + LinkBCBurn.
		expectedSupply := common.SafeSub(
			common.SafeSub(supply, yAmt).Add(mm).Add(honestLPMakeGood),
			physicalBurn,
		)
		if !actualSupplyAfter.Equal(expectedSupply) {
			return fmt.Errorf("S9: actual supply %s != expected %s (SUPPLY − Y + M + K − physicalBurn)", actualSupplyAfter, expectedSupply)
		}
	} else {
		logInfo("S9: sum + supply invariants SKIPPED (regtest fixture)")
	}

	attackerBalAfter := keeper.GetBalance(ctx, attackerAcc)
	for _, c := range attackerBalAfter {
		if c.Denom == common.BaseNative.Native() && c.Amount.GT(sdk.ZeroInt()) {
			return fmt.Errorf("S9: attacker still has %s CACAO", c.Amount)
		}
	}
	for _, taAssetStr := range params.TradeAssets {
		tradeAsset, _ := common.NewAsset(taAssetStr)
		tradeAcc, _ := keeper.GetTradeAccount(ctx, attackerAcc, tradeAsset)
		if !tradeAcc.Units.IsZero() {
			return fmt.Errorf("S9: attacker trade account %s still has %s units", taAssetStr, tradeAcc.Units)
		}
	}

	logInfo("migration COMPLETE (Aaluxx basis)",
		"asgard_after", asgardAfter.String(),
		"pool_sum_after", poolSumAfter.String(),
		"burn30M", cosmos.NewUint(params.Burn30MBase).String(),
		"link_bc_burn", cosmos.NewUint(params.LinkBCBurn).String(),
		"physical_burn_total", physicalBurn.String(),
		"M_mint", mm.String(),
		"Y_burn", yAmt.String(),
		"honest_lp_make_good", honestLPMakeGood.String(),
		"supply_before", supply.String(), "supply_after", actualSupplyAfter.String())

	return nil
}

// (validateTreasuryBech32 helper removed in the gocritic/unused-func lint
// pass 2026-09-25 — under Itz's final ruling 2026-09-26 the S5c switch is
// LOCKED FALSE: asset residuals sweep via !857 rather than per-chain
// treasury sends, so no treasury bech32 is decoded inside the shared body
// and no helper is needed.)

// v133EmitLPRemoved emits a full-withdraw event for an LP record the
// migration deletes, as cyclePools does when it removes LPs, so indexers
// (Midgard) drop the position. Nothing is emitted from the pool: its
// balance leaves via the ARB.LINK pool_balance_change, so a non-zero
// emit_cacao/emit_asset here would be counted twice.
func v133EmitLPRemoved(ctx cosmos.Context, mgr *Mgrs, asset common.Asset, lp LiquidityProvider, step string) {
	evt := NewEventWithdraw(asset, lp.Units, 10000, cosmos.ZeroDec(),
		common.Tx{FromAddress: lp.GetAddress()}, cosmos.ZeroUint(), cosmos.ZeroUint(), cosmos.ZeroUint())
	if e := mgr.EventMgr().EmitEvent(ctx, evt); e != nil {
		ctx.Logger().Error(step+": fail to emit withdraw event", "asset", asset, "lp", lp.GetAddress(), "error", e)
	}
}

// v133ScaleDepositValues scales every LP record's CacaoDepositValue and
// AssetDepositValue by keepBps/10000 (rounded down) in every pool. It
// returns the number of records changed and the CACAO deposit-value total
// before/after.
func v133ScaleDepositValues(ctx cosmos.Context, k keeper.Keeper, keepBps uint64) (int, cosmos.Uint, cosmos.Uint, error) {
	before, after := cosmos.ZeroUint(), cosmos.ZeroUint()
	var assets []common.Asset
	pit := k.GetPoolIterator(ctx)
	for ; pit.Valid(); pit.Next() {
		var p Pool
		if err := k.Cdc().Unmarshal(pit.Value(), &p); err != nil {
			pit.Close()
			return 0, before, after, fmt.Errorf("fail to unmarshal pool: %w", err)
		}
		assets = append(assets, p.Asset)
	}
	pit.Close()

	var changed []LiquidityProvider
	for _, asset := range assets {
		it := k.GetLiquidityProviderIterator(ctx, asset)
		for ; it.Valid(); it.Next() {
			var lp LiquidityProvider
			if err := k.Cdc().Unmarshal(it.Value(), &lp); err != nil {
				it.Close()
				return 0, before, after, fmt.Errorf("fail to unmarshal LP in %s: %w", asset, err)
			}
			before = before.Add(lp.CacaoDepositValue)
			newCacao := lp.CacaoDepositValue.MulUint64(keepBps).QuoUint64(10000)
			newAsset := lp.AssetDepositValue.MulUint64(keepBps).QuoUint64(10000)
			after = after.Add(newCacao)
			if newCacao.Equal(lp.CacaoDepositValue) && newAsset.Equal(lp.AssetDepositValue) {
				continue
			}
			lp.CacaoDepositValue = newCacao
			lp.AssetDepositValue = newAsset
			changed = append(changed, lp)
		}
		it.Close()
	}
	for _, lp := range changed {
		k.SetLiquidityProvider(ctx, lp)
	}
	return len(changed), before, after, nil
}
