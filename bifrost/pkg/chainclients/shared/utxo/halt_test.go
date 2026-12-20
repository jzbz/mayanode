package utxo

import (
	"errors"
	"testing"

	"gitlab.com/mayachain/mayanode/common"
)

type fakeMimirReader map[string]int64

func (f fakeMimirReader) GetMimir(key string) (int64, error) {
	if v, ok := f["error"]; ok && v > 0 {
		return 0, errors.New("mimir unavailable")
	}
	if v, ok := f[key]; ok {
		return v, nil
	}
	return -1, nil // unset
}

func TestIsSigningHalted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mimir   fakeMimirReader
		halted  bool
		wantErr bool
	}{
		{name: "unset", mimir: fakeMimirReader{}},
		{name: "zero", mimir: fakeMimirReader{"HALTSIGNING": 0, "HALTSIGNINGBTC": 0}},
		{name: "global", mimir: fakeMimirReader{"HALTSIGNING": 1}, halted: true},
		{name: "global height", mimir: fakeMimirReader{"HALTSIGNING": 123456}, halted: true},
		{name: "chain", mimir: fakeMimirReader{"HALTSIGNINGBTC": 1}, halted: true},
		{name: "other chain", mimir: fakeMimirReader{"HALTSIGNINGDASH": 1}},
		{name: "error", mimir: fakeMimirReader{"error": 1}, wantErr: true},
	} {
		halted, err := IsSigningHalted(tc.mimir, common.BTCChain)
		if (err != nil) != tc.wantErr {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
		if halted != tc.halted {
			t.Fatalf("%s: halted = %v, want %v", tc.name, halted, tc.halted)
		}
	}
}
