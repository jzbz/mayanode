package tron

import (
	"errors"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/cosmos/cosmos-sdk/crypto/hd"
	cKeys "github.com/cosmos/cosmos-sdk/crypto/keyring"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/metrics"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/common/tokenlist"
	"gitlab.com/mayachain/mayanode/config"
)

// lazyMeta is a token metadata source that fails until it is told otherwise.
type lazyMeta struct {
	mu       sync.Mutex
	symbol   string
	decimals int
	ok       bool
	calls    int
}

func (m *lazyMeta) get(string) (string, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if !m.ok {
		return "", 0, errors.New("node unreachable")
	}
	return m.symbol, m.decimals, nil
}

func (m *lazyMeta) set(symbol string, decimals int, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.symbol, m.decimals, m.ok = symbol, decimals, ok
}

func (m *lazyMeta) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// pendingUSDT is a USDT whitelist whose metadata cannot be read yet, with a
// test clock.
func pendingUSDT(t *testing.T) (*whitelist, *lazyMeta, *time.Time) {
	t.Helper()
	meta := &lazyMeta{}
	wl, dropped := newWhitelist([]string{usdtAddr},
		[]tokenlist.ERC20Token{{Address: usdtAddr, Symbol: "USDT", Decimals: 6}}, false, meta.get)
	if len(dropped) != 0 {
		t.Fatal(dropped)
	}
	now := time.Unix(1_700_000_000, 0)
	wl.now = func() time.Time { return now }
	return wl, meta, &now
}

// TestWhitelistLazyVerification: no node call at construction; failed reads
// keep the token pending with a growing backoff; a good read verifies it.
func TestWhitelistLazyVerification(t *testing.T) {
	wl, meta, now := pendingUSDT(t)
	usdtRaw, _ := common.DecodeTRONAddress(usdtAddr)
	if meta.count() != 0 || len(wl.pending()) != 1 || len(wl.all()) != 0 {
		t.Fatal("construction read metadata or verified a token")
	}
	if _, ok := wl.byAsset(usdtAsset()); ok {
		t.Fatal("unverified token usable")
	}
	if addr, ok := wl.pendingAsset(usdtAsset()); !ok || addr != usdtAddr || !wl.pendingRaw(usdtRaw) {
		t.Fatal("pending token not reported")
	}
	if wl.verify() || meta.count() != 1 {
		t.Fatal("first read")
	}
	for _, step := range []struct {
		advance time.Duration
		calls   int
	}{
		{0, 1},                    // backoff 5 s
		{metadataRetryMin, 2},     // backoff now 10 s
		{metadataRetryMin, 2},     // not due
		{metadataRetryMin, 3},     // due
		{metadataRetryMax * 2, 4}, // due again
	} {
		*now = now.Add(step.advance)
		wl.verify()
		if meta.count() != step.calls {
			t.Fatalf("after +%s: %d reads, want %d", step.advance, meta.count(), step.calls)
		}
	}
	meta.set("USDT", 6, true)
	*now = now.Add(metadataRetryMax)
	if !wl.verify() || len(wl.all()) != 1 || len(wl.pending()) != 0 {
		t.Fatal("not verified")
	}
	if tok, ok := wl.byAsset(usdtAsset()); !ok || tok.Decimals != 6 {
		t.Fatal("verified token not usable")
	}
	calls := meta.count()
	wl.verify()
	if meta.count() != calls {
		t.Fatal("verified token read again")
	}
}

// TestScanHoldsUnverifiedToken: while USDT is unverified a block with a USDT
// transfer to or from a vault is retried (never skipped, never credited);
// unrelated USDT transfers and TRX are unaffected; no fee is estimated. Once
// verified the same block is credited; a mismatch drops the token instead.
func TestScanHoldsUnverifiedToken(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	wl, meta, now := pendingUSDT(t)
	c := newTestClientWithWhitelist(t, srv, bridge, vault, nil, wl)
	f := scanFixture{srv, bridge, vault, user, c, mustRaw(usdtAddr)}
	call := func(to []byte, v int64) string {
		d, _ := trc20TransferData(to, big.NewInt(v))
		return h(d)
	}
	other := newTestKey(t)
	f.block(120,
		trxTxJSON(txid(1), h(user.raw), h(vault.raw), 5_000_000, "=:BTC.BTC:x", "SUCCESS"),
		triggerTxJSON(txid(2), h(user.raw), h(f.usdt), call(other.raw, 2_000_000), "", "SUCCESS", 0),
	)
	f.receipt(txid(1), 120, 0, "")
	txIn, err := c.scanner.FetchTxs(120, 120)
	if err != nil || len(txIn.TxArray) != 1 || !txIn.TxArray[0].Coins[0].Asset.Equals(common.TRXAsset) {
		t.Fatalf("TRX block: %v %+v", err, txIn.TxArray)
	}
	if len(bridge.feePosts) != 0 {
		t.Fatal("fee posted while a token is unverified")
	}

	f.block(121, triggerTxJSON(txid(3), h(user.raw), h(f.usdt), call(vault.raw, 2_000_000), "=:BTC.BTC:x", "SUCCESS", 0))
	f.receipt(txid(3), 121, 0, "SUCCESS", transferLogJSON(f.usdt, user.raw, vault.raw, big.NewInt(2_000_000)))
	f.block(122, triggerTxJSON(txid(4), h(vault.raw), h(f.usdt), call(user.raw, 1_000_000), "OUT:AB", "SUCCESS", 0))
	f.receipt(txid(4), 122, 0, "SUCCESS", transferLogJSON(f.usdt, vault.raw, user.raw, big.NewInt(1_000_000)))
	for _, n := range []int64{121, 122} {
		if _, err = c.scanner.FetchTxs(n, n); !errors.Is(err, btypes.ErrUnavailableBlock) {
			t.Fatalf("block %d with an unverified token not retried: %v", n, err)
		}
	}

	meta.set("USDT", 6, true)
	*now = now.Add(metadataRetryMax)
	txIn, err = c.scanner.FetchTxs(121, 121)
	if err != nil || len(txIn.TxArray) != 1 || !txIn.TxArray[0].Coins[0].Asset.Equals(usdtAsset()) ||
		!txIn.TxArray[0].Coins[0].Amount.Equal(cosmos.NewUint(200_000_000)) {
		t.Fatalf("inbound after verification: %v %+v", err, txIn.TxArray)
	}
	txIn, err = c.scanner.FetchTxs(122, 122)
	if err != nil || len(txIn.TxArray) != 1 || txIn.TxArray[0].Memo != "OUT:AB" {
		t.Fatalf("outbound after verification: %v %+v", err, txIn.TxArray)
	}

	// metadata that does not match the token list drops the token: the block
	// is no longer held and the transfer is not credited
	wl2, meta2, now2 := pendingUSDT(t)
	c2 := newTestClientWithWhitelist(t, srv, bridge, vault, nil, wl2)
	meta2.set("USDT", 18, true)
	*now2 = now2.Add(metadataRetryMax)
	txIn, err = c2.scanner.FetchTxs(121, 121)
	if err != nil || len(txIn.TxArray) != 0 || len(wl2.pending()) != 0 || len(wl2.all()) != 0 {
		t.Fatalf("mismatched token: %v %+v", err, txIn.TxArray)
	}
}

// TestSignHoldsUnverifiedToken: an outbound of an unverified token is not
// signed; TRX is signed; balances are not reported. After verification the
// token outbound is signed.
func TestSignHoldsUnverifiedToken(t *testing.T) {
	srv, bridge, vault, user := newFakeTron(t), newFakeBridge(), newTestKey(t), newTestKey(t)
	prime(srv, bridge)
	fundVault(srv, vault, 1_000_000_000)
	wl, meta, now := pendingUSDT(t)
	c := newTestClientWithWhitelist(t, srv, bridge, vault, nil, wl)

	item := usdtOutbound(vault, user.addr)
	if signed, _, _, err := c.SignTx(item, item.Height); !errors.Is(err, errTokenUnverified) || signed != nil {
		t.Fatalf("unverified token signed: %v", err)
	}
	trx := trxOutbound(vault, user.addr)
	if signed, _, _, err := c.SignTx(trx, trx.Height); err != nil || signed == nil {
		t.Fatalf("TRX not signed while a token is unverified: %v", err)
	}
	if _, err := c.GetAccountByAddress(vault.addr, nil); err == nil {
		t.Fatal("balances reported with an unverified token")
	}

	meta.set("USDT", 6, true)
	*now = now.Add(metadataRetryMax)
	if signed, _, _, err := c.SignTx(item, item.Height); err != nil || signed == nil {
		t.Fatalf("verified token not signed: %v", err)
	}
}

var (
	testMetricsOnce sync.Once
	testMetrics     *metrics.Metrics
)

// TestNewClientMakesNoNodeCall: the client loads with a TRC20 whitelisted
// and no reference address without touching the node (THOR's client does no
// node call at construction either).
func TestNewClientMakesNoNodeCall(t *testing.T) {
	srv := newFakeTron(t)
	kb := cKeys.NewInMemory()
	if _, _, err := kb.NewMnemonic("bob", cKeys.English, cmd.BASEChainHDPath, "password", hd.Secp256k1); err != nil {
		t.Fatal(err)
	}
	keys := mayaclient.NewKeysWithKeybase(kb, "bob", "password")
	testMetricsOnce.Do(func() {
		var err error
		testMetrics, err = metrics.NewMetrics(config.BifrostMetricsConfiguration{
			Enabled: false, ListenPort: 9000, ReadTimeout: time.Second, WriteTimeout: time.Second,
			Chains: common.Chains{common.TRONChain},
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	cfg := config.BifrostChainConfiguration{ChainID: common.TRONChain, RPCHost: srv.URL, BlockScanner: testScannerConfig()}
	cfg.BlockScanner.ChainAPI = srv.URL
	cfg.BlockScanner.WhitelistTokens = []string{usdtAddr}
	cfg.BlockScanner.ReferenceAddress = ""
	cfg.BlockScanner.StartBlockHeight = 1
	c, err := NewClient(keys, cfg, nil, newFakeBridge(), testMetrics, &fakePubKeyMgr{})
	if err != nil {
		t.Fatalf("client did not load: %v", err)
	}
	srv.mu.Lock()
	calls := len(srv.calls)
	srv.mu.Unlock()
	if calls != 0 {
		t.Fatalf("node called at construction: %v", srv.calls)
	}
	if len(c.whitelist.pending()) != 1 || len(c.whitelist.all()) != 0 {
		t.Fatal("token not pending")
	}
}
