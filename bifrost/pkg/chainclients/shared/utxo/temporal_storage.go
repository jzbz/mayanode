package utxo

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	lru "github.com/hashicorp/golang-lru"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/opt"
	"github.com/syndtr/goleveldb/leveldb/util"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
)

// -------------------------------------------------------------------------------------
// Config
// -------------------------------------------------------------------------------------

const (
	// TransactionFeeKey is the LevelDB key used to store the transaction fee of the most
	// recent signed transaction.
	// TODO: trailing "-" should be removed, will this cause issues with active bifrosts?
	TransactionFeeKey = "transactionfee-"

	// PrefixBlockMeta is the LevelDB key prefix used for storing BlockMeta. The height of
	// the block is appended for the final key.
	PrefixBlockMeta = "blockmeta-"

	// PrefixMempool is the LevelDB key prefix used for storing transactions in the
	// mempool. The hash of the transaction is appended for the final key.
	PrefixMempool = "mempool-"

	// PrefixObservedTx is the LevelDB key prefix used for storing observed transactions.
	// The hash of the transaction is appended for the final key.
	PrefixObservedTx = "observed-"

	// PrefixTxBlock is the LevelDB key prefix used for storing the block the block scan
	// last found an observed transaction in. The hash of the transaction is appended
	// for the final key.
	PrefixTxBlock = "txblock-"

	// PrefixPendingTx is the LevelDB key prefix for reservation entries keyed by reservation id.
	PrefixPendingTx = "pendingtx-"

	// PrefixPendingUtxo is the LevelDB key prefix for reverse lookup of utxo -> reservation id.
	PrefixPendingUtxo = "pendingutxo-"

	// PrefixSpentUtxo is the LevelDB key prefix for tracking spent utxos.
	PrefixSpentUtxo = "spentutxo-"

	// PrefixSelfUtxo is the LevelDB key prefix for tracking self-change utxos that
	// only exist in the mempool.
	PrefixSelfUtxo = "selfutxo-"

	// PrefixPendingSelfUtxo is the LevelDB key prefix for pending self-change metadata
	// captured during buildPtx before a transaction is broadcast.
	PrefixPendingSelfUtxo = "pendingselfutxo-"
)

// -------------------------------------------------------------------------------------
// Types
// -------------------------------------------------------------------------------------

// PruneBlockMetaFunc defines a function type that is used to prune blocks from temporal
// storage. The function should return true if the block is eligible for pruning.
type PruneBlockMetaFunc func(meta *BlockMeta) bool

// TransactionFee represents the transaction fee on a UTXO chain.
type TransactionFee struct {
	// Fee is the transaction fee in the chain asset.
	Fee float64 `json:"fee"`

	// VSize is the estimated vbytes of the transaction. On chains with no concept of
	// transaction weight, this is simply the estimated byte size of the transaction.
	VSize int32 `json:"v_size"`
}

// PendingTxInfo identifies the immutable ZEC payload even after its signer
// queue item is removed. The reservation key itself is not an on-chain txid.
type PendingTxInfo struct {
	TransactionID string `json:"transaction_id,omitempty"`
	VaultKey      string `json:"vault_key,omitempty"`
}

type pendingTxRecord struct {
	PendingTxInfo
	// Nil predates explicit expiry tracking; zero is a known non-expiring tx.
	// Neither can be released safely by the ZEC expiry-based pruner.
	ExpiryHeight *uint32  `json:"expiry_height,omitempty"`
	Height       int64    `json:"height"`
	UtxoKeys     []string `json:"utxo_keys"`
}

type spentUtxoRecord struct {
	PendingTxInfo
	ExpiryHeight *uint32 `json:"expiry_height,omitempty"`
	TxID         string  `json:"tx_id,omitempty"`
	Height       int64   `json:"height"`
}

// SelfTransactionOutput captures metadata for a self-change UTXO that has not yet
// confirmed on-chain.
type SelfTransactionOutput struct {
	UtxoKey string `json:"utxo_key"`
	TxID    string `json:"tx_id"`
	Vout    uint32 `json:"vout"`
	Address string `json:"address"`
	Value   int64  `json:"value"`
	Script  string `json:"script"`
	Height  int64  `json:"height"`
}

// -------------------------------------------------------------------------------------
// TemporalStorage
// -------------------------------------------------------------------------------------

// TemporalStorage provides persistent storage of block and transaction data over a
// window of recent time. This is used to track transactions we have sent, during re-org
// processing, and to ensure duplicate observations are not posted to Thorchain
// which could result in bond slash.
type TemporalStorage struct {
	// Serialize reservation ownership checks with their batch writes and pruning.
	pendingMu        sync.Mutex
	db               *leveldb.DB
	mempoolTxIDCache *lru.Cache
}

func NewTemporalStorage(db *leveldb.DB, txidCacheSize int) (*TemporalStorage, error) {
	t := &TemporalStorage{db: db}

	if txidCacheSize > 0 {
		var err error
		t.mempoolTxIDCache, err = lru.New(txidCacheSize)
		if err != nil {
			log.Error().Err(err).Msg("failed to create mempool txid cache")
		}
	}

	return t, nil
}

// GetBlockMeta returns the BlockMeta at the provided height. Note that if the BlockMeta
// for the requested height is not found, we will return nil with nil error.
func (t *TemporalStorage) GetBlockMeta(height int64) (*BlockMeta, error) {
	key := t.getBlockMetaKey(height)
	exist, err := t.db.Has([]byte(key), nil)
	if err != nil {
		return nil, fmt.Errorf("fail to check whether block meta(%s) exist: %w", key, err)
	}
	if !exist {
		return nil, nil
	}
	v, err := t.db.Get([]byte(key), nil)
	if err != nil {
		return nil, fmt.Errorf("fail to get block meta(%s) from storage: %w", key, err)
	}
	var blockMeta BlockMeta
	if err := json.Unmarshal(v, &blockMeta); err != nil {
		return nil, fmt.Errorf("fail to unmarshal block meta from json: %w", err)
	}
	return &blockMeta, nil
}

// SaveBlockMeta will store the provided BlockMeta at the provided height.
func (t *TemporalStorage) SaveBlockMeta(height int64, blockMeta *BlockMeta) error {
	key := t.getBlockMetaKey(height)
	buf, err := json.Marshal(blockMeta)
	if err != nil {
		return fmt.Errorf("fail to marshal block meta to json: %w", err)
	}
	return t.db.Put([]byte(key), buf, nil)
}

// GetBlockMetas returns all the block metas in storage.
func (t *TemporalStorage) GetBlockMetas() ([]*BlockMeta, error) {
	blockMetas := make([]*BlockMeta, 0)
	iterator := t.db.NewIterator(util.BytesPrefix([]byte(PrefixBlockMeta)), nil)
	defer iterator.Release()
	for ; iterator.Next(); iterator.Valid() {
		buf := iterator.Value()
		if len(buf) == 0 {
			continue
		}
		var blockMeta BlockMeta
		if err := json.Unmarshal(buf, &blockMeta); err != nil {
			return nil, fmt.Errorf("fail to unmarshal block meta: %w", err)
		}
		blockMetas = append(blockMetas, &blockMeta)
	}
	return blockMetas, nil
}

// PruneBlockMeta removes all BlockMetas that are older than the provided block height
// and pass the provided filter function. Consumers should provide a function for the
// filter to ensure there are no transactions in the mempool corresponding to the block.
func (t *TemporalStorage) PruneBlockMeta(height int64, filter PruneBlockMetaFunc) error {
	iterator := t.db.NewIterator(util.BytesPrefix([]byte(PrefixBlockMeta)), nil)
	defer iterator.Release()
	targetToDelete := make([]string, 0)
	for ; iterator.Next(); iterator.Valid() {
		buf := iterator.Value()
		if len(buf) == 0 {
			continue
		}
		var blockMeta BlockMeta
		if err := json.Unmarshal(buf, &blockMeta); err != nil {
			return fmt.Errorf("fail to unmarshal block meta: %w", err)
		}

		if blockMeta.Height < height {
			if filter != nil && !filter(&blockMeta) {
				continue
			}
			targetToDelete = append(targetToDelete, t.getBlockMetaKey(blockMeta.Height))
		}
	}

	for _, key := range targetToDelete {
		if err := t.db.Delete([]byte(key), nil); err != nil {
			return fmt.Errorf("fail to delete block meta with key(%s) from storage: %w", key, err)
		}
	}
	return nil
}

// UpsertTransactionFee sets the latest transaction fee, overwriting any existing value.
func (t *TemporalStorage) UpsertTransactionFee(fee float64, vSize int32) error {
	transactionFee := TransactionFee{
		Fee:   fee,
		VSize: vSize,
	}
	buf, err := json.Marshal(transactionFee)
	if err != nil {
		return fmt.Errorf("fail to marshal transaction fee struct to json: %w", err)
	}
	return t.db.Put([]byte(TransactionFeeKey), buf, nil)
}

// GetTransactionFee returns the last transaction fee written to storage.
func (t *TemporalStorage) GetTransactionFee() (float64, int32, error) {
	buf, err := t.db.Get([]byte(TransactionFeeKey), nil)
	if err != nil {
		return 0.0, 0, fmt.Errorf("fail to get transaction fee from storage: %w", err)
	}
	var transactionFee TransactionFee
	if err := json.Unmarshal(buf, &transactionFee); err != nil {
		return 0.0, 0, fmt.Errorf("fail to unmarshal transaction fee: %w", err)
	}
	return transactionFee.Fee, transactionFee.VSize, nil
}

// TrackMempoolTx attempts to track the provided mempool txid. Returns true if the txid
// was successfully added, and false if the txid was already tracked or an error
// occurred during write.
func (t *TemporalStorage) TrackMempoolTx(txid string) (bool, error) {
	key := t.getMemPoolKey(txid)

	// first check the in memory id cache
	if t.mempoolTxIDCache != nil && t.mempoolTxIDCache.Contains(key) {
		return false, nil
	}

	exist, err := t.db.Has([]byte(key), nil)
	if err != nil {
		return exist, err
	}
	if exist {
		// update cache with existence
		if t.mempoolTxIDCache != nil {
			t.mempoolTxIDCache.Add(key, nil)
		}

		return false, nil
	}
	err = t.db.Put([]byte(key), []byte(txid), nil)

	// if successful, add to cache
	if err == nil && t.mempoolTxIDCache != nil {
		t.mempoolTxIDCache.Add(key, nil)
	}

	return true, err
}

// PruneMempoolTx removes tracked mempool txids that match the provided filter.
// The filter should return true when the txid should be deleted.
func (t *TemporalStorage) PruneMempoolTx(filter func(txid string) bool) error {
	if filter == nil {
		return nil
	}

	iter := t.db.NewIterator(util.BytesPrefix([]byte(PrefixMempool)), nil)
	defer iter.Release()

	for iter.Next() {
		key := string(iter.Key()) // format: mempool-<txid>
		txid := strings.TrimPrefix(key, PrefixMempool)
		if txid == "" {
			continue
		}
		if !filter(txid) {
			continue
		}
		if err := t.db.Delete([]byte(key), nil); err != nil {
			return fmt.Errorf("fail to delete mempool tx %s: %w", txid, err)
		}
		if t.mempoolTxIDCache != nil {
			t.mempoolTxIDCache.Remove(key)
		}
	}
	return iter.Error()
}

// SavePendingTxUtxos records the immutable payload's expiry alongside
// its inputs. Existing reservations owned by another transaction are never
// replaced, including when an old checkpoint is restored after expiry pruning.
// An expiry of zero marks a non-expiring transaction.
func (t *TemporalStorage) SavePendingTxUtxos(txID string, utxoKeys []string, height int64, expiry uint32, info ...PendingTxInfo) error {
	if len(utxoKeys) == 0 {
		return t.DeletePendingTxUtxos(txID)
	}
	t.pendingMu.Lock()
	defer t.pendingMu.Unlock()
	if txID == "" {
		return fmt.Errorf("reservation key cannot be empty")
	}
	lowerTxID := strings.ToLower(txID)
	keys, err := normalizeUtxoKeys(utxoKeys)
	if err != nil {
		return err
	}

	record := pendingTxRecord{
		ExpiryHeight: &expiry,
		Height:       height,
		UtxoKeys:     keys,
	}
	existing, err := t.loadPendingTx(lowerTxID)
	if err != nil {
		return err
	}
	if existing != nil {
		record.PendingTxInfo = existing.PendingTxInfo
	}
	if len(info) > 0 {
		if existing != nil && existing.TransactionID != "" && existing.TransactionID != info[0].TransactionID {
			return errors.New("cannot replace an unresolved transaction reservation")
		}
		record.PendingTxInfo = info[0]
	}
	buf, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("fail to marshal pending reservation: %w", err)
	}
	// Check old entries as well: refreshing a stale forward record must
	// not delete reverse mappings since acquired by another reservation.
	checkKeys := append([]string(nil), keys...)
	if existing != nil {
		checkKeys = append(checkKeys, existing.UtxoKeys...)
	}
	for _, key := range checkKeys {
		owner, err := t.db.Get([]byte(t.getPendingUtxoKey(key)), nil)
		if errors.Is(err, leveldb.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("fail to check reservation owner for %s: %w", key, err)
		}
		if string(owner) != lowerTxID {
			return fmt.Errorf("utxo %s is reserved by another transaction", key)
		}
	}

	batch := new(leveldb.Batch)
	t.enqueuePendingDeletion(batch, lowerTxID, existing)
	batch.Put([]byte(t.getPendingTxKey(lowerTxID)), buf)
	for _, key := range keys {
		batch.Put([]byte(t.getPendingUtxoKey(key)), []byte(lowerTxID))
	}
	if err := t.db.Write(batch, &opt.WriteOptions{Sync: true}); err != nil {
		return fmt.Errorf("fail to persist pending utxos: %w", err)
	}

	log.Debug().
		Str("module", "temporal_storage").
		Str("reservation_key", lowerTxID).
		Int("utxo_count", len(keys)).
		Int64("height", height).
		Msg("saved pending utxos")
	t.logPendingState("after_save")
	return nil
}

// CommitPendingTxSpends moves any pending utxos for the tx into the spent set.
func (t *TemporalStorage) CommitPendingTxSpends(txID string, expectedID ...string) ([]string, int64, error) {
	t.pendingMu.Lock()
	defer t.pendingMu.Unlock()
	if txID == "" {
		return nil, 0, nil
	}
	lowerTxID := strings.ToLower(txID)
	record, err := t.loadPendingTx(lowerTxID)
	if err != nil {
		return nil, 0, err
	}
	if record == nil {
		return nil, 0, nil
	}
	if len(expectedID) > 0 && record.TransactionID != "" && record.TransactionID != expectedID[0] {
		return nil, 0, errors.New("reservation belongs to a different transaction")
	}
	spendHeight := record.Height

	batch := new(leveldb.Batch)
	t.enqueuePendingDeletion(batch, lowerTxID, record)
	for _, key := range record.UtxoKeys {
		spent := spentUtxoRecord{
			PendingTxInfo: record.PendingTxInfo,
			ExpiryHeight:  record.ExpiryHeight,
			TxID:          lowerTxID,
			Height:        spendHeight,
		}
		buf, marshalErr := json.Marshal(spent)
		if marshalErr != nil {
			return nil, 0, fmt.Errorf("fail to marshal spent utxo record: %w", marshalErr)
		}
		batch.Put([]byte(t.getSpentUtxoKey(key)), buf)
	}
	if err := t.db.Write(batch, nil); err != nil {
		return nil, 0, fmt.Errorf("fail to commit pending utxos: %w", err)
	}

	log.Debug().
		Str("module", "temporal_storage").
		Str("reservation_key", lowerTxID).
		Int("utxo_count", len(record.UtxoKeys)).
		Int64("height", spendHeight).
		Msg("committed pending utxos")
	t.logPendingState("after_commit")
	return record.UtxoKeys, spendHeight, nil
}

// DeletePendingTxUtxos removes the cached pending utxos for the provided txid.
func (t *TemporalStorage) DeletePendingTxUtxos(txID string, expectedID ...string) error {
	t.pendingMu.Lock()
	defer t.pendingMu.Unlock()
	if txID == "" {
		return nil
	}
	lowerTxID := strings.ToLower(txID)
	record, err := t.loadPendingTx(lowerTxID)
	if err != nil || record == nil {
		if err != nil {
			return err
		}
		log.Debug().
			Str("module", "temporal_storage").
			Str("reservation_key", lowerTxID).
			Msg("no pending utxos matched for deletion")
		return nil
	}

	if len(expectedID) > 0 && record.TransactionID != "" && record.TransactionID != expectedID[0] {
		return nil // an older attempt must not delete its replacement
	}

	batch := new(leveldb.Batch)
	t.enqueuePendingDeletion(batch, lowerTxID, record)
	if err := t.db.Write(batch, nil); err != nil {
		return fmt.Errorf("fail to delete pending utxos for tx %s: %w", txID, err)
	}
	log.Debug().
		Str("module", "temporal_storage").
		Str("reservation_key", lowerTxID).
		Int("utxo_count", len(record.UtxoKeys)).
		Msg("deleted pending utxos")
	t.logPendingState("after_delete")
	return nil
}

// FindPendingTxHeight returns the block height and utxo keys tracked for the tx.
func (t *TemporalStorage) FindPendingTxHeight(txID string) (int64, []string, error) {
	if txID == "" {
		return 0, nil, nil
	}
	record, err := t.loadPendingTx(strings.ToLower(txID))
	if err != nil || record == nil {
		return 0, nil, err
	}
	return record.Height, cloneUtxoKeys(record.UtxoKeys), nil
}

func (t *TemporalStorage) logPendingState(context string) {
	// Avoid a full LevelDB scan after each mutation when these diagnostics
	// cannot be emitted, especially while reservation ownership is locked.
	if zerolog.GlobalLevel() > zerolog.DebugLevel || log.Logger.GetLevel() > zerolog.DebugLevel {
		return
	}
	_ = t.ForEachPendingTx(func(txID string, height int64, keys []string) error {
		log.Debug().
			Str("module", "temporal_storage").
			Str("context", context).
			Str("reservation_key", txID).
			Int64("height", height).
			Int("pending_count", len(keys)).
			Str("pending_keys", strings.Join(keys, ",")).
			Msg("pending utxo state")
		return nil
	})
}

// IsUtxoPending returns true if the provided utxo key is currently reserved by an in-flight tx.
func (t *TemporalStorage) IsUtxoPending(utxoKey string) (bool, error) {
	if utxoKey == "" {
		return false, nil
	}
	normalized, err := normalizeSingleUtxoKey(utxoKey)
	if err != nil {
		return false, err
	}
	exist, err := t.db.Has([]byte(t.getPendingUtxoKey(normalized)), nil)
	if err != nil {
		return false, fmt.Errorf("fail to check pending utxo state: %w", err)
	}
	return exist, nil
}

// IsUtxoSpent returns true if the provided utxo key has been marked spent.
func (t *TemporalStorage) IsUtxoSpent(utxoKey string) (bool, error) {
	if utxoKey == "" {
		return false, nil
	}
	normalized, err := normalizeSingleUtxoKey(utxoKey)
	if err != nil {
		return false, err
	}
	exist, err := t.db.Has([]byte(t.getSpentUtxoKey(normalized)), nil)
	if err != nil {
		return false, fmt.Errorf("fail to check spent utxo state: %w", err)
	}
	return exist, nil
}

// SaveSelfUtxos persists the provided self-change utxos for zero-conf reuse.
func (t *TemporalStorage) SaveSelfUtxos(outputs []SelfTransactionOutput) error {
	if len(outputs) == 0 {
		return nil
	}
	batch := new(leveldb.Batch)
	for _, out := range outputs {
		if out.UtxoKey == "" || out.TxID == "" {
			continue
		}
		normalized, err := normalizeSingleUtxoKey(out.UtxoKey)
		if err != nil {
			return err
		}
		out.UtxoKey = normalized
		buf, err := json.Marshal(out)
		if err != nil {
			return fmt.Errorf("fail to marshal self utxo: %w", err)
		}
		batch.Put([]byte(t.getSelfUtxoKey(normalized)), buf)
	}
	return t.db.Write(batch, nil)
}

// DeleteSelfUtxo removes the cached self-change utxo.
func (t *TemporalStorage) DeleteSelfUtxo(utxoKey string) error {
	if utxoKey == "" {
		return nil
	}
	normalized, err := normalizeSingleUtxoKey(utxoKey)
	if err != nil {
		return err
	}
	return t.db.Delete([]byte(t.getSelfUtxoKey(normalized)), nil)
}

// GetSelfUtxos returns all tracked self-change utxos.
func (t *TemporalStorage) GetSelfUtxos() ([]SelfTransactionOutput, error) {
	results := make([]SelfTransactionOutput, 0)
	err := t.ForEachSelfUtxo(func(out SelfTransactionOutput) error {
		results = append(results, out)
		return nil
	})
	return results, err
}

// ForEachSelfUtxo calls fn for every tracked self-change utxo.
func (t *TemporalStorage) ForEachSelfUtxo(fn func(out SelfTransactionOutput) error) error {
	iterator := t.db.NewIterator(util.BytesPrefix([]byte(PrefixSelfUtxo)), nil)
	defer iterator.Release()
	for ; iterator.Next(); iterator.Valid() {
		buf := iterator.Value()
		if len(buf) == 0 {
			continue
		}
		var record SelfTransactionOutput
		if err := json.Unmarshal(buf, &record); err != nil {
			return fmt.Errorf("fail to unmarshal self utxo: %w", err)
		}
		if err := fn(record); err != nil {
			return err
		}
	}
	return iterator.Error()
}

// PruneSelfUtxos removes zero-conf records that are older than the cutoff height.
func (t *TemporalStorage) PruneSelfUtxos(cutoffHeight int64) error {
	if cutoffHeight <= 0 {
		return nil
	}
	iterator := t.db.NewIterator(util.BytesPrefix([]byte(PrefixSelfUtxo)), nil)
	defer iterator.Release()
	batch := new(leveldb.Batch)
	for ; iterator.Next(); iterator.Valid() {
		buf := iterator.Value()
		if len(buf) == 0 {
			continue
		}
		var record SelfTransactionOutput
		if err := json.Unmarshal(buf, &record); err != nil {
			return fmt.Errorf("fail to unmarshal self utxo: %w", err)
		}
		if record.Height > 0 && record.Height < cutoffHeight {
			batch.Delete(iterator.Key())
		}
	}
	if batch.Len() == 0 {
		return nil
	}
	return t.db.Write(batch, nil)
}

// SavePendingSelfChange records change outputs keyed by txid before the tx is broadcast.
func (t *TemporalStorage) SavePendingSelfChange(txID string, outputs []SelfTransactionOutput) error {
	if txID == "" {
		return nil
	}
	lowerTxID := strings.ToLower(txID)
	if len(outputs) == 0 {
		return t.DeletePendingSelfChange(lowerTxID)
	}
	normalized := make([]SelfTransactionOutput, 0, len(outputs))
	for _, out := range outputs {
		copied := out
		if copied.UtxoKey != "" {
			key, err := normalizeSingleUtxoKey(copied.UtxoKey)
			if err != nil {
				return err
			}
			copied.UtxoKey = key
		}
		normalized = append(normalized, copied)
	}

	buf, err := json.Marshal(normalized)
	if err != nil {
		return fmt.Errorf("fail to marshal pending self change: %w", err)
	}
	return t.db.Put([]byte(t.getPendingSelfChangeKey(lowerTxID)), buf, nil)
}

// GetPendingSelfChange returns any cached change metadata for the txid.
func (t *TemporalStorage) GetPendingSelfChange(txID string) ([]SelfTransactionOutput, error) {
	if txID == "" {
		return nil, nil
	}
	lowerTxID := strings.ToLower(txID)
	exist, err := t.db.Has([]byte(t.getPendingSelfChangeKey(lowerTxID)), nil)
	if err != nil {
		return nil, fmt.Errorf("fail to check pending self change: %w", err)
	}
	if !exist {
		return nil, nil
	}
	buf, err := t.db.Get([]byte(t.getPendingSelfChangeKey(lowerTxID)), nil)
	if err != nil {
		return nil, fmt.Errorf("fail to load pending self change: %w", err)
	}
	var outputs []SelfTransactionOutput
	if err := json.Unmarshal(buf, &outputs); err != nil {
		return nil, fmt.Errorf("fail to unmarshal pending self change: %w", err)
	}
	return outputs, nil
}

// DeletePendingSelfChange removes cached change metadata for the txid.
func (t *TemporalStorage) DeletePendingSelfChange(txID string) error {
	if txID == "" {
		return nil
	}
	return t.db.Delete([]byte(t.getPendingSelfChangeKey(strings.ToLower(txID))), nil)
}

// UntrackMempoolTx untracks the provided mempool txid.
func (t *TemporalStorage) UntrackMempoolTx(txid string) error {
	key := t.getMemPoolKey(txid)
	err := t.db.Delete([]byte(key), nil)

	// if successful, remove from cache
	if err == nil && t.mempoolTxIDCache != nil {
		t.mempoolTxIDCache.Remove(key)
	}

	return err
}

// TrackObservedTx stores an observed txid along with the block height at which it was
// seen. Returns true if the txid was newly added.
func (t *TemporalStorage) TrackObservedTx(txid string, height int64) (bool, error) {
	key := t.getObservedTxKey(txid)
	exist, err := t.db.Has([]byte(key), nil)
	if err != nil {
		return exist, err
	}
	if exist {
		return false, nil
	}
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, uint64(height))
	return true, t.db.Put([]byte(key), buf, nil)
}

// UntrackObservedTx untracks the provided observed txid.
func (t *TemporalStorage) UntrackObservedTx(txid string) error {
	key := t.getObservedTxKey(txid)
	return t.db.Delete([]byte(key), nil)
}

// IsObservedTx reports whether txid is tracked as observed.
func (t *TemporalStorage) IsObservedTx(txid string) (bool, error) {
	return t.db.Has([]byte(t.getObservedTxKey(txid)), nil)
}

// ObservedTx is a tx a block scan observed: its id, the height it is tracked
// at and, when set, the block it was found in (SaveTxBlock).
type ObservedTx struct {
	TxID   string
	Height int64
	Block  *TxBlock
}

// TrackObservedTxs tracks the txs not tracked yet as observed, and saves the
// block of each one that has one, in one write: on an error nothing is
// written. It returns the txs that were not tracked before, each once.
//
// A block scan tracks its txs with it once the block was read, so a scan that
// fails leaves nothing to undo and its retry reports every tx.
func (t *TemporalStorage) TrackObservedTxs(txs ...ObservedTx) ([]ObservedTx, error) {
	batch := new(leveldb.Batch)
	var added []ObservedTx
	seen := make(map[string]bool, len(txs))
	for _, tx := range txs {
		key := t.getObservedTxKey(tx.TxID)
		if tx.Block != nil {
			data, err := json.Marshal(tx.Block)
			if err != nil {
				return nil, err
			}
			batch.Put([]byte(t.getTxBlockKey(tx.TxID)), data)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		exist, err := t.db.Has([]byte(key), nil)
		if err != nil {
			return nil, err
		}
		if exist {
			continue
		}
		buf := make([]byte, 8)
		binary.BigEndian.PutUint64(buf, uint64(tx.Height))
		batch.Put([]byte(key), buf)
		added = append(added, tx)
	}
	if batch.Len() == 0 {
		return nil, nil
	}
	if err := t.db.Write(batch, nil); err != nil {
		return nil, err
	}
	return added, nil
}

// TrackObservedTxIns tracks the txs of items as observed at their block
// heights (TrackObservedTxs) and returns the items not tracked before: a tx
// found twice in one scan, or tracked by another path since the scan checked
// it, is reported once.
func (t *TemporalStorage) TrackObservedTxIns(items []*types.TxInItem) ([]*types.TxInItem, error) {
	txs := make([]ObservedTx, 0, len(items))
	for _, item := range items {
		txs = append(txs, ObservedTx{TxID: item.Tx, Height: item.BlockHeight})
	}
	added, err := t.TrackObservedTxs(txs...)
	if err != nil {
		return nil, err
	}
	keep := make(map[string]bool, len(added))
	for _, tx := range added {
		keep[tx.TxID] = true
	}
	var tracked []*types.TxInItem
	for _, item := range items {
		if keep[item.Tx] {
			tracked = append(tracked, item)
			delete(keep, item.Tx)
		}
	}
	return tracked, nil
}

// PruneObservedTxBeforeHeight removes observed tx records that were stored at or before
// the provided height.
func (t *TemporalStorage) PruneObservedTxBeforeHeight(height int64) error {
	iter := t.db.NewIterator(util.BytesPrefix([]byte(PrefixObservedTx)), nil)
	defer iter.Release()

	for iter.Next() {
		val := iter.Value()
		if len(val) != 8 {
			continue
		}
		h := int64(binary.BigEndian.Uint64(val))
		if h <= height {
			if err := t.db.Delete(iter.Key(), nil); err != nil {
				return err
			}
		}
	}
	return iter.Error()
}

// TxBlock is a block a transaction was found in, by its height and hash.
// RecordedAt, when set, is the scanner height the record was written at for
// a block found below it (not by the block scan): the record is then kept
// as long as one written at that height.
type TxBlock struct {
	Height     int64  `json:"height"`
	BlockHash  string `json:"block_hash"`
	RecordedAt int64  `json:"recorded_at,omitempty"`
}

// pruneHeight is the height the record is pruned by.
func (b TxBlock) pruneHeight() int64 {
	if b.RecordedAt > b.Height {
		return b.RecordedAt
	}
	return b.Height
}

// SaveTxBlock records block as the block txid was last found in.
func (t *TemporalStorage) SaveTxBlock(txid string, block TxBlock) error {
	data, err := json.Marshal(block)
	if err != nil {
		return err
	}
	return t.db.Put([]byte(t.getTxBlockKey(txid)), data, nil)
}

// GetTxBlock returns the block recorded for txid, or nil when there is none.
func (t *TemporalStorage) GetTxBlock(txid string) (*TxBlock, error) {
	data, err := t.db.Get([]byte(t.getTxBlockKey(txid)), nil)
	if errors.Is(err, leveldb.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var block TxBlock
	if err = json.Unmarshal(data, &block); err != nil || block.Height <= 0 || block.BlockHash == "" {
		log.Warn().Str("txid", txid).Msg("discarding corrupt tx block entry")
		return nil, nil
	}
	return &block, nil
}

// DeleteTxBlock removes the block recorded for txid.
func (t *TemporalStorage) DeleteTxBlock(txid string) error {
	return t.db.Delete([]byte(t.getTxBlockKey(txid)), nil)
}

// PruneTxBlocksBeforeHeight removes the tx blocks at or before the provided height, as
// PruneObservedTxBeforeHeight does for the observed txs (by RecordedAt when it is
// higher).
func (t *TemporalStorage) PruneTxBlocksBeforeHeight(height int64) error {
	iter := t.db.NewIterator(util.BytesPrefix([]byte(PrefixTxBlock)), nil)
	defer iter.Release()
	batch := new(leveldb.Batch)
	for iter.Next() {
		var block TxBlock
		if err := json.Unmarshal(iter.Value(), &block); err != nil || block.pruneHeight() <= height {
			batch.Delete(append([]byte(nil), iter.Key()...))
		}
	}
	if err := iter.Error(); err != nil {
		return err
	}
	return t.db.Write(batch, nil)
}

// ForEachPendingTx calls fn for every pending reservation stored in LevelDB.
func (t *TemporalStorage) ForEachPendingTx(fn func(txID string, height int64, utxoKeys []string) error) error {
	iterator := t.db.NewIterator(util.BytesPrefix([]byte(PrefixPendingTx)), nil)
	defer iterator.Release()
	for ; iterator.Next(); iterator.Valid() {
		var record pendingTxRecord
		if err := json.Unmarshal(iterator.Value(), &record); err != nil {
			return fmt.Errorf("fail to unmarshal pending reservation: %w", err)
		}
		txID := strings.TrimPrefix(string(iterator.Key()), PrefixPendingTx)
		if err := fn(txID, record.Height, cloneUtxoKeys(record.UtxoKeys)); err != nil {
			return err
		}
	}
	return iterator.Error()
}

// ReconcileTxFunc must persist a successful-payment marker before returning
// mined=true. Errors retain the reservation/spent marker for a later retry.
type ReconcileTxFunc func(reservation string, info PendingTxInfo, expiry uint32) (mined bool, err error)

// ReconcileExpiredTxs retires finite ZEC records only after reconciliation.
// Legacy records retain the released client's age policy. RPC calls happen
// outside pendingMu; the exact record is checked again before changing it.
func (t *TemporalStorage) ReconcileExpiredTxs(expiryCutoff, legacyCutoff int64, reconcile ReconcileTxFunc) error {
	var result error
	// Take both snapshots first. Newly committed spent markers survive this pass.
	pending := t.db.NewIterator(util.BytesPrefix([]byte(PrefixPendingTx)), nil)
	spent := t.db.NewIterator(util.BytesPrefix([]byte(PrefixSpentUtxo)), nil)
	defer pending.Release()
	defer spent.Release()
	for pending.Next() {
		key, body := append([]byte(nil), pending.Key()...), append([]byte(nil), pending.Value()...)
		var record pendingTxRecord
		if err := json.Unmarshal(body, &record); err != nil {
			result = errors.Join(result, err)
			continue
		}
		reservation := strings.TrimPrefix(string(key), PrefixPendingTx)
		mined, eligible, err := reconcileExpiredRecord(reservation, record.PendingTxInfo, record.Height, record.ExpiryHeight, expiryCutoff, legacyCutoff, reconcile)
		if err != nil || !eligible {
			result = errors.Join(result, err)
			continue
		}
		t.pendingMu.Lock()
		current, readErr := t.db.Get(key, nil)
		if readErr == nil && bytes.Equal(current, body) {
			batch := new(leveldb.Batch)
			t.enqueuePendingDeletion(batch, reservation, &record)
			if mined {
				marker, marshalErr := json.Marshal(spentUtxoRecord{PendingTxInfo: record.PendingTxInfo, ExpiryHeight: record.ExpiryHeight, TxID: reservation, Height: record.Height})
				if marshalErr != nil {
					t.pendingMu.Unlock()
					result = errors.Join(result, marshalErr)
					continue
				}
				for _, input := range record.UtxoKeys {
					batch.Put([]byte(t.getSpentUtxoKey(input)), marker)
				}
			}
			result = errors.Join(result, t.db.Write(batch, &opt.WriteOptions{Sync: true}))
		} else if readErr != nil && !errors.Is(readErr, leveldb.ErrNotFound) {
			result = errors.Join(result, readErr)
		}
		t.pendingMu.Unlock()
	}
	for spent.Next() {
		key, body := append([]byte(nil), spent.Key()...), append([]byte(nil), spent.Value()...)
		var record spentUtxoRecord
		if err := json.Unmarshal(body, &record); err != nil {
			result = errors.Join(result, err)
			continue
		}
		_, eligible, err := reconcileExpiredRecord(record.TxID, record.PendingTxInfo, record.Height, record.ExpiryHeight, expiryCutoff, legacyCutoff, reconcile)
		if err != nil || !eligible {
			result = errors.Join(result, err)
			continue
		}
		t.pendingMu.Lock()
		current, readErr := t.db.Get(key, nil)
		if readErr == nil && bytes.Equal(current, body) {
			result = errors.Join(result, t.db.Delete(key, &opt.WriteOptions{Sync: true}))
		} else if readErr != nil && !errors.Is(readErr, leveldb.ErrNotFound) {
			result = errors.Join(result, readErr)
		}
		t.pendingMu.Unlock()
	}
	return errors.Join(result, pending.Error(), spent.Error())
}

func reconcileExpiredRecord(key string, info PendingTxInfo, height int64, expiry *uint32, cutoff, legacyCutoff int64, reconcile ReconcileTxFunc) (bool, bool, error) {
	if expiry == nil || *expiry == 0 {
		return false, legacyCutoff > 0 && height < legacyCutoff, nil
	}
	if int64(*expiry) > cutoff {
		return false, false, nil
	}
	if info.TransactionID == "" || reconcile == nil {
		return false, false, nil // pre-metadata finite attempts need their saved checkpoint
	}
	mined, err := reconcile(key, info, *expiry)
	return mined, err == nil, err
}

// PrunePendingTxUtxos removes only reservations with a known, nonzero
// transaction expiry at or below chainHeight. Callers choose a sufficiently
// stable chain height; age alone cannot release a possibly non-expiring payload.
func (t *TemporalStorage) PrunePendingTxUtxos(chainHeight int64) error {
	if chainHeight <= 0 {
		return nil
	}
	t.pendingMu.Lock()
	defer t.pendingMu.Unlock()
	iterator := t.db.NewIterator(util.BytesPrefix([]byte(PrefixPendingTx)), nil)
	defer iterator.Release()
	batch := new(leveldb.Batch)
	for iterator.Next() {
		var record pendingTxRecord
		if err := json.Unmarshal(iterator.Value(), &record); err != nil {
			return fmt.Errorf("fail to unmarshal pending reservation: %w", err)
		}
		if record.ExpiryHeight == nil || *record.ExpiryHeight == 0 || int64(*record.ExpiryHeight) > chainHeight {
			continue
		}
		txID := strings.TrimPrefix(string(iterator.Key()), PrefixPendingTx)
		t.enqueuePendingDeletion(batch, strings.ToLower(txID), &record)
	}
	if err := iterator.Error(); err != nil {
		return err
	}
	if batch.Len() == 0 {
		return nil
	}
	if err := t.db.Write(batch, nil); err != nil {
		return fmt.Errorf("fail to prune expired pending reservations: %w", err)
	}
	return nil
}

// PruneExpiredSpentUtxos preserves possibly live broadcast transactions with
// unknown or zero expiry. Callers supply a stable external-chain height.
func (t *TemporalStorage) PruneExpiredSpentUtxos(chainHeight int64) error {
	if chainHeight <= 0 {
		return nil
	}
	t.pendingMu.Lock()
	defer t.pendingMu.Unlock()
	iterator := t.db.NewIterator(util.BytesPrefix([]byte(PrefixSpentUtxo)), nil)
	defer iterator.Release()
	batch := new(leveldb.Batch)
	for iterator.Next() {
		var record spentUtxoRecord
		if err := json.Unmarshal(iterator.Value(), &record); err != nil {
			return fmt.Errorf("fail to unmarshal spent utxo record: %w", err)
		}
		if record.ExpiryHeight != nil && *record.ExpiryHeight != 0 && int64(*record.ExpiryHeight) <= chainHeight {
			batch.Delete(iterator.Key())
		}
	}
	if err := iterator.Error(); err != nil {
		return err
	}
	if batch.Len() == 0 {
		return nil
	}
	if err := t.db.Write(batch, nil); err != nil {
		return fmt.Errorf("fail to prune expired spent utxos: %w", err)
	}
	return nil
}

// PruneSpentUtxos removes spent markers recorded before the cutoff height.
func (t *TemporalStorage) PruneSpentUtxos(cutoffHeight int64) error {
	if cutoffHeight <= 0 {
		return nil
	}
	iterator := t.db.NewIterator(util.BytesPrefix([]byte(PrefixSpentUtxo)), nil)
	defer iterator.Release()

	batch := new(leveldb.Batch)
	var trimmed int
	for ; iterator.Next(); iterator.Valid() {
		var record spentUtxoRecord
		if err := json.Unmarshal(iterator.Value(), &record); err != nil {
			return fmt.Errorf("fail to unmarshal spent utxo record: %w", err)
		}
		if record.Height >= cutoffHeight {
			continue
		}
		batch.Delete(iterator.Key())
		trimmed++
	}
	if batch.Len() == 0 {
		return iterator.Error()
	}
	if err := t.db.Write(batch, nil); err != nil {
		return fmt.Errorf("fail to prune spent utxos: %w", err)
	}
	log.Debug().
		Str("module", "temporal_storage").
		Int("spent_utxos", trimmed).
		Int64("cutoff_height", cutoffHeight).
		Msg("pruned spent utxo markers")
	return iterator.Error()
}

func (t *TemporalStorage) getBlockMetaKey(height int64) string {
	return fmt.Sprintf(PrefixBlockMeta+"%d", height)
}

func (t *TemporalStorage) getMemPoolKey(txid string) string {
	return PrefixMempool + txid
}

func (t *TemporalStorage) getObservedTxKey(txid string) string {
	return PrefixObservedTx + txid
}

func (t *TemporalStorage) getTxBlockKey(txid string) string {
	return PrefixTxBlock + strings.ToLower(txid)
}

func (t *TemporalStorage) getPendingTxKey(txID string) string {
	return PrefixPendingTx + strings.ToLower(txID)
}

func (t *TemporalStorage) getPendingUtxoKey(utxoKey string) string {
	return PrefixPendingUtxo + strings.ToLower(utxoKey)
}

func (t *TemporalStorage) getSpentUtxoKey(utxoKey string) string {
	return PrefixSpentUtxo + strings.ToLower(utxoKey)
}

func (t *TemporalStorage) getSelfUtxoKey(utxoKey string) string {
	return PrefixSelfUtxo + strings.ToLower(utxoKey)
}

func (t *TemporalStorage) getPendingSelfChangeKey(txID string) string {
	return PrefixPendingSelfUtxo + strings.ToLower(txID)
}

func splitUtxoKey(utxoKey string) (string, uint32, error) {
	parts := strings.Split(utxoKey, ":")
	if len(parts) != 2 {
		return "", 0, fmt.Errorf("invalid utxo key: %s", utxoKey)
	}
	index, err := strconv.ParseUint(parts[1], 10, 32)
	if err != nil {
		return "", 0, fmt.Errorf("invalid utxo key %s: %w", utxoKey, err)
	}
	return strings.ToLower(parts[0]), uint32(index), nil
}

func normalizeUtxoKeys(utxoKeys []string) ([]string, error) {
	norm := make([]string, 0, len(utxoKeys))
	seen := make(map[string]struct{}, len(utxoKeys))
	for _, key := range utxoKeys {
		normalized, err := normalizeSingleUtxoKey(key)
		if err != nil {
			return nil, err
		}
		if _, exist := seen[normalized]; exist {
			continue
		}
		seen[normalized] = struct{}{}
		norm = append(norm, normalized)
	}
	return norm, nil
}

func normalizeSingleUtxoKey(utxoKey string) (string, error) {
	if utxoKey == "" {
		return "", fmt.Errorf("utxo key cannot be empty")
	}
	lower := strings.ToLower(utxoKey)
	if _, _, err := splitUtxoKey(lower); err != nil {
		return "", err
	}
	return lower, nil
}

func cloneUtxoKeys(keys []string) []string {
	if len(keys) == 0 {
		return nil
	}
	cloned := make([]string, len(keys))
	copy(cloned, keys)
	return cloned
}

func (t *TemporalStorage) loadPendingTx(lowerTxID string) (*pendingTxRecord, error) {
	key := []byte(t.getPendingTxKey(lowerTxID))
	value, err := t.db.Get(key, nil)
	if err != nil {
		if errors.Is(err, leveldb.ErrNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("fail to load pending tx %s: %w", lowerTxID, err)
	}
	var record pendingTxRecord
	if err := json.Unmarshal(value, &record); err != nil {
		return nil, fmt.Errorf("fail to unmarshal pending tx %s: %w", lowerTxID, err)
	}
	return &record, nil
}

func (t *TemporalStorage) enqueuePendingDeletion(batch *leveldb.Batch, lowerTxID string, record *pendingTxRecord) {
	if record == nil {
		return
	}
	batch.Delete([]byte(t.getPendingTxKey(lowerTxID)))
	for _, key := range record.UtxoKeys {
		batch.Delete([]byte(t.getPendingUtxoKey(key)))
	}
}

// ShieldedMemoResult records a completed, deterministic local trial, including a
// no-match result or a decoding error. RPC and configuration errors are not trials.
type ShieldedMemoResult struct {
	Height int64  `json:"height"`
	Memo   string `json:"memo"`
	Error  string `json:"error,omitempty"`
}

const prefixShieldedMemo = "zec-shielded-memo-"

func (t *TemporalStorage) GetShieldedMemoResult(key string) (*ShieldedMemoResult, error) {
	data, err := t.db.Get([]byte(prefixShieldedMemo+key), nil)
	if errors.Is(err, leveldb.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var result ShieldedMemoResult
	if err := json.Unmarshal(data, &result); err != nil || result.Height <= 0 {
		log.Warn().Str("key", key).Msg("discarding corrupt shielded memo cache entry")
		return nil, nil
	}
	return &result, nil
}

func (t *TemporalStorage) SaveShieldedMemoResult(key string, result ShieldedMemoResult) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	// A restart must retain completed trials before the scanner retries the block.
	return t.db.Put([]byte(prefixShieldedMemo+key), data, &opt.WriteOptions{Sync: true})
}

func (t *TemporalStorage) PruneShieldedMemoResults(height int64) error {
	iterator := t.db.NewIterator(util.BytesPrefix([]byte(prefixShieldedMemo)), nil)
	defer iterator.Release()
	batch := new(leveldb.Batch)
	for iterator.Next() {
		var result ShieldedMemoResult
		err := json.Unmarshal(iterator.Value(), &result)
		if err != nil || result.Height <= 0 || result.Height < height {
			batch.Delete(append([]byte(nil), iterator.Key()...))
		}
	}
	if err := iterator.Error(); err != nil {
		return err
	}
	return t.db.Write(batch, nil)
}

// CompleteZcashScan atomically records observations and clears reorg rescans only
// after every requested block was extracted. Failed/exhausted fetches call neither.
func (t *TemporalStorage) CompleteZcashScan(observed map[string]int64) (map[string]bool, error) {
	batch := new(leveldb.Batch)
	added := make(map[string]bool)
	for txid, height := range observed {
		key := []byte(t.getObservedTxKey(txid))
		exists, err := t.db.Has(key, nil)
		if err != nil {
			return nil, err
		}
		if exists {
			continue
		}
		data := make([]byte, 8)
		binary.BigEndian.PutUint64(data, uint64(height))
		batch.Put(key, data)
		added[txid] = true
	}
	iter := t.db.NewIterator(util.BytesPrefix([]byte(prefixZcashRescan)), nil)
	for iter.Next() {
		batch.Delete(append([]byte(nil), iter.Key()...))
	}
	err := iter.Error()
	iter.Release()
	if err != nil {
		return nil, err
	}
	if err := t.db.Write(batch, nil); err != nil {
		return nil, err
	}
	return added, nil
}

// SaveBlockMetas publishes a fully discovered reorg range atomically so a failed
// traversal cannot masquerade as a canonical predecessor on the next retry.
func (t *TemporalStorage) SaveBlockMetas(metas []*BlockMeta) error {
	batch := new(leveldb.Batch)
	for _, meta := range metas {
		data, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		batch.Put([]byte(t.getBlockMetaKey(meta.Height)), data)
		// A separate key cannot be erased by signer/observer BlockMeta updates.
		batch.Put([]byte(prefixZcashRescan+strconv.FormatInt(meta.Height, 10)), nil)
	}
	return t.db.Write(batch, &opt.WriteOptions{Sync: true})
}

const prefixZcashRescan = "zec-rescan-"

func (t *TemporalStorage) GetPendingZcashRescans() ([]int64, error) {
	iter := t.db.NewIterator(util.BytesPrefix([]byte(prefixZcashRescan)), nil)
	defer iter.Release()
	var heights []int64
	for iter.Next() {
		height, err := strconv.ParseInt(strings.TrimPrefix(string(iter.Key()), prefixZcashRescan), 10, 64)
		if err != nil {
			return nil, err
		}
		heights = append(heights, height)
	}
	return heights, iter.Error()
}
