package mayachain

import (
	"strings"

	"github.com/blang/semver"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// anteHandlerActivationVersion is the network version at which the custom
// ante gating activates. Below this version both AnteDecorator and
// InfiniteGasDecorator are pass-throughs, so the decorator chain behaves
// exactly like the stock SDK chain and the upgrade is consensus-safe.
var anteHandlerActivationVersion = semver.MustParse("1.133.0")

type AnteDecorator struct {
	keeper keeper.Keeper
}

func NewAnteDecorator(keeper keeper.Keeper) AnteDecorator {
	return AnteDecorator{
		keeper: keeper,
	}
}

func (ad AnteDecorator) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (newCtx sdk.Context, err error) {
	version, hasVersion := ad.keeper.GetVersionWithCtx(ctx)
	if !hasVersion || version.LT(anteHandlerActivationVersion) {
		// skip custom ante handling before the activation version
		return next(ctx, tx, simulate)
	}

	if err := ad.rejectMultipleDepositMsgs(tx.GetMsgs()); err != nil {
		return ctx, err
	}

	// re-pin the keeper to the network version so every version-routed keeper
	// method the ante touches resolves at the network version, never the
	// binary build version: a mixed validator set must agree on every ante
	// result and store read (GasUsed and Code are merkleized into
	// LastResultsHash)
	k := keeper.AtVersion(ad.keeper, version)

	// one funds tracker per tx so the requirements of all MsgSend/MsgDeposit
	// messages are aggregated in delivery order; it carries the network
	// version so constant and memo resolution match delivery
	tracker := newAnteFundsTracker(k, version)

	// run the message-specific ante for each msg, all must succeed
	for _, msg := range tx.GetMsgs() {
		if err := ad.anteHandleMessage(ctx, version, k, tracker, msg); err != nil {
			return ctx, err
		}
	}

	return next(ctx, tx, simulate)
}

// rejectMultipleDepositMsgs only one deposit msg allowed per tx
func (ad AnteDecorator) rejectMultipleDepositMsgs(msgs []cosmos.Msg) error {
	hasDeposit := false
	for _, msg := range msgs {
		switch msg.(type) {
		case *types.MsgDeposit:
			if hasDeposit {
				return cosmos.ErrUnknownRequest("only one deposit msg per tx")
			}
			hasDeposit = true
		default:
			continue
		}
	}
	return nil
}

// isIBCMsg reports whether the message is handled by the IBC module rather
// than by mayachain (client, connection, channel and transfer messages).
//
// KEEP VERSION-GATED: this predicate selects between the finite and infinite
// gas meter (InfiniteGasDecorator), so its result is consensus. Any change to
// the matched set - or to the any-msg rule that consumes it - must be gated
// on the network version, or mixed binaries meter the same tx differently
// and split on GasUsed/Code.
func isIBCMsg(msg cosmos.Msg) bool {
	return strings.HasPrefix(sdk.MsgTypeURL(msg), "/ibc.")
}

// anteHandleMessage calls the msg-specific ante handling for a given msg;
// tracker carries the funds already required from each signer by earlier
// msgs of the same tx so multi-msg requirements aggregate. k is the keeper
// re-pinned to the network version (keeper.AtVersion) - never use ad.keeper
// here, its version is the binary build version.
func (ad AnteDecorator) anteHandleMessage(ctx sdk.Context, version semver.Version, k keeper.Keeper, tracker *anteFundsTracker, msg cosmos.Msg) error {
	// IBC messages (client/connection/channel/transfer) are explicitly passed
	// through: they have no mayachain-specific ante and their handling is
	// left to the IBC module (MAYANode wires ibc-go, unlike THORNode).
	if isIBCMsg(msg) {
		return nil
	}

	// ideally each handler would impl an ante func and we could instantiate
	// handlers and call ante, but handlers require mgr which is unavailable
	switch m := msg.(type) {

	// consensus handlers
	case *types.MsgBan:
		return BanAnteHandler(ctx, version, k, *m)
	case *types.MsgErrataTx:
		return ErrataTxAnteHandler(ctx, version, k, *m)
	case *types.MsgNetworkFee:
		return NetworkFeeAnteHandler(ctx, version, k, *m)
	case *types.MsgObservedTxIn:
		return ObservedTxInAnteHandler(ctx, version, k, *m)
	case *types.MsgObservedTxOut:
		return ObservedTxOutAnteHandler(ctx, version, k, *m)
	case *types.MsgSolvency:
		return SolvencyAnteHandler(ctx, version, k, *m)
	case *types.MsgTssPool:
		return TssAnteHandler(ctx, version, k, *m)
	case *types.MsgTssKeysignFail:
		return TssKeysignFailAnteHandler(ctx, version, k, *m)
	case *types.MsgExInfo:
		return ExInfoAnteHandler(ctx, version, k, *m)

	// cli handlers (non-consensus)
	case *types.MsgSetIPAddress:
		return IPAddressAnteHandler(ctx, version, k, tracker, *m)
	case *types.MsgMimir:
		return MimirAnteHandler(ctx, version, k, *m)
	case *types.MsgNodePauseChain:
		return NodePauseChainAnteHandler(ctx, version, k, *m)
	case *types.MsgSetNodeKeys:
		return SetNodeKeysAnteHandler(ctx, version, k, tracker, *m)
	case *types.MsgSetVersion:
		return VersionAnteHandler(ctx, version, k, tracker, *m)
	case *types.MsgSetAztecAddress:
		return SetAztecAddressAnteHandler(ctx, version, k, tracker, *m)

	// native handlers (non-consensus)
	case *types.MsgDeposit:
		return tracker.addDeposit(ctx, *m)
	case *types.MsgSend:
		return tracker.addSend(ctx, *m)

	default:
		return cosmos.ErrUnknownRequest("invalid message type")
	}
}

// anteFundsTracker verifies, message by message and in delivery order, that
// each signer holds everything delivery will require: the sent/deposited
// amounts plus the native transaction fee, in CACAO or - when
// NativeAssetGasEnabled is set - in an alternate native asset or the trade
// ledger. It mirrors the fee resolution done at delivery time by
// handler_deposit/handler_send (fetchGasCoins / calculateNativeAssetGas) as a
// mempool-entry balance check only; the actual deduction stays in the
// delivery handlers. The alt-asset pricing mirrors delivery's caps exactly,
// so ante and delivery agree on which txs can pay their way. Requirements
// accumulate across the msgs of a tx so a multi-msg tx cannot reuse the same
// balance for each msg, while send recipients are credited so intra-tx fund
// chains still pass.
type anteFundsTracker struct {
	k keeper.Keeper
	// version is the network version from the ctx; constants and memos are
	// resolved at this version (not the keeper's binary build version) so a
	// mixed-binary validator set agrees during rolling upgrades
	version semver.Version
	// bankClaims is the x/bank coins already required from each signer by
	// earlier msgs of the tx
	bankClaims map[string]cosmos.Coins
	// bankCredits is the x/bank coins each address will have received from
	// earlier msgs of the tx (send recipients), so an intra-tx fund chain
	// (A sends to B, B spends it) is not falsely rejected
	bankCredits map[string]cosmos.Coins
	// tradeClaims is the trade-ledger amount already required, keyed by
	// signer and trade asset
	tradeClaims map[string]cosmos.Uint
}

func newAnteFundsTracker(k keeper.Keeper, version semver.Version) *anteFundsTracker {
	return &anteFundsTracker{
		k:           k,
		version:     version,
		bankClaims:  make(map[string]cosmos.Coins),
		bankCredits: make(map[string]cosmos.Coins),
		tradeClaims: make(map[string]cosmos.Uint),
	}
}

// anteConfigInt64 resolves a constant the way delivery does
// (Mgrs.GetConfigInt64): mimir override first, else the constants table for
// the network version - NOT the keeper's construction (binary build) version,
// which can differ across validators during a rolling upgrade
func anteConfigInt64(ctx cosmos.Context, k keeper.Keeper, version semver.Version, key constants.ConstantName) int64 {
	val, err := k.GetMimir(ctx, key.String())
	if val < 0 || err != nil {
		constAccessor := constants.GetConstantValues(version)
		if constAccessor == nil {
			return k.GetConfigInt64(ctx, key)
		}
		val = constAccessor.GetInt64Value(key)
		if err != nil {
			ctx.Logger().Error("fail to get mimir", "key", key.String(), "error", err)
		}
	}
	return val
}

// anteNativeTxFee is GetNativeTxFee resolved at the network version
func anteNativeTxFee(ctx cosmos.Context, k keeper.Keeper, version semver.Version) cosmos.Uint {
	return cosmos.NewUint(uint64(anteConfigInt64(ctx, k, version, constants.NativeTransactionFee)))
}

// hasBankCoins checks the signer's bank balance covers the given coins on top
// of what earlier msgs of the tx already claimed, counting coins the signer
// will have received from earlier msgs of the same tx
func (t *anteFundsTracker) hasBankCoins(ctx cosmos.Context, signer cosmos.AccAddress, coins cosmos.Coins) bool {
	required := t.bankClaims[signer.String()].Add(coins...)
	for _, credit := range t.bankCredits[signer.String()] {
		// saturating per-denom subtraction of intra-tx inflows
		needed := required.AmountOf(credit.Denom)
		if needed.IsZero() {
			continue
		}
		reduce := sdk.MinInt(needed, credit.Amount)
		required = required.Sub(cosmos.NewCoins(cosmos.NewCoin(credit.Denom, reduce)))
	}
	return t.k.HasCoins(ctx, signer, required)
}

func (t *anteFundsTracker) claimBankCoins(signer cosmos.AccAddress, coins cosmos.Coins) {
	t.bankClaims[signer.String()] = t.bankClaims[signer.String()].Add(coins...)
}

func (t *anteFundsTracker) creditBankCoins(receiver cosmos.AccAddress, coins cosmos.Coins) {
	t.bankCredits[receiver.String()] = t.bankCredits[receiver.String()].Add(coins...)
}

// claimNativeFee reserves the CACAO transaction fee that delivery charges for a
// fee-bearing node msg (set-ip-address, set-version, set-node-keys,
// set-aztec-address). Those handlers each deduct the fee in their own handler,
// so a tx carrying several of them needs one fee per msg. Claiming through the
// shared tracker is what stops them all passing on the same balance: delivery
// would pay the first and fail the rest, and a failed msg discards every msg's
// state - the fee transfers included - while the ante's sequence increment is
// already committed, leaving a repeatable free-block-space tx.
func (t *anteFundsTracker) claimNativeFee(ctx cosmos.Context, version semver.Version, signer cosmos.AccAddress) error {
	gasFee, err := common.NewCoin(common.BaseNative, anteNativeTxFee(ctx, t.k, version)).Native()
	if err != nil {
		return cosmos.ErrUnknownRequest("fail to get native gas fee")
	}
	coins := cosmos.NewCoins(gasFee)
	if !t.hasBankCoins(ctx, signer, coins) {
		return cosmos.ErrUnauthorized("not enough balance")
	}
	t.claimBankCoins(signer, coins)
	return nil
}

// tradeBalance returns the signer's trade-ledger balance for the asset minus
// what earlier msgs of the tx already claimed - mirror of
// TradeAccountManager.BalanceOf (units share of the trade unit depth)
func (t *anteFundsTracker) tradeBalance(ctx cosmos.Context, signer cosmos.AccAddress, asset common.Asset) cosmos.Uint {
	tu, err := t.k.GetTradeUnit(ctx, asset)
	if err != nil {
		return cosmos.ZeroUint()
	}
	ta, err := t.k.GetTradeAccount(ctx, signer, asset)
	if err != nil {
		return cosmos.ZeroUint()
	}
	balance := common.GetSafeShare(ta.Units, tu.Units, tu.Depth)
	claimed, ok := t.tradeClaims[t.tradeKey(signer, asset)]
	if !ok {
		return balance
	}
	return common.SafeSub(balance, claimed)
}

func (t *anteFundsTracker) claimTrade(signer cosmos.AccAddress, asset common.Asset, amount cosmos.Uint) {
	key := t.tradeKey(signer, asset)
	claimed, ok := t.tradeClaims[key]
	if !ok {
		claimed = cosmos.ZeroUint()
	}
	t.tradeClaims[key] = claimed.Add(amount)
}

func (t *anteFundsTracker) tradeKey(signer cosmos.AccAddress, asset common.Asset) string {
	return signer.String() + "/" + asset.String()
}

// anteNativeAssetFee prices the CACAO tx fee in the given asset via its
// layer-1 pool plus the NativeAssetGasAddedBps premium. It is a full mirror
// of delivery's calculateNativeAssetGasV127 (helpers.go), including the
// precision check and the 0.1%-of-pool-depth cap: skipping those caps would
// let the ante admit txs that delivery's fetchGasCoins rejects before any fee
// is deducted, re-opening the free-fail spam vector. KEEP IN SYNC with
// calculateNativeAssetGas when a new delivery version is added - and gate the
// mirror change on the network version (a new version branch here), never as
// an unconditional edit: the ante's accept/reject and store reads are
// consensus, so an ungated edit splits a mixed validator set.
func anteNativeAssetFee(ctx cosmos.Context, k keeper.Keeper, version semver.Version, asset common.Asset, nativeTxFee cosmos.Uint) (cosmos.Uint, bool) {
	pool, err := k.GetPool(ctx, asset.GetLayer1Asset())
	if err != nil || pool.BalanceCacao.IsZero() || pool.BalanceAsset.IsZero() || !pool.IsAvailable() {
		return cosmos.ZeroUint(), false
	}
	feeInAsset, err := pool.AssetRequiredForCacaoOut(nativeTxFee)
	if err != nil || feeInAsset.IsZero() {
		return cosmos.ZeroUint(), false
	}

	// precision check: the emitted CACAO for the priced fee must not deviate
	// from the target fee by more than the value of one asset unit
	emit := pool.CacaoDisbursementForAssetAdd(feeInAsset)
	maxDiff := pool.BalanceCacao.Add(pool.BalanceAsset.Sub(cosmos.OneUint())).Quo(pool.BalanceAsset)
	var diff cosmos.Uint
	if nativeTxFee.GTE(emit) {
		diff = nativeTxFee.Sub(emit)
	} else {
		diff = emit.Sub(nativeTxFee)
	}
	if diff.GT(maxDiff) {
		return cosmos.ZeroUint(), false
	}

	bps := anteConfigInt64(ctx, k, version, constants.NativeAssetGasAddedBps)
	if bps < 0 {
		bps = 0
	}
	if bps > 90000 { // sanity cap: max 10x of the normal gas fee
		bps = 90000
	}
	feeWithPremium := feeInAsset.MulUint64(uint64(bps) + 10000).QuoUint64(10000)

	// cap gas swaps at 0.1% of pool asset depth
	const maxNativeGasAssetFractionDenominator = 1000
	if feeWithPremium.MulUint64(maxNativeGasAssetFractionDenominator).GT(pool.BalanceAsset) {
		return cosmos.ZeroUint(), false
	}

	return feeWithPremium, true
}

// addSend verifies the signer covers everything SendHandler's delivery will
// require for this msg: the send amount plus the native tx fee (CACAO
// whenever the signer can pay it, mirroring delivery's fee selection, else an
// alternate native asset from the sent coins)
func (t *anteFundsTracker) addSend(ctx cosmos.Context, msg types.MsgSend) error {
	if t.k.IsChainHalted(ctx, common.BASEChain) {
		return cosmos.ErrUnknownRequest("unable to use MsgSend while chain is halted")
	}
	if len(msg.Amount) != 1 {
		return cosmos.ErrUnknownRequest("only one coin is allowed")
	}

	// delivery's validate rejects these before any fee is deducted - mirror
	// them so they cannot occupy block space for free
	if IsModuleAccAddress(t.k, msg.ToAddress) {
		return cosmos.ErrUnknownRequest("cannot use MsgSend for Module transactions, use MsgDeposit instead")
	}
	if accFounders, err := cosmos.AccAddressFromBech32(FOUNDERS); err == nil {
		if msg.FromAddress.Equals(accFounders) && msg.Amount.AmountOf(common.MayaNative.Native()).GT(cosmos.ZeroInt()) {
			return cosmos.ErrUnknownRequest("cannot send maya from founders address")
		}
	}

	signer := msg.GetSigners()[0]
	nativeTxFee := anteNativeTxFee(ctx, t.k, t.version)
	gasFee, err := common.NewCoin(common.BaseNative, nativeTxFee).Native()
	if err != nil {
		return cosmos.ErrUnknownRequest("fail to get native gas fee")
	}

	// delivery pays the fee in CACAO whenever the signer can
	if t.hasBankCoins(ctx, signer, cosmos.NewCoins(gasFee)) {
		required := cosmos.NewCoins(gasFee).Add(msg.Amount...)
		if !t.hasBankCoins(ctx, signer, required) {
			return cosmos.ErrInsufficientCoins(nil, "insufficient funds for send amount and native tx fee")
		}
		t.claimBankCoins(signer, required)
		t.creditBankCoins(msg.ToAddress, msg.Amount)
		return nil
	}

	// no CACAO for the fee - an alternate native asset from the sent coins
	if anteConfigInt64(ctx, t.k, t.version, constants.NativeAssetGasEnabled) <= 0 {
		return cosmos.ErrInsufficientCoins(nil, "insufficient funds for native tx fee")
	}
	for _, cosmosCoin := range msg.Amount {
		asset, err := common.NewAsset(strings.ToUpper(cosmosCoin.Denom))
		if err != nil {
			continue
		}
		coin := common.NewCoin(asset, cosmos.NewUintFromBigInt(cosmosCoin.Amount.BigInt()))
		// skip cacao and non-native assets
		if !coin.IsNative() || coin.Asset.IsNativeBase() {
			continue
		}
		feeInAsset, ok := anteNativeAssetFee(ctx, t.k, t.version, coin.Asset, nativeTxFee)
		if !ok {
			continue
		}
		altFee, err := common.NewCoin(coin.Asset, feeInAsset).Native()
		if err != nil {
			continue
		}
		required := cosmos.NewCoins(altFee).Add(msg.Amount...)
		if t.hasBankCoins(ctx, signer, required) {
			t.claimBankCoins(signer, required)
			t.creditBankCoins(msg.ToAddress, msg.Amount)
			return nil
		}
	}
	return cosmos.ErrInsufficientCoins(nil, "insufficient funds for send amount and native tx fee")
}

// addDeposit verifies the signer covers everything DepositHandler's delivery
// will require for this msg: the deposited amount plus the native tx fee,
// from the bank for native coins or from the trade ledger for trade assets,
// and rejects the memos delivery hard-rejects before deducting any fee
func (t *anteFundsTracker) addDeposit(ctx cosmos.Context, msg types.MsgDeposit) error {
	if t.k.IsChainHalted(ctx, common.BASEChain) {
		return cosmos.ErrUnknownRequest("unable to use MsgDeposit while chain is halted")
	}
	if len(msg.Coins) != 1 {
		return cosmos.ErrUnknownRequest("only one coin is allowed")
	}
	// ValidateBasic only checks the chain, so an invalid symbol reaches
	// Coins.Native() below and panics there
	if err := msg.Coins[0].Asset.Valid(); err != nil {
		return cosmos.ErrUnknownRequest("invalid coin: " + err.Error())
	}

	// delivery rejects outbound/internal memos before deducting any fee.
	// ParseMemo at the network version (not ParseMemoWithMAYANames, which
	// parses at the keeper's binary build version): MAYAName resolution is
	// irrelevant for the memo-type check, and the network version keeps a
	// mixed-binary validator set in agreement
	memo, _ := ParseMemo(t.version, msg.Memo) // ignore err, mirror delivery
	if memo != nil && (memo.IsOutbound() || memo.IsInternal()) {
		return cosmos.ErrUnknownRequest("cannot send inbound an outbound or internal transaction")
	}

	signer := msg.GetSigners()[0]
	coin := msg.Coins[0]
	nativeTxFee := anteNativeTxFee(ctx, t.k, t.version)
	gasFee, err := common.NewCoin(common.BaseNative, nativeTxFee).Native()
	if err != nil {
		return cosmos.ErrUnknownRequest("fail to get native gas fee")
	}
	hasCacaoFee := t.hasBankCoins(ctx, signer, cosmos.NewCoins(gasFee))

	// trade-asset deposits move funds in the trade ledger, not x/bank
	if coin.Asset.IsTradeAsset() {
		tradeAsset := coin.Asset.GetTradeAsset()
		if hasCacaoFee {
			// CACAO fee from the bank, deposit amount from the trade ledger
			if t.tradeBalance(ctx, signer, tradeAsset).LT(coin.Amount) {
				return cosmos.ErrInsufficientCoins(nil, "insufficient trade balance for deposit amount")
			}
			t.claimBankCoins(signer, cosmos.NewCoins(gasFee))
			t.claimTrade(signer, tradeAsset, coin.Amount)
			return nil
		}
		// fee paid in the trade asset itself, on top of the deposit amount
		if anteConfigInt64(ctx, t.k, t.version, constants.NativeAssetGasEnabled) <= 0 {
			return cosmos.ErrInsufficientCoins(nil, "insufficient funds for native tx fee")
		}
		feeInAsset, ok := anteNativeAssetFee(ctx, t.k, t.version, coin.Asset, nativeTxFee)
		if !ok {
			return cosmos.ErrInsufficientCoins(nil, "insufficient funds for native tx fee")
		}
		required := coin.Amount.Add(feeInAsset)
		if t.tradeBalance(ctx, signer, tradeAsset).LT(required) {
			return cosmos.ErrInsufficientCoins(nil, "insufficient trade balance for deposit amount and native tx fee")
		}
		t.claimTrade(signer, tradeAsset, required)
		return nil
	}

	// native coins move from the bank
	coins, err := msg.Coins.Native()
	if err != nil {
		return cosmos.ErrUnknownRequest("coins are not native to BASEChain")
	}
	if hasCacaoFee {
		required := cosmos.NewCoins(gasFee).Add(coins...)
		if !t.hasBankCoins(ctx, signer, required) {
			return cosmos.ErrInsufficientCoins(nil, "insufficient funds for deposit amount and native tx fee")
		}
		t.claimBankCoins(signer, required)
		return nil
	}
	// no CACAO for the fee - an alternate native asset from the deposited coins
	if anteConfigInt64(ctx, t.k, t.version, constants.NativeAssetGasEnabled) <= 0 {
		return cosmos.ErrInsufficientCoins(nil, "insufficient funds for native tx fee")
	}
	for _, c := range msg.Coins {
		// skip cacao and non-native assets
		if !c.IsNative() || c.Asset.IsNativeBase() {
			continue
		}
		feeInAsset, ok := anteNativeAssetFee(ctx, t.k, t.version, c.Asset, nativeTxFee)
		if !ok {
			continue
		}
		altFee, nativeErr := common.NewCoin(c.Asset, feeInAsset).Native()
		if nativeErr != nil {
			continue
		}
		required := cosmos.NewCoins(altFee).Add(coins...)
		if t.hasBankCoins(ctx, signer, required) {
			t.claimBankCoins(signer, required)
			return nil
		}
	}
	return cosmos.ErrInsufficientCoins(nil, "insufficient funds for deposit amount and native tx fee")
}

// InfiniteGasDecorator uses an infinite gas meter to prevent out-of-gas
// panics mid-delivery and to free users and bifrost from gas estimation.
//
// It does NOT make gas consumption consensus-free: the infinite meter still
// accumulates, baseapp reports its total as the DeliverTx GasUsed, and
// tendermint merkleizes GasUsed into LastResultsHash. Any change that alters
// the store-access pattern of a tx-delivery path - including this ante -
// diverges GasUsed across binaries and splits the chain even when the
// resulting state is identical, so ALL such changes must be gated on the
// network version like any other consensus change.
//
// Transactions carrying an IBC message keep the finite gas meter set by
// SetUpContextDecorator, so IBC execution stays gas bounded - see AnteHandle.
type InfiniteGasDecorator struct {
	keeper keeper.Keeper
}

func NewInfiniteGasDecorator(keeper keeper.Keeper) InfiniteGasDecorator {
	return InfiniteGasDecorator{
		keeper: keeper,
	}
}

func (d InfiniteGasDecorator) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (newCtx sdk.Context, err error) {
	version, hasVersion := d.keeper.GetVersionWithCtx(ctx)
	if !hasVersion || version.LT(anteHandlerActivationVersion) {
		return next(ctx, tx, simulate)
	}
	// ibc-go is pinned and never modified here, so it does not need the
	// exemption and stays gas bounded on the finite meter. Mixing the two is
	// rejected outright: letting one IBC msg pull mayachain delivery onto the
	// finite meter would restore the out-of-gas divergence this decorator
	// exists to prevent, and an IBC msg moves balances the funds tracker does
	// not account for.
	hasIBC, hasNonIBC := false, false
	for _, msg := range tx.GetMsgs() {
		if isIBCMsg(msg) {
			hasIBC = true
		} else {
			hasNonIBC = true
		}
	}
	if hasIBC && hasNonIBC {
		return ctx, cosmos.ErrUnknownRequest("cannot mix IBC and non-IBC messages in one transaction")
	}
	if hasIBC {
		return next(ctx, tx, simulate)
	}
	ctx = ctx.WithGasMeter(sdk.NewInfiniteGasMeter())
	return next(ctx, tx, simulate)
}
