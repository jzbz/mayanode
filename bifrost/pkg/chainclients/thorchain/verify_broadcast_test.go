package thorchain

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	cmtcoretypes "github.com/cometbft/cometbft/rpc/core/types"
	cmttypes "github.com/cometbft/cometbft/types"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
)

// fakeCometChain models what verifyBroadcast reads from a CometBFT node. As in
// CometBFT, a committed tx leaves the mempool when its block is stored, and the
// indexer later indexes a block's events and only then its txs.
type fakeCometChain struct {
	txtypes.ServiceClient
	tx           cmttypes.Tx
	inMempool    bool
	mempoolTotal int // reported mempool size when set, otherwise the txs returned
	// commitOnMempoolRead stores a new block with the tx while the mempool is read
	commitOnMempoolRead bool
	committedAt         int64 // block holding the tx, 0 if never committed
	height              int64 // latest stored block
	blockIndexed        int64 // last block whose events are indexed
	txsIndexed          int64 // last block whose txs are indexed
	// growOnSearch stores a new block and lets the indexer catch up on each BlockSearch
	growOnSearch bool

	mempoolErr, statusErr, searchErr, getErr error
	searches                                 []string
}

func (f *fakeCometChain) GetTx(_ context.Context, _ *txtypes.GetTxRequest, _ ...grpc.CallOption) (*txtypes.GetTxResponse, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.committedAt == 0 || f.txsIndexed < f.committedAt {
		return nil, status.Error(codes.NotFound, "tx not found")
	}
	return &txtypes.GetTxResponse{}, nil
}

func (f *fakeCometChain) UnconfirmedTxs(_ context.Context, _ *int) (*cmtcoretypes.ResultUnconfirmedTxs, error) {
	if f.mempoolErr != nil {
		return nil, f.mempoolErr
	}
	if f.commitOnMempoolRead && f.inMempool {
		f.inMempool = false
		f.height++
		f.committedAt = f.height
	}
	txs := cmttypes.Txs{cmttypes.Tx("other")}
	if f.inMempool {
		txs = append(txs, f.tx)
	}
	total := len(txs)
	if f.mempoolTotal > 0 {
		total = f.mempoolTotal
	}
	return &cmtcoretypes.ResultUnconfirmedTxs{Count: len(txs), Total: total, Txs: txs}, nil
}

func (f *fakeCometChain) Status(_ context.Context) (*cmtcoretypes.ResultStatus, error) {
	if f.statusErr != nil {
		return nil, f.statusErr
	}
	return &cmtcoretypes.ResultStatus{SyncInfo: cmtcoretypes.SyncInfo{LatestBlockHeight: f.height}}, nil
}

func (f *fakeCometChain) BlockSearch(_ context.Context, query string, _, _ *int, _ string) (*cmtcoretypes.ResultBlockSearch, error) {
	f.searches = append(f.searches, query)
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	if f.growOnSearch {
		f.height++
		f.blockIndexed = f.height
		f.txsIndexed = f.height - 1
	}
	var height int64
	if _, err := fmt.Sscanf(query, "block.height = %d", &height); err != nil {
		return nil, err
	}
	if f.blockIndexed >= height {
		return &cmtcoretypes.ResultBlockSearch{TotalCount: 1}, nil
	}
	return &cmtcoretypes.ResultBlockSearch{}, nil
}

// TestVerifyBroadcast covers the signer cache VerifyOnChainFunc. The mempool is
// read before the committed txs, and a GetTx NotFound counts as absent only once
// the indexer has indexed the txs of the latest block stored after the mempool
// read. Everything else is found or ambiguous.
func TestVerifyBroadcast(t *testing.T) {
	defer func(wait, poll time.Duration) { verifyIndexerWait, verifyIndexerPoll = wait, poll }(verifyIndexerWait, verifyIndexerPoll)
	verifyIndexerWait, verifyIndexerPoll = 50*time.Millisecond, time.Millisecond

	outbound := cmttypes.Tx("outbound")
	txID := fmt.Sprintf("%X", outbound.Hash())
	down := errors.New("down")

	for _, tc := range []struct {
		name     string
		chain    *fakeCometChain
		noComet  bool
		want     signercache.LookupResult
		searches []string
	}{
		{
			name:  "committed and indexed",
			chain: &fakeCometChain{committedAt: 10, height: 10, blockIndexed: 10, txsIndexed: 10},
			want:  signercache.LookupFound,
		},
		{
			name:  "pending in mempool",
			chain: &fakeCometChain{inMempool: true, height: 10, blockIndexed: 10, txsIndexed: 10},
			want:  signercache.LookupFound,
		},
		{
			// the tx leaves the mempool by committing while the mempool is read,
			// and its block is not indexed yet when GetTx first runs
			name:     "commits during the mempool read",
			chain:    &fakeCometChain{inMempool: true, commitOnMempoolRead: true, height: 10, blockIndexed: 10, txsIndexed: 10, growOnSearch: true},
			want:     signercache.LookupFound,
			searches: []string{"block.height = 12"},
		},
		{
			// block 10's events are indexed but its txs are not, and the indexer stalls
			name:  "committed but not indexed",
			chain: &fakeCometChain{committedAt: 10, height: 10, blockIndexed: 10, txsIndexed: 9},
			want:  signercache.LookupAmbiguous,
		},
		{
			name:     "absent, indexer past the latest block",
			chain:    &fakeCometChain{height: 10, blockIndexed: 11, txsIndexed: 10},
			want:     signercache.LookupNotFound,
			searches: []string{"block.height = 11"},
		},
		{
			name:     "absent, indexer catches up",
			chain:    &fakeCometChain{height: 10, blockIndexed: 10, txsIndexed: 9, growOnSearch: true},
			want:     signercache.LookupNotFound,
			searches: []string{"block.height = 11"},
		},
		{
			name:  "block indexing disabled",
			chain: &fakeCometChain{height: 10, searchErr: errors.New("block indexing is disabled")},
			want:  signercache.LookupAmbiguous,
		},
		{
			name:  "status error",
			chain: &fakeCometChain{height: 10, blockIndexed: 11, txsIndexed: 10, statusErr: down},
			want:  signercache.LookupAmbiguous,
		},
		{
			name:  "mempool larger than a page, committed",
			chain: &fakeCometChain{mempoolTotal: 101, committedAt: 10, height: 10, blockIndexed: 10, txsIndexed: 10},
			want:  signercache.LookupFound,
		},
		{
			name:  "mempool larger than a page, not committed",
			chain: &fakeCometChain{mempoolTotal: 101, height: 10, blockIndexed: 11, txsIndexed: 10},
			want:  signercache.LookupAmbiguous,
		},
		{
			name:  "mempool rpc error",
			chain: &fakeCometChain{mempoolErr: down, height: 10, blockIndexed: 11, txsIndexed: 10},
			want:  signercache.LookupAmbiguous,
		},
		{
			name:    "no mempool client",
			chain:   &fakeCometChain{height: 10, blockIndexed: 11, txsIndexed: 10},
			noComet: true,
			want:    signercache.LookupAmbiguous,
		},
		{
			name:  "grpc unavailable",
			chain: &fakeCometChain{height: 10, blockIndexed: 11, txsIndexed: 10, getErr: status.Error(codes.Unavailable, "down")},
			want:  signercache.LookupAmbiguous,
		},
	} {
		tc.chain.tx = outbound
		c := &CosmosClient{txClient: tc.chain}
		if !tc.noComet {
			c.cometRPC = tc.chain
		}
		if got := c.verifyBroadcast(txID); got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
		if tc.searches != nil && fmt.Sprint(tc.chain.searches) != fmt.Sprint(tc.searches) {
			t.Fatalf("%s: searches %v, want %v", tc.name, tc.chain.searches, tc.searches)
		}
	}
}
