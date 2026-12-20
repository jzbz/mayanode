package tron

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type scanFixture struct {
	srv    *fakeTron
	bridge *fakeBridge
	vault  testKey
	user   testKey
	c      *Client
	usdt   []byte
}

func newScanFixture(t *testing.T) scanFixture {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	usdt, _ := common.DecodeTRONAddress(usdtAddr)
	return scanFixture{srv, bridge, vault, user, newTestClient(t, srv, bridge, vault, nil), usdt}
}

func (f scanFixture) block(n int64, txs ...string) {
	f.srv.set(func(s *fakeTron) { s.blocks[n] = blockJSON(n, 1_700_000_000_000+n*3000, txs...) })
}

func (f scanFixture) receipt(id string, n, fee int64, result string, logs ...string) {
	f.srv.set(func(s *fakeTron) { s.receipts[id] = receiptJSON(id, n, fee, result, logs...) })
}

func h(b []byte) string { return hex.EncodeToString(b) }

func TestFetchTxsNeverSkipsABlock(t *testing.T) {
	f := newScanFixture(t)
	for name, setup := range map[string]func(){
		"missing ({})": func() {},
		"other height": func() { f.srv.set(func(s *fakeTron) { s.blocks[101] = blockJSON(102, 1) }) },
		"broken id": func() {
			f.srv.set(func(s *fakeTron) {
				s.blocks[101] = strings.Replace(blockJSON(101, 1), blockID(101)[:16], blockID(7)[:16], 1)
			})
		},
		"node error": func() { f.srv.set(func(s *fakeTron) { s.fail["walletsolidity/getblockbynum"] = true }) },
		"receipt absent": func() {
			f.block(101, trxTxJSON(txid(1), h(f.user.raw), h(f.vault.raw), 5_000_000, "=:BTC.BTC:x", "SUCCESS"))
		},
		"receipt of another block": func() {
			f.block(101, trxTxJSON(txid(1), h(f.user.raw), h(f.vault.raw), 5_000_000, "=:BTC.BTC:x", "SUCCESS"))
			f.receipt(txid(1), 100, 0, "")
		},
	} {
		f.srv.set(func(s *fakeTron) { delete(s.blocks, 101); delete(s.receipts, txid(1)); s.fail = map[string]bool{} })
		setup()
		_, err := f.c.scanner.FetchTxs(101, 101)
		if !errors.Is(err, btypes.ErrUnavailableBlock) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestScanTRX(t *testing.T) {
	f := newScanFixture(t)
	f.block(101,
		// inbound with memo
		trxTxJSON(txid(1), h(f.user.raw), h(f.vault.raw), 5_000_000, " =:BTC.BTC:bc1q ", "SUCCESS"),
		// dust inbound: dropped
		trxTxJSON(txid(2), h(f.user.raw), h(f.vault.raw), 50_000, "=:BTC.BTC:x", "SUCCESS"),
		// unrelated transfer: no receipt lookup
		trxTxJSON(txid(3), h(f.user.raw), h(newTestKey(t).raw), 5_000_000, "", "SUCCESS"),
		// outbound below dust: still observed
		trxTxJSON(txid(4), h(f.vault.raw), h(f.user.raw), 50_000, "OUT:AB", "SUCCESS"),
		// empty memo inbound: observed so it is refunded
		trxTxJSON(txid(5), h(f.user.raw), h(f.vault.raw), 5_000_000, "", "SUCCESS"),
		// invalid destination bytes: skipped, the batch survives
		trxTxJSON(txid(6), h(f.user.raw), "41aa", 5_000_000, "", "SUCCESS"),
	)
	for _, id := range []int{1, 4, 5} {
		f.receipt(txid(id), 101, 0, "")
	}
	txIn, err := f.c.scanner.FetchTxs(101, 101)
	if err != nil {
		t.Fatal(err)
	}
	if len(txIn.TxArray) != 3 {
		t.Fatalf("%d items", len(txIn.TxArray))
	}
	in := txIn.TxArray[0]
	if in.Memo != "=:BTC.BTC:bc1q" || in.Sender != f.user.addr || in.To != f.vault.addr ||
		!in.Coins[0].Amount.Equal(cosmos.NewUint(5*common.One)) || !in.Gas[0].Amount.Equal(cosmos.OneUint()) || in.BlockHeight != 101 {
		t.Fatalf("bad inbound %+v", in)
	}
	if out := txIn.TxArray[1]; out.Sender != f.vault.addr || !out.Coins[0].Amount.Equal(cosmos.NewUint(5_000_000)) {
		t.Fatalf("bad outbound %+v", out)
	}
	if txIn.TxArray[2].Memo != "" {
		t.Fatal("empty-memo inbound not observed")
	}
	if f.srv.callCount("walletsolidity/gettransactioninfobyid") != 3 {
		t.Fatal("receipts fetched for unrelated transactions")
	}
}

// TestScanVaultAddressIsCaseSensitive: the pubkey manager compares addresses
// case-insensitively; the scanner only accepts the exact vault address.
func TestScanVaultAddressIsCaseSensitive(t *testing.T) {
	f := newScanFixture(t)
	other := newTestKey(t)
	mgr, ok := f.c.scanner.pubkeyMgr.(*fakePubKeyMgr)
	if !ok {
		t.Fatal("scanner pubkey manager is not the fake")
	}
	mgr.vaults = map[string]common.PubKey{strings.ToLower(other.addr): other.pub}
	f.block(101, trxTxJSON(txid(1), h(f.user.raw), h(other.raw), 5_000_000, "=:BTC.BTC:x", "SUCCESS"))
	f.receipt(txid(1), 101, 0, "")
	txIn, err := f.c.scanner.FetchTxs(101, 101)
	if err != nil || len(txIn.TxArray) != 0 {
		t.Fatalf("case-variant vault matched: %v", err)
	}
}

func TestScanTRC20(t *testing.T) {
	f := newScanFixture(t)
	call := func(to []byte, v int64) string {
		d, _ := trc20TransferData(to, big.NewInt(v))
		return h(d)
	}
	other := append([]byte{0x41}, make([]byte, 20)...)
	other[5] = 9
	f.block(101,
		// credited from the Transfer event
		triggerTxJSON(txid(1), h(f.user.raw), h(f.usdt), call(f.vault.raw, 2_000_000), "=:BTC.BTC:x", "SUCCESS", 0),
		// event moved less than the call (fee-on-transfer): credit the event
		triggerTxJSON(txid(2), h(f.user.raw), h(f.usdt), call(f.vault.raw, 2_000_000), "=:BTC.BTC:x", "SUCCESS", 0),
		// no Transfer event (returned false): not credited
		triggerTxJSON(txid(3), h(f.user.raw), h(f.usdt), call(f.vault.raw, 2_000_000), "=:BTC.BTC:x", "SUCCESS", 0),
		// event of another contract: not credited
		triggerTxJSON(txid(4), h(f.user.raw), h(f.usdt), call(f.vault.raw, 2_000_000), "=:BTC.BTC:x", "SUCCESS", 0),
		// non-whitelisted contract, same calldata: ignored
		triggerTxJSON(txid(5), h(f.user.raw), h(other), call(f.vault.raw, 2_000_000), "=:BTC.BTC:x", "SUCCESS", 0),
		// short calldata: no panic, ignored
		triggerTxJSON(txid(6), h(f.user.raw), h(f.usdt), "a905", "", "SUCCESS", 0),
		triggerTxJSON(txid(7), h(f.user.raw), h(f.usdt), "", "", "SUCCESS", 0),
		triggerTxJSON(txid(8), h(f.user.raw), h(f.usdt), "a9059cbb00", "", "SUCCESS", 0),
		// approve to the vault: ignored
		triggerTxJSON(txid(9), h(f.user.raw), h(f.usdt), "095ea7b3"+call(f.vault.raw, 1)[8:], "", "SUCCESS", 0),
		// reverted transfer: ignored
		triggerTxJSON(txid(10), h(f.user.raw), h(f.usdt), call(f.vault.raw, 2_000_000), "=:BTC.BTC:x", "REVERT", 0),
		// SUCCESS ret but failed receipt: ignored
		triggerTxJSON(txid(11), h(f.user.raw), h(f.usdt), call(f.vault.raw, 2_000_000), "=:BTC.BTC:x", "SUCCESS", 0),
		// TRX sent along with the call: ignored
		triggerTxJSON(txid(12), h(f.user.raw), h(f.usdt), call(f.vault.raw, 2_000_000), "=:BTC.BTC:x", "SUCCESS", 5),
	)
	f.receipt(txid(1), 101, 345_000, "SUCCESS", transferLogJSON(f.usdt, f.user.raw, f.vault.raw, big.NewInt(2_000_000)))
	f.receipt(txid(2), 101, 0, "SUCCESS", transferLogJSON(f.usdt, f.user.raw, f.vault.raw, big.NewInt(1_990_000)))
	f.receipt(txid(3), 101, 0, "SUCCESS")
	f.receipt(txid(4), 101, 0, "SUCCESS", transferLogJSON(other, f.user.raw, f.vault.raw, big.NewInt(2_000_000)))
	f.receipt(txid(11), 101, 0, "OUT_OF_ENERGY")
	txIn, err := f.c.scanner.FetchTxs(101, 101)
	if err != nil {
		t.Fatal(err)
	}
	if len(txIn.TxArray) != 2 {
		t.Fatalf("%d items: %+v", len(txIn.TxArray), txIn.TxArray)
	}
	a, b := txIn.TxArray[0], txIn.TxArray[1]
	if !a.Coins[0].Asset.Equals(usdtAsset()) || !a.Coins[0].Amount.Equal(cosmos.NewUint(200_000_000)) || a.Coins[0].Decimals != 6 ||
		!a.Gas[0].Amount.Equal(cosmos.NewUint(34_500_000)) || a.To != f.vault.addr {
		t.Fatalf("bad TRC20 inbound %+v", a)
	}
	if !b.Coins[0].Amount.Equal(cosmos.NewUint(199_000_000)) {
		t.Fatalf("credited the call, not the event: %s", b.Coins[0].Amount)
	}
}

// TestTransferLogAddress: the log address is decoded as bytes. A token whose
// 20-byte id starts with 0x41 is matched in both the bare (java-tron) and the
// 0x41-prefixed form; a stripped text prefix would have lost a real byte.
func TestTransferLogAddress(t *testing.T) {
	token := append([]byte{0x41, 0x41}, bytes.Repeat([]byte{0x07}, 19)...)
	from, to := newTestKey(t).raw, newTestKey(t).raw
	value := big.NewInt(1_500_000)
	bare := transferLogJSON(token, from, to, value) // 20 bytes, starts with "41"
	var l apiLog
	if err := json.Unmarshal([]byte(bare), &l); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(l.Address, "41") || len(l.Address) != 40 {
		t.Fatalf("fixture address %s", l.Address)
	}
	prefixed := l
	prefixed.Address = "41" + l.Address
	for name, tc := range map[string]struct {
		addr string
		want int64
	}{
		"bare 20 bytes":         {l.Address, 1_500_000},
		"prefixed 21 bytes":     {prefixed.Address, 1_500_000},
		"19 bytes":              {l.Address[2:], 0},
		"21 bytes, not 0x41":    {"42" + l.Address, 0},
		"22 bytes":              {"4141" + l.Address, 0},
		"odd hex":               {l.Address[1:], 0},
		"other token same tail": {"00" + l.Address[2:], 0},
	} {
		lg := l
		lg.Address = tc.addr
		if got := transferredAmount([]apiLog{lg}, token, from, to); got.Int64() != tc.want {
			t.Errorf("%s: credited %s, want %d", name, got, tc.want)
		}
	}
}

// TestScanVaultSpends: every vault spend is observed, so its fee reaches
// vault accounting; failures and unexpected contracts as OUT:<own txid>.
func TestScanVaultSpends(t *testing.T) {
	f := newScanFixture(t)
	call := func(to []byte, v int64) string {
		d, _ := trc20TransferData(to, big.NewInt(v))
		return h(d)
	}
	permissionUpdate := `{"txID":"` + txid(3) + `","ret":[{"contractRet":"SUCCESS"}],"raw_data":{"contract":[{"type":"AccountPermissionUpdateContract","parameter":{"value":{"owner_address":"` + h(f.vault.raw) + `"}}}]}}`
	twoContracts := `{"txID":"` + txid(5) + `","ret":[{"contractRet":"SUCCESS"}],"raw_data":{"contract":[{"type":"TransferContract","parameter":{"value":{"owner_address":"` + h(f.vault.raw) + `","to_address":"` + h(f.user.raw) + `","amount":1}}},{"type":"TransferContract","parameter":{"value":{"owner_address":"` + h(f.vault.raw) + `","to_address":"` + h(f.user.raw) + `","amount":1}}}]}}`
	f.block(101,
		triggerTxJSON(txid(1), h(f.vault.raw), h(f.usdt), call(f.user.raw, 1_000_000), "OUT:X", "OUT_OF_ENERGY", 0),
		triggerTxJSON(txid(2), h(f.vault.raw), h(f.usdt), call(f.user.raw, 1_000_000), "OUT:Y", "SUCCESS", 0),
		permissionUpdate,
		triggerTxJSON(txid(4), h(f.vault.raw), h(f.usdt), "095ea7b3"+call(f.user.raw, 1)[8:], "", "SUCCESS", 0),
		twoContracts,
	)
	f.receipt(txid(1), 101, 27_000_000, "OUT_OF_ENERGY")
	f.receipt(txid(2), 101, 13_000_000, "SUCCESS", transferLogJSON(f.usdt, f.vault.raw, f.user.raw, big.NewInt(1_000_000)))
	f.receipt(txid(3), 101, 100_000_000, "")
	f.receipt(txid(4), 101, 300_000, "SUCCESS")
	f.receipt(txid(5), 101, 300_000, "")
	txIn, err := f.c.scanner.FetchTxs(101, 101)
	if err != nil || len(txIn.TxArray) != 5 {
		t.Fatalf("%v %d", err, len(txIn.TxArray))
	}
	failed := txIn.TxArray[0]
	if failed.Memo != "OUT:"+strings.ToUpper(txid(1)) || !failed.Coins[0].Amount.Equal(cosmos.OneUint()) ||
		!failed.Gas[0].Amount.Equal(cosmos.NewUint(2_700_000_000)) || failed.Sender != f.vault.addr {
		t.Fatalf("bad failed outbound %+v", failed)
	}
	if ok := txIn.TxArray[1]; ok.Memo != "OUT:Y" || !ok.Coins[0].Amount.Equal(cosmos.NewUint(100_000_000)) || ok.To != f.user.addr {
		t.Fatalf("bad TRC20 outbound %+v", ok)
	}
	for i, id := range []int{3, 4, 5} {
		if got := txIn.TxArray[2+i]; got.Memo != "OUT:"+strings.ToUpper(txid(id)) {
			t.Errorf("vault tx %d not reported as a vault spend: %+v", id, got)
		}
	}
}

// TestScanWaitsForAFinalResult: a vault TRC20 transfer is a payment when its
// result and receipt succeeded, and a failed spend when both name a java-tron
// failure. Anything else may still have paid: reported as a failure, the
// outbound would be paid again by another vault, so the block is retried
// until the node serves the final result. An inbound with incomplete data is
// retried too; one with a complete result that is not a success is skipped.
func TestScanWaitsForAFinalResult(t *testing.T) {
	call := func(to []byte, v int64) string {
		d, _ := trc20TransferData(to, big.NewInt(v))
		return h(d)
	}
	rawReceipt := func(f scanFixture, id, body string) {
		f.srv.set(func(s *fakeTron) { s.receipts[id] = fmt.Sprintf(body, id) })
	}
	for name, tc := range map[string]struct {
		inbound bool
		trx     bool
		ret     string
		receipt string // receipt.result, or a full answer when it starts with {
		retry   bool
		failed  bool // reported as a failed vault spend
		skipped bool
	}{
		"empty receipt":            {ret: "SUCCESS", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101,"receipt":{}}`, retry: true},
		"no receipt object":        {ret: "SUCCESS", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101}`, retry: true},
		"no result":                {ret: "", receipt: "SUCCESS", retry: true},
		"unknown receipt result":   {ret: "SUCCESS", receipt: "SOMETHING_NEW", retry: true},
		"unclassified VM failure":  {ret: "UNKNOWN", receipt: "UNKNOWN", retry: true},
		"receipt reverted":         {ret: "SUCCESS", receipt: "REVERT", retry: true},
		"receipt succeeded":        {ret: "REVERT", receipt: "SUCCESS", retry: true},
		"reverted, empty receipt":  {ret: "REVERT", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101,"result":"FAILED","receipt":{}}`, retry: true},
		"reverted":                 {ret: "REVERT", receipt: "REVERT", failed: true},
		"out of energy":            {ret: "OUT_OF_ENERGY", receipt: "OUT_OF_ENERGY", failed: true},
		"TRX, unknown result":      {trx: true, ret: "DEFAULT", retry: true},
		"TRX, failed":              {trx: true, ret: "REVERT", failed: true},
		"inbound, empty receipt":   {inbound: true, ret: "SUCCESS", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101,"receipt":{}}`, retry: true},
		"inbound, no result":       {inbound: true, ret: "", retry: true},
		"inbound, receipt failed":  {inbound: true, ret: "SUCCESS", receipt: "REVERT", skipped: true},
		"inbound, unclassified VM": {inbound: true, ret: "UNKNOWN", skipped: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newScanFixture(t)
			id := txid(1)
			from, to := f.vault, f.user
			if tc.inbound {
				from, to = f.user, f.vault
			}
			if tc.trx {
				f.block(101, trxTxJSON(id, h(from.raw), h(to.raw), 1_000_000, "OUT:Y", tc.ret))
			} else {
				f.block(101, triggerTxJSON(id, h(from.raw), h(f.usdt), call(to.raw, 1_000_000), "OUT:Y", tc.ret, 0))
			}
			switch {
			case strings.HasPrefix(tc.receipt, "{"):
				rawReceipt(f, id, tc.receipt)
			case tc.receipt != "":
				f.receipt(id, 101, 13_000_000, tc.receipt)
			default:
				f.receipt(id, 101, 13_000_000, "")
			}
			txIn, err := f.c.scanner.FetchTxs(101, 101)
			switch {
			case tc.retry:
				if !errors.Is(err, btypes.ErrUnavailableBlock) || len(txIn.TxArray) != 0 {
					t.Fatalf("reported an unsettled result: %v %+v", err, txIn.TxArray)
				}
				if tc.trx || tc.inbound {
					return
				}
				// the node serves the final receipt: the payment is observed
				f.receipt(id, 101, 13_000_000, "SUCCESS", transferLogJSON(f.usdt, from.raw, to.raw, big.NewInt(1_000_000)))
				if tc.ret != "SUCCESS" {
					f.block(101, triggerTxJSON(id, h(from.raw), h(f.usdt), call(to.raw, 1_000_000), "OUT:Y", "SUCCESS", 0))
				}
				txIn, err = f.c.scanner.FetchTxs(101, 101)
				if err != nil || len(txIn.TxArray) != 1 {
					t.Fatalf("final receipt: %v %d", err, len(txIn.TxArray))
				}
				if out := txIn.TxArray[0]; out.Memo != "OUT:Y" || !out.Coins[0].Asset.Equals(usdtAsset()) ||
					!out.Coins[0].Amount.Equal(cosmos.NewUint(100_000_000)) || out.To != f.user.addr {
					t.Fatalf("bad TRC20 outbound %+v", out)
				}
			case tc.failed:
				if err != nil || len(txIn.TxArray) != 1 {
					t.Fatalf("%v %d", err, len(txIn.TxArray))
				}
				if got := txIn.TxArray[0]; got.Memo != "OUT:"+strings.ToUpper(id) || !got.Coins[0].Amount.Equal(cosmos.OneUint()) {
					t.Fatalf("not reported as a failed vault spend: %+v", got)
				}
			case tc.skipped:
				if err != nil || len(txIn.TxArray) != 0 {
					t.Fatalf("%v %+v", err, txIn.TxArray)
				}
			}
		})
	}
}

func TestNetworkFeeAndHeartbeat(t *testing.T) {
	f := newScanFixture(t)
	s := f.c.scanner
	for _, n := range []int64{19, 20, 40, 60, 200, 201, 220} {
		f.block(n)
	}
	// fee = 2 x 30000 energy x 100 + 480 bytes x 1000 + 1 TRX memo + 1.1 TRX activation, ceil 0.1 TRX
	for _, n := range []int64{19, 20, 40} {
		if _, err := s.FetchTxs(n, n); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.bridge.feePosts) != 1 || f.bridge.feePosts[0] != (feePost{20, 1, 8_600_000}) {
		t.Fatalf("posts %+v", f.bridge.feePosts)
	}
	if size, rate := s.GetNetworkFee(); size != 1 || rate != 8_600_000 {
		t.Fatal("GetNetworkFee")
	}
	if !f.c.GetGasEstimateForSolvency().Equal(cosmos.NewUint(860_000_000)) {
		t.Fatal("solvency gas estimate")
	}
	// unchanged fee is posted again at the heartbeat height (agreed TRON height)
	for _, n := range []int64{200, 201} {
		if _, err := s.FetchTxs(n, n); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.bridge.feePosts) != 2 || f.bridge.feePosts[1].height != 200 {
		t.Fatalf("no heartbeat: %+v", f.bridge.feePosts)
	}
	// far from the tip: no fee work
	if _, err := s.FetchTxs(60, 60+41); err != nil || len(f.bridge.feePosts) != 2 {
		t.Fatal("fee updated far from the tip")
	}
	// a failed estimate never posts a new fee; at a heartbeat height the last
	// good rate is posted again so the agreed TRON height keeps moving
	f.srv.set(func(x *fakeTron) {
		x.constant = func(map[string]any) string {
			return `{"result":{"result":true},"transaction":{"ret":[{"ret":"FAILED"}]}}`
		}
	})
	f.block(380)
	if _, err := s.FetchTxs(380, 380); err != nil || len(f.bridge.feePosts) != 2 {
		t.Fatal("posted a fee from a failed energy estimate")
	}
	f.block(400)
	if _, err := s.FetchTxs(400, 400); err != nil || len(f.bridge.feePosts) != 3 || f.bridge.feePosts[2] != (feePost{400, 1, 8_600_000}) {
		t.Fatalf("no heartbeat with the last rate after a failed energy estimate: %+v", f.bridge.feePosts)
	}
	f.srv.set(func(x *fakeTron) { x.params = `{"chainParameter":[{"key":"getMemoFee","value":1000000}]}` })
	f.block(580)
	if _, err := s.FetchTxs(580, 580); err != nil || len(f.bridge.feePosts) != 3 {
		t.Fatal("posted a fee from incomplete chain parameters")
	}
	f.block(600)
	if _, err := s.FetchTxs(600, 600); err != nil || len(f.bridge.feePosts) != 4 || f.bridge.feePosts[3] != (feePost{600, 1, 8_600_000}) {
		t.Fatalf("no heartbeat with the last rate after failed chain parameters: %+v", f.bridge.feePosts)
	}
	if _, rate := s.GetNetworkFee(); rate != 8_600_000 {
		t.Fatal("fee changed by a failed estimate")
	}

	// a node that never estimated a fee posts nothing, heartbeat or not
	g := newScanFixture(t)
	g.srv.set(func(x *fakeTron) { x.fail["wallet/getchainparameters"] = true })
	g.block(200)
	if _, err := g.c.scanner.FetchTxs(200, 200); err != nil || len(g.bridge.feePosts) != 0 {
		t.Fatal("posted a rate that was never estimated")
	}
}

// TestScannerWithoutReferenceAddress: a missing reference_address with TRC20
// whitelisted does not stop the scanner; only the fee estimate (TRC20 energy)
// fails, and observation goes on.
func TestScannerWithoutReferenceAddress(t *testing.T) {
	cfg := testScannerConfig()
	cfg.ReferenceAddress = ""
	api, _ := newTronAPI("http://a:1", "http://a:2", 0)
	if _, err := newTronScanner(cfg, api, newFakeBridge(), &fakePubKeyMgr{}, testWhitelist(t), nil); err != nil {
		t.Fatalf("scanner refused to load without a reference address: %v", err)
	}

	f := newScanFixture(t)
	f.c.scanner.refAddress = ""
	f.block(20, trxTxJSON(txid(1), h(f.user.raw), h(f.vault.raw), 5_000_000, "=:BTC.BTC:x", "SUCCESS"))
	f.receipt(txid(1), 20, 0, "")
	txIn, err := f.c.scanner.FetchTxs(20, 20)
	if err != nil || len(txIn.TxArray) != 1 {
		t.Fatalf("TRX not observed: %v", err)
	}
	if len(f.bridge.feePosts) != 0 || f.srv.callCount("walletsolidity/triggerconstantcontract") != 0 {
		t.Fatal("estimated or posted a fee without a reference address")
	}
}

func TestWhitelist(t *testing.T) {
	listed := []tokenlistEntry{{usdtAddr, "USDT", 6}}
	meta := map[string][2]any{usdtAddr: {"USDT", 6}, "TM2TmqauSEiRf16CyFgzHV2BVxBejY9iyR": {"MOCK", 18}}
	get := func(a string) (string, int, error) {
		m, ok := meta[a]
		if !ok {
			return "", 0, errors.New("no contract")
		}
		symbol, _ := m[0].(string)
		decimals, _ := m[1].(int)
		return symbol, decimals, nil
	}
	wl, dropped := newWhitelist([]string{usdtAddr, "TM2TmqauSEiRf16CyFgzHV2BVxBejY9iyR", "bad"}, toTokenList(listed), false, get)
	if !wl.verify() || len(wl.all()) != 1 || len(dropped) != 2 {
		t.Fatalf("%d %v", len(wl.all()), dropped)
	}
	// mocknet: an unlisted configured token is taken with its on-chain metadata
	wl, _ = newWhitelist([]string{"TM2TmqauSEiRf16CyFgzHV2BVxBejY9iyR"}, toTokenList(listed), true, get)
	if !wl.verify() || len(wl.all()) != 1 || wl.all()[0].Decimals != 18 || wl.all()[0].Asset.String() != "TRON.MOCK-TM2TMQAUSEIRF16CYFGZHV2BVXBEJY9IYR" {
		t.Fatalf("mocknet token: %+v", wl.all())
	}
	// on-chain decimals differ from the list: dropped (for good)
	meta[usdtAddr] = [2]any{"USDT", 18}
	wl, dropped = newWhitelist([]string{usdtAddr}, toTokenList(listed), false, get)
	if !wl.verify() || len(wl.all()) != 0 || len(wl.pending()) != 0 || len(dropped) != 0 {
		t.Fatal("decimals mismatch accepted")
	}
	// lookups map the upper-cased asset back to the case-preserved address
	wl = testWhitelist(t)
	tok, ok := wl.byAsset(usdtAsset())
	if !ok || tok.Address != usdtAddr {
		t.Fatal("byAsset")
	}
	synth := usdtAsset()
	synth.Synth = true
	if _, ok = wl.byAsset(synth); ok {
		t.Fatal("synth matched")
	}
}

func FuzzDecodeTRC20Transfer(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0xa9, 0x05, 0x9c, 0xbb})
	d, _ := trc20TransferData(append([]byte{0x41}, make([]byte, 20)...), big.NewInt(1))
	f.Add(d)
	f.Fuzz(func(t *testing.T, b []byte) {
		to, v, err := decodeTRC20Transfer(b)
		if err == nil && (len(to) != 21 || v == nil || v.BitLen() > 256) {
			t.Fatal("bad decode")
		}
		_ = transferredAmount([]apiLog{{Address: hex.EncodeToString(b), Topics: []string{hex.EncodeToString(b)}, Data: hex.EncodeToString(b)}}, b, b, b)
	})
}

// TestScanSettlesFromSecondary: a vault transfer the primary leaves unsettled
// is retried; after secondaryAfterRetries retries a configured secondary
// solidity API is asked. Its answer is used only when it settles the transfer
// by the same rules (paid, or a definitive failure) for this txid at this
// height; any other answer, or no secondary at all, keeps the block retried.
func TestScanSettlesFromSecondary(t *testing.T) {
	call := func(to []byte, v int64) string {
		d, _ := trc20TransferData(to, big.NewInt(v))
		return h(d)
	}
	const (
		paid   = "paid"
		failed = "failed"
		stuck  = "stuck"
	)
	id := txid(1)
	for name, tc := range map[string]struct {
		trx          bool
		inbound      bool
		noSecondary  bool
		primaryRet   string
		secondaryTx  string // gettransactionbyid answer, "" = none; %[1]s is the txid
		secondaryRet string
		receipt      string // secondary gettransactioninfobyid answer; %[1]q is the txid
		failPath     string // secondary endpoint answering 500
		want         string
	}{
		"TRC20 paid":                     {primaryRet: "SUCCESS", secondaryRet: "SUCCESS", receipt: `{"id":%[1]q,"fee":13000000,"blockNumber":101,"receipt":{"result":"SUCCESS"}}`, want: paid},
		"TRC20 failed":                   {primaryRet: "REVERT", secondaryRet: "REVERT", receipt: `{"id":%[1]q,"fee":13000000,"blockNumber":101,"result":"FAILED","receipt":{"result":"REVERT"}}`, want: failed},
		"TRX paid":                       {trx: true, primaryRet: "", secondaryRet: "SUCCESS", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101}`, want: paid},
		"TRX failed":                     {trx: true, primaryRet: "DEFAULT", secondaryRet: "REVERT", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101}`, want: failed},
		"secondary unclassified VM":      {primaryRet: "UNKNOWN", secondaryRet: "UNKNOWN", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101,"result":"FAILED","receipt":{"result":"UNKNOWN"}}`, want: stuck},
		"secondary empty receipt":        {primaryRet: "SUCCESS", secondaryRet: "SUCCESS", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101,"receipt":{}}`, want: stuck},
		"secondary disagreeing":          {primaryRet: "SUCCESS", secondaryRet: "SUCCESS", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101,"receipt":{"result":"REVERT"}}`, want: stuck},
		"secondary TRX unknown":          {trx: true, primaryRet: "", secondaryRet: "DEFAULT", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101}`, want: stuck},
		"secondary no receipt":           {primaryRet: "SUCCESS", secondaryRet: "SUCCESS", want: stuck},
		"secondary tx missing":           {primaryRet: "SUCCESS", secondaryTx: "{}", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101,"receipt":{"result":"SUCCESS"}}`, want: stuck},
		"secondary tx error":             {primaryRet: "SUCCESS", secondaryRet: "SUCCESS", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101,"receipt":{"result":"SUCCESS"}}`, failPath: "walletsolidity/gettransactionbyid", want: stuck},
		"secondary receipt error":        {primaryRet: "SUCCESS", secondaryRet: "SUCCESS", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101,"receipt":{"result":"SUCCESS"}}`, failPath: "walletsolidity/gettransactioninfobyid", want: stuck},
		"secondary other height":         {primaryRet: "SUCCESS", secondaryRet: "SUCCESS", receipt: `{"id":%[1]q,"fee":0,"blockNumber":100,"receipt":{"result":"SUCCESS"}}`, want: stuck},
		"secondary failed, other block":  {primaryRet: "REVERT", secondaryRet: "REVERT", receipt: `{"id":%[1]q,"fee":0,"blockNumber":102,"result":"FAILED","receipt":{"result":"REVERT"}}`, want: stuck},
		"secondary receipt of other tx":  {primaryRet: "SUCCESS", secondaryRet: "SUCCESS", receipt: `{"id":"` + txid(9) + `","fee":0,"blockNumber":101,"receipt":{"result":"SUCCESS"}}`, want: stuck},
		"secondary other tx":             {primaryRet: "SUCCESS", secondaryTx: `{"txID":"` + txid(9) + `","ret":[{"contractRet":"SUCCESS"}]}`, receipt: `{"id":%[1]q,"fee":0,"blockNumber":101,"receipt":{"result":"SUCCESS"}}`, want: stuck},
		"no secondary":                   {noSecondary: true, primaryRet: "SUCCESS", want: stuck},
		"inbound is never cross-checked": {inbound: true, primaryRet: "SUCCESS", secondaryRet: "SUCCESS", receipt: `{"id":%[1]q,"fee":0,"blockNumber":101,"receipt":{"result":"SUCCESS"}}`, want: stuck},
	} {
		t.Run(name, func(t *testing.T) {
			f := newScanFixture(t)
			from, to := f.vault, f.user
			if tc.inbound {
				from, to = f.user, f.vault
			}
			txJSON := func(ret string) string {
				if tc.trx {
					return trxTxJSON(id, h(from.raw), h(to.raw), 1_000_000, "OUT:Y", ret)
				}
				return triggerTxJSON(id, h(from.raw), h(f.usdt), call(to.raw, 1_000_000), "OUT:Y", ret, 0)
			}
			f.block(101, txJSON(tc.primaryRet))
			// the primary's receipt never settles the transfer
			f.srv.set(func(s *fakeTron) {
				s.receipts[id] = fmt.Sprintf(`{"id":%q,"fee":0,"blockNumber":101,"receipt":{}}`, id)
			})
			sec := newFakeTron(t)
			sec.set(func(s *fakeTron) {
				switch {
				case tc.secondaryTx != "":
					s.onChainTx[id] = tc.secondaryTx
				default:
					s.onChainTx[id] = txJSON(tc.secondaryRet)
				}
				if tc.receipt != "" {
					s.receipts[id] = fmt.Sprintf(tc.receipt, id)
				}
				if tc.failPath != "" {
					s.fail[tc.failPath] = true
				}
			})
			if !tc.noSecondary {
				f.c.scanner.setSecondary(sec.URL)
				if f.c.scanner.secondary == nil {
					t.Fatal("secondary not configured")
				}
			}
			scan := func() (int, error) {
				txIn, err := f.c.scanner.FetchTxs(101, 101)
				return len(txIn.TxArray), err
			}
			for i := 1; i < secondaryAfterRetries; i++ {
				if n, err := scan(); !errors.Is(err, btypes.ErrUnavailableBlock) || n != 0 {
					t.Fatalf("retry %d: %v %d", i, err, n)
				}
			}
			if sec.callCount("walletsolidity/gettransactionbyid")+sec.callCount("walletsolidity/gettransactioninfobyid") != 0 {
				t.Fatal("secondary asked before secondaryAfterRetries retries")
			}
			txIn, err := f.c.scanner.FetchTxs(101, 101)
			switch tc.want {
			case stuck:
				if !errors.Is(err, btypes.ErrUnavailableBlock) || len(txIn.TxArray) != 0 {
					t.Fatalf("unsettled answer used: %v %+v", err, txIn.TxArray)
				}
				if _, err = f.c.scanner.FetchTxs(101, 101); !errors.Is(err, btypes.ErrUnavailableBlock) {
					t.Fatalf("next retry: %v", err)
				}
				if tc.inbound && sec.callCount("walletsolidity/gettransactionbyid") != 0 {
					t.Fatal("secondary asked for an inbound")
				}
				return
			case paid:
				if err != nil || len(txIn.TxArray) != 1 {
					t.Fatalf("%v %d", err, len(txIn.TxArray))
				}
				out := txIn.TxArray[0]
				if out.Memo != "OUT:Y" || out.Sender != f.vault.addr || out.To != f.user.addr || out.BlockHeight != 101 {
					t.Fatalf("bad payment %+v", out)
				}
				want := common.NewCoin(usdtAsset(), cosmos.NewUint(100_000_000))
				if tc.trx {
					want = common.NewCoin(common.TRXAsset, cosmos.NewUint(100_000_000))
				}
				if !out.Coins[0].Asset.Equals(want.Asset) || !out.Coins[0].Amount.Equal(want.Amount) {
					t.Fatalf("bad payment coins %+v", out.Coins)
				}
				if !tc.trx && !out.Gas[0].Amount.Equal(cosmos.NewUint(1_300_000_000)) {
					t.Fatalf("gas not from the secondary receipt: %+v", out.Gas)
				}
			case failed:
				if err != nil || len(txIn.TxArray) != 1 {
					t.Fatalf("%v %d", err, len(txIn.TxArray))
				}
				if got := txIn.TxArray[0]; got.Memo != "OUT:"+strings.ToUpper(id) || !got.Coins[0].Amount.Equal(cosmos.OneUint()) {
					t.Fatalf("not reported as a failed vault spend: %+v", got)
				}
			}
			if len(f.c.scanner.unsettledTxs) != 0 {
				t.Fatalf("retry count kept after settling: %+v", f.c.scanner.unsettledTxs)
			}
		})
	}
}

// TestSecondaryRetriesKeptUntilBlockSucceeds: two vault transfers in one
// block that the primary leaves unsettled. The first is settled by the
// secondary while the second still stops the scan; its retry count is kept
// until the whole block succeeds, so it does not wait secondaryAfterRetries
// retries again before each retry of the second.
func TestSecondaryRetriesKeptUntilBlockSucceeds(t *testing.T) {
	f := newScanFixture(t)
	d, _ := trc20TransferData(f.user.raw, big.NewInt(1_000_000))
	ids := []string{txid(1), txid(2)}
	var txs []string
	for _, id := range ids {
		txs = append(txs, triggerTxJSON(id, h(f.vault.raw), h(f.usdt), h(d), "OUT:Y", "SUCCESS", 0))
	}
	f.block(101, txs...)
	sec := newFakeTron(t)
	for i, id := range ids {
		f.srv.set(func(s *fakeTron) {
			s.receipts[id] = fmt.Sprintf(`{"id":%q,"fee":0,"blockNumber":101,"receipt":{}}`, id)
		})
		sec.set(func(s *fakeTron) {
			s.onChainTx[id] = txs[i]
			s.receipts[id] = fmt.Sprintf(`{"id":%q,"fee":13000000,"blockNumber":101,"receipt":{"result":"SUCCESS"}}`, id)
		})
	}
	f.c.scanner.setSecondary(sec.URL)
	// the first transfer reaches the secondary on pass secondaryAfterRetries,
	// the second only from then on: secondaryAfterRetries-1 passes later
	want := 2*secondaryAfterRetries - 1
	for pass := 1; pass <= want; pass++ {
		txIn, err := f.c.scanner.FetchTxs(101, 101)
		if pass < want {
			if !errors.Is(err, btypes.ErrUnavailableBlock) {
				t.Fatalf("pass %d: %v", pass, err)
			}
			continue
		}
		if err != nil || len(txIn.TxArray) != 2 {
			t.Fatalf("block not settled on pass %d: %v %d", pass, err, len(txIn.TxArray))
		}
	}
	if len(f.c.scanner.unsettledTxs) != 0 {
		t.Fatalf("retry counts kept after the block succeeded: %+v", f.c.scanner.unsettledTxs)
	}
}

// TestSecondaryConfiguration: an unusable or primary-equal secondary is
// ignored, and logs show scheme://host only.
func TestSecondaryConfiguration(t *testing.T) {
	f := newScanFixture(t)
	for _, u := range []string{"not a url", "ftp://x", f.srv.URL, f.srv.URL + "/"} {
		f.c.scanner.secondary = nil
		f.c.scanner.setSecondary(u)
		if f.c.scanner.secondary != nil {
			t.Errorf("%q accepted as secondary", u)
		}
	}
	// nothing listens on port 1: the call fails at once
	f.c.scanner.setSecondary("http://user:secret@127.0.0.1:1/key123/?apikey=abc")
	if f.c.scanner.secondary == nil || f.c.scanner.secondaryHost != "http://127.0.0.1:1" {
		t.Fatalf("secondary host %q", f.c.scanner.secondaryHost)
	}
	_, err := f.c.scanner.secondary.GetTransactionSolid(txid(1))
	if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "key123") || strings.Contains(err.Error(), "abc") {
		t.Fatalf("error leaks the url: %v", err)
	}
}
