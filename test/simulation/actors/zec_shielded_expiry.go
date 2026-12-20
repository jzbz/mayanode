package actors

import "fmt"

// Proof generation can span many mocknet blocks. Extend expiry independently
// from target height so the prover still selects the next block's branch.
const shieldedSendLifetime uint32 = 1800

func shieldedSendHeights(tip int64) (target, expiry uint32, err error) {
	if tip < 0 || tip >= 500_000_000-int64(shieldedSendLifetime)-1 {
		return 0, 0, fmt.Errorf("invalid ZEC tip for shielded transaction lifetime: %d", tip)
	}
	target = uint32(tip) + 1
	return target, target + shieldedSendLifetime, nil
}
