package common

import (
	"strings"
	"testing"

	"github.com/blang/semver"
)

func TestNewAddressLengthBound(t *testing.T) {
	version := semver.MustParse("1.135.0")
	for _, size := range []int{MaxAddressLength + 1, 1_000_000} {
		addr, err := NewAddress(strings.Repeat("1", size), version)
		if addr != NoAddress || err == nil || !strings.Contains(err.Error(), "maximum length") {
			t.Fatalf("expected early length rejection for %d bytes: %q, %v", size, addr, err)
		}
	}
	_, err := NewAddress(strings.Repeat("1", MaxAddressLength), version)
	if err == nil || strings.Contains(err.Error(), "maximum length") {
		t.Fatalf("boundary input must reach normal validation: %v", err)
	}
	addr, err := NewAddress("", version)
	if addr != NoAddress || err != nil {
		t.Fatalf("empty address behavior changed: %q, %v", addr, err)
	}
}

func TestNewAddressLengthBoundPreservesEarlierVersions(t *testing.T) {
	input := strings.Repeat("1", MaxAddressLength+1)
	for _, v := range []string{"1.130.0", "1.133.0", "1.134.0"} {
		version := semver.MustParse(v)
		addr, err := NewAddress(input, version)
		oldAddr, oldErr := NewAddressV130(input, version)
		if addr != oldAddr || err == nil || oldErr == nil || err.Error() != oldErr.Error() {
			t.Fatalf("historical parsing changed at %s: %q, %v; old %q, %v", v, addr, err, oldAddr, oldErr)
		}
	}
}

func TestNewAddressLengthBoundAcceptsSupportedAddresses(t *testing.T) {
	version := semver.MustParse("1.135.0")
	for _, input := range []string{
		"0x0000000000000000000000000000000000000001",
		"1BoatSLRHtKNngkdXEeobR76b53LETtpyT",
		"addr1vx2fxv2umyhttkxyxp8x0dlpdt3k6cwng5pxj3jhsydzers66hrl8",
	} {
		addr, err := NewAddress(input, version)
		if err != nil || addr.String() != input {
			t.Fatalf("supported address rejected: %s: %v", input, err)
		}
	}
}
