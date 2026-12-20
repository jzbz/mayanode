# MAYAChain Node (mayanode)

Decentralized cross-chain liquidity protocol built on Cosmos SDK. Enables native
asset swaps across blockchains without wrapped tokens or centralized custody.

## Architecture

**MAYANode** — Cosmos SDK state machine (`x/mayachain/`) managing pools, swaps, bonds,
vaults, and network governance. Validators run nodes that observe external chains and
sign outbound transactions.

**Bifrost** — Bridge daemon (`bifrost/`) connecting MAYAChain to external blockchains.
Each supported chain has a **chain client** (`bifrost/pkg/chainclients/`) implementing
observation (inbound txs) and signing (outbound txs).

**TSS (Threshold Signature Scheme)** — Validators collectively sign transactions using
threshold signatures (`bifrost/tss/`). No single validator holds a full private key.
Vault key shares rotate during **churn** (validator set changes).

**Vaults** — Asgard vaults hold pooled funds. During churn, funds migrate from retiring
vaults to new ones. Yggdrasil vaults are per-validator funding vaults for fast outbound.

## Supported Chains

Bitcoin, Dash, Zcash (UTXO via `bifrost/pkg/chainclients/utxo/`), Ethereum, Arbitrum, BNB Smart Chain
(EVM via `bifrost/pkg/chainclients/evm/`), Binance Chain, Kuji (Cosmos SDK), THORChain,
Radix.

## Repository Structure

```text
x/mayachain/          Cosmos module — handlers, keepers, managers, types, queries
  keeper/             State read/write (KVStore)
  types/              Protobuf message types and codec registration
  handler_*.go        Transaction handlers (swap, add_liquidity, bond, etc.)
  manager_*_v*.go     Versioned manager implementations (gas, network, slasher, etc.)
bifrost/              Bridge daemon
  pkg/chainclients/   Chain-specific clients (bitcoin, evm, utxo, radix, etc.)
  blockscanner/       Generic block scanning
  observer/           Transaction observation pipeline
  signer/             Outbound transaction signing
  tss/                Threshold signature scheme integration
  mayaclient/         Client for communicating with MAYANode
common/               Shared types — Chain, Asset, Address, Coin, PubKey, Tx
proto/                Protobuf definitions
config/               Node configuration defaults
constants/            Network constants and mimir overrides
build/                Docker compose files and build scripts
ci/                   CI dockerfiles
test/
  regression/         Full-node regression test suites (34 suites)
  simulation/         State machine simulation tests
  smoke/              Python smoke tests
docs/
  architecture/       ADRs (Architecture Decision Records)
  governance/         PGPs (Protocol Governance Proposals)
  newchain.md         Guide for adding new chain integrations
  mimir.md            Governance parameter documentation
tools/                CLI utilities (generate, analyze, evm, pubkey2address)
```

## Build & Test

```bash
make protob              # Generate protobuf Go code
make build               # Build mayanode and bifrost binaries
make install             # Install to $GOBIN

make test                # Unit tests (excludes go-tss)
make test-coverage       # Unit tests with coverage report
make test-race           # Race condition detection
make test-regression     # Full regression suite (Docker)
make test-simulation     # State machine simulation (Docker)
make smoke               # Python smoke tests (Docker)

make lint                # Lint with trunk
make lint-ci             # CI lint variant
make format              # Auto-format with gofumpt

make run-mocknet         # Start local mocknet
make stop-mocknet        # Stop mocknet
make reset-mocknet       # Restart mocknet
```

## Code Review Guidelines

### Security-Sensitive Areas (require extra scrutiny)

- **Handlers** (`x/mayachain/handler_*.go`) — validate all memo fields, amounts, and
  authorization. Every handler must check `msg.ValidateBasic()` and verify the signer.
- **Managers** (`x/mayachain/manager_*_v*.go`) — fund movements, gas calculations,
  slashing logic. Rounding errors here can drain pools.
- **Keeper methods** (`x/mayachain/keeper/`) — state mutations must be atomic and
  consistent. Check that `Set*` calls match corresponding `Get*` expectations.
- **TSS signing** (`bifrost/tss/`, `bifrost/signer/`) — key material handling, signature
  validation. Never log or expose key shares.
- **Chain clients** (`bifrost/pkg/chainclients/`) — transaction parsing must handle
  malformed or adversarial on-chain data without panicking.
- **Vault management** — churn migration, Yggdrasil funding/return. Incorrect vault
  accounting can lock or lose funds.

### Common Patterns

- **Versioned managers**: New network behavior goes in a new `manager_*_vN.go` file.
  The version switch is in the corresponding manager factory. Do NOT modify old versions.
- **Handler structure**: `handler_<action>.go` implements `MsgHandler` interface with
  `validate()` and `handle()` methods. Always check node status and halt conditions.
- **Cosmos SDK conventions**: Use `cosmos.Uint` for amounts (not `big.Int`). Use `ctx`
  (sdk.Context) for all state access. Events via `ctx.EventManager().EmitEvent()`.
- **Error handling**: Return `fmt.Errorf` with context. Never swallow errors in handlers
  or keepers. Bifrost chain clients should log and continue on non-fatal observation errors.
- **Memo parsing** (`x/mayachain/memo/`): Memos encode intent (SWAP, ADD, BOND, etc.).
  Always validate memo fields match the transaction.

### What to Flag in Reviews

- State changes without proper validation or authorization checks
- Missing `ValidateBasic()` on messages
- Hardcoded values that should be constants or mimir-controlled
- Panics in Bifrost code (must be handled gracefully)
- Gas estimation changes (can cause stuck outbound transactions)
- Changes to vault/pool accounting math
- New chain client methods that don't handle network errors
- Protobuf field additions without migration logic

## Adding a New Chain

See `docs/newchain.md` for the full checklist. Summary:

1. Define chain/asset constants in `common/`
2. Implement `ChainClient` interface in `bifrost/pkg/chainclients/`
3. Add address parsing in `common/address.go`
4. Add gas asset and gas pricing in `common/chain.go`, `common/gas.go`
5. Add Docker compose config in `build/docker/components/`
6. Add smoke test fixtures
7. Update node-launcher helm charts (separate repo)

## CI/CD

GitLab CI pipeline stages: `fork` → `generate` → `test` → `build` → `long-test`

### Claude AI Integration (Windmill)

`@claude <instructions>` on an issue or MR triggers a Windmill flow that:

- **Issues:** Clones repo, runs Claude with file-only tools, pushes branch, opens
  Draft MR, comments on issue with results.
- **MRs:** Clones repo, runs Claude review, posts review comment on MR.

The flow (3 steps: validate, clone+run, post results) lives entirely in Windmill.
Claude only gets `Read Edit Write Grep Glob` — no shell access. Git push and GitLab
API calls are handled deterministically by the surrounding automation.
