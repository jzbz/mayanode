package types

import (
	"github.com/blang/semver"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// NewMsgReserveContributor is a constructor function for MsgReserveContributor
func NewMsgReserveContributor(tx common.Tx, contrib ReserveContributor, signer cosmos.AccAddress) *MsgReserveContributor {
	return &MsgReserveContributor{
		Tx:          tx,
		Contributor: contrib,
		Signer:      signer,
	}
}

// Route return the route key of module
func (m *MsgReserveContributor) Route() string { return RouterKey }

// Type return a unique action
func (m MsgReserveContributor) Type() string { return "set_reserve_contributor" }

func (m *MsgReserveContributor) ValidateBasic() error {
	return m.ValidateBasicVersioned(common.LatestVersion)
}

func (m *MsgReserveContributor) ValidateBasicVersioned(version semver.Version) error {
	return m.ValidateBasicV1(version)
}

// ValidateBasic runs stateless checks on the message
func (m *MsgReserveContributor) ValidateBasicV1(version semver.Version) error {
	if err := m.Tx.Valid(version); err != nil {
		return cosmos.ErrUnknownRequest(err.Error())
	}
	if m.Signer.Empty() {
		return cosmos.ErrInvalidAddress(m.Signer.String())
	}
	if err := m.Contributor.Valid(); err != nil {
		return cosmos.ErrUnknownRequest(err.Error())
	}
	return nil
}

// GetSignBytes encodes the message for signing
func (m *MsgReserveContributor) GetSignBytes() []byte {
	return cosmos.MustSortJSON(ModuleCdc.MustMarshalJSON(m))
}

// GetSigners defines whose signature is required
func (m *MsgReserveContributor) GetSigners() []cosmos.AccAddress {
	return []cosmos.AccAddress{m.Signer}
}
