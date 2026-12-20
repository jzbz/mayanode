package zec_test

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
)

// Cross-version corpus for the pre-1.136 address rules and for shielded output
// recovery. Both run unchanged while the network version stays below 1.136.0,
// so during the rollout old and new binaries must agree on every verdict.
//
//   - testdata/xver_addr_corpus.txt: crafted addresses (ZIP 316 metadata items,
//     unknown typecodes, receiver subsets, bad receivers, padding variants,
//     Revision 2 encodings, mangled strings), checked on every network.
//   - testdata/xver_decrypt_txs_v135.txt: shielded transactions built by the
//     v1.135 library.
//   - testdata/xver_addr_lib_v135.txt: this test's output from the library
//     shipped up to v1.135 (develop d15755f26), which the current library must
//     reproduce line for line.
//   - testdata/xver_addr_lib_v136.txt: TestXVerAddressV136Corpus output for the
//     1.136 rules and the unversioned TransparentScript and
//     DeriveUnifiedAddressComponents, from the zcash_address 0.15 library.
//
// XVER_ADDR_OUT=<path> writes this run's output; XVER_BUILD_TXS=<path> builds
// the transaction file (run against the v1.135 library only);
// XVER_ADDR_V136_OUT=<path> writes the 1.136 output.
func (s ZecSuite) TestXVerAddressAndDecryptCorpus(c *C) {
	if path := os.Getenv("XVER_BUILD_TXS"); path != "" {
		c.Assert(os.WriteFile(path, []byte(buildXVerDecryptTxs(c)), 0o644), IsNil)
	}

	var out strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&out, f+"\n", a...) }
	verdict := func(err error) string {
		if err != nil {
			return "ERR"
		}
		return "ok"
	}
	boolOrErr := func(b bool, err error) string {
		if err != nil {
			return "ERR"
		}
		return strconv.FormatBool(b)
	}
	digest := func(v string, err error) string {
		if err != nil {
			return "ERR"
		}
		h := sha256.Sum256([]byte(v))
		return hex.EncodeToString(h[:8])
	}

	nets := []struct {
		name string
		net  zec.Network
	}{{"main", zec.NetworkMain}, {"test", zec.NetworkTest}, {"regtest", zec.NetworkRegtest}}
	for i, a := range readXVerLines(c, "testdata/xver_addr_corpus.txt") {
		for _, n := range nets {
			t125, err125 := zec.IsOrHasTransparentV125(a, n.net)
			t127, err127 := zec.IsOrHasTransparentV127(a, n.net)
			ss, errSS := zec.ValidateShieldedSource(a, n.net)
			n127, errN127 := zec.NormalizeAddressForOutboundV127(a, n.net)
			n130, errN130 := zec.NormalizeAddressForOutboundV130(a, n.net)
			p("a%d %s v1=%s v124=%s v127=%s v130=%s t124=%t t125=%s t127=%s ss=%s n127=%s n130=%s",
				i, n.name,
				verdict(zec.ValidateAddressV1(a, n.net)),
				verdict(zec.ValidateAddressV124(a, n.net)),
				verdict(zec.ValidateAddressV127(a, n.net)),
				verdict(zec.ValidateAddressV130(a, n.net)),
				zec.IsTransparentAddressV124(a, n.net),
				boolOrErr(t125, err125), boolOrErr(t127, err127), boolOrErr(ss, errSS),
				digest(n127, errN127), digest(n130, errN130))
		}
	}

	for _, line := range readXVerLines(c, "testdata/xver_decrypt_txs_v135.txt") {
		f := strings.Fields(line)
		c.Assert(f, HasLen, 4)
		height, err := strconv.ParseUint(f[2], 10, 32)
		c.Assert(err, IsNil)
		tx, err := hex.DecodeString(f[3])
		c.Assert(err, IsNil)
		outs, err := zec.DecryptShieldedOutputs(tx, xverNet(c, f[1]), uint32(height))
		p("d %s %s err=%s n=%d", f[0], f[1], verdict(err), len(outs))
		for j, o := range outs {
			p("  d %s[%d] pool=%d addr=%s amount=%d memo=%q", f[0], j, o.Pool, o.Address, o.Amount, o.Memo)
		}
	}

	if path := os.Getenv("XVER_ADDR_OUT"); path != "" {
		c.Assert(os.WriteFile(path, []byte(out.String()), 0o644), IsNil)
	}
	want := readXVerLines(c, "testdata/xver_addr_lib_v135.txt")
	got := strings.Split(strings.TrimSpace(out.String()), "\n")
	c.Assert(len(got), Equals, len(want))
	for i := range got {
		if strings.TrimSpace(got[i]) != want[i] {
			c.Errorf("differs from the v1.135 library:\n got  %s\n want %s", got[i], want[i])
		}
	}
}

// Pins the 1.136 address rules across library bumps. A pre-release crate bump
// can change these verdicts without a compile error: zcash_address 0.15 defines
// typecode 0x04 (PQ-P2SH) and rejects it in a Revision 0 unified address, which
// the 0.14 line accepted as an unknown receiver. A change here must be
// deliberate: regenerate with XVER_ADDR_V136_OUT=<path> and review the diff.
func (s ZecSuite) TestXVerAddressV136Corpus(c *C) {
	var out strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&out, f+"\n", a...) }
	verdict := func(err error) string {
		if err != nil {
			return "ERR"
		}
		return "ok"
	}
	boolOrErr := func(b bool, err error) string {
		if err != nil {
			return "ERR"
		}
		return strconv.FormatBool(b)
	}
	digest := func(v string, err error) string {
		if err != nil {
			return "ERR"
		}
		h := sha256.Sum256([]byte(v))
		return hex.EncodeToString(h[:8])
	}
	opt := func(v *string) string {
		if v == nil {
			return "-"
		}
		h := sha256.Sum256([]byte(*v))
		return hex.EncodeToString(h[:4])
	}

	nets := []struct {
		name string
		net  zec.Network
	}{{"main", zec.NetworkMain}, {"test", zec.NetworkTest}, {"regtest", zec.NetworkRegtest}}
	for i, a := range readXVerLines(c, "testdata/xver_addr_corpus.txt") {
		for _, n := range nets {
			t136, errT136 := zec.IsOrHasTransparentV136(a, n.net)
			ss136, errSS136 := zec.ValidateShieldedSourceV136(a, n.net)
			n136, errN136 := zec.NormalizeAddressForOutboundV136(a, n.net)
			script, errScript := zec.TransparentScript(a, n.net)
			comps := "ERR"
			if uc, err := zec.DeriveUnifiedAddressComponents(a, n.net); err == nil {
				comps = fmt.Sprintf("%s/%s/%s/%s", opt(uc.Transparent), opt(uc.Tex), opt(uc.Sapling), opt(uc.Orchard))
			}
			p("a%d %s v136=%s t136=%s ss136=%s n136=%s script=%s uac=%s",
				i, n.name,
				verdict(zec.ValidateAddressV136(a, n.net)),
				boolOrErr(t136, errT136), boolOrErr(ss136, errSS136),
				digest(n136, errN136), digest(script, errScript), comps)
		}
	}

	if path := os.Getenv("XVER_ADDR_V136_OUT"); path != "" {
		c.Assert(os.WriteFile(path, []byte(out.String()), 0o644), IsNil)
	}
	want := readXVerLines(c, "testdata/xver_addr_lib_v136.txt")
	got := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(got) != len(want) {
		c.Errorf("1.136 corpus output has %d lines, golden has %d", len(got), len(want))
	}
	for i := 0; i < len(got) && i < len(want); i++ {
		if strings.TrimSpace(got[i]) != want[i] {
			// script= and uac= are unversioned: a change there affects every version.
			c.Errorf("1.136 or unversioned (script/uac) address verdict changed:\n got  %s\n want %s", got[i], want[i])
		}
	}
}

func readXVerLines(c *C, path string) []string {
	f, err := os.Open(path)
	c.Assert(err, IsNil)
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		lines = append(lines, strings.TrimSpace(sc.Text()))
	}
	c.Assert(sc.Err(), IsNil)
	return lines
}

func xverNet(c *C, name string) zec.Network {
	switch name {
	case "main":
		return zec.NetworkMain
	case "test":
		return zec.NetworkTest
	case "regtest":
		return zec.NetworkRegtest
	}
	c.Fatalf("unknown network %q", name)
	return zec.NetworkMain
}

// buildXVerDecryptTxs builds signed shielded transactions from the regtest test
// vault: one line "name network height hex" each.
func buildXVerDecryptTxs(c *C) string {
	info, err := zec.DeriveInboundShieldedInfo(shieldedMnemonic, zec.NetworkRegtest)
	c.Assert(err, IsNil)
	acc, err := zec.DeriveAccountFromMnemonic(shieldedMnemonic, zec.NetworkRegtest)
	c.Assert(err, IsNil)
	pubKeyBytes, err := hex.DecodeString(vaultPubKeyHex)
	c.Assert(err, IsNil)

	long := strings.Repeat("x", 512)
	cases := []struct {
		name   string
		height uint32
		to     string
		memo   string
	}{
		{"sapling-memo", 211, info.SaplingReceiver, shieldedMemo},
		{"sapling-nomemo", 211, info.SaplingReceiver, ""},
		{"sapling-512", 211, info.SaplingReceiver, long},
		{"sapling-out", 211, info.SaplingReceiver, "OUT:e56420fd3c149e25c9795dcc93aa97d4af780d221ae5f7d47d3063b15cf6977f"},
		{"sapling-account", 211, acc.Sapling, "memo"},
		{"ua-inbound", 211, info.Ua, shieldedMemo},
		{"orchard-nu6.2", 5, info.OrchardReceiver, shieldedMemo},
		{"orchard-nu6.2-nomemo", 5, info.OrchardReceiver, ""},
		{"sapling-nu6.2", 5, info.SaplingReceiver, "memo"},
	}
	var b strings.Builder
	for _, tc := range cases {
		ptx := testPtx
		ptx.Height = tc.height
		ptx.ExpiryHeight = tc.height + 40
		ptx.Inputs = []zec.Utxo{{
			Txid: testPtx.Inputs[0].Txid, Height: 1, Vout: 0,
			Script: testPtx.Inputs[0].Script, Value: testPtx.Inputs[0].Value,
		}}
		change := testPtx.Inputs[0].Value - shieldedSendAmount - testPtx.Fee
		ptx.Outputs = []zec.Output{
			{Address: tc.to, Amount: shieldedSendAmount, Memo: tc.memo},
			{Address: testPtx.Outputs[1].Address, Amount: change},
		}
		built, err := zec.BuildPtx(pubKeyBytes, ptx, zec.NetworkRegtest)
		c.Assert(err, IsNil, Commentf("%s", tc.name))
		sigs := make([][]byte, len(built.Sighashes))
		for i, h := range built.Sighashes {
			sigs[i] = signSighashWithPrivKey(c, h)
		}
		tx, err := zec.ApplySignatures(pubKeyBytes, built, sigs, zec.NetworkRegtest)
		c.Assert(err, IsNil, Commentf("%s", tc.name))
		fmt.Fprintf(&b, "%s regtest %d %x\n", tc.name, tc.height, tx)
	}
	return b.String()
}
