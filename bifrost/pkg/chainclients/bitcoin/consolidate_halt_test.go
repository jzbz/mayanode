package bitcoin

import (
	"errors"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// haltTestBridge serves the halt mimirs and counts how far consolidation gets:
// FetchNodeStatus is its first call after the halt check.
type haltTestBridge struct {
	mayaclient.MayachainBridge
	mimir       map[string]int64
	mimirErr    bool
	statusCalls *int
}

func (b haltTestBridge) GetMimir(key string) (int64, error) {
	if b.mimirErr {
		return 0, errors.New("mimir unavailable")
	}
	if v, ok := b.mimir[key]; ok {
		return v, nil
	}
	return -1, nil
}

func (b haltTestBridge) FetchNodeStatus() (types.NodeStatus, error) {
	*b.statusCalls++
	return types.NodeStatus_Standby, nil
}

// Consolidation signs outside bifrost/signer, so it must honour HALTSIGNING and
// HALTSIGNINGBTC itself.
func (s *BitcoinSuite) TestConsolidateUTXOsHonoursHaltSigning(c *C) {
	orig := s.client.bridge
	defer func() { s.client.bridge = orig }()
	for _, tc := range []struct {
		mimir    map[string]int64
		mimirErr bool
		proceeds bool
	}{
		{mimir: map[string]int64{}, proceeds: true},
		{mimir: map[string]int64{"HALTSIGNING": 1}},
		{mimir: map[string]int64{"HALTSIGNINGBTC": 1}},
		{mimir: map[string]int64{"HALTSIGNINGDASH": 1}, proceeds: true},
		{mimirErr: true},
	} {
		calls := 0
		s.client.bridge = haltTestBridge{MayachainBridge: orig, mimir: tc.mimir, mimirErr: tc.mimirErr, statusCalls: &calls}
		s.client.wg.Add(1)
		s.client.consolidateInProgress.Store(true)
		s.client.consolidateUTXOs()
		c.Check(calls > 0, Equals, tc.proceeds, Commentf("%+v", tc.mimir))
		c.Check(s.client.consolidateInProgress.Load(), Equals, false)
	}
}
