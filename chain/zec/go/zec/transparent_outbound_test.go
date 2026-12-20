package zec_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
)

// Regtest fixtures from TestValidateAddress / TestDeriveUnifiedAddressComponents.
const (
	uaSaplingTransparent  = "uregtest1x5f6a9gfqzfwv9d9eqks96kc3mwr2uddtpqm822hvl2e3t5ry0c0elycc7u4lj3au70d38yc6kd8mp0vmatakuc75ee8jg392u089dlr834a53nuue5668ncmtyn4sjfqqpmx25ves6"
	uaOrchardTransparent  = "uregtest1a5dwgmvaedw33rn62cq8jn3d0ueen33q0fswtjqxkl06me0km6yjtflt7hwaap45m522tp4zuy2kpamcfy6wcvgs7xef30z2twgy4w3wfxy5e3d4xxseud73mxhn9g0c4kz6gkcmspx"
	uaSaplingOnly         = "uregtest1yza8lfdp5l0gfek92x8kjztdg2a385re8kvx80apfwy6ymy77xjx2gwf0f8llgpdmhrk4tvkzw6du9mmz6lvrufaw0r6f66wys5grjq0"
	uaOrchardOnly         = "uregtest1ghp4jrl7v53pxpcjgd3vqnujsefxcn4j5qh7g2zhws6ml2jd7dav635hn4fzspyg9ndg2tsy2yq033v3xzpz9y6z4pd28gh0qs0xfttt"
	saplingAddress        = "zregtestsapling18wz9q62v2t872a0dt70xtrfrk06hpa8a8kgej4hs7xsazk86u9er3xlkzkkmc9llx2zvz85l232"
	rev0UATransparent     = "tmW8vdHND198SPheYfb3c8PAQSJsSLBNEP4"
	transparentRegtest    = "tmGys6dBuEGjch5LFnhdo5gpSa7jiNRWse6"
	gateVersion           = "1.135.5"
	gateVersionRev2       = "1.136.0"
	preGateVersionForTest = "1.135.4"
)

func (s ZecSuite) TestNormalizeAddressForTransparentOutbound(c *C) {
	net := zec.NetworkRegtest
	inboundUA, err := zec.DeriveInboundShieldedInfo(shieldedMnemonic, net)
	c.Assert(err, IsNil)
	transparentOf := func(ua string) string {
		comps, compErr := zec.DeriveUnifiedAddressComponents(ua, net)
		c.Assert(compErr, IsNil)
		c.Assert(comps.Transparent, NotNil, Commentf("%s", ua))
		return *comps.Transparent
	}
	c.Assert(transparentOf(rev0UA), Equals, rev0UATransparent)

	for _, v := range []string{gateVersion, gateVersionRev2} {
		ver := semver.MustParse(v)
		cases := []struct {
			address string
			want    string // "" = no transparent receiver
		}{
			{transparentRegtest, transparentRegtest},
			{rev0UA, rev0UATransparent},                                 // Sapling-first before: now transparent
			{uaSaplingTransparent, transparentOf(uaSaplingTransparent)}, // Sapling-first before: now transparent
			{uaOrchardTransparent, transparentOf(uaOrchardTransparent)}, // already transparent
			{saplingAddress, ""},                                        // zs: refused
			{uaSaplingOnly, ""},                                         // shielded-only UA: refused
			{inboundUA.Ua, ""},                                          // Sapling + Orchard, no transparent receiver
			{inboundUA.SaplingReceiver, ""},                             // zs: refused
		}
		for _, tc := range cases {
			got, gotErr := zec.NormalizeAddressForTransparentOutbound(tc.address, net, ver)
			if tc.want == "" {
				c.Check(gotErr, NotNil, Commentf("%s %s", v, tc.address))
				c.Check(errors.Is(gotErr, zec.ErrNoTransparentReceiver), Equals, true, Commentf("%s %s", v, tc.address))
				continue
			}
			c.Check(gotErr, IsNil, Commentf("%s %s", v, tc.address))
			c.Check(got, Equals, tc.want, Commentf("%s %s", v, tc.address))
			c.Check(zec.IsTransparentReceiver(got, net), Equals, true)
		}
		// An orchard-only UA is not a valid destination from 1.131.0 at all.
		_, err = zec.NormalizeAddressForTransparentOutbound(uaOrchardOnly, net, ver)
		c.Check(err, NotNil)
		_, err = zec.NormalizeAddressForTransparentOutbound("bogus", net, ver)
		c.Check(err, NotNil)
	}

	// Revision 2 encodings: accepted from 1.136.0 only, like every other
	// address rule; the transparent receiver is the Revision 0 one. A zu…
	// encoding carries no transparent receiver.
	got, err := zec.NormalizeAddressForTransparentOutbound(rev2TU, net, semver.MustParse(gateVersionRev2))
	c.Assert(err, IsNil)
	c.Check(got, Equals, rev0UATransparent)
	_, err = zec.NormalizeAddressForTransparentOutbound(rev2ZU, net, semver.MustParse(gateVersionRev2))
	c.Check(errors.Is(err, zec.ErrNoTransparentReceiver), Equals, true)
	_, err = zec.NormalizeAddressForTransparentOutbound(rev2TU, net, semver.MustParse(gateVersion))
	c.Check(err, NotNil)
	c.Check(errors.Is(err, zec.ErrNoTransparentReceiver), Equals, false)

	// The ungated normalization is untouched: Sapling first.
	n, err := zec.NormalizeAddressForOutbound(rev0UA, net, semver.MustParse(gateVersionRev2))
	c.Assert(err, IsNil)
	c.Check(strings.HasPrefix(n, "zregtestsapling1"), Equals, true)
	n, err = zec.NormalizeAddressForOutbound(rev0UA, net, semver.MustParse(preGateVersionForTest))
	c.Assert(err, IsNil)
	c.Check(strings.HasPrefix(n, "zregtestsapling1"), Equals, true)
}

func (s ZecSuite) TestIsTransparentReceiver(c *C) {
	net := zec.NetworkRegtest
	c.Check(zec.IsTransparentReceiver(transparentRegtest, net), Equals, true)
	c.Check(zec.IsTransparentReceiver(rev0UATransparent, net), Equals, true)
	for _, a := range []string{rev0UA, uaSaplingTransparent, uaOrchardTransparent, uaSaplingOnly, uaOrchardOnly, saplingAddress, rev2TU, rev2ZU, "", "bogus"} {
		c.Check(zec.IsTransparentReceiver(a, net), Equals, false, Commentf("%s", a))
	}
	// A TEX address is a transparent payment but not a single transparent
	// receiver the builder can be handed as is.
	tex, err := zec.NormalizeAddressForOutbound("textest1qyqszqgpqyqszqgpqyqszqgpqyqszqgpfcjgfy", zec.NetworkTest, semver.MustParse(gateVersion))
	if err == nil {
		c.Check(zec.IsTransparentReceiver(tex, zec.NetworkTest), Equals, true)
	}
	c.Check(zec.IsTransparentReceiver("textest1qyqszqgpqyqszqgpqyqszqgpqyqszqgpfcjgfy", zec.NetworkTest), Equals, false)
	// Network mismatch.
	c.Check(zec.IsTransparentReceiver(transparentRegtest, zec.NetworkMain), Equals, false)
}

// Pins NormalizeAddressForTransparentOutbound over the cross-version corpus,
// at 1.135.5 (the 1.131 address rules) and 1.136.0 (Revision 2 rules). The
// gate it serves is consensus: a change here must be deliberate. Regenerate
// with XVER_ADDR_V1355_OUT=<path> and review the diff. The v135/v136 goldens
// are not touched by this function.
func (s ZecSuite) TestXVerTransparentOutboundCorpus(c *C) {
	var out strings.Builder
	digest := func(v string, err error) string {
		switch {
		case errors.Is(err, zec.ErrNoTransparentReceiver):
			return "NOT"
		case err != nil:
			return "ERR"
		}
		h := sha256.Sum256([]byte(v))
		return hex.EncodeToString(h[:8])
	}
	nets := []struct {
		name string
		net  zec.Network
	}{{"main", zec.NetworkMain}, {"test", zec.NetworkTest}, {"regtest", zec.NetworkRegtest}}
	v1355, v136 := semver.MustParse(gateVersion), semver.MustParse(gateVersionRev2)
	for i, a := range readXVerLines(c, "testdata/xver_addr_corpus.txt") {
		for _, n := range nets {
			t1355, err1355 := zec.NormalizeAddressForTransparentOutbound(a, n.net, v1355)
			t136, err136 := zec.NormalizeAddressForTransparentOutbound(a, n.net, v136)
			fmt.Fprintf(&out, "a%d %s t1355=%s t136=%s tr=%t\n", i, n.name,
				digest(t1355, err1355), digest(t136, err136), zec.IsTransparentReceiver(a, n.net))
		}
	}
	if path := os.Getenv("XVER_ADDR_V1355_OUT"); path != "" {
		c.Assert(os.WriteFile(path, []byte(out.String()), 0o644), IsNil)
	}
	want := readXVerLines(c, "testdata/xver_addr_lib_v1355.txt")
	got := strings.Split(strings.TrimSpace(out.String()), "\n")
	c.Assert(len(got), Equals, len(want))
	for i := range got {
		if strings.TrimSpace(got[i]) != want[i] {
			c.Errorf("transparent-outbound verdict changed:\n got  %s\n want %s", got[i], want[i])
		}
	}
}
