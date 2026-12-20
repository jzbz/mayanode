package bitcoin

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/btcsuite/btcd/rpcclient"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
)

const verifyBroadcastTxID = "31f8699ce9028e9cd37f8a6d58a79e614a96e3fdd0f6aaebbba5fea4a25ca9e3"

// TestBitcoinVerifyBroadcast covers the signer cache VerifyOnChainFunc against canned
// getrawtransaction / getmempoolentry replies.
func TestBitcoinVerifyBroadcast(t *testing.T) {
	var rawTx, mempoolEntry string
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		var r struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(body, &r)
		var reply string
		switch r.Method {
		case "getrawtransaction":
			reply = rawTx
		case "getmempoolentry":
			reply = mempoolEntry
		}
		if reply == "" {
			rw.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = rw.Write([]byte(strings.Replace(reply, "{", `{"id":`+string(r.ID)+",", 1)))
	}))
	defer server.Close()

	rpc, err := rpcclient.New(&rpcclient.ConnConfig{
		Host:         strings.TrimPrefix(server.URL, "http://"),
		User:         "user",
		Pass:         "pass",
		DisableTLS:   true,
		HTTPPostMode: true,
	}, nil)
	if err != nil {
		t.Fatalf("rpc client: %v", err)
	}
	c := &Client{client: rpc}

	notFound := `{"result":null,"error":{"code":-5,"message":"No such mempool or blockchain transaction. Use gettransaction for wallet transactions."}}`
	noTxIndex := `{"result":null,"error":{"code":-5,"message":"No such mempool transaction. Use -txindex or provide a block hash to enable blockchain transaction queries."}}`
	notInMempool := `{"result":null,"error":{"code":-5,"message":"Transaction not in mempool"}}`
	inMempool := `{"result":{"vsize":141,"fee":0.0001,"time":1,"height":1},"error":null}`
	verbose := func(fields string) string {
		return `{"result":{"txid":"` + verifyBroadcastTxID + `","hash":"` + verifyBroadcastTxID + `","version":2,"vin":[],"vout":[]` + fields + `},"error":null}`
	}

	for _, tc := range []struct {
		name         string
		rawTx        string
		mempoolEntry string
		want         signercache.LookupResult
	}{
		{"confirmed", verbose(`,"blockhash":"00aa","confirmations":3`), notInMempool, signercache.LookupFound},
		{"pending in mempool", verbose(""), notInMempool, signercache.LookupFound},
		{"orphaned block", verbose(`,"blockhash":"00aa","confirmations":0`), notInMempool, signercache.LookupNotFound},
		{"not found", notFound, notInMempool, signercache.LookupNotFound},
		{"no txindex", noTxIndex, notInMempool, signercache.LookupAmbiguous},
		{"rpc down", "", "", signercache.LookupAmbiguous},
	} {
		rawTx, mempoolEntry = tc.rawTx, tc.mempoolEntry
		if got := c.verifyBroadcast(verifyBroadcastTxID); got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}

	// a not-found tx is also looked up in the mempool, as confirmTx does
	for _, tc := range []struct {
		name         string
		mempoolEntry string
		want         signercache.LookupResult
	}{
		{"not found but in mempool", inMempool, signercache.LookupFound},
		{"mempool check failed", "", signercache.LookupAmbiguous},
	} {
		rawTx, mempoolEntry = notFound, tc.mempoolEntry
		if got := c.verifyBroadcast(verifyBroadcastTxID); got != tc.want {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
