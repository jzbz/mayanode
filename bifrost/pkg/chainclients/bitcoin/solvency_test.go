package bitcoin

import (
	"testing"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// TestClientGetGasEstimateForSolvency verifies the BTC solvency buffer formula:
// 3 * estimated transaction size * fee rate, already in 1e8 protocol units.
func TestClientGetGasEstimateForSolvency(t *testing.T) {
	client := &Client{}
	client.lastFeeRate.Store(7)

	actual := client.GetGasEstimateForSolvency()
	expected := cosmos.NewUint(21_000)
	if !actual.Equal(expected) {
		t.Fatalf("expected %s, got %s", expected, actual)
	}
}
