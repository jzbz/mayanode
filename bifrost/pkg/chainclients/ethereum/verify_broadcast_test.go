package ethereum

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethereum/go-ethereum/ethclient"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
)

// verifyBroadcastTx is a well-formed eth_getTransactionByHash result (pending, no block).
const verifyBroadcastTx = `{
    "jsonrpc": "2.0", "id": 1,
    "result": {
        "nonce": "0x2", "gasPrice": "0x1", "gas": "0x13990",
        "to": "0xe65e9d372f8cacc7b6dfcd4af6507851ed31bb44",
        "value": "0x22b1c8c1227a00000", "input": "0x",
        "v": "0xa96",
        "r": "0x4fed375d064158c79dd0ee1e35cbfbe6e19ed7c0005763ca1edc10121124d1fd",
        "s": "0x56d194669c9188176ed87e96b4bd2e2b3869cdb959c1153a557e3d8d8d48c12c",
        "hash": "0x81604fe8c8df8b5e32daafa00acd06ec97281ed3056ab368cf57e2dcacd7e2d1"
    }
}`

// TestEthereumVerifyBroadcast covers the signer cache VerifyOnChainFunc: a mined or pending tx is
// found, a null result is absent, and any other RPC failure is ambiguous.
func TestEthereumVerifyBroadcast(t *testing.T) {
	txID := "0x81604fe8c8df8b5e32daafa00acd06ec97281ed3056ab368cf57e2dcacd7e2d1"
	var mode string
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		var r struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &r)
		if r.Method != "eth_getTransactionByHash" {
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
		switch mode {
		case "present":
			_, _ = rw.Write([]byte(verifyBroadcastTx))
		case "absent":
			_, _ = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":null}`))
		case "rpc-error":
			_, _ = rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"header not found"}}`))
		default:
			rw.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	ethClient, err := ethclient.Dial(server.URL)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	c := &Client{client: ethClient}

	for _, tc := range []struct {
		mode string
		want signercache.LookupResult
	}{
		{"present", signercache.LookupFound},
		{"absent", signercache.LookupNotFound},
		{"rpc-error", signercache.LookupAmbiguous},
		{"http-error", signercache.LookupAmbiguous},
	} {
		mode = tc.mode
		if got := c.verifyBroadcast(txID); got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.mode, got, tc.want)
		}
	}
}
