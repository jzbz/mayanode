package ethereum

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
)

type ETHFailedOutboundSuite struct{}

var _ = Suite(&ETHFailedOutboundSuite{})

type failingVersionBridge struct {
	mayaclient.MayachainBridge
}

func (failingVersionBridge) GetMayachainVersion() (semver.Version, error) {
	return semver.Version{}, errors.New("mayanode unavailable")
}

// TestVersionLookupFailureRetriesBlock: a failed MAYAChain version lookup used to
// drop the failed-outbound gas observation of the vault for good; it now fails
// the block so the scanner retries it.
func (s *ETHFailedOutboundSuite) TestVersionLookupFailureRetriesBlock(c *C) {
	chainID := big.NewInt(1)
	signer := etypes.NewPragueSigner(chainID)
	vaultKey, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	vault := ecrypto.PubkeyToAddress(vaultKey.PublicKey)
	router := ecommon.HexToAddress("0xe65e9d372f8cacc7b6dfcd4af6507851ed31bb44")
	tx, err := etypes.SignNewTx(vaultKey, signer, &etypes.LegacyTx{
		To: &router, Gas: 100000, GasPrice: big.NewInt(25e9),
	})
	c.Assert(err, IsNil)
	receipt := &etypes.Receipt{Status: 0, GasUsed: 50000, EffectiveGasPrice: big.NewInt(25e9)}

	e := ethGasTestScanner("1.136.0", chainID)
	e.pubkeyMgr = withVaults(nil, vault.String())
	item, err := e.getTxInFromFailedTransaction(tx, receipt)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)

	e.bridge = failingVersionBridge{}
	item, err = e.getTxInFromFailedTransaction(tx, receipt)
	c.Check(item, IsNil)
	c.Assert(err, NotNil)
	c.Check(errors.Is(err, evm.ErrRetryBlock), Equals, true)
}
