package cardano

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/util"
	cardanorpc "gitlab.com/mayachain/cardano-go/rpcclient"

	"gitlab.com/mayachain/mayanode/common"
)

const (
	// prefixVaultUTXO keys the vault UTXO index: txhash#index -> the height of the
	// block that spent it (0 while unspent).
	prefixVaultUTXO = "cardano-vaultutxo-"
	// prefixVaultSeeded marks a vault address whose pre-existing UTXOs were loaded.
	// The value is the height up to which the seed may miss spends (see seed).
	prefixVaultSeeded = "cardano-vaultseeded-"
)

// vaultUTXOStore indexes the UTXOs held by vault addresses, so FetchTxs can tell a
// vault spend from its inputs alone, without a sidecar lookup per tx and whatever
// memo the tx carries.
//
// The index is built from the scanned blocks themselves: every output paying a
// vault is recorded when its block is scanned, and marked spent when a later
// scanned block consumes it. It therefore reflects the chain at the height being
// scanned, not at the tip, which is what makes it correct while the scanner lags.
// (The sidecar's UTXO query only returns outputs unspent at the tip, so by the time
// a block is scanned the outputs it spends are already gone from it.) That query is
// used once per vault address, to load the UTXOs created before the index existed.
//
// Spent entries are kept for the reorg rescan window, so a retried or rescanned
// block still recognises its vault inputs. A nil store disables the index.
type vaultUTXOStore struct {
	db *leveldb.DB
}

func newVaultUTXOStore(db *leveldb.DB) *vaultUTXOStore {
	if db == nil {
		return nil
	}
	return &vaultUTXOStore{db: db}
}

func vaultUTXOKey(txHash string, index uint64) []byte {
	return []byte(fmt.Sprintf("%s%s#%d", prefixVaultUTXO, strings.ToLower(txHash), index))
}

// add records an unspent vault UTXO. An existing entry is left untouched, so a
// rescan does not clear a spent mark written by a later block.
func (s *vaultUTXOStore) add(txHash string, index uint64) error {
	if s == nil {
		return nil
	}
	key := vaultUTXOKey(txHash, index)
	exist, err := s.db.Has(key, nil)
	if err != nil || exist {
		return err
	}
	return s.db.Put(key, make([]byte, 8), nil)
}

// has reports whether in spends a known vault UTXO, spent or not.
func (s *vaultUTXOStore) has(in cardanorpc.TxInput) (bool, error) {
	if s == nil {
		return false, nil
	}
	return s.db.Has(vaultUTXOKey(in.Hash, uint64(in.Index)), nil)
}

// markSpent records height as the spending height of each of ins.
func (s *vaultUTXOStore) markSpent(ins []cardanorpc.TxInput, height int64) error {
	if s == nil || len(ins) == 0 {
		return nil
	}
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, uint64(height))
	batch := new(leveldb.Batch)
	for _, in := range ins {
		batch.Put(vaultUTXOKey(in.Hash, uint64(in.Index)), buf)
	}
	return s.db.Write(batch, nil)
}

// pruneSpentBefore removes the entries spent below height.
func (s *vaultUTXOStore) pruneSpentBefore(height int64) error {
	if s == nil {
		return nil
	}
	iter := s.db.NewIterator(util.BytesPrefix([]byte(prefixVaultUTXO)), nil)
	defer iter.Release()
	batch := new(leveldb.Batch)
	for iter.Next() {
		val := iter.Value()
		if len(val) != 8 {
			continue
		}
		spent := int64(binary.BigEndian.Uint64(val))
		if spent > 0 && spent < height {
			batch.Delete(append([]byte(nil), iter.Key()...))
		}
	}
	if err := iter.Error(); err != nil {
		return err
	}
	return s.db.Write(batch, nil)
}

// seedStatus returns the vault addresses whose pre-existing UTXOs were not loaded
// yet, and the highest seed horizon among the others.
func (s *vaultUTXOStore) seedStatus(addrs []common.Address) (unseeded []common.Address, horizon int64, err error) {
	if s == nil {
		return nil, 0, nil
	}
	for _, a := range addrs {
		val, err := s.db.Get([]byte(prefixVaultSeeded+strings.ToLower(a.String())), nil)
		if errors.Is(err, leveldb.ErrNotFound) {
			unseeded = append(unseeded, a)
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		if len(val) == 8 {
			if h := int64(binary.BigEndian.Uint64(val)); h > horizon {
				horizon = h
			}
		}
	}
	return unseeded, horizon, nil
}

// seed records utxos as unspent vault UTXOs and marks addr as seeded. utxos is the
// set at the tip, so it lacks any UTXO created before the scanned height and spent
// since. horizon is the height up to which such spends can appear; the caller
// looks up every tx until the scanner passes it.
func (s *vaultUTXOStore) seed(addr common.Address, utxos []cardanorpc.Utxo, horizon int64) error {
	if s == nil {
		return nil
	}
	for _, u := range utxos {
		if err := s.add(u.TxHash, u.Index); err != nil {
			return err
		}
	}
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, uint64(horizon))
	return s.db.Put([]byte(prefixVaultSeeded+strings.ToLower(addr.String())), buf, nil)
}
