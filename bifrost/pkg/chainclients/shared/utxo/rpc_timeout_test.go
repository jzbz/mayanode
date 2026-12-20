package utxo

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"time"

	btcrpc "github.com/btcsuite/btcd/rpcclient"
	dashrpc "gitlab.com/mayachain/dashd-go/rpcclient"
	. "gopkg.in/check.v1"
)

type RPCTimeoutTestSuite struct{}

var _ = Suite(&RPCTimeoutTestSuite{})

// hangingDaemon accepts requests and answers none of them until it is closed.
func hangingDaemon() (*httptest.Server, func()) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
	}))
	return server, func() {
		close(release)
		server.Close()
	}
}

// callReturnsWithin reports whether call returned an error within limit.
func callReturnsWithin(c *C, limit time.Duration, call func() error) {
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		c.Assert(err, NotNil)
	case <-time.After(limit):
		c.Fatalf("rpc call did not return within %s", limit)
	}
}

func (s *RPCTimeoutTestSuite) TestBitcoinRPCCallTimesOut(c *C) {
	server, stop := hangingDaemon()
	defer stop()

	client, err := btcrpc.New(&btcrpc.ConnConfig{
		Host:         strings.TrimPrefix(server.URL, "http://"),
		User:         "user",
		Pass:         "pass",
		DisableTLS:   true,
		HTTPPostMode: true,
	}, nil)
	c.Assert(err, IsNil)
	defer client.Shutdown()

	c.Assert(SetRPCClientTimeout(client, 200*time.Millisecond), IsNil)
	callReturnsWithin(c, 3*time.Second, func() error {
		_, callErr := client.GetBlockCount()
		return callErr
	})
	// the client is usable again after a timed out call
	callReturnsWithin(c, 3*time.Second, func() error {
		_, callErr := client.GetBestBlockHash()
		return callErr
	})
}

// The dashd-go client retries a failed HTTP request up to 10 times, so a daemon
// that never answers holds a call for 10 timeouts plus about 27s of backoff: still
// bounded, unlike before. This daemon hangs on the first request only, so the call
// must succeed on the retry that follows the timeout.
func (s *RPCTimeoutTestSuite) TestDashRPCCallTimesOut(c *C) {
	release := make(chan struct{})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if requests.Add(1) == 1 {
			select {
			case <-release:
			case <-req.Context().Done():
			}
			return
		}
		var body struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		_, _ = fmt.Fprintf(rw, `{"result":42,"error":null,"id":%s}`, body.ID)
	}))
	defer func() {
		close(release)
		server.Close()
	}()

	client, err := dashrpc.New(&dashrpc.ConnConfig{
		Host:         strings.TrimPrefix(server.URL, "http://"),
		User:         "user",
		Pass:         "pass",
		DisableTLS:   true,
		HTTPPostMode: true,
	}, nil)
	c.Assert(err, IsNil)
	defer client.Shutdown()

	c.Assert(SetRPCClientTimeout(client, 200*time.Millisecond), IsNil)
	done := make(chan int64, 1)
	go func() {
		count, callErr := client.GetBlockCount()
		c.Check(callErr, IsNil)
		done <- count
	}()
	select {
	case count := <-done:
		c.Assert(count, Equals, int64(42))
	case <-time.After(5 * time.Second):
		c.Fatal("dash rpc call did not return after the first request hung")
	}
}

func (s *RPCTimeoutTestSuite) TestSetRPCClientTimeoutRejectsUnsupported(c *C) {
	c.Assert(SetRPCClientTimeout(nil, time.Second), NotNil)
	c.Assert(SetRPCClientTimeout(&struct{ other int }{}, time.Second), NotNil)
	c.Assert(SetRPCClientTimeout(&http.Client{}, time.Second), NotNil)
	var nilClient *btcrpc.Client
	c.Assert(SetRPCClientTimeout(nilClient, time.Second), NotNil)

	client, err := btcrpc.New(&btcrpc.ConnConfig{Host: "127.0.0.1:1", HTTPPostMode: true, DisableTLS: true}, nil)
	c.Assert(err, IsNil)
	defer client.Shutdown()
	c.Assert(SetRPCClientTimeout(client, 0), NotNil)
}

func (s *RPCTimeoutTestSuite) TestRPCTimeout(c *C) {
	c.Assert(RPCTimeout(0), Equals, DefaultRPCTimeout)
	c.Assert(RPCTimeout(-time.Second), Equals, DefaultRPCTimeout)
	c.Assert(RPCTimeout(30*time.Second), Equals, 30*time.Second)
}
