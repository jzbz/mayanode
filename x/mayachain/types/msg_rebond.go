package types

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

func NewMsgReBond(
	txin common.Tx,
	nodeAddress cosmos.AccAddress,
	newProvider cosmos.AccAddress,
	signer cosmos.AccAddress,
	asset common.Asset,
	units cosmos.Uint,
) *MsgReBond {
	return &MsgReBond{
		TxIn:                   txin,
		NodeAddress:            nodeAddress,
		NewBondProviderAddress: newProvider,
		Signer:                 signer,
		Asset:                  asset,
		Units:                  units,
	}
}

// Route should return the router key of the module
func (m *MsgReBond) Route() string { return RouterKey }

// Type should return the action
func (m MsgReBond) Type() string { return "rebond" }

func (m *MsgReBond) ValidateBasic() error {
	if m.NodeAddress.Empty() {
		return cosmos.ErrInvalidAddress("node address cannot be empty")
	}
	if m.NewBondProviderAddress.Empty() {
		return cosmos.ErrInvalidAddress("new bond address cannot be empty")
	}
	// here we can't call m.TxIn.Valid , because we allow user to send rebond request without any coins in it
	// m.TxIn.Valid will reject this kind request , which result rebond to fail
	if m.TxIn.ID.IsEmpty() {
		return cosmos.ErrUnknownRequest("tx id cannot be empty")
	}
	if m.TxIn.FromAddress.IsEmpty() {
		return cosmos.ErrInvalidAddress("tx from address cannot be empty")
	}
	if m.Signer.Empty() {
		return cosmos.ErrInvalidAddress("empty signer address")
	}
	if m.Signer.Equals(m.NewBondProviderAddress) {
		return cosmos.ErrUnknownRequest("cannot rebond to the same address")
	}
	if m.Asset.IsEmpty() {
		return cosmos.ErrUnknownRequest("asset cannot be empty")
	}
	if m.Units.IsZero() {
		return cosmos.ErrUnknownRequest("units cannot be zero")
	}
	return nil
}

// GetSignBytes encodes the message for signing
func (m *MsgReBond) GetSignBytes() []byte {
	return cosmos.MustSortJSON(ModuleCdc.MustMarshalJSON(m))
}

// GetSigners defines whose signature is required
func (m *MsgReBond) GetSigners() []cosmos.AccAddress {
	return []cosmos.AccAddress{m.Signer}
}
