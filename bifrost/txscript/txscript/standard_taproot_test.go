package txscript

import (
	"bytes"
	"testing"

	"github.com/btcsuite/btcd/chaincfg"
	"github.com/btcsuite/btcutil"
)

// Real dropped-inbound data (BTC tx
// 41500671a3cf05efe408fcad9b61d2e15aae5e88bd3e9581b4dc317e4eefe901): the sender
// spent from a mainnet Taproot (P2TR) output. Before P2TR support was added,
// this scriptPubKey classified as NonStandardTy and ExtractPkScriptAddrs
// returned no address, so bifrost's getSender failed with
// "no address available in vout" and the inbound was never observed.
//
//	scriptPubKey = OP_1 OP_DATA_32 <32-byte x-only key>
const (
	incidentTaprootAddr   = "bc1pylp6m4j5yupvk3hmay5r3dj080cwcn9jugt32r69nacw76kdazvsgy6mwg"
	incidentTaprootScript = "512027c3add6542702cb46fbe92838b64f3bf0ec4cb2e217150f459f70ef6acde899"
)

// TestExtractPkScriptAddrsTaproot ensures a v1 P2TR scriptPubKey is classified
// as WitnessV1TaprootTy and decoded to its bech32m address (the fix for the
// dropped inbound above).
func TestExtractPkScriptAddrsTaproot(t *testing.T) {
	t.Parallel()

	class, addrs, reqSigs, err := ExtractPkScriptAddrs(
		hexToBytes(incidentTaprootScript), &chaincfg.MainNetParams)
	if err != nil {
		t.Fatalf("ExtractPkScriptAddrs returned error: %v", err)
	}
	if class != WitnessV1TaprootTy {
		t.Errorf("class = %v, want WitnessV1TaprootTy", class)
	}
	if reqSigs != 1 {
		t.Errorf("reqSigs = %d, want 1", reqSigs)
	}
	if len(addrs) != 1 {
		t.Fatalf("got %d addresses, want 1", len(addrs))
	}
	if got := addrs[0].EncodeAddress(); got != incidentTaprootAddr {
		t.Errorf("address = %s, want %s", got, incidentTaprootAddr)
	}
}

// TestPayToAddrScriptTaproot ensures we can build the v1 witness output script
// for a P2TR address (the outbound / refund direction).
func TestPayToAddrScriptTaproot(t *testing.T) {
	t.Parallel()

	addr, err := btcutil.DecodeAddress(incidentTaprootAddr, &chaincfg.MainNetParams)
	if err != nil {
		t.Fatalf("DecodeAddress(%s) returned error: %v", incidentTaprootAddr, err)
	}
	if _, ok := addr.(*btcutil.AddressTaproot); !ok {
		t.Fatalf("decoded address type = %T, want *btcutil.AddressTaproot", addr)
	}
	script, err := PayToAddrScript(addr)
	if err != nil {
		t.Fatalf("PayToAddrScript returned error: %v", err)
	}
	if want := hexToBytes(incidentTaprootScript); !bytes.Equal(script, want) {
		t.Errorf("script = %x, want %x", script, want)
	}
}

// TestParsePkScriptTaproot ensures the PkScript wrapper accepts a P2TR script
// (ParsePkScript no longer rejects WitnessV1TaprootTy) and can rebuild it
// (Script()).
func TestParsePkScriptTaproot(t *testing.T) {
	t.Parallel()

	orig := hexToBytes(incidentTaprootScript)
	ps, err := ParsePkScript(orig)
	if err != nil {
		t.Fatalf("ParsePkScript returned error: %v", err)
	}
	if ps.Class() != WitnessV1TaprootTy {
		t.Errorf("class = %v, want WitnessV1TaprootTy", ps.Class())
	}
	if got := ps.Script(); !bytes.Equal(got, orig) {
		t.Errorf("rebuilt script = %x, want %x", got, orig)
	}
}

// TestTaprootRoundTrip ensures extract -> pay -> extract is stable for P2TR.
func TestTaprootRoundTrip(t *testing.T) {
	t.Parallel()

	orig := hexToBytes(incidentTaprootScript)
	_, addrs, _, err := ExtractPkScriptAddrs(orig, &chaincfg.MainNetParams)
	if err != nil || len(addrs) != 1 {
		t.Fatalf("extract: err=%v addrs=%d", err, len(addrs))
	}
	rebuilt, err := PayToAddrScript(addrs[0])
	if err != nil {
		t.Fatalf("PayToAddrScript returned error: %v", err)
	}
	if !bytes.Equal(rebuilt, orig) {
		t.Errorf("round-trip script = %x, want %x", rebuilt, orig)
	}
}
