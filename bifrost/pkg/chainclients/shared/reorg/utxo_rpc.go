package reorg

import (
	"strings"

	"github.com/btcsuite/btcd/btcjson"
)

var (
	// Shared phrase list across UTXO-like chains (BTC/ZEC) to detect definitive
	// "tx does not exist" responses.
	utxoTxNotFoundPhrases = []string{
		"no such mempool or blockchain transaction",
		"no information available about transaction",
		"transaction not found",
		"invalid or non-wallet transaction id",
	}

	// These phrases indicate ambiguous responses where tx absence is not
	// definitive (e.g. node indexing limitation).
	utxoTxNotFoundExcludedPhrases = []string{
		"use -txindex",
	}

	// Shared phrase list across UTXO-like chains for definitive "not in mempool"
	// responses.
	utxoTxNotInMempoolPhrases = []string{
		"not in mempool",
		"no such mempool",
	}
)

// IsUTXOTxNotFoundErr returns true only when err is a definitive tx-not-found
// RPC response on UTXO-like chains.
func IsUTXOTxNotFoundErr(err error) bool {
	rpcErr, ok := err.(*btcjson.RPCError)
	if !ok || rpcErr == nil {
		return false
	}
	if rpcErr.Code != btcjson.ErrRPCNoTxInfo && rpcErr.Code != btcjson.ErrRPCInvalidAddressOrKey {
		return false
	}
	msg := strings.ToLower(rpcErr.Message)
	if containsAny(msg, utxoTxNotFoundExcludedPhrases) {
		return false
	}
	return containsAny(msg, utxoTxNotFoundPhrases)
}

// IsUTXOTxNotInMempoolErr returns true when the RPC error definitively states
// tx is not in the mempool.
func IsUTXOTxNotInMempoolErr(rpcErr *btcjson.RPCError) bool {
	if rpcErr == nil {
		return false
	}
	if rpcErr.Code != btcjson.ErrRPCNoTxInfo && rpcErr.Code != btcjson.ErrRPCInvalidAddressOrKey {
		return false
	}
	return containsAny(strings.ToLower(rpcErr.Message), utxoTxNotInMempoolPhrases)
}

func containsAny(msg string, phrases []string) bool {
	for _, phrase := range phrases {
		if strings.Contains(msg, phrase) {
			return true
		}
	}
	return false
}
