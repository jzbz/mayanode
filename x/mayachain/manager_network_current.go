package mayachain

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

const (
	EventTypeActiveVault   = "ActiveVault"
	EventTypeInactiveVault = "InactiveVault"
)

// NetworkMgrVCUR is going to manage the vaults
type NetworkMgrVCUR struct {
	k          keeper.Keeper
	txOutStore TxOutStore
	eventMgr   EventManager
}

// newNetworkMgrVCUR create a new vault manager
func newNetworkMgrVCUR(k keeper.Keeper, txOutStore TxOutStore, eventMgr EventManager) *NetworkMgrVCUR {
	return &NetworkMgrVCUR{
		k:          k,
		txOutStore: txOutStore,
		eventMgr:   eventMgr,
	}
}

func (vm *NetworkMgrVCUR) processGenesisSetup(ctx cosmos.Context) error {
	if ctx.BlockHeight() != genesisBlockHeight {
		return nil
	}
	vaults, err := vm.k.GetAsgardVaults(ctx)
	if err != nil {
		return fmt.Errorf("fail to get vaults: %w", err)
	}
	if len(vaults) > 0 {
		ctx.Logger().Info("already have vault, no need to generate at genesis")
		return nil
	}
	active, err := vm.k.ListActiveValidators(ctx)
	if err != nil {
		return fmt.Errorf("fail to get all active node accounts")
	}
	if len(active) == 0 {
		return errors.New("no active accounts,cannot proceed")
	}
	if len(active) == 1 {
		supportChains := GetSupportChains(vm.k.GetVersion())
		vault := NewVaultV2(0, ActiveVault, AsgardVault, active[0].PubKeySet.Secp256k1, supportChains.Strings(), vm.k.GetChainContracts(ctx, supportChains), active[0].PubKeySet.Ed25519)
		vault.Membership = common.PubKeys{active[0].PubKeySet.Secp256k1}.Strings()
		if err := vm.k.SetVault(ctx, vault); err != nil {
			return fmt.Errorf("fail to save vault: %w", err)
		}
	} else {
		// Trigger a keygen ceremony
		err := vm.TriggerKeygen(ctx, active)
		if err != nil {
			return fmt.Errorf("fail to trigger a keygen: %w", err)
		}
	}
	return nil
}

// EndBlock move funds from retiring asgard vaults
func (vm *NetworkMgrVCUR) EndBlock(ctx cosmos.Context, mgr Manager) error {
	if ctx.BlockHeight() == genesisBlockHeight {
		return vm.processGenesisSetup(ctx)
	}
	vm.flushRevShare(ctx, mgr)

	controller := NewRouterUpgradeController(mgr)
	controller.Process(ctx)

	if err := vm.POLCycle(ctx, mgr); err != nil {
		ctx.Logger().Error("fail to process POL liquidity", "error", err)
	}

	if err := vm.POLReserveCycle(ctx, mgr); err != nil {
		ctx.Logger().Error("fail to process POL Reserve deployment", "error", err)
	}

	blocksPerDay := mgr.GetConfigInt64(ctx, constants.BlocksPerDay)
	if IsPeriodLastBlock(ctx, uint64(blocksPerDay)) {
		vm.DistributeMayaFund(ctx, mgr)

		if err := vm.autoBuyerSwapCacaoToMaya(ctx, mgr); err != nil {
			ctx.Logger().Error("fail to process maya auto buyer swap", "error", err)
		}
	}

	if err := vm.migrateFunds(ctx, mgr); err != nil {
		ctx.Logger().Error("fail to migrate funds", "error", err)
	}

	if err := vm.processOverSolvency(ctx, mgr); err != nil {
		ctx.Logger().Error("fail to process oversolvency sweep", "error", err)
	}

	if err := vm.checkPoolRagnarok(ctx, mgr); err != nil {
		ctx.Logger().Error("fail to process pool ragnarok", "error", err)
	}
	return nil
}

func (vm *NetworkMgrVCUR) migrateFunds(ctx cosmos.Context, mgr Manager) error {
	migrateInterval := vm.k.GetConfigInt64(ctx, constants.FundMigrationInterval)

	retiring, err := vm.k.GetAsgardVaultsByStatus(ctx, RetiringVault)
	if err != nil {
		return err
	}

	active, err := vm.k.GetAsgardVaultsByStatus(ctx, ActiveVault)
	if err != nil {
		return err
	}

	// if we have no active asgards to move funds to, don't move funds
	if len(active) == 0 {
		return nil
	}
	for _, av := range active {
		if av.Routers != nil {
			continue
		}
		av.Routers = vm.k.GetChainContracts(ctx, av.GetChains())
		if err = vm.k.SetVault(ctx, av); err != nil {
			ctx.Logger().Error("fail to update chain contract", "error", err)
		}
	}

	// if we have no retiring asgards to move funds from, don't do anything further
	if len(retiring) == 0 {
		return nil
	}

	vaultsAvailableCoins := map[common.PubKey]common.Coins{}
	for _, vault := range retiring {
		if vault.LenPendingTxBlockHeights(ctx.BlockHeight(), mgr.GetConstants().GetInt64Value(constants.SigningTransactionPeriod)) > 0 {
			ctx.Logger().Info("Skipping the migration of funds while transactions are still pending")
			// This refers to migrate TxOutItems only.
			return nil
		}

		// Copy the RetiringVault Coins for deduction.
		vaultsAvailableCoins[vault.PubKey] = common.NewCoins(vault.Coins...)
	}

	migrationRounds := mgr.Keeper().GetConfigInt64(ctx, constants.ChurnMigrateRounds)
	// If vault number increases then a single migration round would not provide each gas asset to all vaults,
	// and during vault migrations all user outbounds would fail and be swallowed from insufficient funds.
	if migrationRounds < 2 {
		migrationRounds = 2
	}

	signingTransactionPeriod := mgr.GetConstants().GetInt64Value(constants.SigningTransactionPeriod)
	startHeight := ctx.BlockHeight() - signingTransactionPeriod
	if startHeight < 1 {
		startHeight = 1
	}
	txOutDelayMax := mgr.Keeper().GetConfigInt64(ctx, constants.TxOutDelayMax)
	maxTxOutOffset := mgr.Keeper().GetConfigInt64(ctx, constants.MaxTxOutOffset)
	for height := startHeight; height <= ctx.BlockHeight()+txOutDelayMax; height++ {
		var blockOut *TxOut
		blockOut, err = mgr.Keeper().GetTxOut(ctx, height)
		if err != nil {
			ctx.Logger().Error("fail to get block tx out", "error", err)
		}
		if height > ctx.BlockHeight()+maxTxOutOffset && len(blockOut.TxArray) == 0 {
			// we've hit our max offset, and an empty block, we can assume the
			// rest will be empty as well
			break
		}
		for _, toi := range blockOut.TxArray {
			// only still outstanding txout will be considered
			if !toi.OutHash.IsEmpty() {
				continue
			}
			availableCoins, ok := vaultsAvailableCoins[toi.VaultPubKey]
			if !ok {
				// This isn't one of the RetiringVaults.
				continue
			}
			// Deduct from the available Coins all pending outbounds and their MaxGas.
			for _, coin := range append(common.Coins{toi.Coin}, toi.MaxGas...) {
				availableCoins = availableCoins.SafeSub(coin)
			}
			// Having deducted from the Coins, ensure the map reflects the new amounts.
			vaultsAvailableCoins[toi.VaultPubKey] = availableCoins
		}
	}

	for _, vault := range retiring {
		if !vault.HasFunds() {
			vault.UpdateStatus(InactiveVault, ctx.BlockHeight())
			if err = vm.k.SetVault(ctx, vault); err != nil {
				ctx.Logger().Error("fail to set vault to inactive", "error", err)
			}
			continue
		}

		availableCoins, vaultsAvailableCoinOk := vaultsAvailableCoins[vault.PubKey]
		if !vaultsAvailableCoinOk {
			// This should never happen.
			ctx.Logger().Error("RetiringVault Coins not found in map", "vault_pubkey", vault.PubKey)
			continue
		}

		// move partial funds every 30 minutes
		if (ctx.BlockHeight()-vault.StatusSince)%migrateInterval == 0 {
			for _, coin := range availableCoins {
				// non-native rune assets are no migrated, therefore they are
				// burned in each churn
				if coin.IsNative() {
					continue
				}
				// ERC20 RUNE will be burned when it reach router contract
				if coin.Asset.IsBase() && coin.Asset.GetChain().Equals(common.ETHChain) {
					continue
				}

				if coin.Amount.Equal(cosmos.ZeroUint()) {
					continue
				}

				targetVaults := active

				// Only prioritise migration to unreceived ActiveVaults for gas assets.
				if coin.Asset.IsGasAsset() {
					var filteredVaults Vaults
					for _, activeVault := range active {
						// Do not use HasAsset function so as to use zero-amount Coins to mark scheduled migrations,
						// without double-counting outbound item migration amounts.
						hasAsset := false
						for _, activeVaultCoin := range activeVault.Coins {
							if activeVaultCoin.Asset.Equals(coin.Asset) {
								hasAsset = true
								break
							}
						}
						// If there are vaults that has never received (or in this block had a migration scheduled for)
						// this Asset, prioritise them.
						if !hasAsset {
							filteredVaults = append(filteredVaults, activeVault)
						}
					}
					if len(filteredVaults) != 0 {
						targetVaults = filteredVaults
					}
				}

				// GetMostSecure also takes into account migration outbound items.
				target := vm.k.GetMostSecure(ctx, targetVaults, signingTransactionPeriod)
				// get address of asgard pubkey
				var addr common.Address
				addr, err = target.GetAddress(coin.Asset.GetChain())
				if err != nil {
					return err
				}

				// get index of target vault in active slice
				targetVaultIndex := -1
				for i, activeVault := range active {
					if target.PubKey.Equals(activeVault.PubKey) {
						targetVaultIndex = i
						break
					}
				}
				if targetVaultIndex == -1 {
					ctx.Logger().Error("fail to identify active vault", "pubkey", target.PubKey)
					continue
				}

				// figure the nth time, we've sent migration txs from this vault
				nth := (ctx.BlockHeight()-vault.StatusSince)/migrateInterval + 1

				// for the last migration round, only migrate the final amount
				// of non-gas assets. For the last migration round + 1, then
				// transfer all of the remaining gas assets. This was added
				// because of a rare condition where during the last migration
				// round one of the txns failed (ie stuck txn) but the other
				// did not (ie gas asset). This left the vault with some
				// non-gas asset but no gas asset to transfer them, hence
				// getting churn into a stuck position until someone donated
				// ETH to resolve it.
				// Here we await for all non-gas assets to have left the vault
				// before we transfer the remaining gas asset to stop this
				// scenario from happening
				if nth >= migrationRounds && vault.CoinLengthByChain(coin.Asset.GetChain()) > 1 && coin.Asset.IsGasAsset() {
					continue
				}

				// Default amount set to total remaining amount. Relies on the
				// signer, to successfully send these funds while respecting
				// gas requirements (so it'll actually send slightly less)
				amt := coin.Amount
				if nth < migrationRounds { // migrate partial funds prior to the final round
					// each round of migration, about the same amount is sent.  For example, if 5 rounds:
					// Round 1 = 1/5 ( 20% of current, 20% of start)
					// Round 2 = 1/4 ( 25% of current, 20% of start)
					// Round 3 = 1/3 ( 33% of current, 20% of start)
					// Round 4 = 1/2 ( 50% of current, 20% of start)
					// Round 5 = 1/1 (100% of current, 20% of start)
					amt = amt.QuoUint64(uint64(1 + migrationRounds - nth)) // as nth < migrationRounds, the denominator is never zero
				}
				amt = cosmos.RoundToDecimal(amt, coin.Decimals)

				chain := coin.Asset.GetChain()

				// minus gas costs for our transactions
				gasAsset := chain.GetGasAsset()
				if coin.Asset.Equals(gasAsset) {
					gasMgr := mgr.GasMgr()
					var gas common.Coin
					gas, err = gasMgr.GetMaxGas(ctx, chain)
					if err != nil {
						ctx.Logger().Error("fail to get max gas: %w", err)
						return err
					}
					// if remainder is less than the gas amount, just send it all now
					if common.SafeSub(coin.Amount, amt).LTE(gas.Amount) {
						amt = coin.Amount
					}

					gasAmount := gas.Amount.MulUint64(uint64(vault.CoinLengthByChain(chain)))

					// deduct estimated transaction fee from send amount
					amt = common.SafeSub(amt, gasAmount)

					// burn the remainder if amount after deducting gas is below dust threshold
					dustThreshold := chain.DustThreshold()

					// A Solana account cannot be left below the rent-exempt
					// minimum, so a migration that would drain the vault is
					// rejected on chain and churn never completes. Keep the
					// SOL rent reserve (the dust threshold) in the vault
					// whenever this migration would leave less than it plus
					// gas. When what is left to send after keeping it is no
					// more than the dust threshold, nothing can be migrated:
					// the whole balance is burned (pool subsidised from the
					// Reserve) below after the final round, as no later round
					// could ever send it; before then the migration waits.
					if chain.Equals(common.SOLChain) && common.SafeSub(coin.Amount, amt).LT(dustThreshold.Add(gasAmount)) {
						amt = common.SafeSub(common.SafeSub(coin.Amount, gasAmount), dustThreshold)
						if amt.LTE(dustThreshold) && nth <= migrationRounds {
							continue
						}
					}

					if amt.LTE(dustThreshold) && nth > migrationRounds {
						// No migration should be attempted, but only burn dust if there are no pending outbounds.
						// (That is, truly only dust remaining in the vault for this Coin.)
						if !coin.Amount.Equal(vault.Coins.GetCoin(coin.Asset).Amount) {
							continue
						}
						if chain.Equals(common.SOLChain) {
							ctx.Logger().Info("left coin is the SOL rent reserve, thus burn it", "coin", coin, "gas", gasAmount)
						} else {
							ctx.Logger().Info("left coin is not enough to pay for gas, thus burn it", "coin", coin, "gas", gasAmount)
						}
						vault.SubFunds(common.Coins{
							coin,
						})
						// use reserve to subsidise the pool for the lost
						var p Pool
						p, err = vm.k.GetPool(ctx, coin.Asset)
						if err != nil {
							return fmt.Errorf("fail to get pool for asset %s, err:%w", coin.Asset, err)
						}
						runeAmt := p.AssetValueInRune(coin.Amount)
						if !runeAmt.IsZero() {
							if err = vm.k.SendFromModuleToModule(ctx, ReserveName, AsgardName, common.NewCoins(common.NewCoin(common.BaseAsset(), runeAmt))); err != nil {
								return fmt.Errorf("fail to transfer RUNE from reserve to asgard,err:%w", err)
							}
						}
						p.BalanceCacao = p.BalanceCacao.Add(runeAmt)
						p.BalanceAsset = common.SafeSub(p.BalanceAsset, coin.Amount)
						if err = vm.k.SetPool(ctx, p); err != nil {
							return fmt.Errorf("fail to save pool: %w", err)
						}
						if err = vm.k.SetVault(ctx, vault); err != nil {
							return fmt.Errorf("fail to save vault: %w", err)
						}
						emitPoolBalanceChangedEvent(ctx,
							NewPoolMod(p.Asset, runeAmt, true, coin.Amount, false),
							"burn dust",
							mgr)
						continue
					}

				}
				toi := TxOutItem{
					Chain:            chain,
					InHash:           common.BlankTxID,
					ToAddress:        addr,
					VaultPubKey:      vault.PubKey,
					VaultPubKeyEddsa: vault.PubKeyEddsa,
					Coin: common.Coin{
						Asset:  coin.Asset,
						Amount: amt,
					},
					Memo: NewMigrateMemo(ctx.BlockHeight()).String(),
				}
				ok, err := vm.txOutStore.TryAddTxOutItem(ctx, mgr, toi, cosmos.ZeroUint())
				if err != nil && !errors.Is(err, ErrNotEnoughToPayFee) {
					return err
				}
				if ok {
					// Migration scheduling having been successful, add a zero Amount of this Asset to the target ActiveVault
					// (which will not be set)
					// to prioritise target vaults without it for this block's migrations from other RetiringVaults.
					// There is no need to initially add outbound queue migration Assets,
					// since new migrations are skipped when there is a pending outbound (including migrations) from any RetiringVault.
					active[targetVaultIndex].AddFunds(common.NewCoins(common.NewCoin(coin.Asset, cosmos.ZeroUint())))

					vault.AppendPendingTxBlockHeights(ctx.BlockHeight(), mgr.GetConstants())
					if err := vm.k.SetVault(ctx, vault); err != nil {
						return fmt.Errorf("fail to save vault: %w", err)
					}
				}
			}
		}
	}
	return nil
}

func (vm *NetworkMgrVCUR) POLCycle(ctx cosmos.Context, mgr Manager) error {
	maxDeposit := vm.k.GetConfigInt64(ctx, constants.POLMaxNetworkDeposit)
	movement := vm.k.GetConfigInt64(ctx, constants.POLMaxPoolMovement)
	target := vm.k.GetConfigInt64(ctx, constants.POLSynthUtilization)
	buf := vm.k.GetConfigInt64(ctx, constants.POLBuffer)
	targetUtil := cosmos.NewUint(uint64(target))
	maxMovement := cosmos.NewUint(uint64(movement))
	buffer := cosmos.NewUint(uint64(buf))

	// if target synth utilization is zero, disable POL
	if target == 0 {
		return nil
	}

	pol, err := mgr.Keeper().GetPOL(ctx)
	if err != nil {
		return err
	}

	nodeAccounts, err := mgr.Keeper().ListActiveValidators(ctx)
	if err != nil {
		return err
	}
	if len(nodeAccounts) == 0 {
		return fmt.Errorf("dev err: no active node accounts")
	}
	signer := nodeAccounts[0].NodeAddress

	polAddress, err := mgr.Keeper().GetModuleAddress(ReserveName)
	if err != nil {
		return err
	}
	asgardAddress, err := mgr.Keeper().GetModuleAddress(AsgardName)
	if err != nil {
		return err
	}

	pools := vm.fetchPOLPools(ctx, mgr)

	if len(pools) == 0 {
		return fmt.Errorf("no POL pools")
	}

	pool := pools[int(ctx.BlockHeight()%int64(len(pools)))]

	// The POL key for the ETH.ETH pool would be POL-ETH-ETH .
	key := "POL-" + pool.Asset.MimirString()
	val, err := mgr.Keeper().GetMimir(ctx, key)
	if err != nil {
		ctx.Logger().Error("fail to manage POL in pool", "pool", pool.Asset.String(), "error", err)
		return nil
	}

	// if pool isn't available or mimir has it configured, force withdraw from the pool
	if val == 2 || pool.Status != PoolAvailable {
		targetUtil = cosmos.NewUint(10_000)
	}

	synthSupply := mgr.Keeper().GetTotalSupply(ctx, pool.Asset.GetSyntheticAsset())
	pool.CalcUnits(mgr.GetVersion(), synthSupply)
	utilization := common.GetUncappedShare(pool.SynthUnits, pool.GetPoolUnits(), cosmos.NewUint(10_000))

	// detect if we need to deposit rune
	if common.SafeSub(utilization, buffer).GT(targetUtil) {
		if maxDeposit <= pol.CurrentDeposit().Int64() {
			ctx.Logger().Info("maximum rune deployed from POL")
			return nil
		}
		if err := vm.addPOLLiquidity(ctx, pool, polAddress, asgardAddress, signer, maxMovement, utilization, targetUtil, mgr); err != nil {
			ctx.Logger().Error("fail to manage POL in pool", "pool", pool.Asset.String(), "error", err)
		}
		return nil
	}

	// detect if we need to withdraw rune
	if utilization.Add(buffer).LT(targetUtil) {
		if err := vm.removePOLLiquidity(ctx, pool, polAddress, asgardAddress, signer, maxMovement, utilization, targetUtil, mgr); err != nil {
			ctx.Logger().Error("fail to manage POL in pool", "pool", pool.Asset.String(), "error", err)
		}
	}

	return nil
}

// autoBuyerSwapCacaoToMaya swaps CACAO from the Maya Auto Buyer module to MAYA token
func (vm *NetworkMgrVCUR) autoBuyerSwapCacaoToMaya(ctx cosmos.Context, mgr Manager) error {
	autoBuyerSwapHalt := vm.k.GetConfigInt64(ctx, constants.MayaAutoBuyerSwapHalt)
	if autoBuyerSwapHalt > 0 {
		ctx.Logger().Info("MAYA Auto Buyer swap is halted")
		return nil
	}

	autoBuyerCacaoBalance := mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaAutoBuyerName)
	if autoBuyerCacaoBalance.IsZero() {
		ctx.Logger().Info("MAYA Auto Buyer module doesn't have CACAO to swap for MAYA")
		return nil
	}

	pool, err := mgr.Keeper().GetPool(ctx, common.MayaNative)
	if err != nil {
		return err
	}

	if pool.Status != PoolAvailable {
		return fmt.Errorf("MAYA pool is not available for Auto Buyer swap: %s", pool.Status.String())
	}

	assetDisbursement := pool.AssetDisbursementForCacaoAdd(autoBuyerCacaoBalance)
	if assetDisbursement.IsZero() {
		ctx.Logger().Info("skipping auto-buyer CACAO to MAYA swap: asset disbursement is zero")
		return nil
	}

	err = mgr.Keeper().SendFromModuleToModule(ctx, MayaAutoBuyerName, AsgardName, common.NewCoins(common.NewCoin(common.BaseNative, autoBuyerCacaoBalance)))
	if err != nil {
		return err
	}

	pool.BalanceCacao = pool.BalanceCacao.Add(autoBuyerCacaoBalance)
	pool.BalanceAsset = common.SafeSub(pool.BalanceAsset, assetDisbursement)

	if err = vm.k.SetPool(ctx, pool); err != nil {
		return fmt.Errorf("failed to set pool (%s): %w", pool.Asset.String(), err)
	}

	err = mgr.Keeper().SendFromModuleToModule(ctx, AsgardName, MayaAutoBuyerName, common.NewCoins(common.NewCoin(common.MayaNative, assetDisbursement)))
	if err != nil {
		return err
	}

	evt := NewEventPoolBalanceChanged(
		NewPoolMod(pool.Asset, autoBuyerCacaoBalance, true, assetDisbursement, false),
		"MAYA Auto Buyer swap",
	)
	if err = vm.eventMgr.EmitEvent(ctx, evt); err != nil {
		ctx.Logger().Error("fail to emit pool balance changed event", "error", err)
	}

	// Emit MayaAutoBuyerSwap event
	autoBuyerEvt := NewEventMayaAutoBuyerSwap(
		autoBuyerCacaoBalance,
		assetDisbursement,
	)
	if err = vm.eventMgr.EmitEvent(ctx, autoBuyerEvt); err != nil {
		ctx.Logger().Error("fail to emit MAYA Auto Buyer swap event", "error", err)
	}

	return nil
}

// generated a filtered list of pools that the POL is active with
func (mv *NetworkMgrVCUR) fetchPOLPools(ctx cosmos.Context, mgr Manager) Pools {
	var pools Pools
	iterator := mgr.Keeper().GetPoolIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var pool Pool
		err := mgr.Keeper().Cdc().Unmarshal(iterator.Value(), &pool)
		if err != nil {
			ctx.Logger().Error("fail to unmarshal pool", "pool", pool.Asset.String(), "error", err)
			continue
		}

		if pool.Asset.IsSyntheticAsset() {
			continue
		}

		if pool.BalanceCacao.IsZero() {
			continue
		}

		if pool.Status == PoolSuspended {
			continue
		}

		if mgr.Keeper().IsChainTradingHalted(ctx, pool.Asset.GetChain()) || mgr.Keeper().IsGlobalTradingHalted(ctx) {
			continue
		}

		// The POL key for the ETH.ETH pool would be POL-ETH-ETH .
		key := "POL-" + pool.Asset.MimirString()
		val, err := mgr.Keeper().GetMimir(ctx, key)
		if err != nil {
			ctx.Logger().Error("fail to manage POL in pool", "pool", pool.Asset.String(), "error", err)
			continue
		}

		// -1 is unset default behaviour; 0 is off (paused); 1 is on; 2 (elsewhere) is forced withdraw.
		switch val {
		case -1:
			continue // unset default behaviour:  pause POL movements
		case 0:
			continue // off behaviour:  pause POL movements
		case 1:
			// on behaviour:  POL is enabled
		}

		pools = append(pools, pool)
	}

	return pools
}

// maxPOLReserveSystemIncomeBps caps POLReserveSystemIncomeBps so the
// pol_reserve share never exceeds the 80% bond/LP share it is taken from.
const maxPOLReserveSystemIncomeBps = 8_000

func clampPOLReserveSystemIncomeBps(bps int64) int64 {
	if bps < 0 {
		return 0
	}
	if bps > maxPOLReserveSystemIncomeBps {
		return maxPOLReserveSystemIncomeBps
	}
	return bps
}

// isPOLReserveCandidateAsset reports whether a pool's asset is an external L1
// asset the pol_reserve module may rank: not a synth, trade asset or native
// MAYAChain asset.
func isPOLReserveCandidateAsset(asset common.Asset) bool {
	return !asset.IsSyntheticAsset() && !asset.IsTradeAsset() && !asset.IsNative()
}

// POLReserveCycle tracks per-pool liquidity fees for the pool cycle and adds
// up to POLReserveMaxDeployment CACAO from the pol_reserve module to the
// eligible pool with the highest fee yield on its CACAO depth. One pool is
// funded per block. Deployment is add-only, as in THORNode.
func (vm *NetworkMgrVCUR) POLReserveCycle(ctx cosmos.Context, mgr Manager) error {
	height := ctx.BlockHeight()
	poolCycle := mgr.Keeper().GetConfigInt64(ctx, constants.PoolCycle)
	rotate := poolCycle > 0 && height%poolCycle == 0

	maxDeployment := cosmos.SafeUintFromInt64(mgr.Keeper().GetConfigInt64(ctx, constants.POLReserveMaxDeployment))
	balance := mgr.Keeper().GetRuneBalanceOfModule(ctx, POLReserveName)
	deploy := !maxDeployment.IsZero() && !balance.IsZero() && !mgr.Keeper().IsGlobalTradingHalted(ctx)

	var bestPool Pool
	bestScore := cosmos.ZeroUint()
	bestFound := false

	iterator := mgr.Keeper().GetPoolIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var pool Pool
		if err := mgr.Keeper().Cdc().Unmarshal(iterator.Value(), &pool); err != nil {
			ctx.Logger().Error("fail to unmarshal pool", "error", err)
			continue
		}
		if !isPOLReserveCandidateAsset(pool.Asset) {
			continue
		}

		// Rank on the fees of the last complete pool cycle. Gas pools never
		// reset their rolling liquidity fee, so it cannot be used here.
		fee, err := mgr.Keeper().GetPoolLiquidityFees(ctx, uint64(height), pool.Asset)
		if err != nil {
			ctx.Logger().Error("fail to get pool liquidity fee", "pool", pool.Asset, "error", err)
		} else if !fee.IsZero() {
			mgr.Keeper().AddPOLReserveCycleFee(ctx, pool.Asset, fee.Uint64())
		}
		if rotate {
			mgr.Keeper().RotatePOLReserveCycleFee(ctx, pool.Asset)
		}

		if !deploy ||
			pool.Status != PoolAvailable ||
			pool.BalanceCacao.IsZero() ||
			pool.BalanceAsset.IsZero() ||
			mgr.Keeper().IsChainTradingHalted(ctx, pool.Asset.GetChain()) ||
			mgr.Keeper().IsRagnarok(ctx, []common.Asset{pool.Asset}) ||
			mgr.Keeper().IsLPPaused(ctx, pool.Asset.GetChain()) ||
			!mgr.Keeper().IsPOLReserveEligiblePool(ctx, pool.Asset) {
			continue
		}

		effectiveFee, err := mgr.Keeper().GetPOLReserveEffectiveFee(ctx, pool.Asset)
		if err != nil || effectiveFee == 0 {
			continue
		}
		score := common.GetUncappedShare(cosmos.NewUint(effectiveFee), pool.BalanceCacao, cosmos.NewUint(1e18))
		if !bestFound || score.GT(bestScore) {
			bestPool = pool
			bestScore = score
			bestFound = true
		}
	}

	if !bestFound {
		return nil
	}

	cacaoAmt := balance
	if cacaoAmt.GT(maxDeployment) {
		cacaoAmt = maxDeployment
	}

	nodeAccounts, err := mgr.Keeper().ListActiveValidators(ctx)
	if err != nil {
		return err
	}
	if len(nodeAccounts) == 0 {
		return fmt.Errorf("dev err: no active node accounts")
	}
	signer := nodeAccounts[0].NodeAddress

	polReserveAddress, err := mgr.Keeper().GetModuleAddress(POLReserveName)
	if err != nil {
		return err
	}
	asgardAddress, err := mgr.Keeper().GetModuleAddress(AsgardName)
	if err != nil {
		return err
	}

	// Commit the transfer, the liquidity add and the deposit record together,
	// or none of them.
	cacheCtx, commit := ctx.CacheContext()
	coins := common.NewCoins(common.NewCoin(common.BaseAsset(), cacaoAmt))
	if err = mgr.Keeper().SendFromModuleToModule(cacheCtx, POLReserveName, AsgardName, coins); err != nil {
		return fmt.Errorf("fail to transfer from pol_reserve to asgard: %w", err)
	}
	tx := common.NewTx(common.BlankTxID, polReserveAddress, asgardAddress, coins, nil, "MAYA-POL-RESERVE-ADD")
	msg := NewMsgAddLiquidity(tx, bestPool.Asset, cacaoAmt, cosmos.ZeroUint(), polReserveAddress, common.NoAddress, common.NoAddress, cosmos.ZeroUint(), signer, 1)
	if _, err = NewInternalHandler(mgr)(cacheCtx, msg); err != nil {
		return fmt.Errorf("fail to add POL Reserve liquidity to %s: %w", bestPool.Asset, err)
	}
	deposit, err := mgr.Keeper().GetPOLReserveDeposit(cacheCtx, bestPool.Asset)
	if err != nil {
		return fmt.Errorf("fail to get pol reserve deposit: %w", err)
	}
	deposit.CacaoDeposited = deposit.CacaoDeposited.Add(cacaoAmt)
	if err = mgr.Keeper().SetPOLReserveDeposit(cacheCtx, deposit); err != nil {
		return fmt.Errorf("fail to set pol reserve deposit: %w", err)
	}
	if err = mgr.EventMgr().EmitEvent(cacheCtx, NewEventPOLReserveDeploy(bestPool.Asset, cacaoAmt)); err != nil {
		ctx.Logger().Error("fail to emit pol reserve deploy event", "error", err)
	}
	commit()
	ctx.EventManager().EmitEvents(cacheCtx.EventManager().Events())

	ctx.Logger().Info("POL Reserve deployed", "pool", bestPool.Asset, "amount", cacaoAmt)
	return nil
}

func (vm *NetworkMgrVCUR) addPOLLiquidity(
	ctx cosmos.Context,
	pool Pool,
	polAddress, asgardAddress common.Address,
	signer cosmos.AccAddress,
	maxMovement, utilization, targetUtil cosmos.Uint,
	mgr Manager,
) error {
	handler := NewInternalHandler(mgr)

	move := utilization.Sub(targetUtil)
	if move.GT(maxMovement) {
		move = maxMovement
	}
	runeAmt := common.GetSafeShare(move, cosmos.NewUint(10_000), pool.BalanceCacao)
	if runeAmt.IsZero() {
		return nil
	}
	coins := common.NewCoins(common.NewCoin(common.BaseAsset(), runeAmt))

	// check balance
	bal := mgr.Keeper().GetRuneBalanceOfModule(ctx, ReserveName)
	if runeAmt.GT(bal) {
		return nil
	}
	if err := mgr.Keeper().SendFromModuleToModule(ctx, ReserveName, AsgardName, coins); err != nil {
		return err
	}

	tx := common.NewTx(common.BlankTxID, polAddress, asgardAddress, coins, nil, "MAYA-ADD-POL")
	msg := NewMsgAddLiquidity(tx, pool.Asset, runeAmt, cosmos.ZeroUint(), polAddress, common.NoAddress, common.NoAddress, cosmos.ZeroUint(), signer, 1)
	_, err := handler(ctx, msg)
	if err != nil {
		// revert the rune back to the reserve
		if err = mgr.Keeper().SendFromModuleToModule(ctx, AsgardName, ReserveName, coins); err != nil {
			return err
		}
	}
	return err
}

func (vm *NetworkMgrVCUR) removePOLLiquidity(
	ctx cosmos.Context,
	pool Pool,
	polAddress, asgardAddress common.Address,
	signer cosmos.AccAddress,
	maxMovement, utilization, targetUtil cosmos.Uint,
	mgr Manager,
) error {
	handler := NewInternalHandler(mgr)

	lp, err := mgr.Keeper().GetLiquidityProvider(ctx, pool.Asset, polAddress)
	if err != nil {
		return err
	}
	if lp.Units.IsZero() {
		// no LP position to withdraw
		return nil
	}

	move := targetUtil.Sub(utilization)
	if move.GT(maxMovement) {
		move = maxMovement
	}
	runeAmt := common.GetSafeShare(move, cosmos.NewUint(10_000), pool.BalanceCacao)
	if runeAmt.IsZero() {
		return nil
	}
	lpRune := common.GetSafeShare(lp.Units, pool.GetPoolUnits(), pool.BalanceCacao).MulUint64(2)
	basisPts := common.GetSafeShare(runeAmt, lpRune, cosmos.NewUint(10_000))

	coins := common.NewCoins(common.NewCoin(common.BaseAsset(), cosmos.OneUint()))
	tx := common.NewTx(common.BlankTxID, polAddress, asgardAddress, coins, nil, "MAYA-POL-REMOVE")
	msg := NewMsgWithdrawLiquidity(
		tx,
		polAddress,
		basisPts,
		pool.Asset,
		common.BaseAsset(),
		signer,
	)

	_, err = handler(ctx, msg)
	return err
}

// TriggerKeygen generate a record to instruct signer kick off keygen process
func (vm *NetworkMgrVCUR) TriggerKeygen(ctx cosmos.Context, nas NodeAccounts) error {
	halt, err := vm.k.GetMimir(ctx, "HaltChurning")
	if halt > 0 && halt <= ctx.BlockHeight() && err == nil {
		ctx.Logger().Info("churn event skipped due to mimir has halted churning")
		return nil
	}
	var members []string
	for i := range nas {
		members = append(members, nas[i].PubKeySet.Secp256k1.String())
	}
	keygen, err := NewKeygen(ctx.BlockHeight(), members, AsgardKeygen)
	if err != nil {
		return fmt.Errorf("fail to create a new keygen: %w", err)
	}
	keygenBlock, err := vm.k.GetKeygenBlock(ctx, ctx.BlockHeight())
	if err != nil {
		return fmt.Errorf("fail to get keygen block from data store: %w", err)
	}

	if !keygenBlock.Contains(keygen) {
		keygenBlock.Keygens = append(keygenBlock.Keygens, keygen)
	}

	// check if we already have a an active vault with the same membership,
	// skip if we do
	active, err := vm.k.GetAsgardVaultsByStatus(ctx, ActiveVault)
	if err != nil {
		return fmt.Errorf("fail to get active vaults: %w", err)
	}
	for _, vault := range active {
		if vault.MembershipEquals(keygen.GetMembers()) {
			ctx.Logger().Info("skip keygen due to vault already existing")
			return nil
		}
	}

	vm.k.SetKeygenBlock(ctx, keygenBlock)
	// clear the init vault
	initVaults, err := vm.k.GetAsgardVaultsByStatus(ctx, InitVault)
	if err != nil {
		ctx.Logger().Error("fail to get init vault", "error", err)
		return nil
	}
	for _, v := range initVaults {
		if v.HasFunds() {
			continue
		}
		v.UpdateStatus(InactiveVault, ctx.BlockHeight())
		if err := vm.k.SetVault(ctx, v); err != nil {
			ctx.Logger().Error("fail to save vault", "error", err)
		}
	}
	return nil
}

// RotateVault update vault to Retiring and new vault to active
func (vm *NetworkMgrVCUR) RotateVault(ctx cosmos.Context, vault Vault) error {
	active, err := vm.k.GetAsgardVaultsByStatus(ctx, ActiveVault)
	if err != nil {
		return err
	}

	// find vaults the new vault conflicts with, mark them as inactive
	for _, asgard := range active {
		for _, member := range asgard.GetMembership() {
			if vault.Contains(member) {
				asgard.UpdateStatus(RetiringVault, ctx.BlockHeight())
				if err := vm.k.SetVault(ctx, asgard); err != nil {
					return err
				}

				ctx.EventManager().EmitEvent(
					cosmos.NewEvent(EventTypeInactiveVault,
						cosmos.NewAttribute("set asgard vault to inactive", asgard.PubKey.String())))
				break
			}
		}
	}

	// Update Node account membership
	for _, member := range vault.GetMembership() {
		na, err := vm.k.GetNodeAccountByPubKey(ctx, member)
		if err != nil {
			return err
		}
		na.TryAddSignerPubKey(vault.PubKey)
		if err := vm.k.SetNodeAccount(ctx, na); err != nil {
			return err
		}
	}

	vault.UpdateStatus(ActiveVault, ctx.BlockHeight())
	if err := vm.k.SetVault(ctx, vault); err != nil {
		return err
	}

	ctx.EventManager().EmitEvent(
		cosmos.NewEvent(EventTypeActiveVault,
			cosmos.NewAttribute("add new asgard vault", vault.PubKey.String())))
	if err := vm.cleanupAsgardIndex(ctx); err != nil {
		ctx.Logger().Error("fail to clean up asgard index", "error", err)
	}
	return nil
}

func (vm *NetworkMgrVCUR) cleanupAsgardIndex(ctx cosmos.Context) error {
	asgards, err := vm.k.GetAsgardVaults(ctx)
	if err != nil {
		return fmt.Errorf("fail to get all asgards,err: %w", err)
	}
	for _, vault := range asgards {
		if vault.PubKey.IsEmpty() {
			continue
		}
		if !vault.IsAsgard() {
			continue
		}
		if vault.Status == InactiveVault {
			if err := vm.k.RemoveFromAsgardIndex(ctx, vault.PubKey); err != nil {
				ctx.Logger().Error("fail to remove inactive asgard from index", "error", err)
			}
		}
	}
	return nil
}

// TODO remove on hard fork
func (vm *NetworkMgrVCUR) RecallChainFunds(_ cosmos.Context, _ common.Chain, _ Manager, _ common.PubKeys) error {
	return fmt.Errorf("dev error: RecallChainFunds is obsolete")
}

// withdrawLPs will process a batch of LP per iteration, the batch size is defined by constants.RagnarokProcessNumOfLPPerIteration
// once the all LP get processed, none-gas pool will be removed , gas pool will be set to Suspended
func (vm *NetworkMgrVCUR) withdrawLPs(ctx cosmos.Context, pool Pool, na NodeAccount, mgr Manager) (done bool) {
	handler := NewInternalHandler(mgr)
	lpPerIteration := mgr.Keeper().GetConfigInt64(ctx, constants.RagnarokProcessNumOfLPPerIteration)
	totalCount := int64(0)

	iterator := vm.k.GetLiquidityProviderIterator(ctx, pool.Asset)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var lp LiquidityProvider
		if err := vm.k.Cdc().Unmarshal(iterator.Value(), &lp); err != nil {
			ctx.Logger().Error("fail to unmarshal liquidity provider", "error", err)
			continue
		}
		if lp.Units.IsZero() && lp.PendingAsset.IsZero() && lp.PendingCacao.IsZero() {
			vm.k.RemoveLiquidityProvider(ctx, lp)
			continue
		}
		var withdrawAddr common.Address
		withdrawAsset := common.EmptyAsset
		if !lp.CacaoAddress.IsEmpty() {
			withdrawAddr = lp.CacaoAddress
			// if liquidity provider only add CACAO , then asset address will be empty
			if lp.AssetAddress.IsEmpty() {
				withdrawAsset = common.BaseAsset()
			}
		} else {
			// if liquidity provider only add Asset, then CACAO Address will be empty
			withdrawAddr = lp.AssetAddress
			withdrawAsset = lp.Asset
		}
		// From 1.135.5, while ZEC Sapling outputs are disabled, the ZEC share of
		// an LP whose asset address has no transparent receiver cannot be paid:
		// the withdraw would fail on every iteration. Withdraw it to CACAO.
		if withdrawAsset.IsEmpty() && !lp.CacaoAddress.IsEmpty() &&
			validateZcashOutboundDestination(ctx, mgr, pool.Asset, lp.AssetAddress) != nil {
			withdrawAsset = common.BaseAsset()
		}
		withdrawMsg := NewMsgWithdrawLiquidity(
			common.GetRagnarokTx(pool.Asset.GetChain(), withdrawAddr, withdrawAddr),
			withdrawAddr,
			cosmos.NewUint(uint64(MaxWithdrawBasisPoints)),
			pool.Asset,
			withdrawAsset,
			na.NodeAddress,
		)

		// withdraw is best effort only, may fail if LP has bonded units or vault has insufficient gas
		ctx.Logger().Info("ragnarok LP", "pool", pool.Asset, "cacao_address", lp.CacaoAddress, "asset_address", lp.AssetAddress)
		// make unbond + withdraw atomic and only persist if the withdraw succeeded.
		cacheCtx, commit := ctx.CacheContext()
		vm.unbondLPForRagnarok(cacheCtx, pool, &lp)
		_, err := handler(cacheCtx, withdrawMsg)
		if err != nil {
			ctx.Logger().Error(
				"fail to withdraw",
				"liquidity provider", lp.CacaoAddress,
				"asset address", lp.AssetAddress,
				"error", err,
			)
			// Only remove LP if RagnarokForceRemoveLP is enabled (> 0)
			// WARNING: This will cause funds to be lost if LP has bonded units
			forceRemoveLP := mgr.Keeper().GetConfigInt64(ctx, constants.RagnarokForceRemoveLP)
			if forceRemoveLP > 0 {
				ctx.Logger().Info("force removing LP due to RagnarokForceRemoveLP setting",
					"liquidity provider", lp.CacaoAddress,
					"asset address", lp.AssetAddress)
				// Keep pool totals aligned with LP removal to satisfy pool invariants.
				pool.LPUnits = common.SafeSub(pool.LPUnits, lp.Units)
				pool.PendingInboundCacao = common.SafeSub(pool.PendingInboundCacao, lp.PendingCacao)
				pool.PendingInboundAsset = common.SafeSub(pool.PendingInboundAsset, lp.PendingAsset)
				if err := vm.k.SetPool(ctx, pool); err != nil {
					ctx.Logger().Error("fail to update pool after force removing LP", "error", err, "pool", pool.Asset)
				}
				vm.k.RemoveLiquidityProvider(ctx, lp)
			}
		} else {
			commit()
			ctx.EventManager().EmitEvents(cacheCtx.EventManager().Events())
		}
		totalCount++
		if totalCount >= lpPerIteration {
			break
		}
	}

	// return true (done) if there are no more LPs to withdraw
	return totalCount < lpPerIteration
}

// unbondLPForRagnarok clears bonded LP units so ragnarok withdrawals can proceed.
func (vm *NetworkMgrVCUR) unbondLPForRagnarok(ctx cosmos.Context, pool Pool, lp *LiquidityProvider) {
	// Fast-path for LPs with no bonded units or legacy bond record.
	bondedUnits := common.SafeSub(lp.Units, lp.GetRemainingUnits())
	if bondedUnits.IsZero() && len(lp.BondedNodes) == 0 && lp.NodeBondAddress.Empty() {
		return
	}
	ctx.Logger().Info("unbonding LP units for ragnarok",
		"pool", pool.Asset,
		"lp", lp.CacaoAddress,
		"bonded_units", bondedUnits.String(),
	)

	// Track bonded nodes so bond provider flags can be cleared if fully unbonded.
	nodeAddrs := make([]cosmos.AccAddress, 0, len(lp.BondedNodes)+1)
	seen := make(map[string]struct{}, len(lp.BondedNodes)+1)
	addNodeAddr := func(addr cosmos.AccAddress) {
		if addr.Empty() {
			return
		}
		key := addr.String()
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		nodeAddrs = append(nodeAddrs, addr)
	}
	updated := false
	if !lp.NodeBondAddress.Empty() {
		// Legacy bonding
		addNodeAddr(lp.NodeBondAddress)
		lp.Unbond(lp.NodeBondAddress, lp.Units)
		lp.BondedNodes = nil
		updated = true
	} else if len(lp.BondedNodes) > 0 {
		// New bonding system
		// Copy the slice before iterating since Unbond mutates BondedNodes.
		bondedNodes := append([]LPBondedNode(nil), lp.BondedNodes...)
		for _, bond := range bondedNodes {
			if bond.NodeAddress.Empty() || bond.Units.IsZero() {
				continue
			}
			addNodeAddr(bond.NodeAddress)
			lp.Unbond(bond.NodeAddress, bond.Units)
			updated = true
		}
	}

	if !updated {
		return
	}

	vm.k.SetLiquidityProvider(ctx, *lp)
	// Clean up bond provider state if this LP no longer bonds to a node.
	vm.unbondLPBondProvidersForRagnarok(ctx, *lp, nodeAddrs)
}

// unbondLPBondProvidersForRagnarok clears bond provider flags when liquidity is fully unbonded.
func (vm *NetworkMgrVCUR) unbondLPBondProvidersForRagnarok(ctx cosmos.Context, lp LiquidityProvider, nodeAddrs []cosmos.AccAddress) {
	if len(nodeAddrs) == 0 {
		return
	}

	// Use the LP address as the bond provider address.
	bondAddr := lp.CacaoAddress
	if bondAddr.IsEmpty() {
		bondAddr = lp.AssetAddress
	}
	if bondAddr.IsEmpty() {
		ctx.Logger().Error("fail to update bond providers for ragnarok unbond: empty bond address", "pool", lp.Asset)
		return
	}
	bpAcc, err := bondAddr.AccAddress()
	if err != nil {
		ctx.Logger().Error("fail to parse bond provider address for ragnarok unbond", "address", bondAddr, "error", err)
		return
	}

	for _, nodeAddr := range nodeAddrs {
		bps, err := vm.k.GetBondProviders(ctx, nodeAddr)
		if err != nil {
			ctx.Logger().Error("fail to get bond providers for ragnarok unbond", "node", nodeAddr, "error", err)
			continue
		}
		// Only unbond the provider if no bonded liquidity remains for this node.
		providerBond, err := vm.k.CalcLPLiquidityBond(ctx, bondAddr, nodeAddr)
		if err != nil {
			ctx.Logger().Error("fail to calc bond provider liquidity for ragnarok unbond", "node", nodeAddr, "bond_provider", bondAddr, "error", err)
			continue
		}
		if providerBond.IsZero() {
			bps.Unbond(bpAcc)
			if ok := bps.Remove(bpAcc); ok {
				ctx.Logger().Info("removing bond provider after ragnarok unbond", "bond_provider", bondAddr, "node", nodeAddr)
			}
			if err := vm.k.SetBondProviders(ctx, bps); err != nil {
				ctx.Logger().Error("fail to save bond providers after ragnarok unbond", "node", nodeAddr, "error", err)
			}
		}
	}
}

// withdrawLiquidity will process a batch of LP per iteration, the batch size is defined by constants.RagnarokProcessNumOfLPPerIteration
// once the all LP get processed, none-gas pool will be removed , gas pool will be set to Suspended
func (vm *NetworkMgrVCUR) withdrawLiquidity(ctx cosmos.Context, pool Pool, na NodeAccount, mgr Manager) error {
	if pool.Status == PoolSuspended {
		ctx.Logger().Info("cannot further withdraw liquidity from a suspended pool", "pool", pool.Asset)
		return nil
	}

	// withdraw savers first
	// done, err := vm.withdrawSavers(ctx, pool, na, mgr)
	// if err != nil || !done {
	// 	return err
	// }

	var err error
	// if saver withdraws are complete, set the pool status to staged and redeem synths
	if pool.Status == PoolAvailable {
		// redeem all synth asset from the pool, and send RUNE to reserve
		ctx.Logger().Info("redeeming synth to reserve", "pool", pool.Asset)
		if err = vm.redeemSynthAssetToReserve(ctx, pool); err != nil {
			ctx.Logger().Error("fail to redeem synth to reserve, continue to ragnarok", "error", err)
		}

		// Before updating the Status, get the pool with deducted BalanceRune from synth redemption.
		pool, err = vm.k.GetPool(ctx, pool.Asset)
		if err != nil {
			return fmt.Errorf("fail to get pool after synth redemption,err: %w", err)
		}

		ctx.Logger().Info("setting pool to staged", "pool", pool.Asset)
		pool.Status = PoolStaged
		if err = vm.k.SetPool(ctx, pool); err != nil {
			return fmt.Errorf("fail to set pool to stage,err: %w", err)
		}
		poolEvent := NewEventPool(pool.Asset, PoolStaged)
		if err = mgr.EventMgr().EmitEvent(ctx, poolEvent); err != nil {
			ctx.Logger().Error("fail to emit pool event", "error", err)
		}
	}

	done := vm.withdrawLPs(ctx, pool, na, mgr)
	if !done {
		return nil
	}

	// update with the deducted balances
	pool, err = vm.k.GetPool(ctx, pool.Asset)
	if err != nil {
		return fmt.Errorf("fail to get pool after ragnarok,err: %w", err)
	}

	// If any CACAO remains in the pool (such as if the last withdraw were Asset-address-only),
	// transfer it to the Reserve to prevent broken-invariant Pool Module oversolvency.
	remainingCacao := common.NewCoin(common.BaseAsset(), pool.BalanceCacao)
	pool.BalanceCacao = cosmos.ZeroUint()
	remainingCacao.Amount = remainingCacao.Amount.Add(pool.PendingInboundCacao)
	pool.PendingInboundCacao = cosmos.ZeroUint()
	if !remainingCacao.IsEmpty() {
		if err = vm.k.SendFromModuleToModule(ctx, AsgardName, ReserveName, common.NewCoins(remainingCacao)); err != nil {
			// Still proceed to suspend the pool, but log the error.
			ctx.Logger().Error("fail to transfer remaining pool ragnarok cacao from asgard to reserve", "error", err)
		}
	}

	// suspend the pool
	poolEvent := NewEventPool(pool.Asset, PoolSuspended)
	if err = mgr.EventMgr().EmitEvent(ctx, poolEvent); err != nil {
		ctx.Logger().Error("fail to emit pool event", "error", err)
	}

	// store gas asset pools as suspended, remove token pools
	if pool.Asset.IsGasAsset() {
		pool.Status = PoolSuspended
		err = vm.k.SetPool(ctx, pool)
		if err != nil {
			ctx.Logger().Error("fail to set pool to suspended", "error", err)
		}
	} else {
		vm.k.RemovePool(ctx, pool.Asset)
	}

	// Now that the pool has been suspended or removed, clear PoolRagnarokStart
	// (used to treat synth supply as 0)
	// in case the pool is ever recreated.
	vm.k.DeletePoolRagnarokStart(ctx, pool.Asset)

	// burn coin from the lending module
	// derivedAsset := pool.Asset.GetDerivedAsset()
	// balance := vm.k.GetBalanceOfModule(ctx, LendingName, derivedAsset.Native())
	// if !balance.IsZero() {
	// 	coins := []common.Coin{common.NewCoin(derivedAsset, balance)}
	// 	if err = vm.k.SendFromModuleToModule(ctx, LendingName, ModuleName, coins); err != nil {
	// 		ctx.Logger().Error("failed to send derived asset to minter for burning", "error", err)
	// 	} else {
	// 		for i := range coins {
	// 			if err = mgr.Keeper().BurnFromModule(ctx, ModuleName, coins[i]); err != nil {
	// 				ctx.Logger().Error("failed to burn derived asset from minter module", "error", err, "coin", coins[i].String())
	// 			}
	// 		}
	// 	}
	// }

	// remove synth and derived asset pools
	vm.k.RemovePool(ctx, pool.Asset.GetSyntheticAsset())
	// vm.k.RemovePool(ctx, pool.Asset.GetDerivedAsset())

	return err
}

// UpdateNetwork Update the network data to reflect changing in this block
func (vm *NetworkMgrVCUR) UpdateNetwork(ctx cosmos.Context, constAccessor constants.ConstantValues, gasManager GasManager, eventMgr EventManager) error {
	network, err := vm.k.GetNetwork(ctx)
	if err != nil {
		return fmt.Errorf("fail to get existing network data: %w", err)
	}

	// Pay REVSHARE before the early returns below, so attributed affiliates
	// are paid and rev_share events emitted in every block.
	totalRevShare := vm.payRevShare(ctx, eventMgr)

	totalReserve := vm.k.GetRuneBalanceOfModule(ctx, ReserveName)

	// when total reserve is zero , can't pay reward
	if totalReserve.IsZero() {
		return nil
	}
	currentHeight := uint64(ctx.BlockHeight())
	pools, totalProvidedLiquidity, err := vm.getTotalProvidedLiquidityRune(ctx)
	if err != nil {
		return fmt.Errorf("fail to get available pools and total provided liquidity rune: %w", err)
	}

	// If no Rune is provided liquidity, then don't give out block rewards.
	if totalProvidedLiquidity.IsZero() {
		return nil // If no Rune is provided liquidity, then don't give out block rewards.
	}

	// get total liquidity fees
	totalLiquidityFees, err := vm.k.GetTotalLiquidityFees(ctx, currentHeight)
	if err != nil {
		return fmt.Errorf("fail to get total liquidity fee: %w", err)
	}

	// NOTE: if we continue to have remaining gas to pay off (which is
	// extremely unlikely), ignore it for now (attempt to recover in the next
	// block). This should be OK as the asset amount in the pool has already
	// been deducted so the balances are correct. Just operating at a deficit.
	totalBonded, err := vm.getTotalActiveBond(ctx)
	if err != nil {
		return fmt.Errorf("fail to get total active bond: %w", err)
	}

	// REVSHARE comes off the top: the Reserve already paid it above, and the
	// split below works on the liquidity fees left after it.
	systemIncome := common.SafeSub(totalLiquidityFees, totalRevShare)

	// Bond and LPs share 75% of the system income. 10% goes to maya fund, 5%
	// to cacao pool (if enabled), 1% to maya auto buyer and 4% stays in the
	// reserve; POLReserveSystemIncomeBps (default 5%) goes to the pol_reserve
	// module and comes out of the bond/LP share.
	tenPercentLiquidityFees := common.GetSafeShare(cosmos.NewUint(1000), cosmos.NewUint(10_000), systemIncome)
	polReserveBps := clampPOLReserveSystemIncomeBps(vm.k.GetConfigInt64(ctx, constants.POLReserveSystemIncomeBps))
	polReserveLiquidityFees := common.GetSafeShare(cosmos.NewUint(uint64(polReserveBps)), cosmos.NewUint(10_000), systemIncome)
	rewardsLiquidityFees := common.SafeSub(systemIncome.Sub(tenPercentLiquidityFees.MulUint64(2)), polReserveLiquidityFees)

	bondReward, bondShare := vm.calcBlockRewards(ctx, totalProvidedLiquidity, totalBonded, rewardsLiquidityFees)
	network.NodeIncomeSplit = int64(bondShare.Uint64())
	network.LPIncomeSplit = int64(10_000) - network.NodeIncomeSplit

	// Pools also return the REVSHARE the Reserve paid, so it reduces LP income
	// like every other share.
	evtPools, err := vm.deductPoolRewardDeficit(ctx, pools, totalLiquidityFees, bondReward.Add(tenPercentLiquidityFees.MulUint64(2)).Add(polReserveLiquidityFees).Add(totalRevShare))
	if err != nil {
		return err
	}

	reserveBalance := vm.k.GetRuneBalanceOfModule(ctx, ReserveName)
	// Move Rune from the Reserve to the Bond
	coin := common.NewCoin(common.BaseNative, bondReward)
	if !bondReward.IsZero() && reserveBalance.GTE(bondReward) {
		if err = vm.k.SendFromModuleToModule(ctx, ReserveName, BondName, common.NewCoins(coin)); err != nil {
			ctx.Logger().Error("fail to transfer funds from reserve to bond", "error", err)
			return fmt.Errorf("fail to transfer funds from reserve to bond: %w", err)
		}
	}
	network.BondRewardRune = network.BondRewardRune.Add(bondReward) // Add here for individual Node collection later

	// Move Cacao from the Reserve to the Maya fund
	mayaFundRewards := cosmos.ZeroUint()
	coin = common.NewCoin(common.BaseNative, tenPercentLiquidityFees)
	reserveBalance = vm.k.GetRuneBalanceOfModule(ctx, ReserveName)
	if !tenPercentLiquidityFees.IsZero() && reserveBalance.GTE(tenPercentLiquidityFees) {
		if err = vm.k.SendFromModuleToModule(ctx, ReserveName, MayaFund, common.NewCoins(coin)); err != nil {
			ctx.Logger().Error("fail to transfer funds from reserve to maya_fund", "error", err)
			return fmt.Errorf("fail to transfer funds from reserve to maya_fund: %w", err)
		}
		mayaFundRewards = tenPercentLiquidityFees
	}

	i, err := getTotalActiveNodeWithBond(ctx, vm.k)
	if err != nil {
		return fmt.Errorf("fail to get total active node account: %w", err)
	}
	network.TotalBondUnits = network.TotalBondUnits.Add(cosmos.NewUint(uint64(i))) // Add 1 unit for each active Node

	// If CACAOPool rewards enabled move %5 liquidity rewards from Reserve to CACAOPool
	cacaoPoolRewards := cosmos.ZeroUint()
	cacaoPoolRewardsEnabled := vm.k.GetConfigInt64(ctx, constants.CACAOPoolRewardsEnabled)
	if cacaoPoolRewardsEnabled > 0 {
		// Move Cacao from the Reserve to the CACAOPool module
		fivePercentLiquidityFees := tenPercentLiquidityFees.QuoUint64(2)
		reserveBalance = vm.k.GetRuneBalanceOfModule(ctx, ReserveName)
		if !fivePercentLiquidityFees.IsZero() && reserveBalance.GTE(fivePercentLiquidityFees) {
			coin = common.NewCoin(common.BaseNative, fivePercentLiquidityFees)
			if err = vm.k.SendFromModuleToModule(ctx, ReserveName, CACAOPoolName, common.NewCoins(coin)); err != nil {
				ctx.Logger().Error("fail to transfer funds from Reserve to CACAOPool module", "error", err)
				return fmt.Errorf("fail to transfer funds from Reserve to CACAOPool module: %w", err)
			}
			var cacaoPool CACAOPool
			cacaoPool, err = vm.k.GetCACAOPool(ctx)
			if err != nil {
				return fmt.Errorf("fail to get CACAOPool: %w", err)
			}
			cacaoPool.CacaoDeposited = cacaoPool.CacaoDeposited.Add(fivePercentLiquidityFees)
			vm.k.SetCACAOPool(ctx, cacaoPool)
			cacaoPoolRewards = fivePercentLiquidityFees
		}
	}

	// Move 1% of liquidity fees from Reserve to Maya Auto Buyer module
	mayaAutoBuyerRewards := cosmos.ZeroUint()
	mayaAutoBuyerPerc := vm.k.GetConfigInt64(ctx, constants.MayaAutoBuyerPerc)
	if mayaAutoBuyerPerc > 0 {
		autoBuyerLiquidityFees := common.GetSafeShare(cosmos.NewUint(uint64(mayaAutoBuyerPerc*100)), cosmos.NewUint(10_000), systemIncome)
		reserveBalance = vm.k.GetRuneBalanceOfModule(ctx, ReserveName)
		if !autoBuyerLiquidityFees.IsZero() && reserveBalance.GTE(autoBuyerLiquidityFees) {
			coin = common.NewCoin(common.BaseNative, autoBuyerLiquidityFees)
			if err = vm.k.SendFromModuleToModule(ctx, ReserveName, MayaAutoBuyerName, common.NewCoins(coin)); err != nil {
				ctx.Logger().Error("fail to transfer funds from Reserve to MayaAutoBuyer module", "error", err)
				return fmt.Errorf("fail to transfer funds from Reserve to MayaAutoBuyer module: %w", err)
			}
			mayaAutoBuyerRewards = autoBuyerLiquidityFees
		}
	}

	// Move POLReserveSystemIncomeBps of liquidity fees from Reserve to the pol_reserve module
	polReserveRewards := cosmos.ZeroUint()
	reserveBalance = vm.k.GetRuneBalanceOfModule(ctx, ReserveName)
	if !polReserveLiquidityFees.IsZero() && reserveBalance.GTE(polReserveLiquidityFees) {
		coin = common.NewCoin(common.BaseNative, polReserveLiquidityFees)
		if err = vm.k.SendFromModuleToModule(ctx, ReserveName, POLReserveName, common.NewCoins(coin)); err != nil {
			ctx.Logger().Error("fail to transfer funds from Reserve to pol_reserve module", "error", err)
			return fmt.Errorf("fail to transfer funds from Reserve to pol_reserve module: %w", err)
		}
		polReserveRewards = polReserveLiquidityFees
	}

	rewardEvt := NewEventRewards(bondReward, evtPools, cacaoPoolRewards, mayaFundRewards, mayaAutoBuyerRewards)
	rewardEvt.PolReserveReward = polReserveRewards
	if err = eventMgr.EmitEvent(ctx, rewardEvt); err != nil {
		return fmt.Errorf("fail to emit reward event: %w", err)
	}

	return vm.k.SetNetwork(ctx, network)
}

// payRevShare pays each MAYAName in the per-block REVSHARE accumulator
// REVSHARE-<mayaname> bps (capped at RevShareMaxBps) of the swap liquidity
// fees attributed to it. CACAO moves from the Reserve to the affiliate
// collector module and is credited to the MAYAName's collector. Every entry
// emits a rev_share event; an expired MAYAName or a zero mimir gets a zero
// payout. It returns the total paid. EndBlock flushes the paid collectors
// and clears the accumulator.
func (vm *NetworkMgrVCUR) payRevShare(ctx cosmos.Context, eventMgr EventManager) cosmos.Uint {
	totalRevShare := cosmos.ZeroUint()
	for _, entry := range vm.k.GetAffiliateLiquidityFees(ctx) {
		var owner cosmos.AccAddress
		mn, err := vm.k.GetMAYAName(ctx, entry.MAYAName)
		if err == nil {
			owner = mn.Owner
		}
		bps, err := vm.k.GetMimirWithRef(ctx, constants.MimirTemplateRevShareMAYAName, entry.MAYAName)
		if err != nil || bps < 0 {
			bps = 0
		}
		if bps > constants.RevShareMaxBps {
			bps = constants.RevShareMaxBps
		}
		payout := cosmos.ZeroUint()
		if !owner.Empty() && bps > 0 {
			payout = common.GetSafeShare(cosmos.NewUint(uint64(bps)), cosmos.NewUint(constants.MaxBasisPts), entry.Fee)
		}
		if !payout.IsZero() {
			if err = vm.creditRevShare(ctx, entry.MAYAName, payout); err != nil {
				ctx.Logger().Error("fail to pay revshare", "mayaname", entry.MAYAName, "error", err)
				payout = cosmos.ZeroUint()
			}
		}
		totalRevShare = totalRevShare.Add(payout)
		if err = eventMgr.EmitEvent(ctx, NewEventRevShare(entry.MAYAName, owner, entry.Fee, bps, payout)); err != nil {
			ctx.Logger().Error("fail to emit rev_share event", "error", err)
		}
	}
	return totalRevShare
}

// creditRevShare moves the payout from the Reserve to the affiliate collector
// module and credits it to the MAYAName's collector, both or neither.
func (vm *NetworkMgrVCUR) creditRevShare(ctx cosmos.Context, name string, payout cosmos.Uint) error {
	cacheCtx, commit := ctx.CacheContext()
	coin := common.NewCoin(common.BaseNative, payout)
	if err := vm.k.SendFromModuleToModule(cacheCtx, ReserveName, AffiliateCollectorName, common.NewCoins(coin)); err != nil {
		return fmt.Errorf("fail to send revshare to affiliate collector: %w", err)
	}
	collector, err := vm.k.GetAffiliateCollector(cacheCtx, name)
	if err != nil {
		return fmt.Errorf("fail to get affiliate collector: %w", err)
	}
	collector.CacaoAmount = collector.CacaoAmount.Add(payout)
	vm.k.SetAffiliateCollector(cacheCtx, collector)
	commit()
	ctx.EventManager().EmitEvents(cacheCtx.EventManager().Events())
	return nil
}

// flushRevShare runs the preferred asset check for every MAYAName in the
// REVSHARE accumulator, so a collector that only receives REVSHARE still
// swaps to the preferred asset (or is released when there is none). It then
// clears the per-block accumulator, whatever UpdateNetwork did.
func (vm *NetworkMgrVCUR) flushRevShare(ctx cosmos.Context, mgr Manager) {
	for _, entry := range vm.k.GetAffiliateLiquidityFees(ctx) {
		if !vm.k.MAYANameExists(ctx, entry.MAYAName) {
			continue
		}
		collector, err := vm.k.GetAffiliateCollector(ctx, entry.MAYAName)
		if err != nil || collector.CacaoAmount.IsZero() {
			continue
		}
		mn, err := vm.k.GetMAYAName(ctx, entry.MAYAName)
		if err != nil {
			continue
		}
		swapIndex := 0
		if err = checkAndTriggerPreferredAssetSwap(ctx, mgr, mn, &swapIndex); err != nil {
			ctx.Logger().Error("fail to flush revshare collector", "mayaname", entry.MAYAName, "error", err)
		}
	}
	vm.k.DeleteAffiliateLiquidityFees(ctx)
}

func (vm *NetworkMgrVCUR) getTotalProvidedLiquidityRune(ctx cosmos.Context) (Pools, cosmos.Uint, error) {
	// First get active pools and total provided liquidity Rune
	totalProvidedLiquidity := cosmos.ZeroUint()
	var pools Pools
	iterator := vm.k.GetPoolIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var pool Pool
		if err := vm.k.Cdc().Unmarshal(iterator.Value(), &pool); err != nil {
			return nil, cosmos.ZeroUint(), fmt.Errorf("fail to unmarshal pool: %w", err)
		}
		if pool.Asset.IsNative() {
			continue
		}
		if !pool.BalanceCacao.IsZero() {
			totalProvidedLiquidity = totalProvidedLiquidity.Add(pool.BalanceCacao)
			pools = append(pools, pool)
		}
	}
	return pools, totalProvidedLiquidity, nil
}

func (vm *NetworkMgrVCUR) getTotalActiveBond(ctx cosmos.Context) (cosmos.Uint, error) {
	totalBonded := cosmos.ZeroUint()
	nodes, err := vm.k.ListActiveValidators(ctx)
	if err != nil {
		return cosmos.ZeroUint(), fmt.Errorf("fail to get all active accounts: %w", err)
	}
	for _, node := range nodes {
		nodeBond, err := vm.k.CalcNodeLiquidityBond(ctx, node)
		if err != nil {
			return cosmos.ZeroUint(), fmt.Errorf("fail to calculate node liquidity bond: %w", err)
		}
		totalBonded = totalBonded.Add(nodeBond)
	}
	return totalBonded, nil
}

// Calculate pool deficit based on the pool's accrued fees compared with total fees.
func (vm *NetworkMgrVCUR) calcPoolDeficit(lpDeficit, totalFees, poolFees cosmos.Uint) cosmos.Uint {
	return common.GetSafeShare(poolFees, totalFees, lpDeficit)
}

// Calculate the block rewards that bonders and liquidity providers should receive
func (vm *NetworkMgrVCUR) calcBlockRewards(ctx cosmos.Context, totalProvidedLiquidity, totalBonded, totalLiquidityFees cosmos.Uint) (cosmos.Uint, cosmos.Uint) {
	// Check if we have a Mimir value for the incentive curve control
	incentiveCurveControl, err := vm.k.GetMimir(ctx, constants.IncentiveCurveControl.String())
	if err == nil && incentiveCurveControl >= 0 && incentiveCurveControl <= 10_000 {
		basisPoints := uint64(incentiveCurveControl)
		bondShare := common.GetSafeShare(cosmos.NewUint(uint64(incentiveCurveControl)), cosmos.NewUint(10_000), totalLiquidityFees)
		return bondShare, cosmos.NewUint(basisPoints)
	}

	if totalProvidedLiquidity.IsZero() || totalBonded.IsZero() || totalProvidedLiquidity.LT(totalBonded) {
		// something is wrong
		ctx.Logger().Error("error calculating rewards", "totalProvidedLiquidity", totalProvidedLiquidity, "totalBonded", totalBonded)
		return totalLiquidityFees, cosmos.NewUint(10_000)
	}

	tlD := cosmos.NewDecFromBigInt(totalProvidedLiquidity.BigInt())
	tbD := cosmos.NewDecFromBigInt(totalBonded.BigInt())
	xD := tbD.Quo(tlD)

	// If x <= 0.75, ner = 1
	if xD.LTE(cosmos.NewDec(3).QuoInt64(4)) {
		return totalLiquidityFees, cosmos.NewUint(10_000)
	}

	// else x > 0.75, ner = 4(1-x)
	tfD := cosmos.NewDecFromBigInt(totalLiquidityFees.BigInt())
	yD := cosmos.NewDec(1).Sub(xD)
	partD := yD.MulInt64(4)
	bondShare := cosmos.NewUint(uint64(partD.MulInt64(int64(10_000)).RoundInt64()))
	bondSplitD := partD.Mul(tfD)
	bondSplit := cosmos.NewUint(uint64(bondSplitD.RoundInt64()))

	return bondSplit, bondShare
}

// deductPoolRewardDeficit - When swap fees accrued by the pools surpass what
// the incentive pendulum dictates, the difference (lpDeficit) is deducted from
// the pools and sent to the reserve. The amount of RUNE deducted from each
// pool is in proportion to the amount of fees it accrued:
//
// deduction = (poolFees / totalLiquidityFees) * lpDeficit
func (vm *NetworkMgrVCUR) deductPoolRewardDeficit(ctx cosmos.Context, pools Pools, totalLiquidityFees, lpDeficit cosmos.Uint) ([]PoolAmt, error) {
	poolAmts := make([]PoolAmt, 0)
	for _, pool := range pools {
		if !pool.IsAvailable() {
			continue
		}
		poolFees, err := vm.k.GetPoolLiquidityFees(ctx, uint64(ctx.BlockHeight()), pool.Asset)
		if err != nil {
			return poolAmts, fmt.Errorf("fail to get liquidity fees for pool(%s): %w", pool.Asset, err)
		}
		if pool.BalanceCacao.IsZero() || poolFees.IsZero() { // Safety checks
			continue
		}
		poolDeficit := vm.calcPoolDeficit(lpDeficit, totalLiquidityFees, poolFees)
		// when pool deficit is zero , the pool doesn't pay deficit
		if poolDeficit.IsZero() {
			continue
		}
		coin := common.NewCoin(common.BaseNative, poolDeficit)
		if err := vm.k.SendFromModuleToModule(ctx, AsgardName, ReserveName, common.NewCoins(coin)); err != nil {
			ctx.Logger().Error("fail to transfer funds from asgard to reserve", "error", err)
			return poolAmts, fmt.Errorf("fail to transfer funds from asgard to reserve: %w", err)
		}
		if poolDeficit.GT(pool.BalanceCacao) {
			poolDeficit = pool.BalanceCacao
		}
		pool.BalanceCacao = common.SafeSub(pool.BalanceCacao, poolDeficit)
		if err := vm.k.SetPool(ctx, pool); err != nil {
			return poolAmts, fmt.Errorf("fail to set pool: %w", err)
		}
		poolAmts = append(poolAmts, PoolAmt{
			Asset:  pool.Asset,
			Amount: 0 - int64(poolDeficit.Uint64()),
		})
	}
	return poolAmts, nil
}

// checkPoolRagnarok iterate through all the pools to see whether there are pools need to be ragnarok
// this function will only run in an interval , defined by constants.FundMigrationInterval
func (vm *NetworkMgrVCUR) checkPoolRagnarok(ctx cosmos.Context, mgr Manager) error {
	// check whether pool need to be ragnarok per constants.FundMigrationInterval
	migrateInterval := vm.k.GetConfigInt64(ctx, constants.FundMigrationInterval)
	if migrateInterval <= 0 {
		return nil
	}
	if ctx.BlockHeight()%migrateInterval > 0 {
		return nil
	}
	pools, err := vm.k.GetPools(ctx)
	if err != nil {
		return err
	}

	for _, pool := range pools {
		// skip synthetic pool records
		if pool.Asset.IsSyntheticAsset() {
			continue
		}

		// The Ragnarok key for the ETH.FOO pool would be RAGNAROK-ETH-FOO.
		if !vm.k.IsRagnarok(ctx, []common.Asset{pool.Asset}) {
			continue
		}

		if pool.Asset.IsGasAsset() && !vm.canRagnarokGasPool(ctx, pool.Asset.GetChain(), pools) {
			continue
		}
		if err := vm.ragnarokPool(ctx, mgr, pool); err != nil {
			ctx.Logger().Error("fail to ragnarok pool", "error", err)
		}
	}

	return nil
}

// canRagnarokGasPool check whether a gas pool can be ragnarok
// On blockchain that support multiple assets, make sure gas pool doesn't get ragnarok before none-gas asset pool
func (vm *NetworkMgrVCUR) canRagnarokGasPool(ctx cosmos.Context, c common.Chain, allPools Pools) bool {
	for _, pool := range allPools {
		if pool.Status == PoolSuspended {
			continue
		}
		if pool.Asset.GetChain().Equals(c) && !pool.Asset.IsGasAsset() {
			ctx.Logger().
				With("asset", pool.Asset.String()).
				Info("gas asset pool can't ragnarok when none-gas asset pool still exist")
			return false
		}
	}
	return true
}

func (vm *NetworkMgrVCUR) redeemSynthAssetToReserve(ctx cosmos.Context, p Pool) error {
	totalSupply := vm.k.GetTotalSupply(ctx, p.Asset.GetSyntheticAsset())
	if totalSupply.IsZero() {
		return nil
	}
	cacaoValue := p.AssetValueInRune(totalSupply)

	// Never send more CACAO from the Pool Module than the Pool has available to send.
	if cacaoValue.GT(p.BalanceCacao) {
		cacaoValue = p.BalanceCacao
	}

	p.BalanceCacao = common.SafeSub(p.BalanceCacao, cacaoValue)
	// Here didn't set synth unit to zero , but `GetTotalSupply` will check pool ragnarok status
	// with GetPoolRagnarokStart, then the synth supply will return zero.
	if err := vm.k.SetPool(ctx, p); err != nil {
		return fmt.Errorf("fail to save pool,err: %w", err)
	}
	vm.k.SetPoolRagnarokStart(ctx, p.Asset)
	if err := vm.k.SendFromModuleToModule(ctx, AsgardName, ReserveName,
		common.NewCoins(common.NewCoin(common.BaseNative, cacaoValue))); err != nil {
		ctx.Logger().Error("fail to send redeemed synth RUNE to reserve", "error", err)
	}
	ctx.Logger().
		With("synth_supply", totalSupply.String()).
		With("cacao_amount", cacaoValue).
		Info("sending synth redeem RUNE to Reserve")
	return nil
}

// poolHasBondedLiquidity returns true if any LP in the pool has bonded units.
func (vm *NetworkMgrVCUR) poolHasBondedLiquidity(ctx cosmos.Context, asset common.Asset) (bool, error) {
	iterator := vm.k.GetLiquidityProviderIterator(ctx, asset)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var lp LiquidityProvider
		if err := vm.k.Cdc().Unmarshal(iterator.Value(), &lp); err != nil {
			return false, err
		}
		bondedUnits := common.SafeSub(lp.Units, lp.GetRemainingUnits())
		if !bondedUnits.IsZero() {
			return true, nil
		}
	}
	return false, nil
}

func (vm *NetworkMgrVCUR) ragnarokPool(ctx cosmos.Context, mgr Manager, p Pool) error {
	if p.Status == PoolSuspended {
		ctx.Logger().Info("cannot further ragnarok a suspended pool", "pool", p.Asset)
		return nil
	}

	withBondEnabled := mgr.Keeper().GetConfigInt64(ctx, constants.RagnarokWithBondEnabled) > 0
	if !withBondEnabled {
		hasBonded, err := vm.poolHasBondedLiquidity(ctx, p.Asset)
		if err != nil {
			return err
		}
		if hasBonded {
			return fmt.Errorf("ragnarok blocked for pool %s: bonded liquidity exists", p.Asset)
		}
	}

	nas, err := vm.k.ListActiveValidators(ctx)
	if err != nil {
		ctx.Logger().Error("can't get active nodes", "error", err)
		return err
	}
	if len(nas) == 0 {
		return fmt.Errorf("can't find any active nodes")
	}
	na := nas[0]

	return vm.withdrawLiquidity(ctx, p, na, mgr)
}

// DistributeMayaFund distributes the tokens that are in the MayaFund in MinRuneForMayaFundDist multiples,
// the rest should stay on the MayaFund and should be distributed until it reaches another multiple.
// Loss of precision in token.Amount is desired and expected.
func (vm *NetworkMgrVCUR) DistributeMayaFund(ctx cosmos.Context, mgr Manager) {
	// Efficiently iterate only accounts with MayaToken balances
	mgrs, ok := mgr.(*Mgrs)
	if !ok {
		ctx.Logger().Error("failed to cast manager to Mgrs")
		return
	}
	coinKeeper := mgrs.coinKeeper
	mayaFundCacaoBalance := mgr.Keeper().GetRuneBalanceOfModule(ctx, MayaFund)
	mayaFundCacaoCoin := common.NewCoin(common.BaseNative, mayaFundCacaoBalance)
	totalAmountOfMayaOnChain := mgr.Keeper().GetTotalSupply(ctx, common.MayaNative)

	minMultiple := mgr.Keeper().GetConfigInt64(ctx, constants.MinCacaoForMayaFundDist)
	minMultipleUint := cosmos.NewUint(uint64(minMultiple))

	ctx.Logger().Info("starting MayaFund distribution", "maya_fund_balance", mayaFundCacaoBalance.String(),
		"total_maya_supply", totalAmountOfMayaOnChain.String(), "min_multiple", minMultiple)

	// Distribute only if the amount of cacao is at least MinMultiple
	if !mayaFundCacaoCoin.Amount.GTE(minMultipleUint) {
		ctx.Logger().Info("MayaFund balance below minimum threshold, skipping distribution",
			"balance", mayaFundCacaoBalance.String(), "min_required", minMultipleUint.String())
		return
	}

	// Compute the distributable amount once: floor to nearest multiple
	multiples := mayaFundCacaoCoin.Amount.Quo(minMultipleUint)
	cacaoOnMayaFund := minMultipleUint.Mul(multiples)

	if cacaoOnMayaFund.IsZero() || totalAmountOfMayaOnChain.IsZero() {
		ctx.Logger().Info("MayaFund distribution skipped: zero distributable amount or zero maya supply",
			"distributable", cacaoOnMayaFund.String(), "maya_supply", totalAmountOfMayaOnChain.String())
		return
	}

	coinKeeper.IterateAllBalances(ctx, func(accAddress sdk.AccAddress, coin sdk.Coin) bool {
		// Filter: only process accounts with MayaToken
		if coin.Denom != common.MayaNative.Native() || coin.Amount.IsZero() {
			return false // Continue to next balance
		}

		address, err := common.NewAddress(accAddress.String(), mgr.Keeper().GetVersion())
		if err != nil {
			ctx.Logger().Error("fail to create address", "error", err)
			return false
		}

		// Avoid uint64 truncation by converting using BigInt
		part := cosmos.NewUintFromBigInt(coin.Amount.BigInt())
		mayaAmt := common.GetSafeShare(part, totalAmountOfMayaOnChain, cacaoOnMayaFund)
		if mayaAmt.IsZero() {
			return false
		}

		mayaCoins := common.NewCoins(common.NewCoin(mayaFundCacaoCoin.Asset, mayaAmt))

		// If the address is a module account, apply special routing
		if IsModuleAccAddress(mgr.Keeper(), accAddress) {
			vm.distributeMayaFundToModuleAccount(ctx, mgr, accAddress, address, mayaFundCacaoCoin.Asset, mayaAmt, mayaCoins)
			return false
		}

		if err := mgr.Keeper().SendFromModuleToAccount(ctx, MayaFund, accAddress, mayaCoins); err != nil {
			ctx.Logger().Error("fail to send CACAO on MayaFund", "address", address.String(),
				"amount", mayaAmt.String(), "error", err)
		} else {
			ctx.Logger().Info("MayaFund distribution successful", "address", address.String(),
				"cacao_amount", mayaAmt.String(), "maya_balance", part.String())

			// Emit DistributeMayaFund event for each successful distribution
			evt := NewEventDistributeMayaFund(address, mayaAmt)
			if err := vm.eventMgr.EmitEvent(ctx, evt); err != nil {
				ctx.Logger().Error("fail to emit distribute maya fund event", "error", err)
			}
		}
		return false // Continue to next balance
	})
}

// distributeMayaFundToModuleAccount routes a module account's MayaFund CACAO share.
// MayaFund itself is skipped. Asgard is split between MayaAutoBuyer and Asgard per
// MayaFundAsgardAutoBuyerPerc (mimir-controlled, default 50%). All other module accounts
// are redirected entirely to MayaAutoBuyer.
func (vm *NetworkMgrVCUR) distributeMayaFundToModuleAccount(
	ctx cosmos.Context,
	mgr Manager,
	accAddress cosmos.AccAddress,
	address common.Address,
	cacaoAsset common.Asset,
	mayaAmt cosmos.Uint,
	mayaCoins common.Coins,
) {
	// Skip MayaFund to avoid sending from MayaFund to itself
	if accAddress.Equals(mgr.Keeper().GetModuleAccAddress(MayaFund)) {
		return
	}

	// For Asgard: split between MayaAutoBuyer and Asgard per MayaFundAsgardAutoBuyerPerc
	if accAddress.Equals(mgr.Keeper().GetModuleAccAddress(AsgardName)) {
		autoBuyerPerc := mgr.Keeper().GetConfigInt64(ctx, constants.MayaFundAsgardAutoBuyerPerc)
		if autoBuyerPerc < 0 {
			autoBuyerPerc = 0
		} else if autoBuyerPerc > 100 {
			autoBuyerPerc = 100
		}
		autoBuyerAmt := mayaAmt.MulUint64(uint64(autoBuyerPerc)).QuoUint64(100)
		asgardAmt := mayaAmt.Sub(autoBuyerAmt)
		if !autoBuyerAmt.IsZero() {
			autoBuyerCoins := common.NewCoins(common.NewCoin(cacaoAsset, autoBuyerAmt))
			if err := mgr.Keeper().SendFromModuleToModule(ctx, MayaFund, MayaAutoBuyerName, autoBuyerCoins); err != nil {
				ctx.Logger().Error("fail to send CACAO from MayaFund to MayaAutoBuyer (asgard split)", "amount", autoBuyerAmt.String(), "error", err)
			}
		}
		if !asgardAmt.IsZero() {
			asgardCoins := common.NewCoins(common.NewCoin(cacaoAsset, asgardAmt))
			if err := mgr.Keeper().SendFromModuleToModule(ctx, MayaFund, AsgardName, asgardCoins); err != nil {
				ctx.Logger().Error("fail to send CACAO from MayaFund to Asgard", "amount", asgardAmt.String(), "error", err)
			}
		}
		ctx.Logger().Info("MayaFund distribution split for Asgard", "auto_buyer_amount", autoBuyerAmt.String(),
			"asgard_amount", asgardAmt.String(), "auto_buyer_perc", autoBuyerPerc)
		return
	}

	// All other module accounts: redirect entirely to MayaAutoBuyer
	if err := mgr.Keeper().SendFromModuleToModule(ctx, MayaFund, MayaAutoBuyerName, mayaCoins); err != nil {
		ctx.Logger().Error("fail to send CACAO from MayaFund to MayaAutoBuyer", "module_address", address.String(),
			"amount", mayaAmt.String(), "error", err)
	} else {
		ctx.Logger().Info("MayaFund distribution redirected to MayaAutoBuyer", "module_address", address.String(),
			"cacao_amount", mayaAmt.String())
	}
}

// DynamicInflation mints some percentage of the inflation and distributes it to the pools and system income
// in case a threshold is not reached.
func (vm *NetworkMgrVCUR) DynamicInflation(ctx cosmos.Context, mgr Manager, constAccessor constants.ConstantValues) error {
	reserveBalance := vm.k.GetRuneBalanceOfModule(ctx, ReserveName)
	amtCacaoOnChain := vm.k.GetTotalSupply(ctx, common.BaseNative).Sub(reserveBalance)
	amtCacaoOnPools, err := vm.getCacaoOnPools(ctx, allPoolStatus())
	if err != nil {
		return err
	}
	if amtCacaoOnPools.IsZero() {
		ctx.Logger().Info("DynamicInflation: No cacao on pools")
		return nil
	}

	mulValue, err := vm.k.GetMimir(ctx, constants.InflationFormulaMulValue.String())
	if err != nil || mulValue < 0 || mulValue > 10000 {
		mulValue = constAccessor.GetInt64Value(constants.InflationFormulaMulValue)
	}
	sumValue, err := vm.k.GetMimir(ctx, constants.InflationFormulaSumValue.String())
	if err != nil || sumValue < 0 || mulValue > 10000 {
		sumValue = constAccessor.GetInt64Value(constants.InflationFormulaSumValue)
	}
	yThold, err := vm.k.GetMimir(ctx, constants.InflationPercentageThreshold.String())
	if err != nil || yThold < 0 || mulValue > 10000 {
		yThold = constAccessor.GetInt64Value(constants.InflationPercentageThreshold)
	}

	// y = CACAO in Pools divided by CACAO total supply minus CACAO on Reserve			[multiplied by 10000 to get decimals]
	y := amtCacaoOnPools.Mul(cosmos.NewUint(10000)).Quo(amtCacaoOnChain)
	// inflation = ((1-y) * 40%) + 1%							                                  [multiplied by 10000 to get decimals]
	inflation := ((cosmos.NewUint(10000).Sub(y)).Mul(cosmos.NewUint(uint64(mulValue)))).Add(cosmos.NewUint(uint64(10000 * sumValue)))

	// If 'y' is over a threshold or equal to zero it should not mint anything,
	// when ratio between cacao in pools and total supply is below 1 we won't distribute
	if y.GTE(cosmos.NewUint(uint64(yThold))) || y.IsZero() {
		return nil
	}

	// Get the amount of cacao to mint based on the inflation, divied by BlocksPerYear to get value PerBlock.	[dividied by 10000*10000 from previous multiplications]
	ctx.Logger().Info("DynamicInflation", "Inflation value", float32(inflation.Uint64())/float32(1000000))
	cacaoToMint := amtCacaoOnChain.Mul(inflation).Quo(cosmos.NewUint(uint64(constAccessor.GetInt64Value(constants.BlocksPerYear))).Mul(cosmos.NewUint(100000000)))
	return vm.distributeDynamicInflation(ctx, constAccessor, cacaoToMint)
}

// Helper function to get AllPoolStatus value
func allPoolStatus() PoolStatus {
	return PoolAvailable & PoolStaged & PoolSuspended
}

// getCacaoOnPools returns the total amount of CACAO in pools with the given status
func (vm *NetworkMgrVCUR) getCacaoOnPools(ctx cosmos.Context, poolStatus PoolStatus) (cosmos.Uint, error) {
	cacao := cosmos.ZeroUint()
	pools, err := vm.k.GetPools(ctx)
	if err != nil {
		return cacao, err
	}
	// AllPoolStatus is defined as a combination of all statuses (PoolAvailable & PoolStaged & PoolSuspended)
	allStatus := allPoolStatus()
	for _, pool := range pools {
		if poolStatus != allStatus && pool.Status != poolStatus {
			continue
		}
		cacao = cacao.Add(pool.BalanceCacao)
	}

	return cacao, nil
}

// distributeDynamicInflation distributes the amount of cacao specified by the DynamicInflation calculation
func (vm *NetworkMgrVCUR) distributeDynamicInflation(ctx cosmos.Context, constAccessor constants.ConstantValues, cacaoToMint cosmos.Uint) error {
	if cacaoToMint.IsZero() {
		return errors.New("nothing to mint on distributeDynamicInflation")
	}

	if err := vm.k.MintToModule(ctx, ModuleName, common.NewCoin(common.BaseNative, cacaoToMint)); err != nil {
		return err
	}

	poolPerc, err := vm.k.GetMimir(ctx, constants.InflationPoolPercentage.String())
	if err != nil || poolPerc < 0 {
		poolPerc = constAccessor.GetInt64Value(constants.InflationPoolPercentage)
	}

	// Distribute the cacao minted into the pools
	cacaoForPools := cacaoToMint.Mul(cosmos.NewUint(uint64(poolPerc))).Quo((cosmos.NewUint(100)))
	if !cacaoForPools.IsZero() {
		var amtCacaoOnPools cosmos.Uint
		amtCacaoOnPools, err = vm.getCacaoOnPools(ctx, PoolAvailable)
		if err != nil {
			return err
		}
		var pools Pools
		pools, err = vm.k.GetPools(ctx)
		if err != nil {
			return err
		}
		for _, pool := range pools {
			if pool.Status != PoolAvailable {
				continue
			}
			perc := pool.BalanceCacao.Mul(cosmos.NewUint(100)).Quo(amtCacaoOnPools)
			pool.BalanceCacao = pool.BalanceCacao.Add(cacaoForPools.Mul(perc).Quo(cosmos.NewUint(100)))
			if err = vm.k.SetPool(ctx, pool); err != nil {
				ctx.Logger().Error("fail to set pool on DynamicInflation", "error", err)
			}
		}
	}

	// Distribute the cacao minted into system income (90% Reserve, 10% MayaFund)
	cacaoForSystemIncome := cacaoToMint.Sub(cacaoForPools)
	if !cacaoForSystemIncome.IsZero() {
		mayaAmt := cacaoForSystemIncome.Mul(cosmos.NewUint(uint64(constAccessor.GetInt64Value(constants.MayaFundPerc)))).Quo(cosmos.NewUint(100))
		reserveAmt := cacaoForSystemIncome.Sub(mayaAmt)
		err = vm.k.SendFromModuleToModule(ctx, ModuleName, ReserveName, common.NewCoins(common.NewCoin(common.BaseNative, reserveAmt)))
		if err != nil {
			return err
		}
		err = vm.k.SendFromModuleToModule(ctx, ModuleName, MayaFund, common.NewCoins(common.NewCoin(common.BaseNative, mayaAmt)))
		if err != nil {
			return err
		}
	}

	ctx.EventManager().EmitEvent(
		cosmos.NewEvent("dynamic_inflation",
			cosmos.NewAttribute("cacao to mint", cacaoToMint.String()),
			cosmos.NewAttribute("cacao for pools", cacaoForPools.String()),
			cosmos.NewAttribute("cacao for system income", cacaoForSystemIncome.String())))

	return nil
}

// ---------------------------------------------------------------------------
// Board 574 — oversolvency sweep
// ---------------------------------------------------------------------------
//
// Every OverSolvencyCheckInterval blocks, when the network is not churning
// and no global halt is active, compute per-asset vault surplus and sweep
// a bps-throttled fraction to the OverSolvencyAddress treasury as CACAO.
//
// Surplus is the amount of asset physically held in the AsgardName vault
// that is NOT accounted for by any legitimate on-chain claim (pool depth,
// pending inbound, trade depth, streaming-swap remainder, or queued/
// scheduled outbound). Any residual is by definition owed to nobody, so
// sweeping it does not risk paying user funds.
//
// Execution model (thornode-parity, Itz-locked 2026-09-24): per firing,
// per surplus-asset with bps>0 and gates clear, ENQUEUE a single streaming
// `MsgSwap` (StreamInterval=1, StreamQuantity=1) onto Maya's classic
// SwapQueue via `SetSwapQueueItem` in `createSwapToOverSolvency`. The
// swap's source is the asset, target is CACAO, destination is the
// OverSolvencyAddress bech32, signer is the `ReserveName` module address.
// The queue drain in `manager_swap_queue_current.go` then executes each
// item exactly once against the pool and delivers CACAO to the treasury.
// The sweep itself does no pool mutation and no bank send — those happen
// downstream when the queue picks up the item.
//
// Maya has no AdvSwapQueue (thornode adopted that separately); the
// classic SwapQueue handles streaming semantics end-to-end via
// `MsgSwap.IsStreaming()` and the `StreamingSwap` keeper, so a
// StreamInterval=1/StreamQuantity=1 message resolves to a single
// bounded execution — mirroring thornode's `createSwapToOverSolvency`
// (v3.20.3, `x/thorchain/manager_network_current.go:3277`).
//
// Applying bps to the RECOMPUTED surplus each interval means the surplus
// decays geometrically, not linearly. At the default 50 bps every 3600
// blocks (~6h at 6s blocks) the half-life is ~35 days and 90% of the
// initial surplus is swept in ~115 days.
//
// Retiring-vault subtrahend is dropped (churn gate makes it unreachable).

// assetAmount is a signed asset balance used only inside the sweep's
// solvency math. sdk.Int rather than cosmos.Uint because intermediate
// per-asset totals go negative for under-solvent assets.
type assetAmount struct {
	Asset  common.Asset
	Amount sdk.Int
}

// pruneUnrescheduledOutbounds removes index records whose TxOut item is no longer
// owed (done, BlankTxID-replaced, or no longer the recorded item), and records
// that cannot be decoded. Solvency accounting already ignores such records; this
// keeps the index from growing. It writes state, so it runs from EndBlock only.
func (vm *NetworkMgrVCUR) pruneUnrescheduledOutbounds(ctx cosmos.Context) error {
	records, removed := vm.k.PruneMalformedUnrescheduledOutbounds(ctx)
	if removed > 0 {
		ctx.Logger().Error("removed malformed unrescheduled outbound records", "count", removed)
	}
	txOuts := map[int64]*TxOut{}
	for _, rec := range records {
		_, live, liveErr := unrescheduledOutboundItem(ctx, vm.k, rec, txOuts)
		if liveErr != nil {
			return liveErr
		}
		if !live {
			vm.k.RemoveUnrescheduledOutbound(ctx, rec.Height, rec.Index)
		}
	}
	return nil
}

// processOverSolvency runs the sweep at the configured interval. Called from
// EndBlock between migrateFunds and checkPoolRagnarok.
func (vm *NetworkMgrVCUR) processOverSolvency(ctx cosmos.Context, mgr Manager) error {
	k := mgr.Keeper()

	// Halt gate. Under a global halt, queued/scheduled outbounds do not
	// sign, so the queued-outbound subtrahend is not trustworthy — the
	// stuck-user coin picture (e.g. ZEC 685 at h18500659) would classify
	// as surplus if we swept during the halt.
	if k.RagnarokInProgress(ctx) {
		return nil
	}
	if k.IsGlobalTradingHalted(ctx) {
		return nil
	}
	if haltGlobal, _ := k.GetMimir(ctx, "HaltChainGlobal"); haltGlobal > 0 && haltGlobal < ctx.BlockHeight() {
		return nil
	}

	// Interval gate. 0 disables entirely; mimir-overridable via
	// constants.OverSolvencyCheckInterval.
	interval := k.GetConfigInt64(ctx, constants.OverSolvencyCheckInterval)
	if interval <= 0 {
		return nil
	}
	if !IsPeriodLastBlock(ctx, uint64(interval)) {
		return nil
	}

	// Prune on the same interval (and before the churn skip below) so the
	// work is bounded to one pass per interval, the same pass the solvency
	// check makes.
	if pruneErr := vm.pruneUnrescheduledOutbounds(ctx); pruneErr != nil {
		ctx.Logger().Error("oversolvency: fail to prune unrescheduled outbounds", "error", pruneErr)
	}

	// Churn gate. Retiring vaults invalidate the per-asset balance snapshot
	// used by calculateNetworkSolvency (funds mid-migration). Skip cleanly.
	retiring, err := k.GetAsgardVaultsByStatus(ctx, RetiringVault)
	if err != nil {
		return fmt.Errorf("oversolvency: fail to read retiring vaults: %w", err)
	}
	if len(retiring) > 0 {
		return nil
	}

	// Validate the treasury address ONCE, up front. If it's unset or
	// malformed for the running network's HRP, refuse to enqueue any
	// swap. Under the queue-based (thornode-parity) design a bad address
	// would still be re-checked inside createSwapToOverSolvency before
	// SetSwapQueueItem, but failing here saves the whole solvency-calc
	// pass and keeps the sweep a strict no-op on misconfigured networks.
	if _, addrErr := resolveOverSolvencyAddress(mgr); addrErr != nil {
		ctx.Logger().Info("oversolvency: treasury address unusable on this network — skipping", "error", addrErr)
		return nil
	}

	surpluses, err := vm.calculateNetworkSolvency(ctx, mgr)
	if err != nil {
		return fmt.Errorf("oversolvency: fail to compute solvency: %w", err)
	}

	// Group events by effective bps value so downstream indexers can see
	// which slice of the asset universe is on which throttle setting.
	groups := map[int64][]AssetOverSolvency{}
	bpsOrder := []int64{}

	for _, sa := range surpluses {
		if !sa.Amount.IsPositive() {
			continue
		}
		pool, perr := k.GetPool(ctx, sa.Asset)
		if perr != nil {
			ctx.Logger().Error("oversolvency: fail to read pool", "asset", sa.Asset.String(), "error", perr)
			continue
		}
		if pool.IsEmpty() || !pool.IsAvailable() {
			continue
		}
		if k.IsChainTradingHalted(ctx, pool.Asset.GetChain()) {
			continue
		}
		// Fable-5.1 lens 2 LOW-4: honour per-pool trading halt (e.g.
		// oracle-flagged manipulation) — running the inline swap at an
		// operator-halted pool's price would be the same class of bug
		// IsTradingHalt guards user-submitted swaps against.
		if k.IsPoolTradingHalted(ctx, pool.Asset) {
			continue
		}

		surplus := cosmos.NewUintFromBigInt(sa.Amount.BigInt())
		bps := vm.getOverSolvencyToTreasuryBps(ctx, mgr, sa.Asset)
		swapAmount := common.GetSafeShare(cosmos.NewUint(uint64(bps)), cosmos.NewUint(10_000), surplus)

		// Per-pool depth cap: `OverSolvencyMaxPoolDepthBps` (default 500,
		// i.e. 5% of pool.BalanceAsset per interval per asset) — Bitol
		// review !857 #1 (2026-09-24). Bounds the worst-case slippage even
		// if a very large surplus accumulates. Maya-original; clamped [0,
		// 10000] so mimir cannot escape sane bounds. Applied AFTER the
		// bps share so bps is the primary throttle and depth is the
		// safety ceiling.
		depthCapBps := clampBps(k.GetConfigInt64(ctx, constants.OverSolvencyMaxPoolDepthBps))
		if depthCapBps > 0 {
			depthCap := common.GetSafeShare(cosmos.NewUint(uint64(depthCapBps)), cosmos.NewUint(10_000), pool.BalanceAsset)
			if !depthCap.IsZero() && swapAmount.GT(depthCap) {
				ctx.Logger().Info("oversolvency: swap size capped by MaxPoolDepthBps",
					"asset", sa.Asset.String(), "bps_share", swapAmount.String(), "depth_cap", depthCap.String())
				swapAmount = depthCap
			}
		}

		entry := AssetOverSolvency{
			Asset:                sa.Asset,
			OverSolventAmount:    surplus,
			SwapToTreasuryAmount: cosmos.ZeroUint(),
		}

		if bps > 0 && !swapAmount.IsZero() {
			// Deterministic slip limit: `OverSolvencyToTreasuryMaxSlipBps`
			// (default 2000, i.e. 20%) — Bitol review !857 #1 (2026-09-24).
			// TradeTarget = spotOut × (10000 − MaxSlipBps) / 10000, computed
			// against pre-swap pool state so validators derive the same
			// value at consensus time. Maya-original; clamped [0, 10000].
			slipCapBps := clampBps(k.GetConfigInt64(ctx, constants.OverSolvencyToTreasuryMaxSlipBps))
			spotOut := pool.CacaoDisbursementForAssetAdd(swapAmount)
			tradeTarget := cosmos.ZeroUint()
			if !spotOut.IsZero() && slipCapBps < 10_000 {
				keepBps := cosmos.NewUint(uint64(10_000 - slipCapBps))
				tradeTarget = common.GetSafeShare(keepBps, cosmos.NewUint(10_000), spotOut)
			}
			if swerr := vm.createSwapToOverSolvency(ctx, mgr, sa.Asset, swapAmount, tradeTarget); swerr != nil {
				ctx.Logger().Error("oversolvency: enqueue swap failed", "asset", sa.Asset.String(), "amount", swapAmount.String(), "error", swerr)
			} else {
				entry.SwapToTreasuryAmount = swapAmount
			}
		}

		if _, ok := groups[bps]; !ok {
			bpsOrder = append(bpsOrder, bps)
		}
		groups[bps] = append(groups[bps], entry)
	}

	// Emit events in deterministic bps order (map iteration is not).
	sort.Slice(bpsOrder, func(i, j int) bool { return bpsOrder[i] < bpsOrder[j] })
	for _, bps := range bpsOrder {
		evt := NewEventVaultOverSolvency(groups[bps], bps)
		if err := vm.eventMgr.EmitEvent(ctx, evt); err != nil {
			ctx.Logger().Error("oversolvency: fail to emit event", "bps", bps, "error", err)
		}
	}
	return nil
}

// oversolvencyPerAssetMimirPrefix is the SHORT prefix for per-asset
// OverSolvency-sweep-Bps mimir keys. The full mimir key is
// `<prefix><CHAIN>-<SYMBOL>`. handler_mimir.go rejects keys with
// `len(msg.Key) > 64`, so the prefix must be short enough that every
// pool's asset key stays inside the 64-char budget. The longest
// currently-live per-asset MimirString is 51 chars (ETH.USDC's
// 42-char contract address plus `ETH-USDC-` = 51), giving a total of
// 6+51 = 57 chars under this prefix — comfortably inside the limit.
// zlyzol !857 review (2026-09-26 09:05Z, note_3909550827) caught that
// the previous "OverSolvencyToTreasuryBps-" (25 chars) put ETH.USDC's
// key at 77 chars, so its per-asset sweep bps override could never be
// set. The prefix rename is safe against on-chain state because the
// handler already rejected the long form; no long-key entry can exist.
const oversolvencyPerAssetMimirPrefix = "OSTBps-"

// getOverSolvencyToTreasuryBps returns the effective bps for a given asset.
// Per-asset mimir "OSTBps-<CHAIN>-<SYMBOL>" (see
// oversolvencyPerAssetMimirPrefix) wins over the global constant.
// Clamped to [0, 10000].
func (vm *NetworkMgrVCUR) getOverSolvencyToTreasuryBps(ctx cosmos.Context, mgr Manager, asset common.Asset) int64 {
	key := oversolvencyPerAssetMimirPrefix + asset.MimirString()
	v, err := mgr.Keeper().GetMimir(ctx, key)
	if err == nil && v >= 0 {
		return clampBps(v)
	}
	if err != nil {
		// Distinguish a genuine store-read failure from "no override set".
		// Fall back to the global default as the pre-existing convention,
		// but log so an operator can spot a persistent read issue on a
		// consensus-touching path (nemesis-audit L5).
		ctx.Logger().Debug("getOverSolvencyToTreasuryBps: mimir lookup errored, falling back to global default",
			"key", key, "error", err)
	}
	return clampBps(mgr.Keeper().GetConfigInt64(ctx, constants.OverSolvencyToTreasuryBps))
}

func clampBps(v int64) int64 {
	if v < 0 {
		return 0
	}
	if v > 10_000 {
		return 10_000
	}
	return v
}

// resolveOverSolvencyAddress reads and validates the OverSolvencyAddress
// constant against the running network's HRP. Returns the parsed AccAddress
// on success; error on empty, malformed, or wrong-HRP addresses. Called
// ONCE at the top of processOverSolvency as an early gate, then re-called
// inside createSwapToOverSolvency — the second call defends against the
// constant changing mid-block (unlikely but cheap to guard).
//
// Rejecting a wrong-HRP address here is what stops the sweep from running
// with the mainnet address on a stagenet/testnet/mocknet build (Fable-5.1
// lens 5 HIGH-2). Without this the sweep on non-mainnet would corrupt
// pool state on every interval.
func resolveOverSolvencyAddress(mgr Manager) (cosmos.AccAddress, error) {
	addrStr := mgr.GetConstants().GetStringValue(constants.OverSolvencyAddress)
	if addrStr == "" {
		return nil, fmt.Errorf("OverSolvencyAddress is empty; set via constants or a stringOverride for this network")
	}
	if addrStr != strings.ToLower(addrStr) {
		return nil, fmt.Errorf("OverSolvencyAddress %q must be lowercase bech32", addrStr)
	}
	accAddr, err := cosmos.AccAddressFromBech32(addrStr)
	if err != nil {
		return nil, fmt.Errorf("OverSolvencyAddress %q is not a valid bech32 for this network's HRP: %w", addrStr, err)
	}
	return accAddr, nil
}

// createSwapToOverSolvency builds and enqueues a single-execution
// streaming MsgSwap (StreamInterval=1, StreamQuantity=1) that converts
// the given asset surplus to CACAO and delivers it to the
// OverSolvencyAddress. Signer = ReserveName module account (matches
// thornode's model: label-only, since Maya's SwapQueue drain treats
// pool.BalanceAsset increment as index-only against the vault-held
// surplus and pays CACAO out from AsgardName via the standard native-
// output path).
//
// The sweep itself does not mutate pool state and does not bank-send —
// those happen when the classic SwapQueue picks up the item on the next
// block. `SetSwapQueueItem` failing is non-fatal to the loop (logged,
// other assets still attempt); the caller checks the error and updates
// the event entry accordingly.
//
// Mirrors thornode's createSwapToOverSolvency (v3.20.3
// `x/thorchain/manager_network_current.go:3277`) adapted for Maya:
//   - target = CACAO (`common.BaseNative`) instead of RUNE
//   - queue = classic SwapQueue (`SetSwapQueueItem`) instead of AdvSwapQueue
//   - no AdvSwapQueueEnabled gate (Maya has no AdvSwapQueue)
//   - Signer field is `mgr.Keeper().GetModuleAccAddress(ReserveName)`
//     (Maya has `ReserveName` with the same no-perm shape thornode uses)
//
// TxID is deterministic per (asset, height) so consensus-level
// re-derivation on validator replay produces identical queue keys.
func (vm *NetworkMgrVCUR) createSwapToOverSolvency(ctx cosmos.Context, mgr Manager, asset common.Asset, amount, tradeTarget cosmos.Uint) error {
	if amount.IsZero() {
		return nil
	}

	// Address resolution (fail-fast; caller already did an early gate on
	// this at the top of processOverSolvency, but re-check defends against
	// the constant changing mid-block — unlikely but cheap).
	overSolvencyAddr, err := resolveOverSolvencyAddress(mgr)
	if err != nil {
		return fmt.Errorf("createSwapToOverSolvency: %w", err)
	}

	// Chain-appropriate FromAddress/ToAddress: pick an active-asgard
	// vault that holds this asset and use its chain-specific address.
	// Same shape as thornode's version — keeps the MsgSwap plausible for
	// downstream validation/log inspection even though it never touches
	// the source chain (system-initiated, coin already vault-held).
	l1Asset := asset.GetLayer1Asset()
	chain := l1Asset.GetChain()
	activeVaults, err := mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	if err != nil {
		return fmt.Errorf("createSwapToOverSolvency: fail to read active asgard vaults: %w", err)
	}
	var chainAddr common.Address
	for _, v := range activeVaults {
		if !v.HasAsset(l1Asset) {
			continue
		}
		addr, aerr := v.GetAddress(chain)
		if aerr != nil {
			ctx.Logger().Debug("createSwapToOverSolvency: vault has asset but no chain address", "chain", chain, "vault", v.PubKey, "error", aerr)
			continue
		}
		chainAddr = addr
		break
	}
	if chainAddr.IsEmpty() {
		return fmt.Errorf("createSwapToOverSolvency: no active asgard vault holds asset %s (chain %s)", asset, chain)
	}

	// MaxGas coin for the chain, with a 1-unit fallback so the MsgSwap
	// still validates when GasMgr can't produce a rate (bifrost warmup /
	// cold-start / halted-chain).
	maxGasCoin, _, gerr := mgr.GasMgr().GetGasDetails(ctx, chain)
	if gerr != nil || maxGasCoin.IsEmpty() {
		if gerr != nil {
			ctx.Logger().Debug("createSwapToOverSolvency: GasMgr.GetGasDetails errored, using 1-unit fallback", "chain", chain, "error", gerr)
		}
		maxGasCoin = common.NewCoin(chain.GetGasAsset(), cosmos.OneUint())
	}

	// Deterministic TxID: sha256("OVERSOLVENCY-<asset>-<height>") as hex.
	// Determinism matters because validators independently re-derive this
	// on replay; a random or time-based nonce would fork consensus.
	hashInput := fmt.Sprintf("OVERSOLVENCY-%s-%d", asset.String(), ctx.BlockHeight())
	hash := sha256.Sum256([]byte(hashInput))
	txID, terr := common.NewTxID(hex.EncodeToString(hash[:]))
	if terr != nil {
		return fmt.Errorf("createSwapToOverSolvency: fail to build TxID: %w", terr)
	}

	// Signer = Reserve module account. See docstring.
	signer := mgr.Keeper().GetModuleAccAddress(ReserveName)

	// Build the MsgSwap. StreamInterval=1, StreamQuantity=1 is the
	// thornode-parity single-execution streaming shape — the queue
	// processor treats it as a bounded streaming swap and it exits the
	// queue on its first pick-up.
	memo := fmt.Sprintf("SWAP:%s:%s", common.BaseNative, overSolvencyAddr.String())
	tx := common.Tx{
		ID:          txID,
		Chain:       chain,
		FromAddress: chainAddr,
		ToAddress:   chainAddr,
		Coins:       common.NewCoins(common.NewCoin(asset, amount)),
		Gas:         common.Gas{maxGasCoin},
		Memo:        memo,
	}
	msg := NewMsgSwap(
		tx,
		common.BaseNative, // target = CACAO
		common.Address(overSolvencyAddr.String()),
		tradeTarget,       // slip limit: spotOut × (10000 − OverSolvencyToTreasuryMaxSlipBps) / 10000. 0 = no guard.
		common.NoAddress,  // affiliate address
		cosmos.ZeroUint(), // affiliate bps
		"", "", nil,       // no aggregator
		MarketOrder,
		1, // StreamQuantity — single execution
		1, // StreamInterval — every block
		signer,
	)

	if err := mgr.Keeper().SetSwapQueueItem(ctx, *msg, 0); err != nil {
		return fmt.Errorf("createSwapToOverSolvency: fail to set swap queue item for %s: %w", asset, err)
	}

	ctx.Logger().Info("oversolvency: enqueued swap",
		"tx_id", txID,
		"asset", asset,
		"amount", amount,
		"target", common.BaseNative,
		"destination", overSolvencyAddr,
		"stream_interval", 1,
		"stream_quantity", 1,
		"signer_module", ReserveName,
	)
	return nil
}

// calculateNetworkSolvency returns a per-asset signed surplus, sorted by
// asset string. Positive = over-solvent (surplus in vault); negative =
// under-solvent (vault owes more than it holds; the sweep never touches
// these).
//
// Universe: every non-native, non-synth pool asset seen in the pool store.
// Synths are NOT subtracted separately — they are backed inside
// pool.BalanceAsset already; subtracting synth_supply would double-count.
//
// Subtrahends, all matched to real on-chain claims on the vault:
//   - pool.BalanceAsset               (AMM depth)
//   - pool.PendingInboundAsset        (in-flight LP-add asset)
//   - TradeUnit.Depth                 (trade-account owed depth)
//   - StreamingSwap.Deposit − .In     (unprocessed source remainder)
//   - queued outbounds: TxOut items with empty OutHash across
//     [BH − SigningTransactionPeriod, BH + MaxTxOutOffset + TxOutDelayMax]
//     (back to LackSigning's first unprocessed height if older; forward
//     bounds floored at their constant defaults),
//     plus item.MaxGas gas commit. InactiveVault items skipped (already
//     recovered separately).
//   - unrescheduled outbounds: items LackSigning left unsigned at their
//     height (recorded in the unrescheduled-outbound index) once they are
//     older than the window above.
//
// Retiring vaults are NOT expected here — the caller gates on it — but
// we error defensively if one shows up, because the mid-migration coin
// picture would corrupt the surplus figure.
func (vm *NetworkMgrVCUR) calculateNetworkSolvency(ctx cosmos.Context, mgr Manager) ([]assetAmount, error) {
	k := mgr.Keeper()
	tracked := map[common.Asset]sdk.Int{}

	// Initialise universe from pool store.
	{
		iter := k.GetPoolIterator(ctx)
		for ; iter.Valid(); iter.Next() {
			var pool Pool
			if err := k.Cdc().Unmarshal(iter.Value(), &pool); err != nil {
				continue
			}
			if pool.Asset.IsNative() || pool.Asset.IsSyntheticAsset() {
				continue
			}
			if _, ok := tracked[pool.Asset]; !ok {
				tracked[pool.Asset] = sdk.ZeroInt()
			}
		}
		iter.Close()
	}

	// Step 1: add active-vault holdings.
	{
		iter := k.GetVaultIterator(ctx)
		for ; iter.Valid(); iter.Next() {
			var vault Vault
			if err := k.Cdc().Unmarshal(iter.Value(), &vault); err != nil {
				continue
			}
			if !vault.IsAsgard() {
				continue
			}
			if vault.Status == RetiringVault {
				iter.Close()
				return nil, fmt.Errorf("cannot calculate solvency while a retiring vault is present")
			}
			if vault.Status != ActiveVault {
				continue
			}
			for _, c := range vault.Coins {
				if _, ok := tracked[c.Asset]; !ok {
					continue
				}
				tracked[c.Asset] = tracked[c.Asset].Add(sdk.NewIntFromBigInt(c.Amount.BigInt()))
			}
		}
		iter.Close()
	}

	// Step 2: subtract pool.BalanceAsset + pool.PendingInboundAsset.
	{
		iter := k.GetPoolIterator(ctx)
		for ; iter.Valid(); iter.Next() {
			var pool Pool
			if err := k.Cdc().Unmarshal(iter.Value(), &pool); err != nil {
				continue
			}
			if _, ok := tracked[pool.Asset]; !ok {
				continue
			}
			tracked[pool.Asset] = tracked[pool.Asset].Sub(sdk.NewIntFromBigInt(pool.BalanceAsset.BigInt()))
			tracked[pool.Asset] = tracked[pool.Asset].Sub(sdk.NewIntFromBigInt(pool.PendingInboundAsset.BigInt()))
		}
		iter.Close()
	}

	// Step 3: subtract TradeUnit.Depth per asset. Iterate over a sorted
	// key slice rather than `for range tracked` — the map values are
	// commutative under Sub so the final result would be identical
	// either way, but consensus code (this runs in EndBlock) must not
	// range over a map: even a compiler upgrade could re-seed hmap and
	// change validator-side ordering. The sorted iteration eliminates
	// that class of drift by construction.
	sortedAssets := sortedTrackedAssets(tracked)
	for _, asset := range sortedAssets {
		tu, err := k.GetTradeUnit(ctx, asset.GetTradeAsset())
		if err != nil || tu.Depth.IsZero() {
			continue
		}
		tracked[asset] = tracked[asset].Sub(sdk.NewIntFromBigInt(tu.Depth.BigInt()))
	}

	// Step 4: subtract in-flight swap-queue source coins AND the
	// accumulated target-side output of streaming swaps.
	//
	// Maya's StreamingSwap struct carries only bare Uint amounts (no
	// asset field — see types/type_streaming_swap.pb.go), so to attribute
	// vault-held coins to an asset we iterate the SwapQueue and use each
	// MsgSwap's Tx.Coins (source) and TargetAsset.
	//
	// Two subtrahends per streaming swap (Fable-5.1 lens 1 HIGH-1):
	//   (a) SOURCE side — swp.Deposit − swp.In. What's left of the
	//       incoming coin that hasn't been swapped yet. Vault-held.
	//   (b) TARGET side — swp.Out. Accumulated output of the sub-swaps
	//       that have executed so far. The swapper explicitly does NOT
	//       create outbound TxOutItems for streaming sub-swaps (see
	//       x/mayachain/swap_current.go:155-157) — the single outbound
	//       is created only when swp.IsDone (manager_swap_queue_current.go
	//       :216-245). Mid-stream, swp.Out of target asset physically sits
	//       in the vault, is NOT in pool.BalanceAsset (already debited by
	//       swapOne), NOT in TxOut, NOT in TradeUnit, NOT in
	//       PendingInboundAsset. Without this subtrahend the sweep would
	//       classify it as surplus and drain it — the target pool would go
	//       insolvent when the stream eventually settles and the outbound
	//       is paid out.
	// For regular (non-streaming) queued swaps only (a) applies — the
	// full source is vault-held and no per-sub Out has been produced.
	{
		iter := k.GetSwapQueueIterator(ctx)
		for ; iter.Valid(); iter.Next() {
			var msg MsgSwap
			if err := k.Cdc().Unmarshal(iter.Value(), &msg); err != nil {
				continue
			}
			isStreaming := msg.IsStreaming()

			// (a) Source-side.
			for _, c := range msg.Tx.Coins {
				if _, ok := tracked[c.Asset]; !ok {
					continue
				}
				remaining := c.Amount
				if isStreaming {
					// zlyzol review !857 (2026-09-25): GetStreamingSwap returns a
					// zero-valued record with nil error when the stream has not
					// started (StreamingSwap KV entry absent), which would
					// collapse `remaining` to 0 via SafeSub(0, 0). That
					// mis-classifies the queued source deposit as vault surplus
					// (fully user-owned funds physically sitting in the vault),
					// leaving it eligible for the treasury sweep. Predicate on
					// StreamingSwapExists first — if no stream record yet, none
					// of the deposit has been swapped, so retain the full
					// c.Amount as unfulfilled liability.
					if k.StreamingSwapExists(ctx, msg.Tx.ID) {
						if swp, err := k.GetStreamingSwap(ctx, msg.Tx.ID); err == nil {
							remaining = common.SafeSub(swp.Deposit, swp.In)
						}
					}
				}
				if remaining.IsZero() {
					continue
				}
				tracked[c.Asset] = tracked[c.Asset].Sub(sdk.NewIntFromBigInt(remaining.BigInt()))
			}

			// (b) Target-side — streaming swaps only.
			//
			// zlyzol !857 review 2026-09-27 (note_3911993958): the previous
			// `msg.TargetAsset.IsNative() || IsSyntheticAsset()` guard
			// silently skipped TRADE targets too, because Asset.IsNative()
			// resolves to `GetChain().IsBASEChain()` and Asset.GetChain()
			// returns BASEChain whenever `a.Trade || a.Synth`. That routed
			// streams whose targets were trade assets (e.g. ZEC~ZEC)
			// straight past the subtraction, mis-classifying the layer-1
			// backing as vault surplus — reproduced with 2.79667332 ZEC.
			//
			// Fix: only skip CACAO (IsNativeBase — not in tracked universe)
			// and synth targets (backed inside pool.BalanceAsset). For
			// trade-asset targets, subtract from the LAYER-1 asset's
			// tracked entry (via GetLayer1Asset — trade balances live on
			// layer-1 in the vault, so the streaming output that hasn't
			// left yet is owed against the layer-1 asset).
			if !isStreaming {
				continue
			}
			if msg.TargetAsset.IsNativeBase() || msg.TargetAsset.IsSyntheticAsset() {
				continue
			}
			targetKey := msg.TargetAsset
			if targetKey.IsTradeAsset() {
				targetKey = targetKey.GetLayer1Asset()
			}
			if _, ok := tracked[targetKey]; !ok {
				continue
			}
			swp, err := k.GetStreamingSwap(ctx, msg.Tx.ID)
			if err != nil || swp.Out.IsZero() {
				continue
			}
			tracked[targetKey] = tracked[targetKey].Sub(sdk.NewIntFromBigInt(swp.Out.BigInt()))
		}
		iter.Close()
	}

	// Step 5: subtract unsigned outbounds.
	//
	// Step 5a: the signing window. Items scheduled within the last
	// SigningTransactionPeriod blocks with an empty OutHash are committed but
	// not yet sent. Once OutHash is set the vault was already debited (or the
	// item was rescheduled under a BlankTxID), so it is skipped. Older items
	// have been handled by LackSigning: rescheduled into the window, or left
	// in place and recorded in the unrescheduled-outbound index (Step 5c).
	// The window must match LackSigning's (GetConfigInt64 of the same key) so
	// an item is counted by exactly one of 5a and 5c.
	//
	// If SigningTransactionPeriod was lowered, heights LackSigning has not
	// processed yet can sit older than the window; start from the first
	// unprocessed height instead so they stay counted until it reaches them.
	signingPeriod := k.GetConfigInt64(ctx, constants.SigningTransactionPeriod)
	startHeight := ctx.BlockHeight() - signingPeriod
	if last, found := k.GetLackSigningHeight(ctx); found && last+1 < startHeight {
		startHeight = last + 1
	}
	if startHeight < 1 {
		startHeight = 1
	}
	subtractItem := func(item TxOutItem) {
		if _, ok := tracked[item.Coin.Asset]; ok {
			tracked[item.Coin.Asset] = tracked[item.Coin.Asset].Sub(sdk.NewIntFromBigInt(item.Coin.Amount.BigInt()))
		}
		// MaxGas: the vault spends gas when signing, committed but not yet
		// reflected in vault.Coins.
		for _, g := range item.MaxGas {
			if _, ok := tracked[g.Asset]; ok {
				tracked[g.Asset] = tracked[g.Asset].Sub(sdk.NewIntFromBigInt(g.Amount.BigInt()))
			}
		}
	}
	subtractUnsigned := func(txOut *TxOut) {
		for _, item := range txOut.TxArray {
			if !item.OutHash.IsEmpty() {
				continue // already signed or rescheduled
			}
			// Inactive-vault items are recovered separately; do not double-subtract.
			if !item.VaultPubKey.IsEmpty() {
				vault, verr := k.GetVault(ctx, item.VaultPubKey)
				if verr == nil && vault.Status == InactiveVault {
					continue
				}
			}
			subtractItem(item)
		}
	}
	for height := startHeight; height < ctx.BlockHeight(); height++ {
		txOut, err := k.GetTxOut(ctx, height)
		if err != nil {
			return nil, fmt.Errorf("fail to get txout for height %d: %w", height, err)
		}
		subtractUnsigned(txOut)
	}

	// Step 5b: scheduled outbounds (current block and future). CalcTxOutHeight
	// caps the base offset at MaxTxOutOffset and then searches up to
	// TxOutDelayMax further heights for room, so an item can be scheduled as
	// far as BH + MaxTxOutOffset + TxOutDelayMax. Scan that whole range without
	// stopping at an empty height: heights past MaxTxOutOffset can be sparse.
	// Both bounds are floored at their constant defaults, so lowering either
	// mimir does not drop items already scheduled under the larger value.
	maxOffset := k.GetConfigInt64(ctx, constants.MaxTxOutOffset)
	if def := mgr.GetConstants().GetInt64Value(constants.MaxTxOutOffset); maxOffset < def {
		maxOffset = def
	}
	txOutDelayMax := k.GetConfigInt64(ctx, constants.TxOutDelayMax)
	if def := mgr.GetConstants().GetInt64Value(constants.TxOutDelayMax); txOutDelayMax < def {
		txOutDelayMax = def
	}
	if maxOffset < 0 {
		maxOffset = 0
	}
	if txOutDelayMax < 0 {
		txOutDelayMax = 0
	}
	for i := int64(0); i <= maxOffset+txOutDelayMax; i++ {
		txOut, err := k.GetTxOut(ctx, ctx.BlockHeight()+i)
		if err != nil {
			return nil, fmt.Errorf("fail to get txout for height %d: %w", ctx.BlockHeight()+i, err)
		}
		subtractUnsigned(txOut)
	}

	// Step 5c: unsigned outbounds LackSigning left at their height without
	// rescheduling (destination network mismatch, an unreadable inbound voter,
	// a failed recovery or reschedule, a removed pool). They age out of the
	// window above but are still owed. The record is only a pointer: the TxOut
	// item itself must still be unsigned, so an item completed by any path is
	// not subtracted.
	//
	// Unlike the window scan, these are subtracted whatever the current status
	// of their vault. LackSigning records an item only while its Asgard vault
	// is Active or Retiring, i.e. while the vault's coins are counted. Step 1
	// refuses to run while any Asgard vault is Retiring, and a recorded item is
	// past its signing window, so migrateFunds moves its funds to the active
	// set: they are part of the active balances added in Step 1 even after the
	// recording vault turned Inactive.
	recordTxOuts := map[int64]*TxOut{}
	for _, rec := range k.GetUnrescheduledOutbounds(ctx) {
		// Items still within the signing window were counted by Step 5a.
		if rec.Height >= startHeight {
			continue
		}
		item, live, liveErr := unrescheduledOutboundItem(ctx, k, rec, recordTxOuts)
		if liveErr != nil {
			return nil, liveErr
		}
		if !live {
			continue
		}
		// A removed pool's asset is not tracked; subtractItem skips it.
		subtractItem(item)
	}

	// Collect + return deterministically. Iterate the sorted-key slice
	// rather than `for a, amt := range tracked` so the returned order is
	// stable across compilers and across validators. The subsequent
	// caller-side sort.Slice was previously the only guarantee; making
	// the collect step itself sorted removes the map-range from the
	// consensus code path.
	sortedResultAssets := sortedTrackedAssets(tracked)
	result := make([]assetAmount, 0, len(sortedResultAssets))
	for _, a := range sortedResultAssets {
		result = append(result, assetAmount{Asset: a, Amount: tracked[a]})
	}
	return result, nil
}

// sortedTrackedAssets returns the map's keys sorted by their Asset.String()
// representation. The single `for k := range m` inside is annotated with
// `analyze-ignore(map-iteration)` because the collected keys are then
// sorted before any consensus-affecting operation touches them, matching
// the accepted pattern elsewhere in the repo (see querier.go:1107 et al).
func sortedTrackedAssets(m map[common.Asset]sdk.Int) []common.Asset {
	keys := make([]common.Asset, 0, len(m))
	// analyze-ignore(map-iteration)
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
	return keys
}
