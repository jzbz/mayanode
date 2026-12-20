package signercache

import (
	"errors"
	"time"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

type SignTxCheckSuite struct{}

var _ = Suite(&SignTxCheckSuite{})

func newTestManager(c *C) (*CacheManager, *CacheStore, *leveldb.DB) {
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	c.Assert(err, IsNil)
	cm, err := NewSignerCacheManager(db)
	c.Assert(err, IsNil)
	store, ok := cm.storageAccessor.(*CacheStore)
	c.Assert(ok, Equals, true)
	return cm, store, db
}

// setExpired writes an entry whose TTL has already passed.
func setExpired(c *C, store *CacheStore, hash, txID string) {
	past := time.Now().Add(-time.Minute).UnixMilli()
	c.Assert(store.SetSignedWithTTL(hash, "vault", txID, past), IsNil)
}

type verifyRecorder struct {
	result LookupResult
	calls  []string
}

func (v *verifyRecorder) verify(txID string) LookupResult {
	v.calls = append(v.calls, txID)
	return v.result
}

func gate(open bool, calls *int) GateFunc {
	return func() bool {
		*calls++
		return open
	}
}

func (s *SignTxCheckSuite) TestNoEntrySigns(c *C) {
	cm, _, db := newTestManager(c)
	defer db.Close()
	gateCalls := 0
	v := &verifyRecorder{result: LookupFound}
	check := cm.SignTxCacheCheck("outbound", gate(true, &gateCalls), v.verify)
	c.Assert(check.SkipSign, Equals, false)
	c.Assert(check.Phase, Equals, PhaseNoEntry)
	c.Assert(gateCalls, Equals, 0)
	c.Assert(v.calls, HasLen, 0)
}

func (s *SignTxCheckSuite) TestFreshEntrySkipsWithoutGate(c *C) {
	cm, _, db := newTestManager(c)
	defer db.Close()
	c.Assert(cm.SetSignedWithTTL("outbound", "vault", "tx1", time.Hour), IsNil)
	gateCalls := 0
	v := &verifyRecorder{result: LookupNotFound}
	check := cm.SignTxCacheCheck("outbound", gate(true, &gateCalls), v.verify)
	c.Assert(check.SkipSign, Equals, true)
	c.Assert(check.Phase, Equals, PhaseFresh)
	c.Assert(gateCalls, Equals, 0)
	c.Assert(v.calls, HasLen, 0)
	c.Assert(cm.HasSigned("outbound"), Equals, true)

	// SetSignedWithTTL also records the reverse map and the vault's latest tx
	txID, err := cm.GetTransactionHash("outbound")
	c.Assert(err, IsNil)
	c.Assert(txID, Equals, "tx1")
	latest, err := cm.GetLatestRecordedTx("vault")
	c.Assert(err, IsNil)
	c.Assert(latest, Equals, "tx1")
}

// Entries written without a TTL (legacy SetSigned, ZEC height expiry) never expire.
func (s *SignTxCheckSuite) TestEntriesWithoutTTLNeverExpire(c *C) {
	cm, _, db := newTestManager(c)
	defer db.Close()
	c.Assert(cm.SetSigned("legacy", "vault", "tx1"), IsNil)
	c.Assert(cm.SetSignedWithExpiry("zec", "vault", "tx2", 1), IsNil)
	gateCalls := 0
	v := &verifyRecorder{result: LookupNotFound}
	for _, hash := range []string{"legacy", "zec"} {
		check := cm.SignTxCacheCheck(hash, gate(true, &gateCalls), v.verify)
		c.Assert(check.SkipSign, Equals, true, Commentf(hash))
		c.Assert(check.Phase, Equals, PhaseFresh, Commentf(hash))
	}
	c.Assert(gateCalls, Equals, 0)
	c.Assert(v.calls, HasLen, 0)
}

func (s *SignTxCheckSuite) TestExpiredGateClosedSkips(c *C) {
	cm, store, db := newTestManager(c)
	defer db.Close()
	setExpired(c, store, "outbound", "tx1")
	v := &verifyRecorder{result: LookupNotFound}

	check := cm.SignTxCacheCheck("outbound", nil, v.verify)
	c.Assert(check.SkipSign, Equals, true)
	c.Assert(check.Phase, Equals, PhaseExpiredGateOff)

	gateCalls := 0
	check = cm.SignTxCacheCheck("outbound", gate(false, &gateCalls), v.verify)
	c.Assert(check.SkipSign, Equals, true)
	c.Assert(check.Phase, Equals, PhaseExpiredGateOff)
	c.Assert(gateCalls, Equals, 1)
	c.Assert(v.calls, HasLen, 0)
	c.Assert(cm.HasSigned("outbound"), Equals, true)
}

func (s *SignTxCheckSuite) TestExpiredWithoutTxIDSkips(c *C) {
	cm, store, db := newTestManager(c)
	defer db.Close()
	setExpired(c, store, "outbound", "tx1")
	// drop the reverse map, as for an entry from an older bifrost
	c.Assert(db.Delete([]byte(store.getReverseMapKey("outbound")), nil), IsNil)
	gateCalls := 0
	v := &verifyRecorder{result: LookupNotFound}
	check := cm.SignTxCacheCheck("outbound", gate(true, &gateCalls), v.verify)
	c.Assert(check.SkipSign, Equals, true)
	c.Assert(check.Phase, Equals, PhaseExpiredNoTxID)
	c.Assert(v.calls, HasLen, 0)
	c.Assert(cm.HasSigned("outbound"), Equals, true)
}

func (s *SignTxCheckSuite) TestExpiredFoundOrAmbiguousSkips(c *C) {
	for _, tc := range []struct {
		result LookupResult
		phase  CacheCheckPhase
	}{
		{LookupFound, PhaseVerifiedFound},
		{LookupAmbiguous, PhaseVerifiedAmbiguous},
	} {
		cm, store, db := newTestManager(c)
		setExpired(c, store, "outbound", "tx1")
		gateCalls := 0
		v := &verifyRecorder{result: tc.result}
		check := cm.SignTxCacheCheck("outbound", gate(true, &gateCalls), v.verify)
		c.Assert(check.SkipSign, Equals, true)
		c.Assert(check.Phase, Equals, tc.phase)
		c.Assert(check.TxID, Equals, "tx1")
		c.Assert(v.calls, DeepEquals, []string{"tx1"})
		c.Assert(cm.HasSigned("outbound"), Equals, true)
		c.Assert(db.Close(), IsNil)
	}
}

// A definitive absence lets SignTx sign but leaves the expired entry in place,
// so a retry after a failed keysign re-reads the gate and the chain.
func (s *SignTxCheckSuite) TestExpiredNotFoundSignsAndKeepsEntry(c *C) {
	cm, store, db := newTestManager(c)
	defer db.Close()
	setExpired(c, store, "outbound", "tx1")
	gateCalls := 0
	v := &verifyRecorder{result: LookupNotFound}
	check := cm.SignTxCacheCheck("outbound", gate(true, &gateCalls), v.verify)
	c.Assert(check.SkipSign, Equals, false)
	c.Assert(check.Phase, Equals, PhaseVerifiedAbsent)
	c.Assert(check.TxID, Equals, "tx1")
	c.Assert(check.Noteworthy(), Equals, true)
	signed, expired := cm.HasSignedWithTTL("outbound")
	c.Assert(signed, Equals, true)
	c.Assert(expired, Equals, true)
	txID, err := cm.GetTransactionHash("outbound")
	c.Assert(err, IsNil)
	c.Assert(txID, Equals, "tx1")

	// keysign failed; the retry finds the gate closed and skips
	check = cm.SignTxCacheCheck("outbound", gate(false, &gateCalls), v.verify)
	c.Assert(check.SkipSign, Equals, true)
	c.Assert(check.Phase, Equals, PhaseExpiredGateOff)

	// the original broadcast reappeared; the next retry skips
	v.result = LookupFound
	check = cm.SignTxCacheCheck("outbound", gate(true, &gateCalls), v.verify)
	c.Assert(check.SkipSign, Equals, true)
	c.Assert(check.Phase, Equals, PhaseVerifiedFound)
	c.Assert(v.calls, DeepEquals, []string{"tx1", "tx1"})
	c.Assert(gateCalls, Equals, 3)
}

// The re-signed broadcast replaces the expired entry and its stale tx map, so
// a later RemoveSigned of the old tx cannot clear the new entry.
func (s *SignTxCheckSuite) TestReSignReplacesStaleTxMap(c *C) {
	cm, store, db := newTestManager(c)
	defer db.Close()
	setExpired(c, store, "outbound", "tx1")
	c.Assert(cm.SetSignedWithTTL("outbound", "vault", "tx2", time.Hour), IsNil)
	ok, err := db.Has([]byte(store.getMapKey("tx1")), nil)
	c.Assert(err, IsNil)
	c.Assert(ok, Equals, false)
	gateCalls := 0
	v := &verifyRecorder{result: LookupNotFound}
	check := cm.SignTxCacheCheck("outbound", gate(true, &gateCalls), v.verify)
	c.Assert(check.Phase, Equals, PhaseFresh)

	cm.RemoveSigned("tx1")
	c.Assert(cm.HasSigned("outbound"), Equals, true)
	txID, err := cm.GetTransactionHash("outbound")
	c.Assert(err, IsNil)
	c.Assert(txID, Equals, "tx2")

	// the same tx id written again keeps its map
	c.Assert(cm.SetSignedWithTTL("outbound", "vault", "tx2", time.Hour), IsNil)
	cm.RemoveSigned("tx2")
	c.Assert(cm.HasSigned("outbound"), Equals, false)
}

// The node's own observation of its broadcast (SetSigned with the recorded tx
// id) keeps the TTL, so the entry still expires and can be re-checked after a
// restart. Observing a different tx makes the entry permanent, and RemoveSigned
// drops the TTL.
func (s *SignTxCheckSuite) TestSetSignedKeepsTTLForRecordedTx(c *C) {
	path := c.MkDir()
	db, err := leveldb.OpenFile(path, nil)
	c.Assert(err, IsNil)
	cm, err := NewSignerCacheManager(db)
	c.Assert(err, IsNil)
	store, ok := cm.storageAccessor.(*CacheStore)
	c.Assert(ok, Equals, true)
	setExpired(c, store, "outbound", "0xAbC1")
	// observers record the id without the 0x prefix and in another case
	c.Assert(cm.SetSigned("outbound", "vault", "abc1"), IsNil)
	signed, expired := cm.HasSignedWithTTL("outbound")
	c.Assert(signed, Equals, true)
	c.Assert(expired, Equals, true)
	c.Assert(db.Close(), IsNil)

	db, err = leveldb.OpenFile(path, nil)
	c.Assert(err, IsNil)
	defer db.Close()
	cm, err = NewSignerCacheManager(db)
	c.Assert(err, IsNil)
	store, ok = cm.storageAccessor.(*CacheStore)
	c.Assert(ok, Equals, true)
	gateCalls := 0
	v := &verifyRecorder{result: LookupNotFound}
	check := cm.SignTxCacheCheck("outbound", gate(true, &gateCalls), v.verify)
	c.Assert(check.SkipSign, Equals, false)
	c.Assert(check.Phase, Equals, PhaseVerifiedAbsent)
	c.Assert(gateCalls, Equals, 1)
	c.Assert(v.calls, DeepEquals, []string{"0xAbC1"})

	// a different tx observed for the same outbound makes the entry permanent
	setExpired(c, store, "other", "tx1")
	c.Assert(cm.SetSigned("other", "vault", "tx2"), IsNil)
	signed, expired = cm.HasSignedWithTTL("other")
	c.Assert(signed, Equals, true)
	c.Assert(expired, Equals, false)
	txID, err := cm.GetTransactionHash("other")
	c.Assert(err, IsNil)
	c.Assert(txID, Equals, "tx2")
	check = cm.SignTxCacheCheck("other", gate(true, &gateCalls), v.verify)
	c.Assert(check.Phase, Equals, PhaseFresh)

	// so does an observation of an entry without a recorded tx id
	setExpired(c, store, "norev", "tx1")
	c.Assert(db.Delete([]byte(store.getReverseMapKey("norev")), nil), IsNil)
	c.Assert(cm.SetSigned("norev", "vault", "tx1"), IsNil)
	signed, expired = cm.HasSignedWithTTL("norev")
	c.Assert(signed, Equals, true)
	c.Assert(expired, Equals, false)

	setExpired(c, store, "removed", "tx3")
	cm.RemoveSigned("tx3")
	signed, expired = cm.HasSignedWithTTL("removed")
	c.Assert(signed, Equals, false)
	c.Assert(expired, Equals, false)
	ok, err = db.Has([]byte(ttlPrefix+"removed"), nil)
	c.Assert(err, IsNil)
	c.Assert(ok, Equals, false)
}

func (s *SignTxCheckSuite) TestMalformedTTLNeverExpires(c *C) {
	cm, store, db := newTestManager(c)
	defer db.Close()
	setExpired(c, store, "outbound", "tx1")
	c.Assert(db.Put([]byte(ttlPrefix+"outbound"), []byte{1, 2, 3}, nil), IsNil)
	signed, expired := cm.HasSignedWithTTL("outbound")
	c.Assert(signed, Equals, true)
	c.Assert(expired, Equals, false)
}

func (s *SignTxCheckSuite) TestResolveTTL(c *C) {
	c.Assert(ResolveTTL(time.Hour), Equals, time.Hour)
	c.Assert(ResolveTTL(0), Equals, DefaultTTL)
	c.Assert(ResolveTTL(-time.Second), Equals, DefaultTTL)
}

func (s *SignTxCheckSuite) TestUTXOPresence(c *C) {
	someErr := errors.New("connection refused")
	for _, tc := range []struct {
		name          string
		err           error
		notFound      bool
		confirmations uint64
		blockHash     string
		want          LookupResult
	}{
		{"confirmed", nil, false, 6, "block", LookupFound},
		{"mempool", nil, false, 0, "", LookupFound},
		{"orphaned block", nil, false, 0, "orphan", LookupNotFound},
		{"not found", someErr, true, 0, "", LookupNotFound},
		{"rpc error", someErr, false, 0, "", LookupAmbiguous},
	} {
		c.Check(UTXOPresence(tc.err, tc.notFound, tc.confirmations, tc.blockHash), Equals, tc.want, Commentf(tc.name))
	}
}

type fakeMimirReader struct {
	value int64
	err   error
	keys  []string
}

func (f *fakeMimirReader) GetMimirWithRef(template, ref string) (int64, error) {
	f.keys = append(f.keys, template+"|"+ref)
	return f.value, f.err
}

func (s *SignTxCheckSuite) TestSkipSignerCacheGate(c *C) {
	reader := &fakeMimirReader{value: 1}
	c.Assert(SkipSignerCacheGate(reader, common.BTCChain)(), Equals, true)
	c.Assert(reader.keys, DeepEquals, []string{"SkipSignerCache%s|BTC"})

	for _, r := range []*fakeMimirReader{{value: 0}, {value: -1}, {value: 1, err: errors.New("down")}} {
		c.Assert(SkipSignerCacheGate(r, common.ETHChain)(), Equals, false)
	}
	c.Assert(SkipSignerCacheGate(nil, common.ETHChain)(), Equals, false)
}

func (s *SignTxCheckSuite) TestPhaseStrings(c *C) {
	for p := PhaseNoEntry; p <= PhaseVerifiedAbsent; p++ {
		c.Assert(p.String(), Not(Equals), "unknown phase")
	}
	c.Assert(CacheCheckPhase(999).String(), Equals, "unknown phase")
}
