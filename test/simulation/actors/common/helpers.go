package common

import (
	"fmt"
	"math/big"
	"time"

	"github.com/rs/zerolog"

	ecommon "github.com/ethereum/go-ethereum/common"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/evm"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"

	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

// //////////////////////////////////////////////////////////////////////////////////////
// Send L1 from fromAccount to toAddr
// //////////////////////////////////////////////////////////////////////////////////////
func Send(log *zerolog.Logger, fromAccount *Account, toAddr common.Address, asset common.Asset, memo string, amount cosmos.Uint) (string, error) {
	// Check if the chain client exists in the map
	chain := asset.GetChain()
	client, ok := fromAccount.ChainClients[chain]
	if !ok {
		err := fmt.Errorf("fail to send funds: no chain client found for chain %s", chain)
		log.Error().Err(err).Msg("failed to send funds")
		return "", err
	}
	fromAddr, err := fromAccount.GetAddress(chain)
	if err != nil {
		err = fmt.Errorf("fail to get address from pubkey for chain %s: %w", chain, err)
		log.Error().Err(err).Msg("failed to derive sender address")
		return "", err
	}

	tx := SimTx{
		Chain:     chain,
		ToAddress: toAddr,
		Coin:      common.NewCoin(asset, amount),
		Memo:      memo,
	}

	// sign tx
	signed, err := client.SignTx(tx)
	if err != nil {
		err = fmt.Errorf("failed to sign from tx: %s → %s (%d) for chain %s: %w", fromAddr, tx.ToAddress, tx.Coin.Amount.Uint64(), chain, err)
		log.Error().Err(err).Msg("failed to sign simulated tx")
		return "", err
	}

	var txid string
	// broadcast normally
	txid, err = client.BroadcastTx(signed)
	if err != nil {
		log.Error().Err(err).Msg("failed to broadcast tx")
		return "", err
	}

	amountFloat := float64(amount.Uint64()) / float64(common.One)
	log.Info().
		Str("txid", txid).
		Str("from", fromAccount.Name()).
		Stringer("chain", chain).
		Stringer("to_address", toAddr).
		Stringer("from_address", fromAddr).
		Str("amount", fmt.Sprintf("%08f", amountFloat)).
		Msg("funds sent")

	return txid, nil
}

////////////////////////////////////////////////////////////////////////////////////////
// Deposit L1
////////////////////////////////////////////////////////////////////////////////////////

func DepositL1(log *zerolog.Logger, client LiteChainClient, asset common.Asset, memo string, amount cosmos.Uint) (string, error) {
	// get inbound address
	inboundAddr, _, err := mayanode.GetInboundAddress(asset.Chain)
	if err != nil {
		log.Error().Err(err).Msg("failed to get inbound address")
		return "", err
	}
	if inboundAddr.IsEmpty() {
		log.Error().Msg("inbound address missing transparent address")
		return "", fmt.Errorf("inbound address missing transparent address")
	}

	// create tx out
	destAddr := inboundAddr
	tx := SimTx{
		Chain:     asset.Chain,
		ToAddress: destAddr,
		Coin:      common.NewCoin(asset, amount),
		Memo:      memo,
	}

	// sign transaction
	signed, err := client.SignTx(tx)
	if err != nil {
		log.Error().Err(err).Msg("failed to sign tx")
		return "", err
	}

	// broadcast transaction
	txid, err := client.BroadcastTx(signed)
	if err != nil {
		log.Error().Err(err).Msg("failed to broadcast tx")
	}

	return txid, err
}

////////////////////////////////////////////////////////////////////////////////////////
// Deposit L1 Token
////////////////////////////////////////////////////////////////////////////////////////

func DepositL1Token(log *zerolog.Logger, client LiteChainClient, asset common.Asset, memo string, amount cosmos.Uint) (string, error) {
	// get router address
	inboundAddr, routerAddr, err := mayanode.GetInboundAddress(asset.Chain)
	if err != nil {
		log.Error().Err(err).Msg("failed to get inbound address")
		return "", err
	}
	if routerAddr == nil || routerAddr.IsEmpty() {
		log.Error().Msg("failed to get router address")
		return "", fmt.Errorf("failed to get router address")
	}
	if inboundAddr.IsEmpty() {
		log.Error().Msg("inbound address missing transparent address")
		return "", fmt.Errorf("inbound address missing transparent address")
	}
	destAddr := inboundAddr
	token := evm.Tokens(asset.Chain)[asset]

	// convert amount to token decimals
	factor := big.NewInt(1).Exp(big.NewInt(10), big.NewInt(int64(token.Decimals)), nil)
	tokenAmount := amount.Mul(cosmos.NewUintFromBigInt(factor))
	tokenAmount = tokenAmount.QuoUint64(common.One)

	// approve the router
	eRouterAddr := ecommon.HexToAddress(routerAddr.String())
	tx := SimContractTx{
		Chain:    asset.Chain,
		Contract: common.Address(token.Address),
		ABI:      evm.ERC20ABI(),
		Method:   "approve",
		Args:     []interface{}{eRouterAddr, tokenAmount.BigInt()},
	}

	eClient, ok := client.(*evm.Client)
	if !ok {
		log.Fatal().Msg("failed to get evm client")
	}

	// sign approve transaction
	signed, err := eClient.SignContractTx(tx)
	if err != nil {
		log.Error().Err(err).Msg("failed to sign tx")
		return "", err
	}

	// broadcast approve transaction
	txid, err := client.BroadcastTx(signed)
	if err != nil {
		log.Error().Err(err).Msg("failed to broadcast tx")
		return "", err
	}
	log.Info().Str("txid", txid).Msg("broadcasted router approve tx")

	// call depositWithExpiry
	expiry := time.Now().Add(time.Hour).Unix()
	eInboundAddr := ecommon.HexToAddress(destAddr.String())
	eTokenAddr := ecommon.HexToAddress(token.Address)
	tx = SimContractTx{
		Chain:    asset.Chain,
		Contract: *routerAddr,
		ABI:      evm.RouterABI(),
		Method:   "depositWithExpiry",
		Args: []interface{}{
			eInboundAddr,
			eTokenAddr,
			tokenAmount.BigInt(),
			memo,
			big.NewInt(expiry),
		},
	}

	// sign deposit transaction
	signed, err = eClient.SignContractTx(tx)
	if err != nil {
		log.Error().Err(err).Msg("failed to sign tx")
		return "", err
	}

	// broadcast deposit transaction
	txid, err = client.BroadcastTx(signed)
	if err != nil {
		log.Error().Err(err).Msg("failed to broadcast tx")
	}

	return txid, err
}

// //////////////////////////////////////////////////////////////////////////////////////
// Check received amount is within expected range
// //////////////////////////////////////////////////////////////////////////////////////
func CheckReceivedAmount(received, minExpected, maxExpected cosmos.Uint, logger *zerolog.Logger) error {
	var err error
	tolerance := maxExpected.Sub(minExpected).QuoUint64(2)
	expectedOut := minExpected.Add(maxExpected).QuoUint64(2)
	logger.Info().
		Stringer("received", received).
		Stringer("minExpected", minExpected).
		Stringer("maxExpected", maxExpected).
		Msg("swap complete")

	// fail if received amount is outside expected range
	if received.LT(minExpected) || received.GT(maxExpected) {
		expected := expectedOut
		tolerancePctStr := "n/a"
		diffPctStr := "n/a"

		if !expected.IsZero() {
			expectedDec := cosmos.NewDecFromBigInt(expected.BigInt())
			tolerancePct := cosmos.NewDecFromBigInt(tolerance.BigInt()).Quo(expectedDec).MulInt64(100).MustFloat64()
			var diffAbs cosmos.Uint
			diffIsNegative := false
			if received.GT(expected) {
				diffAbs = received.Sub(expected)
			} else {
				diffAbs = expected.Sub(received)
				diffIsNegative = true
			}
			diffPct := 0.0
			if !diffAbs.IsZero() {
				diffPct = cosmos.NewDecFromBigInt(diffAbs.BigInt()).Quo(expectedDec).MulInt64(100).MustFloat64()
			}
			if diffIsNegative {
				diffPct = -diffPct
			}
			tolerancePctStr = fmt.Sprintf("%.2f", tolerancePct)
			diffPctStr = fmt.Sprintf("%.2f", diffPct)
		}

		err = fmt.Errorf("received amount outside of tolerance: expected within [%s, %s] (±%s%% around %s) but received %s (%s%% deviation)",
			minExpected.String(),
			maxExpected.String(),
			tolerancePctStr,
			expected.String(),
			received.String(),
			diffPctStr,
		)
	}
	return err
}
