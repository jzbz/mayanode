package mayachain

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"strings"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	"github.com/tendermint/tendermint/libs/log"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type StoreManagerTestSuite struct{}

var _ = Suite(&StoreManagerTestSuite{})

func (s *StoreManagerTestSuite) TestRefundLPSlashesMigrationStorev111(c *C) {
	ctx, mgr := setupManagerForTest(c)
	SetupConfigForTest()

	// Use pool status: https://stagenet.mayanode.mayachain.info/mayachain/pool/btc.btc?height=1705338
	btcPool := NewPool()
	btcPool.Asset = common.BTCAsset
	btcPool.BalanceAsset = cosmos.NewUint(163549)
	btcPool.BalanceCacao = cosmos.NewUint(109413402535576)
	btcPool.LPUnits = cosmos.NewUint(101211742002894)
	btcPool.Status = PoolAvailable
	btcPool.Decimals = 8
	btcPool.SynthUnits = cosmos.ZeroUint()
	btcPool.PendingInboundAsset = cosmos.ZeroUint()
	btcPool.PendingInboundCacao = cosmos.ZeroUint()
	c.Assert(mgr.K.SetPool(ctx, btcPool), IsNil)

	lp1Address := GetRandomBaseAddress()
	lp2Address := GetRandomBaseAddress()
	lp3Address := GetRandomBaseAddress()
	lp4Address := GetRandomBaseAddress()
	lp5Address := GetRandomBaseAddress()
	lp6Address := GetRandomBaseAddress()
	lp7Address := GetRandomBaseAddress()
	lp8Address := GetRandomBaseAddress()
	nodeAddress := GetRandomBech32Addr()
	btcAddress := GetRandomBTCAddress()
	reserveLPAddress := GetRandomBaseAddress()

	// Use lps: https://stagenet.mayanode.mayachain.info/mayachain/pool/btc.btc/liquidity_providers?height=1705338
	liquidityProviders := LiquidityProviders{
		{
			Asset:        common.BTCAsset,
			CacaoAddress: lp1Address,
			Units:        cosmos.NewUint(6249321602997),
			BondedNodes: []types.LPBondedNode{
				{
					NodeAddress: nodeAddress,
					Units:       cosmos.NewUint(6249321602997),
				},
			},
		},
		{
			Asset:        common.BTCAsset,
			CacaoAddress: reserveLPAddress,
			Units:        cosmos.NewUint(57501356794006),
		},
		{
			Asset:        common.BTCAsset,
			CacaoAddress: lp2Address,
			Units:        cosmos.ZeroUint(),
		},
		{
			Asset:        common.BTCAsset,
			CacaoAddress: lp3Address,
			Units:        cosmos.ZeroUint(),
		},
		{
			Asset:        common.BTCAsset,
			CacaoAddress: lp4Address,
			Units:        cosmos.ZeroUint(),
		},
		{
			Asset:        common.BTCAsset,
			CacaoAddress: lp5Address,
			Units:        cosmos.ZeroUint(),
		},
		{
			Asset:        common.BTCAsset,
			CacaoAddress: lp6Address,
			Units:        cosmos.NewUint(6249321602997),
			BondedNodes: []types.LPBondedNode{
				{
					NodeAddress: nodeAddress,
					Units:       cosmos.NewUint(6249321602997),
				},
			},
		},
		{
			Asset:             common.BTCAsset,
			CacaoAddress:      lp7Address,
			AssetAddress:      btcAddress,
			Units:             cosmos.NewUint(30211742002886),
			CacaoDepositValue: cosmos.NewUint(21848545684804),
			AssetDepositValue: cosmos.NewUint(54496),
		},
		{
			Asset:        common.BTCAsset,
			CacaoAddress: lp8Address,
			Units:        cosmos.ZeroUint(),
		},
	}
	mgr.K.SetLiquidityProviders(ctx, liquidityProviders)

	liquidityProvidersSlash := []LiquidityProvidersSlash{
		{
			Asset:             common.BTCAsset,
			BondAddressString: nodeAddress.String(),
			LPAddressString:   lp2Address.String(),
			LPUnits:           cosmos.NewUint(5679541434897),
		},
		{
			Asset:             common.BTCAsset,
			BondAddressString: nodeAddress.String(),
			LPAddressString:   lp3Address.String(),
			LPUnits:           cosmos.NewUint(5679541434897),
		},
		{
			Asset:             common.BTCAsset,
			BondAddressString: nodeAddress.String(),
			LPAddressString:   lp4Address.String(),
			LPUnits:           cosmos.NewUint(5679541434897),
		},
		{
			Asset:             common.BTCAsset,
			BondAddressString: nodeAddress.String(),
			LPAddressString:   lp5Address.String(),
			LPUnits:           cosmos.NewUint(5679541434897),
		},
		{
			Asset:             common.BTCAsset,
			BondAddressString: nodeAddress.String(),
			LPAddressString:   lp8Address.String(),
			LPUnits:           cosmos.NewUint(5679541434897),
		},
	}

	c.Assert(refundLPSlashes(ctx, mgr, liquidityProvidersSlash, reserveLPAddress.String()), IsNil)

	// Check new units and bonded nodes
	// verify with https://stagenet.mayanode.mayachain.info/mayachain/pool/btc.btc/liquidity_providers?height=1705337
	lp2, err := mgr.K.GetLiquidityProvider(ctx, common.BTCAsset, lp2Address)
	c.Assert(err, IsNil)
	c.Assert(lp2.Units.Equal(cosmos.NewUint(5679541434897)), Equals, true)
	c.Assert(lp2.BondedNodes[0].NodeAddress.String(), Equals, nodeAddress.String())
	c.Assert(lp2.BondedNodes[0].Units.Equal(cosmos.NewUint(5679541434897)), Equals, true)

	lp3, err := mgr.K.GetLiquidityProvider(ctx, common.BTCAsset, lp3Address)
	c.Assert(err, IsNil)
	c.Assert(lp3.Units.Equal(cosmos.NewUint(5679541434897)), Equals, true)
	c.Assert(lp3.BondedNodes[0].NodeAddress.String(), Equals, nodeAddress.String())
	c.Assert(lp3.BondedNodes[0].Units.Equal(cosmos.NewUint(5679541434897)), Equals, true)

	lp4, err := mgr.K.GetLiquidityProvider(ctx, common.BTCAsset, lp3Address)
	c.Assert(err, IsNil)
	c.Assert(lp4.Units.Equal(cosmos.NewUint(5679541434897)), Equals, true)
	c.Assert(lp4.BondedNodes[0].NodeAddress.String(), Equals, nodeAddress.String())
	c.Assert(lp4.BondedNodes[0].Units.Equal(cosmos.NewUint(5679541434897)), Equals, true)

	lp5, err := mgr.K.GetLiquidityProvider(ctx, common.BTCAsset, lp5Address)
	c.Assert(err, IsNil)
	c.Assert(lp5.Units.Equal(cosmos.NewUint(5679541434897)), Equals, true)
	c.Assert(lp5.BondedNodes[0].NodeAddress.String(), Equals, nodeAddress.String())
	c.Assert(lp5.BondedNodes[0].Units.Equal(cosmos.NewUint(5679541434897)), Equals, true)

	lp8, err := mgr.K.GetLiquidityProvider(ctx, common.BTCAsset, lp8Address)
	c.Assert(err, IsNil)
	c.Assert(lp8.Units.Equal(cosmos.NewUint(5679541434897)), Equals, true)
	c.Assert(lp8.BondedNodes[0].NodeAddress.String(), Equals, nodeAddress.String())
	c.Assert(lp8.BondedNodes[0].Units.Equal(cosmos.NewUint(5679541434897)), Equals, true)

	reserveLP, err := mgr.K.GetLiquidityProvider(ctx, common.BTCAsset, reserveLPAddress)
	c.Assert(err, IsNil)
	c.Assert(reserveLP.Units.Equal(cosmos.NewUint(29103649619521)), Equals, true)
}

// Check that the hashing behaves as expected.
func (s *StoreManagerTestSuite) TestDropQueuedOutbounds(c *C) {
	ctx, mgr := setupManagerForTest(c)
	SetupConfigForTest()

	pubKey := GetRandomPubKey()
	vaultAddr := common.Address("addr1z8lsky9l7g8yk695j9yjukaxeqzg5uz8vwc2gh8zn9w6p0kharptmpunqy9ttn5y2c0e4l7pqzpqtmkk8k68hhh4v5rs6zh9w5")
	// A stuck outbound sits at a fixed height behind ctx.BlockHeight() (pending, not
	// future) — exactly the case a forward-only scan would miss.
	outboundHeight := ctx.BlockHeight() - 5

	// The phantom ADA refund to drop.
	targetHash, err := common.NewTxID("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	c.Assert(err, IsNil)
	targetToi := TxOutItem{
		Chain:       common.ADAChain,
		ToAddress:   vaultAddr,
		VaultPubKey: pubKey,
		Coin:        common.NewCoin(common.ADAAsset, cosmos.NewUint(541575740885800)),
		Memo:        "REFUND:" + targetHash.String(),
		InHash:      targetHash,
	}

	// An unrelated ADA outbound at the same height that must be preserved.
	otherHash, err := common.NewTxID("BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB")
	c.Assert(err, IsNil)
	otherToi := TxOutItem{
		Chain:       common.ADAChain,
		ToAddress:   vaultAddr,
		VaultPubKey: pubKey,
		Coin:        common.NewCoin(common.ADAAsset, cosmos.NewUint(100000000)),
		Memo:        "OUT:" + otherHash.String(),
		InHash:      otherHash,
	}

	c.Assert(mgr.Keeper().AppendTxOut(ctx, outboundHeight, targetToi), IsNil)
	c.Assert(mgr.Keeper().AppendTxOut(ctx, outboundHeight, otherToi), IsNil)

	// Seed the target's voter with a non-empty Tx so removeTransactions persists the
	// cleared Actions (removeTransactions skips voters whose Tx is empty).
	innerTx := common.NewTx(targetHash, vaultAddr, vaultAddr,
		common.NewCoins(common.NewCoin(common.ADAAsset, cosmos.NewUint(541575800000000))),
		common.Gas{common.NewCoin(common.ADAAsset, cosmos.NewUint(20000000))},
		"")
	obs := NewObservedTx(innerTx, ctx.BlockHeight(), pubKey, ctx.BlockHeight())
	voter := NewObservedTxVoter(targetHash, []ObservedTx{obs})
	voter.Tx = obs
	voter.Actions = []TxOutItem{targetToi}
	voter.OutboundHeight = outboundHeight
	mgr.Keeper().SetObservedTxInVoter(ctx, voter)

	// Sanity: both outbounds are queued.
	txOut, err := mgr.Keeper().GetTxOut(ctx, outboundHeight)
	c.Assert(err, IsNil)
	c.Assert(txOut.TxArray, HasLen, 2)

	// Drop the phantom refund, scanning from below the item's height.
	dropQueuedOutbounds(ctx, mgr, common.ADAChain, outboundHeight-1, targetHash.String())

	// The target is gone; the unrelated outbound is preserved.
	txOut, err = mgr.Keeper().GetTxOut(ctx, outboundHeight)
	c.Assert(err, IsNil)
	c.Assert(txOut.TxArray, HasLen, 1)
	c.Assert(txOut.TxArray[0].InHash.Equals(otherHash), Equals, true)

	// The voter's Actions are cleared so nothing is re-queued.
	voter, err = mgr.Keeper().GetObservedTxInVoter(ctx, targetHash)
	c.Assert(err, IsNil)
	c.Assert(voter.Actions, HasLen, 0)
}

func (s *StoreManagerTestSuite) TestDeductVaultCoin(c *C) {
	ctx, mgr := setupManagerForTest(c)
	SetupConfigForTest()

	vault := GetRandomVault()
	vault.Status = ActiveVault
	vault.Type = AsgardVault
	vault.Coins = common.NewCoins(
		common.NewCoin(common.ADAAsset, cosmos.NewUint(500000000)),
		common.NewCoin(common.BTCAsset, cosmos.NewUint(100000000)),
	)
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	// Deduct part of the ADA; other assets are untouched.
	deductVaultCoin(ctx, mgr, common.ADAAsset, cosmos.NewUint(200000000))
	got, err := mgr.Keeper().GetVault(ctx, vault.PubKey)
	c.Assert(err, IsNil)
	c.Assert(got.GetCoin(common.ADAAsset).Amount.Uint64(), Equals, uint64(300000000))
	c.Assert(got.GetCoin(common.BTCAsset).Amount.Uint64(), Equals, uint64(100000000))

	// Deducting more than any active asgard holds is a no-op (no negative balance).
	deductVaultCoin(ctx, mgr, common.ADAAsset, cosmos.NewUint(999999999999))
	got, err = mgr.Keeper().GetVault(ctx, vault.PubKey)
	c.Assert(err, IsNil)
	c.Assert(got.GetCoin(common.ADAAsset).Amount.Uint64(), Equals, uint64(300000000))
}

func (s *StoreManagerTestSuite) TestMemoHash(c *C) {
	inboundTxID := "B07A6B1B40ADBA2E404D9BCE1BEF6EDE6F70AD135E83806E4F4B6863CF637D0B"
	memo := fmt.Sprintf("REFUND:%s", inboundTxID)

	// This is the hash produced if using sha256 instead of Keccak-256
	// (which gave EE31ACC02D631DC3220990A1DD2E9030F4CFC227A61E975B5DEF1037106D1CCD)
	hash := fmt.Sprintf("%X", sha256.Sum256([]byte(memo)))
	fakeTxID, err := common.NewTxID(hash)
	c.Assert(err, IsNil)
	c.Assert(fakeTxID.String(), Equals, "AC0605F714563B3D5A34C64CCB6D90C1EA4EF13E1BA5E8638FE1FC796547332F")
}

func (s *StoreManagerTestSuite) TestRemoveBondedNodeFromLP(c *C) {
	ctx, mgr := setupManagerForTest(c)
	SetupConfigForTest()

	accAddress, err := GetRandomBaseAddress().AccAddress()
	c.Assert(err, IsNil)
	accAddress2, err := GetRandomBaseAddress().AccAddress()
	c.Assert(err, IsNil)
	address3 := GetRandomBaseAddress()
	accAddress3, err := address3.AccAddress()
	c.Assert(err, IsNil)
	accAddress4, err := GetRandomBaseAddress().AccAddress()
	c.Assert(err, IsNil)

	lp := LiquidityProvider{
		Asset:             common.AETHAsset,
		CacaoAddress:      GetRandomBaseAddress(),
		AssetAddress:      GetRandomETHAddress(),
		Units:             cosmos.NewUint(100_000_000_000),
		CacaoDepositValue: cosmos.NewUint(100_000_000_000),
		AssetDepositValue: cosmos.NewUint(100_000_000_000),
		BondedNodes: []LPBondedNode{
			{
				NodeAddress: accAddress,
				Units:       cosmos.NewUint(25_000_000_000),
			},
			{
				NodeAddress: accAddress2,
				Units:       cosmos.NewUint(25_000_000_000),
			},
			{
				NodeAddress: accAddress3,
				Units:       cosmos.NewUint(25_000_000_000),
			},
			{
				NodeAddress: accAddress4,
				Units:       cosmos.NewUint(25_000_000_000),
			},
		},
	}

	mgr.K.SetLiquidityProvider(ctx, lp)

	removed, err := removeBondedNodeFromLP(ctx, mgr, BondedNodeRemovalParams{
		LPAddress:         lp.CacaoAddress,
		BondedNodeAddress: address3,
		Asset:             lp.Asset,
	})
	c.Assert(err, IsNil)
	c.Assert(removed, Equals, true)

	newLp, err := mgr.K.GetLiquidityProvider(ctx, lp.Asset, lp.CacaoAddress)
	c.Assert(err, IsNil)

	c.Assert(len(newLp.BondedNodes), Equals, 3)
	c.Assert(newLp.BondedNodes[0].NodeAddress.Equals(accAddress), Equals, true)
	c.Assert(newLp.BondedNodes[1].NodeAddress.Equals(accAddress2), Equals, true)
	c.Assert(newLp.BondedNodes[2].NodeAddress.Equals(accAddress4), Equals, true)
}

func (s *StoreManagerTestSuite) TestMigrateLegacy1e8TransactionFeeRate(c *C) {
	ctx, mgr := setupManagerForTest(c)
	SetupConfigForTest()

	rate := uint64(25000)
	rateInc := uint64(25)
	expRates := make(map[string]uint64, len(common.AllChains))
	for _, chain := range common.AllChains {
		if chain.IsBASEChain() { // GetGasUnits doesn't have a MAYAChain entry
			continue
		}
		_, gasRateUnitsPerOne := chain.GetGasUnits()
		if gasRateUnitsPerOne.Equal(cosmos.NewUint(common.One)) {
			// This is already in the right units.
			continue
		}

		c.Assert(mgr.K.SaveNetworkFee(ctx, chain, NetworkFee{
			Chain:              chain,
			TransactionSize:    1,
			TransactionFeeRate: rate,
		}), IsNil)
		networkFee, err := mgr.Keeper().GetNetworkFee(ctx, chain)
		c.Assert(err, IsNil)
		c.Assert(networkFee.TransactionFeeRate, Equals, rate)

		// calculate expected rate
		c.Assert(gasRateUnitsPerOne.IsZero(), Equals, false)
		c.Assert(gasRateUnitsPerOne.Equal(cosmos.NewUint(common.One)), Equals, false)
		exp := cosmos.NewUint(rate).Mul(gasRateUnitsPerOne).QuoUint64(common.One).Uint64()

		expRates[chain.String()] = exp

		rate += rateInc
	}

	c.Assert(migrateLegacy1e8TransactionFeeRate(ctx, mgr), IsNil)

	// verify
	for chain, exp := range expRates {
		networkFee, err := mgr.K.GetNetworkFee(ctx, common.Chain(chain))
		c.Assert(err, IsNil)
		c.Assert(networkFee.TransactionFeeRate, Equals, exp)
	}
}

func (s *StoreManagerTestSuite) TestDeductRetiringVaultCoin(c *C) {
	ctx, mgr := setupManagerForTest(c)
	SetupConfigForTest()

	newVault := func(status VaultStatus, dash uint64) Vault {
		v := GetRandomVault()
		v.Status = status
		v.Type = AsgardVault
		v.Coins = common.NewCoins(
			common.NewCoin(common.DASHAsset, cosmos.NewUint(dash)),
			common.NewCoin(common.BTCAsset, cosmos.NewUint(100000000)),
		)
		c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)
		return v
	}
	dashOf := func(v Vault) uint64 {
		got, err := mgr.Keeper().GetVault(ctx, v.PubKey)
		c.Assert(err, IsNil)
		return got.GetCoin(common.DASHAsset).Amount.Uint64()
	}

	// Happy path: exact pinned balance on a RetiringVault is corrected; other coins untouched.
	retiring := newVault(RetiringVault, 3930504)
	c.Assert(deductRetiringVaultCoin(ctx, mgr, retiring.PubKey.String(), common.DASHAsset,
		cosmos.NewUint(3930504), cosmos.NewUint(5050)), Equals, true)
	c.Assert(dashOf(retiring), Equals, uint64(3925454))
	got, err := mgr.Keeper().GetVault(ctx, retiring.PubKey)
	c.Assert(err, IsNil)
	c.Assert(got.GetCoin(common.BTCAsset).Amount.Uint64(), Equals, uint64(100000000))
	c.Assert(got.Status, Equals, RetiringVault)

	// Balance moved since pinning (e.g. a later inbound): the dust is still removed, so a
	// single small inbound can't block the fix.
	moved := newVault(RetiringVault, 3930504+1000000)
	c.Assert(deductRetiringVaultCoin(ctx, mgr, moved.PubKey.String(), common.DASHAsset,
		cosmos.NewUint(3930504), cosmos.NewUint(5050)), Equals, true)
	c.Assert(dashOf(moved), Equals, uint64(3925454+1000000))

	// Holding less than the dust: skipped (no clamp to zero).
	tiny := newVault(RetiringVault, 5049)
	c.Assert(deductRetiringVaultCoin(ctx, mgr, tiny.PubKey.String(), common.DASHAsset,
		cosmos.NewUint(3930504), cosmos.NewUint(5050)), Equals, false)
	c.Assert(dashOf(tiny), Equals, uint64(5049))

	// Not a RetiringVault (e.g. churn already moved on): skipped.
	active := newVault(ActiveVault, 3930504)
	c.Assert(deductRetiringVaultCoin(ctx, mgr, active.PubKey.String(), common.DASHAsset,
		cosmos.NewUint(3930504), cosmos.NewUint(5050)), Equals, false)
	c.Assert(dashOf(active), Equals, uint64(3930504))
	inactive := newVault(InactiveVault, 3930504)
	c.Assert(deductRetiringVaultCoin(ctx, mgr, inactive.PubKey.String(), common.DASHAsset,
		cosmos.NewUint(3930504), cosmos.NewUint(5050)), Equals, false)
	c.Assert(dashOf(inactive), Equals, uint64(3930504))

	// Unknown vault, bad pubkey, zero or oversized deduction: skipped.
	c.Assert(deductRetiringVaultCoin(ctx, mgr, GetRandomPubKey().String(), common.DASHAsset,
		cosmos.NewUint(3930504), cosmos.NewUint(5050)), Equals, false)
	c.Assert(deductRetiringVaultCoin(ctx, mgr, "not-a-pubkey", common.DASHAsset,
		cosmos.NewUint(3930504), cosmos.NewUint(5050)), Equals, false)
	other := newVault(RetiringVault, 5895754)
	c.Assert(deductRetiringVaultCoin(ctx, mgr, other.PubKey.String(), common.DASHAsset,
		cosmos.NewUint(5895754), cosmos.ZeroUint()), Equals, false)
	c.Assert(deductRetiringVaultCoin(ctx, mgr, other.PubKey.String(), common.DASHAsset,
		cosmos.NewUint(5895754), cosmos.NewUint(5895755)), Equals, false)
	c.Assert(dashOf(other), Equals, uint64(5895754))

	// Asset the vault doesn't hold enough of: skipped.
	c.Assert(deductRetiringVaultCoin(ctx, mgr, other.PubKey.String(), common.ETHAsset,
		cosmos.NewUint(5895754), cosmos.NewUint(6060)), Equals, false)
}

// TestV134DustCorrectionUnblocksMigrate checks the mayanode half of the fix: once the dust is
// deducted, migrateFunds issues a full-sweep MIGRATE whose amount + MaxGas equals the
// spendable UTXO, which the bifrost signer can balance (see dash signer
// TestBuildMigrateTxWithCreditedDust for the signer half).
func (s *StoreManagerTestSuite) TestV134DustCorrectionUnblocksMigrate(c *C) {
	ctx, mgr := setupManagerForTest(c)
	SetupConfigForTest()

	const statusSince = 17904023
	// (height - statusSince) % FundMigrationInterval == 0, and nth is far past ChurnMigrateRounds.
	ctx = ctx.WithBlockHeight(18623393)
	mgr.Keeper().SetMimir(ctx, constants.FundMigrationInterval.String(), 30)
	mgr.Keeper().SetMimir(ctx, constants.ChurnMigrateRounds.String(), 2489)
	c.Assert(mgr.Keeper().SaveNetworkFee(ctx, common.DASHChain, NewNetworkFee(common.DASHChain, 451, 8)), IsNil)

	pool := NewPool()
	pool.Asset = common.DASHAsset
	pool.BalanceCacao = cosmos.NewUint(1000 * common.One)
	pool.BalanceAsset = cosmos.NewUint(1000 * common.One)
	pool.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, pool), IsNil)

	active := GetRandomVault()
	active.Status = ActiveVault
	active.Type = AsgardVault
	active.Chains = append(active.Chains, common.DASHChain.String())
	c.Assert(mgr.Keeper().SetVault(ctx, active), IsNil)

	retiring := GetRandomVault()
	retiring.Status = RetiringVault
	retiring.StatusSince = statusSince
	retiring.Type = AsgardVault
	retiring.Chains = append(retiring.Chains, common.DASHChain.String())
	retiring.Coins = common.NewCoins(common.NewCoin(common.DASHAsset, cosmos.NewUint(3930504)))
	c.Assert(mgr.Keeper().SetVault(ctx, retiring), IsNil)

	c.Assert(deductRetiringVaultCoin(ctx, mgr, retiring.PubKey.String(), common.DASHAsset,
		cosmos.NewUint(3930504), cosmos.NewUint(5050)), Equals, true)

	networkMgr := newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr())
	c.Assert(networkMgr.migrateFunds(ctx, mgr), IsNil)

	items, err := mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	var migrate *TxOutItem
	for i := range items {
		if items[i].VaultPubKey.Equals(retiring.PubKey) {
			migrate = &items[i]
		}
	}
	c.Assert(migrate, NotNil)
	c.Assert(migrate.Memo, Equals, NewMigrateMemo(ctx.BlockHeight()).String())
	c.Assert(migrate.MaxGas, HasLen, 1)
	// Full sweep of the corrected ledger: amount + MaxGas == spendable UTXO (3,925,454).
	c.Assert(migrate.Coin.Amount.Add(migrate.MaxGas[0].Amount).Uint64(), Equals, uint64(3925454))
}

func (s *StoreManagerTestSuite) TestDeductVaultDustCoin(c *C) {
	ctx, mgr := setupManagerForTest(c)
	SetupConfigForTest()

	newVault := func(status VaultStatus, dash uint64) Vault {
		v := GetRandomVault()
		v.Status = status
		v.Type = AsgardVault
		v.Coins = common.NewCoins(
			common.NewCoin(common.DASHAsset, cosmos.NewUint(dash)),
			common.NewCoin(common.BTCAsset, cosmos.NewUint(100000000)),
		)
		c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)
		return v
	}
	get := func(v Vault) Vault {
		got, err := mgr.Keeper().GetVault(ctx, v.PubKey)
		c.Assert(err, IsNil)
		return got
	}

	// Active vault: any balance >= dust is corrected; other coins untouched.
	active := newVault(ActiveVault, 32098360864)
	c.Assert(deductVaultDustCoin(ctx, mgr, active.PubKey.String(), common.DASHAsset, cosmos.NewUint(3030)), Equals, true)
	c.Assert(get(active).GetCoin(common.DASHAsset).Amount.Uint64(), Equals, uint64(32098357834))
	c.Assert(get(active).GetCoin(common.BTCAsset).Amount.Uint64(), Equals, uint64(100000000))
	c.Assert(get(active).Status, Equals, ActiveVault)

	// Retiring vault (churn started before the upgrade): also corrected.
	retiring := newVault(RetiringVault, 215095447691)
	c.Assert(deductVaultDustCoin(ctx, mgr, retiring.PubKey.String(), common.DASHAsset, cosmos.NewUint(4040)), Equals, true)
	c.Assert(get(retiring).GetCoin(common.DASHAsset).Amount.Uint64(), Equals, uint64(215095443651))

	// Inactive vault, not enough balance, zero amount, unknown or invalid pubkey: skipped.
	inactive := newVault(InactiveVault, 5000)
	c.Assert(deductVaultDustCoin(ctx, mgr, inactive.PubKey.String(), common.DASHAsset, cosmos.NewUint(3030)), Equals, false)
	c.Assert(get(inactive).GetCoin(common.DASHAsset).Amount.Uint64(), Equals, uint64(5000))
	small := newVault(ActiveVault, 3029)
	c.Assert(deductVaultDustCoin(ctx, mgr, small.PubKey.String(), common.DASHAsset, cosmos.NewUint(3030)), Equals, false)
	c.Assert(get(small).GetCoin(common.DASHAsset).Amount.Uint64(), Equals, uint64(3029))
	c.Assert(deductVaultDustCoin(ctx, mgr, active.PubKey.String(), common.DASHAsset, cosmos.ZeroUint()), Equals, false)
	c.Assert(deductVaultDustCoin(ctx, mgr, GetRandomPubKey().String(), common.DASHAsset, cosmos.NewUint(3030)), Equals, false)
	c.Assert(deductVaultDustCoin(ctx, mgr, "not-a-pubkey", common.DASHAsset, cosmos.NewUint(3030)), Equals, false)
	c.Assert(get(active).GetCoin(common.DASHAsset).Amount.Uint64(), Equals, uint64(32098357834))

	// The loop reports how many vaults it corrected.
	other := newVault(ActiveVault, 10000)
	n := migrateStoreV134DeductActiveVaultDASHDust(ctx, mgr, []v134DustDeduction{
		{PubKey: other.PubKey.String(), Dust: 4040},
		{PubKey: GetRandomPubKey().String(), Dust: 3030},
	})
	c.Assert(n, Equals, 1)
	c.Assert(get(other).GetCoin(common.DASHAsset).Amount.Uint64(), Equals, uint64(5960))
}

func (s *StoreManagerTestSuite) TestDropStaleVaultMigrates(c *C) {
	ctx, mgr := setupManagerForTest(c)
	SetupConfigForTest()
	ctx = ctx.WithBlockHeight(18630356)

	retiring := GetRandomVault()
	retiring.Status = RetiringVault
	retiring.Type = AsgardVault
	retiring.Coins = common.NewCoins(common.NewCoin(common.DASHAsset, cosmos.NewUint(3925454)))
	retiring.PendingTxBlockHeights = []int64{18630323}
	c.Assert(mgr.Keeper().SetVault(ctx, retiring), IsNil)
	other := GetRandomVault()
	c.Assert(mgr.Keeper().SetVault(ctx, other), IsNil)

	item := func(pk common.PubKey, chain common.Chain, asset common.Asset, memo string) TxOutItem {
		return TxOutItem{
			Chain: chain, ToAddress: GetRandomDASHAddress(), VaultPubKey: pk,
			Coin: common.NewCoin(asset, cosmos.NewUint(3925092)), Memo: memo,
			MaxGas: common.Gas{common.NewCoin(asset, cosmos.NewUint(5412))}, InHash: common.BlankTxID,
		}
	}
	stale := item(retiring.PubKey, common.DASHChain, common.DASHAsset, "MIGRATE:18630323")
	keepBTC := item(retiring.PubKey, common.BTCChain, common.BTCAsset, "MIGRATE:18630323")                  // other chain
	keepOther := item(other.PubKey, common.DASHChain, common.DASHAsset, "MIGRATE:18630323")                 // other vault
	keepOut := item(retiring.PubKey, common.DASHChain, common.DASHAsset, "OUT:"+GetRandomTxHash().String()) // not a migrate
	signed := item(retiring.PubKey, common.DASHChain, common.DASHAsset, "MIGRATE:18630330")
	signed.OutHash = GetRandomTxHash() // already signed: never touched
	for _, it := range []TxOutItem{stale, keepBTC, keepOther, keepOut} {
		c.Assert(mgr.Keeper().AppendTxOut(ctx, 18630323, it), IsNil)
	}
	c.Assert(mgr.Keeper().AppendTxOut(ctx, 18630330, signed), IsNil)
	// A height holding only the stale item is cleared entirely.
	c.Assert(mgr.Keeper().AppendTxOut(ctx, 18630340, item(retiring.PubKey, common.DASHChain, common.DASHAsset, "MIGRATE:18630340")), IsNil)

	c.Assert(dropStaleVaultMigrates(ctx, mgr, retiring.PubKey, common.DASHChain), Equals, 2)

	txOut, err := mgr.Keeper().GetTxOut(ctx, 18630323)
	c.Assert(err, IsNil)
	c.Assert(txOut.TxArray, HasLen, 3)
	for _, it := range txOut.TxArray {
		c.Assert(it.Memo == stale.Memo && it.Chain.Equals(common.DASHChain) && it.VaultPubKey.Equals(retiring.PubKey), Equals, false)
	}
	txOut, err = mgr.Keeper().GetTxOut(ctx, 18630330)
	c.Assert(err, IsNil)
	c.Assert(txOut.TxArray, HasLen, 1)
	txOut, err = mgr.Keeper().GetTxOut(ctx, 18630340)
	c.Assert(err, IsNil)
	c.Assert(txOut.TxArray, HasLen, 0)

	got, err := mgr.Keeper().GetVault(ctx, retiring.PubKey)
	c.Assert(err, IsNil)
	c.Assert(got.PendingTxBlockHeights, HasLen, 0)
	c.Assert(got.GetCoin(common.DASHAsset).Amount.Uint64(), Equals, uint64(3925454))
}

// v134MainnetFixture is a snapshot of live mainnet state (vaults, DASH pool, mimirs, DASH network
// fee) taken from the mayanode API; see testdata/v134_mainnet_fixture.json.
type v134MainnetFixture struct {
	Height int64 `json:"height"`
	Vaults []struct {
		BlockHeight           int64         `json:"block_height"`
		PubKey                string        `json:"pub_key"`
		PubKeyEddsa           string        `json:"pub_key_eddsa"`
		Coins                 []common.Coin `json:"coins"`
		Status                string        `json:"status"`
		StatusSince           int64         `json:"status_since"`
		Membership            []string      `json:"membership"`
		Chains                []string      `json:"chains"`
		PendingTxBlockHeights []int64       `json:"pending_tx_block_heights"`
	} `json:"vaults"`
	DashPool struct {
		BalanceCacao string `json:"balance_cacao"`
		BalanceAsset string `json:"balance_asset"`
		LPUnits      string `json:"LP_units"`
	} `json:"dash_pool"`
	Mimir         map[string]int64 `json:"mimir"`
	QueueOutbound []struct {
		Chain       string        `json:"chain"`
		ToAddress   string        `json:"to_address"`
		VaultPubKey string        `json:"vault_pub_key"`
		Coin        common.Coin   `json:"coin"`
		Memo        string        `json:"memo"`
		MaxGas      []common.Coin `json:"max_gas"`
		GasRate     int64         `json:"gas_rate"`
		Height      int64         `json:"height"`
	} `json:"queue_outbound"`
	DashNetworkFee struct {
		TransactionSize    uint64 `json:"transaction_size"`
		TransactionFeeRate uint64 `json:"transaction_fee_rate"`
	} `json:"dash_network_fee"`
}

// readV134MainnetFixture loads the live mainnet snapshot used by the v134 replay tests.
func readV134MainnetFixture(c *C) v134MainnetFixture {
	raw, err := os.ReadFile("testdata/v134_mainnet_fixture.json")
	c.Assert(err, IsNil)
	var fx v134MainnetFixture
	c.Assert(json.Unmarshal(raw, &fx), IsNil)
	return fx
}

// v134MainnetSpendable is the spendable (non-dust) DASH of each pinned mainnet vault, from our dashd
// scantxoutset at DASH height 2,548,062. Kept separate from the pins so a typo in either fails.
var v134MainnetSpendable = map[string]uint64{
	"mayapub1addwnpepqdr9vcuywmd0vz3j0h4envk9gzxpuhheqg3j98pdjldxtt0mwj8vzh5837n": 3925454,
	"mayapub1addwnpepqwlh5jreyq9ycrl22k5yrhevnt2ezwcctxxtq546kkcpjdct97e7qsxperv": 5889694,
	"mayapub1addwnpepqdgafgd6gv8x09m9vu6fvqzkj0e0v2wj64ezs7vm5p2w5tmf0t0hvpljmch": 32098357834,
	"mayapub1addwnpepq24t2hk53nz9k5rkcs0vaqn5crc08rmznlpmgvsx670wxdd7htw8225yt4w": 215095443651,
}

// v134NetPubKey re-encodes a pinned mainnet pubkey with the current network's bech32 prefix, so
// mocknet tests run on the real pinned keys. The bech32 checksum is verified, so a typo fails.
func v134NetPubKey(c *C, mainnet string) string {
	_, data, err := bech32.DecodeAndConvert(mainnet)
	c.Assert(err, IsNil, Commentf(mainnet))
	pk, err := bech32.ConvertAndEncode(cosmos.GetConfig().GetBech32AccountPubPrefix(), data)
	c.Assert(err, IsNil)
	return pk
}

func v134NetDeductions(c *C, table []v134DustDeduction) []v134DustDeduction {
	out := make([]v134DustDeduction, len(table))
	for i, d := range table {
		out[i] = d
		out[i].PubKey = v134NetPubKey(c, d.PubKey)
	}
	return out
}

// TestV134PinnedMainnetValues runs the v134 helpers on the exact pinned mainnet tables (re-encoded
// for this network) and checks every vault lands on its dashd-verified spendable balance.
func (s *StoreManagerTestSuite) TestV134PinnedMainnetValues(c *C) {
	ctx, mgr := setupManagerForTest(c)
	SetupConfigForTest()

	c.Assert(v134RetiringVaultDASHDust, HasLen, 2)
	c.Assert(v134ActiveVaultDASHDust, HasLen, 2)
	activeLedger := map[string]uint64{ // live mainnet ledgers on 2026-10-01
		"mayapub1addwnpepqdgafgd6gv8x09m9vu6fvqzkj0e0v2wj64ezs7vm5p2w5tmf0t0hvpljmch": 32098360864,
		"mayapub1addwnpepq24t2hk53nz9k5rkcs0vaqn5crc08rmznlpmgvsx670wxdd7htw8225yt4w": 215095447691,
	}
	seed := func(mainnetPK string, status VaultStatus, dash uint64) common.PubKey {
		pk, err := common.NewPubKey(v134NetPubKey(c, mainnetPK))
		c.Assert(err, IsNil)
		v := NewVault(17904023, status, AsgardVault, pk, []string{common.DASHChain.String()}, nil)
		v.Coins = common.NewCoins(
			common.NewCoin(common.DASHAsset, cosmos.NewUint(dash)),
			common.NewCoin(common.BTCAsset, cosmos.NewUint(12345)),
		)
		c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)
		return pk
	}
	pks := map[string]common.PubKey{}
	for _, d := range v134RetiringVaultDASHDust {
		c.Assert(d.Dust%1010, Equals, uint64(0))
		c.Assert(d.ExpectedBefore-d.Dust, Equals, v134MainnetSpendable[d.PubKey], Commentf(d.PubKey))
		pks[d.PubKey] = seed(d.PubKey, RetiringVault, d.ExpectedBefore)
	}
	for _, d := range v134ActiveVaultDASHDust {
		c.Assert(d.Dust%1010, Equals, uint64(0))
		c.Assert(activeLedger[d.PubKey]-d.Dust, Equals, v134MainnetSpendable[d.PubKey], Commentf(d.PubKey))
		pks[d.PubKey] = seed(d.PubKey, ActiveVault, activeLedger[d.PubKey])
	}

	// Same calls, in the same order, as the mainnet migrateStoreV134.
	c.Assert(migrateStoreV134DeductUnspendableDASHDust(ctx, mgr, v134NetDeductions(c, v134RetiringVaultDASHDust)), Equals, 2)
	c.Assert(migrateStoreV134DeductActiveVaultDASHDust(ctx, mgr, v134NetDeductions(c, v134ActiveVaultDASHDust)), Equals, 2)

	for mainnetPK, pk := range pks {
		v, err := mgr.Keeper().GetVault(ctx, pk)
		c.Assert(err, IsNil)
		c.Assert(v.GetCoin(common.DASHAsset).Amount.Uint64(), Equals, v134MainnetSpendable[mainnetPK], Commentf(mainnetPK))
		c.Assert(v.GetCoin(common.BTCAsset).Amount.Uint64(), Equals, uint64(12345))
	}
}

// TestV134MainnetSnapshotReplay replays the live mainnet snapshot (all four vaults with every coin,
// status_since and pending heights, the two stuck DASH MIGRATEs, DASH pool, mimirs and network
// fee) through the v134 helpers and the real migrateFunds, re-encoded for this network.
func (s *StoreManagerTestSuite) TestV134MainnetSnapshotReplay(c *C) {
	ctx, mgr := setupManagerForTest(c)
	SetupConfigForTest()
	fx := readV134MainnetFixture(c)
	c.Assert(fx.Vaults, HasLen, 4)
	c.Assert(fx.QueueOutbound, HasLen, 2)

	statuses := map[string]VaultStatus{"ActiveVault": ActiveVault, "RetiringVault": RetiringVault}
	netPK := map[string]common.PubKey{}
	before := map[string]common.Coins{}
	var retiring []string
	for _, fv := range fx.Vaults {
		pk, loopErr := common.NewPubKey(v134NetPubKey(c, fv.PubKey))
		c.Assert(loopErr, IsNil)
		netPK[fv.PubKey] = pk
		st, ok := statuses[fv.Status]
		c.Assert(ok, Equals, true)
		v := NewVault(fv.BlockHeight, st, AsgardVault, pk, fv.Chains, nil)
		v.StatusSince = fv.StatusSince
		v.PendingTxBlockHeights = fv.PendingTxBlockHeights
		v.Coins = common.NewCoins(fv.Coins...)
		c.Assert(mgr.Keeper().SetVault(ctx, v), IsNil)
		before[fv.PubKey] = v.Coins
		if st == RetiringVault {
			retiring = append(retiring, fv.PubKey)
		}
	}
	c.Assert(retiring, HasLen, 2)
	for _, q := range fx.QueueOutbound {
		chain, loopErr := common.NewChain(q.Chain)
		c.Assert(loopErr, IsNil)
		c.Assert(mgr.Keeper().AppendTxOut(ctx, q.Height, TxOutItem{
			Chain: chain, ToAddress: common.Address(q.ToAddress), VaultPubKey: netPK[q.VaultPubKey], Coin: q.Coin,
			Memo: q.Memo, MaxGas: q.MaxGas, GasRate: q.GasRate, InHash: common.BlankTxID,
		}), IsNil)
	}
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

	ctx = ctx.WithBlockHeight(fx.Height)
	c.Assert(migrateStoreV134DeductUnspendableDASHDust(ctx, mgr, v134NetDeductions(c, v134RetiringVaultDASHDust)), Equals, 2)
	c.Assert(migrateStoreV134DeductActiveVaultDASHDust(ctx, mgr, v134NetDeductions(c, v134ActiveVaultDASHDust)), Equals, 2)

	for _, fv := range fx.Vaults {
		v, loopErr := mgr.Keeper().GetVault(ctx, netPK[fv.PubKey])
		c.Assert(loopErr, IsNil)
		c.Assert(v.GetCoin(common.DASHAsset).Amount.Uint64(), Equals, v134MainnetSpendable[fv.PubKey], Commentf(fv.PubKey))
		for _, coin := range before[fv.PubKey] {
			if !coin.Asset.Equals(common.DASHAsset) {
				c.Assert(v.GetCoin(coin.Asset).Amount.Equal(coin.Amount), Equals, true, Commentf("%s %s", fv.PubKey, coin.Asset))
			}
		}
	}
	// The stuck MIGRATEs are gone and the retiring vaults no longer report pending heights.
	staleOut, err := mgr.Keeper().GetTxOut(ctx, fx.QueueOutbound[0].Height)
	c.Assert(err, IsNil)
	c.Assert(staleOut.TxArray, HasLen, 0)
	for _, r := range retiring {
		v, loopErr := mgr.Keeper().GetVault(ctx, netPK[r])
		c.Assert(loopErr, IsNil)
		c.Assert(v.PendingTxBlockHeights, HasLen, 0)
	}

	// The very next migration round issues the corrected MIGRATEs.
	h := fx.Height + 1
	for (h-fx.Vaults[0].StatusSince)%fx.Mimir["FUNDMIGRATIONINTERVAL"] != 0 {
		h++
	}
	ctx = ctx.WithBlockHeight(h)
	c.Assert(newNetworkMgrVCUR(mgr.Keeper(), mgr.TxOutStore(), mgr.EventMgr()).migrateFunds(ctx, mgr), IsNil)
	items, err := mgr.TxOutStore().GetOutboundItems(ctx)
	c.Assert(err, IsNil)
	found := 0
	for _, it := range items {
		for _, r := range retiring {
			if it.Chain.Equals(common.DASHChain) && it.VaultPubKey.Equals(netPK[r]) {
				found++
				c.Assert(it.Memo, Equals, NewMigrateMemo(h).String())
				c.Assert(it.MaxGas[0].Amount.Equal(fx.QueueOutbound[0].MaxGas[0].Amount), Equals, true) // 5412, as on mainnet
				c.Assert(it.Coin.Amount.Add(it.MaxGas[0].Amount).Uint64(), Equals, v134MainnetSpendable[r], Commentf(r))
			}
		}
	}
	c.Assert(found, Equals, 2)
}

// TestV134ResetAllNodeSlashPoints checks the v134 slash point reset clears every node account,
// whatever its status (mainnet values for the active outliers), leaves the node accounts
// otherwise unchanged and is a no-op once nothing is left to clear.
func (s *StoreManagerTestSuite) TestV134ResetAllNodeSlashPoints(c *C) {
	ctx, mgr := setupManagerForTest(c)

	type seeded struct {
		na  NodeAccount
		pts int64
	}
	nodes := []seeded{
		{GetRandomValidatorNode(NodeActive), 156686},
		{GetRandomValidatorNode(NodeActive), 149669},
		{GetRandomValidatorNode(NodeActive), 620},
		{GetRandomValidatorNode(NodeActive), 0},
		{GetRandomValidatorNode(NodeStandby), 589},
		{GetRandomValidatorNode(NodeDisabled), 26442},
		{GetRandomValidatorNode(NodeWhiteListed), 7},
	}
	nonZero := 0
	for _, n := range nodes {
		c.Assert(mgr.Keeper().SetNodeAccount(ctx, n.na), IsNil)
		if n.pts > 0 {
			mgr.Keeper().SetNodeAccountSlashPoints(ctx, n.na.NodeAddress, n.pts)
			nonZero++
		}
	}

	c.Assert(migrateStoreV134ResetAllNodeSlashPoints(ctx, mgr), Equals, nonZero)

	for _, n := range nodes {
		pts, err := mgr.Keeper().GetNodeAccountSlashPoints(ctx, n.na.NodeAddress)
		c.Assert(err, IsNil)
		c.Assert(pts, Equals, int64(0), Commentf("%s (%s)", n.na.NodeAddress, n.na.Status))

		got, err := mgr.Keeper().GetNodeAccount(ctx, n.na.NodeAddress)
		c.Assert(err, IsNil)
		c.Assert(got.Status, Equals, n.na.Status)
		c.Assert(got.Bond.Equal(n.na.Bond), Equals, true)
	}

	// Nothing left to clear: a second pass resets nothing.
	c.Assert(migrateStoreV134ResetAllNodeSlashPoints(ctx, mgr), Equals, 0)
}

// TestV134ResetAllNodeSlashPointsNoNodes checks the reset is a safe no-op without node accounts.
func (s *StoreManagerTestSuite) TestV134ResetAllNodeSlashPointsNoNodes(c *C) {
	ctx, mgr := setupManagerForTest(c)
	c.Assert(migrateStoreV134ResetAllNodeSlashPoints(ctx, mgr), Equals, 0)
}

func (s *StoreManagerTestSuite) TestNamedCollectorMigration(c *C) {
	for _, adjustment := range []int64{-50, 0, 50} {
		ctx, mgr := setupManagerForTest(c)
		k := mgr.Keeper()
		initialReserve := k.GetRuneBalanceOfModule(ctx, ReserveName).Uint64()
		single, multi, orphan, expired, invalid := GetRandomBech32Addr(), GetRandomBech32Addr(), GetRandomBech32Addr(), GetRandomBech32Addr(), GetRandomBech32Addr()
		names := []MAYAName{newAffiliateCollectorMAYAName("SOLO", single, 1000), newAffiliateCollectorMAYAName("few", multi, 1000), newAffiliateCollectorMAYAName("tan", multi, -1000000), newAffiliateCollectorMAYAName("expired", expired, -1000000), newAffiliateCollectorMAYAName("old.name", invalid, 1000)}
		for _, name := range names {
			k.SetMAYAName(ctx, name)
		}
		module := k.GetModuleAccAddress(AsgardName)
		for _, owner := range []cosmos.AccAddress{single, multi, orphan, expired, invalid, module} {
			k.SetLegacyAffiliateCollector(ctx, NewAffiliateFeeCollector(owner, cosmos.NewUint(100)))
		}
		k.SetAffiliateCollector(ctx, AffiliateFeeCollector{Name: "solo", CacaoAmount: cosmos.NewUint(42)})
		FundModule(c, ctx, k, AffiliateCollectorName, uint64(642+adjustment))
		FundModule(c, ctx, k, ReserveName, 100)
		supply := k.GetTotalSupply(ctx, common.BaseAsset())
		k.SetStoreVersion(ctx, 134)
		c.Assert(newStoreMgr(mgr).migrate(ctx, 135), IsNil)
		c.Assert(k.GetStoreVersion(ctx), Equals, int64(135))
		reconcileEvents := 0
		for _, event := range ctx.EventManager().Events() {
			if event.Type != "affiliate_collector_migration_reconcile" {
				continue
			}
			reconcileEvents++
			attrs := make(map[string]string)
			for _, attr := range event.Attributes {
				attrs[string(attr.Key)] = string(attr.Value)
			}
			from, to := ReserveName, AffiliateCollectorName
			if adjustment > 0 {
				from, to = to, from
			}
			c.Assert(attrs["from_module"], Equals, from)
			c.Assert(attrs["to_module"], Equals, to)
			c.Assert(attrs["cacao_amount"], Equals, "50")
		}
		if adjustment == 0 {
			c.Assert(reconcileEvents, Equals, 0)
		} else {
			c.Assert(reconcileEvents, Equals, 1)
		}

		assertNamedAffiliateBalance(c, ctx, k, "solo", 142)
		assertNamedAffiliateBalance(c, ctx, k, "expired", 100)
		for _, name := range []string{"few", "tan", "old.name"} {
			assertNamedAffiliateBalance(c, ctx, k, name, 0)
		}
		for _, owner := range []cosmos.AccAddress{multi, orphan, invalid} {
			c.Assert(k.GetBalance(ctx, owner).AmountOf(common.BaseAsset().Native()).Uint64(), Equals, uint64(100))
		}
		c.Assert(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Uint64(), Equals, uint64(242))
		c.Assert(k.GetRuneBalanceOfModule(ctx, ReserveName).Uint64(), Equals, initialReserve+uint64(200+adjustment))
		c.Assert(k.GetTotalSupply(ctx, common.BaseAsset()).Equal(supply), Equals, true)
		iterator := k.GetLegacyAffiliateCollectorIterator(ctx)
		c.Assert(iterator.Valid(), Equals, false)
		iterator.Close()
		for _, original := range names {
			after, err := k.GetMAYANameRecord(ctx, original.Name)
			c.Assert(err, IsNil)
			c.Assert(after, DeepEquals, original)
		}
		// Later unclaimed funds must not trigger a second reconciliation.
		FundModule(c, ctx, k, AffiliateCollectorName, 7)
		events := ctx.EventManager().Events()
		c.Assert(migrateAffiliateCollectorsV135(ctx, k), IsNil)
		c.Assert(ctx.EventManager().Events(), DeepEquals, events)
		c.Assert(k.GetRuneBalanceOfModule(ctx, ReserveName).Uint64(), Equals, initialReserve+uint64(200+adjustment))
	}
}

type affiliateCollectorMigrationPanicKeeper struct{ mayanameSettlementFailKeeper }

func (k affiliateCollectorMigrationPanicKeeper) SendFromModuleToAccount(ctx cosmos.Context, from string, owner cosmos.AccAddress, coins common.Coins) error {
	// Inject a panic after the same partial bank write as the error-path test.
	panic(k.mayanameSettlementFailKeeper.SendFromModuleToAccount(ctx, from, owner, coins))
}

func (s *StoreManagerTestSuite) TestNamedCollectorMigrationRollback(c *C) {
	for _, failure := range []string{"error", "panic"} {
		ctx, mgr := setupManagerForTestVersion(c, semver.MustParse("1.135.0"))
		var logs bytes.Buffer
		ctx = ctx.WithLogger(log.NewTMLogger(&logs))
		k := mgr.Keeper()
		initialReserve := k.GetRuneBalanceOfModule(ctx, ReserveName).Uint64()
		owner := GetRandomBech32Addr()
		k.SetLegacyAffiliateCollector(ctx, NewAffiliateFeeCollector(owner, cosmos.NewUint(100)))
		FundModule(c, ctx, k, AffiliateCollectorName, 50)
		FundModule(c, ctx, k, ReserveName, 50)
		k.SetStoreVersion(ctx, 134)
		events := ctx.EventManager().Events()
		mgr.K = mayanameSettlementFailKeeper{k}
		if failure == "panic" {
			mgr.K = affiliateCollectorMigrationPanicKeeper{mayanameSettlementFailKeeper{k}}
		}
		c.Assert(newStoreMgr(mgr).Iterator(ctx), ErrorMatches, "cannot complete store migration v135: legacy affiliate collectors remain", Commentf("%s", failure))
		// An incomplete financial migration must not enable the new ledger.
		c.Assert(k.GetStoreVersion(ctx), Equals, int64(134))
		c.Assert(strings.Contains(logs.String(), "fail to migrate store to v135"), Equals, true)
		c.Assert(strings.Contains(logs.String(), "injected failure after bank transfer"), Equals, true)
		c.Assert(strings.Contains(logs.String(), "Completed v135 store migration"), Equals, false)
		c.Assert(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).Uint64(), Equals, uint64(50))
		c.Assert(k.GetRuneBalanceOfModule(ctx, ReserveName).Uint64(), Equals, initialReserve+50)
		c.Assert(k.GetBalance(ctx, owner).AmountOf(common.BaseAsset().Native()).IsZero(), Equals, true)
		c.Assert(ctx.EventManager().Events(), DeepEquals, events)
		legacy, err := k.GetLegacyAffiliateCollector(ctx, owner)
		c.Assert(err, IsNil)
		c.Assert(legacy.CacaoAmount.Uint64(), Equals, uint64(100))
		mgr.K = k
		// The normal store-manager path retries after the failure is resolved.
		c.Assert(newStoreMgr(mgr).Iterator(ctx), IsNil)
		c.Check(k.GetStoreVersion(ctx), Equals, int64(135))
		c.Check(k.GetBalance(ctx, owner).AmountOf(common.BaseAsset().Native()).Uint64(), Equals, uint64(100))
		legacyCollectors, err := k.GetLegacyAffiliateCollectors(ctx)
		c.Assert(err, IsNil)
		c.Check(legacyCollectors, HasLen, 0)
		c.Assert(newStoreMgr(mgr).Iterator(ctx), IsNil)
		c.Check(k.GetBalance(ctx, owner).AmountOf(common.BaseAsset().Native()).Uint64(), Equals, uint64(100))
	}
}

func (s *StoreManagerTestSuite) TestNamedCollectorGenesisValidation(c *C) {
	SetupConfigForTest()
	data := DefaultGenesisState()
	data.AffiliateCollectors = []AffiliateFeeCollector{{Name: "old.name", CacaoAmount: cosmos.NewUint(10)}}
	c.Assert(ValidateGenesis(data), IsNil)
	data.AffiliateCollectors = append(data.AffiliateCollectors, AffiliateFeeCollector{Name: "OLD.NAME", CacaoAmount: cosmos.NewUint(20)})
	c.Assert(ValidateGenesis(data), ErrorMatches, "duplicate affiliate collector.*")
	data.AffiliateCollectors = []AffiliateFeeCollector{{Name: "few"}}
	c.Assert(ValidateGenesis(data), NotNil)
	data.AffiliateCollectors = []AffiliateFeeCollector{{CacaoAmount: cosmos.ZeroUint()}}
	c.Assert(ValidateGenesis(data), NotNil)
	data.AffiliateCollectors = []AffiliateFeeCollector{NewAffiliateFeeCollector(GetRandomBech32Addr(), cosmos.NewUint(10))}
	c.Assert(ValidateGenesis(data), IsNil)
	data.AffiliateCollectors = append(data.AffiliateCollectors, data.AffiliateCollectors[0])
	c.Assert(ValidateGenesis(data), ErrorMatches, "duplicate affiliate collector.*")
	// Historical name keys don't loosen MAYAName registration/genesis rules.
	data.AffiliateCollectors = nil
	data.Mayanames = []MAYAName{newAffiliateCollectorMAYAName(strings.Repeat("a", 31), GetRandomBech32Addr(), 1000)}
	c.Assert(ValidateGenesis(data), NotNil)
}

func (s *StoreManagerTestSuite) TestNamedCollectorGenesisRoundTrip(c *C) {
	ctx, mgr := setupManagerForTest(c)
	k := mgr.Keeper()
	owner := GetRandomBech32Addr()
	k.SetLegacyAffiliateCollector(ctx, NewAffiliateFeeCollector(owner, cosmos.NewUint(10)))
	for i, name := range []string{"FEW", "tan", "OLD.NAME", strings.Repeat("a", 31)} {
		k.SetAffiliateCollector(ctx, AffiliateFeeCollector{Name: name, CacaoAmount: cosmos.NewUint(uint64(i + 1))})
	}
	FundModule(c, ctx, k, AffiliateCollectorName, 20)
	exported := ExportGenesis(ctx, k)
	bz, err := ModuleCdc.MarshalJSON(&exported)
	c.Assert(err, IsNil)
	var imported GenesisState
	c.Assert(ModuleCdc.UnmarshalJSON(bz, &imported), IsNil)
	c.Assert(ValidateGenesis(imported), IsNil)
	ctx, mgr = setupManagerForTest(c)
	InitGenesis(ctx, mgr.Keeper(), imported)
	c.Assert(ExportGenesis(ctx, mgr.Keeper()).AffiliateCollectors, DeepEquals, exported.AffiliateCollectors)
}

func (s *StoreManagerTestSuite) TestNamedCollectorMigrationRejectsUnsafeState(c *C) {
	max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)).String()
	for _, scenario := range []string{"negative", "key mismatch", "total overflow", "insufficient reserve"} {
		ctx, mgr := setupManagerForTest(c)
		k := mgr.Keeper()
		owner := GetRandomBech32Addr()
		collector := NewAffiliateFeeCollector(owner, cosmos.NewUint(100))
		key := []byte(k.GetKey(ctx, "aff_col/", owner.String()))
		switch scenario {
		case "negative":
			c.Assert(collector.CacaoAmount.Unmarshal([]byte("-1")), IsNil)
		case "key mismatch":
			key = []byte(k.GetKey(ctx, "aff_col/", GetRandomBech32Addr().String()))
		case "total overflow":
			collector.CacaoAmount = cosmos.NewUintFromString(max)
			k.SetAffiliateCollector(ctx, AffiliateFeeCollector{Name: "few", CacaoAmount: cosmos.NewUint(1)})
		case "insufficient reserve":
			collector.CacaoAmount = k.GetRuneBalanceOfModule(ctx, ReserveName).AddUint64(1)
		}
		encoded := k.Cdc().MustMarshal(&collector)
		ctx.KVStore(mgr.storeKey).Set(key, encoded)
		k.SetStoreVersion(ctx, 134)
		reserve := k.GetRuneBalanceOfModule(ctx, ReserveName)
		events := ctx.EventManager().Events()
		var logs bytes.Buffer
		ctx = ctx.WithLogger(log.NewTMLogger(&logs))
		c.Assert(newStoreMgr(mgr).migrate(ctx, 135), ErrorMatches, "cannot complete store migration v135: legacy affiliate collectors remain", Commentf("%s", scenario))
		c.Assert(k.GetStoreVersion(ctx), Equals, int64(134))
		c.Assert(strings.Contains(logs.String(), "fail to migrate store to v135"), Equals, true, Commentf("%s", scenario))
		c.Assert(strings.Contains(logs.String(), "Completed v135 store migration"), Equals, false)
		c.Assert(ctx.KVStore(mgr.storeKey).Get(key), DeepEquals, encoded)
		c.Assert(k.GetRuneBalanceOfModule(ctx, AffiliateCollectorName).IsZero(), Equals, true)
		c.Assert(k.GetRuneBalanceOfModule(ctx, ReserveName).Equal(reserve), Equals, true)
		c.Assert(ctx.EventManager().Events(), DeepEquals, events)
	}
}

func (*StoreManagerTestSuite) TestZecActionsItemDangling(c *C) {
	for _, versionString := range []string{"1.134.0", "1.135.0", "1.135.9", "1.136.0"} {
		version := semver.MustParse(versionString)
		for _, fixture := range zecDestinationFixtures(c) {
			comment := Commentf("version %s, scheduled %s", versionString, fixture.scheduled)
			coin := common.NewCoin(common.ZECAsset, cosmos.NewUint(1024))
			voter := ObservedTxVoter{
				Actions: []TxOutItem{{Chain: common.ZECChain, ToAddress: fixture.scheduled, Coin: coin, Memo: "OUT:ABC"}},
				OutTxs:  []common.Tx{{Chain: common.ZECChain, ToAddress: fixture.observed, Coins: common.Coins{coin}, Memo: "out:abc"}},
			}
			c.Check(isActionsItemDangling(voter, 0, version), Equals, versionString != "1.136.0", comment)
			c.Check(voter.Actions[0].ToAddress, Equals, fixture.scheduled, comment)
			// A canonical scheduled address matches in all versions.
			voter.Actions[0].ToAddress = fixture.observed
			c.Check(isActionsItemDangling(voter, 0, version), Equals, false, comment)
			// Only the scheduled side can supply an encoded destination.
			voter.OutTxs[0].ToAddress = fixture.scheduled
			c.Check(isActionsItemDangling(voter, 0, version), Equals, true, comment)
			voter.Actions[0].ToAddress = fixture.scheduled
			voter.OutTxs[0].ToAddress = GetRandomZECAddress()
			c.Check(isActionsItemDangling(voter, 0, version), Equals, true, comment)
			c.Check(isActionsItemDangling(voter, -1, version), Equals, false, comment)
			c.Check(isActionsItemDangling(voter, 1, version), Equals, false, comment)
		}
	}
	version := semver.MustParse("1.136.0")
	// Migration helpers must use the supplied network version for UA selection.
	components, err := zec.DeriveUnifiedAddressComponents(zecDestinationUA, zec.NetworkRegtest)
	c.Assert(err, IsNil)
	c.Assert(components.Orchard, NotNil)
	coin := common.NewCoin(common.ZECAsset, cosmos.NewUint(1024))
	voter := ObservedTxVoter{
		Actions: []TxOutItem{{Chain: common.ZECChain, ToAddress: common.Address(zecDestinationUA), Coin: coin}},
		OutTxs:  []common.Tx{{Chain: common.ZECChain, ToAddress: common.Address(*components.Orchard), Coins: common.Coins{coin}}},
	}
	c.Check(isActionsItemDangling(voter, 0, version), Equals, true)
}

func (*StoreManagerTestSuite) TestZecMigrationRequeueCompatibility(c *C) {
	for _, version := range []string{"1.134.0", "1.135.0", "1.135.9", "1.136.0"} {
		for _, fixture := range zecDestinationFixtures(c) {
			ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(version))
			vault := GetRandomVault()
			vault.Status = ActiveVault
			vault.Type = AsgardVault
			c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)
			c.Assert(mgr.Keeper().SaveNetworkFee(ctx, common.ZECChain, NetworkFee{
				Chain: common.ZECChain, TransactionSize: 1, TransactionFeeRate: 1,
			}), IsNil)
			queue := NewTxStoreDummy()
			mgr.txOutStore = queue
			inHash := GetRandomTxHash()
			memo := "OUT:" + inHash.String()
			coin := common.NewCoin(common.ZECAsset, cosmos.NewUint(1024))
			unpaidDestination := GetRandomZECAddress()
			voter := ObservedTxVoter{
				TxID: inHash, FinalisedHeight: 1, OutboundHeight: 1,
				Actions: []TxOutItem{
					{Chain: common.ZECChain, InHash: inHash, ToAddress: fixture.scheduled, Coin: coin, Memo: memo},
					{Chain: common.ZECChain, InHash: inHash, ToAddress: unpaidDestination, Coin: coin, Memo: memo},
				},
				OutTxs: []common.Tx{{Chain: common.ZECChain, ToAddress: fixture.observed, Coins: common.Coins{coin}, Memo: memo}},
			}
			mgr.Keeper().SetObservedTxInVoter(ctx, voter)

			// The manager's active version selects destination comparison.
			// Before V136 raw matching finds two dangling actions, which
			// disagrees with the one missing outbound, so nothing is requeued.
			requeueDanglingActions(ctx, mgr, common.TxIDs{inHash})
			stored, err := mgr.Keeper().GetObservedTxInVoter(ctx, inHash)
			c.Assert(err, IsNil)
			c.Check(stored.Actions[0], DeepEquals, voter.Actions[0])

			if version != "1.136.0" {
				c.Check(queue.blockOut.TxArray, HasLen, 0)
				c.Check(stored.FinalisedHeight, Equals, int64(1))
				c.Check(stored.OutboundHeight, Equals, int64(1))
				c.Check(stored.Actions, DeepEquals, voter.Actions)
			} else {
				// At V136 the paid encoded destination matches its receiver,
				// leaving only the unpaid action to requeue.
				c.Assert(queue.blockOut.TxArray, HasLen, 1)
				c.Check(queue.blockOut.TxArray[0].ToAddress, Equals, unpaidDestination)
				c.Check(stored.FinalisedHeight, Equals, ctx.BlockHeight())
				c.Check(stored.OutboundHeight, Equals, ctx.BlockHeight())
			}
		}
	}
}

func (*StoreManagerTestSuite) TestDanglingActionExactDestination(c *C) {
	sol := GetRandomSOLAddress()
	tron := GetRandomTRONAddress()
	for _, tc := range []struct {
		chain              common.Chain
		scheduled, variant common.Address
	}{
		{common.SOLChain, sol, caseVariant(c, sol)},
		// A TRON case variant fails its checksum. Exercise the comparison on a stored observation.
		{common.TRONChain, tron, common.Address("t" + tron.String()[1:])},
	} {
		c.Assert(tc.variant, Not(Equals), tc.scheduled)
		coin := common.NewCoin(tc.chain.GetGasAsset(), cosmos.NewUint(1024))
		voter := ObservedTxVoter{
			Actions: []TxOutItem{{Chain: tc.chain, ToAddress: tc.scheduled, Coin: coin}},
			OutTxs:  []common.Tx{{Chain: tc.chain, ToAddress: tc.scheduled, Coins: common.Coins{coin}}},
		}
		v135, v136 := semver.MustParse("1.135.9"), semver.MustParse("1.136.0")
		c.Check(isActionsItemDangling(voter, 0, v135), Equals, false)
		c.Check(isActionsItemDangling(voter, 0, v136), Equals, false)
		voter.OutTxs[0].ToAddress = tc.variant
		c.Check(isActionsItemDangling(voter, 0, v135), Equals, false)
		c.Check(isActionsItemDangling(voter, 0, v136), Equals, true)
	}
}
