#!/bin/sh
set -eu

SIGNER_NAME="${SIGNER_NAME:=mayachain}"
SIGNER_PASSWD="${SIGNER_PASSWD:=password}"
ZCASH_MASTER_ADDR="${ZCASH_MASTER_ADDR:=tmGn7qKhnpbnwZPsaPt9XXAQz1Q3HAUCrwh}"
BLOCK_TIME="${BLOCK_TIME:=1}"

ZEBRA_HOME="${HOME:-/home/zebra}"
ZEBRA_CACHE_DIR="${ZEBRA_HOME}/.cache/zebra"
ZEBRA_CONFIG="${ZEBRA_HOME}/zebrad.toml"

mkdir -p "${ZEBRA_CACHE_DIR}"

cat >"${ZEBRA_CONFIG}" <<EOF
[network]
network = "Regtest"
listen_addr = "0.0.0.0:18233"
cache_dir = "${ZEBRA_CACHE_DIR}"

[network.testnet_parameters.activation_heights]
NU5 = 2
NU6 = 3
"NU6.1" = 4
# NU6.2 (the emergency Orchard circuit soundness fix) re-enables Orchard with the
# corrected halo2 circuit. It introduces no new funding streams or lockbox
# disbursements, so it only needs an activation height. Must match the Regtest
# LocalNetwork in chain/zec (nu6_2 = height 5) so mayanode and zebra agree.
"NU6.2" = 5
# NU6.3 (Ironwood) introduces a new consensus branch ID (0x37a5165b) and the
# Ironwood pool (ZIP 2005/2006). No new funding streams or lockbox
# disbursements. Must match the Regtest LocalNetwork in chain/zec
# (nu6_3 = height 6) so mayanode and zebra agree.
"NU6.3" = 6

# Zebra 4.x enforces ZIP-271: the NU6.1 activation block must contain a
# coinbase output paying out of the NU6 deferred (lockbox) pool. We feed
# the pool via a NU6 Deferred funding stream on block 3 (the NU6
# activation block) and disburse the accumulated 75 000 000 zatoshi at
# NU6.1 activation (block 4). Without this, zebrad rejects block 4 with
# "missing lockbox disbursements for NU6.1 activation block".
[[network.testnet_parameters.funding_streams]]
[network.testnet_parameters.funding_streams.height_range]
start = 3
end = 4

[[network.testnet_parameters.funding_streams.recipients]]
receiver = "Deferred"
numerator = 12
addresses = []

[[network.testnet_parameters.lockbox_disbursements]]
address = "t26ovBdKAJLtrvBsE2QGF4nqBkEuptuPFZz"
amount = 75000000

[state]
ephemeral = true
cache_dir = "${ZEBRA_CACHE_DIR}"

[rpc]
listen_addr = "0.0.0.0:18232"
enable_cookie_auth = false

[mining]
miner_address = "${ZCASH_MASTER_ADDR}"
EOF

# Keep aligned with zecWarmupHeight in test/simulation/cmd/zec_readiness.go.
INIT_BLOCKS=1000
BOOTSTRAP_TIMEOUT="${BOOTSTRAP_TIMEOUT:-900}"
RPC_TIMEOUT="${RPC_TIMEOUT:-30}"

zebrad --config "${ZEBRA_CONFIG}" &
ZEBRA_PID=$!
trap 'kill "$ZEBRA_PID" 2>/dev/null || true' EXIT
trap 'exit 1' INT TERM

rpc_call() {
  method="$1"
  params="$2"
  curl --max-time "$RPC_TIMEOUT" -sf -u "${SIGNER_NAME}:${SIGNER_PASSWD}" \
    -H 'Content-Type: application/json' \
    -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"${method}\",\"params\":${params}}" \
    http://127.0.0.1:18232
}

# Accept a missing or null JSON-RPC error only. A result accompanied by an
# error is not readiness or a successfully mined block.
rpc_has_no_error() {
  ! printf '%s' "$1" | grep -q '"error"[[:space:]]*:' ||
    printf '%s' "$1" | grep -Eq '"error"[[:space:]]*:[[:space:]]*null([[:space:]]*[,}]|[[:space:]]*$)'
}

deadline=$(($(date +%s) + BOOTSTRAP_TIMEOUT))
echo "Waiting for zebrad RPC to be ready..."
while kill -0 "$ZEBRA_PID" 2>/dev/null; do
  if response=$(rpc_call "getblockcount" "[]") && rpc_has_no_error "$response" && printf '%s' "$response" | grep -Eq '"result"[[:space:]]*:[[:space:]]*[0-9]+'; then
    break
  fi
  if [ "$(date +%s)" -ge "$deadline" ]; then
    echo "timed out waiting for zebrad RPC" >&2
    exit 1
  fi
  sleep 1
done
kill -0 "$ZEBRA_PID"

# The container is the only miner. Even warm-up mines one block per request:
# a long generate batch can reset Zebra's mempool while clients begin funding.
block=0
while kill -0 "$ZEBRA_PID" 2>/dev/null; do
  if [ "$block" -lt "$INIT_BLOCKS" ] && [ "$(date +%s)" -ge "$deadline" ]; then
    echo "timed out warming up zebrad at block $block" >&2
    exit 1
  fi
  # A timeout is ambiguous: the node may still be mining. Exit instead of
  # issuing an overlapping generate request. JSON-RPC failures also stop mining.
  if ! response=$(rpc_call "generate" "[1]"); then
    echo "single-block generation RPC failed: $response" >&2
    exit 1
  fi
  if ! rpc_has_no_error "$response" || ! printf '%s' "$response" | grep -Eq '"result"[[:space:]]*:[[:space:]]*\[[[:space:]]*"[[:xdigit:]]{64}"[[:space:]]*\]'; then
    echo "single-block generation failed: $response" >&2
    exit 1
  fi
  block=$((block + 1))
  if [ "$block" -ge "$INIT_BLOCKS" ]; then
    sleep "${BLOCK_TIME}"
  fi
done
wait "$ZEBRA_PID"
