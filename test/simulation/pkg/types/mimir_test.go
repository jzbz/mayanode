package types

import (
	"errors"
	"strings"
	"testing"
	"time"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/constants"
)

func TestSetMimirSequenceRetryOutwaitsBridgeCache(t *testing.T) {
	if setMimirBroadcastDelay <= constants.MayachainBlockTime {
		t.Fatalf(
			"sequence retry delay %s must exceed bridge cache duration %s",
			setMimirBroadcastDelay,
			constants.MayachainBlockTime,
		)
	}
}

func TestSetMimirRetriesSequenceMismatch(t *testing.T) {
	broadcastErrors := []error{
		errors.New("fail to broadcast to BASEChain,code:32, log:account sequence mismatch"),
		errors.New("incorrect account sequence"),
		nil,
	}
	broadcastCalls := 0
	waitCalls := 0
	expectedTxID := common.TxID("success")

	txID, err := setMimirWithSequenceRetry("HALTCHURNING", func() (common.TxID, error) {
		err := broadcastErrors[broadcastCalls]
		broadcastCalls++
		if err == nil {
			return expectedTxID, nil
		}
		return common.BlankTxID, err
	}, func(delay time.Duration) {
		waitCalls++
		if delay != setMimirBroadcastDelay {
			t.Fatalf("unexpected retry delay: %s", delay)
		}
	})
	if err != nil {
		t.Fatalf("expected retry to succeed: %v", err)
	}
	if txID != expectedTxID {
		t.Fatalf("expected tx ID %s, got %s", expectedTxID, txID)
	}
	if broadcastCalls != 3 {
		t.Fatalf("expected 3 broadcast attempts, got %d", broadcastCalls)
	}
	if waitCalls != 2 {
		t.Fatalf("expected 2 retry delays, got %d", waitCalls)
	}
}

func TestSetMimirDoesNotRetryOtherErrors(t *testing.T) {
	expectedErr := errors.New("connection refused")
	broadcastCalls := 0

	_, err := setMimirWithSequenceRetry("HALTCHURNING", func() (common.TxID, error) {
		broadcastCalls++
		return common.BlankTxID, expectedErr
	}, func(time.Duration) {
		t.Fatal("unexpected retry delay")
	})

	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected original error, got %v", err)
	}
	if broadcastCalls != 1 {
		t.Fatalf("expected one broadcast attempt, got %d", broadcastCalls)
	}
}

func TestSetMimirStopsAfterMaxAttempts(t *testing.T) {
	broadcastCalls := 0
	waitCalls := 0

	_, err := setMimirWithSequenceRetry("HALTCHURNING", func() (common.TxID, error) {
		broadcastCalls++
		return common.BlankTxID, errors.New("account sequence mismatch")
	}, func(time.Duration) {
		waitCalls++
	})

	if err == nil || !strings.Contains(err.Error(), "failed to set HALTCHURNING Mimir after 5 attempts") {
		t.Fatalf("expected retry exhaustion error, got %v", err)
	}
	if broadcastCalls != setMimirBroadcastAttempts {
		t.Fatalf("expected %d broadcast attempts, got %d", setMimirBroadcastAttempts, broadcastCalls)
	}
	if waitCalls != setMimirBroadcastAttempts-1 {
		t.Fatalf("expected %d retry delays, got %d", setMimirBroadcastAttempts-1, waitCalls)
	}
}
