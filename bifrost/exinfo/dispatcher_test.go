package exinfo

import (
	"sync"
	"time"

	"github.com/rs/zerolog/log"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/constants"
	ctypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
	. "gopkg.in/check.v1"
)

type DispatcherSuite struct{}

var _ = Suite(&DispatcherSuite{})

// stubExInfoReporter always reports a fixed batch so the dispatcher queue can be
// exercised without halt-chain mimir setup.
type stubExInfoReporter struct {
	batch ExInfoBatch
}

func (r stubExInfoReporter) String() string { return "stub_exinfo_reporter" }
func (r stubExInfoReporter) Collect(from triggeredFrom, height int64) (ExInfoBatch, error) {
	return r.batch, nil
}

func (r stubExInfoReporter) ShouldReport(from triggeredFrom, height int64) bool {
	return true
}

func (r stubExInfoReporter) ShouldResolveHeight(from triggeredFrom) bool { return true }

func (s *DispatcherSuite) SetUpSuite(c *C) {
	ctypes.SetupConfigForTest()
}

// TestQueueBuffersStartupRace verifies the buffer-1 exInfoQueue absorbs the
// race where Process/processInternal runs before processExInfoQueue has entered
// its first receive. Without the buffer, the send would block until timeout and
// silently drop the batch.
func (s *DispatcherSuite) TestQueueBuffersStartupRace(c *C) {
	constants.MayachainBlockTime = 100 * time.Millisecond

	bridge := &mayaMockBridge{}
	client := &mockChainClient{chain: common.BTCChain}
	stopper := make(chan struct{})
	wg := sync.WaitGroup{}
	defer func() {
		close(stopper)
		wg.Wait()
	}()

	batch := ExInfoBatch{
		ctypes.NewExInfo(ctypes.HaltChainExInfoReasonID, 42, common.BTCChain, `{"halt":true}`),
	}

	// Build the dispatcher without starting processExInfoQueue, matching the
	// window between NewDispatcher returning and the consumer goroutine running.
	d := &dispatcher{
		logger:          log.Logger.With().Str("module", "exinfo_dispatcher_test").Logger(),
		stopper:         stopper,
		wg:              &wg,
		chains:          map[common.Chain]ChainClient{common.BTCChain: client},
		mayachainBridge: bridge,
		exInfoQueue:     make(chan ExInfoBatch, 1),
		reporters: map[common.Chain]Reporters{
			common.BTCChain: {stubExInfoReporter{batch: batch}},
		},
	}

	start := time.Now()
	d.processInternal(common.BTCChain, fromBlockScanner, 42)
	elapsed := time.Since(start)

	c.Assert(elapsed < constants.MayachainBlockTime, Equals, true,
		Commentf("processInternal blocked for %s; buffered send should return immediately", elapsed))
	c.Assert(len(d.exInfoQueue), Equals, 1)

	wg.Add(1)
	go d.processExInfoQueue()

	var msgs []ctypes.MsgExInfo
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		msgs = bridge.getMsgs()
		if len(msgs) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.Assert(msgs, HasLen, 1)
	c.Assert(msgs[0].Height, Equals, int64(42))
	c.Assert(msgs[0].Chain, Equals, common.BTCChain)
	c.Assert(msgs[0].ReasonID, Equals, int64(ctypes.HaltChainExInfoReasonID))
}
