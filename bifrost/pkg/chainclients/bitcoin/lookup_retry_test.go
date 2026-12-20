package bitcoin

import (
	"net/http"
	stdatomic "sync/atomic"
	"time"

	. "gopkg.in/check.v1"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo/utxotest"
	"gitlab.com/mayachain/mayanode/common"
)

const (
	// height of the block in block_verbose.json
	fixtureBlockHeight = 1696761
	// funding tx of the last tx in block_verbose.json, which is read after the
	// block's deposit to the vault
	lastFundingTx = "29ec634679a7feaf2497f3f85a3a58a34998c8b00294e49eb1c5cd4950d28a20"
)

func (s *BitcoinSuite) setRPCHook(hook rpcHook) {
	s.rpcHook.Store(&hook)
}

// slowLookup counts the lookups of txid and delays the nth one past the
// client's RPC deadline.
func (s *BitcoinSuite) slowLookup(c *C, txid string, nth int64) *stdatomic.Int64 {
	c.Assert(utxo.SetRPCClientTimeout(s.client.client, 100*time.Millisecond), IsNil)
	var calls stdatomic.Int64
	s.setRPCHook(func(method string, params []any, rw http.ResponseWriter) bool {
		if method == "getrawtransaction" && len(params) > 0 && params[0] == txid && calls.Add(1) == nth {
			time.Sleep(500 * time.Millisecond) // the client has given up: no answer
			return true
		}
		return false
	})
	return &calls
}

func (s *BitcoinSuite) useVault(c *C) common.Address {
	vault := s.vaultAddress(c)
	s.client.asgardCache.Store(&utxo.AsgardCache{Addresses: []common.Address{vault}, FetchedAt: time.Now().Add(time.Hour)})
	return vault
}

// A funding-tx lookup that times out fails the block with a retryable error
// instead of skipping the tx, so the scanner does not move past a deposit. The
// deposit tracked before the failure is untracked, and the retry reports it.
func (s *BitcoinSuite) TestFetchTxsRetriesSlowFundingLookup(c *C) {
	vault := s.useVault(c)
	calls := s.slowLookup(c, lastFundingTx, 1)

	txs, err := s.client.FetchTxs(fixtureBlockHeight, fixtureBlockHeight)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%s", err))
	c.Assert(txs.TxArray, HasLen, 0)
	c.Assert(calls.Load(), Equals, int64(1))

	txs, err = s.client.FetchTxs(fixtureBlockHeight, fixtureBlockHeight)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 1)
	c.Assert(txs.TxArray[0].To, Equals, vault.String())
}

// An answer of the node that does not change on a retry still skips only the tx.
func (s *BitcoinSuite) TestFetchTxsSkipsMissingFundingTx(c *C) {
	vault := s.useVault(c)
	s.setRPCHook(func(method string, params []any, rw http.ResponseWriter) bool {
		if method != "getrawtransaction" || len(params) == 0 || params[0] != lastFundingTx {
			return false
		}
		_, err := rw.Write([]byte(`{"result":null,"error":{"code":-5,"message":"No such mempool or blockchain transaction. Use gettransaction for wallet transactions."},"id":1}`))
		c.Assert(err, IsNil)
		return true
	})

	txs, err := s.client.FetchTxs(fixtureBlockHeight, fixtureBlockHeight)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 1)
	c.Assert(txs.TxArray[0].To, Equals, vault.String())
}

// openDisk opens the client's storage on disk, as a restart does.
func (s *BitcoinSuite) openDisk(c *C, disk *utxotest.FailingStorage) {
	db, err := disk.OpenDB()
	c.Assert(err, IsNil)
	s.client.temporalStorage, err = utxo.NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)
}

// A scan that fails once the disk fails writes (a full disk) has tracked no
// tx, so after a restart its retry reports the deposit read before the
// failure. Had the scan tracked it, the cleanup after the failure would be a
// failing write too, and the retry would skip the deposit as reported before.
func (s *BitcoinSuite) TestFetchTxsDiskFailureKeepsDeposit(c *C) {
	previous := s.client.temporalStorage
	disk := utxotest.NewFailingStorage()
	s.openDisk(c, disk)
	defer func() {
		s.client.temporalStorage = previous
		c.Check(disk.CloseDB(), IsNil)
	}()
	vault := s.useVault(c)
	var calls stdatomic.Int64
	s.setRPCHook(func(method string, params []any, rw http.ResponseWriter) bool {
		if method != "getrawtransaction" || len(params) == 0 || params[0] != lastFundingTx || calls.Add(1) != 1 {
			return false
		}
		disk.Fail.Store(true)
		_, err := rw.Write([]byte(`{"result":null,"error":{"code":-28,"message":"Loading block index..."},"id":1}`))
		c.Assert(err, IsNil)
		return true
	})

	_, err := s.client.FetchTxs(fixtureBlockHeight, fixtureBlockHeight)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%s", err))

	s.openDisk(c, disk)
	txs, err := s.client.FetchTxs(fixtureBlockHeight, fixtureBlockHeight)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 1)
	c.Assert(txs.TxArray[0].To, Equals, vault.String())

	// tracked by the scan that reported it
	txs, err = s.client.FetchTxs(fixtureBlockHeight, fixtureBlockHeight)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 0)
}
