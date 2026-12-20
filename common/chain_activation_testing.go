package common

import "github.com/blang/semver"

// SetChainActivationForTesting sets the chain-activation enforcement flag and
// the network version (nil = never set) for a test in another package, and
// returns a function that restores the previous state. It must only be called
// from tests: production code enables enforcement once (EnableChainActivation)
// and records the version from BeginBlock (SetNetworkVersion).
func SetChainActivationForTesting(enforced bool, version *semver.Version) (restore func()) {
	prevEnforced := chainActivationEnforced.Load()
	prevVersion := networkVersion.Load()
	chainActivationEnforced.Store(enforced)
	if version == nil {
		networkVersion.Store(nil)
	} else {
		SetNetworkVersion(*version)
	}
	return func() {
		chainActivationEnforced.Store(prevEnforced)
		networkVersion.Store(prevVersion)
	}
}
