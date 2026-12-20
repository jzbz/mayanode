package actors

import (
	"fmt"
	"strings"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// RagnarokPoolActor
////////////////////////////////////////////////////////////////////////////////////////

type RagnarokPoolActor struct {
	Actor // Embedded actor state and ops.

	asset    common.Asset // Target pool asset for ragnarok.
	testPath testPath     // Scenario selection for ragnarok tests.

	lpBalances []lpBalance // Cached LP balances for verification/bonding.
	bondTxSent bool        // Marks that bond transactions were broadcast.

	ragnarokAttempted      bool      // Marks initial ragnarok mimir broadcast attempt.
	ragnarokAttemptAt      time.Time // Time when ragnarok mimir was broadcast.
	ragnarokBlockedChecked bool      // Marks that ragnarok-blocked state was checked.

	lastPoolStatus   string    // Last observed pool status.
	lastPoolStatusAt time.Time // Time of last pool status log.
}

type lpBalance struct {
	account    *Account
	assetAddr  common.Address
	cacaoAddr  common.Address
	assetStart cosmos.Uint
	cacaoStart cosmos.Uint
}

type testPath int8

const (
	TestRagnarokWithForcedLPWithdraw testPath = iota
	TestRagnarokWithUnbond
)

// NewRagnarokPoolActor builds a per-asset ragnarok scenario with two test paths:
//
//   - TestRagnarokWithForcedLPWithdraw
//     pauses LPs (PauseLP<CHAIN>) so withdrawals fail, triggers ragnarok
//     via RAGNAROK-<ASSET>, confirms the pool remains, then enables
//     RagnarokForceRemoveLP to force LP removal and allow ragnarok to complete.
//     This validates force-removal behavior and skips refund balance checks.
//
//   - TestRagnarokWithUnbond
//     bonds LP units to a node so ragnarok is blocked by bonded liquidity,
//     confirms the pool stays available, then enables RagnarokWithBondEnabled
//     to allow ragnarok to proceed and verifies refunds.
func NewRagnarokPoolActor(asset common.Asset, testPath testPath) *Actor {
	a := &RagnarokPoolActor{
		Actor: Actor{
			Name:    fmt.Sprintf("Ragnarok-%s", asset),
			Timeout: 4 * time.Minute,
			Ops:     []Op{},
		},
		asset:    asset,
		testPath: testPath,
	}

	// reset bond-enabled mimir before per-chain ragnarok
	a.Ops = append(a.Ops, a.resetRagnarokWithBondEnabled)

	// cache user-account LP balances for verification/bonding
	a.Ops = append(a.Ops, a.cacheLPBalances)

	if testPath == TestRagnarokWithForcedLPWithdraw {
		// pause LPs so withdrawals fail until force-remove is enabled
		a.Ops = append(a.Ops, a.pauseLP)

		// ensure force-remove is disabled before first ragnarok attempt
		a.Ops = append(a.Ops, a.resetRagnarokForceRemoveLP)

		// send ragnarok mimir from admin
		a.Ops = append(a.Ops, a.sendRagnarokMimir)

		// verify pool removal
		a.Ops = append(a.Ops, a.verifyPoolRemoval)
	} else {
		// bond LP units to a node to exercise ragnarok with bonded liquidity
		a.Ops = append(a.Ops, a.bondLP)

		// send ragnarok mimir from admin
		a.Ops = append(a.Ops, a.sendRagnarokMimir)

		// verify l1 balances
		a.Ops = append(a.Ops, a.verifyL1Balances)

		// verify cacao balances
		a.Ops = append(a.Ops, a.verifyCacaoBalances)

		// verify pool removal
		a.Ops = append(a.Ops, a.verifyPoolRemoval)
	}

	return &a.Actor
}

////////////////////////////////////////////////////////////////////////////////////////
// Ops
////////////////////////////////////////////////////////////////////////////////////////

func (a *RagnarokPoolActor) cacheLPBalances(config *OpConfig) OpResult {
	// Fetch LPs to seed balance tracking and bond targeting.
	lps, err := mayanode.GetLiquidityProviders(a.asset)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to get liquidity providers")
		return OpResult{
			Continue: false,
		}
	}
	// map lps by address pair for quick lookup
	lpMap := make(map[string]struct {
		assetAddr common.Address
		cacaoAddr common.Address
	})
	for _, lp := range lps {
		// Single-sided LPs, such as the pol_reserve module, have no address pair.
		if lp.AssetAddress == nil || lp.CacaoAddress == nil {
			continue
		}
		key := fmt.Sprintf("%s|%s", *lp.AssetAddress, *lp.CacaoAddress)
		lpMap[key] = struct {
			assetAddr common.Address
			cacaoAddr common.Address
		}{
			assetAddr: common.Address(*lp.AssetAddress),
			cacaoAddr: common.Address(*lp.CacaoAddress),
		}
	}

	for _, account := range config.UserAccounts {
		// Find lp addresses for user account
		l1Addr, err := account.GetAddress(a.asset.Chain)
		if err != nil {
			continue
		}
		mayaAddr, err := account.GetAddress(common.BASEChain)
		if err != nil {
			continue
		}
		key := fmt.Sprintf("%s|%s", l1Addr, mayaAddr)
		lpAddrs, ok := lpMap[key]
		if !ok {
			continue
		}

		// Snapshot balances for refund verification in the bonded-liquidity path.
		client, ok := account.ChainClients[a.asset.Chain]
		if !ok {
			a.Log().Error().
				Stringer("asset", a.asset).
				Str("user", account.Name()).
				Msg("missing chain client for asset")
			return OpResult{
				Finish: true,
				Error:  fmt.Errorf("missing chain client for %s", a.asset.Chain),
			}
		}

		l1Acct, err := client.GetAccount(nil)
		if err != nil {
			a.Log().Warn().Err(err).Msg("failed to get L1 account")
			return OpResult{
				Continue: false,
			}
		}
		assetStart := l1Acct.Coins.GetCoin(a.asset).Amount

		mayaBalance, err := mayanode.GetBalances(lpAddrs.cacaoAddr)
		if err != nil {
			a.Log().Warn().Err(err).Msg("failed to get CACAO balance")
			return OpResult{
				Continue: false,
			}
		}
		cacaoStart := mayaBalance.GetCoin(common.BaseAsset()).Amount

		a.lpBalances = append(a.lpBalances, lpBalance{
			account:    account,
			assetAddr:  lpAddrs.assetAddr,
			cacaoAddr:  lpAddrs.cacaoAddr,
			assetStart: assetStart,
			cacaoStart: cacaoStart,
		})
		a.Log().Info().Msgf("tracking %s LP for %s, asset_bal: %s, cacao_bal: %s", a.asset, account.Name(), assetStart, cacaoStart)
	}

	if len(a.lpBalances) == 0 {
		// If no LPs found, check if the pool is already in a ragnaroked state
		// (e.g. second Ragnarok run after first already cleared all LPs).
		pool, poolErr := mayanode.GetPool(a.asset)
		if poolErr != nil && mayanode.IsPoolNotFound(poolErr) {
			a.Log().Info().Msgf("pool %s already removed (prior ragnarok), skipping", a.asset)
			return OpResult{Finish: true}
		}
		if poolErr == nil && a.asset.IsGasAsset() && pool.Status == "Suspended" && pool.BalanceCacao == "0" {
			a.Log().Info().Msgf("pool %s already suspended with 0 CACAO (prior ragnarok), skipping", a.asset)
			return OpResult{Finish: true}
		}
		a.Log().Info().Msgf("no LPs tracked for %s, skipping balance checks", a.asset.Chain)
		return OpResult{Continue: true}
	}

	a.Log().Info().Int("lp_count", len(a.lpBalances)).Msg("cached LP balances")
	return OpResult{Continue: true}
}

func (a *RagnarokPoolActor) resetRagnarokWithBondEnabled(config *OpConfig) OpResult {
	if err := a.broadcastMimir(config, "RagnarokWithBondEnabled", 0, "reset bond-enabled mimir"); err != nil {
		return OpResult{Continue: false}
	}
	return OpResult{Continue: true}
}

func (a *RagnarokPoolActor) resetRagnarokForceRemoveLP(config *OpConfig) OpResult {
	if err := a.broadcastMimir(config, "RagnarokForceRemoveLP", 0, "reset force-remove LP mimir"); err != nil {
		return OpResult{Continue: false}
	}
	return OpResult{Continue: true}
}

func (a *RagnarokPoolActor) pauseLP(config *OpConfig) OpResult {
	key := fmt.Sprintf("PauseLP%s", a.asset.Chain)
	if err := a.broadcastMimir(config, key, 1, "pause LPs for ragnarok"); err != nil {
		return OpResult{Continue: false}
	}
	return OpResult{Continue: true}
}

func (a *RagnarokPoolActor) bondLP(config *OpConfig) OpResult {
	if len(a.lpBalances) == 0 {
		a.Log().Error().Msg("no LP for bonding")
		return OpResult{Finish: false, Error: fmt.Errorf("no LP for bonding")}
	}

	// Select the first LP for bonding.
	targetAccount := a.lpBalances[0].account
	targetCacao := a.lpBalances[0].cacaoAddr
	targetAsset := a.lpBalances[0].assetAddr

	// Find the exact LP record for the selected account.
	lps, err := mayanode.GetLiquidityProviders(a.asset)
	if err != nil {
		return OpResult{Finish: false, Error: err}
	}
	lpRecord := a.findBondTargetLP(lps, targetCacao, targetAsset)
	if lpRecord == nil {
		return OpResult{Finish: false, Error: fmt.Errorf("no matching LP record found for bonding")}
	}

	// If already bonded continue with next step.
	if len(lpRecord.BondedNodes) > 0 {
		a.Log().Info().Msg("LP already bonded")
		return OpResult{Continue: true}
	}

	if a.bondTxSent {
		// Wait until the bonded state is visible in the LP record.
		a.Log().Info().Msg("waiting for LP bond to be confirmed in lp records...")
		return OpResult{Continue: false}
	}

	units, err := cosmos.ParseUint(lpRecord.Units)
	if err != nil {
		return OpResult{Finish: false, Error: fmt.Errorf("failed to parse LP units for bonding: %w", err)}
	}
	if units.IsZero() {
		// Can't bond LPs with zero units.
		return OpResult{Finish: false, Error: fmt.Errorf("can't bond LPs with zero units")}
	}

	// Bond half the LP units so some remain unbonded.
	bondUnits := units.QuoUint64(2)

	// Fetch node (node[0]) address.
	nodeAddr, err := config.NodeAccounts[0].GetAddress(common.BASEChain)
	if err != nil {
		return OpResult{Finish: false, Error: fmt.Errorf("failed to get node address: %w", err)}
	}
	nodeAcc, err := nodeAddr.AccAddress()
	if err != nil {
		return OpResult{Finish: false, Error: fmt.Errorf("failed to get node acc address: %w", err)}
	}

	// Fetch LP provider address.
	providerAcc, err := targetCacao.AccAddress()
	if err != nil {
		return OpResult{Finish: false, Error: fmt.Errorf("failed to get bond provider acc address: %w", err)}
	}

	// Broadcast "add provider" and "bond units".
	// Ensure the LP account is not in use before we broadcast the bond txs
	if !targetAccount.Acquire() {
		a.Log().Info().Msg("bonding account in use, waiting...")
		return OpResult{Continue: false}
	}
	defer targetAccount.Release()

	// 1) Whitelist LP as a bond provider to the node.
	whitelistMemo := fmt.Sprintf("bond:::%s:%s", nodeAcc, providerAcc)
	whitelistMsg := types.NewMsgDeposit(
		common.NewCoins(common.NewCoin(common.BaseAsset(), cosmos.NewUint(common.One))),
		whitelistMemo,
		nodeAcc,
	)
	_, err = a.broadcastWithValidatorRetry(config, whitelistMsg, "whitelist bond provider")
	if err != nil {
		if !isSequenceMismatchErr(err) {
			a.Log().Error().Err(err).Msg("failed to whitelist bond provider")
		}
		return OpResult{
			Continue: false,
		}
	}

	// 2) Bond LP units to the node.
	bondTxAmount := cosmos.NewUint(common.One)
	bondMemo := fmt.Sprintf("bond:%s:%s:%s", a.asset, bondUnits, nodeAcc)
	bondMsg := types.NewMsgDeposit(
		common.NewCoins(common.NewCoin(common.BaseAsset(), bondTxAmount)),
		bondMemo,
		providerAcc,
	)
	var txid common.TxID
	txid, err = targetAccount.Mayachain.Broadcast(bondMsg)
	if err != nil {
		a.Log().Info().Err(err).Msg("fail to broadcast bond tx, retry...")
		return OpResult{Continue: false}
	} else {
		a.Log().Info().Stringer("txid", txid).Msg("bonded LP units")
	}

	a.bondTxSent = true
	return OpResult{Continue: false}
}

func (a *RagnarokPoolActor) broadcastMimir(config *OpConfig, key string, value int64, successMsg string) error {
	node := config.AdminAccount
	// try to acquire the admin account
	if !node.Acquire() {
		return fmt.Errorf("node account in use")
	}
	defer node.Release()

	accAddr, err := node.GetMayaAddress()
	if err != nil {
		return fmt.Errorf("failed to get maya address")
	}
	mimirMsg := types.NewMsgMimir(key, value, accAddr)
	txid, err := node.Mayachain.Broadcast(mimirMsg)
	if err != nil {
		return err
	}
	a.Log().Info().
		Stringer("txid", txid).
		Str("key", key).
		Int64("value", value).
		Msg("broadcasted admin mimir tx")

	return nil
}

func (a *RagnarokPoolActor) sendRagnarokMimir(config *OpConfig) OpResult {
	// 1) First attempt: send ragnarok without bond-enabled gate.
	if !a.ragnarokAttempted {
		key := fmt.Sprintf("RAGNAROK-%s", a.asset.MimirString())
		if err := a.broadcastMimir(config, key, 1, "broadcasted ragnarok mimir without bond-enabled gate"); err != nil {
			if strings.Contains(err.Error(), "incorrect account sequence") {
				a.Log().Info().Msg("account sequence error, retrying...")
			} else {
				a.Log().Error().Err(err).Msg("failed to broadcast mimir retrying...")
			}
			return OpResult{Continue: false}
		}

		a.ragnarokAttempted = true
		a.ragnarokAttemptAt = time.Now()
		return OpResult{Continue: false}
	}

	// 2) Validate ragnarok was blocked until the gate is opened.
	if !a.ragnarokBlockedChecked {
		// Give the chain time to process and then verify ragnarok was blocked.
		if time.Since(a.ragnarokAttemptAt) < 15*time.Second {
			return OpResult{Continue: false}
		}
		pool, err := mayanode.GetPool(a.asset)
		if err != nil {
			if a.testPath == TestRagnarokWithForcedLPWithdraw && mayanode.IsPoolNotFound(err) {
				return OpResult{
					Finish: true,
					Error:  fmt.Errorf("ragnarok unexpectedly completed before force-remove LP was enabled"),
				}
			}
			return OpResult{Finish: true, Error: err}
		}
		if a.testPath == TestRagnarokWithForcedLPWithdraw {
			if a.asset.IsGasAsset() && pool.Status == "Suspended" && pool.BalanceCacao == "0" {
				return OpResult{
					Finish: true,
					Error:  fmt.Errorf("ragnarok unexpectedly completed before force-remove LP was enabled"),
				}
			}
		} else {
			// Pool should remain available if bonded liquidity blocked ragnarok.
			if pool.Status != "Available" {
				return OpResult{
					Finish: true,
					Error:  fmt.Errorf("ragnarok should be blocked with bonded liquidity, got pool status %s", pool.Status),
				}
			}
		}
		a.ragnarokBlockedChecked = true
		return OpResult{Continue: false}
	}

	if a.testPath == TestRagnarokWithForcedLPWithdraw {
		// 3.a) Enable ragnarok force-remove LPs and finish.
		if err := a.broadcastMimir(config, "RagnarokForceRemoveLP", 1, "broadcasted force-remove LP mimir"); err != nil {
			return OpResult{Continue: false}
		}
		a.Log().Info().Msg("RagnarokForceRemoveLP mimir set to 1")
		return OpResult{Continue: true}
	} else { // TestRagnarokWithUnbond
		// 3.b) Enable ragnarok with bonded LPs and finish.
		if err := a.broadcastMimir(config, "RagnarokWithBondEnabled", 1, "broadcasted bond-enabled mimir"); err != nil {
			return OpResult{Continue: false}
		}

		a.Log().Info().Msg("RagnarokWithBondEnabled mimir set to 1")
		return OpResult{Continue: true}
	}
}

func (a *RagnarokPoolActor) verifyBalances(
	fetch func(lpBalance) (cosmos.Uint, *OpResult),
	start func(lpBalance) cosmos.Uint,
	pendingMsg string,
	completeMsg string,
) OpResult {
	if len(a.lpBalances) == 0 {
		return OpResult{Continue: true}
	}

	pending := 0
	for _, lp := range a.lpBalances {
		// Use the provided balance fetcher to keep chain-specific logic isolated.
		current, result := fetch(lp)
		if result != nil {
			return *result
		}
		if current.LTE(start(lp)) {
			pending++
		}
	}

	if pending > 0 {
		a.Log().Info().Int("pending", pending).Msg(pendingMsg)
		return OpResult{
			Continue: false,
		}
	}

	a.Log().Info().Msg(completeMsg)
	return OpResult{
		Continue: true,
	}
}

func (a *RagnarokPoolActor) verifyL1Balances(config *OpConfig) OpResult {
	return a.verifyBalances(
		func(lp lpBalance) (cosmos.Uint, *OpResult) {
			client, ok := lp.account.ChainClients[a.asset.Chain]
			if !ok {
				a.Log().Error().
					Stringer("asset", a.asset).
					Str("user", lp.account.Name()).
					Msg("missing chain client for asset")
				return cosmos.ZeroUint(), &OpResult{
					Finish: true,
					Error:  fmt.Errorf("missing chain client for %s", a.asset.Chain),
				}
			}
			l1Acct, err := client.GetAccount(nil)
			if err != nil {
				a.Log().Warn().Err(err).Msg("failed to get L1 account")
				return cosmos.ZeroUint(), &OpResult{
					Continue: false,
				}
			}

			return l1Acct.Coins.GetCoin(a.asset).Amount, nil
		},
		func(lp lpBalance) cosmos.Uint {
			return lp.assetStart
		},
		"waiting for L1 ragnarok refunds",
		"all L1 ragnarok refunds complete",
	)
}

func (a *RagnarokPoolActor) verifyCacaoBalances(config *OpConfig) OpResult {
	return a.verifyBalances(
		func(lp lpBalance) (cosmos.Uint, *OpResult) {
			balances, err := mayanode.GetBalances(lp.cacaoAddr)
			if err != nil {
				a.Log().Warn().Err(err).Msg("failed to get CACAO balance")
				return cosmos.ZeroUint(), &OpResult{
					Continue: false,
				}
			}
			return balances.GetCoin(common.BaseAsset()).Amount, nil
		},
		func(lp lpBalance) cosmos.Uint {
			return lp.cacaoStart
		},
		"waiting for CACAO ragnarok refunds",
		"all CACAO ragnarok refunds complete",
	)
}

func (a *RagnarokPoolActor) verifyPoolRemoval(config *OpConfig) OpResult {
	// Pool removal (or gas-pool suspension) indicates ragnarok completed.
	pool, err := mayanode.GetPool(a.asset)
	if err != nil {
		if mayanode.IsPoolNotFound(err) {
			a.Log().Info().Msg("pool removed")
			return a.finishWithCleanup(config)
		}
		a.Log().Error().Err(err).Msg("failed to get pool")
		return OpResult{
			Continue: false,
		}
	} else {
		if a.asset.IsGasAsset() && pool.Status == "Suspended" && pool.BalanceCacao == "0" {
			a.Log().Info().Msg("gas pool suspended")
			return a.finishWithCleanup(config)
		}
		a.logPoolStatus(pool)
	}

	return OpResult{
		Continue: false,
	}
}

func (a *RagnarokPoolActor) findBondTargetLP(lps []openapi.LiquidityProvider, targetCacao, targetAsset common.Address) *openapi.LiquidityProvider {
	// Match the provided cacao + asset address pair to the LP record.
	for i := range lps {
		lp := &lps[i]
		if lp.AssetAddress == nil || lp.CacaoAddress == nil {
			continue
		}
		if common.Address(*lp.CacaoAddress).Equals(targetCacao) &&
			common.Address(*lp.AssetAddress).Equals(targetAsset) {
			return lp
		}
	}

	return nil
}

func (a *RagnarokPoolActor) finishWithCleanup(config *OpConfig) OpResult {
	if a.testPath == TestRagnarokWithForcedLPWithdraw {
		key := fmt.Sprintf("PauseLP%s", a.asset.Chain)
		if err := a.broadcastMimir(config, key, 0, "reset pause LP mimir"); err != nil {
			return OpResult{Continue: false}
		}
		if err := a.broadcastMimir(config, "RagnarokForceRemoveLP", 0, "reset force-remove LP mimir"); err != nil {
			return OpResult{Continue: false}
		}
	}
	return OpResult{Finish: true}
}

func (a *RagnarokPoolActor) logPoolStatus(pool openapi.Pool) {
	const minInterval = 15 * time.Second
	if time.Since(a.lastPoolStatusAt) < minInterval && pool.Status == a.lastPoolStatus {
		return
	}
	a.lastPoolStatus = pool.Status
	a.lastPoolStatusAt = time.Now()
	a.Log().Info().
		Str("status", pool.Status).
		Str("pool_units", pool.PoolUnits).
		Str("lp_units", pool.LPUnits).
		Str("balance_asset", pool.BalanceAsset).
		Str("balance_cacao", pool.BalanceCacao).
		Msg("pool still present")
}

func (a *RagnarokPoolActor) broadcastWithValidatorRetry(config *OpConfig, msg sdk.Msg, action string) (common.TxID, error) {
	const (
		maxAttempts      = 3
		blockWaitTimeout = 15 * time.Second
	)
	if len(config.NodeAccounts) == 0 {
		return common.BlankTxID, fmt.Errorf("no validator nodes available for %s", action)
	}

	var lastErr error
attemptLoop:
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		for idx, node := range config.NodeAccounts {
			if node == nil {
				continue
			}
			matches, err := msgSignerMatchesNode(msg, node)
			if err != nil {
				lastErr = err
				continue
			}
			if !matches {
				continue
			}
			if !node.Acquire() {
				continue
			}
			txid, err := node.Mayachain.Broadcast(msg)
			node.Release()
			if err == nil {
				return txid, nil
			}
			lastErr = err
			if isSequenceMismatchErr(err) {
				a.Log().Info().
					Err(err).
					Int("attempt", attempt).
					Int("node_index", idx).
					Str("action", action).
					Msg("sequence mismatch; waiting for next block before retry")
				if waitErr := waitForNextMayaBlock(blockWaitTimeout); waitErr != nil {
					a.Log().Warn().Err(waitErr).Str("action", action).Msg("failed waiting for next block after sequence mismatch")
				}
				continue attemptLoop
			}
		}
	}
	if lastErr == nil {
		return common.BlankTxID, fmt.Errorf("no validator nodes available for %s", action)
	}
	return common.BlankTxID, lastErr
}

func msgSignerMatchesNode(msg sdk.Msg, node *Account) (bool, error) {
	nodeAddr, err := node.GetMayaAddress()
	if err != nil {
		return false, err
	}
	if msg.GetSigners()[0].String() == nodeAddr.String() {
		return true, nil
	}
	return false, nil
}

func waitForNextMayaBlock(timeout time.Duration) error {
	block, err := mayanode.GetBlock(0)
	if err != nil {
		return err
	}
	startHeight := block.Header.Height
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
		nextBlock, err := mayanode.GetBlock(0)
		if err != nil {
			continue
		}
		if nextBlock.Header.Height > startHeight {
			return nil
		}
	}
	return fmt.Errorf("timeout waiting for next block after height %d", startHeight)
}

func isSequenceMismatchErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "account sequence mismatch") ||
		strings.Contains(msg, "incorrect account sequence") ||
		strings.Contains(msg, "code:32")
}
