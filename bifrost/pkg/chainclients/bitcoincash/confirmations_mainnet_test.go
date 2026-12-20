//go:build !mocknet
// +build !mocknet

package bitcoincash

import (
	"errors"

	. "gopkg.in/check.v1"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

func (s *BCHSuite) deck(height int64, sats uint64, sender string) stypes.TxIn {
	return stypes.TxIn{Chain: common.BCHChain, TxArray: []*stypes.TxInItem{{
		BlockHeight: height, Tx: nextTxID(), To: s.vaultAddr, Sender: sender, Memo: "=:MAYA.CACAO:maya1x",
		Coins: common.Coins{common.NewCoin(common.BCHAsset, cosmos.NewUint(sats))},
	}}}
}

// Confirmations = value / (block subsidy * ConfMultiplierBasisPoints-BCH),
// capped by MaxConfirmations-BCH, floored at min_confirmations. The coinbase
// (subsidy plus fees the miner can pay itself) is never read.
func (s *BCHSuite) TestConfirmationsSubsidyOnly(c *C) {
	_, _, user := s.newUser(c)
	const height = 900_000 // 3.125 BCH subsidy on mainnet
	c.Assert(s.client.blockSubsidy(height), Equals, uint64(312_500_000))

	// the deposit's own block pays a coinbase of 1000 BCH in fees: irrelevant
	coinbase := txResult{Txid: nextTxID(), Vin: []vinResult{{Coinbase: "03"}}, Vout: []voutResult{scriptOut(1003.125, 0, s.vaultScript, "pubkeyhash")}}
	s.setBlock(height, coinbase)
	s.node.resetCalls()

	c.Check(s.client.GetConfirmationCount(s.deck(height, 1000*common.One, user)), Equals, int64(320))
	c.Check(s.client.GetConfirmationCount(s.deck(height, common.One, user)), Equals, int64(defaultMinConfirmations))
	c.Check(s.node.callCount("getblock"), Equals, 0)

	s.bridge.mimir["MaxConfirmations-BCH"] = 72
	c.Check(s.client.GetConfirmationCount(s.deck(height, 1000*common.One, user)), Equals, int64(72))
	s.bridge.mimir["MaxConfirmations-BCH"] = 3 // below the floor: the floor wins
	c.Check(s.client.GetConfirmationCount(s.deck(height, 1000*common.One, user)), Equals, int64(defaultMinConfirmations))
	s.bridge.mimir["MaxConfirmations-BCH"] = 72
	s.bridge.mimir["ConfMultiplierBasisPoints-BCH"] = 5000
	c.Check(s.client.GetConfirmationCount(s.deck(height, 30*common.One, user)), Equals, int64(19)) // 30 / 1.5625

	// a vault spend carries no inbound value and waits for nothing
	c.Check(s.client.GetConfirmationCount(s.deck(height, 1000*common.One, s.vaultAddr)), Equals, int64(0))
}

// The confirmation count fails closed when the vault list is unknown: a vault
// spend then counts as inbound value instead of every deck falling back to the
// floor.
func (s *BCHSuite) TestConfirmationsFailClosedWithoutAsgards(c *C) {
	const height = 10
	subsidy := s.client.blockSubsidy(height)
	c.Assert(subsidy > 0, Equals, true)
	deck := func(sender string) stypes.TxIn {
		return stypes.TxIn{Chain: common.BCHChain, TxArray: []*stypes.TxInItem{{
			BlockHeight: height, Tx: nextTxID(), Sender: sender, To: s.vaultAddr,
			Coins: common.Coins{common.NewCoin(common.BCHAsset, cosmos.NewUint(20*subsidy))},
		}}}
	}
	_, _, userAddr := s.newUser(c)

	// vault list known: an inbound waits value/subsidy blocks, a vault spend none
	c.Check(s.client.GetConfirmationCount(deck(userAddr)), Equals, int64(20))
	c.Check(s.client.GetConfirmationCount(deck(s.vaultAddr)), Equals, int64(0))

	// stale list after a failed refresh: same answers
	s.expireAsgardCache()
	s.bridge.asgardErr = errors.New("mayanode unavailable")
	c.Check(s.client.GetConfirmationCount(deck(userAddr)), Equals, int64(20))
	c.Check(s.client.GetConfirmationCount(deck(s.vaultAddr)), Equals, int64(0))

	// no list at all: the inbound is not cut to the floor and the vault spend
	// is counted too
	s.client.asgardCache.Store(nil)
	s.client.asgardFetchFailedAt.Store(0)
	c.Check(s.client.GetConfirmationCount(deck(userAddr)), Equals, int64(20))
	c.Check(s.client.GetConfirmationCount(deck(s.vaultAddr)), Equals, int64(20))
}
