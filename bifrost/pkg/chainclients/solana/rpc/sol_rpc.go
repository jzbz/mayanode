package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// MaxResponseBytes caps every JSON-RPC response body. The largest responses are
// full blocks fetched for fee sampling (a few MB on mainnet); anything bigger
// is treated as an error instead of being buffered without bound.
const MaxResponseBytes = 64 << 20

// ErrResponseTooLarge is returned when a response body exceeds MaxResponseBytes.
var ErrResponseTooLarge = errors.New("solana rpc response exceeds size limit")

// SolRPC is a struct that interacts with the Solana blockchain
type SolRPC struct {
	host    string
	timeout time.Duration
	client  *http.Client
	logger  zerolog.Logger
}

func NewSolRPC(host string, timeout time.Duration) *SolRPC {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &SolRPC{
		host:    host,
		timeout: timeout,
		client:  &http.Client{Timeout: timeout},
		logger:  log.Logger.With().Str("module", "sol_rpc").Logger(),
	}
}

////////////////////////////////////////////////////////////////////////////////////////
// Private Methods
////////////////////////////////////////////////////////////////////////////////////////

// post makes a JSON-RPC POST request and decodes the response into response.
func (s *SolRPC) post(method string, params, response interface{}) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()

	payload := map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal request payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.host, bytes.NewBuffer(payloadBytes))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to perform request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("received non-200 response status: %d", resp.StatusCode)
	}

	// Read at most MaxResponseBytes+1 so an oversized body is detected instead
	// of silently truncated into a decode error.
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}
	if len(body) > MaxResponseBytes {
		return ErrResponseTooLarge
	}
	if err := json.Unmarshal(body, response); err != nil {
		return fmt.Errorf("failed to decode response: %w", err)
	}
	return nil
}

// rpcErr converts a JSON-RPC error object into a Go error that callers can
// errors.As back to *RPCError.
func rpcErr(e *RPCError) error {
	if e == nil || e.Code == 0 {
		return nil
	}
	return e
}

////////////////////////////////////////////////////////////////////////////////////////
// RPC Methods
////////////////////////////////////////////////////////////////////////////////////////

// GetBalance returns the balance of an account in lamports.
func (s *SolRPC) GetBalance(address, commitment string, minSlot uint64) (*big.Int, error) {
	additionalParams := map[string]interface{}{"commitment": commitment}
	if minSlot > 0 {
		additionalParams["minContextSlot"] = minSlot
	}
	params := []interface{}{address, additionalParams}

	var result struct {
		Result *struct {
			Value json.Number `json:"value"`
		} `json:"result"`
		Error *RPCError `json:"error"`
	}
	if err := s.post("getBalance", params, &result); err != nil {
		return nil, fmt.Errorf("failed to call getBalance: %w", err)
	}
	if err := rpcErr(result.Error); err != nil {
		return nil, fmt.Errorf("getBalance: %w", err)
	}
	if result.Result == nil {
		return nil, errors.New("getBalance: nil result")
	}

	balance, ok := new(big.Int).SetString(string(result.Result.Value), 10)
	if !ok || balance.Sign() < 0 {
		return nil, fmt.Errorf("failed to convert balance to big.Int: %q", result.Result.Value)
	}
	return balance, nil
}

// BroadcastTx sends a base64 encoded signed transaction and returns its signature.
func (s *SolRPC) BroadcastTx(rawTx string) (string, error) {
	params := []interface{}{rawTx, map[string]interface{}{"encoding": "base64"}}

	var response struct {
		Result string    `json:"result"`
		Error  *RPCError `json:"error,omitempty"`
	}
	if err := s.post("sendTransaction", params, &response); err != nil {
		return "", fmt.Errorf("failed to sendTransaction: %w", err)
	}
	// Return the typed *RPCError (wrapped) so callers can errors.As it and branch
	// on the Solana code/message.
	if response.Error != nil {
		return "", fmt.Errorf("sendTransaction error: %w", response.Error)
	}
	if response.Result == "" {
		return "", errors.New("sendTransaction: empty signature")
	}
	return response.Result, nil
}
