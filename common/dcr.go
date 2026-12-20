package common

import (
	dcrchaincfg "github.com/decred/dcrd/chaincfg/v3"
	"github.com/decred/dcrd/txscript/v4/stdaddr"
)

var (
	dcrMainNetParams  = dcrchaincfg.MainNetParams()
	dcrTestNet3Params = dcrchaincfg.TestNet3Params()
	dcrRegNetParams   = dcrchaincfg.RegNetParams()

	// dcrAddrParamsV137 are the Decred networks whose canonical version-0 P2PKH
	// and P2SH addresses are recognized by MAYAChain from version 1.137.0.
	dcrAddrParamsV137 = []*dcrchaincfg.Params{
		dcrMainNetParams,
		dcrTestNet3Params,
		dcrRegNetParams,
	}
)

// dcrChainParamsForNetwork maps a MAYAChain ChainNetwork to the Decred network
// parameters it signs on: MainNet and StageNet use Decred mainnet, TestNet uses
// testnet3, and MockNet uses regnet.
func dcrChainParamsForNetwork(cn ChainNetwork) *dcrchaincfg.Params {
	switch cn {
	case MockNet:
		return dcrRegNetParams
	case TestNet:
		return dcrTestNet3Params
	case MainNet, StageNet:
		return dcrMainNetParams
	default:
		return nil
	}
}

// dcrNetworkParamsV137 returns the Decred network parameters for CurrentChainNetwork.
func dcrNetworkParamsV137() *dcrchaincfg.Params {
	if params := dcrChainParamsForNetwork(CurrentChainNetwork); params != nil {
		return params
	}
	return dcrMainNetParams
}

// decodeDCRAddressV137 decodes a canonical version-0 Decred P2PKH ECDSA
// secp256k1 (Ds/Ts/Rs) or P2SH (Dc/Tc/Rc) Base58Check address across supported
// networks. Ed25519 (De), Schnorr (DS), bare P2PK (Dk), and non-canonical
// encodings are rejected.
func decodeDCRAddressV137(address string) (stdaddr.Address, *dcrchaincfg.Params, bool) {
	if address == "" || len(address) > MaxAddressLength {
		return nil, nil, false
	}
	for _, params := range dcrAddrParamsV137 {
		decoded, err := stdaddr.DecodeAddress(address, params)
		if err != nil {
			continue
		}
		switch decoded.(type) {
		case *stdaddr.AddressPubKeyHashEcdsaSecp256k1V0, *stdaddr.AddressScriptHashV0:
		default:
			continue
		}
		if decoded.String() != address {
			continue
		}
		return decoded, params, true
	}
	return nil, nil, false
}

// IsValidDCRAddress reports whether address is a canonical version-0 Decred
// P2PKH (ECDSA secp256k1) or P2SH address for any supported Decred network.
func IsValidDCRAddress(address string) bool {
	_, _, ok := decodeDCRAddressV137(address)
	return ok
}
