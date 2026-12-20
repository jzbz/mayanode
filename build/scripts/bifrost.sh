#!/bin/bash

set -o pipefail

CHAIN_API="${CHAIN_API:=127.0.0.1:1317}"

. "$(dirname "$0")/core.sh"
"$(dirname "$0")/wait-for-mayachain.sh" "$CHAIN_API" "MAYAChain"

create_maya_user "$SIGNER_NAME" "$SIGNER_PASSWD" "$SIGNER_SEED_PHRASE"

# dynamically set external ip if mocknet and unset
if [ "$NET" = "mocknet" ] && [ -z "$EXTERNAL_IP" ]; then
  EXTERNAL_IP=$(hostname -i)
fi

# mocknet TRON: whitelist the TRC20 deployed at start-up (deploy-trc20.py)
if [ "$NET" = "mocknet" ] && [ "${TRON_DISABLED:-true}" = "false" ] && [ -n "${TRON_TRC20_FILE-}" ]; then
  for _ in $(seq 1 200); do
    [ -f "$TRON_TRC20_FILE" ] && break
    echo "waiting for the mocknet TRC20 ($TRON_TRC20_FILE)"
    sleep 3
  done
  if [ -f "$TRON_TRC20_FILE" ]; then
    set -a
    # shellcheck disable=SC1090
    . "$TRON_TRC20_FILE"
    set +a
  fi
fi

export SIGNER_NAME SIGNER_PASSWD
exec "$@"
