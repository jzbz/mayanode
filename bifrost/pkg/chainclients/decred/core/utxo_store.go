package core

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/decred/dcrd/chaincfg/v3"
	"github.com/decred/dcrd/txscript/v4/stdscript"
	"github.com/decred/dcrd/wire"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/util"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/decred/rpc"
)

const (
	prefixBlockMeta           = "dcr-blockmeta-"
	prefixObservedTx          = "dcr-observed-"
	prefixTxBlock             = "dcr-txblock-"
	prefixMempoolTx           = "dcr-mempool-"
	prefixVaultUTXO           = "dcr-vaultutxo-"
	prefixVaultAddrUTXO       = "dcr-vaultaddr-"
	prefixVaultBackfill       = "dcr-vaultbackfill-"
	prefixVaultBackfillCursor = "dcr-vaultbackfill-cur-"
	keyTransactionFee         = "dcr-transactionfee"

	// backfillCheckpointInterval persists in-progress backfill cursors every N
	// blocks so timeouts or restarts resume without repeating completed work.
	backfillCheckpointInterval int64 = 50
	// getVerifiedUTXOsConcurrency bounds parallel gettxout verification against dcrd.
	getVerifiedUTXOsConcurrency = 8
)

type vaultUTXORecord struct {
	TxID          string `json:"txid"`
	Vout          uint32 `json:"vout"`
	Address       string `json:"address"`
	Value         int64  `json:"value"`
	ScriptHex     string `json:"script_hex"`
	CreatedHeight int64  `json:"created_height"`
	SpentHeight   int64  `json:"spent_height"`
	IsSelf        bool   `json:"is_self"`
}

type txFeeRecord struct {
	FeeAtoms  uint64 `json:"fee_atoms"`
	SizeBytes int32  `json:"size_bytes"`
}

// Store persists Decred scanner state and the Option-1 VaultUTXOStore in LevelDB.
// All keys use "dcr-" prefixes so Store can safely share the Bifrost blockscanner's
// underlying *leveldb.DB alongside signercache and scanner height state.
type Store struct {
	db *leveldb.DB
	mu sync.Mutex
}

// NewStore wraps an open *leveldb.DB.
func NewStore(db *leveldb.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("leveldb instance is required")
	}
	return &Store{db: db}, nil
}

// -----------------------------------------------------------------------------
// BlockMeta persistence
// -----------------------------------------------------------------------------

func blockMetaKey(height int64) []byte {
	return []byte(fmt.Sprintf("%s%020d", prefixBlockMeta, height))
}

// GetBlockMeta returns the stored BlockMeta at height, or (nil, nil) if absent.
func (s *Store) GetBlockMeta(height int64) (*BlockMeta, error) {
	val, err := s.db.Get(blockMetaKey(height), nil)
	if errors.Is(err, leveldb.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("fail to read block meta %d: %w", height, err)
	}
	var bm BlockMeta
	if err := json.Unmarshal(val, &bm); err != nil {
		return nil, fmt.Errorf("fail to unmarshal block meta %d: %w", height, err)
	}
	return &bm, nil
}

// SaveBlockMeta writes bm at bm.Height.
func (s *Store) SaveBlockMeta(bm *BlockMeta) error {
	if bm == nil {
		return errors.New("block meta is nil")
	}
	buf, err := json.Marshal(bm)
	if err != nil {
		return fmt.Errorf("fail to marshal block meta %d: %w", bm.Height, err)
	}
	return s.db.Put(blockMetaKey(bm.Height), buf, nil)
}

// UpdateBlockMeta performs a serialized read-modify-write on BlockMeta[height].
func (s *Store) UpdateBlockMeta(height int64, fn func(bm *BlockMeta)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	bm, err := s.GetBlockMeta(height)
	if err != nil {
		return err
	}
	if bm == nil {
		bm = &BlockMeta{Height: height}
	}
	fn(bm)
	return s.SaveBlockMeta(bm)
}

// GetBlockMetas returns all stored BlockMetas sorted ascending by height.
func (s *Store) GetBlockMetas() ([]*BlockMeta, error) {
	iter := s.db.NewIterator(util.BytesPrefix([]byte(prefixBlockMeta)), nil)
	defer iter.Release()
	var metas []*BlockMeta
	for iter.Next() {
		var bm BlockMeta
		if err := json.Unmarshal(iter.Value(), &bm); err != nil {
			return nil, fmt.Errorf("fail to unmarshal block meta: %w", err)
		}
		metas = append(metas, &bm)
	}
	if err := iter.Error(); err != nil {
		return nil, err
	}
	sort.Slice(metas, func(i, j int) bool { return metas[i].Height < metas[j].Height })
	return metas, nil
}

// DeleteBlockMeta removes BlockMeta[height].
func (s *Store) DeleteBlockMeta(height int64) error {
	return s.db.Delete(blockMetaKey(height), nil)
}

// PruneBlockMeta deletes BlockMetas strictly below height for which allow returns true.
func (s *Store) PruneBlockMeta(height int64, allow func(*BlockMeta) bool) error {
	metas, err := s.GetBlockMetas()
	if err != nil {
		return err
	}
	batch := new(leveldb.Batch)
	for _, bm := range metas {
		if bm.Height >= height {
			continue
		}
		if allow != nil && !allow(bm) {
			continue
		}
		batch.Delete(blockMetaKey(bm.Height))
	}
	if batch.Len() == 0 {
		return nil
	}
	return s.db.Write(batch, nil)
}

// -----------------------------------------------------------------------------
// ObservedTx & TxBlock tracking (for Layer-2 finality & duplicate suppression)
// -----------------------------------------------------------------------------

func observedTxKey(txid string) []byte {
	return []byte(prefixObservedTx + strings.ToLower(txid))
}

func txBlockKey(txid string) []byte {
	return []byte(prefixTxBlock + strings.ToLower(txid))
}

// TrackObservedTx records txid at height. Returns true if newly tracked, false if already tracked.
func (s *Store) TrackObservedTx(txid string, height int64) (bool, error) {
	key := observedTxKey(txid)
	exists, err := s.db.Has(key, nil)
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	if err := s.db.Put(key, []byte(strconv.FormatInt(height, 10)), nil); err != nil {
		return false, err
	}
	return true, nil
}

// IsObservedTx reports whether txid is currently tracked as observed.
func (s *Store) IsObservedTx(txid string) (bool, error) {
	return s.db.Has(observedTxKey(txid), nil)
}

// UntrackObservedTx removes txid from observed tracking so a later approved block
// re-mining the transaction observes it cleanly once.
func (s *Store) UntrackObservedTx(txid string) error {
	return s.db.Delete(observedTxKey(txid), nil)
}

// PruneObservedTxBeforeHeight removes observed tx markers recorded below height.
func (s *Store) PruneObservedTxBeforeHeight(height int64) error {
	iter := s.db.NewIterator(util.BytesPrefix([]byte(prefixObservedTx)), nil)
	defer iter.Release()
	batch := new(leveldb.Batch)
	for iter.Next() {
		h, err := strconv.ParseInt(string(iter.Value()), 10, 64)
		if err != nil {
			continue
		}
		if h < height {
			batch.Delete(append([]byte(nil), iter.Key()...))
		}
	}
	if err := iter.Error(); err != nil {
		return err
	}
	if batch.Len() == 0 {
		return nil
	}
	return s.db.Write(batch, nil)
}

// SaveTxBlock stores the last known block in which txid was observed.
func (s *Store) SaveTxBlock(txid string, tb TxBlock) error {
	buf, err := json.Marshal(tb)
	if err != nil {
		return err
	}
	return s.db.Put(txBlockKey(txid), buf, nil)
}

// GetTxBlock returns the stored TxBlock for txid, or (nil, nil) if absent.
func (s *Store) GetTxBlock(txid string) (*TxBlock, error) {
	val, err := s.db.Get(txBlockKey(txid), nil)
	if errors.Is(err, leveldb.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var tb TxBlock
	if err := json.Unmarshal(val, &tb); err != nil {
		return nil, err
	}
	return &tb, nil
}

// DeleteTxBlock removes the stored TxBlock for txid.
func (s *Store) DeleteTxBlock(txid string) error {
	return s.db.Delete(txBlockKey(txid), nil)
}

// PruneTxBlocksBeforeHeight deletes TxBlock records whose RecordedAt < height.
func (s *Store) PruneTxBlocksBeforeHeight(height int64) error {
	iter := s.db.NewIterator(util.BytesPrefix([]byte(prefixTxBlock)), nil)
	defer iter.Release()
	batch := new(leveldb.Batch)
	for iter.Next() {
		var tb TxBlock
		if err := json.Unmarshal(iter.Value(), &tb); err != nil {
			return fmt.Errorf("fail to unmarshal tx block %s: %w", string(iter.Key()), err)
		}
		if tb.RecordedAt < height {
			batch.Delete(append([]byte(nil), iter.Key()...))
		}
	}
	if err := iter.Error(); err != nil {
		return err
	}
	if batch.Len() == 0 {
		return nil
	}
	return s.db.Write(batch, nil)
}

// -----------------------------------------------------------------------------
// Mempool tracking & last transaction fee
// -----------------------------------------------------------------------------

func mempoolKey(txid string) []byte {
	return []byte(prefixMempoolTx + strings.ToLower(txid))
}

// TrackMempoolTx marks txid as scanned in mempool; returns true if newly added.
func (s *Store) TrackMempoolTx(txid string) (bool, error) {
	key := mempoolKey(txid)
	exists, err := s.db.Has(key, nil)
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	if err := s.db.Put(key, []byte{1}, nil); err != nil {
		return false, err
	}
	return true, nil
}

// UntrackMempoolTx removes txid from the mempool cache so it can be retried.
func (s *Store) UntrackMempoolTx(txid string) error {
	return s.db.Delete(mempoolKey(txid), nil)
}

// PruneMempoolTx deletes mempool entries matching shouldDelete.
func (s *Store) PruneMempoolTx(shouldDelete func(txid string) bool) error {
	iter := s.db.NewIterator(util.BytesPrefix([]byte(prefixMempoolTx)), nil)
	defer iter.Release()
	batch := new(leveldb.Batch)
	for iter.Next() {
		txid := strings.TrimPrefix(string(iter.Key()), prefixMempoolTx)
		if shouldDelete(txid) {
			batch.Delete(append([]byte(nil), iter.Key()...))
		}
	}
	if err := iter.Error(); err != nil {
		return err
	}
	if batch.Len() == 0 {
		return nil
	}
	return s.db.Write(batch, nil)
}

// UpsertTransactionFee saves the most recently signed transaction fee and size.
func (s *Store) UpsertTransactionFee(feeAtoms uint64, sizeBytes int32) error {
	buf, err := json.Marshal(txFeeRecord{FeeAtoms: feeAtoms, SizeBytes: sizeBytes})
	if err != nil {
		return err
	}
	return s.db.Put([]byte(keyTransactionFee), buf, nil)
}

// GetTransactionFee returns the last saved signed transaction fee and size.
func (s *Store) GetTransactionFee() (uint64, int32, error) {
	val, err := s.db.Get([]byte(keyTransactionFee), nil)
	if errors.Is(err, leveldb.ErrNotFound) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	var rec txFeeRecord
	if err := json.Unmarshal(val, &rec); err != nil {
		return 0, 0, err
	}
	return rec.FeeAtoms, rec.SizeBytes, nil
}

// -----------------------------------------------------------------------------
// Option 1: VaultUTXOStore (LevelDB index + atomic reorg rollback + gettxout)
// -----------------------------------------------------------------------------

func vaultUTXOKey(txid string, vout uint32) []byte {
	return []byte(fmt.Sprintf("%s%s#%d", prefixVaultUTXO, strings.ToLower(txid), vout))
}

func vaultAddrPrefix(addr string) []byte {
	return []byte(prefixVaultAddrUTXO + addr + "#")
}

func vaultAddrUTXOKey(addr, txid string, vout uint32) []byte {
	return []byte(fmt.Sprintf("%s%s#%s#%d", prefixVaultAddrUTXO, addr, strings.ToLower(txid), vout))
}

// RecordApprovedBlockUTXOs atomically indexes all spendable version-0 vault outputs
// created and marks all vault inputs spent in an APPROVED block at height.
// External (non-self) sub-dust outputs (< DustThresholdAtoms) are ignored so
// unspendable spam cannot accumulate in VaultUTXOStore.
// Callers MUST invoke this only when the voting block at height+1 has VoteBits & 1 == 1.
func (s *Store) RecordApprovedBlockUTXOs(height int64, created []UTXO, spent []OutPoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	batch := new(leveldb.Batch)
	var createdByOP map[string]UTXO
	if len(created) > 0 {
		createdByOP = make(map[string]UTXO, len(created))
	}

	for _, u := range created {
		if u.ScriptVersion != 0 || u.Tree != wire.TxTreeRegular || u.Value <= 0 {
			continue
		}
		if !u.IsSelf && uint64(u.Value) < DustThresholdAtoms {
			continue
		}
		opKey := OutPoint{TxID: u.TxID, Vout: u.Vout}.Key()
		if _, exists := createdByOP[opKey]; !exists {
			createdByOP[opKey] = u
		}
		key := vaultUTXOKey(u.TxID, u.Vout)
		// Preserve an existing spent mark if a rescan revisits an already-spent UTXO.
		if raw, err := s.db.Get(key, nil); err == nil {
			var existing vaultUTXORecord
			if json.Unmarshal(raw, &existing) == nil && existing.SpentHeight > 0 {
				continue
			}
		}
		rec := vaultUTXORecord{
			TxID:          strings.ToLower(u.TxID),
			Vout:          u.Vout,
			Address:       u.Address,
			Value:         u.Value,
			ScriptHex:     hex.EncodeToString(u.ScriptPubKey),
			CreatedHeight: height,
			SpentHeight:   0,
			IsSelf:        u.IsSelf,
		}
		buf, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		batch.Put(key, buf)
		batch.Put(vaultAddrUTXOKey(rec.Address, rec.TxID, rec.Vout), buf)
	}

	for _, op := range spent {
		key := vaultUTXOKey(op.TxID, op.Vout)
		raw, err := s.db.Get(key, nil)
		if errors.Is(err, leveldb.ErrNotFound) {
			// Check if created and spent within the same block (intra-block spend).
			if len(createdByOP) > 0 {
				if u, ok := createdByOP[op.Key()]; ok {
					rec := vaultUTXORecord{
						TxID:          strings.ToLower(u.TxID),
						Vout:          u.Vout,
						Address:       u.Address,
						Value:         u.Value,
						ScriptHex:     hex.EncodeToString(u.ScriptPubKey),
						CreatedHeight: height,
						SpentHeight:   height,
						IsSelf:        u.IsSelf,
					}
					buf, mErr := json.Marshal(rec)
					if mErr != nil {
						return mErr
					}
					batch.Put(key, buf)
					batch.Delete(vaultAddrUTXOKey(rec.Address, rec.TxID, rec.Vout))
				}
			}
			continue
		}
		if err != nil {
			return err
		}
		var rec vaultUTXORecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			return err
		}
		rec.SpentHeight = height
		buf, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		batch.Put(key, buf)
		batch.Delete(vaultAddrUTXOKey(rec.Address, rec.TxID, rec.Vout))
	}

	if batch.Len() == 0 {
		return nil
	}
	return s.db.Write(batch, nil)
}

// RollbackUTXOsFrom atomically undoes all UTXO creations and spends at or above
// fromHeight following a PoW reorg or PoS VoteBits disapproval.
func (s *Store) RollbackUTXOsFrom(fromHeight int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	iter := s.db.NewIterator(util.BytesPrefix([]byte(prefixVaultUTXO)), nil)
	defer iter.Release()
	batch := new(leveldb.Batch)
	for iter.Next() {
		var rec vaultUTXORecord
		if err := json.Unmarshal(iter.Value(), &rec); err != nil {
			return fmt.Errorf("fail to unmarshal vault utxo %s during rollback: %w", string(iter.Key()), err)
		}
		keyCopy := append([]byte(nil), iter.Key()...)
		addrKey := vaultAddrUTXOKey(rec.Address, rec.TxID, rec.Vout)
		if rec.CreatedHeight >= fromHeight {
			batch.Delete(keyCopy)
			batch.Delete(addrKey)
			continue
		}
		if rec.SpentHeight >= fromHeight {
			rec.SpentHeight = 0
			buf, err := json.Marshal(rec)
			if err != nil {
				return err
			}
			batch.Put(keyCopy, buf)
			batch.Put(addrKey, buf)
		}
	}
	if err := iter.Error(); err != nil {
		return err
	}
	if batch.Len() == 0 {
		return nil
	}
	return s.db.Write(batch, nil)
}

// PruneSpentUTXOsBefore removes UTXO records spent strictly before height
// (outside the reorg rescan window).
func (s *Store) PruneSpentUTXOsBefore(height int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	iter := s.db.NewIterator(util.BytesPrefix([]byte(prefixVaultUTXO)), nil)
	defer iter.Release()
	batch := new(leveldb.Batch)
	for iter.Next() {
		var rec vaultUTXORecord
		if err := json.Unmarshal(iter.Value(), &rec); err != nil {
			return fmt.Errorf("fail to unmarshal vault utxo %s during prune: %w", string(iter.Key()), err)
		}
		if rec.SpentHeight > 0 && rec.SpentHeight < height {
			batch.Delete(append([]byte(nil), iter.Key()...))
		}
	}
	if err := iter.Error(); err != nil {
		return err
	}
	if batch.Len() == 0 {
		return nil
	}
	return s.db.Write(batch, nil)
}

// HasTrackedVaultUTXO reports whether (txid, vout) exists in the vault UTXO store
// (unspent or recently spent within the reorg window).
func (s *Store) HasTrackedVaultUTXO(txid string, vout uint32) (bool, error) {
	return s.db.Has(vaultUTXOKey(txid, vout), nil)
}

// ListIndexedUnspent returns all unspent UTXO records currently tracked for addr
// using the per-address unspent secondary index (zero cross-vault or spent-record scans).
// Callers MUST verify candidates live via VerifyUTXOs / GetVerifiedUTXOs before
// spending or reporting solvency.
func (s *Store) ListIndexedUnspent(addr string) ([]UTXO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	iter := s.db.NewIterator(util.BytesPrefix(vaultAddrPrefix(addr)), nil)
	defer iter.Release()
	var out []UTXO
	for iter.Next() {
		var rec vaultUTXORecord
		if err := json.Unmarshal(iter.Value(), &rec); err != nil {
			return nil, fmt.Errorf("fail to unmarshal vault utxo: %w", err)
		}
		if rec.SpentHeight != 0 || rec.Address != addr {
			continue
		}
		script, err := hex.DecodeString(rec.ScriptHex)
		if err != nil {
			return nil, fmt.Errorf("fail to decode utxo script hex for %s:%d: %w", rec.TxID, rec.Vout, err)
		}
		out = append(out, UTXO{
			TxID:          rec.TxID,
			Vout:          rec.Vout,
			Tree:          wire.TxTreeRegular,
			Address:       rec.Address,
			Value:         rec.Value,
			ScriptPubKey:  script,
			ScriptVersion: 0,
			Height:        rec.CreatedHeight,
			IsSelf:        rec.IsSelf,
		})
	}
	if err := iter.Error(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetVerifiedUTXOs returns all unspent, consensus-verified, PoS-approved (confirmations >= 2),
// version-0 vault UTXOs for addr by checking every LevelDB candidate live against
// dcrd's O(1) gettxout(txid, vout, 0, false).
func (s *Store) GetVerifiedUTXOs(ctx context.Context, client rpc.DCRRPC, addr string, minConfirmations int64) ([]UTXO, error) {
	candidates, err := s.ListIndexedUnspent(addr)
	if err != nil {
		return nil, err
	}
	return s.VerifyUTXOs(ctx, client, candidates, minConfirmations)
}

// VerifyUTXOs verifies pre-listed candidate UTXOs live against dcrd's consensus
// UTXO set using a bounded worker pool while preserving input ordering. External
// sub-dust candidates (< DustThresholdAtoms) are skipped without issuing RPCs.
func (s *Store) VerifyUTXOs(ctx context.Context, client rpc.DCRRPC, candidates []UTXO, minConfirmations int64) ([]UTXO, error) {
	if minConfirmations < MinSpendableConfirmations {
		minConfirmations = MinSpendableConfirmations
	}
	filtered := make([]UTXO, 0, len(candidates))
	for _, c := range candidates {
		if !c.IsSelf && uint64(c.Value) < DustThresholdAtoms {
			continue
		}
		filtered = append(filtered, c)
	}
	if len(filtered) == 0 {
		return []UTXO{}, nil
	}

	workers := getVerifiedUTXOsConcurrency
	if len(filtered) < workers {
		workers = len(filtered)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	slots := make([]*UTXO, len(filtered))
	jobs := make(chan int, len(filtered))
	for i := range filtered {
		jobs <- i
	}
	close(jobs)

	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if runCtx.Err() != nil {
					return
				}
				c := filtered[idx]
				txout, err := client.GetTxOut(runCtx, c.TxID, c.Vout, wire.TxTreeRegular, false)
				if err != nil {
					errOnce.Do(func() {
						firstErr = fmt.Errorf("gettxout(%s:%d) failed: %w", c.TxID, c.Vout, err)
						cancel()
					})
					return
				}
				if txout == nil {
					// Spent, orphaned, or disapproved by stakeholders.
					continue
				}
				if txout.ScriptPubKey.Version != 0 {
					continue
				}
				if txout.Confirmations < minConfirmations {
					// Exclude unvoted tip UTXOs (confirmations == 1) until PoS-approved.
					continue
				}
				atoms, err := AtomsFromDCR(txout.Value)
				if err != nil || atoms <= 0 {
					continue
				}
				if !c.IsSelf && uint64(atoms) < DustThresholdAtoms {
					continue
				}
				scriptBytes := c.ScriptPubKey
				if txout.ScriptPubKey.Hex != "" {
					if decoded, dErr := hex.DecodeString(txout.ScriptPubKey.Hex); dErr == nil {
						scriptBytes = decoded
					}
				}
				c.Value = atoms
				c.ScriptPubKey = scriptBytes
				c.Confirmations = txout.Confirmations
				uCopy := c
				slots[idx] = &uCopy
			}
		}()
	}
	wg.Wait()

	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	verified := make([]UTXO, 0, len(filtered))
	for _, u := range slots {
		if u != nil {
			verified = append(verified, *u)
		}
	}
	return verified, nil
}

// BackfillVaults scans approved blocks in [fromHeight, toApprovedHeight] from dcrd
// to populate VaultUTXOStore for newly-joined nodes or newly-seen vault addresses.
// Only blocks approved by their successor's VoteBits bit 0 are indexed. Progress
// is checkpointed incrementally so timeouts or restarts resume cleanly.
func (s *Store) BackfillVaults(
	ctx context.Context,
	client rpc.DCRRPC,
	params *chaincfg.Params,
	vaultAddrs map[string]struct{},
	fromHeight int64,
	toApprovedHeight int64,
) error {
	if len(vaultAddrs) == 0 {
		return nil
	}
	perVault := make(map[string]int64, len(vaultAddrs))
	for addr := range vaultAddrs {
		perVault[addr] = fromHeight
	}
	return s.BackfillVaultsFrom(ctx, client, params, perVault, toApprovedHeight)
}

// BackfillVaultsFrom scans approved blocks up to toApprovedHeight using each
// vault address's requested start height, resuming from any saved incremental
// backfill cursor. External sub-dust outputs (< DustThresholdAtoms) are skipped.
func (s *Store) BackfillVaultsFrom(
	ctx context.Context,
	client rpc.DCRRPC,
	params *chaincfg.Params,
	vaultFromHeights map[string]int64,
	toApprovedHeight int64,
) error {
	if len(vaultFromHeights) == 0 || toApprovedHeight < 1 {
		return nil
	}

	activeStart := make(map[string]int64, len(vaultFromHeights))
	minStart := toApprovedHeight + 1
	for addr, reqFrom := range vaultFromHeights {
		start := reqFrom
		if start < 1 {
			start = 1
		}
		cur, err := s.getVaultBackfillCursor(addr)
		if err != nil {
			return fmt.Errorf("read backfill cursor for %s: %w", addr, err)
		}
		if cur >= start {
			start = cur + 1
		}
		if start > toApprovedHeight {
			// Already scanned through toApprovedHeight via cursor; finalize below.
			activeStart[addr] = toApprovedHeight + 1
			continue
		}
		activeStart[addr] = start
		if start < minStart {
			minStart = start
		}
	}

	saveCursors := func(lastCompleted int64) error {
		batch := new(leveldb.Batch)
		val := []byte(strconv.FormatInt(lastCompleted, 10))
		for addr, start := range activeStart {
			if lastCompleted >= start {
				batch.Put([]byte(prefixVaultBackfillCursor+addr), val)
			}
		}
		if batch.Len() == 0 {
			return nil
		}
		return s.db.Write(batch, nil)
	}

	var scannedSinceCheckpoint int64
	lastCompleted := minStart - 1
	for h := minStart; h <= toApprovedHeight; h++ {
		if err := ctx.Err(); err != nil {
			if lastCompleted >= minStart {
				_ = saveCursors(lastCompleted)
			}
			return fmt.Errorf("backfill cancelled at height %d: %w", h, err)
		}
		vHash, err := client.GetBlockHash(ctx, h+1)
		if err != nil {
			if lastCompleted >= minStart {
				_ = saveCursors(lastCompleted)
			}
			return fmt.Errorf("backfill getblockhash(%d): %w", h+1, err)
		}
		vHdr, err := client.GetBlockHeaderVerbose(ctx, vHash)
		if err != nil {
			if lastCompleted >= minStart {
				_ = saveCursors(lastCompleted)
			}
			return fmt.Errorf("backfill getblockheader(%s): %w", vHash, err)
		}
		if vHdr.Confirmations < 1 || (vHdr.VoteBits&VoteBitsApprovedMask) == 0 {
			// Disapproved block: regular tree invalidated, skip completely.
			lastCompleted = h
			scannedSinceCheckpoint++
			if scannedSinceCheckpoint >= backfillCheckpointInterval {
				if err := saveCursors(lastCompleted); err != nil {
					return fmt.Errorf("backfill save cursor %d: %w", lastCompleted, err)
				}
				scannedSinceCheckpoint = 0
			}
			continue
		}
		blk, err := client.GetBlockVerboseTx(ctx, vHdr.PreviousHash)
		if err != nil {
			if lastCompleted >= minStart {
				_ = saveCursors(lastCompleted)
			}
			return fmt.Errorf("backfill getblock(%s): %w", vHdr.PreviousHash, err)
		}
		var created []UTXO
		var spent []OutPoint
		for _, tx := range blk.RawTx {
			if len(tx.Vin) > 0 && tx.Vin[0].IsCoinBase() {
				continue
			}
			for _, vin := range tx.Vin {
				if vin.Tree == wire.TxTreeRegular && vin.Txid != "" {
					spent = append(spent, OutPoint{TxID: vin.Txid, Vout: vin.Vout})
				}
			}
			for _, vout := range tx.Vout {
				if vout.Version != 0 {
					continue
				}
				pkScript, err := hex.DecodeString(vout.ScriptPubKey.Hex)
				if err != nil {
					continue
				}
				st, addrs := stdscript.ExtractAddrsV0(pkScript, params)
				if st != stdscript.STPubKeyHashEcdsaSecp256k1 || len(addrs) != 1 {
					continue
				}
				addrStr := addrs[0].String()
				startH, ok := activeStart[addrStr]
				if !ok || h < startH {
					continue
				}
				atoms, err := AtomsFromDCR(vout.Value)
				if err != nil || atoms <= 0 || uint64(atoms) < DustThresholdAtoms {
					continue
				}
				created = append(created, UTXO{
					TxID:          tx.Txid,
					Vout:          vout.N,
					Tree:          wire.TxTreeRegular,
					Address:       addrStr,
					Value:         atoms,
					ScriptPubKey:  pkScript,
					ScriptVersion: 0,
					Height:        h,
				})
			}
		}
		if err := s.RecordApprovedBlockUTXOs(h, created, spent); err != nil {
			if lastCompleted >= minStart {
				_ = saveCursors(lastCompleted)
			}
			return fmt.Errorf("backfill record height %d: %w", h, err)
		}
		lastCompleted = h
		scannedSinceCheckpoint++
		if scannedSinceCheckpoint >= backfillCheckpointInterval {
			if err := saveCursors(lastCompleted); err != nil {
				return fmt.Errorf("backfill save cursor %d: %w", lastCompleted, err)
			}
			scannedSinceCheckpoint = 0
		}
	}

	// Mark backfill complete for each vault address and clear temporary cursors.
	batch := new(leveldb.Batch)
	val := []byte(strconv.FormatInt(toApprovedHeight, 10))
	for addr := range vaultFromHeights {
		batch.Put([]byte(prefixVaultBackfill+addr), val)
		batch.Delete([]byte(prefixVaultBackfillCursor + addr))
	}
	return s.db.Write(batch, nil)
}

func (s *Store) getVaultBackfillCursor(addr string) (int64, error) {
	val, err := s.db.Get([]byte(prefixVaultBackfillCursor+addr), nil)
	if errors.Is(err, leveldb.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(string(val), 10, 64)
}

// GetVaultBackfillHeight returns the highest height backfilled for addr (0 if never).
func (s *Store) GetVaultBackfillHeight(addr string) (int64, error) {
	val, err := s.db.Get([]byte(prefixVaultBackfill+addr), nil)
	if errors.Is(err, leveldb.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(string(val), 10, 64)
}
