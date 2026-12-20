package types

import (
	"github.com/blang/semver"
	se "github.com/cosmos/cosmos-sdk/types/errors"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type MsgObservedTxSOLSuite struct{}

var _ = Suite(&MsgObservedTxSOLSuite{})

func (s *MsgObservedTxSOLSuite) SetUpTest(c *C) {
	// Enforce chain activation as the mayanode app does. The package-level
	// state cannot be reset from here, so TearDownTest leaves the network
	// version at 999.0.0, where every chain is active (same as no enforcement).
	common.EnableChainActivation()
	common.SetNetworkVersion(semver.MustParse("1.135.0"))
}

func (s *MsgObservedTxSOLSuite) TearDownTest(c *C) {
	common.SetNetworkVersion(semver.MustParse("999.0.0"))
}

func solObservedTx(c *C, inbound bool) (ObservedTx, cosmos.AccAddress) {
	vaultSecp := GetRandomPubKey()
	vaultEddsa := GetRandomEd25519PubKey()
	common.SetNetworkVersion(semver.MustParse("1.136.0"))
	vaultAddr, err := vaultEddsa.GetAddress(common.SOLChain)
	c.Assert(err, IsNil)
	user := GetRandomSOLAddress()
	id := GetRandomSOLTxHash()
	common.SetNetworkVersion(semver.MustParse("1.135.0"))
	from, to := user, vaultAddr
	if !inbound {
		from, to = vaultAddr, user
	}
	tx := common.NewTx(id, from, to,
		common.Coins{common.NewCoin(common.SOLAsset, cosmos.NewUint(common.One))},
		common.Gas{common.NewCoin(common.SOLAsset, cosmos.NewUint(500))},
		"=:BTC.BTC:"+GetRandomBTCAddress().String())
	obs := NewObservedTx(tx, 1, vaultSecp, 1)
	return obs, GetRandomBech32Addr()
}

// Before 1.136.0 a SOL observation fails ValidateBasic with code 6 (as on a
// binary without SOL); from 1.136.0 it passes.
func (s *MsgObservedTxSOLSuite) TestObservedTxValidateBasicActivation(c *C) {
	obsIn, signer := solObservedTx(c, true)
	obsOut, _ := solObservedTx(c, false)
	in := NewMsgObservedTxIn(ObservedTxs{obsIn}, signer)
	out := NewMsgObservedTxOut(ObservedTxs{obsOut}, signer)

	for _, err := range []error{in.ValidateBasic(), out.ValidateBasic()} {
		c.Assert(err, NotNil)
		c.Check(se.ErrUnknownRequest.Is(err), Equals, true, Commentf("%s", err))
		_, code, _ := se.ABCIInfo(err, false)
		c.Check(code, Equals, uint32(6))
	}

	common.SetNetworkVersion(semver.MustParse("1.136.0"))
	c.Check(in.ValidateBasic(), IsNil)
	c.Check(out.ValidateBasic(), IsNil)
}
