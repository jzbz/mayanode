#!/bin/sh
set -eu
ROOT=$(CDPATH='' cd -- "$(dirname "$0")/../.." && pwd)
cd "$ROOT"
NAME="maya-zec-integration-$$"
STARTED=false
cleanup() {
  status=$?
  trap - EXIT
  if [ "$STARTED" = true ]; then
    if [ "$status" -ne 0 ]; then docker logs --tail 100 "$NAME" >&2 || true; fi
    docker rm -f "$NAME" >/dev/null
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
# Unique container and an automatically assigned localhost port; cleanup owns
# only this container. Reuse the normal miner, warm-up and upgrade schedule.
docker run -d --name "$NAME" -p 127.0.0.1::18232 \
  -v "$ROOT/build/docker/mocknet/zec/start-zebra.sh:/home/zebra/start-zebra.sh:ro" \
  --entrypoint /home/zebra/start-zebra.sh zfnd/zebra:6.4.2 >/dev/null
STARTED=true
PORT=$(docker port "$NAME" 18232/tcp | sed 's/.*://')
export ZEC_SIM_INTEGRATION_RPC_URL="http://127.0.0.1:$PORT"
export GOTOOLCHAIN=go1.24.0 CGO_ENABLED=1
export CGO_LDFLAGS="-static-libgcc -static-libstdc++ -Wl,--allow-multiple-definition $ROOT/lib/sim/libzec.a $ROOT/lib/libradix_engine_toolkit_uniffi.a -lm -ldl -lpthread"
go test -tags mocknet ./test/simulation/pkg/utxo -run '^TestZecIsolatedFunding$' -count=1 -v -timeout 15m
