//go:build mocknet || regtest
// +build mocknet regtest

package constants

import (
	"testing"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"

	. "gopkg.in/check.v1"
)

func TestPackage(t *testing.T) { TestingT(t) }

type ConstantsTestnetSuite struct{}

var _ = Suite(&ConstantsTestnetSuite{})

func (s *ConstantsTestnetSuite) TestTestNet(c *C) {
	consts := NewConstantValue010()
	c.Check(consts.GetInt64Value(MinimumBondInCacao), Equals, int64(100000000))
}

func (s *ConstantsTestnetSuite) TestUIVK(c *C) {
	consts := NewConstantValueVCUR()
	uivk := consts.GetStringValue(ZECUIVK)
	ua := consts.GetStringValue(ZECUnifiedAddress)
	match, err := zec.UivkMatchesUnifiedAddress(uivk, ua, zec.NetworkRegtest)
	c.Assert(err, IsNil, Commentf("UIVK: %s, UA: %s", uivk, ua))
	c.Assert(match, Equals, true, Commentf("UIVK: %s, UA: %s", uivk, ua))
}
