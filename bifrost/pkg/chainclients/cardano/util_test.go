package cardano

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type UtilTestSuite struct{}

var _ = Suite(&UtilTestSuite{})

func (s *UtilTestSuite) TestFromADAToMayachain(c *C) {
	// 5 ADA in lovelace (native 6 decimals)
	lovelace := uint64(5_000_000)
	mayachainCoin := fromADAToMayachain(lovelace)

	// 5 ADA in protocol units (8 decimals): 5_000_000 × 100 = 500_000_000
	c.Check(mayachainCoin.Asset.Equals(common.ADAAsset), Equals, true)
	c.Check(mayachainCoin.Amount.Uint64(), Equals, uint64(500_000_000))
	c.Check(mayachainCoin.Decimals, Equals, int64(6))
}

func (s *UtilTestSuite) TestFromMayachainToADA(c *C) {
	// 6 ADA in protocol units (8 decimals)
	mayachainCoin := common.Coin{
		Asset:    common.ADAAsset,
		Amount:   cosmos.NewUint(600_000_000),
		Decimals: 6,
	}
	lovelace := fromMayachainToADA(mayachainCoin)

	// 6 ADA in lovelace (native 6 decimals): 600_000_000 ÷ 100 = 6_000_000
	c.Check(lovelace, Equals, uint64(6_000_000))
}
