package actors

import (
	"fmt"
	"time"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"
	. "gitlab.com/mayachain/mayanode/test/simulation/actors/common"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	mtypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// InsolvencyActor verifies that MAYAChain halts and unhalts a chain when the
// observed onchain balance diverges from Asgard vault accounting.
//
// The actor runs a full insolvency lifecycle for one chain:
//  1. Setup: reserve one user account, discover the active Asgard vault, and
//     require that the locally controlled node signer matches the vault signer
//     for the tested chain.
//  2. Create the gap: move funds away from the Asgard-controlled onchain balance
//     through a path that the chain scanner will not turn into normal vault
//     accounting updates.
//  3. Verify halt: poll `SolvencyHalt<Chain>Chain` until MAYAChain marks the
//     chain insolvent.
//  4. Restore funds: put the real onchain balance back where solvency expects it.
//  5. Verify recovery: wait for the halt to clear, then keep checking that
//     solvency stays stable for a short window.
//  6. Optionally repeat the steal, halt, restore, and unhalt sequence, requiring
//     a newer halt height to prove reporter cadence has re-armed after recovery.
//
// Why this works:
//   - Bifrost solvency compares MAYAChain Asgard vault balances with the actual
//     onchain balance view for each active vault signer.
//   - That onchain balance view is chain-specific. ZEC uses address-balance RPC,
//     and the other supported chains use a normal account lookup by vault pubkey.
//   - On mocknet, bifrost drops any vault-adjacent tx whose memo is an exact
//     match for `simulationIgnoreMemo`, so wallet balance can move without
//     changing vault accounting. The steal helpers record the real balance delta
//     after broadcast, so fees and chain-specific spending quirks are absorbed
//     into `stolenAmount`.
//
// This actor is intended for single-node mocknet and requires the local node
// account to control the chain-specific signer of the elected inbound vault.
//
// Gap creation/recovery for supported chains sends between the vault and a user
// with `simulationIgnoreMemo`. XRD is intentionally excluded from this actor.
//
// ARB mocknet may stall without traffic, so the polling steps can submit
// zero-value self transfers to keep block production moving.
type InsolvencyActor struct {
	Actor

	chain                    common.Chain
	asset                    common.Asset
	nodeClient               LiteChainClient
	userClient               LiteChainClient
	nodeAccount              *types.Account
	userAccount              *types.Account
	userL1Address            common.Address
	asgardVaultPubKey        common.PubKey
	nodeVaultPubKey          common.PubKey
	nodeL1Address            common.Address
	stolenAmount             cosmos.Uint
	insolvencyDurationBlocks int64
	solvencyDurationBlocks   int64
	solvencyStartAt          int64
	insolvencyCycle          int
	firstHaltHeight          int64

	zecClient ZECClient
}

// Keep this memo in sync with bifrost/observer/simulation_ignore_mocknet.go.
const simulationIgnoreMemo = "MOCKNET_SIMULATION_ONLY_SKIP_OBSERVATION"

// bumpArbBlock submits a zero-value self transfer on ARB to keep block production moving.
func (a *InsolvencyActor) bumpArbBlock() {
	if !a.chain.Equals(common.ARBChain) || a.userAccount == nil || a.userL1Address.IsEmpty() {
		return
	}
	if _, err := Send(a.Log(), a.userAccount, a.userL1Address, a.asset, "tick", cosmos.ZeroUint()); err != nil {
		a.Log().Debug().Err(err).Msg("failed to send ARB tick tx")
	}
}

// NewInsolvencyActor builds the insolvency lifecycle test for one chain. The
// optional cadence re-arm pass is enabled only for a representative chain.
func NewInsolvencyActor(chain common.Chain, verifyCadenceRearm bool) *Actor {
	a := newInsolvencyActor(chain, verifyCadenceRearm)
	return &a.Actor
}

func newInsolvencyActor(chain common.Chain, verifyCadenceRearm bool) *InsolvencyActor {
	a := &InsolvencyActor{
		Actor: Actor{
			Name:    fmt.Sprintf("Insolvency-%s", chain),
			Ops:     []Op{},
			Timeout: 15 * time.Minute,
		},
		chain:                    chain,
		asset:                    chain.GetGasAsset(),
		insolvencyDurationBlocks: 3,
		solvencyDurationBlocks:   5,
		insolvencyCycle:          1,
	}

	a.SetLogger(a.Log().With().Stringer("asset", a.asset).Logger())

	a.Ops = append(a.Ops,
		a.setup,
		a.stealFunds,
		a.verifyInsolvencyHalt,
		a.verifyInsolvencyHaltDuration,
		a.restoreFunds,
		a.verifySolvencyUnhalt,
		a.verifySolvencyDuration,
	)
	if verifyCadenceRearm {
		a.Ops = append(a.Ops,
			a.startCadenceRearmCycle,
			a.stealFunds,
			a.verifyInsolvencyHalt,
			a.restoreFunds,
			a.verifySolvencyUnhalt,
		)
	}
	a.Ops = append(a.Ops, a.cleanup)

	return a
}

// setup reserves a user account and resolves the active Asgard signer and address.
// The node account is shared across concurrent insolvency actors, which use
// independent per-chain clients and never broadcast MAYAChain transactions.
func (a *InsolvencyActor) setup(config *OpConfig) OpResult {
	releaseSetupResources := func() {
		if a.userAccount != nil {
			a.userAccount.Release()
		}

		a.userAccount = nil
		a.nodeAccount = nil
		a.userClient = nil
		a.nodeClient = nil
		a.userL1Address = common.NoAddress
		a.asgardVaultPubKey = common.EmptyPubKey
		a.nodeVaultPubKey = common.EmptyPubKey
		a.nodeL1Address = common.NoAddress
		a.stolenAmount = cosmos.ZeroUint()
		a.solvencyStartAt = 0
		a.zecClient = nil
	}

	failSetup := func(err error) OpResult {
		releaseSetupResources()
		return OpResult{
			Error:  err,
			Finish: true,
		}
	}

	if config == nil {
		return failSetup(fmt.Errorf("op config is nil"))
	}
	if a.chain.Equals(common.XRDChain) {
		a.Log().Info().Msg("skipping actor: XRD insolvency flow is not implemented in InsolvencyActor")
		releaseSetupResources()
		return OpResult{Finish: true}
	}
	if len(config.NodeAccounts) == 0 {
		return failSetup(fmt.Errorf("no node accounts configured"))
	}

	nodeAccount := config.NodeAccounts[0]
	if nodeAccount == nil {
		return failSetup(fmt.Errorf("first node account is nil"))
	}
	a.nodeAccount = nodeAccount

	for _, user := range config.UserAccounts {
		if user == nil {
			continue
		}
		a.SetLogger(a.Log().With().Str("user", user.Name()).Logger())
		if !user.Acquire() {
			continue
		}
		a.userAccount = user
		break
	}
	if a.userAccount == nil {
		a.nodeAccount = nil
		a.Log().Info().Msg("no available user accounts to acquire, waiting")
		return OpResult{Continue: false}
	}

	var ok bool
	var err error

	a.userClient, ok = a.userAccount.ChainClients[a.chain]
	if !ok {
		return failSetup(fmt.Errorf("failed to get user chain client for chain %s", a.chain))
	}

	a.nodeClient, ok = a.nodeAccount.ChainClients[a.chain]
	if !ok {
		return failSetup(fmt.Errorf("failed to get node chain client for chain %s", a.chain))
	}

	a.userL1Address, err = a.userAccount.GetAddress(a.chain)
	if err != nil {
		return failSetup(fmt.Errorf("failed to get user L1 address for chain %s: %w", a.chain, err))
	}

	asgardVault, asgardVaultPubKey, err := getActiveVaultForChain(a.chain)
	if err != nil {
		return failSetup(fmt.Errorf("failed to resolve active asgard vault for chain %s: %w", a.chain, err))
	}
	asgardSignerPubKey, err := vaultSigningPubKey(asgardVault, a.chain)
	if err != nil {
		return failSetup(err)
	}
	if !a.nodeAccount.PubKey(a.chain).Equals(asgardSignerPubKey) {
		return failSetup(fmt.Errorf(
			"node pubkey %s does not match active Asgard signer %s for chain %s",
			a.nodeAccount.PubKey(a.chain),
			asgardSignerPubKey,
			a.chain,
		))
	}
	a.asgardVaultPubKey = asgardVaultPubKey
	a.nodeVaultPubKey = asgardSignerPubKey

	a.nodeL1Address, err = a.nodeVaultPubKey.GetAddress(a.chain)
	if err != nil {
		return failSetup(fmt.Errorf("failed to get Asgard L1 address for chain %s: %w", a.chain, err))
	}

	if a.chain.Equals(common.ZECChain) {
		a.zecClient, ok = a.nodeClient.(ZECClient)
		if !ok {
			return failSetup(fmt.Errorf("failed to cast node client to ZECClient for chain %s", a.chain))
		}
	}

	a.Log().Info().
		Stringer("vault_pubkey", a.asgardVaultPubKey).
		Stringer("signer_pubkey", a.nodeVaultPubKey).
		Stringer("asgard_l1_address", a.nodeL1Address).
		Stringer("user_l1_address", a.userL1Address).
		Msg("setup complete")

	return OpResult{Continue: true}
}

// stealFunds creates the wallet/accounting delta that should trigger solvency halt.
// The tx is intentionally ignored by the mocknet bifrost observer, so vault
// accounting stays unchanged while the on-chain vault wallet balance decreases.
func (a *InsolvencyActor) stealFunds(config *OpConfig) OpResult {
	a.Log().Info().
		Int("cycle", a.insolvencyCycle).
		Msg("attempting to steal funds from Asgard vault to create insolvency")

	nodeBalance, err := a.getNodeBalance()
	if err != nil {
		return OpResult{
			Error:  fmt.Errorf("failed to get Asgard balance for chain %s: %w", a.chain, err),
			Finish: true,
		}
	}
	if nodeBalance.IsZero() {
		return OpResult{
			Error:  fmt.Errorf("asgard vault %s has no %s balance to steal", a.nodeL1Address, a.asset),
			Finish: true,
		}
	}

	a.stolenAmount = nodeBalance.QuoUint64(10)
	if a.chain.Equals(common.ARBChain) {
		a.stolenAmount = nodeBalance.MulUint64(6).QuoUint64(10)
	}
	if a.stolenAmount.IsZero() {
		return OpResult{
			Error:  fmt.Errorf("calculated stolen amount is zero; node balance %s too small", nodeBalance),
			Finish: true,
		}
	}

	// This is only the target amount. Each helper overwrites it with the observed
	// balance delta so gas and change outputs are reflected in the restore step.
	var (
		txid   string
		stolen cosmos.Uint
	)

	txid, stolen, err = a.sendStealToUser(a.stolenAmount, simulationIgnoreMemo)
	if err != nil {
		return OpResult{
			Error:  fmt.Errorf("failed to execute simulation-ignore steal transaction: %w", err),
			Finish: true,
		}
	}
	a.Log().Info().
		Int("cycle", a.insolvencyCycle).
		Str("txid", txid).
		Str("memo", simulationIgnoreMemo).
		Stringer("stolen_amount", stolen).
		Str("balances", a.getBalancesStr()).
		Int64("chain_height", a.getHeight()).
		Msg("broadcasted simulation-ignore steal transaction")

	a.stolenAmount = stolen
	return OpResult{Continue: true}
}

// restoreFunds closes the induced insolvency gap using the same ignored memo so
// wallet balance rises without observation.
func (a *InsolvencyActor) restoreFunds(config *OpConfig) OpResult {
	a.Log().Info().
		Int("cycle", a.insolvencyCycle).
		Msg("attempting to restore funds to Asgard vault")

	restoreAmount := a.stolenAmount
	if restoreAmount.IsZero() {
		return OpResult{
			Error:  fmt.Errorf("restore amount is zero"),
			Finish: true,
		}
	}

	if a.chain.IsEVM() {
		account, err := a.userClient.GetAccount(nil)
		if err != nil {
			return OpResult{
				Error:  fmt.Errorf("failed to get user account balance for chain %s: %w", a.chain, err),
				Finish: true,
			}
		}
		userBal := account.Coins.GetCoin(a.asset).Amount
		if userBal.IsZero() {
			return OpResult{
				Error:  fmt.Errorf("user account has no %s balance to restore", a.asset),
				Finish: true,
			}
		}
		if userBal.LT(restoreAmount) {
			restoreAmount = userBal
		}
	}

	txid, err := Send(a.Log(), a.userAccount, a.nodeL1Address, a.asset, simulationIgnoreMemo, restoreAmount)
	if err != nil {
		return OpResult{
			Error:  fmt.Errorf("failed to execute restore transaction: %w", err),
			Finish: true,
		}
	}

	a.Log().Info().
		Int("cycle", a.insolvencyCycle).
		Str("txid", txid).
		Str("memo", simulationIgnoreMemo).
		Stringer("stolen_amount", a.stolenAmount).
		Stringer("restored_amount", restoreAmount).
		Int64("chain_height", a.getHeight()).
		Str("balances", a.getBalancesStr()).
		Msg("broadcasted simulation-ignore restore transaction")

	return OpResult{Continue: true}
}

// verifyInsolvencyHalt waits for chain halt mimir to be set.
func (a *InsolvencyActor) verifyInsolvencyHalt(config *OpConfig) OpResult {
	key := fmt.Sprintf("SolvencyHalt%sChain", a.chain)
	mimir, err := mayanode.GetMimirWithRef("SolvencyHalt%sChain", a.chain.String())
	if err != nil {
		a.Log().Error().Err(err).Str("key", key).Msg("failed to get mimir")
		return OpResult{Continue: false}
	}

	insolvent := mimir > 0
	if insolvent {
		if err := a.recordHaltHeight(mimir); err != nil {
			return OpResult{Error: err, Finish: true}
		}
		a.Log().Info().
			Int("cycle", a.insolvencyCycle).
			Bool("insolvent", true).
			Str("balances", a.getBalancesStr()).
			Int64(key, mimir).
			Int64("chain_height", a.getHeight()).
			Msg("insolvency detected as expected")
	} else {
		a.bumpArbBlock()
	}

	return OpResult{Continue: insolvent}
}

// verifyInsolvencyHaltDuration checks the halt lasts for a few MAYAChain blocks.
func (a *InsolvencyActor) verifyInsolvencyHaltDuration(config *OpConfig) OpResult {
	key := fmt.Sprintf("SolvencyHalt%sChain", a.chain)
	mimir, err := mayanode.GetMimirWithRef("SolvencyHalt%sChain", a.chain.String())
	if err != nil {
		return OpResult{
			Error:  fmt.Errorf("failed to get mimir: %w", err),
			Finish: true,
		}
	}
	if mimir <= 1 {
		return OpResult{
			Error:  fmt.Errorf("mimir %q should be > 1 but is %d", key, mimir),
			Finish: true,
		}
	}

	mayaHeight, err := a.getMayaHeight()
	if err != nil {
		return OpResult{
			Error:  fmt.Errorf("failed to fetch MAYA height while checking insolvency duration: %w", err),
			Finish: true,
		}
	}

	if a.firstHaltHeight <= 1 {
		return OpResult{
			Error:  fmt.Errorf("first insolvency halt height should be > 1 but is %d", a.firstHaltHeight),
			Finish: true,
		}
	}

	// New insolvent reports intentionally refresh the live Mimir to the current
	// MAYAChain height. Measure the duration from the first observed halt height
	// so that the refreshes prove the halt is still active instead of continually
	// moving the duration baseline forward.
	finished := a.insolvencyHaltDurationElapsed(mayaHeight)
	a.Log().Info().
		Bool("finished", finished).
		Int64("mimir", mimir).
		Int64("halt_start_maya_height", a.firstHaltHeight).
		Int64("wait_blocks", a.insolvencyDurationBlocks).
		Str("balances", a.getBalancesStr()).
		Int64("maya_height", mayaHeight).
		Int64("chain_height", a.getHeight()).
		Msg("insolvency duration check progress")

	return OpResult{Continue: finished}
}

func (a *InsolvencyActor) insolvencyHaltDurationElapsed(mayaHeight int64) bool {
	return mayaHeight >= a.firstHaltHeight+a.insolvencyDurationBlocks
}

// verifySolvencyUnhalt waits for chain halt mimir to return to zero.
func (a *InsolvencyActor) verifySolvencyUnhalt(config *OpConfig) OpResult {
	key := fmt.Sprintf("SolvencyHalt%sChain", a.chain)
	mimir, err := mayanode.GetMimirWithRef("SolvencyHalt%sChain", a.chain.String())
	if err != nil {
		a.Log().Error().Err(err).Str("key", key).Msg("failed to get mimir")
		return OpResult{Continue: false}
	}

	solvent := mimir <= 0
	if solvent {
		a.Log().Info().
			Int("cycle", a.insolvencyCycle).
			Bool("solvent", true).
			Str("balances", a.getBalancesStr()).
			Int64(key, mimir).
			Int64("chain_height", a.getHeight()).
			Msg("solvency restored")
	} else {
		a.bumpArbBlock()
	}

	return OpResult{Continue: solvent}
}

// verifySolvencyDuration checks that solvency stays restored for a few MAYAChain blocks.
func (a *InsolvencyActor) verifySolvencyDuration(config *OpConfig) OpResult {
	key := fmt.Sprintf("SolvencyHalt%sChain", a.chain)
	mimir, err := mayanode.GetMimirWithRef("SolvencyHalt%sChain", a.chain.String())
	if err != nil {
		return OpResult{
			Error:  fmt.Errorf("failed to get mimir: %w", err),
			Finish: true,
		}
	}
	if mimir > 0 {
		return OpResult{
			Error:  fmt.Errorf("mimir %q should be <= 0 but is %d", key, mimir),
			Finish: true,
		}
	}

	mayaHeight, err := a.getMayaHeight()
	if err != nil {
		return OpResult{
			Error:  fmt.Errorf("failed to fetch MAYA height while checking solvency duration: %w", err),
			Finish: true,
		}
	}

	if a.solvencyStartAt == 0 {
		a.solvencyStartAt = mayaHeight
	}
	finished := mayaHeight >= a.solvencyStartAt+a.solvencyDurationBlocks

	a.Log().Info().
		Bool("finished", finished).
		Int64("mimir", mimir).
		Int64("wait_blocks", a.solvencyDurationBlocks).
		Int64("solvency_start_maya_height", a.solvencyStartAt).
		Str("balances", a.getBalancesStr()).
		Int64("maya_height", mayaHeight).
		Int64("chain_height", a.getHeight()).
		Msg("solvency duration check progress")

	if !finished {
		a.bumpArbBlock()
	}

	return OpResult{Continue: finished}
}

// startCadenceRearmCycle starts a second halt/unhalt pass after the first
// recovery has remained stable.
func (a *InsolvencyActor) startCadenceRearmCycle(config *OpConfig) OpResult {
	if a.firstHaltHeight <= 0 {
		return OpResult{
			Error:  fmt.Errorf("cannot start second insolvency cycle without a recorded first halt height"),
			Finish: true,
		}
	}

	a.insolvencyCycle = 2
	a.stolenAmount = cosmos.ZeroUint()
	a.solvencyStartAt = 0
	a.Log().Info().
		Int64("first_halt_height", a.firstHaltHeight).
		Msg("starting second insolvency cycle to verify reporter cadence re-arms")
	return OpResult{Continue: true}
}

func (a *InsolvencyActor) recordHaltHeight(height int64) error {
	if a.insolvencyCycle == 1 {
		a.firstHaltHeight = height
		return nil
	}
	if height <= a.firstHaltHeight {
		return fmt.Errorf(
			"second insolvency halt height %d must be newer than first halt height %d",
			height,
			a.firstHaltHeight,
		)
	}
	return nil
}

// cleanup releases the reserved user account before actor exit.
func (a *InsolvencyActor) cleanup(config *OpConfig) OpResult {
	if a.userAccount != nil {
		a.userAccount.Release()
		a.Log().Info().Msg("user account released")
	}
	a.userAccount = nil
	a.nodeAccount = nil
	a.userClient = nil
	a.nodeClient = nil
	a.userL1Address = common.NoAddress
	a.asgardVaultPubKey = common.EmptyPubKey
	a.nodeVaultPubKey = common.EmptyPubKey
	a.nodeL1Address = common.NoAddress
	a.stolenAmount = cosmos.ZeroUint()
	a.solvencyStartAt = 0
	a.insolvencyCycle = 0
	a.firstHaltHeight = 0
	a.zecClient = nil

	return OpResult{Finish: true}
}

// getBalanceDelta returns the decrease between a starting Asgard balance and
// the current balance, including chain-specific fee effects.
//
// Some chains can lag briefly after broadcast before their wallet balance view
// reflects the spend. Poll for a short window before declaring no delta.
func (a *InsolvencyActor) getBalanceDelta(startBalance cosmos.Uint) (cosmos.Uint, error) {
	const (
		maxWait      = 30 * time.Second
		pollInterval = 250 * time.Millisecond
	)

	deadline := time.Now().Add(maxWait)
	endBalance := startBalance
	for {
		var err error
		endBalance, err = a.getNodeBalance()
		if err != nil {
			return cosmos.ZeroUint(), err
		}
		if endBalance.LT(startBalance) {
			return startBalance.Sub(endBalance), nil
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(pollInterval)
	}

	return cosmos.ZeroUint(), fmt.Errorf(
		"no balance delta detected after waiting %s (start=%s end=%s)",
		maxWait, startBalance, endBalance,
	)
}

// sendStealToUser sends funds from the vault to a user with the given memo and
// returns the actual balance delta observed on the Asgard side.
func (a *InsolvencyActor) sendStealToUser(target cosmos.Uint, memo string) (string, cosmos.Uint, error) {
	startBalance, err := a.getNodeBalance()
	if err != nil {
		return "", cosmos.ZeroUint(), fmt.Errorf("failed to get starting balance: %w", err)
	}

	txid, err := Send(a.Log(), a.nodeAccount, a.userL1Address, a.asset, memo, target)
	if err != nil {
		return "", cosmos.ZeroUint(), fmt.Errorf("failed to execute send-steal transaction: %w", err)
	}

	stolen, err := a.getBalanceDelta(startBalance)
	if err != nil {
		return txid, cosmos.ZeroUint(), fmt.Errorf("failed to refresh balance after send-steal tx %s: %w", txid, err)
	}

	return txid, stolen, nil
}

// getNodeBalance reads the balance that should match vault accounting.
// ZEC uses address balance RPC, everything else uses the chain client's
// account lookup for the active vault pubkey.
func (a *InsolvencyActor) getNodeBalance() (cosmos.Uint, error) {
	switch {
	case a.chain.Equals(common.ZECChain):
		if a.zecClient == nil {
			return cosmos.ZeroUint(), fmt.Errorf("ZEC client is not configured")
		}
		bal, err := a.zecClient.GetZECClient().GetAddressBalance(a.nodeL1Address.String())
		if err != nil {
			return cosmos.ZeroUint(), fmt.Errorf("failed to get ZEC balance for %s: %w", a.nodeL1Address, err)
		}
		return cosmos.NewUint(bal), nil
	default:
		if a.nodeClient == nil {
			return cosmos.ZeroUint(), fmt.Errorf("node client is not configured")
		}
		pk := a.nodeVaultPubKey
		if pk.IsEmpty() {
			return cosmos.ZeroUint(), fmt.Errorf("vault pubkey is empty for chain %s", a.chain)
		}
		nodeAcct, err := a.nodeClient.GetAccount(&pk)
		if err != nil {
			return cosmos.ZeroUint(), fmt.Errorf("failed to get node account for chain %s: %w", a.chain, err)
		}
		return nodeAcct.Coins.GetCoin(a.asset).Amount, nil
	}
}

// getHeight reads the current chain height from the node client.
func (a *InsolvencyActor) getHeight() int64 {
	if a.nodeClient == nil {
		return -1
	}
	height, err := a.nodeClient.GetHeight()
	if err != nil {
		a.Log().Error().Err(err).Msg("client.GetHeight error")
		return -1
	}
	return height
}

func (a *InsolvencyActor) getMayaHeight() (int64, error) {
	block, err := mayanode.GetBlock(0)
	if err != nil {
		return -1, fmt.Errorf("failed to get mayanode block: %w", err)
	}
	return block.Header.Height, nil
}

// getBalancesStr formats observed vault and onchain balance for logs.
func (a *InsolvencyActor) getBalancesStr() string {
	asgardStr := ""
	if a.asgardVaultPubKey.IsEmpty() {
		asgardStr = "active vault pubkey is empty"
	} else {
		asgard, err := mayanode.GetVault(a.asgardVaultPubKey)
		if err != nil {
			asgardStr = fmt.Sprintf("failed to get vault %s: %v", a.asgardVaultPubKey, err)
		} else {
			for _, coin := range asgard.Coins {
				asset, assetErr := common.NewAsset(coin.Asset)
				if assetErr != nil {
					continue
				}
				if a.asset.Equals(asset) {
					asgardStr = fmt.Sprintf("%s %s", coin.Amount, a.asset)
					break
				}
			}
			if asgardStr == "" {
				asgardStr = fmt.Sprintf("asset %s not found", a.asset)
			}
		}
	}

	accountStr := ""
	acctBal, err := a.getNodeBalance()
	if err != nil {
		accountStr = err.Error()
	} else {
		accountStr = acctBal.String()
	}

	return fmt.Sprintf("asgard_bal=%s, account_bal=%s", asgardStr, accountStr)
}

func getActiveVaultForChain(chain common.Chain) (openapi.Vault, common.PubKey, error) {
	inbound, err := mayanode.GetFullInboundAddress(chain)
	if err != nil {
		return openapi.Vault{}, common.EmptyPubKey, err
	}
	if inbound.PubKey == nil || *inbound.PubKey == "" {
		return openapi.Vault{}, common.EmptyPubKey, fmt.Errorf("inbound pubkey is empty for chain %s", chain)
	}
	inboundPubKey, err := common.NewPubKey(*inbound.PubKey)
	if err != nil {
		return openapi.Vault{}, common.EmptyPubKey, fmt.Errorf("invalid inbound pubkey for chain %s: %w", chain, err)
	}
	vaults, err := mayanode.GetVaults()
	if err != nil {
		return openapi.Vault{}, common.EmptyPubKey, err
	}
	return findActiveVaultForChain(vaults, chain, inboundPubKey)
}

// findActiveVaultForChain matches MAYAChain's canonical inbound vault pubkey
// against active Asgard vaults. The algorithm-specific signer is resolved and
// validated separately by vaultSigningPubKey.
func findActiveVaultForChain(vaults []openapi.Vault, chain common.Chain, inboundPubKey common.PubKey) (openapi.Vault, common.PubKey, error) {
	if inboundPubKey.IsEmpty() {
		return openapi.Vault{}, common.EmptyPubKey, fmt.Errorf("inbound pubkey is empty for chain %s", chain)
	}

	for _, vault := range vaults {
		if vault.Status != mtypes.VaultStatus_ActiveVault.String() || !vaultHasChain(vault, chain) {
			continue
		}
		canonicalPubKey, err := vaultCanonicalPubKey(vault)
		if err != nil || !canonicalPubKey.Equals(inboundPubKey) {
			continue
		}
		return vault, canonicalPubKey, nil
	}

	return openapi.Vault{}, common.EmptyPubKey, fmt.Errorf("no active vault for chain %s matches inbound vault pubkey %s", chain, inboundPubKey)
}

func vaultSigningPubKey(vault openapi.Vault, chain common.Chain) (common.PubKey, error) {
	var value string
	switch chain.GetSigningAlgo() {
	case common.SigningAlgoSecp256k1:
		value = vault.GetPubKey()
	case common.SigningAlgoEd25519:
		value = vault.GetPubKeyEddsa()
	default:
		return common.EmptyPubKey, fmt.Errorf("unsupported signing algorithm for chain %s", chain)
	}
	if value == "" {
		return common.EmptyPubKey, fmt.Errorf("active vault has no signing pubkey for chain %s", chain)
	}
	pubKey, err := common.NewPubKey(value)
	if err != nil {
		return common.EmptyPubKey, fmt.Errorf("invalid vault signing pubkey for chain %s: %w", chain, err)
	}
	return pubKey, nil
}

func vaultCanonicalPubKey(vault openapi.Vault) (common.PubKey, error) {
	if vault.PubKey == nil || *vault.PubKey == "" {
		return common.EmptyPubKey, fmt.Errorf("canonical pubkey is empty")
	}
	return common.NewPubKey(*vault.PubKey)
}

func vaultHasChain(vault openapi.Vault, chain common.Chain) bool {
	for _, item := range vault.Chains {
		if item == chain.String() {
			return true
		}
	}
	for _, address := range vault.Addresses {
		if address.Chain == chain.String() {
			return true
		}
	}
	return false
}
