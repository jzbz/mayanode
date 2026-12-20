package types

import (
	. "gopkg.in/check.v1"

	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	"gitlab.com/mayachain/mayanode/common"
)

type TssRoundNormalizerSuite struct{}

var _ = Suite(&TssRoundNormalizerSuite{})

func (s *TssRoundNormalizerSuite) TestCanonicalTssRound(c *C) {
	testCases := []struct {
		round    string
		algo     common.SigningAlgo
		expected string
	}{
		// fully qualified tss-lib v3 names, algorithm inferred from the name
		{"binance.tsslib.ecdsa.signing.SignRound1Message1", "", tssMessages.KEYSIGN1aUnicast},
		{"binance.tsslib.ecdsa.signing.SignRound7Message", "", tssMessages.KEYSIGN7},
		{"binance.tsslib.ecdsa.signing.SignRound8Message", "", tssMessages.KEYSIGN8},
		{"binance.tsslib.ecdsa.signing.SignRound9Message", "", tssMessages.KEYSIGN9},
		{"binance.tsslib.ecdsa.keygen.KGRound2Message1", "", tssMessages.KEYGEN2aUnicast},
		{"binance.tsslib.eddsa.signing.SignRound3Message", "", tssMessages.EDDSAKEYSIGN3},
		{"binance.tsslib.eddsa.keygen.KGRound1Message", "", tssMessages.EDDSAKEYGEN1},
		// fully qualified names with an explicit algorithm
		{"binance.tsslib.ecdsa.signing.SignRound9Message", common.SigningAlgoSecp256k1, tssMessages.KEYSIGN9},
		{"binance.tsslib.eddsa.signing.SignRound3Message", common.SigningAlgoEd25519, tssMessages.EDDSAKEYSIGN3},
		// short constants are left as they are
		{tssMessages.KEYSIGN9, "", tssMessages.KEYSIGN9},
		{tssMessages.KEYSIGN9, common.SigningAlgoSecp256k1, tssMessages.KEYSIGN9},
		{tssMessages.EDDSAKEYSIGN3, "", tssMessages.EDDSAKEYSIGN3},
		{tssMessages.EDDSAKEYSIGN3, common.SigningAlgoEd25519, tssMessages.EDDSAKEYSIGN3},
		// empty and unknown names
		{"", common.SigningAlgoSecp256k1, ""},
		{"SignRound10Message", "", "SignRound10Message"},
		{"binance.tsslib.ecdsa.signing.Unknown", "", "binance.tsslib.ecdsa.signing.Unknown"},
	}
	for _, tc := range testCases {
		c.Check(CanonicalTssRound(tc.round, tc.algo), Equals, tc.expected, Commentf("round %q algo %q", tc.round, tc.algo))
	}
}
