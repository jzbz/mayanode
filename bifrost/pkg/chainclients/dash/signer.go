package dash

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/btcsuite/btcd/btcec"
	btcdjson "github.com/btcsuite/btcd/btcjson"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	"github.com/hashicorp/go-multierror"
	"gitlab.com/mayachain/dashd-go/btcjson"
	"gitlab.com/mayachain/dashd-go/btcutil"
	"gitlab.com/mayachain/dashd-go/chaincfg"
	"gitlab.com/mayachain/dashd-go/chaincfg/chainhash"
	"gitlab.com/mayachain/dashd-go/mempool"
	dashtxscript "gitlab.com/mayachain/dashd-go/txscript"
	"gitlab.com/mayachain/dashd-go/wire"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/reorg"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	bifrosttxscript "gitlab.com/mayachain/mayanode/bifrost/txscript/txscript"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

const (
	EstimatedDashGasRate = 8
	// MinUTXOConfirmation UTXO that has less confirmation then this will not be spent , unless it is yggdrasil
	MinUTXOConfirmation   = 1
	defaultMaxDASHFeeRate = btcutil.SatoshiPerBitcoin * 10
	maxUTXOsToSpend       = 15
	// maxMempoolChainLength is dashd's default -limitancestorcount and
	// -limitdescendantcount, inherited from Bitcoin Core (each count includes the
	// tx itself)
	maxMempoolChainLength = 25
)

func getDASHPrivateKey(key cryptotypes.PrivKey) (*btcec.PrivateKey, error) {
	privateKey, _ := btcec.PrivKeyFromBytes(btcec.S256(), key.Bytes())
	return privateKey, nil
}

func (c *Client) getChainCfg() *chaincfg.Params {
	cn := common.CurrentChainNetwork
	switch cn {
	case common.MockNet:
		return &chaincfg.RegressionNetParams
	case common.TestNet:
		return &chaincfg.TestNet3Params
	case common.MainNet, common.StageNet:
		return &chaincfg.MainNetParams
	}
	return nil
}

func (c *Client) getGasCoin(vSize int64) common.Coin {
	return common.NewCoin(common.DASHAsset, cosmos.NewUint(uint64(EstimatedDashGasRate*vSize)))
}

func (c *Client) getMaximumUtxosToSpend() int64 {
	const mimirMaxUTXOsToSpend = `MaxUTXOsToSpend`
	utxosToSpend, err := c.bridge.GetMimir(mimirMaxUTXOsToSpend)
	if err != nil {
		c.logger.Err(err).Msg("fail to get MaxUTXOsToSpend")
	}
	if utxosToSpend <= 0 {
		utxosToSpend = maxUTXOsToSpend
	}
	return utxosToSpend
}

// getAllUtxos go through all the block meta in the local storage, it will spend all UTXOs in  block that might be evicted from local storage soon
// it also try to spend enough UTXOs that can add up to more than the given total
//
// Amounts are summed in satoshis: float64 sums of RPC amounts can be off by one
// satoshi from the sum of the outputs (THORNode 44cefa21d, 66cdfdf7c).
//
// When the eligible UTXOs do not cover total it returns an "insufficient
// available UTXOs" error rather than a short set (THORNode f79a1b781). A
// positive floor (at most total) relaxes that: when all eligible UTXOs together
// fall short of total but still cover floor, all of them are returned. An
// outbound's total includes its MaxGas, which only bounds the fee, so a vault
// holding less than amount + MaxGas may still pay amount + the actual fee;
// buildTx checks that once the fee is known (THORNode eaf7480a37). A floor of
// zero requires the full total.
func (c *Client) getUtxoToSpend(pubKey common.PubKey, total, floor btcutil.Amount) ([]btcjson.ListUnspentResult, error) {
	var result []btcjson.ListUnspentResult
	minConfirmation := 0
	utxosToSpend := c.getMaximumUtxosToSpend()
	utxos, err := c.getUTXOs(minConfirmation, MaximumConfirmation, pubKey)
	if err != nil {
		return nil, fmt.Errorf("fail to get UTXOs: %w", err)
	}
	// spend UTXO older to younger
	sort.SliceStable(utxos, func(i, j int) bool {
		if utxos[i].Confirmations > utxos[j].Confirmations {
			return true
		} else if utxos[i].Confirmations < utxos[j].Confirmations {
			return false
		}
		return utxos[i].TxID < utxos[j].TxID
	})
	var toSpend btcutil.Amount
	minUTXOAmt := btcutil.Amount(c.chain.DustThreshold().Uint64())
	// the outputs of one tx share its mempool chain, so its entry is read once
	chainAtLimit := make(map[string]bool)
	for _, item := range utxos {
		if !c.isValidUTXO(item.ScriptPubKey) {
			c.logger.Info().Msgf("invalid UTXO , can't spent it")
			continue
		}
		amt, amtErr := btcutil.NewAmount(item.Amount)
		if amtErr != nil || amt < 0 {
			c.logger.Error().Err(amtErr).Str("txid", item.TxID).Float64("amount", item.Amount).Msg("invalid UTXO amount, can't spend it")
			continue
		}
		if item.Confirmations < MinUTXOConfirmation || amt < minUTXOAmt {
			// use all UTXOs sent from asgard, regardless of confirmations or dust threshold
			if !c.isSelfTransaction(item.TxID) && !c.isFromAsgard(item.TxID) {
				continue
			}
			// spending an unconfirmed output whose mempool chain is already at the
			// daemon's limit fails at broadcast (-26 too-long-mempool-chain)
			if item.Confirmations == 0 {
				atLimit, seen := chainAtLimit[item.TxID]
				if !seen {
					// a failed lookup reads as not at the limit, and is not retried either
					atLimit = c.exceedsMempoolChainLimit(item.TxID)
					chainAtLimit[item.TxID] = atLimit
				}
				if atLimit {
					continue
				}
			}
		}

		result = append(result, item)
		toSpend += amt

		// in the scenario that there are too many unspent utxos available, make sure it doesn't spend too much
		// as too much UTXO will cause huge pressure on TSS, also make sure it will spend at least maxUTXOsToSpend
		// so the UTXOs will be consolidated
		if int64(len(result)) >= utxosToSpend && toSpend >= total {
			break
		}
	}

	// a short set only fails later, in buildTx, with a confusing negative balance
	if toSpend < total {
		if floor <= 0 || toSpend < floor {
			need := total
			if floor > 0 {
				need = floor
			}
			return nil, fmt.Errorf("insufficient available UTXOs: need %d, only have %d available from %d UTXOs (%d listed)",
				int64(need), int64(toSpend), len(result), len(utxos))
		}
		c.logger.Info().
			Int64("available", int64(toSpend)).
			Int64("total", int64(total)).
			Int64("floor", int64(floor)).
			Int("utxos", len(result)).
			Msg("eligible UTXOs cover the payment but not its full max gas, spending all of them")
	}
	return result, nil
}

// exceedsMempoolChainLimit reports whether a new tx spending an output of the given
// unconfirmed tx would break the daemon's mempool chain limit. The ancestor and
// descendant counts of getmempoolentry each include the tx itself, and the new tx
// adds one to the ancestors of its own chain and to the descendants of every
// ancestor, so the combined count is checked, as THORNode does (f79a1b781). If the
// entry cannot be read (the tx confirmed meanwhile) the output stays eligible.
func (c *Client) exceedsMempoolChainLimit(txID string) bool {
	entry, err := c.client.GetMempoolEntry(txID)
	if err != nil || entry == nil {
		c.logger.Debug().Err(err).Str("txid", txID).Msg("fail to get mempool entry")
		return false
	}
	if entry.AncestorCount+entry.DescendantCount < maxMempoolChainLength {
		return false
	}
	c.logger.Warn().
		Str("txid", txID).
		Int64("ancestor_count", entry.AncestorCount).
		Int64("descendant_count", entry.DescendantCount).
		Int64("limit", maxMempoolChainLength).
		Msg("skipping unconfirmed UTXO, its mempool chain is at the limit")
	return true
}

// isSelfTransaction check the block meta to see whether the transactions is broadcast by ourselves
// if the transaction is broadcast by ourselves, then we should be able to spend the UTXO even it is still in mempool
// as such we could daisy chain the outbound transaction
func (c *Client) isSelfTransaction(txID string) bool {
	bms, err := c.temporalStorage.GetBlockMetas()
	if err != nil {
		c.logger.Err(err).Msg("fail to get block metas")
		return false
	}
	for _, item := range bms {
		for _, tx := range item.SelfTransactions {
			if strings.EqualFold(tx, txID) {
				c.logger.Debug().Msgf("%s is self transaction", txID)
				return true
			}
		}
	}
	return false
}

// isFromAsgard returns true if the tx is from asgard and false if not or on error.
func (c *Client) isFromAsgard(txID string) bool {
	// lookup the txid
	hash, err := chainhash.NewHashFromStr(txID)
	if err != nil {
		c.logger.Error().Err(err).Str("txid", txID).Msg("fail to parse txid")
		return false
	}
	tx, err := c.client.GetRawTransactionVerbose(hash)
	if err != nil {
		c.logger.Error().Err(err).Str("txid", txID).Msg("fail to get tx")
		return false
	}

	// get the sender
	sender, err := c.getSender(tx)
	if err != nil {
		c.logger.Error().Err(err).Str("txid", txID).Msg("fail to get sender")
		return false
	}

	// check if the sender is an asgard address
	return c.isAsgardAddress(sender)
}

func (c *Client) getBlockHeight() (int64, error) {
	hash, err := c.client.GetBestBlockHash()
	if err != nil {
		return 0, fmt.Errorf("fail to get best block hash: %w", err)
	}
	blockInfo, err := c.client.GetBlockVerbose(hash)
	if err != nil {
		return 0, fmt.Errorf("fail to get the best block detail: %w", err)
	}
	return blockInfo.Height, nil
}

// vinsUnspent will return true if all the vins are unspent.
func (c *Client) vinsUnspent(tx stypes.TxOutItem, vins []*wire.TxIn) (bool, error) {
	// get all unspent utxos
	utxos, err := c.getUTXOs(0, MaximumConfirmation, tx.VaultPubKey)
	if err != nil {
		return false, fmt.Errorf("fail to get UTXOs: %w", err)
	}
	unspent := make(map[string]bool, len(utxos))
	for _, utxo := range utxos {
		key := fmt.Sprintf("%s-%d", utxo.TxID, utxo.Vout)
		unspent[key] = true
	}

	// return false if any vin is spent
	allUnspent := true
	for _, vin := range vins {
		key := fmt.Sprintf("%s-%d", vin.PreviousOutPoint.Hash.String(), vin.PreviousOutPoint.Index)
		if !unspent[key] {
			c.logger.Warn().
				Str("in_hash", tx.InHash.String()).
				Str("txid", vin.PreviousOutPoint.Hash.String()).
				Uint32("vout", vin.PreviousOutPoint.Index).
				Msg("vin is spent")
			allUnspent = false
		}
	}

	return allUnspent, nil
}

func (c *Client) getDASHPaymentAmount(tx stypes.TxOutItem) btcutil.Amount {
	amtToPay := btcutil.Amount(int64(tx.Coins.GetCoin(common.DASHAsset).Amount.Uint64()))
	if !tx.MaxGas.IsEmpty() {
		gasAmt := tx.MaxGas.ToCoins().GetCoin(common.DASHAsset).Amount
		amtToPay += btcutil.Amount(int64(gasAmt.Uint64()))
	}
	return amtToPay
}

// getSourceScript retrieve pay to addr script from tx source
func (c *Client) getSourceScript(tx stypes.TxOutItem) ([]byte, error) {
	sourceAddr, err := tx.VaultPubKey.GetAddress(common.DASHChain)
	if err != nil {
		return nil, fmt.Errorf("fail to get source address: %w", err)
	}

	addr, err := btcutil.DecodeAddress(sourceAddr.String(), c.getChainCfg())
	if err != nil {
		return nil, fmt.Errorf("fail to decode source address(%s): %w", sourceAddr.String(), err)
	}
	return dashtxscript.PayToAddrScript(addr)
}

// estimateTxSize will return the estimated size for a transaction with a given
// memo using an assumed format:
//
//	| Section              | Bytes                 |
//	|----------------------|-----------------------|
//	| version              |   4                   |
//	| input count          |   1                   |
//	| per input            | 147                   |
//	| output count         |   1                   |
//	| per output           |  34                   |
//	| memo output          |  11 + len(memo bytes) |
//	| locktime             |   4                   |
//
// https://dashcore.readme.io/docs/core-ref-transactions-raw-transaction-format
func (c *Client) estimateTxSize(memo string, txes []btcjson.ListUnspentResult) int64 {
	assumedOutputs := 1
	return int64(4 + 1 + (147 * len(txes)) + 1 + (34 * assumedOutputs) + 11 + len([]byte(memo)) + 4)
}

func (c *Client) buildTx(tx stypes.TxOutItem, sourceScript []byte) (*wire.MsgTx, map[string]int64, error) {
	// MaxGas is only a fee ceiling, so a vault short of amount + MaxGas may still
	// pay the actual fee; the balance check below rejects it if not.
	floor := btcutil.Amount(int64(tx.Coins.GetCoin(common.DASHAsset).Amount.Uint64()))
	txes, err := c.getUtxoToSpend(tx.VaultPubKey, c.getDASHPaymentAmount(tx), floor)
	if err != nil {
		return nil, nil, fmt.Errorf("fail to get unspent UTXO: %w", err)
	}
	redeemTx := wire.NewMsgTx(wire.TxVersion)
	totalAmt := int64(0)
	individualAmounts := make(map[string]int64, len(txes))
	for _, item := range txes {
		var txID *chainhash.Hash
		txID, err = chainhash.NewHashFromStr(item.TxID)
		if err != nil {
			return nil, nil, fmt.Errorf("fail to parse txID(%s): %w", item.TxID, err)
		}
		// double check that the utxo is still valid
		outputPoint := wire.NewOutPoint(txID, item.Vout)
		sourceTxIn := wire.NewTxIn(outputPoint, nil, nil)
		redeemTx.AddTxIn(sourceTxIn)
		var amt btcutil.Amount
		amt, err = btcutil.NewAmount(item.Amount)
		if err != nil {
			return nil, nil, fmt.Errorf("fail to parse amount(%f): %w", item.Amount, err)
		}
		totalAmt += int64(amt)
		individualAmounts[fmt.Sprintf("%s-%d", txID, item.Vout)] = int64(amt)
	}

	outputAddr, err := btcutil.DecodeAddress(tx.ToAddress.String(), c.getChainCfg())
	if err != nil {
		return nil, nil, fmt.Errorf("fail to decode next address: %w", err)
	}
	buf, err := dashtxscript.PayToAddrScript(outputAddr)
	if err != nil {
		return nil, nil, fmt.Errorf("fail to get pay to address script: %w", err)
	}

	total := btcutil.Amount(totalAmt)
	coinToCustomer := tx.Coins.GetCoin(common.DASHAsset)
	totalSize := c.estimateTxSize(tx.Memo, txes)

	// dashd has a default rule max fee rate should less than 0.1 DASH / kb
	// the MaxGas coming from MAYAChain doesn't follow this rule , thus the MaxGas might be over the limit
	// as such , signer need to double check, if the MaxGas is over the limit , just pay the limit
	// the rest paid to customer to make sure the total doesn't change

	// maxFee in sats
	maxFeeSats := totalSize * defaultMaxDASHFeeRate / 1024
	gasCoin := c.getGasCoin(totalSize)
	gasAmtSats := gasCoin.Amount.Uint64()

	// make sure the transaction fee is not more than 0.1 DASH / kb , otherwise it might reject the transaction
	if gasAmtSats > uint64(maxFeeSats) {
		diffSats := gasAmtSats - uint64(maxFeeSats) // in sats
		c.logger.Info().Msgf("gas amount: %d is larger than maximum fee: %d , diff: %d", gasAmtSats, uint64(maxFeeSats), diffSats)
		gasAmtSats = uint64(maxFeeSats)
	} else if gasAmtSats < c.minRelayFeeSats.Load() {
		minRelayFeeSats := c.minRelayFeeSats.Load()
		diffStats := minRelayFeeSats - gasAmtSats
		c.logger.Info().Msgf("gas amount: %d is less than min relay fee: %d, diff remove from customer: %d", gasAmtSats, minRelayFeeSats, diffStats)
		gasAmtSats = minRelayFeeSats
	}

	memo, err := mem.ParseMemo(common.LatestVersion, tx.Memo)
	if err != nil {
		return nil, nil, fmt.Errorf("fail to parse memo: %w", err)
	}

	// if the total gas spend is more than max gas , then we have to take away some from the amount pay to customer
	if !tx.MaxGas.IsEmpty() {
		maxGasCoin := tx.MaxGas.ToCoins().GetCoin(common.DASHAsset)
		if gasAmtSats > maxGasCoin.Amount.Uint64() {
			c.logger.Info().Msgf("max gas: %s, however estimated gas need %d", tx.MaxGas, gasAmtSats)
			gasAmtSats = maxGasCoin.Amount.Uint64()
		} else if gasAmtSats < maxGasCoin.Amount.Uint64() && memo.GetType() == mem.TxMigrate {
			// if the tx spend less gas then the estimated MaxGas , then the extra can be added to the coinToCustomer
			gap := maxGasCoin.Amount.Uint64() - gasAmtSats
			c.logger.Info().Msgf("max gas is: %s, however only: %d is required, gap: %d goes to the vault migrated to", tx.MaxGas, gasAmtSats, gap)
			coinToCustomer.Amount = coinToCustomer.Amount.Add(cosmos.NewUint(gap))
		}
	} else if memo.GetType() == mem.TxYggdrasilReturn || memo.GetType() == mem.TxConsolidate {
		gap := gasAmtSats
		c.logger.Info().Msgf("yggdrasil return asset or consolidate tx, need gas: %d", gap)
		coinToCustomer.Amount = common.SafeSub(coinToCustomer.Amount, cosmos.NewUint(gap))
	}
	gasAmt := btcutil.Amount(gasAmtSats)
	if err := c.temporalStorage.UpsertTransactionFee(gasAmt.ToBTC(), int32(totalSize)); err != nil {
		c.logger.Err(err).Msg("fail to save gas info to UTXO storage")
	}

	// pay to customer
	redeemTxOut := wire.NewTxOut(int64(coinToCustomer.Amount.Uint64()), buf)
	redeemTx.AddTxOut(redeemTxOut)

	// balance to ourselves
	// add output to pay the balance back ourselves
	balance := int64(total) - redeemTxOut.Value - int64(gasAmt)
	c.logger.Info().Msgf("total: %d, to customer: %d, gas: %d", int64(total), redeemTxOut.Value, int64(gasAmt))
	if balance < 0 {
		return nil, nil, fmt.Errorf("not enough balance to pay customer: %d", balance)
	}
	if balance > 0 {
		c.logger.Info().Msgf("send %d back to self", balance)
		redeemTx.AddTxOut(wire.NewTxOut(balance, sourceScript))
	}

	// memo
	if len(tx.Memo) != 0 {
		nullDataScript, err := dashtxscript.NullDataScript([]byte(tx.Memo))
		if err != nil {
			return nil, nil, fmt.Errorf("fail to generate null data script: %w", err)
		}
		redeemTx.AddTxOut(wire.NewTxOut(0, nullDataScript))
	}

	return redeemTx, individualAmounts, nil
}

// SignTx builds and signs the outbound transaction. Returns the signed transaction, a
// serialized checkpoint on error, and an error.
func (c *Client) SignTx(tx stypes.TxOutItem, mayachainHeight int64) ([]byte, []byte, *stypes.TxInItem, error) {
	if !tx.Chain.Equals(common.DASHChain) {
		return nil, nil, nil, errors.New("not DASH chain")
	}

	// skip outbounds without coins
	if tx.Coins.IsEmpty() {
		return nil, nil, nil, nil
	}

	// skip outbounds that have been signed, unless an expired entry's broadcast
	// is definitively gone and the SkipSignerCache mimir allows a re-sign
	check := c.signerCacheManager.SignTxCacheCheck(tx.CacheHash(),
		signercache.SkipSignerCacheGate(c.bridge, c.GetChain()), c.verifyBroadcast)
	check.Log(c.logger, tx)
	if check.SkipSign {
		return nil, nil, nil, nil
	}

	sourceScript, err := c.getSourceScript(tx)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("fail to get source pay to address script: %w", err)
	}

	// verify output address
	outputAddr, err := btcutil.DecodeAddress(tx.ToAddress.String(), c.getChainCfg())
	if err != nil {
		// An undecodable destination can never be paid. Returning an error would
		// retry it on every tick and hold the vault's DASH lane until the item ages
		// out, so skip it like a roundtrip mismatch and let mayanode reschedule.
		c.logger.Error().Err(err).Str("to", tx.ToAddress.String()).Msg("fail to decode next address, skipping tx out item")
		return nil, nil, nil, nil
	}
	if !strings.EqualFold(outputAddr.String(), tx.ToAddress.String()) {
		c.logger.Info().Msgf("roundtrip mismatch: original=%s decoded=%s", tx.ToAddress.String(), outputAddr.String())
		return nil, nil, nil, nil
	}
	switch outputAddr.(type) {
	case *btcutil.AddressPubKey:
		c.logger.Info().Msgf("address: %s is address pubkey type, should not be used", outputAddr)
		return nil, nil, nil, nil
	case *btcutil.AddressWitnessPubKeyHash, *btcutil.AddressWitnessScriptHash, *btcutil.AddressTaproot:
		// Dash has no segwit: dashd would never relay the output, and the failed
		// broadcast would hold the vault's DASH lane.
		c.logger.Error().Str("to", tx.ToAddress.String()).Msg("segwit destination is not payable on Dash, skipping tx out item")
		return nil, nil, nil, nil
	default: // keep lint happy
	}

	// load from checkpoint if it exists
	checkpoint := utxo.SignCheckpoint{}
	redeemTx := &wire.MsgTx{}
	if tx.Checkpoint != nil {
		if err = json.Unmarshal(tx.Checkpoint, &checkpoint); err != nil {
			return nil, nil, nil, fmt.Errorf("fail to unmarshal checkpoint: %w", err)
		}
		if err = redeemTx.Deserialize(bytes.NewReader(checkpoint.UnsignedTx)); err != nil {
			return nil, nil, nil, fmt.Errorf("fail to deserialize tx: %w", err)
		}

		// abort if any checkpoint VIN is spent
		c.logger.Info().Stringer("in_hash", tx.InHash).Msgf("verifying checkpoint vins")
		var unspent bool
		unspent, err = c.vinsUnspent(tx, redeemTx.TxIn)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("fail to verify checkpoint vins: %w", err)
		}
		if !unspent {
			return nil, nil, nil, nil
		}
	} else {
		redeemTx, checkpoint.IndividualAmounts, err = c.buildTx(tx, sourceScript)
		if err != nil {
			return nil, nil, nil, err
		}
		buf := bytes.NewBuffer([]byte{})
		err = redeemTx.Serialize(buf)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("fail to serialize tx: %w", err)
		}
		checkpoint.UnsignedTx = buf.Bytes()
	}

	// serialize the checkpoint for later
	checkpointBytes, err := json.Marshal(checkpoint)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("fail to marshal checkpoint: %w", err)
	}

	// create the list of signing requests
	c.logger.Info().Msgf("UTXOs to sign: %d", len(redeemTx.TxIn))
	signings := []struct{ idx, amount int64 }{}
	totalAmount := int64(0)
	for idx, txIn := range redeemTx.TxIn {
		key := fmt.Sprintf("%s-%d", txIn.PreviousOutPoint.Hash, txIn.PreviousOutPoint.Index)
		outputAmount := checkpoint.IndividualAmounts[key]
		totalAmount += outputAmount
		signings = append(signings, struct{ idx, amount int64 }{int64(idx), outputAmount})
	}

	// sign the tx
	wg := &sync.WaitGroup{}
	wg.Add(len(signings))
	var errMutex sync.Mutex
	var utxoErr error
	for _, signing := range signings {
		go func(i int, amount int64) {
			defer wg.Done()
			if signingErr := c.signUTXO(redeemTx, tx, amount, sourceScript, i, mayachainHeight); signingErr != nil {
				errMutex.Lock()
				utxoErr = multierror.Append(utxoErr, signingErr)
				errMutex.Unlock()
			}
		}(int(signing.idx), signing.amount)
	}
	wg.Wait()
	if utxoErr != nil {
		// classify before posting: PostKeysignFailure appends to utxoErr in place
		if tx.Checkpoint == nil && utxo.AllNotSelectedForKeysign(utxoErr, len(signings)) {
			// The committee signs without this node. Keeping a checkpoint would pin
			// this node to its own unsigned tx, which it would sign once selected on
			// a later attempt, even if the vault has moved on to another tx. A
			// retry from a checkpoint falls through and keeps it: an earlier
			// attempt may have produced signature shares of that tx.
			c.logger.Info().
				Stringer("in_hash", tx.InHash).
				Msg("not selected for the keysign committee, standing down")
			return nil, nil, nil, nil
		}
		partyNeverFormed := utxo.AllJoinPartyFailures(utxoErr, len(signings))
		err = utxo.PostKeysignFailure(c.bridge, tx, c.logger, mayachainHeight, utxoErr)

		// The checkpoint pins this outbound to one tx, so the vault never signs two
		// different txs for it. That only matters once a signing round may have
		// produced a signature share. If the party never formed for any input, no
		// round ran: keep no checkpoint, so the next attempt rebuilds the tx.
		// Members that built different txs (their daemons see different vault
		// UTXOs) would otherwise each retry their own tx and never form a party
		// until MAYAChain reschedules the outbound (THORNode c69669e840).
		if tx.Checkpoint == nil && partyNeverFormed {
			c.logger.Warn().
				Stringer("in_hash", tx.InHash).
				Msg("keysign party did not form, discarding unsigned tx so the next attempt rebuilds it")
			c.countSignerError("keysign_party_not_formed")
			return nil, nil, nil, fmt.Errorf("fail to sign the message: %w", err)
		}
		return nil, checkpointBytes, nil, fmt.Errorf("fail to sign the message: %w", err)
	}
	finalSize := redeemTx.SerializeSize()
	finalVBytes := mempool.GetTxVirtualSize(btcutil.NewTx(redeemTx))
	c.logger.Info().Msgf("final size: %d, final vbyte: %d", finalSize, finalVBytes)
	var signedTx bytes.Buffer
	if err = redeemTx.Serialize(&signedTx); err != nil {
		return nil, nil, nil, fmt.Errorf("fail to serialize tx to bytes: %w", err)
	}

	// create the observation to be sent by the signer before broadcast
	chainHeight, err := c.getBlockHeight()
	if err != nil { // fall back to the scanner height, thornode voter does not use height
		chainHeight = c.currentBlockHeight.Load()
	}
	amt := redeemTx.TxOut[0].Value // the first output is the outbound amount
	gas := totalAmount
	for _, txOut := range redeemTx.TxOut { // subtract all vouts to from vins to get the gas
		gas -= txOut.Value
	}
	var txIn *stypes.TxInItem
	sender, err := tx.VaultPubKey.GetAddress(tx.Chain)
	if err == nil {
		txIn = stypes.NewTxInItem(
			chainHeight+1,
			redeemTx.TxHash().String(),
			tx.Memo,
			sender.String(),
			tx.ToAddress.String(),
			common.NewCoins(
				common.NewCoin(c.chain.GetGasAsset(), cosmos.NewUint(uint64(amt))),
			),
			common.Gas(common.NewCoins(
				common.NewCoin(c.chain.GetGasAsset(), cosmos.NewUint(uint64(gas))),
			)),
			tx.VaultPubKey,
			"",
			"",
			nil,
		)
	}

	return signedTx.Bytes(), nil, txIn, nil
}

func (c *Client) signUTXO(redeemTx *wire.MsgTx, tx stypes.TxOutItem, amount int64, sourceScript []byte, idx int, mayachainHeight int64) error {
	signable := c.keySignWrapper.GetSignable(tx.VaultPubKey, tss.NewUTXOSigningIntent(tx, mayachainHeight))
	sig, err := RawTxInSignatureUsingSignable(redeemTx, idx, sourceScript, dashtxscript.SigHashAll, signable)
	if err != nil {
		// keep the KeysignError in the chain: SignTx posts the blame once for the
		// whole tx and classifies the failure
		return fmt.Errorf("fail to sign tx input: %w", err)
	}

	pkData := signable.GetPubKey().SerializeCompressed()
	sigscript, err := dashtxscript.NewScriptBuilder().AddData(sig).AddData(pkData).Script()
	if err != nil {
		return fmt.Errorf("fail to build signature script: %w", err)
	}
	redeemTx.TxIn[idx].SignatureScript = sigscript
	return c.verifySignedInput(redeemTx, idx, amount, sourceScript)
}

// verifySignedInput runs the script engine on a signed input. Every failure is an
// error, so the tx is never broadcast. NULLFAIL (a non-empty signature that fails
// CHECKSIG) should be unreachable: TSS signatures are verified against the
// message and pubkey before use (see
// docs/debug/tss-utxo-signature-pairing-vulnerability.md). Reaching it means a
// sighash or pairing bug, so it is logged as critical and counted; a stuck
// outbound is recoverable, an invalid broadcast is not.
func (c *Client) verifySignedInput(redeemTx *wire.MsgTx, idx int, amount int64, sourceScript []byte) error {
	engine, err := dashtxscript.NewEngine(sourceScript, redeemTx, idx, dashtxscript.StandardVerifyFlags, nil, nil, amount)
	if err != nil {
		return fmt.Errorf("fail to create engine: %w", err)
	}
	if err = engine.Execute(); err != nil {
		reason := "script_verify_failed"
		if dashtxscript.IsErrorCode(err, dashtxscript.ErrNullFail) {
			reason = "script_verify_nullfail"
			c.logger.Error().
				Err(err).
				Int("input_idx", idx).
				Str("tx_hash", redeemTx.TxHash().String()).
				Msg("CRITICAL: NULLFAIL on a signed input, the tx is not broadcast. Investigate immediately")
		}
		if c.m != nil {
			if counter := c.m.GetCounterVec(metrics.SignerError); counter != nil {
				counter.WithLabelValues(reason, c.GetChain().String()).Inc()
			}
		}
		return fmt.Errorf("fail to execute the script: %w", err)
	}
	return nil
}

// BroadcastTx will broadcast the given payload to DASH chain
func (c *Client) BroadcastTx(txOut stypes.TxOutItem, payload []byte) (string, error) {
	redeemTx := wire.NewMsgTx(wire.TxVersion)
	buf := bytes.NewBuffer(payload)
	if err := redeemTx.Deserialize(buf); err != nil {
		return "", fmt.Errorf("fail to deserialize payload: %w", err)
	}

	height, err := c.getBlockHeight()
	if err != nil {
		return "", fmt.Errorf("fail to get block height: %w", err)
	}
	bm, err := c.temporalStorage.GetBlockMeta(height)
	if err != nil {
		c.logger.Err(err).Msgf("fail to get blockmeta for height: %d", height)
	}
	if bm == nil {
		bm = utxo.NewBlockMeta("", height, "")
	}
	defer func() {
		if err = c.temporalStorage.SaveBlockMeta(height, bm); err != nil {
			c.logger.Err(err).Msg("fail to save block metadata")
		}
	}()
	// broadcast tx
	txHash, err := c.client.SendRawTransaction(redeemTx, true)
	if txHash != nil {
		bm.AddSelfTransaction(txHash.String())
	}
	if err != nil {
		if rpcErr, ok := err.(*btcjson.RPCError); ok && rpcErr.Code == btcjson.ErrRPCTxAlreadyInChain {
			// this means the tx had been broadcast to chain, it must be another signer finished quicker then us
			// save tx id to block meta in case we need to errata later
			c.logger.Info().Str("hash", redeemTx.TxHash().String()).Msg("broadcast to DASH chain by another node")
			if err = c.signerCacheManager.SetSignedWithTTL(txOut.CacheHash(), txOut.CacheVault(c.GetChain()), redeemTx.TxHash().String(), c.cfg.SignerCacheExpiry); err != nil {
				c.logger.Err(err).Msgf("fail to mark tx out item (%+v) as signed", txOut)
			}
			return redeemTx.TxHash().String(), nil
		}

		return "", fmt.Errorf("fail to broadcast transaction to chain: %w", err)
	}
	// save tx id to block meta in case we need to errata later
	c.logger.Info().Str("hash", txHash.String()).Msg("broadcast to DASH chain successfully")
	if err := c.signerCacheManager.SetSignedWithTTL(txOut.CacheHash(), txOut.CacheVault(c.GetChain()), txHash.String(), c.cfg.SignerCacheExpiry); err != nil {
		c.logger.Err(err).Msgf("fail to mark tx out item (%+v) as signed", txOut)
	}
	return txHash.String(), nil
}

// verifyBroadcast is the signer cache VerifyOnChainFunc: it reports whether the
// recorded broadcast txID is in the canonical chain or the mempool (dashd's
// getrawtransaction checks the mempool first). Anything but a definitive
// not-found (or an orphaned-block result) is ambiguous.
func (c *Client) verifyBroadcast(txID string) signercache.LookupResult {
	hash, err := chainhash.NewHashFromStr(txID)
	if err != nil {
		return signercache.LookupAmbiguous
	}
	var confirmations uint64
	var blockHash string
	verbose, lookupErr := c.client.GetRawTransactionVerbose(hash)
	if lookupErr == nil && verbose != nil {
		confirmations, blockHash = verbose.Confirmations, verbose.BlockHash
	}
	return signercache.UTXOPresence(lookupErr, isDashTxNotFoundErr(lookupErr), confirmations, blockHash)
}

// isDashTxNotFoundErr applies the shared bitcoind not-found classifier to a
// dashd-go RPC error.
func isDashTxNotFoundErr(err error) bool {
	var rpcErr *btcjson.RPCError
	if !errors.As(err, &rpcErr) || rpcErr == nil {
		return false
	}
	return reorg.IsUTXOTxNotFoundErr(&btcdjson.RPCError{
		Code:    btcdjson.RPCErrorCode(rpcErr.Code),
		Message: rpcErr.Message,
	})
}

// consolidateUTXOs only required when there is a new block
func (c *Client) consolidateUTXOs() {
	defer func() {
		c.wg.Done()
		c.consolidateInProgress.Store(false)
	}()
	if halted, err := utxo.IsSigningHalted(c.bridge, c.GetChain()); err != nil || halted {
		c.logger.Info().Err(err).Msg("skipping consolidation while signing is halted or the halt state is unavailable")
		return
	}
	nodeStatus, err := c.bridge.FetchNodeStatus()
	if err != nil {
		c.logger.Err(err).Msg("fail to get node status")
		return
	}
	if nodeStatus != types.NodeStatus_Active {
		c.logger.Info().Msgf("node is not active , doesn't need to consolidate utxos")
		return
	}
	vaults, err := c.bridge.GetAsgards()
	if err != nil {
		c.logger.Err(err).Msg("fail to get current asgards")
		return
	}
	utxosToSpend := c.getMaximumUtxosToSpend()
	for _, vault := range vaults {
		if !vault.Contains(c.nodePubKey) {
			// Not part of this vault , don't need to consolidate UTXOs for this Vault
			continue
		}
		var txOutItem stypes.TxOutItem
		var rawTx []byte
		signAndBroadcast := func() {
			vaultLock := c.GetVaultLock(vault.PubKey.String())
			if vaultLock == nil {
				c.logger.Error().Msgf("fail to get signer lock for vault pub key: %s", vault.PubKey)
				return
			}
			vaultLock.Lock()
			defer vaultLock.Unlock()
			// probe with no target amount: it only checks whether the vault has enough
			// UTXOs to consolidate. A non-zero target fails as insufficient when the
			// vault holds less, so a vault of dust would never consolidate
			// (THORNode f79a1b781).
			utxos, err := c.getUtxoToSpend(vault.PubKey, 0, 0)
			if err != nil {
				c.logger.Err(err).Msg("fail to get utxos to spend")
				return
			}
			// doesn't have enough UTXOs , don't need to consolidate
			if int64(len(utxos)) < utxosToSpend {
				return
			}
			// sum in satoshis, so the consolidated amount equals the sum of the inputs
			var amt btcutil.Amount
			for _, item := range utxos {
				var itemAmt btcutil.Amount
				itemAmt, err = btcutil.NewAmount(item.Amount)
				if err != nil {
					c.logger.Err(err).Msgf("fail to convert to amount: %f", item.Amount)
					return
				}
				amt += itemAmt
			}
			addr, err := vault.PubKey.GetAddress(c.cfg.ChainID)
			if err != nil {
				c.logger.Err(err).Msgf("fail to get address for pubkey:%s", vault.PubKey)
				return
			}
			// BASEChain usually pay 1.5 of the last observed fee rate
			feeRate := math.Ceil(float64(c.lastFeeRate.Load()) * 3 / 2)

			txOutItem = stypes.TxOutItem{
				Chain:       c.cfg.ChainID,
				ToAddress:   addr,
				VaultPubKey: vault.PubKey,
				Coins: common.Coins{
					common.NewCoin(c.cfg.ChainID.GetGasAsset(), cosmos.NewUint(uint64(amt))),
				},
				Memo:    mem.NewConsolidateMemo().String(),
				MaxGas:  nil,
				GasRate: int64(feeRate),
			}
			if c.signerCacheManager.HasSigned(txOutItem.CacheHash()) {
				c.logger.Info().Msgf("transaction(%+v), signed before , ignore", txOutItem)
				return
			}
			var height int64
			height, err = c.bridge.GetBlockHeight()
			if err != nil {
				c.logger.Err(err).Msg("fail to get BASEChain block height")
				return
			}
			// ignore checkpoint since there is no risk of double spend on consolidate
			rawTx, _, _, err = c.SignTx(txOutItem, height)
			if err != nil {
				c.logger.Err(err).Msg("fail to sign consolidate txout item")
				return
			}
			if len(rawTx) == 0 {
				c.logger.Warn().Msg("signed consolidate transaction is empty, skipping broadcast")
				return
			}
			var txID string
			txID, err = c.BroadcastTx(txOutItem, rawTx)
			if err != nil {
				c.logger.Err(err).Msg("fail to broadcast consolidate tx")
				return
			}
			c.logger.Info().Msgf("broadcast consolidate tx successfully, hash:%s", txID)
		}

		signAndBroadcast()
	}
}

func RawTxInSignatureUsingSignable(
	tx *wire.MsgTx,
	idx int,
	subScript []byte,
	hashType dashtxscript.SigHashType,
	signable bifrosttxscript.Signable,
) ([]byte, error) {
	hash, err := dashtxscript.CalcSignatureHash(subScript, hashType, tx, idx)
	if err != nil {
		return nil, err
	}
	signature, err := signable.Sign(hash)
	if err != nil {
		return nil, fmt.Errorf("cannot sign tx input: %w", err)
	}

	return append(signature.Serialize(), byte(hashType)), nil
}

// countSignerError increments the signer error metric for this chain. Nil-safe:
// directly constructed test clients have no metrics.
func (c *Client) countSignerError(name string) {
	if c.m == nil {
		return
	}
	if counter := c.m.GetCounterVec(metrics.SignerError); counter != nil {
		counter.WithLabelValues(name, c.GetChain().String()).Inc()
	}
}
