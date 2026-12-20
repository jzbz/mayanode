package keeperv1

import (
	"math"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type KeeperAffiliateLiquidityFeeSuite struct{}

var _ = Suite(&KeeperAffiliateLiquidityFeeSuite{})

func (s *KeeperAffiliateLiquidityFeeSuite) TestAffiliateLiquidityFees(c *C) {
	ctx, k := setupKeeperForTest(c)
	c.Check(k.GetAffiliateLiquidityFees(ctx), DeepEquals, []AffiliateLiquidityFee{})

	// entries accumulate per name, case-insensitively, and come back sorted
	// and lower-cased; zero fees add nothing
	c.Assert(k.AddAffiliateLiquidityFee(ctx, "zed", cosmos.NewUint(5)), IsNil)
	c.Assert(k.AddAffiliateLiquidityFee(ctx, "Alpha", cosmos.NewUint(7)), IsNil)
	c.Assert(k.AddAffiliateLiquidityFee(ctx, "alpha", cosmos.NewUint(3)), IsNil)
	c.Assert(k.AddAffiliateLiquidityFee(ctx, "mid", cosmos.ZeroUint()), IsNil)
	c.Check(k.GetAffiliateLiquidityFees(ctx), DeepEquals, []AffiliateLiquidityFee{
		{MAYAName: "alpha", Fee: cosmos.NewUint(10)},
		{MAYAName: "zed", Fee: cosmos.NewUint(5)},
	})

	// the running sum cannot overflow uint64
	c.Check(k.AddAffiliateLiquidityFee(ctx, "zed", cosmos.NewUint(math.MaxUint64)), NotNil)
	c.Check(k.AddAffiliateLiquidityFee(ctx, "zed", cosmos.NewUint(math.MaxUint64).AddUint64(1)), NotNil)
	c.Check(k.GetAffiliateLiquidityFees(ctx)[1].Fee.Uint64(), Equals, uint64(5))

	// delete clears every entry and leaves other prefixes alone
	k.SetMimir(ctx, "REVSHARE-alpha", 100)
	k.DeleteAffiliateLiquidityFees(ctx)
	c.Check(k.GetAffiliateLiquidityFees(ctx), DeepEquals, []AffiliateLiquidityFee{})
	v, err := k.GetMimir(ctx, "REVSHARE-alpha")
	c.Assert(err, IsNil)
	c.Check(v, Equals, int64(100))
}
