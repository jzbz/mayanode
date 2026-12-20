package zcash

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/blang/semver"
	"github.com/btcsuite/btcd/btcjson"
	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/constants"
	openapi "gitlab.com/mayachain/mayanode/openapi/gen"
	. "gopkg.in/check.v1"
)

// A full FetchTxs retry must retain earlier observations as well as trial progress.
// Dust cannot burn the one-trial budget, and exhaustion inside an actual reorg
// rescan retains both deposits across retries.
func (s *ZcashSuite) TestShieldedBudgetRetriesWholeBlock(c *C) {
	// Other reorg tests may leave pending rescan markers; this case owns its
	// storage state and verifies only the marker created below.
	_, err := s.client.temporalStorage.CompleteZcashScan(nil)
	c.Assert(err, IsNil)
	fixture, err := os.ReadFile("../../../../test/fixtures/zcash/block.json")
	c.Assert(err, IsNil)
	var blockResponse struct {
		Result rpc.BlockWithTx `json:"result"`
	}
	c.Assert(json.Unmarshal(fixture, &blockResponse), IsNil)
	block := &blockResponse.Result
	template := block.Tx[1]
	asgards, err := s.client.getAsgardAddresses()
	c.Assert(err, IsNil)
	c.Assert(asgards, Not(HasLen), 0)
	output := template.Vout[0]
	output.Value = 15
	output.ScriptPubKey.Addresses = []string{asgards[0].String()}
	template.Vin = nil
	template.Vout = []rpc.Vout{output}
	template.VShieldedOutput = []interface{}{map[string]interface{}{"note": true}}
	template.Hex = "deadbeef"
	template.ValueBalanceZat = 1500010000
	block.Tx = nil
	// First a real deposit, then junk, then the victim: returning partial results
	// or tracking them before the retry would silently lose the first deposit.
	for i := 0; i < 103; i++ {
		tx := template
		tx.Txid = fmt.Sprintf("%064x", i+1)
		tx.Vout = append([]rpc.Vout(nil), template.Vout...)
		if i > 0 && i < 102 {
			tx.Vout[0].Value = 0.00000001
			tx.ValueBalanceZat = 10001
		}
		block.Tx = append(block.Tx, tx)
	}
	calls := 0
	restore := stubDecryptors(func([]byte, []byte, uint32, zec.Network) (string, error) {
		calls++
		return "SWAP:BTC.BTC:bc1qexample", nil
	}, nil)
	defer restore()
	restoreBridge := s.withShieldedMimir(map[string]int64{constants.ZECShieldedMemoEnabled.String(): 1, constants.ZECMaxTrialDecryptionsPerBlock.String(): 1})
	defer restoreBridge()
	configCalls := 0
	s.client.bridge = countedShieldedBridge{MayachainBridge: s.client.bridge, calls: &configCalls}
	originalRPC := s.client.client
	current := &rpc.BlockWithTx{Block: rpc.Block{Height: 183, Hash: fmt.Sprintf("%064x", 183), PreviousHash: block.Hash}}
	ancestor := &rpc.BlockWithTx{Block: rpc.Block{Height: 181, Hash: block.PreviousHash, PreviousHash: fmt.Sprintf("%064x", 180)}}
	c.Assert(s.client.temporalStorage.SaveBlockMeta(181, utxo.NewBlockMeta(ancestor.PreviousHash, 181, ancestor.Hash)), IsNil)
	c.Assert(s.client.temporalStorage.SaveBlockMeta(182, utxo.NewBlockMeta(ancestor.Hash, 182, fmt.Sprintf("%064x", 999))), IsNil)
	blocks := map[int64]*rpc.BlockWithTx{181: ancestor, 182: block, 183: current}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Method string        `json:"method"`
			Params []interface{} `json:"params"`
		}
		c.Assert(json.NewDecoder(r.Body).Decode(&request), IsNil)
		var result interface{}
		switch request.Method {
		case "getblockhash":
			height, ok := request.Params[0].(float64)
			c.Assert(ok, Equals, true)
			result = blocks[int64(height)].Hash
		case "getblock":
			hash, ok := request.Params[0].(string)
			c.Assert(ok, Equals, true)
			for _, candidate := range blocks {
				if candidate.Hash == hash {
					result = candidate
					break
				}
			}
		default:
			c.Fatalf("unexpected RPC %s", request.Method)
		}
		c.Assert(json.NewEncoder(w).Encode(map[string]interface{}{"result": result, "error": nil, "id": 1}), IsNil)
	}))
	defer server.Close()
	s.client.client, err = rpc.NewZcashClient(server.URL, "", "", 0, s.client.logger)
	c.Assert(err, IsNil)
	defer func() { s.client.client = originalRPC }()
	originalReorgWindow := s.client.cfg.BlockScanner.MaxReorgRescanBlocks
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	defer func() { s.client.cfg.BlockScanner.MaxReorgRescanBlocks = originalReorgWindow }()
	s.client.consolidateInProgress.Store(true)
	txs, err := s.client.FetchTxs(183, 10000)
	c.Assert(errors.Is(err, errShieldedTrialLimitExhausted), Equals, true, Commentf("FetchTxs error: %v, decrypt calls: %d, config calls: %d, txs: %d", err, calls, configCalls, len(txs.TxArray)))
	c.Assert(txs.TxArray, HasLen, 0)
	c.Assert(calls, Equals, 1)
	c.Assert(configCalls, Equals, 1)
	pending, err := s.client.temporalStorage.GetPendingZcashRescans()
	c.Assert(err, IsNil)
	c.Assert(pending, DeepEquals, []int64{182})
	// Simulate lost in-memory counters on restart; persisted results still progress.
	s.client.lastShieldedTrialHeight = 0
	s.client.shieldedTrialsThisBlock = 0
	txs, err = s.client.FetchTxs(183, 10000)
	c.Assert(err, IsNil)
	c.Assert(calls, Equals, 2)
	c.Assert(configCalls, Equals, 2)
	pending, err = s.client.temporalStorage.GetPendingZcashRescans()
	c.Assert(err, IsNil)
	c.Assert(pending, HasLen, 0)
	c.Assert(txs.TxArray, HasLen, 2)
	c.Assert(txs.TxArray[0].Tx, Equals, block.Tx[0].Txid)
	c.Assert(txs.TxArray[1].Tx, Equals, block.Tx[102].Txid)
	c.Assert(txs.TxArray[1].Memo, Equals, "SWAP:BTC.BTC:bc1qexample")
	txs, err = s.client.FetchTxs(183, 10000)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 0)
	c.Assert(calls, Equals, 2)
}

type retryMemoStorage struct {
	storage
	failRead, failWrite bool
}

func (s retryMemoStorage) GetShieldedMemoResult(key string) (*utxo.ShieldedMemoResult, error) {
	if s.failRead {
		return nil, errors.New("temporary read failure")
	}
	return s.storage.GetShieldedMemoResult(key)
}

func (s retryMemoStorage) SaveShieldedMemoResult(key string, result utxo.ShieldedMemoResult) error {
	if s.failWrite {
		return errors.New("temporary write failure")
	}
	return s.storage.SaveShieldedMemoResult(key, result)
}

func (s *ZcashSuite) TestShieldedRetryCacheInputsAndFailures(c *C) {
	calls := 0
	restore := stubDecryptors(func([]byte, []byte, uint32, zec.Network) (string, error) { calls++; return "", nil }, nil)
	defer restore()
	restoreBridge := s.withShieldedMimir(map[string]int64{constants.ZECShieldedMemoEnabled.String(): 1, constants.ZECMaxTrialDecryptionsPerBlock.String(): 10})
	defer restoreBridge()
	tx := rpc.TxVerbose{Txid: "cache-input", Hex: "deadbeef", VShieldedOutput: []interface{}{true}}
	original := s.client.temporalStorage
	s.client.temporalStorage = retryMemoStorage{storage: original, failWrite: true}
	_, err := s.client.extractShieldedMemo(&tx, 700)
	c.Assert(errors.Is(err, errShieldedMemoRetry), Equals, true)
	c.Assert(calls, Equals, 1)
	s.client.temporalStorage = original
	_, err = s.client.extractShieldedMemo(&tx, 700)
	c.Assert(err, IsNil)
	c.Assert(calls, Equals, 2)
	_, err = s.client.extractShieldedMemo(&tx, 700)
	c.Assert(err, IsNil)
	c.Assert(calls, Equals, 2)
	_, err = s.client.extractShieldedMemo(&tx, 701)
	c.Assert(err, IsNil)
	c.Assert(calls, Equals, 3)
	tx.Hex = "beef"
	_, err = s.client.extractShieldedMemo(&tx, 701)
	c.Assert(err, IsNil)
	c.Assert(calls, Equals, 4)
	s.client.temporalStorage = retryMemoStorage{storage: original, failRead: true}
	_, err = s.client.extractShieldedMemo(&tx, 701)
	c.Assert(errors.Is(err, errShieldedMemoRetry), Equals, true)
	c.Assert(calls, Equals, 4)
	s.client.temporalStorage = original
}

func (s *ZcashSuite) TestPrevoutRPCFailuresRetryWholeBlock(c *C) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		c.Assert(json.NewEncoder(w).Encode(map[string]interface{}{
			"result": nil,
			"error":  map[string]interface{}{"code": -28, "message": "Loading block index"},
			"id":     1,
		}), IsNil)
	}))
	defer server.Close()

	client, err := rpc.NewZcashClient(server.URL, "", "", 0, s.client.logger)
	c.Assert(err, IsNil)
	oldClient := s.client.client
	s.client.client = client
	defer func() { s.client.client = oldClient }()

	tx := &rpc.TxVerbose{Vin: []rpc.Vin{{Txid: strings.Repeat("0", 64)}}}
	_, err = s.client.getSender(tx)
	c.Assert(errors.Is(err, errZcashScanRetry), Equals, true)
	_, err = s.client.getGas(tx, semver.Version{})
	c.Assert(errors.Is(err, errZcashScanRetry), Equals, true)
	c.Assert(calls, Equals, 2)
}

func (s *ZcashSuite) TestShieldedCoinbaseWithAsgardOutputDoesNotBlockExtractTxs(c *C) {
	asgards, err := s.client.getAsgardAddresses()
	c.Assert(err, IsNil)
	c.Assert(len(asgards) > 0, Equals, true)

	rpcCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rpcCalls++
		c.Assert(json.NewEncoder(w).Encode(map[string]interface{}{
			"result": nil,
			"error":  map[string]interface{}{"code": -5, "message": "No such mempool or blockchain transaction"},
			"id":     1,
		}), IsNil)
	}))
	defer server.Close()
	client, err := rpc.NewZcashClient(server.URL, "", "", 0, s.client.logger)
	c.Assert(err, IsNil)
	oldClient := s.client.client
	s.client.client = client
	defer func() { s.client.client = oldClient }()

	block := &rpc.BlockWithTx{Block: rpc.Block{Height: 900}, Tx: []rpc.TxVerbose{{
		Txid:            "shielded-coinbase",
		Vin:             []rpc.Vin{{Coinbase: "0101"}},
		Vout:            []rpc.Vout{{Value: 1, ScriptPubKey: rpc.ScriptPubKey{Addresses: []string{asgards[0].String()}}}},
		VShieldedOutput: []interface{}{map[string]interface{}{"note": true}},
	}}}
	result, err := s.client.extractTxs(block)
	c.Assert(err, IsNil)
	c.Assert(result.TxArray, HasLen, 0)
	c.Assert(rpcCalls, Equals, 0)
}

func (s *ZcashSuite) TestPrevoutCacheAvoidsRepeatedSenderAndGasRPCs(c *C) {
	calls := 0
	parentID := strings.Repeat("1", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		c.Assert(json.NewEncoder(w).Encode(map[string]interface{}{
			"result": map[string]interface{}{
				"txid": parentID,
				"vout": []interface{}{map[string]interface{}{
					"value": 0.1,
					"n":     0,
					"scriptPubKey": map[string]interface{}{
						"type": "pubkeyhash", "hex": "76a914" + strings.Repeat("11", 20) + "88ac", "addresses": []string{"t1testaddress"},
					},
				}},
			},
			"error": nil,
			"id":    1,
		}), IsNil)
	}))
	defer server.Close()
	client, err := rpc.NewZcashClient(server.URL, "", "", 0, s.client.logger)
	c.Assert(err, IsNil)
	oldClient := s.client.client
	s.client.client = client
	defer func() { s.client.client = oldClient }()
	s.client.clearPrevoutCache()

	tx := &rpc.TxVerbose{
		Vin:  []rpc.Vin{{Txid: parentID}},
		Vout: []rpc.Vout{{Value: 0.09}},
	}
	_, err = s.client.getSender(tx)
	c.Assert(err, IsNil)
	_, err = s.client.getGas(tx, semver.MustParse("1.134.0"))
	c.Assert(err, IsNil)
	_, err = s.client.getSender(tx)
	c.Assert(err, IsNil)
	_, err = s.client.getGas(tx, semver.MustParse("1.134.0"))
	c.Assert(err, IsNil)
	c.Assert(calls, Equals, 1)

	s.client.clearPrevoutCache()
	_, err = s.client.getSender(tx)
	c.Assert(err, IsNil)
	c.Assert(calls, Equals, 2)
}

func (s *ZcashSuite) TestPrevoutRPCErrorClassification(c *C) {
	transient := []error{
		errors.New("dial tcp: i/o timeout"),
		btcjson.NewRPCError(btcjson.ErrRPCInWarmup, "Loading block index"),
		btcjson.NewRPCError(btcjson.ErrRPCInternal.Code, "temporary internal error"),
	}
	for _, err := range transient {
		c.Assert(errors.Is(wrapPrevoutRPCError("prevout", err), errZcashScanRetry), Equals, true, Commentf("%v", err))
		c.Assert(btypes.IsRetryableBlockScanError(wrapPrevoutRPCError("prevout", err)), Equals, true, Commentf("%v", err))
	}
	permanent := []error{
		btcjson.NewRPCError(btcjson.ErrRPCNoTxInfo, "No such mempool or blockchain transaction"),
		btcjson.NewRPCError(btcjson.ErrRPCNoTxInfo, "No information available; use -txindex"),
		btcjson.NewRPCError(btcjson.ErrRPCInvalidParams.Code, "invalid transaction id"),
	}
	for _, err := range permanent {
		c.Assert(errors.Is(wrapPrevoutRPCError("prevout", err), errZcashScanRetry), Equals, false, Commentf("%v", err))
		c.Assert(btypes.IsRetryableBlockScanError(wrapPrevoutRPCError("prevout", err)), Equals, false, Commentf("%v", err))
	}
}

type countedShieldedBridge struct {
	mayaclient.MayachainBridge
	calls *int
	fail  bool
}

func (b countedShieldedBridge) GetInboundAddressForChain(chain common.Chain) (*openapi.InboundAddress, error) {
	*b.calls++
	if b.fail {
		return nil, errors.New("temporary configuration failure")
	}
	return b.MayachainBridge.GetInboundAddressForChain(chain)
}

func (s *ZcashSuite) TestShieldedConfigurationAndTerminalErrorReplay(c *C) {
	calls := 0
	restore := stubDecryptors(func([]byte, []byte, uint32, zec.Network) (string, error) {
		calls++
		return "", errors.New("invalid local memo encoding")
	}, nil)
	defer restore()
	restoreBridge := s.withShieldedMimir(map[string]int64{constants.ZECShieldedMemoEnabled.String(): 1, constants.ZECMaxTrialDecryptionsPerBlock.String(): 10})
	defer restoreBridge()
	original := s.client.bridge
	queries := 0
	s.client.bridge = countedShieldedBridge{MayachainBridge: original, calls: &queries, fail: true}
	tx := rpc.TxVerbose{Txid: "terminal-error-replay", Hex: "deadbeef", VShieldedOutput: []interface{}{true}}
	_, err := s.client.extractShieldedMemo(&tx, 702)
	c.Assert(errors.Is(err, errShieldedMemoRetry), Equals, true)
	c.Assert(calls, Equals, 0)
	s.client.bridge = countedShieldedBridge{MayachainBridge: original, calls: &queries}
	_, err = s.client.extractShieldedMemo(&tx, 702)
	c.Assert(err, ErrorMatches, ".*invalid local memo encoding.*")
	c.Assert(calls, Equals, 1)
	// A terminal pure computation is replayed without another trial; the earlier
	// temporary configuration error did not create any terminal cache entry.
	_, err = s.client.extractShieldedMemo(&tx, 702)
	c.Assert(err, ErrorMatches, ".*invalid local memo encoding.*")
	c.Assert(calls, Equals, 1)
}
