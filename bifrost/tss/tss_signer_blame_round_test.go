package tss

import (
	"errors"
	"testing"
	"time"

	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/blame"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/keysign"
	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	"gitlab.com/mayachain/mayanode/common"
)

type versionBridge struct {
	mayaclient.MayachainBridge
	version semver.Version
}

func (b versionBridge) GetMayachainVersion() (semver.Version, error) { return b.version, nil }

// terminalFailSigner fails every keysign in the tss-lib v3 terminal round,
// reporting the round under its fully qualified message name.
type terminalFailSigner struct{}

func (terminalFailSigner) KeySign(keysign.Request) (keysign.Response, error) {
	return keysign.Response{
		Status: 2,
		Blame: blame.Blame{
			FailReason: blame.TssTimeout,
			Round:      "binance.tsslib.ecdsa.signing.SignRound9Message",
			BlameNodes: []blame.Node{{Pubkey: "culprit"}},
		},
	}, nil
}

// Before the network runs 1.135.0 bifrost reports the round as 1.134 does and
// does not start a terminal-round retry; from 1.135.0 it reports KEYSIGN9 and
// treats the failure as terminal.
func TestKeysignBlameRoundAndTerminalRetryFollowNetworkVersion(t *testing.T) {
	for _, tc := range []struct {
		version  string
		round    string
		terminal bool
	}{
		{"1.134.0", "binance.tsslib.ecdsa.signing.SignRound9Message", false},
		{"1.135.0", tssMessages.KEYSIGN9, true},
	} {
		signer, err := NewKeySign(terminalFailSigner{}, versionBridge{version: semver.MustParse(tc.version)})
		if err != nil {
			t.Fatal(err)
		}
		task := &tssKeySignTask{PoolPubKey: "vault", Algo: common.SigningAlgoSecp256k1, Height: 120, Msg: "digest", Resp: make(chan tssKeySignResult, 1)}
		signer.wg.Add(1) // toLocalTSSSigner releases it
		signer.toLocalTSSSigner("vault", common.SigningAlgoSecp256k1, []*tssKeySignTask{task})
		select {
		case resp := <-task.Resp:
			var ksErr KeysignError
			if !errors.As(resp.Err, &ksErr) {
				t.Fatalf("%s: want a KeysignError, got %v", tc.version, resp.Err)
			}
			if ksErr.Blame.Round != tc.round {
				t.Fatalf("%s: blame round %q, want %q", tc.version, ksErr.Blame.Round, tc.round)
			}
			if ksErr.IsTerminalRound() != tc.terminal {
				t.Fatalf("%s: terminal %v, want %v", tc.version, ksErr.IsTerminalRound(), tc.terminal)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: no keysign result", tc.version)
		}
	}
}
