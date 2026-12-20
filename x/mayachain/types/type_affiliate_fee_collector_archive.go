package types

import (
	"errors"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

func (m *AffiliateFeeCollector) validV1() error {
	if m.OwnerAddress.Empty() {
		return errors.New("affiliate fee collector owner address can't be empty")
	}
	if err := cosmos.VerifyAddressFormat(m.OwnerAddress); err != nil {
		return cosmos.ErrInvalidAddress(m.OwnerAddress.String())
	}
	return nil
}
