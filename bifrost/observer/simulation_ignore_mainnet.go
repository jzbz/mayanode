//go:build !mocknet
// +build !mocknet

package observer

import (
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
)

// Non-mocknet builds never suppress observations via simulation memo.
func shouldIgnoreSimulationTx(_ *types.TxInItem, _ common.Address) bool {
	return false
}
