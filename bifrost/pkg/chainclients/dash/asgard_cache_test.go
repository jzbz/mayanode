package dash

import (
	"errors"
	"time"

	. "gopkg.in/check.v1"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
)

// asgardDownBridge fails every asgard read, as MAYANode does while it restarts.
type asgardDownBridge struct {
	mayaclient.MayachainBridge
}

func (b asgardDownBridge) GetAsgardPubKeys() ([]mayaclient.PubKeyContractAddressPair, error) {
	return nil, errors.New("mayanode unavailable")
}

// ageAsgardCache loads the asgard list from the working bridge and makes it stale.
func (s *DashSuite) ageAsgardCache(c *C) {
	addresses, err := s.client.getAsgardAddresses()
	c.Assert(err, IsNil)
	c.Assert(len(addresses) > 0, Equals, true)
	s.client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: addresses,
		FetchedAt: time.Now().Add(-time.Hour),
	})
}

// A failed asgard read must not make vault addresses unknown while a stale list
// is cached (THORNode e91742a061).
func (s *DashSuite) TestIsAsgardAddressUsesStaleCacheOnError(c *C) {
	s.ageAsgardCache(c)
	vault := s.client.asgardCache.Load().Addresses[0]
	s.client.bridge = asgardDownBridge{MayachainBridge: s.bridge}
	defer func() { s.client.bridge = s.bridge }()
	c.Assert(s.client.isAsgardAddress(vault.String()), Equals, true)
	c.Assert(s.client.isAsgardAddress("XunrelatedAddress"), Equals, false)
}

// A block must be retried while the asgard list cannot be refreshed, not scanned
// with every inbound treated as unrelated (no list) or against a list that may be
// missing a new vault (stale list). Once the list is refreshed the block is scanned.
func (s *DashSuite) TestFetchTxsRetriesWithoutAsgardAddresses(c *C) {
	s.client.asgardCache.Store(nil)
	s.client.bridge = asgardDownBridge{MayachainBridge: s.bridge}
	defer func() { s.client.bridge = s.bridge }()
	txs, err := s.client.FetchTxs(0, 0)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true)
	c.Assert(txs.TxArray, HasLen, 0)

	s.client.bridge = s.bridge
	s.client.asgardCache.Store(nil)
	s.ageAsgardCache(c)
	stale := s.client.asgardCache.Load()
	s.client.bridge = asgardDownBridge{MayachainBridge: s.bridge}
	txs, err = s.client.FetchTxs(0, 0)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true)
	c.Assert(txs.TxArray, HasLen, 0)

	// MAYANode recovers and the list is refreshed
	s.client.asgardCache.Store(&utxo.AsgardCache{Addresses: stale.Addresses, FetchedAt: time.Now()})
	txs, err = s.client.FetchTxs(0, 0)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 3)
}
