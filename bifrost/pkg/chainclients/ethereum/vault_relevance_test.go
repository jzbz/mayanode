package ethereum

import (
	"crypto/ecdsa"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/blang/semver"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	ecrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
)

type ETHVaultRelevanceSuite struct{}

var _ = Suite(&ETHVaultRelevanceSuite{})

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

type ethMimirBridge struct {
	mayaclient.MayachainBridge
	mimir map[string]int64
}

func (b ethMimirBridge) GetMayachainVersion() (semver.Version, error) {
	return semver.MustParse("1.136.0"), nil
}

func (b ethMimirBridge) GetMimir(key string) (int64, error) { return b.mimir[key], nil }

// TestOnlyVaultTxsAreObserved: every non-router tx used to become a TxInItem (and a
// block meta entry re-checked on each reorg); only txs to or from a vault are kept
// now (THORNode 0fced2f7b4), with the contract whitelist on and off.
func (s *ETHVaultRelevanceSuite) TestOnlyVaultTxsAreObserved(c *C) {
	chainID := big.NewInt(1)
	signer := etypes.NewPragueSigner(chainID)
	vaultKey, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	vault := ecrypto.PubkeyToAddress(vaultKey.PublicKey)
	user := ecommon.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da")
	sign := func(key *ecdsa.PrivateKey, to ecommon.Address) *etypes.Transaction {
		tx, signErr := etypes.SignNewTx(key, signer, &etypes.LegacyTx{
			To: &to, Value: big.NewInt(1e18), Gas: 21000, GasPrice: big.NewInt(25e9),
		})
		c.Assert(signErr, IsNil)
		return tx
	}
	var unrelated []*etypes.Transaction
	for i := 0; i < 5; i++ {
		key, keyErr := ecrypto.GenerateKey()
		c.Assert(keyErr, IsNil)
		unrelated = append(unrelated, sign(key, user))
	}
	// an unsigned tx: its sender cannot be recovered
	unrelated = append(unrelated, etypes.NewTransaction(9, user, big.NewInt(1e18), 21000, big.NewInt(25e9), nil))
	userKey, err := ecrypto.GenerateKey()
	c.Assert(err, IsNil)
	inbound := sign(userKey, vault)
	outbound := sign(vaultKey, user)
	block := etypes.NewBlockWithHeader(&etypes.Header{Number: big.NewInt(10)}).WithBody(etypes.Body{
		Transactions: append(append([]*etypes.Transaction{}, unrelated...), inbound, outbound),
	})

	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		body, readErr := io.ReadAll(req.Body)
		c.Assert(readErr, IsNil)
		var r struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params []string        `json:"params"`
		}
		c.Assert(json.Unmarshal(body, &r), IsNil)
		c.Assert(r.Method, Equals, "eth_getTransactionReceipt")
		receipt := &etypes.Receipt{
			Status: 1, GasUsed: 21000, EffectiveGasPrice: big.NewInt(25e9), Logs: []*etypes.Log{},
			TxHash: ecommon.HexToHash(r.Params[0]), BlockNumber: block.Number(), BlockHash: block.Hash(),
		}
		buf, marshalErr := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": r.ID, "result": receipt})
		c.Assert(marshalErr, IsNil)
		_, writeErr := rw.Write(buf)
		c.Assert(writeErr, IsNil)
	}))
	defer server.Close()
	client, err := ethclient.Dial(server.URL)
	c.Assert(err, IsNil)

	for _, disableWhitelist := range []int64{0, 1} {
		e := &ETHScanner{
			cfg:       config.BifrostBlockScannerConfiguration{ChainID: common.ETHChain, HTTPRequestTimeout: time.Second},
			client:    client,
			eipSigner: signer,
			pubkeyMgr: withVaults(nil, vault.String()),
			bridge:    ethMimirBridge{mimir: map[string]int64{constants.EVMDisableContractWhitelist.String(): disableWhitelist}},
		}
		comment := Commentf("disableWhitelist=%d", disableWhitelist)
		for _, tx := range unrelated {
			item, convErr := e.fromTxToTxIn(block, tx)
			c.Check(convErr, IsNil, comment)
			c.Check(item, IsNil, comment)
		}
		item, err := e.fromTxToTxIn(block, inbound)
		c.Assert(err, IsNil, comment)
		c.Assert(item, NotNil, comment)
		c.Check(item.To, Equals, strings.ToLower(vault.String()))
		item, err = e.fromTxToTxIn(block, outbound)
		c.Assert(err, IsNil, comment)
		c.Assert(item, NotNil, comment)
		c.Check(item.Sender, Equals, strings.ToLower(vault.String()))
	}
}
