package types

import (
	"errors"

	"github.com/blang/semver"
	se "github.com/cosmos/cosmos-sdk/types/errors"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	cosmos "gitlab.com/mayachain/mayanode/common/cosmos"
)

// MsgBSCActivationSuite checks that BSC messages are validated, below 1.136.0, as a
// binary without BSC validates them. It turns chain-activation enforcement on, which
// cannot be turned off from outside package common, so every test ends at a network
// version where every chain is active (the same as enforcement off).
type MsgBSCActivationSuite struct{}

var _ = Suite(&MsgBSCActivationSuite{})

func (s *MsgBSCActivationSuite) TearDownTest(c *C) {
	common.SetNetworkVersion(semver.MustParse("999.0.0"))
}

func bscObservedTx(c *C, pk common.PubKey, inbound bool) ObservedTx {
	vault, err := pk.GetAddress(common.ETHChain) // the BSC vault address is the ETH one
	c.Assert(err, IsNil)
	other := common.Address("0x3fd2d4ce97b082d4bce3f9fee2a3d60668d2f473")
	from, to := other, vault
	if !inbound {
		from, to = vault, other
	}
	tx := common.NewTx(
		GetRandomTxHash(),
		from,
		to,
		common.Coins{common.NewCoin(common.BNBBEP20Asset, cosmos.NewUint(1e8))},
		common.Gas{common.NewCoin(common.BNBBEP20Asset, cosmos.NewUint(10_500))},
		"=:BTC.BTC:bcrt1q0s4mg25tu6termrk8egltfyme4q7sg3h8kkydt",
	)
	return NewObservedTx(tx, 100, pk, 100)
}

func (s *MsgBSCActivationSuite) TestObservationsGatedOnActivation(c *C) {
	pk := GetRandomPubKey()
	signer := GetRandomBech32Addr()
	in := NewMsgObservedTxIn(ObservedTxs{bscObservedTx(c, pk, true)}, signer)
	out := NewMsgObservedTxOut(ObservedTxs{bscObservedTx(c, pk, false)}, signer)

	common.EnableChainActivation()

	// 1.135.0: the vault has no BSC address, so the observation is rejected with
	// ErrUnknownRequest (code 6), exactly as a 1.135 binary rejects it.
	common.SetNetworkVersion(semver.MustParse("1.135.0"))
	for _, m := range []cosmos.Msg{in, out} {
		err := m.ValidateBasic()
		c.Assert(err, NotNil)
		c.Check(errors.Is(err, se.ErrUnknownRequest), Equals, true)
		c.Check(se.ErrUnknownRequest.ABCICode(), Equals, uint32(6))
	}

	// 1.136.0: accepted
	common.SetNetworkVersion(semver.MustParse("1.136.0"))
	c.Check(in.ValidateBasic(), IsNil)
	c.Check(out.ValidateBasic(), IsNil)
}

func (s *MsgBSCActivationSuite) TestSwapToBSCWithForeignDestination(c *C) {
	btcAddr := common.Address("bcrt1q0s4mg25tu6termrk8egltfyme4q7sg3h8kkydt")
	tx := GetRandomTx()
	tx.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(1e8))}
	tx.Gas = common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(1000))}
	m := NewMsgSwap(tx, common.BNBBEP20Asset, btcAddr, cosmos.ZeroUint(), common.NoAddress, cosmos.ZeroUint(), "", "", nil, OrderType_market, 0, 0, GetRandomBech32Addr())

	common.EnableChainActivation()

	// 1.135.0: BSC is unknown, so IsChain falls to its default branch and the
	// message passes, as on the old binary (the swap is refunded later).
	v135 := semver.MustParse("1.135.0")
	common.SetNetworkVersion(v135)
	c.Check(m.ValidateBasicV112(v135), IsNil)

	// 1.136.0: a BSC destination must be a 0x address
	v136 := semver.MustParse("1.136.0")
	common.SetNetworkVersion(v136)
	err := m.ValidateBasicV112(v136)
	c.Assert(err, NotNil)
	c.Check(err, ErrorMatches, ".*swap destination address is not the same chain as the target asset.*")
	m.Destination = common.Address("0x3fd2d4ce97b082d4bce3f9fee2a3d60668d2f473")
	c.Check(m.ValidateBasicV112(v136), IsNil)
}
