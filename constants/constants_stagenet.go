//go:build stagenet
// +build stagenet

// Stagenet-specific constant overrides.
package constants

func init() {
	stringOverrides = map[ConstantName]string{
		// PLACEHOLDER — the oversolvency sweep's treasury on stagenet has
		// not been finalized. This value is intentionally NOT a valid
		// smaya-HRP bech32, so `resolveOverSolvencyAddress` at S0 rejects
		// it and the sweep no-ops on stagenet. When the real smaya
		// treasury is supplied, replace this string (a byte-for-byte test
		// analogous to `TestOverSolvencyAddressMainnetExact` should be
		// added at that point).
		OverSolvencyAddress: "smaya-TREASURY-TBD",
	}
}
