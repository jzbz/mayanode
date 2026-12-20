package evm

import (
	"math/big"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm/evmtest"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
)

// BSCReorgSuite runs the reorg recovery cases with the BSC chain config as it ships.
// BSC is the first generic EVM chain with reorg rescans (max_reorg_rescan_blocks),
// so these are the paths its scanner takes: receipts come from eth_getBlockReceipts
// and are checked against the block hash, and every block meta is stored.
type BSCReorgSuite struct{}

var _ = Suite(&BSCReorgSuite{})

// shippedBSCConfig returns the BSC chain config of config/default.yaml.
func shippedBSCConfig(c *C) config.BifrostChainConfiguration {
	config.Init()
	for _, chain := range config.GetBifrost().Chains {
		if chain.ChainID.Equals(common.BSCChain) {
			return chain
		}
	}
	c.Fatal("no BSC chain in the default config")
	return config.BifrostChainConfiguration{}
}

// newBSCReorgFixture is the reorg fixture on a scanner with the shipped BSC block
// scanner config, pointed at the mock node.
func newBSCReorgFixture(c *C) *reorgFixture {
	shipped := shippedBSCConfig(c)
	cfg := shipped.BlockScanner
	c.Assert(cfg.ChainID, Equals, common.BSCChain)
	c.Assert(cfg.MaxReorgRescanBlocks > 0, Equals, true) // reorg recovery is on
	c.Assert(evm.BlockHashVerifiable(common.BSCChain), Equals, true)

	chain := evmtest.NewChain()
	cfg.RPCHost = chain.Server.URL
	return newReorgFixtureOn(c, chain, cfg, big.NewInt(shipped.ExpectedChainID))
}

// TestCurrentBlockFailureKeepsRecovery: a reorg is detected and the replaced block
// rescanned, then the current block's receipts fail. The retry still delivers the
// recovered deposit with the current block's.
func (s *BSCReorgSuite) TestCurrentBlockFailureKeepsRecovery(c *C) {
	f := newBSCReorgFixture(c)
	defer f.chain.Close()
	recovered := f.deposit(c)
	f.chain.SetBlock(5, 1, recovered)
	current := f.deposit(c)
	f.chain.SetBlock(6, 0, current)
	f.chain.FailReceipts(6, 1)

	_, err := f.scanner.FetchTxs(6, 1006)
	c.Assert(err, NotNil)
	c.Check(f.fetch(c, f.scanner, 6), DeepEquals, hashesOf(recovered, current))
	c.Check(f.scanner.globalErrataQueue, HasLen, 1) // the replaced deposit
}

// TestEmptyBlockAfterReorg: the first block after a reorg is empty. It detects the
// reorg, so the deposit of the new block 5 is observed, block 5's meta holds the
// new hash and the replaced deposit gets an errata.
func (s *BSCReorgSuite) TestEmptyBlockAfterReorg(c *C) {
	f := newBSCReorgFixture(c)
	defer f.chain.Close()
	recovered := f.deposit(c)
	block5 := f.chain.SetBlock(5, 1, recovered)
	f.chain.SetBlock(6, 0)
	next := f.deposit(c)
	f.chain.SetBlock(7, 0, next)

	c.Check(f.fetch(c, f.scanner, 6), DeepEquals, hashesOf(recovered))
	c.Check(f.fetch(c, f.scanner, 7), DeepEquals, hashesOf(next))
	meta, err := f.scanner.blockMetaAccessor.GetBlockMeta(5)
	c.Assert(err, IsNil)
	c.Check(meta.BlockHash, Equals, block5.Hash().Hex())
	c.Check(f.scanner.globalErrataQueue, HasLen, 1) // the replaced deposit
}

// TestRestartKeepsRecovery: bifrost restarts (a new scanner on the same LevelDB)
// after a block that detected the reorg failed, once with the current block's
// receipts failing and once with the rescan under an empty block failing. The
// restarted scanner no longer sees the reorg, but delivers the stored rescan.
func (s *BSCReorgSuite) TestRestartKeepsRecovery(c *C) {
	for _, empty := range []bool{false, true} {
		f := newBSCReorgFixture(c)
		recovered := f.deposit(c)
		f.chain.SetBlock(5, 1, recovered)
		want := hashesOf(recovered)
		if empty {
			f.chain.SetBlock(6, 0)
			f.chain.FailReceipts(5, 1)
		} else {
			current := f.deposit(c)
			f.chain.SetBlock(6, 0, current)
			f.chain.FailReceipts(6, 1)
			want = hashesOf(recovered, current)
		}
		next := f.deposit(c)
		f.chain.SetBlock(7, 0, next)

		_, err := f.scanner.FetchTxs(6, 1006)
		c.Assert(err, NotNil, Commentf("empty: %v", empty))
		c.Check(f.scanner.globalErrataQueue, HasLen, 1, Commentf("empty: %v", empty))

		restarted := f.newScanner(c)
		c.Check(f.fetch(c, restarted, 6), DeepEquals, want, Commentf("empty: %v", empty))
		c.Check(f.fetch(c, restarted, 7), DeepEquals, hashesOf(next), Commentf("empty: %v", empty))
		c.Check(restarted.globalErrataQueue, HasLen, 0, Commentf("empty: %v", empty))
		f.chain.Close()
	}
}
