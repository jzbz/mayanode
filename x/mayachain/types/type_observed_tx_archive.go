package types

import (
	"strings"

	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common"
)

// matchActionItemV1 is to check the given outboundTx against the list of actions, return true if the outboundTx matched any of the actions
func (m *ObservedTxVoter) matchActionItemV1(outboundTx common.Tx) bool {
	for _, toi := range m.Actions {
		// note: Coins.Contains will match amount as well
		matchCoin := outboundTx.Coins.Contains(toi.Coin)
		if !matchCoin && toi.Coin.Asset.Equals(toi.Chain.GetGasAsset()) {
			asset := toi.Chain.GetGasAsset()
			intendToSpend := toi.Coin.Amount.Add(toi.MaxGas.ToCoins().GetCoin(asset).Amount)
			actualSpend := outboundTx.Coins.GetCoin(asset).Amount.Add(outboundTx.Gas.ToCoins().GetCoin(asset).Amount)
			if intendToSpend.Equal(actualSpend) {
				matchCoin = true
			}

		}
		if strings.EqualFold(toi.Memo, outboundTx.Memo) &&
			toi.ToAddress.Equals(outboundTx.ToAddress) &&
			toi.Chain.Equals(outboundTx.Chain) &&
			matchCoin {
			return true
		}
	}
	return false
}

// matchActionItemV135 is matchActionItemV133 with BTC destinations compared by
// output script rather than by address string (see common.SameOutboundDestination).
func (m *ObservedTxVoter) matchActionItemV135(outboundTx common.Tx, version semver.Version, multipliers OutboundMaxGasMultipliers) bool {
	for _, toi := range m.Actions {
		// note: Coins.Contains will match amount as well
		matchCoin := outboundTx.Coins.Contains(toi.Coin)
		if !matchCoin && toi.Coin.Asset.Equals(toi.Chain.GetGasAsset()) {
			asset := toi.Chain.GetGasAsset()
			intendToSpend := toi.Coin.Amount.Add(toi.MaxGas.ToCoins().GetCoin(asset).Amount)
			actualSpend := outboundTx.Coins.GetCoin(asset).Amount.Add(outboundTx.Gas.ToCoins().GetCoin(asset).Amount)
			if intendToSpend.Equal(actualSpend) {
				matchCoin = true
			}
		}
		// Least Authority Issue B: reject matches whose observed gas exceeds
		// the scheduled MaxGas for any gas coin, so non-gas-asset outbound
		// signers cannot silently drain excess gas from the vault. Only
		// applied to non-gas-asset outbounds — same-asset gas cases (e.g.
		// BTC gas on a BTC outbound) are reconciled by the gas-asset branch
		// above and slashed there when appropriate, without punishing an
		// honest signer whose real-network fee reflects the current gas rate.
		//
		// The ceiling is the scheduled MaxGas scaled by the headroom bifrost is
		// configured to spend on this outbound kind. Comparing against the raw
		// MaxGas would slash honest signers, because bifrost signs non-gas-asset
		// outbounds with a gas limit deliberately above it.
		if matchCoin && !toi.Coin.Asset.Equals(toi.Chain.GetGasAsset()) &&
			!outboundTx.Gas.WithinMaxGas(toi.MaxGas, multipliers.For(toi)) {
			matchCoin = false
		}
		toiAddress := toi.ToAddress
		if toi.Chain.Equals(common.ZECChain) {
			toiAddress = toiAddress.NormalizeZcashAddressForOutbound(version)
		}
		if strings.EqualFold(toi.Memo, outboundTx.Memo) &&
			(common.SameOutboundDestination(toi.Chain, toiAddress, outboundTx.ToAddress) ||
				zecTransparentOutboundTo(toi, outboundTx.ToAddress, version)) &&
			toi.Chain.Equals(outboundTx.Chain) &&
			matchCoin {
			return true
		}
	}
	return false
}
