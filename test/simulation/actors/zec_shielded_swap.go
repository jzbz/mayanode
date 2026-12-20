package actors

import (
	"errors"
	"fmt"
	"time"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"
	. "gitlab.com/mayachain/mayanode/test/simulation/actors/common"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// ZECShieldedSwapActor
////////////////////////////////////////////////////////////////////////////////////////

type ZECShieldedSwapActor struct {
	ZECShieldedSendActor

	// ZECShieldedSendActor fields:
	//
	// maxFee          uint64          - set in parent.checkParams
	// zecAddressKind  zec.AddressKind - set in NewZECShieldedSwapActor
	// tDestAddr       common.Address  - set in sendSwapFromShielded
	// fromBalance cosmos.Uint            - set in acquireUser
	// sendAmount      cosmos.Uint        - used in prepareShielded
	// txID            string          - used ad-hoc

	to                 common.Asset
	toAddress          common.Address
	toBalance          cosmos.Uint
	inboundUA          string // this can't be common.Address because it may be UA without transparent part which we don't support in common.Address
	inboundTransparent common.Address

	swapAmount  cosmos.Uint
	minExpected cosmos.Uint
	maxExpected cosmos.Uint
}

func NewZECShieldedSwapActor(to common.Asset, zecAddressKind zec.AddressKind, useLegacyMemo bool) *Actor {
	a := &ZECShieldedSwapActor{
		ZECShieldedSendActor: ZECShieldedSendActor{
			ZECBaseActor: ZECBaseActor{
				Actor: Actor{
					Name:    fmt.Sprintf("ZEC Shielded Swap (type: %s) ZEC.ZEC => %s", zecAddressKind, to),
					Ops:     []Op{},
					Timeout: 6 * time.Minute,
				},
			},
			zecAddressKind: zecAddressKind,
			useLegacyMemo:  useLegacyMemo,
		},
		to: to,
	}

	a.memoBuilder = a.buildDefaultSwapMemo

	// verify parameters
	a.Ops = append(a.Ops, a.checkParams)

	// lock an account with from balance
	a.Ops = append(a.Ops, a.acquireUser)

	// move funds to shielded first
	// then we will swap from shielded to destination
	a.Ops = append(a.Ops, a.prepareShielded)

	// generate swap quote
	a.Ops = append(a.Ops, a.getQuote)

	// swap from shielded
	a.Ops = append(a.Ops, a.swap)

	// verify the swap within expected range
	a.Ops = append(a.Ops, a.verifyOutbound)

	return &a.Actor
}

func (a *ZECShieldedSwapActor) buildDefaultSwapMemo() (string, error) {
	memo := fmt.Sprintf("=:%s:%s", a.to, a.toAddress)
	a.Log().Debug().Msgf("memo: %s", memo)
	// source is ZEC shielded, no need to check max memo len for source address
	toMaxMemoLen := a.to.Chain.MaxMemoLength(a.toAddress)
	if len(memo) > toMaxMemoLen {
		return memo, newMemoExceedsMaxChainMemoSizeError(toMaxMemoLen, memo)
	}

	return memo, nil
}

////////////////////////////////////////////////////////////////////////////////////////
// Ops
////////////////////////////////////////////////////////////////////////////////////////

func (a *ZECShieldedSwapActor) checkParams(config *OpConfig) OpResult {
	// check parent params
	opres := a.ZECShieldedSendActor.checkParams(config)
	if !opres.Continue {
		return opres
	}

	// get inbound address
	inboundAddr, err := mayanode.GetFullInboundAddress(common.ZECChain)
	if err != nil {
		a.Log().Error().Err(err).Msg("fail to get inbound address")
		return OpResult{Continue: false}
	}
	if inboundAddr.Address == nil {
		a.Log().Error().Msg("inbound address missing transparent address")
		return OpResult{Continue: false}
	}
	if !a.useLegacyMemo {
		if inboundAddr.ShieldedMemoConfig == nil || inboundAddr.ShieldedMemoConfig.UnifiedAddress == nil || inboundAddr.ShieldedMemoConfig.Uivk == nil || !inboundAddr.ShieldedMemoConfig.Enabled {
			a.Log().Error().Msg("inbound shielded memo config mismatch")
			return OpResult{Continue: false}
		}
		// verify UA doesn't have transparent address
		if zec.IsOrHasValidTransparentAddress(*inboundAddr.ShieldedMemoConfig.UnifiedAddress, zec.NetworkRegtest, common.LatestVersion) {
			a.Log().Error().Msg("inbound UA must not have a transparent component")
			return OpResult{Continue: false}
		}
		// verify UIVK & UA consistency
		var match bool
		match, err = zec.UivkMatchesUnifiedAddress(*inboundAddr.ShieldedMemoConfig.Uivk, *inboundAddr.ShieldedMemoConfig.UnifiedAddress, zec.NetworkRegtest)
		if err != nil {
			a.Log().Error().Err(err).Msgf("fail to verify UIVK & UA consistency: %s", err.Error())
			return OpResult{Continue: false}
		}
		if !match {
			a.Log().Error().Msg("mismatch in UIVK & UA")
			return OpResult{Continue: false}
		}
	}
	a.inboundTransparent, err = common.NewAddress(*inboundAddr.Address, common.LatestVersion)
	if err != nil {
		a.Log().Error().Err(err).Msgf("fail to create inbound address from %s", a.inboundTransparent)
		return OpResult{Continue: false}
	}

	ZECShieldedMemoEnabledMimir := int64(0)
	if !a.useLegacyMemo {
		a.inboundUA = *inboundAddr.ShieldedMemoConfig.UnifiedAddress
		if err = zec.ValidateAddress(a.inboundUA, zec.RegtestNetParams.Net, common.LatestVersion); err != nil {
			a.Log().Error().Err(err).Msgf("fail to validate inbound UA %s", a.inboundUA)
			return OpResult{Continue: false}
		}
		ZECShieldedMemoEnabledMimir = 1
	}
	shieldedMemoEnabled, err := config.AdminAccount.Mayachain.GetMimir("ZECShieldedMemoEnabled")
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to get ZECShieldedMemoEnabled mimir")
		return OpResult{Continue: false}
	}
	if shieldedMemoEnabled < 0 {
		// set ZECShieldedMemoEnabled mimir
		var accNode cosmos.AccAddress
		accNode, err = config.AdminAccount.GetMayaAddress()
		if err != nil {
			a.Log().Error().Err(err).Msg("failed to get maya address of admin account")
			return OpResult{Continue: false}
		}
		mimirMsg := types.NewMsgMimir(constants.ZECShieldedMemoEnabled.String(), ZECShieldedMemoEnabledMimir, accNode)
		var txid common.TxID
		txid, err = config.AdminAccount.Mayachain.Broadcast(mimirMsg)
		if err != nil {
			a.Log().Error().Err(err).Msg("failed to broadcast tx")
			return OpResult{Continue: false}
		}
		a.Log().Info().Stringer("txid", txid).Msg("broadcasted admin mimir tx to enable trade assets")
	}

	// target must be other than ZEC
	if a.to.Equals(common.ZECAsset) {
		return OpResult{
			Error:    errors.New("target must be other than ZEC"),
			Continue: false,
		}
	}

	poolZEC, err := mayanode.GetPool(common.ZECAsset)
	if err != nil {
		return OpResult{
			Error:    fmt.Errorf("fail to get asset from pool asset: %w", err),
			Continue: false,
		}
	}
	a.swapAmount = cosmos.NewUintFromString(poolZEC.BalanceAsset).QuoUint64(200) // swap 0.5% of `from` pool depth

	return OpResult{
		Continue: true,
	}
}

func (a *ZECShieldedSwapActor) acquireUser(config *OpConfig) OpResult {
	for _, user := range config.UserAccounts {
		// skip users already being used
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

		// set acquired account and amounts in state context
		a.account = user

		a.fromBalance = a.getBalance(common.ZECAsset)

		// skip users that don't have from asset balance
		if a.fromBalance.LT(a.swapAmount) {
			a.Log().Error().Msg("user has insufficient from balance")
			user.Release()
			a.account = nil
			continue
		}

		// save 'to' asset original balance for tracking
		a.toBalance = a.getBalance(a.to)

		break
	}

	// continue if we acquired a user
	if a.account != nil {
		a.Log().Info().Msg("acquired user")
		return OpResult{
			Continue: true,
		}
	}

	// remain pending if no user is available
	a.Log().Info().Msg("waiting for user with sufficient balance")
	return OpResult{
		Continue: false,
	}
}

func (a *ZECShieldedSwapActor) getQuote(config *OpConfig) OpResult {
	quote, err := mayanode.GetSwapQuote(common.ZECAsset, a.to, a.swapAmount)
	if err != nil {
		a.Log().Error().Err(err).Str("amount", a.swapAmount.String()).Msg("failed to get swap quote")
		return OpResult{
			Continue: false,
		}
	}
	if quote.ExpectedAmountOut == "" {
		a.Log().Error().Str("amount", a.swapAmount.String()).Msg("failed to get swap quote")
		return OpResult{
			Continue: false,
		}
	}

	// store expected range to fail if received amount is outside +/-15% tolerance
	quoteOut := cosmos.NewUintFromString(quote.ExpectedAmountOut)
	tolerance := quoteOut.MulUint64(15).QuoUint64(100)
	a.minExpected = quoteOut.Sub(tolerance)
	a.maxExpected = quoteOut.Add(tolerance)

	// utxo chains may give excess gas to user
	if a.to.Chain.IsUTXO() {
		a.maxExpected = a.maxExpected.Add(cosmos.NewUintFromString(*quote.Fees.Outbound).MulUint64(2))
	}

	return OpResult{
		Continue: true,
	}
}

func (a *ZECShieldedSwapActor) prepareShielded(config *OpConfig) OpResult {
	a.sendAmount = a.swapAmount
	// sendToShielded adds a.maxFee * 3 to the ampount, to cover swap fees
	return a.ZECShieldedSendActor.sendToShielded(config)
}

func (a *ZECShieldedSwapActor) swap(config *OpConfig) OpResult {
	// if a.uaDestAddr is set, we are using shielded memo swap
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

	// Skip simulation if the final memo would be too long
	_, err = a.memoBuilder()
	if err != nil {
		a.account.Release()
		if isMemoExceedsMaxChainMemoSizeError(err) {
			return OpResult{Finish: true}
		}
		return OpResult{Error: err, Finish: true}
	}

	// send with swap memo from shielded to transparent inbound
	return a.sendFromShieldedToTransparent(config)
}

func (a *ZECShieldedSwapActor) verifyOutbound(config *OpConfig) OpResult {
	var err error
	received := a.getBalance(a.to).Sub(a.toBalance)
	// No L1 outbound for base chain
	if a.to.Chain.IsBASEChain() {
		// check received amount
		if received.LT(a.minExpected) || received.GT(a.maxExpected) {
			a.Log().Info().
				Stringer("received", received).
				Stringer("minExpected", a.minExpected).
				Stringer("maxExpected", a.maxExpected).
				Msg("Waiting for cacao outbound to arrive.")
			// wait for cacao to arrive
			return OpResult{
				Continue: false,
			}
		}
	} else {
		// get swap stages
		var stages openapi.TxStagesResponse
		stages, err = mayanode.GetTxStages(a.txID)
		if err != nil {
			a.Log().Warn().Err(err).Msg("failed to get tx stages")
			return OpResult{
				Continue: false,
			}
		}

		// wait for outbound to be marked complete
		if stages.OutboundSigned == nil || !stages.OutboundSigned.Completed {
			// a.Log().Info().Msg("Waiting for outbound to complete.")
			return OpResult{
				Continue: false,
			}
		}

		// check received amount
		err = CheckReceivedAmount(received, a.minExpected, a.maxExpected, a.Log())
	}

	a.Log().Info().
		Stringer("received", received).
		Stringer("minExpected", a.minExpected).
		Stringer("maxExpected", a.maxExpected).
		Msg("swap complete")

	// release user
	a.account.Release()

	return OpResult{
		Finish: true,
		Error:  err,
	}
}
