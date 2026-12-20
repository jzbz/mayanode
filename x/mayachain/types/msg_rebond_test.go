package types

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	. "gopkg.in/check.v1"
)

type MsgRebondSuite struct{}

var _ = Suite(&MsgRebondSuite{})

func (s *MsgRebondSuite) SetUpSuite(c *C) {
	SetupConfigForTest()
}

func (s *MsgRebondSuite) TestMsgRebondFromMemo(c *C) {
	nodeAddr := GetRandomBech32Addr()
	newAddr := GetRandomBech32Addr()
	signerAddr := GetRandomBech32Addr()

	tx := GetRandomTx()
	tx.Coins[0] = common.NewCoin(common.BaseAsset(), cosmos.NewUint(200000))

	txNoId := tx
	txNoId.ID = ""

	txNoFrom := tx
	txNoFrom.FromAddress = ""

	msg := NewMsgReBond(tx, nodeAddr, newAddr, signerAddr, common.BNBAsset, cosmos.NewUint(12345))
	c.Assert(msg.ValidateBasic(), IsNil)
	c.Assert(len(msg.GetSigners()), Equals, 1)
	c.Assert(msg.GetSigners()[0].Equals(signerAddr), Equals, true)

	zero := cosmos.ZeroUint()

	for _, msg = range []*MsgReBond{
		NewMsgReBond(tx, nil, newAddr, signerAddr, common.BNBAsset, zero),
		NewMsgReBond(tx, nodeAddr, nil, signerAddr, common.BNBAsset, zero),
		NewMsgReBond(tx, nodeAddr, newAddr, signerAddr, common.BNBAsset, zero),
		NewMsgReBond(txNoId, nodeAddr, newAddr, signerAddr, common.BNBAsset, zero),
		NewMsgReBond(txNoFrom, nodeAddr, newAddr, signerAddr, common.BNBAsset, zero),
		NewMsgReBond(tx, nodeAddr, signerAddr, signerAddr, common.BNBAsset, cosmos.NewUint(12345)),
	} {
		c.Assert(msg.ValidateBasic(), NotNil)
	}
}
