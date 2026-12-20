package mayachain

import (
	"fmt"

	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

type ReBondHandler struct {
	mgr Manager
}

func NewReBondHandler(mgr Manager) *ReBondHandler {
	return &ReBondHandler{mgr: mgr}
}

func (h ReBondHandler) Run(ctx cosmos.Context, m cosmos.Msg) (*cosmos.Result, error) {
	msg, ok := m.(*MsgReBond)
	if !ok {
		return nil, errInvalidMessage
	}

	ctx.Logger().Info("receive MsgRebond",
		"node_address", msg.NodeAddress,
		"request_hash", msg.TxIn.ID,
		"new_address", msg.NewBondProviderAddress,
		"asset", msg.Asset,
		"units", msg.Units,
	)

	if err := h.validate(ctx, *msg); err != nil {
		ctx.Logger().Error("msg rebond fail validation", "error", err)
		return nil, err
	}

	if err := h.handle(ctx, *msg); err != nil {
		ctx.Logger().Error("fail to process msg rebond", "error", err)
		return nil, err
	}

	return &cosmos.Result{}, nil
}

func (h ReBondHandler) validate(ctx cosmos.Context, msg MsgReBond) error {
	if h.mgr.Keeper().GetConfigInt64(ctx, constants.HaltRebond) > 0 {
		return cosmos.ErrUnknownRequest("rebond has been disabled by mimir")
	}
	if err := msg.ValidateBasic(); err != nil {
		return err
	}
	if !msg.TxIn.Coins.IsEmpty() {
		return cosmos.ErrUnknownRequest("rebond message cannot have a non-zero coin amount")
	}
	liquidityPools := GetLiquidityPools(h.mgr.GetVersion())
	if found := common.ContainsAsset(msg.Asset, liquidityPools); !found {
		return cosmos.ErrUnknownRequest("asset is not in valid liquidity pools list")
	}

	nodeAccount, err := h.mgr.Keeper().GetNodeAccount(ctx, msg.NodeAddress)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get node account(%s)", msg.NodeAddress))
	}

	if nodeAccount.Status == NodeUnknown {
		return cosmos.ErrUnknownRequest("node account status is unknown")
	}

	nodeAccountAddress, err := nodeAccount.BondAddress.AccAddress()
	if err != nil {
		return ErrInternal(err, "fail to get node account address")
	}

	if nodeAccountAddress.Equals(msg.Signer) {
		return cosmos.ErrUnknownRequest("node account is not allowed to rebond")
	}

	bondProviders, err := h.mgr.Keeper().GetBondProviders(ctx, msg.NodeAddress)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get bond providers(%s)", msg.NodeAddress))
	}

	if !bondProviders.Has(msg.Signer) {
		return cosmos.ErrUnknownRequest(fmt.Sprintf("%s is not bonded with %s", msg.Signer, msg.NodeAddress))
	}

	if !bondProviders.Has(msg.NewBondProviderAddress) {
		return cosmos.ErrUnknownRequest("new bond address is not whitelisted for node account")
	}

	lp, err := h.mgr.Keeper().GetLiquidityProvider(ctx, msg.Asset, common.Address(msg.Signer.String()))
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get liquidity provider(%s,%s)", msg.Signer, msg.NodeAddress))
	}

	bonded := lp.GetUnitsBondedToNode(msg.NodeAddress)
	if bonded.IsZero() {
		return cosmos.ErrUnknownRequest(fmt.Sprintf("address has not bonded to node %s with asset %s", msg.NodeAddress, msg.Asset))
	}
	if bonded.LT(msg.Units) {
		return cosmos.ErrUnknownRequest(fmt.Sprintf("request rebond units %s is more than bonded units(%s)", msg.Units, bonded))
	}

	return nil
}

func (h ReBondHandler) handle(ctx cosmos.Context, msg MsgReBond) error {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.134.0")):
		return h.handleV134(ctx, msg)
	case version.GTE(semver.MustParse("1.129.0")):
		return h.handleV129(ctx, msg)
	default:
		return errBadVersion
	}
}

func (h ReBondHandler) handleV134(ctx cosmos.Context, msg MsgReBond) error {
	var err error
	var nodeAccount NodeAccount
	nodeAccount, err = h.mgr.Keeper().GetNodeAccount(ctx, msg.NodeAddress)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get node account(%s)", msg.NodeAddress))
	}

	var bp BondProviders
	bp, err = h.mgr.Keeper().GetBondProviders(ctx, msg.NodeAddress)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get bond providers(%s)", msg.NodeAddress))
	}

	// if no providers yet, add node operator bond address to the bond provider list
	if len(bp.Providers) == 0 {
		// no providers yet, add node operator bond address to the bond provider list
		var nodeOpBondAddr cosmos.AccAddress
		nodeOpBondAddr, err = nodeAccount.BondAddress.AccAddress()
		if err != nil {
			return ErrInternal(err, fmt.Sprintf("fail to parse bond address(%s)", nodeAccount.BondAddress))
		}
		p := NewBondProvider(nodeOpBondAddr)
		bp.Providers = append(bp.Providers, p)
		defaultNodeOperationFee := h.mgr.Keeper().GetConfigInt64(ctx, constants.NodeOperatorFee)
		bp.NodeOperatorFee = cosmos.NewUint(uint64(defaultNodeOperationFee))
	}

	bond := nodeAccount.Bond

	oldProvider := bp.Get(msg.Signer)
	newProvider := bp.Get(msg.NewBondProviderAddress)

	if oldProvider.IsEmpty() {
		return cosmos.ErrUnknownRequest("old bond provider not found")
	}

	var oldProviderBond cosmos.Uint
	var lp LiquidityProvider
	lp, err = h.mgr.Keeper().GetLiquidityProvider(ctx, msg.Asset, common.Address(oldProvider.BondAddress.String()))
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get liquidity provider(%s,%s)", oldProvider.BondAddress, msg.NodeAddress))
	}
	oldProviderBond = lp.GetUnitsBondedToNode(msg.NodeAddress)

	if oldProviderBond.IsZero() {
		return cosmos.ErrUnknownRequest("bond is zero")
	}

	if newProvider.IsEmpty() {
		return cosmos.ErrUnknownRequest("new bond provider not found")
	}

	units := msg.Units
	if units.GT(oldProviderBond) {
		return cosmos.ErrUnknownRequest(fmt.Sprintf("request rebond units %s is more than bonded units(%s)", units, oldProviderBond))
	}
	// Reassignment is done in LP units; nodeAccount.Bond is asserted unchanged below.
	// Do not guard on calcLiquidityInCacao() — it can round dust to zero and would strand those positions.

	// Check new provider can receive before mutating old provider
	var newProviderLP LiquidityProvider
	newProviderLP, err = h.mgr.Keeper().GetLiquidityProvider(ctx, msg.Asset, common.Address(msg.NewBondProviderAddress.String()))
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get new provider liquidity provider(%s,%s)", msg.NewBondProviderAddress, msg.NodeAddress))
	}
	if newProviderLP.Units.IsZero() {
		return cosmos.ErrUnknownRequest("new bond provider must have an existing LP for this asset")
	}
	remUnits := newProviderLP.GetRemainingUnits()
	if remUnits.LT(units) {
		return cosmos.ErrUnknownRequest(fmt.Sprintf("new bond provider has insufficient free LP units to receive rebond: has %s free, need %s", remUnits, units))
	}

	// unbond old provider
	lp.Unbond(msg.NodeAddress, units)
	h.mgr.Keeper().SetLiquidityProvider(ctx, lp)

	// add units to new provider's LP bonded to this node
	newProviderLP.Bond(msg.NodeAddress, units)
	h.mgr.Keeper().SetLiquidityProvider(ctx, newProviderLP)
	bp.BondLiquidity(msg.NewBondProviderAddress)

	// if old provider has no bond left (across all pools), pay any pending reward then unbond and remove
	var remainingBond cosmos.Uint
	remainingBond, err = h.mgr.Keeper().CalcLPLiquidityBond(ctx, common.Address(oldProvider.BondAddress.String()), msg.NodeAddress)
	if err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to get remaining bond for provider(%s)", oldProvider.BondAddress))
	}
	if remainingBond.IsZero() {
		if oldProvider.HasRewards() {
			if err = payBondProviderReward(ctx, h.mgr, oldProvider, bp); err != nil {
				return ErrInternal(err, fmt.Sprintf("fail to pay bond provider reward(%s)", oldProvider.BondAddress))
			}
		}
		bp.Unbond(oldProvider.BondAddress)
		bp.Remove(oldProvider.BondAddress)
	}

	if !bond.Equal(nodeAccount.Bond) {
		return fmt.Errorf("node bond changed")
	}

	if err = h.mgr.Keeper().SetNodeAccount(ctx, nodeAccount); err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to save node account(%s)", nodeAccount.String()))
	}

	if err = h.mgr.Keeper().SetBondProviders(ctx, bp); err != nil {
		return ErrInternal(err, fmt.Sprintf("fail to save bond providers(%s)", bp.NodeAddress.String()))
	}

	rebondEvent := NewEventReBond(
		msg.Asset,
		msg.Units,
		msg.TxIn,
		&nodeAccount,
		oldProvider.BondAddress,
		newProvider.BondAddress,
	)

	if err = h.mgr.EventMgr().EmitEvent(ctx, rebondEvent); err != nil {
		return ErrInternal(err, "fail to emit rebond event")
	}

	return nil
}
