package evm

import (
	"math/big"

	"github.com/blang/semver"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

// depositSenderVersion is the network version from which a router deposit made
// through a contract (an ERC-4337 UserOperation, a sponsored EIP-7702 call) is credited
// to the account that made it instead of tx.from, the bundler or relayer that paid the
// gas. The sender is the observed FromAddress, which refunds and LP asset addresses
// default to, so nodes must agree on it and the switch is gated on the network version.
var depositSenderVersion = semver.MustParse("1.135.3")

const (
	// userOperationEventTopic is topic0 of the ERC-4337 EntryPoint event
	// UserOperationEvent(bytes32 indexed userOpHash, address indexed sender,
	// address indexed paymaster, uint256 nonce, bool success, uint256 actualGasCost,
	// uint256 actualGasUsed), the same in EntryPoint v0.6 to v0.9.
	userOperationEventTopic = "0x49628fd1471006c1482da88028e9ce4dbb080b815c9b0344d39e5a8e6ec1419f"
	// beforeExecutionTopic is topic0 of BeforeExecution(), which the EntryPoint emits once
	// per handleOps call, after validating every UserOperation and before executing the
	// first one.
	beforeExecutionTopic = "0xbb47ee3e183a558b1a2ff0874b079f3fc5478b7454eacf2bfc5af2ff5878f972"
)

// signatureAggregatorChangedTopic is topic0 of SignatureAggregatorChanged(address indexed
// aggregator), which the EntryPoint emits in handleAggregatedOps before executing each
// aggregator's UserOperations and once more at the end. EntryPoint v0.6 emits
// BeforeExecution there before validating the UserOperations, so a Deposit log followed by
// this event was made during validation, not by a UserOperation.
var signatureAggregatorChangedTopic = crypto.Keccak256Hash([]byte("SignatureAggregatorChanged(address)")).String()

// entryPoints are the canonical ERC-4337 EntryPoint deployments (v0.6, v0.7, v0.8,
// v0.9), at the same address on every chain. Their events are the only ones trusted:
// any contract can emit a log with the UserOperationEvent topic.
var entryPoints = map[ecommon.Address]bool{
	ecommon.HexToAddress("0x5FF137D4b0FDCD49DcA30c7CF57E578a026d2789"): true,
	ecommon.HexToAddress("0x0000000071727De22E5E9d8BAf0edAc6f37da032"): true,
	ecommon.HexToAddress("0x4337084D9E255Ff0702461CF8895CE9E3b5Ff108"): true,
	ecommon.HexToAddress("0x433709009B8330FDa32311DF1C2AFA402eD8D009"): true,
}

// UseDepositSender reports whether the network credits a router deposit made through a
// contract to the account that made it (see DepositSender).
func UseDepositSender(version semver.Version) bool {
	return version.GTE(depositSenderVersion)
}

// DepositSender returns the address a router deposit made by tx is credited to, or false
// if the tx must not be credited to anyone. txFrom is the signer of tx, logs its receipt
// logs, deposits the indexes in logs of the router Deposit events the observation
// credits (SmartContractLogParser.GetTxInItemCredited), and isRouter reports whether an
// address is a MAYAChain router. It only reads tx and its receipt, so every node gets
// the same result for the same tx.
//
// The router's Deposit event has no sender field, so the depositor has to come from the
// tx. A tx sent to the router, or without a credited Deposit, keeps txFrom. Otherwise:
//  1. ERC-4337 (tx calls an EntryPoint, or an EntryPoint emitted BeforeExecution): the
//     account of the UserOperation that made the deposits, topic[2] of the first
//     EntryPoint UserOperationEvent after each Deposit log; the EntryPoint emits it
//     right after executing that UserOperation (and its paymaster's postOp). If that
//     event reports a failed UserOperation, its execution was reverted, so the deposit
//     came from the paymaster's postOp and not from the account. If a deposit has no
//     such successful UserOperation (or it was made while the EntryPoint validated
//     UserOperations, or outside handleOps) or the deposits resolve to different
//     accounts, no single account made them and the tx is not credited.
//  2. Sponsored EIP-7702: tx carries an authorization signed by tx.to, and someone else
//     sent it, so tx.to's delegated code made the deposit: tx.to. A tx to an EOA that
//     delegated in an earlier tx carries no authorization and keeps txFrom, as does a
//     relayer that wraps the call in a contract of its own; the relayer is chosen by the
//     user's wallet.
//  3. Otherwise txFrom.
func DepositSender(tx *etypes.Transaction, logs []*etypes.Log, deposits []int, txFrom ecommon.Address, isRouter func(*ecommon.Address) bool) (ecommon.Address, bool) {
	to := tx.To()
	if to == nil || isRouter(to) || len(deposits) == 0 {
		return txFrom, true
	}
	if entryPoints[*to] || hasBeforeExecution(logs) {
		return userOperationSender(logs, deposits)
	}
	if *to != txFrom && authorizedBy(tx, *to) {
		return *to, true
	}
	return txFrom, true
}

// hasBeforeExecution reports whether an EntryPoint executed UserOperations in the tx.
func hasBeforeExecution(logs []*etypes.Log) bool {
	for _, l := range logs {
		if l != nil && len(l.Topics) > 0 && entryPoints[l.Address] && l.Topics[0].String() == beforeExecutionTopic {
			return true
		}
	}
	return false
}

// userOperationSender returns the account of the UserOperation that emitted every
// Deposit log at the given indexes, if they all resolve to the same one.
func userOperationSender(logs []*etypes.Log, deposits []int) (ecommon.Address, bool) {
	var sender ecommon.Address
	for n, d := range deposits {
		s, ok := userOperationSenderAt(logs, d)
		if !ok || (n > 0 && s != sender) {
			return ecommon.Address{}, false
		}
		sender = s
	}
	return sender, true
}

// userOperationSenderAt returns the account of the first EntryPoint
// UserOperationEvent after logs[deposit], or false if that event reports a failed
// UserOperation or a BeforeExecution or SignatureAggregatorChanged log comes first.
func userOperationSenderAt(logs []*etypes.Log, deposit int) (ecommon.Address, bool) {
	if deposit < 0 || deposit >= len(logs) {
		return ecommon.Address{}, false
	}
	for _, l := range logs[deposit+1:] {
		if l == nil || len(l.Topics) == 0 || !entryPoints[l.Address] {
			continue
		}
		switch l.Topics[0].String() {
		case beforeExecutionTopic, signatureAggregatorChangedTopic:
			return ecommon.Address{}, false
		case userOperationEventTopic:
			// data: nonce, success, actualGasCost, actualGasUsed
			if len(l.Topics) != 4 || len(l.Data) < 64 || new(big.Int).SetBytes(l.Data[32:64]).Sign() == 0 {
				return ecommon.Address{}, false
			}
			return ecommon.BytesToAddress(l.Topics[2].Bytes()), true
		}
	}
	return ecommon.Address{}, false
}

// authorizedBy reports whether tx carries an EIP-7702 authorization signed by addr for
// tx's chain (or any chain, chain ID 0). Whether it was applied (its nonce) needs chain
// state and is not checked: a deposit can only come from code addr delegated to anyway.
func authorizedBy(tx *etypes.Transaction, addr ecommon.Address) bool {
	chainID := tx.ChainId()
	for _, auth := range tx.SetCodeAuthorizations() {
		if !auth.ChainID.IsZero() && auth.ChainID.ToBig().Cmp(chainID) != 0 {
			continue
		}
		if authority, err := auth.Authority(); err == nil && authority == addr {
			return true
		}
	}
	return false
}
