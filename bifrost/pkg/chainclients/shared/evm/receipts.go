package evm

import (
	"fmt"

	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/common"
)

// ErrRetryBlock marks a failure that must fail the whole block so the block scanner
// retries it, instead of silently skipping one transaction: an RPC that did not
// return a transaction's receipt, returned one for another transaction or block, or
// a transient lookup the observation depends on. It wraps the block scanner's
// ErrRetryableBlockScan, so the scanner retries the same height on its retryable
// path (warning log, bounded backoff); errors.Is matches either error.
var ErrRetryBlock = fmt.Errorf("block must be retried: %w", btypes.ErrRetryableBlockScan)

// RetryBlockError wraps err (or a message) with ErrRetryBlock.
func RetryBlockError(format string, args ...interface{}) error {
	return fmt.Errorf("%w: %s", ErrRetryBlock, fmt.Sprintf(format, args...))
}

// BlockHashVerifiable reports whether the hash go-ethereum recomputes for a block of
// chain (block.Hash()) is the hash the chain reports. It is not for AVAX: go-ethereum's
// Header drops the C-chain header fields (extDataHash, extDataGasUsed, blockGasCost),
// and ethclient does not expose the RPC-reported hash. AVAX has no reorgs, so its
// receipts are checked by transaction hash and block number only.
func BlockHashVerifiable(chain common.Chain) bool {
	return !chain.Equals(common.AVAXChain)
}

// CheckReceipt verifies that receipt is the receipt of tx mined in block. A missing
// receipt (an RPC answering null leaves a zero receipt behind), a receipt for
// another transaction, or one from another block (the RPC moved to a reorged
// chain between the block and the receipt lookups) is a retryable block error. The
// block hash is compared too where it can be (BlockHashVerifiable): the same
// transaction at the same height in another fork can have another status, logs
// and gas.
func CheckReceipt(chain common.Chain, block *etypes.Block, tx *etypes.Transaction, receipt *etypes.Receipt) error {
	if receipt == nil {
		return RetryBlockError("no receipt for tx %s in block %d", tx.Hash(), block.NumberU64())
	}
	if receipt.TxHash != tx.Hash() {
		return RetryBlockError("receipt for tx %s in block %d has tx hash %s", tx.Hash(), block.NumberU64(), receipt.TxHash)
	}
	if receipt.BlockNumber == nil || receipt.BlockNumber.Cmp(block.Number()) != 0 {
		return RetryBlockError("receipt for tx %s is from block %v, expected %d", tx.Hash(), receipt.BlockNumber, block.NumberU64())
	}
	if BlockHashVerifiable(chain) && receipt.BlockHash != block.Hash() {
		return RetryBlockError("receipt for tx %s is from block hash %s, expected %s", tx.Hash(), receipt.BlockHash, block.Hash())
	}
	return nil
}

// MatchBlockReceipts checks a whole-block receipts response (eth_getBlockReceipts)
// against block: exactly one receipt per transaction, each valid for its
// transaction. It returns the receipts keyed by transaction hash.
func MatchBlockReceipts(chain common.Chain, block *etypes.Block, receipts []*etypes.Receipt) (map[ecommon.Hash]*etypes.Receipt, error) {
	txs := block.Transactions()
	if len(receipts) != len(txs) {
		return nil, RetryBlockError("block %d has %d txs but %d receipts", block.NumberU64(), len(txs), len(receipts))
	}
	byHash := make(map[ecommon.Hash]*etypes.Receipt, len(receipts))
	for _, receipt := range receipts {
		if receipt == nil {
			return nil, RetryBlockError("nil receipt in block %d", block.NumberU64())
		}
		if _, dup := byHash[receipt.TxHash]; dup {
			return nil, RetryBlockError("duplicate receipt for tx %s in block %d", receipt.TxHash, block.NumberU64())
		}
		byHash[receipt.TxHash] = receipt
	}
	for _, tx := range txs {
		if err := CheckReceipt(chain, block, tx, byHash[tx.Hash()]); err != nil {
			return nil, err
		}
	}
	return byHash, nil
}
