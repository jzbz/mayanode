package radix

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"time"

	"gitlab.com/mayachain/mayanode/common/tokenlist"

	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	cKeys "github.com/cosmos/cosmos-sdk/crypto/keyring"
	"github.com/radixdlt/maya/radix_core_api_client/models"
	ret "github.com/radixdlt/radix-engine-toolkit-go/v2/radix_engine_toolkit_uniffi"
	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/radix/coreapi"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/radix/types"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"
	memo "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	. "gopkg.in/check.v1"
)

type BlockScannerTestSuite struct {
	m           *metrics.Metrics
	bridge      mayaclient.MayachainBridge
	keys        *mayaclient.Keys
	coreApiMock *CoreAPIMock
	server      *httptest.Server
}

type CoreAPIMock struct {
	server *httptest.Server
}

func NewCoreAPIMock() *CoreAPIMock {
	mock := &CoreAPIMock{}
	mock.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mock.handler(w, r)
	}))
	return mock
}

func (m *CoreAPIMock) handler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/stream/transactions") {
		content, err := loadTestFixture("xrd/transactions.json")
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		var response map[string]interface{}
		if err := json.Unmarshal(content, &response); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Connection", "keep-alive")

		w.WriteHeader(http.StatusOK)
		if err := json.NewEncoder(w).Encode(response); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		return
	}
}

func (m *CoreAPIMock) GetURL() string {
	return m.server.URL
}

func (m *CoreAPIMock) Close() {
	m.server.Close()
}

var _ = Suite(&BlockScannerTestSuite{})

func (s *BlockScannerTestSuite) SetUpSuite(c *C) {
	s.m = GetMetricForTest(c)
	c.Assert(s.m, NotNil)

	cfg := config.BifrostClientConfiguration{
		ChainID:         "mayachain",
		ChainHost:       "localhost",
		SignerName:      "bob",
		SignerPasswd:    "password",
		ChainHomeFolder: "",
	}

	kb := cKeys.NewInMemory()
	_, _, err := kb.NewMnemonic(cfg.SignerName, cKeys.English, cmd.BASEChainHDPath, cfg.SignerPasswd, hd.Secp256k1)
	c.Assert(err, IsNil)
	thorKeys := mayaclient.NewKeysWithKeybase(kb, cfg.SignerName, cfg.SignerPasswd)
	c.Assert(err, IsNil)
	s.keys = thorKeys

	s.server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.RequestURI, mayaclient.ChainVersionEndpoint):
			_, err = rw.Write([]byte(`{"current":"1.113.0"}`))
			c.Assert(err, IsNil)

		case strings.HasPrefix(r.RequestURI, mayaclient.PubKeysEndpoint):
			priKey, _ := s.keys.GetPrivateKey()
			tm, _ := codec.ToTmPubKeyInterface(priKey.PubKey())
			var pk common.PubKey
			pk, err = common.NewPubKeyFromCrypto(tm)
			c.Assert(err, IsNil)
			var content []byte
			content, err = loadTestFixture("endpoints/vaults/pubKeys.json")
			c.Assert(err, IsNil)
			var pubKeysVault openapi.VaultPubkeysResponse
			c.Assert(json.Unmarshal(content, &pubKeysVault), IsNil)
			chain := common.XRDChain.String()
			mainRouter := "component_rdx1cqhr7fj5fspzccwht5e587pt6c44e4j5nzt647z2v4y3zazqe2mw59"

			pubKeysVault.Asgard = append(pubKeysVault.Asgard, openapi.VaultInfo{
				PubKey: pk.String(),
				Routers: []openapi.VaultRouter{
					{
						Chain:  &chain,
						Router: &mainRouter,
					},
				},
			})

			var buf []byte
			buf, err = json.MarshalIndent(pubKeysVault, "", "	")
			c.Assert(err, IsNil)
			_, err = rw.Write(buf)
			c.Assert(err, IsNil)
		}
	}))

	u, err := url.Parse(s.server.URL)
	c.Assert(err, IsNil)
	cfg.ChainHost = u.Host
	s.bridge, err = mayaclient.NewMayachainBridge(cfg, s.m, s.keys)
	c.Assert(err, IsNil)

	s.coreApiMock = NewCoreAPIMock()
}

func (s *BlockScannerTestSuite) TearDownSuite(c *C) {
	if s.server != nil {
		s.server.Close()
	}
	if s.coreApiMock != nil {
		s.coreApiMock.Close()
	}
}

func (s *BlockScannerTestSuite) TestNewBlockScanner(c *C) {
	storage, err := blockscanner.NewBlockScannerStorage("", config.LevelDBOptions{})
	c.Assert(err, IsNil)

	pubKeyManager, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)

	radixApiClient, err := CreateRadixCoreApiClient(s.coreApiMock.GetURL())
	c.Assert(err, IsNil)

	network := types.NetworkFromChainNetwork(common.CurrentChainNetwork)
	coreApiWrapper := coreapi.NewCoreApiWrapper(radixApiClient, network, time.Second)

	cfg := getConfigForTest(s.coreApiMock.GetURL())

	bs, err := NewRadixScanner(cfg, storage, &coreApiWrapper, s.bridge, s.m, pubKeyManager, network, tokensByAddress(), nil)
	c.Assert(err, IsNil)
	c.Assert(bs, NotNil)

	bs, err = NewRadixScanner(cfg, storage, &coreApiWrapper, s.bridge, nil, pubKeyManager, network, tokensByAddress(), nil)
	c.Assert(err, NotNil)
	c.Assert(bs, IsNil)
}

func (s *BlockScannerTestSuite) TestProcessBlock(c *C) {
	storage, err := blockscanner.NewBlockScannerStorage("", config.LevelDBOptions{})
	c.Assert(err, IsNil)

	pubKeyManager, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	c.Assert(pubKeyManager.Start(), IsNil)
	defer func() {
		c.Assert(pubKeyManager.Stop(), IsNil)
	}()

	radixApiClient, err := CreateRadixCoreApiClient(s.coreApiMock.GetURL())
	c.Assert(err, IsNil)

	network := types.NetworkFromChainNetwork(common.CurrentChainNetwork)
	coreApiWrapper := coreapi.NewCoreApiWrapper(radixApiClient, network, time.Second)

	bs, err := NewRadixScanner(getConfigForTest(s.coreApiMock.GetURL()), storage, &coreApiWrapper, s.bridge, s.m, pubKeyManager, network, tokensByAddress(), nil)
	c.Assert(err, IsNil)
	c.Assert(bs, NotNil)

	txIn, err := bs.FetchTxs(int64(169291385), int64(169291385))
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, NotNil)
}

func tokensByAddress() map[string]tokenlist.RadixToken {
	ret := make(map[string]tokenlist.RadixToken)
	symbols := make(map[string]bool)
	for _, token := range tokenlist.GetRadixTokenList(common.LatestVersion) {
		upperAddr := strings.ToUpper(token.Address)
		symbol := strings.ToUpper(token.Symbol)
		if _, exists := ret[upperAddr]; exists {
			panic(fmt.Sprintf("Duplicate token address detected: %s", upperAddr))
		}
		if _, exists := symbols[symbol]; exists {
			panic(fmt.Sprintf("Duplicate token symbol detected: %s", symbol))
		}
		ret[upperAddr] = token
		symbols[symbol] = true
	}
	return ret
}

func getConfigForTest(rpcHost string) config.BifrostBlockScannerConfiguration {
	return config.BifrostBlockScannerConfiguration{
		ChainID:                    common.XRDChain,
		RPCHost:                    rpcHost,
		StartBlockHeight:           1,
		BlockScanProcessors:        1,
		HTTPRequestTimeout:         time.Second,
		HTTPRequestReadTimeout:     time.Second * 30,
		HTTPRequestWriteTimeout:    time.Second * 30,
		MaxHTTPRequestRetry:        3,
		BlockHeightDiscoverBackoff: time.Second,
		BlockRetryInterval:         time.Second,
		Concurrency:                1,
	}
}

func loadTestFixture(path string) ([]byte, error) {
	return os.ReadFile("../../../../test/fixtures/" + path)
}

type mockPubKeyValidator struct {
	poolAddr      string
	routerAddrs   []common.Address
	contractsByPk map[string]common.Address
}

func (m *mockPubKeyValidator) IsValidPoolAddress(addr string, chain common.Chain) (bool, common.ChainPoolInfo) {
	if strings.EqualFold(addr, m.poolAddr) {
		return true, common.EmptyChainPoolInfo
	}
	return false, common.EmptyChainPoolInfo
}
func (m *mockPubKeyValidator) HasPubKey(common.PubKey) bool                    { return false }
func (m *mockPubKeyValidator) AddPubKey(common.PubKey, common.PubKey, bool)    {}
func (m *mockPubKeyValidator) AddNodePubKey(common.PubKey, common.SigningAlgo) {}
func (m *mockPubKeyValidator) RemovePubKey(common.PubKey)                      {}
func (m *mockPubKeyValidator) GetSignPubKeys() common.PubKeys                  { return nil }
func (m *mockPubKeyValidator) GetNodePubKey(common.SigningAlgo) common.PubKey {
	var pk common.PubKey
	return pk
}
func (m *mockPubKeyValidator) GetPubKeys() common.PubKeys                          { return nil }
func (m *mockPubKeyValidator) GetAlgoPubKeys(common.SigningAlgo) common.PubKeys    { return nil }
func (m *mockPubKeyValidator) RegisterCallback(callback pubkeymanager.OnNewPubKey) {}
func (m *mockPubKeyValidator) GetContracts(chain common.Chain) []common.Address    { return m.routerAddrs }
func (m *mockPubKeyValidator) GetContract(chain common.Chain, pk common.PubKey) common.Address {
	if addr, ok := m.contractsByPk[pk.String()]; ok {
		return addr
	}
	return common.NoAddress
}

func (s *BlockScannerTestSuite) TestGetTxInFromFailedTransaction(c *C) {
	// Build a notary public key and derive its virtual account address
	keyBytes := make([]byte, 33)
	keyBytes[0] = 0x02 // compressed SEC prefix
	for i := 1; i < len(keyBytes); i++ {
		keyBytes[i] = byte(i)
	}
	keyHex := strings.ToLower(fmt.Sprintf("%x", keyBytes))
	retPubKey := ret.PublicKeySecp256k1{Value: keyBytes}
	derivedAddr, err := ret.DerivePreallocatedAccountAddressFromPublicKey(retPubKey, types.NetworkFromChainNetwork(common.MainNet).Id)
	c.Assert(err, IsNil)

	routerAddr := common.Address("component_rdx1routerxxxxxxxxxxxxxxxxxxxxxxxxxx")
	recipientAddr := "account_rdx1recipientxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
	instructions := fmt.Sprintf(`CALL_METHOD Address("%s") "transfer" Address("%s") Bucket("bucket1");`, routerAddr.String(), recipientAddr)

	intent := models.NewTransactionIntent()
	header := models.NewTransactionHeader()
	notaryPk := models.NewEcdsaSecp256k1PublicKey()
	notaryPk.SetKeyHex(&keyHex)
	header.SetNotaryPublicKey(notaryPk)
	intent.SetHeader(header)
	intent.SetInstructions(&instructions)

	status := models.FAILED_TRANSACTIONSTATUS
	receipt := models.NewTransactionReceipt()
	receipt.SetStatus(&status)

	feeSummary := models.NewFeeSummary()
	execCost := "1"
	finalCost := "1"
	royaltyCost := "0"
	storageCost := "0.5"
	tipCost := "0"
	feeSummary.SetXrdTotalExecutionCost(&execCost)
	feeSummary.SetXrdTotalFinalizationCost(&finalCost)
	feeSummary.SetXrdTotalRoyaltyCost(&royaltyCost)
	feeSummary.SetXrdTotalStorageCost(&storageCost)
	feeSummary.SetXrdTotalTippingCost(&tipCost)
	receipt.SetFeeSummary(feeSummary)

	scanner := &RadixScanner{
		network:         types.NetworkFromChainNetwork(common.MainNet),
		pubKeyValidator: &mockPubKeyValidator{poolAddr: derivedAddr.AsStr(), routerAddrs: []common.Address{routerAddr}},
	}

	txid := "deadbeef"
	blockHeight := int64(42)

	// calculate expected gas for comparison
	expectedGas, err := GetTotalTxnFee(receipt)
	c.Assert(err, IsNil)

	item := scanner.getTxInFromFailedTransaction(txid, blockHeight, receipt, intent, nil, []common.Address{routerAddr})
	c.Assert(item, NotNil)
	c.Assert(item.BlockHeight, Equals, blockHeight)
	c.Assert(item.Tx, Equals, txid)
	c.Assert(item.Memo, Equals, memo.NewOutboundMemo(common.TxID(txid)).String())
	c.Assert(item.Sender, Equals, derivedAddr.AsStr())
	c.Assert(item.To, Equals, recipientAddr)
	c.Assert(len(item.Coins), Equals, 1)
	c.Assert(item.Coins[0].Asset, Equals, common.XRDAsset)
	c.Assert(item.Coins[0].Amount.Equal(cosmos.NewUint(1)), Equals, true)
	c.Assert(len(item.Gas), Equals, len(expectedGas))
	if len(expectedGas) > 0 {
		c.Assert(item.Gas[0].Asset, Equals, expectedGas[0].Asset)
		c.Assert(item.Gas[0].Amount.Equal(expectedGas[0].Amount), Equals, true)
	}
}

func (s *BlockScannerTestSuite) TestGetTxInFromFailedTransaction_SuccessfulTransaction(c *C) {
	// Test that successful transactions return nil
	keyBytes := make([]byte, 33)
	keyBytes[0] = 0x02
	for i := 1; i < len(keyBytes); i++ {
		keyBytes[i] = byte(i)
	}
	keyHex := strings.ToLower(fmt.Sprintf("%x", keyBytes))
	retPubKey := ret.PublicKeySecp256k1{Value: keyBytes}
	derivedAddr, err := ret.DerivePreallocatedAccountAddressFromPublicKey(retPubKey, types.NetworkFromChainNetwork(common.MainNet).Id)
	c.Assert(err, IsNil)

	routerAddr := common.Address("component_rdx1routerxxxxxxxxxxxxxxxxxxxxxxxxxx")
	intent := models.NewTransactionIntent()
	header := models.NewTransactionHeader()
	notaryPk := models.NewEcdsaSecp256k1PublicKey()
	notaryPk.SetKeyHex(&keyHex)
	header.SetNotaryPublicKey(notaryPk)
	intent.SetHeader(header)

	status := models.SUCCEEDED_TRANSACTIONSTATUS
	receipt := models.NewTransactionReceipt()
	receipt.SetStatus(&status)

	scanner := &RadixScanner{
		network:         types.NetworkFromChainNetwork(common.MainNet),
		pubKeyValidator: &mockPubKeyValidator{poolAddr: derivedAddr.AsStr(), routerAddrs: []common.Address{routerAddr}},
	}

	item := scanner.getTxInFromFailedTransaction("txid", 42, receipt, intent, nil, []common.Address{routerAddr})
	c.Assert(item, IsNil)
}

func (s *BlockScannerTestSuite) TestGetTxInFromFailedTransaction_NilReceipt(c *C) {
	// Test that nil receipt returns nil
	keyBytes := make([]byte, 33)
	keyBytes[0] = 0x02
	for i := 1; i < len(keyBytes); i++ {
		keyBytes[i] = byte(i)
	}
	keyHex := strings.ToLower(fmt.Sprintf("%x", keyBytes))
	retPubKey := ret.PublicKeySecp256k1{Value: keyBytes}
	derivedAddr, err := ret.DerivePreallocatedAccountAddressFromPublicKey(retPubKey, types.NetworkFromChainNetwork(common.MainNet).Id)
	c.Assert(err, IsNil)

	routerAddr := common.Address("component_rdx1routerxxxxxxxxxxxxxxxxxxxxxxxxxx")
	intent := models.NewTransactionIntent()
	header := models.NewTransactionHeader()
	notaryPk := models.NewEcdsaSecp256k1PublicKey()
	notaryPk.SetKeyHex(&keyHex)
	header.SetNotaryPublicKey(notaryPk)
	intent.SetHeader(header)

	scanner := &RadixScanner{
		network:         types.NetworkFromChainNetwork(common.MainNet),
		pubKeyValidator: &mockPubKeyValidator{poolAddr: derivedAddr.AsStr(), routerAddrs: []common.Address{routerAddr}},
	}

	item := scanner.getTxInFromFailedTransaction("txid", 42, nil, intent, nil, []common.Address{routerAddr})
	c.Assert(item, IsNil)
}

func (s *BlockScannerTestSuite) TestGetTxInFromFailedTransaction_NonPoolAddress(c *C) {
	// Test that non-pool vault addresses return nil
	keyBytes := make([]byte, 33)
	keyBytes[0] = 0x02
	for i := 1; i < len(keyBytes); i++ {
		keyBytes[i] = byte(i)
	}
	keyHex := strings.ToLower(fmt.Sprintf("%x", keyBytes))

	routerAddr := common.Address("component_rdx1routerxxxxxxxxxxxxxxxxxxxxxxxxxx")
	recipientAddr := "account_rdx1recipientxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
	instructions := fmt.Sprintf(`CALL_METHOD Address("%s") "transfer" Address("%s") Bucket("bucket1");`, routerAddr.String(), recipientAddr)

	intent := models.NewTransactionIntent()
	header := models.NewTransactionHeader()
	notaryPk := models.NewEcdsaSecp256k1PublicKey()
	notaryPk.SetKeyHex(&keyHex)
	header.SetNotaryPublicKey(notaryPk)
	intent.SetHeader(header)
	intent.SetInstructions(&instructions)

	status := models.FAILED_TRANSACTIONSTATUS
	receipt := models.NewTransactionReceipt()
	receipt.SetStatus(&status)

	// Create scanner with pool address that doesn't match the vault address from the transaction
	scanner := &RadixScanner{
		network:         types.NetworkFromChainNetwork(common.MainNet),
		pubKeyValidator: &mockPubKeyValidator{poolAddr: "different_address", routerAddrs: []common.Address{routerAddr}},
	}

	item := scanner.getTxInFromFailedTransaction("txid", 42, receipt, intent, nil, []common.Address{routerAddr})
	c.Assert(item, IsNil)
}

func (s *BlockScannerTestSuite) TestGetTxInFromFailedTransaction_EmptyInstructions(c *C) {
	// Test that empty instructions return nil
	keyBytes := make([]byte, 33)
	keyBytes[0] = 0x02
	for i := 1; i < len(keyBytes); i++ {
		keyBytes[i] = byte(i)
	}
	keyHex := strings.ToLower(fmt.Sprintf("%x", keyBytes))
	retPubKey := ret.PublicKeySecp256k1{Value: keyBytes}
	derivedAddr, err := ret.DerivePreallocatedAccountAddressFromPublicKey(retPubKey, types.NetworkFromChainNetwork(common.MainNet).Id)
	c.Assert(err, IsNil)

	routerAddr := common.Address("component_rdx1routerxxxxxxxxxxxxxxxxxxxxxxxxxx")
	emptyInstructions := ""

	intent := models.NewTransactionIntent()
	header := models.NewTransactionHeader()
	notaryPk := models.NewEcdsaSecp256k1PublicKey()
	notaryPk.SetKeyHex(&keyHex)
	header.SetNotaryPublicKey(notaryPk)
	intent.SetHeader(header)
	intent.SetInstructions(&emptyInstructions)

	status := models.FAILED_TRANSACTIONSTATUS
	receipt := models.NewTransactionReceipt()
	receipt.SetStatus(&status)

	scanner := &RadixScanner{
		network:         types.NetworkFromChainNetwork(common.MainNet),
		pubKeyValidator: &mockPubKeyValidator{poolAddr: derivedAddr.AsStr(), routerAddrs: []common.Address{routerAddr}},
	}

	item := scanner.getTxInFromFailedTransaction("txid", 42, receipt, intent, nil, []common.Address{routerAddr})
	c.Assert(item, IsNil)
}

func (s *BlockScannerTestSuite) TestGetTxInFromFailedTransaction_DirectDepositMethod(c *C) {
	// Test that direct_deposit method is also supported
	keyBytes := make([]byte, 33)
	keyBytes[0] = 0x02
	for i := 1; i < len(keyBytes); i++ {
		keyBytes[i] = byte(i)
	}
	keyHex := strings.ToLower(fmt.Sprintf("%x", keyBytes))
	retPubKey := ret.PublicKeySecp256k1{Value: keyBytes}
	derivedAddr, err := ret.DerivePreallocatedAccountAddressFromPublicKey(retPubKey, types.NetworkFromChainNetwork(common.MainNet).Id)
	c.Assert(err, IsNil)

	routerAddr := common.Address("component_rdx1routerxxxxxxxxxxxxxxxxxxxxxxxxxx")
	recipientAddr := "account_rdx1recipientxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
	instructions := fmt.Sprintf(`CALL_METHOD Address("%s") "direct_deposit" Address("%s") Bucket("bucket1");`, routerAddr.String(), recipientAddr)

	intent := models.NewTransactionIntent()
	header := models.NewTransactionHeader()
	notaryPk := models.NewEcdsaSecp256k1PublicKey()
	notaryPk.SetKeyHex(&keyHex)
	header.SetNotaryPublicKey(notaryPk)
	intent.SetHeader(header)
	intent.SetInstructions(&instructions)

	status := models.FAILED_TRANSACTIONSTATUS
	receipt := models.NewTransactionReceipt()
	receipt.SetStatus(&status)

	feeSummary := models.NewFeeSummary()
	execCost := "1"
	finalCost := "1"
	royaltyCost := "0"
	storageCost := "0.5"
	tipCost := "0"
	feeSummary.SetXrdTotalExecutionCost(&execCost)
	feeSummary.SetXrdTotalFinalizationCost(&finalCost)
	feeSummary.SetXrdTotalRoyaltyCost(&royaltyCost)
	feeSummary.SetXrdTotalStorageCost(&storageCost)
	feeSummary.SetXrdTotalTippingCost(&tipCost)
	receipt.SetFeeSummary(feeSummary)

	scanner := &RadixScanner{
		network:         types.NetworkFromChainNetwork(common.MainNet),
		pubKeyValidator: &mockPubKeyValidator{poolAddr: derivedAddr.AsStr(), routerAddrs: []common.Address{routerAddr}},
	}

	item := scanner.getTxInFromFailedTransaction("txid", 42, receipt, intent, nil, []common.Address{routerAddr})
	c.Assert(item, NotNil)
	c.Assert(item.To, Equals, recipientAddr)
}

func (s *BlockScannerTestSuite) TestGetTxInFromFailedTransaction_FeeCalculationFails(c *C) {
	// Test that when fee calculation fails, estimated fee is used
	keyBytes := make([]byte, 33)
	keyBytes[0] = 0x02
	for i := 1; i < len(keyBytes); i++ {
		keyBytes[i] = byte(i)
	}
	keyHex := strings.ToLower(fmt.Sprintf("%x", keyBytes))
	retPubKey := ret.PublicKeySecp256k1{Value: keyBytes}
	derivedAddr, err := ret.DerivePreallocatedAccountAddressFromPublicKey(retPubKey, types.NetworkFromChainNetwork(common.MainNet).Id)
	c.Assert(err, IsNil)

	routerAddr := common.Address("component_rdx1routerxxxxxxxxxxxxxxxxxxxxxxxxxx")
	recipientAddr := "account_rdx1recipientxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
	instructions := fmt.Sprintf(`CALL_METHOD Address("%s") "transfer" Address("%s") Bucket("bucket1");`, routerAddr.String(), recipientAddr)

	intent := models.NewTransactionIntent()
	header := models.NewTransactionHeader()
	notaryPk := models.NewEcdsaSecp256k1PublicKey()
	notaryPk.SetKeyHex(&keyHex)
	header.SetNotaryPublicKey(notaryPk)
	intent.SetHeader(header)
	intent.SetInstructions(&instructions)

	status := models.FAILED_TRANSACTIONSTATUS
	receipt := models.NewTransactionReceipt()
	receipt.SetStatus(&status)

	// Create receipt with invalid fee values to trigger fee calculation failure
	feeSummary := models.NewFeeSummary()
	invalidFee := "invalid-decimal"
	feeSummary.SetXrdTotalExecutionCost(&invalidFee)
	feeSummary.SetXrdTotalFinalizationCost(&invalidFee)
	feeSummary.SetXrdTotalRoyaltyCost(&invalidFee)
	feeSummary.SetXrdTotalStorageCost(&invalidFee)
	feeSummary.SetXrdTotalTippingCost(&invalidFee)
	receipt.SetFeeSummary(feeSummary)

	scanner := &RadixScanner{
		network:         types.NetworkFromChainNetwork(common.MainNet),
		pubKeyValidator: &mockPubKeyValidator{poolAddr: derivedAddr.AsStr(), routerAddrs: []common.Address{routerAddr}},
	}

	item := scanner.getTxInFromFailedTransaction("txid", 42, receipt, intent, nil, []common.Address{routerAddr})
	c.Assert(item, NotNil)
	// Should have estimated fee instead of actual fee
	c.Assert(len(item.Gas), Equals, 1)
	c.Assert(item.Gas[0].Asset, Equals, common.XRDAsset)
	c.Assert(item.Gas[0].Amount.Equal(XrdFeeEstimateInMayaSubunits), Equals, true)
}
