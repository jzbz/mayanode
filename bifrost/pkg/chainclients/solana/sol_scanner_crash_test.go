package solana

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The observer saves a report to its deck only after it received it. A crash
// in between must not lose the report: the vault cursor stays before the
// signature, so the scanner of the restarted node reports it again.
func TestScanReportedAgainAfterCrashBeforeDeckSaved(t *testing.T) {
	f := newScanFixture(t)
	f.sigs.sigs = []sigEntry{{sig: sigN(1), slot: 901}}
	stop := make(chan struct{})
	f.client.scanner.stopChan = stop
	f.crashed.Store(true)

	done := make(chan struct{})
	go func() {
		defer close(done)
		f.client.scanner.scan()
	}()
	// the observer receives the report, then the node crashes before the
	// deck is saved
	select {
	case txIn := <-f.queue:
		require.Equal(t, sigN(1), txIn.TxArray[0].Tx)
	case <-time.After(5 * time.Second):
		t.Fatal("report not received")
	}
	close(stop)
	<-done
	st, _ := f.client.storage.GetScanStatus(f.vault.addr)
	require.Empty(t, st.LastSignature, "cursor moved past a report not on the deck")

	f.crashed.Store(false)
	f.reloadScanner(t)
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(1)}, f.drain())
	require.Equal(t, sigN(1), f.status(t).LastSignature)
}

// A failed deck save keeps the report retryable: the next pass reports the
// signature again instead of moving the cursor past it, so after a restart
// the report is on the deck and nothing is lost.
func TestScanReportedAgainAfterDeckSaveFailed(t *testing.T) {
	f := newScanFixture(t)
	f.sigs.sigs = []sigEntry{{sig: sigN(1), slot: 901}}
	f.saveErrs.Store(1)

	f.client.scanner.scan()
	require.Equal(t, []string{sigN(1)}, f.drain())
	st, _ := f.client.storage.GetScanStatus(f.vault.addr)
	require.Empty(t, st.LastSignature, "cursor moved past a report whose save failed")
	require.False(t, f.client.scanner.IsVaultHealthy(f.vault.addr))

	// the retry reports it again, and the cursor moves once it is saved
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Equal(t, []string{sigN(1)}, f.drain(), "failed report not retried")
	require.Equal(t, sigN(1), f.status(t).LastSignature)
	require.Equal(t, []string{sigN(1)}, f.savedReports())

	// a restart reports nothing again: the saved deck holds the report
	f.reloadScanner(t)
	f.advance()
	require.True(t, f.client.scanner.scan())
	require.Empty(t, f.drain())
	require.Equal(t, sigN(1), f.status(t).LastSignature)
	require.Equal(t, []string{sigN(1)}, f.savedReports())
}
