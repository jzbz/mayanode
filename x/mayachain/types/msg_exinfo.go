package types

import (
	"crypto/sha256"
	"fmt"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

var _ cosmos.Msg = &MsgExInfo{}

// NewMsgExInfo is a constructor function for NewMsgExInfo
func NewMsgExInfo(exInfo ExInfo, signer cosmos.AccAddress) (*MsgExInfo, error) {
	input := fmt.Sprintf("%d|%d|%s|%s", exInfo.Height, exInfo.ReasonID, exInfo.Chain, exInfo.Data)
	id, err := common.NewTxID(fmt.Sprintf("%X", sha256.Sum256([]byte(input))))
	if err != nil {
		return nil, fmt.Errorf("fail to create msg exinfo hash")
	}
	return &MsgExInfo{
		ID:       id,
		Height:   exInfo.Height,
		ReasonID: exInfo.ReasonID,
		Chain:    exInfo.Chain,
		Data:     exInfo.Data,
		Signer:   signer,
	}, nil
}

// Route should return the name of the module
func (m *MsgExInfo) Route() string { return RouterKey }

// Type should return the action
func (m MsgExInfo) Type() string { return "exinfo" }

// ValidateBasic runs stateless checks on the message
func (m *MsgExInfo) ValidateBasic() error {
	if m.Signer.Empty() {
		return cosmos.ErrInvalidAddress(m.Signer.String())
	}
	return nil
}

// GetSignBytes encodes the message for signing
func (m *MsgExInfo) GetSignBytes() []byte {
	return cosmos.MustSortJSON(ModuleCdc.MustMarshalJSON(m))
}

// GetSigners return all the signer who signed this message
func (m *MsgExInfo) GetSigners() []cosmos.AccAddress {
	return []cosmos.AccAddress{m.Signer}
}

func (m *MsgExInfo) GetString() string {
	return GetExInfoString(m.ReasonID, m.Height, m.Chain, m.Data)
}
