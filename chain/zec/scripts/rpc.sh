#!/bin/sh

rpc_call() {
  method="$1"
  params="${2:-[]}"
  rpc_url="${RPC_URL:-http://127.0.0.1:18232}"
  rpc_user="${RPC_USER:-${SIGNER_NAME-}}"
  rpc_pass="${RPC_PASS:-${SIGNER_PASSWD-}}"

  if [ -n "${RPC_CONTAINER-}" ]; then
    if [ -n "$rpc_user" ] && [ -n "$rpc_pass" ]; then
      docker exec "$RPC_CONTAINER" curl -s -u "${rpc_user}:${rpc_pass}" \
        -H 'Content-Type: application/json' \
        -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"${method}\",\"params\":${params}}" \
        "$rpc_url"
    else
      docker exec "$RPC_CONTAINER" curl -s \
        -H 'Content-Type: application/json' \
        -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"${method}\",\"params\":${params}}" \
        "$rpc_url"
    fi
  else
    if [ -n "$rpc_user" ] && [ -n "$rpc_pass" ]; then
      curl -s -u "${rpc_user}:${rpc_pass}" \
        -H 'Content-Type: application/json' \
        -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"${method}\",\"params\":${params}}" \
        "$rpc_url"
    else
      curl -s \
        -H 'Content-Type: application/json' \
        -d "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"${method}\",\"params\":${params}}" \
        "$rpc_url"
    fi
  fi
}
