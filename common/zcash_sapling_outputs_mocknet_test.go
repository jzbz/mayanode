//go:build mocknet
// +build mocknet

package common

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"
)

const (
	// Regtest Sapling address and Sapling-only unified address.
	zecSaplingAddr   = "zregtestsapling18wz9q62v2t872a0dt70xtrfrk06hpa8a8kgej4hs7xsazk86u9er3xlkzkkmc9llx2zvz85l232"
	zecSaplingOnlyUA = "uregtest1yza8lfdp5l0gfek92x8kjztdg2a385re8kvx80apfwy6ymy77xjx2gwf0f8llgpdmhrk4tvkzw6du9mmz6lvrufaw0r6f66wys5grjq0"
	// Transparent receiver of zecRev0UA (and of its Revision 2 tu… encoding).
	zecRev0UATransparent = "tmW8vdHND198SPheYfb3c8PAQSJsSLBNEP4"
)

func (s ChainSuite) TestZECSaplingOutputsDisabledGate(c *C) {
	for _, tc := range []struct {
		version string
		value   int64
		want    bool
	}{
		{"1.135.4", 1, false}, // below the gate the mimir is ignored
		{"1.135.4", -1, false},
		{"1.135.5", -1, false}, // unset
		{"1.135.5", 0, false},
		{"1.135.5", 1, true},
		{"1.135.5", 3_800_000, true}, // e.g. set to the activation height
		{"1.136.0", 1, true},
		{"1.136.0", 0, false},
	} {
		c.Check(ZECSaplingOutputsDisabled(semver.MustParse(tc.version), tc.value), Equals, tc.want, Commentf("%s %d", tc.version, tc.value))
	}
}

func (s ChainSuite) TestZcashTransparentReceiver(c *C) {
	v1355, v136 := semver.MustParse("1.135.5"), semver.MustParse("1.136.0")
	for _, tc := range []struct {
		addr       string
		at1355     string
		at136      string
		shieldedAt string // NormalizeZcashAddressForOutbound at 1.136.0 starts with this
	}{
		{zecRev0UA, zecRev0UATransparent, zecRev0UATransparent, "zregtestsapling1"},
		{zecRev2TU, "", zecRev0UATransparent, "zregtestsapling1"}, // Revision 2: from 1.136.0
		{zecTAddr, zecTAddr, zecTAddr, "tm"},
		{zecSaplingAddr, "", "", "zregtestsapling1"},
		{zecSaplingOnlyUA, "", "", "zregtestsapling1"},
		{zecRev2ZU, "", "", "zregtestsapling1"},
	} {
		comment := Commentf("%s", tc.addr[:16])
		for _, v := range []struct {
			version semver.Version
			want    string
		}{{v1355, tc.at1355}, {v136, tc.at136}} {
			got, ok := Address(tc.addr).ZcashTransparentReceiver(v.version)
			c.Check(ok, Equals, v.want != "", comment)
			c.Check(got.String(), Equals, v.want, comment)

			// Matching accepts the transparent receiver only.
			c.Check(Address(tc.addr).IsZcashTransparentOutboundTo(Address(v.want), v.version), Equals, v.want != "", comment)
			c.Check(Address(tc.addr).IsZcashTransparentOutboundTo(Address(zecSaplingAddr), v.version), Equals, false, comment)
		}
		normalized := Address(tc.addr).NormalizeZcashAddressForOutbound(v136).String()
		c.Check(normalized[:len(tc.shieldedAt)], Equals, tc.shieldedAt, comment)
	}
	_, ok := NoAddress.ZcashTransparentReceiver(v136)
	c.Check(ok, Equals, false)
}

func (s ChainSuite) TestZECOutboundMemoLimitV1355(c *C) {
	v135, v1355, v136 := semver.MustParse("1.135.0"), semver.MustParse("1.135.5"), semver.MustParse("1.136.0")
	for _, addr := range []string{zecRev0UA, zecRev2ZU, zecOTRev0, zecTAddr, zecSaplingAddr} {
		dest := Address(addr)
		comment := Commentf("%s", addr[:12])
		for _, v := range []semver.Version{v135, v1355, v136} {
			// Off: exactly MaxOutboundMemoLength.
			c.Check(ZECChain.MaxOutboundMemoLengthV1355(dest, v, false), Equals, ZECChain.MaxOutboundMemoLength(dest, v), comment)
			// On: the transparent OP_RETURN limit.
			c.Check(ZECChain.MaxOutboundMemoLengthV1355(dest, v, true), Equals, 80, comment)
		}
	}
	// Other chains ignore the switch.
	c.Check(BTCChain.MaxOutboundMemoLengthV1355(Address(zecRev0UA), v136, true), Equals, BTCChain.MaxOutboundMemoLength(Address(zecRev0UA), v136))
}
