// Package utxotest holds test helpers of the UTXO chain clients.
package utxotest

import (
	"errors"
	"sync/atomic"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"
)

// ErrDiskFull is the error of a write to a FailingStorage while it fails.
var ErrDiskFull = errors.New("no space left on device")

// FailingStorage is an in-memory leveldb storage whose writes fail while Fail
// is set, as on a full disk. A database whose write failed keeps failing (the
// leveldb journal error sticks), so open it again (OpenDB), as a restart does.
type FailingStorage struct {
	storage.Storage
	Fail atomic.Bool
	db   *leveldb.DB
}

// NewFailingStorage returns an empty FailingStorage.
func NewFailingStorage() *FailingStorage {
	return &FailingStorage{Storage: storage.NewMemStorage()}
}

// Create wraps the writers leveldb creates, so their writes fail while Fail is
// set.
func (s *FailingStorage) Create(fd storage.FileDesc) (storage.Writer, error) {
	w, err := s.Storage.Create(fd)
	if err != nil {
		return nil, err
	}
	return &failingWriter{Writer: w, fail: &s.Fail}, nil
}

// OpenDB opens the database on the storage with writes succeeding again, after
// closing the one opened before, as a restart does.
func (s *FailingStorage) OpenDB() (*leveldb.DB, error) {
	s.Fail.Store(false)
	if s.db != nil {
		_ = s.db.Close() // may report the failed write
	}
	db, err := leveldb.Open(s, nil)
	if err != nil {
		return nil, err
	}
	s.db = db
	return db, nil
}

// CloseDB closes the database last opened.
func (s *FailingStorage) CloseDB() error {
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

type failingWriter struct {
	storage.Writer
	fail *atomic.Bool
}

func (w *failingWriter) Write(p []byte) (int, error) {
	if w.fail.Load() {
		return 0, ErrDiskFull
	}
	return w.Writer.Write(p)
}

func (w *failingWriter) Sync() error {
	if w.fail.Load() {
		return ErrDiskFull
	}
	return w.Writer.Sync()
}
