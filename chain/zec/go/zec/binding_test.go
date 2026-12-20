package zec_test

import (
	"testing"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
)

func TestBindingContractVersion(t *testing.T) {
	// Package import triggers init() which runs uniffiCheckChecksums()
	// If contract version mismatches, test panics with:
	//   "zec: UniFFI contract version mismatch"
	if err := zec.InitZec(); err != nil {
		t.Fatalf("Failed to initialize ZEC bindings: %v", err)
	}
	t.Log("ZEC binding contract version verified")
}
