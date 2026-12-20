// Package evmtest serves a mock EVM JSON-RPC node over a chain that tests can reorg
// and whose receipt lookups can be made to fail.
package evmtest

import (
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"

	ecommon "github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	etypes "github.com/ethereum/go-ethereum/core/types"
)

// Chain is the canonical chain the mock node serves.
type Chain struct {
	Server *httptest.Server

	mu           sync.Mutex
	blocks       map[int64]*etypes.Block
	txBlock      map[ecommon.Hash]*etypes.Block
	failReceipts map[int64]int
	reverted     map[ecommon.Hash]bool
}

// NewChain starts a mock node with an empty chain.
func NewChain() *Chain {
	f := &Chain{
		blocks:       map[int64]*etypes.Block{},
		txBlock:      map[ecommon.Hash]*etypes.Block{},
		failReceipts: map[int64]int{},
		reverted:     map[ecommon.Hash]bool{},
	}
	f.Server = httptest.NewServer(f)
	return f
}

// Close stops the mock node.
func (f *Chain) Close() { f.Server.Close() }

// SetBlock makes a block holding txs the canonical block at height, on top of the
// canonical block at height-1. Replacing a block reorgs the chain: its txs are no
// longer found, and the blocks above it must be set again to build on it. salt
// distinguishes the blocks of two forks at the same height.
func (f *Chain) SetBlock(height int64, salt byte, txs ...*etypes.Transaction) *etypes.Block {
	f.mu.Lock()
	defer f.mu.Unlock()
	header := &etypes.Header{
		UncleHash:   etypes.EmptyUncleHash,
		TxHash:      etypes.EmptyTxsHash,
		ReceiptHash: etypes.EmptyReceiptsHash,
		Difficulty:  big.NewInt(0),
		Number:      big.NewInt(height),
		GasLimit:    30_000_000,
		Time:        uint64(height),
		Extra:       []byte{salt},
		BaseFee:     big.NewInt(1e9),
	}
	if parent, ok := f.blocks[height-1]; ok {
		header.ParentHash = parent.Hash()
	}
	if len(txs) > 0 {
		header.TxHash = ecommon.BytesToHash([]byte{1, salt}) // only checked to be non-empty
	}
	if old, ok := f.blocks[height]; ok {
		for _, tx := range old.Transactions() {
			delete(f.txBlock, tx.Hash())
		}
	}
	block := etypes.NewBlockWithHeader(header).WithBody(etypes.Body{Transactions: txs})
	f.blocks[height] = block
	for _, tx := range txs {
		f.txBlock[tx.Hash()] = block
	}
	return block
}

// FailReceipts makes the next times receipt requests for the txs of the canonical
// block at height fail (a batch request fails once per batch, and so does an
// eth_getBlockReceipts request).
func (f *Chain) FailReceipts(height int64, times int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failReceipts[height] = times
}

// Revert makes the receipts of the tx with hash report that it reverted (status 0),
// in whichever block it is mined, until reverted is set to false again.
func (f *Chain) Revert(hash ecommon.Hash, reverted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reverted[hash] = reverted
}

type request struct {
	ID     json.RawMessage   `json:"id"`
	Method string            `json:"method"`
	Params []json.RawMessage `json:"params"`
}

type response struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      json.RawMessage  `json:"id"`
	Result  interface{}      `json:"result"`
	Error   *json.RawMessage `json:"error,omitempty"`
}

// ServeHTTP answers single and batch JSON-RPC requests.
func (f *Chain) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, err := io.ReadAll(req.Body)
	if err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return
	}
	var out interface{}
	if strings.HasPrefix(strings.TrimSpace(string(body)), "[") {
		var reqs []request
		if err = json.Unmarshal(body, &reqs); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		failed := map[int64]bool{}
		resps := make([]response, 0, len(reqs))
		for _, r := range reqs {
			resps = append(resps, f.answer(r, failed))
		}
		for height := range failed {
			f.failReceipts[height]--
		}
		out = resps
	} else {
		var r request
		if err = json.Unmarshal(body, &r); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		failed := map[int64]bool{}
		out = f.answer(r, failed)
		for height := range failed {
			f.failReceipts[height]--
		}
	}
	buf, err := json.Marshal(out)
	if err != nil {
		http.Error(rw, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = rw.Write(buf)
}

func (f *Chain) answer(r request, failed map[int64]bool) response {
	resp := response{JSONRPC: "2.0", ID: r.ID}
	fail := func(msg string) response {
		e := json.RawMessage(fmt.Sprintf(`{"code":-32000,"message":%q}`, msg))
		resp.Error = &e
		return resp
	}
	param := func(i int) string {
		var s string
		if i < len(r.Params) {
			_ = json.Unmarshal(r.Params[i], &s)
		}
		return s
	}
	switch r.Method {
	case "eth_getBlockByNumber":
		height, err := strconv.ParseInt(strings.TrimPrefix(param(0), "0x"), 16, 64)
		if err != nil {
			return fail(err.Error())
		}
		block, ok := f.blocks[height]
		if !ok {
			return resp // null: not found
		}
		resp.Result = blockJSON(block)
	case "eth_getTransactionByHash":
		hash := ecommon.HexToHash(param(0))
		block, ok := f.txBlock[hash]
		if !ok {
			return resp
		}
		for _, tx := range block.Transactions() {
			if tx.Hash() == hash {
				resp.Result = txJSON(tx, block)
			}
		}
	case "eth_getTransactionReceipt":
		hash := ecommon.HexToHash(param(0))
		block, ok := f.txBlock[hash]
		if !ok {
			return resp
		}
		if f.failReceipts[block.Number().Int64()] > 0 {
			failed[block.Number().Int64()] = true
			return fail("receipt lookup failed")
		}
		resp.Result = f.receipt(hash, block)
	case "eth_getBlockReceipts":
		height, err := strconv.ParseInt(strings.TrimPrefix(param(0), "0x"), 16, 64)
		if err != nil {
			return fail(err.Error())
		}
		block, ok := f.blocks[height]
		if !ok {
			return resp
		}
		if f.failReceipts[height] > 0 {
			failed[height] = true
			return fail("receipt lookup failed")
		}
		receipts := make([]*etypes.Receipt, 0, block.Transactions().Len())
		for _, tx := range block.Transactions() {
			receipts = append(receipts, f.receipt(tx.Hash(), block))
		}
		resp.Result = receipts
	default:
		return fail("unsupported method " + r.Method)
	}
	return resp
}

func (f *Chain) receipt(hash ecommon.Hash, block *etypes.Block) *etypes.Receipt {
	status := etypes.ReceiptStatusSuccessful
	if f.reverted[hash] {
		status = etypes.ReceiptStatusFailed
	}
	return &etypes.Receipt{
		Status:            status,
		GasUsed:           21000,
		EffectiveGasPrice: big.NewInt(25e9),
		TxHash:            hash,
		BlockNumber:       block.Number(),
		BlockHash:         block.Hash(),
		Logs:              []*etypes.Log{},
	}
}

func blockJSON(block *etypes.Block) map[string]interface{} {
	raw, _ := json.Marshal(block.Header())
	m := map[string]interface{}{}
	_ = json.Unmarshal(raw, &m)
	txs := make([]interface{}, 0, block.Transactions().Len())
	for _, tx := range block.Transactions() {
		txs = append(txs, txJSON(tx, block))
	}
	m["transactions"] = txs
	m["uncles"] = []string{}
	return m
}

func txJSON(tx *etypes.Transaction, block *etypes.Block) map[string]interface{} {
	raw, _ := tx.MarshalJSON()
	m := map[string]interface{}{}
	_ = json.Unmarshal(raw, &m)
	m["blockHash"] = block.Hash()
	m["blockNumber"] = hexutil.EncodeBig(block.Number())
	return m
}
