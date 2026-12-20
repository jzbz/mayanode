package app

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/gogo/protobuf/proto"
	abci "github.com/tendermint/tendermint/abci/types"
	"github.com/tendermint/tendermint/libs/log"
	tmproto "github.com/tendermint/tendermint/proto/tendermint/types"
	dbm "github.com/tendermint/tm-db"
	"google.golang.org/grpc"
	"google.golang.org/grpc/encoding"
	"google.golang.org/protobuf/encoding/protowire"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	thorchainkeeper "gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	mayatypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func bytesField(num protowire.Number, value []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, num, protowire.BytesType), value)
}

func messageTx(typeURL string, msg []byte) []byte {
	any := append(bytesField(1, []byte(typeURL)), bytesField(2, msg)...)
	return bytesField(1, bytesField(1, any))
}

func TestTxDecodeBoundsCustomIntegers(t *testing.T) {
	registry := MakeEncodingConfig().InterfaceRegistry
	for _, tc := range []struct {
		name, url string
		message   func([]byte) []byte
	}{
		{"deposit", "/types.MsgDeposit", func(n []byte) []byte { return bytesField(1, bytesField(2, n)) }},
		{"unbond", "/types.MsgUnBond", func(n []byte) []byte { return bytesField(10, n) }},
		{"bank send", "/cosmos.bank.v1beta1.MsgSend", func(n []byte) []byte { return bytesField(3, bytesField(2, n)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, size := range []int{maxEncodedIntegerBytes + 1, 100_000, 1_000_000} {
				if err := checkTxDecodeBounds(messageTx(tc.url, tc.message([]byte(strings.Repeat("9", size)))), registry); err == nil || !strings.Contains(err.Error(), "integer exceeds") {
					t.Fatalf("expected integer preflight rejection for %d bytes: %v", size, err)
				}
			}
		})
	}
	fee := bytesField(2, bytesField(1, bytesField(2, []byte(strings.Repeat("9", 100_000)))))
	if err := checkTxDecodeBounds(bytesField(2, fee), registry); err == nil {
		t.Fatal("accepted oversized auth fee amount")
	}
}

func TestTxDecodeBoundsValidTransactions(t *testing.T) {
	config := MakeEncodingConfig()
	for _, msg := range []sdk.Msg{
		&mayatypes.MsgDeposit{Coins: common.NewCoins(common.NewCoin(common.BaseAsset(), sdk.NewUint(100))), Memo: strings.Repeat("9", 512), Signer: sdk.AccAddress(make([]byte, 20))},
		&banktypes.MsgSend{FromAddress: "maya1test", ToAddress: "maya1test", Amount: sdk.NewCoins(sdk.NewCoin("cacao", sdk.NewInt(100)))},
	} {
		any, err := types.NewAnyWithValue(msg)
		if err != nil {
			t.Fatal(err)
		}
		body, err := proto.Marshal(&txtypes.TxBody{Messages: []*types.Any{any}})
		if err != nil {
			t.Fatal(err)
		}
		auth, err := proto.Marshal(&txtypes.AuthInfo{Fee: &txtypes.Fee{Amount: sdk.NewCoins(sdk.NewCoin("cacao", sdk.NewInt(100)))}})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := proto.Marshal(&txtypes.TxRaw{BodyBytes: body, AuthInfoBytes: auth})
		if err != nil {
			t.Fatal(err)
		}
		if err := checkTxDecodeBounds(raw, config.InterfaceRegistry); err != nil {
			t.Fatal(err)
		}
		if _, err := config.TxConfig.TxDecoder()(raw); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTxDecodeBoundsMalformed(t *testing.T) {
	registry := MakeEncodingConfig().InterfaceRegistry
	for _, raw := range [][]byte{{0x0a, 0xff}, {0}, make([]byte, maxDecodeTxBytes+1), messageTx("/missing", nil)} {
		if err := checkTxDecodeBounds(raw, registry); err == nil {
			t.Fatalf("accepted malformed/oversized input")
		}
	}
}

type decodeGuardDecimalMessage struct {
	Amount sdk.Dec `protobuf:"bytes,1,opt,name=amount,proto3,customtype=github.com/cosmos/cosmos-sdk/types.Dec"`
}

type decodeGuardMapMessage struct {
	Amounts map[string]sdk.Uint `protobuf:"bytes,1,rep,name=amounts,proto3" protobuf_key:"bytes,1,opt,name=key,proto3" protobuf_val:"bytes,2,opt,name=value,proto3,customtype=github.com/cosmos/cosmos-sdk/types.Uint"`
}

type decodeGuardOneofMessage struct {
	Choice isDecodeGuardOneofMessage_Choice `protobuf_oneof:"choice"`
}

type isDecodeGuardOneofMessage_Choice interface{ isDecodeGuardOneofMessage_Choice() }

type decodeGuardOneofMessage_Amount struct {
	Amount *sdk.Uint `protobuf:"bytes,1,opt,name=amount,proto3,customtype=github.com/cosmos/cosmos-sdk/types.Uint"`
}

func (*decodeGuardOneofMessage_Amount) isDecodeGuardOneofMessage_Choice() {}
func (*decodeGuardOneofMessage) XXX_OneofWrappers() []interface{} {
	return []interface{}{(*decodeGuardOneofMessage_Amount)(nil)}
}

func TestNestedIntegerShapesAreBounded(t *testing.T) {
	registry := MakeEncodingConfig().InterfaceRegistry
	giant := []byte(strings.Repeat("9", maxEncodedIntegerBytes+1))
	mapEntry := append(bytesField(1, []byte("coin")), bytesField(2, giant)...)
	for _, tc := range []struct {
		name string
		typ  reflect.Type
		raw  []byte
	}{
		{"decimal", reflect.TypeOf(decodeGuardDecimalMessage{}), bytesField(1, giant)},
		{"map value", reflect.TypeOf(decodeGuardMapMessage{}), bytesField(1, mapEntry)},
		{"oneof", reflect.TypeOf(decodeGuardOneofMessage{}), bytesField(1, giant)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkMessageDecodeBounds(tc.raw, tc.typ, registry, 0); err == nil {
				t.Fatalf("accepted oversized integer in %s", tc.name)
			}
		})
	}
}

func TestDeliverTxDecodeGuardVersionGate(t *testing.T) {
	for _, tc := range []struct {
		version     string
		found, want bool
	}{
		{"1.134.0", true, false},
		{"1.135.0", true, true},
		{"1.136.0", true, true},
		{"1.135.0", false, false},
	} {
		if got := decodeGuardActive(semver.MustParse(tc.version), tc.found); got != tc.want {
			t.Errorf("decodeGuardActive(%s, %v)=%v, want %v", tc.version, tc.found, got, tc.want)
		}
	}
}

type decodeGuardTestKeeper struct {
	thorchainkeeper.KVStoreDummy
	version      semver.Version
	versionReads int
	infiniteGas  bool
}

type decodeGuardMeteringParamStore struct{ reads uint64 }

func (store *decodeGuardMeteringParamStore) Get(sdk.Context, []byte, interface{}) {}
func (store *decodeGuardMeteringParamStore) Has(ctx sdk.Context, _ []byte) bool {
	store.reads++
	ctx.GasMeter().ConsumeGas(1, "decode guard test param read")
	return false
}
func (store *decodeGuardMeteringParamStore) Set(sdk.Context, []byte, interface{}) {}

func (k *decodeGuardTestKeeper) GetVersionWithCtx(ctx cosmos.Context) (semver.Version, bool) {
	k.versionReads++
	k.infiniteGas = ctx.GasMeter().Limit() == 0
	return k.version, true
}

func newDecodeGuardTestApp(t *testing.T, version semver.Version) (*BASEChainApp, *decodeGuardTestKeeper, *decodeGuardMeteringParamStore) {
	t.Helper()
	encodingConfig := MakeEncodingConfig()
	base := baseapp.NewBaseApp("decode-guard-test", log.NewNopLogger(), dbm.NewMemDB(), encodingConfig.TxConfig.TxDecoder())
	base.MountKVStores(map[string]*sdk.KVStoreKey{"decode_guard_test": sdk.NewKVStoreKey("decode_guard_test")})
	base.SetInterfaceRegistry(encodingConfig.InterfaceRegistry)
	paramStore := &decodeGuardMeteringParamStore{}
	base.SetParamStore(paramStore)
	if err := base.LoadLatestVersion(); err != nil {
		t.Fatal(err)
	}
	base.InitChain(abci.RequestInitChain{ChainId: "decode-guard-test"})
	keeper := &decodeGuardTestKeeper{version: version}
	app := &BASEChainApp{BaseApp: base, interfaceRegistry: encodingConfig.InterfaceRegistry, thorchainKeeper: keeper}
	app.BeginBlock(abci.RequestBeginBlock{Header: tmproto.Header{Height: 1}})
	return app, keeper, paramStore
}

func TestDeliverTxDecodeFailureGasUsedBeforeUpgrade(t *testing.T) {
	version := semver.MustParse("1.134.0")
	guarded, keeper, guardedParams := newDecodeGuardTestApp(t, version)
	baseline, _, baselineParams := newDecodeGuardTestApp(t, version)
	request := abci.RequestDeliverTx{Tx: []byte{0x0a, 0x80}} // truncated TxRaw

	got := guarded.DeliverTx(request)
	want := baseline.BaseApp.DeliverTx(request)
	if got.Code == 0 || want.Code == 0 {
		t.Fatalf("malformed transaction unexpectedly accepted: guarded=%d baseline=%d", got.Code, want.Code)
	}
	if got.GasUsed != want.GasUsed {
		t.Fatalf("pre-upgrade decode failure gas changed: guarded=%d baseline=%d", got.GasUsed, want.GasUsed)
	}
	if guardedParams.reads != baselineParams.reads {
		t.Fatalf("pre-upgrade gate added consensus-parameter reads: guarded=%d baseline=%d", guardedParams.reads, baselineParams.reads)
	}
	if keeper.versionReads != 1 {
		t.Fatalf("network version should be loaded once per block, got %d reads", keeper.versionReads)
	}
	if !keeper.infiniteGas {
		t.Fatal("network version lookup did not receive an infinite gas meter")
	}
}

func TestSimulationDecodeBounds(t *testing.T) {
	registry := MakeEncodingConfig().InterfaceRegistry
	any := append(bytesField(1, []byte("/types.MsgDeposit")), bytesField(2, bytesField(1, bytesField(2, []byte(strings.Repeat("9", 100_000)))))...)
	tx := bytesField(1, bytesField(1, any))
	for _, request := range [][]byte{bytesField(1, tx), bytesField(2, tx)} {
		if err := checkSimulateDecodeBounds(request, registry); err == nil {
			t.Fatal("simulation accepted oversized integer")
		}
		// Exercise the actual gRPC codec: it must capture the bytes without
		// decoding the malicious embedded SDK integer before our preflight.
		var envelope rawSimulationEnvelope
		if err := encoding.GetCodec("proto").Unmarshal(request, &envelope); err != nil {
			t.Fatal(err)
		}
		if string(envelope.data) != string(request) {
			t.Fatal("gRPC envelope lost wire bytes")
		}
	}
	app := &BASEChainApp{interfaceRegistry: registry}
	for _, path := range []string{"/app/simulate", "app/simulate", "/app/simulate/x", "/app/simulate/x/extra"} {
		if result := app.Query(abci.RequestQuery{Path: path, Data: tx}); result.Code == 0 {
			t.Fatal("raw simulation guard not applied")
		}
	}
	if result := app.Query(abci.RequestQuery{Path: "/cosmos.tx.v1beta1.Service/Simulate", Data: bytesField(2, tx)}); result.Code == 0 {
		t.Fatal("gRPC simulation guard not applied")
	}
	if result := app.CheckTx(abci.RequestCheckTx{Tx: tx}); result.Code == 0 {
		t.Fatal("CheckTx guard not applied")
	}
	if _, _, err := app.Simulate(tx); err == nil {
		t.Fatal("Simulate guard not applied")
	}
}

func TestAPIDecodeJSONBounds(t *testing.T) {
	large := strings.Repeat("9", 100_000)
	for _, path := range []string{"/txs/decode", "/txs", "/mayachain/txs", "/mayachain/deposit", "/mayachain/tss", "/mayachain/errata", "/upgrade/plan", "/upgrade/cancel", "/cosmos/tx/v1beta1/simulate", "/cosmos/tx/v1beta1/txs", "/bank/accounts/maya1test/transfers", "/cosmos/bank/v1beta1/send"} {
		request := httptest.NewRequest("POST", path, strings.NewReader(`{"amount":"`+large+`"}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		called := false
		apiJSONDecodeGuard(1_000_000, MakeEncodingConfig().InterfaceRegistry)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { called = true })).ServeHTTP(response, request)
		if called || response.Code != http.StatusBadRequest {
			t.Fatalf("%s did not reject oversized integer string: called=%v status=%d", path, called, response.Code)
		}
	}

	valid := `{"amount":"` + strings.Repeat("9", 78) + `","memo":"` + strings.Repeat("9", 512) + `"}`
	request := httptest.NewRequest("POST", "/cosmos/tx/v1beta1/simulate", strings.NewReader(valid))
	response := httptest.NewRecorder()
	called := false
	apiJSONDecodeGuard(1_000_000, MakeEncodingConfig().InterfaceRegistry)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != valid {
			t.Errorf("request body changed: %v", err)
		}
	})).ServeHTTP(response, request)
	if !called || response.Code != http.StatusOK {
		t.Fatalf("valid API request rejected: called=%v status=%d", called, response.Code)
	}

	config := MakeEncodingConfig()
	rawTx, err := proto.Marshal(&txtypes.TxRaw{Signatures: [][]byte{[]byte(strings.Repeat("s", 4_096))}})
	if err != nil {
		t.Fatal(err)
	}
	encodedTx := base64.StdEncoding.EncodeToString(rawTx)
	for _, tc := range []struct{ path, field string }{{"/txs/decode", "tx"}, {"/cosmos/tx/v1beta1/decode", "tx_bytes"}, {"/cosmos/tx/v1beta1/simulate", "tx_bytes"}, {"/cosmos/tx/v1beta1/txs", "tx_bytes"}} {
		body := `{"` + tc.field + `":"` + encodedTx + `"}`
		request := httptest.NewRequest("POST", tc.path, strings.NewReader(body))
		response := httptest.NewRecorder()
		called := false
		apiJSONDecodeGuard(1_000_000, config.InterfaceRegistry)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			got, readErr := io.ReadAll(r.Body)
			if readErr != nil || string(got) != body {
				t.Errorf("%s raw tx body changed: %v", tc.path, readErr)
			}
		})).ServeHTTP(response, request)
		if !called || response.Code != http.StatusOK {
			t.Fatalf("%s rejected bounded long tx bytes: called=%v status=%d", tc.path, called, response.Code)
		}
	}

	// Short base64 encodings also contain transaction payloads that must be
	// inspected before SDK decoding, including custom decimal integer fields.
	msg := bytesField(1, bytesField(2, []byte(strings.Repeat("9", 513)))) // MsgDeposit.coins[0].amount
	shortTx, err := proto.Marshal(&txtypes.TxRaw{BodyBytes: bytesField(1, append(bytesField(1, []byte("/types.MsgDeposit")), bytesField(2, msg)...))})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, field string }{{"/txs/decode", "tx"}, {"/cosmos/tx/v1beta1/simulate", "tx_bytes"}, {"/cosmos/tx/v1beta1/simulate", "txBytes"}, {"/cosmos/tx/v1beta1/txs", "tx_bytes"}, {"/cosmos/tx/v1beta1/txs", "txBytes"}} {
		body := `{"` + tc.field + `":"` + base64.StdEncoding.EncodeToString(shortTx) + `"}`
		request := httptest.NewRequest("POST", tc.path, strings.NewReader(body))
		response := httptest.NewRecorder()
		called := false
		apiJSONDecodeGuard(1_000_000, config.InterfaceRegistry)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(response, request)
		if called || response.Code != http.StatusBadRequest {
			t.Fatalf("%s did not reject nested oversized integer: called=%v status=%d", tc.path, called, response.Code)
		}
	}
}

func TestAPIDecodeJSONStringLengthBoundary(t *testing.T) {
	for _, tc := range []struct {
		length int
		want   int
	}{{maxEncodedIntegerBytes, http.StatusOK}, {maxEncodedIntegerBytes + 1, http.StatusBadRequest}} {
		request := httptest.NewRequest("POST", "/mayachain/deposit", strings.NewReader(`{"memo":"`+strings.Repeat("x", tc.length)+`"}`))
		response := httptest.NewRecorder()
		called := false
		apiJSONDecodeGuard(1_000_000, MakeEncodingConfig().InterfaceRegistry)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(response, request)
		if (response.Code == http.StatusOK) != called || response.Code != tc.want {
			t.Fatalf("string length %d: called=%v status=%d, want status=%d", tc.length, called, response.Code, tc.want)
		}
	}
}

func TestAPIDecodeGuardPreservesFormFallback(t *testing.T) {
	for _, tc := range []struct {
		length int
		want   int
	}{{maxEncodedIntegerBytes, http.StatusOK}, {maxEncodedIntegerBytes + 1, http.StatusBadRequest}} {
		body := "amount=" + strings.Repeat("9", tc.length)
		request := httptest.NewRequest("POST", "/mayachain/deposit", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		called := false
		apiJSONDecodeGuard(1_000_000, MakeEncodingConfig().InterfaceRegistry)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			got, err := io.ReadAll(r.Body)
			if err != nil || string(got) != body {
				t.Errorf("form body changed: %v", err)
			}
		})).ServeHTTP(response, request)
		if (response.Code == http.StatusOK) != called || response.Code != tc.want {
			t.Fatalf("form amount length %d: called=%v status=%d, want status=%d", tc.length, called, response.Code, tc.want)
		}
	}
}

func TestAPIDecodeBodyLimit(t *testing.T) {
	request := httptest.NewRequest("POST", "/txs/decode", strings.NewReader(`{"tx":"`+strings.Repeat("A", 33)+`"}`))
	response := httptest.NewRecorder()
	called := false
	apiJSONDecodeGuard(32, MakeEncodingConfig().InterfaceRegistry)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(response, request)
	if called || response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("body limit not applied: called=%v status=%d", called, response.Code)
	}
}

type testGRPCRegistrar struct{ desc *grpc.ServiceDesc }

func (s *testGRPCRegistrar) RegisterService(desc *grpc.ServiceDesc, _ interface{}) { s.desc = desc }

func TestDirectSimulationDecodeBounds(t *testing.T) {
	registry := MakeEncodingConfig().InterfaceRegistry
	registrar := &testGRPCRegistrar{}
	typedRequestReached := false
	guarded := boundedGRPCServer{Server: registrar, registry: registry}
	guarded.RegisterService(&grpc.ServiceDesc{
		ServiceName: "cosmos.tx.v1beta1.Service",
		Methods: []grpc.MethodDesc{{MethodName: "Simulate", Handler: func(_ interface{}, _ context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
			var request txtypes.SimulateRequest
			if err := dec(&request); err != nil {
				return nil, err
			}
			typedRequestReached = true
			return &request, nil
		}}},
	}, nil)
	malicious := messageTx("/types.MsgDeposit", bytesField(1, bytesField(2, []byte(strings.Repeat("9", 100_000)))))
	for _, field := range []protowire.Number{1, 2} {
		request := bytesField(field, malicious)
		_, err := registrar.desc.Methods[0].Handler(nil, context.Background(), func(dst interface{}) error { return encoding.GetCodec("proto").Unmarshal(request, dst) }, nil)
		if err == nil || typedRequestReached {
			t.Fatal("direct gRPC bypassed integer preflight")
		}
	}
	valid := bytesField(2, messageTx("/types.MsgDeposit", bytesField(1, bytesField(2, []byte("100")))))
	_, err := registrar.desc.Methods[0].Handler(nil, context.Background(), func(dst interface{}) error { return encoding.GetCodec("proto").Unmarshal(valid, dst) }, nil)
	if err != nil || !typedRequestReached {
		t.Fatalf("valid gRPC request rejected: %v", err)
	}
}

func BenchmarkTxDecodeBoundsOversizedInteger(b *testing.B) {
	registry := MakeEncodingConfig().InterfaceRegistry
	raw := messageTx("/types.MsgDeposit", bytesField(1, bytesField(2, []byte(strings.Repeat("9", 1_000_000)))))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := checkTxDecodeBounds(raw, registry); err == nil {
			b.Fatal("accepted oversized integer")
		}
	}
}
