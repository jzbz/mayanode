package evm

import (
	"crypto/ecdsa"
	"math/big"
	"strings"
	"time"

	"github.com/blang/semver"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	ecrypto "github.com/ethereum/go-ethereum/crypto"
	ethclient "github.com/ethereum/go-ethereum/ethclient"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm/evmtest"
	"gitlab.com/mayachain/mayanode/config"
)

type ReorgRecoverySuite struct{}

var _ = Suite(&ReorgRecoverySuite{})

// reorgFixture is a scanner that scanned blocks 1-5 of a chain whose block 5 held
// a deposit to the vault.
type reorgFixture struct {
	cfg      config.BifrostBlockScannerConfiguration
	chainID  *big.Int
	chain    *evmtest.Chain
	storage  *blockscanner.BlockScannerStorage
	scanner  *EVMScanner
	signer   etypes.Signer
	vault    ecommon.Address
	vaultKey *ecdsa.PrivateKey
	user     *ecdsa.PrivateKey
	nonce    uint64
	replaced string // the deposit of the replaced block 5
}

func newReorgFixture(c *C) *reorgFixture {
	chain := evmtest.NewChain()
	cfg := getConfigForTest(chain.Server.URL)
	cfg.MaxReorgRescanBlocks = 10
	return newReorgFixtureOn(c, chain, cfg, big.NewInt(43114))
}

// newReorgFixtureOn builds the fixture for the scanner config cfg (its RPC host
// the mock node) and the EIP-155 chain id.
func newReorgFixtureOn(c *C, chain *evmtest.Chain, cfg config.BifrostBlockScannerConfiguration, chainID *big.Int) *reorgFixture {
	f := &reorgFixture{cfg: cfg, chainID: chainID, chain: chain}
	vaultKey, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	f.vault = ecrypto.PubkeyToAddress(vaultKey.PublicKey)
	f.vaultKey = vaultKey
	f.user, err = ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	f.signer = newScannerSigner(cfg.ChainID, chainID)
	f.storage, err = blockscanner.NewBlockScannerStorage("", config.LevelDBOptions{})
	c.Assert(err, IsNil)
	f.scanner = f.newScanner(c)

	for height := int64(1); height <= 4; height++ {
		f.chain.SetBlock(height, 0)
	}
	deposit := f.deposit(c)
	f.replaced = deposit.Hash().Hex()
	f.chain.SetBlock(5, 0, deposit)
	for height := int64(1); height <= 5; height++ {
		_, err = f.scanner.FetchTxs(height, height+1000)
		c.Assert(err, IsNil)
	}
	return f
}

// newScanner returns a scanner on the fixture's storage, as after a restart.
func (f *reorgFixture) newScanner(c *C) *EVMScanner {
	ethClient, err := ethclient.Dial(f.chain.Server.URL)
	c.Assert(err, IsNil)
	rpc, err := evm.NewEthRPC(ethClient, time.Second, f.cfg.ChainID.String())
	c.Assert(err, IsNil)
	scanner, err := NewEVMScanner(f.cfg, f.storage, f.chainID, ethClient, rpc,
		versionBridge{version: semver.MustParse("1.136.0"), mimir: map[string]int64{}},
		GetMetricForTest(c), withVaults(nil, f.vault.String()), nil)
	c.Assert(err, IsNil)
	scanner.globalErrataQueue = make(chan stypes.ErrataBlock, 100)
	return scanner
}

// deposit returns a new transfer from the user to the vault.
func (f *reorgFixture) deposit(c *C) *etypes.Transaction {
	tx, err := etypes.SignNewTx(f.user, f.signer, &etypes.LegacyTx{
		Nonce: f.nonce, To: &f.vault, Value: big.NewInt(1e18), Gas: 21000, GasPrice: big.NewInt(25e9),
	})
	c.Assert(err, IsNil)
	f.nonce++
	return tx
}

// fetch scans height until it succeeds (the block scanner retries a failed block)
// and returns the hashes it observed.
func (f *reorgFixture) fetch(c *C, scanner *EVMScanner, height int64) []string {
	for attempt := 0; attempt < 10; attempt++ {
		txIn, err := scanner.FetchTxs(height, height+1000)
		if err == nil {
			return observedHashes(txIn)
		}
	}
	c.Fatalf("block %d failed every attempt", height)
	return nil
}

func observedHashes(txIn stypes.TxIn) []string {
	hashes := []string{}
	for _, item := range txIn.TxArray {
		hashes = append(hashes, strings.ToLower(item.Tx))
	}
	return hashes
}

func hashesOf(txs ...*etypes.Transaction) []string {
	hashes := []string{}
	for _, tx := range txs {
		hashes = append(hashes, strings.TrimPrefix(strings.ToLower(tx.Hash().Hex()), "0x"))
	}
	return hashes
}

// TestEmptyBlockAfterReorg: an empty block returned before the reorg check, and
// saving its meta then hid the replaced parent from every later check. The deposit
// of the new block 5 was never observed and block 5's meta kept the old hash.
func (s *ReorgRecoverySuite) TestEmptyBlockAfterReorg(c *C) {
	f := newReorgFixture(c)
	defer f.chain.Close()
	recovered := f.deposit(c)
	block5 := f.chain.SetBlock(5, 1, recovered)
	f.chain.SetBlock(6, 0)
	next := f.deposit(c)
	f.chain.SetBlock(7, 0, next)

	observed := f.fetch(c, f.scanner, 6)
	observed = append(observed, f.fetch(c, f.scanner, 7)...)
	c.Check(observed, DeepEquals, hashesOf(recovered, next))
	meta, err := f.scanner.blockMetaAccessor.GetBlockMeta(5)
	c.Assert(err, IsNil)
	c.Check(meta.BlockHash, Equals, block5.Hash().Hex())
	c.Check(f.scanner.globalErrataQueue, HasLen, 1) // the replaced deposit
}

// TestRescanFailureKeepsRecovery: the new block hashes were saved before the
// replaced blocks were rescanned, so a rescan that failed every inline attempt
// dropped the recovered deposits and the next attempt saw no reorg. The block now
// fails and its retry rescans the replaced block again.
func (s *ReorgRecoverySuite) TestRescanFailureKeepsRecovery(c *C) {
	f := newReorgFixture(c)
	defer f.chain.Close()
	recovered := f.deposit(c)
	f.chain.SetBlock(5, 1, recovered)
	current := f.deposit(c)
	f.chain.SetBlock(6, 0, current)
	f.chain.FailReceipts(5, 3)

	c.Check(f.fetch(c, f.scanner, 6), DeepEquals, hashesOf(recovered, current))
}

// TestCurrentBlockFailureKeepsRecovery: a rescan that succeeded was discarded with
// the txIn when the current block then failed, and the retry saw no reorg.
func (s *ReorgRecoverySuite) TestCurrentBlockFailureKeepsRecovery(c *C) {
	f := newReorgFixture(c)
	defer f.chain.Close()
	recovered := f.deposit(c)
	f.chain.SetBlock(5, 1, recovered)
	current := f.deposit(c)
	f.chain.SetBlock(6, 0, current)
	f.chain.FailReceipts(6, 1)

	c.Check(f.fetch(c, f.scanner, 6), DeepEquals, hashesOf(recovered, current))
}

// TestSecondRescanFailureKeepsBoth: with two replaced blocks, the second failing
// used to deliver only the first; both are delivered now.
func (s *ReorgRecoverySuite) TestSecondRescanFailureKeepsBoth(c *C) {
	f := newReorgFixture(c)
	defer f.chain.Close()
	first, second := f.deposit(c), f.deposit(c)
	f.chain.SetBlock(4, 1, first)
	f.chain.SetBlock(5, 1, second)
	f.chain.SetBlock(6, 0)
	f.chain.FailReceipts(5, 3)

	c.Check(f.fetch(c, f.scanner, 6), DeepEquals, hashesOf(first, second))
}

// TestRestartKeepsRecovery: the pending rescans are stored with the block metas, so
// a scanner restarted after the block failed still delivers them.
func (s *ReorgRecoverySuite) TestRestartKeepsRecovery(c *C) {
	f := newReorgFixture(c)
	defer f.chain.Close()
	recovered := f.deposit(c)
	f.chain.SetBlock(5, 1, recovered)
	current := f.deposit(c)
	f.chain.SetBlock(6, 0, current)
	f.chain.FailReceipts(6, 1)
	_, err := f.scanner.FetchTxs(6, 1006)
	c.Assert(err, NotNil)

	c.Check(f.fetch(c, f.newScanner(c), 6), DeepEquals, hashesOf(recovered, current))
}

// TestRefetchRedelivers: the block scanner queues a txIn before it asks for the
// next block, so a block fetched again (a crash before the queue or the scan
// position) delivers the rescans again; the next block does not.
func (s *ReorgRecoverySuite) TestRefetchRedelivers(c *C) {
	f := newReorgFixture(c)
	defer f.chain.Close()
	recovered := f.deposit(c)
	f.chain.SetBlock(5, 1, recovered)
	f.chain.SetBlock(6, 0)
	next := f.deposit(c)
	f.chain.SetBlock(7, 0, next)

	c.Check(f.fetch(c, f.scanner, 6), DeepEquals, hashesOf(recovered))
	c.Check(f.fetch(c, f.scanner, 6), DeepEquals, hashesOf(recovered))
	c.Check(f.fetch(c, f.scanner, 7), DeepEquals, hashesOf(next))
}
