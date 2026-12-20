package mayachain

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

type QuoteSOLSuite struct{}

var _ = Suite(&QuoteSOLSuite{})

// OUT:<SOL tx id> (up to 92 bytes) cannot be carried by BTC, DASH or
// transparent ZEC (80 bytes): those quotes are rejected up front.
func (s *QuoteSOLSuite) TestOutboundMemoFits(c *C) {
	shielded := common.Address("uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04")
	c.Assert(shielded.IsShieldedZcashAddress(), Equals, true)
	transparent := common.Address("tmPqRmAf3fPtBBCbHigHbXCt4dP9B9LA5ua")
	solSynth := common.SOLAsset.GetSyntheticAsset()

	for _, tc := range []struct {
		from, to common.Asset
		dest     common.Address
		given    bool
		ok       bool
	}{
		{common.SOLAsset, common.BTCAsset, GetRandomBTCAddress(), true, false},
		{common.SOLAsset, common.BTCAsset, GetRandomBTCAddress(), false, false},
		{common.SOLAsset, common.DASHAsset, GetRandomDASHAddress(), true, false},
		{common.SOLAsset, common.ZECAsset, transparent, true, false},
		{common.SOLAsset, common.ZECAsset, shielded, true, true},
		{common.SOLAsset, common.ZECAsset, zecOrchardTransparentRev0, true, false}, // paid on transparent
		{common.SOLAsset, common.ZECAsset, zecOrchardTransparentRev2, true, false},
		{common.SOLAsset, common.ZECAsset, transparent, false, true}, // unknown destination
		{common.SOLAsset, common.ETHAsset, GetRandomETHAddress(), true, true},
		{common.SOLAsset, common.ADAAsset, "", false, true},
		{common.SOLAsset, common.BaseAsset(), GetRandomBaseAddress(), true, true},
		{common.SOLAsset, common.BTCAsset.GetSyntheticAsset(), GetRandomBaseAddress(), true, true},
		{common.BTCAsset, common.SOLAsset, GetRandomSOLAddress(), true, true},
		{solSynth, common.BTCAsset, GetRandomBTCAddress(), true, true}, // native (MAYA) tx id
	} {
		err := quoteOutboundMemoFits(tc.from, tc.to, tc.dest, tc.given, semver.MustParse("1.136.0"), false)
		c.Check(err == nil, Equals, tc.ok, Commentf("%s -> %s (%s): %v", tc.from, tc.to, tc.dest, err))
	}
	err := quoteOutboundMemoFits(common.SOLAsset, common.BTCAsset, GetRandomBTCAddress(), true, semver.MustParse("1.136.0"), false)
	c.Check(err, ErrorMatches, "route unsupported: the outbound memo \\(up to 92 bytes with a SOL tx id\\) exceeds the BTC memo limit of 80 bytes")
}
