package common

import (
	cosmos "gitlab.com/mayachain/mayanode/common/cosmos"
	. "gopkg.in/check.v1"
)

type TxSuite struct{}

var _ = Suite(&TxSuite{})

func (s TxSuite) TestTxID(c *C) {
	ID := "A7DA8FF1B7C290616D68A276F30AC618315E6CCE982EB8F7A79339E163798F49"
	tx, err := NewTxID(ID)
	c.Assert(err, IsNil)
	c.Check(tx.String(), Equals, ID)
	c.Check(tx.IsEmpty(), Equals, false)
	c.Check(tx.Equals(TxID(ID)), Equals, true)

	// check eth hash
	_, err = NewTxID("0xb41cf456e942f3430681298c503def54b79a96e3373ef9d44ea314d7eae41952")
	c.Assert(err, IsNil)

	// native multi-message deposits get an indexed txID
	indexed, err := NewTxID("ddfb48d1a6084fd41fe1d37bb5a950234f4aed3cf8036aed12633389bdc37db9-12")
	c.Assert(err, IsNil)
	c.Check(indexed.String(), Equals, "DDFB48D1A6084FD41FE1D37BB5A950234F4AED3CF8036AED12633389BDC37DB9-12")
	_, err = NewTxID("DDFB48D1A6084FD41FE1D37BB5A950234F4AED3CF8036AED12633389BDC37DB9-")
	c.Assert(err, NotNil)
	_, err = NewTxID("DDFB48D1A6084FD41FE1D37BB5A950234F4AED3CF8036AED12633389BDC37DB9-x")
	c.Assert(err, NotNil)
	_, err = NewTxID("bogus")
	c.Check(err, NotNil)
}

func (s TxSuite) TestTx(c *C) {
	id, err := NewTxID("0xb41cf456e942f3430681298c503def54b79a96e3373ef9d44ea314d7eae41952")
	c.Assert(err, IsNil)
	tx := NewTx(
		id,
		Address("bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6"),
		Address("bnb1lejrrtta9cgr49fuh7ktu3sddhe0ff7wenlpn6"),
		Coins{NewCoin(BNBAsset, cosmos.NewUint(5*One))},
		BNBGasFeeSingleton,
		"hello memo",
	)
	c.Check(tx.ID.Equals(id), Equals, true)
	c.Check(tx.IsEmpty(), Equals, false)
	c.Check(tx.FromAddress.IsEmpty(), Equals, false)
	c.Check(tx.ToAddress.IsEmpty(), Equals, false)
	c.Assert(tx.Coins, HasLen, 1)
	c.Check(tx.Coins[0].Equals(NewCoin(BNBAsset, cosmos.NewUint(5*One))), Equals, true)
	c.Check(tx.Memo, Equals, "hello memo")
}
