//go:build !testnet && !stagenet && !regtest && !mocknet
// +build !testnet,!stagenet,!regtest,!mocknet

package mayachain

import (
	"encoding/json"
	"os"

	abci "github.com/tendermint/tendermint/abci/types"

	"github.com/blang/semver"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"

	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type StoreV134Suite struct{}

var _ = Suite(&StoreV134Suite{})

// seedV134RetiringVault stores a RetiringVault with the mainnet pubkey and DASH ledger, plus
// an unrelated coin that must survive the migration untouched.
func seedV134RetiringVault(c *C, ctx cosmos.Context, mgr *Mgrs, pubKey string, dash uint64) Vault {
	pk, err := common.NewPubKey(pubKey)
	c.Assert(err, IsNil)
	v := NewVault(17904023, RetiringVault, AsgardVault, pk, []string{common.DASHChain.String(), common.BTCChain.String()}, nil)
	v.Coins = common.NewCoins(
		common.NewCoin(common.DASHAsset, cosmos.NewUint(dash)),
		common.NewCoin(common.BTCAsset, cosmos.NewUint(12345)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)
	return v
}

// TestMigrateStoreV134MainnetVaults runs the real mainnet v134 entrypoint against the two
// pinned RetiringVaults and checks each ledger lands exactly on its spendable UTXO.
func (s *StoreV134Suite) TestMigrateStoreV134MainnetVaults(c *C) {
	ctx, mgr := setupManagerForTest(c)

	spendable := map[string]uint64{
		"mayapub1addwnpepqdr9vcuywmd0vz3j0h4envk9gzxpuhheqg3j98pdjldxtt0mwj8vzh5837n": 3925454,
		"mayapub1addwnpepqwlh5jreyq9ycrl22k5yrhevnt2ezwcctxxtq546kkcpjdct97e7qsxperv": 5889694,
	}
	c.Assert(v134RetiringVaultDASHDust, HasLen, 2)
	vaults := map[string]Vault{}
	for _, d := range v134RetiringVaultDASHDust {
		c.Assert(d.ExpectedBefore-d.Dust, Equals, spendable[d.PubKey])
		c.Assert(d.Dust%1010, Equals, uint64(0)) // a whole number of 1,010-duff dust credits
		vaults[d.PubKey] = seedV134RetiringVault(c, ctx, mgr, d.PubKey, d.ExpectedBefore)
	}

	migrateStoreV134(ctx, mgr)

	for pk, v := range vaults {
		got, err := mgr.Keeper().GetVault(ctx, v.PubKey)
		c.Assert(err, IsNil)
		c.Assert(got.GetCoin(common.DASHAsset).Amount.Uint64(), Equals, spendable[pk])
		c.Assert(got.GetCoin(common.BTCAsset).Amount.Uint64(), Equals, uint64(12345))
		c.Assert(got.Status, Equals, RetiringVault)
	}
}

// TestMigrateStoreV134AfterExtraInbound checks a retiring vault that received an above-dust
// inbound before the upgrade is still corrected (ledger minus spendable is still the dust), so
// a single inbound can't block the fix, while a vault that is no longer retiring is skipped.
func (s *StoreV134Suite) TestMigrateStoreV134AfterExtraInbound(c *C) {
	ctx, mgr := setupManagerForTest(c)

	first, second := v134RetiringVaultDASHDust[0], v134RetiringVaultDASHDust[1]
	const inbound = 25000000 // 0.25 DASH credited after the pin
	moved := seedV134RetiringVault(c, ctx, mgr, first.PubKey, first.ExpectedBefore+inbound)
	gone := seedV134RetiringVault(c, ctx, mgr, second.PubKey, second.ExpectedBefore)
	gone.UpdateStatus(InactiveVault, 18630000)
	c.Assert(mgr.Keeper().SetVault(ctx, gone), IsNil)

	c.Assert(migrateStoreV134DeductUnspendableDASHDust(ctx, mgr, v134RetiringVaultDASHDust), Equals, 1)

	got, err := mgr.Keeper().GetVault(ctx, moved.PubKey)
	c.Assert(err, IsNil)
	c.Assert(got.GetCoin(common.DASHAsset).Amount.Uint64(), Equals, first.ExpectedBefore-first.Dust+inbound)
	got, err = mgr.Keeper().GetVault(ctx, gone.PubKey)
	c.Assert(err, IsNil)
	c.Assert(got.GetCoin(common.DASHAsset).Amount.Uint64(), Equals, second.ExpectedBefore)
}

// TestStoreMgrRunsV134Once checks the store version gate: the migration (whose deductions are
// amount-only) runs exactly once through StoreMgr.Iterator and never again afterwards.
func (s *StoreV134Suite) TestStoreMgrRunsV134Once(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	c.Assert(mgr.GetVersion().Minor >= 134, Equals, true)
	for _, d := range v134RetiringVaultDASHDust {
		seedV134RetiringVault(c, ctx, mgr, d.PubKey, d.ExpectedBefore)
	}
	for _, d := range v134ActiveVaultDASHDust {
		pk, err := common.NewPubKey(d.PubKey)
		c.Assert(err, IsNil)
		v := NewVault(17904023, ActiveVault, AsgardVault, pk, []string{common.DASHChain.String()}, nil)
		v.Coins = common.NewCoins(common.NewCoin(common.DASHAsset, cosmos.NewUint(1000000000)))
		c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)
	}
	dashOf := func(pubKey string) uint64 {
		pk, _ := common.NewPubKey(pubKey)
		got, err := mgr.Keeper().GetVault(ctx, pk)
		c.Assert(err, IsNil)
		return got.GetCoin(common.DASHAsset).Amount.Uint64()
	}
	check := func() {
		for _, d := range v134RetiringVaultDASHDust {
			c.Assert(dashOf(d.PubKey), Equals, d.ExpectedBefore-d.Dust)
		}
		for _, d := range v134ActiveVaultDASHDust {
			c.Assert(dashOf(d.PubKey), Equals, 1000000000-d.Dust)
		}
	}

	mgr.Keeper().SetStoreVersion(ctx, 133)
	smgr := newStoreMgr(mgr)
	c.Assert(smgr.Iterator(ctx), IsNil)
	c.Assert(mgr.Keeper().GetStoreVersion(ctx) >= 134, Equals, true)
	check()

	// Later blocks call Iterator again; the store version gate keeps v134 from re-running.
	c.Assert(smgr.Iterator(ctx), IsNil)
	c.Assert(smgr.Iterator(ctx), IsNil)
	check()
}

// TestMigrateStoreV134NoVaults checks the migration is a safe no-op when the vaults are gone
// (e.g. churn already finished another way).
func (s *StoreV134Suite) TestMigrateStoreV134NoVaults(c *C) {
	ctx, mgr := setupManagerForTest(c)
	c.Assert(migrateStoreV134DeductUnspendableDASHDust(ctx, mgr, v134RetiringVaultDASHDust), Equals, 0)
	migrateStoreV134(ctx, mgr)
}

// TestStoreMgrDispatchesV134 checks the store manager routes version 134 to the mainnet
// correction and advances the store version.
func (s *StoreV134Suite) TestStoreMgrDispatchesV134(c *C) {
	ctx, mgr := setupManagerForTest(c)
	vaults := map[string]Vault{}
	for _, d := range v134RetiringVaultDASHDust {
		vaults[d.PubKey] = seedV134RetiringVault(c, ctx, mgr, d.PubKey, d.ExpectedBefore)
	}

	c.Assert(newStoreMgr(mgr).migrate(ctx, 134), IsNil)
	c.Assert(mgr.Keeper().GetStoreVersion(ctx), Equals, int64(134))

	for _, d := range v134RetiringVaultDASHDust {
		got, err := mgr.Keeper().GetVault(ctx, vaults[d.PubKey].PubKey)
		c.Assert(err, IsNil)
		c.Assert(got.GetCoin(common.DASHAsset).Amount.Uint64(), Equals, d.ExpectedBefore-d.Dust)
	}
}

// TestMigrateStoreV134MainnetActiveVaults runs the real mainnet entrypoint against the two
// pinned ActiveVaults (balances as observed on 2026-10-01) and checks the credited dust is
// removed, other coins and status untouched.
func (s *StoreV134Suite) TestMigrateStoreV134MainnetActiveVaults(c *C) {
	ctx, mgr := setupManagerForTest(c)

	ledgers := map[string]uint64{
		"mayapub1addwnpepqdgafgd6gv8x09m9vu6fvqzkj0e0v2wj64ezs7vm5p2w5tmf0t0hvpljmch": 32098360864,
		"mayapub1addwnpepq24t2hk53nz9k5rkcs0vaqn5crc08rmznlpmgvsx670wxdd7htw8225yt4w": 215095447691,
	}
	spendable := map[string]uint64{
		"mayapub1addwnpepqdgafgd6gv8x09m9vu6fvqzkj0e0v2wj64ezs7vm5p2w5tmf0t0hvpljmch": 32098357834,
		"mayapub1addwnpepq24t2hk53nz9k5rkcs0vaqn5crc08rmznlpmgvsx670wxdd7htw8225yt4w": 215095443651,
	}
	c.Assert(v134ActiveVaultDASHDust, HasLen, 2)
	vaults := map[string]Vault{}
	for _, d := range v134ActiveVaultDASHDust {
		c.Assert(d.Dust%1010, Equals, uint64(0))
		c.Assert(ledgers[d.PubKey]-d.Dust, Equals, spendable[d.PubKey])
		pk, err := common.NewPubKey(d.PubKey)
		c.Assert(err, IsNil)
		v := NewVault(17904023, ActiveVault, AsgardVault, pk, []string{common.DASHChain.String(), common.BTCChain.String()}, nil)
		v.Coins = common.NewCoins(
			common.NewCoin(common.DASHAsset, cosmos.NewUint(ledgers[d.PubKey])),
			common.NewCoin(common.BTCAsset, cosmos.NewUint(12345)),
		)
		c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)
		vaults[d.PubKey] = v
	}

	migrateStoreV134(ctx, mgr)

	for pk, v := range vaults {
		got, err := mgr.Keeper().GetVault(ctx, v.PubKey)
		c.Assert(err, IsNil)
		c.Assert(got.GetCoin(common.DASHAsset).Amount.Uint64(), Equals, spendable[pk])
		c.Assert(got.GetCoin(common.BTCAsset).Amount.Uint64(), Equals, uint64(12345))
		c.Assert(got.Status, Equals, ActiveVault)
	}
}

// TestMigrateStoreV134OnMainnetSnapshot replays the fix on a snapshot of the real mainnet vaults:
// all four Asgard vaults with every coin, membership, status_since and pending heights, the real
// DASH pool, FundMigrationInterval / ChurnMigrateRounds mimirs and DASH network fee. It runs the
// mainnet migrateStoreV134 and then the real migrateFunds at the next migration round, and checks
// the MIGRATEs now sweep exactly the spendable DASH UTXO of each retiring vault (the on-chain
// UTXO sets were verified against our dashd with scantxoutset).
func (s *StoreV134Suite) TestMigrateStoreV134OnMainnetSnapshot(c *C) {
	ctx, mgr := setupManagerForTest(c)
	fx := readV134MainnetFixture(c)
	c.Assert(fx.Vaults, HasLen, 4)

	// Spendable on-chain DASH per vault (non-dust UTXOs, dashd scantxoutset at DASH height 2,548,062).
	spendable := map[string]uint64{
		"mayapub1addwnpepqdr9vcuywmd0vz3j0h4envk9gzxpuhheqg3j98pdjldxtt0mwj8vzh5837n": 3925454,
		"mayapub1addwnpepqwlh5jreyq9ycrl22k5yrhevnt2ezwcctxxtq546kkcpjdct97e7qsxperv": 5889694,
		"mayapub1addwnpepqdgafgd6gv8x09m9vu6fvqzkj0e0v2wj64ezs7vm5p2w5tmf0t0hvpljmch": 32098357834,
		"mayapub1addwnpepq24t2hk53nz9k5rkcs0vaqn5crc08rmznlpmgvsx670wxdd7htw8225yt4w": 215095443651,
	}
	statuses := map[string]VaultStatus{"ActiveVault": ActiveVault, "RetiringVault": RetiringVault}
	before := map[string]common.Coins{}
	var retiring []common.PubKey
	for _, fv := range fx.Vaults {
		pk, loopErr := common.NewPubKey(fv.PubKey)
		c.Assert(loopErr, IsNil)
		st, ok := statuses[fv.Status]
		c.Assert(ok, Equals, true)
		v := NewVault(fv.BlockHeight, st, AsgardVault, pk, fv.Chains, nil)
		v.StatusSince = fv.StatusSince
		if fv.PubKeyEddsa != "" {
			v.PubKeyEddsa, loopErr = common.NewPubKey(fv.PubKeyEddsa)
			c.Assert(loopErr, IsNil)
		}
		v.Membership = fv.Membership
		v.PendingTxBlockHeights = fv.PendingTxBlockHeights
		v.Coins = common.NewCoins(fv.Coins...)
		c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)
		before[fv.PubKey] = v.Coins
		if st == RetiringVault {
			retiring = append(retiring, pk)
		}
		// The snapshot ledger minus the spendable UTXOs is exactly the pinned dust.
		ledger := v.GetCoin(common.DASHAsset).Amount.Uint64()
		c.Assert(ledger > spendable[fv.PubKey], Equals, true)
		c.Assert((ledger-spendable[fv.PubKey])%1010, Equals, uint64(0))
	}
	c.Assert(retiring, HasLen, 2)

	pool := NewPool()
	pool.Asset = common.DASHAsset
	pool.BalanceCacao = cosmos.NewUintFromString(fx.DashPool.BalanceCacao)
	pool.BalanceAsset = cosmos.NewUintFromString(fx.DashPool.BalanceAsset)
	pool.LPUnits = cosmos.NewUintFromString(fx.DashPool.LPUnits)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)
	c.Assert(mgr.Keeper().SaveNetworkFee(ctx, common.DASHChain,
		NewNetworkFee(common.DASHChain, fx.DashNetworkFee.TransactionSize, fx.DashNetworkFee.TransactionFeeRate)), IsNil)
	for k, v := range fx.Mimir {
		mgr.Keeper().SetMimir(ctx, k, v)
	}

	// The stale MIGRATEs queued on mainnet, built from the inflated ledger (amount + MaxGas == ledger).
	c.Assert(fx.QueueOutbound, HasLen, 2)
	for _, q := range fx.QueueOutbound {
		pk, loopErr := common.NewPubKey(q.VaultPubKey)
		c.Assert(loopErr, IsNil)
		chain, loopErr := common.NewChain(q.Chain)
		c.Assert(loopErr, IsNil)
		toi := TxOutItem{
			Chain: chain, ToAddress: common.Address(q.ToAddress), VaultPubKey: pk, Coin: q.Coin,
			Memo: q.Memo, MaxGas: q.MaxGas, GasRate: q.GasRate, InHash: common.BlankTxID,
		}
		c.Assert(mgr.Keeper().AppendTxOut(ctx, q.Height, toi), IsNil)
		v, loopErr := mgr.Keeper().GetVault(ctx, pk)
		c.Assert(loopErr, IsNil)
		c.Assert(q.Coin.Amount.Add(q.MaxGas[0].Amount).Equal(v.GetCoin(common.DASHAsset).Amount), Equals, true)
	}

	ctx = ctx.WithBlockHeight(fx.Height)
	migrateStoreV134(ctx, mgr)

	// The stale MIGRATEs are gone and the retiring vaults no longer report pending heights.
	staleOut, err := mgr.Keeper().GetTxOut(ctx, fx.QueueOutbound[0].Height)
	c.Assert(err, IsNil)
	for _, it := range staleOut.TxArray {
		c.Assert(it.Chain.Equals(common.DASHChain), Equals, false, Commentf("stale DASH migrate left: %s", it.Memo))
	}
	for _, pk := range retiring {
		v, loopErr := mgr.Keeper().GetVault(ctx, pk)
		c.Assert(loopErr, IsNil)
		c.Assert(v.PendingTxBlockHeights, HasLen, 0)
	}

	for _, fv := range fx.Vaults {
		pk, _ := common.NewPubKey(fv.PubKey)
		got, loopErr := mgr.Keeper().GetVault(ctx, pk)
		c.Assert(loopErr, IsNil)
		c.Assert(got.GetCoin(common.DASHAsset).Amount.Uint64(), Equals, spendable[fv.PubKey], Commentf(fv.PubKey))
		// Every other coin is untouched.
		for _, coin := range before[fv.PubKey] {
			if coin.Asset.Equals(common.DASHAsset) {
				continue
			}
			c.Assert(got.GetCoin(coin.Asset).Amount.Equal(coin.Amount), Equals, true, Commentf("%s %s", fv.PubKey, coin.Asset))
		}
		c.Assert(got.Status.String(), Equals, fv.Status)
	}
	gotPool, err := mgr.Keeper().GetPool(ctx, common.DASHAsset)
	c.Assert(err, IsNil)
	c.Assert(gotPool.BalanceAsset.Equal(pool.BalanceAsset), Equals, true) // pool untouched

	// The very next migration round ((h - status_since) % interval == 0) issues the corrected
	// MIGRATEs; no need to wait for the old pending heights to age out.
	interval := fx.Mimir["FUNDMIGRATIONINTERVAL"]
	h := fx.Height + 1
	for (h-fx.Vaults[0].StatusSince)%interval != 0 {
		h++
	}
	ctx = ctx.WithBlockHeight(h)
	networkMgr := newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr.migrateFunds(ctx, mgr), IsNil)

	items, err := mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	found := 0
	for _, it := range items {
		if !it.Chain.Equals(common.DASHChain) {
			continue
		}
		for _, pk := range retiring {
			if it.VaultPubKey.Equals(pk) {
				found++
				c.Assert(it.Memo, Equals, NewMigrateMemo(h).String())
				c.Assert(it.MaxGas, HasLen, 1)
				// Same MaxGas mainnet puts on its DASH MIGRATEs today (the stale items carry 5412).
				c.Assert(it.MaxGas[0].Amount.Equal(fx.QueueOutbound[0].MaxGas[0].Amount), Equals, true)
				c.Assert(it.Coin.Amount.Add(it.MaxGas[0].Amount).Uint64(), Equals, spendable[pk.String()], Commentf(pk.String()))
			}
		}
	}
	c.Assert(found, Equals, 2)
}

// v134MainnetSlashOutliers are the mainnet node accounts carrying slash points accrued while
// churn was stuck (slash_points at block 18644436), plus one typical node.
var v134MainnetSlashOutliers = map[string]int64{
	"maya1348p2nd9jl7agz8ut34xk2qz2k8cklyfp7p6r7": 156686,
	"maya166nf6nnpdf9pv7mks84jf58tdt073k2vqc273c": 149669,
	"maya1dqfzymet7hfme503dntvc32yd4gqk8thcwk2f3": 139121,
	"maya1rzr9m407svj4jmc6rsxzsg75cx7gm3lsyyttyj": 106175,
	"maya14a7yecung52fk8dxh2a7ag6pztca6pmkd9yp7k": 26445,
	"maya1zu0tkazx675jzvsdwu9ttzcgrum2n4twfajujq": 26442,
	"maya122w0nuvckgwq2ngw57xn82w8ygl3nn0xy6wu7n": 620,
}

func seedV134SlashedNodes(c *C, ctx cosmos.Context, mgr *Mgrs) {
	for addr, pts := range v134MainnetSlashOutliers {
		acc, err := cosmos.AccAddressFromBech32(addr)
		c.Assert(err, IsNil)
		na := GetRandomValidatorNode(NodeActive)
		na.NodeAddress = acc
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, na), IsNil)
		mgr.Keeper().SetNodeAccountSlashPoints(ctx, acc, pts)
	}
}

func v134SlashPointsOf(c *C, ctx cosmos.Context, mgr *Mgrs, addr string) int64 {
	acc, err := cosmos.AccAddressFromBech32(addr)
	c.Assert(err, IsNil)
	pts, err := mgr.Keeper().GetNodeAccountSlashPoints(ctx, acc)
	c.Assert(err, IsNil)
	return pts
}

// TestMigrateStoreV134ResetsNodeSlashPoints runs the real mainnet v134 entrypoint and checks every
// node, including the stuck-churn outliers, ends with zero slash points.
func (s *StoreV134Suite) TestMigrateStoreV134ResetsNodeSlashPoints(c *C) {
	ctx, mgr := setupManagerForTest(c)
	seedV134SlashedNodes(c, ctx, mgr)

	migrateStoreV134(ctx, mgr)

	for addr := range v134MainnetSlashOutliers {
		c.Assert(v134SlashPointsOf(c, ctx, mgr, addr), Equals, int64(0), Commentf("%s", addr))
	}
}

// TestStoreMgrResetsSlashPointsOnce checks the reset runs once through StoreMgr.Iterator: slash
// points accrued after the upgrade are kept on later blocks.
func (s *StoreV134Suite) TestStoreMgrResetsSlashPointsOnce(c *C) {
	ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
	seedV134SlashedNodes(c, ctx, mgr)

	mgr.Keeper().SetStoreVersion(ctx, 133)
	smgr := newStoreMgr(mgr)
	c.Assert(smgr.Iterator(ctx), IsNil)
	for addr := range v134MainnetSlashOutliers {
		c.Assert(v134SlashPointsOf(c, ctx, mgr, addr), Equals, int64(0), Commentf("%s", addr))
	}

	// a node is slashed again after the upgrade; later blocks must not wipe it
	acc, err := cosmos.AccAddressFromBech32("maya1348p2nd9jl7agz8ut34xk2qz2k8cklyfp7p6r7")
	c.Assert(err, IsNil)
	c.Assert(mgr.Keeper().IncNodeAccountSlashPoints(ctx, acc, 3), IsNil)
	c.Assert(smgr.Iterator(ctx), IsNil)
	c.Assert(v134SlashPointsOf(c, ctx, mgr, acc.String()), Equals, int64(3))
}

var thorIncidentVersion = semver.MustParse("1.136.0")

// heldTHORRefunds returns the two unpaid refunds whose signing the migration
// retired: one action marked BlankTxID, no out-tx.
func heldTHORRefunds(c *C, ctx cosmos.Context, mgr *Mgrs) ObservedTxVoters {
	var held ObservedTxVoters
	for _, r := range thorIncidentRows {
		if !r.first.IsEmpty() {
			continue
		}
		v, err := mgr.Keeper().GetObservedTxInVoter(ctx, r.in)
		c.Assert(err, IsNil)
		if len(v.Actions) == 1 && len(v.OutTxs) == 0 && v.Actions[0].OutHash.Equals(common.BlankTxID) && r.matches(v.Actions[0]) {
			held = append(held, v)
		}
	}
	return held
}

// thorIncidentFixture holds mainnet store records at MAYA 19309104 (THOR
// wallets at 28701453): the original and replacement signing slots, the
// inbound and outbound voters, observed links, vaults and RUNE pool.
type thorIncidentFixture struct {
	Height              int64                    `json:"height"`
	TxOuts              []TxOut                  `json:"tx_outs"`
	ObservedTxInVoters  []ObservedTxVoter        `json:"observed_tx_in_voters"`
	ObservedTxOutVoters []ObservedTxVoter        `json:"observed_tx_out_voters"`
	ObservedLinks       map[string][]common.TxID `json:"observed_links"`
	Vaults              []Vault                  `json:"vaults"`
	Pools               []Pool                   `json:"pools"`
}

func loadTHORIncident(c *C) (cosmos.Context, *Mgrs) {
	ctx, mgr := setupManagerForTestVersion(c, thorIncidentVersion)
	ctx = ctx.WithBlockHeight(19309105)
	raw, err := os.ReadFile("testdata/thor-reconciliation-19309104.json")
	c.Assert(err, IsNil)
	var fx thorIncidentFixture
	c.Assert(json.Unmarshal(raw, &fx), IsNil)
	k := mgr.Keeper()
	for i := range fx.TxOuts {
		c.Assert(k.SetTxOut(ctx, &fx.TxOuts[i]), IsNil)
	}
	for _, v := range fx.ObservedTxInVoters {
		k.SetObservedTxInVoter(ctx, v)
	}
	for _, v := range fx.ObservedTxOutVoters {
		k.SetObservedTxOutVoter(ctx, v)
	}
	for in, outs := range fx.ObservedLinks {
		for _, out := range outs {
			k.SetObservedLink(ctx, common.TxID(in), out)
		}
	}
	for _, v := range fx.Vaults {
		c.Assert(k.SetVault(ctx, v), IsNil)
	}
	for _, p := range fx.Pools {
		c.Assert(k.SetPool(ctx, p), IsNil)
	}
	k.SetStoreVersion(ctx, 135)
	FundModule(c, ctx, mgr.Keeper(), ReserveName, 100*common.One)
	return ctx, mgr
}

func (s *StoreV134Suite) TestV136THORActivation(c *C) {
	ctx, mgr := loadTHORIncident(c)
	k := mgr.Keeper()
	// Move one unpaid-on-MAYA (paid on THOR) refund out of the historical
	// window to another vault, as a coalesced retry in a future slot.
	old, err := k.GetTxOut(ctx, 19308876)
	c.Assert(err, IsNil)
	item := old.TxArray[0]
	old.TxArray[0].OutHash = common.BlankTxID
	c.Assert(k.SetTxOut(ctx, old), IsNil)
	future := ctx.BlockHeight() + 3
	item.VaultPubKey = thorVault8zt8
	c.Assert(k.AppendTxOut(ctx, future, item), IsNil)
	k.SetMimir(ctx, "RescheduleCoalesceBlocks", 5)
	k.SetUnrescheduledOutbound(ctx, future, 0, item)
	unrelated, err := k.GetTxOut(ctx, 19309098)
	c.Assert(err, IsNil)
	neighboring, err := k.GetTxOut(ctx, 19309010)
	c.Assert(err, IsNil)
	getBook := func(key common.PubKey) uint64 {
		v, e := k.GetVault(ctx, key)
		c.Assert(e, IsNil)
		return v.GetCoin(common.RUNEAsset).Amount.Uint64()
	}
	balance := func(key common.PubKey, wallet uint64) bool {
		v, e := k.GetVault(ctx, key)
		c.Assert(e, IsNil)
		return NewSolvencyHandler(mgr).insolvencyCheckV79(ctx, v, common.NewCoins(common.NewCoin(common.RUNEAsset, cosmos.NewUint(wallet))), common.THORChain)
	}
	k.SetMimir(ctx, "PermittedSolvencyGap", 100)
	c.Assert(balance(thorVault3tcm, 26411963982817), Equals, true)
	pool, err := k.GetPool(ctx, common.RUNEAsset)
	c.Assert(err, IsNil)
	net := newNetworkMgrVCUR(k, mgr.TxOutStore(), mgr.EventMgr())
	netBalance := func() int64 {
		a, e := net.calculateNetworkSolvency(ctx, mgr)
		c.Assert(e, IsNil)
		for _, x := range a {
			if x.Asset.Equals(common.RUNEAsset) {
				return x.Amount.Int64()
			}
		}
		c.Fatal("missing RUNE pool")
		return 0
	}
	before := netBalance()
	sm := newStoreMgr(mgr)
	mgr.currentVersion = semver.MustParse("1.135.4")
	c.Assert(sm.Iterator(ctx), IsNil)
	c.Assert(getBook(thorVault3tcm), Equals, uint64(30355977428504))
	mgr.currentVersion = thorIncidentVersion
	c.Assert(sm.Iterator(ctx), IsNil)
	c.Assert(k.GetStoreVersion(ctx), Equals, int64(136))
	gasEvents, reconciliations := 0, 0
	outbounds := map[string]bool{}
	for _, ev := range ctx.EventManager().Events() {
		switch ev.Type {
		case types.GasEventType:
			gasEvents++
		case "thor_rune_reconciliation":
			reconciliations++
			c.Assert(ev.Attributes, HasLen, 3)
			c.Assert(string(ev.Attributes[0].Value), Equals, "1988787002151")
		case types.OutboundEventType:
			for _, a := range ev.Attributes {
				if string(a.Key) == "in_tx_id" {
					outbounds[string(a.Value)] = true
				}
			}
		}
	}
	c.Assert(gasEvents, Equals, 1)
	c.Assert(reconciliations, Equals, 1)
	// One outbound event per settled refund, none for the seven duplicates.
	c.Assert(outbounds, HasLen, 8)
	for _, r := range thorIncidentRows {
		c.Assert(outbounds[r.in.String()], Equals, !r.first.IsEmpty() && r.second.IsEmpty())
	}
	c.Assert(getBook(thorVault3tcm), Equals, uint64(26411909182817)) // actual wallet has an independent 0.548 RUNE surplus
	c.Assert(getBook(thorVault8zt8), Equals, uint64(10046008404846))
	c.Assert(balance(thorVault3tcm, 26411963982817), Equals, false)
	c.Assert(balance(thorVault8zt8, 10046008404846), Equals, false)
	c.Assert(k.GetUnrescheduledOutbounds(ctx), HasLen, 0)
	updated, err := k.GetPool(ctx, common.RUNEAsset)
	c.Assert(err, IsNil)
	c.Assert(pool.BalanceAsset.Sub(updated.BalanceAsset).Uint64(), Equals, uint64(30000000))
	spent, err := k.GetOutboundFeeSpentCacao(ctx, common.RUNEAsset)
	c.Assert(err, IsNil)
	gasCACAO := pool.AssetValueInRune(cosmos.NewUint(30000000))
	c.Assert(spent.Equal(gasCACAO), Equals, true)
	c.Assert(updated.BalanceCacao.Sub(pool.BalanceCacao).Equal(gasCACAO), Equals, true)
	held := heldTHORRefunds(c, ctx, mgr)
	c.Assert(held, HasLen, 2)
	c.Assert(held[0].Actions[0].Coin.Amount.Add(held[1].Actions[0].Coin.Amount).Uint64(), Equals, uint64(1517472026014))
	// The duplicate principal is lost and the eight settled retries no longer
	// reserve gas. The two held refunds left the queue, so network solvency
	// counts their principal and gas reservation as surplus.
	var heldReserve int64
	for _, v := range held {
		heldReserve += int64(v.Actions[0].Coin.Amount.Uint64())
		for _, g := range v.Actions[0].MaxGas {
			heldReserve += int64(g.Amount.Uint64())
		}
	}
	netChange := int64(-1988787002151+8*2000000) + heldReserve
	c.Assert(netBalance()-before, Equals, netChange)
	next, err := k.GetTxOut(ctx, future)
	c.Assert(err, IsNil)
	c.Assert(next.TxArray[0].OutHash, Equals, common.BlankTxID)
	after, err := k.GetTxOut(ctx, 19309098)
	c.Assert(err, IsNil)
	c.Assert(after, DeepEquals, unrelated)
	after, err = k.GetTxOut(ctx, 19309010)
	c.Assert(err, IsNil)
	c.Assert(after.TxArray[0], DeepEquals, neighboring.TxArray[0])
	for _, r := range thorIncidentRows {
		voter, e := k.GetObservedTxInVoter(ctx, r.in)
		c.Assert(e, IsNil)
		if r.first.IsEmpty() {
			c.Assert(voter.OutTxs, HasLen, 0)
			c.Assert(voter.Tx.Status, Not(Equals), types.Status_done)
			continue
		}
		c.Assert(voter.OutTxs, HasLen, 1)
		want := r.first
		if !r.second.IsEmpty() {
			want = r.second
		}
		c.Assert(voter.OutTxs[0].ID, Equals, want)
		receipt, e := k.GetObservedTxOutVoter(ctx, r.first)
		c.Assert(e, IsNil)
		c.Assert(receipt.Tx.Status, Equals, types.Status_done)
		c.Assert(receipt.Tx.Tx.ID, Equals, r.first)
		c.Assert(receipt.Tx.ObservedPubKey, Equals, r.vault)
		_, e = queryTxOutVoter(ctx, []string{r.first.String()}, abci.RequestQuery{}, mgr)
		c.Assert(e, IsNil)
		c.Assert(receipt.Txs, HasLen, 1)
		c.Assert(receipt.Txs[0].Signers, HasLen, 0)
	}
	// Late observations of a recorded transfer, even from every active node,
	// cannot settle it again: the receipt is already finalised. A different
	// hash in the same batch must still vote.
	row := thorIncidentRows[1]
	receipt, err := k.GetObservedTxOutVoter(ctx, row.first)
	c.Assert(err, IsNil)
	late := receipt.Tx
	late.Status = types.Status_incomplete
	unrelatedVote := late
	unrelatedVote.Tx.ID = GetRandomTxHash()
	h := NewObservedTxOutHandler(mgr)
	for i := 0; i < 4; i++ {
		c.Assert(k.SetNodeAccount(ctx, GetRandomValidatorNode(NodeActive)), IsNil)
	}
	nodes, err := k.ListActiveValidators(ctx)
	c.Assert(err, IsNil)
	for i, node := range nodes {
		txs := ObservedTxs{late}
		if i == 0 {
			txs = append(txs, unrelatedVote)
		}
		_, err = h.Run(ctx, NewMsgObservedTxOut(txs, node.NodeAddress))
		c.Assert(err, IsNil)
	}
	again, err := k.GetObservedTxOutVoter(ctx, row.first)
	c.Assert(err, IsNil)
	c.Assert(again.FinalisedHeight, Equals, receipt.FinalisedHeight)
	c.Assert(again.Tx, DeepEquals, receipt.Tx)
	inbound, err := k.GetObservedTxInVoter(ctx, row.in)
	c.Assert(err, IsNil)
	c.Assert(inbound.OutTxs, HasLen, 1)
	other, e := k.GetObservedTxOutVoter(ctx, unrelatedVote.Tx.ID)
	c.Assert(e, IsNil)
	c.Assert(other.Txs, HasLen, 1)
	c.Assert(sm.Iterator(ctx.WithBlockHeight(ctx.BlockHeight()+1)), IsNil)
	c.Assert(getBook(thorVault3tcm), Equals, uint64(26411909182817))
	c.Assert(netBalance()-before, Equals, netChange)
	// Reaching the retried slot's real lack-signing deadline cannot create a
	// recovery swap, even after the normal recovery policy is turned back on.
	// The A522... refund at this height was never paid and has no observation
	// link to inhibit recovery. Its retired slot is the actual protection.
	const unpaidSlot = 19308924
	retired, e := k.GetTxOut(ctx, unpaidSlot)
	c.Assert(e, IsNil)
	c.Assert(retired.TxArray[0].InHash, Equals, thorIncidentRows[0].in)
	c.Assert(retired.TxArray[0].OutHash, Equals, common.BlankTxID)
	deadline := unpaidSlot + k.GetConfigInt64(ctx, constants.SigningTransactionPeriod)
	recoveryCtx := ctx.WithBlockHeight(deadline)
	k.SetMimir(recoveryCtx, "MaxOutboundAttempts", 1)
	c.Assert(mgr.Slasher().LackSigning(recoveryCtx, mgr), IsNil)
	retry, e := k.GetTxOut(recoveryCtx, deadline)
	c.Assert(e, IsNil)
	c.Assert(retry.TxArray, HasLen, 0)
	swapIter := k.GetSwapQueueIterator(recoveryCtx)
	hasSwap := swapIter.Valid()
	swapIter.Close()
	c.Assert(hasSwap, Equals, false)
}

func (s *StoreV134Suite) TestV136THORRollback(c *C) {
	ctx, mgr := loadTHORIncident(c)
	k := mgr.Keeper()
	// A first payout acquiring observation state after the forensic snapshot
	// must not be debited speculatively. This row is last, after other writes.
	r := thorIncidentRows[len(thorIncidentRows)-1]
	out, err := k.GetObservedTxOutVoter(ctx, r.first)
	c.Assert(err, IsNil)
	beforeEvents := len(ctx.EventManager().Events())
	out.FinalisedHeight = ctx.BlockHeight() - 1
	k.SetObservedTxOutVoter(ctx, out)
	c.Assert(newStoreMgr(mgr).Iterator(ctx), ErrorMatches, ".*already has observation state")
	c.Assert(ctx.EventManager().Events(), HasLen, beforeEvents)
	c.Assert(k.GetStoreVersion(ctx), Equals, int64(135))
	v, err := k.GetVault(ctx, thorVault3tcm)
	c.Assert(err, IsNil)
	c.Assert(v.GetCoin(common.RUNEAsset).Amount.Uint64(), Equals, uint64(30355977428504))
	slot, err := k.GetTxOut(ctx, 19308876)
	c.Assert(err, IsNil)
	c.Assert(slot.TxArray[0].OutHash.IsEmpty(), Equals, true)
	c.Assert(heldTHORRefunds(c, ctx, mgr), HasLen, 0)
	out.FinalisedHeight = 0
	k.SetObservedTxOutVoter(ctx, out)
	c.Assert(newStoreMgr(mgr).Iterator(ctx), IsNil)
}

// Before activation any single active node can vote below quorum: a real first
// payout (paid once or paid twice), or a made-up transfer whose memo names an
// unpaid refund. Each vote writes a voter entry and an observed link. None of
// them may stop the upgrade or change what is debited.
func (s *StoreV134Suite) TestV136THORSubQuorumVotes(c *C) {
	ctx, mgr := loadTHORIncident(c)
	k := mgr.Keeper()
	mgr.currentVersion = semver.MustParse("1.135.4")
	var nodes []NodeAccount
	for i := 0; i < 10; i++ {
		n := GetRandomValidatorNode(NodeActive)
		c.Assert(k.SetNodeAccount(ctx, n), IsNil)
		nodes = append(nodes, n)
	}
	vote := func(r thorIncidentRow, id common.TxID, vault common.PubKey, amount uint64, node NodeAccount) {
		from, err := vault.GetAddress(common.THORChain)
		c.Assert(err, IsNil)
		tx := common.NewTx(id, from, r.to,
			common.NewCoins(common.NewCoin(common.RUNEAsset, cosmos.NewUint(amount))),
			common.Gas{common.NewCoin(common.RUNEAsset, cosmos.NewUint(thorIncidentGas))}, r.memo())
		obs := NewObservedTx(tx, 28700000, vault, 28700000)
		_, err = NewObservedTxOutHandler(mgr).Run(ctx, NewMsgObservedTxOut(ObservedTxs{obs}, node.NodeAddress))
		c.Assert(err, IsNil)
		voter, err := k.GetObservedTxOutVoter(ctx, id)
		c.Assert(err, IsNil)
		c.Assert(voter.Txs, HasLen, 1)
		c.Assert(voter.FinalisedHeight, Equals, int64(0))
	}
	unpaid, paidOnce, paidTwice := thorIncidentRows[0], thorIncidentRows[1], thorIncidentRows[10]
	c.Assert(unpaid.first.IsEmpty(), Equals, true)
	c.Assert(paidOnce.first.IsEmpty(), Equals, false)
	c.Assert(paidOnce.second.IsEmpty(), Equals, true)
	c.Assert(paidTwice.second.IsEmpty(), Equals, false)
	vote(paidOnce, paidOnce.first, paidOnce.vault, paidOnce.amount, nodes[0])
	vote(paidTwice, paidTwice.first, paidTwice.vault, paidTwice.amount, nodes[1])
	made := GetRandomTxHash()
	vote(unpaid, made, thorVault3tcm, 1, nodes[2])
	c.Assert(k.GetObservedLink(ctx, paidOnce.in), DeepEquals, []common.TxID{paidOnce.first})
	c.Assert(k.GetObservedLink(ctx, paidTwice.in), HasLen, 2)
	c.Assert(k.GetObservedLink(ctx, unpaid.in), DeepEquals, []common.TxID{made})

	mgr.currentVersion = thorIncidentVersion
	c.Assert(newStoreMgr(mgr).Iterator(ctx), IsNil)
	c.Assert(k.GetStoreVersion(ctx), Equals, int64(136))
	for key, want := range map[common.PubKey]uint64{thorVault3tcm: 26411909182817, thorVault8zt8: 10046008404846} {
		v, err := k.GetVault(ctx, key)
		c.Assert(err, IsNil)
		c.Assert(v.GetCoin(common.RUNEAsset).Amount.Uint64(), Equals, want)
	}
	// The attested receipt replaces the earlier vote.
	for _, r := range []thorIncidentRow{paidOnce, paidTwice} {
		receipt, err := k.GetObservedTxOutVoter(ctx, r.first)
		c.Assert(err, IsNil)
		c.Assert(receipt.Tx.Status, Equals, types.Status_done)
		c.Assert(receipt.Tx.Tx.Coins.GetCoin(common.RUNEAsset).Amount.Uint64(), Equals, r.amount)
		c.Assert(receipt.Txs, HasLen, 1)
		c.Assert(receipt.Txs[0].Signers, HasLen, 0)
	}
	v, err := k.GetObservedTxInVoter(ctx, paidOnce.in)
	c.Assert(err, IsNil)
	c.Assert(v.OutTxs, HasLen, 1)
	c.Assert(v.OutTxs[0].ID, Equals, paidOnce.first)
	v, err = k.GetObservedTxInVoter(ctx, paidTwice.in)
	c.Assert(err, IsNil)
	c.Assert(v.OutTxs, HasLen, 1)
	c.Assert(v.OutTxs[0].ID, Equals, paidTwice.second)
	held := heldTHORRefunds(c, ctx, mgr)
	c.Assert(held, HasLen, 2)
	c.Assert(held[0].Actions[0].Coin.Amount.Add(held[1].Actions[0].Coin.Amount).Uint64(), Equals, uint64(1517472026014))
}

// The Bifrost containment reporter (!906) produced these payloads using Collect on the same three
// wallets, with the pre-activation and corrected MAYA books respectively.
func (s *StoreV134Suite) TestV136THORReporterQuorum(c *C) {
	b, err := os.ReadFile("testdata/thor-solvency-28701453.json")
	c.Assert(err, IsNil)
	var reports map[string][]ExInfo
	c.Assert(json.Unmarshal(b, &reports), IsNil)
	for _, ver := range []string{"1.135.4", "1.136.0"} {
		c.Assert(reports[ver], HasLen, 3)
		ctx, mgr := loadTHORIncident(c)
		mgr.currentVersion = semver.MustParse(ver)
		c.Assert(newStoreMgr(mgr).Iterator(ctx), IsNil)
		k := mgr.Keeper()
		k.SetMimir(ctx, "PermittedSolvencyGap", 100)
		var nodes []NodeAccount
		for i := 0; i < 53; i++ {
			n := GetRandomValidatorNode(NodeActive)
			c.Assert(k.SetNodeAccount(ctx, n), IsNil)
			nodes = append(nodes, n)
		}
		h := NewExInfoHandler(mgr)
		for _, report := range reports[ver] {
			k.SetMimir(ctx, "SolvencyHaltTHORChain", 10)
			for i := 0; i < 36; i++ {
				msg, e := NewMsgExInfo(report, nodes[i].NodeAddress)
				c.Assert(e, IsNil)
				_, e = h.Run(ctx, msg)
				c.Assert(e, IsNil)
				halt, e := k.GetMimir(ctx, "SolvencyHaltTHORChain")
				c.Assert(e, IsNil)
				want := int64(10)
				if i == 35 {
					want = 0
				}
				c.Assert(halt, Equals, want)
			}
		}
	}
}
