// Package constants  contains all the constants used by thorchain
// by default all the settings in this is for mainnet
package constants

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/blang/semver"
)

var (
	NullString      = "null"
	GitCommit       = NullString // sha1 revision used to build the program
	BuildTime       = NullString // when the executable was built
	Version         = "0.1.0"    // software version
	int64Overrides  = map[ConstantName]int64{}
	boolOverrides   = map[ConstantName]bool{}
	stringOverrides = map[ConstantName]string{}
)

var SWVersion, _ = semver.Make(Version)

// SetTestStringOverride writes to the package-level stringOverrides map so
// tests can install per-network placeholder values (e.g. treasury bech32
// addresses) without touching production defaults. This is a test-only
// helper — production code paths already read overrides through
// ConstantVals.GetStringValue.
//
// Gated on `testing.Testing()` so a non-test caller cannot mutate live
// consensus-affecting state via this API (Fable-5.1 lens 5 MEDIUM: without
// the gate, an exported prod-package mutator on an unsynchronised map is
// a Go map race waiting to happen against MarshalJSON / EndBlock reads).
func SetTestStringOverride(name ConstantName, value string) {
	if !testing.Testing() {
		return
	}
	stringOverrides[name] = value
}

// ClearTestStringOverride removes a previously-set string override so tests
// that run after each other do not leak state through the process-global
// stringOverrides map (Fable-5.1 lens 5 HIGH-3: gocheck's lexicographic
// method ordering exposes the leak deterministically). Test-only, same
// testing.Testing() gate as SetTestStringOverride.
func ClearTestStringOverride(name ConstantName) {
	if !testing.Testing() {
		return
	}
	delete(stringOverrides, name)
}

// MayachainBlockTime Block time of BASEChain
var MayachainBlockTime = 5 * time.Second

// max basis points
const MaxBasisPts = uint64(10_000)

// RevShareMaxBps is the highest value a REVSHARE-<mayaname> mimir may take:
// 50% of the swap liquidity fees attributed to the MAYAName.
const RevShareMaxBps = 5000

const MaxMayaMemoSizeV1 = 250

// MaxMayaMemoSize Maximum Memo Size
const MaxMayaMemoSize = 512

// TODO: remove on hard fork.
// streaming swap math
const StreamingSwapMinBPFeeMulti = int64(100)

// DollarMulti is a precision multiplier for intermediate calculations, not a blockchain precision constant.
// It represents a scaling factor to preserve precision when calculating price ratios.
// Its purpose: To amplify the calculation to avoid rounding errors, then divide it back out.
const DollarMulti = 1e9

// Per-chain maximum gas for a single transaction on EVM chains.
const (
	// MaxETHGas define the maximum gas for a single transaction on ETH
	MaxETHGas  = 50000000
	MaxARBGas  = 50000000
	MaxAVAXGas = 100e8
	MaxBSCGas  = 50000000 // 0.5 BNB; launch with MAXGAS-BSC ~ 1_000_000 (0.01 BNB), see docs/mimir.md

	// DefaultMaxEVMGas is a conservative default for EVM chains not explicitly
	// listed above.
	DefaultMaxEVMGas = 50000000
)

// The provided key must be comparable and should not be of type string or any other built-in type to avoid collisions between packages using context. Users of WithValue should define their own types for keys. To avoid allocating when assigning to an interface{}, context keys often have concrete type struct{}. Alternatively, exported context key variables' static type should be a pointer or interface.
type contextKey string

const CtxMetricLabels contextKey = "metricLabels"

const (
	MimirKeyRegex     = `^[a-zA-Z0-9-]+$`
	MimirKeyRegexV109 = `^[a-zA-Z0-9-_]+$`
)

// Operational Mimir keys.
const (
	// MimirKeyScheduledMigration is the operational Mimir key whose value is the
	// block height at which the registered scheduled migration (if any) should
	// be executed. Set to <= 0 (or unset) to disable.
	MimirKeyScheduledMigration = "ScheduledMigration"
)

// Symbolic node mimir value
const SymbolicNodeMimirValue = "ACCEPT_"

// DefaultTHORChainGas defines the default gas value when it's zero
const DefaultTHORChainGas = 2000000

// ConstantVals implement ConstantValues interface
type ConstantVals struct {
	int64values  map[ConstantName]int64
	boolValues   map[ConstantName]bool
	stringValues map[ConstantName]string
}

// GetInt64Value get value in int64 type, if it doesn't exist then it will return the default value of int64, which is 0
func (cv *ConstantVals) GetInt64Value(name ConstantName) int64 {
	// check overrides first
	v, ok := int64Overrides[name]
	if ok {
		return v
	}

	v, ok = cv.int64values[name]
	if !ok {
		return 0
	}
	return v
}

// GetBoolValue retrieve a bool constant value from the map
func (cv *ConstantVals) GetBoolValue(name ConstantName) bool {
	v, ok := boolOverrides[name]
	if ok {
		return v
	}
	v, ok = cv.boolValues[name]
	if !ok {
		return false
	}
	return v
}

// GetStringValue retrieve a string const value from the map
func (cv *ConstantVals) GetStringValue(name ConstantName) string {
	v, ok := stringOverrides[name]
	if ok {
		return v
	}
	v, ok = cv.stringValues[name]
	if ok {
		return v
	}
	return ""
}

func (cv *ConstantVals) String() string {
	sb := strings.Builder{}
	// analyze-ignore(map-iteration)
	for k, v := range cv.int64values {
		if overrideValue, ok := int64Overrides[k]; ok {
			sb.WriteString(fmt.Sprintf("%s:%d\n", k, overrideValue))
			continue
		}
		sb.WriteString(fmt.Sprintf("%s:%d\n", k, v))
	}
	// analyze-ignore(map-iteration)
	for k, v := range cv.boolValues {
		if overrideValue, ok := boolOverrides[k]; ok {
			sb.WriteString(fmt.Sprintf("%s:%v\n", k, overrideValue))
			continue
		}
		sb.WriteString(fmt.Sprintf("%s:%v\n", k, v))
	}
	return sb.String()
}

// MarshalJSON marshal result to json format
func (cv ConstantVals) MarshalJSON() ([]byte, error) {
	var result struct {
		Int64Values  map[string]int64  `json:"int_64_values"`
		BoolValues   map[string]bool   `json:"bool_values"`
		StringValues map[string]string `json:"string_values"`
	}
	result.Int64Values = make(map[string]int64)
	result.BoolValues = make(map[string]bool)
	result.StringValues = make(map[string]string)
	// analyze-ignore(map-iteration)
	for k, v := range cv.int64values {
		result.Int64Values[k.String()] = v
	}
	// analyze-ignore(map-iteration)
	for k, v := range int64Overrides {
		result.Int64Values[k.String()] = v
	}
	// analyze-ignore(map-iteration)
	for k, v := range cv.boolValues {
		result.BoolValues[k.String()] = v
	}
	// analyze-ignore(map-iteration)
	for k, v := range boolOverrides {
		result.BoolValues[k.String()] = v
	}
	// analyze-ignore(map-iteration)
	for k, v := range cv.stringValues {
		result.StringValues[k.String()] = v
	}
	// analyze-ignore(map-iteration)
	for k, v := range stringOverrides {
		result.StringValues[k.String()] = v
	}

	return json.MarshalIndent(result, "", "	")
}
