package signercache

import (
	"fmt"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/syndtr/goleveldb/leveldb"
)

// StorageAccessor define the necessary methods to access the key value store
type StorageAccessor interface {
	SetSignedWithExpiry(hash, vaultKey, txID string, expiry uint32) error
	SetSignedWithTTL(hash, vaultKey, txID string, expiryUnixMs int64) error
	HasSignedWithTTL(hash string) (signed, expired bool)
	GetSignedExpiry(hash string) (*uint32, error)
	ClearSignedTransaction(hash, txID string) error
	SetSigned(hash, vaultKey, txID string) error
	HasSigned(hash string) bool
	RemoveSigned(transactionHash string) error
	SetTransactionHashMap(txOutItemHash, transactionHash string) error
	GetTransactionHash(cacheHash string) (string, error)
	RemoveSignedByCacheHash(cacheHash string) error
	SetLatestRecordedTx(vaultKey, transactionHash string) error
	GetLatestRecordedTx(vaultKey string) (string, error)
}

func (cm *CacheManager) SetSignedWithExpiry(hash, vaultKey, txID string, expiry uint32) error {
	return cm.storageAccessor.SetSignedWithExpiry(hash, vaultKey, txID, expiry)
}

func (cm *CacheManager) GetSignedExpiry(hash string) (*uint32, error) {
	return cm.storageAccessor.GetSignedExpiry(hash)
}

func (cm *CacheManager) ClearSignedTransaction(hash, txID string) error {
	return cm.storageAccessor.ClearSignedTransaction(hash, txID)
}

// CacheManager maintain a store of the transaction that signer already signed
type CacheManager struct {
	logger          zerolog.Logger
	storageAccessor StorageAccessor
}

// NewSignerCacheManager create a new instance of CacheManager
func NewSignerCacheManager(db *leveldb.DB) (*CacheManager, error) {
	if db == nil {
		return nil, fmt.Errorf("db parameter is nil")
	}
	cacheStore := NewCacheStore(db)
	return &CacheManager{
		logger:          log.With().Str("module", "SignerCacheManager").Logger(),
		storageAccessor: cacheStore,
	}, nil
}

// SetSigned mark a tx out item has been signed by transactionHash. A TTL set
// by SetSignedWithTTL for the same transactionHash is kept.
func (cm *CacheManager) SetSigned(txOutItemHash, vaultKey, transactionHash string) error {
	if err := cm.storageAccessor.SetSigned(txOutItemHash, vaultKey, transactionHash); err != nil {
		cm.logger.Err(err).
			Str("txout_hash", txOutItemHash).
			Str("transaction_hash", transactionHash).
			Msg("fail to set signed cache")
		return fmt.Errorf("fail to set signed cache %w", err)
	}
	return nil
}

// SetSignedWithTTL marks a tx out item as signed by transactionHash, like
// SetSigned, and records that the entry expires ttl from now (DefaultTTL when
// ttl is not positive). An expired entry is still respected until
// SignTxCacheCheck has verified that transactionHash is not on chain.
func (cm *CacheManager) SetSignedWithTTL(txOutItemHash, vaultKey, transactionHash string, ttl time.Duration) error {
	expiry := time.Now().Add(ResolveTTL(ttl)).UnixMilli()
	if err := cm.storageAccessor.SetSignedWithTTL(txOutItemHash, vaultKey, transactionHash, expiry); err != nil {
		cm.logger.Err(err).
			Str("txout_hash", txOutItemHash).
			Str("transaction_hash", transactionHash).
			Msg("fail to set signed cache with ttl")
		return fmt.Errorf("fail to set signed cache with ttl: %w", err)
	}
	return nil
}

// HasSignedWithTTL returns whether the tx out item is marked as signed and
// whether its TTL has passed. Entries without a TTL never expire.
func (cm *CacheManager) HasSignedWithTTL(txOutItemHash string) (signed, expired bool) {
	return cm.storageAccessor.HasSignedWithTTL(txOutItemHash)
}

// HasSigned check whether the given tx out item has been signed before
func (cm *CacheManager) HasSigned(txOutItemHash string) bool {
	return cm.storageAccessor.HasSigned(txOutItemHash)
}

func (cm *CacheManager) GetLatestRecordedTx(vaultKey string) (string, error) {
	return cm.storageAccessor.GetLatestRecordedTx(vaultKey)
}

// GetTransactionHash returns the on-chain transaction hash for a given TxOutItem cache hash.
// Returns empty string and error if not found.
func (cm *CacheManager) GetTransactionHash(cacheHash string) (string, error) {
	return cm.storageAccessor.GetTransactionHash(cacheHash)
}

// RemoveSignedByCacheHash directly removes the signed flag for a given cache hash.
func (cm *CacheManager) RemoveSignedByCacheHash(cacheHash string) {
	if err := cm.storageAccessor.RemoveSignedByCacheHash(cacheHash); err != nil {
		cm.logger.Err(err).Msgf("fail to remove signed by cache hash: %s", cacheHash)
	}
}

// RemoveSigned removes the corresponding TxOutItem from the signer cache. The provided
// transaction hash should be for the broadcast transaction - it is internally mapped to
// the cache key for the TxOutItem.
func (cm *CacheManager) RemoveSigned(transactionHash string) {
	if err := cm.storageAccessor.RemoveSigned(transactionHash); err != nil {
		cm.logger.Err(err).Msgf("fail to remove signed transaction hash: %s", transactionHash)
	}
}
