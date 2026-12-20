package evm

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
)

// RPC authentication modes, as reported by RPCAuth.Mode. They are safe to log.
const (
	RPCAuthNone   = "none"
	RPCAuthBearer = "bearer"
	RPCAuthBasic  = "basic"
)

// RPCAuth holds the optional credentials sent to an EVM JSON-RPC endpoint in the
// Authorization header. The zero value sends no header.
//
// String and GoString only return the mode, so formatting an RPCAuth with %s, %v or
// %#v never prints a credential.
type RPCAuth struct {
	// Bearer, when set, is sent as "Authorization: Bearer <token>". It takes
	// precedence over UserName/Password. Surrounding whitespace (a secret file often
	// ends in a newline) and a pasted "Bearer " prefix are removed; anything else that
	// is not a single token of visible ASCII characters fails Validate.
	Bearer string
	// UserName and Password, when both are set (and Bearer is not), are sent as HTTP
	// basic auth.
	UserName string
	Password string
}

// Mode returns which Authorization header the credentials produce.
func (a RPCAuth) Mode() string {
	switch {
	case strings.TrimSpace(a.Bearer) != "":
		return RPCAuthBearer
	case a.UserName != "" && a.Password != "":
		return RPCAuthBasic
	default:
		return RPCAuthNone
	}
}

func (a RPCAuth) String() string   { return a.Mode() }
func (a RPCAuth) GoString() string { return "evm.RPCAuth{" + a.Mode() + "}" }

// IgnoredBasicAuth reports whether exactly one of UserName and Password is set while no
// bearer token is, so that no Authorization header is sent although credentials were
// configured. Callers should warn about it.
func (a RPCAuth) IgnoredBasicAuth() bool {
	return a.Mode() == RPCAuthNone && (a.UserName != "") != (a.Password != "")
}

// Validate returns an error when the bearer token cannot be sent. The error never
// contains the token.
func (a RPCAuth) Validate() error {
	if a.Mode() != RPCAuthBearer {
		return nil
	}
	if _, ok := a.bearerToken(); !ok {
		return errors.New(`invalid authorization_bearer: want one token of visible ASCII characters, optionally prefixed with "Bearer "`)
	}
	return nil
}

// bearerToken returns the token to send after "Bearer ", and false when the configured
// value is not a single valid token.
func (a RPCAuth) bearerToken() (string, bool) {
	fields := strings.Fields(a.Bearer)
	if len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") {
		fields = fields[1:]
	}
	if len(fields) != 1 || strings.EqualFold(fields[0], "Bearer") {
		return "", false
	}
	for _, r := range fields[0] {
		if r < 0x21 || r > 0x7e {
			return "", false
		}
	}
	return fields[0], true
}

// httpAuth returns the header provider for the configured mode, or nil when no header
// should be sent. Call Validate first.
func (a RPCAuth) httpAuth() rpc.HTTPAuth {
	var value string
	switch a.Mode() {
	case RPCAuthBearer:
		token, _ := a.bearerToken()
		value = "Bearer " + token
	case RPCAuthBasic:
		value = "Basic " + base64.StdEncoding.EncodeToString([]byte(a.UserName+":"+a.Password))
	default:
		return nil
	}
	return func(h http.Header) error {
		h.Set("Authorization", value)
		return nil
	}
}

// secrets returns the values that a provider may echo back from the credentials:
// the token or the base64 basic auth value, the raw password and the raw user name.
// A user name shorter than minScrubbedUserName is left out, since scrubbing a short
// common word (say "eth") would garble the rest of the message.
func (a RPCAuth) secrets() []string {
	switch a.Mode() {
	case RPCAuthBearer:
		token, _ := a.bearerToken()
		return []string{token}
	case RPCAuthBasic:
		secrets := []string{base64.StdEncoding.EncodeToString([]byte(a.UserName + ":" + a.Password)), a.Password}
		if len(a.UserName) >= minScrubbedUserName {
			secrets = append(secrets, a.UserName)
		}
		return secrets
	default:
		return nil
	}
}

const (
	minScrubbedUserName = 4
	// maxErrorBody bounds how much of a non-2xx response body is kept in the error
	maxErrorBody = 64 << 10
)

// errRPCRedirect is returned for a redirect when credentials are configured: Go's
// client re-sends the Authorization header to the same host on any scheme or port, so
// an https -> http redirect would send it in cleartext.
var errRPCRedirect = errors.New("rpc redirect refused: credentials are not forwarded")

func rejectRedirect(*http.Request, []*http.Request) error { return errRPCRedirect }

// scrubTransport removes the configured credentials from non-2xx response bodies:
// go-ethereum puts the whole body in the returned error, which callers log, and some
// providers echo the Authorization header back in it.
type scrubTransport struct {
	secrets [][]byte // longest first
}

func (t *scrubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return resp, err
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody+1))
	_ = resp.Body.Close()
	body = t.scrub(body)
	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Del("Content-Length")
	return resp, nil
}

// scrub masks every secret in body. A body longer than maxErrorBody is cut, along with
// enough of its tail to drop a secret that the cut split.
func (t *scrubTransport) scrub(body []byte) []byte {
	truncated := len(body) > maxErrorBody
	if truncated {
		body = body[:maxErrorBody]
	}
	longest := 0
	for _, secret := range t.secrets {
		body = bytes.ReplaceAll(body, secret, []byte(redacted))
		longest = max(longest, len(secret))
	}
	if truncated && longest > 0 {
		body = body[:max(0, len(body)-longest+1)]
	}
	return body
}

func newScrubTransport(auth RPCAuth) *scrubTransport {
	secrets := auth.secrets()
	// longest first, so a secret contained in another one cannot break the outer match
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	t := &scrubTransport{}
	for _, secret := range secrets {
		if secret != "" {
			t.secrets = append(t.secrets, []byte(secret))
		}
	}
	return t
}

// DialEthClient connects to the EVM JSON-RPC endpoint at host. With the zero RPCAuth it
// behaves like ethclient.Dial; otherwise every HTTP request (and the WebSocket
// handshake) carries the Authorization header from auth, which replaces any basic auth
// derived from user info in host, HTTP redirects are refused so the header cannot be
// forwarded, and the credentials are masked in non-2xx response bodies. Errors never
// contain credentials: the host is redacted and auth is not included.
func DialEthClient(host string, auth RPCAuth) (*ethclient.Client, error) {
	u, err := url.Parse(host)
	if err != nil {
		// url.Parse errors quote the raw input, which may embed credentials
		return nil, fmt.Errorf("invalid rpc host(%s)", RedactRPCHost(host))
	}
	if u.Opaque != "" {
		// "user:pass@host:port" parses as scheme "user"; go-ethereum would echo it
		return nil, fmt.Errorf("invalid rpc host(%s): want scheme://host[:port]", RedactRPCHost(host))
	}
	if err = auth.Validate(); err != nil {
		return nil, err
	}

	var opts []rpc.ClientOption
	if fn := auth.httpAuth(); fn != nil {
		opts = append(opts,
			rpc.WithHTTPAuth(fn),
			rpc.WithHTTPClient(&http.Client{CheckRedirect: rejectRedirect, Transport: newScrubTransport(auth)}),
		)
	}
	rpcClient, err := rpc.DialOptions(context.Background(), host, opts...)
	if err != nil {
		return nil, fmt.Errorf("fail to dial rpc host(%s): %w", RedactRPCHost(host), err)
	}
	return ethclient.NewClient(rpcClient), nil
}

// RedactRPCHost returns host without the parts that can carry a credential, so it can
// be logged: the user info, the path (hosted providers put the API key there, as in
// /v2/<key>), the query and the fragment are masked; scheme, host and port are kept. A
// host that parses as an opaque URL, such as "user:pass@host:port" without "scheme://",
// is returned as "<invalid url>".
func RedactRPCHost(host string) string {
	u, err := url.Parse(host)
	if err != nil || u.Opaque != "" {
		// an opaque url ("user:pass@host:port") keeps the credentials in u.Opaque
		return "<invalid url>"
	}
	if u.User != nil {
		u.User = url.User(redacted)
	}
	if u.Path != "" && u.Path != "/" {
		u.Path, u.RawPath = "/"+redacted, ""
	}
	if u.RawQuery != "" {
		u.RawQuery = redacted
	}
	if u.Fragment != "" {
		u.Fragment, u.RawFragment = redacted, ""
	}
	return u.String()
}

const redacted = "xxxxx"
