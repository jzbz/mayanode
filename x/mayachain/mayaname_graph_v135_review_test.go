package mayachain

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	mayakeeper "gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type countingMAYANameExistsKeeperV135 struct {
	mayakeeper.Keeper
	calls map[string]int
}

func (k *countingMAYANameExistsKeeperV135) MAYANameExists(ctx cosmos.Context, name string) bool {
	k.calls[name]++
	return k.Keeper.MAYANameExists(ctx, name)
}

func rawMAYANameSnapshotV135(c *C, ctx cosmos.Context, mgr *Mgrs) map[string][]byte {
	records := map[string][]byte{}
	iterator := mgr.Keeper().GetMAYANameIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		records[string(iterator.Key())] = append([]byte(nil), iterator.Value()...)
	}
	return records
}

// Even the preference to remove case-mismatched cycle edges is unsafe: the
// mismatched edge can be a victim's legitimate, earlier registration, while the
// attacker later adds an exact-match cycle-closing edge. Migration lacks evidence
// of which owner introduced the cycle and must not choose one owner's contract.
func (s *MAYANameGraphV135Suite) TestMigrationCannotRemoveVictimEdges(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	victim := graphNameV135("victim", "recipient", "EVIL")
	recipient := graphNameV135("recipient")
	evil := graphNameV135("evil", "victim")
	mgr.Keeper().SetMAYAName(ctx, victim)
	mgr.Keeper().SetMAYAName(ctx, recipient)
	mgr.Keeper().SetMAYAName(ctx, evil)
	// Nine pre-positioned, lexically earlier attacker names would cause the old
	// depth migration to delete victim -> recipient rather than attacker edges.
	for i := 0; i < 9; i++ {
		child := "victim"
		if i < 8 {
			child = fmt.Sprintf("a%d", i+1)
		}
		mn := graphNameV135(fmt.Sprintf("a%d", i), child)
		mn.ExpireBlockHeight = -10000000
		mgr.Keeper().SetMAYAName(ctx, mn)
	}
	before := rawMAYANameSnapshotV135(c, ctx, mgr)
	migrateStoreV135(ctx, mgr)
	after := rawMAYANameSnapshotV135(c, ctx, mgr)
	c.Assert(len(after), Equals, len(before))
	for key, value := range before {
		c.Assert(bytes.Equal(after[key], value), Equals, true)
	}
	migrateStoreV135(ctx, mgr)
}

func (s *MAYANameGraphV135Suite) TestVirtualRootWorkBoundary(c *C) {
	names := map[string]MAYAName{}
	root := graphNameV135("root")
	// Five intermediate nodes, each with five leaves. Twenty leaves have three
	// terminal edges, five have two: 5 + 25 + 20*3 + 5*2 = 100 expansions.
	for i := 0; i < 5; i++ {
		parent := graphNameV135(fmt.Sprintf("p%d", i))
		root.Subaffiliates = append(root.Subaffiliates, types.MAYANameSubaffiliate{Name: parent.Name, Bps: cosmos.NewUint(100)})
		for j := 0; j < 5; j++ {
			leaf := graphNameV135(fmt.Sprintf("l%d_%d", i, j), "addr1", "addr2")
			if i < 4 {
				leaf.Subaffiliates = append(leaf.Subaffiliates, types.MAYANameSubaffiliate{Name: "addr3", Bps: cosmos.NewUint(100)})
			}
			parent.Subaffiliates = append(parent.Subaffiliates, types.MAYANameSubaffiliate{Name: leaf.Name, Bps: cosmos.NewUint(100)})
			names[leaf.Name] = leaf
		}
		names[parent.Name] = parent
	}
	names[root.Name] = root
	load := func(name string) (MAYAName, bool, error) { mn, ok := names[name]; return mn, ok, nil }
	_, err := walkMAYANameGraphV135(root, load)
	c.Assert(err, IsNil)
	_, err = walkMAYANameGraphV135(graphNameV135("", "root"), load)
	c.Assert(err, ErrorMatches, "MAYAName graph exceeds 100 expanded edges at .* -> .*")

	// The virtual root must not charge another affiliate's budget. The first
	// affiliate's valid 100-edge graph cannot suppress a healthy memo sibling.
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	for _, mn := range names {
		mgr.Keeper().SetMAYAName(ctx, mn)
	}
	// Root-only aliases use the 2% default; give the first bounded subtree a
	// smaller share so the independent healthy sibling receives a nonzero fee.
	root = graphNameV135("root", "p0", "p1", "p2", "p3", "p4")
	for i := range root.Subaffiliates {
		root.Subaffiliates[i].Bps = cosmos.NewUint(10)
	}
	mgr.Keeper().SetMAYAName(ctx, root)
	healthy := graphNameV135("healthy")
	mgr.Keeper().SetMAYAName(ctx, healthy)
	shares, _ := calculateNestedAffiliateSharesV135(ctx, mgr, graphNameV135("", "root", "healthy"), cosmos.NewUint(10000000), cosmos.NewUint(200))
	healthyAmount := cosmos.ZeroUint()
	for _, share := range shares {
		if share.mayaname.Name == "healthy" {
			healthyAmount = healthyAmount.Add(share.amount)
		}
	}
	c.Assert(healthyAmount.GT(cosmos.ZeroUint()), Equals, true)
}

func (s *MAYANameGraphV135Suite) TestExpansionBudgetDoesNotStarveHealthySibling(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	// A wide repeated DAG below X exceeds 100 expanded edges. H is a healthy
	// direct sibling and must still be included at its full 50% share.
	owner := graphNameV135("owner", "x0", "healthy")
	owner.Subaffiliates[0].Bps = cosmos.NewUint(5000)
	owner.Subaffiliates[1].Bps = cosmos.NewUint(5000)
	mgr.Keeper().SetMAYAName(ctx, owner)
	for level := 0; level < 5; level++ {
		name := fmt.Sprintf("x%d", level)
		next := fmt.Sprintf("x%d", level+1)
		mn := graphNameV135(name, next, next, next, next, next)
		for i := range mn.Subaffiliates {
			mn.Subaffiliates[i].Bps = cosmos.NewUint(1000)
		}
		mgr.Keeper().SetMAYAName(ctx, mn)
	}
	mgr.Keeper().SetMAYAName(ctx, graphNameV135("x5"))
	mgr.Keeper().SetMAYAName(ctx, graphNameV135("healthy"))

	graph, _, load := newMAYANamePayoutGraphV135(ctx, mgr, owner)
	reads := 0
	countedLoad := func(name string) (MAYAName, bool, error) {
		reads++
		return load(name)
	}
	pruneUnsafeMAYANameBranchV135(graph[owner.Name], graph, countedLoad)
	c.Assert(reads, Equals, mayaNameMaxWorkV135)

	shares, _ := calculateNestedAffiliateSharesV135(ctx, mgr, owner, cosmos.NewUint(10_000_000), cosmos.NewUint(10_000))
	healthyAmount := cosmos.ZeroUint()
	healthyIndex := -1
	for i, share := range shares {
		if share.mayaname.Name == "healthy" {
			healthyAmount = healthyAmount.Add(share.amount)
			if healthyIndex < 0 {
				healthyIndex = i
			}
		}
	}
	c.Assert(healthyAmount.String(), Equals, "5000000")
	c.Assert(healthyIndex, Not(Equals), -1)
	// Shares under X are emitted before X itself; H stays after the first
	// branch regardless of how much expansion its descendants requested.
	c.Assert(healthyIndex, Equals, len(shares)-1)
	c.Assert(shares[healthyIndex].mayaname.Name, Equals, "healthy")
}

func (s *MAYANameGraphV135Suite) TestVirtualRootCachesExternalAffiliateLookup(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	addr := GetRandomBaseAddress()
	name := strings.ToLower(addr.String())
	countingKeeper := &countingMAYANameExistsKeeperV135{Keeper: mgr.Keeper(), calls: make(map[string]int)}
	mgr.K = countingKeeper
	shares, _ := calculateNestedAffiliateSharesV135(ctx, mgr, graphNameV135("", name), cosmos.NewUint(1_000_000), cosmos.NewUint(1000))
	c.Assert(len(shares), Equals, 1)
	c.Assert(countingKeeper.calls[name], Equals, 1)
}

func (s *MAYANameGraphV135Suite) TestPayoutPreservesLegacyFanoutWithinWorkLimit(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	legacy := graphNameV135("legacy")
	for i := 0; i < 7; i++ {
		name := fmt.Sprintf("legacy%d", i)
		legacy.Subaffiliates = append(legacy.Subaffiliates, types.MAYANameSubaffiliate{Name: name, Bps: cosmos.NewUint(1000)})
		mgr.Keeper().SetMAYAName(ctx, graphNameV135(name))
	}
	mgr.Keeper().SetMAYAName(ctx, legacy)
	shares, _ := calculateNestedAffiliateSharesV135(ctx, mgr, legacy, cosmos.NewUint(10_000_000), cosmos.NewUint(10_000))
	paid := make(map[string]bool)
	for _, share := range shares {
		paid[share.mayaname.Name] = true
	}
	c.Assert(len(paid), Equals, 7)
	for i := 0; i < 7; i++ {
		c.Assert(paid[fmt.Sprintf("legacy%d", i)], Equals, true)
	}
}

func (s *MAYANameGraphV135Suite) TestLegacyFanoutAboveWorkCapIsExplicitlyTruncated(c *C) {
	legacy := graphNameV135("legacy")
	for i := 0; i <= mayaNameMaxWorkV135; i++ {
		legacy.Subaffiliates = append(legacy.Subaffiliates, types.MAYANameSubaffiliate{Name: fmt.Sprintf("child%d", i), Bps: cosmos.NewUint(1)})
	}
	bounded, truncated := boundedPayoutMAYANameV135(legacy)
	c.Assert(truncated, Equals, true)
	c.Assert(len(bounded.Subaffiliates), Equals, mayaNameMaxWorkV135)
	c.Assert(bounded.Subaffiliates[0].Name, Equals, "child0")
	c.Assert(bounded.Subaffiliates[mayaNameMaxWorkV135-1].Name, Equals, fmt.Sprintf("child%d", mayaNameMaxWorkV135-1))
	// The payout loader logs this cap. Only legacy records above 100 direct
	// entries can lose the stored suffix; records with 6..100 retain all entries.
}

func (s *MAYANameGraphV135Suite) TestManageMAYANameDispatchUsesV135OnlyAfterFork(c *C) {
	owner := GetRandomBech32Addr()
	msg := NewMsgManageMAYAName("owner", common.EmptyChain, common.NoAddress,
		common.NewCoin(common.BaseAsset(), cosmos.ZeroUint()), 0, common.EmptyAsset,
		EmptyBps, []cosmos.Uint{cosmos.ZeroUint()}, []string{"owner"}, owner, owner)
	c.Assert(validateManageMAYANameBasicVersioned(msg, semver.MustParse("1.134.0")), NotNil)
	c.Assert(validateManageMAYANameBasicVersioned(msg, semver.MustParse("1.135.0")), IsNil)
}

func (s *MAYANameGraphV135Suite) TestSharedDescendantPayoutIsIndependentOfMemoOrder(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	// A -> X -> A and B -> X -> A -> X have distinct cycle-closing edges.
	// Pruning A's payout must not mutate the X copy used by B's payout.
	a := graphNameV135("a", "x")
	b := graphNameV135("b", "x")
	x := graphNameV135("x", "a")
	for _, mn := range []MAYAName{a, b, x} {
		mgr.Keeper().SetMAYAName(ctx, mn)
	}
	collect := func(affiliates ...string) map[string]string {
		root := graphNameV135("")
		for _, name := range affiliates {
			root.Subaffiliates = append(root.Subaffiliates, types.MAYANameSubaffiliate{Name: name, Bps: cosmos.NewUint(100)})
		}
		shares, _ := calculateNestedAffiliateSharesV135(ctx, mgr, root, cosmos.NewUint(10000000), cosmos.NewUint(200))
		result := make(map[string]cosmos.Uint)
		for _, share := range shares {
			key := share.mayaname.Name + "/" + share.parent
			amount, ok := result[key]
			if !ok {
				amount = cosmos.ZeroUint()
			}
			result[key] = amount.Add(share.amount)
		}
		values := make(map[string]string, len(result))
		for key, value := range result {
			values[key] = value.String()
		}
		return values
	}
	forward := collect("a", "b")
	reverse := collect("b", "a")
	c.Assert(forward, DeepEquals, reverse)
	c.Assert(forward["a/x"] == "", Equals, false, Commentf("B's nested A payout was lost: %#v", forward))
	storedX, err := mgr.Keeper().GetMAYAName(ctx, "x")
	c.Assert(err, IsNil)
	c.Assert(storedX.Subaffiliates[0].Name, Equals, "a")
}

func (s *MAYANameGraphV135Suite) TestStatelessDeletionVersionBoundary(c *C) {
	owner := GetRandomBech32Addr()
	msg := NewMsgManageMAYAName("owner", common.EmptyChain, common.NoAddress, common.NewCoin(common.BaseAsset(), cosmos.ZeroUint()), 0, common.EmptyAsset, EmptyBps, []cosmos.Uint{cosmos.ZeroUint()}, []string{"owner"}, owner, owner)
	c.Assert(msg.ValidateBasicV112(semver.MustParse("1.134.0")), NotNil)
	c.Assert(msg.ValidateBasicV135(semver.MustParse("1.135.0")), IsNil)
	msg.SubaffiliateBps[0] = cosmos.NewUint(100)
	msg.SubaffiliateName[0] = "OWNER"
	c.Assert(msg.ValidateBasicV112(semver.MustParse("1.134.0")), IsNil)
	c.Assert(msg.ValidateBasicV135(semver.MustParse("1.135.0")), ErrorMatches, ".*subaffiliate MAYAName must be different.*")
}
