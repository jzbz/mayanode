package zec

import (
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"
)

const maxShieldedMemoBytes = 512

// normalizeMemo parses a decrypted Zcash shielded memo per ZIP 302
// (https://zips.z.cash/zip-0302) and returns a canonical string. Semantics
// mirror the Rust `memo_bytes_to_string` used by DecryptShieldedOutputs so
// Sapling, Orchard, and batched shielded-output paths agree on the exact
// string that reaches consensus. The reference matches librustzcash's
// `Memo::try_from(MemoBytes)` (components/zcash_protocol/src/memo.rs:210-226)
// and `memo_bytes_to_string` (chain/zec/src/memo_decrypt.rs:219-232):
//
//   - text memo (leading byte ≤ 0xF4): valid UTF-8 with trailing NUL padding
//     stripped; invalid UTF-8 returns an error (Rust errors here too, so the
//     Go path must not silently coerce invalid bytes into a proto3 string).
//   - empty memo (leading byte 0xF6 with all-zero padding): "" — the sole
//     canonical Empty encoding per ZIP 302.
//   - arbitrary-bytes memo (leading byte 0xFF): "0x" + hex of bytes [1..512],
//     matching Memo::Arbitrary's payload semantics.
//   - future-reserved encodings (0xF5, 0xF7..0xFE, and non-canonical 0xF6
//     with non-zero padding): "0x" + hex of the full 512-byte memo including
//     the marker, matching Memo::Future's hex(memo_bytes.as_slice()) path.
//
// A completely empty input (no bytes at all) also returns "" for compatibility
// with call sites that supply a nil buffer when no memo is present.
func normalizeMemo(raw []byte) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	if len(raw) > maxShieldedMemoBytes {
		return "", fmt.Errorf("shielded memo exceeds %d bytes", maxShieldedMemoBytes)
	}
	// Zero-pad short input to the full 512-byte memo field, mirroring
	// MemoBytes::from_bytes in the Rust reference. Decryption always yields
	// 512 bytes, but this keeps the 0xFF (arbitrary) branch — which encodes
	// the fixed 511-byte payload after the marker — equivalent to the
	// reference for any caller-supplied length.
	if len(raw) < maxShieldedMemoBytes {
		padded := make([]byte, maxShieldedMemoBytes)
		copy(padded, raw)
		raw = padded
	}

	first := raw[0]
	switch {
	case first <= 0xF4:
		// Text memo: trim trailing NUL padding, then require valid UTF-8 so
		// the Go and Rust decryption paths agree (Rust returns Err on
		// invalid UTF-8, and consensus takes the Go path's output as-is).
		s := strings.TrimRight(string(raw), "\x00")
		if !utf8.ValidString(s) {
			return "", fmt.Errorf("shielded text memo is not valid UTF-8")
		}
		return s, nil
	case first == 0xF6 && allZero(raw[1:]):
		// Canonical Empty marker (0xF6 followed by zero padding).
		return "", nil
	case first == 0xFF:
		// Arbitrary byte-string memo: Rust Memo::Arbitrary is constructed
		// with the full 511-byte payload after the 0xFF marker (padding
		// included, no trailing-zero trimming), so hex-encode raw[1:]
		// verbatim to match hex(bytes.as_ref()) in memo_bytes_to_string.
		return "0x" + hex.EncodeToString(raw[1:]), nil
	default:
		// Future-reserved: 0xF5, 0xF7..0xFE, or non-canonical 0xF6 (i.e.
		// 0xF6 with non-zero padding). Rust Memo::Future hex-encodes
		// memo_bytes.as_slice(), which trims trailing NULs — the memo is
		// preserved up to and including its last non-zero byte, marker
		// included.
		return "0x" + hex.EncodeToString(trimTrailingZeros(raw)), nil
	}
}

func trimTrailingZeros(b []byte) []byte {
	end := len(b)
	for end > 0 && b[end-1] == 0 {
		end--
	}
	return b[:end]
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// DecryptSaplingMemo returns the decrypted memo text if found. When no memo can
// be decrypted, it returns "" with no error.
func DecryptSaplingMemo(txBytes, ivkBytes []byte, minedHeight uint32, network Network) (string, error) {
	raw, err := TryDecryptSaplingMemoChecked(txBytes, ivkBytes, minedHeight, network)
	if err != nil {
		return "", err
	}
	if raw == nil {
		return "", nil
	}
	return normalizeMemo(*raw)
}

// DecryptOrchardMemo mirrors DecryptSaplingMemo for Orchard shielded outputs.
func DecryptOrchardMemo(txBytes, ivkBytes []byte, minedHeight uint32, network Network) (string, error) {
	raw, err := TryDecryptOrchardMemoChecked(txBytes, ivkBytes, minedHeight, network)
	if err != nil {
		return "", err
	}
	if raw == nil {
		return "", nil
	}
	return normalizeMemo(*raw)
}
