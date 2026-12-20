package mayachain

import (
	"fmt"

	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
)

// unrescheduledOutboundTxOut returns the TxOut at a record's height, reading it
// once per height: later calls for the same height are served from txOuts.
func unrescheduledOutboundTxOut(ctx cosmos.Context, k keeper.Keeper, height int64, txOuts map[int64]*TxOut) (*TxOut, error) {
	if txOut, ok := txOuts[height]; ok {
		return txOut, nil
	}
	txOut, err := k.GetTxOut(ctx, height)
	if err != nil {
		return nil, fmt.Errorf("fail to get txout for height %d: %w", height, err)
	}
	txOuts[height] = txOut
	return txOut, nil
}

// unrescheduledOutboundItem returns the TxOut item an unrescheduled-outbound record
// points to and whether it is still owed (see liveUnrescheduledOutbound). TxOut
// reads are cached per height in txOuts.
func unrescheduledOutboundItem(ctx cosmos.Context, k keeper.Keeper, rec keeper.UnrescheduledOutbound, txOuts map[int64]*TxOut) (TxOutItem, bool, error) {
	txOut, err := unrescheduledOutboundTxOut(ctx, k, rec.Height, txOuts)
	if err != nil {
		return TxOutItem{}, false, err
	}
	item, live := liveUnrescheduledOutbound(rec, txOut)
	return item, live, nil
}

// liveUnrescheduledOutbound returns the item a record points to in txOut (the
// TxOut at the record's height) and whether it is still owed: present at its
// index, unsigned (no OutHash, so neither done nor BlankTxID-replaced) and still
// the recorded item. It is the single definition of a still-owed record.
func liveUnrescheduledOutbound(rec keeper.UnrescheduledOutbound, txOut *TxOut) (TxOutItem, bool) {
	if txOut == nil || rec.Index < 0 || rec.Index >= len(txOut.TxArray) {
		return TxOutItem{}, false
	}
	item := txOut.TxArray[rec.Index]
	if !item.OutHash.IsEmpty() || !item.InHash.Equals(rec.Item.InHash) || !item.Coin.Equals(rec.Item.Coin) {
		return TxOutItem{}, false
	}
	return item, true
}

// isRecordableUnrescheduledOutbound reports whether an unsigned outbound left at
// its height belongs in the unrescheduled-outbound index: not an internal
// (migrate, consolidate) outbound, and owed from an existing, non-Inactive
// Asgard vault, i.e. a vault whose coins solvency accounting counts. memo is
// the item's parsed memo, or nil to parse it here.
func isRecordableUnrescheduledOutbound(ctx cosmos.Context, k keeper.Keeper, toi TxOutItem, memo mem.Memo) bool {
	if memo == nil {
		memo, _ = ParseMemoWithMAYANames(ctx, k, toi.Memo)
	}
	if memo != nil && memo.IsInternal() {
		return false
	}
	vault, err := k.GetVault(ctx, toi.VaultPubKey)
	return err == nil && vault.IsAsgard() && vault.Status != InactiveVault
}

// backfillUnrescheduledOutboundsV135 records, once at the 1.135.0 upgrade, every
// unsigned outbound that LackSigning left at its height before the index
// existed, so solvency accounting keeps counting it. It applies the same filter
// LackSigning uses (isRecordableUnrescheduledOutbound) to items older than the
// signing window that are still unsigned.
//
// The walk is bounded below by the creation height of the oldest Asgard vault
// that is not Inactive: an item can only be owed from a vault that existed when
// it was scheduled, so older heights cannot hold a recordable item. Returns the
// number of records written.
func backfillUnrescheduledOutboundsV135(ctx cosmos.Context, k keeper.Keeper) (int, error) {
	signingPeriod := k.GetConfigInt64(ctx, constants.SigningTransactionPeriod)
	cutoff := ctx.BlockHeight() - signingPeriod
	if cutoff <= 1 {
		return 0, nil
	}

	start := int64(-1)
	iter := k.GetVaultIterator(ctx)
	for ; iter.Valid(); iter.Next() {
		var vault Vault
		if err := k.Cdc().Unmarshal(iter.Value(), &vault); err != nil {
			iter.Close()
			return 0, fmt.Errorf("fail to unmarshal vault: %w", err)
		}
		if !vault.IsAsgard() || vault.Status == InactiveVault {
			continue
		}
		if start < 0 || vault.BlockHeight < start {
			start = vault.BlockHeight
		}
	}
	iter.Close()
	if start < 0 {
		return 0, nil
	}
	if start < 1 {
		start = 1
	}

	recorded := 0
	for height := start; height < cutoff; height++ {
		txOut, err := k.GetTxOut(ctx, height)
		if err != nil {
			return recorded, fmt.Errorf("fail to get txout for height %d: %w", height, err)
		}
		for i, item := range txOut.TxArray {
			if !item.OutHash.IsEmpty() {
				continue // signed, or rescheduled under a BlankTxID
			}
			if !isRecordableUnrescheduledOutbound(ctx, k, item, nil) {
				continue
			}
			k.SetUnrescheduledOutbound(ctx, height, i, item)
			recorded++
		}
	}
	return recorded, nil
}
