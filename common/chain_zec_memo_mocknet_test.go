//go:build mocknet
// +build mocknet

package common

import (
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"
)

// From 1.136 a ZEC destination gets the shielded outbound memo limit only when
// Bifrost pays it on a shielded receiver. An Orchard + transparent unified
// address without Sapling is paid on its transparent receiver, so its memo is
// an 80-byte OP_RETURN. (Regtest addresses normalize only on mocknet.)
func (s ChainSuite) TestZECOutboundMemoLimitV136(c *C) {
	v135, v136 := semver.MustParse("1.135.0"), semver.MustParse("1.136.0")
	for _, tc := range []struct {
		addr       string
		before, at int
	}{
		{zecRev0UA, 512, 512}, // paid on Sapling
		{zecRev2TU, 80, 512},
		{zecRev2ZU, 80, 512},
		{zecOTRev0, 512, 80}, // paid on transparent
		{zecOTRev2, 80, 80},
		{zecTAddr, 80, 80},
	} {
		dest := Address(tc.addr)
		comment := Commentf("%s", tc.addr[:12])
		c.Check(ZECChain.MaxOutboundMemoLength(dest, v135), Equals, tc.before, comment)
		c.Check(ZECChain.MaxOutboundMemoLength(dest, v136), Equals, tc.at, comment)
		c.Check(dest.IsShieldedZcashOutboundWithVersion(v136), Equals, tc.at == 512, comment)
	}
	// Both encodings carry the same receivers and are paid on the same
	// transparent address.
	t := Address(zecOTRev0).NormalizeZcashAddressForOutbound(v136).String()
	c.Check(strings.HasPrefix(t, "tm"), Equals, true, Commentf("normalized to %s", t))
	c.Check(Address(zecOTRev2).NormalizeZcashAddressForOutbound(v136).String(), Equals, t)
	c.Check(ZECChain.MaxOutboundMemoLength(NoAddress, v136), Equals, 80)
	c.Check(BTCChain.MaxOutboundMemoLength(Address(zecRev2ZU), v136), Equals, BTCChain.MaxMemoLength(Address(zecRev2ZU)))
}
