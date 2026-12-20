package signercache

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/opt"
)

const (
	signedCachePrefix = "signed-v6-"
	txMapPrefix       = "tx-map-v6-"
	vaultCachePrefix  = "vault-v6-"
	reverseMapPrefix  = "rev-map-v6-"
	expiryPrefix      = "expiry-v6-"
	// ttlPrefix holds a wall-clock (Unix ms) expiry written by SetSignedWithTTL.
	// It is separate from expiryPrefix, which ZEC uses for a chain expiry height.
	ttlPrefix = "ttl-v6-"
)

// CacheStore manage the key value store used to store what tx out items have been signed before
type CacheStore struct {
	mu     sync.Mutex
	logger zerolog.Logger
	db     *leveldb.DB
}

// SetSignedWithExpiry atomically records all evidence needed to reconcile a
// finite-expiry payment. Zero retains the non-expiring legacy policy.
func (s *CacheStore) SetSignedWithExpiry(hash, vaultKey, txID string, expiry uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	batch := new(leveldb.Batch)
	batch.Put([]byte(s.getSignedKey(hash)), []byte{1})
	batch.Put([]byte(s.getMapKey(txID)), []byte(hash))
	batch.Put([]byte(s.getReverseMapKey(hash)), []byte(txID))
	if vaultKey != "" {
		batch.Put([]byte(s.getVaultKey(vaultKey)), []byte(txID))
	}
	var value [4]byte
	binary.LittleEndian.PutUint32(value[:], expiry)
	batch.Put([]byte(expiryPrefix+hash), value[:])
	return s.db.Write(batch, &opt.WriteOptions{Sync: true})
}

func (s *CacheStore) GetSignedExpiry(hash string) (*uint32, error) {
	value, err := s.db.Get([]byte(expiryPrefix+hash), nil)
	if errors.Is(err, leveldb.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(value) != 4 {
		return nil, errors.New("invalid signer-cache expiry")
	}
	expiry := binary.LittleEndian.Uint32(value)
	return &expiry, nil
}

// ClearSignedTransaction cannot clear a newer replacement's cache entry.
func (s *CacheStore) ClearSignedTransaction(hash, txID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.GetTransactionHash(hash)
	if err != nil || current != txID {
		return err
	}
	batch := new(leveldb.Batch)
	batch.Delete([]byte(s.getSignedKey(hash)))
	batch.Delete([]byte(s.getMapKey(txID)))
	batch.Delete([]byte(s.getReverseMapKey(hash)))
	batch.Delete([]byte(expiryPrefix + hash))
	batch.Delete([]byte(ttlPrefix + hash))
	return s.db.Write(batch, &opt.WriteOptions{Sync: true})
}

// SetSignedWithTTL atomically marks hash as signed, maps it to txID in both
// directions, records txID as the vault's latest broadcast and stores a
// wall-clock expiry (Unix ms). The entry is never removed on read: once it has
// expired, a caller may verify txID on chain and re-sign only on definitive
// absence (see CacheManager.SignTxCacheCheck). The re-signed broadcast then
// lands here and replaces the entry; the old tx id's map is deleted so a later
// RemoveSigned of the old tx cannot clear the new entry.
func (s *CacheStore) SetSignedWithTTL(hash, vaultKey, txID string, expiryUnixMs int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.GetTransactionHash(hash)
	if err != nil {
		return err
	}
	batch := new(leveldb.Batch)
	if current != "" && !sameTxID(current, txID) {
		batch.Delete([]byte(s.getMapKey(current)))
	}
	batch.Put([]byte(s.getSignedKey(hash)), []byte{1})
	batch.Put([]byte(s.getMapKey(txID)), []byte(hash))
	batch.Put([]byte(s.getReverseMapKey(hash)), []byte(txID))
	if vaultKey != "" {
		batch.Put([]byte(s.getVaultKey(vaultKey)), []byte(txID))
	}
	var value [8]byte
	binary.BigEndian.PutUint64(value[:], uint64(expiryUnixMs))
	batch.Put([]byte(ttlPrefix+hash), value[:])
	return s.db.Write(batch, &opt.WriteOptions{Sync: true})
}

// HasSignedWithTTL reports whether hash is marked as signed and whether its
// wall-clock expiry has passed. Entries without a TTL (written by SetSigned or
// by SetSignedWithExpiry) and entries with a malformed TTL never expire, so they
// keep the legacy "signed forever" behaviour.
func (s *CacheStore) HasSignedWithTTL(hash string) (signed, expired bool) {
	if !s.HasSigned(hash) {
		return false, false
	}
	value, err := s.db.Get([]byte(ttlPrefix+hash), nil)
	if err != nil {
		if !errors.Is(err, leveldb.ErrNotFound) {
			s.logger.Err(err).Str("hash", hash).Msg("fail to read signer cache ttl, treating as not expired")
		}
		return true, false
	}
	if len(value) != 8 {
		s.logger.Error().Str("hash", hash).Int("len", len(value)).Msg("invalid signer cache ttl, treating as not expired")
		return true, false
	}
	expiryUnixMs := int64(binary.BigEndian.Uint64(value))
	return true, time.Now().UnixMilli() >= expiryUnixMs
}

// NewCacheStore create a new instance of CacheStore
func NewCacheStore(db *leveldb.DB) *CacheStore {
	return &CacheStore{
		db:     db,
		logger: log.With().Str("module", "signer-cache").Logger(),
	}
}

// SetSigned atomically marks hash as signed by txID, maps hash and txID in both
// directions and records txID as the vault's latest tx.
//
// The node's observation of its own broadcast reaches here with the tx id that
// SetSignedWithTTL recorded. That keeps the TTL and the recorded tx id (in the
// broadcast's own format), so the entry can still expire and be verified on
// chain. Any other tx id, or no recorded tx id, drops the TTL and the entry no
// longer expires.
func (s *CacheStore) SetSigned(hash, vaultKey, txID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.GetTransactionHash(hash)
	if err != nil {
		return err
	}
	key := s.getSignedKey(hash)
	s.logger.Debug().Msgf("key:%s set to signed", key)
	batch := new(leveldb.Batch)
	batch.Put([]byte(key), []byte{1})
	batch.Put([]byte(s.getMapKey(txID)), []byte(hash))
	batch.Put([]byte(s.getVaultKey(vaultKey)), []byte(txID))
	if txID != "" && sameTxID(current, txID) {
		return s.db.Write(batch, nil)
	}
	batch.Put([]byte(s.getReverseMapKey(hash)), []byte(txID))
	batch.Delete([]byte(ttlPrefix + hash))
	return s.db.Write(batch, nil)
}

// sameTxID compares tx ids as chain clients record them: observers drop the
// 0x prefix that EVM broadcasts carry, and cosmos ids differ in hex case.
func sameTxID(a, b string) bool {
	trim := func(id string) string {
		if len(id) >= 2 && id[0] == '0' && (id[1] == 'x' || id[1] == 'X') {
			return id[2:]
		}
		return id
	}
	return strings.EqualFold(trim(a), trim(b))
}

func (s *CacheStore) getSignedKey(hash string) string {
	return fmt.Sprintf("%s%s", signedCachePrefix, hash)
}

func (s *CacheStore) getMapKey(txHash string) string {
	return fmt.Sprintf("%s%s", txMapPrefix, txHash)
}

func (s *CacheStore) getVaultKey(vaultKey string) string {
	return fmt.Sprintf("%s%s", vaultCachePrefix, vaultKey)
}

func (s *CacheStore) getReverseMapKey(cacheHash string) string {
	return fmt.Sprintf("%s%s", reverseMapPrefix, cacheHash)
}

// HasSigned check whether the given height and hash has been signed before or not
func (s *CacheStore) HasSigned(hash string) bool {
	key := s.getSignedKey(hash)
	exist, _ := s.db.Has([]byte(key), nil)
	s.logger.Debug().Msgf("key:%s has signed: %t", key, exist)
	return exist
}

// RemoveSigned removes the corresponding TxOutItem from the signer cache. The provided
// transaction hash should be for the broadcast transaction - it is internally mapped to
// the cache key for the TxOutItem.
func (s *CacheStore) RemoveSigned(transactionHash string) error {
	mapKey := s.getMapKey(transactionHash)
	value, err := s.db.Get([]byte(mapKey), nil)
	if err != nil {
		// bifrost didn't sign this tx , so it is fine
		if errors.Is(err, leveldb.ErrNotFound) {
			return nil
		}
		s.logger.Err(err).Msg("fail to check map key exist")
		return err
	}
	batch := new(leveldb.Batch)
	batch.Delete([]byte(s.getSignedKey(string(value))))
	batch.Delete([]byte(ttlPrefix + string(value)))
	if err := s.db.Write(batch, nil); err != nil {
		s.logger.Error().Err(err).Msgf("fail to remove %s from signed cache", string(value))
		return fmt.Errorf("fail to remove signed cache, err: %w", err)
	}
	return nil
}

// SetTransactionHashMap map a transaction hash to a tx out item hash
func (s *CacheStore) SetTransactionHashMap(txOutItemHash, transactionHash string) error {
	key := s.getMapKey(transactionHash)
	if err := s.db.Put([]byte(key), []byte(txOutItemHash), nil); err != nil {
		return err
	}
	// Also store the reverse mapping (cacheHash → transactionHash) so callers
	// can look up which on-chain tx corresponds to a cached TxOutItem.
	reverseKey := s.getReverseMapKey(txOutItemHash)
	return s.db.Put([]byte(reverseKey), []byte(transactionHash), nil)
}

// GetTransactionHash returns the on-chain transaction hash for a given TxOutItem cache hash.
// Returns ("", nil) when no reverse mapping exists, so callers can treat it the same as an
// empty stored value and clear the stale cache entry for re-signing.
func (s *CacheStore) GetTransactionHash(cacheHash string) (string, error) {
	key := s.getReverseMapKey(cacheHash)
	value, err := s.db.Get([]byte(key), nil)
	if err != nil {
		if errors.Is(err, leveldb.ErrNotFound) {
			return "", nil
		}
		return "", err
	}
	return string(value), nil
}

// RemoveSignedByCacheHash directly removes the signed flag for a given cache hash.
// Unlike RemoveSigned (which takes an on-chain transaction hash and looks up the cache hash
// via the tx-map), this method removes the entry using the cache hash directly. This is
// useful for clearing stale entries that predate the reverse mapping.
func (s *CacheStore) RemoveSignedByCacheHash(cacheHash string) error {
	batch := new(leveldb.Batch)
	batch.Delete([]byte(s.getSignedKey(cacheHash)))
	batch.Delete([]byte(ttlPrefix + cacheHash))
	if err := s.db.Write(batch, nil); err != nil {
		s.logger.Error().Err(err).Msgf("fail to remove %s from signed cache by cache hash", cacheHash)
		return fmt.Errorf("fail to remove signed cache by cache hash, err: %w", err)
	}
	return nil
}

// SetLatestRecordedTx map a vault and transaction inbound or outbound to transaction hash
func (s *CacheStore) SetLatestRecordedTx(vaultKey, transactionHash string) error {
	key := s.getVaultKey(vaultKey)
	return s.db.Put([]byte(key), []byte(transactionHash), nil)
}

func (s *CacheStore) GetLatestRecordedTx(vaultKey string) (string, error) {
	key := s.getVaultKey(vaultKey)
	hash, err := s.db.Get([]byte(key), nil)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// Close underlying db
func (s *CacheStore) Close() error {
	return s.db.Close()
}
