package types

import (
	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type TypeObservedTxSuite struct{}

var _ = Suite(&TypeObservedTxSuite{})

func (s TypeObservedTxSuite) TestVoter(c *C) {
	txID := GetRandomTxHash()
	bnb := GetRandomBNBAddress()
	acc1 := GetRandomBech32Addr()
	acc2 := GetRandomBech32Addr()
	acc3 := GetRandomBech32Addr()
	acc4 := GetRandomBech32Addr()

	accConsPub1 := GetRandomBech32ConsensusPubKey()
	accConsPub2 := GetRandomBech32ConsensusPubKey()
	accConsPub3 := GetRandomBech32ConsensusPubKey()
	accConsPub4 := GetRandomBech32ConsensusPubKey()

	accPubKeySet1 := GetRandomPubKeySet()
	accPubKeySet2 := GetRandomPubKeySet()
	accPubKeySet3 := GetRandomPubKeySet()
	accPubKeySet4 := GetRandomPubKeySet()

	tx1 := GetRandomTx()
	tx1.Memo = "hello"
	tx2 := GetRandomTx()
	observePoolAddr := GetRandomPubKey()
	voter := NewObservedTxVoter(txID, nil)

	obTx1 := NewObservedTx(tx1, 0, observePoolAddr, 1)
	obTx2 := NewObservedTx(tx2, 0, observePoolAddr, 1)

	c.Check(len(obTx1.String()) > 0, Equals, true)

	voter.Add(obTx1, acc1)
	c.Assert(voter.Txs, HasLen, 1)

	voter.Add(obTx1, acc1) // check THORNode don't duplicate the same signer
	c.Assert(voter.Txs, HasLen, 1)
	c.Assert(voter.Txs[0].Signers, HasLen, 1)

	voter.Add(obTx1, acc2) // append a signature
	c.Assert(voter.Txs, HasLen, 1)
	c.Assert(voter.Txs[0].Signers, HasLen, 2)

	voter.Add(obTx2, acc1) // same validator seeing a different version of tx
	c.Assert(voter.Txs, HasLen, 2)
	c.Assert(voter.Txs[0].Signers, HasLen, 2)

	voter.Add(obTx2, acc3) // second version
	c.Assert(voter.Txs, HasLen, 2)
	c.Assert(voter.Txs[0].Signers, HasLen, 2)
	c.Assert(voter.Txs[1].Signers, HasLen, 2)

	obTx1Finalised := NewObservedTx(tx1, 1, observePoolAddr, 1)
	obTx2Finalised := NewObservedTx(tx2, 1, observePoolAddr, 1)

	voter.Add(obTx1Finalised, acc1)
	c.Assert(voter.Txs, HasLen, 3)

	voter.Add(obTx1Finalised, acc1) // check THORNode don't duplicate the same signer
	c.Assert(voter.Txs, HasLen, 3)
	c.Assert(voter.Txs[2].Signers, HasLen, 1)

	voter.Add(obTx1Finalised, acc2) // append a signature
	c.Assert(voter.Txs, HasLen, 3)
	c.Assert(voter.Txs[2].Signers, HasLen, 2)

	voter.Add(obTx2Finalised, acc1) // same validator seeing a different version of tx
	c.Assert(voter.Txs, HasLen, 4)
	c.Assert(voter.Txs[3].Signers, HasLen, 1)

	voter.Add(obTx2Finalised, acc3) // second version
	c.Assert(voter.Txs, HasLen, 4)
	c.Assert(voter.Txs[2].Signers, HasLen, 2)
	c.Assert(voter.Txs[3].Signers, HasLen, 2)

	trusts3 := NodeAccounts{
		NodeAccount{
			NodeAddress:         acc1,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet1,
			ValidatorConsPubKey: accConsPub1,
		},
		NodeAccount{
			NodeAddress:         acc2,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet2,
			ValidatorConsPubKey: accConsPub2,
		},
		NodeAccount{
			NodeAddress:         acc3,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet3,
			ValidatorConsPubKey: accConsPub3,
		},
	}
	trusts4 := NodeAccounts{
		NodeAccount{
			NodeAddress:         acc1,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet1,
			ValidatorConsPubKey: accConsPub1,
		},
		NodeAccount{
			NodeAddress:         acc2,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet2,
			ValidatorConsPubKey: accConsPub2,
		},
		NodeAccount{
			NodeAddress:         acc3,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet3,
			ValidatorConsPubKey: accConsPub3,
		},
		NodeAccount{
			NodeAddress:         acc4,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet4,
			ValidatorConsPubKey: accConsPub4,
		},
	}

	tx := voter.GetTx(trusts3)
	c.Check(tx.Tx.Memo, Equals, "hello")
	txFinalised := voter.GetTx(trusts3)
	c.Check(txFinalised.Tx.Memo, Equals, "hello")
	voter.Tx = ObservedTx{} // reset the final observed tx
	tx = voter.GetTx(trusts4)
	c.Check(tx.IsEmpty(), Equals, true)
	c.Assert(voter.HasConsensus(trusts3), Equals, true)
	voter.Tx = ObservedTx{} // reset the final observed tx
	c.Check(voter.HasConsensus(trusts4), Equals, false)
	c.Check(voter.Key().Equals(txID), Equals, true)
	c.Check(voter.String() == txID.String(), Equals, true)

	voter.Tx = ObservedTx{}
	txFinalised = voter.GetTx(trusts4)
	c.Check(txFinalised.IsEmpty(), Equals, true)
	c.Check(voter.HasFinalised(trusts3), Equals, true)
	voter.Tx = ObservedTx{}
	c.Check(voter.HasFinalised(trusts4), Equals, false)
	c.Check(voter.Key().Equals(txID), Equals, true)
	c.Check(voter.String() == txID.String(), Equals, true)

	thorchainCoins := common.Coins{
		common.NewCoin(common.BaseAsset(), cosmos.NewUint(100)),
		common.NewCoin(common.BNBAsset, cosmos.NewUint(100)),
	}
	inputs := []struct {
		coins           common.Coins
		memo            string
		sender          common.Address
		observePoolAddr common.PubKey
		blockHeight     int64
	}{
		{
			coins:           nil,
			memo:            "test",
			sender:          bnb,
			observePoolAddr: observePoolAddr,
			blockHeight:     1024,
		},
		{
			coins:           common.Coins{},
			memo:            "test",
			sender:          bnb,
			observePoolAddr: observePoolAddr,
			blockHeight:     1024,
		},
		{
			coins:           thorchainCoins,
			memo:            "test",
			sender:          common.NoAddress,
			observePoolAddr: observePoolAddr,
			blockHeight:     1024,
		},
		{
			coins:           thorchainCoins,
			memo:            "test",
			sender:          bnb,
			observePoolAddr: common.EmptyPubKey,
			blockHeight:     1024,
		},
		{
			coins:           thorchainCoins,
			memo:            "test",
			sender:          bnb,
			observePoolAddr: observePoolAddr,
			blockHeight:     0,
		},
	}

	for _, item := range inputs {
		tx := common.Tx{
			ID:          GetRandomTxHash(),
			Chain:       common.BNBChain,
			FromAddress: item.sender,
			ToAddress:   GetRandomBNBAddress(),
			Coins:       item.coins,
			Gas:         BNBGasFeeSingleton,
			Memo:        item.memo,
		}
		txIn := NewObservedTx(tx, item.blockHeight, item.observePoolAddr, item.blockHeight)
		c.Assert(txIn.Valid(common.LatestVersion), NotNil)
	}
}

func (TypeObservedTxSuite) TestSetTxToComplete(c *C) {
	activeNodes := NodeAccounts{
		GetRandomValidatorNode(NodeStatus_Active),
		GetRandomValidatorNode(NodeStatus_Active),
		GetRandomValidatorNode(NodeStatus_Active),
		GetRandomValidatorNode(NodeStatus_Active),
	}
	tx1 := GetRandomTx()
	tx1.Memo = "whatever"
	voter := NewObservedTxVoter(tx1.ID, nil)
	observePoolAddr := GetRandomPubKey()
	observedTx := NewObservedTx(tx1, 1024, observePoolAddr, 1028)
	voter.Add(observedTx, activeNodes[0].NodeAddress)
	voter.Add(observedTx, activeNodes[1].NodeAddress)
	voter.Add(observedTx, activeNodes[2].NodeAddress)
	c.Assert(voter.HasConsensus(activeNodes), Equals, true)
	consensusTx := voter.GetTx(activeNodes)
	c.Assert(consensusTx.IsEmpty(), Equals, false)
	c.Assert(voter.Tx.IsEmpty(), Equals, false)

	observedTx = NewObservedTx(tx1, 1024, observePoolAddr, 1024)
	voter.Add(observedTx, activeNodes[0].NodeAddress)
	voter.Add(observedTx, activeNodes[1].NodeAddress)
	voter.Add(observedTx, activeNodes[2].NodeAddress)
	c.Assert(voter.HasFinalised(activeNodes), Equals, true)
	finalisedTx := voter.GetTx(activeNodes)
	c.Assert(finalisedTx.IsEmpty(), Equals, false)
	c.Assert(voter.Tx.IsEmpty(), Equals, false)

	tx := GetRandomTx()
	addr, err := observePoolAddr.GetAddress(common.BNBChain)
	c.Assert(err, IsNil)
	tx.FromAddress = addr
	toi := TxOutItem{
		Chain:       tx.Chain,
		ToAddress:   tx.ToAddress,
		VaultPubKey: observePoolAddr,
		Coin:        tx.Coins[0],
		Memo:        "",
		GasRate:     1,
	}
	voter.Actions = append(voter.Actions, toi)
	c.Assert(voter.AddOutTxWithGasHeadroom(tx, common.LatestVersion, OutboundMaxGasMultipliers{Token: 3, Aggregator: 10}), Equals, true)
	// add it again should return true, but without any real action
	c.Assert(voter.AddOutTxWithGasHeadroom(tx, common.LatestVersion, OutboundMaxGasMultipliers{Token: 3, Aggregator: 10}), Equals, true)
	c.Assert(voter.AddOutTxWithGasHeadroom(GetRandomTx(), common.LatestVersion, OutboundMaxGasMultipliers{Token: 3, Aggregator: 10}), Equals, false)
	c.Assert(voter.Tx.Status, Equals, Status_done)
	c.Assert(voter.Tx.OutHashes[0], Equals, tx.ID.String())

	c.Assert(voter.IsDone(), Equals, true)
	voter.Tx = voter.GetTx(activeNodes)
	c.Assert(voter.GetTx(activeNodes).Equals(voter.Tx), Equals, true)
}

func (TypeObservedTxSuite) TestAddOutTx(c *C) {
	activeNodes := NodeAccounts{
		GetRandomValidatorNode(NodeStatus_Active),
		GetRandomValidatorNode(NodeStatus_Active),
		GetRandomValidatorNode(NodeStatus_Active),
		GetRandomValidatorNode(NodeStatus_Active),
	}
	tx1 := GetRandomTx()
	tx1.Memo = "whatever"
	voter := NewObservedTxVoter(tx1.ID, nil)
	observePoolAddr := GetRandomPubKey()

	observedTx := NewObservedTx(tx1, 1024, observePoolAddr, 1024)
	voter.Add(observedTx, activeNodes[0].NodeAddress)
	voter.Add(observedTx, activeNodes[1].NodeAddress)
	voter.Add(observedTx, activeNodes[2].NodeAddress)
	c.Assert(voter.HasFinalised(activeNodes), Equals, true)
	finalisedTx := voter.GetTx(activeNodes)
	c.Assert(finalisedTx.IsEmpty(), Equals, false)
	c.Assert(voter.Tx.IsEmpty(), Equals, false)

	tx := common.NewTx(
		GetRandomTxHash(),
		GetRandomBNBAddress(),
		GetRandomBNBAddress(),
		common.Coins{
			common.NewCoin(common.BTCAsset, cosmos.NewUint(100010000)),
		},
		common.Gas{
			{Asset: common.BTCAsset, Amount: cosmos.NewUint(27500)},
		},
		"",
	)
	addr, err := observePoolAddr.GetAddress(common.BNBChain)
	c.Assert(err, IsNil)
	tx.FromAddress = addr

	toi := TxOutItem{
		Chain:       tx.Chain,
		ToAddress:   tx.ToAddress,
		VaultPubKey: observePoolAddr,
		Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)),
		Memo:        "",
		GasRate:     1,
		MaxGas: common.Gas{
			{Asset: common.BTCAsset, Amount: cosmos.NewUint(37500)},
		},
	}
	voter.Actions = append(voter.Actions, toi)
	c.Assert(voter.AddOutTxWithGasHeadroom(tx, common.LatestVersion, OutboundMaxGasMultipliers{Token: 3, Aggregator: 10}), Equals, true)
	// add it again should return true, but without any real action
	c.Assert(voter.AddOutTxWithGasHeadroom(tx, common.LatestVersion, OutboundMaxGasMultipliers{Token: 3, Aggregator: 10}), Equals, true)
	c.Assert(voter.AddOutTxWithGasHeadroom(GetRandomTx(), common.LatestVersion, OutboundMaxGasMultipliers{Token: 3, Aggregator: 10}), Equals, false)
	if !voter.Tx.IsEmpty() {
		c.Assert(voter.Tx.Status, Equals, Status_done)
		c.Assert(voter.Tx.OutHashes[0], Equals, tx.ID.String())
	}

	c.Assert(voter.IsDone(), Equals, true)
	voter.Tx = voter.GetTx(activeNodes)
	c.Assert(voter.GetTx(activeNodes).Equals(voter.Tx), Equals, true)
}

func (TypeObservedTxSuite) TestObservedTxEquals(c *C) {
	coins1 := common.Coins{
		common.NewCoin(common.BNBAsset, cosmos.NewUint(100*common.One)),
		common.NewCoin(common.BaseAsset(), cosmos.NewUint(100*common.One)),
	}
	coins2 := common.Coins{
		common.NewCoin(common.BNBAsset, cosmos.NewUint(100*common.One)),
	}
	coins3 := common.Coins{
		common.NewCoin(common.BNBAsset, cosmos.NewUint(200*common.One)),
		common.NewCoin(common.BaseAsset(), cosmos.NewUint(100*common.One)),
	}
	coins4 := common.Coins{
		common.NewCoin(common.BaseAsset(), cosmos.NewUint(100*common.One)),
		common.NewCoin(common.BaseAsset(), cosmos.NewUint(100*common.One)),
	}
	bnb, err := common.NewAddress("bnb1xlvns0n2mxh77mzaspn2hgav4rr4m8eerfju38", GetCurrentVersion())
	c.Assert(err, IsNil)
	bnb1, err := common.NewAddress("bnb1yk882gllgv3rt2rqrsudf6kn2agr94etnxu9a7", GetCurrentVersion())
	c.Assert(err, IsNil)
	observePoolAddr := GetRandomPubKey()
	observePoolAddr1 := GetRandomPubKey()
	inputs := []struct {
		tx    ObservedTx
		tx1   ObservedTx
		equal bool
	}{
		{
			tx:    NewObservedTx(common.Tx{FromAddress: bnb, ToAddress: GetRandomBNBAddress(), Coins: coins1, Memo: "memo", Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0),
			tx1:   NewObservedTx(common.Tx{FromAddress: bnb, ToAddress: GetRandomBNBAddress(), Coins: coins1, Memo: "memo1", Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0),
			equal: false,
		},
		{
			tx:    NewObservedTx(common.Tx{FromAddress: bnb, ToAddress: GetRandomBNBAddress(), Coins: coins1, Memo: "memo", Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0),
			tx1:   NewObservedTx(common.Tx{FromAddress: bnb1, ToAddress: GetRandomBNBAddress(), Coins: coins1, Memo: "memo", Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0),
			equal: false,
		},
		{
			tx:    NewObservedTx(common.Tx{Coins: coins2, Memo: "memo", FromAddress: bnb, ToAddress: GetRandomBNBAddress(), Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0),
			tx1:   NewObservedTx(common.Tx{Coins: coins1, Memo: "memo", FromAddress: bnb, ToAddress: GetRandomBNBAddress(), Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0),
			equal: false,
		},
		{
			tx:    NewObservedTx(common.Tx{Coins: coins3, Memo: "memo", FromAddress: bnb, ToAddress: GetRandomBNBAddress(), Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0),
			tx1:   NewObservedTx(common.Tx{Coins: coins1, Memo: "memo", FromAddress: bnb, ToAddress: GetRandomBNBAddress(), Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0),
			equal: false,
		},
		{
			tx:    NewObservedTx(common.Tx{Coins: coins4, Memo: "memo", FromAddress: bnb, ToAddress: GetRandomBNBAddress(), Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0),
			tx1:   NewObservedTx(common.Tx{Coins: coins1, Memo: "memo", FromAddress: bnb, ToAddress: GetRandomBNBAddress(), Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0),
			equal: false,
		},
		{
			tx:    NewObservedTx(common.Tx{Coins: coins1, Memo: "memo", FromAddress: bnb, ToAddress: GetRandomBNBAddress(), Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0),
			tx1:   NewObservedTx(common.Tx{Coins: coins1, Memo: "memo", FromAddress: bnb, ToAddress: GetRandomBNBAddress(), Gas: BNBGasFeeSingleton}, 0, observePoolAddr1, 0),
			equal: false,
		},
		{
			tx:    NewObservedTx(common.Tx{Coins: coins1, Memo: "memo", FromAddress: bnb, ToAddress: GetRandomBNBAddress(), Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0),
			tx1:   NewObservedTx(common.Tx{Coins: coins1, Memo: "memo", FromAddress: bnb, ToAddress: GetRandomBNBAddress(), Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0),
			equal: false,
		},
	}
	for _, item := range inputs {
		c.Assert(item.tx.Equals(item.tx1), Equals, item.equal)
	}

	// test aggregator scenarios
	addr := GetRandomBNBAddress()
	tx1 := NewObservedTx(common.Tx{FromAddress: bnb, ToAddress: addr, Coins: coins1, Memo: "memo", Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0)
	tx2 := NewObservedTx(common.Tx{FromAddress: bnb, ToAddress: addr, Coins: coins1, Memo: "memo", Gas: BNBGasFeeSingleton}, 0, observePoolAddr, 0)
	c.Assert(tx1.Equals(tx2), Equals, true)

	tx1.Aggregator = GetRandomBNBAddress().String()
	c.Assert(tx1.Equals(tx2), Equals, false)
	tx2.Aggregator = GetRandomBNBAddress().String()
	c.Assert(tx1.Equals(tx2), Equals, false)
	tx2.Aggregator = tx1.Aggregator
	c.Assert(tx1.Equals(tx2), Equals, true)

	tx1.AggregatorTarget = GetRandomETHAddress().String()
	c.Assert(tx1.Equals(tx2), Equals, false)
	tx2.AggregatorTarget = GetRandomETHAddress().String()
	c.Assert(tx1.Equals(tx2), Equals, false)
	tx2.AggregatorTarget = tx1.AggregatorTarget
	c.Assert(tx1.Equals(tx2), Equals, true)

	targetLimit := cosmos.NewUint(100)
	tx1.AggregatorTargetLimit = &targetLimit
	c.Assert(tx1.Equals(tx2), Equals, false)
	targetLimit = cosmos.NewUint(200)
	tx1.AggregatorTargetLimit = &targetLimit
	c.Assert(tx1.Equals(tx2), Equals, false)

	targetLimit = cosmos.NewUint(100)
	tx2.AggregatorTargetLimit = &targetLimit
	c.Assert(tx1.Equals(tx2), Equals, true)
}

func (TypeObservedTxSuite) TestObservedTxVote(c *C) {
	tx := GetRandomTx()
	voter := NewObservedTxVoter("", []ObservedTx{NewObservedTx(tx, 1, GetRandomPubKey(), 1)})
	c.Check(voter.Valid(common.LatestVersion), NotNil)

	voter1 := NewObservedTxVoter(GetRandomTxHash(), []ObservedTx{NewObservedTx(tx, 0, "", 0)})
	c.Check(voter1.Valid(common.LatestVersion), NotNil)

	voter2 := NewObservedTxVoter(GetRandomTxHash(), []ObservedTx{NewObservedTx(tx, 1024, GetRandomPubKey(), 1024)})
	c.Check(voter2.Valid(common.LatestVersion), IsNil)

	observedTx := NewObservedTx(GetRandomTx(), 1024, GetRandomPubKey(), 1024)
	addr := GetRandomBech32Addr()
	c.Check(observedTx.Sign(addr), Equals, true)
	c.Check(observedTx.Sign(addr), Equals, false)

	observedTx1 := NewObservedTx(observedTx.Tx, 1024, GetRandomPubKey(), 1024)
	c.Assert(observedTx.Equals(observedTx1), Equals, false)
	txID := GetRandomTxHash()
	observedTx1.SetDone(txID, 2)
	observedTx1.SetDone(txID, 2)
	c.Check(observedTx1.IsDone(2), Equals, false)
}

func (TypeObservedTxSuite) TestObservedTxGetConsensus(c *C) {
	txID := GetRandomTxHash()
	acc1 := GetRandomBech32Addr()
	acc2 := GetRandomBech32Addr()
	acc3 := GetRandomBech32Addr()
	acc4 := GetRandomBech32Addr()

	accConsPub1 := GetRandomBech32ConsensusPubKey()
	accConsPub2 := GetRandomBech32ConsensusPubKey()
	accConsPub3 := GetRandomBech32ConsensusPubKey()
	accConsPub4 := GetRandomBech32ConsensusPubKey()

	accPubKeySet1 := GetRandomPubKeySet()
	accPubKeySet2 := GetRandomPubKeySet()
	accPubKeySet3 := GetRandomPubKeySet()
	accPubKeySet4 := GetRandomPubKeySet()

	tx1 := GetRandomTx()
	tx1.Memo = "hello"
	observePoolAddr := GetRandomPubKey()

	voter := NewObservedTxVoter(txID, nil)
	obTx1 := NewObservedTx(tx1, 1, observePoolAddr, 1)
	obTx2 := NewObservedTx(tx1, 1, observePoolAddr, 2)

	c.Check(len(obTx1.String()) > 0, Equals, true)

	voter.Add(obTx1, acc1)
	c.Assert(voter.Txs, HasLen, 1)

	voter.Add(obTx1, acc1) // check THORNode don't duplicate the same signer
	c.Assert(voter.Txs, HasLen, 1)
	c.Assert(voter.Txs[0].Signers, HasLen, 1)

	voter.Add(obTx1, acc2) // append a signature
	c.Assert(voter.Txs, HasLen, 1)
	c.Assert(voter.Txs[0].Signers, HasLen, 2)

	voter.Add(obTx2, acc1) // same validator seeing a different version of tx
	c.Assert(voter.Txs, HasLen, 2)
	c.Assert(voter.Txs[0].Signers, HasLen, 2)

	voter.Add(obTx2, acc3) // second version
	c.Assert(voter.Txs, HasLen, 2)
	c.Assert(voter.Txs[0].Signers, HasLen, 2)
	c.Assert(voter.Txs[1].Signers, HasLen, 2)

	obTx1Finalised := NewObservedTx(tx1, 2, observePoolAddr, 2)

	voter.Add(obTx1Finalised, acc2)
	c.Assert(voter.Txs, HasLen, 3)

	voter.Add(obTx1Finalised, acc1) // check THORNode don't duplicate the same signer
	c.Assert(voter.Txs, HasLen, 3)
	c.Assert(voter.Txs[2].Signers, HasLen, 2)

	voter.Add(obTx1Finalised, acc2) // append a signature
	c.Assert(voter.Txs, HasLen, 3)
	c.Assert(voter.Txs[2].Signers, HasLen, 2)

	trusts4 := NodeAccounts{
		NodeAccount{
			NodeAddress:         acc1,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet1,
			ValidatorConsPubKey: accConsPub1,
		},
		NodeAccount{
			NodeAddress:         acc2,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet2,
			ValidatorConsPubKey: accConsPub2,
		},
		NodeAccount{
			NodeAddress:         acc3,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet3,
			ValidatorConsPubKey: accConsPub3,
		},
		NodeAccount{
			NodeAddress:         acc4,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet4,
			ValidatorConsPubKey: accConsPub4,
		},
	}

	tx := voter.GetTx(trusts4)
	c.Assert(tx.IsEmpty(), Equals, true)

	voter.Add(obTx1Finalised, acc4) // append a signature
	c.Assert(voter.Txs, HasLen, 3)
	c.Assert(voter.Txs[2].Signers, HasLen, 3)

	tx = voter.GetTx(trusts4)
	c.Assert(tx.IsEmpty(), Equals, false)
	c.Assert(tx.Equals(obTx1), Equals, true)
}

func (TypeObservedTxSuite) TestNewGetConsensusTx(c *C) {
	txID := GetRandomTxHash()
	acc1 := GetRandomBech32Addr()
	acc2 := GetRandomBech32Addr()
	acc3 := GetRandomBech32Addr()
	acc4 := GetRandomBech32Addr()

	accConsPub1 := GetRandomBech32ConsensusPubKey()
	accConsPub2 := GetRandomBech32ConsensusPubKey()
	accConsPub3 := GetRandomBech32ConsensusPubKey()
	accConsPub4 := GetRandomBech32ConsensusPubKey()

	accPubKeySet1 := GetRandomPubKeySet()
	accPubKeySet2 := GetRandomPubKeySet()
	accPubKeySet3 := GetRandomPubKeySet()
	accPubKeySet4 := GetRandomPubKeySet()

	trusts4 := NodeAccounts{
		NodeAccount{
			NodeAddress:         acc1,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet1,
			ValidatorConsPubKey: accConsPub1,
		},
		NodeAccount{
			NodeAddress:         acc2,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet2,
			ValidatorConsPubKey: accConsPub2,
		},
		NodeAccount{
			NodeAddress:         acc3,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet3,
			ValidatorConsPubKey: accConsPub3,
		},
		NodeAccount{
			NodeAddress:         acc4,
			Status:              NodeStatus_Active,
			PubKeySet:           accPubKeySet4,
			ValidatorConsPubKey: accConsPub4,
		},
	}
	tx1 := GetRandomTx()
	tx1.Memo = "hello"
	tx1.ID = txID
	observePoolAddr := GetRandomPubKey()
	voter := NewObservedTxVoter(txID, nil)

	txForged := GetRandomTx()
	txForged.ID = txID
	obTx1 := NewObservedTx(txForged, 1, observePoolAddr, 1)
	obTx2 := NewObservedTx(tx1, 1, observePoolAddr, 2)

	obTx3 := NewObservedTx(tx1, 2, observePoolAddr, 2)

	c.Assert(voter.Add(obTx1, acc1), Equals, true)
	c.Assert(voter.Add(obTx2, acc2), Equals, true)
	c.Assert(voter.Add(obTx2, acc3), Equals, true)
	c.Assert(voter.Add(obTx2, acc4), Equals, true)
	c.Assert(voter.HasFinalised(trusts4), Equals, false)
	c.Assert(voter.HasConsensus(trusts4), Equals, true)
	tx := voter.GetTx(trusts4)

	c.Assert(tx.Tx.Equals(tx1), Equals, true)
	c.Assert(voter.Add(obTx3, acc2), Equals, true)
	c.Assert(voter.Add(obTx3, acc3), Equals, true)
	c.Assert(voter.Add(obTx3, acc4), Equals, true)

	c.Assert(voter.HasFinalised(trusts4), Equals, true)
	txGood := voter.GetTx(trusts4)
	c.Assert(txGood.IsEmpty(), Equals, false)
	c.Assert(txGood.Equals(obTx3), Equals, true)
}

// TestOutboundMaxGasMultipliersFor: aggregator swap-outs take the aggregator
// headroom, everything else the token headroom. The values themselves are an
// input (resolved by the handler from mimir/constants), never baked in here.
func (s TypeObservedTxSuite) TestOutboundMaxGasMultipliersFor(c *C) {
	m := OutboundMaxGasMultipliers{Token: 3, Aggregator: 10}
	toi := GetRandomTxOutItem()
	c.Check(m.For(toi), Equals, uint64(3))

	toi.Aggregator = "0x69800327b38A4CeF30367Dec3f64c2f2386f3848"
	c.Check(m.For(toi), Equals, uint64(10))
}

// TestMatchActionItemV133MultiplierIsAnInput proves the ceiling follows the
// value handed in, so a mimir change reaches consensus without a code change
// and bifrost cannot drift from it (MR !812 review, configuration drift).
func (s TypeObservedTxSuite) TestMatchActionItemV133MultiplierIsAnInput(c *C) {
	version := semver.MustParse("1.133.0")
	toAddr := GetRandomETHAddress()
	voter := ObservedTxVoter{
		Actions: []TxOutItem{{
			Chain:       common.ETHChain,
			ToAddress:   toAddr,
			VaultPubKey: GetRandomPubKey(),
			Coin:        common.NewCoin(common.USDTAsset, cosmos.NewUint(5000)),
			Memo:        "OUT:INPUT",
			MaxGas:      common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(100))},
			InHash:      GetRandomTxHash(),
		}},
	}
	outbound := common.Tx{
		ID:        GetRandomTxHash(),
		Chain:     common.ETHChain,
		ToAddress: toAddr,
		Coins:     common.Coins{common.NewCoin(common.USDTAsset, cosmos.NewUint(5000))},
		Gas:       common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(250))},
		Memo:      "OUT:INPUT",
	}
	c.Check(voter.matchActionItem(outbound, version, OutboundMaxGasMultipliers{Token: 3, Aggregator: 10}), Equals, true,
		Commentf("2.5x is inside a 3x headroom"))
	c.Check(voter.matchActionItem(outbound, version, OutboundMaxGasMultipliers{Token: 1, Aggregator: 10}), Equals, false,
		Commentf("2.5x is outside a 1x headroom"))
	c.Check(voter.matchActionItem(outbound, version, OutboundMaxGasMultipliers{}), Equals, false,
		Commentf("zero means the exact scheduled MaxGas"))
}

// TestMatchActionItemV133MaxGasBand covers Least Authority Issue B: a
// non-gas-asset outbound must be slashed when it burns more gas than bifrost
// was ever allowed to spend, but must NOT be slashed when it merely uses the
// headroom bifrost is deliberately configured to sign with (3x for tokens,
// 10x for aggregator swap-outs — see the scheduledMaxFee derivation in
// bifrost/pkg/chainclients/evm/client.go).
func (s TypeObservedTxSuite) TestMatchActionItemV133MaxGasBand(c *C) {
	version := semver.MustParse("1.133.0")
	toAddr := GetRandomETHAddress()
	token := common.USDTAsset
	scheduledMaxGas := cosmos.NewUint(100)

	// action: an ERC20 (non-gas-asset) outbound on ETH
	newVoter := func(aggregator string) ObservedTxVoter {
		return ObservedTxVoter{
			Actions: []TxOutItem{
				{
					Chain:       common.ETHChain,
					ToAddress:   toAddr,
					VaultPubKey: GetRandomPubKey(),
					Coin:        common.NewCoin(token, cosmos.NewUint(5000)),
					Memo:        "OUT:BAND",
					MaxGas:      common.Gas{common.NewCoin(common.ETHAsset, scheduledMaxGas)},
					InHash:      GetRandomTxHash(),
					Aggregator:  aggregator,
				},
			},
		}
	}

	// observed outbound that matches on memo / address / chain / coin, varying
	// only the gas actually spent
	outboundWithGas := func(gas uint64) common.Tx {
		return common.Tx{
			ID:        GetRandomTxHash(),
			Chain:     common.ETHChain,
			ToAddress: toAddr,
			Coins:     common.Coins{common.NewCoin(token, cosmos.NewUint(5000))},
			Gas:       common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(gas))},
			Memo:      "OUT:BAND",
		}
	}

	for _, tc := range []struct {
		name        string
		aggregator  string
		gasSpent    uint64
		expectMatch bool
	}{
		// an honest signer spending at or under the configured headroom must match,
		// i.e. must NOT be slashed
		{"token, at scheduled MaxGas", "", 100, true},
		{"token, inside the 3x band", "", 250, true},
		{"token, exactly at the 3x band", "", 300, true},
		// beyond what bifrost could ever have signed -> no match -> slashed
		{"token, past the 3x band", "", 301, false},
		{"token, far past the band", "", 5000, false},

		// aggregator swap-outs carry the larger 10x allowance
		{"aggregator, inside the 10x band", "0x69800327b38A4CeF30367Dec3f64c2f2386f3848", 900, true},
		{"aggregator, exactly at the 10x band", "0x69800327b38A4CeF30367Dec3f64c2f2386f3848", 1000, true},
		{"aggregator, past the 10x band", "0x69800327b38A4CeF30367Dec3f64c2f2386f3848", 1001, false},
		// and an aggregator outbound is still caught once it clears its own band
		{"aggregator, far past the band", "0x69800327b38A4CeF30367Dec3f64c2f2386f3848", 50000, false},
	} {
		voter := newVoter(tc.aggregator)
		c.Check(
			voter.matchActionItem(outboundWithGas(tc.gasSpent), version, OutboundMaxGasMultipliers{Token: 3, Aggregator: 10}),
			Equals,
			tc.expectMatch,
			Commentf("case: %s (gas=%d, scheduled=%s)", tc.name, tc.gasSpent, scheduledMaxGas),
		)
	}
}

// TestMatchActionItemV133GasAssetUnaffected asserts the band is scoped to
// non-gas-asset outbounds. A gas-asset outbound keeps the historical
// intendToSpend / actualSpend reconciliation and must not be pulled into the
// MaxGas-ceiling branch.
func (s TypeObservedTxSuite) TestMatchActionItemV133GasAssetUnaffected(c *C) {
	version := semver.MustParse("1.133.0")
	toAddr := GetRandomETHAddress()

	voter := ObservedTxVoter{
		Actions: []TxOutItem{
			{
				Chain:       common.ETHChain,
				ToAddress:   toAddr,
				VaultPubKey: GetRandomPubKey(),
				Coin:        common.NewCoin(common.ETHAsset, cosmos.NewUint(5000)),
				Memo:        "OUT:GASASSET",
				MaxGas:      common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(100))},
				InHash:      GetRandomTxHash(),
			},
		},
	}

	// gas far beyond any band, but the coin amount matches exactly, so the
	// gas-asset path decides this — not the Issue B ceiling
	outbound := common.Tx{
		ID:        GetRandomTxHash(),
		Chain:     common.ETHChain,
		ToAddress: toAddr,
		Coins:     common.Coins{common.NewCoin(common.ETHAsset, cosmos.NewUint(5000))},
		Gas:       common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(100000))},
		Memo:      "OUT:GASASSET",
	}

	c.Check(voter.matchActionItem(outbound, version, OutboundMaxGasMultipliers{Token: 3, Aggregator: 10}), Equals, true,
		Commentf("gas-asset outbounds must not be gated by the non-gas-asset MaxGas band"))
}

// forgedAggregatorVoter builds a voter where one Byzantine signer submits first
// an observation identical to the honest one except for its aggregator
// metadata, followed by three honest signers.
func forgedAggregatorVoter() (ObservedTxVoter, NodeAccounts, ObservedTx) {
	nas := NodeAccounts{
		GetRandomValidatorNode(NodeStatus_Active),
		GetRandomValidatorNode(NodeStatus_Active),
		GetRandomValidatorNode(NodeStatus_Active),
		GetRandomValidatorNode(NodeStatus_Active),
	}
	tx := GetRandomTx()
	tx.Memo = "OUT:" + GetRandomTxHash().String()
	pk := GetRandomPubKey()
	honest := NewObservedTx(tx, 100, pk, 100)
	forged := honest
	forged.Aggregator = "0x0000000000000000000000000000000000000bad"

	voter := NewObservedTxVoter(tx.ID, nil)
	voter.Add(forged, nas[0].NodeAddress)
	for _, na := range nas[1:] {
		voter.Add(honest, na.NodeAddress)
	}
	return voter, nas, honest
}

func (TypeObservedTxSuite) TestConsensusBindsAggregator(c *C) {
	// Before the gate: the forged first candidate inherits the honest quorum.
	voter, nas, _ := forgedAggregatorVoter()
	c.Assert(voter.Txs, HasLen, 2)
	c.Assert(voter.HasFinalised(nas), Equals, true)
	c.Check(voter.GetTx(nas).Aggregator, Equals, "0x0000000000000000000000000000000000000bad")

	// From the gate: only the candidate the supermajority voted for wins.
	voter, nas, honest := forgedAggregatorVoter()
	c.Assert(voter.HasFinalisedV135(nas), Equals, true)
	got := voter.GetTxV135(nas)
	c.Check(got.Aggregator, Equals, "")
	c.Check(got.Equals(honest), Equals, true)

	// A forged candidate alone never reaches consensus.
	voter, nas, _ = forgedAggregatorVoter()
	voter.Txs = voter.Txs[:1]
	c.Check(voter.HasConsensusV135(nas), Equals, false)
}

func (TypeObservedTxSuite) TestHasEquivalentAggregator(c *C) {
	tx := NewObservedTx(GetRandomTx(), 1, GetRandomPubKey(), 1)
	other := tx
	c.Check(tx.HasEquivalentAggregator(other), Equals, true)

	zero := cosmos.ZeroUint()
	other.AggregatorTargetLimit = &zero
	c.Check(tx.HasEquivalentAggregator(other), Equals, true, Commentf("nil limit equals zero"))
	c.Check(tx.AggregatorTargetLimit == nil, Equals, true, Commentf("caller not mutated"))

	other.Aggregator = "0xABC"
	tx.Aggregator = "0xabc"
	c.Check(tx.HasEquivalentAggregator(other), Equals, true)

	other.AggregatorTarget = "0xdef"
	c.Check(tx.HasEquivalentAggregator(other), Equals, false)
	c.Check(tx.EqualsConsensus(other), Equals, false)

	other = tx
	limit := cosmos.NewUint(5)
	other.AggregatorTargetLimit = &limit
	c.Check(tx.HasEquivalentAggregator(other), Equals, false)

	// Heights are not part of the consensus identity.
	other = tx
	other.BlockHeight = 99
	c.Check(tx.EqualsConsensus(other), Equals, true)
}

// flipCaseValid flips the case of the last letter of s whose variant still
// satisfies valid.
func flipCaseValid(c *C, s string, valid func(string) bool) string {
	for i := len(s) - 1; i >= 0; i-- {
		b := []byte(s)
		switch {
		case b[i] >= 'a' && b[i] <= 'z':
			b[i] -= 'a' - 'A'
		case b[i] >= 'A' && b[i] <= 'Z':
			b[i] += 'a' - 'A'
		default:
			continue
		}
		if valid(string(b)) {
			return string(b)
		}
	}
	c.Fatalf("no case variant for %s", s)
	return ""
}

// SOL base58 has no checksum, so a case variant of a SOL tx id or address is
// another valid value. A Byzantine signer that submits first an observation
// differing from the honest one only in such a case change (or in the case of
// a SOL destination in the memo, on any chain) shares the honest quorum before
// 1.136.0 and becomes the consensus tx. From 1.136.0 it is a separate
// candidate that never reaches consensus alone.
func (TypeObservedTxSuite) TestConsensusSeparatesCaseVariantsV136(c *C) {
	common.SetNetworkVersion(semver.MustParse("999.0.0")) // SOL activated
	defer common.SetNetworkVersion(semver.MustParse("999.0.0"))

	dest := GetRandomSOLAddress()
	destVariant := common.Address(flipCaseValid(c, dest.String(), common.IsValidSOLAddress))
	solTx := func(memo string) common.Tx {
		return common.NewTx(GetRandomSOLTxHash(), GetRandomSOLAddress(), GetRandomSOLAddress(),
			common.Coins{common.NewCoin(common.SOLAsset, cosmos.NewUint(common.One))},
			common.Gas{common.NewCoin(common.SOLAsset, cosmos.NewUint(5000))}, memo)
	}
	btcTx := func(memo string) common.Tx {
		return common.NewTx(GetRandomTxHash(), GetRandomBTCAddress(), GetRandomBTCAddress(),
			common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))},
			common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(1000))}, memo)
	}
	toBTC := "=:BTC.BTC:" + GetRandomBTCAddress().String()
	toSOL := "=:SOL.SOL:" + dest.String()
	for _, tc := range []struct {
		name   string
		tx     common.Tx
		mutate func(*common.Tx)
	}{
		{"SOL tx id", solTx(toBTC), func(tx *common.Tx) {
			tx.ID = common.TxID(flipCaseValid(c, tx.ID.String(), common.IsSOLTxSignature))
		}},
		{"SOL sender", solTx(toBTC), func(tx *common.Tx) {
			tx.FromAddress = common.Address(flipCaseValid(c, tx.FromAddress.String(), common.IsValidSOLAddress))
		}},
		{"SOL address in the memo of a SOL inbound", solTx(toSOL), func(tx *common.Tx) {
			tx.Memo = "=:SOL.SOL:" + destVariant.String()
		}},
		{"SOL destination of a BTC inbound", btcTx(toSOL), func(tx *common.Tx) {
			tx.Memo = "=:SOL.SOL:" + destVariant.String()
		}},
	} {
		nas := NodeAccounts{
			GetRandomValidatorNode(NodeStatus_Active),
			GetRandomValidatorNode(NodeStatus_Active),
			GetRandomValidatorNode(NodeStatus_Active),
			GetRandomValidatorNode(NodeStatus_Active),
		}
		tx := tc.tx
		honest := NewObservedTx(tx, 100, GetRandomPubKey(), 100)
		forged := honest
		forged.Tx.Coins = honest.Tx.Coins.Copy()
		tc.mutate(&forged.Tx)
		c.Assert(forged.Equals(honest), Equals, true, Commentf("%s: pre-1.136 partition merges them", tc.name))
		c.Assert(forged.EqualsV136(honest), Equals, false, Commentf(tc.name))

		// Before 1.136.0: the forged first candidate takes the honest quorum.
		voter := NewObservedTxVoter(tx.ID, nil)
		voter.Add(forged, nas[0].NodeAddress)
		for _, na := range nas[1:] {
			voter.Add(honest, na.NodeAddress)
		}
		c.Assert(voter.Txs, HasLen, 1, Commentf(tc.name))
		c.Assert(voter.HasFinalisedV135(nas), Equals, true, Commentf(tc.name))
		c.Check(voter.GetTxV135(nas).Tx.EqualsExV136(forged.Tx), Equals, true, Commentf(tc.name))

		// From 1.136.0: only the candidate the supermajority voted for wins.
		voter = NewObservedTxVoter(tx.ID, nil)
		voter.AddV136(forged, nas[0].NodeAddress)
		c.Check(voter.HasConsensusV136(nas), Equals, false, Commentf(tc.name))
		for _, na := range nas[1:3] {
			voter.AddV136(honest, na.NodeAddress)
		}
		c.Assert(voter.Txs, HasLen, 2, Commentf(tc.name))
		c.Check(voter.HasFinalisedV136(nas), Equals, false, Commentf("%s: 2 of 4 honest votes", tc.name))
		voter.AddV136(honest, nas[3].NodeAddress)
		c.Assert(voter.HasFinalisedV136(nas), Equals, true, Commentf(tc.name))
		got := voter.GetTxV136(nas)
		c.Check(got.Tx.EqualsExV136(honest.Tx), Equals, true, Commentf(tc.name))
		c.Check(got.EqualsConsensusV136(forged), Equals, false, Commentf(tc.name))
		c.Check(got.Signers, HasLen, 3, Commentf(tc.name))
	}
}
