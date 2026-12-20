package solana

import (
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
)

// migrationFixture is a scan fixture with a second vault and a transfer of
// 1 SOL from the first vault to the second one. Both vaults list sig when
// listed (and failB is false for the second one).
type migrationFixture struct {
	*scanFixture
	vaultB testVault
	sigsA  []sigEntry
	sigsB  []sigEntry
	failB  bool
}

func newMigrationFixture(t *testing.T) *migrationFixture {
	f := &migrationFixture{scanFixture: newScanFixture(t)}
	f.vaultB = newTestVault(t, "scan-vault-b")
	f.client.pubkeyMgr.AddPubKey(f.vaultB.secp, f.vaultB.eddsa, false)
	f.m.on("getSignaturesForAddress", func(p []json.RawMessage) string {
		var addr string
		_ = json.Unmarshal(p[0], &addr)
		cs := &chainSigs{vault: addr}
		switch addr {
		case f.vault.addr:
			cs.sigs = f.sigsA
		case f.vaultB.addr:
			if f.failB {
				return rpcError(-32000, "boom")
			}
			cs.sigs = f.sigsB
		}
		return cs.handler(p)
	})
	f.m.on("getTransaction", func(p []json.RawMessage) string {
		var sig string
		_ = json.Unmarshal(p[0], &sig)
		// the canonical outbound shape: A signs and pays the fee
		return result(fmt.Sprintf(`{"slot":10,"meta":{"err":null,"fee":5000,"preBalances":[10000000000,0,1,1],"postBalances":[8999995000,1000000000,1,1],"loadedAddresses":{"writable":[],"readonly":[]}},"transaction":{"signatures":[%q],"message":{"header":{"numRequiredSignatures":1,"numReadonlySignedAccounts":0,"numReadonlyUnsignedAccounts":2},"accountKeys":[%q,%q,%q,%q],"instructions":[{"programIdIndex":2,"accounts":[0,1],"data":%q},{"programIdIndex":3,"accounts":[0],"data":%q}]}}}`,
			sig, f.vault.addr, f.vaultB.addr, tSystemProgram, tMemoV2, transferData(1_000_000_000), memoData("MIGRATE:10")))
	})
	return f
}

func (f *migrationFixture) drainItems() []*stypes.TxInItem {
	var out []*stypes.TxInItem
	for {
		select {
		case txIn := <-f.queue:
			out = append(out, txIn.TxArray...)
		default:
			return out
		}
	}
}

func (f *migrationFixture) cursor(t *testing.T, addr string) string {
	st, err := f.client.storage.GetScanStatus(addr)
	require.NoError(t, err)
	return st.LastSignature
}

// During a churn the retiring vault A and the new vault B both list the A -> B
// migration, and both report it: the observer keeps one copy on its deck (a
// second vote would cost an observe slash point) and acks both reports once
// that deck is saved, so both cursors move past the signature.
func TestScanVaultToVaultReportedByBothVaults(t *testing.T) {
	f := newMigrationFixture(t)
	f.sigsA = []sigEntry{{sig: sigN(1), slot: 901}}
	f.sigsB = f.sigsA

	require.True(t, f.client.scanner.scan())
	items := f.drainItems()
	require.Len(t, items, 2)
	require.True(t, items[0].Equals(items[1]), "both vaults report the same observation")
	require.Equal(t, sigN(1), items[0].Tx)
	require.Equal(t, f.vault.addr, items[0].Sender)
	require.Equal(t, f.vaultB.addr, items[0].To)
	require.Equal(t, []string{sigN(1)}, f.savedReports())
	require.Equal(t, sigN(1), f.cursor(t, f.vault.addr))
	require.Equal(t, sigN(1), f.cursor(t, f.vaultB.addr))
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	require.True(t, f.client.scanner.IsVaultHealthy(f.vaultB.addr))
}

// The second vault may only list the signature in the next pass (its listing
// failed in the first one): it reports it then, and its cursor moves once the
// observer acked the report it drops as a duplicate.
func TestScanVaultToVaultReportedByBothVaultsAcrossPasses(t *testing.T) {
	f := newMigrationFixture(t)
	f.sigsA = []sigEntry{{sig: sigN(1), slot: 901}}
	f.sigsB = f.sigsA
	f.failB = true

	require.True(t, f.client.scanner.scan())
	items := f.drainItems()
	require.Len(t, items, 1)
	require.Equal(t, sigN(1), items[0].Tx)
	require.False(t, f.client.scanner.IsVaultHealthy(f.vaultB.addr))

	f.failB = false
	f.sigsA = []sigEntry{{sig: sigN(2), slot: 1001}, {sig: sigN(1), slot: 901}}
	f.advance()
	require.True(t, f.client.scanner.scan())
	items = f.drainItems()
	require.Len(t, items, 2)
	require.ElementsMatch(t, []string{sigN(1), sigN(2)}, []string{items[0].Tx, items[1].Tx})
	require.Equal(t, []string{sigN(1), sigN(2)}, f.savedReports())
	require.Equal(t, sigN(2), f.cursor(t, f.vault.addr))
	require.Equal(t, sigN(1), f.cursor(t, f.vaultB.addr))
	require.True(t, f.client.scanner.IsVaultHealthy(f.vaultB.addr))
}

// A failed deck save of the migration report keeps it retryable: the vault
// whose save failed keeps its cursor and reports it again, and the deck still
// holds it once across both vaults and a restart.
func TestScanVaultToVaultReportedAgainAfterDeckSaveFailed(t *testing.T) {
	f := newMigrationFixture(t)
	f.sigsA = []sigEntry{{sig: sigN(1), slot: 901}}
	f.sigsB = f.sigsA
	f.saveErrs.Store(1)

	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(1)}, f.savedReports(), "the duplicate's save holds the first report")
	require.NotEqual(t, f.client.scanner.IsVaultHealthy(f.vault.addr), f.client.scanner.IsVaultHealthy(f.vaultB.addr),
		"only the vault whose save failed keeps its cursor")
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(1)}, f.savedReports())
	require.Equal(t, sigN(1), f.cursor(t, f.vault.addr))
	require.Equal(t, sigN(1), f.cursor(t, f.vaultB.addr))
	require.True(t, f.client.scanner.IsVaultHealthy(f.vault.addr))
	require.True(t, f.client.scanner.IsVaultHealthy(f.vaultB.addr))

	f.drainItems()
	f.reloadScanner(t)
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Empty(t, f.drainItems())
	require.Equal(t, []string{sigN(1)}, f.savedReports())
}

// depositFixture: a user deposit to vault B that also lists the old vault A
// (f.vault) among its account keys, so the scans of both vaults list sig. B
// lists its signatures only once the observer received A's report, so A
// reports first, and the observer saves the deck holding A's report only once
// B fetched the transaction and acted on it (a delayed save).
type depositFixture struct {
	*scanFixture
	vaultB   testVault
	sig      string
	aQueued  chan struct{}
	bFetched chan struct{}
	fetches  atomic.Int32
	aOnce    sync.Once
	saveOnce sync.Once
}

func newDepositFixture(t *testing.T) *depositFixture {
	f := &depositFixture{scanFixture: newScanFixture(t), sig: sigN(1)}
	f.vaultB = newTestVault(t, "scan-vault-b")
	f.client.pubkeyMgr.AddPubKey(f.vaultB.secp, f.vaultB.eddsa, false)
	f.aQueued = make(chan struct{})
	f.bFetched = make(chan struct{})
	sigs := []sigEntry{{sig: f.sig, slot: 901}}
	f.m.on("getSignaturesForAddress", func(p []json.RawMessage) string {
		var addr string
		_ = json.Unmarshal(p[0], &addr)
		if addr == f.vaultB.addr {
			select {
			case <-f.aQueued:
			case <-time.After(5 * time.Second):
			}
		}
		cs := &chainSigs{vault: addr}
		if addr == f.vault.addr || addr == f.vaultB.addr {
			cs.sigs = sigs
		}
		return cs.handler(p)
	})
	f.m.on("getTransaction", func(p []json.RawMessage) string {
		var sig string
		_ = json.Unmarshal(p[0], &sig)
		if f.fetches.Add(1) == 2 {
			close(f.bFetched) // the first fetch is A's, the second B's
		}
		// user -> B, A referenced as a read-only account key
		return result(fmt.Sprintf(`{"slot":10,"meta":{"err":null,"fee":5000,"loadedAddresses":{"writable":[],"readonly":[]}},"transaction":{"signatures":[%q],"message":{"accountKeys":[%q,%q,%q,%q,%q],"instructions":[{"programIdIndex":2,"accounts":[0,1,4],"data":%q},{"programIdIndex":3,"accounts":[0],"data":%q}]}}}`,
			sig, tSender, f.vaultB.addr, tSystemProgram, tMemoV2, f.vault.addr, transferData(1_000_000_000), memoData("=:BTC.BTC:bc1qtest")))
	})
	f.beforeSave = func(stypes.TxIn) {
		f.saveOnce.Do(func() {
			f.releaseB()
			select {
			case <-f.bFetched:
			case <-time.After(5 * time.Second):
			}
			// let B act on it: report it (and wait for this save), or skip
			// it and move its cursor
			for deadline := time.Now().Add(300 * time.Millisecond); time.Now().Before(deadline) && f.cursor(f.vaultB.addr) != f.sig; {
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
	return f
}

// releaseB lets B list its signatures: the observer received A's report.
func (f *depositFixture) releaseB() {
	f.aOnce.Do(func() { close(f.aQueued) })
}

func (f *depositFixture) cursor(addr string) string {
	st, _ := f.client.storage.GetScanStatus(addr) // not found: never saved
	return st.LastSignature
}

// restartWithoutA retires the old vault A (it leaves the scan set), then
// restarts the node: only the saved deck and the saved cursors are kept.
func (f *depositFixture) restartWithoutA(t *testing.T) {
	f.client.pubkeyMgr.RemovePubKey(f.vault.secp)
	f.crashed.Store(false)
	f.reloadScanner(t)
	f.advance()
}

// Review (sol_scanner.go:478): A reports the deposit, the observer's delayed
// save of that deck fails, A leaves the scan set and the node restarts. B
// reported the deposit too and moved its cursor only once the observer saved
// the deck holding it, so the deposit is on the deck exactly once.
func TestScanDuplicateReportWaitsForFailedSave(t *testing.T) {
	f := newDepositFixture(t)
	f.saveErrs.Store(1)

	require.True(t, f.client.scanner.scan())
	require.Empty(t, f.cursor(f.vault.addr), "A moved its cursor past a report whose save failed")
	require.Equal(t, f.sig, f.cursor(f.vaultB.addr))

	f.restartWithoutA(t)
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{f.vaultB.addr}, f.client.scanner.vaultAddresses())
	require.Equal(t, []string{f.sig}, f.savedReports(), "deposit to B not on the deck exactly once after the restart")
	require.Equal(t, f.sig, f.cursor(f.vaultB.addr))
}

// The same with a crash before the observer saved anything: neither vault
// moves its cursor, and after the restart B reports the deposit again.
func TestScanDuplicateReportWaitsForCrashBeforeSave(t *testing.T) {
	f := newDepositFixture(t)
	f.crashed.Store(true)
	stop := make(chan struct{})
	f.client.scanner.stopChan = stop
	done := make(chan struct{})
	go func() { defer close(done); f.client.scanner.scan() }()

	// wait until both vault scans are past the transaction: A's and B's
	// reports are on the queue, or B skipped the deposit and moved its cursor
	received := 0
	deadline := time.After(10 * time.Second)
	for received < 2 && f.cursor(f.vaultB.addr) != f.sig {
		select {
		case <-f.queue:
			received++
			f.releaseB()
		case <-time.After(10 * time.Millisecond):
		case <-deadline:
			t.Fatal("vault scans did not reach the transaction")
		}
	}
	close(stop) // the node dies before the deck is saved
	<-done
	require.Empty(t, f.cursor(f.vault.addr))
	require.Empty(t, f.cursor(f.vaultB.addr), "B moved its cursor past a deposit nobody saved")

	f.restartWithoutA(t)
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{f.sig}, f.savedReports(), "deposit to B never reported after the crash and restart")
	require.Equal(t, f.sig, f.cursor(f.vaultB.addr))
}

// Without failures both vaults report the deposit, the deck holds it once and
// both cursors move.
func TestScanDuplicateReportHappyPath(t *testing.T) {
	f := newDepositFixture(t)
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{f.sig, f.sig}, f.drain())
	require.Equal(t, []string{f.sig}, f.savedReports())
	require.Equal(t, f.sig, f.cursor(f.vault.addr))
	require.Equal(t, f.sig, f.cursor(f.vaultB.addr))
}
