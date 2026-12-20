package common

import (
	"strings"
	"sync/atomic"

	"github.com/blang/semver"
)

// Chain activation
//
// A chain added to the binary after the network has launched must not change
// what the protocol does until the network version reaches the chain's
// activation version. Until then every unversioned predicate in this package
// (IsEVM, GetSigningAlgo, PubKey.GetAddress, MaxMemoLength, ...) must return
// for that chain exactly what a binary without the chain returns: the default
// branch, or "not a member" for list functions. Chain-specific cases in those
// predicates therefore guard themselves with Chain.IsActivated().
//
// The network version is pushed by Mgrs.BeginBlock every block, by genesis
// import and export, and once when the app loads the committed state at
// startup (app.New), so CheckTx and queries served before the first new
// block after a restart already see it. The check is only enforced inside
// the mayanode app (EnableChainActivation). Bifrost, CLI tools and unit tests
// of other packages never enable it, so they see every chain as activated;
// bifrost gates new chains on the network version it queries from MAYANode,
// using ChainActivationVersion.
//
// See docs/newchain.md, section "Chain activation".

// chainActivationVersions maps a chain to the network version that activates
// it. Chains not listed here are always activated. Keys are upper-case chain
// names. The map is never written after package initialisation and must not
// be iterated in consensus code.
var chainActivationVersions = map[Chain]semver.Version{
	Chain("BSC"):  semver.MustParse("1.136.0"),
	Chain("BCH"):  semver.MustParse("1.136.0"),
	Chain("SOL"):  semver.MustParse("1.136.0"),
	Chain("TRON"): semver.MustParse("1.136.0"),
	Chain("DCR"):  semver.MustParse("1.137.0"),
}

var (
	// chainActivationEnforced is set once by the mayanode app.
	chainActivationEnforced atomic.Bool
	// networkVersion holds the version of the network as of the last
	// BeginBlock (or of the state loaded at startup); nil until the first
	// of those in this process.
	networkVersion atomic.Pointer[semver.Version]
)

// EnableChainActivation turns on enforcement of the chain activation table for
// this process. It must only be called by the mayanode app.
func EnableChainActivation() {
	chainActivationEnforced.Store(true)
}

// SetNetworkVersion records the network version that BeginBlock switched the
// managers to. It is called every block, before any transaction of the block
// is delivered.
func SetNetworkVersion(v semver.Version) {
	stored := copyVersion(v)
	networkVersion.Store(&stored)
}

// NetworkVersion returns the version recorded by SetNetworkVersion, and false
// if no version was recorded yet.
func NetworkVersion() (semver.Version, bool) {
	v := networkVersion.Load()
	if v == nil {
		return semver.Version{}, false
	}
	return copyVersion(*v), true
}

// ChainActivationVersion returns the network version that activates the given
// chain, and false if the chain is not subject to activation (always active).
// It does not depend on enforcement, so bifrost can use it to gate scanning,
// observations and keygen on the network version it reads from MAYANode.
func ChainActivationVersion(c Chain) (semver.Version, bool) {
	v, ok := chainActivationVersions[Chain(strings.ToUpper(c.String()))]
	if !ok {
		return semver.Version{}, false
	}
	return copyVersion(v), true
}

// IsActivated reports whether the chain is active at the current network
// version:
//   - enforcement off (anything but the mayanode app): true;
//   - chain not in the activation table: true;
//   - enforcement on and no network version recorded yet: false (fail closed);
//   - otherwise: network version >= the chain's activation version.
func (c Chain) IsActivated() bool {
	if !chainActivationEnforced.Load() {
		return true
	}
	activation, ok := chainActivationVersions[Chain(strings.ToUpper(c.String()))]
	if !ok {
		return true
	}
	v := networkVersion.Load()
	if v == nil {
		return false
	}
	return v.GTE(activation)
}

func copyVersion(v semver.Version) semver.Version {
	out := v
	if v.Pre != nil {
		out.Pre = append([]semver.PRVersion(nil), v.Pre...)
	}
	if v.Build != nil {
		out.Build = append([]string(nil), v.Build...)
	}
	return out
}
