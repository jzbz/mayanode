package decimal

import (
	"fmt"
	"math/big"
	"slices"

	ret "github.com/radixdlt/radix-engine-toolkit-go/v2/radix_engine_toolkit_uniffi"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

const (
	DecimalBytes  = 24
	RadixDecimals = 18
)

var MaxDecimalSubunits = cosmos.NewUintFromString("3138550867693340381917894711603833208051177722232017256447")

var mayaToRadixDecimalSubunitsScalingFactor = cosmos.NewUint(
	new(big.Int).
		Exp(
			big.NewInt(10),
			big.NewInt(RadixDecimals-common.BASEChainDecimals), nil).Uint64())

func UintSubunitsToDecimal(uint cosmos.Uint) (*ret.Decimal, error) {
	if uint.GT(MaxDecimalSubunits) {
		return nil, fmt.Errorf("decimal overflow")
	}
	bytes := make([]byte, DecimalBytes)
	uintBytes := uint.BigInt().Bytes()
	slices.Reverse(uintBytes)
	copy(bytes, uintBytes)
	return ret.DecimalFromLeBytes(bytes), nil
}

func NonNegativeDecimalToUintSubunits(retDecimal *ret.Decimal) (cosmos.Uint, error) {
	if retDecimal.IsNegative() {
		return cosmos.Uint{}, fmt.Errorf("can't convert a negative Decimal to uint")
	}
	bytes := retDecimal.ToLeBytes()
	slices.Reverse(bytes)
	bigInt := big.Int{}
	bigInt.SetBytes(bytes)
	return cosmos.NewUintFromBigInt(&bigInt), nil
}

// MayaSubunitsToRadixDecimalSubunits
// Returns the value converted from Maya subunits (10^8 subunits = 1 unit) to Radix Decimal (10^18 subunits = 1 unit).
func MayaSubunitsToRadixDecimalSubunits(value cosmos.Uint) cosmos.Uint {
	return value.Mul(mayaToRadixDecimalSubunitsScalingFactor)
}

// DecimalSubunitsToMayaRoundingDown
// Returns the value converted from Radix Decimal subunits (10^18 subunits = 1 unit) to Maya (10^8 subunits = 1 unit)
// rounded down, if needed. This is used for conversions that affect deposits
// from vault accounts, so that the protocol's books are always less or equal to the actual balance on-chain.
func DecimalSubunitsToMayaRoundingDown(value cosmos.Uint) cosmos.Uint {
	return decimalSubunitsToMaya(value, false)
}

// DecimalSubunitsToMayaRoundingUp
// Returns the value converted from Radix Decimal subunits (10^18 subunits = 1 unit) to Maya (10^8 subunits = 1 unit)
// rounded up, if needed. This is used for conversions that affect withdrawals
// from vault accounts (incl. fee payments), so that the protocol's books
// are always less or equal to the actual balance on-chain.
func DecimalSubunitsToMayaRoundingUp(value cosmos.Uint) cosmos.Uint {
	return decimalSubunitsToMaya(value, true)
}

func decimalSubunitsToMaya(value cosmos.Uint, roundingUp bool) cosmos.Uint {
	roundedDown := value.Quo(mayaToRadixDecimalSubunitsScalingFactor)
	if roundingUp && !value.Mod(mayaToRadixDecimalSubunitsScalingFactor).IsZero() {
		return roundedDown.AddUint64(1)
	} else {
		return roundedDown
	}
}
