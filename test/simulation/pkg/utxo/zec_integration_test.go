//go:build mocknet

package utxo

import (
	"bytes"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cosmos/cosmos-sdk/crypto/hd"
	"github.com/cosmos/cosmos-sdk/crypto/keyring"
	"github.com/rs/zerolog"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	zecrpc "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/zecintegration"
)

// Ported from THORNode's TestZecIsolatedFunding, extended with MAYA shielded
// recipients and canonical ZIP-244 identities. Requires a fresh, isolated Zebra
// using the normal simulation miner and activation schedule; never a live node.
func TestZecIsolatedFunding(t *testing.T) {
	endpoint := os.Getenv("ZEC_SIM_INTEGRATION_RPC_URL")
	if endpoint == "" {
		t.Skip("set ZEC_SIM_INTEGRATION_RPC_URL to a fresh isolated simulation Zebra")
	}
	cfg := cosmos.GetConfig()
	cfg.SetBech32PrefixForAccount(cmd.Bech32PrefixAccAddr, cmd.Bech32PrefixAccPub)
	cfg.SetBech32PrefixForValidator(cmd.Bech32PrefixValAddr, cmd.Bech32PrefixValPub)
	cfg.SetBech32PrefixForConsensusNode(cmd.Bech32PrefixConsAddr, cmd.Bech32PrefixConsPub)
	newClient := func(name, mnemonic, host string) *Client {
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
		result, ok := client.(*Client)
		if !ok {
			t.Fatal("unexpected ZEC client type")
		}
		return result
	}
	proxy := zecintegration.NewLostResponseProxy(t, endpoint, false)
	master := newClient("master", strings.Repeat("master ", 23)+"notice", proxy.URL)
	deadline := time.Now().Add(15 * time.Minute)
	for {
		height, err := master.GetHeight()
		if err == nil && height >= 1000 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Zebra did not finish warm-up")
		}
		time.Sleep(time.Second)
	}
	mnemonics := []string{
		"abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about",
		"zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo zoo wrong",
	}
	users := make([]*Client, 0, len(mnemonics))
	for _, mnemonic := range mnemonics {
		user := newClient("user", mnemonic, endpoint)
		account, err := user.GetAccount(nil)
		if err != nil {
			t.Fatal(err)
		}
		if !account.Coins.GetCoin(common.ZECAsset).Amount.IsZero() {
			t.Fatal("integration requires fresh recipient state")
		}
		users = append(users, user)
	}
	hashes := map[string]bool{}
	send := func(to common.Address, memo string, amount uint64) (string, []byte) {
		t.Helper()
		tx := SimTx{Chain: common.ZECChain, ToAddress: to, Coin: common.NewCoin(common.ZECAsset, cosmos.NewUint(amount)), Memo: memo}
		raw, err := master.SignTx(tx)
		if err != nil {
			t.Fatal(err)
		}
		replay, err := master.SignTx(tx)
		if err != nil || !bytes.Equal(raw, replay) {
			t.Fatalf("pending payload changed: %v", err)
		}
		canonical, err := zec.TxidFromRaw(raw)
		if err != nil {
			t.Fatal(err)
		}
		txid, err := master.BroadcastTx(raw)
		if err != nil {
			t.Fatal(err)
		}
		if txid != canonical || hashes[txid] {
			t.Fatalf("unexpected or duplicate identity: %s canonical=%s", txid, canonical)
		}
		hashes[txid] = true
		deadline := time.Now().Add(60 * time.Second)
		for {
			tx, err := master.zecClient.GetRawTransactionVerbose(txid)
			if err == nil && tx != nil && tx.Confirmations > 0 && tx.BlockHash != "" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("payment did not confirm: %s %v", txid, err)
			}
			time.Sleep(100 * time.Millisecond)
		}
		stored, err := master.zecTxRPC.GetRawTransaction(txid)
		if err != nil || !strings.EqualFold(stored, hex.EncodeToString(raw)) {
			t.Fatalf("accepted bytes changed: %v", err)
		}
		return txid, raw
	}
	for round := 1; round <= 20; round++ {
		for _, user := range users {
			send(user.getAddress(), "SIMULATION:startup-race", 5*common.One)
			account, err := user.GetAccount(nil)
			if err != nil {
				t.Fatal(err)
			}
			target := cosmos.NewUint(uint64(round) * 5 * common.One)
			if !account.Coins.GetCoin(common.ZECAsset).Amount.Equal(target) {
				t.Fatalf("wrong cumulative payment: got %s want %s", account.Coins, target)
			}
		}
	}
	snapshot := proxy.Snapshot()
	if len(hashes) != 40 || len(snapshot.Sends) != 40 || len(snapshot.Lost) != 1 || snapshot.HiddenLookups != 1 {
		t.Fatalf("funding fault was not exercised: %+v", snapshot)
	}
	for raw, txid := range snapshot.Lost {
		if snapshot.Sends[raw] < 2 || !hashes[txid] {
			t.Fatal("lost acceptance did not retry identical bytes")
		}
	}
	if master.pendingZEC != nil || len(master.spentUtxos) == 0 {
		t.Fatal("incorrect pending/reservation state after acceptance")
	}
	t.Log("confirmed 40 distinct payments; both transparent recipients received exactly 100 ZEC")

	// After NU6.3 a full UA selects its usable Sapling receiver. Orchard funding
	// is covered separately by the existing activation-boundary E2E runner.
	shieldedProxy := zecintegration.NewLostResponseProxy(t, endpoint, true)
	rpc, err := zecrpc.NewZcashClient(shieldedProxy.URL, "mayachain", "password", 0, zerolog.Nop(), zecRPCTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rpc.Shutdown)
	master.zecTxRPC = rpc
	for i, user := range users {
		for _, destination := range []string{user.zecAccount.Sapling, user.zecAccount.Unified} {
			amount := uint64(i+1) * common.One
			txid, raw := send(common.Address(destination), "SIMULATION:shielded-retry", amount)
			tx, err := master.zecClient.GetRawTransactionVerbose(txid)
			if err != nil {
				t.Fatal(err)
			}
			header, err := master.zecClient.GetBlockHeader(tx.BlockHash)
			if err != nil {
				t.Fatal(err)
			}
			outputs, err := zec.DecryptShieldedOutputs(raw, zec.NetworkRegtest, uint32(header.Height))
			if err != nil || len(outputs) != 1 {
				t.Fatalf("decode shielded receipt: %+v %v", outputs, err)
			}
			output := outputs[0]
			if output.Pool != zec.ShieldedPoolSapling || output.Address != user.zecAccount.Sapling || output.Amount != amount || output.Memo != "SIMULATION:shielded-retry" {
				t.Fatalf("wrong shielded receiver, amount or memo: %+v", output)
			}
			notes, err := zec.DecryptNotesInTx(mnemonics[i], zec.NetworkRegtest, raw, uint32(header.Height))
			if err != nil || len(notes) != 1 || notes[0].Value != amount {
				t.Fatalf("shielded receipt not exact: notes=%+v err=%v", notes, err)
			}
		}
	}
	snapshot = shieldedProxy.Snapshot()
	if len(snapshot.Sends) != 4 || len(snapshot.Lost) != 4 || snapshot.HiddenLookups != 4 {
		t.Fatalf("shielded faults missing: %+v", snapshot)
	}
	for raw, txid := range snapshot.Lost {
		if snapshot.Sends[raw] < 2 || !hashes[txid] {
			t.Fatal("shielded proof bytes changed on retry")
		}
	}
	t.Log("confirmed four exact Sapling/UA receipts despite lost acceptance replies; retained identical proofs and ZIP-244 txids")
}
