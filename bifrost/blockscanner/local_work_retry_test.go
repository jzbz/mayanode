package blockscanner

import (
	"fmt"
	"sync"
	"time"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	. "gopkg.in/check.v1"
)

type localWorkBridge struct{ mayaclient.MayachainBridge }

func (localWorkBridge) GetMimir(string) (int64, error) { return 0, nil }
func (localWorkBridge) GetBlockHeight() (int64, error) { return 1, nil }

type localWorkFetcher struct {
	DummyFetcher
	height       int64
	calls        int
	retryEntered chan int64
	release      chan struct{}
}

type retryableErrorFetcher struct {
	DummyFetcher
	height       int64
	calls        int
	retryEntered chan int64
	release      chan struct{}
}

func (f *retryableErrorFetcher) GetHeight() (int64, error) { return f.height, nil }
func (f *retryableErrorFetcher) FetchTxs(height, chainHeight int64) (types.TxIn, error) {
	f.calls++
	if f.calls == 2 {
		f.retryEntered <- height
		<-f.release
		return types.TxIn{}, nil
	}
	return types.TxIn{}, fmt.Errorf("temporary prevout RPC failure: %w", btypes.ErrRetryableBlockScan)
}

func (f *localWorkFetcher) GetHeight() (int64, error) { return f.height, nil }
func (f *localWorkFetcher) FetchTxs(height, chainHeight int64) (types.TxIn, error) {
	f.calls++
	if f.calls == 2 {
		f.retryEntered <- height
		<-f.release
		return types.TxIn{}, nil
	}
	return types.TxIn{}, fmt.Errorf("completed a local work slice: %w", btypes.ErrBlockScanInProgress)
}

type retryScannerStorage struct {
	*MockScannerStorage
	committed chan int64
}

func (s retryScannerStorage) SetScanPos(height int64) error {
	if err := s.MockScannerStorage.SetScanPos(height); err != nil {
		return err
	}
	s.committed <- height
	return nil
}

func (s *BlockScannerTestSuite) TestResumableWorkRetriesWithoutRPCBackoff(c *C) {
	for _, tc := range []struct {
		tip     int64
		healthy bool
	}{{2, true}, {10, false}} {
		store := retryScannerStorage{NewMockScannerStorage(), make(chan int64, 1)}
		fetcher := &localWorkFetcher{height: tc.tip, retryEntered: make(chan int64, 1), release: make(chan struct{})}
		scanner, err := NewBlockScanner(config.BifrostBlockScannerConfiguration{
			RPCHost: "localhost", StartBlockHeight: 1, ChainID: common.ZECChain,
			BlockHeightDiscoverBackoff: 5 * time.Second, MaxHealthyLag: 0,
		}, store, m, localWorkBridge{}, fetcher)
		c.Assert(err, IsNil)
		scanner.globalTxsQueue = make(chan types.TxIn, 1)
		start := time.Now()
		scanner.wg.Add(1)
		go scanner.scanBlocks()
		select {
		case height := <-fetcher.retryEntered:
			c.Assert(height, Equals, int64(2))
			c.Assert(scanner.PreviousHeight(), Equals, int64(1))
			c.Assert(scanner.IsHealthy(), Equals, tc.healthy)
			c.Assert(time.Since(start) < 2*time.Second, Equals, true, Commentf("resumable work must bypass the five-second RPC backoff"))
		case <-time.After(2 * time.Second):
			close(fetcher.release)
			scanner.Stop()
			c.Fatal("resumable scan did not retry promptly")
		}
		close(fetcher.release)
		select {
		case height := <-store.committed:
			c.Assert(height, Equals, int64(2))
		case <-time.After(2 * time.Second):
			scanner.Stop()
			c.Fatal("successful retry did not persist the same height")
		}
		scanner.Stop()
	}
}

func (s *BlockScannerTestSuite) TestRetryableRPCFailureUsesBoundedBackoffAndPreservesHeight(c *C) {
	store := retryScannerStorage{NewMockScannerStorage(), make(chan int64, 1)}
	fetcher := &retryableErrorFetcher{height: 2, retryEntered: make(chan int64, 1), release: make(chan struct{})}
	scanner, err := NewBlockScanner(config.BifrostBlockScannerConfiguration{
		RPCHost: "localhost", StartBlockHeight: 1, ChainID: common.ZECChain,
		BlockHeightDiscoverBackoff: 100 * time.Millisecond, MaxHealthyLag: 0,
	}, store, m, localWorkBridge{}, fetcher)
	c.Assert(err, IsNil)
	scanner.globalTxsQueue = make(chan types.TxIn, 1)
	scanner.wg.Add(1)
	go scanner.scanBlocks()
	select {
	case height := <-fetcher.retryEntered:
		c.Assert(height, Equals, int64(2))
		c.Assert(scanner.PreviousHeight(), Equals, int64(1))
		c.Assert(scanner.IsHealthy(), Equals, false)
	case <-time.After(time.Second):
		close(fetcher.release)
		scanner.Stop()
		c.Fatal("retryable scan failure did not retry")
	}
	close(fetcher.release)
	select {
	case height := <-store.committed:
		c.Assert(height, Equals, int64(2))
	case <-time.After(time.Second):
		scanner.Stop()
		c.Fatal("successful retry did not commit same block")
	}
	scanner.Stop()
}

// unavailableBlockFetcher scans block 101 at the tip, then cannot fetch block
// 102 (a missing receipt) while the chain moves on to 104, then gets it back.
type unavailableBlockFetcher struct {
	DummyFetcher
	mu           sync.Mutex
	height       int64
	calls        int
	retryEntered chan int64
	release      chan struct{}
}

func (f *unavailableBlockFetcher) GetHeight() (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.height, nil
}

func (f *unavailableBlockFetcher) FetchTxs(height, chainHeight int64) (types.TxIn, error) {
	f.mu.Lock()
	f.calls++
	calls := f.calls
	if calls == 1 {
		f.height = 104
	}
	f.mu.Unlock()
	switch calls {
	case 1:
		return types.TxIn{}, nil
	case 2:
		return types.TxIn{}, fmt.Errorf("receipt missing: %w", btypes.ErrUnavailableBlock)
	case 3:
		f.retryEntered <- height
		<-f.release
		return types.TxIn{}, nil
	}
	// park the scanner on its last completed height
	return types.TxIn{}, btypes.ErrBlockScanInProgress
}

// TestUnavailableBlockClearsHealth: a block at or below the tip that cannot be
// fetched is retried without being skipped, and signing health is cleared
// until it is scanned, even within the healthy lag: the scanner does not
// observe new transactions meanwhile.
func (s *BlockScannerTestSuite) TestUnavailableBlockClearsHealth(c *C) {
	store := retryScannerStorage{NewMockScannerStorage(), make(chan int64, 2)}
	fetcher := &unavailableBlockFetcher{height: 101, retryEntered: make(chan int64, 1), release: make(chan struct{})}
	scanner, err := NewBlockScanner(config.BifrostBlockScannerConfiguration{
		RPCHost: "localhost", StartBlockHeight: 100, ChainID: common.ZECChain,
		BlockHeightDiscoverBackoff: 100 * time.Millisecond, MaxHealthyLag: 0,
	}, store, m, localWorkBridge{}, fetcher)
	c.Assert(err, IsNil)
	scanner.globalTxsQueue = make(chan types.TxIn, 1)
	scanner.wg.Add(1)
	go scanner.scanBlocks()
	var release sync.Once
	defer scanner.Stop()
	defer release.Do(func() { close(fetcher.release) })

	select {
	case height := <-store.committed:
		c.Assert(height, Equals, int64(101))
	case <-time.After(time.Second):
		c.Fatal("first block not scanned")
	}
	select {
	case height := <-fetcher.retryEntered:
		c.Assert(height, Equals, int64(102))
		c.Assert(scanner.PreviousHeight(), Equals, int64(101))
		c.Assert(scanner.IsHealthy(), Equals, false, Commentf("a scanner stuck on a block must not sign"))
	case <-time.After(time.Second):
		c.Fatal("unavailable block not retried")
	}
	release.Do(func() { close(fetcher.release) })
	select {
	case height := <-store.committed:
		c.Assert(height, Equals, int64(102))
		c.Assert(scanner.IsHealthy(), Equals, true, Commentf("health must come back once the block is scanned"))
	case <-time.After(time.Second):
		c.Fatal("retried block not committed")
	}
}
