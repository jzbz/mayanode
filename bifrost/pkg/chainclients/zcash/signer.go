package zcash

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/blang/semver"
	"github.com/btcsuite/btcd/btcec"
	btcecv2 "github.com/btcsuite/btcd/btcec/v2"
	btctxscript "github.com/btcsuite/btcd/txscript"
	"github.com/btcsuite/btcutil"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	"github.com/hashicorp/go-multierror"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	sharedtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type (
	Sighash   []byte
	Sighashes [][]byte
)

// The constants are defined in client.go

func getZECPrivateKey(key cryptotypes.PrivKey) (*btcec.PrivateKey, error) {
	privateKey, _ := btcec.PrivKeyFromBytes(btcec.S256(), key.Bytes())
	return privateKey, nil
}

func (c *Client) getChainCfg() *zec.NetworkParams {
	cn := common.CurrentChainNetwork
	switch cn {
	case common.MockNet, common.TestNet:
		return &zec.RegtestNetParams
	case common.MainNet, common.StageNet:
		return &zec.MainNetParams
	}
	return nil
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

// formatUtxoKey normalises txid:vout into lowercase keys shared by the pending/spent caches.
func formatUtxoKey(txID string, vout uint32) string {
	return fmt.Sprintf("%s:%d", strings.ToLower(txID), vout)
}

// pendingReservationKey derives a deterministic storage key for the TxOut's reserved inputs.
func pendingReservationKey(tx stypes.TxOutItem) string {
	return fmt.Sprintf("pending:%s", strings.ToLower(tx.CacheHash()))
}

func (c *Client) logReservationState(context, reservationKey string) {
	if reservationKey == "" || c.temporalStorage == nil {
		return
	}
	height, keys, err := c.temporalStorage.FindPendingTxHeight(reservationKey)
	logger := c.logger.With().
		Str("tag", "[ZEC-UTXO]").
		Str("context", context).
		Str("reservation_key", reservationKey).
		Int("utxo_count", len(keys)).
		Int64("reservation_height", height).
		Logger()
	if err != nil {
		logger.Err(err).Msg("reservation snapshot lookup failed")
		return
	}
	logger.Debug().Msg("reservation snapshot")
}

func (c *Client) logReservationSnapshot(context string, tx stypes.TxOutItem) {
	c.logReservationState(context, pendingReservationKey(tx))
}

// cleanupPendingReservation removes any remaining unused reservation for the given TxOut so
// future retries can reselect inputs.
func (c *Client) cleanupPendingReservation(tx stypes.TxOutItem) {
	c.cleanupReservationKey(pendingReservationKey(tx))
}

func (c *Client) cleanupReservationKey(reservationKey string) {
	if reservationKey == "" {
		return
	}
	c.logReservationState("cleanup.begin", reservationKey)
	if err := c.temporalStorage.DeletePendingTxUtxos(reservationKey); err != nil {
		c.logger.Err(err).
			Str("tag", "[ZEC-UTXO]").
			Str("reservation_key", reservationKey).
			Msg("fail to delete pending utxos")
	}
	c.logReservationState("cleanup.end", reservationKey)
}

// getZecUtxoToSpend selects an ordinary payment's confirmed input prefix.
// The caller includes the gas allowance in amount. Local pending/spent state may
// veto the selected plan, but must not silently select different replacement
// inputs. A checkpoint, once created, remains the source of every retry.
// The reference remains a catch-up requirement, not an input cutoff: a previous
// payment's confirmed change may be newer than the outbound's signing reference.
// RPC reads can still differ if a required input appears or is spent between
// them; this is not a historical snapshot or a shared allocation of inputs.
func (c *Client) getZecUtxoToSpend(pubKey common.PubKey, amount cosmos.Uint, reference int64) ([]rpc.Utxo, error) {
	return c.selectZecUtxos(pubKey, amount, reference, false, maxUTXOsToSpend)
}

// selectZecUtxos keeps deliberate consolidation separate from payments:
// consolidation fills its configured input target, while payments stop when
// the amount is covered. Both use confirmed inputs and complete ordering.
// maxPaymentInputs bounds an ordinary payment (see paymentInputCap); it is
// ignored for consolidation.
func (c *Client) selectZecUtxos(pubKey common.PubKey, amount cosmos.Uint, reference int64, consolidate bool, maxPaymentInputs int64) ([]rpc.Utxo, error) {
	if reference <= 0 || reference >= maxZecExpiryHeight {
		return nil, fmt.Errorf("invalid ZEC input reference: %d", reference)
	}
	tip, err := c.getBlockHeight()
	if err != nil {
		return nil, err
	}
	if tip < reference {
		return nil, fmt.Errorf("local ZEC tip %d is behind input reference %d", tip, reference)
	}
	address, err := pubKey.GetAddress(common.ZECChain)
	if err != nil {
		return nil, err
	}
	candidates, err := c.client.GetAddressUTXOs(address.String())
	if err != nil {
		return nil, fmt.Errorf("fail to get confirmed ZEC input candidates: %w", err)
	}

	// Do not merge locally tracked zero-confirmation change. A node which won
	// the broadcast race must have the same eligible inputs as its peers.
	eligible := make([]rpc.Utxo, 0, len(candidates))
	seen := make(map[string]rpc.Utxo, len(candidates))
	for _, candidate := range candidates {
		if candidate.Height <= 0 || candidate.Height > tip ||
			tip-candidate.Height+1 < MinUTXOConfirmation {
			continue
		}
		if candidate.Value <= 0 {
			continue
		}
		if valid, _ := c.getValidUTXOAddress(candidate.Script); !valid {
			continue
		}
		candidate.Txid = strings.ToLower(candidate.Txid)
		candidate.Script = strings.ToLower(candidate.Script)
		key := formatUtxoKey(candidate.Txid, candidate.Vout)
		if previous, ok := seen[key]; ok {
			if previous.Height != candidate.Height || previous.Value != candidate.Value || previous.Script != candidate.Script {
				return nil, fmt.Errorf("conflicting ZEC input metadata for %s", key)
			}
			continue
		}
		seen[key] = candidate
		eligible = append(eligible, candidate)
	}
	sort.Slice(eligible, func(i, j int) bool {
		if eligible[i].Height != eligible[j].Height {
			return eligible[i].Height < eligible[j].Height
		}
		if eligible[i].Txid != eligible[j].Txid {
			return eligible[i].Txid < eligible[j].Txid
		}
		return eligible[i].Vout < eligible[j].Vout
	})

	selected := make([]rpc.Utxo, 0, len(eligible))
	total := cosmos.ZeroUint()
	consolidationTarget := int64(0)
	if consolidate {
		consolidationTarget = c.getMaximumUtxosToSpend()
	} else if amount.IsZero() {
		return nil, errors.New("ordinary ZEC payment has no input target")
	}
	// Resolve dust provenance only when it can affect the funded prefix. Own
	// change uses the fixed vault key. Other-vault dust uses the bridge's live
	// Asgard list once per selection; this is not pinned membership.
	proofTransactions := make(map[string]*rpc.TxVerbose)
	var vaultScript []byte
	var asgardScripts map[string]struct{}
	isOtherAsgardScript := func(script []byte) (bool, error) {
		if asgardScripts == nil {
			vaults, queryErr := c.bridge.GetAsgardPubKeys()
			if queryErr != nil {
				return false, fmt.Errorf("get Asgard keys for confirmed ZEC dust: %w", queryErr)
			}
			scripts := make(map[string]struct{}, len(vaults))
			for _, vault := range vaults {
				if vault.PubKey.IsEmpty() {
					continue
				}
				sourceScript, scriptErr := zecDustVaultScript(vault.PubKey)
				if scriptErr != nil {
					return false, fmt.Errorf("invalid Asgard key for confirmed ZEC dust: %w", scriptErr)
				}
				scripts[string(sourceScript)] = struct{}{}
			}
			asgardScripts = scripts
		}
		_, ok := asgardScripts[string(script)]
		return ok, nil
	}
	for _, candidate := range eligible {
		if cosmos.NewUint(uint64(candidate.Value)).LT(c.chain.DustThreshold()) {
			if vaultScript == nil {
				vaultScript, err = zecDustVaultScript(pubKey)
				if err != nil {
					return nil, fmt.Errorf("build ZEC vault script for dust proof: %w", err)
				}
			}
			vaultChange, proofErr := c.isZecVaultChange(candidate, vaultScript, proofTransactions, isOtherAsgardScript)
			if proofErr != nil {
				return nil, fmt.Errorf("prove confirmed ZEC dust %s: %w", formatUtxoKey(candidate.Txid, candidate.Vout), proofErr)
			}
			if !vaultChange {
				continue
			}
		}
		selected = append(selected, candidate)
		total = total.AddUint64(uint64(candidate.Value))
		if total.GTE(amount) && (!consolidate || int64(len(selected)) >= consolidationTarget) {
			break
		}
		// Bound an ordinary payment to the inputs its MaxGas can pay for at
		// ZIP-317 (paymentInputCap). Past that, a dust-fragmented balance would
		// push the fee over MaxGas: the builder would clamp it and underpay the
		// tx, or refuse it under ZIP 2009. Stop here instead: the outbound stays
		// queued while consolidation reduces the dust. No input is reserved by a
		// refused selection, so consolidation of the same inputs can still run.
		if paymentInputCapReached(int64(len(selected)), maxPaymentInputs, consolidate) {
			break
		}
	}
	if len(selected) == 0 && consolidate && amount.IsZero() {
		return selected, nil
	}
	if len(selected) == 0 || total.LT(amount) {
		if total.LT(amount) && paymentInputCapReached(int64(len(selected)), maxPaymentInputs, consolidate) {
			return nil, fmt.Errorf("ZEC inputs at tip %d capped at %d by the gas limit: funded %s of %s; needs consolidation", tip, maxPaymentInputs, total, amount)
		}
		return nil, fmt.Errorf("insufficient confirmed ZEC inputs at tip %d: have %s, need %s", tip, total, amount)
	}
	for _, candidate := range selected {
		key := formatUtxoKey(candidate.Txid, candidate.Vout)
		pending, pendingErr := c.temporalStorage.IsUtxoPending(key)
		if pendingErr != nil {
			return nil, fmt.Errorf("fail to read ZEC input reservation %s: %w", key, pendingErr)
		}
		spent, spentErr := c.temporalStorage.IsUtxoSpent(key)
		if spentErr != nil {
			return nil, fmt.Errorf("fail to read ZEC input spend %s: %w", key, spentErr)
		}
		if pending || spent {
			return nil, fmt.Errorf("selected ZEC input %s is locally pending or spent; wait for reconciliation", key)
		}
	}
	return selected, nil
}

// isZecVaultChange proves a dust output's first transparent input source and
// checks it against the fixed vault script or a single live Asgard membership
// response. It never relies on local self-transaction metadata.
func (c *Client) isZecVaultChange(candidate rpc.Utxo, vaultScript []byte, transactions map[string]*rpc.TxVerbose, isOtherAsgardScript func([]byte) (bool, error)) (bool, error) {
	creating, err := c.dustProofTransaction(candidate.Txid, transactions)
	if err != nil {
		return false, err
	}
	if uint64(candidate.Vout) >= uint64(len(creating.Vout)) || creating.Vout[candidate.Vout].N != candidate.Vout {
		return false, errors.New("creating transaction has an invalid dust output index")
	}
	outputScript, err := decodeZecDustProofScript(creating.Vout[candidate.Vout].ScriptPubKey.Hex)
	if err != nil {
		return false, fmt.Errorf("decode confirmed dust output: %w", err)
	}
	candidateScript, err := hex.DecodeString(candidate.Script)
	if err != nil || !bytes.Equal(outputScript, candidateScript) || !bytes.Equal(outputScript, vaultScript) {
		return false, errors.New("confirmed dust output does not match the candidate and vault script")
	}
	// Vault outbounds have transparent inputs. Shielded-only and coinbase
	// transactions cannot prove a transparent vault source for this output.
	if len(creating.Vin) == 0 || creating.Vin[0].IsCoinBase() {
		return false, nil
	}
	input := creating.Vin[0]
	previous, err := c.dustProofTransaction(input.Txid, transactions)
	if err != nil {
		return false, err
	}
	if uint64(input.Vout) >= uint64(len(previous.Vout)) || previous.Vout[input.Vout].N != input.Vout {
		return false, errors.New("previous transaction has an invalid dust-source output index")
	}
	previousScript, err := decodeZecDustProofScript(previous.Vout[input.Vout].ScriptPubKey.Hex)
	if err != nil {
		return false, fmt.Errorf("decode confirmed dust source: %w", err)
	}
	if bytes.Equal(previousScript, vaultScript) {
		return true, nil
	}
	return isOtherAsgardScript(previousScript)
}

func zecDustVaultScript(pubKey common.PubKey) ([]byte, error) {
	pubKeyBytes, err := pubKey.Bytes()
	if err != nil {
		return nil, err
	}
	if _, err := btcecv2.ParsePubKey(pubKeyBytes); err != nil {
		return nil, fmt.Errorf("invalid secp256k1 vault key: %w", err)
	}
	return btctxscript.NewScriptBuilder().
		AddOp(btctxscript.OP_DUP).AddOp(btctxscript.OP_HASH160).
		AddData(btcutil.Hash160(pubKeyBytes)).AddOp(btctxscript.OP_EQUALVERIFY).
		AddOp(btctxscript.OP_CHECKSIG).Script()
}

func (c *Client) dustProofTransaction(txID string, transactions map[string]*rpc.TxVerbose) (*rpc.TxVerbose, error) {
	decodedID, err := hex.DecodeString(txID)
	if err != nil || len(decodedID) != 32 {
		return nil, errors.New("invalid transaction ID in confirmed dust proof")
	}
	txID = strings.ToLower(txID)
	if tx, ok := transactions[txID]; ok {
		return tx, nil
	}
	tx, err := c.client.GetRawTransactionVerboseZec(txID)
	if err != nil {
		return nil, fmt.Errorf("get confirmed dust transaction %s: %w", txID, err)
	}
	if tx == nil || !strings.EqualFold(tx.Txid, txID) {
		return nil, fmt.Errorf("confirmed dust transaction response does not match %s", txID)
	}
	transactions[txID] = tx
	return tx, nil
}

func decodeZecDustProofScript(value string) ([]byte, error) {
	script, err := hex.DecodeString(value)
	if err != nil || len(script) == 0 {
		return nil, errors.New("invalid script hex in confirmed dust proof")
	}
	if _, err := btctxscript.DisasmString(script); err != nil {
		return nil, fmt.Errorf("invalid script in confirmed dust proof: %w", err)
	}
	return script, nil
}

// getUtxoToSpend selects UTXOs for a transaction without calculating fees
// This follows the same pattern as the Bitcoin client
func (c *Client) getUtxoToSpend(pubKey common.PubKey, amount cosmos.Uint) ([]rpc.Utxo, error) {
	maxUtxosToSpend := c.getMaximumUtxosToSpend()
	addr, err := pubKey.GetAddress(common.ZECChain)
	if err != nil {
		return nil, fmt.Errorf("fail to get address from pubkey: %w", err)
	}
	utxos, err := c.client.GetAddressUTXOs(addr.String())
	if err != nil {
		return nil, fmt.Errorf("fail to get UTXOs: %w", err)
	}

	utxos, err = c.appendSelfChangeUtxos(pubKey, utxos)
	if err != nil {
		c.logger.Err(err).
			Str("tag", "[ZEC-UTXO]").
			Str("address", addr.String()).
			Msg("fail to add mempool self-change utxos")
	}

	c.logger.Debug().
		Str("tag", "[ZEC-UTXO]").
		Str("address", addr.String()).
		Int("candidate_count", len(utxos)).
		Msg("fetched candidate UTXOs for spend selection")

	// sort & spend UTXO older to younger
	// The number of confirmations is (LastHeight - UTXO.Height) + 1
	lastHeight, err := c.getBlockHeight()
	if err != nil {
		return nil, fmt.Errorf("fail to get zec current block height: %w", err)
	}
	sort.SliceStable(utxos, func(i, j int) bool {
		iConfirmations := lastHeight - utxos[i].Height + 1
		jConfirmations := lastHeight - utxos[j].Height + 1
		if iConfirmations > jConfirmations {
			return true
		} else if iConfirmations < jConfirmations {
			return false
		}
		return utxos[i].Txid < utxos[j].Txid
	})

	var selectedUtxos []rpc.Utxo
	selectedUtxos = make([]rpc.Utxo, 0, len(utxos)) // pre-allocate slice capacity
	inputAmount := cosmos.ZeroUint()
	minUTXOAmt := c.chain.DustThreshold()

	for _, utxo := range utxos {
		isValidUTXO, _ := c.getValidUTXOAddress(utxo.Script)
		if !isValidUTXO {
			c.logger.Debug().
				Str("tag", "[ZEC-UTXO]").
				Str("txid", utxo.Txid).
				Uint32("vout", utxo.Vout).
				Msg("skipping UTXO due to invalid script")
			continue
		}

		utxoKey := formatUtxoKey(utxo.Txid, utxo.Vout)
		// Reserved UTXOs belong to an in-flight outbound; skip them until the tx commits.
		isPending, err := c.temporalStorage.IsUtxoPending(utxoKey)
		if err != nil {
			c.logger.Err(err).
				Str("tag", "[ZEC-UTXO]").
				Str("txid", utxo.Txid).
				Uint32("vout", utxo.Vout).
				Msg("unable to determine pending status for utxo")
			continue
		}
		if isPending {
			c.logger.Debug().
				Str("tag", "[ZEC-UTXO]").
				Str("txid", utxo.Txid).
				Uint32("vout", utxo.Vout).
				Msg("skipping utxo reserved by in-flight transaction")
			continue
		}

		isSelfTx, isSpentUtxo := c.isSelfTransactionAndSpentUtxo(utxo.Txid, utxo.Vout)
		if isSpentUtxo {
			c.logger.Debug().
				Str("tag", "[ZEC-UTXO]").
				Str("txid", utxo.Txid).
				Uint32("vout", utxo.Vout).
				Msg("skipping UTXO already marked spent")
			continue
		}

		itemConfirmations := lastHeight - utxo.Height + 1
		// Use all UTXOs sent from asgard, regardless of confirmations or dust threshold
		if itemConfirmations < MinUTXOConfirmation || cosmos.NewUint(uint64(utxo.Value)).LT(minUTXOAmt) {
			// use all UTXOs sent from asgard, regardless of confirmations or dust threshold
			if !isSelfTx && !c.isFromAsgard(utxo.Txid) {
				continue
			}
		}

		// Add the current UTXO
		selectedUtxos = append(selectedUtxos, utxo)
		inputAmount = inputAmount.AddUint64(uint64(utxo.Value))
		c.logger.Debug().
			Str("tag", "[ZEC-UTXO]").
			Str("txid", utxo.Txid).
			Uint32("vout", utxo.Vout).
			Int("selected_count", len(selectedUtxos)).
			Str("running_input_amount", inputAmount.String()).
			Msg("selected UTXO for outbound spend")

		// in the scenario that there are too many unspent utxos available, make sure it doesn't spend too much
		// as too much UTXO will cause huge pressure on TSS, also make sure it will spend at least maxUTXOsToSpend
		// so the UTXOs will be consolidated
		if int64(len(selectedUtxos)) >= maxUtxosToSpend && inputAmount.GTE(amount) {
			c.logger.Debug().
				Str("tag", "[ZEC-UTXO]").
				Int("selected_count", len(selectedUtxos)).
				Int64("max_utxos_to_spend", maxUtxosToSpend).
				Str("requested_amount", amount.String()).
				Str("selected_amount", inputAmount.String()).
				Msg("reached selection cap for outbound spend")
			break
		}
	}

	if len(selectedUtxos) == 0 {
		c.logger.Debug().
			Str("tag", "[ZEC-UTXO]").
			Str("address", addr.String()).
			Msg("no spendable UTXOs selected")
	} else {
		c.logger.Debug().
			Str("tag", "[ZEC-UTXO]").
			Str("address", addr.String()).
			Int("selected_count", len(selectedUtxos)).
			Str("total_selected_amount", inputAmount.String()).
			Msg("completed UTXO selection for spend")
	}

	return selectedUtxos, nil
}

// appendSelfChangeUtxos merges the LevelDB-tracked self-change outputs into the live
// UTXO set so zero-conf change can immediately fund the next outbound.
func (c *Client) appendSelfChangeUtxos(pubKey common.PubKey, utxos []rpc.Utxo) ([]rpc.Utxo, error) {
	if c.temporalStorage == nil {
		return utxos, nil
	}
	// Pull every pending self-change record
	selfTracked, err := c.temporalStorage.GetSelfUtxos()
	if err != nil || len(selfTracked) == 0 {
		return utxos, err
	}
	// Filter the tracked change down to the vault address
	addr, err := pubKey.GetAddress(common.ZECChain)
	if err != nil {
		return utxos, fmt.Errorf("fail to get vault address: %w", err)
	}
	lowerAddr := strings.ToLower(addr.String())
	// Track every UTXO already returned by the node so we don’t duplicate entries
	existing := make(map[string]struct{}, len(utxos))
	for _, u := range utxos {
		existing[formatUtxoKey(u.Txid, u.Vout)] = struct{}{}
	}

	// Keep only the change outputs that belong to this vault
	var relevant []utxo.SelfTransactionOutput
	for _, record := range selfTracked {
		if strings.EqualFold(record.Address, lowerAddr) {
			relevant = append(relevant, record)
		}
	}
	if len(relevant) == 0 {
		return utxos, nil
	}

	// Build a quick lookup of the current mempool so we only reuse change
	// for transactions the node already knows about
	mempoolEntries, err := c.client.GetRawMempool()
	if err != nil {
		return utxos, fmt.Errorf("fail to get raw mempool: %w", err)
	}
	mempoolSet := make(map[string]struct{}, len(mempoolEntries))
	for _, txid := range mempoolEntries {
		mempoolSet[strings.ToLower(txid)] = struct{}{}
	}

	for _, record := range relevant {
		// Skip utxos already returned by getaddressutxos – they’re confirmed now
		key := strings.ToLower(record.UtxoKey)
		if _, ok := existing[key]; ok {
			c.logger.Debug().
				Str("tag", "[ZEC-UTXO]").
				Str("txid", record.TxID).
				Uint32("vout", record.Vout).
				Msg("removing confirmed self-change record")
			if err := c.temporalStorage.DeleteSelfUtxo(key); err != nil {
				c.logger.Err(err).
					Str("tag", "[ZEC-UTXO]").
					Str("utxo_key", key).
					Msg("fail to drop confirmed self-change utxo")
			}
			continue
		}
		// Skip utxos not in mempool
		if _, ok := mempoolSet[strings.ToLower(record.TxID)]; !ok {
			c.logger.Debug().
				Str("tag", "[ZEC-UTXO]").
				Str("txid", record.TxID).
				Uint32("vout", record.Vout).
				Msg("removing stale self-change record not found in mempool")
			if err := c.temporalStorage.DeleteSelfUtxo(key); err != nil {
				c.logger.Err(err).
					Str("tag", "[ZEC-UTXO]").
					Str("utxo_key", key).
					Msg("fail to drop stale self-change utxo")
			}
			continue
		}
		// The change output is still pending –> add it to spend set
		utxos = append(utxos, rpc.Utxo{
			Txid:   record.TxID,
			Vout:   record.Vout,
			Script: record.Script,
			Value:  record.Value,
			Height: record.Height,
		})
		existing[key] = struct{}{}
		c.logger.Debug().
			Str("tag", "[ZEC-UTXO]").
			Str("txid", record.TxID).
			Uint32("vout", record.Vout).
			Msg("added tracked self-change utxo to spend set")
	}
	c.logger.Debug().
		Str("tag", "[ZEC-UTXO]").
		Int("tracked_candidates", len(relevant)).
		Int("merged_utxos", len(utxos)).
		Msg("evaluated pending self-change utxos")
	return utxos, nil
}

func (c *Client) isSelfTransactionAndSpentUtxo(txID string, voutIndex uint32) (bool, bool) {
	utxoKey := formatUtxoKey(txID, voutIndex)
	isSpent, err := c.temporalStorage.IsUtxoSpent(utxoKey)
	if err != nil {
		c.logger.Err(err).Msg("fail to check spent utxo state")
	}
	bms, err := c.temporalStorage.GetBlockMetas()
	if err != nil {
		c.logger.Err(err).Msg("fail to get block metas")
		return false, isSpent
	}
	isSelf := false
	for _, bm := range bms {
		for _, tx := range bm.SelfTransactions {
			if strings.EqualFold(tx, txID) {
				c.logger.Debug().Msgf("%s is self transaction", txID)
				isSelf = true
				break
			}
		}
		if isSelf {
			break
		}
	}
	return isSelf, isSpent
}

// collectMempoolSpentUtxos builds a set of utxo keys currently spent by mempool transactions.
// This helps detect stale spent-cache entries for vins that are actually free to use.
func (c *Client) collectMempoolSpentUtxos() (map[string]struct{}, error) {
	mempoolTxIDs, err := c.client.GetRawMempool()
	if err != nil {
		return nil, fmt.Errorf("fail to get mempool txids: %w", err)
	}
	if len(mempoolTxIDs) == 0 {
		return nil, nil
	}

	verboseTxs, verboseErrs, err := c.client.BatchGetRawTransactionVerbose(mempoolTxIDs)
	if err != nil {
		return nil, fmt.Errorf("fail to get verbose mempool txs: %w", err)
	}

	spent := make(map[string]struct{})
	for idx, tx := range verboseTxs {
		if tx == nil {
			if len(verboseErrs) > idx && verboseErrs[idx] != nil {
				c.logger.Err(verboseErrs[idx]).Msg("fail to fetch mempool tx verbose data")
			}
			continue
		}
		for _, vin := range tx.Vin {
			if vin.IsCoinBase() {
				continue
			}
			spent[formatUtxoKey(vin.Txid, vin.Vout)] = struct{}{}
		}
	}

	return spent, nil
}

// checkpointBranchStale reports whether the branch a checkpointed tx signs
// under differs from the branch of the next block to be mined (chain tip + 1)
// per the local zebra upgrade schedule. When they differ, the tx commits to a
// branch id the network no longer accepts (ZIP-244) and can never be mined. The
// caller must reconcile the original transaction before retiring it.
func (c *Client) checkpointBranchStale(ptx zec.PartialTx, chainTip int64) (bool, error) {
	checkpointHeight := ptx.Height
	if chainTip <= 0 || chainTip >= math.MaxUint32 || checkpointHeight == 0 {
		return false, fmt.Errorf("invalid checkpoint/tip heights: %d/%d", checkpointHeight, chainTip)
	}
	if int64(checkpointHeight) > chainTip+1 {
		return false, fmt.Errorf("local ZEC tip %d is behind checkpoint target %d", chainTip, checkpointHeight)
	}
	info, err := c.client.GetBlockchainInfo()
	if err != nil {
		return false, fmt.Errorf("fail to get zcash upgrade schedule: %w", err)
	}
	ckBranch := ptx.BranchId
	if ckBranch == 0 {
		if ckBranch, err = c.legacyCheckpointBranch(checkpointHeight); err != nil {
			return false, err
		}
	}
	nextBranch, err := branchIDFromSchedule(info, uint32(chainTip+1))
	if err != nil {
		return false, fmt.Errorf("fail to get branch id for next block %d: %w", chainTip+1, err)
	}
	return ckBranch != nextBranch, nil
}

// vinsUnspent verifies checkpoint inputs against both the persisted spent cache and the
// current Zcashd view for the vault address.
// Return true if all the vins in PartialTx are unspent.
func (c *Client) vinsUnspent(pubKey common.PubKey, ptx zec.PartialTx) (bool, error) {
	addr, err := pubKey.GetAddress(common.ZECChain)
	if err != nil {
		return false, fmt.Errorf("fail to get address from vault pubkey: %w", err)
	}
	rpcUtxos, err := c.client.GetAddressUTXOs(addr.String())
	if err != nil {
		return false, fmt.Errorf("fail to get address utxos: %w", err)
	}
	onChainUnspentUtxos := make(map[string]struct{}, len(rpcUtxos))
	for _, utxo := range rpcUtxos {
		onChainUnspentUtxos[formatUtxoKey(utxo.Txid, utxo.Vout)] = struct{}{}
	}

	mempoolSpentUtxos, mempoolErr := c.collectMempoolSpentUtxos()
	if mempoolErr != nil {
		c.logger.Err(mempoolErr).Msg("fail to collect mempool spent utxos; falling back to spent cache only")
	}

	allUnspent := true
	for idx, input := range ptx.Inputs {
		utxoKey := formatUtxoKey(input.Txid, input.Vout)
		_, onChainUnspent := onChainUnspentUtxos[utxoKey]
		inMempoolSpent := false
		if mempoolSpentUtxos != nil {
			_, inMempoolSpent = mempoolSpentUtxos[utxoKey]
		}

		isSpent, err := c.temporalStorage.IsUtxoSpent(utxoKey)
		if err != nil {
			return false, fmt.Errorf("fail to check spent state for utxo %s: %w", utxoKey, err)
		}
		if isSpent {
			if onChainUnspent && !inMempoolSpent {
				c.logger.Warn().
					Int("input_index", idx).
					Str("utxo_key", utxoKey).
					Msg("checkpoint vin marked spent in cache but available on chain and not in mempool - treating as spent")
			} else {
				c.logger.Warn().
					Int("input_index", idx).
					Str("utxo_key", utxoKey).
					Bool("mempool_spent", inMempoolSpent).
					Msg("checkpoint vin is already marked spent")
			}
			allUnspent = false
			continue
		}
		if inMempoolSpent {
			// Node may still show the UTXO as unspent, mempool-spent should fail the vin
			c.logger.Warn().
				Int("input_index", idx).
				Str("utxo_key", utxoKey).
				Msg("checkpoint vin being spent by mempool")
			allUnspent = false
			continue
		}
		if !onChainUnspent {
			c.logger.Warn().
				Int("input_index", idx).
				Str("utxo_key", utxoKey).
				Msg("checkpoint vin missing from node unspent set")
			allUnspent = false
		}
	}
	return allUnspent, nil
}

func (c *Client) getBlockHeight() (int64, error) {
	height, err := c.client.GetLatestHeight()
	if err != nil {
		return 0, fmt.Errorf("fail to get latest block height: %w", err)
	}
	return height, nil
}

func (c *Client) getZECPaymentAmount(tx stypes.TxOutItem) cosmos.Uint {
	amtToPay := tx.Coins.GetCoin(common.ZECAsset).Amount

	// If MaxGas is specified, add it to the amount to make sure we have enough inputs
	if !tx.MaxGas.IsEmpty() {
		gasAmt := tx.MaxGas.ToCoins().GetCoin(common.ZECAsset).Amount
		amtToPay = amtToPay.Add(gasAmt)
	}

	return amtToPay
}

// SignTx builds and signs the outbound transaction. Returns the signed transaction, a
// serialized checkpoint on error, and an error.
func (c *Client) SignTx(tx stypes.TxOutItem, mayachainHeight int64) ([]byte, []byte, *stypes.TxInItem, error) {
	return c.signTx(tx, mayachainHeight, nil)
}

// A fresh consolidation already resolved its historical version before
// journaling the checkpoint. Restored attempts enter through SignTx as usual.
func (c *Client) signTx(tx stypes.TxOutItem, mayachainHeight int64, signingVersion *semver.Version) (_signedTx []byte, _checkpointBytes []byte, _txIn *stypes.TxInItem, err error) {
	if !tx.Chain.Equals(common.ZECChain) {
		return nil, nil, nil, errors.New("not ZEC chain")
	}

	// skip outbounds without coins
	if tx.Coins.IsEmpty() {
		return nil, nil, nil, nil
	}

	chainHeight, err := c.getBlockHeight()
	if err != nil {
		return nil, tx.Checkpoint, nil, err
	}
	if signed, cacheErr := c.reconcileSignedCache(tx, chainHeight); cacheErr != nil {
		return nil, tx.Checkpoint, nil, cacheErr
	} else if signed {
		if len(tx.Checkpoint) > 0 {
			txID, lookupErr := c.signerCacheManager.GetTransactionHash(tx.CacheHash())
			if lookupErr == nil && txID != "" {
				if mined, confirmErr := c.confirmedTransaction(txID); confirmErr == nil && mined {
					if finalizeErr := c.finalizeReservation(tx, txID); finalizeErr != nil {
						return nil, tx.Checkpoint, nil, finalizeErr
					}
					return nil, nil, nil, nil
				}
			}
		}
		return nil, tx.Checkpoint, nil, fmt.Errorf("transaction(%+v), signed before , ignore", tx)
	}
	var ptx zec.PartialTx
	var checkpoint []byte
	if len(tx.Checkpoint) > 0 {
		var initialPtx zec.PartialTx
		if err = json.Unmarshal(tx.Checkpoint, &initialPtx); err != nil {
			return nil, tx.Checkpoint, nil, fmt.Errorf("failed to unmarshal ZEC checkpoint: %w", err)
		}
		vaultPubKeyBytes, keyErr := tx.VaultPubKey.Bytes()
		if keyErr != nil {
			return nil, tx.Checkpoint, nil, keyErr
		}
		// Checkpoints written before the branch id was recorded are rebuilt
		// under the branch they were originally signed with, so the txid still
		// matches their reservation; a NU6.3 attempt past NU7 is then retired
		// as branch-stale below instead of being re-signed under another id.
		if initialPtx.BranchId == 0 {
			if initialPtx.BranchId, err = c.legacyCheckpointBranch(initialPtx.Height); err != nil {
				return nil, tx.Checkpoint, nil, err
			}
		}
		// Rebuild exactly the original seed, including zero-expiry legacy attempts.
		// Height, expiry, inputs and outputs are never refreshed from local state.
		ptx, err = zec.BuildPtxChecked(vaultPubKeyBytes, initialPtx, c.getChainCfg().Net)
		if err != nil {
			return nil, tx.Checkpoint, nil, fmt.Errorf("rust build_ptx failed on checkpoint: %w", err)
		}
		checkpoint = tx.Checkpoint
		if validityErr := c.checkPartialTxValidity(ptx, chainHeight); validityErr != nil {
			if !errors.Is(validityErr, sharedtypes.ErrTxExpired) {
				return nil, checkpoint, nil, validityErr
			}
			mined, retireErr := c.reconcileExpiredAttempt(tx, ptx, chainHeight)
			if mined && retireErr == nil {
				return nil, nil, nil, nil
			}
			return nil, checkpoint, nil, retireErr
		}
		// A seed with a shielded output is not signed under NU8, nor while
		// Sapling outputs are disabled at the outbound's height or at the
		// latest MAYA height: keep it, unsigned, until it expires and is retired
		// above. The mimir is read only for a seed with a shielded output.
		saplingOff := false
		if hasShieldedOutput(ptx, c.getChainCfg().Net) {
			var offErr error
			saplingOff, offErr = c.saplingOutputsDisabledAtOrNow(mayachainHeight, nil)
			if offErr != nil {
				return nil, checkpoint, nil, offErr
			}
		}
		if shieldedErr := checkShieldedOutputs(ptx, saplingOff, c.getChainCfg().Net); shieldedErr != nil {
			return nil, checkpoint, nil, shieldedErr
		}
		unspent, vinErr := c.vinsUnspent(tx.VaultPubKey, ptx)
		if vinErr != nil {
			return nil, checkpoint, nil, vinErr
		}
		if !unspent {
			mined, lookupErr := c.confirmedTransaction(hex.EncodeToString(ptx.Txid))
			if lookupErr != nil {
				return nil, checkpoint, nil, lookupErr
			}
			if mined {
				if err = c.recordSignedAttempt(tx, hex.EncodeToString(ptx.Txid), ptx.ExpiryHeight); err != nil {
					return nil, checkpoint, nil, err
				}
				return nil, nil, nil, nil
			}
			// Missing/mempool-spent inputs are not proof the original payment is
			// terminal. Keep its seed and reservations until expiry or confirmation.
			return nil, checkpoint, nil, errors.New("checkpoint inputs unavailable; retaining original ZEC attempt")
		}
		if err = c.reservePartialTx(tx, ptx); err != nil {
			return nil, checkpoint, nil, err
		}
	} else {
		var version semver.Version
		if signingVersion != nil {
			version = *signingVersion
		} else {
			version, err = c.bridge.GetMayachainVersionAtHeight(mayachainHeight)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("fail to get MAYA version: %w", err)
			}
		}
		_, keys, lookupErr := c.temporalStorage.FindPendingTxHeight(pendingReservationKey(tx))
		if lookupErr != nil {
			return nil, nil, nil, lookupErr
		}
		if len(keys) != 0 {
			return nil, nil, nil, errors.New("ZEC input reservation exists without checkpoint; refusing to replace an unknown attempt")
		}
		state, heightErr := c.resolveSigningState(mayachainHeight, version)
		if heightErr != nil {
			return nil, nil, nil, heightErr
		}
		// TODO(ZEC-1.135): After deterministicSigningVersion's cleanup conditions hold,
		// run this fresh-attempt expiry check unconditionally.
		if version.GTE(deterministicSigningVersion) {
			// A fresh, unsigned attempt can expire while waiting for eligible
			// inputs. Retire it before selection errors hide that terminal state.
			if expiryErr := checkZecExpiry(uint32(state.expiry), chainHeight); expiryErr != nil {
				return nil, nil, nil, expiryErr
			}
		}
		ptx, checkpoint, err = c.buildPtxWithInputs(tx, state, nil)
		if err != nil {
			return nil, checkpoint, nil, fmt.Errorf("fail to build ZEC outbound: %w", err)
		}
		if err = c.checkPartialTxValidity(ptx, chainHeight); err != nil {
			c.cleanupPendingReservation(tx) // no signature has been requested
			return nil, checkpoint, nil, err
		}
	}

	{ // debug logs
		c.logger.Debug().Msgf("ptx to sign: Height: %d, Fee: %d", ptx.Height, ptx.Fee)
		for i, input := range ptx.Inputs {
			c.logger.Debug().Msgf("ptx Input[%d]: %v", i, input)
		}
		for i, output := range ptx.Outputs {
			c.logger.Debug().Msgf("ptx Output[%d]: %v", i, output)
		}
	}
	if len(ptx.Outputs) < 1 || len(ptx.Outputs) > 2 {
		return nil, checkpoint, nil, fmt.Errorf("invalid count of ptx outputs (1 or 2): %d", len(ptx.Outputs))
	}

	// A ZEC vault payout must keep at least one transparent output (the recipient
	// or the vault change); see hasTransparentOutput. A fresh attempt is already
	// refused in buildPtxWithInputs, before any input is reserved. This check
	// covers a checkpoint written by an earlier binary without that guard. It is
	// broader than checkShieldedOutputs, which refuses shielded outputs only
	// under NU8 or when Sapling outputs are disabled.
	if !hasTransparentOutput(ptx, c.getChainCfg().Net) {
		return nil, checkpoint, nil, fmt.Errorf("refuse to sign ZEC vault payout with no transparent output (%d outputs)", len(ptx.Outputs))
	}

	// buildPtx returns the calculated gas
	// this check is to ensure the calculated gas doesn't exceed TxOutItem.MaxGas
	gasCoins := tx.MaxGas.ToCoins()
	if len(gasCoins) > 0 && gasCoins[0].Asset.Equals(common.ZECAsset) && gasCoins[0].Amount.BigInt().Uint64() < ptx.Fee {
		return nil, checkpoint, nil, fmt.Errorf("gas fee must not exceed TxOutItem.MaxGas: %d", ptx.Fee)
	}

	var txBytes []byte
	// The transaction seed stays immutable; party selection follows the shared
	// TSS live-height path so a failed leader is not pinned for this attempt.
	txBytes, err = c.signPtx(ptx, tx, mayachainHeight, 0)
	if err != nil {
		return nil, checkpoint, nil, fmt.Errorf("fail to sign partial txs: %w", err)
	}

	// TSS/proving may consume the remaining lifetime. On an RPC outage retain
	// the signed bytes: BroadcastTx will require a fresh tip before submitting.
	if latest, heightErr := c.getBlockHeight(); heightErr == nil {
		chainHeight = latest
		if validityErr := c.checkPartialTxValidity(ptx, latest); errors.Is(validityErr, sharedtypes.ErrTxExpired) {
			mined, retireErr := c.reconcileExpiredAttempt(tx, ptx, latest)
			if mined && retireErr == nil {
				return nil, nil, nil, nil
			}
			return txBytes, checkpoint, nil, retireErr
		}
	}

	{ // debug logs
		c.logger.Debug().Msgf("ptx txid: %v", hex.EncodeToString(ptx.Txid))
		for i, sigHash := range ptx.Sighashes {
			c.logger.Debug().Msgf("ptx Sighashes[%d]: %s", i, hex.EncodeToString(sigHash))
		}
		c.logger.Debug().Msgf("ptx pyload: %v", hex.EncodeToString(txBytes))
	}

	// create the observation to be sent by the signer before broadcast
	amt := ptx.Outputs[0].Amount // the first output is the outbound amount
	gas := ptx.Fee
	var txIn *stypes.TxInItem
	sender, err := tx.VaultPubKey.GetAddress(tx.Chain)
	if err != nil {
		return txBytes, checkpoint, nil, err
	}
	txID := strings.ToLower(hex.EncodeToString(ptx.Txid))
	txIn = stypes.NewTxInItem(
		chainHeight+1,
		txID,
		tx.Memo,
		sender.String(),
		// report the receiver actually paid, not the raw destination: for a unified
		// address the built tx pays a single receiver, so echoing tx.ToAddress here
		// would make the signer's own observation disagree with what the block
		// scanner parses off-chain, and outbound matching compares this string.
		ptx.Outputs[0].Address,
		common.NewCoins(
			common.NewCoin(c.chain.GetGasAsset(), cosmos.NewUint(amt)),
		),
		common.Gas(common.NewCoins(
			common.NewCoin(c.chain.GetGasAsset(), cosmos.NewUint(gas)),
		)),
		tx.VaultPubKey,
		"",
		"",
		nil,
	)

	return txBytes, checkpoint, txIn, err
}

// BroadcastTx will broadcast the given payload to ZEC chain
func (c *Client) BroadcastTx(txOut stypes.TxOutItem, payload []byte) (string, error) {
	c.logReservationSnapshot("broadcast.begin", txOut)
	height, err := c.getBlockHeight()
	if err != nil {
		return "", fmt.Errorf("fail to get block height: %w", err)
	}
	canonicalID, err := c.client.GetRawTxID(payload)
	if err != nil {
		return "", fmt.Errorf("fail to decode canonical ZEC transaction ID: %w", err)
	}
	alreadyMinedID, err := c.checkBroadcastValidity(payload, height, canonicalID)
	if err != nil {
		if errors.Is(err, sharedtypes.ErrTxExpired) {
			if clearErr := c.signerCacheManager.ClearSignedTransaction(txOut.CacheHash(), canonicalID); clearErr != nil {
				return "", clearErr
			}
			if releaseErr := c.temporalStorage.DeletePendingTxUtxos(pendingReservationKey(txOut), canonicalID); releaseErr != nil {
				return "", releaseErr
			}
		}
		return "", err
	}
	broadcastMeta, metaErr := c.temporalStorage.GetBlockMeta(height)
	if metaErr != nil {
		c.logger.Err(metaErr).Msgf("fail to get blockmeta for height: %d", height)
	}
	if broadcastMeta == nil {
		broadcastMeta = utxo.NewBlockMeta("", height, "")
	}
	defer func() {
		if saveErr := c.temporalStorage.SaveBlockMeta(height, broadcastMeta); saveErr != nil {
			c.logger.Err(saveErr).Msg("fail to save block metadata")
		}
	}()
	txId := alreadyMinedID
	var broadcastErr error
	if txId == "" {
		txId, broadcastErr = c.client.BroadcastRawTx(payload)
	}
	if broadcastErr != nil && !isAlreadyBroadcastError(broadcastErr) {
		c.logger.Error().
			Str("tag", "[ZEC-TX]").
			Str("tx_hex", truncateTxHex(payload)).
			Str("to_address", txOut.ToAddress.String()).
			Str("memo", txOut.Memo).
			Msg("broadcast to ZEC chain failed")
		return "", fmt.Errorf("fail to broadcast transaction to chain: %w", broadcastErr)
	}
	if txId == "" {
		txId = canonicalID // idempotent duplicate response with no RPC return ID
	}
	if !strings.EqualFold(txId, canonicalID) {
		return "", fmt.Errorf("ZEC broadcast response ID %s does not match canonical payload ID %s", txId, canonicalID)
	}
	broadcastMeta.AddSelfTransaction(txId)
	if broadcastErr != nil {
		c.logger.Info().Str("hash", txId).Msg("broadcast on ZEC chain by another node")
	} else {
		c.logger.Info().Str("hash", txId).Msg("broadcast to ZEC chain successfully")
	}

	_, expiry, err := zecWireHeader(payload)
	if err != nil {
		return "", err
	}
	// Persist deduplication evidence before releasing the pending reservation.
	if err := c.recordSignedAttempt(txOut, txId, expiry); err != nil {
		return "", err
	}
	if broadcastErr == nil {
		c.trackSelfChangeUtxos(txOut, txId, height)
	}

	return txId, nil
}

func isAlreadyBroadcastError(err error) bool {
	if err == nil {
		return false
	}

	msg := strings.ToLower(err.Error())
	// Accept idempotent duplicate responses from both zcashd and Zebra.
	return strings.Contains(msg, "already in block chain") || // zcashd
		strings.Contains(msg, "transaction already exists in mempool") || // Zebra
		strings.Contains(msg, "transaction was committed to the best chain") // Zebra
}

func (c *Client) finalizeReservation(txOut stypes.TxOutItem, expectedID ...string) error {
	reservationKey := pendingReservationKey(txOut)
	committed, reservationHeight, commitErr := c.temporalStorage.CommitPendingTxSpends(reservationKey, expectedID...)
	switch {
	case commitErr != nil:
		c.logger.Err(commitErr).
			Str("tag", "[ZEC-UTXO]").
			Str("reservation_key", reservationKey).
			Int64("reservation_height", reservationHeight).
			Msg("fail to commit pending utxos for broadcast tx")
		// Treat commit failures like a broadcast failure: keep the reservation pending so
		// future buildPtx calls don't reuse the inputs. Retry the commit on the next
		// broadcast attempt (which will see "already in block chain").
		return fmt.Errorf("fail to commit pending utxos: %w", commitErr)
	case reservationHeight <= 0:
		c.logger.Warn().
			Str("reservation_key", reservationKey).
			Msg("no reservation height found for broadcast tx")
	default:
		if len(committed) == 0 {
			c.logger.Warn().
				Str("tag", "[ZEC-UTXO]").
				Str("reservation_key", reservationKey).
				Int64("reservation_height", reservationHeight).
				Msg("no pending utxos found for broadcast tx")
		} else {
			c.logger.Debug().
				Str("tag", "[ZEC-UTXO]").
				Str("reservation_key", reservationKey).
				Int("utxo_count", len(committed)).
				Int64("reservation_height", reservationHeight).
				Msg("committed pending utxos for broadcast tx")
			// Drop any matching self-change entries
			// DeleteSelfUtxo is a no-op when the key wasn't tracked as self-change
			for _, key := range committed {
				if err := c.temporalStorage.DeleteSelfUtxo(key); err != nil {
					c.logger.Err(err).
						Str("tag", "[ZEC-UTXO]").
						Str("self_change_key", key).
						Msg("fail to drop consumed self-change utxo")
				}
			}
		}
		// sanity check log
		{
			height, keys, err := c.temporalStorage.FindPendingTxHeight(reservationKey)
			c.logger.Debug().
				Err(err).
				Str("tag", "[ZEC-UTXO]").
				Str("reservation_key", reservationKey).
				Int("utxo_count", len(keys)).
				Int64("reservation_height", height).
				Msg("found pending after committed pending utxos for broadcast tx")
		}
	}

	c.logReservationSnapshot("broadcast.after_cleanup", txOut)
	return nil
}

// persistPendingSelfChange is intentionally a no-op — see the block comment
// below. trackSelfChangeUtxos still records self-change UTXOs correctly via
// the RPC-decode fallback path at signer.go:944+.
func (c *Client) persistPendingSelfChange(ptx zec.PartialTx, changeAddr common.Address, height int64) error {
	// Least Authority Issue C follow-up (Bitol on !811): the previous
	// implementation used the ptx.Outputs iteration index as the on-chain
	// vout number. handle_receiver in chain/zec/src/tx.rs routes Sapling
	// / Orchard recipients through the shielded builders, which emit NO
	// transparent vout — so the ptx.Outputs[N] index and the on-chain
	// vout N diverge whenever a shielded recipient precedes the vault
	// change (change is always transparent). On a Sapling-recipient
	// refund, the change lands at on-chain vout 0 but the cache would
	// record vout 1 — a prevout that does not exist.
	//
	// This has been latent since the feature landed. trackSelfChangeUtxos
	// looked pending records up by the real broadcast txid, which never
	// matched the internal-order ptx.Txid before Issue C's endianness
	// fix — so the cached path was always dead and the RPC-decode
	// fallback (signer.go:944+, which reads real rawTx.Vout indices from
	// zebrad) always ran. Correcting the txid to display order makes the
	// cached path live and the bogus vout fatal, precisely on
	// shielded-recipient outbounds (Sapling swap-with-refund actors in
	// test-simulation).
	//
	// Rather than replicate handle_receiver's routing logic Go-side
	// (fragile: Sapling-first-from-1.130 UA selection today, potential
	// future changes as ZIP 2006 evolves), drop the pending cache
	// entirely. The RPC fallback in trackSelfChangeUtxos always produces
	// correct data — one extra RPC round-trip per outbound in exchange
	// for a class of bugs that this cache made silent.
	return nil
}

// trackSelfChangeUtxos records outbound change outputs so they can be spent before confirmation
func (c *Client) trackSelfChangeUtxos(txOut stypes.TxOutItem, txID string, height int64) {
	if txID == "" || c.temporalStorage == nil {
		return
	}
	// First, try to reuse the pending metadata captured during buildPtx
	lowerTxID := strings.ToLower(txID)
	if pending, err := c.temporalStorage.GetPendingSelfChange(lowerTxID); err != nil {
		c.logger.Err(err).
			Str("tag", "[ZEC-UTXO]").
			Str("txid", txID).
			Msg("fail to load pending self-change metadata")
	} else if len(pending) > 0 {
		for i := range pending {
			// Refresh the height reference to the latest block height observed locally
			pending[i].Height = height + 1
		}
		if err := c.temporalStorage.SaveSelfUtxos(pending); err != nil {
			c.logger.Err(err).
				Str("tag", "[ZEC-UTXO]").
				Str("txid", txID).
				Msg("fail to persist pending self-change utxos")
			return
		}
		if err := c.temporalStorage.DeletePendingSelfChange(lowerTxID); err != nil {
			c.logger.Err(err).
				Str("tag", "[ZEC-UTXO]").
				Str("txid", txID).
				Msg("fail to delete pending self-change metadata after save")
		}
		c.logger.Debug().
			Str("tag", "[ZEC-UTXO]").
			Str("txid", txID).
			Int("change_outputs", len(pending)).
			Msg("tracked self-change utxos from cached metadata")
		return
	}

	// If we have no cached data (e.g. after restart), fall back to decoding the tx from RPC
	vaultAddr, err := txOut.VaultPubKey.GetAddress(common.ZECChain)
	if err != nil {
		c.logger.Err(err).Msg("fail to get vault address for self-change tracking")
		return
	}
	rawTx, err := c.client.GetRawTransactionVerboseZec(txID)
	if err != nil {
		c.logger.Err(err).
			Str("txid", txID).
			Msg("fail to fetch raw transaction for self-change tracking")
		return
	}

	pseudoHeight := height + 1
	fromAddr := vaultAddr.String()
	lowerTxID = strings.ToLower(rawTx.Txid)
	outputs := make([]utxo.SelfTransactionOutput, 0, len(rawTx.Vout))
	for _, vout := range rawTx.Vout {
		if len(vout.ScriptPubKey.Addresses) == 0 {
			continue
		}
		// Find the change output
		var isChange bool
		for _, addr := range vout.ScriptPubKey.Addresses {
			if strings.EqualFold(addr, fromAddr) {
				isChange = true
				break
			}
		}
		if !isChange {
			continue
		}
		// Convert the change amount into zatoshis
		zats, err := zec.ZecToUint(vout.Value)
		if err != nil {
			c.logger.Err(err).
				Str("txid", txID).
				Uint32("vout", vout.N).
				Msg("fail to convert change amount to zats")
			continue
		}
		outputs = append(outputs, utxo.SelfTransactionOutput{
			UtxoKey: formatUtxoKey(rawTx.Txid, vout.N),
			TxID:    lowerTxID,
			Vout:    vout.N,
			Address: fromAddr,
			Value:   zats.BigInt().Int64(),
			Script:  vout.ScriptPubKey.Hex,
			Height:  pseudoHeight,
		})
	}
	if len(outputs) == 0 {
		c.logger.Debug().
			Str("tag", "[ZEC-UTXO]").
			Str("txid", txID).
			Msg("no self-change outputs detected to track")
		return
	}

	if err := c.temporalStorage.SaveSelfUtxos(outputs); err != nil {
		c.logger.Err(err).
			Str("txid", txID).
			Msg("fail to persist self-change utxos")
		return
	}
	c.logger.Debug().
		Str("tag", "[ZEC-UTXO]").
		Str("txid", txID).
		Int("change_outputs", len(outputs)).
		Msg("tracked self-change utxos for zero-conf reuse")
}

func truncateTxHex(payload []byte) string {
	const maxLen = 160
	hexStr := hex.EncodeToString(payload)
	if len(hexStr) <= maxLen {
		return hexStr
	}
	return hexStr[:maxLen] + "..."
}

// consolidateUTXOs only required when there is a new block
func (c *Client) consolidateUTXOs(_ int64) {
	defer func() {
		c.wg.Done()
		c.consolidateInProgress.Store(false)
	}()
	if halted, haltErr := utxo.IsSigningHalted(c.bridge, common.ZECChain); haltErr != nil || halted {
		c.logger.Info().Err(haltErr).Msg("skipping ZEC consolidation while signing is halted or halt state unavailable")
		return
	}
	var err error
	var nodeStatus types.NodeStatus
	nodeStatus, err = c.bridge.FetchNodeStatus()
	if err != nil {
		c.logger.Err(err).Msg("fail to get node status")
		return
	}
	if nodeStatus != types.NodeStatus_Active {
		c.logger.Info().Msgf("node is not active , doesn't need to consolidate utxos")
		return
	}
	memo := mem.NewConsolidateMemo().String()
	var vaults types.Vaults
	vaults, err = c.bridge.GetAsgards()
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
		signAndBroadcast := func() {
			vaultLock := c.GetVaultLock(vault.PubKey.String())
			if vaultLock == nil {
				c.logger.Error().Msgf("fail to get signer lock for vault pub key: %s", vault.PubKey)
				return
			}
			vaultLock.Lock()
			defer vaultLock.Unlock()

			if handled, retryErr := c.resumeConsolidation(vault.PubKey); handled || retryErr != nil {
				if retryErr != nil {
					c.logger.Err(retryErr).Msg("fail to resume ZEC consolidation")
				}
				return
			}

			state, err := c.consolidationSigningState(vault.BlockHeight)
			if err != nil {
				if errors.Is(err, errConsolidationBeforeActivation) {
					c.logger.Info().Msg("skipping ZEC consolidation before activation")
				} else {
					c.logger.Err(err).Msg("fail to get shared ZEC consolidation height")
				}
				return
			}
			var utxos []rpc.Utxo
			// TODO(ZEC-1.135): After deterministicSigningVersion's cleanup conditions hold,
			// keep confirmed consolidation input selection; delete the legacy selector branch.
			if state.version.GTE(deterministicSigningVersion) {
				utxos, err = c.selectZecUtxos(vault.PubKey, cosmos.ZeroUint(), state.reference, true, 0)
			} else {
				utxos, err = c.getUtxoToSpend(vault.PubKey, cosmos.ZeroUint())
			}
			if err != nil {
				c.logger.Err(err).Msg("fail to get filtered utxos")
				return
			}

			if int64(len(utxos)) < utxosToSpend {
				c.logger.Debug().Msgf("no need to consolidate, utxo count: %d", len(utxos))
				return
			}
			c.logger.Info().Msgf("starting consolidation, utxo count: %d", len(utxos))

			totalAmount := cosmos.ZeroUint()
			for _, item := range utxos {
				totalAmount = totalAmount.AddUint64(uint64(item.Value))
			}

			var vaultAddr common.Address
			vaultAddr, err = vault.PubKey.GetAddress(common.ZECChain)
			if err != nil {
				c.logger.Err(err).Msgf("fail to get ZEC address for pubkey:%s", vault.PubKey)
				return
			}

			// Consolidate: 1 transparent output + short "consolidate" memo OP_RETURN
			// fits in 2 ZIP-317 output actions, so outCount=2 is a safe estimate.
			var maxFeeRate uint64
			feeRule := zip317FeeRule(state.version, c.getChainCfg().Net, state.reference+1)
			maxFeeRate, err = feeRule.CalculateFee(uint64(utxosToSpend), 2, 0)
			if err != nil {
				c.logger.Err(err).Msgf("fail to calculate consolidate fee for %d utxos", utxosToSpend)
				return
			}
			txOutItem = stypes.TxOutItem{
				Chain:       common.ZECChain,
				ToAddress:   vaultAddr,
				VaultPubKey: vault.PubKey,
				Coins: common.Coins{
					common.NewCoin(common.ZECAsset, totalAmount),
				},
				Memo:    memo,
				MaxGas:  nil,
				GasRate: int64(maxFeeRate),
			}

			if c.signerCacheManager.HasSigned(txOutItem.CacheHash()) {
				c.logger.Info().Msgf("transaction(%+v), signed before , ignore", txOutItem)
				return
			}

			if err = c.signAndBroadcastConsolidation(txOutItem, state, utxos); err != nil {
				c.logger.Err(err).Msg("fail to sign or broadcast ZEC consolidation")
			}
		}

		signAndBroadcast()
	}
}

func (c *Client) signPtx(ptx zec.PartialTx, tx stypes.TxOutItem, mayachainHeight int64, tssHeight ...int64) ([]byte, error) {
	var err error
	if len(ptx.Sighashes) == 0 {
		return nil, errors.New("no sighashes")
	}

	// sign the sighashes
	var signatures [][]byte
	signatures, err = c.signPtxParallel(ptx, tx, mayachainHeight, true, tssHeight...) // true = parallel
	if err != nil {
		return nil, fmt.Errorf("fail to sign ZEC sighash with TSS remote signer: %w", err)
	}

	// Check if signatures is nil or empty
	if signatures == nil {
		return nil, errors.New("no signatures produced")
	}

	var pubKeyByts []byte
	pubKeyByts, err = tx.VaultPubKey.Bytes()
	if err != nil {
		return nil, fmt.Errorf("fail to get vault pubkey bytes from tx pub key:%s, err: %w", tx.VaultPubKey, err)
	}
	if ptx.BranchId == 0 {
		return nil, errors.New("refusing to sign ZEC tx without a node-reported consensus branch id")
	}
	var txBytes []byte
	txBytes, err = zec.ApplySignaturesChecked(pubKeyByts, ptx, signatures, c.getChainCfg().Net)
	if err != nil {
		return nil, fmt.Errorf("fail to apply ZEC sighash signatures: %w", err)
	}

	// Log enough context to reconstruct the signed transaction if we later hit broadcast errors.
	var inputTotal uint64
	for _, in := range ptx.Inputs {
		inputTotal += in.Value
	}
	var outputTotal uint64
	for _, out := range ptx.Outputs {
		outputTotal += out.Amount
	}
	c.logger.Debug().
		Str("tag", "[ZEC-TX]").
		Str("tx_hex", truncateTxHex(txBytes)).
		Uint64("input_total", inputTotal).
		Uint64("transparent_output_total", outputTotal).
		Uint64("declared_fee", ptx.Fee).
		Msg("ZEC transaction signed and ready for broadcast")

	return txBytes, nil
}

func (c *Client) signPtxParallel(ptx zec.PartialTx, tx stypes.TxOutItem, mayachainHeight int64, parallel bool, tssHeight ...int64) ([][]byte, error) {
	wg := &sync.WaitGroup{}
	var utxoErr error
	var partyFormationFailures int
	// pre-allocate the signature slice with the correct size
	signatures := make([][]byte, len(ptx.Sighashes))

	// Use a mutex to protect concurrent access to signatures and utxoErr
	mu := &sync.Mutex{}

	sign := func(idx int, sigHash []byte) {
		if parallel {
			defer wg.Done()
		}
		signature, err := c.signSigHash(sigHash, tx, mayachainHeight, tssHeight...)
		if err != nil {
			mu.Lock()
			utxoErr = multierror.Append(utxoErr, err)
			if isConsolidationPartyFormationFailure(err) {
				partyFormationFailures++
			}
			mu.Unlock()
			// do not assign to signatures[idx] if there's an error, it will remain nil
			return
		}

		// only assign valid non-nil signatures
		if signature != nil {
			// write signature to a pre-allocated slot
			signatures[idx] = signature
		}
	}

	for idx, sigHash := range ptx.Sighashes {
		if parallel {
			wg.Add(1)
			go sign(idx, sigHash)
		} else {
			sign(idx, sigHash)
		}
	}
	if parallel {
		wg.Wait()
	}

	// if any signing goroutine reported an error
	// return the (possibly partially nil) signatures and the error
	if utxoErr != nil {
		if len(ptx.Sighashes) > 0 && partyFormationFailures == len(ptx.Sighashes) {
			utxoErr = &consolidationPartyFormationError{utxoErr}
		}
		return signatures, utxoErr
	}

	// sanity check to ensure all signatures were produced
	for i, sig := range signatures {
		if sig == nil {
			return signatures, fmt.Errorf("signature for input %d was not generated (nil), last error: %w", i, utxoErr)
		}
	}

	return signatures, nil
}

func (c *Client) signSigHash(sigHash Sighash, tx stypes.TxOutItem, mayachainHeight int64, tssHeight ...int64) ([]byte, error) {
	signable := c.ksWrapper.GetSignable(tx.VaultPubKey, tss.NewUTXOSigningIntent(tx, mayachainHeight), tssHeight...)
	if signable == nil {
		return nil, fmt.Errorf("fail to get signable for vault pubkey: %s", tx.VaultPubKey.String())
	}
	signature, err := signable.Sign(sigHash)
	if err != nil {
		var keysignError tss.KeysignError
		if errors.As(err, &keysignError) {
			if len(keysignError.Blame.BlameNodes) == 0 {
				// TSS doesn't know which node to blame
				return nil, fmt.Errorf("fail to sign sigHash: %w", err)
			}

			// key sign error forward the keysign blame to mayachain
			txID, postErr := c.bridge.PostKeysignFailure(keysignError.Blame, mayachainHeight, tx.Memo, tx.Coins, tx.VaultPubKey)
			if postErr != nil {
				c.logger.Error().Err(postErr).Msg("fail to post keysign failure to mayachain")
				return nil, fmt.Errorf("fail to post keysign failure to MAYA Chain (%v): %w", postErr, err)
			}
			c.logger.Info().Str("tx_id", txID.String()).Msgf("post keysign failure to mayachain")
		}
		return nil, fmt.Errorf("fail to sign tx input: %w", err)
	}

	// Remove redundant error check
	if signature == nil {
		return nil, errors.New("signature is nil after signing")
	}
	return signature.Serialize(), nil
}

// saplingOutputsDisabledAt reports whether ZEC outbounds scheduled at the MAYA
// block mayaHeight pay transparent receivers only (common.ZECSaplingOutputsDisabled):
// version is the network version at mayaHeight, and the mimir and its admin
// lock are read at the same height, so every TSS party builds the same
// transaction whatever its latest state. As in the state machine
// (zecSaplingOutputsSwitch), a positive value counts only with the admin lock
// the 1.135.5 admin set adds: a value from a node vote or an admin set before
// 1.135.5 is ignored. Below 1.135.5 nothing is read. A read error fails the
// attempt, which is retried: guessing would let the parties sign different
// bytes.
func (c *Client) saplingOutputsDisabledAt(mayaHeight int64, version semver.Version) (bool, error) {
	if !common.ZECSaplingOutputsDisabled(version, 1) {
		return false, nil
	}
	key := constants.MimirKeyZECSaplingOutputsDisabled
	value, err := c.bridge.GetMimirAtHeight(key, mayaHeight)
	if err != nil {
		return false, fmt.Errorf("fail to get %s at MAYA height %d: %w", key, mayaHeight, err)
	}
	if !common.ZECSaplingOutputsDisabled(version, value) {
		return false, nil
	}
	locked, err := c.bridge.GetAdminMimirLockAtHeight(key, mayaHeight)
	if err != nil {
		return false, fmt.Errorf("fail to get %s admin lock at MAYA height %d: %w", key, mayaHeight, err)
	}
	return locked, nil
}

// saplingOutputsDisabledLatest reports whether Sapling outputs are disabled at
// the latest MAYA state this node sees, with the same admin-lock rule as
// saplingOutputsDisabledAt. It only ever adds refusals, so it does not have to
// agree across signers. version is the network version at the
// outbound's height: the version gate uses it rather than the live version
// (which never selects destination policy), and the live version can only be
// higher.
func (c *Client) saplingOutputsDisabledLatest(version semver.Version) (bool, error) {
	if !common.ZECSaplingOutputsDisabled(version, 1) {
		return false, nil
	}
	key := constants.MimirKeyZECSaplingOutputsDisabled
	value, err := c.bridge.GetMimir(key)
	if err != nil {
		return false, fmt.Errorf("fail to get %s: %w", key, err)
	}
	if !common.ZECSaplingOutputsDisabled(version, value) {
		return false, nil
	}
	locked, err := c.bridge.GetAdminMimirLock(key)
	if err != nil {
		return false, fmt.Errorf("fail to get %s admin lock: %w", key, err)
	}
	return locked, nil
}

// saplingOutputsDisabledAtOrNow reports whether Sapling outputs are disabled at
// the outbound's MAYA height or at the latest MAYA height. version is the
// network version at mayaHeight when the caller has it.
func (c *Client) saplingOutputsDisabledAtOrNow(mayaHeight int64, version *semver.Version) (bool, error) {
	if version == nil {
		v, err := c.bridge.GetMayachainVersionAtHeight(mayaHeight)
		if err != nil {
			return false, fmt.Errorf("fail to get historical MAYA version: %w", err)
		}
		version = &v
	}
	off, err := c.saplingOutputsDisabledAt(mayaHeight, *version)
	if err != nil || off {
		return off, err
	}
	return c.saplingOutputsDisabledLatest(*version)
}

// hasShieldedOutput reports whether ptx has an output that is not a single
// transparent receiver.
func hasShieldedOutput(ptx zec.PartialTx, net zec.Network) bool {
	for _, output := range ptx.Outputs {
		if !zec.IsTransparentReceiver(output.Address, net) {
			return true
		}
	}
	return false
}

// maxPaymentInputsScan bounds the paymentInputCap search. It is far above the
// input count a ZEC transaction can carry (100 kB / ~150 bytes per P2PKH input).
const maxPaymentInputsScan = 1000

// paymentInputCap returns the input cap for an ordinary payment: the largest
// input count whose ZIP-317 fee, priced by feeForInputs with the same receiver,
// memo and change the builder uses, still fits under the outbound's MaxGas.
// The cap therefore follows the gas MAYA actually granted (the posted network
// fee, which tracks the MaxUTXOsToSpend mimir, scaled up on chain), never
// refuses a payout that MaxGas can fund, and never lets the fee pass MaxGas.
// Without MaxGas it falls back to maxUTXOsToSpend. It is at least 1: a single
// input is what any payout needs, and the builder handles its fee as before.
func paymentInputCap(maxGas uint64, feeForInputs func(inputs uint64) (uint64, error)) int64 {
	if maxGas == 0 {
		return maxUTXOsToSpend
	}
	maxInputs := int64(1)
	for inputs := uint64(2); inputs <= maxPaymentInputsScan; inputs++ {
		fee, err := feeForInputs(inputs)
		if err != nil || fee > maxGas {
			break
		}
		maxInputs = int64(inputs)
	}
	return maxInputs
}

// paymentInputCapReached reports whether an ordinary payment has already
// selected maxInputs inputs (see paymentInputCap). Consolidation ignores the
// cap because it deliberately spends many inputs.
func paymentInputCapReached(selected, maxInputs int64, consolidate bool) bool {
	return !consolidate && selected >= maxInputs
}

// hasTransparentOutput reports whether ptx has at least one single transparent
// receiver output (the recipient or the vault change). An older observer
// drops a shielded vault spend without one, and a current one sees it only if
// it can decrypt the shielded output. Until enough observers can see such a
// payout, MAYA could treat it as unsigned and reschedule it, paying twice.
func hasTransparentOutput(ptx zec.PartialTx, net zec.Network) bool {
	for _, output := range ptx.Outputs {
		if zec.IsTransparentReceiver(output.Address, net) {
			return true
		}
	}
	return false
}

// checkShieldedOutputs refuses a transaction with an output that is not a
// single transparent receiver (a Sapling or Orchard output) when Sapling
// outputs are disabled for the outbound, or when the transaction is signed
// under NU8. MAYA vault inputs are transparent: from NU8 a Sapling output is
// invalid (ZIP 219, nonnegative Sapling value balance), and from NU6.3 an
// Orchard output already was (ZIP 2006). Refusing before the keysign spends no
// signing round on a transaction the network rejects; the outbound stays
// queued for MAYAChain to reschedule or recover.
func checkShieldedOutputs(ptx zec.PartialTx, saplingOutputsDisabled bool, net zec.Network) error {
	if !saplingOutputsDisabled && ptx.BranchId != zecBranchNU8 {
		return nil
	}
	for _, output := range ptx.Outputs {
		if !zec.IsTransparentReceiver(output.Address, net) {
			return fmt.Errorf("refusing to sign a shielded ZEC output to %s (branch %#x, Sapling outputs disabled: %t)", output.Address, ptx.BranchId, saplingOutputsDisabled)
		}
	}
	return nil
}

// builds a partial Zcash transaction for signing
func (c *Client) buildPtx(tx stypes.TxOutItem, mayachainHeight int64) (zec.PartialTx, []byte, error) {
	version, err := c.bridge.GetMayachainVersionAtHeight(mayachainHeight)
	if err != nil {
		return zec.PartialTx{}, nil, fmt.Errorf("fail to get historical MAYA signing version: %w", err)
	}
	state, err := c.resolveSigningState(mayachainHeight, version)
	if err != nil {
		return zec.PartialTx{}, nil, err
	}
	return c.buildPtxWithInputs(tx, state, nil)
}

// Consolidation supplies the inputs used to calculate its self-payment. Ordinary
// payments select their inputs here, using the already resolved signing state.
func (c *Client) buildPtxWithInputs(tx stypes.TxOutItem, state zecSigningState, utxos []rpc.Utxo) (zec.PartialTx, []byte, error) {
	version := state.version
	// Preserve released preactivation address policy. Activated attempts use the
	// same historical version for destination validation and receiver selection.
	if version.LT(deterministicSigningVersion) {
		var versionErr error
		version, versionErr = c.bridge.GetMayachainVersion()
		if versionErr != nil {
			return zec.PartialTx{}, nil, fmt.Errorf("fail to get mayachain network version: %w", versionErr)
		}
	}
	err := zec.ValidateAddress(tx.ToAddress.String(), c.getChainCfg().Net, version)
	if err != nil {
		return zec.PartialTx{}, nil, fmt.Errorf("tx toAddress is invalid: %s, err: %w", tx.ToAddress, err)
	}

	// Resolve the UA receiver at the selected policy version, rather than
	// letting the Rust builder pick it. build_unauthorized_tx is Sapling-first
	// unconditionally -- it cannot know the MAYA network version -- while the state
	// machine's NormalizeZcashAddressForOutbound is gated at 1.131.0. During a
	// rolling upgrade the builder would therefore pay Sapling while
	// matchActionItemV127 still expects Orchard: a mixed signing party produces
	// different sighashes (keysign fails), and an all-new-binary party broadcasts a
	// tx matching no action item (outbound never resolved, observers slashed).
	// Normalizing up front hands the builder a single-receiver address, so its
	// internal ordering can no longer disagree with consensus.
	toAddress, err := zec.NormalizeAddressForOutbound(tx.ToAddress.String(), c.getChainCfg().Net, version)
	if err != nil {
		return zec.PartialTx{}, nil, fmt.Errorf("fail to normalize outbound address %s: %w", tx.ToAddress, err)
	}
	// From 1.135.5, while ZEC Sapling outputs are disabled at this outbound's
	// MAYA height, pay the transparent receiver the state machine now expects
	// (ZIP 219: a Sapling output funded from the transparent vault is invalid
	// from NU8). A transparent receiver is the same either way, so the mimir
	// is read only when the receiver selected so far is shielded.
	saplingOff := false
	if !zec.IsTransparentReceiver(toAddress, c.getChainCfg().Net) {
		saplingOff, err = c.saplingOutputsDisabledAt(state.mayaHeight, state.version)
		if err != nil {
			return zec.PartialTx{}, nil, err
		}
		if saplingOff {
			toAddress, err = zec.NormalizeAddressForTransparentOutbound(tx.ToAddress.String(), c.getChainCfg().Net, version)
			if err != nil {
				return zec.PartialTx{}, nil, fmt.Errorf("refusing to sign ZEC outbound to %s while Sapling outputs are disabled: %w", tx.ToAddress, err)
			}
		} else {
			// Off at the outbound's height but on at the latest MAYA height:
			// the outbound was scheduled before the switch. Its bytes follow the
			// scheduled height, which would pay a shielded receiver, so refuse
			// it; MAYAChain reschedules it after the switch, where it is paid on
			// the transparent receiver or recovered. Refusing only costs
			// liveness, so signers briefly disagreeing on the latest state is
			// safe.
			latestOff, latestErr := c.saplingOutputsDisabledLatest(state.version)
			if latestErr != nil {
				return zec.PartialTx{}, nil, latestErr
			}
			if latestOff {
				return zec.PartialTx{}, nil, fmt.Errorf("refusing to sign a shielded ZEC output to %s: Sapling outputs are disabled at the latest MAYA height", tx.ToAddress)
			}
		}
	}

	// get vault pubk bytes
	vaultPubKeyBytes, err := tx.VaultPubKey.Bytes()
	if err != nil {
		return zec.PartialTx{}, nil, fmt.Errorf("fail to get vault pubkey bytes: %w", err)
	}

	zecHeight, expiryHeight := state.reference, state.expiry

	parsedMemo, err := mem.ParseMemo(common.LatestVersion, tx.Memo)
	if err != nil {
		return zec.PartialTx{}, nil, fmt.Errorf("fail to parse memo: %w", err)
	}

	// get from address
	from, err := tx.VaultPubKey.GetAddress(common.ZECChain)
	if err != nil {
		return zec.PartialTx{}, nil, fmt.Errorf("fail to get zec address from tx vault pub key: %s, err: %w", tx.VaultPubKey, err)
	}

	getZecUtxos := func(rpcUtxos []rpc.Utxo) []zec.Utxo {
		utxos := make([]zec.Utxo, len(rpcUtxos))
		for i, utxo := range rpcUtxos {
			utxos[i] = zec.Utxo{
				Txid:   utxo.Txid,
				Height: uint32(utxo.Height),
				Value:  uint64(utxo.Value),
				Vout:   utxo.Vout,
				Script: utxo.Script,
			}
		}
		return utxos
	}

	// Get UTXOs to spend
	targetAmount := c.getZECPaymentAmount(tx)
	c.logger.Debug().
		Str("tag", "[ZEC-UTXO]").
		Str("vault_pubkey", tx.VaultPubKey.String()).
		Str("target_amount", targetAmount.String()).
		Msg("starting UTXO selection for buildPtx")
	if utxos == nil {
		// TODO(ZEC-1.135): After deterministicSigningVersion's cleanup conditions hold,
		// keep confirmed input selection; delete the legacy selector branch.
		if state.version.GTE(deterministicSigningVersion) {
			consolidate := parsedMemo.GetType() == mem.TxConsolidate
			maxInputs := int64(0) // consolidation is not capped
			if !consolidate {
				feeRule := zip317FeeRule(state.version, c.getChainCfg().Net, zecHeight+1)
				maxInputs = paymentInputCap(tx.MaxGas.ToCoins().GetCoin(common.ZECAsset).Amount.Uint64(), func(inputs uint64) (uint64, error) {
					return feeRule.CalculateOutboundFee(inputs, toAddress, tx.Memo, true, uint32(zecHeight+1), c.getChainCfg().Net)
				})
			}
			utxos, err = c.selectZecUtxos(tx.VaultPubKey, targetAmount, zecHeight, consolidate, maxInputs)
		} else {
			utxos, err = c.getUtxoToSpend(tx.VaultPubKey, targetAmount)
		}
	}
	if err != nil {
		c.logger.Debug().
			Str("tag", "[ZEC-UTXO]").
			Str("vault_pubkey", tx.VaultPubKey.String()).
			Err(err).
			Msg("UTXO selection failed")
		return zec.PartialTx{}, nil, fmt.Errorf("fail to get utxos to spend: %w", err)
	}
	if len(utxos) == 0 {
		c.logger.Debug().
			Str("tag", "[ZEC-UTXO]").
			Str("vault_pubkey", tx.VaultPubKey.String()).
			Msg("no UTXOs returned from selection")
		return zec.PartialTx{}, nil, errors.New("no utxo to spend found")
	}

	// Calculate total input amount
	totalInputAmount := cosmos.ZeroUint()
	for _, utxo := range utxos {
		totalInputAmount = totalInputAmount.AddUint64(uint64(utxo.Value))
	}

	// Calculate fee based on ZIP-317 inputs/outputs.
	// fee is computed against the SAME normalized receiver the builder will pay,
	// so the ZIP-317 action counts match the bundle actually emitted.
	feeRule := zip317FeeRule(state.version, c.getChainCfg().Net, zecHeight+1)
	fee, err := feeRule.CalculateOutboundFee(
		uint64(len(utxos)),
		toAddress,
		tx.Memo,
		true,
		uint32(zecHeight+1),
		c.getChainCfg().Net,
	)
	if err != nil {
		return zec.PartialTx{}, nil, err
	}

	// customer payment amount
	amountToCustomer := tx.Coins.GetCoin(common.ZECAsset).Amount

	memo := parsedMemo

	c.logger.Debug().
		Str("tag", "[ZEC-UTXO]").
		Str("tx.Memo", tx.Memo).
		Stringer("total_input_amount", totalInputAmount).
		Stringer("tx.MaxGas", tx.MaxGas.ToCoins().GetCoin(common.ZECAsset).Amount).
		Int("utxo_count", len(utxos)).
		Uint64("fee_calculated", fee).
		Stringer("amount_to_customer", amountToCustomer).
		Msg("amount of selected UTXOs and calculated fee")

	// If maximum gas is specified, ensure we don't exceed it
	if !tx.MaxGas.IsEmpty() {
		maxGasCoin := tx.MaxGas.ToCoins().GetCoin(common.ZECAsset)
		if fee > maxGasCoin.Amount.Uint64() {
			if feeRule == zec.Zip317Revision2 {
				return zec.PartialTx{}, nil, fmt.Errorf("ZEC ZIP 2009 fee %d exceeds MaxGas %s for %d inputs", fee, maxGasCoin.Amount, len(utxos))
			}
			// Preserve the pre-activation fee cap for older signing attempts.
			c.logger.Info().Msgf("max gas: %s, however estimated gas need %d", tx.MaxGas, fee)
			fee = maxGasCoin.Amount.Uint64()
		} else if fee < maxGasCoin.Amount.Uint64() && memo.GetType() == mem.TxMigrate {
			// If we use less gas than allocated, add the difference to the customer's payment
			gap := maxGasCoin.Amount.Uint64() - fee
			c.logger.Info().Msgf("max gas is: %s, however only: %d is required, gap: %d goes to the vault migrated to", tx.MaxGas, fee, gap)
			amountToCustomer = amountToCustomer.Add(cosmos.NewUint(gap))
		}
	} else if memo.GetType() == mem.TxYggdrasilReturn || memo.GetType() == mem.TxConsolidate {
		c.logger.Info().Msgf("yggdrasil return asset or consolidate tx, need gas: %d", fee)
		amountToCustomer = common.SafeSub(amountToCustomer, cosmos.NewUint(fee))
	}

	if totalInputAmount.LT(amountToCustomer.AddUint64(fee)) {
		return zec.PartialTx{}, nil, fmt.Errorf("total utxo amount (%s) is less than out amount (%s) + gas (%d) = (%s)", totalInputAmount, amountToCustomer, fee, amountToCustomer.AddUint64(fee))
	}

	// Calculate change
	change := uint64(0)
	if totalInputAmount.GT(amountToCustomer.AddUint64(fee)) {
		change = totalInputAmount.Sub(amountToCustomer).SubUint64(fee).BigInt().Uint64()
	}

	c.logger.Debug().Str("tag", "[ZEC-UTXO]").Msgf("total inputs: %d, to customer: %d, gas: %d, change: %d",
		totalInputAmount.Uint64(), amountToCustomer, fee, change)
	c.logger.Debug().
		Str("tag", "[ZEC-UTXO]").
		Int("input_count", len(utxos)).
		Str("total_inputs", totalInputAmount.String()).
		Str("customer_amount", amountToCustomer.String()).
		Uint64("gas", fee).
		Uint64("change", change).
		Msg("calculated spend breakdown")

	// Use the next block after the agreed ZEC reference. A local branch check
	// may postpone/retire this attempt, but must never mutate its signed seed.
	ptx := zec.PartialTx{
		Height:       uint32(zecHeight + 1),
		ExpiryHeight: uint32(expiryHeight),
		Inputs:       getZecUtxos(utxos),
		Fee:          fee,
		Outputs: []zec.Output{
			{
				Address: toAddress,
				Amount:  amountToCustomer.BigInt().Uint64(),
				Memo:    tx.Memo,
			},
		},
	}

	// Add change output if needed
	if change > 0 {
		c.logger.Info().Msgf("send %d back to self", change)
		c.logger.Debug().
			Str("tag", "[ZEC-UTXO]").
			Uint64("change", change).
			Str("self_address", from.String()).
			Msg("creating change output")
		ptx.Outputs = append(ptx.Outputs, zec.Output{
			Address: from.String(),
			Amount:  change,
			Memo:    "",
		})
	}

	c.logger.Debug().Msgf("ZEC gas fee in ptx: %d for (inputs: %d, outputs: %d, memo len: %d)", ptx.Fee, len(ptx.Inputs), len(ptx.Outputs), len(ptx.Outputs[0].Memo))

	// Sign under the consensus branch the local zebra node reports for the
	// target height, recorded in the checkpoint so every retry signs the same
	// digest. No branch, no signing: a wrong id invalidates every signature.
	if ptx.BranchId, err = c.branchIDForHeight(ptx.Height); err != nil {
		return zec.PartialTx{}, nil, err
	}
	if err = checkShieldedOutputs(ptx, saplingOff, c.getChainCfg().Net); err != nil {
		return zec.PartialTx{}, nil, err
	}
	// Refuse a payout with no transparent output here, before the checkpoint,
	// the pending self-change and the input reservation exist. Refused later,
	// its reserved inputs would block every other payout and consolidation of
	// the vault until the attempt expired. See hasTransparentOutput.
	if !hasTransparentOutput(ptx, c.getChainCfg().Net) {
		return zec.PartialTx{}, nil, fmt.Errorf("refuse to build ZEC payout to %s with no transparent output (%d outputs)", toAddress, len(ptx.Outputs))
	}

	// serialize the initial ptx for the checkpoint
	checkpoint, err := json.Marshal(ptx)
	if err != nil {
		return zec.PartialTx{}, nil, fmt.Errorf("failed to marshal initial PartialTx for checkpoint: %w", err)
	}

	// call the Rust function to build the partial transaction
	ptx, err = zec.BuildPtxChecked(vaultPubKeyBytes, ptx, c.getChainCfg().Net)
	if err != nil {
		return zec.PartialTx{}, checkpoint, fmt.Errorf("rust build_ptx failed: %w", err)
	}
	// ptx.Height must stay at the target (build) height: ApplySignatures rebuilds
	// the tx from it, and a different height across an upgrade boundary would
	// change the branch id and invalidate the TSS signatures. Reservation and
	// self-change bookkeeping use zecHeight separately.

	ptxID := hex.EncodeToString(ptx.Txid)
	if err := c.persistPendingSelfChange(ptx, from, zecHeight); err != nil {
		c.logger.Err(err).
			Str("tag", "[ZEC-UTXO]").
			Str("txid", ptxID).
			Msg("fail to record pending self-change utxos")
	}
	c.logger.Info().Str("txid", ptxID).Int("num_sighashes", len(ptx.Sighashes)).Msg("Rust build_ptx successful")
	c.logger.Debug().
		Str("tag", "[ZEC-UTXO]").
		Str("txid", ptxID).
		Int("input_count", len(ptx.Inputs)).
		Int("output_count", len(ptx.Outputs)).
		Msg("partial transaction ready for signing")

	// sanity check sighashes were populated
	if len(ptx.Sighashes) != len(ptx.Inputs) {
		return zec.PartialTx{}, checkpoint, fmt.Errorf("number of sighashes (%d) does not match number of inputs (%d)", len(ptx.Sighashes), len(ptx.Inputs))
	}

	// Record the key("pending:<cacheHash>")->utxos mapping so later broadcasts can atomically finalise it.
	reservationKey := pendingReservationKey(tx)
	if err := c.reservePartialTx(tx, ptx); err != nil {
		// Without persisting the reservation we risk double-spending, so abort the build and retry later.
		return zec.PartialTx{}, checkpoint, fmt.Errorf("fail to save pending spent utxos: %w", err)
	} else {
		c.logReservationState("build_ptx.save_pending", reservationKey)
	}

	return ptx, checkpoint, nil
}
