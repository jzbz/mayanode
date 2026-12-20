package types

import (
	"fmt"

	"github.com/blang/semver"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

func (m *MsgTssKeysignFail) ValidateBasicV1() error {
	if m.Signer.Empty() {
		return cosmos.ErrInvalidAddress(m.Signer.String())
	}
	if len(m.ID) == 0 {
		return cosmos.ErrUnknownRequest("ID cannot be blank")
	}
	if len(m.Coins) == 0 {
		return cosmos.ErrUnknownRequest("no coins")
	}
	if err := m.Coins.Valid(); err != nil {
		return cosmos.ErrInvalidCoins(err.Error())
	}
	if m.Blame.IsEmpty() {
		return cosmos.ErrUnknownRequest("tss blame is empty")
	}
	if m.Height <= 0 {
		return cosmos.ErrUnknownRequest("block height cannot be equal to less than zero")
	}
	if len([]byte(m.Memo)) > constants.MaxMayaMemoSizeV1 {
		err := fmt.Errorf("memo must not exceed %d bytes: %d", constants.MaxMayaMemoSizeV1, len([]byte(m.Memo)))
		return cosmos.ErrUnknownRequest(err.Error())
	}
	if m.PubKey.IsEmpty() {
		return cosmos.ErrUnknownRequest("vault pubkey cannot be empty")
	}
	return nil
}

// ValidateBasic runs stateless checks on the message
func (m *MsgTssKeysignFail) ValidateBasicV127(_ semver.Version) error {
	if m.Signer.Empty() {
		return cosmos.ErrInvalidAddress(m.Signer.String())
	}
	if len(m.ID) == 0 {
		return cosmos.ErrUnknownRequest("ID cannot be blank")
	}
	if len(m.Coins) == 0 {
		return cosmos.ErrUnknownRequest("no coins")
	}
	if err := m.Coins.Valid(); err != nil {
		return cosmos.ErrInvalidCoins(err.Error())
	}
	if m.Blame.IsEmpty() {
		return cosmos.ErrUnknownRequest("tss blame is empty")
	}
	if m.Height <= 0 {
		return cosmos.ErrUnknownRequest("block height cannot be equal to less than zero")
	}
	if len([]byte(m.Memo)) > constants.MaxMayaMemoSize {
		err := fmt.Errorf("memo must not exceed %d bytes: %d", constants.MaxMayaMemoSize, len([]byte(m.Memo)))
		return cosmos.ErrUnknownRequest(err.Error())
	}
	if m.PubKey.IsEmpty() {
		return cosmos.ErrUnknownRequest("vault pubkey cannot be empty")
	}
	return nil
}
