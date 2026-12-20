package mayachain

import (
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type MemoSOLSuite struct{}

var _ = Suite(&MemoSOLSuite{})

// OUT:/REFUND: memos with a SOL tx id parse from 1.136.0 only. Below 1.136.0
// the parser keeps NewTxID, so a binary with SOL support gives the same result
// (a parse error, i.e. a refund) as a binary without it during a rolling
// upgrade.
func (s *MemoSOLSuite) TestSOLTxIDGatedByVersion(c *C) {
	v135 := semver.MustParse("1.135.0")
	v136 := semver.MustParse("1.136.0")
	solHash := types.GetRandomSOLTxHash()
	hexHash := types.GetRandomTxHash()

	for _, prefix := range []string{"OUT:", "REFUND:", "out:", "refund:"} {
		// below 1.136.0: same error as NewTxID
		_, err := ParseMemo(v135, prefix+solHash.String())
		c.Assert(err, NotNil, Commentf("%s", prefix))
		_, idErr := common.NewTxID(solHash.String())
		c.Check(strings.Contains(err.Error(), idErr.Error()), Equals, true, Commentf("%s", err))

		// from 1.136.0: parsed, case preserved
		m, err := ParseMemo(v136, prefix+solHash.String())
		c.Assert(err, IsNil, Commentf("%s", prefix))
		c.Check(m.IsOutbound(), Equals, true)
		c.Check(m.GetTxID().String(), Equals, solHash.String())

		// hex ids give the same result at both versions
		m1, err1 := ParseMemo(v135, prefix+hexHash.String())
		m2, err2 := ParseMemo(v136, prefix+hexHash.String())
		c.Assert(err1, IsNil)
		c.Assert(err2, IsNil)
		c.Check(m1.GetTxID(), Equals, m2.GetTxID())
		c.Check(m1.GetType(), Equals, m2.GetType())
	}

	// a corrupted SOL id (not 64 bytes) never parses
	bad := solHash.String()[:len(solHash.String())-3]
	for _, v := range []semver.Version{v135, v136} {
		_, err := ParseMemo(v, "OUT:"+bad)
		c.Check(err, NotNil)
	}

	// the 80-byte truncation of OUT:<sig> (txout trim) is not a valid id either
	truncated := ("OUT:" + solHash.String())[:80]
	_, err := ParseMemo(v136, truncated)
	c.Check(err, NotNil)
}
