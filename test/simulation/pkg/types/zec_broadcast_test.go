package types

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type zecBroadcastMock struct {
	txid         string
	decodedError error
	responses    []string
	errors       []error
	raw          string
	lookups      []string
	payloads     [][]byte
}

func (m *zecBroadcastMock) GetRawTxID([]byte) (string, error) { return m.txid, m.decodedError }
func (m *zecBroadcastMock) BroadcastRawTx(p []byte) (string, error) {
	n := len(m.payloads)
	m.payloads = append(m.payloads, bytes.Clone(p))
	return m.responses[n], m.errors[n]
}

func (m *zecBroadcastMock) GetRawTransaction(txid string) (string, error) {
	m.lookups = append(m.lookups, txid)
	if m.raw == "" {
		return "", errors.New("not found")
	}
	return m.raw, nil
}

func TestZECBroadcastRetriesExactPayload(t *testing.T) {
	payload := []byte{5, 0, 0, 0x80, 1, 2, 3}
	txid := strings.Repeat("ab", 32) // Node's ZIP-244 identity, not double-SHA(payload).
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"verification cancelled", errors.New("verification cancelled")},
		{"request deadline", context.DeadlineExceeded},
		{"wrapped request deadline", fmt.Errorf("broadcast failed: %w", context.DeadlineExceeded)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &zecBroadcastMock{txid: txid, responses: []string{"", strings.ToUpper(txid)}, errors: []error{tc.err, nil}}
			sleeps := 0
			got, err := broadcastZECTransaction(m, payload, 4, func(time.Duration) { sleeps++ })
			if err != nil || got != txid || sleeps != 1 || len(m.payloads) != 2 {
				t.Fatalf("result=%s err=%v sleeps=%d broadcasts=%d", got, err, sleeps, len(m.payloads))
			}
			for _, sent := range m.payloads {
				if !bytes.Equal(sent, payload) {
					t.Fatal("retry changed signed bytes")
				}
			}
			if len(m.lookups) != 1 || m.lookups[0] != txid {
				t.Fatalf("looked up wrong canonical identity: %v", m.lookups)
			}
		})
	}
}

func TestZECBroadcastRequiresExactAcceptanceEvidence(t *testing.T) {
	payload := []byte{5, 0, 0, 0x80, 42}
	txid := strings.Repeat("cd", 32)
	for _, tc := range []struct {
		name, raw, response string
		ok                  bool
	}{
		{"accepted despite RPC error", hex.EncodeToString(payload), "", true},
		{"different raw bytes", "050000802b", "", false},
		{"duplicate error without lookup proof", "", "", false},
		{"wrong returned id", "", strings.Repeat("ef", 32), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := errors.New("transaction already exists in mempool")
			if tc.response != "" {
				e = nil
			}
			m := &zecBroadcastMock{txid: txid, raw: tc.raw, responses: []string{tc.response}, errors: []error{e}}
			got, err := broadcastZECTransaction(m, payload, 1, func(time.Duration) { t.Fatal("unexpected retry") })
			if tc.ok && (err != nil || got != txid) {
				t.Fatalf("accepted payload was lost: %s %v", got, err)
			}
			if !tc.ok && (err == nil || got != "") {
				t.Fatalf("unproven acceptance: %s %v", got, err)
			}
		})
	}
}

func TestZECBroadcastRetryBoundAndDecodeFailure(t *testing.T) {
	txid := strings.Repeat("ab", 32)
	m := &zecBroadcastMock{txid: txid, responses: make([]string, 4), errors: []error{errors.New("timeout"), errors.New("timeout"), errors.New("timeout"), errors.New("timeout")}}
	sleeps := 0
	_, err := broadcastZECTransaction(m, []byte{5}, 4, func(time.Duration) { sleeps++ })
	if err == nil || len(m.payloads) != 4 || sleeps != 3 {
		t.Fatalf("err=%v calls=%d sleeps=%d", err, len(m.payloads), sleeps)
	}
	for _, invalid := range []string{"", "01", strings.Repeat("zz", 32)} {
		m = &zecBroadcastMock{txid: invalid}
		_, err = broadcastZECTransaction(m, []byte{5}, 4, func(time.Duration) {})
		if err == nil || len(m.payloads) != 0 {
			t.Fatal("invalid decoded id broadcast")
		}
	}
	m = &zecBroadcastMock{decodedError: errors.New("decoder unavailable")}
	if _, err = broadcastZECTransaction(m, []byte{5}, 4, func(time.Duration) {}); err == nil || len(m.payloads) != 0 {
		t.Fatal("broadcast after decoder failed")
	}
}
