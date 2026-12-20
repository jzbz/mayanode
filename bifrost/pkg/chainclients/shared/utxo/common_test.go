package utxo

import (
	"errors"
	"sync/atomic"
	"time"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type AsgardCacheTestSuite struct{}

var _ = Suite(&AsgardCacheTestSuite{})

type mockAsgardBridge struct {
	mayaclient.MayachainBridge
	pairs []mayaclient.PubKeyContractAddressPair
	err   error
	calls int
}

func (m *mockAsgardBridge) GetAsgardPubKeys() ([]mayaclient.PubKeyContractAddressPair, error) {
	m.calls++
	if m.err != nil {
		return nil, m.err
	}
	return m.pairs, nil
}

func asgardAddress(c *C, pubKey common.PubKey) common.Address {
	addr, err := pubKey.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)
	return addr
}

func (s *AsgardCacheTestSuite) TestFreshCacheSkipsBridge(c *C) {
	cached := []common.Address{asgardAddress(c, types.GetRandomPubKey())}
	var cache atomic.Pointer[AsgardCache]
	cache.Store(&AsgardCache{Addresses: cached, FetchedAt: time.Now()})

	bridge := &mockAsgardBridge{err: errors.New("must not be called")}
	addresses, err := GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, IsNil)
	c.Assert(addresses, DeepEquals, cached)
	c.Assert(bridge.calls, Equals, 0)
}

func (s *AsgardCacheTestSuite) TestRefreshStoresAddresses(c *C) {
	pubKey := types.GetRandomPubKey()
	var cache atomic.Pointer[AsgardCache]
	bridge := &mockAsgardBridge{pairs: []mayaclient.PubKeyContractAddressPair{{PubKey: pubKey}}}

	addresses, err := GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, IsNil)
	c.Assert(addresses, DeepEquals, []common.Address{asgardAddress(c, pubKey)})
	c.Assert(cache.Load(), NotNil)
	c.Assert(cache.Load().Addresses, DeepEquals, addresses)
}

// A failed refresh returns the stale addresses with the error, so callers keep
// recognising vault addresses through a transient MAYANode error.
func (s *AsgardCacheTestSuite) TestRefreshErrorReturnsStaleCache(c *C) {
	stale := []common.Address{asgardAddress(c, types.GetRandomPubKey())}
	var cache atomic.Pointer[AsgardCache]
	cache.Store(&AsgardCache{Addresses: stale, FetchedAt: time.Now().Add(-time.Hour)})

	bridge := &mockAsgardBridge{err: errors.New("mayanode unavailable")}
	addresses, err := GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, NotNil)
	c.Assert(addresses, DeepEquals, stale)
	c.Assert(bridge.calls, Equals, 1)
	// the stale entry is kept, not refreshed
	c.Assert(cache.Load().Addresses, DeepEquals, stale)
}

func (s *AsgardCacheTestSuite) TestRefreshErrorWithoutCache(c *C) {
	var cache atomic.Pointer[AsgardCache]
	bridge := &mockAsgardBridge{err: errors.New("mayanode unavailable")}
	addresses, err := GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, NotNil)
	c.Assert(addresses, HasLen, 0)
	// only the failure is remembered
	c.Assert(cache.Load(), NotNil)
	c.Assert(cache.Load().Addresses, HasLen, 0)
}

// withClock makes the cache read the time from *now until the returned func
// restores the real clock.
func withClock(now *time.Time) func() {
	original := timeNow
	timeNow = func() time.Time { return *now }
	return func() { timeNow = original }
}

// A failed refresh is remembered for AsgardRefreshBackoff: until then every
// check returns the stale addresses and the error without querying MAYANode
// again, so one block does not turn into one MAYANode request per address check.
func (s *AsgardCacheTestSuite) TestRefreshErrorBacksOff(c *C) {
	now := time.Now()
	defer withClock(&now)()
	stale := []common.Address{asgardAddress(c, types.GetRandomPubKey())}
	var cache atomic.Pointer[AsgardCache]
	cache.Store(&AsgardCache{Addresses: stale, FetchedAt: now.Add(-time.Hour)})
	bridge := &mockAsgardBridge{err: errors.New("mayanode unavailable")}

	for i := 0; i < 2; i++ {
		addresses, err := GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
		c.Assert(err, ErrorMatches, ".*mayanode unavailable")
		c.Assert(addresses, DeepEquals, stale)
	}
	c.Assert(bridge.calls, Equals, 1)

	// once the backoff has passed MAYANode is queried again
	now = now.Add(AsgardRefreshBackoff)
	addresses, err := GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, ErrorMatches, ".*mayanode unavailable")
	c.Assert(addresses, DeepEquals, stale)
	c.Assert(bridge.calls, Equals, 2)

	// a successful refresh replaces the failure
	pubKey := types.GetRandomPubKey()
	bridge.err = nil
	bridge.pairs = []mayaclient.PubKeyContractAddressPair{{PubKey: pubKey}}
	now = now.Add(AsgardRefreshBackoff)
	addresses, err = GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, IsNil)
	c.Assert(addresses, DeepEquals, []common.Address{asgardAddress(c, pubKey)})
	c.Assert(bridge.calls, Equals, 3)
	c.Assert(cache.Load().Err, IsNil)
}

// Without any cached addresses the failure is remembered too.
func (s *AsgardCacheTestSuite) TestRefreshErrorWithoutCacheBacksOff(c *C) {
	now := time.Now()
	defer withClock(&now)()
	var cache atomic.Pointer[AsgardCache]
	bridge := &mockAsgardBridge{err: errors.New("mayanode unavailable")}

	for i := 0; i < 2; i++ {
		addresses, err := GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
		c.Assert(err, ErrorMatches, ".*mayanode unavailable")
		c.Assert(addresses, HasLen, 0)
	}
	c.Assert(bridge.calls, Equals, 1)

	now = now.Add(AsgardRefreshBackoff)
	_, err := GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, NotNil)
	c.Assert(bridge.calls, Equals, 2)
}

// An empty refresh after a failure keeps the stale addresses and drops the error.
func (s *AsgardCacheTestSuite) TestEmptyRefreshAfterErrorClearsError(c *C) {
	now := time.Now()
	defer withClock(&now)()
	stale := []common.Address{asgardAddress(c, types.GetRandomPubKey())}
	var cache atomic.Pointer[AsgardCache]
	cache.Store(&AsgardCache{Addresses: stale, FetchedAt: now.Add(-time.Hour)})
	bridge := &mockAsgardBridge{err: errors.New("mayanode unavailable")}
	_, err := GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, NotNil)

	bridge.err = nil
	now = now.Add(AsgardRefreshBackoff)
	addresses, err := GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, IsNil)
	c.Assert(addresses, DeepEquals, stale)
	// the next check within the backoff does not return the old error
	addresses, err = GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, IsNil)
	c.Assert(addresses, DeepEquals, stale)
}

func (s *AsgardCacheTestSuite) TestEmptyRefreshKeepsCache(c *C) {
	stale := []common.Address{asgardAddress(c, types.GetRandomPubKey())}
	var cache atomic.Pointer[AsgardCache]
	cache.Store(&AsgardCache{Addresses: stale, FetchedAt: time.Now().Add(-time.Hour)})

	bridge := &mockAsgardBridge{}
	addresses, err := GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, IsNil)
	c.Assert(addresses, DeepEquals, stale)

	var empty atomic.Pointer[AsgardCache]
	addresses, err = GetAsgardAddressesCached(&empty, common.BTCChain, bridge, time.Minute)
	c.Assert(err, IsNil)
	c.Assert(addresses, HasLen, 0)
	c.Assert(empty.Load(), IsNil)
}

// slowAsgardBridge advances the cache clock by delay during every request.
type slowAsgardBridge struct {
	mockAsgardBridge
	now   *time.Time
	delay time.Duration
}

func (m *slowAsgardBridge) GetAsgardPubKeys() ([]mayaclient.PubKeyContractAddressPair, error) {
	*m.now = m.now.Add(m.delay)
	return m.mockAsgardBridge.GetAsgardPubKeys()
}

// The cooldown runs from when the failed request returns, not from when it was
// sent: a request slower than AsgardRefreshBackoff must not leave the next check
// free to query MAYANode again at once.
func (s *AsgardCacheTestSuite) TestSlowRefreshErrorBacksOffFromReturn(c *C) {
	now := time.Now()
	defer withClock(&now)()
	stale := []common.Address{asgardAddress(c, types.GetRandomPubKey())}
	var cache atomic.Pointer[AsgardCache]
	cache.Store(&AsgardCache{Addresses: stale, FetchedAt: now.Add(-time.Hour)})
	bridge := &slowAsgardBridge{
		mockAsgardBridge: mockAsgardBridge{err: errors.New("mayanode unavailable")},
		now:              &now,
		delay:            AsgardRefreshBackoff + time.Second,
	}

	addresses, err := GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, ErrorMatches, ".*mayanode unavailable")
	c.Assert(addresses, DeepEquals, stale)
	c.Assert(bridge.calls, Equals, 1)

	// still inside the cooldown measured from the return
	now = now.Add(AsgardRefreshBackoff - time.Millisecond)
	addresses, err = GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, ErrorMatches, ".*mayanode unavailable")
	c.Assert(addresses, DeepEquals, stale)
	c.Assert(bridge.calls, Equals, 1)

	// once it has passed MAYANode is queried again
	now = now.Add(time.Millisecond)
	_, err = GetAsgardAddressesCached(&cache, common.BTCChain, bridge, time.Minute)
	c.Assert(err, NotNil)
	c.Assert(bridge.calls, Equals, 2)
}

// The ttl of a successful refresh also runs from when the request returns.
func (s *AsgardCacheTestSuite) TestSlowRefreshTTLFromReturn(c *C) {
	now := time.Now()
	defer withClock(&now)()
	pubKey := types.GetRandomPubKey()
	var cache atomic.Pointer[AsgardCache]
	ttl := 5 * time.Second
	bridge := &slowAsgardBridge{
		mockAsgardBridge: mockAsgardBridge{pairs: []mayaclient.PubKeyContractAddressPair{{PubKey: pubKey}}},
		now:              &now,
		delay:            3 * time.Second,
	}
	_, err := GetAsgardAddressesCached(&cache, common.BTCChain, bridge, ttl)
	c.Assert(err, IsNil)
	now = now.Add(ttl - time.Millisecond)
	_, err = GetAsgardAddressesCached(&cache, common.BTCChain, bridge, ttl)
	c.Assert(err, IsNil)
	c.Assert(bridge.calls, Equals, 1)
}
