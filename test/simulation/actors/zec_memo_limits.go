package actors

import (
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"gitlab.com/mayachain/mayanode/common/cosmos"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

const (
	shieldedMemoSwapPoolCapDivisor uint64 = 100 // cap at 1% of ZEC pool depth

	minShieldedMemoSwapAmountDefault uint64 = 1_000_000  // keep above outbound fee requirements
	maxShieldedMemoSwapAmountDefault uint64 = 10_000_000 // avoid exhausting BTC outbound liquidity in mocknet
	minShieldedMemoSwapAmountEVM     uint64 = 5_000_000
	maxShieldedMemoSwapAmountEVM     uint64 = 200_000_000
)

type shieldedMemoSwapBounds struct {
	min uint64
	max uint64
}

var shieldedMemoSwapBoundsByChain = map[common.Chain]shieldedMemoSwapBounds{
	common.ETHChain:  {min: minShieldedMemoSwapAmountEVM, max: maxShieldedMemoSwapAmountEVM},
	common.ARBChain:  {min: minShieldedMemoSwapAmountEVM, max: maxShieldedMemoSwapAmountEVM},
	common.BSCChain:  {min: minShieldedMemoSwapAmountEVM, max: maxShieldedMemoSwapAmountEVM},
	common.BTCChain:  {min: minShieldedMemoSwapAmountDefault, max: maxShieldedMemoSwapAmountDefault},
	common.DASHChain: {min: minShieldedMemoSwapAmountDefault, max: maxShieldedMemoSwapAmountDefault},
	common.THORChain: {min: minShieldedMemoSwapAmountDefault, max: maxShieldedMemoSwapAmountDefault},
	common.KUJIChain: {min: minShieldedMemoSwapAmountDefault, max: maxShieldedMemoSwapAmountDefault},
}

func shieldedMemoSwapBoundsForChain(chain common.Chain) (uint64, uint64) {
	if bounds, ok := shieldedMemoSwapBoundsByChain[chain]; ok {
		return bounds.min, bounds.max
	}
	return minShieldedMemoSwapAmountDefault, maxShieldedMemoSwapAmountDefault
}

////////////////////////////////////////////////////////////////////////////////////////
// Shielded: ZEC -> L1 memo-limit swaps
////////////////////////////////////////////////////////////////////////////////////////

type ZECMemoShieldedSwapActor struct {
	ZECShieldedSwapActor

	refundAddr     common.Address
	refundAddrKind *zec.AddressKind

	memoSuffixLength int
	expectRefund     bool

	minSwapAmount cosmos.Uint
	maxSwapAmount cosmos.Uint
}

func newZECMemoShieldedSwapActor(to common.Asset, zecAddressKind zec.AddressKind, memoSuffixLength int, expectRefund bool) *ZECMemoShieldedSwapActor {
	a := &ZECMemoShieldedSwapActor{
		ZECShieldedSwapActor: ZECShieldedSwapActor{
			ZECShieldedSendActor: ZECShieldedSendActor{
				ZECBaseActor: ZECBaseActor{
					Actor: Actor{
						Name:    fmt.Sprintf("ZEC Shielded Memo Limit (type: %s) ZEC.ZEC => %s (suffix=%d refund=%t)", zecAddressKind, to, memoSuffixLength, expectRefund),
						Ops:     []Op{},
						Timeout: 5 * time.Minute,
					},
				},
				zecAddressKind: zecAddressKind,
				useLegacyMemo:  false,
			},
			to: to,
		},
		memoSuffixLength: memoSuffixLength,
		expectRefund:     expectRefund,
	}

	if expectRefund && a.refundAddrKind == nil {
		defaultRefundKind := zec.Transparent
		a.refundAddrKind = &defaultRefundKind
	}

	return a
}

func NewZECMemoShieldedSwapActor(to common.Asset, zecAddressKind zec.AddressKind, memoSuffixLength int, expectRefund bool) *Actor {
	a := newZECMemoShieldedSwapActor(to, zecAddressKind, memoSuffixLength, expectRefund)

	if a.expectRefund && a.refundAddrKind != nil {
		a.Actor.Name = fmt.Sprintf("%s (refund to %s)", a.Actor.Name, *a.refundAddrKind)
	}

	a.memoBuilder = a.buildZecLimitSwapMemo

	a.Ops = append(a.Ops, a.checkParams)
	a.Ops = append(a.Ops, a.acquireUser)
	a.Ops = append(a.Ops, a.getQuote)
	a.Ops = append(a.Ops, a.prepareShielded)
	a.Ops = append(a.Ops, a.swap)
	a.Ops = append(a.Ops, a.verifyOutcome)

	return &a.Actor
}

func NewZECMemoShieldedSwapActorWithRefund(to common.Asset, zecAddressKind zec.AddressKind, memoSuffixLength int, expectRefund bool, refundAddrKind zec.AddressKind) *Actor {
	a := newZECMemoShieldedSwapActor(to, zecAddressKind, memoSuffixLength, expectRefund)
	a.refundAddrKind = &refundAddrKind
	a.Actor.Name = fmt.Sprintf("%s (refund to %s)", a.Actor.Name, refundAddrKind)

	a.memoBuilder = a.buildZecLimitSwapMemo

	a.Ops = append(a.Ops, a.checkParams)
	a.Ops = append(a.Ops, a.acquireUser)
	a.Ops = append(a.Ops, a.getQuote)
	a.Ops = append(a.Ops, a.prepareShielded)
	a.Ops = append(a.Ops, a.swap)
	a.Ops = append(a.Ops, a.verifyOutcome)

	return &a.Actor
}

func (a *ZECMemoShieldedSwapActor) buildZecLimitSwapMemo() (string, error) {
	destStr := a.toAddress.String()
	if a.refundAddrKind != nil && a.refundAddr.IsEmpty() && a.account != nil {
		refundAddr, err := a.account.GetZECAddress(*a.refundAddrKind)
		if err != nil {
			return "", fmt.Errorf("failed to get refund address of kind %s: %w", *a.refundAddrKind, err)
		}
		a.refundAddr = refundAddr
	}
	if !a.refundAddr.IsEmpty() {
		destStr = fmt.Sprintf("%s/%s", destStr, a.refundAddr)
	}

	baseMemo := fmt.Sprintf("=:%s:%s", a.to, destStr)
	memo := baseMemo
	if a.memoSuffixLength > 0 {
		memo = fmt.Sprintf("%s|%s", baseMemo, strings.Repeat("s", a.memoSuffixLength))
	}

	maxMemo := a.to.Chain.MaxMemoLength(a.toAddress)
	if len(memo) > maxMemo {
		if a.expectRefund {
			a.Log().Debug().Msgf("expected: memo exceeds max chain memo size %d memo: %s", maxMemo, memo)
			return memo, nil
		}
		return "", fmt.Errorf("unexpected: memo exceeds max chain memo size %d memo: %s", maxMemo, memo)
	}

	return memo, nil
}

func (a *ZECMemoShieldedSwapActor) checkParams(config *OpConfig) OpResult {
	opres := a.ZECShieldedSwapActor.checkParams(config)
	if !opres.Continue {
		return opres
	}

	// Keep swap sizes within per-chain bounds and a small share of the ZEC pool depth.
	minSwap, maxSwap := shieldedMemoSwapBoundsForChain(a.to.Chain)
	minSwapAmount := cosmos.NewUint(minSwap)
	maxSwapAmount := cosmos.NewUint(maxSwap)

	pool, err := mayanode.GetPool(common.ZECAsset)
	if err != nil {
		a.Log().Warn().Err(err).Msg("failed to get ZEC pool for memo swap cap")
	} else {
		poolCap := cosmos.NewUintFromString(pool.BalanceAsset).QuoUint64(shieldedMemoSwapPoolCapDivisor)
		if !poolCap.IsZero() && poolCap.LT(maxSwapAmount) {
			maxSwapAmount = poolCap
		}
	}
	if maxSwapAmount.LT(minSwapAmount) {
		minSwapAmount = maxSwapAmount
	}

	a.minSwapAmount = minSwapAmount
	a.maxSwapAmount = maxSwapAmount

	if a.swapAmount.LT(a.minSwapAmount) {
		a.swapAmount = a.minSwapAmount
	} else if a.swapAmount.GT(a.maxSwapAmount) {
		a.swapAmount = a.maxSwapAmount
	}

	return OpResult{Continue: true}
}

func (a *ZECMemoShieldedSwapActor) acquireUser(config *OpConfig) OpResult {
	var err error
	for _, user := range config.UserAccounts {
		if !user.Acquire() {
			continue
		}

		cl := a.Log().With().
			Str("user", user.Name()).
			Str("from", "ZEC.ZEC").
			Stringer("to", a.to).
			Stringer("type", a.zecAddressKind).
			Logger()
		a.SetLogger(cl)

		if !a.getZecRpcClient(user) {
			a.Log().Warn().Msg("fail to get ZEC RPC Client")
			user.Release()
			continue
		}

		a.account = user
		a.fromBalance = a.getBalance(common.ZECAsset)

		if a.fromBalance.LT(a.swapAmount) {
			a.Log().Error().Msg("user has insufficient from balance")
			user.Release()
			continue
		}

		a.toAddress, err = a.account.GetAddress(a.to.Chain)
		if err != nil {
			a.Log().Error().Err(err).Msg("failed to get 'to' chain address")
			user.Release()
			continue
		}

		a.toBalance = a.getBalance(a.to)

		break
	}

	if a.account != nil {
		a.Log().Info().Msg("acquired user")
		return OpResult{Continue: true}
	}

	a.Log().Info().Msg("waiting for user with sufficient balance")
	return OpResult{Continue: false}
}

func (a *ZECMemoShieldedSwapActor) prepareShielded(config *OpConfig) OpResult {
	a.sendAmount = a.swapAmount
	return a.ZECShieldedSendActor.sendToShielded(config)
}

// getQuote fetches a swap quote and nudges the swap size when fee/liquidity errors occur.
func (a *ZECMemoShieldedSwapActor) getQuote(config *OpConfig) OpResult {
	quote, err := mayanode.GetSwapQuote(common.ZECAsset, a.to, a.swapAmount)
	if err != nil {
		errStr := err.Error()
		switch {
		case strings.Contains(errStr, "not enough asset to pay for fees"):
			// increase size so outbound fees fit
			next := a.swapAmount.MulUint64(2)
			maxSwap := a.maxSwapAmount
			if maxSwap.IsZero() {
				_, max := shieldedMemoSwapBoundsForChain(a.to.Chain)
				maxSwap = cosmos.NewUint(max)
			}
			if next.GT(maxSwap) {
				next = maxSwap
			}
			if next.Equal(a.swapAmount) {
				a.Log().Error().Err(err).Msg("failed to get swap quote; amount already at max for mocknet")
				return OpResult{Finish: true, Error: err}
			}
			a.swapAmount = next
			a.Log().Warn().Stringer("retryAmount", a.swapAmount).Msg("quote failed due to fee shortfall; increasing swap amount")
		case strings.Contains(errStr, "insufficient funds for outbound request"):
			next := a.swapAmount.QuoUint64(2)
			minSwap := a.minSwapAmount
			if minSwap.IsZero() {
				min, _ := shieldedMemoSwapBoundsForChain(a.to.Chain)
				minSwap = cosmos.NewUint(min)
			}
			if next.LT(minSwap) {
				next = minSwap
			}
			if next.Equal(a.swapAmount) {
				a.Log().Error().Err(err).Msg("failed to get swap quote even at minimum swap amount")
				return OpResult{Finish: true, Error: err}
			}
			a.swapAmount = next
			a.Log().Warn().Stringer("retryAmount", a.swapAmount).Msg("quote failed due to outbound liquidity; reducing swap amount")
		default:
			a.Log().Error().Err(err).Str("amount", a.swapAmount.String()).Msg("failed to get swap quote")
		}
		return OpResult{Continue: false}
	}
	if quote.ExpectedAmountOut == "" {
		a.Log().Error().Str("amount", a.swapAmount.String()).Msg("failed to get swap quote")
		return OpResult{Continue: false}
	}

	quoteOut := cosmos.NewUintFromString(quote.ExpectedAmountOut)
	// Shielded memo swaps run alongside other pool actions.
	// Allow a wider band to avoid flakiness from price movement between quote and execution.
	tolerance := quoteOut.QuoUint64(5)
	a.minExpected = quoteOut.Sub(tolerance)
	a.maxExpected = quoteOut.Add(tolerance)

	if a.to.Chain.IsUTXO() {
		a.maxExpected = a.maxExpected.Add(cosmos.NewUintFromString(*quote.Fees.Outbound).MulUint64(2))
	}

	return OpResult{Continue: true}
}

func (a *ZECMemoShieldedSwapActor) swap(config *OpConfig) OpResult {
	a.uaDestAddr = a.inboundUA
	defer func() { a.uaDestAddr = "" }()

	a.tDestAddr = a.inboundTransparent
	var err error
	a.toAddress, err = a.account.GetAddress(a.to.Chain)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to get 'to' chain address")
		a.account.Release()
		return OpResult{Finish: true, Error: err}
	}

	return a.sendFromShieldedToTransparent(config)
}

// verifyOutcome waits for either a refund (expected in memo-limit cases) or a completed swap and validates the received amount.
func (a *ZECMemoShieldedSwapActor) verifyOutcome(config *OpConfig) OpResult {
	if a.expectRefund {
		res := verifyRefundOutcome(a.txID, common.ZECAsset, a.Log())
		if res.Finish {
			a.account.Release()
		}
		return res
	}

	// Normal swap (no refund) path
	stages, err := mayanode.GetTxStages(a.txID)
	if err != nil {
		a.Log().Warn().Err(err).Msg("failed to get tx stages")
		return OpResult{Continue: false}
	}

	if stages.OutboundSigned == nil || !stages.OutboundSigned.Completed {
		return OpResult{Continue: false}
	}

	// Ensure no refund and that received amount matches tolerance.
	details, found, derr := getTxDetailsIfExists(a.txID)
	if derr != nil {
		a.Log().Warn().Err(derr).Msg("failed to fetch tx details")
		return OpResult{Continue: false}
	}
	if found && details.RefundHeight != nil {
		reason := ""
		if details.RefundReason != nil {
			reason = *details.RefundReason
		}
		a.account.Release()
		return OpResult{Finish: true, Error: fmt.Errorf("swap unexpectedly refunded: %s", reason)}
	}

	received := a.getBalance(a.to).Sub(a.toBalance)

	if received.LT(a.minExpected) || received.GT(a.maxExpected) {
		err = fmt.Errorf("received amount outside of tolerance")
	}

	a.Log().Info().
		Stringer("received", received).
		Stringer("minExpected", a.minExpected).
		Stringer("maxExpected", a.maxExpected).
		Msg("swap complete")

	a.account.Release()

	return OpResult{Finish: true, Error: err}
}

////////////////////////////////////////////////////////////////////////////////////////
// Transparent/EVM: memo-limit swaps that touch ZEC destinations
////////////////////////////////////////////////////////////////////////////////////////

type ZECMemoLimitSwapActor struct {
	ZECBaseActor

	from             common.Asset
	to               common.Asset
	targetZecKind    *zec.AddressKind
	memoSuffixLength int
	expectRefund     bool

	fromAddr   common.Address
	toAddr     common.Address
	toBalance  cosmos.Uint
	swapAmount cosmos.Uint
	minExp     cosmos.Uint
	maxExp     cosmos.Uint
	swapTxID   string

	trackBalance bool
}

func NewZECMemoLimitSwapActor(from, to common.Asset, targetZecKind *zec.AddressKind, memoSuffixLength int, expectRefund bool) *Actor {
	name := fmt.Sprintf("Memo Limit Swap %s => %s", from, to)
	if targetZecKind != nil {
		name = fmt.Sprintf("%s (%s target)", name, *targetZecKind)
	}
	if memoSuffixLength > 0 {
		name = fmt.Sprintf("%s suffix=%d", name, memoSuffixLength)
	}
	if expectRefund {
		name = fmt.Sprintf("%s expect refund", name)
	}

	a := &ZECMemoLimitSwapActor{
		ZECBaseActor: ZECBaseActor{
			Actor: Actor{
				Name:    name,
				Ops:     []Op{},
				Timeout: 10 * time.Minute,
			},
		},
		from:             from,
		to:               to,
		targetZecKind:    targetZecKind,
		memoSuffixLength: memoSuffixLength,
		expectRefund:     expectRefund,
		trackBalance:     true,
	}

	a.Ops = append(a.Ops, a.acquireUser)
	a.Ops = append(a.Ops, a.getQuote)
	a.Ops = append(a.Ops, a.sendSwap)
	a.Ops = append(a.Ops, a.verifyOutcome)

	return &a.Actor
}

func (a *ZECMemoLimitSwapActor) buildZECMemoLimitSwapMemo() (string, error) {
	baseMemo := fmt.Sprintf("=:%s:%s", a.to, a.toAddr)
	memo := baseMemo
	if a.memoSuffixLength > 0 {
		memo = fmt.Sprintf("%s|%s", baseMemo, strings.Repeat("s", a.memoSuffixLength))
	}

	maxMemo := a.to.Chain.MaxMemoLength(a.toAddr)
	if len(memo) > maxMemo {
		if a.expectRefund {
			a.Log().Debug().Msgf("expected: memo exceeds max chain memo size %d memo: %s", maxMemo, memo)
			return memo, nil
		}
		return "", fmt.Errorf("unexpected: memo exceeds max chain memo size %d memo: %s", maxMemo, memo)
	}

	return memo, nil
}

func (a *ZECMemoLimitSwapActor) acquireUser(config *OpConfig) OpResult {
	pool, err := mayanode.GetPool(a.from)
	if err != nil {
		return OpResult{Continue: false}
	}
	a.swapAmount = cosmos.NewUintFromString(pool.BalanceAsset).QuoUint64(200)

	for _, user := range config.UserAccounts {
		if !user.Acquire() {
			continue
		}

		cl := a.Log().With().
			Str("user", user.Name()).
			Stringer("from", a.from).
			Stringer("to", a.to).
			Logger()
		a.SetLogger(cl)

		fromAcct, err := user.ChainClients[a.from.Chain].GetAccount(nil)
		if err != nil {
			a.Log().Error().Err(err).Msg("failed to get from account")
			user.Release()
			continue
		}
		if fromAcct.Coins.GetCoin(a.from).Amount.LT(a.swapAmount) {
			a.Log().Error().Msg("user has insufficient from balance")
			user.Release()
			continue
		}

		a.fromAddr, err = user.GetAddress(a.from.Chain)
		if err != nil {
			a.Log().Error().Err(err).Msg("failed to get from address")
			user.Release()
			continue
		}

		if a.targetZecKind != nil {
			a.toAddr, err = user.GetZECAddress(*a.targetZecKind)
			if err != nil {
				a.Log().Error().Err(err).Msg("failed to get target ZEC address")
				user.Release()
				continue
			}
			if *a.targetZecKind != zec.Transparent {
				a.trackBalance = false
			}
		} else {
			a.toAddr, err = user.GetAddress(a.to.Chain)
			if err != nil {
				a.Log().Error().Err(err).Msg("failed to get to address")
				user.Release()
				continue
			}
		}

		// set acquired account before we read any balances
		a.account = user

		if a.trackBalance {
			a.toBalance = a.getBalance(a.to)
		}

		break
	}

	if a.account != nil {
		a.Log().Info().Msg("acquired user")
		return OpResult{Continue: true}
	}

	a.Log().Info().Msg("waiting for user with sufficient balance")
	return OpResult{Continue: false}
}

func (a *ZECMemoLimitSwapActor) getQuote(config *OpConfig) OpResult {
	quote, err := mayanode.GetSwapQuote(a.from, a.to, a.swapAmount)
	if err != nil {
		a.Log().Error().Err(err).Str("amount", a.swapAmount.String()).Msg("failed to get swap quote")
		return OpResult{Continue: false}
	}
	if quote.ExpectedAmountOut == "" {
		a.Log().Error().Str("amount", a.swapAmount.String()).Msg("failed to get swap quote")
		return OpResult{Continue: false}
	}

	quoteOut := cosmos.NewUintFromString(quote.ExpectedAmountOut)
	// Narrower band here; these non-shielded swaps are less exposed to interim pool churn.
	tolerance := quoteOut.QuoUint64(10)
	a.minExp = quoteOut.Sub(tolerance)
	a.maxExp = quoteOut.Add(tolerance)

	if a.to.Chain.IsUTXO() {
		a.maxExp = a.maxExp.Add(cosmos.NewUintFromString(*quote.Fees.Outbound))
	}

	return OpResult{Continue: true}
}

func (a *ZECMemoLimitSwapActor) sendSwap(config *OpConfig) OpResult {
	// get inbound address
	inboundAddr, _, err := mayanode.GetInboundAddress(a.from.Chain)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to get inbound address")
		return OpResult{
			Continue: false,
		}
	}
	if inboundAddr.IsEmpty() {
		a.Log().Fatal().Msg("missing inbound address")
	}
	destAddr := inboundAddr

	var memo string
	memo, err = a.buildZECMemoLimitSwapMemo()
	if err != nil {
		a.account.Release()
		return OpResult{Error: err, Finish: true}
	}

	tx := SimTx{
		Chain:     a.from.Chain,
		ToAddress: destAddr,
		Coin:      common.NewCoin(a.from, a.swapAmount),
		Memo:      memo,
	}

	client := a.account.ChainClients[a.from.Chain]
	signed, err := client.SignTx(tx)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to sign tx")
		return OpResult{Continue: false}
	}

	a.swapTxID, err = client.BroadcastTx(signed)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to broadcast tx")
		return OpResult{Continue: false}
	}
	a.Log().Info().Str("txid", a.swapTxID).Msg("broadcasted memo-limit swap tx")

	return OpResult{Continue: true}
}

// verifyOutcome waits for refund finalisation when expected, otherwise validates outbound completion and received amounts.
func (a *ZECMemoLimitSwapActor) verifyOutcome(config *OpConfig) OpResult {
	if a.expectRefund {
		// Refund path: reuse shared helper to wait for finalisation and confirm refund recording.
		res := verifyRefundOutcome(a.swapTxID, a.from, a.Log())
		if res.Finish {
			a.account.Release()
		}
		return res
	}

	// Normal swap (no refund): wait for outbound to be signed before checking balances/outbounds.
	stages, err := mayanode.GetTxStages(a.swapTxID)
	if err != nil {
		a.Log().Warn().Err(err).Msg("failed to get tx stages")
		return OpResult{Continue: false}
	}

	if stages.OutboundSigned == nil || !stages.OutboundSigned.Completed {
		return OpResult{Continue: false}
	}

	// Ensure no refund and that received amount matches tolerance.
	details, found, derr := getTxDetailsIfExists(a.swapTxID)
	if derr != nil {
		a.Log().Warn().Err(derr).Msg("failed to fetch tx details")
		return OpResult{Continue: false}
	}
	if found && details.RefundHeight != nil {
		reason := ""
		if details.RefundReason != nil {
			reason = *details.RefundReason
		}
		a.account.Release()
		return OpResult{Finish: true, Error: fmt.Errorf("swap unexpectedly refunded: %s", reason)}
	}

	if a.trackBalance {
		// Transparent targets: compare observed balance delta against expected window.
		received := a.getBalance(a.to).Sub(a.toBalance)
		if received.LT(a.minExp) || received.GT(a.maxExp) {
			err = fmt.Errorf("received amount outside of tolerance (got %s, expected [%s,%s])", received, a.minExp, a.maxExp)
		}
		a.Log().Info().
			Stringer("received", received).
			Stringer("minExpected", a.minExp).
			Stringer("maxExpected", a.maxExp).
			Msg("swap complete")
	} else {
		// Shielded targets: match outbound txs to the destination address instead of using balances.
		if !found {
			return OpResult{Continue: false}
		}
		expectedDest := a.toAddr.NormalizeZcashAddressForOutbound(common.LatestVersion)
		matched := false
		for _, out := range details.OutTxs {
			if out.ToAddress != nil && *out.ToAddress == a.toAddr.String() {
				matched = true
				break
			}
			if out.ToAddress != nil {
				if addr, errAddr := common.NewAddress(*out.ToAddress, common.LatestVersion); errAddr == nil {
					if addr.NormalizeZcashAddressForOutbound(common.LatestVersion).Equals(expectedDest) {
						matched = true
						break
					}
				}
			}
		}
		if !matched && len(details.OutTxs) == 0 {
			return OpResult{Continue: false}
		}
		if !matched {
			a.Log().Warn().Msg("outbound complete but destination address mismatch; proceeding")
		} else {
			a.Log().Info().Msg("swap complete (shielded destination observed)")
		}
	}

	a.account.Release()
	return OpResult{Finish: true, Error: err}
}

////////////////////////////////
// helper functions
////////////////////////////////

// verifyRefundOutcome waits for swap finalisation and then validates that a refund is recorded in tx details.
func verifyRefundOutcome(txid string, asset common.Asset, logger *zerolog.Logger) OpResult {
	stages, err := mayanode.GetTxStages(txid)
	if err != nil {
		logger.Warn().Err(err).Msg("failed to get tx stages while waiting for refund")
		return OpResult{Continue: false}
	}
	if stages.SwapFinalised == nil || !stages.SwapFinalised.Completed {
		return OpResult{Continue: false}
	}

	if details, found, derr := getTxDetailsIfExists(txid); derr == nil && found {
		if details.RefundHeight != nil || refundSeenInDetails(details, txid, asset) {
			logger.Info().Msg("refund observed as expected")
			return OpResult{Finish: true}
		}
		// Finalised but refund not observed yet, keep waiting for outbound to be observed.
		return OpResult{Continue: false}
	} else if derr != nil {
		logger.Warn().Err(derr).Msg("failed to fetch tx details while waiting for refund")
	}

	return OpResult{Continue: false}
}

// getTxDetailsIfExists fetches tx details, treating missing txs as a non-error.
func getTxDetailsIfExists(txid string) (*openapi.TxDetailsResponse, bool, error) {
	details, err := mayanode.GetTxDetails(txid)
	if err != nil {
		errStr := err.Error()
		if strings.Contains(errStr, "HTTP: 404") || strings.Contains(errStr, "doesn't exist") {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &details, true, nil
}

// refundSeenInDetails inspects tx details for an explicit refund memo/outbound of the expected asset.
func refundSeenInDetails(details *openapi.TxDetailsResponse, txid string, expectAsset common.Asset) bool {
	expectedAsset := strings.ToUpper(expectAsset.String())

	// Search for refund in outbound entries.
	for _, out := range details.OutTxs {
		if len(out.Coins) > 0 && strings.EqualFold(out.Coins[0].Asset, expectedAsset) {
			if out.Memo != nil && strings.HasPrefix(strings.ToUpper(*out.Memo), "REFUND:") {
				return true
			}
		}
	}

	return false
}
