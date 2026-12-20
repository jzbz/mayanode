package zcash

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/blang/semver"
	"github.com/btcsuite/btcd/btcec"
	"github.com/btcsuite/btcd/btcjson"
	"github.com/btcsuite/btcutil"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"

	"github.com/cosmos/cosmos-sdk/crypto/hd"
	cKeys "github.com/cosmos/cosmos-sdk/crypto/keyring"
	ctypes "gitlab.com/mayachain/binance-sdk/common/types"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/config"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func TestPackage(t *testing.T) { TestingT(t) }

type ZcashSuite struct {
	client                 *Client
	bridge                 mayaclient.MayachainBridge
	mayaServer             *httptest.Server
	zcashServer            *httptest.Server
	cfg                    config.BifrostChainConfiguration
	m                      *metrics.Metrics
	keys                   *mayaclient.Keys
	defaultShieldedInbound *openapi.InboundAddress
	// netVersion is what the mocked ChainVersionEndpoint reports. getGas gates the
	// ZIP 225 fee formula on it, so tests can drive either side of the flip.
	netVersion string
	// netVersionFail makes the mocked ChainVersionEndpoint return 500, standing in
	// for a transient mayanode query failure.
	netVersionFail bool
}

var _ = Suite(&ZcashSuite{})

var (
	testToAddressForGeneratingPayloadForTestBroadcastTx = "tmPBsn8p1rxKUvxu7sgXsZXkdSt1GpB12HD"
	testToAddressTestnet                                = []string{"tmNUFAr71YAW3eXetm8fhx7k8zpUJYQiKZP", "tmWJQXMC6h9hh3ohjxnnS25o3pEFe1HR8zr"}
	testToAddressMainnet                                = []string{"t1aJu87TESh1aWd5pZSAd71XWnCRNfc1N4Y", "t1Vot4rGfSqZf3JjT8sY3i7yT1rF9rN5kQp"}
)

const (
	mainnetVaultPubKeyStr = "mayapub1addwnpepqw0anseu8gqs52equc5phn980d78p2c8q7t2pwl92eg4lflr92hmu9xl2za"
	testnetVaultPubKeyStr = "tmayapub1addwnpepqflvfv08t6qt95lmttd6wpf3ss8wx63e9vf6fvyuj2yy6nnyna5769e5dlr"
	pruneEverythingHeight = math.MaxInt64
)

var testSnapshotWallets = []struct{ addr, privKeyWIF, pubKeyHex, pubKey string }{
	{
		addr:       "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN",
		privKeyWIF: "cPNv8b9wphTyDzGzD1TuZchopJY9nrxGqHmoU1dkw69ML1bRagZv",
		pubKeyHex:  "0390fe79d1719ab60369c9e710739aefb9d7db411733aa711b467b60232f47d81f",
		pubKey:     "tmayapub1addwnpepqwg0u7w3wxdtvqmfe8n3quu6a7ua0k6pzue65ugmgeakqge0glvp7t0p3ng",
	},
	{
		addr:       "tmLqsSEy6cDjcTnRUd3ENKu1wWAckuiVUFx",
		privKeyWIF: "cQ24hdAZXPXSP5DHmRADhLEYQ67NsTSpZS57AsDNM2wiho4n1CvQ",
		pubKeyHex:  "03a340c6b85f4a85c7d63c7c604237a94b388be547728b02ac9bd944c893afa55b",
		pubKey:     "tmayapub1addwnpepqw35p34cta9gt37k837xqs3h499n3zl9gaegkq4vn0v5fjyn47j4kuutge7",
	},
	{
		addr:       "tmAYgqddmQhUY6GnbUmCMyRwC7HcVnVZgWU",
		privKeyWIF: "cT5r3oWRA7aezz7EA9h68QzscJkL2P69faJ5hrZN35RRp5C5eZYK",
		pubKeyHex:  "021c85731e9c8318ec8d29247ccfd0ec5695953b4df978e8507e40bbedef72fcbb",
		pubKey:     "tmayapub1addwnpepqgwg2uc7njp33myd9yj8en7sa3tft9fmfhuh36zs0eqthm00wt7tkahw5jy",
	},
}

type rpcErrorResponse struct {
	code    int
	message string
}

func (e rpcErrorResponse) Error() string {
	return e.message
}

var sendRawTxOverride func(raw string) (string, error)

func cloneInboundAddress(inbound *openapi.InboundAddress) *openapi.InboundAddress {
	if inbound == nil {
		return nil
	}
	copy := *inbound
	if inbound.ShieldedMemoConfig != nil {
		cfgCopy := *inbound.ShieldedMemoConfig
		copy.ShieldedMemoConfig = &cfgCopy
	}
	return &copy
}

type mockShieldedBridge struct {
	mayaclient.MayachainBridge
	inbound *openapi.InboundAddress
	mimir   map[string]int64
}

func (m mockShieldedBridge) GetInboundAddressForChain(chain common.Chain) (*openapi.InboundAddress, error) {
	if m.inbound != nil {
		return m.inbound, nil
	}
	return m.MayachainBridge.GetInboundAddressForChain(chain)
}

func (m mockShieldedBridge) GetMimir(key string) (int64, error) {
	if v, ok := m.mimir[key]; ok {
		return v, nil
	}
	return m.MayachainBridge.GetMimir(key)
}

func (s *ZcashSuite) withShieldedBridgeOverrides(inbound *openapi.InboundAddress, overrides map[string]int64) func() {
	original := s.client.bridge
	s.client.bridge = mockShieldedBridge{
		MayachainBridge: original,
		inbound:         cloneInboundAddress(inbound),
		mimir:           overrides,
	}
	return func() {
		s.client.bridge = original
	}
}

func (s *ZcashSuite) withShieldedMimir(overrides map[string]int64) func() {
	return s.withShieldedBridgeOverrides(s.defaultShieldedInbound, overrides)
}

func stubDecryptors(
	sapling func([]byte, []byte, uint32, zec.Network) (string, error),
	orchard func([]byte, []byte, uint32, zec.Network) (string, error),
) func() {
	origSapling := decryptSaplingMemo
	origOrchard := decryptOrchardMemo
	decryptSaplingMemo = sapling
	decryptOrchardMemo = orchard
	return func() {
		decryptSaplingMemo = origSapling
		decryptOrchardMemo = origOrchard
	}
}

func stubShieldedOutputDecryptor(
	fn func([]byte, zec.Network, uint32) ([]zec.DecryptedShieldedOutput, error),
) func() {
	orig := decryptShieldedOutputs
	decryptShieldedOutputs = fn
	return func() {
		decryptShieldedOutputs = orig
	}
}

func (s *ZcashSuite) SetUpSuite(c *C) {
	types2.SetupConfigForTest()
	ctypes.Network = ctypes.TestNetwork

	s.m = GetMetricForTest(c)
	s.cfg = config.BifrostChainConfiguration{
		ChainID:     "ZEC",
		ChainHost:   "localhost",
		RPCHost:     "localhost:18232", // :8232 for zcash mainnet
		UserName:    "mayachain",
		Password:    "password",
		DisableTLS:  true,
		HTTPostMode: true,
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight: 1, // avoids querying mayachain for block height
		},
	}
	ns := strconv.Itoa(time.Now().Nanosecond())

	mayadir := filepath.Join(os.TempDir(), ns, ".mayacli")
	cfg := config.BifrostClientConfiguration{
		ChainID:         "ZEC",
		ChainHost:       "localhost",
		ChainRPC:        "localhost",
		SignerName:      "mayachain",
		SignerPasswd:    "password",
		ChainHomeFolder: mayadir,
	}

	types2.SetupConfigForTest()
	ctypes.Network = ctypes.TestNetwork

	kb := cKeys.NewInMemory()
	_, _, err := kb.NewMnemonic("mayachain", cKeys.English, cmd.BASEChainHDPath, "password", hd.Secp256k1)
	c.Assert(err, IsNil)
	s.keys = mayaclient.NewKeysWithKeybase(kb, cfg.SignerName, cfg.SignerPasswd)
	c.Assert(err, IsNil)

	s.setupMayaMockServer(c)
	cfg.ChainHost = s.mayaServer.Listener.Addr().String()
	s.bridge, err = mayaclient.NewMayachainBridge(cfg, s.m, s.keys)
	c.Assert(err, IsNil)

	s.setupZcashMockServer(c)
	// mock rpc calls
	s.cfg.RPCHost = s.zcashServer.Listener.Addr().String()
	s.client, err = NewClient(s.keys, s.cfg, nil, s.bridge, s.m)
	c.Assert(err, IsNil)
	c.Assert(s.client, NotNil)
	c.Assert(zec.InitZec(), IsNil)

	network := s.client.getChainCfg().Net
	if network != zec.NetworkRegtest {
		c.Skip("shielded memo fixture only available for regtest network")
	}
	info, err := zec.DeriveInboundShieldedInfo("letter advice cage absurd amount doctor acoustic avoid letter advice cage above", network)
	c.Assert(err, IsNil)
	inbound := openapi.NewInboundAddress(false)
	inbound.SetChain(common.ZECChain.String())
	shieldedMemoConfig := openapi.NewShieldedMemoConfig(true, true)
	shieldedMemoConfig.SetUnifiedAddress(info.Ua)
	shieldedMemoConfig.SetUivk(info.Uivk)
	inbound.ShieldedMemoConfig = shieldedMemoConfig
	s.defaultShieldedInbound = cloneInboundAddress(inbound)
}

func (s *ZcashSuite) TearDownSuite(c *C) {
}

// defaultTestNetVersion is at or above the getGas gate, so tests exercise the
// corrected ZIP 225 formula unless they opt into the legacy one.
const defaultTestNetVersion = "1.132.2"

// testVersion resolves the version the mocked ChainVersionEndpoint currently
// reports, mirroring what extractTxs resolves once per block.
func (s *ZcashSuite) testVersion(c *C) semver.Version {
	v, err := s.bridge.GetMayachainVersion()
	c.Assert(err, IsNil)
	return v
}

// setNetVersion changes what the mocked ChainVersionEndpoint reports. The bridge
// caches HTTP responses per endpoint for a block time, so the cache must be
// invalidated or the next query is served the previous version.
func (s *ZcashSuite) setNetVersion(v string) {
	s.netVersion = v
	mayaclient.FlushHTTPResponseCache()
}

func (s *ZcashSuite) SetUpTest(c *C) {
	// select the first wallet as vault
	s.netVersionFail = false
	s.setNetVersion(defaultTestNetVersion)
	s.selectWallet(c, 0)
	s.pruneAllTemporalState(c)
}

func (s *ZcashSuite) pruneAllTemporalState(c *C) {
	c.Assert(s.client.temporalStorage.PruneBlockMeta(pruneEverythingHeight, nil), IsNil)
	// Test cleanup must also remove reservations with unknown or zero expiry.
	store, ok := s.client.temporalStorage.(*utxo.TemporalStorage)
	c.Assert(ok, Equals, true)
	c.Assert(store.ForEachPendingTx(func(txID string, _ int64, _ []string) error {
		return store.DeletePendingTxUtxos(txID)
	}), IsNil)
	c.Assert(s.client.temporalStorage.PruneSpentUtxos(pruneEverythingHeight), IsNil)
}

func (s *ZcashSuite) restartZecd(c *C) {
	// select the first wallet as vault
	s.selectWallet(c, 0)
}

func httpTestHandler(c *C, rw http.ResponseWriter, fixture string) {
	content, err := os.ReadFile(fixture)
	if err != nil {
		c.Fatal(err)
	}
	if len(content) == 0 {
		c.Fatalf("invalid fixture file name %s", fixture)
	}
	rw.Header().Set("Content-Type", "application/json")
	if _, err := rw.Write(content); err != nil {
		c.Fatal(err)
	}
}

func httpTestStringHandler(c *C, rw http.ResponseWriter, fixture string) {
	content := []byte(fixture)
	if len(content) == 0 {
		c.Fatalf("invalid fixture file name %s", fixture)
	}
	rw.Header().Set("Content-Type", "application/json")
	if _, err := rw.Write(content); err != nil {
		c.Fatal(err)
	}
}

// withRPCClientFromServer swaps the suite client RPC transport for a test server and
// returns a restore closure.
func (s *ZcashSuite) withRPCClientFromServer(c *C, srv *httptest.Server) func() {
	prev := s.client.client
	replacement, err := rpc.NewZcashClient(srv.Listener.Addr().String(), s.cfg.UserName, s.cfg.Password, 1, s.client.logger)
	c.Assert(err, IsNil)
	s.client.client = replacement
	return func() {
		// Close the temporary client before restoring the original pointer.
		replacement.Shutdown()
		s.client.client = prev
	}
}

func (s *ZcashSuite) setupMayaMockServer(c *C) {
	s.mayaServer = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		switch {
		case strings.HasPrefix(req.RequestURI, "/mayachain/node/"):
			httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/nodeaccount/template.json")
		case req.RequestURI == "/mayachain/lastblock":
			httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/lastblock/btc.json")
		case req.URL.Path == mayaclient.ChainVersionEndpoint:
			if height := req.URL.Query().Get("height"); height != "" {
				rw.Header().Set("X-Mayachain-Query-Height", height)
			}
			// buildPtx validates the outbound address at the network's active
			// version (not LatestVersion), fetched through this endpoint.
			if s.netVersionFail {
				rw.WriteHeader(http.StatusInternalServerError)
				return
			}
			v := s.netVersion
			if v == "" {
				v = defaultTestNetVersion
			}
			_, err := rw.Write([]byte(fmt.Sprintf(`{"current": %q, "next": %q, "querier": %q}`, v, v, v)))
			c.Assert(err, IsNil)
		case strings.HasPrefix(req.RequestURI, "/auth/accounts/"):
			_, err := rw.Write([]byte(`{ "jsonrpc": "2.0", "id": "", "result": { "height": "0", "result": { "value": { "account_number": "0", "sequence": "0" } } } }`))
			c.Assert(err, IsNil)
		case req.RequestURI == "/txs":
			_, err := rw.Write([]byte(`{"height": "1", "txhash": "AAAA000000000000000000000000000000000000000000000000000000000000", "logs": [{"success": "true", "log": ""}]}`))
			c.Assert(err, IsNil)
		case strings.HasPrefix(req.RequestURI, mayaclient.AsgardVault):
			httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/vaults/asgard.json")
		case req.RequestURI == "/mayachain/mimir/key/MaxUTXOsToSpend":
			_, err := rw.Write([]byte(`-1`))
			c.Assert(err, IsNil)
		case req.RequestURI == "/mayachain/vaults/pubkeys":
			if common.CurrentChainNetwork == common.MainNet {
				httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/vaults/pubKeys-Mainnet.json")
			} else {
				httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/vaults/pubKeys.json")
			}
		case strings.HasPrefix(req.RequestURI, "/mayachain/vaults") && strings.HasSuffix(req.RequestURI, "/signers"):
			httpTestHandler(c, rw, "../../../../test/fixtures/endpoints/tss/keysign_party.json")
		}
	}))
}

func (s *ZcashSuite) setupZcashMockServer(c *C) {
	s.zcashServer = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		getIntParam := func(params []interface{}, i int) int64 {
			c.Assert(len(params) >= i+1, Equals, true, Commentf("getblockhash requires 1 parameter"))
			numFloat, ok := params[0].(float64) // JSON numbers are unmarshaled as float64
			c.Assert(ok, Equals, true, Commentf("getblockhash: invalid parameter type: %T, expected numeric", params[0]))
			return int64(numFloat) // Convert float64 to int64 (height)
		}

		if req.RequestURI == "/" { // nolint
			r := struct {
				Method string        `json:"method"`
				Params []interface{} `json:"params"`
			}{}
			_ = json.NewDecoder(req.Body).Decode(&r)

			switch r.Method {
			case "getblockchaininfo":
				httpTestStringHandler(c, rw, regtestBlockchainInfoResponse)
			case "getblockhash":
				height := getIntParam(r.Params, 0)
				if height == 182 {
					httpTestHandler(c, rw, "../../../../test/fixtures/btc/blockhash.json")
				} else {
					c.Fatalf("unexpected rpc call params for method %s %+v", r.Method, r.Params)
				}
			case "getblockcount":
				if common.CurrentChainNetwork.SoftEquals(common.MainNet) {
					httpTestStringHandler(c, rw, `{"result": 2730000, "error": null, "id": 3}`)
				} else {
					httpTestStringHandler(c, rw, `{"result": 186, "error": null, "id": 3}`)
				}
			case "getrawmempool":
				// Default to an empty mempool for unit tests.
				httpTestStringHandler(c, rw, `{"result": [], "error": null, "id": 3}`)
			case "getrawmemo":
				memo := ""
				if len(r.Params) > 0 {
					if txid, ok := r.Params[0].(string); ok && len(txid) == 64 {
						memo = "OUT:" + strings.ToUpper(txid)
					}
				}
				httpTestStringHandler(c, rw, fmt.Sprintf(`{"result": %q, "error": null, "id": 3}`, memo))
			case "sendrawtransaction":
				if sendRawTxOverride != nil {
					rawHex, _ := r.Params[0].(string)
					result, overrideErr := sendRawTxOverride(rawHex)
					if overrideErr != nil {
						errResp := rpcErrorResponse{code: -1, message: overrideErr.Error()}
						if typed, ok := overrideErr.(rpcErrorResponse); ok {
							errResp = typed
						}
						rw.WriteHeader(500)
						_ = json.NewEncoder(rw).Encode(map[string]interface{}{
							"result": nil,
							"error": map[string]interface{}{
								"code":    errResp.code,
								"message": errResp.message,
							},
							"id": 1,
						})
					} else {
						httpTestStringHandler(c, rw, fmt.Sprintf(`{"result": "%s","error": null,"id": 1}`, result))
					}
					return
				}
				payloadHex, ok := r.Params[0].(string)
				c.Assert(ok, Equals, true)
				payload, decodeErr := hex.DecodeString(payloadHex)
				if decodeErr == nil {
					var txID string
					txID, decodeErr = zec.TxidFromRaw(payload)
					if decodeErr == nil {
						httpTestStringHandler(c, rw, fmt.Sprintf(`{"result":%q,"error":null,"id":3}`, txID))
						return
					}
				}
				httpTestStringHandler(c, rw, `{"result":null,"error":{"code":-22,"message":"TX decode failed"},"id":3}`)
			case "getblock":
				if r.Params[0] == "000000008de7a25f64f9780b6c894016d2c63716a89f7c9e704ebb7e8377a0c8" { // height 182
					httpTestHandler(c, rw, "../../../../test/fixtures/zcash/block.json")
				}
			case "getrawtransaction":
				switch r.Params[0] {
				case "e0f77e8fb935ed8046aeacc1a9d3e524a0fc99734a62badd128c1af1c643cfe2",
					"1e51b1c68520804a64e96e4d6614d141e1e68bd2eeaeb20a2e887c7f189c9116",
					"d6c0eebf004bce52273d94c4031f6a7c41835dd457af36015ba33f69b9636192": // (self-change tracking)
					httpTestHandler(c, rw, "../../../../test/fixtures/zcash/tx-e0f7.json")
				case "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9":
					httpTestHandler(c, rw, "../../../../test/fixtures/zcash/tx-eaa3.json")
				case "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa":
					httpTestHandler(c, rw, "../../../../test/fixtures/zcash/tx-bare-multisig.json")
				// Added for sapling real tx fixture dependencies
				case "2f6cf0fd7b084a93ead60ee982d482d0ab53b5f0656aa971d6468dcebf0f009d":
					httpTestHandler(c, rw, "../../../../test/fixtures/zcash/tx-2f6c.json")
				case "1cb7e858e34379ef816ad094909f014a5123a67b1fdd2eae67e26cfb0bb06d31":
					httpTestHandler(c, rw, "../../../../test/fixtures/zcash/tx-1cb7.json")
				default:
					httpTestStringHandler(c, rw, `{"result":null,"error":{"code":-5,"message":"No such mempool or main chain transaction"},"id":3}`)
				}
			case "decoderawtransaction":
				switch r.Params[0] {
				case "050000800a27a726f04dec4d0000000000000000022ee093d5edb298fa2134117e96da929738c44bdfe4aab3ecbcc139fb1f43572a010000006b483045022100bb63bab95e43cf4394b235aef557de485dc9a0dff6a429a88d93b43f09f96a1302204bf633e9c9ff3873ea8a835713d4999a9977c35d077bea8fa5c76bf6b170adb001210390fe79d1719ab60369c9e710739aefb9d7db411733aa711b467b60232f47d81fffffffffd9cff0f746eae15e3f59eb448f1e0d95785ce7f213a26922ba5168407970a3ea000000006a473044022072e1ed84f04d70da5ca23a7cd3b2258975735ad82fc2e0ec2f16849c97433ece022066940bce5f164ee2f2a8488313f51103989f6c94fd819bbb93c91b3d36a53bb001210390fe79d1719ab60369c9e710739aefb9d7db411733aa711b467b60232f47d81fffffffff0364000000000000001976a9148beeab42389192446176efebc352684fc6a095fa88acf4be6d83010000001976a91422db56f1d0f603ca56d85c2cb7b65d18c2802d1488ac0000000000000000466a444f55543a34443931414441464136393736354537383035423546463246334130424131444245363945333741314346434432304334384239394335323841413345453837000000":
					httpTestStringHandler(c, rw, `{"result": {"txid": "92fa8e7f1b11a8ee41bdf8ba3ebde1377e9109208a777a8942c89f91d7a1170e"},"error": null,"id": 3}`)
				case "050000800a27a726f04dec4d0000000000000000022ee093d5edb298fa2134117e96da929738c44bdfe4aab3ecbcc139fb1f43572a010000006b483045022100fbd3c3ebee01816ef5732656fab9ee36af81d1907eb47a3e737fe5a29e7b5878022074d4da948c640f513fc11987c0dfea23e80109e29a11d6315e58c03913455a1f01210390fe79d1719ab60369c9e710739aefb9d7db411733aa711b467b60232f47d81fffffffffd9cff0f746eae15e3f59eb448f1e0d95785ce7f213a26922ba5168407970a3ea000000006a4730440220598af6e6ae2b4d15885ee43b9fbf0311ca4430120babcc4bc3df3ae25ae187d702203f7195e3d93e873587940123d728851936cd2d36e8a24d7009c3328886a367a801210390fe79d1719ab60369c9e710739aefb9d7db411733aa711b467b60232f47d81fffffffff0364000000000000001976a914e1d352d21f78478ff14ba9fe1bb4964019c45b3588acf4be6d83010000001976a91422db56f1d0f603ca56d85c2cb7b65d18c2802d1488ac0000000000000000466a444f55543a34443931414441464136393736354537383035423546463246334130424131444245363945333741314346434432304334384239394335323841413345453837000000":
					httpTestStringHandler(c, rw, `{"result": {"txid": "19ecb5d387981aaf5a6d3eca6909b647b10583145f8b313e4e0a81309aa16fee"},"error": null,"id": 3}`)
				default:
					c.Fatalf("unexpected rpc call params for method %s %+v", r.Method, r.Params)
				}
			case "getaddressbalance":
				httpTestHandler(c, rw, "../../../../test/fixtures/zcash/balance.json")
			case "getaddressutxos":
				var requestData struct {
					Addresses []string `json:"addresses"`
					ChainInfo bool     `json:"chainInfo"`
				}
				jsonData, err := json.Marshal(r.Params[0])
				if err == nil {
					err = json.Unmarshal(jsonData, &requestData)
				}
				if err != nil {
					httpTestHandler(c, rw, "../../../../test/fixtures/zcash/utxos.json")
				} else {
					switch requestData.Addresses[0] {
					case "tmLqsSEy6cDjcTnRUd3ENKu1wWAckuiVUFx":
						httpTestHandler(c, rw, "../../../../test/fixtures/zcash/utxos-fx.json")
					case "tmAYgqddmQhUY6GnbUmCMyRwC7HcVnVZgWU":
						httpTestHandler(c, rw, "../../../../test/fixtures/zcash/utxos-wu.json")
					case "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN":
						httpTestHandler(c, rw, "../../../../test/fixtures/zcash/utxos-gn.json")
					default:
						httpTestHandler(c, rw, "../../../../test/fixtures/zcash/utxos.json")
					}
				}
			case "generate":
				httpTestStringHandler(c, rw, `{"result": ["0e32bdebf0e4ecdeb3edb88767cb09193b54e2c2307f77eb2fe0211c47d1deae"],"error": null,"id": 3}`)
			default:
				c.Fatalf("unexpected rpc call params for method %s %+v", r.Method, r.Params)
			}
		}
	}))
}

func (s *ZcashSuite) getTestSnapshotWallet(c *C, ndx int) (_addr string, _privKeyBytes, _pubKeyBytes []byte) {
	w := testSnapshotWallets[ndx]
	wif, err := btcutil.DecodeWIF(w.privKeyWIF)
	c.Assert(err, IsNil)
	privKeyBytes := wif.PrivKey.Serialize()
	pubKey := btcec.PublicKey(wif.PrivKey.PublicKey)
	pubKeyBytes := pubKey.SerializeCompressed()
	return w.addr, privKeyBytes, pubKeyBytes
}

func (s *ZcashSuite) updateClientKeys(c *C, privKeyBytes []byte) {
	var err error
	pkey, pubkey := btcec.PrivKeyFromBytes(btcec.S256(), privKeyBytes)
	// pkey, pubkey := btcec.PrivKeyFromBytes(privKeyBytes)
	s.client.ksWrapper, err = NewKeySignWrapper(pkey, s.client.ksWrapper.tssKeyManager)
	c.Assert(err, IsNil)
	// Convert btcec.PublicKey to Cosmos SDK secp256k1.PubKey
	cosmosPubKey := &secp256k1.PubKey{Key: pubkey.SerializeCompressed()}
	// Convert to Bech32 string
	bech32PubKey, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeAccPub, cosmosPubKey)
	c.Assert(err, IsNil)
	s.client.nodePubKey, err = common.NewPubKey(bech32PubKey)
	c.Assert(err, IsNil)
	s.client.nodeAddress, err = s.client.nodePubKey.GetAddress(common.ZECChain)
	c.Assert(err, IsNil)
}

func (s *ZcashSuite) selectWallet(c *C, i int) {
	_, privKeyBytes, _ := s.getTestSnapshotWallet(c, i)
	s.updateClientKeys(c, privKeyBytes)
}

func (s *ZcashSuite) setRandomClientKeys(c *C) {
	secret := make([]byte, 32)
	_, err := rand.Read(secret)
	c.Assert(err, IsNil)
	// Generate the private key using the secret
	privKeyHex := getPrivKeyHexFromSecret(secret)
	privKeyBytes, err := hex.DecodeString(privKeyHex)
	c.Assert(err, IsNil)
	s.updateClientKeys(c, privKeyBytes)
}

func (s *ZcashSuite) mustGetDefaultVaultAddress(c *C) string {
	var (
		pk  common.PubKey
		err error
	)
	if common.CurrentChainNetwork == common.MainNet {
		pk, err = common.NewPubKey(mainnetVaultPubKeyStr)
	} else {
		pk, err = common.NewPubKey(testnetVaultPubKeyStr)
	}
	c.Assert(err, IsNil)
	addr, err := pk.GetAddress(s.client.GetChain())
	c.Assert(err, IsNil)
	return addr.String()
}

var m *metrics.Metrics

func GetMetricForTest(c *C) *metrics.Metrics {
	if m == nil {
		var err error
		m, err = metrics.NewMetrics(config.BifrostMetricsConfiguration{
			Enabled:      false,
			ListenPort:   9000,
			ReadTimeout:  time.Second / 10,
			WriteTimeout: time.Second / 10,
			Chains:       common.Chains{common.ZECChain},
		})
		c.Assert(m, NotNil)
		c.Assert(err, IsNil)
	}
	return m
}

func (s *ZcashSuite) TestZecToZats(c *C) {
	res, err := zec.ZecToUint(19.91065289999999877)
	c.Assert(err, IsNil)
	c.Assert(res.String(), Equals, "1991065290")
}

func (s *ZcashSuite) TestClientCreated(c *C) {
	c.Assert(s.client, NotNil)
	err := zec.ValidateAddress(s.client.nodeAddress.String(), s.client.getChainCfg().Net, common.LatestVersion)
	c.Assert(err, IsNil)
}

func (s *ZcashSuite) TestGetBlock(c *C) {
	block, err := s.client.getBlock(182)
	c.Assert(err, IsNil)
	c.Assert(block.Hash, Equals, "07c7c32a978e9d697fc84b8a2fe8c90d0ab432761a043021fff3eec0851b665b")
	c.Assert(block.Tx, HasLen, 3)
	c.Assert(block.Tx[0].Txid, Equals, "f2e8e3a4163d93265210f03b6e64af4c33417d32af7af7421c8104c6a73dc609")
	c.Assert(block.Tx[1].Txid, Equals, "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9")
}

func (s *ZcashSuite) TestFetchTxs(c *C) {
	var vaultPubKey common.PubKey
	var err error
	if common.CurrentChainNetwork == common.MainNet {
		vaultPubKey, err = common.NewPubKey("mayapub1addwnpepqw0anseu8gqs52equc5phn980d78p2c8q7t2pwl92eg4lflr92hmu9xl2za") // from PubKeys-Mainnet.json
	} else {
		vaultPubKey, err = common.NewPubKey("tmayapub1addwnpepqflvfv08t6qt95lmttd6wpf3ss8wx63e9vf6fvyuj2yy6nnyna5769e5dlr") // from PubKeys.json
	}
	c.Assert(err, IsNil, Commentf(vaultPubKey.String()))
	vaultAddress, err := vaultPubKey.GetAddress(s.client.GetChain())
	c.Assert(err, IsNil)
	vaultAddressString := vaultAddress.String()

	txs, err := s.client.FetchTxs(182, 182)
	c.Assert(err, IsNil)
	c.Assert(txs.Chain, Equals, common.ZECChain)
	c.Assert(txs.Count, Equals, "1")
	c.Assert(txs.TxArray, HasLen, 1)
	c.Assert(txs.TxArray[0].BlockHeight, Equals, int64(182))
	c.Assert(txs.TxArray[0].Tx, Equals, "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9")
	c.Assert(txs.TxArray[0].Sender, Equals, "tmLqsSEy6cDjcTnRUd3ENKu1wWAckuiVUFx")
	c.Assert(txs.TxArray[0].To, Equals, vaultAddressString) // node
	c.Assert(txs.TxArray[0].Coins.Equals(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(1500000000))}), Equals, true)
	c.Assert(txs.TxArray[0].Gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(1000000))}), Equals, true)
}

func (s *ZcashSuite) TestGetSender(c *C) {
	tx := rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9",
				Vout: 0,
			},
		},
	}
	sender, err := s.client.getSender(&tx)
	c.Assert(err, IsNil)
	c.Assert(sender, Equals, testSnapshotWallets[0].addr) // "tmCtf4gJ8eb8mXh7hBk6DVW2byu41wPo1GN"

	tx.Vin[0].Vout = 1
	sender, err = s.client.getSender(&tx)
	c.Assert(err, IsNil)
	c.Assert(sender, Equals, testSnapshotWallets[1].addr) // "tmLqsSEy6cDjcTnRUd3ENKu1wWAckuiVUFx"

	// bare multisig sender utxo must be rejected, even when the RPC reports
	// legacy addresses for it, otherwise the first pubkey's owner is spoofed
	tx.Vin[0].Txid = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tx.Vin[0].Vout = 0
	sender, err = s.client.getSender(&tx)
	c.Assert(err, NotNil)
	// A resolvable-but-not-single-sig input is structurally not a vault input,
	// so it carries errSenderNotVault. The ignore path drops such a tx rather
	// than retrying, so an adversarial multisig spend cannot wedge the scanner.
	c.Assert(errors.Is(err, errSenderNotVault), Equals, true)
	c.Assert(strings.Contains(err.Error(), "sender utxo must be single-sig"), Equals, true)
	c.Assert(sender, Equals, "")
}

func (s *ZcashSuite) TestGetMemo(c *C) {
	tx := rpc.TxVerbose{
		Vout: []rpc.Vout{
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:       "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Hex:       "",
					ReqSigs:   0,
					Type:      "nulldata",
					Addresses: nil,
				},
			},
		},
	}
	memo, err := s.client.getMemo(&tx, -1, false) // height not used for transparent memos
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "thorchain:consolidate")

	tx = rpc.TxVerbose{
		Vout: []rpc.Vout{
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 737761703a6574682e3078633534633135313236393646334541373935366264396144343130383138654563414443466666663a30786335346331353132363936463345413739353662643961443431",
					Type: "nulldata",
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 30383138654563414443466666663a3130303030303030303030",
					Type: "nulldata",
				},
			},
		},
	}
	memo, err = s.client.getMemo(&tx, -1, false)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "swap:eth.0xc54c1512696F3EA7956bd9aD410818eEcADCFfff:0xc54c1512696F3EA7956bd9aD410818eEcADCFfff:10000000000")

	tx = rpc.TxVerbose{
		Vout: []rpc.Vout{},
	}
	memo, err = s.client.getMemo(&tx, -1, false)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "")
}

func mustHexDecode(c *C, s string) []byte {
	bytes, err := hex.DecodeString(s)
	if err != nil {
		c.Assert(err, IsNil)
	}
	return bytes
}

func mustMaxGasForInputs(c *C, inCount uint64) uint64 {
	fee, err := getMaxGasForInputs(inCount, zec.Zip317Original)
	c.Assert(err, IsNil)
	return fee
}

func (s *ZcashSuite) TestExtractShieldedMemoSaplingSuccess(c *C) {
	restoreDecrypt := stubDecryptors(
		func(txBytes, ivk []byte, height uint32, network zec.Network) (string, error) {
			c.Assert(len(txBytes) > 0, Equals, true)
			c.Assert(len(ivk) > 0, Equals, true)
			c.Assert(height, Equals, uint32(101))
			return "  inbound swap  ", nil
		},
		func([]byte, []byte, uint32, zec.Network) (string, error) {
			c.Fatal("orchard decrypt should not be attempted when sapling succeeds")
			return "", nil
		},
	)
	defer restoreDecrypt()

	restoreBridge := s.withShieldedMimir(map[string]int64{
		constants.ZECShieldedMemoEnabled.String():         1,
		constants.ZECMaxTrialDecryptionsPerBlock.String(): 5,
	})
	defer restoreBridge()

	s.client.shieldedMemoEnabled = true
	s.client.shieldedSaplingIVKBytes = mustHexDecode(c, "abcd")
	s.client.shieldedOrchardIVKBytes = mustHexDecode(c, "1234")
	s.client.shieldedTrialsThisBlock = 0
	s.client.lastShieldedTrialHeight = 0

	tx := rpc.TxVerbose{
		Hex: "deadbeef",
		VShieldedOutput: []interface{}{
			map[string]interface{}{"dummy": true},
		},
	}

	memo, err := s.client.extractShieldedMemo(&tx, 101)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "inbound swap")
	c.Assert(s.client.shieldedTrialsThisBlock, Equals, int64(1))
}

func (s *ZcashSuite) TestExtractShieldedMemoSaplingFallback(c *C) {
	var calls []string

	restoreDecrypt := stubDecryptors(
		func(txBytes, ivk []byte, height uint32, network zec.Network) (string, error) {
			calls = append(calls, "sapling")
			c.Assert(len(txBytes) > 0, Equals, true)
			c.Assert(len(ivk) > 0, Equals, true)
			c.Assert(height, Equals, uint32(202))
			return "  memo-from-sapling  ", nil
		},
		func(txBytes, ivk []byte, height uint32, network zec.Network) (string, error) {
			calls = append(calls, "orchard")
			c.Assert(len(txBytes) > 0, Equals, true)
			c.Assert(len(ivk) > 0, Equals, true)
			c.Assert(height, Equals, uint32(202))
			return "", nil
		},
	)
	defer restoreDecrypt()

	restoreBridge := s.withShieldedMimir(map[string]int64{
		constants.ZECShieldedMemoEnabled.String():         1,
		constants.ZECMaxTrialDecryptionsPerBlock.String(): 5,
	})
	defer restoreBridge()

	s.client.shieldedMemoEnabled = true
	s.client.shieldedSaplingIVKBytes = mustHexDecode(c, "abcd")
	s.client.shieldedOrchardIVKBytes = mustHexDecode(c, "d00d")
	s.client.shieldedTrialsThisBlock = 0
	s.client.lastShieldedTrialHeight = 0

	tx := rpc.TxVerbose{
		Hex: "ffee",
		VShieldedOutput: []interface{}{
			map[string]interface{}{"note": "sapling"},
		},
		Orchard: json.RawMessage(`{"actions":[{}]}`),
	}

	memo, err := s.client.extractShieldedMemo(&tx, 202)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "memo-from-sapling")
	c.Assert(calls, DeepEquals, []string{"orchard", "sapling"})
	// The budget is charged once per TRANSACTION, so both the Orchard and
	// Sapling attempts for this tx ride on a single reservation.
	c.Assert(s.client.shieldedTrialsThisBlock, Equals, int64(1))
}

func (s *ZcashSuite) TestExtractShieldedMemoTrialLimit(c *C) {
	var saplingCalls int

	restoreDecrypt := stubDecryptors(
		func([]byte, []byte, uint32, zec.Network) (string, error) {
			saplingCalls++
			return "memo-from-first-attempt", nil
		},
		func([]byte, []byte, uint32, zec.Network) (string, error) {
			c.Fatal("orchard decrypt should not run when sapling already succeeded")
			return "", nil
		},
	)
	defer restoreDecrypt()

	restoreBridge := s.withShieldedMimir(map[string]int64{
		constants.ZECShieldedMemoEnabled.String():         1,
		constants.ZECMaxTrialDecryptionsPerBlock.String(): 1,
	})
	defer restoreBridge()

	s.client.shieldedMemoEnabled = true
	s.client.shieldedSaplingIVKBytes = mustHexDecode(c, "cafe")
	s.client.shieldedOrchardIVKBytes = mustHexDecode(c, "babe")
	s.client.shieldedTrialsThisBlock = 0
	s.client.lastShieldedTrialHeight = 0

	tx := rpc.TxVerbose{
		Hex: "00ff",
		VShieldedOutput: []interface{}{
			map[string]interface{}{"note": "sapling"},
		},
	}

	memo, err := s.client.extractShieldedMemo(&tx, 303)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "memo-from-first-attempt")
	c.Assert(saplingCalls, Equals, 1)
	c.Assert(s.client.shieldedTrialsThisBlock, Equals, int64(1))

	// Re-reading the same completed tx is free, even with an exhausted budget.
	memo, err = s.client.extractShieldedMemo(&tx, 303)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "memo-from-first-attempt")
	c.Assert(saplingCalls, Equals, 1)
	// A new transaction still has to wait for the next scanner retry.
	tx.Txid = "second"
	memo, err = s.client.extractShieldedMemo(&tx, 303)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, errShieldedTrialLimitExhausted), Equals, true)
	c.Assert(memo, Equals, "")
	c.Assert(saplingCalls, Equals, 1)

	// And through getMemo — the path getTxIn uses — the exhaustion must
	// surface as an error (observation abstained), never as a memoless
	// success.
	_, err = s.client.getMemo(&tx, 303, false)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, errShieldedTrialLimitExhausted), Equals, true)
}

// TestFetchShieldedMemoConfigurationTrialFlagFromInboundAddress verifies the
// trial-decryption gate is taken from mayanode's resolved
// shielded_memo_config.trial_decryption_enabled and that a raw mimir value
// (which mayanode reports as -1 when unset) is never consulted directly.
func (s *ZcashSuite) TestFetchShieldedMemoConfigurationTrialFlagFromInboundAddress(c *C) {
	inbound := cloneInboundAddress(s.defaultShieldedInbound)
	inbound.ShieldedMemoConfig.TrialDecryptionEnabled = false
	// A raw mimir saying "enabled" must not override mayanode's resolved flag.
	restore := s.withShieldedBridgeOverrides(inbound, map[string]int64{
		constants.ZECShieldedMemoTrialDecryption.String(): 1,
		constants.ZECMaxTrialDecryptionsPerBlock.String(): 10,
	})
	defer restore()

	c.Assert(s.client.fetchShieldedMemoConfiguration(), IsNil)
	c.Assert(s.client.shieldedMemoEnabled, Equals, true)
	c.Assert(s.client.shieldedMemoTrialEnabled, Equals, false)

	inbound.ShieldedMemoConfig.TrialDecryptionEnabled = true
	// A raw mimir saying "disabled" must not override mayanode's resolved flag.
	restore2 := s.withShieldedBridgeOverrides(inbound, map[string]int64{
		constants.ZECShieldedMemoTrialDecryption.String(): 0,
		constants.ZECMaxTrialDecryptionsPerBlock.String(): 10,
	})
	defer restore2()

	c.Assert(s.client.fetchShieldedMemoConfiguration(), IsNil)
	c.Assert(s.client.shieldedMemoTrialEnabled, Equals, true)
}

func (s *ZcashSuite) TestExtractShieldedMemoMissingIVK(c *C) {
	restoreDecrypt := stubDecryptors(
		func([]byte, []byte, uint32, zec.Network) (string, error) {
			c.Fatal("sapling decrypt should not be attempted without IVK")
			return "", nil
		},
		func([]byte, []byte, uint32, zec.Network) (string, error) {
			c.Fatal("orchard decrypt should not be attempted without IVK")
			return "", nil
		},
	)
	defer restoreDecrypt()

	inboundMissingIVK := cloneInboundAddress(s.defaultShieldedInbound)
	if inboundMissingIVK.ShieldedMemoConfig != nil {
		cfg := openapi.NewShieldedMemoConfig(true, true)
		if inboundMissingIVK.ShieldedMemoConfig.HasUnifiedAddress() {
			cfg.SetUnifiedAddress(inboundMissingIVK.ShieldedMemoConfig.GetUnifiedAddress())
		}
		inboundMissingIVK.SetShieldedMemoConfig(*cfg)
	}

	restoreBridge := s.withShieldedBridgeOverrides(inboundMissingIVK, map[string]int64{
		constants.ZECShieldedMemoEnabled.String():         1,
		constants.ZECMaxTrialDecryptionsPerBlock.String(): 2,
	})
	defer restoreBridge()

	s.client.shieldedMemoEnabled = true
	s.client.shieldedSaplingIVKBytes = nil
	s.client.shieldedOrchardIVKBytes = nil
	s.client.shieldedTrialsThisBlock = 0
	s.client.lastShieldedTrialHeight = 0

	tx := rpc.TxVerbose{
		Hex: "bead",
		VShieldedOutput: []interface{}{
			map[string]interface{}{},
		},
		Orchard: json.RawMessage(`[{"dummy":0}]`),
	}

	// missing IVK - should return error
	memo, err := s.client.extractShieldedMemo(&tx, 404)
	c.Assert(err, NotNil)
	c.Assert(memo, Equals, "")
	c.Assert(strings.Contains(
		err.Error(),
		"fail to refresh shielded memo configuration: fail to derive IVKs from UIVK in shielded_memo_config: incomplete configuration of inbound shielded_memo_config for ZEC, shieldedMemoUA"),
		Equals, true,
	)
}

func (s *ZcashSuite) TestGetMemoShieldedFallback(c *C) {
	restoreDecrypt := stubDecryptors(
		func([]byte, []byte, uint32, zec.Network) (string, error) {
			return "  shielded memo  ", nil
		},
		func([]byte, []byte, uint32, zec.Network) (string, error) {
			return "", nil
		},
	)
	defer restoreDecrypt()

	restoreBridge := s.withShieldedMimir(map[string]int64{
		constants.ZECShieldedMemoEnabled.String():         1,
		constants.ZECMaxTrialDecryptionsPerBlock.String(): 3,
	})
	defer restoreBridge()

	s.client.shieldedMemoEnabled = true
	s.client.shieldedSaplingIVKBytes = mustHexDecode(c, "ffff")
	s.client.shieldedOrchardIVKBytes = mustHexDecode(c, "eeee")
	s.client.shieldedTrialsThisBlock = 0
	s.client.lastShieldedTrialHeight = 0

	tx := rpc.TxVerbose{
		Hex: "0102",
		VShieldedOutput: []interface{}{
			map[string]interface{}{"shielded": true},
		},
	}

	memo, err := s.client.getMemo(&tx, 505, false)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, "shielded memo")
}

func (s *ZcashSuite) TestExtractShieldedMemoRealSaplingTx(c *C) {
	network := s.client.getChainCfg().Net
	if network != zec.NetworkRegtest {
		c.Skip("shielded memo fixture only available for regtest network")
	}
	info, err := zec.DeriveInboundShieldedInfo("letter advice cage absurd amount doctor acoustic avoid letter advice cage above", network)
	c.Assert(err, IsNil)
	inbound := openapi.NewInboundAddress(false)
	inbound.SetChain(common.ZECChain.String())
	cfg := openapi.NewShieldedMemoConfig(true, true)
	cfg.SetUnifiedAddress(info.Ua)
	cfg.SetUivk(info.Uivk)
	inbound.ShieldedMemoConfig = cfg

	restoreBridge := s.withShieldedBridgeOverrides(inbound, map[string]int64{
		constants.ZECShieldedMemoEnabled.String():         1,
		constants.ZECMaxTrialDecryptionsPerBlock.String(): 10,
	})
	defer restoreBridge()

	s.client.shieldedMemoEnabled = false
	s.client.shieldedMemoUA = ""
	s.client.shieldedUIVK = ""
	s.client.shieldedSaplingIVKBytes = nil
	s.client.shieldedOrchardIVKBytes = nil
	s.client.shieldedTrialsThisBlock = 0
	s.client.lastShieldedTrialHeight = 0

	mocknetSaplingMemo := "=:ETH.ETH:0x5ce8c5b69efb8710a20d87c3b1e73e15dc9a776f"
	fixture := "../../../../test/fixtures/zcash/mocknet_sapling_tx.hex"
	var mocknetSaplingTxHex []byte
	mocknetSaplingTxHex, err = os.ReadFile(fixture)
	if err != nil {
		c.Fatal(err)
	}

	tx := rpc.TxVerbose{
		Hex: string(mocknetSaplingTxHex),
		VShieldedOutput: []interface{}{
			map[string]interface{}{"note": true},
		},
	}

	memo, err := s.client.extractShieldedMemo(&tx, 0)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, mocknetSaplingMemo)
	c.Assert(s.client.shieldedMemoEnabled, Equals, true)
	c.Assert(s.client.shieldedSaplingIVKBytes, DeepEquals, mustHexDecode(c, info.SaplingIvk))
	c.Assert(s.client.shieldedOrchardIVKBytes, DeepEquals, mustHexDecode(c, info.OrchardIvk))
	c.Assert(s.client.shieldedTrialsThisBlock, Equals, int64(1))

	memo, err = s.client.getMemo(&tx, 0, false)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, mocknetSaplingMemo)
}

func (s *ZcashSuite) TestExtractShieldedMemoRealOrchardTx(c *C) {
	network := s.client.getChainCfg().Net
	info, err := zec.DeriveInboundShieldedInfo("letter advice cage absurd amount doctor acoustic avoid letter advice cage above", network)
	c.Assert(err, IsNil)
	inbound := openapi.NewInboundAddress(false)
	inbound.SetChain(common.ZECChain.String())
	cfg := openapi.NewShieldedMemoConfig(true, true)
	cfg.SetUnifiedAddress(info.Ua)
	cfg.SetUivk(info.Uivk)
	inbound.ShieldedMemoConfig = cfg

	restoreBridge := s.withShieldedBridgeOverrides(inbound, map[string]int64{
		constants.ZECShieldedMemoEnabled.String():         1,
		constants.ZECMaxTrialDecryptionsPerBlock.String(): 10,
	})
	defer restoreBridge()

	s.client.shieldedMemoEnabled = false
	s.client.shieldedMemoUA = ""
	s.client.shieldedUIVK = ""
	s.client.shieldedSaplingIVKBytes = nil
	s.client.shieldedOrchardIVKBytes = nil
	s.client.shieldedTrialsThisBlock = 0
	s.client.lastShieldedTrialHeight = 0

	mocknetOrchardMemo := "=:MAYA.CACAO:tmaya1p3pm60jxtqvr6zvlw97l2ef5rm6cn8nfru4xmq"
	fixture := "../../../../test/fixtures/zcash/mocknet_orchard_tx.hex"

	var mocknetOrchardTxHex []byte
	mocknetOrchardTxHex, err = os.ReadFile(fixture)
	if err != nil {
		c.Fatal(err)
	}
	tx := rpc.TxVerbose{
		Hex: string(mocknetOrchardTxHex),
		Orchard: json.RawMessage(`{
			"actions": [
				{}
			]
		}`),
	}

	memo, err := s.client.extractShieldedMemo(&tx, 0)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, mocknetOrchardMemo)
	c.Assert(s.client.shieldedMemoEnabled, Equals, true)
	c.Assert(s.client.shieldedSaplingIVKBytes, DeepEquals, mustHexDecode(c, info.SaplingIvk))
	c.Assert(s.client.shieldedOrchardIVKBytes, DeepEquals, mustHexDecode(c, info.OrchardIvk))
	c.Assert(s.client.shieldedTrialsThisBlock, Equals, int64(1))

	memo, err = s.client.getMemo(&tx, 0, false)
	c.Assert(err, IsNil)
	c.Assert(memo, Equals, mocknetOrchardMemo)
}

func (s *ZcashSuite) TestIgnoreTx(c *C) {
	var currentHeight int64 = 100

	// tx with LockTime later than current height, so should be ignored
	tx := rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 0.12345678,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:       "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
					Type:      "nulldata",
				},
			},
		},
		LockTime: uint32(currentHeight) + 1,
	}
	ignored, _, _ := s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// tx with LockTime equal to current height, so should not be ignored
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 0.12345678,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:       "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
					Type:      "nulldata",
				},
			},
		},
		LockTime: uint32(currentHeight),
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)

	// valid tx that will NOT be ignored
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 0.12345678,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:       "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
					Type:      "nulldata",
				},
			},
		},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)

	// invalid tx missing Vout
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []rpc.Vout{},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// invalid tx missing vout[0].Value == no coins
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 0,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// invalid tx missing vin[0].Txid means coinbase
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "",
				Vout: 0,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// invalid tx missing vin
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{},
		Vout: []rpc.Vout{
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// invalid tx > 10 vout with coins we only expect 10 max
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// valid tx == 2 vout with coins, 1 to vault, 1 with change back to user
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)

	// memo at first output should not ignore
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []rpc.Vout{
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
		},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)

	// memo in the middle , should not ignore
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
					},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
		},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)

	// invalid, no vin, tx == 2 vout with coins, 1 to vault, 1 with change back to user
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{},
		Vout: []rpc.Vout{
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// Fully Shielded Z-to-Z (Sapling) - should ignore
	tx = rpc.TxVerbose{
		Vin:  []rpc.Vin{},  // No transparent inputs
		Vout: []rpc.Vout{}, // No transparent outputs
		// Sapling fields are populated, indicating shielded activity.
		VShieldedSpend:  []interface{}{"some_spend_data"},
		VShieldedOutput: []interface{}{"some_output_data"},
		// Orchard and Sprout fields are empty/nil
		Orchard:    nil,
		Vjoinsplit: nil,
	}

	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	asgards, err := s.client.getAsgardAddresses()
	c.Assert(err, IsNil)
	c.Assert(len(asgards) > 0, Equals, true)
	asgard := asgards[0].String()

	// Unshielding Z-to-T (Orchard to Transparent) - no memo - should accept
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{}, // No transparent inputs
		Vout: []rpc.Vout{ // Has a transparent output
			{
				Value: 1.23,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{asgard},
				},
			},
		},
		// Sapling fields are empty
		VShieldedSpend:  []interface{}{},
		VShieldedOutput: []interface{}{},
		// The Orchard field contains a JSON object with an "actions" array,
		// which represents shielded inputs/outputs from the Orchard pool.
		Orchard: json.RawMessage(`{
			"actions": [
				{ "cv": "...", "nullifier": "...", "rk": "...", "proof": "..." }
			],
			"flags": "...",
			"valueBalance": "...",
			"anchor": "..."
		}`),
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)

	// Sprout Tx - should ignore
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Vout: 0,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						asgard,
					},
				},
			},
			{
				Value: 0.1234565,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{
						"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6",
					},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
		// The Vjoinsplit field is populated, which is unique to Sprout.
		Vjoinsplit: []interface{}{"some_joinsplit_data"},
		// All other shielded fields are empty.
		VShieldedSpend:  nil,
		VShieldedOutput: nil,
		Orchard:         nil,
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// Sapling-to-Transparent (Z-to-T) Deposit to Asgard & has memo - should accept
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{}, // No transparent inputs
		Vout: []rpc.Vout{
			{
				Value: 10.123,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{asgard},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Type: "nulldata",
					Asm:  "OP_RETURN 6d656d6f...",
				},
			},
		},
		// Sapling spend data is present.
		VShieldedSpend: []interface{}{"some_sapling_spend_data"},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)

	// Orchard-to-Transparent (Z-to-T) Deposit to Asgard & has memo - should accept
	tx = rpc.TxVerbose{
		Txid: "txid_orchard_to_asgard",
		Vin:  []rpc.Vin{},
		Vout: []rpc.Vout{
			{
				Value: 5.0,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{asgard},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Type: "nulldata",
					Asm:  "OP_RETURN 6d656d6f...",
				},
			},
		},
		// Orchard field is populated with actions, indicating a shielded component.
		Orchard: json.RawMessage(`{"actions": [{"cv": "..."}]}`),
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)

	// Fully Shielded Z-to-Z Transaction (Sapling or Orchard) - should ignore
	tx = rpc.TxVerbose{
		Txid:            "txid_fully_shielded_z2z",
		Vin:             []rpc.Vin{},
		Vout:            []rpc.Vout{}, // Crucially, there are no transparent outputs.
		VShieldedSpend:  []interface{}{"some_spend_data"},
		VShieldedOutput: []interface{}{"some_shielded_output_data"},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// Shielded-to-Transparent (Z-to-T) to an External Address - should ignore
	tx = rpc.TxVerbose{
		Txid: "txid_unshield_to_external",
		Vin:  []rpc.Vin{},
		Vout: []rpc.Vout{
			{
				Value: 2.5,
				ScriptPubKey: rpc.ScriptPubKey{
					// This is a regular user address, not a vault.
					Addresses: []string{"t1_some_external_address"},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Type: "nulldata",
					Asm:  "OP_RETURN 6d656d6f...",
				},
			},
		},
		VShieldedSpend: []interface{}{"some_spend_data"},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, true)

	// expect: accepted; memo parsed as consolidate; getOutput(consolidate=true) allows receiver==sender
	tx = rpc.TxVerbose{
		Txid: "tx-consolidate",
		Vin: []rpc.Vin{
			{Txid: "prevtx-asgard", Vout: 0},
		},
		Vout: []rpc.Vout{
			{ // self to Asgard
				Value:        5.0,
				ScriptPubKey: rpc.ScriptPubKey{Addresses: []string{asgard}},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	ignored, _, _ = s.client.ignoreTx(&tx, currentHeight)
	c.Assert(ignored, Equals, false)
}

func (s *ZcashSuite) TestGetGas(c *C) {
	// vin[0] returns value 0.05020000
	tx := rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9",
				Vout: 0,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 0.01234567,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"XuhjXrjKBJumufDkPFP9heunnMrgXoHoqx"},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm: "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
				},
			},
		},
	}
	gas, err := s.client.getGas(&tx, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(1498765433))}), Equals, true)

	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9",
				Vout: 0,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 0.00195384,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				Value: 0.00496556,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm: "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
				},
			},
		},
	}
	gas, err = s.client.getGas(&tx, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(1499308060))}), Equals, true)

	// Transparent + Sapling value balance
	// vin[0] = 15.0 ZEC (from fixture tx-eaa3.json)
	// vout sum = 0.01234567 ZEC
	// sapling valueBalanceZat = -200_000_000 (2.0 ZEC moving into the shielded pool)
	// fee = 1_500_000_000 - 1_234_567 - 200_000_000 = 1_298_765_433 zats
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{Txid: "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9", Vout: 0},
		},
		Vout: []rpc.Vout{
			{Value: 0.01234567, ScriptPubKey: rpc.ScriptPubKey{Addresses: []string{"XuhjXrjKBJumufDkPFP9heunnMrgXoHoqx"}}},
			{ScriptPubKey: rpc.ScriptPubKey{Asm: "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465"}},
		},
		ValueBalanceZat: -200_000_000,
	}
	gas, err = s.client.getGas(&tx, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(1_298_765_433))}), Equals, true)

	// Transparent + Orchard value balance
	// orchard valueBalanceZat = -300_000_000 (3.0 ZEC moving into the shielded pool)
	// fee = 1_500_000_000 - 1_234_567 - 300_000_000 = 1_198_765_433 zats
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{Txid: "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9", Vout: 0},
		},
		Vout: []rpc.Vout{
			{Value: 0.01234567, ScriptPubKey: rpc.ScriptPubKey{Addresses: []string{"XuhjXrjKBJumufDkPFP9heunnMrgXoHoqx"}}},
			{ScriptPubKey: rpc.ScriptPubKey{Asm: "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465"}},
		},
		Orchard: json.RawMessage(`{"actions":[{}],"valueBalanceZat":-300000000}`),
	}
	gas, err = s.client.getGas(&tx, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(1_198_765_433))}), Equals, true)

	// Transparent + Sapling + Orchard value balances
	// sapling = -200_000_000, orchard = -300_000_000 (both entering the shielded pools)
	// fee = 1_500_000_000 - 1_234_567 - 500_000_000 = 998_765_433 zats
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{Txid: "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9", Vout: 0},
		},
		Vout: []rpc.Vout{
			{Value: 0.01234567, ScriptPubKey: rpc.ScriptPubKey{Addresses: []string{"XuhjXrjKBJumufDkPFP9heunnMrgXoHoqx"}}},
			{ScriptPubKey: rpc.ScriptPubKey{Asm: "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465"}},
		},
		ValueBalanceZat: -200_000_000,
		Orchard:         json.RawMessage(`{"actions":[{}],"valueBalanceZat":-300000000}`),
	}
	gas, err = s.client.getGas(&tx, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(998_765_433))}), Equals, true)

	// Zero-fee shielded fallback should scale with the observed transparent input count.
	// Two 15 ZEC vins fully consumed by the Orchard pool leaves nothing for a fee, so
	// the ZIP-317 estimate takes over.
	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{Txid: "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9", Vout: 0},
			{Txid: "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9", Vout: 0},
		},
		Orchard: json.RawMessage(`{"actions":[{}],"valueBalanceZat":-3000000000}`),
	}
	gas, err = s.client.getGas(&tx, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(mustMaxGasForInputs(c, 2)))}), Equals, true)
}

// TestGetGas_RealFixtures verifies getGas against real-world decoded transactions
// captured from public explorers, using fixtures placed under test/fixtures/zcash.
func (s *ZcashSuite) TestGetGas_RealFixtures(c *C) {
	// Orchard-only example (no transparent inputs)
	// real tx:
	// https://api.blockchair.com/zcash/raw/transaction/8f41c0bccd08abd9b086a6a1c26ee0a062492a08db89122f4b4c298957cef2a3
	{
		fp := "../../../../test/fixtures/zcash/tx-orchard-real.json"
		fx, err := os.ReadFile(fp)
		c.Assert(err, IsNil)
		var tx rpc.TxVerbose
		c.Assert(json.Unmarshal(fx, &tx), IsNil)
		c.Assert(tx.HasOrchard(), Equals, true)
		gas, err := s.client.getGas(&tx, s.testVersion(c))
		c.Assert(err, IsNil)
		// Expected amount in zats:
		// Inputs: 0 zats
		// Outputs: sum(vout) = 3.75309760 ZEC => 375_309_760 zats
		// orchard.valueBalanceZat = +375_324_760 zats (leaving the Orchard pool)
		// fee = 0 - 375_309_760 + 375_324_760 = 15_000 zats
		c.Assert(gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(15_000))}), Equals, true)
	}

	// Sapling-only unshielding example (no transparent inputs)
	// real tx:
	// https://api.blockchair.com/zcash/raw/transaction/38f3a4a1191e392032363bdb5556b15e1bab7fd5a541cdffcfde91a12a6df0bc
	{
		fp := "../../../../test/fixtures/zcash/tx-sapling-real.json"
		fx, err := os.ReadFile(fp)
		c.Assert(err, IsNil)
		var tx rpc.TxVerbose
		c.Assert(json.Unmarshal(fx, &tx), IsNil)
		c.Assert(tx.HasSapling(), Equals, true)
		c.Assert(tx.HasOrchard(), Equals, false)
		c.Assert(tx.HasIronwood(), Equals, false)
		gas, err := s.client.getGas(&tx, s.testVersion(c))
		c.Assert(err, IsNil)

		// Expected amount in zats:
		// Inputs: 0 zats
		// Outputs: sum(vout) = 8.75957626 ZEC => 875_957_626 zats
		// Sapling valueBalanceZat = +875_972_626 zats (leaving the Sapling pool)
		// fee = 0 - 875_957_626 + 875_972_626 = 15_000 zats
		expected := cosmos.NewUint(15_000)
		c.Assert(gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, expected)}), Equals, true)
	}

	// Ironwood-only unshielding example (NU6.3 / ZIP 2006, tx version 6)
	// real tx:
	// https://api.blockchair.com/zcash/raw/transaction/730d0c32dd48ae05eb26327fc3e4d04975067c0241bc67164c750880cf8823c8
	{
		fp := "../../../../test/fixtures/zcash/tx-ironwood-real.json"
		fx, err := os.ReadFile(fp)
		c.Assert(err, IsNil)
		var tx rpc.TxVerbose
		c.Assert(json.Unmarshal(fx, &tx), IsNil)
		c.Assert(tx.HasIronwood(), Equals, true)
		c.Assert(tx.HasOrchard(), Equals, false)
		c.Assert(tx.HasSapling(), Equals, false)
		gas, err := s.client.getGas(&tx, s.testVersion(c))
		c.Assert(err, IsNil)

		// Expected amount in zats:
		// Inputs: 0 zats
		// Outputs: sum(vout) = 0.068 ZEC => 6_800_000 zats
		// ironwood.valueBalanceZat = +6_815_000 zats (leaving the Ironwood pool)
		// fee = 0 - 6_800_000 + 6_815_000 = 15_000 zats
		c.Assert(gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(15_000))}), Equals, true)
	}
}

func (s *ZcashSuite) TestGetChain(c *C) {
	chain := s.client.GetChain()
	c.Assert(chain, Equals, common.ZECChain)
}

func (s *ZcashSuite) TestOnObservedTxIn(c *C) {
	pkey := types2.GetRandomPubKey()
	txIn := types.TxIn{
		Count: "1",
		Chain: common.ZECChain,
		TxArray: []*types.TxInItem{
			{
				BlockHeight: 1,
				Tx:          "31f8699ce9028e9cd37f8a6d58a79e614a96e3fdd0f58be5fc36d2d95484716f",
				Sender:      "bc1q2gjc0rnhy4nrxvuklk6ptwkcs9kcr59mcl2q9j",
				To:          "bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
				Coins: common.Coins{
					common.NewCoin(common.ZECAsset, cosmos.NewUint(123456789)),
				},
				Memo:                "MEMO",
				ObservedVaultPubKey: pkey,
			},
		},
	}
	blockMeta := utxo.NewBlockMeta("000000001ab8a8484eb89f04b87d90eb88e2cbb2829e84eb36b966dcb28af90b", 1, "00000000ffa57c95f4f226f751114e9b24fdf8dbe2dbc02a860da9320bebd63e")
	c.Assert(s.client.temporalStorage.SaveBlockMeta(blockMeta.Height, blockMeta), IsNil)
	s.client.OnObservedTxIn(*txIn.TxArray[0], 1)
	blockMeta, err := s.client.temporalStorage.GetBlockMeta(1)
	c.Assert(err, IsNil)
	c.Assert(blockMeta, NotNil)

	txIn = types.TxIn{
		Count: "1",
		Chain: common.ZECChain,
		TxArray: []*types.TxInItem{
			{
				BlockHeight: 2,
				Tx:          "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Sender:      "bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
				To:          "bc1q2gjc0rnhy4nrxvuklk6ptwkcs9kcr59mcl2q9j",
				Coins: common.Coins{
					common.NewCoin(common.ZECAsset, cosmos.NewUint(123456)),
				},
				Memo:                "MEMO",
				ObservedVaultPubKey: pkey,
			},
		},
	}
	blockMeta = utxo.NewBlockMeta("000000001ab8a8484eb89f04b87d90eb88e2cbb2829e84eb36b966dcb28af90b", 2, "00000000ffa57c95f4f226f751114e9b24fdf8dbe2dbc02a860da9320bebd63e")
	c.Assert(s.client.temporalStorage.SaveBlockMeta(blockMeta.Height, blockMeta), IsNil)
	s.client.OnObservedTxIn(*txIn.TxArray[0], 2)
	blockMeta, err = s.client.temporalStorage.GetBlockMeta(2)
	c.Assert(err, IsNil)
	c.Assert(blockMeta, NotNil)

	txIn = types.TxIn{
		Count: "2",
		Chain: common.ZECChain,
		TxArray: []*types.TxInItem{
			{
				BlockHeight: 3,
				Tx:          "44ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Sender:      "bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
				To:          "bc1q2gjc0rnhy4nrxvuklk6ptwkcs9kcr59mcl2q9j",
				Coins: common.Coins{
					common.NewCoin(common.ZECAsset, cosmos.NewUint(12345678)),
				},
				Memo:                "MEMO",
				ObservedVaultPubKey: pkey,
			},
			{
				BlockHeight: 3,
				Tx:          "54ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Sender:      "bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
				To:          "bc1q2gjc0rnhy4nrxvuklk6ptwkcs9kcr59mcl2q9j",
				Coins: common.Coins{
					common.NewCoin(common.ZECAsset, cosmos.NewUint(123456)),
				},
				Memo:                "MEMO",
				ObservedVaultPubKey: pkey,
			},
		},
	}
	blockMeta = utxo.NewBlockMeta("000000001ab8a8484eb89f04b87d90eb88e2cbb2829e84eb36b966dcb28af90b", 3, "00000000ffa57c95f4f226f751114e9b24fdf8dbe2dbc02a860da9320bebd63e")
	c.Assert(s.client.temporalStorage.SaveBlockMeta(blockMeta.Height, blockMeta), IsNil)
	for _, item := range txIn.TxArray {
		s.client.OnObservedTxIn(*item, 3)
	}

	blockMeta, err = s.client.temporalStorage.GetBlockMeta(3)
	c.Assert(err, IsNil)
	c.Assert(blockMeta, NotNil)
}

func (s *ZcashSuite) TestGetOutput(c *C) {
	vaultAddressString := s.mustGetDefaultVaultAddress(c)

	tx := rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "5b0876dcc027d2f0c671fc250460ee388df39697c3ff082007b6ddd9cb9a7513",
				Vout: 1,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 0.00195384,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{vaultAddressString},
				},
			},
			{
				Value: 1.49655603,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835"},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	out, decInfo, err := s.client.getOutput(vaultAddressString, &tx, false, 0)
	c.Assert(err, IsNil)
	c.Assert(decInfo, IsNil)
	c.Assert(out.ScriptPubKey.Addresses[0], Equals, "tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835")
	c.Assert(out.Value, Equals, 1.49655603)

	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "5b0876dcc027d2f0c671fc250460ee388df39697c3ff082007b6ddd9cb9a7513",
				Vout: 1,
			},
		},
		Vout: []rpc.Vout{
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
			{
				Value: 0.00195384,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{vaultAddressString},
				},
			},
			{
				Value: 1.49655603,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835"},
				},
			},
		},
	}
	out, decInfo, err = s.client.getOutput(vaultAddressString, &tx, false, 0)
	c.Assert(err, IsNil)
	c.Assert(decInfo, IsNil)
	c.Assert(out.ScriptPubKey.Addresses[0], Equals, "tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835")
	c.Assert(out.Value, Equals, 1.49655603)

	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "5b0876dcc027d2f0c671fc250460ee388df39697c3ff082007b6ddd9cb9a7513",
				Vout: 1,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 0.00195384,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{vaultAddressString},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
			{
				Value: 1.49655603,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835"},
				},
			},
		},
	}
	out, decInfo, err = s.client.getOutput(vaultAddressString, &tx, false, 0)
	c.Assert(err, IsNil)
	c.Assert(decInfo, IsNil)
	c.Assert(out.ScriptPubKey.Addresses[0], Equals, "tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835")
	c.Assert(out.Value, Equals, 1.49655603)

	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "5b0876dcc027d2f0c671fc250460ee388df39697c3ff082007b6ddd9cb9a7513",
				Vout: 1,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 1.49655603,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835"},
				},
			},
			{
				Value: 0.00195384,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{vaultAddressString},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	out, decInfo, err = s.client.getOutput(vaultAddressString, &tx, false, 0)
	c.Assert(err, IsNil)
	c.Assert(decInfo, IsNil)
	c.Assert(out.ScriptPubKey.Addresses[0], Equals, "tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835")
	c.Assert(out.Value, Equals, 1.49655603)

	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "5b0876dcc027d2f0c671fc250460ee388df39697c3ff082007b6ddd9cb9a7513",
				Vout: 1,
			},
		},
		Vout: []rpc.Vout{
			{
				Value: 1.49655603,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{vaultAddressString},
				},
			},
			{
				Value: 0.00195384,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{vaultAddressString},
				},
			},
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
		},
	}
	out, decInfo, err = s.client.getOutput(vaultAddressString, &tx, true, 0)
	c.Assert(err, IsNil)
	c.Assert(decInfo, IsNil)
	c.Assert(out.ScriptPubKey.Addresses[0], Equals, vaultAddressString)
	c.Assert(out.Value, Equals, 1.49655603)

	tx = rpc.TxVerbose{
		Vin: []rpc.Vin{
			{
				Txid: "5b0876dcc027d2f0c671fc250460ee388df39697c3ff082007b6ddd9cb9a7513",
				Vout: 1,
			},
		},
		Vout: []rpc.Vout{
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Asm:  "OP_RETURN 74686f72636861696e3a636f6e736f6c6964617465",
					Type: "nulldata",
				},
			},
			{
				Value: 0.00195384,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{"tb1qkq7weysjn6ljc2ywmjmwp8ttcckg8yyxjdz5k6"},
				},
			},
			{
				Value: 1.49655603,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{vaultAddressString},
				},
			},
		},
	}
	out, decInfo, err = s.client.getOutput("tb1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynaw43s835", &tx, false, 0)
	c.Assert(err, IsNil, Commentf(vaultAddressString))
	c.Assert(decInfo, IsNil)
	c.Assert(out.ScriptPubKey.Addresses[0], Equals, vaultAddressString)
	c.Assert(out.Value, Equals, 1.49655603)
}

func (s *ZcashSuite) TestGetOutputShieldedFallback(c *C) {
	const height = 77
	vaultAddress := s.mustGetDefaultVaultAddress(c)
	shieldedAddr := "zregtestsapling1qpluxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxp5k"
	amount := uint64(5) * uint64(zec.ZatoshisPerZEC)
	restore := stubShieldedOutputDecryptor(func(txBytes []byte, network zec.Network, minedHeight uint32) ([]zec.DecryptedShieldedOutput, error) {
		c.Assert(len(txBytes) > 0, Equals, true)
		c.Assert(network, Equals, s.client.getChainCfg().Net)
		c.Assert(minedHeight, Equals, uint32(height))
		return []zec.DecryptedShieldedOutput{{
			Pool:    zec.ShieldedPoolOrchard,
			Address: shieldedAddr,
			Amount:  amount,
			Memo:    "  shielded memo  ",
		}}, nil
	})
	defer restore()

	tx := rpc.TxVerbose{
		Txid: "test-shielded-fallback",
		Hex:  "deadbeef",
		VShieldedOutput: []interface{}{
			map[string]interface{}{"note": true},
		},
		Vout: []rpc.Vout{
			{
				Value: 1.25,
				ScriptPubKey: rpc.ScriptPubKey{
					Addresses: []string{vaultAddress},
				},
			},
		},
	}

	out, info, err := s.client.getOutput(vaultAddress, &tx, false, height)
	c.Assert(err, IsNil)
	c.Assert(info, NotNil)
	c.Assert(info.address, Equals, shieldedAddr)
	c.Assert(info.amount, Equals, amount)
	c.Assert(info.memo, Equals, "shielded memo")
	c.Assert(out.ScriptPubKey.Type, Equals, "shielded")
	c.Assert(out.ScriptPubKey.Addresses, DeepEquals, []string{shieldedAddr})
	expectedValue := float64(amount) / float64(zec.ZatoshisPerZEC)
	c.Assert(out.Value, Equals, expectedValue)
}

func (s *ZcashSuite) TestGetOutputMultiShieldedSelectFirst(c *C) {
	const height = 88
	vaultAddress := s.mustGetDefaultVaultAddress(c)
	originalCache := s.client.asgardCache.Load()
	defer s.client.asgardCache.Store(originalCache)
	s.client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{common.Address(vaultAddress)},
		FetchedAt: time.Now(),
	})

	shieldedAddr := "zregtestsapling1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqy8h73kr"
	amount := uint64(9) * uint64(zec.ZatoshisPerZEC)

	restore := stubShieldedOutputDecryptor(func(txBytes []byte, network zec.Network, minedHeight uint32) ([]zec.DecryptedShieldedOutput, error) {
		c.Assert(len(txBytes) > 0, Equals, true)
		c.Assert(network, Equals, s.client.getChainCfg().Net)
		c.Assert(minedHeight, Equals, uint32(height))
		return []zec.DecryptedShieldedOutput{
			{
				Pool:    zec.ShieldedPoolOrchard,
				Address: shieldedAddr,
				Amount:  amount,
				Memo:    "  customer memo  ",
			},
			{
				Pool:    zec.ShieldedPoolSapling,
				Address: vaultAddress,
				Amount:  uint64(1) * uint64(zec.ZatoshisPerZEC),
				Memo:    "",
			},
		}, nil
	})
	defer restore()

	tx := rpc.TxVerbose{
		Txid: "multi-shielded",
		Hex:  "feedbeef",
		VShieldedOutput: []interface{}{
			map[string]interface{}{"sapling": true},
		},
	}

	out, info, err := s.client.getOutput(vaultAddress, &tx, false, height)
	c.Assert(err, IsNil)
	c.Assert(info, NotNil)
	c.Assert(info.address, Equals, shieldedAddr)
	c.Assert(info.amount, Equals, amount)
	c.Assert(info.memo, Equals, "customer memo")
	c.Assert(out.ScriptPubKey.Type, Equals, "shielded")
	c.Assert(out.ScriptPubKey.Addresses, DeepEquals, []string{shieldedAddr})
	expectedValue := float64(amount) / float64(zec.ZatoshisPerZEC)
	c.Assert(out.Value, Equals, expectedValue)
}

func (s *ZcashSuite) TestGetTxInShieldedMemoOverridesTransparent(c *C) {
	sender := testSnapshotWallets[0].addr
	originalCache := s.client.asgardCache.Load()
	defer s.client.asgardCache.Store(originalCache)
	s.client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{common.Address(sender)},
		FetchedAt: time.Now(),
	})

	shieldedAddr := "zregtestsapling1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqd8u4kz"
	amount := uint64(7) * uint64(zec.ZatoshisPerZEC)

	restore := stubShieldedOutputDecryptor(func([]byte, zec.Network, uint32) ([]zec.DecryptedShieldedOutput, error) {
		return []zec.DecryptedShieldedOutput{{
			Pool:    zec.ShieldedPoolSapling,
			Address: shieldedAddr,
			Amount:  amount,
			Memo:    "  correct shielded memo  ",
		}}, nil
	})
	defer restore()

	tx := rpc.TxVerbose{
		Txid: "shielded-memo-override",
		Hex:  "beadfeed",
		Vin: []rpc.Vin{
			{
				Txid: "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9",
				Vout: 0,
			},
		},
		VShieldedOutput: []interface{}{
			map[string]interface{}{"sapling": true},
		},
		Vout: []rpc.Vout{
			{
				ScriptPubKey: rpc.ScriptPubKey{
					Type: "nulldata",
					Asm:  "OP_RETURN 746573742d6572726f6e656f7573",
				},
			},
			{
				Value: 0.75,
				ScriptPubKey: rpc.ScriptPubKey{
					Type:      "pubkeyhash",
					Hex:       "76a91422db56f1d0f603ca56d85c2cb7b65d18c2802d1488ac",
					Addresses: []string{sender},
				},
			},
		},
	}

	txIn, err := s.client.getTxIn(&tx, 99, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(txIn, NotNil)
	c.Assert(txIn.Sender, Equals, sender)
	c.Assert(txIn.To, Equals, shieldedAddr)
	c.Assert(txIn.Memo, Equals, "correct shielded memo")
	c.Assert(txIn.Coins, HasLen, 1)
	c.Assert(txIn.Coins[0].Amount.Equal(cosmos.NewUint(amount)), Equals, true)
}

func (s *ZcashSuite) TestDecryptShieldedOutputsFixtures(c *C) {
	fixtures := []struct {
		path string
		pool zec.ShieldedPool
	}{
		{filepath.Join("..", "..", "..", "..", "test", "fixtures", "zcash", "decrypt_sapling.json"), zec.ShieldedPoolSapling},
		{filepath.Join("..", "..", "..", "..", "test", "fixtures", "zcash", "decrypt_orchard.json"), zec.ShieldedPoolOrchard},
	}

	found := false
	for _, cfg := range fixtures {
		fix, err := loadDecryptFixtureFile(cfg.path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			c.Fatalf("failed to load %s: %v", cfg.path, err)
		}
		txBytes, err := hex.DecodeString(fix.TxHex)
		c.Assert(err, IsNil)
		assertDecryptFixture(c, txBytes, fix, cfg.pool)
		found = true
	}

	if !found {
		c.Skip("no decrypt fixtures available")
	}
}

type decryptFixture struct {
	TxHex   string `json:"tx_hex"`
	Height  uint32 `json:"height"`
	Address string `json:"address"`
	Memo    string `json:"memo"`
	Amount  uint64 `json:"amount"`
}

func loadDecryptFixtureFile(path string) (decryptFixture, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return decryptFixture{}, err
	}
	var fix decryptFixture
	if err := json.Unmarshal(data, &fix); err != nil {
		return decryptFixture{}, err
	}
	return fix, nil
}

func assertDecryptFixture(c *C, tx []byte, fix decryptFixture, pool zec.ShieldedPool) {
	outputs, err := zec.DecryptShieldedOutputs(tx, zec.NetworkRegtest, fix.Height)
	c.Assert(err, IsNil)
	c.Assert(outputs, HasLen, 1)
	out := outputs[0]
	c.Assert(out.Pool, Equals, pool)
	if fix.Address != "" {
		c.Assert(out.Address, Equals, fix.Address)
	}
	if fix.Memo != "" {
		c.Assert(out.Memo, Equals, fix.Memo)
	}
	if fix.Amount != 0 {
		c.Assert(out.Amount, Equals, fix.Amount)
	}
}

// TestIronwoodInboundObserved covers the NU6.3 (ZIP 2006) Ironwood pool. Zcash serves
// the replacement pool under its own top-level `ironwood` RPC field and still emits an
// `orchard` bundle, just with an empty action list. Before Ironwood was recognised such
// a tx looked fully transparent, so ignoreTx took the transparent branch and dropped the
// deposit on the "0 vins" check — silently, at Debug level.
//
// Fixture is the real mainnet tx
// 730d0c32dd48ae05eb26327fc3e4d04975067c0241bc67164c750880cf8823c8 (block 3439622),
// an Ironwood -> transparent deposit of 0.068 ZEC into an active asgard vault that was
// never observed.
func (s *ZcashSuite) TestIronwoodInboundObserved(c *C) {
	fx, err := os.ReadFile("../../../../test/fixtures/zcash/tx-ironwood-real.json")
	c.Assert(err, IsNil)
	var tx rpc.TxVerbose
	c.Assert(json.Unmarshal(fx, &tx), IsNil)

	// The tx spends only Ironwood notes: no transparent vin, and the legacy orchard
	// bundle is present but empty.
	c.Assert(tx.Version, Equals, int32(6))
	c.Assert(tx.Vin, HasLen, 0)
	c.Assert(tx.HasSprout(), Equals, false)
	c.Assert(tx.HasSapling(), Equals, false)
	c.Assert(tx.HasOrchard(), Equals, false)

	// The Ironwood bundle is the only signal that this tx has shielded components.
	c.Assert(tx.HasIronwood(), Equals, true)
	c.Assert(tx.IsShielded(), Equals, true)
	c.Assert(tx.ShieldedValueBalanceZat(), Equals, int64(6_815_000))

	// ignoreTx must route to the shielded branch. It no longer bails out on "0 vins";
	// the only remaining reason to skip is the absence of an asgard vout, which is the
	// case here because the fixture pays a mainnet vault the test suite does not own.
	ignored, reason, _ := s.client.ignoreTx(&tx, 3439622)
	c.Assert(reason, Not(Equals), "0 vins")
	c.Assert(ignored, Equals, true)
	c.Assert(reason, Equals, "shielded tx without asgard vout")

	// Fee comes from the Ironwood value balance:
	// ironwood.valueBalanceZat - sum(vout) = 6_815_000 - 6_800_000 = 15_000 zats.
	// Without the Ironwood balance the subtraction goes negative and clamps to 0.
	gas, err := s.client.getGas(&tx, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(15_000))}), Equals, true)
}

// TestIronwoodInboundToAsgardNotIgnored is the same shape as the real fixture but pays
// the suite's own vault, so the tx must be accepted for observation outright.
func (s *ZcashSuite) TestIronwoodInboundToAsgardNotIgnored(c *C) {
	// Derive the vault address the same way ignoreShieldedTx does, so the test tracks
	// whatever the mocked pubkeys endpoint serves.
	asgards, err := s.client.getAsgardAddresses()
	c.Assert(err, IsNil)
	c.Assert(len(asgards) > 0, Equals, true)
	vaultAddress := asgards[0]

	tx := rpc.TxVerbose{
		Version:  6,
		Vin:      []rpc.Vin{},
		Orchard:  json.RawMessage(`{"actions":[],"valueBalance":0,"valueBalanceZat":0}`),
		Ironwood: json.RawMessage(`{"actions":[{"cv":"00"},{"cv":"01"}],"valueBalanceZat":6815000}`),
		Vout: []rpc.Vout{
			{
				Value: 0.068,
				ScriptPubKey: rpc.ScriptPubKey{
					Type:      "pubkeyhash",
					Addresses: []string{vaultAddress.String()},
				},
			},
		},
	}

	ignored, reason, _ := s.client.ignoreTx(&tx, 3439622)
	c.Assert(ignored, Equals, false, Commentf("ignored with reason: %s", reason))

	// A fully shielded spend has no transparent vin to trace, so the sender is left
	// unknown rather than erroring out.
	sender, err := s.client.getSender(&tx)
	c.Assert(err, IsNil)
	c.Assert(sender, Equals, "")
}

// TestGetGasVersionGated pins the rollout contract for the corrected ZIP 225 fee
// formula. Gas travels in the observed tx and Tx.Equals compares it, so validators
// running different formulas vote for different observations and neither reaches
// supermajority; bifrost never re-reports an already-tracked tx, so such a split
// strands the inbound permanently. The formula must therefore flip with the network
// version, not with the operator's binary.
func (s *ZcashSuite) TestGetGasVersionGated(c *C) {
	fx, err := os.ReadFile("../../../../test/fixtures/zcash/tx-ironwood-real.json")
	c.Assert(err, IsNil)
	var tx rpc.TxVerbose
	c.Assert(json.Unmarshal(fx, &tx), IsNil)

	// At/after the flip: ZIP 225 gives the true 15_000 zat fee.
	s.setNetVersion("1.132.2")
	gas, err := s.client.getGas(&tx, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(15_000))}), Equals, true)

	// Before the flip: the legacy formula computes a negative fee, clamps to zero and
	// falls through to the ZIP-317 estimate. Wrong, but every node agrees on it.
	s.setNetVersion("1.132.1")
	legacyGas, err := s.client.getGas(&tx, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(legacyGas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(mustMaxGasForInputs(c, 1)))}), Equals, true)
	c.Assert(legacyGas.Equals(gas), Equals, false, Commentf("the two formulas must actually differ, else the gate proves nothing"))
}

// TestGetGasTransparentUnaffectedByGate records why the rollout risk is narrow: with
// no shielded component shieldedDelta is zero, so both formulas reduce to
// vin - vout and agree exactly. Only shielded-involving txs diverge across the flip.
func (s *ZcashSuite) TestGetGasTransparentUnaffectedByGate(c *C) {
	tx := rpc.TxVerbose{
		Vin: []rpc.Vin{
			{Txid: "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9", Vout: 0},
		},
		Vout: []rpc.Vout{
			{Value: 0.01234567, ScriptPubKey: rpc.ScriptPubKey{Addresses: []string{"XuhjXrjKBJumufDkPFP9heunnMrgXoHoqx"}}},
		},
	}

	s.setNetVersion("1.132.2")
	newGas, err := s.client.getGas(&tx, s.testVersion(c))
	c.Assert(err, IsNil)

	s.setNetVersion("1.132.1")
	oldGas, err := s.client.getGas(&tx, s.testVersion(c))
	c.Assert(err, IsNil)

	c.Assert(newGas.Equals(oldGas), Equals, true, Commentf("transparent-only gas must not change across the version gate"))
}

// TestIronwoodMixedBundleWithTransparentVin covers the case that is NOT silently
// dropped today: a tx carrying both transparent inputs and an Ironwood bundle. It
// passes the "0 vins" check, so pre-fix nodes observe it through the transparent
// branch with the Ironwood value balance ignored and no shielded memo attempted.
func (s *ZcashSuite) TestIronwoodMixedBundleWithTransparentVin(c *C) {
	// vin[0] resolves to 15 ZEC via the mocked RPC (tx-eaa3.json).
	// vout sum = 0.01234567 ZEC = 1_234_567 zats
	// ironwood.valueBalanceZat = +100_000_000 (leaving the Ironwood pool)
	// fee = 1_500_000_000 - 1_234_567 + 100_000_000 = 1_598_765_433 zats
	tx := rpc.TxVerbose{
		Version: 6,
		Vin: []rpc.Vin{
			{Txid: "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9", Vout: 0},
		},
		Vout: []rpc.Vout{
			{Value: 0.01234567, ScriptPubKey: rpc.ScriptPubKey{Type: "pubkeyhash", Addresses: []string{"XuhjXrjKBJumufDkPFP9heunnMrgXoHoqx"}}},
		},
		Ironwood: json.RawMessage(`{"actions":[{"cv":"00"}],"valueBalanceZat":100000000}`),
	}

	// A mixed tx is shielded, so it must take the shielded branch rather than the
	// transparent one even though it has vins.
	c.Assert(tx.HasIronwood(), Equals, true)
	c.Assert(tx.IsShielded(), Equals, true)
	c.Assert(tx.ShieldedValueBalanceZat(), Equals, int64(100_000_000))

	s.setNetVersion("1.132.2")
	gas, err := s.client.getGas(&tx, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(1_598_765_433))}), Equals, true)

	// The transparent vin is still traceable, so the sender is recoverable here
	// (unlike a fully shielded spend, which has no vin to trace).
	sender, err := s.client.getSender(&tx)
	c.Assert(err, IsNil)
	c.Assert(sender, Not(Equals), "")
}

// TestIronwoodZebraShapedPayload guards the production RPC shape. The committed
// fixture came from a zcashd-family node, which emits `orchard` present-but-empty
// alongside `ironwood`. Zebra — which is what the stack actually runs — declares
// both fields `skip_serializing_if = "Option::is_none"` and omits them entirely
// when absent. Both encodings must be understood identically.
func (s *ZcashSuite) TestIronwoodZebraShapedPayload(c *C) {
	// Zebra: no `orchard` key at all, only `ironwood`.
	var zebra rpc.TxVerbose
	c.Assert(json.Unmarshal([]byte(`{
		"txid": "730d0c32dd48ae05eb26327fc3e4d04975067c0241bc67164c750880cf8823c8",
		"version": 6,
		"vin": [],
		"vout": [{"value": 0.068, "scriptPubKey": {"type": "pubkeyhash", "addresses": ["t1RBkNhHAwZcrhN3YmJ9wS8eCcAVWFQg7oh"]}}],
		"ironwood": {"actions": [{"cv": "00"}, {"cv": "01"}], "valueBalance": 0.06815, "valueBalanceZat": 6815000}
	}`), &zebra), IsNil)

	c.Assert(zebra.HasOrchard(), Equals, false)
	c.Assert(zebra.HasIronwood(), Equals, true)
	c.Assert(zebra.IsShielded(), Equals, true)
	c.Assert(zebra.ShieldedValueBalanceZat(), Equals, int64(6_815_000))

	// zcashd: `orchard` present but with an empty action list. Same conclusions.
	var zcashd rpc.TxVerbose
	c.Assert(json.Unmarshal([]byte(`{
		"version": 6,
		"vin": [],
		"vout": [],
		"orchard": {"actions": [], "valueBalance": 0, "valueBalanceZat": 0},
		"ironwood": {"actions": [{"cv": "00"}, {"cv": "01"}], "valueBalanceZat": 6815000}
	}`), &zcashd), IsNil)

	c.Assert(zcashd.HasOrchard(), Equals, false)
	c.Assert(zcashd.HasIronwood(), Equals, true)
	c.Assert(zcashd.IsShielded(), Equals, true)
	c.Assert(zcashd.ShieldedValueBalanceZat(), Equals, zebra.ShieldedValueBalanceZat())
}

// TestVersionQueryFailureDoesNotDropTxs pins the failure mode for the version
// lookup that gates the fee formula.
//
// getTxIn's error is logged and skipped by extractTxs, after which the block
// completes normally and the scanner advances its cursor — so anything dropped
// there is dropped permanently. A per-transaction version query would therefore
// turn any transient mayanode blip into silent loss of otherwise valid ZEC
// transactions, including purely transparent ones that have no other reason to
// consult mayanode.
//
// Resolving the version once per block and failing the whole block instead keeps
// FetchTxs returning an error, and blockscanner retries the same height without
// advancing (blockscanner.go: on FetchTxs error it sleeps and continues without
// touching currentBlock).
func (s *ZcashSuite) TestVersionQueryFailureDoesNotDropTxs(c *C) {
	block, err := s.client.getBlock(182)
	c.Assert(err, IsNil)
	c.Assert(len(block.Tx) > 0, Equals, true)

	// With the version endpoint failing, the whole block must fail rather than
	// quietly returning a short (or empty) TxArray that the scanner would accept
	// and advance past.
	s.netVersionFail = true
	mayaclient.FlushHTTPResponseCache()
	txIn, err := s.client.extractTxs(block)
	c.Assert(err, NotNil, Commentf("a version query failure must fail the block, not drop txs"))
	c.Assert(len(txIn.TxArray), Equals, 0)

	// The failure must not have consumed the block: once the query recovers, the
	// same height yields its transaction. This is the retry the block scanner
	// performs, and it only works because the cursor never advanced.
	s.netVersionFail = false
	mayaclient.FlushHTTPResponseCache()
	txIn, err = s.client.extractTxs(block)
	c.Assert(err, IsNil)
	c.Assert(len(txIn.TxArray), Equals, 1)
}

// TestReConfirmTx_BoundedBackwardScan verifies reConfirmTx walks back only until the
// common ancestor and refreshes metadata for the diverged range.
func (s *ZcashSuite) TestReConfirmTx_BoundedBackwardScan(c *C) {
	originalMaxReorg := s.client.cfg.BlockScanner.MaxReorgRescanBlocks
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 72
	defer func() {
		s.client.cfg.BlockScanner.MaxReorgRescanBlocks = originalMaxReorg
	}()

	hashFor := func(n int64) string {
		return fmt.Sprintf("%064x", n)
	}

	// Canonical chain used by mocked RPC responses.
	canonicalHash := make(map[int64]string)
	hashToHeight := make(map[string]int64)
	for h := int64(89); h <= 100; h++ {
		hash := hashFor(10_000 + h)
		canonicalHash[h] = hash
		hashToHeight[hash] = h
	}

	// Local storage contains stale hashes at 98-100 to simulate a reorg branch.
	staleHash98 := hashFor(20_098)
	staleHash99 := hashFor(20_099)
	staleHash100 := hashFor(20_100)

	for h := int64(90); h <= 100; h++ {
		var (
			prevHash  string
			blockHash string
		)
		switch h {
		case 98:
			prevHash = canonicalHash[97]
			blockHash = staleHash98
		case 99:
			prevHash = staleHash98
			blockHash = staleHash99
		case 100:
			prevHash = staleHash99
			blockHash = staleHash100
		default:
			prevHash = canonicalHash[h-1]
			blockHash = canonicalHash[h]
		}
		c.Assert(s.client.temporalStorage.SaveBlockMeta(h, utxo.NewBlockMeta(prevHash, h, blockHash)), IsNil)
	}

	// Tracks how far back reConfirmTx actually requests blocks.
	var requestedHeights []int64
	failHeight98 := true
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var rpcReq struct {
			Method string        `json:"method"`
			Params []interface{} `json:"params"`
		}
		c.Assert(json.NewDecoder(req.Body).Decode(&rpcReq), IsNil)

		switch rpcReq.Method {
		case "getblockhash":
			c.Assert(rpcReq.Params, HasLen, 1)
			height, ok := rpcReq.Params[0].(float64)
			c.Assert(ok, Equals, true)
			h := int64(height)
			requestedHeights = append(requestedHeights, h)
			if h == 98 && failHeight98 {
				httpTestStringHandler(c, rw, `{"result":null,"error":{"code":-1,"message":"temporary block lookup failure"},"id":1}`)
				return
			}
			hash, ok := canonicalHash[h]
			c.Assert(ok, Equals, true)
			httpTestStringHandler(c, rw, fmt.Sprintf(`{"result":%q,"error":null,"id":1}`, hash))
		case "getblock":
			c.Assert(rpcReq.Params, HasLen, 2)
			blockHash, ok := rpcReq.Params[0].(string)
			c.Assert(ok, Equals, true)
			h, ok := hashToHeight[blockHash]
			c.Assert(ok, Equals, true)
			httpTestStringHandler(
				c,
				rw,
				fmt.Sprintf(`{"result":{"hash":%q,"height":%d,"previousblockhash":%q,"tx":[]},"error":null,"id":1}`,
					canonicalHash[h], h, canonicalHash[h-1]),
			)
		default:
			c.Fatalf("unexpected rpc method: %s", rpcReq.Method)
		}
	}))
	defer srv.Close()

	restoreRPC := s.withRPCClientFromServer(c, srv)
	defer restoreRPC()

	// A lookup failure after discovering height 99 must not refresh its hash:
	// otherwise a retry through processReorg would skip undiscovered height 98.
	_, err := s.client.reConfirmTx(100)
	c.Assert(err, NotNil)
	unchanged, err := s.client.temporalStorage.GetBlockMeta(99)
	c.Assert(err, IsNil)
	c.Assert(unchanged.BlockHash, Equals, staleHash99)
	pending, err := s.client.temporalStorage.GetPendingZcashRescans()
	c.Assert(err, IsNil)
	c.Assert(pending, HasLen, 0)
	failHeight98 = false
	requestedHeights = nil
	// Expect to stop at ancestor 97 and only rescan 99 and 98.
	rescanBlockHeights, err := s.client.reConfirmTx(100)
	c.Assert(err, IsNil)
	c.Assert(rescanBlockHeights, DeepEquals, []int64{99, 98})
	c.Assert(requestedHeights, DeepEquals, []int64{99, 98, 97})

	blockMeta99, err := s.client.temporalStorage.GetBlockMeta(99)
	c.Assert(err, IsNil)
	c.Assert(blockMeta99, NotNil)
	c.Assert(blockMeta99.BlockHash, Equals, canonicalHash[99])
	c.Assert(blockMeta99.PreviousHash, Equals, canonicalHash[98])

	blockMeta98, err := s.client.temporalStorage.GetBlockMeta(98)
	c.Assert(err, IsNil)
	c.Assert(blockMeta98, NotNil)
	c.Assert(blockMeta98.BlockHash, Equals, canonicalHash[98])
	c.Assert(blockMeta98.PreviousHash, Equals, canonicalHash[97])
}

// TestReConfirmTx_ErrataUsesCorrectChainID verifies errata emitted during reorg uses
// correct ZEC chain id and that removed txs are cleared from block meta.
func (s *ZcashSuite) TestReConfirmTx_ErrataUsesCorrectChainID(c *C) {
	originalMaxReorg := s.client.cfg.BlockScanner.MaxReorgRescanBlocks
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 72
	defer func() {
		s.client.cfg.BlockScanner.MaxReorgRescanBlocks = originalMaxReorg
	}()

	// Isolate and capture errata emitted by reConfirmTx.
	errataQ := make(chan types.ErrataBlock, 1)
	prevErrataQ := s.client.globalErrataQueue
	s.client.globalErrataQueue = errataQ
	defer func() {
		s.client.globalErrataQueue = prevErrataQ
	}()

	hashFor := func(n int64) string {
		return fmt.Sprintf("%064x", n)
	}
	canonicalHash98 := hashFor(30_098)
	canonicalHash99 := hashFor(30_099)

	missingTxID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	// 98 is common ancestor, 99 has stale hash and one customer tx that disappeared from canonical chain.
	c.Assert(
		s.client.temporalStorage.SaveBlockMeta(98, utxo.NewBlockMeta(hashFor(30_097), 98, canonicalHash98)),
		IsNil,
	)
	blockMeta99 := utxo.NewBlockMeta(canonicalHash98, 99, hashFor(40_099))
	blockMeta99.AddCustomerTransaction(missingTxID)
	c.Assert(s.client.temporalStorage.SaveBlockMeta(99, blockMeta99), IsNil)
	c.Assert(
		s.client.temporalStorage.SaveBlockMeta(100, utxo.NewBlockMeta(blockMeta99.BlockHash, 100, hashFor(40_100))),
		IsNil,
	)

	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var rpcReq struct {
			Method string        `json:"method"`
			Params []interface{} `json:"params"`
		}
		c.Assert(json.NewDecoder(req.Body).Decode(&rpcReq), IsNil)

		switch rpcReq.Method {
		case "getblockhash":
			c.Assert(rpcReq.Params, HasLen, 1)
			height, ok := rpcReq.Params[0].(float64)
			c.Assert(ok, Equals, true)
			switch int64(height) {
			case 99:
				httpTestStringHandler(c, rw, fmt.Sprintf(`{"result":%q,"error":null,"id":1}`, canonicalHash99))
			case 98:
				httpTestStringHandler(c, rw, fmt.Sprintf(`{"result":%q,"error":null,"id":1}`, canonicalHash98))
			default:
				c.Fatalf("unexpected height for getblockhash: %v", height)
			}
		case "getblock":
			c.Assert(rpcReq.Params, HasLen, 2)
			blockHash, ok := rpcReq.Params[0].(string)
			c.Assert(ok, Equals, true)
			switch blockHash {
			case canonicalHash99:
				httpTestStringHandler(
					c,
					rw,
					fmt.Sprintf(`{"result":{"hash":%q,"height":99,"previousblockhash":%q,"tx":[]},"error":null,"id":1}`,
						canonicalHash99, canonicalHash98),
				)
			case canonicalHash98:
				httpTestStringHandler(
					c,
					rw,
					fmt.Sprintf(`{"result":{"hash":%q,"height":98,"previousblockhash":%q,"tx":[]},"error":null,"id":1}`,
						canonicalHash98, hashFor(30_097)),
				)
			default:
				c.Fatalf("unexpected block hash for getblock: %s", blockHash)
			}
		case "getrawtransaction":
			c.Assert(rpcReq.Params, HasLen, 2)
			txid, ok := rpcReq.Params[0].(string)
			c.Assert(ok, Equals, true)
			if txid != missingTxID {
				c.Fatalf("unexpected txid for getrawtransaction: %s", txid)
			}
			// Simulate tx missing from both chain and mempool.
			rw.WriteHeader(http.StatusInternalServerError)
			_, err := rw.Write([]byte(`{"result":null,"error":{"code":-5,"message":"No such mempool or blockchain transaction"},"id":1}`))
			c.Assert(err, IsNil)
		case "getmempoolentry":
			rw.WriteHeader(http.StatusInternalServerError)
			_, err := rw.Write([]byte(`{"result":null,"error":{"code":-5,"message":"Transaction not in mempool"},"id":1}`))
			c.Assert(err, IsNil)
		default:
			c.Fatalf("unexpected rpc method: %s", rpcReq.Method)
		}
	}))
	defer srv.Close()

	restoreRPC := s.withRPCClientFromServer(c, srv)
	defer restoreRPC()

	rescanBlockHeights, err := s.client.reConfirmTx(100)
	c.Assert(err, IsNil)
	c.Assert(rescanBlockHeights, DeepEquals, []int64{99})

	select {
	case errataBlock := <-errataQ:
		c.Assert(errataBlock.Height, Equals, int64(99))
		c.Assert(errataBlock.Txs, HasLen, 1)
		c.Assert(errataBlock.Txs[0].TxID, Equals, common.TxID(missingTxID))
		c.Assert(errataBlock.Txs[0].Chain, Equals, common.ZECChain)
		c.Assert(errataBlock.Txs[0].Chain.Equals(common.BTCChain), Equals, false)
	default:
		c.Fatal("expected errata block")
	}

	updatedMeta99, err := s.client.temporalStorage.GetBlockMeta(99)
	c.Assert(err, IsNil)
	c.Assert(updatedMeta99, NotNil)
	c.Assert(updatedMeta99.BlockHash, Equals, canonicalHash99)
	c.Assert(updatedMeta99.CustomerTransactions, HasLen, 0)
}

// TestReConfirmTx_TransientConfirmErrorSkipsErrata verifies non-definitive
// getrawtransaction failures do not errata or remove a customer tx.
func (s *ZcashSuite) TestReConfirmTx_TransientConfirmErrorSkipsErrata(c *C) {
	originalMaxReorg := s.client.cfg.BlockScanner.MaxReorgRescanBlocks
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 72
	defer func() {
		s.client.cfg.BlockScanner.MaxReorgRescanBlocks = originalMaxReorg
	}()

	errataQ := make(chan types.ErrataBlock, 1)
	prevErrataQ := s.client.globalErrataQueue
	s.client.globalErrataQueue = errataQ
	defer func() {
		s.client.globalErrataQueue = prevErrataQ
	}()

	hashFor := func(n int64) string {
		return fmt.Sprintf("%064x", n)
	}
	canonicalHash98 := hashFor(50_098)
	canonicalHash99 := hashFor(50_099)
	observedTxID := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	c.Assert(
		s.client.temporalStorage.SaveBlockMeta(98, utxo.NewBlockMeta(hashFor(50_097), 98, canonicalHash98)),
		IsNil,
	)
	blockMeta99 := utxo.NewBlockMeta(canonicalHash98, 99, hashFor(60_099))
	blockMeta99.AddCustomerTransaction(observedTxID)
	c.Assert(s.client.temporalStorage.SaveBlockMeta(99, blockMeta99), IsNil)
	c.Assert(
		s.client.temporalStorage.SaveBlockMeta(100, utxo.NewBlockMeta(blockMeta99.BlockHash, 100, hashFor(60_100))),
		IsNil,
	)

	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var rpcReq struct {
			Method string        `json:"method"`
			Params []interface{} `json:"params"`
		}
		c.Assert(json.NewDecoder(req.Body).Decode(&rpcReq), IsNil)

		switch rpcReq.Method {
		case "getblockhash":
			c.Assert(rpcReq.Params, HasLen, 1)
			height, ok := rpcReq.Params[0].(float64)
			c.Assert(ok, Equals, true)
			switch int64(height) {
			case 99:
				httpTestStringHandler(c, rw, fmt.Sprintf(`{"result":%q,"error":null,"id":1}`, canonicalHash99))
			case 98:
				httpTestStringHandler(c, rw, fmt.Sprintf(`{"result":%q,"error":null,"id":1}`, canonicalHash98))
			default:
				c.Fatalf("unexpected height for getblockhash: %v", height)
			}
		case "getblock":
			c.Assert(rpcReq.Params, HasLen, 2)
			blockHash, ok := rpcReq.Params[0].(string)
			c.Assert(ok, Equals, true)
			switch blockHash {
			case canonicalHash99:
				httpTestStringHandler(
					c,
					rw,
					fmt.Sprintf(`{"result":{"hash":%q,"height":99,"previousblockhash":%q,"tx":[]},"error":null,"id":1}`,
						canonicalHash99, canonicalHash98),
				)
			case canonicalHash98:
				httpTestStringHandler(
					c,
					rw,
					fmt.Sprintf(`{"result":{"hash":%q,"height":98,"previousblockhash":%q,"tx":[]},"error":null,"id":1}`,
						canonicalHash98, hashFor(50_097)),
				)
			default:
				c.Fatalf("unexpected block hash for getblock: %s", blockHash)
			}
		case "getrawtransaction":
			c.Assert(rpcReq.Params, HasLen, 2)
			txid, ok := rpcReq.Params[0].(string)
			c.Assert(ok, Equals, true)
			if txid != observedTxID {
				c.Fatalf("unexpected txid for getrawtransaction: %s", txid)
			}
			rw.WriteHeader(http.StatusInternalServerError)
			_, err := rw.Write([]byte(`{"result":null,"error":{"code":-32603,"message":"work queue depth exceeded"},"id":1}`))
			c.Assert(err, IsNil)
		case "getmempoolentry":
			c.Fatal("mempool lookup should not be reached for non-definitive raw tx errors")
		default:
			c.Fatalf("unexpected rpc method: %s", rpcReq.Method)
		}
	}))
	defer srv.Close()

	restoreRPC := s.withRPCClientFromServer(c, srv)
	defer restoreRPC()

	rescanBlockHeights, err := s.client.reConfirmTx(100)
	c.Assert(err, IsNil)
	c.Assert(rescanBlockHeights, DeepEquals, []int64{99})

	select {
	case errataBlock := <-errataQ:
		c.Fatalf("unexpected errata block: %+v", errataBlock)
	default:
	}

	updatedMeta99, err := s.client.temporalStorage.GetBlockMeta(99)
	c.Assert(err, IsNil)
	c.Assert(updatedMeta99, NotNil)
	c.Assert(updatedMeta99.BlockHash, Equals, canonicalHash99)
	c.Assert(updatedMeta99.CustomerTransactions, DeepEquals, []string{observedTxID})
}

func (s *ZcashSuite) TestCheckObservationFinality(c *C) {
	const (
		observedHash = "000000000039b3f1d3bff2d3fde0bcdeb1d3d3b5a1d4e4c0a41b8eb4c6e8f001"
		otherHash    = "000000000039b3f1d3bff2d3fde0bcdeb1d3d3b5a1d4e4c0a41b8eb4c6e8f002"
	)
	txs := map[string]string{
		"mined":      fmt.Sprintf(`{"result":{"txid":"mined","blockhash":%q,"confirmations":3},"error":null,"id":1}`, observedHash),
		"remined":    fmt.Sprintf(`{"result":{"txid":"remined","blockhash":%q,"confirmations":1},"error":null,"id":1}`, otherHash),
		"mempool":    `{"result":{"txid":"mempool"},"error":null,"id":1}`,
		"side-chain": fmt.Sprintf(`{"result":{"txid":"side-chain","blockhash":%q,"confirmations":0,"height":-1},"error":null,"id":1}`, otherHash),
		"gone":       `{"result":null,"error":{"code":-5,"message":"No such mempool or blockchain transaction"},"id":1}`,
		"zebra-gone": `{"result":null,"error":{"code":-5,"message":"No such mempool or main chain transaction"},"id":1}`,
		"rpc-error":  `{"result":null,"error":{"code":-1,"message":"temporary failure"},"id":1}`,
		"other-5":    `{"result":null,"error":{"code":-5,"message":"Invalid parameter"},"id":1}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var rpcReq struct {
			Method string        `json:"method"`
			Params []interface{} `json:"params"`
		}
		c.Assert(json.NewDecoder(req.Body).Decode(&rpcReq), IsNil)
		switch rpcReq.Method {
		case "getrawtransaction":
			txID, ok := rpcReq.Params[0].(string)
			c.Assert(ok, Equals, true)
			if txID == "gone" {
				// zcashd style: the RPC error comes with an HTTP error status
				rw.Header().Set("Content-Type", "application/json")
				rw.WriteHeader(http.StatusInternalServerError)
				_, err := rw.Write([]byte(txs[txID]))
				c.Assert(err, IsNil)
				return
			}
			httpTestStringHandler(c, rw, txs[txID])
		case "getblockhash":
			height, ok := rpcReq.Params[0].(float64)
			c.Assert(ok, Equals, true)
			c.Assert(int64(height), Equals, int64(100))
			httpTestStringHandler(c, rw, fmt.Sprintf(`{"result":%q,"error":null,"id":1}`, observedHash))
		default:
			c.Fatalf("unexpected rpc method: %s", rpcReq.Method)
		}
	}))
	defer srv.Close()
	restoreRPC := s.withRPCClientFromServer(c, srv)
	defer restoreRPC()

	check := func(txID string, confirmationRequired int64) reorg.TxCheckStatus {
		return s.client.CheckObservationFinality(types.TxInItem{Tx: txID, BlockHeight: 100}, confirmationRequired)
	}
	c.Assert(check("mined", 3), Equals, reorg.TxStatusConfirmed)
	c.Assert(check("mined", 4), Equals, reorg.TxStatusUnknown)
	// re-mined at another height: finalised from the held observation once it has its
	// own confirmations (see TestCheckObservationFinalityRemined)
	c.Assert(check("remined", 1), Equals, reorg.TxStatusConfirmed)
	c.Assert(check("remined", 2), Equals, reorg.TxStatusUnknown)
	// orphaned back into the mempool
	c.Assert(check("mempool", 0), Equals, reorg.TxStatusUnknown)
	c.Assert(check("side-chain", 0), Equals, reorg.TxStatusErrata)
	c.Assert(check("gone", 0), Equals, reorg.TxStatusErrata)
	// zebrad answers with HTTP 200
	c.Assert(check("zebra-gone", 0), Equals, reorg.TxStatusErrata)
	c.Assert(check("rpc-error", 0), Equals, reorg.TxStatusUnknown)
	c.Assert(check("other-5", 0), Equals, reorg.TxStatusUnknown)
}

func (s *ZcashSuite) TestCheckObservationFinalityRemined(c *C) {
	const txID = "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9"
	// keep the observed txids for the reorg window, as on a running node
	originalMaxReorg := s.client.cfg.BlockScanner.MaxReorgRescanBlocks
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 72
	defer func() {
		s.client.cfg.BlockScanner.MaxReorgRescanBlocks = originalMaxReorg
	}()
	c.Assert(s.client.temporalStorage.UntrackObservedTx(txID), IsNil)
	// leave the txid unobserved for the other tests scanning block 182
	defer func() {
		c.Assert(s.client.temporalStorage.UntrackObservedTx(txID), IsNil)
	}()
	txs, err := s.client.FetchTxs(182, 182)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 1)
	held := *txs.TxArray[0]
	c.Assert(held.Tx, Equals, txID)

	// the scanner records the txid, so a block with the same tx (as after a reorg moved
	// it) doesn't produce a new observation
	txs, err = s.client.FetchTxs(182, 182)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 0)

	var result string
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var rpcReq struct {
			Method string `json:"method"`
		}
		c.Assert(json.NewDecoder(req.Body).Decode(&rpcReq), IsNil)
		c.Assert(rpcReq.Method, Equals, "getrawtransaction")
		httpTestStringHandler(c, rw, result)
	}))
	defer srv.Close()
	restoreRPC := s.withRPCClientFromServer(c, srv)

	// re-mined at another height: the held observation is the only one, it finalises
	result = fmt.Sprintf(`{"result":{"txid":%q,"blockhash":"000000000039b3f1d3bff2d3fde0bcdeb1d3d3b5a1d4e4c0a41b8eb4c6e8f002","confirmations":2},"error":null,"id":1}`, txID)
	c.Assert(s.client.CheckObservationFinality(held, 2), Equals, reorg.TxStatusConfirmed)

	// only in a block outside the active chain: dropped and forgotten
	result = fmt.Sprintf(`{"result":{"txid":%q,"blockhash":"000000000039b3f1d3bff2d3fde0bcdeb1d3d3b5a1d4e4c0a41b8eb4c6e8f002","confirmations":0,"height":-1},"error":null,"id":1}`, txID)
	c.Assert(s.client.CheckObservationFinality(held, 2), Equals, reorg.TxStatusErrata)
	restoreRPC()

	// so the scanner observes it again if it is mined later
	txs, err = s.client.FetchTxs(182, 182)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 1)
	c.Assert(txs.TxArray[0].Tx, Equals, txID)
}

// TestShieldedVaultSpendNotIgnored covers Fix 1: bifrost must not drop a
// shielded tx that spends a vault input. The tx has a shielded component and no
// transparent output back to a vault, so the old code dropped it as a "shielded
// tx without asgard vout". MAYA then never observed the outbound and rescheduled
// it, paying twice. ignoreShieldedTx must keep the tx because its first
// transparent input traces to an asgard vault.
func (s *ZcashSuite) TestShieldedVaultSpendNotIgnored(c *C) {
	asgards, err := s.client.getAsgardAddresses()
	c.Assert(err, IsNil)
	c.Assert(len(asgards) > 0, Equals, true)
	vaultAddress := asgards[0].String()

	const prevTxid = "1111111111111111111111111111111111111111111111111111111111111111"
	// Seed the prevout cache so getSender resolves the first vin to the vault
	// without an RPC round trip. A standard p2pkh script is single-sig, so
	// isValidUTXO accepts it.
	s.client.prevoutCache = map[zcashPrevoutKey]zcashPrevout{
		{txid: prevTxid, index: 0}: {
			scriptPubKey: btcjson.ScriptPubKeyResult{
				Hex:       "76a914e1d352d21f78478ff14ba9fe1bb4964019c45b3588ac",
				Type:      "pubkeyhash",
				Addresses: []string{vaultAddress},
			},
		},
	}

	// A shielded tx that spends a transparent vault input and sends to a shielded
	// recipient: it has no transparent output to any vault.
	tx := rpc.TxVerbose{
		Version:  6,
		Vin:      []rpc.Vin{{Txid: prevTxid, Vout: 0}},
		Orchard:  json.RawMessage(`{"actions":[],"valueBalance":0,"valueBalanceZat":0}`),
		Ironwood: json.RawMessage(`{"actions":[{"cv":"00"},{"cv":"01"}],"valueBalanceZat":6815000}`),
		Vout:     []rpc.Vout{},
	}
	c.Assert(tx.IsShielded(), Equals, true)

	sender, err := s.client.getSender(&tx)
	c.Assert(err, IsNil)
	c.Assert(sender, Equals, vaultAddress)

	ignored, reason, ignoreErr := s.client.ignoreTx(&tx, 3439622)
	c.Assert(ignoreErr, IsNil)
	c.Assert(ignored, Equals, false, Commentf("ignored with reason: %s", reason))
}

// TestShieldedNonVaultSpendDropped covers the Fix 1 anti-wedge path. A shielded
// tx whose first input is a bare multisig is provably not one of our single-sig
// vault inputs. getSender classifies it as errSenderNotVault (structural, not a
// fetch failure), so ignoreShieldedTx drops it cleanly without a block-level
// error. An adversary cannot wedge the ZEC scanner by broadcasting such a tx.
func (s *ZcashSuite) TestShieldedNonVaultSpendDropped(c *C) {
	const prevTxid = "2222222222222222222222222222222222222222222222222222222222222222"
	const multisigHex = "52210279be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798210279be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f8179852ae"
	s.client.prevoutCache = map[zcashPrevoutKey]zcashPrevout{
		{txid: prevTxid, index: 0}: {scriptPubKey: btcjson.ScriptPubKeyResult{Hex: multisigHex}},
	}
	tx := rpc.TxVerbose{
		Version:  6,
		Vin:      []rpc.Vin{{Txid: prevTxid, Vout: 0}},
		Orchard:  json.RawMessage(`{"actions":[],"valueBalance":0,"valueBalanceZat":0}`),
		Ironwood: json.RawMessage(`{"actions":[{"cv":"00"},{"cv":"01"}],"valueBalanceZat":6815000}`),
		Vout:     []rpc.Vout{},
	}
	c.Assert(tx.IsShielded(), Equals, true)

	_, senderErr := s.client.getSender(&tx)
	c.Assert(senderErr, NotNil)
	c.Assert(errors.Is(senderErr, errSenderNotVault), Equals, true)

	ignored, _, ignoreErr := s.client.ignoreTx(&tx, 3439622)
	c.Assert(ignoreErr, IsNil, Commentf("must not wedge the scanner"))
	c.Assert(ignored, Equals, true)
}
