package constants

import (
	"fmt"

	"github.com/blang/semver"
)

// ConstantName the name we used to get constant values
type ConstantName int

const (
	BlocksPerDay ConstantName = iota
	BlocksPerYear
	OutboundTransactionFee
	NativeTransactionFee
	KillSwitchStart
	KillSwitchDuration
	PoolCycle
	MinCacaoPoolDepth
	MaxAvailablePools
	StagedPoolCost
	MinimumNodesForYggdrasil
	MinimumNodesForBFT
	DesiredValidatorSet
	AsgardSize
	ChurnInterval
	ChurnRetryInterval
	ValidatorsChangeWindow
	LeaveProcessPerBlockHeight
	BadValidatorRedline
	BadValidatorRate
	OldValidatorRate
	LowBondValidatorRate
	LackOfObservationPenalty
	SigningTransactionPeriod
	DoubleSignMaxAge
	PauseBond
	PauseUnbond
	MinimumBondInCacao
	FundMigrationInterval
	ArtificialRagnarokBlockHeight
	MaximumLiquidityCacao
	StrictBondLiquidityRatio
	DefaultPoolStatus
	MaxOutboundAttempts
	SlashPenalty
	PauseOnSlashThreshold
	FailKeygenSlashPoints
	FailKeysignSlashPoints
	LiquidityLockUpBlocks
	ObserveSlashPoints
	DoubleBlockSignSlashPoints
	MissBlockSignSlashPoints
	ObservationDelayFlexibility
	ForgiveSlashPeriod
	YggFundLimit
	YggFundRetry
	JailTimeKeygen
	JailTimeKeysign
	NodePauseChainBlocks
	MinSwapsPerBlock
	MaxSwapsPerBlock
	MaxSlashRatio
	MaxSynthPerAssetDepth
	MaxSynthPerPoolDepth
	MaxSynthsForSaversYield // TODO: Remove on hardfork
	VirtualMultSynths
	VirtualMultSynthsBasisPoints
	MinSlashPointsForBadValidator
	FullImpLossProtectionBlocks
	BondLockupPeriod
	MaxBondProviders
	NumberOfNewNodesPerChurn
	MinTxOutVolumeThreshold
	TxOutDelayRate
	TxOutDelayMax
	MaxTxOutOffset
	TNSRegisterFee
	TNSFeeOnSale
	TNSFeePerBlock
	PermittedSolvencyGap
	NodeOperatorFee
	ValidatorMaxRewardRatio
	PoolDepthForYggFundingMin
	MaxNodeToChurnOutForLowVersion
	MayaFundPerc
	MayaAutoBuyerPerc
	MayaFundAsgardAutoBuyerPerc
	MinCacaoForMayaFundDist
	WithdrawLimitTier1
	WithdrawLimitTier2
	WithdrawLimitTier3
	WithdrawDaysTier1
	WithdrawDaysTier2
	WithdrawDaysTier3
	WithdrawTier1
	WithdrawTier2
	WithdrawTier3
	InflationPercentageThreshold
	InflationPoolPercentage
	InflationFormulaMulValue
	InflationFormulaSumValue
	IBCReceiveEnabled
	IBCSendEnabled
	RagnarokProcessNumOfLPPerIteration
	RagnarokForceRemoveLP
	RagnarokWithBondEnabled
	SaverDepositDisabled    // TODO: Remove on hardfork
	SaverWithdrawalDisabled // TODO: Remove on hardfork
	SwapOutDexAggregationDisabled
	POLMaxNetworkDeposit
	POLMaxPoolMovement
	POLSynthUtilization
	POLBuffer
	SynthYieldBasisPoints
	SynthYieldCycle
	MinimumL1OutboundFeeUSD
	MinimumPoolLiquidityFee
	SubsidizeReserveMultiplier
	LiquidityAuction
	IncentiveCurveControl
	FullImpLossProtectionBlocksTimes4
	ZeroImpLossProtectionBlocks
	AllowWideBlame
	MaxAffiliateFeeBasisPoints
	OperationalVotesMin
	TargetOutboundFeeSurplusRune
	MaxOutboundFeeMultiplierBasisPoints
	MinOutboundFeeMultiplierBasisPoints
	SlipFeeAddedBasisPoints // TODO: remove on hardfork
	L1SlipMinBps
	PayBPNodeRewards
	PendingLiquidityAgeLimit
	StreamingSwapPause
	StreamingSwapMinBPFee
	StreamingSwapMaxLength
	StreamingSwapMaxLengthNative
	SynthsStreamingSwapsInterval
	CloutReset
	CloutLimit
	KeygenRetryInterval
	RescheduleCoalesceBlocks
	PreferredAssetOutboundFeeMultiplier
	MAYANameGracePeriodBlocks
	MultipleAffiliatesMaxCount
	SignerConcurrency
	EVMDisableContractWhitelist
	AffiliateFeeTickGranularity
	CACAOPoolEnabled
	CACAOPoolRewardsEnabled
	CACAOPoolDepositMaturityBlocks
	CACAOPoolBondWeight
	NativeAssetGasEnabled
	NativeAssetGasAddedBps
	ChurnMigrateRounds
	TradeAccountsEnabled
	TradeAccountsDepositEnabled
	TradeAccountsWithdrawEnabled
	TradeAccountsSlipMinBps
	ZECShieldedMemoEnabled
	ZECShieldedMemoTrialDecryption
	ZECMaxTrialDecryptionsPerBlock
	ZECUnifiedAddress
	ZECUIVK
	TokenOutboundMaxGasMultiplier
	AggregatorOutboundMaxGasMultiplier
	MaxDepositTxIDRetries
	SubsidizeMaxPoolDepthBasisPoints

	// These are new implicitly-0 Constants undisplayed in the API endpoint (no explicit value set).
	BurnSynths
	ManualSwapsToSynthDisabled
	MintSynths
	CheckTVLCapForPendingLiquidity

	MayaAutoBuyerSwapHalt
	HaltRebond

	// OverSolvencyToTreasuryBps is the default per-asset bps of vault surplus
	// swept to the OverSolvencyAddress each OverSolvencyCheckInterval. 0 =
	// disabled globally; overridable per-asset via the mimir template
	// "OSTBps-<CHAIN>-<SYMBOL>". Ported from thornode
	// board 574; see x/mayachain/manager_network_current.go processOverSolvency.
	OverSolvencyToTreasuryBps
	// OverSolvencyCheckInterval is the block-height cadence for the sweep.
	// Fires when IsPeriodLastBlock(ctx, interval) is true. 0 = disabled.
	// Mimir-overridable; Itz can retune without a release.
	OverSolvencyCheckInterval
	// OverSolvencyAddress is the destination bech32 for CACAO paid out by the
	// sweep. Per-network string constant, NOT a module address — see
	// constants_current.go for mainnet, per-tag files for test networks. The
	// mainnet value must match Itz's supplied treasury address exactly and is
	// asserted by a unit test.
	OverSolvencyAddress

	// OverSolvencyToTreasuryMaxSlipBps caps the maximum allowed slippage on
	// each oversolvency sweep swap. Computed as the deterministic
	// TradeTarget = spotOut × (10000 − MaxSlipBps) / 10000 at enqueue time,
	// where spotOut is CacaoDisbursementForAssetAdd(swapAmount) evaluated
	// against pool state read in the sweep. The swap queue rejects the
	// execution if the realized output would fall below TradeTarget, which
	// (combined with the per-pool size cap in OverSolvencyMaxPoolDepthBps
	// below) bounds any single sandwich a searcher can extract to at most
	// this slippage. Maya-original — no thornode analog exists (thornode
	// runs its sweep with TradeTarget=0). See !857 Bitol review 2026-09-24.
	OverSolvencyToTreasuryMaxSlipBps

	// OverSolvencyMaxPoolDepthBps caps the maximum fraction of
	// pool.BalanceAsset the sweep can enqueue per interval per asset:
	// swapAmount = min(bpsShare, MaxPoolDepthBps × pool.BalanceAsset / 10000).
	// Combined with OverSolvencyToTreasuryMaxSlipBps this bounds the
	// worst-case single-interval slip regardless of how large the surplus
	// grows. Maya-original — no thornode analog. See !857 Bitol review
	// 2026-09-24.
	OverSolvencyMaxPoolDepthBps

	// VaultTokenGasReserve is the number of MaxGas a vault keeps, per non-gas
	// token it holds on a chain, when it is picked for that chain's gas-asset
	// outbound. Above 0 it also counts every pending outbound on the chain
	// against vault balances during vault selection. 0 = off. Read from 1.136.0.
	VaultTokenGasReserve
	// POLReserveSystemIncomeBps is the share of each block's swap liquidity
	// fees moved from the Reserve to the pol_reserve module, in basis points
	// of the total. It comes out of the bond/LP share: the default 500 leaves
	// bond/LP 75% of fees, beside the fixed MayaFund 10%, CACAOPool 5%,
	// MayaAutoBuyer 1% and Reserve 4%. 0 = disabled. Ported from THORNode's
	// POL Reserve (thornode 8827b9bd07); MAYAChain has no block emission, so
	// the base is swap liquidity fees only.
	POLReserveSystemIncomeBps
	// POLReserveMaxDeployment is the maximum CACAO the pol_reserve module adds
	// to one pool per block. 0 = deployment disabled; income still accrues.
	POLReserveMaxDeployment
)

const (
	SaversStreamingSwapsInterval = SynthsStreamingSwapsInterval // TODO: remove on hardfork
)

var nameToString = map[ConstantName]string{
	BlocksPerDay:                        "BlocksPerDay",
	BlocksPerYear:                       "BlocksPerYear",
	OutboundTransactionFee:              "OutboundTransactionFee",
	NativeTransactionFee:                "NativeTransactionFee",
	PoolCycle:                           "PoolCycle",
	MinCacaoPoolDepth:                   "MinRunePoolDepth", // Can't change the string value, because we would have to account for the version change when mimir is used
	MaxAvailablePools:                   "MaxAvailablePools",
	StagedPoolCost:                      "StagedPoolCost",
	KillSwitchStart:                     "KillSwitchStart",
	KillSwitchDuration:                  "KillSwitchDuration",
	MinimumNodesForYggdrasil:            "MinimumNodesForYggdrasil",
	MinimumNodesForBFT:                  "MinimumNodesForBFT",
	DesiredValidatorSet:                 "DesiredValidatorSet",
	AsgardSize:                          "AsgardSize",
	ChurnInterval:                       "ChurnInterval",
	ChurnRetryInterval:                  "ChurnRetryInterval",
	BadValidatorRedline:                 "BadValidatorRedline",
	BadValidatorRate:                    "BadValidatorRate",
	OldValidatorRate:                    "OldValidatorRate",
	LowBondValidatorRate:                "LowBondValidatorRate",
	LackOfObservationPenalty:            "LackOfObservationPenalty",
	SigningTransactionPeriod:            "SigningTransactionPeriod",
	DoubleSignMaxAge:                    "DoubleSignMaxAge",
	PauseBond:                           "PauseBond",
	PauseUnbond:                         "PauseUnbond",
	MinimumBondInCacao:                  "MinimumBondInRune", // Can't change the string value, because we would have to account for the version change when mimir is used
	MaxBondProviders:                    "MaxBondProviders",
	FundMigrationInterval:               "FundMigrationInterval",
	ArtificialRagnarokBlockHeight:       "ArtificialRagnarokBlockHeight",
	MaximumLiquidityCacao:               "MaximumLiquidityRune", // Can't change the string value, because we would have to account for the version change when mimir is used
	StrictBondLiquidityRatio:            "StrictBondLiquidityRatio",
	DefaultPoolStatus:                   "DefaultPoolStatus",
	MaxOutboundAttempts:                 "MaxOutboundAttempts",
	SlashPenalty:                        "SlashPenalty",
	PauseOnSlashThreshold:               "PauseOnSlashThreshold",
	FailKeygenSlashPoints:               "FailKeygenSlashPoints",
	FailKeysignSlashPoints:              "FailKeysignSlashPoints",
	LiquidityLockUpBlocks:               "LiquidityLockUpBlocks",
	ObserveSlashPoints:                  "ObserveSlashPoints",
	MissBlockSignSlashPoints:            "MissBlockSignSlashPoints",
	DoubleBlockSignSlashPoints:          "DoubleBlockSignSlashPoints",
	ObservationDelayFlexibility:         "ObservationDelayFlexibility",
	ForgiveSlashPeriod:                  "ForgiveSlashPeriod",
	YggFundLimit:                        "YggFundLimit",
	YggFundRetry:                        "YggFundRetry",
	JailTimeKeygen:                      "JailTimeKeygen",
	JailTimeKeysign:                     "JailTimeKeysign",
	NodePauseChainBlocks:                "NodePauseChainBlocks",
	MinSwapsPerBlock:                    "MinSwapsPerBlock",
	MaxSwapsPerBlock:                    "MaxSwapsPerBlock",
	VirtualMultSynths:                   "VirtualMultSynths",
	VirtualMultSynthsBasisPoints:        "VirtualMultSynthsBasisPoints",
	MaxSynthPerAssetDepth:               "MaxSynthPerAssetDepth",
	MaxSynthPerPoolDepth:                "MaxSynthPerPoolDepth",
	MaxSynthsForSaversYield:             "MaxSynthsForSaversYield",
	MinSlashPointsForBadValidator:       "MinSlashPointsForBadValidator",
	MaxSlashRatio:                       "MaxSlashRatio",
	FullImpLossProtectionBlocks:         "FullImpLossProtectionBlocks",
	BondLockupPeriod:                    "BondLockupPeriod",
	NumberOfNewNodesPerChurn:            "NumberOfNewNodesPerChurn",
	MinTxOutVolumeThreshold:             "MinTxOutVolumeThreshold",
	TxOutDelayRate:                      "TxOutDelayRate",
	TxOutDelayMax:                       "TxOutDelayMax",
	MaxTxOutOffset:                      "MaxTxOutOffset",
	TNSRegisterFee:                      "TNSRegisterFee",
	TNSFeeOnSale:                        "TNSFeeOnSale",
	TNSFeePerBlock:                      "TNSFeePerBlock",
	PermittedSolvencyGap:                "PermittedSolvencyGap",
	ValidatorMaxRewardRatio:             "ValidatorMaxRewardRatio",
	NodeOperatorFee:                     "NodeOperatorFee",
	PoolDepthForYggFundingMin:           "PoolDepthForYggFundingMin",
	MaxNodeToChurnOutForLowVersion:      "MaxNodeToChurnOutForLowVersion",
	MayaFundPerc:                        "MayaFundPerc",
	MayaAutoBuyerPerc:                   "MayaAutoBuyerPerc",
	MayaFundAsgardAutoBuyerPerc:         "MayaFundAsgardAutoBuyerPerc",
	MinCacaoForMayaFundDist:             "MinRuneForMayaFundDist", // Can't change the string value, because we would have to account for the version change when mimir is used
	WithdrawLimitTier1:                  "WithdrawLimitTier1",
	WithdrawLimitTier2:                  "WithdrawLimitTier2",
	WithdrawLimitTier3:                  "WithdrawLimitTier3",
	WithdrawDaysTier1:                   "WithdrawDaysTier1",
	WithdrawDaysTier2:                   "WithdrawDaysTier2",
	WithdrawDaysTier3:                   "WithdrawDaysTier3",
	WithdrawTier1:                       "WithdrawTier1",
	WithdrawTier2:                       "WithdrawTier2",
	WithdrawTier3:                       "WithdrawTier3",
	InflationPercentageThreshold:        "InflationPercentageThreshold",
	InflationPoolPercentage:             "InflationPoolPercentage",
	InflationFormulaMulValue:            "InflationFormulaMulValue",
	InflationFormulaSumValue:            "InflationFormulaSumValue",
	IBCReceiveEnabled:                   "IBCReceiveEnabled",
	IBCSendEnabled:                      "IBCSendEnabled",
	SaverDepositDisabled:                "SaverDepositDisabled",
	SaverWithdrawalDisabled:             "SaverWithdrawalDisabled",
	SwapOutDexAggregationDisabled:       "SwapOutDexAggregationDisabled",
	POLMaxNetworkDeposit:                "POLMaxNetworkDeposit",
	POLMaxPoolMovement:                  "POLMaxPoolMovement",
	POLSynthUtilization:                 "POLSynthUtilization",
	POLBuffer:                           "POLBuffer",
	RagnarokProcessNumOfLPPerIteration:  "RagnarokProcessNumOfLPPerIteration",
	RagnarokForceRemoveLP:               "RagnarokForceRemoveLP",
	RagnarokWithBondEnabled:             "RagnarokWithBondEnabled",
	SynthYieldBasisPoints:               "SynthYieldBasisPoints",
	SynthYieldCycle:                     "SynthYieldCycle",
	MinimumL1OutboundFeeUSD:             "MinimumL1OutboundFeeUSD",
	MinimumPoolLiquidityFee:             "MinimumPoolLiquidityFee",
	SubsidizeReserveMultiplier:          "SubsidizeReserveMultiplier",
	LiquidityAuction:                    "LiquidityAuction",
	IncentiveCurveControl:               "IncentiveCurveControl",
	FullImpLossProtectionBlocksTimes4:   "FullImpLossProtectionBlocksTimes4",
	ZeroImpLossProtectionBlocks:         "ZeroImpLossProtectionBlocks",
	AllowWideBlame:                      "AllowWideBlame",
	MaxAffiliateFeeBasisPoints:          "MaxAffiliateFeeBasisPoints",
	OperationalVotesMin:                 "OperationalVotesMin",
	TargetOutboundFeeSurplusRune:        "TargetOutboundFeeSurplusRune",
	MaxOutboundFeeMultiplierBasisPoints: "MaxOutboundFeeMultiplierBasisPoints",
	MinOutboundFeeMultiplierBasisPoints: "MinOutboundFeeMultiplierBasisPoints",
	SlipFeeAddedBasisPoints:             "SlipFeeAddedBasisPoints", // TODO: remove on hardfork
	L1SlipMinBps:                        "L1SlipMinBps",
	PayBPNodeRewards:                    "PayBPNodeRewards",
	PendingLiquidityAgeLimit:            "PendingLiquidityAgeLimit",
	StreamingSwapPause:                  "StreamingSwapPause",
	StreamingSwapMinBPFee:               "StreamingSwapMinBPFee",
	StreamingSwapMaxLength:              "StreamingSwapMaxLength",
	StreamingSwapMaxLengthNative:        "StreamingSwapMaxLengthNative",
	SaversStreamingSwapsInterval:        "SaversStreamingSwapsInterval",
	CloutReset:                          "CloutReset",
	CloutLimit:                          "CloutLimit",
	KeygenRetryInterval:                 "KeygenRetryInterval",
	RescheduleCoalesceBlocks:            "RescheduleCoalesceBlocks",
	PreferredAssetOutboundFeeMultiplier: "PreferredAssetOutboundFeeMultiplier",
	MAYANameGracePeriodBlocks:           "MAYANameGracePeriodBlocks",
	MultipleAffiliatesMaxCount:          "MultipleAffiliatesMaxCount",
	SignerConcurrency:                   "SignerConcurrency",
	EVMDisableContractWhitelist:         "EVMDisableContractWhitelist",
	AffiliateFeeTickGranularity:         "AffiliateFeeTickGranularity",
	CACAOPoolEnabled:                    "CACAOPoolEnabled",
	CACAOPoolRewardsEnabled:             "CACAOPoolRewardsEnabled",
	CACAOPoolDepositMaturityBlocks:      "CACAOPoolDepositMaturityBlocks",
	CACAOPoolBondWeight:                 "CACAOPoolBondWeight",
	NativeAssetGasEnabled:               "NativeAssetGasEnabled",
	NativeAssetGasAddedBps:              "NativeAssetGasAddedBps",
	ChurnMigrateRounds:                  "ChurnMigrateRounds",
	TradeAccountsEnabled:                "TradeAccountsEnabled",
	TradeAccountsDepositEnabled:         "TradeAccountsDepositEnabled",
	TradeAccountsWithdrawEnabled:        "TradeAccountsWithdrawEnabled",
	TradeAccountsSlipMinBps:             "TradeAccountsSlipMinBps",
	ZECShieldedMemoEnabled:              "ZECShieldedMemoEnabled",
	ZECShieldedMemoTrialDecryption:      "ZECShieldedMemoTrialDecryption",
	ZECMaxTrialDecryptionsPerBlock:      "ZECMaxTrialDecryptionsPerBlock",
	ZECUnifiedAddress:                   "ZECUnifiedAddress",
	ZECUIVK:                             "ZECUIVK",
	TokenOutboundMaxGasMultiplier:       "TokenOutboundMaxGasMultiplier",
	AggregatorOutboundMaxGasMultiplier:  "AggregatorOutboundMaxGasMultiplier",
	MaxDepositTxIDRetries:               "MaxDepositTxIDRetries",
	SubsidizeMaxPoolDepthBasisPoints:    "SubsidizeMaxPoolDepthBasisPoints",
	CheckTVLCapForPendingLiquidity:      "CheckTVLCapForPendingLiquidity",
	MayaAutoBuyerSwapHalt:               "MayaAutoBuyerSwapHalt",
	HaltRebond:                          "HaltRebond",
	OverSolvencyToTreasuryBps:           "OverSolvencyToTreasuryBps",
	OverSolvencyCheckInterval:           "OverSolvencyCheckInterval",
	OverSolvencyAddress:                 "OverSolvencyAddress",
	OverSolvencyToTreasuryMaxSlipBps:    "OverSolvencyToTreasuryMaxSlipBps",
	OverSolvencyMaxPoolDepthBps:         "OverSolvencyMaxPoolDepthBps",
	VaultTokenGasReserve:                "VaultTokenGasReserve",
	POLReserveSystemIncomeBps:           "POLReserveSystemIncomeBps",
	POLReserveMaxDeployment:             "POLReserveMaxDeployment",
}

// String implement fmt.stringer
func (cn ConstantName) String() string {
	val, ok := nameToString[cn]
	if !ok {
		return "NA"
	}
	return val
}

// ConstantValues define methods used to get constant values
type ConstantValues interface {
	fmt.Stringer
	GetInt64Value(name ConstantName) int64
	GetBoolValue(name ConstantName) bool
	GetStringValue(name ConstantName) string
}

// GetConstantValues will return an  implementation of ConstantValues which provide ways to get constant values
func GetConstantValues(ver semver.Version) ConstantValues {
	switch {
	case ver.GTE(semver.MustParse("1.133.0")): // MaxDepositTxIDRetries
		return NewConstantValueVCUR()
	case ver.GTE(semver.MustParse("1.129.0")):
		return NewConstantValueV129()
	case ver.GTE(semver.MustParse("1.127.0")): // fix/ragnarok
		return NewConstantValueV127()
	case ver.GTE(semver.MustParse("1.126.0")):
		return NewConstantValueV126()
	case ver.GTE(semver.MustParse("1.125.0")):
		return NewConstantValueV125()
	case ver.GTE(semver.MustParse("1.124.0")):
		return NewConstantValueV124()
	case ver.GTE(semver.MustParse("1.123.0")):
		return NewConstantValueV123()
	case ver.GTE(semver.MustParse("1.118.0")):
		return NewConstantValueV118()
	case ver.GTE(semver.MustParse("1.113.0")):
		return NewConstantValue113()
	case ver.GTE(semver.MustParse("1.112.0")):
		return NewConstantValue112()
	case ver.GTE(semver.MustParse("1.110.0")):
		return NewConstantValue110()
	case ver.GTE(semver.MustParse("1.108.0")):
		return NewConstantValue108()
	case ver.GTE(semver.MustParse("1.107.0")):
		return NewConstantValue107()
	case ver.GTE(semver.MustParse("1.106.0")):
		return NewConstantValue106()
	case ver.GTE(semver.MustParse("1.102.0")):
		return NewConstantValue102()
	case ver.GTE(semver.MustParse("0.1.0")):
		return NewConstantValue010()
	default:
		return nil
	}
}
