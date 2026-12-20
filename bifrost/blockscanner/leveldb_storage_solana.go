package blockscanner

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/opt"

	"gitlab.com/mayachain/mayanode/bifrost/db"
	"gitlab.com/mayachain/mayanode/config"
)

// SolanaAccountScanStatus is the per-account cursor of the Solana scanner.
type SolanaAccountScanStatus struct {
	// LastSignature is the newest signature of the account already processed
	// (the getSignaturesForAddress "until" cursor).
	LastSignature string `json:"last_signature"`
	// LastSignatureSlot is the slot of LastSignature. It bounds the recovery
	// scan when the RPC no longer knows LastSignature.
	LastSignatureSlot uint64 `json:"last_signature_slot"`
	// LastSlot is the finalized slot of the last successful scan of the account.
	LastSlot uint64 `json:"last_slot"`
	// PageCheckpoints are the "before" bounds of listings that did not reach
	// LastSignature within the per-pass page budget, oldest last. The scanner
	// lists below the last checkpoint until it reaches LastSignature, processes
	// that window, then pops the checkpoint, so a backlog of any size is worked
	// through oldest first.
	PageCheckpoints []string `json:"page_checkpoints,omitempty"`
}

func accountScanStatusKey(account string) string {
	return fmt.Sprintf("scanstat-v2-%s", account)
}

// LevelDBScannerStorageSolana is a scanner storage backed by level db
type LevelDBScannerStorageSolana struct {
	db *leveldb.DB
}

// NewLevelDBScannerStorageSolana create a new instance of LevelDBScannerStorageSolana
func NewLevelDBScannerStorageSolana(db *leveldb.DB) (*LevelDBScannerStorageSolana, error) {
	if db == nil {
		return nil, errors.New("leveldb is nil")
	}
	return &LevelDBScannerStorageSolana{db: db}, nil
}

// GetScanStatus returns the cursor of an account, or leveldb.ErrNotFound.
// A corrupt value is an error, never a panic or a silently reset cursor.
func (ldbss *LevelDBScannerStorageSolana) GetScanStatus(account string) (SolanaAccountScanStatus, error) {
	buf, err := ldbss.db.Get([]byte(accountScanStatusKey(account)), nil)
	if err != nil {
		return SolanaAccountScanStatus{}, err
	}
	var status SolanaAccountScanStatus
	if err := json.Unmarshal(buf, &status); err != nil {
		return SolanaAccountScanStatus{}, fmt.Errorf("corrupt scan status for %s: %w", account, err)
	}
	return status, nil
}

// SetScanStatus saves the cursor of an account. The write is synchronous so
// a crash never loses a cursor the scanner already moved past.
func (ldbss *LevelDBScannerStorageSolana) SetScanStatus(account string, status SolanaAccountScanStatus) error {
	buf, err := json.Marshal(status)
	if err != nil {
		return err
	}
	return ldbss.db.Put([]byte(accountScanStatusKey(account)), buf, &opt.WriteOptions{Sync: true})
}

// GetScanPos returns the last scanned slot, or leveldb.ErrNotFound.
func (ldbss *LevelDBScannerStorageSolana) GetScanPos() (uint64, error) {
	buf, err := ldbss.db.Get([]byte(ScanPosKey), nil)
	if err != nil {
		return 0, err
	}
	pos, n := binary.Uvarint(buf)
	if n <= 0 {
		return 0, fmt.Errorf("corrupt scan position value (%d bytes)", len(buf))
	}
	return pos, nil
}

// SetScanPos saves the last scanned slot.
func (ldbss *LevelDBScannerStorageSolana) SetScanPos(slot uint64) error {
	buf := make([]byte, binary.MaxVarintLen64)
	n := binary.PutUvarint(buf, slot)
	return ldbss.db.Put([]byte(ScanPosKey), buf[:n], &opt.WriteOptions{Sync: true})
}

func (ldbss *LevelDBScannerStorageSolana) Close() error {
	return ldbss.db.Close()
}

// ScannerStorageSolana is the storage the Solana scanner needs.
type ScannerStorageSolana interface {
	GetScanStatus(account string) (SolanaAccountScanStatus, error)
	SetScanStatus(account string, status SolanaAccountScanStatus) error
	GetScanPos() (uint64, error)
	SetScanPos(slot uint64) error
	GetInternalDb() *leveldb.DB
	io.Closer
}

// BlockScannerStorageSolana is the LevelDB backed ScannerStorageSolana.
type BlockScannerStorageSolana struct {
	*LevelDBScannerStorageSolana
	db *leveldb.DB
}

// NewBlockScannerStorageSolana opens (or creates in memory when the folder is
// empty) the Solana scanner storage.
func NewBlockScannerStorageSolana(levelDbFolder string, opts config.LevelDBOptions) (*BlockScannerStorageSolana, error) {
	ldb, err := db.NewLevelDB(levelDbFolder, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to create level db: %w", err)
	}
	levelDbStorage, err := NewLevelDBScannerStorageSolana(ldb)
	if err != nil {
		return nil, fmt.Errorf("failed to create storage: %w", err)
	}
	return &BlockScannerStorageSolana{
		LevelDBScannerStorageSolana: levelDbStorage,
		db:                          ldb,
	}, nil
}

func (s *BlockScannerStorageSolana) GetInternalDb() *leveldb.DB {
	return s.db
}
