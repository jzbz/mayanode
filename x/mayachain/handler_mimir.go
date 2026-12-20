package mayachain

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

var (
	mimirValidKeyV95  = regexp.MustCompile(constants.MimirKeyRegex).MatchString
	mimirValidKeyV109 = regexp.MustCompile(constants.MimirKeyRegexV109).MatchString
)

// MimirHandler is to handle admin messages
type MimirHandler struct {
	mgr Manager
}

// NewMimirHandler create new instance of MimirHandler
func NewMimirHandler(mgr Manager) MimirHandler {
	return MimirHandler{
		mgr: mgr,
	}
}

// Run is the main entry point to execute mimir logic
func (h MimirHandler) Run(ctx cosmos.Context, m cosmos.Msg) (*cosmos.Result, error) {
	msg, ok := m.(*MsgMimir)
	if !ok {
		return nil, errInvalidMessage
	}
	if err := h.validate(ctx, *msg); err != nil {
		ctx.Logger().Error("msg mimir failed validation", "error", err)
		return nil, err
	}
	if err := h.handle(ctx, *msg); err != nil {
		ctx.Logger().Error("fail to process msg set mimir", "error", err)
		return nil, err
	}

	return &cosmos.Result{}, nil
}

func (h MimirHandler) validate(ctx cosmos.Context, msg MsgMimir) error {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // REVSHARE
		return h.validateV136(ctx, msg)
	case version.GTE(semver.MustParse("1.135.0")): // mimir-v2
		return h.validateV135(ctx, msg)
	case version.GTE(semver.MustParse("1.124.0")):
		return h.validateV124(ctx, msg)
	case version.GTE(semver.MustParse("1.109.0")):
		return h.validateV109(ctx, msg)
	case version.GTE(semver.MustParse("1.95.0")):
		return h.validateV95(ctx, msg)
	default:
		return errBadVersion
	}
}

func (h MimirHandler) validateV136(ctx cosmos.Context, msg MsgMimir) error {
	if err := h.validateV135(ctx, msg); err != nil {
		return err
	}
	// REVSHARE-<mayaname> needs an existing MAYAName and a value within the
	// cap. A negative value deletes the key or withdraws a node vote, so it
	// stays allowed after the MAYAName expires.
	upperKey := strings.ToUpper(msg.Key)
	if name, ok := strings.CutPrefix(upperKey, "REVSHARE-"); ok && msg.Value >= 0 {
		if !h.mgr.Keeper().MAYANameExists(ctx, name) {
			return cosmos.ErrUnknownRequest("REVSHARE mimir requires an existing MAYAName")
		}
		if msg.Value > constants.RevShareMaxBps {
			return cosmos.ErrUnknownRequest(fmt.Sprintf("REVSHARE value must be at most %d bps", constants.RevShareMaxBps))
		}
	}
	return nil
}

func (h MimirHandler) validateV135(ctx cosmos.Context, msg MsgMimir) error {
	if err := msg.ValidateBasic(); err != nil {
		return err
	}
	// 128 fits COMPROMISEDVAULT-<pubkey> (thornode parity).
	if !mimirValidKeyV109(msg.Key) || len(msg.Key) > 128 {
		return cosmos.ErrUnknownRequest("invalid mimir key")
	}
	if err := validateMimirAuth(ctx, h.mgr.Keeper(), msg); err != nil {
		return err
	}
	if !isAdmin(msg.Signer) && isNetworkManagedMimirV135(msg.Key) {
		return cosmos.ErrUnauthorized(fmt.Sprintf("%s is set by the network, not by node votes", msg.Key))
	}
	// From 1.135.5 ZECSaplingOutputsDisabled changes which ZEC receiver the
	// network pays; admin sets it at the NU8 activation, node votes never do.
	// It is one-way: once admin set it under the 1.135.5 rules, it can be
	// neither changed nor deleted, because outbounds signed for a transparent
	// receiver, and the recovery bound it records, rely on it staying on.
	if isZECSaplingOutputsDisabledMimir(msg.Key) && h.mgr.GetVersion().GTE(semver.MustParse("1.135.5")) {
		if !isAdmin(msg.Signer) {
			return cosmos.ErrUnauthorized(fmt.Sprintf("%s is set by admin, not by node votes", msg.Key))
		}
		if _, on := zecSaplingOutputsSwitch(ctx, h.mgr.Keeper(), h.mgr.GetVersion()); on {
			return cosmos.ErrUnauthorized(fmt.Sprintf("%s is already set and cannot be changed or deleted", msg.Key))
		}
	}
	return nil
}

// isNetworkManagedMimirV135 reports mimir keys the network writes itself
// (solvency halts, the global node pause) or that turn its safety checks off.
// Nodes could not vote on any of them before 1.135, and an operational
// plurality must not be able to clear or block them; admin still can.
func isNetworkManagedMimirV135(key string) bool {
	key = strings.ToUpper(key)
	return strings.HasPrefix(key, "SOLVENCYHALT") ||
		strings.HasPrefix(key, "STOPSOLVENCYCHECK") ||
		key == "NODEPAUSECHAINGLOBAL"
}

func (h MimirHandler) handle(ctx cosmos.Context, msg MsgMimir) error {
	ctx.Logger().Info("handleMsgMimir request", "node", msg.Signer, "key", msg.Key, "value", msg.Value)
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.135.0")): // mimir-v2
		return h.handleV135(ctx, msg)
	case version.GTE(semver.MustParse("1.124.0")):
		return h.handleV124(ctx, msg)
	case version.GTE(semver.MustParse("1.92.0")):
		return h.handleV92(ctx, msg)
	default:
		ctx.Logger().Error(errInvalidVersion.Error())
		return errBadVersion
	}
}

func (h MimirHandler) handleV135(ctx cosmos.Context, msg MsgMimir) error {
	// Get the current Mimir key value if it exists.
	currentMimirValue, err := h.mgr.Keeper().GetMimir(ctx, msg.Key)
	if err != nil {
		ctx.Logger().Error("fail to get mimir", "error", err)
	}

	if isAdmin(msg.Signer) {
		if isZECSaplingOutputsDisabledMimir(msg.Key) && h.mgr.GetVersion().GTE(semver.MustParse("1.135.5")) {
			if zecErr := handleZECSaplingOutputsDisabledAdmin(ctx, h.mgr, &msg); zecErr != nil {
				return zecErr
			}
		}
		return h.handleAdmin(ctx, msg, currentMimirValue)
	}

	// Cost and emitting of SetNodeMimir, even if a duplicate
	// (for instance if needed to confirm a new supermajority after a node number decrease).
	var nodeAccount keeper.NodeAccount
	nodeAccount, err = h.mgr.Keeper().GetNodeAccount(ctx, msg.Signer)
	if err != nil {
		ctx.Logger().Error("fail to get node account", "error", err, "address", msg.Signer.String())
		return cosmos.ErrUnauthorized(fmt.Sprintf("%s is not authorized", msg.Signer))
	}
	var c int64
	c, err = h.mgr.Keeper().GetMimir(ctx, constants.NativeTransactionFee.String())
	if err != nil {
		ctx.Logger().Error("fail to get mimir", "error", err)
	}
	if c < 0 {
		c = h.mgr.GetConstants().GetInt64Value(constants.NativeTransactionFee)
	}
	cost := cosmos.NewUint(uint64(c))
	coin := common.NewCoin(common.BaseNative, cost)
	if !cost.IsZero() {
		if err = h.mgr.Keeper().SendFromAccountToModule(ctx, nodeAccount.NodeAddress, ReserveName, common.NewCoins(coin)); err != nil {
			ctx.Logger().Error("fail to transfer funds from bond to reserve", "error", err)
			return err
		}
	}
	// A negative vote withdraws the node's vote instead of counting as a value.
	if msg.Value < 0 {
		if err = h.mgr.Keeper().DeleteNodeMimir(ctx, msg.Key, msg.Signer); err != nil {
			ctx.Logger().Error("fail to delete node mimir", "error", err)
			return err
		}
	} else if err = h.mgr.Keeper().SetNodeMimir(ctx, msg.Key, msg.Value, msg.Signer); err != nil {
		ctx.Logger().Error("fail to save node mimir", "error", err)
		return err
	}
	nodeMimirEvent := NewEventSetNodeMimir(strings.ToUpper(msg.Key), strconv.FormatInt(msg.Value, 10), msg.Signer.String())
	if err = h.mgr.EventMgr().EmitEvent(ctx, nodeMimirEvent); err != nil {
		ctx.Logger().Error("fail to emit set_node_mimir event", "error", err)
		return err
	}
	tx := common.Tx{}
	tx.ID = common.BlankTxID
	tx.ToAddress = common.Address(nodeAccount.String())
	if err = h.mgr.EventMgr().EmitBondEvent(ctx, h.mgr, common.BaseNative, cost, BondCost, tx); err != nil {
		ctx.Logger().Error("fail to emit bond event", "error", err)
		return err
	}

	// If the Mimir key is already the submitted value, or the vote was a
	// withdrawal, don't do anything further.
	if msg.Value == currentMimirValue || msg.Value < 0 {
		return nil
	}
	// An admin-set value is not overwritten by node votes until admin deletes it.
	if h.mgr.Keeper().HasAdminMimirLock(ctx, msg.Key) {
		return nil
	}

	// Get the current Active Node supermajority Mimir key value if it exists.
	// This code needs to be duplicated, since run either for Admin or only after SetNodeMimir.
	var nodeMimirs keeper.NodeMimirs
	nodeMimirs, err = h.mgr.Keeper().GetNodeMimirs(ctx, msg.Key)
	if err != nil {
		ctx.Logger().Error("fail to get node mimirs", "error", err)
		return err
	}
	var activeNodes keeper.NodeAccounts
	activeNodes, err = h.mgr.Keeper().ListActiveValidators(ctx)
	if err != nil {
		ctx.Logger().Error("fail to list active validators", "error", err)
		return err
	}

	var effectiveValue int64
	if h.mgr.Keeper().IsOperationalMimir(msg.Key) {
		// A value of -1 indicates either a tie or that no values satisfy the required minimum votes.
		operationalVotesMin := h.mgr.GetConfigInt64(ctx, constants.OperationalVotesMin)
		effectiveValue = nodeMimirs.ValueOfOperational(msg.Key, operationalVotesMin, activeNodes.GetNodeAddresses())
	} else {
		// Economic Mimir, so require supermajority to set.
		var currentlyHasSuperMajority bool
		effectiveValue, currentlyHasSuperMajority = nodeMimirs.HasSuperMajority(msg.Key, activeNodes.GetNodeAddresses())
		if !currentlyHasSuperMajority {
			effectiveValue = -1
		}
	}
	// If the effective value is negative (used to signal no effective value), change nothing.
	if effectiveValue < 0 {
		return nil
	}
	// If the current Mimir value is already the effective value, change nothing.
	if currentMimirValue == effectiveValue {
		return nil
	}
	// If the MsgMimir value doesn't match the effective value, change nothing.
	if msg.Value != effectiveValue {
		return nil
	}
	// Reaching this point indicates a new mimir value is to be set.
	h.mgr.Keeper().SetMimir(ctx, msg.Key, effectiveValue)
	if isIBCTransferMimir(msg.Key) {
		h.setIBCTransfer(ctx, msg.Key, effectiveValue)
	}
	mimirEvent := NewEventSetMimir(strings.ToUpper(msg.Key), strconv.FormatInt(effectiveValue, 10))
	if err = h.mgr.EventMgr().EmitEvent(ctx, mimirEvent); err != nil {
		ctx.Logger().Error("fail to emit set_mimir event", "error", err)
	}

	return nil
}

func (h MimirHandler) handleAdmin(ctx cosmos.Context, msg MsgMimir, currentMimirValue int64) error {
	// Lock before the equal-value return, so an admin can take over a value
	// set before 1.135 or by the network by re-sending it.
	if msg.Value >= 0 && h.mgr.Keeper().IsOperationalMimir(msg.Key) {
		h.mgr.Keeper().SetAdminMimirLock(ctx, msg.Key)
	}
	// If the Mimir key is already the submitted value, don't do anything further.
	if msg.Value == currentMimirValue {
		return nil
	}
	nodeMimirs, err := h.mgr.Keeper().GetNodeMimirs(ctx, msg.Key)
	if err != nil {
		ctx.Logger().Error("fail to get node mimirs", "error", err)
		return err
	}
	activeNodes, err := h.mgr.Keeper().ListActiveValidators(ctx)
	if err != nil {
		ctx.Logger().Error("fail to list active validators", "error", err)
		return err
	}
	currentSuperMajorityValue, currentlyHasSuperMajority := nodeMimirs.HasSuperMajority(msg.Key, activeNodes.GetNodeAddresses())
	if currentlyHasSuperMajority && (msg.Value != currentSuperMajorityValue) {
		ctx.Logger().With("key", msg.Key).
			With("consensus_value", currentSuperMajorityValue).
			With("admin_value", msg.Value).
			Info("admin override of supermajority node-voted mimir value")
	}
	// Deleting or setting Mimir key value, and emitting a SetMimir event.
	// An admin-set operational value (halts, pauses, ...) takes precedence over
	// node votes until admin deletes it; deleting releases it back to the nodes.
	if msg.Value < 0 {
		_ = h.mgr.Keeper().DeleteMimir(ctx, msg.Key)
		h.mgr.Keeper().DeleteAdminMimirLock(ctx, msg.Key)
	} else {
		h.mgr.Keeper().SetMimir(ctx, msg.Key, msg.Value)
	}
	if isIBCTransferMimir(msg.Key) {
		h.setIBCTransfer(ctx, msg.Key, msg.Value)
	}
	mimirEvent := NewEventSetMimir(strings.ToUpper(msg.Key), strconv.FormatInt(msg.Value, 10))
	if err := h.mgr.EventMgr().EmitEvent(ctx, mimirEvent); err != nil {
		ctx.Logger().Error("fail to emit set_mimir event", "error", err)
		return nil
	}

	return nil
}

func isIBCTransferMimir(key string) bool {
	key = strings.ToUpper(key)
	return key == "IBCRECEIVEENABLED" || key == "IBCSENDENABLED"
}

func (h MimirHandler) setIBCTransfer(ctx cosmos.Context, key string, value int64) {
	params := h.mgr.Keeper().GetIBCTransferParams(ctx)
	if strings.ToUpper(key) == "IBCRECEIVEENABLED" {
		if value == 1 {
			params.ReceiveEnabled = true
		} else if value == 0 {
			params.ReceiveEnabled = false
		}
		h.mgr.Keeper().SetIBCTransferParams(ctx, params)
	} else if strings.ToUpper(key) == "IBCSENDENABLED" {
		if value == 1 {
			params.SendEnabled = true
		} else if value == 0 {
			params.SendEnabled = false
		}
		h.mgr.Keeper().SetIBCTransferParams(ctx, params)
	}
}

// MimirAnteHandler called by the ante handler to gate mempool entry
// and also during deliver. Store changes will persist if this function
// succeeds, regardless of the success of the transaction.
// Mirrors the handler's authorization for the given version: from mimir-v2
// (validateV135) admins pass the admin deny list and active nodes may vote on
// any key; before it (validateV124) admins may set any mimir key and active
// nodes may only set symbolic (ACCEPT_-prefixed) node mimir values.
func MimirAnteHandler(ctx cosmos.Context, v semver.Version, k keeper.Keeper, msg MsgMimir) error {
	if v.GTE(semver.MustParse("1.135.0")) { // mimir-v2
		return validateMimirAuth(ctx, k, msg)
	}
	for _, admin := range ADMINS {
		addr, err := cosmos.AccAddressFromBech32(admin)
		if err == nil && msg.Signer.Equals(addr) {
			return nil
		}
	}
	if !isSignedByActiveNodeAccounts(ctx, k, msg.GetSigners()) {
		return cosmos.ErrUnauthorized(fmt.Sprintf("%s is not authorized", msg.Signer))
	}
	if !strings.HasPrefix(msg.Key, constants.SymbolicNodeMimirValue) {
		return errInvalidSymbolicNodeMimirValue
	}
	return nil
}

func isAdmin(acc cosmos.AccAddress) bool {
	for _, admin := range ADMINS {
		addr, err := cosmos.AccAddressFromBech32(admin)
		if err == nil && acc.Equals(addr) {
			return true
		}
	}
	return false
}

func isAdminAllowedForMimir(key string) bool {
	return !matchesMimirDenyList(adminMimirDenyList, key)
}

func matchesMimirDenyList(denyList []*regexp.Regexp, key string) bool {
	for _, denyPattern := range denyList {
		if denyPattern.MatchString(key) {
			return true
		}
	}
	return false
}

func validateMimirAuth(ctx cosmos.Context, k keeper.Keeper, msg MsgMimir) error {
	if isAdmin(msg.Signer) {
		// If the signer is an admin key, check the admin access controls for this mimir.
		if !isAdminAllowedForMimir(msg.Key) {
			return cosmos.ErrUnauthorized(fmt.Sprintf("%s cannot set this mimir key", msg.Signer))
		}
	} else if !isSignedByActiveNodeAccounts(ctx, k, msg.GetSigners()) {
		return cosmos.ErrUnauthorized(fmt.Sprintf("%s is not authorized", msg.Signer))
	}
	return nil
}
