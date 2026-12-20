package solana

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/mr-tron/base58"
	"github.com/stretchr/testify/require"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	sharedtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/types"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	mtypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

const keysignH = int64(1234)

type signFixture struct {
	m      *mockSOLRPC
	bridge *mockBridge
	client *SOLClient
	km     *mockKeyManager
	vault  testVault
	user   string
}

func newSignFixture(t *testing.T) *signFixture {
	f := &signFixture{bridge: newMockBridge(), user: testUser(3)}
	f.m = newMockSOLRPC(t, happyConsensusScenario())
	f.vault = newTestVault(t, "sign-vault")
	f.client, f.km = newTestClient(t, f.m, f.bridge, f.vault)
	broadcastLookupDelay = 0
	return f
}

func (f *signFixture) txOut(amount uint64) stypes.TxOutItem {
	return testTxOut(f.vault, f.user, amount, keysignH)
}

// signedMessage returns the message part of a signed single-signature tx.
func signedMessage(raw []byte) []byte { return raw[1+64:] }

// G3/S14: the keysign is pinned to the outbound's MAYAChain height, the
// blockhash is derived from that height, the signature verifies and there is
// no instant observation.
func TestSignTxPinnedKeysign(t *testing.T) {
	f := newSignFixture(t)
	signed, checkpoint, obs, err := f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.NoError(t, err)
	require.NotEmpty(t, signed)
	require.Nil(t, checkpoint)
	require.Nil(t, obs, "no instant observation")
	require.Equal(t, []int64{keysignH}, f.km.heights)
	require.Zero(t, f.km.unpinned)
	require.Contains(t, f.bridge.timestampHeights, keysignH)

	vaultKey, err := base58.Decode(f.vault.addr)
	require.NoError(t, err)
	require.True(t, ed25519.Verify(vaultKey, signedMessage(signed), signed[1:65]))
	hash, ok := txBlockhashFromRawTx(signed)
	require.True(t, ok)
	require.Equal(t, mockBlockhashForSlot(950), hash)
	// a legacy message starts with its non-zero signature count
	require.Equal(t, byte(1), signedMessage(signed)[0])
}

type unpinnedKeyManager struct {
	tss.ThorchainKeyManager
	calls int
}

func (k *unpinnedKeyManager) RemoteSign([]byte, common.SigningAlgo, string, tss.SigningIntent) ([]byte, []byte, error) {
	k.calls++
	return nil, nil, nil
}

// G3: no unpinned fallback.
func TestSignTxNoUnpinnedFallback(t *testing.T) {
	f := newSignFixture(t)
	km := &unpinnedKeyManager{}
	f.client.tssKeyManager = km
	signed, _, _, err := f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.Error(t, err)
	require.Nil(t, signed)
	require.Zero(t, km.calls)
}

// G4: an empty signature means not selected: nothing to broadcast, no error.
func TestSignTxNotSelected(t *testing.T) {
	f := newSignFixture(t)
	f.km.empty = true
	signed, _, obs, err := f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.NoError(t, err)
	require.Nil(t, signed)
	require.Nil(t, obs)
}

// S26: a signature that does not verify is never attached.
func TestSignTxWrongSignature(t *testing.T) {
	f := newSignFixture(t)
	f.km.wrongKey = true
	signed, _, _, err := f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.ErrorContains(t, err, "signature verification failed")
	require.Nil(t, signed)
}

// G7: a keysign failure with blame is posted with the vault's secp key, which
// handler_tss_keysign resolves to the vault.
func TestSignTxKeysignFailurePostedWithSecpKey(t *testing.T) {
	f := newSignFixture(t)
	blame := mtypes.Blame{FailReason: "timeout", BlameNodes: []mtypes.Node{{Pubkey: mtypes.GetRandomPubKey().String()}}}
	f.km.signErr = tss.NewKeysignError(blame)
	_, _, _, err := f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.Error(t, err)
	require.Len(t, f.bridge.keysignFailures, 1)
	require.True(t, f.bridge.keysignFailures[0].pubKey.Equals(f.vault.secp))
	require.False(t, f.bridge.keysignFailures[0].pubKey.Equals(f.vault.eddsa))
	require.Equal(t, keysignH, f.bridge.keysignFailures[0].height)
}

// Rent-exempt reserve on every outbound: never leave the vault between 0 and
// the rent-exempt minimum.
func TestSignTxRentReserve(t *testing.T) {
	const fee = uint64(baseFeePerSigLamports)
	amount := uint64(10_000_000) // 1e8 units -> 100,000,000 lamports
	lamports := amount * 10
	cases := []struct {
		name    string
		balance uint64
		signs   bool
	}{
		{"leaves a rent-exempt balance", lamports + fee + rentExemptMinimumLamports, true},
		{"drains the vault to zero", lamports + fee, true},
		{"leaves less than rent", lamports + fee + rentExemptMinimumLamports - 1, false},
		{"leaves one lamport", lamports + fee + 1, false},
		{"insufficient balance", lamports + fee - 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newSignFixture(t)
			f.m.mu.Lock()
			f.m.balance = tc.balance
			f.m.mu.Unlock()
			signed, _, _, err := f.client.SignTx(f.txOut(amount), keysignH)
			require.NoError(t, err)
			if tc.signs {
				require.NotNil(t, signed)
				require.Len(t, f.km.heights, 1)
				return
			}
			require.Nil(t, signed)
			require.Empty(t, f.km.heights, "no keysign when the reserve would break")
		})
	}
}

// S20: a vault whose scan is unhealthy does not sign (retained, error).
func TestSignTxUnhealthyVault(t *testing.T) {
	f := newSignFixture(t)
	f.client.scanner.vaultHealthy[f.vault.addr] = false
	_, _, _, err := f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.Error(t, err)
	require.Empty(t, f.km.heights)
}

// An outbound rescheduled to this vault may already have been paid by another
// vault whose scan is stuck (the payment is not observed, so the network
// reschedules it): no SOL vault signs while any scanned vault is unhealthy.
func TestSignTxOtherVaultUnhealthy(t *testing.T) {
	f := newSignFixture(t)
	paid := newTestVault(t, "paid-vault")
	pkm, ok := f.client.scanner.pubKeyMgr.(*pubkeymanager.PubKeyManager)
	require.True(t, ok)
	pkm.AddPubKey(paid.secp, paid.eddsa, false)
	f.client.scanner.vaultHealthy[paid.addr] = false

	signed, _, _, err := f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.ErrorContains(t, err, paid.addr)
	require.Nil(t, signed)
	require.Empty(t, f.km.heights)

	// A vault not scanned yet is not healthy either.
	f.client.scanner.vaultHealthy[paid.addr] = true
	fresh := newTestVault(t, "fresh-vault")
	pkm.AddPubKey(fresh.secp, fresh.eddsa, false)
	_, _, _, err = f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.ErrorContains(t, err, fresh.addr)
	require.Empty(t, f.km.heights)

	f.client.scanner.vaultHealthy[fresh.addr] = true
	signed, _, _, err = f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.NoError(t, err)
	require.NotNil(t, signed)
	require.Len(t, f.km.heights, 1)
}

// D14: nothing is signed before activation.
func TestSignTxNotActivated(t *testing.T) {
	f := newSignFixture(t)
	f.bridge.setVersion("1.135.0")
	_, _, _, err := f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.Error(t, err)
	require.Empty(t, f.km.heights)
}

// Permanent item problems drop the item without a keysign.
func TestSignTxInvalidItems(t *testing.T) {
	f := newSignFixture(t)
	for name, mutate := range map[string]func(*stypes.TxOutItem){
		"system program destination": func(tx *stypes.TxOutItem) { tx.ToAddress = "11111111111111111111111111111111" },
		"not a SOL address":          func(tx *stypes.TxOutItem) { tx.ToAddress = common.Address(mtypes.GetRandomBTCAddress().String()) },
		"self send":                  func(tx *stypes.TxOutItem) { tx.ToAddress = common.Address(f.vault.addr) },
		"two coins": func(tx *stypes.TxOutItem) {
			tx.Coins = append(tx.Coins, common.NewCoin(common.SOLAsset, cosmos.NewUint(1)))
		},
		"other asset": func(tx *stypes.TxOutItem) {
			tx.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(1))}
		},
		"zero": func(tx *stypes.TxOutItem) {
			tx.Coins = common.Coins{common.NewCoin(common.SOLAsset, cosmos.ZeroUint())}
		},
		"inbound memo": func(tx *stypes.TxOutItem) {
			tx.Memo = "=:BTC.BTC:" + mtypes.GetRandomBTCAddress().String()
		},
	} {
		tx := f.txOut(1_000_000)
		mutate(&tx)
		signed, _, _, err := f.client.SignTx(tx, keysignH)
		require.NoError(t, err, name)
		require.Nil(t, signed, name)
	}
	require.Empty(t, f.km.heights)
}

// The per-node blockhash gate: expired -> drop, RPC error / lagging -> retain.
func TestSignTxBlockhashGate(t *testing.T) {
	for _, tc := range []struct {
		v       blockhashValidity
		wantErr bool
	}{{blockhashInvalid, false}, {blockhashRPCError, true}, {blockhashLagging, true}} {
		f := newSignFixture(t)
		sc := happyConsensusScenario()
		sc.isBlockhashValidResp = tc.v
		f.m.setScenario(sc)
		signed, _, _, err := f.client.SignTx(f.txOut(1_000_000), keysignH)
		require.Nil(t, signed)
		require.Equal(t, tc.wantErr, err != nil, fmt.Sprintf("%v", tc.v))
		require.Empty(t, f.km.heights)
	}
}

// Single-node mocknet: the vault is the node's own key and signs locally.
func TestSignTxLocalKey(t *testing.T) {
	f := newSignFixture(t)
	f.client.setLocalKey(localKeyFor(f.vault.priv))
	require.Equal(t, f.vault.addr, f.client.localAddress)
	signed, _, _, err := f.client.SignTx(f.txOut(1_000_000), keysignH)
	require.NoError(t, err)
	require.NotNil(t, signed)
	require.Empty(t, f.km.heights)
}

////////////////////////////////////////////////////////////////////////////////////////
// signer cache (D3) and broadcast
////////////////////////////////////////////////////////////////////////////////////////

// signAndBroadcast signs and broadcasts tx, returning the signature.
func (f *signFixture) signAndBroadcast(t *testing.T, tx stypes.TxOutItem) string {
	signed, _, _, err := f.client.SignTx(tx, keysignH)
	require.NoError(t, err)
	require.NotNil(t, signed)
	sig, err := f.client.BroadcastTx(tx, signed)
	require.NoError(t, err)
	want, _ := txSigFromRawTx(signed)
	require.Equal(t, want, sig)
	return sig
}

func TestBroadcastRecordsLastValidBlockHeight(t *testing.T) {
	f := newSignFixture(t)
	tx := f.txOut(1_000_000)
	sig := f.signAndBroadcast(t, tx)
	expiry, err := f.client.signerCacheManager.GetSignedExpiry(tx.CacheHash())
	require.NoError(t, err)
	require.NotNil(t, expiry)
	// anchor slot 950 has block height 950 in the mock
	require.Equal(t, uint32(950+solMaxProcessingAgeBlocks+signerCacheExpiryMarginBlocks), *expiry)
	stored, err := f.client.signerCacheManager.GetTransactionHash(tx.CacheHash())
	require.NoError(t, err)
	require.Equal(t, sig, stored) // exact base58, case preserved
}

func (f *signFixture) setFinalizedBlockHeight(h uint64) {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	f.m.blockHeight = h
}

func TestSignerCacheExpiry(t *testing.T) {
	expired := 950 + solMaxProcessingAgeBlocks + signerCacheExpiryMarginBlocks + 1
	notFound := func(f *signFixture) {}
	cases := []struct {
		name     string
		height   uint64
		setup    func(f *signFixture)
		wantSign bool
	}{
		{"fresh entry is respected without any lookup", 1000, notFound, false},
		{"expired and landed is never re-signed", expired, func(f *signFixture) {
			f.m.on("getSignatureStatuses", func([]json.RawMessage) string {
				return result(`{"context":{"slot":1},"value":[{"slot":951,"confirmations":null,"err":null,"confirmationStatus":"finalized"}]}`)
			})
		}, false},
		{"expired and ambiguous (rpc error) keeps the entry", expired, func(f *signFixture) {
			f.m.on("getSignatureStatuses", func([]json.RawMessage) string { return rpcError(-32000, "down") })
		}, false},
		{"expired, both null, history pruned past the anchor is ambiguous", expired, func(f *signFixture) {
			sc := happyConsensusScenario()
			sc.floorSlot = 960
			f.m.setScenario(sc)
		}, false},
		{"expired, transaction lookup error is ambiguous", expired, func(f *signFixture) {
			f.m.on("getTransaction", func([]json.RawMessage) string { return rpcError(-32000, "down") })
		}, false},
		{"expired and definitively absent is signed again", expired, notFound, true},
		{"expired and landed-but-failed (finalized) is signed again", expired, func(f *signFixture) {
			f.m.on("getSignatureStatuses", func([]json.RawMessage) string {
				return result(`{"context":{"slot":1},"value":[{"slot":951,"confirmations":null,"err":{"InstructionError":[0,"Custom"]},"confirmationStatus":"finalized"}]}`)
			})
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newSignFixture(t)
			tx := f.txOut(1_000_000)
			f.signAndBroadcast(t, tx)
			f.setFinalizedBlockHeight(tc.height)
			tc.setup(f)
			before := len(f.km.heights)
			signed, _, _, err := f.client.SignTx(tx, keysignH)
			require.NoError(t, err)
			if tc.wantSign {
				require.NotNil(t, signed)
				require.Len(t, f.km.heights, before+1)
				return
			}
			require.Nil(t, signed)
			require.Len(t, f.km.heights, before)
			require.True(t, f.client.signerCacheManager.HasSigned(tx.CacheHash()))
		})
	}
}

// The cache is vault agnostic: a reschedule of the same outbound to another
// vault is not signed while the first signature may still land.
func TestSignerCacheAcrossVaults(t *testing.T) {
	f := newSignFixture(t)
	tx := f.txOut(1_000_000)
	f.signAndBroadcast(t, tx)
	other := newTestVault(t, "other-vault")
	f.client.scanner.vaultHealthy[other.addr] = true
	tx2 := testTxOut(other, f.user, 1_000_000, keysignH+300)
	signed, _, _, err := f.client.SignTx(tx2, keysignH+300)
	require.NoError(t, err)
	require.Nil(t, signed)
}

// An observed outbound is final: never reconciled.
func TestOnObservedTxInIsPermanent(t *testing.T) {
	f := newSignFixture(t)
	tx := f.txOut(1_000_000)
	item := stypes.TxInItem{
		Tx:                  sigN(9),
		Memo:                tx.Memo,
		To:                  tx.ToAddress.String(),
		Coins:               tx.Coins,
		ObservedVaultPubKey: f.vault.secp,
	}
	f.client.OnObservedTxIn(item, 100)
	require.True(t, f.client.signerCacheManager.HasSigned(tx.CacheHash()))
	expiry, err := f.client.signerCacheManager.GetSignedExpiry(tx.CacheHash())
	require.NoError(t, err)
	require.NotNil(t, expiry)
	require.Zero(t, *expiry)
	f.setFinalizedBlockHeight(1 << 30)
	signed, _, _, err := f.client.SignTx(tx, keysignH)
	require.NoError(t, err)
	require.Nil(t, signed)
}

// 2e04b871d: a "Blockhash not found" rejection retires the signed bytes only
// once a caught-up bank confirms the expiry.
func TestBroadcastBlockhashNotFound(t *testing.T) {
	for _, tc := range []struct {
		validity    blockhashValidity
		wantExpired bool
	}{{blockhashInvalid, true}, {blockhashValid, false}, {blockhashRPCError, false}} {
		f := newSignFixture(t)
		tx := f.txOut(1_000_000)
		signed, _, _, err := f.client.SignTx(tx, keysignH)
		require.NoError(t, err)
		f.m.on("sendTransaction", func([]json.RawMessage) string {
			return rpcError(-32002, "Transaction simulation failed: Blockhash not found")
		})
		sc := happyConsensusScenario()
		sc.isBlockhashValidResp = tc.validity
		f.m.setScenario(sc)
		_, err = f.client.BroadcastTx(tx, signed)
		require.Error(t, err)
		require.Equal(t, tc.wantExpired, errors.Is(err, sharedtypes.ErrTxExpired))
		hash, _ := txBlockhashFromRawTx(signed)
		require.Equal(t, tc.wantExpired, f.client.isResignDeadHash(hash))
		require.False(t, f.client.signerCacheManager.HasSigned(tx.CacheHash()))
	}
}

// A broadcast error after the transaction landed is a success.
func TestBroadcastErrorButLanded(t *testing.T) {
	f := newSignFixture(t)
	tx := f.txOut(1_000_000)
	signed, _, _, err := f.client.SignTx(tx, keysignH)
	require.NoError(t, err)
	sig, _ := txSigFromRawTx(signed)
	f.m.on("sendTransaction", func([]json.RawMessage) string { return rpcError(-32000, "timeout") })
	f.m.on("getTransaction", func([]json.RawMessage) string {
		return result(fmt.Sprintf(`{"slot":951,"meta":{"err":null,"fee":5000},"transaction":{"signatures":[%q],"message":{"accountKeys":[],"instructions":[]}}}`, sig))
	})
	got, err := f.client.BroadcastTx(tx, signed)
	require.NoError(t, err)
	require.Equal(t, sig, got)
	require.True(t, f.client.signerCacheManager.HasSigned(tx.CacheHash()))
}

func TestRawTxParsers(t *testing.T) {
	_, ok := txSigFromRawTx([]byte{1, 2, 3})
	require.False(t, ok)
	_, ok = txBlockhashFromRawTx([]byte{1, 2, 3})
	require.False(t, ok)
	_, ok = txBlockhashFromRawTx(append([]byte{2}, make([]byte, 200)...))
	require.False(t, ok)
	require.NotPanics(t, func() {
		for n := 0; n < 300; n++ {
			b := make([]byte, n)
			if n > 0 {
				b[0] = 1
			}
			if n > 65 {
				b[65] = 1
			}
			if n > 68 {
				b[68] = 0xff
			}
			txBlockhashFromRawTx(b)
			txSigFromRawTx(b)
		}
	})
}

func TestGetAccountByAddressConvertsLamports(t *testing.T) {
	f := newSignFixture(t)
	f.m.mu.Lock()
	f.m.balance = 1_234_567_891
	f.m.mu.Unlock()
	acct, err := f.client.GetAccountByAddress(f.vault.addr, nil)
	require.NoError(t, err)
	require.Equal(t, uint64(123_456_789), acct.Coins.GetCoin(common.SOLAsset).Amount.Uint64())

	f.m.mu.Lock()
	f.m.failAll = true
	f.m.mu.Unlock()
	_, err = f.client.GetAccountByAddress(f.vault.addr, nil)
	require.Error(t, err, "an RPC failure is never a zero balance")
}

func TestGetAddressRequiresEd25519(t *testing.T) {
	f := newSignFixture(t)
	require.Equal(t, f.vault.addr, f.client.GetAddress(f.vault.eddsa))
	require.Equal(t, "", f.client.GetAddress(f.vault.secp))
	_, err := f.client.GetAccount(f.vault.secp, nil)
	require.Error(t, err)
}

// A SOL to SOL refund carries the base58 inbound signature in its memo; the
// memo parses (NewTxIDV136 at LatestVersion) and the observation of that
// outbound marks the same cache entry the outbound used.
func TestSignTxSOLInHashMemo(t *testing.T) {
	f := newSignFixture(t)
	inHash := sigN(42)
	tx := f.txOut(1_000_000)
	tx.InHash = common.TxID(inHash)
	tx.Memo = "REFUND:" + inHash
	signed, _, _, err := f.client.SignTx(tx, keysignH)
	require.NoError(t, err)
	require.NotNil(t, signed)

	f2 := newSignFixture(t)
	f2.client.OnObservedTxIn(stypes.TxInItem{
		Tx: sigN(43), Memo: tx.Memo, To: tx.ToAddress.String(), Coins: tx.Coins, ObservedVaultPubKey: f2.vault.secp,
	}, 1)
	require.True(t, f2.client.signerCacheManager.HasSigned(tx.CacheHash()))
}

// D3: while the scanner runs, a vault whose scan is unhealthy reports no
// balance (the solvency reporter skips it as a partial check); a healthy vault
// does. When the scanner itself is unhealthy (halted chain), only the solvency
// runner reports and every balance is returned.
func TestGetVaultAccountRequiresHealthyVaultScan(t *testing.T) {
	f := newSignFixture(t)
	vault := mtypes.Vault{PubKey: f.vault.secp, PubKeyEddsa: f.vault.eddsa}

	acct, err := f.client.GetVaultAccount(vault, nil)
	require.NoError(t, err)
	require.False(t, acct.Coins.GetCoin(common.SOLAsset).Amount.IsZero())

	f.client.scanner.statusMu.Lock()
	f.client.scanner.vaultHealthy[f.vault.addr] = false
	f.client.scanner.statusMu.Unlock()
	_, err = f.client.GetVaultAccount(vault, nil)
	require.Error(t, err)

	// a vault never scanned is not reported either
	other := newTestVault(t, "never-scanned")
	_, err = f.client.GetVaultAccount(mtypes.Vault{PubKey: other.secp, PubKeyEddsa: other.eddsa}, nil)
	require.Error(t, err)

	f.client.scanner.healthy.Store(false)
	acct, err = f.client.GetVaultAccount(vault, nil)
	require.NoError(t, err, "runner path while the scanner is paused")
	require.False(t, acct.Coins.GetCoin(common.SOLAsset).Amount.IsZero())
}

// E3: an outbound to an executable or sysvar-owned account is dropped without
// a keysign; a plain or new account signs; an RPC failure fails open.
func TestSignTxRecipientNotCreditable(t *testing.T) {
	account := func(owner string, executable bool) string {
		return result(fmt.Sprintf(`{"context":{"slot":1},"value":{"data":["","base64"],"executable":%t,"lamports":1000000,"owner":%q,"rentEpoch":0,"space":0}}`, executable, owner))
	}
	cases := []struct {
		name  string
		resp  string
		signs bool
	}{
		{"new account", result(`{"context":{"slot":1},"value":null}`), true},
		{"system-owned wallet", account("11111111111111111111111111111111", false), true},
		{"program account", account("BPFLoaderUpgradeab1e11111111111111111111111", true), false},
		{"sysvar account", account("Sysvar1111111111111111111111111111111111111", false), false},
		{"rpc error fails open", rpcError(-32000, "boom"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newSignFixture(t)
			f.m.on("getAccountInfo", func(p []json.RawMessage) string {
				var addr string
				_ = json.Unmarshal(p[0], &addr)
				require.Equal(t, f.user, addr)
				return tc.resp
			})
			signed, _, _, err := f.client.SignTx(f.txOut(1_000_000), keysignH)
			require.NoError(t, err)
			require.Equal(t, 1, f.m.count("getAccountInfo"))
			if tc.signs {
				require.NotNil(t, signed)
				require.Len(t, f.km.heights, 1)
				return
			}
			require.Nil(t, signed)
			require.Empty(t, f.km.heights, "no keysign for a recipient that cannot be credited")
		})
	}
}
