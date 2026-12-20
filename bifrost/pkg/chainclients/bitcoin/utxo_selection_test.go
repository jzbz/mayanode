package bitcoin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/btcsuite/btcd/rpcclient"
	"github.com/btcsuite/btcutil"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/common"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

const testScriptPubKey = "0014a6eac1efcd03d067bdba35845830450901eaafd1"

type testUnspent struct {
	TxID          string  `json:"txid"`
	Vout          uint32  `json:"vout"`
	ScriptPubKey  string  `json:"scriptPubKey"`
	Amount        float64 `json:"amount"`
	Confirmations int64   `json:"confirmations"`
}

type testMempoolEntry struct {
	AncestorCount   int64 `json:"ancestorcount"`
	DescendantCount int64 `json:"descendantcount"`
}

// useSelectionDaemon points the client's RPC at a daemon that serves the given
// unspent outputs and mempool entries. A tx without an entry is not in the mempool.
func useSelectionDaemon(c *C, client *Client, unspent []testUnspent, entries map[string]testMempoolEntry) func() {
	cleanup, _ := useCountingSelectionDaemon(c, client, unspent, entries)
	return cleanup
}

// useCountingSelectionDaemon is useSelectionDaemon that also returns how many
// times the mempool entry of a tx was requested.
func useCountingSelectionDaemon(c *C, client *Client, unspent []testUnspent, entries map[string]testMempoolEntry) (func(), func(txid string) int) {
	var mu sync.Mutex
	mempoolCalls := make(map[string]int)
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var r struct {
			ID     json.RawMessage   `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		c.Assert(json.NewDecoder(req.Body).Decode(&r), IsNil)
		var result any
		switch r.Method {
		case "listunspent":
			result = unspent
		case "getmempoolentry":
			var txid string
			c.Assert(json.Unmarshal(r.Params[0], &txid), IsNil)
			mu.Lock()
			mempoolCalls[txid]++
			mu.Unlock()
			entry, ok := entries[txid]
			if !ok {
				_, _ = fmt.Fprintf(rw, `{"result":null,"error":{"code":-5,"message":"Transaction not in mempool"},"id":%s}`, r.ID)
				return
			}
			result = entry
		default:
			c.Errorf("unexpected rpc method %s", r.Method)
		}
		buf, err := json.Marshal(result)
		c.Assert(err, IsNil)
		_, _ = fmt.Fprintf(rw, `{"result":%s,"error":null,"id":%s}`, buf, r.ID)
	}))
	rpc, err := rpcclient.New(&rpcclient.ConnConfig{
		Host:         strings.TrimPrefix(server.URL, "http://"),
		User:         "user",
		Pass:         "pass",
		DisableTLS:   true,
		HTTPPostMode: true,
	}, nil)
	c.Assert(err, IsNil)
	previous := client.client
	client.client = rpc
	return func() {
			client.client = previous
			rpc.Shutdown()
			server.Close()
		}, func(txid string) int {
			mu.Lock()
			defer mu.Unlock()
			return mempoolCalls[txid]
		}
}

func selectedTxIDs(c *C, client *Client, total, floor btcutil.Amount) []string {
	utxos, err := client.getUtxoToSpend(types2.GetRandomPubKey(), total, floor)
	c.Assert(err, IsNil)
	txids := make([]string, 0, len(utxos))
	for _, item := range utxos {
		txids = append(txids, item.TxID)
	}
	return txids
}

// Unconfirmed self outputs whose mempool chain is at bitcoind's limit are not
// selected: a tx spending them is rejected with too-long-mempool-chain
// (THORNode f79a1b781).
func (s *BitcoinSignerSuite) TestGetUtxoToSpendSkipsLongMempoolChains(c *C) {
	confirmed := strings.Repeat("a", 64)
	atLimit := strings.Repeat("b", 64)
	belowLimit := strings.Repeat("c", 64)
	notInMempool := strings.Repeat("d", 64)

	bm := utxo.NewBlockMeta("", 100, "")
	for _, txid := range []string{atLimit, belowLimit, notInMempool} {
		bm.AddSelfTransaction(txid)
	}
	c.Assert(s.client.temporalStorage.SaveBlockMeta(bm.Height, bm), IsNil)

	defer useSelectionDaemon(c, s.client, []testUnspent{
		{TxID: confirmed, ScriptPubKey: testScriptPubKey, Amount: 1, Confirmations: 10},
		{TxID: atLimit, ScriptPubKey: testScriptPubKey, Amount: 1},
		{TxID: belowLimit, ScriptPubKey: testScriptPubKey, Amount: 1},
		{TxID: notInMempool, ScriptPubKey: testScriptPubKey, Amount: 1},
	}, map[string]testMempoolEntry{
		atLimit:    {AncestorCount: 24, DescendantCount: 1},
		belowLimit: {AncestorCount: 23, DescendantCount: 1},
	})()

	// a zero target selects every eligible UTXO up to the per-tx maximum
	c.Assert(selectedTxIDs(c, s.client, 0, 0), DeepEquals, []string{confirmed, belowLimit, notInMempool})
}

// Several unconfirmed outputs of one tx share its mempool chain: its entry is
// requested once per selection, also when the lookup fails, as each request is
// made under the vault lock.
func (s *BitcoinSignerSuite) TestGetUtxoToSpendReadsMempoolEntryOncePerTx(c *C) {
	atLimit := strings.Repeat("b", 64)
	belowLimit := strings.Repeat("c", 64)
	notInMempool := strings.Repeat("d", 64)

	bm := utxo.NewBlockMeta("", 100, "")
	for _, txid := range []string{atLimit, belowLimit, notInMempool} {
		bm.AddSelfTransaction(txid)
	}
	c.Assert(s.client.temporalStorage.SaveBlockMeta(bm.Height, bm), IsNil)

	var unspent []testUnspent
	for _, txid := range []string{atLimit, belowLimit, notInMempool} {
		for vout := uint32(0); vout < 2; vout++ {
			unspent = append(unspent, testUnspent{TxID: txid, Vout: vout, ScriptPubKey: testScriptPubKey, Amount: 1})
		}
	}
	cleanup, mempoolCalls := useCountingSelectionDaemon(c, s.client, unspent, map[string]testMempoolEntry{
		atLimit:    {AncestorCount: 24, DescendantCount: 1},
		belowLimit: {AncestorCount: 23, DescendantCount: 1},
	})
	defer cleanup()

	c.Assert(selectedTxIDs(c, s.client, 0, 0), DeepEquals, []string{belowLimit, belowLimit, notInMempool, notInMempool})
	for _, txid := range []string{atLimit, belowLimit, notInMempool} {
		c.Assert(mempoolCalls(txid), Equals, 1, Commentf("txid %s", txid))
	}
}

// A vault whose eligible UTXOs do not cover the target fails selection with an
// "insufficient available UTXOs" error instead of a short set that buildTx later
// rejects as a negative balance (THORNode f79a1b781). A floor accepts all the
// UTXOs when they cover it: an outbound's MaxGas only bounds its fee (THORNode
// eaf7480a37).
func (s *BitcoinSignerSuite) TestGetUtxoToSpendInsufficient(c *C) {
	first := strings.Repeat("a", 64)
	second := strings.Repeat("b", 64)
	defer useSelectionDaemon(c, s.client, []testUnspent{
		{TxID: first, ScriptPubKey: testScriptPubKey, Amount: 1, Confirmations: 10},
		{TxID: second, ScriptPubKey: testScriptPubKey, Amount: 1, Confirmations: 10},
	}, nil)()
	coin := btcutil.Amount(btcutil.SatoshiPerBitcoin)

	_, err := s.client.getUtxoToSpend(types2.GetRandomPubKey(), 3*coin, 0)
	c.Assert(err, ErrorMatches, "insufficient available UTXOs: need 300000000, only have 200000000 available from 2 UTXOs.*")
	_, err = s.client.getUtxoToSpend(types2.GetRandomPubKey(), 3*coin, 5*coin/2)
	c.Assert(err, ErrorMatches, "insufficient available UTXOs: need 250000000, .*")

	c.Assert(selectedTxIDs(c, s.client, 3*coin, 2*coin), DeepEquals, []string{first, second})
	c.Assert(selectedTxIDs(c, s.client, 2*coin, 0), DeepEquals, []string{first, second})
}

// The consolidation probe asks for no amount: a vault holding many UTXOs worth
// less than 0.01 coin in total must still consolidate (THORNode f79a1b781).
func (s *BitcoinSignerSuite) TestConsolidationProbeAcceptsDust(c *C) {
	var unspent []testUnspent
	for i := 0; i < 16; i++ {
		unspent = append(unspent, testUnspent{
			TxID: fmt.Sprintf("%064x", i+1), ScriptPubKey: testScriptPubKey, Amount: 0.0005, Confirmations: 10,
		})
	}
	defer useSelectionDaemon(c, s.client, unspent, nil)()

	// the old probe amount
	_, err := s.client.getUtxoToSpend(types2.GetRandomPubKey(), btcutil.SatoshiPerBitcoin/100, 0)
	c.Assert(err, ErrorMatches, "insufficient available UTXOs.*")

	utxos, err := s.client.getUtxoToSpend(types2.GetRandomPubKey(), 0, 0)
	c.Assert(err, IsNil)
	c.Assert(int64(len(utxos)), Equals, min(s.client.getMaximumUtxosToSpend(), int64(len(unspent))))
}

// Balances are summed in satoshis. Summing these RPC amounts as float64 gives one
// satoshi more than the outputs hold (THORNode 44cefa21d).
func (s *BitcoinSignerSuite) TestGetAccountSumsSatoshis(c *C) {
	defer useSelectionDaemon(c, s.client, []testUnspent{
		{TxID: strings.Repeat("a", 64), ScriptPubKey: testScriptPubKey, Amount: 23815757.93555267, Confirmations: 10},
		{TxID: strings.Repeat("b", 64), ScriptPubKey: testScriptPubKey, Amount: 11420.2327, Confirmations: 10},
	}, nil)()

	acct, err := s.client.GetAccount(types2.GetRandomPubKey(), nil)
	c.Assert(err, IsNil)
	c.Assert(acct.Coins.GetCoin(common.BTCAsset).Amount.Uint64(), Equals, uint64(2382717816825267))
}

// buildTx keeps the cause when it cannot list the vault's UTXOs (THORNode
// 66cdfdf7c): the bare "fail to get unspent UTXO" hid the daemon error.
func (s *BitcoinSignerSuite) TestBuildTxWrapsUtxoListingError(c *C) {
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var r struct {
			ID json.RawMessage `json:"id"`
		}
		c.Assert(json.NewDecoder(req.Body).Decode(&r), IsNil)
		_, _ = fmt.Fprintf(rw, `{"result":null,"error":{"code":-28,"message":"daemon warming up"},"id":%s}`, r.ID)
	}))
	defer server.Close()
	rpc, err := rpcclient.New(&rpcclient.ConnConfig{
		Host:         strings.TrimPrefix(server.URL, "http://"),
		User:         "user",
		Pass:         "pass",
		DisableTLS:   true,
		HTTPPostMode: true,
	}, nil)
	c.Assert(err, IsNil)
	defer rpc.Shutdown()
	previous := s.client.client
	s.client.client = rpc
	defer func() { s.client.client = previous }()

	_, _, err = s.client.buildTx(s.tssTxOut(c), nil)
	c.Assert(err, NotNil)
	c.Assert(err, ErrorMatches, "fail to get unspent UTXO: .*daemon warming up.*")
}
