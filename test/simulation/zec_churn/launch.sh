#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../../.."

export ZEC_CHURN_RUN_ID="${ZEC_CHURN_RUN_ID:-zec-churn-$(date -u +%Y%m%d-%H%M%S)}"
export ZEC_CHURN_SUBNET="${ZEC_CHURN_SUBNET:-10.92.0.0/24}"
export GOTOOLCHAIN=go1.24.0 CGO_ENABLED=1 GOMAXPROCS=2
CGO_LDFLAGS="-static-libgcc -static-libstdc++ -Wl,--allow-multiple-definition $(pwd)/lib/sim/libzec.a $(pwd)/lib/libradix_engine_toolkit_uniffi.a -lm -ldl -lpthread"
export CGO_LDFLAGS
state=$(PYTHONPATH=test/simulation/zec_churn python3 -c 'from settings import STATE; print(STATE)')
project=$(PYTHONPATH=test/simulation/zec_churn python3 -c 'from settings import PROJECT; print(PROJECT)')
if [ -e "$state" ]; then
  echo "Refusing to reuse verification state: $state" >&2
  exit 1
fi
# A fresh evidence directory must also imply fresh Docker resources.
for kind in container volume network; do
  existing=$(docker "$kind" ls -q --filter "label=com.docker.compose.project=$project")
  if [ -n "$existing" ]; then
    echo "Refusing to reuse existing Docker $kind resources for $project" >&2
    exit 1
  fi
done
mkdir -p "$state"
compose=(docker compose -p "$project" -f "$state/compose.json")
proxy_pid=""
cleanup() {
  local status=$?
  trap - EXIT
  printf '%s\n' "$status" >"$state/exit-code"
  if [ -f "$state/compose.json" ]; then
    docker kill --signal CONT "$project-zebra" >/dev/null 2>&1 || true
    "${compose[@]}" logs --no-color >"$state/containers.log" 2>&1 || true
    "${compose[@]}" down --timeout 10 >"$state/stop.log" 2>&1 || true
  fi
  if [ -n "$proxy_pid" ]; then
    kill "$proxy_pid" 2>/dev/null || true
    wait "$proxy_pid" 2>/dev/null || true
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

python3 - <<'PY'
import socket
for port in [3317, 36657, 6042, 18242, 18243]:
    with socket.socket() as sock:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        sock.bind(("0.0.0.0", port))
PY
image=$(PYTHONPATH=test/simulation/zec_churn python3 -c 'from settings import IMAGE; print(IMAGE)')
docker image inspect "$image" --format '{{.Id}}' >"$state/image-id"
git rev-parse HEAD >"$state/head"
git status --short >"$state/working-tree-status"
PYTHONPATH=test/simulation/zec_churn python3 - <<'PY'
import hashlib
import json
import subprocess
from settings import REPO, STATE

paths = subprocess.check_output(["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard"]).decode().split("\0")
files = {}
for name in sorted(set(paths)):
    path = REPO / name
    if name and path.is_file():
        files[name] = hashlib.sha256(path.read_bytes()).hexdigest()
(STATE / "source-sha256.json").write_text(json.dumps(files, sort_keys=True, indent=2))
PY
go build -p 2 -tags mocknet -o "$state/client" ./test/simulation/zec_churn/client
python3 test/simulation/zec_churn/prepare.py >"$state/prepare.log" 2>&1
python3 test/simulation/zec_churn/rpc_gate.py >"$state/proxy.log" 2>&1 &
proxy_pid=$!
proxy_ready=false
for ((attempt = 0; attempt < 50; attempt++)); do
  if curl --max-time 1 -sf http://127.0.0.1:18243 >/dev/null; then
    proxy_ready=true
    break
  fi
  kill -0 "$proxy_pid"
  sleep 0.1
done
if [ "$proxy_ready" != true ]; then
  echo "Timed out waiting for the local RPC gate" >&2
  exit 1
fi
"${compose[@]}" up -d --no-build mayanode bifrost mayanode-cat bifrost-cat mayanode-fox bifrost-fox mayanode-pig bifrost-pig zebra binance kuji cardano thorchain dash2 dash3 dash4 dash5 radix >"$state/start.log" 2>&1
python3 test/simulation/zec_churn/run.py 2>&1 | tee "$state/run.log"
