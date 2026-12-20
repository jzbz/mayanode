package dash

import (
	"encoding/hex"

	"github.com/btcsuite/btcd/btcec"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"gitlab.com/mayachain/dashd-go/btcutil"
	"gitlab.com/mayachain/dashd-go/chaincfg/chainhash"
	dashtxscript "gitlab.com/mayachain/dashd-go/txscript"
	"gitlab.com/mayachain/dashd-go/wire"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	bifrosttxscript "gitlab.com/mayachain/mayanode/bifrost/txscript/txscript"
)

// A non-empty signature that fails CHECKSIG (NULLFAIL) used to be treated as a
// successfully signed input. It must be an error and be counted.
func (s *DashSuite) TestVerifySignedInputNullFailIsError(c *C) {
	keyBuf, err := hex.DecodeString("b404c5ec58116b5f0fe13464a92e46626fc5db130e418cbce98df86ffe9317c5")
	c.Assert(err, IsNil)
	key, _ := btcec.PrivKeyFromBytes(btcec.S256(), keyBuf)
	pubKey := key.PubKey().SerializeCompressed()
	sourceScript, err := dashtxscript.NewScriptBuilder().
		AddOp(dashtxscript.OP_DUP).AddOp(dashtxscript.OP_HASH160).
		AddData(btcutil.Hash160(pubKey)).
		AddOp(dashtxscript.OP_EQUALVERIFY).AddOp(dashtxscript.OP_CHECKSIG).
		Script()
	c.Assert(err, IsNil)

	const amount = int64(100_000)
	tx := wire.NewMsgTx(wire.TxVersion)
	tx.AddTxIn(wire.NewTxIn(&wire.OutPoint{Hash: chainhash.Hash{1}, Index: 0}, nil, nil))
	tx.AddTxOut(wire.NewTxOut(90_000, sourceScript))
	sig, err := RawTxInSignatureUsingSignable(tx, 0, sourceScript, dashtxscript.SigHashAll, bifrosttxscript.NewPrivateKeySignable(key))
	c.Assert(err, IsNil)
	tx.TxIn[0].SignatureScript, err = dashtxscript.NewScriptBuilder().AddData(sig).AddData(pubKey).Script()
	c.Assert(err, IsNil)
	c.Assert(s.client.verifySignedInput(tx, 0, amount, sourceScript), IsNil)

	counter := s.m.GetCounterVec(metrics.SignerError).WithLabelValues("script_verify_nullfail", "DASH")
	before := testutil.ToFloat64(counter)

	// the signature no longer commits to the tx, so CHECKSIG fails with a non-empty signature
	tx.TxOut[0].Value = 80_000
	err = s.client.verifySignedInput(tx, 0, amount, sourceScript)
	c.Assert(err, ErrorMatches, ".*signature not empty on failed checksig.*")
	c.Assert(testutil.ToFloat64(counter), Equals, before+1)
}
