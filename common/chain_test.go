package common

import (
	"github.com/blang/semver"
	"github.com/btcsuite/btcd/chaincfg"
	dashchaincfg "gitlab.com/mayachain/dashd-go/chaincfg"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	btypes "gitlab.com/thorchain/binance-sdk/common/types"
	. "gopkg.in/check.v1"
)

type ChainSuite struct{}

var _ = Suite(&ChainSuite{})

func (s ChainSuite) TestChain(c *C) {
	bnbChain, err := NewChain("bnb")
	c.Assert(err, IsNil)
	c.Check(bnbChain.Equals(BNBChain), Equals, true)
	c.Check(bnbChain.IsBNB(), Equals, true)
	c.Check(bnbChain.IsEmpty(), Equals, false)
	c.Check(bnbChain.String(), Equals, "BNB")

	_, err = NewChain("B") // too short
	c.Assert(err, NotNil)

	chains := Chains{"BNB", "BNB", "BTC"}
	c.Check(chains.Has("BTC"), Equals, true)
	c.Check(chains.Has("ETH"), Equals, false)
	uniq := chains.Distinct()
	c.Assert(uniq, HasLen, 2)

	algo := bnbChain.GetSigningAlgo()
	c.Assert(algo, Equals, SigningAlgoSecp256k1)

	c.Assert(BNBChain.GetGasAsset(), Equals, BNBAsset)
	c.Assert(BTCChain.GetGasAsset(), Equals, BTCAsset)
	c.Assert(ETHChain.GetGasAsset(), Equals, ETHAsset)
	c.Assert(DASHChain.GetGasAsset(), Equals, DASHAsset)
	c.Assert(XRDChain.GetGasAsset(), Equals, XRDAsset)
	c.Assert(ZECChain.GetGasAsset(), Equals, ZECAsset)
	c.Assert(EmptyChain.GetGasAsset(), Equals, EmptyAsset)

	c.Assert(BNBChain.AddressPrefix(MockNet), Equals, btypes.TestNetwork.Bech32Prefixes())
	c.Assert(BNBChain.AddressPrefix(TestNet), Equals, btypes.TestNetwork.Bech32Prefixes())
	c.Assert(BNBChain.AddressPrefix(MainNet), Equals, btypes.ProdNetwork.Bech32Prefixes())
	c.Assert(BNBChain.AddressPrefix(StageNet), Equals, btypes.ProdNetwork.Bech32Prefixes())

	c.Assert(BTCChain.AddressPrefix(MockNet), Equals, chaincfg.RegressionNetParams.Bech32HRPSegwit)
	c.Assert(BTCChain.AddressPrefix(TestNet), Equals, chaincfg.TestNet3Params.Bech32HRPSegwit)
	c.Assert(BTCChain.AddressPrefix(MainNet), Equals, chaincfg.MainNetParams.Bech32HRPSegwit)
	c.Assert(BTCAsset.Chain.AddressPrefix(StageNet), Equals, chaincfg.MainNetParams.Bech32HRPSegwit)

	c.Assert(DASHChain.AddressPrefix(MockNet), Equals, dashchaincfg.RegressionNetParams.Bech32HRPSegwit)
	c.Assert(DASHChain.AddressPrefix(TestNet), Equals, dashchaincfg.TestNet3Params.Bech32HRPSegwit)
	c.Assert(DASHChain.AddressPrefix(MainNet), Equals, dashchaincfg.MainNetParams.Bech32HRPSegwit)
	c.Assert(DASHChain.AddressPrefix(StageNet), Equals, dashchaincfg.MainNetParams.Bech32HRPSegwit)

	c.Assert(XRDChain.AddressPrefix(MockNet), Equals, "account_loc")
	c.Assert(XRDChain.AddressPrefix(TestNet), Equals, "account_tdx_22_")
	c.Assert(XRDChain.AddressPrefix(StageNet), Equals, "account_rdx")
	c.Assert(XRDChain.AddressPrefix(MainNet), Equals, "account_rdx")

	c.Assert(ZECChain.AddressPrefix(MockNet), Equals, "tm")
	c.Assert(ZECChain.AddressPrefix(TestNet), Equals, "tm")
	c.Assert(ZECChain.AddressPrefix(MainNet), Equals, "t")
	c.Assert(ZECChain.AddressPrefix(StageNet), Equals, "t")

	c.Assert(ADAChain.AddressPrefix(MockNet), Equals, "addr_test1")
	c.Assert(ADAChain.AddressPrefix(TestNet), Equals, "addr_test1")
	c.Assert(ADAChain.AddressPrefix(MainNet), Equals, "addr1")
	c.Assert(ADAChain.AddressPrefix(StageNet), Equals, "addr1")

	// Test GetGasUnits
	gasUnits, gasRateUnitsPerOne := BTCChain.GetGasUnits()
	c.Assert(gasUnits, Equals, "satsperbyte")
	c.Assert(gasRateUnitsPerOne.String(), Equals, cosmos.NewUint(1e8).String())
	c.Assert(BTCChain.GetGasAssetDecimal(), Equals, int64(cosmos.DefaultCoinDecimals))

	gasUnits, gasRateUnitsPerOne = ARBChain.GetGasUnits()
	c.Assert(gasUnits, Equals, "centigwei")
	c.Assert(gasRateUnitsPerOne.String(), Equals, cosmos.NewUint(1e11).String())
	c.Assert(ARBChain.GetGasAssetDecimal(), Equals, int64(cosmos.DefaultCoinDecimals))

	gasUnits, gasRateUnitsPerOne = XRDChain.GetGasUnits()
	c.Assert(gasUnits, Equals, "attoxrdpercostunit")
	c.Assert(gasRateUnitsPerOne.String(), Equals, cosmos.NewUint(1e18).String())
	c.Assert(XRDChain.GetGasAssetDecimal(), Equals, int64(cosmos.DefaultCoinDecimals))

	gasUnits, gasRateUnitsPerOne = ZECChain.GetGasUnits()
	c.Assert(gasUnits, Equals, "satsperbyte")
	c.Assert(gasRateUnitsPerOne.String(), Equals, cosmos.NewUint(1e8).String())
	c.Assert(ZECChain.GetGasAssetDecimal(), Equals, int64(cosmos.DefaultCoinDecimals))
}

// ZIP 316 Revision 2 encodings of the uregtest177ng… receivers (pinned in
// chain/zec/src/addr.rs), and Orchard + transparent (no Sapling) encodings of
// the same receivers in Revision 0 and Revision 2.
const (
	zecRev2TU = "turegtest1c52r28z24tmqjnj2lnaurve72wu0gf47zuz4e6d294vf6v7wvz7kp6zqhyn9xzy94kljwdz30ljllrmvev3r9y7femw60a4lkkvvcmg0puwkdkcclvqxfsuyxxvc074v68szm0excyhn63nw2vz9zllvv3ql0j5ss70euaeql0lvq8a0u84e5nk62uyc89z5u0uhxtjgt2e9ggks95l"
	zecRev2ZU = "zuregtest1u7r9cawfwhseyp6ygw6a929yex9vdk0ya9mwcsnmd95y4lw47qj7r6nzwd0q37t58j7588mekek2j8l2ss2vsythh703d88rl7agfawl4d9mwum80ejz8hvwufxuwa249np7hzqwz60md6zxs2epp3mjtnfj87zucm4kth6s05t7y5yk"
	zecRev0UA = "uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04"
	zecTAddr  = "tmLqsSEy6cDjcTnRUd3ENKu1wWAckuiVUFx"
	zecOTRev0 = "uregtest1ukvcfgkumc9jxw3079csdr4jrztlx5ckjx6pngz0qzg0cpq22ppg83wfvfvvplkm7t0znj397qxy7ema9q4fsnexj0u7nvch28cz6dmueveakmfv5tsgmw5wl4fs8evvhvm2qmr2an7"
	zecOTRev2 = "turegtest1kp7xnerj6x0fs0vxay7qwu64skv2ev2x8xr8adl888z54yk34zve4tvajr0qkeps6nepfmwju2a2zh7qwq8fx93pazephwwnslsfcugyp55ydx329n7e8nxp3gthwptf4fvsuwqwan4"
)

// From 1.136 a shielded sender (Revision 0 or 2) gets the shielded inbound
// memo limit only when Bifrost reads shielded memos; otherwise the memo must
// fit an OP_RETURN. Before 1.136 the unversioned rules apply.
func (s ChainSuite) TestZECInboundMemoLimitV136(c *C) {
	v135, v136 := semver.MustParse("1.135.0"), semver.MustParse("1.136.0")
	for _, tc := range []struct {
		addr                 string
		before               int
		readable, unreadable int
	}{
		{zecRev0UA, 512, 512, 80},
		{zecRev2TU, 80, 512, 80},
		{zecRev2ZU, 80, 512, 80},
		{zecOTRev0, 512, 512, 80}, // an Orchard sender is shielded
		{zecOTRev2, 80, 512, 80},
		{zecTAddr, 80, 80, 80},
	} {
		src := Address(tc.addr)
		comment := Commentf("%s", tc.addr[:12])
		c.Check(ZECChain.MaxInboundMemoLength(src, v135, true), Equals, tc.before, comment)
		c.Check(ZECChain.MaxInboundMemoLength(src, v135, false), Equals, tc.before, comment)
		c.Check(ZECChain.MaxInboundMemoLength(src, v136, true), Equals, tc.readable, comment)
		c.Check(ZECChain.MaxInboundMemoLength(src, v136, false), Equals, tc.unreadable, comment)
		// The unversioned limit keeps the pre-1.136 rules.
		c.Check(ZECChain.MaxMemoLength(src), Equals, tc.before, comment)
	}
	c.Check(ZECChain.MaxInboundMemoLength(NoAddress, v136, true), Equals, 80)
	// Other chains are unaffected.
	c.Check(BTCChain.MaxInboundMemoLength(Address(zecRev2ZU), v136, true), Equals, BTCChain.MaxMemoLength(Address(zecRev2ZU)))
}
