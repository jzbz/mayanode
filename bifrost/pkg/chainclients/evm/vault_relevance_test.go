package evm

import (
	"crypto/ecdsa"
	"encoding/json"
	"math/big"
	"strings"

	"github.com/blang/semver"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	ecrypto "github.com/ethereum/go-ethereum/crypto"
	. "gopkg.in/check.v1"

	evmtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm/types"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/constants"
)

type VaultRelevanceSuite struct{}

var _ = Suite(&VaultRelevanceSuite{})

// extraVaults adds fixed vault addresses to a pubkey validator (which may be nil).
type extraVaults struct {
	pubkeymanager.PubKeyValidator
	vaults map[string]bool
}

func withVaults(pkv pubkeymanager.PubKeyValidator, addrs ...string) extraVaults {
	v := extraVaults{PubKeyValidator: pkv, vaults: map[string]bool{}}
	for _, addr := range addrs {
		v.vaults[strings.ToLower(addr)] = true
	}
	return v
}

func (v extraVaults) IsValidPoolAddress(addr string, chain common.Chain) (bool, common.ChainPoolInfo) {
	if v.vaults[strings.ToLower(addr)] {
		return true, common.ChainPoolInfo{Chain: chain, PubKey: common.PubKey("vault"), PoolAddress: common.Address(addr)}
	}
	if v.PubKeyValidator == nil {
		return false, common.EmptyChainPoolInfo
	}
	return v.PubKeyValidator.IsValidPoolAddress(addr, chain)
}

func (v extraVaults) GetContracts(chain common.Chain) []common.Address {
	if v.PubKeyValidator == nil {
		return nil
	}
	return v.PubKeyValidator.GetContracts(chain)
}

// relevanceBlock returns a block holding nonVault native transfers between
// unrelated accounts, one transfer into the vault and one out of it.
func relevanceBlock(c *C, chainID *big.Int, signer etypes.Signer, vaultKey *ecdsa.PrivateKey, nonVault int) *etypes.Block {
	vault := ecrypto.PubkeyToAddress(vaultKey.PublicKey)
	user := ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da")
	sign := func(key *ecdsa.PrivateKey, to ecommon.Address, nonce uint64) *etypes.Transaction {
		tx, err := etypes.SignNewTx(key, signer, &etypes.LegacyTx{
			Nonce: nonce, To: &to, Value: big.NewInt(1e18), Gas: 21000, GasPrice: big.NewInt(25e9),
		})
		c.Assert(err, IsNil)
		return tx
	}
	var txs []*etypes.Transaction
	for i := 0; i < nonVault; i++ {
		key, err := ecrypto.GenerateKey()
		c.Assert(err, IsNil)
		other, err := ecrypto.GenerateKey()
		c.Assert(err, IsNil)
		txs = append(txs, sign(key, ecrypto.PubkeyToAddress(other.PublicKey), 0))
	}
	userKey, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	txs = append(txs,
		sign(userKey, vault, 0), // inbound
		sign(vaultKey, user, 0), // outbound
	)
	// an unsigned tx: its sender cannot be recovered
	txs = append(txs, etypes.NewTransaction(9, user, big.NewInt(1e18), 21000, big.NewInt(25e9), nil))
	return etypes.NewBlockWithHeader(&etypes.Header{Number: big.NewInt(10)}).WithBody(etypes.Body{Transactions: txs})
}

// receiptAnswer answers an eth_getTransactionReceipt batch with a successful
// receipt for every requested tx of block.
func receiptAnswer(c *C, block *etypes.Block, raw []byte) string {
	var reqs []struct {
		ID     json.RawMessage `json:"id"`
		Params []string        `json:"params"`
	}
	c.Assert(json.Unmarshal(raw, &reqs), IsNil)
	resp := make([]map[string]interface{}, 0, len(reqs))
	for _, req := range reqs {
		receipt := &etypes.Receipt{
			Status:            1,
			GasUsed:           21000,
			EffectiveGasPrice: big.NewInt(25e9),
			TxHash:            ecommon.HexToHash(req.Params[0]),
			BlockNumber:       block.Number(),
			BlockHash:         block.Hash(),
			Logs:              []*etypes.Log{},
		}
		resp = append(resp, map[string]interface{}{"jsonrpc": "2.0", "id": req.ID, "result": receipt})
	}
	buf, err := json.Marshal(resp)
	c.Assert(err, IsNil)
	return string(buf)
}

// TestOnlyVaultTxsAreObserved: every non-router tx in a block used to become a
// TxInItem, so all of them were stored in block meta and re-checked over RPC on
// each reorg (THORNode 0fced2f7b4). Only txs to or from a vault are kept now, with
// the contract whitelist on and off.
func (s *VaultRelevanceSuite) TestOnlyVaultTxsAreObserved(c *C) {
	chainID := big.NewInt(43114)
	signer := newScannerSigner(common.AVAXChain, chainID)
	vaultKey, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	vault := strings.ToLower(ecrypto.PubkeyToAddress(vaultKey.PublicKey).String())
	block := relevanceBlock(c, chainID, signer, vaultKey, 20)

	for _, disableWhitelist := range []int64{0, 1} {
		e := receiptScanner(c, common.AVAXChain, func(method string, raw []byte) string {
			c.Assert(method, Equals, "eth_getTransactionReceipt")
			return receiptAnswer(c, block, raw)
		})
		e.cfg.TransactionBatchSize = 100
		e.eipSigner = signer
		e.pubkeyMgr = withVaults(nil, vault)
		e.bridge = versionBridge{
			version: semver.MustParse("1.136.0"),
			mimir:   map[string]int64{constants.EVMDisableContractWhitelist.String(): disableWhitelist},
		}

		txIn, _, scanErr := e.getTxIn(block)
		c.Assert(scanErr, IsNil)
		c.Assert(txIn.TxArray, HasLen, 2, Commentf("disableWhitelist=%d", disableWhitelist))
		c.Check(txIn.TxArray[0].To, Equals, vault)
		c.Check(txIn.TxArray[1].Sender, Equals, vault)

		meta := evmtypes.NewBlockMeta(block.Header(), txIn)
		c.Check(meta.Transactions, HasLen, 2)
	}

	// a block of unrelated transfers yields nothing to store
	block = relevanceBlock(c, chainID, signer, vaultKey, 20)
	e := receiptScanner(c, common.AVAXChain, func(_ string, raw []byte) string {
		return receiptAnswer(c, block, raw)
	})
	e.cfg.TransactionBatchSize = 100
	e.eipSigner = signer
	e.pubkeyMgr = withVaults(nil)
	txIn, _, err := e.getTxIn(block)
	c.Assert(err, IsNil)
	c.Check(txIn.TxArray, HasLen, 0)
	c.Check(evmtypes.NewBlockMeta(block.Header(), txIn).Transactions, HasLen, 0)
}

// TestUnrecoverableSenderIgnored: a tx whose sender cannot be recovered is ignored
// instead of failing the conversion.
func (s *VaultRelevanceSuite) TestUnrecoverableSenderIgnored(c *C) {
	e := gasTestScanner(c, common.AVAXChain, big.NewInt(43114), "1.136.0")
	e.pubkeyMgr = withVaults(nil)
	to := ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da")
	tx := etypes.NewTransaction(0, to, big.NewInt(1e18), 21000, big.NewInt(25e9), nil)
	for _, disableWhitelist := range []int64{0, 1} {
		item, err := e.receiptToTxInItem(tx, &etypes.Receipt{Status: 1, GasUsed: 21000}, disableWhitelist)
		c.Check(err, IsNil)
		c.Check(item, IsNil)
	}
}
