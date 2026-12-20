package tokenlist

import (
	"encoding/json"

	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common/tokenlist/trontokens"
)

var tronTokenListV136 EVMTokenList

func init() {
	if err := json.Unmarshal(trontokens.TRONTokenListRawV136, &tronTokenListV136); err != nil {
		panic(err)
	}
}

// GetTRONTokenList returns the TRC20 tokens of the given network version. TRON
// is added in 1.136.0, so the list is empty before it. Addresses are canonical
// base58check TRON addresses (case-sensitive).
func GetTRONTokenList(version semver.Version) EVMTokenList {
	switch {
	case version.GTE(semver.MustParse("1.136.0")):
		return tronTokenListV136
	default:
		return EVMTokenList{}
	}
}
