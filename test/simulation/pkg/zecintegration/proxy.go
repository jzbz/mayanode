// Package zecintegration provides fault injection for optional real-Zebra tests.
package zecintegration

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// LostResponseProxy forwards transactions to Zebra before hiding acceptance.
// It also hides the first lookup, forcing the existing client to resend its
// identical signed bytes. Faults are scoped to this test's HTTP server.
type LostResponseProxy struct {
	*httptest.Server
	mu     sync.Mutex
	sends  map[string]int
	lost   map[string]string
	hidden map[string]bool
	all    bool
}

type Snapshot struct {
	Sends         map[string]int
	Lost          map[string]string
	HiddenLookups int
}

// NewLostResponseProxy loses the first accepted response, or one per distinct
// payload when all is true. Rejected upstream sends never count as injection.
func NewLostResponseProxy(t testing.TB, endpoint string, all bool) *LostResponseProxy {
	t.Helper()
	p := &LostResponseProxy{sends: map[string]int{}, lost: map[string]string{}, hidden: map[string]bool{}, all: all}
	transport := &http.Client{Timeout: 30 * time.Second}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Error(err)
			http.Error(w, "read request", 500)
			return
		}
		var request struct {
			ID     json.RawMessage   `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		if decodeErr := json.Unmarshal(body, &request); decodeErr != nil {
			t.Error(decodeErr)
			http.Error(w, "decode request", 500)
			return
		}
		var argument string
		if len(request.Params) > 0 {
			_ = json.Unmarshal(request.Params[0], &argument)
		}
		fail := func() {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -1, "message": "verification cancelled: injected lost response"}})
		}
		p.mu.Lock()
		if request.Method == "getrawtransaction" {
			if hidden, exists := p.hidden[argument]; exists && !hidden {
				p.hidden[argument] = true
				p.mu.Unlock()
				fail()
				return
			}
		}
		p.mu.Unlock()
		upstream, err := http.NewRequestWithContext(req.Context(), http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			t.Error(err)
			http.Error(w, "create request", 500)
			return
		}
		upstream.Header = req.Header.Clone()
		res, err := transport.Do(upstream)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		response, err := io.ReadAll(res.Body)
		if err != nil {
			t.Error(err)
			http.Error(w, "read response", 500)
			return
		}
		p.mu.Lock()
		if request.Method == "sendrawtransaction" {
			p.sends[argument]++
			var result struct {
				Result string `json:"result"`
				Error  any    `json:"error"`
			}
			decodeErr := json.Unmarshal(response, &result)
			_, alreadyLost := p.lost[argument]
			if !alreadyLost && (p.all || len(p.lost) == 0) && res.StatusCode == http.StatusOK && decodeErr == nil && result.Error == nil && result.Result != "" {
				p.lost[argument] = result.Result
				p.hidden[result.Result] = false
				p.mu.Unlock()
				fail()
				return
			}
		}
		p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(response)
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *LostResponseProxy) Snapshot() Snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	result := Snapshot{Sends: map[string]int{}, Lost: map[string]string{}}
	for raw, count := range p.sends {
		result.Sends[raw] = count
	}
	for raw, txid := range p.lost {
		result.Lost[raw] = txid
	}
	for _, hidden := range p.hidden {
		if hidden {
			result.HiddenLookups++
		}
	}
	return result
}
