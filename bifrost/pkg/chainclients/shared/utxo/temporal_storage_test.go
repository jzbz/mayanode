package utxo

import (
	"fmt"
	"strings"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo/utxotest"
)

type BitcoinTemporalStorageTestSuite struct{}

var _ = Suite(
	&BitcoinTemporalStorageTestSuite{},
)

func (s *BitcoinTemporalStorageTestSuite) TestNewTemporalStorage(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)
	dbTemporalStorage, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)
	c.Assert(dbTemporalStorage, NotNil)
	c.Assert(db.Close(), IsNil)
}

func (s *BitcoinTemporalStorageTestSuite) TestTemporalStorage(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)
	store, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)
	c.Assert(store, NotNil)

	blockMeta := NewBlockMeta("00000000000000d9cba4b81d1f8fb5cecd54e4ec3104763ba937aa7692a86dc5",
		1722479,
		"00000000000000ca7a4633264b9989355e9709f9e9da19506b0f636cc435dc8f")
	c.Assert(store.SaveBlockMeta(blockMeta.Height, blockMeta), IsNil)

	key := store.getBlockMetaKey(blockMeta.Height)
	c.Assert(key, Equals, fmt.Sprintf(PrefixBlockMeta+"%d", blockMeta.Height))

	bm, err := store.GetBlockMeta(blockMeta.Height)
	c.Assert(err, IsNil)
	c.Assert(bm, NotNil)

	nbm, err := store.GetBlockMeta(1024)
	c.Assert(err, IsNil)
	c.Assert(nbm, IsNil)
	hash := "random-tx-hash"
	for i := 0; i < 1024; i++ {
		bm := NewBlockMeta(fmt.Sprintf("prev-%d", i), int64(i), fmt.Sprintf("hash-%d", i))
		if i == 0 {
			bm.AddSelfTransaction(hash)
		}
		c.Assert(store.SaveBlockMeta(bm.Height, bm), IsNil)
	}
	blockMetas, err := store.GetBlockMetas()
	c.Assert(err, IsNil)
	c.Assert(blockMetas, HasLen, 1025)
	c.Assert(store.PruneBlockMeta(1000, func(meta *BlockMeta) bool {
		return !meta.TransactionHashExists(hash)
	}), IsNil)
	allBlockMetas, err := store.GetBlockMetas()
	c.Assert(err, IsNil)
	c.Assert(allBlockMetas, HasLen, 26)

	fee, vSize, err := store.GetTransactionFee()
	c.Assert(err, NotNil)
	c.Assert(fee, Equals, 0.0)
	c.Assert(vSize, Equals, int32(0))
	// upsert transaction fee
	c.Assert(store.UpsertTransactionFee(1.0, 1), IsNil)
	fee, vSize, err = store.GetTransactionFee()
	c.Assert(err, IsNil)
	c.Assert(fee, Equals, 1.0)
	c.Assert(vSize, Equals, int32(1))
	c.Assert(db.Close(), IsNil)
}

func (s *BitcoinTemporalStorageTestSuite) TestPruneMempoolTx(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)

	store, err := NewTemporalStorage(db, 4)
	c.Assert(err, IsNil)

	added, err := store.TrackMempoolTx("tx1")
	c.Assert(err, IsNil)
	c.Assert(added, Equals, true)
	added, err = store.TrackMempoolTx("tx2")
	c.Assert(err, IsNil)
	c.Assert(added, Equals, true)

	err = store.PruneMempoolTx(func(txid string) bool {
		return txid == "tx1"
	})
	c.Assert(err, IsNil)

	exists, err := db.Has([]byte("mempool-tx1"), nil)
	c.Assert(err, IsNil)
	c.Assert(exists, Equals, false)
	exists, err = db.Has([]byte("mempool-tx2"), nil)
	c.Assert(err, IsNil)
	c.Assert(exists, Equals, true)

	c.Assert(store.mempoolTxIDCache.Contains("mempool-tx1"), Equals, false)
	c.Assert(store.mempoolTxIDCache.Contains("mempool-tx2"), Equals, true)

	c.Assert(db.Close(), IsNil)
}

func (s *BitcoinTemporalStorageTestSuite) TestPendingUtxoStorage(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)
	store, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	reservationKey := "pending:ABC123"
	utxoKeys := []string{"deadbeef:0", "cafebabe:1", "DEADBEEF:0"}
	c.Assert(store.SavePendingTxUtxos(reservationKey, utxoKeys, 42, 77), IsNil)

	height, keys, err := store.FindPendingTxHeight(reservationKey)
	c.Assert(err, IsNil)
	c.Assert(height, Equals, int64(42))
	c.Assert(keys, HasLen, 2)

	var iterated int
	c.Assert(store.ForEachPendingTx(func(txID string, iterHeight int64, iterKeys []string) error {
		iterated++
		c.Assert(txID, Equals, strings.ToLower(reservationKey))
		c.Assert(iterHeight, Equals, int64(42))
		c.Assert(iterKeys, HasLen, 2)
		return nil
	}), IsNil)
	c.Assert(iterated, Equals, 1)

	isPending, err := store.IsUtxoPending("DEADBEEF:0")
	c.Assert(err, IsNil)
	c.Assert(isPending, Equals, true)

	committed, commitHeight, err := store.CommitPendingTxSpends(reservationKey)
	c.Assert(err, IsNil)
	c.Assert(committed, HasLen, 2)
	c.Assert(commitHeight, Equals, int64(42))

	isPending, err = store.IsUtxoPending("deadbeef:0")
	c.Assert(err, IsNil)
	c.Assert(isPending, Equals, false)

	isSpent, err := store.IsUtxoSpent("deadbeef:0")
	c.Assert(err, IsNil)
	c.Assert(isSpent, Equals, true)

	// deleting after commit should be a no-op
	c.Assert(store.DeletePendingTxUtxos(reservationKey), IsNil)

	// Ensure pruning releases a reservation at its transaction's expiry.
	c.Assert(store.SavePendingTxUtxos("old", []string{"abc123:9"}, 10, 11), IsNil)
	c.Assert(store.PrunePendingTxUtxos(11), IsNil)
	oldHeight, _, err := store.FindPendingTxHeight("old")
	c.Assert(err, IsNil)
	c.Assert(oldHeight, Equals, int64(0))

	c.Assert(store.PruneSpentUtxos(46), IsNil)
	isSpent, err = store.IsUtxoSpent("deadbeef:0")
	c.Assert(err, IsNil)
	c.Assert(isSpent, Equals, false)

	c.Assert(db.Close(), IsNil)
}

func (s *BitcoinTemporalStorageTestSuite) TestSelfUtxoStorage(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)
	store, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	outputs := []SelfTransactionOutput{
		{
			UtxoKey: "DEADBEEF:0",
			TxID:    "deadbeef",
			Vout:    0,
			Address: "tmSomething",
			Value:   100,
			Script:  "51",
			Height:  123,
		},
	}
	c.Assert(store.SaveSelfUtxos(outputs), IsNil)

	all, err := store.GetSelfUtxos()
	c.Assert(err, IsNil)
	c.Assert(all, HasLen, 1)
	c.Assert(all[0].UtxoKey, Equals, "deadbeef:0")

	var iterCount int
	c.Assert(store.ForEachSelfUtxo(func(out SelfTransactionOutput) error {
		iterCount++
		c.Assert(out.TxID, Equals, "deadbeef")
		return nil
	}), IsNil)
	c.Assert(iterCount, Equals, 1)

	c.Assert(store.PruneSelfUtxos(100), IsNil)
	all, err = store.GetSelfUtxos()
	c.Assert(err, IsNil)
	c.Assert(all, HasLen, 1)

	c.Assert(store.DeleteSelfUtxo("deadbeef:0"), IsNil)
	all, err = store.GetSelfUtxos()
	c.Assert(err, IsNil)
	c.Assert(all, HasLen, 0)

	c.Assert(store.SaveSelfUtxos([]SelfTransactionOutput{
		{
			UtxoKey: "cafebabe:1",
			TxID:    "cafebabe",
			Vout:    1,
			Address: "tmAnother",
			Value:   200,
			Script:  "51",
			Height:  10,
		},
	}), IsNil)
	c.Assert(store.PruneSelfUtxos(20), IsNil)
	all, err = store.GetSelfUtxos()
	c.Assert(err, IsNil)
	c.Assert(all, HasLen, 0)

	c.Assert(db.Close(), IsNil)
}

func (s *BitcoinTemporalStorageTestSuite) TestSelfUtxoEdgeCases(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)
	store, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	// Invalid UTXO key should fail normalization
	err = store.SaveSelfUtxos([]SelfTransactionOutput{
		{
			UtxoKey: "invalid-key",
			TxID:    "deadbeef",
			Vout:    0,
			Address: "tmFoo",
			Value:   1,
			Script:  "51",
			Height:  1,
		},
	})
	c.Assert(err, NotNil)

	// Pending self change lifecycle
	outputs := []SelfTransactionOutput{
		{
			UtxoKey: "deadbeef:0",
			TxID:    "deadbeef",
			Vout:    0,
			Address: "tmFoo",
			Value:   1,
			Script:  "51",
			Height:  10,
		},
	}
	c.Assert(store.SavePendingSelfChange("deadbeef", outputs), IsNil)

	loaded, err := store.GetPendingSelfChange("DEADBEEF")
	c.Assert(err, IsNil)
	c.Assert(loaded, HasLen, 1)
	c.Assert(loaded[0].UtxoKey, Equals, "deadbeef:0")

	// Saving empty slice should remove the pending entry
	c.Assert(store.SavePendingSelfChange("deadbeef", nil), IsNil)
	loaded, err = store.GetPendingSelfChange("deadbeef")
	c.Assert(err, IsNil)
	c.Assert(loaded, IsNil)

	// Save again and delete explicitly
	c.Assert(store.SavePendingSelfChange("deadbeef", outputs), IsNil)
	c.Assert(store.DeletePendingSelfChange("deadbeef"), IsNil)
	loaded, err = store.GetPendingSelfChange("deadbeef")
	c.Assert(err, IsNil)
	c.Assert(loaded, IsNil)

	// Interaction: promote pending to main table and manually remove pending entry
	c.Assert(store.SavePendingSelfChange("cafebabe", []SelfTransactionOutput{
		{
			UtxoKey: "cafebabe:1",
			TxID:    "cafebabe",
			Vout:    1,
			Address: "tmFoo",
			Value:   2,
			Script:  "53",
			Height:  20,
		},
	}), IsNil)
	pending, err := store.GetPendingSelfChange("cafebabe")
	c.Assert(err, IsNil)
	c.Assert(len(pending), Equals, 1)
	c.Assert(store.SaveSelfUtxos(pending), IsNil)
	current, err := store.GetSelfUtxos()
	c.Assert(err, IsNil)
	c.Assert(current, HasLen, 1)
	c.Assert(current[0].TxID, Equals, "cafebabe")
	pending, err = store.GetPendingSelfChange("cafebabe")
	c.Assert(err, IsNil)
	// SaveSelfUtxos does not implicitly remove the pending entry; delete explicitly.
	c.Assert(len(pending), Equals, 1)
	c.Assert(store.DeletePendingSelfChange("cafebabe"), IsNil)
	pending, err = store.GetPendingSelfChange("cafebabe")
	c.Assert(err, IsNil)
	c.Assert(len(pending), Equals, 0)

	c.Assert(db.Close(), IsNil)
}

func (s *BitcoinTemporalStorageTestSuite) TestPrunePendingTxUtxosRemovesExpiredEntries(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)
	store, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	staleKey := "pending:stale"
	freshKey := "pending:fresh"
	// Both reservations are old; only the expired transaction may be released.
	c.Assert(store.SavePendingTxUtxos(staleKey, []string{"FEEDFACE:0"}, 10, 50), IsNil)
	c.Assert(store.SavePendingTxUtxos(freshKey, []string{"FEEDFACE:1"}, 10, 100), IsNil)

	isPending, err := store.IsUtxoPending("feedface:0")
	c.Assert(err, IsNil)
	c.Assert(isPending, Equals, true)

	c.Assert(store.PrunePendingTxUtxos(50), IsNil)

	height, keys, err := store.FindPendingTxHeight(staleKey)
	c.Assert(err, IsNil)
	c.Assert(height, Equals, int64(0))
	c.Assert(len(keys), Equals, 0)
	isPending, err = store.IsUtxoPending("FEEDFACE:0")
	c.Assert(err, IsNil)
	c.Assert(isPending, Equals, false)

	height, keys, err = store.FindPendingTxHeight(freshKey)
	c.Assert(err, IsNil)
	c.Assert(height, Equals, int64(10))
	c.Assert(keys, DeepEquals, []string{"feedface:1"})

	c.Assert(db.Close(), IsNil)
}

func (s *BitcoinTemporalStorageTestSuite) TestSavePendingTxUtxosDeduplicatesRepeatedKeys(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)
	store, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	reservationKey := "pending:dup"
	c.Assert(store.SavePendingTxUtxos(reservationKey, []string{"deadbeef:0", "bada55:1"}, 5, 40), IsNil)

	duplicateSet := []string{"DEADBEEF:0", "deadbeef:0", "CAFEBABE:1", "FEEDFACE:2"}
	c.Assert(store.SavePendingTxUtxos(reservationKey, duplicateSet, 6, 40), IsNil)

	height, keys, err := store.FindPendingTxHeight(reservationKey)
	c.Assert(err, IsNil)
	c.Assert(height, Equals, int64(6))
	c.Assert(keys, DeepEquals, []string{"deadbeef:0", "cafebabe:1", "feedface:2"})

	isPending, err := store.IsUtxoPending("DEADBEEF:0")
	c.Assert(err, IsNil)
	c.Assert(isPending, Equals, true)

	isPending, err = store.IsUtxoPending("CAFEBABE:1")
	c.Assert(err, IsNil)
	c.Assert(isPending, Equals, true)

	isPending, err = store.IsUtxoPending("BADA55:1")
	c.Assert(err, IsNil)
	c.Assert(isPending, Equals, false)

	c.Assert(db.Close(), IsNil)
}

func (s *BitcoinTemporalStorageTestSuite) TestSelfChangeMixedCaseNormalization(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)
	store, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	txID := "ABCDEF1234"
	pendingOutputs := []SelfTransactionOutput{
		{
			UtxoKey: "ABCDEF1234:1",
			TxID:    strings.ToLower(txID),
			Vout:    1,
			Address: "tmMixCase",
			Value:   5,
			Script:  "51",
			Height:  10,
		},
	}
	c.Assert(store.SavePendingSelfChange(txID, pendingOutputs), IsNil)

	loaded, err := store.GetPendingSelfChange(strings.ToLower(txID))
	c.Assert(err, IsNil)
	c.Assert(loaded, HasLen, 1)
	c.Assert(loaded[0].UtxoKey, Equals, "abcdef1234:1")

	loaded, err = store.GetPendingSelfChange(strings.ToUpper(txID))
	c.Assert(err, IsNil)
	c.Assert(loaded, HasLen, 1)

	c.Assert(store.SaveSelfUtxos([]SelfTransactionOutput{
		{
			UtxoKey: "FEEDFACECAFE:2",
			TxID:    "FEEDFACECAFE",
			Vout:    2,
			Address: "tmMixCase",
			Value:   7,
			Script:  "53",
			Height:  11,
		},
	}), IsNil)

	all, err := store.GetSelfUtxos()
	c.Assert(err, IsNil)
	c.Assert(all, HasLen, 1)
	c.Assert(all[0].UtxoKey, Equals, "feedfacecafe:2")

	c.Assert(store.DeleteSelfUtxo("FeEdFaCeCaFe:2"), IsNil)
	all, err = store.GetSelfUtxos()
	c.Assert(err, IsNil)
	c.Assert(all, HasLen, 0)

	c.Assert(db.Close(), IsNil)
}

func (s *BitcoinTemporalStorageTestSuite) TestPendingSelfChangeHandlesZeroValues(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)
	store, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	pending := []SelfTransactionOutput{
		{
			UtxoKey: "00000001:0",
			TxID:    "00000001",
			Vout:    0,
			Address: "",
			Value:   0,
			Script:  "",
			Height:  0,
		},
	}
	c.Assert(store.SavePendingSelfChange("00000001", pending), IsNil)

	loaded, err := store.GetPendingSelfChange("00000001")
	c.Assert(err, IsNil)
	c.Assert(loaded, HasLen, 1)
	c.Assert(loaded[0].Value, Equals, int64(0))
	c.Assert(loaded[0].Script, Equals, "")
	c.Assert(loaded[0].Address, Equals, "")

	c.Assert(store.SaveSelfUtxos(loaded), IsNil)
	current, err := store.GetSelfUtxos()
	c.Assert(err, IsNil)
	c.Assert(current, HasLen, 1)
	c.Assert(current[0].Value, Equals, int64(0))
	c.Assert(current[0].Script, Equals, "")

	c.Assert(db.Close(), IsNil)
}

func (s *BitcoinTemporalStorageTestSuite) TestSelfChangeLifecycleFlow(c *C) {
	memStorage := storage.NewMemStorage()
	db, err := leveldb.Open(memStorage, nil)
	c.Assert(err, IsNil)
	store, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	txID := "feedface"
	outputs := []SelfTransactionOutput{
		{
			UtxoKey: "feedface:0",
			TxID:    txID,
			Vout:    0,
			Address: "tmLifecycle",
			Value:   100,
			Script:  "51",
			Height:  50,
		},
	}
	c.Assert(store.SavePendingSelfChange(txID, outputs), IsNil)

	pending, err := store.GetPendingSelfChange(txID)
	c.Assert(err, IsNil)
	c.Assert(pending, HasLen, 1)

	// signer bumps the height reference when moving the pending entry to the main table
	pending[0].Height = 55
	c.Assert(store.SaveSelfUtxos(pending), IsNil)
	c.Assert(store.DeletePendingSelfChange(txID), IsNil)

	stillPending, err := store.GetPendingSelfChange(txID)
	c.Assert(err, IsNil)
	c.Assert(len(stillPending), Equals, 0)

	all, err := store.GetSelfUtxos()
	c.Assert(err, IsNil)
	c.Assert(all, HasLen, 1)
	c.Assert(all[0].Height, Equals, int64(55))

	c.Assert(store.DeleteSelfUtxo("FEEDFACE:0"), IsNil)
	all, err = store.GetSelfUtxos()
	c.Assert(err, IsNil)
	c.Assert(all, HasLen, 0)

	c.Assert(db.Close(), IsNil)
}

func (s *BitcoinTemporalStorageTestSuite) TestTxBlockStorage(c *C) {
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	defer db.Close()
	store, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	block, err := store.GetTxBlock("aa")
	c.Assert(err, IsNil)
	c.Check(block, IsNil)

	c.Assert(store.SaveTxBlock("AA", TxBlock{Height: 10, BlockHash: "h10"}), IsNil)
	c.Assert(store.SaveTxBlock("bb", TxBlock{Height: 12, BlockHash: "h12"}), IsNil)
	block, err = store.GetTxBlock("aa")
	c.Assert(err, IsNil)
	c.Check(block, DeepEquals, &TxBlock{Height: 10, BlockHash: "h10"})
	// found again higher: the last block is kept
	c.Assert(store.SaveTxBlock("aa", TxBlock{Height: 11, BlockHash: "h11"}), IsNil)
	block, err = store.GetTxBlock("aa")
	c.Assert(err, IsNil)
	c.Check(block, DeepEquals, &TxBlock{Height: 11, BlockHash: "h11"})

	// a corrupt entry reads as none, and is pruned
	c.Assert(db.Put([]byte(PrefixTxBlock+"cc"), []byte("{"), nil), IsNil)
	block, err = store.GetTxBlock("cc")
	c.Assert(err, IsNil)
	c.Check(block, IsNil)

	c.Assert(store.PruneTxBlocksBeforeHeight(11), IsNil)
	for _, txid := range []string{"aa", "cc"} {
		block, err = store.GetTxBlock(txid)
		c.Assert(err, IsNil)
		c.Check(block, IsNil, Commentf("%s", txid))
	}
	block, err = store.GetTxBlock("bb")
	c.Assert(err, IsNil)
	c.Check(block, DeepEquals, &TxBlock{Height: 12, BlockHash: "h12"})

	c.Assert(store.DeleteTxBlock("bb"), IsNil)
	block, err = store.GetTxBlock("bb")
	c.Assert(err, IsNil)
	c.Check(block, IsNil)
}

func (s *BitcoinTemporalStorageTestSuite) TestTxBlockPrunedByRecordedAt(c *C) {
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	defer db.Close()
	store, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	// a block found below the scanner height is kept as long as a record of
	// that height
	rebuilt := TxBlock{Height: 10, BlockHash: "h10", RecordedAt: 30}
	c.Assert(store.SaveTxBlock("aa", rebuilt), IsNil)
	c.Assert(store.SaveTxBlock("bb", TxBlock{Height: 10, BlockHash: "h10"}), IsNil)
	c.Assert(store.PruneTxBlocksBeforeHeight(29), IsNil)
	block, err := store.GetTxBlock("aa")
	c.Assert(err, IsNil)
	c.Check(block, DeepEquals, &rebuilt)
	block, err = store.GetTxBlock("bb")
	c.Assert(err, IsNil)
	c.Check(block, IsNil)
	c.Assert(store.PruneTxBlocksBeforeHeight(30), IsNil)
	block, err = store.GetTxBlock("aa")
	c.Assert(err, IsNil)
	c.Check(block, IsNil)
}

func (s *BitcoinTemporalStorageTestSuite) TestTrackObservedTxs(c *C) {
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	defer db.Close()
	store, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)

	added, err := store.TrackObservedTx("before", 9)
	c.Assert(err, IsNil)
	c.Assert(added, Equals, true)

	block := &TxBlock{Height: 10, BlockHash: "hash10"}
	tracked, err := store.TrackObservedTxs(
		ObservedTx{TxID: "before", Height: 10, Block: block},
		ObservedTx{TxID: "new", Height: 10, Block: block},
		ObservedTx{TxID: "new", Height: 10, Block: block},
		ObservedTx{TxID: "other", Height: 11},
	)
	c.Assert(err, IsNil)
	c.Check(tracked, DeepEquals, []ObservedTx{{TxID: "new", Height: 10, Block: block}, {TxID: "other", Height: 11}})
	for _, txID := range []string{"before", "new", "other"} {
		observed, checkErr := store.IsObservedTx(txID)
		c.Assert(checkErr, IsNil)
		c.Check(observed, Equals, true, Commentf("%s", txID))
	}
	// the block is saved for a tx tracked before too
	for _, txID := range []string{"before", "new"} {
		got, getErr := store.GetTxBlock(txID)
		c.Assert(getErr, IsNil)
		c.Check(got, DeepEquals, block, Commentf("%s", txID))
	}
	got, err := store.GetTxBlock("other")
	c.Assert(err, IsNil)
	c.Check(got, IsNil)

	// pruned at the height it is tracked at
	c.Assert(store.PruneObservedTxBeforeHeight(10), IsNil)
	observed, err := store.IsObservedTx("new")
	c.Assert(err, IsNil)
	c.Check(observed, Equals, false)
	observed, err = store.IsObservedTx("other")
	c.Assert(err, IsNil)
	c.Check(observed, Equals, true)
}

// A failed write tracks none of the txs.
func (s *BitcoinTemporalStorageTestSuite) TestTrackObservedTxsWriteFails(c *C) {
	disk := utxotest.NewFailingStorage()
	db, err := disk.OpenDB()
	c.Assert(err, IsNil)
	store, err := NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)
	disk.Fail.Store(true)
	tracked, err := store.TrackObservedTxs(ObservedTx{TxID: "a", Height: 1}, ObservedTx{TxID: "b", Height: 1, Block: &TxBlock{Height: 1, BlockHash: "h"}})
	c.Assert(err, NotNil)
	c.Check(tracked, IsNil)

	db, err = disk.OpenDB()
	c.Assert(err, IsNil)
	defer func() { c.Check(disk.CloseDB(), IsNil) }()
	store, err = NewTemporalStorage(db, 0)
	c.Assert(err, IsNil)
	for _, txID := range []string{"a", "b"} {
		observed, err := store.IsObservedTx(txID)
		c.Assert(err, IsNil)
		c.Check(observed, Equals, false)
		got, err := store.GetTxBlock(txID)
		c.Assert(err, IsNil)
		c.Check(got, IsNil)
	}
}
