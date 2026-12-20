package zec

// SendFromSaplingToTransparentWithExpiryChecked validates network before entering the sender API.
func SendFromSaplingToTransparentWithExpiryChecked(mnemonic string, network Network, notes []SpendableNote, toTransparentAddress string, anchor []byte, targetHeight uint32, memo *string, expiryHeight *uint32) ([]byte, error) {
	if err := network.Validate(); err != nil {
		return nil, err
	}
	return SendFromSaplingToTransparentWithExpiry(mnemonic, network, notes, toTransparentAddress, anchor, targetHeight, memo, expiryHeight)
}

// SendSaplingShieldedMemoWithExpiryChecked validates network before entering the sender API.
func SendSaplingShieldedMemoWithExpiryChecked(mnemonic string, network Network, notes []SpendableNote, toTransparentAddress string, toShieldedAddress string, anchor []byte, targetHeight uint32, memo string, expiryHeight *uint32) ([]byte, error) {
	if err := network.Validate(); err != nil {
		return nil, err
	}
	return SendSaplingShieldedMemoWithExpiry(mnemonic, network, notes, toTransparentAddress, toShieldedAddress, anchor, targetHeight, memo, expiryHeight)
}

// SendFromOrchardToTransparentWithExpiryChecked validates network before entering the sender API.
func SendFromOrchardToTransparentWithExpiryChecked(mnemonic string, network Network, notes []OrchardSpendableNote, toTransparentAddress string, anchor []byte, targetHeight uint32, memo *string, expiryHeight *uint32) ([]byte, error) {
	if err := network.Validate(); err != nil {
		return nil, err
	}
	return SendFromOrchardToTransparentWithExpiry(mnemonic, network, notes, toTransparentAddress, anchor, targetHeight, memo, expiryHeight)
}

// SendOrchardShieldedMemoWithExpiryChecked validates network before entering the sender API.
func SendOrchardShieldedMemoWithExpiryChecked(mnemonic string, network Network, notes []OrchardSpendableNote, toTransparentAddress string, toShieldedAddress string, anchor []byte, targetHeight uint32, memo string, expiryHeight *uint32) ([]byte, error) {
	if err := network.Validate(); err != nil {
		return nil, err
	}
	return SendOrchardShieldedMemoWithExpiry(mnemonic, network, notes, toTransparentAddress, toShieldedAddress, anchor, targetHeight, memo, expiryHeight)
}
