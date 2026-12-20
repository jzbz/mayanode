package mayaclient

import (
	"errors"
	"fmt"

	"gitlab.com/mayachain/mayanode/common"
)

// ErrChainNotActivated is returned when bifrost refuses to report anything for
// a chain that the network has not activated yet.
var ErrChainNotActivated = errors.New("chain is not activated on MAYAChain")

// IsChainActivated reports whether bifrost may scan, observe, report (errata,
// solvency, network fee) or include in keygen the given chain.
//
// Chains outside common's activation table are always active and need no
// query. For a chain in the table, the network version is read from MAYANode
// (the bridge caches the response for one MAYAChain block) and compared with
// common.ChainActivationVersion. Any failure to read the version is returned as
// inactive together with the error: the gate fails closed.
//
// Custom block scanners that do not use bifrost/blockscanner must call this too.
func IsChainActivated(bridge MayachainBridge, chain common.Chain) (bool, error) {
	activation, gated := common.ChainActivationVersion(chain)
	if !gated {
		return true, nil
	}
	if bridge == nil {
		return false, fmt.Errorf("no MAYAChain bridge to check activation of %s", chain)
	}
	version, err := bridge.GetMayachainVersion()
	if err != nil {
		return false, fmt.Errorf("fail to get MAYAChain version to check activation of %s: %w", chain, err)
	}
	return version.GTE(activation), nil
}
