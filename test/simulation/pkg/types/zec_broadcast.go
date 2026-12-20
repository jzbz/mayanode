package types

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ZECBroadcastRPC exposes the canonical native decoder as well as broadcast and
// lookup. MAYA emits v5 transactions: a Bitcoin double-SHA256 is not their txid.
type ZECBroadcastRPC interface {
	GetRawTxID([]byte) (string, error)
	BroadcastRawTx([]byte) (string, error)
	GetRawTransaction(string) (string, error)
}

// BroadcastZECTransaction retries the same signed bytes. After an ambiguous
// result, only exact raw-transaction lookup proves that these bytes were accepted.
// The caller must retain the payload on error; an RPC failure cannot prove it is
// safe to sign a replacement transfer.
func BroadcastZECTransaction(rpc ZECBroadcastRPC, payload []byte) (string, error) {
	return broadcastZECTransaction(rpc, payload, 4, time.Sleep)
}

func broadcastZECTransaction(rpc ZECBroadcastRPC, payload []byte, attempts int, sleep func(time.Duration)) (string, error) {
	txid, err := rpc.GetRawTxID(payload)
	if err != nil {
		return "", fmt.Errorf("decode signed ZEC transaction: %w", err)
	}
	decodedID, err := hex.DecodeString(txid)
	if err != nil || len(decodedID) != 32 {
		return "", fmt.Errorf("invalid decoded ZEC transaction id %q", txid)
	}
	txid = strings.ToLower(txid)
	expectedRaw := hex.EncodeToString(payload)
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		returnedID, broadcastErr := rpc.BroadcastRawTx(payload)
		if broadcastErr == nil && strings.EqualFold(returnedID, txid) {
			return txid, nil
		}
		if broadcastErr == nil {
			broadcastErr = fmt.Errorf("unexpected ZEC broadcast txid: got %q, expected %s", returnedID, txid)
		}
		lastErr = broadcastErr
		raw, lookupErr := rpc.GetRawTransaction(txid)
		if lookupErr == nil && strings.EqualFold(raw, expectedRaw) {
			return txid, nil
		}
		if attempt+1 == attempts || !retryableZECBroadcast(broadcastErr) {
			break
		}
		sleep(2 * time.Second)
	}
	return "", fmt.Errorf("ZEC broadcast not confirmed; retain signed payload: %w", lastErr)
}

func retryableZECBroadcast(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, fragment := range []string{
		"verification cancelled", "timeout waiting for verification result",
		"already queued for download", "channel closed", "channel is closed",
		"connection reset", "connection refused", "broken pipe", "timeout", "timed out",
		"eof", "temporarily unavailable", "service unavailable",
		"already in block chain", "already exists in mempool", "transaction was committed to the best chain",
	} {
		if strings.Contains(message, fragment) {
			return true
		}
	}
	return false
}
