package mayachain

import (
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type ZecVaultWriteDownSuite struct{}

var _ = Suite(&ZecVaultWriteDownSuite{})

func zecWriteDownVault(c *C, ctx cosmos.Context, mgr *Mgrs, zec uint64) Vault {
	vault := GetRandomVault()
	vault.AddFunds(common.NewCoins(
		common.NewCoin(common.ZECAsset, cosmos.NewUint(zec)),
		common.NewCoin(common.BTCAsset, cosmos.NewUint(123)),
	))
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)
	return vault
}

func zecWriteDownRecord(c *C, ctx cosmos.Context, mgr *Mgrs, vault Vault) (uint64, uint64) {
	stored, err := mgr.Keeper().GetVault(ctx, vault.PubKey)
	c.Assert(err, IsNil)
	return stored.GetCoin(common.ZECAsset).Amount.Uint64(), stored.GetCoin(common.BTCAsset).Amount.Uint64()
}

func zecWriteDownEvents(ctx cosmos.Context) int {
	return zecWriteDownEventsOfType(ctx, "zec_vault_record_writedown")
}

func zecWriteDownEventsOfType(ctx cosmos.Context, eventType string) int {
	count := 0
	for _, event := range ctx.EventManager().Events() {
		if event.Type == eventType {
			count++
		}
	}
	return count
}

func (s *ZecVaultWriteDownSuite) TestWritesNothingForInactiveOrBusyVault(c *C) {
	for _, tc := range []struct {
		name   string
		mutate func(ctx cosmos.Context, v *Vault)
	}{
		{"retiring", func(_ cosmos.Context, v *Vault) { v.Status = RetiringVault }},
		{"pending outbound", func(ctx cosmos.Context, v *Vault) { v.PendingTxBlockHeights = []int64{ctx.BlockHeight()} }},
	} {
		ctx, mgr := setupManagerForTest(c)
		v1 := zecWriteDownVault(c, ctx, mgr, 1_000)
		v2 := zecWriteDownVault(c, ctx, mgr, 2_000)
		tc.mutate(ctx, &v2)
		c.Assert(mgr.Keeper().SetVault(ctx, v2), IsNil)

		writeDownZecVaultRecords(ctx, mgr, []zecVaultWriteDown{
			{pubKey: v1.PubKey.String(), expected: 1_000, target: 900},
			{pubKey: v2.PubKey.String(), expected: 2_000, target: 1_900},
		}, "test")
		zec, _ := zecWriteDownRecord(c, ctx, mgr, v1)
		c.Assert(zec, Equals, uint64(1_000), Commentf(tc.name))
		zec, _ = zecWriteDownRecord(c, ctx, mgr, v2)
		c.Assert(zec, Equals, uint64(2_000), Commentf(tc.name))
		c.Assert(zecWriteDownEvents(ctx), Equals, 0, Commentf(tc.name))
		c.Assert(zecWriteDownEventsOfType(ctx, "zec_vault_record_writedown_skipped"), Equals, 1, Commentf(tc.name))
	}
}

func (s *ZecVaultWriteDownSuite) TestWritesDownMatchingRecordsOnce(c *C) {
	ctx, mgr := setupManagerForTest(c)
	v1 := zecWriteDownVault(c, ctx, mgr, 117_826_301_446)
	v2 := zecWriteDownVault(c, ctx, mgr, 89_776_299_216)
	writeDowns := []zecVaultWriteDown{
		{pubKey: v1.PubKey.String(), expected: 117_826_301_446, target: 109_668_503_542},
		{pubKey: v2.PubKey.String(), expected: 89_776_299_216, target: 89_776_039_216},
	}

	writeDownZecVaultRecords(ctx, mgr, writeDowns, "test")
	zec, btc := zecWriteDownRecord(c, ctx, mgr, v1)
	c.Assert(zec, Equals, uint64(109_668_503_542))
	c.Assert(btc, Equals, uint64(123))
	zec, btc = zecWriteDownRecord(c, ctx, mgr, v2)
	c.Assert(zec, Equals, uint64(89_776_039_216))
	c.Assert(btc, Equals, uint64(123))
	c.Assert(zecWriteDownEvents(ctx), Equals, 2)

	// A replay finds the records already at target, so it writes nothing.
	writeDownZecVaultRecords(ctx, mgr, writeDowns, "test")
	zec, _ = zecWriteDownRecord(c, ctx, mgr, v1)
	c.Assert(zec, Equals, uint64(109_668_503_542))
	zec, _ = zecWriteDownRecord(c, ctx, mgr, v2)
	c.Assert(zec, Equals, uint64(89_776_039_216))
	c.Assert(zecWriteDownEvents(ctx), Equals, 2)
}

func (s *ZecVaultWriteDownSuite) TestWritesNothingWhenAnyRecordDiffers(c *C) {
	ctx, mgr := setupManagerForTest(c)
	v1 := zecWriteDownVault(c, ctx, mgr, 117_826_301_446)
	// A deposit observed after the halt changed the second record.
	v2 := zecWriteDownVault(c, ctx, mgr, 89_781_819_216)
	writeDowns := []zecVaultWriteDown{
		{pubKey: v1.PubKey.String(), expected: 117_826_301_446, target: 109_668_503_542},
		{pubKey: v2.PubKey.String(), expected: 89_776_299_216, target: 89_776_039_216},
	}

	writeDownZecVaultRecords(ctx, mgr, writeDowns, "test")
	zec, _ := zecWriteDownRecord(c, ctx, mgr, v1)
	c.Assert(zec, Equals, uint64(117_826_301_446))
	zec, _ = zecWriteDownRecord(c, ctx, mgr, v2)
	c.Assert(zec, Equals, uint64(89_781_819_216))
	c.Assert(zecWriteDownEvents(ctx), Equals, 0)
}

func (s *ZecVaultWriteDownSuite) TestWritesNothingForMissingVaultOrBadTarget(c *C) {
	ctx, mgr := setupManagerForTest(c)
	v1 := zecWriteDownVault(c, ctx, mgr, 1_000)

	missing := []zecVaultWriteDown{
		{pubKey: v1.PubKey.String(), expected: 1_000, target: 900},
		{pubKey: GetRandomPubKey().String(), expected: 1_000, target: 900},
	}
	writeDownZecVaultRecords(ctx, mgr, missing, "test")
	zec, _ := zecWriteDownRecord(c, ctx, mgr, v1)
	c.Assert(zec, Equals, uint64(1_000))

	// A target above the record would raise it; refuse.
	raise := []zecVaultWriteDown{{pubKey: v1.PubKey.String(), expected: 1_000, target: 1_100}}
	writeDownZecVaultRecords(ctx, mgr, raise, "test")
	zec, _ = zecWriteDownRecord(c, ctx, mgr, v1)
	c.Assert(zec, Equals, uint64(1_000))

	invalid := []zecVaultWriteDown{{pubKey: "not-a-pubkey", expected: 1_000, target: 900}}
	writeDownZecVaultRecords(ctx, mgr, invalid, "test")
	zec, _ = zecWriteDownRecord(c, ctx, mgr, v1)
	c.Assert(zec, Equals, uint64(1_000))
	c.Assert(zecWriteDownEvents(ctx), Equals, 0)
}
