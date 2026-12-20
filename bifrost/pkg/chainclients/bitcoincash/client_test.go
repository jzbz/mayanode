package bitcoincash

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/btcsuite/btcd/btcjson"
	"github.com/gcash/bchutil"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/syndtr/goleveldb/leveldb"
	. "gopkg.in/check.v1"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo/utxotest"
	txscript "gitlab.com/mayachain/mayanode/bifrost/txscript/bchd-txscript"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

func (s *BCHSuite) TestBasics(c *C) {
	c.Check(s.client.GetChain(), Equals, common.BCHChain)
	addr := common.Address(s.vaultAddr)
	c.Check(addr.IsChain(common.BCHChain, common.LatestVersion), Equals, true)
	c.Check(strings.Contains(s.vaultAddr, ":"), Equals, false)
	c.Check(s.vaultAddr, Equals, strings.ToLower(s.vaultAddr))
	size, rate := s.client.GetNetworkFee()
	c.Check(size, Equals, uint64(EstimateAverageTxSize))
	c.Check(rate, Equals, uint64(defaultMinSatsPerByte))
	c.Check(s.client.GetConfig().ChainID, Equals, common.BCHChain)
}

// Bitcoin Cash Node has a default wallet and a createwallet that does not take
// Bitcoin Core's arguments: registering a key must only import the address.
func (s *BCHSuite) TestRegisterPublicKeyImportsOnly(c *C) {
	s.node.resetCalls()
	pk := ttypesRandomPubKey()
	c.Assert(s.client.RegisterPublicKey(pk), IsNil)
	c.Check(s.node.callCount("importaddress"), Equals, 1)
	c.Check(s.node.callCount("createwallet"), Equals, 0)
	expected, err := pk.GetAddress(common.BCHChain)
	c.Assert(err, IsNil)
	c.Check(s.node.imported[len(s.node.imported)-1], Equals, expected.String())
}

// A block full of transactions unrelated to the vaults costs no
// getrawtransaction call (scanner amplification with large blocks).
func (s *BCHSuite) TestUnrelatedTxsCostNoLookup(c *C) {
	var txs []txResult
	for i := 0; i < 50; i++ {
		key, script, _ := s.newUser(c)
		_, otherScript, _ := s.newUser(c)
		prev := nextTxID()
		txs = append(txs, s.spendTx(prev, key, scriptOut(1, 0, otherScript, "pubkeyhash"), scriptOut(0.5, 1, script, "pubkeyhash"), memoOut(2, "=:MAYA.CACAO:x")))
	}
	// a dust deposit to the vault from a user is dropped without a lookup too
	key, _, _ := s.newUser(c)
	txs = append(txs, s.spendTx(nextTxID(), key, scriptOut(0.0001, 0, s.vaultScript, "pubkeyhash")))
	block := s.setBlock(10, txs...)
	s.node.resetCalls()

	txIn, err := s.client.extractTxs(block)
	c.Assert(err, IsNil)
	c.Check(len(txIn.TxArray), Equals, 0)
	c.Check(s.node.callCount("getrawtransaction"), Equals, 0)
}

func (s *BCHSuite) TestInboundDepositObserved(c *C) {
	key, userScript, userAddr := s.newUser(c)
	prev := s.fundingTx(userScript, 5)
	tx := s.spendTx(prev, key,
		scriptOut(1.5, 0, s.vaultScript, "pubkeyhash"),
		scriptOut(3.4, 1, userScript, "pubkeyhash"),
		memoOut(2, "=:MAYA.CACAO:"),
		memoOut(3, "maya1abc"))
	block := s.setBlock(11, tx)
	txIn, err := s.client.extractTxs(block)
	c.Assert(err, IsNil)
	c.Assert(len(txIn.TxArray), Equals, 1)
	item := txIn.TxArray[0]
	c.Check(item.Sender, Equals, userAddr)
	c.Check(item.To, Equals, s.vaultAddr)
	c.Check(item.Memo, Equals, "=:MAYA.CACAO:maya1abc")
	c.Check(item.Coins[0].Asset, Equals, common.BCHAsset)
	c.Check(item.Coins[0].Amount.Uint64(), Equals, uint64(150_000_000))
	c.Check(item.Gas[0].Amount.Uint64(), Equals, uint64(10_000_000))
}

// A vault spend with no change has no output to a vault; it is found from the
// key in its scriptSig and observed as an outbound.
func (s *BCHSuite) TestVaultSpendWithoutChangeObserved(c *C) {
	prev := s.fundingTx(s.vaultScript, 2)
	_, userScript, userAddr := s.newUser(c)
	tx := s.spendTx(prev, s.vaultKey, scriptOut(1.99, 0, userScript, "pubkeyhash"), memoOut(1, "OUT:"+strings.Repeat("A", 64)))
	block := s.setBlock(12, tx)
	txIn, err := s.client.extractTxs(block)
	c.Assert(err, IsNil)
	c.Assert(len(txIn.TxArray), Equals, 1)
	c.Check(txIn.TxArray[0].Sender, Equals, s.vaultAddr)
	c.Check(txIn.TxArray[0].To, Equals, userAddr)
	c.Check(txIn.TxArray[0].Coins[0].Amount.Uint64(), Equals, uint64(199_000_000))
	c.Check(txIn.TxArray[0].Gas[0].Amount.Uint64(), Equals, uint64(1_000_000))

	// a forged scriptSig pushing the vault key is only a candidate: the funding
	// output decides the sender
	userKey, userScript2, _ := s.newUser(c)
	prev2 := s.fundingTx(userScript2, 2)
	forged := s.spendTx(prev2, s.vaultKey, scriptOut(1.99, 0, userScript, "pubkeyhash"))
	_ = userKey
	block = s.setBlock(13, forged)
	txIn, err = s.client.extractTxs(block)
	c.Assert(err, IsNil)
	c.Check(len(txIn.TxArray), Equals, 0)
}

func (s *BCHSuite) TestGetSender(c *C) {
	// P2PKH
	key, userScript, userAddr := s.newUser(c)
	prev := s.fundingTx(userScript, 1)
	tx := s.spendTx(prev, key, scriptOut(0.9, 0, s.vaultScript, "pubkeyhash"))
	sender, err := s.client.getSender(&tx)
	c.Assert(err, IsNil)
	c.Check(sender, Equals, userAddr)

	// P2PK is attributed to the P2PKH address of the same key
	p2pk, err := txscript.NewScriptBuilder().AddData(key.PubKey().SerializeCompressed()).AddOp(txscript.OP_CHECKSIG).Script()
	c.Assert(err, IsNil)
	prev = s.fundingTx(p2pk, 1)
	tx = s.spendTx(prev, key, scriptOut(0.9, 0, s.vaultScript, "pubkeyhash"))
	sender, err = s.client.getSender(&tx)
	c.Assert(err, IsNil)
	c.Check(sender, Equals, userAddr)

	// P2SH (any redeem script) resolves to its own address
	p2shAddr, err := bchutil.NewAddressScriptHash([]byte{txscript.OP_TRUE}, s.client.getChainCfg())
	c.Assert(err, IsNil)
	p2sh, err := txscript.PayToAddrScript(p2shAddr)
	c.Assert(err, IsNil)
	prev = s.fundingTx(p2sh, 1)
	tx = s.spendTx(prev, key, scriptOut(0.9, 0, s.vaultScript, "pubkeyhash"))
	sender, err = s.client.getSender(&tx)
	c.Assert(err, IsNil)
	c.Check(sender, Equals, p2shAddr.EncodeAddress())

	// bare multisig [victim, attacker] signed by the attacker is rejected
	victim, _, _ := s.newUser(c)
	multisig, err := txscript.NewScriptBuilder().AddOp(txscript.OP_1).
		AddData(victim.PubKey().SerializeCompressed()).AddData(key.PubKey().SerializeCompressed()).
		AddOp(txscript.OP_2).AddOp(txscript.OP_CHECKMULTISIG).Script()
	c.Assert(err, IsNil)
	prev = s.fundingTx(multisig, 1)
	tx = s.spendTx(prev, key, scriptOut(0.9, 0, s.vaultScript, "pubkeyhash"))
	_, err = s.client.getSender(&tx)
	c.Assert(err, NotNil)
	c.Check(strings.Contains(err.Error(), "single-sig"), Equals, true)

	// an input index past the funding tx outputs is an error, not a panic
	prev = s.fundingTx(userScript, 1)
	tx = s.spendTx(prev, key, scriptOut(0.9, 0, s.vaultScript, "pubkeyhash"))
	tx.Vin[0].Vout = 7
	_, err = s.client.getSender(&tx)
	c.Assert(err, NotNil)
	_, err = s.client.getGas(&tx)
	c.Assert(err, NotNil)

	// a funding tx the node does not know
	tx = s.spendTx(nextTxID(), key, scriptOut(0.9, 0, s.vaultScript, "pubkeyhash"))
	_, err = s.client.getSender(&tx)
	c.Assert(err, NotNil)
}

// A P2PK output to the vault key is not a vault payment: the watch-only
// wallet imports the P2PKH address, so listunspent never returns that output
// and the signer cannot spend it. Only P2PKH and P2SH outputs are credited;
// a P2PK funding output still names its sender (TestGetSender).
func (s *BCHSuite) TestP2PKOutputToVaultNotCredited(c *C) {
	key, userScript, _ := s.newUser(c)
	p2pk, err := txscript.NewScriptBuilder().AddData(s.vaultKey.PubKey().SerializeCompressed()).AddOp(txscript.OP_CHECKSIG).Script()
	c.Assert(err, IsNil)
	c.Check(s.client.receiverAddress(scriptPubKeyResult{Hex: hex.EncodeToString(p2pk)}), Equals, "")
	c.Check(s.client.receiverAddress(scriptPubKeyResult{Hex: hex.EncodeToString(s.vaultScript)}), Equals, s.vaultAddr)

	only := s.spendTx(s.fundingTx(userScript, 5), key,
		scriptOut(1.5, 0, p2pk, "pubkey"),
		memoOut(1, "=:MAYA.CACAO:maya1x"))
	c.Check(s.client.isRelevant(&only), Equals, false)

	// a P2PK output before a P2PKH one: the P2PKH output is credited
	both := s.spendTx(s.fundingTx(userScript, 5), key,
		scriptOut(1.5, 0, p2pk, "pubkey"),
		scriptOut(0.5, 1, s.vaultScript, "pubkeyhash"),
		memoOut(2, "=:MAYA.CACAO:maya1x"))
	block := s.setBlock(14, only, both)
	txIn, err := s.client.extractTxs(block)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 1)
	c.Check(txIn.TxArray[0].Tx, Equals, both.Txid)
	c.Check(txIn.TxArray[0].To, Equals, s.vaultAddr)
	c.Check(txIn.TxArray[0].Coins[0].Amount.Uint64(), Equals, uint64(50_000_000))

	// the tx itself is not dropped by getTxIn either
	item, err := s.client.getTxIn(&only, 14)
	c.Assert(err, IsNil)
	c.Check(item, IsNil)
}

func (s *BCHSuite) TestGetMemo(c *C) {
	tx := txResult{Vout: []voutResult{memoOut(0, "=:BTC.BTC:"), scriptOut(1, 1, s.vaultScript, "pubkeyhash"), memoOut(2, "bc1qaddr")}}
	memo, err := s.client.getMemo(&tx)
	c.Assert(err, IsNil)
	c.Check(memo, Equals, "=:BTC.BTC:bc1qaddr")

	// a non-printable byte gives an empty memo (refund), never an error
	tx = txResult{Vout: []voutResult{memoOut(0, "=:BTC.BTC:\x00addr")}}
	memo, err = s.client.getMemo(&tx)
	c.Assert(err, IsNil)
	c.Check(memo, Equals, "")
	tx = txResult{Vout: []voutResult{memoOut(0, "=:BTC.BTC:"), memoOut(1, "\xffaddr")}}
	memo, err = s.client.getMemo(&tx)
	c.Assert(err, IsNil)
	c.Check(memo, Equals, "")

	// 220 bytes, OP_PUSHDATA1
	long := strings.Repeat("a", 220)
	tx = txResult{Vout: []voutResult{memoOut(0, long)}}
	memo, err = s.client.getMemo(&tx)
	c.Assert(err, IsNil)
	c.Check(memo, Equals, long)
}

// A deposit whose OP_RETURN carries a non-printable byte is observed with an
// empty memo, so MAYAChain refunds it (THORNode getMemo).
func (s *BCHSuite) TestNonPrintableMemoObservedEmpty(c *C) {
	counter := s.client.m.GetCounterVec(metrics.ObserverError).WithLabelValues(metricMemoNonPrintable, "BCH")
	before := testutil.ToFloat64(counter)
	key, userScript, userAddr := s.newUser(c)
	prev := s.fundingTx(userScript, 5)
	tx := s.spendTx(prev, key,
		scriptOut(1, 0, s.vaultScript, "pubkeyhash"),
		memoOut(1, "=:MAYA.CACAO:\x01maya1x"))
	block := s.setBlock(16, tx)
	txIn, err := s.client.extractTxs(block)
	c.Assert(err, IsNil)
	c.Assert(len(txIn.TxArray), Equals, 1)
	c.Check(txIn.TxArray[0].Memo, Equals, "")
	c.Check(txIn.TxArray[0].Sender, Equals, userAddr)
	c.Check(txIn.TxArray[0].To, Equals, s.vaultAddr)
	c.Check(txIn.TxArray[0].Coins[0].Amount.Uint64(), Equals, uint64(100_000_000))
	c.Check(testutil.ToFloat64(counter), Equals, before+1)
}

func tokenOut(v voutResult) voutResult {
	v.TokenData = json.RawMessage(`{"category":"aa","amount":"100"}`)
	return v
}

// An output to a vault that carries CashTokens is never credited.
func (s *BCHSuite) TestTokenOutputNotCredited(c *C) {
	counter := s.client.m.GetCounterVec(metrics.ObserverError).WithLabelValues(metricTokenOutputIgnored, "BCH")
	before := testutil.ToFloat64(counter)

	key, userScript, _ := s.newUser(c)
	prev := s.fundingTx(userScript, 5)
	onlyToken := s.spendTx(prev, key, tokenOut(scriptOut(1, 0, s.vaultScript, "pubkeyhash")), memoOut(1, "=:MAYA.CACAO:maya1x"))
	block := s.setBlock(14, onlyToken)
	s.node.resetCalls()
	txIn, err := s.client.extractTxs(block)
	c.Assert(err, IsNil)
	c.Check(len(txIn.TxArray), Equals, 0)
	c.Check(s.node.callCount("getrawtransaction"), Equals, 0)
	c.Check(testutil.ToFloat64(counter) > before, Equals, true)

	// a later plain output to the vault is the one credited
	prev = s.fundingTx(userScript, 5)
	mixed := s.spendTx(prev, key,
		tokenOut(scriptOut(1, 0, s.vaultScript, "pubkeyhash")),
		scriptOut(2, 1, s.vaultScript, "pubkeyhash"),
		memoOut(2, "=:MAYA.CACAO:maya1x"))
	block = s.setBlock(15, mixed)
	txIn, err = s.client.extractTxs(block)
	c.Assert(err, IsNil)
	c.Assert(len(txIn.TxArray), Equals, 1)
	c.Check(txIn.TxArray[0].Coins[0].Amount.Uint64(), Equals, uint64(200_000_000))
}

// UTXOs carrying CashTokens are excluded from the balance, from input
// selection and so from consolidation.
func (s *BCHSuite) TestTokenUTXOExcluded(c *C) {
	counter := s.client.m.GetCounterVec(metrics.SignerError).WithLabelValues(metricTokenUTXOExcluded, "BCH")
	before := testutil.ToFloat64(counter)
	// the oldest UTXO carries tokens: oldest-first selection would pick it first
	token := s.vaultUTXO(0.5, 100, true)
	plain := s.vaultUTXO(0.25, 10, false)

	acct, err := s.client.GetAccount(s.vault, nil)
	c.Assert(err, IsNil)
	c.Check(acct.Coins.GetCoin(common.BCHAsset).Amount.Uint64(), Equals, uint64(25_000_000))

	utxos, err := s.client.getUtxoToSpend(s.vault, 1, 0)
	c.Assert(err, IsNil)
	c.Assert(len(utxos), Equals, 1)
	c.Check(utxos[0].TxID, Equals, plain.TxID)

	// an outbound never spends the token UTXO
	_, _, userAddr := s.newUser(c)
	raw, _, _, err := s.client.SignTx(s.outbound(userAddr, 10_000_000, ""), 1)
	c.Assert(err, IsNil)
	tx := deserialize(c, raw)
	for _, in := range tx.TxIn {
		c.Check(in.PreviousOutPoint.Hash.String(), Not(Equals), token.TxID)
	}

	// listed on every call above, counted once
	c.Check(testutil.ToFloat64(counter), Equals, before+1)
}

func (s *BCHSuite) outbound(to string, amount uint64, memo string) stypes.TxOutItem {
	if memo == "" {
		memo = "OUT:" + strings.Repeat("B", 64)
	}
	return stypes.TxOutItem{
		Chain:       common.BCHChain,
		ToAddress:   common.Address(to),
		VaultPubKey: s.vault,
		Coins:       common.Coins{common.NewCoin(common.BCHAsset, cosmos.NewUint(amount))},
		Memo:        memo,
		MaxGas:      common.Gas{common.NewCoin(common.BCHAsset, cosmos.NewUint(100_000))},
		GasRate:     2,
		InHash:      common.TxID(strings.Repeat("B", 64)),
	}
}

func (s *BCHSuite) TestSubsidy(c *C) {
	interval := int64(s.client.getChainCfg().SubsidyReductionInterval)
	c.Check(s.client.blockSubsidy(0), Equals, uint64(50*bchutil.SatoshiPerBitcoin))
	c.Check(s.client.blockSubsidy(interval-1), Equals, uint64(50*bchutil.SatoshiPerBitcoin))
	c.Check(s.client.blockSubsidy(interval), Equals, uint64(25*bchutil.SatoshiPerBitcoin))
	c.Check(s.client.blockSubsidy(4*interval), Equals, uint64(312_500_000))
	c.Check(s.client.blockSubsidy(64*interval), Equals, uint64(0))
	c.Check(s.client.blockSubsidy(-1), Equals, uint64(0))
}

// The confirmation floor holds for every amount, and the count does not read
// the coinbase (its fees are set by the miner of the deposit block).
func (s *BCHSuite) TestConfirmationFloor(c *C) {
	s.client.asgardCache.Store(nil)
	for _, amount := range []uint64{20_000, 1_000_000_000_000} {
		txIn := stypes.TxIn{Chain: common.BCHChain, TxArray: []*stypes.TxInItem{{
			BlockHeight: 900_000, Tx: nextTxID(), To: s.vaultAddr,
			Coins: common.Coins{common.NewCoin(common.BCHAsset, cosmos.NewUint(amount))},
		}}}
		s.node.resetCalls()
		conf := s.client.GetConfirmationCount(txIn)
		c.Check(conf >= defaultMinConfirmations, Equals, true, Commentf("amount %d: %d", amount, conf))
		c.Check(s.node.callCount("getblock"), Equals, 0)
		c.Check(s.node.callCount("getblockhash"), Equals, 0)
	}
	s.client.cfg.MinConfirmations = 9
	txIn := stypes.TxIn{Chain: common.BCHChain, TxArray: []*stypes.TxInItem{{
		BlockHeight: 900_000, Tx: nextTxID(), To: s.vaultAddr,
		Coins: common.Coins{common.NewCoin(common.BCHAsset, cosmos.NewUint(20_000))},
	}}}
	c.Check(s.client.GetConfirmationCount(txIn), Equals, int64(9))

	// mempool decks and empty decks need nothing
	c.Check(s.client.GetConfirmationCount(stypes.TxIn{MemPool: true, TxArray: txIn.TxArray}), Equals, int64(0))
	c.Check(s.client.GetConfirmationCount(stypes.TxIn{}), Equals, int64(0))

	// readiness, with the tx mined at its height
	s.setBlock(900_000, txResult{Txid: txIn.TxArray[0].Tx, Hash: txIn.TxArray[0].Tx})
	txIn.ConfirmationRequired = 9
	s.tipAt(900_008)
	c.Check(s.client.ConfirmationCountReady(txIn), Equals, false)
	s.tipAt(900_009)
	c.Check(s.client.ConfirmationCountReady(txIn), Equals, true)
}

func (s *BCHSuite) TestNetworkFeeClamp(c *C) {
	c.Check(s.client.networkFeeRate(1), Equals, uint64(2))
	c.Check(s.client.networkFeeRate(20), Equals, uint64(20))
	c.Check(s.client.networkFeeRate(9765), Equals, uint64(50))
	s.client.cfg.MinSatsPerByte = 2
	s.client.cfg.MaxSatsPerByte = 10
	c.Check(s.client.networkFeeRate(1), Equals, uint64(2))
	c.Check(s.client.networkFeeRate(11), Equals, uint64(10))
	s.client.cfg.MinSatsPerByte, s.client.cfg.MaxSatsPerByte = 0, 0

	// a miner's spiky block (in BCH per byte, as Bitcoin Cash Node reports it)
	s.setBlock(20)
	s.node.avgFeeRate = 0.00001 // 1000 sats per byte
	c.Assert(s.client.sendNetworkFee(20), IsNil)
	s.node.avgFeeRate = 0.00000001 // 1 sat per byte
	c.Assert(s.client.sendNetworkFee(20), IsNil)
	s.node.avgFeeRate = 0 // empty block: nothing posted
	c.Assert(s.client.sendNetworkFee(20), IsNil)
	c.Check(s.bridge.postedFees, DeepEquals, []uint64{50, 2})
	c.Check(s.client.lastFeeRate.Load(), Equals, uint64(2))

	// the relay fee rate is a floor too: relayfee is per kB
	s.node.relayFee = 0.00005 // 5 sats per byte
	s.client.updateNetworkInfo()
	c.Check(s.client.networkFeeRate(1), Equals, uint64(5))
	c.Check(s.client.networkFeeRate(6), Equals, uint64(6))
}

// mempoolTx adds tx to the node's mempool.
func (s *BCHSuite) mempoolTx(tx txResult) {
	s.node.addTx(&tx)
	s.node.mu.Lock()
	s.node.mempool[tx.Txid] = true
	s.node.mu.Unlock()
}

// A vault spend waiting in the mempool is reported in a mempool deck, so
// MAYAChain knows the outbound was broadcast while it is not mined; inbounds
// and unrelated txs are not. After the mempool observation the block scan
// still reports the spend once it is mined.
func (s *BCHSuite) TestFetchMemPoolVaultSpend(c *C) {
	_, userScript, userAddr := s.newUser(c)
	spend := s.spendTx(s.fundingTx(s.vaultScript, 2), s.vaultKey, scriptOut(1.5, 0, userScript, "pubkeyhash"), memoOut(1, "OUT:"+strings.Repeat("A", 64)))
	s.mempoolTx(spend)
	inbound, _ := s.deposit(c, 1)
	s.mempoolTx(inbound)
	key, _, _ := s.newUser(c)
	_, otherScript, _ := s.newUser(c)
	s.mempoolTx(s.spendTx(nextTxID(), key, scriptOut(1, 0, otherScript, "pubkeyhash")))

	txIn, err := s.client.FetchMemPool(10)
	c.Assert(err, IsNil)
	c.Check(txIn.MemPool, Equals, true)
	c.Check(txIn.Chain, Equals, common.BCHChain)
	c.Assert(txIn.TxArray, HasLen, 1)
	item := txIn.TxArray[0]
	c.Check(item.Tx, Equals, spend.Txid)
	c.Check(item.Sender, Equals, s.vaultAddr)
	c.Check(item.To, Equals, userAddr)
	c.Check(item.Coins[0].Amount.Uint64(), Equals, uint64(150_000_000))
	c.Check(item.Gas[0].Amount.Uint64(), Equals, uint64(50_000_000))
	c.Check(item.BlockHeight, Equals, int64(10))
	c.Check(txIn.Count, Equals, "1")

	// each mempool tx is looked at once
	s.node.resetCalls()
	txIn, err = s.client.FetchMemPool(10)
	c.Assert(err, IsNil)
	c.Check(txIn.TxArray, HasLen, 0)
	c.Check(s.node.callCount("getrawtransaction"), Equals, 0)

	// the mempool observation does not hide the spend from the block scan
	s.client.OnObservedTxIn(*item, item.BlockHeight)
	block := s.setBlock(10, spend)
	blockTxIn, err := s.client.extractTxs(block)
	c.Assert(err, IsNil)
	c.Check(txIDsOf(blockTxIn), DeepEquals, []string{spend.Txid})
}

// A mempool tx that cannot be read is looked at again on the next scan, and
// the cache forgets the txs that left the mempool.
func (s *BCHSuite) TestFetchMemPoolRetriesFailedLookup(c *C) {
	_, userScript, _ := s.newUser(c)
	funding := s.fundingTx(s.vaultScript, 2)
	spend := s.spendTx(funding, s.vaultKey, scriptOut(1.5, 0, userScript, "pubkeyhash"), memoOut(1, "OUT:"+strings.Repeat("A", 64)))
	s.mempoolTx(spend)

	s.node.txFail[spend.Txid] = btcjson.NewRPCError(btcjson.ErrRPCInternal.Code, "internal error")
	txIn, err := s.client.FetchMemPool(10)
	c.Assert(err, IsNil)
	c.Check(txIn.TxArray, HasLen, 0)
	delete(s.node.txFail, spend.Txid)
	// a funding lookup that can recover is retried too
	s.node.txFail[funding] = btcjson.NewRPCError(btcjson.ErrRPCInWarmup, "Verifying blocks...")
	txIn, err = s.client.FetchMemPool(10)
	c.Assert(err, IsNil)
	c.Check(txIn.TxArray, HasLen, 0)
	delete(s.node.txFail, funding)
	txIn, err = s.client.FetchMemPool(10)
	c.Assert(err, IsNil)
	c.Check(txIDsOf(txIn), DeepEquals, []string{spend.Txid})

	// mined: it leaves the mempool and the cache
	s.node.mu.Lock()
	delete(s.node.mempool, spend.Txid)
	s.node.mu.Unlock()
	_, err = s.client.FetchMemPool(11)
	c.Assert(err, IsNil)
	added, err := s.client.temporalStorage.TrackMempoolTx(spend.Txid)
	c.Assert(err, IsNil)
	c.Check(added, Equals, true)

	s.node.fail["getrawmempool"] = btcjson.NewRPCError(btcjson.ErrRPCInternal.Code, "internal error")
	txIn, err = s.client.FetchMemPool(11)
	c.Check(err, NotNil)
	c.Check(txIn.MemPool, Equals, true)
}

func (s *BCHSuite) TestFetchTxsUnavailableBlock(c *C) {
	_, err := s.client.FetchTxs(5000, 5000)
	c.Check(errors.Is(err, btypes.ErrUnavailableBlock), Equals, true, Commentf("%v", err))
}

func (s *BCHSuite) TestFetchTxs(c *C) {
	key, userScript, _ := s.newUser(c)
	prev := s.fundingTx(userScript, 5)
	tx := s.spendTx(prev, key, scriptOut(1, 0, s.vaultScript, "pubkeyhash"), memoOut(1, "=:MAYA.CACAO:maya1x"))
	s.setBlock(30, tx)
	txIn, err := s.client.FetchTxs(30, 30)
	c.Assert(err, IsNil)
	c.Check(txIn.Chain, Equals, common.BCHChain)
	c.Assert(len(txIn.TxArray), Equals, 1)
	c.Check(txIn.TxArray[0].Tx, Equals, tx.Txid)
	// a second scan of the same block reports nothing new
	txIn, err = s.client.FetchTxs(30, 30)
	c.Assert(err, IsNil)
	c.Check(len(txIn.TxArray), Equals, 0)
	s.client.wg.Wait()
}

func (s *BCHSuite) TestConfirmTx(c *C) {
	known := s.fundingTx(s.vaultScript, 1)
	c.Check(s.client.confirmTx(known), Equals, reorg.TxStatusConfirmed)
	missing := nextTxID()
	c.Check(s.client.confirmTx(missing), Equals, reorg.TxStatusErrata)
	s.node.mempool[missing] = true
	c.Check(s.client.confirmTx(missing), Equals, reorg.TxStatusConfirmed)
	s.node.fail["getrawtransaction"] = btcjson.NewRPCError(btcjson.ErrRPCMisc, "database read failure")
	c.Check(s.client.confirmTx(nextTxID()), Equals, reorg.TxStatusUnknown)
}

func (s *BCHSuite) TestGetAccountIntegerSats(c *C) {
	for i := 0; i < 10; i++ {
		s.vaultUTXO(0.1, 10, false)
	}
	acct, err := s.client.GetAccount(s.vault, nil)
	c.Assert(err, IsNil)
	c.Check(acct.Coins.GetCoin(common.BCHAsset).Amount.Uint64(), Equals, uint64(100_000_000))
	_, err = s.client.GetAccount(common.EmptyPubKey, nil)
	c.Check(err, NotNil)
	s.node.fail["listunspent"] = btcjson.NewRPCError(btcjson.ErrRPCMisc, "wallet failure")
	_, err = s.client.GetAccount(s.vault, nil)
	c.Check(err, NotNil)
}

func (s *BCHSuite) TestRPCErrorConversion(c *C) {
	c.Check(rpcError(nil), IsNil)
	rpcErr := btcjson.NewRPCError(btcjson.ErrRPCInvalidAddressOrKey, "x")
	c.Check(rpcError(fmt.Errorf("wrapped: %w", rpcErr)), Equals, error(rpcErr))
	converted := rpcError(codedErr{code: -5, msg: "No such mempool or blockchain transaction"})
	var got *btcjson.RPCError
	c.Assert(errors.As(converted, &got), Equals, true)
	c.Check(got.Code, Equals, btcjson.ErrRPCInvalidAddressOrKey)
	c.Check(reorg.IsUTXOTxNotFoundErr(converted), Equals, true)
	plain := errors.New("plain")
	c.Check(rpcError(plain), Equals, plain)
}

type codedErr struct {
	code int
	msg  string
}

func (e codedErr) Error() string  { return e.msg }
func (e codedErr) ErrorCode() int { return e.code }

func (s *BCHSuite) TestAddressesFromScript(c *C) {
	c.Check(s.client.addressesFromScript(hex.EncodeToString(s.vaultScript)), DeepEquals, []string{s.vaultAddr})
	c.Check(s.client.addressesFromScript("zz"), IsNil)
	c.Check(s.client.addressesFromScript(""), IsNil)
	nulldata, _ := txscript.NullDataScript([]byte("memo"))
	c.Check(s.client.addressesFromScript(hex.EncodeToString(nulldata)), IsNil)
}

// expireAsgardCache makes the next lookup refresh the vault list.
func (s *BCHSuite) expireAsgardCache() {
	if cache := s.client.asgardCache.Load(); cache != nil {
		s.client.asgardCache.Store(&utxo.AsgardCache{Addresses: cache.Addresses, FetchedAt: time.Now().Add(-time.Hour)})
	}
	s.client.asgardFetchFailedAt.Store(0)
}

// A failed vault-list refresh falls back to the last known list (THORNode
// e91742a061), and the failing MAYANode is asked once, not once per output.
func (s *BCHSuite) TestAsgardCacheStaleOnError(c *C) {
	addrs, err := s.client.getAsgardAddresses()
	c.Assert(err, IsNil)
	c.Assert(addrs, HasLen, 1)

	s.expireAsgardCache()
	s.bridge.asgardErr = errors.New("mayanode unavailable")
	s.bridge.asgardCalls = 0

	var txs []txResult
	for i := 0; i < 5; i++ {
		key, userScript, _ := s.newUser(c)
		prev := s.fundingTx(userScript, 5)
		txs = append(txs, s.spendTx(prev, key, scriptOut(1, 0, s.vaultScript, "pubkeyhash"), memoOut(1, "=:MAYA.CACAO:maya1x")))
	}
	s.setBlock(40, txs...)
	txIn, err := s.client.FetchTxs(40, 40)
	c.Assert(err, IsNil)
	c.Check(txIn.TxArray, HasLen, 5)
	c.Check(s.bridge.asgardCalls, Equals, 1)
	s.client.wg.Wait()

	// once MAYANode answers again the list is refreshed
	s.bridge.asgardErr = nil
	s.expireAsgardCache()
	s.bridge.asgardCalls = 0
	_, err = s.client.getAsgardAddresses()
	c.Assert(err, IsNil)
	c.Check(s.bridge.asgardCalls, Equals, 1)
	c.Check(s.client.asgardFetchFailedAt.Load(), Equals, int64(0))
}

// With no vault list known at all, the block is retried instead of being
// scanned as if no tx involved a vault.
func (s *BCHSuite) TestFetchTxsRetriesWithoutAsgards(c *C) {
	s.client.asgardCache.Store(nil)
	s.bridge.asgardErr = errors.New("mayanode unavailable")
	key, userScript, _ := s.newUser(c)
	prev := s.fundingTx(userScript, 5)
	tx := s.spendTx(prev, key, scriptOut(1, 0, s.vaultScript, "pubkeyhash"), memoOut(1, "=:MAYA.CACAO:maya1x"))
	s.setBlock(41, tx)

	_, err := s.client.FetchTxs(41, 41)
	c.Assert(err, NotNil)
	c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%v", err))

	s.bridge.asgardErr = nil
	s.client.asgardFetchFailedAt.Store(0)
	txIn, err := s.client.FetchTxs(41, 41)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 1)
	c.Check(txIn.TxArray[0].Tx, Equals, tx.Txid)
	s.client.wg.Wait()
}

// staleMeta stores a block meta for height whose hash is not the chain's, as
// left by a block that was re-orged out.
func (s *BCHSuite) staleMeta(c *C, height int64, customerTxs ...string) {
	meta := utxo.NewBlockMeta(fmt.Sprintf("%064x", 2_000_000+height-1), height, fmt.Sprintf("%064x", 2_000_000+height))
	for _, tx := range customerTxs {
		meta.AddCustomerTransaction(tx)
	}
	c.Assert(s.client.temporalStorage.SaveBlockMeta(height, meta), IsNil)
}

// canonicalMeta stores the block meta of a block the scanner saw and that is
// still on the chain.
func (s *BCHSuite) canonicalMeta(c *C, b *blockResult) {
	c.Assert(s.client.temporalStorage.SaveBlockMeta(b.Height, utxo.NewBlockMeta(b.PreviousHash, b.Height, b.Hash)), IsNil)
}

// A re-org walks back by block hash to the common ancestor: only the re-orged
// heights are downloaded, re-confirmed and rescanned (THORNode
// client_internal.go reConfirmTx), not every stored block meta.
func (s *BCHSuite) TestProcessReOrg(c *C) {
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue

	// no block meta for the previous height, or a matching one: no re-org
	b := s.setBlock(60)
	rescan, err := s.client.processReorg(b)
	c.Assert(err, IsNil)
	c.Check(rescan, IsNil)
	s.canonicalMeta(c, s.setBlock(59))
	rescan, err = s.client.processReorg(b)
	c.Assert(err, IsNil)
	c.Check(rescan, IsNil)

	// heights 50..53 unchanged; 54 and 55 were re-orged out
	for h := int64(50); h <= 53; h++ {
		s.canonicalMeta(c, s.setBlock(h))
	}
	key, userScript, _ := s.newUser(c)
	stillThere := s.spendTx(s.fundingTx(userScript, 5), key, scriptOut(1, 0, s.vaultScript, "pubkeyhash"), memoOut(1, "=:MAYA.CACAO:maya1x"))
	gone := nextTxID()
	s.staleMeta(c, 54, stillThere.Txid, gone)
	s.staleMeta(c, 55)

	// the new chain: stillThere and a new deposit in the new block 54, another
	// new deposit in 55
	newDeposit54 := s.spendTx(s.fundingTx(userScript, 5), key, scriptOut(3, 0, s.vaultScript, "pubkeyhash"), memoOut(1, "=:MAYA.CACAO:maya1z"))
	newDeposit := s.spendTx(s.fundingTx(userScript, 5), key, scriptOut(2, 0, s.vaultScript, "pubkeyhash"), memoOut(1, "=:MAYA.CACAO:maya1y"))
	s.setBlock(54, stillThere, newDeposit54)
	s.setBlock(55, newDeposit)
	tip := s.setBlock(56)
	_, err = s.client.temporalStorage.TrackObservedTx(stillThere.Txid, 54)
	c.Assert(err, IsNil)

	// a failed lookup changes nothing and is an error, so the block is retried
	s.node.hashFail[55] = btcjson.NewRPCError(btcjson.ErrRPCMisc, "node busy")
	_, err = s.client.processReorg(tip)
	c.Assert(err, NotNil)
	c.Check(errataQueue, HasLen, 0)
	meta, err := s.client.temporalStorage.GetBlockMeta(54)
	c.Assert(err, IsNil)
	c.Check(meta.BlockHash, Equals, fmt.Sprintf("%064x", 2_000_054))
	delete(s.node.hashFail, 55)
	// block 54 is rescanned, then 55 fails: the deposit of 54 is not tracked
	// so the retry reports it again
	s.node.blockFail[55] = btcjson.NewRPCError(btcjson.ErrRPCMisc, "node busy")
	_, err = s.client.processReorg(tip)
	c.Assert(err, NotNil)
	c.Check(errataQueue, HasLen, 0)
	delete(s.node.blockFail, 55)

	s.node.resetCalls()
	rescan, err = s.client.processReorg(tip)
	c.Assert(err, IsNil)
	// only the two re-orged blocks are downloaded
	c.Check(s.node.callCount("getblock"), Equals, 2)
	// nothing is recorded before the commit
	c.Check(errataQueue, HasLen, 0)
	meta, err = s.client.temporalStorage.GetBlockMeta(54)
	c.Assert(err, IsNil)
	c.Check(meta.BlockHash, Equals, fmt.Sprintf("%064x", 2_000_054))
	s.client.commitReorg(rescan)
	txIns := rescan.txIns
	c.Assert(txIns, HasLen, 2)
	c.Assert(txIns[0].TxArray, HasLen, 1)
	c.Check(txIns[0].TxArray[0].Tx, Equals, newDeposit54.Txid)
	c.Assert(txIns[1].TxArray, HasLen, 1)
	c.Check(txIns[1].TxArray[0].Tx, Equals, newDeposit.Txid)

	// the tx that left the chain is reported, the other one is kept
	c.Assert(errataQueue, HasLen, 1)
	errata := <-errataQueue
	c.Check(errata.Height, Equals, int64(54))
	c.Assert(errata.Txs, HasLen, 1)
	c.Check(errata.Txs[0].TxID.String(), Equals, gone)
	meta, err = s.client.temporalStorage.GetBlockMeta(54)
	c.Assert(err, IsNil)
	c.Check(meta.BlockHash, Equals, s.node.blocks[54].Hash)
	c.Check(meta.PreviousHash, Equals, s.node.blocks[53].Hash)
	c.Check(meta.CustomerTransactions, DeepEquals, []string{stillThere.Txid})
	meta, err = s.client.temporalStorage.GetBlockMeta(55)
	c.Assert(err, IsNil)
	c.Check(meta.BlockHash, Equals, s.node.blocks[55].Hash)

	// handled: the same block finds no re-org any more
	rescan, err = s.client.processReorg(tip)
	c.Assert(err, IsNil)
	c.Check(rescan, IsNil)
}

// FetchTxs retries a block whose re-org could not be processed.
func (s *BCHSuite) TestFetchTxsRetriesFailedReOrg(c *C) {
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	s.client.globalErrataQueue = make(chan stypes.ErrataBlock, 10)
	s.canonicalMeta(c, s.setBlock(70))
	s.staleMeta(c, 71)
	key, userScript, _ := s.newUser(c)
	deposit := s.spendTx(s.fundingTx(userScript, 5), key, scriptOut(1, 0, s.vaultScript, "pubkeyhash"), memoOut(1, "=:MAYA.CACAO:maya1x"))
	s.setBlock(71, deposit)
	s.setBlock(72)

	s.node.hashFail[71] = btcjson.NewRPCError(btcjson.ErrRPCMisc, "node busy")
	_, err := s.client.FetchTxs(72, 72)
	c.Assert(err, NotNil)
	c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%v", err))

	delete(s.node.hashFail, 71)
	decks := s.fetchAll(c, 72)
	c.Assert(decks, HasLen, 1)
	c.Assert(decks[0].TxArray, HasLen, 1)
	c.Check(decks[0].TxArray[0].Tx, Equals, deposit.Txid)
	c.Check(decks[0].TxArray[0].BlockHeight, Equals, int64(71))
	s.client.wg.Wait()
}

// fetchAll scans height and returns every deck the scan produced, in the
// order the observer receives them: those the client sent to the global tx
// queue, then the one FetchTxs returned.
func (s *BCHSuite) fetchAll(c *C, height int64) []stypes.TxIn {
	txIn, err := s.client.FetchTxs(height, height)
	c.Assert(err, IsNil)
	var decks []stypes.TxIn
	for {
		select {
		case sent := <-s.txQueue:
			decks = append(decks, sent)
			continue
		default:
		}
		break
	}
	if len(txIn.TxArray) > 0 {
		decks = append(decks, txIn)
	}
	return decks
}

// deposit returns a user deposit to the vault and the id of its funding tx.
func (s *BCHSuite) deposit(c *C, value float64) (txResult, string) {
	key, userScript, _ := s.newUser(c)
	prev := s.fundingTx(userScript, value+1)
	return s.spendTx(prev, key, scriptOut(value, 0, s.vaultScript, "pubkeyhash"), memoOut(1, "=:MAYA.CACAO:maya1x")), prev
}

// A funding-tx lookup that can recover (node warming up, internal error,
// transport failure) fails the block so the scanner retries it, and the
// deposits tracked before the failure are reported again by the retry. A
// definitive answer (not found) still skips only that tx.
func (s *BCHSuite) TestTransientSenderLookupRetried(c *C) {
	first, _ := s.deposit(c, 1)
	second, secondFunding := s.deposit(c, 2)
	s.setBlock(80, first, second)

	for _, rpcErr := range []*btcjson.RPCError{
		btcjson.NewRPCError(btcjson.ErrRPCInWarmup, "Verifying blocks..."),
		btcjson.NewRPCError(btcjson.ErrRPCInternal.Code, "internal error"),
	} {
		s.node.txFail[secondFunding] = rpcErr
		_, err := s.client.FetchTxs(80, 80)
		c.Assert(err, NotNil)
		c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%v", err))
	}
	delete(s.node.txFail, secondFunding)
	txIn, err := s.client.FetchTxs(80, 80)
	c.Assert(err, IsNil)
	c.Check(txIDsOf(txIn), DeepEquals, []string{first.Txid, second.Txid})

	// not found is definitive: the tx is skipped, the block is not retried
	third, _ := s.deposit(c, 1)
	fourth, fourthFunding := s.deposit(c, 2)
	s.setBlock(81, third, fourth)
	s.node.txFail[fourthFunding] = notFound("No such mempool or blockchain transaction")
	txIn, err = s.client.FetchTxs(81, 81)
	c.Assert(err, IsNil)
	c.Check(txIDsOf(txIn), DeepEquals, []string{third.Txid})
	s.client.wg.Wait()
}

// Bitcoin Cash Node answers -5 (RPC_INVALID_ADDRESS_OR_KEY) while its tx
// index is still being built too (rawtransaction.cpp, f_txindex_ready). That
// answer changes once the index catches up: the block is retried and the
// retry reports the deposit.
func (s *BCHSuite) TestTxIndexCatchingUpRetried(c *C) {
	first, _ := s.deposit(c, 1)
	second, secondFunding := s.deposit(c, 2)
	s.setBlock(82, first, second)

	s.node.txFail[secondFunding] = notFound("No such mempool transaction. Blockchain transactions are still in the process of being indexed. Use gettransaction for wallet transactions.")
	_, err := s.client.FetchTxs(82, 82)
	c.Assert(err, NotNil)
	c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%v", err))

	// the index caught up
	delete(s.node.txFail, secondFunding)
	txIn, err := s.client.FetchTxs(82, 82)
	c.Assert(err, IsNil)
	c.Check(txIDsOf(txIn), DeepEquals, []string{first.Txid, second.Txid})

	// the definitive answers still skip only the tx: not found with the index
	// ready, and a node without -txindex
	for i, msg := range []string{
		"No such mempool or blockchain transaction. Use gettransaction for wallet transactions.",
		"No such mempool transaction. Use -txindex to enable blockchain transaction queries. Use gettransaction for wallet transactions.",
	} {
		third, _ := s.deposit(c, 1)
		fourth, fourthFunding := s.deposit(c, 2)
		b := s.setBlock(int64(83+i), third, fourth)
		s.node.txFail[fourthFunding] = notFound(msg)
		txIn, err = s.client.FetchTxs(b.Height, b.Height)
		c.Assert(err, IsNil, Commentf("%s", msg))
		c.Check(txIDsOf(txIn), DeepEquals, []string{third.Txid}, Commentf("%s", msg))
	}
	s.client.wg.Wait()
}

// A transient lookup failure in the current block after a re-org was
// rescanned keeps the re-org pending: the retry detects it again and reports
// the rescanned deposit too.
func (s *BCHSuite) TestTransientLookupAfterReOrgRetried(c *C) {
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	s.client.globalErrataQueue = make(chan stypes.ErrataBlock, 10)
	s.canonicalMeta(c, s.setBlock(90))
	s.staleMeta(c, 91)
	rescanned, _ := s.deposit(c, 1)
	s.setBlock(91, rescanned)
	current, currentFunding := s.deposit(c, 2)
	s.setBlock(92, current)

	s.node.txFail[currentFunding] = btcjson.NewRPCError(btcjson.ErrRPCInWarmup, "Verifying blocks...")
	_, err := s.client.FetchTxs(92, 92)
	c.Assert(err, NotNil)
	c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%v", err))
	meta, err := s.client.temporalStorage.GetBlockMeta(91)
	c.Assert(err, IsNil)
	c.Check(meta.BlockHash, Equals, fmt.Sprintf("%064x", 2_000_091))

	delete(s.node.txFail, currentFunding)
	txIns := s.fetchAll(c, 92)
	var ids []string
	for _, txIn := range txIns {
		ids = append(ids, txIDsOf(txIn)...)
	}
	c.Check(ids, DeepEquals, []string{rescanned.Txid, current.Txid})
	s.client.wg.Wait()
}

// A scan that fails once the disk fails writes (a full disk) has tracked no
// tx, the rescanned deposit of a re-org neither, so after a restart its retry
// reports both. Had the rescan tracked the deposit, the cleanup after the
// failure would be a failing write too, and the retry would skip it as
// reported before.
func (s *BCHSuite) TestDiskFailureAfterReOrgRetried(c *C) {
	disk := utxotest.NewFailingStorage()
	open := func() {
		db, err := disk.OpenDB()
		c.Assert(err, IsNil)
		s.client.temporalStorage, err = utxo.NewTemporalStorage(db, 0)
		c.Assert(err, IsNil)
	}
	open()
	defer func() { c.Check(disk.CloseDB(), IsNil) }()
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	s.client.globalErrataQueue = make(chan stypes.ErrataBlock, 10)
	s.canonicalMeta(c, s.setBlock(150))
	s.staleMeta(c, 151)
	rescanned, _ := s.deposit(c, 1)
	s.setBlock(151, rescanned)
	current, currentFunding := s.deposit(c, 2)
	s.setBlock(152, current)

	s.node.mu.Lock()
	s.node.txFail[currentFunding] = btcjson.NewRPCError(btcjson.ErrRPCInWarmup, "Verifying blocks...")
	s.node.onRawTx = func(txid string) {
		if txid == currentFunding {
			disk.Fail.Store(true)
		}
	}
	s.node.mu.Unlock()
	_, err := s.client.FetchTxs(152, 152)
	c.Assert(err, NotNil)
	c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%v", err))
	c.Assert(disk.Fail.Load(), Equals, true)

	// restart, the node answers again
	s.node.mu.Lock()
	delete(s.node.txFail, currentFunding)
	s.node.onRawTx = nil
	s.node.mu.Unlock()
	open()
	s.client.asgardCache.Store(nil)
	var ids []string
	for _, txIn := range s.fetchAll(c, 152) {
		ids = append(ids, txIDsOf(txIn)...)
	}
	c.Check(ids, DeepEquals, []string{rescanned.Txid, current.Txid})
	meta, err := s.client.temporalStorage.GetBlockMeta(151)
	c.Assert(err, IsNil)
	c.Check(meta.BlockHash, Equals, s.node.blocks[151].Hash)
	s.client.wg.Wait()
}

// After a re-org each rescanned block is its own deck, before the current
// block's: the confirmation count and readiness of a deck use one block
// height, and must match the decks of a node that scanned the new blocks
// directly.
func (s *BCHSuite) TestReOrgRescanDeckPerBlock(c *C) {
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	s.client.globalErrataQueue = make(chan stypes.ErrataBlock, 10)
	s.canonicalMeta(c, s.setBlock(130))
	s.staleMeta(c, 131)
	s.staleMeta(c, 132)
	first, _ := s.deposit(c, 1)
	second, _ := s.deposit(c, 2)
	current, _ := s.deposit(c, 3)
	s.setBlock(131, first)
	s.setBlock(132, second)
	s.setBlock(133, current)

	decks := s.fetchAll(c, 133)
	c.Assert(decks, HasLen, 3)
	for i, expected := range []struct {
		height int64
		tx     string
	}{{131, first.Txid}, {132, second.Txid}, {133, current.Txid}} {
		c.Check(decks[i].MemPool, Equals, false)
		c.Assert(decks[i].TxArray, HasLen, 1)
		c.Check(decks[i].TxArray[0].Tx, Equals, expected.tx)
		c.Check(decks[i].TxArray[0].BlockHeight, Equals, expected.height)
	}

	// the newest deck is not ready while its own block lacks confirmations
	floor := s.client.minConfirmations()
	s.tipAt(131 + floor)
	for i := range decks {
		decks[i].ConfirmationRequired = s.client.GetConfirmationCount(decks[i])
		c.Check(decks[i].ConfirmationRequired >= floor, Equals, true)
	}
	c.Check(s.client.ConfirmationCountReady(decks[0]), Equals, true)
	c.Check(s.client.ConfirmationCountReady(decks[1]), Equals, false)
	c.Check(s.client.ConfirmationCountReady(decks[2]), Equals, false)
	s.client.wg.Wait()
}

// The observer may record a rescanned deposit (OnObservedTxIn) as soon as
// its deck is handed over, before FetchTxs commits the re-org. The commit
// must keep that record: it is what a later re-org of the height re-checks.
// The queue is unbuffered and the observer records each deck before taking
// the next, so the first deck is recorded before the commit.
func (s *BCHSuite) TestReOrgCommitKeepsObserverRecords(c *C) {
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	s.client.globalErrataQueue = make(chan stypes.ErrataBlock, 10)
	s.canonicalMeta(c, s.setBlock(150))
	s.staleMeta(c, 151)
	s.staleMeta(c, 152)
	first, _ := s.deposit(c, 1)
	second, _ := s.deposit(c, 2)
	s.setBlock(151, first)
	s.setBlock(152, second)
	s.setBlock(153)

	queue := make(chan stypes.TxIn)
	s.client.globalTxsQueue = queue
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 2; i++ {
			deck := <-queue
			for _, item := range deck.TxArray {
				s.client.OnObservedTxIn(*item, item.BlockHeight)
			}
		}
	}()
	_, err := s.client.FetchTxs(153, 153)
	c.Assert(err, IsNil)
	<-done

	for _, expected := range []struct {
		height int64
		tx     string
	}{{151, first.Txid}, {152, second.Txid}} {
		meta, err := s.client.temporalStorage.GetBlockMeta(expected.height)
		c.Assert(err, IsNil)
		c.Check(meta.BlockHash, Equals, s.node.blocks[expected.height].Hash)
		c.Check(meta.CustomerTransactions, DeepEquals, []string{expected.tx}, Commentf("height %d", expected.height))
	}
	s.client.wg.Wait()
}

// reOrgToMempool scans a deposit at base+1, has the observer record it, then
// re-orgs base+1 out with a block without it, so the deposit is back in the
// mempool only. The re-org is processed by scanning base+2. It returns the
// deposit's deck, with its confirmation count, as the observer holds it.
func (s *BCHSuite) reOrgToMempool(c *C, base int64) (stypes.TxIn, txResult) {
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	s.canonicalMeta(c, s.setBlock(base))
	deposit, _ := s.deposit(c, 1)
	s.setBlock(base+1, deposit)
	decks := s.fetchAll(c, base+1)
	c.Assert(decks, HasLen, 1)
	deck := decks[0]
	deck.ConfirmationRequired = s.client.GetConfirmationCount(deck)
	c.Assert(deck.ConfirmationRequired > 0, Equals, true)
	s.client.OnObservedTxIn(*deck.TxArray[0], base+1)

	// the new chain: base+1 without the deposit, which is back in the mempool
	replaced := &blockResult{Hash: fmt.Sprintf("%064x", 3_000_000+base+1), Height: base + 1, PreviousHash: s.node.blocks[base].Hash}
	s.node.addBlock(replaced)
	s.node.addBlock(&blockResult{Hash: fmt.Sprintf("%064x", 1_000_000+base+2), Height: base + 2, PreviousHash: replaced.Hash})
	s.node.addTx(&deposit)
	s.node.mempool[deposit.Txid] = true
	c.Check(s.fetchAll(c, base+2), HasLen, 0)
	return deck, deposit
}

// tipAt moves the scanner and the node's tip to height.
func (s *BCHSuite) tipAt(height int64) {
	s.client.currentBlockHeight.Store(height)
	s.node.mu.Lock()
	s.node.blockCount = height
	s.node.mu.Unlock()
}

// A deposit re-orged out of its block but back in the mempool still exists,
// so no errata is sent, but its observation must not become final while it
// is not mined: it waits, and once mined again it needs its confirmations
// counted from the new block, which the scan records as its block.
func (s *BCHSuite) TestReOrgToMempoolRestartsConfirmations(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	deck, deposit := s.reOrgToMempool(c, 160)
	confirm := deck.ConfirmationRequired
	c.Check(errataQueue, HasLen, 0)

	// the old block would have its confirmations: held, the deposit is not
	// mined
	s.tipAt(161 + confirm)
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)
	s.tipAt(161 + 2*confirm)
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)

	// mined again: its confirmations restart from the new block
	minedAt := 161 + 2*confirm + 1
	mined := s.setBlock(minedAt, deposit)
	delete(s.node.mempool, deposit.Txid)
	s.tipAt(minedAt)
	// the block scan does not report it a second time, and records its new
	// block
	c.Check(s.fetchAll(c, minedAt), HasLen, 0)
	c.Check(s.txBlock(c, deposit.Txid), DeepEquals, &utxo.TxBlock{Height: minedAt, BlockHash: mined.Hash})
	s.tipAt(minedAt + confirm - 1)
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)
	s.tipAt(minedAt + confirm)
	c.Check(s.status(deck), Equals, reorg.TxStatusConfirmed)
	c.Check(errataQueue, HasLen, 0)
	s.client.wg.Wait()
}

// finishedLookup scans a deposit at base+1, has the observer record it, and
// moves the tip until it has its confirmations. The lookup that
// ConfirmationCountReady starts then finishes, and nothing claims it: its
// caller gave up waiting, or the round's finality deadline passed. It returns
// the deposit's deck and the lookup.
func (s *BCHSuite) finishedLookup(c *C, base int64) (stypes.TxIn, txResult, *depthLookup) {
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	s.canonicalMeta(c, s.setBlock(base))
	deposit, _ := s.deposit(c, 1)
	s.setBlock(base+1, deposit)
	decks := s.fetchAll(c, base+1)
	c.Assert(decks, HasLen, 1)
	deck := decks[0]
	deck.ConfirmationRequired = s.client.GetConfirmationCount(deck)
	c.Assert(deck.ConfirmationRequired > 0, Equals, true)
	s.client.OnObservedTxIn(*deck.TxArray[0], base+1)

	s.tipAt(base + 1 + deck.ConfirmationRequired)
	c.Assert(s.client.ConfirmationCountReady(deck), Equals, true)
	lookup := s.client.startTxDepth(*deck.TxArray[0])
	<-lookup.done
	c.Assert(lookup.result.confirmations, Equals, uint64(deck.ConfirmationRequired)+1)
	return deck, deposit, lookup
}

// reOrgOut replaces the block at height with one without deposit, followed
// by a block at height+1, and puts deposit back in the node's mempool.
func (s *BCHSuite) reOrgOut(height int64, deposit txResult) {
	replaced := &blockResult{Hash: fmt.Sprintf("%064x", 3_000_000+height), Height: height, PreviousHash: s.node.blocks[height-1].Hash}
	s.node.addBlock(replaced)
	s.node.addBlock(&blockResult{Hash: fmt.Sprintf("%064x", 1_000_000+height+1), Height: height + 1, PreviousHash: replaced.Hash})
	s.node.addTx(&deposit)
	s.node.mempool[deposit.Txid] = true
}

// A lookup that found a deposit deep enough, finished and was not claimed
// must not finalise it once a re-org put it back in the mempool: the scan
// found the re-org after the lookup started, so the deposit is looked up
// again, and waits until it is mined again.
func (s *BCHSuite) TestFinishedLookupNotUsedAfterReOrg(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	deck, deposit, _ := s.finishedLookup(c, 170)
	tip := s.client.currentBlockHeight.Load()

	s.reOrgOut(171, deposit)
	c.Check(s.fetchAll(c, 172), HasLen, 0)
	c.Check(s.client.reorgs.Load(), Equals, uint64(1))
	s.tipAt(tip)
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)
	c.Check(errataQueue, HasLen, 0)
	s.client.wg.Wait()
}

// The same before the scan finds the re-org: an answer older than
// maxDepthResultAge is not used either, and the deposit is looked up again.
func (s *BCHSuite) TestOldLookupNotUsed(c *C) {
	deck, deposit, lookup := s.finishedLookup(c, 190)
	s.reOrgOut(191, deposit)
	lookup.finished = time.Now().Add(-maxDepthResultAge - time.Second)
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)
	c.Check(s.client.reorgs.Load(), Equals, uint64(0))
	s.client.wg.Wait()
}

// A deposit re-orged back to the mempool that then leaves it unmined (a
// conflicting tx was mined) is dropped by the finality check: the node's
// txindex still finds it in its stale block, and that block, the one the
// scan found it in, left the chain. No errata is sent, the observation is
// not final. The tx is untracked, so the scan reports it again if a block
// mines it later.
func (s *BCHSuite) TestReOrgToMempoolThenGoneDropped(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	deck, deposit := s.reOrgToMempool(c, 170)
	s.tipAt(171 + deck.ConfirmationRequired)
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)

	// double spent: out of the mempool, in no block of the chain
	delete(s.node.mempool, deposit.Txid)
	c.Check(s.status(deck), Equals, reorg.TxStatusErrata)
	c.Check(s.txBlock(c, deposit.Txid), IsNil)
	c.Check(errataQueue, HasLen, 0)

	// a later block mines it after all: the scan reports it again
	next := 172 + deck.ConfirmationRequired
	for h := int64(173); h < next; h++ {
		s.setBlock(h)
	}
	s.canonicalMeta(c, s.node.blocks[next-1])
	mined := s.setBlock(next, deposit)
	decks := s.fetchAll(c, next)
	c.Assert(decks, HasLen, 1)
	c.Check(txIDsOf(decks[0]), DeepEquals, []string{deposit.Txid})
	c.Check(decks[0].TxArray[0].BlockHeight, Equals, next)
	c.Check(s.txBlock(c, deposit.Txid), DeepEquals, &utxo.TxBlock{Height: next, BlockHash: mined.Hash})
	c.Check(errataQueue, HasLen, 0)
	s.client.wg.Wait()
}

// A deposit re-orged out and double spent at once never enters the mempool,
// and Bitcoin Cash Node's txindex keeps its entry: getrawtransaction finds it
// in its stale block with no confirmations. The re-org pass does not take
// that for the tx: the rescan did not find it in the new chain and the
// index has the node's tip, so it reports it as errata (and removes it from
// the block meta). The observer drops it from its deck, and the honest
// deposit of the deck, mined in the new block, is final.
func (s *BCHSuite) TestReOrgDoubleSpentStaleIndexErrata(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	const base = 190
	s.canonicalMeta(c, s.setBlock(base))
	doubleSpent, _ := s.deposit(c, 1)
	honest, _ := s.deposit(c, 2)
	s.setBlock(base+1, doubleSpent, honest)
	decks := s.fetchAll(c, base+1)
	c.Assert(decks, HasLen, 1)
	deck := decks[0]
	c.Assert(deck.TxArray, HasLen, 2)
	deck.ConfirmationRequired = s.client.GetConfirmationCount(deck)
	confirm := deck.ConfirmationRequired
	c.Assert(confirm > 0, Equals, true)
	for _, item := range deck.TxArray {
		s.client.OnObservedTxIn(*item, base+1)
	}

	// the new chain: base+1 holds the honest deposit only, the other one was
	// double spent and is in no mempool
	replaced := &blockResult{Hash: fmt.Sprintf("%064x", 3_000_000+base+1), Height: base + 1, PreviousHash: s.node.blocks[base].Hash, Tx: []txResult{honest}}
	s.node.addBlock(replaced)
	s.node.addBlock(&blockResult{Hash: fmt.Sprintf("%064x", 1_000_000+base+2), Height: base + 2, PreviousHash: replaced.Hash})
	stale, err := s.client.rpc.getRawTransactionVerbose(doubleSpent.Txid)
	c.Assert(err, IsNil)
	c.Check(stale.BlockHash, Equals, fmt.Sprintf("%064x", 1_000_000+base+1))
	c.Check(stale.Confirmations, Equals, uint64(0))
	s.fetchAll(c, base+2)
	c.Assert(errataQueue, HasLen, 1)
	errata := <-errataQueue
	c.Check(errata.Height, Equals, int64(base+1))
	c.Check(errataIDs(errata), DeepEquals, []string{doubleSpent.Txid})
	meta, err := s.client.temporalStorage.GetBlockMeta(base + 1)
	c.Assert(err, IsNil)
	c.Check(meta.CustomerTransactions, DeepEquals, []string{honest.Txid})

	// the rescan found the honest deposit in the new block
	c.Check(s.txBlock(c, honest.Txid), DeepEquals, &utxo.TxBlock{Height: base + 1, BlockHash: replaced.Hash})

	// the observer drops the errata tx from its deck; the honest deposit is
	// not checked before the deck has its confirmations, then final
	deck.TxArray = []*stypes.TxInItem{deck.TxArray[1]}
	c.Assert(deck.TxArray[0].Tx, Equals, honest.Txid)
	s.tipAt(base + confirm)
	c.Check(s.finality(deck), IsNil)
	s.tipAt(base + 1 + confirm)
	c.Check(s.finality(deck), DeepEquals, []reorg.TxCheckStatus{reorg.TxStatusConfirmed})
	c.Check(errataQueue, HasLen, 0)
	s.client.wg.Wait()
}

// An observed tx with no known block (none is recorded: these decks are not
// from the scan) that the node has in neither the chain nor the mempool,
// and that the block at its observed height does not hold, is not dropped
// on one lookup, nor while the tip has not moved: the index may be about to
// show it mined again. Once the index shows it mined, its confirmations
// count from there. One that stays so is dropped once a lookup two heights
// later still finds it so.
func (s *BCHSuite) TestStaleIndexEntryMinedAgain(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	deposit, _ := s.deposit(c, 1)
	gone, _ := s.deposit(c, 1)
	s.setBlock(200, deposit, gone)
	deckOf := func(tx txResult) stypes.TxIn {
		return stypes.TxIn{Chain: common.BCHChain, ConfirmationRequired: 2, TxArray: []*stypes.TxInItem{{BlockHeight: 200, Tx: tx.Txid}}}
	}
	deck, goneDeck := deckOf(deposit), deckOf(gone)
	// block 200 left the chain
	s.node.addBlock(&blockResult{Hash: fmt.Sprintf("%064x", 3_000_000+200), Height: 200, PreviousHash: fmt.Sprintf("%064x", 1_000_000+199)})
	s.tipAt(202)
	for _, d := range []stypes.TxIn{deck, deck, goneDeck, goneDeck} {
		c.Check(s.status(d), Equals, reorg.TxStatusUnknown)
	}
	c.Check(s.unproven(deposit.Txid), Equals, true)
	c.Check(s.unproven(gone.Txid), Equals, true)

	// mined again in 203: no longer unproven, its confirmations count from 203
	s.setBlock(203, deposit)
	s.tipAt(203)
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)
	c.Check(s.unproven(deposit.Txid), Equals, false)
	c.Check(s.status(goneDeck), Equals, reorg.TxStatusUnknown)
	s.tipAt(204)
	c.Check(s.status(goneDeck), Equals, reorg.TxStatusErrata)
	c.Check(s.unproven(gone.Txid), Equals, false)
	s.tipAt(205)
	c.Check(s.status(deck), Equals, reorg.TxStatusConfirmed)
	c.Check(errataQueue, HasLen, 0)
}

// Review of !887 (client.go:1772): a deposit re-orged out of 241, out of the
// mempool, and mined again in 248, while the node's txindex keeps pointing at
// its stale block of 241, then loses the entry altogether, for longer than
// any grace. The scan finds it in 248 and records that block, which stays in
// the chain: the deposit is never dropped nor reported as errata, however
// long the index lags (it was reported gone at 250, and the errata sent by
// the scan of 251). Its deck is final once the index shows it deep enough,
// counted from 248.
func (s *BCHSuite) TestStaleIndexReMinedSeenByScanner(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	const base = 240
	deck, deposit := s.reOrgToMempool(c, base)
	// the blocks of observed txs are kept as long as on a node (see
	// TestTxBlockPruned)
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 72
	confirm := deck.ConfirmationRequired
	tip := base + 1 + confirm
	for h := int64(base + 3); h <= tip; h++ {
		s.setBlock(h)
		c.Check(s.fetchAll(c, h), HasLen, 0)
	}
	s.tipAt(tip)
	// in the mempool when the window opens
	c.Check(s.status(deck), Equals, reorg.TxStatusUnknown)

	// mined again in tip+1 and out of the mempool; the index has not caught up
	minedAt := tip + 1
	mined := s.setBlock(minedAt, deposit)
	delete(s.node.mempool, deposit.Txid)
	s.node.lagIndex(deposit.Txid, fmt.Sprintf("%064x", 1_000_000+base+1))
	// the scan finds it in tip+1, already observed: no new deck, its block
	// recorded
	c.Check(s.fetchAll(c, minedAt), HasLen, 0)
	c.Check(s.txBlock(c, deposit.Txid), DeepEquals, &utxo.TxBlock{Height: minedAt, BlockHash: mined.Hash})

	// the index lags for 12 blocks, the last ones without the entry at all
	for h := minedAt; h <= minedAt+12; h++ {
		if h > minedAt {
			s.setBlock(h)
			c.Check(s.fetchAll(c, h), HasLen, 0)
		}
		s.tipAt(h)
		if h == minedAt+6 {
			s.node.txFail[deposit.Txid] = notFound("No such mempool or blockchain transaction. Use gettransaction for wallet transactions.")
		}
		c.Check(s.status(deck), Equals, reorg.TxStatusUnknown, Commentf("height %d", h))
		c.Check(errataQueue, HasLen, 0, Commentf("errata sent at height %d", h))
	}
	// the index catches up: final
	delete(s.node.txFail, deposit.Txid)
	s.node.lagIndex(deposit.Txid, "")
	c.Check(s.status(deck), Equals, reorg.TxStatusConfirmed)
	c.Check(errataQueue, HasLen, 0)
	s.client.wg.Wait()
}

// The observer checks finality under the lock it holds for the decks of
// every chain. A node that does not answer must not hold it: the lookup
// gives up after confirmationLookupTimeout, the tx is held, and nothing is
// dropped. Once the node answers, the lookups give their answers again.
func (s *BCHSuite) TestConfirmationLookupBounded(c *C) {
	s.client.confirmationLookupTimeout = 200 * time.Millisecond
	mined, _ := s.deposit(c, 1)
	s.setBlock(180, mined)
	// the node has no such tx, and it has no known block
	gone := nextTxID()
	deck := func(tx string) stypes.TxIn {
		return stypes.TxIn{Chain: common.BCHChain, ConfirmationRequired: 6, TxArray: []*stypes.TxInItem{{BlockHeight: 180, Tx: tx}}}
	}
	s.tipAt(186)

	gate := make(chan struct{})
	var once sync.Once
	answer := func() {
		once.Do(func() {
			s.node.mu.Lock()
			s.node.rawTxGate = nil
			s.node.mu.Unlock()
			close(gate)
		})
	}
	s.node.mu.Lock()
	s.node.rawTxGate = gate
	s.node.mu.Unlock()
	// the node answers after 3s at the latest, so a lookup that waits for it
	// returns
	time.AfterFunc(3*time.Second, answer)
	defer answer()

	for _, tx := range []string{mined.Txid, gone, gone} {
		start := time.Now()
		c.Check(s.status(deck(tx)), Equals, reorg.TxStatusUnknown, Commentf("%s", tx))
		took := time.Since(start)
		c.Check(took < time.Second, Equals, true, Commentf("%s took %s", tx, took))
	}
	c.Check(s.unproven(gone), Equals, false)

	answer()
	status := reorg.TxStatusUnknown
	for i := 0; i < 50 && status != reorg.TxStatusConfirmed; i++ {
		status = s.status(deck(mined.Txid))
	}
	c.Check(status, Equals, reorg.TxStatusConfirmed)
	for i := 0; i < 50 && !s.unproven(gone); i++ {
		c.Check(s.status(deck(gone)), Equals, reorg.TxStatusUnknown)
	}
	c.Check(s.unproven(gone), Equals, true)
	// dropped once the tip moved past the grace
	s.tipAt(186 + unprovenTxGraceBlocks)
	c.Check(s.status(deck(gone)), Equals, reorg.TxStatusErrata)
}

// A node slower than confirmationLookupTimeout: the check gives up waiting,
// the lookups finish meanwhile, and the next check uses their answers
// instead of throwing them away and starting new ones. ConfirmationCountReady
// starts the lookups of a deck together, so they all run while the first
// one is waited for.
func (s *BCHSuite) TestSlowConfirmationLookupKept(c *C) {
	s.client.confirmationLookupTimeout = 100 * time.Millisecond
	first, _ := s.deposit(c, 1)
	second, _ := s.deposit(c, 2)
	third, _ := s.deposit(c, 3)
	s.setBlock(210, first, second, third)
	s.tipAt(220)
	deck := stypes.TxIn{Chain: common.BCHChain, ConfirmationRequired: 6}
	for _, tx := range []txResult{first, second, third} {
		deck.TxArray = append(deck.TxArray, &stypes.TxInItem{BlockHeight: 210, Tx: tx.Txid})
	}
	s.node.mu.Lock()
	s.node.rawTxDelay = 400 * time.Millisecond
	s.node.mu.Unlock()
	defer func() {
		s.node.mu.Lock()
		s.node.rawTxDelay = 0
		s.node.mu.Unlock()
	}()

	unknown := []reorg.TxCheckStatus{reorg.TxStatusUnknown, reorg.TxStatusUnknown, reorg.TxStatusUnknown}
	start := time.Now()
	c.Check(s.finality(deck), DeepEquals, unknown)
	took := time.Since(start)
	// one timeout per tx at most, less than one lookup per tx
	c.Check(took < 600*time.Millisecond, Equals, true, Commentf("took %s", took))

	// the lookups finish after the call gave up
	finished := func() int {
		n := 0
		s.client.depthLookups.Range(func(_, v any) bool {
			l, ok := v.(*depthLookup)
			if !ok {
				return true
			}
			select {
			case <-l.done:
				n++
			default:
			}
			return true
		})
		return n
	}
	for i := 0; i < 100 && finished() < 3; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	c.Check(s.node.callCount("getrawtransaction"), Equals, 3)
	s.node.resetCalls()

	// their answers are used: ready, without asking the node again
	start = time.Now()
	c.Check(s.finality(deck), DeepEquals, []reorg.TxCheckStatus{reorg.TxStatusConfirmed, reorg.TxStatusConfirmed, reorg.TxStatusConfirmed})
	took = time.Since(start)
	c.Check(took < 300*time.Millisecond, Equals, true, Commentf("took %s", took))
	c.Check(s.node.callCount("getrawtransaction"), Equals, 0)
	// claimed: the next call asks the node again
	pending := 0
	s.client.depthLookups.Range(func(_, _ any) bool {
		pending++
		return true
	})
	c.Check(pending, Equals, 0)
}

// A rescanned deck that cannot be handed to the observer leaves the re-org
// uncommitted and no tx of the scan tracked, so the retry reports them.
func (s *BCHSuite) TestReOrgRescanNotSentRetried(c *C) {
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	s.client.globalErrataQueue = make(chan stypes.ErrataBlock, 10)
	s.canonicalMeta(c, s.setBlock(140))
	s.staleMeta(c, 141)
	rescanned, _ := s.deposit(c, 1)
	current, _ := s.deposit(c, 2)
	s.setBlock(141, rescanned)
	s.setBlock(142, current)

	s.client.globalTxsQueue = nil
	_, err := s.client.FetchTxs(142, 142)
	c.Assert(err, NotNil)
	c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%v", err))
	meta, err := s.client.temporalStorage.GetBlockMeta(141)
	c.Assert(err, IsNil)
	c.Check(meta.BlockHash, Equals, fmt.Sprintf("%064x", 2_000_141))

	s.client.globalTxsQueue = s.txQueue
	decks := s.fetchAll(c, 142)
	c.Assert(decks, HasLen, 2)
	c.Check(txIDsOf(decks[0]), DeepEquals, []string{rescanned.Txid})
	c.Check(txIDsOf(decks[1]), DeepEquals, []string{current.Txid})
	s.client.wg.Wait()
}

// unknownReOrg sets up a re-org of height base+1 whose stored meta records a
// tx that left the chain and one whose lookup fails without an answer.
func (s *BCHSuite) unknownReOrg(c *C, base int64) (gone, unknown string, tip int64) {
	s.client.cfg.BlockScanner.MaxReorgRescanBlocks = 10
	s.canonicalMeta(c, s.setBlock(base))
	gone, unknown = nextTxID(), nextTxID()
	s.staleMeta(c, base+1, gone, unknown)
	s.setBlock(base + 1)
	s.setBlock(base + 2)
	s.node.txFail[unknown] = btcjson.NewRPCError(btcjson.ErrRPCMisc, "database read failure")
	return gone, unknown, base + 2
}

// checkReOrgPending checks that a failed re-org left its height as it was.
func (s *BCHSuite) checkReOrgPending(c *C, height int64, errataQueue chan stypes.ErrataBlock, txs ...string) {
	c.Check(errataQueue, HasLen, 0)
	meta, err := s.client.temporalStorage.GetBlockMeta(height)
	c.Assert(err, IsNil)
	c.Check(meta.BlockHash, Equals, fmt.Sprintf("%064x", 2_000_000+height))
	c.Check(meta.CustomerTransactions, DeepEquals, txs)
}

func errataIDs(errata stypes.ErrataBlock) []string {
	var ids []string
	for _, tx := range errata.Txs {
		ids = append(ids, tx.TxID.String())
	}
	return ids
}

// A re-orged tx whose lookup gives no answer keeps the whole re-org pending:
// no errata, no new block hash. Once the node answers, the retry detects the
// re-org again and reports every tx that left the chain.
func (s *BCHSuite) TestReOrgUnknownTxRetried(c *C) {
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	gone, unknown, tip := s.unknownReOrg(c, 110)

	_, err := s.client.FetchTxs(tip, tip)
	c.Assert(err, NotNil)
	c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%v", err))
	s.checkReOrgPending(c, tip-1, errataQueue, gone, unknown)
	// still pending on the next scan
	_, err = s.client.FetchTxs(tip, tip)
	c.Assert(err, NotNil)
	s.checkReOrgPending(c, tip-1, errataQueue, gone, unknown)

	delete(s.node.txFail, unknown)
	_, err = s.client.FetchTxs(tip, tip)
	c.Assert(err, IsNil)
	c.Assert(errataQueue, HasLen, 1)
	errata := <-errataQueue
	c.Check(errata.Height, Equals, tip-1)
	c.Check(errataIDs(errata), DeepEquals, []string{gone, unknown})
	meta, err := s.client.temporalStorage.GetBlockMeta(tip - 1)
	c.Assert(err, IsNil)
	c.Check(meta.BlockHash, Equals, s.node.blocks[tip-1].Hash)
	c.Check(meta.CustomerTransactions, HasLen, 0)
	s.client.wg.Wait()
}

// The pending re-org check survives a restart: it is the stored block meta,
// not state in memory.
func (s *BCHSuite) TestReOrgUnknownTxRetriedAfterRestart(c *C) {
	path := filepath.Join(c.MkDir(), "temporal")
	open := func() *leveldb.DB {
		db, err := leveldb.OpenFile(path, nil)
		c.Assert(err, IsNil)
		ts, err := utxo.NewTemporalStorage(db, 0)
		c.Assert(err, IsNil)
		s.client.temporalStorage = ts
		return db
	}
	db := open()
	errataQueue := make(chan stypes.ErrataBlock, 10)
	s.client.globalErrataQueue = errataQueue
	gone, unknown, tip := s.unknownReOrg(c, 120)

	_, err := s.client.FetchTxs(tip, tip)
	c.Assert(err, NotNil)
	s.checkReOrgPending(c, tip-1, errataQueue, gone, unknown)
	s.client.wg.Wait()
	c.Assert(db.Close(), IsNil)

	// restart: the storage is reopened and the client keeps no other state
	db = open()
	defer db.Close()
	s.client.asgardCache.Store(nil)
	delete(s.node.txFail, unknown)
	_, err = s.client.FetchTxs(tip, tip)
	c.Assert(err, IsNil)
	c.Assert(errataQueue, HasLen, 1)
	c.Check(errataIDs(<-errataQueue), DeepEquals, []string{gone, unknown})
	meta, err := s.client.temporalStorage.GetBlockMeta(tip - 1)
	c.Assert(err, IsNil)
	c.Check(meta.BlockHash, Equals, s.node.blocks[tip-1].Hash)
	s.client.wg.Wait()
}

// THORNode bitcoincash_test.go TestIgnoreTx, adapted.
func (s *BCHSuite) TestIgnoreTx(c *C) {
	const height = 100
	_, userScript, _ := s.newUser(c)
	prev := nextTxID()
	valid := func() txResult {
		return txResult{
			Vin:  []vinResult{{Txid: prev, Vout: 0}},
			Vout: []voutResult{scriptOut(0.12345678, 0, userScript, "pubkeyhash"), memoOut(1, "consolidate")},
		}
	}
	tx := valid()
	c.Check(s.client.ignoreTx(&tx, height), Equals, false)

	// lock time after the current height
	tx = valid()
	tx.LockTime = height + 1
	c.Check(s.client.ignoreTx(&tx, height), Equals, true)
	// lock time at the current height (wallets set it for memoless deposits)
	tx.LockTime = height
	c.Check(s.client.ignoreTx(&tx, height), Equals, false)

	// no outputs, no inputs, coinbase input
	tx = valid()
	tx.Vout = nil
	c.Check(s.client.ignoreTx(&tx, height), Equals, true)
	tx = valid()
	tx.Vin = nil
	c.Check(s.client.ignoreTx(&tx, height), Equals, true)
	tx = valid()
	tx.Vin = []vinResult{{Coinbase: "03a08601"}}
	c.Check(s.client.ignoreTx(&tx, height), Equals, true)

	// no output carries value
	tx = valid()
	tx.Vout[0].Value = 0
	c.Check(s.client.ignoreTx(&tx, height), Equals, true)

	// an amount that is not a valid BCH amount
	tx = valid()
	tx.Vout[0].Value = -1
	c.Check(s.client.ignoreTx(&tx, height), Equals, true)

	// ten outputs with value plus two OP_RETURN are allowed, eleven are not
	tx = valid()
	tx.Vout = nil
	for i := 0; i < 10; i++ {
		tx.Vout = append(tx.Vout, scriptOut(0.001, uint32(i), userScript, "pubkeyhash"))
	}
	tx.Vout = append(tx.Vout, memoOut(10, "a"), memoOut(11, "b"))
	c.Check(s.client.ignoreTx(&tx, height), Equals, false)
	tx.Vout[10] = scriptOut(0.001, 10, userScript, "pubkeyhash")
	c.Check(s.client.ignoreTx(&tx, height), Equals, true)
	tx.Vout = append(tx.Vout, memoOut(12, "c"))
	c.Check(s.client.ignoreTx(&tx, height), Equals, true)
}

// THORNode bitcoincash_test.go TestGetGas, adapted: gas is the sum of the
// inputs minus the sum of the outputs, OP_RETURN outputs included.
func (s *BCHSuite) TestGetGas(c *C) {
	_, userScript, _ := s.newUser(c)
	prev := s.fundingTx(userScript, 0.19590108)
	tx := txResult{
		Vin:  []vinResult{{Txid: prev, Vout: 0}},
		Vout: []voutResult{scriptOut(0.12345678, 0, userScript, "pubkeyhash"), memoOut(1, "consolidate")},
	}
	gas, err := s.client.getGas(&tx)
	c.Assert(err, IsNil)
	c.Check(gas.Equals(common.Gas{common.NewCoin(common.BCHAsset, cosmos.NewUint(7244430))}), Equals, true, Commentf("%s", gas))

	// two inputs, two outputs with value
	prev2 := s.fundingTx(userScript, 1.5)
	tx = txResult{
		Vin: []vinResult{{Txid: prev, Vout: 0}, {Txid: prev2, Vout: 0}},
		Vout: []voutResult{
			scriptOut(0.00195384, 0, userScript, "pubkeyhash"),
			scriptOut(1.49655603, 1, s.vaultScript, "pubkeyhash"),
			memoOut(2, "consolidate"),
		},
	}
	gas, err = s.client.getGas(&tx)
	c.Assert(err, IsNil)
	c.Check(gas.Equals(common.Gas{common.NewCoin(common.BCHAsset, cosmos.NewUint(19739121))}), Equals, true, Commentf("%s", gas))

	// outputs above the inputs, an unknown input and a bad input id are errors
	tx.Vout[1].Value = 2
	_, err = s.client.getGas(&tx)
	c.Check(err, NotNil)
	tx = txResult{Vin: []vinResult{{Txid: nextTxID(), Vout: 0}}, Vout: []voutResult{scriptOut(0.1, 0, userScript, "pubkeyhash")}}
	_, err = s.client.getGas(&tx)
	c.Check(err, NotNil)
	tx.Vin[0].Txid = "not-a-hash"
	_, err = s.client.getGas(&tx)
	c.Check(err, NotNil)
}

// THORNode bitcoincash_test.go TestGetOutput, adapted: an inbound credits the
// first output to a vault wherever it is; a vault spend reports its first
// output to someone else; a consolidation its output back to the vault.
func (s *BCHSuite) TestGetOutput(c *C) {
	_, userScript, userAddr := s.newUser(c)
	vaultOut := func(n uint32) voutResult { return scriptOut(1.49655603, n, s.vaultScript, "pubkeyhash") }
	userOut := func(n uint32) voutResult { return scriptOut(0.00195384, n, userScript, "pubkeyhash") }
	opReturn := func(n uint32) voutResult { return memoOut(n, "consolidate") }

	for _, outs := range [][]voutResult{
		{userOut(0), vaultOut(1), opReturn(2)},
		{opReturn(0), userOut(1), vaultOut(2)},
		{userOut(0), opReturn(1), vaultOut(2)},
		{vaultOut(0), userOut(1), opReturn(2)},
	} {
		tx := txResult{Vin: []vinResult{{Txid: nextTxID()}}, Vout: outs}
		out, err := s.client.getOutput(userAddr, &tx, false)
		c.Assert(err, IsNil)
		c.Check(s.client.getAddressesFromScriptPubKey(out.ScriptPubKey), DeepEquals, []string{s.vaultAddr})
		c.Check(out.Value, Equals, 1.49655603)
	}

	// consolidation: the first output back to the vault
	tx := txResult{Vin: []vinResult{{Txid: nextTxID()}}, Vout: []voutResult{vaultOut(0), scriptOut(0.00195384, 1, s.vaultScript, "pubkeyhash"), opReturn(2)}}
	out, err := s.client.getOutput(s.vaultAddr, &tx, true)
	c.Assert(err, IsNil)
	c.Check(out.Value, Equals, 1.49655603)

	// vault spend: the payment, not the change, whatever the order
	tx = txResult{Vin: []vinResult{{Txid: nextTxID()}}, Vout: []voutResult{vaultOut(0), userOut(1), opReturn(2)}}
	out, err = s.client.getOutput(s.vaultAddr, &tx, false)
	c.Assert(err, IsNil)
	c.Check(s.client.getAddressesFromScriptPubKey(out.ScriptPubKey), DeepEquals, []string{userAddr})

	// no output to a vault, or only bare multisig outputs: nothing to observe
	key1, _, _ := s.newUser(c)
	key2, _, _ := s.newUser(c)
	multisig, err := txscript.NewScriptBuilder().AddOp(txscript.OP_1).
		AddData(key1.PubKey().SerializeCompressed()).AddData(key2.PubKey().SerializeCompressed()).
		AddOp(txscript.OP_2).AddOp(txscript.OP_CHECKMULTISIG).Script()
	c.Assert(err, IsNil)
	for _, outs := range [][]voutResult{
		{userOut(0), opReturn(1)},
		{scriptOut(0.1234565, 0, multisig, "multisig"), opReturn(1)},
	} {
		tx = txResult{Vin: []vinResult{{Txid: nextTxID()}}, Vout: outs}
		_, err = s.client.getOutput(userAddr, &tx, false)
		c.Check(errors.Is(err, btypes.ErrFailOutputMatchCriteria), Equals, true, Commentf("%v", err))
	}
}

// THORNode bitcoincash_test.go TestOnObservedTxIn, adapted: an observed tx is
// recorded in its block meta (customer or self) and a vault spend marks its
// outbound as signed.
func (s *BCHSuite) TestOnObservedTxIn(c *C) {
	_, _, userAddr := s.newUser(c)
	inbound := stypes.TxInItem{
		BlockHeight: 1, Tx: nextTxID(), Sender: userAddr, To: s.vaultAddr,
		Coins: common.Coins{common.NewCoin(common.BCHAsset, cosmos.NewUint(123456789))},
		Memo:  "MEMO", ObservedVaultPubKey: s.vault,
	}
	// an existing block meta
	c.Assert(s.client.temporalStorage.SaveBlockMeta(1, utxo.NewBlockMeta(nextTxID(), 1, nextTxID())), IsNil)
	s.client.OnObservedTxIn(inbound, 1)
	meta, err := s.client.temporalStorage.GetBlockMeta(1)
	c.Assert(err, IsNil)
	c.Assert(meta, NotNil)
	c.Check(meta.CustomerTransactions, DeepEquals, []string{inbound.Tx})
	c.Check(meta.SelfTransactions, HasLen, 0)

	// no block meta yet: one is created
	outbound := s.outbound(userAddr, 50_000_000, "")
	spend := stypes.TxInItem{
		BlockHeight: 2, Tx: nextTxID(), Sender: s.vaultAddr, To: userAddr,
		Coins: outbound.Coins, Memo: outbound.Memo, ObservedVaultPubKey: s.vault,
	}
	c.Check(s.client.signerCacheManager.HasSigned(outbound.CacheHash()), Equals, false)
	s.client.OnObservedTxIn(spend, 2)
	meta, err = s.client.temporalStorage.GetBlockMeta(2)
	c.Assert(err, IsNil)
	c.Assert(meta, NotNil)
	c.Check(meta.SelfTransactions, DeepEquals, []string{spend.Tx})
	c.Check(meta.CustomerTransactions, HasLen, 0)
	c.Check(s.client.signerCacheManager.HasSigned(outbound.CacheHash()), Equals, true)
	c.Check(s.client.isSelfTransaction(spend.Tx), Equals, true)

	// two txs in one block
	second := inbound
	second.Tx = nextTxID()
	second.BlockHeight = 1
	s.client.OnObservedTxIn(second, 1)
	meta, err = s.client.temporalStorage.GetBlockMeta(1)
	c.Assert(err, IsNil)
	c.Check(meta.CustomerTransactions, DeepEquals, []string{inbound.Tx, second.Tx})

	// an invalid tx id records nothing
	bad := inbound
	bad.Tx = "not-a-hash"
	s.client.OnObservedTxIn(bad, 3)
	meta, err = s.client.temporalStorage.GetBlockMeta(3)
	c.Assert(err, IsNil)
	c.Check(meta, IsNil)
}

// THORNode TestIsSelfTransaction, adapted.
func (s *BCHSuite) TestIsSelfTransaction(c *C) {
	self := nextTxID()
	customer := nextTxID()
	meta := utxo.NewBlockMeta(nextTxID(), 5, nextTxID())
	meta.AddSelfTransaction(self)
	meta.AddCustomerTransaction(customer)
	c.Assert(s.client.temporalStorage.SaveBlockMeta(5, meta), IsNil)
	c.Check(s.client.isSelfTransaction(self), Equals, true)
	c.Check(s.client.isSelfTransaction(strings.ToUpper(self)), Equals, true)
	c.Check(s.client.isSelfTransaction(customer), Equals, false)
	c.Check(s.client.isSelfTransaction(nextTxID()), Equals, false)
}
