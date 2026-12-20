package zcash

import (
	"errors"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/common"
)

type zecFeeReport struct {
	height     int64
	chain      common.Chain
	size, rate uint64
}

type zecFeeReportBridge struct {
	mayaclient.MayachainBridge
	maxInputs int64
	version   semver.Version
	postErr   error
	reports   []zecFeeReport
}

func (b *zecFeeReportBridge) GetMimir(key string) (int64, error) {
	if key == "MaxUTXOsToSpend" {
		return b.maxInputs, nil
	}
	return b.MayachainBridge.GetMimir(key)
}

func (b *zecFeeReportBridge) GetMayachainVersion() (semver.Version, error) {
	return b.version, nil
}

func (b *zecFeeReportBridge) PostNetworkFee(height int64, chain common.Chain, size, rate uint64) (common.TxID, error) {
	b.reports = append(b.reports, zecFeeReport{height, chain, size, rate})
	return common.TxID(testOutboundTxIDHex), b.postErr
}

// Port THORNode's static-fee heartbeat case through MAYA's direct fee-post API.
func (s *ZcashSuite) TestStaticFeeHeartbeatAndImmediateFeeChange(c *C) {
	originalBridge, originalRate := s.client.bridge, s.client.lastFeeRate.Load()
	defer func() { s.client.bridge = originalBridge; s.client.lastFeeRate.Store(originalRate) }()
	bridge := &zecFeeReportBridge{MayachainBridge: originalBridge, maxInputs: 6}
	s.client.bridge = bridge
	c.Assert(s.client.sendNetworkFee(1200, 1200), IsNil)
	c.Assert(bridge.reports, HasLen, 1)
	first := bridge.reports[0]
	c.Assert(first, DeepEquals, zecFeeReport{1200, common.ZECChain, 1, 40000})
	for height := int64(1201); height < 1210; height++ {
		c.Assert(s.client.sendNetworkFee(height, height), IsNil)
	}
	c.Assert(bridge.reports, HasLen, 1)
	c.Assert(s.client.sendNetworkFee(1210, 1210), IsNil)
	c.Assert(bridge.reports, HasLen, 2)
	c.Assert(bridge.reports[1], DeepEquals, zecFeeReport{1210, common.ZECChain, first.size, first.rate})

	bridge.maxInputs = 10
	c.Assert(s.client.sendNetworkFee(1211, 1211), IsNil)
	c.Assert(bridge.reports, HasLen, 3)
	changed := bridge.reports[2]
	c.Assert(changed, DeepEquals, zecFeeReport{1211, common.ZECChain, first.size, first.rate + 20000})
	c.Assert(s.client.lastFeeRate.Load(), Equals, changed.rate)
	c.Assert(s.client.sendNetworkFee(1212, 1212), IsNil)
	c.Assert(bridge.reports, HasLen, 3)
}

func (s *ZcashSuite) TestFailedFeeChangeRemainsRetryable(c *C) {
	originalBridge, originalRate := s.client.bridge, s.client.lastFeeRate.Load()
	defer func() { s.client.bridge = originalBridge; s.client.lastFeeRate.Store(originalRate) }()
	bridge := &zecFeeReportBridge{MayachainBridge: originalBridge, maxInputs: 6}
	s.client.bridge = bridge
	c.Assert(s.client.sendNetworkFee(1200, 1200), IsNil)
	firstRate := s.client.lastFeeRate.Load()
	bridge.maxInputs = 10
	bridge.postErr = errors.New("MAYA fee post unavailable")
	c.Assert(s.client.sendNetworkFee(1201, 1201), ErrorMatches, ".*MAYA fee post unavailable")
	c.Assert(s.client.lastFeeRate.Load(), Equals, firstRate)
	c.Assert(bridge.reports, HasLen, 2)
	bridge.postErr = nil
	c.Assert(s.client.sendNetworkFee(1202, 1202), IsNil)
	c.Assert(bridge.reports, HasLen, 3)
	c.Assert(bridge.reports[2], DeepEquals, zecFeeReport{1202, common.ZECChain, 1, firstRate + 20000})
	c.Assert(s.client.lastFeeRate.Load(), Equals, firstRate+20000)
}

func (s *ZcashSuite) TestZip2009FeeReportSwitchesOffHeartbeat(c *C) {
	originalBridge, originalRate := s.client.bridge, s.client.lastFeeRate.Load()
	defer func() { s.client.bridge = originalBridge; s.client.lastFeeRate.Store(originalRate) }()
	bridge := &zecFeeReportBridge{
		MayachainBridge: originalBridge,
		maxInputs:       10,
		version:         semver.MustParse("1.135.4"),
	}
	s.client.bridge = bridge
	c.Assert(s.client.sendNetworkFee(3_590_000, 3_590_000), IsNil)
	c.Assert(bridge.reports, DeepEquals, []zecFeeReport{{3_590_000, common.ZECChain, 1, 60_000}})

	bridge.version = semver.MustParse("1.136.0")
	c.Assert(s.client.sendNetworkFee(3_590_001, 3_590_001), IsNil)
	c.Assert(bridge.reports, HasLen, 2)
	c.Assert(bridge.reports[1], DeepEquals, zecFeeReport{3_590_001, common.ZECChain, 1, 12_000})
	size, rate := s.client.GetNetworkFee()
	c.Assert(size, Equals, uint64(1))
	c.Assert(rate, Equals, uint64(12_000))
	c.Assert(s.client.sendNetworkFee(3_590_002, 3_590_002), IsNil)
	c.Assert(bridge.reports, HasLen, 2)
	c.Assert(s.client.sendNetworkFee(3_590_010, 3_590_010), IsNil)
	c.Assert(bridge.reports, HasLen, 3)
	c.Assert(bridge.reports[2], DeepEquals, zecFeeReport{3_590_010, common.ZECChain, 1, 12_000})
}

func (s *ZcashSuite) TestNetworkFeeHeartbeatSurvivesBatchScan(c *C) {
	originalBridge, originalRate := s.client.bridge, s.client.lastFeeRate.Load()
	originalFlexibility := s.client.cfg.BlockScanner.ObservationFlexibilityBlocks
	defer func() {
		s.client.bridge = originalBridge
		s.client.lastFeeRate.Store(originalRate)
		s.client.cfg.BlockScanner.ObservationFlexibilityBlocks = originalFlexibility
	}()

	bridge := &zecFeeReportBridge{MayachainBridge: originalBridge, maxInputs: 10}
	s.client.bridge = bridge
	s.client.lastFeeRate.Store(60_000)
	s.client.cfg.BlockScanner.ObservationFlexibilityBlocks = 3

	for _, scan := range []struct{ height, tip int64 }{
		{2070, 2070},
		{2080, 2084},
		{2084, 2084},
		{2090, 2094},
		{2100, 2104},
		{2110, 2119},
		{2120, 2130},
	} {
		c.Assert(s.client.sendNetworkFee(scan.height, scan.tip), IsNil)
	}
	c.Assert(bridge.reports, DeepEquals, []zecFeeReport{
		{2070, common.ZECChain, 1, 60_000},
		{2080, common.ZECChain, 1, 60_000},
		{2090, common.ZECChain, 1, 60_000},
		{2100, common.ZECChain, 1, 60_000},
		{2110, common.ZECChain, 1, 60_000},
	})

	bridge.maxInputs = 6
	c.Assert(s.client.sendNetworkFee(2126, 2130), IsNil)
	c.Assert(bridge.reports, HasLen, 5)
	c.Assert(s.client.sendNetworkFee(2127, 2130), IsNil)
	c.Assert(bridge.reports, HasLen, 6)
	c.Assert(bridge.reports[5], DeepEquals, zecFeeReport{2127, common.ZECChain, 1, 40_000})
}
