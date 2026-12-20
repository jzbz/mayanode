package types

import (
	"errors"

	"github.com/blang/semver"
	se "github.com/cosmos/cosmos-sdk/types/errors"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type BCHActivationSuite struct{}

var _ = Suite(&BCHActivationSuite{})

// Enforcement cannot be switched off again from outside package common. Every
// gated chain activates at 1.136.0, so leaving the network version at 999.0.0
// behaves exactly like enforcement off for the tests that follow.
func (s *BCHActivationSuite) TearDownTest(c *C) {
	common.SetNetworkVersion(semver.MustParse("999.0.0"))
}

func bchObservedTxs(c *C) (in, out ObservedTx) {
	pk := GetRandomPubKey()
	vault, err := pk.GetAddress(common.BCHChain)
	c.Assert(err, IsNil)
	c.Assert(vault.IsEmpty(), Equals, false)
	user := GetRandomBCHAddress()
	c.Assert(user.IsEmpty(), Equals, false)
	coins := common.Coins{common.NewCoin(common.BCHAsset, cosmos.NewUint(common.One))}
	gas := common.Gas{common.NewCoin(common.BCHAsset, cosmos.NewUint(2000))}

	inTx := common.NewTx(GetRandomTxHash(), user, vault, coins, gas, "=:MAYA.CACAO:"+GetRandomBaseAddress().String())
	outTx := common.NewTx(GetRandomTxHash(), vault, user, coins, gas, "OUT:"+GetRandomTxHash().String())
	return NewObservedTx(inTx, 100, pk, 100), NewObservedTx(outTx, 100, pk, 100)
}

// Below 1.136.0 a BCH observation is rejected in ValidateBasic with
// ErrUnknownRequest (code 6), as on a binary without BCH; from 1.136.0 it passes.
func (s *BCHActivationSuite) TestObservedTxBCHActivation(c *C) {
	in, out := bchObservedTxs(c)
	signer := GetRandomBech32Addr()
	msgIn := NewMsgObservedTxIn(ObservedTxs{in}, signer)
	msgOut := NewMsgObservedTxOut(ObservedTxs{out}, signer)

	common.EnableChainActivation()
	common.SetNetworkVersion(semver.MustParse("1.135.0"))
	c.Assert(common.BCHChain.IsActivated(), Equals, false)
	for _, err := range []error{msgIn.ValidateBasic(), msgOut.ValidateBasic()} {
		c.Assert(err, NotNil)
		c.Check(errors.Is(err, se.ErrUnknownRequest), Equals, true, Commentf("%s", err))
		c.Check(se.ErrUnknownRequest.ABCICode(), Equals, uint32(6))
	}

	common.SetNetworkVersion(semver.MustParse("1.136.0"))
	c.Assert(common.BCHChain.IsActivated(), Equals, true)
	c.Check(msgIn.ValidateBasic(), IsNil)
	c.Check(msgOut.ValidateBasic(), IsNil)
}
