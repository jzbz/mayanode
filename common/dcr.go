package common

import (
	dcrchaincfg "github.com/decred/dcrd/chaincfg/v3"
	"github.com/decred/dcrd/txscript/v4/stdaddr"
)

var (
	dcrMainNetParams  = dcrchaincfg.MainNetParams()
	dcrTestNet3Params = dcrchaincfg.TestNet3Params()
	dcrRegNetParams   = dcrchaincfg.RegNetParams()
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
// networks. A 2-byte prefix dispatch avoids running Base58/BLAKE-256 decoding
// on non-DCR addresses during NewAddressV137. Ed25519 (De), Schnorr (DS),
// bare P2PK (Dk), and non-canonical encodings are rejected.
func decodeDCRAddressV137(address string) (stdaddr.Address, *dcrchaincfg.Params, bool) {
	if len(address) < 2 || len(address) > MaxAddressLength {
		return nil, nil, false
	}
	var params *dcrchaincfg.Params
	switch address[:2] {
	case "Ds", "Dc":
		params = dcrMainNetParams
	case "Ts", "Tc":
		params = dcrTestNet3Params
	case "Rs", "Rc":
		params = dcrRegNetParams
	default:
		return nil, nil, false
	}
	decoded, err := stdaddr.DecodeAddress(address, params)
	if err != nil {
		return nil, nil, false
	}
	switch decoded.(type) {
	case *stdaddr.AddressPubKeyHashEcdsaSecp256k1V0, *stdaddr.AddressScriptHashV0:
	default:
		return nil, nil, false
	}
	if decoded.String() != address {
		return nil, nil, false
	}
	return decoded, params, true
}

// IsValidDCRAddress reports whether address is a canonical version-0 Decred
// P2PKH (ECDSA secp256k1) or P2SH address for any supported Decred network.
func IsValidDCRAddress(address string) bool {
	_, _, ok := decodeDCRAddressV137(address)
	return ok
}
