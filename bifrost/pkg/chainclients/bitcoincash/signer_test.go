package bitcoincash

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"

	"github.com/btcsuite/btcd/btcjson"
	"github.com/gcash/bchd/bchec"
	"github.com/gcash/bchd/chaincfg/chainhash"
	"github.com/gcash/bchd/wire"
	"github.com/gcash/bchutil"
	"github.com/hashicorp/go-multierror"
	"github.com/prometheus/client_golang/prometheus/testutil"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/blame"
	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	txscript "gitlab.com/mayachain/mayanode/bifrost/txscript/bchd-txscript"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	ttypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func ttypesRandomPubKey() common.PubKey {
	return ttypes.GetRandomPubKey()
}

func deserialize(c *C, raw []byte) *wire.MsgTx {
	c.Assert(len(raw) > 0, Equals, true)
	tx := wire.NewMsgTx(wire.TxVersion)
	c.Assert(tx.Deserialize(bytes.NewReader(raw)), IsNil)
	return tx
}

// verifyAll runs the script engine on every input of a signed transaction.
func (s *BCHSuite) verifyAll(c *C, tx *wire.MsgTx, amounts map[string]int64) {
	for idx, in := range tx.TxIn {
		amt, ok := amounts[in.PreviousOutPoint.Hash.String()]
		c.Assert(ok, Equals, true)
		engine, err := txscript.NewEngine(s.vaultScript, tx, idx, txscript.StandardVerifyFlags, nil, nil, amt)
		c.Assert(err, IsNil)
		c.Check(engine.Execute(), IsNil)
	}
}

func (s *BCHSuite) utxoAmounts() map[string]int64 {
	out := map[string]int64{}
	for _, u := range s.node.unspent {
		amt, _ := toSats(u.Amount)
		out[u.TxID] = int64(amt)
	}
	return out
}

// Signatures carry SIGHASH_ALL|SIGHASH_FORKID and verify under the standard
// Bitcoin Cash flags; the observation matches the transaction.
func (s *BCHSuite) TestSignTxForkID(c *C) {
	s.vaultUTXO(1, 10, false)
	s.vaultUTXO(0.5, 5, false)
	_, _, userAddr := s.newUser(c)
	item := s.outbound(userAddr, 120_000_000, "")
	raw, checkpoint, obs, err := s.client.SignTx(item, 1)
	c.Assert(err, IsNil)
	c.Check(checkpoint, IsNil)
	tx := deserialize(c, raw)
	c.Assert(len(tx.TxIn), Equals, 2)
	for _, in := range tx.TxIn {
		pushes, pushErr := txscript.PushedData(in.SignatureScript)
		c.Assert(pushErr, IsNil)
		c.Assert(len(pushes), Equals, 2)
		sig := pushes[0]
		c.Check(sig[len(sig)-1], Equals, byte(txscript.SigHashAll|txscript.SigHashForkID))
		c.Check(bytes.Equal(pushes[1], s.vaultKey.PubKey().SerializeCompressed()), Equals, true)
	}
	s.verifyAll(c, tx, s.utxoAmounts())

	// payment, change, memo
	c.Assert(len(tx.TxOut), Equals, 3)
	c.Check(tx.TxOut[0].Value, Equals, int64(120_000_000))
	c.Check(bytes.Equal(tx.TxOut[1].PkScript, s.vaultScript), Equals, true)
	c.Check(tx.TxOut[2].Value, Equals, int64(0))

	c.Assert(obs, NotNil)
	c.Check(obs.Tx, Equals, tx.TxHash().String())
	c.Check(obs.Sender, Equals, s.vaultAddr)
	c.Check(obs.To, Equals, userAddr)
	c.Check(obs.Coins[0].Amount.Uint64(), Equals, uint64(120_000_000))
	fee := int64(150_000_000) - tx.TxOut[0].Value - tx.TxOut[1].Value
	c.Check(obs.Gas[0].Amount.Uint64(), Equals, uint64(fee))

	// broadcast
	txid, err := s.client.BroadcastTx(item, raw)
	c.Assert(err, IsNil)
	c.Check(txid, Equals, tx.TxHash().String())
	c.Check(len(s.node.sent), Equals, 1)
	// allowhighfees: the node's absolute -maxtxfee must not reject the outbound
	c.Check(s.node.sentAllowHighFees, DeepEquals, []string{"true"})
	c.Check(s.client.signerCacheManager.HasSigned(item.CacheHash()), Equals, true)

	// a signature without FORKID does not verify
	bad := tx.Copy()
	pushes, _ := txscript.PushedData(bad.TxIn[0].SignatureScript)
	sig := append([]byte{}, pushes[0]...)
	sig[len(sig)-1] = byte(txscript.SigHashAll)
	bad.TxIn[0].SignatureScript, _ = txscript.NewScriptBuilder().AddData(sig).AddData(pushes[1]).Script()
	engine, err := txscript.NewEngine(s.vaultScript, bad, 0, txscript.StandardVerifyFlags, nil, nil, s.utxoAmounts()[bad.TxIn[0].PreviousOutPoint.Hash.String()])
	c.Assert(err, IsNil)
	c.Check(engine.Execute(), NotNil)
}

// The size estimate is an upper bound of the signed size, so the fee never
// falls below the gas rate (Bitcoin Cash Node rejects under 1 sat/byte).
func (s *BCHSuite) TestEstimateTxSizeUpperBound(c *C) {
	_, userScript, userAddr := s.newUser(c)
	p2shAddr, err := bchutil.NewAddressScriptHash([]byte{txscript.OP_TRUE}, s.client.getChainCfg())
	c.Assert(err, IsNil)
	for _, inputs := range []int{1, 2, 5, 10} {
		for _, memo := range []string{"OUT:" + strings.Repeat("C", 64), outMemo(220)} {
			for _, to := range []string{userAddr, p2shAddr.EncodeAddress()} {
				s.node.unspent = nil
				for i := 0; i < inputs; i++ {
					s.vaultUTXO(0.1, int64(10+i), false)
				}
				s.client.signerCacheManager = mustNewSignerCache(c, s)
				item := s.outbound(to, uint64(inputs)*10_000_000-200_000, memo)
				item.MaxGas = common.Gas{common.NewCoin(common.BCHAsset, cosmos.NewUint(1_000_000))}
				item.GasRate = 1
				raw, _, _, err := s.client.SignTx(item, 1)
				c.Assert(err, IsNil, Commentf("inputs %d memo %d", inputs, len(memo)))
				tx := deserialize(c, raw)
				c.Assert(len(tx.TxIn), Equals, inputs)
				outScript, _ := txscript.PayToAddrScript(mustDecode(c, s, to))
				estimate := s.client.estimateTxSize(memo, inputs, outScript)
				size := int64(tx.SerializeSize())
				comment := Commentf("inputs %d memo %d to %s: size %d estimate %d", inputs, len(memo), to, size, estimate)
				c.Check(size <= estimate, Equals, true, comment)
				// within the change output and one byte per input of the real size
				c.Check(estimate-size <= int64(p2pkhOutputSize+inputs), Equals, true, comment)
				var in int64
				for _, u := range s.node.unspent {
					amt, _ := toSats(u.Amount)
					in += int64(amt)
				}
				var out int64
				for _, o := range tx.TxOut {
					out += o.Value
				}
				c.Check(in-out >= size, Equals, true, comment) // >= 1 sat per byte
			}
		}
	}
	_ = userScript
}

// consensusMaxGas returns the MaxGas and gas rate MAYAChain gives an outbound
// when the network fee posted is rate (GasMgrVCUR.GetGasDetails: the rate times
// 3/2 in integer maths, times the posted transaction size).
func consensusMaxGas(rate uint64) (common.Gas, int64) {
	gasRate := rate * 3 / 2
	return common.Gas{common.NewCoin(common.BCHAsset, cosmos.NewUint(gasRate*EstimateAverageTxSize))}, int64(gasRate)
}

// signedFee returns the fee and the serialized size of a signed outbound.
func (s *BCHSuite) signedFee(c *C, tx *wire.MsgTx) (int64, int64) {
	var in int64
	for _, u := range s.node.unspent {
		amt, _ := toSats(u.Amount)
		in += int64(amt)
	}
	var out int64
	for _, o := range tx.TxOut {
		out += o.Value
	}
	return in - out, int64(tx.SerializeSize())
}

// With the lowest fee rate the client posts (a block averaging 1 sat/byte),
// the MaxGas consensus derives from it still pays the 1 sat/byte relay minimum
// for a ten-input outbound with change and a memo (about 1630 to 1790 bytes,
// above the 1500 bytes the fee is posted for).
func (s *BCHSuite) TestFeeAtConsensusMaxGas(c *C) {
	_, _, userAddr := s.newUser(c)
	posted := s.client.networkFeeRate(1)
	maxGas, gasRate := consensusMaxGas(posted)
	for _, memo := range []string{"OUT:" + strings.Repeat("C", 64), outMemo(220)} {
		s.node.unspent = nil
		for i := 0; i < 10; i++ {
			s.vaultUTXO(0.1, int64(10+i), false)
		}
		s.client.signerCacheManager = mustNewSignerCache(c, s)
		item := s.outbound(userAddr, 50_000_000, memo)
		item.MaxGas = maxGas
		item.GasRate = gasRate
		raw, _, _, err := s.client.SignTx(item, 1)
		c.Assert(err, IsNil)
		tx := deserialize(c, raw)
		c.Assert(tx.TxIn, HasLen, 10)
		fee, size := s.signedFee(c, tx)
		c.Check(fee >= size, Equals, true, Commentf("posted %d memo %d: fee %d size %d max gas %s", posted, len(memo), fee, size, maxGas))
	}
}

// spentFee returns the fee and the serialized size of a signed outbound that
// spends some of the vault UTXOs.
func (s *BCHSuite) spentFee(tx *wire.MsgTx) (int64, int64) {
	amounts := s.utxoAmounts()
	var in int64
	for _, txIn := range tx.TxIn {
		in += amounts[txIn.PreviousOutPoint.Hash.String()]
	}
	for _, o := range tx.TxOut {
		in -= o.Value
	}
	return in, int64(tx.SerializeSize())
}

// Input selection keeps the tx within what the consensus MaxGas pays at the
// relay minimum, beyond ten inputs too: with MaxGas 4500 sats (posted rate 2)
// a P2PKH outbound with change fits 29 inputs with an OUT memo, 28 with a
// 220-byte memo. A payment the oldest UTXOs cannot cover within that count
// takes the largest UTXOs, and one no selection can pay is an error, never a
// tx below the relay fee.
func (s *BCHSuite) TestInputsFitConsensusMaxGas(c *C) {
	_, _, userAddr := s.newUser(c)
	posted := s.client.networkFeeRate(1)
	maxGas, gasRate := consensusMaxGas(posted)
	sign := func(amount uint64, memo string) (*wire.MsgTx, error) {
		s.client.signerCacheManager = mustNewSignerCache(c, s)
		item := s.outbound(userAddr, amount, memo)
		item.MaxGas = maxGas
		item.GasRate = gasRate
		raw, _, _, err := s.client.SignTx(item, 1)
		if err != nil {
			return nil, err
		}
		return deserialize(c, raw), nil
	}
	for _, tc := range []struct {
		memo string
		fits int
	}{{"OUT:" + strings.Repeat("C", 64), 29}, {outMemo(220), 28}} {
		memo := tc.memo
		// up to the budget: as many small UTXOs as the payment needs
		for _, inputs := range []int{20, tc.fits} {
			s.node.unspent = nil
			for i := 0; i < inputs; i++ {
				s.vaultUTXO(0.01, int64(100+i), false)
			}
			tx, err := sign(uint64(inputs)*1_000_000-500_000, memo)
			c.Assert(err, IsNil, Commentf("inputs %d memo %d", inputs, len(memo)))
			c.Check(tx.TxIn, HasLen, inputs)
			fee, size := s.spentFee(tx)
			c.Check(fee >= size, Equals, true, Commentf("inputs %d memo %d: fee %d size %d", inputs, len(memo), fee, size))
		}

		// one input more than the budget needed (30 inputs, about 4585
		// bytes, with an OUT memo): no tx within MaxGas pays the relay fee
		s.node.unspent = nil
		for i := 0; i <= tc.fits; i++ {
			s.vaultUTXO(0.01, int64(100+i), false)
		}
		tx, err := sign(uint64(tc.fits)*1_000_000+500_000, memo)
		if err == nil {
			fee, size := s.spentFee(tx)
			c.Errorf("memo %d: %d inputs signed, fee %d size %d max gas %s", len(memo), len(tx.TxIn), fee, size, maxGas)
		}

		// the oldest small UTXOs cannot pay it within the budget: the two
		// large young ones do
		large := []unspentResult{s.vaultUTXO(0.5, 2, false), s.vaultUTXO(0.5, 1, false)}
		tx, err = sign(60_000_000, memo)
		c.Assert(err, IsNil, Commentf("memo %d", len(memo)))
		fee, size := s.spentFee(tx)
		c.Check(fee >= size, Equals, true, Commentf("memo %d: %d inputs, fee %d size %d", len(memo), len(tx.TxIn), fee, size))
		c.Check(len(tx.TxIn) <= tc.fits, Equals, true, Commentf("memo %d: %d inputs", len(memo), len(tx.TxIn)))
		spent := map[string]bool{}
		for _, in := range tx.TxIn {
			spent[in.PreviousOutPoint.Hash.String()] = true
		}
		c.Check(spent[large[0].TxID] && spent[large[1].TxID], Equals, true)
		s.verifyAll(c, tx, s.utxoAmounts())
	}
}

// The relay floor is the node's relayfee (per kB) for the size of the tx, not
// the relayfee as an absolute amount.
func (s *BCHSuite) TestRelayFeeFloorBySize(c *C) {
	_, _, userAddr := s.newUser(c)
	s.node.relayFee = 0.00002 // 2000 sats per kB
	s.client.updateNetworkInfo()
	for i := 0; i < 10; i++ {
		s.vaultUTXO(0.1, int64(10+i), false)
	}
	item := s.outbound(userAddr, 50_000_000, "")
	item.MaxGas = common.Gas{common.NewCoin(common.BCHAsset, cosmos.NewUint(1_000_000))}
	item.GasRate = 1
	raw, _, _, err := s.client.SignTx(item, 1)
	c.Assert(err, IsNil)
	fee, size := s.signedFee(c, deserialize(c, raw))
	c.Check(fee >= (size*2000+999)/1000, Equals, true, Commentf("fee %d size %d", fee, size))
}

// outMemo returns an OUT: memo of n bytes, with a suffix after the hash.
func outMemo(n int) string {
	base := "OUT:" + strings.Repeat("D", 64) + "|"
	return base + strings.Repeat("s", n-len(base))
}

func mustDecode(c *C, s *BCHSuite, addr string) bchutil.Address {
	a, err := bchutil.DecodeAddress(addr, s.client.getChainCfg())
	c.Assert(err, IsNil)
	return a
}

// Change below the 546 sat relay dust limit is left to the fee instead of
// making the transaction non-standard.
func (s *BCHSuite) TestSubDustChangeFolded(c *C) {
	_, _, userAddr := s.newUser(c)
	s.vaultUTXO(0.1, 10, false)
	item := s.outbound(userAddr, 0, "")
	size := s.client.estimateTxSize(item.Memo, 1, mustScript(c, s, userAddr))
	fee := uint64(size) * 2 // GasRate 2
	if relay := s.client.relayFeeSats(size); fee < relay {
		fee = relay
	}

	for _, tc := range []struct {
		change     uint64
		withChange bool
	}{{545, false}, {546, true}, {1, false}} {
		s.client.signerCacheManager = mustNewSignerCache(c, s)
		item.Coins = common.Coins{common.NewCoin(common.BCHAsset, cosmos.NewUint(10_000_000-fee-tc.change))}
		raw, _, obs, err := s.client.SignTx(item, 1)
		c.Assert(err, IsNil)
		tx := deserialize(c, raw)
		hasChange := false
		for _, o := range tx.TxOut {
			if bytes.Equal(o.PkScript, s.vaultScript) {
				hasChange = true
				c.Check(o.Value >= dustOutputSats, Equals, true)
			}
		}
		c.Check(hasChange, Equals, tc.withChange, Commentf("change %d", tc.change))
		expectedGas := fee
		if !tc.withChange {
			expectedGas += tc.change
		}
		c.Check(obs.Gas[0].Amount.Uint64(), Equals, expectedGas)
	}
}

func mustScript(c *C, s *BCHSuite, addr string) []byte {
	script, err := txscript.PayToAddrScript(mustDecode(c, s, addr))
	c.Assert(err, IsNil)
	return script
}

// A 220-byte memo fits one standard OP_RETURN (223 script bytes); 221 does not.
func (s *BCHSuite) TestMemoLimit(c *C) {
	_, _, userAddr := s.newUser(c)
	s.vaultUTXO(1, 10, false)
	memo := outMemo(220)
	c.Assert(len(memo), Equals, 220)
	c.Check(common.BCHChain.MaxMemoLength(common.NoAddress), Equals, len(memo))
	raw, _, _, err := s.client.SignTx(s.outbound(userAddr, 10_000_000, memo), 1)
	c.Assert(err, IsNil)
	tx := deserialize(c, raw)
	var nullData [][]byte
	for _, o := range tx.TxOut {
		if txscript.GetScriptClass(o.PkScript) == txscript.NullDataTy {
			nullData = append(nullData, o.PkScript)
		}
	}
	c.Assert(len(nullData), Equals, 1)
	c.Check(len(nullData[0]), Equals, 223)
	c.Check(nullData[0][1], Equals, byte(txscript.OP_PUSHDATA1))
	c.Check(int64(len(nullData[0])+outputValueSize), Equals, nullDataOutputSize(memo))

	s.client.signerCacheManager = mustNewSignerCache(c, s)
	_, _, _, err = s.client.SignTx(s.outbound(userAddr, 10_000_000, memo+"E"), 1)
	c.Assert(err, NotNil)
}

// Only a CashAddr of this network is ever paid.
func (s *BCHSuite) TestSignTxRejectsNonCashAddr(c *C) {
	s.vaultUTXO(1, 10, false)
	userKey, _, userAddr := s.newUser(c)
	legacy, err := bchutil.NewLegacyAddressPubKeyHash(bchutil.Hash160(userKey.PubKey().SerializeCompressed()), s.client.getChainCfg())
	c.Assert(err, IsNil)
	otherNet := "qzfuujzhpd2ugtp2lqt2a2aqdnlwzgj04cswjhml4x" // mainnet
	if common.CurrentChainNetwork == common.MainNet || common.CurrentChainNetwork == common.StageNet {
		otherNet = "qzfuujzhpd2ugtp2lqt2a2aqdnlwzgj04cwqq36m3u" // regtest
	}
	for _, to := range []string{
		legacy.EncodeAddress(),
		"bitcoincash:" + userAddr,
		strings.ToUpper(userAddr[:5]) + userAddr[5:],
		hex.EncodeToString(userKey.PubKey().SerializeCompressed()),
		otherNet,
		"bc1qj08ys4ct2hzzc2hcz6h2hgrvlmsjynawlht528",
	} {
		raw, _, _, signErr := s.client.SignTx(s.outbound(to, 10_000_000, ""), 1)
		c.Check(signErr, NotNil, Commentf("%s", to))
		c.Check(raw, IsNil)
	}
	c.Check(len(s.node.sent), Equals, 0)

	// upper case CashAddr is the same address
	raw, _, _, err := s.client.SignTx(s.outbound(strings.ToUpper(userAddr), 10_000_000, ""), 1)
	c.Assert(err, IsNil)
	c.Check(len(raw) > 0, Equals, true)

	// wrong chain
	item := s.outbound(userAddr, 10_000_000, "")
	item.Chain = common.BTCChain
	_, _, _, err = s.client.SignTx(item, 1)
	c.Check(err, NotNil)
}

func (s *BCHSuite) TestSignTxSkipsSignedAndEmpty(c *C) {
	s.vaultUTXO(1, 10, false)
	_, _, userAddr := s.newUser(c)
	item := s.outbound(userAddr, 10_000_000, "")
	item.Coins = nil
	raw, _, _, err := s.client.SignTx(item, 1)
	c.Check(err, IsNil)
	c.Check(raw, IsNil)

	item = s.outbound(userAddr, 10_000_000, "")
	c.Assert(s.client.signerCacheManager.SetSigned(item.CacheHash(), item.CacheVault(common.BCHChain), "abc"), IsNil)
	raw, _, _, err = s.client.SignTx(item, 1)
	c.Check(err, IsNil)
	c.Check(raw, IsNil)
}

// A checkpoint whose inputs were spent meanwhile is not signed again.
func (s *BCHSuite) TestCheckpointSpentVins(c *C) {
	s.vaultUTXO(1, 10, false)
	_, _, userAddr := s.newUser(c)
	item := s.outbound(userAddr, 10_000_000, "")
	redeemTx, amounts, err := s.client.buildTx(item, s.vaultScript)
	c.Assert(err, IsNil)
	var buf bytes.Buffer
	c.Assert(redeemTx.Serialize(&buf), IsNil)
	item.Checkpoint = mustJSON(c, map[string]interface{}{"unsigned_tx": buf.Bytes(), "individual_amounts": amounts})

	raw, _, _, err := s.client.SignTx(item, 1)
	c.Assert(err, IsNil)
	c.Check(len(raw) > 0, Equals, true)

	s.client.signerCacheManager = mustNewSignerCache(c, s)
	s.node.unspent = nil
	raw, _, _, err = s.client.SignTx(item, 1)
	c.Assert(err, IsNil)
	c.Check(raw, IsNil)
}

func (s *BCHSuite) TestBroadcastAlreadyKnown(c *C) {
	s.vaultUTXO(1, 10, false)
	_, _, userAddr := s.newUser(c)
	item := s.outbound(userAddr, 10_000_000, "")
	raw, _, _, err := s.client.SignTx(item, 1)
	c.Assert(err, IsNil)
	tx := deserialize(c, raw)

	s.node.sendErr = btcjson.NewRPCError(btcjson.ErrRPCTxAlreadyInChain, "transaction already in block chain")
	txid, err := s.client.BroadcastTx(item, raw)
	c.Assert(err, IsNil)
	c.Check(txid, Equals, tx.TxHash().String())

	s.node.sendErr = btcjson.NewRPCError(btcjson.ErrRPCVerifyRejected, "txn-already-in-mempool")
	_, err = s.client.BroadcastTx(item, raw)
	c.Assert(err, IsNil)

	s.node.sendErr = btcjson.NewRPCError(btcjson.ErrRPCVerifyRejected, "min relay fee not met")
	_, err = s.client.BroadcastTx(item, raw)
	c.Assert(err, NotNil)
}

// NULLFAIL (a signature over the wrong data) is an error, never a success.
func (s *BCHSuite) TestVerifySignedInputNullFailIsError(c *C) {
	s.vaultUTXO(1, 10, false)
	_, _, userAddr := s.newUser(c)
	item := s.outbound(userAddr, 10_000_000, "")
	raw, _, _, err := s.client.SignTx(item, 1)
	c.Assert(err, IsNil)
	tx := deserialize(c, raw)
	amount := s.utxoAmounts()[tx.TxIn[0].PreviousOutPoint.Hash.String()]
	c.Assert(s.client.verifySignedInput(tx, 0, amount, s.vaultScript), IsNil)
	// the FORKID sighash commits to the amount
	c.Check(s.client.verifySignedInput(tx, 0, amount+1, s.vaultScript), NotNil)
	tx.TxOut[0].Value--
	err = s.client.verifySignedInput(tx, 0, amount, s.vaultScript)
	c.Assert(err, NotNil)
	c.Check(txscript.IsErrorCode(errors.Unwrap(err), txscript.ErrNullFail), Equals, true, Commentf("%v", err))
}

// fakeKeyManager signs like TSS: R||S, and can return a wrong or high-S
// signature, or fail every call after okCalls successful ones with err.
type fakeKeyManager struct {
	tss.ThorchainKeyManager
	mu      sync.Mutex
	key     *bchec.PrivateKey
	wrong   bool
	highS   bool
	signed  int
	err     error
	okCalls int
	intents []tss.SigningIntent
}

func (k *fakeKeyManager) RemoteSign(msg []byte, _ common.SigningAlgo, _ string, intent tss.SigningIntent) ([]byte, []byte, error) {
	k.mu.Lock()
	k.signed++
	call := k.signed
	k.intents = append(k.intents, intent)
	k.mu.Unlock()
	if k.err != nil && call > k.okCalls {
		return nil, nil, fmt.Errorf("fail to tss sign: %w", k.err)
	}
	if k.wrong {
		msg = chainhash.DoubleHashB(msg)
	}
	sig, err := k.key.SignECDSA(msg)
	if err != nil {
		return nil, nil, err
	}
	sValue := new(big.Int).Set(sig.S)
	if k.highS {
		sValue.Sub(bchec.S256().N, sValue)
	}
	out := make([]byte, 64)
	sig.R.FillBytes(out[:32])
	sValue.FillBytes(out[32:])
	return out, nil, nil
}

func pubKeyOf(c *C, key *bchec.PrivateKey) common.PubKey {
	pk, err := GetBech32AccountPubKey(key)
	c.Assert(err, IsNil)
	return pk
}

// The TSS signable verifies every signature; a wrong one is an error. A valid
// high-S signature is serialized low-S and passes the engine (LOW_S).
func (s *BCHSuite) TestTssSignable(c *C) {
	key, err := bchec.NewPrivateKey(bchec.S256())
	c.Assert(err, IsNil)
	vault := pubKeyOf(c, key)
	km := &fakeKeyManager{key: key}
	signable, err := NewTssSignable(vault, km, tss.SigningIntent{})
	c.Assert(err, IsNil)
	c.Check(bytes.Equal(signable.GetPubKey().SerializeCompressed(), key.PubKey().SerializeCompressed()), Equals, true)
	msg := chainhash.DoubleHashB([]byte("message"))
	sig, err := signable.SignECDSA(msg)
	c.Assert(err, IsNil)
	c.Check(sig.Verify(msg, key.PubKey()), Equals, true)

	km.wrong = true
	_, err = signable.SignECDSA(msg)
	c.Check(err, NotNil)
	km.wrong = false

	_, err = signable.SignSchnorr(msg)
	c.Check(err, NotNil)

	// high-S from TSS: the scriptSig carries low-S and the engine accepts it
	km.highS = true
	addr, err := bchutil.NewAddressPubKeyHash(bchutil.Hash160(key.PubKey().SerializeCompressed()), s.client.getChainCfg())
	c.Assert(err, IsNil)
	script, err := txscript.PayToAddrScript(addr)
	c.Assert(err, IsNil)
	tx := wire.NewMsgTx(wire.TxVersion)
	prev := chainhash.DoubleHashH([]byte("prev"))
	tx.AddTxIn(wire.NewTxIn(wire.NewOutPoint(&prev, 0), nil))
	tx.AddTxOut(wire.NewTxOut(90_000, script))
	sigScript, err := s.client.signUTXO(tx, signable, 100_000, script, 0)
	c.Assert(err, IsNil)
	tx.TxIn[0].SignatureScript = sigScript
	c.Check(s.client.verifySignedInput(tx, 0, 100_000, script), IsNil)
}

// Consolidation honours HALTSIGNING and never spends token UTXOs.
func (s *BCHSuite) TestConsolidate(c *C) {
	s.bridge.asgards = ttypes.Vaults{ttypes.NewVault(1, ttypes.VaultStatus_ActiveVault, ttypes.VaultType_AsgardVault, s.vault, []string{"BCH"}, nil)}
	s.bridge.asgards[0].Membership = []string{s.vault.String()}
	token := s.vaultUTXO(1, 100, true)
	for i := 0; i < maxUTXOsToSpend; i++ {
		s.vaultUTXO(0.01, int64(10+i), false)
	}

	for _, key := range []string{"HALTSIGNING", "HALTSIGNINGBCH"} {
		s.bridge.mimir = map[string]int64{key: 1}
		s.bridge.statusCalls = 0
		s.client.wg.Add(1)
		s.client.consolidateUTXOs()
		c.Check(s.bridge.statusCalls, Equals, 0, Commentf("%s", key))
		c.Check(len(s.node.sent), Equals, 0)
	}

	s.bridge.mimir = map[string]int64{}
	s.client.wg.Add(1)
	s.client.consolidateUTXOs()
	c.Assert(len(s.node.sent), Equals, 1)
	raw, err := hex.DecodeString(s.node.sent[0])
	c.Assert(err, IsNil)
	tx := deserialize(c, raw)
	c.Check(len(tx.TxIn), Equals, maxUTXOsToSpend)
	for _, in := range tx.TxIn {
		c.Check(in.PreviousOutPoint.Hash.String(), Not(Equals), token.TxID)
	}
	c.Assert(len(tx.TxOut), Equals, 2) // to self, memo
	c.Check(bytes.Equal(tx.TxOut[0].PkScript, s.vaultScript), Equals, true)
	s.verifyAll(c, tx, s.utxoAmounts())
}

// When the keysign party never forms for any input, no signing round ran: the
// unsigned tx is discarded so the next attempt rebuilds it (THORNode
// c69669e840). Once a round may have run, or when the tx came from a
// checkpoint, the checkpoint is kept.
func (s *BCHSuite) TestSignTxDiscardsCheckpointWhenPartyNeverFormed(c *C) {
	counter := s.client.m.GetCounterVec(metrics.SignerError).WithLabelValues(metricKeysignPartyNotFormed, "BCH")
	tssKey, err := bchec.NewPrivateKey(bchec.S256())
	c.Assert(err, IsNil)
	km := &fakeKeyManager{key: tssKey}
	s.client.ksWrapper.tssKeyManager = km
	vault := pubKeyOf(c, tssKey)
	s.vaultUTXO(0.5, 10, false)
	s.vaultUTXO(0.5, 9, false)
	_, _, userAddr := s.newUser(c)
	item := s.outbound(userAddr, 60_000_000, "")
	item.VaultPubKey = vault

	joinFail := tss.NewKeysignError(ttypes.Blame{FailReason: blame.TssSyncFail, BlameNodes: []ttypes.Node{{Pubkey: s.vault.String()}}})
	inRound := tss.NewKeysignError(ttypes.Blame{FailReason: blame.TssTimeout, Round: tssMessages.KEYSIGN2Unicast, BlameNodes: []ttypes.Node{{Pubkey: s.vault.String()}}})

	for _, tc := range []struct {
		name           string
		err            error
		okCalls        int
		fromCheckpoint bool
		keep           bool
	}{
		{"party never formed", joinFail, 0, false, false},
		{"party never formed, tx from checkpoint", joinFail, 0, true, true},
		{"failed in a round", inRound, 0, false, true},
		{"one input signed", joinFail, 1, false, true},
		{"not a keysign error", errors.New("boom"), 0, false, true},
	} {
		before := testutil.ToFloat64(counter)
		km.mu.Lock()
		km.err, km.okCalls, km.signed = tc.err, tc.okCalls, 0
		km.mu.Unlock()
		in := item
		if tc.fromCheckpoint {
			redeemTx, amounts, err := s.client.buildTx(item, mustScript(c, s, s.client.GetAddress(vault)))
			c.Assert(err, IsNil)
			var buf bytes.Buffer
			c.Assert(redeemTx.Serialize(&buf), IsNil)
			in.Checkpoint = mustJSON(c, map[string]interface{}{"unsigned_tx": buf.Bytes(), "individual_amounts": amounts})
		}
		raw, checkpoint, obs, err := s.client.SignTx(in, 1)
		c.Assert(err, NotNil, Commentf(tc.name))
		c.Check(raw, IsNil, Commentf(tc.name))
		c.Check(obs, IsNil, Commentf(tc.name))
		c.Check(km.signed, Equals, 2, Commentf(tc.name))
		c.Check(checkpoint != nil, Equals, tc.keep, Commentf(tc.name))
		if tc.keep {
			c.Check(testutil.ToFloat64(counter), Equals, before, Commentf(tc.name))
		} else {
			c.Check(testutil.ToFloat64(counter), Equals, before+1, Commentf(tc.name))
		}
	}
}

func (s *BCHSuite) TestAllJoinPartyFailures(c *C) {
	joinFail := fmt.Errorf("wrapped: %w", tss.NewKeysignError(ttypes.Blame{FailReason: blame.TssSyncFail}))
	inRound := tss.NewKeysignError(ttypes.Blame{FailReason: blame.TssSyncFail, Round: tssMessages.KEYSIGN2Unicast})
	both := multierror.Append(nil, joinFail, joinFail)
	c.Check(allJoinPartyFailures(both, 2), Equals, true)
	c.Check(allJoinPartyFailures(both, 3), Equals, false) // one input did not fail
	c.Check(allJoinPartyFailures(both, 0), Equals, false)
	c.Check(allJoinPartyFailures(multierror.Append(nil, joinFail, inRound), 2), Equals, false)
	c.Check(allJoinPartyFailures(joinFail, 1), Equals, false) // not a multierror
	c.Check(allJoinPartyFailures(nil, 1), Equals, false)
}
