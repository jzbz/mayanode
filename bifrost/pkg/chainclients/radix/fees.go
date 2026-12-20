package radix

import (
	"fmt"

	"gitlab.com/mayachain/mayanode/common/cosmos"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/radix/decimal"

	"github.com/radixdlt/maya/radix_core_api_client/models"
	ret "github.com/radixdlt/radix-engine-toolkit-go/v2/radix_engine_toolkit_uniffi"
	"gitlab.com/mayachain/mayanode/common"
)

var (
	XrdFeeEstimateInRadixSubunits = cosmos.NewUint(500000000000000000) // 0.5 XRD
	XrdFeeEstimateInMayaSubunits  = decimal.DecimalSubunitsToMayaRoundingDown(XrdFeeEstimateInRadixSubunits)
)

func GetTotalTxnFee(receipt models.TransactionReceiptable) (common.Gas, error) {
	feeSummary := receipt.GetFeeSummary()

	total, err := ret.NewDecimal("0")
	if err != nil {
		return common.Gas{}, fmt.Errorf("could not create new decimal: %w", err)
	}

	xrdTotalExecutionCostStr := *feeSummary.GetXrdTotalExecutionCost()
	xrdTotalExecutionCost, err := ret.NewDecimal(xrdTotalExecutionCostStr)
	if err != nil {
		return common.Gas{}, fmt.Errorf("could not create Decimal from %s: %w", xrdTotalExecutionCostStr, err)
	}
	total, err = total.Add(xrdTotalExecutionCost)
	if err != nil {
		return common.Gas{}, fmt.Errorf("decimal addition failed: %w", err)
	}

	xrdTotalFinalizationCostStr := *feeSummary.GetXrdTotalFinalizationCost()
	xrdTotalFinalizationCost, err := ret.NewDecimal(xrdTotalFinalizationCostStr)
	if err != nil {
		return common.Gas{}, fmt.Errorf("could not create Decimal from %s: %w", xrdTotalFinalizationCostStr, err)
	}
	total, err = total.Add(xrdTotalFinalizationCost)
	if err != nil {
		return common.Gas{}, fmt.Errorf("decimal addition failed: %w", err)
	}

	xrdTotalRoyaltyCostStr := *feeSummary.GetXrdTotalRoyaltyCost()
	xrdTotalRoyaltyCost, err := ret.NewDecimal(xrdTotalRoyaltyCostStr)
	if err != nil {
		return common.Gas{}, fmt.Errorf("could not create Decimal from %s: %w", xrdTotalRoyaltyCostStr, err)
	}
	total, err = total.Add(xrdTotalRoyaltyCost)
	if err != nil {
		return common.Gas{}, fmt.Errorf("decimal addition failed: %w", err)
	}

	xrdTotalStorageCostStr := *feeSummary.GetXrdTotalStorageCost()
	xrdTotalStorageCost, err := ret.NewDecimal(xrdTotalStorageCostStr)
	if err != nil {
		return common.Gas{}, fmt.Errorf("could not create Decimal from %s: %w", xrdTotalStorageCostStr, err)
	}
	total, err = total.Add(xrdTotalStorageCost)
	if err != nil {
		return common.Gas{}, fmt.Errorf("decimal addition failed: %w", err)
	}

	xrdTotalTippingCostStr := *feeSummary.GetXrdTotalTippingCost()
	xrdTotalTippingCost, err := ret.NewDecimal(xrdTotalTippingCostStr)
	if err != nil {
		return common.Gas{}, fmt.Errorf("could not create Decimal from %s: %w", xrdTotalTippingCostStr, err)
	}
	total, err = total.Add(xrdTotalTippingCost)
	if err != nil {
		return common.Gas{}, fmt.Errorf("decimal addition failed: %w", err)
	}

	totalUintSubunits, err := decimal.NonNegativeDecimalToUintSubunits(total)
	if err != nil {
		return common.Gas{}, fmt.Errorf("failed to convert decimal to uint subunits: %w", err)
	}

	return common.Gas{
		{
			Asset:  common.XRDAsset,
			Amount: decimal.DecimalSubunitsToMayaRoundingUp(totalUintSubunits),
		},
	}, nil
}

// ExtractNetworkFeeFromSummary derives the cost-unit size, per-cost-unit rate (in atto XRD),
// and total fee (rounded up to MAYA subunits) from a Radix fee summary.
func ExtractNetworkFeeFromSummary(feeSummary models.FeeSummaryable) (transactionSize, transactionFeeRate uint64, totalFeeInMaya cosmos.Uint, err error) {
	if feeSummary == nil {
		return 0, 0, cosmos.Uint{}, fmt.Errorf("fee summary is nil")
	}

	// Extract cost units
	totalCostUnits := cosmos.ZeroUint()
	if ptr := feeSummary.GetExecutionCostUnitsConsumed(); ptr != nil && *ptr > 0 {
		totalCostUnits = totalCostUnits.Add(cosmos.NewUint(uint64(*ptr)))
	}
	if ptr := feeSummary.GetFinalizationCostUnitsConsumed(); ptr != nil && *ptr > 0 {
		totalCostUnits = totalCostUnits.Add(cosmos.NewUint(uint64(*ptr)))
	}

	if totalCostUnits.IsZero() {
		return 0, 0, cosmos.Uint{}, fmt.Errorf("total cost units is zero")
	}

	totalFeeSubunits := cosmos.ZeroUint()
	costFields := []*string{
		feeSummary.GetXrdTotalExecutionCost(),
		feeSummary.GetXrdTotalFinalizationCost(),
		feeSummary.GetXrdTotalRoyaltyCost(),
		feeSummary.GetXrdTotalStorageCost(),
		feeSummary.GetXrdTotalTippingCost(),
	}

	for _, val := range costFields {
		if val == nil {
			continue
		}
		dec, decErr := ret.NewDecimal(*val)
		if decErr != nil {
			return 0, 0, cosmos.Uint{}, fmt.Errorf("could not create Decimal from %s: %w", *val, decErr)
		}
		subunits, convErr := decimal.NonNegativeDecimalToUintSubunits(dec)
		if convErr != nil {
			return 0, 0, cosmos.Uint{}, fmt.Errorf("failed to convert decimal to uint subunits for %s: %w", *val, convErr)
		}
		totalFeeSubunits = totalFeeSubunits.Add(subunits)
	}

	if totalFeeSubunits.IsZero() {
		return 0, 0, cosmos.Uint{}, fmt.Errorf("total XRD fee is zero")
	}

	// price per cost unit, rounded up to avoid underpaying
	pricePerCostUnit := totalFeeSubunits.Add(totalCostUnits.SubUint64(1)).Quo(totalCostUnits)

	if pricePerCostUnit.BigInt().BitLen() > 64 {
		return 0, 0, cosmos.Uint{}, fmt.Errorf("cost unit price overflows uint64")
	}
	if totalCostUnits.BigInt().BitLen() > 64 {
		return 0, 0, cosmos.Uint{}, fmt.Errorf("cost units overflow uint64")
	}

	transactionSize = totalCostUnits.BigInt().Uint64()
	transactionFeeRate = pricePerCostUnit.BigInt().Uint64()
	totalFeeInMaya = decimal.DecimalSubunitsToMayaRoundingUp(totalFeeSubunits)

	return transactionSize, transactionFeeRate, totalFeeInMaya, nil
}
