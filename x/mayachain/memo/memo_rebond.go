package mayachain

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type RebondMemo struct {
	MemoBase
	NodeAddress            cosmos.AccAddress
	NewBondProviderAddress cosmos.AccAddress
	Asset                  common.Asset
	Units                  cosmos.Uint
}

func (m RebondMemo) GetNodeAddress() cosmos.AccAddress {
	return m.NodeAddress
}

func (m RebondMemo) GetNewProviderAddress() cosmos.AccAddress {
	return m.NewBondProviderAddress
}

func (m RebondMemo) GetAsset() common.Asset {
	return m.Asset
}

func (m RebondMemo) GetUnits() cosmos.Uint {
	return m.Units
}

func NewRebondMemo(
	nodeAddress, newProvider cosmos.AccAddress,
	asset common.Asset,
	units cosmos.Uint,
) RebondMemo {
	return RebondMemo{
		MemoBase:               MemoBase{TxType: TxRebond},
		NodeAddress:            nodeAddress,
		NewBondProviderAddress: newProvider,
		Asset:                  asset,
		Units:                  units,
	}
}

func (p *parser) ParseRebondMemo() (RebondMemo, error) {
	nodeAddress := p.getAccAddress(1, true, nil)
	newProvider := p.getAccAddress(2, true, nil)
	asset := p.getAsset(3, false, common.EmptyAsset)
	units := p.getUint(4, false, 0)
	return NewRebondMemo(nodeAddress, newProvider, asset, units), p.Error()
}
