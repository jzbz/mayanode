package common

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/crypto/codec"
	bchchaincfg "github.com/gcash/bchd/chaincfg"
	"github.com/gcash/bchutil"
	"github.com/tendermint/tendermint/crypto/secp256k1"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

type BCHSuite struct{}

var _ = Suite(&BCHSuite{})

func (s *BCHSuite) SetUpTest(c *C)    { resetChainActivation() }
func (s *BCHSuite) TearDownTest(c *C) { resetChainActivation() }

// cashAddrEncode is an independent CashAddr encoder (spec:
// github.com/bitcoincashorg/bitcoincash.org/blob/master/spec/cashaddr.md). It
// takes an arbitrary version byte, so it can build the token-aware, P2SH32 and
// non-canonical forms bchutil cannot encode.
func cashAddrEncode(prefix string, version byte, hash []byte) string {
	const charset = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"
	payload8 := append([]byte{version}, hash...)
	var payload []byte
	acc, bits := 0, 0
	for _, b := range payload8 {
		acc = acc<<8 | int(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			payload = append(payload, byte(acc>>bits)&0x1f)
		}
	}
	if bits > 0 {
		payload = append(payload, byte(acc<<(5-bits))&0x1f)
	}
	polymod := func(v []byte) uint64 {
		c := uint64(1)
		for _, d := range v {
			c0 := byte(c >> 35)
			c = ((c & 0x07ffffffff) << 5) ^ uint64(d)
			if c0&0x01 != 0 {
				c ^= 0x98f2bc8e61
			}
			if c0&0x02 != 0 {
				c ^= 0x79b76d99e2
			}
			if c0&0x04 != 0 {
				c ^= 0xf33e5fb3c4
			}
			if c0&0x08 != 0 {
				c ^= 0xae2eabe2a8
			}
			if c0&0x10 != 0 {
				c ^= 0x1e4f43e470
			}
		}
		return c ^ 1
	}
	var data []byte
	for i := 0; i < len(prefix); i++ {
		data = append(data, prefix[i]&0x1f)
	}
	data = append(data, 0)
	data = append(data, payload...)
	data = append(data, make([]byte, 8)...)
	mod := polymod(data)
	out := make([]byte, 0, len(payload)+8)
	for _, p := range payload {
		out = append(out, charset[p])
	}
	for i := 0; i < 8; i++ {
		out = append(out, charset[(mod>>uint(5*(7-i)))&0x1f])
	}
	return string(out)
}

var bchTestHash, _ = hex.DecodeString("93ce48570b55c42c2af816aeaba06cfee1224fae")

func bchMainNet() ChainNetwork {
	if CurrentChainNetwork == StageNet {
		return StageNet
	}
	return MainNet
}

// bchCurrentPrefix is the CashAddr prefix of the BCH network the current
// network signs on, as the BCH signer maps it.
func bchCurrentPrefix() string {
	switch CurrentChainNetwork {
	case MockNet:
		return "bchreg"
	case TestNet:
		return "bchtest"
	default: // MainNet, StageNet
		return "bitcoincash"
	}
}

func (s *BCHSuite) TestCashAddrEncoderMatchesBCHUtil(c *C) {
	addr, err := bchutil.NewAddressPubKeyHash(bchTestHash, &bchchaincfg.MainNetParams)
	c.Assert(err, IsNil)
	c.Check(cashAddrEncode("bitcoincash", 0x00, bchTestHash), Equals, addr.String())
	c.Check(addr.String(), Equals, "qzfuujzhpd2ugtp2lqt2a2aqdnlwzgj04cswjhml4x")
}

// Every network's CashAddr parses and has its network, but only one of the
// BCH network the current network signs on is a BCH address: the signer
// cannot pay one of another network.
func (s *BCHSuite) TestBCHAddressAccepted(c *C) {
	for _, tc := range []struct {
		addr    string
		prefix  string
		network ChainNetwork
	}{
		{cashAddrEncode("bitcoincash", 0x00, bchTestHash), "bitcoincash", bchMainNet()}, // P2PKH
		{cashAddrEncode("bitcoincash", 0x08, bchTestHash), "bitcoincash", bchMainNet()}, // P2SH
		{cashAddrEncode("bchtest", 0x00, bchTestHash), "bchtest", TestNet},
		{cashAddrEncode("bchtest", 0x08, bchTestHash), "bchtest", TestNet},
		{cashAddrEncode("bchreg", 0x00, bchTestHash), "bchreg", MockNet},
		{cashAddrEncode("bchreg", 0x08, bchTestHash), "bchreg", MockNet},
		{"qq0y8fmkq48rt3z5dlkv87ged93ranf2ggkuz9gfl8", "bchtest", TestNet},
	} {
		comment := Commentf("%s", tc.addr)
		current := tc.prefix == bchCurrentPrefix()
		addr, err := NewAddress(tc.addr, LatestVersion)
		c.Assert(err, IsNil, comment)
		c.Check(addr.String(), Equals, tc.addr, comment)
		c.Check(addr.IsChain(BCHChain, LatestVersion), Equals, current, comment)
		if current {
			c.Check(addr.GetChain(LatestVersion), Equals, BCHChain, comment)
		} else {
			c.Check(addr.GetChain(LatestVersion), Equals, EmptyChain, comment)
		}
		c.Check(addr.GetNetwork(LatestVersion, BCHChain), Equals, tc.network, comment)
		for _, other := range []Chain{BTCChain, DASHChain, ETHChain, BASEChain, THORChain, ZECChain, XRDChain, ADAChain, KUJIChain, BNBChain} {
			c.Check(addr.IsChain(other, LatestVersion), Equals, false, Commentf("%s %s", tc.addr, other))
		}

		// all upper case is valid CashAddr and is stored lower case
		upper, err := NewAddress(strings.ToUpper(tc.addr), LatestVersion)
		c.Assert(err, IsNil, comment)
		c.Check(upper.String(), Equals, tc.addr, comment)
		c.Check(Address(strings.ToUpper(tc.addr)).IsChain(BCHChain, LatestVersion), Equals, current, comment)
	}
}

// On mocknet BCH signs on regtest: a mainnet or testnet CashAddr (a refund
// address, a MAYAName alias) is not a BCH address, as the signer could not
// pay it and the outbound would stay in the queue.
func (s *BCHSuite) TestBCHAddressOtherNetworkMocknet(c *C) {
	if CurrentChainNetwork != MockNet {
		c.Skip("mocknet only")
	}
	for _, prefix := range []string{"bitcoincash", "bchtest"} {
		for _, version := range []byte{0x00, 0x08} {
			addr := Address(cashAddrEncode(prefix, version, bchTestHash))
			c.Check(addr.IsChain(BCHChain, LatestVersion), Equals, false, Commentf("%s", addr))
			c.Check(addr.IsChain(BCHChain, semver.MustParse("1.136.0")), Equals, false, Commentf("%s", addr))
		}
	}
	reg := Address(cashAddrEncode("bchreg", 0x00, bchTestHash))
	c.Check(reg.IsChain(BCHChain, LatestVersion), Equals, true)
}

func (s *BCHSuite) TestBCHAddressRejected(c *C) {
	main := cashAddrEncode("bitcoincash", 0x00, bchTestHash)
	legacyP2PKH, err := bchutil.NewLegacyAddressPubKeyHash(bchTestHash, &bchchaincfg.MainNetParams)
	c.Assert(err, IsNil)
	legacyP2SH, err := bchutil.NewLegacyAddressScriptHashFromHash(bchTestHash, &bchchaincfg.MainNetParams)
	c.Assert(err, IsNil)
	legacyTestnet, err := bchutil.NewLegacyAddressPubKeyHash(bchTestHash, &bchchaincfg.TestNet3Params)
	c.Assert(err, IsNil)
	hash32 := append(append([]byte{}, bchTestHash...), bchTestHash[:12]...)
	mixed := strings.ToUpper(main[:10]) + main[10:]

	for _, tc := range []struct {
		name string
		addr string
		// newAddressOK: still accepted by NewAddress as another chain's address
		newAddressOK bool
	}{
		{"legacy P2PKH (same bytes as BTC)", legacyP2PKH.String(), true},
		{"legacy P2SH (same bytes as BTC)", legacyP2SH.String(), true},
		{"legacy testnet P2PKH", legacyTestnet.String(), true},
		{"prefixed", "bitcoincash:" + main, false},
		{"prefixed upper", "BITCOINCASH:" + strings.ToUpper(main), false},
		{"mixed case", mixed, false},
		{"token-aware P2PKH (z)", cashAddrEncode("bitcoincash", 0x10, bchTestHash), false},
		{"token-aware P2SH (r)", cashAddrEncode("bitcoincash", 0x18, bchTestHash), false},
		{"P2SH32", cashAddrEncode("bitcoincash", 0x0b, hash32), false},
		{"non-canonical size bits", cashAddrEncode("bitcoincash", 0x01, bchTestHash), false},
		{"unknown type", cashAddrEncode("bitcoincash", 0x20, bchTestHash), false},
		{"bad checksum", main[:len(main)-1] + "q", false},
		{"simnet prefix", cashAddrEncode("bchsim", 0x00, bchTestHash), false},
		// a raw public key decodes as a BTC address (pre-existing), never as BCH
		{"compressed pubkey hex", "02b4632d08485ff1df2db55b9dafd23347d1c47a457072a1e87be26896549a8737", true},
	} {
		comment := Commentf("%s: %s", tc.name, tc.addr)
		c.Check(Address(tc.addr).IsChain(BCHChain, LatestVersion), Equals, false, comment)
		addr, err := NewAddress(tc.addr, LatestVersion)
		if tc.newAddressOK {
			c.Check(err, IsNil, comment)
			c.Check(addr.GetChain(LatestVersion), Not(Equals), BCHChain, comment)
		} else {
			c.Check(err, NotNil, comment)
		}
	}

	// Legacy BCH is byte-identical to BTC legacy: it is a BTC address only.
	legacy := Address(legacyP2PKH.String())
	c.Check(legacy.IsChain(BTCChain, LatestVersion), Equals, true)
	c.Check(legacy.GetChain(LatestVersion), Equals, BTCChain)

	c.Check(NoAddress.IsChain(BCHChain, LatestVersion), Equals, false)
}

// Older address functions keep treating BCH as an unknown chain, so replay of
// pre-1.136 blocks is unchanged.
func (s *BCHSuite) TestBCHOlderVersionsUnchanged(c *C) {
	main := cashAddrEncode("bitcoincash", 0x00, bchTestHash)
	v135 := semver.MustParse("1.135.0")
	_, err := NewAddress(main, v135)
	c.Check(err, NotNil)
	c.Check(Address("anything").IsChain(BCHChain, v135), Equals, true)
	c.Check(Address(main).GetChain(v135), Equals, EmptyChain)
	c.Check(Address(main).GetNetwork(v135, BCHChain), Equals, CurrentChainNetwork)
}

func (s *BCHSuite) TestBCHPubKeyGetAddress(c *C) {
	expected := map[ChainNetwork]string{
		MainNet:  "qzfuujzhpd2ugtp2lqt2a2aqdnlwzgj04cswjhml4x",
		StageNet: "qzfuujzhpd2ugtp2lqt2a2aqdnlwzgj04cswjhml4x",
		TestNet:  "qzfuujzhpd2ugtp2lqt2a2aqdnlwzgj04c5uksegj6",
		MockNet:  "qzfuujzhpd2ugtp2lqt2a2aqdnlwzgj04cwqq36m3u",
	}
	privB, _ := hex.DecodeString("ef235aacf90d9f4aadd8c92e4b2562e1d9eb97f0df9ba3b508258739cb013db2")
	tmp, err := codec.FromTmPubKeyInterface(secp256k1.PrivKey(privB).PubKey())
	c.Assert(err, IsNil)
	pubBech32, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeAccPub, tmp)
	c.Assert(err, IsNil)
	pk, err := NewPubKey(pubBech32)
	c.Assert(err, IsNil)

	addr, err := pk.GetAddress(BCHChain)
	c.Assert(err, IsNil)
	c.Check(addr.String(), Equals, expected[CurrentChainNetwork])
	c.Check(addr.IsChain(BCHChain, LatestVersion), Equals, true)

	// same key, same hash160 as the BTC P2WPKH vault, different encoding
	btcAddr, err := pk.GetAddress(BTCChain)
	c.Assert(err, IsNil)
	c.Check(btcAddr.Equals(addr), Equals, false)
	decoded, err := bchutil.DecodeAddress(addr.String(), &bchchaincfg.MainNetParams)
	if CurrentChainNetwork == MockNet {
		decoded, err = bchutil.DecodeAddress(addr.String(), &bchchaincfg.RegressionNetParams)
	} else if CurrentChainNetwork == TestNet {
		decoded, err = bchutil.DecodeAddress(addr.String(), &bchchaincfg.TestNet3Params)
	}
	c.Assert(err, IsNil)
	_, isP2PKH := decoded.(*bchutil.AddressPubKeyHash)
	c.Check(isP2PKH, Equals, true)
	c.Check(hex.EncodeToString(decoded.ScriptAddress()), Equals, hex.EncodeToString(bchTestHash))
}

func (s *BCHSuite) TestBCHChainPredicates(c *C) {
	c.Check(BCHChain.GetGasAsset(), Equals, BCHAsset)
	units, perOne := BCHChain.GetGasUnits()
	c.Check(units, Equals, "satsperbyte")
	c.Check(perOne.Uint64(), Equals, uint64(1e8))
	c.Check(BCHChain.GetGasAssetDecimal(), Equals, int64(8))
	c.Check(BCHChain.DustThreshold().Uint64(), Equals, uint64(10_000))
	c.Check(BCHChain.MaxMemoLength(NoAddress), Equals, 220)
	c.Check(BCHChain.DefaultCoinbase(), Equals, 3.125)
	c.Check(BCHChain.ApproximateBlockMilliseconds(), Equals, int64(600_000))
	c.Check(BCHChain.IsUTXO(), Equals, true)
	c.Check(BCHChain.IsEVM(), Equals, false)
	c.Check(BCHChain.GetSigningAlgo(), Equals, SigningAlgoSecp256k1)
	c.Check(BCHChain.InboundNotes(), Not(Equals), "")
	c.Check(AllChains.Has(BCHChain), Equals, true)
	c.Check(BCHAsset.ShortCode(), Equals, "") // "c" is CACAO on MAYAChain
	c.Check(BCHAsset.IsGasAsset(), Equals, true)

	asset, err := NewAsset("bch.bch")
	c.Assert(err, IsNil)
	c.Check(asset.Equals(BCHAsset), Equals, true)
	c.Check(asset.String(), Equals, "BCH.BCH")
}

// TestBCHActivationRule: while the network is below 1.136.0 every predicate
// returns for BCH exactly what it returns for an unknown chain, as a binary
// without BCH does (docs/newchain.md, "Chain activation").
func (s *BCHSuite) TestBCHActivationRule(c *C) {
	EnableChainActivation()
	SetNetworkVersion(semver.MustParse("1.135.0"))
	c.Assert(BCHChain.IsActivated(), Equals, false)

	unknown := Chain("ZZZ")
	pk, err := NewRandomPubKeyForChain(BTCChain)
	c.Assert(err, IsNil)
	cashAddr := cashAddrEncode(bchCurrentPrefix(), 0x00, bchTestHash)
	legacy, _ := bchutil.NewLegacyAddressPubKeyHash(bchTestHash, &bchchaincfg.MainNetParams)
	addrs := []Address{Address(cashAddr), Address(strings.ToUpper(cashAddr)), Address(legacy.String()), "bogus", NoAddress}

	check := func(name string, got, want interface{}) {
		c.Check(got, DeepEquals, want, Commentf("%s", name))
	}
	check("GetGasAsset", BCHChain.GetGasAsset(), unknown.GetGasAsset())
	u1, p1 := BCHChain.GetGasUnits()
	u2, p2 := unknown.GetGasUnits()
	check("GetGasUnits", u1, u2)
	check("GetGasUnits per one", p1.String(), p2.String())
	check("GetGasAssetDecimal", BCHChain.GetGasAssetDecimal(), unknown.GetGasAssetDecimal())
	check("GetSigningAlgo", BCHChain.GetSigningAlgo(), unknown.GetSigningAlgo())
	check("DustThreshold", BCHChain.DustThreshold().String(), unknown.DustThreshold().String())
	for _, a := range addrs {
		check("MaxMemoLength", BCHChain.MaxMemoLength(a), unknown.MaxMemoLength(a))
	}
	check("MaxMemoLength is the 1.135 default", BCHChain.MaxMemoLength(NoAddress), constants.MaxMayaMemoSize)
	check("DefaultCoinbase", BCHChain.DefaultCoinbase(), unknown.DefaultCoinbase())
	check("ApproximateBlockMilliseconds", BCHChain.ApproximateBlockMilliseconds(), unknown.ApproximateBlockMilliseconds())
	check("InboundNotes", BCHChain.InboundNotes(), unknown.InboundNotes())
	check("IsEVM", BCHChain.IsEVM(), unknown.IsEVM())
	check("IsUTXO", BCHChain.IsUTXO(), unknown.IsUTXO())
	for _, n := range []ChainNetwork{MainNet, StageNet, TestNet, MockNet} {
		check("AddressPrefix", BCHChain.AddressPrefix(n), unknown.AddressPrefix(n))
	}
	check("ShortCode", BCHAsset.ShortCode(), Asset{Chain: unknown, Symbol: "ZZZ", Ticker: "ZZZ"}.ShortCode())
	check("GetUTXOChains", Chains(GetUTXOChains()).Has(BCHChain), false)
	check("ChainsThatCanBundleMultipleBlocks", Chains(ChainsThatCanBundleMultipleBlocks()).Has(BCHChain), false)

	bchAddr, bchErr := pk.GetAddress(BCHChain)
	zzzAddr, zzzErr := pk.GetAddress(unknown)
	check("GetAddress", bchAddr, zzzAddr)
	check("GetAddress err", bchErr, zzzErr)
	check("GetAddress is empty", bchAddr, NoAddress)

	txID, err := NewTxID(strings.Repeat("ab", 32))
	c.Check(err, IsNil)
	c.Check(txID.String(), Equals, strings.ToUpper(strings.Repeat("ab", 32)))

	for _, a := range addrs {
		for _, v := range []semver.Version{LatestVersion, semver.MustParse("1.136.0"), semver.MustParse("1.135.0")} {
			check("IsChain "+a.String(), a.IsChain(BCHChain, v), a.IsChain(unknown, v))
			check("GetNetwork "+a.String(), a.GetNetwork(v, BCHChain), a.GetNetwork(v, unknown))
			check("GetChain "+a.String(), a.GetChain(v) == BCHChain, false)
		}
		// NewAddress at the newest version parses exactly as the 1.130 rules
		got, gotErr := NewAddress(a.String(), LatestVersion)
		want, wantErr := NewAddressV130(a.String(), LatestVersion)
		check("NewAddress "+a.String(), got, want)
		check("NewAddress err "+a.String(), gotErr == nil, wantErr == nil)
	}

	// From 1.136.0 BCH is active.
	SetNetworkVersion(semver.MustParse("1.136.0"))
	c.Check(BCHChain.IsActivated(), Equals, true)
	c.Check(BCHChain.GetGasAsset(), Equals, BCHAsset)
	c.Check(BCHChain.MaxMemoLength(NoAddress), Equals, 220)
	c.Check(Address(cashAddr).IsChain(BCHChain, LatestVersion), Equals, true)
	c.Check(Address(legacy.String()).IsChain(BCHChain, LatestVersion), Equals, false)
	bchAddr, err = pk.GetAddress(BCHChain)
	c.Check(err, IsNil)
	c.Check(bchAddr.IsEmpty(), Equals, false)
}

// FuzzDecodeBCHCashAddrV136 checks the decoder never panics, and that anything
// it accepts is canonical and a BCH address only.
func FuzzDecodeBCHCashAddrV136(f *testing.F) {
	for _, seed := range []string{
		"qzfuujzhpd2ugtp2lqt2a2aqdnlwzgj04cswjhml4x",
		"QZFUUJZHPD2UGTP2LQT2A2AQDNLWZGJ04CSWJHML4X",
		"bitcoincash:qzfuujzhpd2ugtp2lqt2a2aqdnlwzgj04cswjhml4x",
		"1EUXSxuUVy2PC5enGXR1a3yxbEjNWMHuem",
		cashAddrEncode("bitcoincash", 0x10, bchTestHash),
		"", ":", "q", "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		canonical, params, ok := decodeBCHCashAddrV136(s)
		if !ok {
			return
		}
		if params == nil || canonical != strings.ToLower(s) || strings.Contains(s, ":") {
			t.Fatalf("non-canonical accept: %q -> %q", s, canonical)
		}
		if Address(canonical).IsChain(BTCChain, LatestVersion) {
			t.Fatalf("%q is both BCH and BTC", s)
		}
	})
}
