package mayachain

import (
	"fmt"
	"strings"

	"github.com/blang/semver"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

// zecSaplingOutputsDisabled reports whether ZEC outbounds are paid on a
// transparent receiver only at the current block (see
// zecSaplingOutputsSwitch).
func zecSaplingOutputsDisabled(ctx cosmos.Context, k keeper.Keeper, version semver.Version) bool {
	_, on := zecSaplingOutputsSwitch(ctx, k, version)
	return on
}

// zecSaplingOutputsSwitch reports whether ZEC outbounds are paid on a
// transparent receiver only at the current block, and the ZEC height recorded
// when the switch was set. It is on from network version 1.135.5 (version)
// when the mimir ZECSaplingOutputsDisabled is positive and was set by admin
// from 1.135.5 (handleZECSaplingOutputsDisabledAdmin stores the ZEC height as
// its value and admin-locks the key). A value from before 1.135.5, whether
// from admin or a node supermajority, carries no lock and is ignored. Below
// 1.135.5 the mimir is not read.
//
// The reads go through a separate gas meter, as GetVersionWithCtx does, so
// they do not change the GasUsed of a transaction (part of the block results
// hash): with the mimir unset, blocks are byte-identical to the ones before.
func zecSaplingOutputsSwitch(ctx cosmos.Context, k keeper.Keeper, version semver.Version) (int64, bool) {
	if !common.ZECSaplingOutputsDisabled(version, 1) {
		return 0, false
	}
	gasFree := ctx.WithGasMeter(sdk.NewInfiniteGasMeter())
	value, err := k.GetMimir(gasFree, constants.MimirKeyZECSaplingOutputsDisabled)
	if err != nil {
		ctx.Logger().Error("fail to get mimir", "key", constants.MimirKeyZECSaplingOutputsDisabled, "error", err)
		return 0, false
	}
	if !common.ZECSaplingOutputsDisabled(version, value) ||
		!k.HasAdminMimirLock(gasFree, constants.MimirKeyZECSaplingOutputsDisabled) {
		return 0, false
	}
	return value, true
}

// zecSaplingOutputsRecoveryZECBlocks is how many ZEC blocks past the height
// recorded at the switch MAYAChain waits before it recovers a queued ZEC
// outbound that can no longer be paid. Every attempt the signer built for an
// outbound scheduled at or before the switch has the expiry height
// reference + 35 (bifrost expiryHeightDelta), where the reference is the ZEC
// height MAYAChain had observed at the outbound's scheduled height, so at most
// the recorded switch height (plus the few blocks observed within the switch
// block). The signer retires an attempt 10 blocks past its expiry
// (zecExpiryReorgMargin) to ride out reorgs. Outbounds scheduled after the
// switch are never signed with a shielded output. 35 + 10 + 5 spare blocks:
// once the observed ZEC height is past this bound, no attempt paying the
// pre-switch receiver can still be mined, so recovering the outbound cannot
// pay it twice. 50 ZEC blocks is about 21 minutes (25 s blocks since NU7).
const zecSaplingOutputsRecoveryZECBlocks = 50

// zecSaplingOutputsRecoveryReady reports whether queued ZEC outbounds that can
// no longer be paid may be recovered now: the switch is on, the ZEC height
// MAYAChain has observed is zecSaplingOutputsRecoveryZECBlocks past the one
// recorded at the switch, and neither the ZEC chain nor ZEC or global trading
// is halted (the recovery is a swap; a swap refused while halted would refund
// to the vault and drop the claim).
func zecSaplingOutputsRecoveryReady(ctx cosmos.Context, mgr Manager) bool {
	switchHeight, on := zecSaplingOutputsSwitch(ctx, mgr.Keeper(), mgr.GetVersion())
	if !on {
		return false
	}
	zecHeight, err := mgr.Keeper().GetLastChainHeight(ctx, common.ZECChain)
	if err != nil || zecHeight < switchHeight+zecSaplingOutputsRecoveryZECBlocks {
		return false
	}
	k := mgr.Keeper()
	return !k.IsChainHalted(ctx, common.ZECChain) && !k.IsChainTradingHalted(ctx, common.ZECChain) &&
		!k.IsGlobalTradingHalted(ctx)
}

// handleZECSaplingOutputsDisabledAdmin prepares an admin MsgMimir for
// ZECSaplingOutputsDisabled from 1.135.5. A positive value is replaced by the
// ZEC height MAYAChain has observed, which bounds the expiry of every attempt
// signed before the switch (zecSaplingOutputsRecoveryZECBlocks), and the key
// is admin-locked, which marks the value as set under the 1.135.5 rules.
// Values of 0 or below are kept as sent.
//
// The set is refused when the observed ZEC height cannot be read or is not
// positive: the switch is one-way, and a placeholder height would put the
// recovery bound in the past, so unpayable outbounds could be recovered while
// an attempt signed before the switch can still be mined. Admin retries once
// MAYAChain observes ZEC again.
func handleZECSaplingOutputsDisabledAdmin(ctx cosmos.Context, mgr Manager, msg *MsgMimir) error {
	if msg.Value <= 0 {
		return nil
	}
	zecHeight, err := mgr.Keeper().GetLastChainHeight(ctx, common.ZECChain)
	if err != nil {
		return fmt.Errorf("fail to get the observed ZEC height for %s: %w", msg.Key, err)
	}
	if zecHeight <= 0 {
		return fmt.Errorf("no observed ZEC height to record for %s", msg.Key)
	}
	msg.Value = zecHeight
	mgr.Keeper().SetAdminMimirLock(ctx, msg.Key)
	return nil
}

// isZECSaplingOutputsDisabledMimir reports whether key is the
// ZECSaplingOutputsDisabled mimir, which only admin may set from 1.135.5.
func isZECSaplingOutputsDisabledMimir(key string) bool {
	return strings.EqualFold(key, constants.MimirKeyZECSaplingOutputsDisabled)
}

// validateZcashOutboundDestination rejects a new outbound of asset to dest that
// cannot be paid while ZEC Sapling outputs are disabled: a Sapling address, or
// a unified address without a transparent receiver. It applies to L1 ZEC only
// (a synth or trade asset is not paid on the Zcash chain) and passes an empty
// destination, which callers resolve or reject on their own.
func validateZcashOutboundDestination(ctx cosmos.Context, mgr Manager, asset common.Asset, dest common.Address) error {
	if !asset.GetChain().Equals(common.ZECChain) || asset.IsSyntheticAsset() || asset.IsTradeAsset() || dest.IsEmpty() {
		return nil
	}
	if !zecSaplingOutputsDisabled(ctx, mgr.Keeper(), mgr.GetVersion()) {
		return nil
	}
	if _, ok := dest.ZcashTransparentReceiver(mgr.GetVersion()); !ok {
		return fmt.Errorf("ZEC destination %s has no transparent receiver: ZEC outbounds pay transparent receivers only (%s, ZIP 219)", dest, constants.MimirKeyZECSaplingOutputsDisabled)
	}
	return nil
}

// zecRecoverySwapHeld reports whether msg is a ZEC recovery swap the swap
// queue holds back for now: from 1.135.5, while ZEC Sapling outputs are
// disabled, a recovery swap of L1 ZEC (queueRecoverySwap: a BASEChain tx
// carrying the coin, signed by the Asgard module) waits in the queue while
// the swap handler would refuse it for a trading halt. Refused, it would be
// refunded to the vault address it carries and its claim dropped; queued, its
// coin stays counted as owed by the solvency check, so the oversolvency sweep
// cannot take it, and it is swapped once trading resumes.
func zecRecoverySwapHeld(ctx cosmos.Context, mgr Manager, msg *MsgSwap) bool {
	if !msg.Tx.Chain.Equals(common.BASEChain) || len(msg.Tx.Coins) != 1 ||
		!msg.Tx.Coins[0].Asset.GetChain().Equals(common.ZECChain) {
		return false
	}
	k := mgr.Keeper()
	return msg.Signer.Equals(k.GetModuleAccAddress(AsgardName)) &&
		zecSaplingOutputsDisabled(ctx, k, mgr.GetVersion()) && k.IsTradingHalt(ctx, msg)
}

// sendUnrefundableZECToTreasury handles a ZEC refund that has no transparent
// receiver to go to while ZEC Sapling outputs are disabled (neither the refund
// address nor the sender has one). The coin is swapped to CACAO for the
// treasury through the recovery swap the slasher uses for unpayable
// outbounds, which emits a failed_outbound_recovery event naming the inbound,
// so the claim can be settled by hand. While trading is halted the swap is
// queued and held until it resumes (zecRecoverySwapHeld).
func sendUnrefundableZECToTreasury(ctx cosmos.Context, mgr Manager, tx ObservedTx, coin common.Coin) error {
	var vault Vault
	var err error
	if !tx.ObservedPubKey.IsEmpty() {
		vault, err = mgr.Keeper().GetVault(ctx, tx.ObservedPubKey)
		if err != nil {
			return fmt.Errorf("fail to get vault: %w", err)
		}
	} else {
		var active Vaults
		active, err = mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
		if err != nil {
			return fmt.Errorf("fail to get active asgard vaults: %w", err)
		}
		if len(active) == 0 {
			return fmt.Errorf("no active asgard vault")
		}
		vault = active[0]
	}
	toi := TxOutItem{
		Chain:       coin.Asset.GetChain(),
		InHash:      tx.Tx.ID,
		ToAddress:   tx.Tx.FromAddress,
		VaultPubKey: vault.PubKey,
		Coin:        coin,
		Memo:        NewRefundMemo(tx.Tx.ID).String(),
	}
	nativeAsset := common.BaseAsset()
	return newSlasherVCUR(mgr.Keeper(), mgr.EventMgr()).queueRecoverySwap(ctx, mgr, toi, vault, tx.Tx.ID,
		nativeAsset, common.TreasuryAddress, fmt.Sprintf("=:%s:%s", nativeAsset, common.TreasuryAddress), "treasury")
}
