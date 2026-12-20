package mayachain

import (
	"errors"
	"regexp"

	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

var IsValidMAYANameV1 = regexp.MustCompile(`^[a-zA-Z0-9+_-]+$`).MatchString

// ManageMAYANameHandler a handler to process MsgNetworkFee messages
type ManageMAYANameHandler struct {
	mgr Manager
}

// NewManageMAYANameHandler create a new instance of network fee handler
func NewManageMAYANameHandler(mgr Manager) ManageMAYANameHandler {
	return ManageMAYANameHandler{mgr: mgr}
}

// Run is the main entry point for network fee logic
func (h ManageMAYANameHandler) Run(ctx cosmos.Context, m cosmos.Msg) (*cosmos.Result, error) {
	msg, ok := m.(*MsgManageMAYAName)
	if !ok {
		return nil, errInvalidMessage
	}
	if err := h.validate(ctx, *msg); err != nil {
		ctx.Logger().Error("MsgManageMAYAName failed validation", "error", err)
		return nil, err
	}
	result, err := h.handle(ctx, *msg)
	if err != nil {
		ctx.Logger().Error("fail to process MsgManageMAYAName", "error", err)
	}
	return result, err
}

func (h ManageMAYANameHandler) validate(ctx cosmos.Context, msg MsgManageMAYAName) error {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.135.0")): // zly/mayaname-affiliate-collectors
		return h.validateV135(ctx, msg)
	case version.GTE(semver.MustParse("1.124.0")):
		return h.validateV124(ctx, msg)
	case version.GTE(semver.MustParse("1.118.0")):
		return h.validateV118(ctx, msg)
	case version.GTE(semver.MustParse("1.112.0")):
		return h.validateV112(ctx, msg)
	case version.GTE(semver.MustParse("0.1.0")):
		return h.validateV1(ctx, msg)
	}
	return errBadVersion
}

// Keep version-dispatch entry points in this file so handler lint sees both
// the calls and declarations. The v135 implementation lives in its versioned
// file to keep consensus behavior isolated from older releases.
func (h ManageMAYANameHandler) validateV135(ctx cosmos.Context, msg MsgManageMAYAName) error {
	if err := h.validateMAYANameV135(ctx, msg); err != nil {
		return err
	}
	// From 1.135.5, while ZEC Sapling outputs are disabled, a ZEC alias needs
	// a transparent receiver: swaps and preferred-asset payouts pay it.
	if msg.Chain.Equals(common.ZECChain) {
		return validateZcashOutboundDestination(ctx, h.mgr, common.ZECAsset, msg.Address)
	}
	return nil
}

func (h ManageMAYANameHandler) validateNameV1(n string) error {
	// validate MAYAName
	if len(n) > 30 {
		return errors.New("MAYAName cannot exceed 30 characters")
	}
	if !IsValidMAYANameV1(n) {
		return errors.New("invalid MAYAName")
	}
	return nil
}

// handle process MsgManageMAYAName
func (h ManageMAYANameHandler) handle(ctx cosmos.Context, msg MsgManageMAYAName) (*cosmos.Result, error) {
	version := h.mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.135.0")): // zly/mayaname-affiliate-collectors
		return h.handleV135(ctx, msg)
	case version.GTE(semver.MustParse("1.124.0")):
		return h.handleV124(ctx, msg)
	case version.GTE(semver.MustParse("1.118.0")):
		return h.handleV118(ctx, msg)
	case version.GTE(semver.MustParse("1.112.0")):
		return h.handleV112(ctx, msg)
	case version.GTE(semver.MustParse("0.1.0")):
		return h.handleV1(ctx, msg)
	}
	return nil, errBadVersion
}

func (h ManageMAYANameHandler) handleV135(ctx cosmos.Context, msg MsgManageMAYAName) (*cosmos.Result, error) {
	return h.manageMAYANameV135(ctx, msg)
}

func (h ManageMAYANameHandler) isCycled(ctx cosmos.Context, checkedName string, mn MAYAName) (bool, error) {
	for _, sub := range mn.Subaffiliates {
		if sub.Name == checkedName {
			return true, nil
		}
		if !h.mgr.Keeper().MAYANameExists(ctx, sub.Name) {
			continue
		}
		subMn, err := h.mgr.Keeper().GetMAYAName(ctx, sub.Name)
		if err != nil {
			return false, err
		}
		if cycled, err := h.isCycled(ctx, checkedName, subMn); cycled || err != nil {
			return cycled, err
		}
	}
	return false, nil
}

func (h ManageMAYANameHandler) manageSubAffiliates(ctx cosmos.Context, msg MsgManageMAYAName, mn types.MAYAName, registrationFeePaid, fundPaid cosmos.Uint) error {
	for index, subaffiliateName := range msg.SubaffiliateName {
		if !msg.SubaffiliateBps[index].IsZero() {
			// set the subaffiliate fee bps for subaffiliate mayaname
			if err := mn.SetSubaffiliate(subaffiliateName, msg.SubaffiliateBps[index]); err != nil {
				return err
			}
		} else {
			// SubaffiliateBps == 0 or subaffiliate doesn't exist that means remove the subaffiliate
			mn.RemoveSubaffiliate(subaffiliateName)
		}
		h.mgr.Keeper().SetMAYAName(ctx, mn)
	}
	return nil
}
