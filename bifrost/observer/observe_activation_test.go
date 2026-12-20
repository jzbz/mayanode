package observer

import (
	"errors"
	"sync"

	"github.com/blang/semver"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	stypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type ObserverActivationSuite struct{}

var _ = Suite(&ObserverActivationSuite{})

// activationBridge counts what the observer tries to post.
type activationBridge struct {
	mayaclient.MayachainBridge
	version         semver.Version
	versionErr      error
	nodeStatusCalls int
	errataBroadcast int
}

func (b *activationBridge) GetMayachainVersion() (semver.Version, error) {
	return b.version, b.versionErr
}

func (b *activationBridge) FetchNodeStatus() (stypes.NodeStatus, error) {
	b.nodeStatusCalls++
	return stypes.NodeStatus_Active, nil
}

func (b *activationBridge) GetObservationsStdTx(_ stypes.ObservedTxs) ([]cosmos.Msg, []int, []int, error) {
	return nil, nil, nil, nil
}

func (b *activationBridge) GetErrataMsg(_ common.TxID, _ common.Chain) sdk.Msg {
	return &stypes.MsgErrataTx{}
}

func (b *activationBridge) Broadcast(_ ...sdk.Msg) (common.TxID, error) {
	b.errataBroadcast++
	return common.TxID("ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789"), nil
}

// readyChainClient reports every deck as confirmed.
type readyChainClient struct {
	chainclients.ChainClient
}

func (readyChainClient) GetConfirmationCount(types.TxIn) int64  { return 0 }
func (readyChainClient) ConfirmationCountReady(types.TxIn) bool { return true }
func (readyChainClient) OnObservedTxIn(types.TxInItem, int64)   {}

func newActivationObserver(c *C, bridge *activationBridge, chains ...common.Chain) *Observer {
	storage, err := NewObserverStorage("", config.LevelDBOptions{})
	c.Assert(err, IsNil)
	clients := make(map[common.Chain]chainclients.ChainClient, len(chains))
	for _, chain := range chains {
		clients[chain] = readyChainClient{}
	}
	return &Observer{
		logger:          log.With().Str("module", "observer-activation-test").Logger(),
		chains:          clients,
		lock:            &sync.Mutex{},
		mayachainBridge: bridge,
		storage:         storage,
		errCounter: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "observer_activation_test_errors_total",
			Help: "observer errors in the activation tests",
		}, []string{"error_name", "additional"}),
	}
}

func deckFor(chain common.Chain) types.TxIn {
	return types.TxIn{
		Chain:    chain,
		Filtered: true,
		Count:    "1",
		TxArray: []*types.TxInItem{{
			BlockHeight: 10,
			Tx:          "ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789",
			Memo:        "",
		}},
	}
}

func (s *ObserverActivationSuite) TestSendDeckHoldsInactiveChain(c *C) {
	bridge := &activationBridge{version: semver.MustParse("1.135.0")}
	o := newActivationObserver(c, bridge, "BSC", common.BTCChain)
	o.onDeck = []types.TxIn{deckFor("BSC"), deckFor(common.BTCChain)}

	o.sendDeck()
	// only the BTC deck reached the posting path; the BSC deck is held as is
	c.Check(bridge.nodeStatusCalls, Equals, 1)
	c.Assert(o.onDeck, HasLen, 1)
	c.Check(o.onDeck[0].Chain.String(), Equals, "BSC")
	c.Check(o.onDeck[0].TxArray, HasLen, 1)
	stored, err := o.storage.GetOnDeckTxs()
	c.Assert(err, IsNil)
	c.Assert(stored, HasLen, 1)
	c.Check(stored[0].Chain.String(), Equals, "BSC")

	// still held while the version cannot be read (fail closed)
	bridge.versionErr = errors.New("mayanode unreachable")
	o.sendDeck()
	c.Check(bridge.nodeStatusCalls, Equals, 1)
	c.Assert(o.onDeck, HasLen, 1)

	// released once the network reaches the activation version
	bridge.versionErr = nil
	bridge.version = semver.MustParse("1.136.0")
	o.sendDeck()
	c.Check(bridge.nodeStatusCalls, Equals, 2)
	c.Check(o.onDeck, HasLen, 0)
}

func (s *ObserverActivationSuite) TestErrataDroppedForInactiveChain(c *C) {
	bridge := &activationBridge{version: semver.MustParse("1.135.0")}
	o := newActivationObserver(c, bridge, "SOL", common.BTCChain)
	txID := common.TxID("ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789")

	c.Assert(o.sendErrataTxToMayachain(10, txID, "SOL"), IsNil)
	c.Check(bridge.errataBroadcast, Equals, 0)

	// chains outside the activation table are unaffected
	c.Assert(o.sendErrataTxToMayachain(10, txID, common.BTCChain), IsNil)
	c.Check(bridge.errataBroadcast, Equals, 1)

	bridge.versionErr = errors.New("mayanode unreachable")
	c.Assert(o.sendErrataTxToMayachain(10, txID, "SOL"), NotNil)
	c.Check(bridge.errataBroadcast, Equals, 1)

	bridge.versionErr = nil
	bridge.version = semver.MustParse("1.136.0")
	c.Assert(o.sendErrataTxToMayachain(10, txID, "SOL"), IsNil)
	c.Check(bridge.errataBroadcast, Equals, 2)
}
