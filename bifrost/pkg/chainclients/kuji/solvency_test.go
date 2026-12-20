package kuji

import (
	"testing"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// TestKujiClientGetGasEstimateForSolvency verifies that KUJI returns the
// scanner fee, which is already cached at MAYAChain's 1e8 precision.
func TestKujiClientGetGasEstimateForSolvency(t *testing.T) {
	scanner := &KujiBlockScanner{}
	scanner.setLastFee(cosmos.NewUint(2_500_000))
	client := &KujiClient{kujiScanner: scanner}

	actual := client.GetGasEstimateForSolvency()
	expected := cosmos.NewUint(2_500_000)
	if !actual.Equal(expected) {
		t.Fatalf("expected %s, got %s", expected, actual)
	}
}
