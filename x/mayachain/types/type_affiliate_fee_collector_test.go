package types

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type AffiliateFeeCollectorSuite struct{}

var _ = Suite(&AffiliateFeeCollectorSuite{})

func (AffiliateFeeCollectorSuite) TestAffiliateFeeCollectorValidation(c *C) {
	SetupConfigForTest()
	owner := GetRandomBech32Addr()
	var negative cosmos.Uint
	c.Assert(negative.Unmarshal([]byte("-1")), IsNil)
	cases := []struct {
		name      string
		collector AffiliateFeeCollector
		legacyOK  bool
		currentOK bool
	}{
		{"legacy", NewAffiliateFeeCollector(owner, cosmos.NewUint(100)), true, true},
		{"legacy missing amount", AffiliateFeeCollector{OwnerAddress: owner}, true, false},
		{"legacy negative amount", NewAffiliateFeeCollector(owner, negative), true, false},
		{"named", AffiliateFeeCollector{Name: "FEW", CacaoAmount: cosmos.NewUint(100)}, false, true},
		{"historical name", AffiliateFeeCollector{Name: "historical.long.name", CacaoAmount: cosmos.ZeroUint()}, false, true},
		{"named missing amount", AffiliateFeeCollector{Name: "few"}, false, false},
		{"named negative amount", AffiliateFeeCollector{Name: "few", CacaoAmount: negative}, false, false},
		{"missing owner and name", AffiliateFeeCollector{CacaoAmount: cosmos.ZeroUint()}, false, false},
		{"mixed identity", AffiliateFeeCollector{Name: "few", OwnerAddress: owner, CacaoAmount: cosmos.ZeroUint()}, true, false},
	}
	for _, versionString := range []string{"1.118.0", "1.134.9", "1.135.0", "1.136.0"} {
		version := semver.MustParse(versionString)
		for _, tc := range cases {
			wantValid := tc.legacyOK
			if version.GTE(semver.MustParse("1.135.0")) {
				wantValid = tc.currentOK
			}
			err := tc.collector.Valid(version)
			c.Check(err == nil, Equals, wantValid, Commentf("Valid(%s), case %s: %v", version, tc.name, err))
			if tc.name == "missing owner and name" && version.LT(semver.MustParse("1.135.0")) {
				c.Check(err, ErrorMatches, "affiliate fee collector owner address can't be empty")
			}
		}
	}
}
