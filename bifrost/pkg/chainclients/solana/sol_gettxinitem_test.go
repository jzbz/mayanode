package solana

import (
	"encoding/binary"
	"strings"
	"testing"

	"github.com/mr-tron/base58"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/solana/rpc"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
)

const (
	tSystemProgram = "11111111111111111111111111111111"
	tMemoV2        = "MemoSq4gqABAXKb96qnH8TysNcWxMyWCqXgDLGmfcHr"
	tMemoV1        = "Memo1UhkJRfHyvLMcVucJwxXeuD728EqVDDwQDxFMNo"
	tTokenProgram  = "TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA" // nolint gosec:G101 not a hardcoded credential
	tSender        = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"
	tVault         = "6sbzC1eH4FTujJXWj51eQe25cYvr4xfXbJ1vAj7j2k5J"
	tVault2        = "HN7cABqLq46Es1jh92dQQisAq662SmxELLLsHHe4YWrH"
	tTip           = "96gYZGLnJYVFmbjzopPSU6QiEV5fGqZNyN9nmNhvrZU5"
	tTxSig         = "5VERv8NMHYqQsM5Cg9J2kDfqyJzHmo6YNXRNh1JFhWaBa1ZNK5e2FtJCA7m1AimKs4Gbno3LnFruJHcxHBxhRFqR"
)

func transferData(lamports uint64) string {
	data := make([]byte, 12)
	binary.LittleEndian.PutUint32(data[0:4], 2)
	binary.LittleEndian.PutUint64(data[4:12], lamports)
	return base58.Encode(data)
}

func memoData(memo string) string { return base58.Encode([]byte(memo)) }

func newItemScanner() *SOLScanner {
	return &SOLScanner{
		cfg:    config.BifrostBlockScannerConfiguration{ChainID: common.SOLChain},
		logger: log.Logger.With().Str("module", "test").Logger(),
	}
}

func vaults(addrs ...string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, a := range addrs {
		out[a] = struct{}{}
	}
	return out
}

// txWith builds a transaction over accountKeys: index 0..n-1 are the given keys.
func txWith(accountKeys []string, ixs ...rpc.RPCInstruction) *rpc.TransactionResult {
	return &rpc.TransactionResult{
		Slot: 100,
		Meta: &rpc.RPCMeta{Fee: 5000},
		Transaction: rpc.RPCTxnData{
			Signatures: []string{tTxSig},
			Message:    rpc.RPCMessage{AccountKeys: accountKeys, Instructions: ixs},
		},
	}
}

func ix(program int, accounts []int, data string) rpc.RPCInstruction {
	return rpc.RPCInstruction{ProgramIdIndex: program, Accounts: accounts, Data: data}
}

var keys = []string{tSender, tVault, tSystemProgram, tMemoV2, tMemoV1, tVault2, tTip, tTokenProgram}

const (
	kSender = iota
	kVault
	kSystem
	kMemoV2
	kMemoV1
	kVault2
	kTip
	kToken
)

func TestGetTxInItemNormalTransfer(t *testing.T) {
	s := newItemScanner()
	tx := txWith(keys,
		ix(kSystem, []int{kSender, kVault}, transferData(1_000_000_000)),
		ix(kMemoV2, []int{kSender}, memoData("=:ETH.ETH:0x1234567890abcdef")),
	)
	item := s.getTxInItem(tx, 100, vaults(tVault))
	require.NotNil(t, item)
	require.Equal(t, tSender, item.Sender)
	require.Equal(t, tVault, item.To)
	require.Equal(t, tTxSig, item.Tx)
	require.Equal(t, "=:ETH.ETH:0x1234567890abcdef", item.Memo)
	require.Equal(t, uint64(100_000_000), item.Coins[0].Amount.Uint64())
	require.Equal(t, int64(9), item.Coins[0].Decimals)
	require.Equal(t, uint64(500), item.Gas[0].Amount.Uint64())
	require.Equal(t, int64(100), item.BlockHeight)
}

// S1: the amount comes from the Transfer instruction, never from balance
// deltas (CreateAccount and balances are ignored).
func TestGetTxInItemBalanceDeltaAttack(t *testing.T) {
	s := newItemScanner()
	createAccount := make([]byte, 52)
	binary.LittleEndian.PutUint64(createAccount[4:12], 99_000_000_000)
	tx := txWith(keys,
		ix(kSystem, []int{kSender, kVault}, transferData(1_000_000_000)),
		ix(kSystem, []int{kSender, kTip}, base58.Encode(createAccount)),
		ix(kMemoV2, []int{kSender}, memoData("=:BTC.BTC:bc1q")),
	)
	tx.Meta.PreBalances = []uint64{200_000_000_000, 50_000_000_000}
	tx.Meta.PostBalances = []uint64{100_000_000_000, 51_000_000_000}
	item := s.getTxInItem(tx, 100, vaults(tVault))
	require.NotNil(t, item)
	require.Equal(t, uint64(100_000_000), item.Coins[0].Amount.Uint64())
}

// S38: only an exact 12-byte Transfer (u32 LE 2) counts.
func TestGetTxInItemTransferDiscriminator(t *testing.T) {
	s := newItemScanner()
	for name, data := range map[string][]byte{
		"u32 discriminator 2 with junk":      append([]byte{2, 1, 0, 0}, make([]byte, 8)...),
		"transfer with seed (11)":            append([]byte{11, 0, 0, 0}, make([]byte, 8)...),
		"create account (0)":                 make([]byte, 52),
		"too short":                          {2, 0, 0, 0, 1},
		"13 bytes":                           append([]byte{2, 0, 0, 0, 0, 202, 154, 59, 0, 0, 0, 0}, 1),
		"withdraw nonce (5)":                 append([]byte{5, 0, 0, 0}, make([]byte, 8)...),
		"transfer without amount (12 zeros)": append([]byte{2, 0, 0, 0}, make([]byte, 8)...),
	} {
		tx := txWith(keys, ix(kSystem, []int{kSender, kVault}, base58.Encode(data)))
		require.Nil(t, s.getTxInItem(tx, 100, vaults(tVault)), name)
	}
}

// S39: a transfer that touches no vault (e.g. a tip) is ignored; two transfers
// touching vaults reject the transaction.
func TestGetTxInItemMultipleTransfers(t *testing.T) {
	s := newItemScanner()
	withTip := txWith(keys,
		ix(kSystem, []int{kSender, kVault}, transferData(1_000_000_000)),
		ix(kSystem, []int{kSender, kTip}, transferData(10_000)),
	)
	item := s.getTxInItem(withTip, 100, vaults(tVault))
	require.NotNil(t, item)
	require.Equal(t, uint64(100_000_000), item.Coins[0].Amount.Uint64())

	twoToVault := txWith(keys,
		ix(kSystem, []int{kSender, kVault}, transferData(1_000_000_000)),
		ix(kSystem, []int{kSender, kVault}, transferData(1_000_000_000)),
	)
	require.Nil(t, s.getTxInItem(twoToVault, 100, vaults(tVault)))

	// one transfer to each of two vaults would otherwise produce two different
	// observations under one tx id
	twoVaults := txWith(keys,
		ix(kSystem, []int{kSender, kVault}, transferData(1_000_000_000)),
		ix(kSystem, []int{kSender, kVault2}, transferData(2_000_000_000)),
	)
	require.Nil(t, s.getTxInItem(twoVaults, 100, vaults(tVault, tVault2)))

	// a vault to vault migration is one transfer, signed by the sending vault
	migrate := txWith([]string{tVault, tVault2, tSystemProgram}, ix(2, []int{0, 1}, transferData(1_000_000_000)))
	migrate.Transaction.Message.Header = rpc.RPCHeader{NumRequiredSignatures: 1, NumReadonlyUnsignedAccounts: 1}
	migrate.Meta.PreBalances = []uint64{10_000_000_000, 0, 1}
	migrate.Meta.PostBalances = []uint64{8_999_995_000, 1_000_000_000, 1}
	item = s.getTxInItem(migrate, 100, vaults(tVault, tVault2))
	require.NotNil(t, item)
	require.Equal(t, tVault, item.Sender)
	require.Equal(t, tVault2, item.To)
}

// S17: a case variant of the vault address is a different account and is never
// credited, even when the vault is referenced elsewhere in the transaction.
func TestGetTxInItemCaseVariantVault(t *testing.T) {
	s := newItemScanner()
	variant := flipFirstCase(t, tVault)
	k := append(append([]string{}, keys...), variant)
	tx := txWith(k,
		ix(kSystem, []int{kSender, len(k) - 1}, transferData(1_000_000_000)),
		ix(kMemoV2, []int{kVault}, memoData("=:BTC.BTC:bc1q")),
	)
	require.Nil(t, s.getTxInItem(tx, 100, vaults(tVault)))
}

func flipFirstCase(t *testing.T, addr string) string {
	for i, r := range addr {
		var f string
		switch {
		case r >= 'a' && r <= 'z':
			f = addr[:i] + strings.ToUpper(string(r)) + addr[i+1:]
		case r >= 'A' && r <= 'Z':
			f = addr[:i] + strings.ToLower(string(r)) + addr[i+1:]
		default:
			continue
		}
		if common.IsValidSOLAddress(f) {
			return f
		}
	}
	t.Fatalf("no case variant of %s", addr)
	return ""
}

// S4/D12: exactly one Memo instruction (v1 or v2) is the memo; anything else
// gives an empty memo (refund) while the transfer is still observed.
func TestGetTxInItemMemoRules(t *testing.T) {
	s := newItemScanner()
	transfer := ix(kSystem, []int{kSender, kVault}, transferData(1_000_000_000))
	long := strings.Repeat("a", common.SOLChain.MaxMemoLength(common.NoAddress)+1)
	cases := []struct {
		name string
		ixs  []rpc.RPCInstruction
		want string
	}{
		{"no memo", []rpc.RPCInstruction{transfer}, ""},
		{"v2 memo", []rpc.RPCInstruction{transfer, ix(kMemoV2, nil, memoData("=:BTC.BTC:x"))}, "=:BTC.BTC:x"},
		{"v1 memo", []rpc.RPCInstruction{ix(kMemoV1, nil, memoData("=:BTC.BTC:y")), transfer}, "=:BTC.BTC:y"},
		{"memo before transfer", []rpc.RPCInstruction{ix(kMemoV2, nil, memoData("m")), transfer}, "m"},
		{"two memos", []rpc.RPCInstruction{ix(kMemoV2, nil, memoData("a")), transfer, ix(kMemoV1, nil, memoData("b"))}, ""},
		{"undecodable memo", []rpc.RPCInstruction{transfer, ix(kMemoV2, nil, "0OIl")}, ""},
		{"invalid utf8 memo", []rpc.RPCInstruction{transfer, ix(kMemoV2, nil, base58.Encode([]byte{0xff, 0xfe}))}, ""},
		{"memo too long", []rpc.RPCInstruction{transfer, ix(kMemoV2, nil, memoData(long))}, ""},
		{"memo at the limit", []rpc.RPCInstruction{transfer, ix(kMemoV2, nil, memoData(long[1:]))}, long[1:]},
	}
	for _, tc := range cases {
		item := s.getTxInItem(txWith(keys, tc.ixs...), 100, vaults(tVault))
		require.NotNil(t, item, tc.name)
		require.Equal(t, tc.want, item.Memo, tc.name)
	}
}

// S2/S9: token programs and inner instructions are never credited.
func TestGetTxInItemIgnoresTokenAndCPI(t *testing.T) {
	s := newItemScanner()
	token := txWith(keys, ix(kToken, []int{kSender, kVault}, transferData(1_000_000_000)))
	require.Nil(t, s.getTxInItem(token, 100, vaults(tVault)))

	inner := txWith(keys, ix(kMemoV2, nil, memoData("x")))
	inner.Meta.InnerInstructions = []interface{}{map[string]interface{}{"index": 0, "instructions": []interface{}{map[string]interface{}{"programIdIndex": kSystem, "accounts": []int{kSender, kVault}, "data": transferData(1_000_000_000)}}}}
	require.Nil(t, s.getTxInItem(inner, 100, vaults(tVault)))
}

// S3: out-of-range or negative indexes never panic.
func TestGetTxInItemBadIndexes(t *testing.T) {
	s := newItemScanner()
	for _, tx := range []*rpc.TransactionResult{
		txWith(keys, ix(-1, []int{kSender, kVault}, transferData(1_000_000_000))),
		txWith(keys, ix(99, []int{kSender, kVault}, transferData(1_000_000_000))),
		txWith(keys, ix(kSystem, []int{-1, kVault}, transferData(1_000_000_000))),
		txWith(keys, ix(kSystem, []int{kSender, 99}, transferData(1_000_000_000))),
		txWith(keys, ix(kSystem, []int{kSender}, transferData(1_000_000_000))),
		txWith(nil, ix(0, nil, "")),
	} {
		require.NotPanics(t, func() { require.Nil(t, s.getTxInItem(tx, 100, vaults(tVault))) })
	}
	require.Nil(t, s.getTxInItem(nil, 100, vaults(tVault)))
	noMeta := txWith(keys, ix(kSystem, []int{kSender, kVault}, transferData(1)))
	noMeta.Meta = nil
	require.Nil(t, s.getTxInItem(noMeta, 100, vaults(tVault)))
}

// S12/88459a9dc: below the dust threshold (0.001 SOL) is ignored; max uint64
// lamports does not overflow.
func TestGetTxInItemDustAndMaxAmount(t *testing.T) {
	s := newItemScanner()
	dust := txWith(keys, ix(kSystem, []int{kSender, kVault}, transferData(999_999)))
	require.Nil(t, s.getTxInItem(dust, 100, vaults(tVault)))
	atDust := txWith(keys, ix(kSystem, []int{kSender, kVault}, transferData(1_000_000)))
	require.NotNil(t, s.getTxInItem(atDust, 100, vaults(tVault)))
	maxTx := txWith(keys, ix(kSystem, []int{kSender, kVault}, transferData(^uint64(0))))
	item := s.getTxInItem(maxTx, 100, vaults(tVault))
	require.NotNil(t, item)
	require.Equal(t, (^uint64(0))/10, item.Coins[0].Amount.Uint64())
}

// 7c297420a: the vault may only be reachable through an address lookup table.
func TestGetTxInItemLoadedAddress(t *testing.T) {
	s := newItemScanner()
	tx := txWith([]string{tSender, tSystemProgram},
		ix(1, []int{0, 2}, transferData(1_000_000_000)),
	)
	tx.Meta.LoadedAddresses = rpc.RPCAddrList{Writable: []interface{}{tVault}}
	item := s.getTxInItem(tx, 100, vaults(tVault))
	require.NotNil(t, item)
	require.Equal(t, tVault, item.To)
}

// The observed tx id is the exact base58 signature, including 86 characters.
func TestGetTxInItem86CharSignature(t *testing.T) {
	s := newItemScanner()
	b := make([]byte, 64)
	b[2] = 3
	for i := 3; i < 64; i++ {
		b[i] = byte(i * 13)
	}
	sig := base58.Encode(b)
	require.Len(t, sig, 86)
	tx := txWith(keys, ix(kSystem, []int{kSender, kVault}, transferData(1_000_000_000)))
	tx.Transaction.Signatures = []string{sig}
	item := s.getTxInItem(tx, 100, vaults(tVault))
	require.NotNil(t, item)
	require.Equal(t, sig, item.Tx)

	tx.Transaction.Signatures = []string{"not-a-signature"}
	require.Nil(t, s.getTxInItem(tx, 100, vaults(tVault)))
}
