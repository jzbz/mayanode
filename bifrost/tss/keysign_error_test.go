package tss

import (
	"errors"
	"fmt"

	"github.com/hashicorp/go-multierror"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/blame"
	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
	. "gopkg.in/check.v1"
)

type KeysignErrorSuite struct{}

var _ = Suite(&KeysignErrorSuite{})

// TestIsTerminalRound guards terminal-round detection for both algos. The
// signature share is broadcast in the final signing round, so a failure there
// must be caught to trigger the checkpoint retry (rather than a fresh
// reschedule that could produce a second valid signature). In v3 the secp256k1
// terminal round moved from 7 to 9, so only KEYSIGN9 (ECDSA) and EDDSAKEYSIGN3
// (EdDSA) are terminal; earlier rounds — including the old secp256k1 terminal
// round 7, now merely a commitment round — must not be.
func (s *KeysignErrorSuite) TestIsTerminalRound(c *C) {
	for _, round := range []string{
		tssMessages.KEYSIGN9,      // secp256k1 terminal round (v3)
		tssMessages.EDDSAKEYSIGN3, // ed25519 terminal round
	} {
		ksErr := NewKeysignError(types.Blame{Round: round})
		c.Check(ksErr.IsTerminalRound(), Equals, true,
			Commentf("round %q must be treated as terminal", round))
	}

	// Non-terminal rounds must not trigger the checkpoint-retry path.
	for _, round := range []string{
		tssMessages.KEYSIGN7, // old secp256k1 terminal round; only a commitment round in v3
		tssMessages.KEYSIGN8,
		tssMessages.KEYSIGN6,
		tssMessages.KEYSIGN1aUnicast,
		tssMessages.EDDSAKEYSIGN2, // ed25519 non-terminal
		tssMessages.EDDSAKEYSIGN1,
		// fully qualified names are only reported before 1.135.0, where the
		// chain cannot freeze the vault, so they must not start a terminal retry
		"binance.tsslib.ecdsa.signing.SignRound9Message",
		"binance.tsslib.eddsa.signing.SignRound3Message",
		"binance.tsslib.ecdsa.signing.SignRound7Message",
		"binance.tsslib.ecdsa.signing.SignRound8Message",
		"binance.tsslib.eddsa.signing.SignRound2Message",
		"", // no round recorded (e.g. pre-round failure)
	} {
		ksErr := NewKeysignError(types.Blame{Round: round})
		c.Check(ksErr.IsTerminalRound(), Equals, false,
			Commentf("round %q must not be treated as terminal", round))
	}
}

// TestIsJoinPartyFailure: only a sync failure before any round ran means the
// keysign party never formed (THORNode c69669e840).
func (s *KeysignErrorSuite) TestIsJoinPartyFailure(c *C) {
	for _, tc := range []struct {
		reason string
		round  string
		want   bool
	}{
		{blame.TssSyncFail, "", true},
		{blame.TssSyncFail, tssMessages.KEYSIGN2Unicast, false},
		{blame.TssTimeout, tssMessages.KEYSIGN2Unicast, false},
		{blame.TssTimeout, "", false},
		{blame.TssTimeout, tssMessages.KEYSIGN9, false},
		{blame.InternalError, "", false},
	} {
		ksErr := NewKeysignError(types.Blame{FailReason: tc.reason, Round: tc.round})
		c.Check(ksErr.IsJoinPartyFailure(), Equals, tc.want, Commentf("%q %q", tc.reason, tc.round))
	}
}

// KeysignErrors finds every KeysignError of a UTXO tx's inputs, whatever order
// the keysigns finished in, and HasTerminalRound sees a terminal failure that is
// not the first one.
func (s *KeysignErrorSuite) TestKeysignErrorsWalksAll(c *C) {
	early := NewKeysignError(types.Blame{
		FailReason: blame.TssTimeout, Round: tssMessages.KEYSIGN2Unicast,
		BlameNodes: []types.Node{{Pubkey: "node-a"}},
	})
	terminal := NewKeysignError(types.Blame{
		FailReason: blame.TssTimeout, Round: tssMessages.KEYSIGN9,
		BlameNodes: []types.Node{{Pubkey: "node-b"}},
	})
	input := func(err error) error {
		return fmt.Errorf("fail to get witness: %w", fmt.Errorf("fail to tss sign: %w", err))
	}

	for _, errs := range [][]error{
		{input(early), input(terminal)},
		{input(terminal), input(early)},
	} {
		joined := fmt.Errorf("fail to sign the message: %w", multierror.Append(nil, errs...))
		found := KeysignErrors(joined)
		c.Assert(found, HasLen, 2)
		c.Assert(HasTerminalRound(joined), Equals, true)
		c.Assert(HasTerminalRound(errors.Join(errs...)), Equals, true)
	}

	c.Assert(KeysignErrors(nil), HasLen, 0)
	c.Assert(KeysignErrors(errors.New("rpc failed")), HasLen, 0)
	c.Assert(HasTerminalRound(multierror.Append(nil, input(early), errors.New("rpc failed"))), Equals, false)
	c.Assert(KeysignErrors(&terminal), DeepEquals, []KeysignError{terminal})
}
