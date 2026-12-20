//go:build dryrunv133
// +build dryrunv133

// Accessors on BASEChainApp used only by tools/dry-run-v133. Behind the
// dryrunv133 build tag so nothing in a validator binary can reach the
// unexported fields.
package app

import (
	sdk "github.com/cosmos/cosmos-sdk/types"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	ibctransferkeeper "github.com/cosmos/ibc-go/v2/modules/apps/transfer/keeper"

	thorchainkeeper "gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	thorchaintypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// ThorchainKeeperForDryrun returns the private mayachain keeper.
func (app *BASEChainApp) ThorchainKeeperForDryrun() thorchainkeeper.Keeper {
	return app.thorchainKeeper
}

// ThorchainStoreKeyForDryrun returns the mayachain substore key so the
// harness can hand it to NewManagers without knowing the map layout.
func (app *BASEChainApp) ThorchainStoreKeyForDryrun() *sdk.KVStoreKey {
	return app.keys[thorchaintypes.StoreKey]
}

// BankKeeperForDryrun returns the app's bank keeper.
func (app *BASEChainApp) BankKeeperForDryrun() bankkeeper.Keeper {
	return app.BankKeeper
}

// AccountKeeperForDryrun returns the app's auth keeper.
func (app *BASEChainApp) AccountKeeperForDryrun() authkeeper.AccountKeeper {
	return app.AccountKeeper
}

// TransferKeeperForDryrun returns the app's IBC-transfer keeper.
func (app *BASEChainApp) TransferKeeperForDryrun() ibctransferkeeper.Keeper {
	return app.TransferKeeper
}
