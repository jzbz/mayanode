package mayachain

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type DummyGasManager struct{}

func NewDummyGasManager() *DummyGasManager {
	return &DummyGasManager{}
}

func (m *DummyGasManager) BeginBlock(mgr Manager) {}
func (m *DummyGasManager) EndBlock(ctx cosmos.Context, keeper keeper.Keeper, eventManager EventManager) {
}
func (m *DummyGasManager) AddGasAsset(_ common.Asset, gas common.Gas, increaseTxCount bool) {}
func (m *DummyGasManager) SubGas(gas common.Gas)                                            {}
func (m *DummyGasManager) AddGas(gas common.Gas)                                            {}
func (m *DummyGasManager) GetGas() common.Gas                                               { return nil }
func (m *DummyGasManager) ProcessGas(ctx cosmos.Context, keeper keeper.Keeper)              {}
func (m *DummyGasManager) GetAssetOutboundFee(ctx cosmos.Context, asset common.Asset, inRune bool) (cosmos.Uint, error) {
	return cosmos.ZeroUint(), nil
}

func (m *DummyGasManager) GetFeeDeprecated(ctx cosmos.Context, chain common.Chain, _ common.Asset) cosmos.Uint {
	return cosmos.ZeroUint()
}

func (m *DummyGasManager) CalcOutboundFeeMultiplier(ctx cosmos.Context, targetSurplusRune, gasSpentRune, gasWithheldRune, maxMultiplier, minMultiplier cosmos.Uint) cosmos.Uint {
	return cosmos.ZeroUint()
}

func (m *DummyGasManager) GetGasDetails(ctx cosmos.Context, chain common.Chain) (common.Coin, int64, error) {
	switch {
	case chain.Equals(common.BNBChain):
		return common.NewCoin(common.BNBAsset, bnbSingleTxFee), 1, nil
	case chain.Equals(common.BTCChain):
		return common.NewCoin(common.BTCAsset, cosmos.NewUint(1000)), 1, nil
	case chain.Equals(common.ETHChain):
		return common.NewCoin(common.ETHAsset, cosmos.NewUint(37500)), 1, nil
	}
	return common.NoCoin, 1, errKaboom
}

func (m *DummyGasManager) GetMaxGas(ctx cosmos.Context, chain common.Chain) (common.Coin, error) {
	maxGasCoin, _, err := m.GetGasDetails(ctx, chain)
	return maxGasCoin, err
}

func (m *DummyGasManager) GetGasRate(ctx cosmos.Context, chain common.Chain) cosmos.Uint {
	_, gasRate, _ := m.GetGasDetails(ctx, chain)
	return cosmos.NewUint(uint64(gasRate))
}

func (gm *DummyGasManager) GetNetworkFee(ctx cosmos.Context, chain common.Chain) (NetworkFee, error) {
	return types.NetworkFee{}, nil
}
