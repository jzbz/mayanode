package types

import (
	"github.com/ethereum/go-ethereum/accounts/abi"
	zecrpc "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"

	"gitlab.com/mayachain/mayanode/common"
)

// SimTx is a struct used for simulation transactions.
type SimTx struct {
	Chain     common.Chain
	ToAddress common.Address
	Coin      common.Coin
	Memo      string

	// Optional fee override for UTXO-style chains, in satoshis/duffs.
	// If zero, the client will fall back to its chain defaults.
	FeeSats uint64
}

// SimContractTx is a struct used for simulation contract call transactions.
type SimContractTx struct {
	Chain    common.Chain
	Contract common.Address
	ABI      abi.ABI
	Method   string
	Args     []interface{}
}

// LiteChainClient is a subset of the ChainClient interface used for simulation tests.
type LiteChainClient interface {
	// GetAccount returns the account for the given public key. If the key is nil, it
	// returns the account for the client's configured key.
	GetAccount(_ *common.PubKey) (*common.Account, error)

	// SignTx returns the signed transaction.
	SignTx(tx SimTx) ([]byte, error)

	// BroadcastTx broadcasts the transaction and returns the hash.
	BroadcastTx([]byte) (string, error)

	// GetHeight retrieves the latest block height from the connected node.
	GetHeight() (int64, error)
}

// LiteChainClientConstructor is a function that creates a new LiteChainClient.
type LiteChainClientConstructor func(_ common.Chain, _ *ExKeys) (LiteChainClient, error)

// ZEC specific client interface
type ZECClient interface {
	GetZECClient() *zecrpc.ZcashClient
	GetZECFinalSaplingRootAtHeight(height uint32) ([]byte, error)
	GetZECFinalOrchardRootAtHeight(height uint32) ([]byte, error)
}
