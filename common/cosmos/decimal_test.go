package cosmos

import (
	"errors"
	"strings"
	"testing"
)

func TestParseDecimalUint(t *testing.T) {
	const maxUint = "115792089237316195423570985008687907853269984665640564039457584007913129639935"
	for _, tc := range []struct{ name, in, want string }{
		{"zero", "0", "0"},
		{"zeros", "000", "0"},
		{"padded", "010", "10"},
		{"digits 8 and 9", "00089", "89"},
		{"above uint64", "18446744073709551616", "18446744073709551616"},
		{"max", maxUint, maxUint},
		{"long padding", strings.Repeat("0", 1000) + maxUint, maxUint},
	} {
		got, err := ParseDecimalUint(tc.in)
		if err != nil {
			t.Errorf("%s: unexpected error %v", tc.name, err)
			continue
		}
		if got.String() != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
	}
	for _, tc := range []struct {
		name, in string
		err      error
	}{
		{"empty", "", errNotDecimal},
		{"negative", "-1", errNotDecimal},
		{"plus sign", "+1", errNotDecimal},
		{"hex", "0x10", errNotDecimal},
		{"octal prefix", "0o10", errNotDecimal},
		{"binary", "0b10", errNotDecimal},
		{"separator", "1_0", errNotDecimal},
		{"space", " 1", errNotDecimal},
		{"exponent", "1e3", errNotDecimal},
		{"max plus one", "115792089237316195423570985008687907853269984665640564039457584007913129639936", errUintRange},
		{"79 digits", "1" + strings.Repeat("0", 78), errUintRange},
		{"a million digits", strings.Repeat("9", 1_000_000), errUintRange},
	} {
		if _, err := ParseDecimalUint(tc.in); !errors.Is(err, tc.err) {
			t.Errorf("%s: got error %v, want %v", tc.name, err, tc.err)
		}
	}
}
