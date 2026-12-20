package signercache

import (
	"time"

	"github.com/rs/zerolog"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/constants"
)

// DefaultTTL is how long after broadcast a signer cache entry is respected
// unconditionally when the chain config sets no signer_cache_expiry. After
// that, an operator can let SignTxCacheCheck verify the recorded broadcast on
// chain and re-sign only when it is definitively absent.
//
// It is deliberately long (many reschedule rounds), so a slow outbound has
// every chance to settle before a re-sign is even considered.
const DefaultTTL = 72 * time.Hour

// ResolveTTL returns the configured TTL, or DefaultTTL when it is not positive.
func ResolveTTL(configured time.Duration) time.Duration {
	if configured > 0 {
		return configured
	}
	return DefaultTTL
}

// LookupResult is the outcome of an on-chain check of a recorded broadcast.
//
// LookupAmbiguous and LookupNotFound must stay distinct: an RPC error or an
// unclear response is not evidence of absence, and treating it as such would
// re-sign (double pay) an outbound whose original broadcast is still live.
type LookupResult int

const (
	// LookupAmbiguous: presence could not be confirmed or ruled out (RPC error,
	// unparsable or unclear response). The cache is respected.
	LookupAmbiguous LookupResult = iota
	// LookupFound: the recorded broadcast is mined or pending. The cache is respected.
	LookupFound
	// LookupNotFound: the chain positively reports the recorded broadcast as
	// absent (e.g. ethereum.NotFound, bitcoind -5, gRPC NotFound with an empty
	// mempool). The outbound is re-signed; the entry stays until the new
	// broadcast replaces it.
	LookupNotFound
)

// VerifyOnChainFunc checks whether the recorded broadcast txID is on chain or
// in the mempool. Each chain client supplies its own implementation.
type VerifyOnChainFunc func(txID string) LookupResult

// GateFunc reports whether the on-chain verification path is enabled. It is
// called lazily, only for an expired entry, so a fresh or missing entry costs
// no mimir query.
type GateFunc func() bool

// CacheCheckPhase identifies the branch SignTxCacheCheck took, for logging.
type CacheCheckPhase int

const (
	// PhaseNoEntry: no cache entry, sign.
	PhaseNoEntry CacheCheckPhase = iota
	// PhaseFresh: entry exists and has not expired (or has no TTL), skip.
	PhaseFresh
	// PhaseExpiredGateOff: entry expired but the SkipSignerCache mimir is not set, skip.
	PhaseExpiredGateOff
	// PhaseExpiredNoTxID: entry expired, gate open, but no broadcast tx id recorded, skip.
	PhaseExpiredNoTxID
	// PhaseVerifiedFound: the recorded broadcast is on chain or pending, skip.
	PhaseVerifiedFound
	// PhaseVerifiedAmbiguous: the chain check could not rule out the broadcast, skip.
	PhaseVerifiedAmbiguous
	// PhaseVerifiedAbsent: the broadcast is absent, sign. The expired entry is
	// kept, so a retry after a failed sign checks the gate and the chain again.
	PhaseVerifiedAbsent
)

// String returns a log message for the phase.
func (p CacheCheckPhase) String() string {
	switch p {
	case PhaseNoEntry:
		return "no signer cache entry, signing"
	case PhaseFresh:
		return "transaction signed before, ignore"
	case PhaseExpiredGateOff:
		return "signer cache expired but SkipSignerCache mimir not set, respecting cache"
	case PhaseExpiredNoTxID:
		return "signer cache expired but no recorded tx id, respecting cache"
	case PhaseVerifiedFound:
		return "cached broadcast found on chain, respecting signer cache"
	case PhaseVerifiedAmbiguous:
		return "could not confirm cached broadcast is absent, respecting signer cache"
	case PhaseVerifiedAbsent:
		return "expired cached broadcast not found on chain, re-signing"
	}
	return "unknown phase"
}

// CacheCheck is the outcome of SignTxCacheCheck.
type CacheCheck struct {
	// SkipSign is true when SignTx must not sign. It is false only for
	// PhaseNoEntry and PhaseVerifiedAbsent.
	SkipSign bool
	// Phase is the branch taken.
	Phase CacheCheckPhase
	// TxID is the recorded broadcast tx id, when it was read.
	TxID string
	// Err is the read error for PhaseExpiredNoTxID.
	Err error
}

// Noteworthy reports whether the outcome should be logged above Info.
func (c CacheCheck) Noteworthy() bool {
	return c.Phase == PhaseVerifiedAmbiguous ||
		c.Phase == PhaseVerifiedAbsent
}

// Log writes the outcome to logger. PhaseNoEntry is not logged.
func (c CacheCheck) Log(logger zerolog.Logger, tx any) {
	if c.Phase == PhaseNoEntry {
		return
	}
	ev := logger.Info()
	if c.Noteworthy() {
		ev = logger.Warn().Err(c.Err)
	}
	ev.Stringer("phase", c.Phase).
		Str("txid", c.TxID).
		Interface("tx", tx).
		Msg(c.Phase.String())
}

// SignTxCacheCheck is the signer cache check at the top of a chain client's SignTx:
//
//  1. no entry -> sign;
//  2. entry not expired (or written without a TTL) -> skip;
//  3. entry expired:
//     a. gateFn nil or false -> skip;
//     b. no recorded broadcast tx id -> skip;
//     c. verifyFn(txID): found or ambiguous -> skip; not found -> sign.
//
// Every uncertain branch skips, so an outbound is re-signed only when its
// recorded broadcast is definitively gone and an operator enabled the path.
// The check writes nothing: the expired entry stays until the new broadcast's
// SetSignedWithTTL replaces it, so if signing fails every retry re-reads the
// gate and the chain.
func (cm *CacheManager) SignTxCacheCheck(cacheHash string, gateFn GateFunc, verifyFn VerifyOnChainFunc) CacheCheck {
	signed, expired := cm.HasSignedWithTTL(cacheHash)
	if !signed {
		return CacheCheck{Phase: PhaseNoEntry}
	}
	if !expired {
		return CacheCheck{SkipSign: true, Phase: PhaseFresh}
	}
	if gateFn == nil || !gateFn() {
		return CacheCheck{SkipSign: true, Phase: PhaseExpiredGateOff}
	}
	txID, err := cm.GetTransactionHash(cacheHash)
	if err != nil || txID == "" || verifyFn == nil {
		return CacheCheck{SkipSign: true, Phase: PhaseExpiredNoTxID, Err: err}
	}
	switch verifyFn(txID) {
	case LookupFound:
		return CacheCheck{SkipSign: true, Phase: PhaseVerifiedFound, TxID: txID}
	case LookupNotFound:
		return CacheCheck{Phase: PhaseVerifiedAbsent, TxID: txID}
	default:
		return CacheCheck{SkipSign: true, Phase: PhaseVerifiedAmbiguous, TxID: txID}
	}
}

// MimirReader is the part of the MAYAChain bridge SkipSignerCacheGate needs.
type MimirReader interface {
	GetMimirWithRef(template, ref string) (int64, error)
}

// SkipSignerCacheGate returns a GateFunc that is open while the
// SkipSignerCache<CHAIN> mimir is set to a positive value. Bifrost only reads
// the mimir; a read error keeps the gate closed.
func SkipSignerCacheGate(bridge MimirReader, chain common.Chain) GateFunc {
	return func() bool {
		if bridge == nil {
			return false
		}
		value, err := bridge.GetMimirWithRef(constants.MimirTemplateSkipSignerCache, chain.String())
		return err == nil && value > 0
	}
}

// UTXOPresence maps a verbose getrawtransaction outcome to a LookupResult for
// bitcoind-style nodes. notFound must be true only for a definitive "no such
// transaction" error (see reorg.IsUTXOTxNotFoundErr).
//
// With txindex a node can still return a tx whose block was orphaned; it then
// reports a block hash with zero confirmations and is not on the canonical
// chain, so it counts as absent. A tx with no block hash is in the mempool.
func UTXOPresence(lookupErr error, notFound bool, confirmations uint64, blockHash string) LookupResult {
	switch {
	case lookupErr == nil:
		if confirmations > 0 || blockHash == "" {
			return LookupFound
		}
		return LookupNotFound
	case notFound:
		return LookupNotFound
	default:
		return LookupAmbiguous
	}
}
