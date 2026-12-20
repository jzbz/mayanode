package thorchain

import (
	"context"
	"os"

	"github.com/cometbft/cometbft/libs/json"
	ctypes "github.com/cometbft/cometbft/rpc/core/types"
)

type mockCometBFTRPC struct{}

func (m *mockCometBFTRPC) Block(ctx context.Context, height *int64) (*ctypes.ResultBlock, error) {
	out := new(ctypes.ResultBlock)

	path := "./test-data/latest_block.json"
	if height != nil {
		path = "./test-data/block_by_height.json"
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	err = json.Unmarshal(data, out)

	return out, err
}

func (m *mockCometBFTRPC) BlockResults(ctx context.Context, height *int64) (*ctypes.ResultBlockResults, error) {
	out := new(ctypes.ResultBlockResults)
	data, err := os.ReadFile("./test-data/tx_results_by_height.json")
	if err != nil {
		return nil, err
	}

	err = json.Unmarshal(data, out)

	return out, err
}

// faultyCometBFTRPC returns malformed responses, as a buggy, pruned or
// malicious RPC node could.
type faultyCometBFTRPC struct {
	mockCometBFTRPC
	block   func() (*ctypes.ResultBlock, error)
	results func() (*ctypes.ResultBlockResults, error)
}

func (m *faultyCometBFTRPC) Block(ctx context.Context, height *int64) (*ctypes.ResultBlock, error) {
	if m.block != nil {
		return m.block()
	}
	return m.mockCometBFTRPC.Block(ctx, height)
}

func (m *faultyCometBFTRPC) BlockResults(ctx context.Context, height *int64) (*ctypes.ResultBlockResults, error) {
	if m.results != nil {
		return m.results()
	}
	return m.mockCometBFTRPC.BlockResults(ctx, height)
}
