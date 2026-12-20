// Package signing provides the HALTSIGNING / HALTSIGNING<CHAIN> gate shared by
// every bifrost signing path, so the checks cannot drift apart.
//
// The outbound queue applies it in signer/sign.go (signAndBroadcast). UTXO
// consolidation (BTC, DASH, ZEC) builds its own TxOutItem and never goes through
// that signer, so it applies the same switches itself. So does the EVM/ETH
// unstuck routine, which rebuilds and TSS-signs cancel transactions inline.
package signing

import (
	"fmt"

	"github.com/rs/zerolog"

	"gitlab.com/mayachain/mayanode/common"
)

// HaltChecker is the slice of the MAYAChain bridge the halt check needs.
type HaltChecker interface {
	GetMimir(key string) (int64, error)
}

// GlobalHaltKey halts every bifrost signing path.
const GlobalHaltKey = "HALTSIGNING"

// ChainHaltKey returns the per-chain signing halt mimir key (e.g. HALTSIGNINGETH).
func ChainHaltKey(chain common.Chain) string {
	return fmt.Sprintf("%s%s", GlobalHaltKey, chain)
}

// CheckSigningHalt reports whether HALTSIGNING (global) or HALTSIGNING<CHAIN> is set.
// Like signer/sign.go, any positive value halts immediately. It neither logs nor
// applies an error policy; global tells the two halts apart.
func CheckSigningHalt(bridge HaltChecker, chain common.Chain) (halted, global bool, err error) {
	value, err := bridge.GetMimir(GlobalHaltKey)
	if err != nil {
		return false, false, fmt.Errorf("fail to get %s mimir: %w", GlobalHaltKey, err)
	}
	if value > 0 {
		return true, true, nil
	}
	key := ChainHaltKey(chain)
	value, err = bridge.GetMimir(key)
	if err != nil {
		return false, false, fmt.Errorf("fail to get %s mimir: %w", key, err)
	}
	return value > 0, false, nil
}

// IsSigningHalted wraps CheckSigningHalt for retry loops (unstuck): a mimir lookup
// failure is treated as halted, so the loop skips this pass and retries on the next.
func IsSigningHalted(bridge HaltChecker, chain common.Chain, logger zerolog.Logger) bool {
	halted, global, err := CheckSigningHalt(bridge, chain)
	if err != nil {
		logger.Err(err).Stringer("chain", chain).Msg("fail to check signing halt, treating signing as halted")
		return true
	}
	switch {
	case halted && global:
		logger.Info().Stringer("chain", chain).Msg("signing skipped: HALTSIGNING is active")
	case halted:
		logger.Info().Stringer("chain", chain).Msgf("signing skipped: %s is set", ChainHaltKey(chain))
	}
	return halted
}
