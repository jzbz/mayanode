package evm

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
)

// EthRPC is a struct that interacts with an ETH RPC compatible blockchain
type EthRPC struct {
	client  *ethclient.Client
	timeout time.Duration
	logger  zerolog.Logger
}

// NewEthRPC wraps an already dialed client (see DialEthClient), so the RPC wrapper and
// the caller share one connection and one authentication setup.
func NewEthRPC(client *ethclient.Client, timeout time.Duration, chain string) (*EthRPC, error) {
	if client == nil {
		return nil, errors.New("eth client is nil")
	}
	return &EthRPC{
		client:  client,
		timeout: timeout,
		logger:  log.Logger.With().Str("module", "eth_rpc").Str("chain", chain).Logger(),
	}, nil
}

func (e *EthRPC) getContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), e.timeout)
}

func (e *EthRPC) EstimateGas(from string, tx *etypes.Transaction) (uint64, error) {
	ctx, cancel := e.getContext()
	defer cancel()
	return e.client.EstimateGas(ctx, ethereum.CallMsg{
		From:     ecommon.HexToAddress(from),
		To:       tx.To(),
		GasPrice: tx.GasPrice(),
		// Gas:      tx.Gas(),
		Value: tx.Value(),
		Data:  tx.Data(),
	})
}

func (e *EthRPC) GetReceipt(hash string) (*etypes.Receipt, error) {
	ctx, cancel := e.getContext()
	defer cancel()
	return e.client.TransactionReceipt(ctx, ecommon.HexToHash(hash))
}

func (e *EthRPC) GetHeader(height int64) (*etypes.Header, error) {
	ctx, cancel := e.getContext()
	defer cancel()
	return e.client.HeaderByNumber(ctx, big.NewInt(height))
}

func (e *EthRPC) GetBlockHeight() (int64, error) {
	ctx, cancel := e.getContext()
	defer cancel()
	height, err := e.client.BlockNumber(ctx)
	if err != nil {
		e.logger.Info().Err(err).Msg("failed to get block height")
		return -1, fmt.Errorf("fail to get block height: %w", err)
	}
	return int64(height), nil
}

// GetFinalizedHeight returns the number of the block the node reports under the
// "finalized" block tag.
func (e *EthRPC) GetFinalizedHeight() (int64, error) {
	ctx, cancel := e.getContext()
	defer cancel()
	header, err := e.client.HeaderByNumber(ctx, big.NewInt(int64(rpc.FinalizedBlockNumber)))
	if err != nil {
		return -1, fmt.Errorf("fail to get finalized header: %w", err)
	}
	if header == nil || header.Number == nil {
		return -1, fmt.Errorf("finalized header is empty")
	}
	return header.Number.Int64(), nil
}

func (e *EthRPC) GetBlock(height int64) (*etypes.Block, error) {
	ctx, cancel := e.getContext()
	defer cancel()
	return e.client.BlockByNumber(ctx, big.NewInt(height))
}

func (e *EthRPC) GetRPCBlock(height int64) (*etypes.Block, error) {
	block, err := e.GetBlock(height)
	if err == ethereum.NotFound {
		return nil, btypes.ErrUnavailableBlock
	}
	if err != nil {
		return nil, fmt.Errorf("fail to fetch block: %w", err)
	}
	return block, nil
}

// GetNonce gets nonce
func (e *EthRPC) GetNonce(addr string) (uint64, error) {
	ctx, cancel := e.getContext()
	defer cancel()
	nonce, err := e.client.PendingNonceAt(ctx, ecommon.HexToAddress(addr))
	if err != nil {
		return 0, fmt.Errorf("fail to get account nonce: %w", err)
	}
	return nonce, nil
}

// GetNonceFinalized gets the nonce excluding pending transactions.
func (e *EthRPC) GetNonceFinalized(addr string) (uint64, error) {
	ctx, cancel := e.getContext()
	defer cancel()
	nonce, err := e.client.NonceAt(ctx, ecommon.HexToAddress(addr), nil)
	if err != nil {
		return 0, fmt.Errorf("fail to get account nonce: %w", err)
	}
	return nonce, nil
}

// CheckTransaction returns true if a transaction is found and successful on chain.
// Prefer using CheckTransactionStatus in new code.
func (e *EthRPC) CheckTransaction(hash string) bool {
	return e.CheckTransactionStatus(hash) == reorg.TxStatusConfirmed
}

// CheckTransactionStatus returns whether a transaction is:
// - confirmed and successful,
// - definitely errata-worthy (explicitly missing or failed), or
// - unknown due to non-definitive RPC/node errors.
func (e *EthRPC) CheckTransactionStatus(hash string) reorg.TxCheckStatus {
	ctx, cancel := e.getContext()
	defer cancel()
	tx, pending, err := e.client.TransactionByHash(ctx, ecommon.HexToHash(hash))
	if err != nil {
		if reorg.IsEVMTxNotFoundErr(err) {
			e.logger.Info().Str("txid", hash).Err(err).Msg("tx not found")
			return reorg.TxStatusErrata
		}
		e.logger.Warn().Str("txid", hash).Err(err).Msg("failed to check tx status; skipping errata for now")
		return reorg.TxStatusUnknown
	}
	if tx == nil {
		e.logger.Warn().Str("txid", hash).Msg("tx lookup returned nil tx; skipping errata for now")
		return reorg.TxStatusUnknown
	}

	// pending transactions may fail, but we should only errata when there is certainty
	if pending {
		e.logger.Warn().Str("txid", hash).Msg("observed transaction is pending")
		return reorg.TxStatusUnknown
	}

	// ensure the tx was successful
	receipt, err := e.GetReceipt(hash)
	if err != nil {
		e.logger.Warn().Str("txid", hash).Err(err).Msg("tx receipt unavailable; skipping errata for now")
		return reorg.TxStatusUnknown
	}
	if receipt.Status == etypes.ReceiptStatusSuccessful {
		return reorg.TxStatusConfirmed
	}
	return reorg.TxStatusErrata
}
