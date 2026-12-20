// go run -tags mocknet ./e2e_go_example.go -flow sapling
package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"time"

	"github.com/btcsuite/btcd/btcec/v2"
	"github.com/btcsuite/btcd/btcec/v2/ecdsa"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	simtypes "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

const (
	testMnemonic   = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
	rpcUser        = "mayachain"
	rpcPass        = "password"
	rpcURL         = "http://localhost:18232"
	defaultFeeZats = uint64(50_000) // simple flat fee for these regtest demos
	confirmMineN   = 3
	regtestNetwork = zec.NetworkRegtest
)

// ---------------------------
// Minimal zebrad RPC client
// ---------------------------

type ZcashRPC struct {
	BaseURL string
	User    string
	Pass    string
	Client  *http.Client
}

type rpcReq struct {
	Jsonrpc string        `json:"jsonrpc"`
	ID      string        `json:"id"`
	Method  string        `json:"method"`
	Params  []interface{} `json:"params"`
}

type rpcResp struct {
	Result interface{}   `json:"result"`
	Error  *rpcRespError `json:"error"`
	ID     string        `json:"id"`
}

type rpcRespError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func NewZcashRPC(base, user, pass string) *ZcashRPC {
	return &ZcashRPC{
		BaseURL: base,
		User:    user,
		Pass:    pass,
		Client:  &http.Client{Timeout: 30 * time.Second},
	}
}

func (z *ZcashRPC) call(method string, params ...interface{}) (interface{}, error) {
	reqBody := rpcReq{Jsonrpc: "2.0", ID: "goffi", Method: method, Params: params}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequest("POST", z.BaseURL, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(z.User, z.Pass)

	resp, err := z.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("RPC HTTP status: %s", resp.Status)
	}
	var out rpcResp
	decoder := json.NewDecoder(resp.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&out); err != nil {
		return nil, err
	}
	if out.Error != nil {
		return nil, fmt.Errorf("RPC error: code=%d msg=%s", out.Error.Code, out.Error.Message)
	}
	if out.Result == nil {
		return nil, fmt.Errorf("RPC %s returned no result", method)
	}
	return out.Result, nil
}

func (z *ZcashRPC) GetBlockCount() (int, error) {
	r, err := z.call("getblockcount")
	if err != nil {
		return 0, err
	}
	value, ok := r.(json.Number)
	if !ok {
		return 0, errors.New("getblockcount: bad result type")
	}
	height, err := value.Int64()
	if err != nil || height < 0 || height >= math.MaxUint32 {
		return 0, fmt.Errorf("getblockcount: invalid height %q", value)
	}
	return int(height), nil
}

func (z *ZcashRPC) Generate(n int) error {
	_, err := z.call("generate", int64(n))
	return err
}

func (z *ZcashRPC) SendRawTransaction(txHex string) (string, error) {
	r, err := z.call("sendrawtransaction", txHex)
	if err != nil {
		return "", err
	}
	s, ok := r.(string)
	if !ok {
		return "", errors.New("sendrawtransaction: bad result type")
	}
	return s, nil
}

// These adapters exercise the simulation's existing retry helper with real
// signed FFI payloads, including Sapling and Orchard authorization proofs.
func (z *ZcashRPC) GetRawTxID(payload []byte) (string, error) { return zec.TxidFromRaw(payload) }

func (z *ZcashRPC) BroadcastRawTx(payload []byte) (string, error) {
	return z.SendRawTransaction(hex.EncodeToString(payload))
}

func (z *ZcashRPC) GetRawTransaction(txid string) (string, error) {
	return z.GetRawTransactionHex(txid)
}

// Return hex string (verbosity=0 MUST be an integer).
func (z *ZcashRPC) GetRawTransactionHex(txid string) (string, error) {
	r, err := z.call("getrawtransaction", txid, 0)
	if err != nil {
		return "", err
	}
	s, ok := r.(string)
	if !ok {
		return "", errors.New("getrawtransaction(0): bad result type")
	}
	return s, nil
}

// Return verbose JSON (map) (verbosity=1)
func (z *ZcashRPC) GetRawTransactionVerbose(txid string) (map[string]interface{}, error) {
	r, err := z.call("getrawtransaction", txid, 1)
	if err != nil {
		return nil, err
	}
	m, ok := r.(map[string]interface{})
	if !ok {
		return nil, errors.New("getrawtransaction(1): bad result type")
	}
	return m, nil
}

type ZcashUTXO struct {
	Txid   string
	Vout   uint32
	Script string
	Value  uint64
	Height uint32
}

// zebrad (regtest) utility call (no wallet): getaddressutxos
func (z *ZcashRPC) GetAddressUTXOs(address string) ([]ZcashUTXO, error) {
	r, err := z.call("getaddressutxos", map[string]interface{}{"addresses": []string{address}})
	if err != nil {
		return nil, err
	}
	arr, ok := r.([]interface{})
	if !ok {
		return nil, errors.New("getaddressutxos: bad result type")
	}
	utxos := make([]ZcashUTXO, 0, len(arr))
	for _, it := range arr {
		m, ok := it.(map[string]interface{})
		if !ok {
			return nil, errors.New("getaddressutxos: invalid type assertion")
		}
		txid, ok := m["txid"].(string)
		if !ok {
			return nil, errors.New("getaddressutxos: txid not a string")
		}
		script, ok := m["script"].(string)
		if !ok {
			return nil, errors.New("getaddressutxos: script not a string")
		}

		// Numbers may be float64 (default) or json.Number (when UseNumber is enabled).
		toUint32 := func(val interface{}, field string) (uint32, error) {
			switch n := val.(type) {
			case json.Number:
				i64, err := n.Int64()
				if err != nil {
					return 0, fmt.Errorf("getaddressutxos: %s: %w", field, err)
				}
				if i64 < 0 || i64 > math.MaxUint32 {
					return 0, fmt.Errorf("getaddressutxos: %s out of range", field)
				}
				return uint32(i64), nil
			case float64:
				if n < 0 || n > math.MaxUint32 || n != math.Trunc(n) {
					return 0, fmt.Errorf("getaddressutxos: %s invalid float", field)
				}
				return uint32(n), nil
			default:
				return 0, fmt.Errorf("getaddressutxos: %s not a number", field)
			}
		}

		toUint64 := func(val interface{}, field string) (uint64, error) {
			switch n := val.(type) {
			case json.Number:
				i64, err := n.Int64()
				if err != nil {
					return 0, fmt.Errorf("getaddressutxos: %s: %w", field, err)
				}
				if i64 < 0 {
					return 0, fmt.Errorf("getaddressutxos: %s negative", field)
				}
				return uint64(i64), nil
			case float64:
				if n < 0 || n != math.Trunc(n) {
					return 0, fmt.Errorf("getaddressutxos: %s invalid float", field)
				}
				// Note: zcash amounts fit in int64; guard against overflow into uint64
				if n > float64(^uint64(0)) {
					return 0, fmt.Errorf("getaddressutxos: %s out of range", field)
				}
				return uint64(n), nil
			default:
				return 0, fmt.Errorf("getaddressutxos: %s not a number", field)
			}
		}

		vout, err := toUint32(m["outputIndex"], "outputIndex")
		if err != nil {
			return nil, err
		}
		height, err := toUint32(m["height"], "height")
		if err != nil {
			return nil, err
		}
		value, err := toUint64(m["satoshis"], "satoshis")
		if err != nil {
			return nil, err
		}

		utxos = append(utxos, ZcashUTXO{
			Txid:   txid,
			Vout:   vout,
			Script: script,
			Value:  value,
			Height: height,
		})
	}
	return utxos, nil
}

// ---------------------------
// Signing helper
// ---------------------------

func signSighashes(sighashes [][]byte, priv *btcec.PrivateKey) ([][]byte, error) {
	sigs := make([][]byte, len(sighashes))
	for i, sh := range sighashes {
		s := ecdsa.Sign(priv, sh).Serialize() // DER (no sighash flag)
		fmt.Printf("   Signed sighash %d: %s\n", i, hex.EncodeToString(s))
		sigs[i] = s
	}
	return sigs, nil
}

// ---------------------------
// Block tx fetcher (robust)
// ---------------------------

// For heights [1..height], return [][]txBytes grouped per block.
// Uses getblock (verbosity=1) → txids, then getrawtransaction(0) for each.
func fetchBlockTxsUpTo(rpc *ZcashRPC, height uint32) ([][][]byte, error) {
	blocks := make([][][]byte, 0, height)
	for h := uint32(1); h <= height; h++ {
		hashAny, err := rpc.call("getblockhash", int64(h))
		if err != nil {
			return nil, fmt.Errorf("getblockhash(%d): %w", h, err)
		}
		hash, ok := hashAny.(string)
		if !ok {
			return nil, errors.New("getblockhash: invalid type assertion")
		}

		blkAny, err := rpc.call("getblock", hash, 1)
		if err != nil {
			return nil, fmt.Errorf("getblock(%s): %w", hash, err)
		}
		blk, ok := blkAny.(map[string]interface{})
		if !ok {
			return nil, errors.New("getblock: unexpected block shape")
		}
		txAny, ok := blk["tx"]
		if !ok {
			return nil, errors.New("getblock: missing tx field")
		}
		txids, ok := txAny.([]interface{})
		if !ok {
			return nil, errors.New("getblock: tx field not list")
		}

		btxs := make([][]byte, 0, len(txids))
		for _, it := range txids {
			txid, ok := it.(string)
			if !ok {
				return nil, errors.New("getblock: transaction ID is not a string")
			}
			hexStr, err := rpc.GetRawTransactionHex(txid)
			if err != nil {
				return nil, fmt.Errorf("getrawtransaction(%s): %w", txid, err)
			}
			tb, err := hex.DecodeString(hexStr)
			if err != nil {
				return nil, fmt.Errorf("decode tx %s: %w", txid, err)
			}
			btxs = append(btxs, tb)
		}
		blocks = append(blocks, btxs)
	}
	return blocks, nil
}

// ---------------------------
// Main
// ---------------------------

func main() {
	if err := runE2E(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func runE2E(args []string) error {
	flags := flag.NewFlagSet("e2e_go_example", flag.ContinueOnError)
	flow := flags.String("flow", "all", "flow to run: sapling, orchard, or all (Orchard first)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *flow != "sapling" && *flow != "orchard" && *flow != "all" {
		return fmt.Errorf("unknown flow %q; use sapling, orchard, or all", *flow)
	}
	fmt.Printf("=== Real Go FFI Test: %s ===\n", *flow)
	if err := zec.InitZec(); err != nil {
		return fmt.Errorf("initialize Rust library: %w", err)
	}
	rpc := NewZcashRPC(rpcURL, rpcUser, rpcPass)
	acct, err := zec.DeriveAccountFromMnemonic(testMnemonic, regtestNetwork)
	if err != nil {
		return fmt.Errorf("derive account: %w", err)
	}
	fmt.Printf("Transparent: %s\nSapling: %s\nOrchard: %s\n", acct.Transparent, acct.Sapling, acct.Orchard)

	// Fund Orchard first: after NU6.3 its pool accepts spends only.
	flows := []struct {
		name string
		run  func(*ZcashRPC, *zec.ZecAccount, ZcashUTXO, uint32) error
	}{
		{"orchard", runOrchardFlow},
		{"sapling", runSaplingFlow},
	}
	for _, selected := range flows {
		if *flow != "all" && *flow != selected.name {
			continue
		}
		tip, err := rpc.GetBlockCount()
		if err != nil {
			return fmt.Errorf("%s get chain tip: %w", selected.name, err)
		}
		utxo, err := findMatureUTXO(rpc, acct.Transparent, uint32(tip))
		if err != nil {
			return fmt.Errorf("%s funding: %w", selected.name, err)
		}
		if err := selected.run(rpc, &acct, utxo, uint32(tip)); err != nil {
			return fmt.Errorf("%s flow failed: %w", selected.name, err)
		}
		fmt.Printf("✅ %s flow passed\n", selected.name)
	}
	fmt.Println("🎉 All selected Go FFI flows passed.")
	return nil
}

func findMatureUTXO(rpc *ZcashRPC, address string, tip uint32) (ZcashUTXO, error) {
	utxos, err := rpc.GetAddressUTXOs(address)
	if err != nil {
		return ZcashUTXO{}, err
	}
	// The fresh chain pays coinbase to this account. Require maturity and
	// sufficient value rather than accidentally spending an immature reward.
	for _, utxo := range utxos {
		if utxo.Height > 0 && tip >= utxo.Height && tip-utxo.Height >= 100 && utxo.Value > defaultFeeZats {
			return utxo, nil
		}
	}
	return ZcashUTXO{}, fmt.Errorf("no mature UTXO on %s; check the miner address and initial block count", address)
}

// confirmedHeight rejects mempool transactions and malformed RPC responses.
func confirmedHeight(tx map[string]interface{}) (uint32, error) {
	height, ok := tx["height"].(json.Number)
	if !ok {
		return 0, errors.New("transaction has no mined height")
	}
	n, err := height.Int64()
	if err != nil || n <= 0 || n > math.MaxUint32 {
		return 0, fmt.Errorf("invalid mined height %q", height)
	}
	confirmations, ok := tx["confirmations"].(json.Number)
	if !ok {
		return 0, errors.New("transaction has no confirmations")
	}
	count, err := confirmations.Int64()
	if err != nil || count < 1 {
		return 0, fmt.Errorf("transaction is not confirmed: %q", confirmations)
	}
	return uint32(n), nil
}

func confirmedPayment(rpc *ZcashRPC, txid, address string, expected uint64) (uint32, error) {
	tx, err := rpc.GetRawTransactionVerbose(txid)
	if err != nil {
		return 0, err
	}
	height, err := confirmedHeight(tx)
	if err != nil {
		return 0, err
	}
	utxos, err := rpc.GetAddressUTXOs(address)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, utxo := range utxos {
		if utxo.Txid == txid {
			count++
			if utxo.Height != height || utxo.Value != expected || expected == 0 {
				return 0, fmt.Errorf("unexpected unshield output: height=%d value=%d expected=%d", utxo.Height, utxo.Value, expected)
			}
		}
	}
	if count != 1 {
		return 0, fmt.Errorf("expected exactly one unshield payment, got %d", count)
	}
	return height, nil
}

func orchardActivationHeight(rpc *ZcashRPC, tip uint32) (uint32, error) {
	result, err := rpc.call("getblockchaininfo")
	if err != nil {
		return 0, err
	}
	info, ok := result.(map[string]interface{})
	if !ok {
		return 0, errors.New("getblockchaininfo: invalid result")
	}
	upgrades, ok := info["upgrades"].(map[string]interface{})
	if !ok {
		return 0, errors.New("getblockchaininfo: missing upgrades")
	}
	for _, value := range upgrades {
		upgrade, ok := value.(map[string]interface{})
		if !ok || upgrade["name"] != "NU6.3" {
			continue
		}
		raw, ok := upgrade["activationheight"].(json.Number)
		if !ok {
			return 0, errors.New("NU6.3 activation height is not a number")
		}
		n, err := raw.Int64()
		if err != nil || n < 130 || n >= math.MaxUint32 {
			return 0, fmt.Errorf("NU6.3 activation must be >=130 and below %d, got %q", uint64(math.MaxUint32), raw)
		}
		activation := uint32(n)
		before, err := zec.BranchIdForHeight(activation-1, regtestNetwork)
		if err != nil {
			return 0, err
		}
		after, err := zec.BranchIdForHeight(activation, regtestNetwork)
		if err != nil {
			return 0, err
		}
		if before != zec.BranchIdNu62 || after != zec.BranchIdNu63 {
			return 0, fmt.Errorf("Zebra/Rust NU6.3 schedule mismatch at %d; set ZEC_REGTEST_NU6_3_HEIGHT and use an E2E library", activation)
		}
		if uint64(tip)+10 >= uint64(activation) {
			return 0, fmt.Errorf("tip %d leaves insufficient time to fund Orchard before activation %d; use a fresh chain", tip, activation)
		}
		return activation, nil
	}
	return 0, errors.New("Zebra does not advertise NU6.3 activation")
}

// ---------------------------
// Sapling flow
// ---------------------------

func runSaplingFlow(rpc *ZcashRPC, acct *zec.ZecAccount, utxo ZcashUTXO, currentHeight uint32) error {
	fmt.Println("Phase 1: T -> Sapling (shield)")

	// Build T->Sapling PTX
	if utxo.Value <= defaultFeeZats {
		return errors.New("insufficient UTXO to cover fee")
	}
	sendAmt := utxo.Value - defaultFeeZats
	ptx := zec.PartialTx{
		Height: currentHeight + 1, // target the next block (mirrors the bifrost signer)
		Inputs: []zec.Utxo{{
			Txid:   utxo.Txid,
			Vout:   utxo.Vout,
			Script: utxo.Script,
			Value:  utxo.Value,
			Height: utxo.Height,
		}},
		Outputs: []zec.Output{{
			Address: acct.Sapling,
			Amount:  sendAmt,
			Memo:    "Go FFI Sapling Test",
		}},
		Fee:          defaultFeeZats,
		ExpiryHeight: 0,
	}
	bptx, err := zec.BuildPtxChecked(acct.PublicKey, ptx, regtestNetwork)
	if err != nil {
		return fmt.Errorf("BuildPtx T->Sapling: %v", err)
	}
	fmt.Printf("   Built T->Sapling PTX with %d sighashes\n", len(bptx.Sighashes))

	// Sign transparent inputs
	priv, _ := btcec.PrivKeyFromBytes(acct.PrivateKey)
	sigs, err := signSighashes(bptx.Sighashes, priv)
	if err != nil {
		return fmt.Errorf("sign: %v", err)
	}
	var raw []byte
	raw, err = zec.ApplySignaturesChecked(acct.PublicKey, bptx, sigs, regtestNetwork)
	if err != nil {
		return fmt.Errorf("ApplySignatures: %v", err)
	}

	txid, err := simtypes.BroadcastZECTransaction(rpc, raw)
	if err != nil {
		return fmt.Errorf("Broadcast shield: %v", err)
	}
	fmt.Printf("✅ Broadcast T->Sapling tx: %s\n", txid)

	// Mine a few blocks and fetch the *transaction height* directly
	if err = rpc.Generate(confirmMineN); err != nil {
		return fmt.Errorf("generate: %v", err)
	}
	v, err := rpc.GetRawTransactionVerbose(txid)
	if err != nil {
		return fmt.Errorf("getrawtransaction(1): %v", err)
	}
	anchorHeight, err := confirmedHeight(v)
	if err != nil {
		return err
	}
	fmt.Printf("✅ T->Sapling transaction mined at height %d\n", anchorHeight)

	fmt.Println("Phase 2: Sapling -> T (unshield)")

	// Decrypt our Sapling note from the shielding tx bytes
	txHex, err := rpc.GetRawTransactionHex(txid)
	if err != nil {
		return fmt.Errorf("getrawtransaction(0): %v", err)
	}
	txBytes, err := hex.DecodeString(txHex)
	if err != nil {
		return fmt.Errorf("decode shield transaction: %w", err)
	}

	notes, err := zec.DecryptNotesInTx(testMnemonic, regtestNetwork, txBytes, anchorHeight)
	if err != nil || len(notes) != 1 {
		return fmt.Errorf("DecryptNotesInTx: %v (len=%d)", err, len(notes))
	}
	n := notes[0]
	if n.Value != sendAmt {
		return fmt.Errorf("shielded amount %d, expected %d", n.Value, sendAmt)
	}
	fmt.Printf("✅ Decrypted Sapling note: %d zats\n", n.Value)

	// Build witness up to the tx height
	blocks, err := fetchBlockTxsUpTo(rpc, anchorHeight)
	if err != nil {
		return fmt.Errorf("fetch blocks: %v", err)
	}
	anchorBranch, err := zec.BranchIdForHeight(anchorHeight, regtestNetwork)
	if err != nil {
		return err
	}
	wp, err := zec.BuildWitnessFromBlocksChecked(
		testMnemonic,
		regtestNetwork,
		n.Diversifier,
		n.Value,
		n.Rseed,
		n.Zip212,
		blocks,
		anchorBranch,
		nil, // let Rust verify/compute the anchor
	)
	if err != nil {
		return fmt.Errorf("BuildWitnessFromBlocks: %v", err)
	}

	// Spend back to T
	spend := zec.SpendableNote{
		Diversifier: n.Diversifier,
		Value:       n.Value,
		Rseed:       n.Rseed,
		Zip212:      n.Zip212,
		Witness:     wp.WitnessBytes,
	}
	tip, err := rpc.GetBlockCount()
	if err != nil {
		return err
	}
	targetHeight := uint32(tip) + 1
	outBytes, err := zec.SendFromSaplingToTransparent(
		testMnemonic,
		regtestNetwork,
		[]zec.SpendableNote{spend},
		acct.Transparent,
		wp.AnchorBytes,
		targetHeight,
		nil,
	)
	if err != nil {
		return fmt.Errorf("SendFromSaplingToTransparent: %v", err)
	}
	unshieldTxid, err := simtypes.BroadcastZECTransaction(rpc, outBytes)
	if err != nil {
		return fmt.Errorf("Broadcast Sapling->T: %v", err)
	}
	if err := rpc.Generate(confirmMineN); err != nil {
		return fmt.Errorf("generate: %v", err)
	}
	// ZIP-317: two padded shielded actions plus one transparent output, 5,000 each.
	if _, err := confirmedPayment(rpc, unshieldTxid, acct.Transparent, sendAmt-15_000); err != nil {
		return fmt.Errorf("confirm Sapling->T payment: %w", err)
	}
	fmt.Printf("✅ Sapling->T transaction confirmed: %s\n", unshieldTxid)
	return nil
}

// ---------------------------
// Orchard flow
// ---------------------------

func runOrchardFlow(rpc *ZcashRPC, acct *zec.ZecAccount, utxo ZcashUTXO, currentHeight uint32) error {
	activationHeight, err := orchardActivationHeight(rpc, currentHeight)
	if err != nil {
		return err
	}
	fmt.Println("Phase 1: T -> Orchard (shield)")

	// Build T->Orchard PTX
	if utxo.Value <= defaultFeeZats {
		return errors.New("insufficient UTXO to cover fee")
	}
	sendAmt := utxo.Value - defaultFeeZats
	ptx := zec.PartialTx{
		Height: currentHeight + 1, // target the next block (mirrors the bifrost signer)
		Inputs: []zec.Utxo{{
			Txid:   utxo.Txid,
			Vout:   utxo.Vout,
			Script: utxo.Script,
			Value:  utxo.Value,
			Height: utxo.Height,
		}},
		Outputs: []zec.Output{{
			Address: acct.Orchard,
			Amount:  sendAmt,
			Memo:    "Go FFI Orchard Test",
		}},
		Fee:          defaultFeeZats,
		ExpiryHeight: 0,
	}
	bptx, err := zec.BuildPtxChecked(acct.PublicKey, ptx, regtestNetwork)
	if err != nil {
		return fmt.Errorf("BuildPtx T->Orchard: %v", err)
	}
	fmt.Printf("   Built T->Orchard PTX with %d sighashes\n", len(bptx.Sighashes))

	// Sign + broadcast
	priv, _ := btcec.PrivKeyFromBytes(acct.PrivateKey)
	sigs, err := signSighashes(bptx.Sighashes, priv)
	if err != nil {
		return fmt.Errorf("sign: %v", err)
	}
	raw, err := zec.ApplySignaturesChecked(acct.PublicKey, bptx, sigs, regtestNetwork)
	if err != nil {
		return fmt.Errorf("ApplySignatures: %v", err)
	}
	txid, err := simtypes.BroadcastZECTransaction(rpc, raw)
	if err != nil {
		return fmt.Errorf("Broadcast shield: %v", err)
	}
	fmt.Printf("✅ Broadcast T->Orchard tx: %s\n", txid)

	// Mine & fetch tx height
	if err = rpc.Generate(confirmMineN); err != nil {
		return fmt.Errorf("generate: %v", err)
	}
	v, err := rpc.GetRawTransactionVerbose(txid)
	if err != nil {
		return fmt.Errorf("getrawtransaction(1): %v", err)
	}
	anchorHeight, err := confirmedHeight(v)
	if err != nil {
		return err
	}
	if anchorHeight >= activationHeight {
		return errors.New("Orchard funding was not confirmed before NU6.3")
	}
	fmt.Printf("✅ T->Orchard transaction mined at height %d\n", anchorHeight)

	fmt.Println("Phase 2: Orchard -> T (unshield)")

	// Decrypt Orchard note
	txHex, err := rpc.GetRawTransactionHex(txid)
	if err != nil {
		return fmt.Errorf("getrawtransaction(0): %v", err)
	}
	txBytes, err := hex.DecodeString(txHex)
	if err != nil {
		return fmt.Errorf("decode shield transaction: %w", err)
	}

	notes, err := zec.DecryptOrchardNotesInTx(testMnemonic, regtestNetwork, txBytes, anchorHeight)
	if err != nil || len(notes) != 1 {
		return fmt.Errorf("DecryptOrchardNotesInTx: %v (len=%d)", err, len(notes))
	}
	n := notes[0]
	if n.Value != sendAmt {
		return fmt.Errorf("shielded amount %d, expected %d", n.Value, sendAmt)
	}
	fmt.Printf("✅ Decrypted Orchard note: %d zats\n", n.Value)

	// Build witness up to tx height
	blocks, err := fetchBlockTxsUpTo(rpc, anchorHeight)
	if err != nil {
		return fmt.Errorf("fetch blocks: %v", err)
	}
	anchorBranch, err := zec.BranchIdForHeight(anchorHeight, regtestNetwork)
	if err != nil {
		return err
	}
	wp, err := zec.BuildOrchardWitnessFromBlocksChecked(
		testMnemonic,
		regtestNetwork,
		n.Diversifier,
		n.Value,
		n.Rseed,
		n.Rho,
		n.Cmx,
		blocks,
		anchorBranch,
		nil,
	)
	if err != nil {
		return fmt.Errorf("BuildOrchardWitnessFromBlocks: %v", err)
	}

	// Spend back to T
	spend := zec.OrchardSpendableNote{
		Diversifier: n.Diversifier,
		Value:       n.Value,
		Rseed:       n.Rseed,
		Rho:         n.Rho,
		Witness:     wp.WitnessBytes,
		// optional fields kept for completeness (ignored by many FFI versions):
		Cmx:       n.Cmx,
		AddrBytes: n.AddrBytes,
	}
	tip, err := rpc.GetBlockCount()
	if err != nil {
		return err
	}
	if uint32(tip) < activationHeight {
		if err = rpc.Generate(int(activationHeight) - tip); err != nil {
			return fmt.Errorf("mine to NU6.3 activation: %w", err)
		}
	}
	tip, err = rpc.GetBlockCount()
	if err != nil {
		return err
	}
	if uint32(tip) < activationHeight {
		return errors.New("chain did not reach NU6.3 activation")
	}
	targetHeight := uint32(tip) + 1
	outBytes, err := zec.SendFromOrchardToTransparent(
		testMnemonic,
		regtestNetwork,
		[]zec.OrchardSpendableNote{spend},
		acct.Transparent,
		wp.AnchorBytes,
		targetHeight,
		nil,
	)
	if err != nil {
		return fmt.Errorf("SendFromOrchardToTransparent: %v", err)
	}
	unshieldTxid, err := simtypes.BroadcastZECTransaction(rpc, outBytes)
	if err != nil {
		return fmt.Errorf("Broadcast Orchard->T: %v", err)
	}
	if err = rpc.Generate(confirmMineN); err != nil {
		return fmt.Errorf("generate: %v", err)
	}
	// ZIP-317: two Orchard actions plus one transparent output, 5,000 each.
	unshieldHeight, err := confirmedPayment(rpc, unshieldTxid, acct.Transparent, sendAmt-15_000)
	if err != nil {
		return fmt.Errorf("confirm Orchard->T payment: %w", err)
	}
	if unshieldHeight < activationHeight {
		return errors.New("Orchard unshield was not confirmed after NU6.3")
	}
	fmt.Printf("✅ Orchard->T transaction confirmed after NU6.3 at height %d: %s\n", unshieldHeight, unshieldTxid)
	return nil
}
