package thorchain

import (
	"testing"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// TestCosmosClientGetGasEstimateForSolvency verifies that THOR returns its
// scanner fee directly because RUNE and MAYAChain balances both use 1e8 units.
func TestCosmosClientGetGasEstimateForSolvency(t *testing.T) {
	scanner := &CosmosBlockScanner{}
	scanner.setLastFee(cosmos.NewUint(2_000_000))
	client := &CosmosClient{cosmosScanner: scanner}

	actual := client.GetGasEstimateForSolvency()
	expected := cosmos.NewUint(2_000_000)
	if !actual.Equal(expected) {
		t.Fatalf("expected %s, got %s", expected, actual)
	}
}
