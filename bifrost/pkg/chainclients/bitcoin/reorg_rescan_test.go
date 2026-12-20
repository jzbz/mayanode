package bitcoin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	stdatomic "sync/atomic"
	"time"

	. "gopkg.in/check.v1"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
)

const (
	// the block that replaced the one seen below the scanned block
	rescanHash = "00000000000000000000000000000000000000000000000000000000000000aa"
	// the scanned block, built on the replacement
	currentHash = "00000000000000000000000000000000000000000000000000000000000000bb"
	// the block seen below the scanned block before the re-org
	replacedHash = "00000000000000000000000000000000000000000000000000000000000000cc"
)

// fixtureBlock answers getblock with block_verbose.json at height with hash,
// built on previous, holding the txs at the given indexes, or all of them.
func fixtureBlock(c *C, height int64, hash, previous string, txs ...int) []byte {
	content, err := os.ReadFile("../../../../test/fixtures/btc/block_verbose.json")
	c.Assert(err, IsNil)
	var answer map[string]any
	c.Assert(json.Unmarshal(content, &answer), IsNil)
	block, ok := answer["result"].(map[string]any)
	c.Assert(ok, Equals, true)
	block["height"] = height
	block["hash"] = hash
	block["previousblockhash"] = previous
	if len(txs) > 0 {
		all, ok := block["tx"].([]any)
		c.Assert(ok, Equals, true)
		kept := make([]any, 0, len(txs))
		for _, idx := range txs {
			kept = append(kept, all[idx])
		}
		block["tx"] = kept
	}
	buf, err := json.Marshal(answer)
	c.Assert(err, IsNil)
	return buf
}

// useReorgDaemon serves a re-org below the block at fixtureBlockHeight: the
// block below it, seen before with replacedHash, was replaced by one holding
// every fixture tx, the vault deposit among them. The scanned block holds only
// the coinbase and the last tx, which is not a deposit. The nth lookup of the
// last tx's funding tx takes longer than the RPC deadline; the first one is
// made by the rescan.
func (s *BitcoinSuite) useReorgDaemon(c *C, nth int64) *stdatomic.Int64 {
	previous := utxo.NewBlockMeta("", fixtureBlockHeight-1, replacedHash)
	c.Assert(s.client.temporalStorage.SaveBlockMeta(previous.Height, previous), IsNil)
	c.Assert(utxo.SetRPCClientTimeout(s.client.client, 100*time.Millisecond), IsNil)
	rescanned := fixtureBlock(c, fixtureBlockHeight-1, rescanHash, replacedHash)
	current := fixtureBlock(c, fixtureBlockHeight, currentHash, rescanHash, 0, 19)
	var calls stdatomic.Int64
	s.setRPCHook(func(method string, params []any, rw http.ResponseWriter) bool {
		switch method {
		case "getblockhash":
			hash := currentHash
			if height, _ := params[0].(float64); int64(height) == fixtureBlockHeight-1 {
				hash = rescanHash
			}
			_, err := fmt.Fprintf(rw, `{"result":%q,"error":null,"id":1}`, hash)
			c.Assert(err, IsNil)
			return true
		case "getblock":
			block := current
			if params[0] == rescanHash {
				block = rescanned
			}
			_, err := rw.Write(block)
			c.Assert(err, IsNil)
			return true
		case "getrawtransaction":
			if params[0] == lastFundingTx && calls.Add(1) == nth {
				time.Sleep(500 * time.Millisecond) // the client has given up: no answer
				return true
			}
		}
		return false
	})
	return &calls
}

// A lookup that times out in the rescan of a replaced block fails the scan.
// The block hashes are saved only once the scan succeeds, so the retry detects
// the re-org again and the rescan reports the deposit.
func (s *BitcoinSuite) TestReorgRescanLookupFailureRetries(c *C) {
	vault := s.useVault(c)
	s.useReorgDaemon(c, 1)

	txs, err := s.client.FetchTxs(fixtureBlockHeight, fixtureBlockHeight)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%s", err))
	c.Assert(txs.TxArray, HasLen, 0)
	previous, err := s.client.temporalStorage.GetBlockMeta(fixtureBlockHeight - 1)
	c.Assert(err, IsNil)
	c.Assert(previous.BlockHash, Equals, replacedHash)

	txs, err = s.client.FetchTxs(fixtureBlockHeight, fixtureBlockHeight)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 1)
	c.Assert(txs.TxArray[0].To, Equals, vault.String())
	c.Assert(txs.TxArray[0].BlockHeight, Equals, int64(fixtureBlockHeight-1))
	previous, err = s.client.temporalStorage.GetBlockMeta(fixtureBlockHeight - 1)
	c.Assert(err, IsNil)
	c.Assert(previous.BlockHash, Equals, rescanHash)

	// the re-org is handled: the next scan of the block does not rescan
	txs, err = s.client.FetchTxs(fixtureBlockHeight, fixtureBlockHeight)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 0)
}

// The rescan succeeds, then a lookup in the scanned block times out, and
// bifrost restarts before the retry. Nothing of the failed scan is kept only in
// memory: a client on the same database detects the re-org again and reports
// the deposit the rescan found.
func (s *BitcoinSuite) TestReorgRescanSurvivesRestart(c *C) {
	vault := s.useVault(c)
	s.useReorgDaemon(c, 2)

	txs, err := s.client.FetchTxs(fixtureBlockHeight, fixtureBlockHeight)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%s", err))
	c.Assert(txs.TxArray, HasLen, 0)

	restarted, err := NewClient(s.keys, s.cfg, nil, s.bridge, s.m)
	c.Assert(err, IsNil)
	restarted.temporalStorage = s.client.temporalStorage // the database survives the restart
	restarted.asgardCache.Store(s.client.asgardCache.Load())
	c.Assert(utxo.SetRPCClientTimeout(restarted.client, 100*time.Millisecond), IsNil)

	txs, err = restarted.FetchTxs(fixtureBlockHeight, fixtureBlockHeight)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 1)
	c.Assert(txs.TxArray[0].To, Equals, vault.String())
	c.Assert(txs.TxArray[0].BlockHeight, Equals, int64(fixtureBlockHeight-1))
}
