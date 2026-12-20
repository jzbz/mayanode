package common

import (
	"fmt"
	"math/big"

	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	"github.com/tendermint/tendermint/crypto"
	tmed25519 "github.com/tendermint/tendermint/crypto/ed25519"
	tmsecp256k1 "github.com/tendermint/tendermint/crypto/secp256k1"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// One is useful type so MAYANode doesn't need to manage 8 zeroes all the time
const (
	One       = 100000000           // One is a useful constant so MAYANode doesn't need to manage 8 zeroes all the time. Standard asset precision (1e8).
	CacaoOne  = 10000000000         // CacaoOne represents 1 CACAO in base units. CACAO uses 10 decimals (1e10 precision)
	WeiPerOne = 1000000000000000000 // Relevant for chain clients which record numbers in Wei.
)

// GetSafeShare does the same as GetUncappedShare , but GetSafeShare will guarantee the result will not more than total.
// The first two arguments should always have the same units (cancelling out to represent a unitless ratio applied to the allocation).
func GetSafeShare(part, total, allocation cosmos.Uint) cosmos.Uint {
	if part.GTE(total) {
		part = total
	}
	return GetUncappedShare(part, total, allocation)
}

// GetUncappedShare this method will panic if any of the input parameter can't be convert to cosmos.Dec
// which shouldn't happen.
// The first two arguments should always have the same units (cancelling out to represent a unitless ratio applied to the allocation).
func GetUncappedShare(part, total, allocation cosmos.Uint) (share cosmos.Uint) {
	if part.IsZero() || total.IsZero() {
		return cosmos.ZeroUint()
	}
	defer func() {
		if err := recover(); err != nil {
			share = cosmos.ZeroUint()
		}
	}()
	// use string to convert cosmos.Uint to cosmos.Dec is the only way I can find out without being constrain to uint64
	// cosmos.Uint can hold values way larger than uint64 , because it is using big.Int internally
	aD, err := cosmos.NewDecFromStr(allocation.String())
	if err != nil {
		panic(fmt.Errorf("fail to convert %s to cosmos.Dec: %w", allocation.String(), err))
	}

	pD, err := cosmos.NewDecFromStr(part.String())
	if err != nil {
		panic(fmt.Errorf("fail to convert %s to cosmos.Dec: %w", part.String(), err))
	}
	tD, err := cosmos.NewDecFromStr(total.String())
	if err != nil {
		panic(fmt.Errorf("fail to convert%s to cosmos.Dec: %w", total.String(), err))
	}
	// A / (Total / part) == A * (part/Total) but safer when part < Totals
	result := aD.Quo(tD.Quo(pD))
	share = cosmos.NewUintFromBigInt(result.RoundInt().BigInt())
	return
}

// GetUncappedShareV2 calculates the share using only big.Int stack values
// and a single round-half-up at the final division for positive values.
// It avoids intermediate cosmos.Uint allocations for better performance.
func GetUncappedShareV2(part, total, allocation cosmos.Uint) (share cosmos.Uint) {
	// Guard against division by zero and early zero results
	if part.IsZero() || total.IsZero() || allocation.IsZero() {
		return cosmos.ZeroUint()
	}

	// Fast equality: part == total => full allocation
	if part.Equal(total) {
		return allocation
	}

	// recovery
	defer func() {
		if err := recover(); err != nil {
			share = cosmos.ZeroUint()
		}
	}()

	// Copy inputs into stack big.Ints
	var a, p, t big.Int
	a.Set(allocation.BigInt())
	p.Set(part.BigInt())
	t.Set(total.BigInt())

	// num = a*p + floor(t/2)  (round-half-up for positives)
	var num big.Int
	num.Mul(&a, &p)
	var half big.Int
	half.Rsh(&t, 1) // floor(t/2)
	num.Add(&num, &half)

	// res = num / t
	var res big.Int
	res.Quo(&num, &t)

	share = cosmos.NewUintFromBigInt(&res)
	return
}

// SafeSub subtract input2 from input1, given cosmos.Uint can't be negative , otherwise it will panic
// thus in this method,when input2 is larger than input 1, it will just return cosmos.ZeroUint
func SafeSub(input1, input2 cosmos.Uint) cosmos.Uint {
	if input2.GT(input1) {
		return cosmos.ZeroUint()
	}
	return input1.Sub(input2)
}

// CosmosPrivateKeyToTMPrivateKey convert cosmos implementation of private key to tendermint private key
func CosmosPrivateKeyToTMPrivateKey(privateKey cryptotypes.PrivKey) crypto.PrivKey {
	switch k := privateKey.(type) {
	case *secp256k1.PrivKey:
		return tmsecp256k1.PrivKey(k.Bytes())
	// trunk-ignore(golangci-lint/staticcheck): deprecated
	case *ed25519.PrivKey:
		return tmed25519.PrivKey(k.Bytes())
	default:
		return nil
	}
}
