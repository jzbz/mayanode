package keeperv1

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type KeeperNetworkFeeSuite struct{}

var _ = Suite(&KeeperNetworkFeeSuite{})

func (KeeperNetworkFeeSuite) TestNetworkFee(c *C) {
	ctx, k := setupKeeperForTest(c)
	networkFee := NewNetworkFee(common.BNBChain, 1, 37500)
	c.Check(k.SaveNetworkFee(ctx, common.BNBChain, networkFee), IsNil)

	networkFee1 := NewNetworkFee(common.BNBChain, 0, 37500)
	c.Check(k.SaveNetworkFee(ctx, common.BNBChain, networkFee1), NotNil)

	networkFee2, err := k.GetNetworkFee(ctx, common.ETHChain)
	c.Check(err, IsNil)
	c.Check(networkFee2.Valid(), NotNil)
	c.Check(k.GetNetworkFeeIterator(ctx), NotNil)
	networkFee3, err := k.GetNetworkFee(ctx, common.BNBChain)
	c.Check(err, IsNil)
	c.Check(networkFee3.Valid(), IsNil)
}

func (KeeperNetworkFeeSuite) TestGetCACAOOnPools(c *C) {
	ctx, k := setupKeeperForTest(c)

	// Set BNB pool
	pBNB, err := k.GetPool(ctx, common.BNBAsset)
	c.Assert(err, IsNil)
	pBNB.Asset = common.BNBAsset
	pBNB.BalanceCacao = cosmos.NewUint(common.One)
	pBNB.BalanceAsset = cosmos.NewUint(common.One)
	pBNB.LPUnits = cosmos.NewUint(common.One)
	pBNB.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, pBNB), IsNil)

	// Set BTC pool
	pBTC, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	pBTC.Asset = common.BTCAsset
	pBTC.BalanceCacao = cosmos.NewUint(common.One)
	pBTC.BalanceAsset = cosmos.NewUint(common.One)
	pBTC.LPUnits = cosmos.NewUint(common.One)
	pBTC.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, pBTC), IsNil)

	// Set ETH pool
	pETH, err := k.GetPool(ctx, common.ETHAsset)
	c.Assert(err, IsNil)
	pETH.Asset = common.ETHAsset
	pETH.BalanceCacao = cosmos.NewUint(common.One)
	pETH.BalanceAsset = cosmos.NewUint(common.One)
	pETH.LPUnits = cosmos.NewUint(common.One)
	pETH.Status = PoolStaged
	c.Assert(k.SetPool(ctx, pETH), IsNil)

	// The sum of the pools BalanceRune should be the same as GetCACAOOnPools
	poolSum := pBNB.BalanceCacao.Add(pBTC.BalanceCacao).Add(pETH.BalanceCacao)
	cacao, err := k.GetCacaoOnPools(ctx, AllPoolStatus)
	c.Assert(err, IsNil)
	c.Assert(cacao.Equal(poolSum), Equals, true)
}

func (KeeperNetworkFeeSuite) TestGetCACAOOnAvailablePools(c *C) {
	ctx, k := setupKeeperForTest(c)

	// Set BNB pool
	pBNB, err := k.GetPool(ctx, common.BNBAsset)
	c.Assert(err, IsNil)
	pBNB.Asset = common.BNBAsset
	pBNB.BalanceCacao = cosmos.NewUint(common.One)
	pBNB.BalanceAsset = cosmos.NewUint(common.One)
	pBNB.LPUnits = cosmos.NewUint(common.One)
	pBNB.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, pBNB), IsNil)

	// Set BTC pool
	pBTC, err := k.GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	pBTC.Asset = common.BTCAsset
	pBTC.BalanceCacao = cosmos.NewUint(common.One)
	pBTC.BalanceAsset = cosmos.NewUint(common.One)
	pBTC.LPUnits = cosmos.NewUint(common.One)
	pBTC.Status = PoolAvailable
	c.Assert(k.SetPool(ctx, pBTC), IsNil)

	// Set ETH pool
	pETH, err := k.GetPool(ctx, common.ETHAsset)
	c.Assert(err, IsNil)
	pETH.Asset = common.ETHAsset
	pETH.BalanceCacao = cosmos.NewUint(common.One)
	pETH.BalanceAsset = cosmos.NewUint(common.One)
	pETH.LPUnits = cosmos.NewUint(common.One)
	pETH.Status = PoolStaged
	c.Assert(k.SetPool(ctx, pETH), IsNil)

	// The sum of the pools BalanceRune should be the same as GetCACAOOnAvailablePools only for the Available pools
	poolSum := pBNB.BalanceCacao.Add(pBTC.BalanceCacao)
	cacao, err := k.GetCacaoOnPools(ctx, PoolAvailable)
	c.Assert(err, IsNil)
	c.Assert(cacao.Equal(poolSum), Equals, true)
}
