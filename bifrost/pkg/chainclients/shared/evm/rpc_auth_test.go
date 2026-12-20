package evm

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
)

// authRecorder is a JSON-RPC server that answers eth_chainId and records the
// Authorization header (and whether one was present) of every request.
type authRecorder struct {
	mu      sync.Mutex
	headers []string
	present []bool
}

func (r *authRecorder) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		_, ok := req.Header["Authorization"]
		r.headers = append(r.headers, req.Header.Get("Authorization"))
		r.present = append(r.present, ok)
		r.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x1"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// serveWebsocket serves eth_chainId over WebSocket and records the Authorization
// header of every handshake.
func (r *authRecorder) serveWebsocket(t *testing.T) *httptest.Server {
	t.Helper()
	server := rpc.NewServer()
	if err := server.RegisterName("eth", chainIDService{}); err != nil {
		t.Fatalf("register: %v", err)
	}
	t.Cleanup(server.Stop)
	ws := server.WebsocketHandler([]string{"*"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		_, ok := req.Header["Authorization"]
		r.headers = append(r.headers, req.Header.Get("Authorization"))
		r.present = append(r.present, ok)
		r.mu.Unlock()
		ws.ServeHTTP(w, req)
	}))
	t.Cleanup(srv.Close)
	return srv
}

type chainIDService struct{}

func (chainIDService) ChainId() *hexutil.Big { return (*hexutil.Big)(big.NewInt(1)) }

func (r *authRecorder) snapshot() ([]string, []bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.headers...), append([]bool(nil), r.present...)
}

func TestDialEthClientAuthorizationHeader(t *testing.T) {
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("alice:s3cret"))
	tests := []struct {
		name     string
		auth     RPCAuth
		mode     string
		expected string // empty: no Authorization header at all
	}{
		{name: "zero value sends no header", auth: RPCAuth{}, mode: RPCAuthNone},
		{name: "username without password sends no header", auth: RPCAuth{UserName: "alice"}, mode: RPCAuthNone},
		{name: "password without username sends no header", auth: RPCAuth{Password: "s3cret"}, mode: RPCAuthNone},
		{name: "bearer token", auth: RPCAuth{Bearer: "tok-123"}, mode: RPCAuthBearer, expected: "Bearer tok-123"},
		{name: "basic auth", auth: RPCAuth{UserName: "alice", Password: "s3cret"}, mode: RPCAuthBasic, expected: basic},
		{
			name:     "bearer wins over basic auth",
			auth:     RPCAuth{Bearer: "tok-123", UserName: "alice", Password: "s3cret"},
			mode:     RPCAuthBearer,
			expected: "Bearer tok-123",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.auth.Mode(); got != tc.mode {
				t.Fatalf("mode: got %q, want %q", got, tc.mode)
			}

			rec := &authRecorder{}
			srv := rec.serve(t)
			client, err := DialEthClient(srv.URL, tc.auth)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer client.Close()

			// the header must be sent on every request, not only the first
			for i := 0; i < 2; i++ {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				id, err := client.ChainID(ctx)
				cancel()
				if err != nil {
					t.Fatalf("chain id: %v", err)
				}
				if id.Uint64() != 1 {
					t.Fatalf("chain id: got %d, want 1", id.Uint64())
				}
			}

			headers, present := rec.snapshot()
			if len(headers) != 2 {
				t.Fatalf("requests: got %d, want 2", len(headers))
			}
			for i := range headers {
				if tc.expected == "" {
					if present[i] {
						t.Fatalf("request %d: unexpected Authorization header %q", i, headers[i])
					}
					continue
				}
				if headers[i] != tc.expected {
					t.Fatalf("request %d: Authorization got %q, want %q", i, headers[i], tc.expected)
				}
			}
		})
	}
}

func TestNewEthRPCUsesAuthenticatedClient(t *testing.T) {
	rec := &authRecorder{}
	srv := rec.serve(t)
	client, err := DialEthClient(srv.URL, RPCAuth{Bearer: "tok-123"})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer client.Close()
	rpcClient, err := NewEthRPC(client, 5*time.Second, "ETH")
	if err != nil {
		t.Fatalf("new eth rpc: %v", err)
	}
	if _, err = rpcClient.GetBlockHeight(); err != nil {
		t.Fatalf("block height: %v", err)
	}
	headers, _ := rec.snapshot()
	if len(headers) != 1 || headers[0] != "Bearer tok-123" {
		t.Fatalf("Authorization: got %q, want one \"Bearer tok-123\"", headers)
	}

	if _, err = NewEthRPC(nil, time.Second, "ETH"); err == nil {
		t.Fatal("expected an error for a nil client")
	}
}

func TestRPCAuthNeverFormatsCredentials(t *testing.T) {
	auth := RPCAuth{Bearer: "tok-123", UserName: "alice", Password: "s3cret"}
	for _, verb := range []string{"%s", "%v", "%+v", "%#v"} {
		out := fmt.Sprintf(verb, auth)
		for _, secret := range []string{"tok-123", "alice", "s3cret"} {
			if strings.Contains(out, secret) {
				t.Fatalf("%s formatted %q, which leaks %q", verb, out, secret)
			}
		}
	}
}

func TestDialEthClientErrorsRedactHost(t *testing.T) {
	// unknown scheme: the dial error must not echo the embedded password
	_, err := DialEthClient("foo://alice:s3cret@example.com:8545", RPCAuth{Bearer: "tok-123"})
	if err == nil {
		t.Fatal("expected an error for an unknown scheme")
	}
	for _, secret := range []string{"s3cret", "tok-123"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error %q leaks %q", err, secret)
		}
	}

	// unparsable url: url.Parse would quote the raw input
	_, err = DialEthClient("http://alice:s3cret@exa mple.com:8545\x7f", RPCAuth{})
	if err == nil {
		t.Fatal("expected an error for an invalid url")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("error %q leaks the password", err)
	}

	if got := RedactRPCHost("https://alice:s3cret@rpc.example.com/v1"); strings.Contains(got, "s3cret") {
		t.Fatalf("RedactRPCHost leaked the password: %q", got)
	}
	if got := RedactRPCHost("http://ethereum:8545"); got != "http://ethereum:8545" {
		t.Fatalf("RedactRPCHost changed a credential-free host: %q", got)
	}

	// no scheme: url.Parse reads "alice" as the scheme and the rest as opaque data
	for _, host := range []string{"alice:s3cret@rpc.example.com:8545", "alice:s3cret@rpc.example.com"} {
		_, err = DialEthClient(host, RPCAuth{})
		if err == nil {
			t.Fatalf("%q: expected an error for a host without scheme", host)
		}
		for _, secret := range []string{"s3cret", "alice"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("%q: error %q leaks %q", host, err, secret)
			}
		}
	}
}

// chainIDHeader dials host with auth, makes one eth_chainId call and returns the
// Authorization header the server saw ("" when none was sent).
func chainIDHeader(t *testing.T, rec *authRecorder, host string, auth RPCAuth) string {
	t.Helper()
	client, err := DialEthClient(host, auth)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer client.Close()
	callChainID(t, client)
	headers, present := rec.snapshot()
	if len(headers) == 0 {
		t.Fatal("the server saw no request")
	}
	last := len(headers) - 1
	if !present[last] {
		return ""
	}
	return headers[last]
}

func callChainID(t *testing.T, client *ethclient.Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id, err := client.ChainID(ctx)
	if err != nil {
		t.Fatalf("chain id: %v", err)
	}
	if id.Uint64() != 1 {
		t.Fatalf("chain id: got %d, want 1", id.Uint64())
	}
}

func basicHeader(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}

func TestRPCAuthBearerNormalized(t *testing.T) {
	for _, bearer := range []string{
		"tok-123\n", // secret file with a trailing newline
		"  tok-123\r\n",
		"Bearer tok-123", // pasted with the scheme
		"bearer\ttok-123\n",
	} {
		rec := &authRecorder{}
		srv := rec.serve(t)
		if got := chainIDHeader(t, rec, srv.URL, RPCAuth{Bearer: bearer}); got != "Bearer tok-123" {
			t.Fatalf("bearer %q: Authorization got %q, want %q", bearer, got, "Bearer tok-123")
		}
	}
}

func TestRPCAuthBearerInvalid(t *testing.T) {
	for _, bearer := range []string{
		"zq9 123",
		"Bearer",
		"Bearer \n",
		"Bearer zq9 123",
		"Basic zq9dG9rOjEyMw==",
		"zq9\x01123",
		"zq9ö-123",
	} {
		auth := RPCAuth{Bearer: bearer}
		if auth.Mode() != RPCAuthBearer {
			t.Fatalf("bearer %q: mode got %q, want %q", bearer, auth.Mode(), RPCAuthBearer)
		}
		if auth.Validate() == nil {
			t.Fatalf("bearer %q: Validate accepted it", bearer)
		}
		_, err := DialEthClient("http://127.0.0.1:1", auth)
		if err == nil {
			t.Fatalf("bearer %q: dial accepted it", bearer)
		}
		if strings.Contains(err.Error(), "zq9") {
			t.Fatalf("bearer %q: error %q leaks the token", bearer, err)
		}
	}
	if err := (RPCAuth{Bearer: " \n"}).Validate(); err != nil {
		t.Fatalf("a blank bearer means no bearer: %v", err)
	}
}

func TestRPCAuthIgnoredBasicAuth(t *testing.T) {
	tests := []struct {
		auth    RPCAuth
		ignored bool
	}{
		{auth: RPCAuth{}},
		{auth: RPCAuth{UserName: "alice"}, ignored: true},
		{auth: RPCAuth{Password: "s3cret"}, ignored: true},
		{auth: RPCAuth{UserName: "alice", Password: "s3cret"}},
		{auth: RPCAuth{Bearer: "tok-123", UserName: "alice"}},
	}
	for _, tc := range tests {
		if got := tc.auth.IgnoredBasicAuth(); got != tc.ignored {
			t.Fatalf("%+v: IgnoredBasicAuth got %t, want %t", tc.auth, got, tc.ignored)
		}
	}
}

func TestDialEthClientBasicAuthSpecialCharacters(t *testing.T) {
	user, phrase := "äl!ce.ü", "p@ss:w/rd%20 €\"#"
	rec := &authRecorder{}
	srv := rec.serve(t)
	got := chainIDHeader(t, rec, srv.URL, RPCAuth{UserName: user, Password: phrase})
	if got != basicHeader(user, phrase) {
		t.Fatalf("Authorization got %q, want %q", got, basicHeader(user, phrase))
	}
	req := &http.Request{Header: http.Header{"Authorization": {got}}}
	gotUser, gotPhrase, ok := req.BasicAuth()
	if !ok || gotUser != user || gotPhrase != phrase {
		t.Fatalf("server decoded %q / %q (ok=%t), want %q / %q", gotUser, gotPhrase, ok, user, phrase)
	}
}

func TestDialEthClientConfiguredAuthReplacesURLUserInfo(t *testing.T) {
	tests := []struct {
		name     string
		auth     RPCAuth
		expected string
	}{
		{name: "no configured auth keeps the URL user info", auth: RPCAuth{}, expected: basicHeader("urluser", "urlpass")},
		{name: "bearer", auth: RPCAuth{Bearer: "tok-123"}, expected: "Bearer tok-123"},
		{name: "basic auth", auth: RPCAuth{UserName: "alice", Password: "s3cret"}, expected: basicHeader("alice", "s3cret")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := &authRecorder{}
			srv := rec.serve(t)
			host := strings.Replace(srv.URL, "http://", "http://urluser:urlpass@", 1)
			if got := chainIDHeader(t, rec, host, tc.auth); got != tc.expected {
				t.Fatalf("Authorization got %q, want %q", got, tc.expected)
			}
		})
	}
}

func TestDialEthClientWebsocketHandshake(t *testing.T) {
	tests := []struct {
		name     string
		userInfo string
		auth     RPCAuth
		expected string
	}{
		{name: "no auth", auth: RPCAuth{}},
		{name: "bearer", auth: RPCAuth{Bearer: "tok-123"}, expected: "Bearer tok-123"},
		{name: "basic auth", auth: RPCAuth{UserName: "alice", Password: "s3cret"}, expected: basicHeader("alice", "s3cret")},
		{name: "bearer replaces URL user info", userInfo: "urluser:urlpass@", auth: RPCAuth{Bearer: "tok-123"}, expected: "Bearer tok-123"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := &authRecorder{}
			srv := rec.serveWebsocket(t)
			host := strings.Replace(srv.URL, "http://", "ws://"+tc.userInfo, 1)
			if got := chainIDHeader(t, rec, host, tc.auth); got != tc.expected {
				t.Fatalf("handshake Authorization got %q, want %q", got, tc.expected)
			}
			// the header goes on the handshake only, not once per call
			if headers, _ := rec.snapshot(); len(headers) != 1 {
				t.Fatalf("handshakes: got %d, want 1", len(headers))
			}
		})
	}
}

func TestRedactRPCHostMasksEveryCredentialPart(t *testing.T) {
	tests := []struct {
		host     string
		expected string
	}{
		{host: "http://ethereum:8545", expected: "http://ethereum:8545"},
		{host: "https://rpc.example.com/", expected: "https://rpc.example.com/"},
		{host: "https://alice:s3cret@rpc.example.com/v1", expected: "https://xxxxx@rpc.example.com/xxxxx"},
		{host: "https://s3cret@rpc.example.com", expected: "https://xxxxx@rpc.example.com"},
		{host: "https://eth-mainnet.example.com/v2/s3cret", expected: "https://eth-mainnet.example.com/xxxxx"},
		{host: "wss://rpc.example.com:8546/ws/s3cret", expected: "wss://rpc.example.com:8546/xxxxx"},
		{host: "https://rpc.example.com/?apikey=s3cret#s3cret", expected: "https://rpc.example.com/?xxxxx#xxxxx"},
		{host: "https://rpc.example.com/s3cret%2Fx", expected: "https://rpc.example.com/xxxxx"},
		{host: "alice:s3cret@rpc.example.com:8545", expected: "<invalid url>"},
		{host: "alice:s3cret@rpc.example.com", expected: "<invalid url>"},
	}
	for _, tc := range tests {
		got := RedactRPCHost(tc.host)
		if got != tc.expected {
			t.Fatalf("RedactRPCHost(%q): got %q, want %q", tc.host, got, tc.expected)
		}
		if strings.Contains(got, "s3cret") || strings.Contains(got, "alice") {
			t.Fatalf("RedactRPCHost(%q) leaked a credential: %q", tc.host, got)
		}
	}
}

// redirectToPlain starts a TLS server that 307-redirects every request to the plain
// HTTP server of rec on the same host, and makes http.DefaultTransport trust it.
func redirectToPlain(t *testing.T, rec *authRecorder) string {
	t.Helper()
	plain := rec.serve(t)
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, plain.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(tlsSrv.Close)
	defaultTransport := http.DefaultTransport
	http.DefaultTransport = tlsSrv.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = defaultTransport })
	return tlsSrv.URL
}

func TestDialEthClientRefusesRedirectWithAuth(t *testing.T) {
	for _, auth := range []RPCAuth{
		{Bearer: "tok-123"},
		{UserName: "alice", Password: "s3cret"},
	} {
		t.Run(auth.Mode(), func(t *testing.T) {
			rec := &authRecorder{}
			host := redirectToPlain(t, rec)
			client, err := DialEthClient(host, auth)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer client.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err = client.ChainID(ctx); !errors.Is(err, errRPCRedirect) {
				t.Fatalf("error got %v, want %v", err, errRPCRedirect)
			}
			if headers, _ := rec.snapshot(); len(headers) != 0 {
				t.Fatalf("the redirect target saw %d requests (Authorization %q), want 0", len(headers), headers)
			}
		})
	}
}

func TestDialEthClientFollowsRedirectWithoutAuth(t *testing.T) {
	rec := &authRecorder{}
	host := redirectToPlain(t, rec)
	if got := chainIDHeader(t, rec, host, RPCAuth{}); got != "" {
		t.Fatalf("unexpected Authorization header %q", got)
	}
}

func TestDialEthClientScrubsCredentialsFromErrorBody(t *testing.T) {
	// the provider echoes the Authorization header and the decoded basic auth
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		user, phrase, _ := req.BasicAuth()
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, "bad credentials %q user=%s password=%s", req.Header.Get("Authorization"), user, phrase)
	}))
	t.Cleanup(srv.Close)

	for _, auth := range []RPCAuth{
		{Bearer: "tok-123"},
		{UserName: "alice", Password: "s3cret"},
	} {
		t.Run(auth.Mode(), func(t *testing.T) {
			client, err := DialEthClient(srv.URL, auth)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer client.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err = client.ChainID(ctx)
			if err == nil {
				t.Fatal("expected a 401 error")
			}
			if !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "bad credentials") {
				t.Fatalf("error %q lost the status or the body", err)
			}
			for _, secret := range []string{"tok-123", "alice", "s3cret", base64.StdEncoding.EncodeToString([]byte("alice:s3cret"))} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("error %q leaks %q", err, secret)
				}
			}
		})
	}
}

func TestScrubTransportCutsLongBody(t *testing.T) {
	tr := newScrubTransport(RPCAuth{Bearer: "tok-123"})
	// a body over the limit, cut in the middle of the token
	body := []byte(strings.Repeat("a", maxErrorBody-3) + "tok-123 tok-123")
	got := tr.scrub(body)
	if len(got) > maxErrorBody {
		t.Fatalf("scrubbed body has %d bytes, want at most %d", len(got), maxErrorBody)
	}
	if bytes.Contains(got, []byte("tok")) {
		t.Fatalf("scrubbed body ends with %q, which leaks part of the token", got[len(got)-10:])
	}

	got = tr.scrub([]byte("echo Bearer tok-123, tok-123"))
	if string(got) != "echo Bearer xxxxx, xxxxx" {
		t.Fatalf("scrub got %q", got)
	}
}
