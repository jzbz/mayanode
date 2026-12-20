#!/bin/sh
set -eu

# This script will be executed inside the container
SIGNER_NAME="${SIGNER_NAME:=mayachain}"
SIGNER_PASSWD="${SIGNER_PASSWD:=password}"
ZCASH_MASTER_ADDR="${ZCASH_MASTER_ADDR:=tmV1zYhR2xisn6VWdCNKHpeD4S7L1U1nPH6}"

ZEBRA_HOME="${HOME:-/home/zebra}"
ZEBRA_CACHE_DIR="${ZEBRA_HOME}/.cache/zebra"
ZEBRA_CONFIG="${ZEBRA_HOME}/zebrad.toml"
NU6_3_HEIGHT="${NU6_3_HEIGHT:-6}"
INIT_BLOCKS="${INIT_BLOCKS:-150}"
for value in "$NU6_3_HEIGHT" "$INIT_BLOCKS"; do
  case "$value" in
  '' | *[!0-9]*)
    echo "NU6_3_HEIGHT and INIT_BLOCKS must be unsigned integers" >&2
    exit 1
    ;;
  esac
done
NU7_HEIGHT="${NU7_HEIGHT-}"
NU7_LINE=""
if [ -n "$NU7_HEIGHT" ]; then
  case "$NU7_HEIGHT" in
  *[!0-9]*)
    echo "NU7_HEIGHT must be an unsigned integer" >&2
    exit 1
    ;;
  esac
  if [ "$NU7_HEIGHT" -le "$NU6_3_HEIGHT" ]; then
    echo "NU7 must activate after NU6.3" >&2
    exit 1
  fi
  # NU7 needs zebrad >= 7.0.0-rc.0 (ZEBRA_TAG).
  NU7_LINE="NU7 = ${NU7_HEIGHT}"
fi
if [ "$NU6_3_HEIGHT" -lt 6 ]; then
  echo "NU6.3 must activate after NU6.2 at height 5" >&2
  exit 1
fi

e2e_rpc_call() {
  curl --fail --silent --show-error --connect-timeout 5 --max-time 180 \
    -H 'Content-Type: application/json' \
    -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"$1\",\"params\":$2}" \
    http://127.0.0.1:18232
}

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
"NU6.2" = 5
"NU6.3" = ${NU6_3_HEIGHT}
${NU7_LINE}

# See build/docker/mocknet/zec/start-zebra.sh for why these funding
# streams + lockbox disbursements are required.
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

zebrad --config "${ZEBRA_CONFIG}" &

ZC_PID=$!

trap 'kill "$ZC_PID" 2>/dev/null || true' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

echo "Waiting for zebrad to start..."
attempts=0
until e2e_rpc_call getblockcount '[]' | grep -Eq '"result"[[:space:]]*:[[:space:]]*[0-9]+'; do
  if ! kill -0 "$ZC_PID" 2>/dev/null; then
    echo "zebrad exited unexpectedly" >&2
    exit 1
  fi
  attempts=$((attempts + 1))
  if [ "$attempts" -ge 60 ]; then
    echo "Timed out waiting for zebrad RPC" >&2
    exit 1
  fi
  sleep 2
done

echo "Generating ${INIT_BLOCKS} initial blocks..."
# Submit initial mining once. Retrying an ambiguous generate response could
# advance past the delayed activation before the Orchard funding phase.
if ! response=$(e2e_rpc_call generate "[${INIT_BLOCKS}]"); then
  echo "Initial mining failed" >&2
  exit 1
fi
if ! printf '%s\n' "$response" | grep -Eq '"result"[[:space:]]*:[[:space:]]*\['; then
  echo "Initial mining RPC failed: $response" >&2
  exit 1
fi
touch /tmp/zec-e2e-ready

echo "Regtest setup complete!"
echo "Test miner address funded:"
echo "  ${ZCASH_MASTER_ADDR}"
echo "RPC available at localhost:18232"

# Keep the container running by waiting for the background zebrad process
wait "${ZC_PID}"
