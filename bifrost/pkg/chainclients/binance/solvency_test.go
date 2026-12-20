package binance

import (
	"testing"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// TestBinanceGetGasEstimateForSolvency verifies that BNB applies the threefold
// solvency buffer to the scanner's single-transfer fee.
func TestBinanceGetGasEstimateForSolvency(t *testing.T) {
	scanner := &BinanceBlockScanner{}
	scanner.singleFee.Store(37_500)
	client := &Binance{bnbScanner: scanner}

	actual := client.GetGasEstimateForSolvency()
	expected := cosmos.NewUint(112_500)
	if !actual.Equal(expected) {
		t.Fatalf("expected %s, got %s", expected, actual)
	}
}
