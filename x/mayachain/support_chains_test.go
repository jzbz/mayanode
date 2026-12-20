package mayachain

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

type SupportChainsSuite struct{}

var _ = Suite(&SupportChainsSuite{})

func (SupportChainsSuite) TestGetSupportChains(c *C) {
	testCases := []struct {
		version  string
		expected []string
	}{
		{"1.104.0", SUPPORT_CHAINS_V104.Strings()},
		{"1.120.0", SUPPORT_CHAINS_V120.Strings()},
		{"1.128.9", SUPPORT_CHAINS_V120.Strings()},
		{"1.129.0", SUPPORT_CHAINS_V129.Strings()},
		{"1.135.0", SUPPORT_CHAINS_V129.Strings()},
		{"1.135.99", SUPPORT_CHAINS_V129.Strings()},
		{"1.136.0", SUPPORT_CHAINS_V136.Strings()},
		{"1.136.99", SUPPORT_CHAINS_V136.Strings()},
		{"1.137.0", SUPPORT_CHAINS_VCURRENT.Strings()},
		{"1.999.0", SUPPORT_CHAINS_VCURRENT.Strings()},
	}
	for _, tc := range testCases {
		got := GetSupportChains(semver.MustParse(tc.version))
		c.Check(got.Strings(), DeepEquals, tc.expected, Commentf("version %s", tc.version))
	}
}

// The V129 list is a frozen copy of the list that was current before 1.136.0;
// it must stay identical to what 1.129.0-1.135.x returned at the time it was frozen.
func (SupportChainsSuite) TestSupportChainsV129Frozen(c *C) {
	c.Assert(len(SUPPORT_CHAINS_V129), Equals, len(SUPPORT_CHAINS_V120)+1)
	for _, chain := range SUPPORT_CHAINS_V120 {
		c.Check(SUPPORT_CHAINS_V129.Has(chain), Equals, true, Commentf("%s missing from V129", chain))
	}
	c.Check(SUPPORT_CHAINS_V129.Has("ADA"), Equals, true)
}

// The V136 chains join the genesis chain list from 1.136.0 only.
func (SupportChainsSuite) TestSupportChainsV136(c *C) {
	v136Chains := common.Chains{common.BSCChain, common.BCHChain, common.TRONChain, common.SOLChain}
	for _, chain := range v136Chains {
		c.Check(SUPPORT_CHAINS_V129.Has(chain), Equals, false, Commentf("%s", chain))
		c.Check(SUPPORT_CHAINS_V136.Has(chain), Equals, true, Commentf("%s", chain))
		c.Check(GetSupportChains(semver.MustParse("1.135.0")).Has(chain), Equals, false, Commentf("%s", chain))
		c.Check(GetSupportChains(semver.MustParse("1.136.0")).Has(chain), Equals, true, Commentf("%s", chain))
	}
	// V136 = V129 + the V136 chains
	c.Check(len(SUPPORT_CHAINS_V136), Equals, len(SUPPORT_CHAINS_V129)+len(v136Chains))
	for _, chain := range SUPPORT_CHAINS_V129 {
		c.Check(SUPPORT_CHAINS_V136.Has(chain), Equals, true, Commentf("%s", chain))
	}
}

// DCR joins the genesis chain list from 1.137.0 only.
func (SupportChainsSuite) TestSupportChainsV137(c *C) {
	c.Check(SUPPORT_CHAINS_V136.Has(common.DCRChain), Equals, false)
	c.Check(SUPPORT_CHAINS_VCURRENT.Has(common.DCRChain), Equals, true)
	c.Check(GetSupportChains(semver.MustParse("1.136.0")).Has(common.DCRChain), Equals, false)
	c.Check(GetSupportChains(semver.MustParse("1.137.0")).Has(common.DCRChain), Equals, true)
	c.Check(len(SUPPORT_CHAINS_VCURRENT), Equals, len(SUPPORT_CHAINS_V136)+1)
	for _, chain := range SUPPORT_CHAINS_V136 {
		c.Check(SUPPORT_CHAINS_VCURRENT.Has(chain), Equals, true, Commentf("%s", chain))
	}
}
