package bitcoin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"github.com/btcsuite/btcd/btcjson"
	"github.com/btcsuite/btcd/rpcclient"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

const (
	// 1-of-2 bare multisig: OP_1 <victim> <attacker> OP_2 OP_CHECKMULTISIG
	bareMultisigHex = "51210281feb90c058c3436f8bc361930ae99fcfb530a699cdad141d7244bfcad521a1f21037953dbf08030f67352134992643d033417eaa6fcfb770c038f364ff40d76158852ae"
	victimAddr      = "mvyNaETJ2pPtMQZVXJwEZLBewxYrgVqqAA"
	attackerAddr    = "mhsEN3rSsVtJyzZoRNPd6ew148H51oeAuo"
	p2pkhHex        = "76a914f3b40cad194d48398755b45036421b1a645bbdcc88ac"
	p2pkhAddr       = "n3jYBjCzgGNydQwf83Hz6GBzGBhMkKfgL1"
	p2shHex         = "a914e51a3dd98ded55718ad2cf2ce7c8ff056394445787"
	p2shAddr        = "2NEAwAwa5dKP2ssU1HnWzcfQ7ZUtJcGy2A3"
	prevTxID        = "31f8699ce9028e9cd37f8a6d58a79e614a96e3fdd0f58be5fc36d2d95484716f"
)

func prevVout(n uint32, value float64, hexScript, scriptType string, addresses ...string) map[string]any {
	return map[string]any{
		"value": value,
		"n":     n,
		"scriptPubKey": map[string]any{
			"hex":       hexScript,
			"type":      scriptType,
			"addresses": addresses,
		},
	}
}

// withPrevTx answers every getrawtransaction with a funding tx holding vouts.
func (s *BitcoinSuite) withPrevTx(c *C, vouts ...map[string]any) func() {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var r struct {
			Method string `json:"method"`
			ID     any    `json:"id"`
		}
		c.Assert(json.NewDecoder(req.Body).Decode(&r), IsNil)
		c.Assert(r.Method, Equals, "getrawtransaction")
		result := map[string]any{"txid": prevTxID, "hash": prevTxID, "vin": []any{}, "vout": vouts}
		c.Assert(json.NewEncoder(rw).Encode(map[string]any{"result": result, "error": nil, "id": r.ID}), IsNil)
	}))
	rpc, err := rpcclient.New(&rpcclient.ConnConfig{
		Host:         srv.Listener.Addr().String(),
		User:         bob,
		Pass:         password,
		DisableTLS:   true,
		HTTPPostMode: true,
	}, nil)
	c.Assert(err, IsNil)
	orig := s.client.client
	s.client.client = rpc
	return func() {
		s.client.client = orig
		rpc.Shutdown()
		srv.Close()
	}
}

func spending(vout uint32) *btcjson.TxRawResult {
	return &btcjson.TxRawResult{Vin: []btcjson.Vin{{Txid: prevTxID, Vout: vout}}}
}

func (s *BitcoinSuite) TestGetSenderRejectsBareMultisig(c *C) {
	defer s.withPrevTx(c, prevVout(0, 1, bareMultisigHex, "multisig", victimAddr, attackerAddr))()

	sender, err := s.client.getSender(spending(0))
	c.Assert(err, ErrorMatches, "sender utxo must be single-sig")
	c.Assert(sender, Equals, "")
}

func (s *BitcoinSuite) TestGetSenderAcceptsSingleSigAndP2SH(c *C) {
	defer s.withPrevTx(c,
		prevVout(0, 1, p2pkhHex, "pubkeyhash", p2pkhAddr),
		prevVout(1, 1, p2shHex, "scripthash", p2shAddr),
	)()

	sender, err := s.client.getSender(spending(0))
	c.Assert(err, IsNil)
	c.Assert(sender, Equals, p2pkhAddr)

	sender, err = s.client.getSender(spending(1))
	c.Assert(err, IsNil)
	c.Assert(sender, Equals, p2shAddr)
}

func (s *BitcoinSuite) TestGetSenderRejectsBadPrevoutIndex(c *C) {
	defer s.withPrevTx(c,
		prevVout(1, 1, p2shHex, "scripthash", p2shAddr), // index 0 claims n=1
		prevVout(1, 1, p2pkhHex, "pubkeyhash", p2pkhAddr),
	)()

	// out of range: must be an error, not a panic
	sender, err := s.client.getSender(spending(2))
	c.Assert(err, ErrorMatches, "prevout index 2 out of range.*")
	c.Assert(sender, Equals, "")

	// the output at index 0 is not output 0: must not be attributed
	sender, err = s.client.getSender(spending(0))
	c.Assert(err, ErrorMatches, "prevout index 0 does not match output n 1.*")
	c.Assert(sender, Equals, "")
}

func (s *BitcoinSuite) TestGetGasRejectsBadPrevoutAndNegativeFee(c *C) {
	defer s.withPrevTx(c, prevVout(0, 1, p2pkhHex, "pubkeyhash", p2pkhAddr))()

	tx := spending(1)
	tx.Vout = []btcjson.Vout{{Value: 0.5}}
	gas, err := s.client.getGas(tx)
	c.Assert(err, ErrorMatches, "prevout index 1 out of range.*")
	c.Assert(gas, HasLen, 0)

	// outputs above inputs would wrap to a huge uint64 fee
	tx = spending(0)
	tx.Vout = []btcjson.Vout{{Value: 2}}
	gas, err = s.client.getGas(tx)
	c.Assert(err, ErrorMatches, "outputs .* exceed inputs .*")
	c.Assert(gas, HasLen, 0)

	tx.Vout = []btcjson.Vout{{Value: 0.9}}
	gas, err = s.client.getGas(tx)
	c.Assert(err, IsNil)
	c.Assert(gas.Equals(common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(10_000_000))}), Equals, true)
}
