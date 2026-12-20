package tss

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// gateBridge answers the two MAYAChain lookups the signing gate makes.
type gateBridge struct {
	mayaclient.MayachainBridge
	keysign      stypes.TxOut
	keysignErr   error
	keysignCalls int
	vault        types.Vault
	vaultErr     error
}

func (b *gateBridge) GetKeysignWithContext(_ context.Context, height int64, _ string) (stypes.TxOut, error) {
	b.keysignCalls++
	if b.keysignErr != nil {
		return stypes.TxOut{}, b.keysignErr
	}
	out := b.keysign
	if out.Height == 0 && len(out.TxArray) > 0 {
		out.Height = height
	}
	return out, nil
}

func (b *gateBridge) GetVaultWithContext(context.Context, string) (types.Vault, error) {
	return b.vault, b.vaultErr
}

func scheduledItem(tx stypes.TxOutItem, outHash common.TxID) stypes.TxArrayItem {
	return stypes.TxArrayItem{
		Chain:                 tx.Chain,
		ToAddress:             tx.ToAddress,
		VaultPubKey:           tx.VaultPubKey,
		Coin:                  tx.Coins[0],
		Memo:                  tx.Memo,
		MaxGas:                tx.MaxGas,
		GasRate:               tx.GasRate,
		InHash:                tx.InHash,
		OutHash:               outHash,
		Aggregator:            tx.Aggregator,
		AggregatorTargetAsset: tx.AggregatorTargetAsset,
		AggregatorTargetLimit: tx.AggregatorTargetLimit,
		VaultPubKeyEddsa:      tx.VaultPubKeyEddsa,
	}
}

func testOutbound(chain common.Chain) stypes.TxOutItem {
	inHash := types.GetRandomTxHash()
	tx := stypes.TxOutItem{
		Chain:       chain,
		ToAddress:   common.Address("to-address"),
		VaultPubKey: types.GetRandomPubKey(),
		Coins:       common.Coins{common.NewCoin(chain.GetGasAsset(), cosmos.NewUint(100))},
		Memo:        "OUT:" + inHash.String(),
		MaxGas:      common.Gas{common.NewCoin(chain.GetGasAsset(), cosmos.NewUint(10))},
		GasRate:     5,
		InHash:      inHash,
		Height:      100,
	}
	if chain.GetSigningAlgo() == common.SigningAlgoEd25519 {
		tx.VaultPubKeyEddsa = types.GetRandomEd25519PubKey()
	}
	return tx
}

func signingKey(tx stypes.TxOutItem) string {
	if tx.Chain.GetSigningAlgo() == common.SigningAlgoEd25519 {
		return tx.VaultPubKeyEddsa.String()
	}
	return tx.VaultPubKey.String()
}

func assertUnauthorized(t *testing.T, err error, reason string) {
	t.Helper()
	var refused UnauthorizedSignRequestError
	if !errors.As(err, &refused) {
		t.Fatalf("want unauthorized error with %q, got %v", reason, err)
	}
	if !strings.Contains(refused.Reason, reason) {
		t.Fatalf("want reason %q, got %q", reason, refused.Reason)
	}
}

func TestRemoteSignRefusesMissingIntentBeforeTSS(t *testing.T) {
	server := &recordingHeightSigner{}
	signer, err := NewKeySign(server, &gateBridge{})
	if err != nil {
		t.Fatal(err)
	}
	signer.Start()
	defer signer.Stop()
	_, _, err = signer.RemoteSign([]byte("digest"), common.SigningAlgoSecp256k1, "vault", SigningIntent{})
	assertUnauthorized(t, err, "missing signing intent")
	_, _, err = signer.RemoteSignAtHeight([]byte("digest"), common.SigningAlgoSecp256k1, "vault", 140, SigningIntent{})
	assertUnauthorized(t, err, "missing signing intent")
	if len(server.requests) != 0 {
		t.Fatal("refused request reached TSS")
	}
}

func TestRemoteSignSignsScheduledTxOut(t *testing.T) {
	tx := testOutbound(common.BTCChain)
	bridge := &gateBridge{
		MayachainBridge: &heightSigningBridge{height: 140},
		keysign:         stypes.TxOut{TxArray: []stypes.TxArrayItem{scheduledItem(tx, "")}},
	}
	server := &recordingHeightSigner{}
	signer, err := NewKeySign(server, bridge)
	if err != nil {
		t.Fatal(err)
	}
	signer.Start()
	defer signer.Stop()
	sig, _, err := signer.RemoteSign([]byte("digest"), common.SigningAlgoSecp256k1, tx.VaultPubKey.String(), NewTxOutSigningIntent(tx, tx.Height))
	if err != nil {
		t.Fatal(err)
	}
	if len(sig) != 64 || len(server.requests) != 1 {
		t.Fatalf("scheduled outbound was not signed: %d %d", len(sig), len(server.requests))
	}
	// The intent height is only used for the /keysign lookup. The TSS round
	// keeps the live MAYAChain height.
	if server.requests[0].BlockHeight != 140 {
		t.Fatalf("unexpected TSS round height %d", server.requests[0].BlockHeight)
	}
}

func TestAuthorizeTxOut(t *testing.T) {
	for _, chain := range []common.Chain{common.BTCChain, common.BCHChain, common.ETHChain, common.ADAChain, common.XRDChain, common.THORChain, common.TRONChain, common.SOLChain} {
		tx := testOutbound(chain)
		algo := chain.GetSigningAlgo()
		ks := &KeySign{bridge: &gateBridge{keysign: stypes.TxOut{TxArray: []stypes.TxArrayItem{scheduledItem(tx, "")}}}}
		if err := ks.authorizeRemoteSign(t.Context(), []byte("digest"), algo, signingKey(tx), NewTxOutSigningIntent(tx, tx.Height)); err != nil {
			t.Fatalf("%s: %v", chain, err)
		}
	}
}

func TestAuthorizeTxOutUsesScheduledIdentity(t *testing.T) {
	addr := common.Address("cGfHiC6Kgg3FpFZvgwGcswsCRtp4aBP2fzuXRQPizuN")
	otherAddr := common.Address("cGfhiC6Kgg3FpFZvgwGcswsCRtp4aBP2fzuXRQPizuN")
	solID := common.TxID("4Pk2kHbW4epUZS6HTLBv2JpcXJvo1uNbGv5wEHqyAKfd8HKa9Mqrchj1QD3R7g37vgi5eNSUtN9KTKSzxKyh9r9v")
	otherID := common.TxID("4Pk2KHbW4epUZS6HTLBv2JpcXJvo1uNbGv5wEHqyAKfd8HKa9Mqrchj1QD3R7g37vgi5eNSUtN9KTKSzxKyh9r9v")
	if !common.IsValidSOLAddress(addr.String()) || !common.IsValidSOLAddress(otherAddr.String()) ||
		!common.IsSOLTxSignature(solID.String()) || !common.IsSOLTxSignature(otherID.String()) {
		t.Fatal("invalid case-variant fixtures")
	}

	for _, tc := range []struct {
		name   string
		chain  common.Chain
		mutate func(*stypes.TxOutItem)
	}{
		{"SOL recipient", common.SOLChain, func(tx *stypes.TxOutItem) { tx.ToAddress = otherAddr }},
		{"SOL inbound for another chain", common.ETHChain, func(tx *stypes.TxOutItem) { tx.InHash = otherID }},
		{"wire memo", common.ETHChain, func(tx *stypes.TxOutItem) { tx.Memo = "OUT:" + otherID.String() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := testOutbound(tc.chain)
			if tc.chain.Equals(common.SOLChain) {
				tx.ToAddress = addr
			}
			tx.InHash = solID
			tx.Memo = "OUT:" + solID.String()
			ks := &KeySign{bridge: &gateBridge{keysign: stypes.TxOut{TxArray: []stypes.TxArrayItem{scheduledItem(tx, "")}}}}
			algo, pubKey := tc.chain.GetSigningAlgo(), signingKey(tx)
			if err := ks.authorizeRemoteSign(t.Context(), []byte("digest"), algo, pubKey, NewTxOutSigningIntent(tx, tx.Height)); err != nil {
				t.Fatal(err)
			}
			tc.mutate(&tx)
			assertUnauthorized(t, ks.authorizeRemoteSign(t.Context(), []byte("digest"), algo, pubKey, NewTxOutSigningIntent(tx, tx.Height)), "not found in scheduled keysign")
		})
	}
}

func TestAuthorizeSecpTxOutWithLegacyVaultKeyFields(t *testing.T) {
	tx := testOutbound(common.ETHChain)
	tx.VaultPubKeyEddsa = types.GetRandomEd25519PubKey()
	limit := cosmos.ZeroUint()
	tx.AggregatorTargetLimit = &limit
	item := scheduledItem(tx, "")
	item.VaultPubKeyEddsa = common.EmptyPubKey
	ks := &KeySign{bridge: &gateBridge{keysign: stypes.TxOut{TxArray: []stypes.TxArrayItem{item}}}}
	if err := ks.authorizeRemoteSign(t.Context(), []byte("digest"), common.SigningAlgoSecp256k1, signingKey(tx), NewTxOutSigningIntent(tx, tx.Height)); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteSignRefusesInvalidAmounts(t *testing.T) {
	var negative cosmos.Uint
	if err := json.Unmarshal([]byte(`"-1"`), &negative); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		amount cosmos.Uint
	}{
		{"unset", cosmos.Uint{}},
		{"negative", negative},
	} {
		t.Run(tc.name, func(t *testing.T) {
			consolidation, vault := consolidationFixture(t, common.BTCChain)
			consolidation.Coins[0].Amount = tc.amount
			tx := testOutbound(common.BTCChain)
			row := scheduledItem(tx, "")
			bridge := &gateBridge{
				MayachainBridge: &heightSigningBridge{height: 140},
				vault:           vault,
				keysign:         stypes.TxOut{TxArray: []stypes.TxArrayItem{row}},
			}
			server := &recordingHeightSigner{}
			signer, err := NewKeySign(server, bridge)
			if err != nil {
				t.Fatal(err)
			}
			signer.Start()
			defer signer.Stop()
			sign := func(tx stypes.TxOutItem, intent SigningIntent, reason string) {
				t.Helper()
				_, _, err := signer.RemoteSignAtHeight([]byte("digest"), common.SigningAlgoSecp256k1, tx.VaultPubKey.String(), 140, intent)
				assertUnauthorized(t, err, reason)
			}
			sign(consolidation, NewUTXOConsolidationSigningIntent(consolidation, 100), "amount must be positive")

			// Check both sides of the comparison. A malformed schedule entry
			// cannot authorize even a request that carries the same value.
			request := tx
			request.Coins = common.Coins{common.NewCoin(common.BTCAsset, tc.amount)}
			sign(request, NewTxOutSigningIntent(request, tx.Height), "not found in scheduled keysign")
			bridge.keysign.TxArray[0].Coin.Amount = tc.amount
			sign(tx, NewTxOutSigningIntent(tx, tx.Height), "not found in scheduled keysign")
			sign(request, NewTxOutSigningIntent(request, tx.Height), "not found in scheduled keysign")

			// A present aggregator limit still needs an initialized,
			// non-negative value. An explicit zero remains valid.
			request = tx
			request.AggregatorTargetLimit = &tc.amount
			bridge.keysign.TxArray[0] = scheduledItem(request, "")
			sign(request, NewTxOutSigningIntent(request, tx.Height), "not found in scheduled keysign")
			if len(server.requests) != 0 {
				t.Fatal("refused amounts reached TSS")
			}
		})
	}
}

// A TRC20 outbound is matched on its token coin like any other asset.
func TestAuthorizeTRC20TxOut(t *testing.T) {
	tx := testOutbound(common.TRONChain)
	usdt, err := common.NewAsset("TRON.USDT-TR7NHQJEKQXGTCI8Q8ZY4PL8OTSZGJLJ6T")
	if err != nil {
		t.Fatal(err)
	}
	tx.Coins = common.Coins{common.NewCoin(usdt, cosmos.NewUint(1_234_500))}
	ks := &KeySign{bridge: &gateBridge{keysign: stypes.TxOut{TxArray: []stypes.TxArrayItem{scheduledItem(tx, "")}}}}
	if err = ks.authorizeRemoteSign(t.Context(), []byte("digest"), common.SigningAlgoSecp256k1, tx.VaultPubKey.String(), NewTxOutSigningIntent(tx, tx.Height)); err != nil {
		t.Fatal(err)
	}
	// the same amount of TRX is a different outbound
	trx := tx
	trx.Coins = common.Coins{common.NewCoin(common.TRXAsset, cosmos.NewUint(1_234_500))}
	assertUnauthorized(t, ks.authorizeRemoteSign(t.Context(), []byte("digest"), common.SigningAlgoSecp256k1, tx.VaultPubKey.String(), NewTxOutSigningIntent(trx, tx.Height)), "not found in scheduled keysign")
}

func TestAuthorizeTxOutRefusals(t *testing.T) {
	tx := testOutbound(common.BTCChain)
	other := testOutbound(common.BTCChain)
	signed := types.GetRandomTxHash()
	for _, tc := range []struct {
		name    string
		mutate  func(*stypes.TxOutItem, *int64, *string, *common.SigningAlgo)
		keysign []stypes.TxArrayItem
		reason  string
	}{
		{"not scheduled", nil, []stypes.TxArrayItem{scheduledItem(other, "")}, "not found in scheduled keysign"},
		{"empty keysign", nil, nil, "not found in scheduled keysign"},
		{"already signed", nil, []stypes.TxArrayItem{scheduledItem(tx, signed)}, "already has an out hash"},
		{"rescheduled", nil, []stypes.TxArrayItem{scheduledItem(tx, common.BlankTxID)}, "already has an out hash"},
		{"different amount", func(tx *stypes.TxOutItem, _ *int64, _ *string, _ *common.SigningAlgo) {
			tx.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(101))}
		}, []stypes.TxArrayItem{scheduledItem(tx, "")}, "not found in scheduled keysign"},
		{"different recipient", func(tx *stypes.TxOutItem, _ *int64, _ *string, _ *common.SigningAlgo) {
			tx.ToAddress = "attacker"
		}, []stypes.TxArrayItem{scheduledItem(tx, "")}, "not found in scheduled keysign"},
		{"missing height", func(_ *stypes.TxOutItem, h *int64, _ *string, _ *common.SigningAlgo) {
			*h = 0
		}, []stypes.TxArrayItem{scheduledItem(tx, "")}, "missing txout height"},
		{"intent out hash", func(tx *stypes.TxOutItem, _ *int64, _ *string, _ *common.SigningAlgo) {
			tx.OutHash = signed
		}, []stypes.TxArrayItem{scheduledItem(tx, "")}, "txout already has an out hash"},
		{"other vault key", func(_ *stypes.TxOutItem, _ *int64, pk *string, _ *common.SigningAlgo) {
			*pk = other.VaultPubKey.String()
		}, []stypes.TxArrayItem{scheduledItem(tx, "")}, "pool pubkey does not match"},
		{"algo mismatch", func(_ *stypes.TxOutItem, _ *int64, _ *string, algo *common.SigningAlgo) {
			*algo = common.SigningAlgoEd25519
		}, []stypes.TxArrayItem{scheduledItem(tx, "")}, "signing algo mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := tx
			req.Coins = append(common.Coins(nil), tx.Coins...)
			height := tx.Height
			pk := tx.VaultPubKey.String()
			algo := common.SigningAlgoSecp256k1
			if tc.mutate != nil {
				tc.mutate(&req, &height, &pk, &algo)
			}
			ks := &KeySign{bridge: &gateBridge{keysign: stypes.TxOut{TxArray: tc.keysign}}}
			err := ks.authorizeRemoteSign(t.Context(), []byte("digest"), algo, pk, NewTxOutSigningIntent(req, height))
			assertUnauthorized(t, err, tc.reason)
		})
	}
}

func TestAuthorizeTxOutChecksEddsaVaultKey(t *testing.T) {
	tx := testOutbound(common.ADAChain)
	scheduled := scheduledItem(tx, "")
	// TxOutItem.Equals stops before the EdDSA key when no aggregator limit is
	// set. The gate must still refuse a request for a different EdDSA vault.
	scheduled.VaultPubKeyEddsa = types.GetRandomEd25519PubKey()
	ks := &KeySign{bridge: &gateBridge{keysign: stypes.TxOut{TxArray: []stypes.TxArrayItem{scheduled}}}}
	err := ks.authorizeRemoteSign(t.Context(), []byte("digest"), common.SigningAlgoEd25519, tx.VaultPubKeyEddsa.String(), NewTxOutSigningIntent(tx, tx.Height))
	assertUnauthorized(t, err, "not found in scheduled keysign")
	// The EdDSA chain must sign with the EdDSA key, never the secp256k1 one.
	ks = &KeySign{bridge: &gateBridge{keysign: stypes.TxOut{TxArray: []stypes.TxArrayItem{scheduledItem(tx, "")}}}}
	err = ks.authorizeRemoteSign(t.Context(), []byte("digest"), common.SigningAlgoEd25519, tx.VaultPubKey.String(), NewTxOutSigningIntent(tx, tx.Height))
	assertUnauthorized(t, err, "pool pubkey does not match")
	tx.Chain = common.Chain("ada")
	err = ks.authorizeRemoteSign(t.Context(), []byte("digest"), common.SigningAlgoSecp256k1, tx.VaultPubKey.String(), NewTxOutSigningIntent(tx, tx.Height))
	assertUnauthorized(t, err, "invalid signing chain")
}

func TestAuthorizeLookupFailureIsRetryable(t *testing.T) {
	tx := testOutbound(common.BTCChain)
	ks := &KeySign{bridge: &gateBridge{keysignErr: errors.New("api restart")}}
	err := ks.authorizeRemoteSign(t.Context(), []byte("digest"), common.SigningAlgoSecp256k1, tx.VaultPubKey.String(), NewTxOutSigningIntent(tx, tx.Height))
	var unavailable SigningAuthorizationUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("want retryable error, got %v", err)
	}
	var refused UnauthorizedSignRequestError
	if errors.As(err, &refused) {
		t.Fatal("lookup failure reported as unauthorized")
	}
}

func evmUnstuckFixture() (stypes.TxOutItem, []byte) {
	tx := testOutbound(common.ETHChain)
	return tx, []byte("cancel-tx-hash")
}

func TestAuthorizeEVMUnstuck(t *testing.T) {
	tx, hash := evmUnstuckFixture()
	signed := types.GetRandomTxHash()
	for _, tc := range []struct {
		name    string
		intent  SigningIntent
		msg     []byte
		outHash common.TxID
		reason  string
	}{
		{"scheduled", NewEVMUnstuckSigningIntent(tx, tx.Height).WithMessageHash(hash), hash, "", ""},
		{"rescheduled", NewEVMUnstuckSigningIntent(tx, tx.Height).WithMessageHash(hash), hash, common.BlankTxID, ""},
		{"observed", NewEVMUnstuckSigningIntent(tx, tx.Height).WithMessageHash(hash), hash, signed, "already has an out hash"},
		{"no hash binding", NewEVMUnstuckSigningIntent(tx, tx.Height), hash, "", "missing evm unstuck message hash"},
		{"other message", NewEVMUnstuckSigningIntent(tx, tx.Height).WithMessageHash(hash), []byte("other"), "", "message hash mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ks := &KeySign{bridge: &gateBridge{keysign: stypes.TxOut{TxArray: []stypes.TxArrayItem{scheduledItem(tx, tc.outHash)}}}}
			err := ks.authorizeRemoteSign(t.Context(), tc.msg, common.SigningAlgoSecp256k1, tx.VaultPubKey.String(), tc.intent)
			if tc.reason == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertUnauthorized(t, err, tc.reason)
		})
	}

	btc := testOutbound(common.BTCChain)
	ks := &KeySign{bridge: &gateBridge{keysign: stypes.TxOut{TxArray: []stypes.TxArrayItem{scheduledItem(btc, "")}}}}
	err := ks.authorizeRemoteSign(t.Context(), hash, common.SigningAlgoSecp256k1, btc.VaultPubKey.String(), NewEVMUnstuckSigningIntent(btc, btc.Height).WithMessageHash(hash))
	assertUnauthorized(t, err, "must use an EVM chain")
}

func TestAuthorizeEVMUnstuckKeepsConflictingScheduleRows(t *testing.T) {
	tx, hash := evmUnstuckFixture()
	open := scheduledItem(tx, common.BlankTxID)
	recorded := scheduledItem(tx, types.GetRandomTxHash())
	intent := NewEVMUnstuckSigningIntent(tx, tx.Height).WithMessageHash(hash)
	for _, items := range [][]stypes.TxArrayItem{{open, recorded}, {recorded, open}} {
		ks := &KeySign{bridge: &gateBridge{keysign: stypes.TxOut{TxArray: items}}}
		assertUnauthorized(t, ks.authorizeRemoteSign(t.Context(), hash, common.SigningAlgoSecp256k1, signingKey(tx), intent), "already has an out hash")
	}
}

func consolidationFixture(t *testing.T, chain common.Chain) (stypes.TxOutItem, types.Vault) {
	t.Helper()
	vault := types.GetRandomVault()
	vault.Type = types.VaultType_AsgardVault
	vault.Status = types.VaultStatus_ActiveVault
	vault.Chains = []string{chain.String()}
	signingKey := vault.PubKey
	tx := stypes.TxOutItem{
		Chain:       chain,
		VaultPubKey: vault.PubKey,
		Coins:       common.Coins{common.NewCoin(chain.GetGasAsset(), cosmos.NewUint(100000))},
		Memo:        "consolidate",
		GasRate:     10,
	}
	if chain.GetSigningAlgo() == common.SigningAlgoEd25519 {
		vault.PubKeyEddsa = types.GetRandomEd25519PubKey()
		tx.VaultPubKeyEddsa = vault.PubKeyEddsa
		signingKey = vault.PubKeyEddsa
	}
	addr, err := signingKey.GetAddress(chain)
	if err != nil {
		t.Fatal(err)
	}
	tx.ToAddress = addr
	return tx, vault
}

func TestAuthorizeUTXOConsolidation(t *testing.T) {
	for _, chain := range []common.Chain{common.BTCChain, common.DASHChain, common.ZECChain, common.ADAChain, common.BCHChain} {
		for _, status := range []types.VaultStatus{types.VaultStatus_ActiveVault, types.VaultStatus_RetiringVault} {
			tx, vault := consolidationFixture(t, chain)
			vault.Status = status
			ks := &KeySign{bridge: &gateBridge{vault: vault}}
			intent := NewUTXOSigningIntent(tx, 100)
			if intent.Type != SigningIntentUTXOConsolidation {
				t.Fatalf("%s: consolidation got intent %s", chain, intent.Type)
			}
			if err := ks.authorizeRemoteSign(t.Context(), []byte("digest"), chain.GetSigningAlgo(), signingKey(tx), intent); err != nil {
				t.Fatalf("%s %s: %v", chain, status, err)
			}
		}
	}
}

func TestAuthorizeUTXOConsolidationRefusals(t *testing.T) {
	other := types.GetRandomPubKey()
	otherAddr, err := other.GetAddress(common.BTCChain)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*stypes.TxOutItem, *types.Vault)
		reason string
	}{
		{"not self send", func(tx *stypes.TxOutItem, _ *types.Vault) { tx.ToAddress = otherAddr }, "destination must be the vault address"},
		{"two coins", func(tx *stypes.TxOutItem, _ *types.Vault) {
			tx.Coins = append(tx.Coins, common.NewCoin(common.BTCAsset, cosmos.NewUint(1)))
		}, "exactly one coin"},
		{"not gas asset", func(tx *stypes.TxOutItem, _ *types.Vault) {
			tx.Coins = common.Coins{common.NewCoin(common.ETHAsset, cosmos.NewUint(1))}
		}, "chain gas asset"},
		{"zero amount", func(tx *stypes.TxOutItem, _ *types.Vault) {
			tx.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.ZeroUint())}
		}, "amount must be positive"},
		{"inbound hash", func(tx *stypes.TxOutItem, _ *types.Vault) { tx.InHash = types.GetRandomTxHash() }, "inbound hash"},
		{"inactive vault", func(_ *stypes.TxOutItem, v *types.Vault) { v.Status = types.VaultStatus_InactiveVault }, "not active or retiring"},
		{"yggdrasil vault", func(_ *stypes.TxOutItem, v *types.Vault) { v.Type = types.VaultType_YggdrasilVault }, "not an Asgard vault"},
		{"chain not in vault", func(_ *stypes.TxOutItem, v *types.Vault) { v.Chains = []string{common.ETHChain.String()} }, "does not support chain"},
		{"unknown vault", func(_ *stypes.TxOutItem, v *types.Vault) { *v = types.Vault{} }, "vault was not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, vault := consolidationFixture(t, common.BTCChain)
			tc.mutate(&tx, &vault)
			ks := &KeySign{bridge: &gateBridge{vault: vault}}
			assertUnauthorized(t, ks.authorizeRemoteSign(t.Context(), []byte("digest"), common.SigningAlgoSecp256k1, tx.VaultPubKey.String(), NewUTXOConsolidationSigningIntent(tx, 100)), tc.reason)
		})
	}

	// A consolidate memo is not a consolidation intent on a non-UTXO chain.
	tx, vault := consolidationFixture(t, common.BTCChain)
	tx.Chain = common.ETHChain
	ks := &KeySign{bridge: &gateBridge{vault: vault}}
	if intent := NewUTXOSigningIntent(tx, 100); intent.Type != SigningIntentTxOut {
		t.Fatalf("non-UTXO consolidate memo got intent %s", intent.Type)
	}
	err = ks.authorizeRemoteSign(t.Context(), []byte("digest"), common.SigningAlgoSecp256k1, tx.VaultPubKey.String(), NewUTXOConsolidationSigningIntent(tx, 100))
	assertUnauthorized(t, err, "must use a UTXO chain")

	// ADA consolidation must name the vault's own EdDSA key.
	tx, vault = consolidationFixture(t, common.ADAChain)
	vault.PubKeyEddsa = types.GetRandomEd25519PubKey()
	ks = &KeySign{bridge: &gateBridge{vault: vault}}
	err = ks.authorizeRemoteSign(t.Context(), []byte("digest"), common.SigningAlgoEd25519, tx.VaultPubKeyEddsa.String(), NewUTXOConsolidationSigningIntent(tx, 100))
	assertUnauthorized(t, err, "eddsa pubkey mismatch")

	// A failed vault lookup is retryable, not a security event.
	tx, _ = consolidationFixture(t, common.BTCChain)
	ks = &KeySign{bridge: &gateBridge{vaultErr: errors.New("api restart")}}
	err = ks.authorizeRemoteSign(t.Context(), []byte("digest"), common.SigningAlgoSecp256k1, tx.VaultPubKey.String(), NewUTXOConsolidationSigningIntent(tx, 100))
	var unavailable SigningAuthorizationUnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("want retryable error, got %v", err)
	}
}
