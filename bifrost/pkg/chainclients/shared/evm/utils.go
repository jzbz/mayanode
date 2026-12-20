package evm

import (
	etypes "github.com/ethereum/go-ethereum/core/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

const solvencyGasBufferMultiplier uint64 = 3

// SolvencyGasEstimate returns the gas buffer for an EVM solvency check in
// MAYAChain's 1e8 balance precision.
func SolvencyGasEstimate(chain common.Chain, maxGasLimit, gasRate uint64) cosmos.Uint {
	nativeGasEstimate := cosmos.NewUint(maxGasLimit).
		MulUint64(solvencyGasBufferMultiplier).
		MulUint64(gasRate)
	return chain.NativeGasToMayachain(nativeGasEstimate)
}

// isSmartContractCall - determine if the transaction is a smart contract call and thus should
// be parsed using the SmartContractLogParser - these txs may have a DepositEvent from
// the MAYAChain Router. This is determined by checking if the tx data is at least 4
// bytes and there is at least one log in the receipt. It is possible for a smart
// contract call to have no logs or no data, but these cannot be MAYAChain deposits, so
// they can be parsed as a normal tx. On the other hand, simple ETH/ERC20 transfer CAN
// have logs & data, but again these will not be MAYAChain deposits or outbounds.
func IsSmartContractCall(tx *etypes.Transaction, receipt *etypes.Receipt) bool {
	data := tx.Data()
	if len(data) < 4 {
		return false
	}
	if len(receipt.Logs) == 0 {
		return false
	}
	return true
}
