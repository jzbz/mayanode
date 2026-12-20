package mayachain

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/constants"
	kvtypes "gitlab.com/mayachain/mayanode/x/mayachain/keeper/types"
)

func (s *StoreManagerTestSuite) TestMigrateV135SeedsZECHeightAtActivation(c *C) {
	originalVersion := constants.SWVersion
	defer func() { constants.SWVersion = originalVersion }()
	oldVersion := semver.MustParse("1.134.0")
	newVersion := semver.MustParse("1.135.0")
	ctx, mgr := setupManagerForTestVersion(c, oldVersion)
	constants.SWVersion = newVersion // The new binary is deployed before activation.
	ctx = ctx.WithBlockHeight(100)
	mgr.Keeper().SetStoreVersion(ctx, 134)
	c.Assert(mgr.Keeper().SetLastChainHeight(ctx, common.ZECChain, 66000), IsNil)
	validators := make(NodeAccounts, 4)
	for index := range validators {
		validators[index] = GetRandomValidatorNode(NodeActive)
		validators[index].Version = oldVersion.String()
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, validators[index]), IsNil)
	}

	// Real pre-activation quorums record fresh ZEC heights without updating
	// LastChainHeight. Decimal key order places 99990 after 100000.
	handler := NewNetworkFeeHandler(mgr)
	for _, reportHeight := range []int64{99990, 100000} {
		for index := 0; index < 3; index++ {
			_, err := handler.Run(ctx, NewMsgNetworkFee(reportHeight, common.ZECChain, 1, 40000, validators[index].NodeAddress))
			c.Assert(err, IsNil)
		}
	}
	for index := 0; index < 2; index++ {
		validators[index].Version = newVersion.String()
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, validators[index]), IsNil)
	}
	ctx = ctx.WithBlockHeight(101)
	c.Assert(mgr.BeginBlock(ctx), IsNil)
	c.Assert(newStoreMgr(mgr).Iterator(ctx), IsNil)
	c.Assert(mgr.Keeper().GetStoreVersion(ctx), Equals, int64(134))
	height, err := mgr.Keeper().GetLastChainHeight(ctx, common.ZECChain)
	c.Assert(err, IsNil)
	c.Assert(height, Equals, int64(66000))

	for index := 2; index < 4; index++ {
		validators[index].Version = newVersion.String()
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, validators[index]), IsNil)
	}
	ctx = ctx.WithBlockHeight(102)
	c.Assert(mgr.BeginBlock(ctx), IsNil)
	c.Assert(newStoreMgr(mgr).Iterator(ctx), IsNil)
	c.Assert(mgr.Keeper().GetStoreVersion(ctx), Equals, int64(135))
	height, err = mgr.Keeper().GetLastChainHeight(ctx, common.ZECChain)
	c.Assert(err, IsNil)
	// No post-activation report has been sent: the first V135 snapshot is fresh.
	c.Assert(height, Equals, int64(100000))
	fee, err := mgr.Keeper().GetNetworkFee(ctx, common.ZECChain)
	c.Assert(err, IsNil)
	c.Assert(fee.TransactionFeeRate, Equals, uint64(40000))
}

func (s *StoreManagerTestSuite) TestMigrateV135ZECHeightIgnoresUnapprovedReports(c *C) {
	for _, initialHeight := range []int64{0, 66000, 100010} {
		ctx, mgr := setupManagerForTest(c)
		ctx = ctx.WithBlockHeight(100)
		c.Assert(mgr.Keeper().SetLastChainHeight(ctx, common.ZECChain, initialHeight), IsNil)
		c.Assert(mgr.Keeper().SetLastChainHeight(ctx, common.BTCChain, 50), IsNil)
		for _, voter := range []ObservedNetworkFeeVoter{
			{Chain: common.ZECChain, ReportBlockHeight: 99990, BlockHeight: 80},
			{Chain: common.ZECChain, ReportBlockHeight: 100000, BlockHeight: 90, FeeRate: 40000},
			{Chain: common.ZECChain, ReportBlockHeight: 100020, FeeRate: 40000}, // No quorum.
			{Chain: common.ZECChain, ReportBlockHeight: 100030, BlockHeight: -1},
			{Chain: common.ZECChain, ReportBlockHeight: 100040, BlockHeight: 101}, // Future MAYA height.
			{Chain: common.ZECChain, ReportBlockHeight: -1, BlockHeight: 90},
			{Chain: common.ZECChain, BlockHeight: 90},
			{Chain: common.BTCChain, ReportBlockHeight: 900000, BlockHeight: 90},
		} {
			// Approved records can outlive their original validator set.
			mgr.Keeper().SetObservedNetworkFeeVoter(ctx, voter)
		}
		for repeat := 0; repeat < 2; repeat++ {
			seedZECSigningHeightV135(ctx, mgr)
			height, err := mgr.Keeper().GetLastChainHeight(ctx, common.ZECChain)
			c.Assert(err, IsNil)
			want := int64(100000)
			if initialHeight > want {
				want = initialHeight
			}
			c.Assert(height, Equals, want)
			height, err = mgr.Keeper().GetLastChainHeight(ctx, common.BTCChain)
			c.Assert(err, IsNil)
			c.Assert(height, Equals, int64(50))
		}
	}
}

func (s *StoreManagerTestSuite) TestMigrateV135ZECHeightWithoutApprovedReport(c *C) {
	for _, initialHeight := range []int64{0, 66000} {
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
		ctx = ctx.WithBlockHeight(100)
		mgr.Keeper().SetStoreVersion(ctx, 134)
		c.Assert(mgr.Keeper().SetLastChainHeight(ctx, common.ZECChain, initialHeight), IsNil)
		mgr.Keeper().SetObservedNetworkFeeVoter(ctx, ObservedNetworkFeeVoter{
			Chain: common.ZECChain, ReportBlockHeight: 100000, FeeRate: 40000,
		})
		c.Assert(newStoreMgr(mgr).Iterator(ctx), IsNil)
		height, err := mgr.Keeper().GetLastChainHeight(ctx, common.ZECChain)
		c.Assert(err, IsNil)
		c.Assert(height, Equals, initialHeight)
		c.Assert(mgr.Keeper().GetStoreVersion(ctx), Equals, int64(135))
	}
}

func (s *StoreManagerTestSuite) TestMigrateV135ZECHeightDecodeFailureIsNonFatal(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	ctx = ctx.WithBlockHeight(100)
	mgr.Keeper().SetStoreVersion(ctx, 134)
	c.Assert(mgr.Keeper().SetLastChainHeight(ctx, common.ZECChain, 66000), IsNil)
	mgr.Keeper().SetObservedNetworkFeeVoter(ctx, ObservedNetworkFeeVoter{
		Chain: common.ZECChain, ReportBlockHeight: 100000, BlockHeight: 90, FeeRate: 40000,
	})
	// This corrupt record sorts after the valid candidate. A failed scan must
	// leave the height untouched while allowing the store upgrade to complete.
	key := mgr.Keeper().GetKey(ctx, kvtypes.DbPrefix("network_fee_voter/"), "ZEC-999999-40000")
	store := ctx.KVStore(keyThorchain)
	store.Set([]byte(key), []byte{0xff})
	c.Assert(newStoreMgr(mgr).Iterator(ctx), IsNil)
	height, err := mgr.Keeper().GetLastChainHeight(ctx, common.ZECChain)
	c.Assert(err, IsNil)
	c.Assert(height, Equals, int64(66000))
	c.Assert(mgr.Keeper().GetStoreVersion(ctx), Equals, int64(135))
	// Store migrations are not retried after a logged failure.
	store.Delete([]byte(key))
	c.Assert(newStoreMgr(mgr).Iterator(ctx), IsNil)
	height, err = mgr.Keeper().GetLastChainHeight(ctx, common.ZECChain)
	c.Assert(err, IsNil)
	c.Assert(height, Equals, int64(66000))
	c.Assert(mgr.Keeper().GetStoreVersion(ctx), Equals, int64(135))

	// The normal post-activation fee quorum still refreshes the reference.
	ctx = ctx.WithBlockHeight(101)
	validators := make(NodeAccounts, 4)
	for index := range validators {
		validators[index] = GetRandomValidatorNode(NodeActive)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, validators[index]), IsNil)
	}
	handler := NewNetworkFeeHandler(mgr)
	for index := 0; index < 3; index++ {
		_, err = handler.Run(ctx, NewMsgNetworkFee(100010, common.ZECChain, 1, 40000, validators[index].NodeAddress))
		c.Assert(err, IsNil)
	}
	height, err = mgr.Keeper().GetLastChainHeight(ctx, common.ZECChain)
	c.Assert(err, IsNil)
	c.Assert(height, Equals, int64(100010))
}

func (s *StoreManagerTestSuite) TestMigrateV135ZECHeightSeedsInCacheContext(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(100)
	c.Assert(mgr.Keeper().SetLastChainHeight(ctx, common.ZECChain, 66000), IsNil)
	mgr.Keeper().SetObservedNetworkFeeVoter(ctx, ObservedNetworkFeeVoter{
		Chain: common.ZECChain, ReportBlockHeight: 100000, BlockHeight: 90, FeeRate: 40000,
	})
	// Store migrations run on a cache-wrapped store. A cachekv merge iterator
	// reports an error once it is exhausted, so the scan must not treat the end
	// of the iteration as a failure.
	cacheCtx, commit := ctx.CacheContext()
	seedZECSigningHeightV135(cacheCtx, mgr)
	commit()
	height, err := mgr.Keeper().GetLastChainHeight(ctx, common.ZECChain)
	c.Assert(err, IsNil)
	c.Assert(height, Equals, int64(100000))
}
