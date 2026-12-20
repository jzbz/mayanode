package mayachain

import (
	"fmt"
	"strings"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	. "gopkg.in/check.v1"
)

func (s *MultipleAffiliatesSuite) TestZECSwaps(c *C) {
	v := GetCurrentVersion()
	var err error

	pool := NewPool()
	pool.Asset = common.ZECAsset
	pool.BalanceCacao = cosmos.NewUint(10000000000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(10000000 * common.One)
	pool.LPUnits = cosmos.NewUint(10000000000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(s.mgr.Keeper().SetPool(s.ctx, pool), IsNil)

	zecFee, err := zec.CalculateFee(10, 5)
	c.Assert(err, IsNil)
	networkFee := NewNetworkFee(common.ZECChain, 1, zecFee)
	c.Assert(s.mgr.Keeper().SaveNetworkFee(s.ctx, common.ZECChain, networkFee), IsNil)

	transparentAddr, err := common.NewAddress("tmPqRmAf3fPtBBCbHigHbXCt4dP9B9LA5ua", GetCurrentVersion())
	c.Assert(err, IsNil)
	refundAddr, err := common.NewAddress("t2HifwjUj9uyxr9bknR8LFuQbc98c3vkXtu", GetCurrentVersion())
	c.Assert(err, IsNil)
	uaTransparentRefund, err := common.NewAddress("uregtest1x5f6a9gfqzfwv9d9eqks96kc3mwr2uddtpqm822hvl2e3t5ry0c0elycc7u4lj3au70d38yc6kd8mp0vmatakuc75ee8jg392u089dlr834a53nuue5668ncmtyn4sjfqqpmx25ves6", GetCurrentVersion())
	c.Assert(err, IsNil)
	uaShieldedOnlyRefund, err := common.NewAddress("uregtest1yza8lfdp5l0gfek92x8kjztdg2a385re8kvx80apfwy6ymy77xjx2gwf0f8llgpdmhrk4tvkzw6du9mmz6lvrufaw0r6f66wys5grjq0", GetCurrentVersion())
	c.Assert(err, IsNil)

	cacaoAddr := GetRandomBaseAddress()
	testCases := []struct {
		name     string
		from, to string
		amount   uint64
		asset    common.Asset
		memo     string
		err      string
		fail     bool
		refund   bool
	}{
		{
			name:   "1. swap from transparent to cacao",
			from:   transparentAddr.String(),
			to:     cacaoAddr.String(), // swap to this
			asset:  common.ZECAsset,
			amount: 100,
			memo:   fmt.Sprintf("=:c:%s", cacaoAddr),
		},
		{
			name:   "2. swap from cacao to transparent",
			asset:  common.BaseNative,
			to:     transparentAddr.String(), // swap to this
			amount: 100,
			memo:   fmt.Sprintf("=:z:%s", transparentAddr),
		},
		{
			name:   "3. swap from sapling to cacao",
			from:   zec.RegtestNetParams.ShieldedSourceMarkerAddress,
			to:     cacaoAddr.String(), // swap to this
			asset:  common.ZECAsset,
			amount: 100,
			memo:   fmt.Sprintf("=:c:%s", cacaoAddr),
		},
		{
			name:   "4. swap from sapling to transparent - should fail - no refund",
			from:   zec.RegtestNetParams.ShieldedSourceMarkerAddress,
			to:     "", // unused
			asset:  common.ZECAsset,
			amount: 100,
			memo:   fmt.Sprintf("=:z:%s", transparentAddr),
			fail:   true,
			refund: false,
			err:    "can't refund ZEC from shielded source",
		},
		{
			name:   "5. swap from sapling to transparent - should fail - refund",
			from:   zec.RegtestNetParams.ShieldedSourceMarkerAddress,
			to:     refundAddr.String(), // refund to this
			asset:  common.ZECAsset,
			amount: 100,
			memo:   fmt.Sprintf("=:z:%s/%s", transparentAddr, refundAddr),
			fail:   true,
			refund: true,
			err:    "swap Source and Target cannot be the same",
		},
		{
			name:   "6. swap from sapling to cacao - no destination, no refund address - should fail - no refund",
			from:   zec.RegtestNetParams.ShieldedSourceMarkerAddress,
			to:     "", // unused
			asset:  common.ZECAsset,
			amount: 100,
			memo:   "=:c",
			fail:   true,
			refund: false,
			err:    "can't refund ZEC from shielded source",
		},
		{
			name:   "7. swap from sapling to cacao - no destination, correct refund address - should fail - refund",
			from:   zec.RegtestNetParams.ShieldedSourceMarkerAddress,
			to:     refundAddr.String(), // refund to this
			asset:  common.ZECAsset,
			amount: 100,
			memo:   fmt.Sprintf("=:c:/%s", refundAddr),
			fail:   true,
			refund: true,
			err:    "swap destination address is not the same chain as the target asset",
		},
		{
			name:   "8. swap from sapling to cacao - no destination, marker as refund address - should fail - no refund",
			from:   zec.RegtestNetParams.ShieldedSourceMarkerAddress,
			to:     "", // unused
			asset:  common.ZECAsset,
			amount: 100,
			memo:   fmt.Sprintf("=:c:/%s", zec.RegtestNetParams.ShieldedSourceMarkerAddress),
			fail:   true,
			refund: false,
			err:    "can't refund ZEC from shielded source without a refund address",
		},
		{
			name:   "9. swap from sapling to cacao - correct destination, marker as refund address - should swap even the refund is marker = invalid",
			from:   zec.RegtestNetParams.ShieldedSourceMarkerAddress,
			to:     cacaoAddr.String(), // swap to this
			asset:  common.ZECAsset,
			amount: 100,
			memo:   fmt.Sprintf("=:c:%s/%s", cacaoAddr, zec.RegtestNetParams.ShieldedSourceMarkerAddress),
		},
		{
			name:   "10. swap from sapling to cacao - correct destination, invalid refund address - should swap even the refund is invalid",
			from:   zec.RegtestNetParams.ShieldedSourceMarkerAddress,
			to:     cacaoAddr.String(), // swap to this
			asset:  common.ZECAsset,
			amount: 100,
			memo:   fmt.Sprintf("=:c:%s/blabla", cacaoAddr),
		},
		{
			name:   "11. swap from sapling to transparent - UA refund with transparent component is accepted",
			from:   zec.RegtestNetParams.ShieldedSourceMarkerAddress,
			to:     uaTransparentRefund.String(),
			asset:  common.ZECAsset,
			amount: 100,
			memo:   fmt.Sprintf("=:z:%s/%s", transparentAddr, uaTransparentRefund),
			fail:   true,
			refund: true,
		},
		{
			name:   "12. swap from sapling to transparent - UA refund without transparent component is accepted",
			from:   zec.RegtestNetParams.ShieldedSourceMarkerAddress,
			to:     uaShieldedOnlyRefund.String(),
			asset:  common.ZECAsset,
			amount: 100,
			memo:   fmt.Sprintf("=:z:%s/%s", transparentAddr, uaShieldedOnlyRefund),
			fail:   true,
			refund: true,
			err:    "swap Source and Target cannot be the same",
		},
	}

	for _, tc := range testCases {
		if tc.asset.IsNative() { // deposit
			amt := cosmos.NewUint(tc.amount * common.One * 100)
			coins := common.Coins{common.NewCoin(tc.asset, amt)}
			msg := NewMsgDeposit(coins, tc.memo, s.signer)
			err = s.handleDeposit(msg)
		} else { // tx
			amt := cosmos.NewUint(tc.amount * common.One)
			s.tx.FromAddress, err = common.NewAddress(tc.from, v)
			c.Assert(err, IsNil)
			s.tx.Coins = common.Coins{common.NewCoin(tc.asset, amt)}
			s.tx.Memo = tc.memo
			err = s.processTx()
		}

		// verify the swap result
		if !tc.fail {
			// swap should succeed
			c.Assert(err, IsNil, Commentf(tc.name))

			// verify the swap queue
			var swaps swapItems
			swaps, err = s.fetchQueue()
			c.Assert(err, IsNil)
			c.Assert(swaps, HasLen, 1, Commentf(tc.name))

			// execute the swap
			err = s.queueEndBlock()
			c.Assert(err, IsNil)

			// verify the swap tx out
			c.Assert(s.mockTxOutStore.tois, HasLen, 1, Commentf(tc.name))
			c.Assert(s.mockTxOutStore.tois[0].ToAddress.String(), Equals, tc.to, Commentf(tc.name))
		} else {
			// swap should fail
			c.Assert(err, NotNil, Commentf(tc.name))
			c.Assert(strings.Contains(err.Error(), tc.err), Equals, true, Commentf(tc.name))

			// if refunded, verify the refund tx out
			if tc.refund {
				c.Assert(s.mockTxOutStore.tois, HasLen, 1, Commentf(tc.name))
				c.Assert(s.mockTxOutStore.tois[0].ToAddress.String(), Equals, tc.to, Commentf(tc.name))
			} else {
				c.Assert(s.mockTxOutStore.tois, HasLen, 0, Commentf(tc.name))
			}
		}

		// cleanup
		s.clear()
	}
}
