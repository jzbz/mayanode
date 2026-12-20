package types

import (
	"errors"

	"gitlab.com/mayachain/mayanode/common"
	cosmos "gitlab.com/mayachain/mayanode/common/cosmos"
)

// NewPOLReserveDeposit create an empty POLReserveDeposit for the given pool asset
func NewPOLReserveDeposit(asset common.Asset) POLReserveDeposit {
	return POLReserveDeposit{
		Asset:          asset,
		CacaoDeposited: cosmos.ZeroUint(),
	}
}

// Valid checks the record names a pool asset
func (d POLReserveDeposit) Valid() error {
	if d.Asset.IsEmpty() {
		return errors.New("pol reserve deposit asset cannot be empty")
	}
	return nil
}
