package mayachain

import (
	"math/rand"
	"sort"
	"strings"

	simtypes "github.com/cosmos/cosmos-sdk/types/simulation"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
)

type validatorMgrVCURTestSuite struct{}

var _ = Suite(&validatorMgrVCURTestSuite{})

func (vts *validatorMgrVCURTestSuite) SetUpSuite(_ *C) {
	SetupConfigForTest()
}

func (vts *validatorMgrVCURTestSuite) TestChurnWithChainHalt(c *C) {
	ctx, k := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(60) // churn height
	mgr := NewDummyMgr()
	mgr.K = k
	networkMgr := newValidatorMgrVCUR(k, mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)

	// 1 standby node
	standbyNode := GetRandomValidatorNode(NodeStandby)
	c.Assert(k.SetNodeAccount(ctx, standbyNode), IsNil)

	bp := NewBondProviders(standbyNode.NodeAddress)
	acc, err := standbyNode.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true
	c.Assert(k.SetBondProviders(ctx, bp), IsNil)

	SetupLiquidityBondForTest(c, ctx, mgr.Keeper(), common.BTCAsset, standbyNode.BondAddress, standbyNode, cosmos.NewUint(200000000))

	// 1 vault with btc
	vault := NewVault(ctx.BlockHeight(), ActiveVault, AsgardVault, GetRandomPubKey(), common.Chains{common.BTCChain}.Strings(), []ChainContract{})
	vault.Membership = append(vault.Membership, standbyNode.PubKeySet.Secp256k1.String())
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	// set mimir to halt btc chain
	mgr.Keeper().SetMimir(ctx, "HaltBTCChain", 1)
	mgr.Keeper().SetMimir(ctx, "HaltBNBChain", 1) // ignored since not in active vault

	// should not start churn with chain halted
	c.Assert(networkMgr.BeginBlock(ctx, mgr, nil), IsNil)
	ready, err := k.ListValidatorsByStatus(ctx, NodeReady)
	c.Assert(err, IsNil)
	c.Assert(len(ready), Equals, 0) // standby node should not be ready if churn did not start

	// set mimir to halt btc chain
	mgr.Keeper().SetMimir(ctx, "HaltBTCChain", -1)

	// should start churn with chain unhalted
	c.Assert(networkMgr.BeginBlock(ctx, mgr, nil), IsNil)
	ready, err = k.ListValidatorsByStatus(ctx, NodeReady)
	c.Assert(err, IsNil)
	c.Assert(len(ready), Equals, 1) // standby node should be ready if churn started
}

func (vts *validatorMgrVCURTestSuite) TestSetupValidatorNodes(c *C) {
	ctx, k := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(1)
	mgr := NewDummyMgr()
	networkMgr := newValidatorMgrVCUR(k, mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)
	ver := GetCurrentVersion()
	constAccessor := constants.GetConstantValues(ver)
	err := networkMgr.setupValidatorNodes(ctx, 0, constAccessor)
	c.Assert(err, IsNil)

	// no node accounts at all
	err = networkMgr.setupValidatorNodes(ctx, 1, constAccessor)
	c.Assert(err, NotNil)

	activeNode := GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, activeNode), IsNil)

	err = networkMgr.setupValidatorNodes(ctx, 1, constAccessor)
	c.Assert(err, IsNil)

	readyNode := GetRandomValidatorNode(NodeReady)
	c.Assert(k.SetNodeAccount(ctx, readyNode), IsNil)

	// one active node and one ready node on start up
	// it should take both of the node as active
	networkMgr1 := newValidatorMgrVCUR(k, mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())

	c.Assert(networkMgr1.BeginBlock(ctx, mgr, nil), IsNil)
	activeNodes, err := k.ListActiveValidators(ctx)
	c.Assert(err, IsNil)
	c.Assert(len(activeNodes) == 2, Equals, true)

	activeNode1 := GetRandomValidatorNode(NodeActive)
	activeNode2 := GetRandomValidatorNode(NodeActive)
	c.Assert(k.SetNodeAccount(ctx, activeNode1), IsNil)
	c.Assert(k.SetNodeAccount(ctx, activeNode2), IsNil)

	// three active nodes and 1 ready nodes, it should take them all
	networkMgr2 := newValidatorMgrVCUR(k, mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr2.BeginBlock(ctx, mgr, nil), IsNil)

	activeNodes1, err := k.ListActiveValidators(ctx)
	c.Assert(err, IsNil)
	c.Assert(len(activeNodes1) == 4, Equals, true)
}

func (vts *validatorMgrVCURTestSuite) TestRagnarokForChaosnet(c *C) {
	ctx, mgr := setupManagerForTest(c)
	networkMgr := newValidatorMgrVCUR(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())

	mgr.constAccessor = constants.NewDummyConstants(map[constants.ConstantName]int64{
		constants.DesiredValidatorSet:           12,
		constants.ArtificialRagnarokBlockHeight: 1024,
		constants.MinimumNodesForBFT:            4,
		constants.ChurnInterval:                 256,
		constants.ChurnRetryInterval:            720,
		constants.AsgardSize:                    30,
	}, map[constants.ConstantName]bool{
		constants.StrictBondLiquidityRatio: false,
	}, map[constants.ConstantName]string{})
	for i := 0; i < 12; i++ {
		node := GetRandomValidatorNode(NodeReady)
		bp := NewBondProviders(node.NodeAddress)
		acc, err := node.BondAddress.AccAddress()
		c.Assert(err, IsNil)
		bp.Providers = append(bp.Providers, NewBondProvider(acc))
		bp.Providers[0].Bonded = true
		SetupLiquidityBondForTest(c, ctx, mgr.Keeper(), common.BNBAsset, node.BondAddress, node, cosmos.NewUint(uint64(i+1)*common.One))
		c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, node), IsNil)
	}
	c.Assert(networkMgr.setupValidatorNodes(ctx, 1, mgr.GetConstants()), IsNil)
	nodeAccounts, err := mgr.Keeper().ListValidatorsByStatus(ctx, NodeActive)
	c.Assert(err, IsNil)
	c.Assert(len(nodeAccounts), Equals, 12)

	// trigger ragnarok
	ctx = ctx.WithBlockHeight(1024)
	c.Assert(networkMgr.BeginBlock(ctx, mgr, nil), IsNil)
	vault := NewVault(ctx.BlockHeight(), ActiveVault, AsgardVault, GetRandomPubKey(), common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	for _, item := range nodeAccounts {
		vault.Membership = append(vault.Membership, item.PubKeySet.Secp256k1.String())
	}
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)
	updates := networkMgr.EndBlock(ctx, mgr)
	// ragnarok , no one leaves
	c.Assert(updates, IsNil)
	ragnarokHeight, err := mgr.Keeper().GetRagnarokBlockHeight(ctx)
	c.Assert(err, IsNil)
	c.Assert(ragnarokHeight == 1024, Equals, true, Commentf("%d == %d", ragnarokHeight, 1024))
}

func (vts *validatorMgrVCURTestSuite) TestLowerVersion(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(1440)

	constAccessor := constants.NewDummyConstants(map[constants.ConstantName]int64{
		constants.DesiredValidatorSet:            12,
		constants.ArtificialRagnarokBlockHeight:  1024,
		constants.MinimumNodesForBFT:             4,
		constants.ChurnInterval:                  256,
		constants.ChurnRetryInterval:             720,
		constants.AsgardSize:                     30,
		constants.MaxNodeToChurnOutForLowVersion: 3,
	}, map[constants.ConstantName]bool{
		constants.StrictBondLiquidityRatio: false,
	}, map[constants.ConstantName]string{})

	networkMgr := newValidatorMgrVCUR(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)
	c.Assert(networkMgr.markLowVersionValidators(ctx, constAccessor), IsNil)

	for i := 0; i < 12; i++ {
		activeNode := GetRandomValidatorNode(NodeActive)
		activeNode.Version = "0.5.0"
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode), IsNil)
	}

	// Add 5 low version nodes (1 being a genesis node which shouldn't be marked)
	activeNode1 := GetRandomValidatorNode(NodeActive)
	activeNode1.Version = "0.4.0"
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode1), IsNil)

	activeNode2 := GetRandomValidatorNode(NodeActive)
	activeNode2.Version = "0.4.0"
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode2), IsNil)

	activeNode3 := GetRandomValidatorNode(NodeActive)
	activeNode3.Version = "0.4.0"
	acc, err := cosmos.AccAddressFromBech32(GenesisNodes[0])
	c.Assert(err, IsNil)
	activeNode3.NodeAddress = acc
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode3), IsNil)

	activeNode4 := GetRandomValidatorNode(NodeActive)
	activeNode4.Version = "0.4.0"
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode4), IsNil)
	c.Assert(networkMgr.markLowVersionValidators(ctx, constAccessor), IsNil)

	activeNas, _ := networkMgr.k.ListActiveValidators(ctx)
	markedCount := 0
	lowVersionAddresses := []common.Address{activeNode1.BondAddress, activeNode2.BondAddress, activeNode3.BondAddress, activeNode4.BondAddress}

	// should have marked 3 of the correct validators as low version
	genesisAdd, err := common.NewAddress(GenesisNodes[0], GetCurrentVersion())
	c.Assert(err, IsNil)
	for _, na := range activeNas {

		isCorrectNode := false
		for _, addr := range lowVersionAddresses {
			if addr == na.BondAddress && !na.BondAddress.Equals(genesisAdd) {
				isCorrectNode = true
				break
			}
		}

		if na.LeaveScore == uint64(144000000000) && isCorrectNode {
			markedCount++
		}
	}

	c.Assert(markedCount, Equals, 3)
}

func (vts *validatorMgrVCURTestSuite) TestBadActors(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(1000)

	networkMgr := newValidatorMgrVCUR(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)

	// no bad actors with active node accounts
	nas, err := networkMgr.findBadActors(ctx, 0, 3)
	c.Assert(err, IsNil)
	c.Assert(nas, HasLen, 0)

	activeNode := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode), IsNil)

	// no bad actors with active node accounts with no slash points
	nas, err = networkMgr.findBadActors(ctx, 0, 3)
	c.Assert(err, IsNil)
	c.Assert(nas, HasLen, 0)

	activeNode = GetRandomValidatorNode(NodeActive)
	mgr.Keeper().SetNodeAccountSlashPoints(ctx, activeNode.NodeAddress, 250)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode), IsNil)
	activeNode = GetRandomValidatorNode(NodeActive)
	mgr.Keeper().SetNodeAccountSlashPoints(ctx, activeNode.NodeAddress, 500)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode), IsNil)

	// finds the worse actor
	nas, err = networkMgr.findBadActors(ctx, 0, 3)
	c.Assert(err, IsNil)
	c.Assert(nas, HasLen, 1)
	c.Check(nas[0].NodeAddress.Equals(activeNode.NodeAddress), Equals, true)

	// create really bad actors (crossing the redline)
	bad1 := GetRandomValidatorNode(NodeActive)
	mgr.Keeper().SetNodeAccountSlashPoints(ctx, bad1.NodeAddress, 5000)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, bad1), IsNil)
	bad2 := GetRandomValidatorNode(NodeActive)
	mgr.Keeper().SetNodeAccountSlashPoints(ctx, bad2.NodeAddress, 5000)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, bad2), IsNil)

	nas, err = networkMgr.findBadActors(ctx, 0, 3)
	c.Assert(err, IsNil)
	c.Assert(nas, HasLen, 2, Commentf("%d", len(nas)))

	// inconsistent order, workaround
	var count int
	for _, bad := range nas {
		if bad.Equals(bad1) || bad.Equals(bad2) {
			count++
		}
	}
	c.Check(count, Equals, 2)
}

func (vts *validatorMgrVCURTestSuite) TestFindBadActors(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(1000)

	networkMgr := newValidatorMgrVCUR(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)

	activeNode := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode), IsNil)
	mgr.Keeper().SetNodeAccountSlashPoints(ctx, activeNode.NodeAddress, 50)
	nodeAccounts, err := networkMgr.findBadActors(ctx, 100, 3)
	c.Assert(err, IsNil)
	c.Assert(nodeAccounts, HasLen, 0)

	activeNode1 := GetRandomValidatorNode(NodeActive)
	activeNode1.StatusSince = 900
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode1), IsNil)
	mgr.Keeper().SetNodeAccountSlashPoints(ctx, activeNode1.NodeAddress, 200)

	// findBadActor assumes it is being called during a churn now,
	// so this should now mark this node as bad.
	nodeAccounts, err = networkMgr.findBadActors(ctx, 100, 3)
	c.Assert(err, IsNil)
	c.Assert(nodeAccounts, HasLen, 1)
	c.Assert(nodeAccounts.Contains(activeNode1), Equals, true)

	activeNode2 := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode2), IsNil)
	mgr.Keeper().SetNodeAccountSlashPoints(ctx, activeNode2.NodeAddress, 2000)

	activeNode3 := GetRandomValidatorNode(NodeActive)
	activeNode3.StatusSince = 1000
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode3), IsNil)
	mgr.Keeper().SetNodeAccountSlashPoints(ctx, activeNode3.NodeAddress, 2000)
	ctx = ctx.WithBlockHeight(2000)
	// node 3 and node 2 should both be marked even though node 3 is newer
	// (this is because we're not favoring older nodes anymore)
	nodeAccounts, err = networkMgr.findBadActors(ctx, 100, 3)
	c.Assert(err, IsNil)
	c.Assert(nodeAccounts, HasLen, 2)
	c.Assert(nodeAccounts.Contains(activeNode2), Equals, true)
	c.Assert(nodeAccounts.Contains(activeNode3), Equals, true)
}

func (vts *validatorMgrVCURTestSuite) TestFindLowBondActor(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(1000)

	networkMgr := newValidatorMgrVCUR(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)

	markedLowest := GetRandomValidatorNode(NodeActive)
	markedLowest.LeaveScore = 1024
	setValidatorLiquidityBondForTest(c, ctx, mgr, markedLowest, cosmos.NewUint(1))

	selectableLow := GetRandomValidatorNode(NodeActive)
	setValidatorLiquidityBondForTest(c, ctx, mgr, selectableLow, cosmos.NewUint(9))

	na, err := networkMgr.findLowBondActor(ctx)
	c.Assert(err, IsNil)
	c.Assert(na.NodeAddress.String(), Equals, selectableLow.NodeAddress.String())
}

func (vts *validatorMgrVCURTestSuite) TestFindLowBondActorSkipsGenesisFirstCandidate(c *C) {
	if len(GenesisNodes) < 2 {
		c.Skip("test requires at least two genesis node addresses")
	}

	genesisNodes := append([]string{}, GenesisNodes...)
	sort.Strings(genesisNodes)

	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(1000)

	networkMgr := newValidatorMgrVCUR(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)

	genesisNode := GetRandomValidatorNode(NodeActive)
	genesisNodeAddress, err := cosmos.AccAddressFromBech32(genesisNodes[0])
	c.Assert(err, IsNil)
	genesisBondAddress, err := common.NewAddress(genesisNodes[0], GetCurrentVersion())
	c.Assert(err, IsNil)
	genesisNode.NodeAddress = genesisNodeAddress
	genesisNode.BondAddress = genesisBondAddress
	setValidatorLiquidityBondForTest(c, ctx, mgr, genesisNode, cosmos.NewUint(1))

	nonGenesisNode := GetRandomValidatorNode(NodeActive)
	nonGenesisNodeAddress, err := cosmos.AccAddressFromBech32(genesisNodes[len(genesisNodes)-1])
	c.Assert(err, IsNil)
	nonGenesisNode.NodeAddress = nonGenesisNodeAddress
	setValidatorLiquidityBondForTest(c, ctx, mgr, nonGenesisNode, cosmos.NewUint(20))

	na, err := networkMgr.findLowBondActor(ctx)
	c.Assert(err, IsNil)
	c.Assert(na.NodeAddress.String(), Equals, nonGenesisNode.NodeAddress.String())
}

func (vts *validatorMgrVCURTestSuite) TestMarkLowBondActorSkipsBelowDesiredValidatorSet(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(1000)

	networkMgr := newValidatorMgrVCUR(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)

	desiredValidatorSet := int64(4)
	mgr.Keeper().SetMimir(ctx, constants.DesiredValidatorSet.String(), desiredValidatorSet)

	setValidatorLiquidityBondForTest(c, ctx, mgr, GetRandomValidatorNode(NodeActive), cosmos.NewUint(30))
	setValidatorLiquidityBondForTest(c, ctx, mgr, GetRandomValidatorNode(NodeActive), cosmos.NewUint(10))
	setValidatorLiquidityBondForTest(c, ctx, mgr, GetRandomValidatorNode(NodeActive), cosmos.NewUint(20))

	c.Assert(networkMgr.markLowBondActor(ctx, mgr.Keeper().GetConfigInt64(ctx, constants.DesiredValidatorSet)), IsNil)

	active, err := mgr.Keeper().ListActiveValidators(ctx)
	c.Assert(err, IsNil)
	for _, na := range active {
		c.Assert(na.LeaveScore, Equals, uint64(0))
	}

	setValidatorLiquidityBondForTest(c, ctx, mgr, GetRandomValidatorNode(NodeActive), cosmos.NewUint(40))

	c.Assert(networkMgr.markLowBondActor(ctx, mgr.Keeper().GetConfigInt64(ctx, constants.DesiredValidatorSet)), IsNil)
	active, err = mgr.Keeper().ListActiveValidators(ctx)
	c.Assert(err, IsNil)
	markedCount := 0
	for _, na := range active {
		if na.LeaveScore > 0 {
			markedCount++
		}
	}
	c.Assert(markedCount, Equals, 1)
}

// TestFindOldActor ensures findOldActor returns the active node with the
// lowest StatusSince while skipping genesis nodes. This guards against a
// regression where the genesis skip check compared the running oldest node
// (na) against the genesis address instead of the node currently being
// iterated (n), causing genesis nodes to never be skipped.
func (vts *validatorMgrVCURTestSuite) TestFindOldActor(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(1000)

	networkMgr := newValidatorMgrVCUR(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)

	// no active nodes - the returned node account should be empty
	na, err := networkMgr.findOldActor(ctx)
	c.Assert(err, IsNil)
	c.Assert(na.IsEmpty(), Equals, true)

	// single active node - it should be returned as the oldest actor
	activeNode1 := GetRandomValidatorNode(NodeActive)
	activeNode1.StatusSince = 100
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode1), IsNil)

	na, err = networkMgr.findOldActor(ctx)
	c.Assert(err, IsNil)
	c.Assert(na.Equals(activeNode1), Equals, true)

	// add a node active since an even older height - it should become the
	// oldest actor returned
	activeNode2 := GetRandomValidatorNode(NodeActive)
	activeNode2.StatusSince = 50
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode2), IsNil)

	na, err = networkMgr.findOldActor(ctx)
	c.Assert(err, IsNil)
	c.Assert(na.Equals(activeNode2), Equals, true)

	// a genesis node that is the oldest should be skipped in favor of the
	// next oldest non-genesis node
	genesisAdd, err := common.NewAddress(GenesisNodes[0], mgr.Keeper().GetVersion())
	c.Assert(err, IsNil)

	genesisNode := GetRandomValidatorNode(NodeActive)
	genesisNode.BondAddress = genesisAdd
	genesisNode.StatusSince = 10
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, genesisNode), IsNil)

	na, err = networkMgr.findOldActor(ctx)
	c.Assert(err, IsNil)
	c.Assert(na.Equals(genesisNode), Equals, false, Commentf("genesis node should be skipped"))
	c.Assert(na.Equals(activeNode2), Equals, true, Commentf("next oldest non-genesis node should be returned"))
}

func (vts *validatorMgrVCURTestSuite) TestGetChangedNodes(c *C) {
	ctx, k := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(1)
	ver := GetCurrentVersion()

	mgr := NewDummyMgrWithKeeper(k)
	networkMgr := newValidatorMgrVCUR(k, mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)

	constAccessor := constants.GetConstantValues(ver)
	err := networkMgr.setupValidatorNodes(ctx, 0, constAccessor)
	c.Assert(err, IsNil)

	activeNode := GetRandomValidatorNode(NodeActive)
	activeNodeBond := cosmos.NewUint(100)
	bp := NewBondProviders(activeNode.NodeAddress)
	acc, err := activeNode.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp.Providers = append(bp.Providers, NewBondProvider(acc))
	bp.Providers[0].Bonded = true
	SetupLiquidityBondForTest(c, ctx, k, common.BNBAsset, activeNode.BondAddress, activeNode, activeNodeBond)
	c.Assert(k.SetBondProviders(ctx, bp), IsNil)
	activeNode.ForcedToLeave = true
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, activeNode), IsNil)

	// Zero bond
	disabledNode := GetRandomValidatorNode(NodeDisabled)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, disabledNode), IsNil)

	vault := NewVault(ctx.BlockHeight(), ActiveVault, AsgardVault, GetRandomPubKey(), common.Chains{common.BNBChain}.Strings(), []ChainContract{})
	vault.Membership = append(vault.Membership, activeNode.PubKeySet.Secp256k1.String())
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	newNodes, removedNodes, err := networkMgr.getChangedNodes(ctx, NodeAccounts{activeNode})
	c.Assert(err, IsNil)
	c.Assert(newNodes, HasLen, 0)
	c.Assert(removedNodes, HasLen, 1)
}

func (vts *validatorMgrVCURTestSuite) TestSplitNext(c *C) {
	ctx, k := setupKeeperForTest(c)
	mgr := NewDummyMgr()
	networkMgr := newValidatorMgrVCUR(k, mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)

	nas := make(NodeAccounts, 0)
	for i := 0; i < 90; i++ {
		na := GetRandomValidatorNode(NodeActive)
		naBond := cosmos.NewUint(uint64(i))
		bp := NewBondProviders(na.NodeAddress)
		acc, err := na.BondAddress.AccAddress()
		c.Assert(err, IsNil)
		bp.Providers = append(bp.Providers, NewBondProvider(acc))
		bp.Providers[0].Bonded = true
		SetupLiquidityBondForTest(c, ctx, k, common.BNBAsset, na.BondAddress, na, naBond)
		c.Assert(k.SetBondProviders(ctx, bp), IsNil)
		c.Assert(k.SetNodeAccount(ctx, na), IsNil)
		nas = append(nas, na)
	}
	sets := networkMgr.splitNext(ctx, nas, 30)
	c.Assert(sets, HasLen, 3)
	c.Assert(sets[0], HasLen, 30)
	c.Assert(sets[1], HasLen, 30)
	c.Assert(sets[2], HasLen, 30)

	nas = make(NodeAccounts, 0)
	for i := 0; i < 100; i++ {
		na := GetRandomValidatorNode(NodeActive)
		naBond := cosmos.NewUint(uint64(i))
		bp := NewBondProviders(na.NodeAddress)
		acc, err := na.BondAddress.AccAddress()
		c.Assert(err, IsNil)
		bp.Providers = append(bp.Providers, NewBondProvider(acc))
		bp.Providers[0].Bonded = true
		SetupLiquidityBondForTest(c, ctx, k, common.BNBAsset, na.BondAddress, na, naBond)
		c.Assert(k.SetBondProviders(ctx, bp), IsNil)
		c.Assert(k.SetNodeAccount(ctx, na), IsNil)
		nas = append(nas, na)
	}
	sets = networkMgr.splitNext(ctx, nas, 30)
	c.Assert(sets, HasLen, 4)
	c.Assert(sets[0], HasLen, 25)
	c.Assert(sets[1], HasLen, 25)
	c.Assert(sets[2], HasLen, 25)
	c.Assert(sets[3], HasLen, 25)

	nas = make(NodeAccounts, 0)
	for i := 0; i < 3; i++ {
		na := GetRandomValidatorNode(NodeActive)
		naBond := cosmos.NewUint(uint64(i))
		bp := NewBondProviders(na.NodeAddress)
		acc, err := na.BondAddress.AccAddress()
		c.Assert(err, IsNil)
		bp.Providers = append(bp.Providers, NewBondProvider(acc))
		bp.Providers[0].Bonded = true
		SetupLiquidityBondForTest(c, ctx, k, common.BNBAsset, na.BondAddress, na, naBond)
		c.Assert(k.SetBondProviders(ctx, bp), IsNil)
		c.Assert(k.SetNodeAccount(ctx, na), IsNil)
		nas = append(nas, na)
	}
	sets = networkMgr.splitNext(ctx, nas, 30)
	c.Assert(sets, HasLen, 1)
	c.Assert(sets[0], HasLen, 3)
}

func (vts *validatorMgrVCURTestSuite) TestFindCounToRemove(c *C) {
	// remove one
	c.Check(findCountToRemove(NodeAccounts{
		NodeAccount{LeaveScore: 12},
		NodeAccount{},
		NodeAccount{},
		NodeAccount{},
		NodeAccount{},
	}), Equals, 1)

	// don't remove one
	c.Check(findCountToRemove(NodeAccounts{
		NodeAccount{LeaveScore: 12},
		NodeAccount{LeaveScore: 12},
		NodeAccount{},
		NodeAccount{},
	}), Equals, 0)

	// remove one because of request to leave
	c.Check(findCountToRemove(NodeAccounts{
		NodeAccount{LeaveScore: 12, RequestedToLeave: true},
		NodeAccount{},
		NodeAccount{},
		NodeAccount{},
	}), Equals, 1)

	// remove one because of banned
	c.Check(findCountToRemove(NodeAccounts{
		NodeAccount{LeaveScore: 12, ForcedToLeave: true},
		NodeAccount{},
		NodeAccount{},
		NodeAccount{},
	}), Equals, 1)

	// don't remove more than 1/3rd of node accounts
	c.Check(findCountToRemove(NodeAccounts{
		NodeAccount{LeaveScore: 12},
		NodeAccount{LeaveScore: 12},
		NodeAccount{LeaveScore: 12},
		NodeAccount{LeaveScore: 12},
		NodeAccount{LeaveScore: 12},
		NodeAccount{LeaveScore: 12},
		NodeAccount{LeaveScore: 12},
		NodeAccount{LeaveScore: 12},
		NodeAccount{LeaveScore: 12},
		NodeAccount{LeaveScore: 12},
		NodeAccount{LeaveScore: 12},
		NodeAccount{LeaveScore: 12},
	}), Equals, 3)
}

func (vts *validatorMgrVCURTestSuite) TestFindMaxAbleToLeave(c *C) {
	c.Check(findMaxAbleToLeave(-1), Equals, 0)
	c.Check(findMaxAbleToLeave(0), Equals, 0)
	c.Check(findMaxAbleToLeave(1), Equals, 0)
	c.Check(findMaxAbleToLeave(2), Equals, 0)
	c.Check(findMaxAbleToLeave(3), Equals, 0)
	c.Check(findMaxAbleToLeave(4), Equals, 0)

	c.Check(findMaxAbleToLeave(5), Equals, 1)
	c.Check(findMaxAbleToLeave(6), Equals, 1)
	c.Check(findMaxAbleToLeave(7), Equals, 2)
	c.Check(findMaxAbleToLeave(8), Equals, 2)
	c.Check(findMaxAbleToLeave(9), Equals, 2)
	c.Check(findMaxAbleToLeave(10), Equals, 3)
	c.Check(findMaxAbleToLeave(11), Equals, 3)
	c.Check(findMaxAbleToLeave(12), Equals, 3)
}

func (vts *validatorMgrVCURTestSuite) TestFindNextVaultNodeAccounts(c *C) {
	ctx, k := setupKeeperForTest(c)
	mgr := NewDummyMgrWithKeeper(k)
	networkMgr := newValidatorMgrVCUR(k, mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)
	ver := GetCurrentVersion()
	constAccessor := constants.GetConstantValues(ver)
	nas := NodeAccounts{}
	for i := 0; i < 12; i++ {
		na := GetRandomValidatorNode(NodeActive)
		nas = append(nas, na)
	}
	nas[0].LeaveScore = 1024
	k.SetNodeAccountSlashPoints(ctx, nas[0].NodeAddress, 50)
	nas[1].LeaveScore = 1025
	k.SetNodeAccountSlashPoints(ctx, nas[1].NodeAddress, 200)
	nas[2].ForcedToLeave = true
	nas[3].RequestedToLeave = true
	for _, item := range nas {
		c.Assert(k.SetNodeAccount(ctx, item), IsNil)
	}
	nasAfter, rotate, err := networkMgr.nextVaultNodeAccounts(ctx, 12, constAccessor)
	c.Assert(err, IsNil)
	c.Assert(rotate, Equals, true)
	c.Assert(nasAfter, HasLen, 10)
}

func (vts *validatorMgrVCURTestSuite) TestFindNextVaultNodeAccountsMax(c *C) {
	// test that we don't exceed the targetCount
	ctx, mgr := setupManagerForTest(c)
	networkMgr := newValidatorMgrVCUR(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)
	// create active nodes
	for i := 0; i < 12; i++ {
		na := GetRandomValidatorNode(NodeActive)
		bp := NewBondProviders(na.NodeAddress)
		acc, err := na.BondAddress.AccAddress()
		c.Assert(err, IsNil)
		bp.Providers = append(bp.Providers, NewBondProvider(acc))
		bp.Providers[0].Bonded = true
		SetupLiquidityBondForTest(c, ctx, mgr.Keeper(), common.BNBAsset, na.BondAddress, na, cosmos.NewUint(100*common.One))
		c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)
		if i < 3 {
			na.LeaveScore = 1024
		}
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	}
	// create standby nodes
	for i := 0; i < 12; i++ {
		na := GetRandomValidatorNode(NodeStandby)
		bp := NewBondProviders(na.NodeAddress)
		acc, err := na.BondAddress.AccAddress()
		c.Assert(err, IsNil)
		bp.Providers = append(bp.Providers, NewBondProvider(acc))
		bp.Providers[0].Bonded = true
		SetupLiquidityBondForTest(c, ctx, mgr.Keeper(), common.BNBAsset, na.BondAddress, na, cosmos.NewUint(100*common.One))
		c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	}
	nasAfter, rotate, err := networkMgr.nextVaultNodeAccounts(ctx, 12, mgr.GetConstants())
	c.Assert(err, IsNil)
	c.Assert(rotate, Equals, true)
	c.Assert(nasAfter, HasLen, 12, Commentf("%d", len(nasAfter)))
}

func (vts *validatorMgrVCURTestSuite) TestEquitableBondReward(c *C) {
	ctx, k := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(20)

	mgr := NewDummyMgrWithKeeper(k)
	networkMgr := newValidatorMgrVCUR(k, mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)
	FundModule(c, ctx, mgr.Keeper(), BondName, 100*common.One)
	mgr.Keeper().SetMimir(ctx, "MinimumBondInCacao", 100_000_00000000)

	na1 := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na1), IsNil)

	na2 := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na2), IsNil)

	na3 := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na3), IsNil)

	network, _ := networkMgr.k.GetNetwork(ctx)
	network.BondRewardRune = cosmos.NewUint(9 * common.One)
	c.Assert(mgr.Keeper().SetNetwork(ctx, network), IsNil)

	nodes := NodeAccounts{na1, na2, na3}
	for i, node := range nodes {
		// 1/2 each bp
		// 1/3 and 2/3 each bp respectively
		// 1/4 and 3/4 each bp respectively
		SetupLiquidityBondForTest(c, ctx, k, common.BTCAsset, node.BondAddress, node, cosmos.NewUint(1*common.One))

		extraBP := GetRandomBaseAddress()
		extraBPAcc, _ := extraBP.AccAddress()
		bondAddressAcc, _ := node.BondAddress.AccAddress()
		SetupLiquidityBondForTest(c, ctx, k, common.BTCAsset, extraBP, node, cosmos.NewUint((uint64(i)+1)*common.One))
		bp := NewBondProviders(node.NodeAddress)
		bp.Providers = append(bp.Providers, NewBondProvider(bondAddressAcc), NewBondProvider(extraBPAcc))
		bp.Providers[0].Bonded = true
		bp.Providers[1].Bonded = true
		c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)
	}

	// pay out bond rewards
	c.Assert(networkMgr.ragnarokBondReward(ctx, mgr), IsNil)

	naRewards := make([]cosmos.Uint, 3)
	bondBalance := cosmos.ZeroUint()
	for i, node := range nodes {
		bp, err := k.GetBondProviders(ctx, node.NodeAddress)
		c.Assert(err, IsNil)
		naRewards[i] = cosmos.ZeroUint()
		for j, b := range bp.Providers {
			if j == 0 {
				// 1/2, 1/3, 1/4
				rewardCheck := common.GetUncappedShare(cosmos.NewUint(common.One), cosmos.NewUint((uint64(i)+2)*common.One), cosmos.NewUint(3*common.One))
				bondBalance = cosmos.NewUint(mgr.Keeper().GetBalance(ctx, b.BondAddress).AmountOf(common.BaseAsset().Native()).Uint64())
				c.Check(bondBalance.Equal(rewardCheck), Equals, true, Commentf("expected %d, got %d", rewardCheck, bondBalance))
			} else {
				// 1/2, 2/3, 3/4
				nominator := cosmos.NewUint((uint64(i) + 1) * common.One)
				denominator := cosmos.NewUint((uint64(i) + 2) * common.One)

				rewardCheck := common.GetUncappedShare(nominator, denominator, cosmos.NewUint(3*common.One))
				bondBalance = cosmos.NewUint(mgr.Keeper().GetBalance(ctx, b.BondAddress).AmountOf(common.BaseAsset().Native()).Uint64())
				c.Check(bondBalance.Equal(rewardCheck), Equals, true, Commentf("expected %d, got %d", rewardCheck, bondBalance))
			}

			naRewards[i] = naRewards[i].Add(bondBalance)
		}
	}

	// bond balance should not be zero
	c.Check(!bondBalance.IsZero(), Equals, true, Commentf("expected %d, got %d", 0, bondBalance))

	// There's no reward hard cap. na1, na2, na3 should have the same reward
	for _, reward := range naRewards {
		c.Check(reward.Uint64(), Equals, uint64(3*common.One), Commentf("expected %d, got %d", 3*common.One, reward.Uint64()))
	}
}

func (vts *validatorMgrVCURTestSuite) TestBondProviderRewardAccumulatesWhilePayoutDisabled(c *C) {
	ctx, k := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(20)

	mgr := NewDummyMgrWithKeeper(k)
	networkMgr := newValidatorMgrVCUR(k, mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)
	FundModule(c, ctx, mgr.Keeper(), BondName, 100*common.One)
	mgr.Keeper().SetMimir(ctx, constants.PayBPNodeRewards.String(), 0)

	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	bondAddressAcc, err := na.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(na.NodeAddress)
	bp.Providers = append(bp.Providers, NewBondProvider(bondAddressAcc))
	bp.Providers[0].Bonded = true
	c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)

	nodeBond := cosmos.NewUint(common.One)
	bpBonds := []cosmos.Uint{nodeBond}
	c.Assert(networkMgr.payNodeAccountBondAward(ctx, 10, na, cosmos.NewUint(3*common.One), nodeBond, bpBonds, mgr), IsNil)

	bp, err = k.GetBondProviders(ctx, na.NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(bp.Providers[0].Reward.Equal(cosmos.NewUint(3*common.One)), Equals, true)
	c.Assert(mgr.Keeper().GetBalance(ctx, bondAddressAcc).AmountOf(common.BaseAsset().Native()).IsZero(), Equals, true)

	k.SetNodeAccountSlashPoints(ctx, na.NodeAddress, 0)
	c.Assert(networkMgr.payNodeAccountBondAward(ctx, 10, na, cosmos.NewUint(2*common.One), nodeBond, bpBonds, mgr), IsNil)

	bp, err = k.GetBondProviders(ctx, na.NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(bp.Providers[0].Reward.Equal(cosmos.NewUint(5*common.One)), Equals, true)
	c.Assert(mgr.Keeper().GetBalance(ctx, bondAddressAcc).AmountOf(common.BaseAsset().Native()).IsZero(), Equals, true)

	k.SetNodeAccountSlashPoints(ctx, na.NodeAddress, 0)
	mgr.Keeper().SetMimir(ctx, constants.PayBPNodeRewards.String(), 1)
	c.Assert(networkMgr.payNodeAccountBondAward(ctx, 10, na, cosmos.NewUint(4*common.One), nodeBond, bpBonds, mgr), IsNil)

	bp, err = k.GetBondProviders(ctx, na.NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(bp.Providers[0].Reward.Equal(cosmos.ZeroUint()), Equals, true)
	c.Assert(mgr.Keeper().GetBalance(ctx, bondAddressAcc).AmountOf(common.BaseAsset().Native()).Uint64(), Equals, uint64(9*common.One))
}

// TestBondProviderRewardPaidOnUnbondWhilePayoutDisabled covers the
// counterpart to TestBondProviderRewardAccumulatesWhilePayoutDisabled:
// the previous test verifies accumulated rewards are paid when payouts
// re-enable via a subsequent churn. This one verifies they are also paid
// when the provider fully unbonds *before* payouts re-enable. Without the
// handler_unbond.go fix (pay payBondProviderReward before bp.Remove), the
// accumulated CACAO would be orphaned in BondName when the provider
// record is dropped. The handler invokes payBondProviderReward directly,
// so calling it here exercises the same fund-flow guarantee.
func (vts *validatorMgrVCURTestSuite) TestBondProviderRewardPaidOnUnbondWhilePayoutDisabled(c *C) {
	ctx, k := setupKeeperForTest(c)
	ctx = ctx.WithBlockHeight(20)

	mgr := NewDummyMgrWithKeeper(k)
	networkMgr := newValidatorMgrVCUR(k, mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr, NotNil)
	FundModule(c, ctx, mgr.Keeper(), BondName, 100*common.One)
	mgr.Keeper().SetMimir(ctx, constants.PayBPNodeRewards.String(), 0)

	na := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	bondAddressAcc, err := na.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(na.NodeAddress)
	bp.Providers = append(bp.Providers, NewBondProvider(bondAddressAcc))
	bp.Providers[0].Bonded = true
	c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)

	// Accumulate 5 CACAO across two churns while PayBPNodeRewards is disabled.
	nodeBond := cosmos.NewUint(common.One)
	bpBonds := []cosmos.Uint{nodeBond}
	c.Assert(networkMgr.payNodeAccountBondAward(ctx, 10, na, cosmos.NewUint(3*common.One), nodeBond, bpBonds, mgr), IsNil)
	k.SetNodeAccountSlashPoints(ctx, na.NodeAddress, 0)
	c.Assert(networkMgr.payNodeAccountBondAward(ctx, 10, na, cosmos.NewUint(2*common.One), nodeBond, bpBonds, mgr), IsNil)

	bp, err = k.GetBondProviders(ctx, na.NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(bp.Providers[0].Reward.Equal(cosmos.NewUint(5*common.One)), Equals, true)
	c.Assert(mgr.Keeper().GetBalance(ctx, bondAddressAcc).AmountOf(common.BaseAsset().Native()).IsZero(), Equals, true)

	// Provider unbonds before payouts re-enable: the handler_unbond.go fix
	// calls payBondProviderReward before bp.Remove, paying the accumulated
	// reward to the provider's bond address.
	provider := bp.Get(bondAddressAcc)
	c.Assert(provider.HasRewards(), Equals, true)
	c.Assert(payBondProviderReward(ctx, mgr, provider, bp), IsNil)

	// Provider received the 5 CACAO; in-state Reward zeroed.
	c.Assert(mgr.Keeper().GetBalance(ctx, bondAddressAcc).AmountOf(common.BaseAsset().Native()).Uint64(), Equals, uint64(5*common.One))
	bp, err = k.GetBondProviders(ctx, na.NodeAddress)
	c.Assert(err, IsNil)
	refreshedProvider := bp.Get(bondAddressAcc)
	c.Assert(refreshedProvider.Reward == nil || refreshedProvider.Reward.IsZero(), Equals, true)
}

func (vts *validatorMgrVCURTestSuite) TestActiveNodeRequestToLeaveShouldBeStandby(c *C) {
	var err error
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(10)

	// create active asgard vault
	asgard := GetRandomVault()
	c.Assert(mgr.Keeper().SetVault(ctx, asgard), IsNil)

	// Add bonders/validators
	bonderCount := 4
	for i := 1; i <= bonderCount; i++ {
		na := GetRandomValidatorNode(NodeActive)
		na.ActiveBlockHeight = 5
		naBond := cosmos.NewUint(100 * uint64(i) * common.One)
		SetupLiquidityBondForTest(c, ctx, mgr.Keeper(), common.BNBAsset, na.BondAddress, na, naBond)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

		// Add bond to asgard
		asgard.AddFunds(common.Coins{
			common.NewCoin(common.BaseAsset(), naBond),
		})
		asgard.Membership = append(asgard.Membership, na.PubKeySet.Secp256k1.String())
		c.Assert(mgr.Keeper().SetVault(ctx, asgard), IsNil)
	}
	// set one node request to leave
	nodeKey := asgard.Membership[0]
	nodePubKey, err := common.NewPubKey(nodeKey)
	c.Assert(err, IsNil)
	na, err := mgr.Keeper().GetNodeAccountByPubKey(ctx, nodePubKey)
	c.Assert(err, IsNil)
	na.RequestedToLeave = true
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	newAsgard := GetRandomVault()
	newAsgard.Type = AsgardVault
	newAsgard.Membership = asgard.Membership[1:]
	c.Assert(mgr.Keeper().SetVault(ctx, newAsgard), IsNil)
	c.Assert(mgr.NetworkMgr().RotateVault(ctx, newAsgard), IsNil)

	updates := mgr.ValidatorMgr().EndBlock(ctx, mgr)
	c.Assert(updates, NotNil)

	naAfter, err := mgr.Keeper().GetNodeAccount(ctx, na.NodeAddress)
	c.Assert(err, IsNil)
	c.Assert(naAfter.RequestedToLeave, Equals, false)
}

func (vts *validatorMgrVCURTestSuite) TestFindNextVaultNodeAccountsBFT(c *C) {
	// ensure that we don't lose BFT when more nodes will churn out that nodes
	// that can churn in
	ctx, mgr := setupManagerForTest(c)
	validatorMgr := newValidatorMgrVCUR(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	constAccessor := mgr.GetConstants()

	c.Assert(validatorMgr, NotNil)
	// create active nodes
	for i := 0; i < 4; i++ {
		na := GetRandomValidatorNode(NodeActive)
		if i < 3 {
			na.LeaveScore = 1024
		}
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	}
	// create standby nodes
	for i := 0; i < 2; i++ {
		na := GetRandomValidatorNode(NodeReady)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
	}
	err := validatorMgr.markReadyActors(ctx, constAccessor)
	c.Assert(err, IsNil)
	nasAfter, rotate, err := validatorMgr.nextVaultNodeAccounts(ctx, 4, constAccessor)
	c.Assert(err, IsNil)
	c.Assert(rotate, Equals, false)
	c.Assert(nasAfter, HasLen, 4, Commentf("%d", len(nasAfter)))
}

// secp256k1ConsPubKey returns a bech32 consensus pubkey that decodes, but is a
// secp256k1 key rather than the ed25519 key Tendermint requires.
func secp256k1ConsPubKey(c *C) string {
	accts := simtypes.RandomAccounts(rand.New(rand.NewSource(7)), 1) // #nosec G404 test only
	k, err := cosmos.Bech32ifyPubKey(cosmos.Bech32PubKeyTypeConsPub, accts[0].PubKey)
	c.Assert(err, IsNil)
	_, err = cosmos.GetPubKeyFromBech32(cosmos.Bech32PubKeyTypeConsPub, k)
	c.Assert(err, IsNil)
	return k
}

// churnInNodeWithConsKey sets up four active validators and a ready node with
// consensus key consKey, all members of the active vault, so the next EndBlock
// churns the ready node in.
func churnInNodeWithConsKey(c *C, consKey string) (cosmos.Context, *Mgrs, NodeAccount) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(10)
	asgard := GetRandomVault()
	asgard.Membership = nil
	for i := 0; i < 4; i++ {
		na := GetRandomValidatorNode(NodeActive)
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
		asgard.Membership = append(asgard.Membership, na.PubKeySet.Secp256k1.String())
	}
	ready := GetRandomValidatorNode(NodeReady)
	ready.ValidatorConsPubKey = consKey
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, ready), IsNil)
	asgard.Membership = append(asgard.Membership, ready.PubKeySet.Secp256k1.String())
	c.Assert(mgr.Keeper().SetVault(ctx, asgard), IsNil)
	return ctx, mgr, ready
}

// TestEndBlockRejectsNonEd25519ConsKey: a node whose consensus key is not
// ed25519 is not activated and never reaches the validator updates. Before
// 1.135.0 it was activated and its 33-byte key handed to Tendermint.
func (vts *validatorMgrVCURTestSuite) TestEndBlockRejectsNonEd25519ConsKey(c *C) {
	ctx, mgr, ready := churnInNodeWithConsKey(c, secp256k1ConsPubKey(c))
	vm := newValidatorMgrV130(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	updates := vm.EndBlock(ctx, mgr)
	c.Assert(updates, HasLen, 1)
	c.Check(updates[0].PubKey.GetEd25519(), HasLen, 33)
	na, err := mgr.Keeper().GetNodeAccount(ctx, ready.NodeAddress)
	c.Assert(err, IsNil)
	c.Check(na.Status, Equals, NodeActive)

	ctx, mgr, ready = churnInNodeWithConsKey(c, secp256k1ConsPubKey(c))
	vmCur := newValidatorMgrVCUR(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	updates = vmCur.EndBlock(ctx, mgr)
	c.Check(updates, HasLen, 0)
	na, err = mgr.Keeper().GetNodeAccount(ctx, ready.NodeAddress)
	c.Assert(err, IsNil)
	c.Check(na.Status, Not(Equals), NodeActive)

	// An ed25519 key is activated as before.
	ctx, mgr, ready = churnInNodeWithConsKey(c, GetRandomBech32ConsensusPubKey())
	vmCur = newValidatorMgrVCUR(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	updates = vmCur.EndBlock(ctx, mgr)
	c.Assert(updates, HasLen, 1)
	c.Check(updates[0].PubKey.GetEd25519(), HasLen, 32)
	na, err = mgr.Keeper().GetNodeAccount(ctx, ready.NodeAddress)
	c.Assert(err, IsNil)
	c.Check(na.Status, Equals, NodeActive)
}

// TestPreflightRejectsNonEd25519ConsKey: a node already holding a non-ed25519
// consensus key in state cannot pass preflight and become ready.
func (vts *validatorMgrVCURTestSuite) TestPreflightRejectsNonEd25519ConsKey(c *C) {
	ctx, mgr := setupManagerForTest(c)
	na := GetRandomValidatorNode(NodeStandby)
	na.ValidatorConsPubKey = secp256k1ConsPubKey(c)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)

	vm := newValidatorMgrVCUR(mgr.Keeper(), mgr.NetworkMgr(), mgr.TxOutStore(), mgr.EventMgr())
	status, err := vm.NodeAccountPreflightCheck(ctx, na, mgr.GetConstants())
	c.Assert(err, NotNil)
	c.Check(err.Error(), Matches, ".*consensus pubkey.*")
	c.Check(status, Equals, NodeStandby)
}

// A churn through ValidatorMgr.EndBlock purges operational node votes and
// keeps economic and symbolic votes and every set mimir value.
func (vts *validatorMgrVCURTestSuite) TestChurnPurgesOperationalNodeMimirs(c *C) {
	ctx, mgr := setupManagerForTest(c)
	ctx = ctx.WithBlockHeight(10)
	k := mgr.Keeper()

	asgard := GetRandomVault()
	c.Assert(k.SetVault(ctx, asgard), IsNil)
	for i := 1; i <= 4; i++ {
		na := GetRandomValidatorNode(NodeActive)
		na.ActiveBlockHeight = 5
		naBond := cosmos.NewUint(100 * uint64(i) * common.One)
		SetupLiquidityBondForTest(c, ctx, k, common.BNBAsset, na.BondAddress, na, naBond)
		c.Assert(k.SetNodeAccount(ctx, na), IsNil)
		asgard.AddFunds(common.Coins{common.NewCoin(common.BaseAsset(), naBond)})
		asgard.Membership = append(asgard.Membership, na.PubKeySet.Secp256k1.String())
		c.Assert(k.SetVault(ctx, asgard), IsNil)
	}
	voter := GetRandomBech32Addr()
	c.Assert(k.SetNodeMimir(ctx, "HaltTrading", 1, voter), IsNil)
	c.Assert(k.SetNodeMimir(ctx, "MaxSynthPerPoolDepth", 3500, voter), IsNil)
	c.Assert(k.SetNodeMimir(ctx, constants.SymbolicNodeMimirValue+"PROPOSAL1", 1, voter), IsNil)
	k.SetMimir(ctx, "HaltTrading", 1)

	newAsgard := GetRandomVault()
	newAsgard.Type = AsgardVault
	newAsgard.Membership = asgard.Membership[1:]
	c.Assert(k.SetVault(ctx, newAsgard), IsNil)
	c.Assert(mgr.NetworkMgr().RotateVault(ctx, newAsgard), IsNil)
	c.Assert(mgr.ValidatorMgr().EndBlock(ctx, mgr), NotNil)

	for key, kept := range map[string]bool{
		"HaltTrading":          false,
		"MaxSynthPerPoolDepth": true,
		constants.SymbolicNodeMimirValue + "PROPOSAL1": true,
	} {
		mimirs, err := k.GetNodeMimirs(ctx, key)
		c.Assert(err, IsNil)
		c.Check(mimirs.Has(strings.ToUpper(key), voter), Equals, kept, Commentf("%s", key))
	}
	val, err := k.GetMimir(ctx, "HaltTrading")
	c.Assert(err, IsNil)
	c.Assert(val, Equals, int64(1))
}
