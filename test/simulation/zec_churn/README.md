# ZEC pending outbound during validator churn

This is an optional manual integration test. It is not a CI gate.

This local mocknet harness forms a four-validator TSS vault, signs a ZEC
outbound, holds its broadcast, and expands the validator set to five. It requires
Bifrost to replay the original bytes, confirm exactly one recipient payment,
reconcile that transaction in MAYA, and finish draining the retiring vault.

Zebra mining pauses while RPC remains available. The original transaction stays
inside MAYA's unchanged 35-ZEC-block expiry during the membership change. After
release, the test waits beyond that expiry and two core signer reschedule periods.
This scenario covers membership growth; it does not cover signer removal or a
transaction that expires before its first confirmation.

## Run

Use Linux with Docker Compose, Python 3, Go 1.24.0, and the native build dependencies.
First build the repository mocknet image and simulation native archive from the
working tree. All validators and Bifrost services use that same local image.

From the repository root:

```sh
./test/simulation/zec_churn/launch.sh
```

The launcher sets the repository's Go and CGO build flags, builds the helper,
creates fresh fixture state, starts the local RPC gate and cluster, then runs all
assertions. It saves logs and removes only its own containers/network on exit;
volumes and evidence remain available. Failures return a nonzero exit status.

Each run gets a timestamped name. Optional overrides are:

```sh
ZEC_CHURN_RUN_ID=zec-churn-my-run \
  ZEC_CHURN_SUBNET=10.93.0.0/24 \
  ./test/simulation/zec_churn/launch.sh
```

## Unconfirmed expiry scenario

To keep four validators fixed and exercise expiry followed by a replacement payment:

```sh
ZEC_SCENARIO=expiry THOR_BLOCK_TIME=1s ZEC_BLOCK_TIME=1 \
  ./test/simulation/zec_churn/launch.sh
```

This variant holds the original broadcast, mines past its 35-block
expiry plus the ten-block retirement margin, and requires expiry-specific retirement logs and removal from signer
storage. Zebra must reject the original specifically for expiry before any
replacement is broadcast. MAYA then reschedules through its normal 300-block
signing period. The replacement must have a fresh signing height and expiry,
confirm once, and reconcile in MAYA. The recipient and outbound queue are checked
again after two further signing periods. Mining pauses during signing to keep
the test independent of TSS duration. No validator churn occurs in this variant.
Bootstrap churn retries use 300 MAYA blocks so accelerated blocks do not overlap
key-generation attempts. Go services use a 1 GiB soft memory limit in this variant.
`StopFundYggdrasil=1` keeps the test payment in the shared Asgard vault and prevents
background vault funding from entering the broadcast gate. The captured attempt
must match the requested inbound hash, recipient and Asgard public key.

Set `ZEC_TEST_IMAGE` to use a separately named local image built from the working
tree. The selected image ID is recorded with the source fingerprints. The launcher
does not build node images automatically.

For early queue-drop recovery and restart, add ZEC_EARLY_DROP=1. Mining stays
paused until the shared signer drops the item after 150 MAYA blocks. The test
checks the canonical transaction ID in each surviving reservation, restarts each Bifrost process in turn, verifies that the reservation remains, then checks background cleanup
at expiry plus ten blocks. MAYA subsequently reschedules the payment normally.
A schedule created while mining is paused can itself expire, requiring another
normal rescheduling interval before the replacement is signed.
This variant verifies database cleanup rather than requiring a direct signer
retirement log from an item that has already left the queue.

The gate rejects the original broadcast. Acceptance into a real node's mempool
followed by unmined expiry is covered separately at the client/RPC test level.

This scenario covers rescheduling after expiry. It does not establish safety
when MAYA reschedules while an earlier transaction remains valid.

Run IDs must start with `zec-churn-` and contain lowercase letters, digits or
hyphens. The subnet must be an available private IPv4 /24; the default is
10.92.0.0/24. The launcher refuses existing state or Docker resources for the run
ID. Host ports 3317, 36657, 6042, 18242 and 18243 must be free.

## Fixtures and assertions

Only public mocknet mnemonics are used. Preparation copies the normal Docker
scripts into the private verification directory, bonds genesis liquidity, funds
four standby accounts, and registers them through confirmed transactions.
The duplicate dog service in the generic cluster profile is omitted because dog
is already the genesis validator. Standby signers wait for root TSS discovery.

The fixture sets ChurnInterval=30, ChurnRetryInterval=10, and initially
DesiredValidatorSet=4. The public dog fixture is MAYA's authorized mocknet admin;
its confirmed Mimir transactions halt/unhalt churn, expand the set to five, and
set SigningTransactionPeriod=30. TSS and transaction-observation quorums operate
normally. All external chains remain enabled. Consensus, signing and expiry
implementations are unchanged.

The broadcast-only RPC gate records original signed bytes. Before churn, the
harness briefly pauses each Bifrost to copy a consistent signer database and
checks for matching signed bytes with a nonempty checkpoint. Docker's host-side
STOP signal pauses Zebra's shell miner; repeated stable heights and a live RPC
response are required before the payment is submitted. CONT resumes the miner
independently of proxy cleanup.

## Evidence

Evidence is written to the gitignored `.verification/zec-churn/<run-id>/` directory:

- Source fingerprints, HEAD, working-tree status and runtime image ID.
- Initial and replacement validator membership and vault snapshots.
- Original signed bytes and matching durable signer checkpoints.
- Proxy proof that Bifrost retried the same bytes successfully.
- Original receipt, recipient UTXOs and MAYA's matching outbound reference.
- Direct query showing the retired vault is inactive with zero ZEC.
- `run.log`, `containers.log`, `exit-code` and `result.json`.

Success requires both exit code 0 and `result.json` with `passed: true`.
Signer snapshots contain local mocknet transactions encrypted with the public
mocknet password. Private keyshare files are not copied into the evidence.
