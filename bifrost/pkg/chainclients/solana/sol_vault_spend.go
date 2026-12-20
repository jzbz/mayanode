package solana

import (
	"math/big"
	"unicode/utf8"

	"github.com/mr-tron/base58"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/solana/rpc"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/solana/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	mem "gitlab.com/mayachain/mayanode/x/mayachain/memo"
)

// topLevel is the decoded top-level instruction list of a transaction.
type topLevel struct {
	memos     int
	memo      string
	memoValid bool
	// transfers holds every top-level System Transfer whose first two
	// accounts resolve, in instruction order.
	transfers []systemTransfer
	// others counts every other top-level instruction: another program, any
	// other System instruction, undecodable data or unresolvable indexes.
	others int
}

func decodeTopLevel(txn *rpc.TransactionResult, accountKeyAt func(int) (string, bool)) topLevel {
	var tl topLevel
	for _, ix := range txn.Transaction.GetInstructions() {
		programID, ok := accountKeyAt(ix.ProgramIdIndex)
		if !ok {
			tl.others++
			continue
		}
		if types.IsMemoProgram(programID) {
			tl.memos++
			data, err := base58.Decode(ix.Data)
			if err == nil && utf8.Valid(data) {
				tl.memo, tl.memoValid = string(data), true
			} else {
				tl.memoValid = false
			}
			continue
		}
		if !types.SystemProgramID.EqualsString(programID) {
			tl.others++
			continue
		}
		data, err := base58.Decode(ix.Data)
		if err != nil {
			tl.others++
			continue
		}
		lamports, ok := decodeSystemTransfer(data)
		if !ok || len(ix.Accounts) < 2 {
			tl.others++
			continue
		}
		from, okFrom := accountKeyAt(ix.Accounts[0])
		to, okTo := accountKeyAt(ix.Accounts[1])
		if !okFrom || !okTo {
			tl.others++
			continue
		}
		tl.transfers = append(tl.transfers, systemTransfer{from: from, to: to, lamports: lamports, numAccounts: len(ix.Accounts)})
	}
	return tl
}

// vaultTx describes how a transaction touches the known vaults.
type vaultTx struct {
	// balancesOK: meta pre/post balances cover every resolved account
	balancesOK bool
	// feePayerVault is the fee payer (account 0, a required signer) when it
	// is a vault
	feePayerVault string
	// signers are the vaults that are required signers, in index order
	signers []string
	// debited are the vaults whose lamport balance dropped, in index order,
	// with the drop in lamports
	debited []string
	drop    map[string]uint64
}

// isVaultTx: a vault signed the transaction or lost lamports in it. A vault
// named in an instruction alone does not make a transaction a vault
// transaction: anybody can list a vault as a (writable) non-signer, e.g. a
// System Transfer from the vault that fails for the missing signature, and
// reporting that as a vault spend would get the vault's nodes slashed for a
// transaction they never signed.
func (v vaultTx) isVaultTx() bool {
	return len(v.signers) > 0 || len(v.debited) > 0
}

// netLoss is what vault lost in the transaction besides the fee it paid.
func (v vaultTx) netLoss(vault string, fee uint64) uint64 {
	if vault == v.feePayerVault {
		return safeSubUint64(v.drop[vault], fee)
	}
	return v.drop[vault]
}

// spender is the vault a vault spend is reported from: the debited vault with
// the largest loss besides the fee (on a tie the fee payer vault, then the
// lowest account index: the fee payer is account 0 and debited is in index
// order, so the first of the tied vaults), else the fee payer vault, else the
// first vault signer. It depends on the transaction only, not on which
// vault's scan reads it, so every vault that lists it reports the same item.
func (v vaultTx) spender(fee uint64) string {
	if len(v.debited) > 0 {
		best := v.debited[0]
		bestLoss := v.netLoss(best, fee)
		for _, vault := range v.debited[1:] {
			if loss := v.netLoss(vault, fee); loss > bestLoss {
				best, bestLoss = vault, loss
			}
		}
		return best
	}
	if v.feePayerVault != "" {
		return v.feePayerVault
	}
	return v.signers[0]
}

// totalNetLoss is what all debited vaults lost together besides the fee (when
// a vault paid it), in lamports. A big.Int: the sum cannot overflow.
func (v vaultTx) totalNetLoss(fee uint64) *big.Int {
	total := new(big.Int)
	for _, vault := range v.debited {
		total.Add(total, new(big.Int).SetUint64(v.netLoss(vault, fee)))
	}
	return total
}

func analyzeVaultTx(txn *rpc.TransactionResult, accounts []string, isVault func(string) bool) vaultTx {
	v := vaultTx{drop: map[string]uint64{}}
	meta := txn.Meta
	v.balancesOK = len(meta.PreBalances) == len(accounts) && len(meta.PostBalances) == len(accounts)

	static := len(txn.Transaction.Message.AccountKeys)
	numSigners := clampInt(txn.Transaction.Message.Header.NumRequiredSignatures, 0, static)
	seen := map[string]bool{}
	for i, addr := range accounts {
		if addr == "" || !isVault(addr) || seen[addr] {
			continue
		}
		seen[addr] = true
		if i < numSigners {
			v.signers = append(v.signers, addr)
			if i == 0 {
				v.feePayerVault = addr
			}
		}
		if v.balancesOK && meta.PreBalances[i] > meta.PostBalances[i] {
			v.debited = append(v.debited, addr)
			v.drop[addr] = meta.PreBalances[i] - meta.PostBalances[i]
		}
	}
	return v
}

// canonicalOutbound reports whether a vault transaction is exactly what the
// MAYA signer builds (SOLClient.CreateTx -> types.NewTransferTransaction), and
// returns its transfer. It is an explicit allow-list of shapes: anything not
// listed is a vault spend (vaultSpendItem). A new honest shape (a durable
// nonce advance, a keep-alive, an SPL transfer, ...) must be added as its own
// shape here, ahead of the vault spend fallback.
//
// The only shape today:
//   - one signature; the fee payer (account 0) is a vault;
//   - no address lookup table;
//   - top-level instructions: at most one Memo plus exactly one System
//     Transfer (two accounts) from that vault, of at least one MAYAChain unit;
//     no other instruction (no Compute Budget, no other System instruction);
//   - no inner instructions;
//   - the vault's balance dropped by exactly the transfer plus the fee (the
//     fee only for a failed transaction, whose transfer was reverted).
func canonicalOutbound(txn *rpc.TransactionResult, accounts []string, v vaultTx, tl topLevel) (systemTransfer, bool) {
	msg := txn.Transaction.Message
	meta := txn.Meta
	if len(txn.Transaction.Signatures) != 1 || msg.Header.NumRequiredSignatures != 1 || v.feePayerVault == "" {
		return systemTransfer{}, false
	}
	if len(msg.AddressLookupTables) != 0 || len(meta.LoadedAddresses.Writable) != 0 || len(meta.LoadedAddresses.Readonly) != 0 {
		return systemTransfer{}, false
	}
	if tl.others != 0 || tl.memos > 1 || len(tl.transfers) != 1 || len(meta.InnerInstructions) != 0 {
		return systemTransfer{}, false
	}
	t := tl.transfers[0]
	if t.numAccounts != 2 || t.from != v.feePayerVault || convertLamportsToMayachain(t.lamports).IsZero() {
		return systemTransfer{}, false
	}
	if !v.balancesOK {
		return systemTransfer{}, false
	}
	expected := t.lamports + meta.Fee
	if expected < t.lamports { // overflow
		return systemTransfer{}, false
	}
	if meta.Err != nil {
		expected = meta.Fee
	}
	if meta.PreBalances[0] < meta.PostBalances[0] || meta.PreBalances[0]-meta.PostBalances[0] != expected {
		return systemTransfer{}, false
	}
	return t, true
}

// vaultSpendItem reports a vault transaction that is not a successful
// canonical outbound (a failed outbound, or anything else a vault signed or
// lost lamports in) as an unauthorized spend, like the EVM and TRON clients:
// memo OUT:<own signature>, so MAYAChain finds no scheduled outbound for it
// and slashes the sender vault's nodes for coins plus gas, and debits that
// vault.
//
//   - Sender: the vault that lost the most (vaultTx.spender);
//   - Coins: the SOL all vaults lost together besides the fee, at least 1
//     unit;
//   - Gas: the fee when a vault paid it, else 1 unit;
//   - To: never a vault (the observer would make an inbound copy of it): see
//     vaultSpendTo.
//
// Coins and Gas are rounded up to 1e8 units, so the vault's books never stay
// above its balance on chain. The item depends on the transaction and the
// vault set only: when several vaults list it, each reports the same item and
// the observer keeps one.
//
// canonical is true for a failed canonical outbound (an honest outbound that
// failed on chain), only to tell it apart in the logs and metrics.
func (s *SOLScanner) vaultSpendItem(txn *rpc.TransactionResult, txID string, slot uint64, accounts []string, v vaultTx, canonical bool, isVault func(string) bool) *stypes.TxInItem {
	sender := v.spender(txn.Meta.Fee)
	amount := lamportsToMayachainCeil(v.totalNetLoss(txn.Meta.Fee))
	if amount.IsZero() {
		amount = cosmos.OneUint()
	}
	gasAmount := cosmos.OneUint()
	if v.feePayerVault != "" {
		if fee := lamportsToMayachainCeil(new(big.Int).SetUint64(txn.Meta.Fee)); !fee.IsZero() {
			gasAmount = fee
		}
	}
	solCoin := common.NewCoin(common.SOLAsset, amount)
	solCoin.Decimals = 9
	gasCoin := common.NewCoin(common.SOLAsset, gasAmount)
	gasCoin.Decimals = 9

	to := vaultSpendTo(txn, accounts, v.balancesOK, isVault)
	logger := s.logger.With().Str("txID", txID).Str("vault", sender).Stringer("amount", amount).Stringer("gas", gasAmount).Str("to", to).Logger()
	if len(v.debited) > 1 {
		// The whole loss is slashed against the signers of the vault that
		// lost the most, and debited from its books only.
		s.event(eventMultiVaultDebit)
		logger.Error().Strs("vaults", v.debited).Msg("transaction debited two or more vaults, reporting the loss of all of them as a spend from the vault that lost the most: the other vaults' books stay above their balance on chain by their share (the sender's below it by the same) until the solvency checks or operators reconcile them")
	}
	if !v.balancesOK {
		s.event(eventBalanceMetaMismatch)
		logger.Error().Int("accounts", len(accounts)).Int("pre", len(txn.Meta.PreBalances)).Int("post", len(txn.Meta.PostBalances)).Msg("vault transaction balances do not match its accounts, the loss is unknown")
	}
	if canonical && txn.Meta.Err != nil {
		s.event(eventVaultTxFailed)
		logger.Warn().Interface("err", txn.Meta.Err).Msg("failed vault outbound, reporting the fee it burned")
	} else {
		s.event(eventVaultUnexpectedTx)
		logger.Error().Msg("vault signed or lost lamports in a transaction that is not a canonical outbound, reporting it as a vault spend")
	}

	return &stypes.TxInItem{
		BlockHeight: int64(slot),
		Tx:          txID,
		Memo:        mem.NewOutboundMemo(common.TxID(txID)).String(),
		Sender:      sender,
		To:          to,
		Coins:       common.Coins{solCoin},
		Gas:         common.Gas{gasCoin},
	}
}

// vaultSpendTo picks the destination of a vault spend: the first non-vault
// account (index order) whose balance increased, else the first writable
// non-vault account, else the System Program. It is never a vault: the
// observer would turn a vault destination into an inbound to that vault, and
// MAYAChain leaves a vault's books unchanged on a spend to itself.
func vaultSpendTo(txn *rpc.TransactionResult, accounts []string, balancesOK bool, isVault func(string) bool) string {
	candidate := func(addr string) bool {
		if addr == "" || isVault(addr) || !common.IsValidSOLAddress(addr) {
			return false
		}
		_, err := common.NewAddress(addr, common.LatestVersion)
		return err == nil
	}
	if balancesOK {
		for i, addr := range accounts {
			if txn.Meta.PostBalances[i] > txn.Meta.PreBalances[i] && candidate(addr) {
				return addr
			}
		}
	}
	for i, addr := range accounts {
		if isWritableAccount(txn, i) && candidate(addr) {
			return addr
		}
	}
	return types.SystemProgramID.String()
}

// isWritableAccount reports whether resolved account i is writable: the
// message header splits the static keys into writable/read-only signers and
// writable/read-only non-signers; loaded addresses are writable ones first.
func isWritableAccount(txn *rpc.TransactionResult, i int) bool {
	msg := txn.Transaction.Message
	static := len(msg.AccountKeys)
	if i < 0 {
		return false
	}
	if i >= static {
		return i-static < len(txn.Meta.LoadedAddresses.Writable)
	}
	signers := clampInt(msg.Header.NumRequiredSignatures, 0, static)
	if i < signers {
		return i < signers-clampInt(msg.Header.NumReadonlySignedAccounts, 0, signers)
	}
	return i < static-clampInt(msg.Header.NumReadonlyUnsignedAccounts, 0, static-signers)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// lamportsToMayachainCeil converts lamports (1e9) to 1e8 units, rounding up:
// for what a vault lost, so its books never stay above its balance on chain.
func lamportsToMayachainCeil(lamports *big.Int) cosmos.Uint {
	v := new(big.Int).Add(lamports, big.NewInt(9))
	return cosmos.NewUintFromBigInt(v.Quo(v, big.NewInt(10)))
}

func safeSubUint64(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}
