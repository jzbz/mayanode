package mayachain

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/armon/go-metrics"
	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/telemetry"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

// TxOutStorageVCUR is going to manage all the outgoing tx
type TxOutStorageVCUR struct {
	keeper        keeper.Keeper
	constAccessor constants.ConstantValues
	eventMgr      EventManager
	gasManager    GasManager
}

// newTxOutStorageVCUR will create a new instance of TxOutStore.
func newTxOutStorageVCUR(keeper keeper.Keeper, constAccessor constants.ConstantValues, eventMgr EventManager, gasManager GasManager) *TxOutStorageVCUR {
	return &TxOutStorageVCUR{
		keeper:        keeper,
		eventMgr:      eventMgr,
		constAccessor: constAccessor,
		gasManager:    gasManager,
	}
}

func (tos *TxOutStorageVCUR) EndBlock(ctx cosmos.Context, mgr Manager) error {
	// update the max gas for all outbounds in this block. This can be useful
	// if an outbound transaction was scheduled into the future, and the gas
	// for that blockchain changes in that time span. This avoids the need to
	// reschedule the transaction to Asgard, as well as avoids slash point
	// accural on ygg nodes.
	txOut, err := tos.GetBlockOut(ctx)
	if err != nil {
		return err
	}

	maxGasCache := make(map[common.Chain]common.Coin)
	gasRateCache := make(map[common.Chain]int64)

	for i, tx := range txOut.TxArray {
		voter, err := tos.keeper.GetObservedTxInVoter(ctx, tx.InHash)
		if err != nil {
			ctx.Logger().Error("fail to get observe tx in voter", "error", err)
			continue
		}

		// if the outbound height exists and is in the past, then no need to calculate new max gas
		if voter.OutboundHeight > 0 && voter.OutboundHeight < ctx.BlockHeight() {
			continue
		}

		// update max gas, take the larger of the current gas, or the last gas used

		maxGasCoin, okMaxGas := maxGasCache[tx.Chain]
		gasRate, okGasRate := gasRateCache[tx.Chain]
		// update cache if needed
		if !okMaxGas || !okGasRate {
			maxGasCoin, gasRate, _ = mgr.GasMgr().GetGasDetails(ctx, tx.Chain)
			maxGasCache[tx.Chain] = maxGasCoin
			gasRateCache[tx.Chain] = gasRate
		}

		if len(tx.MaxGas) == 0 || (!maxGasCoin.IsEmpty() && !maxGasCoin.Amount.Equal(tx.MaxGas[0].Amount)) {
			txOut.TxArray[i].MaxGas = common.Gas{maxGasCoin}
			// Update MaxGas in ObservedTxVoter action as well
			err := updateTxOutGas(ctx, tos.keeper, tx, common.Gas{maxGasCoin})
			if err != nil {
				ctx.Logger().Error("Failed to update MaxGas of action in ObservedTxVoter", "hash", tx.InHash, "error", err)
			}
		}
		if gasRate > 0 && txOut.TxArray[i].GasRate != gasRate {
			// Equals checks GasRate so update actions GasRate too (before updating in the queue item)
			// for future updates of MaxGas, which must match for matchActionItem in AddOutTx.
			if err := updateTxOutGasRate(ctx, tos.keeper, tx, gasRate); err != nil {
				ctx.Logger().Error("Failed to update GasRate of action in ObservedTxVoter", "hash", tx.InHash, "error", err)
			}
			txOut.TxArray[i].GasRate = gasRate
		}
	}

	if err := tos.keeper.SetTxOut(ctx, txOut); err != nil {
		return fmt.Errorf("fail to save tx out : %w", err)
	}
	return nil
}

// GetBlockOut read the TxOut from kv store
func (tos *TxOutStorageVCUR) GetBlockOut(ctx cosmos.Context) (*TxOut, error) {
	return tos.keeper.GetTxOut(ctx, ctx.BlockHeight())
}

// GetOutboundItems read all the outbound item from kv store
func (tos *TxOutStorageVCUR) GetOutboundItems(ctx cosmos.Context) ([]TxOutItem, error) {
	block, err := tos.keeper.GetTxOut(ctx, ctx.BlockHeight())
	if block == nil {
		return nil, nil
	}
	return block.TxArray, err
}

// GetOutboundItemByToAddress read all the outbound items filter by the given to address
func (tos *TxOutStorageVCUR) GetOutboundItemByToAddress(ctx cosmos.Context, to common.Address) []TxOutItem {
	filterItems := make([]TxOutItem, 0)
	items, _ := tos.GetOutboundItems(ctx)
	for _, item := range items {
		if item.ToAddress.Equals(to) {
			filterItems = append(filterItems, item)
		}
	}
	return filterItems
}

// ClearOutboundItems remove all the tx out items , mostly used for test
func (tos *TxOutStorageVCUR) ClearOutboundItems(ctx cosmos.Context) {
	_ = tos.keeper.ClearTxOut(ctx, ctx.BlockHeight())
}

// When TryAddTxOutItem returns an error, there should be no state changes from it,
// including funds movements or fee events from prepareTxOutItem.
// So, use CacheContext to only commit state changes when cachedTryAddTxOutItem doesn't return an error.
func (tos *TxOutStorageVCUR) TryAddTxOutItem(ctx cosmos.Context, mgr Manager, toi TxOutItem, minOut cosmos.Uint) (bool, error) {
	if toi.ToAddress.IsNoop() {
		return true, nil
	}
	// EVM outbounds to the null address should be dropped and a security event emitted
	if toi.Chain.IsEVM() && toi.ToAddress.Equals(common.EVMNullAddress) {
		ctx.Logger().Error("evm outbound to null address", "txout", toi)
		etx := common.Tx{
			ID:        toi.InHash,
			Chain:     toi.Chain,
			ToAddress: toi.ToAddress,
			Coins:     common.Coins{toi.Coin},
			Gas:       toi.MaxGas,
			Memo:      toi.Memo,
		}
		event := NewEventSecurity(etx, "evm outbound to null address")
		if err := tos.eventMgr.EmitEvent(ctx, event); err != nil {
			ctx.Logger().Error("failed to emit security event", "error", err)
		}
		return true, nil
	}

	cacheCtx, commit := ctx.CacheContext()

	// Deduct affiliate fee from outbound amount
	amount, err := tos.takeAffiliateFee(cacheCtx, mgr, toi)
	if err != nil {
		ctx.Logger().Error("fail to take affiliate fee", "error", err)
	} else if !toi.Coin.Asset.IsTradeAsset() {
		// For Trade Assets do not decrement the affiliate fee here,
		// as the affiliate fee swap will take it from the user's balance after the outbound.
		// (Since Trade Asset Withdraw is done in the MsgSwap internal handler,
		//  not the MsgDeposit external handler.)
		toi.Coin.Amount = amount
	}

	success, err := tos.cachedTryAddTxOutItem(cacheCtx, mgr, toi, minOut)
	if err == nil {
		commit()
		ctx.EventManager().EmitEvents(cacheCtx.EventManager().Events())
	}
	return success, err
}

// takeAffiliateFee - take affiliate fee from outbound amount using the inbound memo.
// should not skim fees for refunds. returns the outbound amount less the affiliate fee(s)
func (tos *TxOutStorageVCUR) takeAffiliateFee(ctx cosmos.Context, mgr Manager, toi TxOutItem) (cosmos.Uint, error) {
	prefix := strings.SplitN(toi.Memo, ":", 2)[0]

	isRagnarok := toi.InHash.Equals(common.BlankTxID)
	isRefund := prefix == constants.MemoPrefixRefund
	isMigrate := prefix == constants.MemoPrefixMigrate

	// no affiliate fee for refunds, migrate or ragnarok txs
	if isRefund || isMigrate || isRagnarok {
		return toi.Coin.Amount, nil
	}

	// Get inbound tx
	inboundVoter, err := tos.keeper.GetObservedTxInVoter(ctx, toi.InHash)
	if err != nil || inboundVoter.Tx.Tx.Memo == "" {
		return toi.Coin.Amount, fmt.Errorf("fail to get observe tx in voter: %w", err)
	}

	// if it is a preferred asset swap, no affliat fees should be taken
	if strings.HasPrefix(inboundVoter.Tx.Tx.Memo, PreferredAssetSwapMemoPrefix) {
		return toi.Coin.Amount, nil
	}

	memo, err := ParseMemoWithMAYANames(ctx, tos.keeper, inboundVoter.Tx.Tx.Memo)
	if err != nil {
		return toi.Coin.Amount, fmt.Errorf("fail to parse memo: %w", err)
	}

	// If the current outbound asset is CACAO and the original target asset is NOT CACAO, we
	// know this is the affiliate fee outbound. In this case we should skip taking an
	// additional fee. For swaps to CACAO the affiliate fee will be paid out as a direct
	// CACAO transfer with no txout manager outbound, so it won't get back to this check.
	if toi.Coin.Asset.IsNativeBase() && !memo.GetAsset().IsNativeBase() {
		return toi.Coin.Amount, nil
	}

	// Only allow outbound affiliate fees for swaps that have an affiliate fee
	if memo.IsType(TxSwap) && len(memo.GetAffiliatesBasisPoints()) > 0 {
		tx := common.Tx{
			ID:          toi.InHash,
			Chain:       toi.Chain,
			FromAddress: inboundVoter.Tx.Tx.FromAddress,
			ToAddress:   toi.ToAddress,
			Coins:       common.Coins{toi.Coin},
			Gas:         common.Gas{common.NewCoin(toi.Chain.GetGasAsset(), cosmos.NewUint(1))},
			Memo:        inboundVoter.Tx.Tx.Memo,
		}

		nodeAccounts, err := mgr.Keeper().ListActiveValidators(ctx)
		if err != nil {
			return toi.Coin.Amount, err
		}
		if len(nodeAccounts) == 0 {
			return toi.Coin.Amount, fmt.Errorf("dev err: no active node accounts")
		}
		signer := nodeAccounts[0].NodeAddress

		totalAffiliateFee, err := skimAffiliateFees(ctx, mgr, tx, signer, inboundVoter.Tx.Tx.Memo)
		if err != nil {
			ctx.Logger().Error("fail to skim affiliate fees", "error", err)
		}
		// Deduct affiliate fee from outbound amount
		toi.Coin.Amount = common.SafeSub(toi.Coin.Amount, totalAffiliateFee)
	}

	return toi.Coin.Amount, nil
}

// TryAddTxOutItem add an outbound tx to block
// return bool indicate whether the transaction had been added successful or not
// return error indicate error
func (tos *TxOutStorageVCUR) cachedTryAddTxOutItem(ctx cosmos.Context, mgr Manager, toi TxOutItem, minOut cosmos.Uint) (bool, error) {
	outputs, totalOutboundFeeCacao, err := tos.prepareTxOutItem(ctx, toi)
	if err != nil {
		return false, fmt.Errorf("fail to prepare outbound tx: %w", err)
	}
	if len(outputs) == 0 {
		return false, ErrNotEnoughToPayFee
	}

	sumOut := cosmos.ZeroUint()
	for _, o := range outputs {
		sumOut = sumOut.Add(o.Coin.Amount)
	}
	if sumOut.LT(minOut) {
		// **NOTE** this error string is utilized by the order book manager to
		// catch the error. DO NOT change this error string without updating
		// the order book manager as well
		return false, fmt.Errorf("outbound amount does not meet requirements (%d/%d)", sumOut.Uint64(), minOut.Uint64())
	}

	// blacklist binance exchange as an outbound destination. This is because
	// the format of BASEChain memos are NOT compatible with the memo
	// requirements of binance inbound transactions.
	blacklist := []string{
		"bnb136ns6lfw4zs5hg4n85vdthaad7hq5m4gtkgf23", // binance CEX address
	}
	for _, b := range blacklist {
		if toi.ToAddress.Equals(common.Address(b)) {
			return false, fmt.Errorf("non-supported outbound address")
		}
	}

	// calculate the single block height to send all of these txout items,
	// using the summed amount
	outboundHeight := ctx.BlockHeight()
	cloutApplied := cosmos.ZeroUint()
	if !toi.Chain.IsBASEChain() && !toi.InHash.IsEmpty() && !toi.InHash.Equals(common.BlankTxID) {
		toi.Memo = outputs[0].Memo
		voter, err := tos.keeper.GetObservedTxInVoter(ctx, toi.InHash)
		if err != nil {
			ctx.Logger().Error("fail to get observe tx in voter", "error", err)
			return false, fmt.Errorf("fail to get observe tx in voter,err:%w", err)
		}

		var targetHeight int64
		targetHeight, cloutApplied, err = tos.CalcTxOutHeight(ctx, mgr.GetVersion(), toi)
		if err != nil {
			ctx.Logger().Error("failed to calc target block height for txout item", "error", err)
		}

		// adjust delay to include streaming swap time since inbound consensus
		if voter.Height > 0 {
			targetHeight = (targetHeight - ctx.BlockHeight()) + voter.Height
		}

		if targetHeight > outboundHeight {
			outboundHeight = targetHeight
		}

		// While each outbound has its own security-appropriate outbound delay,
		// ensure the voter.OutboundHeight reflects the furthest-future scheduled outbound height
		// so as to serve as an estimate of when the entire transaction may be completed.
		if outboundHeight > voter.OutboundHeight {
			voter.OutboundHeight = outboundHeight
			tos.keeper.SetObservedTxInVoter(ctx, voter)
		}
	}

	// add tx to block out
	// sum total output asset
	sumOutput := cosmos.ZeroUint()
	for _, output := range outputs {
		sumOutput = sumOutput.Add(output.Coin.Amount)
	}

	// add tx to block out
	totalCloutShare := cosmos.ZeroUint()
	for i, output := range outputs {
		cloutShare := cosmos.ZeroUint()
		if i < len(outputs)-1 {
			cloutShare = common.GetSafeShare(output.Coin.Amount, sumOutput, cloutApplied)
			totalCloutShare = totalCloutShare.Add(cloutShare)
		} else {
			cloutShare = common.SafeSub(cloutApplied, totalCloutShare) // remainder
		}
		output.CloutSpent = &cloutShare
		if err := tos.addToBlockOut(ctx, mgr, output, outboundHeight); err != nil {
			return false, err
		}
	}

	// Add total outbound fee to the OutboundGasWithheldRune. totalOutboundFeeCacao will be 0 if these are Migration outbounds
	// Don't count outbounds on MAYAChain ($CACAO and Synths)
	if !totalOutboundFeeCacao.IsZero() && !toi.Chain.IsBASEChain() {
		if err := mgr.Keeper().AddToOutboundFeeWithheldCacao(ctx, toi.Coin.Asset, totalOutboundFeeCacao); err != nil {
			ctx.Logger().Error("fail to add to outbound fee withheld cacao", "outbound asset", toi.Coin.Asset, "error", err)
		}
	}

	return true, nil
}

// UnSafeAddTxOutItem - blindly adds a tx out, skipping vault selection, transaction
// fee deduction, etc
func (tos *TxOutStorageVCUR) UnSafeAddTxOutItem(ctx cosmos.Context, mgr Manager, toi TxOutItem, height int64) error {
	if toi.ToAddress.IsNoop() {
		return nil
	}
	return tos.addToBlockOut(ctx, mgr, toi, height)
}

func (tos *TxOutStorageVCUR) discoverOutbounds(ctx cosmos.Context, transactionFeeAmount cosmos.Uint, maxGasCoin common.Coin, toi TxOutItem, vaults Vaults) ([]TxOutItem, cosmos.Uint) {
	vaults = tos.sortOutboundVaults(ctx, toi, maxGasCoin, vaults)
	outputs, toi := tos.allocateOutbounds(transactionFeeAmount, maxGasCoin, toi, vaults, 0)
	return outputs, toi.Coin.Amount
}

// discoverOutboundsWithTokenGasReserve is discoverOutbounds with the
// VaultTokenGasReserve Mimir above zero (from 1.136.0). vaults are net of every
// pending outbound on the chain, and a gas-asset outbound also leaves
// tokenGasReserve x MaxGas in each vault per non-gas token it holds on the
// chain, so the vault can still send those tokens out. If the vaults cannot
// fill the outbound that way, or doing so would split off an output the fee
// deduction would drop, selection runs exactly as with the Mimir off, on
// fallbackVaults: the same vaults net only of pending outbounds of the asset.
func (tos *TxOutStorageVCUR) discoverOutboundsWithTokenGasReserve(ctx cosmos.Context, transactionFeeAmount cosmos.Uint, maxGasCoin common.Coin, toi TxOutItem, vaults, fallbackVaults Vaults, tokenGasReserve int64) ([]TxOutItem, cosmos.Uint) {
	// Only gas-asset outbounds hold back gas for the vault's tokens, and only
	// they are dropped below the dust threshold after the fee.
	reserve, dustThreshold := int64(0), cosmos.ZeroUint()
	if toi.Coin.Asset.Equals(maxGasCoin.Asset) {
		reserve, dustThreshold = tokenGasReserve, toi.Chain.DustThreshold()
	}
	outputs, left := tos.allocateOutbounds(transactionFeeAmount, maxGasCoin, toi, tos.sortOutboundVaults(ctx, toi, maxGasCoin, vaults), reserve)
	if left.Coin.Amount.IsZero() && !tos.hasUnpayableFragment(outputs, transactionFeeAmount, dustThreshold) {
		return outputs, cosmos.ZeroUint()
	}
	// Neither the reserve nor gas committed to queued outbounds of other
	// assets may block an outbound the vaults can pay with the Mimir off, nor
	// split off a fragment the fee deduction would drop.
	return tos.discoverOutbounds(ctx, transactionFeeAmount, maxGasCoin, toi, fallbackVaults)
}

// vaultsNetOfPending returns copies of vaults with the pending outbounds
// deducted, leaving vaults unchanged.
func (tos *TxOutStorageVCUR) vaultsNetOfPending(vaults Vaults, pending []TxOutItem) Vaults {
	result := make(Vaults, len(vaults))
	for i := range vaults {
		result[i] = vaults[i]
		result[i].Coins = vaults[i].Coins.Copy()
		result[i].DeductVaultPendingOutbounds(pending)
	}
	return result
}

// nonGasTokenCount counts the non-gas assets on chain that the vault holds a
// non-zero amount of.
func (tos *TxOutStorageVCUR) nonGasTokenCount(vault Vault, chain common.Chain) uint64 {
	gasAsset := chain.GetGasAsset()
	var count uint64
	for _, coin := range vault.Coins {
		if coin.Asset.GetChain().Equals(chain) && !coin.Asset.Equals(gasAsset) && !coin.Amount.IsZero() {
			count++
		}
	}
	return count
}

// hasUnpayableFragment reports whether any output is too small to survive the
// outbound fee: prepareTxOutItem drops an output with nothing left after the
// fee, and a gas-asset output whose amount after the fee is below the dust
// threshold, after the inbound was already debited.
func (tos *TxOutStorageVCUR) hasUnpayableFragment(outputs []TxOutItem, transactionFeeAmount, dustThreshold cosmos.Uint) bool {
	for _, output := range outputs {
		if output.Coin.Amount.LTE(transactionFeeAmount) || output.Coin.Amount.LT(transactionFeeAmount.Add(dustThreshold)) {
			return true
		}
	}
	return false
}

// sortOutboundVaults orders vaults for an outbound of toi: by how many vaults of
// their size the outbound would need, fewest first, skipping vaults without
// the asset and vaults frozen on the chain.
func (tos *TxOutStorageVCUR) sortOutboundVaults(ctx cosmos.Context, toi TxOutItem, maxGasCoin common.Coin, vaults Vaults) Vaults {
	// When there is more than one vault, sort the vaults by
	// (as an integer) how many vaults of that size
	// would be necessary to fulfill the outbound (smallest number first).
	// Having already been sorted by security, for a given vaults-necessary
	// the lowest security ones will still be ordered first.
	// The greater a vault's vaults-necessary, the less its security would be
	// decreased by taking part in the outbound;
	// also, outbounds from negligible-amount vaults (other than wasting gas) risk creating
	// duplicate txout items of which all but one would be stuck in the outbound queue.
	// Note that for vaults of equal (integer) vaults-necessary, any previous sort order remains.
	if len(vaults) > 1 {
		type VaultsNecessary struct {
			Vault    Vault
			Estimate uint64
		}

		vaultsNecessary := make([]VaultsNecessary, 0)

		for _, vault := range vaults {
			// Avoid a divide-by-zero by ignoring vaults with zero of the asset.
			if vault.GetCoin(toi.Coin.Asset).Amount.IsZero() {
				continue
			}

			// if vault is frozen, don't send more txns to sign, as they may be
			// delayed. Once a txn is skipped here, it will not be rescheduled again.
			if len(vault.Frozen) > 0 {
				chains, err := common.NewChains(vault.Frozen)
				if err != nil {
					ctx.Logger().Error("failed to convert chains", "error", err)
				}
				if chains.Has(maxGasCoin.Asset.GetChain()) {
					continue
				}
			}

			vaultsNecessary = append(vaultsNecessary, VaultsNecessary{
				Vault:    vault,
				Estimate: toi.Coin.Amount.Quo(vault.GetCoin(toi.Coin.Asset).Amount).Uint64(),
			})
		}

		// If more than one vault remains, sort by vaults-necessary ascending.
		if len(vaultsNecessary) > 1 {
			sort.SliceStable(vaultsNecessary, func(i, j int) bool {
				return vaultsNecessary[i].Estimate < vaultsNecessary[j].Estimate
			})
		}

		// Set 'vaults' to the sorted order.
		vaults = make(Vaults, len(vaultsNecessary))
		for i, v := range vaultsNecessary {
			vaults[i] = v.Vault
		}
	}
	return vaults
}

// allocateOutbounds assigns toi across the vaults in order and returns the
// outputs and what is left of toi. When tokenGasReserve is above zero each
// vault keeps tokenGasReserve x MaxGas of the gas asset per non-gas token it
// holds on the chain; callers pass it only for gas-asset outbounds.
func (tos *TxOutStorageVCUR) allocateOutbounds(transactionFeeAmount cosmos.Uint, maxGasCoin common.Coin, toi TxOutItem, vaults Vaults, tokenGasReserve int64) ([]TxOutItem, TxOutItem) {
	var outputs []TxOutItem
	receiver := toi.ToAddress.OutboundReceiver(toi.Chain, tos.keeper.GetVersion())
	for _, vault := range vaults {
		// Skip a vault whose address is the scheduled receiver.
		fromAddr, err := vault.GetAddress(toi.Chain)
		if err != nil || fromAddr.IsEmpty() || common.AddressEqualsV136(toi.Chain, receiver, fromAddr) ||
			// From 1.135.5 the signer may pay a ZEC unified destination on its
			// transparent receiver; never let a vault pay its own address.
			(toi.Chain.Equals(common.ZECChain) && toi.ToAddress.IsZcashTransparentOutboundTo(fromAddr, tos.keeper.GetVersion())) {
			continue
		}

		vaultCoinAmount := vault.GetCoin(toi.Coin.Asset).Amount
		// if the asset in the vault is not enough to pay for the fee , then skip it
		if vaultCoinAmount.LTE(transactionFeeAmount) {
			continue
		}
		// if the vault doesn't have gas asset in it , or it doesn't have enough to pay for gas
		gasAsset := vault.GetCoin(toi.Chain.GetGasAsset())
		if gasAsset.IsEmpty() || gasAsset.Amount.LT(maxGasCoin.Amount) {
			continue
		}

		// If the outbound Asset is the gas Asset, assigning to the limit would go over the limit,
		// so reduce the available vaultCoinAmount by that MaxGas Amount.
		if toi.Coin.Asset.Equals(maxGasCoin.Asset) {
			vaultCoinAmount = common.SafeSub(vaultCoinAmount, maxGasCoin.Amount)
			if vaultCoinAmount.IsZero() {
				continue
			}
		}

		// A Solana account below the rent-exempt minimum cannot be left with a
		// non-zero balance, so Solana rejects any transfer that would drain a
		// vault below it ("insufficient funds for rent") and the outbound would
		// be retried until rescheduled. Every vault keeps the SOL rent reserve
		// (the dust threshold), on every outbound, Ragnarok included.
		if toi.Coin.Asset.Equals(common.SOLAsset) {
			vaultCoinAmount = common.SafeSub(vaultCoinAmount, common.SOLChain.DustThreshold())
			if vaultCoinAmount.IsZero() {
				continue
			}
		}

		// Keep enough gas for the vault to send out the tokens it holds on
		// this chain, so a gas-asset outbound cannot strand them.
		if tokenGasReserve > 0 {
			if tokens := tos.nonGasTokenCount(vault, toi.Chain); tokens > 0 {
				reserve := maxGasCoin.Amount.MulUint64(uint64(tokenGasReserve)).MulUint64(tokens)
				vaultCoinAmount = common.SafeSub(vaultCoinAmount, reserve)
				if vaultCoinAmount.IsZero() {
					continue
				}
			}
		}

		toi.VaultPubKey = vault.PubKey
		toi.VaultPubKeyEddsa = vault.PubKeyEddsa
		if toi.Coin.Amount.LTE(vaultCoinAmount) {
			outputs = append(outputs, toi)
			toi.Coin.Amount = cosmos.ZeroUint()
			break
		} else {
			remainingAmount := common.SafeSub(toi.Coin.Amount, vaultCoinAmount)
			toi.Coin.Amount = common.SafeSub(toi.Coin.Amount, remainingAmount)
			outputs = append(outputs, toi)
			toi.Coin.Amount = remainingAmount
		}
	}
	return outputs, toi
}

// isCaseVariantOfVaultAddress reports whether to is a case variant of, but not
// identical to, the address of an Asgard vault on chain.
func (tos *TxOutStorageVCUR) isCaseVariantOfVaultAddress(ctx cosmos.Context, chain common.Chain, to common.Address) (bool, error) {
	vaults, err := tos.keeper.GetAsgardVaults(ctx)
	if err != nil {
		return false, fmt.Errorf("fail to get asgard vaults: %w", err)
	}
	for i := range vaults {
		addr, err := vaults[i].GetAddress(chain)
		if err != nil || addr.IsEmpty() {
			continue
		}
		if addr.Equals(to) && addr.String() != to.String() {
			return true, nil
		}
	}
	return false, nil
}

// prepareTxOutItem will do some data validation which include the following
// 1. Make sure it has a legitimate memo
// 2. choose an appropriate vault(s) to send from (ygg first, active asgard, then retiring asgard)
// 3. deduct transaction fee, keep in mind, only take transaction fee when active nodes are  more then minimumBFT
// return list of outbound transactions
func (tos *TxOutStorageVCUR) prepareTxOutItem(ctx cosmos.Context, toi TxOutItem) ([]TxOutItem, cosmos.Uint, error) {
	var outputs []TxOutItem
	var remaining cosmos.Uint

	// Default the memo to the standard outbound memo
	if toi.Memo == "" {
		toi.Memo = NewOutboundMemo(toi.InHash).String()
	}

	// Ensure the InHash is set
	if toi.InHash.IsEmpty() {
		toi.InHash = common.BlankTxID
	} else {
		// fetch inbound txn memo, and append arbitrary data (if applicable)
		inboundVoter, err := tos.keeper.GetObservedTxInVoter(ctx, toi.InHash)
		if err == nil {
			if suffix := memoSuffix(inboundVoter.Tx.Tx.Memo); suffix != "" {
				toi.Memo = fmt.Sprintf("%s|%s", toi.Memo, suffix)
			}
		}
	}
	// Only the suffix may be trimmed. A memo base (OUT:<hash>, REFUND:<hash>)
	// that does not fit, e.g. a SOL tx id towards an 80-byte OP_RETURN chain,
	// would be cut into an unparsable memo: the vault would be slashed for the
	// observed outbound and the TxOutItem paid again. Fail instead, so the
	// caller refunds.
	version := tos.keeper.GetVersion()
	// While ZEC Sapling outputs are disabled a ZEC outbound is paid on a
	// transparent receiver, so its memo is held to the 80-byte OP_RETURN.
	zecSaplingOff := toi.Chain.Equals(common.ZECChain) && zecSaplingOutputsDisabled(ctx, tos.keeper, version)
	if outboundMemoBaseExceedsLimit(toi.Memo, toi.Chain, toi.ToAddress, version, zecSaplingOff) {
		return outputs, cosmos.ZeroUint(), fmt.Errorf("outbound memo base exceeds %s max memo length %d", toi.Chain, toi.Chain.MaxOutboundMemoLengthV1355(toi.ToAddress, version, zecSaplingOff))
	}
	if trimmed, ok := trimMemoToChainLimitV136(toi.Memo, toi.Chain, toi.ToAddress, version, zecSaplingOff); ok {
		ctx.Logger().Info("trimmed outbound memo to fit chain limit", "chain", toi.Chain, "in_hash", toi.InHash)
		toi.Memo = trimmed
	}
	if toi.ToAddress.IsEmpty() {
		return outputs, cosmos.ZeroUint(), fmt.Errorf("empty to address, can't send out")
	}
	if !toi.ToAddress.IsChain(toi.Chain, tos.keeper.GetVersion()) {
		return outputs, cosmos.ZeroUint(), fmt.Errorf("to address(%s), is not of chain(%s)", toi.ToAddress, toi.Chain)
	}
	// Base58 is case sensitive: a case variant of a vault's SOL address is a
	// different account, but Address.Equals (case-insensitive) treats it as
	// the vault. Never pay to one.
	if toi.Chain.Equals(common.SOLChain) {
		variant, err := tos.isCaseVariantOfVaultAddress(ctx, toi.Chain, toi.ToAddress)
		if err != nil {
			return outputs, cosmos.ZeroUint(), err
		}
		if variant {
			return outputs, cosmos.ZeroUint(), fmt.Errorf("to address(%s) is a case variant of a vault address", toi.ToAddress)
		}
	}

	// ensure amount is rounded to appropriate decimals
	pool, err := tos.keeper.GetPool(ctx, toi.Coin.Asset.GetLayer1Asset())
	if err != nil {
		return nil, cosmos.ZeroUint(), fmt.Errorf("fail to get pool for txout manager: %w", err)
	}

	transactionFeeAmount, err := tos.gasManager.GetAssetOutboundFee(ctx, toi.Coin.Asset, false)
	if err != nil {
		return nil, cosmos.ZeroUint(), fmt.Errorf("fail to get outbound fee: %w", err)
	}
	maxGasCoin, gasRate, err := tos.gasManager.GetGasDetails(ctx, toi.Chain)
	if err != nil {
		return nil, cosmos.ZeroUint(), fmt.Errorf("fail to get max gas details: %w", err)
	}

	// Here is the VaultPubKey selection, if not a THORChain-native outbound.
	if toi.Chain.IsBASEChain() {
		outputs = append(outputs, toi)
	} else {
		if !toi.VaultPubKey.IsEmpty() {
			// Backfill ed25519 vault pubkey when caller selected a vault by secp256k1 key only.
			if toi.VaultPubKeyEddsa.IsEmpty() {
				v, err := tos.keeper.GetVault(ctx, toi.VaultPubKey)
				if err != nil {
					ctx.Logger().Error("fail to get selected vault", "vault_pub_key", toi.VaultPubKey.String(), "error", err)
				} else {
					toi.VaultPubKeyEddsa = v.PubKeyEddsa
				}
			}
			// a vault is already manually selected, blindly go forth with that
			outputs = append(outputs, toi)
		} else {
			// MAYANode don't have a vault already selected to send from, discover one.
			// List all pending outbounds for the asset, this will be used
			// to deduct balances of vaults that have outstanding txs assigned
			// From 1.136.0, with VaultTokenGasReserve on, vault selection also
			// counts the pending outbounds of the chain's other assets, so the
			// gas check sees gas already committed to queued outbounds of other
			// assets. Ragnarok selects as if the Mimir were off.
			tokenGasReserve := int64(0)
			if tos.keeper.GetVersion().GTE(semver.MustParse("1.136.0")) {
				tokenGasReserve = tos.keeper.GetConfigInt64(ctx, constants.VaultTokenGasReserve)
				if tokenGasReserve > 0 {
					if memo, memoErr := ParseMemo(tos.keeper.GetVersion(), toi.Memo); memoErr == nil && memo.IsType(TxRagnarok) {
						tokenGasReserve = 0
					}
				}
			}
			var pendingOutbounds, pendingOfOtherAssets []TxOutItem
			if tokenGasReserve > 0 {
				// Split the chain's pending outbounds into those of the asset,
				// which are what GetPendingOutbounds returns, and the rest.
				// Both lists come from the same store reads.
				for _, item := range tos.keeper.GetPendingOutboundsByChain(ctx, toi.Chain) {
					if item.Coin.Asset.Equals(toi.Coin.Asset) {
						pendingOutbounds = append(pendingOutbounds, item)
					} else {
						pendingOfOtherAssets = append(pendingOfOtherAssets, item)
					}
				}
			} else {
				pendingOutbounds = tos.keeper.GetPendingOutbounds(ctx, toi.Coin.Asset)
			}

			signingTransactionPeriod := tos.constAccessor.GetInt64Value(constants.SigningTransactionPeriod)

			// ///////////// COLLECT YGGDRASIL VAULTS ///////////////////////////
			// When deciding which Yggdrasil pool will send out our tx out, we
			// should consider which ones observed the inbound request tx, as
			// yggdrasil pools can go offline. Here THORNode get the voter record and
			// only consider Yggdrasils where their observed saw the "correct"
			// tx.

			activeNodeAccounts, err := tos.keeper.ListActiveValidators(ctx)
			if err != nil {
				ctx.Logger().Error("fail to get all active node accounts", "error", err)
			}
			ygg := make(Vaults, 0)
			if len(activeNodeAccounts) > 0 {
				var voter ObservedTxVoter
				voter, err = tos.keeper.GetObservedTxInVoter(ctx, toi.InHash)
				if err != nil {
					return nil, cosmos.ZeroUint(), fmt.Errorf("fail to get observed tx voter: %w", err)
				}
				tx := voter.GetTx(activeNodeAccounts)

				// collect yggdrasil pools is going to get a list of yggdrasil
				// vault that BASEChain can used to send out fund
				ygg, err = tos.collectYggdrasilPools(ctx, tx, toi.Chain.GetGasAsset())
				if err != nil {
					return nil, cosmos.ZeroUint(), fmt.Errorf("fail to collect yggdrasil pool: %w", err)
				}
				for i := range ygg {
					// deduct the value of any assigned pending outbounds
					ygg[i].DeductVaultPendingOutbounds(pendingOutbounds)
				}
			}
			// All else being equal, prefer lower-security vaults for outbounds.
			yggs := tos.keeper.SortBySecurity(ctx, ygg, signingTransactionPeriod)
			// //////////////////////////////////////////////////////////////

			// ///////////// COLLECT ACTIVE ASGARD VAULTS ///////////////////
			activeAsgards, err := tos.keeper.GetAsgardVaultsByStatus(ctx, ActiveVault)
			if err != nil {
				ctx.Logger().Error("fail to get active vaults", "error", err)
			}

			// All else being equal, prefer lower-security vaults for outbounds.
			activeAsgards = tos.keeper.SortBySecurity(ctx, activeAsgards, signingTransactionPeriod)

			for i := range activeAsgards {
				// deduct the value of any assigned pending outbounds
				activeAsgards[i].DeductVaultPendingOutbounds(pendingOutbounds)
			}
			// //////////////////////////////////////////////////////////////

			// ///////////// COLLECT RETIRING ASGARD VAULTS /////////////////
			retiringAsgards, err := tos.keeper.GetAsgardVaultsByStatus(ctx, RetiringVault)
			if err != nil {
				ctx.Logger().Error("fail to get retiring vaults", "error", err)
			}

			// All else being equal, prefer lower-security vaults for outbounds.
			retiringAsgards = tos.keeper.SortBySecurity(ctx, retiringAsgards, signingTransactionPeriod)

			for i := range retiringAsgards {
				// Having, sorted by security, deduct the value of any assigned pending outbounds
				retiringAsgards[i].DeductVaultPendingOutbounds(pendingOutbounds)
			}

			// //////////////////////////////////////////////////////////////

			// iterate over discovered vaults and find vaults to send funds from

			// All else being equal, choose active Asgards over retiring Asgards.
			candidates := make(Vaults, 0, len(yggs)+len(activeAsgards)+len(retiringAsgards))
			candidates = append(candidates, yggs...)
			candidates = append(candidates, activeAsgards...)
			candidates = append(candidates, retiringAsgards...)
			if tokenGasReserve > 0 {
				// The vaults are net of the asset's pending outbounds, as with
				// the Mimir off, and stay that way for the fallback. The first
				// pass also deducts the chain's other pending outbounds.
				outputs, remaining = tos.discoverOutboundsWithTokenGasReserve(ctx, transactionFeeAmount, maxGasCoin, toi, tos.vaultsNetOfPending(candidates, pendingOfOtherAssets), candidates, tokenGasReserve)
			} else {
				outputs, remaining = tos.discoverOutbounds(ctx, transactionFeeAmount, maxGasCoin, toi, candidates)
			}

			// A SOL Ragnarok leaves each vault's rent reserve (and gas) behind,
			// so the last withdrawal cannot be paid in full. Leave that bounded
			// residual unscheduled instead of failing the withdrawal forever.
			if !remaining.IsZero() && len(outputs) > 0 && toi.Coin.Asset.Equals(common.SOLAsset) {
				residualCap := common.SOLChain.DustThreshold().Add(maxGasCoin.Amount).MulUint64(uint64(len(candidates)))
				if memo, err := ParseMemoWithMAYANames(ctx, tos.keeper, toi.Memo); err == nil && memo.IsType(TxRagnarok) && remaining.LTE(residualCap) {
					ctx.Logger().Info("leaving SOL ragnarok residual unscheduled", "amount", remaining.String())
					remaining = cosmos.ZeroUint()
				}
			}

			// Check we found enough funds to satisfy the request, error if we didn't
			if !remaining.IsZero() {
				return nil, cosmos.ZeroUint(), fmt.Errorf("insufficient funds for outbound request: %s %s remaining", toi.ToAddress.String(), remaining.String())
			}
		}
	}
	// Here is the deduction from each output of either the MaxGas cost or the full outbound fee, but not both.
	var finalOutput []TxOutItem
	var feeEvents []*EventFee
	finalRuneFee := cosmos.ZeroUint()
	for i := range outputs {
		if outputs[i].MaxGas.IsEmpty() {
			outputs[i].MaxGas = common.Gas{
				maxGasCoin,
			}
			// THOR/MAYA Chain doesn't need to have max gas
			if outputs[i].MaxGas.IsEmpty() && !outputs[i].Chain.Equals(common.BASEChain) && !outputs[i].Chain.Equals(common.THORChain) {
				return nil, cosmos.ZeroUint(), fmt.Errorf("max gas cannot be empty: %s", outputs[i].MaxGas)
			}
			outputs[i].GasRate = gasRate
		}

		// If the memo is unparsable, or Ragnarok, don't deduct an outbound fee.
		memo, err := ParseMemoWithMAYANames(ctx, tos.keeper, outputs[i].Memo)
		feeDeduction := (err == nil && !memo.IsType(TxRagnarok))

		// THORChain txouts by nature allow fee deduction, but InactiveVault outbounds
		// require either no deduction or gas cost deduction instead.
		if !outputs[i].Chain.IsBASEChain() {
			vault, err := tos.keeper.GetVault(ctx, outputs[i].VaultPubKey)
			if err != nil {
				// An error is assumed for an empty VaultPubKey (THORChain outbound),
				// but here avoided by the earlier conditional.
				ctx.Logger().Error("fail to get vault", "error", err)
			}

			// Whether the vault is truly an InactiveVault or the GetVault could not succeed
			// (InactiveVault is the default VaultStatus, 0),
			// do not try to deduct an outbound fee and instead only try to deduct gas asset MaxGas.
			if vault.Status == InactiveVault {
				feeDeduction = false
			}

			// Keep gas cost (instead of outbound fee) deduction within the not-THORChain conditional
			// to never deduct for THORChain-outbound Ragnarok memos,
			// as these are set by the withdraw handler for BlankTxID actions like POL withdrawals.
			if !feeDeduction && outputs[i].Coin.Asset.IsGasAsset() {
				gasAmt := outputs[i].MaxGas.ToCoins().GetCoin(outputs[i].Coin.Asset).Amount
				outputs[i].Coin.Amount = common.SafeSub(outputs[i].Coin.Amount, gasAmt)
			}
		}

		// Deduct OutboundTransactionFee from TOI and add to Reserve.
		// Migrate transaction coins remain in their pools and their gas costs are covered by the Reserve.
		if feeDeduction && !memo.IsType(TxYggdrasilFund) && !memo.IsType(TxYggdrasilReturn) && !memo.IsType(TxMigrate) {
			if outputs[i].Coin.Asset.IsBase() {
				runeFee := transactionFeeAmount // Fee is the prescribed RUNE fee
				if runeFee.GT(outputs[i].Coin.Amount) {
					runeFee = outputs[i].Coin.Amount // Fee is the full amount
				}
				finalRuneFee = finalRuneFee.Add(runeFee)
				outputs[i].Coin.Amount = common.SafeSub(outputs[i].Coin.Amount, runeFee)
				fee := common.NewFee(common.Coins{common.NewCoin(outputs[i].Coin.Asset, runeFee)}, cosmos.ZeroUint())
				feeEvents = append(feeEvents, NewEventFee(outputs[i].InHash, fee, cosmos.ZeroUint()))
			} else if !pool.GetPoolUnits().IsZero() { // if pool units is zero, no asset fee is taken
				assetFee := transactionFeeAmount
				if outputs[i].Coin.Amount.LTE(assetFee) {
					assetFee = outputs[i].Coin.Amount // Fee is the full amount
				}

				outputs[i].Coin.Amount = common.SafeSub(outputs[i].Coin.Amount, assetFee) // Deduct Asset fee
				if !assetFee.IsZero() && outputs[i].Coin.Asset.IsSyntheticAsset() {
					// burn the native asset which used to pay for fee, that's only required when sending Synthetic/Derived assets from asgard
					// (not for instance applicable for Trade/Secured Assets which are not (1-to-1) Cosmos-SDK coins transferred from the Pool Module)
					if outputs[i].GetModuleName() == AsgardName {
						if err := tos.keeper.SendFromModuleToModule(ctx,
							AsgardName,
							ModuleName,
							common.NewCoins(common.NewCoin(outputs[i].Coin.Asset, assetFee))); err != nil {
							ctx.Logger().Error("fail to move native asset fee from asgard to Module", "error", err)
						} else {
							if err := tos.keeper.BurnFromModule(ctx, ModuleName, common.NewCoin(outputs[i].Coin.Asset, assetFee)); err != nil {
								ctx.Logger().Error("fail to burn native asset", "error", err)
							}
						}
					}
				}

				if !isLiquidityAuction(ctx, tos.keeper) {
					// drop any gas asset outputs below the dust threshold
					if toi.Coin.Asset.IsGasAsset() && outputs[i].Coin.Amount.LT(toi.Chain.DustThreshold()) {
						ctx.Logger().
							With("inbound", toi.InHash).
							With("amount", outputs[i].Coin.Amount).
							With("fee", transactionFeeAmount).
							Error("dropping gas asset output below dust threshold")
						continue
					}

					poolDeduct := pool.CacaoDisbursementForAssetAdd(assetFee)
					if poolDeduct.GT(pool.BalanceCacao) {
						poolDeduct = pool.BalanceCacao
					}
					finalRuneFee = finalRuneFee.Add(poolDeduct)
					if !outputs[i].Coin.Asset.IsSyntheticAsset() {
						pool.BalanceAsset = pool.BalanceAsset.Add(assetFee) // Add Asset fee to Pool
					}
					pool.BalanceCacao = common.SafeSub(pool.BalanceCacao, poolDeduct) // Deduct Rune from Pool
					fee := common.NewFee(common.Coins{common.NewCoin(outputs[i].Coin.Asset, assetFee)}, poolDeduct)
					feeEvents = append(feeEvents, NewEventFee(outputs[i].InHash, fee, cosmos.ZeroUint()))
				}
			}
		}

		// vault, err := tos.keeper.GetVault(ctx, outputs[i].VaultPubKey)
		// if err != nil && !outputs[i].Chain.IsBASEChain() {
		// 	// For THORChain outputs (since having an empty VaultPubKey)
		// 	// GetVault is expected to fail, so do not log the error.
		// 	ctx.Logger().Error("fail to get vault", "error", err)
		// }
		// // when it is ragnarok , the network doesn't charge fee , however if the output asset is gas asset,
		// // then the amount of max gas need to be taken away from the customer , otherwise the vault will be insolvent and doesn't
		// // have enough to fulfill outbound
		// // Also the MaxGas has not put back to pool ,so there is no need to subside pool when ragnarok is in progress
		// // OR, if the vault is inactive, subtract maxgas from amount so we have gas to spend to refund the txn
		// if (memo.IsType(TxRagnarok) || vault.Status == InactiveVault) && outputs[i].Coin.Asset.IsGasAsset() {
		// 	gasAmt := outputs[i].MaxGas.ToCoins().GetCoin(outputs[i].Coin.Asset).Amount
		// 	outputs[i].Coin.Amount = common.SafeSub(outputs[i].Coin.Amount, gasAmt)
		// }

		// When we request Yggdrasil pool to return the fund, the coin field is actually empty
		// Signer when it sees an tx out item with memo "yggdrasil-" it will query the account on relevant chain
		// and coin field will be filled there, thus we have to let this one go
		if outputs[i].Coin.IsEmpty() && !memo.IsType(TxYggdrasilReturn) {
			ctx.Logger().Info("tx out item has zero coin", "tx_out", outputs[i].String())

			// Need to determinate whether the outbound is triggered by a withdrawal request
			// if the outbound is trigger by withdrawal request, and emit asset is not enough to pay for the fee
			// this need to return with an error , thus handler_withdraw can restore LP's LPUnits
			// and also the fee event will not be emitted
			if !outputs[i].InHash.IsEmpty() && !outputs[i].InHash.Equals(common.BlankTxID) {
				inboundVoter, err := tos.keeper.GetObservedTxInVoter(ctx, outputs[i].InHash)
				if err != nil {
					ctx.Logger().Error("fail to get observed txin voter", "error", err)
					continue
				}
				if inboundVoter.Tx.IsEmpty() {
					continue
				}
				inboundMemo, err := ParseMemoWithMAYANames(ctx, tos.keeper, inboundVoter.Tx.Tx.Memo)
				if err != nil {
					ctx.Logger().Error("fail to parse inbound transaction memo", "error", err)
					continue
				}
				if inboundMemo.IsType(TxWithdraw) {
					return nil, cosmos.ZeroUint(), errors.New("tx out item has zero coin")
				}
			}
			continue
		}

		// A SOL transfer below the rent-exempt minimum to a new account fails
		// on chain. The dust drop above only runs when an outbound fee is
		// taken; drop SOL outputs below the dust threshold on every path
		// (Ragnarok, inactive vault refunds, liquidity auction, pools
		// without units).
		if outputs[i].Coin.Asset.Equals(common.SOLAsset) && outputs[i].Coin.Amount.LT(common.SOLChain.DustThreshold()) {
			ctx.Logger().
				With("inbound", outputs[i].InHash).
				With("amount", outputs[i].Coin.Amount).
				Error("dropping SOL output below the rent-exempt dust threshold")
			continue
		}

		// sanity check: ensure outbound amount respect asset decimals
		outputs[i].Coin.Amount = cosmos.RoundToDecimal(outputs[i].Coin.Amount, pool.Decimals)
		// If the outbound coin is synthetic, respecting decimals is unnecessary
		// and leaves unburnt synths in the Pool Module
		if !outputs[i].Coin.Asset.IsSyntheticAsset() {
			// sanity check: ensure outbound amount respect asset decimals
			outputs[i].Coin.Amount = cosmos.RoundToDecimal(outputs[i].Coin.Amount, pool.Decimals)
		}

		if !outputs[i].InHash.Equals(common.BlankTxID) {
			// increment out number of out tx for this in tx
			voter, err := tos.keeper.GetObservedTxInVoter(ctx, outputs[i].InHash)
			if err != nil {
				return nil, cosmos.ZeroUint(), fmt.Errorf("fail to get observed tx voter: %w", err)
			}
			voter.FinalisedHeight = ctx.BlockHeight()
			voter.Actions = append(voter.Actions, outputs[i])
			tos.keeper.SetObservedTxInVoter(ctx, voter)
		}

		finalOutput = append(finalOutput, outputs[i])
	}

	if !pool.IsEmpty() {
		if err := tos.keeper.SetPool(ctx, pool); err != nil { // Set Pool
			return nil, cosmos.ZeroUint(), fmt.Errorf("fail to save pool: %w", err)
		}
	}
	for _, feeEvent := range feeEvents {
		if err := tos.eventMgr.EmitFeeEvent(ctx, feeEvent); err != nil {
			ctx.Logger().Error("fail to emit fee event", "error", err)
		}
	}
	if !finalRuneFee.IsZero() {
		if toi.ModuleName == BondName {
			if err := tos.keeper.AddBondFeeToReserve(ctx, finalRuneFee); err != nil {
				ctx.Logger().Error("fail to add bond fee to reserve", "error", err)
			}
		} else {
			if err := tos.keeper.AddPoolFeeToReserve(ctx, finalRuneFee); err != nil {
				ctx.Logger().Error("fail to add pool fee to reserve", "error", err)
			}
		}
	}

	return finalOutput, finalRuneFee, nil
}

func (tos *TxOutStorageVCUR) addToBlockOut(ctx cosmos.Context, mgr Manager, item TxOutItem, outboundHeight int64) error {
	// if we're sending native assets, transfer them now and return
	if item.Chain.IsBASEChain() {
		return tos.nativeTxOut(ctx, mgr, item)
	}

	// The outbound queue should never receive an item with a nil pointer field.
	if item.AggregatorTargetLimit == nil {
		aggregatorTargetLimit := cosmos.ZeroUint()
		item.AggregatorTargetLimit = &aggregatorTargetLimit
	}
	if item.CloutSpent == nil {
		cloutSpent := cosmos.ZeroUint()
		item.CloutSpent = &cloutSpent
	}

	vault, err := tos.keeper.GetVault(ctx, item.VaultPubKey)
	if err != nil {
		ctx.Logger().Error("fail to get vault", "error", err)
	}
	memo, _ := ParseMemo(mgr.GetVersion(), item.Memo) // ignore err
	labels := []metrics.Label{
		telemetry.NewLabel("vault_type", vault.Type.String()),
		telemetry.NewLabel("pubkey", item.VaultPubKey.String()),
		telemetry.NewLabel("memo_type", memo.GetType().String()),
	}
	telemetry.SetGaugeWithLabels([]string{"mayanode", "vault", "out_txn"}, float32(1), labels)

	if err := tos.eventMgr.EmitEvent(ctx, NewEventScheduledOutbound(item)); err != nil {
		ctx.Logger().Error("fail to emit scheduled outbound event", "error", err)
	}

	return tos.keeper.AppendTxOut(ctx, outboundHeight, item)
}

func (tos *TxOutStorageVCUR) calcClout(ctx cosmos.Context, runeValue cosmos.Uint, toi TxOutItem) (cosmos.Uint, cosmos.Uint) {
	// disable swapper clout for dex agg txs
	if toi.Aggregator != "" || toi.AggregatorTargetAsset != "" || toi.AggregatorTargetLimit != nil {
		return runeValue, cosmos.ZeroUint()
	}

	cloutOut, err := tos.keeper.GetSwapperClout(ctx, toi.ToAddress)
	if err != nil {
		ctx.Logger().Error("fail to get swapper clout destination address", "error", err)
	}
	voter, err := tos.keeper.GetObservedTxInVoter(ctx, toi.InHash)
	if err != nil {
		ctx.Logger().Error("fail to get txin for clout calculation", "error", err)
	}
	cloutIn, err := tos.keeper.GetSwapperClout(ctx, voter.Tx.Tx.FromAddress)
	if err != nil {
		ctx.Logger().Error("fail to get swapper clout from address", "error", err)
	}

	swapperCloutReset := tos.keeper.GetConfigInt64(ctx, constants.CloutReset)
	swapperCloutLimit := tos.keeper.GetConfigInt64(ctx, constants.CloutLimit)

	// if last clout spend was over an hour ago, restore clout available to
	// 100%
	cloutOut.Restore(ctx.BlockHeight(), swapperCloutReset)
	cloutIn.Restore(ctx.BlockHeight(), swapperCloutReset)

	clout1, clout2, newValue := tos.splitClout(
		ctx,
		cosmos.SafeUintFromInt64(swapperCloutLimit),
		cloutIn.Available(),
		cloutOut.Available(),
		runeValue,
	)

	// sanity check, newValue + clout1 + clout2 should equal runeValue
	if !newValue.Add(clout1).Add(clout2).Equal(runeValue) {
		ctx.Logger().Error("clout split sanity check failed", "runeValue", runeValue, "newValue", newValue, "clout1", clout1, "clout2", clout2, "sum", newValue.Add(clout1).Add(clout2))
		return runeValue, cosmos.ZeroUint()
	}

	if !clout1.IsZero() {
		cloutIn.Spent = cloutIn.Spent.Add(clout1)
		cloutIn.LastSpentHeight = ctx.BlockHeight()
		if err := tos.keeper.SetSwapperClout(ctx, cloutIn); err != nil {
			ctx.Logger().Error("fail to save swapper clout", "error", err)
		}
	}

	if !clout2.IsZero() {
		if cloutIn.Address.Equals(cloutOut.Address) {
			// cloutOut is about to overwrite cloutIn, so reincrement with clout1.
			cloutOut.Spent = cloutOut.Spent.Add(clout1)
		}
		cloutOut.Spent = cloutOut.Spent.Add(clout2)
		cloutOut.LastSpentHeight = ctx.BlockHeight()
		if err := tos.keeper.SetSwapperClout(ctx, cloutOut); err != nil {
			ctx.Logger().Error("fail to save swapper clout", "error", err)
		}
	}

	return newValue, clout1.Add(clout2)
}

// splitClout tries to split cacaoValue into two Uints, ensuring that it doesn't exceed the given clout1 and clout2.
func (tos *TxOutStorageVCUR) splitClout(ctx cosmos.Context, swapperCloutLimit, clout1, clout2, cacaoValue cosmos.Uint) (cosmos.Uint, cosmos.Uint, cosmos.Uint) {
	if clout1.Add(clout2).GT(swapperCloutLimit) {
		halfLimit := swapperCloutLimit.QuoUint64(2)
		switch {
		case clout1.GT(halfLimit) && clout2.GT(halfLimit):
			clout1 = halfLimit
			clout2 = halfLimit
		case clout1.GT(clout2):
			clout1 = common.SafeSub(swapperCloutLimit, clout2)
		case clout2.GT(clout1):
			clout2 = common.SafeSub(swapperCloutLimit, clout1)
		}
	}

	// sanity check - ensure total available clout does not exceed our limit
	if clout1.Add(clout2).GT(swapperCloutLimit) {
		ctx.Logger().Error("dev error: clout1 + clout2 cannot exceed clout limit", "clout1", clout1, "clout2", clout2, "clout limit", swapperCloutLimit)
		return cosmos.ZeroUint(), cosmos.ZeroUint(), cacaoValue
	}

	totalClout := clout1.Add(clout2)
	if totalClout.IsZero() {
		return cosmos.ZeroUint(), cosmos.ZeroUint(), cacaoValue
	}

	appliedClout := cosmos.MinUint(totalClout, cacaoValue)
	amountFromClout1 := appliedClout.Mul(clout1).Quo(totalClout)
	amountFromClout2 := appliedClout.Sub(amountFromClout1)

	return amountFromClout1, amountFromClout2, common.SafeSub(cacaoValue, amountFromClout1.Add(amountFromClout2))
}

func (tos *TxOutStorageVCUR) CalcTxOutHeight(ctx cosmos.Context, version semver.Version, toi TxOutItem) (int64, cosmos.Uint, error) {
	// non-outbound transactions are skipped. This is so this code does not
	// affect internal transactions (ie consolidation and migrate txs)
	memo, _ := ParseMemo(version, toi.Memo) // ignore err
	if !memo.IsType(TxRefund) && !memo.IsType(TxOutbound) {
		return ctx.BlockHeight(), cosmos.ZeroUint(), nil
	}

	minTxOutVolumeThreshold := tos.keeper.GetConfigInt64(ctx, constants.MinTxOutVolumeThreshold)
	txOutDelayRate := tos.keeper.GetConfigInt64(ctx, constants.TxOutDelayRate)
	txOutDelayMax := tos.keeper.GetConfigInt64(ctx, constants.TxOutDelayMax)
	maxTxOutOffset := tos.keeper.GetConfigInt64(ctx, constants.MaxTxOutOffset)

	// only delay if volume threshold and delay rate are positive
	if minTxOutVolumeThreshold <= 0 || txOutDelayRate <= 0 || maxTxOutOffset <= 0 {
		return ctx.BlockHeight(), cosmos.ZeroUint(), nil
	}

	// convert to big ints for safer math
	minVolumeThreshold := cosmos.NewUint(uint64(minTxOutVolumeThreshold))
	delayRate := cosmos.NewUint(uint64(txOutDelayRate))
	maxOffset := cosmos.NewUint(uint64(maxTxOutOffset))

	// get txout item value in rune
	var cloutApplied cosmos.Uint
	cacaoValue := toi.Coin.Amount
	if !toi.Coin.Asset.IsBase() {
		pool, err := tos.keeper.GetPool(ctx, toi.Coin.Asset.GetLayer1Asset())
		if err != nil {
			ctx.Logger().Error("fail to get pool for appending txout item", "error", err)
			return ctx.BlockHeight() + maxTxOutOffset, cosmos.ZeroUint(), err
		}
		cacaoValue = pool.AssetValueInRune(toi.Coin.Amount)
	}

	// reduce rune value based on clout
	cacaoValue, cloutApplied = tos.calcClout(ctx, cacaoValue, toi)
	// if clout was large enough to cover the outbound value, no delay applied
	if cacaoValue.IsZero() {
		return ctx.BlockHeight(), cloutApplied, nil
	}

	// sum value of scheduled txns (including this one)
	sumValue := cacaoValue
	cloutValue := cosmos.ZeroUint()
	for height := ctx.BlockHeight() + 1; height <= ctx.BlockHeight()+txOutDelayMax; height++ {
		value, clout, err := tos.keeper.GetTxOutValue(ctx, height)
		if err != nil {
			ctx.Logger().Error("fail to get tx out array from key value store", "error", err)
			continue
		}
		if height > ctx.BlockHeight()+maxTxOutOffset && value.IsZero() {
			// we've hit our max offset, and an empty block, we can assume the
			// rest will be empty as well
			break
		}
		sumValue = sumValue.Add(value)
		cloutValue = cloutValue.Add(clout)
	}
	// reduce delay rate relative to the total scheduled value. In high volume
	// scenarios, this causes the network to send outbound transactions slower,
	// giving the community & NOs time to analyze and react. In an attack
	// scenario, the attacker is likely going to move as much value as possible
	// (as we've seen in the past). The act of doing this will slow down their
	// own transaction(s), reducing the attack's effectiveness.
	// The common.One is because delayRate, sumValue, and minVolumeThreshold
	// all have the same number of decimals (which cancel otherwise).
	rateReduction := cosmos.NewUint(common.One).Mul(common.SafeSub(sumValue, cloutValue)).Quo(minVolumeThreshold)
	if rateReduction.GTE(delayRate) {
		delayRate = cosmos.NewUint(1)
	} else {
		delayRate = delayRate.Sub(rateReduction)
	}

	// calculate the minimum number of blocks in the future the txn has to be.
	// min shouldn't be anything longer than the max txout offset
	minBlocks := cacaoValue.Quo(delayRate)
	if minBlocks.GT(maxOffset) {
		minBlocks = maxOffset
	}
	targetBlock := ctx.BlockHeight() + int64(minBlocks.Uint64())

	// find targetBlock that has space for new txout item.
	count := int64(0)
	for count < txOutDelayMax { // max set 1 day into the future
		txOutValue, _, err := tos.keeper.GetTxOutValue(ctx, targetBlock)
		if err != nil {
			ctx.Logger().Error("fail to get txOutValue for block height", "error", err)
			break
		}
		if txOutValue.IsZero() {
			// the txout has no outbound txns, let's use this one
			break
		}
		if txOutValue.Add(cacaoValue).LTE(minVolumeThreshold) {
			// the txout + this txout item has enough space to fit, lets use this one
			break
		}
		targetBlock++
		count++
	}

	return targetBlock, cloutApplied, nil
}

func (tos *TxOutStorageVCUR) nativeTxOut(ctx cosmos.Context, mgr Manager, toi TxOutItem) error {
	addr, err := toi.ToAddress.AccAddress()
	if err != nil {
		return err
	}

	if toi.ModuleName == "" {
		toi.ModuleName = AsgardName
	}

	// mint if we're sending from BASEChain module
	if toi.ModuleName == ModuleName {
		if err = tos.keeper.MintToModule(ctx, toi.ModuleName, toi.Coin); err != nil {
			return fmt.Errorf("fail to mint coins during txout: %w", err)
		}
	}

	polAddress, err := tos.keeper.GetModuleAddress(ReserveName)
	if err != nil {
		ctx.Logger().Error("fail to get from address", "err", err)
		return err
	}

	affColAddress, err := tos.keeper.GetModuleAddress(AffiliateCollectorName)
	if err != nil {
		ctx.Logger().Error("fail to get from address", "err", err)
		return err
	}

	polReserveAddress, err := tos.keeper.GetModuleAddress(POLReserveName)
	if err != nil {
		ctx.Logger().Error("fail to get from address", "err", err)
		return err
	}

	// send funds to/from modules
	var sdkErr error
	switch {
	case toi.Coin.Asset.IsTradeAsset():
		// Even if trade accounts are not enabled, outbounds (as for streaming swap refunds) should complete.
		_, err = mgr.TradeAccountManager().Deposit(ctx, toi.Coin.Asset, toi.Coin.Amount, addr, common.NoAddress, toi.InHash)
		if err != nil {
			return ErrInternal(err, "fail to deposit to trade account")
		}
	case polAddress.Equals(toi.ToAddress):
		sdkErr = tos.keeper.SendFromModuleToModule(ctx, toi.ModuleName, ReserveName, common.NewCoins(toi.Coin))
	case affColAddress.Equals(toi.ToAddress):
		sdkErr = tos.keeper.SendFromModuleToModule(ctx, toi.ModuleName, AffiliateCollectorName, common.NewCoins(toi.Coin))
	case polReserveAddress.Equals(toi.ToAddress):
		// pol_reserve is a blocked bank address, so a module-to-account send
		// (e.g. a ragnarok withdraw of its LP) would fail.
		sdkErr = tos.keeper.SendFromModuleToModule(ctx, toi.ModuleName, POLReserveName, common.NewCoins(toi.Coin))
	default:
		sdkErr = tos.keeper.SendFromModuleToAccount(ctx, toi.ModuleName, addr, common.NewCoins(toi.Coin))
	}

	if sdkErr != nil {
		return errors.New(sdkErr.Error())
	}

	from, err := tos.keeper.GetModuleAddress(toi.ModuleName)
	if err != nil {
		ctx.Logger().Error("fail to get from address", "err", err)
		return err
	}
	outboundTxFee := tos.keeper.GetOutboundTxFee(ctx)

	var txID common.TxID
	txID, err = nativeOutboundTxID(ctx, tos.keeper, toi)
	if err != nil {
		ctx.Logger().Error("fail to get native outbound tx id", "err", err)
		return err
	}
	tx := common.NewTx(
		txID,
		from,
		toi.ToAddress,
		common.Coins{toi.Coin},
		common.Gas{common.NewCoin(common.BaseAsset(), outboundTxFee)},
		toi.Memo,
	)

	active, err := tos.keeper.GetAsgardVaultsByStatus(ctx, ActiveVault)
	if err != nil {
		ctx.Logger().Error("fail to get active vaults", "err", err)
		return err
	}

	if len(active) == 0 {
		return fmt.Errorf("dev error: no pubkey for native txn")
	}

	observedTx := ObservedTx{
		ObservedPubKey: active[0].PubKey,
		BlockHeight:    ctx.BlockHeight(),
		Tx:             tx,
		FinaliseHeight: ctx.BlockHeight(),
	}
	m, err := processOneTxIn(ctx, mgr.GetVersion(), tos.keeper, observedTx, tos.keeper.GetModuleAccAddress(AsgardName))
	if err != nil {
		ctx.Logger().Error("fail to process txOut", "error", err, "tx", tx.String())
		return err
	}

	handler := NewInternalHandler(mgr)

	_, err = handler(ctx, m)
	if err != nil {
		ctx.Logger().Error("TxOut Handler failed:", "error", err)
		return err
	}

	return nil
}

// collectYggdrasilPools is to get all the yggdrasil vaults , that THORChain can used to send out fund
func (tos *TxOutStorageVCUR) collectYggdrasilPools(ctx cosmos.Context, tx ObservedTx, gasAsset common.Asset) (Vaults, error) {
	// collect yggdrasil pools
	var vaults Vaults
	iterator := tos.keeper.GetVaultIterator(ctx)
	defer func() {
		if err := iterator.Close(); err != nil {
			ctx.Logger().Error("fail to close vault iterator", "error", err)
		}
	}()
	for ; iterator.Valid(); iterator.Next() {
		var vault Vault
		if err := tos.keeper.Cdc().Unmarshal(iterator.Value(), &vault); err != nil {
			return nil, fmt.Errorf("fail to unmarshal vault: %w", err)
		}
		if !vault.IsYggdrasil() {
			continue
		}
		// When trying to choose a ygg pool candidate to send out fund , let's
		// make sure the ygg pool has gasAsset , for example, if it is
		// on Binance chain , make sure ygg pool has BNB asset in it ,
		// otherwise it won't be able to pay the transaction fee
		if !vault.HasAsset(gasAsset) {
			continue
		}

		// if THORNode are already sending assets from this ygg pool, deduct them.
		addr, err := vault.PubKey.GetMayaAddress()
		if err != nil {
			return nil, fmt.Errorf("fail to get thor address from pub key(%s):%w", vault.PubKey, err)
		}

		// if the ygg pool didn't observe the TxIn, and didn't sign the TxIn,
		// THORNode is not going to choose them to send out fund , because they
		// might offline
		if !tx.HasSigned(addr) {
			continue
		}

		jail, err := tos.keeper.GetNodeAccountJail(ctx, addr)
		if err != nil {
			return nil, fmt.Errorf("fail to get ygg jail:%w", err)
		}
		if jail.IsJailed(ctx) {
			continue
		}

		vaults = append(vaults, vault)
	}

	return vaults, nil
}
