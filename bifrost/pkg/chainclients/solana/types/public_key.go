package types

import (
	"fmt"

	"github.com/mr-tron/base58"
)

const (
	// PublicKeyLength is the length of a Solana account address in bytes.
	PublicKeyLength = 32
)

// PublicKey is a Solana account address (an ed25519 public key or a program
// derived address).
type PublicKey [PublicKeyLength]byte

func (p PublicKey) String() string {
	return p.ToBase58()
}

func (p PublicKey) Bytes() []byte {
	return p[:]
}

// EqualsString compares with the exact base58 string. Base58 is case
// sensitive: a case variant of an address is a different account.
func (p PublicKey) EqualsString(s string) bool {
	return p.ToBase58() == s
}

// MustPublicKeyFromString parses a constant address and panics if it is not a
// valid 32-byte base58 address. Use it for compile-time constants only.
func MustPublicKeyFromString(s string) PublicKey {
	pk, err := PublicKeyFromString(s)
	if err != nil {
		panic(err)
	}
	return pk
}

// PublicKeyFromString parses a base58 address. It fails unless the string
// decodes to exactly 32 bytes: a shorter or longer value is never padded or
// truncated into some other account.
func PublicKeyFromString(s string) (PublicKey, error) {
	d, err := base58.Decode(s)
	if err != nil {
		return PublicKey{}, fmt.Errorf("invalid base58 public key: %w", err)
	}
	return PublicKeyFromBytes(d)
}

func (p PublicKey) ToBase58() string {
	return base58.Encode(p[:])
}

// PublicKeyFromBytes copies exactly 32 bytes into a PublicKey.
func PublicKeyFromBytes(b []byte) (PublicKey, error) {
	var pubkey PublicKey
	if len(b) != PublicKeyLength {
		return pubkey, fmt.Errorf("invalid public key length %d, want %d", len(b), PublicKeyLength)
	}
	copy(pubkey[:], b)
	return pubkey, nil
}
