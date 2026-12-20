package tss

import (
	"encoding/base64"
	"fmt"
	"io"
	"math/big"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	tsslibcommon "gitlab.com/thorchain/tss/tss-lib-private.git/v3/common"

	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/common"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/keysign"
	mcommon "gitlab.com/mayachain/mayanode/common"
)

func newTestTssServer() *TssServer {
	return &TssServer{
		logger: zerolog.New(io.Discard),
	}
}

// TestBatchSignatureOrdering tests that signatures are correctly paired with messages
// regardless of the order they are provided in. This is critical for preventing the
// signature ordering bug documented in docs/debug/dash-nullfail-signature-ordering-bug.md
func TestBatchSignatureOrdering(t *testing.T) {
	tssSrv := newTestTssServer()

	// Create test messages
	msg1 := []byte("first message to sign")
	msg2 := []byte("second message to sign")

	// Convert to hash ints
	hash1, err := common.MsgToHashInt(msg1, mcommon.SigningAlgoSecp256k1)
	require.NoError(t, err)
	hash2, err := common.MsgToHashInt(msg2, mcommon.SigningAlgoSecp256k1)
	require.NoError(t, err)

	// Create mock signatures with the message hash in the M field
	sig1 := &tsslibcommon.SignatureData{
		M:         hash1.Bytes(),
		R:         big.NewInt(111).Bytes(),
		S:         big.NewInt(222).Bytes(),
		Signature: nil,
	}

	sig2 := &tsslibcommon.SignatureData{
		M:         hash2.Bytes(),
		R:         big.NewInt(333).Bytes(),
		S:         big.NewInt(444).Bytes(),
		Signature: nil,
	}

	// Test Case 1: Messages and signatures in same order
	t.Run("same_order", func(t *testing.T) {
		result := verifyBatchPairing(t, tssSrv, [][]byte{msg1, msg2}, []*tsslibcommon.SignatureData{sig1, sig2})

		// Verify correct pairing
		assert.Equal(t, base64.StdEncoding.EncodeToString(msg1), result[0].Msg)
		assert.Equal(t, base64.StdEncoding.EncodeToString(big.NewInt(111).Bytes()), result[0].R)
		assert.Equal(t, base64.StdEncoding.EncodeToString(msg2), result[1].Msg)
		assert.Equal(t, base64.StdEncoding.EncodeToString(big.NewInt(333).Bytes()), result[1].R)
	})

	// Test Case 2: Messages and signatures in opposite order (THE BUG SCENARIO)
	t.Run("opposite_order", func(t *testing.T) {
		result := verifyBatchPairing(t, tssSrv, [][]byte{msg2, msg1}, []*tsslibcommon.SignatureData{sig1, sig2})

		// Verify correct pairing (should still match sig1 with msg1, sig2 with msg2)
		assert.Equal(t, base64.StdEncoding.EncodeToString(msg1), result[0].Msg)
		assert.Equal(t, base64.StdEncoding.EncodeToString(big.NewInt(111).Bytes()), result[0].R)
		assert.Equal(t, base64.StdEncoding.EncodeToString(msg2), result[1].Msg)
		assert.Equal(t, base64.StdEncoding.EncodeToString(big.NewInt(333).Bytes()), result[1].R)
	})

	// Test Case 3: Signatures in opposite order
	t.Run("reversed_signatures", func(t *testing.T) {
		result := verifyBatchPairing(t, tssSrv, [][]byte{msg1, msg2}, []*tsslibcommon.SignatureData{sig2, sig1})

		// Verify correct pairing (should still match by content)
		assert.Equal(t, base64.StdEncoding.EncodeToString(msg2), result[0].Msg)
		assert.Equal(t, base64.StdEncoding.EncodeToString(big.NewInt(333).Bytes()), result[0].R)
		assert.Equal(t, base64.StdEncoding.EncodeToString(msg1), result[1].Msg)
		assert.Equal(t, base64.StdEncoding.EncodeToString(big.NewInt(111).Bytes()), result[1].R)
	})
}

// TestBatchSignatureOrderingMultipleMessages tests with more messages (simulates real UTXO signing)
func TestBatchSignatureOrderingMultipleMessages(t *testing.T) {
	tssSrv := newTestTssServer()

	// Create 5 messages (simulating 5-UTXO transaction)
	messages := make([][]byte, 5)
	signatures := make([]*tsslibcommon.SignatureData, 5)

	for i := 0; i < 5; i++ {
		msg := []byte(fmt.Sprintf("message %d", i))
		messages[i] = msg

		hash, err := common.MsgToHashInt(msg, mcommon.SigningAlgoSecp256k1)
		require.NoError(t, err)

		signatures[i] = &tsslibcommon.SignatureData{
			M: hash.Bytes(),
			R: big.NewInt(int64(1000 + i)).Bytes(),
			S: big.NewInt(int64(2000 + i)).Bytes(),
		}
	}

	// Test with random permutation
	t.Run("random_permutation", func(t *testing.T) {
		result := verifyBatchPairing(t, tssSrv, [][]byte{messages[2], messages[0], messages[4], messages[1], messages[3]}, signatures)

		// Each signature should still match its original message
		for i := 0; i < 5; i++ {
			msg := messages[i]
			expectedMsg := base64.StdEncoding.EncodeToString(msg)
			expectedR := base64.StdEncoding.EncodeToString(big.NewInt(int64(1000 + i)).Bytes())

			found := false
			for _, res := range result {
				if res.Msg == expectedMsg {
					assert.Equal(t, expectedR, res.R, "Signature R should match for message %d", i)
					found = true
					break
				}
			}
			assert.True(t, found, "Message %d should be in results", i)
		}
	})
}

// TestBatchSignatureMismatch tests that mismatched signatures are detected
func TestBatchSignatureMismatch(t *testing.T) {
	tssSrv := newTestTssServer()

	msg1 := []byte("message 1")
	msg2 := []byte("message 2")
	msg3 := []byte("message 3")

	hash1, _ := common.MsgToHashInt(msg1, mcommon.SigningAlgoSecp256k1)
	hash2, _ := common.MsgToHashInt(msg2, mcommon.SigningAlgoSecp256k1)
	hash3, _ := common.MsgToHashInt(msg3, mcommon.SigningAlgoSecp256k1)

	sig1 := &tsslibcommon.SignatureData{
		M: hash1.Bytes(),
		R: big.NewInt(100).Bytes(),
		S: big.NewInt(200).Bytes(),
	}
	sig2 := &tsslibcommon.SignatureData{
		M: hash2.Bytes(),
		R: big.NewInt(300).Bytes(),
		S: big.NewInt(400).Bytes(),
	}
	// Signature for msg3 but we only have msg1 and msg2
	sig3 := &tsslibcommon.SignatureData{
		M: hash3.Bytes(),
		R: big.NewInt(500).Bytes(),
		S: big.NewInt(600).Bytes(),
	}

	resp := tssSrv.batchSignatures(mcommon.SigningAlgoSecp256k1, []*tsslibcommon.SignatureData{sig1, sig2, sig3}, [][]byte{msg1, msg2})
	require.Equal(t, common.Fail, resp.Status)
	assert.Empty(t, resp.Signatures)
}

// verifyBatchPairing proxies to the real batchSignatures to keep the test logic identical.
func verifyBatchPairing(t *testing.T, srv *TssServer, msgsToSign [][]byte, sigs []*tsslibcommon.SignatureData) []keysign.Signature {
	t.Helper()

	resp := srv.batchSignatures(mcommon.SigningAlgoSecp256k1, sigs, msgsToSign)
	require.Equal(t, common.Success, resp.Status)
	require.Len(t, resp.Signatures, len(msgsToSign))

	return resp.Signatures
}
