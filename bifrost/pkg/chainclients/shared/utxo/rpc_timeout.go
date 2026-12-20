package utxo

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"time"
	"unsafe"
)

// DefaultRPCTimeout bounds each daemon RPC call when the chain config sets no
// block_scanner.http_request_timeout. A verbose getblock of a full block is slow,
// so it is generous.
const DefaultRPCTimeout = 2 * time.Minute

// RPCTimeout returns the per-call deadline for a UTXO daemon RPC client.
func RPCTimeout(configured time.Duration) time.Duration {
	if configured > 0 {
		return configured
	}
	return DefaultRPCTimeout
}

// SetRPCClientTimeout gives every HTTP POST request of a btcd-style rpcclient
// (github.com/btcsuite/btcd/rpcclient, gitlab.com/mayachain/dashd-go/rpcclient) an
// overall deadline, covering connect, write and reading the whole response.
//
// Those clients build their http.Client without a timeout and expose no option to
// set one, and in HTTP POST mode they send requests one at a time from a single
// goroutine. One daemon call that never answers therefore blocks every later call
// of the client, including the ones the signer makes while it holds the vault lock.
// The http.Client is reached through its unexported field; this fails, instead of
// silently doing nothing, if a dependency update renames or retypes that field.
func SetRPCClientTimeout(rpcClient any, timeout time.Duration) error {
	if timeout <= 0 {
		return fmt.Errorf("rpc timeout must be positive: %s", timeout)
	}
	v := reflect.ValueOf(rpcClient)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("unsupported rpc client type %T", rpcClient)
	}
	field := v.Elem().FieldByName("httpClient")
	if !field.IsValid() || field.Type() != reflect.TypeOf((*http.Client)(nil)) {
		return fmt.Errorf("rpc client %T has no httpClient *http.Client field", rpcClient)
	}
	// The field is unexported, so it is read through its address. It is set once by
	// rpcclient.New and never replaced, and the request goroutine only reads it.
	httpClient := *(**http.Client)(unsafe.Pointer(field.UnsafeAddr())) // #nosec G103 -- see above
	if httpClient == nil {
		return errors.New("rpc client has no http client (not in HTTP POST mode)")
	}
	httpClient.Timeout = timeout
	return nil
}
