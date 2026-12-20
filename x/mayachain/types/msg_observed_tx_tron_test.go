package types

import (
	"errors"

	"github.com/blang/semver"
	se "github.com/cosmos/cosmos-sdk/types/errors"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type MsgObservedTxTRONSuite struct{}

var _ = Suite(&MsgObservedTxTRONSuite{})

// tronObservedTx returns a TRON observation for a fresh vault key. Addresses
// are derived with TRON activated (they do not exist before activation).
func tronObservedTx(c *C, inbound bool) ObservedTx {
	v136 := semver.MustParse("1.136.0")
	restore := common.SetChainActivationForTesting(true, &v136)
	defer restore()
	pk := GetRandomPubKey()
	vaultAddr, err := pk.GetAddress(common.TRONChain)
	c.Assert(err, IsNil)
	c.Assert(vaultAddr.IsEmpty(), Equals, false)
	userAddr, err := GetRandomPubKey().GetAddress(common.TRONChain)
	c.Assert(err, IsNil)
	from, to := userAddr, vaultAddr
	if !inbound {
		from, to = vaultAddr, userAddr
	}
	tx := common.NewTx(GetRandomTxHash(), from, to,
		common.Coins{common.NewCoin(common.TRXAsset, cosmos.NewUint(100*common.One))},
		common.Gas{common.NewCoin(common.TRXAsset, cosmos.NewUint(110_000_000))},
		"=:BTC.BTC:"+GetRandomBTCAddress().String())
	return NewObservedTx(tx, 100, pk, 100)
}

// TestTRONObservationActivation: before 1.136.0 a TRON observation fails
// ValidateBasic with ErrUnknownRequest (code 6) exactly as on a binary without
// TRON (the vault has no TRON address); from 1.136.0 it passes.
func (s *MsgObservedTxTRONSuite) TestTRONObservationActivation(c *C) {
	in := NewMsgObservedTxIn(ObservedTxs{tronObservedTx(c, true)}, GetRandomBech32Addr())
	out := NewMsgObservedTxOut(ObservedTxs{tronObservedTx(c, false)}, GetRandomBech32Addr())

	v135 := semver.MustParse("1.135.0")
	for _, version := range []*semver.Version{nil, &v135} {
		restore := common.SetChainActivationForTesting(true, version)
		for _, err := range []error{
			in.ValidateBasic(), in.ValidateBasicVersioned(v135),
			out.ValidateBasic(), out.ValidateBasicVersioned(v135),
		} {
			c.Assert(err, NotNil)
			c.Check(errors.Is(err, se.ErrUnknownRequest), Equals, true, Commentf("%v", err))
			c.Check(se.ErrUnknownRequest.ABCICode(), Equals, uint32(6))
		}
		restore()
	}

	v136 := semver.MustParse("1.136.0")
	restore := common.SetChainActivationForTesting(true, &v136)
	defer restore()
	c.Check(in.ValidateBasic(), IsNil)
	c.Check(in.ValidateBasicVersioned(v136), IsNil)
	c.Check(out.ValidateBasic(), IsNil)
	c.Check(out.ValidateBasicVersioned(v136), IsNil)

	// An inbound to an address that is not the vault's TRON address is refused.
	wrong := tronObservedTx(c, true)
	wrong.Tx.ToAddress = wrong.Tx.FromAddress
	c.Check(NewMsgObservedTxIn(ObservedTxs{wrong}, GetRandomBech32Addr()).ValidateBasic(), NotNil)
}
