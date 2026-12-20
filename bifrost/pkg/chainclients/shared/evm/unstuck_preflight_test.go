package evm

import (
	"context"
	"errors"
	"math/big"
	"testing"

	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type unstuckKeysignBridge struct {
	mayaclient.MayachainBridge
	txOut stypes.TxOut
	err   error
}

func (b unstuckKeysignBridge) GetKeysignWithContext(context.Context, int64, string) (stypes.TxOut, error) {
	return b.txOut, b.err
}

func unstuckTxOutItem() stypes.TxOutItem {
	pubKey := types.GetRandomPubKey()
	to, _ := types.GetRandomPubKey().GetAddress(common.ETHChain)
	inHash := types.GetRandomTxHash()
	return stypes.TxOutItem{
		Chain:       common.ETHChain,
		ToAddress:   to,
		VaultPubKey: pubKey,
		Coins:       common.Coins{common.NewCoin(common.ETHAsset, cosmos.NewUint(100000000))},
		Memo:        "OUT:" + inHash.String(),
		MaxGas:      common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(100000))},
		GasRate:     5,
		InHash:      inHash,
		Height:      800,
	}
}

func unstuckTxArrayItem(tx stypes.TxOutItem, outHash common.TxID) stypes.TxArrayItem {
	return stypes.TxArrayItem{
		Chain:       tx.Chain,
		ToAddress:   tx.ToAddress,
		VaultPubKey: tx.VaultPubKey,
		Coin:        tx.Coins[0],
		Memo:        tx.Memo,
		MaxGas:      tx.MaxGas,
		GasRate:     tx.GasRate,
		InHash:      tx.InHash,
		OutHash:     outHash,
	}
}

func TestEVMUnstuckIntent(t *testing.T) {
	tx := unstuckTxOutItem()
	other := unstuckTxOutItem()
	open := unstuckTxArrayItem(tx, "")
	rescheduled := unstuckTxArrayItem(tx, common.BlankTxID)
	recorded := unstuckTxArrayItem(tx, types.GetRandomTxHash())
	for _, tc := range []struct {
		name     string
		items    []stypes.TxArrayItem
		signable bool
	}{
		{"scheduled", []stypes.TxArrayItem{open}, true},
		{"rescheduled", []stypes.TxArrayItem{rescheduled}, true},
		{"recorded", []stypes.TxArrayItem{recorded}, false},
		{"open then recorded", []stypes.TxArrayItem{open, recorded}, false},
		{"recorded then rescheduled", []stypes.TxArrayItem{recorded, rescheduled}, false},
		{"not scheduled", []stypes.TxArrayItem{unstuckTxArrayItem(other, "")}, false},
		{"empty keysign", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := tx
			bridge := unstuckKeysignBridge{txOut: stypes.TxOut{Height: tx.Height, TxArray: tc.items}}
			intent, err := EVMUnstuckIntent(t.Context(), bridge, &req, tx.Chain, tx.VaultPubKey)
			if !tc.signable {
				if !errors.Is(err, ErrKeepUnstuckPending) {
					t.Fatalf("want a pending record, got intent %s and error %v", intent.Type, err)
				}
				return
			}
			if err != nil || intent.Type != tss.SigningIntentEVMUnstuck || intent.Height != tx.Height {
				t.Fatalf("want cancel intent at height %d, got %+v and error %v", tx.Height, intent, err)
			}
		})
	}

	_, err := EVMUnstuckIntent(t.Context(), unstuckKeysignBridge{}, nil, tx.Chain, tx.VaultPubKey)
	if !errors.Is(err, ErrKeepUnstuckPending) {
		t.Fatalf("missing context must keep the record: %v", err)
	}
	lookupErr := errors.New("bridge down")
	if _, err = EVMUnstuckIntent(t.Context(), unstuckKeysignBridge{err: lookupErr}, &tx, tx.Chain, tx.VaultPubKey); !errors.Is(err, lookupErr) {
		t.Fatal("keysign lookup failure was not returned")
	}
	if _, err = EVMUnstuckIntent(t.Context(), unstuckKeysignBridge{}, &tx, tx.Chain, other.VaultPubKey); !errors.Is(err, ErrKeepUnstuckPending) {
		t.Fatal("mismatched vault must keep the record")
	}
	if _, err = EVMUnstuckIntent(t.Context(), unstuckKeysignBridge{}, &tx, common.AVAXChain, tx.VaultPubKey); !errors.Is(err, ErrKeepUnstuckPending) {
		t.Fatal("mismatched chain must keep the record")
	}
}

func TestValidateEVMUnstuckTx(t *testing.T) {
	tx := unstuckTxOutItem()
	vault, err := tx.VaultPubKey.GetAddress(common.ETHChain)
	if err != nil {
		t.Fatal(err)
	}
	vaultAddr := ecommon.HexToAddress(vault.String())
	otherAddr := ecommon.HexToAddress("0x7d182d6a138eaa06f6f452bc3f8fc57e17d1e193")
	intent := tss.NewEVMUnstuckSigningIntent(tx, tx.Height)
	cancel := etypes.NewTransaction(2, vaultAddr, big.NewInt(0), 21000, big.NewInt(10), nil)
	if err = validateEVMUnstuckTx(cancel, tx.VaultPubKey.String(), intent); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		tx     *etypes.Transaction
		pool   string
		intent tss.SigningIntent
	}{
		{"value", etypes.NewTransaction(2, vaultAddr, big.NewInt(1), 21000, big.NewInt(10), nil), tx.VaultPubKey.String(), intent},
		{"calldata", etypes.NewTransaction(2, vaultAddr, big.NewInt(0), 21000, big.NewInt(10), []byte{1}), tx.VaultPubKey.String(), intent},
		{"not vault", etypes.NewTransaction(2, otherAddr, big.NewInt(0), 21000, big.NewInt(10), nil), tx.VaultPubKey.String(), intent},
		{"contract creation", etypes.NewContractCreation(2, big.NewInt(0), 21000, big.NewInt(10), nil), tx.VaultPubKey.String(), intent},
		{"other vault", cancel, types.GetRandomPubKey().String(), intent},
		{"not evm", cancel, tx.VaultPubKey.String(), func() tss.SigningIntent {
			i := intent
			i.TxOut.Chain = common.BTCChain
			return i
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateEVMUnstuckTx(tc.tx, tc.pool, tc.intent); err == nil {
				t.Fatal("invalid cancel transaction accepted")
			}
		})
	}
}

// TestSignTSSBindsUnstuckHash checks that the wrapper hands RemoteSign an
// unstuck intent bound to the hash of the cancel transaction it inspected.
func TestSignTSSBindsUnstuckHash(t *testing.T) {
	tx := unstuckTxOutItem()
	vault, err := tx.VaultPubKey.GetAddress(common.ETHChain)
	if err != nil {
		t.Fatal(err)
	}
	km := &intentRecordingKeyManager{}
	w, err := NewKeySignWrapper(nil, types.GetRandomPubKey(), km, big.NewInt(1), "ETH")
	if err != nil {
		t.Fatal(err)
	}
	cancel := etypes.NewTransaction(2, ecommon.HexToAddress(vault.String()), big.NewInt(0), 21000, big.NewInt(10), nil)
	_, _ = w.Sign(cancel, tx.VaultPubKey, tss.NewEVMUnstuckSigningIntent(tx, tx.Height))
	hash := w.signer.Hash(cancel)
	if km.calls != 1 || string(km.intent.MessageHash) != string(hash[:]) {
		t.Fatalf("cancel hash not bound: calls=%d", km.calls)
	}

	// An invalid cancel never reaches RemoteSign.
	bad := etypes.NewTransaction(2, ecommon.HexToAddress(vault.String()), big.NewInt(1), 21000, big.NewInt(10), nil)
	if _, err = w.Sign(bad, tx.VaultPubKey, tss.NewEVMUnstuckSigningIntent(tx, tx.Height)); err == nil {
		t.Fatal("invalid cancel signed")
	}
	if km.calls != 1 {
		t.Fatal("invalid cancel reached RemoteSign")
	}
}

type intentRecordingKeyManager struct {
	tss.MockMayachainKeyManager
	calls  int
	intent tss.SigningIntent
}

func (k *intentRecordingKeyManager) RemoteSign(_ []byte, _ common.SigningAlgo, _ string, intent tss.SigningIntent) ([]byte, []byte, error) {
	k.calls++
	k.intent = intent
	return nil, nil, errors.New("test signer")
}
