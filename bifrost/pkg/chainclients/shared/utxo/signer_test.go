package utxo

import (
	"errors"
	"fmt"

	"github.com/hashicorp/go-multierror"
	"github.com/rs/zerolog"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/blame"
	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type JoinPartyTestSuite struct{}

var _ = Suite(&JoinPartyTestSuite{})

// AllJoinPartyFailures decides whether a failed UTXO keysign exposed no signature
// share, so the unsigned tx may be rebuilt (THORNode c69669e840).
func (s *JoinPartyTestSuite) TestAllJoinPartyFailures(c *C) {
	syncFail := tss.NewKeysignError(types.Blame{FailReason: blame.TssSyncFail})
	roundFail := tss.NewKeysignError(types.Blame{FailReason: blame.TssTimeout, Round: tssMessages.KEYSIGN2Unicast})
	wrapped := fmt.Errorf("fail to get witness: %w", fmt.Errorf("cannot sign tx input: %w", syncFail))

	c.Assert(AllJoinPartyFailures(nil, 1), Equals, false)
	c.Assert(AllJoinPartyFailures(syncFail, 1), Equals, false)
	c.Assert(AllJoinPartyFailures(multierror.Append(nil, wrapped), 0), Equals, false)

	c.Assert(AllJoinPartyFailures(multierror.Append(nil, wrapped), 1), Equals, true)
	c.Assert(AllJoinPartyFailures(multierror.Append(nil, wrapped, syncFail), 2), Equals, true)

	// one input signed or was never attempted
	c.Assert(AllJoinPartyFailures(multierror.Append(nil, wrapped), 2), Equals, false)
	// the party formed for one input
	c.Assert(AllJoinPartyFailures(multierror.Append(nil, wrapped, roundFail), 2), Equals, false)
	c.Assert(AllJoinPartyFailures(multierror.Append(nil, wrapped, errors.New("rpc failed")), 2), Equals, false)
}

// AllNotSelectedForKeysign decides whether every input failed with
// ErrNotSelectedForKeysign, so SignTx may stand down (THORNode 5f2141c33e).
func (s *JoinPartyTestSuite) TestAllNotSelectedForKeysign(c *C) {
	notSelected := fmt.Errorf("fail to get witness: %w", fmt.Errorf("cannot sign tx input: %w", tss.ErrNotSelectedForKeysign))
	syncFail := tss.NewKeysignError(types.Blame{FailReason: blame.TssSyncFail})

	c.Assert(AllNotSelectedForKeysign(nil, 1), Equals, false)
	c.Assert(AllNotSelectedForKeysign(tss.ErrNotSelectedForKeysign, 1), Equals, false)
	c.Assert(AllNotSelectedForKeysign(multierror.Append(nil, notSelected), 0), Equals, false)

	c.Assert(AllNotSelectedForKeysign(multierror.Append(nil, notSelected), 1), Equals, true)
	c.Assert(AllNotSelectedForKeysign(multierror.Append(nil, notSelected, tss.ErrNotSelectedForKeysign), 2), Equals, true)

	// one input signed, so this node may have exposed a signature share
	c.Assert(AllNotSelectedForKeysign(multierror.Append(nil, notSelected), 2), Equals, false)
	// mixed errors keep the normal failure handling and blame posting
	c.Assert(AllNotSelectedForKeysign(multierror.Append(nil, notSelected, syncFail), 2), Equals, false)
	c.Assert(AllNotSelectedForKeysign(multierror.Append(nil, notSelected, errors.New("rpc failed")), 2), Equals, false)
	// a not-selected input is not a join-party failure
	c.Assert(AllJoinPartyFailures(multierror.Append(nil, notSelected), 1), Equals, false)
}

type PostKeysignTestSuite struct{}

var _ = Suite(&PostKeysignTestSuite{})

// recordingBridge records the blames posted to MAYAChain.
type recordingBridge struct {
	mayaclient.MayachainBridge
	posted []types.Blame
	err    error
}

func (b *recordingBridge) PostKeysignFailure(blame types.Blame, _ int64, _ string, _ common.Coins, _ common.PubKey) (common.TxID, error) {
	b.posted = append(b.posted, blame)
	return common.BlankTxID, b.err
}

func keysignBlame(round string, nodes ...string) tss.KeysignError {
	blameNodes := make([]types.Node, 0, len(nodes))
	for _, node := range nodes {
		blameNodes = append(blameNodes, types.Node{Pubkey: node})
	}
	return tss.NewKeysignError(types.Blame{FailReason: blame.TssTimeout, Round: round, BlameNodes: blameNodes})
}

// inputErrors joins the keysign errors of a tx's inputs as SignTx does, in the
// order the keysigns finished in.
func inputErrors(errs ...tss.KeysignError) error {
	var merr error
	for _, err := range errs {
		merr = multierror.Append(merr, fmt.Errorf("fail to get witness: %w", fmt.Errorf("fail to tss sign: %w", err)))
	}
	return merr
}

func postBlame(c *C, bridge *recordingBridge, utxoErr error) error {
	err := PostKeysignFailure(bridge, stypes.TxOutItem{Memo: "OUT:ABC"}, zerolog.Nop(), 10, utxoErr)
	c.Assert(err, NotNil)
	return err
}

// One blame is posted per SignTx. A terminal-round failure with blame nodes is
// posted whatever order the input keysigns finished in, as it is the report that
// freezes the vault; an early-round blame is posted only without one.
func (s *PostKeysignTestSuite) TestPostsTerminalBlame(c *C) {
	early := keysignBlame(tssMessages.KEYSIGN2Unicast, "node-a")
	terminal := keysignBlame(tssMessages.KEYSIGN9, "node-b")
	earlyNoBlame := keysignBlame(tssMessages.KEYSIGN2Unicast)
	terminalNoBlame := keysignBlame(tssMessages.KEYSIGN9)

	for _, tc := range []struct {
		name string
		errs []tss.KeysignError
		want types.Blame
	}{
		{"early first", []tss.KeysignError{early, terminal}, terminal.Blame},
		{"terminal first", []tss.KeysignError{terminal, early}, terminal.Blame},
		{"early without blame first", []tss.KeysignError{earlyNoBlame, terminal}, terminal.Blame},
		{"terminal without blame first", []tss.KeysignError{terminalNoBlame, early}, early.Blame},
	} {
		bridge := &recordingBridge{}
		err := postBlame(c, bridge, inputErrors(tc.errs...))
		c.Assert(bridge.posted, DeepEquals, []types.Blame{tc.want}, Commentf(tc.name))
		c.Assert(err, Not(ErrorMatches), "(?s).*fail to sign UTXO.*", Commentf(tc.name))
	}
}

// Without a blame node nothing is posted, as before.
func (s *PostKeysignTestSuite) TestNoBlameNodes(c *C) {
	bridge := &recordingBridge{}
	err := postBlame(c, bridge, inputErrors(keysignBlame(tssMessages.KEYSIGN9), keysignBlame(tssMessages.KEYSIGN2Unicast)))
	c.Assert(bridge.posted, HasLen, 0)
	c.Assert(err, ErrorMatches, "(?s).*fail to sign UTXO.*")
	c.Assert(tss.HasTerminalRound(err), Equals, true)
}

// A failed post keeps every keysign error, so the signer still sees the terminal round.
func (s *PostKeysignTestSuite) TestPostFailureKeepsErrors(c *C) {
	bridge := &recordingBridge{err: errors.New("mayanode unavailable")}
	err := postBlame(c, bridge, inputErrors(keysignBlame(tssMessages.KEYSIGN2Unicast, "node-a"), keysignBlame(tssMessages.KEYSIGN9, "node-b")))
	c.Assert(bridge.posted, HasLen, 1)
	c.Assert(err, ErrorMatches, "(?s).*fail to post keysign failure.*mayanode unavailable.*")
	c.Assert(tss.HasTerminalRound(err), Equals, true)
}

// Two terminal blames post the same report in either order, so nodes that saw
// the same failures do not split their votes.
func (s *PostKeysignTestSuite) TestTieBreakIgnoresOrder(c *C) {
	first := keysignBlame(tssMessages.KEYSIGN9, "node-c", "node-b")
	second := keysignBlame(tssMessages.KEYSIGN9, "node-d")
	for _, errs := range [][]tss.KeysignError{{first, second}, {second, first}} {
		bridge := &recordingBridge{}
		_ = postBlame(c, bridge, inputErrors(errs...))
		c.Assert(bridge.posted, DeepEquals, []types.Blame{first.Blame})
	}
}
