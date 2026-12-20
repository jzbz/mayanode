package signer

import (
	"errors"
	"sort"
	"time"

	"github.com/blang/semver"
	"github.com/cenkalti/backoff"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/rs/zerolog/log"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	stypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type KeygenActivationSuite struct {
	backOff func() backoff.BackOff
}

var _ = Suite(&KeygenActivationSuite{})

// keygenActivationBridge records the chain list of the keygen message.
type keygenActivationBridge struct {
	mayaclient.MayachainBridge
	version    semver.Version
	versionErr error
	// versionFailures is how many lookups fail with versionErr; -1 fails all
	versionFailures int
	versionCalls    int
	chains          common.Chains
	broadcasts      int
}

func (b *keygenActivationBridge) GetMayachainVersion() (semver.Version, error) {
	b.versionCalls++
	if b.versionErr != nil && (b.versionFailures < 0 || b.versionCalls <= b.versionFailures) {
		return semver.Version{}, b.versionErr
	}
	return b.version, nil
}

func (b *keygenActivationBridge) GetKeygenStdTx(_ common.PubKey, _ []byte, _ []stypes.Blame, _ common.PubKeys, _ stypes.KeygenType, chains common.Chains, _, _ int64, _ common.PubKey, _ []byte) (sdk.Msg, error) {
	b.chains = chains
	return &stypes.MsgTssPool{}, nil
}

func (b *keygenActivationBridge) Broadcast(_ ...sdk.Msg) (common.TxID, error) {
	b.broadcasts++
	return common.TxID("ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789"), nil
}

type retiringChainClient struct{ MockChainClient }

func (b *retiringChainClient) GetConfig() config.BifrostChainConfiguration {
	return config.BifrostChainConfiguration{OptToRetire: true}
}

func (s *KeygenActivationSuite) SetUpTest(c *C) {
	s.backOff = keygenActivationBackOff
	keygenActivationBackOff = func() backoff.BackOff {
		return backoff.WithMaxRetries(backoff.NewConstantBackOff(time.Millisecond), 5)
	}
}

func (s *KeygenActivationSuite) TearDownTest(c *C) {
	keygenActivationBackOff = s.backOff
}

func (s *KeygenActivationSuite) sendKeygen(bridge *keygenActivationBridge) error {
	signer := &Signer{
		logger:          log.With().Str("module", "keygen-activation-test").Logger(),
		mayachainBridge: bridge,
		chains: map[common.Chain]chainclients.ChainClient{
			common.BTCChain:  &MockChainClient{},
			common.ETHChain:  &MockChainClient{},
			common.DASHChain: &retiringChainClient{},
			"BSC":            &MockChainClient{},
			"SOL":            &MockChainClient{},
			"TRON":           &MockChainClient{},
			"BCH":            &MockChainClient{},
		},
	}
	pk := stypes.GetRandomPubKey()
	return signer.sendKeygenToMayachain(10, pk, nil, common.PubKeys{pk}, stypes.KeygenType_AsgardKeygen, 0, stypes.GetRandomPubKey())
}

func (s *KeygenActivationSuite) keygenChains(c *C, bridge *keygenActivationBridge) []string {
	c.Assert(s.sendKeygen(bridge), IsNil)
	c.Assert(bridge.broadcasts, Equals, 1)
	chains := bridge.chains.Strings()
	sort.Strings(chains)
	return chains
}

func (s *KeygenActivationSuite) TestKeygenDropsInactiveChains(c *C) {
	bridge := &keygenActivationBridge{version: semver.MustParse("1.135.0")}
	c.Check(s.keygenChains(c, bridge), DeepEquals, []string{"BTC", "ETH", "MAYA"})
}

func (s *KeygenActivationSuite) TestKeygenKeepsActivatedChains(c *C) {
	bridge := &keygenActivationBridge{version: semver.MustParse("1.136.0")}
	c.Check(s.keygenChains(c, bridge), DeepEquals, []string{"BCH", "BSC", "BTC", "ETH", "MAYA", "SOL", "TRON"})
}

func (s *KeygenActivationSuite) TestKeygenRetriesVersionError(c *C) {
	// a lookup that fails for a while must not drop an activated chain from the vote
	bridge := &keygenActivationBridge{
		version:         semver.MustParse("1.136.0"),
		versionErr:      errors.New("mayanode unreachable"),
		versionFailures: 3,
	}
	c.Check(s.keygenChains(c, bridge), DeepEquals, []string{"BCH", "BSC", "BTC", "ETH", "MAYA", "SOL", "TRON"})
}

func (s *KeygenActivationSuite) TestKeygenSendsNoVoteWhileVersionUnknown(c *C) {
	bridge := &keygenActivationBridge{
		version:         semver.MustParse("1.136.0"),
		versionErr:      errors.New("mayanode unreachable"),
		versionFailures: -1,
	}
	c.Assert(s.sendKeygen(bridge), NotNil)
	c.Check(bridge.broadcasts, Equals, 0)
	c.Check(bridge.chains, IsNil)
}
