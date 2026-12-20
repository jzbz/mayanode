//go:build testnet || mocknet
// +build testnet mocknet

package common

import (
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
)

type AddressSuite struct{}

var _ = Suite(&AddressSuite{})

var maxVer semver.Version = semver.MustParse("999.0.0")

func (s *AddressSuite) TestAddress(c *C) {
	// bnb tests
	addr, err := NewAddress("bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6", LatestVersion)
	c.Assert(err, IsNil)
	c.Check(addr.IsEmpty(), Equals, false)
	c.Check(addr.Equals(Address("bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")), Equals, true)
	c.Check(addr.String(), Equals, "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6")
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BNBChain), Equals, MainNet)

	addr, err = NewAddress("tbnb12ymaslcrhnkj0tvmecyuejdvk25k2nnurqjvyp", LatestVersion)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BNBChain), Equals, TestNet)

	// random
	c.Check(err, IsNil)
	_, err = NewAddress("1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6", LatestVersion)
	c.Check(err, NotNil)
	_, err = NewAddress("bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6X", LatestVersion)
	c.Check(err, NotNil)
	_, err = NewAddress("bogus", LatestVersion)
	c.Check(err, NotNil)
	c.Check(Address("").IsEmpty(), Equals, true)
	c.Check(NoAddress.Equals(Address("")), Equals, true)
	_, err = NewAddress("", LatestVersion)
	c.Assert(err, IsNil)

	// maya tests
	addr, err = NewAddress("maya1kljxxccrheghavaw97u78le6yy3sdj7h6jylf9", LatestVersion)
	c.Assert(err, IsNil)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, true)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BASEChain), Equals, MainNet)
	addr, err = NewAddress("tmaya1x6m28lezv00ugcahqv5w2eagrm9396j2gf6zjpd4auytle0w", LatestVersion)
	c.Assert(err, IsNil)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, true)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BASEChain), Equals, TestNet)

	// thor tests
	addr, err = NewAddress("thor1kljxxccrheghavaw97u78le6yy3sdj7h696nl4", LatestVersion)
	c.Assert(err, IsNil)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, true)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, THORChain), Equals, MainNet)
	addr, err = NewAddress("tthor1x6m28lezv00ugcahqv5w2eagrm9396j2gf6zjpd4auf9mv4h", LatestVersion)
	c.Assert(err, IsNil)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, true)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, THORChain), Equals, TestNet)

	// eth tests
	addr, err = NewAddress("0x90f2b1ae50e6018230e90a33f98c7844a0ab635a", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, true)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	// wrong length
	_, err = NewAddress("0x90f2b1ae50e6018230e90a33f98c7844a0ab635aaaaaaaaa", LatestVersion)
	c.Check(err, NotNil)

	// good length but not valid hex string
	_, err = NewAddress("0x90f2b1ae50e6018230e90a33f98c7844a0ab63zz", LatestVersion)
	c.Check(err, NotNil)

	// btc tests
	// mainnet p2pkh
	addr, err = NewAddress("1MirQ9bwyQcGVJPwKUgapu5ouK2E2Ey4gX", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// tesnet p2pkh
	addr, err = NewAddress("mrX9vMRYLfVy1BnZbc5gZjuyaqH3ZW2ZHz", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, TestNet)

	// mainnet p2pkh
	addr, err = NewAddress("12MzCDwodF9G1e7jfwLXfR164RNtx4BRVG", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// mainnet p2sh
	addr, err = NewAddress("3QJmV3qfvL9SuYo34YihAf3sRCW3qSinyC", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// mainnet p2sh 2
	addr, err = NewAddress("3NukJ6fYZJ5Kk8bPjycAnruZkE5Q7UW7i8", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// testnet p2sh
	addr, err = NewAddress("2NBFNJTktNa7GZusGbDbGKRZTxdK9VVez3n", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, TestNet)

	// mainnet p2pk compressed (0x02)
	addr, err = NewAddress("02192d74d0cb94344c9569c2e77901573d8d7903c3ebec3a957724895dca52c6b4", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false) // not payable on Dash (raw pubkey or segwit), rejected from 1.135.0
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// mainnet p2pk compressed (0x03)
	addr, err = NewAddress("03b0bd634234abbb1ba1e986e884185c61cf43e001f9137f23c2c409273eb16e65", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false) // not payable on Dash (raw pubkey or segwit), rejected from 1.135.0
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// mainnet p2pk uncompressed (0x04)
	addr, err = NewAddress("0411db93e1dcdb8a016b49840f8c53bc1eb68a382e97b1482ecad7b148a6909a5cb2"+
		"e0eaddfb84ccf9744464f82e160bfa9b8b64f9d4c03f999b8643f656b412a3", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false) // not payable on Dash (raw pubkey or segwit), rejected from 1.135.0
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// mainnet p2pk hybrid (0x06)
	addr, err = NewAddress("06192d74d0cb94344c9569c2e77901573d8d7903c3ebec3a957724895dca52c6b4"+
		"0d45264838c0bd96852662ce6a847b197376830160c6d2eb5e6a4c44d33f453e", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false) // not payable on Dash (raw pubkey or segwit), rejected from 1.135.0
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// mainnet p2pk hybrid (0x07)
	addr, err = NewAddress("07b0bd634234abbb1ba1e986e884185c61cf43e001f9137f23c2c409273eb16e65"+
		"37a576782eba668a7ef8bd3b3cfb1edb7117ab65129b8a2e681f3c1e0908ef7b", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false) // not payable on Dash (raw pubkey or segwit), rejected from 1.135.0
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// testnet p2pk compressed (0x02)
	addr, err = NewAddress("02192d74d0cb94344c9569c2e77901573d8d7903c3ebec3a957724895dca52c6b4", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false) // not payable on Dash (raw pubkey or segwit), rejected from 1.135.0
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// segwithmainnet p2wpkh v0
	addr, err = NewAddress("BC1QW508D6QEJXTDG4Y5R3ZARVARY0C5XW7KV8F3T4", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false) // not payable on Dash (raw pubkey or segwit), rejected from 1.135.0
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// segwithmainnet p2wsh v0
	addr, err = NewAddress("bc1qrp33g0q5c5txsp9arysrx4k6zdkfs4nce4xj0gdcccefvpysxf3qccfmv3", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false) // not payable on Dash (raw pubkey or segwit), rejected from 1.135.0
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// segwithtestnet p2wpkh v0
	addr, err = NewAddress("tb1qw508d6qejxtdg4y5r3zarvary0c5xw7kxpjzsx", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false) // not payable on Dash (raw pubkey or segwit), rejected from 1.135.0
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, TestNet)

	// segwithtestnet p2wsh witness v0
	addr, err = NewAddress("tb1qqqqqp399et2xygdj5xreqhjjvcmzhxw4aywxecjdzew6hylgvsesrxh6hy", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false) // not payable on Dash (raw pubkey or segwit), rejected from 1.135.0
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, TestNet)

	// segwithmainnet witness v1 (BIP-173 vector: 40-byte v1 program with a bech32
	// checksum). btcutil, and so the BTC signer, cannot decode it; rejected from 1.135.0.
	addr, err = NewAddress("bc1pw508d6qejxtdg4y5r3zarvary0c5xw7kw508d6qejxtdg4y5r3zarvary0c5xw7k7grplx", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// segwithmainnet p2tr v1
	// addr, err = NewAddress("bc1ppgj0l0jng3s2t54h5tckjxjdv4zkzpcwfdd4u7vhp63dgml96hds9eyvn6", LatestVersion)
	// TODO: Change to IsNil after hard fork (together with go.mod btcutil hard fork TODO), and uncomment the below.
	// c.Check(err, NotNil)
	// c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	// c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	// c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	// c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	// c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	// c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	// c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	// c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	// c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)

	// segwithmainnet witness v16: unsupported witness version for btcutil, and so
	// for the BTC signer; rejected from 1.135.0.
	addr, err = NewAddress("BC1SW50QA3JX3S", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MainNet)
	addr, err = NewAddress("bcrt1qqqnde7kqe5sf96j6zf8jpzwr44dh4gkd3ehaqh", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false) // not payable on Dash (raw pubkey or segwit), rejected from 1.135.0
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, BTCChain), Equals, MockNet)

	// segwithinvalid hrp bech32 succeed but IsChain fails
	addr, err = NewAddress("tc1qw508d6qejxtdg4y5r3zarvary0c5xw7kg3g4ty", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)

	addr, err = NewAddress("XnaAwMFdebTu1W51q59zf2dzAT3MQRoWSB", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, true)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, DASHChain), Equals, MainNet)

	addr, err = NewAddress("yYCmxJL5697yMEzZPvUPh44LSjXitgWyBc", LatestVersion)
	c.Check(err, IsNil)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, true)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, DASHChain), Equals, TestNet)

	// kuji tests
	addr, err = NewAddress("kujira1jq7n8p38p33cazfd5dqrlq2s580fd9cy5m4j3y", LatestVersion)
	c.Assert(err, IsNil)
	c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
	c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
	c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
	c.Check(addr.IsChain(XRDChain, maxVer), Equals, false)
	c.Check(addr.IsChain(KUJIChain, maxVer), Equals, true)
	c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
	c.Check(addr.GetNetwork(maxVer, KUJIChain), Equals, CurrentChainNetwork)

	// radix tests
	validRadixMainnetAddresses := []string{
		"account_loc169nfm5ejkxymcq8ggf894k4n7y6r7344793493uxth5pg7al5nzxt8",
		"loc169nfm5ejkxymcq8ggf894k4n7y6r7344793493uxth5pg7al5nzxt8",
		"169nfm5ejkxymcq8ggf894k4n7y6r7344793493uxth5pg7al5nzxt8",
		"69nfm5ejkxymcq8ggf894k4n7y6r7344793493uxth5pg7al5nzxt8",
	}
	for _, addrStr := range validRadixMainnetAddresses {
		addr, err = NewAddress(addrStr, LatestVersion)
		c.Assert(err, IsNil)
		c.Check(addr.IsChain(THORChain, maxVer), Equals, false)
		c.Check(addr.IsChain(BASEChain, maxVer), Equals, false)
		c.Check(addr.IsChain(BNBChain, maxVer), Equals, false)
		c.Check(addr.IsChain(ETHChain, maxVer), Equals, false)
		c.Check(addr.IsChain(BTCChain, maxVer), Equals, false)
		c.Check(addr.IsChain(DASHChain, maxVer), Equals, false)
		c.Check(addr.IsChain(KUJIChain, maxVer), Equals, false)
		c.Check(addr.IsChain(ZECChain, maxVer), Equals, false)
		c.Check(addr.IsChain(XRDChain, maxVer), Equals, true)
		c.Check(addr.GetNetwork(maxVer, XRDChain), Equals, MockNet)
	}
	addr, err = NewAddress("account_loc169nfm5ejkxymcq8ggf894k4n7y6r7344793493uxth5pg7al5nzxt8", LatestVersion)
	c.Assert(err, IsNil)
	c.Check(addr.GetChain(LatestVersion), Equals, XRDChain)
	c.Check(addr.AbbreviatedString(LatestVersion), Equals, "69nfm5ejkxymcq8ggf894k4n7y6r7344793493uxth5pg7al5nzxt8")

	// zcash tests
	type addrTest struct {
		addr      string
		supported bool
		valid     bool
		desc      string
	}
	zcashAddresses := []addrTest{
		// TEX Address
		{"tex1s2rt77ggv6q989lr49rkgzmh5slsksa9khdgte", true, false, "mainnet TEX supported"},       // mainnet
		{"texregtest1syxf0pmzxlp0s6dx43fdtw5t67cmdzun9290lw", true, true, "regtest TEX supported"}, // regtest

		// zcash mainnet/regtest transparent addresses
		{"tmPqRmAf3fPtBBCbHigHbXCt4dP9B9LA5ua", true, true, "transparent t1"},
		{"t2HifwjUj9uyxr9bknR8LFuQbc98c3vkXtu", true, true, "transparent t3"},
		{"tmH5S6sCj6rEc1DFCc9jX3zn2VTtwwVE4dS", true, true, "transparent duplicate"},
		{"tmGn7qKhnpbnwZPsaPt9XXAQz1Q3HAUCrwh", true, true, "transparent alt"},

		// Unified Address with transparent component
		{"uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04", true, true, "unified w/transparent+sapling"},
		// {
		//   "orchard": "uregtest1msgcwq4uy6ev97tx5yt8fzjmphr03cgm3xwj20zqs4xlcd8kua8ux4y0lce4j80tq6xydy7jczyxasek27m6ehtprqcqnzf7s5qk3sqf",
		//   "sapling": "zregtestsapling1n8cv8ef3gq6avyvtpg9erspwewx5va374f6x0vr2hr6u3klrl9ammd3ldrmswxr7z5usud9cz4q",
		//   "p2pkh": "tmW8vdHND198SPheYfb3c8PAQSJsSLBNEP4"
		// }
		{"uregtest1hyj2drnehygun73nk86rtt3z2j27z22kxtc7slrjmhv8ghcrujd444hcrq6alhmwdfxa68uchymue70899vgazhhx5h890mvufm43uj0ejxvc22zu8hume429fqv9eus4q228869jmdy5jpx4untlu66wyh8mtnj5c39cu7k8kz6nr36nl72jhm922j4086n85gf9l0p04mcvqsnnyl", true, true, "unified w/transparent+orchard"},
		// {
		// "orchard": "uregtest1wsj8zmeh70k93v48khd6vym7zqd53wjpkeu36wlaft9ayzpkgqfpa5ec3k3dsw4373dhw0wwn70l2sq8q60saeqdd47f4xudxuh3q8uv",
		// "sapling": "zregtestsapling122w4svkkfes5xr755mz593mytnv0hnz8hmq0sfaddfsqay0qs6yhn3ap8x7pvl5clmv4jxx7trr",
		// "p2pkh": "tmKR3z9M3FzbNdSXrLSV43FQ1mtWAFvY9T8"
		// }

		// Sapling Shielded Address
		{"zregtestsapling18wz9q62v2t872a0dt70xtrfrk06hpa8a8kgej4hs7xsazk86u9er3xlkzkkmc9llx2zvz85l232", true, true, "sapling shielded"},
		{"zregtestsapling1y4hqt7t04wgexam3gkpuadd24hmher52n6hnjt4xxpgehv67z7eyn434mu5pse7fls2u6u9z2z9", true, true, "sapling shielded #2"},
		{"zregtestsapling1pd6lvfn68meaxda353na8vq30vsxppps7wgsualz6whwcjptgnt6ljftvp4w3q2rn9a9v6kk6zk", true, true, "sapling shielded #3"},
		{"zregtestsapling1weyf5psjm58zlxugp5gt6gn3c7g20x4h4aqvufcyt50fk3g60wj2w2cx29ukw8mmsf0p7glcpvk", true, true, "sapling shielded #4"},

		// Invalid Addresses:
		// Transparent Address
		{"tmPqRm123fPtBBCbHigHbXCt4dP9B9LA5ua", false, false, "invalid transparent"},
		{"t2HifwjUj123xr9bknR8LFuQbc98c3vkXtu", false, false, "invalid transparent #2"},
		{"tmH5S6sCj6rEc1DFCc1233zn2VTtwwVE4dS", false, false, "invalid transparent #3"},
		{"t2HifwjUj9uyxr9bknR8LFuQbc98c3v412344u", false, false, "invalid transparent #4"},
		// Unified Address
		{"uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9r123da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04", false, false, "invalid unified checksum"},
		{"uregtest1hyj2drnehygun73nk86rtt3z2j27z22kxtc7slrjmhv8ghcrujd444hcrq6alh123fxa68uchymue70899vgazhhx5h890mvufm43uj0ejxvc22zu8hume429fqv9eus4q228869jmdy5jpx4untlu66wyh8mtnj5c39cu7k8kz6nr36nl72jhm922j4086n85gf9l0p04mcvqsnnyl", false, false, "invalid unified checksum #2"},
		// Sapling Shielded Address
		{"zregtestsapling18wz9q62v2t872a0dt70xtrfrk06hpa8a8kgej4hs7xsazk86u9er123kzkkmc9llx2zvz85l232", false, false, "invalid sapling"},
		{"zregtestsapling1y4hqt7t04wgexam3gkpuadd24hmher52n6hnjt4xxpgehv67z7eyn434mu5pse7fls2u6u9z2z9123", false, false, "invalid sapling #2"},
		// Malformed unified address (unified HRP but bech32 encoding instead of bech32m)
		{"uregtest1qq2828nkaqver9k52j2pc3w3kw3j8u2r80tq6vph67", false, false, "malformed bech32 unified"},
	}

	for _, addrForTest := range zcashAddresses {
		c.Check(zec.ValidateAddress(addrForTest.addr, zec.NetworkRegtest, LatestVersion) == nil, Equals, addrForTest.valid, Commentf(addrForTest.desc))

		addr, err = NewAddress(addrForTest.addr, LatestVersion)
		if addrForTest.supported /* && addrForTest.valid*/ {
			c.Assert(err, IsNil, Commentf(addrForTest.desc))
			c.Check(addr.IsChain(BTCChain, maxVer), Equals, false, Commentf(addrForTest.desc))
			c.Check(addr.IsChain(ETHChain, maxVer), Equals, false, Commentf(addrForTest.desc))
			c.Check(addr.IsChain(BNBChain, maxVer), Equals, false, Commentf(addrForTest.desc))
			c.Check(addr.IsChain(THORChain, maxVer), Equals, false, Commentf(addrForTest.desc))
			c.Check(addr.IsChain(BASEChain, maxVer), Equals, false, Commentf(addrForTest.desc))
			c.Check(addr.IsChain(DASHChain, maxVer), Equals, false, Commentf(addrForTest.desc))
			c.Check(addr.IsChain(XRDChain, maxVer), Equals, false, Commentf(addrForTest.desc))
			c.Check(addr.IsChain(ZECChain, maxVer), Equals, true, Commentf(addrForTest.desc))
		} else {
			c.Assert(err, NotNil, Commentf(addrForTest.desc))
		}
	}
}

func (s *AddressSuite) TestTEXIsInvalidInPreTexZecNew(c *C) {
	v126 := semver.MustParse("1.126.0") // feat/tex-zec-new : v-1
	c.Check(zec.ValidateAddress("tex1s2rt77ggv6q989lr49rkgzmh5slsksa9khdgte", zec.NetworkMain, v126), NotNil)
	c.Check(zec.ValidateAddress("texregtest1syxf0pmzxlp0s6dx43fdtw5t67cmdzun9290lw", zec.NetworkRegtest, v126), NotNil)
}

func (s *AddressSuite) TestZcashAddressTypeChecking(c *C) {
	// Test cases for transparent and shielded address checking
	testCases := []struct {
		addr          string
		isTransparent bool
		isShielded    bool
		desc          string
	}{
		// Transparent addresses
		{"tmPqRmAf3fPtBBCbHigHbXCt4dP9B9LA5ua", true, false, "t1 transparent"},
		{"t2HifwjUj9uyxr9bknR8LFuQbc98c3vkXtu", true, false, "t3 transparent"},

		// Sapling shielded addresses
		{"zregtestsapling18wz9q62v2t872a0dt70xtrfrk06hpa8a8kgej4hs7xsazk86u9er3xlkzkkmc9llx2zvz85l232", false, true, "sapling shielded"},
		{"zregtestsapling1y4hqt7t04wgexam3gkpuadd24hmher52n6hnjt4xxpgehv67z7eyn434mu5pse7fls2u6u9z2z9", false, true, "sapling shielded"},

		// Unified addresses with transparent component (these should be considered shielded since they can receive shielded funds)
		{"uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04", true, true, "unified with transparent+sapling"},
		{"uregtest1hyj2drnehygun73nk86rtt3z2j27z22kxtc7slrjmhv8ghcrujd444hcrq6alhmwdfxa68uchymue70899vgazhhx5h890mvufm43uj0ejxvc22zu8hume429fqv9eus4q228869jmdy5jpx4untlu66wyh8mtnj5c39cu7k8kz6nr36nl72jhm922j4086n85gf9l0p04mcvqsnnyl", true, true, "unified with transparent+orchard"},

		// Unified addresses without transparent component
		{"uregtest1yza8lfdp5l0gfek92x8kjztdg2a385re8kvx80apfwy6ymy77xjx2gwf0f8llgpdmhrk4tvkzw6du9mmz6lvrufaw0r6f66wys5grjq0", false, true, "unified with Sapling only"},
		{"uregtest1ghp4jrl7v53pxpcjgd3vqnujsefxcn4j5qh7g2zhws6ml2jd7dav635hn4fzspyg9ndg2tsy2yq033v3xzpz9y6z4pd28gh0qs0xfttt", false, true, "unified with Orchard only"},

		// Invalid addresses
		{"invalid-address", false, false, "invalid address"},
		{"", false, false, "empty address"},

		// Non-ZEC addresses should not be transparent or shielded ZEC addresses
		{"bc1qpjult34k9spjfym8hss2jrwjgf0xjf40ze0pp8", false, false, "bitcoin bech32"},
		{"0x71C7656EC7ab88b098defB751B7401B5f6d8976F", false, false, "ethereum address"},
	}

	for _, tc := range testCases {
		addr := Address(tc.addr)
		isTransparent := addr.IsOrHasTransparentZcashAddress(LatestVersion)
		isShielded := addr.IsShieldedZcashAddress()
		c.Check(isTransparent, Equals, tc.isTransparent, Commentf("IsOrHasTransparentZcashAddress(%s) - %s", tc.addr, tc.desc))
		c.Check(isShielded, Equals, tc.isShielded, Commentf("IsShieldedZcashAddress(%s) - %s", tc.addr, tc.desc))
	}
}

func (s *AddressSuite) TestZcashAddressSupportByVersion(c *C) {
	// Validate behaviour across the historical gating changes.
	v127 := semver.MustParse("1.127.0")
	v125 := semver.MustParse("1.125.0")
	v124 := semver.MustParse("1.124.0")

	testCases := []struct {
		addr        string
		description string
		expectV127  bool
		expectV125  bool
		expectV124  bool
	}{
		// Transparent addresses - supported in every version.
		{"tmPqRmAf3fPtBBCbHigHbXCt4dP9B9LA5ua", "transparent t1 address", true, true, true},
		{"t2HifwjUj9uyxr9bknR8LFuQbc98c3vkXtu", "transparent t3 address", true, true, true},

		// Pure shielded addresses - allowed again in v1.127+, rejected in v1.125, accepted pre-fix.
		{"zregtestsapling18wz9q62v2t872a0dt70xtrfrk06hpa8a8kgej4hs7xsazk86u9er3xlkzkkmc9llx2zvz85l232", "sapling shielded", true, false, true},
		{"zregtestsapling1y4hqt7t04wgexam3gkpuadd24hmher52n6hnjt4xxpgehv67z7eyn434mu5pse7fls2u6u9z2z9", "sapling shielded #2", true, false, true},

		// Unified addresses WITH transparent component - always supported.
		{"uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04", "unified transparent+sapling", true, true, true},
		{"uregtest1hyj2drnehygun73nk86rtt3z2j27z22kxtc7slrjmhv8ghcrujd444hcrq6alhmwdfxa68uchymue70899vgazhhx5h890mvufm43uj0ejxvc22zu8hume429fqv9eus4q228869jmdy5jpx4untlu66wyh8mtnj5c39cu7k8kz6nr36nl72jhm922j4086n85gf9l0p04mcvqsnnyl", "unified transparent+orchard", true, true, true},

		// Unified addresses WITHOUT transparent component - allowed again v1.127+, rejected in v1.125, accepted pre-fix.
		{"uregtest1yza8lfdp5l0gfek92x8kjztdg2a385re8kvx80apfwy6ymy77xjx2gwf0f8llgpdmhrk4tvkzw6du9mmz6lvrufaw0r6f66wys5grjq0", "sapling-only UA", true, false, true},
		{"uregtest1ghp4jrl7v53pxpcjgd3vqnujsefxcn4j5qh7g2zhws6ml2jd7dav635hn4fzspyg9ndg2tsy2yq033v3xzpz9y6z4pd28gh0qs0xfttt", "orchard-only UA", true, false, true},

		// Invalid addresses remain rejected.
		{"invalid-address", "invalid address", false, false, false},
	}

	for _, tc := range testCases {
		addr := Address(tc.addr)

		c.Check(addr.IsChain(ZECChain, v127), Equals, tc.expectV127, Commentf("IsChain(ZECChain, v1.127.0) for %s - %s", tc.addr, tc.description))
		c.Check(addr.IsChain(ZECChain, v125), Equals, tc.expectV125, Commentf("IsChain(ZECChain, v1.125.0) for %s - %s", tc.addr, tc.description))
		c.Check(addr.IsChain(ZECChain, v124), Equals, tc.expectV124, Commentf("IsChain(ZECChain, v1.124.0) for %s - %s", tc.addr, tc.description))
	}
}

func (s *AddressSuite) TestRegtestAddress(c *C) {
	// Orchard-only UA: rejected from v1.131.0 — ZIP 2006 (NU6.3/Ironwood) makes
	// the Orchard pool spend-only, so this destination could never be paid. The
	// gate is 1.131.0 (not 1.130.0, the network version live during rollout) so
	// the reject flips at the coordinated network-version change.
	const orchardOnlyUA = "uregtest1msgcwq4uy6ev97tx5yt8fzjmphr03cgm3xwj20zqs4xlcd8kua8ux4y0lce4j80tq6xydy7jczyxasek27m6ehtprqcqnzf7s5qk3sqf"
	_, err := NewAddress(orchardOnlyUA, LatestVersion)
	c.Assert(err, NotNil)
	_, err = NewAddress(orchardOnlyUA, semver.MustParse("1.131.0"))
	c.Assert(err, NotNil)

	// Earlier versions keep their historical behavior, including 1.130.0 (the
	// version the network runs while binaries roll to 1.131.0).
	v130 := semver.MustParse("1.130.0")
	addr, err := NewAddress(orchardOnlyUA, v130)
	c.Assert(err, IsNil)
	c.Assert(addr.IsChain(ZECChain, v130), Equals, true)
	c.Assert(addr.IsShieldedZcashAddress(), Equals, true)

	v129 := semver.MustParse("1.129.0")
	addr, err = NewAddress(orchardOnlyUA, v129)
	c.Assert(err, IsNil)
	c.Assert(addr.IsChain(ZECChain, v129), Equals, true)
	c.Assert(addr.IsShieldedZcashAddress(), Equals, true)
}

func (s *AddressSuite) TestNormalizeZcashAddressForOutbound(c *C) {
	// Pre-1.131.0 network version: the historical v127 (orchard-first) order.
	v130 := semver.MustParse("1.130.0")

	// TEX -> transparent (version-independent)
	tex := Address("texregtest1syxf0pmzxlp0s6dx43fdtw5t67cmdzun9290lw")
	normalized := tex.NormalizeZcashAddressForOutbound(LatestVersion)
	c.Assert(strings.HasPrefix(normalized.String(), "tm"), Equals, true)
	c.Assert(tex.NormalizeZcashAddressForOutbound(v130).Equals(normalized), Equals, true)

	// UA with orchard+sapling+transparent -> sapling receiver from 1.131.0.
	// ZIP 2006 (NU6.3/Ironwood): the Orchard pool is spend-only from activation,
	// so outbound normalization prefers Sapling, which stays payable on both
	// sides of the upgrade.
	uaAll := Address("uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04")
	uaAllComps, uaAllErr := zec.DeriveUnifiedAddressComponents(uaAll.String(), zec.NetworkRegtest)
	c.Assert(uaAllErr, IsNil)
	c.Assert(uaAllComps.Sapling, NotNil)
	c.Assert(uaAll.NormalizeZcashAddressForOutbound(LatestVersion).Equals(Address(*uaAllComps.Sapling)), Equals, true)

	// Below 1.131.0 the same UA keeps the orchard-first order every pre-upgrade
	// binary computes, so mixed fleets stay in consensus during rollout.
	c.Assert(uaAllComps.Orchard, NotNil)
	c.Assert(uaAll.NormalizeZcashAddressForOutbound(v130).Equals(Address(*uaAllComps.Orchard)), Equals, true)

	// UA sapling-only -> sapling (derive expected to avoid drift); same in both versions
	uaSapOnly := Address("uregtest1yza8lfdp5l0gfek92x8kjztdg2a385re8kvx80apfwy6ymy77xjx2gwf0f8llgpdmhrk4tvkzw6du9mmz6lvrufaw0r6f66wys5grjq0")
	comps, derr := zec.DeriveUnifiedAddressComponents(uaSapOnly.String(), zec.NetworkRegtest)
	c.Assert(derr, IsNil)
	c.Assert(comps.Sapling, NotNil)
	expectedSapling := Address(*comps.Sapling)
	c.Assert(uaSapOnly.NormalizeZcashAddressForOutbound(LatestVersion).Equals(expectedSapling), Equals, true)
	c.Assert(uaSapOnly.NormalizeZcashAddressForOutbound(v130).Equals(expectedSapling), Equals, true)

	// Transparent -> unchanged
	transparent := Address("tmPqRmAf3fPtBBCbHigHbXCt4dP9B9LA5ua")
	c.Assert(transparent.NormalizeZcashAddressForOutbound(LatestVersion).Equals(transparent), Equals, true)
}

func (s *AddressSuite) TestSproutAddressesRejected(c *C) {
	sproutAddresses := []string{
		"zcU1Cd6zYyZCd2VJF8yKgmzjxdiiU1rgTTjEwoN1CGUWCziPkUTXUjXmX7TMqdMNsTfuiGN1jQoVN4kGxUR4sAPN4XZ7pxb",
		"ztJ1EWLKcGwF7zgqvNwV7VdDA5pBamericas2CqKXGNBh59mNmUqajeZaC2hDMXFdC6PzMZ7FzpxqXsMLbzY9kHMcZTKCKq1",
	}

	for _, addrStr := range sproutAddresses {
		addr, err := NewAddress(addrStr, LatestVersion)
		c.Assert(err, NotNil, Commentf("sprout address %s", addrStr))
		c.Check(addr.IsEmpty(), Equals, true, Commentf("sprout address %s", addrStr))
		c.Check(strings.Contains(err.Error(), "zcash sprout addresses are not supported"), Equals, true)
	}
}

func (s *AddressSuite) TestNormalizeZcashAddressForOutbound_2(c *C) {
	// ZIP 2006 (NU6.3/Ironwood): the Orchard pool is spend-only from activation,
	// so from network version 1.131.0 this UA normalizes to its Sapling receiver
	// instead of the Orchard one.
	ua := Address("uregtest12yrte58vya7tukxkurmhdkw8xht7askqlk0h94kz4mlwx5f0up0wet88larrg9qx0t92dqtkvpxxmavuxyqahhu6n3yjtwdug05g5ntwz7lv00pr35kfs5yu0ggp57f6pvm0y5k0lsqzjunxyvzgkg0yf6kh2xpk5hdxrclymsdl4kmt")
	comps, err := zec.DeriveUnifiedAddressComponents(ua.String(), zec.NetworkRegtest)
	c.Assert(err, IsNil)
	c.Assert(comps.Sapling, NotNil)
	expected := Address(*comps.Sapling)
	c.Assert(ua.NormalizeZcashAddressForOutbound(LatestVersion).Equals(expected), Equals, true)

	// Below 1.131.0 the orchard receiver wins (historical v127 order).
	c.Assert(comps.Orchard, NotNil)
	c.Assert(ua.NormalizeZcashAddressForOutbound(semver.MustParse("1.130.0")).Equals(Address(*comps.Orchard)), Equals, true)
}

func (s *AddressSuite) TestOutboundReceiver(c *C) {
	if CurrentChainNetwork != MockNet {
		c.Skip("ZEC receiver fixtures require mocknet")
	}
	version := semver.MustParse("1.136.0")
	tex := Address("texregtest1syxf0pmzxlp0s6dx43fdtw5t67cmdzun9290lw")
	transparent := Address("tmMUhapTBbPoJbfYBNC69bqzN1meBWhxZ63")
	c.Check(tex.OutboundReceiver(ZECChain, version), Equals, transparent)
	c.Check(transparent.OutboundReceiver(ZECChain, version), Equals, transparent)
	c.Check(Address("invalid").OutboundReceiver(ZECChain, version), Equals, Address("invalid"))
	c.Check(NoAddress.OutboundReceiver(ZECChain, version), Equals, NoAddress)
	for _, chain := range []Chain{SOLChain, TRONChain, BTCChain} {
		c.Check(tex.OutboundReceiver(chain, version), Equals, tex)
	}
}
