package tron

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"

	ecrypto "github.com/ethereum/go-ethereum/crypto"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/keysign"
	"gitlab.com/mayachain/mayanode/common"
)

// TestSignTxPassesTxOutSigningIntent: a TSS-signed TRX or TRC20 outbound hands
// the TSS signer the scheduled TxOut and its MAYAChain height.
func TestSignTxPassesTxOutSigningIntent(t *testing.T) {
	for _, outbound := range []func(testKey, string) stypes.TxOutItem{trxOutbound, usdtOutbound} {
		srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
		prime(srv, bridge)
		fundVault(srv, vault, 1_000_000_000)
		ftss := &fakeTSS{sign: func(msg []byte, _ string, _ int64) ([]byte, []byte, error) {
			sig, err := ecrypto.Sign(msg, vault.priv)
			return sig[:64], sig[64:], err
		}}
		c := newTestClient(t, srv, bridge, vault, ftss)
		item := outbound(vault, user.addr)
		signed, _, _, err := c.SignTx(item, item.Height)
		if err != nil || signed == nil {
			t.Fatalf("%s: sign: %v", item.Coins[0].Asset, err)
		}
		if len(ftss.intents) != 1 {
			t.Fatalf("%s: %d intents", item.Coins[0].Asset, len(ftss.intents))
		}
		intent := ftss.intents[0]
		if intent.Type != tss.SigningIntentTxOut || intent.Height != item.Height || !intent.TxOut.Equals(item) {
			t.Fatalf("%s: wrong intent %+v", item.Coins[0].Asset, intent)
		}
	}
}

// keysignBridge answers the signing gate's /keysign lookup with scheduled; the
// rest (version, height) comes from the client's fake bridge.
type keysignBridge struct {
	mayaclient.MayachainBridge
	scheduled []stypes.TxArrayItem
}

func (b keysignBridge) GetKeysignWithContext(_ context.Context, height int64, _ string) (stypes.TxOut, error) {
	return stypes.TxOut{Height: height, TxArray: b.scheduled}, nil
}

// vaultTssServer signs every message with the vault key, like a TSS party.
type vaultTssServer struct {
	vault testKey
	calls int
}

func (s *vaultTssServer) KeySign(req keysign.Request) (keysign.Response, error) {
	s.calls++
	resp := keysign.Response{Status: 1}
	for _, msg := range req.Messages {
		digest, err := base64.StdEncoding.DecodeString(msg)
		if err != nil {
			return keysign.Response{}, err
		}
		sig, err := ecrypto.Sign(digest, s.vault.priv)
		if err != nil {
			return keysign.Response{}, err
		}
		resp.Signatures = append(resp.Signatures, keysign.Signature{
			Msg:        msg,
			R:          base64.StdEncoding.EncodeToString(sig[:32]),
			S:          base64.StdEncoding.EncodeToString(sig[32:64]),
			RecoveryID: base64.StdEncoding.EncodeToString(sig[64:]),
		})
	}
	return resp, nil
}

func scheduledItem(item stypes.TxOutItem) stypes.TxArrayItem {
	return stypes.TxArrayItem{
		Chain:       item.Chain,
		ToAddress:   item.ToAddress,
		VaultPubKey: item.VaultPubKey,
		Coin:        item.Coins[0],
		Memo:        item.Memo,
		MaxGas:      item.MaxGas,
		GasRate:     item.GasRate,
		InHash:      item.InHash,
	}
}

// TestRealKeySignGatesTRON: through the real KeySign, a TRC20 outbound that
// MAYAChain scheduled is signed, while one it did not schedule, or one that
// was rescheduled (blank out hash), is refused before it reaches TSS.
func TestRealKeySignGatesTRON(t *testing.T) {
	for _, tc := range []struct {
		name     string
		schedule func(stypes.TxOutItem) []stypes.TxArrayItem
		signed   bool
	}{
		{"scheduled", func(item stypes.TxOutItem) []stypes.TxArrayItem { return []stypes.TxArrayItem{scheduledItem(item)} }, true},
		{"not scheduled", func(stypes.TxOutItem) []stypes.TxArrayItem { return nil }, false},
		{"other amount", func(item stypes.TxOutItem) []stypes.TxArrayItem {
			other := scheduledItem(item)
			other.Coin.Amount = other.Coin.Amount.AddUint64(1)
			return []stypes.TxArrayItem{other}
		}, false},
		{"rescheduled", func(item stypes.TxOutItem) []stypes.TxArrayItem {
			rescheduled := scheduledItem(item)
			rescheduled.OutHash = common.BlankTxID
			return []stypes.TxArrayItem{rescheduled}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
			prime(srv, bridge)
			fundVault(srv, vault, 1_000_000_000)
			item := usdtOutbound(vault, user.addr)
			server := &vaultTssServer{vault: vault}
			ks, err := tss.NewKeySign(server, keysignBridge{MayachainBridge: bridge, scheduled: tc.schedule(item)})
			if err != nil {
				t.Fatal(err)
			}
			c := newTestClient(t, srv, bridge, vault, ks)
			ks.Start()
			defer ks.Stop()

			signed, _, _, err := c.SignTx(item, item.Height)
			if tc.signed {
				if err != nil || signed == nil || server.calls != 1 {
					t.Fatalf("scheduled outbound not signed: %v (keysign calls %d)", err, server.calls)
				}
				return
			}
			var refused tss.UnauthorizedSignRequestError
			if !errors.As(err, &refused) || signed != nil {
				t.Fatalf("want a refused signing request, got %v", err)
			}
			if server.calls != 0 {
				t.Fatal("refused request reached TSS")
			}
		})
	}

	// no intent at all is refused too
	vault := newTestKey(t)
	server := &vaultTssServer{vault: vault}
	ks, err := tss.NewKeySign(server, keysignBridge{MayachainBridge: newFakeBridge()})
	if err != nil {
		t.Fatal(err)
	}
	ks.Start()
	defer ks.Stop()
	_, _, err = ks.RemoteSignAtHeight(make([]byte, 32), common.SigningAlgoSecp256k1, vault.pub.String(), 1000, tss.SigningIntent{})
	var refused tss.UnauthorizedSignRequestError
	if !errors.As(err, &refused) || server.calls != 0 {
		t.Fatalf("missing intent not refused before TSS: %v", err)
	}
}
