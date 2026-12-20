package exinfo

import (
	"errors"
	"sync"

	"github.com/blang/semver"
	"github.com/rs/zerolog/log"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	ctypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type DispatcherActivationSuite struct{}

var _ = Suite(&DispatcherActivationSuite{})

func (s *DispatcherActivationSuite) SetUpSuite(c *C) {
	ctypes.SetupConfigForTest()
}

type versionedMockBridge struct {
	*mayaMockBridge
	version    semver.Version
	versionErr error
}

func (b *versionedMockBridge) GetMayachainVersion() (semver.Version, error) {
	return b.version, b.versionErr
}

func (s *DispatcherActivationSuite) TestNoReportsForInactiveChain(c *C) {
	bridge := &versionedMockBridge{mayaMockBridge: &mayaMockBridge{}, version: semver.MustParse("1.135.0")}
	stopper := make(chan struct{})
	defer close(stopper)
	newDispatcher := func(chain common.Chain) *dispatcher {
		batch := ExInfoBatch{ctypes.NewExInfo(ctypes.HaltChainExInfoReasonID, 42, chain, `{"halt":true}`)}
		return &dispatcher{
			logger:          log.Logger.With().Str("module", "exinfo_activation_test").Logger(),
			stopper:         stopper,
			wg:              &sync.WaitGroup{},
			chains:          map[common.Chain]ChainClient{chain: &mockChainClient{chain: chain}},
			mayachainBridge: bridge,
			exInfoQueue:     make(chan ExInfoBatch, 1),
			reporters:       map[common.Chain]Reporters{chain: {stubExInfoReporter{batch: batch}}},
		}
	}

	// below the activation version: nothing is collected or queued
	d := newDispatcher("BSC")
	d.processInternal("BSC", fromBlockScanner, 42)
	c.Check(len(d.exInfoQueue), Equals, 0)

	// unreadable version: fail closed
	bridge.versionErr = errors.New("mayanode unreachable")
	d.processInternal("BSC", fromRunner, 42)
	c.Check(len(d.exInfoQueue), Equals, 0)

	// chains outside the activation table do not depend on the version
	btc := newDispatcher(common.BTCChain)
	btc.processInternal(common.BTCChain, fromBlockScanner, 42)
	c.Check(len(btc.exInfoQueue), Equals, 1)

	// activated
	bridge.versionErr = nil
	bridge.version = semver.MustParse("1.136.0")
	d.processInternal("BSC", fromBlockScanner, 42)
	c.Check(len(d.exInfoQueue), Equals, 1)
}
