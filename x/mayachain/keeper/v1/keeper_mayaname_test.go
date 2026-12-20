package keeperv1

import (
	"github.com/blang/semver"
	"google.golang.org/protobuf/encoding/protowire"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	. "gopkg.in/check.v1"
)

type KeeperMAYANameSuite struct{}

var _ = Suite(&KeeperMAYANameSuite{})

func (s *KeeperMAYANameSuite) TestMAYAName(c *C) {
	ctx, k := setupKeeperForTest(c)
	var err error
	ref := "helloworld"

	ok := k.MAYANameExists(ctx, ref)
	c.Assert(ok, Equals, false)

	thorAddr := GetRandomBaseAddress()
	bnbAddr := GetRandomBNBAddress()
	name := NewMAYAName(ref, 50, []MAYANameAlias{{Chain: common.BASEChain, Address: thorAddr}, {Chain: common.BNBChain, Address: bnbAddr}}, common.EmptyAsset, nil, cosmos.NewUint(2000), []MAYANameSubaffiliate{{Name: "alfa", Bps: cosmos.NewUint(100)}, {Name: "beta", Bps: cosmos.NewUint(200)}})
	k.SetMAYAName(ctx, name)

	ok = k.MAYANameExists(ctx, ref)
	c.Assert(ok, Equals, true)
	ok = k.MAYANameExists(ctx, "bogus")
	c.Assert(ok, Equals, false)

	name, err = k.GetMAYAName(ctx, ref)
	c.Assert(err, IsNil)
	c.Assert(name.GetAlias(common.BASEChain).Equals(thorAddr), Equals, true)
	c.Assert(name.GetAlias(common.BNBChain).Equals(bnbAddr), Equals, true)

	c.Assert(name.GetAffiliateBps().Equal(cosmos.NewUint(2000)), Equals, true)
	c.Assert(name.GetSubaffiliates(), NotNil)
	c.Assert(name.GetSubaffiliates(), HasLen, 2)
	c.Assert(name.GetSubaffiliates()[0].GetName(), Equals, "alfa")
	c.Assert(name.GetSubaffiliates()[1].GetName(), Equals, "beta")
}

func (s *KeeperMAYANameSuite) TestAffiliateCollectorsByName(c *C) {
	ctx, k := setupKeeperForTest(c)
	owner := GetRandomBech32Addr()

	collector, err := k.GetAffiliateCollector(ctx, "FEW")
	c.Assert(err, IsNil)
	c.Assert(collector.Name, Equals, "few")
	c.Assert(collector.OwnerAddress.Empty(), Equals, true)
	c.Assert(collector.CacaoAmount.IsZero(), Equals, true)

	k.SetAffiliateCollector(ctx, AffiliateFeeCollector{Name: "FEW", OwnerAddress: owner, CacaoAmount: cosmos.NewUint(100)})
	k.SetAffiliateCollector(ctx, AffiliateFeeCollector{Name: "tan", CacaoAmount: cosmos.NewUint(200)})

	collector, err = k.GetAffiliateCollector(ctx, "fEw")
	c.Assert(err, IsNil)
	c.Assert(collector.Name, Equals, "few")
	c.Assert(collector.OwnerAddress.Empty(), Equals, true)
	c.Assert(collector.CacaoAmount.Equal(cosmos.NewUint(100)), Equals, true)
	collector.CacaoAmount = collector.CacaoAmount.AddUint64(25)
	k.SetAffiliateCollector(ctx, collector)

	collector, err = k.GetAffiliateCollector(ctx, "TAN")
	c.Assert(err, IsNil)
	c.Assert(collector.Name, Equals, "tan")
	c.Assert(collector.CacaoAmount.Equal(cosmos.NewUint(200)), Equals, true)

	collectors, err := k.GetAffiliateCollectors(ctx)
	c.Assert(err, IsNil)
	c.Assert(collectors, HasLen, 2)
	c.Assert(collectors[0].Name, Equals, "few")
	c.Assert(collectors[0].CacaoAmount.Equal(cosmos.NewUint(125)), Equals, true)
	c.Assert(collectors[1].Name, Equals, "tan")

	// Exported records retain the name needed to rebuild their storage key.
	for _, original := range collectors {
		encoded, marshalErr := k.Cdc().Marshal(&original)
		c.Assert(marshalErr, IsNil)
		var restored AffiliateFeeCollector
		c.Assert(k.Cdc().Unmarshal(encoded, &restored), IsNil)
		c.Assert(restored.Name, Equals, original.Name)
		c.Assert(restored.CacaoAmount.Equal(original.CacaoAmount), Equals, true)
		k.SetAffiliateCollector(ctx, restored)
	}
	collectors, err = k.GetAffiliateCollectors(ctx)
	c.Assert(err, IsNil)
	c.Assert(collectors, HasLen, 2)
}

func (s *KeeperMAYANameSuite) TestAffiliateCollectorNamespaceIsolation(c *C) {
	ctx, k := setupKeeperForTest(c)
	owner := GetRandomBech32Addr()
	// Seed the retired wire format. Named access cannot expose or mutate it.
	oldValue := protowire.AppendTag(nil, 1, protowire.BytesType)
	oldValue = protowire.AppendBytes(oldValue, owner)
	oldValue = protowire.AppendTag(oldValue, 2, protowire.BytesType)
	oldValue = protowire.AppendString(oldValue, "987654")
	oldKey := []byte(k.GetKey(ctx, prefixLegacyAffiliateCollector, owner.String()))
	store := ctx.KVStore(k.storeKey)
	store.Set(oldKey, oldValue)

	for _, name := range []string{"few", owner.String()} {
		collector, err := k.GetAffiliateCollector(ctx, name)
		c.Assert(err, IsNil)
		c.Check(collector.Name, Equals, name)
		c.Check(collector.CacaoAmount.IsZero(), Equals, true)
	}
	iterator := k.GetAffiliateCollectorIterator(ctx)
	c.Check(iterator.Valid(), Equals, false)
	iterator.Close()

	k.SetAffiliateCollector(ctx, AffiliateFeeCollector{Name: "FEW", CacaoAmount: cosmos.NewUint(100)})
	k.SetAffiliateCollector(ctx, AffiliateFeeCollector{Name: owner.String(), CacaoAmount: cosmos.NewUint(200)})
	named, err := k.GetAffiliateCollectors(ctx)
	c.Assert(err, IsNil)
	c.Check(named, HasLen, 2)
	legacyCollectors, err := k.GetLegacyAffiliateCollectors(ctx)
	c.Assert(err, IsNil)
	c.Check(legacyCollectors, HasLen, 1)
	c.Check(legacyCollectors[0].OwnerAddress.Equals(owner), Equals, true)
	c.Check(legacyCollectors[0].CacaoAmount.Equal(cosmos.NewUint(987654)), Equals, true)
	c.Check(store.Get(oldKey), DeepEquals, oldValue)

	// The legacy accessor still supports pre-upgrade code. Migration deletes
	// only its owner entry, leaving even an identically spelled name intact.
	legacy, err := k.GetLegacyAffiliateCollector(ctx, owner)
	c.Assert(err, IsNil)
	c.Assert(legacy.CacaoAmount.Equal(cosmos.NewUint(987654)), Equals, true)
	k.SetLegacyAffiliateCollector(ctx, legacy)
	c.Check(store.Get(oldKey), DeepEquals, oldValue)
	iterator = k.GetLegacyAffiliateCollectorIterator(ctx)
	c.Assert(iterator.Valid(), Equals, true)
	c.Check(iterator.Key(), DeepEquals, oldKey)
	iterator.Close()
	k.DeleteLegacyAffiliateCollector(ctx, owner)
	c.Check(store.Has(oldKey), Equals, false)
	all, err := k.GetAffiliateCollectors(ctx)
	c.Assert(err, IsNil)
	c.Check(all, DeepEquals, named)
	legacyCollectors, err = k.GetLegacyAffiliateCollectors(ctx)
	c.Assert(err, IsNil)
	c.Check(legacyCollectors, HasLen, 0)
}

func (s *KeeperMAYANameSuite) TestAffiliateCollectorRejectsMalformedState(c *C) {
	ctx, k := setupKeeperForTest(c)
	_, err := k.GetAffiliateCollector(ctx, "")
	c.Assert(err, NotNil)
	store := ctx.KVStore(k.storeKey)
	key := []byte(k.GetKey(ctx, prefixAffiliateCollector, "few"))
	for _, collector := range []AffiliateFeeCollector{
		{Name: "tan", CacaoAmount: cosmos.NewUint(100)},
		{Name: "FEW", CacaoAmount: cosmos.NewUint(100)},
		{CacaoAmount: cosmos.NewUint(100)},
		{Name: "few", OwnerAddress: GetRandomBech32Addr(), CacaoAmount: cosmos.NewUint(100)},
	} {
		store.Set(key, k.Cdc().MustMarshal(&collector))
		_, err = k.GetAffiliateCollectors(ctx)
		c.Assert(err, NotNil)
		_, err = k.GetAffiliateCollector(ctx, "few")
		c.Assert(err, NotNil)
	}
	// The legacy SDK decodes a negative Uint without rejecting it.
	badAmount := protowire.AppendTag(nil, 2, protowire.BytesType)
	badAmount = protowire.AppendString(badAmount, "-1")
	badAmount = protowire.AppendTag(badAmount, 3, protowire.BytesType)
	badAmount = protowire.AppendString(badAmount, "few")
	store.Set(key, badAmount)
	_, err = k.GetAffiliateCollectors(ctx)
	c.Assert(err, NotNil)
	_, err = k.GetAffiliateCollector(ctx, "few")
	c.Assert(err, NotNil)
	// Missing amounts must not be confused with the zero default for an absent
	// collector; arithmetic on the legacy SDK's nil Uint would panic.
	missingAmount := protowire.AppendTag(nil, 3, protowire.BytesType)
	missingAmount = protowire.AppendString(missingAmount, "few")
	store.Set(key, missingAmount)
	_, err = k.GetAffiliateCollector(ctx, "few")
	c.Assert(err, NotNil)
}

func (s *KeeperMAYANameSuite) TestMAYANameRecordRetainsExpiredOwner(c *C) {
	ctx, k := setupKeeperForTest(c)
	k.SetMimir(ctx, "MAYANameGracePeriodBlocks", 5)
	owner := GetRandomBech32Addr()
	name := MAYAName{Name: "few", Owner: owner, ExpireBlockHeight: ctx.BlockHeight() - 6}
	k.SetMAYAName(ctx, name)
	active, err := k.GetMAYAName(ctx, "few")
	c.Assert(err, IsNil)
	c.Assert(active.Owner.Empty(), Equals, true)
	stored, err := k.GetMAYANameRecord(ctx, "FEW")
	c.Assert(err, IsNil)
	c.Assert(stored, DeepEquals, name)
	missing, err := k.GetMAYANameRecord(ctx, "missing")
	c.Assert(err, IsNil)
	c.Assert(missing, DeepEquals, MAYAName{Name: "missing"})
}

func (s *KeeperMAYANameSuite) TestAffiliateCollectorReadVersionBoundary(c *C) {
	for _, version := range []string{"1.118.0", "1.134.9", "1.135.0", "1.136.0"} {
		ctx, k := setupKeeperForTest(c)
		k.SetVersion(semver.MustParse(version))
		owner := GetRandomBech32Addr()
		legacy := NewAffiliateFeeCollector(owner, cosmos.NewUint(42))
		k.SetLegacyAffiliateCollector(ctx, legacy)
		named := AffiliateFeeCollector{Name: "few", CacaoAmount: cosmos.NewUint(84)}
		k.WithVersion(semver.MustParse("1.135.0")).SetAffiliateCollector(ctx, named)

		for _, name := range []string{"FEW", "missing", owner.String()} {
			collector, err := k.GetAffiliateCollector(ctx, name)
			if k.GetVersion().LT(semver.MustParse("1.135.0")) {
				// Reject both existing and absent named keys before the upgrade;
				// an owner-shaped name must not fall back to the legacy ledger.
				c.Assert(err, ErrorMatches, "unsupported version for named affiliate collectors: "+version)
				c.Check(collector, DeepEquals, AffiliateFeeCollector{})
				continue
			}
			c.Assert(err, IsNil)
			if name == "FEW" {
				c.Check(collector, DeepEquals, named)
			} else {
				c.Check(collector, DeepEquals, AffiliateFeeCollector{Name: name, CacaoAmount: cosmos.ZeroUint()})
			}
		}

		storedLegacy, err := k.GetLegacyAffiliateCollector(ctx, owner)
		c.Assert(err, IsNil)
		c.Check(storedLegacy, DeepEquals, legacy)
		storedNamed, err := k.WithVersion(semver.MustParse("1.135.0")).GetAffiliateCollector(ctx, "few")
		c.Assert(err, IsNil)
		c.Check(storedNamed, DeepEquals, named)
	}
}

func (s *KeeperMAYANameSuite) TestAffiliateCollectorWriteVersionBoundary(c *C) {
	for _, version := range []string{"1.118.0", "1.134.9", "1.135.0"} {
		ctx, k := setupKeeperForTest(c)
		k.SetVersion(semver.MustParse(version))
		owner := GetRandomBech32Addr()
		legacy := NewAffiliateFeeCollector(owner, cosmos.NewUint(42))
		k.SetLegacyAffiliateCollector(ctx, legacy)
		named := AffiliateFeeCollector{Name: "FEW", OwnerAddress: owner, CacaoAmount: cosmos.NewUint(84)}
		k.WithVersion(semver.MustParse("1.135.0")).SetAffiliateCollector(ctx, named)

		if version == "1.135.0" {
			named.CacaoAmount = cosmos.NewUint(85)
			k.SetAffiliateCollector(ctx, named)
		} else {
			legacy.CacaoAmount = cosmos.NewUint(43)
			k.SetAffiliateCollector(ctx, legacy)
		}
		storedLegacy, err := k.GetLegacyAffiliateCollector(ctx, owner)
		c.Assert(err, IsNil)
		c.Check(storedLegacy, DeepEquals, legacy)
		storedNamed, err := k.WithVersion(semver.MustParse("1.135.0")).GetAffiliateCollector(ctx, "few")
		c.Assert(err, IsNil)
		c.Check(storedNamed.Name, Equals, "few")
		c.Check(storedNamed.OwnerAddress.Empty(), Equals, true)
		c.Check(storedNamed.CacaoAmount.Equal(named.CacaoAmount), Equals, true)
	}
}

func (s *KeeperMAYANameSuite) TestLegacyAffiliateCollectorReadVersionBoundary(c *C) {
	for _, version := range []string{"1.134.9", "1.135.0"} {
		for _, scenario := range []string{"missing amount", "negative amount", "key mismatch"} {
			ctx, k := setupKeeperForTest(c)
			k.SetVersion(semver.MustParse(version))
			owner := GetRandomBech32Addr()
			storedOwner := owner
			if scenario == "key mismatch" {
				storedOwner = GetRandomBech32Addr()
			}
			value := protowire.AppendTag(nil, 1, protowire.BytesType)
			value = protowire.AppendBytes(value, storedOwner)
			if scenario != "missing amount" {
				amount := "100"
				if scenario == "negative amount" {
					amount = "-1"
				}
				value = protowire.AppendTag(value, 2, protowire.BytesType)
				value = protowire.AppendString(value, amount)
			}
			key := []byte(k.GetKey(ctx, prefixLegacyAffiliateCollector, owner.String()))
			ctx.KVStore(k.storeKey).Set(key, value)
			collectors, err := k.GetLegacyAffiliateCollectors(ctx)
			if version == "1.134.9" {
				// The original reader only unmarshaled records; it did not validate them.
				c.Assert(err, IsNil, Commentf("%s", scenario))
				c.Assert(collectors, HasLen, 1)
			} else {
				c.Assert(err, NotNil, Commentf("%s", scenario))
			}
			c.Assert(ctx.KVStore(k.storeKey).Get(key), DeepEquals, value)
		}
	}
}
