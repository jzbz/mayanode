package keeperv1

import (
	"strings"

	"gitlab.com/mayachain/mayanode/constants"
)

func isOperationalMimirV135(key string) bool {
	// Symbolic node votes (ACCEPT_*) are community signals, not operational
	// settings: never resolved as operational and never purged on churn.
	if strings.HasPrefix(strings.ToUpper(key), constants.SymbolicNodeMimirValue) {
		return false
	}

	// Pause-related keys that are economic, not operational (thornode parity):
	// a few votes must not be able to lengthen node-initiated chain pauses.
	exactUnmatches := []string{
		"NodePauseChainBlocks",
		"PauseOnSlashThreshold",
	}
	for i := range exactUnmatches {
		if strings.EqualFold(key, exactUnmatches[i]) {
			return false
		}
	}

	exactMatches := []string{
		"MintSynths",
		"TradeAccountsEnabled",
		"CACAOPoolEnabled",
		"EVMDisableContractWhitelist",
		"MaxOutboundAttempts",
	}
	for i := range exactMatches {
		if strings.EqualFold(key, exactMatches[i]) {
			return true
		}
	}

	// Past this point, compare only upper-case strings due to case sensitivity.
	key = strings.ToUpper(key)
	partialMatches := []string{
		"HALT",
		"PAUSE",
		"STOPSOLVENCYCHECK",
	}
	for i := range partialMatches {
		// Contains rather than HasPrefix to include cases like StreamingSwapPause.
		if strings.Contains(key, partialMatches[i]) {
			return true
		}
	}

	return false
}
