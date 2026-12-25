package common

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/crypto/codec"
	dcrchaincfg "github.com/decred/dcrd/chaincfg/v3"
	"github.com/decred/dcrd/crypto/blake256"
	"github.com/decred/dcrd/crypto/ripemd160"
	"github.com/decred/dcrd/txscript/v4/stdaddr"
	tmed25519 "github.com/tendermint/tendermint/crypto/ed25519"
	tmsecp256k1 "github.com/tendermint/tendermint/crypto/secp256k1"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

type DCRSuite struct{}

var _ = Suite(&DCRSuite{})

func (s *DCRSuite) SetUpTest(c *C)    { resetChainActivation() }
func (s *DCRSuite) TearDownTest(c *C) { resetChainActivation() }

var dcrTestHash20, _ = hex.DecodeString("4b4cf1e999b585d811a77846f8fda6d3f643b0a2")

func dcrMainNetNetwork() ChainNetwork {
	if CurrentChainNetwork == StageNet {
		return StageNet
	}
	return MainNet
}

func mustDCRP2PKH(c *C, hash []byte, params *dcrchaincfg.Params) string {
	addr, err := stdaddr.NewAddressPubKeyHashEcdsaSecp256k1V0(hash, params)
	c.Assert(err, IsNil)
	return addr.String()
}

func mustDCRP2SH(c *C, hash []byte, params *dcrchaincfg.Params) string {
	addr, err := stdaddr.NewAddressScriptHashV0FromHash(hash, params)
	c.Assert(err, IsNil)
	return addr.String()
}

func (s *DCRSuite) TestDCRAddressAccepted(c *C) {
	mainP2PKH := mustDCRP2PKH(c, dcrTestHash20, dcrMainNetParams)
	mainP2SH := mustDCRP2SH(c, dcrTestHash20, dcrMainNetParams)
	testP2PKH := mustDCRP2PKH(c, dcrTestHash20, dcrTestNet3Params)
	testP2SH := mustDCRP2SH(c, dcrTestHash20, dcrTestNet3Params)
	regP2PKH := mustDCRP2PKH(c, dcrTestHash20, dcrRegNetParams)
	regP2SH := mustDCRP2SH(c, dcrTestHash20, dcrRegNetParams)

	c.Check(strings.HasPrefix(mainP2PKH, "Ds"), Equals, true)
	c.Check(strings.HasPrefix(mainP2SH, "Dc"), Equals, true)
	c.Check(strings.HasPrefix(testP2PKH, "Ts"), Equals, true)
	c.Check(strings.HasPrefix(testP2SH, "Tc"), Equals, true)
	c.Check(strings.HasPrefix(regP2PKH, "Rs"), Equals, true)
	c.Check(strings.HasPrefix(regP2SH, "Rc"), Equals, true)

	// Verify 2-byte prefix invariance holds across extremal 20-byte hash160 bounds (all-0x00 and all-0xff).
	zeroHash := make([]byte, 20)
	maxHash := make([]byte, 20)
	for i := range maxHash {
		maxHash[i] = 0xff
	}
	for _, h := range [][]byte{zeroHash, maxHash} {
		for _, tc := range []struct {
			addr   string
			prefix string
		}{
			{mustDCRP2PKH(c, h, dcrMainNetParams), "Ds"},
			{mustDCRP2SH(c, h, dcrMainNetParams), "Dc"},
			{mustDCRP2PKH(c, h, dcrTestNet3Params), "Ts"},
			{mustDCRP2SH(c, h, dcrTestNet3Params), "Tc"},
			{mustDCRP2PKH(c, h, dcrRegNetParams), "Rs"},
			{mustDCRP2SH(c, h, dcrRegNetParams), "Rc"},
		} {
			c.Check(strings.HasPrefix(tc.addr, tc.prefix), Equals, true, Commentf("addr=%s want prefix=%s", tc.addr, tc.prefix))
			c.Check(IsValidDCRAddress(tc.addr), Equals, true, Commentf("addr=%s", tc.addr))
		}
	}

	for _, tc := range []struct {
		raw     string
		params  *dcrchaincfg.Params
		network ChainNetwork
	}{
		{mainP2PKH, dcrMainNetParams, dcrMainNetNetwork()},
		{mainP2SH, dcrMainNetParams, dcrMainNetNetwork()},
		{testP2PKH, dcrTestNet3Params, TestNet},
		{testP2SH, dcrTestNet3Params, TestNet},
		{regP2PKH, dcrRegNetParams, MockNet},
		{regP2SH, dcrRegNetParams, MockNet},
	} {
		comment := Commentf("%s", tc.raw)
		current := tc.params.Net == dcrNetworkParamsV137().Net

		addr, err := NewAddress(tc.raw, LatestVersion)
		c.Assert(err, IsNil, comment)
		c.Check(addr.String(), Equals, tc.raw, comment)
		c.Check(addr.IsChain(DCRChain, LatestVersion), Equals, current, comment)
		c.Check(DCRChain.IsValidAddress(addr), Equals, current, comment)
		c.Check(addr.GetNetwork(LatestVersion, DCRChain), Equals, tc.network, comment)
		if current {
			c.Check(addr.GetChain(LatestVersion), Equals, DCRChain, comment)
		} else {
			c.Check(addr.GetChain(LatestVersion), Equals, EmptyChain, comment)
		}

		// Must never collide with other chains, especially TRON ("T...") and ZEC ("t...")
		for _, other := range []Chain{BTCChain, DASHChain, BCHChain, ETHChain, BSCChain, TRONChain, SOLChain, BASEChain, THORChain, ZECChain, XRDChain, ADAChain, KUJIChain, BNBChain} {
			c.Check(addr.IsChain(other, LatestVersion), Equals, false, Commentf("%s vs %s", tc.raw, other))
		}
	}
}

func (s *DCRSuite) TestDCRUnsupportedAndMalformedAddressesRejected(c *C) {
	// Unsupported Decred script/signature suites: Ed25519 (De), Schnorr (DS), bare P2PK (Dk)
	edAddr, err := stdaddr.NewAddressPubKeyHashEd25519V0(dcrTestHash20, dcrMainNetParams)
	c.Assert(err, IsNil)
	schnorrAddr, err := stdaddr.NewAddressPubKeyHashSchnorrSecp256k1V0(dcrTestHash20, dcrMainNetParams)
	c.Assert(err, IsNil)

	privKey := tmsecp256k1.GenPrivKey()
	pkBytes := privKey.PubKey().Bytes()
	p2pkAddr, err := stdaddr.NewAddressPubKeyEcdsaSecp256k1V0Raw(pkBytes, dcrMainNetParams)
	c.Assert(err, IsNil)

	mainP2PKH := mustDCRP2PKH(c, dcrTestHash20, dcrMainNetParams)
	corrupted := mainP2PKH[:len(mainP2PKH)-1] + "1"
	if corrupted == mainP2PKH {
		corrupted = mainP2PKH[:len(mainP2PKH)-1] + "2"
	}

	rejected := []string{
		"",
		edAddr.String(),      // De...
		schnorrAddr.String(), // DS...
		p2pkAddr.String(),    // Dk...
		corrupted,            // bad double-BLAKE-256 checksum
		strings.ToLower(mainP2PKH),
		strings.ToUpper(mainP2PKH),
		"1BvBMSEYstWetqTFn5Au4m4GFg7xJaNVN2", // BTC legacy
		"bc1qar0srrr7xfkvy5l643lydnw9re59gtzzwf5mdq",  // BTC bech32
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",          // TRON
		"cGfHiC6Kgg3FpFZvgwGcswsCRtp4aBP2fzuXRQPizuN", // SOL
		"t1aZ3s2A8mS2bE4A2j8k6n5q4r3t2u1v0w9",         // bogus ZEC
	}
	for _, raw := range rejected {
		c.Check(IsValidDCRAddress(raw), Equals, false, Commentf("%q", raw))
		c.Check(Address(raw).IsChain(DCRChain, LatestVersion), Equals, false, Commentf("%q", raw))
		c.Check(DCRChain.IsValidAddress(Address(raw)), Equals, false, Commentf("%q", raw))
	}

	// Specifically verify De, DS, Dk do not parse as NewAddress at V137 either
	for _, dcrOnly := range []string{edAddr.String(), schnorrAddr.String(), p2pkAddr.String(), corrupted} {
		_, err := NewAddress(dcrOnly, LatestVersion)
		c.Check(err, NotNil, Commentf("%q", dcrOnly))
	}
}

// TestDCRPubKeyGetAddressUsesBlake256 verifies that PubKey.GetAddress(DCRChain)
// hashes the raw compressed secp256k1 pubkey with RIPEMD160(BLAKE256(pk)) and
// NEVER with Bitcoin's RIPEMD160(SHA256(pk)) (which would permanently burn vault funds).
func (s *DCRSuite) TestDCRPubKeyGetAddressUsesBlake256(c *C) {
	priv := tmsecp256k1.GenPrivKey()
	cpk, err := codec.FromTmPubKeyInterface(priv.PubKey())
	c.Assert(err, IsNil)
	bech32PK, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeAccPub, cpk)
	c.Assert(err, IsNil)
	pk, err := NewPubKey(bech32PK)
	c.Assert(err, IsNil)

	got, err := pk.GetAddress(DCRChain)
	c.Assert(err, IsNil)

	// Independent manual calculation: RIPEMD160(BLAKE256(compressedPubKey))
	blakeHash := blake256.Sum256(cpk.Bytes())
	r160 := ripemd160.New()
	_, err = r160.Write(blakeHash[:])
	c.Assert(err, IsNil)
	expectedHash := r160.Sum(nil)

	expectedAddr, err := stdaddr.NewAddressPubKeyHashEcdsaSecp256k1V0(expectedHash, dcrNetworkParamsV137())
	c.Assert(err, IsNil)
	c.Check(got.String(), Equals, expectedAddr.String())
	c.Check(got.IsChain(DCRChain, LatestVersion), Equals, true)

	// Explicitly assert inequality with the fatal SHA-256 burn trap (pk.Address().Bytes())
	shaHash := sha256.Sum256(cpk.Bytes())
	r160Sha := ripemd160.New()
	_, err = r160Sha.Write(shaHash[:])
	c.Assert(err, IsNil)
	wrongAddr, err := stdaddr.NewAddressPubKeyHashEcdsaSecp256k1V0(r160Sha.Sum(nil), dcrNetworkParamsV137())
	c.Assert(err, IsNil)
	c.Check(got.String(), Not(Equals), wrongAddr.String())

	// Ed25519 pubkey must be rejected for DCRChain
	edPriv := tmed25519.GenPrivKey()
	edCpk, err := codec.FromTmPubKeyInterface(edPriv.PubKey())
	c.Assert(err, IsNil)
	edBech32, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeAccPub, edCpk)
	c.Assert(err, IsNil)
	edPK, err := NewPubKey(edBech32)
	c.Assert(err, IsNil)
	_, err = edPK.GetAddress(DCRChain)
	c.Check(err, NotNil)
}

func dcrActivationPredicates(c *C, chain Chain, sampleAddrs []string) map[string]string {
	out := map[string]string{}
	set := func(k string, v interface{}) { out[k] = fmt.Sprintf("%v", v) }

	set("IsEVM", chain.IsEVM())
	set("IsUTXO", chain.IsUTXO())
	set("GetEVMChains", slices.Contains(GetEVMChains(), chain))
	set("GetUTXOChains", slices.Contains(GetUTXOChains(), chain))
	set("ChainsThatCanBundleMultipleBlocks", slices.Contains(ChainsThatCanBundleMultipleBlocks(), chain))
	set("GetSigningAlgo", chain.GetSigningAlgo())
	set("GetGasAsset", chain.GetGasAsset())
	units, perOne := chain.GetGasUnits()
	set("GetGasUnits", units+"/"+perOne.String())
	set("NativeGasToMayachain", chain.NativeGasToMayachain(cosmos.NewUint(1e12)))
	set("MayachainToNativeGas", chain.MayachainToNativeGas(cosmos.NewUint(1e8)))
	set("GetGasAssetDecimal", chain.GetGasAssetDecimal())
	set("DustThreshold", chain.DustThreshold())
	for _, n := range []ChainNetwork{MainNet, StageNet, MockNet, TestNet} {
		set(fmt.Sprintf("AddressPrefix(%d)", n), chain.AddressPrefix(n))
	}
	set("ApproximateBlockMilliseconds", chain.ApproximateBlockMilliseconds())
	set("InboundNotes", chain.InboundNotes())
	set("DefaultCoinbase", chain.DefaultCoinbase())
	set("MaxMemoLength", chain.MaxMemoLength(NoAddress))
	for _, a := range sampleAddrs {
		set("MaxMemoLength("+a+")", chain.MaxMemoLength(Address(a)))
		set("IsValidAddress("+a+")", chain.IsValidAddress(Address(a)))
	}
	for label, sym := range map[string]string{"DCR": "DCR", "<chain>": strings.ToUpper(chain.String())} {
		asset := Asset{Chain: chain, Symbol: Symbol(sym), Ticker: Ticker(sym)}
		set("Asset.IsGasAsset("+label+")", asset.IsGasAsset())
		set("Asset.ShortCode("+label+")", asset.ShortCode())
	}

	pk, err := NewPubKey(bscTestPubKey)
	c.Assert(err, IsNil)
	addr, err := pk.GetAddress(chain)
	set("PubKey.GetAddress", fmt.Sprintf("%s/%v", addr, err))
	return out
}

// TestDCRChainActivationGating enforces Maya's mandatory rolling-upgrade rule
// (docs/newchain.md): below 1.137.0, DCRChain must behave identically to an
// unknown chain ("ZZZ") across every unversioned predicate and V137 address
// helper, and must never poison PubKey.GetAddress's cache.
func (s *DCRSuite) TestDCRChainActivationGating(c *C) {
	samples := []string{
		mustDCRP2PKH(c, dcrTestHash20, dcrMainNetParams),
		mustDCRP2SH(c, dcrTestHash20, dcrMainNetParams),
		mustDCRP2PKH(c, dcrTestHash20, dcrTestNet3Params),
		mustDCRP2PKH(c, dcrTestHash20, dcrRegNetParams),
		tronUSDT,
		v136TestSOLAddr,
		"1BvBMSEYstWetqTFn5Au4m4GFg7xJaNVN2",
		"",
		"notanaddress1234567890",
	}

	EnableChainActivation()

	// Unset version and 1.136.0: DCRChain must be inactive and match Chain("ZZZ")
	for _, ver := range []string{"", "1.135.0", "1.136.0", "1.137.0-rc1"} {
		resetChainActivation()
		EnableChainActivation()
		if ver != "" {
			SetNetworkVersion(semver.MustParse(ver))
		}
		c.Assert(DCRChain.IsActivated(), Equals, false, Commentf("version=%q", ver))

		unknown := dcrActivationPredicates(c, Chain("ZZZ"), samples)
		for _, variant := range []Chain{DCRChain, Chain("dcr")} {
			c.Check(dcrActivationPredicates(c, variant, samples), DeepEquals, unknown, Commentf("version=%q chain=%s", ver, variant))
		}

		for _, raw := range samples {
			v136, err136 := NewAddressV136(raw, LatestVersion)
			v137, err137 := NewAddressV137(raw, LatestVersion)
			c.Check(v137, Equals, v136, Commentf("version=%q raw=%q", ver, raw))
			c.Check(errString(err137), Equals, errString(err136), Commentf("version=%q raw=%q", ver, raw))

			addr := Address(raw)
			c.Check(addr.IsChainV137(DCRChain, LatestVersion), Equals, addr.IsChainV136(Chain("ZZZ"), LatestVersion))
			c.Check(addr.getChainV137(LatestVersion), Equals, addr.getChainV136(LatestVersion))
			c.Check(addr.getNetworkV137(DCRChain), Equals, addr.getNetworkV136(Chain("ZZZ")))
		}
	}

	// Activate at 1.137.0: predicates activate and cache was not poisoned
	SetNetworkVersion(semver.MustParse("1.137.0"))
	c.Assert(DCRChain.IsActivated(), Equals, true)
	c.Check(DCRChain.IsUTXO(), Equals, true)
	c.Check(DCRChain.GetGasAsset(), Equals, DCRAsset)
	units, perOne := DCRChain.GetGasUnits()
	c.Check(units, Equals, "satsperbyte")
	c.Check(perOne.Uint64(), Equals, uint64(1e8))
	c.Check(DCRChain.GetGasAssetDecimal(), Equals, int64(8))
	c.Check(DCRChain.DustThreshold().Uint64(), Equals, uint64(10_000))
	c.Check(DCRChain.MaxMemoLength(NoAddress), Equals, 255)
	c.Check(DCRChain.DefaultCoinbase(), Equals, 5.0)
	c.Check(DCRChain.ApproximateBlockMilliseconds(), Equals, int64(300_000))
	c.Check(DCRChain.InboundNotes(), Not(Equals), "")
	c.Check(DCRAsset.ShortCode(), Equals, "")
	c.Check(constants.MaxMayaMemoSize >= DCRChain.MaxMemoLength(NoAddress), Equals, true)

	pk, err := NewPubKey(bscTestPubKey)
	c.Assert(err, IsNil)
	dcrAddr, err := pk.GetAddress(DCRChain)
	c.Assert(err, IsNil)
	c.Check(dcrAddr.IsEmpty(), Equals, false)
	c.Check(dcrAddr.IsChain(DCRChain, LatestVersion), Equals, true)

	// Re-check reverting below 1.137.0 still returns NoAddress despite cache entry
	SetNetworkVersion(semver.MustParse("1.136.0"))
	inactiveAddr, err := pk.GetAddress(DCRChain)
	c.Assert(err, IsNil)
	c.Check(inactiveAddr, Equals, NoAddress)
}

func FuzzDecodeDCRAddressV137(f *testing.F) {
	for _, seed := range []string{
		"",
		"DsXq4M3jwnjrRtpnaCrVjqcxyGZKgdmv4Yf",
		"DcXq4M3jwnjrRtpnaCrVjqcxyGZKgdmv4Yf",
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
		strings.Repeat("D", 600),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		decoded, params, ok := decodeDCRAddressV137(input)
		if !ok {
			return
		}
		if decoded == nil || params == nil {
			t.Fatalf("ok=true with nil decoded/params for %q", input)
		}
		if decoded.String() != input {
			t.Fatalf("non-canonical roundtrip: %q != %q", decoded.String(), input)
		}
	})
}

func FuzzNewAddressV137(f *testing.F) {
	for _, seed := range []string{
		"",
		"DsXq4M3jwnjrRtpnaCrVjqcxyGZKgdmv4Yf",
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
		"cGfHiC6Kgg3FpFZvgwGcswsCRtp4aBP2fzuXRQPizuN",
		"bc1qar0srrr7xfkvy5l643lydnw9re59gtzzwf5mdq",
		strings.Repeat("x", MaxAddressLength+5),
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		addr, err := NewAddressV137(input, LatestVersion)
		if err == nil && len(addr) > MaxAddressLength {
			t.Fatalf("address exceeded MaxAddressLength: %d", len(addr))
		}
	})
}
