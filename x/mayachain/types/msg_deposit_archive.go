package types

import (
	"fmt"

	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

// ValidateBasic runs stateless checks on the message
func (m *MsgDeposit) ValidateBasicV1() error {
	if m.Signer.Empty() {
		return cosmos.ErrInvalidAddress(m.Signer.String())
	}
	for _, coin := range m.Coins {
		if !coin.IsNative() {
			return cosmos.ErrUnknownRequest("all coins must be native to BASEChain")
		}
	}
	if len([]byte(m.Memo)) > constants.MaxMayaMemoSizeV1 {
		err := fmt.Errorf("memo must not exceed %d bytes: %d", constants.MaxMayaMemoSizeV1, len([]byte(m.Memo)))
		return cosmos.ErrUnknownRequest(err.Error())
	}
	return nil
}
