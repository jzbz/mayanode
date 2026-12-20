package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func stubRPC(t *testing.T, reply func(rpcReq) interface{}) *ZcashRPC {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request rpcReq
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode RPC: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]interface{}{
			"jsonrpc": "2.0", "id": "goffi", "result": reply(request), "error": nil,
		}); err != nil {
			t.Errorf("encode RPC: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	return NewZcashRPC(server.URL, "", "")
}

func TestRunE2ERejectsInvalidSelection(t *testing.T) {
	err := runE2E([]string{"-flow", "invalid"})
	if err == nil || !strings.Contains(err.Error(), "unknown flow") {
		t.Fatalf("expected unknown flow failure, got %v", err)
	}
}

func TestConfirmedHeight(t *testing.T) {
	for _, tc := range []struct {
		name          string
		height        interface{}
		confirmations interface{}
		wantErr       bool
	}{
		{"confirmed", json.Number("112"), json.Number("3"), false},
		{"mempool", nil, json.Number("0"), true},
		{"unconfirmed", json.Number("112"), json.Number("0"), true},
		{"negative", json.Number("-1"), json.Number("3"), true},
		{"fractional", json.Number("112.5"), json.Number("3"), true},
		{"overflow", json.Number("4294967296"), json.Number("3"), true},
		{"missing confirmations", json.Number("112"), nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			height, err := confirmedHeight(map[string]interface{}{
				"height": tc.height, "confirmations": tc.confirmations,
			})
			if (err != nil) != tc.wantErr {
				t.Fatalf("confirmedHeight = %d, %v", height, err)
			}
			if !tc.wantErr && height != 112 {
				t.Fatalf("height = %d, want 112", height)
			}
		})
	}
}

func TestFindMatureUTXO(t *testing.T) {
	for _, tc := range []struct {
		name    string
		height  uint32
		value   uint64
		wantErr bool
	}{
		{"mature", 10, defaultFeeZats + 1, false},
		{"immature", 11, defaultFeeZats + 1, true},
		{"unconfirmed", 0, defaultFeeZats + 1, true},
		{"future", 111, defaultFeeZats + 1, true},
		{"insufficient", 10, defaultFeeZats, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rpc := stubRPC(t, func(request rpcReq) interface{} {
				return []map[string]interface{}{{
					"txid": "funding", "outputIndex": 0, "script": "00",
					"satoshis": tc.value, "height": tc.height,
				}}
			})
			_, err := findMatureUTXO(rpc, "miner", 110)
			if (err != nil) != tc.wantErr {
				t.Fatalf("findMatureUTXO error = %v", err)
			}
		})
	}
	t.Run("empty", func(t *testing.T) {
		rpc := stubRPC(t, func(request rpcReq) interface{} { return []interface{}{} })
		if _, err := findMatureUTXO(rpc, "miner", 110); err == nil {
			t.Fatal("missing funds must fail")
		}
	})
}

func TestConfirmedPaymentRequiresExactUnshieldOutput(t *testing.T) {
	for _, tc := range []struct {
		name       string
		outputTxid string
		value      uint64
		wantErr    bool
	}{
		{"paid", "unshield", 100, false},
		{"unrelated coinbase", "coinbase", 100, true},
		{"zero value", "unshield", 0, true},
		{"underpayment", "unshield", 99, true},
		{"overpayment", "unshield", 101, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rpc := stubRPC(t, func(request rpcReq) interface{} {
				if request.Method == "getrawtransaction" {
					return map[string]interface{}{"height": 151, "confirmations": 3}
				}
				return []map[string]interface{}{{
					"txid": tc.outputTxid, "outputIndex": 0, "script": "00",
					"satoshis": tc.value, "height": 151,
				}}
			})
			_, err := confirmedPayment(rpc, "unshield", "account", 100)
			if (err != nil) != tc.wantErr {
				t.Fatalf("confirmedPayment error = %v", err)
			}
		})
	}
}

func TestRPCRejectsNullResult(t *testing.T) {
	rpc := stubRPC(t, func(request rpcReq) interface{} { return nil })
	if _, err := rpc.call("getblockcount"); err == nil {
		t.Fatal("null RPC result must fail")
	}
}
