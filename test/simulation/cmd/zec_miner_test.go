package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run the actual entrypoint with shell functions standing in for RPC/node commands. No node or network
// is started: this tests process ownership and failure behavior of the script.
func TestZECMinerStopsAfterFailedRequest(t *testing.T) {
	for _, tc := range []struct {
		name, mode, timeout string
		calls               int
		message             string
	}{
		{"rpc error", "error", "30", 1, "single-block generation failed"},
		{"ambiguous timeout", "timeout", "30", 1, "single-block generation RPC failed"},
		{"later failure", "second", "30", 2, "single-block generation failed"},
		{"error beside result", "mixed", "30", 1, "single-block generation failed"},
		{"readiness error", "readiness", "0", 0, "timed out waiting for zebrad RPC"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, "/bin/sh", "-c", zecMinerRPCStubs+`
. "$1"`, "zec-miner-test", "../../../build/docker/mocknet/zec/start-zebra.sh")
			command.Env = append(os.Environ(), "HOME="+dir, "MODE="+tc.mode, "BOOTSTRAP_TIMEOUT="+tc.timeout)
			output, err := command.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatalf("miner did not stop: %s", output)
			}
			if err == nil || !strings.Contains(string(output), tc.message) {
				t.Fatalf("err=%v output=%s", err, output)
			}
			requests, err := os.ReadFile(filepath.Join(dir, "requests"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(requests)), "\n")
			if len(requests) == 0 {
				lines = nil
			}
			if len(lines) != tc.calls {
				t.Fatalf("got %d mining requests, want %d: %s", len(lines), tc.calls, requests)
			}
			for _, line := range lines {
				if !strings.Contains(line, `"params":[1]`) || !strings.Contains(line, "--max-time 30") {
					t.Fatalf("unbounded or multi-block mining request: %s", line)
				}
			}
		})
	}
}

// The initial 1,000 blocks must remain fast even when steady-state mining is slowed
// for threshold signing. Exercise the entrypoint so an early sleep is observable.
func TestZECMinerSteadyStateCadence(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/bin/sh", "-c", zecMinerCadenceStubs+`
. "$1"`, "zec-miner-test", "../../../build/docker/mocknet/zec/start-zebra.sh")
	command.Env = append(os.Environ(), "HOME="+dir, "BLOCK_TIME=5")
	output, err := command.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("miner did not stop: %s", output)
	}
	if err == nil || !strings.Contains(string(output), "single-block generation failed") {
		t.Fatalf("err=%v output=%s", err, output)
	}
	sleeps, err := os.ReadFile(filepath.Join(dir, "sleeps"))
	if err != nil {
		t.Fatal(err)
	}
	if string(sleeps) != "1000:5\n1001:5\n" {
		t.Fatalf("unexpected warm-up or steady-state cadence: %q", sleeps)
	}
}

const zecMinerCadenceStubs = `
zebrad() { exec /bin/sleep 60; }
sleep() { printf '%s:%s\n' "$block" "$1" >>"$HOME/sleeps"; }
curl() {
case "$*" in
*getblockcount*) echo '{"result":0,"error":null}'; return 0 ;;
esac
if [ "$block" -ge 1001 ]; then
  echo '{"result":null,"error":{"code":-1,"message":"test mining complete"}}'
else
  printf '{"result":["%064d"],"error":null}\n' 1
fi
}
`

// Functions are local to this test shell; no fixture executables are required.
// curl runs in a subshell so its exit status behaves like the real command.
const zecMinerRPCStubs = `
zebrad() { exec sleep 60; }
curl() (
case "$*" in
*getblockcount*)
  if [ "$MODE" = readiness ]; then echo '{"result":0,"error":{"code":-1}}'; else echo '{"result":0,"error":null}'; fi
  exit 0
  ;;
esac
printf '%s\n' "$*" >>"$HOME/requests"
case "$MODE" in
timeout) exit 28 ;;
second) if [ "$(wc -l <"$HOME/requests")" -eq 1 ]; then
  printf '{"result":["%064d"],"error":null}\n' 1
  exit 0
fi ;;
mixed)
  printf '{"result":["%064d"],"error":{"code":-1}}\n' 1
  exit 0
  ;;
esac
echo '{"result":null,"error":{"code":-1,"message":"test mining failure"}}'
)
`
