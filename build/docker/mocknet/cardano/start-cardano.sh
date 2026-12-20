#!/bin/sh
# shellcheck disable=SC3043 # 'local' is supported by ash/busybox on Alpine
set -eo pipefail

# Cardano Mocknet Start Script
# Based on Hydra POC devnet setup

DEVNET_DIR="${DEVNET_DIR:-/mocknet/cardano/devnet}"
DATA_DIR="${DATA_DIR:-/data}"
SOCKET_PATH="${SOCKET_PATH:-${DATA_DIR}/node.socket}"
RPC_HOST="${RPC_HOST:-0.0.0.0}"
RPC_PORT="${RPC_PORT:-3631}"
DB_PATH="${DB_PATH:-${DATA_DIR}/cardano-rpc.db}"

# Master address to pre-fund (for simulation tests)
# shellcheck disable=SC2034  # MASTER_ADDR is used externally by other scripts
MASTER_ADDR="${ADA_MASTER_ADDR:-addr_test1qpsepc8w62cu2nyu3s88gxjkv40skzjt6dh7w6u07h8d9qzyc7hzjf87gwfqcekh62jnx7prscfnmcc3xpkv36kgz44q2j0m3w}"

echo "=== Cardano Mocknet Startup ==="
echo "DEVNET_DIR: ${DEVNET_DIR}"
echo "DATA_DIR: ${DATA_DIR}"
echo "SOCKET_PATH: ${SOCKET_PATH}"
echo "RPC: ${RPC_HOST}:${RPC_PORT}"

# Create data directory
mkdir -p "${DATA_DIR}"

# Copy devnet config to data dir and update timestamps
WORK_DIR="${DATA_DIR}/config"
mkdir -p "${WORK_DIR}"
cp -r "${DEVNET_DIR}"/* "${WORK_DIR}/"
chmod -R u+w "${WORK_DIR}"

# Update genesis timestamps to current time
NOW_UNIX=$(date +%s)
NOW_ISO=$(date -u +"%Y-%m-%dT%H:%M:%SZ")

echo "Updating genesis timestamps..."
echo "  Unix: ${NOW_UNIX}"
echo "  ISO:  ${NOW_ISO}"

# Update Byron genesis startTime
if [ -f "${WORK_DIR}/genesis-byron.json" ]; then
  sed -i "s/\"startTime\": [0-9]*/\"startTime\": ${NOW_UNIX}/" "${WORK_DIR}/genesis-byron.json"
fi

# Update Shelley genesis systemStart
if [ -f "${WORK_DIR}/genesis-shelley.json" ]; then
  sed -i "s/\"systemStart\": \"[^\"]*\"/\"systemStart\": \"${NOW_ISO}\"/" "${WORK_DIR}/genesis-shelley.json"
fi

# Set proper permissions on secret keys
chmod 0400 "${WORK_DIR}"/*.skey 2>/dev/null || true
chmod 0400 "${WORK_DIR}"/*.key 2>/dev/null || true

# Create topology.json (single node, no peers)
cat >"${WORK_DIR}/topology.json" <<EOF
{
  "Producers": []
}
EOF

# Create IPC directory
mkdir -p "$(dirname "${SOCKET_PATH}")"

echo "Starting cardano-node..."
cardano-node run \
  --config "${WORK_DIR}/cardano-node.json" \
  --topology "${WORK_DIR}/topology.json" \
  --database-path "${DATA_DIR}/db" \
  --socket-path "${SOCKET_PATH}" \
  --shelley-kes-key "${WORK_DIR}/kes.skey" \
  --shelley-vrf-key "${WORK_DIR}/vrf.skey" \
  --shelley-operational-certificate "${WORK_DIR}/opcert.cert" \
  --byron-delegation-certificate "${WORK_DIR}/byron-delegation.cert" \
  --byron-signing-key "${WORK_DIR}/byron-delegate.key" \
  --host-addr 0.0.0.0 \
  --port 3000 \
  +RTS -N -A16m -qg -qb --disable-delayed-os-memory-return -RTS &

NODE_PID=$!
echo "cardano-node started with PID ${NODE_PID}"

# Wait for node socket to be ready
echo "Waiting for node socket..."
TIMEOUT=120
ELAPSED=0
while [ ! -S "${SOCKET_PATH}" ] && [ $ELAPSED -lt $TIMEOUT ]; do
  sleep 1
  ELAPSED=$((ELAPSED + 1))
  if [ $((ELAPSED % 10)) -eq 0 ]; then
    echo "  Waiting... ${ELAPSED}s"
  fi
done

if [ ! -S "${SOCKET_PATH}" ]; then
  echo "ERROR: Node socket not ready after ${TIMEOUT}s"
  exit 1
fi

echo "Node socket ready at ${SOCKET_PATH}"

# Export socket path for cardano-cli
export CARDANO_NODE_SOCKET_PATH="${SOCKET_PATH}"

# Faucet address and key paths
FAUCET_ADDR="addr_test1vzru85hrzadw6x8qlep2uczr46vdtafwnqh449px0fczcfqpwf2ef"
FAUCET_SKEY="${WORK_DIR}/faucet.skey"

# Function to fund an address using the faucet
# Note: cardano-cli 10.x requires era-specific subcommands (conway/latest)
fund_address() {
  local TO_ADDR="$1"
  local AMOUNT="$2"
  local TX_DIR="/tmp/funding-tx"

  mkdir -p "${TX_DIR}"

  echo "Funding ${TO_ADDR} with ${AMOUNT} lovelace from faucet..."

  # Get faucet UTXOs (query still works at top level)
  FAUCET_UTXO=$(cardano-cli latest query utxo --address ${FAUCET_ADDR} --testnet-magic 42 --out-file /dev/stdout | jq -r 'to_entries[0] | "\(.key)"')
  FAUCET_BALANCE=$(cardano-cli latest query utxo --address ${FAUCET_ADDR} --testnet-magic 42 --out-file /dev/stdout | jq -r 'to_entries[0].value.value.lovelace')

  if [ -z "${FAUCET_UTXO}" ] || [ "${FAUCET_BALANCE}" = "null" ]; then
    echo "ERROR: No UTXOs found for faucet"
    return 1
  fi

  echo "  Faucet UTXO: ${FAUCET_UTXO} with ${FAUCET_BALANCE} lovelace"

  # Calculate change
  FEE=200000
  CHANGE=$((FAUCET_BALANCE - AMOUNT - FEE))

  if [ ${CHANGE} -lt 1000000 ]; then
    echo "ERROR: Insufficient faucet balance"
    return 1
  fi

  # Build transaction (using conway era for Conway-era network)
  cardano-cli conway transaction build-raw \
    --tx-in "${FAUCET_UTXO}" \
    --tx-out "${TO_ADDR}+${AMOUNT}" \
    --tx-out "${FAUCET_ADDR}+${CHANGE}" \
    --fee ${FEE} \
    --out-file "${TX_DIR}/tx.raw"

  # Sign transaction
  cardano-cli conway transaction sign \
    --tx-body-file "${TX_DIR}/tx.raw" \
    --signing-key-file "${FAUCET_SKEY}" \
    --testnet-magic 42 \
    --out-file "${TX_DIR}/tx.signed"

  # Submit transaction
  cardano-cli conway transaction submit \
    --tx-file "${TX_DIR}/tx.signed" \
    --testnet-magic 42

  TXHASH=$(cardano-cli conway transaction txid --tx-file "${TX_DIR}/tx.signed")
  echo "  Submitted funding tx: ${TXHASH}"

  # Wait for block to be included (0.1s slots) and processed by cardano-rpc
  # Need to wait for reorgwindow blocks (6) plus processing time
  echo "  Waiting for block to be processed..."
  sleep 3

  rm -rf "${TX_DIR}"
  return 0
}

# Start socat to expose the Unix socket over TCP for cardano-rpc NtC connections
echo "Starting socat proxy for NtC on port 3001..."
socat TCP-LISTEN:3001,fork,reuseaddr "UNIX-CONNECT:${SOCKET_PATH}" &
SOCAT_PID=$!
echo "socat started with PID ${SOCAT_PID}"

# Wait for node to produce enough blocks so initial rollbacks have settled
echo "Waiting for node to stabilize..."
ELAPSED=0
while [ $ELAPSED -lt 60 ]; do
  TIP_SLOT=$(cardano-cli latest query tip --testnet-magic 42 2>/dev/null | jq -r '.slot // 0')
  if [ "$TIP_SLOT" -ge 30 ] 2>/dev/null; then
    echo "Node stabilized at slot ${TIP_SLOT}"
    break
  fi
  sleep 1
  ELAPSED=$((ELAPSED + 1))
done

# Remove stale DB to avoid hash mismatches on fresh devnet
rm -f "${DB_PATH}"

echo "Starting cardano-rpc server..."
# Disable backfill: on a fresh devnet, the chainsync forward sync is sufficient.
# Backfill fetches historical blocks via a separate path and can see a different
# fork than the forward sync if a rollback occurred during startup, causing a
# permanent "block chain broken" hash mismatch at the boundary.
cardano-rpc \
  --databasepath "${DB_PATH}" \
  --socketpath "${SOCKET_PATH}" \
  --ntnhostport "localhost:3000" \
  --ntchostport "localhost:3001" \
  --network privnet \
  --rpchostport "${RPC_HOST}:${RPC_PORT}" \
  --loglevel debug \
  --reorgwindow 6 \
  --backfill=false &

RPC_PID=$!
echo "cardano-rpc started with PID ${RPC_PID}"

# Wait for RPC to be ready
echo "Waiting for RPC server..."
ELAPSED=0
while ! nc -z localhost "${RPC_PORT}" && [ $ELAPSED -lt 30 ]; do
  sleep 1
  ELAPSED=$((ELAPSED + 1))
done

if nc -z localhost "${RPC_PORT}"; then
  echo "RPC server ready on port ${RPC_PORT}"
else
  echo "WARNING: RPC server not responding on port ${RPC_PORT}"
fi

# Wait for cardano-rpc to process at least one block batch so Bifrost's
# /height query returns 200 on first attempt (avoids scanner restart that
# skips blocks containing funding transactions)
echo "Waiting for cardano-rpc to index blocks..."
ELAPSED=0
while [ $ELAPSED -lt 120 ]; do
  HEIGHT_STATUS=$(curl -s -o /dev/null -w "%{http_code}" "http://localhost:${RPC_PORT}/height" 2>/dev/null)
  if [ "$HEIGHT_STATUS" = "200" ]; then
    echo "cardano-rpc indexing confirmed (height endpoint live)"
    break
  fi
  sleep 2
  ELAPSED=$((ELAPSED + 2))
done

# Fund the master address from faucet if ADA_MASTER_ADDR is set and looks valid
if [ -n "${ADA_MASTER_ADDR}" ] && echo "${ADA_MASTER_ADDR}" | grep -q "^addr"; then
  echo "Funding master address from faucet..."
  # Fund with 900 million ADA for simulation tests (faucet has 1 billion ADA from genesis)
  fund_address "${ADA_MASTER_ADDR}" 900000000000000 || echo "WARNING: Failed to fund master address"

  # Wait for cardano-rpc to index the funding transaction
  echo "Waiting for funding to be indexed by cardano-rpc..."
  FUNDING_WAIT=0
  FUNDING_TIMEOUT=60
  while [ $FUNDING_WAIT -lt $FUNDING_TIMEOUT ]; do
    # Query cardano-rpc for UTXOs at master address
    UTXO_RESPONSE=$(curl -s "http://localhost:${RPC_PORT}/utxo/${ADA_MASTER_ADDR}" 2>/dev/null)
    # Check if we got a non-empty array with UTXOs
    if echo "${UTXO_RESPONSE}" | jq -e '.[0].txHash' >/dev/null 2>&1; then
      BALANCE=$(echo "${UTXO_RESPONSE}" | jq -r '[.[].amount] | add')
      echo "  Master address balance indexed: ${BALANCE} lovelace"
      break
    fi
    sleep 1
    FUNDING_WAIT=$((FUNDING_WAIT + 1))
    if [ $((FUNDING_WAIT % 5)) -eq 0 ]; then
      echo "  Waiting for indexing... ${FUNDING_WAIT}s"
    fi
  done

  if [ $FUNDING_WAIT -ge $FUNDING_TIMEOUT ]; then
    echo "WARNING: Timed out waiting for funding to be indexed"
  fi
fi

echo "=== Cardano Mocknet Ready ==="
echo "Node socket: ${SOCKET_PATH}"
echo "RPC endpoint: http://${RPC_HOST}:${RPC_PORT}"

# Keep running
wait
