package main

import (
	"fmt"
	"time"
)

// Keep aligned with INIT_BLOCKS in build/docker/mocknet/zec/start-zebra.sh.
const zecWarmupHeight int64 = 1000

func waitForZECWarmup(getHeight func() (int64, error), timeout time.Duration, now func() time.Time, sleep func(time.Duration)) error {
	deadline := now().Add(timeout)
	var height int64
	var lastErr error
	for now().Before(deadline) {
		height, lastErr = getHeight()
		if lastErr == nil && height >= zecWarmupHeight {
			return nil
		}
		sleep(time.Second)
	}
	return fmt.Errorf("ZEC warm-up did not reach %d blocks within %s (height %d, last RPC error: %v)", zecWarmupHeight, timeout, height, lastErr)
}
