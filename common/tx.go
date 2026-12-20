package common

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/blang/semver"
	"github.com/mr-tron/base58"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

type (
	// TxID is a string that can uniquely represent a transaction on different
	// block chain
	TxID string
	// TxIDs is a slice of TxID
	TxIDs []TxID
)

// BlankTxID represent blank
var BlankTxID = TxID("0000000000000000000000000000000000000000000000000000000000000000")

// regexIsCosmosIndexed matches a native tx hash with an appended message index,
// eg: DDFB48D1A6084FD41FE1D37BB5A950234F4AED3CF8036AED12633389BDC37DB9-1
// (per-message txIDs for multi-message MsgDeposit txs).
var regexIsCosmosIndexed = regexp.MustCompile(`^[0-9a-fA-F]{64}-[0-9]+$`)

// NewTxID parse the input hash as TxID
func NewTxID(hash string) (TxID, error) {
	// for cosmos tx hash with appended message index
	if len(hash) > 64 && regexIsCosmosIndexed.MatchString(hash) {
		return TxID(strings.ToUpper(hash)), nil
	}

	switch len(hash) {
	case 64:
		// do nothing
	case 66: // ETH check
		if !strings.HasPrefix(hash, "0x") {
			err := fmt.Errorf("txid error: must be 66 characters (got %d)", len(hash))
			return TxID(""), err
		}
	default:
		err := fmt.Errorf("txid error: must be 64 characters (got %d)", len(hash))
		return TxID(""), err
	}

	return TxID(strings.ToUpper(hash)), nil
}

// NewTxIDV136 parses the input hash as TxID from network version 1.136.0. It
// accepts everything NewTxID accepts, with the same result and error, and once
// SOL is activated also a Solana transaction signature: a canonical base58
// string that decodes to exactly 64 bytes (86 to 88 characters in practice).
// A Solana signature is returned unchanged, because base58 is case sensitive.
//
// Consensus code that parses a memo must call it only from network version
// 1.136.0 (see the memo parser), NewTxID before.
func NewTxIDV136(hash string) (TxID, error) {
	if SOLChain.IsActivated() && IsSOLTxSignature(hash) {
		return TxID(hash), nil
	}
	return NewTxID(hash)
}

// solSignatureBytes is the length of a Solana transaction signature (ed25519).
const solSignatureBytes = 64

// IsSOLTxSignature reports whether hash is a Solana transaction signature: a
// canonical base58 encoding of exactly 64 bytes. Its length is not fixed (a
// signature that starts with small bytes encodes to fewer characters), so it
// is checked by decoding.
func IsSOLTxSignature(hash string) bool {
	// 64 bytes encode to at most 88 base58 characters; a 64-character string
	// decodes to at most 47 bytes, so it is never a signature.
	if len(hash) <= 64 || len(hash) > 88 {
		return false
	}
	decoded, err := base58.Decode(hash)
	if err != nil || len(decoded) != solSignatureBytes {
		return false
	}
	return base58.Encode(decoded) == hash
}

// Equals check whether two TxID are the same
func (tx TxID) Equals(tx2 TxID) bool {
	return strings.EqualFold(tx.String(), tx2.String())
}

// TxIDEqualsV136 compares tx ids by the identity rules of chain: a SOL
// signature is case sensitive base58 and must match exactly. Every other chain
// keeps TxID.Equals.
func TxIDEqualsV136(chain Chain, tx, tx2 TxID) bool {
	if chain.Equals(SOLChain) {
		return tx.String() == tx2.String()
	}
	return tx.Equals(tx2)
}

// IsEmpty return true when the tx represent empty string
func (tx TxID) IsEmpty() bool {
	return strings.TrimSpace(tx.String()) == ""
}

// IsBlank returns true when the tx represents blank tx
func (tx TxID) IsBlank() bool {
	return tx.Equals(BlankTxID)
}

// String implement fmt.Stringer
func (tx TxID) String() string {
	return string(tx)
}

// Txs a list of Tx
type Txs []Tx

// GetRagnarokTx return a tx used for ragnarok
func GetRagnarokTx(chain Chain, fromAddr, toAddr Address) Tx {
	return Tx{
		Chain:       chain,
		ID:          BlankTxID,
		FromAddress: fromAddr,
		ToAddress:   toAddr,
		Coins: Coins{
			// used for ragnarok, so doesn't really matter
			NewCoin(BNBAsset, cosmos.OneUint()),
		},
		Gas: Gas{
			// used for ragnarok, so doesn't really matter
			NewCoin(BNBAsset, cosmos.OneUint()),
		},
		Memo: "Ragnarok",
	}
}

// NewTx create a new instance of Tx based on the input information
func NewTx(txID TxID, from, to Address, coins Coins, gas Gas, memo string) Tx {
	var chain Chain
	for _, coin := range coins {
		chain = coin.Asset.GetChain()
		break
	}
	return Tx{
		ID:          txID,
		Chain:       chain,
		FromAddress: from,
		ToAddress:   to,
		Coins:       coins,
		Gas:         gas,
		Memo:        memo,
	}
}

// Hash calculate a hash based on from address, coins and to address
func (tx Tx) Hash() string {
	str := fmt.Sprintf("%s|%s", tx.FromAddress, tx.ToAddress)
	return fmt.Sprintf("%X", sha256.Sum256([]byte(str)))
}

// String implement fmt.Stringer return a string representation of the tx
func (tx Tx) String() string {
	return fmt.Sprintf("%s: %s ==> %s (Memo: %s) %s (gas: %s)", tx.ID, tx.FromAddress, tx.ToAddress, tx.Memo, tx.Coins, tx.Gas)
}

// IsEmpty check whether the ID field is empty or not
func (tx Tx) IsEmpty() bool {
	return tx.ID.IsEmpty()
}

// Equals compare two Tx to see whether they represent the same Tx
// Note:
// 1) this method has a side effect , it is using coins.Equals to compare coins , which potentially will  change the order of coins in tx & tx2
// 2) for the places that are already using Equals , it can't be changed, continue to use Equals otherwise it will cause consensus failure on CHAOSNET
// Deprecated
func (tx Tx) Equals(tx2 Tx) bool {
	if !tx.ID.Equals(tx2.ID) {
		return false
	}
	if !tx.Chain.Equals(tx2.Chain) {
		return false
	}
	if !tx.FromAddress.Equals(tx2.FromAddress) {
		return false
	}
	if !tx.ToAddress.Equals(tx2.ToAddress) {
		return false
	}
	if !tx.Coins.Equals(tx2.Coins) {
		return false
	}
	if !tx.Gas.Equals(tx2.Gas) {
		return false
	}
	if !strings.EqualFold(tx.Memo, tx2.Memo) {
		return false
	}
	return true
}

// EqualsEx compare two Tx to see whether they represent the same Tx
// This method will not change the original tx & tx2
func (tx Tx) EqualsEx(tx2 Tx) bool {
	if !tx.ID.Equals(tx2.ID) {
		return false
	}
	if !tx.Chain.Equals(tx2.Chain) {
		return false
	}
	if !tx.FromAddress.Equals(tx2.FromAddress) {
		return false
	}
	if !tx.ToAddress.Equals(tx2.ToAddress) {
		return false
	}
	if !tx.Coins.EqualsEx(tx2.Coins) {
		return false
	}
	if !tx.Gas.Equals(tx2.Gas) {
		return false
	}
	if !strings.EqualFold(tx.Memo, tx2.Memo) {
		return false
	}
	return true
}

// EqualsExV136 is EqualsEx with the SOL tx id and the SOL and TRON addresses
// compared exactly (see AddressEqualsV136) and the memo compared exactly on
// every chain: a memo can name a SOL destination, so a case change of it is
// another valid account.
// Honest observers read the same memo bytes from the chain, so an exact match
// does not split their votes.
func (tx Tx) EqualsExV136(tx2 Tx) bool {
	if !tx.Chain.Equals(tx2.Chain) {
		return false
	}
	if !TxIDEqualsV136(tx.Chain, tx.ID, tx2.ID) {
		return false
	}
	if !AddressEqualsV136(tx.Chain, tx.FromAddress, tx2.FromAddress) {
		return false
	}
	if !AddressEqualsV136(tx.Chain, tx.ToAddress, tx2.ToAddress) {
		return false
	}
	if !tx.Coins.EqualsEx(tx2.Coins) {
		return false
	}
	if !tx.Gas.Equals(tx2.Gas) {
		return false
	}
	return tx.Memo == tx2.Memo
}

// Valid do some data sanity check , if the tx contains invalid information
// it will return an none nil error
func (tx Tx) Valid(version semver.Version) error {
	if tx.ID.IsEmpty() {
		return errors.New("Tx ID cannot be empty")
	}
	if tx.FromAddress.IsEmpty() {
		return errors.New("from address cannot be empty")
	}
	if tx.ToAddress.IsEmpty() {
		return errors.New("to address cannot be empty")
	}
	if tx.Chain.IsEmpty() {
		return errors.New("chain cannot be empty")
	}
	if len(tx.Coins) == 0 {
		return errors.New("must have at least 1 coin")
	}
	if err := tx.Coins.Valid(); err != nil {
		return err
	}
	if !tx.Chain.Equals(BASEChain) && len(tx.Gas) == 0 {
		return errors.New("must have at least 1 gas coin")
	}
	if err := tx.Gas.Valid(); err != nil {
		return err
	}

	maxMemoSize := constants.MaxMayaMemoSize
	// TODO: Remove on hardfork
	if version.LT(semver.MustParse("1.127.0")) { // zoly/guard-out-memo-len
		maxMemoSize = constants.MaxMayaMemoSizeV1
	}

	if len([]byte(tx.Memo)) > maxMemoSize {
		return fmt.Errorf("memo must not exceed %d bytes: %d", maxMemoSize, len([]byte(tx.Memo)))
	}
	return nil
}

func (tx Tx) ValidV1() error {
	return tx.Valid(semver.MustParse("0.0.0"))
}

// ToAttributes push all the tx fields into a slice of cosmos Attribute(key value pairs)
func (tx Tx) ToAttributes() []cosmos.Attribute {
	return []cosmos.Attribute{
		cosmos.NewAttribute("id", tx.ID.String()),
		cosmos.NewAttribute("chain", tx.Chain.String()),
		cosmos.NewAttribute("from", tx.FromAddress.String()),
		cosmos.NewAttribute("to", tx.ToAddress.String()),
		cosmos.NewAttribute("coin", tx.Coins.String()),
		cosmos.NewAttribute("memo", tx.Memo),
	}
}
