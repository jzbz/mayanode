#!/bin/sh
set -eu

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname "$0")" && pwd)
ROOT_DIR=$(CDPATH='' cd -- "${SCRIPT_DIR}/.." && pwd)
PROJECT_NAME="zec-go-e2e-$$"
export ZEC_E2E_CONTAINER="${PROJECT_NAME}-zebra"
WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/zec-go-e2e.XXXXXX")
SCENARIO_STARTED=false

compose() {
  docker compose -p "$PROJECT_NAME" -f "$SCRIPT_DIR/docker-compose.yml" "$@"
}

cleanup() {
  status=$?
  trap - EXIT
  if [ "$SCENARIO_STARTED" = true ]; then
    if [ "$status" -ne 0 ]; then
      docker logs --tail 200 "$ZEC_E2E_CONTAINER" >&2 || true
    fi
    compose down --timeout 10 || true
  fi
  rm -f "$WORK_DIR/e2e-go" "$WORK_DIR/e2e-retry.test"
  rmdir "$WORK_DIR"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

start_scenario() {
  if [ "$SCENARIO_STARTED" = true ]; then
    compose down --timeout 10
  fi
  export NU6_3_HEIGHT="$1" INIT_BLOCKS="$2"
  export ZEC_REGTEST_NU6_3_HEIGHT="$NU6_3_HEIGHT"
  SCENARIO_STARTED=true
  compose up -d

  # The marker is written only after initial mining finishes. RPC availability
  # alone can race with that mining and consume the pre-Ironwood funding window.
  attempts=0
  until docker exec "$ZEC_E2E_CONTAINER" test -f /tmp/zec-e2e-ready 2>/dev/null; do
    if [ "$(docker inspect -f '{{.State.Running}}' "$ZEC_E2E_CONTAINER")" != true ]; then
      echo "ERROR: Zebra exited during startup" >&2
      return 1
    fi
    attempts=$((attempts + 1))
    if [ "$attempts" -ge 60 ]; then
      echo "ERROR: Timed out waiting for Zebra initial mining" >&2
      return 1
    fi
    sleep 5
  done
  echo "Zebra ready: NU6.3=$NU6_3_HEIGHT, initial blocks=$INIT_BLOCKS"
}

run_rust_test() {
  test_name="regtest_integration::tests::$1"
  # Rust returns success for an empty filter, so check the exact ignored test
  # exists before running it. --lib also avoids unrelated example test targets.
  test_list=$(cargo test --release --no-default-features --features 'uniffi e2e' \
    --lib "$test_name" -- --exact --ignored --list)
  if ! printf '%s\n' "$test_list" | grep -Fx "$test_name: test"; then
    echo "ERROR: Required Rust integration test not found: $test_name" >&2
    return 1
  fi
  ZEBRA_INTEGRATION=1 cargo test --release --no-default-features --features 'uniffi e2e' \
    --lib "$test_name" -- --exact --ignored --nocapture
}

cd "$ROOT_DIR"
# The E2E feature enables the test-only activation override; build it here so
# the Go flows cannot accidentally link a production/simulation archive.
cargo build --release --no-default-features --features 'uniffi e2e'
TARGET_DIR=$(CDPATH='' cd -- "${CARGO_TARGET_DIR:-$ROOT_DIR/target}" && pwd)
ROOT_LIB=$(CDPATH='' cd -- "$ROOT_DIR/../../lib" && pwd)
ZEC_LIB="$TARGET_DIR/release/libzec.a"
RADIX_LIB="$ROOT_LIB/libradix_engine_toolkit_uniffi.a"
if [ ! -f "$ZEC_LIB" ] || [ ! -f "$RADIX_LIB" ]; then
  echo "ERROR: Missing ZEC or Radix static library" >&2
  exit 1
fi
if [ "$(uname)" = Darwin ]; then
  CGO_LDFLAGS="-Wl,-no_warn_duplicate_libraries -Wl,-w $ZEC_LIB $RADIX_LIB"
else
  CGO_LDFLAGS="-static-libgcc -static-libstdc++ -Wl,--allow-multiple-definition $ZEC_LIB $RADIX_LIB -lm -ldl -lpthread -lssl -lcrypto"
fi
export CGO_LDFLAGS CGO_ENABLED=1
go build -tags mocknet -o "$WORK_DIR/e2e-go" "$SCRIPT_DIR/e2e_go_example.go"
go test -tags mocknet -c -o "$WORK_DIR/e2e-retry.test" ./go
# Go also succeeds when a test filter matches nothing. Require the live test.
go_test_list=$("$WORK_DIR/e2e-retry.test" -test.list '^TestZECShieldedLostResponse$')
if ! printf '%s\n' "$go_test_list" | grep -Fx 'TestZECShieldedLostResponse'; then
  echo 'ERROR: Required Go shielded retry test not found' >&2
  exit 1
fi

echo '=== Rust Sapling round trip ==='
start_scenario 6 150
run_rust_test test_full_sapling_integration_with_zebrad

echo '=== Rust Orchard Ironwood boundary round trip ==='
# The Rust flow mines another 110 blocks before funding its Orchard note.
start_scenario 150 10
run_rust_test test_full_orchard_integration_with_zebrad

echo '=== Go FFI Sapling round trip ==='
start_scenario 6 150
ZEC_E2E_RETRY_FLOW=sapling "$WORK_DIR/e2e-retry.test" -test.run '^TestZECShieldedLostResponse$' -test.v -test.timeout 5m

echo '=== Go FFI Orchard Ironwood boundary round trip ==='
start_scenario 150 110
ZEC_E2E_RETRY_FLOW=orchard "$WORK_DIR/e2e-retry.test" -test.run '^TestZECShieldedLostResponse$' -test.v -test.timeout 5m

echo 'All four Rust and Go FFI end-to-end flows passed, including shielded lost-response retries.'
