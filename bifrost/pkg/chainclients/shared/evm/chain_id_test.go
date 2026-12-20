package evm

import (
	"math/big"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

type ChainIDSuite struct{}

var _ = Suite(&ChainIDSuite{})

// TestResolveChainID covers every network's table without build tags.
func (s *ChainIDSuite) TestResolveChainID(c *C) {
	for _, tc := range []struct {
		network common.ChainNetwork
		chain   common.Chain
		id      int64
	}{
		{common.MainNet, common.ETHChain, 1},
		{common.MainNet, common.ARBChain, 42161},
		{common.MainNet, common.AVAXChain, 43114},
		{common.StageNet, common.ETHChain, 1},
		{common.StageNet, common.ARBChain, 42161},
		{common.MockNet, common.ETHChain, 1337},
		{common.MockNet, common.ARBChain, 412346},
		{common.MockNet, common.AVAXChain, 43112},
		{common.MainNet, common.BSCChain, 56},
		{common.StageNet, common.BSCChain, 56},
		{common.MockNet, common.BSCChain, 1397},
	} {
		got, err := resolveChainID(tc.network, tc.chain, 0, big.NewInt(tc.id))
		c.Assert(err, IsNil, Commentf("%d %s", tc.network, tc.chain))
		c.Check(got.Int64(), Equals, tc.id)
	}

	// cross-EVM wiring: an ARB client pointed at an Ethereum RPC refuses to start
	_, err := resolveChainID(common.MainNet, common.ARBChain, 0, big.NewInt(1))
	c.Assert(err, NotNil)
	_, err = resolveChainID(common.MainNet, common.ETHChain, 0, big.NewInt(42161))
	c.Assert(err, NotNil)
	// mocknet ETH and ARB never share an id
	_, err = resolveChainID(common.MockNet, common.ARBChain, 0, big.NewInt(1337))
	c.Assert(err, NotNil)

	// BSC never accepts another EVM chain's id (replay protection across ETH/ARB/BSC)
	for _, network := range []common.ChainNetwork{common.MainNet, common.StageNet, common.MockNet} {
		for _, other := range []int64{1, 1337, 42161, 412346, 43114, 43112, 31337, 97} {
			_, err = resolveChainID(network, common.BSCChain, 0, big.NewInt(other))
			c.Check(err, NotNil, Commentf("network %d id %d", network, other))
		}
	}
	// mocknet ids are pairwise distinct
	seen := map[int64]common.Chain{}
	for chain, id := range expectedChainIDs[common.MockNet] {
		prev, dup := seen[id]
		c.Check(dup, Equals, false, Commentf("%s and %s share mocknet id %d", chain, prev, id))
		seen[id] = chain
	}

	// a chain without a built-in id must be configured
	unknown := common.Chain("ZZZ")
	_, err = resolveChainID(common.MainNet, unknown, 0, big.NewInt(56))
	c.Assert(err, NotNil)
	got, err := resolveChainID(common.MainNet, unknown, 56, big.NewInt(56))
	c.Assert(err, IsNil)
	c.Check(got.Int64(), Equals, int64(56))
	_, err = resolveChainID(common.MainNet, unknown, 56, big.NewInt(1))
	c.Assert(err, NotNil)

	// configuration overrides the built-in value (e.g. a forked mocknet)
	got, err = resolveChainID(common.MockNet, common.ETHChain, 31337, big.NewInt(31337))
	c.Assert(err, IsNil)
	c.Check(got.Int64(), Equals, int64(31337))
	_, err = resolveChainID(common.MockNet, common.ETHChain, 31337, big.NewInt(1337))
	c.Assert(err, NotNil)

	// invalid inputs
	_, err = resolveChainID(common.MainNet, common.ETHChain, -1, big.NewInt(1))
	c.Assert(err, NotNil)
	_, err = resolveChainID(common.MainNet, common.ETHChain, 0, nil)
	c.Assert(err, NotNil)
	_, err = resolveChainID(common.MainNet, common.ETHChain, 0, big.NewInt(0))
	c.Assert(err, NotNil)
	_, err = resolveChainID(common.MainNet, common.ETHChain, 0, new(big.Int).Lsh(big.NewInt(1), 70))
	c.Assert(err, NotNil)

	// the returned value never aliases the rpc value
	rpcID := big.NewInt(1)
	got, err = resolveChainID(common.MainNet, common.ETHChain, 0, rpcID)
	c.Assert(err, IsNil)
	got.SetInt64(2)
	c.Check(rpcID.Int64(), Equals, int64(1))
}
