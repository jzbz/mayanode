package types

import (
	"crypto/ed25519"
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/require"
	. "gopkg.in/check.v1"
)

type TransactionTestSuite struct{}

var _ = Suite(&TransactionTestSuite{})

const testBlockhash = "9rAtxuhtKn8qagc3UtZFyhLrw5zkh6etv43TibaXuSKo"

func (s *TransactionTestSuite) TestNewTransferTransaction(c *C) {
	from := MustPublicKeyFromString("9aE476sH92Vz7DMPyq5WLPkrKWivxeuTKEFKd2sZZcde")
	to := MustPublicKeyFromString("HEhDGuxaxGr9LuNtBdvbX2uggyAKoxYgHFaAiqxVu8UY")
	memo := "test memo"

	tx := NewTransferTransaction(from, to, 10_000_000, memo, testBlockhash)

	c.Assert(len(tx.Signatures), Equals, 1)
	c.Assert(len(tx.Signatures[0]), Equals, 64)

	c.Assert(len(tx.Message.Accounts), Equals, 4)
	c.Assert(tx.Message.Accounts[0], DeepEquals, from)
	c.Assert(tx.Message.Accounts[1], DeepEquals, to)
	c.Assert(tx.Message.Accounts[2], DeepEquals, SystemProgramID)
	c.Assert(tx.Message.Accounts[3], DeepEquals, MemoProgramID)

	c.Assert(tx.Message.Header.NumRequireSignatures, Equals, uint8(1))
	c.Assert(tx.Message.Header.NumReadonlySignedAccounts, Equals, uint8(0))
	c.Assert(tx.Message.Header.NumReadonlyUnsignedAccounts, Equals, uint8(2))

	c.Assert(len(tx.Message.Instructions), Equals, 2)
	c.Assert(tx.Message.Instructions[0].ProgramIDIndex, Equals, 3)
	c.Assert(tx.Message.Instructions[0].Accounts, DeepEquals, []int{0})
	c.Assert(tx.Message.Instructions[0].Data, DeepEquals, []byte(memo))
	c.Assert(tx.Message.Instructions[1].ProgramIDIndex, Equals, 2)
	c.Assert(tx.Message.Instructions[1].Accounts, DeepEquals, []int{0, 1})
	c.Assert(binary.LittleEndian.Uint32(tx.Message.Instructions[1].Data[0:4]), Equals, uint32(2))
	c.Assert(binary.LittleEndian.Uint64(tx.Message.Instructions[1].Data[4:12]), Equals, uint64(10_000_000))

	c.Assert(tx.Message.RecentBlockHash, Equals, testBlockhash)

	// a legacy message with one required signature starts with a non-zero byte
	msg, err := tx.Message.Serialize()
	c.Assert(err, IsNil)
	c.Assert(msg[0], Equals, byte(1))
}

func (s *TransactionTestSuite) TestNewTransaction(c *C) {
	header := MessageHeader{NumRequireSignatures: 2, NumReadonlyUnsignedAccounts: 1}
	tx := NewTransaction(NewMessage(header, nil, "", nil))
	c.Assert(len(tx.Signatures), Equals, 2)
	for _, sig := range tx.Signatures {
		c.Assert(len(sig), Equals, 64)
	}
}

func (s *TransactionTestSuite) TestTransactionSerialize(c *C) {
	from := MustPublicKeyFromString("9aE476sH92Vz7DMPyq5WLPkrKWivxeuTKEFKd2sZZcde")
	to := MustPublicKeyFromString("HEhDGuxaxGr9LuNtBdvbX2uggyAKoxYgHFaAiqxVu8UY")
	tx := NewTransferTransaction(from, to, 1000, "memo", testBlockhash)
	data, err := tx.Serialize()
	c.Assert(err, IsNil)
	c.Assert(data[0], Equals, byte(1)) // one signature
	c.Assert(len(data) <= MaxTransactionSize, Equals, true)
}

func (s *TransactionTestSuite) TestTransactionSerializeSignatureMismatch(c *C) {
	header := MessageHeader{NumRequireSignatures: 1}
	msg := NewMessage(header, nil, "11111111111111111111111111111111", nil)
	tx := Transaction{Signatures: []Signature{make([]byte, 64), make([]byte, 64)}, Message: msg}
	_, err := tx.Serialize()
	c.Assert(err, ErrorMatches, "invalid number of signatures")
}

func (s *TransactionTestSuite) TestTransactionSerializeInvalidBlockHash(c *C) {
	tx := NewTransaction(NewMessage(MessageHeader{NumRequireSignatures: 1}, nil, "not-valid-base58!!!", nil))
	_, err := tx.Serialize()
	c.Assert(err, NotNil)
}

func (s *TransactionTestSuite) TestAddSignatureAndVerify(c *C) {
	pub, priv, err := ed25519.GenerateKey(nil)
	c.Assert(err, IsNil)
	pubKey, err := PublicKeyFromBytes(pub)
	c.Assert(err, IsNil)

	msg := NewMessage(MessageHeader{NumRequireSignatures: 1}, []PublicKey{pubKey}, "11111111111111111111111111111111", nil)
	tx := NewTransaction(msg)
	msgData, err := msg.Serialize()
	c.Assert(err, IsNil)
	sig := ed25519.Sign(priv, msgData)

	c.Assert(tx.AddSignature(sig), IsNil)
	c.Assert([]byte(tx.Signatures[0]), DeepEquals, sig)
}

func (s *TransactionTestSuite) TestAddSignatureNoMatch(c *C) {
	pub1, _, err := ed25519.GenerateKey(nil)
	c.Assert(err, IsNil)
	_, priv2, err := ed25519.GenerateKey(nil)
	c.Assert(err, IsNil)
	pubKey1, err := PublicKeyFromBytes(pub1)
	c.Assert(err, IsNil)

	msg := NewMessage(MessageHeader{NumRequireSignatures: 1}, []PublicKey{pubKey1}, "11111111111111111111111111111111", nil)
	tx := NewTransaction(msg)
	msgData, err := msg.Serialize()
	c.Assert(err, IsNil)
	c.Assert(tx.AddSignature(ed25519.Sign(priv2, msgData)), ErrorMatches, "no matching signer")
}

func (s *TransactionTestSuite) TestVerifySignatureOutOfRange(c *C) {
	tx := NewTransaction(Message{Header: MessageHeader{NumRequireSignatures: 1}, RecentBlockHash: testBlockhash})
	c.Assert(tx.verifySignature(0, make([]byte, 64)), Equals, false)
}

func TestNewTransferTransactionOmitsEmptyMemoInstruction(t *testing.T) {
	from := MustPublicKeyFromString("E6wak7XKQtXVS8DqRRFnhToht7Grdz7BHWMQaCdJdaqc")
	to := MustPublicKeyFromString("2YpsG3TShyPDPWbtU5hTtGpb5XbKDQqaWVspVdWVaJSc")

	tx := NewTransferTransaction(from, to, 63_000_020, "", testBlockhash)

	require.Len(t, tx.Message.Accounts, 3)
	require.Equal(t, uint8(1), tx.Message.Header.NumReadonlyUnsignedAccounts)
	require.Len(t, tx.Message.Instructions, 1)
	require.Equal(t, 2, tx.Message.Instructions[0].ProgramIDIndex)
	require.Equal(t, []int{0, 1}, tx.Message.Instructions[0].Accounts)
	require.Equal(t, uint64(63_000_020), binary.LittleEndian.Uint64(tx.Message.Instructions[0].Data[4:12]))
}
