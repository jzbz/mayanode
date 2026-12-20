package types

import (
	"math/rand"

	simtypes "github.com/cosmos/cosmos-sdk/types/simulation"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type MsgSetNodeKeysSuite struct{}

var _ = Suite(&MsgSetNodeKeysSuite{})

func (MsgSetNodeKeysSuite) TestMsgSetNodeKeys(c *C) {
	acc1 := GetRandomBech32Addr()
	c.Assert(acc1.Empty(), Equals, false)
	consensPubKey := GetRandomBech32ConsensusPubKey()
	pubKeys := common.PubKeySet{
		Secp256k1: GetRandomPubKey(),
		Ed25519:   GetRandomPubKey(),
	}
	msgSetNodeKeys := NewMsgSetNodeKeys(pubKeys, consensPubKey, acc1)
	c.Assert(msgSetNodeKeys.Route(), Equals, RouterKey)
	c.Assert(msgSetNodeKeys.Type(), Equals, "set_node_keys")
	c.Assert(msgSetNodeKeys.ValidateBasic(), IsNil)
	c.Assert(len(msgSetNodeKeys.GetSignBytes()) > 0, Equals, true)
	c.Assert(msgSetNodeKeys.GetSigners(), NotNil)
	c.Assert(msgSetNodeKeys.GetSigners()[0].String(), Equals, acc1.String())
	msgUpdateNodeAccount1 := NewMsgSetNodeKeys(pubKeys, "", acc1)
	c.Assert(msgUpdateNodeAccount1.ValidateBasic(), NotNil)

	msgUpdateNodeAccount2 := NewMsgSetNodeKeys(pubKeys, consensPubKey, cosmos.AccAddress{})
	c.Assert(msgUpdateNodeAccount2.ValidateBasic(), NotNil)

	emptyPubKeySet := NewMsgSetNodeKeys(common.PubKeySet{}, consensPubKey, acc1)
	c.Assert(emptyPubKeySet.ValidateBasic(), NotNil)
}

func (MsgSetNodeKeysSuite) TestMsgSetNodeKeysRequiresEd25519ConsKey(c *C) {
	acc := GetRandomBech32Addr()
	pubKeys := common.PubKeySet{
		Secp256k1: GetRandomPubKey(),
		Ed25519:   GetRandomPubKey(),
	}
	ed := NewMsgSetNodeKeys(pubKeys, GetRandomBech32ConsensusPubKey(), acc)
	c.Assert(ed.ValidateBasic(), IsNil)
	c.Assert(ed.ValidateBasicV135(), IsNil)

	accts := simtypes.RandomAccounts(rand.New(rand.NewSource(7)), 1) // #nosec G404 test only
	secpKey, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeConsPub, accts[0].PubKey)
	c.Assert(err, IsNil)
	secp := NewMsgSetNodeKeys(pubKeys, secpKey, acc)
	// Decodes, so the unversioned check still accepts it ...
	c.Assert(secp.ValidateBasic(), IsNil)
	// ... but it is not an ed25519 key.
	c.Assert(secp.ValidateBasicV135(), NotNil)
}
