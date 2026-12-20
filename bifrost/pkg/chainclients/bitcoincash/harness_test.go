package bitcoincash

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/btcsuite/btcd/btcjson"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	cKeys "github.com/cosmos/cosmos-sdk/crypto/keyring"
	"github.com/gcash/bchd/bchec"
	"github.com/gcash/bchd/wire"
	"github.com/gcash/bchutil"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	txscript "gitlab.com/mayachain/mayanode/bifrost/txscript/bchd-txscript"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	ttypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func TestPackage(t *testing.T) { TestingT(t) }

const (
	bob      = "bob"
	password = "password"
)

var (
	testMetrics     *metrics.Metrics
	testMetricsOnce sync.Once
)

func getMetricForTest(c *C) *metrics.Metrics {
	testMetricsOnce.Do(func() {
		var err error
		testMetrics, err = metrics.NewMetrics(config.BifrostMetricsConfiguration{
			Enabled:      false,
			ListenPort:   9000,
			ReadTimeout:  time.Second,
			WriteTimeout: time.Second,
			Chains:       common.Chains{common.BCHChain},
		})
		c.Assert(err, IsNil)
	})
	return testMetrics
}

// fakeBCHN is a minimal Bitcoin Cash Node JSON-RPC server. It answers single
// and batched JSON-RPC requests and counts calls per method.
type fakeBCHN struct {
	mu     sync.Mutex
	calls  map[string]int
	blocks map[int64]*blockResult
	txs    map[string]*txResult
	// txIndex is the hash of the block each tx was last connected in, as
	// the -txindex of Bitcoin Cash Node: a block that leaves the chain does
	// not erase the entries of its txs
	txIndex map[string]string
	// indexLag are txs whose txindex entry has not caught up with the block
	// that mined them again (txid -> hash of the block left the chain it
	// still points at): returned stale, as by a node whose index lags
	indexLag map[string]string
	// indexBehind: the txindex has not indexed the tip (Bitcoin Cash Node
	// not synced), so the tip's coinbase is not found
	indexBehind bool
	unspent     []unspentResult
	mempool     map[string]bool
	relayFee    float64
	avgFeeRate  float64 // BCH per byte, as Bitcoin Cash Node reports it
	blockCount  int64
	sent        []string
	// sentAllowHighFees is the allowhighfees argument of each sendrawtransaction
	sentAllowHighFees []string
	sendErr           *btcjson.RPCError
	imported          []string
	fail              map[string]*btcjson.RPCError // method -> error
	hashFail          map[int64]*btcjson.RPCError  // getblockhash height -> error
	blockFail         map[int64]*btcjson.RPCError  // getblock height -> error
	txFail            map[string]*btcjson.RPCError // getrawtransaction txid -> error
	// rawTxGate, when set, holds every getrawtransaction until it is closed
	// (a node that does not answer)
	rawTxGate chan struct{}
	// rawTxDelay, when set, delays every getrawtransaction (a slow node)
	rawTxDelay time.Duration
	// onRawTx, when set, is called with the txid of every getrawtransaction
	onRawTx func(txid string)
}

func newFakeBCHN() *fakeBCHN {
	return &fakeBCHN{
		calls:      map[string]int{},
		blocks:     map[int64]*blockResult{},
		txs:        map[string]*txResult{},
		txIndex:    map[string]string{},
		indexLag:   map[string]string{},
		mempool:    map[string]bool{},
		relayFee:   0.00001,
		blockCount: 100,
		fail:       map[string]*btcjson.RPCError{},
		hashFail:   map[int64]*btcjson.RPCError{},
		blockFail:  map[int64]*btcjson.RPCError{},
		txFail:     map[string]*btcjson.RPCError{},
	}
}

func (f *fakeBCHN) callCount(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[method]
}

func (f *fakeBCHN) resetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = map[string]int{}
}

func (f *fakeBCHN) addTx(tx *txResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.txs[tx.Txid] = tx
}

func (f *fakeBCHN) addBlock(b *blockResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blocks[b.Height] = b
	for i := range b.Tx {
		tx := b.Tx[i]
		f.txs[tx.Txid] = &tx
		f.txIndex[tx.Txid] = b.Hash
	}
}

type rpcRequest struct {
	ID     json.RawMessage   `json:"id"`
	Method string            `json:"method"`
	Params []json.RawMessage `json:"params"`
}

type rpcResponse struct {
	JSONRPC string            `json:"jsonrpc"`
	ID      json.RawMessage   `json:"id"`
	Result  interface{}       `json:"result"`
	Error   *btcjson.RPCError `json:"error"`
}

func (f *fakeBCHN) param(params []json.RawMessage, i int) string {
	if i >= len(params) {
		return ""
	}
	var s string
	if err := json.Unmarshal(params[i], &s); err == nil {
		return s
	}
	return string(params[i])
}

func notFound(msg string) *btcjson.RPCError {
	return btcjson.NewRPCError(btcjson.ErrRPCInvalidAddressOrKey, msg)
}

func (f *fakeBCHN) handle(req rpcRequest) (interface{}, *btcjson.RPCError) {
	if req.Method == "getrawtransaction" {
		f.mu.Lock()
		gate, delay := f.rawTxGate, f.rawTxDelay
		f.mu.Unlock()
		if gate != nil {
			<-gate
		}
		time.Sleep(delay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[req.Method]++
	if err, ok := f.fail[req.Method]; ok {
		return nil, err
	}
	switch req.Method {
	case "getblockcount":
		return f.blockCount, nil
	case "getblockhash":
		h, _ := strconv.ParseInt(f.param(req.Params, 0), 10, 64)
		if err, ok := f.hashFail[h]; ok {
			return nil, err
		}
		b, ok := f.blocks[h]
		if !ok {
			return nil, btcjson.NewRPCError(btcjson.ErrRPCOutOfRange, "Block height out of range")
		}
		return b.Hash, nil
	case "getbestblockhash":
		var best *blockResult
		for _, b := range f.blocks {
			if best == nil || b.Height > best.Height {
				best = b
			}
		}
		if best == nil {
			return nil, btcjson.NewRPCError(btcjson.ErrRPCMisc, "no block")
		}
		return best.Hash, nil
	case "getblock":
		hash := f.param(req.Params, 0)
		for _, b := range f.blocks {
			if b.Hash == hash {
				if err, ok := f.blockFail[b.Height]; ok {
					return nil, err
				}
				if f.param(req.Params, 1) == "1" {
					// verbosity 1: the txids, a coinbase first
					txIDs := []string{coinbaseID(b)}
					for i := range b.Tx {
						txIDs = append(txIDs, b.Tx[i].Txid)
					}
					return map[string]interface{}{"hash": b.Hash, "height": b.Height, "tx": txIDs}, nil
				}
				return b, nil
			}
		}
		return nil, btcjson.NewRPCError(btcjson.ErrRPCBlockNotFound, "Block not found")
	case "getrawtransaction":
		// given a block hash, the txindex is not used
		if blockHash := f.param(req.Params, 2); blockHash != "" {
			return f.inBlock(f.param(req.Params, 0), blockHash)
		}
		if f.onRawTx != nil {
			f.onRawTx(f.param(req.Params, 0))
		}
		if err, ok := f.txFail[f.param(req.Params, 0)]; ok {
			return nil, err
		}
		if strings.HasPrefix(f.param(req.Params, 0), "cb") {
			return f.coinbase(f.param(req.Params, 0))
		}
		tx, ok := f.txs[f.param(req.Params, 0)]
		if !ok {
			return nil, notFound("No such mempool or blockchain transaction. Use gettransaction for wallet transactions.")
		}
		return f.withBlock(tx), nil
	case "getmempoolentry":
		if f.mempool[f.param(req.Params, 0)] {
			return map[string]interface{}{"size": 200}, nil
		}
		return nil, notFound("Transaction not in mempool")
	case "getrawmempool":
		ids := []string{}
		for id := range f.mempool {
			ids = append(ids, id)
		}
		return ids, nil
	case "listunspent":
		// as Bitcoin Cash Node: UTXOs carrying CashTokens only with includeTokens
		var opts struct {
			IncludeTokens bool `json:"includeTokens"`
		}
		if len(req.Params) > 4 {
			_ = json.Unmarshal(req.Params[4], &opts)
		}
		if opts.IncludeTokens {
			return f.unspent, nil
		}
		plain := []unspentResult{}
		for _, u := range f.unspent {
			if !u.hasTokens() {
				plain = append(plain, u)
			}
		}
		return plain, nil
	case "importaddress":
		f.imported = append(f.imported, f.param(req.Params, 0))
		return nil, nil
	case "getnetworkinfo":
		return map[string]interface{}{"relayfee": f.relayFee, "subversion": "/Bitcoin Cash Node:29.0.0(EB32.0)/"}, nil
	case "getblockstats":
		return map[string]interface{}{"avgfeerate": f.avgFeeRate}, nil
	case "sendrawtransaction":
		if f.sendErr != nil {
			return nil, f.sendErr
		}
		raw := f.param(req.Params, 0)
		f.sent = append(f.sent, raw)
		f.sentAllowHighFees = append(f.sentAllowHighFees, f.param(req.Params, 1))
		buf, _ := hex.DecodeString(raw)
		var tx wire.MsgTx
		if err := tx.Deserialize(bytes.NewReader(buf)); err != nil {
			return nil, btcjson.NewRPCError(btcjson.ErrRPCDeserialization, "TX decode failed")
		}
		return tx.TxHash().String(), nil
	default:
		return nil, btcjson.NewRPCError(btcjson.ErrRPCMethodNotFound.Code, "Method not found")
	}
}

// withBlock returns tx with the block fields Bitcoin Cash Node adds to a
// verbose getrawtransaction of a mined tx: the hash of the block holding it
// and its confirmations at the node's tip (the highest block, or blockCount
// when higher). A tx in no block of the chain is returned as stored when in
// the mempool (looked at first) or never mined, and otherwise as a -txindex
// node returns a tx whose block left the chain: with the hash of that block
// and no confirmations.
func (f *fakeBCHN) withBlock(tx *txResult) *txResult {
	if hash, ok := f.indexLag[tx.Txid]; ok && !f.mempool[tx.Txid] {
		stale := *tx
		stale.BlockHash = hash
		stale.Confirmations = 0
		return &stale
	}
	tip := f.blockCount
	for h := range f.blocks {
		if h > tip {
			tip = h
		}
	}
	for _, b := range f.blocks {
		for i := range b.Tx {
			if b.Tx[i].Txid == tx.Txid {
				mined := *tx
				mined.BlockHash = b.Hash
				mined.Confirmations = uint64(tip - b.Height + 1)
				return &mined
			}
		}
	}
	if hash, ok := f.txIndex[tx.Txid]; ok && !f.mempool[tx.Txid] {
		stale := *tx
		stale.BlockHash = hash
		stale.Confirmations = 0
		return &stale
	}
	return tx
}

// lagIndex holds the txindex entry of txid on blockHash, a block that left
// the chain, after a block mined the tx again (indexLag); "" lets the index
// catch up.
func (f *fakeBCHN) lagIndex(txid, blockHash string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if blockHash == "" {
		delete(f.indexLag, txid)
		return
	}
	f.indexLag[txid] = blockHash
}

// coinbaseID is the txid the fake gives the coinbase of b, which its blocks
// do not hold.
func coinbaseID(b *blockResult) string {
	return "cb" + b.Hash[2:]
}

// coinbase answers a getrawtransaction of a block's coinbase.
func (f *fakeBCHN) coinbase(txid string) (interface{}, *btcjson.RPCError) {
	if f.indexBehind {
		return nil, notFound("No such mempool transaction. Blockchain transactions are still in the process of being indexed. Use gettransaction for wallet transactions.")
	}
	tip := f.blockCount
	for h := range f.blocks {
		if h > tip {
			tip = h
		}
	}
	for _, b := range f.blocks {
		if coinbaseID(b) == txid {
			return &txResult{Txid: txid, Hash: txid, BlockHash: b.Hash, Confirmations: uint64(tip - b.Height + 1)}, nil
		}
	}
	return nil, notFound("No such mempool or blockchain transaction. Use gettransaction for wallet transactions.")
}

// inBlock answers a getrawtransaction given a block hash, as Bitcoin Cash
// Node does without the txindex: from that block of the chain only.
func (f *fakeBCHN) inBlock(txid, blockHash string) (interface{}, *btcjson.RPCError) {
	for _, b := range f.blocks {
		if b.Hash != blockHash {
			continue
		}
		for i := range b.Tx {
			if b.Tx[i].Txid == txid {
				return f.withBlock(&b.Tx[i]), nil
			}
		}
		return nil, notFound("No such transaction found in the provided block. Use gettransaction for wallet transactions.")
	}
	return nil, notFound("Block hash not found")
}

func (f *fakeBCHN) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	rw.Header().Set("Content-Type", "application/json")
	body = bytes.TrimSpace(body)
	if len(body) > 0 && body[0] == '[' {
		var reqs []rpcRequest
		_ = json.Unmarshal(body, &reqs)
		resps := make([]rpcResponse, 0, len(reqs))
		for _, req := range reqs {
			result, rpcErr := f.handle(req)
			resps = append(resps, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rpcErr})
		}
		_ = json.NewEncoder(rw).Encode(resps)
		return
	}
	var req rpcRequest
	_ = json.Unmarshal(body, &req)
	result, rpcErr := f.handle(req)
	if rpcErr != nil {
		// Bitcoin Cash Node answers RPC errors with HTTP 500
		rw.WriteHeader(http.StatusInternalServerError)
	}
	_ = json.NewEncoder(rw).Encode(rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rpcErr})
}

// fakeBridge implements the MAYAChain bridge calls the client makes.
type fakeBridge struct {
	mayaclient.MayachainBridge
	mu          sync.Mutex
	mimir       map[string]int64
	mimirErr    error
	vaults      []common.PubKey
	nodeStatus  ttypes.NodeStatus
	asgards     ttypes.Vaults
	postedFees  []uint64
	statusCalls int
	asgardErr   error // returned by GetAsgardPubKeys when set
	asgardCalls int
}

func (b *fakeBridge) GetMimir(key string) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.mimirErr != nil {
		return 0, b.mimirErr
	}
	if v, ok := b.mimir[key]; ok {
		return v, nil
	}
	return -1, nil
}

func (b *fakeBridge) GetAsgardPubKeys() ([]mayaclient.PubKeyContractAddressPair, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asgardCalls++
	if b.asgardErr != nil {
		return nil, b.asgardErr
	}
	out := make([]mayaclient.PubKeyContractAddressPair, 0, len(b.vaults))
	for _, pk := range b.vaults {
		out = append(out, mayaclient.PubKeyContractAddressPair{PubKey: pk})
	}
	return out, nil
}

func (b *fakeBridge) PostNetworkFee(_ int64, _ common.Chain, _, rate uint64) (common.TxID, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.postedFees = append(b.postedFees, rate)
	return common.BlankTxID, nil
}

func (b *fakeBridge) PostKeysignFailure(ttypes.Blame, int64, string, common.Coins, common.PubKey) (common.TxID, error) {
	return common.BlankTxID, nil
}

func (b *fakeBridge) FetchNodeStatus() (ttypes.NodeStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.statusCalls++
	return b.nodeStatus, nil
}

func (b *fakeBridge) GetAsgards() (ttypes.Vaults, error) {
	return b.asgards, nil
}

func (b *fakeBridge) GetBlockHeight() (int64, error) {
	return 100, nil
}

// BCHSuite runs the client against fakeBCHN and fakeBridge. The node key is
// also the vault key, so the client signs with its own private key.
type BCHSuite struct {
	client *Client
	node   *fakeBCHN
	server *httptest.Server
	bridge *fakeBridge
	cfg    config.BifrostChainConfiguration
	keys   *mayaclient.Keys
	// vault is the node's key; vaultAddr its CashAddr; vaultScript its P2PKH script
	vault       common.PubKey
	vaultAddr   string
	vaultScript []byte
	vaultKey    *bchec.PrivateKey
	dir         string
	// txQueue is the global tx queue the client was started with
	txQueue chan stypes.TxIn
}

var _ = Suite(&BCHSuite{})

func (s *BCHSuite) SetUpSuite(c *C) {
	ttypes.SetupConfigForTest()
	kb := cKeys.NewInMemory()
	_, _, err := kb.NewMnemonic(bob, cKeys.English, cmd.BASEChainHDPath, password, hd.Secp256k1)
	c.Assert(err, IsNil)
	s.keys = mayaclient.NewKeysWithKeybase(kb, bob, password)
}

func (s *BCHSuite) SetUpTest(c *C) {
	s.node = newFakeBCHN()
	s.server = httptest.NewServer(s.node)
	s.cfg = config.BifrostChainConfiguration{
		ChainID:    "BCH",
		UserName:   bob,
		Password:   password,
		DisableTLS: true,
		RPCHost:    s.server.Listener.Addr().String(),
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:     1, // avoids querying mayachain for block height
			MaxReorgRescanBlocks: 1,
			ChainID:              "BCH",
			HTTPRequestTimeout:   5 * time.Second,
		},
	}
	s.dir = c.MkDir()
	s.cfg.BlockScanner.DBPath = filepath.Join(s.dir, "observer")
	s.bridge = &fakeBridge{mimir: map[string]int64{}, nodeStatus: ttypes.NodeStatus_Active}

	var err error
	s.client, err = NewClient(s.keys, s.cfg, nil, s.bridge, getMetricForTest(c))
	c.Assert(err, IsNil)
	s.vault = s.client.nodePubKey
	s.bridge.vaults = []common.PubKey{s.vault}
	s.vaultAddr = s.client.GetAddress(s.vault)
	c.Assert(s.vaultAddr, Not(Equals), "")
	s.vaultScript, err = s.client.getSourceScript(stypes.TxOutItem{VaultPubKey: s.vault})
	c.Assert(err, IsNil)
	s.vaultKey = s.client.privateKey
	s.txQueue = make(chan stypes.TxIn, 100)
	s.client.globalTxsQueue = s.txQueue
}

func (s *BCHSuite) TearDownTest(_ *C) {
	s.server.Close()
	_ = os.RemoveAll(s.dir)
}

// ------------------------------------------------------------------------
// transaction builders

var txCounter int

func nextTxID() string {
	txCounter++
	return fmt.Sprintf("%064x", txCounter)
}

// p2pkhScript returns the P2PKH script of a fresh key and its CashAddr.
func (s *BCHSuite) newUser(c *C) (*bchec.PrivateKey, []byte, string) {
	key, err := bchec.NewPrivateKey(bchec.S256())
	c.Assert(err, IsNil)
	addr, err := bchutil.NewAddressPubKeyHash(bchutil.Hash160(key.PubKey().SerializeCompressed()), s.client.getChainCfg())
	c.Assert(err, IsNil)
	script, err := txscript.PayToAddrScript(addr)
	c.Assert(err, IsNil)
	return key, script, addr.EncodeAddress()
}

func scriptOut(value float64, n uint32, script []byte, typ string) voutResult {
	return voutResult{Value: value, N: n, ScriptPubKey: scriptPubKeyResult{Hex: hex.EncodeToString(script), Type: typ}}
}

func memoOut(n uint32, memo string) voutResult {
	script, _ := txscript.NullDataScript([]byte(memo))
	return voutResult{N: n, ScriptPubKey: scriptPubKeyResult{Hex: hex.EncodeToString(script), Type: "nulldata"}}
}

// sigScriptFor returns a scriptSig pushing a dummy signature and the key, as a
// P2PKH spend of key does.
func sigScriptFor(key *bchec.PrivateKey) string {
	script, _ := txscript.NewScriptBuilder().AddData(bytes.Repeat([]byte{0x30}, 71)).AddData(key.PubKey().SerializeCompressed()).Script()
	return hex.EncodeToString(script)
}

// fundingTx registers a tx whose output 0 pays script value BCH and returns its id.
func (s *BCHSuite) fundingTx(script []byte, value float64) string {
	id := nextTxID()
	s.node.addTx(&txResult{Txid: id, Hash: id, Vin: []vinResult{{Coinbase: "00"}}, Vout: []voutResult{scriptOut(value, 0, script, "pubkeyhash")}})
	return id
}

// spendTx builds a tx spending output 0 of prev (owned by key) with outs.
func (s *BCHSuite) spendTx(prev string, key *bchec.PrivateKey, outs ...voutResult) txResult {
	id := nextTxID()
	return txResult{
		Txid: id, Hash: id,
		Vin:  []vinResult{{Txid: prev, Vout: 0, ScriptSig: &scriptSigResult{Hex: sigScriptFor(key)}, Sequence: 0xffffffff}},
		Vout: outs,
	}
}

func (s *BCHSuite) setBlock(height int64, txs ...txResult) *blockResult {
	b := &blockResult{
		Hash:         fmt.Sprintf("%064x", 1_000_000+height),
		Height:       height,
		PreviousHash: fmt.Sprintf("%064x", 1_000_000+height-1),
		Tx:           txs,
	}
	s.node.addBlock(b)
	return b
}

// vaultUTXO adds an unspent vault output of value BCH, funded by a tx of the
// vault itself so it counts as an asgard UTXO.
func (s *BCHSuite) vaultUTXO(value float64, confirmations int64, tokens bool) unspentResult {
	id := nextTxID()
	s.node.addTx(&txResult{Txid: id, Hash: id, Vin: []vinResult{{Coinbase: "00"}}, Vout: []voutResult{scriptOut(value, 0, s.vaultScript, "pubkeyhash")}})
	u := unspentResult{TxID: id, Vout: 0, ScriptPubKey: hex.EncodeToString(s.vaultScript), Amount: value, Confirmations: confirmations}
	if tokens {
		u.TokenData = json.RawMessage(`{"category":"` + id + `","amount":"1000"}`)
	}
	s.node.mu.Lock()
	s.node.unspent = append(s.node.unspent, u)
	s.node.mu.Unlock()
	return u
}

// mustNewSignerCache returns an empty signer cache, so SignTx signs again.
func mustNewSignerCache(c *C, _ *BCHSuite) *signercache.CacheManager {
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	m, err := signercache.NewSignerCacheManager(db)
	c.Assert(err, IsNil)
	return m
}

func mustJSON(c *C, v interface{}) []byte {
	buf, err := json.Marshal(v)
	c.Assert(err, IsNil)
	return buf
}
