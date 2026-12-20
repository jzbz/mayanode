package signer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	cKeys "github.com/cosmos/cosmos-sdk/crypto/keyring"
	"github.com/hashicorp/go-multierror"
	"github.com/rs/zerolog/log"
	"github.com/tendermint/tendermint/crypto"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/blame"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/keysign"
	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	ctypes "gitlab.com/thorchain/binance-sdk/common/types"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	btypes "gitlab.com/mayachain/mayanode/bifrost/exinfo"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// Mocks
////////////////////////////////////////////////////////////////////////////////////////

// -------------------------------- bridge ---------------------------------

type fakeBridge struct {
	mayaclient.MayachainBridge
}

func (b fakeBridge) GetBlockHeight() (int64, error) {
	return 100, nil
}

func (b fakeBridge) GetThorchainVersion() (semver.Version, error) {
	return semver.MustParse("1.0.0"), nil
}

func (b fakeBridge) GetConstants() (map[string]int64, error) {
	return map[string]int64{
		constants.SigningTransactionPeriod.String(): 300,
	}, nil
}

func (b fakeBridge) GetMimir(key string) (int64, error) {
	if strings.HasPrefix(key, "HALT") {
		return 0, nil
	}

	if key == constants.MaxOutboundAttempts.String() {
		return 100, nil
	}

	if key == constants.SignerConcurrency.String() {
		return 3, nil
	}
	panic("not implemented")
}

func (b fakeBridge) GetMimirWithRef(template, ref string) (int64, error) {
	key := fmt.Sprintf(template, ref)
	return b.GetMimir(key)
}

func (b fakeBridge) GetVault(pubkey string) (types2.Vault, error) {
	pk, err := common.NewPubKey(pubkey)
	if err != nil {
		return types2.Vault{}, err
	}
	return types2.Vault{
		PubKey: pk,
		Status: types2.VaultStatus_ActiveVault,
	}, nil
}

// -------------------------------- tss ---------------------------------

type fakeTssServer struct {
	counter int
	results map[int]keysign.Response
	fixed   *keysign.Response
}

func (tss *fakeTssServer) KeySign(req keysign.Request) (keysign.Response, error) {
	tss.counter += 1

	if tss.fixed != nil {
		return *tss.fixed, nil
	}

	result, ok := tss.results[tss.counter]
	if ok {
		return result, nil
	}

	return keysign.Response{}, fmt.Errorf("unhandled counter")
}

func newFakeTss(msg string, succeedOnly bool) *fakeTssServer {
	success := keysign.Response{
		Status: 1, // 1 is success
		Signatures: []keysign.Signature{
			{
				R:   base64.StdEncoding.EncodeToString([]byte("R")),
				S:   base64.StdEncoding.EncodeToString([]byte("S")),
				Msg: base64.StdEncoding.EncodeToString([]byte(msg)),
			},
		},
	}

	if succeedOnly {
		return &fakeTssServer{
			fixed: &success,
		}
	}

	// tss-lib v3 terminal ECDSA keysign round is KEYSIGN9 (was KEYSIGN7 under v1).
	// The Round7Retry checkpoint name is historical; the trigger is the terminal
	// round, whatever it currently is.
	results := make(map[int]keysign.Response)
	results[1] = keysign.Response{
		Status: 2, // 2 is fail
		Blame: blame.Blame{
			Round: tssMessages.KEYSIGN9,
			BlameNodes: []blame.Node{
				{Pubkey: "node1"},
			},
		},
	}
	results[2] = keysign.Response{
		Status: 2, // 2 is fail
		Blame: blame.Blame{
			Round: tssMessages.KEYSIGN9,
			BlameNodes: []blame.Node{
				{Pubkey: "node2"},
			},
		},
	}
	results[3] = keysign.Response{
		Status: 2, // 2 is fail, non-terminal round
		Blame: blame.Blame{
			Round: tssMessages.KEYSIGN3,
			BlameNodes: []blame.Node{
				{Pubkey: "node2"},
			},
		},
	}
	results[4] = keysign.Response{
		Status: 2, // 2 is fail
		Blame: blame.Blame{
			Round: tssMessages.KEYSIGN9,
			BlameNodes: []blame.Node{
				{Pubkey: "node3"},
			},
		},
	}
	results[5] = success
	results[6] = success
	results[7] = success

	return &fakeTssServer{
		counter: 0,
		results: results,
	}
}

// --------------------------------- chain client ---------------------------------

type MockChainClient struct {
	account            common.Account
	signCount          int
	broadcastCount     int
	ks                 *tss.KeySign
	keysign            *scheduledKeysignBridge
	assertCheckpoint   bool
	broadcastFailCount int
}

// scheduledKeysignBridge reports every item MockChainClient signs as scheduled
// in /keysign, so the TSS signing gate lets these signer retry tests through.
// The gate itself is tested in the tss package.
type scheduledKeysignBridge struct {
	mayaclient.MayachainBridge
	mu    sync.Mutex
	items map[int64][]stypes.TxArrayItem
}

func newScheduledKeysignBridge(bridge mayaclient.MayachainBridge) *scheduledKeysignBridge {
	return &scheduledKeysignBridge{MayachainBridge: bridge, items: make(map[int64][]stypes.TxArrayItem)}
}

func (b *scheduledKeysignBridge) schedule(tx stypes.TxOutItem, height int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.items[height] = append(b.items[height], stypes.TxArrayItem{
		Chain:       tx.Chain,
		ToAddress:   tx.ToAddress,
		VaultPubKey: tx.VaultPubKey,
		Coin:        tx.Coins[0],
		Memo:        tx.Memo,
		MaxGas:      tx.MaxGas,
		GasRate:     tx.GasRate,
		InHash:      tx.InHash,
	})
}

func (b *scheduledKeysignBridge) GetKeysignWithContext(_ context.Context, height int64, _ string) (stypes.TxOut, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return stypes.TxOut{Height: height, TxArray: b.items[height]}, nil
}

func (b *MockChainClient) IsBlockScannerHealthy() bool {
	return true
}

func (b *MockChainClient) GetGasEstimateForSolvency() cosmos.Uint {
	coins := make(common.Coins, 1)
	gas := common.CalcBinanceGasPrice(common.Tx{Coins: coins}, common.BNBAsset, []cosmos.Uint{cosmos.NewUint(37500), cosmos.NewUint(30000)})
	return gas[0].Amount
}

func (b *MockChainClient) SignTx(tai stypes.TxOutItem, height int64) ([]byte, []byte, *stypes.TxInItem, error) {
	if b.ks == nil {
		return nil, nil, nil, nil
	}

	// assert that this signing should have the checkpoint set
	if b.assertCheckpoint {
		if !bytes.Equal(tai.Checkpoint, []byte(tai.Memo)) {
			panic("checkpoint should be set")
		}
	} else {
		if bytes.Equal(tai.Checkpoint, []byte(tai.Memo)) {
			panic("checkpoint should not be set")
		}
	}

	b.signCount += 1
	// These fixtures store outbounds at height 0; the gate needs a positive
	// /keysign height.
	keysignHeight := height
	if keysignHeight <= 0 {
		keysignHeight = 1
	}
	if b.keysign != nil {
		b.keysign.schedule(tai, keysignHeight)
	}
	sig, _, err := b.ks.RemoteSign([]byte(tai.Memo), common.SigningAlgoSecp256k1, tai.VaultPubKey.String(), tss.NewTxOutSigningIntent(tai, keysignHeight))

	return sig, []byte(tai.Memo), nil, err
}

func (b *MockChainClient) GetConfig() config.BifrostChainConfiguration {
	return config.BifrostChainConfiguration{}
}

func (b *MockChainClient) GetHeight() (int64, error) {
	return 0, nil
}

func (b *MockChainClient) CheckIsTestNet() (string, bool) {
	return "", true
}

func (b *MockChainClient) GetChain() common.Chain {
	return common.BNBChain
}

func (b *MockChainClient) GetBlockScannerHeight() (int64, error) {
	return 0, nil
}

func (b *MockChainClient) GetLatestTxForVault(vault string) (string, string, error) {
	return "", "", nil
}

func (b *MockChainClient) Churn(pubKey common.PubKey, height int64) error {
	return nil
}

func (b *MockChainClient) BroadcastTx(_ stypes.TxOutItem, tx []byte) (string, error) {
	b.broadcastCount += 1
	if b.broadcastCount > b.broadcastFailCount {
		return "", nil
	}
	return "", fmt.Errorf("broadcast failed")
}

func (b *MockChainClient) GetAddress(poolPubKey common.PubKey) string {
	return "0dd3d0a4a6eacc98cc4894791702e46c270bde76"
}

func (b *MockChainClient) GetAccount(poolPubKey common.PubKey, _ *big.Int) (common.Account, error) {
	return b.account, nil
}

func (b *MockChainClient) GetVaultAccount(_ types2.Vault, _ *big.Int) (common.Account, error) {
	return b.account, nil
}

func (b *MockChainClient) GetAccountByAddress(address string, _ *big.Int) (common.Account, error) {
	return b.account, nil
}

func (b *MockChainClient) GetPubKey() crypto.PubKey {
	return nil
}

func (b *MockChainClient) OnObservedTxIn(txIn types.TxInItem, blockHeight int64) {
}

func (b *MockChainClient) Start(globalTxsQueue chan stypes.TxIn, globalErrataQueue chan stypes.ErrataBlock, exInfoDispatcher btypes.ExInfoDispatcher) {
}

func (b *MockChainClient) Stop() {}
func (b *MockChainClient) ConfirmationCountReady(txIn stypes.TxIn) bool {
	return true
}

func (b *MockChainClient) GetConfirmationCount(txIn stypes.TxIn) int64 {
	return 0
}

////////////////////////////////////////////////////////////////////////////////////////
// Tests
////////////////////////////////////////////////////////////////////////////////////////

var m *metrics.Metrics

func GetMetricForTest(c *C) *metrics.Metrics {
	if m == nil {
		var err error
		m, err = metrics.NewMetrics(config.BifrostMetricsConfiguration{
			Enabled:      false,
			ListenPort:   9000,
			ReadTimeout:  time.Second,
			WriteTimeout: time.Second,
			Chains:       common.Chains{common.BNBChain, common.ZECChain},
		})
		c.Assert(m, NotNil)
		c.Assert(err, IsNil)
	}
	return m
}

type SignSuite struct {
	thordir  string
	thorKeys *mayaclient.Keys
	bridge   mayaclient.MayachainBridge
	m        *metrics.Metrics
	rpcHost  string
	storage  *SignerStore
}

var _ = Suite(&SignSuite{})

func (s *SignSuite) SetUpSuite(c *C) {
	mayachain.SetupConfigForTest()
	s.m = GetMetricForTest(c)
	c.Assert(s.m, NotNil)
	ns := strconv.Itoa(time.Now().Nanosecond())
	types2.SetupConfigForTest()
	ctypes.Network = ctypes.TestNetwork
	c.Assert(os.Setenv("NET", "testnet"), IsNil)

	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		c.Logf("requestUri:%s", req.RequestURI)
		if strings.HasPrefix(req.RequestURI, "/txs") { // nolint
			_, err := rw.Write([]byte(`{ "jsonrpc": "2.0", "id": "", "result": { "height": "1", "txhash": "AAAA000000000000000000000000000000000000000000000000000000000000", "logs": [{"success": "true", "log": ""}] } }`))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/mayachain/lastblock/BNB") {
			_, err := rw.Write([]byte(`{ "jsonrpc": "2.0", "id": "", "result": { "chain": "BNB", "lastobservedin": "0", "lastsignedout": "0", "mayachain": "0" } }`))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/mayachain/lastblock") {
			_, err := rw.Write([]byte(`{ "jsonrpc": "2.0", "id": "", "result": { "chain": "mayachain", "lastobservedin": "0", "lastsignedout": "0", "mayachain": "0" } }`))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/auth/accounts/") {
			_, err := rw.Write([]byte(`{ "jsonrpc": "2.0", "id": "", "result": { "height": "0", "result": { "value": { "account_number": "0", "sequence": "0" } } } }`))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/thorchain/vaults/pubkeys") {
			_, err := rw.Write([]byte(`{ "jsonrpc": "2.0", "id": "", "result": { "asgard": ["tmayapub1addwnpepq2jgpsw2lalzuk7sgtmyakj7l6890f5cfpwjyfp8k4y4t7cw2vk8vvgpt43"], "yggdrasil": ["tmayapub1addwnpepqdqvd4r84lq9m54m5kk9sf4k6kdgavvch723pcgadulxd6ey9u70kujkcf2"] } }`))
			c.Assert(err, IsNil)
		} else if strings.HasPrefix(req.RequestURI, "/mayachain/keysign") {
			_, err := rw.Write([]byte(`{
			"chains": {
				"BNB": {
					"chain": "BNB",
					"hash": "",
					"height": "1",
					"tx_array": [
						{
							"chain": "BNB",
							"coin": {
								"amount": "10000000000",
								"asset": "BNB.BNB"
							},
							"in_hash": "ENULZOBGZHEKFOIBYRLLBELKFZVGXOBLTRQGTOWNDHMPZQMBLGJETOXJLHPVQIKY",
							"memo": "",
							"out_hash": "",
							"to": "tbnb145wcuncewfkuc4v6an0r9laswejygcul43c3wu",
							"vault_pubkey": "thorpub1addwnpepqfgfxharps79pqv8fv9ndqh90smw8c3slrtrssn58ryc5g3p9sx856x07yn"
						}
					]
				}
			}
		}
	`))
			c.Assert(err, IsNil)
		} else if strings.HasSuffix(req.RequestURI, "/signers") {
			_, err := rw.Write([]byte(`[
  "tmayapub1addwnpepqflvfv08t6qt95lmttd6wpf3ss8wx63e9vf6fvyuj2yy6nnyna5769e5dlr",
  "tmayapub1addwnpepq2flfr96skc5lkwdv0n5xjsnhmuju20x3zndgu42zd8dtkrud9m2vmzp38f",
  "tmayapub1addwnpepqwhnus6xs4208d4ynm05lv493amz3fexfjfx4vptntedd7k0ajlcu40le0r"
]`))
			c.Assert(err, IsNil)
		}
	}))

	s.thordir = filepath.Join(os.TempDir(), ns, ".thorcli")
	split := strings.SplitAfter(server.URL, ":")
	s.rpcHost = split[len(split)-1]
	cfg := config.BifrostClientConfiguration{
		ChainID:         "mayachain",
		ChainHost:       "localhost:" + s.rpcHost,
		SignerName:      "bob",
		SignerPasswd:    "1passw0rd1",
		ChainHomeFolder: s.thordir,
	}

	kb := cKeys.NewInMemory()
	_, _, err := kb.NewMnemonic(cfg.SignerName, cKeys.English, cmd.BASEChainHDPath, cfg.SignerPasswd, hd.Secp256k1)
	c.Assert(err, IsNil)
	s.thorKeys = mayaclient.NewKeysWithKeybase(kb, cfg.SignerName, cfg.SignerPasswd)
	c.Assert(err, IsNil)
	s.bridge, err = mayaclient.NewMayachainBridge(cfg, s.m, s.thorKeys)
	c.Assert(err, IsNil)
	s.storage, err = NewSignerStore("", config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
	c.Assert(err, IsNil)
}

func (s *SignSuite) TearDownSuite(c *C) {
	c.Assert(os.Unsetenv("NET"), IsNil)

	if err := os.RemoveAll(s.thordir); err != nil {
		c.Error(err)
	}

	if err := os.RemoveAll("signer_data"); err != nil {
		c.Error(err)
	}
	tempPath := filepath.Join(os.TempDir(), "/var/data/bifrost/signer")
	if err := os.RemoveAll(tempPath); err != nil {
		c.Error(err)
	}

	if err := os.RemoveAll("signer/var"); err != nil {
		c.Error(err)
	}
}

func (s *SignSuite) TestHandleYggReturn_Success_FeeSingleton(c *C) {
	sign := &Signer{
		chains: map[common.Chain]chainclients.ChainClient{
			common.BNBChain: &MockChainClient{
				account: common.Account{
					Coins: common.Coins{
						common.NewCoin(common.BNBAsset, cosmos.NewUint(1000000)),
					},
				},
			},
		},
		pubkeyMgr: pubkeymanager.NewMockPoolAddressValidator(),
	}
	input := `{ "chain": "BNB", "memo": "", "to": "tbnb1yycn4mh6ffwpjf584t8lpp7c27ghu03gpvqkfj", "coins": [] }`
	var item stypes.TxOutItem
	err := json.Unmarshal([]byte(input), &item)
	c.Check(err, IsNil)

	newItem, err := sign.handleYggReturn(12, item)
	c.Assert(err, IsNil)
	c.Check(newItem.Coins[0].Amount.Uint64(), Equals, uint64(1000000))
}

func (s *SignSuite) TestHandleYggReturn_Success_FeeMulti(c *C) {
	sign := &Signer{
		chains: map[common.Chain]chainclients.ChainClient{
			common.BNBChain: &MockChainClient{
				account: common.Account{
					Coins: common.Coins{
						common.NewCoin(common.BNBAsset, cosmos.NewUint(1000000)),
						common.NewCoin(common.BaseAsset(), cosmos.NewUint(1000000)),
					},
				},
			},
		},
		pubkeyMgr: pubkeymanager.NewMockPoolAddressValidator(),
	}
	input := `{ "chain": "BNB", "memo": "", "to": "tbnb1yycn4mh6ffwpjf584t8lpp7c27ghu03gpvqkfj", "coins": [] }`
	var item stypes.TxOutItem
	err := json.Unmarshal([]byte(input), &item)
	c.Check(err, IsNil)

	newItem, err := sign.handleYggReturn(22, item)
	c.Assert(err, IsNil)
	c.Check(newItem.Coins[0].Amount.Uint64(), Equals, uint64(1000000))
}

func (s *SignSuite) TestHandleYggReturn_Success_NotEnough(c *C) {
	sign := &Signer{
		chains: map[common.Chain]chainclients.ChainClient{
			common.BNBChain: &MockChainClient{
				account: common.Account{
					Coins: common.Coins{
						common.NewCoin(common.BNBAsset, cosmos.NewUint(0)),
					},
				},
			},
		},
		pubkeyMgr: pubkeymanager.NewMockPoolAddressValidator(),
	}
	input := `{ "chain": "BNB", "memo": "", "to": "tbnb1yycn4mh6ffwpjf584t8lpp7c27ghu03gpvqkfj", "coins": [] }`
	var item stypes.TxOutItem
	err := json.Unmarshal([]byte(input), &item)
	c.Check(err, IsNil)

	newItem, err := sign.handleYggReturn(33, item)
	c.Assert(err, IsNil)
	c.Check(newItem.Coins, HasLen, 0)
}

func (s *SignSuite) TestProcess(c *C) {
	cfg := config.BifrostSignerConfiguration{
		SignerDbPath: filepath.Join(os.TempDir(), "/var/data/bifrost/signer"),
		BlockScanner: config.BifrostBlockScannerConfiguration{
			RPCHost:                    "127.0.0.1:" + s.rpcHost,
			ChainID:                    "mayachain",
			StartBlockHeight:           1,
			EnforceBlockHeight:         true,
			BlockScanProcessors:        1,
			BlockHeightDiscoverBackoff: time.Second,
			BlockRetryInterval:         10 * time.Second,
		},
		RetryInterval: 2 * time.Second,
	}

	chains := map[common.Chain]chainclients.ChainClient{
		common.BNBChain: &MockChainClient{
			account: common.Account{
				Coins: common.Coins{
					common.NewCoin(common.BNBAsset, cosmos.NewUint(1000000)),
					common.NewCoin(common.BaseAsset(), cosmos.NewUint(1000000)),
				},
			},
		},
	}

	blockScan, err := NewThorchainBlockScan(cfg.BlockScanner, s.storage, s.bridge, s.m, pubkeymanager.NewMockPoolAddressValidator())
	c.Assert(err, IsNil)

	blockScanner, err := blockscanner.NewBlockScanner(cfg.BlockScanner, s.storage, m, s.bridge, blockScan)
	c.Assert(err, IsNil)

	sign := &Signer{
		logger:                log.With().Str("module", "signer").Logger(),
		cfg:                   cfg,
		wg:                    &sync.WaitGroup{},
		stopChan:              make(chan struct{}),
		blockScanner:          blockScanner,
		thorchainBlockScanner: blockScan,
		chains:                chains,
		m:                     s.m,
		storage:               s.storage,
		errCounter:            s.m.GetCounterVec(metrics.SignerError),
		pubkeyMgr:             pubkeymanager.NewMockPoolAddressValidator(),
		mayachainBridge:       s.bridge,
	}
	c.Assert(sign, NotNil)
	err = sign.Start()
	c.Assert(err, IsNil)
	time.Sleep(200 * time.Millisecond)
	// nolint
	go sign.Stop()
}

func (s *SignSuite) TestBroadcastRetry(c *C) {
	vaultPubKey, err := common.NewPubKey(pubkeymanager.MockPubkey)
	c.Assert(err, IsNil)

	// start a mock keysign
	msg := "foobar"
	tssServer := newFakeTss(msg, true)
	bridge := fakeBridge{s.bridge}
	keysign := newScheduledKeysignBridge(bridge)
	ks, err := tss.NewKeySign(tssServer, keysign)
	c.Assert(err, IsNil)
	ks.Start()

	// creat mock chain client and signer
	cc := &MockChainClient{ks: ks, keysign: keysign, broadcastFailCount: 2}
	sign := &Signer{
		chains: map[common.Chain]chainclients.ChainClient{
			common.BNBChain: cc,
		},
		pubkeyMgr:           pubkeymanager.NewMockPoolAddressValidator(),
		stopChan:            make(chan struct{}),
		wg:                  &sync.WaitGroup{},
		mayachainBridge:     bridge,
		constantsProvider:   NewConstantsProvider(bridge),
		tssKeysignMetricMgr: metrics.NewTssKeysignMetricMgr(),
		logger:              log.With().Str("module", "signer").Logger(),
	}

	// create a signer store with fake txouts
	sign.storage, err = NewSignerStore("", config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
	c.Assert(err, IsNil)
	err = sign.storage.Set(TxOutStoreItem{
		TxOutItem: stypes.TxOutItem{
			Chain:       common.BNBChain,
			ToAddress:   "tbnb1yycn4mh6ffwpjf584t8lpp7c27ghu03gpvqkfj",
			Memo:        msg,
			VaultPubKey: vaultPubKey,
			Coins: common.Coins{ // must be set or signer overrides memo
				common.NewCoin(common.BNBAsset, cosmos.NewUint(1000000)),
			},
		},
	})
	c.Assert(err, IsNil)

	// first attempt should fail broadcast and set signed tx
	sign.processTransactions()
	sign.pipeline.Wait()
	c.Assert(cc.signCount, Equals, 1)
	c.Assert(tssServer.counter, Equals, 1)
	c.Assert(cc.broadcastCount, Equals, 1)
	tois := sign.storage.List()
	c.Assert(err, IsNil)
	c.Assert(tois, HasLen, 1)
	c.Assert(tois[0].Checkpoint, IsNil)
	c.Assert(len(tois[0].SignedTx), Equals, 64)

	// second attempt should not sign and still fail broadcast
	sign.processTransactions()
	sign.pipeline.Wait()
	c.Assert(cc.signCount, Equals, 1)
	c.Assert(tssServer.counter, Equals, 1)
	c.Assert(cc.broadcastCount, Equals, 2)
	tois = sign.storage.List()
	c.Assert(err, IsNil)
	c.Assert(tois, HasLen, 1)
	c.Assert(tois[0].Checkpoint, IsNil)
	c.Assert(len(tois[0].SignedTx), Equals, 64)

	// third attempt should not sign and succeed broadcast
	sign.processTransactions()
	sign.pipeline.Wait()
	c.Assert(cc.signCount, Equals, 1)
	c.Assert(tssServer.counter, Equals, 1)
	c.Assert(cc.broadcastCount, Equals, 3)
	tois = sign.storage.List()
	c.Assert(err, IsNil)
	c.Assert(tois, HasLen, 0)

	// stop signer
	close(sign.stopChan)
	sign.wg.Wait()
	ks.Stop()
}

// An outbound to a blocked recipient is never signed or broadcast, whichever
// vault and height MAYAChain reschedules it to. It is discarded, so it does not
// hold up the next outbound.
//
// TODO: Remove with blockedOutboundRecipients (first release after 1.136.0 is active).
func (s *SignSuite) TestBlockedOutboundIsNotSigned(c *C) {
	vaultPubKey, err := common.NewPubKey(pubkeymanager.MockPubkey)
	c.Assert(err, IsNil)

	msg := "foobar"
	tssServer := newFakeTss(msg, true)
	bridge := fakeBridge{s.bridge}
	keysign := newScheduledKeysignBridge(bridge)
	ks, err := tss.NewKeySign(tssServer, keysign)
	c.Assert(err, IsNil)
	ks.Start()

	cc := &MockChainClient{ks: ks, keysign: keysign}
	sign := &Signer{
		chains: map[common.Chain]chainclients.ChainClient{
			common.BNBChain: cc,
		},
		pubkeyMgr:           pubkeymanager.NewMockPoolAddressValidator(),
		stopChan:            make(chan struct{}),
		wg:                  &sync.WaitGroup{},
		mayachainBridge:     bridge,
		constantsProvider:   NewConstantsProvider(bridge),
		tssKeysignMetricMgr: metrics.NewTssKeysignMetricMgr(),
		logger:              log.With().Str("module", "signer").Logger(),
	}
	sign.storage, err = NewSignerStore("", config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
	c.Assert(err, IsNil)

	outbound := func(inHash common.TxID) TxOutStoreItem {
		return TxOutStoreItem{
			TxOutItem: stypes.TxOutItem{
				Chain:       common.BNBChain,
				ToAddress:   "tbnb1yycn4mh6ffwpjf584t8lpp7c27ghu03gpvqkfj",
				Memo:        msg,
				VaultPubKey: vaultPubKey,
				InHash:      inHash,
				Coins: common.Coins{ // must be set or signer overrides memo
					common.NewCoin(common.BNBAsset, cosmos.NewUint(1000000)),
				},
			},
		}
	}

	// any THOR outbound to a blocked recipient is blocked, whatever its inbound,
	// vault or height
	const blockedRecipient = "thor1h8mws2f67hd4ylxctezpvp9n238l0mer7t239r"
	toBlocked := func(inHash common.TxID) TxOutStoreItem {
		item := outbound(inHash)
		item.TxOutItem.Chain = common.THORChain
		item.TxOutItem.ToAddress = blockedRecipient
		return item
	}
	// one of the refunds that are in the queue today
	queued := toBlocked("A522D197DC270B26783C931B8D016462C04223EEC2AEA0A55B2471B5DFD3FFF4")
	c.Assert(isBlockedOutbound(queued.TxOutItem), Equals, true)
	c.Assert(isBlockedOutbound(toBlocked(types2.GetRandomTxHash()).TxOutItem), Equals, true)
	upperCase := queued.TxOutItem
	upperCase.ToAddress = common.Address(strings.ToUpper(blockedRecipient))
	c.Assert(isBlockedOutbound(upperCase), Equals, true)
	// the recipient is blocked on its own chain only, and no other recipient is
	otherChain := queued.TxOutItem
	otherChain.Chain = common.BNBChain
	c.Assert(isBlockedOutbound(otherChain), Equals, false)
	otherRecipient := queued.TxOutItem
	otherRecipient.ToAddress = "thor1je69q7dy0ttka3ss8r47uq094m2lh4fd0d4n6q"
	c.Assert(isBlockedOutbound(otherRecipient), Equals, false)
	c.Assert(isBlockedOutbound(outbound(types2.GetRandomTxHash()).TxOutItem), Equals, false)

	// a blocked outbound is discarded without a keysign or a broadcast
	c.Assert(sign.storage.Set(queued), IsNil)
	sign.processTransactions()
	sign.pipeline.Wait()
	c.Assert(cc.signCount, Equals, 0)
	c.Assert(tssServer.counter, Equals, 0)
	c.Assert(cc.broadcastCount, Equals, 0)
	c.Assert(sign.storage.List(), HasLen, 0)

	// and again after MAYAChain reschedules it to a later height
	queued.Height = 300
	queued.TxOutItem.Height = 300
	c.Assert(sign.storage.Set(queued), IsNil)
	sign.processTransactions()
	sign.pipeline.Wait()
	c.Assert(cc.signCount, Equals, 0)
	c.Assert(cc.broadcastCount, Equals, 0)
	c.Assert(sign.storage.List(), HasLen, 0)

	// and a new outbound to the address, for an inbound that is not queued today
	c.Assert(sign.storage.Set(toBlocked(types2.GetRandomTxHash())), IsNil)
	sign.processTransactions()
	sign.pipeline.Wait()
	c.Assert(cc.signCount, Equals, 0)
	c.Assert(cc.broadcastCount, Equals, 0)
	c.Assert(sign.storage.List(), HasLen, 0)

	// an outbound to any other recipient is signed and broadcast
	c.Assert(sign.storage.Set(outbound(types2.GetRandomTxHash())), IsNil)
	sign.processTransactions()
	sign.pipeline.Wait()
	c.Assert(cc.signCount, Equals, 1)
	c.Assert(tssServer.counter, Equals, 1)
	c.Assert(cc.broadcastCount, Equals, 1)
	c.Assert(sign.storage.List(), HasLen, 0)

	close(sign.stopChan)
	sign.wg.Wait()
	ks.Stop()
}

func (s *SignSuite) TestRound7Retry(c *C) {
	vaultPubKey, err := common.NewPubKey(pubkeymanager.MockPubkey)
	c.Assert(err, IsNil)

	// start a mock keysign, succeeds on 5th try
	msg := "foobar"
	tssServer := newFakeTss(msg, false)
	bridge := fakeBridge{s.bridge}
	keysign := newScheduledKeysignBridge(bridge)
	ks, err := tss.NewKeySign(tssServer, keysign)
	c.Assert(err, IsNil)
	ks.Start()

	// creat mock chain client and signer
	cc := &MockChainClient{ks: ks, keysign: keysign}
	sign := &Signer{
		chains: map[common.Chain]chainclients.ChainClient{
			common.BNBChain: cc,
		},
		pubkeyMgr:           pubkeymanager.NewMockPoolAddressValidator(),
		stopChan:            make(chan struct{}),
		wg:                  &sync.WaitGroup{},
		mayachainBridge:     bridge,
		constantsProvider:   NewConstantsProvider(bridge),
		tssKeysignMetricMgr: metrics.NewTssKeysignMetricMgr(),
		logger:              log.With().Str("module", "signer").Logger(),
	}

	// create a signer store with fake txouts
	sign.storage, err = NewSignerStore("", config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
	c.Assert(err, IsNil)
	err = sign.storage.Set(TxOutStoreItem{
		TxOutItem: stypes.TxOutItem{
			Chain:       common.BNBChain,
			ToAddress:   "tbnb1yycn4mh6ffwpjf584t8lpp7c27ghu03gpvqkfj",
			Memo:        msg,
			VaultPubKey: vaultPubKey,
			Coins: common.Coins{ // must be set or signer overrides memo
				common.NewCoin(common.BNBAsset, cosmos.NewUint(1000000)),
			},
		},
	})
	c.Assert(err, IsNil)
	err = sign.storage.Set(TxOutStoreItem{
		TxOutItem: stypes.TxOutItem{
			Chain:       common.BNBChain,
			ToAddress:   "tbnb145wcuncewfkuc4v6an0r9laswejygcul43c3wu",
			Memo:        msg,
			VaultPubKey: vaultPubKey,
			Coins: common.Coins{ // must be set or signer overrides memo
				common.NewCoin(common.BNBAsset, cosmos.NewUint(1000000)),
			},
		},
	})
	c.Assert(err, IsNil)
	err = sign.storage.Set(TxOutStoreItem{
		TxOutItem: stypes.TxOutItem{
			Chain:       common.BNBChain,
			ToAddress:   "tbnb1yxfyeda8pnlxlmx0z3cwx74w9xevspwdpzdxpj",
			Memo:        msg,
			VaultPubKey: vaultPubKey,
			Coins: common.Coins{ // must be set or signer overrides memo
				common.NewCoin(common.BNBAsset, cosmos.NewUint(1000000)),
			},
		},
	})
	c.Assert(err, IsNil)

	// this will be ignored entirely since the vault pubkey is different
	err = sign.storage.Set(TxOutStoreItem{
		TxOutItem: stypes.TxOutItem{
			Chain:       common.BNBChain,
			ToAddress:   "tbnb145wcuncewfkuc4v6an0r9laswejygcul43c3wu",
			Memo:        msg,
			VaultPubKey: "tmayapub1addwnpepqfup3y8p0egd7ml7vrnlxgl3wvnp89mpn0tjpj0p2nm2gh0n9hlrv9mjq5h",
			Coins: common.Coins{ // must be set or signer overrides memo
				common.NewCoin(common.BNBAsset, cosmos.NewUint(1000000)),
			},
		},
	})
	c.Assert(err, IsNil)

	// create the same on different chain, should move independently
	msg2 := "foobar2"
	tssServer2 := newFakeTss(msg2, true) // this one succeeds on first try
	bridge2 := fakeBridge{s.bridge}
	keysign2 := newScheduledKeysignBridge(bridge2)
	ks2, err := tss.NewKeySign(tssServer2, keysign2)
	c.Assert(err, IsNil)
	ks2.Start()
	cc2 := &MockChainClient{ks: ks2, keysign: keysign2}
	sign.chains[common.BTCChain] = cc2
	tois2 := TxOutStoreItem{
		TxOutItem: stypes.TxOutItem{
			Chain:       common.BTCChain,
			ToAddress:   "tbtc1yycn4mh6ffwpjf584t8lpp7c27ghu03gpvqkfj",
			VaultPubKey: vaultPubKey,
			Memo:        msg2,
			Coins: common.Coins{
				common.NewCoin(common.BTCAsset, cosmos.NewUint(1000000)),
			},
		},
	}
	err = sign.storage.Set(tois2)
	c.Assert(err, IsNil)

	// first round only btc tx should go through
	sign.processTransactions()
	sign.pipeline.Wait()
	c.Assert(cc.signCount, Equals, 1)
	c.Assert(cc.broadcastCount, Equals, 0)
	c.Assert(tssServer.counter, Equals, 1)
	c.Assert(cc2.signCount, Equals, 1)
	c.Assert(cc2.broadcastCount, Equals, 1)
	c.Assert(tssServer2.counter, Equals, 1)

	// all bnb txs should be remaining, first marked round 7
	tois := sign.storage.List()
	c.Assert(len(tois), Equals, 3)
	c.Assert(tois[0].Round7Retry, Equals, true)
	c.Assert(bytes.Equal(tois[0].Checkpoint, []byte(msg)), Equals, true)
	c.Assert(tois[1].Round7Retry, Equals, false)
	c.Assert(tois[2].Round7Retry, Equals, false)

	// process transactions 3 more times
	cc.assertCheckpoint = true // the following signs should pass checkpoint
	for i := 0; i < 3; i++ {
		sign.processTransactions()
		sign.pipeline.Wait()
	}

	// first bnb tx should have been retried 3 times, no broadcast yet
	c.Assert(cc.signCount, Equals, 4)
	c.Assert(cc.broadcastCount, Equals, 0)
	c.Assert(tssServer.counter, Equals, 4)

	// this round should sign and broadcast the round 7 retry
	sign.processTransactions()
	sign.pipeline.Wait()
	c.Assert(cc.signCount, Equals, 5)
	c.Assert(cc.broadcastCount, Equals, 1)
	c.Assert(tssServer.counter, Equals, 5)
	tois = sign.storage.List()
	c.Assert(len(tois), Equals, 2)
	c.Assert(tois[0].Round7Retry, Equals, false)
	c.Assert(tois[1].Round7Retry, Equals, false)

	// the next 2 rounds should sign and broadcast the remaining
	cc.assertCheckpoint = false // the following signs should not pass checkpoint

	// only processes 1 per vault/chain in the pipeline
	sign.processTransactions()
	sign.pipeline.Wait()
	c.Assert(cc.signCount, Equals, 6)
	c.Assert(cc.broadcastCount, Equals, 2)
	c.Assert(tssServer.counter, Equals, 6)
	c.Assert(len(sign.storage.List()), Equals, 1)

	// last one
	sign.processTransactions()
	sign.pipeline.Wait()
	c.Assert(cc.signCount, Equals, 7)
	c.Assert(cc.broadcastCount, Equals, 3)
	c.Assert(tssServer.counter, Equals, 7)
	c.Assert(len(sign.storage.List()), Equals, 0)

	// nothing more should have happened on btc
	for i := 0; i < 3; i++ {
		sign.processTransactions()
		sign.pipeline.Wait()
	}
	c.Assert(cc.signCount, Equals, 7)
	c.Assert(cc.broadcastCount, Equals, 3)
	c.Assert(tssServer.counter, Equals, 7)
	c.Assert(cc2.signCount, Equals, 1)
	c.Assert(cc2.broadcastCount, Equals, 1)
	c.Assert(tssServer2.counter, Equals, 1)
	c.Assert(len(sign.storage.List()), Equals, 0)

	// stop signer
	close(sign.stopChan)
	sign.wg.Wait()
	ks.Stop()
	ks2.Stop()
}

func (s *SignSuite) TestNonTerminalSignFailurePersistsCheckpoint(c *C) {
	vaultPubKey, err := common.NewPubKey(pubkeymanager.MockPubkey)
	c.Assert(err, IsNil)

	// first keysign fails in a non-terminal round, the second succeeds
	msg := "foobar"
	success := newFakeTss(msg, true).fixed
	tssServer := &fakeTssServer{
		results: map[int]keysign.Response{
			1: {
				Status: 2, // 2 is fail
				Blame: blame.Blame{
					Round:      tssMessages.KEYSIGN3,
					BlameNodes: []blame.Node{{Pubkey: "node1"}},
				},
			},
			2: *success,
		},
	}
	bridge := fakeBridge{s.bridge}
	keysign := newScheduledKeysignBridge(bridge)
	ks, err := tss.NewKeySign(tssServer, keysign)
	c.Assert(err, IsNil)
	ks.Start()

	cc := &MockChainClient{ks: ks, keysign: keysign}
	sign := &Signer{
		chains: map[common.Chain]chainclients.ChainClient{
			common.BNBChain: cc,
		},
		pubkeyMgr:           pubkeymanager.NewMockPoolAddressValidator(),
		stopChan:            make(chan struct{}),
		wg:                  &sync.WaitGroup{},
		mayachainBridge:     bridge,
		constantsProvider:   NewConstantsProvider(bridge),
		tssKeysignMetricMgr: metrics.NewTssKeysignMetricMgr(),
		logger:              log.With().Str("module", "signer").Logger(),
	}
	sign.storage, err = NewSignerStore("", config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
	c.Assert(err, IsNil)
	err = sign.storage.Set(TxOutStoreItem{
		TxOutItem: stypes.TxOutItem{
			Chain:       common.BNBChain,
			ToAddress:   "tbnb1yycn4mh6ffwpjf584t8lpp7c27ghu03gpvqkfj",
			Memo:        msg,
			VaultPubKey: vaultPubKey,
			Coins: common.Coins{ // must be set or signer overrides memo
				common.NewCoin(common.BNBAsset, cosmos.NewUint(1000000)),
			},
		},
	})
	c.Assert(err, IsNil)

	// non-terminal failure: checkpoint must be persisted, without the terminal retry flag
	sign.processTransactions()
	sign.pipeline.Wait()
	c.Assert(cc.signCount, Equals, 1)
	c.Assert(cc.broadcastCount, Equals, 0)
	tois := sign.storage.List()
	c.Assert(tois, HasLen, 1)
	c.Assert(tois[0].Round7Retry, Equals, false)
	c.Assert(bytes.Equal(tois[0].Checkpoint, []byte(msg)), Equals, true)

	// retry must rebuild from the persisted checkpoint
	cc.assertCheckpoint = true
	sign.processTransactions()
	sign.pipeline.Wait()
	c.Assert(cc.signCount, Equals, 2)
	c.Assert(cc.broadcastCount, Equals, 1)
	c.Assert(sign.storage.List(), HasLen, 0)

	close(sign.stopChan)
	sign.wg.Wait()
	ks.Stop()
}

// signedPayloadClient inspects the durable record at the broadcast boundary.
type signedPayloadClient struct {
	MockChainClient
	chain       common.Chain
	payload     []byte
	checkpoint  []byte
	observation *types.TxInItem
	broadcast   func(types.TxOutItem, []byte) (string, error)
}

func (b *signedPayloadClient) GetChain() common.Chain { return b.chain }

func (b *signedPayloadClient) SignTx(types.TxOutItem, int64) ([]byte, []byte, *types.TxInItem, error) {
	b.signCount++
	return b.payload, b.checkpoint, b.observation, nil
}

func (b *signedPayloadClient) BroadcastTx(tx types.TxOutItem, payload []byte) (string, error) {
	b.broadcastCount++
	return b.broadcast(tx, payload)
}

type failedSignedPayloadStorage struct{ SignerStorage }

func (*failedSignedPayloadStorage) Set(TxOutStoreItem) error {
	return errors.New("signed payload write unavailable")
}

func (s *SignSuite) signedPayloadSigner(c *C, chain common.Chain, storage SignerStorage) (*Signer, *signedPayloadClient, TxOutStoreItem) {
	vaultPubKey := types2.GetRandomPubKey()
	bridge := fakeBridge{s.bridge}
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(bridge, s.m)
	c.Assert(err, IsNil)
	pubkeyMgr.AddPubKey(vaultPubKey, common.EmptyPubKey, true)
	cc := &signedPayloadClient{
		chain:       chain,
		payload:     []byte("original signed payload"),
		checkpoint:  []byte("original signing checkpoint"),
		observation: &types.TxInItem{Tx: "original transaction"},
	}
	sign := &Signer{
		logger:            log.With().Str("module", "signed-payload-test").Logger(),
		mayachainBridge:   bridge,
		constantsProvider: NewConstantsProvider(bridge),
		chains:            map[common.Chain]chainclients.ChainClient{chain: cc},
		pubkeyMgr:         pubkeyMgr,
		m:                 s.m,
		storage:           storage,
		localPubKeyECDSA:  vaultPubKey,
	}
	item := NewTxOutStoreItem(90, types.TxOutItem{
		Chain:       chain,
		VaultPubKey: vaultPubKey,
		ToAddress:   "test-destination",
		Memo:        "OUT:original",
		Coins:       common.NewCoins(common.NewCoin(chain.GetGasAsset(), cosmos.NewUint(100000))),
	}, 0)
	return sign, cc, item
}

func (s *SignSuite) TestSignedPayloadPersistenceFailure(c *C) {
	for _, chain := range []common.Chain{common.ZECChain, common.BNBChain} {
		storage, err := NewSignerStore("", config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
		c.Assert(err, IsNil)
		defer storage.Close()
		sign, cc, item := s.signedPayloadSigner(c, chain, &failedSignedPayloadStorage{storage})
		c.Assert(storage.Set(item), IsNil)
		cc.broadcast = func(types.TxOutItem, []byte) (string, error) { return "broadcast transaction", nil }
		sign.processTransaction(item)
		c.Assert(cc.signCount, Equals, 1)
		if chain.Equals(common.ZECChain) {
			// A failed durable write must leave the outbound pending and never
			// publish the signed bytes.
			c.Assert(cc.broadcastCount, Equals, 0)
			items := storage.List()
			c.Assert(items, HasLen, 1)
			c.Assert(items[0].SignedTx, HasLen, 0)
			c.Assert(items[0].Checkpoint, HasLen, 0)
			c.Assert(items[0].Observation, IsNil)
		} else {
			// Preserve the existing behavior of the shared signer for other chains.
			c.Assert(cc.broadcastCount, Equals, 1)
			c.Assert(storage.List(), HasLen, 0)
		}
	}
}

func (s *SignSuite) TestSignedPayloadCheckpointAndRestart(c *C) {
	for _, chain := range []common.Chain{common.ZECChain, common.BNBChain} {
		folder := c.MkDir()
		storage, err := NewSignerStore(folder, config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
		c.Assert(err, IsNil)
		defer storage.Close()
		sign, cc, item := s.signedPayloadSigner(c, chain, storage)
		c.Assert(storage.Set(item), IsNil)
		var expectedCheckpoint []byte
		if chain.Equals(common.ZECChain) {
			expectedCheckpoint = append([]byte(nil), cc.checkpoint...)
		}
		expectedPayload := append([]byte(nil), cc.payload...)
		expectedObservation := *cc.observation
		var atBroadcast TxOutStoreItem
		var broadcastCheckpoint, broadcastPayload []byte
		var readErr error
		cc.broadcast = func(tx types.TxOutItem, payload []byte) (string, error) {
			atBroadcast, readErr = sign.storage.Get(item.Key())
			broadcastCheckpoint = append([]byte(nil), tx.Checkpoint...)
			broadcastPayload = append([]byte(nil), payload...)
			if cc.broadcastCount == 1 {
				return "", errors.New("ambiguous broadcast response")
			}
			return "original transaction", nil
		}
		assertBroadcastRecord := func() {
			c.Assert(readErr, IsNil)
			c.Assert(atBroadcast.SignedTx, DeepEquals, expectedPayload)
			c.Assert(atBroadcast.Checkpoint, DeepEquals, expectedCheckpoint)
			c.Assert(atBroadcast.Observation, DeepEquals, &expectedObservation)
			c.Assert(broadcastCheckpoint, DeepEquals, expectedCheckpoint)
			c.Assert(broadcastPayload, DeepEquals, expectedPayload)
		}
		sign.processTransaction(item)
		assertBroadcastRecord()
		c.Assert(cc.signCount, Equals, 1)
		c.Assert(cc.broadcastCount, Equals, 1)
		c.Assert(storage.List(), HasLen, 1)

		// Reload the encrypted store as a restarted signer would. A fresh
		// signature would deliberately produce a different payload/checkpoint.
		c.Assert(storage.Close(), IsNil)
		reopened, err := NewSignerStore(folder, config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
		c.Assert(err, IsNil)
		defer reopened.Close()
		sign.storage = reopened
		cc.payload = []byte("different payload if signed again")
		cc.checkpoint = []byte("different checkpoint if signed again")
		cc.observation = &types.TxInItem{Tx: "different observation if signed again"}
		stored, err := reopened.Get(item.Key())
		c.Assert(err, IsNil)
		sign.processTransaction(stored)
		assertBroadcastRecord()
		c.Assert(cc.signCount, Equals, 1)
		c.Assert(cc.broadcastCount, Equals, 2)
		c.Assert(reopened.List(), HasLen, 0)
	}
}

func (s *SignSuite) TestProcessTransactionTimeoutHoldsLaneUntilAttemptFinishes(c *C) {
	storage, err := NewSignerStore("", config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
	c.Assert(err, IsNil)
	defer storage.Close()
	sign, cc, item := s.signedPayloadSigner(c, common.BNBChain, storage)
	c.Assert(storage.Set(item), IsNil)

	// the broadcast hangs past the sign and broadcast deadline
	release := make(chan struct{})
	done := make(chan struct{})
	cc.broadcast = func(types.TxOutItem, []byte) (string, error) {
		defer close(done)
		<-release
		return "", errors.New("broadcast released")
	}
	original := signAndBroadcastTimeout
	signAndBroadcastTimeout = 50 * time.Millisecond
	defer func() { signAndBroadcastTimeout = original }()

	returned := make(chan struct{})
	go func() {
		defer close(returned)
		c.Check(func() { sign.processTransaction(item) }, Not(PanicMatches), ".*")
	}()

	// past the deadline the lane stays held while the attempt is still running
	select {
	case <-returned:
		c.Fatal("processTransaction returned while the timed out attempt was still running")
	case <-time.After(10 * signAndBroadcastTimeout):
	}

	// once the attempt finishes the lane is released
	close(release)
	<-done
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		c.Fatal("processTransaction did not return after the attempt finished")
	}

	// the item stays in the store to be retried
	c.Assert(storage.List(), HasLen, 1)
}

// slowSignClient blocks in SignTx until released, then returns its checkpoint
// with the configured error, as a keysign that outlives the deadline would.
type slowSignClient struct {
	signedPayloadClient
	release chan struct{}
	signErr error
}

func (b *slowSignClient) SignTx(types.TxOutItem, int64) ([]byte, []byte, *types.TxInItem, error) {
	b.signCount++
	<-b.release
	if b.signErr != nil {
		return nil, b.checkpoint, nil, b.signErr
	}
	return b.payload, b.checkpoint, b.observation, nil
}

// failingSignClient fails SignTx with signErr and returns its checkpoint, as a
// UTXO client does when a keysign of one of its inputs fails.
type failingSignClient struct {
	signedPayloadClient
	signErr error
}

func (b *failingSignClient) SignTx(types.TxOutItem, int64) ([]byte, []byte, *types.TxInItem, error) {
	b.signCount++
	return nil, b.checkpoint, nil, b.signErr
}

// A UTXO tx signs its inputs in parallel and joins their errors in the order the
// keysigns finished in. A terminal-round failure of any input marks the item for
// the checkpoint retry, not only when it comes first.
func (s *SignSuite) TestTerminalRoundInAnyInputSetsRound7Retry(c *C) {
	input := func(round string) error {
		ksErr := tss.NewKeysignError(types2.Blame{FailReason: "timeout", Round: round, BlameNodes: []types2.Node{{Pubkey: "node1"}}})
		return fmt.Errorf("fail to get witness: %w", fmt.Errorf("fail to tss sign: %w", ksErr))
	}
	early, terminal := input(tssMessages.KEYSIGN3), input(tssMessages.KEYSIGN9)

	for _, tc := range []struct {
		name  string
		errs  []error
		retry bool
	}{
		{"early first", []error{early, terminal}, true},
		{"terminal first", []error{terminal, early}, true},
		{"early only", []error{early, early}, false},
	} {
		storage, err := NewSignerStore("", config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
		c.Assert(err, IsNil)
		sign, base, item := s.signedPayloadSigner(c, common.BNBChain, storage)
		cc := &failingSignClient{
			signedPayloadClient: *base,
			signErr:             fmt.Errorf("fail to sign the message: %w", multierror.Append(nil, tc.errs...)),
		}
		sign.chains[common.BNBChain] = cc
		c.Assert(storage.Set(item), IsNil)

		sign.processTransaction(item)
		c.Assert(cc.signCount, Equals, 1, Commentf(tc.name))
		stored, err := storage.Get(item.Key())
		c.Assert(err, IsNil, Commentf(tc.name))
		c.Assert(stored.Round7Retry, Equals, tc.retry, Commentf(tc.name))
		c.Assert(stored.Checkpoint, DeepEquals, cc.checkpoint, Commentf(tc.name))
		storage.Close()
	}
}

func (s *SignSuite) TestProcessTransactionTimeoutUsesLateAttemptOutcome(c *C) {
	original := signAndBroadcastTimeout
	signAndBroadcastTimeout = 50 * time.Millisecond
	defer func() { signAndBroadcastTimeout = original }()

	run := func(signErr error) (*slowSignClient, SignerStorage, TxOutStoreItem) {
		storage, err := NewSignerStore("", config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
		c.Assert(err, IsNil)
		sign, base, item := s.signedPayloadSigner(c, common.BNBChain, storage)
		cc := &slowSignClient{signedPayloadClient: *base, release: make(chan struct{}), signErr: signErr}
		cc.checkpoint = []byte("late attempt checkpoint")
		cc.broadcast = func(types.TxOutItem, []byte) (string, error) { return "late broadcast", nil }
		sign.chains[common.BNBChain] = cc
		c.Assert(storage.Set(item), IsNil)

		returned := make(chan struct{})
		go func() {
			defer close(returned)
			sign.processTransaction(item)
		}()
		// release the attempt only after the deadline has passed
		time.Sleep(5 * signAndBroadcastTimeout)
		close(cc.release)
		select {
		case <-returned:
		case <-time.After(5 * time.Second):
			c.Fatal("processTransaction did not return after the attempt finished")
		}
		return cc, storage, item
	}

	// a keysign that fails after the deadline must still persist its checkpoint,
	// so the retry rebuilds the same transaction instead of picking new inputs
	cc, storage, item := run(tss.NewKeysignError(types2.Blame{FailReason: "timeout", Round: tssMessages.KEYSIGN3}))
	defer storage.Close()
	c.Assert(cc.signCount, Equals, 1)
	c.Assert(cc.broadcastCount, Equals, 0)
	stored, err := storage.Get(item.Key())
	c.Assert(err, IsNil)
	c.Assert(stored.Checkpoint, DeepEquals, []byte("late attempt checkpoint"))

	// an attempt that succeeds after the deadline is final: the item is removed
	// and never signed again
	cc, storage2, _ := run(nil)
	defer storage2.Close()
	c.Assert(cc.signCount, Equals, 1)
	c.Assert(cc.broadcastCount, Equals, 1)
	c.Assert(storage2.List(), HasLen, 0)
}
