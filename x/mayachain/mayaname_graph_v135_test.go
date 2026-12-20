package mayachain

import (
	"fmt"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type MAYANameGraphV135Suite struct{}

var _ = Suite(&MAYANameGraphV135Suite{})

func graphNameV135(name string, children ...string) MAYAName {
	mn := MAYAName{Name: name, ExpireBlockHeight: 1000000, Owner: GetRandomBech32Addr()}
	for _, child := range children {
		mn.Subaffiliates = append(mn.Subaffiliates, types.MAYANameSubaffiliate{Name: child, Bps: cosmos.NewUint(100)})
	}
	return mn
}

func (s *MAYANameGraphV135Suite) TestCyclesAndBounds(c *C) {
	names := map[string]MAYAName{"a": graphNameV135("a", "A")}
	reads := 0
	load := func(name string) (MAYAName, bool, error) { reads++; mn, ok := names[name]; return mn, ok, nil }
	_, err := walkMAYANameGraphV135(names["a"], load)
	c.Assert(err, ErrorMatches, "circular MAYAName reference: a at .*")
	c.Assert(reads, Equals, 0)
	names["a"] = graphNameV135("a", "b")
	names["b"] = graphNameV135("b", "A")
	_, err = walkMAYANameGraphV135(names["a"], load)
	c.Assert(err, ErrorMatches, "circular MAYAName reference: a at .*")
	// Exactly ten name levels are allowed; the eleventh is rejected.
	names = map[string]MAYAName{}
	for i := 0; i < 10; i++ {
		names[fmt.Sprint(i)] = graphNameV135(fmt.Sprint(i), fmt.Sprint(i+1))
	}
	_, err = walkMAYANameGraphV135(names["0"], load)
	c.Assert(err, IsNil)
	names["10"] = graphNameV135("10")
	_, err = walkMAYANameGraphV135(names["0"], load)
	c.Assert(err, ErrorMatches, "MAYAName graph exceeds depth 10 at .*")
	names = map[string]MAYAName{"a": graphNameV135("a", "one", "two", "three", "four", "five", "six")}
	_, err = walkMAYANameGraphV135(names["a"], load)
	c.Assert(err, ErrorMatches, "MAYAName a exceeds 5 subaffiliates at .*")

	// The virtual root in a swap memo is depth zero: ten MAYAName levels are
	// valid, while an existing eleventh level is rejected.
	names = map[string]MAYAName{}
	for i := 0; i < 11; i++ {
		name := fmt.Sprintf("v%d", i)
		mn := graphNameV135(name)
		if i < 10 {
			mn = graphNameV135(name, fmt.Sprintf("v%d", i+1))
		}
		names[name] = mn
	}
	virtual := graphNameV135("", "v0")
	_, err = walkMAYANameGraphV135(virtual, load)
	c.Assert(err, ErrorMatches, "MAYAName graph exceeds depth 10 at .*")
	names["v9"] = graphNameV135("v9")
	_, err = walkMAYANameGraphV135(virtual, load)
	c.Assert(err, IsNil)
}

func (s *MAYANameGraphV135Suite) TestSharedDAGWork(c *C) {
	names := map[string]MAYAName{}
	// Only sixteen vertices, but hundreds of expanded paths.
	for depth := 0; depth < 8; depth++ {
		for side := 0; side < 2; side++ {
			name := fmt.Sprintf("n%d_%d", depth, side)
			mn := graphNameV135(name)
			if depth < 7 {
				mn = graphNameV135(name, fmt.Sprintf("n%d_0", depth+1), fmt.Sprintf("n%d_1", depth+1))
			}
			names[name] = mn
		}
	}
	reads := 0
	_, err := walkMAYANameGraphV135(names["n0_0"], func(name string) (MAYAName, bool, error) { reads++; mn, ok := names[name]; return mn, ok, nil })
	c.Assert(err, ErrorMatches, "MAYAName graph exceeds 100 expanded edges at .*")
	c.Assert(reads, Equals, 100)
}

func (s *MAYANameGraphV135Suite) TestHandlerRejectsMixedCaseAndPoison(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	h := NewManageMAYANameHandler(mgr)
	addr := GetRandomBaseAddress()
	owner, err := addr.AccAddress()
	c.Assert(err, IsNil)
	coin := common.NewCoin(common.BaseAsset(), cosmos.NewUint(1001*common.One))
	msg := NewMsgManageMAYAName("newname", common.BASEChain, addr, coin, 0, common.EmptyAsset, cosmos.ZeroUint(), []cosmos.Uint{cosmos.NewUint(100)}, []string{"NEWNAME"}, owner, owner)
	c.Assert(h.validate(ctx, *msg), ErrorMatches, ".*subaffiliate MAYAName must be different.*")
	poison := graphNameV135("poison", "POISON")
	mgr.Keeper().SetMAYAName(ctx, poison)
	msg.SubaffiliateName = []string{"poison"}
	c.Assert(h.validate(ctx, *msg), ErrorMatches, ".*circular MAYAName reference: poison at .*")
	// Legacy versions continue to accept the original mixed-case poisoning update.
	ctx, mgr = setupManagerForTestVersion(c, semver.MustParse("1.134.0"))
	h = NewManageMAYANameHandler(mgr)
	mn := graphNameV135("newname")
	mn.Owner = owner
	mgr.Keeper().SetMAYAName(ctx, mn)
	msg.SubaffiliateName = []string{"NEWNAME"}
	c.Assert(h.validate(ctx, *msg), IsNil)
}

func (s *MAYANameGraphV135Suite) TestPayoutPoisonAndParity(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	poison := graphNameV135("poison", "POISON")
	mgr.Keeper().SetMAYAName(ctx, poison)
	root := graphNameV135("", "poison")
	amount := cosmos.NewUint(10000000)
	shares, remaining := calculateNestedAffiliateShares(ctx, mgr, root, amount, cosmos.NewUint(200))
	c.Assert(len(shares), Equals, 1)
	c.Assert(shares[0].mayaname.Name, Equals, "poison")
	c.Assert(remaining.Equal(cosmos.NewUint(100)), Equals, true)
	stored, err := mgr.Keeper().GetMAYAName(ctx, "poison")
	c.Assert(err, IsNil)
	c.Assert(stored.Subaffiliates[0].Name, Equals, "POISON")
	child := graphNameV135("child")
	parent := graphNameV135("parent", "child")
	mgr.Keeper().SetMAYAName(ctx, parent)
	mgr.Keeper().SetMAYAName(ctx, child)
	root = graphNameV135("", "parent", "child")
	oldShares, oldRemaining := calculateNestedAffiliateSharesV118(ctx, mgr, root, amount, cosmos.NewUint(200))
	shares, remaining = calculateNestedAffiliateSharesV135(ctx, mgr, root, amount, cosmos.NewUint(200))
	c.Assert(remaining.Equal(oldRemaining), Equals, true)
	c.Assert(len(shares), Equals, len(oldShares))
	for i := range shares {
		c.Assert(shares[i].amount.Equal(oldShares[i].amount), Equals, true)
		c.Assert(shares[i].mayaname.Name, Equals, oldShares[i].mayaname.Name)
		c.Assert(shares[i].parent, Equals, oldShares[i].parent)
	}
}

func (s *MAYANameGraphV135Suite) TestPayoutCutsOnlyUnsafeBranchAndKeepsHealthySiblings(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	attacker := graphNameV135("attacker", "attacker")
	healthy := graphNameV135("healthy")
	parent := graphNameV135("parent", "attacker", "healthy")
	unrelated := graphNameV135("unrelated")
	for _, mn := range []MAYAName{attacker, healthy, parent, unrelated} {
		mgr.Keeper().SetMAYAName(ctx, mn)
	}
	virtual := graphNameV135("", "parent", "unrelated")
	shares, _ := calculateNestedAffiliateSharesV135(ctx, mgr, virtual, cosmos.NewUint(10000000), cosmos.NewUint(400))
	paid := make(map[string]cosmos.Uint)
	for _, share := range shares {
		name := share.mayaname.Name
		amount, ok := paid[name]
		if !ok {
			amount = cosmos.ZeroUint()
		}
		paid[name] = amount.Add(share.amount)
	}
	for _, name := range []string{"attacker", "healthy", "parent", "unrelated"} {
		c.Assert(paid[name].IsZero(), Equals, false, Commentf("missing payout for %s", name))
	}
	stored, err := mgr.Keeper().GetMAYAName(ctx, "attacker")
	c.Assert(err, IsNil)
	c.Assert(stored.Subaffiliates, DeepEquals, attacker.Subaffiliates)
}

func (s *MAYANameGraphV135Suite) TestPoisonedNameCanBeMaintainedAndRepaired(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	poison := graphNameV135("poison", "POISON")
	mgr.Keeper().SetMAYAName(ctx, poison)
	owner := poison.Owner
	address := GetRandomBaseAddress()
	msg := NewMsgManageMAYAName("poison", common.BASEChain, address,
		common.NewCoin(common.BaseAsset(), cosmos.ZeroUint()), 0, common.EmptyAsset,
		cosmos.ZeroUint(), []cosmos.Uint{cosmos.ZeroUint()}, []string{"poison"}, owner, owner)
	handler := NewManageMAYANameHandler(mgr)
	c.Assert(handler.validate(ctx, *msg), IsNil)
	_, err := handler.handle(ctx, *msg)
	c.Assert(err, IsNil)
	stored, err := mgr.Keeper().GetMAYAName(ctx, "poison")
	c.Assert(err, IsNil)
	c.Assert(len(stored.Subaffiliates), Equals, 0)
	c.Assert(stored.GetAlias(common.BASEChain).Equals(address), Equals, true)
}

func (s *MAYANameGraphV135Suite) TestMigrationDoesNotRewriteAttackerPrepositionedEdges(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	// An attacker can name a victim as an affiliate without consent. A
	// pre-positioned long path must never make migration erase victim state.
	for i := 0; i < 9; i++ {
		name := fmt.Sprintf("attacker%d", i)
		mn := graphNameV135(name)
		if i < 8 {
			mn.Subaffiliates = []types.MAYANameSubaffiliate{{Name: fmt.Sprintf("attacker%d", i+1), Bps: cosmos.NewUint(100)}}
		} else {
			mn.Subaffiliates = []types.MAYANameSubaffiliate{{Name: "victim", Bps: cosmos.NewUint(100)}}
		}
		mgr.Keeper().SetMAYAName(ctx, mn)
	}
	victim := graphNameV135("victim", "victimchild")
	mgr.Keeper().SetMAYAName(ctx, victim)
	mgr.Keeper().SetMAYAName(ctx, graphNameV135("victimchild"))
	migrateStoreV135(ctx, mgr)
	stored, err := mgr.Keeper().GetMAYAName(ctx, "victim")
	c.Assert(err, IsNil)
	c.Assert(stored.Subaffiliates, DeepEquals, victim.Subaffiliates)
	_, err = walkMAYANameGraphV135(graphNameV135("", "attacker0"), func(name string) (MAYAName, bool, error) {
		if !mgr.Keeper().MAYANameExists(ctx, name) {
			return MAYAName{}, false, nil
		}
		n, e := mgr.Keeper().GetMAYAName(ctx, name)
		return n, true, e
	})
	c.Assert(err, ErrorMatches, "MAYAName graph exceeds depth 10 at .*")
}

func (s *MAYANameGraphV135Suite) TestMigrationDoesNotDecodeOrHaltOnCorruptRecord(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	mn := graphNameV135("Healthy", "HEALTHY")
	mgr.Keeper().SetMAYAName(ctx, mn)
	broken := graphNameV135("broken")
	mgr.Keeper().SetMAYAName(ctx, broken)
	iterator := mgr.Keeper().GetMAYANameIterator(ctx)
	var key []byte
	for ; iterator.Valid(); iterator.Next() {
		var n MAYAName
		c.Assert(mgr.Keeper().Cdc().Unmarshal(iterator.Value(), &n), IsNil)
		if n.Name == "broken" {
			key = append([]byte(nil), iterator.Key()...)
			break
		}
	}
	iterator.Close()
	c.Assert(len(key) > 0, Equals, true)
	ctx.KVStore(mgr.storeKey).Set(key, []byte{0xff})
	mgr.Keeper().SetStoreVersion(ctx, 134)
	c.Assert(newStoreMgr(mgr).migrate(ctx, 135), IsNil)
	c.Assert(mgr.Keeper().GetStoreVersion(ctx), Equals, int64(135))
	stored, err := mgr.Keeper().GetMAYAName(ctx, "healthy")
	c.Assert(err, IsNil)
	c.Assert(stored.Name, Equals, "Healthy")
	c.Assert(stored.Subaffiliates[0].Name, Equals, "HEALTHY")
}

// A descendant update can increase the depth/work of its incoming ancestors.
// No reverse index is available, so ingress bounds its own reachable graph and
// payout rechecks the complete expanded graph, failing closed without mutation.
func (s *MAYANameGraphV135Suite) TestAncestorGrowthFailsClosed(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	for i := 0; i < 10; i++ {
		mn := graphNameV135(fmt.Sprintf("n%d", i))
		if i < 9 {
			mn = graphNameV135(fmt.Sprintf("n%d", i), fmt.Sprintf("n%d", i+1))
		}
		mgr.Keeper().SetMAYAName(ctx, mn)
	}
	leaf, err := mgr.Keeper().GetMAYAName(ctx, "n9")
	c.Assert(err, IsNil)
	addr := common.Address(leaf.Owner.String())
	child := graphNameV135("child")
	mgr.Keeper().SetMAYAName(ctx, child)
	msg := NewMsgManageMAYAName("n9", common.BASEChain, addr, common.NewCoin(common.BaseAsset(), cosmos.ZeroUint()), 0, common.EmptyAsset, cosmos.ZeroUint(), []cosmos.Uint{cosmos.NewUint(100)}, []string{"child"}, leaf.Owner, leaf.Owner)
	handler := NewManageMAYANameHandler(mgr)
	c.Assert(handler.validate(ctx, *msg), IsNil)
	_, err = handler.handle(ctx, *msg)
	c.Assert(err, IsNil)
	root := graphNameV135("", "n0")
	shares, remaining := calculateNestedAffiliateShares(ctx, mgr, root, cosmos.NewUint(1000000), cosmos.NewUint(200))
	c.Assert(len(shares) > 0, Equals, true)
	c.Assert(remaining.LT(cosmos.NewUint(200)), Equals, true)
	stored, err := mgr.Keeper().GetMAYAName(ctx, "n9")
	c.Assert(err, IsNil)
	c.Assert(stored.Subaffiliates[0].Name, Equals, "child")
}

func (s *MAYANameGraphV135Suite) TestMigrationLeavesUnsafeGraphsForBoundedRuntimeHandling(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	for i := 0; i < 12; i++ {
		mn := graphNameV135(fmt.Sprintf("deep%d", i))
		if i < 11 {
			mn = graphNameV135(mn.Name, fmt.Sprintf("deep%d", i+1))
		}
		mgr.Keeper().SetMAYAName(ctx, mn)
	}
	mgr.Keeper().SetMAYAName(ctx, graphNameV135("wide", "one", "two", "three", "four", "five", "six"))
	for depth := 0; depth < 8; depth++ {
		for side := 0; side < 2; side++ {
			mn := graphNameV135(fmt.Sprintf("dag%d_%d", depth, side))
			if depth < 7 {
				mn = graphNameV135(mn.Name, fmt.Sprintf("dag%d_0", depth+1), fmt.Sprintf("dag%d_1", depth+1))
			}
			mgr.Keeper().SetMAYAName(ctx, mn)
		}
	}
	migrateStoreV135(ctx, mgr)
	wide, err := mgr.Keeper().GetMAYAName(ctx, "wide")
	c.Assert(err, IsNil)
	c.Assert(wide.Subaffiliates, HasLen, 6)
}

func (s *MAYANameGraphV135Suite) TestOwnerMaintenanceAndDeletionOnUnsafeGraph(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	h := NewManageMAYANameHandler(mgr)
	mn := graphNameV135("unsafe", "UNSAFE", "expired")
	mgr.Keeper().SetMAYAName(ctx, mn)
	addr := common.Address(mn.Owner.String())
	msg := NewMsgManageMAYAName(mn.Name, common.BASEChain, addr, common.NewCoin(common.BaseAsset(), cosmos.NewUint(common.One)), 0, common.EmptyAsset, EmptyBps, nil, nil, mn.Owner, mn.Owner)
	// Renewal and alias maintenance are authorized even while the graph is bad.
	c.Assert(h.validate(ctx, *msg), IsNil)
	_, err := h.handle(ctx, *msg)
	c.Assert(err, IsNil)
	stored, err := mgr.Keeper().GetMAYAName(ctx, mn.Name)
	c.Assert(err, IsNil)
	c.Assert(stored.ExpireBlockHeight > mn.ExpireBlockHeight, Equals, true)
	c.Assert(stored.GetAlias(common.BASEChain).Equals(addr), Equals, true)
	// No-op, expired-edge removal and the case-variant self-edge removal all work.
	msg.Coin.Amount = cosmos.ZeroUint()
	c.Assert(h.validate(ctx, *msg), IsNil)
	msg.SubaffiliateName = []string{"expired", "UNSAFE"}
	msg.SubaffiliateBps = []cosmos.Uint{cosmos.ZeroUint()}
	c.Assert(h.validate(ctx, *msg), IsNil)
	_, err = h.handle(ctx, *msg)
	c.Assert(err, IsNil)
	stored, err = mgr.Keeper().GetMAYAName(ctx, mn.Name)
	c.Assert(err, IsNil)
	c.Assert(stored.Subaffiliates, HasLen, 0)
	// A transfer cannot be blocked by a different remaining legacy cycle.
	mn.Subaffiliates = []types.MAYANameSubaffiliate{{Name: "unsafe", Bps: cosmos.NewUint(100)}}
	mgr.Keeper().SetMAYAName(ctx, mn)
	msg.SubaffiliateName, msg.SubaffiliateBps = nil, nil
	msg.Owner = GetRandomBech32Addr()
	c.Assert(h.validate(ctx, *msg), IsNil)
	_, err = h.handle(ctx, *msg)
	c.Assert(err, IsNil)
	stored, err = mgr.Keeper().GetMAYAName(ctx, mn.Name)
	c.Assert(err, IsNil)
	c.Assert(stored.Owner.Equals(msg.Owner), Equals, true)
	c.Assert(stored.Subaffiliates, HasLen, 1)
}

func (s *MAYANameGraphV135Suite) TestHandlerDepthDegreeWorkLimits(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	h := NewManageMAYANameHandler(mgr)
	ownerName := graphNameV135("owner")
	mgr.Keeper().SetMAYAName(ctx, ownerName)
	addr := common.Address(ownerName.Owner.String())
	msg := NewMsgManageMAYAName("owner", common.BASEChain, addr, common.NewCoin(common.BaseAsset(), cosmos.ZeroUint()), 0, common.EmptyAsset, EmptyBps, []cosmos.Uint{cosmos.NewUint(100)}, []string{"deep0"}, ownerName.Owner, ownerName.Owner)
	for i := 0; i < 10; i++ {
		mn := graphNameV135(fmt.Sprintf("deep%d", i))
		if i < 9 {
			mn = graphNameV135(mn.Name, fmt.Sprintf("deep%d", i+1))
		}
		mgr.Keeper().SetMAYAName(ctx, mn)
	}
	c.Assert(h.validate(ctx, *msg), ErrorMatches, "MAYAName graph exceeds depth 10 at deep8 -> deep9")
	ownerName.Subaffiliates = nil
	for i := 0; i < 5; i++ {
		child := graphNameV135(fmt.Sprintf("degree%d", i))
		mgr.Keeper().SetMAYAName(ctx, child)
		ownerName.Subaffiliates = append(ownerName.Subaffiliates, types.MAYANameSubaffiliate{Name: child.Name, Bps: cosmos.NewUint(100)})
	}
	mgr.Keeper().SetMAYAName(ctx, ownerName)
	msg.SubaffiliateName = []string{"deep9"}
	c.Assert(h.validate(ctx, *msg), ErrorMatches, "MAYAName owner exceeds 5 subaffiliates at owner -> degree0")
	ownerName.Subaffiliates = nil
	mgr.Keeper().SetMAYAName(ctx, ownerName)
	for d := 0; d < 8; d++ {
		for side := 0; side < 2; side++ {
			mn := graphNameV135(fmt.Sprintf("work%d_%d", d, side))
			if d < 7 {
				mn = graphNameV135(mn.Name, fmt.Sprintf("work%d_0", d+1), fmt.Sprintf("work%d_1", d+1))
			}
			mgr.Keeper().SetMAYAName(ctx, mn)
		}
	}
	msg.SubaffiliateName = []string{"work0_0"}
	c.Assert(h.validate(ctx, *msg), ErrorMatches, "MAYAName graph exceeds 100 expanded edges at .* -> .*")
}

func (s *MAYANameGraphV135Suite) TestVirtualRootDepthBoundary(c *C) {
	names := map[string]MAYAName{}
	for i := 0; i < 10; i++ {
		mn := graphNameV135(fmt.Sprintf("n%d", i))
		if i < 9 {
			mn = graphNameV135(mn.Name, fmt.Sprintf("n%d", i+1))
		}
		names[mn.Name] = mn
	}
	load := func(name string) (MAYAName, bool, error) { mn, ok := names[name]; return mn, ok, nil }
	virtual := graphNameV135("", "n0")
	_, err := walkMAYANameGraphV135(virtual, load)
	c.Assert(err, IsNil)
	names["n9"] = graphNameV135("n9", "n10")
	names["n10"] = graphNameV135("n10")
	_, err = walkMAYANameGraphV135(virtual, load)
	c.Assert(err, ErrorMatches, "MAYAName graph exceeds depth 10 at n9 -> n10")
}
