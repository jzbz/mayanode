package types

import (
	"fmt"

	"github.com/blang/semver"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

// NewMsgDeposit is a constructor function for NewMsgDeposit
func NewMsgDeposit(coins common.Coins, memo string, signer cosmos.AccAddress) *MsgDeposit {
	return &MsgDeposit{
		Coins:  coins,
		Memo:   memo,
		Signer: signer,
	}
}

// Route should return the route key of the module
func (m *MsgDeposit) Route() string { return RouterKey }

// Type should return the action
func (m MsgDeposit) Type() string { return "deposit" }

// ValidateBasic runs stateless checks on the message
func (m *MsgDeposit) ValidateBasic() error {
	return m.ValidateBasicVersioned(common.LatestVersion)
}

func (m *MsgDeposit) ValidateBasicVersioned(version semver.Version) error {
	switch {
	case version.GTE(semver.MustParse("1.127.0")): // zoly/guard-out-memo-len
		return m.ValidateBasicV127(version)
	default:
		return m.ValidateBasicV1()
	}
}

func (m *MsgDeposit) ValidateBasicV127(_ semver.Version) error {
	if m.Signer.Empty() {
		return cosmos.ErrInvalidAddress(m.Signer.String())
	}
	for _, coin := range m.Coins {
		if !coin.IsNative() {
			return cosmos.ErrUnknownRequest("all coins must be native to BASEChain")
		}
	}
	if len([]byte(m.Memo)) > constants.MaxMayaMemoSize {
		err := fmt.Errorf("memo must not exceed %d bytes: %d", constants.MaxMayaMemoSize, len([]byte(m.Memo)))
		return cosmos.ErrUnknownRequest(err.Error())
	}
	return nil
}

// GetSignBytes encodes the message for signing
func (m *MsgDeposit) GetSignBytes() []byte {
	return cosmos.MustSortJSON(ModuleCdc.MustMarshalJSON(m))
}

// GetSigners defines whose signature is required
func (m *MsgDeposit) GetSigners() []cosmos.AccAddress {
	return []cosmos.AccAddress{m.Signer}
}
