# MAYANode Simulation Testing Framework

While we have existing test frameworks (unit, regression, smoke), none are able to fully explore the boundaries of the system and the dynamic interactions between all components. Unit tests are narrowly focused with limited usefulness on the majority of logic which relies on complex interactions between components. Regression tests are one layer removed to perform discrete and deterministic tests against the Mayanode state machine - they have proven useful, but remain insufficient to cover the full path from external L1s, through Bifrost, and into Mayanode. Smoke tests were intended to cover this end to end testing, but they fail to capture the dynamic nature of the underlying chain states, making them brittle and difficult to extend. Smoke tests have additional barriers that have prevented ongoing extension to their coverage - namely the static and inter-dependent test definitions, as well as the system being built in Python which requires protobuf changes, mock additions, etcetera to add any new chains.

The goal of the simulation test framework is to provide a revised approach to the smoke test problem. Instead of attempting to replicate the state machine and compare it to a mocknet state, we define independent test sequences similar to regression tests. The simulation tests are not an extension or replacement of regression tests, but rather they are complementary - the delineation being simulation test operations are dynamic instead of discrete numerical checks (ex: get a swap quote for half the account BTC balance -> ETH, send the deposit, ensure the received amount is within some expected range based on the quote). The full test suite will be defined as an execution DAG of tests - operations in each test are executed sequentially, but there are a configurable number of tests run concurrently and the global ordering is intentionally random and interleaved.

The initial implementation will leverage a static actor DAG that runs to completion - like current smoke tests. Future work can extend these static tests with fuzzing to generate a random DAG of arbitrary length to further probe boundaries of the system over a longer duration.

## Running Simulation Tests

Simulation tests can be run with the following command from the repo root:

```bash
make test-simulation
```

This will internally build the simulation framework image, start mocknet, and run the tests from a Docker container with host mode networking to reach the local mocknet.

### ZEC mining cadence

Set `ZEC_BLOCK_TIME=5` when starting the mocknet for a multi-validator run to
mine one ZEC block every five seconds after warm-up. This gives threshold
signing time to complete within the production 35-block expiry window without
slowing the other chains. The first 1,000 ZEC blocks are still mined without a
delay. When unset, ZEC inherits `BLOCK_TIME`, which defaults to one second.

For example, `ZEC_BLOCK_TIME=5 make test-simulation` applies this cadence to the
standard single-node suite. A cluster launcher must pass the same variable to
Docker Compose. Use a separate accelerated run for expiry scenarios; increasing
the mining interval does not change transaction expiry or retry rules.

## Chain Coverage

The static suite enables ADA, ARB, BCH, BSC, BTC, DASH, ETH, SOL, THOR and ZEC.
Bootstrap, insolvency, swap and ragnarok actors derive their chain scope from
`suites/static/config.go`. The suite covers 87 directed swaps between the ten
gas assets (all 90 except SOL to BTC, DASH and ZEC, which are refunded), plus
the ZEC shielded liquidity, swap, refund and memo-limit scenarios.

Radix (XRD) is excluded from simulation clients, account funding and actor
routes. The shared mocknet services and native libraries still support the
production Radix integration and remain build dependencies.

## Design

The simulation test framework will accept a test suite defined as a DAG of actors. Each actor defines operations that are executed sequentially, but may be randomly delayed and interleaved with operations from other concurrently running actors. Unlike regression tests where operations are structs, in the dynamic world of simulation tests every operation is a function which receives config and a mutable state, and returns an error, a bool whether to continue to the next operation in the test, and a bool to mark the test as finished.

Separate from the test actors, we allow definition of watchers. These watchers run asynchrously to check things like invariants and trigger test failure independent of any actor execution.

### Structure

```none
actors/   # one file per actor definition
cmd/      # the executable entry point for the simulation framework
pkg/      # internal packages
suites/   # suites of actors
watchers/ # one file per watcher
```

### Actors

```golang
// Actor is a node in the actor tree, which is processed as a DAG. Each actor has a set
// of operations to execute and a set of children. The actor will execute each operation
// in order until the operation returns Continue = false. If the operation returns
// Finish = true, the actor will stop executing and return the error. Once an actor has
// finished, the children of the actor will be executed. Actors may be appended to other
// actors, which results in the final descendants of the actor being parents of the
// appended actor - blocking the execution of the appended actor until all parents have
// completed, allowing for "fan in" of the execution DAG.
type Actor struct {
	// Name is the name of the actor.
	Name string

	// Timeout is the maximum amount of time the actor is allowed to execute.
	Timeout time.Duration

	// Interval is the amount of time to wait between operations.
	Interval time.Duration

	// Ops is the set of operations to execute.
	Ops []Op `json:"-"`

	// Children is the set of children to execute after the operations have completed.
	Children []*Actor
}

// OpResult is the result of an operation.
type OpResult struct {
	// Continue indicates that actor should continue to the next operation.
	Continue bool

	// Finish indicates that the actor should stop executing and return the error.
	Finish bool

	// Error is the error returned by the operation.
	Error error
}

// Op is an operation that can be executed by an actor.
type Op func(config *OpConfig) OpResult
```

### Watchers

```golang
// Watcher wraps a function that will be executed on some interval in the background for
// the duration of the simulation. The function is passed the same OpConfig as the
// operations in the actor tree so it is able to access the clients and accounts used by
// the actors. If it returns an error or panics, the simulation will be aborted.
type Watcher struct {
	// Name is the name of the watcher.
	Name string

	// Interval is the interval at which the watcher will be executed.
	Interval time.Duration

	// Fn is the function to execute.
	Fn func(config *OpConfig) error
}
```

## Mocknet Master Accounts

The following accounts derive from the `master` mnemonic:

```bash
$ go run -tags mocknet tools/pubkey2address/pubkey2address.go -p tmayapub1addwnpepqwutw9cpacdkgnduh7e6cgd8ar7v5rgqkemxffuxdauzw3nlfq7sxtymlzs

ETH Address: 0xee4eaa642b992412f628ff4cec1c96cf2fd0ea4d
BTC Address: bcrt1qf4l5dlqhaujgkxxqmug4stfvmvt58vx2h44c39
BCH Address: qpxh73huzlhjfzcccr03zkpd9nd3wsasegmrreet72
MAYA Address: tmaya1f4l5dlqhaujgkxxqmug4stfvmvt58vx2t8l2rc
DASH Address: yTPDMMXarsNWKC9NDTfHREkTGNqSWE555Y
```

## Optional ZEC integration coverage

Run `sh test/simulation/zec_integration_test.sh` from the repository root for the
ported THORNode repeated-funding test and MAYA Sapling/UA retry cases against an
isolated Zebra. `GOTOOLCHAIN=go1.24.0 sh chain/zec/go/e2e_full_test.sh` additionally
checks real Sapling and Orchard round trips with lost acceptance responses.
These are optional developer checks, not CI gates. See
[ZEC coverage and parity](ZEC_TEST_COVERAGE.md) for prerequisites, exact coverage,
intentional policy differences and deferred expiry/reschedule scenarios.
