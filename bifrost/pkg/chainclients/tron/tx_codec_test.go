package tron

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

// java-tron fixture as returned by /wallet/createtransaction and
// /wallet/triggersmartcontract (visible=false: hex fields).
type fixtureTx struct {
	TxID    string `json:"txID"`
	RawData struct {
		Contract []struct {
			Parameter struct {
				Value struct {
					Amount          int64  `json:"amount"`
					OwnerAddress    string `json:"owner_address"`
					ToAddress       string `json:"to_address"`
					ContractAddress string `json:"contract_address"`
					Data            string `json:"data"`
					CallValue       int64  `json:"call_value"`
					CallTokenValue  int64  `json:"call_token_value"`
					TokenID         int64  `json:"token_id"`
				} `json:"value"`
				TypeURL string `json:"type_url"`
			} `json:"parameter"`
			Type string `json:"type"`
		} `json:"contract"`
		RefBlockBytes string `json:"ref_block_bytes"`
		RefBlockHash  string `json:"ref_block_hash"`
		Expiration    int64  `json:"expiration"`
		Timestamp     int64  `json:"timestamp"`
		FeeLimit      int64  `json:"fee_limit"`
	} `json:"raw_data"`
	RawDataHex string `json:"raw_data_hex"`
}

func mustHex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func loadFixture(t *testing.T, name string, wrapped bool) fixtureTx {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var fx fixtureTx
	if wrapped {
		var w struct {
			Transaction fixtureTx `json:"transaction"`
		}
		err = json.Unmarshal(data, &w)
		fx = w.Transaction
	} else {
		err = json.Unmarshal(data, &fx)
	}
	if err != nil {
		t.Fatal(err)
	}
	return fx
}

// rawFromFixture rebuilds the raw transaction from the fixture's JSON fields.
func rawFromFixture(t *testing.T, fx fixtureTx) rawTx {
	t.Helper()
	if len(fx.RawData.Contract) != 1 {
		t.Fatal("fixture must have one contract")
	}
	c := fx.RawData.Contract[0]
	v := c.Parameter.Value
	tx := rawTx{
		RefBlockBytes: mustHex(t, fx.RawData.RefBlockBytes),
		RefBlockHash:  mustHex(t, fx.RawData.RefBlockHash),
		Expiration:    fx.RawData.Expiration,
		Timestamp:     fx.RawData.Timestamp,
		FeeLimit:      fx.RawData.FeeLimit,
	}
	switch c.Type {
	case "TransferContract":
		tx.ContractType = contractTypeTransfer
		tx.Transfer = &transferContract{Owner: mustHex(t, v.OwnerAddress), To: mustHex(t, v.ToAddress), Amount: v.Amount}
	case "TriggerSmartContract":
		tx.ContractType = contractTypeTrigger
		tx.Trigger = &triggerContract{
			Owner: mustHex(t, v.OwnerAddress), Contract: mustHex(t, v.ContractAddress),
			CallValue: v.CallValue, Data: mustHex(t, v.Data), CallTokenValue: v.CallTokenValue, TokenID: v.TokenID,
		}
	default:
		t.Fatalf("unexpected fixture type %s", c.Type)
	}
	if want := map[int32]string{contractTypeTransfer: typeURLTransfer, contractTypeTrigger: typeURLTrigger}[tx.ContractType]; c.Parameter.TypeURL != want {
		t.Fatalf("fixture type_url %s", c.Parameter.TypeURL)
	}
	return tx
}

// TestEncoderReproducesJavaTronFixtures: the hand-written encoder reproduces
// java-tron's bytes exactly, so local construction is byte-compatible.
func TestEncoderReproducesJavaTronFixtures(t *testing.T) {
	// TriggerSmartContract with raw_data_hex
	fx := loadFixture(t, "java-tron-triggersmartcontract.json", true)
	raw, err := rawFromFixture(t, fx).encode()
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(raw); got != fx.RawDataHex {
		t.Fatalf("trigger raw mismatch\n got %s\nwant %s", got, fx.RawDataHex)
	}
	if got := hex.EncodeToString(txID(raw)); got != fx.TxID || !strings.HasPrefix(got, "482b1a3b") {
		t.Fatalf("trigger txid %s, want %s", got, fx.TxID)
	}

	// TransferContract: the fixture carries only the txid
	fx = loadFixture(t, "java-tron-createtransaction.json", false)
	raw, err = rawFromFixture(t, fx).encode()
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(txID(raw)); got != fx.TxID || !strings.HasPrefix(got, "9908eed5") {
		t.Fatalf("transfer txid %s, want %s", got, fx.TxID)
	}
	// it is also a valid bifrost transfer, so it round-trips the strict decoder
	dec, err := decodeRaw(raw)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := dec.encode()
	if !bytes.Equal(again, raw) {
		t.Fatal("transfer does not round-trip")
	}
}

// TestDecodeRawRejectsWhatBifrostNeverBuilds: each tampering a malicious node
// or a corrupted checkpoint could introduce is refused by the decoder.
func TestDecodeRawRejectsWhatBifrostNeverBuilds(t *testing.T) {
	fx := loadFixture(t, "java-tron-triggersmartcontract.json", true)

	// the java-tron fixture itself: call_token_value=10, token_id=1000001
	if _, err := decodeRaw(mustHex(t, fx.RawDataHex)); err == nil {
		t.Fatal("TRC10 value on a trigger accepted")
	}

	base := rawFromFixture(t, fx)
	base.Trigger.CallTokenValue, base.Trigger.TokenID = 0, 0
	good, err := base.encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = decodeRaw(good); err != nil {
		t.Fatalf("clean trigger refused: %v", err)
	}

	mutate := func(f func(tx *rawTx)) []byte {
		tx := base
		trig := *base.Trigger
		tx.Trigger = &trig
		f(&tx)
		b, err := tx.encode()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	contractOf := func(tx rawTx) []byte {
		c, err := tx.encodeContract()
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	rawWith := func(fields ...[]byte) []byte { return bytes.Join(fields, nil) }
	field := func(num protowire.Number, v []byte) []byte {
		b := protowire.AppendTag(nil, num, protowire.BytesType)
		return protowire.AppendBytes(b, v)
	}
	varint := func(num protowire.Number, v uint64) []byte {
		b := protowire.AppendTag(nil, num, protowire.VarintType)
		return protowire.AppendVarint(b, v)
	}
	head := rawWith(field(1, base.RefBlockBytes), field(4, base.RefBlockHash), varint(8, uint64(base.Expiration)))
	tail := rawWith(varint(14, uint64(base.Timestamp)), varint(18, uint64(base.FeeLimit)))
	contract := contractOf(base)

	// Permission_id = 2 on the contract (multisig permission)
	withPermission := append(append([]byte{}, contract...), varint(5, 2)...)
	// AccountPermissionUpdateContract (type 46) with the trigger's Any
	anyMsg := rawWith(field(1, []byte("type.googleapis.com/protocol.AccountPermissionUpdateContract")), field(2, base.Trigger.encode()))
	permissionUpdate := rawWith(varint(1, 46), field(2, anyMsg))
	// type 31 with a TransferContract type_url
	mismatchedURL := rawWith(varint(1, 31), field(2, rawWith(field(1, []byte(typeURLTransfer)), field(2, base.Trigger.encode()))))
	// non-minimal varint for the expiration
	nonCanonical := append(append(protowire.AppendTag(nil, 8, protowire.VarintType), 0x80|byte(base.Expiration&0x7f)), protowire.AppendVarint(nil, uint64(base.Expiration>>7))...)
	nonCanonical = append(nonCanonical, 0x80, 0x00)

	cases := map[string][]byte{
		"call_value":              mutate(func(tx *rawTx) { tx.Trigger.CallValue = 1 }),
		"call_token_value":        mutate(func(tx *rawTx) { tx.Trigger.CallTokenValue = 5 }),
		"token_id":                mutate(func(tx *rawTx) { tx.Trigger.TokenID = 1000001 }),
		"permission_id":           rawWith(head, field(11, withPermission), tail),
		"two contracts":           rawWith(head, field(11, contract), field(11, contract), tail),
		"permission update":       rawWith(head, field(11, permissionUpdate), tail),
		"type_url mismatch":       rawWith(head, field(11, mismatchedURL), tail),
		"ref_block_num":           rawWith(field(1, base.RefBlockBytes), varint(3, 7), field(4, base.RefBlockHash), varint(8, uint64(base.Expiration)), field(11, contract), tail),
		"auths":                   rawWith(head, field(9, []byte{1}), field(11, contract), tail),
		"scripts":                 rawWith(head, field(11, contract), field(12, []byte{1}), tail),
		"unknown field":           rawWith(head, field(11, contract), tail, varint(30, 1)),
		"no contract":             rawWith(head, tail),
		"non-canonical varint":    rawWith(field(1, base.RefBlockBytes), field(4, base.RefBlockHash), nonCanonical, field(11, contract), tail),
		"out of order":            rawWith(field(4, base.RefBlockHash), field(1, base.RefBlockBytes), varint(8, uint64(base.Expiration)), field(11, contract), tail),
		"short ref hash":          rawWith(field(1, base.RefBlockBytes), field(4, base.RefBlockHash[:7]), varint(8, uint64(base.Expiration)), field(11, contract), tail),
		"truncated":               good[:len(good)-3],
		"oversized":               append(append([]byte{}, good...), field(10, make([]byte, maxRawSize))...),
		"explicit zero fee_limit": rawWith(head, field(11, contract), varint(14, uint64(base.Timestamp)), varint(18, 0)),
	}
	for name, raw := range cases {
		if _, err := decodeRaw(raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSignedTxRoundTrip(t *testing.T) {
	fx := loadFixture(t, "java-tron-createtransaction.json", false)
	raw, err := rawFromFixture(t, fx).encode()
	if err != nil {
		t.Fatal(err)
	}
	sig := bytes.Repeat([]byte{7}, 64)
	sig = append(sig, 1)
	signed, err := encodeSignedTx(raw, sig)
	if err != nil {
		t.Fatal(err)
	}
	gotRaw, _, gotSig, err := decodeSignedTx(signed)
	if err != nil || !bytes.Equal(gotRaw, raw) || !bytes.Equal(gotSig, sig) {
		t.Fatalf("round trip failed: %v", err)
	}
	// two signatures, or none, are refused
	two := append(append([]byte{}, signed...), protowire.AppendBytes(protowire.AppendTag(nil, 2, protowire.BytesType), sig)...)
	if _, _, _, err = decodeSignedTx(two); err == nil {
		t.Fatal("two signatures accepted")
	}
	none := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), raw)
	if _, _, _, err = decodeSignedTx(none); err == nil {
		t.Fatal("unsigned tx accepted")
	}
	if _, err = encodeSignedTx(raw, sig[:64]); err == nil {
		t.Fatal("64-byte signature accepted")
	}
}

func FuzzDecodeRaw(f *testing.F) {
	f.Add(mustHex(f, "0a023a27220883ca272ba6030b8340a8fbb195852e5ab401081f12af010a31747970652e676f6f676c65617069732e636f6d2f70726f746f636f6c2e54726967676572536d617274436f6e7472616374127a0a15417946f66d0fc67924da0ac9936183ab3b07c811261215419e62be7f4f103c36507cb2a753418791b1cdc1822244a9059cbb000000000000000000000000d148171f1ceeeb40d668c47d70e7e94e679775590000000000000000000000000000000000000000000000000000000000000064280a30c1843d70a1bbae95852e900180c2d72f"))
	f.Add([]byte{})
	f.Add([]byte{0x0a, 0xff, 0xff, 0xff, 0xff, 0x0f})
	f.Fuzz(func(t *testing.T, b []byte) {
		tx, err := decodeRaw(b)
		if err != nil {
			return
		}
		// anything accepted is canonical and re-encodes to the same bytes
		again, err := tx.encode()
		if err != nil || !bytes.Equal(again, b) {
			t.Fatalf("accepted non-canonical input %x", b)
		}
		_, _, _, _ = decodeSignedTx(b)
	})
}
