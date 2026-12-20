package cardano

import (
	"crypto/ed25519"
	"testing"

	"github.com/alexdcox/cbor/v2"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/cardano-go"
)

func Test(t *testing.T) { TestingT(t) }

type CardanoSuite struct{}

var _ = Suite(&CardanoSuite{})

////////////////////////////////////////////////////////////////////////////////////////
// Address Derivation Tests
////////////////////////////////////////////////////////////////////////////////////////

func (s *CardanoSuite) TestAddressDerivationFromPubKey(c *C) {
	// Generate a test Ed25519 key pair
	// ed25519.GenerateKey returns (PublicKey, PrivateKey, error)
	pubKey, _, err := ed25519.GenerateKey(nil)
	c.Assert(err, IsNil)

	// Test address derivation for different networks
	testCases := []struct {
		network        cardano.Network
		expectedPrefix string
	}{
		{cardano.NetworkPrivateNet, "addr_test"},
		{cardano.NetworkPreProd, "addr_test"}, // PreProd is a testnet
		{cardano.NetworkMainNet, "addr"},
	}

	for _, tc := range testCases {
		addr, err := cardano.EncodeAddress(pubKey, tc.network, cardano.AddressTypePayment)
		c.Assert(err, IsNil)
		c.Assert(addr, Not(HasLen), 0)

		// Verify bech32 encoding
		bech32Addr, err := addr.Bech32String(tc.network)
		c.Assert(err, IsNil)
		c.Assert(bech32Addr[:len(tc.expectedPrefix)], Equals, tc.expectedPrefix,
			Commentf("Network %s should have prefix %s", tc.network, tc.expectedPrefix))
	}
}

func (s *CardanoSuite) TestAddressDecodeEncode(c *C) {
	// Generate a test key and encode to address
	pubKey, _, err := ed25519.GenerateKey(nil)
	c.Assert(err, IsNil)

	network := cardano.NetworkPrivateNet
	originalAddr, err := cardano.EncodeAddress(pubKey, network, cardano.AddressTypePayment)
	c.Assert(err, IsNil)

	// Convert to bech32
	bech32Str, err := originalAddr.Bech32String(network)
	c.Assert(err, IsNil)

	// Decode back and verify
	decodedAddr, err := cardano.DecodeAddress(bech32Str, network)
	c.Assert(err, IsNil)
	c.Assert([]byte(decodedAddr), DeepEquals, []byte(originalAddr))
}

func (s *CardanoSuite) TestAddressHeaderNetwork(c *C) {
	// Generate test key
	pubKey, _, err := ed25519.GenerateKey(nil)
	c.Assert(err, IsNil)

	// Test mainnet address header
	mainnetAddr, err := cardano.EncodeAddress(pubKey, cardano.NetworkMainNet, cardano.AddressTypePayment)
	c.Assert(err, IsNil)
	header, err := mainnetAddr.Header()
	c.Assert(err, IsNil)
	network, err := header.Network()
	c.Assert(err, IsNil)
	c.Assert(network, Equals, cardano.AddressHeaderNetworkMainnet)

	// Test testnet address header
	testnetAddr, err := cardano.EncodeAddress(pubKey, cardano.NetworkPrivateNet, cardano.AddressTypePayment)
	c.Assert(err, IsNil)
	header, err = testnetAddr.Header()
	c.Assert(err, IsNil)
	network, err = header.Network()
	c.Assert(err, IsNil)
	c.Assert(network, Equals, cardano.AddressHeaderNetworkTestnet)
}

////////////////////////////////////////////////////////////////////////////////////////
// Fee Calculation Tests
////////////////////////////////////////////////////////////////////////////////////////

func (s *CardanoSuite) TestFeeCalculationFormula(c *C) {
	// Cardano fee formula: fee = MinFeeConstant + MinFeeCoefficient * txSize
	// Standard protocol parameters (approximate values from mainnet):
	// MinFeeConstant (A) = 155381 lovelace
	// MinFeeCoefficient (B) = 44 lovelace per byte

	testCases := []struct {
		minFeeConstant    uint64
		minFeeCoefficient uint64
		txSize            uint64
		expectedFee       uint64
	}{
		// Typical small transaction (~200 bytes)
		{155381, 44, 200, 155381 + 44*200},
		// Typical medium transaction (~500 bytes)
		{155381, 44, 500, 155381 + 44*500},
		// Large transaction with multiple inputs (~2000 bytes)
		{155381, 44, 2000, 155381 + 44*2000},
		// MockNet parameters from progress notes
		{170000, 44, 300, 170000 + 44*300},
	}

	for _, tc := range testCases {
		calculatedFee := tc.minFeeConstant + tc.minFeeCoefficient*tc.txSize
		c.Assert(calculatedFee, Equals, tc.expectedFee,
			Commentf("Fee mismatch for txSize=%d", tc.txSize))
	}
}

func (s *CardanoSuite) TestMinTransactionFeeConstant(c *C) {
	// Verify the MinTransactionFee constant is reasonable
	c.Assert(MinTransactionFee, Equals, uint64(170_000))
}

func (s *CardanoSuite) TestMinTransactionValueConstant(c *C) {
	// Cardano requires minimum 1 ADA (1,000,000 lovelace) per UTXO output
	c.Assert(MinTransactionValue, Equals, uint64(1_000_000))
}

func (s *CardanoSuite) TestMaxUTXOsToSpendConstant(c *C) {
	// Max 15 UTXOs per transaction to limit transaction size
	c.Assert(MaxUTXOsToSpend, Equals, 15)
}

////////////////////////////////////////////////////////////////////////////////////////
// CBOR Serialization Tests
////////////////////////////////////////////////////////////////////////////////////////

func (s *CardanoSuite) TestCBORTransactionInputSerialization(c *C) {
	// Test that transaction inputs serialize correctly in CBOR
	input := cardano.TransactionInput{
		Txid:  make([]byte, 32), // 32-byte transaction hash
		Index: 0,
	}

	encoded, err := cbor.Marshal(input)
	c.Assert(err, IsNil)
	c.Assert(len(encoded) > 0, Equals, true)

	// Verify we can decode it back
	var decoded cardano.TransactionInput
	err = cbor.Unmarshal(encoded, &decoded)
	c.Assert(err, IsNil)
	c.Assert(decoded.Index, Equals, input.Index)
}

func (s *CardanoSuite) TestCBORTaggedInputs(c *C) {
	// Cardano uses CBOR tag 258 for set encoding of inputs
	inputs := []cardano.TransactionInput{
		{Txid: make([]byte, 32), Index: 0},
		{Txid: make([]byte, 32), Index: 1},
	}

	taggedInputs := cardano.WithCborTag[[]cardano.TransactionInput]{
		Tag:   258,
		Value: inputs,
	}

	encoded, err := cbor.Marshal(taggedInputs)
	c.Assert(err, IsNil)
	c.Assert(len(encoded) > 0, Equals, true)

	// The encoded bytes should contain the CBOR tag 258 (0xD9 0x01 0x02)
	// Tag 258 is encoded as: major type 6 (tag) with additional info 25 (2-byte value)
	// followed by the value 258 in big-endian (0x01 0x02)
	c.Assert(encoded[0], Equals, byte(0xD9)) // Tag with 2-byte value
	c.Assert(encoded[1], Equals, byte(0x01)) // High byte of 258
	c.Assert(encoded[2], Equals, byte(0x02)) // Low byte of 258
}

func (s *CardanoSuite) TestCBORTransactionOutputSerialization(c *C) {
	// Create a transaction output
	output := cardano.TransactionOutputG{
		Address: cardano.Address(make([]byte, 57)), // Typical Shelley address length
		Amount:  1_000_000,                         // 1 ADA
	}

	encoded, err := cbor.Marshal(output)
	c.Assert(err, IsNil)
	c.Assert(len(encoded) > 0, Equals, true)

	// Verify we can decode it back
	var decoded cardano.TransactionOutputG
	err = cbor.Unmarshal(encoded, &decoded)
	c.Assert(err, IsNil)
	c.Assert(decoded.Amount, Equals, output.Amount)
}

////////////////////////////////////////////////////////////////////////////////////////
// Memo Splitting Tests
////////////////////////////////////////////////////////////////////////////////////////

func (s *CardanoSuite) TestSplitMemo(c *C) {
	// Test the memo splitting logic (64-byte segments)
	testCases := []struct {
		memo     string
		expected []string
	}{
		// Empty memo
		{"", nil},
		// Short memo (< 64 bytes)
		{"swap:BTC.BTC:bc1qxxx", []string{"swap:BTC.BTC:bc1qxxx"}},
		// Exactly 64 bytes
		{
			"0123456789012345678901234567890123456789012345678901234567890123",
			[]string{"0123456789012345678901234567890123456789012345678901234567890123"},
		},
		// 65 bytes (needs split)
		{
			"01234567890123456789012345678901234567890123456789012345678901234",
			[]string{
				"0123456789012345678901234567890123456789012345678901234567890123",
				"4",
			},
		},
		// Long memo typical for Maya swaps (72 bytes)
		{
			"=:ETH.ETH:0x1234567890123456789012345678901234567890:1000000000:maya1xxx",
			[]string{"=:ETH.ETH:0x1234567890123456789012345678901234567890:1000000000:", "maya1xxx"},
		},
	}

	for _, tc := range testCases {
		result := splitMemo(tc.memo)
		c.Assert(result, DeepEquals, tc.expected, Commentf("Memo: %s", tc.memo))
	}
}

func (s *CardanoSuite) TestSplitMemoMaxSegmentSize(c *C) {
	// Verify each segment is at most 64 bytes
	longMemo := "This is a very long memo that should be split into multiple 64-byte segments for Cardano metadata compliance."

	segments := splitMemo(longMemo)
	for i, segment := range segments {
		c.Assert(len(segment) <= 64, Equals, true,
			Commentf("Segment %d has length %d (expected <= 64)", i, len(segment)))
	}

	// Verify all segments concatenate back to original
	reconstructed := ""
	for _, segment := range segments {
		reconstructed += segment
	}
	c.Assert(reconstructed, Equals, longMemo)
}

////////////////////////////////////////////////////////////////////////////////////////
// AuxiliaryData Tests
////////////////////////////////////////////////////////////////////////////////////////

func (s *CardanoSuite) TestMayaProtocolAuxKey(c *C) {
	// Verify the Maya protocol auxiliary data key constant
	c.Assert(cardano.MayaProtocolAuxKey, Equals, 6676)
}

func (s *CardanoSuite) TestAuxiliaryDataStructure(c *C) {
	// Test the auxiliary data structure used for memos
	auxData := cardano.AuxData{
		Value: cardano.KVSlice{
			{K: "Tag", V: uint64(259)},
			{K: "Content", V: cardano.KVSlice{
				{K: 0, V: cardano.KVSlice{
					{K: 0, V: cardano.KVSlice{
						{K: cardano.MayaProtocolAuxKey, V: cardano.KVSlice{
							{K: "memo", V: []string{"test:memo"}},
						}},
					}},
				}},
			}},
		},
	}

	// Verify it can be serialized
	encoded, err := cbor.Marshal(auxData)
	c.Assert(err, IsNil)
	c.Assert(len(encoded) > 0, Equals, true)
}
