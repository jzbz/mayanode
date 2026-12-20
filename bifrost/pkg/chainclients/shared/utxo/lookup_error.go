package utxo

import (
	"fmt"
	"strings"

	"github.com/btcsuite/btcd/btcjson"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
)

// LookupError classifies a failed lookup of a funding tx while the txs of a
// block are read, as the BCH client's lookupError and the ZEC client's
// wrapPrevoutRPCError do. rpcErr is the JSON-RPC error the node answered, nil
// when err is not one (a timeout or a transport error).
//
// An explicit answer that does not change on a retry (the tx does not exist,
// the node has no tx index, an invalid parameter) only skips the tx. Anything
// else can recover and is wrapped in ErrRetryableBlockScan, so the block is
// retried and a slow or restarting node does not make the scanner skip a
// deposit: a timeout, a transport error, warmup, an internal error, and a -5
// that does not say the tx is missing, which the node also answers while its
// tx index is catching up.
func LookupError(action string, err error, rpcErr *btcjson.RPCError) error {
	if rpcErr != nil && rpcErr.Code != btcjson.ErrRPCInWarmup && rpcErr.Code != btcjson.ErrRPCInternal.Code &&
		(rpcErr.Code != btcjson.ErrRPCInvalidAddressOrKey || isDefinitiveTxLookupAnswer(rpcErr)) {
		return fmt.Errorf("%s: %w", action, err)
	}
	return fmt.Errorf("%w: %s: %w", btypes.ErrRetryableBlockScan, action, err)
}

// isDefinitiveTxLookupAnswer reports whether a -5 getrawtransaction answer
// stays the same on a retry: the tx is in neither the mempool nor the chain,
// or the node has no tx index.
func isDefinitiveTxLookupAnswer(rpcErr *btcjson.RPCError) bool {
	return reorg.IsUTXOTxNotFoundErr(rpcErr) || strings.Contains(strings.ToLower(rpcErr.Message), "use -txindex")
}
