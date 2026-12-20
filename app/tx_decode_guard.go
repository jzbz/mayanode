package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	gogogrpc "github.com/gogo/protobuf/grpc"
	"github.com/gogo/protobuf/proto"
	"github.com/gorilla/mux"
	abci "github.com/tendermint/tendermint/abci/types"
	tmproto "github.com/tendermint/tendermint/proto/tendermint/types"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	// Matches the default Tendermint transaction size limit. This also bounds
	// preflight work if an operator increases the transport limit.
	maxDecodeTxBytes = 1 << 20
	// A 256-bit integer needs at most 256 binary digits, a sign and a prefix.
	// Leave room for separators while bounding work before big.Int parsing.
	maxEncodedIntegerBytes = 512
	maxDecodeDepth         = 64
)

var (
	decodeFieldCache   sync.Map
	uintType           = reflect.TypeOf(sdk.Uint{})
	intType            = reflect.TypeOf(sdk.Int{})
	decType            = reflect.TypeOf(sdk.Dec{})
	anyType            = reflect.TypeOf(types.Any{})
	decodeGuardVersion = semver.MustParse("1.135.0")
)

// CheckTx applies admission limits before the SDK decodes any custom integers.
// CheckTx is node-local policy, so this protects old network versions too.
func (app *BASEChainApp) CheckTx(req abci.RequestCheckTx) abci.ResponseCheckTx {
	if err := checkTxDecodeBounds(req.Tx, app.interfaceRegistry); err != nil {
		return sdkerrors.ResponseCheckTxWithEvents(sdkerrors.Wrap(sdkerrors.ErrTxDecode, err.Error()), 0, 0, nil, false)
	}
	return app.BaseApp.CheckTx(req)
}

// Query protects both raw legacy simulation and the protobuf simulation route
// before the query router unmarshals a Tx or unpacks its Any messages.
func (app *BASEChainApp) Query(req abci.RequestQuery) abci.ResponseQuery {
	var err error
	path := splitQueryPath(req.Path)
	switch {
	case len(path) >= 2 && path[0] == "app" && path[1] == "simulate":
		err = checkTxDecodeBounds(req.Data, app.interfaceRegistry)
	case strings.Trim(req.Path, "/") == "cosmos.tx.v1beta1.Service/Simulate":
		err = checkSimulateDecodeBounds(req.Data, app.interfaceRegistry)
	}
	if err != nil {
		return sdkerrors.QueryResult(sdkerrors.Wrap(sdkerrors.ErrTxDecode, err.Error()))
	}
	return app.BaseApp.Query(req)
}

func splitQueryPath(path string) []string {
	parts := strings.Split(path, "/")
	if len(parts) > 0 && parts[0] == "" {
		parts = parts[1:]
	}
	return parts
}

// apiJSONDecodeGuard bounds JSON strings and numeric literals on endpoints
// that decode or broadcast transactions. It runs before gateway/REST handlers
// can feed attacker-controlled decimal strings to sdk.Uint/Int.UnmarshalJSON.
func apiJSONDecodeGuard(maxBodyBytes uint, registry types.InterfaceRegistry) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || !isGuardedJSONPostRoute(r.URL.Path) || r.Body == nil {
				next.ServeHTTP(w, r)
				return
			}
			mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			formEncoded := mediaType == "application/x-www-form-urlencoded"
			const maxJSONTokenBytes = maxEncodedIntegerBytes
			bodyLimit := maxBodyBytes
			if bodyLimit == 0 {
				bodyLimit = 1_000_000
			}
			body, err := io.ReadAll(io.LimitReader(r.Body, int64(bodyLimit)+1))
			if err != nil {
				http.Error(w, "unable to read request body", http.StatusBadRequest)
				return
			}
			if uint64(len(body)) > uint64(bodyLimit) {
				http.Error(w, "request body exceeds configured limit", http.StatusRequestEntityTooLarge)
				return
			}
			var validationErr error
			if formEncoded {
				validationErr = validateRequestForm(r.URL.Path, body, maxJSONTokenBytes, registry)
			} else {
				validationErr = validateRequestJSON(r.URL.Path, body, maxJSONTokenBytes, registry)
			}
			if validationErr != nil {
				http.Error(w, validationErr.Error(), http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			next.ServeHTTP(w, r)
		})
	}
}

func validateRequestForm(path string, body []byte, maxTokenBytes int, registry types.InterfaceRegistry) error {
	values, err := url.ParseQuery(string(body))
	if err != nil {
		return fmt.Errorf("invalid form request")
	}
	for name, items := range values {
		if len(name) > maxTokenBytes {
			return fmt.Errorf("form field name exceeds maximum length of %d bytes", maxTokenBytes)
		}
		for _, value := range items {
			if isRawTransactionJSONField(path, name) {
				raw, err := base64.StdEncoding.DecodeString(value)
				if err != nil {
					return fmt.Errorf("invalid base64 transaction bytes")
				}
				if err := checkTxDecodeBounds(raw, registry); err != nil {
					return err
				}
				continue
			}
			if len(value) > maxTokenBytes {
				return fmt.Errorf("form value exceeds maximum length of %d bytes", maxTokenBytes)
			}
		}
	}
	return nil
}

func isGuardedJSONPostRoute(path string) bool {
	// Tendermint's JSON-RPC endpoint uses POST / and is independently covered
	// by CheckTx. All application REST and gateway POST bodies are JSON and
	// should be preflighted before their handlers decode custom numbers.
	return path != "" && path != "/"
}

func validateRequestJSON(path string, body []byte, maxTokenBytes int, registry types.InterfaceRegistry) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := validateJSONValue(decoder, path, registry, maxTokenBytes, 0, ""); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return fmt.Errorf("multiple JSON values are not allowed")
		}
		return err
	}
	return nil
}

func validateJSONValue(decoder *json.Decoder, path string, registry types.InterfaceRegistry, maxTokenBytes, depth int, field string) error {
	if depth > maxDecodeDepth {
		return fmt.Errorf("JSON nesting exceeds maximum depth of %d", maxDecodeDepth)
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	switch value := token.(type) {
	case json.Delim:
		switch value {
		case '{':
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return err
				}
				key, ok := keyToken.(string)
				if !ok {
					return fmt.Errorf("invalid JSON object key")
				}
				if len(key) > maxTokenBytes {
					return fmt.Errorf("JSON string exceeds maximum length of %d bytes", maxTokenBytes)
				}
				if err := validateJSONValue(decoder, path, registry, maxTokenBytes, depth+1, key); err != nil {
					return err
				}
			}
			_, err := decoder.Token() // consume }
			return err
		case '[':
			for decoder.More() {
				if err := validateJSONValue(decoder, path, registry, maxTokenBytes, depth+1, ""); err != nil {
					return err
				}
			}
			_, err := decoder.Token() // consume ]
			return err
		default:
			return fmt.Errorf("unexpected JSON delimiter")
		}
	case string:
		if isRawTransactionJSONField(path, field) {
			raw, err := base64.StdEncoding.DecodeString(value)
			if err != nil {
				return fmt.Errorf("invalid base64 transaction bytes")
			}
			return checkTxDecodeBounds(raw, registry)
		}
		if len(value) > maxTokenBytes {
			return fmt.Errorf("JSON string exceeds maximum length of %d bytes", maxTokenBytes)
		}
	case json.Number:
		if len(value) > maxEncodedIntegerBytes {
			return fmt.Errorf("JSON number exceeds maximum length of %d bytes", maxEncodedIntegerBytes)
		}
	}
	return nil
}

func isRawTransactionJSONField(path, field string) bool {
	if path == "/txs/decode" {
		return field == "tx"
	}
	if strings.HasPrefix(path, "/cosmos/tx/v1beta1/") {
		return field == "tx_bytes" || field == "txBytes"
	}
	return false
}

func (app *BASEChainApp) Simulate(raw []byte) (sdk.GasInfo, *sdk.Result, error) {
	if err := checkTxDecodeBounds(raw, app.interfaceRegistry); err != nil {
		return sdk.GasInfo{}, nil, sdkerrors.Wrap(sdkerrors.ErrTxDecode, err.Error())
	}
	return app.BaseApp.Simulate(raw)
}

func checkSimulateDecodeBounds(raw []byte, registry types.InterfaceRegistry) (err error) {
	defer recoverDecodeGuardPanic(&err)
	if len(raw) > maxDecodeTxBytes {
		return fmt.Errorf("simulation request exceeds %d bytes", maxDecodeTxBytes)
	}
	return checkMessageDecodeBounds(raw, reflect.TypeOf(txtypes.SimulateRequest{}), registry, 0)
}

func recoverDecodeGuardPanic(err *error) {
	if recover() != nil {
		*err = fmt.Errorf("transaction decode preflight failed")
	}
}

// Direct gRPC decoding happens before a service handler or interceptor. Decode
// simulation requests into an opaque envelope first, apply the same wire guard,
// then unmarshal the original request. Other services retain their SDK handlers.
func (app *BASEChainApp) RegisterGRPCServer(server gogogrpc.Server) {
	app.BaseApp.RegisterGRPCServer(boundedGRPCServer{Server: server, registry: app.interfaceRegistry})
}

type boundedGRPCServer struct {
	gogogrpc.Server
	registry types.InterfaceRegistry
}

func (server boundedGRPCServer) RegisterService(desc *grpc.ServiceDesc, service interface{}) {
	if desc.ServiceName != "cosmos.tx.v1beta1.Service" {
		server.Server.RegisterService(desc, service)
		return
	}
	copyDesc := *desc
	copyDesc.Methods = append([]grpc.MethodDesc(nil), desc.Methods...)
	for i, method := range copyDesc.Methods {
		if method.MethodName != "Simulate" {
			continue
		}
		handler := method.Handler
		copyDesc.Methods[i].Handler = func(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
			return handler(srv, ctx, func(dst interface{}) error {
				envelope := &rawSimulationEnvelope{}
				if err := dec(envelope); err != nil {
					return err
				}
				if err := checkSimulateDecodeBounds(envelope.data, server.registry); err != nil {
					return err
				}
				message, ok := dst.(proto.Message)
				if !ok {
					return fmt.Errorf("simulation decoder received unsupported message type")
				}
				return proto.Unmarshal(envelope.data, message)
			}, interceptor)
		}
	}
	server.Server.RegisterService(&copyDesc, service)
}

type rawSimulationEnvelope struct{ data []byte }

func (e *rawSimulationEnvelope) Reset()       { e.data = nil }
func (*rawSimulationEnvelope) String() string { return "simulation request" }
func (*rawSimulationEnvelope) ProtoMessage()  {}
func (e *rawSimulationEnvelope) Unmarshal(raw []byte) error {
	e.data = append(e.data[:0], raw...)
	return nil
}

// DeliverTx must retain historical decoding behavior until the network agrees
// on the new bounds. Validators then also reject oversized integers in blocks
// proposed by a peer bypassing CheckTx.
func (app *BASEChainApp) DeliverTx(req abci.RequestDeliverTx) abci.ResponseDeliverTx {
	version, ok, err := app.decodeGuardNetworkVersion()
	if err != nil {
		return sdkerrors.ResponseDeliverTxWithEvents(sdkerrors.Wrap(sdkerrors.ErrTxDecode, err.Error()), 0, 0, nil, false)
	}
	if decodeGuardActive(version, ok) {
		if err := checkTxDecodeBounds(req.Tx, app.interfaceRegistry); err != nil {
			return sdkerrors.ResponseDeliverTxWithEvents(sdkerrors.Wrap(sdkerrors.ErrTxDecode, err.Error()), 0, 0, nil, false)
		}
	}
	return app.BaseApp.DeliverTx(req)
}

func (app *BASEChainApp) decodeGuardNetworkVersion() (version semver.Version, found bool, err error) {
	defer func() {
		if recover() != nil {
			version = semver.Version{}
			found = false
			err = fmt.Errorf("unable to read stored network version")
		}
	}()
	// BaseApp.NewContext wraps the current delivery store directly and does not
	// read consensus params. GetVersionWithCtx uses an infinite gas meter for its
	// read, so this gate cannot change pre-upgrade DeliverTx GasUsed.
	ctx := app.BaseApp.NewContext(false, tmproto.Header{})
	version, found = app.thorchainKeeper.GetVersionWithCtx(ctx)
	return version, found, nil
}

func decodeGuardActive(version semver.Version, found bool) bool {
	return found && version.GTE(decodeGuardVersion)
}

func checkTxDecodeBounds(raw []byte, registry types.InterfaceRegistry) (err error) {
	defer recoverDecodeGuardPanic(&err)
	if len(raw) > maxDecodeTxBytes {
		return fmt.Errorf("transaction exceeds %d bytes", maxDecodeTxBytes)
	}
	// TxRaw's body_bytes/auth_info_bytes have the same tags and wire types as
	// Tx's body/auth_info. Walk them as messages without unmarshalling TxBody,
	// which would unpack Any and invoke the vulnerable custom decoders.
	return checkMessageDecodeBounds(raw, reflect.TypeOf(txtypes.Tx{}), registry, 0)
}

func decodeFields(typ reflect.Type) map[protowire.Number]reflect.Type {
	if cached, ok := decodeFieldCache.Load(typ); ok {
		if fields, ok := cached.(map[protowire.Number]reflect.Type); ok {
			return fields
		}
	}
	fields := make(map[protowire.Number]reflect.Type)
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		tag := strings.Split(field.Tag.Get("protobuf"), ",")
		if len(tag) < 2 {
			continue
		}
		n, err := strconv.Atoi(tag[1])
		if err != nil {
			continue
		}
		ft := field.Type
		for ft.Kind() == reflect.Ptr || (ft.Kind() == reflect.Slice && ft.Elem().Kind() != reflect.Uint8) {
			ft = ft.Elem()
		}
		fields[protowire.Number(n)] = ft
	}
	// gogo protobuf stores oneof fields on wrapper structs, not on the parent
	// message's tagged fields. Include those wrappers in the wire field map so
	// custom integers nested in a oneof receive the same preflight.
	if typ.Kind() == reflect.Struct {
		method := reflect.New(typ).MethodByName("XXX_OneofWrappers")
		if method.IsValid() {
			wrappers := method.Call(nil)
			if len(wrappers) == 1 && wrappers[0].Kind() == reflect.Slice {
				for i := 0; i < wrappers[0].Len(); i++ {
					wrapperValue := wrappers[0].Index(i)
					if wrapperValue.Kind() == reflect.Interface {
						wrapperValue = wrapperValue.Elem()
					}
					wrapperType := wrapperValue.Type()
					if wrapperType.Kind() != reflect.Ptr || wrapperType.Elem().Kind() != reflect.Struct {
						continue
					}
					wrapperType = wrapperType.Elem()
					for j := 0; j < wrapperType.NumField(); j++ {
						field := wrapperType.Field(j)
						tag := strings.Split(field.Tag.Get("protobuf"), ",")
						if len(tag) < 2 {
							continue
						}
						n, err := strconv.Atoi(tag[1])
						if err != nil {
							continue
						}
						ft := field.Type
						for ft.Kind() == reflect.Ptr || (ft.Kind() == reflect.Slice && ft.Elem().Kind() != reflect.Uint8) {
							ft = ft.Elem()
						}
						fields[protowire.Number(n)] = ft
					}
				}
			}
		}
	}
	actual, _ := decodeFieldCache.LoadOrStore(typ, fields)
	if cachedFields, ok := actual.(map[protowire.Number]reflect.Type); ok {
		return cachedFields
	}
	return fields
}

func checkMessageDecodeBounds(raw []byte, typ reflect.Type, registry types.InterfaceRegistry, depth int) error {
	if depth > maxDecodeDepth {
		return fmt.Errorf("transaction message nesting exceeds %d", maxDecodeDepth)
	}
	if typ == anyType {
		// Any itself has only strings/bytes: unpacking those fields does not
		// execute the contained message's custom integer unmarshallers.
		var envelope types.Any
		if err := proto.Unmarshal(raw, &envelope); err != nil {
			return err
		}
		msg, err := registry.Resolve(envelope.TypeUrl)
		if err != nil {
			return err
		}
		return checkMessageDecodeBounds(envelope.Value, reflect.TypeOf(msg).Elem(), registry, depth+1)
	}
	fields := decodeFields(typ)
	for len(raw) > 0 {
		num, wire, n := protowire.ConsumeTag(raw)
		if n < 0 {
			return protowire.ParseError(n)
		}
		raw = raw[n:]
		ft := fields[num]
		if wire == protowire.BytesType {
			value, used := protowire.ConsumeBytes(raw)
			if used < 0 {
				return protowire.ParseError(used)
			}
			raw = raw[used:]
			switch {
			case typ == reflect.TypeOf(txtypes.SimulateRequest{}) && num == 2:
				if err := checkTxDecodeBounds(value, registry); err != nil {
					return err
				}
			case ft == uintType || ft == intType:
				if len(value) > maxEncodedIntegerBytes {
					return fmt.Errorf("%s field %d integer exceeds %d bytes", typ.Name(), num, maxEncodedIntegerBytes)
				}
			case ft == decType:
				if len(value) > maxEncodedIntegerBytes {
					return fmt.Errorf("%s field %d decimal exceeds %d bytes", typ.Name(), num, maxEncodedIntegerBytes)
				}
			case ft != nil && ft.Kind() == reflect.Map:
				if err := checkMapValueBounds(value, ft.Elem(), registry, depth+1); err != nil {
					return err
				}
			case ft != nil && ft.Kind() == reflect.Struct:
				if err := checkMessageDecodeBounds(value, ft, registry, depth+1); err != nil {
					return err
				}
			}
		} else {
			used := protowire.ConsumeFieldValue(num, wire, raw)
			if used < 0 {
				return protowire.ParseError(used)
			}
			raw = raw[used:]
		}
	}
	return nil
}

func checkMapValueBounds(raw []byte, valueType reflect.Type, registry types.InterfaceRegistry, depth int) error {
	for len(raw) > 0 {
		num, wire, n := protowire.ConsumeTag(raw)
		if n < 0 {
			return protowire.ParseError(n)
		}
		raw = raw[n:]
		if num == 2 && wire == protowire.BytesType {
			value, used := protowire.ConsumeBytes(raw)
			if used < 0 {
				return protowire.ParseError(used)
			}
			raw = raw[used:]
			switch {
			case valueType == uintType || valueType == intType || valueType == decType:
				if len(value) > maxEncodedIntegerBytes {
					return fmt.Errorf("map integer value exceeds %d bytes", maxEncodedIntegerBytes)
				}
			case valueType == anyType || valueType.Kind() == reflect.Struct:
				if err := checkMessageDecodeBounds(value, valueType, registry, depth+1); err != nil {
					return err
				}
			}
			continue
		}
		used := protowire.ConsumeFieldValue(num, wire, raw)
		if used < 0 {
			return protowire.ParseError(used)
		}
		raw = raw[used:]
	}
	return nil
}
