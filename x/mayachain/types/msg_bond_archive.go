package types

import (
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// ValidateBasic runs stateless checks on the message
func (m *MsgBond) ValidateBasicV1() error {
	if m.NodeAddress.Empty() {
		return cosmos.ErrInvalidAddress("node address cannot be empty")
	}
	if m.Amount.IsZero() {
		return cosmos.ErrUnknownRequest("amount cannot be zero")
	}
	if m.BondAddress.IsEmpty() {
		return cosmos.ErrInvalidAddress("bond address cannot be empty")
	}
	if err := m.TxIn.ValidV1(); err != nil {
		return cosmos.ErrUnknownRequest(err.Error())
	}
	if len(m.TxIn.Coins) > 1 {
		return cosmos.ErrUnknownRequest("cannot bond more than one coin")
	}
	if len(m.TxIn.Coins) == 0 {
		return cosmos.ErrUnknownRequest("must send bond msg with at least one rune")
	}
	if !m.TxIn.Coins[0].Asset.IsNativeBase() {
		return cosmos.ErrUnknownRequest("cannot bond non-native rune asset")
	}
	if m.Signer.Empty() {
		return cosmos.ErrInvalidAddress("empty signer address")
	}
	if m.OperatorFee < -1 || m.OperatorFee > 10000 {
		return cosmos.ErrUnknownRequest("operator fee must be 0-10000")
	}
	if m.Asset.IsEmpty() && !m.Units.IsZero() {
		return cosmos.ErrUnknownRequest("cannot set units without asset")
	}

	return nil
}

// ValidateBasicV96 runs stateless checks on the message
func (m *MsgBond) ValidateBasicV96() error {
	if m.NodeAddress.Empty() {
		return cosmos.ErrInvalidAddress("node address cannot be empty")
	}
	if m.Amount.IsZero() {
		return cosmos.ErrUnknownRequest("amount cannot be zero")
	}
	if m.BondAddress.IsEmpty() {
		return cosmos.ErrInvalidAddress("bond address cannot be empty")
	}
	if err := m.TxIn.ValidV1(); err != nil {
		return cosmos.ErrUnknownRequest(err.Error())
	}
	if len(m.TxIn.Coins) > 1 {
		return cosmos.ErrUnknownRequest("cannot bond more than one coin")
	}
	if len(m.TxIn.Coins) == 0 {
		return cosmos.ErrUnknownRequest("must send bond msg with at least one rune")
	}
	if !m.TxIn.Coins[0].Asset.IsNativeBase() {
		return cosmos.ErrUnknownRequest("cannot bond non-native rune asset")
	}
	if m.Signer.Empty() {
		return cosmos.ErrInvalidAddress("empty signer address")
	}
	if m.OperatorFee < -1 || m.OperatorFee > 10000 {
		return cosmos.ErrUnknownRequest("operator fee must be 0-10000")
	}
	return nil
}
