//go:build !stagenet && !regtest
// +build !stagenet,!regtest

package mayachain

import (
	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// iteratePatch is a no-op on non-stagenet builds.
// Patch-level store migrations are only used on stagenet for rapid iteration.
func (smgr *StoreMgr) iteratePatch(_ cosmos.Context, _ semver.Version) {}
