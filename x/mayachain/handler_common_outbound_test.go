package mayachain

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/blang/semver"
	"github.com/btcsuite/btcutil/bech32"

	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gopkg.in/check.v1"
	. "gopkg.in/check.v1"
)

type HandlerCommonOutboundSuite struct{}

var _ = Suite(&HandlerCommonOutboundSuite{})

func (s *HandlerCommonOutboundSuite) TestSplitCloutEvenDistribution(c *check.C) {
	clout1 := cosmos.NewUint(50)
	clout2 := cosmos.NewUint(50)
	spent := cosmos.NewUint(60)

	split1, split2 := calcReclaim(clout1, clout2, spent)

	c.Assert(split1.String(), check.Equals, "30")
	c.Assert(split2.String(), check.Equals, "30")
}

func (s *HandlerCommonOutboundSuite) TestSplitCloutExcessSpent(c *check.C) {
	clout1 := cosmos.NewUint(50)
	clout2 := cosmos.NewUint(50)
	spent := cosmos.NewUint(120)

	split1, split2 := calcReclaim(clout1, clout2, spent)

	c.Assert(split1.String(), check.Equals, "50")
	c.Assert(split2.String(), check.Equals, "50")
}

func (s *HandlerCommonOutboundSuite) TestSplitCloutInsufficientFirstClout(c *check.C) {
	clout1 := cosmos.NewUint(20)
	clout2 := cosmos.NewUint(80)
	spent := cosmos.NewUint(60)

	split1, split2 := calcReclaim(clout1, clout2, spent)

	c.Assert(split1.String(), check.Equals, "20")
	c.Assert(split2.String(), check.Equals, "40")
}

func (s *HandlerCommonOutboundSuite) TestSplitCloutInsufficientSecondClout(c *check.C) {
	clout1 := cosmos.NewUint(80)
	clout2 := cosmos.NewUint(20)
	spent := cosmos.NewUint(60)

	split1, split2 := calcReclaim(clout1, clout2, spent)

	c.Assert(split1.String(), check.Equals, "40")
	c.Assert(split2.String(), check.Equals, "20")
}

func (s *HandlerCommonOutboundSuite) TestSplitCloutSpentIsZero(c *check.C) {
	clout1 := cosmos.NewUint(50)
	clout2 := cosmos.NewUint(50)
	spent := cosmos.NewUint(0)

	split1, split2 := calcReclaim(clout1, clout2, spent)

	c.Assert(split1.IsZero(), check.Equals, true)
	c.Assert(split2.IsZero(), check.Equals, true)
}

func (s *HandlerCommonOutboundSuite) TestSplitCloutOneSideIsZero(c *check.C) {
	clout1 := cosmos.NewUint(0)
	clout2 := cosmos.NewUint(100)
	spent := cosmos.NewUint(60)

	split1, split2 := calcReclaim(clout1, clout2, spent)

	c.Assert(split1.IsZero(), check.Equals, true)
	c.Assert(split2.String(), check.Equals, "60")
}

func (s *HandlerCommonOutboundSuite) TestSplitCloutBoundaryCondition(c *check.C) {
	clout1 := cosmos.NewUint(1)
	clout2 := cosmos.NewUint(100000000000)
	spent := cosmos.NewUint(2)

	split1, split2 := calcReclaim(clout1, clout2, spent)

	c.Assert(split1.String(), check.Equals, "1")
	c.Assert(split2.String(), check.Equals, "1")
}

func (s *HandlerCommonOutboundSuite) TestSplitCloutBothCloutsZero(c *check.C) {
	clout1 := cosmos.ZeroUint()
	clout2 := cosmos.ZeroUint()
	spent := cosmos.NewUint(60)

	split1, split2 := calcReclaim(clout1, clout2, spent)

	c.Assert(split1.IsZero(), check.Equals, true)
	c.Assert(split2.IsZero(), check.Equals, true)
}

func (s *HandlerCommonOutboundSuite) TestHandleMatchesVaultPubKeyEddsa(c *C) {
	ctx, keeper := setupKeeperForTest(c)
	handler := NewCommonOutboundTxHandler(NewDummyMgrWithKeeper(keeper))

	inTxID := GetRandomTxHash()
	outTxID := GetRandomTxHash()
	fromAddr := GetRandomBNBAddress()
	toAddr := GetRandomBNBAddress()

	vaultPubKey := GetRandomPubKey()
	observedPubKey := GetRandomPubKey()
	for observedPubKey.Equals(vaultPubKey) {
		observedPubKey = GetRandomPubKey()
	}

	coin := common.NewCoin(common.BNBAsset, cosmos.NewUint(1234567))
	gas := common.Gas{common.NewCoin(common.BNBAsset, cosmos.ZeroUint())}
	memo := "OUT:test-vault-pubkey-eddsa"
	tx := common.NewTx(outTxID, fromAddr, toAddr, common.Coins{coin}, gas, memo)
	observed := NewObservedTx(tx, ctx.BlockHeight(), observedPubKey, ctx.BlockHeight())

	action := TxOutItem{
		Chain:            common.BNBChain,
		ToAddress:        toAddr,
		VaultPubKey:      vaultPubKey,
		VaultPubKeyEddsa: observedPubKey,
		Coin:             coin,
		Memo:             memo,
		MaxGas:           gas,
		InHash:           inTxID,
	}

	voter := ObservedTxVoter{
		TxID:            inTxID,
		Tx:              observed,
		Height:          ctx.BlockHeight(),
		FinalisedHeight: ctx.BlockHeight(),
		OutboundHeight:  ctx.BlockHeight(),
		Txs:             ObservedTxs{observed},
		Actions:         []TxOutItem{action},
	}
	keeper.SetObservedTxInVoter(ctx, voter)

	txOut := &TxOut{
		Height:  ctx.BlockHeight(),
		TxArray: []TxOutItem{action},
	}
	c.Assert(keeper.SetTxOut(ctx, txOut), IsNil)

	res, err := handler.handle(ctx, observed, inTxID)
	c.Assert(err, IsNil)
	c.Assert(res, NotNil)

	stored, err := keeper.GetTxOut(ctx, txOut.Height)
	c.Assert(err, IsNil)
	c.Assert(stored.TxArray, HasLen, 1)
	c.Assert(stored.TxArray[0].OutHash.Equals(outTxID), Equals, true)
}

// erc20OutboundFixture stores a scheduled ERC20 outbound (MaxGas 100 ETH
// units) plus its observation spending `gasSpent`, and returns the handler
// inputs. OutHash on the stored TxOutItem tells whether the observation was
// matched (honest) or left unmatched (slash path).
func erc20OutboundFixture(c *C, ctx cosmos.Context, k keeper.Keeper, coinAsset common.Asset, gasSpent uint64) (ObservedTx, common.TxID, int64) {
	return evmOutboundFixture(c, ctx, k, common.ETHChain, coinAsset, gasSpent)
}

// evmOutboundFixture is erc20OutboundFixture on any EVM chain: MaxGas is 100
// units of the chain's gas asset.
func evmOutboundFixture(c *C, ctx cosmos.Context, k keeper.Keeper, chain common.Chain, coinAsset common.Asset, gasSpent uint64) (ObservedTx, common.TxID, int64) {
	inTxID := GetRandomTxHash()
	outTxID := GetRandomTxHash()
	toAddr := GetRandomETHAddress()
	vaultPubKey := GetRandomPubKey()
	vaultAddr, err := vaultPubKey.GetAddress(chain)
	c.Assert(err, IsNil)
	gasAsset := chain.GetGasAsset()

	coin := common.NewCoin(coinAsset, cosmos.NewUint(5000))
	scheduledMaxGas := common.Gas{common.NewCoin(gasAsset, cosmos.NewUint(100))}
	memo := "OUT:" + inTxID.String()
	action := TxOutItem{
		Chain:       chain,
		ToAddress:   toAddr,
		VaultPubKey: vaultPubKey,
		Coin:        coin,
		Memo:        memo,
		MaxGas:      scheduledMaxGas,
		InHash:      inTxID,
	}
	tx := common.NewTx(outTxID, vaultAddr, toAddr, common.Coins{coin},
		common.Gas{common.NewCoin(gasAsset, cosmos.NewUint(gasSpent))}, memo)
	observed := NewObservedTx(tx, ctx.BlockHeight(), vaultPubKey, ctx.BlockHeight())

	voter := ObservedTxVoter{
		TxID:            inTxID,
		Tx:              observed,
		Height:          ctx.BlockHeight(),
		FinalisedHeight: ctx.BlockHeight(),
		OutboundHeight:  ctx.BlockHeight(),
		Txs:             ObservedTxs{observed},
		Actions:         []TxOutItem{action},
	}
	k.SetObservedTxInVoter(ctx, voter)
	txOut := &TxOut{Height: ctx.BlockHeight(), TxArray: []TxOutItem{action}}
	c.Assert(k.SetTxOut(ctx, txOut), IsNil)
	return observed, inTxID, txOut.Height
}

// recordingSlasher captures slash calls so the slash path can be asserted
// directly instead of through the dummy's stub error: slashed holds the
// penalty coins, poolLoss the coins handed to pool reconciliation.
type recordingSlasher struct {
	DummySlasher
	slashed  []common.Coins
	poolLoss []common.Coins
}

func (r *recordingSlasher) SlashVaultToLP(ctx cosmos.Context, pk common.PubKey, coins common.Coins, mgr Manager, subsidize bool) error {
	return r.SlashVaultToLPWithPoolLoss(ctx, pk, coins, coins, mgr, subsidize)
}

func (r *recordingSlasher) SlashVaultToLPWithPoolLoss(_ cosmos.Context, _ common.PubKey, penaltyCoins, poolLossCoins common.Coins, _ Manager, _ bool) error {
	r.slashed = append(r.slashed, penaltyCoins)
	r.poolLoss = append(r.poolLoss, poolLossCoins)
	return nil
}

func outHashSet(c *C, ctx cosmos.Context, k keeper.Keeper, height int64) bool {
	stored, err := k.GetTxOut(ctx, height)
	c.Assert(err, IsNil)
	c.Assert(stored.TxArray, HasLen, 1)
	return !stored.TxArray[0].OutHash.IsEmpty()
}

// TestHandleV133ERC20WithinHeadroomMatches: an honest ERC20 outbound that uses
// the headroom bifrost signs with (up to 3x scheduled MaxGas by default) is
// matched and not slashed.
func (s *HandlerCommonOutboundSuite) TestHandleV133ERC20WithinHeadroomMatches(c *C) {
	ctx, k := setupKeeperForTest(c)
	handler := NewCommonOutboundTxHandler(NewDummyMgrWithKeeper(k))
	observed, inTxID, height := erc20OutboundFixture(c, ctx, k, common.USDTAsset, 250)

	_, err := handler.handle(ctx, observed, inTxID)
	c.Assert(err, IsNil)
	c.Assert(outHashSet(c, ctx, k, height), Equals, true)
}

// TestHandleV133ERC20BeyondHeadroomSlashed: past the headroom the observation
// matches nothing, so OutHash stays empty and the slash path runs.
func (s *HandlerCommonOutboundSuite) TestHandleV133ERC20BeyondHeadroomSlashed(c *C) {
	ctx, k := setupKeeperForTest(c)
	mgr := NewDummyMgrWithKeeper(k)
	slasher := &recordingSlasher{}
	mgr.slasher = slasher
	handler := NewCommonOutboundTxHandler(mgr)
	observed, inTxID, height := erc20OutboundFixture(c, ctx, k, common.USDTAsset, 301)

	_, err := handler.handle(ctx, observed, inTxID)
	c.Assert(err, IsNil)
	c.Assert(outHashSet(c, ctx, k, height), Equals, false)
	c.Assert(slasher.slashed, HasLen, 1)
	c.Assert(slasher.slashed[0].GetCoin(common.USDTAsset).Amount.Uint64(), Equals, uint64(5000))
	c.Assert(slasher.slashed[0].GetCoin(common.ETHAsset).Amount.Uint64(), Equals, uint64(301))
	// The gas is in the penalty but not in the pool loss: addGasFees already
	// handed it to the GasManager, which debits the ETH pool at EndBlock.
	c.Assert(slasher.poolLoss, HasLen, 1)
	c.Assert(slasher.poolLoss[0].GetCoin(common.USDTAsset).Amount.Uint64(), Equals, uint64(5000))
	c.Assert(slasher.poolLoss[0].GetCoin(common.ETHAsset).IsEmpty(), Equals, true)
}

// TestIsFailedOutboundPlaceholder: bifrost reports a reverted EVM outbound as a
// 1-unit gas-asset coin with a self-referencing OUT memo; only that exact
// shape is a placeholder.
func (s *HandlerCommonOutboundSuite) TestIsFailedOutboundPlaceholder(c *C) {
	tx := GetRandomTx()
	tx.Chain = common.ETHChain
	tx.Coins = common.Coins{common.NewCoin(common.ETHAsset, cosmos.OneUint())}
	tx.Memo = fmt.Sprintf("OUT:%s", tx.ID)
	c.Check(isFailedOutboundPlaceholder(NewObservedTx(tx, 1, GetRandomPubKey(), 1)), Equals, true)

	other := tx
	other.Memo = fmt.Sprintf("OUT:%s", GetRandomTxHash())
	c.Check(isFailedOutboundPlaceholder(NewObservedTx(other, 1, GetRandomPubKey(), 1)), Equals, false)

	other = tx
	other.Coins = common.Coins{common.NewCoin(common.ETHAsset, cosmos.NewUint(2))}
	c.Check(isFailedOutboundPlaceholder(NewObservedTx(other, 1, GetRandomPubKey(), 1)), Equals, false)

	other = tx
	other.Coins = common.Coins{common.NewCoin(common.USDTAsset, cosmos.OneUint())}
	c.Check(isFailedOutboundPlaceholder(NewObservedTx(other, 1, GetRandomPubKey(), 1)), Equals, false)

	other = tx
	other.Coins = common.Coins{common.NewCoin(common.ETHAsset, cosmos.OneUint()), common.NewCoin(common.USDTAsset, cosmos.OneUint())}
	c.Check(isFailedOutboundPlaceholder(NewObservedTx(other, 1, GetRandomPubKey(), 1)), Equals, false)
}

// TestHandleV133FailedOutboundPlaceholderNoPoolLoss: a reverted EVM outbound
// (1-unit placeholder + gas) is penalised on coins+gas but carries no pool
// loss — the gas is the GasManager's and the placeholder never moved.
func (s *HandlerCommonOutboundSuite) TestHandleV133FailedOutboundPlaceholderNoPoolLoss(c *C) {
	ctx, k := setupKeeperForTest(c)
	mgr := NewDummyMgrWithKeeper(k)
	slasher := &recordingSlasher{}
	mgr.slasher = slasher
	handler := NewCommonOutboundTxHandler(mgr)

	pk := GetRandomPubKey()
	tx := GetRandomTx()
	tx.Chain = common.ETHChain
	tx.FromAddress = GetRandomETHAddress()
	tx.ToAddress = GetRandomETHAddress()
	tx.Coins = common.Coins{common.NewCoin(common.ETHAsset, cosmos.OneUint())}
	tx.Gas = common.Gas{common.NewCoin(common.ETHAsset, cosmos.NewUint(37500))}
	tx.Memo = fmt.Sprintf("OUT:%s", tx.ID)
	observed := NewObservedTx(tx, ctx.BlockHeight(), pk, ctx.BlockHeight())

	_, err := handler.handle(ctx, observed, tx.ID)
	c.Assert(err, IsNil)
	c.Assert(slasher.slashed, HasLen, 1)
	c.Check(slasher.slashed[0].GetCoin(common.ETHAsset).Amount.Uint64(), Equals, uint64(37501))
	c.Assert(slasher.poolLoss, HasLen, 1)
	c.Check(slasher.poolLoss[0].IsEmpty(), Equals, true, Commentf("%s", slasher.poolLoss[0]))
}

// TestHandleV133ERC20HeadroomFollowsMimir: the headroom is the on-chain
// TokenOutboundMaxGasMultiplier, so lowering it via mimir tightens the ceiling
// consensus enforces (and, through the same value, what bifrost signs).
func (s *HandlerCommonOutboundSuite) TestHandleV133ERC20HeadroomFollowsMimir(c *C) {
	ctx, k := setupKeeperForTest(c)
	mgr := NewDummyMgrWithKeeper(k)
	slasher := &recordingSlasher{}
	mgr.slasher = slasher
	handler := NewCommonOutboundTxHandler(mgr)
	k.SetMimir(ctx, constants.TokenOutboundMaxGasMultiplier.String(), 1)
	observed, inTxID, height := erc20OutboundFixture(c, ctx, k, common.USDTAsset, 150)

	_, err := handler.handle(ctx, observed, inTxID)
	c.Assert(err, IsNil)
	c.Assert(outHashSet(c, ctx, k, height), Equals, false,
		Commentf("1.5x must be rejected once the multiplier is lowered to 1"))
	c.Assert(slasher.slashed, HasLen, 1)
}

// TestHandleBSCMaxGasMimirSlashesOverspend: MAXGAS-BSC is the absolute gas cap
// consensus enforces on a BSC outbound. A BSC token outbound may spend up to 3x
// its scheduled MaxGas (100), but once the cap is set to 200 a spend of 250 is
// slashed, and one of 199 is not. Without the mimir the built-in 0.5 BNB cap lets
// 250 through.
func (s *HandlerCommonOutboundSuite) TestHandleBSCMaxGasMimirSlashesOverspend(c *C) {
	token, err := common.NewAsset("BSC.USDT-0X55D398326F99059FF775485246999027B3197955")
	c.Assert(err, IsNil)
	for _, t := range []struct {
		mimir   int64
		gas     uint64
		slashed bool
	}{
		{mimir: 0, gas: 250, slashed: false},
		{mimir: 200, gas: 199, slashed: false},
		{mimir: 200, gas: 200, slashed: true},
		{mimir: 200, gas: 250, slashed: true},
	} {
		ctx, k := setupKeeperForTest(c)
		mgr := NewDummyMgrWithKeeper(k)
		slasher := &recordingSlasher{}
		mgr.slasher = slasher
		handler := NewCommonOutboundTxHandler(mgr)
		if t.mimir > 0 {
			k.SetMimir(ctx, "MAXGAS-BSC", t.mimir)
		}
		observed, inTxID, height := evmOutboundFixture(c, ctx, k, common.BSCChain, token, t.gas)

		_, err = handler.handle(ctx, observed, inTxID)
		c.Assert(err, IsNil)
		comment := Commentf("MAXGAS-BSC=%d gas=%d", t.mimir, t.gas)
		c.Check(outHashSet(c, ctx, k, height), Equals, !t.slashed, comment)
		if t.slashed {
			c.Check(slasher.slashed, HasLen, 1, comment)
		} else {
			c.Check(slasher.slashed, HasLen, 0, comment)
		}
	}
}

// TestHandleV133GasAssetOutboundUnaffected: a gas-asset (ETH) outbound keeps
// the historical reconciliation and is not gated by the token headroom.
func (s *HandlerCommonOutboundSuite) TestHandleV133GasAssetOutboundUnaffected(c *C) {
	ctx, k := setupKeeperForTest(c)
	handler := NewCommonOutboundTxHandler(NewDummyMgrWithKeeper(k))
	observed, inTxID, height := erc20OutboundFixture(c, ctx, k, common.ETHAsset, 100000)

	_, err := handler.handle(ctx, observed, inTxID)
	c.Assert(err, IsNil)
	c.Assert(outHashSet(c, ctx, k, height), Equals, true)
}

func (s *HandlerCommonOutboundSuite) TestZecOutTxAddressesNormalization(c *C) {
	c.Assert(zec.InitZec(), IsNil)

	type vectors struct {
		from string
		tex  string
		ua   string
	}

	var vec vectors
	switch common.CurrentChainNetwork {
	case common.MainNet:
		vec = vectors{
			from: "t1aJu87TESh1aWd5pZSAd71XWnCRNfc1N4Y",
			tex:  "tex1s2rt77ggv6q989lr49rkgzmh5slsksa9khdgte",
			ua:   "u1fcwchlpy2u0t9hdl8wcku8dmvrhwz6lk0jwj2z56ylxhacpn9jnx5sgftx8kv7s97ay37gclcm495panxkz0pyq5479s7vnr90a03sdppp4mupw6vmesh7sf2ym99f4gjl9utaw4eyup53vn7hthu7shms0ct79876xtjk7r8qg4p582",
		}
	case common.MockNet:
		vec = vectors{
			from: "tmPqRmAf3fPtBBCbHigHbXCt4dP9B9LA5ua",
			tex:  "texregtest1syxf0pmzxlp0s6dx43fdtw5t67cmdzun9290lw",
			ua:   "uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04",
		}
	default:
		c.Skip("ZEC normalization test unsupported for this network")
	}

	destinations := []struct {
		name string
		addr common.Address
	}{
		{name: "tex_to_transparent", addr: common.Address(vec.tex)},
		{name: "ua_to_shielded_component", addr: common.Address(vec.ua)},
	}

	for _, tc := range destinations {
		c.Logf("case: %s", tc.name)
		ctx, keeper := setupKeeperForTest(c)
		handler := NewCommonOutboundTxHandler(NewDummyMgrWithKeeper(keeper))

		normalized := tc.addr.NormalizeZcashAddressForOutbound(common.LatestVersion)
		c.Assert(normalized.Equals(tc.addr), Equals, false, Commentf("expected normalized receiver to differ for %s", tc.name))

		inTxID := GetRandomTxHash()
		txID := GetRandomTxHash()
		amount := cosmos.NewUint(123456789)
		memo := "OUT:" + tc.name

		fromAddr := common.Address(vec.from)
		coin := common.NewCoin(common.ZECAsset, amount)
		txGas := common.Gas{common.NewCoin(common.ZECAsset, cosmos.ZeroUint())}
		maxGas := common.Gas{common.NewCoin(common.ZECAsset, cosmos.ZeroUint())}
		vaultPK := GetRandomPubKey()

		tx := common.NewTx(txID, fromAddr, normalized, common.Coins{coin}, txGas, memo)
		observed := NewObservedTx(tx, ctx.BlockHeight(), vaultPK, ctx.BlockHeight())

		action := TxOutItem{
			Chain:       common.ZECChain,
			ToAddress:   tc.addr,
			VaultPubKey: vaultPK,
			Coin:        coin,
			Memo:        memo,
			MaxGas:      maxGas,
			InHash:      inTxID,
		}

		voter := ObservedTxVoter{
			TxID:            inTxID,
			Tx:              observed,
			Height:          ctx.BlockHeight(),
			FinalisedHeight: ctx.BlockHeight(),
			OutboundHeight:  ctx.BlockHeight(),
			Txs:             ObservedTxs{observed},
			Actions:         []TxOutItem{action},
		}
		keeper.SetObservedTxInVoter(ctx, voter)

		txOut := &TxOut{
			Height:  ctx.BlockHeight(),
			TxArray: []TxOutItem{action},
		}
		c.Assert(keeper.SetTxOut(ctx, txOut), IsNil)

		res, err := handler.handle(ctx, observed, inTxID)
		c.Assert(err, IsNil)
		c.Assert(res, NotNil)

		stored, err := keeper.GetTxOut(ctx, txOut.Height)
		c.Assert(err, IsNil)
		c.Assert(stored.TxArray, HasLen, 1)
		c.Assert(stored.TxArray[0].OutHash.Equals(tx.ID), Equals, true, Commentf("normalized address match failed for %s", tc.name))
	}
}

func (s *HandlerCommonOutboundSuite) TestMaxEVMGasForChain(c *check.C) {
	ctx, mgr := setupManagerForTest(c)

	// every EVM chain must have an explicit, non-zero max gas cap
	for _, chain := range common.GetEVMChains() {
		maxGas, known := maxEVMGasForChain(ctx, mgr.Keeper(), chain)
		c.Assert(known, check.Equals, true, check.Commentf("EVM chain %s missing explicit max gas cap", chain))
		c.Assert(maxGas.GT(cosmos.ZeroUint()), check.Equals, true, check.Commentf("EVM chain %s has zero max gas cap", chain))
	}

	// non-EVM chain falls back to the default cap and is not known
	maxGas, known := maxEVMGasForChain(ctx, mgr.Keeper(), common.BTCChain)
	c.Assert(known, check.Equals, false)
	c.Assert(maxGas.Equal(cosmos.NewUint(constants.DefaultMaxEVMGas)), check.Equals, true)

	// mimir override takes precedence over the hardcoded constant
	mimirOverride := int64(99_000_000)
	mgr.Keeper().SetMimir(ctx, "MAXGAS-ETH", mimirOverride)
	maxGas, known = maxEVMGasForChain(ctx, mgr.Keeper(), common.ETHChain)
	c.Assert(known, check.Equals, true)
	c.Assert(maxGas.Equal(cosmos.NewUint(uint64(mimirOverride))), check.Equals, true)

	// BSC: 0.5 BNB hardcoded, MAXGAS-BSC launch mimir (0.01 BNB) takes precedence
	maxGas, known = maxEVMGasForChain(ctx, mgr.Keeper(), common.BSCChain)
	c.Assert(known, check.Equals, true)
	c.Assert(maxGas.Equal(cosmos.NewUint(constants.MaxBSCGas)), check.Equals, true)
	mgr.Keeper().SetMimir(ctx, "MAXGAS-BSC", 1_000_000)
	maxGas, _ = maxEVMGasForChain(ctx, mgr.Keeper(), common.BSCChain)
	c.Assert(maxGas.Equal(cosmos.NewUint(1_000_000)), check.Equals, true)
}

// TestHandleMatchesTxOutAtNonPeriodHeight reproduces the 2026-08-18 mainnet
// incident: the outbound was scheduled one block after the inbound consensus
// height and the voter's OutboundHeight was clobbered back to zero, so the old
// matcher (FinalisedHeight, +SigningTransactionPeriod, ...) never looked at the
// height that held the TxOutItem and slashed the vault for a "missing tx out".
func (s *HandlerCommonOutboundSuite) TestHandleMatchesTxOutAtNonPeriodHeight(c *C) {
	ctx, keeper := setupKeeperForTest(c)
	handler := NewCommonOutboundTxHandler(NewDummyMgrWithKeeper(keeper))

	inTxID := GetRandomTxHash()
	outTxID := GetRandomTxHash()
	fromAddr := GetRandomBNBAddress()
	toAddr := GetRandomBNBAddress()
	vaultPubKey := GetRandomPubKey()

	coin := common.NewCoin(common.BNBAsset, cosmos.NewUint(97280371))
	gas := common.Gas{common.NewCoin(common.BNBAsset, cosmos.ZeroUint())}
	memo := "OUT:" + inTxID.String()
	tx := common.NewTx(outTxID, fromAddr, toAddr, common.Coins{coin}, gas, memo)

	inboundHeight := ctx.BlockHeight()
	action := TxOutItem{
		Chain:       common.BNBChain,
		ToAddress:   toAddr,
		VaultPubKey: vaultPubKey,
		Coin:        coin,
		Memo:        memo,
		MaxGas:      gas,
		InHash:      inTxID,
	}
	// voter as left by a later message of the same multi-message deposit:
	// OutboundHeight = 0, no actions.
	voter := ObservedTxVoter{
		TxID:            inTxID,
		Height:          inboundHeight,
		FinalisedHeight: inboundHeight,
		OutboundHeight:  0,
		Txs:             ObservedTxs{NewObservedTx(tx, inboundHeight, vaultPubKey, inboundHeight)},
	}
	keeper.SetObservedTxInVoter(ctx, voter)

	// TxOutItem lives at inboundHeight+1 (not a multiple of SigningTransactionPeriod away).
	txOut := &TxOut{Height: inboundHeight + 1, TxArray: []TxOutItem{action}}
	c.Assert(keeper.SetTxOut(ctx, txOut), IsNil)

	// observed 6 blocks later
	obsCtx := ctx.WithBlockHeight(inboundHeight + 6)
	observed := NewObservedTx(tx, obsCtx.BlockHeight(), vaultPubKey, obsCtx.BlockHeight())
	res, err := handler.handle(obsCtx, observed, inTxID)
	c.Assert(err, IsNil)
	c.Assert(res, NotNil)

	stored, err := keeper.GetTxOut(obsCtx, txOut.Height)
	c.Assert(err, IsNil)
	c.Assert(stored.TxArray, HasLen, 1)
	c.Assert(stored.TxArray[0].OutHash.Equals(outTxID), Equals, true, Commentf("outbound at non-period height was not matched (would have been slashed as missing tx out)"))
}

// TestHandleMissingTxOutSlashSuspendsUncompensatedPool drives the subsidy
// failure semantics through the common outbound handler (slashV96) rather than
// the observed-txout handler: a "missing tx out" theft slash whose reserve
// guard fails must, from this caller too, commit the slash, debit the pool's
// asset side without crediting CACAO, suspend the pool, and (BTC being a gas
// asset) halt its chain.
func (s *HandlerCommonOutboundSuite) TestHandleMissingTxOutSlashSuspendsUncompensatedPool(c *C) {
	ctx, mgr := setupManagerForTest(c)
	handler := NewCommonOutboundTxHandler(mgr)

	// Make the reserve guard fail regardless of the fixture Reserve balance.
	mgr.Keeper().SetMimir(ctx, "SubsidizeReserveMultiplier", 1<<50)

	node := GetRandomValidatorNode(NodeActive)
	c.Assert(mgr.Keeper().SetNodeAccount(ctx, node), IsNil)
	nodeBond := cosmos.NewUint(100_000 * common.One)
	SetupLiquidityBondForTestV105(c, ctx, mgr.Keeper(), common.BNBAsset, node.BondAddress, node, nodeBond)
	acc, err := node.BondAddress.AccAddress()
	c.Assert(err, IsNil)
	bp := NewBondProviders(node.NodeAddress)
	bp.Providers = append(bp.Providers, BondProvider{BondAddress: acc, Bonded: true})
	c.Assert(mgr.Keeper().SetBondProviders(ctx, bp), IsNil)

	vaultPubKey := GetRandomPubKey()
	vault := GetRandomVault()
	vault.PubKey = vaultPubKey
	vault.Membership = []string{node.PubKeySet.Secp256k1.String()}
	vault.Coins = common.Coins{common.NewCoin(common.BTCAsset, cosmos.NewUint(100*common.One))}
	c.Assert(mgr.Keeper().SetVault(ctx, vault), IsNil)

	p := NewPool()
	p.Asset = common.BTCAsset
	p.BalanceCacao = cosmos.NewUint(100 * common.One)
	p.BalanceAsset = cosmos.NewUint(100 * common.One)
	p.LPUnits = cosmos.NewUint(100 * common.One)
	p.Status = PoolAvailable
	c.Assert(mgr.Keeper().SetPool(ctx, p), IsNil)

	bondBefore, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)

	inTxID := GetRandomTxHash()
	fromAddr, err := vaultPubKey.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)
	coin := common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One))
	gas := common.Gas{common.NewCoin(common.BTCAsset, cosmos.ZeroUint())}
	tx := common.NewTx(GetRandomTxHash(), fromAddr, GetRandomBTCAddress(), common.Coins{coin}, gas, "OUT:"+inTxID.String())
	observed := NewObservedTx(tx, ctx.BlockHeight(), vaultPubKey, ctx.BlockHeight())

	// No TxOutItem exists anywhere for inTxID -> "missing tx out" -> slashV96.
	res, err := handler.handle(ctx, observed, inTxID)
	c.Assert(err, IsNil)
	c.Assert(res, NotNil)

	// Slash committed.
	bondAfter, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, node)
	c.Assert(err, IsNil)
	c.Check(bondAfter.LT(bondBefore), Equals, true,
		Commentf("node bond should have been slashed: before %s after %s", bondBefore, bondAfter))

	// Pool debited, not credited, suspended.
	poolAfter, err := mgr.Keeper().GetPool(ctx, common.BTCAsset)
	c.Assert(err, IsNil)
	c.Check(poolAfter.BalanceAsset.Equal(cosmos.NewUint(99*common.One)), Equals, true,
		Commentf("pool asset should be debited, got %s", poolAfter.BalanceAsset))
	c.Check(poolAfter.BalanceCacao.Equal(cosmos.NewUint(100*common.One)), Equals, true,
		Commentf("pool cacao should NOT be credited, got %s", poolAfter.BalanceCacao))
	c.Check(poolAfter.Status, Equals, PoolSuspended, Commentf("uncompensated pool should be suspended"))

	// BTC is a gas asset: its chain must be halted as well.
	v, err := mgr.Keeper().GetMimir(ctx, "HaltBTCChain")
	c.Assert(err, IsNil)
	c.Check(v > 0, Equals, true, Commentf("expected HaltBTCChain to be set, got %d", v))
}

// btcOutboundFixture stores a BTC outbound scheduled to `scheduled` and its
// observation paying `observed`, and returns the handler inputs.
func btcOutboundFixture(c *C, ctx cosmos.Context, k keeper.Keeper, scheduled, observed common.Address) (ObservedTx, common.TxID, int64) {
	inTxID := GetRandomTxHash()
	vaultPubKey := GetRandomPubKey()
	vaultAddr, err := vaultPubKey.GetAddress(common.BTCChain)
	c.Assert(err, IsNil)

	coin := common.NewCoin(common.BTCAsset, cosmos.NewUint(100000))
	gas := common.Gas{common.NewCoin(common.BTCAsset, cosmos.NewUint(1000))}
	memo := "OUT:" + inTxID.String()
	action := TxOutItem{
		Chain:       common.BTCChain,
		ToAddress:   scheduled,
		VaultPubKey: vaultPubKey,
		Coin:        coin,
		Memo:        memo,
		MaxGas:      gas,
		InHash:      inTxID,
	}
	tx := common.NewTx(GetRandomTxHash(), vaultAddr, observed, common.Coins{coin}, gas, memo)
	obs := NewObservedTx(tx, ctx.BlockHeight(), vaultPubKey, ctx.BlockHeight())
	voter := ObservedTxVoter{
		TxID:            inTxID,
		Tx:              obs,
		Height:          ctx.BlockHeight(),
		FinalisedHeight: ctx.BlockHeight(),
		OutboundHeight:  ctx.BlockHeight(),
		Txs:             ObservedTxs{obs},
		Actions:         []TxOutItem{action},
	}
	k.SetObservedTxInVoter(ctx, voter)
	txOut := &TxOut{Height: ctx.BlockHeight(), TxArray: []TxOutItem{action}}
	c.Assert(k.SetTxOut(ctx, txOut), IsNil)
	return obs, inTxID, txOut.Height
}

// TestHandleBTCDestinationComparedByScript: an outbound scheduled to a
// destination spelled under a foreign segwit HRP is observed under the
// daemon's canonical "bc" spelling. From 1.135.0 it matches by witness
// program; before the gate it is left unmatched and slashed.
func (s *HandlerCommonOutboundSuite) TestHandleBTCDestinationComparedByScript(c *C) {
	program := make([]byte, 20)
	for i := range program {
		program[i] = byte(i + 1)
	}
	conv, err := bech32.ConvertBits(program, 8, 5, true)
	c.Assert(err, IsNil)
	data := append([]byte{0}, conv...)
	sb, err := bech32.Encode("sb", data)
	c.Assert(err, IsNil)
	bc, err := bech32.Encode("bc", data)
	c.Assert(err, IsNil)

	for _, tc := range []struct {
		version string
		matched bool
	}{
		{"1.134.0", false},
		{"1.135.0", true},
		{"1.136.0", true},
	} {
		ctx, k := setupKeeperForTest(c)
		mgr := NewDummyMgrWithKeeper(k)
		slasher := &recordingSlasher{}
		mgr.slasher = slasher
		handler := NewCommonOutboundTxHandler(dummyMgrAtVersion(mgr, tc.version))
		observed, inTxID, height := btcOutboundFixture(c, ctx, k, common.Address(sb), common.Address(bc))

		_, err = handler.handle(ctx, observed, inTxID)
		c.Assert(err, IsNil)
		c.Check(outHashSet(c, ctx, k, height), Equals, tc.matched, Commentf("version %s", tc.version))
		c.Check(len(slasher.slashed) == 0, Equals, tc.matched, Commentf("version %s", tc.version))

		voter, err := k.GetObservedTxInVoter(ctx, inTxID)
		c.Assert(err, IsNil)
		c.Check(len(voter.OutTxs) == 1, Equals, tc.matched, Commentf("version %s", tc.version))
	}
}

// exactOutboundFixture stores a SOL or TRON outbound scheduled to `scheduled` and its
// observation paying `observed`, and returns the handler inputs.
func exactOutboundFixture(c *C, ctx cosmos.Context, k keeper.Keeper, chain common.Chain, scheduled, observed common.Address) (ObservedTx, common.TxID, int64) {
	inTxID := GetRandomTxHash()
	vaultPubKey := GetRandomPubKey()
	vaultEddsa := GetRandomEd25519PubKey()
	coin := common.NewCoin(chain.GetGasAsset(), cosmos.NewUint(100000000))
	gas := common.Gas{common.NewCoin(chain.GetGasAsset(), cosmos.NewUint(5000))}
	memo := "OUT:" + inTxID.String()
	action := TxOutItem{
		Chain:            chain,
		ToAddress:        scheduled,
		VaultPubKey:      vaultPubKey,
		VaultPubKeyEddsa: vaultEddsa,
		Coin:             coin,
		Memo:             memo,
		MaxGas:           gas,
		InHash:           inTxID,
	}
	signingKey, err := txOutSourcePubKey(action)
	c.Assert(err, IsNil)
	vaultAddr, err := signingKey.GetAddress(chain)
	c.Assert(err, IsNil)
	outID := GetRandomTxHash()
	if chain.Equals(common.SOLChain) {
		outID = GetRandomSOLTxHash()
	}
	tx := common.NewTx(outID, vaultAddr, observed, common.Coins{coin}, gas, memo)
	obs := NewObservedTx(tx, ctx.BlockHeight(), signingKey, ctx.BlockHeight())
	voter := ObservedTxVoter{
		TxID:            inTxID,
		Tx:              obs,
		Height:          ctx.BlockHeight(),
		FinalisedHeight: ctx.BlockHeight(),
		OutboundHeight:  ctx.BlockHeight(),
		Txs:             ObservedTxs{obs},
		Actions:         []TxOutItem{action},
	}
	k.SetObservedTxInVoter(ctx, voter)
	txOut := &TxOut{Height: ctx.BlockHeight(), TxArray: []TxOutItem{action}}
	c.Assert(k.SetTxOut(ctx, txOut), IsNil)
	return obs, inTxID, txOut.Height
}

// TestHandleSOLDestinationComparedExactly: SOL base58 is case sensitive, so a
// case variant of the scheduled destination is another valid account. From
// 1.136.0 an outbound paying it is unauthorized: the TxOutItem stays open, the
// voter records no outbound and the vault is slashed once. Before the gate
// the case-insensitive match marked it done.
func (s *HandlerCommonOutboundSuite) TestHandleSOLDestinationComparedExactly(c *C) {
	scheduled := GetRandomSOLAddress()
	checkExactOutboundDestination(c, common.SOLChain, scheduled, caseVariant(c, scheduled), GetRandomSOLAddress())
}

func (*HandlerCommonOutboundSuite) TestHandleTRONDestinationComparedExactly(c *C) {
	scheduled := GetRandomTRONAddress()
	// A case change also invalidates the TRON checksum. The matcher must reject it.
	variant := common.Address("t" + scheduled.String()[1:])
	checkExactOutboundDestination(c, common.TRONChain, scheduled, variant, GetRandomTRONAddress())
}

func checkExactOutboundDestination(c *C, chain common.Chain, scheduled, variant, other common.Address) {
	c.Assert(variant, Not(Equals), scheduled)

	for _, tc := range []struct {
		version  string
		observed common.Address
		matched  bool
	}{
		{"1.135.0", scheduled, true},
		{"1.135.0", variant, true}, // the pre-1.136.0 behaviour, unchanged
		{"1.136.0", scheduled, true},
		{"1.136.0", variant, false},
		{"1.136.0", other, false},
	} {
		ctx, k := setupKeeperForTest(c)
		mgr := NewDummyMgrWithKeeper(k)
		slasher := &recordingSlasher{}
		mgr.slasher = slasher
		handler := NewCommonOutboundTxHandler(dummyMgrAtVersion(mgr, tc.version))
		observed, inTxID, height := exactOutboundFixture(c, ctx, k, chain, scheduled, tc.observed)

		_, err := handler.handle(ctx, observed, inTxID)
		c.Assert(err, IsNil)
		comment := Commentf("version %s observed %s", tc.version, tc.observed)
		c.Check(outHashSet(c, ctx, k, height), Equals, tc.matched, comment)
		if tc.matched {
			c.Check(slasher.slashed, HasLen, 0, comment)
		} else {
			c.Check(slasher.slashed, HasLen, 1, comment)
		}

		voter, err := k.GetObservedTxInVoter(ctx, inTxID)
		c.Assert(err, IsNil)
		c.Check(len(voter.OutTxs) == 1, Equals, tc.matched, comment)
	}
}

const (
	zecDestinationTex = "texregtest1syxf0pmzxlp0s6dx43fdtw5t67cmdzun9290lw"
	zecDestinationUA  = "uregtest177ng78krqe8mz8qhme9lj6jndp58m6z459ve4w08gekk5098y4yeskaghjgt9ruz6da60875z0hr4k8cftdszhqgxyzwmuse9rqn2f540rnch6ud93lzt5nqv74evamnry726exlyle7wfjwy3ucf4t0tz85vgrpv276sjh5lj7r79qjjd7a8fxrh3s2cpejj8l2m26mr3v7xdy2e04"
)

type zecDestinationFixture struct {
	scheduled common.Address
	observed  common.Address
}

func zecDestinationFixtures(c *C) []zecDestinationFixture {
	if common.CurrentChainNetwork != common.MockNet {
		c.Skip("ZEC destination fixtures require mocknet")
	}
	components, err := zec.DeriveUnifiedAddressComponents(zecDestinationUA, zec.NetworkRegtest)
	c.Assert(err, IsNil)
	c.Assert(components.Sapling, NotNil)
	return []zecDestinationFixture{
		{common.Address(zecDestinationTex), common.Address("tmMUhapTBbPoJbfYBNC69bqzN1meBWhxZ63")},
		{common.Address(zecDestinationUA), common.Address(*components.Sapling)},
	}
}

func (*HandlerCommonOutboundSuite) TestZecCommonOutboundVersionBoundary(c *C) {
	for _, version := range []string{"1.134.0", "1.135.0", "1.135.9", "1.136.0"} {
		for _, fixture := range zecDestinationFixtures(c) {
			for _, matches := range []bool{true, false} {
				ctx, mgr := setupManagerForTestVersion(c, semver.MustParse(version))
				slasher := &recordingSlasher{}
				mgr.slasher = slasher
				inHash := GetRandomTxHash()
				coin := common.NewCoin(common.ZECAsset, cosmos.NewUint(1024))
				action := TxOutItem{
					Chain: common.ZECChain, InHash: inHash, ToAddress: fixture.scheduled,
					VaultPubKey: GetRandomPubKey(), Coin: coin, Memo: "OUT:" + inHash.String(),
				}
				observedDestination := fixture.observed
				if !matches {
					observedDestination = GetRandomZECAddress()
				}
				tx := NewObservedTx(common.Tx{
					ID: GetRandomTxHash(), Chain: common.ZECChain,
					ToAddress: observedDestination, FromAddress: GetRandomZECAddress(),
					Coins: common.Coins{coin}, Memo: action.Memo,
				}, ctx.BlockHeight(), action.VaultPubKey, ctx.BlockHeight())
				voter := ObservedTxVoter{
					TxID: inHash, Height: ctx.BlockHeight(), FinalisedHeight: ctx.BlockHeight(),
					OutboundHeight: ctx.BlockHeight(), Actions: []TxOutItem{action},
				}
				mgr.Keeper().SetObservedTxInVoter(ctx, voter)
				c.Assert(mgr.Keeper().SetTxOut(ctx, &TxOut{Height: ctx.BlockHeight(), TxArray: []TxOutItem{action}}), IsNil)
				_, err := NewCommonOutboundTxHandler(mgr).handle(ctx, tx, inHash)
				c.Assert(err, IsNil)
				stored, err := mgr.Keeper().GetTxOut(ctx, ctx.BlockHeight())
				c.Assert(err, IsNil)
				c.Assert(stored.TxArray, HasLen, 1)
				c.Check(stored.TxArray[0].OutHash.Equals(tx.Tx.ID), Equals, matches, Commentf("%s matches=%t", version, matches))
				c.Check(stored.TxArray[0].ToAddress, Equals, fixture.scheduled)
				storedVoter, err := mgr.Keeper().GetObservedTxInVoter(ctx, inHash)
				c.Assert(err, IsNil)
				c.Check(len(storedVoter.OutTxs) == 1, Equals, matches)
				c.Check(storedVoter.Actions[0].ToAddress, Equals, fixture.scheduled)
				expectedSlashes := 1
				if matches {
					expectedSlashes = 0
				}
				c.Check(len(slasher.slashed), Equals, expectedSlashes)
			}
		}
	}
}

// TestOutboundDestinationComparisons forces new Equals calls with ToAddress
// on either side through review. Each exception identifies an existing expression and limits its
// count, so another use in an allowlisted file cannot silently bypass the guard.
func TestOutboundDestinationComparisons(t *testing.T) {
	allow := map[string]int{
		// Vault-derived addresses on both sides.
		"keeper/v1/keeper_vault.go:item.ToAddress.Equals(toAddress)": 1,
		"types/msg_observed_txin.go:tx.Tx.ToAddress.Equals(obAddr)":  2,
		"client/rest/tx.go:tx.Tx.ToAddress.Equals(obAddr)":           1,
		// The V133 handler and legacy voter matchers keep their historical comparisons.
		"handler_common_outbound.go:normalized.Equals(txOutItem.ToAddress)":      1,
		"handler_common_outbound.go:tx.Tx.ToAddress.Equals(txOutItem.ToAddress)": 1,
		"types/type_observed_tx.go:toiAddress.Equals(outboundTx.ToAddress)":      2,
		// Both addresses are observed on-chain; no scheduled encoding is involved.
		"handler_consolidate.go:msg.ObservedTx.Tx.FromAddress.Equals(msg.ObservedTx.Tx.ToAddress)": 1,
		"helpers.go:tx.FromAddress.Equals(tx.ToAddress)":                                           1,
		// Legacy yggdrasil does not support ZEC.
		"handler_yggdrasil.go:tx.ToAddress.Equals(msg.Tx.ToAddress)": 1,
		"handler_yggdrasil.go:addr.Equals(msg.Tx.ToAddress)":         1,
		// Stored items must retain representation-sensitive equality.
		"types/type_tx_out.go:m.ToAddress.Equals(toi2.ToAddress)": 1,
		// Queue lookup has no production callers.
		"manager_txout_current.go:item.ToAddress.Equals(to)": 1,
		// Native-chain transfers to module accounts do not use ZEC destinations.
		"manager_txout_current.go:polAddress.Equals(toi.ToAddress)":        1,
		"manager_txout_current.go:affColAddress.Equals(toi.ToAddress)":     1,
		"manager_txout_current.go:polReserveAddress.Equals(toi.ToAddress)": 1,
		// Destination policy checks, not scheduled-to-observed matching.
		"manager_txout_current.go:toi.ToAddress.Equals(common.EVMNullAddress)": 1,
		"manager_txout_current.go:toi.ToAddress.Equals(common.Address(b))":     1,
	}
	isDestination := func(expr ast.Expr) bool {
		field, ok := expr.(*ast.SelectorExpr)
		return ok && field.Sel.Name == "ToAddress"
	}
	archivedManager := regexp.MustCompile(`_v[0-9]+\.go$`)
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") ||
			strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, ".pb.go") ||
			strings.Contains(path, "_archive") || archivedManager.MatchString(path) {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			method, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || method.Sel.Name != "Equals" {
				return true
			}
			destinationComparison := isDestination(method.X)
			for _, arg := range call.Args {
				destinationComparison = destinationComparison || isDestination(arg)
			}
			if !destinationComparison {
				return true
			}
			var expression bytes.Buffer
			if err := printer.Fprint(&expression, fset, call); err != nil {
				t.Error(err)
				return false
			}
			key := filepath.ToSlash(path) + ":" + expression.String()
			if allow[key] == 0 {
				t.Errorf("%s: direct destination comparison must use the chain-specific receiver comparison or document the exception: %s", fset.Position(call.Pos()), expression.String())
			} else {
				allow[key]--
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for expression, remaining := range allow {
		if remaining != 0 {
			t.Errorf("expected destination comparison was not checked; review the guard and its exceptions: %s", expression)
		}
	}
}
