package observer

import (
	"errors"
	"sync/atomic"
	"time"

	"github.com/blang/semver"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
)

// A scanner moves its cursor only once the deck holding its report is saved:
// the ack comes after the save, and the ack channel is not kept in the deck.
func (s *ObserverActivationSuite) TestProcessTxInsAcksAfterDeckSaved(c *C) {
	o := newActivationObserver(c, &activationBridge{version: semver.MustParse("1.136.0")}, common.BTCChain)
	o.globalTxsQueue = make(chan types.TxIn)
	o.stopChan = make(chan struct{})
	defer close(o.stopChan)
	go o.processTxIns()

	saved := make(chan error, 1)
	txIn := deckFor(common.BTCChain)
	txIn.OnDeckSaved = saved
	o.globalTxsQueue <- txIn
	select {
	case err := <-saved:
		c.Assert(err, IsNil)
	case <-time.After(5 * time.Second):
		c.Fatal("deck save not acked")
	}

	stored, err := o.storage.GetOnDeckTxs()
	c.Assert(err, IsNil)
	c.Assert(stored, HasLen, 1)
	c.Check(stored[0].TxArray, HasLen, 1)
	o.lock.Lock()
	defer o.lock.Unlock()
	c.Assert(o.onDeck, HasLen, 1)
	c.Check(o.onDeck[0].OnDeckSaved, IsNil)
}

// syncStorage is an in-memory leveldb storage that counts the syncs of the
// journal (the write-ahead log) and can fail them, as a full disk does.
type syncStorage struct {
	storage.Storage
	syncs   atomic.Int32
	syncErr atomic.Bool
}

func (s *syncStorage) Create(fd storage.FileDesc) (storage.Writer, error) {
	w, err := s.Storage.Create(fd)
	if err != nil || fd.Type != storage.TypeJournal {
		return w, err
	}
	return &syncWriter{Writer: w, s: s}, nil
}

type syncWriter struct {
	storage.Writer
	s *syncStorage
}

func (w *syncWriter) Sync() error {
	if w.s.syncErr.Load() {
		return errors.New("journal sync failed")
	}
	w.s.syncs.Add(1)
	return w.Writer.Sync()
}

func newSyncObserver(c *C) (*Observer, *syncStorage) {
	o := newActivationObserver(c, &activationBridge{version: semver.MustParse("1.136.0")}, common.BTCChain, common.SOLChain)
	stor := &syncStorage{Storage: storage.NewMemStorage()}
	ldb, err := leveldb.Open(stor, nil)
	c.Assert(err, IsNil)
	c.Assert(o.storage.Close(), IsNil)
	o.storage = &ObserverStorage{db: ldb}
	o.globalTxsQueue = make(chan types.TxIn)
	o.stopChan = make(chan struct{})
	go o.processTxIns()
	return o, stor
}

func waitAck(c *C, saved chan error) error {
	select {
	case err := <-saved:
		return err
	case <-time.After(5 * time.Second):
		c.Fatal("deck save not acked")
		return nil
	}
}

// A scanner moves its cursor (synced to its own store) once the deck save is
// acked, so the acked save must be synced as well: otherwise a machine crash
// can keep the cursor and lose the deck. Reports without an ack (every other
// chain) keep the unsynced write.
func (s *ObserverActivationSuite) TestProcessTxInsSyncsAckedDeck(c *C) {
	o, stor := newSyncObserver(c)
	defer close(o.stopChan)
	base := stor.syncs.Load()

	o.globalTxsQueue <- deckFor(common.BTCChain)
	// the next receive waits for the previous deck save
	saved := make(chan error, 1)
	txIn := deckFor(common.SOLChain)
	txIn.OnDeckSaved = saved
	o.globalTxsQueue <- txIn
	c.Assert(waitAck(c, saved), IsNil)
	c.Check(stor.syncs.Load(), Equals, base+1, Commentf("only the acked deck save is synced"))

	stored, err := o.storage.GetOnDeckTxs()
	c.Assert(err, IsNil)
	c.Check(stored, HasLen, 2)
}

// A failed sync is acked as a failed save, so the scanner keeps its cursor.
func (s *ObserverActivationSuite) TestProcessTxInsAcksSyncError(c *C) {
	o, stor := newSyncObserver(c)
	defer close(o.stopChan)
	stor.syncErr.Store(true)

	saved := make(chan error, 1)
	txIn := deckFor(common.SOLChain)
	txIn.OnDeckSaved = saved
	o.globalTxsQueue <- txIn
	c.Assert(waitAck(c, saved), NotNil)
}
