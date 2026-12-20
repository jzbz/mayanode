package ethereum

import (
	"math/big"

	"github.com/blang/semver"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	ecrypto "github.com/ethereum/go-ethereum/crypto"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
)

type ETHGasObservationSuite struct{}

var _ = Suite(&ETHGasObservationSuite{})

type ethVersionBridge struct {
	mayaclient.MayachainBridge
	version semver.Version
}

func (b ethVersionBridge) GetMayachainVersion() (semver.Version, error) { return b.version, nil }

func ethGasTestScanner(version string, chainID *big.Int) *ETHScanner {
	return &ETHScanner{
		cfg:       config.BifrostBlockScannerConfiguration{ChainID: common.ETHChain},
		bridge:    ethVersionBridge{version: semver.MustParse(version)},
		eipSigner: etypes.NewPragueSigner(chainID),
	}
}

func (s *ETHGasObservationSuite) TestObservedGasFromReceipt(c *C) {
	chainID := big.NewInt(1)
	key, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	to := ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da")
	signer := etypes.NewPragueSigner(chainID)
	tx, err := etypes.SignNewTx(key, signer, &etypes.DynamicFeeTx{
		ChainID: chainID, Nonce: 1, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(100e9), Gas: 50000,
		To: &to, Value: big.NewInt(1e18),
	})
	c.Assert(err, IsNil)
	receipt := &etypes.Receipt{Status: 1, GasUsed: 21000, EffectiveGasPrice: big.NewInt(26e9)}

	// 1.135: the fee cap, as before
	item, err := ethGasTestScanner("1.135.0", chainID).getTxInFromTransaction(tx, receipt)
	c.Assert(err, IsNil)
	c.Check(item.Gas[0].Amount.Uint64(), Equals, uint64(210000))

	// 1.136: the price actually paid
	item, err = ethGasTestScanner("1.136.0", chainID).getTxInFromTransaction(tx, receipt)
	c.Assert(err, IsNil)
	c.Check(item.Gas[0].Amount.Uint64(), Equals, uint64(54600))

	// zero-price inbound keeps a non-empty gas coin
	zero, err := etypes.SignTx(etypes.NewTransaction(2, to, big.NewInt(1e18), 21000, big.NewInt(0), nil), signer, key)
	c.Assert(err, IsNil)
	item, err = ethGasTestScanner("1.136.0", chainID).getTxInFromTransaction(zero, &etypes.Receipt{
		Status: 1, GasUsed: 21000, EffectiveGasPrice: big.NewInt(0),
	})
	c.Assert(err, IsNil)
	c.Check(item.Gas[0].Amount.Uint64(), Equals, uint64(1))
}

// TestRetriedBlockSampledOnce: processBlock sampled the block's gas price before the
// block could fail, so every retry of a block (a missing receipt, a failed rescan)
// added the same sample to the gas cache again (MR !885 review). It is sampled once
// the block was processed now.
func (s *ETHGasObservationSuite) TestRetriedBlockSampledOnce(c *C) {
	f := newReorgFixture(c)
	defer f.chain.Close()
	f.chain.SetBlock(6, 0, f.deposit(c))
	f.chain.FailReceipts(6, 1)
	block, err := f.scanner.getRPCBlock(6)
	c.Assert(err, IsNil)
	f.scanner.gasCache = nil

	_, err = f.scanner.processBlock(block)
	c.Assert(err, NotNil)
	c.Check(f.scanner.gasCache, HasLen, 0)

	txIn, err := f.scanner.processBlock(block)
	c.Assert(err, IsNil)
	c.Check(txIn.TxArray, HasLen, 1)
	c.Check(f.scanner.gasCache, HasLen, 1)
}
