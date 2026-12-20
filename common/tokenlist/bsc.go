package tokenlist

import (
	"encoding/json"

	"github.com/blang/semver"

	"gitlab.com/mayachain/mayanode/common/tokenlist/bsctokens"
)

var bscTokenListV136 EVMTokenList

func init() {
	if err := json.Unmarshal(bsctokens.BSCTokenListRawV136, &bscTokenListV136); err != nil {
		panic(err)
	}
}

// GetBSCTokenList returns the BSC token list used for external asset matching. It
// is empty before 1.136.0, the version that activates BSC, so asset matching on a
// network below 1.136.0 is what a binary without BSC computes.
func GetBSCTokenList(version semver.Version) EVMTokenList {
	switch {
	case version.GTE(semver.MustParse("1.136.0")):
		return bscTokenListV136
	default:
		return EVMTokenList{}
	}
}
