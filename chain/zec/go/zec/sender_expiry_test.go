package zec_test

import (
	"testing"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
)

func TestBranchIDWireValue(t *testing.T) {
	for _, tc := range []struct{ height, want uint32 }{
		{4, 0x4dec4df0}, {5, 0x5437f330}, {6, 0x37a5165b},
	} {
		got, err := zec.BranchIdValueForHeight(tc.height, zec.NetworkRegtest)
		if err != nil || got != tc.want {
			t.Fatalf("height %d: got %08x want %08x err=%v", tc.height, got, tc.want, err)
		}
	}
}

func TestShieldedExpiryWrappersRejectInvalidNetwork(t *testing.T) {
	network := zec.Network(999)
	expiry := uint32(1900)
	for name, send := range map[string]func() ([]byte, error){
		"sapling transparent": func() ([]byte, error) {
			return zec.SendFromSaplingToTransparentWithExpiryChecked("", network, nil, "", nil, 100, nil, &expiry)
		},
		"sapling memo": func() ([]byte, error) {
			return zec.SendSaplingShieldedMemoWithExpiryChecked("", network, nil, "", "", nil, 100, "", &expiry)
		},
		"orchard transparent": func() ([]byte, error) {
			return zec.SendFromOrchardToTransparentWithExpiryChecked("", network, nil, "", nil, 100, nil, &expiry)
		},
		"orchard memo": func() ([]byte, error) {
			return zec.SendOrchardShieldedMemoWithExpiryChecked("", network, nil, "", "", nil, 100, "", &expiry)
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := send(); err == nil {
				t.Fatal("accepted invalid network")
			}
		})
	}
}
