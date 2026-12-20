package utxo

import (
	"errors"
	"fmt"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/opt"
)

const consolidationAttemptPrefix = "zec-consolidation-attempt-"

func (t *TemporalStorage) GetConsolidationAttempt(vault string) ([]byte, error) {
	if vault == "" {
		return nil, errors.New("empty consolidation vault")
	}
	body, err := t.db.Get([]byte(consolidationAttemptPrefix+vault), nil)
	if errors.Is(err, leveldb.ErrNotFound) {
		return nil, nil
	}
	return body, err
}

// SetConsolidationAttempt synchronizes the journal before signing/broadcasting.
// The caller holds the vault lock across read, signing and every state update.
func (t *TemporalStorage) SetConsolidationAttempt(vault string, body []byte) error {
	if vault == "" || len(body) == 0 {
		return fmt.Errorf("invalid consolidation attempt for vault %q", vault)
	}
	return t.db.Put([]byte(consolidationAttemptPrefix+vault), body, &opt.WriteOptions{Sync: true})
}

func (t *TemporalStorage) DeleteConsolidationAttempt(vault string) error {
	if vault == "" {
		return errors.New("empty consolidation vault")
	}
	return t.db.Delete([]byte(consolidationAttemptPrefix+vault), &opt.WriteOptions{Sync: true})
}
