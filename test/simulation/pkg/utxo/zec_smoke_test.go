//go:build mocknet

package utxo

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cosmos/cosmos-sdk/crypto/hd"
	"github.com/cosmos/cosmos-sdk/crypto/keyring"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

// First fail before sending; then let Zebra accept the retry but hide its reply.
// The production helper must resend identical bytes and prove acceptance by
// canonical txid/raw lookup after the simulated lost response.
type ambiguousZECNode struct {
	ZECBroadcastRPC
	sent [][]byte
}

func (n *ambiguousZECNode) BroadcastRawTx(payload []byte) (string, error) {
	n.sent = append(n.sent, bytes.Clone(payload))
	if len(n.sent) == 1 {
		return "", errors.New("verification cancelled")
	}
	txid, err := n.ZECBroadcastRPC.BroadcastRawTx(payload)
	if err != nil {
		return txid, err
	}
	return "", errors.New("timeout waiting for verification result")
}

// TestZECRegtestFundingRetry is opt-in and requires an isolated Zebra regtest
// running the checked-in startup script. It never starts or mines a node itself.
func TestZECRegtestFundingRetry(t *testing.T) {
	host := os.Getenv("ZEC_SMOKE_RPC")
	if host == "" {
		t.Skip("set ZEC_SMOKE_RPC to an isolated Zebra regtest endpoint")
	}
	cfg := cosmos.GetConfig()
	cfg.SetBech32PrefixForAccount(cmd.Bech32PrefixAccAddr, cmd.Bech32PrefixAccPub)
	cfg.SetBech32PrefixForValidator(cmd.Bech32PrefixValAddr, cmd.Bech32PrefixValPub)
	cfg.SetBech32PrefixForConsensusNode(cmd.Bech32PrefixConsAddr, cmd.Bech32PrefixConsPub)
	newClient := func(name, mnemonic string) *Client {
		t.Helper()
		kr := keyring.NewInMemory()
		if _, err := kr.NewAccount(name, mnemonic, "", cmd.BASEChainHDPath, hd.Secp256k1); err != nil {
			t.Fatal(err)
		}
		keys := NewExKeys(mayaclient.NewKeysWithKeybase(kr, name, ""))
		if !keys.IsMasterOrValidatorKey() {
			if err := keys.DeriveZecAccountFromMnemonic(mnemonic); err != nil {
				t.Fatal(err)
			}
		}
		client, err := NewClient(common.ZECChain, host, keys)
		if err != nil {
			t.Fatal(err)
		}
		return client.(*Client)
	}
	// These are the public deterministic mocknet accounts, never real funds.
	master := newClient("master", strings.Repeat("master ", 23)+"notice")
	user := newClient("bird", strings.Repeat("bird ", 23)+"asthma")
	if master.getAddress().String() != "tmGn7qKhnpbnwZPsaPt9XXAQz1Q3HAUCrwh" {
		t.Fatalf("unexpected mocknet miner address %s", master.getAddress())
	}
	deadline := time.Now().Add(15 * time.Minute)
	for {
		height, err := master.GetHeight()
		if err == nil && height >= 1000 {
			mature, err := master.GetMatureZECBalance()
			if err == nil && mature >= 2*common.One {
				t.Logf("ready height=%d mature=%d", height, mature)
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("Zebra did not finish warm-up with mature funding")
		}
		time.Sleep(time.Second)
	}
	before, err := user.GetAccount(nil)
	if err != nil {
		t.Fatal(err)
	}
	original := master.zecTxRPC
	injected := &ambiguousZECNode{ZECBroadcastRPC: original}
	master.zecTxRPC = injected
	tx := SimTx{Chain: common.ZECChain, ToAddress: user.getAddress(), Coin: common.NewCoin(common.ZECAsset, cosmos.NewUint(common.One)), Memo: "ZEC retry smoke"}
	payload, err := master.SignTx(tx)
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) < 4 || binary.LittleEndian.Uint32(payload[:4]) != 0x80000005 {
		t.Fatalf("expected MAYA v5 transaction, got %x", payload[:min(len(payload), 4)])
	}
	same, err := master.SignTx(tx)
	if err != nil || !bytes.Equal(payload, same) {
		t.Fatalf("pending signing changed bytes: %v", err)
	}
	txid, err := master.BroadcastTx(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(injected.sent) != 2 || !bytes.Equal(injected.sent[0], injected.sent[1]) {
		t.Fatalf("retry rebuilt transaction: %d broadcasts", len(injected.sent))
	}
	raw, err := original.GetRawTransaction(txid)
	if err != nil || !strings.EqualFold(raw, hex.EncodeToString(payload)) {
		t.Fatalf("acceptance raw mismatch: %v", err)
	}
	deadline = time.Now().Add(90 * time.Second)
	expected := before.Coins.GetCoin(common.ZECAsset).Amount.AddUint64(common.One)
	for {
		account, err := user.GetAccount(nil)
		if err == nil && account.Coins.GetCoin(common.ZECAsset).Amount.Equal(expected) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("funding did not confirm: %v", err)
		}
		time.Sleep(time.Second)
	}
	master.zecTxRPC = original
	replayed, err := master.BroadcastTx(payload)
	if err != nil || replayed != txid {
		t.Fatalf("mined replay acceptance: %s %v", replayed, err)
	}
	t.Logf("confirmed canonical txid=%s signed_bytes=%d identical_attempts=%d", txid, len(payload), len(injected.sent))
}
