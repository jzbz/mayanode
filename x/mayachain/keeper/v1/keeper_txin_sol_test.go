package keeperv1

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type KeeperTxInSOLSuite struct{}

var _ = Suite(&KeeperTxInSOLSuite{})

// A SOL out hash linked to an inbound must be returned by GetObservedLink,
// otherwise the slasher does not see an in-flight SOL outbound.
func (s *KeeperTxInSOLSuite) TestObservedLinkKeepsSOLHash(c *C) {
	ctx, k := setupKeeperForTest(c)
	in := GetRandomTxHash()
	sol := types.GetRandomSOLTxHash()
	hex := GetRandomTxHash()

	k.SetObservedLink(ctx, in, sol)
	k.SetObservedLink(ctx, in, hex)
	links := k.GetObservedLink(ctx, in)
	c.Assert(links, HasLen, 2)
	c.Check(links[0].String(), Equals, sol.String())
	c.Check(links[1], Equals, hex)
	c.Check(links, DeepEquals, []common.TxID{sol, hex})
}
