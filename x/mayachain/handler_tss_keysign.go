package mayachain

import (
	"context"
	"fmt"
	"strings"

	"github.com/armon/go-metrics"
	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/telemetry"
	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

// TssKeysignHandler is design to process MsgTssKeysignFail
type TssKeysignHandler struct {
	mgr Manager
}

// NewTssKeysignHandler create a new instance of TssKeysignHandler
// when a signer fail to join tss keysign , thorchain need to slash the node account
func NewTssKeysignHandler(mgr Manager) TssKeysignHandler {
	return TssKeysignHandler{
		mgr: mgr,
	}
}

// Run is the main entry to process MsgTssKeysignFail
func (h TssKeysignHandler) Run(ctx cosmos.Context, m cosmos.Msg) (*cosmos.Result, error) {
	msg, ok := m.(*MsgTssKeysignFail)
	if !ok {
		return nil, errInvalidMessage
	}
	err := h.validate(ctx, *msg)
	if err != nil {
		ctx.Logger().Error("MsgTssKeysignFail failed validation", "error", err)
		return nil, err
	}
	result, err := h.handle(ctx, *msg)
	if err != nil {
		ctx.Logger().Error("failed to process MsgTssKeysignFail", "error", err)
	}
	return result, err
}

func (h TssKeysignHandler) validate(ctx cosmos.Context, msg MsgTssKeysignFail) error {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.135.0")): // accept tss-lib v3 ECDSA rounds 8 and 9
		return h.validateV135(ctx, msg)
	case version.GTE(semver.MustParse("1.130.0")): // security/tss-keysign-fixes
		return h.validateV130(ctx, msg)
	case version.GTE(semver.MustParse("1.104.0")):
		return h.validateV104(ctx, msg)
	case version.GTE(semver.MustParse("0.70.0")):
		return h.validateV70(ctx, msg)
	}
	return errBadVersion
}

// validTssKeysignRoundsV135 contains the set of valid TSS keysign round identifiers.
// tss-lib v3 ECDSA keysign has nine rounds, so blames from rounds 8 and 9 must be
// accepted; rejecting them let a node abort the terminal round without penalty.
var validTssKeysignRoundsV135 = map[string]bool{
	tssMessages.KEYSIGN1aUnicast: true,
	tssMessages.KEYSIGN1b:        true,
	tssMessages.KEYSIGN2Unicast:  true,
	tssMessages.KEYSIGN3:         true,
	tssMessages.KEYSIGN4:         true,
	tssMessages.KEYSIGN5:         true,
	tssMessages.KEYSIGN6:         true,
	tssMessages.KEYSIGN7:         true,
	tssMessages.KEYSIGN8:         true,
	tssMessages.KEYSIGN9:         true,
	tssMessages.EDDSAKEYSIGN1:    true,
	tssMessages.EDDSAKEYSIGN2:    true,
	tssMessages.EDDSAKEYSIGN3:    true,
}

func (h TssKeysignHandler) validateV135(ctx cosmos.Context, msg MsgTssKeysignFail) error {
	if err := msg.ValidateBasic(); err != nil {
		return err
	}
	m, err := NewMsgTssKeysignFail(msg.Height, msg.Blame, msg.Memo, msg.Coins, msg.Signer, msg.PubKey)
	if err != nil {
		ctx.Logger().Error("fail to reconstruct keysign fail msg", "error", err)
		return err
	}
	if !strings.EqualFold(m.ID, msg.ID) {
		return cosmos.ErrUnknownRequest("invalid keysign fail message")
	}
	if !isSignedByActiveNodeAccounts(ctx, h.mgr.Keeper(), msg.GetSigners()) {
		shouldAccept := false
		var vaults Vaults
		vaults, err = h.mgr.Keeper().GetAsgardVaultsByStatus(ctx, RetiringVault)
		if err != nil {
			return ErrInternal(err, "fail to get retiring vaults")
		}
		if len(vaults) > 0 {
			for _, signer := range msg.GetSigners() {
				var nodeAccount NodeAccount
				nodeAccount, err = h.mgr.Keeper().GetNodeAccount(ctx, signer)
				if err != nil {
					return ErrInternal(err, "fail to get node account")
				}

				for _, v := range vaults {
					if v.GetMembership().Contains(nodeAccount.PubKeySet.Secp256k1) {
						shouldAccept = true
						break
					}
				}
				if shouldAccept {
					break
				}
			}
		}
		if !shouldAccept {
			return cosmos.ErrUnauthorized("not authorized")
		}
		ctx.Logger().Info("keysign failure message from retiring vault member, should accept")
	}

	var active NodeAccounts
	active, err = h.mgr.Keeper().ListActiveValidators(ctx)
	if err != nil {
		return wrapError(ctx, err, "fail to get list of active node accounts")
	}
	allowWideBlame := h.mgr.Keeper().GetConfigInt64(ctx, constants.AllowWideBlame)
	if allowWideBlame == 0 && !HasSimpleMajority(len(active)-len(msg.Blame.BlameNodes), len(active)) {
		ctx.Logger().Error("blame cast too wide", "blame", len(msg.Blame.BlameNodes))
		return fmt.Errorf("blame cast too wide: %d/%d", len(msg.Blame.BlameNodes), len(active))
	}

	// bifrosts before 1.135 report fully qualified tss-lib v3 message names
	round := types.CanonicalTssRound(msg.Blame.Round, "")
	if round != "" && !validTssKeysignRoundsV135[round] {
		return cosmos.ErrUnknownRequest("invalid blame round: " + msg.Blame.Round)
	}
	return nil
}

func (h TssKeysignHandler) handle(ctx cosmos.Context, msg MsgTssKeysignFail) (*cosmos.Result, error) {
	ctx.Logger().Info("handle MsgTssKeysignFail request", "ID", msg.ID, "signer", msg.Signer, "pubkey", msg.PubKey, "blame", msg.Blame.String())
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.135.0")): // freeze on the tss-lib v3 ECDSA terminal round
		return h.handleV135(ctx, msg)
	case version.GTE(semver.MustParse("1.130.0")): // security/tss-keysign-fixes
		return h.handleV130(ctx, msg)
	case version.GTE(semver.MustParse("1.124.0")):
		return h.handleV124(ctx, msg)
	case version.GTE(semver.MustParse("1.115.0")):
		return h.handleV115(ctx, msg)
	case version.GTE(semver.MustParse("1.104.0")):
		return h.handleV104(ctx, msg)
	case version.GTE(semver.MustParse("0.1.0")):
		return h.handleV1(ctx, msg)
	}
	return nil, errBadVersion
}

func (h TssKeysignHandler) handleV135(ctx cosmos.Context, msg MsgTssKeysignFail) (*cosmos.Result, error) {
	voter, err := h.mgr.Keeper().GetTssKeysignFailVoter(ctx, msg.ID)
	if err != nil {
		return nil, err
	}
	observeSlashPoints := h.mgr.GetConstants().GetInt64Value(constants.ObserveSlashPoints)

	// add labels to telemetry context
	labels := []metrics.Label{
		telemetry.NewLabel("reason", "failed_keysign"),
	}
	if len(msg.Coins) == 1 { // only label when slash is for single asset
		labels = append(
			labels,
			telemetry.NewLabel("chain", string(msg.Coins[0].Asset.Chain)),
			telemetry.NewLabel("symbol", string(msg.Coins[0].Asset.Symbol)),
		)
	}
	slashCtx := ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, labels))

	if !voter.Sign(msg.Signer) {
		ctx.Logger().Info("signer already signed MsgTssKeysignFail", "signer", msg.Signer.String(), "txid", msg.ID)
		return &cosmos.Result{}, nil
	}
	h.mgr.Slasher().IncSlashPoints(slashCtx, observeSlashPoints, msg.Signer)

	var vault Vault
	vault, err = h.mgr.Keeper().GetVault(ctx, msg.PubKey)
	if err != nil {
		return nil, wrapError(ctx, err, "fail to get vault")
	}
	if vault.IsEmpty() {
		h.mgr.Keeper().SetTssKeysignFailVoter(ctx, voter)
		return &cosmos.Result{}, nil
	}
	var vaultMemberNodes NodeAccounts
	for _, item := range vault.GetMembership() {
		var addr cosmos.AccAddress
		addr, err = item.GetMayaAddress()
		if err != nil {
			return nil, wrapError(ctx, err, "fail to get maya address for "+item.String())
		}
		var na NodeAccount
		na, err = h.mgr.Keeper().GetNodeAccount(ctx, addr)
		if err != nil {
			return nil, wrapError(ctx, err, "fail to get node account")
		}
		vaultMemberNodes = append(vaultMemberNodes, na)
	}

	// track the count of last-round failures, only from vault members. The
	// terminal round is where the signature shares are revealed: KEYSIGN9 for
	// tss-lib v3 ECDSA (KEYSIGN7 is now a commitment round) and EDDSAKEYSIGN3.
	// A report must blame someone to count: Blame.IsEmpty only checks the fail
	// reason, so terminal-round reports that blame nobody could otherwise push
	// the vault towards a freeze.
	round := types.CanonicalTssRound(msg.Blame.Round, "")
	if (round == tssMessages.KEYSIGN9 || round == tssMessages.EDDSAKEYSIGN3) && len(msg.Blame.BlameNodes) > 0 {
		for _, na := range vaultMemberNodes {
			if msg.Signer.Equals(na.NodeAddress) {
				voter.LastRoundCount++
				break
			}
		}
	}
	h.mgr.Keeper().SetTssKeysignFailVoter(ctx, voter)

	// doesn't have consensus yet
	if !voter.HasConsensus(vaultMemberNodes) {
		ctx.Logger().Info("not having consensus yet, return")
		return &cosmos.Result{}, nil
	}
	violaters := make([]string, len(msg.Blame.BlameNodes))
	for i, node := range msg.Blame.BlameNodes {
		violaters[i] = node.Pubkey
	}
	ctx.Logger().Info(
		"has tss keysign consensus!!",
		"reason", msg.Blame.FailReason,
		"is_unicast", msg.Blame.IsUnicast,
		"round", msg.Blame.Round,
		"blame", strings.Join(violaters, ", "),
	)

	telemetry.IncrCounterWithLabels(
		[]string{"mayanode", "tss", "keysign", "failure"},
		float32(1),
		[]metrics.Label{telemetry.NewLabel("pubkey", msg.PubKey.String()), telemetry.NewLabel("round", msg.Blame.Round)},
	)

	// If at least 2 nodes in the simple majority report a terminal-round failure freeze the vault.
	// There is a tradeoff here between the number of nodes required to maliciously freeze
	// the vault and the number of nodes required to maliciously prevent freeze - we err
	// on the side of over-freezing.
	if voter.LastRoundCount > 1 || (voter.LastRoundCount > 0 && voter.MemberSignerCount(vaultMemberNodes) <= 2) {
		// this will cause the vault to be "frozen" which causes the
		// rescheduler to NOT reschedule any outbound txns AND cause the tx out
		// manager to not assign new txns to this vault
		for _, coin := range msg.Coins {
			found := false
			for _, chain := range vault.Frozen {
				if chain == coin.Asset.GetChain().String() {
					found = true
					break
				}
			}
			if !found {
				vault.Frozen = append(vault.Frozen, coin.Asset.GetChain().String())
			}
		}
		if err = h.mgr.Keeper().SetVault(ctx, vault); err != nil {
			return nil, fmt.Errorf("fail to save vault: %w", err)
		}
	}

	h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, voter.GetSigners()...)
	voter.Signers = nil
	voter.LastRoundCount = 0
	h.mgr.Keeper().SetTssKeysignFailVoter(ctx, voter)

	slashPoints := h.mgr.GetConstants().GetInt64Value(constants.FailKeysignSlashPoints)
	// fail to generate a new tss key let's slash the node account

	for _, node := range msg.Blame.BlameNodes {
		var nodePubKey common.PubKey
		nodePubKey, err = common.NewPubKey(node.Pubkey)
		if err != nil {
			return nil, ErrInternal(err, "fail to parse pubkey")
		}
		var na NodeAccount
		na, err = h.mgr.Keeper().GetNodeAccountByPubKey(ctx, nodePubKey)
		if err != nil {
			return nil, ErrInternal(err, fmt.Sprintf("fail to get node account,pub key: %s", nodePubKey.String()))
		}
		if err = h.mgr.Keeper().IncNodeAccountSlashPoints(slashCtx, na.NodeAddress, slashPoints); err != nil {
			ctx.Logger().Error("fail to inc slash points", "error", err)
		}

		if err = h.mgr.EventMgr().EmitEvent(ctx, NewEventSlashPoint(na.NodeAddress, slashPoints, "fail keysign")); err != nil {
			ctx.Logger().Error("fail to emit slash point event")
		}
		// go to jail
		ctx.Logger().Info("jailing node", "pubkey", na.PubKeySet.Secp256k1)
		jailTime := h.mgr.GetConstants().GetInt64Value(constants.JailTimeKeysign)
		releaseHeight := ctx.BlockHeight() + jailTime
		reason := "failed to perform keysign"
		if err = h.mgr.Keeper().SetNodeAccountJail(ctx, na.NodeAddress, releaseHeight, reason); err != nil {
			ctx.Logger().Error("fail to set node account jail", "node address", na.NodeAddress, "reason", reason, "error", err)
		}
	}

	return &cosmos.Result{}, nil
}

// TssKeysignFailAnteHandler called by the ante handler to gate mempool entry
// and also during deliver. Store changes will persist if this function
// succeeds, regardless of the success of the transaction.
// Mirrors the authorization in validateV135: active nodes are accepted, and
// so are members of retiring vaults (they may sign keysign failures during
// churn after leaving the active set).
func TssKeysignFailAnteHandler(ctx cosmos.Context, v semver.Version, k keeper.Keeper, msg MsgTssKeysignFail) error {
	if isSignedByActiveNodeAccounts(ctx, k, msg.GetSigners()) {
		return nil
	}
	vaults, err := k.GetAsgardVaultsByStatus(ctx, RetiringVault)
	if err != nil {
		return ErrInternal(err, "fail to get retiring vaults")
	}
	for _, signer := range msg.GetSigners() {
		nodeAccount, err := k.GetNodeAccount(ctx, signer)
		if err != nil {
			return ErrInternal(err, "fail to get node account")
		}
		for _, vault := range vaults {
			if vault.GetMembership().Contains(nodeAccount.PubKeySet.Secp256k1) {
				return nil
			}
		}
	}
	return cosmos.ErrUnauthorized("not authorized")
}
