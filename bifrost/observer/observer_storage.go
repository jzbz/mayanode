package observer

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/opt"
	"github.com/syndtr/goleveldb/leveldb/util"

	"gitlab.com/mayachain/mayanode/bifrost/db"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
)

// ObserverStorage save the ondeck tx in item to key value store , in case bifrost restart
type ObserverStorage struct {
	db *leveldb.DB
}

const (
	OnDeckTxKey            = "ondeck-tx"
	PendingErrataKeyPrefix = "errata:v1:"
)

// PendingErrata is an errata tx whose vote from this node is not confirmed in
// a MAYAChain block yet.
type PendingErrata struct {
	Height int64          `json:"height"`
	Tx     types.ErrataTx `json:"tx"`
	// BroadcastHash is the MAYAChain tx carrying the last vote that MAYANode
	// accepted into its mempool, empty until then. The vote is confirmed once
	// that tx is in a block.
	BroadcastHash common.TxID `json:"broadcast_hash,omitempty"`
	// BroadcastHeight is the MAYAChain height when BroadcastHash was sent.
	BroadcastHeight int64 `json:"broadcast_height,omitempty"`
	// Resends counts the votes sent again after an earlier one was lost.
	Resends int `json:"resends,omitempty"`
}

func NewObserverStorage(path string, opts config.LevelDBOptions) (*ObserverStorage, error) {
	ldb, err := db.NewLevelDB(path, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to create observer storage: %w", err)
	}

	return &ObserverStorage{db: ldb}, nil
}

// GetOnDeckTxs retrieve the ondeck tx from key value store
func (s *ObserverStorage) GetOnDeckTxs() ([]types.TxIn, error) {
	buf, err := s.db.Get([]byte(OnDeckTxKey), nil)
	if err != nil {
		if errors.Is(err, leveldb.ErrNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("fail to get ondeck tx from key value store: %w", err)
	}
	var result []types.TxIn
	if err := json.Unmarshal(buf, &result); err != nil {
		return nil, fmt.Errorf("fail to unmarshal ondeck tx: %w", err)
	}
	return result, nil
}

// SetOnDeckTxs save the ondeck tx to key value store
func (s *ObserverStorage) SetOnDeckTxs(ondeck []types.TxIn) error {
	return s.setOnDeckTxs(ondeck, nil)
}

// SetOnDeckTxsSync saves the ondeck tx like SetOnDeckTxs, and syncs the write
// to disk before it returns. It is used when the save is acked to a scanner
// (TxIn.OnDeckSaved), which then moves a cursor kept in a synced store: an
// unsynced deck could be lost in a machine crash while the cursor is kept.
func (s *ObserverStorage) SetOnDeckTxsSync(ondeck []types.TxIn) error {
	return s.setOnDeckTxs(ondeck, &opt.WriteOptions{Sync: true})
}

func (s *ObserverStorage) setOnDeckTxs(ondeck []types.TxIn, wo *opt.WriteOptions) error {
	buf, err := json.Marshal(ondeck)
	if err != nil {
		return fmt.Errorf("fail to marshal ondeck tx to json: %w", err)
	}
	return s.db.Put([]byte(OnDeckTxKey), buf, wo)
}

// AddErrataBlock saves every tx of the errata block as pending, so it is
// reported to MAYAChain even if the first attempt fails or bifrost restarts.
// A tx that is already pending is kept as it is, so a vote already sent for it
// is not sent again.
func (s *ObserverStorage) AddErrataBlock(block types.ErrataBlock) error {
	batch := new(leveldb.Batch)
	for _, tx := range block.Txs {
		pending, err := s.db.Has([]byte(pendingErrataKey(tx)), nil)
		if err != nil {
			return fmt.Errorf("fail to check pending errata: %w", err)
		}
		if pending {
			continue
		}
		buf, err := json.Marshal(PendingErrata{Height: block.Height, Tx: tx})
		if err != nil {
			return fmt.Errorf("fail to marshal pending errata: %w", err)
		}
		batch.Put([]byte(pendingErrataKey(tx)), buf)
	}
	if batch.Len() == 0 {
		return nil
	}
	if err := s.db.Write(batch, nil); err != nil {
		return fmt.Errorf("fail to save pending errata: %w", err)
	}
	return nil
}

// GetPendingErrata returns the errata txs that still have to be reported.
func (s *ObserverStorage) GetPendingErrata() ([]PendingErrata, error) {
	iter := s.db.NewIterator(util.BytesPrefix([]byte(PendingErrataKeyPrefix)), nil)
	defer iter.Release()
	var result []PendingErrata
	for iter.Next() {
		var pending PendingErrata
		if err := json.Unmarshal(iter.Value(), &pending); err != nil {
			return nil, fmt.Errorf("fail to unmarshal pending errata: %w", err)
		}
		result = append(result, pending)
	}
	if err := iter.Error(); err != nil {
		return nil, fmt.Errorf("fail to iterate pending errata: %w", err)
	}
	return result, nil
}

// SetPendingErrata saves the state of a pending errata tx.
func (s *ObserverStorage) SetPendingErrata(item PendingErrata) error {
	buf, err := json.Marshal(item)
	if err != nil {
		return fmt.Errorf("fail to marshal pending errata: %w", err)
	}
	return s.db.Put([]byte(pendingErrataKey(item.Tx)), buf, nil)
}

// RemovePendingErrata removes an errata tx once it no longer has to be reported.
func (s *ObserverStorage) RemovePendingErrata(tx types.ErrataTx) error {
	return s.db.Delete([]byte(pendingErrataKey(tx)), nil)
}

func pendingErrataKey(tx types.ErrataTx) string {
	return fmt.Sprintf("%s%s:%s", PendingErrataKeyPrefix, tx.Chain, tx.TxID)
}

func (s *ObserverStorage) Close() error {
	return s.db.Close()
}
