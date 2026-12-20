package evm

import (
	"math"
	"testing"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

func TestSolvencyGasEstimate(t *testing.T) {
	tests := []struct {
		name        string
		chain       common.Chain
		maxGasLimit uint64
		gasRate     uint64
		expected    cosmos.Uint
	}{
		{
			name:        "ETH converts gwei",
			chain:       common.ETHChain,
			maxGasLimit: 21_000,
			gasRate:     40,
			expected:    cosmos.NewUint(252_000),
		},
		{
			name:        "AVAX converts nAVAX",
			chain:       common.AVAXChain,
			maxGasLimit: 100,
			gasRate:     20,
			expected:    cosmos.NewUint(600),
		},
		{
			name:        "ARB converts centigwei",
			chain:       common.ARBChain,
			maxGasLimit: 100,
			gasRate:     2_000,
			expected:    cosmos.NewUint(600),
		},
		{
			name:        "large inputs do not overflow uint64",
			chain:       common.AVAXChain,
			maxGasLimit: math.MaxUint64,
			gasRate:     math.MaxUint64,
			expected:    cosmos.NewUintFromString("102084710076281539027944335785304732467"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actual := SolvencyGasEstimate(tc.chain, tc.maxGasLimit, tc.gasRate)
			if !actual.Equal(tc.expected) {
				t.Fatalf("expected %s, got %s", tc.expected, actual)
			}
		})
	}
}
