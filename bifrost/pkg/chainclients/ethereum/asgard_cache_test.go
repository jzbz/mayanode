package ethereum

import (
	"errors"
	"time"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/utxo"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// asgardDownBridge fails every asgard read, as MAYANode does while it restarts.
type asgardDownBridge struct {
	mayaclient.MayachainBridge
}

func (b asgardDownBridge) GetAsgardPubKeys() ([]mayaclient.PubKeyContractAddressPair, error) {
	return nil, errors.New("mayanode unavailable")
}

func (s *EthereumSuite) newAsgardCacheTestClient(c *C) *Client {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	e, err := NewClient(s.thorKeys, config.BifrostChainConfiguration{
		ChainID:         common.ETHChain,
		RPCHost:         "http://" + s.server.Listener.Addr().String(),
		ExpectedChainID: 15, // mock rpc eth_chainId
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:   1, // avoids querying mayachain for block height
			HTTPRequestTimeout: time.Second,
		},
	}, nil, s.bridge, s.m, pubkeyMgr, mayaclient.NewPoolMgr(s.bridge))
	c.Assert(err, IsNil)
	c.Assert(e, NotNil)
	e.bridge = asgardDownBridge{MayachainBridge: s.bridge}
	return e
}

func ethAddress(c *C) common.Address {
	addr, err := types2.GetRandomPubKey().GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	return addr
}

// A failed asgard read must return the last known addresses, not drop them
// (THORNode e91742a061).
func (s *EthereumSuite) TestGetAsgardAddressesKeepsStaleCacheOnError(c *C) {
	e := s.newAsgardCacheTestClient(c)
	stale := []common.Address{ethAddress(c)}
	e.asgardCache.Store(&utxo.AsgardCache{Addresses: stale, FetchedAt: time.Now().Add(-time.Hour)})

	addresses, err := e.getAsgardAddresses()
	c.Assert(err, NotNil)
	c.Assert(addresses, DeepEquals, stale)
	c.Assert(e.asgardCache.Load().Addresses, DeepEquals, stale)
}

// The confirmation count must fail closed when the asgard list cannot be read:
// the inbound value still counts, instead of requiring no confirmation at all.
func (s *EthereumSuite) TestConfirmationCountFailsClosedWithoutAsgardAddresses(c *C) {
	e := s.newAsgardCacheTestClient(c)
	vault := ethAddress(c)
	txIn := stypes.TxIn{
		Chain: common.ETHChain,
		TxArray: []*stypes.TxInItem{
			{
				BlockHeight: 1,
				Tx:          "4D91ADAFA69765E7805B5FF2F3A0BA1DBE69E37A1CFCD20C48B99C528AA3EE87",
				Memo:        "MEMO",
				Sender:      ethAddress(c).String(),
				To:          vault.String(),
				Coins: common.Coins{
					common.NewCoin(common.ETHAsset, cosmos.NewUint(1000000)),
				},
			},
		},
	}

	// no cache at all
	c.Assert(e.GetConfirmationCount(txIn), Equals, int64(2))

	// stale cache
	e.asgardCache.Store(&utxo.AsgardCache{Addresses: []common.Address{vault}, FetchedAt: time.Now().Add(-time.Hour)})
	c.Assert(e.GetConfirmationCount(txIn), Equals, int64(2))
}

// The mocknet MaxConfAdjustment caps every confirmation count at 1, so the count
// alone cannot show which value was counted. Check the value the confirmation
// counting uses while the asgard read fails: a customer deposit always counts,
// and a vault spend is left out only when the stale list holds the vault. With
// no list at all the spend counts too, which only raises the confirmations.
func (s *EthereumSuite) TestConfirmationValueWithoutAsgardAddresses(c *C) {
	e := s.newAsgardCacheTestClient(c)
	vault := ethAddress(c)
	customer := ethAddress(c)
	amount := cosmos.NewUint(1000000)
	txIn := func(from, to common.Address) stypes.TxIn {
		return stypes.TxIn{
			Chain: common.ETHChain,
			TxArray: []*stypes.TxInItem{
				{
					BlockHeight: 1,
					Tx:          "4D91ADAFA69765E7805B5FF2F3A0BA1DBE69E37A1CFCD20C48B99C528AA3EE87",
					Memo:        "MEMO",
					Sender:      from.String(),
					To:          to.String(),
					Coins:       common.Coins{common.NewCoin(common.ETHAsset, amount)},
				},
			},
		}
	}
	deposit := txIn(customer, vault)
	vaultSpend := txIn(vault, customer)
	countedValue := func(txIn stypes.TxIn) cosmos.Uint {
		addresses, err := e.getAsgardAddresses()
		c.Assert(err, NotNil)
		return e.getTotalTransactionValue(txIn, addresses)
	}

	// no cache: fail closed
	c.Assert(countedValue(deposit).String(), Equals, amount.String())
	c.Assert(countedValue(vaultSpend).String(), Equals, amount.String())

	// stale cache holding the vault
	e.asgardCache.Store(&utxo.AsgardCache{Addresses: []common.Address{vault}, FetchedAt: time.Now().Add(-time.Hour)})
	c.Assert(countedValue(deposit).String(), Equals, amount.String())
	c.Assert(countedValue(vaultSpend).String(), Equals, "0")
}
