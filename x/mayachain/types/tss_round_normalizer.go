package types

import (
	"strings"

	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	"gitlab.com/mayachain/mayanode/common"
)

// CanonicalTssRound normalizes a raw TSS round name into the short constants of
// the messages package. tss-lib v3 names messages by their fully qualified proto
// type (e.g. "binance.tsslib.ecdsa.signing.SignRound9Message"), and the keysign
// blame round is taken from that type, so without normalization the terminal
// round checks never match. When algo is empty it is inferred from the raw name
// where possible; unknown names are returned unchanged.
func CanonicalTssRound(round string, algo common.SigningAlgo) string {
	if round == "" {
		return ""
	}

	switch {
	case strings.Contains(round, ".eddsa."):
		if algo == "" {
			algo = common.SigningAlgoEd25519
		}
	case strings.Contains(round, ".ecdsa."):
		if algo == "" {
			algo = common.SigningAlgoSecp256k1
		}
	}

	switch algo {
	case common.SigningAlgoSecp256k1:
		return canonicalSecp256k1TssRound(round)
	case common.SigningAlgoEd25519:
		return canonicalEd25519TssRound(round)
	default:
		return round
	}
}

// canonicalSecp256k1TssRound maps secp256k1 tss-lib message names to the short
// round constants.
func canonicalSecp256k1TssRound(round string) string {
	switch {
	case round == tssMessages.KEYGEN1 || strings.HasSuffix(round, "KGRound1Message"):
		return tssMessages.KEYGEN1
	case round == tssMessages.KEYGEN2aUnicast || strings.HasSuffix(round, "KGRound2Message1"):
		return tssMessages.KEYGEN2aUnicast
	case round == tssMessages.KEYGEN2b || strings.HasSuffix(round, "KGRound2Message2"):
		return tssMessages.KEYGEN2b
	case round == tssMessages.KEYGEN3 || strings.HasSuffix(round, "KGRound3Message"):
		return tssMessages.KEYGEN3
	case round == tssMessages.KEYSIGN1aUnicast || strings.HasSuffix(round, "SignRound1Message1"):
		return tssMessages.KEYSIGN1aUnicast
	case round == tssMessages.KEYSIGN1b || strings.HasSuffix(round, "SignRound1Message2"):
		return tssMessages.KEYSIGN1b
	case round == tssMessages.KEYSIGN2Unicast || strings.HasSuffix(round, "SignRound2Message"):
		return tssMessages.KEYSIGN2Unicast
	case round == tssMessages.KEYSIGN3 || strings.HasSuffix(round, "SignRound3Message"):
		return tssMessages.KEYSIGN3
	case round == tssMessages.KEYSIGN4 || strings.HasSuffix(round, "SignRound4Message"):
		return tssMessages.KEYSIGN4
	case round == tssMessages.KEYSIGN5 || strings.HasSuffix(round, "SignRound5Message"):
		return tssMessages.KEYSIGN5
	case round == tssMessages.KEYSIGN6 || strings.HasSuffix(round, "SignRound6Message"):
		return tssMessages.KEYSIGN6
	case round == tssMessages.KEYSIGN7 || strings.HasSuffix(round, "SignRound7Message"):
		return tssMessages.KEYSIGN7
	case round == tssMessages.KEYSIGN8 || strings.HasSuffix(round, "SignRound8Message"):
		return tssMessages.KEYSIGN8
	case round == tssMessages.KEYSIGN9 || strings.HasSuffix(round, "SignRound9Message"):
		return tssMessages.KEYSIGN9
	default:
		return round
	}
}

// canonicalEd25519TssRound maps ed25519 tss-lib message names to the short
// round constants.
func canonicalEd25519TssRound(round string) string {
	switch {
	case round == tssMessages.EDDSAKEYGEN1 || strings.HasSuffix(round, "KGRound1Message"):
		return tssMessages.EDDSAKEYGEN1
	case round == tssMessages.EDDSAKEYGEN2a || strings.HasSuffix(round, "KGRound2Message1"):
		return tssMessages.EDDSAKEYGEN2a
	case round == tssMessages.EDDSAKEYGEN2b || strings.HasSuffix(round, "KGRound2Message2"):
		return tssMessages.EDDSAKEYGEN2b
	case round == tssMessages.EDDSAKEYSIGN1 || strings.HasSuffix(round, "SignRound1Message"):
		return tssMessages.EDDSAKEYSIGN1
	case round == tssMessages.EDDSAKEYSIGN2 || strings.HasSuffix(round, "SignRound2Message"):
		return tssMessages.EDDSAKEYSIGN2
	case round == tssMessages.EDDSAKEYSIGN3 || strings.HasSuffix(round, "SignRound3Message"):
		return tssMessages.EDDSAKEYSIGN3
	default:
		return round
	}
}
