package exinfo

import (
	"sync"
	"time"

	"github.com/rs/zerolog"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

func (s *SolvencySuite) TestProcessRunnerTickEnqueuesAllChains(c *C) {
	btc := &mockChainClient{chain: common.BTCChain}
	eth := &mockChainClient{chain: common.ETHChain}
	d := &dispatcher{
		logger:  zerolog.Nop(),
		stopper: make(chan struct{}),
		chains: map[common.Chain]ChainClient{
			common.BTCChain: btc,
			common.ETHChain: eth,
		},
		chainTaskQueues: map[common.Chain]chan reportTask{
			common.BTCChain: make(chan reportTask, 1),
			common.ETHChain: make(chan reportTask, 1),
		},
	}

	d.processRunnerTick()

	for chain, queue := range d.chainTaskQueues {
		c.Assert(queue, HasLen, 1, Commentf("chain=%s", chain))
		task := <-queue
		c.Assert(task.from, Equals, fromRunner)
		c.Assert(task.height, Equals, int64(0))
	}
}

func (s *SolvencySuite) TestSharedRunnerStopsCleanly(c *C) {
	stopper := make(chan struct{})
	wg := &sync.WaitGroup{}
	d := &dispatcher{
		logger:  zerolog.Nop(),
		stopper: stopper,
		wg:      wg,
	}

	wg.Add(1)
	go d.runner()
	close(stopper)
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		c.Fatal("shared exinfo runner did not stop")
	}
}
