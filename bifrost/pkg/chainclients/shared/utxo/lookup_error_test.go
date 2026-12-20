package utxo

import (
	"errors"

	"github.com/btcsuite/btcd/btcjson"
	. "gopkg.in/check.v1"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
)

type LookupErrorTestSuite struct{}

var _ = Suite(&LookupErrorTestSuite{})

// Only a definitive answer of the node skips the tx; any other failure retries
// the block.
func (s *LookupErrorTestSuite) TestLookupError(c *C) {
	for _, tc := range []struct {
		name      string
		err       error
		rpcErr    *btcjson.RPCError
		retryable bool
	}{
		{"timeout", errors.New("context deadline exceeded (Client.Timeout exceeded while awaiting headers)"), nil, true},
		{"warmup", nil, &btcjson.RPCError{Code: btcjson.ErrRPCInWarmup, Message: "Loading block index..."}, true},
		{"internal", nil, &btcjson.RPCError{Code: btcjson.ErrRPCInternal.Code, Message: "internal error"}, true},
		{"txindex catching up", nil, &btcjson.RPCError{
			Code:    btcjson.ErrRPCInvalidAddressOrKey,
			Message: "No such mempool transaction. Blockchain transactions are still in the process of being indexed.",
		}, true},
		{"not found", nil, &btcjson.RPCError{
			Code:    btcjson.ErrRPCInvalidAddressOrKey,
			Message: "No such mempool or blockchain transaction. Use gettransaction for wallet transactions.",
		}, false},
		{"no txindex", nil, &btcjson.RPCError{
			Code:    btcjson.ErrRPCInvalidAddressOrKey,
			Message: "No such mempool transaction. Use -txindex or provide a block hash to enable blockchain transaction queries.",
		}, false},
		{"invalid parameter", nil, &btcjson.RPCError{Code: btcjson.ErrRPCInvalidParameter, Message: "parameter 1 must be hexadecimal"}, false},
	} {
		err := tc.err
		if tc.rpcErr != nil {
			err = tc.rpcErr
		}
		got := LookupError("fail to query raw tx", err, tc.rpcErr)
		c.Check(btypes.IsRetryableBlockScanError(got), Equals, tc.retryable, Commentf(tc.name))
		c.Check(errors.Is(got, err), Equals, true, Commentf(tc.name))
	}
}
