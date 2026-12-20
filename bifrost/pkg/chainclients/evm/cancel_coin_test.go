package evm

import (
	"math/big"
	"strings"
	"time"

	"github.com/blang/semver"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	ecrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
)

type CancelCoinSuite struct{}

var _ = Suite(&CancelCoinSuite{})

// TestCancelObservationCoin: before 1.136.0 every EVM chain observed a cancel as
// ETH.ETH; from 1.136.0 it is the scanner chain's gas asset with that chain's dust
// threshold (THORNode parity), plus one so the amount is never zero.
func (s *CancelCoinSuite) TestCancelObservationCoin(c *C) {
	for _, chain := range []common.Chain{common.BSCChain, common.ARBChain, common.AVAXChain} {
		old := cancelObservationCoin(chain, semver.MustParse("1.135.0"))
		c.Check(old.Asset.Equals(common.ETHAsset), Equals, true, Commentf("%s", chain))
		c.Check(old.Amount.Equal(common.ETHChain.DustThreshold().Add(cosmos.OneUint())), Equals, true, Commentf("%s", chain))

		cur := cancelObservationCoin(chain, cancelCoinVersion)
		c.Check(cur.Asset.Equals(chain.GetGasAsset()), Equals, true, Commentf("%s", chain))
		c.Check(cur.Amount.Equal(chain.DustThreshold().Add(cosmos.OneUint())), Equals, true, Commentf("%s", chain))
		c.Check(cur.Amount.IsZero(), Equals, false, Commentf("%s", chain))
	}
	c.Check(cancelObservationCoin(common.BSCChain, cancelCoinVersion).Amount.Uint64(), Equals, uint64(10_001))
}

// TestBSCCancelObservedInBNB: a stuck BSC outbound cancelled by unstuck.go (a
// zero-value self-send from the vault) is observed as a BSC.BNB transaction from
// 1.136.0, so it no longer sets ETH's last observed height or spends the vault's ETH.
func (s *CancelCoinSuite) TestBSCCancelObservedInBNB(c *C) {
	chainID := big.NewInt(56)
	vaultKey, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	vault := ecrypto.PubkeyToAddress(vaultKey.PublicKey)
	signer := newScannerSigner(common.BSCChain, chainID)
	cancel, err := etypes.SignNewTx(vaultKey, signer, &etypes.LegacyTx{
		Nonce: 7, To: &vault, Value: big.NewInt(0), Gas: 21000, GasPrice: big.NewInt(3e9),
	})
	c.Assert(err, IsNil)
	receipt := &etypes.Receipt{Status: 1, GasUsed: 21000, EffectiveGasPrice: big.NewInt(3e9)}

	// before 1.136.0: the observation every older bifrost builds
	item, err := cancelTestScanner(c, chainID, vault, "1.135.0").getTxInFromTransaction(cancel, receipt)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Assert(item.Coins, HasLen, 1)
	c.Check(item.Coins[0].Asset.Equals(common.ETHAsset), Equals, true)

	// from 1.136.0: a BSC transaction paid in BNB
	item, err = cancelTestScanner(c, chainID, vault, "1.136.0").getTxInFromTransaction(cancel, receipt)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Assert(item.Coins, HasLen, 1)
	c.Check(item.Coins[0].Asset.Equals(common.BNBBEP20Asset), Equals, true)
	c.Check(item.Coins[0].Amount.Uint64(), Equals, uint64(10_001))
	c.Check(item.Gas[0].Asset.Equals(common.BNBBEP20Asset), Equals, true)
	c.Check(item.Sender, Equals, item.To)
	observed := common.NewTx(common.TxID(strings.ToUpper(item.Tx)), common.Address(item.Sender), common.Address(item.To),
		item.Coins, item.Gas, item.Memo)
	c.Check(observed.Chain.Equals(common.BSCChain), Equals, true)
}

// cancelTestScanner is a BSC scanner at version whose only vault is vault.
func cancelTestScanner(c *C, chainID *big.Int, vault ecommon.Address, version string) *EVMScanner {
	blockStorage, err := blockscanner.NewBlockScannerStorage("", config.LevelDBOptions{})
	c.Assert(err, IsNil)
	ethClient, err := ethclient.Dial("http://127.0.0.1:1")
	c.Assert(err, IsNil)
	tm, err := evm.NewTokenManager(blockStorage.GetInternalDb(), "bsc-tokenmeta-", common.BNBBEP20Asset, defaultDecimals,
		time.Second, nil, ethClient, routerContractABI, erc20ContractABI)
	c.Assert(err, IsNil)
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	cache, err := signercache.NewSignerCacheManager(db)
	c.Assert(err, IsNil)
	e := gasTestScanner(c, common.BSCChain, chainID, version)
	e.tokenManager = tm
	e.signerCacheManager = cache
	e.pubkeyMgr = vaultValidator{vault: strings.ToLower(vault.Hex())}
	return e
}
