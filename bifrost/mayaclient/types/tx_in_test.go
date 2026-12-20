package types

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type TxInSuite struct{}

var _ = Suite(&TxInSuite{})

func (s *TxInSuite) TestTxInItemEquals(c *C) {
	limit := cosmos.NewUint(5)
	item := func() *TxInItem {
		l := limit
		return &TxInItem{
			BlockHeight:           10,
			Tx:                    "5VERv8NMvzbJMEkV8xnrLkEaWRtSz9CosKDYjCJjBRnbJLgp8uirBgmQpjKhoR4tjF3ZpRzrFmBV6UjKdiSZkQUW",
			Memo:                  "SWAP:BTC.BTC:addr",
			Sender:                "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM",
			To:                    "HN7cABqLq46Es1jh92dQQisAq662SmxELLLsHHe4YWrH",
			Coins:                 common.Coins{common.NewCoin(common.SOLAsset, cosmos.NewUint(100)), common.NewCoin(common.BTCAsset, cosmos.NewUint(1))},
			Gas:                   common.Gas{common.NewCoin(common.SOLAsset, cosmos.NewUint(5)), common.NewCoin(common.BTCAsset, cosmos.NewUint(1))},
			ObservedVaultPubKey:   common.PubKey("tmayapub1addwnpepq2jgpsw2lalzuk7sgtmyakj7l6890f5cfpwjyfp8k4y4t7cw2vk8vvgpt43"),
			Aggregator:            "agg",
			AggregatorTarget:      "target",
			AggregatorTargetLimit: &l,
		}
	}
	a := item()
	c.Check(a.Equals(item()), Equals, true)
	c.Check(a.EqualsIgnoreVault(item()), Equals, true)

	// coins and gas in another order are the same, and the comparison does
	// not reorder the items' gas
	b := item()
	b.Coins[0], b.Coins[1] = b.Coins[1], b.Coins[0]
	b.Gas[0], b.Gas[1] = b.Gas[1], b.Gas[0]
	c.Check(a.Equals(b), Equals, true)
	c.Check(b.Gas[0].Asset.Equals(common.BTCAsset), Equals, true)

	// the vault only matters to Equals
	b = item()
	b.ObservedVaultPubKey = common.EmptyPubKey
	c.Check(a.Equals(b), Equals, false)
	c.Check(a.EqualsIgnoreVault(b), Equals, true)

	for name, change := range map[string]func(*TxInItem){
		"height": func(t *TxInItem) { t.BlockHeight++ },
		"tx case": func(t *TxInItem) {
			t.Tx = "5verv8NMvzbJMEkV8xnrLkEaWRtSz9CosKDYjCJjBRnbJLgp8uirBgmQpjKhoR4tjF3ZpRzrFmBV6UjKdiSZkQUW"
		},
		"memo":       func(t *TxInItem) { t.Memo = "SWAP:BTC.BTC:other" },
		"sender":     func(t *TxInItem) { t.Sender = "9wzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM" },
		"to":         func(t *TxInItem) { t.To = t.Sender },
		"coins":      func(t *TxInItem) { t.Coins = t.Coins[:1] },
		"gas":        func(t *TxInItem) { t.Gas[0].Amount = cosmos.NewUint(6) },
		"aggregator": func(t *TxInItem) { t.Aggregator = "" },
		"target":     func(t *TxInItem) { t.AggregatorTarget = "" },
		"limit":      func(t *TxInItem) { l := cosmos.NewUint(6); t.AggregatorTargetLimit = &l },
		"no limit":   func(t *TxInItem) { t.AggregatorTargetLimit = nil },
	} {
		b = item()
		change(b)
		c.Check(a.Equals(b), Equals, false, Commentf(name))
		c.Check(a.EqualsIgnoreVault(b), Equals, false, Commentf(name))
	}

	var nilItem *TxInItem
	c.Check(nilItem.Equals(nil), Equals, true)
	c.Check(nilItem.Equals(a), Equals, false)
	c.Check(a.Equals(nil), Equals, false)
}
