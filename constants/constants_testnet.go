//go:build testnet
// +build testnet

// For Public TestNet
package constants

func init() {
	int64Overrides = map[ConstantName]int64{
		PoolCycle:                           1000,
		MinCacaoPoolDepth:                   100_00000000,
		AsgardSize:                          15,
		DesiredValidatorSet:                 30,
		ChurnInterval:                       240,
		BadValidatorRate:                    2048,
		OldValidatorRate:                    2048,
		MinimumBondInCacao:                  10000_00000000, // 10K rune
		LiquidityLockUpBlocks:               0,
		StagedPoolCost:                      10_00000000,
		PreferredAssetOutboundFeeMultiplier: 100,
		MAYANameGracePeriodBlocks:           5,
		CACAOPoolDepositMaturityBlocks:      0,
		NativeAssetGasEnabled:               1,
		ZECShieldedMemoEnabled:              1,
	}
	boolOverrides = map[ConstantName]bool{
		StrictBondLiquidityRatio: false,
	}
	stringOverrides = map[ConstantName]string{
		// tmaya1 test-network placeholder treasury for the oversolvency sweep.
		// Default bps=0 keeps the sweep a no-op unless an operator sets it.
		OverSolvencyAddress: "tmaya1zf3gsk7edzwl9syyefvfhle37cjtql35hdgtzt",
	}
}
