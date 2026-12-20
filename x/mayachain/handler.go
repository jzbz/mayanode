package mayachain

import (
	"fmt"
	"strings"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/x/auth/legacy/legacytx"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/common/tokenlist"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
)

// MsgHandler is an interface expect all handler to implement
type MsgHandler interface {
	Run(ctx cosmos.Context, msg cosmos.Msg) (*cosmos.Result, error)
}

// NewExternalHandler returns a handler for "thorchain" type messages.
func NewExternalHandler(mgr Manager) cosmos.Handler {
	return func(ctx cosmos.Context, msg cosmos.Msg) (*cosmos.Result, error) {
		ctx = ctx.WithEventManager(cosmos.NewEventManager())
		if mgr.GetVersion().LT(semver.MustParse("1.90.0")) {
			_ = mgr.Keeper().GetLowestActiveVersion(ctx) // TODO: remove me on hard fork
		}
		handlerMap := getHandlerMapping(mgr)
		legacyMsg, ok := msg.(legacytx.LegacyMsg)
		if !ok {
			return nil, cosmos.ErrUnknownRequest("unknown message type")
		}
		h, ok := handlerMap[legacyMsg.Type()]
		if !ok {
			errMsg := fmt.Sprintf("Unrecognized thorchain Msg type: %v", legacyMsg.Type())
			return nil, cosmos.ErrUnknownRequest(errMsg)
		}
		result, err := h.Run(ctx, msg)
		if err != nil {
			return nil, err
		}
		if result == nil {
			result = &cosmos.Result{}
		}
		if len(ctx.EventManager().Events()) > 0 {
			result.Events = ctx.EventManager().ABCIEvents()
		}
		return result, nil
	}
}

func getHandlerMapping(mgr Manager) map[string]MsgHandler {
	return getHandlerMappingV65(mgr)
}

func getHandlerMappingV65(mgr Manager) map[string]MsgHandler {
	// New arch handlers
	m := make(map[string]MsgHandler)

	// consensus handlers
	m[MsgTssPool{}.Type()] = NewTssHandler(mgr)
	m[MsgObservedTxIn{}.Type()] = NewObservedTxInHandler(mgr)
	m[MsgObservedTxOut{}.Type()] = NewObservedTxOutHandler(mgr)
	m[MsgTssKeysignFail{}.Type()] = NewTssKeysignHandler(mgr)
	m[MsgErrataTx{}.Type()] = NewErrataTxHandler(mgr)
	m[MsgBan{}.Type()] = NewBanHandler(mgr)
	m[MsgNetworkFee{}.Type()] = NewNetworkFeeHandler(mgr)
	m[MsgSolvency{}.Type()] = NewSolvencyHandler(mgr)
	m[MsgExInfo{}.Type()] = NewExInfoHandler(mgr)
	m[MsgForgiveSlash{}.Type()] = NewForgiveSlashHandler(mgr)

	// cli handlers (non-consensus)
	m[MsgMimir{}.Type()] = NewMimirHandler(mgr)
	m[MsgSetNodeKeys{}.Type()] = NewSetNodeKeysHandler(mgr)
	m[MsgSetAztecAddress{}.Type()] = NewSetAztecAddressHandler(mgr)
	m[MsgSetVersion{}.Type()] = NewVersionHandler(mgr)
	m[MsgSetIPAddress{}.Type()] = NewIPAddressHandler(mgr)
	m[MsgNodePauseChain{}.Type()] = NewNodePauseChainHandler(mgr)

	// native handlers (non-consensus)
	m[MsgSend{}.Type()] = NewSendHandler(mgr)
	m[MsgDeposit{}.Type()] = NewDepositHandler(mgr)
	return m
}

// NewInternalHandler returns a handler for "thorchain" internal type messages.
func NewInternalHandler(mgr Manager) cosmos.Handler {
	return func(ctx cosmos.Context, msg cosmos.Msg) (*cosmos.Result, error) {
		version := mgr.GetVersion()
		if version.LT(semver.MustParse("1.90.0")) {
			version = mgr.Keeper().GetLowestActiveVersion(ctx) // TODO remove me on hard fork
		}
		handlerMap := getInternalHandlerMapping(mgr)
		legacyMsg, ok := msg.(legacytx.LegacyMsg)
		if !ok {
			return nil, cosmos.ErrUnknownRequest("invalid message type")
		}
		h, ok := handlerMap[legacyMsg.Type()]
		if !ok {
			errMsg := fmt.Sprintf("Unrecognized thorchain Msg type: %v", legacyMsg.Type())
			return nil, cosmos.ErrUnknownRequest(errMsg)
		}
		if version.GTE(semver.MustParse("1.88.1")) {
			// CacheContext() returns a context which caches all changes and only forwards
			// to the underlying context when commit() is called. Call commit() only when
			// the handler succeeds, otherwise return error and the changes will be discarded.
			// On commit, cached events also have to be explicitly emitted.
			cacheCtx, commit := ctx.CacheContext()
			res, err := h.Run(cacheCtx, msg)
			if err == nil {
				// Success, commit the cached changes and events
				commit()
				ctx.EventManager().EmitEvents(cacheCtx.EventManager().Events())
			}
			return res, err
		}
		return h.Run(ctx, msg)
	}
}

func getInternalHandlerMapping(mgr Manager) map[string]MsgHandler {
	version := mgr.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.129.0")):
		return getInternalHandlerMappingV129(mgr)
	case version.GTE(semver.MustParse("1.123.0")): // trade-accounts
		return getInternalHandlerMappingV123(mgr)
	case version.GTE(semver.MustParse("1.118.0")):
		return getInternalHandlerMappingV118(mgr)
	default:
		return getInternalHandlerMappingV1(mgr)
	}
}

func getInternalHandlerMappingV129(mgr Manager) map[string]MsgHandler {
	// New arch handlers
	m := make(map[string]MsgHandler)
	m[MsgOutboundTx{}.Type()] = NewOutboundTxHandler(mgr)
	m[MsgYggdrasil{}.Type()] = NewYggdrasilHandler(mgr)
	m[MsgSwap{}.Type()] = NewSwapHandler(mgr)
	m[MsgReserveContributor{}.Type()] = NewReserveContributorHandler(mgr)
	m[MsgBond{}.Type()] = NewBondHandler(mgr)
	m[MsgUnBond{}.Type()] = NewUnBondHandler(mgr)
	m[MsgReBond{}.Type()] = NewReBondHandler(mgr)
	m[MsgLeave{}.Type()] = NewLeaveHandler(mgr)
	m[MsgDonate{}.Type()] = NewDonateHandler(mgr)
	m[MsgWithdrawLiquidity{}.Type()] = NewWithdrawLiquidityHandler(mgr)
	m[MsgAddLiquidity{}.Type()] = NewAddLiquidityHandler(mgr)
	m[MsgRefundTx{}.Type()] = NewRefundHandler(mgr)
	m[MsgMigrate{}.Type()] = NewMigrateHandler(mgr)
	m[MsgRagnarok{}.Type()] = NewRagnarokHandler(mgr)
	m[MsgNoOp{}.Type()] = NewNoOpHandler(mgr)
	m[MsgConsolidate{}.Type()] = NewConsolidateHandler(mgr)
	m[MsgManageMAYAName{}.Type()] = NewManageMAYANameHandler(mgr)
	m[MsgForgiveSlash{}.Type()] = NewForgiveSlashHandler(mgr)
	m[MsgCacaoPoolDeposit{}.Type()] = NewCacaoPoolDepositHandler(mgr)
	m[MsgCacaoPoolWithdraw{}.Type()] = NewCacaoPoolWithdrawHandler(mgr)
	m[MsgTradeAccountDeposit{}.Type()] = NewTradeAccountDepositHandler(mgr)
	m[MsgTradeAccountWithdrawal{}.Type()] = NewTradeAccountWithdrawalHandler(mgr)
	return m
}

func getMsgSwapFromMemo(memo SwapMemo, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	if memo.Destination.IsEmpty() {
		memo.Destination = tx.Tx.FromAddress
	}
	return NewMsgSwap(tx.Tx, memo.GetAsset(), memo.Destination, memo.SlipLimit, memo.AffiliateAddress, memo.AffiliateBasisPoints, memo.GetDexAggregator(), memo.GetDexTargetAddress(), memo.GetDexTargetLimit(), memo.GetOrderType(), memo.GetStreamQuantity(), memo.GetStreamInterval(), signer), nil
}

func getMsgWithdrawFromMemo(memo WithdrawLiquidityMemo, tx ObservedTx, signer cosmos.AccAddress, version semver.Version) (cosmos.Msg, error) {
	withdrawAmount := cosmos.NewUint(MaxWithdrawBasisPoints)
	if !memo.GetAmount().IsZero() {
		withdrawAmount = memo.GetAmount()
	}
	fromAddress := tx.Tx.FromAddress
	pairAddress := memo.GetPairAddress()
	if !fromAddress.IsChain(common.BASEChain, version) && !pairAddress.Equals(common.NoAddress) && pairAddress.IsChain(common.BASEChain, version) {
		fromAddress = pairAddress
	}
	return NewMsgWithdrawLiquidity(tx.Tx, fromAddress, withdrawAmount, memo.GetAsset(), memo.GetWithdrawalAsset(), signer), nil
}

func getMsgAddLiquidityFromMemo(ctx cosmos.Context, memo AddLiquidityMemo, tx ObservedTx, signer cosmos.AccAddress, tier int64) (cosmos.Msg, error) {
	// Extract the Rune amount and the asset amount from the transaction. At least one of them must be
	// nonzero. If THORNode saw two types of coins, one of them must be the asset coin.
	runeCoin := tx.Tx.Coins.GetCoin(common.BaseAsset())
	assetCoin := tx.Tx.Coins.GetCoin(memo.GetAsset())

	var runeAddr common.Address
	var assetAddr common.Address
	if tx.Tx.Chain.Equals(common.BASEChain) {
		runeAddr = tx.Tx.FromAddress
		assetAddr = memo.GetDestination()
	} else {
		runeAddr = memo.GetDestination()
		assetAddr = tx.Tx.FromAddress
	}
	// in case we are providing native rune and another native asset
	if memo.GetAsset().Chain.Equals(common.BASEChain) {
		assetAddr = runeAddr
	}

	return NewMsgAddLiquidity(tx.Tx, memo.GetAsset(), runeCoin.Amount, assetCoin.Amount, runeAddr, assetAddr, memo.AffiliateAddress, memo.AffiliateBasisPoints, signer, tier), nil
}

func getMsgDonateFromMemo(memo DonateMemo, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	runeCoin := tx.Tx.Coins.GetCoin(common.BaseAsset())
	assetCoin := tx.Tx.Coins.GetCoin(memo.GetAsset())
	return NewMsgDonate(tx.Tx, memo.GetAsset(), runeCoin.Amount, assetCoin.Amount, signer), nil
}

func getMsgRefundFromMemo(memo RefundMemo, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	return NewMsgRefundTx(tx, memo.GetTxID(), signer), nil
}

func getMsgOutboundFromMemo(memo OutboundMemo, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	return NewMsgOutboundTx(tx, memo.GetTxID(), signer), nil
}

func getMsgMigrateFromMemo(memo MigrateMemo, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	return NewMsgMigrate(tx, memo.GetBlockHeight(), signer), nil
}

func getMsgRagnarokFromMemo(memo RagnarokMemo, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	return NewMsgRagnarok(tx, memo.GetBlockHeight(), signer), nil
}

func getMsgLeaveFromMemo(memo LeaveMemo, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	return NewMsgLeave(tx.Tx, memo.GetAccAddress(), signer), nil
}

func getMsgBondFromMemo(memo BondMemo, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	coin := tx.Tx.Coins.GetCoin(common.BaseAsset())
	return NewMsgBond(tx.Tx, memo.GetAccAddress(), coin.Amount, tx.Tx.FromAddress, memo.BondProviderAddress, signer, memo.NodeOperatorFee, memo.Asset, memo.Units), nil
}

func getMsgUnbondFromMemo(memo UnbondMemo, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	return NewMsgUnBond(tx.Tx, memo.GetAccAddress(), tx.Tx.FromAddress, memo.BondProviderAddress, signer, memo.Asset, memo.Units), nil
}

func getMsgRebondFromMemo(memo RebondMemo, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	return NewMsgReBond(tx.Tx, memo.GetNodeAddress(), memo.GetNewProviderAddress(), signer, memo.Asset, memo.Units), nil
}

func getMsgManageMAYANameFromMemo(memo ManageMAYANameMemo, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	if len(tx.Tx.Coins) == 0 {
		return nil, fmt.Errorf("transaction must have rune in it")
	}
	return NewMsgManageMAYAName(memo.Name, memo.Chain, memo.Address, tx.Tx.Coins[0], memo.Expire, memo.PreferredAsset, memo.AffiliateBps, memo.SubaffiliateBps, memo.SubaffiliateName, memo.Owner, signer), nil
}

func getMsgForgiveSlashFromMemo(memo ForgiveSlashMemo, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	return NewMsgForgiveSlash(memo.Blocks, memo.ForgiveAddress, signer), nil
}

func processOneTxIn(ctx cosmos.Context, version semver.Version, keeper keeper.Keeper, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	switch {
	case version.GTE(semver.MustParse("1.129.0")): // rebond
		return processOneTxInV129(ctx, keeper, tx, signer)
	case version.GTE(semver.MustParse("1.123.0")): // trade-accounts
		return processOneTxInV123(ctx, keeper, tx, signer)
	case version.GTE(semver.MustParse("1.118.0")):
		return processOneTxInV118(ctx, keeper, tx, signer)
	case version.GTE(semver.MustParse("0.63.0")):
		return processOneTxInV63(ctx, keeper, tx, signer)
	}
	return nil, errBadVersion
}

func processOneTxInV129(ctx cosmos.Context, keeper keeper.Keeper, tx ObservedTx, signer cosmos.AccAddress) (cosmos.Msg, error) {
	if len(tx.Tx.Coins) != 1 {
		return nil, cosmos.ErrInvalidCoins("only send 1 coins per message")
	}

	memo, err := ParseMemoWithMAYANames(ctx, keeper, tx.Tx.Memo)
	if err != nil {
		ctx.Logger().Error("fail to parse memo", "error", err)
		return nil, err
	}
	// THORNode should not have one tx across chain, if it is cross chain it should be separate tx
	var newMsg cosmos.Msg
	// interpret the memo and initialize a corresponding msg event
	switch m := memo.(type) {
	case AddLiquidityMemo:
		m.Asset = fuzzyAssetMatch(ctx, keeper, m.Asset)
		newMsg, err = getMsgAddLiquidityFromMemo(ctx, m, tx, signer, m.Tier)
	case WithdrawLiquidityMemo:
		m.Asset = fuzzyAssetMatch(ctx, keeper, m.Asset)
		newMsg, err = getMsgWithdrawFromMemo(m, tx, signer, keeper.GetVersion())
	case SwapMemo:
		m.Asset = fuzzyAssetMatch(ctx, keeper, m.Asset)
		m.DexTargetAddress = externalAssetMatch(keeper.GetVersion(), m.Asset.GetChain(), m.DexTargetAddress)
		newMsg, err = getMsgSwapFromMemo(m, tx, signer)
	case DonateMemo:
		m.Asset = fuzzyAssetMatch(ctx, keeper, m.Asset)
		newMsg, err = getMsgDonateFromMemo(m, tx, signer)
	case RefundMemo:
		newMsg, err = getMsgRefundFromMemo(m, tx, signer)
	case OutboundMemo:
		newMsg, err = getMsgOutboundFromMemo(m, tx, signer)
	case MigrateMemo:
		newMsg, err = getMsgMigrateFromMemo(m, tx, signer)
	case BondMemo:
		newMsg, err = getMsgBondFromMemo(m, tx, signer)
	case UnbondMemo:
		newMsg, err = getMsgUnbondFromMemo(m, tx, signer)
	case RebondMemo:
		newMsg, err = getMsgRebondFromMemo(m, tx, signer)
	case RagnarokMemo:
		newMsg, err = getMsgRagnarokFromMemo(m, tx, signer)
	case LeaveMemo:
		newMsg, err = getMsgLeaveFromMemo(m, tx, signer)
	case YggdrasilFundMemo:
		newMsg = NewMsgYggdrasil(tx.Tx, tx.ObservedPubKey, m.GetBlockHeight(), true, tx.Tx.Coins, signer)
	case YggdrasilReturnMemo:
		newMsg = NewMsgYggdrasil(tx.Tx, tx.ObservedPubKey, m.GetBlockHeight(), false, tx.Tx.Coins, signer)
	case ReserveMemo:
		res := NewReserveContributor(tx.Tx.FromAddress, tx.Tx.Coins.GetCoin(common.BaseAsset()).Amount)
		newMsg = NewMsgReserveContributor(tx.Tx, res, signer)
	case NoOpMemo:
		newMsg = NewMsgNoOp(tx, signer, m.Action)
	case ConsolidateMemo:
		newMsg = NewMsgConsolidate(tx, signer)
	case ManageMAYANameMemo:
		newMsg, err = getMsgManageMAYANameFromMemo(m, tx, signer)
	case ForgiveSlashMemo:
		newMsg, err = getMsgForgiveSlashFromMemo(m, tx, signer)
	case CacaoPoolDepositMemo:
		newMsg = NewMsgCacaoPoolDeposit(signer, tx.Tx)
	case CacaoPoolWithdrawMemo:
		newMsg = NewMsgCacaoPoolWithdraw(signer, tx.Tx, m.GetBasisPts(), m.GetAffiliateBasisPoints())
	case TradeAccountDepositMemo:
		coin := tx.Tx.Coins[0]
		newMsg = NewMsgTradeAccountDeposit(coin.Asset, coin.Amount, m.GetAccAddress(), signer, tx.Tx)
	case TradeAccountWithdrawalMemo:
		coin := tx.Tx.Coins[0]
		newMsg = NewMsgTradeAccountWithdrawal(coin.Asset, coin.Amount, m.GetAddress(), signer, tx.Tx)
	default:
		return nil, errInvalidMemo
	}

	if err != nil {
		return newMsg, err
	}
	// MsgAddLiquidity, MsgSwap, MsgSetAztecAddress & MsgManageMAYAName has a new version of validateBasic
	version := keeper.GetVersion()
	switch m := newMsg.(type) {
	case *MsgAddLiquidity:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgSwap:
		switch {
		case keeper.GetVersion().GTE(semver.MustParse("1.112.0")):
			return newMsg, m.ValidateBasicV112(keeper.GetVersion())
		case keeper.GetVersion().GTE(semver.MustParse("0.63.0")):
			return newMsg, m.ValidateBasicV63(keeper.GetVersion())
		default:
			return newMsg, m.ValidateBasic()
		}
	case *MsgSetAztecAddress:
		switch {
		case version.GTE(semver.MustParse("1.108.0")):
			return newMsg, m.ValidateBasicV108(version)
		default:
			return newMsg, m.ValidateBasic()
		}
	case *MsgManageMAYAName:
		return newMsg, validateManageMAYANameBasicVersioned(m, version)
	case *MsgTradeAccountWithdrawal:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgBond:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgDeposit:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgDonate:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgTssKeysignFail:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgYggdrasil:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgConsolidate:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgMigrate:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgNoOp:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgObservedTxIn:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgObservedTxOut:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgRagnarok:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgRefundTx:
		return newMsg, m.ValidateBasicVersioned(version)
	case *MsgOutboundTx:
		return newMsg, m.ValidateBasicVersioned(version)
	}
	return newMsg, newMsg.ValidateBasic()
}

func validateManageMAYANameBasicVersioned(msg *MsgManageMAYAName, version semver.Version) error {
	switch {
	case version.GTE(semver.MustParse("1.135.0")):
		return msg.ValidateBasicV135(version)
	case version.GTE(semver.MustParse("1.112.0")):
		return msg.ValidateBasicV112(version)
	case version.GTE(semver.MustParse("1.108.0")):
		return msg.ValidateBasicV108(version)
	default:
		return msg.ValidateBasic()
	}
}

func fuzzyAssetMatch(ctx cosmos.Context, keeper keeper.Keeper, asset common.Asset) common.Asset {
	version := keeper.GetVersion()
	switch {
	case version.GTE(semver.MustParse("1.123.0")): // trade-accounts
		return fuzzyAssetMatchV123(ctx, keeper, asset)
	case version.GTE(semver.MustParse("1.83.0")):
		return fuzzyAssetMatchV83(ctx, keeper, asset)
	default:
		return fuzzyAssetMatchV1(ctx, keeper, asset)
	}
}

func fuzzyAssetMatchV123(ctx cosmos.Context, keeper keeper.Keeper, origAsset common.Asset) common.Asset {
	asset := origAsset.GetLayer1Asset()
	// if its already an exact match, return it immediately
	if keeper.PoolExist(ctx, asset.GetLayer1Asset()) {
		return origAsset
	}

	matches := make(Pools, 0)

	iterator := keeper.GetPoolIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var pool Pool
		if err := keeper.Cdc().Unmarshal(iterator.Value(), &pool); err != nil {
			ctx.Logger().Error("fail to fetch pool", "asset", asset, "err", err)
			continue
		}

		// check chain match
		if !asset.Chain.Equals(pool.Asset.Chain) {
			continue
		}

		// check ticker match
		if !asset.Ticker.Equals(pool.Asset.Ticker) {
			continue
		}

		// check symbol
		parts := strings.Split(asset.Symbol.String(), "-")
		// check if no symbol given (ie "USDT" or "USDT-")
		if len(parts) < 2 || strings.EqualFold(parts[1], "") {
			matches = append(matches, pool)
			continue
		}

		if strings.HasSuffix(strings.ToLower(pool.Asset.Symbol.String()), strings.ToLower(parts[1])) {
			matches = append(matches, pool)
			continue
		}
	}

	// if we found no matches, return the argument given
	if len(matches) == 0 {
		return origAsset
	}

	// find the deepest pool
	winner := NewPool()
	for _, pool := range matches {
		if winner.BalanceCacao.LT(pool.BalanceCacao) {
			winner = pool
		}
	}

	// Since the Chain and Ticker must already match, replace just the Symbol with the winner's,
	// keeping other fields like Synth and Trade the same as the original.
	origAsset.Symbol = winner.Asset.Symbol
	return origAsset
}

func externalAssetMatch(version semver.Version, chain common.Chain, hint string) string {
	switch {
	case version.GTE(semver.MustParse("1.136.0")): // TRON
		return externalAssetMatchV136(version, chain, hint)
	case version.GTE(semver.MustParse("1.111.0")):
		return externalAssetMatchV111(version, chain, hint)
	case version.GTE(semver.MustParse("1.95.0")):
		return externalAssetMatchV95(version, chain, hint)
	case version.GTE(semver.MustParse("1.93.0")):
		return externalAssetMatchV93(version, chain, hint)
	default:
		return hint
	}
}

// externalAssetMatchV136 adds the TRON TRC20 list.
func externalAssetMatchV136(version semver.Version, chain common.Chain, hint string) string {
	if len(hint) == 0 {
		return hint
	}
	tokenAddresses := []string{}
	switch {
	case chain.IsEVM():
		for _, token := range tokenlist.GetEVMTokenList(chain, version).Tokens {
			tokenAddresses = append(tokenAddresses, token.Address)
		}
	case chain == common.XRDChain:
		for _, token := range tokenlist.GetRadixTokenList(version) {
			tokenAddresses = append(tokenAddresses, token.Address)
		}
	case chain == common.TRONChain:
		for _, token := range tokenlist.GetTRONTokenList(version).Tokens {
			tokenAddresses = append(tokenAddresses, token.Address)
		}
	}
	uniqueMatchedToken := findUniqueItemBySuffixIgnoreCase(tokenAddresses, hint)
	// if we only have one match, lets go with it, otherwise leave the
	// user's input alone. It may still work, if it doesn't, should get the
	// gas asset instead of the erc20 desired.
	if len(uniqueMatchedToken) == 0 {
		return hint
	} else {
		return uniqueMatchedToken
	}
}

// Returns a unique item from a list matched by suffix.
// Returns an empty string is there aren't any matches or if there's more than 1 match.
func findUniqueItemBySuffixIgnoreCase(items []string, suffix string) string {
	suffixLowerCase := strings.ToLower(suffix)
	matches := []string{}
	for _, item := range items {
		if strings.HasSuffix(strings.ToLower(item), suffixLowerCase) {
			matches = append(matches, item)
			if len(matches) > 1 {
				break
			}
		}
	}
	if len(matches) == 1 {
		return matches[0]
	}
	return ""
}
