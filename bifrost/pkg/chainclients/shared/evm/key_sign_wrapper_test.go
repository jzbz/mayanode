package evm

import (
	"math/big"

	"github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	cKeys "github.com/cosmos/cosmos-sdk/crypto/keyring"
	ecommon "github.com/ethereum/go-ethereum/common"
	etypes "github.com/ethereum/go-ethereum/core/types"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

const MaxContractGas = 80000

type KeysignWrapperTestSuite struct {
	thorKeys *mayaclient.Keys
	wrapper  *KeySignWrapper
}

var _ = Suite(
	&KeysignWrapperTestSuite{},
)

// SetUpSuite setup the test conditions
func (s *KeysignWrapperTestSuite) SetUpSuite(c *C) {
	cfg := config.BifrostClientConfiguration{
		ChainID:      "thorchain",
		SignerName:   "bob",
		SignerPasswd: "password",
	}

	kb := cKeys.NewInMemory()
	_, _, err := kb.NewMnemonic(cfg.SignerName, cKeys.English, cmd.BASEChainHDPath, cfg.SignerPasswd, hd.Secp256k1)
	c.Assert(err, IsNil)
	s.thorKeys = mayaclient.NewKeysWithKeybase(kb, cfg.SignerName, cfg.SignerPasswd)

	privateKey, err := s.thorKeys.GetPrivateKey()
	c.Assert(err, IsNil)
	temp, err := codec.ToTmPubKeyInterface(privateKey.PubKey())
	c.Assert(err, IsNil)
	pk, err := common.NewPubKeyFromCrypto(temp)
	c.Assert(err, IsNil)
	keyMgr := &tss.MockMayachainKeyManager{}
	ethPrivateKey, err := GetPrivateKey(privateKey)
	c.Assert(err, IsNil)
	c.Assert(ethPrivateKey, NotNil)
	wrapper, err := NewKeySignWrapper(ethPrivateKey, pk, keyMgr, big.NewInt(15), "AVAX")
	c.Assert(err, IsNil)
	c.Assert(wrapper, NotNil)
	s.wrapper = wrapper
}

func (s *KeysignWrapperTestSuite) TestGetPrivKey(c *C) {
	c.Assert(s.wrapper.GetPrivKey(), NotNil)
}

func (s *KeysignWrapperTestSuite) TestGetPubKey(c *C) {
	c.Assert(s.wrapper.GetPubKey(), NotNil)
}

func (s *KeysignWrapperTestSuite) TestSign(c *C) {
	buf, err := s.wrapper.Sign(nil, types.GetRandomPubKey(), tss.SigningIntent{})
	c.Assert(err, NotNil)
	c.Assert(buf, IsNil)
	createdTx := etypes.NewTransaction(0, ecommon.HexToAddress("0x7d182d6a138eaa06f6f452bc3f8fc57e17d1e193"), big.NewInt(1), MaxContractGas, big.NewInt(1), []byte("whatever"))
	buf, err = s.wrapper.Sign(createdTx, common.EmptyPubKey, tss.SigningIntent{})
	c.Assert(err, NotNil)
	c.Assert(buf, IsNil)
	_, err = s.wrapper.Sign(createdTx, s.wrapper.pubKey, tss.SigningIntent{})
	c.Assert(err, IsNil)
	// test sign with TSS
	buf, err = s.wrapper.Sign(createdTx, types.GetRandomPubKey(), tss.SigningIntent{})
	c.Assert(err, NotNil)
	c.Assert(buf, IsNil)
}

// TestSignPinsChainID: every signature is bound to the pinned chain id; a typed tx
// built for another chain is refused and the result never replays elsewhere.
func (s *KeysignWrapperTestSuite) TestSignPinsChainID(c *C) {
	_, err := NewKeySignWrapper(s.wrapper.privKey, s.wrapper.pubKey, s.wrapper.tssKeyManager, nil, "AVAX")
	c.Assert(err, NotNil)
	_, err = NewKeySignWrapper(s.wrapper.privKey, s.wrapper.pubKey, s.wrapper.tssKeyManager, big.NewInt(0), "AVAX")
	c.Assert(err, NotNil)
	c.Check(s.wrapper.ChainID().Int64(), Equals, int64(15))

	to := ecommon.HexToAddress("0x7d182d6a138eaa06f6f452bc3f8fc57e17d1e193")
	legacy := etypes.NewTransaction(0, to, big.NewInt(1), MaxContractGas, big.NewInt(1), nil)
	buf, err := s.wrapper.Sign(legacy, s.wrapper.pubKey, tss.SigningIntent{})
	c.Assert(err, IsNil)
	signed := &etypes.Transaction{}
	c.Assert(signed.UnmarshalJSON(buf), IsNil)
	c.Check(signed.ChainId().Int64(), Equals, int64(15))
	from, err := etypes.Sender(etypes.NewLondonSigner(big.NewInt(15)), signed)
	c.Assert(err, IsNil)
	expected, err := s.wrapper.pubKey.GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	c.Check(from.Hex(), Equals, ecommon.HexToAddress(expected.String()).Hex())
	// not valid on another chain
	for _, other := range []int64{1, 56, 42161, 43114} {
		_, err = etypes.Sender(etypes.NewLondonSigner(big.NewInt(other)), signed)
		c.Check(err, NotNil, Commentf("replayable on chain %d", other))
	}

	// a typed tx for another chain is refused before signing
	dynamic := etypes.NewTx(&etypes.DynamicFeeTx{ChainID: big.NewInt(1), GasTipCap: big.NewInt(1), GasFeeCap: big.NewInt(2), Gas: 21000, To: &to})
	_, err = s.wrapper.Sign(dynamic, s.wrapper.pubKey, tss.SigningIntent{})
	c.Assert(err, NotNil)
	dynamic = etypes.NewTx(&etypes.DynamicFeeTx{ChainID: big.NewInt(15), GasTipCap: big.NewInt(1), GasFeeCap: big.NewInt(2), Gas: 21000, To: &to})
	_, err = s.wrapper.Sign(dynamic, s.wrapper.pubKey, tss.SigningIntent{})
	c.Assert(err, IsNil)
}
