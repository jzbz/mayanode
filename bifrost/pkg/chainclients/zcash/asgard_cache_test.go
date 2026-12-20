package zcash

import (
	"errors"
	"time"

	. "gopkg.in/check.v1"

	btypes "gitlab.com/mayachain/mayanode/bifrost/blockscanner/types"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	"gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// asgardDownBridge fails every asgard read, as MAYANode does while it restarts.
type asgardDownBridge struct {
	mayaclient.MayachainBridge
}

func (b asgardDownBridge) GetAsgardPubKeys() ([]mayaclient.PubKeyContractAddressPair, error) {
	return nil, errors.New("mayanode unavailable")
}

// withAsgardDown makes every asgard read fail until the returned func restores
// the working bridge and the cache the suite had.
func (s *ZcashSuite) withAsgardDown() func() {
	originalCache := s.client.asgardCache.Load()
	s.client.bridge = asgardDownBridge{MayachainBridge: s.bridge}
	return func() {
		s.client.bridge = s.bridge
		s.client.asgardCache.Store(originalCache)
	}
}

// staleAsgardCache loads the asgard list from the working bridge and returns it
// as a cache entry older than its ttl.
func (s *ZcashSuite) staleAsgardCache(c *C) *utxo.AsgardCache {
	addresses, err := utxo.GetAsgardAddresses(s.client.cfg.ChainID, s.bridge)
	c.Assert(err, IsNil)
	c.Assert(len(addresses) > 0, Equals, true)
	return &utxo.AsgardCache{Addresses: addresses, FetchedAt: time.Now().Add(-time.Hour)}
}

// A failed asgard read must not make vault addresses unknown while a stale list
// is cached (THORNode e91742a061).
func (s *ZcashSuite) TestIsAsgardAddressUsesStaleCacheOnError(c *C) {
	stale := s.staleAsgardCache(c)
	defer s.withAsgardDown()()
	s.client.asgardCache.Store(stale)

	addresses, err := s.client.getAsgardAddresses()
	c.Assert(err, NotNil)
	c.Assert(addresses, DeepEquals, stale.Addresses)
	c.Assert(s.client.isAsgardAddress(stale.Addresses[0].String()), Equals, true)
	c.Assert(s.client.isAsgardAddress("tmLqsSEy6cDjcTnRUd3ENKu1wWAckuiVUFx"), Equals, false)
}

// A block must be retried while the asgard list cannot be refreshed, not scanned
// with every inbound treated as unrelated (no list) or against a list that may be
// missing a new vault (stale list).
func (s *ZcashSuite) TestFetchTxsRetriesWithoutAsgardAddresses(c *C) {
	stale := s.staleAsgardCache(c)
	defer s.withAsgardDown()()

	s.client.asgardCache.Store(nil)
	txs, err := s.client.FetchTxs(182, 182)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true)
	c.Assert(txs.TxArray, HasLen, 0)

	s.client.asgardCache.Store(stale)
	txs, err = s.client.FetchTxs(182, 182)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true)
	c.Assert(txs.TxArray, HasLen, 0)
}

// A deposit to a vault that became active after the last successful refresh must
// not be skipped: the block is retried until the list is refreshed, and the retry
// observes the deposit.
func (s *ZcashSuite) TestFetchTxsRetriesDepositToNewVault(c *C) {
	newVault := s.staleAsgardCache(c).Addresses[0] // block 182 pays the first vault of pubKeys.json
	oldVault, err := types2.GetRandomPubKey().GetAddress(common.ZECChain)
	c.Assert(err, IsNil)
	defer s.withAsgardDown()()

	s.client.asgardCache.Store(&utxo.AsgardCache{Addresses: []common.Address{oldVault}, FetchedAt: time.Now().Add(-time.Hour)})
	txs, err := s.client.FetchTxs(182, 182)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true)
	c.Assert(txs.TxArray, HasLen, 0)

	// MAYANode recovers and the refreshed list holds both vaults
	s.client.asgardCache.Store(&utxo.AsgardCache{Addresses: []common.Address{oldVault, newVault}, FetchedAt: time.Now()})
	txs, err = s.client.FetchTxs(182, 182)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 1)
	c.Assert(txs.TxArray[0].Tx, Equals, "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9")
	c.Assert(txs.TxArray[0].To, Equals, newVault.String())
}

// The confirmation count must fail closed when the asgard list cannot be read:
// the inbound value still counts, instead of requiring no confirmation at all.
func (s *ZcashSuite) TestConfirmationCountFailsClosedWithoutAsgardAddresses(c *C) {
	stale := s.staleAsgardCache(c)
	defer s.withAsgardDown()()
	s.client.asgardCache.Store(nil)

	txIn := types.TxIn{
		Chain: common.ZECChain,
		TxArray: []*types.TxInItem{
			{
				BlockHeight: 182,
				Tx:          "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9",
				Sender:      "tmLqsSEy6cDjcTnRUd3ENKu1wWAckuiVUFx",
				To:          stale.Addresses[0].String(),
				Coins: common.Coins{
					common.NewCoin(common.ZECAsset, cosmos.NewUint(1000*common.One)),
				},
				Memo: "MEMO",
			},
		},
	}
	confirm := s.client.GetConfirmationCount(txIn)
	c.Assert(confirm > 0, Equals, true, Commentf("confirmations: %d", confirm))

	s.client.asgardCache.Store(stale)
	c.Assert(s.client.GetConfirmationCount(txIn), Equals, confirm)
}

// The mocknet MaxConfAdjustment caps every confirmation count at 1, so the count
// alone cannot show which value was counted. Check the value the confirmation
// counting uses while the asgard read fails: a customer deposit always counts,
// and a vault spend is left out only when the stale list holds the vault. With
// no list at all the spend counts too, which only raises the confirmations.
func (s *ZcashSuite) TestConfirmationValueWithoutAsgardAddresses(c *C) {
	stale := s.staleAsgardCache(c)
	vault := stale.Addresses[0]
	customer := "tmLqsSEy6cDjcTnRUd3ENKu1wWAckuiVUFx"
	defer s.withAsgardDown()()
	s.client.asgardCache.Store(nil)

	amount := cosmos.NewUint(1000 * common.One)
	txIn := func(from, to string) types.TxIn {
		return types.TxIn{
			Chain: common.ZECChain,
			TxArray: []*types.TxInItem{
				{
					BlockHeight: 182,
					Tx:          "eaa37079406851ba2269a213f2e75c78950d1e8f44eb593f5ee1ea46f7f0cfd9",
					Sender:      from,
					To:          to,
					Coins:       common.Coins{common.NewCoin(common.ZECAsset, amount)},
					Memo:        "MEMO",
				},
			},
		}
	}
	deposit := txIn(customer, vault.String())
	vaultSpend := txIn(vault.String(), customer)
	countedValue := func(txIn types.TxIn) cosmos.Uint {
		addresses, err := s.client.getAsgardAddresses()
		c.Assert(err, NotNil)
		return txIn.GetTotalTransactionValue(common.ZECAsset, addresses)
	}

	// no cache: fail closed
	c.Assert(countedValue(deposit).String(), Equals, amount.String())
	c.Assert(countedValue(vaultSpend).String(), Equals, amount.String())

	// stale cache holding the vault
	s.client.asgardCache.Store(stale)
	c.Assert(countedValue(deposit).String(), Equals, amount.String())
	c.Assert(countedValue(vaultSpend).String(), Equals, "0")
}
