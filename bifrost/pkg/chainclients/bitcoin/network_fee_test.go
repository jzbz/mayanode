package bitcoin

import (
	. "gopkg.in/check.v1"
)

// The posted fee rate is floored at the min relay fee and capped at the rate
// buildTx pays at most, so one block of self-paid fees cannot set any rate.
func (s *BitcoinSuite) TestNetworkFeeRateBounds(c *C) {
	c.Assert(maxNetworkFeeRate, Equals, uint64(9765))
	s.client.minRelayFeeSats.Store(1000)

	c.Assert(s.client.networkFeeRate(0), Equals, uint64(1))
	c.Assert(s.client.networkFeeRate(1), Equals, uint64(1))
	c.Assert(s.client.networkFeeRate(25), Equals, uint64(25))
	c.Assert(s.client.networkFeeRate(maxNetworkFeeRate), Equals, maxNetworkFeeRate)
	c.Assert(s.client.networkFeeRate(maxNetworkFeeRate+1), Equals, maxNetworkFeeRate)
	c.Assert(s.client.networkFeeRate(1_000_000), Equals, maxNetworkFeeRate)

	// a min relay fee above the average still sets the floor
	s.client.minRelayFeeSats.Store(5001)
	c.Assert(s.client.networkFeeRate(2), Equals, uint64(6))
}
