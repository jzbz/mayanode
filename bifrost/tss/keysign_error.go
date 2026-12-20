package tss

import (
	"errors"
	"fmt"

	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/blame"
	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"

	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// ErrNotSelectedForKeysign is returned by a UTXO TSS signable when RemoteSign
// returned no signature and no error, which THORNode's KeySign returns when this
// node was not chosen for the keysign committee (THORNode 5f2141c33e). It is
// defensive: MAYA's KeySign does not return that today. go-tss gives a node
// outside the committee the committee's signature, or an empty response that
// KeySign reports as a KeysignError.
var ErrNotSelectedForKeysign = errors.New("not selected for keysign party")

// KeysignError is a custom error create to include which party to blame
type KeysignError struct {
	Blame types.Blame
}

// NewKeysignError create a new instance of KeysignError
func NewKeysignError(blame types.Blame) KeysignError {
	return KeysignError{
		Blame: blame,
	}
}

// Error implement error interface
func (k KeysignError) Error() string {
	return fmt.Sprintf("fail to complete TSS keysign, reason:%s, round:%s, culprit:%+v", k.Blame.FailReason, k.Blame.Round, k.Blame.BlameNodes)
}

// IsJoinPartyFailure reports whether the keysign failed while forming the
// party, before any TSS round ran (THORNode c69669e840). No signature share
// was produced, so the caller has not signed anything in this attempt.
//
// go-tss reports a join-party failure as TssSyncFail with no round. Every
// member derives the party leader from a hash of the messages, so members that
// built different messages wait on different leaders and all fail this way.
// That split heals only if the members rebuild their messages.
func (k KeysignError) IsJoinPartyFailure() bool {
	return k.Blame.FailReason == blame.TssSyncFail && k.Blame.Round == ""
}

// IsTerminalRound reports whether the keysign failed at the terminal signing
// round for its algo — the round in which each party broadcasts its signature
// share and a full signature can first be reconstructed: secp256k1 KEYSIGN9
// (tss-lib v3) or ed25519 EDDSAKEYSIGN3. A failure here means the outbound may
// be partially signed, so it must be retried from the saved checkpoint rather
// than rescheduled as a fresh keysign (which could mint a second valid
// signature). In v3 the secp256k1 terminal round moved from 7 to 9: the share
// (si) is now revealed in SignRound9Message, while round 7 is only a commitment
// round. Pre-v3 KEYSIGN7 blames are deliberately not accepted — a node running
// v3 only ever emits KEYSIGN9 for its own terminal failures.
// The round is compared as reported. Bifrost reports the short name only once
// the network runs 1.135.0 (keysignBlameRound); before that the chain cannot
// freeze the vault on a terminal-round failure, so the checkpoint retry stays
// off, as on 1.134.
func (k KeysignError) IsTerminalRound() bool {
	return k.Blame.Round == tssMessages.KEYSIGN9 ||
		k.Blame.Round == tssMessages.EDDSAKEYSIGN3
}

// KeysignErrors returns every KeysignError in err's tree, in order. A UTXO tx
// signs its inputs in parallel and collects the errors in a multierror, whose
// order is the order the keysigns finished in. errors.As stops at the first
// KeysignError, which may be an early-round failure ahead of a terminal one.
func KeysignErrors(err error) []KeysignError {
	var found []KeysignError
	var walk func(error)
	walk = func(e error) {
		switch x := e.(type) {
		case nil:
			return
		case KeysignError:
			found = append(found, x)
			return
		case *KeysignError:
			if x != nil {
				found = append(found, *x)
			}
			return
		case interface{ WrappedErrors() []error }: // *multierror.Error
			for _, item := range x.WrappedErrors() {
				walk(item)
			}
			return
		case interface{ Unwrap() []error }: // errors.Join, fmt.Errorf with several %w
			for _, item := range x.Unwrap() {
				walk(item)
			}
			return
		}
		walk(errors.Unwrap(e))
	}
	walk(err)
	return found
}

// HasTerminalRound reports whether any keysign in err's tree failed at the
// terminal round, not only the first one.
func HasTerminalRound(err error) bool {
	for _, ksErr := range KeysignErrors(err) {
		if ksErr.IsTerminalRound() {
			return true
		}
	}
	return false
}
