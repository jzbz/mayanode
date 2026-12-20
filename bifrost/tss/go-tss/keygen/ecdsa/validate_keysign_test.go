package ecdsa

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"gitlab.com/thorchain/tss/tss-lib-private.git/v3/ecdsa/keygen"
	btss "gitlab.com/thorchain/tss/tss-lib-private.git/v3/tss"

	"gitlab.com/mayachain/mayanode/bifrost/tss/curvelock"
)

// TestValidateForKeysign_LegacyNoCurveShare guards the pre-v3 (tss-lib 0.1.6)
// keyshare load-then-validate path, which the regenerated CI fixtures do NOT
// otherwise exercise (they are all v3-native and carry an embedded "Curve"
// field, so v3's ECPoint.UnmarshalJSON takes the named-curve branch).
//
// A legacy share differs from a v3 share in exactly the two ways that matter
// here:
//   - its ECPoints carry no "Curve" field, so ECPoint.UnmarshalJSON falls back
//     to tss.EC() — the curve curvelock pins for the duration of the unmarshal;
//   - it lacks the keygen-proof fields (PaillierSK.P/Q and the top-level
//     Alpha/Beta/P/Q), so the strict ValidateWithProof rejects it.
//
// We derive a faithful legacy share from a real fixture by stripping those
// fields, load it exactly as the live ECDSA signer does (json.Unmarshal under
// curvelock.WithCurve(S256)), and assert it loads on-curve and passes
// ValidateForKeysign — while ValidateWithProof, the check that broke signing
// for existing vaults after the v3 migration, still rejects it. If a future
// change reintroduces the strict check on the signing path, or breaks the
// no-Curve/curvelock fallback, this test fails.
func TestValidateForKeysign_LegacyNoCurveShare(t *testing.T) {
	// keysign fixture wrapper: local_data is base64(LocalPartySaveData JSON).
	const fixture = "../../test_data/keysign_data/ecdsa/0.json"
	raw, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var wrapper struct {
		LocalData string `json:"local_data"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		t.Fatalf("unmarshal fixture wrapper: %v", err)
	}
	saveDataJSON, err := base64.StdEncoding.DecodeString(wrapper.LocalData)
	if err != nil {
		t.Fatalf("decode local_data: %v", err)
	}

	// Parse into a generic map so we can strip the fields a v0.1.6 share lacks.
	// UseNumber keeps the 2048-bit Paillier integers exact — decoding them into
	// the default float64 would overflow and error.
	var m map[string]interface{}
	dec := json.NewDecoder(bytes.NewReader(saveDataJSON))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("unmarshal save data: %v", err)
	}
	// 1) Drop the top-level keygen-proof fields (absent in 0.1.6).
	for _, k := range []string{"Alpha", "Beta", "P", "Q"} {
		delete(m, k)
	}
	// 2) Drop PaillierSK.P / PaillierSK.Q (0.1.6 Paillier carries only N/LambdaN/PhiN).
	if sk, ok := m["PaillierSK"].(map[string]interface{}); ok {
		delete(sk, "P")
		delete(sk, "Q")
	}
	// 3) Recursively strip every "Curve" field so each ECPoint hits the
	//    no-Curve else-branch that curvelock pins — the crux of the regression.
	stripCurve(m)

	legacy, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("re-marshal legacy share: %v", err)
	}
	// Sanity: the derived blob must genuinely be a no-Curve legacy share.
	if strings.Contains(string(legacy), `"Curve"`) {
		t.Fatal("derived legacy share still contains a Curve field")
	}

	// Load exactly as the live ECDSA signer does (keygen/ecdsa/tss_keysign.go).
	var data keygen.LocalPartySaveData
	if err := curvelock.WithCurve(btss.S256(), func() error {
		return json.Unmarshal(legacy, &data)
	}); err != nil {
		t.Fatalf("load legacy no-Curve share under curvelock: %v", err)
	}

	// The no-Curve ECPoints must have been pinned to secp256k1 and be on-curve.
	if data.ECDSAPub == nil || !data.ECDSAPub.IsOnCurve() {
		t.Fatal("ECDSAPub did not load on the secp256k1 curve")
	}
	for i, p := range data.BigXj {
		if p == nil || !p.IsOnCurve() {
			t.Fatalf("BigXj[%d] not on curve after legacy load", i)
		}
	}

	// The fix: a legacy share must pass keysign validation ...
	if reason := ValidateForKeysignReason(data); reason != "" {
		t.Fatalf("ValidateForKeysign rejected a legacy share: missing/invalid [%s]", reason)
	}
	if !ValidateForKeysign(data) {
		t.Fatal("ValidateForKeysign returned false for a legacy share")
	}
	// ... while the old strict check (the one that broke signing after the v3
	// migration) rejects it. This both proves the two checks genuinely differ
	// and confirms the derived fixture is a faithful legacy share.
	if data.ValidateWithProof() {
		t.Fatal("ValidateWithProof unexpectedly passed; the derived share still carries proof fields")
	}
}

// stripCurve recursively removes every "Curve" key from a decoded JSON value,
// reproducing the no-Curve ECPoint shape that pre-v3 keyshares persist.
func stripCurve(v interface{}) {
	switch t := v.(type) {
	case map[string]interface{}:
		delete(t, "Curve")
		for _, child := range t {
			stripCurve(child)
		}
	case []interface{}:
		for _, child := range t {
			stripCurve(child)
		}
	}
}
