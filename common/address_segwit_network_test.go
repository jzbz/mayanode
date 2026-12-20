package common

import (
	"testing"

	"github.com/blang/semver"
	"github.com/btcsuite/btcutil/bech32"
)

// segwitAddr bech32-encodes a witness v0 program under hrp.
func segwitAddr(t *testing.T, hrp string, program []byte) Address {
	t.Helper()
	conv, err := bech32.ConvertBits(program, 8, 5, true)
	if err != nil {
		t.Fatal(err)
	}
	s, err := bech32.Encode(hrp, append([]byte{0}, conv...))
	if err != nil {
		t.Fatal(err)
	}
	return Address(s)
}

func testProgram(seed byte) []byte {
	p := make([]byte, 20)
	for i := range p {
		p[i] = seed + byte(i)
	}
	return p
}

func TestBTCSegwitHRPAllowList(t *testing.T) {
	v134 := semver.MustParse("1.134.0")
	v135 := semver.MustParse("1.135.0")
	prog := testProgram(1)

	// Foreign segwit HRP: accepted as a mainnet BTC address before the gate,
	// rejected after it.
	sb := segwitAddr(t, "sb", prog)
	if !sb.IsChain(BTCChain, v134) {
		t.Fatal("pre-gate behaviour changed: sb1 should still be accepted at 1.134.0")
	}
	// Before the gate a foreign segwit HRP resolved like a bc1 address; stagenet
	// builds map that to StageNet, so compare against bc1 on the same build.
	bcNet := segwitAddr(t, "bc", prog).GetNetwork(v134, BTCChain)
	if got := sb.GetNetwork(v134, BTCChain); got != bcNet {
		t.Fatalf("pre-gate behaviour changed: sb1 network %v, want %v", got, bcNet)
	}
	if sb.IsChain(BTCChain, v135) {
		t.Fatal("sb1 must not be a BTC address at 1.135.0")
	}
	if got := sb.GetNetwork(v135, BTCChain); got == MainNet || got == StageNet {
		t.Fatalf("sb1 must never resolve to mainnet at 1.135.0, got %v", got)
	}
	ltc := segwitAddr(t, "ltc", prog)
	if ltc.IsChain(BTCChain, v135) {
		t.Fatal("ltc1 must not be a BTC address at 1.135.0")
	}

	// BTC HRPs keep working.
	for hrp, want := range map[string]ChainNetwork{"bc": MainNet, "tb": TestNet, "bcrt": MockNet} {
		a := segwitAddr(t, hrp, prog)
		if !a.IsChain(BTCChain, v135) {
			t.Fatalf("%s1 must be a BTC address at 1.135.0", hrp)
		}
		got := a.GetNetwork(v135, BTCChain)
		if want == MainNet && CurrentChainNetwork == StageNet {
			want = StageNet
		}
		if got != want {
			t.Fatalf("%s1 network %v, want %v", hrp, got, want)
		}
	}

	// Under a BTC HRP the witness program must still decode. These strings
	// have a valid checksum but cannot be paid (bad program length, v0 with a
	// bech32m checksum, unsupported witness version, no witness version), so
	// the signer could never build an output for them.
	conv, err := bech32.ConvertBits(prog, 8, 5, true)
	if err != nil {
		t.Fatal(err)
	}
	v0Bech32m, err := bech32.EncodeM("bc", append([]byte{0}, conv...))
	if err != nil {
		t.Fatal(err)
	}
	v16, err := bech32.EncodeM("bc", append([]byte{16}, conv...))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"bc1qqypqxpq9jcp43u", v0Bech32m, v16, "bc1gmk9yu"} {
		a := Address(s)
		if a.IsChain(BTCChain, v135) {
			t.Fatalf("%s must not be a BTC address at 1.135.0", s)
		}
		if !a.IsChain(BTCChain, v134) {
			t.Fatalf("pre-gate behaviour changed: %s should still be accepted at 1.134.0", s)
		}
	}

	// Dash has no segwit: a bc1 string, which the dashd-go decoder accepts, is
	// not a DASH address from 1.135.0. Real Dash addresses are unaffected.
	bcForDash := segwitAddr(t, "bc", prog)
	if !bcForDash.IsChain(DASHChain, v134) {
		t.Fatal("pre-gate behaviour changed: bc1 should still be accepted as DASH at 1.134.0")
	}
	if bcForDash.IsChain(DASHChain, v135) {
		t.Fatal("bc1 must not be a DASH address at 1.135.0")
	}
	if !Address("XnaAwMFdebTu1W51q59zf2dzAT3MQRoWSB").IsChain(DASHChain, v135) {
		t.Fatal("a Dash P2PKH address must stay valid at 1.135.0")
	}

	// Taproot and legacy formats are unaffected.
	for _, s := range []string{
		"bc1p5cyxnuxmeuwuvkwfem96lqzszd02n6xdcjrs20cac6yqjjwudpxqkedrcr",
		"1BvBMSEYstWetqTFn5Au4m4GFg7xJaNVN2",
		"3J98t1WpEZ73CNmQviecrnyiWrnqRhWNLy",
	} {
		a := Address(s)
		if !a.IsChain(BTCChain, v135) {
			t.Fatalf("%s must be a BTC address at 1.135.0", s)
		}
		if got := a.GetNetwork(v135, BTCChain); got != a.GetNetwork(v134, BTCChain) {
			t.Fatalf("%s network changed across the gate: %v", s, got)
		}
	}
}

func TestSameOutboundDestination(t *testing.T) {
	prog := testProgram(1)
	bc := segwitAddr(t, "bc", prog)
	sb := segwitAddr(t, "sb", prog)
	other := segwitAddr(t, "bc", testProgram(2))

	if !SameOutboundDestination(BTCChain, sb, bc) {
		t.Fatal("same witness program under different HRPs must match")
	}
	if !SameOutboundDestination(BTCChain, bc, bc) {
		t.Fatal("identical addresses must match")
	}
	if SameOutboundDestination(BTCChain, sb, other) {
		t.Fatal("different witness programs must not match")
	}
	if SameOutboundDestination(BTCChain, Address("1BvBMSEYstWetqTFn5Au4m4GFg7xJaNVN2"), bc) {
		t.Fatal("legacy and segwit addresses must not match")
	}
	// Only BTC compares by script.
	if SameOutboundDestination(DASHChain, sb, bc) {
		t.Fatal("non-BTC chains must compare by address string")
	}
}

// flipOneLetter returns s with the case of its last letter flipped that keeps
// valid(s) true (valid may be nil to accept any flip).
func flipOneLetter(t *testing.T, s string, valid func(string) bool) Address {
	t.Helper()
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
		if valid == nil || valid(string(b)) {
			return Address(b)
		}
	}
	t.Fatalf("no case variant for %s", s)
	return ""
}

// From 1.136.0 an outbound destination matches by the chain's identity rules:
// SOL and TRON exactly (a SOL case variant is another valid account), the BTC
// witness program across HRPs, and every other chain case-insensitively.
func TestSameOutboundDestinationV136(t *testing.T) {
	sol := Address("4Nd1mBQtrMJVYVfKf2PJy9NZUZdTAsp7D4xWLs4gDB4T")
	solVariant := flipOneLetter(t, sol.String(), IsValidSOLAddress)
	tron := Address("TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t")
	// A TRON case variant breaks the base58check checksum (finding one with a
	// valid checksum takes a checksum collision), so it is never a valid TRON
	// address: MAYAChain never schedules or accepts one. The row only shows
	// that the comparison itself is exact.
	tronVariant := flipOneLetter(t, tron.String(), nil)
	if IsValidTRONAddress(tronVariant.String()) {
		t.Fatalf("TRON case variant %s must not be a valid TRON address", tronVariant)
	}
	if _, err := NewAddress(tronVariant.String(), LatestVersion); err == nil {
		t.Fatalf("TRON case variant %s must not parse as an address", tronVariant)
	}
	prog := testProgram(1)
	bc := segwitAddr(t, "bc", prog)
	sb := segwitAddr(t, "sb", prog)
	eth := Address("0x3fd2d4ce97b082d4bce3f9fee2a3d60668d2f473")
	ethMixed := Address("0x3fD2D4Ce97B082d4BcE3F9FeE2a3D60668D2F473")
	dash := Address("XpLM8qBDw8q8d6vSqEyBVQYVGpRC1wt5nP")
	dashVariant := flipOneLetter(t, dash.String(), nil)

	for _, tc := range []struct {
		name                string
		chain               Chain
		scheduled, observed Address
		v135, v136          bool
	}{
		{"SOL exact", SOLChain, sol, sol, true, true},
		{"SOL case variant", SOLChain, sol, solVariant, true, false},
		{"TRON exact", TRONChain, tron, tron, true, true},
		{"TRON case variant", TRONChain, tron, tronVariant, true, false},
		{"BTC foreign HRP", BTCChain, sb, bc, true, true},
		{"BTC exact", BTCChain, bc, bc, true, true},
		{"BTC other program", BTCChain, sb, segwitAddr(t, "bc", testProgram(2)), false, false},
		{"EVM mixed case", ETHChain, eth, ethMixed, true, true},
		{"DASH case variant", DASHChain, dash, dashVariant, true, true},
		{"DASH foreign HRP is not a script match", DASHChain, sb, bc, false, false},
	} {
		if got := SameOutboundDestination(tc.chain, tc.scheduled, tc.observed); got != tc.v135 {
			t.Errorf("%s: SameOutboundDestination = %v, want %v", tc.name, got, tc.v135)
		}
		if got := SameOutboundDestinationV136(tc.chain, tc.scheduled, tc.observed); got != tc.v136 {
			t.Errorf("%s: SameOutboundDestinationV136 = %v, want %v", tc.name, got, tc.v136)
		}
	}
}
