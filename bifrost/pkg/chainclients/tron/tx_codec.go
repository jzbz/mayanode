package tron

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"

	"google.golang.org/protobuf/encoding/protowire"
)

// Hand-written protobuf (protowire) codec for the two TRON transactions bifrost
// builds: TransferContract (TRX) and TriggerSmartContract (TRC20 transfer).
// Only field numbers are needed; java-tron's .proto files are not vendored.
//
//	Transaction.raw:  1 ref_block_bytes  4 ref_block_hash  8 expiration  10 data
//	                  11 contract (exactly one)  14 timestamp  18 fee_limit
//	                  (3 ref_block_num, 9 auths, 12 scripts: never set)
//	Transaction:      1 raw_data  2 signature (repeated, 65 bytes r||s||v)
//	Contract:         1 type  2 parameter (google.protobuf.Any)  (5 Permission_id: never set)
//	Any:              1 type_url  2 value
//	TransferContract:     1 owner_address  2 to_address  3 amount
//	TriggerSmartContract: 1 owner_address  2 contract_address  3 call_value  4 data
//	                      5 call_token_value  6 token_id
//
// Encoding follows protobuf's deterministic output, which java-tron produces
// and checks against: fields in ascending number order, proto3 zero values
// omitted. The transaction id is sha256(raw).

const (
	contractTypeTransfer = int32(1)
	contractTypeTrigger  = int32(31)

	typeURLTransfer = "type.googleapis.com/protocol.TransferContract"
	typeURLTrigger  = "type.googleapis.com/protocol.TriggerSmartContract"

	// maxRawSize bounds a raw transaction bifrost builds or accepts back from a
	// checkpoint. A TRC20 transfer with a 250-byte memo is far below it.
	maxRawSize = 1024
	// maxSignedTxSize bounds a signed transaction (raw + one signature).
	maxSignedTxSize = maxRawSize + 128

	tronAddressLen = 21 // 0x41 || 20-byte account id
	signatureLen   = 65
)

// transferContract is protocol.TransferContract.
type transferContract struct {
	Owner  []byte
	To     []byte
	Amount int64
}

// triggerContract is protocol.TriggerSmartContract.
type triggerContract struct {
	Owner          []byte
	Contract       []byte
	CallValue      int64
	Data           []byte
	CallTokenValue int64
	TokenID        int64
}

// rawTx is protocol.Transaction.raw with exactly one contract.
type rawTx struct {
	RefBlockBytes []byte
	RefBlockHash  []byte
	Expiration    int64
	Data          []byte
	ContractType  int32
	Transfer      *transferContract
	Trigger       *triggerContract
	Timestamp     int64
	FeeLimit      int64
}

func appendBytesField(b []byte, num protowire.Number, v []byte) []byte {
	if len(v) == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendBytes(b, v)
}

func appendVarintField(b []byte, num protowire.Number, v int64) []byte {
	if v == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, uint64(v))
}

func (c transferContract) encode() []byte {
	var b []byte
	b = appendBytesField(b, 1, c.Owner)
	b = appendBytesField(b, 2, c.To)
	b = appendVarintField(b, 3, c.Amount)
	return b
}

func (c triggerContract) encode() []byte {
	var b []byte
	b = appendBytesField(b, 1, c.Owner)
	b = appendBytesField(b, 2, c.Contract)
	b = appendVarintField(b, 3, c.CallValue)
	b = appendBytesField(b, 4, c.Data)
	b = appendVarintField(b, 5, c.CallTokenValue)
	b = appendVarintField(b, 6, c.TokenID)
	return b
}

func (r rawTx) encodeContract() ([]byte, error) {
	var typeURL string
	var value []byte
	switch {
	case r.ContractType == contractTypeTransfer && r.Transfer != nil && r.Trigger == nil:
		typeURL, value = typeURLTransfer, r.Transfer.encode()
	case r.ContractType == contractTypeTrigger && r.Trigger != nil && r.Transfer == nil:
		typeURL, value = typeURLTrigger, r.Trigger.encode()
	default:
		return nil, fmt.Errorf("unsupported TRON contract type %d", r.ContractType)
	}
	var anyMsg []byte
	anyMsg = appendBytesField(anyMsg, 1, []byte(typeURL))
	anyMsg = appendBytesField(anyMsg, 2, value)
	var c []byte
	c = appendVarintField(c, 1, int64(r.ContractType))
	c = appendBytesField(c, 2, anyMsg)
	return c, nil
}

// encode returns the protobuf encoding of the raw transaction.
func (r rawTx) encode() ([]byte, error) {
	contract, err := r.encodeContract()
	if err != nil {
		return nil, err
	}
	var b []byte
	b = appendBytesField(b, 1, r.RefBlockBytes)
	b = appendBytesField(b, 4, r.RefBlockHash)
	b = appendVarintField(b, 8, r.Expiration)
	b = appendBytesField(b, 10, r.Data)
	b = protowire.AppendTag(b, 11, protowire.BytesType)
	b = protowire.AppendBytes(b, contract)
	b = appendVarintField(b, 14, r.Timestamp)
	b = appendVarintField(b, 18, r.FeeLimit)
	if len(b) > maxRawSize {
		return nil, fmt.Errorf("TRON raw transaction is %d bytes, limit %d", len(b), maxRawSize)
	}
	return b, nil
}

// txID is sha256 of the raw transaction bytes, the id TRON signs and indexes.
func txID(raw []byte) []byte {
	sum := sha256.Sum256(raw)
	return sum[:]
}

// encodeSignedTx returns the protobuf encoding of a Transaction with one
// signature, the payload of /wallet/broadcasthex.
func encodeSignedTx(raw, signature []byte) ([]byte, error) {
	if len(raw) == 0 || len(raw) > maxRawSize {
		return nil, fmt.Errorf("invalid TRON raw transaction size %d", len(raw))
	}
	if len(signature) != signatureLen {
		return nil, fmt.Errorf("invalid TRON signature length %d", len(signature))
	}
	var b []byte
	b = protowire.AppendTag(b, 1, protowire.BytesType)
	b = protowire.AppendBytes(b, raw)
	b = protowire.AppendTag(b, 2, protowire.BytesType)
	b = protowire.AppendBytes(b, signature)
	return b, nil
}

var errMalformedTx = errors.New("malformed TRON transaction")

// fieldReader walks a protobuf message strictly: fields must appear in strictly
// ascending number order (which rejects duplicates and repeated fields), and
// only the given wire type is accepted per field.
type fieldReader struct {
	b    []byte
	last protowire.Number
}

func (r *fieldReader) next() (num protowire.Number, typ protowire.Type, ok bool, err error) {
	if len(r.b) == 0 {
		return 0, 0, false, nil
	}
	num, typ, n := protowire.ConsumeTag(r.b)
	if n < 0 {
		return 0, 0, false, fmt.Errorf("%w: bad tag", errMalformedTx)
	}
	if num <= r.last {
		return 0, 0, false, fmt.Errorf("%w: field %d out of order or repeated", errMalformedTx, num)
	}
	r.last = num
	r.b = r.b[n:]
	return num, typ, true, nil
}

func (r *fieldReader) bytes(typ protowire.Type) ([]byte, error) {
	if typ != protowire.BytesType {
		return nil, fmt.Errorf("%w: wire type %d, want bytes", errMalformedTx, typ)
	}
	v, n := protowire.ConsumeBytes(r.b)
	if n < 0 {
		return nil, fmt.Errorf("%w: bad length", errMalformedTx)
	}
	r.b = r.b[n:]
	return v, nil
}

func (r *fieldReader) varint(typ protowire.Type) (int64, error) {
	if typ != protowire.VarintType {
		return 0, fmt.Errorf("%w: wire type %d, want varint", errMalformedTx, typ)
	}
	v, n := protowire.ConsumeVarint(r.b)
	if n < 0 {
		return 0, fmt.Errorf("%w: bad varint", errMalformedTx)
	}
	r.b = r.b[n:]
	return int64(v), nil
}

// decodeRaw strictly decodes a raw transaction built by encode. It refuses any
// field bifrost never sets (ref_block_num, auths, scripts, Permission_id,
// call_value, call_token_value, token_id, unknown fields), more or fewer than
// one contract, any contract type other than TransferContract and
// TriggerSmartContract, a type_url that does not match the type, and any
// non-canonical encoding (the re-encoding must equal the input).
func decodeRaw(raw []byte) (rawTx, error) {
	if len(raw) == 0 || len(raw) > maxRawSize {
		return rawTx{}, fmt.Errorf("%w: size %d", errMalformedTx, len(raw))
	}
	var tx rawTx
	var contract []byte
	r := fieldReader{b: raw}
	for {
		num, typ, ok, err := r.next()
		if err != nil {
			return rawTx{}, err
		}
		if !ok {
			break
		}
		switch num {
		case 1:
			tx.RefBlockBytes, err = r.bytes(typ)
		case 4:
			tx.RefBlockHash, err = r.bytes(typ)
		case 8:
			tx.Expiration, err = r.varint(typ)
		case 10:
			tx.Data, err = r.bytes(typ)
		case 11:
			contract, err = r.bytes(typ)
		case 14:
			tx.Timestamp, err = r.varint(typ)
		case 18:
			tx.FeeLimit, err = r.varint(typ)
		default:
			return rawTx{}, fmt.Errorf("%w: unexpected raw field %d", errMalformedTx, num)
		}
		if err != nil {
			return rawTx{}, err
		}
	}
	if len(tx.RefBlockBytes) != 2 || len(tx.RefBlockHash) != 8 {
		return rawTx{}, fmt.Errorf("%w: bad reference block", errMalformedTx)
	}
	if contract == nil {
		return rawTx{}, fmt.Errorf("%w: no contract", errMalformedTx)
	}
	if err := tx.decodeContract(contract); err != nil {
		return rawTx{}, err
	}
	if tx.Expiration <= 0 || tx.Timestamp <= 0 || tx.FeeLimit < 0 {
		return rawTx{}, fmt.Errorf("%w: bad expiration/timestamp/fee limit", errMalformedTx)
	}
	again, err := tx.encode()
	if err != nil {
		return rawTx{}, err
	}
	if !bytes.Equal(again, raw) {
		return rawTx{}, fmt.Errorf("%w: non-canonical encoding", errMalformedTx)
	}
	return tx, nil
}

func (tx *rawTx) decodeContract(b []byte) error {
	var anyMsg []byte
	r := fieldReader{b: b}
	for {
		num, typ, ok, err := r.next()
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		switch num {
		case 1:
			var t int64
			t, err = r.varint(typ)
			if t < 0 || t > 1<<31-1 {
				return fmt.Errorf("%w: bad contract type", errMalformedTx)
			}
			tx.ContractType = int32(t)
		case 2:
			anyMsg, err = r.bytes(typ)
		default:
			return fmt.Errorf("%w: unexpected contract field %d", errMalformedTx, num)
		}
		if err != nil {
			return err
		}
	}
	var typeURL, value []byte
	r = fieldReader{b: anyMsg}
	for {
		num, typ, ok, err := r.next()
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		switch num {
		case 1:
			typeURL, err = r.bytes(typ)
		case 2:
			value, err = r.bytes(typ)
		default:
			return fmt.Errorf("%w: unexpected Any field %d", errMalformedTx, num)
		}
		if err != nil {
			return err
		}
	}
	switch tx.ContractType {
	case contractTypeTransfer:
		if string(typeURL) != typeURLTransfer {
			return fmt.Errorf("%w: type_url %q for TransferContract", errMalformedTx, typeURL)
		}
		c, err := decodeTransfer(value)
		if err != nil {
			return err
		}
		tx.Transfer = &c
	case contractTypeTrigger:
		if string(typeURL) != typeURLTrigger {
			return fmt.Errorf("%w: type_url %q for TriggerSmartContract", errMalformedTx, typeURL)
		}
		c, err := decodeTrigger(value)
		if err != nil {
			return err
		}
		tx.Trigger = &c
	default:
		return fmt.Errorf("%w: contract type %d is not a transfer", errMalformedTx, tx.ContractType)
	}
	return nil
}

func decodeTransfer(b []byte) (transferContract, error) {
	var c transferContract
	r := fieldReader{b: b}
	for {
		num, typ, ok, err := r.next()
		if err != nil {
			return c, err
		}
		if !ok {
			break
		}
		switch num {
		case 1:
			c.Owner, err = r.bytes(typ)
		case 2:
			c.To, err = r.bytes(typ)
		case 3:
			c.Amount, err = r.varint(typ)
		default:
			return c, fmt.Errorf("%w: unexpected TransferContract field %d", errMalformedTx, num)
		}
		if err != nil {
			return c, err
		}
	}
	if len(c.Owner) != tronAddressLen || len(c.To) != tronAddressLen || c.Amount <= 0 {
		return c, fmt.Errorf("%w: bad TransferContract", errMalformedTx)
	}
	return c, nil
}

func decodeTrigger(b []byte) (triggerContract, error) {
	var c triggerContract
	r := fieldReader{b: b}
	for {
		num, typ, ok, err := r.next()
		if err != nil {
			return c, err
		}
		if !ok {
			break
		}
		switch num {
		case 1:
			c.Owner, err = r.bytes(typ)
		case 2:
			c.Contract, err = r.bytes(typ)
		case 4:
			c.Data, err = r.bytes(typ)
		case 3, 5, 6:
			// call_value, call_token_value, token_id: a transfer never moves TRX
			// or TRC10 tokens along with the call.
			return c, fmt.Errorf("%w: TriggerSmartContract field %d (value transfer) not allowed", errMalformedTx, num)
		default:
			return c, fmt.Errorf("%w: unexpected TriggerSmartContract field %d", errMalformedTx, num)
		}
		if err != nil {
			return c, err
		}
	}
	if len(c.Owner) != tronAddressLen || len(c.Contract) != tronAddressLen || len(c.Data) == 0 {
		return c, fmt.Errorf("%w: bad TriggerSmartContract", errMalformedTx)
	}
	return c, nil
}

// decodeSignedTx strictly decodes a Transaction with exactly one signature and
// returns its raw bytes, decoded raw transaction and signature.
func decodeSignedTx(b []byte) ([]byte, rawTx, []byte, error) {
	if len(b) == 0 || len(b) > maxSignedTxSize {
		return nil, rawTx{}, nil, fmt.Errorf("%w: signed size %d", errMalformedTx, len(b))
	}
	var raw, sig []byte
	r := fieldReader{b: b}
	for {
		num, typ, ok, err := r.next()
		if err != nil {
			return nil, rawTx{}, nil, err
		}
		if !ok {
			break
		}
		switch num {
		case 1:
			raw, err = r.bytes(typ)
		case 2:
			sig, err = r.bytes(typ)
		default:
			return nil, rawTx{}, nil, fmt.Errorf("%w: unexpected transaction field %d", errMalformedTx, num)
		}
		if err != nil {
			return nil, rawTx{}, nil, err
		}
	}
	if len(sig) != signatureLen {
		return nil, rawTx{}, nil, fmt.Errorf("%w: signature length %d", errMalformedTx, len(sig))
	}
	tx, err := decodeRaw(raw)
	if err != nil {
		return nil, rawTx{}, nil, err
	}
	return raw, tx, sig, nil
}
