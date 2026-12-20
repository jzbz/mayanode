package rpc

import (
	"encoding/json"
	"errors"
	"fmt"
)

// ErrTransactionNotFound is returned when getTransaction answers null: the
// transaction is unknown to this RPC at the requested commitment. The scanner
// treats it as a retryable error (never as an empty transaction); the signer
// cache treats it as "not found" only together with other evidence.
var ErrTransactionNotFound = errors.New("transaction not found")

// ErrTransactionMetaMissing is returned when getTransaction answers a
// transaction without status metadata, so its success and fee are unknown.
var ErrTransactionMetaMissing = errors.New("transaction meta missing")

// maxSupportedTransactionVersion is the highest transaction version requested
// from getTransaction and getBlock. Only legacy and v0 transactions exist
// today; 1 lets a future version be returned instead of failing the request
// (THORNode 7c297420a).
const maxSupportedTransactionVersion = 1

// errUnsupportedTransactionVersionCode is the JSON-RPC code Agave returns when
// a transaction's version is above maxSupportedTransactionVersion
// (JSON_RPC_SERVER_ERROR_UNSUPPORTED_TRANSACTION_VERSION).
const errUnsupportedTransactionVersionCode = -32015

// IsUnsupportedTransactionVersion reports whether err is the RPC's answer for a
// transaction whose version is above maxSupportedTransactionVersion. Such a
// transaction cannot be parsed, so it can never be credited; retrying it would
// only stop the caller forever.
func IsUnsupportedTransactionVersion(err error) bool {
	var re *RPCError
	return errors.As(err, &re) && re.Code == errUnsupportedTransactionVersionCode
}

// errFilterTransactionNotFoundCode is the JSON-RPC code Agave 4.0 and later
// return (FilterTransactionNotFound) when the before or until signature of a
// getSignaturesForAddress request is not in the node's history.
const errFilterTransactionNotFoundCode = -32020

// IsFilterTransactionNotFound reports whether err is the RPC's answer for a
// getSignaturesForAddress before or until signature it does not hold, e.g.
// because its history was pruned past it.
func IsFilterTransactionNotFound(err error) bool {
	var re *RPCError
	return errors.As(err, &re) && re.Code == errFilterTransactionNotFoundCode
}

// Response struct for getSignaturesForAddress
type GetSignaturesForAddressResponse struct {
	Jsonrpc string                       `json:"jsonrpc"`
	Id      int                          `json:"id"`
	Result  []SignaturesForAddressResult `json:"result"`
	Error   *RPCError                    `json:"error"`
}

// getSignaturesForAddress response data
type SignaturesForAddressResult struct {
	Signature string `json:"signature"`
	Slot      uint64 `json:"slot"`
	Err       any    `json:"err"`
}

type GetSignaturesForAddressUntilParams struct {
	Commitment     string `json:"commitment,omitempty"` // e.g., "finalized"
	MinContextSlot uint64 `json:"minContextSlot,omitempty"`
	Before         string `json:"before,omitempty"`
	Until          string `json:"until,omitempty"`
	Limit          int    `json:"limit,omitempty"`
}

// GetSignaturesForAddressUntil makes a getSignaturesForAddress call. Signatures
// are returned newest first. A JSON-RPC error is returned as a wrapped *RPCError.
func (s *SolRPC) GetSignaturesForAddressUntil(address string, params GetSignaturesForAddressUntilParams) ([]SignaturesForAddressResult, error) {
	p := []interface{}{address, params}

	var response GetSignaturesForAddressResponse
	if err := s.post("getSignaturesForAddress", p, &response); err != nil {
		return nil, fmt.Errorf("failed to call getSignaturesForAddress: %w", err)
	}
	if err := rpcErr(response.Error); err != nil {
		return nil, fmt.Errorf("getSignaturesForAddress: %w", err)
	}
	return response.Result, nil
}

// GetTransactionResponse is the getTransaction response. Result is a raw
// message so a JSON null is detected instead of decoding to a zero value.
type GetTransactionResponse struct {
	Jsonrpc string          `json:"jsonrpc"`
	Id      int             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *RPCError       `json:"error"`
}

// TransactionResult is the getTransaction response data.
type TransactionResult struct {
	Slot        uint64     `json:"slot"`
	Meta        *RPCMeta   `json:"meta"`
	Transaction RPCTxnData `json:"transaction"`
}

type GetSignatureStatusesResponse struct {
	Jsonrpc string `json:"jsonrpc"`
	Id      int    `json:"id"`
	Result  *struct {
		Value []*SignatureStatusResult `json:"value"`
	} `json:"result"`
	Error *RPCError `json:"error"`
}

type SignatureStatusResult struct {
	Slot               uint64  `json:"slot"`
	Confirmations      *uint64 `json:"confirmations"`
	Err                any     `json:"err"`
	ConfirmationStatus string  `json:"confirmationStatus"`
}

// GetTransactionWithCommitment makes a getTransaction call with the requested
// commitment. A null result returns ErrTransactionNotFound and a result without
// meta returns ErrTransactionMetaMissing; neither is ever a zero-value result.
func (s *SolRPC) GetTransactionWithCommitment(signature, commitment string) (*TransactionResult, error) {
	params := []interface{}{
		signature,
		map[string]interface{}{
			"commitment":                     commitment,
			"encoding":                       "json",
			"maxSupportedTransactionVersion": maxSupportedTransactionVersion,
		},
	}

	var response GetTransactionResponse
	if err := s.post("getTransaction", params, &response); err != nil {
		return nil, fmt.Errorf("failed to call getTransaction: %w", err)
	}
	if err := rpcErr(response.Error); err != nil {
		return nil, fmt.Errorf("getTransaction: %w", err)
	}
	if len(response.Result) == 0 || string(response.Result) == "null" {
		return nil, ErrTransactionNotFound
	}
	var result TransactionResult
	if err := json.Unmarshal(response.Result, &result); err != nil {
		return nil, fmt.Errorf("failed to decode getTransaction result: %w", err)
	}
	if result.Meta == nil {
		return nil, ErrTransactionMetaMissing
	}
	return &result, nil
}

// GetTransaction makes a getTransaction call at "finalized" commitment, the
// only commitment observations are made at.
func (s *SolRPC) GetTransaction(signature string) (*TransactionResult, error) {
	return s.GetTransactionWithCommitment(signature, "finalized")
}

// GetTransactionConfirmed makes a getTransaction call at "confirmed"
// commitment. It is only used to check a just-broadcast transaction, never to
// observe.
func (s *SolRPC) GetTransactionConfirmed(signature string) (*TransactionResult, error) {
	return s.GetTransactionWithCommitment(signature, "confirmed")
}

// GetSignatureStatus returns the status of a signature, searching the full
// transaction history of the RPC. It returns (nil, nil) when the RPC does not
// know the signature.
func (s *SolRPC) GetSignatureStatus(signature string) (*SignatureStatusResult, error) {
	params := []interface{}{
		[]string{signature},
		map[string]interface{}{"searchTransactionHistory": true},
	}

	var response GetSignatureStatusesResponse
	if err := s.post("getSignatureStatuses", params, &response); err != nil {
		return nil, fmt.Errorf("failed to call getSignatureStatuses: %w", err)
	}
	if err := rpcErr(response.Error); err != nil {
		return nil, fmt.Errorf("getSignatureStatuses: %w", err)
	}
	if response.Result == nil {
		return nil, errors.New("getSignatureStatuses: nil result")
	}
	if len(response.Result.Value) == 0 || response.Result.Value[0] == nil {
		return nil, nil
	}
	return response.Result.Value[0], nil
}
