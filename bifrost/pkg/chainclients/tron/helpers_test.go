package tron

import (
	"crypto/ecdsa"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blang/semver"
	ecrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/rs/zerolog/log"
	"github.com/tendermint/tendermint/crypto/secp256k1"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/common/tokenlist"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/constants"
	ttypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// ---------------------------------------------------------------- fake java-tron

type fakeTron struct {
	*httptest.Server
	mu           sync.Mutex
	headNum      int64
	headTs       int64
	blocks       map[int64]string
	receipts     map[string]string
	onChain      map[string]bool   // solidified with SUCCESS
	onChainTx    map[string]string // solidified, full gettransactionbyid answer
	accounts     map[string]string
	params       string
	constant     func(req map[string]any) string
	broadcast    func(hexTx string) string
	fail         map[string]bool
	calls        map[string]int
	broadcastTxs []string
	onCall       func(path, value string) // runs before the answer, under mu
}

func newFakeTron(t *testing.T) *fakeTron {
	f := &fakeTron{
		headNum: 2000, headTs: 1_700_000_000_000,
		blocks: map[int64]string{}, receipts: map[string]string{}, onChain: map[string]bool{}, onChainTx: map[string]string{},
		accounts: map[string]string{}, fail: map[string]bool{}, calls: map[string]int{},
		params: `{"chainParameter":[{"key":"getMemoFee","value":1000000},{"key":"getEnergyFee","value":100},{"key":"getTransactionFee","value":1000}]}`,
		constant: func(map[string]any) string {
			return `{"result":{"result":true},"energy_used":30000,"constant_result":["0000000000000000000000000000000000000000000000000000000000000001"],"transaction":{"ret":[{}]}}`
		},
		broadcast: func(string) string { return `{"result":true}` },
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeTron) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	req := map[string]any{}
	_ = json.Unmarshal(body, &req)
	str := func(k string) string { v, _ := req[k].(string); return v }
	path := strings.TrimPrefix(r.URL.Path, "/")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[path]++
	if f.onCall != nil {
		f.onCall(path, str("value"))
	}
	if f.fail[path] {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	out := "{}"
	switch path {
	case "walletsolidity/getnowblock":
		out = blockJSON(f.headNum, f.headTs)
	case "walletsolidity/getblockbynum":
		num, _ := req["num"].(float64)
		n := int64(num)
		if b, ok := f.blocks[n]; ok {
			out = b
		}
	case "walletsolidity/gettransactioninfobyid":
		if rc, ok := f.receipts[str("value")]; ok {
			out = rc
		}
	case "walletsolidity/gettransactionbyid":
		id := str("value")
		if tx, ok := f.onChainTx[id]; ok {
			out = tx
		} else if f.onChain[id] {
			out = fmt.Sprintf(`{"txID":%q,"ret":[{"contractRet":"SUCCESS"}]}`, id)
		}
	case "walletsolidity/getaccount":
		if a, ok := f.accounts[str("address")]; ok {
			out = a
		}
	case "walletsolidity/triggerconstantcontract":
		out = f.constant(req)
	case "wallet/getchainparameters":
		out = f.params
	case "wallet/broadcasthex":
		h := str("transaction")
		f.broadcastTxs = append(f.broadcastTxs, h)
		out = f.broadcast(h)
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_, _ = w.Write([]byte(out))
}

func (f *fakeTron) set(fn func(f *fakeTron)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeTron) callCount(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[path]
}

func blockID(n int64) string {
	return fmt.Sprintf("%016x%048x", n, n*7919+1)
}

func blockJSON(n, ts int64, txs ...string) string {
	return fmt.Sprintf(`{"blockID":%q,"block_header":{"raw_data":{"number":%d,"timestamp":%d}},"transactions":[%s]}`,
		blockID(n), n, ts, strings.Join(txs, ","))
}

func trxTxJSON(txid, owner, to string, amount int64, memo, ret string) string {
	return fmt.Sprintf(`{"txID":%q,"ret":[{"contractRet":%q}],"raw_data":{"data":%q,"contract":[{"type":"TransferContract","parameter":{"value":{"owner_address":%q,"to_address":%q,"amount":%d}}}]}}`,
		txid, ret, hex.EncodeToString([]byte(memo)), owner, to, amount)
}

func triggerTxJSON(txid, owner, contract, data, memo, ret string, callValue int64) string {
	return fmt.Sprintf(`{"txID":%q,"ret":[{"contractRet":%q}],"raw_data":{"data":%q,"contract":[{"type":"TriggerSmartContract","parameter":{"value":{"owner_address":%q,"contract_address":%q,"data":%q,"call_value":%d}}}]}}`,
		txid, ret, hex.EncodeToString([]byte(memo)), owner, contract, data, callValue)
}

func receiptJSON(txid string, block, fee int64, receiptResult string, logs ...string) string {
	return fmt.Sprintf(`{"id":%q,"fee":%d,"blockNumber":%d,"receipt":{"result":%q},"log":[%s]}`,
		txid, fee, block, receiptResult, strings.Join(logs, ","))
}

func transferLogJSON(token, from, to []byte, value *big.Int) string {
	word := func(b []byte) string { return fmt.Sprintf("%064x", new(big.Int).SetBytes(b)) }
	return fmt.Sprintf(`{"address":%q,"topics":[%q,%q,%q],"data":%q}`,
		hex.EncodeToString(token[1:]), hex.EncodeToString(transferEventTopic), word(from[1:]), word(to[1:]), fmt.Sprintf("%064x", value))
}

func txid(n int) string { return fmt.Sprintf("%064x", n) }

// ---------------------------------------------------------------- fake bridge

type feePost struct {
	height     int64
	size, rate uint64
}

type fakeBridge struct {
	mayaclient.MayachainBridge
	mu          sync.Mutex
	version     semver.Version
	agreed      int64
	agreedErr   error
	blockTime   time.Time
	feePosts    []feePost
	keysignFail int
	mimir       map[string]int64 // unset keys answer -1
	mimirErr    error
	mimirKeyErr map[string]error // the error of one key only
	constErr    error
}

func newFakeBridge() *fakeBridge {
	return &fakeBridge{version: semver.MustParse("1.136.0"), agreed: 1955, blockTime: time.UnixMilli(1_700_000_000_000 - 60_000)}
}

func (b *fakeBridge) GetMayachainVersion() (semver.Version, error) { return b.version, nil }

func (b *fakeBridge) GetMimir(key string) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.mimirErr != nil {
		return 0, b.mimirErr
	}
	if err := b.mimirKeyErr[key]; err != nil {
		return 0, err
	}
	if v, ok := b.mimir[key]; ok {
		return v, nil
	}
	return -1, nil
}

// GetMimirWithRef resolves the key as the real bridge does.
func (b *fakeBridge) GetMimirWithRef(template, ref string) (int64, error) {
	return b.GetMimir(fmt.Sprintf(template, ref))
}

func (b *fakeBridge) setMimir(key string, value int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.mimir == nil {
		b.mimir = map[string]int64{}
	}
	b.mimir[key] = value
}

func (b *fakeBridge) GetConstants() (map[string]int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.constErr != nil {
		return nil, b.constErr
	}
	period := constants.GetConstantValues(b.version).GetInt64Value(constants.SigningTransactionPeriod)
	return map[string]int64{constants.SigningTransactionPeriod.String(): period}, nil
}

func (b *fakeBridge) GetLastObservedInHeightAtHeight(chain common.Chain, h int64) (int64, error) {
	return b.agreed, b.agreedErr
}

func (b *fakeBridge) GetBlockTimestamp(int64) (time.Time, error) { return b.blockTime, nil }

func (b *fakeBridge) PostNetworkFee(height int64, chain common.Chain, size, rate uint64) (common.TxID, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.feePosts = append(b.feePosts, feePost{height: height, size: size, rate: rate})
	return common.TxID(txid(len(b.feePosts))), nil
}

func (b *fakeBridge) PostKeysignFailure(ttypes.Blame, int64, string, common.Coins, common.PubKey) (common.TxID, error) {
	b.keysignFail++
	return common.TxID(txid(1)), nil
}

// signerErrors reads the signer_error counter of name.
func signerErrors(name string) float64 {
	return testutil.ToFloat64((&metrics.Metrics{}).GetCounterVec(metrics.SignerError).WithLabelValues(name, common.TRONChain.String()))
}

// ---------------------------------------------------------------- fake pubkey manager

type fakePubKeyMgr struct {
	pubkeymanager.PubKeyValidator
	vaults map[string]common.PubKey // canonical TRON address -> pubkey
}

// IsValidPoolAddress mirrors the real manager: case-insensitive match.
func (m *fakePubKeyMgr) IsValidPoolAddress(addr string, chain common.Chain) (bool, common.ChainPoolInfo) {
	for a, pk := range m.vaults {
		if strings.EqualFold(a, addr) {
			return true, common.ChainPoolInfo{Chain: chain, PubKey: pk, PoolAddress: common.Address(a)}
		}
	}
	return false, common.EmptyChainPoolInfo
}

// ---------------------------------------------------------------- fake TSS

type fakeTSS struct {
	mu      sync.Mutex
	sign    func(msg []byte, pk string, height int64) ([]byte, []byte, error)
	heights []int64
	intents []tss.SigningIntent
}

func (f *fakeTSS) RemoteSignAtHeight(msg []byte, _ common.SigningAlgo, pk string, height int64, intent tss.SigningIntent) ([]byte, []byte, error) {
	f.mu.Lock()
	f.heights = append(f.heights, height)
	f.intents = append(f.intents, intent)
	sign := f.sign
	f.mu.Unlock()
	return sign(msg, pk, height)
}
func (f *fakeTSS) Start() {}
func (f *fakeTSS) Stop()  {}

// ---------------------------------------------------------------- keys and client

type testKey struct {
	priv *ecdsa.PrivateKey
	pub  common.PubKey
	addr string
	raw  []byte
}

func newTestKey(t testing.TB) testKey {
	t.Helper()
	priv, err := ecrypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	pk, err := common.NewPubKeyFromCrypto(secp256k1.PubKey(ecrypto.CompressPubkey(&priv.PublicKey)))
	if err != nil {
		t.Fatal(err)
	}
	addr, err := pk.GetAddress(common.TRONChain)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := common.DecodeTRONAddress(addr.String())
	if err != nil {
		t.Fatal(err)
	}
	return testKey{priv: priv, pub: pk, addr: addr.String(), raw: raw}
}

const usdtAddr = "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"

func testWhitelist(t testing.TB) *whitelist {
	t.Helper()
	wl, dropped := newWhitelist([]string{usdtAddr},
		[]tokenlist.ERC20Token{{Address: usdtAddr, Symbol: "USDT", Decimals: 6}}, false,
		func(string) (string, int, error) { return "USDT", 6, nil })
	if len(dropped) != 0 || !wl.verify() || len(wl.all()) != 1 {
		t.Fatalf("whitelist: %v", dropped)
	}
	return wl
}

func testScannerConfig() config.BifrostBlockScannerConfiguration {
	return config.BifrostBlockScannerConfiguration{
		ChainID:                      common.TRONChain,
		ObservationFlexibilityBlocks: 40,
		GasPriceResolution:           100_000,
		ReferenceAddress:             "TM2TmqauSEiRf16CyFgzHV2BVxBejY9iyR",
	}
}

// newTestClient builds a client whose node key is the vault key (local
// signing, as on a single-node mocknet) unless tssSigner is given.
func newTestClient(t *testing.T, srv *fakeTron, bridge *fakeBridge, vault testKey, tssSigner tssSigner) *Client {
	t.Helper()
	return newTestClientWithWhitelist(t, srv, bridge, vault, tssSigner, testWhitelist(t))
}

func newTestClientWithWhitelist(t *testing.T, srv *fakeTron, bridge *fakeBridge, vault testKey, tssSigner tssSigner, wl *whitelist) *Client {
	t.Helper()
	api, err := newTronAPI(srv.URL, srv.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	pkm := &fakePubKeyMgr{vaults: map[string]common.PubKey{vault.addr: vault.pub}}
	scanner, err := newTronScanner(testScannerConfig(), api, bridge, pkm, wl, nil)
	if err != nil {
		t.Fatal(err)
	}
	storage, err := blockscanner.NewBlockScannerStorage("", config.LevelDBOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cache, err := signercache.NewSignerCacheManager(storage.GetInternalDb())
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{
		logger:      log.Logger,
		cfg:         config.BifrostChainConfiguration{ChainID: common.TRONChain, BlockScanner: testScannerConfig()},
		bridge:      bridge,
		api:         api,
		scanner:     scanner,
		signerCache: cache,
		whitelist:   wl,
		feeLimitCap: defaultFeeLimitCapSun,
		metrics:     &metrics.Metrics{}, // signer_error counters (package-level vectors)
		nodePubKey:  vault.pub,
		nodePrivKey: vault.priv,
		stopchan:    make(chan struct{}),
	}
	if tssSigner != nil {
		other := newTestKey(t)
		c.nodePubKey, c.nodePrivKey = other.pub, other.priv
		c.tss = tssSigner
	}
	return c
}

func usdtAsset() common.Asset {
	return common.Asset{Chain: common.TRONChain, Ticker: "USDT", Symbol: common.Symbol(strings.ToUpper("USDT-" + usdtAddr))}
}

func trxOutbound(vault testKey, to string) stypes.TxOutItem {
	return stypes.TxOutItem{
		Chain:       common.TRONChain,
		ToAddress:   common.Address(to),
		VaultPubKey: vault.pub,
		Coins:       common.Coins{common.NewCoin(common.TRXAsset, cosmos.NewUint(25*common.One))},
		Memo:        "OUT:" + strings.ToUpper(txid(77)),
		MaxGas:      common.Gas{common.NewCoin(common.TRXAsset, cosmos.NewUint(3*common.One))},
		GasRate:     2_200_000,
		InHash:      common.TxID(strings.ToUpper(txid(77))),
		Height:      1000,
	}
}

func usdtOutbound(vault testKey, to string) stypes.TxOutItem {
	item := trxOutbound(vault, to)
	item.Coins = common.Coins{common.NewCoin(usdtAsset(), cosmos.NewUint(123_450_000))} // 1.2345 USDT
	item.MaxGas = common.Gas{common.NewCoin(common.TRXAsset, cosmos.NewUint(30*common.One))}
	return item
}

// prime makes the fake node hold everything a fresh attempt needs.
func prime(f *fakeTron, bridge *fakeBridge) {
	ref, _ := refBlockHeight(bridge.agreed)
	f.set(func(f *fakeTron) { f.blocks[ref] = blockJSON(ref, f.headTs-120_000) })
}

type tokenlistEntry struct {
	addr     string
	symbol   string
	decimals int
}

func toTokenList(entries []tokenlistEntry) []tokenlist.ERC20Token {
	out := make([]tokenlist.ERC20Token, 0, len(entries))
	for _, e := range entries {
		out = append(out, tokenlist.ERC20Token{Address: e.addr, Symbol: e.symbol, Decimals: e.decimals})
	}
	return out
}

// skipSignerCacheTRON is the escape hatch key as operators set it.
const skipSignerCacheTRON = "SkipSignerCacheTRON"
