package zcash

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/btcsuite/btcd/btcjson"
	"github.com/prometheus/client_golang/prometheus/testutil"
	. "gopkg.in/check.v1"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// vaultShieldedPayout is a vault payout to a shielded address whose inputs add up to
// exactly the amount plus the fee, so it has no transparent output at all. It has
// the shape of mainnet tx c38ffc5d6f774ebc8fd4bc60877f723ee1b3b67df625dabfeaa2226c0095571a,
// which the observer dropped, so the payout was rescheduled and paid again.
type vaultShieldedPayout struct {
	prevoutID string
	tx        rpc.TxVerbose
	recipient string
	amount    uint64
	fee       uint64
	memo      string
}

func newVaultShieldedPayout(prevoutID string) vaultShieldedPayout {
	const (
		amount = uint64(8_157_707_904)
		fee    = uint64(90_000)
	)
	return vaultShieldedPayout{
		prevoutID: prevoutID,
		tx: rpc.TxVerbose{
			Txid:            strings.Repeat("c3", 32),
			Hex:             "feedbeef",
			Version:         5,
			Vin:             []rpc.Vin{{Txid: prevoutID, Vout: 0}},
			ValueBalanceZat: -int64(amount),
			VShieldedOutput: []interface{}{map[string]interface{}{"sapling": true}},
		},
		recipient: "zregtestsapling1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqy8h73kr",
		amount:    amount,
		fee:       fee,
		memo:      "OUT:" + strings.Repeat("AB", 32),
	}
}

// withVaultShieldedPayoutRPC serves the payout's prevout with the given script, or
// fails its lookup with rpcErr when that is set.
func (s *ZcashSuite) withVaultShieldedPayoutRPC(c *C, payout vaultShieldedPayout, script string, rpcErr *rpcErrorResponse) func() {
	s.client.clearPrevoutCache()
	restore := s.lifecycleRPC(c, func(method string, params []json.RawMessage) (any, bool) {
		if method != "getrawtransaction" {
			return nil, false
		}
		var id string
		c.Assert(json.Unmarshal(params[0], &id), IsNil)
		c.Assert(id, Equals, payout.prevoutID)
		if rpcErr != nil {
			return *rpcErr, true
		}
		value := float64(payout.amount+payout.fee) / float64(zec.ZatoshisPerZEC)
		return btcjson.TxRawResult{
			Txid: payout.prevoutID,
			Vout: []btcjson.Vout{{N: 0, Value: value, ScriptPubKey: btcjson.ScriptPubKeyResult{Hex: script, Type: "pubkeyhash"}}},
		}, true
	})
	return func() {
		restore()
		s.client.clearPrevoutCache()
	}
}

// withDefaultVault makes the suite's default vault the only Asgard address and
// returns its address and P2PKH script.
func (s *ZcashSuite) withDefaultVault(c *C) (string, string, func()) {
	vaultAddress := s.mustGetDefaultVaultAddress(c)
	keyStr := testnetVaultPubKeyStr
	if common.CurrentChainNetwork == common.MainNet {
		keyStr = mainnetVaultPubKeyStr
	}
	pk, err := common.NewPubKey(keyStr)
	c.Assert(err, IsNil)
	pkBytes, err := pk.Bytes()
	c.Assert(err, IsNil)
	script, err := createP2PKHScript(pkBytes)
	c.Assert(err, IsNil)

	originalCache := s.client.asgardCache.Load()
	s.client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{common.Address(vaultAddress)},
		FetchedAt: time.Now(),
	})
	return vaultAddress, script, func() { s.client.asgardCache.Store(originalCache) }
}

func (s *ZcashSuite) TestGetTxInObservesVaultShieldedPayoutWithoutChange(c *C) {
	const height = 3681237
	vaultAddress, script, restoreVault := s.withDefaultVault(c)
	defer restoreVault()
	payout := newVaultShieldedPayout(strings.Repeat("a1", 32))
	restoreRPC := s.withVaultShieldedPayoutRPC(c, payout, script, nil)
	defer restoreRPC()
	restoreDecrypt := stubShieldedOutputDecryptor(func([]byte, zec.Network, uint32) ([]zec.DecryptedShieldedOutput, error) {
		return []zec.DecryptedShieldedOutput{{
			Pool:    zec.ShieldedPoolSapling,
			Address: payout.recipient,
			Amount:  payout.amount,
			Memo:    payout.memo,
		}}, nil
	})
	defer restoreDecrypt()

	// It has no transparent output, but its vault input makes it an outbound, so
	// the ignore check keeps it.
	ignored, reason, ignoreErr := s.client.ignoreTx(&payout.tx, height)
	c.Assert(ignoreErr, IsNil)
	c.Assert(ignored, Equals, false, Commentf("ignored with reason: %s", reason))

	// It is observed with the decrypted recipient,
	// amount and memo, and the fee from the balance equation.
	item, err := s.client.getTxIn(&payout.tx, height, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(item, NotNil)
	c.Assert(item.Tx, Equals, payout.tx.Txid)
	c.Assert(item.Sender, Equals, vaultAddress)
	c.Assert(item.To, Equals, payout.recipient)
	c.Assert(item.Memo, Equals, payout.memo)
	c.Assert(item.Coins.Equals(common.Coins{common.NewCoin(common.ZECAsset, cosmos.NewUint(payout.amount))}), Equals, true)
	c.Assert(item.Gas.Equals(common.Gas{common.NewCoin(common.ZECAsset, cosmos.NewUint(payout.fee))}), Equals, true)
}

func (s *ZcashSuite) TestGetTxInIgnoresStrangerShieldingTx(c *C) {
	const height = 3681237
	_, _, restoreVault := s.withDefaultVault(c)
	defer restoreVault()
	payout := newVaultShieldedPayout(strings.Repeat("b2", 32))
	strangerScript, err := createP2PKHScript([]byte("not a vault key"))
	c.Assert(err, IsNil)
	restoreRPC := s.withVaultShieldedPayoutRPC(c, payout, strangerScript, nil)
	defer restoreRPC()
	restoreDecrypt := stubShieldedOutputDecryptor(func([]byte, zec.Network, uint32) ([]zec.DecryptedShieldedOutput, error) {
		c.Fatal("a stranger's shielding tx must not be decrypted")
		return nil, nil
	})
	defer restoreDecrypt()

	ignored, reason, ignoreErr := s.client.ignoreTx(&payout.tx, height)
	c.Assert(ignoreErr, IsNil)
	c.Assert(ignored, Equals, true)
	c.Assert(reason, Equals, "shielded tx without asgard vout")

	item, err := s.client.getTxIn(&payout.tx, height, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(item, IsNil)
}

func (s *ZcashSuite) TestGetTxInRetriesVaultCheckOnRPCWarmup(c *C) {
	const height = 3681237
	_, script, restoreVault := s.withDefaultVault(c)
	defer restoreVault()
	payout := newVaultShieldedPayout(strings.Repeat("c4", 32))
	warmup := rpcErrorResponse{int(btcjson.ErrRPCInWarmup), "Loading block index"}
	restoreRPC := s.withVaultShieldedPayoutRPC(c, payout, script, &warmup)
	defer restoreRPC()

	// A sender that cannot be read yet fails the block, so the scanner retries it
	// instead of skipping what may be a vault payout.
	item, err := s.client.getTxIn(&payout.tx, height, s.testVersion(c))
	c.Assert(item, IsNil)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, errZcashScanRetry), Equals, true)
}

// A vault payout kept by the ignore check but whose shielded recipient cannot
// be recovered is still dropped, but loudly: an Error log and a counter, since
// MAYA will not see the outbound and may pay it again.
func (s *ZcashSuite) TestGetTxInCountsUnobservedVaultSpend(c *C) {
	const height = 3681237
	_, script, restoreVault := s.withDefaultVault(c)
	defer restoreVault()
	payout := newVaultShieldedPayout(strings.Repeat("d5", 32))
	restoreRPC := s.withVaultShieldedPayoutRPC(c, payout, script, nil)
	defer restoreRPC()
	restoreDecrypt := stubShieldedOutputDecryptor(func([]byte, zec.Network, uint32) ([]zec.DecryptedShieldedOutput, error) {
		return nil, errors.New("unknown branch")
	})
	defer restoreDecrypt()

	counter := s.client.m.GetCounter(metrics.VaultSpendUnobserved(common.ZECChain))
	c.Assert(counter, NotNil)
	before := testutil.ToFloat64(counter)
	item, err := s.client.getTxIn(&payout.tx, height, s.testVersion(c))
	c.Assert(err, IsNil)
	c.Assert(item, IsNil)
	c.Check(testutil.ToFloat64(counter), Equals, before+1)
}

// The block scan retries the whole block while a shielded tx's sender cannot
// be resolved, so a vault payout in it is never skipped; once the prevout can
// be read, the payout is observed.
func (s *ZcashSuite) TestExtractTxsRetriesBlockUntilVaultSenderResolves(c *C) {
	const height = 3681237
	vaultAddress, script, restoreVault := s.withDefaultVault(c)
	defer restoreVault()
	payout := newVaultShieldedPayout(strings.Repeat("e6", 32))
	block := &rpc.BlockWithTx{Block: rpc.Block{Height: height}, Tx: []rpc.TxVerbose{payout.tx}}
	restoreDecrypt := stubShieldedOutputDecryptor(func([]byte, zec.Network, uint32) ([]zec.DecryptedShieldedOutput, error) {
		return []zec.DecryptedShieldedOutput{{
			Pool:    zec.ShieldedPoolSapling,
			Address: payout.recipient,
			Amount:  payout.amount,
			Memo:    payout.memo,
		}}, nil
	})
	defer restoreDecrypt()

	for _, rpcErr := range []rpcErrorResponse{
		{int(btcjson.ErrRPCInWarmup), "Loading block index"},
		{int(btcjson.ErrRPCNoTxInfo), "No such mempool or blockchain transaction"},
	} {
		restoreRPC := s.withVaultShieldedPayoutRPC(c, payout, script, &rpcErr)
		txIn, err := s.client.extractTxs(block)
		restoreRPC()
		c.Assert(err, NotNil, Commentf("%s", rpcErr.message))
		c.Check(btypes.IsRetryableBlockScanError(err), Equals, true, Commentf("%v", err))
		c.Check(txIn.TxArray, HasLen, 0)
	}

	restoreRPC := s.withVaultShieldedPayoutRPC(c, payout, script, nil)
	defer restoreRPC()
	txIn, err := s.client.extractTxs(block)
	c.Assert(err, IsNil)
	c.Assert(txIn.TxArray, HasLen, 1)
	c.Check(txIn.TxArray[0].Tx, Equals, payout.tx.Txid)
	c.Check(txIn.TxArray[0].Sender, Equals, vaultAddress)
	c.Check(txIn.TxArray[0].To, Equals, payout.recipient)
	c.Check(txIn.TxArray[0].Memo, Equals, payout.memo)
}
