package actors

import (
	"fmt"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"gitlab.com/mayachain/mayanode/common"
	. "gitlab.com/mayachain/mayanode/test/simulation/actors/common"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// SwapActor
////////////////////////////////////////////////////////////////////////////////////////

type SwapActor struct {
	Actor

	account *Account

	// starting balances
	from        common.Asset
	fromAddress common.Address
	to          common.Asset
	toAddress   common.Address
	toBalance   sdk.Uint

	swapAmount  sdk.Uint
	minExpected sdk.Uint
	maxExpected sdk.Uint
	expectedOut sdk.Uint
	tolerance   sdk.Uint
	swapTxID    string

	memoBuilder func() (string, error)
}

func NewSwapActor(from, to common.Asset) *Actor {
	// ADA needs extra time for ~20s block times + 7-8 confirmation blocks
	timeout := 3 * time.Minute
	if from.Chain == common.ADAChain || to.Chain == common.ADAChain ||
		from.Chain == common.SOLChain || to.Chain == common.SOLChain {
		timeout = 5 * time.Minute
	}
	// TRON is observed from solidified blocks (about a minute behind the tip)
	if from.Chain == common.TRONChain || to.Chain == common.TRONChain {
		timeout = 6 * time.Minute
	}

	a := &SwapActor{
		Actor: Actor{
			Name:    fmt.Sprintf("Swap %s => %s", from, to),
			Ops:     []Op{},
			Timeout: timeout,
		},
		from: from,
		to:   to,
	}

	a.memoBuilder = a.buildDefaultMemo

	// lock an account with from balance
	a.Ops = append(a.Ops, a.acquireUser)

	// generate swap quote
	a.Ops = append(a.Ops, a.getQuote)

	// send swap inbound
	a.Ops = append(a.Ops, a.sendSwap)

	// verify the swap within expected range
	a.Ops = append(a.Ops, a.verifyOutbound)

	return &a.Actor
}

func (a *SwapActor) buildDefaultMemo() (string, error) {
	memo := fmt.Sprintf("=:%s:%s", a.to, a.toAddress)
	a.Log().Debug().Msgf("memo: %s", memo)
	fromMaxMemoLen := a.from.Chain.MaxMemoLength(a.toAddress)
	if len(memo) > fromMaxMemoLen {
		return memo, newMemoExceedsMaxChainMemoSizeError(fromMaxMemoLen, memo)
	}
	toMaxMemoLen := a.to.Chain.MaxMemoLength(a.toAddress)
	if len(memo) > toMaxMemoLen {
		return memo, newMemoExceedsMaxChainMemoSizeError(toMaxMemoLen, memo)
	}

	return memo, nil
}

////////////////////////////////////////////////////////////////////////////////////////
// Ops
////////////////////////////////////////////////////////////////////////////////////////

func (a *SwapActor) acquireUser(config *OpConfig) OpResult {
	// swap 0.5% of from pool depth
	pool, err := mayanode.GetPool(a.from)
	if err != nil {
		return OpResult{
			Continue: false,
		}
	}
	a.swapAmount = sdk.NewUintFromString(pool.BalanceAsset).QuoUint64(200)

	for _, user := range config.UserAccounts {
		// skip users already being used
		if !user.Acquire() {
			continue
		}

		cl := a.Log().With().
			Str("user", user.Name()).
			Stringer("from", a.from).
			Stringer("to", a.to).
			Logger()
		a.SetLogger(cl)

		// skip users that don't have from asset balance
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

		// get l1 address to store in state context
		a.fromAddress, err = user.GetAddress(a.from.Chain)
		if err != nil {
			a.Log().Fatal().Err(err).Msg("failed to get L1 address")
		}
		a.toAddress, err = user.GetAddress(a.to.Chain)
		if err != nil {
			a.Log().Fatal().Err(err).Msg("failed to get L1 address")
		}

		// get to asset balance for tracking
		toAcct, err := user.ChainClients[a.to.Chain].GetAccount(nil)
		if err != nil {
			a.Log().Warn().Err(err).Msg("failed to get to account")
		} else {
			a.toBalance = toAcct.Coins.GetCoin(a.to).Amount
		}

		// set acquired account and amounts in state context
		a.account = user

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

func (a *SwapActor) getQuote(config *OpConfig) OpResult {
	quote, err := mayanode.GetSwapQuote(a.from, a.to, a.swapAmount)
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

	// store expected range to fail if received amount is outside tolerance.
	// ExpectedAmountOut already has outbound fee deducted
	quoteOut := sdk.NewUintFromString(quote.ExpectedAmountOut)
	tolerance := quoteOut.QuoUint64(10) // 10% base tolerance

	// add extra tolerance for outbound fee fluctuations
	// the outbound fee can fluctuate up to 3x, so we add 2x the fee to tolerance.
	// We will verify the expectedOut against the actual L1 balance received (not the scheduled outbound)
	if quote.Fees.Outbound != nil {
		outboundFee := sdk.NewUintFromString(*quote.Fees.Outbound)
		tolerance = tolerance.Add(outboundFee.MulUint64(2))
	}

	a.expectedOut = quoteOut
	a.tolerance = tolerance
	a.minExpected = common.SafeSub(quoteOut, tolerance)
	a.maxExpected = quoteOut.Add(tolerance)

	// // utxo chains may give excess gas to user
	// if a.to.Chain.IsUTXO() {
	// 	a.maxExpected = a.maxExpected.Add(sdk.NewUintFromString(*quote.Fees.Outbound))
	// }

	return OpResult{
		Continue: true,
	}
}

func (a *SwapActor) sendSwap(config *OpConfig) OpResult {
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

	// Skip simulation if the final memo would be too large
	var memo string
	memo, err = a.memoBuilder()
	if err != nil {
		a.account.Release()
		return OpResult{
			Error:  err,
			Finish: true,
		}
	}

	// create tx out
	tx := SimTx{
		Chain:     a.from.Chain,
		ToAddress: destAddr,
		Coin:      common.NewCoin(a.from, a.swapAmount),
		Memo:      memo,
	}

	client := a.account.ChainClients[a.from.Chain]

	// sign transaction
	signed, err := client.SignTx(tx)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to sign tx")
		return OpResult{
			Continue: false,
		}
	}

	// broadcast transaction
	txid, err := client.BroadcastTx(signed)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to broadcast tx")
		return OpResult{
			Continue: false,
		}
	}
	a.swapTxID = txid

	a.Log().Info().Str("txid", txid).Msg("broadcasted swap tx")
	return OpResult{
		Continue: true,
	}
}

func (a *SwapActor) verifyOutbound(config *OpConfig) OpResult {
	// get swap stages
	stages, err := mayanode.GetTxStages(a.swapTxID)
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

	// retrieve L1 balance
	toAcct, err := a.account.ChainClients[a.to.Chain].GetAccount(nil)
	if err != nil {
		a.Log().Warn().Err(err).Msg("failed to get to account")
		return OpResult{
			Continue: false,
		}
	}

	// check received amount
	received := toAcct.Coins.GetCoin(a.to).Amount.Sub(a.toBalance)
	err = CheckReceivedAmount(received, a.minExpected, a.maxExpected, a.Log())

	// release user
	a.account.Release()

	return OpResult{
		Finish: true,
		Error:  err,
	}
}
