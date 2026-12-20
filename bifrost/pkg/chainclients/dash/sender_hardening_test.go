package dash

import (
	"encoding/json"

	"gitlab.com/mayachain/dashd-go/btcjson"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

const (
	hardeningVictimAddr = "XtCRm5UTh6fzC2ekSKZv3xRc31VFp6rT3r"
	hardeningP2PKHHex   = "76a914f3b40cad194d48398755b45036421b1a645bbdcc88ac"
	hardeningP2PKHAddr  = "XdbTQvYZyWapEewYfYKp62X3utk8EWU7E5"
	hardeningPrevTxID   = "9d340b9f72976b1a85679e0b617d46a442ae654fc964eaeea4928e56841c94cb"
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
func (s *DashSuite) withHardeningPrevTx(c *C, vouts ...map[string]any) func() {
	return s.useDashRPCServer(c, func(method string, _ []json.RawMessage) any {
		c.Assert(method, Equals, "getrawtransaction")
		return map[string]any{"txid": hardeningPrevTxID, "hash": hardeningPrevTxID, "vin": []any{}, "vout": vouts}
	})
}

func hardeningSpending(vout uint32) *btcjson.TxRawResult {
	return &btcjson.TxRawResult{Vin: []btcjson.Vin{{Txid: hardeningPrevTxID, Vout: vout}}}
}

func (s *DashSuite) TestGetSenderAcceptsSingleSig(c *C) {
	defer s.withHardeningPrevTx(c, hardeningVout(0, 1, hardeningP2PKHHex, "pubkeyhash", hardeningP2PKHAddr))()

	sender, err := s.client.getSender(hardeningSpending(0))
	c.Assert(err, IsNil)
	c.Assert(sender, Equals, hardeningP2PKHAddr)
}

func (s *DashSuite) TestGetSenderRejectsBadPrevoutIndex(c *C) {
	defer s.withHardeningPrevTx(c,
		hardeningVout(1, 1, hardeningP2PKHHex, "pubkeyhash", hardeningVictimAddr), // index 0 claims n=1
		hardeningVout(1, 1, hardeningP2PKHHex, "pubkeyhash", hardeningP2PKHAddr),
	)()

	// out of range: must be an error, not a panic
	sender, err := s.client.getSender(hardeningSpending(2))
	c.Assert(err, ErrorMatches, "prevout index 2 out of range.*")
	c.Assert(sender, Equals, "")

	// the output at index 0 is not output 0: must not be attributed
	sender, err = s.client.getSender(hardeningSpending(0))
	c.Assert(err, ErrorMatches, "prevout index 0 does not match output n 1.*")
	c.Assert(sender, Equals, "")
}

func (s *DashSuite) TestGetGasRejectsBadPrevoutAndNegativeFee(c *C) {
	defer s.withHardeningPrevTx(c, hardeningVout(0, 1, hardeningP2PKHHex, "pubkeyhash", hardeningP2PKHAddr))()

	tx := hardeningSpending(1)
	tx.Vout = []btcjson.Vout{{Value: 0.5}}
	gas, err := s.client.getGas(tx)
	c.Assert(err, ErrorMatches, "prevout index 1 out of range.*")
	c.Assert(gas, HasLen, 0)

	// outputs above inputs would wrap to a huge uint64 fee
	tx = hardeningSpending(0)
	tx.Vout = []btcjson.Vout{{Value: 2}}
	gas, err = s.client.getGas(tx)
	c.Assert(err, ErrorMatches, "outputs .* exceed inputs .*")
	c.Assert(gas, HasLen, 0)

	tx.Vout = []btcjson.Vout{{Value: 0.9}}
	gas, err = s.client.getGas(tx)
	c.Assert(err, IsNil)
	c.Assert(gas.Equals(common.Gas{common.NewCoin(common.DASHAsset, cosmos.NewUint(10_000_000))}), Equals, true)
}
