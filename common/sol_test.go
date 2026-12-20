package common

import (
	"bytes"
	"crypto/sha256"
	"strings"

	"github.com/btcsuite/btcutil/bech32"
	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/mr-tron/base58"
	"github.com/tendermint/tendermint/crypto/ed25519"
	"github.com/tendermint/tendermint/crypto/secp256k1"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type SOLSuite struct{}

var _ = Suite(&SOLSuite{})

func (s *SOLSuite) SetUpTest(c *C) {
	resetChainActivation()
	clearPubkeyToAddressCache()
}

func (s *SOLSuite) TearDownTest(c *C) {
	resetChainActivation()
	clearPubkeyToAddressCache()
}

func clearPubkeyToAddressCache() {
	pubkeyToAddressCacheMu.Lock()
	defer pubkeyToAddressCacheMu.Unlock()
	for k := range pubkeyToAddressCache {
		delete(pubkeyToAddressCache, k)
	}
}

// v135 and v136 are declared in tron_test.go.

// solEd25519PubKey returns a deterministic ed25519 mayapub key and its raw bytes.
func solEd25519PubKey(c *C, secret string) (PubKey, []byte) {
	priv := ed25519.GenPrivKeyFromSecret([]byte(secret))
	tmp, err := codec.FromTmPubKeyInterface(priv.PubKey())
	c.Assert(err, IsNil)
	pubBech32, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeAccPub, tmp)
	c.Assert(err, IsNil)
	pk, err := NewPubKey(pubBech32)
	c.Assert(err, IsNil)
	return pk, priv.PubKey().Bytes()
}

// solSig returns a deterministic 64-byte value with the given prefix, base58 encoded.
func solSig(prefix []byte, seed string) string {
	h1 := sha256.Sum256([]byte(seed + "1"))
	h2 := sha256.Sum256([]byte(seed + "2"))
	b := append(append([]byte{}, h1[:]...), h2[:]...)
	copy(b, prefix)
	return base58.Encode(b)
}

func (s *SOLSuite) TestIsValidSOLAddress(c *C) {
	for _, n := range []int{31, 32, 33} {
		b := bytes.Repeat([]byte{7}, n)
		c.Check(IsValidSOLAddress(base58.Encode(b)), Equals, n == 32, Commentf("%d bytes", n))
	}
	c.Check(IsValidSOLAddress(""), Equals, false)
	c.Check(IsValidSOLAddress("11111111111111111111111111111111"), Equals, true) // 32 zero bytes
	// characters outside the base58 alphabet (0, O, I, l)
	c.Check(IsValidSOLAddress("0OIl1111111111111111111111111111"), Equals, false)
	c.Check(IsValidSOLAddress(strings.Repeat("z", 45)), Equals, false)
	c.Check(IsValidSOLAddress("bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4"), Equals, false)
	c.Check(IsValidSOLAddress("0x90f2b1ae50e6018230e90a33f98c7844a0ab635a"), Equals, false)
	c.Check(IsValidSOLAddress("1MirQ9bwyQcGVJPwKUgapu5ouK2E2Ey4gX"), Equals, false) // 25 bytes
}

// Some SOL addresses start with a ZEC transparent/unified or Sprout prefix; the
// 1.130 parser rejects them. From 1.136.0 they parse as SOL, case preserved.
func (s *SOLSuite) TestNewAddressV136PrefixCollisions(c *C) {
	collisions := []string{
		"t3oy7ETpjhovukfBGDs6x4bA5AYJ84ktmEVJadHj3o7", // ZEC t3 prefix
	}
	// find deterministic addresses with the other colliding prefixes
	want := []string{"t1", "T1", "tm", "tn", "tex", "u1", "U1", "zc", "Zc", "zt", "zT"}
	for _, prefix := range want {
		found := ""
		for i := 0; i < 2_000_000 && found == ""; i++ {
			h := sha256.Sum256([]byte{byte(i), byte(i >> 8), byte(i >> 16)})
			a := base58.Encode(h[:])
			if strings.HasPrefix(a, prefix) {
				found = a
			}
		}
		if found != "" {
			collisions = append(collisions, found)
		}
	}
	c.Assert(len(collisions) >= 5, Equals, true)

	for _, a := range collisions {
		c.Assert(IsValidSOLAddress(a), Equals, true, Commentf("%s", a))
		_, err := NewAddress(a, v135)
		c.Check(err, NotNil, Commentf("1.135 must keep rejecting %s", a))
		addr, err := NewAddress(a, v136)
		c.Check(err, IsNil, Commentf("%s", a))
		c.Check(addr.String(), Equals, a)
		c.Check(addr.IsChain(SOLChain, v136), Equals, true, Commentf("%s", a))
		c.Check(addr.GetChain(v136), Equals, SOLChain, Commentf("%s", a))
	}
}

// NewAddressV136 keeps the 1.130 result for every non-SOL address.
func (s *SOLSuite) TestNewAddressV136KeepsV130(c *C) {
	inputs := []string{
		"", "bogus", "bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6",
		"maya1kljxxccrheghavaw97u78le6yy3sdj7h6jylf9", "thor1kljxxccrheghavaw97u78le6yy3sdj7h696nl4",
		"0x90f2b1ae50e6018230e90a33f98c7844a0ab635a", "1MirQ9bwyQcGVJPwKUgapu5ouK2E2Ey4gX",
		"bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4", "3QJmV3qfvL9SuYo34YihAf3sRCW3qSinyC",
		"Xs3prz6yJ9AuF6g5pV2dBxzDzhWjq4m7sA", "zcU1Cd6zYyZCd2VJF8yKgmzjxdiiU1rgTTjEwoN1CGUWCziPkUTXUjXmX7TMqdMNsTfuiGN1jQoVN4kGxUR4sAPN4XZ7pxb",
		"t1Hsc1LR8yKnbbe3twRp88p6vFfC5t7DLbs", "tex1s2rt77ggv6q989lr49rkgzmh5slsksa9khdgte",
		"account_rdx1cxhrvptfvyccyd4ssd6p3p9vyf0j0d6tlsxvxw7dvsg9qwnsqgnkzu",
		"addr1vx2fxv2umyhttkxyxp8x0dlpdt3k6cwng5pxj3jhsydzers66hrl8",
		"thisisnotanaddress0x", "0x", strings.Repeat("A", 100),
	}
	for _, in := range inputs {
		a1, e1 := NewAddressV130(in, LatestVersion)
		a2, e2 := NewAddressV136(in, LatestVersion)
		c.Check(a2, Equals, a1, Commentf("%s", in))
		c.Check(e2 == nil, Equals, e1 == nil, Commentf("%s", in))
		if e1 != nil && e2 != nil {
			c.Check(e2.Error(), Equals, e1.Error(), Commentf("%s", in))
		}
	}
}

func (s *SOLSuite) TestIsChainV136SOL(c *C) {
	pk, raw := solEd25519PubKey(c, "sol-is-chain")
	addr, err := pk.GetAddress(SOLChain)
	c.Assert(err, IsNil)
	c.Check(addr.String(), Equals, base58.Encode(raw))

	c.Check(addr.IsChain(SOLChain, v136), Equals, true)
	for _, other := range []Chain{BTCChain, ETHChain, DASHChain, ZECChain, ADAChain, XRDChain, BASEChain, THORChain} {
		c.Check(addr.IsChain(other, v136), Equals, false, Commentf("%s", other))
	}
	// a program derived address is off the curve but still a valid recipient
	pda := sha256.Sum256([]byte("pda"))
	c.Check(Address(base58.Encode(pda[:])).IsChain(SOLChain, v136), Equals, true)

	// non-SOL addresses are not SOL
	for _, a := range []string{"bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4", "0x90f2b1ae50e6018230e90a33f98c7844a0ab635a", "maya1kljxxccrheghavaw97u78le6yy3sdj7h6jylf9", ""} {
		c.Check(Address(a).IsChain(SOLChain, v136), Equals, false, Commentf("%s", a))
	}

	// program and sysvar accounts are never valid destinations
	for a := range solBlacklistedAddresses {
		c.Check(IsValidSOLAddress(a), Equals, true, Commentf("%s must be a 32-byte account", a))
		c.Check(Address(a).IsChain(SOLChain, v136), Equals, false, Commentf("%s", a))
	}
	for _, a := range []string{"SysvarRent111111111111111111111111111111111", "SysvarC1ock11111111111111111111111111111111", "SysvarRecentB1ockHashes11111111111111111111"} {
		c.Check(IsValidSOLAddress(a), Equals, true, Commentf("%s", a))
		c.Check(Address(a).IsChain(SOLChain, v136), Equals, false, Commentf("%s", a))
	}

	// 1.135 keeps the 1.130 answer (default branch: true)
	c.Check(Address("bogus").IsChain(SOLChain, v135), Equals, Address("bogus").IsChain(Chain("ZZZ"), v135))
}

func (s *SOLSuite) TestPubKeyGetAddressSOL(c *C) {
	pk, raw := solEd25519PubKey(c, "sol-vault")
	addr, err := pk.GetAddress(SOLChain)
	c.Assert(err, IsNil)
	c.Check(addr.String(), Equals, base58.Encode(raw))
	c.Check(IsValidSOLAddress(addr.String()), Equals, true)

	// A secp256k1 key (e.g. Yggdrasil) never derives a SOL address.
	tmp, err := codec.FromTmPubKeyInterface(secp256k1.GenPrivKeySecp256k1([]byte("sol-secp")).PubKey())
	c.Assert(err, IsNil)
	secpBech32, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeAccPub, tmp)
	c.Assert(err, IsNil)
	secp, err := NewPubKey(secpBech32)
	c.Assert(err, IsNil)
	addr, err = secp.GetAddress(SOLChain)
	c.Check(err, ErrorMatches, "SOL address derivation requires ed25519 pubkey")
	c.Check(addr.IsEmpty(), Equals, true)
}

func (s *SOLSuite) TestNewTxIDV136(c *C) {
	type tc struct {
		prefix []byte
		length int
	}
	for _, t := range []tc{
		{[]byte{0xff}, 88},
		{[]byte{0x10}, 87},
		{[]byte{0x00, 0x00, 0x05}, 86},
	} {
		sig := solSig(t.prefix, "sig")
		c.Assert(len(sig), Equals, t.length)
		id, err := NewTxIDV136(sig)
		c.Assert(err, IsNil, Commentf("%s", sig))
		c.Check(id.String(), Equals, sig) // case preserved
		dec, err := base58.Decode(id.String())
		c.Assert(err, IsNil)
		c.Check(len(dec), Equals, 64)
		// the pre-1.136 parser keeps rejecting it
		_, err = NewTxID(sig)
		c.Check(err, NotNil)
	}

	// mixed case is preserved exactly; a case variant is a different signature
	sig := solSig([]byte{0xab}, "case")
	c.Assert(strings.ToUpper(sig) != sig, Equals, true)
	id, err := NewTxIDV136(sig)
	c.Assert(err, IsNil)
	c.Check(id.String(), Equals, sig)

	// base58 strings that do not decode to exactly 64 bytes
	short := base58.Encode(bytes.Repeat([]byte{0xee}, 63))
	long := base58.Encode(bytes.Repeat([]byte{0xee}, 65))
	for _, bad := range []string{short, long, sig[:len(sig)-1] + "0", sig + "1", strings.Repeat("1", 87)} {
		_, err = NewTxIDV136(bad)
		c.Check(err, NotNil, Commentf("%s", bad))
		c.Check(IsSOLTxSignature(bad), Equals, false, Commentf("%s", bad))
	}

	// everything NewTxID accepts keeps its result and error
	hex := "c1ffd8cba1d7e8f0bbc2b19f0e2d4b9a7a5cd3e1f2a4b5c6d7e8f9a0b1c2d3e4"
	for _, in := range []string{
		hex, "0x" + hex, strings.ToUpper(hex) + "-1",
		"", "abc", hex + "a", "1x" + hex,
		// a 64-character base58 string is still a 64-character (hex path) id
		strings.Repeat("z", 64),
	} {
		a, e1 := NewTxID(in)
		b, e2 := NewTxIDV136(in)
		c.Check(b, Equals, a, Commentf("%s", in))
		c.Check(e2 == nil, Equals, e1 == nil, Commentf("%s", in))
		if e1 != nil && e2 != nil {
			c.Check(e2.Error(), Equals, e1.Error(), Commentf("%s", in))
		}
	}
}

// Activation rule (cross-cutting §D.1): before 1.136.0, with enforcement on,
// every unversioned predicate answers for SOL exactly what it answers for an
// unknown chain, i.e. what a binary without SOL answers.
func (s *SOLSuite) TestActivationRuleSOL(c *C) {
	zzz := Chain("ZZZ")
	pk, _ := solEd25519PubKey(c, "sol-activation")
	sig := solSig([]byte{0x42}, "activation")
	solAddr := Address(base58.Encode(bytes.Repeat([]byte{9}, 32)))
	zecLike := Address("t3oy7ETpjhovukfBGDs6x4bA5AYJ84ktmEVJadHj3o7")

	contains := func(list []Chain, ch Chain) bool {
		for _, x := range list {
			if x.Equals(ch) {
				return true
			}
		}
		return false
	}

	check := func(sol Chain) {
		c.Check(contains(GetEVMChains(), sol), Equals, contains(GetEVMChains(), zzz))
		c.Check(contains(GetUTXOChains(), sol), Equals, contains(GetUTXOChains(), zzz))
		c.Check(contains(ChainsThatCanBundleMultipleBlocks(), sol), Equals, contains(ChainsThatCanBundleMultipleBlocks(), zzz))
		c.Check(sol.IsEVM(), Equals, zzz.IsEVM())
		c.Check(sol.IsUTXO(), Equals, zzz.IsUTXO())
		c.Check(sol.GetSigningAlgo(), Equals, zzz.GetSigningAlgo())
		c.Check(sol.GetGasAsset(), Equals, zzz.GetGasAsset())
		u1, p1 := sol.GetGasUnits()
		u2, p2 := zzz.GetGasUnits()
		c.Check(u1, Equals, u2)
		c.Check(p1.Equal(p2), Equals, true)
		c.Check(sol.GetGasAssetDecimal(), Equals, zzz.GetGasAssetDecimal())
		c.Check(sol.DustThreshold().Equal(zzz.DustThreshold()), Equals, true)
		for _, n := range []ChainNetwork{MainNet, StageNet, TestNet, MockNet} {
			c.Check(sol.AddressPrefix(n), Equals, zzz.AddressPrefix(n))
		}
		c.Check(sol.MaxMemoLength(solAddr), Equals, zzz.MaxMemoLength(solAddr))
		c.Check(sol.ApproximateBlockMilliseconds(), Equals, zzz.ApproximateBlockMilliseconds())
		c.Check(sol.InboundNotes(), Equals, zzz.InboundNotes())
		c.Check(sol.DefaultCoinbase(), Equals, zzz.DefaultCoinbase())
		c.Check(SOLAsset.ShortCode(), Equals, Asset{Chain: zzz, Symbol: "ZZZ", Ticker: "ZZZ"}.ShortCode())
		c.Check(SOLAsset.IsGasAsset(), Equals, false)

		a1, e1 := pk.GetAddress(sol)
		a2, e2 := pk.GetAddress(zzz)
		c.Check(a1, Equals, a2)
		c.Check(e1, Equals, e2)

		id1, e1 := NewTxIDV136(sig)
		id2, e2 := NewTxID(sig)
		c.Check(id1, Equals, id2)
		c.Check(e1.Error(), Equals, e2.Error())

		// the V136 address functions answer as the V130 ones (LatestVersion is
		// what ValidateBasic and PubKey.GetAddress use)
		for _, a := range []Address{solAddr, zecLike, "11111111111111111111111111111111"} {
			n1, e1 := NewAddress(a.String(), LatestVersion)
			n2, e2 := NewAddressV130(a.String(), LatestVersion)
			c.Check(n1, Equals, n2, Commentf("%s", a))
			c.Check(e1 == nil, Equals, e2 == nil, Commentf("%s", a))
			c.Check(a.IsChain(sol, LatestVersion), Equals, a.IsChainV130(sol, LatestVersion), Commentf("%s", a))
			c.Check(a.IsChain(sol, LatestVersion), Equals, a.IsChain(zzz, LatestVersion), Commentf("%s", a))
			c.Check(a.GetChain(LatestVersion), Equals, a.getChainV129(LatestVersion), Commentf("%s", a))
			c.Check(a.GetNetwork(LatestVersion, sol), Equals, a.getNetworkV130(sol), Commentf("%s", a))
		}
	}

	// enforcement on, version not recorded yet (fail closed)
	EnableChainActivation()
	check(SOLChain)
	check(Chain("sol"))
	// enforcement on, 1.135.0
	SetNetworkVersion(v135)
	check(SOLChain)
	check(Chain("sol"))

	// at 1.136.0 SOL is live
	clearPubkeyToAddressCache()
	SetNetworkVersion(v136)
	c.Check(SOLChain.GetSigningAlgo(), Equals, SigningAlgoEd25519)
	c.Check(SOLChain.GetGasAsset(), Equals, SOLAsset)
	c.Check(SOLAsset.IsGasAsset(), Equals, true)
	unit, perOne := SOLChain.GetGasUnits()
	c.Check(unit, Equals, "lamport")
	c.Check(perOne.Uint64(), Equals, uint64(1e9))
	c.Check(SOLChain.GetGasAssetDecimal(), Equals, int64(8)) // pool decimals (9) come from the observed coin
	c.Check(SOLChain.DustThreshold().Uint64(), Equals, uint64(100_000))
	c.Check(SOLChain.ApproximateBlockMilliseconds(), Equals, int64(300))
	c.Check(contains(ChainsThatCanBundleMultipleBlocks(), SOLChain), Equals, true)
	c.Check(contains(GetEVMChains(), SOLChain), Equals, false)
	c.Check(contains(GetUTXOChains(), SOLChain), Equals, false)
	c.Check(SOLChain.InboundNotes() != "", Equals, true)
	c.Check(SOLChain.MaxMemoLength(solAddr), Equals, zzz.MaxMemoLength(solAddr))
	c.Check(SOLAsset.ShortCode(), Equals, "")
	addr, err := pk.GetAddress(SOLChain)
	c.Assert(err, IsNil)
	c.Check(IsValidSOLAddress(addr.String()), Equals, true)
	id, err := NewTxIDV136(sig)
	c.Assert(err, IsNil)
	c.Check(id.String(), Equals, sig)
	n, err := NewAddress(zecLike.String(), LatestVersion)
	c.Check(err, IsNil)
	c.Check(n, Equals, zecLike)

	// 1 lamport precision: 1e9 lamports is 1e8 MAYA units
	c.Check(SOLChain.NativeGasToMayachain(cosmos.NewUint(5000)).Uint64(), Equals, uint64(500))
}

// S1: a bech32 address (maya1..., thor1..., cosmos1...) that happens to
// base58-decode to 32 bytes is not a SOL address from 1.136.0, and parses as
// before; real SOL addresses are not affected.
func (s *SOLSuite) TestSOLRejectsBech32(c *C) {
	const known = "maya14a7yecung52fk8dxh2a7ag6pztca6pmkd9yp7k"
	collisions := []string{known, strings.ToUpper(known)}
	// Only 4-character prefixes collide: a 20-byte account is 43 characters
	// with them; longer ones (smaya1, cosmos1, ...) are too long to decode to 32
	// bytes.
	for _, hrp := range []string{"maya", "thor"} {
		found := 0
		for i := 0; i < 2000 && found < 2; i++ {
			h := sha256.Sum256([]byte(hrp + string(rune(i))))
			conv, err := bech32.ConvertBits(h[:20], 8, 5, true)
			c.Assert(err, IsNil)
			a, err := bech32.Encode(hrp, conv)
			c.Assert(err, IsNil)
			if IsValidSOLAddress(a) {
				collisions = append(collisions, a)
				found++
			}
		}
		c.Check(found, Equals, 2, Commentf("no colliding %s address found", hrp))
	}
	for _, a := range collisions {
		c.Assert(IsValidSOLAddress(a), Equals, true, Commentf("%s must decode to 32 bytes", a))
		addr := Address(a)
		c.Check(addr.IsChain(SOLChain, v136), Equals, false, Commentf("%s", a))
		parsed, err := NewAddress(a, v136)
		c.Check(err, IsNil, Commentf("%s", a))
		c.Check(parsed.String(), Equals, a)
		v130, _ := NewAddressV130(a, LatestVersion)
		c.Check(parsed, Equals, v130, Commentf("%s keeps the 1.130 result", a))
		c.Check(parsed.GetChain(v136) == SOLChain, Equals, false, Commentf("%s", a))
	}
	c.Check(Address(known).GetChain(v136), Equals, BASEChain)
	c.Check(Address(known).IsChain(BASEChain, v136), Equals, true)

	// real SOL addresses: ed25519 keys, program derived addresses, and the
	// known prefix collisions stay SOL
	for i := 0; i < 20_000; i++ {
		h := sha256.Sum256([]byte{'s', 'o', 'l', byte(i), byte(i >> 8)})
		a := base58.Encode(h[:])
		c.Assert(Address(a).IsChain(SOLChain, v136), Equals, true, Commentf("%s", a))
		parsed, err := NewAddress(a, v136)
		c.Assert(err, IsNil, Commentf("%s", a))
		c.Assert(parsed.String(), Equals, a)
	}
	pk, raw := solEd25519PubKey(c, "sol-bech32")
	addr, err := pk.GetAddress(SOLChain)
	c.Assert(err, IsNil)
	c.Check(addr.String(), Equals, base58.Encode(raw))
	c.Check(addr.IsChain(SOLChain, v136), Equals, true)
	c.Check(Address("t3oy7ETpjhovukfBGDs6x4bA5AYJ84ktmEVJadHj3o7").IsChain(SOLChain, v136), Equals, true)
}

// solCaseVariant flips the case of the last letter of s whose variant still
// satisfies valid, so the result is another valid value that differs from s
// only in case.
func solCaseVariant(c *C, s string, valid func(string) bool) string {
	for i := len(s) - 1; i >= 0; i-- {
		b := []byte(s)
		switch {
		case b[i] >= 'a' && b[i] <= 'z':
			b[i] -= 'a' - 'A'
		case b[i] >= 'A' && b[i] <= 'Z':
			b[i] += 'a' - 'A'
		default:
			continue
		}
		if valid(string(b)) {
			return string(b)
		}
	}
	c.Fatalf("no case variant for %s", s)
	return ""
}

// Base58 has no checksum on SOL, so a case variant of a SOL address or tx id
// is another valid value: the 1.136 comparators match them exactly. Other
// chains keep the case-insensitive comparison.
func (s *SOLSuite) TestEqualsV136CaseSensitiveOnSOL(c *C) {
	pub := ed25519.GenPrivKey().PubKey().Bytes()
	sol := Address(base58.Encode(pub))
	solVariant := Address(solCaseVariant(c, sol.String(), IsValidSOLAddress))
	sig := make([]byte, 64)
	for i := range sig {
		sig[i] = byte(0x80 + i)
	}
	id := TxID(base58.Encode(sig))
	idVariant := TxID(solCaseVariant(c, id.String(), IsSOLTxSignature))

	c.Check(sol.Equals(solVariant), Equals, true) // the pre-1.136 comparison
	c.Check(AddressEqualsV136(SOLChain, sol, sol), Equals, true)
	c.Check(AddressEqualsV136(SOLChain, sol, solVariant), Equals, false)
	c.Check(TxIDEqualsV136(SOLChain, id, id), Equals, true)
	c.Check(TxIDEqualsV136(SOLChain, id, idVariant), Equals, false)

	eth := Address("0x3fd2d4ce97b082d4bce3f9fee2a3d60668d2f473")
	ethUpper := Address("0x" + strings.ToUpper(eth.String()[2:]))
	c.Check(AddressEqualsV136(ETHChain, eth, ethUpper), Equals, true)
	ethID := TxID("A0B1C2D3E4F5A0B1C2D3E4F5A0B1C2D3E4F5A0B1C2D3E4F5A0B1C2D3E4F5A0B1")
	c.Check(TxIDEqualsV136(ETHChain, ethID, TxID(strings.ToLower(ethID.String()))), Equals, true)

	honest := Tx{
		ID:          id,
		Chain:       SOLChain,
		FromAddress: sol,
		ToAddress:   Address(base58.Encode(ed25519.GenPrivKey().PubKey().Bytes())),
		Coins:       Coins{NewCoin(SOLAsset, cosmos.NewUint(One))},
		Gas:         Gas{NewCoin(SOLAsset, cosmos.NewUint(5000))},
		Memo:        "=:SOL.SOL:" + sol.String(),
	}
	c.Check(honest.EqualsExV136(honest), Equals, true)
	for name, mutate := range map[string]func(*Tx){
		"tx id":        func(tx *Tx) { tx.ID = idVariant },
		"from address": func(tx *Tx) { tx.FromAddress = solVariant },
		"to address": func(tx *Tx) {
			tx.ToAddress = Address(solCaseVariant(c, tx.ToAddress.String(), IsValidSOLAddress))
		},
		"memo destination": func(tx *Tx) { tx.Memo = "=:SOL.SOL:" + solVariant.String() },
	} {
		forged := honest
		mutate(&forged)
		c.Check(honest.EqualsEx(forged), Equals, true, Commentf("%s: pre-1.136 comparison", name))
		c.Check(honest.EqualsExV136(forged), Equals, false, Commentf(name))
	}

	// The memo is compared exactly on every chain: an inbound on another chain
	// can name a SOL destination.
	btc := Tx{
		ID:          TxID("B0B1C2D3E4F5A0B1C2D3E4F5A0B1C2D3E4F5A0B1C2D3E4F5A0B1C2D3E4F5A0B1"),
		Chain:       BTCChain,
		FromAddress: Address("bc1qxy2kgdygjrsqtzq2n0yrf2493p83kkfjhx0wlh"),
		ToAddress:   Address("bc1qar0srrr7xfkvy5l643lydnw9re59gtzzwf5mdq"),
		Coins:       Coins{NewCoin(BTCAsset, cosmos.NewUint(One))},
		Gas:         Gas{NewCoin(BTCAsset, cosmos.NewUint(1000))},
		Memo:        "=:SOL.SOL:" + sol.String(),
	}
	forged := btc
	forged.Memo = "=:SOL.SOL:" + solVariant.String()
	c.Check(btc.EqualsExV136(forged), Equals, false)
	// bech32 addresses stay case-insensitive
	forged = btc
	forged.FromAddress = Address(strings.ToUpper(btc.FromAddress.String()))
	c.Check(btc.EqualsExV136(forged), Equals, true)
}
