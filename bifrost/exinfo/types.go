package exinfo

import (
	"math/big"

	"github.com/rs/zerolog"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// alias
type (
	MayachainBridge = mayaclient.MayachainBridge
	ExInfo          = types.ExInfo
)

// ChainClient is the minimal client contract needed by exinfo.
type ChainClient interface {
	GetHeight() (int64, error)
	GetBlockScannerHeight() (int64, error)
	GetGasEstimateForSolvency() cosmos.Uint
	GetAccount(poolPubKey common.PubKey, height *big.Int) (common.Account, error)
	// GetVaultAccount returns the chain account for the exact protocol vault.
	// Chain clients may use vault coin metadata to make solvency output deterministic.
	GetVaultAccount(vault types.Vault, height *big.Int) (common.Account, error)
	GetChain() common.Chain
	GetConfig() config.BifrostChainConfiguration
	IsBlockScannerHealthy() bool
}

type ExInfoDispatcher interface {
	Process(chain common.Chain, height int64)
}

type ExInfoBatch []ExInfo

type triggeredFrom uint8

const (
	_ triggeredFrom = iota
	fromBlockScanner
	fromRunner
)

func (from triggeredFrom) String() string {
	switch from {
	case fromBlockScanner:
		return "block_scanner"
	case fromRunner:
		return "runner"
	default:
		return "unknown"
	}
}

type Reporter interface {
	String() string
	Collect(from triggeredFrom, height int64) (collectedExInfo ExInfoBatch, err error)
	// ShouldResolveHeight performs checks that do not require an external-chain height.
	// It lets runner tasks stop before making an unnecessary chain RPC call.
	ShouldResolveHeight(from triggeredFrom) bool
	ShouldReport(from triggeredFrom, height int64) bool
}

type Reporters []Reporter

type baseReporter struct {
	logger          zerolog.Logger
	client          ChainClient
	mayachainBridge MayachainBridge
}
