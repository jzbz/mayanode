package mayachain

import (
	re "regexp"
)

// mainnetAdminMimirDenyList holds the mimir keys an admin key may not set or
// delete outside mocknet; only active-node votes can change them. Patterns are
// anchored so they match the exact key only. Keys that live mainnet still sets
// by admin (churn sizing, bond floor, staged pool cost, txout delay tuning,
// RAGNAROK-<pool>) are deliberately absent so admin keeps control of them.
var mainnetAdminMimirDenyList = []*re.Regexp{
	re.MustCompile("(?i)^BlocksPerYear$"),
	re.MustCompile("(?i)^FullImpLossProtectionBlocks$"),
	re.MustCompile("(?i)^MinimumNodesForBFT$"),
	re.MustCompile("(?i)^ObserveSlashPoints$"),
	re.MustCompile("(?i)^FailKeysignSlashPoints$"),
	re.MustCompile("(?i)^FailKeygenSlashPoints$"),
}
