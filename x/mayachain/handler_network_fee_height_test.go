package mayachain

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

type networkFeeHeightManager struct {
	*DummyMgr
	version semver.Version
}

func (m networkFeeHeightManager) GetVersion() semver.Version { return m.version }

type networkFeeHeightKeeper struct {
	keeper.Keeper
	heightWrites    int
	failHeightWrite bool
}

func (k *networkFeeHeightKeeper) SetLastChainHeight(ctx cosmos.Context, chain common.Chain, height int64) error {
	k.heightWrites++
	if k.failHeightWrite {
		return errKaboom
	}
	return k.Keeper.SetLastChainHeight(ctx, chain, height)
}

func (h *HandlerObserveNetworkFeeSuite) TestZECNetworkFeeHeightVersionAndQuorum(c *C) {
	for _, tc := range []struct {
		version    string
		chain      common.Chain
		wantHeight int64
		wantWrites int
	}{
		{"1.132.4", common.ZECChain, 0, 0},
		{"1.135.0", common.ZECChain, 3500000, 1},
		{"1.135.0", common.BTCChain, 0, 0},
		// TRON joins the heartbeat at 1.136.0; 1.135.0 must not move its height.
		{"1.135.0", common.TRONChain, 0, 0},
		{"1.136.0", common.TRONChain, 3500000, 1},
		{"1.136.0", common.ZECChain, 3500000, 1},
		{"1.136.0", common.BTCChain, 0, 0},
	} {
		ctx, baseKeeper := setupKeeperForTest(c)
		ctx = ctx.WithBlockHeight(100)
		k := &networkFeeHeightKeeper{Keeper: baseKeeper}
		manager := networkFeeHeightManager{NewDummyMgrWithKeeper(k), semver.MustParse(tc.version)}
		handler := NewNetworkFeeHandler(manager)
		validators := make(NodeAccounts, 4)
		for index := range validators {
			validators[index] = GetRandomValidatorNode(NodeActive)
			c.Assert(k.SetNodeAccount(ctx, validators[index]), IsNil)
		}
		for index := 0; index < 3; index++ {
			msg := NewMsgNetworkFee(3500000, tc.chain, 1, 10000, validators[index].NodeAddress)
			_, err := handler.Run(ctx, msg)
			c.Assert(err, IsNil)
			if index < 2 {
				height, err := k.GetLastChainHeight(ctx, tc.chain)
				c.Assert(err, IsNil)
				c.Assert(height, Equals, int64(0))
				c.Assert(k.heightWrites, Equals, 0)
			}
		}
		height, err := k.GetLastChainHeight(ctx, tc.chain)
		c.Assert(err, IsNil)
		c.Assert(height, Equals, tc.wantHeight, Commentf("%+v", tc))
		c.Assert(k.heightWrites, Equals, tc.wantWrites)
		fee, err := k.GetNetworkFee(ctx, tc.chain)
		c.Assert(err, IsNil)
		c.Assert(fee.TransactionFeeRate, Equals, uint64(10000))

		// Duplicate and late post-quorum votes preserve the existing fee/slash
		// path and must not advance the chain height a second time.
		for _, index := range []int{0, 3} {
			_, err = handler.Run(ctx, NewMsgNetworkFee(3500000, tc.chain, 1, 10000, validators[index].NodeAddress))
			c.Assert(err, IsNil)
		}
		c.Assert(k.heightWrites, Equals, tc.wantWrites)
		voter, err := k.GetObservedNetworkFeeVoter(ctx, 3500000, tc.chain, 10000)
		c.Assert(err, IsNil)
		c.Assert(voter.BlockHeight, Equals, int64(100))
	}
}

func (h *HandlerObserveNetworkFeeSuite) TestZECNetworkFeeHeightDelayedAndFailedUpdates(c *C) {
	for _, failHeightWrite := range []bool{false, true} {
		ctx, baseKeeper := setupKeeperForTest(c)
		ctx = ctx.WithBlockHeight(100)
		c.Assert(baseKeeper.SetLastChainHeight(ctx, common.ZECChain, 3500020), IsNil)
		k := &networkFeeHeightKeeper{Keeper: baseKeeper, failHeightWrite: failHeightWrite}
		node := GetRandomValidatorNode(NodeActive)
		c.Assert(k.SetNodeAccount(ctx, node), IsNil)
		handler := NewNetworkFeeHandler(networkFeeHeightManager{NewDummyMgrWithKeeper(k), semver.MustParse("1.135.0")})
		_, err := handler.Run(ctx, NewMsgNetworkFee(3500010, common.ZECChain, 1, 12000, node.NodeAddress))
		c.Assert(err, IsNil)
		height, err := k.GetLastChainHeight(ctx, common.ZECChain)
		c.Assert(err, IsNil)
		c.Assert(height, Equals, int64(3500020))
		fee, err := k.GetNetworkFee(ctx, common.ZECChain)
		c.Assert(err, IsNil)
		c.Assert(fee.TransactionFeeRate, Equals, uint64(12000))
		c.Assert(k.heightWrites, Equals, 1)
		if !failHeightWrite {
			_, err = handler.Run(ctx, NewMsgNetworkFee(3500030, common.ZECChain, 1, 13000, node.NodeAddress))
			c.Assert(err, IsNil)
			height, err = k.GetLastChainHeight(ctx, common.ZECChain)
			c.Assert(err, IsNil)
			c.Assert(height, Equals, int64(3500030))
		}
	}
}
