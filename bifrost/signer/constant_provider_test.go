package signer

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/constants"
)

type MockMayachainBridge struct {
	mayaclient.MayachainBridge
	constants    map[string]int64
	shouldError  bool
	getCallCount int
}

func (m *MockMayachainBridge) GetConstants() (map[string]int64, error) {
	m.getCallCount++
	if m.shouldError {
		return nil, errors.New("mock error")
	}
	return m.constants, nil
}

type ConstantsProviderSuite struct {
	bridge   *MockMayachainBridge
	provider *ConstantsProvider
}

var _ = Suite(&ConstantsProviderSuite{})

func TestPackage(t *testing.T) { TestingT(t) }

func (s *ConstantsProviderSuite) SetUpTest(c *C) {
	s.bridge = &MockMayachainBridge{
		constants: map[string]int64{
			constants.ChurnInterval.String(): 100,
			"SomeOtherConstant":              200,
		},
	}
	s.provider = NewConstantsProvider(s.bridge)
}

func (s *ConstantsProviderSuite) TestNewConstantsProvider(c *C) {
	provider := NewConstantsProvider(s.bridge)
	c.Assert(provider.constants, NotNil)
	c.Assert(provider.requestHeight, Equals, int64(0))
	c.Assert(provider.bridge, Equals, s.bridge)
	c.Assert(provider.constantsLock, NotNil)
}

func (s *ConstantsProviderSuite) TestGetInt64Value_Success(c *C) {
	val, err := s.provider.GetInt64Value(1, constants.ChurnInterval)
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(100))
	c.Assert(s.bridge.getCallCount, Equals, 1)
}

func (s *ConstantsProviderSuite) TestGetInt64Value_CacheHit(c *C) {
	// First call should fetch from bridge
	_, err := s.provider.GetInt64Value(1, constants.ChurnInterval)
	c.Assert(err, IsNil)

	// Second call within churn interval should use cache
	val, err := s.provider.GetInt64Value(50, constants.ChurnInterval)
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(100))
	c.Assert(s.bridge.getCallCount, Equals, 1) // Should still be 1 as we used cache
}

func (s *ConstantsProviderSuite) TestGetInt64Value_RefetchAfterChurnInterval(c *C) {
	// First call
	_, err := s.provider.GetInt64Value(1, constants.ChurnInterval)
	c.Assert(err, IsNil)

	// Call after churn interval should refetch
	val, err := s.provider.GetInt64Value(102, constants.ChurnInterval)
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(100))
	c.Assert(s.bridge.getCallCount, Equals, 2) // Should be 2 as we fetched again
}

func (s *ConstantsProviderSuite) TestGetInt64Value_BridgeError(c *C) {
	s.bridge.shouldError = true
	_, err := s.provider.GetInt64Value(1, constants.ChurnInterval)
	c.Assert(err, NotNil)
	c.Assert(err.Error(), Matches, "fail to get constants from mayachain: fail to get constants: mock error")
}

func (s *ConstantsProviderSuite) TestEnsureConstants_InitialFetch(c *C) {
	err := s.provider.EnsureConstants(1)
	c.Assert(err, IsNil)
	c.Assert(s.provider.requestHeight, Equals, int64(1))
	c.Assert(s.bridge.getCallCount, Equals, 1)
}

func (s *ConstantsProviderSuite) TestEnsureConstants_WithinChurnInterval(c *C) {
	// First fetch
	err := s.provider.EnsureConstants(1)
	c.Assert(err, IsNil)

	// Second fetch within churn interval
	err = s.provider.EnsureConstants(50)
	c.Assert(err, IsNil)
	c.Assert(s.bridge.getCallCount, Equals, 1) // Should still be 1 as we're within interval
}

func (s *ConstantsProviderSuite) TestEnsureConstants_AfterChurnInterval(c *C) {
	// First fetch
	err := s.provider.EnsureConstants(1)
	c.Assert(err, IsNil)

	// Fetch after churn interval
	err = s.provider.EnsureConstants(102)
	c.Assert(err, IsNil)
	c.Assert(s.bridge.getCallCount, Equals, 2) // Should be 2 as we fetched again
}

func (s *ConstantsProviderSuite) TestEnsureConstants_BridgeError(c *C) {
	s.bridge.shouldError = true
	err := s.provider.EnsureConstants(1)
	c.Assert(err, NotNil)
	c.Assert(err.Error(), Matches, "fail to get constants: mock error")
}

// staticConstantsBridge returns fixed constants without mutable call tracking,
// so concurrent use only races on the provider itself.
type staticConstantsBridge struct {
	mayaclient.MayachainBridge
	constants map[string]int64
}

func (m staticConstantsBridge) GetConstants() (map[string]int64, error) {
	return m.constants, nil
}

func (s *ConstantsProviderSuite) TestGetInt64Value_ConcurrentRefresh(c *C) {
	// exercise concurrent first use and refresh of an expired cache
	for _, cachedHeight := range []int64{0, 100} {
		cp := NewConstantsProvider(staticConstantsBridge{
			constants: map[string]int64{
				constants.SigningTransactionPeriod.String(): 300,
				constants.ChurnInterval.String():            100,
			},
		})
		if cachedHeight != 0 {
			c.Assert(cp.EnsureConstants(cachedHeight), IsNil)
		}

		type result struct {
			value int64
			err   error
		}
		const workers = 32
		start := make(chan struct{})
		results := make(chan result, workers)
		for i := 0; i < workers; i++ {
			go func() {
				<-start
				value, err := cp.GetInt64Value(200, constants.SigningTransactionPeriod)
				results <- result{value: value, err: err}
			}()
		}
		close(start)

		for i := 0; i < workers; i++ {
			got := <-results
			c.Check(got.err, IsNil)
			c.Check(got.value, Equals, int64(300))
		}
		c.Assert(cp.requestHeight, Equals, int64(200))
	}
}

type concurrentConstantsBridge struct {
	mayaclient.MayachainBridge
	calls atomic.Int64
}

func (b *concurrentConstantsBridge) GetConstants() (map[string]int64, error) {
	b.calls.Add(1)
	return map[string]int64{constants.ChurnInterval.String(): 100}, nil
}

func TestConstantsProviderConcurrentRefresh(t *testing.T) {
	bridge := &concurrentConstantsBridge{}
	provider := NewConstantsProvider(bridge)
	const workers = 8
	start := make(chan struct{})
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-start
			for iteration := 0; iteration < 256; iteration++ {
				height := int64(iteration*100 + worker + 1)
				value, err := provider.GetInt64Value(height, constants.ChurnInterval)
				if err != nil {
					errCh <- err
					return
				}
				if value != 100 {
					errCh <- fmt.Errorf("unexpected churn interval %d", value)
					return
				}
			}
		}(worker)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
	if bridge.calls.Load() < 2 {
		t.Fatal("concurrent test did not exercise a constants refresh")
	}
}
