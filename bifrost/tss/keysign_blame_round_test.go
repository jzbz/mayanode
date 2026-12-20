package tss

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	"gitlab.com/mayachain/mayanode/common"
)

type KeysignBlameRoundSuite struct{}

var _ = Suite(&KeysignBlameRoundSuite{})

// Before 1.135.0 the reported round keeps the tss-lib name, as 1.134 bifrosts
// report it, so the pre-1.135 handlers keep rejecting full-name blames during
// the rollout; from 1.135.0 it is normalized.
func (s *KeysignBlameRoundSuite) TestKeysignBlameRoundFollowsNetworkVersion(c *C) {
	full := "binance.tsslib.ecdsa.signing.SignRound7Message"
	c.Assert(keysignBlameRound(full, common.SigningAlgoSecp256k1, semver.MustParse("1.134.0")), Equals, full)
	c.Assert(keysignBlameRound(full, common.SigningAlgoSecp256k1, semver.Version{}), Equals, full)
	c.Assert(keysignBlameRound(full, common.SigningAlgoSecp256k1, semver.MustParse("1.135.0")), Equals, tssMessages.KEYSIGN7)
	c.Assert(keysignBlameRound("binance.tsslib.ecdsa.signing.SignRound9Message", common.SigningAlgoSecp256k1, semver.MustParse("1.136.0")), Equals, tssMessages.KEYSIGN9)
	c.Assert(keysignBlameRound(tssMessages.KEYSIGN1aUnicast, common.SigningAlgoSecp256k1, semver.MustParse("1.134.0")), Equals, tssMessages.KEYSIGN1aUnicast)
}
