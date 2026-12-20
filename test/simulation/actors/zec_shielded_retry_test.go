package actors

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/rs/zerolog"
	zecrpc "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

type retainedShieldedClient struct {
	LiteChainClient
	attempts [][]byte
	txid     string
}

func (c *retainedShieldedClient) BroadcastTx(payload []byte) (string, error) {
	c.attempts = append(c.attempts, bytes.Clone(payload))
	if len(c.attempts) == 1 {
		return "", errors.New("acceptance unknown")
	}
	return c.txid, nil
}

// Isolate the actor's retry dispatch: with saved proof bytes it must neither
// rebuild a witness nor sign again. The real shielded-source proofs and lost
// acceptance replies are exercised separately by the four-flow E2E runner.
func TestShieldedActorRetainsPayloadAcrossOperations(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind zec.AddressKind
	}{{"sapling", zec.Sapling}, {"orchard", zec.Orchard}} {
		t.Run(tc.name, func(t *testing.T) {
			fixture, err := os.ReadFile("../../fixtures/zcash/decrypt_" + tc.name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var transaction struct {
				Hex string `json:"tx_hex"`
			}
			if decodeErr := json.Unmarshal(fixture, &transaction); decodeErr != nil {
				t.Fatal(decodeErr)
			}
			payload, err := hex.DecodeString(transaction.Hex)
			if err != nil {
				t.Fatal(err)
			}
			canonical, err := zec.TxidFromRaw(payload)
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var request struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				if decodeErr := json.NewDecoder(req.Body).Decode(&request); decodeErr != nil {
					t.Error(decodeErr)
					return
				}
				if request.Method != "getrawtransaction" {
					t.Errorf("unexpected rebuilding RPC: %s", request.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]any{"txid": canonical, "blockhash": "mined", "confirmations": 1}})
			}))
			defer server.Close()
			rpc, err := zecrpc.NewZcashClient(server.URL, "", "", 0, zerolog.Nop())
			if err != nil {
				t.Fatal(err)
			}
			client := &retainedShieldedClient{txid: canonical}
			actor := &ZECShieldedSendActor{ZECBaseActor: ZECBaseActor{zecLiteClient: client, zecRpcClient: rpc}, zecAddressKind: tc.kind, unshieldPayload: bytes.Clone(payload)}
			// No account, witness, or signing RPC exists: rebuilding would fail.
			result := actor.sendFromShieldedToTransparent(nil)
			if result.Continue || result.Finish || result.Error != nil || actor.txID != "" || !bytes.Equal(actor.unshieldPayload, payload) {
				t.Fatal("ambiguous broadcast lost its retained payload")
			}
			result = actor.sendFromShieldedToTransparent(nil)
			if !result.Continue || result.Error != nil || actor.txID != canonical {
				t.Fatalf("retry failed: %+v", result)
			}
			result = actor.sendFromShieldedToTransparent(nil)
			if !result.Continue || result.Error != nil {
				t.Fatalf("confirmed retry failed: %+v", result)
			}
			if len(client.attempts) != 2 {
				t.Fatalf("expected two broadcasts, got %d", len(client.attempts))
			}
			for _, attempt := range client.attempts {
				if !bytes.Equal(attempt, payload) {
					t.Fatal("actor replaced proof bytes")
				}
			}
		})
	}
}
