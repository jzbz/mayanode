package radix

import (
	"testing"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// TestClientGetGasEstimateForSolvency verifies that XRD returns the scanner's
// total fee after its atto-XRD to MAYAChain precision conversion.
func TestClientGetGasEstimateForSolvency(t *testing.T) {
	scanner := &RadixScanner{}
	scanner.setNetworkFee(20, 30, cosmos.NewUint(50_000_000))
	client := &Client{radixScanner: scanner}

	actual := client.GetGasEstimateForSolvency()
	expected := cosmos.NewUint(50_000_000)
	if !actual.Equal(expected) {
		t.Fatalf("expected %s, got %s", expected, actual)
	}
}
