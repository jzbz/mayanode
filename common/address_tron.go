package common

import (
	"errors"
	"strings"

	"github.com/btcsuite/btcutil/base58"
)

const (
	// tronAddressVersion is the base58check version byte of every TRON address on
	// every network (mainnet, Nile, private nets). It renders as a leading "T".
	tronAddressVersion = byte(0x41)
	// tronAddressLength is the length of a canonical base58check TRON address.
	tronAddressLength = 34
)

// tronBase58Alphabet is the Bitcoin base58 alphabet.
const tronBase58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

var errInvalidTRONAddress = errors.New("invalid TRON address")

// DecodeTRONAddress strictly decodes a canonical base58check TRON address and
// returns its 21-byte form (0x41 followed by the 20-byte account id). It
// rejects anything else: a wrong length or leading character, a bad checksum,
// a version byte other than 0x41, a payload that is not 20 bytes, and any
// spelling that does not re-encode to the same string (so case variants and
// non-canonical encodings are refused). The hex forms (41..., 0x...) are not
// accepted.
//
// It is used by NewAddressV136/IsChainV136, so its behaviour is consensus
// relevant from network version 1.136.0: change it only behind a new version.
func DecodeTRONAddress(address string) ([]byte, error) {
	if len(address) != tronAddressLength || address[0] != 'T' {
		return nil, errInvalidTRONAddress
	}
	// btcutil's base58.Decode indexes a 256-entry table by rune and panics on
	// any rune above 255 (non-Latin-1 text, invalid UTF-8). Such a string is
	// never valid base58, so refuse it before decoding.
	for i := 0; i < len(address); i++ {
		if !strings.ContainsRune(tronBase58Alphabet, rune(address[i])) {
			return nil, errInvalidTRONAddress
		}
	}
	payload, version, err := base58.CheckDecode(address)
	if err != nil || version != tronAddressVersion || len(payload) != 20 {
		return nil, errInvalidTRONAddress
	}
	if base58.CheckEncode(payload, tronAddressVersion) != address {
		return nil, errInvalidTRONAddress
	}
	return append([]byte{tronAddressVersion}, payload...), nil
}

// EncodeTRONAddress encodes a 21-byte TRON address (0x41 followed by the
// 20-byte account id) as a base58check string.
func EncodeTRONAddress(raw []byte) (string, error) {
	if len(raw) != 21 || raw[0] != tronAddressVersion {
		return "", errInvalidTRONAddress
	}
	return base58.CheckEncode(raw[1:], tronAddressVersion), nil
}

// IsValidTRONAddress reports whether address is a canonical base58check TRON
// address (see DecodeTRONAddress).
func IsValidTRONAddress(address string) bool {
	_, err := DecodeTRONAddress(address)
	return err == nil
}
