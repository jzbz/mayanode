#!/bin/sh
set -eu

SCRIPT_DIR=$(CDPATH='' cd -- "$(dirname "$0")" && pwd)
ROOT_DIR=$(CDPATH='' cd -- "${SCRIPT_DIR}/.." && pwd)
. "${ROOT_DIR}/scripts/rpc.sh"
# shellcheck disable=SC2034 # used by rpc_call in scripts/rpc.sh
RPC_CONTAINER="zebra-regtest-shielded-e2e"

# Check if container is already running and stop it
if docker ps | grep -q zebra-regtest-shielded-e2e; then
  echo "Stopping existing zebra-regtest container..."
  docker stop zebra-regtest-shielded-e2e
fi

# Remove the container if it exists
if docker ps -a | grep -q zebra-regtest-shielded-e2e; then
  echo "Removing existing zebra-regtest container..."
  docker rm zebra-regtest-shielded-e2e
fi

# Start the zebrad container in background
echo "Starting zebrad container..."
docker compose up -d

# Wait for zebrad to be ready
echo "Waiting for zebrad to start in container..."
sleep 15

# Check if zebrad is responding
echo "Testing RPC connection..."
while true; do
  if rpc_call "getblockcount" "[]" | grep -q '"result"'; then
    echo "zebrad is ready!"
    break
  fi
  echo "Waiting for zebrad RPC to be ready..."
  sleep 5
done

echo "zebrad regtest container is running and ready!"
echo "RPC available at localhost:18232"
echo ""
echo "Now running integration test..."
echo ""

# Function to cleanup container
cleanup() {
  echo ""
  echo "Stopping zebra-regtest-shielded-e2e container..."
  docker stop zebra-regtest-shielded-e2e 2>/dev/null || true
  docker rm zebra-regtest-shielded-e2e 2>/dev/null || true
  echo "Container stopped and removed."
}

# Set trap to cleanup on script exit (success or failure)
trap cleanup EXIT

# Run the integration test
./test-shielded-flow.sh
