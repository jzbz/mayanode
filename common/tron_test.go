package common

import (
	"encoding/hex"

	"github.com/blang/semver"
	"github.com/tendermint/tendermint/crypto/secp256k1"

	"gitlab.com/mayachain/mayanode/common/cosmos"
	. "gopkg.in/check.v1"
)

type TRONSuite struct{}

var _ = Suite(&TRONSuite{})

func (s *TRONSuite) SetUpTest(c *C)    { resetChainActivation() }
func (s *TRONSuite) TearDownTest(c *C) { resetChainActivation() }

var (
	v135 = semver.MustParse("1.135.0")
	v136 = semver.MustParse("1.136.0")

	// Valid TRON addresses, including the prefixes the ZEC guard matches (TM, TN,
	// TEx) and the two ends of the address space (T9..., TZ...).
	tronUSDT = "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t" // 41a614f803b6fd780986a42c78ec9c7f77e6ded13c
	tronTM   = "TM2TmqauSEiRf16CyFgzHV2BVxBejY9iyR" // 417946f66d0fc67924da0ac9936183ab3b07c81126
	tronTN   = "TNFBzWuCbv3B6XdT1nkaXmjYd2yVy6kTQx" // 4186a7527d63051c5f51fcba0bdaa019c8b42db40d
	tronTEx  = "TEx6YQKtoKrZsrBsCiDKyqJL9LMAk82mDt" // 4136a2d21db6481e107bf1270b93b80c034eda240b
	tronT9   = "T9yn1vEHCposxRA1BWRxnRhwLJSuucbpo2" // 41001b8f33c73fa3251b34aaf9b76fb944e3752a3d
	tronTZ   = "TZ3ZyzvMHpzh6gNRTWUYcb1z6HqXdDGMro" // 41fd1e12508c8b0ee415e47570b5f86fcc33214758
)

func (s *TRONSuite) TestDecodeTRONAddress(c *C) {
	valid := map[string]string{
		tronUSDT: "41a614f803b6fd780986a42c78ec9c7f77e6ded13c",
		tronTM:   "417946f66d0fc67924da0ac9936183ab3b07c81126",
		tronTN:   "4186a7527d63051c5f51fcba0bdaa019c8b42db40d",
		tronTEx:  "4136a2d21db6481e107bf1270b93b80c034eda240b",
		tronT9:   "41001b8f33c73fa3251b34aaf9b76fb944e3752a3d",
		tronTZ:   "41fd1e12508c8b0ee415e47570b5f86fcc33214758",
	}
	for addr, raw := range valid {
		b, err := DecodeTRONAddress(addr)
		c.Assert(err, IsNil, Commentf("%s", addr))
		c.Check(hex.EncodeToString(b), Equals, raw)
		c.Check(IsValidTRONAddress(addr), Equals, true)
		enc, err := EncodeTRONAddress(b)
		c.Assert(err, IsNil)
		c.Check(enc, Equals, addr)
	}

	invalid := []string{
		"",
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6u",         // bad checksum (last char changed)
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6",          // 33 chars
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6tt",        // 35 chars
		"tR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",         // case flip of the first char
		"TR7nHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",         // case flip inside
		"41a614f803b6fd780986a42c78ec9c7f77e6ded13c", // hex form
		"0xa614f803b6fd780986a42c78ec9c7f77e6ded13c", // 0x form
		"1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa",         // BTC P2PKH, version 0x00
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj0t",         // '0' is not base58
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLjOt",         // 'O' is not base58
		"tmBsTi2ShbDDXKqMndDeqRfgCnFEFvobuzz",        // ZEC regtest transparent
		"T1111111111111111111111111111111111"[:34],   // decodes, wrong version/checksum
	}
	for _, addr := range invalid {
		_, err := DecodeTRONAddress(addr)
		c.Check(err, NotNil, Commentf("%s", addr))
		c.Check(IsValidTRONAddress(addr), Equals, false, Commentf("%s", addr))
	}

	for _, raw := range [][]byte{nil, make([]byte, 20), append([]byte{0x42}, make([]byte, 20)...), append([]byte{0x41}, make([]byte, 21)...)} {
		_, err := EncodeTRONAddress(raw)
		c.Check(err, NotNil)
	}
}

// 34-byte strings with a rune above 255 (invalid UTF-8, non-Latin-1 text)
// made btcutil's base58.Decode panic inside NewAddressV136 (found by
// FuzzNewAddressV136). They are refused.
func (s *TRONSuite) TestDecodeTRONAddressNonBase58Bytes(c *C) {
	EnableChainActivation()
	SetNetworkVersion(semver.MustParse("1.136.0"))
	for _, addr := range []string{
		"T1111\x930000000000000000000000000000",
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjL\u4e2d",
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj\xc3\xa9",
	} {
		c.Assert(len(addr), Equals, tronAddressLength, Commentf("%q", addr))
		_, err := DecodeTRONAddress(addr)
		c.Check(err, NotNil, Commentf("%q", addr))
		_, err = NewAddress(addr, LatestVersion)
		c.Check(err, NotNil, Commentf("%q", addr))
		c.Check(Address(addr).IsChain(TRONChain, LatestVersion), Equals, false, Commentf("%q", addr))
	}
}

func (s *TRONSuite) TestNewAddressTRON(c *C) {
	for _, addr := range []string{tronUSDT, tronTM, tronTN, tronTEx, tronT9, tronTZ} {
		a, err := NewAddress(addr, v136)
		c.Assert(err, IsNil, Commentf("%s", addr))
		c.Check(a.String(), Equals, addr)
		c.Check(a.IsChain(TRONChain, v136), Equals, true)
		c.Check(a.GetChain(v136), Equals, TRONChain)
		c.Check(a.GetNetwork(v136, TRONChain), Equals, CurrentChainNetwork)
		for _, other := range []Chain{BTCChain, DASHChain, ZECChain, ETHChain, ARBChain, XRDChain, ADAChain, BASEChain, THORChain} {
			c.Check(a.IsChain(other, v136), Equals, false, Commentf("%s %s", addr, other))
		}
	}
	// The ZEC prefix guard of 1.130 rejected TM/TN/TEx TRON addresses, and 1.130
	// rejects every other TRON address as an unknown format.
	for _, addr := range []string{tronUSDT, tronTM, tronTN, tronTEx} {
		_, err := NewAddress(addr, v135)
		c.Check(err, NotNil, Commentf("%s", addr))
	}

	// Rejected at 1.136.0: bad checksum, case variants and hex forms.
	for _, addr := range []string{
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6u",
		"TR7nHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
		"TM2TmqauSEiRf16CyFgzHV2BVxBejY9iyr",
		"41a614f803b6fd780986a42c78ec9c7f77e6ded13c",
	} {
		_, err := NewAddress(addr, v136)
		c.Check(err, NotNil, Commentf("%s", addr))
		c.Check(Address(addr).IsChain(TRONChain, v136), Equals, false)
	}
	// A 0x address is an EVM address, never a TRON one.
	evm := Address("0xa614f803b6fd780986a42c78ec9c7f77e6ded13c")
	_, err := NewAddress(evm.String(), v136)
	c.Check(err, IsNil)
	c.Check(evm.IsChain(TRONChain, v136), Equals, false)
	c.Check(evm.GetChain(v136), Equals, ETHChain)

	// Other chains still parse identically at 1.136.0.
	for _, addr := range []string{"bc1qxy2kgdygjrsqtzq2n0yrf2493p83kkfjhx0wlh", "0x6d1a4c4f0b8c1c2bb7e4e16bbd5d3fbaa83fb2d8"} {
		a136, err136 := NewAddress(addr, v136)
		a130, err130 := NewAddressV130(addr, v136)
		c.Check(a136, Equals, a130)
		c.Check(err136 == nil, Equals, err130 == nil)
	}
}

// tronTestPubKey is the secp256k1 key of TRON's documented example account
// (private key da146374...f9f0d0), whose address is TPL66VK2gCXNCD7EJg9pgJRfqcRazjhUZY
// (hex 41928c9af0651632157ef27a2cf17ca72c575a4d21).
func tronTestPubKey(c *C) PubKey {
	raw, err := hex.DecodeString("027fe68d5cb89b25c37c9240c22c6e732bbccfc7fe3e5ddfe378ae4373e3c58263")
	c.Assert(err, IsNil)
	pk, err := NewPubKeyFromCrypto(secp256k1.PubKey(raw))
	c.Assert(err, IsNil)
	return pk
}

func (s *TRONSuite) TestPubKeyGetAddressTRON(c *C) {
	pk := tronTestPubKey(c)
	addr, err := pk.GetAddress(TRONChain)
	c.Assert(err, IsNil)
	c.Check(addr.String(), Equals, "TPL66VK2gCXNCD7EJg9pgJRfqcRazjhUZY")
	c.Check(addr.IsChain(TRONChain, v136), Equals, true)
	// Same 20-byte account id as the EVM address of the key.
	evm, err := pk.GetAddress(ETHChain)
	c.Assert(err, IsNil)
	c.Check(evm.String(), Equals, "0x928c9af0651632157ef27a2cf17ca72c575a4d21")
}

func (s *TRONSuite) TestChainPredicatesTRON(c *C) {
	c.Check(TRONChain.GetGasAsset(), Equals, TRXAsset)
	c.Check(TRXAsset.String(), Equals, "TRON.TRX")
	units, perOne := TRONChain.GetGasUnits()
	c.Check(units, Equals, "sun")
	c.Check(perOne.Uint64(), Equals, uint64(1e6))
	c.Check(TRONChain.NativeGasToMayachain(cosmos.NewUint(1)).Uint64(), Equals, uint64(100))
	c.Check(TRONChain.MayachainToNativeGas(cosmos.NewUint(100)).Uint64(), Equals, uint64(1))
	c.Check(TRONChain.GetGasAssetDecimal(), Equals, int64(6))
	c.Check(TRONChain.DustThreshold().Uint64(), Equals, uint64(10_000_000))
	c.Check(TRONChain.ApproximateBlockMilliseconds(), Equals, int64(3_000))
	for _, n := range []ChainNetwork{MainNet, StageNet, MockNet, TestNet} {
		c.Check(TRONChain.AddressPrefix(n), Equals, "T")
	}
	c.Check(TRONChain.IsEVM(), Equals, false)
	c.Check(TRONChain.IsUTXO(), Equals, false)
	c.Check(TRONChain.GetSigningAlgo(), Equals, SigningAlgoSecp256k1)
	c.Check(TRONChain.InboundNotes(), Not(Equals), "")
	c.Check(Chains(ChainsThatCanBundleMultipleBlocks()).Has(TRONChain), Equals, true)
	c.Check(AllChains.Has(TRONChain), Equals, true)
}

// chainPredicates captures every chain-dependent answer of the common package
// that a binary without the chain would give through its default branches.
type chainPredicates struct {
	isEVM, isUTXO, bundles bool
	algo                   SigningAlgo
	gasAsset               Asset
	gasUnits               string
	gasPerOne              uint64
	gasDecimals            int64
	dust                   uint64
	prefixes               [4]string
	memoLen                int
	blockMs                int64
	notes                  string
	coinbase               float64
	address                Address
	addressErr             bool
	nativeToMaya           uint64
}

func predicatesOf(c *C, chain Chain) chainPredicates {
	units, perOne := chain.GetGasUnits()
	addr, err := tronTestPubKey(c).GetAddress(chain)
	p := chainPredicates{
		isEVM:        chain.IsEVM(),
		isUTXO:       chain.IsUTXO(),
		bundles:      Chains(ChainsThatCanBundleMultipleBlocks()).Has(chain),
		algo:         chain.GetSigningAlgo(),
		gasAsset:     chain.GetGasAsset(),
		gasUnits:     units,
		gasPerOne:    perOne.Uint64(),
		gasDecimals:  chain.GetGasAssetDecimal(),
		dust:         chain.DustThreshold().Uint64(),
		memoLen:      chain.MaxMemoLength(NoAddress),
		blockMs:      chain.ApproximateBlockMilliseconds(),
		notes:        chain.InboundNotes(),
		coinbase:     chain.DefaultCoinbase(),
		address:      addr,
		addressErr:   err != nil,
		nativeToMaya: chain.NativeGasToMayachain(cosmos.NewUint(1e6)).Uint64(),
	}
	for i, n := range []ChainNetwork{MainNet, StageNet, MockNet, TestNet} {
		p.prefixes[i] = chain.AddressPrefix(n)
	}
	return p
}

// TestTRONActivation: with enforcement on and the network below 1.136.0, every
// predicate answers for TRON exactly what it answers for an unknown chain, and
// the address functions behave as their 1.130 versions. From 1.136.0 TRON is live.
func (s *TRONSuite) TestTRONActivation(c *C) {
	unknown := Chain("ZZZ")
	addrs := []string{tronUSDT, tronTM, tronTN, tronTEx, "bc1qxy2kgdygjrsqtzq2n0yrf2493p83kkfjhx0wlh", "0x6d1a4c4f0b8c1c2bb7e4e16bbd5d3fbaa83fb2d8", "garbage"}

	for _, tc := range []struct {
		name    string
		version *semver.Version
	}{{"unset", nil}, {"1.135.0", &v135}} {
		restore := SetChainActivationForTesting(true, tc.version)
		c.Check(TRONChain.IsActivated(), Equals, false, Commentf(tc.name))
		c.Check(predicatesOf(c, TRONChain), DeepEquals, predicatesOf(c, unknown), Commentf(tc.name))
		c.Check(AllChains.Has(TRONChain), Equals, true) // a variable, not a predicate
		for _, a := range addrs {
			// LatestVersion reaches the 1.136 functions; they must answer as 1.130.
			got, gotErr := NewAddress(a, LatestVersion)
			want, wantErr := NewAddressV130(a, LatestVersion)
			c.Check(got, Equals, want, Commentf("%s %s", tc.name, a))
			c.Check(gotErr == nil, Equals, wantErr == nil, Commentf("%s %s", tc.name, a))
			c.Check(Address(a).IsChain(TRONChain, LatestVersion), Equals, Address(a).IsChain(unknown, LatestVersion), Commentf("%s %s", tc.name, a))
			c.Check(Address(a).GetChain(LatestVersion), Equals, Address(a).getChainV129(LatestVersion), Commentf("%s %s", tc.name, a))
		}
		restore()
	}

	restore := SetChainActivationForTesting(true, &v136)
	defer restore()
	c.Check(TRONChain.IsActivated(), Equals, true)
	c.Check(predicatesOf(c, TRONChain), Not(DeepEquals), predicatesOf(c, unknown))
	c.Check(TRONChain.GetGasAsset(), Equals, TRXAsset)
	addr, err := tronTestPubKey(c).GetAddress(TRONChain)
	c.Assert(err, IsNil)
	c.Check(addr.String(), Equals, "TPL66VK2gCXNCD7EJg9pgJRfqcRazjhUZY")
	got, err := NewAddress(tronTN, LatestVersion)
	c.Check(err, IsNil)
	c.Check(got.String(), Equals, tronTN)
	c.Check(Address(tronTN).GetChain(LatestVersion), Equals, TRONChain)
}
