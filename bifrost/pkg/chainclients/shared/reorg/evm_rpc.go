package reorg

import (
	"errors"

	"github.com/ethereum/go-ethereum"
)

// IsEVMTxNotFoundErr returns true when the EVM RPC explicitly indicates tx is
// missing.
func IsEVMTxNotFoundErr(err error) bool {
	return errors.Is(err, ethereum.NotFound)
}
