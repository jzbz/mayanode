package bitcoincash

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/btcsuite/btcd/btcjson"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	"github.com/gcash/bchd/bchec"
	"github.com/gcash/bchd/chaincfg"
	"github.com/gcash/bchd/chaincfg/chainhash"
	"github.com/gcash/bchd/wire"
	"github.com/gcash/bchutil"
	"github.com/hashicorp/go-multierror"

	txscript "gitlab.com/mayachain/mayanode/bifrost/txscript/bchd-txscript"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

const (
	// SatsPerByte is used only if the signer has neither a gas rate nor a previous fee.
	SatsPerByte = 2
	// MinUTXOConfirmation UTXO that has less confirmation then this will not be spent , unless it is from asgard
	MinUTXOConfirmation  = 1
	defaultMaxBCHFeeRate = bchutil.SatoshiPerBitcoin / 10
	maxUTXOsToSpend      = 10
	// dustOutputSats is the smallest output Bitcoin Cash Node relays (546 sats
	// for P2PKH). Change below it is left to the miner.
	dustOutputSats = 546
	// maxMemoBytes is the largest memo of one standard OP_RETURN output: 223
	// script bytes are OP_RETURN, OP_PUSHDATA1, the length and 220 data bytes.
	maxMemoBytes = 220

	// Serialized sizes of a P2PKH transaction, upper bounds. A low-S DER
	// signature with its hash type is at most 72 bytes, so a P2PKH input is
	// 36 (outpoint) + 1 (script length) + 1+72 (signature push) + 1+33
	// (compressed key push) + 4 (sequence) = 148 bytes.
	txOverheadSize   = 10 // version 4, input count 1, output count 1, lock time 4
	p2pkhInputSize   = 148
	outputValueSize  = 9 // value 8, script length 1
	p2pkhOutputSize  = outputValueSize + 25
	nullDataOverhead = outputValueSize + 1 // OP_RETURN
)

func getBCHPrivateKey(key cryptotypes.PrivKey) (*bchec.PrivateKey, error) {
	privateKey, _ := bchec.PrivKeyFromBytes(bchec.S256(), key.Bytes())
	return privateKey, nil
}

func (c *Client) getChainCfg() *chaincfg.Params {
	cn := common.CurrentChainNetwork
	switch cn {
	case common.MockNet:
		return &chaincfg.RegressionNetParams
	case common.TestNet:
		return &chaincfg.TestNet3Params
	case common.MainNet:
		return &chaincfg.MainNetParams
	case common.StageNet:
		return &chaincfg.MainNetParams
	}
	return &chaincfg.MainNetParams
}

func (c *Client) getGasCoin(tx stypes.TxOutItem, size int64) common.Coin {
	gasRate := tx.GasRate
	// if the gas rate is zero , then try to get from last transaction fee
	if gasRate == 0 {
		fee, txSize, err := c.temporalStorage.GetTransactionFee()
		if err != nil {
			c.logger.Error().Err(err).Msg("fail to get previous transaction fee from local storage")
		} else if fee > 0 && txSize > 0 {
			amt, err := bchutil.NewAmount(fee)
			if err != nil {
				c.logger.Err(err).Msg("fail to convert amount from float64 to int64")
			} else {
				gasRate = int64(amt) / int64(txSize) // sats per byte
			}
		}
	}
	if gasRate <= 0 {
		gasRate = int64(SatsPerByte)
	}
	return common.NewCoin(common.BCHAsset, cosmos.NewUint(uint64(gasRate*size)))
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

// getUtxoToSpend selects the vault UTXOs to spend, oldest first, until their
// total covers the given amount (in sats) and at least the maximum count is
// reached. UTXOs carrying CashTokens are never returned (see getUTXOs).
//
// maxInputs, when above zero, is the most inputs the fee budget pays for
// (maxInputsForGas). When the oldest UTXOs within that count do not cover the
// amount, the largest UTXOs are taken instead, so a payment that needs more
// inputs than the budget pays for is still made when the vault can make it
// with fewer.
func (c *Client) getUtxoToSpend(pubKey common.PubKey, total uint64, maxInputs int) ([]unspentResult, error) {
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
		if utxos[i].TxID != utxos[j].TxID {
			return utxos[i].TxID < utxos[j].TxID
		}
		return utxos[i].Vout < utxos[j].Vout
	})
	var spendable []unspentResult
	var amounts []uint64
	minUTXOAmt := c.chain.DustThreshold().Uint64()
	for _, item := range utxos {
		if !c.isValidUTXO(item.ScriptPubKey) {
			c.logger.Info().Msgf("invalid UTXO , can't spent it")
			continue
		}
		amt, err := toSats(item.Amount)
		if err != nil {
			c.logger.Err(err).Str("txid", item.TxID).Msg("invalid UTXO amount, can't spend it")
			continue
		}
		if item.Confirmations < MinUTXOConfirmation || amt < minUTXOAmt {
			// use all UTXOs sent from asgard, regardless of confirmations or dust threshold
			if !c.isSelfTransaction(item.TxID) && !c.isFromAsgard(item.TxID) {
				continue
			}
		}
		spendable = append(spendable, item)
		amounts = append(amounts, amt)
	}

	pick := func(order []int) ([]unspentResult, uint64) {
		var result []unspentResult
		var toSpend uint64
		for _, i := range order {
			result = append(result, spendable[i])
			toSpend += amounts[i]
			if maxInputs > 0 && len(result) >= maxInputs {
				break
			}
			// in the scenario that there are too many unspent utxos available, make sure it doesn't spend too much
			// as too much UTXO will cause huge pressure on TSS, also make sure it will spend at least maxUTXOsToSpend
			// so the UTXOs will be consolidated
			if int64(len(result)) >= utxosToSpend && toSpend >= total {
				break
			}
		}
		return result, toSpend
	}
	order := make([]int, len(spendable))
	for i := range order {
		order[i] = i
	}
	result, toSpend := pick(order)
	if maxInputs > 0 && len(result) >= maxInputs && toSpend < total {
		// largest first; equal amounts keep the oldest-first order, so every
		// node selects the same UTXOs
		sort.SliceStable(order, func(i, j int) bool { return amounts[order[i]] > amounts[order[j]] })
		result, _ = pick(order)
	}
	return result, nil
}

// maxInputsForGas returns the most P2PKH inputs an outbound with the given
// payment script and memo can have while the node's relay fee for its size
// (change included) stays within its MaxGas, and false when MaxGas sets no
// limit. The signer never pays more than MaxGas, so a tx with more inputs
// would pay less than the relay fee and Bitcoin Cash Node would reject it.
func (c *Client) maxInputsForGas(tx stypes.TxOutItem, outputScript []byte) (int, bool) {
	if tx.MaxGas.IsEmpty() {
		return 0, false
	}
	maxGas := tx.MaxGas.ToCoins().GetCoin(common.BCHAsset).Amount.Uint64()
	relayRate := c.minRelayFeeSats.Load() // sats per kB
	if relayRate == 0 || maxGas > math.MaxUint64/1000 {
		return 0, false
	}
	// relayFeeSats(size) = ceil(size * relayRate / 1000) <= maxGas
	// exactly when size * relayRate <= maxGas * 1000
	maxSize := maxGas * 1000 / relayRate
	base := uint64(c.estimateTxSize(tx.Memo, 0, outputScript))
	if maxSize < base+p2pkhInputSize {
		return 0, true
	}
	n := (maxSize - base) / p2pkhInputSize
	if n > math.MaxInt32 {
		return 0, false
	}
	return int(n), true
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
	tx, err := c.rpc.getRawTransactionVerbose(txID)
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
	return c.rpc.getBlockCount()
}

// vinsUnspent will return true if all the vins are unspent.
func (c *Client) vinsUnspent(tx stypes.TxOutItem, vins []*wire.TxIn) (bool, error) {
	// get all unspent utxos; a token UTXO is never in a checkpoint we built
	utxos, err := c.getUTXOs(0, MaximumConfirmation, tx.VaultPubKey)
	if err != nil {
		return false, fmt.Errorf("fail to get UTXOs: %w", err)
	}
	unspent := make(map[string]bool, len(utxos))
	for _, u := range utxos {
		key := fmt.Sprintf("%s-%d", u.TxID, u.Vout)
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

// getBCHPaymentAmount returns the amount the outbound needs, gas included, in sats.
func (c *Client) getBCHPaymentAmount(tx stypes.TxOutItem) uint64 {
	amtToPay := tx.Coins.GetCoin(common.BCHAsset).Amount.Uint64()
	if !tx.MaxGas.IsEmpty() {
		amtToPay += tx.MaxGas.ToCoins().GetCoin(common.BCHAsset).Amount.Uint64()
	}
	return amtToPay
}

// getSourceScript retrieve pay to addr script from tx source
func (c *Client) getSourceScript(tx stypes.TxOutItem) ([]byte, error) {
	sourceAddr, err := tx.VaultPubKey.GetAddress(common.BCHChain)
	if err != nil {
		return nil, fmt.Errorf("fail to get source address: %w", err)
	}
	if sourceAddr.IsEmpty() {
		return nil, fmt.Errorf("no BCH address for vault %s", tx.VaultPubKey)
	}

	addr, err := bchutil.DecodeAddress(sourceAddr.String(), c.getChainCfg())
	if err != nil {
		return nil, fmt.Errorf("fail to decode source address(%s): %w", sourceAddr.String(), err)
	}
	return txscript.PayToAddrScript(addr)
}

// nullDataOutputSize is the serialized size of the OP_RETURN output for memo.
func nullDataOutputSize(memo string) int64 {
	n := len(memo)
	if n == 0 {
		return 0
	}
	push := 1 // direct push
	switch {
	case n > 255:
		push = 3 // OP_PUSHDATA2 (never standard, sized for safety)
	case n > 75:
		push = 2 // OP_PUSHDATA1
	}
	return int64(nullDataOverhead + push + n)
}

// estimateTxSize returns an upper bound of the signed size of a P2PKH
// transaction with the given inputs, the payment output, a change output and
// the memo. Bitcoin Cash has no witness discount: the fee is per serialized
// byte, so the estimate must not be below the real size or the transaction
// pays less than the target fee rate.
func (c *Client) estimateTxSize(memo string, inputs int, outputScript []byte) int64 {
	return txOverheadSize +
		int64(p2pkhInputSize*inputs) +
		int64(outputValueSize+len(outputScript)) +
		p2pkhOutputSize +
		nullDataOutputSize(memo)
}

// relayFeeSats returns the smallest fee Bitcoin Cash Node relays a
// transaction of size bytes with: its relayfee is per kB, rounded up.
func (c *Client) relayFeeSats(size int64) uint64 {
	if size <= 0 {
		return 0
	}
	return (uint64(size)*c.minRelayFeeSats.Load() + 999) / 1000
}

func (c *Client) buildTx(tx stypes.TxOutItem, sourceScript []byte) (*wire.MsgTx, map[string]int64, error) {
	outputAddr, err := bchutil.DecodeAddress(tx.ToAddress.String(), c.getChainCfg())
	if err != nil {
		return nil, nil, fmt.Errorf("fail to decode next address: %w", err)
	}
	buf, err := txscript.PayToAddrScript(outputAddr)
	if err != nil {
		return nil, nil, fmt.Errorf("fail to get pay to address script: %w", err)
	}
	maxInputs, limited := c.maxInputsForGas(tx, buf)
	if limited && maxInputs == 0 {
		return nil, nil, fmt.Errorf("max gas %s does not pay the relay fee of a one-input tx", tx.MaxGas)
	}
	txes, err := c.getUtxoToSpend(tx.VaultPubKey, c.getBCHPaymentAmount(tx), maxInputs)
	if err != nil {
		return nil, nil, fmt.Errorf("fail to get unspent UTXO: %w", err)
	}
	if len(txes) == 0 {
		return nil, nil, errors.New("no spendable UTXO")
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
		outputPoint := wire.NewOutPoint(txID, item.Vout)
		sourceTxIn := wire.NewTxIn(outputPoint, nil)
		redeemTx.AddTxIn(sourceTxIn)
		var amt uint64
		amt, err = toSats(item.Amount)
		if err != nil {
			return nil, nil, fmt.Errorf("fail to parse amount(%f): %w", item.Amount, err)
		}
		totalAmt += int64(amt)
		individualAmounts[fmt.Sprintf("%s-%d", txID, item.Vout)] = int64(amt)
	}

	coinToCustomer := tx.Coins.GetCoin(common.BCHAsset)
	totalSize := c.estimateTxSize(tx.Memo, len(txes), buf)

	// Safety cap on the fee rate: about 9765 sats per byte (0.1 BCH per KiB),
	// THORNode's BCH maximum. The tx is broadcast with allowhighfees, so the
	// node's absolute -maxtxfee does not apply; MaxGas below bounds the fee too.
	maxFeeSats := totalSize * defaultMaxBCHFeeRate / 1024
	gasCoin := c.getGasCoin(tx, totalSize)
	gasAmtSats := gasCoin.Amount.Uint64()

	if gasAmtSats > uint64(maxFeeSats) {
		diffSats := gasAmtSats - uint64(maxFeeSats) // in sats
		c.logger.Info().Msgf("gas amount: %d is larger than maximum fee: %d , diff: %d", gasAmtSats, uint64(maxFeeSats), diffSats)
		gasAmtSats = uint64(maxFeeSats)
	} else if minRelayFeeSats := c.relayFeeSats(totalSize); gasAmtSats < minRelayFeeSats {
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
		maxGasCoin := tx.MaxGas.ToCoins().GetCoin(common.BCHAsset)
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

	gasAmt := bchutil.Amount(gasAmtSats)
	if err := c.temporalStorage.UpsertTransactionFee(gasAmt.ToBCH(), int32(totalSize)); err != nil {
		c.logger.Err(err).Msg("fail to save gas info to UTXO storage")
	}

	// pay to customer
	if coinToCustomer.Amount.IsZero() || coinToCustomer.Amount.Uint64() > math.MaxInt64 {
		return nil, nil, fmt.Errorf("invalid amount to pay: %s", coinToCustomer.Amount)
	}
	redeemTxOut := wire.NewTxOut(int64(coinToCustomer.Amount.Uint64()), buf)
	redeemTx.AddTxOut(redeemTxOut)

	// balance to ourselves
	balance := totalAmt - redeemTxOut.Value - int64(gasAmt)
	c.logger.Info().Msgf("total: %d, to customer: %d, gas: %d", totalAmt, redeemTxOut.Value, int64(gasAmt))
	if balance < 0 {
		return nil, nil, fmt.Errorf("not enough balance to pay customer: %d", balance)
	}
	if balance >= dustOutputSats {
		c.logger.Info().Msgf("send %d back to self", balance)
		redeemTx.AddTxOut(wire.NewTxOut(balance, sourceScript))
	} else if balance > 0 {
		// a change output below the relay dust limit would make the tx non-standard
		c.logger.Info().Msgf("change %d is below the dust limit, left to the fee", balance)
	}

	// memo
	if len(tx.Memo) != 0 {
		if len([]byte(tx.Memo)) > maxMemoBytes {
			return nil, nil, fmt.Errorf("memo of %d bytes is over the %d bytes of one OP_RETURN", len(tx.Memo), maxMemoBytes)
		}
		nullDataScript, err := txscript.NullDataScript([]byte(tx.Memo))
		if err != nil {
			return nil, nil, fmt.Errorf("fail to generate null data script: %w", err)
		}
		redeemTx.AddTxOut(wire.NewTxOut(0, nullDataScript))
	}

	return redeemTx, individualAmounts, nil
}

// SignTx builds and signs the outbound transaction. Returns the signed transaction, a
// serialized checkpoint on error, a corresponding observation tx, and an error.
func (c *Client) SignTx(tx stypes.TxOutItem, mayachainHeight int64) ([]byte, []byte, *stypes.TxInItem, error) {
	if !tx.Chain.Equals(common.BCHChain) {
		return nil, nil, nil, errors.New("not BCH chain")
	}

	// skip outbounds without coins
	if tx.Coins.IsEmpty() {
		return nil, nil, nil, nil
	}

	// skip outbounds that have been signed
	if c.signerCacheManager.HasSigned(tx.CacheHash()) {
		c.logger.Info().Msgf("transaction(%+v), signed before , ignore", tx)
		return nil, nil, nil, nil
	}

	sourceScript, err := c.getSourceScript(tx)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("fail to get source pay to address script: %w", err)
	}

	// The destination must be a BCH address under the consensus rules
	// (CashAddr, no prefix). MAYAChain only schedules such addresses, so any
	// other one is an error to look at, never a silent skip.
	if !tx.ToAddress.IsChain(common.BCHChain, common.LatestVersion) {
		c.incSignerError("invalid_to_address")
		return nil, nil, nil, fmt.Errorf("to address %s is not a BCH CashAddr", tx.ToAddress)
	}
	outputAddr, err := bchutil.DecodeAddress(tx.ToAddress.String(), c.getChainCfg())
	if err != nil {
		return nil, nil, nil, fmt.Errorf("fail to decode next address: %w", err)
	}
	if !outputAddr.IsForNet(c.getChainCfg()) {
		return nil, nil, nil, fmt.Errorf("to address %s is not for this network", tx.ToAddress)
	}
	if !strings.EqualFold(outputAddr.EncodeAddress(), tx.ToAddress.String()) {
		c.logger.Info().Msgf("roundtrip mismatch: original=%s decoded=%s", tx.ToAddress.String(), outputAddr.EncodeAddress())
		return nil, nil, nil, fmt.Errorf("to address %s does not round trip", tx.ToAddress)
	}
	switch outputAddr.(type) {
	case *bchutil.AddressPubKeyHash, *bchutil.AddressScriptHash:
	default:
		return nil, nil, nil, fmt.Errorf("address %s of type %T is not supported", tx.ToAddress, outputAddr)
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
	amounts := make([]int64, len(redeemTx.TxIn))
	totalAmount := int64(0)
	for idx, txIn := range redeemTx.TxIn {
		key := fmt.Sprintf("%s-%d", txIn.PreviousOutPoint.Hash, txIn.PreviousOutPoint.Index)
		outputAmount, ok := checkpoint.IndividualAmounts[key]
		if !ok {
			return nil, nil, nil, fmt.Errorf("no amount for input %s", key)
		}
		amounts[idx] = outputAmount
		totalAmount += outputAmount
	}

	// Sign every input. The signatures are computed in parallel (TSS batches
	// them) without writing to redeemTx; the scripts are set afterwards.
	// The intent is the scheduled TxOut, or the local consolidation self-send.
	signable := c.ksWrapper.GetSignable(tx.VaultPubKey, tss.NewUTXOSigningIntent(tx, mayachainHeight))
	if signable == nil {
		return nil, checkpointBytes, nil, errors.New("fail to get signable")
	}
	sigScripts := make([][]byte, len(redeemTx.TxIn))
	wg := &sync.WaitGroup{}
	var errMutex sync.Mutex
	var utxoErr error
	for idx := range redeemTx.TxIn {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			script, signingErr := c.signUTXO(redeemTx, signable, amounts[i], sourceScript, i)
			errMutex.Lock()
			defer errMutex.Unlock()
			if signingErr != nil {
				utxoErr = multierror.Append(utxoErr, signingErr)
				return
			}
			sigScripts[i] = script
		}(idx)
	}
	wg.Wait()

	if utxoErr != nil {
		// Classify before posting: PostKeysignFailure appends to utxoErr in place.
		partyNeverFormed := allJoinPartyFailures(utxoErr, len(redeemTx.TxIn))
		err = utxo.PostKeysignFailure(c.bridge, tx, c.logger, mayachainHeight, utxoErr)

		// The checkpoint pins this outbound to one tx, so a vault never signs
		// two different txs for it. That only matters once a signing round may
		// have produced a share. If the party never formed for any input, no
		// round ran: keep no checkpoint so the next attempt rebuilds the tx.
		// Members that built different txs (their node views of the vault
		// UTXOs differ) would otherwise retry their own tx and never form a
		// party until MAYAChain reschedules the outbound (THORNode c69669e840).
		if tx.Checkpoint == nil && partyNeverFormed {
			c.logger.Warn().Stringer("in_hash", tx.InHash).Msg("keysign party did not form, discarding the unsigned tx so the next attempt rebuilds it")
			c.incSignerError(metricKeysignPartyNotFormed)
			return nil, nil, nil, fmt.Errorf("fail to sign the message: %w", err)
		}
		return nil, checkpointBytes, nil, fmt.Errorf("fail to sign the message: %w", err)
	}
	for idx := range redeemTx.TxIn {
		redeemTx.TxIn[idx].SignatureScript = sigScripts[idx]
	}
	for idx := range redeemTx.TxIn {
		if err = c.verifySignedInput(redeemTx, idx, amounts[idx], sourceScript); err != nil {
			return nil, checkpointBytes, nil, err
		}
	}

	finalSize := redeemTx.SerializeSize()
	c.logger.Info().Msgf("final size: %d", finalSize)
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

// allJoinPartyFailures reports whether every one of the inputs failed to form
// a keysign party. An input that signed, or that failed after the party
// formed, may have exposed a signature share, so any such input returns false.
func allJoinPartyFailures(err error, inputs int) bool {
	var merr *multierror.Error
	if !errors.As(err, &merr) || inputs == 0 || len(merr.Errors) != inputs {
		return false
	}
	for _, item := range merr.Errors {
		ksErr := tss.KeysignError{}
		if !errors.As(item, &ksErr) || !ksErr.IsJoinPartyFailure() {
			return false
		}
	}
	return true
}

// signUTXO returns the P2PKH signature script of input idx. The signature
// commits to the amount and always carries SIGHASH_FORKID (0x41), which
// bchd-txscript forces, so it is not valid on BTC.
func (c *Client) signUTXO(redeemTx *wire.MsgTx, signable txscript.Signable, amount int64, sourceScript []byte, idx int) ([]byte, error) {
	sig, err := txscript.RawTxInECDSASignature(redeemTx, idx, sourceScript, txscript.SigHashAll, signable, amount)
	if err != nil {
		return nil, fmt.Errorf("fail to sign tx input %d: %w", idx, err)
	}
	pubKey := signable.GetPubKey()
	if pubKey == nil {
		return nil, errors.New("fail to get the signing public key")
	}
	sigScript, err := txscript.NewScriptBuilder().AddData(sig).AddData(pubKey.SerializeCompressed()).Script()
	if err != nil {
		return nil, fmt.Errorf("fail to build signature script: %w", err)
	}
	return sigScript, nil
}

// verifySignedInput runs the script engine on a signed input. Every failure is an
// error, so the tx is never broadcast; THORNode's "NULLFAIL is success" failsafe
// is not copied. TSS signatures are verified against the message and key before
// use, so a NULLFAIL here means a sighash bug and is logged as critical.
func (c *Client) verifySignedInput(redeemTx *wire.MsgTx, idx int, amount int64, sourceScript []byte) error {
	engine, err := txscript.NewEngine(sourceScript, redeemTx, idx, txscript.StandardVerifyFlags, nil, nil, amount)
	if err != nil {
		return fmt.Errorf("fail to create engine: %w", err)
	}
	if err = engine.Execute(); err != nil {
		reason := "script_verify_failed"
		if txscript.IsErrorCode(err, txscript.ErrNullFail) {
			reason = "script_verify_nullfail"
			c.logger.Error().
				Err(err).
				Int("input_idx", idx).
				Str("tx_hash", redeemTx.TxHash().String()).
				Msg("CRITICAL: NULLFAIL on a signed input, the tx is not broadcast. Investigate immediately")
		}
		c.incSignerError(reason)
		return fmt.Errorf("fail to execute the script: %w", err)
	}
	return nil
}

// isAlreadyBroadcast reports whether a sendrawtransaction error means the same
// transaction is already in the chain or in the mempool.
func isAlreadyBroadcast(err error) bool {
	var rpcErr *btcjson.RPCError
	if !errors.As(err, &rpcErr) {
		return false
	}
	if rpcErr.Code == btcjson.ErrRPCTxAlreadyInChain {
		return true
	}
	msg := strings.ToLower(rpcErr.Message)
	return strings.Contains(msg, "txn-already-in-mempool") || strings.Contains(msg, "txn-already-known") ||
		strings.Contains(msg, "transaction already in block chain")
}

// BroadcastTx will broadcast the given payload to BCH chain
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
	// The tx id is saved to the block meta in case it needs an errata later.
	// The meta is read and saved after the broadcast in one step
	// (updateBlockMeta): a copy read before the RPC would erase what the
	// observer or the block scan recorded at this height in the meantime.
	recordSelfTx := func(txHash string) {
		if metaErr := c.updateBlockMeta(height, func(bm *utxo.BlockMeta) {
			bm.AddSelfTransaction(txHash)
		}); metaErr != nil {
			c.logger.Err(metaErr).Msg("fail to save block metadata")
		}
	}
	// broadcast tx
	txHash := redeemTx.TxHash().String()
	_, err = c.rpc.sendRawTransaction(redeemTx)
	if err != nil {
		if isAlreadyBroadcast(err) {
			// this means the tx had been broadcast to chain, it must be another signer finished quicker then us
			c.logger.Info().Str("hash", txHash).Msg("broadcast to BCH chain by another node")
			recordSelfTx(txHash)
			if err = c.signerCacheManager.SetSigned(txOut.CacheHash(), txOut.CacheVault(c.GetChain()), txHash); err != nil {
				c.logger.Err(err).Msgf("fail to mark tx out item (%+v) as signed", txOut)
			}
			return txHash, nil
		}

		return "", fmt.Errorf("fail to broadcast transaction to chain: %w", err)
	}
	recordSelfTx(txHash)
	c.logger.Info().Str("hash", txHash).Msg("broadcast to BCH chain successfully")
	if err := c.signerCacheManager.SetSigned(txOut.CacheHash(), txOut.CacheVault(c.GetChain()), txHash); err != nil {
		c.logger.Err(err).Msgf("fail to mark tx out item (%+v) as signed", txOut)
	}
	return txHash, nil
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
		signAndBroadcast := func() {
			vaultLock := c.GetVaultLock(vault.PubKey.String())
			if vaultLock == nil {
				c.logger.Error().Msgf("fail to get signer lock for vault pub key: %s", vault.PubKey)
				return
			}
			vaultLock.Lock()
			defer vaultLock.Unlock()
			// the amount used here doesn't matter , just to see whether there are more than 15 UTXO available or not
			// (token UTXOs are never returned, so they are never consolidated)
			utxos, err := c.getUtxoToSpend(vault.PubKey, 1_000_000, 0)
			if err != nil {
				c.logger.Err(err).Msg("fail to get utxos to spend")
				return
			}
			// doesn't have enough UTXOs , don't need to consolidate
			if int64(len(utxos)) < utxosToSpend {
				return
			}
			var total uint64
			for _, item := range utxos {
				amt, convErr := toSats(item.Amount)
				if convErr != nil {
					c.logger.Err(convErr).Str("txid", item.TxID).Msg("fail to convert amount")
					return
				}
				total += amt
			}
			addr, err := vault.PubKey.GetAddress(c.cfg.ChainID)
			if err != nil {
				c.logger.Err(err).Msgf("fail to get address for pubkey:%s", vault.PubKey)
				return
			}
			// BASEChain usually pay 1.5 of the last observed fee rate
			feeRate := math.Ceil(float64(c.lastFeeRate.Load()) * 3 / 2)

			txOutItem := stypes.TxOutItem{
				Chain:       c.cfg.ChainID,
				ToAddress:   addr,
				VaultPubKey: vault.PubKey,
				Coins: common.Coins{
					common.NewCoin(c.cfg.ChainID.GetGasAsset(), cosmos.NewUint(total)),
				},
				Memo:    mem.NewConsolidateMemo().String(),
				MaxGas:  nil,
				GasRate: int64(feeRate),
			}
			if c.signerCacheManager.HasSigned(txOutItem.CacheHash()) {
				c.logger.Info().Msgf("transaction(%+v), signed before , ignore", txOutItem)
				return
			}
			height, err := c.bridge.GetBlockHeight()
			if err != nil {
				c.logger.Err(err).Msg("fail to get BASEChain block height")
				return
			}
			// ignore checkpoint since there is no risk of double spend on consolidate
			rawTx, _, _, err := c.SignTx(txOutItem, height)
			if err != nil {
				c.logger.Err(err).Msg("fail to sign consolidate txout item")
				return
			}
			if len(rawTx) == 0 {
				c.logger.Warn().Msg("signed consolidate transaction is empty, skipping broadcast")
				return
			}
			txID, err := c.BroadcastTx(txOutItem, rawTx)
			if err != nil {
				c.logger.Err(err).Msg("fail to broadcast consolidate tx")
				return
			}
			c.logger.Info().Msgf("broadcast consolidate tx successfully, hash:%s", txID)
		}

		signAndBroadcast()
	}
}
