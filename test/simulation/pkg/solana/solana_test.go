package solana

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
	"strings"
	"testing"

	"github.com/mr-tron/base58"

	"gitlab.com/mayachain/mayanode/common"
	ed25519hd "gitlab.com/mayachain/mayanode/common/crypto/ed25519"
)

func TestBuildTransferMessage(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	from := base58.Encode(pub)
	to := base58.Encode(make([]byte, 31)) // invalid: 31 bytes
	if _, err = BuildTransferMessage(from, to, 1, "", systemProgramID); err == nil {
		t.Fatal("expected error for a 31-byte destination")
	}
	toPub, _, _ := ed25519.GenerateKey(nil)
	to = base58.Encode(toPub)
	blockhash := base58.Encode(make([]byte, 32))

	msg, err := BuildTransferMessage(from, to, 1_234_567, "=:BTC.BTC:bc1q", blockhash)
	if err != nil {
		t.Fatal(err)
	}
	// header: 1 signer, 0 read-only signed, 2 read-only unsigned (system, memo)
	if msg[0] != 1 || msg[1] != 0 || msg[2] != 2 || msg[3] != 4 {
		t.Fatalf("bad header/key count: %v", msg[:4])
	}
	if base58.Encode(msg[4:36]) != from || base58.Encode(msg[36:68]) != to {
		t.Fatal("bad account order")
	}
	if base58.Encode(msg[68:100]) != systemProgramID || base58.Encode(msg[100:132]) != memoProgramID {
		t.Fatal("bad program ids")
	}
	if msg[164] != 2 {
		t.Fatalf("expected 2 instructions, got %d", msg[164])
	}
	ix := msg[165:]
	if ix[0] != 2 || ix[1] != 2 || ix[2] != 0 || ix[3] != 1 || ix[4] != 12 {
		t.Fatalf("bad transfer instruction: %v", ix[:5])
	}
	if binary.LittleEndian.Uint32(ix[5:9]) != 2 || binary.LittleEndian.Uint64(ix[9:17]) != 1_234_567 {
		t.Fatal("bad transfer data")
	}
	if ix[17] != 3 || ix[18] != 0 || int(ix[19]) != len("=:BTC.BTC:bc1q") || string(ix[20:]) != "=:BTC.BTC:bc1q" {
		t.Fatal("bad memo instruction")
	}
	sig := ed25519.Sign(priv, msg)
	if !ed25519.Verify(pub, msg, sig) {
		t.Fatal("signature does not verify")
	}

	// without a memo the memo program is not referenced
	msg, err = BuildTransferMessage(from, to, 5, "", blockhash)
	if err != nil {
		t.Fatal(err)
	}
	if msg[2] != 1 || msg[3] != 3 {
		t.Fatalf("bad header without memo: %v", msg[:4])
	}
}

func TestShortVec(t *testing.T) {
	for _, tc := range []struct {
		n    int
		want []byte
	}{{0, []byte{0}}, {127, []byte{0x7f}}, {128, []byte{0x80, 1}}, {300, []byte{0xac, 2}}} {
		var buf bytes.Buffer
		writeShortVec(&buf, tc.n)
		if got := buf.Bytes(); string(got) != string(tc.want) {
			t.Fatalf("shortvec(%d) = %v, want %v", tc.n, got, tc.want)
		}
	}
}

// The mocknet solana service airdrops to the master mnemonic's SOL address
// (build/docker/docker-compose.yml SOL_MASTER_ADDR default).
func TestMasterAddressMatchesMocknetAirdrop(t *testing.T) {
	// same derivation as types.NewAccount (deriveEd25519PubKey)
	derived, err := ed25519hd.Ed25519.Derive()(strings.Repeat("master ", 23)+"notice", "", ed25519hd.HDPath)
	if err != nil {
		t.Fatal(err)
	}
	priv := ed25519hd.Ed25519.Generate()(derived)
	addr := common.Address(base58.Encode(priv.PubKey().Bytes()))
	if addr.String() != "AAH1XhfycX678et7Pjvwp1DMWnHpSP92wpJwV19MXHtX" {
		t.Fatalf("master SOL address %s does not match the mocknet airdrop address", addr)
	}
}
