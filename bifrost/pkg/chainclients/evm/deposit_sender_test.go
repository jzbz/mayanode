package evm

import (
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/holiman/uint256"
	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/config"
	. "gopkg.in/check.v1"
)

const (
	avaxRouter      = "0x17aB05351fC94a1a67Bf3f56DdbB941aE6c63E25"
	entryPointV07   = "0x0000000071727De22E5E9d8BAf0edAc6f37da032"
	userOpEvent     = "0x49628fd1471006c1482da88028e9ce4dbb080b815c9b0344d39e5a8e6ec1419f"
	beforeExecEvent = "0xbb47ee3e183a558b1a2ff0874b079f3fc5478b7454eacf2bfc5af2ff5878f972"
	depositEvt      = "0xef519b7eb82aaf6ac376a6df2d793843ebfd593de5f1a0601d3cc6ab49ebb395"
)

// depositSenderScanner returns an AVAX scanner on a network at the given version.
func (s *BlockScannerTestSuite) depositSenderScanner(c *C, version string) (*EVMScanner, func()) {
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		switch {
		case req.RequestURI == mayaclient.ChainVersionEndpoint:
			_, err := rw.Write([]byte(`{"current":"` + version + `"}`))
			c.Assert(err, IsNil)
		case req.RequestURI == mayaclient.PubKeysEndpoint:
			httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/vaults/pubKeys.json")
		case req.RequestURI == mayaclient.InboundAddressesEndpoint:
			httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/inbound_addresses/inbound_addresses.json")
		case req.RequestURI == mayaclient.AsgardVault:
			httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/vaults/asgard.json")
		case strings.HasPrefix(req.RequestURI, mayaclient.NodeAccountEndpoint):
			httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/nodeaccount/template.json")
		default:
			body, err := io.ReadAll(req.Body)
			c.Assert(err, IsNil)
			switch {
			case strings.Contains(string(body), `"eth_chainId"`):
				_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0xa868"}`))
			case strings.Contains(string(body), `"eth_gasPrice"`):
				_, err = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x1"}`))
			}
			c.Assert(err, IsNil)
		}
	}))
	ethClient, err := ethclient.Dial(server.URL)
	c.Assert(err, IsNil)
	rpcClient, err := evm.NewEthRPC(ethClient, time.Second, "AVAX")
	c.Assert(err, IsNil)
	storage, err := blockscanner.NewBlockScannerStorage("", config.LevelDBOptions{})
	c.Assert(err, IsNil)
	u, err := url.Parse(server.URL)
	c.Assert(err, IsNil)
	bridge, err := mayaclient.NewMayachainBridge(config.BifrostClientConfiguration{
		ChainID:      "mayachain",
		ChainHost:    u.Host,
		SignerName:   "bob",
		SignerPasswd: "password",
	}, s.m, s.keys)
	c.Assert(err, IsNil)
	pkeyMgr, err := pubkeymanager.NewPubKeyManager(bridge, s.m)
	c.Assert(err, IsNil)
	c.Assert(pkeyMgr.Start(), IsNil)
	bs, err := NewEVMScanner(getConfigForTest(server.URL), storage, big.NewInt(int64(Mainnet)), ethClient, rpcClient, bridge, s.m, pkeyMgr, nil)
	c.Assert(err, IsNil)
	return bs, func() {
		c.Assert(pkeyMgr.Stop(), IsNil)
		server.Close()
	}
}

// depositLog returns a router deposit of amount wei of AVAX.
func depositLog(c *C, bs *EVMScanner, amount int64) *etypes.Log {
	return depositMemoLog(c, bs, amount, "=:AVAX.AVAX:0x0000000000000000000000000000000000000bad")
}

// depositMemoLog returns a router deposit of amount wei of AVAX with memo.
func depositMemoLog(c *C, bs *EVMScanner, amount int64, memo string) *etypes.Log {
	evt, err := bs.vaultABI.EventByID(common.HexToHash(depositEvt))
	c.Assert(err, IsNil)
	data, err := evt.Inputs.NonIndexed().Pack(big.NewInt(amount), memo)
	c.Assert(err, IsNil)
	return &etypes.Log{
		Address: common.HexToAddress(avaxRouter),
		Topics: []common.Hash{
			common.HexToHash(depositEvt),
			common.BytesToHash(common.HexToAddress("0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da").Bytes()),
			{}, // native asset
		},
		Data: data,
	}
}

// depositReceipt returns the receipt of a router deposit of 1 AVAX whose logs are
// wrapped in before and after.
func depositReceipt(c *C, bs *EVMScanner, before, after []*etypes.Log) *etypes.Receipt {
	logs := append(append(append([]*etypes.Log{}, before...), depositLog(c, bs, 1e18)), after...)
	return &etypes.Receipt{Status: 1, Logs: logs, BlockNumber: big.NewInt(100), GasUsed: 100000}
}

func userOperationEvent(sender common.Address) *etypes.Log {
	data := make([]byte, 128)
	data[63] = 1 // success
	return &etypes.Log{
		Address: common.HexToAddress(entryPointV07),
		Topics:  []common.Hash{common.HexToHash(userOpEvent), common.HexToHash("0x01"), common.BytesToHash(sender.Bytes()), {}},
		Data:    data,
	}
}

func signedTx(c *C, keyHex string, to common.Address) *etypes.Transaction {
	key, err := crypto.HexToECDSA(keyHex)
	c.Assert(err, IsNil)
	tx, err := etypes.SignNewTx(key, etypes.NewPragueSigner(big.NewInt(int64(Mainnet))), &etypes.DynamicFeeTx{
		ChainID:   big.NewInt(int64(Mainnet)),
		Gas:       300000,
		GasTipCap: big.NewInt(0),
		GasFeeCap: big.NewInt(1e9),
		To:        &to,
		Data:      []byte{0xde, 0xad, 0xbe, 0xef},
	})
	c.Assert(err, IsNil)
	return tx
}

// sponsoredTx returns a SetCode tx from relayerKeyHex to the account of userKeyHex,
// carrying that account's delegation.
func sponsoredTx(c *C, relayerKeyHex, userKeyHex string) *etypes.Transaction {
	relayerKey, err := crypto.HexToECDSA(relayerKeyHex)
	c.Assert(err, IsNil)
	userKey, err := crypto.HexToECDSA(userKeyHex)
	c.Assert(err, IsNil)
	chainID := uint256.NewInt(uint64(Mainnet))
	auth, err := etypes.SignSetCode(userKey, etypes.SetCodeAuthorization{
		ChainID: *chainID,
		Address: common.HexToAddress("0xd2e28229f6f2c235e57de2ebc727025a1d0530fb"),
	})
	c.Assert(err, IsNil)
	tx, err := etypes.SignNewTx(relayerKey, etypes.NewPragueSigner(big.NewInt(int64(Mainnet))), &etypes.SetCodeTx{
		ChainID:   chainID,
		Gas:       300000,
		GasTipCap: uint256.NewInt(0),
		GasFeeCap: uint256.NewInt(1e9),
		To:        crypto.PubkeyToAddress(userKey.PublicKey),
		Value:     uint256.NewInt(0),
		Data:      []byte{0xde, 0xad, 0xbe, 0xef},
		AuthList:  []etypes.SetCodeAuthorization{auth},
	})
	c.Assert(err, IsNil)
	return tx
}

func (s *BlockScannerTestSuite) TestDepositSender(c *C) {
	const (
		bundlerKey = "4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318"
		userKey    = "8a1f9a8f95be41cd7ccb6168179afb4504aefe388d1e14474d32c45c72ce7b7a"
	)
	bundlerPriv, err := crypto.HexToECDSA(bundlerKey)
	c.Assert(err, IsNil)
	bundler := strings.ToLower(crypto.PubkeyToAddress(bundlerPriv.PublicKey).String())
	userPriv, err := crypto.HexToECDSA(userKey)
	c.Assert(err, IsNil)
	user := crypto.PubkeyToAddress(userPriv.PublicKey)
	smartAccount := common.HexToAddress("0xbf0401c92ec95a608d0624bcac9218a9f336e7e7")
	otherAccount := common.HexToAddress("0x000000000000000000000000000000000000a77a")

	// ERC-4337 bundle: the bundler calls the EntryPoint
	bundle := signedTx(c, bundlerKey, common.HexToAddress(entryPointV07))
	beforeExecution := []*etypes.Log{{Address: common.HexToAddress(entryPointV07), Topics: []common.Hash{common.HexToHash(beforeExecEvent)}}}
	userOp := []*etypes.Log{userOperationEvent(smartAccount)}
	// sponsored EIP-7702: a relayer calls the user's EOA with the user's delegation
	sponsored := sponsoredTx(c, bundlerKey, userKey)

	// before the gate the deposit stays credited to tx.from
	bs, done := s.depositSenderScanner(c, "1.135.2")
	item, err := bs.getTxInFromSmartContract(bundle, depositReceipt(c, bs, beforeExecution, userOp), 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Sender, Equals, bundler)
	item, err = bs.getTxInFromSmartContract(sponsored, depositReceipt(c, bs, nil, nil), 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Sender, Equals, bundler)
	// and a bundle with deposits of two UserOperations is still observed
	twoOps := depositReceipt(c, bs, beforeExecution, append(append([]*etypes.Log{}, userOp...), depositLog(c, bs, 1e10), userOperationEvent(otherAccount)))
	item, err = bs.getTxInFromSmartContract(bundle, twoOps, 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Sender, Equals, bundler)
	// another account's dust deposit sets the memo the deposit left empty
	dustMemo := "=:AVAX.AVAX:0x000000000000000000000000000000000000dead"
	emptyMemo := &etypes.Receipt{Status: 1, BlockNumber: big.NewInt(100), GasUsed: 100000, Logs: append(append([]*etypes.Log{}, beforeExecution...),
		depositMemoLog(c, bs, 1e18, ""), userOperationEvent(smartAccount), depositMemoLog(c, bs, 1e10-1, dustMemo), userOperationEvent(otherAccount))}
	item, err = bs.getTxInFromSmartContract(bundle, emptyMemo, 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Sender, Equals, bundler)
	c.Check(item.Memo, Equals, dustMemo)
	// and one with another memo makes the tx invalid
	otherMemo := &etypes.Receipt{Status: 1, BlockNumber: big.NewInt(100), GasUsed: 100000, Logs: append(append([]*etypes.Log{}, beforeExecution...),
		depositLog(c, bs, 1e18), userOperationEvent(smartAccount), depositMemoLog(c, bs, 1e10-1, dustMemo), userOperationEvent(otherAccount))}
	_, err = bs.getTxInFromSmartContract(bundle, otherMemo, 0)
	c.Check(err, NotNil)
	done()

	bs, done = s.depositSenderScanner(c, "1.135.3")
	defer done()
	item, err = bs.getTxInFromSmartContract(bundle, depositReceipt(c, bs, beforeExecution, userOp), 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Sender, Equals, strings.ToLower(smartAccount.String()))
	c.Check(strings.EqualFold(item.To, "0x9f4aab49a9cd8fc54dcb3701846f608a6f2c44da"), Equals, true)
	c.Check(item.Coins.IsEmpty(), Equals, false)

	// a zero-value deposit of another UserOperation does not change the sender
	withZero := depositReceipt(c, bs, beforeExecution, append(append([]*etypes.Log{}, userOp...), depositLog(c, bs, 0), userOperationEvent(otherAccount)))
	item, err = bs.getTxInFromSmartContract(bundle, withZero, 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Sender, Equals, strings.ToLower(smartAccount.String()))

	// so does a deposit of another UserOperation that is zero in MAYAChain units
	withDust := depositReceipt(c, bs, beforeExecution, append(append([]*etypes.Log{}, userOp...), depositLog(c, bs, 1e10-1), userOperationEvent(otherAccount)))
	item, err = bs.getTxInFromSmartContract(bundle, withDust, 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Sender, Equals, strings.ToLower(smartAccount.String()))

	// a dust deposit now sets neither the memo nor the vault, and adds no coin
	item, err = bs.getTxInFromSmartContract(bundle, emptyMemo, 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Sender, Equals, strings.ToLower(smartAccount.String()))
	c.Check(item.Memo, Equals, "")
	c.Check(item.Coins, HasLen, 1)
	item, err = bs.getTxInFromSmartContract(bundle, otherMemo, 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Sender, Equals, strings.ToLower(smartAccount.String()))
	c.Check(item.Memo, Equals, "=:AVAX.AVAX:0x0000000000000000000000000000000000000bad")

	// deposits of two UserOperations: the tx is credited to nobody
	twoOps = depositReceipt(c, bs, beforeExecution, append(append([]*etypes.Log{}, userOp...), depositLog(c, bs, 1e10), userOperationEvent(otherAccount)))
	item, err = bs.getTxInFromSmartContract(bundle, twoOps, 0)
	c.Assert(err, IsNil)
	c.Check(item, IsNil)

	item, err = bs.getTxInFromSmartContract(sponsored, depositReceipt(c, bs, nil, nil), 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Sender, Equals, strings.ToLower(user.String()))

	// a call to an EOA without its delegation, a self-sent call and a plain deposit keep tx.from
	item, err = bs.getTxInFromSmartContract(signedTx(c, bundlerKey, user), depositReceipt(c, bs, nil, nil), 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Sender, Equals, bundler)
	item, err = bs.getTxInFromSmartContract(signedTx(c, userKey, user), depositReceipt(c, bs, nil, nil), 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Sender, Equals, strings.ToLower(user.String()))
	item, err = bs.getTxInFromSmartContract(signedTx(c, userKey, common.HexToAddress(avaxRouter)), depositReceipt(c, bs, nil, nil), 0)
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Check(item.Sender, Equals, strings.ToLower(user.String()))
}
