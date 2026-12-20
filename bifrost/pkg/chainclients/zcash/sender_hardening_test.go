package zcash

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
)

const (
	// 1-of-2 bare multisig: OP_1 <victim> <attacker> OP_2 OP_CHECKMULTISIG
	hardeningBareMultisigHex = "51210390fe79d1719ab60369c9e710739aefb9d7db411733aa711b467b60232f47d81f2103a340c6b85f4a85c7d63c7c604237a94b388be547728b02ac9bd944c893afa55b52ae"
	hardeningP2PKHHex        = "76a91422db56f1d0f603ca56d85c2cb7b65d18c2802d1488ac"
	hardeningPrevTxID        = "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9"
)

func hardeningVout(n uint32, value float64, hexScript, scriptType string, addresses ...string) map[string]any {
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

// withHardeningPrevTx answers every getrawtransaction with a funding tx holding vouts.
func (s *ZcashSuite) withHardeningPrevTx(c *C, vouts ...map[string]any) func() {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		var r struct {
			Method string `json:"method"`
			ID     any    `json:"id"`
		}
		c.Assert(json.NewDecoder(req.Body).Decode(&r), IsNil)
		c.Assert(r.Method, Equals, "getrawtransaction")
		result := map[string]any{"txid": hardeningPrevTxID, "hash": hardeningPrevTxID, "vin": []any{}, "vout": vouts}
		rw.Header().Set("Content-Type", "application/json")
		c.Assert(json.NewEncoder(rw).Encode(map[string]any{"result": result, "error": nil, "id": r.ID}), IsNil)
	}))
	restore := s.withRPCClientFromServer(c, srv)
	// the funding tx id is shared with other tests: keep their cached prevouts
	// out of these tests and these out of theirs
	s.client.clearPrevoutCache()
	return func() {
		s.client.clearPrevoutCache()
		restore()
		srv.Close()
	}
}

func hardeningSpending(vout uint32) *rpc.TxVerbose {
	return &rpc.TxVerbose{Vin: []rpc.Vin{{Txid: hardeningPrevTxID, Vout: vout}}}
}

// zcashd lists every key of a bare multisig in "addresses"; the sender must not
// be taken from that list.
func (s *ZcashSuite) TestGetSenderRejectsBareMultisig(c *C) {
	defer s.withHardeningPrevTx(c, hardeningVout(0, 1, hardeningBareMultisigHex, "multisig",
		testSnapshotWallets[0].addr, testSnapshotWallets[1].addr))()

	sender, err := s.client.getSender(hardeningSpending(0))
	// A bare multisig input is structurally not a vault input: the ignore path
	// drops such a tx rather than retrying the block.
	c.Assert(err, ErrorMatches, ".*sender utxo must be single-sig")
	c.Assert(errors.Is(err, errSenderNotVault), Equals, true)
	c.Assert(sender, Equals, "")
}

func (s *ZcashSuite) TestGetSenderRejectsBadPrevoutIndex(c *C) {
	defer s.withHardeningPrevTx(c,
		hardeningVout(1, 1, hardeningP2PKHHex, "pubkeyhash", testSnapshotWallets[0].addr), // index 0 claims n=1
		hardeningVout(1, 1, hardeningP2PKHHex, "pubkeyhash", testSnapshotWallets[0].addr),
	)()

	// out of range: must be an error, not a panic
	sender, err := s.client.getSender(hardeningSpending(2))
	c.Assert(err, ErrorMatches, ".*prevout index 2 exceeds transaction output count 2")
	c.Assert(sender, Equals, "")

	// the output at index 0 is not output 0: must not be attributed
	sender, err = s.client.getSender(hardeningSpending(0))
	c.Assert(err, ErrorMatches, ".*prevout index 0 does not match output n 1.*")
	c.Assert(sender, Equals, "")
}

func (s *ZcashSuite) TestGetGasRejectsBadPrevoutIndex(c *C) {
	defer s.withHardeningPrevTx(c, hardeningVout(0, 1, hardeningP2PKHHex, "pubkeyhash", testSnapshotWallets[0].addr))()

	tx := hardeningSpending(1)
	tx.Vout = []rpc.Vout{{Value: 0.5}}
	gas, err := s.client.getGas(tx, s.testVersion(c))
	c.Assert(err, ErrorMatches, ".*prevout index 1 exceeds transaction output count 1")
	c.Assert(gas, HasLen, 0)
}
