package rpc

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// mockRPC is a JSON-RPC server answering by method with raw "result" or
// "error" JSON, and recording the request bodies.
type mockRPC struct {
	mu       sync.Mutex
	handlers map[string]func(params json.RawMessage) (result string, rpcError string)
	bodies   map[string][]string
	srv      *httptest.Server
}

func newMockRPC(t *testing.T) *mockRPC {
	m := &mockRPC{
		handlers: map[string]func(json.RawMessage) (string, string){},
		bodies:   map[string][]string{},
	}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(body, &req)
		m.mu.Lock()
		m.bodies[req.Method] = append(m.bodies[req.Method], string(body))
		h := m.handlers[req.Method]
		m.mu.Unlock()
		if h == nil {
			http.Error(w, "no handler", http.StatusInternalServerError)
			return
		}
		res, rpcErr := h(req.Params)
		if rpcErr != "" {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":` + rpcErr + `}`))
			return
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":` + res + `}`))
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockRPC) on(method, result string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.handlers[method] = func(json.RawMessage) (string, string) { return result, "" }
}

func (m *mockRPC) onErr(method, rpcError string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.handlers[method] = func(json.RawMessage) (string, string) { return "", rpcError }
}

func (m *mockRPC) client() *SolRPC { return NewSolRPC(m.srv.URL, 5*time.Second) }

func TestGetTransactionNullIsNotFound(t *testing.T) {
	m := newMockRPC(t)
	m.on("getTransaction", "null")
	_, err := m.client().GetTransaction("sig")
	require.ErrorIs(t, err, ErrTransactionNotFound)
	// observation happens at finalized commitment only
	require.Contains(t, m.bodies["getTransaction"][0], `"commitment":"finalized"`)
}

func TestGetTransactionMissingMeta(t *testing.T) {
	m := newMockRPC(t)
	m.on("getTransaction", `{"slot":5,"meta":null,"transaction":{"signatures":["a"],"message":{"accountKeys":[],"instructions":[]}}}`)
	_, err := m.client().GetTransaction("sig")
	require.ErrorIs(t, err, ErrTransactionMetaMissing)
}

func TestGetTransactionFixtureV0(t *testing.T) {
	raw, err := os.ReadFile("testdata/v0_alt_tx.json")
	require.NoError(t, err)
	m := newMockRPC(t)
	m.on("getTransaction", string(raw))
	tx, err := m.client().GetTransaction("sig")
	require.NoError(t, err)
	require.NotNil(t, tx.Meta)
	accounts := tx.Transaction.ResolvedAccounts(tx.Meta.LoadedAddresses)
	require.Greater(t, len(accounts), len(tx.Transaction.Message.AccountKeys))
}

func TestTypedRPCError(t *testing.T) {
	m := newMockRPC(t)
	m.onErr("getSignaturesForAddress", `{"code":-32020,"message":"Transaction not found"}`)
	_, err := m.client().GetSignaturesForAddressUntil("addr", GetSignaturesForAddressUntilParams{Commitment: "finalized", Until: "x"})
	var re *RPCError
	require.True(t, errors.As(err, &re))
	require.Equal(t, -32020, re.Code)
	require.Contains(t, m.bodies["getSignaturesForAddress"][0], `"commitment":"finalized"`)
}

func TestResponseSizeLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"`))
		chunk := []byte(strings.Repeat("a", 1<<20))
		for i := 0; i < (MaxResponseBytes>>20)+2; i++ {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
		_, _ = w.Write([]byte(`"}`))
	}))
	defer srv.Close()
	_, err := NewSolRPC(srv.URL, 10*time.Second).BroadcastTx("x")
	require.ErrorIs(t, err, ErrResponseTooLarge)
}

func TestMalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","result":{`))
	}))
	defer srv.Close()
	_, err := NewSolRPC(srv.URL, time.Second).GetSlot()
	require.Error(t, err)
}

func TestGetBalance(t *testing.T) {
	m := newMockRPC(t)
	m.on("getBalance", `{"context":{"slot":1},"value":18446744073709551615}`)
	b, err := m.client().GetBalance("addr", "finalized", 0)
	require.NoError(t, err)
	require.Equal(t, "18446744073709551615", b.String())
	m.on("getBalance", `null`)
	_, err = m.client().GetBalance("addr", "finalized", 0)
	require.Error(t, err)
}

func TestGetBlockAnchorAndSkipped(t *testing.T) {
	m := newMockRPC(t)
	m.on("getBlock", `{"blockhash":"9rAtxuhtKn8qagc3UtZFyhLrw5zkh6etv43TibaXuSKo","blockHeight":1234,"parentSlot":9}`)
	a, err := m.client().GetBlockAnchor(10)
	require.NoError(t, err)
	require.Equal(t, uint64(1234), a.BlockHeight)
	require.Contains(t, m.bodies["getBlock"][0], `"transactionDetails":"none"`)
	require.Contains(t, m.bodies["getBlock"][0], `"commitment":"finalized"`)

	m.on("getBlock", `{"blockhash":"9rAtxuhtKn8qagc3UtZFyhLrw5zkh6etv43TibaXuSKo","parentSlot":9}`)
	_, err = m.client().GetBlockAnchor(10)
	require.Error(t, err)

	m.onErr("getBlock", `{"code":-32007,"message":"Slot 10 was skipped"}`)
	b, err := m.client().GetBlock(10)
	require.NoError(t, err)
	require.Nil(t, b)
	_, err = m.client().GetBlockAnchor(10)
	require.Error(t, err)
}

func TestSignatureStatus(t *testing.T) {
	m := newMockRPC(t)
	m.on("getSignatureStatuses", `{"context":{"slot":1},"value":[null]}`)
	st, err := m.client().GetSignatureStatus("sig")
	require.NoError(t, err)
	require.Nil(t, st)
	require.Contains(t, m.bodies["getSignatureStatuses"][0], `"searchTransactionHistory":true`)
	m.on("getSignatureStatuses", `{"context":{"slot":1},"value":[{"slot":7,"confirmations":null,"err":null,"confirmationStatus":"finalized"}]}`)
	st, err = m.client().GetSignatureStatus("sig")
	require.NoError(t, err)
	require.Equal(t, uint64(7), st.Slot)
}

func TestFinalizedCommitmentInScanRequests(t *testing.T) {
	m := newMockRPC(t)
	m.on("getSlot", `42`)
	m.on("getBlocks", `[40,41]`)
	m.on("getBlockHeight", `30`)
	c := m.client()
	_, err := c.GetSlot()
	require.NoError(t, err)
	_, err = c.GetBlockHeights(40, 42)
	require.NoError(t, err)
	h, err := c.GetBlockHeight()
	require.NoError(t, err)
	require.Equal(t, uint64(30), h)
	for _, method := range []string{"getSlot", "getBlocks", "getBlockHeight"} {
		require.Contains(t, m.bodies[method][0], `"commitment":"finalized"`, method)
	}
}

// THORNode 7c297420a: getTransaction and getBlock (full and none) ask for
// transaction versions up to 1, so a future version is answered, not refused.
func TestMaxSupportedTransactionVersion(t *testing.T) {
	m := newMockRPC(t)
	m.on("getTransaction", `{"slot":5,"meta":{"err":null,"fee":5000},"transaction":{"signatures":["a"],"message":{"accountKeys":[],"instructions":[]}}}`)
	m.on("getBlock", `{"blockhash":"9rAtxuhtKn8qagc3UtZFyhLrw5zkh6etv43TibaXuSKo","blockHeight":1234,"parentSlot":9,"transactions":[]}`)
	c := m.client()
	_, err := c.GetTransaction("sig")
	require.NoError(t, err)
	_, err = c.GetTransactionConfirmed("sig")
	require.NoError(t, err)
	_, err = c.GetBlock(10)
	require.NoError(t, err)
	_, err = c.GetBlockAnchor(10)
	require.NoError(t, err)
	for _, method := range []string{"getTransaction", "getBlock"} {
		require.Len(t, m.bodies[method], 2, method)
		for _, body := range m.bodies[method] {
			require.Contains(t, body, `"maxSupportedTransactionVersion":1`, method)
		}
	}
}

// A transaction version above the requested maximum (-32015) is recognisable,
// and a block holding one is not sampled instead of failing the fee update.
func TestUnsupportedTransactionVersion(t *testing.T) {
	m := newMockRPC(t)
	unsupported := `{"code":-32015,"message":"Transaction version (2) is not supported by the requesting client. Please try the request again with the following configuration parameter: \"maxSupportedTransactionVersion\": 2"}`
	m.onErr("getTransaction", unsupported)
	_, err := m.client().GetTransaction("sig")
	require.Error(t, err)
	require.True(t, IsUnsupportedTransactionVersion(err))

	m.onErr("getBlock", unsupported)
	b, err := m.client().GetBlock(10)
	require.NoError(t, err)
	require.Nil(t, b)

	m.onErr("getTransaction", `{"code":-32000,"message":"boom"}`)
	_, err = m.client().GetTransaction("sig")
	require.Error(t, err)
	require.False(t, IsUnsupportedTransactionVersion(err))
	require.False(t, IsUnsupportedTransactionVersion(errors.New("plain")))
	require.False(t, IsUnsupportedTransactionVersion(nil))
}

func TestGetAccountMeta(t *testing.T) {
	m := newMockRPC(t)
	m.on("getAccountInfo", `{"context":{"slot":1},"value":{"data":["","base64"],"executable":true,"lamports":1141440,"owner":"BPFLoaderUpgradeab1e11111111111111111111111","rentEpoch":0,"space":36}}`)
	meta, err := m.client().GetAccountMeta("addr")
	require.NoError(t, err)
	require.Equal(t, AccountMeta{Exists: true, Executable: true, Owner: "BPFLoaderUpgradeab1e11111111111111111111111", Lamports: 1141440}, meta)
	body := m.bodies["getAccountInfo"][0]
	require.Contains(t, body, `"commitment":"confirmed"`)
	require.Contains(t, body, `"dataSlice":{"length":0,"offset":0}`)

	m.on("getAccountInfo", `{"context":{"slot":1},"value":null}`)
	meta, err = m.client().GetAccountMeta("addr")
	require.NoError(t, err)
	require.False(t, meta.Exists)

	m.on("getAccountInfo", `null`)
	_, err = m.client().GetAccountMeta("addr")
	require.Error(t, err)
	m.onErr("getAccountInfo", `{"code":-32000,"message":"boom"}`)
	_, err = m.client().GetAccountMeta("addr")
	require.Error(t, err)
}
