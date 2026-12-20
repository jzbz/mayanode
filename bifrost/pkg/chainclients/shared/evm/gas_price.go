package evm

import (
	"math/big"
	"sort"

	"github.com/blang/semver"
	etypes "github.com/ethereum/go-ethereum/core/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// observedGasFloorRemovedVersion is the network version from which observed EVM gas
// is reported at the transaction's real gas price instead of being floored at a
// hardcoded 10 gwei (1 centigwei on ARB). Observed gas is part of the observation
// nodes must agree on, so the switch is gated on the network version.
var observedGasFloorRemovedVersion = semver.MustParse("1.133.0")

// EffectiveGasPriceVersion is the network version from which bifrost uses the receipt
// effectiveGasPrice (what the sender actually paid per gas) for observed gas and for
// the gas price oracle. Before it, tx.GasPrice() is used, which is the fee cap on
// dynamic-fee transactions and overstates the fee. Both values are part of what nodes
// vote on (observed gas, network fee), so the switch waits for the network version and
// mixed-version validator sets keep agreeing.
var EffectiveGasPriceVersion = semver.MustParse("1.136.0")

// GasPriceResolutionWei converts the configured block_scanner.gas_price_resolution,
// expressed in the chain's gas-rate units (gwei on ETH, centigwei on ARB, ...), to wei.
// It is the same conversion the scanner applies when it rounds the reported network fee.
func GasPriceResolutionWei(chain common.Chain, resolution int64) *big.Int {
	if resolution < 1 {
		resolution = 1
	}
	_, gasRateUnitsPerOne := chain.GetGasUnits()
	return cosmos.NewUint(uint64(resolution)).MulUint64(common.WeiPerOne).Quo(gasRateUnitsPerOne).BigInt()
}

// RoundGasRateToResolution rounds a wei gas rate up to the nearest multiple of
// resolutionWei, never below one resolution step. The scanner reports the network fee
// rounded up to the same resolution, so signing with the same rounding keeps the
// signer's rate aligned with what consensus scheduled as MaxGas. Before this, the
// signer rounded to a hardcoded 10 gwei bucket regardless of the configured
// resolution: with a 1 gwei resolution every ETH outbound below 10 gwei failed the
// MaxGas check and rescheduled forever (MR !834 fallout).
func RoundGasRateToResolution(gasRateWei, resolutionWei *big.Int) *big.Int {
	if resolutionWei == nil || resolutionWei.Sign() <= 0 {
		return new(big.Int).Set(gasRateWei)
	}
	rounded := new(big.Int).Add(gasRateWei, new(big.Int).Sub(resolutionWei, big.NewInt(1)))
	rounded.Div(rounded, resolutionWei)
	if rounded.Sign() <= 0 {
		rounded.SetInt64(1)
	}
	return rounded.Mul(rounded, resolutionWei)
}

// ObservedGasPrice returns the gas price to record for an observed transaction.
// Below observedGasFloorRemovedVersion the historical floor (legacyFloorWei, 10 gwei
// on ETH, 1 centigwei on ARB) is kept so observations stay identical to older
// bifrosts; from that version on the real gas price is used, otherwise an outbound
// honestly signed at 1-9 gwei would be observed as 10 gwei, exceed its MaxGas and get
// the vault slashed in handler_common_outbound.
func ObservedGasPrice(txGasPrice, legacyFloorWei *big.Int, version semver.Version) *big.Int {
	price := new(big.Int).Set(txGasPrice)
	if version.GTE(observedGasFloorRemovedVersion) {
		return price
	}
	if legacyFloorWei != nil && price.Cmp(legacyFloorWei) < 0 {
		return new(big.Int).Set(legacyFloorWei)
	}
	return price
}

// ObservedTxGasPrice returns the per-gas price to record for an observed transaction.
// From EffectiveGasPriceVersion it is the receipt effectiveGasPrice; a receipt without
// one (older RPCs) falls back to tx.GasPrice(), the historical value. Below that
// version the historical value (with the pre-1.133 legacy floor) is kept so the
// observation matches older bifrosts. The result never aliases its inputs.
func ObservedTxGasPrice(tx *etypes.Transaction, receipt *etypes.Receipt, legacyFloorWei *big.Int, version semver.Version) *big.Int {
	if version.GTE(EffectiveGasPriceVersion) && receipt != nil && receipt.EffectiveGasPrice != nil {
		return new(big.Int).Set(receipt.EffectiveGasPrice)
	}
	txGasPrice := tx.GasPrice()
	if txGasPrice == nil {
		txGasPrice = big.NewInt(0)
	}
	return ObservedGasPrice(txGasPrice, legacyFloorWei, version)
}

// MakeObservedEVMGas converts a gas price and gas used into the observed gas coin. A
// zero amount (zero-price transaction, or zero gas used) is rounded up to one unit:
// an observation with empty gas fails Tx.Valid and MsgObservedTxIn.ValidateBasic,
// which drops every item sent in the same message (code 6 is treated as delivered).
// Rounding up also errs on the side of solvency.
func MakeObservedEVMGas(chain common.Chain, gasPrice *big.Int, gasUsed uint64) common.Gas {
	if gasPrice == nil {
		gasPrice = big.NewInt(0)
	}
	gas := common.MakeEVMGas(chain, gasPrice, gasUsed)
	for i := range gas {
		if gas[i].Amount.IsZero() {
			gas[i].Amount = cosmos.OneUint()
		}
	}
	return gas
}

// GasOraclePrices returns copies of the positive prices in prices. Nil entries (receipts
// without effectiveGasPrice) and zero prices (system or sponsored transactions) say
// nothing about the market rate and would drag the median down.
func GasOraclePrices(prices []*big.Int) []*big.Int {
	out := make([]*big.Int, 0, len(prices))
	for _, p := range prices {
		if p == nil || p.Sign() <= 0 {
			continue
		}
		out = append(out, new(big.Int).Set(p))
	}
	return out
}

// MedianGasPrice returns a copy of the median of prices (upper median for an even
// count), or nil for an empty slice. The input slice is sorted in place but its
// elements are never modified.
func MedianGasPrice(prices []*big.Int) *big.Int {
	if len(prices) == 0 {
		return nil
	}
	sort.Slice(prices, func(i, j int) bool { return prices[i].Cmp(prices[j]) < 0 })
	return new(big.Int).Set(prices[len(prices)/2])
}
