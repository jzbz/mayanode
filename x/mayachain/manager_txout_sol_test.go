package mayachain

import (
	"strings"

	"github.com/blang/semver"
	. "gopkg.in/check.v1"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

type TxOutStoreSOLSuite struct{}

var _ = Suite(&TxOutStoreSOLSuite{})

// solMaxGas is the SOL max gas for a network fee of 5000 lamports: 1.5x, in 1e8 units.
const solMaxGas = 750

func setupSOLTxOut(c *C) handlerTestWrapper {
	w := getHandlerTestWrapper(c, 1, true, true)
	p := NewPool()
	p.Asset = common.SOLAsset
	p.Status = PoolAvailable
	p.Decimals = 9
	p.BalanceCacao = cosmos.NewUint(1000 * common.CacaoOne)
	p.BalanceAsset = cosmos.NewUint(1000 * common.One)
	p.LPUnits = cosmos.NewUint(1000 * common.One)
	c.Assert(w.keeper.SetPool(w.ctx, p), IsNil)
	c.Assert(w.keeper.SaveNetworkFee(w.ctx, common.SOLChain, NewNetworkFee(common.SOLChain, 1, 5000)), IsNil)
	maxGas, err := w.mgr.GasMgr().GetMaxGas(w.ctx, common.SOLChain)
	c.Assert(err, IsNil)
	c.Assert(maxGas.Amount.Uint64(), Equals, uint64(solMaxGas))
	return w
}

func newSOLVault(c *C, w handlerTestWrapper, status VaultStatus, sol uint64) Vault {
	v := NewVault(w.ctx.BlockHeight(), status, AsgardVault, GetRandomPubKey(), common.Chains{common.SOLChain}.Strings(), []ChainContract{})
	v.PubKeyEddsa = GetRandomEd25519PubKey()
	v.Coins = common.Coins{common.NewCoin(common.SOLAsset, cosmos.NewUint(sol))}
	c.Assert(w.keeper.SetVault(w.ctx, v), IsNil)
	return v
}

func setSOLInboundVoter(w handlerTestWrapper, inHash common.TxID) {
	tx := GetRandomTx()
	tx.ID = inHash
	voter := NewObservedTxVoter(inHash, ObservedTxs{
		ObservedTx{Tx: tx, BlockHeight: 1, FinaliseHeight: 1, Signers: []string{w.activeNodeAccount.NodeAddress.String()}},
	})
	w.keeper.SetObservedTxInVoter(w.ctx, voter)
}

// caseVariant flips the case of one letter of a SOL address, keeping it a
// valid (different) SOL address.
func caseVariant(c *C, addr common.Address) common.Address {
	s := []byte(addr.String())
	for i := len(s) - 1; i >= 0; i-- {
		b := append([]byte{}, s...)
		switch {
		case b[i] >= 'a' && b[i] <= 'z':
			b[i] -= 'a' - 'A'
		case b[i] >= 'A' && b[i] <= 'Z':
			b[i] += 'a' - 'A'
		default:
			continue
		}
		if common.IsValidSOLAddress(string(b)) {
			return common.Address(b)
		}
	}
	c.Fatalf("no case variant for %s", addr)
	return ""
}

// A memo base that does not fit the destination chain (OUT:<SOL sig> is 90-92
// bytes, BTC allows 80) fails the outbound instead of being cut into an
// unparsable memo (slash + double pay).
func (s TxOutStoreSOLSuite) TestMemoBaseNeverTruncated(c *C) {
	w := setupSOLTxOut(c)
	solHash := GetRandomSOLTxHash()
	setSOLInboundVoter(w, solHash)

	item := TxOutItem{
		Chain:     common.BTCChain,
		ToAddress: GetRandomBTCAddress(),
		InHash:    solHash,
		Coin:      common.NewCoin(common.BTCAsset, cosmos.NewUint(common.One)),
	}
	ok, err := w.mgr.TxOutStore().TryAddTxOutItem(w.ctx, w.mgr, item, cosmos.ZeroUint())
	c.Assert(err, NotNil)
	c.Check(ok, Equals, false)
	c.Check(err, ErrorMatches, ".*outbound memo base exceeds BTC max memo length 80.*")
	items, err := w.mgr.TxOutStore().GetOutboundItems(w.ctx)
	c.Assert(err, IsNil)
	c.Check(items, HasLen, 0)

	// the helper: only the base counts, a long suffix is still trimmed
	v136 := semver.MustParse("1.136.0")
	hex := GetRandomTxHash()
	c.Check(outboundMemoBaseExceedsLimit("OUT:"+hex.String()+"|"+strings.Repeat("x", 200), common.BTCChain, GetRandomBTCAddress(), v136, false), Equals, false)
	c.Check(outboundMemoBaseExceedsLimit("OUT:"+solHash.String(), common.BTCChain, GetRandomBTCAddress(), v136, false), Equals, true)
	c.Check(outboundMemoBaseExceedsLimit("OUT:"+solHash.String(), common.DASHChain, GetRandomDASHAddress(), v136, false), Equals, true)
	c.Check(outboundMemoBaseExceedsLimit("OUT:"+solHash.String(), common.ETHChain, GetRandomETHAddress(), v136, false), Equals, false)
	c.Check(outboundMemoBaseExceedsLimit("REFUND:"+solHash.String(), common.SOLChain, GetRandomSOLAddress(), v136, false), Equals, false)
	c.Check(outboundMemoBaseExceedsLimit(strings.Repeat("a", 80), common.BTCChain, GetRandomBTCAddress(), v136, false), Equals, false)
	c.Check(outboundMemoBaseExceedsLimit(strings.Repeat("a", 81), common.BTCChain, GetRandomBTCAddress(), v136, false), Equals, true)
}

// An outbound larger than any one vault is split across vaults; every vault
// keeps the SOL rent reserve.
func (s TxOutStoreSOLSuite) TestRentReserveOnSplitOutbound(c *C) {
	w := setupSOLTxOut(c)
	v1 := newSOLVault(c, w, ActiveVault, common.One)
	v2 := newSOLVault(c, w, ActiveVault, common.One)
	reserve := common.SOLChain.DustThreshold().Uint64()

	inHash := GetRandomTxHash()
	setSOLInboundVoter(w, inHash)
	item := TxOutItem{
		Chain:     common.SOLChain,
		ToAddress: GetRandomSOLAddress(),
		InHash:    inHash,
		Coin:      common.NewCoin(common.SOLAsset, cosmos.NewUint(2*common.One-2*(solMaxGas+reserve))),
	}
	ok, err := w.mgr.TxOutStore().TryAddTxOutItem(w.ctx, w.mgr, item, cosmos.ZeroUint())
	c.Assert(err, IsNil)
	c.Assert(ok, Equals, true)
	items, err := w.mgr.TxOutStore().GetOutboundItems(w.ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 2)
	for _, it := range items {
		c.Check(it.VaultPubKey.Equals(v1.PubKey) || it.VaultPubKey.Equals(v2.PubKey), Equals, true)
		c.Check(it.VaultPubKeyEddsa.IsEmpty(), Equals, false)
		// amount + max gas never eats into the reserve
		c.Check(it.Coin.Amount.Uint64()+solMaxGas+reserve <= common.One, Equals, true, Commentf("%d", it.Coin.Amount.Uint64()))
	}

	// one unit more than the vaults minus their reserves cannot be scheduled
	w = setupSOLTxOut(c)
	newSOLVault(c, w, ActiveVault, common.One)
	newSOLVault(c, w, ActiveVault, common.One)
	setSOLInboundVoter(w, inHash)
	item.Coin.Amount = cosmos.NewUint(2*common.One - 2*(solMaxGas+reserve) + 1)
	ok, err = w.mgr.TxOutStore().TryAddTxOutItem(w.ctx, w.mgr, item, cosmos.ZeroUint())
	c.Check(ok, Equals, false)
	c.Check(err, ErrorMatches, ".*insufficient funds for outbound request.*")
}

// A case variant of a vault's SOL address is a different account; never pay
// to it.
func (s TxOutStoreSOLSuite) TestCaseVariantVaultDestinationRefused(c *C) {
	w := setupSOLTxOut(c)
	v1 := newSOLVault(c, w, ActiveVault, 10*common.One)
	v2 := newSOLVault(c, w, ActiveVault, 10*common.One)
	v1Addr, err := v1.GetAddress(common.SOLChain)
	c.Assert(err, IsNil)
	variant := caseVariant(c, v1Addr)
	c.Assert(variant.Equals(v1Addr), Equals, true)
	c.Assert(variant.String() != v1Addr.String(), Equals, true)
	_ = v2

	inHash := GetRandomTxHash()
	setSOLInboundVoter(w, inHash)
	item := TxOutItem{
		Chain:     common.SOLChain,
		ToAddress: variant,
		InHash:    inHash,
		Coin:      common.NewCoin(common.SOLAsset, cosmos.NewUint(common.One)),
	}
	ok, err := w.mgr.TxOutStore().TryAddTxOutItem(w.ctx, w.mgr, item, cosmos.ZeroUint())
	c.Check(ok, Equals, false)
	c.Check(err, ErrorMatches, ".*is a case variant of a vault address.*")
	items, err := w.mgr.TxOutStore().GetOutboundItems(w.ctx)
	c.Assert(err, IsNil)
	c.Check(items, HasLen, 0)

	// a regular SOL destination is paid
	item.ToAddress = GetRandomSOLAddress()
	ok, err = w.mgr.TxOutStore().TryAddTxOutItem(w.ctx, w.mgr, item, cosmos.ZeroUint())
	c.Assert(err, IsNil)
	c.Check(ok, Equals, true)
}

// The last Ragnarok withdrawal of SOL cannot take the vault's rent reserve
// (and gas); the bounded residual is left unscheduled instead of failing the
// withdrawal forever. Any other outbound with the same shortfall fails.
func (s TxOutStoreSOLSuite) TestRagnarokLeavesRentReserve(c *C) {
	w := setupSOLTxOut(c)
	newSOLVault(c, w, ActiveVault, 10*common.One)
	reserve := common.SOLChain.DustThreshold().Uint64()

	item := TxOutItem{
		Chain:     common.SOLChain,
		ToAddress: GetRandomSOLAddress(),
		InHash:    common.BlankTxID,
		Coin:      common.NewCoin(common.SOLAsset, cosmos.NewUint(10*common.One)),
		Memo:      NewRagnarokMemo(w.ctx.BlockHeight()).String(),
	}
	ok, err := w.mgr.TxOutStore().TryAddTxOutItem(w.ctx, w.mgr, item, cosmos.ZeroUint())
	c.Assert(err, IsNil)
	c.Assert(ok, Equals, true)
	items, err := w.mgr.TxOutStore().GetOutboundItems(w.ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 1)
	// vault - max gas - reserve assigned, then max gas deducted (no fee on Ragnarok)
	c.Check(items[0].Coin.Amount.Uint64(), Equals, 10*common.One-reserve-2*solMaxGas)

	// a non-Ragnarok outbound of the full balance cannot be scheduled
	inHash := GetRandomTxHash()
	setSOLInboundVoter(w, inHash)
	item.InHash = inHash
	item.Memo = ""
	item.Coin.Amount = cosmos.NewUint(10 * common.One)
	w2 := setupSOLTxOut(c)
	newSOLVault(c, w2, ActiveVault, 10*common.One)
	setSOLInboundVoter(w2, inHash)
	ok, err = w2.mgr.TxOutStore().TryAddTxOutItem(w2.ctx, w2.mgr, item, cosmos.ZeroUint())
	c.Check(ok, Equals, false)
	c.Check(err, ErrorMatches, ".*insufficient funds for outbound request.*")
}

// A SOL output that ends up below the rent-exempt dust threshold is dropped
// on the paths without an outbound fee too (here: refund from an inactive
// vault, which only deducts gas).
func (s TxOutStoreSOLSuite) TestOutputBelowDustDroppedWithoutFee(c *C) {
	w := setupSOLTxOut(c)
	inactive := newSOLVault(c, w, InactiveVault, common.One)

	inHash := GetRandomTxHash()
	setSOLInboundVoter(w, inHash)
	item := TxOutItem{
		Chain:       common.SOLChain,
		ToAddress:   GetRandomSOLAddress(),
		InHash:      inHash,
		VaultPubKey: inactive.PubKey,
		Coin:        common.NewCoin(common.SOLAsset, cosmos.NewUint(50_000)),
		Memo:        NewRefundMemo(inHash).String(),
	}
	ok, err := w.mgr.TxOutStore().TryAddTxOutItem(w.ctx, w.mgr, item, cosmos.ZeroUint())
	c.Check(ok, Equals, false)
	c.Check(err, Equals, ErrNotEnoughToPayFee)

	item.Coin.Amount = cosmos.NewUint(200_000)
	ok, err = w.mgr.TxOutStore().TryAddTxOutItem(w.ctx, w.mgr, item, cosmos.ZeroUint())
	c.Assert(err, IsNil)
	c.Check(ok, Equals, true)
	items, err := w.mgr.TxOutStore().GetOutboundItems(w.ctx)
	c.Assert(err, IsNil)
	c.Assert(items, HasLen, 1)
	c.Check(items[0].Coin.Amount.Uint64(), Equals, uint64(200_000-solMaxGas))
	c.Check(items[0].VaultPubKeyEddsa.Equals(inactive.PubKeyEddsa), Equals, true)
}

// The SOL rules live in the 1.136 TxOut store; 1.133-1.135 keep the frozen one.
func (s TxOutStoreSOLSuite) TestVersionedTxOutAndNetworkManagers(c *C) {
	ctx, mgr := setupManagerForTest(c)
	_ = ctx
	for _, tc := range []struct {
		version string
		current bool
	}{{"1.133.0", false}, {"1.135.0", false}, {"1.135.9", false}, {"1.136.0", true}, {"1.999.0", true}} {
		v := semver.MustParse(tc.version)
		store, err := GetTxOutStore(v, mgr.Keeper(), mgr.EventMgr(), mgr.GasMgr())
		c.Assert(err, IsNil)
		_, isCur := store.(*TxOutStorageVCUR)
		_, isV133 := store.(*TxOutStorageV133)
		c.Check(isCur, Equals, tc.current, Commentf("%s", tc.version))
		c.Check(isV133, Equals, !tc.current, Commentf("%s", tc.version))

		net, err := GetNetworkManager(v, mgr.Keeper(), store, mgr.EventMgr())
		c.Assert(err, IsNil)
		_, isCurNet := net.(*NetworkMgrVCUR)
		c.Check(isCurNet, Equals, tc.current, Commentf("%s", tc.version))
	}
	store, err := GetTxOutStore(semver.MustParse("1.135.0"), mgr.Keeper(), mgr.EventMgr(), mgr.GasMgr())
	c.Assert(err, IsNil)
	net, err := GetNetworkManager(semver.MustParse("1.135.0"), mgr.Keeper(), store, mgr.EventMgr())
	c.Assert(err, IsNil)
	_, isV135 := net.(*NetworkMgrV135)
	c.Check(isV135, Equals, true)
}
