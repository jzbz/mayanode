package evm

import (
	"math/big"

	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	ecrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

type ScannerSignerSuite struct{}

var _ = Suite(&ScannerSignerSuite{})

// setCodeTx builds a signed EIP-7702 (type 4) transaction for chainID.
func setCodeTx(c *C, chainID *big.Int) (*etypes.Transaction, ecommon.Address) {
	key, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	delegate, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	auth, err := etypes.SignSetCode(delegate, etypes.SetCodeAuthorization{
		ChainID: *uint256.MustFromBig(chainID),
		Address: ecommon.HexToAddress("0x17aB05351fC94a1a67Bf3f56DdbB941aE6c63E25"),
		Nonce:   0,
	})
	c.Assert(err, IsNil)
	tx, err := etypes.SignNewTx(key, etypes.NewPragueSigner(chainID), &etypes.SetCodeTx{
		ChainID:   uint256.MustFromBig(chainID),
		Nonce:     1,
		GasTipCap: uint256.NewInt(1),
		GasFeeCap: uint256.NewInt(10_000_000_000),
		Gas:       100_000,
		To:        ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da"),
		Value:     uint256.NewInt(1_000_000_000_000_000),
		AuthList:  []etypes.SetCodeAuthorization{auth},
	})
	c.Assert(err, IsNil)
	c.Assert(tx.Type(), Equals, uint8(etypes.SetCodeTxType))
	return tx, ecrypto.PubkeyToAddress(key.PublicKey)
}

func (s *ScannerSignerSuite) TestSetCodeSenderRecovered(c *C) {
	for _, tc := range []struct {
		chain   common.Chain
		chainID int64
	}{
		{common.AVAXChain, 43114},
		{common.ARBChain, 42161},
		{common.Chain("BSC"), 56},
	} {
		chainID := big.NewInt(tc.chainID)
		tx, from := setCodeTx(c, chainID)

		// the London signer the scanner used before cannot recover a type-4 sender,
		// which made receiptToTxInItem drop the deposit
		_, err := etypes.NewArbitrumSigner(etypes.NewLondonSigner(chainID)).Sender(tx)
		c.Assert(err, NotNil, Commentf("%s", tc.chain))

		sender, err := newScannerSigner(tc.chain, chainID).Sender(tx)
		c.Assert(err, IsNil, Commentf("%s", tc.chain))
		c.Check(sender, Equals, from, Commentf("%s", tc.chain))

		// a type-4 tx signed for another chain is still rejected
		_, err = newScannerSigner(tc.chain, big.NewInt(tc.chainID+1)).Sender(tx)
		c.Check(err, NotNil, Commentf("%s", tc.chain))
	}
}

func (s *ScannerSignerSuite) TestLegacyAndDynamicStillRecovered(c *C) {
	chainID := big.NewInt(42161)
	key, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	from := ecrypto.PubkeyToAddress(key.PublicKey)
	to := ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da")
	signer := newScannerSigner(common.ARBChain, chainID)

	legacy, err := etypes.SignTx(etypes.NewTransaction(0, to, big.NewInt(1), 21000, big.NewInt(1), nil), signer, key)
	c.Assert(err, IsNil)
	sender, err := signer.Sender(legacy)
	c.Assert(err, IsNil)
	c.Check(sender, Equals, from)

	dynamic, err := etypes.SignNewTx(key, signer, &etypes.DynamicFeeTx{
		ChainID: chainID, Nonce: 1, GasTipCap: big.NewInt(1), GasFeeCap: big.NewInt(2), Gas: 21000, To: &to, Value: big.NewInt(1),
	})
	c.Assert(err, IsNil)
	sender, err = signer.Sender(dynamic)
	c.Assert(err, IsNil)
	c.Check(sender, Equals, from)
}
