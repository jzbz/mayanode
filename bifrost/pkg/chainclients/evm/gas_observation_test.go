package evm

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

type GasObservationSuite struct{}

var _ = Suite(&GasObservationSuite{})

// versionBridge answers the version (and mimir) lookups the scanner makes.
type versionBridge struct {
	mayaclient.MayachainBridge
	version semver.Version
	mimir   map[string]int64
}

func (b versionBridge) GetMayachainVersion() (semver.Version, error) { return b.version, nil }

func (b versionBridge) GetMimir(key string) (int64, error) { return b.mimir[key], nil }

func gasTestScanner(c *C, chain common.Chain, chainID *big.Int, version string) *EVMScanner {
	return &EVMScanner{
		cfg: config.BifrostBlockScannerConfiguration{
			ChainID:            chain,
			GasCacheBlocks:     3,
			GasPriceResolution: TestGasPriceResolution,
		},
		m:         GetMetricForTest(c),
		bridge:    versionBridge{version: semver.MustParse(version)},
		eipSigner: newScannerSigner(chain, chainID),
	}
}

// TestUpdateGasPriceDoesNotMutateCache: rounding the median used to round the cache
// entry it pointed to (and with receipt prices, the receipt value) in place.
func (s *GasObservationSuite) TestUpdateGasPriceDoesNotMutateCache(c *C) {
	e := gasTestScanner(c, common.AVAXChain, big.NewInt(43114), "1.136.0")
	unrounded := func() []*big.Int {
		return []*big.Int{big.NewInt(1*TestGasPriceResolution*weiPerNanoAvax + 7)}
	}
	inputs := [][]*big.Int{unrounded(), unrounded(), unrounded()}
	for _, in := range inputs {
		e.updateGasPrice(in)
	}
	want := big.NewInt(1*TestGasPriceResolution*weiPerNanoAvax + 7)
	c.Assert(e.gasCache, HasLen, 3)
	for _, entry := range e.gasCache {
		c.Check(entry.Cmp(want), Equals, 0, Commentf("cache entry mutated to %s", entry))
	}
	for _, in := range inputs {
		c.Check(in[0].Cmp(want), Equals, 0, Commentf("caller value mutated to %s", in[0]))
	}
	// the reported price is still rounded up to the resolution
	c.Check(e.GetGasPrice().Cmp(big.NewInt(2*TestGasPriceResolution*weiPerNanoAvax)), Equals, 0)

	// nil prices are ignored instead of panicking in the sort
	e.updateGasPrice([]*big.Int{nil, big.NewInt(1), nil})
	c.Assert(e.gasCache, HasLen, 3)
}

func (s *GasObservationSuite) TestGasOracleInputIsVersionGated(c *C) {
	to := ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da")
	block := etypes.NewBlockWithHeader(&etypes.Header{Number: big.NewInt(1)}).WithBody(etypes.Body{
		Transactions: []*etypes.Transaction{
			etypes.NewTransaction(0, to, big.NewInt(0), 21000, big.NewInt(0), nil),     // zero-price system tx
			etypes.NewTransaction(1, to, big.NewInt(0), 21000, big.NewInt(100e9), nil), // legacy price
		},
	})
	receiptPrices := []*big.Int{big.NewInt(0), nil, big.NewInt(26e9)}

	// before 1.136: tx.GasPrice() of every tx, as older bifrosts sample it
	old := gasTestScanner(c, common.AVAXChain, big.NewInt(43114), "1.135.0").gasOracleInput(block, receiptPrices)
	c.Assert(old, HasLen, 2)
	c.Check(old[0].Sign(), Equals, 0)
	c.Check(old[1].String(), Equals, "100000000000")

	// from 1.136: receipt effective prices, nil and zero excluded
	cur := gasTestScanner(c, common.AVAXChain, big.NewInt(43114), "1.136.0").gasOracleInput(block, receiptPrices)
	c.Assert(cur, HasLen, 1)
	c.Check(cur[0].String(), Equals, "26000000000")
}

func (s *GasObservationSuite) TestObservedGasFromReceipt(c *C) {
	chainID := big.NewInt(43114)
	key, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	to := ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da")
	signer := newScannerSigner(common.AVAXChain, chainID)
	tx, err := etypes.SignNewTx(key, signer, &etypes.DynamicFeeTx{
		ChainID: chainID, Nonce: 1, GasTipCap: big.NewInt(1e9), GasFeeCap: big.NewInt(100e9), Gas: 50000,
		To: &to, Value: big.NewInt(1e18),
	})
	c.Assert(err, IsNil)
	receipt := &etypes.Receipt{Status: 1, GasUsed: 21000, EffectiveGasPrice: big.NewInt(26e9)}

	// 1.135: fee cap (overstated) as before
	item, err := gasTestScanner(c, common.AVAXChain, chainID, "1.135.0").getTxInFromTransaction(tx, receipt)
	c.Assert(err, IsNil)
	c.Check(item.Gas[0].Amount.Uint64(), Equals, uint64(210000))

	// 1.136: what the sender actually paid
	item, err = gasTestScanner(c, common.AVAXChain, chainID, "1.136.0").getTxInFromTransaction(tx, receipt)
	c.Assert(err, IsNil)
	c.Check(item.Gas[0].Amount.Uint64(), Equals, uint64(54600))
	c.Check(item.Gas[0].Asset.Equals(common.AVAXAsset), Equals, true)

	// a zero-price inbound keeps a non-empty gas coin
	zero, err := etypes.SignTx(etypes.NewTransaction(2, to, big.NewInt(1e18), 21000, big.NewInt(0), nil), signer, key)
	c.Assert(err, IsNil)
	item, err = gasTestScanner(c, common.AVAXChain, chainID, "1.136.0").getTxInFromTransaction(zero, &etypes.Receipt{
		Status: 1, GasUsed: 21000, EffectiveGasPrice: big.NewInt(0),
	})
	c.Assert(err, IsNil)
	c.Check(item.Gas[0].Amount.Uint64(), Equals, uint64(1))
	c.Check(item.Gas.ToCoins().IsEmpty(), Equals, false)
}

// TestRetriedBlockSampledOnce: the block's gas price is sampled once the block was
// processed, so a retried block (here a missing receipt) is not sampled twice.
func (s *GasObservationSuite) TestRetriedBlockSampledOnce(c *C) {
	f := newReorgFixture(c)
	defer f.chain.Close()
	f.chain.SetBlock(6, 0, f.deposit(c))
	f.chain.FailReceipts(6, 1)
	block, err := f.scanner.ethRpc.GetBlock(6)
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
