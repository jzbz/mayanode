package mayaclient

import (
	"context"
	"fmt"
	"time"

	coretypes "github.com/tendermint/tendermint/rpc/core/types"
)

// blockTimestampTimeout bounds the CometBFT block query.
const blockTimestampTimeout = 10 * time.Second

// blockFetcher is the part of the CometBFT RPC client GetBlockTimestamp needs.
type blockFetcher interface {
	Block(ctx context.Context, height *int64) (*coretypes.ResultBlock, error)
}

// GetBlockTimestamp returns the header time of a committed MAYAChain block. The
// header time is consensus data, identical on every node, so chain clients use
// it to derive deterministic transaction fields (TRON timestamp and expiration).
// It fails closed: a node that no longer holds the block (pruned with a
// non-zero min-retain-blocks) or that returns a different block gets an error
// and must not sign, never a time from another source.
func (b *mayachainBridge) GetBlockTimestamp(height int64) (time.Time, error) {
	clientCtx := b.GetContext()
	if clientCtx.Client == nil {
		return time.Time{}, fmt.Errorf("MAYAChain rpc client is nil")
	}
	return blockTimestamp(clientCtx.Client, height)
}

func blockTimestamp(client blockFetcher, height int64) (time.Time, error) {
	if height <= 0 {
		return time.Time{}, fmt.Errorf("invalid MAYAChain block height: %d", height)
	}
	ctx, cancel := context.WithTimeout(context.Background(), blockTimestampTimeout)
	defer cancel()
	h := height
	result, err := client.Block(ctx, &h)
	if err != nil {
		return time.Time{}, fmt.Errorf("fail to get MAYAChain block %d: %w", height, err)
	}
	if result == nil || result.Block == nil {
		return time.Time{}, fmt.Errorf("empty MAYAChain block %d", height)
	}
	if result.Block.Height != height {
		return time.Time{}, fmt.Errorf("MAYAChain block query for height %d returned height %d", height, result.Block.Height)
	}
	if result.Block.Time.IsZero() {
		return time.Time{}, fmt.Errorf("MAYAChain block %d has no time", height)
	}
	return result.Block.Time, nil
}
