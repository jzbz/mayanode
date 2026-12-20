package zec

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"

	"github.com/blang/semver"
	"github.com/btcsuite/btcd/btcec/v2"
	"github.com/btcsuite/btcutil/base58"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/common/cosmos"

	// trunk-ignore(golangci-lint/staticcheck)
	"golang.org/x/crypto/ripemd160"
)

// Markers for txs that have shielded source:
const (
	shieldedSourceMarkerAddressMainnet = "t1RDCnMNpvVMfngtFkEYq38LxD9c7cQHGch"
	// const shieldedSourceMarkerAddressMainnet = "t3JxPhx1vV634vCnfMyaS3SvhCtRn7wjADS" // unspendable alternative
	shieldedSourceMarkerAddressTestnet = "tmF1xjfhsSzhy55dmhorzTnKjtHhZmPKzts" // abandon
	// ShieldedSourceMarkerAddress: "t26wakd84MYeSTuNQHiaUb57LKNewwg1Rxw" // unspendable alternative
)

// --- Basic Zcash Address Types ---

const ZatoshisPerZEC int64 = 100000000

type AddressKind int

func (ak AddressKind) String() string {
	switch ak {
	case Transparent:
		return "Transparent"
	case TEX:
		return "TEX"
	case Unified:
		return "Unified"
	case Sapling:
		return "Sapling"
	case Orchard:
		return "Orchard"
	case Sprout:
		return "Sprout"
	default:
		return "Unknown"
	}
}

const (
	Transparent AddressKind = iota
	Unified
	Sapling
	Orchard
	Sprout
	TEX
	// P2PKH   // Base58Check t1/tm - Fully supported
	// P2SH    // Base58Check t3/tn - Fully supported

	PkhInputSize       = 150 // ZIP 317 standard P2PKH input size
	PkhOutputSize      = 34  // ZIP 317 standard P2PKH output size
	zip317GraceActions = 2
	AddMarginalFee     = 5000 // Original ZIP 317 marginal fee per action
	BaseRelayFee       = zip317GraceActions * AddMarginalFee
	zip2009MarginalFee = 1000
	// Set true to enable Rust ZIP-317 cross-check logging.
	Zip317RustCrossCheck = true
)

// --- Network Parameters ---

type NetworkParams struct {
	Name string  // human-readable identifier for the network
	Net  Network // value used to identify the network
	// Bech32mHRPs                 map[string]addressKind
	// Base58Prefixes              map[string]addressKind
	P2PKHPrefix                 []byte // prefixes for P2PKH transparent addresses ([2]byte)
	P2SHPrefix                  []byte // prefixes for P2SH transparent addresses ([2]byte)
	ShieldedSourceMarkerAddress string // used as a marker for txs that have shielded source
}

var MainNetParams = NetworkParams{
	Name: "MainNet",
	Net:  NetworkMain,
	// Bech32m HRP -> Kind Lookup
	// Bech32mHRPs: map[string]addressKind{
	// 	"zs": Sapling,
	// 	"u":  Unified,
	// },
	// // Base58 Hex Prefix -> Kind Lookup
	// Base58Prefixes: map[string]addressKind{
	// 	"1cb8": P2PKH, // Mainnet t1
	// 	"1cbd": P2SH,  // Mainnet t3
	// 	"1c9a": Tex,   // Mainnet TEX
	// },
	// "t1" - 0x1C, 0xB8 for Mainnet P2PKH prefix
	P2PKHPrefix: []byte{0x1C, 0xB8},
	P2SHPrefix:  []byte{0x1C, 0xBD},

	// used as a marker for txs that have shielded source
	ShieldedSourceMarkerAddress: shieldedSourceMarkerAddressMainnet,
}

var RegtestNetParams = NetworkParams{
	Name: "RegtestNet",
	Net:  NetworkRegtest,
	// Bech32m HRP -> Kind Lookup (Include Regtest HRPs here)
	// Bech32mHRPs: map[string]addressKind{
	// 	"ztestsapling":    Sapling, // Testnet Sapling
	// 	"zregtestsapling": Sapling, // Regtest Sapling
	// 	"utest":           Unified, // Testnet Unified
	// 	"uregtest":        Unified, // Regtest Unified
	// 	// Regtest HRPs
	// 	"regtestu": Unified,
	// 	"regtesto": Unified, // Orchard HRP for UAs often mapped to Unified kind
	// },
	// // Base58 Hex Prefix -> Kind Lookup
	// Base58Prefixes: map[string]addressKind{
	// 	"1d25": P2PKH, // Testnet tm
	// 	"1cba": P2SH,  // Testnet tn
	// 	"1dac": Tex,   // Testnet TEX
	// },
	// "tm" - 0x1D, 0x25 for Testnet/Regtest P2PKH prefix
	P2PKHPrefix: []byte{0x1D, 0x25},
	P2SHPrefix:  []byte{0x1C, 0xBA},

	// used as a marker for txs that have shielded source
	ShieldedSourceMarkerAddress: shieldedSourceMarkerAddressTestnet,
}

// Generate Zcash transparent address from Cosmos Bech32 secp256k1 public key
func NewAddressWitnessPubKeyHash(pks string, params *NetworkParams) (string, error) {
	// doubleSha256 calculates sha256(sha256(b))
	doubleSha256 := func(b []byte) []byte {
		h1 := sha256.Sum256(b)
		h2 := sha256.Sum256(h1[:])
		return h2[:]
	}

	// zcashBase58CheckEncode performs Base58Check encoding with Zcash's double-SHA256 checksum.
	// The input 'payload' should already contain the Zcash version prefix bytes.
	zcashBase58CheckEncode := func(payload []byte) string {
		// 1. Calculate checksum: first 4 bytes of double-sha256(payload)
		checksum := doubleSha256(payload)[:4]

		// 2. Append checksum to payload
		payload = append(payload, checksum...)

		// 3. Encode the combined data using standard Base58
		return base58.Encode(payload)
	}

	// decode Cosmos Bech32 pubkey
	// Use cosmos.AccPubKey Bech32 prefix
	pk, err := cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeAccPub, pks)
	if err != nil {
		return "", fmt.Errorf("invalid Bech32 pubkey: %w", err)
	}

	// convert to Cosmos SDK's secp256k1 type
	cosmosPk, ok := pk.(*secp256k1.PubKey)
	if !ok {
		// Alternatively, check pk.Type() == "secp256k1" and use pk.Bytes()
		return "", errors.New("only secp256k1 keys are supported")
	}

	// parse with btcec (ensure it handles compressed/uncompressed correctly)
	// Note: Cosmos SDK secp256k1.PubKey.Bytes() usually returns the compressed form (33 bytes)
	rawKey := cosmosPk.Bytes()
	if len(rawKey) != 33 {
		// We need compressed keys 33 bytes (not uncompressed 65 bytes)
		return "", fmt.Errorf("expected 33-byte compressed key, got %d bytes", len(rawKey))
	}

	pubKey, err := btcec.ParsePubKey(rawKey)
	if err != nil {
		return "", fmt.Errorf("invalid secp256k1 key bytes: %w", err)
	}

	// generate Zcash address hash
	compressedKey := pubKey.SerializeCompressed() // Ensure it's compressed (33 bytes)
	shaHash := sha256.Sum256(compressedKey)
	ripemd160Hasher := ripemd160.New()
	_, err = ripemd160Hasher.Write(shaHash[:]) // Always check hash write errors (though unlikely here)
	if err != nil {
		// This should practically never happen with fixed-size input
		return "", fmt.Errorf("failed to write to ripemd160 hasher: %w", err)
	}
	prefix := []byte{}
	prefix = append(prefix, params.P2PKHPrefix...)
	pkh := ripemd160Hasher.Sum(nil) // 20-byte public key hash
	// Create the payload: prefix + pubKeyHash
	prefix = append(prefix, pkh...)
	payload := prefix
	if len(payload) != 22 {
		// Sanity check
		return "", fmt.Errorf("internal error: unexpected payload length (%d bytes)", len(payload))
	}

	// Use Zcash-specific Base58Check encoding
	address := zcashBase58CheckEncode(payload)

	// Correct return path
	return address, nil
}

// MaxZecSupply is the hard cap on the ZEC monetary supply (ZIP-1015); no valid
// amount can exceed it. Used as an upper bound to reject nonsensical inputs
// (e.g. JSON floats parsed from an untrusted RPC response) before conversion.
const MaxZecSupply float64 = 21_000_000

// ZecToZats converts ZEC to Zats (*big.Int). Rejects NaN, ±Inf, negative
// values, and values above the ZEC monetary supply so callers cannot silently
// accept a malformed float from an RPC boundary.
func ZecToZats(zec float64) (*big.Int, error) {
	if math.IsNaN(zec) {
		return nil, errors.New("amount is NaN")
	}
	if math.IsInf(zec, 0) {
		return nil, errors.New("amount is infinite")
	}
	if zec < 0 {
		return nil, errors.New("amount cannot be negative")
	}
	if zec > MaxZecSupply {
		return nil, fmt.Errorf("amount %v exceeds ZEC supply cap %v", zec, MaxZecSupply)
	}
	zecBigFloat := new(big.Float).SetFloat64(zec)
	precision := new(big.Float).SetInt64(ZatoshisPerZEC)
	zatsBigFloat := new(big.Float).Mul(zecBigFloat, precision)
	zatsBigInt, _ := new(big.Float).Add(zatsBigFloat, big.NewFloat(0.5)).Int(nil) // round towards zero
	return zatsBigInt, nil
}

// ZecToUint converts ZEC to Zats (cosmos.Uint). Validation is delegated to
// ZecToZats so both entry points reject the same set of malformed inputs.
func ZecToUint(zec float64) (cosmos.Uint, error) {
	zats, err := ZecToZats(zec)
	if err != nil {
		return cosmos.Uint{}, fmt.Errorf("failed to convert ZEC to Zats: %w", err)
	}
	return cosmos.NewUintFromBigInt(zats), nil
}

// maxIOForFee bounds the number of inputs/outputs the fee calculator will
// accept. Real Zcash transactions carry far fewer than this (Zcash's
// per-block cost model bounds them at a small multiple of the block-size
// limit), so a larger count is a domain violation from an adversarial or
// buggy caller, and the calculator rejects it rather than computing a
// valid-looking fee from clamped inputs.
// Least Authority audit finding S4 (2026-06-11).
const maxIOForFee uint64 = 1_000_000

func validateFeeCounts(inCount, outCount uint64) error {
	if inCount > maxIOForFee {
		return fmt.Errorf("input count %d exceeds fee calculator bound %d", inCount, maxIOForFee)
	}
	if outCount > maxIOForFee {
		return fmt.Errorf("output count %d exceeds fee calculator bound %d", outCount, maxIOForFee)
	}
	return nil
}

// Zip317FeeRule selects the original rate or the rate introduced by ZIP 2009.
type Zip317FeeRule bool

const (
	Zip317Original  Zip317FeeRule = false
	Zip317Revision2 Zip317FeeRule = true
)

// CalculateFee computes the original ZIP 317 conventional fee for transparent-only txs
// using standard P2PKH input/output sizes. Counts above maxIOForFee return an
// error instead of silently wrapping or clamping (Least Authority S4).
func CalculateFee(inCount, outCount uint64) (uint64, error) {
	return Zip317Original.CalculateFee(inCount, outCount, 0)
}

// CalculateFee estimates the conventional fee using standard P2PKH input and
// output sizes and the given number of shielded logical actions.
func (rule Zip317FeeRule) CalculateFee(inCount, outCount, shieldedActions uint64) (uint64, error) {
	if err := validateFeeCounts(inCount, outCount); err != nil {
		return 0, err
	}
	if shieldedActions > maxIOForFee {
		return 0, fmt.Errorf("shielded action count %d exceeds fee calculator bound %d", shieldedActions, maxIOForFee)
	}
	return rule.feeFromSizes(inCount*PkhInputSize, outCount*PkhOutputSize, shieldedActions), nil
}

// CalculateFeeWithMemo estimates fees for transparent-only outputs (including OP_RETURN memos).
// It does not account for Sapling/Orchard actions, so do not use it for shielded transactions.
// Counts above maxIOForFee return an error instead of silently wrapping or
// clamping (Least Authority S4).
func CalculateFeeWithMemo(inCount, outCount uint64, memo string) (uint64, error) {
	if err := validateFeeCounts(inCount, outCount); err != nil {
		return 0, err
	}
	tInBytes := inCount * PkhInputSize
	tOutBytes := outCount * PkhOutputSize
	if len(memo) > 0 {
		tOutBytes += zip317OpReturnOutputSize(len(memo))
	}
	return Zip317Original.feeFromSizes(tInBytes, tOutBytes, 0), nil
}

// CalculateZip317Fee estimates an outbound fee at the original ZIP 317 rate.
func CalculateZip317Fee(inCount uint64, toAddress string, memo string, includeChange bool, height uint32, network Network) (uint64, error) {
	return Zip317Original.CalculateOutboundFee(inCount, toAddress, memo, includeChange, height, network)
}

// CalculateOutboundFee prices the outputs the ZEC builder emits, including
// shielded padding and the optional transparent change output. The Rust
// cross-check uses the same marginal fee.
func (rule Zip317FeeRule) CalculateOutboundFee(inCount uint64, toAddress string, memo string, includeChange bool, height uint32, network Network) (uint64, error) {
	if err := validateFeeCounts(inCount, 0); err != nil {
		return 0, err
	}
	transparentOutputs, opReturnSize, saplingOutputs, orchardActions, err := zip317OutboundComponents(toAddress, memo, includeChange, network)
	if err != nil {
		return 0, err
	}

	tInBytes := inCount * PkhInputSize
	tOutBytes := transparentOutputs*PkhOutputSize + opReturnSize
	goFee := rule.feeFromSizes(tInBytes, tOutBytes, saplingOutputs+orchardActions)
	fee := goFee

	if Zip317RustCrossCheck {
		rustFeeForActions := Zip317Fee
		if rule == Zip317Revision2 {
			rustFeeForActions = Zip2009Fee
		}
		rustFee, rustErr := rustFeeForActions(
			height,
			inCount,
			transparentOutputs,
			opReturnSize,
			saplingOutputs,
			orchardActions,
			network,
		)
		if rustErr != nil {
			log.Warn().Err(rustErr).Msg("zip317 fee check failed; using Go estimate")
		} else {
			if rustFee != goFee {
				log.Info().Msgf("zip317 fee mismatch: go=%d rust=%d; using max", goFee, rustFee)
			}
			if rustFee > fee {
				fee = rustFee
			}
		}
	}

	return fee, nil
}

// zip317OutboundComponents infers ZIP-317 action components from an outbound address and memo.
// It classifies the destination (transparent/sapling/orchard) and optionally adds a change output.
func zip317OutboundComponents(toAddress string, memo string, includeChange bool, network Network) (transparentOutputs uint64, opReturnSize uint64, saplingOutputs uint64, orchardActions uint64, err error) {
	// Fee estimation must mirror what the Rust builder actually emits, and the
	// builder is Sapling-first on both sides of the NU6.3 activation, so this
	// intentionally uses the v130 order regardless of network version.
	var normalized string
	normalized, err = NormalizeAddressForOutboundV130(toAddress, network)
	if err != nil {
		return 0, 0, 0, 0, err
	}

	if includeChange {
		transparentOutputs++
	}

	switch addressKindFromNormalized(normalized) {
	case Transparent, TEX:
		transparentOutputs++
		if len(memo) > 0 {
			opReturnSize = zip317OpReturnOutputSize(len(memo))
		}
	case Sapling:
		// Sapling bundles pad to a minimum of 2 outputs once any Sapling output exists.
		// Count 2 logical outputs to match ZIP-317 action requirements.
		saplingOutputs = 2
	case Orchard, Unified:
		// Orchard bundles are padded to a minimum of 2 actions. This means a
		// single Orchard output still consumes 2 logical actions for ZIP-317.
		orchardActions = 2
	}

	return transparentOutputs, opReturnSize, saplingOutputs, orchardActions, nil
}

func addressKindFromNormalized(addr string) AddressKind {
	if addr == "" {
		return Transparent
	}
	switch addr[0] {
	case 'u':
		return Orchard
	case 'z':
		return Sapling
	}
	if strings.HasPrefix(addr, "tex") {
		return TEX
	}
	return Transparent
}

func zip317OpReturnOutputSize(memoLen int) uint64 {
	if memoLen <= 0 {
		return 0
	}

	// script = OP_RETURN + push opcode/len + memo bytes
	var scriptLen uint64 = 1 // OP_RETURN
	switch {
	case memoLen <= 75:
		scriptLen += 1 + uint64(memoLen) // direct push
	case memoLen <= 255:
		scriptLen += 2 + uint64(memoLen) // OP_PUSHDATA1 + len
	case memoLen <= 65535:
		scriptLen += 3 + uint64(memoLen) // OP_PUSHDATA2 + 2-byte len
	default:
		scriptLen += 5 + uint64(memoLen) // OP_PUSHDATA4 + 4-byte len
	}

	// txout = 8-byte value + CompactSize(scriptLen) + script
	var compactSizeLen uint64 = 1
	switch {
	case scriptLen >= 0x100000000:
		compactSizeLen = 9
	case scriptLen >= 0x10000:
		compactSizeLen = 5
	case scriptLen >= 0xfd:
		compactSizeLen = 3
	}

	return 8 + compactSizeLen + scriptLen
}

func (rule Zip317FeeRule) feeFromSizes(tInBytes, tOutBytes, shieldedActions uint64) uint64 {
	tInActions := zip317CeilDiv(tInBytes, PkhInputSize)
	tOutActions := zip317CeilDiv(tOutBytes, PkhOutputSize)
	logicalActions := max(tInActions, tOutActions) + shieldedActions
	marginalFee := uint64(AddMarginalFee)
	if rule == Zip317Revision2 {
		marginalFee = zip2009MarginalFee
	}
	return max(logicalActions, zip317GraceActions) * marginalFee
}

func zip317CeilDiv(num, den uint64) uint64 {
	if den == 0 {
		return 0
	}
	return (num + den - 1) / den
}

func ValidateAddress(address string, network Network, version semver.Version) error {
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // feat/zec-nu7: also accept ZIP 316 Revision 2 UAs (zu…/tu…)
		return ValidateAddressV136(address, network)
	case version.GTE(semver.MustParse("1.131.0")): // feat/zec-nu63-ironwood: reject orchard-only UAs (ZIP 2006)
		// Gated at 1.131.0 (not 1.130.0, the live network version when this shipped)
		// so the reject flips for the whole validator fleet at the coordinated
		// network-version change instead of per-binary during the rolling upgrade.
		return ValidateAddressV130(address, network)
	case version.GTE(semver.MustParse("1.127.0")): // feat/tex-zec-new
		return ValidateAddressV127(address, network)
	default:
		return ValidateAddressV124(address, network)
	}
}

// NormalizeAddressForOutbound selects the receiver a UA destination is matched
// (and paid) against. The receiver order is consensus-relevant — outbound
// matching in the state machine compares against the normalized form — so it is
// gated on the active network version: all validators flip from the historical
// orchard-first order (v127) to the ZIP 2006 sapling-first order (v130)
// together at the coordinated 1.131.0 network-version change, never per-binary
// during a rolling upgrade.
func NormalizeAddressForOutbound(address string, network Network, version semver.Version) (string, error) {
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // feat/zec-nu7: also accept ZIP 316 Revision 2 UAs
		return NormalizeAddressForOutboundV136(address, network)
	case version.GTE(semver.MustParse("1.131.0")): // feat/zec-nu63-ironwood: ZIP 2006 sapling-first order
		return NormalizeAddressForOutboundV130(address, network)
	default:
		return NormalizeAddressForOutboundV127(address, network)
	}
}

// ErrNoTransparentReceiver means a destination has no transparent receiver,
// so it cannot be paid once Sapling outputs are disabled.
var ErrNoTransparentReceiver = errors.New("address has no transparent receiver")

// NormalizeAddressForTransparentOutbound is NormalizeAddressForOutbound once
// MAYAChain pays transparent receivers only (mimir ZECSaplingOutputsDisabled).
// From NU8, ZIP 219 makes a Sapling output funded from a transparent input
// consensus-invalid, and ZIP 2006 already did so for Orchard from NU6.3. MAYA
// vaults hold transparent funds, so an outbound can only pay:
//   - a transparent or TEX address: its transparent receiver, as before;
//   - a unified address with a transparent receiver: that receiver, instead
//     of the Sapling receiver NormalizeAddressForOutbound prefers.
//
// A Sapling address, or a unified address without a transparent receiver,
// returns ErrNoTransparentReceiver. Address validity follows
// NormalizeAddressForOutbound at version, so the result is consensus-relevant
// like it. The receiver is extracted with the decoder of the same rules:
// TransparentReceiverForOutboundV1355 (the pre-1.136 library, paired with
// NormalizeAddressForOutboundV130) below 1.136.0, and
// TransparentReceiverForOutboundV136 (paired with
// NormalizeAddressForOutboundV136) from 1.136.0. An address that passes the
// validity check therefore never fails the extraction for a decoder
// difference.
func NormalizeAddressForTransparentOutbound(address string, network Network, version semver.Version) (string, error) {
	if _, err := NormalizeAddressForOutbound(address, network, version); err != nil {
		return "", err
	}
	var (
		receiver string
		err      error
	)
	if version.GTE(semver.MustParse("1.136.0")) {
		receiver, err = TransparentReceiverForOutboundV136(address, network)
	} else {
		receiver, err = TransparentReceiverForOutboundV1355(address, network)
	}
	if err != nil || receiver == "" {
		return "", fmt.Errorf("%w: %s", ErrNoTransparentReceiver, address)
	}
	return receiver, nil
}

// IsTransparentReceiver reports whether address is a single transparent
// (P2PKH or P2SH) receiver on network, the only output kind the builder emits
// without a shielded bundle. A TEX address, a unified address (even one with a
// transparent receiver, which the builder would pay Sapling-first) and any
// shielded address are not.
func IsTransparentReceiver(address string, network Network) bool {
	if _, err := TransparentScript(address, network); err != nil {
		return false
	}
	_, uaErr := DeriveUnifiedAddressComponents(address, network)
	return uaErr != nil
}

func IsOrHasValidTransparentAddress(address string, network Network, version semver.Version) bool {
	var (
		has bool
		err error
	)
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // feat/zec-nu7: also accept ZIP 316 Revision 2 UAs
		has, err = IsOrHasTransparentV136(address, network)
	case version.GTE(semver.MustParse("1.127.0")): // feat/tex-zec-new
		has, err = IsOrHasTransparentV127(address, network)
	default:
		has, err = IsOrHasTransparentV125(address, network)
	}
	return err == nil && has
}

// IsShieldedSource reports whether address is a Sapling address or a unified
// address with a shielded receiver. From 1.136.0 it also accepts ZIP 316
// Revision 2 unified addresses (zu…/tu…).
func IsShieldedSource(address string, network Network, version semver.Version) bool {
	var ok bool
	var err error
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // feat/zec-nu7
		ok, err = ValidateShieldedSourceV136(address, network)
	default:
		ok, err = ValidateShieldedSource(address, network)
	}
	return err == nil && ok
}
