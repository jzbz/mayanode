package mayachain

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func canonicalMAYANameMessageV135(msg MsgManageMAYAName) MsgManageMAYAName {
	msg.Name = strings.ToLower(msg.Name)
	if len(msg.SubaffiliateBps) == 1 && len(msg.SubaffiliateName) > 1 {
		bps := msg.SubaffiliateBps[0]
		msg.SubaffiliateBps = make([]cosmos.Uint, len(msg.SubaffiliateName))
		for i := range msg.SubaffiliateBps {
			msg.SubaffiliateBps[i] = bps
		}
	}
	msg.SubaffiliateName = append([]string(nil), msg.SubaffiliateName...)
	for i, name := range msg.SubaffiliateName {
		msg.SubaffiliateName[i] = strings.ToLower(name)
	}
	return msg
}

func (h ManageMAYANameHandler) manageMAYANameV135(ctx cosmos.Context, msg MsgManageMAYAName) (*cosmos.Result, error) {
	msg = canonicalMAYANameMessageV135(msg)
	var err error

	enable, _ := h.mgr.Keeper().GetMimir(ctx, "MAYANames")
	if enable == 0 {
		return nil, fmt.Errorf("MAYANames are currently disabled")
	}

	mn := MAYAName{Name: msg.Name, Owner: msg.Signer, PreferredAsset: common.EmptyAsset}
	exists := h.mgr.Keeper().MAYANameExists(ctx, msg.Name)
	if exists {
		mn, err = h.mgr.Keeper().GetMAYAName(ctx, msg.Name)
		if err != nil {
			return nil, err
		}
	}

	previous := mn
	if !exists {
		// GetMAYAName hides ownership after expiry and MAYA's grace period,
		// but re-registration must still pay the previous owner's available fees.
		previous, err = h.mgr.Keeper().GetMAYANameRecord(ctx, msg.Name)
		if err != nil {
			return nil, err
		}
	}
	// Settle the previous owner's available fees before transfer or re-registration
	// after expiry. NewInternalHandler commits the payout and ownership together.
	if !previous.Owner.Empty() && (!exists || (!msg.Owner.Empty() && !msg.Owner.Equals(previous.Owner))) {
		collector, collectorErr := h.mgr.Keeper().GetAffiliateCollector(ctx, previous.Name)
		if collectorErr != nil {
			return nil, collectorErr
		}
		if err = settleMAYANameCollector(ctx, h.mgr.Keeper(), collector, previous.Owner); err != nil {
			return nil, err
		}
	}

	mn = canonicalMAYANameV135(mn)
	registrationFeePaid := cosmos.ZeroUint()
	fundPaid := cosmos.ZeroUint()

	// check if user is trying to extend expiration
	if !msg.Coin.Amount.IsZero() {
		// check that MAYAName is still valid, can't top up an invalid MAYAName
		if err = h.validateNameV1(msg.Name); err != nil {
			return nil, err
		}
		var addBlocks int64
		// registration fee is for BASEChain addresses only
		if !exists {
			// minus registration fee
			registrationFee := h.mgr.Keeper().GetMAYANameRegisterFee(ctx)
			msg.Coin.Amount = common.SafeSub(msg.Coin.Amount, registrationFee)
			registrationFeePaid = registrationFee
			addBlocks = h.mgr.GetConstants().GetInt64Value(constants.BlocksPerYear) // registration comes with 1 free year
		}
		fundPaid = msg.Coin.Amount
		feePerBlock := h.mgr.Keeper().GetMAYANamePerBlockFee(ctx)
		if feePerBlock.GT(cosmos.ZeroUint()) {
			addBlocks += (int64(msg.Coin.Amount.Uint64()) / int64(feePerBlock.Uint64()))
		}
		if mn.ExpireBlockHeight < ctx.BlockHeight() {
			mn.ExpireBlockHeight = ctx.BlockHeight() + addBlocks
		} else {
			mn.ExpireBlockHeight += addBlocks
		}
	}

	// check if we need to reduce the expire time, upon user request
	if msg.ExpireBlockHeight > 0 && msg.ExpireBlockHeight < mn.ExpireBlockHeight {
		mn.ExpireBlockHeight = msg.ExpireBlockHeight
	}

	shouldTriggerPreferredAssetSwap := false
	// check if we need to update the preferred asset
	if (mn.PreferredAsset.IsNativeBase() || !mn.PreferredAsset.Equals(msg.PreferredAsset)) && !msg.PreferredAsset.IsEmpty() {
		if msg.PreferredAsset.IsNativeBase() {
			// if preferred asset is cacao then clear the preferred asset (fees will be sent directly to native alias)
			mn.PreferredAsset = common.EmptyAsset
			// send any remaining funds from affiliate collector to the cacao alias (or to the owner)
			if err = releaseAffiliateCollector(ctx, h.mgr, mn); err != nil {
				return nil, err
			}
		} else {
			// if previous preferred asset is cacao or empty,
			// try to trigger preferred asset swap
			// as aff fees could have been accumulated in V112
			// if cacao was set as preferred asset pre V112
			if mn.PreferredAsset.IsNativeBase() || mn.PreferredAsset.IsEmpty() {
				if err = releaseAffiliateCollector(ctx, h.mgr, mn); err != nil {
					return nil, err
				}
				shouldTriggerPreferredAssetSwap = true
			}
			mn.PreferredAsset = msg.PreferredAsset
		}
	}

	// update address if provided
	if !msg.Chain.IsEmpty() {
		mn.SetAlias(msg.Chain, msg.Address)
	}

	// Update owner if it has changed
	// Also, if owner has changed, null out the PreferredAsset/Aliases so the new owner is forced to reset it.
	if !msg.Owner.Empty() && !bytes.Equal(msg.Owner, mn.Owner) {
		mn.Owner = msg.Owner
		mn.PreferredAsset = common.EmptyAsset
		mn.Aliases = []MAYANameAlias{}
	}

	// check if we need to change the default affiliate fee bps
	if !msg.AffiliateBps.Equal(EmptyBps) && mn.GetAffiliateBps() != msg.AffiliateBps {
		mn.SetAffiliateBps(msg.AffiliateBps)
	}

	h.mgr.Keeper().SetMAYAName(ctx, mn)

	// set the subaffiliates & subaffiliates' fees
	if len(msg.SubaffiliateName) != 0 {
		if err = h.manageSubAffiliatesV135(ctx, msg, mn); err != nil {
			return &cosmos.Result{}, err
		}
	}

	evt := NewEventMAYAName(mn.Name, msg.Chain, msg.Address, registrationFeePaid, fundPaid, mn.ExpireBlockHeight, mn.Owner, msg.AffiliateBps.BigInt().Int64(), msg.SubaffiliateName, msg.SubaffiliateBps)
	if err = h.mgr.EventMgr().EmitEvent(ctx, evt); nil != err {
		ctx.Logger().Error("fail to emit MAYAName event", "error", err)
	}

	// check if we need to update the preferred asset
	if shouldTriggerPreferredAssetSwap {
		swapindex := 0
		if err = checkAndTriggerPreferredAssetSwap(ctx, h.mgr, mn, &swapindex); err != nil {
			ctx.Logger().Error("failed to check and trigger preferred asset swap", "error", err)
		}
	}

	return &cosmos.Result{}, nil
}

func (h ManageMAYANameHandler) validateMAYANameV135(ctx cosmos.Context, msg MsgManageMAYAName) error {
	if err := msg.ValidateBasicV135(h.mgr.GetVersion()); err != nil {
		return err
	}
	msg = canonicalMAYANameMessageV135(msg)
	if err := msg.ValidateBasicV135(h.mgr.GetVersion()); err != nil {
		return err
	}
	exists := h.mgr.Keeper().MAYANameExists(ctx, msg.Name)
	var mn types.MAYAName
	var err error
	if !exists {
		// mayaname doesn't appear to exist, let's validate the name
		if err = h.validateNameV1(msg.Name); err != nil {
			return err
		}

		registrationFee := h.mgr.Keeper().GetMAYANameRegisterFee(ctx)
		if msg.Coin.Amount.LT(registrationFee) {
			return fmt.Errorf("not enough funds, needed registration fee %s, got %s", registrationFee, msg.Coin.Amount)
		}
	} else {
		mn, err = h.mgr.Keeper().GetMAYAName(ctx, msg.Name)
		if err != nil {
			return err
		}
		// If this mayaname is already owned, check signer has ownership.
		if !mn.Owner.Equals(msg.Signer) {
			return fmt.Errorf("no authorization: owned by %s", mn.Owner)
		}
		// explicit height in the memo can only reduce expiration
		if mn.ExpireBlockHeight < msg.ExpireBlockHeight {
			return errors.New("cannot artificially inflate expire block height")
		}
	}

	mn = canonicalMAYANameV135(mn)

	// validate preferred asset pool exists and is active except when preferred asset is cacao
	if !msg.PreferredAsset.IsEmpty() && !msg.PreferredAsset.IsNative() {
		// alias must exist for preferred asset or must be set with this msg
		if mn.GetAlias(msg.PreferredAsset.GetChain()).IsEmpty() && !msg.Chain.Equals(msg.PreferredAsset.GetChain()) {
			return fmt.Errorf("alias for preferred asset %s not set", msg.PreferredAsset)
		}
		if !h.mgr.Keeper().PoolExist(ctx, msg.PreferredAsset) {
			return fmt.Errorf("pool %s does not exist", msg.PreferredAsset)
		}
		pool, err2 := h.mgr.Keeper().GetPool(ctx, msg.PreferredAsset)
		if err2 != nil {
			return err2
		}
		if pool.Status != PoolAvailable {
			return fmt.Errorf("pool %s is not available", msg.PreferredAsset)
		}
	}

	maxAffiliateFeeBasisPoints := uint64(h.mgr.Keeper().GetConfigInt64(ctx, constants.MaxAffiliateFeeBasisPoints))
	if !msg.AffiliateBps.Equal(EmptyBps) && msg.AffiliateBps.GT(cosmos.NewUint(maxAffiliateFeeBasisPoints)) {
		return fmt.Errorf("affiliate fee basis points must not exceed %d", maxAffiliateFeeBasisPoints)
	}

	// Maintenance and deletion-only updates must remain possible on a poisoned
	// legacy graph. Only additions/increases require a safe reachable subtree.
	existingBps := make(map[string]cosmos.Uint)
	for _, sub := range mn.Subaffiliates {
		old, ok := existingBps[sub.Name]
		if !ok {
			old = cosmos.ZeroUint()
		}
		existingBps[sub.Name] = old.Add(sub.Bps)
	}
	grows := false
	// verify new subaffiliate names
	subaffiliateNameExists := make(map[string]bool)
	for i, subaffiliateName := range msg.SubaffiliateName {
		// subaffiliate mayaname must exist or it must be a valid maya address
		old, present := existingBps[subaffiliateName]
		bps := msg.SubaffiliateBps[i]
		if !bps.IsZero() && (!present || bps.GT(old)) {
			grows = true
			if _, err = FetchAddress(ctx, h.mgr.Keeper(), subaffiliateName, common.BASEChain); err != nil {
				return fmt.Errorf("invalid affiliate mayaname or address: %w", err)
			}
		}
		if subaffiliateNameExists[subaffiliateName] {
			return fmt.Errorf("duplicate subaffiliate: %s", subaffiliateName)
		}
		subaffiliateNameExists[subaffiliateName] = true

	}

	// first, calculate the sum of the existing sub-affiliates, excluding those whose names are in the set of new sub-affiliates
	sum := cosmos.ZeroUint()
	if exists {
		for _, sub := range mn.Subaffiliates {
			if !subaffiliateNameExists[sub.Name] {
				sum = sum.Add(sub.Bps)
			}
		}
	}

	// now add the new sub-affiliates bps'
	for _, subaffiliateBps := range msg.SubaffiliateBps {
		sum = sum.Add(subaffiliateBps)
	}

	// verify whether sum of all subaffiliate bps don't exceed 100%
	if sum.GT(cosmos.NewUint(constants.MaxBasisPts)) {
		return fmt.Errorf("the total basis points for subaffiliates must not exceed %d", constants.MaxBasisPts)
	}

	newOwner := msg.Owner
	if !exists {
		if newOwner.Empty() {
			newOwner = msg.Signer
		}
	} else if newOwner.Equals(mn.Owner) {
		newOwner = nil
	}
	// A module cannot receive ownership: late collector earnings could prevent
	// re-registration after expiry because settlement cannot pay a module owner.
	if !newOwner.Empty() {
		if err = validateAffiliateCollectorOwner(ctx, h.mgr.Keeper(), newOwner); err != nil {
			return fmt.Errorf("invalid MAYAName owner: %w", err)
		}
	}

	if !exists {
		mn = MAYAName{Name: msg.Name}
	}
	mn = canonicalMAYANameV135(mn)
	if err = updateMAYANameSubaffiliatesV135(&mn, msg); err != nil {
		return err
	}
	if !grows {
		return nil
	}
	_, err = walkMAYANameGraphV135(mn, func(name string) (MAYAName, bool, error) {
		if name == mn.Name {
			return mn, true, nil
		}
		if !h.mgr.Keeper().MAYANameExists(ctx, name) {
			return MAYAName{}, false, nil
		}
		n, e := h.mgr.Keeper().GetMAYAName(ctx, name)
		return n, true, e
	})
	return err
}

// Apply the final replacement once rather than validating transient intermediate
// sums. Updating/removing a canonical identity repairs duplicate legacy aliases.
func updateMAYANameSubaffiliatesV135(mn *MAYAName, msg MsgManageMAYAName) error {
	for i, name := range msg.SubaffiliateName {
		out := make([]types.MAYANameSubaffiliate, 0, len(mn.Subaffiliates)+1)
		inserted := false
		for _, sub := range mn.Subaffiliates {
			if strings.EqualFold(sub.Name, name) {
				if !inserted && !msg.SubaffiliateBps[i].IsZero() {
					out = append(out, types.MAYANameSubaffiliate{Name: name, Bps: msg.SubaffiliateBps[i]})
					inserted = true
				}
			} else {
				out = append(out, sub)
			}
		}
		if !inserted && !msg.SubaffiliateBps[i].IsZero() {
			out = append(out, types.MAYANameSubaffiliate{Name: name, Bps: msg.SubaffiliateBps[i]})
		}
		mn.Subaffiliates = out
	}
	return nil
}

func (h ManageMAYANameHandler) manageSubAffiliatesV135(ctx cosmos.Context, msg MsgManageMAYAName, mn MAYAName) error {
	if err := updateMAYANameSubaffiliatesV135(&mn, msg); err != nil {
		return err
	}
	h.mgr.Keeper().SetMAYAName(ctx, mn)
	return nil
}
