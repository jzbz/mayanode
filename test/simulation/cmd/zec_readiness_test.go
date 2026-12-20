package main

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestZECWarmupWaitsForMiner(t *testing.T) {
	now := time.Unix(0, 0)
	calls := 0
	getHeight := func() (int64, error) {
		calls++
		switch calls {
		case 1:
			return 0, errors.New("RPC starting")
		case 2:
			return zecWarmupHeight - 1, nil
		default:
			return zecWarmupHeight, nil
		}
	}
	err := waitForZECWarmup(getHeight, 5*time.Second, func() time.Time { return now }, func(d time.Duration) { now = now.Add(d) })
	if err != nil || calls != 3 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
	calls = 0
	err = waitForZECWarmup(func() (int64, error) { calls++; return 999, nil }, 3*time.Second, func() time.Time { return now }, func(d time.Duration) { now = now.Add(d) })
	if err == nil || calls != 3 {
		t.Fatalf("timeout calls=%d err=%v", calls, err)
	}
}

func TestZECWarmupConfigurationMatchesMiner(t *testing.T) {
	script, err := os.ReadFile("../../../build/docker/mocknet/zec/start-zebra.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), "INIT_BLOCKS=1000") || zecWarmupHeight != 1000 {
		t.Fatal("miner and funding warm-up disagree")
	}
}
