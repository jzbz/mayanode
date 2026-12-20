//go:build regtest
// +build regtest

// For internal testing and mockneting
package constants

func init() {
	int64Overrides = map[ConstantName]int64{
		// ArtificialRagnarokBlockHeight: 200,
		DesiredValidatorSet:                 12,
		ChurnInterval:                       60, // 5 min
		ChurnRetryInterval:                  30,
		BadValidatorRate:                    60,          // 5 min
		OldValidatorRate:                    60,          // 5 min
		MinimumBondInCacao:                  100_000_000, // 1 cacao
		MaxBondProviders:                    6,           // maximum number of bond providers
		ValidatorMaxRewardRatio:             3,
		FundMigrationInterval:               2,
		LiquidityLockUpBlocks:               0,
		JailTimeKeygen:                      10,
		JailTimeKeysign:                     10,
		AsgardSize:                          6,
		MinimumNodesForYggdrasil:            4,
		VirtualMultSynthsBasisPoints:        20_000,
		MinTxOutVolumeThreshold:             2000000_00000000,
		TxOutDelayRate:                      2000000_00000000,
		PoolDepthForYggFundingMin:           500_000_00000000,
		MayaFundPerc:                        10, // The percentage for the Maya Fund when the gas is distribute
		SubsidizeReserveMultiplier:          1,
		AllowWideBlame:                      1,
		TargetOutboundFeeSurplusRune:        10_000_00000000,
		MaxOutboundFeeMultiplierBasisPoints: 20_000,
		MinOutboundFeeMultiplierBasisPoints: 15_000,
		MaxSynthPerAssetDepth:               3300,
		MaxSynthPerPoolDepth:                3_500,
		StreamingSwapMinBPFee:               25,
		SigningTransactionPeriod:            3,
		CACAOPoolDepositMaturityBlocks:      0,
		TradeAccountsEnabled:                1,
		TradeAccountsDepositEnabled:         1,
		TradeAccountsWithdrawEnabled:        1,
		NativeAssetGasEnabled:               1,
		ZECShieldedMemoEnabled:              1,
	}
	boolOverrides = map[ConstantName]bool{
		StrictBondLiquidityRatio: false,
	}
	stringOverrides = map[ConstantName]string{
		DefaultPoolStatus: "Available",
		// tmaya1 test-network dog treasury for the oversolvency sweep.
		// A deterministic tmaya-HRP bech32 so the sweep is functional on
		// regtest (default bps=0 keeps it a no-op unless a test enables it).
		OverSolvencyAddress: "tmaya1zf3gsk7edzwl9syyefvfhle37cjtql35hdgtzt",
		// derived from "letter advice cage absurd amount doctor acoustic avoid letter advice cage above"
		ZECUnifiedAddress: "uregtest12yrte58vya7tukxkurmhdkw8xht7askqlk0h94kz4mlwx5f0up0wet88larrg9qx0t92dqtkvpxxmavuxyqahhu6n3yjtwdug05g5ntwz7lv00pr35kfs5yu0ggp57f6pvm0y5k0lsqzjunxyvzgkg0yf6kh2xpk5hdxrclymsdl4kmt",                                                                                                                                                                                  // ZEC Unified Address for shielded memo reception
		ZECUIVK:           "uivkregtest143a5lc0kcdg9wveu3g7vq7p6mgr5ep2zvsu36ynmcuetqk8zwmvjdpu3c3p5s4w332y8tyvh68kscs2uwe5f30f8l945crcn278ta5ehtj9gqtnzukspkexlxutvejv3m4rtd2ry59kjfcvxxs2vpa00vu7yyupcpctqfr5qt83j7suwh9zapk7ufgf6chj7xpx9dsmcwhea37a0zx4nllnsa705sd7q7que8dcqqrj4mmm57pa6h2sylf2zs4vccfskw48tjljzkv5g5u03hj5lachjs6z6spjnt2q0vhcpqkxflzh9ylznapjgnrwcxxnwhzfjpehq6cdvurd2gdy2uq2nsj", // ZEC Incoming Viewing Key with sapling and orchard components
	}
}
