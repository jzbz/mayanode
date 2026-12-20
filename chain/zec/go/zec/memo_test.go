package zec

import (
	"encoding/hex"
	"strings"
	"testing"
)

// pad512 right-pads b with zeros to exactly 512 bytes (or truncates when
// oversized) so we can hand test vectors to both normalizeMemo and the
// Rust reference wrapper, which requires exactly 512 bytes.
func pad512(b []byte) []byte {
	out := make([]byte, 512)
	copy(out, b)
	return out
}

// TestNormalizeShieldedMemoMatchesRustReference is the property Bitol asked
// for on !811 post-review of Issue S5: normalizeMemo() (Go, run on
// Sapling/Orchard/batched shielded-output decryption paths) must return the
// same string as the Rust memo_bytes_to_string() used by
// decrypt_shielded_outputs. If they disagree on any attacker-supplied memo
// byte sequence, only the Go path's output reaches consensus, and a crafted
// memo can produce silent Go/Rust divergence.
//
// The table below covers every leading-byte class defined by ZIP 302
// (https://zips.z.cash/zip-0302) — text (≤ 0xF4, valid + invalid UTF-8),
// canonical empty (0xF6 with all-zero tail), non-canonical 0xF6 (Future),
// low reserved (0xF5), high reserved (0xF7..0xFE), and arbitrary (0xFF).
// For every vector, both implementations must return the same string, or
// both must return an error.
func TestNormalizeShieldedMemoMatchesRustReference(t *testing.T) {
	if err := InitZec(); err != nil {
		t.Fatalf("InitZec: %v", err)
	}

	memo := func(first byte, tail ...byte) []byte {
		out := []byte{first}
		out = append(out, tail...)
		return pad512(out)
	}

	cases := []struct {
		name    string
		raw     []byte
		want    string
		wantErr bool
	}{
		{
			name: "text/ascii",
			raw:  pad512([]byte("hello")),
			want: "hello",
		},
		{
			name: "text/utf8-multibyte",
			raw:  pad512([]byte("héllo")),
			want: "héllo",
		},
		{
			name:    "text/invalid-utf8",
			raw:     memo(0x41, 0xC3, 0x28),
			wantErr: true,
		},
		{
			name: "empty/canonical",
			raw:  memo(0xF6),
			want: "",
		},
		{
			name: "empty/non-canonical-padding",
			// 0xF6 with non-zero padding → Future, not Empty. Rust
			// hex-encodes memo_bytes.as_slice() which trims trailing NULs,
			// so the expected value stops at the last non-zero byte.
			raw:  append([]byte{0xF6, 0x01}, make([]byte, 510)...),
			want: "0xf601",
		},
		{
			name: "future/0xF5",
			raw:  memo(0xF5, 0xDE, 0xAD, 0xBE, 0xEF),
			want: "0xf5deadbeef",
		},
		{
			name: "future/0xF7",
			raw:  memo(0xF7, 0xCA, 0xFE),
			want: "0xf7cafe",
		},
		{
			name: "future/0xFE",
			// Bare 0xFE marker with all-zero padding still counts as
			// Future (not Empty — that's 0xF6-only). Rust's as_slice()
			// strips the padding, leaving just the marker byte.
			raw:  memo(0xFE),
			want: "0xfe",
		},
		{
			name: "arbitrary/0xFF",
			raw:  memo(0xFF, 0x11, 0x22, 0x33),
			want: "0x" + hex.EncodeToString(memo(0xFF, 0x11, 0x22, 0x33)[1:]),
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			goOut, goErr := normalizeMemo(tc.raw)
			refOut, refErr := NormalizeShieldedMemoReference(tc.raw)

			if tc.wantErr {
				if goErr == nil {
					t.Fatalf("Go: expected error, got %q", goOut)
				}
				if refErr == nil {
					t.Fatalf("Rust reference: expected error, got %q", refOut)
				}
				return
			}

			if goErr != nil {
				t.Fatalf("Go: unexpected error: %v", goErr)
			}
			if refErr != nil {
				t.Fatalf("Rust reference: unexpected error: %v", refErr)
			}
			if goOut != tc.want {
				t.Fatalf("Go:\n  got:  %q\n  want: %q", goOut, tc.want)
			}
			if refOut != tc.want {
				t.Fatalf("Rust reference:\n  got:  %q\n  want: %q", refOut, tc.want)
			}
			if goOut != refOut {
				t.Fatalf("Go/Rust divergence:\n  go:   %q\n  rust: %q", goOut, refOut)
			}
		})
	}
}

// TestNormalizeShieldedMemoRejectsShortInput confirms the FFI wrapper
// enforces the 512-byte input contract instead of panicking or silently
// padding on the Rust side.
func TestNormalizeShieldedMemoRejectsShortInput(t *testing.T) {
	if err := InitZec(); err != nil {
		t.Fatalf("InitZec: %v", err)
	}
	_, err := NormalizeShieldedMemoReference([]byte{0xF6})
	if err == nil {
		t.Fatalf("expected error for short input")
	}
	if !strings.Contains(err.Error(), "512") {
		t.Fatalf("expected 512-byte contract in error; got: %v", err)
	}
}

// TestNormalizeShieldedMemoShortInput pins the zero-padding contract: a
// caller-supplied buffer shorter than 512 bytes must normalize exactly like
// its zero-padded 512-byte form (MemoBytes::from_bytes semantics), so the
// 0xFF (arbitrary) branch always hex-encodes the full 511-byte payload and
// cannot diverge from the Rust reference on short input.
func TestNormalizeShieldedMemoShortInput(t *testing.T) {
	if err := InitZec(); err != nil {
		t.Fatalf("InitZec: %v", err)
	}
	short := []byte{0xFF, 0xAA, 0xBB}
	gotShort, err := normalizeMemo(short)
	if err != nil {
		t.Fatalf("normalizeMemo(short): %v", err)
	}
	gotPadded, err := normalizeMemo(pad512(short))
	if err != nil {
		t.Fatalf("normalizeMemo(padded): %v", err)
	}
	ref, err := NormalizeShieldedMemoReference(pad512(short))
	if err != nil {
		t.Fatalf("Rust reference: %v", err)
	}
	if gotShort != gotPadded || gotShort != ref {
		t.Fatalf("short-input divergence:\n  short:  %q\n  padded: %q\n  rust:   %q", gotShort, gotPadded, ref)
	}
}

// TestCalculateFeeRejectsAbsurdCounts pins the Least Authority S4 semantics:
// counts beyond the fee calculator's domain are an error, never a clamped
// (valid-looking but wrong) fee.
func TestCalculateFeeRejectsAbsurdCounts(t *testing.T) {
	if _, err := CalculateFee(maxIOForFee+1, 2); err == nil {
		t.Fatal("expected error for absurd input count")
	}
	if _, err := CalculateFee(2, maxIOForFee+1); err == nil {
		t.Fatal("expected error for absurd output count")
	}
	if _, err := CalculateFeeWithMemo(maxIOForFee+1, 2, "memo"); err == nil {
		t.Fatal("expected error for absurd input count with memo")
	}
	fee, err := CalculateFee(10, 5)
	if err != nil || fee == 0 {
		t.Fatalf("expected valid fee for sane counts, got fee=%d err=%v", fee, err)
	}
}
