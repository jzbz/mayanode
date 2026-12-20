package dash

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	stdatomic "sync/atomic"
	"time"

	"gitlab.com/mayachain/dashd-go/rpcclient"
	. "gopkg.in/check.v1"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo/utxotest"
)

// lateFundingTx funds the last deposit of block_verbose.json, and an earlier
// tx to another address: its second lookup is made after the block's first
// deposits are tracked.
const lateFundingTx = "5e6d626b0f878ba07a277d1b50c728afac752da43e741fb55f4acbed774b81e5"

// useHookedDaemon points the client at the fixture daemon behind hook, which
// answers a request and returns true, or returns false to leave it to the
// fixtures.
func (s *DashSuite) useHookedDaemon(c *C, hook func(method, txid string, rw http.ResponseWriter) bool) func() {
	fixtures := mockHttpResponses(c)
	daemon := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		c.Assert(err, IsNil)
		var r struct {
			Method string `json:"method"`
			Params []any  `json:"params"`
		}
		if json.Unmarshal(body, &r) == nil {
			txid := ""
			if len(r.Params) > 0 {
				txid, _ = r.Params[0].(string)
			}
			if hook(r.Method, txid, rw) {
				return
			}
		}
		req.Body = io.NopCloser(bytes.NewReader(body))
		fixtures(rw, req)
	}))
	rpc, err := rpcclient.New(&rpcclient.ConnConfig{
		Host:         strings.TrimPrefix(daemon.URL, "http://"),
		User:         "bob",
		Pass:         "password",
		DisableTLS:   true,
		HTTPPostMode: true,
	}, nil)
	c.Assert(err, IsNil)
	previous := s.client.client
	s.client.client = rpc
	return func() {
		s.client.client = previous
		rpc.Shutdown()
		daemon.Close()
	}
}

// A funding-tx lookup the node cannot answer yet (warmup after a restart) fails
// the block with a retryable error instead of skipping the tx, so the scanner
// does not move past a deposit; a timeout too, once dashd-go's request retries
// are exhausted. The deposits tracked before the failure are untracked, and the
// retry reports them.
func (s *DashSuite) TestFetchTxsRetriesFundingLookupInWarmup(c *C) {
	s.ageAsgardCache(c)
	s.client.asgardCache.Store(&utxo.AsgardCache{Addresses: s.client.asgardCache.Load().Addresses, FetchedAt: time.Now().Add(time.Hour)})
	var calls stdatomic.Int64
	defer s.useHookedDaemon(c, func(method, txid string, rw http.ResponseWriter) bool {
		if method != "getrawtransaction" || txid != lateFundingTx || calls.Add(1) != 2 {
			return false
		}
		_, err := rw.Write([]byte(`{"result":null,"error":{"code":-28,"message":"Loading block index..."},"id":1}`))
		c.Assert(err, IsNil)
		return true
	})()

	txs, err := s.client.FetchTxs(0, 0)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%s", err))
	c.Assert(txs.TxArray, HasLen, 0)

	txs, err = s.client.FetchTxs(0, 0)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 3)
}

// An answer of the node that does not change on a retry still skips only the tx.
func (s *DashSuite) TestFetchTxsSkipsMissingFundingTx(c *C) {
	s.ageAsgardCache(c)
	s.client.asgardCache.Store(&utxo.AsgardCache{Addresses: s.client.asgardCache.Load().Addresses, FetchedAt: time.Now().Add(time.Hour)})
	defer s.useHookedDaemon(c, func(method, txid string, rw http.ResponseWriter) bool {
		if method != "getrawtransaction" || txid != lateFundingTx {
			return false
		}
		_, err := rw.Write([]byte(`{"result":null,"error":{"code":-5,"message":"No such mempool or blockchain transaction. Use gettransaction for wallet transactions."},"id":1}`))
		c.Assert(err, IsNil)
		return true
	})()

	txs, err := s.client.FetchTxs(0, 0)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 2)
}

// openDisk opens the client's storage on disk, as a restart does.
func (s *DashSuite) openDisk(c *C, disk *utxotest.FailingStorage) {
	db, err := disk.OpenDB()
	c.Assert(err, IsNil)
	s.client.temporalStorage, err = utxo.NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)
}

// A scan that fails once the disk fails writes (a full disk) has tracked no
// tx, so after a restart its retry reports the deposits read before the
// failure. Had the scan tracked them, the cleanup after the failure would be
// a failing write too, and the retry would skip them as reported before.
func (s *DashSuite) TestFetchTxsDiskFailureKeepsDeposits(c *C) {
	previous := s.client.temporalStorage
	disk := utxotest.NewFailingStorage()
	s.openDisk(c, disk)
	defer func() {
		s.client.temporalStorage = previous
		c.Check(disk.CloseDB(), IsNil)
	}()
	s.ageAsgardCache(c)
	s.client.asgardCache.Store(&utxo.AsgardCache{Addresses: s.client.asgardCache.Load().Addresses, FetchedAt: time.Now().Add(time.Hour)})
	var calls stdatomic.Int64
	defer s.useHookedDaemon(c, func(method, txid string, rw http.ResponseWriter) bool {
		if method != "getrawtransaction" || txid != lateFundingTx || calls.Add(1) != 2 {
			return false
		}
		disk.Fail.Store(true)
		_, err := rw.Write([]byte(`{"result":null,"error":{"code":-28,"message":"Loading block index..."},"id":1}`))
		c.Assert(err, IsNil)
		return true
	})()

	_, err := s.client.FetchTxs(0, 0)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%s", err))

	s.openDisk(c, disk)
	txs, err := s.client.FetchTxs(0, 0)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 3)

	// tracked by the scan that reported them
	txs, err = s.client.FetchTxs(0, 0)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 0)
}
