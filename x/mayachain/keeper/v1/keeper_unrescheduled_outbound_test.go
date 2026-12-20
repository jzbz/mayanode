package keeperv1

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type KeeperUnrescheduledOutboundSuite struct{}

var _ = Suite(&KeeperUnrescheduledOutboundSuite{})

func unreschedItem(amount uint64) TxOutItem {
	return TxOutItem{
		Chain:       common.BTCChain,
		InHash:      GetRandomTxHash(),
		ToAddress:   GetRandomBTCAddress(),
		VaultPubKey: GetRandomPubKey(),
		Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(amount)),
	}
}

func (KeeperUnrescheduledOutboundSuite) TestKey(c *C) {
	ctx, k := setupKeeperForTest(c)
	c.Check(k.unrescheduledOutboundKey(ctx, 100, 0), Equals, "unrescheduled_outbound//100/0")
	c.Check(k.unrescheduledOutboundKey(ctx, 1234, 17), Equals, "unrescheduled_outbound//1234/17")
}

func (KeeperUnrescheduledOutboundSuite) TestSetGetRemove(c *C) {
	ctx, k := setupKeeperForTest(c)

	entries := k.GetUnrescheduledOutbounds(ctx)
	c.Check(entries, HasLen, 0)

	a := unreschedItem(1)
	b := unreschedItem(2)
	d := unreschedItem(3)
	k.SetUnrescheduledOutbound(ctx, 100, 0, a)
	k.SetUnrescheduledOutbound(ctx, 100, 1, b)
	k.SetUnrescheduledOutbound(ctx, 200, 0, d)

	entries = k.GetUnrescheduledOutbounds(ctx)
	c.Assert(entries, HasLen, 3)
	// store key order
	c.Check(entries[0].Height, Equals, int64(100))
	c.Check(entries[0].Index, Equals, 0)
	c.Check(entries[0].Item.Equals(a), Equals, true)
	c.Check(entries[1].Height, Equals, int64(100))
	c.Check(entries[1].Index, Equals, 1)
	c.Check(entries[1].Item.Equals(b), Equals, true)
	c.Check(entries[2].Height, Equals, int64(200))
	c.Check(entries[2].Index, Equals, 0)
	c.Check(entries[2].Item.Equals(d), Equals, true)

	// Setting the same (height, index) overwrites the record.
	a2 := unreschedItem(4)
	k.SetUnrescheduledOutbound(ctx, 100, 0, a2)
	entries = k.GetUnrescheduledOutbounds(ctx)
	c.Assert(entries, HasLen, 3)
	c.Check(entries[0].Item.Equals(a2), Equals, true)

	// Remove drops only that record; removing a missing record is a no-op.
	k.RemoveUnrescheduledOutbound(ctx, 100, 0)
	k.RemoveUnrescheduledOutbound(ctx, 300, 5)
	entries = k.GetUnrescheduledOutbounds(ctx)
	c.Assert(entries, HasLen, 2)
	c.Check(entries[0].Height, Equals, int64(100))
	c.Check(entries[0].Index, Equals, 1)
	c.Check(entries[1].Height, Equals, int64(200))

	k.RemoveUnrescheduledOutbound(ctx, 100, 1)
	k.RemoveUnrescheduledOutbound(ctx, 200, 0)
	entries = k.GetUnrescheduledOutbounds(ctx)
	c.Check(entries, HasLen, 0)
}

// An undecodable record is skipped by the read-only listing, which leaves it in
// the store. PruneMalformedUnrescheduledOutbounds returns the same records and, in
// the same pass, deletes the undecodable ones; decodable records are kept.
func (KeeperUnrescheduledOutboundSuite) TestMalformedRecordSkippedAndRemoved(c *C) {
	ctx, k := setupKeeperForTest(c)
	a := unreschedItem(1)
	k.SetUnrescheduledOutbound(ctx, 100, 0, a)
	store := ctx.KVStore(k.storeKey)
	badValue := []byte(k.unrescheduledOutboundKey(ctx, 100, 1))
	store.Set(badValue, []byte{0xff, 0xff, 0xff})
	badKey := []byte(k.GetKey(ctx, prefixUnrescheduledOutbound, "100/x"))
	store.Set(badKey, k.cdc.MustMarshal(&TxOut{Height: 100, TxArray: []TxOutItem{unreschedItem(2)}}))
	twoItems := []byte(k.unrescheduledOutboundKey(ctx, 100, 2))
	store.Set(twoItems, k.cdc.MustMarshal(&TxOut{Height: 100, TxArray: []TxOutItem{unreschedItem(3), unreschedItem(4)}}))
	b := unreschedItem(5)
	k.SetUnrescheduledOutbound(ctx, 200, 0, b)

	entries := k.GetUnrescheduledOutbounds(ctx)
	c.Assert(entries, HasLen, 2)
	c.Check(entries[0].Item.Equals(a), Equals, true)
	c.Check(entries[1].Item.Equals(b), Equals, true)
	// The listing does not write.
	c.Check(store.Has(badValue), Equals, true)
	c.Check(store.Has(badKey), Equals, true)
	c.Check(store.Has(twoItems), Equals, true)

	entries, removed := k.PruneMalformedUnrescheduledOutbounds(ctx)
	c.Check(removed, Equals, 3)
	c.Assert(entries, HasLen, 2)
	c.Check(entries[0].Item.Equals(a), Equals, true)
	c.Check(entries[1].Item.Equals(b), Equals, true)
	c.Check(store.Has(badValue), Equals, false)
	c.Check(store.Has(badKey), Equals, false)
	c.Check(store.Has(twoItems), Equals, false)
	c.Check(store.Has([]byte(k.unrescheduledOutboundKey(ctx, 100, 0))), Equals, true)
	c.Check(store.Has([]byte(k.unrescheduledOutboundKey(ctx, 200, 0))), Equals, true)

	entries, removed = k.PruneMalformedUnrescheduledOutbounds(ctx)
	c.Check(removed, Equals, 0)
	c.Check(entries, HasLen, 2)
}
