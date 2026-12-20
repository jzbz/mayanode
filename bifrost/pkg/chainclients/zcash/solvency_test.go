package zcash

import (
	"testing"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// TestClientGetGasEstimateForSolvency verifies that ZEC applies the solvency
// buffer directly to the full ZIP-317 fee rather than treating it as per-byte.
func TestClientGetGasEstimateForSolvency(t *testing.T) {
	client := &Client{}
	client.lastFeeRate.Store(10_000)

	actual := client.GetGasEstimateForSolvency()
	expected := cosmos.NewUint(30_000)
	if !actual.Equal(expected) {
		t.Fatalf("expected %s, got %s", expected, actual)
	}
}
