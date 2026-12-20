package types

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

func NewCACAOProvider(addr cosmos.AccAddress) CACAOProvider {
	return CACAOProvider{
		CacaoAddress: addr,
		Units:        cosmos.ZeroUint(),
	}
}

func (cp CACAOProvider) Key() string {
	return cp.CacaoAddress.String()
}

// IsEmpty returns true if the cacao provider has no address
func (cp CACAOProvider) IsEmpty() bool {
	return cp.CacaoAddress.Empty()
}

// Bond creates a new bond record for the given node or increase its units if it already exists
func (cp *CACAOProvider) Bond(nodeAddr cosmos.AccAddress, units cosmos.Uint) {
	for i := range cp.BondedNodes {
		if cp.BondedNodes[i].NodeAddress.Equals(nodeAddr) {
			cp.BondedNodes[i].Units = cp.BondedNodes[i].Units.Add(units)
			return
		}
	}

	cp.BondedNodes = append(cp.BondedNodes, &LPBondedNode{
		NodeAddress: nodeAddr,
		Units:       units,
	})
}

// Unbond removes a bond record for the given node or decrease its units if it already exists
func (cp *CACAOProvider) Unbond(nodeAddr cosmos.AccAddress, units cosmos.Uint) {
	for i := range cp.BondedNodes {
		if cp.BondedNodes[i].NodeAddress.Equals(nodeAddr) {
			cp.BondedNodes[i].Units = common.SafeSub(cp.BondedNodes[i].Units, units)
			if cp.BondedNodes[i].Units.IsZero() {
				cp.BondedNodes = append(cp.BondedNodes[:i], cp.BondedNodes[i+1:]...)
			}
			return
		}
	}
}

// GetRemainingUnits returns the number of CACAO pool units that are not bonded to a node
func (cp *CACAOProvider) GetRemainingUnits() cosmos.Uint {
	bondedUnits := cosmos.ZeroUint()
	for _, bond := range cp.BondedNodes {
		bondedUnits = bondedUnits.Add(bond.Units)
	}

	return common.SafeSub(cp.Units, bondedUnits)
}

// GetUnitsBondedToNode returns the number of CACAO pool units that are bonded to the given node
func (cp CACAOProvider) GetUnitsBondedToNode(nodeAddr cosmos.AccAddress) cosmos.Uint {
	for _, bond := range cp.BondedNodes {
		if bond.NodeAddress.Equals(nodeAddr) {
			return bond.Units
		}
	}

	return cosmos.ZeroUint()
}
