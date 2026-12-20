package types

import (
	"crypto/ed25519"
	"fmt"
)

////////////////////////////////////////////////////////////////////////////////////////
// transaction.go contains the structs and functions to serialize a solana transaction
////////////////////////////////////////////////////////////////////////////////////////

// MaxTransactionSize is the maximum size of a serialized Solana transaction
// (IPv6 MTU minus headers).
const MaxTransactionSize = 1232

type Signature []byte

type Transaction struct {
	Signatures []Signature
	Message    Message
}

// NewTransferTransaction builds a legacy transaction, signed by from, that
// transfers lamports from from to to with an optional memo (Memo v2, signed by
// from). from and to must differ.
func NewTransferTransaction(from, to PublicKey, lamports uint64, memo, recentBlockHash string) Transaction {
	accountKeys := []PublicKey{from, to, SystemProgramID}
	instructions := make([]CompiledInstruction, 0, 2)

	if memo != "" {
		accountKeys = append(accountKeys, MemoProgramID)
		// memo first, then the transfer
		instructions = append(instructions, NewCompiledInstruction(3, []int{0}, []byte(memo)))
	}

	// Transfer instruction: program index 2 (system program), account 0 (the
	// vault, signer) to account 1 (the recipient).
	instructions = append(instructions, NewCompiledTransferInstruction(2, 0, 1, lamports))

	header := MessageHeader{
		NumRequireSignatures:        1,
		NumReadonlySignedAccounts:   0,
		NumReadonlyUnsignedAccounts: uint8(len(accountKeys) - 2),
	}

	message := NewMessage(header, accountKeys, recentBlockHash, instructions)
	return NewTransaction(message)
}

func NewTransaction(message Message) Transaction {
	signatures := make([]Signature, 0, message.Header.NumRequireSignatures)
	for i := uint8(0); i < message.Header.NumRequireSignatures; i++ {
		signatures = append(signatures, make([]byte, 64))
	}
	return Transaction{
		Signatures: signatures,
		Message:    message,
	}
}

func (tx *Transaction) Serialize() ([]byte, error) {
	if len(tx.Signatures) != int(tx.Message.Header.NumRequireSignatures) {
		return nil, fmt.Errorf("invalid number of signatures")
	}

	signatureCount := UintToVarLenBytes(uint64(len(tx.Signatures)))
	messageData, err := tx.Message.Serialize()
	if err != nil {
		return nil, err
	}

	output := make([]byte, 0, len(signatureCount)+len(tx.Signatures)*64+len(messageData))
	output = append(output, signatureCount...)
	for _, sig := range tx.Signatures {
		output = append(output, sig...)
	}
	output = append(output, messageData...)

	return output, nil
}

func (tx *Transaction) AddSignature(sig []byte) error {
	for i := 0; i < int(tx.Message.Header.NumRequireSignatures); i++ {
		if tx.verifySignature(i, sig) {
			tx.Signatures[i] = sig
			return nil
		}
	}
	return fmt.Errorf("no matching signer")
}

func (tx *Transaction) verifySignature(acctIdx int, sig []byte) bool {
	if acctIdx >= len(tx.Message.Accounts) {
		return false
	}
	data, err := tx.Message.Serialize()
	if err != nil {
		return false
	}
	a := tx.Message.Accounts[acctIdx]

	return ed25519.Verify(a.Bytes(), data, sig)
}
