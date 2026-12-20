# ZEC Go Library

Low-level Zcash library for Go, providing comprehensive Zcash functionality through Rust FFI bindings. This library enables transparent and shielded transaction support with high performance and security.

## Overview

This package provides a comprehensive set of Zcash primitives and utilities, leveraging the Rust `librustzcash` implementation through CGO/UniFFI bindings for optimal performance and security. Both transparent and shielded (Sapling/Orchard) transaction flows are supported, including unified address helpers and memo tooling.

### Key Features

- Transparent, Sapling, and Orchard transaction support exposed through Go.
- Rust-powered cryptography via UniFFI bindings for performance and safety.
- Unified/TEX address utilities: derivation, inbound metadata, validation, and transparent normalization helpers.
- Shielded note scanning, witness construction, memo decryption, and shielded-to-transparent sends.
- Build tooling for production, simulation, and end-to-end testing variants.

## Installation

```go
import "gitlab.com/mayachain/mayanode/chain/zec/go/zec"
```

## Platform Support

- Linux x64/ARM64
- macOS x64/ARM64
- Windows x64 (`./build.sh` automates Linux/macOS; Windows requires a manual build)

## Building the Rust library

The Go package links against the Rust shared library placed under `lib/`. Use `chain/zec/build.sh` to build and copy the correct variant.

### Default build matrix

Running the helper without overriding `ZEC_FEATURES` produces all Go variants:

```bash
cd chain/zec
./build.sh -t go
```

This builds:

- **Production** (`lib/libzec.a`): `ZEC_FEATURES="uniffi"`.
- **Simulation** (`lib/sim/libzec.a`): `ZEC_FEATURES="uniffi shielded"`.
- **E2E test** (kept in `target/release`, runs Docker integration tests): `ZEC_FEATURES="e2e"`; skip with `SKIP_E2E=1`.

The helper regenerates the UniFFI bindings, copies the static libraries into `lib/` or `lib/sim/`, and runs the Go unit tests with explicit CGO link flags.

### Custom builds

Set `ZEC_FEATURES` to select a single feature set:

```bash
cd chain/zec
ZEC_FEATURES="uniffi shielded" ./build.sh -t go     # shielded-enabled library only
ZEC_FEATURES="uniffi" ./build.sh -t go              # transparent-only
ZEC_FEATURES="e2e" ./build.sh -t go                 # run E2E suite (implies shielded)
```

Additional knobs:

- `SKIP_E2E=1` skips Docker-based integration tests.
- `DELETE_TARGET=true` removes `target/` after the build.
- `./build.sh -t node` builds the Node.js NAPI bindings instead.

### Using with simulation (mocknet)

Simulation binaries link against `lib/sim/libzec.*`. Build the shielded variant before running simulations:

```bash
cd chain/zec
ZEC_FEATURES="uniffi shielded" ./build.sh -t go

cd ../..    # repository root
make test-simulation
```

This ensures the simulation environment picks up the shielded-enabled shared library.

## Go API Reference

The Go package exposes the following high-level entrypoints:

### Initialization

```go
// Initialize the Rust-backed library (call once before using other APIs).
func InitZec() error
```

Initialises the Rust library and logging; call once before other APIs.

### Account & Key Management

```go
// Derive Zcash account (transparent + shielded addresses) from BIP39 mnemonic.
func DeriveAccountFromMnemonic(mnemonic string, network Network) (ZecAccount, error)

// Extract the output viewing key (OVK) material from the vault public key.
func GetOvk(vault []byte) ([]byte, error)

// Derive unified address, receivers, and viewing keys from a mnemonic.
func DeriveInboundShieldedInfo(mnemonic string, network Network) (InboundShieldedInfo, error)

// Convert a unified full viewing key (UFVK) into its unified incoming viewing key (UIVK).
func DeriveUivkFromUfvk(ufvk string, network Network) (string, error)

// Split a UIVK into Sapling/Orchard incoming viewing keys.
func DeriveIvksFromUivk(uivk string, network Network) (ShieldedIvks, error)

// Validate that a UIVK corresponds to a given unified address.
func UivkMatchesUnifiedAddress(uivk string, unifiedAddress string, network Network) (bool, error)

// Decompose a unified address into its component receivers.
func DeriveUnifiedAddressComponents(unifiedAddress string, network Network) (UnifiedAddressComponents, error)
```

`InboundShieldedInfo` packages the unified address, receivers, and viewing keys derived from a mnemonic.

### Address Helpers

```go
// Validate any supported Zcash address for the specified network/version.
func ValidateAddress(address string, network Network, version semver.Version) error

// Legacy validator targeting the v1 address ruleset.
func ValidateAddressV1(address string, network Network) error

// Validator mirroring the v1.124 ruleset
func ValidateAddressV124(address string, network Network) error

// Validator mirroring the v1.127 ruleset (TEX enabled).
func ValidateAddressV127(address string, network Network) error

// Check whether the address is (or contains) a shielded-source marker.
func ValidateShieldedSource(address string, network Network) (bool, error)

// Check whether the address is transparent or the UA contains one.
func IsOrHasTransparent(address string, network Network) (bool, error)

// Convenience helper for transparent-only check with boolean result.
func IsOrHasValidTransparentAddress(address string, network Network, version semver.Version) bool

// Transparent address predicate used in v1.124 workflows.
func IsTransparentAddressV124(address string, network Network) bool

// Extract the transparent receiver from TEX or unified addresses when present.
func NormalizeTransparentZcashAddress(address string) string

// Derive a Zcash transparent address from a Cosmos secp256k1 bech32 pubkey.
func NewAddressWitnessPubKeyHash(pks string, params *NetworkParams) (string, error)
```

### Transaction Construction

```go
// Build a partial transaction, populating sighashes and txid.
func BuildPtx(vault []byte, ptx PartialTx, network Network) (PartialTx, error)

// Attach signatures to a partial transaction and produce final serialization.
func ApplySignatures(vault []byte, ptx PartialTx, signatures [][]byte, network Network) ([]byte, error)

// Compute the transaction id from a partial transaction (pre-signing).
func ComputeTxid(vault []byte, ptx PartialTx, network Network) (string, error)
```

`vault` is the vault public key material used by the Rust signing primitives.

### Witness & Shielded Sends

```go
// Build the Sapling witness data from historical blocks.
func BuildWitnessFromBlocks(
    mnemonic string,
    network Network,
    diversifier []byte,
    value uint64,
    rseed []byte,
    zip212 bool,
    blocksTxs [][][]byte,
    branchIdAtAnchor BranchId,
    expectedRoot *[]byte,
) (WitnessParts, error)

// Build the Orchard witness data from historical blocks.
func BuildOrchardWitnessFromBlocks(
    mnemonic string,
    network Network,
    diversifier []byte,
    value uint64,
    rseed []byte,
    rho []byte,
    cmx []byte,
    blocksTxs [][][]byte,
    branchIdAtAnchor BranchId,
    expectedRoot *[]byte,
) (OrchardWitnessParts, error)

// Spend Sapling notes to a transparent output (unshield).
func SendFromSaplingToTransparent(
    mnemonic string,
    network Network,
    notesToSpend []SpendableNote,
    toTransparentAddress string,
    anchorBytes []byte,
    targetHeight uint32,
    memo *string,
) ([]byte, error)

// Spend Orchard notes to a transparent output (unshield).
func SendFromOrchardToTransparent(
    mnemonic string,
    network Network,
    notesToSpend []OrchardSpendableNote,
    toTransparentAddress string,
    anchorBytes []byte,
    targetHeight uint32,
    memo *string,
) ([]byte, error)

// Spend Sapling notes, sending to a shielded recipient with memo.
func SendSaplingShieldedMemo(
    mnemonic string,
    network Network,
    notesToSpend []SpendableNote,
    toTransparentAddress string,
    toShieldedAddress string,
    anchorBytes []byte,
    targetHeight uint32,
    memo string,
) ([]byte, error)

// Spend Orchard notes, sending to a shielded recipient with memo.
func SendOrchardShieldedMemo(
    mnemonic string,
    network Network,
    notesToSpend []OrchardSpendableNote,
    toTransparentAddress string,
    toShieldedAddress string,
    anchorBytes []byte,
    targetHeight uint32,
    memo string,
) ([]byte, error)
```

### Decryption & Memo Helpers

```go
// Decrypt Sapling notes found in a transaction for the provided mnemonic.
func DecryptNotesInTx(mnemonic string, network Network, txBytes []byte, minedHeight uint32) ([]DecryptedNote, error)

// Decrypt Orchard notes found in a transaction for the provided mnemonic.
func DecryptOrchardNotesInTx(mnemonic string, network Network, txBytes []byte, minedHeight uint32) ([]OrchardDecryptedNote, error)

// Attempt to decrypt a Sapling memo given the incoming viewing key.
func TryDecryptSaplingMemo(txBytes []byte, ivkBytes []byte, minedHeight uint32, network Network) (*[]byte, error)

// Attempt to decrypt an Orchard memo given the incoming viewing key.
func TryDecryptOrchardMemo(txBytes []byte, ivkBytes []byte, minedHeight uint32, network Network) (*[]byte, error)

// High-level Sapling memo helper returning trimmed UTF-8 text.
func DecryptSaplingMemo(txBytes, ivkBytes []byte, minedHeight uint32, network Network) (string, error)

// High-level Orchard memo helper returning trimmed UTF-8 text.
func DecryptOrchardMemo(txBytes, ivkBytes []byte, minedHeight uint32, network Network) (string, error)
```

`TryDecrypt*` returns the raw memo bytes (`nil` when nothing decrypts); `Decrypt*` returns trimmed UTF-8 strings with the 512-byte cap enforced.

### Utilities

```go
// Convert a floating-point ZEC amount into zatoshis (*big.Int).
func ZecToZats(zec float64) (*big.Int, error)

// Convert a floating-point ZEC amount into a Cosmos SDK Uint.
func ZecToUint(zec float64) (cosmos.Uint, error)

// Compute the ZIP-317 fee using the configured base/marginal values.
func CalculateFee(inCount, outCount uint64) uint64

// Compute the ZIP-317 fee, accounting for memo-induced output overhead.
func CalculateFeeWithMemo(inCount, outCount uint64, memo string) uint64

// Compute ZIP-317 fee for outbound txs using address-aware output classification.
// Performs an optional Rust cross-check internally (controlled by a package constant).
func CalculateZip317Fee(inCount uint64, toAddress string, memo string, includeChange bool, height uint32, network Network) (uint64, error)
```

`CalculateFee` follows ZIP-317 conventional fee rules using standard P2PKH sizes. `CalculateFeeWithMemo` adjusts for transparent OP_RETURN memo overhead.

## Types

```go
// Network options exposed via UniFFI.
type Network uint

const (
    NetworkMain    Network = 1
    NetworkRegtest Network = 2
    NetworkTest    Network = 3
)

// Branch identifiers for network upgrades.
type BranchId uint

const (
    BranchIdOverwinter BranchId = 1
    BranchIdSapling    BranchId = 2
    BranchIdBlossom    BranchId = 3
    BranchIdHeartwood  BranchId = 4
    BranchIdCanopy     BranchId = 5
    BranchIdNu5        BranchId = 6
    BranchIdNu6        BranchId = 7
    BranchIdNu61       BranchId = 8
    BranchIdNu62       BranchId = 9
)

// Zcash account representation including transparent and shielded receivers.
type ZecAccount struct {
    PrivateKey  []byte // 32-byte spending key (transparent)
    PublicKey   []byte // 33-byte compressed public key
    Index       uint32 // Derivation index
    Transparent string // P2PKH transparent address
    Tex         string // TEX transparent address (if enabled)
    Sapling     string // Sapling shielded address
    Orchard     string // Orchard shielded address
    Unified     string // Unified address containing receivers
}

// Spendable transparent input descriptor.
type Utxo struct {
    Txid   string // Transaction ID (hex)
    Height uint32 // Block height
    Vout   uint32 // Output index
    Script string // Locking script (hex)
    Value  uint64 // Amount in zatoshis
}

// Transparent transaction output.
type Output struct {
    Address string // Destination address
    Amount  uint64 // Amount in zatoshis
    Memo    string // Optional memo payload
}

// Partial transaction passed between builder and signer.
type PartialTx struct {
    Height       uint32   // Current block height
    Txid         []byte   // Pre-computed txid bytes
    Inputs       []Utxo   // Transparent inputs
    Outputs      []Output // Transparent outputs
    Fee          uint64   // Fee in zatoshis
    Sighashes    [][]byte // Sighashes to be signed
    ExpiryHeight uint32   // Expiry height (0 = none)
    Version      uint32   // Transaction version (e.g. 5)
}

// Sapling spendable note with witness data.
type SpendableNote struct {
    Diversifier []byte // 11-byte diversifier
    Value       uint64 // Value in zatoshis
    Rseed       []byte // 32-byte randomness seed
    Zip212      bool   // ZIP-212 indicator
    Witness     []byte // Serialized Merkle witness
}

// Orchard spendable note with witness data.
type OrchardSpendableNote struct {
    Diversifier []byte // 11-byte diversifier
    Value       uint64 // Value in zatoshis
    Rseed       []byte // 32-byte randomness seed
    Rho         []byte // 32-byte rho (nullifier seed)
    Witness     []byte // Serialized Merkle witness
    Cmx         []byte // 32-byte note commitment
    AddrBytes   []byte // Raw address bytes
}

// Sapling witness response.
type WitnessParts struct {
    WitnessBytes []byte // Serialized witness
    AnchorBytes  []byte // Anchor bytes for spend
}

// Orchard witness response.
type OrchardWitnessParts struct {
    WitnessBytes []byte // Serialized witness
    AnchorBytes  []byte // Anchor bytes for spend
}

// Decrypted Sapling note components.
type DecryptedNote struct {
    Diversifier []byte // 11-byte diversifier
    Value       uint64 // Value in zatoshis
    Rseed       []byte // 32-byte randomness seed
    Zip212      bool   // ZIP-212 indicator
}

// Decrypted Orchard note components.
type OrchardDecryptedNote struct {
    Diversifier []byte // 11-byte diversifier
    Value       uint64 // Value in zatoshis
    Rseed       []byte // 32-byte randomness seed
    Rho         []byte // 32-byte rho (nullifier seed)
    Cmx         []byte // 32-byte commitment
    AddrBytes   []byte // Raw address bytes
}

// Unified inbound shielded data derived from mnemonic.
type InboundShieldedInfo struct {
    Ua              string // Unified address
    SaplingReceiver string // Sapling receiver
    OrchardReceiver string // Orchard receiver
    Uivk            string // Unified incoming viewing key
    SaplingIvk      string // Sapling incoming viewing key
    OrchardIvk      string // Orchard incoming viewing key
}

// Sapling/Orchard viewing key pair.
type ShieldedIvks struct {
    SaplingIvk string // Sapling incoming viewing key
    OrchardIvk string // Orchard incoming viewing key
}

type UnifiedAddressComponents struct {
    Unified     string  // Original unified address (normalized)
    Transparent *string // Transparent receiver, if present
    Tex         *string // TEX receiver derived from P2PKH, if available
    Sapling     *string // Sapling receiver (shielded builds only)
    Orchard     *string // Orchard receiver (shielded builds only)
}

// Network-specific parameters for transparent derivation.
type NetworkParams struct {
    Name                        string  // Human-readable network label
    Net                         Network // Network identifier
    P2PKHPrefix                 []byte  // P2PKH transparent prefix
    P2SHPrefix                  []byte  // P2SH transparent prefix
    ShieldedSourceMarkerAddress string  // Shielded-source marker address
}
```

`NetworkParams` helpers `MainNetParams` and `RegtestNetParams` are provided for convenience.

## Error Handling

All UniFFI calls return `*ZecError` variants. Use `errors.Is` with the exported sentinels:

```go
var ErrZecErrorGenericError = fmt.Errorf("ZecErrorGenericError")
var ErrZecErrorInvalidVaultPubkey = fmt.Errorf("ZecErrorInvalidVaultPubkey")
var ErrZecErrorInvalidAddress = fmt.Errorf("ZecErrorInvalidAddress")
var ErrZecErrorInitError = fmt.Errorf("ZecErrorInitError")
var ErrZecErrorInvalidMemo = fmt.Errorf("ZecErrorInvalidMemo")
var ErrZecErrorInvalidAmount = fmt.Errorf("ZecErrorInvalidAmount")
var ErrZecErrorInvalidOvk = fmt.Errorf("ZecErrorInvalidOvk")
var ErrZecErrorScanError = fmt.Errorf("ZecErrorScanError")
var ErrZecErrorNonTransparentRefundAddress = fmt.Errorf("ZecErrorNonTransparentRefundAddress")
```

## Usage Examples

### Basic initialization and account derivation

```go
package main

import (
    "fmt"
    "log"

    "gitlab.com/mayachain/mayanode/chain/zec/go/zec"
)

func main() {
    if err := zec.InitZec(); err != nil {
        log.Fatalf("init zec: %v", err)
    }

    mnemonic := "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"

    account, err := zec.DeriveAccountFromMnemonic(mnemonic, zec.NetworkRegtest)
    if err != nil {
        log.Fatalf("derive account: %v", err)
    }

    fmt.Printf("Transparent: %s\n", account.Transparent)
    fmt.Printf("Unified: %s\n", account.Unified)

    inbound, err := zec.DeriveInboundShieldedInfo(mnemonic, zec.NetworkRegtest) // requires shielded features
    if err != nil {
        log.Fatalf("derive inbound: %v", err)
    }
    fmt.Printf("UA OVK: %s\n", inbound.Uivk)
}
```

### Building, signing, and finalising a transparent transaction

```go
package main

import (
    "encoding/hex"
    "fmt"
    "log"

    "gitlab.com/mayachain/mayanode/chain/zec/go/zec"
)

func main() {
    if err := zec.InitZec(); err != nil {
        log.Fatal(err)
    }

    account, err := zec.DeriveAccountFromMnemonic(
        "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about",
        zec.NetworkRegtest,
    )
    if err != nil {
        log.Fatal(err)
    }

    ptx := zec.PartialTx{
        Height: 1000,
        Inputs: []zec.Utxo{{
            Txid:   "abcd1234...",
            Vout:   0,
            Script: "76a914...",
            Value:  100000000,
            Height: 999,
        }},
        Outputs: []zec.Output{{
            Address: "tmXYZ...",
            Amount:  99950000,
            Memo:    "",
        }},
        Fee:          50000,
        ExpiryHeight: 0,
        Version:      5,
    }

    built, err := zec.BuildPtx(account.PublicKey, ptx, zec.NetworkRegtest)
    if err != nil {
        log.Fatal(err)
    }
    fmt.Printf("Sighashes: %d\n", len(built.Sighashes))

    // Signatures are produced externally with the vault private key.
    signatures := make([][]byte, len(built.Sighashes))
    for i, sighash := range built.Sighashes {
        signatures[i] = signWithVault(sighash) // implement signing with your vault key
    }

    finalTx, err := zec.ApplySignatures(account.PublicKey, built, signatures, zec.NetworkRegtest)
    if err != nil {
        log.Fatal(err)
    }

    fmt.Printf("TX hex: %s\n", hex.EncodeToString(finalTx))
}
```

### Fee helpers

```go
fee := zec.CalculateFee(2, 2)                       // => 10000 zats under ZIP-317
feeWithMemo := zec.CalculateFeeWithMemo(2, 2, "Hi") // accounts for memo outputs
amount, _ := zec.ZecToUint(0.001)                   // 100000 zats as cosmos.Uint
```

## Network Parameters

Two pre-defined helpers mirror the values in `utils.go`:

```go
var MainNetParams = zec.NetworkParams{
    Name:                        "MainNet",
    Net:                         zec.NetworkMain,
    P2PKHPrefix:                 []byte{0x1C, 0xB8},
    P2SHPrefix:                  []byte{0x1C, 0xBD},
    ShieldedSourceMarkerAddress: "t1RDCnMNpvVMfngtFkEYq38LxD9c7cQHGch",
}

var RegtestNetParams = zec.NetworkParams{
    Name:                        "RegtestNet",
    Net:                         zec.NetworkRegtest,
    P2PKHPrefix:                 []byte{0x1D, 0x25},
    P2SHPrefix:                  []byte{0x1C, 0xBA},
    ShieldedSourceMarkerAddress: "tmF1xjfhsSzhy55dmhorzTnKjtHhZmPKzts",
}
```

## Constants

```go
const ZatoshisPerZEC int64 = 100000000 // 1 ZEC = 100M zatoshis
const BaseRelayFee = 10000             // ZIP-317 minimum conventional fee (10k zats)
const AddMarginalFee = 5000            // ZIP-317 marginal fee per action (5k zats)
const PkhOutputSize = 34               // Approximate P2PKH output size (bytes)
```

## License

MIT
