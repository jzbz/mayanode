package ethereum

import (
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/rs/zerolog"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/bifrost/mayaclient"
	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	evmtypes "gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/shared/evm/types"
	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/config"
	types2 "gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// TestETHReSignAfterUnstuckCountsTheNonceOnce: once unstuck finds a signed outbound
// dropped and clears the signer cache, the re-sign competes with the old copy at the
// same nonce, so the old copy's reservation must not be charged against it (MR !885
// review). Reservations at other nonces still count, so a replacement the balance
// cannot cover next to them is still refused. The mock vault holds 10 ETH and
// always reports nonce 0; a checkpoint pins nonce 1.
func (s *EthereumSuite) TestETHReSignAfterUnstuckCountsTheNonceOnce(c *C) {
	pubkeyMgr, err := pubkeymanager.NewPubKeyManager(s.bridge, s.m)
	c.Assert(err, IsNil)
	poolMgr := mayaclient.NewPoolMgr(s.bridge)
	e, err := NewClient(s.thorKeys, config.BifrostChainConfiguration{
		ExpectedChainID: 15, // mock rpc eth_chainId
		ChainID:         common.ETHChain,
		RPCHost:         "http://" + s.server.Listener.Addr().String(),
		BlockScanner: config.BifrostBlockScannerConfiguration{
			StartBlockHeight:   1,
			HTTPRequestTimeout: time.Second,
		},
	}, nil, s.bridge, s.m, pubkeyMgr, poolMgr)
	c.Assert(err, IsNil)
	e.signingReady.Store(true)
	c.Assert(pubkeyMgr.Start(), IsNil)
	defer func() { c.Assert(pubkeyMgr.Stop(), IsNil) }()

	to := types2.GetRandomETHAddress()
	from, err := e.localPubKey.GetAddress(common.ETHChain)
	c.Assert(err, IsNil)
	item := func(memo string, amount uint64, nonce *uint64) stypes.TxOutItem {
		toi := stypes.TxOutItem{
			Chain:       common.ETHChain,
			ToAddress:   to,
			VaultPubKey: e.localPubKey,
			Coins:       common.Coins{common.NewCoin(common.ETHAsset, cosmos.NewUint(amount))},
			Memo:        memo,
			GasRate:     5,
			MaxGas:      common.Gas(common.NewCoins(common.NewCoin(common.ETHAsset, cosmos.NewUint(common.One)))),
		}
		if nonce != nil {
			toi.Checkpoint, err = json.Marshal(*nonce)
			c.Assert(err, IsNil)
		}
		return toi
	}
	reserved := func(nonce uint64) *big.Int {
		e.liabilityMu.Lock()
		defer e.liabilityMu.Unlock()
		return e.pendingLiabilities[from.String()][nonce]
	}
	nonceOne := uint64(1)
	oneETH := big.NewInt(1e18)

	// the payment at nonce 0 (5 ETH) and a small one at nonce 1 (1 ETH) fit in 10 ETH
	payment := item("MIGRATE:100", 5*common.One, nil)
	_, _, obs, err := e.SignTx(payment, 100)
	c.Assert(err, IsNil)
	c.Assert(obs, NotNil)
	_, _, _, err = e.SignTx(item("MIGRATE:101", common.One, &nonceOne), 101)
	c.Assert(err, IsNil)
	fee := new(big.Int).Sub(reserved(0), new(big.Int).Mul(big.NewInt(5), oneETH))
	c.Assert(fee.Sign() > 0 && fee.Cmp(oneETH) <= 0, Equals, true, Commentf("fee %s", fee))
	// 10 ETH minus both reservations is less than the payment needs
	c.Assert(new(big.Int).Sub(new(big.Int).Mul(big.NewInt(10), oneETH), new(big.Int).Add(reserved(0), reserved(1))).Cmp(reserved(0)) < 0, Equals, true)

	// broadcast marks it signed; unstuck then finds it dropped and clears the cache
	txHash := "0x" + obs.Tx
	c.Assert(e.signerCacheManager.SetSigned(payment.CacheHash(), payment.CacheVault(common.ETHChain), txHash), IsNil)
	raw, _, _, err := e.SignTx(payment, 102)
	c.Assert(err, IsNil)
	c.Assert(raw, IsNil, Commentf("a signed outbound is not signed again"))

	dropped := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		_, werr := rw.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":null}`))
		c.Assert(werr, IsNil)
	}))
	defer dropped.Close()
	droppedClient, err := ethclient.Dial(dropped.URL)
	c.Assert(err, IsNil)
	ethClient := e.client
	e.client = droppedClient
	c.Assert(e.unstuckTx(zerolog.Nop(), evmtypes.SignedTxItem{Hash: txHash}), IsNil)
	e.client = ethClient
	c.Assert(e.signerCacheManager.HasSigned(payment.CacheHash()), Equals, false)

	// the retry at nonce 0 is charged only for nonce 1: 10 - (1 + fee) covers 5 + fee
	raw, _, _, err = e.SignTx(payment, 103)
	c.Assert(err, IsNil, Commentf("the re-sign competes with its own dropped copy"))
	c.Assert(raw, NotNil)
	c.Assert(len(e.pendingLiabilities[from.String()]), Equals, 2)

	// genuinely insufficient: a 9 ETH replacement at nonce 0 would fit in 10 ETH
	// alone, but not next to the nonce 1 reservation
	nine := new(big.Int).Add(new(big.Int).Mul(big.NewInt(9), oneETH), fee)
	c.Assert(nine.Cmp(new(big.Int).Mul(big.NewInt(10), oneETH)) <= 0, Equals, true)
	c.Assert(nine.Cmp(new(big.Int).Sub(new(big.Int).Mul(big.NewInt(10), oneETH), reserved(1))) > 0, Equals, true)
	_, _, _, err = e.SignTx(item("MIGRATE:104", 9*common.One, nil), 104)
	c.Assert(err, NotNil)
	c.Assert(err.Error(), Matches, "insufficient gas asset balance.*")

	// and a second payment at nonce 1 still pays for nonce 0's reservation
	_, _, _, err = e.SignTx(item("MIGRATE:105", 5*common.One, &nonceOne), 105)
	c.Assert(err, NotNil)
	c.Assert(err.Error(), Matches, "insufficient gas asset balance.*")
}

// TestETHRecordLiabilityKeepsOneReservationPerNonce: a re-sign at a nonce keeps the
// larger of the two reservations there, since either copy may be the one mined.
func (s *EthereumSuite) TestETHRecordLiabilityKeepsOneReservationPerNonce(c *C) {
	e := &Client{pendingLiabilities: make(map[string]map[uint64]*big.Int)}
	e.recordLiability("vault", 3, big.NewInt(100))
	e.recordLiability("vault", 4, big.NewInt(30))
	e.recordLiability("vault", 4, big.NewInt(20))
	e.recordLiability("vault", 3, big.NewInt(120))
	c.Check(e.getPendingLiability("vault", 0, 9).Int64(), Equals, int64(150))
	c.Check(e.getPendingLiability("vault", 0, 3).Int64(), Equals, int64(30))
	c.Check(e.getPendingLiability("vault", 4, 9).Int64(), Equals, int64(30), Commentf("nonce 3 is confirmed"))
	c.Check(len(e.pendingLiabilities["vault"]), Equals, 1)
}
