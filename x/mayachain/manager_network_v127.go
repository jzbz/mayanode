package mayachain

import (
	"errors"
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

// NetworkMgrV127 is going to manage the vaults
type NetworkMgrV127 struct {
	k          keeper.Keeper
	txOutStore TxOutStore
	eventMgr   EventManager
}

// newNetworkMgrV127 create a new vault manager
func newNetworkMgrV127(k keeper.Keeper, txOutStore TxOutStore, eventMgr EventManager) *NetworkMgrV127 {
	return &NetworkMgrV127{
		k:          k,
		txOutStore: txOutStore,
		eventMgr:   eventMgr,
	}
}

func (vm *NetworkMgrV127) processGenesisSetup(ctx cosmos.Context) error {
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
func (vm *NetworkMgrV127) EndBlock(ctx cosmos.Context, mgr Manager) error {
	if ctx.BlockHeight() == genesisBlockHeight {
		return vm.processGenesisSetup(ctx)
	}
	controller := NewRouterUpgradeController(mgr)
	controller.Process(ctx)

	if err := vm.POLCycle(ctx, mgr); err != nil {
		ctx.Logger().Error("fail to process POL liquidity", "error", err)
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

	if err := vm.checkPoolRagnarok(ctx, mgr); err != nil {
		ctx.Logger().Error("fail to process pool ragnarok", "error", err)
	}
	return nil
}

func (vm *NetworkMgrV127) migrateFunds(ctx cosmos.Context, mgr Manager) error {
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

					if amt.LTE(dustThreshold) && nth > migrationRounds {
						// No migration should be attempted, but only burn dust if there are no pending outbounds.
						// (That is, truly only dust remaining in the vault for this Coin.)
						if !coin.Amount.Equal(vault.Coins.GetCoin(coin.Asset).Amount) {
							continue
						}
						ctx.Logger().Info("left coin is not enough to pay for gas, thus burn it", "coin", coin, "gas", gasAmount)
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

// paySaverYield - takes a pool asset and total rune collected in yield to the pool, then pays out savers their proportion of yield based on its size (relative to dual side LPs) and the SynthYieldBasisPoints
func (vm *NetworkMgrV127) paySaverYield(ctx cosmos.Context, asset common.Asset, runeAmt cosmos.Uint) error {
	pool, err := vm.k.GetPool(ctx, asset.GetLayer1Asset())
	if err != nil {
		return err
	}

	// if saver's layer 1 pool is empty, skip
	// if the pool is not active, no need to pay synths for yield
	if pool.BalanceAsset.IsZero() || pool.Status != PoolAvailable {
		return nil
	}

	saver, err := vm.k.GetPool(ctx, asset.GetSyntheticAsset())
	if err != nil {
		return err
	}

	if saver.BalanceAsset.IsZero() || saver.LPUnits.IsZero() {
		return nil
	}

	basisPts, err := vm.k.GetMimir(ctx, constants.SynthYieldBasisPoints.String())
	if basisPts < 0 || err != nil {
		constAccessor := constants.GetConstantValues(vm.k.GetVersion())
		basisPts = constAccessor.GetInt64Value(constants.SynthYieldBasisPoints)
		if err != nil {
			ctx.Logger().Error("fail to fetch mimir value", "key", constants.SynthYieldBasisPoints.String(), "error", err)
			return err
		}
	}

	// scale yield to 0 as utilization approaches MaxSynthsForSaversYield
	max, err := vm.k.GetMimir(ctx, constants.MaxSynthsForSaversYield.String())
	if max < 0 || err != nil {
		constAccessor := constants.GetConstantValues(vm.k.GetVersion())
		max = constAccessor.GetInt64Value(constants.MaxSynthsForSaversYield)
		if err != nil {
			ctx.Logger().Error("fail to fetch mimir value", "key", constants.SynthYieldBasisPoints.String(), "error", err)
			return err
		}
	}

	if max > 0 {
		maxSaversForSynthYield := cosmos.NewUint(uint64(max))
		synthSupply := vm.k.GetTotalSupply(ctx, pool.Asset.GetSyntheticAsset())
		pool.CalcUnits(vm.k.GetVersion(), synthSupply)
		synthPerPoolDepth := common.GetUncappedShare(pool.SynthUnits, pool.GetPoolUnits(), cosmos.NewUint(10_000))
		lostYield := common.GetUncappedShare(synthPerPoolDepth, maxSaversForSynthYield, cosmos.NewUint(uint64(basisPts)))
		basisPts = common.SafeSub(cosmos.NewUint(uint64(basisPts)), lostYield).BigInt().Int64()
	}

	if basisPts <= 0 {
		return nil
	}

	assetAmt := pool.RuneValueInAsset(runeAmt)
	// get the portion of the assetAmt based on the pool depth (asset * 2) and
	// the saver asset balance
	earnings := common.GetSafeShare(saver.BalanceAsset, pool.BalanceAsset.MulUint64(2), assetAmt)
	earnings = common.GetSafeShare(cosmos.NewUint(uint64(basisPts)), cosmos.NewUint(10_000), earnings)
	if earnings.IsZero() {
		return nil
	}

	// Mint the corresponding amount of synths
	coin := common.NewCoin(saver.Asset.GetSyntheticAsset(), earnings)
	if err = vm.k.MintToModule(ctx, ModuleName, coin); err != nil {
		ctx.Logger().Error("fail to mint synth rewards", "error", err)
		return err
	}

	// send synths to asgard module
	if err = vm.k.SendFromModuleToModule(ctx, ModuleName, AsgardName, common.NewCoins(coin)); err != nil {
		ctx.Logger().Error("fail to move module synths", "error", err)
		return err
	}

	// update synthetic saver state with new synths
	saver.BalanceAsset = saver.BalanceAsset.Add(earnings)
	if err = vm.k.SetPool(ctx, saver); err != nil {
		ctx.Logger().Error("fail to save saver", "saver", saver.Asset, "error", err)
		return err
	}

	// emit event
	modAddress, err := vm.k.GetModuleAddress(ModuleName)
	if err != nil {
		return err
	}
	asgardAddress, err := vm.k.GetModuleAddress(AsgardName)
	if err != nil {
		return err
	}
	tx := common.NewTx(common.BlankTxID, modAddress, asgardAddress, common.NewCoins(coin), nil, "SAVERS-YIELD")
	donateEvt := NewEventDonate(saver.Asset, tx)
	if err := vm.eventMgr.EmitEvent(ctx, donateEvt); err != nil {
		return cosmos.Wrapf(errFailSaveEvent, "fail to save donate events: %w", err)
	}
	return nil
}

func (vm *NetworkMgrV127) POLCycle(ctx cosmos.Context, mgr Manager) error {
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
func (vm *NetworkMgrV127) autoBuyerSwapCacaoToMaya(ctx cosmos.Context, mgr Manager) error {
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
func (mv *NetworkMgrV127) fetchPOLPools(ctx cosmos.Context, mgr Manager) Pools {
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

func (vm *NetworkMgrV127) addPOLLiquidity(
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

func (vm *NetworkMgrV127) removePOLLiquidity(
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
func (vm *NetworkMgrV127) TriggerKeygen(ctx cosmos.Context, nas NodeAccounts) error {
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
func (vm *NetworkMgrV127) RotateVault(ctx cosmos.Context, vault Vault) error {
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

func (vm *NetworkMgrV127) cleanupAsgardIndex(ctx cosmos.Context) error {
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
func (vm *NetworkMgrV127) RecallChainFunds(_ cosmos.Context, _ common.Chain, _ Manager, _ common.PubKeys) error {
	return fmt.Errorf("dev error: RecallChainFunds is obsolete")
}

// withdrawLPs will process a batch of LP per iteration, the batch size is defined by constants.RagnarokProcessNumOfLPPerIteration
// once the all LP get processed, none-gas pool will be removed , gas pool will be set to Suspended
func (vm *NetworkMgrV127) withdrawLPs(ctx cosmos.Context, pool Pool, na NodeAccount, mgr Manager) (done bool) {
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
func (vm *NetworkMgrV127) unbondLPForRagnarok(ctx cosmos.Context, pool Pool, lp *LiquidityProvider) {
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
func (vm *NetworkMgrV127) unbondLPBondProvidersForRagnarok(ctx cosmos.Context, lp LiquidityProvider, nodeAddrs []cosmos.AccAddress) {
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
func (vm *NetworkMgrV127) withdrawLiquidity(ctx cosmos.Context, pool Pool, na NodeAccount, mgr Manager) error {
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
func (vm *NetworkMgrV127) UpdateNetwork(ctx cosmos.Context, constAccessor constants.ConstantValues, gasManager GasManager, eventMgr EventManager) error {
	network, err := vm.k.GetNetwork(ctx)
	if err != nil {
		return fmt.Errorf("fail to get existing network data: %w", err)
	}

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

	// only take 80% of the total liquidity fees. 10% goes to maya fund, 5% to cacao pool (if enabled),
	// 4% to reserve and 1% to maya auto buyer
	tenPercentLiquidityFees := common.GetSafeShare(cosmos.NewUint(1000), cosmos.NewUint(10_000), totalLiquidityFees)
	rewardsLiquidityFees := totalLiquidityFees.Sub(tenPercentLiquidityFees.MulUint64(2))

	bondReward, bondShare := vm.calcBlockRewards(ctx, totalProvidedLiquidity, totalBonded, rewardsLiquidityFees)
	network.NodeIncomeSplit = int64(bondShare.Uint64())
	network.LPIncomeSplit = int64(10_000) - network.NodeIncomeSplit

	evtPools, err := vm.deductPoolRewardDeficit(ctx, pools, totalLiquidityFees, bondReward.Add(tenPercentLiquidityFees.MulUint64(2)))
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
		autoBuyerLiquidityFees := common.GetSafeShare(cosmos.NewUint(uint64(mayaAutoBuyerPerc*100)), cosmos.NewUint(10_000), totalLiquidityFees)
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

	rewardEvt := NewEventRewards(bondReward, evtPools, cacaoPoolRewards, mayaFundRewards, mayaAutoBuyerRewards)
	if err = eventMgr.EmitEvent(ctx, rewardEvt); err != nil {
		return fmt.Errorf("fail to emit reward event: %w", err)
	}

	return vm.k.SetNetwork(ctx, network)
}

func (vm *NetworkMgrV127) getTotalProvidedLiquidityRune(ctx cosmos.Context) (Pools, cosmos.Uint, error) {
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

func (vm *NetworkMgrV127) getTotalActiveBond(ctx cosmos.Context) (cosmos.Uint, error) {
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
func (vm *NetworkMgrV127) calcPoolDeficit(lpDeficit, totalFees, poolFees cosmos.Uint) cosmos.Uint {
	return common.GetSafeShare(poolFees, totalFees, lpDeficit)
}

// Calculate the block rewards that bonders and liquidity providers should receive
func (vm *NetworkMgrV127) calcBlockRewards(ctx cosmos.Context, totalProvidedLiquidity, totalBonded, totalLiquidityFees cosmos.Uint) (cosmos.Uint, cosmos.Uint) {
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
func (vm *NetworkMgrV127) deductPoolRewardDeficit(ctx cosmos.Context, pools Pools, totalLiquidityFees, lpDeficit cosmos.Uint) ([]PoolAmt, error) {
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
		if err := vm.paySaverYield(ctx, pool.Asset, common.SafeSub(poolFees, poolDeficit)); err != nil {
			ctx.Logger().Error("fail to pay saver yield", "error", err)
		}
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
func (vm *NetworkMgrV127) checkPoolRagnarok(ctx cosmos.Context, mgr Manager) error {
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
func (vm *NetworkMgrV127) canRagnarokGasPool(ctx cosmos.Context, c common.Chain, allPools Pools) bool {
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

func (vm *NetworkMgrV127) redeemSynthAssetToReserve(ctx cosmos.Context, p Pool) error {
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
func (vm *NetworkMgrV127) poolHasBondedLiquidity(ctx cosmos.Context, asset common.Asset) (bool, error) {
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

func (vm *NetworkMgrV127) ragnarokPool(ctx cosmos.Context, mgr Manager, p Pool) error {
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
func (vm *NetworkMgrV127) DistributeMayaFund(ctx cosmos.Context, mgr Manager) {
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

		// If the address is a module account, redirect to MayaAutoBuyer (skip MayaFund itself)
		if IsModuleAccAddress(mgr.Keeper(), accAddress) {
			// Skip MayaFund to avoid sending from MayaFund to itself
			if accAddress.Equals(mgr.Keeper().GetModuleAccAddress(MayaFund)) {
				return false
			}
			if err := mgr.Keeper().SendFromModuleToModule(ctx, MayaFund, MayaAutoBuyerName, mayaCoins); err != nil {
				ctx.Logger().Error("fail to send CACAO from MayaFund to MayaAutoBuyer", "module_address", address.String(),
					"amount", mayaAmt.String(), "error", err)
			} else {
				ctx.Logger().Info("MayaFund distribution redirected to MayaAutoBuyer", "module_address", address.String(),
					"cacao_amount", mayaAmt.String(), "maya_balance", part.String())
			}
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

// DynamicInflation mints some percentage of the inflation and distributes it to the pools and system income
// in case a threshold is not reached.
func (vm *NetworkMgrV127) DynamicInflation(ctx cosmos.Context, mgr Manager, constAccessor constants.ConstantValues) error {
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

// getCacaoOnPools returns the total amount of CACAO in pools with the given status
func (vm *NetworkMgrV127) getCacaoOnPools(ctx cosmos.Context, poolStatus PoolStatus) (cosmos.Uint, error) {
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
func (vm *NetworkMgrV127) distributeDynamicInflation(ctx cosmos.Context, constAccessor constants.ConstantValues, cacaoToMint cosmos.Uint) error {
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
