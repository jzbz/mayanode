package tokenlist

import (
	"strings"

	"github.com/blang/semver"
	ecommon "github.com/ethereum/go-ethereum/common"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
)

type BSCTokenListSuite struct{}

var _ = Suite(&BSCTokenListSuite{})

func (s BSCTokenListSuite) TestVersioned(c *C) {
	// empty before BSC is activated, through both entry points
	for _, v := range []string{"0.1.0", "1.109.0", "1.135.0", "1.135.9"} {
		c.Check(GetBSCTokenList(semver.MustParse(v)).Tokens, HasLen, 0, Commentf("%s", v))
		c.Check(GetEVMTokenList(common.BSCChain, semver.MustParse(v)).Tokens, HasLen, 0, Commentf("%s", v))
	}

	for _, v := range []string{"1.136.0", "1.137.0", "999.0.0"} {
		list := GetEVMTokenList(common.BSCChain, semver.MustParse(v))
		c.Assert(len(list.Tokens) > 0, Equals, true, Commentf("%s", v))
		c.Check(list.Tokens, DeepEquals, GetBSCTokenList(semver.MustParse(v)).Tokens)
	}
}

func (s BSCTokenListSuite) TestLaunchTokens(c *C) {
	list := GetBSCTokenList(semver.MustParse("1.136.0"))
	want := map[string]string{
		"0x55d398326f99059ff775485246999027b3197955": "USDT",
		"0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d": "USDC",
	}
	seen := map[string]bool{}
	for _, tok := range list.Tokens {
		addr := strings.ToLower(tok.Address)
		c.Check(ecommon.IsHexAddress(tok.Address), Equals, true, Commentf("%s", tok.Address))
		c.Check(seen[addr], Equals, false, Commentf("duplicate %s", tok.Address))
		seen[addr] = true
		// Binance-Peg USDT and USDC use 18 decimals on BSC (6 on Ethereum)
		c.Check(tok.Decimals, Equals, 18, Commentf("%s", tok.Address))
		if sym, ok := want[addr]; ok {
			c.Check(tok.Symbol, Equals, sym)
			delete(want, addr)
		}
	}
	c.Check(want, HasLen, 0)

	usdt := list.Tokens[0]
	for _, tok := range list.Tokens {
		if tok.Symbol == "USDT" {
			usdt = tok
		}
	}
	c.Check(usdt.Asset(common.BSCChain).String(), Equals, "BSC.USDT-0X55D398326F99059FF775485246999027B3197955")
}
