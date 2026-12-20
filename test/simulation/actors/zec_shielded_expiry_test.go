package actors

import "testing"

func TestShieldedSendHeights(t *testing.T) {
	for _, tip := range []int64{0, 4, 5, 1000, 4_133_998} {
		target, expiry, err := shieldedSendHeights(tip)
		if err != nil || target != uint32(tip)+1 || expiry != target+1800 {
			t.Fatalf("tip %d: target=%d expiry=%d err=%v", tip, target, expiry, err)
		}
	}
	for _, tip := range []int64{-1, 499_998_199, 500_000_000, 1 << 32} {
		if _, _, err := shieldedSendHeights(tip); err == nil {
			t.Fatalf("accepted invalid tip %d", tip)
		}
	}
}
