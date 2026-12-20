package mayaclient

import (
	"context"
	"errors"
	"time"

	coretypes "github.com/tendermint/tendermint/rpc/core/types"
	tmtypes "github.com/tendermint/tendermint/types"
	. "gopkg.in/check.v1"
)

type BlockTimestampSuite struct{}

var _ = Suite(&BlockTimestampSuite{})

type fakeBlockFetcher struct {
	result *coretypes.ResultBlock
	err    error
	asked  int64
}

func (f *fakeBlockFetcher) Block(_ context.Context, height *int64) (*coretypes.ResultBlock, error) {
	if height != nil {
		f.asked = *height
	}
	return f.result, f.err
}

func blockAt(height int64, t time.Time) *coretypes.ResultBlock {
	return &coretypes.ResultBlock{Block: &tmtypes.Block{Header: tmtypes.Header{Height: height, Time: t}}}
}

func (s *BlockTimestampSuite) TestBlockTimestamp(c *C) {
	t := time.Date(2026, 10, 13, 12, 0, 0, 123_000_000, time.UTC)
	f := &fakeBlockFetcher{result: blockAt(1234, t)}
	got, err := blockTimestamp(f, 1234)
	c.Assert(err, IsNil)
	c.Check(got.Equal(t), Equals, true)
	c.Check(f.asked, Equals, int64(1234))

	// Fail closed on every inconsistent answer.
	for _, f := range []*fakeBlockFetcher{
		{err: errors.New("pruned")},
		{result: nil},
		{result: &coretypes.ResultBlock{}},
		{result: blockAt(1235, t)},
		{result: blockAt(1234, time.Time{})},
	} {
		_, err = blockTimestamp(f, 1234)
		c.Check(err, NotNil)
	}
	_, err = blockTimestamp(&fakeBlockFetcher{result: blockAt(0, t)}, 0)
	c.Check(err, NotNil)
}
