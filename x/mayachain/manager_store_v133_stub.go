//go:build (testnet || stagenet || mocknet) && !regtest
// +build testnet stagenet mocknet
// +build !regtest

package mayachain

import (
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

// Non-regtest test-network stub. Regtest has its own migrateStoreV133 in
// manager_store_regtest.go that exercises the actual recovery flow against
// synthetic pool/LP/trade-account state (Bitol on !853: "add a regression
// test with a similar state that we currently have on mainnet just to double
// check this will work").
func migrateStoreV133(ctx cosmos.Context, mgr *Mgrs) error {
	return nil
}
