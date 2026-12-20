package tokenlist

import (
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

type TRONTokenListSuite struct{}

var _ = Suite(&TRONTokenListSuite{})

func (s *TRONTokenListSuite) TestGetTRONTokenList(c *C) {
	c.Check(GetTRONTokenList(semver.MustParse("1.135.0")).Tokens, HasLen, 0)
	c.Check(GetEVMTokenList(common.TRONChain, semver.MustParse("1.135.0")).Tokens, HasLen, 0)

	list := GetTRONTokenList(semver.MustParse("1.136.0"))
	c.Assert(list.Tokens, HasLen, 1)
	c.Check(GetEVMTokenList(common.TRONChain, semver.MustParse("1.136.0")).Tokens, DeepEquals, list.Tokens)
	token := list.Tokens[0]
	c.Check(token.Symbol, Equals, "USDT")
	c.Check(token.Decimals, Equals, 6)
	// Every entry is a canonical base58check TRON address.
	for _, t := range list.Tokens {
		c.Check(common.IsValidTRONAddress(t.Address), Equals, true, Commentf("%s", t.Address))
		c.Check(t.Decimals > 0 && t.Decimals <= 18, Equals, true)
		asset := t.Asset(common.TRONChain)
		c.Check(asset.Chain, Equals, common.TRONChain)
		c.Check(asset.Symbol.String(), Equals, strings.ToUpper(t.Symbol+"-"+t.Address))
	}
}
