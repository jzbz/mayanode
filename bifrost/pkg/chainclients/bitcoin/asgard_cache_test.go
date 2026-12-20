package bitcoin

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
	ttypes "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// asgardDownBridge fails every asgard read, as MAYANode does while it restarts.
type asgardDownBridge struct {
	mayaclient.MayachainBridge
}

func (b asgardDownBridge) GetAsgardPubKeys() ([]mayaclient.PubKeyContractAddressPair, error) {
	return nil, errors.New("mayanode unavailable")
}

func (s *BitcoinSuite) vaultAddress(c *C) common.Address {
	var vaultPubKey common.PubKey
	var err error
	if common.CurrentChainNetwork == common.MainNet {
		vaultPubKey, err = common.NewPubKey("mayapub1addwnpepqw0anseu8gqs52equc5phn980d78p2c8q7t2pwl92eg4lflr92hmu9xl2za") // from PubKeys-Mainnet.json
	} else {
		vaultPubKey, err = common.NewPubKey("tmayapub1addwnpepqflvfv08t6qt95lmttd6wpf3ss8wx63e9vf6fvyuj2yy6nnyna5769e5dlr") // from PubKeys.json
	}
	c.Assert(err, IsNil)
	addr, err := vaultPubKey.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)
	return addr
}

// A failed asgard read must not make vault addresses unknown while a stale list
// is cached (THORNode e91742a061).
func (s *BitcoinSuite) TestIsAsgardAddressUsesStaleCacheOnError(c *C) {
	vault := s.vaultAddress(c)
	s.client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{vault},
		FetchedAt: time.Now().Add(-time.Hour),
	})
	s.client.bridge = asgardDownBridge{MayachainBridge: s.bridge}
	c.Assert(s.client.isAsgardAddress(vault.String()), Equals, true)
	c.Assert(s.client.isAsgardAddress("bc1qunrelated"), Equals, false)
}

// A block must be retried while the asgard list cannot be refreshed, not scanned
// with every inbound treated as unrelated (no list) or against a list that may be
// missing a new vault (stale list).
func (s *BitcoinSuite) TestFetchTxsRetriesWithoutAsgardAddresses(c *C) {
	s.client.bridge = asgardDownBridge{MayachainBridge: s.bridge}
	txs, err := s.client.FetchTxs(0, 0)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true)
	c.Assert(txs.TxArray, HasLen, 0)

	vault := s.vaultAddress(c)
	s.client.asgardCache.Store(&utxo.AsgardCache{
		Addresses: []common.Address{vault},
		FetchedAt: time.Now().Add(-time.Hour),
	})
	txs, err = s.client.FetchTxs(0, 0)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true)
	c.Assert(txs.TxArray, HasLen, 0)
}

// A deposit to a vault that became active after the last successful refresh must
// not be skipped: the block is retried until the list is refreshed, and the retry
// observes the deposit.
func (s *BitcoinSuite) TestFetchTxsRetriesDepositToNewVault(c *C) {
	newVault := s.vaultAddress(c)
	oldVault, err := ttypes.GetRandomPubKey().GetAddress(common.BTCChain)
	c.Assert(err, IsNil)
	s.client.bridge = asgardDownBridge{MayachainBridge: s.bridge}
	s.client.asgardCache.Store(&utxo.AsgardCache{Addresses: []common.Address{oldVault}, FetchedAt: time.Now().Add(-time.Hour)})
	txs, err := s.client.FetchTxs(0, 0)
	c.Assert(err, NotNil)
	c.Assert(btypes.IsRetryableBlockScanError(err), Equals, true)
	c.Assert(txs.TxArray, HasLen, 0)

	// MAYANode recovers and the refreshed list holds both vaults
	s.client.asgardCache.Store(&utxo.AsgardCache{Addresses: []common.Address{oldVault, newVault}, FetchedAt: time.Now()})
	txs, err = s.client.FetchTxs(0, 0)
	c.Assert(err, IsNil)
	c.Assert(txs.TxArray, HasLen, 1)
	c.Assert(txs.TxArray[0].To, Equals, newVault.String())
}

// The confirmation count must fail closed when the asgard list cannot be read:
// the inbound value still counts, instead of requiring no confirmation at all.
func (s *BitcoinSuite) TestConfirmationCountFailsClosedWithoutAsgardAddresses(c *C) {
	s.client.bridge = asgardDownBridge{MayachainBridge: s.bridge}
	vault := s.vaultAddress(c)
	confirm := s.client.GetConfirmationCount(types.TxIn{
		Chain: common.BTCChain,
		TxArray: []*types.TxInItem{
			{
				BlockHeight: 2,
				Tx:          "24ed2d26fd5d4e0e8fa86633e40faf1bdfc8d1903b1cd02855286312d48818a2",
				Sender:      "bc1q0s4mg25tu6termrk8egltfyme4q7sg3h0e56p3",
				To:          vault.String(),
				Coins: common.Coins{
					common.NewCoin(common.BTCAsset, cosmos.NewUint(1000*common.One)),
				},
				Memo: "MEMO",
			},
		},
	})
	c.Assert(confirm > 0, Equals, true, Commentf("confirmations: %d", confirm))
}
