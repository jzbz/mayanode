//go:build dryrunv133
// +build dryrunv133

// tools/dry-run-v133 — offline, read-only harness for the v133 CACAO
// recovery store migration. Runs migrateStoreV133 against a pruned
// mayanode LevelDB snapshot inside a CacheMultiStore whose write hook is
// NEVER called, so the underlying application.db is byte-identical
// before and after.
//
// SAFETY (repeat of README):
//
//   - NO comet, NO p2p, NO RPC, NO ABCI listener. This binary does not
//     start a mayanode process. It opens the LevelDB directly and
//     builds a BASEChainApp only as a keeper factory.
//   - Every write the migration performs (SetPool, SendFromModuleToModule,
//     BurnFromModule, MintToModule, SendFromAccountToModule,
//     RemoveLiquidityProvider, SetTradeAccount, SetTradeUnit, RemovePool)
//     lands in a CacheMultiStore whose write function is never called.
//     writeCache is captured only to prove the discard is explicit and
//     to keep the linter honest; if it is ever called, that is a bug.
//   - Determinism check is performed by running the harness twice back to
//     back and comparing the JSON report + the post-migration cache hash
//     the harness prints. See README for the reason parallel runs against
//     the same LevelDB cannot work (LevelDB LOCK is exclusive).
//
// USAGE:
//
//	go build -tags dryrunv133 -o /tmp/dry-run-v133 ./tools/dry-run-v133
//	/tmp/dry-run-v133 --home=/path/to/mayanode/home > report.json
//
// The home path is the parent of `data/application.db` (e.g. ~/.mayanode).
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/blang/semver"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/syndtr/goleveldb/leveldb/opt"
	"github.com/tendermint/tendermint/libs/log"
	tmproto "github.com/tendermint/tendermint/proto/tendermint/types"
	dbm "github.com/tendermint/tm-db"

	mayaapp "gitlab.com/mayachain/mayanode/app"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// -------- flags --------

var (
	flagHome        = flag.String("home", "", "mayanode home directory (parent of data/application.db)")
	flagHeight      = flag.Int64("height", 0, "block height to run under (0 = use latest committed on the snapshot)")
	flagChainID     = flag.String("chain-id", "mayachain-mainnet-v1", "chain ID stamped into the mock ctx header")
	flagTargetVer   = flag.String("target-version", "1.133.0", "mgr.currentVersion under which to run the migration")
	flagLogLevel    = flag.String("log", "info", "log level: info|debug|warn|error|off")
	flagRunLabel    = flag.String("label", "", "tag written into the report so two back-to-back runs can be told apart")
	flagJSONOnly    = flag.Bool("json-only", false, "if true, suppress all human-readable stderr chatter and emit ONLY JSON on stdout")
	flagFixture     = flag.String("export-fixture", "", "if set, write the pre-migration state the v133 Go test seeds from (x/mayachain/testdata) to this path and exit")
	flagPretendHalt = flag.Bool("pretend-halted", false, "if the snapshot pre-dates HaltChainGlobal being set, seed the mimir INSIDE the cache before running the migration (never writes to disk); leave false for a real dry-run against a halted snapshot")
)

// -------- report --------

type poolRow struct {
	Asset               string `json:"asset"`
	Class               string `json:"class"` // modelled | untouched | staged-zero | retired
	BalanceCacaoBefore  string `json:"balance_cacao_before"`
	BalanceCacaoAfter   string `json:"balance_cacao_after"`
	BalanceCacaoDelta   string `json:"balance_cacao_delta"` // before - after (positive = decrement)
	BalanceAssetBefore  string `json:"balance_asset_before"`
	BalanceAssetAfter   string `json:"balance_asset_after"`
	BalanceAssetDelta   string `json:"balance_asset_delta"`
	PendingInboundCacao string `json:"pending_inbound_cacao_after"`
	CacaoAddPin         string `json:"pin_cacao_add,omitempty"`
	CacaoSubPin         string `json:"pin_cacao_sub,omitempty"`
	AssetSubPin         string `json:"pin_asset_sub,omitempty"`
	FinalCacaoPin       string `json:"pin_final_cacao,omitempty"`
}

type depositValues struct {
	Records int               `json:"lp_records"`
	Cacao   string            `json:"cacao_deposit_value_total"`
	Asset   map[string]string `json:"asset_deposit_value_by_pool"`
}

type report struct {
	DepositValuesBefore depositValues `json:"deposit_values_before"`
	DepositValuesAfter  depositValues `json:"deposit_values_after"`
	LPRecordsChanged    int           `json:"lp_records_deposit_value_changed"`
	Label               string        `json:"label"`
	Timestamp           time.Time     `json:"timestamp"`
	HomePath            string        `json:"home_path"`
	ChainID             string        `json:"chain_id"`
	Height              int64         `json:"height"`
	TargetVersion       string        `json:"target_version"`
	SnapshotHeight      int64         `json:"snapshot_latest_committed_height"`
	MigrationOK         bool          `json:"migration_ok"`
	MigrationError      string        `json:"migration_error,omitempty"`
	RuntimeSeconds      float64       `json:"runtime_seconds"`
	Model               string        `json:"model"`
	Pools               []poolRow     `json:"pools"`
	ArbLink             poolRow       `json:"arb_link_pool"`
	AttackerCacaoBefore string        `json:"attacker_cacao_before"`
	AttackerCacaoAfter  string        `json:"attacker_cacao_after"`
	AsgardCacaoBefore   string        `json:"asgard_cacao_before"`
	AsgardCacaoAfter    string        `json:"asgard_cacao_after"`
	SupplyBefore        string        `json:"total_supply_before"`
	SupplyAfter         string        `json:"total_supply_after"`
	SupplyDelta         string        `json:"supply_delta_signed"` // after - before
	YBurn               string        `json:"Y_attacker_burn"`
	Burn30M             string        `json:"burn_30M"`
	LinkBCBurn          string        `json:"link_bc_burn"`
	PhysicalBurnTotal   string        `json:"physical_burn_total_from_asgard"`
	Mmint               string        `json:"M_mint_gap_plus_link_bc"`
	HonestLPMakeGood    string        `json:"honest_lp_make_good_K"`
	BC                  string        `json:"BC_sum_27pool_cacao"`
	PEND                string        `json:"PEND_sum_pending_inbound"`
	GAP                 string        `json:"GAP_derived"`
	S9PoolSumAfter      string        `json:"S9_pool_sum_plus_pending_after"`
	S9AsgardAfter       string        `json:"S9_asgard_after"`
	S9Invariant         bool          `json:"S9_invariant_holds"`
	PostCacheStateHash  string        `json:"post_migration_cache_state_hash_sha256"`
}

// -------- main --------

func main() {
	flag.Parse()
	if *flagHome == "" {
		fatal("--home is required (parent of data/application.db)")
	}
	setupCosmosConfig()

	logger := buildLogger()

	dataDir := filepath.Join(*flagHome, "data")
	if _, err := os.Stat(filepath.Join(dataDir, "application.db")); err != nil {
		fatal("application.db not found at %s: %v", filepath.Join(dataDir, "application.db"), err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "priv_validator_state.json")); err == nil {
		if *flagLogLevel != "off" {
			fmt.Fprintln(os.Stderr, "note: priv_validator_state.json is present in this data dir; harness does NOT read or write it, but be sure no mayanode process is running.")
		}
	}

	db, err := dbm.NewGoLevelDBWithOpts("application", dataDir, &opt.Options{ReadOnly: true})
	if err != nil {
		fatal("open leveldb %s/application.db READ-ONLY: %v", dataDir, err)
	}
	defer db.Close()

	encoding := mayaapp.MakeEncodingConfig()
	target, err := semver.Make(*flagTargetVer)
	if err != nil {
		fatal("parse --target-version %q: %v", *flagTargetVer, err)
	}
	constants.SWVersion = target

	app := mayaapp.New(
		"mayanode-dryrun",
		logger,
		db,
		io.Discard,
		true,
		map[int64]bool{},
		*flagHome,
		1,
		encoding,
		false,
	)

	lastHeight := app.LastBlockHeight()
	height := *flagHeight
	if height == 0 {
		height = lastHeight
	}

	baseCtx := cosmos.NewContext(
		app.CommitMultiStore(),
		tmproto.Header{
			Height:  height,
			ChainID: *flagChainID,
			Time:    time.Unix(0, 0),
		},
		false,
		logger.With("module", "dryrun"),
	)
	cacheCtx, writeCache := baseCtx.CacheContext()
	_ = writeCache // NEVER CALL.

	if *flagPretendHalt {
		app.ThorchainKeeperForDryrun().SetMimir(cacheCtx, "HaltChainGlobal", 1)
	}

	mgr := mayachain.NewManagers(
		app.ThorchainKeeperForDryrun(),
		encoding.Marshaler,
		app.BankKeeperForDryrun(),
		app.AccountKeeperForDryrun(),
		app.TransferKeeperForDryrun(),
		app.ThorchainStoreKeyForDryrun(),
	)
	mayachain.ForceMgrVersionForDryrun(mgr, target)

	// -------- pre-state capture --------
	rep := &report{
		Label:          *flagLabel(),
		Timestamp:      time.Now().UTC(),
		HomePath:       *flagHome,
		ChainID:        *flagChainID,
		Height:         height,
		SnapshotHeight: lastHeight,
		TargetVersion:  target.String(),
		Model:          "Aaluxx-2026-09-25",
	}
	attackerAddr, honestLPAddr, arbLinkStr, _treasuryAddr, burn30M, linkBCBurn, linkBAStays := mayachain.V133Constants()
	_ = _treasuryAddr
	_ = linkBAStays

	// Build a pin lookup for per-pool report annotation.
	modelledCuts := mayachain.V133ModelledPools()
	pinByAsset := make(map[string]mayachain.V133PoolCut, len(modelledCuts))
	for _, c := range modelledCuts {
		pinByAsset[c.Asset] = c
	}

	poolNames := mayachain.V133Pools()
	pre := make([]poolRow, len(poolNames))
	k := mgr.Keeper()
	for i, name := range poolNames {
		asset, err := common.NewAsset(name)
		if err != nil {
			fatal("bad pool name %q: %v", name, err)
		}
		p, err := k.GetPool(cacheCtx, asset)
		if err != nil {
			fatal("pre-state GetPool %s: %v", name, err)
		}
		class := "untouched"
		row := poolRow{
			Asset:               name,
			BalanceCacaoBefore:  p.BalanceCacao.String(),
			BalanceAssetBefore:  p.BalanceAsset.String(),
			PendingInboundCacao: p.PendingInboundCacao.String(),
		}
		if cut, ok := pinByAsset[name]; ok {
			class = "modelled"
			row.CacaoAddPin = cosmos.NewUint(cut.CacaoAddBase).String()
			row.CacaoSubPin = cosmos.NewUint(cut.CacaoSubBase).String()
			row.AssetSubPin = cosmos.NewUint(cut.AssetSubBase).String()
			row.FinalCacaoPin = cosmos.NewUint(cut.FinalCacaoBase).String()
		} else if mayachain.V133IsExpectedStaged(name) {
			class = "staged-zero"
		}
		row.Class = class
		pre[i] = row
	}
	arbLinkAsset, err := common.NewAsset(arbLinkStr)
	if err != nil {
		fatal("bad ARB.LINK asset key: %v", err)
	}
	arbLinkPre, err := k.GetPool(cacheCtx, arbLinkAsset)
	if err != nil {
		fatal("pre-state GetPool ARB.LINK: %v", err)
	}

	attackerAcc, err := sdk.AccAddressFromBech32(attackerAddr)
	if err != nil {
		fatal("parse attacker addr: %v", err)
	}
	attackerBalPre := cacaoBalance(k, cacheCtx, attackerAcc)
	asgardPre := k.GetRuneBalanceOfModule(cacheCtx, mayachain.AsgardName)
	supplyPre := k.GetTotalSupply(cacheCtx, common.BaseNative)

	// Capture K (honest LP make-good = ARB.LINK LP row CacaoDepositValue)
	// BEFORE the migration runs — that is what S2 will read and mint into
	// AsgardName as part of (M + K) in S8. Reading the honest LP's ACCOUNT
	// bank balance post-migration gives a stale display value.
	honestLPMakeGoodPre := cosmos.ZeroUint()
	honestLP, hlpErr := k.GetLiquidityProvider(cacheCtx, arbLinkAsset, common.Address(honestLPAddr))
	if hlpErr == nil {
		honestLPMakeGoodPre = honestLP.CacaoDepositValue
	}

	rep.AttackerCacaoBefore = attackerBalPre.String()
	rep.AsgardCacaoBefore = asgardPre.String()
	rep.SupplyBefore = supplyPre.String()
	rep.Burn30M = cosmos.NewUint(burn30M).String()
	rep.LinkBCBurn = cosmos.NewUint(linkBCBurn).String()
	rep.PhysicalBurnTotal = cosmos.NewUint(burn30M).Add(cosmos.NewUint(linkBCBurn)).String()

	if *flagFixture != "" {
		writeFixture(cacheCtx, k, height, poolNames, arbLinkAsset, attackerAcc, honestLPAddr)
		return
	}

	dvPre, dvPreRows := captureDepositValues(cacheCtx, k)

	// -------- run the migration --------
	start := time.Now()
	migErr := mayachain.RunV133Dryrun(cacheCtx, mgr)
	rep.RuntimeSeconds = time.Since(start).Seconds()
	if migErr != nil {
		rep.MigrationOK = false
		rep.MigrationError = migErr.Error()
	} else {
		rep.MigrationOK = true
	}

	// -------- post-state capture --------
	post := make([]poolRow, len(poolNames))
	sumBC := cosmos.ZeroUint()
	sumPEND := cosmos.ZeroUint()
	sumBCafterPending := cosmos.ZeroUint()
	for i, name := range poolNames {
		asset, _ := common.NewAsset(name)
		p, _ := k.GetPool(cacheCtx, asset)
		row := pre[i]
		row.BalanceCacaoAfter = p.BalanceCacao.String()
		row.BalanceAssetAfter = p.BalanceAsset.String()
		row.PendingInboundCacao = p.PendingInboundCacao.String()
		row.BalanceCacaoDelta = signedSubStr(mustUint(pre[i].BalanceCacaoBefore), p.BalanceCacao)
		row.BalanceAssetDelta = signedSubStr(mustUint(pre[i].BalanceAssetBefore), p.BalanceAsset)
		post[i] = row
		sumBC = sumBC.Add(mustUint(pre[i].BalanceCacaoBefore))
		sumPEND = sumPEND.Add(mustUint(pre[i].PendingInboundCacao))
		sumBCafterPending = sumBCafterPending.Add(p.BalanceCacao).Add(p.PendingInboundCacao)
	}

	arbLinkPost, _ := k.GetPool(cacheCtx, arbLinkAsset)
	rep.ArbLink = poolRow{
		Asset:               arbLinkStr,
		Class:               "ragnarok",
		BalanceCacaoBefore:  arbLinkPre.BalanceCacao.String(),
		BalanceCacaoAfter:   arbLinkPost.BalanceCacao.String(),
		BalanceAssetBefore:  arbLinkPre.BalanceAsset.String(),
		BalanceAssetAfter:   arbLinkPost.BalanceAsset.String(),
		PendingInboundCacao: arbLinkPost.PendingInboundCacao.String(),
	}

	attackerBalPost := cacaoBalance(k, cacheCtx, attackerAcc)
	asgardPost := k.GetRuneBalanceOfModule(cacheCtx, mayachain.AsgardName)
	supplyPost := k.GetTotalSupply(cacheCtx, common.BaseNative)

	rep.AttackerCacaoAfter = attackerBalPost.String()
	rep.AsgardCacaoAfter = asgardPost.String()
	rep.SupplyAfter = supplyPost.String()
	rep.SupplyDelta = signedDelta(supplyPre, supplyPost)
	rep.YBurn = attackerBalPre.String()
	rep.BC = sumBC.String()
	rep.PEND = sumPEND.String()

	// GAP = BC + PEND - asgardPre
	gap := cosmos.ZeroUint()
	sum := sumBC.Add(sumPEND)
	if sum.GT(asgardPre) {
		gap = sum.Sub(asgardPre)
	}
	rep.GAP = gap.String()

	// Aaluxx M mint = GAP + LinkBCBurn.
	if rep.MigrationOK {
		rep.Mmint = gap.Add(cosmos.NewUint(linkBCBurn)).String()
	}
	rep.HonestLPMakeGood = honestLPMakeGoodPre.String()

	rep.S9PoolSumAfter = sumBCafterPending.String()
	rep.S9AsgardAfter = asgardPost.String()
	rep.S9Invariant = sumBCafterPending.Equal(asgardPost)
	rep.Pools = post
	dvPost, dvPostRows := captureDepositValues(cacheCtx, k)
	rep.DepositValuesBefore, rep.DepositValuesAfter = dvPre, dvPost
	for key, v := range dvPostRows {
		if dvPreRows[key] != v {
			rep.LPRecordsChanged++
		}
	}

	// -------- post-migration cache state hash --------
	rep.PostCacheStateHash = hashPostState(rep)

	// -------- emit --------
	out, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		fatal("json marshal: %v", err)
	}
	fmt.Println(string(out))
}

// -------- helpers --------

func setupCosmosConfig() {
	c := cosmos.GetConfig()
	c.SetBech32PrefixForAccount(cmd.Bech32PrefixAccAddr, cmd.Bech32PrefixAccPub)
	c.SetBech32PrefixForValidator(cmd.Bech32PrefixValAddr, cmd.Bech32PrefixValPub)
	c.SetBech32PrefixForConsensusNode(cmd.Bech32PrefixConsAddr, cmd.Bech32PrefixConsPub)
	c.SetCoinType(cmd.BASEChainCoinType)
	c.SetPurpose(cmd.BASEChainCoinPurpose)
}

func buildLogger() log.Logger {
	if *flagJSONOnly {
		return log.NewNopLogger()
	}
	l := log.NewTMLogger(log.NewSyncWriter(os.Stderr))
	switch *flagLogLevel {
	case "off":
		return log.NewNopLogger()
	case "error":
		return log.NewFilter(l, log.AllowError())
	case "debug":
		return log.NewFilter(l, log.AllowDebug())
	default:
		return log.NewFilter(l, log.AllowInfo())
	}
}

func cacaoBalance(k interface {
	GetBalance(cosmos.Context, sdk.AccAddress) sdk.Coins
}, ctx cosmos.Context, acc sdk.AccAddress,
) cosmos.Uint {
	bal := k.GetBalance(ctx, acc)
	for _, c := range bal {
		if c.Denom == common.BaseNative.Native() {
			return cosmos.NewUintFromBigInt(c.Amount.BigInt())
		}
	}
	return cosmos.ZeroUint()
}

func mustUint(s string) cosmos.Uint {
	u, err := cosmos.ParseUint(s)
	if err != nil {
		return cosmos.ZeroUint()
	}
	return u
}

func signedSubStr(a, b cosmos.Uint) string {
	if a.GTE(b) {
		return a.Sub(b).String()
	}
	return "-" + b.Sub(a).String()
}

func signedDelta(before, after cosmos.Uint) string {
	if after.GTE(before) {
		return "+" + after.Sub(before).String()
	}
	return "-" + before.Sub(after).String()
}

func hashPostState(r *report) string {
	rows := make([]poolRow, len(r.Pools))
	copy(rows, r.Pools)
	sort.Slice(rows, func(i, j int) bool { return rows[i].Asset < rows[j].Asset })
	h := sha256.New()
	for _, row := range rows {
		fmt.Fprintf(h, "P|%s|%s|%s|%s|%s\n",
			row.Asset, row.BalanceCacaoAfter, row.BalanceAssetAfter,
			row.PendingInboundCacao, row.Class)
	}
	fmt.Fprintf(h, "L|%s|%s|%s|%s|%s\n",
		r.ArbLink.Asset, r.ArbLink.BalanceCacaoAfter, r.ArbLink.BalanceAssetAfter,
		r.ArbLink.PendingInboundCacao, r.ArbLink.Class)
	fmt.Fprintf(h, "A|%s|%s|%s|%s|%s|%s\n",
		r.AttackerCacaoAfter, r.AsgardCacaoAfter, r.SupplyAfter,
		r.Mmint, r.YBurn, r.HonestLPMakeGood)
	fmt.Fprintf(h, "I|%v|%s|%s\n", r.S9Invariant, r.S9PoolSumAfter, r.S9AsgardAfter)
	return hex.EncodeToString(h.Sum(nil))
}

func flagLabel() *string {
	if *flagRunLabel == "" {
		s := fmt.Sprintf("pid=%d ts=%d", os.Getpid(), time.Now().UnixNano())
		return &s
	}
	return flagRunLabel
}

func fatal(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, "dry-run-v133: "+format+"\n", args...)
	os.Exit(2)
}

// -------- static assertions --------
// Compile-time proof: these symbols are the ones the migration touches.
// If x/mayachain renames any of them, we want the harness to break at
// build time, not at run time.
var (
	_ = mayachain.RunV133Dryrun
	_ = mayachain.ForceMgrVersionForDryrun
	_ = mayachain.NewManagers
	_ = mayachain.AsgardName
	_ = mayachain.V133ModelledPools
	_ = mayachain.V133IsExpectedStaged
	_ = common.BaseNative
	_ = authtypes.NewModuleAddress
	_ = banktypes.ModuleName
)

// captureDepositValues sums every LP record's deposit values (the ILP
// basis) across all pools and returns per-record values for diffing.
func captureDepositValues(ctx cosmos.Context, k keeper.Keeper) (depositValues, map[string]string) {
	out := depositValues{Asset: map[string]string{}}
	rows := map[string]string{}
	cacao := cosmos.ZeroUint()
	var assets []common.Asset
	pit := k.GetPoolIterator(ctx)
	for ; pit.Valid(); pit.Next() {
		var p types.Pool
		k.Cdc().MustUnmarshal(pit.Value(), &p)
		assets = append(assets, p.Asset)
	}
	pit.Close()
	for _, a := range assets {
		sumAsset := cosmos.ZeroUint()
		it := k.GetLiquidityProviderIterator(ctx, a)
		for ; it.Valid(); it.Next() {
			var lp types.LiquidityProvider
			k.Cdc().MustUnmarshal(it.Value(), &lp)
			out.Records++
			cacao = cacao.Add(lp.CacaoDepositValue)
			sumAsset = sumAsset.Add(lp.AssetDepositValue)
			rows[a.String()+"|"+lp.CacaoAddress.String()+"|"+lp.AssetAddress.String()] = lp.CacaoDepositValue.String() + "/" + lp.AssetDepositValue.String()
		}
		it.Close()
		if !sumAsset.IsZero() {
			out.Asset[a.String()] = sumAsset.String()
		}
	}
	out.Cacao = cacao.String()
	return out, rows
}
