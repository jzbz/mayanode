package mayachain

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/armon/go-metrics"
	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/telemetry"
	"github.com/hashicorp/go-multierror"
	tmtypes "github.com/tendermint/tendermint/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// txOutSourcePubKey resolves the vault pubkey that produced a scheduled
// outbound's on-chain source address, selecting the key that matches the
// chain's signing algorithm: secp256k1 chains derive from VaultPubKey, Ed25519
// chains (e.g. ADA) from VaultPubKeyEddsa. Deriving an Ed25519-chain address
// from the secp256k1 VaultPubKey yields an empty address, which breaks
// from-address reconciliation (e.g. migrate/ragnarok/yggdrasil matching).
// Mirrors thornode's txOutSourcePubKey.
func txOutSourcePubKey(item TxOutItem) (common.PubKey, error) {
	switch item.Chain.GetSigningAlgo() {
	case common.SigningAlgoSecp256k1:
		if item.VaultPubKey.IsEmpty() {
			return common.EmptyPubKey, fmt.Errorf("vault pubkey is empty")
		}
		return item.VaultPubKey, nil
	case common.SigningAlgoEd25519:
		if item.VaultPubKeyEddsa.IsEmpty() {
			return common.EmptyPubKey, fmt.Errorf("vault pubkey eddsa is empty")
		}
		return item.VaultPubKeyEddsa, nil
	default:
		return common.EmptyPubKey, fmt.Errorf("unknown signing algorithm: %s", item.Chain.GetSigningAlgo())
	}
}

func refundTx(ctx cosmos.Context, tx ObservedTx, mgr Manager, refundCode uint32, refundReason, sourceModuleName string) error {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.127.0")): // feat/zec-shielded-out // zoly/tc/GasRate-in-gas_rate_units
		return refundTxV127(ctx, tx, mgr, refundCode, refundReason, sourceModuleName)
	case version.GTE(semver.MustParse("1.124.0")): // zec-shielded
		return refundTxV124(ctx, tx, mgr, refundCode, refundReason, sourceModuleName)
	case version.GTE(semver.MustParse("1.123.0")):
		return refundTxV123(ctx, tx, mgr, refundCode, refundReason, sourceModuleName)
	case version.GTE(semver.MustParse("1.112.0")):
		return refundTxV112(ctx, tx, mgr, refundCode, refundReason, sourceModuleName)
	case version.GTE(semver.MustParse("1.110.0")):
		return refundTxV110(ctx, tx, mgr, refundCode, refundReason, sourceModuleName)
	case version.GTE(semver.MustParse("1.104.0")):
		return refundTxV104(ctx, tx, mgr, refundCode, refundReason, sourceModuleName)
	case version.GTE(semver.MustParse("0.47.0")):
		return refundTxV47(ctx, tx, mgr, refundCode, refundReason, sourceModuleName)
	default:
		return errBadVersion
	}
}

func refundTxV127(ctx cosmos.Context, tx ObservedTx, mgr Manager, refundCode uint32, refundReason, nativeRuneModuleName string) error {
	// If THORNode recognize one of the coins, and therefore able to refund
	// withholding fees, refund all coins.

	refundCoins := make(common.Coins, 0)
	for _, coin := range tx.Tx.Coins {
		// Do not emit Trade Asset refund event or attempt refund txout,
		// as Trade Asset withdrawals take place in the internal handlers
		// (state changes and event emission only if the internal handler succeeds)
		// and not in the deposit handler.
		if coin.Asset.IsTradeAsset() {
			continue
		}

		if coin.Asset.IsBase() && coin.Asset.GetChain().Equals(common.ETHChain) {
			continue
		}
		pool, err := mgr.Keeper().GetPool(ctx, coin.Asset.GetLayer1Asset())
		if err != nil {
			return fmt.Errorf("fail to get pool: %w", err)
		}

		// Only attempt an outbound if a fee can be taken from the coin.
		if coin.Asset.IsBase() || !pool.BalanceCacao.IsZero() {
			toAddr := tx.Tx.FromAddress
			memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), tx.Tx.Memo)
			if err == nil && memo.IsType(TxSwap) && !memo.GetRefundAddress().IsEmpty() && !coin.Asset.GetChain().IsBASEChain() {
				// If the memo specifies a refund address, send the refund to that address. If
				// refund memo can't be parsed or is invalid for the refund chain, it will
				// default back to the sender address
				if memo.GetRefundAddress().IsChain(coin.Asset.GetChain(), mgr.GetVersion()) {
					toAddr = memo.GetRefundAddress()
				}
			}
			if coin.Asset.GetChain().Equals(common.ZECChain) {
				// From 1.135.5, while ZEC Sapling outputs are disabled, a refund
				// is paid on a transparent receiver only. A refund address
				// without one falls back to the sender, as an invalid refund
				// address does. When the sender has none either (a shielded
				// source), the coins are swapped to CACAO for the treasury
				// (the recovery the slasher uses for unpayable outbounds), and
				// the refund event records it, so the claim stays tracked.
				if zecSaplingOutputsDisabled(ctx, mgr.Keeper(), mgr.GetVersion()) {
					if _, ok := toAddr.ZcashTransparentReceiver(mgr.GetVersion()); !ok || toAddr.IsShieldedSourceMarkerAddress() {
						from := tx.Tx.FromAddress
						if _, fromOK := from.ZcashTransparentReceiver(mgr.GetVersion()); fromOK && !from.IsShieldedSourceMarkerAddress() {
							toAddr = from
						} else {
							treasuryErr := sendUnrefundableZECToTreasury(ctx, mgr, tx, coin)
							if treasuryErr != nil {
								ctx.Logger().Error("fail to send unrefundable ZEC to treasury", "error", treasuryErr)
								refundReason = fmt.Sprintf("%s; fail to refund (%s): no transparent refund address; fail to send to treasury: %s", refundReason, coin, treasuryErr)
							} else {
								refundReason = fmt.Sprintf("%s; fail to refund (%s): no transparent refund address; sent to treasury", refundReason, coin)
							}
							continue
						}
					}
				}
				if toAddr.IsShieldedSourceMarkerAddress() {
					ctx.Logger().Error("can't refund ZEC from shielded source without a refund address")
					return errors.New("can't refund ZEC from shielded source without a refund address")
				}
				ctx.Logger().Info("refund ZEC", "refund_address", toAddr)
			}

			var vault Vault
			if !tx.ObservedPubKey.IsEmpty() {
				vault, err = mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
				if err != nil {
					return fmt.Errorf("fail to get vault: %w", err)
				}
			}

			toi := TxOutItem{
				Chain:                 coin.Asset.GetChain(),
				ToAddress:             toAddr,
				VaultPubKey:           vault.PubKey,
				VaultPubKeyEddsa:      vault.PubKeyEddsa,
				Coin:                  coin,
				Memo:                  NewRefundMemo(tx.Tx.ID).String(),
				MaxGas:                []common.Coin{},
				GasRate:               0,
				InHash:                tx.Tx.ID,
				OutHash:               "",
				ModuleName:            nativeRuneModuleName,
				Aggregator:            "",
				AggregatorTargetAsset: "",
				AggregatorTargetLimit: &cosmos.Uint{},
			}

			success, err := mgr.TxOutStore().TryAddTxOutItem(ctx, mgr, toi, cosmos.ZeroUint())
			if err != nil {
				ctx.Logger().Error("fail to prepare outbound tx", "error", err)
				// concatenate the refund failure to refundReason
				refundReason = fmt.Sprintf("%s; fail to refund (%s): %s", refundReason, toi.Coin.String(), err)

				unrefundableCoinCleanup(ctx, mgr, toi, "failed_refund")
			}
			if success {
				refundCoins = append(refundCoins, toi.Coin)
			}
		}
		// Zombie coins are just dropped.
	}

	// For refund events, emit the event after the txout attempt in order to include the 'fail to refund' reason if unsuccessful.
	eventRefund := NewEventRefund(refundCode, refundReason, tx.Tx, common.NewFee(common.Coins{}, cosmos.ZeroUint()))
	if len(refundCoins) > 0 {
		// create a new TX based on the coins thorchain refund , some of the coins thorchain doesn't refund
		// coin thorchain doesn't have pool with , likely airdrop
		newTx := common.NewTx(tx.Tx.ID, tx.Tx.FromAddress, tx.Tx.ToAddress, tx.Tx.Coins, tx.Tx.Gas, tx.Tx.Memo)
		eventRefund = NewEventRefund(refundCode, refundReason, newTx, common.Fee{}) // fee param not used in downstream event
	}
	if err := mgr.EventMgr().EmitEvent(ctx, eventRefund); err != nil {
		return fmt.Errorf("fail to emit refund event: %w", err)
	}

	return nil
}

// lockNetworkHaltMimir admin-locks a halt the network set itself (theft
// slash, vault clamp). From 1.135 nodes vote on operational keys; the lock
// keeps such a halt liftable only by admin, as before.
func lockNetworkHaltMimir(ctx cosmos.Context, mgr Manager, key string) {
	if mgr.GetVersion().GTE(semver.MustParse("1.135.0")) {
		mgr.Keeper().SetAdminMimirLock(ctx, key)
	}
}

// haltChainForFailedSubsidy sets the Halt<Chain>Chain mimir (same key the slasher
// uses on PauseOnSlashThreshold) for the asset's chain when a theft-slash pool
// subsidy could not be applied and the pool itself cannot be (or is not enough to
// be) frozen. An already-set halt is left untouched.
func haltChainForFailedSubsidy(ctx cosmos.Context, mgr Manager, asset common.Asset) {
	key := fmt.Sprintf("Halt%sChain", asset.GetChain())
	if cur, err := mgr.Keeper().GetMimir(ctx, key); err == nil && cur > 0 {
		return
	}
	mgr.Keeper().SetMimir(ctx, key, ctx.BlockHeight())
	lockNetworkHaltMimir(ctx, mgr, key)
	mimirEvent := NewEventSetMimir(strings.ToUpper(key), strconv.FormatInt(ctx.BlockHeight(), 10))
	if err := mgr.EventMgr().EmitEvent(ctx, mimirEvent); err != nil {
		ctx.Logger().Error("fail to emit set_mimir event", "error", err)
	}
}

func subsidizePoolsWithSlashBond(ctx cosmos.Context, coins common.Coins, vault Vault, totalBaseStolen, slashedAmount cosmos.Uint, mgr Manager) error {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.133.0")): // cap by pool/vault, send-before-credit, guard checks executed sum, per-pool atomic write (failure freezes the pool, never fails the slash)
		return subsidizePoolWithSlashBondV133(ctx, coins, vault, totalBaseStolen, slashedAmount, mgr)
	case version.GTE(semver.MustParse("1.92.0")):
		return subsidizePoolWithSlashBondV92(ctx, coins, vault, totalBaseStolen, slashedAmount, mgr)
	default:
		return errBadVersion
	}
}

func subsidizePoolWithSlashBondV133(ctx cosmos.Context, coins common.Coins, vault Vault, totalBaseStolen cosmos.Uint, slashedAmount cosmos.Uint, mgr Manager) error {
	// Nothing in poolLossCoins means every loss of this slash is reconciled
	// elsewhere (gas-only failure once addGasFees ran, or a failed-outbound
	// placeholder): the penalty has been taken, the pools need no debit and
	// there is nothing to subsidise or recoup.
	if coins.IsEmpty() {
		ctx.Logger().Info("no pool loss to reconcile for slash", "vault", vault.PubKey.String(), "type", vault.Type, "slashed", slashedAmount.String())
		return nil
	}
	// A zero slash with nothing of value stolen (e.g. the gas-only slash of a
	// failed outbound, whose gas the GasManager already accounts for) has
	// nothing to reconcile. But a zero slash does NOT imply gas-only: it also
	// happens when real assets left the vault and no LP bond could be
	// recovered (zero-bond node, LP-slash failures). In that case the pools
	// must still stop claiming assets the vault no longer holds, so fall
	// through with compensation disabled — every affected pool takes the
	// uncompensated path below (asset debited, CACAO uncredited, suspended).
	// (A zero totalBaseStolen with a non-zero slash — e.g. a zero-CACAO pool —
	// is likewise NOT skipped: the stolen asset still left the vault and must
	// be debited below even though it has no CACAO value to subsidise.)
	bondRecovered := !slashedAmount.IsZero()
	if !bondRecovered {
		if totalBaseStolen.IsZero() {
			ctx.Logger().Info("no bond slashed and nothing of value stolen, no pool subsidy", "vault", vault.PubKey.String(), "type", vault.Type)
			return nil
		}
		ctx.Logger().Error("no bond recovered for theft slash; reconciling pools uncompensated", "vault", vault.PubKey.String(), "type", vault.Type, "stolen", totalBaseStolen.String())
	}

	polAddress, err := mgr.Keeper().GetModuleAddress(ReserveName)
	if err != nil {
		return err
	}

	// Calc the liquidity POL has on liquidity pools. Since these are the pools
	// we slashed the liquidity to the nodes
	polLiquidity, err := mgr.Keeper().CalcTotalBondableLiquidity(ctx, polAddress)
	if err != nil {
		return err
	}

	if polLiquidity.LT(totalBaseStolen) {
		ctx.Logger().Error("vault has more stolen assets than POL", "vault", vault.PubKey.String(), "type", vault.Type, "stolen", totalBaseStolen, "pol", polLiquidity)
		totalBaseStolen = polLiquidity
	}

	type fund struct {
		asset         common.Asset
		stolenAsset   cosmos.Uint
		subsidiseRune cosmos.Uint
		depthOK       bool
		paid          cosmos.Uint // CACAO actually sent Reserve->Asgard for this pool
		suspended     bool        // pool was left uncompensated and frozen in this call
	}
	subsidizeMaxPoolDepthBps := mgr.Keeper().GetConfigInt64(ctx, constants.SubsidizeMaxPoolDepthBasisPoints)
	if subsidizeMaxPoolDepthBps < 0 {
		subsidizeMaxPoolDepthBps = 0
	}
	subsidize := make([]fund, 0)
	for _, coin := range coins {
		if coin.IsEmpty() {
			continue
		}
		if coin.Asset.IsBase() {
			continue
		}
		f := fund{
			asset:         coin.Asset,
			stolenAsset:   cosmos.ZeroUint(),
			subsidiseRune: cosmos.ZeroUint(),
			paid:          cosmos.ZeroUint(),
		}

		var pool Pool
		pool, err = mgr.Keeper().GetPool(ctx, coin.Asset)
		if err != nil {
			// The pool cannot even be read, so it cannot be reconciled or suspended.
			// The slash must still commit (the funds are gone from the vault), so
			// halt the pool's chain to stop activity against its unreconciled
			// ledger and leave the repair to a store migration.
			ctx.Logger().Error("fail to get pool for subsidy, halting chain", "asset", coin.Asset, "error", err)
			haltChainForFailedSubsidy(ctx, mgr, coin.Asset)
			continue
		}
		// Cap the stolen amount by what the vault and the pool actually held, mirroring
		// SlashVaultToLP. Without this cap a near-empty pool (BalanceAsset ~ 0) can be
		// credited an unbounded amount of CACAO by pool.AssetValueInRune(coin.Amount).
		stolenAsset := coin.Amount
		vaultAmount := vault.GetCoin(coin.Asset).Amount
		if stolenAsset.GT(vaultAmount) {
			stolenAsset = vaultAmount
		}
		if stolenAsset.GT(pool.BalanceAsset) {
			stolenAsset = pool.BalanceAsset
		}
		if stolenAsset.IsZero() {
			ctx.Logger().Info("stolen asset capped to zero, nothing to subsidize", "pool", pool.Asset, "asset amount", coin.Amount.String(), "pool asset", pool.BalanceAsset.String(), "vault asset", vaultAmount.String())
			continue
		}
		f.stolenAsset = f.stolenAsset.Add(stolenAsset)
		runeValue := pool.AssetValueInRune(stolenAsset)
		if runeValue.IsZero() {
			// Zero value means either a zero-CACAO pool (uncompensatable) or dust
			// rounding. Still append: the asset debit below must happen either way
			// (otherwise the pool overstates reserves the vault no longer backs),
			// and the execution loop suspends the uncompensatable case.
			ctx.Logger().Info("rune value of stolen asset is 0", "pool", pool.Asset, "asset amount", stolenAsset.String())
		}
		f.subsidiseRune = f.subsidiseRune.Add(runeValue)
		// A theft above SubsidizeMaxPoolDepthBasisPoints of the pool's CACAO depth
		// is not auto-compensated: an event that large warrants freezing the pool
		// for review rather than paying out of the Reserve automatically.
		f.depthOK = !f.subsidiseRune.MulUint64(10_000).GT(pool.BalanceCacao.MulUint64(uint64(subsidizeMaxPoolDepthBps)))
		if !f.depthOK {
			ctx.Logger().Error("theft-slash subsidy exceeds pool depth threshold, pool will be suspended uncompensated", "pool", pool.Asset, "subsidy", f.subsidiseRune.String(), "pool cacao depth", pool.BalanceCacao.String(), "threshold bps", subsidizeMaxPoolDepthBps)
		}
		subsidize = append(subsidize, f)
	}

	// Reserve capacity is checked against the exact amount that will be transferred
	// and credited: the sum of the capped per-pool subsidies that passed the depth
	// check (depth-exceeded pools are suspended uncompensated, so their subsidy is
	// never paid). This keeps the guard and the execution in agreement.
	totalSubsidy := cosmos.ZeroUint()
	for _, f := range subsidize {
		if f.depthOK && bondRecovered {
			totalSubsidy = totalSubsidy.Add(f.subsidiseRune)
		}
	}
	reserveBalance := mgr.Keeper().GetRuneBalanceOfModule(ctx, ReserveName)
	subsidizeReserveMultiplierInt := mgr.Keeper().GetConfigInt64(ctx, constants.SubsidizeReserveMultiplier)
	if subsidizeReserveMultiplierInt < 1 {
		// A multiplier of 0 (or negative) would degenerate the guard to
		// reserve > 0, making the send below failable on ordinary insolvency.
		subsidizeReserveMultiplierInt = 1
	}
	subsidizeReserveMultiplier := uint64(subsidizeReserveMultiplierInt)
	reserveCanSubsidize := reserveBalance.GT(totalSubsidy.MulUint64(subsidizeReserveMultiplier))
	if !reserveCanSubsidize {
		ctx.Logger().Error("reserve too low to subsidize pools, debiting stolen asset and suspending affected pools", "reserve", reserveBalance.String(), "subsidy", totalSubsidy.String())
	}
	var pool Pool
	for i := range subsidize {
		f := subsidize[i]
		pool, err = mgr.Keeper().GetPool(ctx, f.asset)
		if err != nil || pool.IsEmpty() {
			// This pool was read successfully in the planning loop above, so this means
			// the store is inconsistent. The slash still commits (the funds are gone from
			// the vault either way); the pool cannot even be read to be suspended, so
			// halt its chain instead and leave the repair to a store migration.
			ctx.Logger().Error("fail to get pool during subsidy, halting chain", "asset", f.asset, "error", err)
			haltChainForFailedSubsidy(ctx, mgr, f.asset)
			subsidize[i].suspended = true // unreconciled: exclude from the POL recoup below
			continue
		}

		// The vault no longer holds the stolen asset, so the pool's asset side is
		// always debited — that is the true state regardless of whether the CACAO
		// subsidy can be funded. The CACAO side is only credited once the CACAO has
		// actually moved Reserve -> Asgard: the pool ledger must never be credited
		// with CACAO that the Asgard module does not hold.
		subsidised := cosmos.ZeroUint()
		suspend := false

		// The send and the pool write happen in a small cache so that a failed pool
		// write also unwinds the send: Asgard must never be left holding CACAO no
		// pool ledger accounts for. The slash itself is never failed from here —
		// the vault ledger must record that the funds are gone.
		cacheCtx, commit := ctx.CacheContext()
		switch {
		case f.subsidiseRune.IsZero():
			// A pool with no CACAO side cannot be compensated at all, so the asset
			// debit below is uncompensated and it must not keep trading. A dust-valued
			// debit on a healthy pool needs no suspension.
			if pool.BalanceCacao.IsZero() {
				suspend = true
			}
		case !bondRecovered:
			// No slashed CACAO exists to fund a subsidy: keep the truthful asset
			// debit below and suspend the pool until a store migration (or manual
			// action) compensates it.
			suspend = true
		case !f.depthOK:
			// The theft exceeds the pool-depth threshold: suspend uncompensated for
			// review rather than auto-paying a drain-sized subsidy from the Reserve.
			suspend = true
		case !reserveCanSubsidize:
			// The Reserve cannot fund the compensation: keep the truthful debit below
			// and suspend the pool until a store migration compensates it.
			suspend = true
		default:
			runeToAsgard := common.NewCoin(common.BaseAsset(), f.subsidiseRune)
			// The Reserve guard already confirmed capacity for the full subsidy, so a
			// failure here means the bank ledger and the module balances disagree.
			// Keep the truthful-but-uncompensated accounting (asset debited, nothing
			// credited) and suspend the pool until a store migration compensates it.
			if err = mgr.Keeper().SendFromModuleToModule(cacheCtx, ReserveName, AsgardName, common.NewCoins(runeToAsgard)); err != nil {
				ctx.Logger().Error("fail to send subsidy from reserve to asgard, suspending pool", "asset", pool.Asset, "amount", runeToAsgard.Amount.String(), "error", err)
				suspend = true
			} else {
				subsidised = f.subsidiseRune
			}
		}

		pool.BalanceCacao = pool.BalanceCacao.Add(subsidised)
		pool.BalanceAsset = common.SafeSub(pool.BalanceAsset, f.stolenAsset)
		if suspend {
			pool.Status = PoolSuspended
			pool.StatusSince = ctx.BlockHeight()
		}

		if err = mgr.Keeper().SetPool(cacheCtx, pool); err != nil {
			// The pool cannot be written at all (not even to suspend it), so fall
			// back to halting its chain; discarding the cache unwinds any send.
			ctx.Logger().Error("fail to save pool during subsidy, halting chain", "asset", pool.Asset, "error", err)
			haltChainForFailedSubsidy(ctx, mgr, f.asset)
			subsidize[i].suspended = true // unreconciled: exclude from the POL recoup below
			continue
		}
		commit()
		ctx.EventManager().EmitEvents(cacheCtx.EventManager().Events())
		// Record what actually happened for the POL recoup below: the amount the
		// Reserve really paid, and whether this pool was frozen uncompensated.
		subsidize[i].paid = subsidised
		subsidize[i].suspended = suspend

		if suspend {
			// A gas pool's price feeds gas and fee computation on its chain
			// regardless of pool status, so suspension is not containment enough
			// there: halt the whole chain as well.
			if pool.Asset.IsGasAsset() {
				haltChainForFailedSubsidy(ctx, mgr, pool.Asset)
			}
			poolEvent := NewEventPool(pool.Asset, PoolSuspended)
			if err = mgr.EventMgr().EmitEvent(ctx, poolEvent); err != nil {
				ctx.Logger().Error("fail to emit pool event", "error", err)
			}
		}

		poolSlashAmt := []PoolAmt{
			{
				Asset:  pool.Asset,
				Amount: 0 - int64(f.stolenAsset.Uint64()),
			},
			{
				Asset:  common.BaseAsset(),
				Amount: int64(subsidised.Uint64()),
			},
		}
		eventSlash := NewEventSlash(pool.Asset, poolSlashAmt)
		if err = mgr.EventMgr().EmitEvent(ctx, eventSlash); err != nil {
			ctx.Logger().Error("fail to emit slash event", "error", err)
		}
	}

	// The POL recoup below is sized from what the Reserve actually paid. When
	// nothing was paid (all pools suspended/uncompensated, or no bond was
	// recovered) there is nothing to recoup — return before requiring an
	// active-validator signer.
	totalPaid := cosmos.ZeroUint()
	for _, f := range subsidize {
		totalPaid = totalPaid.Add(f.paid)
	}
	if totalPaid.IsZero() {
		return nil
	}

	handler := NewInternalHandler(mgr)

	asgardAddress, err := mgr.Keeper().GetModuleAddress(AsgardName)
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

	// These is where nodes where slashed so we will take
	// the 1 from the 1.5X, withdraw it and send it to the pool
	//
	// The recoup below is sized from what the Reserve ACTUALLY paid out (totalPaid,
	// computed above), not from what the subsidy would have been: an uncompensated
	// pool (depth threshold, reserve solvency, failed send) cost the Reserve
	// nothing, so nothing is recouped for it and the seized POL stays parked for
	// the repair migration.
	liquidityPools := GetLiquidityPools(mgr.GetVersion())
	for _, asset := range liquidityPools {
		// The POL key for the ETH.ETH pool would be POL-ETH-ETH .
		key := "POL-" + asset.MimirString()
		var val int64
		val, err = mgr.Keeper().GetMimir(ctx, key)
		if err != nil {
			ctx.Logger().Error("fail to manage POL in pool", "pool", asset.String(), "error", err)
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

		// If subsidized from a LiquidityPool in which we already had liquidity
		// we only want to withdraw the difference between the stolen and the slash (.5X out of the 1.5X slashed) amount
		// else we would just be withdrawing what we subsidized
		part := totalPaid
		skip := false
		for _, f := range subsidize {
			if f.asset.Equals(asset) {
				if f.suspended {
					// This pool was frozen uncompensated in this call: leave the seized
					// POL parked in it for the repair migration. (A withdraw would be
					// rejected by EnsureValidPoolStatus anyway — skip it explicitly
					// rather than relying on a logged handler rejection.)
					skip = true
				}
				part = f.paid.QuoUint64(2)
			}
		}
		if skip || part.IsZero() {
			continue
		}

		basisPts := common.GetSafeShare(part, polLiquidity, cosmos.NewUint(10_000))
		coin := common.NewCoins(common.NewCoin(common.BaseAsset(), cosmos.OneUint()))
		tx := common.NewTx(common.BlankTxID, polAddress, asgardAddress, coin, nil, "MAYA-POL-REMOVE")
		msg := NewMsgWithdrawLiquidity(
			tx,
			polAddress,
			basisPts,
			asset,
			common.BaseAsset(),
			signer,
		)
		_, err = handler(ctx, msg)
		if err != nil {
			ctx.Logger().Error("fail to withdraw pol for subsidize", "error", err)
		}
	}

	return nil
}

// getTotalYggValueInRune will go through all the coins in ygg , and calculate the total value in RUNE
// return value will be totalValueInRune,error
func getTotalYggValueInRune(ctx cosmos.Context, keeper keeper.Keeper, ygg Vault) (cosmos.Uint, error) {
	yggRune := cosmos.ZeroUint()
	for _, coin := range ygg.Coins {
		if coin.Asset.IsBase() {
			yggRune = yggRune.Add(coin.Amount)
		} else {
			pool, err := keeper.GetPool(ctx, coin.Asset)
			if err != nil {
				return cosmos.ZeroUint(), err
			}
			yggRune = yggRune.Add(pool.AssetValueInRune(coin.Amount))
		}
	}
	return yggRune, nil
}

func refundBond(
	ctx cosmos.Context,
	tx common.Tx,
	acc cosmos.AccAddress,
	asset common.Asset,
	units cosmos.Uint,
	nodeAcc *NodeAccount,
	mgr Manager,
) error {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.129.0")):
		return refundBondV129(ctx, tx, acc, asset, units, nodeAcc, mgr)
	case version.GTE(semver.MustParse("1.109.0")):
		return refundBondV109(ctx, tx, acc, asset, units, nodeAcc, mgr)
	case version.GTE(semver.MustParse("1.108.0")):
		return refundBondV108(ctx, tx, acc, asset, units, nodeAcc, mgr)
	case version.GTE(semver.MustParse("1.107.0")):
		return refundBondV107(ctx, tx, acc, asset, units, nodeAcc, mgr)
	case version.GTE(semver.MustParse("1.105.0")):
		return refundBondV105(ctx, tx, acc, asset, units, nodeAcc, mgr)
	case version.GTE(semver.MustParse("1.92.0")):
		return refundBondV92(ctx, tx, acc, nodeAcc, mgr)
	default:
		return errBadVersion
	}
}

func refundBondV129(
	ctx cosmos.Context,
	tx common.Tx,
	acc cosmos.AccAddress,
	asset common.Asset,
	units cosmos.Uint,
	nodeAcc *NodeAccount,
	mgr Manager,
) error {
	if nodeAcc.Status == NodeActive {
		ctx.Logger().Info("node still active, cannot refund bond", "node address", nodeAcc.NodeAddress, "node pub key", nodeAcc.PubKeySet.Secp256k1)
		return nil
	}

	// ensures nodes don't return bond while being churned into the network
	// (removing their bond last second)
	if nodeAcc.Status == NodeReady {
		ctx.Logger().Info("node ready, cannot refund bond", "node address", nodeAcc.NodeAddress, "node pub key", nodeAcc.PubKeySet.Secp256k1)
		return nil
	}

	nodeBond, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, *nodeAcc)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get node liquidity bond (%s)", nodeAcc.NodeAddress))
	}

	ygg := Vault{}
	if mgr.Keeper().VaultExists(ctx, nodeAcc.PubKeySet.Secp256k1) {
		ygg, err = mgr.Keeper().GetVault(ctx, nodeAcc.PubKeySet.Secp256k1)
		if err != nil {
			return err
		}
		if !ygg.IsYggdrasil() {
			return errors.New("this is not a Yggdrasil vault")
		}
	}

	bp, err := mgr.Keeper().GetBondProviders(ctx, nodeAcc.NodeAddress)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get bond providers(%s)", nodeAcc.NodeAddress))
	}

	// Calculate total value (in rune) the Yggdrasil pool has
	yggRune, err := getTotalYggValueInRune(ctx, mgr.Keeper(), ygg)
	if err != nil {
		return fmt.Errorf("fail to get total ygg value in RUNE: %w", err)
	}

	if nodeBond.LT(yggRune) {
		ctx.Logger().Error("Node Account left with more funds in their Yggdrasil vault than their bond's value", "address", nodeAcc.NodeAddress, "ygg-value", yggRune, "bond", nodeBond)
	}
	// slash yggdrasil remains
	penaltyPts := mgr.Keeper().GetConfigInt64(ctx, constants.SlashPenalty)
	slashRune := common.GetUncappedShare(cosmos.NewUint(uint64(penaltyPts)), cosmos.NewUint(10_000), yggRune)
	if slashRune.GT(nodeBond) {
		slashRune = nodeBond
	}

	slashedAmount, _, err := mgr.Slasher().SlashNodeAccountLP(ctx, *nodeAcc, slashRune)
	if err != nil {
		return ErrInternal(err, "fail to slash node account")
	}

	if slashedAmount.LT(slashRune) {
		// slashedAmount can legitimately be less than slashRune when:
		// - CACAO pool bonders are present and CACAOPoolBondWeight < 10000
		//   (their slashed value is counted at weighted rate)
		// - Pool balance/unit ratios differ from the target slash proportion
		ctx.Logger().Debug("slashed amount is less than slash rune", "slashed_amount", slashedAmount, "slash_rune", slashRune)
	}

	provider := bp.Get(acc)

	assets := []common.Asset{asset}
	if asset.IsEmpty() {
		if !units.IsZero() {
			return fmt.Errorf("units must be zero when asset is empty")
		}

		// if asset is empty, it means we are refunding all the bonds
		liquidityPools := GetLiquidityPools(mgr.GetVersion())
		assets = liquidityPools
	}

	didUnbond := false

	if !provider.IsEmpty() && !nodeBond.IsZero() {
		var lps types.LiquidityProviders
		lps, err = mgr.Keeper().GetLiquidityProviderByAssets(ctx, assets, common.Address(acc.String()))
		if err != nil {
			return ErrInternal(err, fmt.Sprintf("fail to get liquidity provider %s, %s", acc, asset))
		}

		for _, lp := range lps {
			withdrawUnits := units
			if withdrawUnits.IsZero() || withdrawUnits.GT(lp.GetUnitsBondedToNode(nodeAcc.NodeAddress)) {
				withdrawUnits = lp.GetUnitsBondedToNode(nodeAcc.NodeAddress)
			}

			lp.Unbond(nodeAcc.NodeAddress, withdrawUnits)
			if !withdrawUnits.IsZero() {
				didUnbond = true
			}

			mgr.Keeper().SetLiquidityProvider(ctx, lp)

			// emit bond unlocked event
			fakeTx := common.Tx{}
			fakeTx.ID = common.BlankTxID
			fakeTx.FromAddress = nodeAcc.BondAddress
			fakeTx.ToAddress = common.Address(acc.String())
			unbondEvent := NewEventBondV105(lp.Asset, withdrawUnits, BondReturned, tx)
			if err = mgr.EventMgr().EmitEvent(ctx, unbondEvent); err != nil {
				ctx.Logger().Error("fail to emit unbond event", "error", err)
			}
		}

		// calculate rewards for bond provider and payout
		if provider.HasRewards() {
			err = payBondProviderReward(ctx, mgr, provider, bp)
			if err != nil {
				return fmt.Errorf("fail to pay bond provider reward: %w", err)
			}
		}
	}

	// Handle CACAO pool units unbonding.
	// This is outside the nodeBond.IsZero() guard because CACAO pool bonds may have
	// zero weighted value (when bondWeight=0) yet still have real units bonded.
	if !provider.IsEmpty() && (asset.Equals(common.BaseNative) || asset.IsEmpty()) {
		var cp CACAOProvider
		cp, err = mgr.Keeper().GetCACAOProvider(ctx, acc)
		if err != nil {
			return fmt.Errorf("fail to get cacao provider: %w", err)
		}

		if !cp.IsEmpty() {
			totalCACAOBonded := cp.GetUnitsBondedToNode(nodeAcc.NodeAddress)
			if !totalCACAOBonded.IsZero() {
				var withdrawUnits cosmos.Uint
				if units.IsZero() {
					withdrawUnits = totalCACAOBonded
				} else {
					withdrawUnits = cosmos.MinUint(units, totalCACAOBonded)
				}

				if !withdrawUnits.IsZero() {
					cp.Unbond(nodeAcc.NodeAddress, withdrawUnits)
					mgr.Keeper().SetCACAOProvider(ctx, cp)

					didUnbond = true

					// Emit unbond event
					unbondEvent := NewEventBondV105(common.BaseNative, withdrawUnits, BondReturned, tx)
					if err = mgr.EventMgr().EmitEvent(ctx, unbondEvent); err != nil {
						ctx.Logger().Error("fail to emit cacao unbond event", "error", err)
					}
				}
			}
		}
	}

	if didUnbond {
		var remainingBond cosmos.Uint
		remainingBond, err = mgr.Keeper().CalcLPLiquidityBond(ctx, common.Address(acc.String()), nodeAcc.NodeAddress)
		if err != nil {
			ctx.Logger().Error("fail to calc remaining lp liquidity bond for provider cleanup", "error", err)
		} else if remainingBond.IsZero() {
			// CalcLPLiquidityBond applies bondWeight to CACAO pool bonds.
			// When bondWeight=0, CACAO-only providers show zero bond but may still
			// have real units bonded — don't unbond them from BondProviders.
			cp, cpErr := mgr.Keeper().GetCACAOProvider(ctx, acc)
			if cpErr != nil || cp.IsEmpty() || cp.GetUnitsBondedToNode(nodeAcc.NodeAddress).IsZero() {
				bp.Unbond(provider.BondAddress)
				bp.Remove(provider.BondAddress)
			}
		}
	}

	if nodeAcc.RequestedToLeave {
		// when node already request to leave , it can't come back , here means the node already unbond
		// so set the node to disabled status
		nodeAcc.UpdateStatus(NodeDisabled, ctx.BlockHeight())
	}
	if err = mgr.Keeper().SetNodeAccount(ctx, *nodeAcc); err != nil {
		ctx.Logger().Error(fmt.Sprintf("fail to save node account(%s)", nodeAcc), "error", err)
		return err
	}
	if err = mgr.Keeper().SetBondProviders(ctx, bp); err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to save bond providers(%s)", bp.NodeAddress.String()))
	}

	if err = subsidizePoolsWithSlashBond(ctx, ygg.Coins, ygg, yggRune, slashedAmount, mgr); err != nil {
		ctx.Logger().Error("fail to subsidize pools with slash bond", "error", err)
	}
	// at this point , all coins in yggdrasil vault has been accounted for , and node already been slashed
	ygg.SubFunds(ygg.Coins)
	if err = mgr.Keeper().SetVault(ctx, ygg); err != nil {
		ctx.Logger().Error("fail to save yggdrasil vault", "error", err)
		return err
	}

	if err = mgr.Keeper().DeleteVault(ctx, ygg.PubKey); err != nil {
		return err
	}

	// Output bond events for the slashed and returned bond.
	if !slashRune.IsZero() {
		fakeTx := common.Tx{}
		fakeTx.ID = common.BlankTxID
		fakeTx.FromAddress = nodeAcc.BondAddress
		if err := mgr.EventMgr().EmitBondEvent(ctx, mgr, common.BaseNative, slashRune, BondCost, fakeTx); err != nil {
			ctx.Logger().Error("fail to emit bond event", "error", err)
		}
	}
	return nil
}

func payBondProviderReward(ctx cosmos.Context, mgr Manager, provider BondProvider, bp BondProviders) error {
	bpReward := provider.Reward
	coin := common.NewCoin(common.BaseNative, *bpReward)
	sdkErr := mgr.Keeper().SendFromModuleToAccount(ctx, BondName, provider.BondAddress, common.NewCoins(coin))
	if sdkErr != nil {
		return errors.New(sdkErr.Error())
	}

	bp.RemoveRewards(provider.BondAddress)
	err := mgr.Keeper().SetBondProviders(ctx, bp)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to save bond providers(%s)", bp.NodeAddress.String()))
	}

	var toAddress common.Address
	toAddress, err = common.NewAddress(provider.BondAddress.String(), mgr.GetVersion())
	if err != nil {
		return fmt.Errorf("fail to parse bond address: %w", err)
	}

	var fromAddress common.Address
	fromAddress, err = mgr.Keeper().GetModuleAddress(BondName)
	if err != nil {
		return fmt.Errorf("fail to get bond module address: %w", err)
	}

	// emit BondReturned event
	fakeTx := common.Tx{}
	fakeTx.ID = common.BlankTxID
	fakeTx.FromAddress = fromAddress
	fakeTx.ToAddress = toAddress
	bondRewardPaidEvent := NewEventBond(*bpReward, BondRewardPaid, fakeTx)
	if err := mgr.EventMgr().EmitEvent(ctx, bondRewardPaidEvent); err != nil {
		ctx.Logger().Error("fail to emit bond event", "error", err)
	}

	return nil
}

// isSignedByActiveNodeAccounts check if all signers are active validator nodes
func isSignedByActiveNodeAccounts(ctx cosmos.Context, k keeper.Keeper, signers []cosmos.AccAddress) bool {
	if len(signers) == 0 {
		return false
	}
	for _, signer := range signers {
		if signer.Equals(k.GetModuleAccAddress(AsgardName)) {
			continue
		}
		nodeAccount, err := k.GetNodeAccount(ctx, signer)
		if err != nil {
			ctx.Logger().Error("unauthorized account", "address", signer.String(), "error", err)
			return false
		}
		if nodeAccount.IsEmpty() {
			ctx.Logger().Error("unauthorized account", "address", signer.String())
			return false
		}
		if nodeAccount.Status != NodeActive {
			ctx.Logger().Error("unauthorized account, node account not active",
				"address", signer.String(),
				"status", nodeAccount.Status)
			return false
		}
		if nodeAccount.Type != NodeTypeValidator {
			ctx.Logger().Error("unauthorized account, node account must be a validator",
				"address", signer.String(),
				"type", nodeAccount.Type)
			return false
		}
	}
	return true
}

// TODO remove after hard fork
func fetchConfigInt64(ctx cosmos.Context, mgr Manager, key constants.ConstantName) int64 {
	val, err := mgr.Keeper().GetMimir(ctx, key.String())
	if val < 0 || err != nil {
		val = mgr.GetConstants().GetInt64Value(key)
		if err != nil {
			ctx.Logger().Error("fail to fetch mimir value", "key", key.String(), "error", err)
		}
	}
	return val
}

// polPoolValue - calculates how much the POL is worth in rune
func polPoolValue(ctx cosmos.Context, mgr Manager) (cosmos.Uint, error) {
	total := cosmos.ZeroUint()

	polAddress, err := mgr.Keeper().GetModuleAddress(ReserveName)
	if err != nil {
		return total, err
	}

	var pools Pools
	pools, err = mgr.Keeper().GetPools(ctx)
	if err != nil {
		return total, err
	}
	for _, pool := range pools {
		if pool.Asset.IsNative() {
			continue
		}
		if pool.BalanceCacao.IsZero() {
			continue
		}
		synthSupply := mgr.Keeper().GetTotalSupply(ctx, pool.Asset.GetSyntheticAsset())
		pool.CalcUnits(mgr.GetVersion(), synthSupply)
		var lp LiquidityProvider
		lp, err = mgr.Keeper().GetLiquidityProvider(ctx, pool.Asset, polAddress)
		if err != nil {
			return total, err
		}
		share := common.GetSafeShare(lp.Units, pool.GetPoolUnits(), pool.BalanceCacao)
		total = total.Add(share.MulUint64(2))
	}

	return total, nil
}

func wrapError(ctx cosmos.Context, err error, wrap string) error {
	err = fmt.Errorf("%s: %w", wrap, err)
	ctx.Logger().Error(err.Error())
	return multierror.Append(errInternal, err)
}

// detectVaultSubFundsClamp inspects coins about to be debited from a vault and
// surfaces the case where vault.SubFunds would silently clamp at zero because
// the recorded balance is below the requested debit.
//
// When this happens, an earlier debit on the same vault was silently dropped:
// the L1 actually sent the full amount, but MAYANode's ledger now carries
// phantom credit equal to (debit_amount - available_balance). The clamp is
// still applied by the following vault.SubFunds call, so state stays
// consistent across nodes, but a security event is emitted and signing and
// trading are halted on the affected chain so the drift surfaces immediately
// instead of accumulating undetected.
//
// The halt targets HALTSIGNING<Chain> and Halt<Chain>Trading rather than the
// chain-scanner halt SolvencyHalt<Chain>Chain: bifrost keeps observing the
// chain (avoiding scanner backlog on high-volume chains) while MAYANode stops
// signing new outbounds and trading the affected chain's assets until an
// operator investigates and unhalts.
//
// The caller passes the coins about to be debited explicitly (rather than
// always reading tx.Tx.Coins) so that both the gas-debit path and the main
// coin-debit path are covered.
//
// Ported from thornode e5edbfcf.
func detectVaultSubFundsClamp(ctx cosmos.Context, mgr Manager, vault Vault, tx ObservedTx, coins common.Coins) {
	// Aggregate by asset before comparing against the vault balance. tx.Tx.Coins
	// should only ever have one entry per asset in practice, but if duplicates
	// ever appear (or a caller passes a list with the same asset twice),
	// comparing each entry independently would miss the case where the SUM
	// exceeds the vault balance even though no single entry does.
	aggregated := common.Coins{}.Add(coins...)

	for _, coin := range aggregated {
		available := vault.GetCoin(coin.Asset).Amount
		if !coin.Amount.GT(available) {
			continue
		}
		missed := common.SafeSub(coin.Amount, available)

		msg := fmt.Sprintf(
			"vault sub_funds clamp: vault=%s asset=%s requested=%s available=%s missed=%s tx=%s",
			vault.PubKey, coin.Asset, coin.Amount, available, missed, tx.Tx.ID,
		)
		ctx.Logger().Error(msg)

		if err := mgr.EventMgr().EmitEvent(ctx, NewEventSecurity(tx.Tx, msg)); err != nil {
			ctx.Logger().Error("fail to emit vault clamp security event", "error", err)
		}

		chain := coin.Asset.GetChain()
		// MAYA key formats: bifrost reads HALTSIGNING<Chain> (any positive value
		// halts, effective immediately); the keeper reads Halt<Chain>Trading
		// (positive and below the current height, so effective next block).
		setHaltMimirIfNotPreserved(ctx, mgr, fmt.Sprintf("HALTSIGNING%s", chain))
		setHaltMimirIfNotPreserved(ctx, mgr, fmt.Sprintf("Halt%sTrading", chain))
	}
}

// setHaltMimirIfNotPreserved writes ctx.BlockHeight() to a halt mimir unless
// the operator has set the indefinite-manual sentinel (1), in which case the
// halt is preserved. A halt scheduled for a future block is overwritten: the
// clamp detection signals a present-time divergence that warrants halting now
// rather than waiting for the scheduled height. This function only ever sets a
// halt, never clears one, so overwriting a future halt cannot un-halt a chain.
func setHaltMimirIfNotPreserved(ctx cosmos.Context, mgr Manager, key string) {
	haltVal, err := mgr.Keeper().GetMimir(ctx, key)
	if err != nil {
		ctx.Logger().Error("fail to get mimir", "key", key, "error", err)
	}
	// Preserve a manual indefinite halt; the same-block check avoids emitting
	// duplicate events when several coins of the same chain clamp in one tx.
	if haltVal == 1 || haltVal == ctx.BlockHeight() {
		return
	}
	mgr.Keeper().SetMimir(ctx, key, ctx.BlockHeight())
	lockNetworkHaltMimir(ctx, mgr, key)
	ev := NewEventSetMimir(strings.ToUpper(key), strconv.FormatInt(ctx.BlockHeight(), 10))
	if err := mgr.EventMgr().EmitEvent(ctx, ev); err != nil {
		ctx.Logger().Error("fail to emit set_mimir event for vault clamp", "key", key, "error", err)
	}
}

func addGasFees(ctx cosmos.Context, mgr Manager, tx ObservedTx) error {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.133.0")): // detect vault SubFunds clamping
		return addGasFeesV133(ctx, mgr, tx)
	case version.GTE(semver.MustParse("1.127.0")):
		return addGasFeesV127(ctx, mgr, tx)
	case version.GTE(semver.MustParse("1.108.0")):
		return addGasFeesV108(ctx, mgr, tx)
	default:
		return addGasFeesV1(ctx, mgr, tx)
	}
}

// addGasFees to vault
func addGasFeesV133(ctx cosmos.Context, mgr Manager, tx ObservedTx) error {
	if tx.Tx.Gas.IsEmpty() {
		return nil
	}

	// If the transaction wasn't from a known vault, then no relevance for known vaults or pools.
	if !mgr.Keeper().VaultExists(ctx, tx.ObservedPubKey) {
		return nil
	}

	// Since a known vault has spent gas, definitely deduct that gas from the vault's balance
	vault, err := mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
	if err != nil {
		return err
	}

	// Detect SafeSub clamping on the gas debit before it happens silently.
	detectVaultSubFundsClamp(ctx, mgr, vault, tx, tx.Tx.Gas.ToCoins())
	vault.SubFunds(tx.Tx.Gas.ToCoins())
	if err := mgr.Keeper().SetVault(ctx, vault); err != nil {
		return err
	}

	// If the vault is an InactiveVault doing an automatic refund,
	// any balance is not represented in the pools,
	// so the Reserve should not reimburse the gas pool.
	if vault.Status == InactiveVault {
		return nil
	}

	// when ragnarok is in progress, if the tx is for gas coin then don't reimburse the pool with reserve
	// liquidity providers they need to pay their own gas
	// if the outbound coin is not gas asset, then reserve will reimburse it , otherwise the gas asset pool will be in a loss
	if mgr.Keeper().RagnarokInProgress(ctx) {
		gasAsset := tx.Tx.Chain.GetGasAsset()
		if !tx.Tx.Coins.GetCoin(gasAsset).IsEmpty() {
			return nil
		}
	}

	// Add the gas to the gas manager to be reimbursed by the Reserve.
	outAsset := common.EmptyAsset
	if len(tx.Tx.Coins) != 0 {
		// Use the first Coin's Asset to indicate the associated outbound Asset for this Gas.
		outAsset = tx.Tx.Coins[0].Asset
	}
	mgr.GasMgr().AddGasAsset(outAsset, tx.Tx.Gas, true)
	return nil
}

func emitPoolBalanceChangedEvent(ctx cosmos.Context, poolMod PoolMod, reason string, mgr Manager) {
	evt := NewEventPoolBalanceChanged(poolMod, reason)
	if err := mgr.EventMgr().EmitEvent(ctx, evt); err != nil {
		ctx.Logger().Error("fail to emit pool balance changed event", "error", err)
	}
}

// isLiquidityAuction checks for the LiquidityAuction mimir attribute
func isLiquidityAuction(ctx cosmos.Context, keeper keeper.Keeper) bool {
	liquidityAuction, err := keeper.GetMimir(ctx, constants.LiquidityAuction.String())
	if liquidityAuction < 0 || err != nil {
		return false
	}

	if liquidityAuction > 0 && ctx.BlockHeight() <= liquidityAuction {
		return true
	}

	return false
}

// isWithinWithdrawDaysLimit checks for the WithdrawDaysTierX mimir attribute or constant depending on tier
func isWithinWithdrawDaysLimit(ctx cosmos.Context, mgr Manager, cv constants.ConstantValues, addr common.Address) bool {
	version := mgr.GetVersion()
	if version.GTE(semver.MustParse("1.118.0")) {
		return isWithinWithdrawDaysLimitV118(ctx, mgr, cv, addr)
	}
	return isWithinWithdrawDaysLimitV102(ctx, mgr, cv, addr)
}

func isWithinWithdrawDaysLimitV118(ctx cosmos.Context, mgr Manager, cv constants.ConstantValues, addr common.Address) bool {
	var withdrawDays int64
	blocksPerDay := cv.GetInt64Value(constants.BlocksPerDay)
	tier, err := mgr.Keeper().GetLiquidityAuctionTier(ctx, addr)
	if err != nil {
		return false
	}

	var liquidityAuction int64
	liquidityAuction, err = mgr.Keeper().GetMimir(ctx, constants.LiquidityAuction.String())
	if liquidityAuction < 1 || err != nil {
		return false
	}

	switch tier {
	case mgr.GetConstants().GetInt64Value(constants.WithdrawTier1):
		withdrawDays = mgr.Keeper().GetConfigInt64(ctx, constants.WithdrawDaysTier1)
	case mgr.GetConstants().GetInt64Value(constants.WithdrawTier2):
		withdrawDays = mgr.Keeper().GetConfigInt64(ctx, constants.WithdrawDaysTier2)
	case mgr.GetConstants().GetInt64Value(constants.WithdrawTier3):
		withdrawDays = mgr.Keeper().GetConfigInt64(ctx, constants.WithdrawDaysTier3)
	default:
		return false
	}

	return ctx.BlockHeight() > liquidityAuction && ctx.BlockHeight() <= liquidityAuction+(withdrawDays*blocksPerDay)
}

func isWithinWithdrawDaysLimitV102(ctx cosmos.Context, mgr Manager, cv constants.ConstantValues, addr common.Address) bool {
	var withdrawDays int64
	blocksPerDay := cv.GetInt64Value(constants.BlocksPerDay)
	tier, err := mgr.Keeper().GetLiquidityAuctionTier(ctx, addr)
	if err != nil {
		return false
	}

	var liquidityAuction int64
	liquidityAuction, err = mgr.Keeper().GetMimir(ctx, constants.LiquidityAuction.String())
	if liquidityAuction < 1 || err != nil {
		return false
	}
	fmt.Println(mgr.GetConstants())
	switch tier {
	case mgr.GetConstants().GetInt64Value(constants.WithdrawTier1):
		withdrawDays = fetchConfigInt64(ctx, mgr, constants.WithdrawDaysTier1)
	case mgr.GetConstants().GetInt64Value(constants.WithdrawTier2):
		withdrawDays = fetchConfigInt64(ctx, mgr, constants.WithdrawDaysTier2)
	case mgr.GetConstants().GetInt64Value(constants.WithdrawTier3):
		withdrawDays = fetchConfigInt64(ctx, mgr, constants.WithdrawDaysTier3)
	default:
		return false
	}

	return ctx.BlockHeight() > liquidityAuction && ctx.BlockHeight() <= liquidityAuction+(withdrawDays*blocksPerDay)
}

// getWithdrawLimit returns the WithdrawLimitTierX mimir attribute or constant depending on tier
func getWithdrawLimit(ctx cosmos.Context, mgr Manager, cv constants.ConstantValues, addr common.Address) (int64, error) {
	version := mgr.GetVersion()
	if version.GTE(semver.MustParse("1.118.0")) {
		return getWithdrawLimitV118(ctx, mgr, cv, addr)
	}
	return getWithdrawLimitV102(ctx, mgr, cv, addr)
}

func getWithdrawLimitV118(ctx cosmos.Context, mgr Manager, cv constants.ConstantValues, addr common.Address) (int64, error) {
	var withdrawLimit int64
	tier, err := mgr.Keeper().GetLiquidityAuctionTier(ctx, addr)
	if err != nil {
		return 0, err
	}

	switch tier {
	case cv.GetInt64Value(constants.WithdrawTier1):
		withdrawLimit = mgr.Keeper().GetConfigInt64(ctx, constants.WithdrawLimitTier1)
	case cv.GetInt64Value(constants.WithdrawTier2):
		withdrawLimit = mgr.Keeper().GetConfigInt64(ctx, constants.WithdrawLimitTier2)
	case cv.GetInt64Value(constants.WithdrawTier3):
		withdrawLimit = mgr.Keeper().GetConfigInt64(ctx, constants.WithdrawLimitTier3)
	default:
		return 10000, nil
	}
	return withdrawLimit, nil
}

func getWithdrawLimitV102(ctx cosmos.Context, mgr Manager, cv constants.ConstantValues, addr common.Address) (int64, error) {
	var withdrawLimit int64
	tier, err := mgr.Keeper().GetLiquidityAuctionTier(ctx, addr)
	if err != nil {
		return 0, err
	}

	switch tier {
	case cv.GetInt64Value(constants.WithdrawTier1):
		withdrawLimit = fetchConfigInt64(ctx, mgr, constants.WithdrawLimitTier1)
	case cv.GetInt64Value(constants.WithdrawTier2):
		withdrawLimit = fetchConfigInt64(ctx, mgr, constants.WithdrawLimitTier2)
	case cv.GetInt64Value(constants.WithdrawTier3):
		withdrawLimit = fetchConfigInt64(ctx, mgr, constants.WithdrawLimitTier3)
	default:
		return 10000, nil
	}
	return withdrawLimit, nil
}

// isSynthMintPaused fails validation if synth supply is already too high, relative to pool depth
func isSynthMintPaused(ctx cosmos.Context, mgr Manager, targetAsset common.Asset, outputAmt cosmos.Uint) error {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.127.0")): // fix/ragnarok
		return isSynthMintPaused127(ctx, mgr, targetAsset, outputAmt)
	case version.GTE(semver.MustParse("1.108.0")):
		return isSynthMintPaused108(ctx, mgr, targetAsset, outputAmt)
	default:
		return nil
	}
}

func isSynthMintPaused127(ctx cosmos.Context, mgr Manager, targetAsset common.Asset, outputAmt cosmos.Uint) error {
	// check if the pool is in ragnarok
	k := "RAGNAROK-" + targetAsset.MimirString()
	v, err := mgr.Keeper().GetMimir(ctx, k)
	if err != nil {
		return err
	}
	if v > 0 {
		return fmt.Errorf("pool is in ragnarok")
	}

	maxSynths, err := mgr.Keeper().GetMimir(ctx, constants.MaxSynthPerPoolDepth.String())
	if maxSynths < 0 || err != nil {
		maxSynths = mgr.GetConstants().GetInt64Value(constants.MaxSynthPerPoolDepth)
	}

	synthSupply := mgr.Keeper().GetTotalSupply(ctx, targetAsset.GetSyntheticAsset())
	var pool Pool
	pool, err = mgr.Keeper().GetPool(ctx, targetAsset.GetLayer1Asset())
	if err != nil {
		return ErrInternal(err, "fail to get pool")
	}

	if pool.BalanceAsset.IsZero() {
		return fmt.Errorf("pool(%s) has zero asset balance", pool.Asset.String())
	}

	synthSupplyAfterSwap := synthSupply.Add(outputAmt)
	coverage := int64(synthSupplyAfterSwap.MulUint64(MaxWithdrawBasisPoints).Quo(pool.BalanceAsset.MulUint64(2)).Uint64())
	if coverage > maxSynths {
		return fmt.Errorf("synth quantity is too high relative to asset depth of related pool (%d/%d)", coverage, maxSynths)
	}

	return nil
}

func telem(input cosmos.Uint) float32 {
	if !input.BigInt().IsUint64() {
		return 0
	}
	i := input.Uint64()
	return float32(i) / 100000000
}

func telemInt(input cosmos.Int) float32 {
	if !input.BigInt().IsInt64() {
		return 0
	}
	i := input.Int64()
	return float32(i) / 100000000
}

func emitEndBlockTelemetry(ctx cosmos.Context, mgr Manager) error {
	// capture panics
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("panic while emitting end block telemetry", "error", err)
		}
	}()

	// emit network data
	network, err := mgr.Keeper().GetNetwork(ctx)
	if err != nil {
		return err
	}

	telemetry.SetGauge(telem(network.BondRewardRune), "mayanode", "network", "bond_reward_rune")
	telemetry.SetGauge(float32(network.TotalBondUnits.Uint64()), "mayanode", "network", "total_bond_units")

	// emit protocol owned liquidity data
	var pol ProtocolOwnedLiquidity
	pol, err = mgr.Keeper().GetPOL(ctx)
	if err != nil {
		return err
	}
	telemetry.SetGauge(telem(pol.CacaoDeposited), "mayanode", "pol", "cacao_deposited")
	telemetry.SetGauge(telem(pol.CacaoWithdrawn), "mayanode", "pol", "rune_withdrawn")
	telemetry.SetGauge(telemInt(pol.CurrentDeposit()), "mayanode", "pol", "current_deposit")
	polValue, err := polPoolValue(ctx, mgr)
	if err == nil {
		telemetry.SetGauge(telem(polValue), "mayanode", "pol", "value")
		telemetry.SetGauge(telemInt(pol.PnL(polValue)), "mayanode", "pol", "pnl")
	}

	// emit module balances
	for _, name := range []string{ReserveName, AsgardName, BondName} {
		modAddr := mgr.Keeper().GetModuleAccAddress(name)
		bal := mgr.Keeper().GetBalance(ctx, modAddr)
		for _, coin := range bal {
			modLabel := telemetry.NewLabel("module", name)
			denom := telemetry.NewLabel("denom", coin.Denom)
			telemetry.SetGaugeWithLabels(
				[]string{"mayanode", "module", "balance"},
				telem(cosmos.NewUint(coin.Amount.Uint64())),
				[]metrics.Label{modLabel, denom},
			)
		}
	}

	// emit node metrics
	yggs := make(Vaults, 0)
	nodes, err := mgr.Keeper().ListValidatorsWithBond(ctx)
	if err != nil {
		return err
	}
	for _, node := range nodes {
		if node.Status == NodeActive {
			var ygg Vault
			ygg, err = mgr.Keeper().GetVault(ctx, node.PubKeySet.Secp256k1)
			if err != nil {
				continue
			}
			yggs = append(yggs, ygg)
		}
		var nodeBond cosmos.Uint
		nodeBond, err = mgr.Keeper().CalcNodeLiquidityBond(ctx, node)
		if err != nil {
			return fmt.Errorf("fail to calculate node liquidity bond: %w", err)
		}
		telemetry.SetGaugeWithLabels(
			[]string{"mayanode", "node", "bond"},
			telem(cosmos.NewUint(nodeBond.Uint64())),
			[]metrics.Label{telemetry.NewLabel("node_address", node.NodeAddress.String()), telemetry.NewLabel("status", node.Status.String())},
		)
		var pts int64
		pts, err = mgr.Keeper().GetNodeAccountSlashPoints(ctx, node.NodeAddress)
		if err != nil {
			continue
		}
		telemetry.SetGaugeWithLabels(
			[]string{"mayanode", "node", "slash_points"},
			float32(pts),
			[]metrics.Label{telemetry.NewLabel("node_address", node.NodeAddress.String())},
		)

		age := cosmos.NewUint(uint64((ctx.BlockHeight() - node.StatusSince) * common.One))
		if pts > 0 {
			leaveScore := age.QuoUint64(uint64(pts))
			telemetry.SetGaugeWithLabels(
				[]string{"mayanode", "node", "leave_score"},
				float32(leaveScore.Uint64()),
				[]metrics.Label{telemetry.NewLabel("node_address", node.NodeAddress.String())},
			)
		}
	}

	// get 1 RUNE price in USD
	runeUSDPrice := 1 / telem(mgr.Keeper().DollarsPerRune(ctx))
	telemetry.SetGauge(runeUSDPrice, "mayanode", "price", "usd", "thor", "rune")

	// emit pool metrics
	pools, err := mgr.Keeper().GetPools(ctx)
	if err != nil {
		return err
	}
	for _, pool := range pools {
		if pool.LPUnits.IsZero() {
			continue
		}
		synthSupply := mgr.Keeper().GetTotalSupply(ctx, pool.Asset.GetSyntheticAsset())
		labels := []metrics.Label{telemetry.NewLabel("pool", pool.Asset.String()), telemetry.NewLabel("status", pool.Status.String())}
		telemetry.SetGaugeWithLabels([]string{"mayanode", "pool", "balance", "synth"}, telem(synthSupply), labels)
		telemetry.SetGaugeWithLabels([]string{"mayanode", "pool", "balance", "rune"}, telem(pool.BalanceCacao), labels)
		telemetry.SetGaugeWithLabels([]string{"mayanode", "pool", "balance", "asset"}, telem(pool.BalanceAsset), labels)
		telemetry.SetGaugeWithLabels([]string{"mayanode", "pool", "pending", "rune"}, telem(pool.PendingInboundCacao), labels)
		telemetry.SetGaugeWithLabels([]string{"mayanode", "pool", "pending", "asset"}, telem(pool.PendingInboundAsset), labels)

		telemetry.SetGaugeWithLabels([]string{"mayanode", "pool", "units", "pool"}, telem(pool.CalcUnits(mgr.GetVersion(), synthSupply)), labels)
		telemetry.SetGaugeWithLabels([]string{"mayanode", "pool", "units", "lp"}, telem(pool.LPUnits), labels)
		telemetry.SetGaugeWithLabels([]string{"mayanode", "pool", "units", "synth"}, telem(pool.SynthUnits), labels)

		// pricing
		price := float32(0)
		if !pool.BalanceAsset.IsZero() {
			price = runeUSDPrice * telem(pool.BalanceCacao) / telem(pool.BalanceAsset)
		}
		telemetry.SetGaugeWithLabels([]string{"mayanode", "pool", "price", "usd"}, price, labels)

		// trade accounts
		var tu keeper.TradeUnit
		tu, err = mgr.Keeper().GetTradeUnit(ctx, pool.Asset.GetTradeAsset())
		if err != nil {
			ctx.Logger().Error("fail to get trade unit", "error", err)
			continue
		}
		telemetry.SetGaugeWithLabels([]string{"mayanode", "pool", "tradeasset", "units"}, telem(tu.Units), labels)
		telemetry.SetGaugeWithLabels([]string{"mayanode", "pool", "tradeasset", "depth"}, telem(tu.Depth), labels)
	}

	// emit vault metrics
	asgards, _ := mgr.Keeper().GetAsgardVaults(ctx)
	for _, vault := range append(asgards, yggs...) {
		if vault.Status != ActiveVault && vault.Status != RetiringVault {
			continue
		}

		// calculate the total value of this yggdrasil vault
		totalValue := cosmos.ZeroUint()
		for _, coin := range vault.Coins {
			if coin.Asset.IsBase() {
				totalValue = totalValue.Add(coin.Amount)
			} else {
				var pool Pool
				pool, err = mgr.Keeper().GetPool(ctx, coin.Asset.GetLayer1Asset())
				if err != nil {
					continue
				}
				totalValue = totalValue.Add(pool.AssetValueInRune(coin.Amount))
			}
		}
		labels := []metrics.Label{telemetry.NewLabel("vault_type", vault.Type.String()), telemetry.NewLabel("pubkey", vault.PubKey.String())}
		telemetry.SetGaugeWithLabels([]string{"mayanode", "vault", "total_value"}, telem(totalValue), labels)

		for _, coin := range vault.Coins {
			labels := []metrics.Label{
				telemetry.NewLabel("vault_type", vault.Type.String()),
				telemetry.NewLabel("pubkey", vault.PubKey.String()),
				telemetry.NewLabel("asset", coin.Asset.String()),
			}
			telemetry.SetGaugeWithLabels([]string{"mayanode", "vault", "balance"}, telem(coin.Amount), labels)
		}
	}

	// emit queue metrics
	signingTransactionPeriod := mgr.GetConstants().GetInt64Value(constants.SigningTransactionPeriod)
	startHeight := ctx.BlockHeight() - signingTransactionPeriod
	txOutDelayMax, err := mgr.Keeper().GetMimir(ctx, constants.TxOutDelayMax.String())
	if txOutDelayMax <= 0 || err != nil {
		txOutDelayMax = mgr.GetConstants().GetInt64Value(constants.TxOutDelayMax)
	}
	maxTxOutOffset, err := mgr.Keeper().GetMimir(ctx, constants.MaxTxOutOffset.String())
	if maxTxOutOffset <= 0 || err != nil {
		maxTxOutOffset = mgr.GetConstants().GetInt64Value(constants.MaxTxOutOffset)
	}
	var queueSwap, queueInternal, queueOutbound int64
	queueScheduledOutboundValue := cosmos.ZeroUint()
	iterator := mgr.Keeper().GetSwapQueueIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var msg MsgSwap
		if err := mgr.Keeper().Cdc().Unmarshal(iterator.Value(), &msg); err != nil {
			continue
		}
		queueSwap++
	}
	for height := startHeight; height <= ctx.BlockHeight(); height++ {
		txs, err := mgr.Keeper().GetTxOut(ctx, height)
		if err != nil {
			continue
		}
		for _, tx := range txs.TxArray {
			if tx.OutHash.IsEmpty() {
				memo, _ := ParseMemo(mgr.GetVersion(), tx.Memo)
				if memo.IsInternal() {
					queueInternal++
				} else if memo.IsOutbound() {
					queueOutbound++
				}
			}
		}
	}
	cloutSpent := cosmos.ZeroUint()
	for height := ctx.BlockHeight() + 1; height <= ctx.BlockHeight()+txOutDelayMax; height++ {
		value, clout, err := mgr.Keeper().GetTxOutValue(ctx, height)
		if err != nil {
			ctx.Logger().Error("fail to get tx out array from key value store", "error", err)
			continue
		}
		if height > ctx.BlockHeight()+maxTxOutOffset && value.IsZero() {
			// we've hit our max offset, and an empty block, we can assume the
			// rest will be empty as well
			break
		}
		queueScheduledOutboundValue = queueScheduledOutboundValue.Add(value)
		cloutSpent = cloutSpent.Add(clout)
	}
	telemetry.SetGauge(float32(queueInternal), "mayanode", "queue", "internal")
	telemetry.SetGauge(float32(queueOutbound), "mayanode", "queue", "outbound")
	telemetry.SetGauge(float32(queueSwap), "mayanode", "queue", "swap")
	telemetry.SetGauge(telem(cloutSpent), "mayanode", "queue", "scheduled", "clout", "rune")
	telemetry.SetGauge(telem(cloutSpent)*runeUSDPrice, "mayanode", "queue", "scheduled", "clout", "usd")
	telemetry.SetGauge(telem(queueScheduledOutboundValue), "mayanode", "queue", "scheduled", "value", "rune")
	telemetry.SetGauge(telem(queueScheduledOutboundValue)*runeUSDPrice, "mayanode", "queue", "scheduled", "value", "usd")

	return nil
}

// get the total bond of a set of NodeAccounts
func getNodeAccountsBond(ctx cosmos.Context, mgr Manager, nas NodeAccounts) []cosmos.Uint {
	var naBonds []cosmos.Uint
	for _, na := range nas {
		naBond, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, na)
		if err != nil {
			ctx.Logger().Error("getHardBondCap: fail to get node bond: %w", err)
			return naBonds
		}

		if !naBond.IsZero() {
			naBonds = append(naBonds, naBond)
		}
	}
	return naBonds
}

// get the total bond of the bottom 2/3rds active nodes
func getEffectiveSecurityBond(ctx cosmos.Context, mgr Manager, nas NodeAccounts) cosmos.Uint {
	amt := cosmos.ZeroUint()

	naBonds := getNodeAccountsBond(ctx, mgr, nas)
	if len(naBonds) == 0 {
		return cosmos.ZeroUint()
	}

	sort.SliceStable(naBonds, func(i, j int) bool {
		return naBonds[i].LT(naBonds[j])
	})
	t := len(naBonds) * 2 / 3
	if len(naBonds)%3 == 0 {
		t -= 1
	}
	for i, naBond := range naBonds {
		if i <= t {
			amt = amt.Add(naBond)
		}
	}
	return amt
}

// find the bond size the highest of the bottom 2/3rds node bonds
func getHardBondCap(ctx cosmos.Context, mgr Manager, nas NodeAccounts) cosmos.Uint {
	if len(nas) == 0 {
		return cosmos.ZeroUint()
	}

	naBonds := getNodeAccountsBond(ctx, mgr, nas)
	if len(naBonds) == 0 {
		return cosmos.ZeroUint()
	}

	sort.SliceStable(naBonds, func(i, j int) bool {
		return naBonds[i].LT(naBonds[j])
	})
	i := len(naBonds) * 2 / 3
	if len(naBonds)%3 == 0 {
		i -= 1
	}
	return naBonds[i]
}

// In the case where the max gas of the chain of a queued outbound tx has changed
// Update the ObservedTxVoter so the network can still match the outbound with
// the observed inbound
func updateTxOutGas(ctx cosmos.Context, keeper keeper.Keeper, txOut types.TxOutItem, gas common.Gas) error {
	version := keeper.GetLowestActiveVersion(ctx)
	switch {
	case version.GTE(semver.MustParse("1.88.0")):
		return updateTxOutGasV88(ctx, keeper, txOut, gas)
	case version.GTE(semver.MustParse("0.1.0")):
		return updateTxOutGasV1(ctx, keeper, txOut, gas)
	default:
		return fmt.Errorf("updateTxOutGas: invalid version")
	}
}

func updateTxOutGasV88(ctx cosmos.Context, keeper keeper.Keeper, txOut types.TxOutItem, gas common.Gas) error {
	// When txOut.InHash is 0000000000000000000000000000000000000000000000000000000000000000 , which means the outbound is trigger by the network internally
	// For example , migration , yggdrasil funding etc. there is no related inbound observation , thus doesn't need to try to find it and update anything
	if txOut.InHash == common.BlankTxID {
		return nil
	}
	voter, err := keeper.GetObservedTxInVoter(ctx, txOut.InHash)
	if err != nil {
		return err
	}

	txOutIndex := -1
	for i, tx := range voter.Actions {
		if tx.Equals(txOut) {
			txOutIndex = i
			voter.Actions[txOutIndex].MaxGas = gas
			keeper.SetObservedTxInVoter(ctx, voter)
			break
		}
	}

	if txOutIndex == -1 {
		return fmt.Errorf("fail to find tx out in ObservedTxVoter %s", txOut.InHash)
	}

	return nil
}

// No-op
func updateTxOutGasV1(ctx cosmos.Context, keeper keeper.Keeper, txOut types.TxOutItem, gas common.Gas) error {
	return nil
}

// In the case where the gas rate of the chain of a queued outbound tx has changed
// Update the ObservedTxVoter so the network can still match the outbound with
// the observed inbound
func updateTxOutGasRate(ctx cosmos.Context, keeper keeper.Keeper, txOut types.TxOutItem, gasRate int64) error {
	// When txOut.InHash is 0000000000000000000000000000000000000000000000000000000000000000 , which means the outbound is trigger by the network internally
	// For example , migration , yggdrasil funding etc. there is no related inbound observation , thus doesn't need to try to find it and update anything
	if txOut.InHash == common.BlankTxID {
		return nil
	}
	voter, err := keeper.GetObservedTxInVoter(ctx, txOut.InHash)
	if err != nil {
		return err
	}

	txOutIndex := -1
	for i, tx := range voter.Actions {
		if tx.Equals(txOut) {
			txOutIndex = i
			voter.Actions[txOutIndex].GasRate = gasRate
			keeper.SetObservedTxInVoter(ctx, voter)
			break
		}
	}

	if txOutIndex == -1 {
		return fmt.Errorf("fail to find tx out in ObservedTxVoter %s", txOut.InHash)
	}

	return nil
}

func IsPeriodLastBlock(ctx cosmos.Context, blocksPerPeriod uint64) bool {
	return (uint64)(ctx.BlockHeight())%blocksPerPeriod == 0
}

// CalculateGasFeeDistribution calculates the distribution of gas fees between Reserve, Maya Fund, and Maya Auto Buyer
func CalculateGasFeeDistribution(gas common.Coin, mgr Manager) (common.Coin, common.Coin, common.Coin) {
	version := mgr.GetVersion()
	if version.GTE(semver.MustParse("1.127.0")) {
		return CalculateGasFeeDistributionV127(gas, mgr)
	}
	return CalculateGasFeeDistributionV1(gas, mgr)
}

// CalculateGasFeeDistributionV127 - gasFee = 89%, Maya Fund = 10%, Maya Auto Buyer = 1%
func CalculateGasFeeDistributionV127(gas common.Coin, mgr Manager) (common.Coin, common.Coin, common.Coin) {
	mayaFundPerc := mgr.GetConstants().GetInt64Value(constants.MayaFundPerc)
	mayaAutoBuyerPerc := mgr.GetConstants().GetInt64Value(constants.MayaAutoBuyerPerc)

	mayaFundAmt := gas.Amount.MulUint64(uint64(mayaFundPerc)).Quo(cosmos.NewUint(100))
	mayaAutoBuyerAmt := gas.Amount.MulUint64(uint64(mayaAutoBuyerPerc)).Quo(cosmos.NewUint(100))

	gas.Amount = gas.Amount.Sub(mayaFundAmt).Sub(mayaAutoBuyerAmt)
	mayaFund := common.NewCoin(gas.Asset, mayaFundAmt)
	mayaAutoBuyer := common.NewCoin(gas.Asset, mayaAutoBuyerAmt)

	return gas, mayaFund, mayaAutoBuyer
}

func removeBondAddress(ctx cosmos.Context, mgr Manager, address common.Address) error {
	liquidityPools := GetLiquidityPools(mgr.GetVersion())
	liquidityProviders, err := mgr.Keeper().GetLiquidityProviderByAssets(ctx, liquidityPools, address)
	if err != nil {
		return ErrInternal(err, "fail to get lps in whitelisted pools")
	}

	// trunk-ignore(golangci-lint/staticcheck)
	liquidityProviders.SetNodeAccount(nil)
	mgr.Keeper().SetLiquidityProviders(ctx, liquidityProviders)

	return nil
}

func calcLiquidityInCacao(ctx cosmos.Context, mgr Manager, asset common.Asset, units cosmos.Uint) (cosmos.Uint, error) {
	pool, err := mgr.Keeper().GetPool(ctx, asset)
	if err != nil {
		return cosmos.ZeroUint(), err
	}

	if pool.LPUnits.LT(units) {
		return cosmos.ZeroUint(), fmt.Errorf("pool doesn't have enough LP units")
	}

	liquidity := common.GetSafeShare(units, pool.LPUnits, pool.BalanceCacao)
	liquidity = liquidity.Add(pool.AssetValueInRune(common.GetSafeShare(units, pool.LPUnits, pool.BalanceAsset)))
	return liquidity, nil
}

// TODO: remove on hardfork
func getSlipFeeAddedBasisPoints_deprecated(ctx cosmos.Context, mgr Manager) uint64 {
	slipFeeAddedBasisPoints := mgr.Keeper().GetConfigInt64(ctx, constants.SlipFeeAddedBasisPoints)
	if slipFeeAddedBasisPoints < 0 {
		return 0
	}
	return uint64(slipFeeAddedBasisPoints)
}

func getL1SlipMinBps(ctx cosmos.Context, mgr Manager) uint64 {
	l1SlipMinBps := mgr.Keeper().GetConfigInt64(ctx, constants.L1SlipMinBps)
	if l1SlipMinBps < 0 {
		return 0
	}
	return uint64(l1SlipMinBps)
}

func getStreamingSwapMinBPFee(ctx cosmos.Context, mgr Manager) uint64 {
	streamingSwapMinBPFee := mgr.Keeper().GetConfigInt64(ctx, constants.StreamingSwapMinBPFee)
	if streamingSwapMinBPFee < 0 {
		return 0
	}
	return uint64(streamingSwapMinBPFee)
}

func getTradeAccountsSlipMinBps(ctx cosmos.Context, mgr Manager) uint64 {
	tradeAccountsSlipMinBps := mgr.Keeper().GetConfigInt64(ctx, constants.TradeAccountsSlipMinBps)
	if tradeAccountsSlipMinBps < 0 {
		return 0
	}
	return uint64(tradeAccountsSlipMinBps)
}

func calculateMinAddedSwapFeeBps(ctx cosmos.Context, mgr Manager, isStreaming bool, isDoubleSwap bool, isTradeAccountsSwap bool) uint64 {
	totalFeeBps := getL1SlipMinBps(ctx, mgr)

	// replace the slip fee basis points with the trade accounts slip min bps
	if isTradeAccountsSwap {
		totalFeeBps = getTradeAccountsSlipMinBps(ctx, mgr)
	}

	if isStreaming {
		totalFeeBps += getStreamingSwapMinBPFee(ctx, mgr)
	}

	if isDoubleSwap {
		totalFeeBps *= 2
	}

	return totalFeeBps
}

func isTradeAccountsSwap(source common.Asset, target common.Asset) bool {
	if source.IsEmpty() || target.IsEmpty() {
		return false
	}

	return source.IsTradeAsset() || target.IsTradeAsset()
}

func isDoubleSwap(source common.Asset, target common.Asset) bool {
	if source.IsEmpty() || target.IsEmpty() {
		return false
	}

	return !source.IsNativeBase() && !target.IsNativeBase()
}

func IsModuleAccAddress(keeper keeper.Keeper, accAddr cosmos.AccAddress) bool {
	version := keeper.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.136.0")):
		return isModuleAccAddressV136(keeper, accAddr)
	case version.GTE(semver.MustParse("1.127.0")):
		return isModuleAccAddressV127(keeper, accAddr)
	case version.GTE(semver.MustParse("1.118.0")):
		return isModuleAccAddressV118(keeper, accAddr)
	case version.GTE(semver.MustParse("1.112.0")):
		return isModuleAccAddressV112(keeper, accAddr)
	case version.GTE(semver.MustParse("1.110.0")):
		return isModuleAccAddressV110(keeper, accAddr)
	default:
		return false
	}
}

func isModuleAccAddressV136(keeper keeper.Keeper, accAddr cosmos.AccAddress) bool {
	return isModuleAccAddressV127(keeper, accAddr) ||
		accAddr.Equals(keeper.GetModuleAccAddress(POLReserveName))
}

func isModuleAccAddressV127(keeper keeper.Keeper, accAddr cosmos.AccAddress) bool {
	return accAddr.Equals(keeper.GetModuleAccAddress(AsgardName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(BondName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(ReserveName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(ModuleName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(MayaFund)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(CACAOPoolName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(AffiliateCollectorName)) ||
		accAddr.Equals(keeper.GetModuleAccAddress(MayaAutoBuyerName))
}

func NewSimpleSwapMemo(ctx cosmos.Context, mgr Manager, targetAsset common.Asset, destination common.Address, limit cosmos.Uint, affiliate string) string {
	if affiliate == "" {
		return fmt.Sprintf("=:%s:%s:%s", targetAsset, destination, limit.String())
	} else {
		return fmt.Sprintf("=:%s:%s:%s:%s", targetAsset, destination, limit.String(), affiliate)
	}
}

// willSwapOutputExceedLimitAndFees returns true if the swap output will exceed the
// limit (if provided) + the outbound fee on the destination chain
func willSwapOutputExceedLimitAndFees(ctx cosmos.Context, mgr Manager, msg MsgSwap) (willSucceed bool, reason string) {
	version := mgr.Keeper().GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.127.0")): // zoly/tc/GasRate-in-gas_rate_units
		return willSwapOutputExceedLimitAndFeesV127(ctx, mgr, msg)
	default:
		return willSwapOutputExceedLimitAndFeesV1(ctx, mgr, msg)
	}
}

func willSwapOutputExceedLimitAndFeesV127(ctx cosmos.Context, mgr Manager, msg MsgSwap) (willSucceed bool, reason string) {
	swapper, err := GetSwapper(mgr.GetVersion())
	if err != nil {
		panic(err)
	}

	source := msg.Tx.Coins[0]
	target := common.NewCoin(msg.TargetAsset, msg.TradeTarget)

	var emit cosmos.Uint
	var sourcePool, targetPool Pool
	switch {
	case !source.Asset.IsNativeBase() && !target.Asset.IsNativeBase():
		sourcePool, err = mgr.Keeper().GetPool(ctx, source.Asset.GetLayer1Asset())
		if err != nil {
			return false, err.Error()
		}
		targetPool, err = mgr.Keeper().GetPool(ctx, target.Asset.GetLayer1Asset())
		if err != nil {
			return false, err.Error()
		}
		emit = swapper.CalcAssetEmission(sourcePool.BalanceAsset, source.Amount, sourcePool.BalanceCacao)
		emit = swapper.CalcAssetEmission(targetPool.BalanceCacao, emit, targetPool.BalanceAsset)
	case source.Asset.IsNativeBase():
		sourcePool, err = mgr.Keeper().GetPool(ctx, target.Asset.GetLayer1Asset())
		if err != nil {
			return false, err.Error()
		}
		emit = swapper.CalcAssetEmission(sourcePool.BalanceCacao, source.Amount, sourcePool.BalanceAsset)
	case target.Asset.IsNativeBase():
		targetPool, err = mgr.Keeper().GetPool(ctx, source.Asset.GetLayer1Asset())
		if err != nil {
			return false, err.Error()
		}
		emit = swapper.CalcAssetEmission(targetPool.BalanceAsset, source.Amount, targetPool.BalanceCacao)
	}

	// Check that the swap will emit more than the limit amount + outbound fee
	transactionFeeAsset := cosmos.ZeroUint()
	if !msg.TargetAsset.IsNative() {
		transactionFeeAsset, err = mgr.GasMgr().GetAssetOutboundFee(ctx, msg.TargetAsset, false)
		if err != nil {
			return false, err.Error()
		}
	}
	emitExceedFee := emit.GT(target.Amount.Add(transactionFeeAsset))
	if !emitExceedFee {
		reason = fmt.Sprintf("swap output is less than transaction fee, source amount: %s, source asset: %s, target asset: %s, emit: %s, transaction fee in target asset: %s",
			source.Amount, source.Asset, target.Asset, emit, transactionFeeAsset)
	}
	return emitExceedFee, reason
}

func getMaxSwapQuantity(ctx cosmos.Context, mgr Manager, sourceAsset, targetAsset common.Asset, swp StreamingSwap) (uint64, error) {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.124.0")):
		return getMaxSwapQuantityV124(ctx, mgr, sourceAsset, targetAsset, swp)
	case version.GTE(semver.MustParse("1.110.0")):
		return getMaxSwapQuantityV110(ctx, mgr, sourceAsset, targetAsset, swp)
	default:
		return 0, errBadVersion
	}
}

func getMaxSwapQuantityV124(ctx cosmos.Context, mgr Manager, sourceAsset, targetAsset common.Asset, swp StreamingSwap) (uint64, error) {
	if swp.Interval == 0 {
		return 0, nil
	}
	// collect pools involved in this swap
	var pools Pools
	totalCacaoDepth := cosmos.ZeroUint()
	for _, asset := range []common.Asset{sourceAsset, targetAsset} {
		if asset.IsNativeBase() {
			continue
		}

		pool, err := mgr.Keeper().GetPool(ctx, asset.GetLayer1Asset())
		if err != nil {
			ctx.Logger().Error("fail to fetch pool", "error", err)
			return 0, err
		}
		pools = append(pools, pool)
		totalCacaoDepth = totalCacaoDepth.Add(pool.BalanceCacao)
	}
	if len(pools) == 0 {
		return 0, fmt.Errorf("dev error: no pools selected during a streaming swap")
	}
	var virtualDepth cosmos.Uint
	switch len(pools) {
	case 1:
		// single swap, virtual depth is the same size as the single pool
		virtualDepth = totalCacaoDepth
	case 2:
		// double swap, dynamically calculate a virtual pool that is between the
		// depth of pool1 and pool2. This calculation should result in a
		// consistent swap fee (in bps) no matter the depth of the pools. The
		// larger the difference between the pools, the more the virtual pool
		// skews towards the smaller pool. This results in less rewards given
		// to the larger pool, and more rewards given to the smaller pool.

		// (2*r1*r2) / (r1+r2)
		r1 := pools[0].BalanceCacao
		r2 := pools[1].BalanceCacao
		num := r1.Mul(r2).MulUint64(2)
		denom := r1.Add(r2)
		if denom.IsZero() {
			return 0, fmt.Errorf("dev error: both pools have no rune balance")
		}
		virtualDepth = num.Quo(denom)
	default:
		return 0, fmt.Errorf("dev error: unsupported number of pools in a streaming swap: %d", len(pools))
	}
	if !sourceAsset.IsNativeBase() {
		// since the inbound asset is not rune, the virtual depth needs to be
		// recalculated to be the asset side
		virtualDepth = common.GetUncappedShare(virtualDepth, pools[0].BalanceCacao, pools[0].BalanceAsset)
	}

	// isStreaming is true. It is already calculated before
	isTradeAccountsSwap := isTradeAccountsSwap(sourceAsset, targetAsset)
	isDoubleSwap := isDoubleSwap(sourceAsset, targetAsset)
	minBP := calculateMinAddedSwapFeeBps(ctx, mgr, true, isDoubleSwap, isTradeAccountsSwap) * uint64(constants.StreamingSwapMinBPFeeMulti)
	if minBP == 0 {
		return 0, fmt.Errorf("streaming swaps are not allowed with a min BP of zero")
	}
	// constants.StreamingSwapMinBPFee is in 10k basis point x 10, so we add an
	// addition zero here (_0)
	minSize := common.GetSafeShare(cosmos.SafeUintFromInt64(int64(minBP)), cosmos.SafeUintFromInt64(10_000*constants.StreamingSwapMinBPFeeMulti), virtualDepth)
	if minSize.IsZero() {
		return 1, nil
	}
	maxSwapQuantity := swp.Deposit.Quo(minSize)

	// make sure maxSwapQuantity doesn't infringe on max length that a
	// streaming swap can exist
	var maxLength int64
	if sourceAsset.IsNative() && targetAsset.IsNative() {
		maxLength = mgr.Keeper().GetConfigInt64(ctx, constants.StreamingSwapMaxLengthNative)
	} else {
		maxLength = mgr.Keeper().GetConfigInt64(ctx, constants.StreamingSwapMaxLength)
	}
	maxSwapInMaxLength := uint64(maxLength) / swp.Interval
	if maxSwapQuantity.GT(cosmos.NewUint(maxSwapInMaxLength)) {
		return maxSwapInMaxLength, nil
	}

	// sanity check that max swap quantity is not zero
	if maxSwapQuantity.IsZero() {
		return 1, nil
	}

	return maxSwapQuantity.Uint64(), nil
}

// unrefundableCoinCleanup - update the accounting for a failed outbound of toi.Coin
// native rune: send to the reserve
// native coin besides rune: burn
// non-native coin: donate to its pool
func unrefundableCoinCleanup(ctx cosmos.Context, mgr Manager, toi TxOutItem, burnReason string) {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.123.0")):
		unrefundableCoinCleanupV123(ctx, mgr, toi, burnReason)
	default:
		unrefundableCoinCleanupV122(ctx, mgr, toi, burnReason)
	}
}

func unrefundableCoinCleanupV123(ctx cosmos.Context, mgr Manager, toi TxOutItem, burnReason string) {
	coin := toi.Coin

	if coin.Asset.IsTradeAsset() {
		return
	}

	sourceModuleName := toi.GetModuleName() // Ensure that non-"".

	// For context in emitted events, retrieve the original transaction that prompted the cleanup.
	// If there is no retrievable transaction, leave those fields empty.
	voter, err := mgr.Keeper().GetObservedTxInVoter(ctx, toi.InHash)
	if err != nil {
		ctx.Logger().Error("fail to get observed tx in", "error", err, "hash", toi.InHash.String())
		return
	}
	tx := voter.Tx.Tx
	// For emitted events' amounts (such as EventDonate), replace the Coins with the coin being cleaned up.
	tx.Coins = common.NewCoins(toi.Coin)

	// Select course of action according to coin type:
	// External coin, native coin which isn't CACAO, or native CACAO (not from the Reserve).
	switch {
	case !coin.Asset.IsNative():
		// If unable to refund external-chain coins, add them to their pools
		// (so they aren't left in the vaults with no reflection in the pools).
		// Failed-refund external coins have earlier been established to have existing pools with non-zero BalanceCacao.

		ctx.Logger().Error("fail to refund non-native tx, leaving coins in vault", "toi.InHash", toi.InHash, "toi.Coin", toi.Coin)
		return
	case sourceModuleName != ReserveName:
		// If unable to refund MAYA.CACAO, send it to the Reserve.
		err := mgr.Keeper().SendFromModuleToModule(ctx, sourceModuleName, ReserveName, common.NewCoins(coin))
		if err != nil {
			ctx.Logger().Error("fail to send native coin to Reserve during cleanup", "error", err)
			return
		}

		reserveContributor := NewReserveContributor(tx.FromAddress, coin.Amount)
		reserveEvent := NewEventReserve(reserveContributor, tx)
		if err := mgr.EventMgr().EmitEvent(ctx, reserveEvent); err != nil {
			ctx.Logger().Error("fail to emit reserve event", "error", err)
		}
	default:
		// If not satisfying the other conditions this coin should be a native coin in the Reserve,
		// so leave it there.
	}
}

// atTVLCap - returns bool on if we've hit the TVL hard cap. Coins passed in
// are included in the calculation
func atTVLCap(ctx cosmos.Context, coins common.Coins, mgr Manager) bool {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.127.0")):
		return atTVLCapV127(ctx, coins, mgr)
	case version.GTE(semver.MustParse("1.110.0")):
		return atTVLCapV110(ctx, coins, mgr)
	default:
		return false
	}
}

func atTVLCapV127(ctx cosmos.Context, coins common.Coins, mgr Manager) bool {
	vaults, err := mgr.Keeper().GetAsgardVaults(ctx)
	if err != nil {
		ctx.Logger().Error("fail to get vaults for atTVLCap", "error", err)
		return true
	}

	// coins must be copied to a new variable to avoid modifying the original
	coins = coins.Copy()
	for _, vault := range vaults {
		if vault.IsAsgard() && (vault.IsActive() || vault.IsRetiring()) {
			coins = coins.Adds_deprecated(vault.Coins)
		}
	}

	cacaoCoin := coins.GetCoin(common.BaseAsset())
	totalCacaoValue := cacaoCoin.Amount
	for _, coin := range coins {
		if coin.IsEmpty() {
			continue
		}
		asset := coin.Asset
		// while asgard vaults don't contain native assets, the `coins`
		// parameter might
		if asset.IsSyntheticAsset() {
			asset = asset.GetLayer1Asset()
		}
		var pool Pool
		pool, err = mgr.Keeper().GetPool(ctx, asset)
		if err != nil {
			ctx.Logger().Error("fail to get pool for atTVLCap", "asset", coin.Asset, "error", err)
			continue
		}
		if !pool.IsAvailable() && !pool.IsStaged() {
			continue
		}
		if pool.BalanceCacao.IsZero() || pool.BalanceAsset.IsZero() {
			continue
		}
		if pool.Asset.IsNative() {
			continue
		}
		totalCacaoValue = totalCacaoValue.Add(pool.AssetValueInRune(coin.Amount))
	}

	// get effectiveSecurity
	nodeAccounts, err := mgr.Keeper().ListActiveValidators(ctx)
	if err != nil {
		ctx.Logger().Error("fail to get validators to calculate TVL cap", "error", err)
		return true
	}
	effectiveSecurity := getEffectiveSecurityBond(ctx, mgr, nodeAccounts)

	if totalCacaoValue.GT(effectiveSecurity) {
		ctx.Logger().Debug("reached TVL cap", "total cacao value", totalCacaoValue.String(), "effective security", effectiveSecurity.String())
		return true
	}
	return false
}

func getPreferredAssetSwapThreshold(ctx cosmos.Context, mgr Manager, preferredAsset common.Asset) cosmos.Uint {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.127.0")): // zoly/tc/GasRate-in-gas_rate_units
		return getPreferredAssetSwapThresholdV127(ctx, mgr, preferredAsset)
	case version.GTE(semver.MustParse("1.118.0")):
		return getPreferredAssetSwapThresholdV118(ctx, mgr, preferredAsset)
	default:
		return getPreferredAssetSwapThresholdV1(ctx, mgr, preferredAsset)
	}
}

func getPreferredAssetSwapThresholdV127(ctx cosmos.Context, mgr Manager, preferredAsset common.Asset) cosmos.Uint {
	// trigger the preferred asset swap if accrued CACAO is greater than the value of
	// PreferredAssetOutboundFeeMultiplier (default = 100) x current outbound fee of preferred asset chain
	if preferredAsset.IsEmpty() || preferredAsset.IsNativeBase() {
		return cosmos.ZeroUint()
	}
	ofCacao, err := mgr.GasMgr().GetAssetOutboundFee(ctx, preferredAsset, true)
	if err != nil {
		ctx.Logger().Error("failed to get outbound fee for preferred asset", "asset", preferredAsset, "error", err)
		return cosmos.ZeroUint()
	}

	multiplier := mgr.Keeper().GetConfigInt64(ctx, constants.PreferredAssetOutboundFeeMultiplier)
	threshold := ofCacao.Mul(cosmos.NewUint(uint64(multiplier)))
	ctx.Logger().Debug("getPreferredAssetSwapThreshold", "preferredAsset", preferredAsset, "ofCacao", ofCacao, "multiplier", multiplier, "threshold", threshold)
	return threshold
}

// addSwapDirect adds the swap directly to the swap queue (no order book) - segmented
// out into its own function to allow easier maintenance of original behavior vs order
// book behavior.
func addSwapDirect(ctx cosmos.Context, mgr Manager, msg MsgSwap) {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.118.0")):
		addSwapDirectV118(ctx, mgr, msg)
	default:
		addSwapDirectV112(ctx, mgr, msg)
	}
}

func addSwapDirectV118(ctx cosmos.Context, mgr Manager, msg MsgSwap) {
	if msg.Tx.Coins.IsEmpty() {
		return
	}
	// Queue the main swap
	if err := mgr.Keeper().SetSwapQueueItem(ctx, msg, 0); err != nil {
		ctx.Logger().Error("fail to add swap to queue", "error", err)
	}
}

////////////////////////////////////////////////////////////////////////////////////////
// Native Asset Gas
////////////////////////////////////////////////////////////////////////////////////////

func calculateNativeAssetGas(ctx cosmos.Context, mgr Manager, asset common.Asset) (cosmos.Uint, error) {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.127.0")): // zoly/tc/GasRate-in-gas_rate_units
		return calculateNativeAssetGasV127(ctx, mgr, asset)
	default:
		return calculateNativeAssetGasV1(ctx, mgr, asset)
	}
}

func calculateNativeAssetGasV127(ctx cosmos.Context, mgr Manager, asset common.Asset) (cosmos.Uint, error) {
	nativeFee := mgr.Keeper().GetNativeTxFee(ctx)

	// Disable native asset gas fee for invalid or unavailable pool asset
	pool, err := mgr.Keeper().GetPool(ctx, asset.GetLayer1Asset())
	if err != nil {
		return cosmos.ZeroUint(), fmt.Errorf("fail to get pool: %w", err)
	}
	if pool.BalanceCacao.IsZero() || pool.BalanceAsset.IsZero() || !pool.IsAvailable() {
		return cosmos.ZeroUint(), fmt.Errorf("pool %s cannot provide native gas (unavailable or empty)", pool.Asset)
	}

	feeInAsset, err := pool.AssetRequiredForCacaoOut(nativeFee)
	if err != nil {
		return cosmos.ZeroUint(), fmt.Errorf("fail to determine native asset gas fee: %w", err)
	}
	if feeInAsset.IsZero() {
		return cosmos.ZeroUint(), fmt.Errorf("fail to calculate native asset gas fee, BalanceCacao: %s, BalanceAsset: %s, asset: %s", pool.BalanceCacao, pool.BalanceAsset, pool.Asset)
	}

	emit := pool.CacaoDisbursementForAssetAdd(feeInAsset)

	ctx.Logger().Info("calculated native asset gas fee", "value", feeInAsset, "asset", pool.Asset)

	// The maximum acceptable discrepancy is the CACAO value of one smallest asset unit.
	// Uses ceil(BalanceCacao / BalanceAsset) to avoid zero when BalanceAsset > BalanceCacao.
	// This represents the maximum possible rounding (quantization) error.
	maxDiff := pool.BalanceCacao.Add(pool.BalanceAsset.Sub(cosmos.OneUint())).Quo(pool.BalanceAsset)

	// Calculate the absolute difference between target fee and emitted fee
	var diff cosmos.Uint
	if nativeFee.GTE(emit) {
		diff = nativeFee.Sub(emit)
	} else {
		diff = emit.Sub(nativeFee)
	}

	// If the discrepancy is larger than the value of one asset unit, the calculation is invalid
	if diff.GT(maxDiff) {
		ctx.Logger().Error("calculated native asset gas fee is outside acceptable precision",
			"asset", pool.Asset,
			"target_fee", nativeFee,
			"emitted_fee", emit,
			"fee_in_asset", feeInAsset,
			"discrepancy", diff,
			"max_allowed_discrepancy", maxDiff,
		)
		return cosmos.ZeroUint(), fmt.Errorf("calculated native asset gas fee is outside acceptable precision asset=%s", pool.Asset)
	}

	nativeAssetGasAddedBps := uint64(max(0, mgr.GetConfigInt64(ctx, constants.NativeAssetGasAddedBps)))
	nativeAssetGasAddedBps = min(nativeAssetGasAddedBps, 90000) // sanity cap: max 10x of the normal gas fee
	feeInAssetWithPremium := feeInAsset.MulUint64(nativeAssetGasAddedBps + 10000).QuoUint64(10000)

	const maxNativeGasAssetFractionDenominator = 1000 // cap gas swaps at 0.1% of pool asset depth
	if feeInAssetWithPremium.MulUint64(maxNativeGasAssetFractionDenominator).GT(pool.BalanceAsset) {
		ctx.Logger().Error("pool too shallow for native gas",
			"asset", pool.Asset,
			"base_fee", feeInAsset,
			"fee_with_premium", feeInAssetWithPremium,
			"asset_depth", pool.BalanceAsset,
		)
		return cosmos.ZeroUint(), fmt.Errorf("native gas request %s %s exceeds 0.1%% of pool asset depth %s", feeInAssetWithPremium, pool.Asset, pool.BalanceAsset)
	}

	ctx.Logger().Info("calculated native asset gas fee", "base_fee", feeInAsset, "fee_with_premium", feeInAssetWithPremium, "asset", pool.Asset)

	return feeInAssetWithPremium, nil
}

func fetchCosmosGasCoins(ctx cosmos.Context, mgr Manager, coins cosmos.Coins) (gas common.Coin, err error) {
	nativeAssetGasEnabled := mgr.GetConfigInt64(ctx, constants.NativeAssetGasEnabled)
	if nativeAssetGasEnabled <= 0 {
		err = errors.New("native asset gas is disabled")
		return
	}
	for _, cosmosCoin := range coins {
		// convert to common.Coin
		var asset common.Asset
		asset, err = common.NewAsset(strings.ToUpper(cosmosCoin.Denom))
		if err != nil {
			return common.NoCoin, err
		}
		commonCoin := common.NewCoin(asset, cosmos.NewUintFromBigInt(cosmosCoin.Amount.BigInt()))
		// skip cacao
		if !commonCoin.IsNative() || commonCoin.Asset.IsNativeBase() {
			continue
		}
		var nativeAssetGas cosmos.Uint
		nativeAssetGas, err = calculateNativeAssetGas(ctx, mgr, commonCoin.Asset)
		if err != nil || nativeAssetGas.IsZero() {
			if err == nil {
				err = errors.New("native asset gas fee can't be zero")
			}
			ctx.Logger().Error("fail to get native asset gas fee for", "asset", commonCoin.Asset, "error", err)
			continue
		}
		// we found the coin to pay fee
		gas = common.NewCoin(commonCoin.Asset, nativeAssetGas)
		break
	}
	if gas.IsEmpty() {
		err = errors.New("fail to find coins to pay fee")
	}
	return
}

func fetchGasCoins(ctx cosmos.Context, mgr Manager, coins common.Coins) (gas common.Coin, err error) {
	nativeAssetGasEnabled := mgr.GetConfigInt64(ctx, constants.NativeAssetGasEnabled)
	if nativeAssetGasEnabled <= 0 {
		err = errors.New("native asset gas is disabled")
		return
	}
	for _, commonCoin := range coins {
		// skip cacao
		if !commonCoin.IsNative() || commonCoin.Asset.IsNativeBase() {
			continue
		}
		// fetch native asset gas fee, skip if not set
		var nativeAssetGas cosmos.Uint
		nativeAssetGas, err = calculateNativeAssetGas(ctx, mgr, commonCoin.Asset)
		if err != nil || nativeAssetGas.IsZero() {
			if err == nil {
				err = errors.New("native asset gas fee can't be zero")
			}
			ctx.Logger().Error("fail to get native asset gas fee for", "asset", commonCoin.Asset, "error", err)
			continue
		}
		// we found the coin to pay fee
		gas = common.NewCoin(commonCoin.Asset, nativeAssetGas)
		break
	}
	if gas.IsEmpty() {
		err = errors.New("fail to find coins to pay fee")
	}
	return
}

func swapGas(ctx cosmos.Context, mgr Manager, from common.Address, gas common.Coin) (common.Coin, error) {
	swapper, err := GetSwapper(mgr.GetVersion())
	if err != nil {
		return common.Coin{}, fmt.Errorf("fail to get swapper: %w", err)
	}

	hash := tmtypes.Tx(ctx.TxBytes()).Hash()
	var txID common.TxID
	txID, err = common.NewTxID(fmt.Sprintf("%X", hash))
	if err != nil {
		return common.Coin{}, fmt.Errorf("fail to get tx hash: %w", err)
	}
	// we swap native non-cacao to cacao in the same account so to == from
	tx := common.NewTx(txID, from, from, common.Coins{gas}, common.Gas{}, "")
	tx.Chain = common.BASEChain
	var emit cosmos.Uint
	emit, _, err = swapper.Swap(ctx, mgr.Keeper(), tx, common.BaseNative, common.NoopAddress, cosmos.ZeroUint(), "", "", nil, StreamingSwap{}, cosmos.ZeroUint(), 0, mgr)
	if err != nil {
		return common.Coin{}, err
	}
	swappedGas := common.NewCoin(common.BaseNative, emit)
	return swappedGas, nil
}

////////////////////////////////////////////////////////////////////////////////////////
// CACAOPool and POL
////////////////////////////////////////////////////////////////////////////////////////

// cacaoPoolValue is the CACAO in the cacaopool module.
func cacaoPoolValue(ctx cosmos.Context, mgr Manager) (cosmos.Uint, error) {
	return mgr.Keeper().GetRuneBalanceOfModule(ctx, CACAOPoolName), nil
}

// nativeOutboundTxID produces a deterministic-but-unique BlankTxID-style txid for native outbounds.
// The resulting TxID is unique only within the context of the given toi.InHash, not globally unique.
// The hash is all zeroes except for the trailing hex nibble which is set to the current
// length of voter.OutTxs for the specific InHash.
func nativeOutboundTxID(ctx cosmos.Context, k keeper.Keeper, toi TxOutItem) (common.TxID, error) {
	count := 0
	if !toi.InHash.IsEmpty() && !toi.InHash.Equals(common.BlankTxID) {
		if voter, err := k.GetObservedTxInVoter(ctx, toi.InHash); err == nil {
			count = len(voter.OutTxs)
		}
	}

	idStr := fmt.Sprintf("%064X", count)
	id, err := common.NewTxID(idStr)
	if err != nil {
		return common.BlankTxID, fmt.Errorf("invalid native outbound tx id: %w", err)
	}
	ctx.Logger().Info("native outbound tx id", "in_hash", toi.InHash, "outbound_count", count, "tx_id", id)
	return id, nil
}

////////////////////////////////////////////////////////////////////////////////////////
// Memo Limit Helpers
////////////////////////////////////////////////////////////////////////////////////////

// memoSuffix extracts the outbound memo suffix (data after the first '|') from
// the provided memo, or returns an empty string when none is present.
func memoSuffix(memo string) string {
	parts := strings.SplitN(memo, "|", 2)
	if len(parts) == 2 {
		return parts[1]
	}
	return ""
}

// trimMemoToChainLimit ensures the memo fits within the chain-specific limit.
// When trimming is required, it prefers trimming the suffix (after '|')
// and leaves the base memo intact when possible.
func trimMemoToChainLimit(memo string, chain common.Chain, dest common.Address) (string, bool) {
	limit := chain.MaxMemoLength(dest)
	memoBytes := []byte(memo)
	if len(memoBytes) <= limit {
		return memo, false
	}

	parts := strings.SplitN(memo, "|", 2)
	if len(parts) == 2 {
		base := parts[0]
		baseBytes := []byte(base)
		// If the base itself exceeds the limit, fall back to hard truncation.
		if len(baseBytes) >= limit {
			return string(baseBytes[:limit]), true
		}

		maxSuffixBytes := limit - len(baseBytes) - 1 // account for the pipe
		if maxSuffixBytes < 0 {
			return string(memoBytes[:limit]), true
		}

		suffixBytes := []byte(parts[1])
		if len(suffixBytes) > maxSuffixBytes {
			suffixBytes = suffixBytes[:maxSuffixBytes]
		}
		return base + "|" + string(suffixBytes), true
	}

	return string(memoBytes[:limit]), true
}

// isVaultSelfSendV136 reports whether an observed vault transaction sends to
// its own address, in which case the vault balance is left unchanged. SOL
// addresses compare exactly: base58 is case sensitive, so a case variant of
// the vault address is a different account. Other chains keep the
// case-insensitive Address.Equals.
func isVaultSelfSendV136(tx common.Tx) bool {
	if tx.Chain.Equals(common.SOLChain) {
		return tx.FromAddress.String() == tx.ToAddress.String()
	}
	return tx.FromAddress.Equals(tx.ToAddress)
}

// outboundMemoBaseExceedsLimit reports whether the memo base (the part before
// the first '|') alone exceeds the chain-specific memo limit, so that
// trimMemoToChainLimitV136 would have to cut it. The limit is the outbound
// limit for dest under the given network version and the
// ZECSaplingOutputsDisabled switch (common.Chain.MaxOutboundMemoLengthV1355).
func outboundMemoBaseExceedsLimit(memo string, chain common.Chain, dest common.Address, version semver.Version, zecSaplingOutputsDisabled bool) bool {
	base := strings.SplitN(memo, "|", 2)[0]
	return len([]byte(base)) > chain.MaxOutboundMemoLengthV1355(dest, version, zecSaplingOutputsDisabled)
}

// trimMemoToChainLimitV136 is trimMemoToChainLimit with the outbound limit for
// dest under the given network version and the ZECSaplingOutputsDisabled
// switch. Its callers run from 1.136.0 only.
func trimMemoToChainLimitV136(memo string, chain common.Chain, dest common.Address, version semver.Version, zecSaplingOutputsDisabled bool) (string, bool) {
	limit := chain.MaxOutboundMemoLengthV1355(dest, version, zecSaplingOutputsDisabled)
	memoBytes := []byte(memo)
	if len(memoBytes) <= limit {
		return memo, false
	}
	parts := strings.SplitN(memo, "|", 2)
	if len(parts) == 2 {
		baseBytes := []byte(parts[0])
		if len(baseBytes) >= limit {
			return string(baseBytes[:limit]), true
		}
		maxSuffixBytes := limit - len(baseBytes) - 1
		if maxSuffixBytes < 0 {
			return string(memoBytes[:limit]), true
		}
		suffixBytes := []byte(parts[1])
		if len(suffixBytes) > maxSuffixBytes {
			suffixBytes = suffixBytes[:maxSuffixBytes]
		}
		return parts[0] + "|" + string(suffixBytes), true
	}
	return string(memoBytes[:limit]), true
}

// validateOutboundMemoLengthV136 is validateOutboundMemoLength with the
// outbound limit for the destination under the given network version and the
// ZECSaplingOutputsDisabled switch. Its callers run from 1.136.0 only.
func validateOutboundMemoLengthV136(msg cosmos.Msg, tx ObservedTx, version semver.Version, zecSaplingOutputsDisabled bool) error {
	chain, addr := outboundChainForMsg(msg)
	if chain.IsEmpty() {
		return nil
	}
	memo := outboundMemo(tx.Tx.ID, tx.Tx.Memo)
	memoLen := len([]byte(memo))
	limit := chain.MaxOutboundMemoLengthV1355(addr, version, zecSaplingOutputsDisabled)
	if memoLen > limit {
		return fmt.Errorf("outbound memo length %d exceeds %s max %d", memoLen, chain, limit)
	}
	return nil
}

// validateOutboundMemoLength ensures the final outbound memo (OUT:<hash> plus
// any inbound suffix) will fit on all destination chains.
// Returns an error when the memo is too long for any chain.
func validateOutboundMemoLength(msg cosmos.Msg, tx ObservedTx) error {
	chain, addr := outboundChainForMsg(msg)
	if chain.IsEmpty() {
		return nil
	}
	memo := outboundMemo(tx.Tx.ID, tx.Tx.Memo)
	memoLen := len([]byte(memo))
	limit := chain.MaxMemoLength(addr)
	if memoLen > limit {
		return fmt.Errorf("outbound memo length %d exceeds %s max %d", memoLen, chain, limit)
	}
	return nil
}

// helpers
//
// outboundChainForMsg returns the single destination chain an inbound message
// may emit outbound transactions on, for memo-length validation.
// Returns BASEChain when there is no external-chain outbound.
func outboundChainForMsg(msg cosmos.Msg) (destChain common.Chain, destAddress common.Address) {
	switch m := msg.(type) {
	case *MsgSwap:
		return m.TargetAsset.GetChain(), m.Destination
	case *MsgWithdrawLiquidity:
		// Symm withdraw
		if m.WithdrawalAsset.IsEmpty() {
			return m.Asset.GetChain(), m.WithdrawAddress
		}
		// Asset-only asymm withdraw
		if !m.WithdrawalAsset.IsEmpty() && !m.WithdrawalAsset.IsBase() {
			return m.WithdrawalAsset.GetChain(), m.WithdrawAddress
		}
	case *MsgTradeAccountWithdrawal:
		return m.Asset.GetChain(), m.AssetAddress
	}
	return common.BASEChain, common.NoAddress
}

// outboundMemo builds the outbound memo for an inbound hash, preserving any
// suffix carried on the inbound memo.
func outboundMemo(inHash common.TxID, inboundMemo string) string {
	base := NewOutboundMemo(inHash).String()
	if suffix := memoSuffix(inboundMemo); suffix != "" {
		return fmt.Sprintf("%s|%s", base, suffix)
	}
	return base
}
