package zec

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// Cross-version corpus. testdata/xver_lib_v135.txt is this test's output from
// the library shipped up to v1.135 (develop d15755f26). Address derivation and
// transparent-only spends must match it byte for byte; spends with shielded
// outputs build a different transaction under the NU7-capable crates, so
// validators on mixed libraries cannot co-sign them (see the v1.136 rollout:
// ZEC signing halts until every signer runs the new library).
func TestXVerCorpus(t *testing.T) {
	var out strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&out, f+"\n", a...) }
	mnemonics := []string{
		"letter advice cage absurd amount doctor acoustic avoid letter advice cage above",
		"abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about",
	}
	nets := map[string]Network{"main": NetworkMain, "test": NetworkTest, "regtest": NetworkRegtest}
	for _, nn := range []string{"main", "test", "regtest"} {
		n := nets[nn]
		for mi, m := range mnemonics {
			acc, err := DeriveAccountFromMnemonic(m, n)
			p("acct %s m%d err=%v pub=%x t=%s tex=%s s=%s o=%s u=%s", nn, mi, err, acc.PublicKey, acc.Transparent, acc.Tex, acc.Sapling, acc.Orchard, acc.Unified)
			info, err := DeriveInboundShieldedInfo(m, n)
			p("inbound %s m%d err=%v ua=%s s=%s o=%s uivk=%s", nn, mi, err, info.Ua, info.SaplingReceiver, info.OrchardReceiver, info.Uivk)
		}
	}
	// Transaction corpus: vault = account 0 of mnemonic 0.
	type tcase struct {
		name   string
		net    Network
		height uint32
		to     func(a, b ZecAccount) string
		memo   string
	}
	cases := []tcase{
		{"t-out", NetworkRegtest, 187, func(a, b ZecAccount) string { return b.Transparent }, "OUT:e56420fd3c149e25c9795dcc93aa97d4af780d221ae5f7d47d3063b15cf6977f"},
		{"tex-out", NetworkRegtest, 187, func(a, b ZecAccount) string { return b.Tex }, ""},
		{"sapling-out", NetworkRegtest, 187, func(a, b ZecAccount) string { return b.Sapling }, "OUT:e56420fd3c149e25c9795dcc93aa97d4af780d221ae5f7d47d3063b15cf6977f"},
		{"ua-out", NetworkRegtest, 187, func(a, b ZecAccount) string { return b.Unified }, ""},
		{"orchard-out-nu6.2", NetworkRegtest, 5, func(a, b ZecAccount) string { return b.Orchard }, "memo"},
		{"sapling-out-nu6.2", NetworkRegtest, 5, func(a, b ZecAccount) string { return b.Sapling }, ""},
		{"t-out-main", NetworkMain, 3_200_000, func(a, b ZecAccount) string { return b.Transparent }, ""},
		{"sapling-out-main", NetworkMain, 3_200_000, func(a, b ZecAccount) string { return b.Sapling }, "OUT:abc"},
		{"orchard-out-main", NetworkMain, 3_000_000, func(a, b ZecAccount) string { return b.Orchard }, ""},
	}
	for _, tc := range cases {
		vault, err := DeriveAccountFromMnemonic(mnemonics[0], tc.net)
		if err != nil {
			t.Fatal(err)
		}
		dest, err := DeriveAccountFromMnemonic(mnemonics[1], tc.net)
		if err != nil {
			t.Fatal(err)
		}
		script, err := TransparentScript(vault.Transparent, tc.net)
		p("script %s %s err=%v", tc.name, script, err)
		txid1 := "2a57431ffb39c1bcecb3aae4df4bc4389792da967e113421fa98b2edd593e02e"
		txid2 := "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9"
		ptx := PartialTx{
			Height: tc.height,
			Inputs: []Utxo{
				{Txid: txid1, Height: 1, Vout: 1, Script: script, Value: 5_000_000_000},
				{Txid: txid2, Height: 2, Vout: 0, Script: script, Value: 1_500_000_000},
			},
			Outputs: []Output{
				{Address: tc.to(vault, dest), Amount: 100_000, Memo: tc.memo},
				{Address: vault.Transparent, Amount: 6_499_800_000},
			},
			Fee:          100_000,
			ExpiryHeight: tc.height + 40,
		}
		got, err := BuildPtx(vault.PublicKey, ptx, tc.net)
		p("ptx %s err=%v txid=%x ver=%d", tc.name, err, got.Txid, got.Version)
		for i, sh := range got.Sighashes {
			p("  sighash %s[%d]=%x", tc.name, i, sh)
		}
	}
	if path := os.Getenv("XVER_OUT"); path != "" {
		_ = os.WriteFile(path, []byte(out.String()), 0o644)
	}
	golden, err := os.ReadFile("testdata/xver_lib_v135.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimSpace(string(golden)), "\n")
	got := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(got) != len(want) {
		t.Fatalf("corpus has %d lines, golden %d", len(got), len(want))
	}
	shielded := map[string]bool{
		"sapling-out": true, "ua-out": true, "orchard-out-nu6.2": true,
		"sapling-out-nu6.2": true, "sapling-out-main": true, "orchard-out-main": true,
	}
	for i := range got {
		f := strings.Fields(strings.TrimPrefix(got[i], "  "))
		name := strings.SplitN(f[1], "[", 2)[0]
		if (f[0] == "ptx" || f[0] == "sighash") && shielded[name] {
			if got[i] == want[i] {
				t.Errorf("shielded case %s now matches the v1.135 library; revisit the rollout halt", name)
			}
			continue
		}
		if got[i] != want[i] {
			t.Errorf("differs from the v1.135 library:\n got  %s\n want %s", got[i], want[i])
		}
	}
}
