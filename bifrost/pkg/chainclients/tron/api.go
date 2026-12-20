package tron

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxResponseBytes bounds every java-tron HTTP response (a full mainnet block
// with its transactions is a few MB).
const maxResponseBytes = 32 << 20

// errNotFound is a definitive "does not exist" answer from the node (java-tron
// answers an unknown block, transaction or account with "{}").
var errNotFound = errors.New("not found on the TRON node")

// tronAPI is a minimal java-tron HTTP client. Every read that feeds
// observations, balances or signing goes to the solidity API (/walletsolidity,
// irreversible blocks only); the full-node API (/wallet) is used for chain
// parameters and to broadcast.
type tronAPI struct {
	fullNode string
	solidity string
	http     *http.Client
	timeout  time.Duration
}

func newTronAPI(fullNode, solidity string, timeout time.Duration) (*tronAPI, error) {
	for _, u := range []string{fullNode, solidity} {
		parsed, err := url.Parse(u)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return nil, fmt.Errorf("invalid TRON API url %q", redactURL(u))
		}
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &tronAPI{
		fullNode: strings.TrimRight(fullNode, "/"),
		solidity: strings.TrimRight(solidity, "/"),
		http:     &http.Client{Timeout: timeout},
		timeout:  timeout,
	}, nil
}

// redactURL returns scheme://host of an API url, for logs and errors: the
// userinfo, path and query, which may carry an API key, are left out.
func redactURL(u string) string {
	parsed, err := url.Parse(u)
	if err != nil || parsed.Host == "" {
		return "<unparsable url>"
	}
	return parsed.Scheme + "://" + parsed.Host
}

// ---------------------------------------------------------------- types

type apiBlock struct {
	BlockID string `json:"blockID"`
	Header  struct {
		RawData struct {
			Number    int64 `json:"number"`
			Timestamp int64 `json:"timestamp"`
		} `json:"raw_data"`
	} `json:"block_header"`
	Transactions []apiTransaction `json:"transactions"`
}

type apiTransaction struct {
	TxID    string `json:"txID"`
	RawData struct {
		Contract []apiContract `json:"contract"`
		Data     string        `json:"data"`
	} `json:"raw_data"`
	Ret []struct {
		ContractRet string `json:"contractRet"`
	} `json:"ret"`
}

type apiContract struct {
	Type      string `json:"type"`
	Parameter struct {
		Value struct {
			OwnerAddress    string `json:"owner_address"`
			ToAddress       string `json:"to_address"`
			Amount          int64  `json:"amount"`
			ContractAddress string `json:"contract_address"`
			Data            string `json:"data"`
			CallValue       int64  `json:"call_value"`
			CallTokenValue  int64  `json:"call_token_value"`
			TokenID         int64  `json:"token_id"`
		} `json:"value"`
	} `json:"parameter"`
}

type apiLog struct {
	Address string   `json:"address"`
	Topics  []string `json:"topics"`
	Data    string   `json:"data"`
}

type apiTransactionInfo struct {
	ID          string `json:"id"`
	Fee         int64  `json:"fee"`
	BlockNumber int64  `json:"blockNumber"`
	Result      string `json:"result"` // "FAILED" for a failed contract, empty on success
	Receipt     struct {
		Result string `json:"result"`
	} `json:"receipt"`
	Log []apiLog `json:"log"`
}

type apiAccount struct {
	Address string `json:"address"`
	Balance int64  `json:"balance"`
	Type    string `json:"type"`
}

type apiConstantResult struct {
	Result struct {
		Result  bool   `json:"result"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"result"`
	EnergyUsed     int64    `json:"energy_used"`
	ConstantResult []string `json:"constant_result"`
	Transaction    struct {
		Ret []struct {
			Ret string `json:"ret"`
		} `json:"ret"`
	} `json:"transaction"`
}

type apiBroadcastResponse struct {
	Result  bool   `json:"result"`
	TxID    string `json:"txid"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type chainParameters struct {
	MemoFee      int64
	EnergyFee    int64
	BandwidthFee int64
}

// ---------------------------------------------------------------- calls

// GetNowBlockSolid returns the latest solidified block header.
func (a *tronAPI) GetNowBlockSolid() (apiBlock, error) {
	var b apiBlock
	if err := a.post(a.solidity, "walletsolidity/getnowblock", nil, &b); err != nil {
		return apiBlock{}, err
	}
	if err := checkBlockID(b, -1); err != nil {
		return apiBlock{}, err
	}
	return b, nil
}

// GetBlockSolid returns the solidified block at height. A block the node does
// not have (yet) is errNotFound; one that is not the requested height is an
// error. Neither is ever treated as an empty block.
func (a *tronAPI) GetBlockSolid(height int64) (apiBlock, error) {
	var b apiBlock
	if err := a.post(a.solidity, "walletsolidity/getblockbynum", map[string]any{"num": height}, &b); err != nil {
		return apiBlock{}, err
	}
	if b.BlockID == "" && b.Header.RawData.Number == 0 && len(b.Transactions) == 0 {
		return apiBlock{}, fmt.Errorf("block %d: %w", height, errNotFound)
	}
	if err := checkBlockID(b, height); err != nil {
		return apiBlock{}, err
	}
	return b, nil
}

// checkBlockID verifies the block number and that the id embeds it (a TRON
// block id starts with the 8-byte big-endian block number).
func checkBlockID(b apiBlock, want int64) error {
	n := b.Header.RawData.Number
	if want >= 0 && n != want {
		return fmt.Errorf("asked block %d, node returned block %d", want, n)
	}
	id, err := hex.DecodeString(b.BlockID)
	if err != nil || len(id) != 32 {
		return fmt.Errorf("block %d has an invalid id %q", n, b.BlockID)
	}
	var embedded int64
	for _, x := range id[:8] {
		embedded = embedded<<8 | int64(x)
	}
	if embedded != n || n <= 0 {
		return fmt.Errorf("block id %s does not match block number %d", b.BlockID, n)
	}
	return nil
}

// GetTransactionInfoSolid returns the receipt of a solidified transaction.
func (a *tronAPI) GetTransactionInfoSolid(txid string) (apiTransactionInfo, error) {
	var info apiTransactionInfo
	if err := a.post(a.solidity, "walletsolidity/gettransactioninfobyid", map[string]any{"value": txid}, &info); err != nil {
		return apiTransactionInfo{}, err
	}
	if info.ID == "" {
		return apiTransactionInfo{}, fmt.Errorf("receipt of %s: %w", txid, errNotFound)
	}
	return info, nil
}

// GetTransactionSolid returns a transaction of a solidified block, or nil when
// it is in none.
func (a *tronAPI) GetTransactionSolid(txid string) (*apiTransaction, error) {
	var tx apiTransaction
	if err := a.post(a.solidity, "walletsolidity/gettransactionbyid", map[string]any{"value": txid}, &tx); err != nil {
		return nil, err
	}
	if tx.TxID == "" {
		return nil, nil
	}
	if !strings.EqualFold(tx.TxID, txid) {
		return nil, fmt.Errorf("asked transaction %s, node returned %s", txid, tx.TxID)
	}
	return &tx, nil
}

// GetAccountSolid returns the solidified account; an account that does not
// exist (never activated) is returned with zero balance and no error.
func (a *tronAPI) GetAccountSolid(address string) (apiAccount, error) {
	var acct apiAccount
	if err := a.post(a.solidity, "walletsolidity/getaccount", map[string]any{"address": address, "visible": true}, &acct); err != nil {
		return apiAccount{}, err
	}
	if acct.Balance < 0 {
		return apiAccount{}, fmt.Errorf("negative balance for %s", address)
	}
	return acct, nil
}

// TriggerConstantSolid runs a read-only contract call on the solidified state.
func (a *tronAPI) TriggerConstantSolid(owner, contract, selector, parameter string) (apiConstantResult, error) {
	var res apiConstantResult
	err := a.post(a.solidity, "walletsolidity/triggerconstantcontract", map[string]any{
		"owner_address":     owner,
		"contract_address":  contract,
		"function_selector": selector,
		"parameter":         parameter,
		"visible":           true,
	}, &res)
	return res, err
}

// reverted reports whether a constant call failed or reverted.
func (r apiConstantResult) reverted() bool {
	if !r.Result.Result || r.Result.Code != "" {
		return true
	}
	for _, ret := range r.Transaction.Ret {
		// java-tron's contractResult enum misspells its success value; match it as sent.
		// trunk-ignore(codespell/misspelled,golangci-lint/misspell)
		if ret.Ret != "" && ret.Ret != "SUCESS" && ret.Ret != "SUCCESS" { //nolint:misspell
			return true
		}
	}
	return false
}

// GetChainParameters returns the fee parameters of the chain.
func (a *tronAPI) GetChainParameters() (chainParameters, error) {
	var resp struct {
		ChainParameter []struct {
			Key   string `json:"key"`
			Value int64  `json:"value"`
		} `json:"chainParameter"`
	}
	if err := a.post(a.fullNode, "wallet/getchainparameters", nil, &resp); err != nil {
		return chainParameters{}, err
	}
	var p chainParameters
	found := 0
	for _, kv := range resp.ChainParameter {
		switch kv.Key {
		case "getMemoFee":
			p.MemoFee = kv.Value
			found |= 1
		case "getEnergyFee":
			p.EnergyFee = kv.Value
			found |= 2
		case "getTransactionFee":
			p.BandwidthFee = kv.Value
			found |= 4
		}
	}
	if found != 7 || p.MemoFee < 0 || p.EnergyFee <= 0 || p.BandwidthFee <= 0 {
		return chainParameters{}, fmt.Errorf("incomplete TRON chain parameters: %+v", p)
	}
	return p, nil
}

// BroadcastHex broadcasts a protobuf-encoded signed transaction.
func (a *tronAPI) BroadcastHex(signed []byte) (apiBroadcastResponse, error) {
	var resp apiBroadcastResponse
	err := a.post(a.fullNode, "wallet/broadcasthex", map[string]any{"transaction": hex.EncodeToString(signed)}, &resp)
	return resp, err
}

// ---------------------------------------------------------------- transport

func (a *tronAPI) post(base, path string, params, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), a.timeout)
	defer cancel()
	body := []byte("{}")
	if params != nil {
		var err error
		if body, err = json.Marshal(params); err != nil {
			return fmt.Errorf("fail to encode %s request: %w", path, err)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/"+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("fail to create %s request: %w", path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		// the url.Error repeats the full url, which may carry an API key
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return fmt.Errorf("fail to call %s at %s: %w", path, redactURL(base), err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("fail to read %s response: %w", path, err)
	}
	if len(data) > maxResponseBytes {
		return fmt.Errorf("%s response exceeds %d bytes", path, maxResponseBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: response status %d", path, resp.StatusCode)
	}
	// java-tron reports some failures with HTTP 200 and an "Error" field
	var errResp struct {
		Error json.RawMessage `json:"Error"`
	}
	if json.Unmarshal(data, &errResp) == nil && len(errResp.Error) > 0 && string(errResp.Error) != "null" {
		return fmt.Errorf("%s: node error %s", path, errResp.Error)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("fail to decode %s response: %w", path, err)
	}
	return nil
}
