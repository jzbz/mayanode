package zcash

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/blang/semver"
	"github.com/rs/zerolog"
	"github.com/syndtr/goleveldb/leveldb"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	sharedtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/common"
)

type lifecycleHeightBridge struct {
	mayaclient.MayachainBridge
	version                                    semver.Version
	versionAtHeight                            *semver.Version
	versionAtHeightErr                         error
	requestedVersionHeight                     int64
	versionErr, historicalErr, latestErr       error
	reference, latest                          int64
	requestedChain                             common.Chain
	requestedHeight                            int64
	historicalCalls, versionCalls, latestCalls int
}

func (b *lifecycleHeightBridge) GetMayachainVersion() (semver.Version, error) {
	return b.version, b.versionErr
}

func (b *lifecycleHeightBridge) GetMayachainVersionAtHeight(height int64) (semver.Version, error) {
	b.versionCalls++
	b.requestedVersionHeight = height
	if b.versionAtHeight != nil {
		return *b.versionAtHeight, b.versionAtHeightErr
	}
	return b.version, b.versionAtHeightErr
}

func (b *lifecycleHeightBridge) GetLastObservedInHeightAtHeight(chain common.Chain, height int64) (int64, error) {
	b.historicalCalls++
	b.requestedChain, b.requestedHeight = chain, height
	return b.reference, b.historicalErr
}

func (b *lifecycleHeightBridge) GetBlockHeight() (int64, error) {
	b.latestCalls++
	return b.latest, b.latestErr
}

func TestSigningHeightsUseHistoricalReference(t *testing.T) {
	bridge := &lifecycleHeightBridge{reference: 3500000}
	// No ZEC RPC client is installed: new signing references must come from
	// the exact MAYA historical state, independently of the current local tip.
	client := &Client{bridge: bridge}
	reference, expiry, err := client.signingHeights(1237, semver.MustParse("1.135.0"))
	if err != nil || reference != 3500000 || expiry != 3500035 {
		t.Fatalf("reference=%d expiry=%d err=%v", reference, expiry, err)
	}
	if bridge.requestedChain != common.ZECChain || bridge.requestedHeight != 1237 || bridge.historicalCalls != 1 {
		t.Fatalf("historical reference not pinned: %#v", bridge)
	}
	for _, tc := range []struct {
		height, reference int64
		err               error
	}{
		{0, 3500000, nil},
		{-1, 3500000, nil},
		{1237, 0, nil},
		{1237, -1, nil},
		{1237, 500000000 - 35, nil},
		{1237, math.MaxInt64, nil},
		{1237, 3500000, errors.New("historical state pruned")},
	} {
		bridge.reference, bridge.historicalErr = tc.reference, tc.err
		if _, _, invalidErr := client.signingHeights(tc.height, semver.MustParse("1.135.0")); invalidErr == nil {
			t.Fatalf("accepted invalid historical reference: %+v", tc)
		}
	}
	bridge.reference, bridge.historicalErr = 500000000-36, nil
	_, expiry, err = client.signingHeights(1237, semver.MustParse("1.135.0"))
	if err != nil || expiry != 499999999 {
		t.Fatalf("last valid expiry rejected: %d %v", expiry, err)
	}
}

func TestSigningHeightsPreserveLegacyPolicyAndRPCErrors(t *testing.T) {
	for _, fail := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var request struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				return
			}
			if request.Method != "getblockcount" {
				t.Errorf("unexpected RPC method %s", request.Method)
			}
			response := map[string]interface{}{"id": request.ID, "result": 3500017, "error": nil}
			if fail {
				response["result"] = nil
				response["error"] = map[string]interface{}{"code": -32603, "message": "tip unavailable"}
			}
			_ = json.NewEncoder(w).Encode(response)
		}))
		bridge := &lifecycleHeightBridge{reference: 3500000}
		rpcClient, err := rpc.NewZcashClient(server.Listener.Addr().String(), "", "", 0, zerolog.Nop())
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		client := &Client{bridge: bridge, client: rpcClient}
		reference, expiry, err := client.signingHeights(1237, semver.MustParse("1.132.4"))
		rpcClient.Shutdown()
		server.Close()
		if (err != nil) != fail || (!fail && (reference != 3500017 || expiry != 0)) {
			t.Fatalf("legacy reference=%d expiry=%d err=%v fail=%v", reference, expiry, err, fail)
		}
		if bridge.historicalCalls != 0 {
			t.Fatal("legacy policy queried new historical reference")
		}
	}
}

func TestZecExpiryBoundaries(t *testing.T) {
	for _, tc := range []struct {
		expiry           uint32
		tip              int64
		expired, invalid bool
	}{
		{100, 99, false, false},
		{100, 100, true, false},
		{100, 101, true, false},
		{0, 100, false, false},
		{0, 499999999, false, false},
		{100, 0, false, true},
		{100, -1, false, true},
		{100, 500000000, false, true},
		{500000000, 99, false, true},
		{math.MaxUint32, 99, false, true},
	} {
		err := checkZecExpiry(tc.expiry, tc.tip)
		if errors.Is(err, sharedtypes.ErrTxExpired) != tc.expired || (err != nil) != (tc.expired || tc.invalid) {
			t.Errorf("expiry=%d tip=%d: %v", tc.expiry, tc.tip, err)
		}
	}
}

type lifecycleHaltBridge struct {
	values  map[string]int64
	failKey string
	called  []string
}

func (b *lifecycleHaltBridge) GetMimir(key string) (int64, error) {
	b.called = append(b.called, key)
	if key == b.failKey {
		return 0, errors.New("mimir unavailable")
	}
	return b.values[key], nil
}

func TestConsolidationHaltMatchesSigningPolicy(t *testing.T) {
	for _, tc := range []struct {
		name              string
		values            map[string]int64
		failKey           string
		halted, wantError bool
		calls             []string
	}{
		{"unset", nil, "", false, false, []string{"HALTSIGNING", "HALTSIGNINGZEC"}},
		{"disabled", map[string]int64{"HALTSIGNING": -1, "HALTSIGNINGZEC": 0}, "", false, false, []string{"HALTSIGNING", "HALTSIGNINGZEC"}},
		{"global", map[string]int64{"HALTSIGNING": 1}, "", true, false, []string{"HALTSIGNING"}},
		{"zec future value", map[string]int64{"HALTSIGNINGZEC": 999999999}, "", true, false, []string{"HALTSIGNING", "HALTSIGNINGZEC"}},
		{"global failure", nil, "HALTSIGNING", false, true, []string{"HALTSIGNING"}},
		{"zec failure", nil, "HALTSIGNINGZEC", false, true, []string{"HALTSIGNING", "HALTSIGNINGZEC"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bridge := &lifecycleHaltBridge{values: tc.values, failKey: tc.failKey}
			halted, err := utxo.IsSigningHalted(bridge, common.ZECChain)
			if halted != tc.halted || (err != nil) != tc.wantError || !reflect.DeepEqual(bridge.called, tc.calls) {
				t.Fatalf("halted=%v err=%v calls=%v", halted, err, bridge.called)
			}
		})
	}
}

func TestConsolidationSigningHeightUsesCommittedMayaRound(t *testing.T) {
	bridge := &lifecycleHeightBridge{version: semver.MustParse("1.135.0"), latest: 1259, reference: 1250}
	client := &Client{bridge: bridge}
	// Scanned ZEC heights are not signing inputs. Resolve the committed MAYA
	// round's version and ZEC reference once and carry them into construction.
	state, err := client.consolidationSigningState(1100)
	if err != nil || state.mayaHeight != 1240 || bridge.requestedHeight != 1240 || bridge.requestedVersionHeight != 1240 {
		t.Fatalf("state=%+v err=%v bridge=%#v", state, err, bridge)
	}
	if state.reference != 1250 || state.expiry != 1285 || !state.version.Equals(bridge.version) || bridge.historicalCalls != 1 || bridge.versionCalls != 1 {
		t.Fatalf("signing state not resolved once: %+v bridge=%#v", state, bridge)
	}
	// A quorum update in the live state cannot move a reference within the
	// already selected MAYA interval. The historical query remains at 1240.
	bridge.latest = 1251
	first, err := client.consolidationSigningState(1100)
	if err != nil {
		t.Fatal(err)
	}
	bridge.latest = 1258
	second, err := client.consolidationSigningState(1100)
	if err != nil || first.mayaHeight != second.mayaHeight || bridge.requestedHeight != 1240 {
		t.Fatalf("quorum update moved pinned reference: %+v %+v %v", first, second, err)
	}
	bridge.latest = 1260
	next, err := client.consolidationSigningState(1100)
	if err != nil || next.mayaHeight != 1260 || bridge.requestedHeight != 1260 {
		t.Fatalf("new MAYA round not selected: %+v %v", next, err)
	}
}

func TestConsolidationSigningHeightFailsClosed(t *testing.T) {
	bridge := &lifecycleHeightBridge{version: semver.MustParse("1.135.0"), latest: 1259, reference: 1250}
	client := &Client{bridge: bridge}
	for _, vaultHeight := range []int64{0, -1, 1241, 1260} {
		before := bridge.historicalCalls
		if _, err := client.consolidationSigningState(vaultHeight); err == nil || bridge.historicalCalls != before {
			t.Fatalf("invalid vault round queried history: %d", vaultHeight)
		}
	}
	bridge.historicalErr = errors.New("history unavailable")
	if _, err := client.consolidationSigningState(1100); err == nil {
		t.Fatal("missing history fell back to live state")
	}
	bridge.historicalErr = nil
	bridge.reference = 0
	if _, err := client.consolidationSigningState(1100); err == nil {
		t.Fatal("zero agreed reference accepted")
	}
	bridge.reference = 1250
	oldVersion := semver.MustParse("1.132.4")
	bridge.versionAtHeight = &oldVersion
	if _, err := client.consolidationSigningState(1100); err == nil {
		t.Fatal("pre-activation round signed with new policy")
	}
	bridge.versionAtHeight = nil
	bridge.versionAtHeightErr = errors.New("historical version unavailable")
	if _, err := client.consolidationSigningState(1100); err == nil {
		t.Fatal("missing historical version signed")
	}
	bridge.versionAtHeightErr = nil
	bridge.latestErr = errors.New("committed MAYA height unavailable")
	if _, err := client.consolidationSigningState(1100); err == nil {
		t.Fatal("missing committed height signed")
	}
	bridge.latestErr = nil
	bridge.version = oldVersion
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": request.ID, "result": 1267, "error": nil})
	}))
	defer server.Close()
	rpcClient, err := rpc.NewZcashClient(server.Listener.Addr().String(), "", "", 0, zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	defer rpcClient.Shutdown()
	client.client = rpcClient
	before := bridge.historicalCalls
	got, err := client.consolidationSigningState(0)
	if !errors.Is(err, errConsolidationBeforeActivation) || bridge.historicalCalls != before {
		t.Fatalf("pre-activation consolidation was allowed: %+v %v", got, err)
	}
	bridge.versionErr = errors.New("network version unavailable")
	if _, err := client.consolidationSigningState(1100); err == nil {
		t.Fatal("unknown network version signed")
	}
}

// Legacy pruning must preserve the configured age, independently of the finite
// expiry margin. Old MR records without a canonical ID remain unresolved.
func TestLegacyReconciliationUsesConfiguredAge(t *testing.T) {
	for _, age := range []int64{24, 72, 100} {
		for _, spent := range []bool{false, true} {
			db, err := leveldb.OpenFile(t.TempDir(), nil)
			if err != nil {
				t.Fatal(err)
			}
			store, err := utxo.NewTemporalStorage(db, 0)
			if err != nil {
				t.Fatal(err)
			}
			client := &Client{temporalStorage: store}
			client.cfg.BlockScanner.MaxReorgRescanBlocks = age
			for _, record := range []struct {
				id     string
				expiry uint32
			}{{"legacy", 0}, {"old-mr", 105}} {
				if err = store.SavePendingTxUtxos(record.id, []string{record.id + ":0"}, 100, record.expiry); err != nil {
					t.Fatal(err)
				}
				if spent {
					if _, _, err = store.CommitPendingTxSpends(record.id); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, offset := range []int64{0, 1} {
				if err = client.reconcileExpiredReservations(100 + age + offset); err != nil {
					t.Fatal(err)
				}
				for _, id := range []string{"legacy", "old-mr"} {
					check := store.IsUtxoPending
					if spent {
						check = store.IsUtxoSpent
					}
					retained, checkErr := check(id + ":0")
					want := id == "old-mr" || offset == 0
					if checkErr != nil || retained != want {
						t.Fatalf("age=%d spent=%v offset=%d id=%s retained=%v err=%v", age, spent, offset, id, retained, checkErr)
					}
				}
			}
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}
