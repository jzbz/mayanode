package actors

import (
	"errors"
	"fmt"
	"time"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// ZECTEXSwapRefundActor
////////////////////////////////////////////////////////////////////////////////////////

type ZECRefundActor struct {
	ZECShieldedSwapActor

	refundKind ZECAddressKindExtended
}

func NewZECRefundActor(to common.Asset, refundKind ZECAddressKindExtended) *Actor {
	a := &ZECRefundActor{
		ZECShieldedSwapActor: ZECShieldedSwapActor{
			ZECShieldedSendActor: ZECShieldedSendActor{
				ZECBaseActor: ZECBaseActor{
					Actor: Actor{
						Name:    fmt.Sprintf("Swap (Sapling) ZEC.ZEC => %s -> refund to %s", to, refundKind),
						Ops:     []Op{},
						Timeout: 6 * time.Minute,
					},
				},
				// ZIP 2006 (NU6.3): Orchard can no longer be funded from
				// transparent, so refund scenarios swap from Sapling instead.
				zecAddressKind: zec.Sapling,
				useLegacyMemo:  false,
			},
			to: to,
		},
		refundKind: refundKind,
	}

	a.memoBuilder = a.buildRefundMemo

	// verify parameters
	a.Ops = append(a.Ops, a.checkParams)

	// lock an account with from balance
	a.Ops = append(a.Ops, a.acquireUser)

	// move funds to shielded first
	// then we will swap from shielded to destination
	a.Ops = append(a.Ops, a.prepareShielded)

	// generate swap quote
	a.Ops = append(a.Ops, a.getQuote)

	// send swap inbound
	a.Ops = append(a.Ops, a.swap)

	// verify the swap was refunded
	a.Ops = append(a.Ops, a.verifyRefundOutbound)

	return &a.Actor
}

func (a *ZECRefundActor) checkParams(config *OpConfig) OpResult {
	// check parent params
	opres := a.ZECShieldedSwapActor.checkParams(config)
	if !opres.Continue {
		return opres
	}

	return OpResult{
		Continue: true,
	}
}

func (a *ZECRefundActor) buildRefundMemo() (string, error) {
	// Add TEX or UA or Shielded as refud address and unprocessable limit to triggers refund
	refundAddress, err := a.getExAddress(a.refundKind)
	if err != nil {
		return "", fmt.Errorf("failed to get L1 address: %w", err)
	}
	memo := fmt.Sprintf("=:%s:%s/%s:999999999999999999999", a.to, a.toAddress, refundAddress)
	a.Log().Debug().Msgf("memo: %s", memo)
	// source is ZEC shielded, no need to check max memo len for source address
	toMaxMemoLen := a.to.Chain.MaxMemoLength(a.toAddress)
	if len(memo) > toMaxMemoLen {
		return memo, newMemoExceedsMaxChainMemoSizeError(toMaxMemoLen, memo)
	}
	return memo, nil
}

func (a *ZECRefundActor) verifyRefundOutbound(config *OpConfig) OpResult {
	// get swap stages
	stages, err := mayanode.GetTxStages(a.txID)
	if err != nil {
		a.Log().Warn().Err(err).Msg("failed to get tx stages")
		return OpResult{
			Continue: false,
		}
	}

	// wait for outbound to be marked complete
	if stages.OutboundSigned == nil || !stages.OutboundSigned.Completed {
		return OpResult{
			Continue: false,
		}
	}

	status, err := mayanode.GetTxStatus(a.txID)
	if err != nil {
		a.Log().Warn().Err(err).Msg("failed to get tx status")
		return OpResult{
			Continue: false,
		}
	}

	plannedRefund := false
	for _, planned := range status.GetPlannedOutTxs() {
		if planned.GetRefund() {
			plannedRefund = true
			break
		}
	}
	if !plannedRefund {
		return OpResult{Continue: false}
	}

	outTxs := status.GetOutTxs()
	if len(outTxs) == 0 {
		return OpResult{Continue: false}
	}

	refundIdx := -1
	for i, out := range outTxs {
		chainStr := out.GetChain()
		chain, chainErr := common.NewChain(chainStr)
		if chainErr != nil {
			continue
		}
		if !chain.Equals(common.ZECChain) {
			continue
		}
		refundIdx = i
		break
	}

	if refundIdx == -1 {
		return OpResult{Continue: false}
	}
	refundTx := outTxs[refundIdx]

	refundToStr := refundTx.GetToAddress()
	if refundToStr == "" {
		return OpResult{Continue: false}
	}
	refundToAddr, addrParseErr := common.NewAddress(refundToStr, common.LatestVersion)
	if addrParseErr != nil {
		a.Log().Warn().Err(addrParseErr).Str("refund_to", refundToStr).Msg("fail to parse refund address")
		return OpResult{Continue: false}
	}

	expectedRefundAddr, addrErr := a.getExAddress(a.refundKind)
	if addrErr != nil {
		a.account.Release()
		return OpResult{Finish: true, Error: fmt.Errorf("failed to get refund address for %s: %w", a.refundKind, addrErr)}
	}

	expectedNormalized := expectedRefundAddr.NormalizeZcashAddressForOutbound(common.LatestVersion)
	refundNormalized := refundToAddr.NormalizeZcashAddressForOutbound(common.LatestVersion)

	var errs []error
	if expectedRefundAddr == common.NoAddress {
		errs = append(errs, errors.New("account missing expected refund address"))
	} else if !refundToAddr.Equals(expectedRefundAddr) && !refundNormalized.Equals(expectedNormalized) {
		errs = append(errs, fmt.Errorf("refund sent to %s instead of refund address %s", refundToAddr, expectedRefundAddr))
	}

	refundAmount := cosmos.ZeroUint()
	for _, coin := range refundTx.GetCoins() {
		asset, assetErr := common.NewAsset(coin.GetAsset())
		if assetErr != nil {
			continue
		}
		if asset.Equals(common.ZECAsset) {
			refundAmount = cosmos.NewUintFromString(coin.GetAmount())
			break
		}
	}
	if refundAmount.IsZero() {
		errs = append(errs, fmt.Errorf("refund tx missing ZEC amount"))
	} else {
		refundGas := cosmos.ZeroUint()
		for _, gasCoin := range refundTx.GetGas() {
			asset, assetErr := common.NewAsset(gasCoin.GetAsset())
			if assetErr != nil {
				continue
			}
			if asset.Equals(common.ZECAsset) {
				refundGas = refundGas.Add(cosmos.NewUintFromString(gasCoin.GetAmount()))
			}
		}

		shortfall := cosmos.ZeroUint()
		if a.swapAmount.GT(refundAmount) {
			shortfall = a.swapAmount.Sub(refundAmount)
		}
		if shortfall.GT(refundGas) {
			errs = append(errs, fmt.Errorf(
				"refund shortfall %s exceeds ZEC gas allowance %s (swap %s, refund %s)",
				shortfall.String(),
				refundGas.String(),
				a.swapAmount.String(),
				refundAmount.String(),
			))
		}
	}

	if len(errs) == 0 {
		a.Log().Info().
			Str("refund_tx", refundTx.GetId()).
			Stringer("refund_amount", refundAmount).
			Stringer("swap_amount", a.swapAmount).
			Msg("refund confirmed")
	}

	a.account.Release()

	return OpResult{
		Finish: true,
		Error:  errors.Join(errs...),
	}
}

////////////////////////
// helpers
////////////////////////

func (a *ZECRefundActor) getExAddress(kind ZECAddressKindExtended) (common.Address, error) {
	keys := a.account.GetZECKeys()
	switch kind {
	case UAOrchardSapling:
		components := zec.UnifiedAddressComponents{
			Orchard: &keys.ZecAccount.Orchard,
			Sapling: &keys.ZecAccount.Sapling,
		}
		ua, err := zec.BuildUnifiedAddressFromComponents(components, zec.NetworkRegtest)
		return common.Address(ua), err
	case UASaplingOnly:
		components := zec.UnifiedAddressComponents{
			Sapling: &keys.ZecAccount.Sapling,
		}
		ua, err := zec.BuildUnifiedAddressFromComponents(components, zec.NetworkRegtest)
		return common.Address(ua), err
	default:
		return a.account.GetZECAddress(kind.ZecKind())
	}
}
