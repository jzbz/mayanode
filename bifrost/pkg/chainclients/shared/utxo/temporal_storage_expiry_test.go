package utxo

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"

	"github.com/rs/zerolog"
	"github.com/syndtr/goleveldb/leveldb"
)

func openExpiryTestStorage(t *testing.T, path string) (*TemporalStorage, *leveldb.DB) {
	t.Helper()
	db, err := leveldb.OpenFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewTemporalStorage(db, 0)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	return store, db
}

func requirePending(t *testing.T, store *TemporalStorage, txID, utxo string, want bool) {
	t.Helper()
	height, keys, err := store.FindPendingTxHeight(txID)
	if err != nil || (len(keys) != 0) != want || (height != 0) != want {
		t.Fatalf("reservation %s: height=%d keys=%v err=%v want=%v", txID, height, keys, err, want)
	}
	got, err := store.IsUtxoPending(utxo)
	if err != nil || got != want {
		t.Fatalf("reverse index %s: pending=%v err=%v want=%v", utxo, got, err, want)
	}
}

// Seed the persisted schema from before expiry tracking, without a public writer
// that could accidentally create new reservations with unknown expiry.
func saveLegacyPendingFixture(t *testing.T, store *TemporalStorage, height int64) {
	t.Helper()
	batch := new(leveldb.Batch)
	batch.Put([]byte(store.getPendingTxKey("legacy")), []byte(fmt.Sprintf(`{"height":%d,"utxo_keys":["aabb:0"]}`, height)))
	batch.Put([]byte(store.getPendingUtxoKey("aabb:0")), []byte("legacy"))
	if err := store.db.Write(batch, nil); err != nil {
		t.Fatal(err)
	}
}

func TestPendingExplicitExpirySurvivesRestart(t *testing.T) {
	path := t.TempDir()
	store, db := openExpiryTestStorage(t, path)
	saveLegacyPendingFixture(t, store, 1)
	for _, tc := range []struct {
		id, utxo string
		expiry   uint32
	}{
		{"zero", "aabb:1", 0},
		{"finite", "aabb:2", 100},
		{"later", "aabb:3", math.MaxUint32},
	} {
		if err := store.SavePendingTxUtxos(tc.id, []string{tc.utxo}, 1, tc.expiry); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, db = openExpiryTestStorage(t, path)
	defer db.Close()
	legacy, err := store.loadPendingTx("legacy")
	if err != nil || legacy == nil || legacy.ExpiryHeight != nil {
		t.Fatalf("legacy schema not preserved: %#v, %v", legacy, err)
	}
	zero, err := store.loadPendingTx("zero")
	if err != nil || zero == nil || zero.ExpiryHeight == nil || *zero.ExpiryHeight != 0 {
		t.Fatalf("known zero expiry not preserved: %#v, %v", zero, err)
	}
	if err := store.PrunePendingTxUtxos(99); err != nil {
		t.Fatal(err)
	}
	requirePending(t, store, "finite", "aabb:2", true)
	if err := store.PrunePendingTxUtxos(100); err != nil {
		t.Fatal(err)
	}
	requirePending(t, store, "finite", "aabb:2", false)
	if err := store.PrunePendingTxUtxos(math.MaxInt64); err != nil {
		t.Fatal(err)
	}
	requirePending(t, store, "later", "aabb:3", false)
	requirePending(t, store, "legacy", "aabb:0", true)
	requirePending(t, store, "zero", "aabb:1", true)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, db = openExpiryTestStorage(t, path)
	defer db.Close()
	requirePending(t, store, "finite", "aabb:2", false)
	requirePending(t, store, "legacy", "aabb:0", true)
}

func TestPendingExplicitExpiryOwnershipAndRefresh(t *testing.T) {
	store, db := openExpiryTestStorage(t, t.TempDir())
	defer db.Close()
	if err := store.SavePendingTxUtxos("OLD", []string{"aabb:0"}, 60, 100); err != nil {
		t.Fatal(err)
	}
	// Refreshing the same normalized reservation is allowed.
	if err := store.SavePendingTxUtxos("old", []string{"AABB:0", "aabb:0"}, 60, 100); err != nil {
		t.Fatal(err)
	}
	if err := store.PrunePendingTxUtxos(100); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePendingTxUtxos("new", []string{"aabb:0"}, 100, 140); err != nil {
		t.Fatal(err)
	}
	// A late checkpoint restoration cannot steal the replacement's inputs;
	// even unrelated inputs in the failed request remain unreserved.
	if err := store.SavePendingTxUtxos("old", []string{"aabb:1", "aabb:0"}, 60, 100); err == nil {
		t.Fatal("restored checkpoint stole another reservation")
	}
	requirePending(t, store, "new", "aabb:0", true)
	requirePending(t, store, "old", "aabb:1", false)
	owner, err := db.Get([]byte(store.getPendingUtxoKey("aabb:0")), nil)
	if err != nil || string(owner) != "new" {
		t.Fatalf("ownership changed: %s %v", owner, err)
	}
	committed, height, err := store.CommitPendingTxSpends("new")
	if err != nil || len(committed) != 1 || height != 100 {
		t.Fatalf("commit: inputs=%v height=%d err=%v", committed, height, err)
	}
	requirePending(t, store, "new", "aabb:0", false)
	spent, err := db.Get([]byte(store.getSpentUtxoKey("aabb:0")), nil)
	if err != nil {
		t.Fatal(err)
	}
	var record spentUtxoRecord
	if err = json.Unmarshal(spent, &record); err != nil || record.Height != 100 {
		t.Fatalf("commit changed original reservation height: %#v %v", record, err)
	}
}

func TestPendingExplicitExpiryConcurrentOwners(t *testing.T) {
	store, db := openExpiryTestStorage(t, t.TempDir())
	defer db.Close()
	start := make(chan struct{})
	results := make(chan error, 16)
	var wg sync.WaitGroup
	for index := 0; index < 16; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			results <- store.SavePendingTxUtxos(fmt.Sprintf("owner-%d", index), []string{"deadbeef:0"}, 60, 100)
		}(index)
	}
	close(start)
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent owners accepted: %d", successes)
	}
	count := 0
	err := store.ForEachPendingTx(func(txID string, height int64, utxos []string) error {
		count++
		owner, err := db.Get([]byte(store.getPendingUtxoKey(utxos[0])), nil)
		if err != nil || string(owner) != txID {
			return fmt.Errorf("forward/reverse ownership mismatch: %s %s %v", txID, owner, err)
		}
		return nil
	})
	if err != nil || count != 1 {
		t.Fatalf("persisted owners: count=%d err=%v", count, err)
	}
}

func TestPendingExplicitExpiryFailuresPreserveState(t *testing.T) {
	path := t.TempDir()
	store, db := openExpiryTestStorage(t, path)
	if err := store.SavePendingTxUtxos("a-good", []string{"aabb:0"}, 60, 100); err != nil {
		t.Fatal(err)
	}
	if err := db.Put([]byte(store.getPendingTxKey("z-malformed")), []byte("{"), nil); err != nil {
		t.Fatal(err)
	}
	// A failed scan must not partially delete its preceding valid reservation.
	if err := store.PrunePendingTxUtxos(100); err == nil {
		t.Fatal("malformed persisted reservation was ignored")
	}
	requirePending(t, store, "a-good", "aabb:0", true)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePendingTxUtxos("failed", []string{"aabb:1"}, 60, 100); err == nil {
		t.Fatal("closed database save succeeded")
	}
	if err := store.PrunePendingTxUtxos(100); err == nil {
		t.Fatal("closed database prune succeeded")
	}
	store, db = openExpiryTestStorage(t, path)
	defer db.Close()
	requirePending(t, store, "a-good", "aabb:0", true)
	requirePending(t, store, "failed", "aabb:1", false)
	if err := store.SavePendingTxUtxos("", []string{"aabb:1"}, 60, 100); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty reservation accepted: %v", err)
	}
}

func TestPendingDiagnosticsSkipDisabledStorageScan(t *testing.T) {
	previous := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	defer zerolog.SetGlobalLevel(previous)
	// A nil DB is deliberate: disabled diagnostics must perform no storage I/O.
	store := &TemporalStorage{}
	store.logPendingState("disabled")
}

func TestSpentExplicitExpirySurvivesCommitAndRestart(t *testing.T) {
	path := t.TempDir()
	store, db := openExpiryTestStorage(t, path)
	saveLegacyPendingFixture(t, store, 60)
	if err := store.SavePendingTxUtxos("zero", []string{"aabb:1"}, 60, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePendingTxUtxos("finite", []string{"aabb:2"}, 60, 100); err != nil {
		t.Fatal(err)
	}
	for index, id := range []string{"legacy", "zero", "finite"} {
		keys, height, err := store.CommitPendingTxSpends(id)
		if err != nil || height != 60 || len(keys) != 1 {
			t.Fatalf("commit %s: keys=%v height=%d err=%v", id, keys, height, err)
		}
		requirePending(t, store, id, fmt.Sprintf("aabb:%d", index), false)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, db = openExpiryTestStorage(t, path)
	defer db.Close()
	for index := 0; index < 3; index++ {
		body, err := db.Get([]byte(store.getSpentUtxoKey(fmt.Sprintf("aabb:%d", index))), nil)
		if err != nil {
			t.Fatal(err)
		}
		var record spentUtxoRecord
		if err := json.Unmarshal(body, &record); err != nil || record.Height != 60 || (record.ExpiryHeight == nil) != (index == 0) {
			t.Fatalf("spent expiry or original height lost: %#v err=%v", record, err)
		}
		if index == 1 && *record.ExpiryHeight != 0 || index == 2 && *record.ExpiryHeight != 100 {
			t.Fatalf("spent expiry changed: %#v", record)
		}
	}
	for _, height := range []int64{0, -1, 99, 100, math.MaxInt64} {
		if err := store.PruneExpiredSpentUtxos(height); err != nil {
			t.Fatal(err)
		}
		for index := 0; index < 3; index++ {
			want := index < 2 || height < 100
			spent, err := store.IsUtxoSpent(fmt.Sprintf("aabb:%d", index))
			if err != nil || spent != want {
				t.Fatalf("prune at %d input %d: spent=%v want=%v err=%v", height, index, spent, want, err)
			}
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, db = openExpiryTestStorage(t, path)
	defer db.Close()
	for index := 0; index < 3; index++ {
		spent, err := store.IsUtxoSpent(fmt.Sprintf("aabb:%d", index))
		if err != nil || spent != (index < 2) {
			t.Fatalf("reopened spent %d: %v %v", index, spent, err)
		}
	}
}

func TestSpentExplicitExpiryFailureIsAtomic(t *testing.T) {
	path := t.TempDir()
	store, db := openExpiryTestStorage(t, path)
	if err := store.SavePendingTxUtxos("finite", []string{"aabb:0"}, 60, 100); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CommitPendingTxSpends("finite"); err != nil {
		t.Fatal(err)
	}
	if err := db.Put([]byte(store.getSpentUtxoKey("ffff:0")), []byte("{"), nil); err != nil {
		t.Fatal(err)
	}
	if err := store.PruneExpiredSpentUtxos(100); err == nil {
		t.Fatal("malformed spent record was ignored")
	}
	if spent, err := store.IsUtxoSpent("aabb:0"); err != nil || !spent {
		t.Fatalf("failed prune released input: %v %v", spent, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.PruneExpiredSpentUtxos(100); err == nil {
		t.Fatal("closed database prune succeeded")
	}
	store, db = openExpiryTestStorage(t, path)
	defer db.Close()
	if spent, err := store.IsUtxoSpent("aabb:0"); err != nil || !spent {
		t.Fatalf("failed prune survived restart incorrectly: %v %v", spent, err)
	}
}

func TestExpiryReconciliationSurvivesRestart(t *testing.T) {
	for _, status := range []string{"mined", "unmined", "uncertain"} {
		t.Run(status, func(t *testing.T) {
			path := t.TempDir()
			db, err := leveldb.OpenFile(path, nil)
			if err != nil {
				t.Fatal(err)
			}
			store, _ := NewTemporalStorage(db, 0)
			info := PendingTxInfo{TransactionID: "canonical", VaultKey: "vault"}
			if err = store.SavePendingTxUtxos("pending:outbound", []string{"input:0"}, 100, 135, info); err != nil {
				t.Fatal(err)
			}
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			db, err = leveldb.OpenFile(path, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			store, _ = NewTemporalStorage(db, 0)
			calls := 0
			lookup := func(key string, got PendingTxInfo, expiry uint32) (bool, error) {
				calls++
				if key != "pending:outbound" || got != info || expiry != 135 {
					t.Fatalf("lost identity: %s %+v %d", key, got, expiry)
				}
				if status == "uncertain" {
					return false, errors.New("RPC unavailable")
				}
				return status == "mined", nil
			}
			if err = store.ReconcileExpiredTxs(134, 1000, lookup); err != nil || calls != 0 {
				t.Fatalf("early retirement: %v", err)
			}
			err = store.ReconcileExpiredTxs(135, 1000, lookup)
			if (err != nil) != (status == "uncertain") || calls != 1 {
				t.Fatalf("reconciliation: %v calls=%d", err, calls)
			}
			pending, _ := store.IsUtxoPending("input:0")
			spent, _ := store.IsUtxoSpent("input:0")
			if pending != (status == "uncertain") || spent != (status == "mined") {
				t.Fatalf("pending=%v spent=%v", pending, spent)
			}
			if status == "mined" {
				// Spent records retain the same transaction evidence and require a
				// second reconciliation, independently of pending records.
				if err = store.ReconcileExpiredTxs(135, 1000, lookup); err != nil || calls != 2 {
					t.Fatalf("spent reconciliation: %v", err)
				}
				spent, _ = store.IsUtxoSpent("input:0")
				if spent {
					t.Fatal("reconciled spent marker remains")
				}
			}
		})
	}
}

func TestLegacyReservationAgeAndReplacementIdentity(t *testing.T) {
	db, err := leveldb.OpenFile(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, _ := NewTemporalStorage(db, 0)
	zero := uint32(0)
	finite := uint32(135)
	for _, pending := range []bool{false, true} {
		for _, expiry := range []*uint32{nil, &zero, &finite} {
			var key string
			var body []byte
			if pending {
				key = store.getPendingTxKey("legacy")
				body, _ = json.Marshal(pendingTxRecord{Height: 100, ExpiryHeight: expiry, UtxoKeys: []string{"input:0"}})
			} else {
				key = store.getSpentUtxoKey("input:0")
				body, _ = json.Marshal(spentUtxoRecord{Height: 100, ExpiryHeight: expiry})
			}
			if err = db.Put([]byte(key), body, nil); err != nil {
				t.Fatal(err)
			}
			for _, cutoff := range []int64{100, 101} {
				if err = store.ReconcileExpiredTxs(1000, cutoff, nil); err != nil {
					t.Fatal(err)
				}
				exists, _ := db.Has([]byte(key), nil)
				if exists != (cutoff == 100 || expiry == &finite) {
					t.Fatalf("legacy policy: pending=%v expiry=%v cutoff=%d", pending, expiry, cutoff)
				}
			}
			if err = db.Delete([]byte(key), nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err = store.SavePendingTxUtxos("same-outbound", []string{"new:0"}, 200, 235, PendingTxInfo{TransactionID: "replacement"}); err != nil {
		t.Fatal(err)
	}
	if err = store.DeletePendingTxUtxos("same-outbound", "original"); err != nil {
		t.Fatal(err)
	}
	if _, _, err = store.CommitPendingTxSpends("same-outbound", "original"); err == nil {
		t.Fatal("stale completion committed replacement inputs")
	}
	pending, _ := store.IsUtxoPending("new:0")
	if !pending {
		t.Fatal("stale retirement deleted replacement")
	}
	// The RPC lookup runs outside the database lock. A record replaced while
	// that lookup is in progress must survive the original snapshot's cleanup.
	err = store.ReconcileExpiredTxs(235, 0, func(key string, info PendingTxInfo, expiry uint32) (bool, error) {
		if deleteErr := store.DeletePendingTxUtxos(key); deleteErr != nil {
			return false, deleteErr
		}
		return false, store.SavePendingTxUtxos(key, []string{"next:0"}, 300, 335, PendingTxInfo{TransactionID: "next"})
	})
	if err != nil {
		t.Fatal(err)
	}
	pending, _ = store.IsUtxoPending("next:0")
	if !pending {
		t.Fatal("lookup race deleted a newer reservation")
	}
}
