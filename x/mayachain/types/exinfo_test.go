package types

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"
)

type ExInfoTestSuite struct{}

var _ = Suite(&ExInfoTestSuite{})

// The solvency ExInfo reason (MR !698) is consensus-relevant: it must only become valid
// from the version it shipped in, so nodes on older binaries and nodes on the new binary
// agree on every MsgExInfo until the network itself reaches 1.135.0.
func (s *ExInfoTestSuite) TestIsValidExInfoReasonVersionGate(c *C) {
	before := semver.MustParse("1.134.0")
	at := semver.MustParse("1.135.0")

	c.Check(IsValidExInfoReason(HaltChainExInfoReasonID, before), Equals, true)
	c.Check(IsValidExInfoReason(SolvencyExInfoReasonID, before), Equals, false)

	c.Check(IsValidExInfoReason(HaltChainExInfoReasonID, at), Equals, true)
	c.Check(IsValidExInfoReason(SolvencyExInfoReasonID, at), Equals, true)

	c.Check(IsValidExInfoReason(0, at), Equals, false)
	c.Check(IsValidExInfoReason(99, at), Equals, false)
}
