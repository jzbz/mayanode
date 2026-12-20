package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/btcsuite/btcd/btcjson"
	"github.com/rs/zerolog"
)

var timeoutTestCalls = []struct {
	name string
	call func(*Client) error
}{
	{"single", func(client *Client) error {
		var result int
		return client.Call(&result, "getblockcount")
	}},
	{"mempool batch", func(client *Client) error {
		_, _, err := client.BatchGetMempoolEntry([]string{"abc"})
		return err
	}},
	{"raw transaction batch", func(client *Client) error {
		_, _, err := client.BatchGetRawTransactionVerbose([]string{"abc"})
		return err
	}},
}

func TestRPCConfiguredTimeoutCancelsRequests(t *testing.T) {
	for _, call := range timeoutTestCalls {
		t.Run(call.name, func(t *testing.T) {
			cancelled := make(chan struct{}, 3)
			release := make(chan struct{})
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				attempts.Add(1)
				var body json.RawMessage
				if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				select {
				case <-request.Context().Done():
					cancelled <- struct{}{}
				case <-release:
				}
			}))
			t.Cleanup(server.Close)
			client, err := NewClient(server.URL, "user", "password", 2, zerolog.Nop(), 100*time.Millisecond)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.Shutdown)
			t.Cleanup(func() { close(release) })
			done := make(chan error, 1)
			go func() { done <- call.call(client) }()
			select {
			case err = <-done:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected deadline error, got %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("RPC did not honor configured timeout")
			}
			select {
			case <-cancelled:
			case <-time.After(3 * time.Second):
				t.Fatal("server request was not cancelled")
			}
			if attempts.Load() != 1 {
				t.Fatalf("unexpected retries: %d attempts", attempts.Load())
			}
		})
	}
}

func TestRPCOmittedAndZeroTimeoutPreserveCalls(t *testing.T) {
	for _, timeout := range []struct {
		name  string
		value []time.Duration
	}{
		{name: "omitted"}, {name: "zero", value: []time.Duration{0}},
	} {
		for _, call := range timeoutTestCalls {
			t.Run(timeout.name+"/"+call.name, func(t *testing.T) {
				entered := make(chan struct{})
				release := make(chan struct{})
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
					close(entered)
					<-release
					writeTimeoutTestResponse(t, w, request)
				}))
				t.Cleanup(server.Close)
				client, err := NewClient(server.URL, "user", "password", 0, zerolog.Nop(), timeout.value...)
				if err != nil {
					close(release)
					t.Fatal(err)
				}
				t.Cleanup(client.Shutdown)
				done := make(chan error, 1)
				go func() { done <- call.call(client) }()
				select {
				case <-entered:
				case <-time.After(3 * time.Second):
					close(release)
					t.Fatal("RPC did not reach server")
				}
				select {
				case err = <-done:
					close(release)
					t.Fatalf("call returned before response was released: %v", err)
				case <-time.After(30 * time.Millisecond):
				}
				close(release)
				select {
				case err = <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("RPC did not finish after response")
				}
			})
		}
	}
}

func writeTimeoutTestResponse(t *testing.T, w http.ResponseWriter, request *http.Request) {
	t.Helper()
	var body json.RawMessage
	if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
		t.Error(err)
		return
	}
	type envelope struct {
		ID json.RawMessage `json:"id"`
	}
	var result any
	if len(body) > 0 && body[0] == '[' {
		var messages []envelope
		if err := json.Unmarshal(body, &messages); err != nil {
			t.Error(err)
			return
		}
		responses := make([]map[string]any, 0, len(messages))
		for _, message := range messages {
			responses = append(responses, map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": map[string]any{"txid": "abc"}})
		}
		result = responses
	} else {
		var message envelope
		if err := json.Unmarshal(body, &message); err != nil {
			t.Error(err)
			return
		}
		result = map[string]any{"jsonrpc": "2.0", "id": message.ID, "result": 7}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(result); err != nil {
		t.Error(err)
	}
}

func TestRPCConfiguredTimeoutPreservesAuthAndErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		user, password, ok := request.BasicAuth()
		if !ok || user != "user" || password != "password" {
			t.Error("missing RPC authentication")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if request.URL.Path == "/error" {
			http.Error(w, `{"error":{"code":-5,"message":"transaction not found"}}`, http.StatusInternalServerError)
			return
		}
		writeTimeoutTestResponse(t, w, request)
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, "user", "password", 0, zerolog.Nop(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Shutdown)
	count, err := client.GetBlockCount()
	if err != nil || count != 7 {
		t.Fatalf("count=%d error=%v", count, err)
	}
	for _, call := range timeoutTestCalls {
		if callErr := call.call(client); callErr != nil {
			t.Fatalf("%s: %v", call.name, callErr)
		}
	}
	errorClient, err := NewClient(server.URL+"/error", "user", "password", 0, zerolog.Nop(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(errorClient.Shutdown)
	_, err = errorClient.GetBlockCount()
	var rpcError *btcjson.RPCError
	if !errors.As(err, &rpcError) || rpcError.Code != -5 || rpcError.Message != "transaction not found" {
		t.Fatalf("unexpected RPC error: %v", err)
	}
}

func TestRPCRetryGetsFreshTimeout(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if attempts.Add(1) == 1 {
			http.Error(w, "work queue depth exceeded", http.StatusServiceUnavailable)
			return
		}
		writeTimeoutTestResponse(t, w, request)
	}))
	t.Cleanup(server.Close)
	// The retry backoff is one second, longer than the per-attempt deadline.
	client, err := NewClient(server.URL, "user", "password", 1, zerolog.Nop(), 500*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Shutdown)
	count, err := client.GetBlockCount()
	if err != nil || count != 7 || attempts.Load() != 2 {
		t.Fatalf("count=%d attempts=%d error=%v", count, attempts.Load(), err)
	}
}
