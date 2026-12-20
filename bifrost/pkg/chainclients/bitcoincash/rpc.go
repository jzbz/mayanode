package bitcoincash

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/btcsuite/btcd/btcjson"
	"github.com/gcash/bchd/wire"

	baseutxorpc "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/utxo/rpc"
)

// The JSON types below follow Bitcoin Cash Node's RPC output. btcjson drops the
// CashTokens "tokenData" field, which the client needs to never credit or spend
// an output that carries tokens, so the types are local.

type scriptPubKeyResult struct {
	Asm       string   `json:"asm"`
	Hex       string   `json:"hex"`
	Type      string   `json:"type"`
	Addresses []string `json:"addresses,omitempty"`
}

type voutResult struct {
	Value        float64            `json:"value"`
	N            uint32             `json:"n"`
	ScriptPubKey scriptPubKeyResult `json:"scriptPubKey"`
	TokenData    json.RawMessage    `json:"tokenData,omitempty"`
}

// hasTokens reports whether the output carries CashTokens.
func (v voutResult) hasTokens() bool {
	return hasTokenData(v.TokenData)
}

type scriptSigResult struct {
	Asm string `json:"asm"`
	Hex string `json:"hex"`
}

type vinResult struct {
	Coinbase  string           `json:"coinbase,omitempty"`
	Txid      string           `json:"txid"`
	Vout      uint32           `json:"vout"`
	ScriptSig *scriptSigResult `json:"scriptSig,omitempty"`
	Sequence  uint32           `json:"sequence"`
}

// IsCoinBase reports whether the input is a coinbase input.
func (v vinResult) IsCoinBase() bool {
	return v.Coinbase != ""
}

type txResult struct {
	Hex           string       `json:"hex"`
	Txid          string       `json:"txid"`
	Hash          string       `json:"hash"`
	Size          int32        `json:"size"`
	Version       int32        `json:"version"`
	LockTime      uint32       `json:"locktime"`
	Vin           []vinResult  `json:"vin"`
	Vout          []voutResult `json:"vout"`
	BlockHash     string       `json:"blockhash,omitempty"`
	Confirmations uint64       `json:"confirmations,omitempty"`
}

type blockResult struct {
	Hash         string     `json:"hash"`
	Height       int64      `json:"height"`
	PreviousHash string     `json:"previousblockhash"`
	Tx           []txResult `json:"tx"`
}

type unspentResult struct {
	TxID          string          `json:"txid"`
	Vout          uint32          `json:"vout"`
	ScriptPubKey  string          `json:"scriptPubKey"`
	Amount        float64         `json:"amount"`
	Confirmations int64           `json:"confirmations"`
	TokenData     json.RawMessage `json:"tokenData,omitempty"`
}

// hasTokens reports whether the unspent output carries CashTokens.
func (u unspentResult) hasTokens() bool {
	return hasTokenData(u.TokenData)
}

func hasTokenData(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null"
}

type networkInfoResult struct {
	RelayFee float64 `json:"relayfee"`
}

type blockStatsResult struct {
	// Bitcoin Cash Node reports fee rates in BCH per byte.
	AverageFeeRate float64 `json:"avgfeerate"`
}

// rpcClient is the subset of the base UTXO RPC client the BCH client uses.
type rpcClient interface {
	GetBlockCount() (int64, error)
	GetBlockHash(height int64) (string, error)
	Call(result any, method string, args ...interface{}) error
}

var _ rpcClient = (*baseutxorpc.Client)(nil)

// bchRPC wraps the JSON-RPC client with the BCH typed calls.
type bchRPC struct {
	c rpcClient
}

// rpcError converts a JSON-RPC 2.0 error object (go-ethereum rpc.Error) into a
// btcjson.RPCError, so the shared not-found classifiers work whatever the
// daemon's HTTP status.
func rpcError(err error) error {
	if err == nil {
		return nil
	}
	var rpcErr *btcjson.RPCError
	if errors.As(err, &rpcErr) {
		return rpcErr
	}
	var coded interface{ ErrorCode() int }
	if errors.As(err, &coded) {
		return btcjson.NewRPCError(btcjson.RPCErrorCode(coded.ErrorCode()), err.Error())
	}
	return err
}

func (r *bchRPC) call(result any, method string, args ...interface{}) error {
	return rpcError(r.c.Call(result, method, args...))
}

func (r *bchRPC) getBlockCount() (int64, error) {
	n, err := r.c.GetBlockCount()
	return n, rpcError(err)
}

func (r *bchRPC) getBlockHash(height int64) (string, error) {
	h, err := r.c.GetBlockHash(height)
	return h, rpcError(err)
}

// getBlock returns the block at height with every transaction decoded
// (getblock verbosity 2).
func (r *bchRPC) getBlock(height int64) (*blockResult, error) {
	hash, err := r.getBlockHash(height)
	if err != nil {
		return nil, err
	}
	var block blockResult
	if err = r.call(&block, "getblock", hash, 2); err != nil {
		return nil, err
	}
	return &block, nil
}

func (r *bchRPC) getRawTransactionVerbose(txid string) (*txResult, error) {
	var tx txResult
	if err := r.call(&tx, "getrawtransaction", txid, true); err != nil {
		return nil, err
	}
	return &tx, nil
}

func (r *bchRPC) getBestBlockHash() (string, error) {
	var hash string
	if err := r.call(&hash, "getbestblockhash"); err != nil {
		return "", err
	}
	return hash, nil
}

// getBlockTxIDs returns the txids of the block blockHash (getblock
// verbosity 1), the coinbase first.
func (r *bchRPC) getBlockTxIDs(blockHash string) ([]string, error) {
	var block struct {
		Tx []string `json:"tx"`
	}
	if err := r.call(&block, "getblock", blockHash, 1); err != nil {
		return nil, err
	}
	return block.Tx, nil
}

// getRawTransactionInBlock looks txid up in the block blockHash only, which
// does not need the txindex.
func (r *bchRPC) getRawTransactionInBlock(txid, blockHash string) (*txResult, error) {
	var tx txResult
	if err := r.call(&tx, "getrawtransaction", txid, true, blockHash); err != nil {
		return nil, err
	}
	return &tx, nil
}

func (r *bchRPC) getMempoolEntry(txid string) (json.RawMessage, error) {
	var entry json.RawMessage
	if err := r.call(&entry, "getmempoolentry", txid); err != nil {
		return nil, err
	}
	return entry, nil
}

func (r *bchRPC) getRawMempool() ([]string, error) {
	var txids []string
	if err := r.call(&txids, "getrawmempool"); err != nil {
		return nil, err
	}
	return txids, nil
}

// listUnspent returns the unspent outputs of address, including the
// CashTokens ones (callers filter and count them). Bitcoin Cash Node hides
// those unless includeTokens is set.
func (r *bchRPC) listUnspent(minConf, maxConf int, address string) ([]unspentResult, error) {
	var unspent []unspentResult
	opts := map[string]bool{"includeTokens": true}
	if err := r.call(&unspent, "listunspent", minConf, maxConf, []string{address}, true, opts); err != nil {
		return nil, err
	}
	return unspent, nil
}

// importAddress adds address to the node's default wallet as watch-only.
// Bitcoin Cash Node loads a default wallet, so no createwallet is needed (its
// createwallet does not take the Bitcoin Core arguments).
func (r *bchRPC) importAddress(address string, rescan bool) error {
	return r.call(nil, "importaddress", address, "", rescan)
}

func (r *bchRPC) getNetworkInfo() (*networkInfoResult, error) {
	var info networkInfoResult
	if err := r.call(&info, "getnetworkinfo"); err != nil {
		return nil, err
	}
	return &info, nil
}

// getBlockStatsFeeRate returns the average fee rate of the block in sats per
// byte, rounded to the nearest satoshi.
func (r *bchRPC) getBlockStatsFeeRate(height int64) (uint64, error) {
	hash, err := r.getBlockHash(height)
	if err != nil {
		return 0, err
	}
	var stats blockStatsResult
	if err = r.call(&stats, "getblockstats", hash, []string{"avgfeerate"}); err != nil {
		return 0, err
	}
	if stats.AverageFeeRate <= 0 || math.IsNaN(stats.AverageFeeRate) || math.IsInf(stats.AverageFeeRate, 0) {
		return 0, nil
	}
	sats := math.Round(stats.AverageFeeRate * 1e8)
	if sats >= math.MaxUint32 {
		return math.MaxUint32, nil
	}
	return uint64(sats), nil
}

// sendRawTransaction broadcasts tx and returns its id. allowhighfees is set,
// as THORNode does for Bitcoin Cash Node: without it the node rejects a fee
// above its absolute -maxtxfee (0.1 BCH by default) whatever the size of the
// tx. The signer bounds the fee itself (MaxGas from MAYAChain and a fee-rate
// cap), so the node-side check would only turn a large but valid outbound
// into a broadcast rejection loop.
func (r *bchRPC) sendRawTransaction(tx *wire.MsgTx) (string, error) {
	var buf bytes.Buffer
	if err := tx.Serialize(&buf); err != nil {
		return "", fmt.Errorf("fail to serialize tx: %w", err)
	}
	var txid string
	if err := r.call(&txid, "sendrawtransaction", hex.EncodeToString(buf.Bytes()), true); err != nil {
		return "", err
	}
	return txid, nil
}
