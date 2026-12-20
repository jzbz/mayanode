package xrd_test

import (
	"testing"

	_ "github.com/radixdlt/radix-engine-toolkit-go/v2/radix_engine_toolkit_uniffi"
)

func TestBindingContractVersion(t *testing.T) {
	// Package import triggers init() which runs uniffiCheckChecksums()
	// If contract version mismatches, test panics with:
	//   "radix_engine_toolkit_uniffi: UniFFI contract version mismatch"
	t.Log("XRD binding contract version verified")
}
