package solana

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gitlab.com/mayachain/mayanode/bifrost/blockscanner"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
)

// chainSigs serves getSignaturesForAddress for one vault from a list ordered
// newest first, honouring "until", "before" and "limit"; other vaults get [].
type chainSigs struct {
	mu        sync.Mutex
	vault     string
	sigs      []sigEntry // newest first
	untilFail bool       // answer -32020 when an until-cursor is given
	// answer -32020 for a before signature not in sigs (Agave >= 4.0); else
	// an empty page (Agave < 4.0)
	beforeFail bool
}

type sigEntry struct {
	sig  string
	slot uint64
	err  bool
}

func (cs *chainSigs) handler(params []json.RawMessage) string {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	var addr string
	_ = json.Unmarshal(params[0], &addr)
	if addr != cs.vault {
		return result("[]")
	}
	var opts struct {
		Until  string `json:"until"`
		Before string `json:"before"`
		Limit  int    `json:"limit"`
	}
	if len(params) > 1 {
		_ = json.Unmarshal(params[1], &opts)
	}
	if opts.Until != "" && cs.untilFail {
		return rpcError(-32020, "Transaction not found")
	}
	if opts.Before != "" && cs.beforeFail && !slices.ContainsFunc(cs.sigs, func(e sigEntry) bool { return e.sig == opts.Before }) {
		return rpcError(-32020, "Transaction not found")
	}
	out := []string{}
	started := opts.Before == ""
	for _, e := range cs.sigs {
		if !started {
			if e.sig == opts.Before {
				started = true
			}
			continue
		}
		if e.sig == opts.Until {
			break
		}
		errField := "null"
		if e.err {
			errField = `{"InstructionError":[0,"Custom"]}`
		}
		out = append(out, fmt.Sprintf(`{"signature":%q,"slot":%d,"err":%s}`, e.sig, e.slot, errField))
		if opts.Limit > 0 && len(out) >= opts.Limit {
			break
		}
	}
	return result("[" + strings.Join(out, ",") + "]")
}

// txStore serves getTransaction: a transfer of 1 SOL from the user to the vault
// for every known signature, null for the ones marked missing.
type txStore struct {
	mu      sync.Mutex
	vault   string
	missing map[string]bool
	failed  map[string]bool // served with a meta error
	fetched map[string]int
}

func (ts *txStore) handler(params []json.RawMessage) string {
	var sig string
	_ = json.Unmarshal(params[0], &sig)
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.fetched[sig]++
	if ts.missing[sig] {
		return result("null")
	}
	metaErr := "null"
	if ts.failed[sig] {
		metaErr = `{"InstructionError":[0,"Custom"]}`
	}
	return result(fmt.Sprintf(`{"slot":10,"meta":{"err":`+metaErr+`,"fee":5000,"loadedAddresses":{"writable":[],"readonly":[]}},"transaction":{"signatures":[%q],"message":{"accountKeys":[%q,%q,%q,%q],"instructions":[{"programIdIndex":2,"accounts":[0,1],"data":%q},{"programIdIndex":3,"accounts":[0],"data":%q}]}}}`,
		sig, tSender, ts.vault, tSystemProgram, tMemoV2, transferData(1_000_000_000), memoData("=:BTC.BTC:bc1qtest")))
}

func (ts *txStore) fetchCount(sig string) int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.fetched[sig]
}

// sigN returns a distinct valid 88-character signature.
func sigN(n int) string {
	b := make([]byte, 64)
	for i := range b {
		b[i] = byte(200 + n + i)
	}
	return base58Encode(b)
}

type scanFixture struct {
	m       *mockSOLRPC
	bridge  *mockBridge
	client  *SOLClient
	vault   testVault
	sigs    *chainSigs
	txs     *txStore
	queue   chan stypes.TxIn // the reports, in order
	tipSlot uint64

	// observer is the scanner's report queue. The observer goroutine stands
	// in for the observer's processTxIns: it moves every report to queue,
	// drops an item already on its in-memory deck (TxInItem.Equals), saves
	// the whole deck and acks the save, also for a report it dropped. Once
	// crashed is set it keeps a report without adding or saving it. The next
	// saveErrs saves fail. saved holds the tx ids of the deck as last saved
	// (what a restart keeps, see reloadScanner); beforeSave, if set, runs
	// before each save.
	observer   chan stypes.TxIn
	crashed    atomic.Bool
	saveErrs   atomic.Int32
	savedMu    sync.Mutex
	deck       []*stypes.TxInItem
	saved      []*stypes.TxInItem
	beforeSave func(stypes.TxIn)
}

func newScanFixture(t *testing.T) *scanFixture {
	f := &scanFixture{bridge: newMockBridge(), tipSlot: 1000}
	f.m = newMockSOLRPC(t, happyConsensusScenario())
	f.vault = newTestVault(t, "scan-vault")
	f.client, _ = newTestClient(t, f.m, f.bridge, f.vault)
	f.client.scanner.solCfg.ScanInterval = time.Millisecond
	delete(f.client.scanner.vaultHealthy, f.vault.addr)
	f.client.scanner.healthy.Store(false)
	f.sigs = &chainSigs{vault: f.vault.addr}
	f.txs = &txStore{vault: f.vault.addr, missing: map[string]bool{}, fetched: map[string]int{}}
	f.m.on("getSignaturesForAddress", f.sigs.handler)
	f.m.on("getTransaction", f.txs.handler)
	f.queue = make(chan stypes.TxIn, 1000)
	f.observer = make(chan stypes.TxIn)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go f.observe(stop)
	f.client.scanner.globalTxsQueue = f.observer
	return f
}

// observe stands in for the observer (see scanFixture.observer).
func (f *scanFixture) observe(stop chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case txIn := <-f.observer:
			f.queue <- txIn
			if f.crashed.Load() {
				continue
			}
			f.savedMu.Lock()
			for _, item := range txIn.TxArray {
				if !slices.ContainsFunc(f.deck, item.Equals) {
					f.deck = append(f.deck, item)
				}
			}
			f.savedMu.Unlock()
			if f.beforeSave != nil {
				f.beforeSave(txIn)
			}
			if f.saveErrs.Load() > 0 {
				f.saveErrs.Add(-1)
				txIn.AckOnDeckSaved(errors.New("fail to save ondeck tx"))
				continue
			}
			f.savedMu.Lock()
			f.saved = slices.Clone(f.deck)
			f.savedMu.Unlock()
			txIn.AckOnDeckSaved(nil)
		}
	}
}

// advance moves the finalized tip so the next scan runs.
func (f *scanFixture) advance() {
	f.tipSlot += 100
	sc := happyConsensusScenario()
	sc.tip = f.tipSlot
	f.m.setScenario(sc)
}

// setFloor makes the RPC report slot as its first available block.
func (f *scanFixture) setFloor(slot uint64) {
	f.m.on("getFirstAvailableBlock", func([]json.RawMessage) string { return result(fmt.Sprintf("%d", slot)) })
}

// savedReports returns the tx ids of the deck as last saved, in order.
func (f *scanFixture) savedReports() []string {
	f.savedMu.Lock()
	defer f.savedMu.Unlock()
	out := make([]string, 0, len(f.saved))
	for _, item := range f.saved {
		out = append(out, item.Tx)
	}
	return out
}

func (f *scanFixture) drain() []string {
	var out []string
	for {
		select {
		case txIn := <-f.queue:
			for _, item := range txIn.TxArray {
				out = append(out, item.Tx)
			}
		default:
			return out
		}
	}
}

// reloadScanner replaces the scanner with a new one on the same storage, as a
// restart does: only the saved scan state and the saved deck are kept.
func (f *scanFixture) reloadScanner(t *testing.T) {
	f.savedMu.Lock()
	f.deck = slices.Clone(f.saved)
	f.savedMu.Unlock()
	old := f.client.scanner
	scanner, err := NewSOLScanner(make(chan struct{}), old.cfg, f.client.storage, f.bridge, nil, old.solRpc, old.pubKeyMgr)
	require.NoError(t, err)
	scanner.solCfg = old.solCfg
	scanner.pageLimit = old.pageLimit
	scanner.globalTxsQueue = f.observer
	f.client.scanner = scanner
}

func (f *scanFixture) status(t *testing.T) blockscanner.SolanaAccountScanStatus {
	st, err := f.client.storage.GetScanStatus(f.vault.addr)
	require.NoError(t, err)
	return st
}

// D14: nothing is scanned or posted before SOL is activated on MAYAChain.
func TestScanActivationGate(t *testing.T) {
	f := newScanFixture(t)
	f.sigs.sigs = []sigEntry{{sig: sigN(1), slot: 900}}
	f.bridge.setVersion("1.135.0")

	require.False(t, f.client.scanner.scan())
	require.False(t, f.client.scanner.IsHealthy())
	require.Zero(t, f.m.count("getSlot"))
	require.Zero(t, f.m.count("getSignaturesForAddress"))
	require.Empty(t, f.drain())
	require.Empty(t, f.bridge.networkFees)

	// a version read failure is inactive too (fail closed)
	f.bridge.mu.Lock()
	f.bridge.versionErr = fmt.Errorf("down")
	f.bridge.version = mustVersion("1.136.0")
	f.bridge.mu.Unlock()
	require.False(t, f.client.scanner.scan())
	f.bridge.mu.Lock()
	f.bridge.versionErr = nil
	f.bridge.mu.Unlock()

	require.True(t, f.client.scanner.scan())
	require.True(t, f.client.scanner.IsHealthy())
	require.Equal(t, []string{sigN(1)}, f.drain())
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	require.NotEmpty(t, f.bridge.networkFees)
	// the scanner only ever asks for finalized signatures
	for _, body := range f.m.requests("getSignaturesForAddress") {
		require.Contains(t, body, `"commitment":"finalized"`)
	}
	for _, body := range f.m.requests("getTransaction") {
		require.Contains(t, body, `"commitment":"finalized"`)
	}
}

// S6: a null getTransaction is an error: the cursor stays before it, the
// vault is unhealthy, and the transaction is observed once available.
func TestScanNullTransactionKeepsCursor(t *testing.T) {
	f := newScanFixture(t)
	// newest first: 3 is newest
	f.sigs.sigs = []sigEntry{{sig: sigN(3), slot: 903}, {sig: sigN(2), slot: 902}, {sig: sigN(1), slot: 901}}
	f.txs.missing[sigN(2)] = true

	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(1)}, f.drain()) // oldest first, stops at the gap
	require.False(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	st := f.status(t)
	require.Equal(t, sigN(1), st.LastSignature)
	require.Equal(t, uint64(901), st.LastSignatureSlot)

	// still null: nothing moves
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Empty(t, f.drain())
	require.Equal(t, sigN(1), f.status(t).LastSignature)

	// available now: 2 and 3 are observed, the cursor reaches the newest
	f.txs.mu.Lock()
	delete(f.txs.missing, sigN(2))
	f.txs.mu.Unlock()
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(2), sigN(3)}, f.drain())
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	require.Equal(t, sigN(3), f.status(t).LastSignature)
}

// D2: a transaction whose version the RPC cannot return (-32015) is skipped:
// the cursor moves past it, the vault stays healthy, and it is never retried.
func TestScanUnsupportedTransactionVersionSkipped(t *testing.T) {
	f := newScanFixture(t)
	f.sigs.sigs = []sigEntry{{sig: sigN(3), slot: 903}, {sig: sigN(2), slot: 902}, {sig: sigN(1), slot: 901}}
	f.m.on("getTransaction", func(p []json.RawMessage) string {
		var sig string
		_ = json.Unmarshal(p[0], &sig)
		if sig == sigN(2) {
			f.txs.mu.Lock()
			f.txs.fetched[sig]++
			f.txs.mu.Unlock()
			return rpcError(-32015, "Transaction version (2) is not supported by the requesting client")
		}
		return f.txs.handler(p)
	})
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(1), sigN(3)}, f.drain())
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	require.Equal(t, sigN(3), f.status(t).LastSignature)

	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Empty(t, f.drain())
	require.Equal(t, 1, f.txs.fetchCount(sigN(2)), "never retried")
}

// S5: an errored signature is fetched (a failed vault transaction burned its
// fee and must be reported), a failed deposit is never credited, and neither
// blocks the cursor.
func TestScanErroredSignatureFetchedNotCredited(t *testing.T) {
	f := newScanFixture(t)
	f.txs.failed = map[string]bool{sigN(1): true}
	f.sigs.sigs = []sigEntry{{sig: sigN(2), slot: 902}, {sig: sigN(1), slot: 901, err: true}}
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(2)}, f.drain())
	require.Equal(t, 1, f.txs.fetchCount(sigN(1)))
	require.Equal(t, sigN(2), f.status(t).LastSignature)
}

// S20: a failing vault does not stop another vault, and the scanner itself
// stays healthy; only the failing vault refuses to sign.
func TestScanPerVaultHealth(t *testing.T) {
	f := newScanFixture(t)
	other := newTestVault(t, "scan-vault-2")
	f.client.pubkeyMgr.AddPubKey(other.secp, other.eddsa, false)
	f.sigs.sigs = []sigEntry{{sig: sigN(1), slot: 901}}
	f.m.on("getSignaturesForAddress", func(p []json.RawMessage) string {
		var addr string
		_ = json.Unmarshal(p[0], &addr)
		if addr == other.addr {
			return rpcError(-32000, "boom")
		}
		return f.sigs.handler(p)
	})
	require.True(t, f.client.scanner.scan())
	require.True(t, f.client.scanner.IsHealthy())
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	require.False(t, f.client.scanner.IsVaultHealthy(other.addr))
	require.Equal(t, []string{sigN(1)}, f.drain())
}

// S36: at most MaxTxFetchPerScan transactions per vault and pass, oldest first;
// the rest follows in the next pass without a gap.
func TestScanTxBudget(t *testing.T) {
	f := newScanFixture(t)
	f.client.scanner.solCfg.MaxTxFetchPerScan = 2
	f.sigs.sigs = []sigEntry{{sig: sigN(3), slot: 903}, {sig: sigN(2), slot: 902}, {sig: sigN(1), slot: 901}}
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(1), sigN(2)}, f.drain())
	require.Equal(t, sigN(2), f.status(t).LastSignature)
	require.False(t, f.client.scanner.IsVaultHealthy(f.vault.addr), "behind until the rest is observed")
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(3)}, f.drain())
	require.Equal(t, sigN(3), f.status(t).LastSignature)
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
}

// sigM returns a distinct valid signature for any n (sigN repeats every 256).
func sigM(n int) string {
	b := make([]byte, 64)
	b[0] = 0xff
	binary.BigEndian.PutUint64(b[1:9], uint64(n))
	for i := 9; i < len(b); i++ {
		b[i] = 0xab
	}
	return base58Encode(b)
}

// backlog returns signatures from..to-1 (slot 2000+n), newest first.
func backlog(from, to int) []sigEntry {
	out := make([]sigEntry, 0, to-from)
	for n := to - 1; n >= from; n-- {
		out = append(out, sigEntry{sig: sigM(n), slot: uint64(2000 + n)})
	}
	return out
}

func sigRange(from, to int) []string {
	out := make([]string, 0, to-from)
	for n := from; n < to; n++ {
		out = append(out, sigM(n))
	}
	return out
}

// D1: a vault with more pending signatures than MaxSignaturePages pages is not
// failed for good: a page checkpoint is saved, the window below it is
// observed, then the rest, and the vault is healthy again without operator
// action. 60 pages pending, budget 50 pages.
func TestScanPageBudgetRecovers(t *testing.T) {
	f := newScanFixture(t)
	f.client.scanner.pageLimit = 10
	require.Equal(t, 50, f.client.scanner.solCfg.MaxSignaturePages)
	f.sigs.sigs = backlog(0, 1)
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigM(0)}, f.drain())
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))

	// 600 new signatures: 60 full pages
	f.sigs.mu.Lock()
	f.sigs.sigs = backlog(0, 601)
	f.sigs.mu.Unlock()

	// pass 1: the budget runs out, a checkpoint is saved, nothing is observed
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Empty(t, f.drain())
	require.False(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	st := f.status(t)
	require.Equal(t, sigM(0), st.LastSignature)
	require.Equal(t, []string{sigM(111)}, st.PageCheckpoints, "49 pages above the checkpoint")

	// pass 2: the window below the checkpoint, oldest first
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Equal(t, sigRange(1, 111), f.drain())
	require.False(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	st = f.status(t)
	require.Equal(t, sigM(110), st.LastSignature)
	require.Empty(t, st.PageCheckpoints)

	// pass 3: the rest (49 full pages and an empty one) fits the budget
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Equal(t, sigRange(111, 601), f.drain())
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	st = f.status(t)
	require.Equal(t, sigM(600), st.LastSignature)
	require.Empty(t, st.PageCheckpoints)
	require.Equal(t, f.tipSlot, st.LastSlot)

	// every signature fetched exactly once
	for n := 0; n <= 600; n++ {
		require.Equal(t, 1, f.txs.fetchCount(sigM(n)), n)
	}
}

// D1: a backlog many times the page budget, on a vault without a cursor, with
// new signatures arriving on every pass and a small fetch budget: every
// signature is observed once, in order, and the vault ends healthy.
func TestScanPageBudgetDeepBacklog(t *testing.T) {
	f := newScanFixture(t)
	f.client.scanner.pageLimit = 5
	f.client.scanner.solCfg.MaxSignaturePages = 3
	f.client.scanner.solCfg.MaxTxFetchPerScan = 7
	next := 200
	f.sigs.sigs = backlog(0, next)

	var observed []string
	healthy := false
	maxDepth := 0
	for pass := 0; pass < 300 && !healthy; pass++ {
		f.advance()
		f.client.scanner.scan()
		observed = append(observed, f.drain()...)
		healthy = f.client.scanner.IsVaultHealthy(f.vault.addr)
		maxDepth = max(maxDepth, len(f.status(t).PageCheckpoints))
		if pass < 40 {
			// three new signatures per pass for a while
			f.sigs.mu.Lock()
			f.sigs.sigs = append(backlog(next, next+3), f.sigs.sigs...)
			f.sigs.mu.Unlock()
			next += 3
			healthy = false
		}
	}
	require.True(t, healthy)
	require.Greater(t, maxDepth, 10, "checkpoints stacked")
	require.Equal(t, sigRange(0, next), observed)
	st := f.status(t)
	require.Equal(t, sigM(next-1), st.LastSignature)
	require.Empty(t, st.PageCheckpoints)
}

// D1: when the RPC refuses the checkpoint, listing restarts from the newest
// signature (only listing progress is lost) and the backlog still drains.
func TestScanPageCheckpointRefused(t *testing.T) {
	f := newScanFixture(t)
	f.client.scanner.pageLimit = 5
	f.client.scanner.solCfg.MaxSignaturePages = 3
	f.sigs.sigs = backlog(0, 1)
	require.True(t, f.client.scanner.scan())
	f.drain()
	f.sigs.mu.Lock()
	f.sigs.sigs = backlog(0, 31)
	f.sigs.mu.Unlock()

	f.advance()
	f.client.scanner.scan()
	cp := f.status(t).PageCheckpoints
	require.Len(t, cp, 1)

	refused := 0
	f.m.on("getSignaturesForAddress", func(p []json.RawMessage) string {
		var opts struct {
			Before string `json:"before"`
		}
		if len(p) > 1 {
			_ = json.Unmarshal(p[1], &opts)
		}
		if opts.Before == cp[0] && refused < 2 {
			refused++
			return rpcError(-32009, "slot cleaned up")
		}
		return f.sigs.handler(p)
	})
	f.advance()
	f.client.scanner.scan()
	require.Equal(t, 2, refused, "until-cursor request, then the cursor recovery request")
	require.Empty(t, f.status(t).PageCheckpoints)
	require.False(t, f.client.scanner.IsVaultHealthy(f.vault.addr))

	var observed []string
	for pass := 0; pass < 20 && !f.client.scanner.IsVaultHealthy(f.vault.addr); pass++ {
		f.advance()
		f.client.scanner.scan()
		observed = append(observed, f.drain()...)
	}
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	require.Equal(t, sigRange(1, 31), observed)
}

// S42: when the RPC rejects the until-cursor, the scanner lists back to the
// cursor's slot instead of resetting to the tip.
func TestScanCursorRecovery(t *testing.T) {
	f := newScanFixture(t)
	f.sigs.sigs = []sigEntry{{sig: sigN(1), slot: 901}}
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(1)}, f.drain())

	f.sigs.mu.Lock()
	f.sigs.sigs = []sigEntry{{sig: sigN(4), slot: 950}, {sig: sigN(3), slot: 940}, {sig: sigN(1), slot: 901}, {sig: sigN(0), slot: 800}}
	f.sigs.untilFail = true
	f.sigs.mu.Unlock()
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(3), sigN(4)}, f.drain())
	require.Equal(t, sigN(4), f.status(t).LastSignature)
}

// S43: when the RPC history no longer reaches the slot the vault is complete
// to (pruned above it, Agave >= 4.0), the gap stays pending: nothing newer is
// observed, the cursor does not move and the vault stays unhealthy, so nothing
// is signed from it. Once the history is served again, a scanner restarted
// from the saved state observes the missing signature before the newer ones.
func TestScanCursorGapStaysPending(t *testing.T) {
	f := newScanFixture(t)
	f.sigs.sigs = []sigEntry{{sig: sigN(1), slot: 901}}
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(1)}, f.drain())
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))

	history := []sigEntry{{sig: sigN(4), slot: 1050}, {sig: sigN(3), slot: 1040}, {sig: sigN(2), slot: 1020}, {sig: sigN(1), slot: 901}}
	f.sigs.mu.Lock()
	f.sigs.sigs = history[:2] // the RPC history now starts above sigN(2)
	f.sigs.untilFail = true
	f.sigs.mu.Unlock()
	f.setFloor(1030) // above the slot the vault is complete to (1000)
	for pass := 0; pass < 2; pass++ {
		f.advance()
		require.True(t, f.client.scanner.scan())
		require.Empty(t, f.drain())
		require.False(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
		require.Equal(t, sigN(1), f.status(t).LastSignature)
		require.Equal(t, uint64(901), f.status(t).LastSignatureSlot)
	}

	f.reloadScanner(t)
	f.sigs.mu.Lock()
	f.sigs.sigs = history
	f.sigs.mu.Unlock()
	f.setFloor(1)
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(2), sigN(3), sigN(4)}, f.drain())
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	require.Equal(t, sigN(4), f.status(t).LastSignature)
}

// The cursor survives a restart (synchronous LevelDB writes).
func TestScanCursorPersisted(t *testing.T) {
	f := newScanFixture(t)
	f.sigs.sigs = []sigEntry{{sig: sigN(1), slot: 901}}
	require.True(t, f.client.scanner.scan())
	f.drain()
	f.client.scanner.vaultScanStatuses = map[string]blockscanner.SolanaAccountScanStatus{}
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Empty(t, f.drain())
	pos, err := f.client.storage.GetScanPos()
	require.NoError(t, err)
	require.Equal(t, f.tipSlot, pos)
}

func TestWaitForInitialSlotRetries(t *testing.T) {
	g := &flakySlot{failures: 2}
	stop := make(chan struct{})
	slot, ok := waitForInitialSlot(g, stop, time.Millisecond, f0())
	require.True(t, ok)
	require.Equal(t, uint64(42), slot)
	close(stop)
	_, ok = waitForInitialSlot(&flakySlot{failures: 1 << 30}, stop, time.Millisecond, f0())
	require.False(t, ok)
}

type flakySlot struct{ failures int }

func (f *flakySlot) GetSlot() (uint64, error) {
	if f.failures > 0 {
		f.failures--
		return 0, fmt.Errorf("down")
	}
	return 42, nil
}

func TestFeeRateMedian(t *testing.T) {
	require.Equal(t, uint64(0), calculateMedian(nil))
	require.Equal(t, uint64(5), calculateMedian([]uint64{9, 1, 5}))
	require.Equal(t, uint64(5), calculateMedian([]uint64{4, 6}))
	in := []uint64{3, 1, 2}
	calculateMedian(in)
	require.Equal(t, []uint64{3, 1, 2}, in)
}

var _ = common.SOLChain

// An Agave RPC before 4.0 ignores an until-cursor it no longer holds and lists
// down to its first available block without an error. A short page is complete
// only when that block is at or below the slot the vault is complete to (1000,
// the first pass): here sigN(2)@1020 is pruned (floor 1030), so nothing is
// observed, the cursor stays and the vault is unhealthy. Once the history is
// served again, sigN(2) is observed first.
func TestScanPrunedUntilIsAGap(t *testing.T) {
	f := newScanFixture(t)
	f.sigs.sigs = []sigEntry{{sig: sigN(1), slot: 901}}
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(1)}, f.drain())
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))

	history := []sigEntry{{sig: sigN(4), slot: 1050}, {sig: sigN(3), slot: 1040}, {sig: sigN(2), slot: 1020}, {sig: sigN(1), slot: 901}}
	f.sigs.mu.Lock()
	f.sigs.sigs = history[:2]
	f.sigs.mu.Unlock()
	f.setFloor(1030)
	for pass := 0; pass < 2; pass++ {
		f.advance()
		require.True(t, f.client.scanner.scan())
		require.Empty(t, f.drain())
		require.False(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
		require.Equal(t, f.vault.addr, f.client.scanner.UnhealthyVault())
		st := f.status(t)
		require.Equal(t, sigN(1), st.LastSignature)
		require.Equal(t, uint64(901), st.LastSignatureSlot)
	}

	f.sigs.mu.Lock()
	f.sigs.sigs = history
	f.sigs.mu.Unlock()
	f.setFloor(800)
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(2), sigN(3), sigN(4)}, f.drain())
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	require.Equal(t, sigN(4), f.status(t).LastSignature)
}

// An idle vault whose last transaction (the cursor) was pruned is not a gap:
// every complete pass proves the vault complete to that pass's slot
// (LastSlot), so a short page is complete while the RPC's first available
// block is at or below it. Both Agave paths: before 4.0 the pruned
// until-cursor is ignored (the listing ends at the floor), 4.0 and later
// answer -32020 and the listing goes back to the cursor slot. A transaction
// after the idle period is observed; a floor above LastSlot (e.g. after a
// downtime longer than the RPC retention) is still a gap.
func TestScanIdleVaultPrunedCursorIsNotAGap(t *testing.T) {
	for _, agave4 := range []bool{false, true} {
		t.Run(fmt.Sprintf("agave4=%v", agave4), func(t *testing.T) {
			f := newScanFixture(t)
			f.sigs.sigs = []sigEntry{{sig: sigN(1), slot: 901}}
			f.setFloor(1)
			require.True(t, f.client.scanner.scan())
			require.Equal(t, []string{sigN(1)}, f.drain())
			for i := 0; i < 5; i++ {
				f.advance()
				require.True(t, f.client.scanner.scan())
			}
			require.Empty(t, f.drain())
			st := f.status(t)
			require.Equal(t, uint64(901), st.LastSignatureSlot)
			require.Equal(t, uint64(1500), st.LastSlot)

			// the RPC prunes the cursor's slot; the vault had no new activity
			f.sigs.mu.Lock()
			f.sigs.sigs = nil
			f.sigs.untilFail = agave4
			f.sigs.mu.Unlock()
			f.setFloor(1499)
			for pass := 0; pass < 2; pass++ {
				f.advance()
				require.True(t, f.client.scanner.scan())
				require.Empty(t, f.drain())
				require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr), "idle vault must stay healthy")
				st = f.status(t)
				require.Equal(t, sigN(1), st.LastSignature)
				require.Equal(t, f.tipSlot, st.LastSlot)
			}

			// a transaction after the idle period
			f.sigs.mu.Lock()
			f.sigs.sigs = []sigEntry{{sig: sigN(2), slot: f.tipSlot + 50}}
			f.sigs.mu.Unlock()
			f.advance()
			require.True(t, f.client.scanner.scan())
			require.Equal(t, []string{sigN(2)}, f.drain())
			require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
			st = f.status(t)
			require.Equal(t, sigN(2), st.LastSignature)
			require.Equal(t, f.tipSlot, st.LastSlot)

			// a downtime: sigN(3) lands after LastSlot and is pruned before the
			// next pass, so the floor is above LastSlot: a gap
			covered := st.LastSlot
			f.sigs.mu.Lock()
			f.sigs.sigs = []sigEntry{{sig: sigN(4), slot: covered + 300}}
			f.sigs.mu.Unlock()
			f.setFloor(covered + 200)
			f.advance()
			f.advance()
			f.advance()
			require.True(t, f.client.scanner.scan())
			require.Empty(t, f.drain())
			require.False(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
			st = f.status(t)
			require.Equal(t, sigN(2), st.LastSignature)
			require.Equal(t, covered, st.LastSlot)
		})
	}
}

// A history floor that cannot be read does not prove the listing complete.
func TestScanHistoryFloorUnknownIsAGap(t *testing.T) {
	f := newScanFixture(t)
	f.sigs.sigs = []sigEntry{{sig: sigN(1), slot: 901}}
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(1)}, f.drain())

	f.sigs.mu.Lock()
	f.sigs.sigs = []sigEntry{{sig: sigN(2), slot: 920}, {sig: sigN(1), slot: 901}}
	f.sigs.mu.Unlock()
	f.m.on("getFirstAvailableBlock", func([]json.RawMessage) string { return rpcError(-32000, "node unavailable") })
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Empty(t, f.drain())
	require.False(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	require.Equal(t, sigN(1), f.status(t).LastSignature)

	f.setFloor(1)
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(2)}, f.drain())
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
}

// prunedCheckpointFixture leaves a vault with cursor sigM(0)@2000 and the page
// checkpoint sigM(21) (window sigM(1..20) below it), then prunes the RPC
// history to sigM(26..30) (floor 2026).
func prunedCheckpointFixture(t *testing.T, agave4 bool) (*scanFixture, []string) {
	f := newScanFixture(t)
	f.client.scanner.pageLimit = 5
	f.client.scanner.solCfg.MaxSignaturePages = 3
	f.sigs.sigs = backlog(0, 1)
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigM(0)}, f.drain())
	f.sigs.mu.Lock()
	f.sigs.sigs = backlog(0, 31)
	f.sigs.mu.Unlock()
	f.advance()
	f.client.scanner.scan()
	require.Empty(t, f.drain())
	cp := f.status(t).PageCheckpoints
	require.Equal(t, []string{sigM(21)}, cp)

	f.sigs.mu.Lock()
	f.sigs.sigs = backlog(26, 31)
	f.sigs.untilFail = agave4
	f.sigs.beforeFail = agave4
	f.sigs.mu.Unlock()
	f.setFloor(2026)
	return f, cp
}

// A page checkpoint the RPC no longer holds: an Agave RPC before 4.0 answers
// an empty page, 4.0 and later -32020. Either is a history gap: the window
// below the checkpoint is not dropped, the checkpoint and cursor stay and the
// vault is unhealthy. Once the history is served again, everything is
// observed in order.
func TestScanPrunedPageCheckpointIsAGap(t *testing.T) {
	for _, agave4 := range []bool{false, true} {
		t.Run(fmt.Sprintf("agave4=%v", agave4), func(t *testing.T) {
			f, cp := prunedCheckpointFixture(t, agave4)
			for pass := 0; pass < 2; pass++ {
				f.advance()
				require.True(t, f.client.scanner.scan())
				require.Empty(t, f.drain())
				require.False(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
				st := f.status(t)
				require.Equal(t, sigM(0), st.LastSignature)
				require.Equal(t, cp, st.PageCheckpoints)
			}

			f.sigs.mu.Lock()
			f.sigs.sigs = backlog(0, 31)
			f.sigs.untilFail = false
			f.sigs.beforeFail = false
			f.sigs.mu.Unlock()
			f.setFloor(1)
			var observed []string
			for pass := 0; pass < 10 && !f.client.scanner.IsVaultHealthy(f.vault.addr); pass++ {
				f.advance()
				f.client.scanner.scan()
				observed = append(observed, f.drain()...)
			}
			require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
			require.Equal(t, sigRange(1, 31), observed)
		})
	}
}

// The history floor belongs to the RPC: one read per pass for all vaults,
// only when a listing needs it, and only after every vault's listing.
func TestScanHistoryFloorReadOncePerPass(t *testing.T) {
	f := newScanFixture(t)
	vaults := map[string]*chainSigs{f.vault.addr: f.sigs}
	order := []string{f.vault.addr}
	for i := 0; i < 2; i++ {
		v := newTestVault(t, fmt.Sprintf("floor-vault-%d", i))
		f.client.pubkeyMgr.AddPubKey(v.secp, v.eddsa, false)
		vaults[v.addr] = &chainSigs{vault: v.addr}
		order = append(order, v.addr)
	}
	slowVault := order[2]
	var seqMu sync.Mutex
	var seq []string
	f.m.on("getSignaturesForAddress", func(p []json.RawMessage) string {
		var addr string
		_ = json.Unmarshal(p[0], &addr)
		if addr == slowVault {
			time.Sleep(100 * time.Millisecond)
		}
		seqMu.Lock()
		seq = append(seq, "list")
		seqMu.Unlock()
		if cs := vaults[addr]; cs != nil {
			return cs.handler(p)
		}
		return result("[]")
	})
	f.m.on("getFirstAvailableBlock", func([]json.RawMessage) string {
		seqMu.Lock()
		seq = append(seq, "floor")
		seqMu.Unlock()
		return result("1")
	})
	// vault i gets the signature sigN(10*i+n)
	setSigs := func(n int, slot uint64) {
		for i, addr := range order {
			cs := vaults[addr]
			cs.mu.Lock()
			cs.sigs = append([]sigEntry{{sig: sigN(10*i + n), slot: slot}}, cs.sigs...)
			cs.mu.Unlock()
		}
	}
	floorReads := func() int {
		seqMu.Lock()
		defer seqMu.Unlock()
		require.NotEmpty(t, seq)
		require.Equal(t, "floor", seq[len(seq)-1], "floor read after every listing: %v", seq)
		return len(slices.DeleteFunc(slices.Clone(seq), func(e string) bool { return e != "floor" }))
	}

	// no cursor yet: the floor is not needed
	setSigs(1, 901)
	require.True(t, f.client.scanner.scan())
	require.Zero(t, f.m.count("getFirstAvailableBlock"))
	for addr := range vaults {
		require.True(t, f.client.scanner.IsVaultHealthy(addr), addr)
	}
	f.drain()

	for pass := 1; pass <= 2; pass++ {
		setSigs(1+pass, 901+uint64(pass))
		seqMu.Lock()
		seq = nil
		seqMu.Unlock()
		f.advance()
		require.True(t, f.client.scanner.scan())
		require.Equal(t, pass, f.m.count("getFirstAvailableBlock"))
		require.Equal(t, 1, floorReads())
		require.Len(t, f.drain(), len(order))
		for i, addr := range order {
			require.True(t, f.client.scanner.IsVaultHealthy(addr), addr)
			st, err := f.client.storage.GetScanStatus(addr)
			require.NoError(t, err)
			require.Equal(t, sigN(10*i+1+pass), st.LastSignature, addr)
		}
	}
}
