package utxo

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

type pendingZecRPC struct {
	fail bool
	id   string
}

func (m *pendingZecRPC) GetRawTxID([]byte) (string, error) { return m.id, nil }
func (m *pendingZecRPC) BroadcastRawTx([]byte) (string, error) {
	if m.fail {
		return "", errors.New("rejected")
	}
	return m.id, nil
}
func (m *pendingZecRPC) GetRawTransaction(string) (string, error) { return "", errors.New("not found") }

func TestZECPendingPayloadSurvivesActorRetry(t *testing.T) {
	tx := SimTx{Chain: common.ZECChain, ToAddress: common.Address("destination"), Coin: common.NewCoin(common.ZECAsset, cosmos.NewUint(10000)), Memo: "SWAP"}
	encoded, err := json.Marshal(tx)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte{5, 0, 0, 0x80, 1}
	rpc := &pendingZecRPC{id: strings.Repeat("ab", 32), fail: true}
	c := &Client{chain: common.ZECChain, pendingZEC: &pendingZECTransaction{request: string(encoded), payload: bytes.Clone(payload)}, spentUtxos: map[string]struct{}{"input:0": {}}, zecTxRPC: rpc}
	if _, err = c.BroadcastTx(payload); err == nil {
		t.Fatal("expected rejection")
	}
	again, err := c.SignTx(tx)
	if err != nil || !bytes.Equal(again, payload) {
		t.Fatalf("actor retry changed payment: %x %v", again, err)
	}
	again[0] = 99
	if c.pendingZEC.payload[0] != 5 {
		t.Fatal("returned payload aliases retained bytes")
	}
	other := tx
	other.Memo = "OTHER"
	if _, err = c.SignTx(other); err == nil {
		t.Fatal("allowed another payment while original is unresolved")
	}
	if _, ok := c.spentUtxos["input:0"]; !ok {
		t.Fatal("failed broadcast released reserved input")
	}
	rpc.fail = false
	if id, err := c.BroadcastTx(payload); err != nil || id != rpc.id {
		t.Fatalf("retry failed: %s %v", id, err)
	}
	if c.pendingZEC != nil {
		t.Fatal("accepted payment still blocks account")
	}
	if _, ok := c.spentUtxos["input:0"]; !ok {
		t.Fatal("accepted payment released spent input")
	}
}
