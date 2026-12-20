package solana

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/crypto/codec"
	cosmoscryptoed25519 "github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/mr-tron/base58"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
	tmed25519 "github.com/tendermint/tendermint/crypto/ed25519"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/solana/rpc"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	mtypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func TestPackage(t *testing.T) { TestingT(t) }

// testConsensusBlockTimeUnix is the MAYAChain block time the mock bridge
// reports for every keysign height.
const testConsensusBlockTimeUnix = int64(1_700_000_000)

// mockBlockhashForSlot is a per-slot, base58-valid, 32-byte blockhash.
func mockBlockhashForSlot(slot uint64) string {
	b := make([]byte, 32)
	copy(b, fmt.Sprintf("slot%d", slot))
	return base58.Encode(b)
}

////////////////////////////////////////////////////////////////////////////////////////
// bridge
////////////////////////////////////////////////////////////////////////////////////////

type keysignFailure struct {
	blame  mtypes.Blame
	height int64
	pubKey common.PubKey
}

// mockBridge is a MAYAChain bridge for the SOL tests.
type mockBridge struct {
	mayaclient.MayachainBridge
	mu               sync.Mutex
	version          semver.Version
	versionErr       error
	blockTime        time.Time
	mimir            map[string]int64
	mimirAtHeight    map[int64]map[string]int64 // committed state per height; a missing key reads as unset (-1)
	mimirAtHeightErr error
	mimirAtHeightSrc mayaclient.MayachainBridge // when set, GetMimirAtHeight goes to this (real) bridge
	mimirHeights     []int64
	thorHeight       int64
	blockHeightCalls int
	networkFees      []uint64
	keysignFailures  []keysignFailure
	timestampHeights []int64
}

func newMockBridge() *mockBridge {
	return &mockBridge{
		version:    semver.MustParse("1.136.0"),
		blockTime:  time.Unix(testConsensusBlockTimeUnix, 0),
		mimir:      map[string]int64{},
		thorHeight: 100,
	}
}

func (b *mockBridge) GetMayachainVersion() (semver.Version, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.version, b.versionErr
}

func (b *mockBridge) setVersion(v string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.version = semver.MustParse(v)
}

func (b *mockBridge) GetBlockTimestamp(height int64) (time.Time, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.timestampHeights = append(b.timestampHeights, height)
	return b.blockTime, nil
}

func (b *mockBridge) GetMimir(key string) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.mimir[key], nil
}

// GetMimirAtHeight answers from the per-height state only: the latest-state
// map b.mimir is deliberately never consulted.
func (b *mockBridge) GetMimirAtHeight(key string, height int64) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mimirHeights = append(b.mimirHeights, height)
	if b.mimirAtHeightSrc != nil {
		return b.mimirAtHeightSrc.GetMimirAtHeight(key, height)
	}
	if b.mimirAtHeightErr != nil {
		return 0, b.mimirAtHeightErr
	}
	if v, ok := b.mimirAtHeight[height][key]; ok {
		return v, nil
	}
	return -1, nil
}

func (b *mockBridge) setMimirAtHeight(height int64, key string, v int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.mimirAtHeight == nil {
		b.mimirAtHeight = map[int64]map[string]int64{}
	}
	if b.mimirAtHeight[height] == nil {
		b.mimirAtHeight[height] = map[string]int64{}
	}
	b.mimirAtHeight[height][key] = v
}

func (b *mockBridge) GetBlockHeight() (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.blockHeightCalls++
	return b.thorHeight, nil
}

func (b *mockBridge) GetNetworkFee(common.Chain) (uint64, uint64, error) {
	return 1, 0, nil
}

func (b *mockBridge) PostNetworkFee(_ int64, chain common.Chain, _, rate uint64) (common.TxID, error) {
	if ok, err := mayaclient.IsChainActivated(b, chain); err != nil || !ok {
		return common.BlankTxID, mayaclient.ErrChainNotActivated
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.networkFees = append(b.networkFees, rate)
	return common.BlankTxID, nil
}

func (b *mockBridge) PostKeysignFailure(blame mtypes.Blame, height int64, _ string, _ common.Coins, pubKey common.PubKey) (common.TxID, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.keysignFailures = append(b.keysignFailures, keysignFailure{blame: blame, height: height, pubKey: pubKey})
	return common.BlankTxID, nil
}

////////////////////////////////////////////////////////////////////////////////////////
// RPC scenario (consensus blockhash derivation), ported from THORNode c3d15b5dd
////////////////////////////////////////////////////////////////////////////////////////

type blockhashValidity int

const (
	blockhashValid blockhashValidity = iota
	blockhashInvalid
	blockhashRPCError
	blockhashLagging
)

type solRPCScenario struct {
	tip                  uint64
	floorSlot            uint64
	alignSlot            int64
	target               int64
	blockTime            func(slot uint64) (value int64, ok bool)
	skipFrom, skipTo     uint64
	noHistoryFloor       bool
	isBlockhashValidResp blockhashValidity
}

func (sc solRPCScenario) blockTimeOf(slot uint64) int64 {
	return sc.target + (int64(slot) - sc.alignSlot)
}

func (sc solRPCScenario) blockTimeAt(slot uint64) (int64, bool) {
	if sc.blockTime != nil {
		return sc.blockTime(slot)
	}
	if !sc.hasBlock(slot) {
		return 0, false
	}
	return sc.blockTimeOf(slot), true
}

func (sc solRPCScenario) skipped(slot uint64) bool {
	return sc.skipTo != 0 && slot >= sc.skipFrom && slot <= sc.skipTo
}

func (sc solRPCScenario) hasBlock(slot uint64) bool {
	return slot >= sc.floorSlot && slot <= sc.tip && !sc.skipped(slot)
}

func (sc solRPCScenario) presentSlots(start, end uint64) []uint64 {
	if end > sc.tip {
		end = sc.tip
	}
	if start < sc.floorSlot {
		start = sc.floorSlot
	}
	out := []uint64{}
	for s := start; s <= end; s++ {
		if sc.hasBlock(s) {
			out = append(out, s)
		}
	}
	return out
}

func (sc solRPCScenario) blockhashValidResponse() (body string, ok bool) {
	switch sc.isBlockhashValidResp {
	case blockhashInvalid:
		return fmt.Sprintf(`{"context":{"slot":%d},"value":false}`, sc.tip), true
	case blockhashRPCError:
		return `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"node unavailable"}}`, false
	case blockhashLagging:
		return `{"context":{"slot":1},"value":false}`, true
	default:
		return fmt.Sprintf(`{"context":{"slot":%d},"value":true}`, sc.tip), true
	}
}

func happyConsensusScenario() solRPCScenario {
	return solRPCScenario{
		tip:       1000,
		floorSlot: 1,
		alignSlot: 950,
		target:    testConsensusBlockTimeUnix - solFinalizationMarginSeconds,
	}
}

////////////////////////////////////////////////////////////////////////////////////////
// mock RPC server
////////////////////////////////////////////////////////////////////////////////////////

// mockSOLRPC serves a solRPCScenario for the consensus methods and canned or
// custom answers for every other method. It counts calls and records bodies.
type mockSOLRPC struct {
	mu       sync.Mutex
	scenario solRPCScenario
	calls    map[string]int
	bodies   map[string][]string
	// custom handlers override the scenario: they return a raw JSON response
	// envelope ("result" or "error" included) or "" to fall through.
	custom map[string]func(params []json.RawMessage) string

	balance        uint64 // getBalance, lamports
	blockHeight    uint64 // getBlockHeight
	failAll        bool
	lastGetBlockCf map[string]interface{}
	srv            *httptest.Server
}

func newMockSOLRPC(t testing.TB, sc solRPCScenario) *mockSOLRPC {
	m := &mockSOLRPC{
		scenario:    sc,
		calls:       map[string]int{},
		bodies:      map[string][]string{},
		custom:      map[string]func([]json.RawMessage) string{},
		balance:     100_000_000_000,
		blockHeight: 100,
	}
	m.srv = httptest.NewServer(http.HandlerFunc(m.serve))
	if t != nil {
		if tt, ok := t.(interface{ Cleanup(func()) }); ok {
			tt.Cleanup(m.srv.Close)
		}
	}
	return m
}

func (m *mockSOLRPC) client() *rpc.SolRPC { return rpc.NewSolRPC(m.srv.URL, 2*time.Second) }

func (m *mockSOLRPC) count(method string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[method]
}

func (m *mockSOLRPC) requests(method string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.bodies[method]...)
}

func (m *mockSOLRPC) setScenario(sc solRPCScenario) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.scenario = sc
}

func (m *mockSOLRPC) on(method string, h func(params []json.RawMessage) string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.custom[method] = h
}

func result(v string) string { return `{"jsonrpc":"2.0","id":1,"result":` + v + `}` }

func rpcError(code int, msg string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"error":{"code":%d,"message":%q}}`, code, msg)
}

func (m *mockSOLRPC) serve(rw http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	var rpcReq struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(body, &rpcReq); err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	m.calls[rpcReq.Method]++
	m.bodies[rpcReq.Method] = append(m.bodies[rpcReq.Method], string(body))
	sc := m.scenario
	h := m.custom[rpcReq.Method]
	failAll := m.failAll
	balance := m.balance
	blockHeight := m.blockHeight
	m.mu.Unlock()

	if failAll {
		http.Error(rw, "rpc down", http.StatusServiceUnavailable)
		return
	}
	var p []json.RawMessage
	_ = json.Unmarshal(rpcReq.Params, &p)
	if h != nil {
		if out := h(p); out != "" {
			_, _ = rw.Write([]byte(out))
			return
		}
	}
	slotArg := func(i int) uint64 {
		var s uint64
		if len(p) > i {
			_ = json.Unmarshal(p[i], &s)
		}
		return s
	}
	write := func(v string) { _, _ = rw.Write([]byte(result(v))) }
	switch rpcReq.Method {
	case "getSlot":
		write(fmt.Sprintf("%d", sc.tip))
	case "getFirstAvailableBlock":
		if sc.noHistoryFloor {
			_, _ = rw.Write([]byte(rpcError(-32601, "Method not found")))
			return
		}
		write(fmt.Sprintf("%d", sc.floorSlot))
	case "getBlocks":
		b, _ := json.Marshal(sc.presentSlots(slotArg(0), slotArg(1)))
		write(string(b))
	case "getBlockTime":
		bt, ok := sc.blockTimeAt(slotArg(0))
		if !ok {
			write("null")
			return
		}
		write(fmt.Sprintf("%d", bt))
	case "getBlock":
		slot := slotArg(0)
		var cfg map[string]interface{}
		if len(p) > 1 {
			_ = json.Unmarshal(p[1], &cfg)
		}
		m.mu.Lock()
		m.lastGetBlockCf = cfg
		m.mu.Unlock()
		// block height == slot in the mock
		write(fmt.Sprintf(`{"blockhash":%q,"previousBlockhash":"","parentSlot":%d,"blockHeight":%d,"transactions":[]}`, mockBlockhashForSlot(slot), slot-1, slot))
	case "isBlockhashValid":
		r, ok := sc.blockhashValidResponse()
		if !ok {
			_, _ = rw.Write([]byte(r))
			return
		}
		write(r)
	case "getBalance":
		write(fmt.Sprintf(`{"context":{"slot":%d},"value":%d}`, sc.tip, balance))
	case "getBlockHeight":
		write(fmt.Sprintf("%d", blockHeight))
	case "getAccountInfo":
		// a recipient that does not exist yet
		write(fmt.Sprintf(`{"context":{"slot":%d},"value":null}`, sc.tip))
	case "getSignaturesForAddress":
		write("[]")
	case "getSignatureStatuses":
		write(`{"context":{"slot":1},"value":[null]}`)
	case "getTransaction":
		write("null")
	case "sendTransaction":
		// echo the signature of the submitted transaction
		var raw string
		if len(p) > 0 {
			_ = json.Unmarshal(p[0], &raw)
		}
		write(`"` + sigOfBase64Tx(raw) + `"`)
	default:
		write("null")
	}
}

func sigOfBase64Tx(b64 string) string {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return ""
	}
	sig, _ := txSigFromRawTx(raw)
	return sig
}

////////////////////////////////////////////////////////////////////////////////////////
// TSS key manager mock
////////////////////////////////////////////////////////////////////////////////////////

// mockKeyManager signs with a fixed ed25519 key and records the pinned heights.
type mockKeyManager struct {
	tss.ThorchainKeyManager
	mu        sync.Mutex
	priv      ed25519.PrivateKey
	heights   []int64
	unpinned  int
	empty     bool  // answer an empty signature (not selected)
	wrongKey  bool  // sign with another key
	signErr   error // keysign failure
	signedMsg [][]byte
}

func (k *mockKeyManager) RemoteSign(msg []byte, _ common.SigningAlgo, _ string, _ tss.SigningIntent) ([]byte, []byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.unpinned++
	return ed25519.Sign(k.priv, msg), nil, nil
}

func (k *mockKeyManager) RemoteSignAtHeight(msg []byte, algo common.SigningAlgo, _ string, height int64, _ tss.SigningIntent) ([]byte, []byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.heights = append(k.heights, height)
	k.signedMsg = append(k.signedMsg, msg)
	if algo != common.SigningAlgoEd25519 {
		return nil, nil, fmt.Errorf("unexpected algo %s", algo)
	}
	if k.signErr != nil {
		return nil, nil, k.signErr
	}
	if k.empty {
		return []byte{}, nil, nil
	}
	if k.wrongKey {
		_, other, _ := ed25519.GenerateKey(nil)
		return ed25519.Sign(other, msg), nil, nil
	}
	return ed25519.Sign(k.priv, msg), nil, nil
}

////////////////////////////////////////////////////////////////////////////////////////
// fixtures
////////////////////////////////////////////////////////////////////////////////////////

// testVault is a vault with a secp key and an ed25519 key whose private key the
// mock key manager holds.
type testVault struct {
	secp  common.PubKey
	eddsa common.PubKey
	priv  ed25519.PrivateKey
	addr  string
}

func newTestVault(c require.TestingT, seed string) testVault {
	priv := tmed25519.GenPrivKeyFromSecret([]byte(seed))
	tmp, err := codec.FromTmPubKeyInterface(priv.PubKey())
	require.NoError(c, err)
	bech, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeAccPub, tmp)
	require.NoError(c, err)
	eddsa, err := common.NewPubKey(bech)
	require.NoError(c, err)
	addr, err := eddsa.GetAddress(common.SOLChain)
	require.NoError(c, err)
	return testVault{
		secp:  mtypes.GetRandomPubKey(),
		eddsa: eddsa,
		priv:  ed25519.PrivateKey(priv[:]),
		addr:  addr.String(),
	}
}

// testUser is a deterministic recipient address.
func testUser(seed byte) string {
	b := make([]byte, 32)
	for i := range b {
		b[i] = seed + byte(i)*7
	}
	return base58.Encode(b)
}

// newTestClient builds a SOLClient against the mock RPC, with an in-memory
// store, the vault registered in the pubkey manager and marked healthy.
func newTestClient(t require.TestingT, m *mockSOLRPC, bridge *mockBridge, vault testVault) (*SOLClient, *mockKeyManager) {
	storage, err := blockscanner.NewBlockScannerStorageSolana("", config.LevelDBOptions{})
	require.NoError(t, err)
	scm, err := signercache.NewSignerCacheManager(storage.GetInternalDb())
	require.NoError(t, err)
	pkm, err := pubkeymanager.NewPubKeyManager(nil, nil)
	require.NoError(t, err)
	pkm.AddPubKey(vault.secp, vault.eddsa, false)

	cfg := config.BifrostChainConfiguration{
		ChainID: common.SOLChain,
		BlockScanner: config.BifrostBlockScannerConfiguration{
			ChainID:            common.SOLChain,
			GasCacheBlocks:     1,
			GasPriceResolution: 100,
		},
	}
	rpcClient := m.client()
	scanner, err := NewSOLScanner(make(chan struct{}), cfg.BlockScanner, storage, bridge, nil, rpcClient, pkm)
	require.NoError(t, err)
	scanner.vaultHealthy[vault.addr] = true
	scanner.healthy.Store(true)

	km := &mockKeyManager{priv: vault.priv}
	c := &SOLClient{
		logger:             log.Logger.With().Str("module", "sol-test").Logger(),
		cfg:                cfg,
		scanner:            scanner,
		storage:            storage,
		bridge:             bridge,
		tssKeyManager:      km,
		pubkeyMgr:          pkm,
		wg:                 &sync.WaitGroup{},
		stopchan:           make(chan struct{}),
		signerCacheManager: scm,
		rpcClient:          rpcClient,
	}
	return c, km
}

// testTxOut is an outbound of amount (1e8 units) from vault to the recipient.
func testTxOut(vault testVault, to string, amount uint64, height int64) stypes.TxOutItem {
	return stypes.TxOutItem{
		Chain:            common.SOLChain,
		ToAddress:        common.Address(to),
		VaultPubKey:      vault.secp,
		VaultPubKeyEddsa: vault.eddsa,
		Coins:            common.Coins{common.NewCoin(common.SOLAsset, cosmos.NewUint(amount))},
		Memo:             "OUT:" + strings.Repeat("A", 64),
		InHash:           common.TxID(strings.Repeat("A", 64)),
		Height:           height,
	}
}

// localKeyFor returns a cosmos ed25519 private key wrapper for local signing tests.
//
//nolint:staticcheck // SA1019: setLocalKey takes the cosmos PrivKey type mayaclient.Keys returns
func localKeyFor(priv ed25519.PrivateKey) *cosmoscryptoed25519.PrivKey {
	return &cosmoscryptoed25519.PrivKey{Key: append([]byte(nil), priv...)}
}

var _ = Suite(&SolSuite{})

type SolSuite struct{}

func base58Encode(b []byte) string { return base58.Encode(b) }

func mustVersion(v string) semver.Version { return semver.MustParse(v) }

func f0() zerolog.Logger { return log.Logger.With().Str("module", "sol-test").Logger() }
