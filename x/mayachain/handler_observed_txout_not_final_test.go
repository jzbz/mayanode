package mayachain

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

// ObservedTxOutNotFinalSuite covers what MAYAChain does with an outbound that
// bifrost observed in the mempool and posted as not final (FinaliseHeight above
// BlockHeight): LackSigning must leave it on the vault that paid, and the later
// final observation must still complete it.
type ObservedTxOutNotFinalSuite struct{}

var _ = Suite(&ObservedTxOutNotFinalSuite{})

type notFinalOutboundFixture struct {
	ctx           cosmos.Context
	mgr           *Mgrs
	nodes         NodeAccounts
	vaultA        Vault
	vaultB        Vault
	item          TxOutItem
	height        int64
	signingPeriod int64
}

// newNotFinalOutboundFixture schedules a BTC outbound on vault A (members: three
// active nodes) next to a funded vault B, and moves to the height where
// LackSigning looks at it.
func newNotFinalOutboundFixture(c *C) notFinalOutboundFixture {
	ctx, mgr := setupManagerForTest(c)
	f := notFinalOutboundFixture{mgr: mgr, height: 10}
	f.signingPeriod = mgr.Keeper().GetConfigInt64(ctx, constants.SigningTransactionPeriod)

	members := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		na := GetRandomValidatorNode(NodeActive)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
		f.nodes = append(f.nodes, na)
		members = append(members, na.PubKeySet.Secp256k1.String())
	}
	newVault := func(membership []string) Vault {
		vault := GetRandomVault()
		vault.Type = AsgardVault
		vault.Status = ActiveVault
		vault.Membership = membership
		vault.Coins = common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One)))
		c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)
		return vault
	}
	f.vaultA = newVault(members)
	f.vaultB = newVault([]string{GetRandomPubKey().String(), GetRandomPubKey().String(), GetRandomPubKey().String()})

	pool := NewPool()
	pool.Asset = common.BTCAsset
	pool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	inHash := GetRandomTxHash()
	c.Assert(mgr.Keeper().AppendTxOut(ctx, f.height, TxOutItem{
		Chain:       common.BTCChain,
		InHash:      inHash,
		VaultPubKey: f.vaultA.PubKey,
		ToAddress:   GetRandomBTCAddress(),
		Coin:        common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)),
		MaxGas:      common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(10_000))},
		Memo:        NewOutboundMemo(inHash).String(),
	}), IsNil)
	txOut, err := mgr.Keeper().GetTxOut(ctx, f.height)
	c.Assert(err, IsNil)
	c.Assert(txOut.TxArray, HasLen, 1)
	f.item = txOut.TxArray[0]

	voter := NewObservedTxVoter(inHash, nil)
	voter.Height = f.height
	voter.FinalisedHeight = f.height
	voter.Actions = []TxOutItem{f.item}
	mgr.Keeper().SetObservedTxInVoter(ctx, voter)

	f.ctx = ctx.WithBlockHeight(f.height + f.signingPeriod)
	return f
}

// observedPayment is vault A's payment of the item as bifrost reports it.
func (f notFinalOutboundFixture) observedPayment(c *C, outHash common.TxID, blockHeight, finaliseHeight int64) ObservedTx {
	from, err := f.vaultA.PubKey.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)
	tx := common.NewTx(outHash, from, f.item.ToAddress, common.Coins{f.item.Coin}, f.item.MaxGas, f.item.Memo)
	return NewObservedTx(tx, blockHeight, f.vaultA.PubKey, finaliseHeight)
}

// scheduled returns the unsigned items for the inbound from the item height up
// to the current height.
func (f notFinalOutboundFixture) scheduled(c *C) []TxOutItem {
	var items []TxOutItem
	for h := f.height; h <= f.ctx.BlockHeight(); h++ {
		txOut, err := f.mgr.Keeper().GetTxOut(f.ctx, h)
		c.Assert(err, IsNil)
		for _, item := range txOut.TxArray {
			if item.InHash.Equals(f.item.InHash) && item.OutHash.IsEmpty() {
				items = append(items, item)
			}
		}
	}
	return items
}

// Without any observation, LackSigning moves the outbound to the other vault.
func (s *ObservedTxOutNotFinalSuite) TestLackSigningReassignsUnobservedOutbound(c *C) {
	f := newNotFinalOutboundFixture(c)
	slasher := newSlasherVCUR(f.mgr.Keeper(), f.mgr.EventMgr())
	c.Check(slasher.needsNewVault(f.ctx, f.mgr, f.vaultA, f.signingPeriod, f.height, f.item), Equals, true)

	c.Assert(slasher.LackSigning(f.ctx, f.mgr), IsNil)

	items := f.scheduled(c)
	c.Assert(items, HasLen, 1)
	c.Check(items[0].VaultPubKey.Equals(f.vaultB.PubKey), Equals, true)
}

// Not final votes from a simple majority of vault A's members are stored with
// the ObservedLink but not processed, so LackSigning keeps the outbound on vault
// A; the final votes sent once the tx is mined then complete it.
func (s *ObservedTxOutNotFinalSuite) TestNotFinalOutboundVotesKeepVault(c *C) {
	f := newNotFinalOutboundFixture(c)
	handler := NewObservedTxOutHandler(f.mgr)
	outHash := GetRandomTxHash()

	for _, na := range f.nodes[:2] {
		msg := NewMsgObservedTxOut(ObservedTxs{f.observedPayment(c, outHash, 100, 101)}, na.NodeAddress)
		_, err := handler.Run(f.ctx, msg)
		c.Assert(err, IsNil)
	}

	voter, err := f.mgr.Keeper().GetObservedTxOutVoter(f.ctx, outHash)
	c.Assert(err, IsNil)
	c.Assert(voter.Txs, HasLen, 1)
	c.Check(voter.Txs[0].Signers, HasLen, 2)
	c.Check(voter.FinalisedHeight, Equals, int64(0), Commentf("a not final observation must not be processed"))
	c.Check(f.mgr.Keeper().GetObservedLink(f.ctx, f.item.InHash), DeepEquals, []common.TxID{outHash})
	vaultA, err := f.mgr.Keeper().GetVault(f.ctx, f.vaultA.PubKey)
	c.Assert(err, IsNil)
	c.Check(vaultA.Coins.GetCoin(common.BTCAsset).Amount.Equal(cosmos.NewUint(100*common.One)), Equals, true)

	slasher := newSlasherVCUR(f.mgr.Keeper(), f.mgr.EventMgr())
	c.Check(slasher.needsNewVault(f.ctx, f.mgr, f.vaultA, f.signingPeriod, f.height, f.item), Equals, false)
	c.Assert(slasher.LackSigning(f.ctx, f.mgr), IsNil)
	items := f.scheduled(c)
	c.Assert(items, HasLen, 1)
	c.Check(items[0].VaultPubKey.Equals(f.vaultA.PubKey), Equals, true, Commentf("the outbound must stay on the vault that paid"))

	// mined: the block scan posts the final observation
	for _, na := range f.nodes[:2] {
		msg := NewMsgObservedTxOut(ObservedTxs{f.observedPayment(c, outHash, 101, 101)}, na.NodeAddress)
		_, err = handler.Run(f.ctx, msg)
		c.Assert(err, IsNil)
	}

	voter, err = f.mgr.Keeper().GetObservedTxOutVoter(f.ctx, outHash)
	c.Assert(err, IsNil)
	c.Check(voter.FinalisedHeight, Equals, f.ctx.BlockHeight())
	c.Check(f.scheduled(c), HasLen, 0, Commentf("the final observation completes the outbound"))
	inVoter, err := f.mgr.Keeper().GetObservedTxInVoter(f.ctx, f.item.InHash)
	c.Assert(err, IsNil)
	c.Assert(inVoter.OutTxs, HasLen, 1)
	c.Check(inVoter.OutTxs[0].ID.Equals(outHash), Equals, true)
	vaultA, err = f.mgr.Keeper().GetVault(f.ctx, f.vaultA.PubKey)
	c.Assert(err, IsNil)
	spent := cosmos.NewUint(common.One).Add(f.item.MaxGas.ToCoins().GetCoin(common.BTCAsset).Amount)
	c.Check(vaultA.Coins.GetCoin(common.BTCAsset).Amount.Equal(cosmos.NewUint(100*common.One).Sub(spent)), Equals, true,
		Commentf("vault A: %s", vaultA.Coins.GetCoin(common.BTCAsset).Amount))
}
