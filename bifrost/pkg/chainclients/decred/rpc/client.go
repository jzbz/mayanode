package rpc

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/decred/dcrd/dcrjson/v4"
	dcrtypes "github.com/decred/dcrd/rpc/jsonrpc/types/v4"
	"github.com/rs/zerolog"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
)

const (
	// DefaultRPCTimeout bounds each dcrd HTTP RPC call when no timeout is configured.
	DefaultRPCTimeout = 2 * time.Minute
	// DefaultMaxRetries bounds retries on transient transport or daemon warmup errors.
	DefaultMaxRetries = 10
	// defaultInitialBackoff is the starting retry delay for transient RPC failures.
	defaultInitialBackoff = 200 * time.Millisecond
	// defaultMaxBackoff caps exponential backoff between retries.
	defaultMaxBackoff = 2 * time.Second
	// defaultMaxRPCResponseBytes caps a single JSON-RPC HTTP response body (64 MiB)
	// so a misbehaving or compromised RPC endpoint cannot OOM-kill bifrost.
	defaultMaxRPCResponseBytes int64 = 64 << 20
	// defaultMaxIdleConnsPerHost keeps pooled connections warm for bounded parallel
	// gettxout verification without repeated TLS handshakes.
	defaultMaxIdleConnsPerHost = 16
	// errRPCInWarmup mirrors bitcoind/dcrd's -28 RPC warmup error code.
	errRPCInWarmup dcrjson.RPCErrorCode = -28
)

var (
	// errResponseTooLarge indicates an RPC HTTP response exceeded maxResponseBytes.
	errResponseTooLarge = errors.New("response body exceeds maximum allowed size")
	// errUnexpectedNullResult indicates a typed JSON-RPC call received JSON null.
	errUnexpectedNullResult = errors.New("unexpected null JSON-RPC result")
)

// Config configures a dcrd JSON-RPC client.
type Config struct {
	Host        string
	User        string
	Pass        string
	TLSCertPath string
	Timeout     time.Duration
	// MaxRetries sets retry attempts on transient errors. Zero defaults to
	// DefaultMaxRetries (10); negative values disable retries.
	MaxRetries     int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	Logger         zerolog.Logger
}

// DCRRPC is the minimal dcrd JSON-RPC interface required by the Decred core
// scanner, UTXO store, finality checker, and outbound signer.
type DCRRPC interface {
	GetBlockCount(ctx context.Context) (int64, error)
	GetBestBlockHash(ctx context.Context) (string, error)
	GetBlockHash(ctx context.Context, height int64) (string, error)
	GetBlockHeaderVerbose(ctx context.Context, hash string) (*dcrtypes.GetBlockHeaderVerboseResult, error)
	GetBlockVerboseTx(ctx context.Context, hash string) (*dcrtypes.GetBlockVerboseResult, error)
	GetBlockVerbose(ctx context.Context, hash string) (*dcrtypes.GetBlockVerboseResult, error)
	GetRawTransactionVerbose(ctx context.Context, txid string) (*dcrtypes.TxRawResult, error)
	GetTxOut(ctx context.Context, txid string, vout uint32, tree int8, includeMempool bool) (*dcrtypes.GetTxOutResult, error)
	GetBlockSubsidy(ctx context.Context, height int64, voters uint16) (*dcrtypes.GetBlockSubsidyResult, error)
	GetRawMempool(ctx context.Context) ([]string, error)
	SendRawTransaction(ctx context.Context, hexTx string, allowHighFees bool) (string, error)
	GetBlockChainInfo(ctx context.Context) (*dcrtypes.GetBlockChainInfoResult, error)
}

// Client is a concurrency-safe HTTP/HTTPS JSON-RPC client for dcrd.
type Client struct {
	endpoint         string
	user             string
	pass             string
	httpClient       *http.Client
	maxRetries       int
	initialBackoff   time.Duration
	maxBackoff       time.Duration
	maxResponseBytes int64
	logger           zerolog.Logger
	nextID           atomic.Uint64
}

var _ DCRRPC = (*Client)(nil)

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

type rpcResponse struct {
	Result json.RawMessage   `json:"result"`
	Error  *dcrjson.RPCError `json:"error"`
	ID     json.RawMessage   `json:"id"`
}

// NewClient creates a new dcrd JSON-RPC client. When TLSCertPath is non-empty,
// the certificate PEM is loaded into a dedicated root CA pool and TLS >= 1.2 is
// strictly enforced (InsecureSkipVerify is never used).
func NewClient(cfg Config) (*Client, error) {
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return nil, errors.New("dcrd rpc host is required")
	}
	if cfg.TLSCertPath != "" && strings.HasPrefix(host, "http://") {
		return nil, errors.New("dcrd rpc: tls_cert_path cannot be used with plaintext http:// host")
	}

	var endpoint string
	switch {
	case strings.HasPrefix(host, "https://"), strings.HasPrefix(host, "http://"):
		endpoint = host
	case cfg.TLSCertPath != "":
		endpoint = "https://" + host
	default:
		endpoint = "http://" + host
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultRPCTimeout
	}
	maxRetries := cfg.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	if maxRetries == 0 && cfg.MaxRetries == 0 {
		maxRetries = DefaultMaxRetries
	}
	initialBackoff := cfg.InitialBackoff
	if initialBackoff <= 0 {
		initialBackoff = defaultInitialBackoff
	}
	maxBackoff := cfg.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = defaultMaxBackoff
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	if transport.MaxIdleConnsPerHost < defaultMaxIdleConnsPerHost {
		transport.MaxIdleConnsPerHost = defaultMaxIdleConnsPerHost
	}
	if transport.MaxIdleConns < defaultMaxIdleConnsPerHost {
		transport.MaxIdleConns = defaultMaxIdleConnsPerHost
	}
	if cfg.TLSCertPath != "" {
		pemBytes, err := os.ReadFile(cfg.TLSCertPath)
		if err != nil {
			return nil, fmt.Errorf("fail to read dcrd tls cert %s: %w", cfg.TLSCertPath, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("fail to parse PEM certificate(s) from %s", cfg.TLSCertPath)
		}
		transport.TLSClientConfig = &tls.Config{
			RootCAs:    pool,
			MinVersion: tls.VersionTLS12,
		}
	} else if strings.HasPrefix(endpoint, "https://") {
		transport.TLSClientConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
		}
	}

	return &Client{
		endpoint:         endpoint,
		user:             cfg.User,
		pass:             cfg.Pass,
		httpClient:       &http.Client{Timeout: timeout, Transport: transport},
		maxRetries:       maxRetries,
		initialBackoff:   initialBackoff,
		maxBackoff:       maxBackoff,
		maxResponseBytes: defaultMaxRPCResponseBytes,
		logger:           cfg.Logger.With().Str("module", "decred_rpc").Logger(),
	}, nil
}

// Call executes a JSON-RPC call against dcrd and unmarshals the result into out.
// If out is nil, the result payload is discarded. Unexpected JSON null results
// return an error when out != nil (methods expecting null use callRaw).
func (c *Client) Call(ctx context.Context, method string, params []any, out any) error {
	raw, err := c.callRaw(ctx, method, params)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return fmt.Errorf("dcrd rpc %s: %w", method, errUnexpectedNullResult)
	}
	if uErr := json.Unmarshal(raw, out); uErr != nil {
		return fmt.Errorf("dcrd rpc %s: fail to unmarshal result: %w", method, uErr)
	}
	return nil
}

func (c *Client) callRaw(ctx context.Context, method string, params []any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if params == nil {
		params = []any{}
	}

	var lastErr error
	backoff := c.initialBackoff
	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw, err := c.callOnce(ctx, method, params)
		if err == nil {
			return raw, nil
		}

		lastErr = err
		if !isRetryableRPCError(err) || attempt == c.maxRetries {
			return nil, err
		}

		c.logger.Debug().
			Err(err).
			Str("method", method).
			Int("attempt", attempt+1).
			Dur("backoff", backoff).
			Msg("retrying transient dcrd rpc call")

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		backoff *= 2
		if backoff > c.maxBackoff {
			backoff = c.maxBackoff
		}
	}
	return nil, lastErr
}

type httpStatusError struct {
	statusCode int
	body       string
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("dcrd rpc http status %d: %s", e.statusCode, e.body)
}

func (c *Client) callOnce(ctx context.Context, method string, params []any) (json.RawMessage, error) {
	reqBody := rpcRequest{
		JSONRPC: "1.0",
		ID:      c.nextID.Add(1),
		Method:  method,
		Params:  params,
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("dcrd rpc %s: fail to marshal request: %w", method, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("dcrd rpc %s: fail to build request: %w", method, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.user != "" || c.pass != "" {
		req.SetBasicAuth(c.user, c.pass)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("dcrd rpc %s: transport error: %w", method, err)
	}
	defer resp.Body.Close()

	maxBytes := c.maxResponseBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxRPCResponseBytes
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("dcrd rpc %s: fail to read body: %w", method, err)
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("dcrd rpc %s: %w (limit %d bytes)", method, errResponseTooLarge, maxBytes)
	}

	// dcrd returns HTTP 500 with a JSON-RPC error object for application errors.
	// Unmarshal the envelope once and reuse jErr/rpcResp on the 2xx path.
	var rpcResp rpcResponse
	var jErr error
	if len(body) > 0 {
		jErr = json.Unmarshal(body, &rpcResp)
		if jErr == nil && rpcResp.Error != nil {
			return nil, rpcResp.Error
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 256 {
			snippet = snippet[:256]
		}
		return nil, &httpStatusError{statusCode: resp.StatusCode, body: snippet}
	}

	if len(body) == 0 {
		return nil, fmt.Errorf("dcrd rpc %s: empty response body", method)
	}
	if jErr != nil {
		return nil, fmt.Errorf("dcrd rpc %s: invalid json response: %w", method, jErr)
	}
	return rpcResp.Result, nil
}

func isRetryableRPCError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, errResponseTooLarge) || errors.Is(err, errUnexpectedNullResult) {
		return false
	}
	var rpcErr *dcrjson.RPCError
	if errors.As(err, &rpcErr) {
		switch rpcErr.Code {
		case dcrjson.ErrRPCInternal.Code,
			errRPCInWarmup,
			dcrjson.ErrRPCClientInInitialDownload,
			dcrjson.ErrRPCOutOfMemory:
			return true
		default:
			return false
		}
	}
	var httpErr *httpStatusError
	if errors.As(err, &httpErr) {
		return httpErr.statusCode >= 500 || httpErr.statusCode == http.StatusTooManyRequests
	}
	// Do not retry x509 certificate verification failures.
	var certErr x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invalidCertErr x509.CertificateInvalidError
	if errors.As(err, &certErr) || errors.As(err, &hostErr) || errors.As(err, &invalidCertErr) {
		return false
	}
	return true
}

// GetBlockCount returns the best chain height from dcrd.
func (c *Client) GetBlockCount(ctx context.Context) (int64, error) {
	var count int64
	if err := c.Call(ctx, "getblockcount", nil, &count); err != nil {
		return 0, err
	}
	return count, nil
}

// GetBestBlockHash returns the hash of the best (tip) block.
func (c *Client) GetBestBlockHash(ctx context.Context) (string, error) {
	var hash string
	if err := c.Call(ctx, "getbestblockhash", nil, &hash); err != nil {
		return "", err
	}
	return hash, nil
}

// GetBlockHash returns the block hash at the given height on the main chain.
func (c *Client) GetBlockHash(ctx context.Context, height int64) (string, error) {
	var hash string
	if err := c.Call(ctx, "getblockhash", []any{height}, &hash); err != nil {
		return "", err
	}
	return hash, nil
}

// GetBlockHeaderVerbose returns verbose block header fields (including VoteBits,
// Confirmations, PreviousHash, and NextHash).
func (c *Client) GetBlockHeaderVerbose(ctx context.Context, hash string) (*dcrtypes.GetBlockHeaderVerboseResult, error) {
	var res dcrtypes.GetBlockHeaderVerboseResult
	if err := c.Call(ctx, "getblockheader", []any{hash, true}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// GetBlockVerboseTx fetches a verbose block including full decoded regular (RawTx)
// and stake (RawSTx) transactions. Callers MUST inspect RawTx only for Maya flows.
func (c *Client) GetBlockVerboseTx(ctx context.Context, hash string) (*dcrtypes.GetBlockVerboseResult, error) {
	var res dcrtypes.GetBlockVerboseResult
	if err := c.Call(ctx, "getblock", []any{hash, true, true}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// GetBlockVerbose fetches a verbose block with txid lists (without decoded tx bodies).
func (c *Client) GetBlockVerbose(ctx context.Context, hash string) (*dcrtypes.GetBlockVerboseResult, error) {
	var res dcrtypes.GetBlockVerboseResult
	if err := c.Call(ctx, "getblock", []any{hash, true, false}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// GetRawTransactionVerbose fetches a verbose decoded transaction (requires dcrd --txindex
// for confirmed non-mempool lookups).
func (c *Client) GetRawTransactionVerbose(ctx context.Context, txid string) (*dcrtypes.TxRawResult, error) {
	var res dcrtypes.TxRawResult
	if err := c.Call(ctx, "getrawtransaction", []any{txid, 1}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// GetTxOut checks whether (txid, vout, tree) is currently unspent in dcrd's
// consensus UTXO set. Returns (nil, nil) when the output is spent, disapproved,
// or does not exist.
func (c *Client) GetTxOut(ctx context.Context, txid string, vout uint32, tree int8, includeMempool bool) (*dcrtypes.GetTxOutResult, error) {
	raw, err := c.callRaw(ctx, "gettxout", []any{txid, vout, tree, includeMempool})
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var res dcrtypes.GetTxOutResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("dcrd rpc gettxout: fail to unmarshal result: %w", err)
	}
	return &res, nil
}

// GetBlockSubsidy returns the total, PoW, PoS, and Treasury block subsidies at height.
func (c *Client) GetBlockSubsidy(ctx context.Context, height int64, voters uint16) (*dcrtypes.GetBlockSubsidyResult, error) {
	var res dcrtypes.GetBlockSubsidyResult
	if err := c.Call(ctx, "getblocksubsidy", []any{height, voters}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// GetRawMempool returns the list of transaction hashes currently in dcrd's mempool.
func (c *Client) GetRawMempool(ctx context.Context) ([]string, error) {
	var res []string
	if err := c.Call(ctx, "getrawmempool", []any{false}, &res); err != nil {
		return nil, err
	}
	return res, nil
}

// SendRawTransaction broadcasts a hex-encoded serialized Decred transaction.
func (c *Client) SendRawTransaction(ctx context.Context, hexTx string, allowHighFees bool) (string, error) {
	var txid string
	if err := c.Call(ctx, "sendrawtransaction", []any{hexTx, allowHighFees}, &txid); err != nil {
		return "", err
	}
	return txid, nil
}

// GetBlockChainInfo returns sync status and chain metadata from dcrd.
func (c *Client) GetBlockChainInfo(ctx context.Context) (*dcrtypes.GetBlockChainInfoResult, error) {
	var res dcrtypes.GetBlockChainInfoResult
	if err := c.Call(ctx, "getblockchaininfo", nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// -----------------------------------------------------------------------------
// Error classification helpers
// -----------------------------------------------------------------------------

var (
	dcrTxNotFoundPhrases = []string{
		"no information available about transaction",
		"no such mempool or blockchain transaction",
		"transaction not found",
	}
	dcrTxNotFoundExcluded = []string{
		"--txindex",
		"-txindex",
		"txindex",
	}
	dcrDuplicateTxPhrases = []string{
		"already have transaction",
		"already exists",
		"txn-already-known",
		"txn-already-in-mempool",
		"already in block chain",
	}
)

// IsTxNotFoundErr returns true only when err is a definitive dcrd RPC response
// stating the transaction does not exist in either the mempool or the indexed chain.
func IsTxNotFoundErr(err error) bool {
	var rpcErr *dcrjson.RPCError
	if !errors.As(err, &rpcErr) || rpcErr == nil {
		return false
	}
	if rpcErr.Code != dcrjson.ErrRPCNoTxInfo && rpcErr.Code != dcrjson.ErrRPCInvalidAddressOrKey {
		return false
	}
	msg := strings.ToLower(rpcErr.Message)
	for _, ex := range dcrTxNotFoundExcluded {
		if strings.Contains(msg, ex) {
			return false
		}
	}
	for _, p := range dcrTxNotFoundPhrases {
		if strings.Contains(msg, p) {
			return true
		}
	}
	return false
}

// IsBlockNotFoundErr reports whether err indicates the requested block height or
// hash is not yet available on dcrd.
func IsBlockNotFoundErr(err error) bool {
	var rpcErr *dcrjson.RPCError
	if !errors.As(err, &rpcErr) || rpcErr == nil {
		return false
	}
	if rpcErr.Code == dcrjson.ErrRPCOutOfRange {
		return strings.Contains(strings.ToLower(rpcErr.Message), "out of range")
	}
	if rpcErr.Code == dcrjson.ErrRPCBlockNotFound || rpcErr.Code == dcrjson.ErrRPCInvalidParameter {
		msg := strings.ToLower(rpcErr.Message)
		return strings.Contains(msg, "block not found") || strings.Contains(msg, "out of range")
	}
	return false
}

// IsDuplicateTxErr reports whether sendrawtransaction failed because the
// transaction is already known to dcrd's mempool or blockchain.
func IsDuplicateTxErr(err error) bool {
	var rpcErr *dcrjson.RPCError
	if !errors.As(err, &rpcErr) || rpcErr == nil {
		return false
	}
	if rpcErr.Code == dcrjson.ErrRPCDuplicateTx {
		return true
	}
	msg := strings.ToLower(rpcErr.Message)
	for _, p := range dcrDuplicateTxPhrases {
		if strings.Contains(msg, p) {
			return true
		}
	}
	return false
}

// ClassifyLookupError wraps recoverable prevout/tx lookup failures with
// btypes.ErrRetryableBlockScan so the block scanner retries the block instead of
// skipping a deposit, while returning definitive RPC answers unwrapped.
func ClassifyLookupError(action string, err error) error {
	if err == nil {
		return nil
	}
	var rpcErr *dcrjson.RPCError
	if errors.As(err, &rpcErr) && rpcErr != nil {
		if rpcErr.Code != errRPCInWarmup &&
			rpcErr.Code != dcrjson.ErrRPCInternal.Code &&
			rpcErr.Code != dcrjson.ErrRPCClientInInitialDownload &&
			(rpcErr.Code != dcrjson.ErrRPCNoTxInfo || IsTxNotFoundErr(err) || strings.Contains(strings.ToLower(rpcErr.Message), "txindex")) {
			return fmt.Errorf("%s: %w", action, err)
		}
	}
	return fmt.Errorf("%w: %s: %w", btypes.ErrRetryableBlockScan, action, err)
}
