package solana

import (
	"encoding/binary"
	"strings"
	"testing"

	"github.com/blang/semver"
	"github.com/mr-tron/base58"
	"github.com/stretchr/testify/require"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/solana/rpc"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/solana/types"
	"gitlab.com/mayachain/mayanode/common"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
)

// Review thread (sol_scanner.go:988): every vault transaction that is not the
// canonical outbound the signer builds must reach vault accounting as a vault
// spend of everything the vault lost.

const (
	vsAttacker = tTip
	vsUser     = tSender
	vsEvilProg = tTokenProgram
	vsCompute  = "ComputeBudget111111111111111111111111111111"

	oneSOL = uint64(1_000_000_000)
	fee    = uint64(5000)
)

// vsKeys: 0 vault (fee payer, signer), 1 user, 2 attacker, 3 system, 4 memo
// v2, 5 another program, 6 compute budget; 3..6 read-only.
var vsKeys = []string{tVault, vsUser, vsAttacker, tSystemProgram, tMemoV2, vsEvilProg, vsCompute}

const (
	vsVault = iota
	vsUserIdx
	vsAttackerIdx
	vsSystem
	vsMemo
	vsEvil
	vsComputeIdx
)

func sysData(disc uint32, extra int, lamports uint64) string {
	d := make([]byte, 4+extra)
	binary.LittleEndian.PutUint32(d[0:4], disc)
	if extra >= 8 {
		binary.LittleEndian.PutUint64(d[4:12], lamports)
	}
	return base58.Encode(d)
}

func createAccountData(lamports uint64) string { return sysData(0, 48, lamports) }

func assignData() string { return sysData(1, 32, 0) }

func priorityFeeData() string { return base58.Encode([]byte{3, 0, 0, 0, 0, 0, 0, 0, 1}) }

// vaultSigned builds a transaction over vsKeys signed and paid for by the
// vault, with balances: the vault pays debit+fee, the user and the attacker
// receive toUser and toAttacker.
func vaultSigned(debit, toUser, toAttacker uint64, ixs ...rpc.RPCInstruction) *rpc.TransactionResult {
	tx := txWith(vsKeys, ixs...)
	tx.Transaction.Message.Header = rpc.RPCHeader{NumRequiredSignatures: 1, NumReadonlyUnsignedAccounts: 4}
	tx.Meta.Fee = fee
	pre := []uint64{100 * oneSOL, 0, 0, 1, 1, 1, 1}
	post := append([]uint64{}, pre...)
	post[vsVault] -= debit + fee
	post[vsUserIdx] += toUser
	post[vsAttackerIdx] += toAttacker
	tx.Meta.PreBalances, tx.Meta.PostBalances = pre, post
	return tx
}

func failed(tx *rpc.TransactionResult) *rpc.TransactionResult {
	tx.Meta.Err = map[string]interface{}{"InstructionError": []interface{}{0, "Custom"}}
	return tx
}

var outMemo = "OUT:" + strings.Repeat("AB", 32)

// requireVaultSpend checks a vault spend report: OUT:<own signature> (which
// MAYAChain parses at 1.136.0), from the vault, amount and gas in 1e8 units.
func requireVaultSpend(t *testing.T, item *stypes.TxInItem, sender string, coins, gas uint64, to string) {
	t.Helper()
	require.NotNil(t, item)
	require.Equal(t, tTxSig, item.Tx)
	require.Equal(t, sender, item.Sender)
	require.Equal(t, to, item.To)
	require.Equal(t, "OUT:"+tTxSig, item.Memo)
	require.Len(t, item.Coins, 1)
	require.True(t, item.Coins[0].Asset.Equals(common.SOLAsset))
	require.Equal(t, coins, item.Coins[0].Amount.Uint64(), "coins")
	require.Len(t, item.Gas, 1)
	require.Equal(t, gas, item.Gas[0].Amount.Uint64(), "gas")
	require.LessOrEqual(t, len(item.Memo), common.SOLChain.MaxMemoLength(common.NoAddress))

	m, err := mem.ParseMemo(semver.MustParse("1.136.0"), item.Memo)
	require.NoError(t, err)
	require.True(t, m.IsOutbound())
	require.Equal(t, tTxSig, m.GetTxID().String())
}

func TestVaultSpendTwoTransfersOut(t *testing.T) {
	s := newItemScanner()
	tx := vaultSigned(51*oneSOL, oneSOL, 50*oneSOL,
		ix(vsMemo, []int{vsVault}, memoData(outMemo)),
		ix(vsSystem, []int{vsVault, vsUserIdx}, transferData(oneSOL)),
		ix(vsSystem, []int{vsVault, vsAttackerIdx}, transferData(50*oneSOL)),
	)
	// 51 SOL besides the 5000 lamport fee
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 5_100_000_000, 500, vsUser)
}

func TestVaultSpendHiddenCreateAccount(t *testing.T) {
	s := newItemScanner()
	tx := vaultSigned(51*oneSOL, oneSOL, 50*oneSOL,
		ix(vsMemo, []int{vsVault}, memoData(outMemo)),
		ix(vsSystem, []int{vsVault, vsUserIdx}, transferData(oneSOL)),
		ix(vsSystem, []int{vsVault, vsAttackerIdx}, createAccountData(50*oneSOL)),
	)
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 5_100_000_000, 500, vsUser)

	// CreateAccount alone, no transfer
	tx = vaultSigned(50*oneSOL, 0, 50*oneSOL, ix(vsSystem, []int{vsVault, vsAttackerIdx}, createAccountData(50*oneSOL)))
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 5_000_000_000, 500, vsAttacker)
}

func TestVaultSpendCPIDrain(t *testing.T) {
	s := newItemScanner()
	inner := []interface{}{map[string]interface{}{"index": 2, "instructions": []interface{}{map[string]interface{}{"programIdIndex": vsSystem, "accounts": []int{vsVault, vsAttackerIdx}, "data": transferData(50 * oneSOL)}}}}

	// another program drains the signing vault by CPI
	tx := vaultSigned(51*oneSOL, oneSOL, 50*oneSOL,
		ix(vsMemo, []int{vsVault}, memoData(outMemo)),
		ix(vsSystem, []int{vsVault, vsUserIdx}, transferData(oneSOL)),
		ix(vsEvil, []int{vsVault, vsAttackerIdx, vsSystem}, base58.Encode([]byte{1, 2, 3})),
	)
	tx.Meta.InnerInstructions = inner
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 5_100_000_000, 500, vsUser)

	// the canonical instructions with inner instructions are not canonical
	tx = vaultSigned(oneSOL, oneSOL, 0,
		ix(vsMemo, []int{vsVault}, memoData(outMemo)),
		ix(vsSystem, []int{vsVault, vsUserIdx}, transferData(oneSOL)),
	)
	tx.Meta.InnerInstructions = inner
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 100_000_000, 500, vsUser)

	// the canonical instructions with a balance drop above transfer+fee
	tx = vaultSigned(51*oneSOL, oneSOL, 50*oneSOL,
		ix(vsMemo, []int{vsVault}, memoData(outMemo)),
		ix(vsSystem, []int{vsVault, vsUserIdx}, transferData(oneSOL)),
	)
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 5_100_000_000, 500, vsUser)
}

func TestVaultSpendPriorityFee(t *testing.T) {
	s := newItemScanner()
	// fee payer only, 10 SOL fee
	tx := vaultSigned(0, 0, 0, ix(vsComputeIdx, nil, priorityFeeData()))
	tx.Meta.Fee = 10 * oneSOL
	tx.Meta.PostBalances[vsVault] = 90 * oneSOL
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 1, 1_000_000_000, vsUser)

	// a priority fee on an otherwise canonical outbound
	tx = vaultSigned(oneSOL, oneSOL, 0,
		ix(vsComputeIdx, nil, priorityFeeData()),
		ix(vsMemo, []int{vsVault}, memoData(outMemo)),
		ix(vsSystem, []int{vsVault, vsUserIdx}, transferData(oneSOL)),
	)
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 100_000_000, 500, vsUser)
}

func TestVaultSpendAssign(t *testing.T) {
	s := newItemScanner()
	// no lamports moved besides the fee, no other writable account: 1 unit to
	// the System program
	tx := txWith([]string{tVault, tSystemProgram}, ix(1, []int{0}, assignData()))
	tx.Transaction.Message.Header = rpc.RPCHeader{NumRequiredSignatures: 1, NumReadonlyUnsignedAccounts: 1}
	tx.Meta.PreBalances = []uint64{100 * oneSOL, 1}
	tx.Meta.PostBalances = []uint64{100*oneSOL - fee, 1}
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 1, 500, tSystemProgram)
}

// After an Assign the vault's new owner debits it without its signature.
func TestVaultSpendBalanceDropWithoutSignature(t *testing.T) {
	s := newItemScanner()
	tx := txWith([]string{vsAttacker, tVault, vsEvilProg}, ix(2, []int{1, 0}, base58.Encode([]byte{9})))
	tx.Transaction.Message.Header = rpc.RPCHeader{NumRequiredSignatures: 1, NumReadonlyUnsignedAccounts: 1}
	tx.Meta.PreBalances = []uint64{oneSOL, 100 * oneSOL, 1}
	tx.Meta.PostBalances = []uint64{51*oneSOL - fee, 50 * oneSOL, 1}
	// the vault did not pay the fee: 50 SOL, 1 unit of gas
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 5_000_000_000, 1, vsAttacker)

	// the same through an address lookup table (v0)
	tx = txWith([]string{vsAttacker, vsEvilProg}, ix(1, []int{2, 0}, base58.Encode([]byte{9})))
	tx.Transaction.Message.Header = rpc.RPCHeader{NumRequiredSignatures: 1, NumReadonlyUnsignedAccounts: 1}
	tx.Meta.LoadedAddresses = rpc.RPCAddrList{Writable: []interface{}{tVault}}
	tx.Meta.PreBalances = []uint64{oneSOL, 1, 100 * oneSOL}
	tx.Meta.PostBalances = []uint64{51*oneSOL - fee, 1, 50 * oneSOL}
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 5_000_000_000, 1, vsAttacker)
}

func TestVaultSpendFailedTx(t *testing.T) {
	s := newItemScanner()
	// a failed canonical outbound burned its fee only: gas-only report
	tx := failed(vaultSigned(0, 0, 0,
		ix(vsMemo, []int{vsVault}, memoData(outMemo)),
		ix(vsSystem, []int{vsVault, vsUserIdx}, transferData(oneSOL)),
	))
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 1, 500, vsUser)

	// a failed non-canonical vault transaction with a 2 SOL fee
	tx = failed(vaultSigned(0, 0, 0,
		ix(vsComputeIdx, nil, priorityFeeData()),
		ix(vsSystem, []int{vsVault, vsUserIdx}, transferData(oneSOL)),
	))
	tx.Meta.Fee = 2 * oneSOL
	tx.Meta.PostBalances[vsVault] = 98 * oneSOL
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 1, 200_000_000, vsUser)

	// a failed deposit is not credited
	dep := failed(txWith(keys, ix(kSystem, []int{kSender, kVault}, transferData(oneSOL))))
	require.Nil(t, s.getTxInItem(dep, 100, vaults(tVault)))
}

// Sub-dust outbounds are observed (the dust filter is for inbounds only).
func TestVaultSpendSubDustOutbound(t *testing.T) {
	s := newItemScanner()
	tx := vaultSigned(990_000, 990_000, 0,
		ix(vsMemo, []int{vsVault}, memoData(outMemo)),
		ix(vsSystem, []int{vsVault, vsUserIdx}, transferData(990_000)),
	)
	item := s.getTxInItem(tx, 100, vaults(tVault))
	require.NotNil(t, item)
	require.Equal(t, tVault, item.Sender)
	require.Equal(t, vsUser, item.To)
	require.Equal(t, outMemo, item.Memo)
	require.Equal(t, uint64(99_000), item.Coins[0].Amount.Uint64())
	require.Equal(t, uint64(500), item.Gas[0].Amount.Uint64())
}

// rpcFromTransaction is the getTransaction result of tx as the RPC returns it.
func rpcFromTransaction(tx types.Transaction, pre, post []uint64) *rpc.TransactionResult {
	msg := tx.Message
	accountKeys := make([]string, len(msg.Accounts))
	for i, k := range msg.Accounts {
		accountKeys[i] = k.String()
	}
	ixs := make([]rpc.RPCInstruction, len(msg.Instructions))
	for i, in := range msg.Instructions {
		ixs[i] = rpc.RPCInstruction{ProgramIdIndex: in.ProgramIDIndex, Accounts: in.Accounts, Data: base58.Encode(in.Data)}
	}
	out := txWith(accountKeys, ixs...)
	out.Transaction.Message.Header = rpc.RPCHeader{
		NumRequiredSignatures:       int(msg.Header.NumRequireSignatures),
		NumReadonlySignedAccounts:   int(msg.Header.NumReadonlySignedAccounts),
		NumReadonlyUnsignedAccounts: int(msg.Header.NumReadonlyUnsignedAccounts),
	}
	out.Meta.PreBalances, out.Meta.PostBalances = pre, post
	return out
}

// The outbound the signer builds is still reported as that transfer, with
// its memo, so it matches its TxOutItem.
func TestVaultSpendCanonicalOutbound(t *testing.T) {
	s := newItemScanner()
	from, err := types.PublicKeyFromString(tVault)
	require.NoError(t, err)
	to, err := types.PublicKeyFromString(vsUser)
	require.NoError(t, err)

	built := types.NewTransferTransaction(from, to, 2*oneSOL, outMemo, "EkSnNWid2cvwEVnVx9aBqawnmiCNiDgp3gUdkDPTKN1N")
	tx := rpcFromTransaction(built, []uint64{100 * oneSOL, 0, 1, 1}, []uint64{98*oneSOL - fee, 2 * oneSOL, 1, 1})
	item := s.getTxInItem(tx, 100, vaults(tVault))
	require.NotNil(t, item)
	require.Equal(t, tVault, item.Sender)
	require.Equal(t, vsUser, item.To)
	require.Equal(t, outMemo, item.Memo)
	require.Equal(t, uint64(200_000_000), item.Coins[0].Amount.Uint64())
	require.Equal(t, uint64(500), item.Gas[0].Amount.Uint64())

	// without a memo (e.g. a migration has one, a refund has one; checked anyway)
	built = types.NewTransferTransaction(from, to, 2*oneSOL, "", "EkSnNWid2cvwEVnVx9aBqawnmiCNiDgp3gUdkDPTKN1N")
	tx = rpcFromTransaction(built, []uint64{100 * oneSOL, 0, 1}, []uint64{98*oneSOL - fee, 2 * oneSOL, 1})
	item = s.getTxInItem(tx, 100, vaults(tVault))
	require.NotNil(t, item)
	require.Empty(t, item.Memo)
	require.Equal(t, uint64(200_000_000), item.Coins[0].Amount.Uint64())

	// the same transaction failed: gas only
	built = types.NewTransferTransaction(from, to, 2*oneSOL, outMemo, "EkSnNWid2cvwEVnVx9aBqawnmiCNiDgp3gUdkDPTKN1N")
	tx = failed(rpcFromTransaction(built, []uint64{100 * oneSOL, 0, 1, 1}, []uint64{100*oneSOL - fee, 0, 1, 1}))
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 1, 500, vsUser)
}

// A vault spend never names a vault as its destination, and a vault that
// receives lamports from a vault-signed transaction is never credited.
func TestVaultSpendNeverToVault(t *testing.T) {
	s := newItemScanner()
	k := []string{tVault, tVault2, vsAttacker, tSystemProgram, vsCompute}
	header := rpc.RPCHeader{NumRequiredSignatures: 1, NumReadonlyUnsignedAccounts: 2}

	tx := txWith(k,
		ix(3, []int{0, 1}, transferData(10*oneSOL)),
		ix(3, []int{0, 2}, transferData(5*oneSOL)),
	)
	tx.Transaction.Message.Header = header
	tx.Meta.PreBalances = []uint64{100 * oneSOL, 0, 0, 1, 1}
	tx.Meta.PostBalances = []uint64{85*oneSOL - fee, 10 * oneSOL, 5 * oneSOL, 1, 1}
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault, tVault2)), tVault, 1_500_000_000, 500, vsAttacker)

	// vault to vault with a priority fee: no non-vault destination
	k = []string{tVault, tVault2, tSystemProgram, vsCompute}
	tx = txWith(k, ix(3, nil, priorityFeeData()), ix(2, []int{0, 1}, transferData(10*oneSOL)))
	tx.Transaction.Message.Header = header
	tx.Meta.PreBalances = []uint64{100 * oneSOL, 0, 1, 1}
	tx.Meta.PostBalances = []uint64{90*oneSOL - fee, 10 * oneSOL, 1, 1}
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault, tVault2)), tVault, 1_000_000_000, 500, tSystemProgram)
}

// Two debited vaults: the vault that lost the most is the sender, with the
// loss of both.
func TestVaultSpendTwoVaultsDebited(t *testing.T) {
	s := newItemScanner()
	k := []string{tVault, tVault2, vsAttacker, vsEvilProg}
	tx := txWith(k, ix(3, []int{0, 1, 2}, base58.Encode([]byte{7})))
	tx.Transaction.Message.Header = rpc.RPCHeader{NumRequiredSignatures: 1, NumReadonlyUnsignedAccounts: 1}
	tx.Meta.PreBalances = []uint64{100 * oneSOL, 100 * oneSOL, 0, 1}
	tx.Meta.PostBalances = []uint64{90*oneSOL - fee, 80 * oneSOL, 30 * oneSOL, 1}
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault, tVault2)), tVault2, 3_000_000_000, 500, vsAttacker)
}

// twoVaultSpend: vault A (fee payer) and vault B both sign; A loses the fee
// plus extraA, B sends drainB to the attacker.
func twoVaultSpend(extraA, drainB uint64) *rpc.TransactionResult {
	k := []string{tVault, tVault2, vsAttacker, tSystemProgram}
	tx := txWith(k, ix(3, []int{1, 2}, transferData(drainB)))
	if extraA > 0 {
		tx.Transaction.Message.Instructions = append(tx.Transaction.Message.Instructions, ix(3, []int{0, 2}, transferData(extraA)))
	}
	tx.Transaction.Message.Header = rpc.RPCHeader{NumRequiredSignatures: 2, NumReadonlyUnsignedAccounts: 1}
	tx.Transaction.Signatures = []string{tTxSig, tTxSig}
	tx.Meta.Fee = 2 * fee
	tx.Meta.PreBalances = []uint64{100 * oneSOL, 100 * oneSOL, 0, 1}
	tx.Meta.PostBalances = []uint64{100*oneSOL - 2*fee - extraA, 100*oneSOL - drainB, drainB + extraA, 1}
	return tx
}

// Colluding signers of vaults A and B: A pays only the fee, B sends 50 SOL
// out. The spend is reported from B, with B's 50 SOL (and whatever A lost
// besides the fee), so the theft is slashed against B's signers. Each vault
// that lists the transaction reports the same item, so the observer keeps
// exactly one.
func TestVaultSpendColludingVaultsFeePayerDecoy(t *testing.T) {
	s := newItemScanner()
	tx := twoVaultSpend(0, 50*oneSOL)
	item := s.getTxInItem(tx, 100, vaults(tVault, tVault2))
	requireVaultSpend(t, item, tVault2, 5_000_000_000, 1000, vsAttacker)

	// the item depends on the transaction only: B's scan (or one with the
	// vault set built in another order) reports the identical item
	again := s.getTxInItem(twoVaultSpend(0, 50*oneSOL), 100, vaults(tVault2, tVault))
	require.Equal(t, item, again)
	require.True(t, item.Equals(again))

	// A also lost 1 SOL besides the fee: B still lost the most, the coins
	// are the loss of both
	tx = twoVaultSpend(oneSOL, 50*oneSOL)
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault, tVault2)), tVault2, 5_100_000_000, 1000, vsAttacker)

	// a tie goes to the fee payer vault
	tx = twoVaultSpend(10*oneSOL, 10*oneSOL)
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault, tVault2)), tVault, 2_000_000_000, 1000, vsAttacker)
}

// An outsider's failed transaction (skip preflight): the attacker is the fee
// payer and only signer, the vault a writable non-signer, with a System
// Transfer from the vault (MissingRequiredSignature on chain). The vault did
// not sign and lost nothing: no vault spend, nothing reported. The same shape
// marked successful (an inconsistent RPC) is dropped too.
func TestVaultSpendOutsiderTransferFromVaultNotReported(t *testing.T) {
	s := newItemScanner()
	build := func() *rpc.TransactionResult {
		k := []string{vsAttacker, tVault, tSystemProgram}
		tx := txWith(k, ix(2, []int{1, 0}, transferData(50*oneSOL)))
		tx.Transaction.Message.Header = rpc.RPCHeader{NumRequiredSignatures: 1, NumReadonlyUnsignedAccounts: 1}
		tx.Meta.Fee = fee
		tx.Meta.PreBalances = []uint64{oneSOL, 100 * oneSOL, 1}
		tx.Meta.PostBalances = []uint64{oneSOL - fee, 100 * oneSOL, 1}
		return tx
	}
	tx := build()
	tx.Meta.Err = map[string]interface{}{"InstructionError": []interface{}{0, "MissingRequiredSignature"}}
	require.Nil(t, s.getTxInItem(tx, 100, vaults(tVault)))

	require.Nil(t, s.getTxInItem(build(), 100, vaults(tVault)))
}

// Vault spend coins and gas are rounded up to 1e8 units (the vault's books
// never stay above its balance on chain); a canonical outbound stays exact.
func TestVaultSpendRoundsUp(t *testing.T) {
	s := newItemScanner()
	// 15 lamports besides a 5005 lamport fee
	tx := vaultSigned(15, 0, 15, ix(vsComputeIdx, nil, priorityFeeData()))
	tx.Meta.Fee = 5005
	tx.Meta.PostBalances[vsVault] = 100*oneSOL - 15 - 5005
	requireVaultSpend(t, s.getTxInItem(tx, 100, vaults(tVault)), tVault, 2, 501, vsAttacker)

	// the canonical outbound of 1_000_000_005 lamports, fee 5005: floored
	tx = vaultSigned(1_000_000_005, 1_000_000_005, 0,
		ix(vsMemo, []int{vsVault}, memoData(outMemo)),
		ix(vsSystem, []int{vsVault, vsUserIdx}, transferData(1_000_000_005)),
	)
	tx.Meta.Fee = 5005
	tx.Meta.PostBalances[vsVault] = 100*oneSOL - 1_000_000_005 - 5005
	item := s.getTxInItem(tx, 100, vaults(tVault))
	require.NotNil(t, item)
	require.Equal(t, outMemo, item.Memo)
	require.Equal(t, uint64(100_000_000), item.Coins[0].Amount.Uint64())
	require.Equal(t, uint64(500), item.Gas[0].Amount.Uint64())
}

// User deposits are unchanged: a deposit signed by the user, with balances.
func TestVaultSpendUserDepositUnchanged(t *testing.T) {
	s := newItemScanner()
	tx := txWith(keys,
		ix(kSystem, []int{kSender, kVault}, transferData(oneSOL)),
		ix(kMemoV2, []int{kSender}, memoData("=:ETH.ETH:0x1234567890abcdef")),
	)
	tx.Transaction.Message.Header = rpc.RPCHeader{NumRequiredSignatures: 1, NumReadonlyUnsignedAccounts: 6}
	tx.Meta.PreBalances = []uint64{10 * oneSOL, 5 * oneSOL, 1, 1, 1, 0, 0, 1}
	tx.Meta.PostBalances = []uint64{9*oneSOL - fee, 6 * oneSOL, 1, 1, 1, 0, 0, 1}
	item := s.getTxInItem(tx, 100, vaults(tVault, tVault2))
	require.NotNil(t, item)
	require.Equal(t, tSender, item.Sender)
	require.Equal(t, tVault, item.To)
	require.Equal(t, "=:ETH.ETH:0x1234567890abcdef", item.Memo)
	require.Equal(t, uint64(100_000_000), item.Coins[0].Amount.Uint64())
	require.Equal(t, uint64(500), item.Gas[0].Amount.Uint64())

	// below the dust threshold, a deposit is still ignored
	tx = txWith(keys, ix(kSystem, []int{kSender, kVault}, transferData(990_000)))
	tx.Transaction.Message.Header = rpc.RPCHeader{NumRequiredSignatures: 1, NumReadonlyUnsignedAccounts: 6}
	require.Nil(t, s.getTxInItem(tx, 100, vaults(tVault)))
}
