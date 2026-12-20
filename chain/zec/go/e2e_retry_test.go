package main

import (
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	simtypes "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/zecintegration"
)

// The runner supplies a fresh Zebra and the E2E archive's activation override.
// Both the shielding and unshielding sends lose a real successful response.
func TestZECShieldedLostResponse(t *testing.T) {
	flow := os.Getenv("ZEC_E2E_RETRY_FLOW")
	if flow == "" {
		t.Skip("run through chain/zec/go/e2e_full_test.sh")
	}
	if flow != "sapling" && flow != "orchard" {
		t.Fatal("invalid retry flow")
	}
	if err := zec.InitZec(); err != nil {
		t.Fatal(err)
	}
	proxy := zecintegration.NewLostResponseProxy(t, rpcURL, true)
	rpc := NewZcashRPC(proxy.URL, rpcUser, rpcPass)
	account, err := zec.DeriveAccountFromMnemonic(testMnemonic, regtestNetwork)
	if err != nil {
		t.Fatal(err)
	}
	tip, err := rpc.GetBlockCount()
	if err != nil {
		t.Fatal(err)
	}
	funding, err := findMatureUTXO(rpc, account.Transparent, uint32(tip))
	if err != nil {
		t.Fatal(err)
	}
	if flow == "sapling" {
		err = runSaplingFlow(rpc, &account, funding, uint32(tip))
	} else {
		err = runOrchardFlow(rpc, &account, funding, uint32(tip))
	}
	if err != nil {
		t.Fatal(err)
	}
	snapshot := proxy.Snapshot()
	if len(snapshot.Sends) != 2 || len(snapshot.Lost) != 2 || snapshot.HiddenLookups != 2 {
		t.Fatalf("fault injection incomplete: %+v", snapshot)
	}
	for raw, acceptedID := range snapshot.Lost {
		payload, err := hex.DecodeString(raw)
		if err != nil {
			t.Fatal(err)
		}
		canonical, err := zec.TxidFromRaw(payload)
		if err != nil || canonical != acceptedID {
			t.Fatalf("noncanonical identity: %s %s %v", canonical, acceptedID, err)
		}
		if snapshot.Sends[raw] < 2 {
			t.Fatal("accepted payload was not retried unchanged")
		}
		stored, err := rpc.GetRawTransactionHex(canonical)
		if err != nil || !strings.EqualFold(stored, raw) {
			t.Fatalf("proof/payload changed: %v", err)
		}
		// Replaying even after confirmation must resolve to the same payment.
		replayed, err := simtypes.BroadcastZECTransaction(rpc, payload)
		if err != nil || replayed != canonical {
			t.Fatal("mined replay produced another transaction")
		}
		t.Logf("%s: same proof bytes (%d), canonical txid %s, %d broadcast attempts", flow, len(payload), canonical, snapshot.Sends[raw])
	}
}
