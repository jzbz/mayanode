package dash

import (
	"context"
	"errors"
	"fmt"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/blame"
	"gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/keysign"
	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// stubKeyManager answers every TSS keysign with the configured result.
type stubKeyManager struct {
	tss.MockMayachainKeyManager
	sig []byte
	err error
}

func (k *stubKeyManager) RemoteSign([]byte, common.SigningAlgo, string, tss.SigningIntent) ([]byte, []byte, error) {
	return k.sig, nil, k.err
}

// emptyKeysignServer answers every keysign the way go-tss answers a node outside
// the keysign committee that received no committee signature: an empty
// response and no error.
type emptyKeysignServer struct{}

func (emptyKeysignServer) KeySign(keysign.Request) (keysign.Response, error) {
	return keysign.Response{}, nil
}

// keysignBridge serves the MAYAChain queries KeySign makes before a keysign.
type keysignBridge struct {
	mayaclient.MayachainBridge
	toi stypes.TxOutItem
}

// GetKeysign reports the outbound as scheduled, as the TSS signing gate needs.
func (b keysignBridge) GetKeysignWithContext(_ context.Context, height int64, _ string) (stypes.TxOut, error) {
	return stypes.TxOut{Height: height, TxArray: []stypes.TxArrayItem{{
		Chain:       b.toi.Chain,
		ToAddress:   b.toi.ToAddress,
		VaultPubKey: b.toi.VaultPubKey,
		Coin:        b.toi.Coins[0],
		Memo:        b.toi.Memo,
		MaxGas:      b.toi.MaxGas,
		GasRate:     b.toi.GasRate,
		InHash:      b.toi.InHash,
	}}}, nil
}

func (keysignBridge) GetBlockHeight() (int64, error) {
	return 100, nil
}

func (keysignBridge) GetMayachainVersion() (semver.Version, error) {
	return semver.MustParse("1.135.0"), nil
}

func keysignFailure(reason, round string) error {
	return fmt.Errorf("fail to tss sign: %w", tss.NewKeysignError(types2.Blame{FailReason: reason, Round: round}))
}

func (s *DashSignerSuite) tssTxOut(c *C) stypes.TxOutItem {
	addr, err := types2.GetRandomPubKey().GetAddress(common.DASHChain)
	c.Assert(err, IsNil)
	return stypes.TxOutItem{
		Chain:       common.DASHChain,
		ToAddress:   addr,
		VaultPubKey: types2.GetRandomPubKey(), // not the node key, so TSS signs
		Coins:       common.Coins{common.NewCoin(common.DASHAsset, cosmos.NewUint(10000))},
		MaxGas:      common.Gas{common.NewCoin(common.DASHAsset, cosmos.NewUint(1000))},
		InHash:      mayachain.GetRandomTxHash(),
		Memo:        "OUT:" + mayachain.GetRandomTxHash().String(),
	}
}

// When the keysign party never formed no signature share exists, so the unsigned
// tx is dropped and the next attempt rebuilds it (THORNode c69669e840). Any other
// keysign failure keeps the checkpoint, and so does a retry of a checkpoint.
func (s *DashSignerSuite) TestSignTxDropsCheckpointWhenPartyNeverFormed(c *C) {
	km := &stubKeyManager{}
	s.client.keySignWrapper.tssKeyManager = km
	txOut := s.tssTxOut(c)

	km.err = keysignFailure(blame.TssSyncFail, "")
	buf, checkpoint, _, err := s.client.SignTx(txOut, 1)
	c.Assert(err, NotNil)
	c.Assert(buf, IsNil)
	c.Assert(checkpoint, IsNil)

	km.err = keysignFailure(blame.TssTimeout, tssMessages.KEYSIGN2Unicast)
	buf, checkpoint, _, err = s.client.SignTx(txOut, 1)
	c.Assert(err, NotNil)
	c.Assert(buf, IsNil)
	c.Assert(checkpoint, NotNil)

	// a retry from a checkpoint keeps it even if the party did not form
	txOut.Checkpoint = checkpoint
	km.err = keysignFailure(blame.TssSyncFail, "")
	buf, retryCheckpoint, _, err := s.client.SignTx(txOut, 1)
	c.Assert(err, NotNil)
	c.Assert(buf, IsNil)
	c.Assert(retryCheckpoint, DeepEquals, checkpoint)
}

// A TSS key manager that returns no signature and no error (THORNode's KeySign
// does so for a node outside the keysign committee) makes SignTx stand down
// before a checkpoint exists: it must neither panic nor keep a checkpoint, which
// would pin this node to its own unsigned tx (THORNode 5f2141c33e). A signature
// of the wrong length is still an error.
func (s *DashSignerSuite) TestSignTxWithoutTssSignature(c *C) {
	km := &stubKeyManager{}
	s.client.keySignWrapper.tssKeyManager = km
	buf, checkpoint, obs, err := s.client.SignTx(s.tssTxOut(c), 1)
	c.Assert(err, IsNil)
	c.Assert(buf, IsNil)
	c.Assert(checkpoint, IsNil)
	c.Assert(obs, IsNil)

	km.sig = make([]byte, 10)
	buf, checkpoint, _, err = s.client.SignTx(s.tssTxOut(c), 1)
	c.Assert(err, NotNil)
	c.Assert(errors.Is(err, tss.ErrNotSelectedForKeysign), Equals, false)
	c.Assert(buf, IsNil)
	c.Assert(checkpoint, NotNil)
}

// A retry from a checkpoint never stands down: an earlier attempt may have
// produced signature shares of the checkpointed tx, so dropping the checkpoint
// could let a later attempt build a different tx. An empty signature keeps the
// checkpoint and returns an error.
func (s *DashSignerSuite) TestSignTxNotSelectedRetryKeepsCheckpoint(c *C) {
	km := &stubKeyManager{}
	s.client.keySignWrapper.tssKeyManager = km
	txOut := s.tssTxOut(c)

	km.err = keysignFailure(blame.TssTimeout, tssMessages.KEYSIGN2Unicast)
	buf, checkpoint, _, err := s.client.SignTx(txOut, 1)
	c.Assert(err, NotNil)
	c.Assert(buf, IsNil)
	c.Assert(checkpoint, NotNil)

	txOut.Checkpoint = checkpoint
	km.err = nil
	buf, retryCheckpoint, _, err := s.client.SignTx(txOut, 1)
	c.Assert(err, NotNil)
	c.Assert(buf, IsNil)
	c.Assert(retryCheckpoint, DeepEquals, checkpoint)
}

// Through MAYA's KeySign, the empty response go-tss gives a node outside the
// keysign committee is a KeysignError, not an empty signature, so SignTx does
// not reach the ErrNotSelectedForKeysign stand-down: it keeps its checkpoint and
// returns the error.
func (s *DashSignerSuite) TestSignTxEmptyKeysignResponseKeepsCheckpoint(c *C) {
	txOut := s.tssTxOut(c)
	ks, err := tss.NewKeySign(emptyKeysignServer{}, keysignBridge{toi: txOut})
	c.Assert(err, IsNil)
	ks.Start()
	defer ks.Stop()
	previous := s.client.keySignWrapper.tssKeyManager
	s.client.keySignWrapper.tssKeyManager = ks
	defer func() { s.client.keySignWrapper.tssKeyManager = previous }()

	buf, checkpoint, _, err := s.client.SignTx(txOut, 1)
	c.Assert(err, NotNil)
	var keysignErr tss.KeysignError
	c.Assert(errors.As(err, &keysignErr), Equals, true)
	c.Assert(errors.Is(err, tss.ErrNotSelectedForKeysign), Equals, false)
	c.Assert(buf, IsNil)
	c.Assert(checkpoint, NotNil)
}
