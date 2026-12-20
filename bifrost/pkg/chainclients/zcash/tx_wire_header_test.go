package zcash

import (
	"encoding/binary"
	"testing"
)

func TestZecWireHeaderVersionGroups(t *testing.T) {
	for _, tc := range []struct {
		name           string
		version, group uint32
		invalid        bool
	}{
		{"v5", 0x80000005, 0x26a7270a, false},
		{"v6", 0x80000006, 0xd884b698, false},
		{"v5 with v6 group", 0x80000005, 0xd884b698, true},
		{"v6 with v5 group", 0x80000006, 0x26a7270a, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := make([]byte, 20)
			binary.LittleEndian.PutUint32(payload[0:4], tc.version)
			binary.LittleEndian.PutUint32(payload[4:8], tc.group)
			binary.LittleEndian.PutUint32(payload[8:12], 0x37a5165b)
			binary.LittleEndian.PutUint32(payload[12:16], 450)
			binary.LittleEndian.PutUint32(payload[16:20], 501)
			branch, expiry, err := zecWireHeader(payload)
			if tc.invalid {
				if err == nil {
					t.Fatal("accepted mismatched version/group pair")
				}
				return
			}
			if err != nil || branch != 0x37a5165b || expiry != 501 {
				t.Fatalf("branch=%08x expiry=%d err=%v", branch, expiry, err)
			}
		})
	}
}
