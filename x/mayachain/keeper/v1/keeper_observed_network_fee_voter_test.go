package keeperv1

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

type KeeperObservedNetworkFeeVoterSuite struct{}

var _ = Suite(&KeeperObservedNetworkFeeVoterSuite{})

func (*KeeperObservedNetworkFeeVoterSuite) TestObservedNetworkFeeVoter(c *C) {
	ctx, k := setupKeeperForTest(c)
	voter := NewObservedNetworkFeeVoter(1024, common.BNBChain)
	k.SetObservedNetworkFeeVoter(ctx, voter)
	voter, err := k.GetObservedNetworkFeeVoter(ctx, 1024, voter.Chain, 1)
	c.Assert(err, IsNil)
	c.Check(voter.ReportBlockHeight, Equals, int64(1024))
	c.Check(voter.Chain.Equals(common.BNBChain), Equals, true)
	iterator := k.GetObservedNetworkFeeVoterIterator(ctx, common.EmptyChain)
	c.Assert(iterator, NotNil)
	c.Assert(iterator.Close(), IsNil)

	voter1, err1 := k.GetObservedNetworkFeeVoter(ctx, 1028, common.BTCChain, 1)
	c.Check(err1, IsNil)
	c.Check(voter1.IsEmpty(), Equals, false)
}

func (*KeeperObservedNetworkFeeVoterSuite) TestObservedNetworkFeeVoterIteratorChainPrefix(c *C) {
	ctx, k := setupKeeperForTest(c)
	voters := []ObservedNetworkFeeVoter{
		NewObservedNetworkFeeVoter(3500000, common.ZECChain), // Legacy key without a fee rate.
		NewObservedNetworkFeeVoter(3500000, common.ZECChain),
		NewObservedNetworkFeeVoter(3500010, common.ZECChain),
		NewObservedNetworkFeeVoter(3500000, common.BTCChain),
		NewObservedNetworkFeeVoter(3500000, common.Chain("ZECA")),
	}
	voters[1].FeeRate = 10000
	voters[2].FeeRate = 20000
	allVoters := make(map[string]bool)
	for _, voter := range voters {
		k.SetObservedNetworkFeeVoter(ctx, voter)
		allVoters[voter.String()] = true
	}

	for _, tc := range []struct {
		chain common.Chain
		want  map[string]bool
	}{
		{
			chain: common.ZECChain,
			want: map[string]bool{
				"ZEC-3500000":       true,
				"ZEC-3500000-10000": true,
				"ZEC-3500010-20000": true,
			},
		},
		{chain: common.BTCChain, want: map[string]bool{"BTC-3500000": true}},
		{chain: common.ETHChain, want: map[string]bool{}},
		{chain: common.EmptyChain, want: allVoters},
	} {
		iterator := k.GetObservedNetworkFeeVoterIterator(ctx, tc.chain)
		got := make(map[string]bool)
		for ; iterator.Valid(); iterator.Next() {
			var voter ObservedNetworkFeeVoter
			c.Assert(k.cdc.Unmarshal(iterator.Value(), &voter), IsNil)
			got[voter.String()] = true
		}
		c.Assert(iterator.Error(), IsNil)
		c.Assert(iterator.Close(), IsNil)
		c.Check(got, DeepEquals, tc.want, Commentf("chain %q", tc.chain))
	}
}
