package blockscanner

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
)

type BlockScannerActivationSuite struct{}

var _ = Suite(&BlockScannerActivationSuite{})

func (s *BlockScannerActivationSuite) SetUpSuite(c *C) {
	setupTestMetrics(c)
}

// activationBridge serves the network version and no halts.
type activationBridge struct {
	mayaclient.MayachainBridge
	mu           sync.Mutex
	version      semver.Version
	versionErr   error
	versionCalls int
}

func (b *activationBridge) set(version string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if version != "" {
		b.version = semver.MustParse(version)
	}
	b.versionErr = err
}

func (b *activationBridge) calls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.versionCalls
}

func (b *activationBridge) GetMayachainVersion() (semver.Version, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.versionCalls++
	return b.version, b.versionErr
}

func (b *activationBridge) GetMimir(string) (int64, error) { return 0, nil }
func (b *activationBridge) GetBlockHeight() (int64, error) { return 100, nil }

// countingFetcher counts the external-chain calls made by the scanner.
type countingFetcher struct {
	fetchTxs int64
	mempool  int64
}

func (f *countingFetcher) FetchMemPool(int64) (types.TxIn, error) {
	atomic.AddInt64(&f.mempool, 1)
	return types.TxIn{}, nil
}

func (f *countingFetcher) FetchTxs(int64, int64) (types.TxIn, error) {
	atomic.AddInt64(&f.fetchTxs, 1)
	return types.TxIn{}, nil
}

func (f *countingFetcher) GetHeight() (int64, error)       { return 1000, nil }
func (f *countingFetcher) GetNetworkFee() (uint64, uint64) { return 0, 0 }
func (f *countingFetcher) counts() (fetchTxs, mempool int64) {
	return atomic.LoadInt64(&f.fetchTxs), atomic.LoadInt64(&f.mempool)
}

func (f *countingFetcher) waitForFetch(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if n, _ := f.counts(); n > 0 {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

func newActivationScanner(c *C, chain common.Chain, bridge *activationBridge, fetcher BlockScannerFetcher) (*BlockScanner, *MockScannerStorage) {
	mss := NewMockScannerStorage()
	c.Assert(mss.SetScanPos(10), IsNil)
	scanner, err := NewBlockScanner(config.BifrostBlockScannerConfiguration{
		StartBlockHeight:           10,
		BlockHeightDiscoverBackoff: 5 * time.Millisecond,
		ChainID:                    chain,
	}, mss, m, bridge, fetcher)
	c.Assert(err, IsNil)
	return scanner, mss
}

func (s *BlockScannerActivationSuite) TestIsChainPausedUntilActivated(c *C) {
	bridge := &activationBridge{}
	bridge.set("1.135.0", nil)
	scanner, _ := newActivationScanner(c, "BSC", bridge, &countingFetcher{})
	c.Check(scanner.isChainPaused(), Equals, true)

	// fail closed when the version cannot be read
	bridge.set("", errors.New("mayanode unreachable"))
	c.Check(scanner.isChainPaused(), Equals, true)

	bridge.set("1.136.0", nil)
	c.Check(scanner.isChainPaused(), Equals, false)
}

func (s *BlockScannerActivationSuite) TestUngatedChainNeedsNoVersion(c *C) {
	bridge := &activationBridge{}
	bridge.set("1.0.0", errors.New("mayanode unreachable"))
	scanner, _ := newActivationScanner(c, common.BTCChain, bridge, &countingFetcher{})
	c.Check(scanner.isChainPaused(), Equals, false)
	c.Check(scanner.isChainActivated(), Equals, true)
	c.Check(bridge.calls(), Equals, 0)
}

func (s *BlockScannerActivationSuite) TestInactiveChainIsNotScanned(c *C) {
	originalBlockTime := constants.MayachainBlockTime
	constants.MayachainBlockTime = 10 * time.Millisecond
	defer func() { constants.MayachainBlockTime = originalBlockTime }()

	bridge := &activationBridge{}
	bridge.set("1.135.0", nil)
	fetcher := &countingFetcher{}
	scanner, mss := newActivationScanner(c, "TRON", bridge, fetcher)
	startHeight := scanner.PreviousHeight()

	scanner.Start(make(chan types.TxIn, 10), nil)
	stopped := false
	defer func() {
		if !stopped {
			scanner.Stop()
		}
	}()

	time.Sleep(100 * time.Millisecond)
	fetchTxs, mempool := fetcher.counts()
	c.Check(fetchTxs, Equals, int64(0))
	c.Check(mempool, Equals, int64(0))
	c.Check(scanner.PreviousHeight(), Equals, startHeight)
	c.Check(scanner.IsHealthy(), Equals, false)
	pos, err := mss.GetScanPos()
	c.Assert(err, IsNil)
	c.Check(pos, Equals, int64(10))

	// scanning starts from the held position once the chain is activated
	bridge.set("1.136.0", nil)
	c.Assert(fetcher.waitForFetch(5*time.Second), Equals, true)
	scanner.Stop()
	stopped = true
	c.Check(scanner.PreviousHeight() > startHeight, Equals, true)
	pos, err = mss.GetScanPos()
	c.Assert(err, IsNil)
	c.Check(pos > 10, Equals, true)
}
