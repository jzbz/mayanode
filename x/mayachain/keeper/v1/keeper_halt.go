package keeperv1

import (
	"fmt"
	"strings"

	"github.com/blang/semver"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
)

var WhitelistedArbs = []string{ // treasury addresses
	"maya1a7gg93dgwlulsrqf6qtage985ujhpu068zllw7",
	"thor1a7gg93dgwlulsrqf6qtage985ujhpu0684pncw",
	"bc1qztdn5395243l3zwskwdxaghgrgs8swy5fjrhls",
	"0xef1c6f153afaf86424fd984728d32535902f1c3d",
	"bnb13sjakc98xrjz4we6d8a546xvlvrzver3pdfhap",
}

var WhitelistedArbsV107 = []string{ // treasury addresses
	"maya1a7gg93dgwlulsrqf6qtage985ujhpu068zllw7",
	"thor1a7gg93dgwlulsrqf6qtage985ujhpu0684pncw",
	"bc1qztdn5395243l3zwskwdxaghgrgs8swy5fjrhls",
	"0xef1c6f153afaf86424fd984728d32535902f1c3d",
	"bnb13sjakc98xrjz4we6d8a546xvlvrzver3pdfhap",
	"XmjZcjdymUo79tJikPJxKQWQuRVbcqkFp5",
	"kujira1a7gg93dgwlulsrqf6qtage985ujhpu06s66sqm",
}

func (k KVStore) getWhitelistedArbs(ctx cosmos.Context) []string {
	_ = ctx
	version := k.GetVersion()
	if version.GTE(semver.MustParse("1.107.0")) {
		return WhitelistedArbsV107
	}

	return WhitelistedArbs
}

// isTradingHalt is to check the given msg against the key value store to decide it can be processed
// if trade is halt across all chain , then the message should be refund
// if trade for the target chain is halt , then the message should be refund as well
// isTradingHalt has been used in two handlers , thus put it here
func (k KVStore) IsTradingHalt(ctx cosmos.Context, msg cosmos.Msg) bool {
	switch m := msg.(type) {
	case *MsgSwap:
		for _, raw := range k.getWhitelistedArbs(ctx) {
			address, err := common.NewAddress(strings.TrimSpace(raw), k.GetVersion())
			if err != nil {
				ctx.Logger().Error("fail to parse address for trading halt check", "address", raw, "error", err)
				continue
			}
			if address.Equals(m.Tx.FromAddress) {
				return false
			}
		}
		source := common.EmptyChain
		sourceAsset := common.EmptyAsset
		if len(m.Tx.Coins) > 0 {
			sourceAsset = m.Tx.Coins[0].Asset
			source = sourceAsset.GetLayer1Asset().Chain
		}
		target := m.TargetAsset.GetLayer1Asset().Chain
		targetAsset := m.TargetAsset
		if !sourceAsset.IsEmpty() && k.IsPoolTradingHalted(ctx, sourceAsset) {
			ctx.Logger().Info("trading is halted for source asset", "asset", sourceAsset.String())
			return true
		}
		if !targetAsset.IsEmpty() && k.IsPoolTradingHalted(ctx, targetAsset) {
			ctx.Logger().Info("trading is halted for target asset", "asset", targetAsset.String())
			return true
		}

		return k.IsChainTradingHalted(ctx, source) || k.IsChainTradingHalted(ctx, target) || k.IsGlobalTradingHalted(ctx)
	case *MsgAddLiquidity:
		if k.IsPoolTradingHalted(ctx, m.Asset) {
			ctx.Logger().Info("trading is halted for asset", "asset", m.Asset.String())
			return true
		}
		return k.IsChainTradingHalted(ctx, m.Asset.Chain) || k.IsGlobalTradingHalted(ctx)
	default:
		return k.IsGlobalTradingHalted(ctx)
	}
}

// isGlobalTradingHalted check whether trading has been halt at global level
func (k KVStore) IsGlobalTradingHalted(ctx cosmos.Context) bool {
	if k.RagnarokInProgress(ctx) {
		return true
	}
	haltTrading, err := k.GetMimir(ctx, "HaltTrading")
	return err == nil && haltTrading > 0 && haltTrading < ctx.BlockHeight()
}

// IsChainTradingHalted check whether trading on the given chain is halted
func (k KVStore) IsChainTradingHalted(ctx cosmos.Context, chain common.Chain) bool {
	mimirKey := fmt.Sprintf("Halt%sTrading", chain)
	haltChainTrading, err := k.GetMimir(ctx, mimirKey)
	if err == nil && (haltChainTrading > 0 && haltChainTrading < ctx.BlockHeight()) {
		ctx.Logger().Info("trading is halt", "chain", chain)
		return true
	}
	// further to check whether the chain is halted
	return k.IsChainHalted(ctx, chain)
}

func (k KVStore) IsChainHalted(ctx cosmos.Context, chain common.Chain) bool {
	haltChain, err := k.GetMimir(ctx, "HaltChainGlobal")
	if err == nil && (haltChain > 0 && haltChain < ctx.BlockHeight()) {
		ctx.Logger().Info("global is halt")
		return true
	}

	haltChain, err = k.GetMimir(ctx, "NodePauseChainGlobal")
	if err == nil && haltChain > ctx.BlockHeight() {
		ctx.Logger().Info("node global is halt")
		return true
	}

	haltMimirKey := fmt.Sprintf("Halt%sChain", chain)
	haltChain, err = k.GetMimir(ctx, haltMimirKey)
	if err == nil && (haltChain > 0 && haltChain < ctx.BlockHeight()) {
		ctx.Logger().Info("chain is halt via admin or double-spend check", "chain", chain)
		return true
	}

	solvencyHaltMimirKey := fmt.Sprintf("SolvencyHalt%sChain", chain)
	haltChain, err = k.GetMimir(ctx, solvencyHaltMimirKey)
	if err == nil && (haltChain > 0 && haltChain < ctx.BlockHeight()) {
		ctx.Logger().Info("chain is halt via solvency check", "chain", chain)
		return true
	}
	return false
}

func (k KVStore) IsPoolTradingHalted(ctx cosmos.Context, asset common.Asset) bool {
	mimirKey := fmt.Sprintf("HaltTrading-%s", asset.MimirString())
	haltPoolTrading, err := k.GetMimir(ctx, mimirKey)
	if err == nil && (haltPoolTrading > 0 && haltPoolTrading < ctx.BlockHeight()) {
		ctx.Logger().Info("pool trading is halt", "asset", asset.String())
		return true
	}
	return false
}

func (k KVStore) IsLPPaused(ctx cosmos.Context, chain common.Chain) bool {
	// check if global LP is paused
	pauseLPGlobal, err := k.GetMimir(ctx, "PauseLP")
	if err == nil && pauseLPGlobal > 0 && pauseLPGlobal < ctx.BlockHeight() {
		return true
	}

	var pauseLP int64
	pauseLP, err = k.GetMimir(ctx, fmt.Sprintf("PauseLP%s", chain))
	if err == nil && pauseLP > 0 && pauseLP < ctx.BlockHeight() {
		ctx.Logger().Info("chain has paused LP actions", "chain", chain)
		return true
	}
	return false
}

func (k KVStore) IsChurningHalted(ctx cosmos.Context) bool {
	haltChurning, err := k.GetMimir(ctx, "HaltChurning")
	if err == nil && haltChurning > 0 && haltChurning <= ctx.BlockHeight() {
		return true
	}
	return false
}
