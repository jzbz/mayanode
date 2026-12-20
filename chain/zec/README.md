# Maya ZEC Lib

This library provides the necessary functionality for Bifrost to interact with the Zcash blockchain. It uses Rust for core Zcash operations (via zcash_primitives and related crates) and exposes a Go API via UniFFI bindings.

## Architecture

This is a hybrid Rust/Go implementation:

- **Go Frontend**: Implements the `UTXOClient` interface to integrate with Bifrost
- **Rust Backend**: Handles core Zcash transaction building and signing logic
- **UniFFI Bridge**: Provides cross-language interoperability between Go and Rust

## Features

- Transparent and shielded (Sapling/Orchard) support via Rust core
- Transaction building and signing with Zcash consensus rules
- ZIP-317 fee calculation
- Output Viewing Key (OVK) generation for verification/auditing
- Compatible with Maya Protocol's Threshold Signature Scheme (TSS)

Notes

- Shielded flows (send/decrypt/witness) are compiled when the `shielded` feature is enabled (default via the helper script). End-to-end tests require Docker.

## Requirements

### Common Requirements

1. Install [cargo/rust](https://doc.rust-lang.org/cargo/getting-started/installation.html)

### For Go Bindings

1. Install [go-1.22.1](https://go.dev/doc/manage-install) or later
2. Install [`uniffi-bindgen-go`](https://github.com/NordSecurity/uniffi-bindgen-go?tab=readme-ov-file#how-to-install)

```bash
cargo install uniffi-bindgen-go --git https://github.com/NordSecurity/uniffi-bindgen-go --tag v0.2.0+v0.25.0
```

## Building

The library supports multiple build targets and can be built using either Make or the build script.

### Using Make (Recommended)

```bash
# Build all targets (Go and Node.js)
make all

# Build only Go bindings
make go

# Clean build artifacts
make clean

# Run tests
make test

# See all available targets
make help
```

### Using build.sh

```bash
# Build all targets
./build.sh

# Build only Go bindings
./build.sh --target go

# Build all and delete target directory
./build.sh --target all --delete-target
```

Build features

- The helper honors `ZEC_FEATURES` to select Cargo features (default: `"uniffi shielded e2e"`).
- Accepted tokens: `uniffi`, `shielded`, `e2e`.
  - `e2e` implies `shielded` and enables integration test helpers; it also runs Docker-based E2E where applicable.
  - `regtest` is not accepted as a build feature.

Examples

```bash
# Go, shielded enabled (no E2E)
ZEC_FEATURES="uniffi shielded" ./build.sh -t go

# Go, run E2E (Docker required)
ZEC_FEATURES="e2e" ./build.sh -t go

# Node.js bindings (unit tests only)
ZEC_FEATURES="uniffi shielded" ./build.sh -t node

# Node.js with E2E (Docker required)
ZEC_FEATURES="e2e" ./build.sh -t node
```

Both methods will:

- Compile the Rust library with appropriate features
- Generate language-specific bindings
- Copy artifacts to the correct locations
- Run basic tests to verify the build

## Key Components

- **interface.udl**: UniFFI interface definition
- **tx.rs**: Zcash transaction handling logic
- **addr.rs**: Address validation and encoding
- **network.rs**: Network parameter definitions
- **error.rs**: Error type definitions
- **config.rs**: Configuration for provers and loggers

## Language Bindings

This library provides bindings for multiple languages:

### Go Bindings

The primary integration with Bifrost uses Go bindings generated via UniFFI.

#### Installation

```bash
cd ts/
npm install
npm run build
```

#### Usage

```typescript
import {
  initZecLib,
  validateZecAddress,
  buildPartialTx,
  Network,
} from "@mayaprotocol/zec-napi";

// Initialize library
initZecLib();

// Validate address
validateZecAddress("tmP9jLgTnhDdKdWJCm4BT2t6acGnxqP14yU", Network.Test);
```

## End-to-End Testing

The js lib include comprehensive E2E tests that run against a real Zcash regtest network.

### Quick Start E2E Testing

```bash
cd js/

# Install dependencies
npm install

# Build bindings
npm run build

# Start regtest network
npm run regtest:up

# Wait for setup (check logs)
npm run regtest:logs

# Run E2E tests
npm run test:e2e

# Cleanup
npm run regtest:down
```

### E2E Test Coverage

The E2E tests validate:

- ✅ **Network Connectivity** - Connect to Zcash regtest node
- ✅ **Address Management** - Validate addresses, check balances, fetch UTXOs
- ✅ **Transaction Building** - Create transactions from real UTXO data
- ✅ **NAPI Integration** - Rust bindings work with real blockchain data
- ✅ **Error Handling** - Proper error responses for invalid operations
- ✅ **Blockchain Operations** - Generate blocks, fetch transaction details

### Test Environment

The E2E tests use Docker to run a Zcash regtest node with:

- Pre-funded test addresses
- RPC interface on `localhost:18232`
- Automated setup with 150+ blocks
- Test transactions with real UTXOs

For detailed E2E testing instructions, see [`ts/E2E_TESTING.md`](ts/E2E_TESTING.md).

### Development Workflow

```bash
# Unit tests (fast, mocked)
cd ts/ && npm test -- src/__tests__/mock.test.ts

# Integration tests
cd ts/ && npm test -- --testPathIgnorePatterns=regtest-e2e

# Full E2E validation
cd ts/ && npm run regtest:up && npm run test:e2e && npm run regtest:down
```

## ZEC 1.133 signing rollout

Upgrade MAYANode before Bifrost. Activated fresh attempts require historical
MAYA version and agreed-ZEC-height queries with their requested-height headers.

Before activation, fresh payments keep expiry zero to match v1.132.4 signing
digests. Upgraded Bifrost nodes skip new consolidation. Existing checkpoints
and signed bytes replay exactly; activation never rewrites their inputs,
height, expiry or outputs.

After activation, fresh attempts use the scheduled MAYA block's agreed ZEC
height, with expiry 35 ZEC blocks later. The transaction seed remains fixed
during retry; TSS uses its existing live-height party-selection policy.
Nodes on opposite 20-MAYA-block boundaries can form different parties and
need to retry. A new round can choose the same leader again.

### Expiry and local recovery

Signing and broadcasting stop at expiry. Local retirement waits until expiry
plus **10 ZEC blocks** and checks the canonical transaction ID:

- Mined: persist the payment cache marker before releasing the reservation.
  A saved consolidation journal can then complete.
- Unmined: clear the matching payment cache and release the attempt's inputs.
  A saved consolidation can retire.
- Lookup failed or ambiguous: retain the evidence and retry later.

The ten-block margin is about 12.5 minutes at the target block interval. It is
a reorganization allowance, not a guarantee against deeper reorganizations.
It does not depend on MAYA already having observed the payment. The scanner
applies the same reconciliation to reservations left by dropped queue items.

A dropped attempt can therefore keep inputs reserved and block later payments
from that vault until expiry plus ten, especially when it reserved the vault's
available inputs. The 35-block lifetime plus ten-block margin is about 56
minutes from the agreed ZEC reference at target block spacing; it is not a
wall-clock deadline. MAYA may attempt a reschedule to another funded vault
earlier. Confirmation errors or stalled scanning can extend the local wait.

If the agreed ZEC reference stops advancing while the local ZEC tip moves,
newly scheduled attempts can already be expired and retire without signing.
A later reschedule needs a sufficiently recent reference. The live restart
test reached this case on its first reschedule while mining and observation
were being paused and resumed.

### Legacy exception and remaining limits

Reservations and spent markers with missing or zero expiry keep v1.132.4's
configured age-pruning rule (MaxReorgRescanBlocks, default 72 blocks). Age alone does not invalidate a transaction; this is
an inherited risk, not evidence-based retirement. Old signer-cache entries
without expiry are retained. Finite-expiry records without a stored transaction
ID are also retained until a saved checkpoint can reconcile them.

#### Upgrading an earlier MR test deployment

Earlier !856 builds could persist finite expiry without the canonical
transaction ID. Released v1.132.4 did not create that finite-expiry format.
Inventory and back up the affected Bifrost databases before upgrading a test
deployment that ran an earlier MR image.

Do not delete these records merely because expiry plus ten or the legacy age
has passed: the original may already have paid without a MAYA observation.
Restore and replay its saved checkpoint or signed payload so the client can
look up its canonical ID and reconcile normally. If that evidence is missing,
retain the record for operator investigation; this release does not provide
an automatic migration for it.

For a disposable cluster with only test funds, a one-time alternative is to
stop the whole cluster and recreate MAYA, ZEC and Bifrost state together from
fresh genesis. Never reset just the Bifrost database while retaining a funded
vault on an existing chain. A shared or persistent staging deployment needs
the checkpoint/transaction reconciliation above instead of a blanket reset.

#### Other legacy limits

A saved zero-expiry checkpoint remains exact and never expires by age. In
particular, pruning its UTXO reservation does not delete a consolidation
journal. An unresolved journal needs operator investigation; deleting it is
not an automatic recovery procedure.

This change does not coordinate payments from different vaults or reconcile
different checkpoints for the same outbound. MAYA may reschedule before an
earlier transaction expires. Finite expiry bounds the original transaction's
mining window, but does not establish that every interaction is safer than
v1.132.4. A consensus reschedule gate and durable deferred-outbound handling
remain separate work.

A global chain halt pauses scanning and therefore background reconciliation.
Do not expect expiry cleanup to advance while that halt remains active.
If ZEC itself advances during the halt, allow scanning and agreed-height
reporting to catch up before expecting fresh attempts to sign successfully.
