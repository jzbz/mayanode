package mayachain

import (
	"fmt"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

// SetNodeKeysHandler process MsgSetNodeKeys
// MsgSetNodeKeys is used by operators after the node account had been white list , to update the consensus pubkey and node account pubkey
type SetNodeKeysHandler struct {
	mgr Manager
}

// NewSetNodeKeysHandler create a new instance of SetNodeKeysHandler
func NewSetNodeKeysHandler(mgr Manager) SetNodeKeysHandler {
	return SetNodeKeysHandler{
		mgr: mgr,
	}
}

// Run is the main entry point to process MsgSetNodeKeys
func (h SetNodeKeysHandler) Run(ctx cosmos.Context, m cosmos.Msg) (*cosmos.Result, error) {
	msg, ok := m.(*MsgSetNodeKeys)
	if !ok {
		return nil, errInvalidMessage
	}
	if err := h.validate(ctx, *msg); err != nil {
		ctx.Logger().Error("MsgSetNodeKeys failed validation", "error", err)
		return nil, err
	}
	result, err := h.handle(ctx, *msg)
	if err != nil {
		ctx.Logger().Error("fail to process MsgSetNodeKey", "error", err)
	}
	return result, err
}

func (h SetNodeKeysHandler) validate(ctx cosmos.Context, msg MsgSetNodeKeys) error {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.135.0")): // require ed25519 validator consensus keys
		return h.validateV135(ctx, msg)
	case version.GTE(semver.MustParse("1.128.0")):
		return h.validateV128(ctx, msg)
	case version.GTE(semver.MustParse("1.127.0")):
		return h.validateV127(ctx, msg)
	case version.GTE(semver.MustParse("1.124.0")):
		return h.validateV124(ctx, msg)
	case version.GTE(semver.MustParse("1.115.0")):
		return h.validateV115(ctx, msg)
	case version.GTE(semver.MustParse("0.64.0")):
		return h.validateV64(ctx, msg)
	default:
		return errBadVersion
	}
}

// validateV135 is validateV128 with the validator consensus pubkey required to
// be ed25519.
func (h SetNodeKeysHandler) validateV135(ctx cosmos.Context, msg MsgSetNodeKeys) error {
	if err := msg.ValidateBasicV135(); err != nil {
		return err
	}
	return h.validateV128(ctx, msg)
}

func (h SetNodeKeysHandler) validateV128(ctx cosmos.Context, msg MsgSetNodeKeys) error {
	if err := msg.ValidateBasic(); err != nil {
		return err
	}

	nodeAccount, err := h.mgr.Keeper().GetNodeAccount(ctx, msg.Signer)
	if err != nil {
		return cosmos.ErrUnauthorized(fmt.Sprintf("fail to get node account(%s):%s", msg.Signer.String(), err)) // notAuthorized
	}
	if nodeAccount.IsEmpty() {
		return cosmos.ErrUnauthorized(fmt.Sprintf("unauthorized account(%s)", msg.Signer))
	}

	cost := h.mgr.Keeper().GetNativeTxFee(ctx)

	coins := types.NewCoins(types.NewCoin(common.BaseNative.Native(), cosmos.NewIntFromBigInt(cost.BigInt())))
	if !h.mgr.Keeper().HasCoins(ctx, msg.Signer, coins) {
		return cosmos.ErrUnauthorized("not enough balance")
	}

	// Active nodes may only add a missing ed25519 key (no other key changes allowed).
	if nodeAccount.Status == NodeActive {
		isEd25519OnlyUpdate := !msg.PubKeySetSet.Ed25519.IsEmpty() &&
			nodeAccount.PubKeySet.Ed25519.IsEmpty() &&
			msg.ValidatorConsPubKey == nodeAccount.ValidatorConsPubKey &&
			(msg.PubKeySetSet.Secp256k1.IsEmpty() || msg.PubKeySetSet.Secp256k1.Equals(nodeAccount.PubKeySet.Secp256k1))
		if !isEd25519OnlyUpdate {
			return fmt.Errorf("node %s is active, so it can't update itself", nodeAccount.NodeAddress)
		}
	}
	// You should not able to update node address when the node is disabled
	if nodeAccount.Status == NodeDisabled {
		return fmt.Errorf("node %s is disabled, so it can't update itself", nodeAccount.NodeAddress)
	}

	// Only check uniqueness if keys are different from current node's keys.
	// This allows updating individual keys (like ed25519) while keeping others the same.
	// The extra IsEmpty() check on the node's current key handles the case where a node
	// is adding a missing key for the first time (e.g. ed25519 was empty, now being set).
	keysAreSameAsCurrentNode := msg.ValidatorConsPubKey == nodeAccount.ValidatorConsPubKey &&
		(msg.PubKeySetSet.Secp256k1.IsEmpty() || msg.PubKeySetSet.Secp256k1.Equals(nodeAccount.PubKeySet.Secp256k1) || nodeAccount.PubKeySet.Secp256k1.IsEmpty()) &&
		(msg.PubKeySetSet.Ed25519.IsEmpty() || msg.PubKeySetSet.Ed25519.Equals(nodeAccount.PubKeySet.Ed25519) || nodeAccount.PubKeySet.Ed25519.IsEmpty())
	if !keysAreSameAsCurrentNode {
		if err = h.mgr.Keeper().EnsureNodeKeysUnique(ctx, msg.ValidatorConsPubKey, msg.PubKeySetSet); err != nil {
			return err
		}
	}

	addr, err := msg.PubKeySetSet.Secp256k1.GetMayaAddress()
	if err != nil {
		return err
	}
	if !msg.Signer.Equals(addr) {
		return fmt.Errorf("node address must match secp256k1 pubkey")
	}

	// Allow updating individual keys if they are empty in the node account
	// - If msg provides Secp256k1 and node's Secp256k1 is not empty, reject (unless same key)
	// - If msg provides Ed25519 and node's Ed25519 is not empty, reject (unless same key)
	if !msg.PubKeySetSet.Secp256k1.IsEmpty() && !nodeAccount.PubKeySet.Secp256k1.IsEmpty() {
		if !msg.PubKeySetSet.Secp256k1.Equals(nodeAccount.PubKeySet.Secp256k1) {
			return fmt.Errorf("node %s already has secp256k1 pubkey assigned", nodeAccount.NodeAddress)
		}
	}
	if !msg.PubKeySetSet.Ed25519.IsEmpty() && !nodeAccount.PubKeySet.Ed25519.IsEmpty() {
		if !msg.PubKeySetSet.Ed25519.Equals(nodeAccount.PubKeySet.Ed25519) {
			return fmt.Errorf("node %s already has ed25519 pubkey assigned", nodeAccount.NodeAddress)
		}
	}

	return nil
}

func (h SetNodeKeysHandler) handle(ctx cosmos.Context, msg MsgSetNodeKeys) (*cosmos.Result, error) {
	ctx.Logger().Info("handleMsgSetNodeKeys request")
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.128.0")):
		return h.handleV128(ctx, msg)
	case version.GTE(semver.MustParse("1.127.0")):
		return h.handleV127(ctx, msg)
	case version.GTE(semver.MustParse("1.124.0")):
		return h.handleV124(ctx, msg)
	case version.GTE(semver.MustParse("1.105.0")):
		return h.handleV105(ctx, msg)
	case version.GTE(semver.MustParse("0.57.0")):
		return h.handleV57(ctx, msg)
	default:
		return nil, errBadVersion
	}
}

func (h SetNodeKeysHandler) handleV128(ctx cosmos.Context, msg MsgSetNodeKeys) (*cosmos.Result, error) {
	nodeAccount, err := h.mgr.Keeper().GetNodeAccount(ctx, msg.Signer)
	if err != nil {
		ctx.Logger().Error("fail to get node account", "error", err, "address", msg.Signer.String())
		return nil, cosmos.ErrUnauthorized(fmt.Sprintf("%s is not authorized", msg.Signer))
	}

	cost := h.mgr.Keeper().GetNativeTxFee(ctx)
	if !cost.IsZero() {
		err = h.mgr.Keeper().SendFromAccountToModule(ctx, msg.Signer, ReserveName, common.NewCoins(common.NewCoin(common.BaseAsset(), cost)))
		if err != nil {
			return nil, fmt.Errorf("fail to send from signer to Reserve: %w", err)
		}
	}

	// Don't change status if an active node is only adding a missing ed25519 key.
	if nodeAccount.Status != NodeActive {
		nodeAccount.UpdateStatus(NodeStandby, ctx.BlockHeight())
	}

	// Merge keys: only update keys that are provided in msg and empty in nodeAccount
	if !msg.PubKeySetSet.Secp256k1.IsEmpty() {
		nodeAccount.PubKeySet.Secp256k1 = msg.PubKeySetSet.Secp256k1
	}
	if !msg.PubKeySetSet.Ed25519.IsEmpty() {
		nodeAccount.PubKeySet.Ed25519 = msg.PubKeySetSet.Ed25519
	}
	if msg.ValidatorConsPubKey != "" {
		nodeAccount.ValidatorConsPubKey = msg.ValidatorConsPubKey
	}

	if err := h.mgr.Keeper().SetNodeAccount(ctx, nodeAccount); err != nil {
		return nil, fmt.Errorf("fail to save node account: %w", err)
	}

	tx := common.Tx{}
	tx.ID = common.BlankTxID
	tx.FromAddress = nodeAccount.BondAddress
	if err := h.mgr.EventMgr().EmitBondEvent(ctx, h.mgr, common.BaseNative, cost, BondCost, tx); err != nil {
		return nil, fmt.Errorf("fail to emit bond event: %w", err)
	}

	ctx.EventManager().EmitEvent(
		cosmos.NewEvent("set_node_keys",
			cosmos.NewAttribute("node_address", msg.Signer.String()),
			cosmos.NewAttribute("node_secp256k1_pubkey", nodeAccount.PubKeySet.Secp256k1.String()),
			cosmos.NewAttribute("node_ed25519_pubkey", nodeAccount.PubKeySet.Ed25519.String()),
			cosmos.NewAttribute("validator_consensus_pub_key", nodeAccount.ValidatorConsPubKey)))

	return &cosmos.Result{}, nil
}

// SetNodeKeysAnteHandler called by the ante handler to gate mempool entry
// and also during deliver. Store changes will persist if this function
// succeeds, regardless of the success of the transaction.
func SetNodeKeysAnteHandler(ctx cosmos.Context, v semver.Version, k keeper.Keeper, tracker *anteFundsTracker, msg MsgSetNodeKeys) error {
	nodeAccount, err := k.GetNodeAccount(ctx, msg.Signer)
	if err != nil || nodeAccount.IsEmpty() {
		return cosmos.ErrUnauthorized(fmt.Sprintf("unauthorized account(%s)", msg.Signer))
	}
	// claim through the shared tracker, not a bare balance read: delivery
	// charges this fee per msg, so several fee-bearing node msgs in one tx
	// must not all pass on the same balance
	return tracker.claimNativeFee(ctx, v, msg.Signer)
}
