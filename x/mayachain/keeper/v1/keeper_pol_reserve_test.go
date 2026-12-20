package keeperv1

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type KeeperPOLReserveSuite struct{}

var _ = Suite(&KeeperPOLReserveSuite{})

func (s *KeeperPOLReserveSuite) TestPOLReserveDeposit(c *C) {
	ctx, k := setupKeeperForTest(c)

	deposit, err := k.GetPOLReserveDeposit(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(deposit.Asset.Equals(common.BTCAsset), Equals, true)
	c.Check(deposit.CacaoDeposited.IsZero(), Equals, true)

	deposit.CacaoDeposited = cosmos.NewUint(100)
	c.Assert(k.SetPOLReserveDeposit(ctx, deposit), IsNil)
	deposit, err = k.GetPOLReserveDeposit(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(deposit.CacaoDeposited.Uint64(), Equals, uint64(100))

	iter := k.GetPOLReserveDepositIterator(ctx)
	defer iter.Close()
	count := 0
	for ; iter.Valid(); iter.Next() {
		count++
	}
	c.Check(count, Equals, 1)
}

func (s *KeeperPOLReserveSuite) TestIsPOLReserveEligiblePool(c *C) {
	ctx, k := setupKeeperForTest(c)
	usdt, err := common.NewAsset("ETH.USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7")
	c.Assert(err, IsNil)

	// gas assets are eligible by default, other pools are not
	c.Check(k.IsPOLReserveEligiblePool(ctx, common.BTCAsset), Equals, true)
	c.Check(k.IsPOLReserveEligiblePool(ctx, usdt), Equals, false)

	// zero mimir values change nothing
	k.SetMimir(ctx, "POLReserveWhitelist-"+usdt.MimirString(), 0)
	k.SetMimir(ctx, "POLReserveBlacklist-"+common.BTCAsset.MimirString(), 0)
	c.Check(k.IsPOLReserveEligiblePool(ctx, usdt), Equals, false)
	c.Check(k.IsPOLReserveEligiblePool(ctx, common.BTCAsset), Equals, true)

	// whitelist includes a non-gas pool, blacklist excludes a gas pool
	k.SetMimir(ctx, "POLReserveWhitelist-"+usdt.MimirString(), 1)
	k.SetMimir(ctx, "POLReserveBlacklist-"+common.BTCAsset.MimirString(), 1)
	c.Check(k.IsPOLReserveEligiblePool(ctx, usdt), Equals, true)
	c.Check(k.IsPOLReserveEligiblePool(ctx, common.BTCAsset), Equals, false)

	// blacklist overrides whitelist
	k.SetMimir(ctx, "POLReserveBlacklist-"+usdt.MimirString(), 1)
	c.Check(k.IsPOLReserveEligiblePool(ctx, usdt), Equals, false)
}

func (s *KeeperPOLReserveSuite) TestPOLReserveCycleFee(c *C) {
	ctx, k := setupKeeperForTest(c)

	fee, err := k.GetPOLReserveEffectiveFee(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(fee, Equals, uint64(0))

	// before the first rotation the current cycle is used
	k.AddPOLReserveCycleFee(ctx, common.BTCAsset, 10)
	k.AddPOLReserveCycleFee(ctx, common.BTCAsset, 5)
	k.AddPOLReserveCycleFee(ctx, common.BTCAsset, 0)
	fee, err = k.GetPOLReserveEffectiveFee(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(fee, Equals, uint64(15))

	// after a rotation the completed cycle is used, not the new one
	k.RotatePOLReserveCycleFee(ctx, common.BTCAsset)
	k.AddPOLReserveCycleFee(ctx, common.BTCAsset, 100)
	fee, err = k.GetPOLReserveEffectiveFee(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(fee, Equals, uint64(15))

	// a completed cycle without fees falls back to the current cycle
	k.RotatePOLReserveCycleFee(ctx, common.BTCAsset)
	k.RotatePOLReserveCycleFee(ctx, common.BTCAsset)
	k.AddPOLReserveCycleFee(ctx, common.BTCAsset, 7)
	fee, err = k.GetPOLReserveEffectiveFee(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(fee, Equals, uint64(7))
}
