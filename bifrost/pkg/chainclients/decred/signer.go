package decred

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/decred/dcrd/wire"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/decred/core"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/decred/rpc"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/signercache"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type dcrSignCheckpoint struct {
	UnsignedTx    []byte      `json:"unsigned_tx"`
	SelectedUTXOs []core.UTXO `json:"selected_utxos"`
	FeeAtoms      uint64      `json:"fee_atoms"`
	PaymentAtoms  uint64      `json:"payment_atoms"`
	ChangeAtoms   uint64      `json:"change_atoms"`
	EstimatedSize int64       `json:"estimated_size"`
	VaultScript   []byte      `json:"vault_script"`
}

func (c *Client) getMaximumUTXOsToSpend() int {
	const mimirMaxUTXOsToSpend = "MaxUTXOsToSpend"
	val, err := c.bridge.GetMimir(mimirMaxUTXOsToSpend)
	if err != nil {
		c.logger.Err(err).Msg("fail to get MaxUTXOsToSpend")
	}
	if val <= 0 {
		return core.MaxUTXOsToSpend
	}
	return int(val)
}

func (c *Client) resolveGasRate(tx stypes.TxOutItem) uint64 {
	if tx.GasRate > 0 {
		return uint64(tx.GasRate)
	}
	feeAtoms, txSize, err := c.store.GetTransactionFee()
	if err == nil && feeAtoms > 0 && txSize > 0 {
		return feeAtoms / uint64(txSize)
	}
	if last := c.lastFeeRate.Load(); last > 0 {
		return last
	}
	return core.DefaultMinSatsPerByte
}

// dcrSignerCacheHash keeps scheduled outbound cache keys unchanged while binding
// local consolidation receipts to the sorted outpoint set so successive disjoint
// consolidation batches with identical totals never collide.
func dcrSignerCacheHash(tx stypes.TxOutItem, inputs []*wire.TxIn) string {
	if tx.Memo != "consolidate" {
		return tx.CacheHash()
	}
	outpoints := make([]string, len(inputs))
	for i, in := range inputs {
		outpoints[i] = core.OutPoint{
			TxID: in.PreviousOutPoint.Hash.String(),
			Vout: in.PreviousOutPoint.Index,
		}.Key()
	}
	sort.Strings(outpoints)
	identity := tx.CacheVault(tx.Chain) + "|" + strings.Join(outpoints, "|")
	return fmt.Sprintf("dcr-consolidation-v1-%X", sha256.Sum256([]byte(identity)))
}

// verifyBroadcast checks whether a recorded broadcast txID is live on Decred
// (mempool, unvoted tip, or PoS-approved canonical block) vs definitively absent
// or stakeholder-disapproved.
func (c *Client) verifyBroadcast(txID string) signercache.LookupResult {
	ctx, cancel := context.WithTimeout(context.Background(), c.rpcTimeout())
	defer cancel()
	switch core.VerifyTxPresence(ctx, c.rpc, txID) {
	case core.TxPresenceFound:
		return signercache.LookupFound
	case core.TxPresenceNotFound:
		return signercache.LookupNotFound
	default:
		return signercache.LookupAmbiguous
	}
}

func (c *Client) hasSignedDCRTx(tx stypes.TxOutItem, cacheHash string) bool {
	check := c.signerCacheManager.SignTxCacheCheck(
		cacheHash,
		signercache.SkipSignerCacheGate(c.bridge, c.GetChain()),
		c.verifyBroadcast,
	)
	check.Log(c.logger, tx)
	return check.SkipSign
}

// SignTx builds, checkpoints, signs (via TSS or node key), and txscript-verifies
// a Decred outbound, migration, or consolidation transaction.
func (c *Client) SignTx(tx stypes.TxOutItem, mayachainHeight int64) ([]byte, []byte, *stypes.TxInItem, error) {
	if !tx.Chain.Equals(common.DCRChain) {
		return nil, nil, nil, errors.New("not DCR chain")
	}
	if tx.Coins.IsEmpty() {
		return nil, nil, nil, nil
	}
	if tx.Memo != "consolidate" {
		if c.hasSignedDCRTx(tx, tx.CacheHash()) {
			return nil, nil, nil, nil
		}
	}
	if !tx.ToAddress.IsChain(common.DCRChain, common.LatestVersion) {
		c.incSignerError("invalid_to_address")
		return nil, nil, nil, fmt.Errorf("to address %s is not a valid DCR address", tx.ToAddress)
	}

	vaultAddr, err := tx.VaultPubKey.GetAddress(common.DCRChain)
	if err != nil || vaultAddr.IsEmpty() {
		return nil, nil, nil, fmt.Errorf("fail to derive DCR vault address for %s: %w", tx.VaultPubKey, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), c.rpcTimeout())
	defer cancel()

	var unsigned *core.UnsignedTx
	var checkpointBytes []byte

	// Reuse existing round-7 checkpoint strictly; never silently rebuild a new tx
	// when a checkpoint exists, as an earlier attempt may have produced signature shares.
	if len(tx.Checkpoint) > 0 {
		var cp dcrSignCheckpoint
		if err := json.Unmarshal(tx.Checkpoint, &cp); err != nil {
			return nil, nil, nil, fmt.Errorf("fail to unmarshal DCR checkpoint: %w", err)
		}
		if len(cp.UnsignedTx) == 0 {
			return nil, nil, nil, errors.New("empty unsigned tx in DCR checkpoint")
		}
		var msgTx wire.MsgTx
		if err := msgTx.Deserialize(bytes.NewReader(cp.UnsignedTx)); err != nil {
			return nil, nil, nil, fmt.Errorf("fail to deserialize DCR checkpoint tx: %w", err)
		}
		unspent, err := c.inputsStillUnspent(ctx, cp.SelectedUTXOs)
		if err != nil {
			return nil, tx.Checkpoint, nil, fmt.Errorf("fail to verify DCR checkpoint vins: %w", err)
		}
		if !unspent {
			c.logger.Warn().Stringer("in_hash", tx.InHash).Msg("checkpoint DCR vin already spent, aborting SignTx")
			return nil, nil, nil, nil
		}
		unsigned = &core.UnsignedTx{
			MsgTx:         &msgTx,
			SelectedUTXOs: cp.SelectedUTXOs,
			FeeAtoms:      cp.FeeAtoms,
			PaymentAtoms:  cp.PaymentAtoms,
			ChangeAtoms:   cp.ChangeAtoms,
			EstimatedSize: cp.EstimatedSize,
			VaultScript:   cp.VaultScript,
		}
		checkpointBytes = tx.Checkpoint
	} else {
		// Fetch live consensus-verified, PoS-approved (confirmations >= 2) vault UTXOs.
		utxos, err := c.store.GetVerifiedUTXOs(ctx, c.rpc, vaultAddr.String(), core.MinSpendableConfirmations)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("fail to get verified DCR vault UTXOs: %w", err)
		}

		mode := core.TxModeOutbound
		if parsedMemo, mErr := mem.ParseMemo(common.LatestVersion, tx.Memo); mErr == nil {
			switch parsedMemo.GetType() {
			case mem.TxMigrate:
				mode = core.TxModeMigrate
			case mem.TxConsolidate:
				mode = core.TxModeConsolidate
			case mem.TxYggdrasilReturn:
				mode = core.TxModeYggdrasilReturn
			}
		}

		var maxGasAtoms uint64
		if !tx.MaxGas.IsEmpty() {
			maxGasAtoms = tx.MaxGas.ToCoins().GetCoin(common.DCRAsset).Amount.Uint64()
		}

		minRate, maxRate := c.feeRateBounds()
		unsigned, err = core.BuildUnsignedTx(core.TxBuildRequest{
			FromVaultAddress: vaultAddr.String(),
			ToAddress:        tx.ToAddress.String(),
			AmountAtoms:      tx.Coins.GetCoin(common.DCRAsset).Amount.Uint64(),
			Memo:             tx.Memo,
			GasRateAtomsPerB: c.resolveGasRate(tx),
			MinSatsPerByte:   minRate,
			MaxSatsPerByte:   maxRate,
			MaxGasAtoms:      maxGasAtoms,
			MaxUTXOsToSpend:  c.getMaximumUTXOsToSpend(),
			UTXOs:            utxos,
			Params:           c.params,
			IsConsolidate:    mode == core.TxModeConsolidate,
		}, mode)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("fail to build unsigned DCR tx: %w", err)
		}

		var rawUnsigned bytes.Buffer
		if err := unsigned.MsgTx.Serialize(&rawUnsigned); err != nil {
			return nil, nil, nil, fmt.Errorf("fail to serialize unsigned DCR checkpoint: %w", err)
		}
		checkpointBytes, err = json.Marshal(dcrSignCheckpoint{
			UnsignedTx:    rawUnsigned.Bytes(),
			SelectedUTXOs: unsigned.SelectedUTXOs,
			FeeAtoms:      unsigned.FeeAtoms,
			PaymentAtoms:  unsigned.PaymentAtoms,
			ChangeAtoms:   unsigned.ChangeAtoms,
			EstimatedSize: unsigned.EstimatedSize,
			VaultScript:   unsigned.VaultScript,
		})
		if err != nil {
			return nil, nil, nil, fmt.Errorf("fail to marshal DCR checkpoint: %w", err)
		}
	}

	if tx.Memo == "consolidate" {
		if c.hasSignedDCRTx(tx, dcrSignerCacheHash(tx, unsigned.MsgTx.TxIn)) {
			return nil, nil, nil, nil
		}
	}

	signer, err := c.ksWrapper.GetSignable(tx.VaultPubKey, tss.NewUTXOSigningIntent(tx, mayachainHeight))
	if err != nil {
		return nil, checkpointBytes, nil, fmt.Errorf("fail to create DCR signable: %w", err)
	}

	signed, err := core.SignAndVerifyTx(unsigned, signer)
	if err != nil {
		if len(tx.Checkpoint) == 0 && utxo.AllNotSelectedForKeysign(err, len(unsigned.SelectedUTXOs)) {
			return nil, nil, nil, nil
		}
		partyNeverFormed := utxo.AllJoinPartyFailures(err, len(unsigned.SelectedUTXOs))
		err = utxo.PostKeysignFailure(c.bridge, tx, c.logger, mayachainHeight, err)
		if len(tx.Checkpoint) == 0 && partyNeverFormed {
			c.logger.Warn().Stringer("in_hash", tx.InHash).Msg("keysign party did not form; discarding unsigned DCR tx checkpoint")
			c.incSignerError(core.MetricKeysignPartyNotFormed)
			return nil, nil, nil, fmt.Errorf("fail to sign DCR tx: %w", err)
		}
		return nil, checkpointBytes, nil, fmt.Errorf("fail to sign DCR tx: %w", err)
	}

	if feeErr := c.store.UpsertTransactionFee(signed.FeeAtoms, int32(signed.SizeBytes)); feeErr != nil {
		c.logger.Err(feeErr).Msg("fail to persist signed DCR tx fee")
	}

	// Build instant outbound observation for Maya signer auto-observe.
	chainHeight, err := c.GetHeight()
	if err != nil {
		chainHeight = c.scanner.CurrentHeight()
	}
	txIn := stypes.NewTxInItem(
		chainHeight+1,
		signed.TxID,
		tx.Memo,
		vaultAddr.String(),
		tx.ToAddress.String(),
		common.NewCoins(common.NewCoin(common.DCRAsset, cosmos.NewUint(signed.PaymentAtoms))),
		common.Gas(common.NewCoins(common.NewCoin(common.DCRAsset, cosmos.NewUint(signed.FeeAtoms)))),
		tx.VaultPubKey,
		"",
		"",
		nil,
	)
	return signed.RawBytes, nil, txIn, nil
}

func (c *Client) inputsStillUnspent(ctx context.Context, utxos []core.UTXO) (bool, error) {
	if len(utxos) == 0 {
		return false, nil
	}
	for _, u := range utxos {
		txout, err := c.rpc.GetTxOut(ctx, u.TxID, u.Vout, wire.TxTreeRegular, false)
		if err != nil {
			return false, fmt.Errorf("gettxout(%s:%d): %w", u.TxID, u.Vout, err)
		}
		if txout == nil {
			return false, nil
		}
		if txout.Confirmations < core.MinSpendableConfirmations {
			return false, fmt.Errorf("checkpoint input %s:%d has %d confirmations (need %d)",
				u.TxID, u.Vout, txout.Confirmations, core.MinSpendableConfirmations)
		}
	}
	return true, nil
}

// BroadcastTx broadcasts a signed Decred transaction via sendrawtransaction(..., allowHighFees=true),
// handling duplicate-tx answers from faster sibling validators idempotently.
// Unmined mempool txids are NOT written into BlockMeta[ApprovedHeight] (the
// scanner records mined outbounds at their true approved height), avoiding empty-
// BlockHash stubs and spurious outbound ErrataTx.
func (c *Client) BroadcastTx(txOut stypes.TxOutItem, payload []byte) (string, error) {
	var msgTx wire.MsgTx
	if err := msgTx.Deserialize(bytes.NewReader(payload)); err != nil {
		return "", fmt.Errorf("fail to deserialize DCR broadcast payload: %w", err)
	}
	txHash := msgTx.TxHash().String()

	ctx, cancel := context.WithTimeout(context.Background(), c.rpcTimeout())
	defer cancel()

	cacheHash := dcrSignerCacheHash(txOut, msgTx.TxIn)

	_, err := c.rpc.SendRawTransaction(ctx, hex.EncodeToString(payload), true)
	if err != nil {
		if rpc.IsDuplicateTxErr(err) {
			c.logger.Info().Str("hash", txHash).Msg("DCR tx already broadcast by another validator")
			if cacheErr := c.signerCacheManager.SetSignedWithTTL(cacheHash, txOut.CacheVault(c.GetChain()), txHash, c.cfg.SignerCacheExpiry); cacheErr != nil {
				c.logger.Err(cacheErr).Msg("fail to mark DCR txout as signed")
			}
			return txHash, nil
		}
		return "", fmt.Errorf("fail to broadcast DCR tx %s: %w", txHash, err)
	}

	c.logger.Info().Str("hash", txHash).Msg("broadcast DCR tx successfully")
	if cacheErr := c.signerCacheManager.SetSignedWithTTL(cacheHash, txOut.CacheVault(c.GetChain()), txHash, c.cfg.SignerCacheExpiry); cacheErr != nil {
		c.logger.Err(cacheErr).Msg("fail to mark DCR txout as signed")
	}
	return txHash, nil
}

// consolidateUTXOs consolidates fragmented PoS-approved vault UTXOs when signing
// is unhalted and DCRChain is activated on MAYAChain.
func (c *Client) consolidateUTXOs() {
	defer func() {
		c.wg.Done()
		c.consolidateInProgress.Store(false)
	}()

	if activated, err := mayaclient.IsChainActivated(c.bridge, c.GetChain()); err != nil || !activated {
		return
	}
	if halted, err := utxo.IsSigningHalted(c.bridge, c.GetChain()); err != nil || halted {
		c.logger.Info().Err(err).Msg("skipping DCR consolidation while signing is halted or unavailable")
		return
	}
	nodeStatus, err := c.bridge.FetchNodeStatus()
	if err != nil {
		c.logger.Err(err).Msg("fail to get node status")
		return
	}
	if nodeStatus != types.NodeStatus_Active {
		return
	}
	vaults, err := c.bridge.GetAsgards()
	if err != nil {
		c.logger.Err(err).Msg("fail to get current asgards")
		return
	}
	utxosToSpend := c.getMaximumUTXOsToSpend()

	for _, vault := range vaults {
		if !vault.Contains(c.nodePubKey) {
			continue
		}
		func() {
			addr, err := vault.PubKey.GetAddress(common.DCRChain)
			if err != nil || addr.IsEmpty() {
				c.logger.Err(err).Str("vault", vault.PubKey.String()).Msg("fail to derive DCR vault address")
				return
			}
			// Fast pre-check before taking vaultLock or issuing gettxout RPCs:
			// VerifyUTXOs can only filter out candidates, so < utxosToSpend indexed
			// records can never trigger consolidation.
			if preIndexed, preErr := c.store.ListIndexedUnspent(addr.String()); preErr == nil && len(preIndexed) < utxosToSpend {
				return
			}

			vaultLock := c.GetVaultLock(vault.PubKey.String())
			if vaultLock == nil {
				c.logger.Error().Str("vault", vault.PubKey.String()).Msg("fail to get DCR vault lock")
				return
			}
			vaultLock.Lock()
			defer vaultLock.Unlock()

			indexed, err := c.store.ListIndexedUnspent(addr.String())
			if err != nil {
				c.logger.Err(err).Msg("fail to list indexed DCR UTXOs for consolidation")
				return
			}
			if len(indexed) < utxosToSpend {
				return
			}

			ctx, cancel := context.WithTimeout(context.Background(), c.rpcTimeout())
			defer cancel()

			candidates, err := c.store.VerifyUTXOs(ctx, c.rpc, indexed, core.MinSpendableConfirmations)
			if err != nil {
				c.logger.Err(err).Msg("fail to get verified DCR UTXOs for consolidation")
				return
			}
			selected := core.SelectUTXOs(candidates, 0, utxosToSpend, utxosToSpend, core.DustThresholdAtoms)
			if len(selected) < utxosToSpend {
				return
			}

			var total uint64
			for _, u := range selected {
				total += uint64(u.Value)
			}
			minRate, maxRate := c.feeRateBounds()
			feeRate := math.Ceil(float64(c.lastFeeRate.Load()) * 3 / 2)
			if feeRate < float64(minRate) {
				feeRate = float64(minRate)
			}
			if feeRate > float64(maxRate) {
				feeRate = float64(maxRate)
			}

			txOutItem := stypes.TxOutItem{
				Chain:       common.DCRChain,
				ToAddress:   addr,
				VaultPubKey: vault.PubKey,
				Coins:       common.Coins{common.NewCoin(common.DCRAsset, cosmos.NewUint(total))},
				Memo:        mem.NewConsolidateMemo().String(),
				MaxGas:      nil,
				GasRate:     int64(feeRate),
			}
			height, err := c.bridge.GetBlockHeight()
			if err != nil {
				c.logger.Err(err).Msg("fail to get MAYAChain height for consolidation")
				return
			}
			rawTx, _, _, err := c.SignTx(txOutItem, height)
			if err != nil {
				c.logger.Err(err).Msg("fail to sign DCR consolidate tx")
				return
			}
			if len(rawTx) == 0 {
				return
			}
			txID, err := c.BroadcastTx(txOutItem, rawTx)
			if err != nil {
				c.logger.Err(err).Msg("fail to broadcast DCR consolidate tx")
				return
			}
			c.logger.Info().Str("hash", txID).Msg("broadcast DCR consolidate tx successfully")
		}()
	}
}
