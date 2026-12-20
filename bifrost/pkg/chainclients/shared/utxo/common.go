package utxo

import (
	"fmt"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/common"
)

// AsgardCache holds cached asgard addresses with fetch timestamp for atomic operations.
// After a failed refresh FailedAt and Err record the failure, next to the last
// known addresses (nil if none were ever fetched).
type AsgardCache struct {
	Addresses []common.Address
	FetchedAt time.Time
	FailedAt  time.Time
	Err       error
}

// AsgardRefreshBackoff is how long a failed asgard refresh is remembered, from when
// the failed request returned, before MAYAChain is queried again. It is shorter than the cache ttl, so a recovered
// MAYANode is picked up quickly, while one block's address checks share a single
// failed request instead of making one each.
const AsgardRefreshBackoff = 2 * time.Second

// timeNow is the clock of the asgard cache, replaced in tests.
var timeNow = time.Now

func GetAsgardAddresses(chain common.Chain, bridge mayaclient.MayachainBridge) ([]common.Address, error) {
	vaults, err := bridge.GetAsgardPubKeys()
	if err != nil {
		return nil, fmt.Errorf("fail to get asgards : %w", err)
	}

	newAddresses := make([]common.Address, 0)
	useEddsa := chain.GetSigningAlgo() == common.SigningAlgoEd25519
	for _, v := range vaults {
		pk := v.PubKey
		if useEddsa {
			if v.EddsaPubKey.IsEmpty() {
				// Skip vaults without ed25519 pubkeys for ed25519 chains.
				log.Warn().
					Str("chain", chain.String()).
					Str("vault", v.PubKey.String()).
					Msg("vault missing PubKeyEddsa, skipping address derivation")
				continue
			}
			pk = v.EddsaPubKey
		}

		var addr common.Address
		addr, err = pk.GetAddress(chain)
		if err != nil {
			log.Err(err).
				Str("chain", chain.String()).
				Str("pubkey", pk.String()).
				Msg("fail to derive asgard address")
			continue
		}
		newAddresses = append(newAddresses, addr)
	}
	return newAddresses, nil
}

// GetAsgardAddressesCached returns the asgard addresses from the client's cache while
// it is younger than ttl, and refreshes it from MAYAChain otherwise. An empty refresh
// never replaces a non-empty cache.
//
// When the refresh fails the last known addresses are returned together with the
// error, so a transient MAYANode error does not make every vault address unknown:
// callers keep matching against the stale list and decide how to surface the error.
// Without a cache the result is nil and the error. The failure is remembered for
// AsgardRefreshBackoff from when the request returned, and until then the same result is returned without querying
// MAYAChain again.
func GetAsgardAddressesCached(
	cache *atomic.Pointer[AsgardCache],
	chain common.Chain,
	bridge mayaclient.MayachainBridge,
	ttl time.Duration,
) ([]common.Address, error) {
	now := timeNow()
	cached := cache.Load()
	if cached != nil {
		if now.Sub(cached.FetchedAt) < ttl {
			return cached.Addresses, nil
		}
		if cached.Err != nil && now.Sub(cached.FailedAt) < AsgardRefreshBackoff {
			return cached.Addresses, cached.Err
		}
	}

	newAddresses, err := GetAsgardAddresses(chain, bridge)
	// the backoff and the ttl run from when MAYAChain answered, so a slow request
	// does not shorten them
	answered := timeNow()
	if err != nil {
		failed := &AsgardCache{FailedAt: answered, Err: err}
		if cached != nil {
			failed.Addresses = cached.Addresses
			failed.FetchedAt = cached.FetchedAt
		}
		// a concurrent successful refresh wins over this failure
		cache.CompareAndSwap(cached, failed)
		return failed.Addresses, err
	}

	if len(newAddresses) > 0 {
		cache.Store(&AsgardCache{
			Addresses: newAddresses,
			FetchedAt: answered,
		})
		return newAddresses, nil
	}

	if cached != nil && cached.Err != nil {
		// MAYAChain answered again, so forget the failure
		cache.CompareAndSwap(cached, &AsgardCache{Addresses: cached.Addresses, FetchedAt: cached.FetchedAt})
	}
	if cached != nil && len(cached.Addresses) > 0 {
		// keep using the last known addresses when the fetch returns empty
		return cached.Addresses, nil
	}

	return []common.Address{}, nil
}
