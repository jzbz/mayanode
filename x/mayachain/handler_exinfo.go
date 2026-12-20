package mayachain

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/armon/go-metrics"
	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/telemetry"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// ExInfoHandler is to handle ExInfo message
type ExInfoHandler struct {
	mgr Manager
}

// NewExInfoHandler create new instance of ExInfoHandler
func NewExInfoHandler(mgr Manager) ExInfoHandler {
	return ExInfoHandler{
		mgr: mgr,
	}
}

// IsValidExInfoReason in ExInfoHandler.validate() gates which reason IDs are valid for a given version.
// If you only add/remove reasons (without changing validation, handling, or consensus
// behavior for existing reasons), you do not need new versioned validate/handle functions.

func (h ExInfoHandler) validateReasonSpecific(ctx cosmos.Context, msg MsgExInfo) error {
	switch msg.ReasonID {
	case types.HaltChainExInfoReasonID:
		return nil
	case types.SolvencyExInfoReasonID:
		return h.validateSolvencyExInfo(ctx, msg)
	default:
		return fmt.Errorf("unknown reason id %d", msg.ReasonID)
	}
}

func (h ExInfoHandler) handleReasonSpecific(ctx cosmos.Context, msg MsgExInfo) (*cosmos.Result, error) {
	switch msg.ReasonID {
	case types.HaltChainExInfoReasonID:
		return h.handleHaltChainExInfo(ctx, msg)
	case types.SolvencyExInfoReasonID:
		return h.handleSolvencyExInfo(ctx, msg)
	default:
		return nil, fmt.Errorf("unknown reason id %d", msg.ReasonID)
	}
}

func (h ExInfoHandler) handleConsensus(ctx cosmos.Context, msg MsgExInfo) (bool, error) {
	switch msg.ReasonID {
	case types.HaltChainExInfoReasonID:
		return h.handleHaltChainConsensus(ctx, msg)
	case types.SolvencyExInfoReasonID:
		return h.handleSolvencyConsensus(ctx, msg)
	default:
		return false, fmt.Errorf("unknown reason id %d", msg.ReasonID)
	}
}

// Run is the main entry point to execute ExInfo logic
func (h ExInfoHandler) Run(ctx cosmos.Context, m cosmos.Msg) (*cosmos.Result, error) {
	msg, ok := m.(*MsgExInfo)
	if !ok {
		return nil, errInvalidMessage
	}
	if err := h.validate(ctx, *msg); err != nil {
		ctx.Logger().Error("msg exinfo failed validation", "error", err)
		return nil, err
	}
	return h.handle(ctx, *msg)
}

func (h ExInfoHandler) validate(ctx cosmos.Context, msg MsgExInfo) error {
	if err := msg.ValidateBasic(); err != nil {
		return err
	}

	// IsValidExInfoReason gates which reason IDs are valid for a given version.
	// If you only add/remove reasons (without changing validation, handling, or consensus
	// behavior for existing reasons), you do not need new versioned validate/handle functions.
	if !types.IsValidExInfoReason(msg.ReasonID, h.mgr.GetVersion()) {
		return cosmos.ErrUnknownRequest(fmt.Sprintf("invalid ReasonID %d in MsgExInfo", msg.ReasonID))
	}

	if err := msg.Chain.Validate(); err != nil {
		return cosmos.ErrUnknownRequest(fmt.Sprintf("invalid ExInfo Msg chain: %s, error: %s", msg.Chain, err.Error()))
	}
	ex := ExInfo{
		ReasonID: msg.ReasonID,
		Height:   msg.Height,
		Chain:    msg.Chain,
		Data:     msg.Data,
	}
	m, err := NewMsgExInfo(ex, msg.Signer)
	if err != nil {
		ctx.Logger().Error("fail to reconstruct msg exinfo", "error", err)
		return err
	}
	if !m.ID.Equals(msg.ID) {
		return cosmos.ErrUnknownRequest("invalid exinfo message")
	}
	if !isSignedByActiveNodeAccounts(ctx, h.mgr.Keeper(), msg.GetSigners()) {
		return cosmos.ErrUnauthorized(errNotAuthorized.Error())
	}

	return h.validateReasonSpecific(ctx, msg)
}

func (h ExInfoHandler) handle(ctx cosmos.Context, msg MsgExInfo) (*cosmos.Result, error) {
	hasConsensus, err := h.handleConsensus(ctx, msg)
	if err != nil || !hasConsensus {
		return &cosmos.Result{}, err
	}

	var res *cosmos.Result
	res, err = h.handleReasonSpecific(ctx, msg)
	if err != nil {
		err = fmt.Errorf("fail to handle reason specific ExInfo message (%s): %w", msg.String(), err)
		ctx.Logger().Error(err.Error())
		return res, err
	}

	return &cosmos.Result{}, nil
}

func (h ExInfoHandler) handleHaltChainConsensus(ctx cosmos.Context, msg MsgExInfo) (bool, error) {
	voter, err := h.mgr.Keeper().GetHaltChainExInfoVoter(ctx, msg.ID, msg.ReasonID, msg.Chain)
	if err != nil {
		return false, fmt.Errorf("fail to get exinfo voter, err: %w", err)
	}

	observeSlashPoints := h.mgr.GetConstants().GetInt64Value(constants.ObserveSlashPoints)
	observeFlex := h.mgr.GetConstants().GetInt64Value(constants.ObservationDelayFlexibility)

	slashCtx := ctx.WithContext(context.WithValue(ctx.Context(), constants.CtxMetricLabels, []metrics.Label{
		telemetry.NewLabel("reason", "failed_observe_exinfo"),
	}))
	h.mgr.Slasher().IncSlashPoints(slashCtx, observeSlashPoints, msg.Signer)

	if voter.Empty() {
		voter = NewHaltChainExInfoVoter(msg.ID, msg.ReasonID, msg.Height, msg.Chain, msg.Data)
	}
	if !voter.Sign(msg.Signer) {
		ctx.Logger().Info("signer already signed MsgExInfo", "signer", msg.Signer.String(), "Height", msg.Height, "InfoId", msg.ReasonID, "Data", msg.Data)
		return false, nil
	}
	h.mgr.Keeper().SetHaltChainExInfoVoter(ctx, voter)
	active, err := h.mgr.Keeper().ListActiveValidators(ctx)
	if err != nil {
		return false, wrapError(ctx, err, "fail to get list of active node accounts")
	}
	if !voter.HasConsensus(active) {
		return false, nil
	}
	// from this point , exinfo reach consensus
	if voter.ConsensusBlockHeight > 0 {
		if (voter.ConsensusBlockHeight + observeFlex) >= ctx.BlockHeight() {
			h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, msg.Signer)
		}
		// exinfo tx already processed
		return false, nil
	}
	voter.ConsensusBlockHeight = ctx.BlockHeight()
	h.mgr.Keeper().SetHaltChainExInfoVoter(ctx, voter)
	// decrease the slash points
	h.mgr.Slasher().DecSlashPoints(slashCtx, observeSlashPoints, voter.GetSigners()...)

	return true, nil
}

// handle the thorchain halt exinfo message
func (h ExInfoHandler) handleHaltChainExInfo(ctx cosmos.Context, msg MsgExInfo) (*cosmos.Result, error) {
	var err error
	haltChainExInfo := ExInfoHaltChain{}
	if err = json.Unmarshal([]byte(msg.Data), &haltChainExInfo); err != nil {
		return &cosmos.Result{}, fmt.Errorf("fail to unmarshal ExInfoHaltChain data: %w", err)
	}
	var mimirHaltKey string
	if msg.Chain.Equals(common.THORChain) {
		mimirHaltKey = "HaltTHORTrading"
	} else {
		mimirHaltKey = fmt.Sprintf("Halt%sChainAgg", msg.Chain)
	}
	var mimirHalt int64
	mimirHalt, err = h.mgr.Keeper().GetMimir(ctx, mimirHaltKey)
	if err != nil {
		ctx.Logger().Error("fail to get mimir", "mimir", mimirHaltKey, "error", err)
	}
	if mimirHalt == 1 || (mimirHalt > 1) == haltChainExInfo.Halt {
		// THORTrading/Halt%sChainAgg halted manually or halt already set to desired state
		return &cosmos.Result{}, nil
	}
	newMimirValue := int64(0)
	if haltChainExInfo.Halt {
		newMimirValue = ctx.BlockHeight()
	}
	h.mgr.Keeper().SetMimir(ctx, mimirHaltKey, newMimirValue)
	mimirEvent := NewEventSetMimir(strings.ToUpper(mimirHaltKey), strconv.FormatInt(newMimirValue, 10))
	if err := h.mgr.EventMgr().EmitEvent(ctx, mimirEvent); err != nil {
		ctx.Logger().Error("fail to emit set_mimir event", "error", err)
	}
	ctx.Logger().Info("Mimir value set upon thornode mimir change (HaltChainGlobal, HaltTHORChain, Halt<chain>Chain, Halt<Chain>Trading, SolvencyHalt<chain>Chain, Halt<chain>Trading)", "mimir", mimirHaltKey, "set to", newMimirValue)
	return &cosmos.Result{}, nil
}

// ExInfoAnteHandler called by the ante handler to gate mempool entry
// and also during deliver. Store changes will persist if this function
// succeeds, regardless of the success of the transaction.
func ExInfoAnteHandler(ctx cosmos.Context, v semver.Version, k keeper.Keeper, msg MsgExInfo) error {
	if !isSignedByActiveNodeAccounts(ctx, k, msg.GetSigners()) {
		return cosmos.ErrUnauthorized(errNotAuthorized.Error())
	}
	return nil
}

func (h ExInfoHandler) handleSolvencyConsensus(ctx cosmos.Context, msg MsgExInfo) (bool, error) {
	// solvency consensus is handled in MsgSolvency handler
	return true, nil
}

// validate the solvency exinfo message
func (h ExInfoHandler) validateSolvencyExInfo(ctx cosmos.Context, msg MsgExInfo) error {
	var err error
	solvencyExInfo := types.ExInfoSolvency{}
	if err = json.Unmarshal([]byte(msg.Data), &solvencyExInfo); err != nil {
		return fmt.Errorf("fail to unmarshal ExInfoSolvency data: %w", err)
	}
	var solvencyMsg *types.MsgSolvency
	if solvencyMsg, err = NewMsgSolvency(msg.Chain, solvencyExInfo.PubKey, solvencyExInfo.Coins, msg.Height, msg.Signer); err != nil {
		return fmt.Errorf("fail to create new solvency msg from solvency ExInfo data: %w", err)
	}
	solvencyHandler := NewSolvencyHandler(h.mgr)
	err = solvencyHandler.validate(ctx, *solvencyMsg)
	if err != nil {
		return fmt.Errorf("fail to validate solvency ExInfo msg: %w", err)
	}
	return nil
}

// handle the solvency exinfo message
func (h ExInfoHandler) handleSolvencyExInfo(ctx cosmos.Context, msg MsgExInfo) (*cosmos.Result, error) {
	var err error
	solvencyExInfo := types.ExInfoSolvency{}
	if err = json.Unmarshal([]byte(msg.Data), &solvencyExInfo); err != nil {
		return nil, fmt.Errorf("fail to unmarshal ExInfoSolvency data: %w", err)
	}
	var solvencyMsg *types.MsgSolvency
	if solvencyMsg, err = NewMsgSolvency(msg.Chain, solvencyExInfo.PubKey, solvencyExInfo.Coins, msg.Height, msg.Signer); err != nil {
		return nil, fmt.Errorf("fail to create new solvency msg from solvency ExInfo data: %w", err)
	}
	solvencyHandler := NewSolvencyHandler(h.mgr)
	var res *cosmos.Result
	res, err = solvencyHandler.Run(ctx, solvencyMsg)
	if err != nil {
		return res, fmt.Errorf("fail to run solvency handler from ExInfo handler: %w", err)
	}
	return res, nil
}
