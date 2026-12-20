package common

import (
	"github.com/btcsuite/btcutil/bech32"
	"github.com/mr-tron/base58"
)

// solAddressBytes is the length of a Solana account address (an ed25519
// public key, or a program derived address off the curve).
const solAddressBytes = 32

// IsValidSOLAddress reports whether address is a Solana account address: a
// base58 string that decodes to exactly 32 bytes. There is no on-curve check,
// program derived addresses are valid recipients. Base58 has no checksum and
// is case sensitive, so a case variant of a valid address is a different
// valid address.
func IsValidSOLAddress(address string) bool {
	// 32 bytes encode to at most 44 base58 characters.
	if len(address) == 0 || len(address) > 44 {
		return false
	}
	decoded, err := base58.Decode(address)
	if err != nil {
		return false
	}
	return len(decoded) == solAddressBytes
}

// isSOLAddressV136 reports whether address is a SOL address from network
// version 1.136.0: a 32-byte base58 string that is not also a checksum-valid
// bech32 or bech32m string. About 8% of 43-character maya1.../thor1...
// addresses (and other bech32 accounts) contain no 0 or l and decode to 32
// bytes; funds sent to them on Solana would be lost. A real SOL address is a
// valid bech32 string only by chance (single case and a 30-bit checksum), so
// none is refused in practice.
func isSOLAddressV136(address string) bool {
	if !IsValidSOLAddress(address) {
		return false
	}
	_, _, err := bech32.Decode(address)
	return err != nil
}

// solBlacklistedAddresses are Solana program and sysvar accounts that must
// never receive an outbound: a System transfer to them fails on chain (or
// burns the funds), and the outbound would be retried until it is
// rescheduled. The memo, compute-budget, token and loader programs are
// executable accounts, which cannot be credited.
var solBlacklistedAddresses = map[string]struct{}{
	"11111111111111111111111111111111":             {}, // System program
	"MemoSq4gqABAXKb96qnH8TysNcWxMyWCqXgDLGmfcHr":  {}, // Memo program v2
	"Memo1UhkJRfHyvLMcVucJwxXeuD728EqVDDwQDxFMNo":  {}, // Memo program v1
	"ComputeBudget111111111111111111111111111111":  {}, // Compute budget program
	"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA":  {}, // SPL Token program
	"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb":  {}, // SPL Token-2022 program
	"ATokenGPvbdGVxr1b2hvZbsiqW5xWH25efTNsLJA8knL": {}, // Associated token account program
	"1nc1nerator11111111111111111111111111111111":  {}, // Incinerator (burns lamports)
	"Vote111111111111111111111111111111111111111":  {}, // Vote program
	"Stake11111111111111111111111111111111111111":  {}, // Stake program
	"Config1111111111111111111111111111111111111":  {}, // Config program
	"AddressLookupTab1e1111111111111111111111111":  {}, // Address lookup table program
	"BPFLoader1111111111111111111111111111111111":  {}, // BPF loader (deprecated)
	"BPFLoader2111111111111111111111111111111111":  {}, // BPF loader
	"BPFLoaderUpgradeab1e11111111111111111111111":  {}, // Upgradeable BPF loader
	"NativeLoader1111111111111111111111111111111":  {}, // Native loader
	"Ed25519SigVerify111111111111111111111111111":  {}, // Ed25519 signature verify program
	"KeccakSecp256k11111111111111111111111111111":  {}, // Secp256k1 signature verify program
}

// solSysvarPrefix is the base58 prefix shared by every sysvar account
// (SysvarRent111..., SysvarC1ock111..., ...).
const solSysvarPrefix = "Sysvar"

// isSOLBlacklistedAddress reports whether address is a Solana program or
// sysvar account that must never be an outbound destination. The comparison
// is exact: base58 is case sensitive.
func isSOLBlacklistedAddress(address string) bool {
	if _, ok := solBlacklistedAddresses[address]; ok {
		return true
	}
	return len(address) >= len(solSysvarPrefix) && address[:len(solSysvarPrefix)] == solSysvarPrefix
}
