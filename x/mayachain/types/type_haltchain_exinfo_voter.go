package types

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// NewHaltChainExInfoVoter create a new exinfo voter
func NewHaltChainExInfoVoter(id common.TxID, reasonID, height int64, chain common.Chain, data string) HaltChainExInfoVoter {
	return HaltChainExInfoVoter{
		ID:       id,
		ReasonID: reasonID,
		Height:   height,
		Chain:    chain,
		Data:     data,
	}
}

func (m *HaltChainExInfoVoter) GetSigners() []cosmos.AccAddress {
	addrs := make([]cosmos.AccAddress, 0)
	for _, a := range m.Signers {
		addr, err := cosmos.AccAddressFromBech32(a)
		if err != nil {
			continue
		}
		addrs = append(addrs, addr)
	}
	return addrs
}

// HasSigned - check if given address has signed
func (m *HaltChainExInfoVoter) HasSigned(signer cosmos.AccAddress) bool {
	for _, sign := range m.GetSigners() {
		if sign.Equals(signer) {
			return true
		}
	}
	return false
}

// Sign this voter with given signer address
func (m *HaltChainExInfoVoter) Sign(signer cosmos.AccAddress) bool {
	if m.HasSigned(signer) {
		return false
	}
	m.Signers = append(m.Signers, signer.String())
	return true
}

// HasConsensus determine if this ExInfo has enough signers
func (m *HaltChainExInfoVoter) HasConsensus(nas NodeAccounts) bool {
	var count int
	for _, signer := range m.GetSigners() {
		if nas.IsNodeKeys(signer) {
			count++
		}
	}
	return HasSuperMajority(count, len(nas))
}

// Empty check whether ReasonID or Signer is empty
func (m *HaltChainExInfoVoter) Empty() bool {
	return m.ReasonID <= 0 || len(m.Signers) == 0
}

// String implement fmt.Stringer , return a string representation of ExInfo tx voter
func (m *HaltChainExInfoVoter) String() string {
	return GetExInfoString(m.ReasonID, m.Height, m.Chain, m.Data)
}
