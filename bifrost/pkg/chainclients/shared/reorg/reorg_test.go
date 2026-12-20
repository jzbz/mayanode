package reorg

import (
	"errors"
	"fmt"
	"testing"

	"github.com/btcsuite/btcd/btcjson"
	"github.com/ethereum/go-ethereum"
	. "gopkg.in/check.v1"
)

func TestPackage(t *testing.T) { TestingT(t) }

type ReorgHelpersSuite struct{}

var _ = Suite(&ReorgHelpersSuite{})

func (s *ReorgHelpersSuite) TestIsUTXOTxNotFoundErr(c *C) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "nil error",
			err:  nil,
			want: false,
		},
		{
			name: "non rpc error",
			err:  errors.New("dial tcp timeout"),
			want: false,
		},
		{
			name: "definitive missing tx in mempool and chain",
			err: &btcjson.RPCError{
				Code:    btcjson.ErrRPCNoTxInfo,
				Message: "No such mempool or blockchain transaction",
			},
			want: true,
		},
		{
			name: "definitive missing tx no information available",
			err: &btcjson.RPCError{
				Code:    btcjson.ErrRPCInvalidAddressOrKey,
				Message: "No information available about transaction",
			},
			want: true,
		},
		{
			name: "non definitive when txindex is disabled",
			err: &btcjson.RPCError{
				Code:    btcjson.ErrRPCNoTxInfo,
				Message: "No such mempool transaction. Use -txindex to enable blockchain transaction queries",
			},
			want: false,
		},
		{
			name: "different rpc code",
			err: &btcjson.RPCError{
				Code:    btcjson.ErrRPCInternal.Code,
				Message: "internal error",
			},
			want: false,
		},
	}

	for _, tc := range tests {
		got := IsUTXOTxNotFoundErr(tc.err)
		c.Assert(got, Equals, tc.want, Commentf(tc.name))
	}
}

func (s *ReorgHelpersSuite) TestIsUTXOTxNotInMempoolErr(c *C) {
	tests := []struct {
		name string
		err  *btcjson.RPCError
		want bool
	}{
		{
			name: "nil error",
			err:  nil,
			want: false,
		},
		{
			name: "not in mempool",
			err: &btcjson.RPCError{
				Code:    btcjson.ErrRPCNoTxInfo,
				Message: "Transaction not in mempool",
			},
			want: true,
		},
		{
			name: "no such mempool",
			err: &btcjson.RPCError{
				Code:    btcjson.ErrRPCInvalidAddressOrKey,
				Message: "No such mempool transaction",
			},
			want: true,
		},
		{
			name: "different message",
			err: &btcjson.RPCError{
				Code:    btcjson.ErrRPCNoTxInfo,
				Message: "work queue depth exceeded",
			},
			want: false,
		},
		{
			name: "different rpc code",
			err: &btcjson.RPCError{
				Code:    btcjson.ErrRPCInternal.Code,
				Message: "internal error",
			},
			want: false,
		},
	}

	for _, tc := range tests {
		got := IsUTXOTxNotInMempoolErr(tc.err)
		c.Assert(got, Equals, tc.want, Commentf(tc.name))
	}
}

func (s *ReorgHelpersSuite) TestIsEVMTxNotFoundErr(c *C) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "nil error",
			err:  nil,
			want: false,
		},
		{
			name: "generic error",
			err:  errors.New("context deadline exceeded"),
			want: false,
		},
		{
			name: "ethereum not found",
			err:  ethereum.NotFound,
			want: true,
		},
		{
			name: "wrapped ethereum not found",
			err:  fmt.Errorf("wrapped: %w", ethereum.NotFound),
			want: true,
		},
	}

	for _, tc := range tests {
		got := IsEVMTxNotFoundErr(tc.err)
		c.Assert(got, Equals, tc.want, Commentf(tc.name))
	}
}
