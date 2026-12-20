package chainclients

import (
	"math/big"

	btypes "gitlab.com/mayachain/mayanode/bifrost/exinfo"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	mtypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type ChainClient interface {
	SignTx(tx stypes.TxOutItem, height int64) ([]byte, []byte, *stypes.TxInItem, error)
	BroadcastTx(_ stypes.TxOutItem, _ []byte) (string, error)
	GetHeight() (int64, error)
	GetBlockScannerHeight() (int64, error)
	GetLatestTxForVault(vault string) (string, string, error)
	GetGasEstimateForSolvency() cosmos.Uint
	GetAddress(poolPubKey common.PubKey) string
	GetAccount(poolPubKey common.PubKey, height *big.Int) (common.Account, error)
	GetVaultAccount(vault mtypes.Vault, height *big.Int) (common.Account, error)
	GetAccountByAddress(address string, height *big.Int) (common.Account, error)
	GetChain() common.Chain
	OnObservedTxIn(txIn types.TxInItem, blockHeight int64)
	Start(globalTxsQueue chan stypes.TxIn, globalErrataQueue chan stypes.ErrataBlock, exInfoDispatcher btypes.ExInfoDispatcher)
	GetConfig() config.BifrostChainConfiguration
	GetConfirmationCount(txIn stypes.TxIn) int64
	ConfirmationCountReady(txIn stypes.TxIn) bool
	IsBlockScannerHealthy() bool
	Stop()
}
