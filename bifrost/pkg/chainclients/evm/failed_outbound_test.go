package evm

import (
	"errors"
	"math/big"

	"github.com/blang/semver"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	ecrypto "github.com/ethereum/go-ethereum/crypto"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/common"
)

type FailedOutboundSuite struct{}

var _ = Suite(&FailedOutboundSuite{})

type failingVersionBridge struct {
	mayaclient.MayachainBridge
}

func (failingVersionBridge) GetMayachainVersion() (semver.Version, error) {
	return semver.Version{}, errors.New("mayanode unavailable")
}

// TestVersionLookupFailureRetriesBlock: a failed MAYAChain version lookup used to
// drop the failed-outbound gas observation of the vault for good; it now fails
// the block so the scanner retries it.
func (s *FailedOutboundSuite) TestVersionLookupFailureRetriesBlock(c *C) {
	chainID := big.NewInt(43114)
	signer := newScannerSigner(common.AVAXChain, chainID)
	vaultKey, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	vault := ecrypto.PubkeyToAddress(vaultKey.PublicKey)
	router := ecommon.HexToAddress("0xe65e9d372f8cacc7b6dfcd4af6507851ed31bb44")
	tx, err := etypes.SignNewTx(vaultKey, signer, &etypes.LegacyTx{
		To: &router, Gas: 100000, GasPrice: big.NewInt(25e9),
	})
	c.Assert(err, IsNil)
	receipt := &etypes.Receipt{Status: 0, GasUsed: 50000, EffectiveGasPrice: big.NewInt(25e9)}

	e := gasTestScanner(c, common.AVAXChain, chainID, "1.136.0")
	e.pubkeyMgr = withVaults(nil, vault.String())
	item, err := e.receiptToTxInItem(tx, receipt, 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Coins[0].Amount.Uint64(), Equals, uint64(1))

	e.bridge = failingVersionBridge{}
	item, err = e.receiptToTxInItem(tx, receipt, 0)
	c.Check(item, IsNil)
	c.Assert(err, NotNil)
	c.Check(errors.Is(err, evm.ErrRetryBlock), Equals, true)
}
