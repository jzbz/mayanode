package mayachain

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

func (s *StoreManagerTestSuite) TestMigrateStoreV137DCRAliases(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	owner := GetRandomBech32Addr()

	validDCRAddr, err := GetRandomPubKey().GetAddress(common.DCRChain)
	c.Assert(err, IsNil)
	c.Assert(validDCRAddr.IsEmpty(), Equals, false)

	validBTCAddr := GetRandomBTCAddress()

	// Name 1: invalid DCR alias (BTC address) + DCR preferred asset -> alias removed & preferred asset cleared.
	badName := NewMAYAName("bad-dcr", 1000, []MAYANameAlias{
		{Chain: common.DCRChain, Address: validBTCAddr},
		{Chain: common.BTCChain, Address: validBTCAddr},
	}, common.DCRAsset, owner, cosmos.ZeroUint(), nil)
	k.SetMAYAName(ctx, badName)

	// Name 2: valid DCR alias -> preserved intact.
	goodName := NewMAYAName("good-dcr", 1000, []MAYANameAlias{
		{Chain: common.DCRChain, Address: validDCRAddr},
	}, common.DCRAsset, owner, cosmos.ZeroUint(), nil)
	k.SetMAYAName(ctx, goodName)

	c.Assert(newStoreMgr(mgr).migrate(ctx, 137), IsNil)

	gotBad, err := k.GetMAYAName(ctx, "bad-dcr")
	c.Assert(err, IsNil)
	c.Check(gotBad.GetAlias(common.DCRChain).IsEmpty(), Equals, true)
	c.Check(gotBad.GetAlias(common.BTCChain).Equals(validBTCAddr), Equals, true)
	c.Check(gotBad.PreferredAsset.IsEmpty(), Equals, true)

	gotGood, err := k.GetMAYAName(ctx, "good-dcr")
	c.Assert(err, IsNil)
	c.Check(gotGood.GetAlias(common.DCRChain).Equals(validDCRAddr), Equals, true)
	c.Check(gotGood.PreferredAsset.Equals(common.DCRAsset), Equals, true)

	// Running it again is a no-op.
	migrateStoreV137DCRAliases(ctx, mgr)
	gotGoodAgain, err := k.GetMAYAName(ctx, "good-dcr")
	c.Assert(err, IsNil)
	c.Check(gotGoodAgain.GetAlias(common.DCRChain).Equals(validDCRAddr), Equals, true)
}
