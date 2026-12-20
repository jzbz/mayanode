package cosmos

import (
	"errors"
	"math/big"
	"strings"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// maxUintDigits is the number of decimal digits in 2^256-1.
const maxUintDigits = 78

var (
	errNotDecimal = errors.New("not a base-10 integer")
	errUintRange  = errors.New("integer exceeds 256 bits")
)

// ParseDecimalUint reads a base-10 unsigned integer the way people write one.
// Leading zeros are allowed; signs, base prefixes and digit separators are not.
// ParseUint takes the base from a prefix, so it reads "010" as 8.
func ParseDecimalUint(s string) (sdk.Uint, error) {
	if s == "" {
		return sdk.Uint{}, errNotDecimal
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return sdk.Uint{}, errNotDecimal
		}
	}
	// Conversion time grows with the square of the digit count, so reject a
	// value too long for 256 bits before converting it.
	trimmed := strings.TrimLeft(s, "0")
	if trimmed == "" {
		return sdk.ZeroUint(), nil
	}
	if len(trimmed) > maxUintDigits {
		return sdk.Uint{}, errUintRange
	}
	n, _ := new(big.Int).SetString(trimmed, 10)
	if n.BitLen() > 256 {
		return sdk.Uint{}, errUintRange
	}
	return sdk.NewUintFromBigInt(n), nil
}
