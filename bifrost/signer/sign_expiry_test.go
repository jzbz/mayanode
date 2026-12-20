package signer

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/rs/zerolog/log"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients"
	chainclienttypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/types"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/bifrost/tss"
	tssMessages "gitlab.com/mayachain/mayanode/bifrost/tss/go-tss/messages"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/x/mayachain"
	ttypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type ExpirySignerSuite struct{}

var _ = Suite(&ExpirySignerSuite{})

type expiryBridge struct{ fakeBridge }

func (expiryBridge) GetKeysign(int64, string) (types.TxOut, error) {
	return types.TxOut{}, nil
}

type expiryChainClient struct {
	MockChainClient
	err                   error
	signErr               error
	receivedCheckpoint    []byte
	receivedSignedPayload []byte
	broadcastCheckpoint   []byte
	signPayload           []byte
	signCheckpoint        []byte
}

func (*expiryChainClient) GetChain() common.Chain { return common.ZECChain }

func (b *expiryChainClient) SignTx(tx types.TxOutItem, _ int64) ([]byte, []byte, *types.TxInItem, error) {
	b.signCount++
	b.receivedCheckpoint = append([]byte(nil), tx.Checkpoint...)
	if b.signPayload != nil || b.signCheckpoint != nil {
		return b.signPayload, b.signCheckpoint, nil, b.signErr
	}
	return nil, tx.Checkpoint, nil, b.err
}

func (b *expiryChainClient) BroadcastTx(tx types.TxOutItem, payload []byte) (string, error) {
	b.broadcastCount++
	b.receivedSignedPayload = append([]byte(nil), payload...)
	b.broadcastCheckpoint = append([]byte(nil), tx.Checkpoint...)
	return "", b.err
}

type expiryRemovalStorage struct {
	SignerStorage
	removeErr error
}

func (s *expiryRemovalStorage) Remove(item TxOutStoreItem) error {
	if s.removeErr != nil {
		return s.removeErr
	}
	return s.SignerStorage.Remove(item)
}

func newExpirySigner(c *C, cc *expiryChainClient, storage SignerStorage) (*Signer, TxOutStoreItem) {
	mayachain.SetupConfigForTest()
	vaultPubKey, err := common.NewPubKey(pubkeymanager.MockPubkey)
	c.Assert(err, IsNil)
	bridge := expiryBridge{}
	sign := &Signer{
		logger:            log.With().Str("module", "expiry-test").Logger(),
		cfg:               config.BifrostSignerConfiguration{AutoObserve: true},
		mayachainBridge:   bridge,
		constantsProvider: NewConstantsProvider(bridge),
		chains:            map[common.Chain]chainclients.ChainClient{common.ZECChain: cc},
		pubkeyMgr:         pubkeymanager.NewMockPoolAddressValidator(),
		m:                 GetMetricForTest(c),
		storage:           storage,
		localPubKeyECDSA:  vaultPubKey,
	}
	item := NewTxOutStoreItem(90, types.TxOutItem{
		Chain:       common.ZECChain,
		VaultPubKey: vaultPubKey,
		ToAddress:   "zec-destination",
		Memo:        "MIGRATE:90",
		Coins:       common.NewCoins(common.NewCoin(common.ZECAsset, cosmos.NewUint(100000))),
	}, 0)
	item.Checkpoint = []byte("legacy-checkpoint-preserved")
	return sign, item
}

func (s *ExpirySignerSuite) TestProcessTransaction_ExpiredAttempts(c *C) {
	for _, signed := range []bool{false, true} {
		for _, round7 := range []bool{false, true} {
			for _, expired := range []bool{false, true} {
				cc := &expiryChainClient{err: errors.New("tip lookup unavailable")}
				if expired {
					cc.err = fmt.Errorf("ZEC: %w", chainclienttypes.ErrTxExpired)
				}
				folder := c.MkDir()
				storage, err := NewSignerStore(folder, config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
				c.Assert(err, IsNil)
				sign, item := newExpirySigner(c, cc, storage)
				item.Round7Retry = round7
				if signed {
					item.SignedTx = []byte("legacy-signed-payload-preserved")
					item.Observation = &types.TxInItem{Tx: "must-not-auto-observe"}
				}
				c.Assert(storage.Set(item), IsNil)
				// Read through storage as a restarted signer would. The nil observer
				// makes accidental auto-observation of an expired saved result fail.
				stored, err := storage.Get(item.Key())
				c.Assert(err, IsNil)
				sign.processTransaction(stored)
				c.Assert(storage.Close(), IsNil)
				reopened, err := NewSignerStore(folder, config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
				c.Assert(err, IsNil)
				items := reopened.List()
				if expired {
					c.Assert(items, HasLen, 0)
				} else {
					c.Assert(items, HasLen, 1)
					c.Assert(items[0].Checkpoint, DeepEquals, item.Checkpoint)
					c.Assert(items[0].SignedTx, DeepEquals, item.SignedTx)
					c.Assert(items[0].Observation, DeepEquals, item.Observation)
					c.Assert(items[0].Round7Retry, Equals, round7)
				}
				c.Assert(cc.signCount == 0, Equals, signed)
				c.Assert(cc.broadcastCount == 1, Equals, signed)
				if signed {
					c.Assert(bytes.Equal(cc.receivedSignedPayload, item.SignedTx), Equals, true)
				} else {
					c.Assert(bytes.Equal(cc.receivedCheckpoint, item.Checkpoint), Equals, true)
				}
				c.Assert(reopened.Close(), IsNil)
			}
		}
	}
}

func (s *ExpirySignerSuite) TestProcessTransaction_ExpiredRemovalRetries(c *C) {
	storage, err := NewSignerStore("", config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
	c.Assert(err, IsNil)
	defer storage.Close()
	failing := &expiryRemovalStorage{SignerStorage: storage, removeErr: errors.New("temporary write failure")}
	cc := &expiryChainClient{err: fmt.Errorf("ZEC: %w", chainclienttypes.ErrTxExpired)}
	sign, item := newExpirySigner(c, cc, failing)
	item.SignedTx = []byte("signed-before-restart")
	item.Observation = &types.TxInItem{Tx: "must-not-auto-observe"}
	item.Round7Retry = true
	c.Assert(storage.Set(item), IsNil)
	sign.processTransaction(item)
	items := storage.List()
	c.Assert(items, HasLen, 1)
	c.Assert(items[0].SignedTx, DeepEquals, item.SignedTx)
	c.Assert(items[0].Checkpoint, DeepEquals, item.Checkpoint)
	failing.removeErr = nil
	sign.processTransaction(items[0])
	c.Assert(storage.List(), HasLen, 0)
	c.Assert(cc.signCount, Equals, 0)
	c.Assert(cc.broadcastCount, Equals, 2)
}

type expiryWriteStorage struct {
	SignerStorage
	writeErr   error
	writeCalls int
}

func (s *expiryWriteStorage) Set(item TxOutStoreItem) error {
	s.writeCalls++
	if s.writeErr != nil {
		return s.writeErr
	}
	return s.SignerStorage.Set(item)
}

func (s *ExpirySignerSuite) TestFreshSignedPayloadPersistsCheckpointBeforeBroadcast(c *C) {
	for _, failPersistence := range []bool{false, true} {
		storage, err := NewSignerStore("", config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
		c.Assert(err, IsNil)
		wrapped := &expiryWriteStorage{SignerStorage: storage}
		if failPersistence {
			wrapped.writeErr = errors.New("disk write unavailable")
		}
		cc := &expiryChainClient{
			err:            errors.New("ambiguous broadcast response"),
			signPayload:    []byte("fresh signed payload"),
			signCheckpoint: []byte("fresh checkpoint with original target height"),
		}
		sign, item := newExpirySigner(c, cc, wrapped)
		c.Assert(storage.Set(item), IsNil)
		sign.processTransaction(item)
		items := storage.List()
		c.Assert(items, HasLen, 1)
		c.Assert(cc.signCount, Equals, 1)
		if failPersistence {
			c.Assert(cc.broadcastCount, Equals, 0)
			c.Assert(items[0].SignedTx, HasLen, 0)
			c.Assert(items[0].Checkpoint, DeepEquals, item.Checkpoint)
		} else {
			c.Assert(cc.broadcastCount, Equals, 1)
			c.Assert(cc.broadcastCheckpoint, DeepEquals, cc.signCheckpoint)
			c.Assert(items[0].Checkpoint, DeepEquals, cc.signCheckpoint)
			c.Assert(items[0].SignedTx, DeepEquals, cc.signPayload)
			// The next attempt must replay the persisted bytes and original
			// height checkpoint without asking the client to sign again.
			sign.processTransaction(items[0])
			c.Assert(cc.signCount, Equals, 1)
			c.Assert(cc.broadcastCount, Equals, 2)
			c.Assert(cc.broadcastCheckpoint, DeepEquals, cc.signCheckpoint)
			c.Assert(cc.receivedSignedPayload, DeepEquals, cc.signPayload)
		}
		c.Assert(storage.Close(), IsNil)
	}
}

func (s *ExpirySignerSuite) TestRetryableSigningErrorsPreserveFreshCheckpoint(c *C) {
	for _, terminalRound := range []bool{false, true} {
		for _, signed := range []bool{false, true} {
			for _, failPersistence := range []bool{false, true} {
				folder := c.MkDir()
				storage, err := NewSignerStore(folder, config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
				c.Assert(err, IsNil)
				wrapped := &expiryWriteStorage{SignerStorage: storage}
				if failPersistence {
					wrapped.writeErr = errors.New("disk write unavailable")
				}
				cc := &expiryChainClient{
					err:            errors.New("broadcast unavailable"),
					signErr:        errors.New("temporary signing failure"),
					signCheckpoint: []byte("newly reserved original attempt"),
				}
				if signed {
					cc.signPayload = []byte("completed signature before later failure")
				}
				if terminalRound {
					cc.signErr = tss.NewKeysignError(ttypes.Blame{Round: tssMessages.KEYSIGN9})
				}
				sign, item := newExpirySigner(c, cc, wrapped)
				item.Checkpoint = nil
				c.Assert(storage.Set(item), IsNil)
				sign.processTransaction(item)
				c.Assert(cc.broadcastCount, Equals, 0)
				c.Assert(storage.Close(), IsNil)
				reopened, err := NewSignerStore(folder, config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
				c.Assert(err, IsNil)
				items := reopened.List()
				c.Assert(items, HasLen, 1)
				if failPersistence {
					c.Assert(items[0].Checkpoint, HasLen, 0)
					c.Assert(items[0].SignedTx, HasLen, 0)
					c.Assert(items[0].Round7Retry, Equals, false)
				} else {
					c.Assert(items[0].Checkpoint, DeepEquals, cc.signCheckpoint)
					c.Assert(items[0].SignedTx, DeepEquals, cc.signPayload)
					c.Assert(items[0].Round7Retry, Equals, terminalRound)
					sign.storage = reopened
					sign.processTransaction(items[0])
					if signed {
						c.Assert(cc.signCount, Equals, 1)
						c.Assert(cc.broadcastCount, Equals, 1)
						c.Assert(cc.receivedSignedPayload, DeepEquals, cc.signPayload)
					} else {
						c.Assert(cc.signCount, Equals, 2)
						c.Assert(cc.receivedCheckpoint, DeepEquals, cc.signCheckpoint)
					}
				}
				c.Assert(reopened.Close(), IsNil)
			}
		}
	}
}

func (s *ExpirySignerSuite) TestExpiredSigningSkipsCheckpointPersistence(c *C) {
	storage, err := NewSignerStore("", config.LevelDBOptions{}, "S0m4@P4ssphr4s3")
	c.Assert(err, IsNil)
	defer storage.Close()
	wrapped := &expiryWriteStorage{SignerStorage: storage, writeErr: errors.New("writes fail but deletion is available")}
	cc := &expiryChainClient{
		signErr:        fmt.Errorf("expired original attempt: %w", chainclienttypes.ErrTxExpired),
		signCheckpoint: []byte("definitively expired checkpoint"),
	}
	sign, item := newExpirySigner(c, cc, wrapped)
	c.Assert(storage.Set(item), IsNil)
	sign.processTransaction(item)
	c.Assert(storage.List(), HasLen, 0)
	c.Assert(cc.signCount, Equals, 1)
	c.Assert(cc.broadcastCount, Equals, 0)
	c.Assert(wrapped.writeCalls, Equals, 0)
}
