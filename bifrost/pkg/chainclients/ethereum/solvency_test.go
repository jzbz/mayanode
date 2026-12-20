package ethereum

import (
	"testing"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
)

// TestClientGetGasEstimateForSolvency verifies the ETH solvency buffer formula:
// 3 * max gas * gas rate, converted from gwei to 1e8 protocol units.
func TestClientGetGasEstimateForSolvency(t *testing.T) {
	scanner := &ETHScanner{}
	scanner.lastReportedGasPrice.Store(40)
	client := &Client{
		cfg: config.BifrostChainConfiguration{
			ChainID: common.ETHChain,
			BlockScanner: config.BifrostBlockScannerConfiguration{
				MaxGasLimit: 21_000,
			},
		},
		ethScanner: scanner,
	}

	actual := client.GetGasEstimateForSolvency()
	expected := cosmos.NewUint(252_000)
	if !actual.Equal(expected) {
		t.Fatalf("expected %s, got %s", expected, actual)
	}
}
