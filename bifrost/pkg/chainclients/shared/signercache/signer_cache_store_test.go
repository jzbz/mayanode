package signercache

import (
	"testing"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	. "gopkg.in/check.v1"
)

func TestPackage(t *testing.T) { TestingT(t) }

type CacheStoreTestSuite struct{}

var _ = Suite(&CacheStoreTestSuite{})

func newTestStore(c *C) (*CacheStore, *leveldb.DB) {
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	return NewCacheStore(db), db
}

// TestGetTransactionHash_NotFound verifies that GetTransactionHash returns ("", nil)
// when no reverse mapping exists, so shouldClearStaleCache can clear the stale entry.
// This covers the case where signed-v6- was written but rev-map-v6- was never written
// (e.g. crash between writes, or signed by an older bifrost without the reverse map).
func (s *CacheStoreTestSuite) TestGetTransactionHash_NotFound(c *C) {
	store, db := newTestStore(c)
	defer db.Close()

	// signed-v6- key is set (HasSigned = true) but rev-map-v6- key is absent.
	err := db.Put([]byte(store.getSignedKey("cacheHash123")), []byte{1}, nil)
	c.Assert(err, IsNil)
	c.Assert(store.HasSigned("cacheHash123"), Equals, true)

	// GetTransactionHash should return ("", nil), not ("", ErrNotFound).
	txHash, err := store.GetTransactionHash("cacheHash123")
	c.Assert(err, IsNil)
	c.Assert(txHash, Equals, "")
}

// TestGetTransactionHash_WithMapping verifies the normal path where both keys exist.
func (s *CacheStoreTestSuite) TestGetTransactionHash_WithMapping(c *C) {
	store, db := newTestStore(c)
	defer db.Close()

	err := store.SetTransactionHashMap("cacheHash456", "onChainTxABC")
	c.Assert(err, IsNil)

	txHash, err := store.GetTransactionHash("cacheHash456")
	c.Assert(err, IsNil)
	c.Assert(txHash, Equals, "onChainTxABC")
}

func TestSignedExpiryRestartAndReplacement(t *testing.T) {
	path := t.TempDir()
	db, err := leveldb.OpenFile(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	store := NewCacheStore(db)
	if err = store.SetSignedWithExpiry("outbound", "vault", "original", 135); err != nil {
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
	store = NewCacheStore(db)
	expiry, err := store.GetSignedExpiry("outbound")
	id, idErr := store.GetTransactionHash("outbound")
	if err != nil || idErr != nil || expiry == nil || *expiry != 135 || id != "original" || !store.HasSigned("outbound") {
		t.Fatal("lost durable payment evidence")
	}
	if err = store.SetSignedWithExpiry("outbound", "vault", "replacement", 235); err != nil {
		t.Fatal(err)
	}
	if err = store.ClearSignedTransaction("outbound", "original"); err != nil {
		t.Fatal(err)
	}
	if !store.HasSigned("outbound") {
		t.Fatal("stale cleanup cleared replacement")
	}
	if err = store.ClearSignedTransaction("outbound", "replacement"); err != nil {
		t.Fatal(err)
	}
	expiry, err = store.GetSignedExpiry("outbound")
	if store.HasSigned("outbound") || expiry != nil || err != nil {
		t.Fatal("expired entry remains")
	}
	if err = store.SetSigned("legacy", "vault", "legacy-tx"); err != nil {
		t.Fatal(err)
	}
	expiry, err = store.GetSignedExpiry("legacy")
	if err != nil || expiry != nil || !store.HasSigned("legacy") {
		t.Fatal("legacy entry changed")
	}
}
