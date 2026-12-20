package mayaclient

import (
	"context"
	"errors"
	"fmt"
	"time"

	sdkclient "github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	clienttx "github.com/cosmos/cosmos-sdk/client/tx"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	flag "github.com/spf13/pflag"

	stypes "github.com/cosmos/cosmos-sdk/types"

	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/common"
)

// ErrRejectedByMayachain reports a tx that MAYAChain rejected as invalid
// (code 6, unknown request). Nothing of the tx was accepted.
var ErrRejectedByMayachain = errors.New("tx rejected by mayachain")

// Broadcast broadcasts a transaction to MAYAChain.
func (b *mayachainBridge) Broadcast(msgs ...stypes.Msg) (common.TxID, error) {
	return b.BroadcastWithContext(context.Background(), msgs...)
}

// BroadcastObservations broadcasts observation messages to MAYAChain. Unlike
// Broadcast it returns ErrRejectedByMayachain when MAYAChain rejects the tx as
// invalid. An observation that was not accepted has to stay with the caller:
// an outbound that MAYAChain never learns of is rescheduled and paid again.
func (b *mayachainBridge) BroadcastObservations(msgs ...stypes.Msg) (common.TxID, error) {
	return b.broadcast(context.Background(), msgs...)
}

// BroadcastWithContext broadcasts a transaction while allowing callers to
// bound lock acquisition and the Tendermint RPC. Broadcast retains its existing
// unbounded behavior for callers that do not supply a lifecycle context.
func (b *mayachainBridge) BroadcastWithContext(broadcastCtx context.Context, msgs ...stypes.Msg) (common.TxID, error) {
	txHash, err := b.broadcast(broadcastCtx, msgs...)
	if errors.Is(err, ErrRejectedByMayachain) {
		// commit code 6 means `unknown request` , which means the tx can't be accepted by mayachain
		// if that's the case, let's just ignore it and move on
		return txHash, nil
	}
	return txHash, err
}

// broadcast signs and broadcasts a transaction. A tx that MAYAChain rejects as
// invalid is returned as ErrRejectedByMayachain, for the caller to decide
// whether that is an error.
func (b *mayachainBridge) broadcast(broadcastCtx context.Context, msgs ...stypes.Msg) (common.TxID, error) {
	if broadcastCtx == nil {
		broadcastCtx = context.Background()
	}
	if err := b.lockBroadcast(broadcastCtx); err != nil {
		return common.BlankTxID, err
	}
	defer b.broadcastLock.Unlock()

	noTxID := common.TxID("")

	start := time.Now()
	defer func() {
		b.m.GetHistograms(metrics.SendToMayachainDuration).Observe(time.Since(start).Seconds())
	}()

	blockHeight, err := b.GetBlockHeight()
	if err != nil {
		return noTxID, err
	}
	if err = broadcastCtx.Err(); err != nil {
		return noTxID, err
	}
	if blockHeight > b.blockHeight {
		var seqNum uint64
		b.accountNumber, seqNum, err = b.getAccountNumberAndSequenceNumber()
		if err != nil {
			return noTxID, fmt.Errorf("fail to get account number and sequence number from mayachain : %w", err)
		}
		b.blockHeight = blockHeight
		if seqNum > b.seqNumber {
			b.seqNumber = seqNum
		}
	}
	if err = broadcastCtx.Err(); err != nil {
		return noTxID, err
	}

	b.logger.Info().Uint64("account_number", b.accountNumber).Uint64("sequence_number", b.seqNumber).Msg("account info")

	flagSet := flag.NewFlagSet("mayachain", 0)

	clientCtx := b.GetContext()
	factory := clienttx.NewFactoryCLI(clientCtx, flagSet)
	factory = factory.WithAccountNumber(b.accountNumber)
	factory = factory.WithSequence(b.seqNumber)
	factory = factory.WithSignMode(signing.SignMode_SIGN_MODE_DIRECT)

	builder, err := clienttx.BuildUnsignedTx(factory, msgs...)
	if err != nil {
		return noTxID, err
	}
	builder.SetGasLimit(4000000000)
	err = clienttx.Sign(factory, clientCtx.GetFromName(), builder, true)
	if err != nil {
		return noTxID, err
	}

	txBytes, err := clientCtx.TxConfig.TxEncoder()(builder.GetTx())
	if err != nil {
		return noTxID, err
	}

	// broadcast to a Tendermint node
	commit, err := broadcastTxWithContext(broadcastCtx, clientCtx, txBytes)
	if err != nil {
		return noTxID, fmt.Errorf("fail to broadcast tx: %w", err)
	}

	b.m.GetCounter(metrics.TxToMayachainSigned).Inc()
	// b.logger.Debug().Str("body", string(body)).Msg("broadcast response from BASEChain")
	txHash, err := common.NewTxID(commit.TxHash)
	if err != nil {
		return common.BlankTxID, fmt.Errorf("fail to convert txhash: %w", err)
	}
	// Code will be the tendermint ABICode , it start at 1 , so if it is an error , code will not be zero
	if commit.Code > 0 {
		if commit.Code == 32 {
			// bad sequence number, fetch new one
			_, seqNum, _ := b.getAccountNumberAndSequenceNumber()
			if seqNum > 0 {
				b.seqNumber = seqNum
			}
		}
		// Logged at error level: Broadcast turns a code-6 rejection into nil, so
		// its caller sees a successful broadcast and this line is the only trace
		// that the transaction never entered a block. Keygen failure reports
		// were discarded this way for months without a single error surfacing.
		b.logger.Error().
			Int("bytes", len(txBytes)).
			Uint32("code", commit.Code).
			Str("rawLog", commit.RawLog).
			Stringer("txhash", txHash).
			Interface("messages", msgs).
			Msg("tx rejected by mayachain")
		// commit code 6 means `unknown request` , which means the tx can't be accepted by mayachain
		if commit.Code == 6 {
			return txHash, fmt.Errorf("%w: code %d, log: %s", ErrRejectedByMayachain, commit.Code, commit.RawLog)
		}
		return txHash, fmt.Errorf("fail to broadcast to BASEChain,code:%d, log:%s", commit.Code, commit.RawLog)
	}

	// Only a code-0 commit actually entered the mempool.
	b.seqNumber++
	b.m.GetCounter(metrics.TxToMayachain).Inc()
	b.logger.Info().Msgf("Received a TxHash of %v from the mayachain", commit.TxHash)

	return txHash, nil
}

// lockBroadcast preserves the single-writer account-sequence invariant while
// allowing shutdown or a caller deadline to interrupt lock acquisition.
// sync.RWMutex has no context-aware Lock method, so waiters poll TryLock; a nil
// return means the caller owns broadcastLock and is responsible for unlocking it.
func (b *mayachainBridge) lockBroadcast(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.broadcastLock.TryLock() {
		return nil
	}

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if b.broadcastLock.TryLock() {
				return nil
			}
		}
	}
}

// broadcastTxWithContext mirrors sdkclient.Context.BroadcastTx but propagates
// the caller's context to Tendermint. The SDK v0.45 broadcast helpers use
// context.Background internally, which would otherwise make an in-flight RPC
// outlive the dispatcher's deadline or shutdown signal.
func broadcastTxWithContext(ctx context.Context, clientCtx sdkclient.Context, txBytes []byte) (*stypes.TxResponse, error) {
	node, err := clientCtx.GetNode()
	if err != nil {
		return nil, err
	}

	switch clientCtx.BroadcastMode {
	case flags.BroadcastSync:
		res, err := node.BroadcastTxSync(ctx, txBytes)
		if errRes := sdkclient.CheckTendermintError(err, txBytes); errRes != nil {
			return errRes, nil
		}
		if err != nil {
			return nil, err
		}
		return stypes.NewResponseFormatBroadcastTx(res), nil
	case flags.BroadcastAsync:
		res, err := node.BroadcastTxAsync(ctx, txBytes)
		if errRes := sdkclient.CheckTendermintError(err, txBytes); errRes != nil {
			return errRes, nil
		}
		if err != nil {
			return nil, err
		}
		return stypes.NewResponseFormatBroadcastTx(res), nil
	case flags.BroadcastBlock:
		res, err := node.BroadcastTxCommit(ctx, txBytes)
		if err == nil {
			return stypes.NewResponseFormatBroadcastTxCommit(res), nil
		}
		if errRes := sdkclient.CheckTendermintError(err, txBytes); errRes != nil {
			return errRes, nil
		}
		return nil, err
	default:
		return nil, fmt.Errorf("unsupported return type %s; supported types: sync, async, block", clientCtx.BroadcastMode)
	}
}
