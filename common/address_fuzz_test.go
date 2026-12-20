package common

import (
	"strings"
	"testing"

	"github.com/blang/semver"
)

// FuzzNewAddressV136 checks that NewAddressV136, with every V136 chain active,
// never panics, returns NoAddress with every error, and is idempotent: an
// accepted address parses again to itself, so it keeps its chain. (THORNode
// 88b77378ab requires the output to equal the input; MAYA returns a CashAddr
// lower-cased, so only the canonical form is required to be stable.)
func FuzzNewAddressV136(f *testing.F) {
	for _, seed := range []string{
		"", "bogus", " T ", "4abcDEF", strings.Repeat("a", MaxAddressLength+1),
		// EVM (ETH, ARB, BSC), and a case variant
		"0x90f2b1ae50e6018230e90a33f98c7844a0ab635a",
		"0x90F2B1AE50E6018230E90A33F98C7844A0AB635A",
		"0x90f2b1ae50e6018230e90a33f98c7844a0ab63zz",
		// BTC, and a bad bech32 checksum
		"bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4",
		"bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t5",
		"1MirQ9bwyQcGVJPwKUgapu5ouK2E2Ey4gX",
		"3QJmV3qfvL9SuYo34YihAf3sRCW3qSinyC",
		// DASH
		"Xs3prz6yJ9AuF6g5pV2dBxzDzhWjq4m7sA",
		"yLLFQTxaW3wybbahkhyZcrdfqoRCnfzAV5",
		// BNB, KUJI, THOR, MAYA (a MAYA address that is also 32-byte base58,
		// and its upper-case variant)
		"bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6",
		"kujira1jw8h4l3dtz5xxc7uyh5ys70qkezspgfuyewrrx",
		"thor1kljxxccrheghavaw97u78le6yy3sdj7h696nl4",
		"maya1kljxxccrheghavaw97u78le6yy3sdj7h6jylf9",
		"tmaya1f4l5dlqhaujgkxxqmug4stfvmvt58vx2t8l2rc",
		"maya14a7yecung52fk8dxh2a7ag6pztca6pmkd9yp7k",
		"MAYA14A7YECUNG52FK8DXH2A7AG6PZTCA6PMKD9YP7K",
		// XRD, ADA
		"account_rdx1cxhrvptfvyccyd4ssd6p3p9vyf0j0d6tlsxvxw7dvsg9qwnsqgnkzu",
		"addr1vx2fxv2umyhttkxyxp8x0dlpdt3k6cwng5pxj3jhsydzers66hrl8",
		// ZEC transparent, TEX, unified, Sprout (rejected)
		"t1Hsc1LR8yKnbbe3twRp88p6vFfC5t7DLbs",
		"tmGn7qKhnpbnwZPsaPt9XXAQz1Q3HAUCrwh",
		"tex1s2rt77ggv6q989lr49rkgzmh5slsksa9khdgte",
		"u1k399t95pnvkz46tz632mgfyr38ncs97h7g8cdp6e06ktzasqam7g7n96n3yw4ytva6gepkzjpnph7e8r658vvzqcadhw2lm5x57p0yw4",
		"zcU1Cd6zYyZCd2VJF8yKgmzjxdiiU1rgTTjEwoN1CGUWCziPkUTXUjXmX7TMqdMNsTfuiGN1jQoVN4kGxUR4sAPN4XZ7pxb",
		// TRON with the ZEC-colliding prefixes, and a bad checksum
		"TM2TmqauSEiRf16CyFgzHV2BVxBejY9iyR",
		"TNFBzWuCbv3B6XdT1nkaXmjYd2yVy6kTQx",
		"TEx6YQKtoKrZsrBsCiDKyqJL9LMAk82mDt",
		"TM2TmqauSEiRf16CyFgzHV2BVxBejY9iyr",
		"T1111\x930000000000000000000000000000", // panicked btcutil base58.Decode
		// SOL: system program, a ZEC t3-prefix collision, a plain account
		"11111111111111111111111111111111",
		"t3oy7ETpjhovukfBGDs6x4bA5AYJ84ktmEVJadHj3o7",
		"9rAtxuhtKn8qagc3UtZFyhLrw5zkh6etv43TibaXuSKo",
		// BCH CashAddr: lower, upper and prefixed forms
		"qzfuujzhpd2ugtp2lqt2a2aqdnlwzgj04cswjhml4x",
		"QZFUUJZHPD2UGTP2LQT2A2AQDNLWZGJ04CSWJHML4X",
		"bitcoincash:qzfuujzhpd2ugtp2lqt2a2aqdnlwzgj04cswjhml4x",
	} {
		f.Add(seed)
	}

	v136 := semver.MustParse("1.136.0")
	EnableChainActivation()
	SetNetworkVersion(v136)
	f.Cleanup(resetChainActivation)

	f.Fuzz(func(t *testing.T, input string) {
		addr, err := NewAddressV136(input, v136)
		if err != nil {
			if addr != NoAddress {
				t.Fatalf("rejected %q returned %q", input, addr)
			}
			return
		}
		again, err := NewAddressV136(addr.String(), v136)
		if err != nil {
			t.Fatalf("accepted %q (as %q) rejected on re-parse: %v", input, addr, err)
		}
		if again != addr {
			t.Fatalf("not canonical: %q -> %q -> %q", input, addr, again)
		}
		if chain := addr.GetChain(v136); !chain.IsEmpty() && !addr.IsChain(chain, v136) {
			t.Fatalf("%q: GetChain %s but not IsChain", addr, chain)
		}
	})
}
