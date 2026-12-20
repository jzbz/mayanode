#!/usr/bin/env bash
# Register public mocknet accounts through normal transactions before starting the node.
set -euo pipefail
. /docker/scripts/core.sh
if ! create_maya_user "$SIGNER_NAME" "$SIGNER_PASSWD" "$SIGNER_SEED_PHRASE"; then exit 1; fi
if [ ! -f "$HOME/.mayanode/config/genesis.json" ]; then
  address=$(printf '%s\n' "$SIGNER_PASSWD" | mayanode keys show "$SIGNER_NAME" -a --keyring-backend file)
  init_chain "$address"
  rm "$HOME/.mayanode/config/genesis.json"
  deadline=$((SECONDS + 600))
  until curl --max-time 5 -sf "http://$PEER:26657/status" >/dev/null; do
    if [ "$SECONDS" -ge "$deadline" ]; then exit 1; fi
    sleep 2
  done
  submit() {
    local reply txid
    for ((attempt = 1; attempt <= 30; attempt++)); do
      if reply=$(printf '%s\n' "$SIGNER_PASSWD" | mayanode tx mayachain "$@" --node "tcp://$PEER:26657" --from "$SIGNER_NAME" --keyring-backend file --chain-id "$CHAIN_ID" --yes --gas 300000 --output json 2>/tmp/registration-error); then
        if printf '%s' "$reply" | jq -e '.code == 0' >/dev/null; then
          txid=$(printf '%s' "$reply" | jq -r .txhash)
          for ((poll = 1; poll <= 30; poll++)); do
            reply=$(curl --max-time 5 -sf "http://$PEER:26657/tx?hash=0x$txid" || true)
            if printf '%s' "$reply" | jq -e '.result.tx_result.code == 0' >/dev/null; then
              printf 'confirmed %s %s\n' "$1" "$txid"
              return
            fi
            if printf '%s' "$reply" | jq -e '.result.tx_result.code > 0' >/dev/null; then
              printf '%s\n' "$reply"
              return 1
            fi
            sleep 2
          done
          echo "submitted transaction did not confirm: $txid" >&2
          return 1
        fi
      fi
      printf '%s\n' "$reply"
      sleep 2
    done
    return 1
  }
  submit deposit 10000000000000 cacao pool+
  submit deposit 100000000 cacao "bond:MAYA.CACAO:0:$address"
  pubkey=$(printf '%s\n' "$SIGNER_PASSWD" | mayanode keys show "$SIGNER_NAME" --pubkey --keyring-backend file | mayanode pubkey)
  edkey=$(printf '%s\n' "$SIGNER_PASSWD" | mayanode ed25519)
  validator=$(mayanode tendermint show-validator | mayanode pubkey --bech cons)
  submit set-node-keys "$pubkey" "$edkey" "$validator"
  submit set-ip-address "$BIFROST_IP"
  submit set-version
fi
mayanode render-config
exec mayanode start
