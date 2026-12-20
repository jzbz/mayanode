package ecdsa

import (
	"testing"
	"time"

	tsslibcommon "gitlab.com/thorchain/tss/tss-lib-private.git/v3/common"
	btss "gitlab.com/thorchain/tss/tss-lib-private.git/v3/tss"

	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/blame"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/common"
)

// TestProcessKeySignTimeoutBeforeFirstMessage covers a keysign that times out
// before the local party produced any message, there is no last message to
// derive blame from so the timeout must be reported as an error.
func TestProcessKeySignTimeoutBeforeFirstMessage(t *testing.T) {
	conf := common.TssConfig{
		KeySignTimeout: time.Millisecond,
	}
	ks := NewTssKeySign("localP2PID", conf, nil, make(chan struct{}), "msgID", nil, nil, nil, 1)

	errCh := make(chan struct{})
	outCh := make(chan btss.Message, 1)
	endCh := make(chan *tsslibcommon.SignatureData, 1)

	result, err := ks.processKeySign(1, errCh, outCh, endCh)
	if err != blame.ErrTssTimeOut {
		t.Fatalf("expected %v, got %v", blame.ErrTssTimeOut, err)
	}
	if result != nil {
		t.Fatalf("expected no signatures, got %v", result)
	}
}
