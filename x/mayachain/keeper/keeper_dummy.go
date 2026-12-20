package keeper

import (
	"errors"
	"fmt"
	"strings"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/simapp"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	ibctransfertypes "github.com/cosmos/ibc-go/v2/modules/apps/transfer/types"
	"github.com/tendermint/tendermint/libs/log"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	kvTypes "gitlab.com/mayachain/mayanode/x/mayachain/keeper/types"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

var kaboom = errors.New("Kaboom!!!")

type KVStoreDummy struct{}

func (k KVStoreDummy) Cdc() codec.BinaryCodec                  { return simapp.MakeTestEncodingConfig().Marshaler }
func (k KVStoreDummy) CoinKeeper() bankkeeper.Keeper           { return bankkeeper.BaseKeeper{} }
func (k KVStoreDummy) AccountKeeper() authkeeper.AccountKeeper { return authkeeper.AccountKeeper{} }
func (k KVStoreDummy) Logger(ctx cosmos.Context) log.Logger {
	return ctx.Logger().With("module", fmt.Sprintf("x/%s", ModuleName))
}

func (k KVStoreDummy) GetVersion() semver.Version { return semver.MustParse("9999999.0.0") }
func (k KVStoreDummy) GetVersionWithCtx(ctx cosmos.Context) (semver.Version, bool) {
	return semver.MustParse("9999999.0.0"), true
}
func (k KVStoreDummy) SetVersionWithCtx(ctx cosmos.Context, v semver.Version) {}

func (k KVStoreDummy) GetKey(_ cosmos.Context, prefix kvTypes.DbPrefix, key string) string {
	return fmt.Sprintf("%s/1/%s", prefix, key)
}

func (k KVStoreDummy) GetStoreVersion(ctx cosmos.Context) int64           { return 1 }
func (k KVStoreDummy) SetStoreVersion(ctx cosmos.Context, ver int64)      {}
func (k KVStoreDummy) GetStorePatchVersion(ctx cosmos.Context) int64      { return 0 }
func (k KVStoreDummy) SetStorePatchVersion(ctx cosmos.Context, ver int64) {}

func (k KVStoreDummy) GetRuneBalanceOfModule(ctx cosmos.Context, moduleName string) cosmos.Uint {
	return cosmos.ZeroUint()
}

func (k KVStoreDummy) GetBalanceOfModule(ctx cosmos.Context, moduleName, denom string) cosmos.Uint {
	return cosmos.ZeroUint()
}

func (k KVStoreDummy) SendFromModuleToModule(ctx cosmos.Context, from, to string, coins common.Coins) error {
	return kaboom
}

func (k KVStoreDummy) SendCoins(ctx cosmos.Context, from, to cosmos.AccAddress, coins cosmos.Coins) error {
	return kaboom
}

func (k KVStoreDummy) AddCoins(ctx cosmos.Context, _ cosmos.AccAddress, coins cosmos.Coins) error {
	return kaboom
}

func (k KVStoreDummy) SendFromAccountToModule(ctx cosmos.Context, from cosmos.AccAddress, to string, coins common.Coins) error {
	return kaboom
}

func (k KVStoreDummy) SendFromModuleToAccount(ctx cosmos.Context, from string, to cosmos.AccAddress, coins common.Coins) error {
	return kaboom
}

func (k KVStoreDummy) MintToModule(ctx cosmos.Context, module string, coin common.Coin) error {
	return kaboom
}

func (k KVStoreDummy) BurnFromModule(ctx cosmos.Context, module string, coin common.Coin) error {
	return kaboom
}

func (k KVStoreDummy) MintAndSendToAccount(ctx cosmos.Context, to cosmos.AccAddress, coin common.Coin) error {
	return kaboom
}

func (k KVStoreDummy) GetModuleAddress(module string) (common.Address, error) {
	return "", kaboom
}

func (k KVStoreDummy) GetModuleAccAddress(module string) cosmos.AccAddress {
	return nil
}

func (k KVStoreDummy) GetAccount(ctx cosmos.Context, addr cosmos.AccAddress) cosmos.Account {
	return nil
}

func (k KVStoreDummy) GetBalance(ctx cosmos.Context, addr cosmos.AccAddress) cosmos.Coins {
	return nil
}

func (k KVStoreDummy) HasCoins(ctx cosmos.Context, addr cosmos.AccAddress, coins cosmos.Coins) bool {
	return false
}

func (k KVStoreDummy) SetLastSignedHeight(_ cosmos.Context, _ int64) error { return kaboom }
func (k KVStoreDummy) GetLastSignedHeight(_ cosmos.Context) (int64, error) {
	return 0, kaboom
}

func (k KVStoreDummy) SetLastChainHeight(_ cosmos.Context, _ common.Chain, _ int64) error {
	return kaboom
}

func (k KVStoreDummy) GetLastChainHeight(_ cosmos.Context, _ common.Chain) (int64, error) {
	return 0, kaboom
}

func (k KVStoreDummy) GetLastChainHeights(ctx cosmos.Context) (map[common.Chain]int64, error) {
	return nil, kaboom
}

func (k KVStoreDummy) GetCACAOPool(ctx cosmos.Context) (CACAOPool, error) {
	return CACAOPool{}, kaboom
}

func (k KVStoreDummy) SetCACAOPool(ctx cosmos.Context, rp CACAOPool) {}

func (k KVStoreDummy) GetCACAOProvider(ctx cosmos.Context, addr cosmos.AccAddress) (CACAOProvider, error) {
	return CACAOProvider{}, kaboom
}
func (k KVStoreDummy) SetCACAOProvider(ctx cosmos.Context, rp CACAOProvider)       {}
func (k KVStoreDummy) GetCACAOProviderIterator(ctx cosmos.Context) cosmos.Iterator { return nil }
func (k KVStoreDummy) RemoveCACAOProvider(ctx cosmos.Context, rp CACAOProvider)    {}

func (k KVStoreDummy) GetTradeAccount(ctx cosmos.Context, addr cosmos.AccAddress, asset common.Asset) (TradeAccount, error) {
	return TradeAccount{}, kaboom
}
func (k KVStoreDummy) SetTradeAccount(ctx cosmos.Context, record TradeAccount)    {}
func (k KVStoreDummy) RemoveTradeAccount(ctx cosmos.Context, record TradeAccount) {}
func (k KVStoreDummy) GetTradeAccountIterator(ctx cosmos.Context) cosmos.Iterator { return nil }
func (k KVStoreDummy) GetTradeAccountIteratorWithAddress(ctx cosmos.Context, addr cosmos.AccAddress) cosmos.Iterator {
	return nil
}

func (k KVStoreDummy) GetTradeUnit(ctx cosmos.Context, asset common.Asset) (TradeUnit, error) {
	return TradeUnit{}, kaboom
}
func (k KVStoreDummy) SetTradeUnit(ctx cosmos.Context, unit TradeUnit)         {}
func (k KVStoreDummy) GetTradeUnitIterator(ctx cosmos.Context) cosmos.Iterator { return nil }

func (k KVStoreDummy) GetRagnarokBlockHeight(_ cosmos.Context) (int64, error) {
	return 0, kaboom
}
func (k KVStoreDummy) SetRagnarokBlockHeight(_ cosmos.Context, _ int64) {}
func (k KVStoreDummy) GetRagnarokNth(_ cosmos.Context) (int64, error) {
	return 0, kaboom
}
func (k KVStoreDummy) SetRagnarokNth(_ cosmos.Context, _ int64) {}
func (k KVStoreDummy) GetRagnarokPending(_ cosmos.Context) (int64, error) {
	return 0, kaboom
}
func (k KVStoreDummy) SetRagnarokPending(_ cosmos.Context, _ int64) {}
func (k KVStoreDummy) RagnarokInProgress(_ cosmos.Context) bool     { return false }
func (k KVStoreDummy) GetRagnarokWithdrawPosition(ctx cosmos.Context) (RagnarokWithdrawPosition, error) {
	return RagnarokWithdrawPosition{}, kaboom
}
func (k KVStoreDummy) SetRagnarokWithdrawPosition(_tx cosmos.Context, _ RagnarokWithdrawPosition) {}

// SetPoolRagnarokStart set pool ragnarok start block height
func (k KVStoreDummy) SetPoolRagnarokStart(ctx cosmos.Context, asset common.Asset) {}

// GetPoolRagnarokStart get pool ragnarok start block height
func (k KVStoreDummy) GetPoolRagnarokStart(ctx cosmos.Context, asset common.Asset) (int64, error) {
	return 0, kaboom
}

// DeletePoolRagnarokStart deletes the pool ragnarok start block height
func (k KVStoreDummy) DeletePoolRagnarokStart(ctx cosmos.Context, asset common.Asset) {}

// IsRagnarok returns whether any provided asset (or its gas asset) is in ragnarok
func (k KVStoreDummy) IsRagnarok(ctx cosmos.Context, assets []common.Asset) bool {
	return false
}

func (k KVStoreDummy) GetPoolBalances(_ cosmos.Context, _, _ common.Asset) (cosmos.Uint, cosmos.Uint) {
	return cosmos.ZeroUint(), cosmos.ZeroUint()
}

func (k KVStoreDummy) GetPoolIterator(_ cosmos.Context) cosmos.Iterator {
	return NewDummyIterator()
}
func (k KVStoreDummy) SetPoolData(_ cosmos.Context, _ common.Asset, _ PoolStatus) {}
func (k KVStoreDummy) GetPoolDataIterator(_ cosmos.Context) cosmos.Iterator {
	return NewDummyIterator()
}
func (k KVStoreDummy) EnableAPool(_ cosmos.Context) {}

func (k KVStoreDummy) GetPool(_ cosmos.Context, _ common.Asset) (Pool, error) {
	return Pool{}, kaboom
}
func (k KVStoreDummy) GetPools(_ cosmos.Context) (Pools, error)        { return nil, kaboom }
func (k KVStoreDummy) SetPool(_ cosmos.Context, _ Pool) error          { return kaboom }
func (k KVStoreDummy) PoolExist(_ cosmos.Context, _ common.Asset) bool { return false }
func (k KVStoreDummy) RemovePool(_ cosmos.Context, _ common.Asset)     {}

func (k KVStoreDummy) SetPoolLUVI(ctx cosmos.Context, asset common.Asset, luvi cosmos.Uint) {}
func (k KVStoreDummy) GetPoolLUVI(ctx cosmos.Context, asset common.Asset) (cosmos.Uint, error) {
	return cosmos.ZeroUint(), kaboom
}

func (k KVStoreDummy) GetStreamingSwapIterator(ctx cosmos.Context) cosmos.Iterator { return nil }
func (k KVStoreDummy) SetStreamingSwap(ctx cosmos.Context, _ StreamingSwap)        {}
func (k KVStoreDummy) GetStreamingSwap(ctx cosmos.Context, _ common.TxID) (StreamingSwap, error) {
	return StreamingSwap{}, kaboom
}
func (k KVStoreDummy) StreamingSwapExists(ctx cosmos.Context, _ common.TxID) bool { return false }
func (k KVStoreDummy) RemoveStreamingSwap(ctx cosmos.Context, _ common.TxID)      {}

func (k KVStoreDummy) GetLiquidityProviderIterator(_ cosmos.Context, _ common.Asset) cosmos.Iterator {
	return nil
}

func (k KVStoreDummy) GetLiquidityProvider(_ cosmos.Context, _ common.Asset, _ common.Address) (LiquidityProvider, error) {
	return LiquidityProvider{}, kaboom
}

func (k KVStoreDummy) GetLiquidityAuctionTier(_ cosmos.Context, _ common.Address) (int64, error) {
	return 0, nil
}

func (k KVStoreDummy) GetLiquidityProviderByAssets(_ cosmos.Context, _ common.Assets, _ common.Address) (LiquidityProviders, error) {
	return []LiquidityProvider{
		{},
	}, kaboom
}

func (k KVStoreDummy) SetLiquidityProvider(_ cosmos.Context, _ LiquidityProvider) {}
func (k KVStoreDummy) SetLiquidityAuctionTier(_ cosmos.Context, _ common.Address, _ int64) error {
	return nil
}

func (k KVStoreDummy) SetLiquidityProviders(_ cosmos.Context, _ LiquidityProviders)  {}
func (k KVStoreDummy) RemoveLiquidityProvider(_ cosmos.Context, _ LiquidityProvider) {}
func (k KVStoreDummy) GetTotalSupply(ctx cosmos.Context, asset common.Asset) cosmos.Uint {
	return cosmos.ZeroUint()
}

func (k KVStoreDummy) TotalActiveValidators(_ cosmos.Context) (int, error) { return 0, kaboom }
func (k KVStoreDummy) ListValidatorsWithBond(_ cosmos.Context) (NodeAccounts, error) {
	return nil, kaboom
}

func (k KVStoreDummy) ListValidatorsByStatus(_ cosmos.Context, _ NodeStatus) (NodeAccounts, error) {
	return nil, kaboom
}

func (k KVStoreDummy) ListValidatorsByStatuses(_ cosmos.Context, _ ...NodeStatus) (NodeAccounts, error) {
	return nil, kaboom
}

func (k KVStoreDummy) ListActiveValidators(_ cosmos.Context) (NodeAccounts, error) {
	return nil, kaboom
}

func (k KVStoreDummy) GetLowestActiveVersion(_ cosmos.Context) semver.Version {
	return semver.Version{
		Major: 0,
		Minor: 1,
		Patch: 0,
	}
}
func (k KVStoreDummy) GetMinJoinVersion(_ cosmos.Context) semver.Version   { return semver.Version{} }
func (k KVStoreDummy) GetMinJoinVersionV1(_ cosmos.Context) semver.Version { return semver.Version{} }
func (k KVStoreDummy) GetNodeAccount(_ cosmos.Context, _ cosmos.AccAddress) (NodeAccount, error) {
	return NodeAccount{}, kaboom
}

func (k KVStoreDummy) GetNodeAccountByPubKey(_ cosmos.Context, _ common.PubKey) (NodeAccount, error) {
	return NodeAccount{}, kaboom
}

func (k KVStoreDummy) SetNodeAccount(_ cosmos.Context, _ NodeAccount) error { return kaboom }
func (k KVStoreDummy) EnsureNodeKeysUnique(_ cosmos.Context, _ string, _ common.PubKeySet) error {
	return kaboom
}

func (k KVStoreDummy) EnsureAztecAddressUnique(_ cosmos.Context, _ common.Address) error {
	return kaboom
}
func (k KVStoreDummy) GetNodeAccountIterator(_ cosmos.Context) cosmos.Iterator { return nil }

func (k KVStoreDummy) GetNodeAccountSlashPoints(_ cosmos.Context, _ cosmos.AccAddress) (int64, error) {
	return 0, kaboom
}
func (k KVStoreDummy) SetNodeAccountSlashPoints(_ cosmos.Context, _ cosmos.AccAddress, _ int64) {}
func (k KVStoreDummy) ResetNodeAccountSlashPoints(_ cosmos.Context, _ cosmos.AccAddress)        {}
func (k KVStoreDummy) IncNodeAccountSlashPoints(_ cosmos.Context, _ cosmos.AccAddress, _ int64) error {
	return kaboom
}

func (k KVStoreDummy) GetIBCTransferParams(ctx cosmos.Context) ibctransfertypes.Params {
	return ibctransfertypes.Params{}
}
func (k KVStoreDummy) SetIBCTransferParams(ctx cosmos.Context, params ibctransfertypes.Params) {}

func (k KVStoreDummy) DecNodeAccountSlashPoints(_ cosmos.Context, _ cosmos.AccAddress, _ int64) error {
	return kaboom
}

func (k KVStoreDummy) GetNodeAccountSlashUnitsByAsset(_ cosmos.Context, addr cosmos.AccAddress, _ common.Asset) (int64, error) {
	return 0, kaboom
}

func (k KVStoreDummy) SetNodeAccountSlashUnitsByAsset(_ cosmos.Context, addr cosmos.AccAddress, asset common.Asset, units int64) {
}

func (k KVStoreDummy) GetNodeAccountJail(ctx cosmos.Context, addr cosmos.AccAddress) (Jail, error) {
	return Jail{}, kaboom
}

func (k KVStoreDummy) SetNodeAccountJail(ctx cosmos.Context, addr cosmos.AccAddress, height int64, reason string) error {
	return kaboom
}

func (k KVStoreDummy) ReleaseNodeAccountFromJail(ctx cosmos.Context, addr cosmos.AccAddress) error {
	return kaboom
}
func (k KVStoreDummy) SetBondProviders(ctx cosmos.Context, _ BondProviders) error { return kaboom }
func (k KVStoreDummy) GetBondProviders(ctx cosmos.Context, _ cosmos.AccAddress) (BondProviders, error) {
	return BondProviders{}, kaboom
}

func (k KVStoreDummy) GetObservingAddresses(_ cosmos.Context) ([]cosmos.AccAddress, error) {
	return nil, kaboom
}

func (k KVStoreDummy) AddObservingAddresses(_ cosmos.Context, _ []cosmos.AccAddress) error {
	return kaboom
}
func (k KVStoreDummy) ClearObservingAddresses(_ cosmos.Context)                      {}
func (k KVStoreDummy) SetObservedTxInVoter(_ cosmos.Context, _ ObservedTxVoter)      {}
func (k KVStoreDummy) GetObservedTxInVoterIterator(_ cosmos.Context) cosmos.Iterator { return nil }
func (k KVStoreDummy) GetObservedTxInVoter(_ cosmos.Context, _ common.TxID) (ObservedTxVoter, error) {
	return ObservedTxVoter{}, kaboom
}
func (k KVStoreDummy) SetObservedTxOutVoter(_ cosmos.Context, _ ObservedTxVoter)      {}
func (k KVStoreDummy) GetObservedTxOutVoterIterator(_ cosmos.Context) cosmos.Iterator { return nil }
func (k KVStoreDummy) GetObservedTxOutVoter(_ cosmos.Context, _ common.TxID) (ObservedTxVoter, error) {
	return ObservedTxVoter{}, kaboom
}
func (k KVStoreDummy) SetObservedLink(ctx cosmos.Context, _, _ common.TxID) {}
func (k KVStoreDummy) GetObservedLink(ctx cosmos.Context, inhash common.TxID) []common.TxID {
	return nil
}
func (k KVStoreDummy) SetTssVoter(_ cosmos.Context, _ TssVoter)             {}
func (k KVStoreDummy) GetTssVoterIterator(_ cosmos.Context) cosmos.Iterator { return nil }
func (k KVStoreDummy) GetTssVoter(_ cosmos.Context, _ string) (TssVoter, error) {
	return TssVoter{}, kaboom
}

func (k KVStoreDummy) GetKeygenBlock(_ cosmos.Context, _ int64) (KeygenBlock, error) {
	return KeygenBlock{}, kaboom
}
func (k KVStoreDummy) SetKeygenBlock(_ cosmos.Context, _ KeygenBlock)          {}
func (k KVStoreDummy) GetKeygenBlockIterator(_ cosmos.Context) cosmos.Iterator { return nil }
func (k KVStoreDummy) GetTxOut(_ cosmos.Context, _ int64) (*TxOut, error)      { return nil, kaboom }
func (k KVStoreDummy) GetTxOutValue(_ cosmos.Context, _ int64) (cosmos.Uint, cosmos.Uint, error) {
	return cosmos.ZeroUint(), cosmos.ZeroUint(), kaboom
}
func (k KVStoreDummy) SetTxOut(_ cosmos.Context, _ *TxOut) error                { return kaboom }
func (k KVStoreDummy) AppendTxOut(_ cosmos.Context, _ int64, _ TxOutItem) error { return kaboom }
func (k KVStoreDummy) ClearTxOut(_ cosmos.Context, _ int64) error               { return kaboom }
func (k KVStoreDummy) GetTxOutIterator(_ cosmos.Context) cosmos.Iterator        { return nil }

func (k KVStoreDummy) SetUnrescheduledOutbound(_ cosmos.Context, _ int64, _ int, _ TxOutItem) {}
func (k KVStoreDummy) RemoveUnrescheduledOutbound(_ cosmos.Context, _ int64, _ int)           {}
func (k KVStoreDummy) GetUnrescheduledOutbounds(_ cosmos.Context) []UnrescheduledOutbound {
	return nil
}

func (k KVStoreDummy) PruneMalformedUnrescheduledOutbounds(_ cosmos.Context) ([]UnrescheduledOutbound, int) {
	return nil, 0
}
func (k KVStoreDummy) SetLackSigningHeight(_ cosmos.Context, _ int64)      {}
func (k KVStoreDummy) GetLackSigningHeight(_ cosmos.Context) (int64, bool) { return 0, false }

func (k KVStoreDummy) AddToLiquidityFees(_ cosmos.Context, _ common.Asset, _ cosmos.Uint) error {
	return kaboom
}

func (k KVStoreDummy) GetTotalLiquidityFees(_ cosmos.Context, _ uint64) (cosmos.Uint, error) {
	return cosmos.ZeroUint(), kaboom
}

func (k KVStoreDummy) GetPoolLiquidityFees(_ cosmos.Context, _ uint64, _ common.Asset) (cosmos.Uint, error) {
	return cosmos.ZeroUint(), kaboom
}

func (k KVStoreDummy) GetRollingPoolLiquidityFee(ctx cosmos.Context, asset common.Asset) (uint64, error) {
	return 0, kaboom
}

func (k KVStoreDummy) ResetRollingPoolLiquidityFee(ctx cosmos.Context, asset common.Asset) {}

func (k KVStoreDummy) GetChains(_ cosmos.Context) (common.Chains, error)  { return nil, kaboom }
func (k KVStoreDummy) SetChains(_ cosmos.Context, _ common.Chains)        {}
func (k KVStoreDummy) GetVaultIterator(_ cosmos.Context) cosmos.Iterator  { return nil }
func (k KVStoreDummy) VaultExists(_ cosmos.Context, _ common.PubKey) bool { return false }
func (k KVStoreDummy) VaultExistsV129(_ cosmos.Context, _ common.PubKey, _ common.Chain) bool {
	return false
}

func (k KVStoreDummy) FindPubKeyOfAddress(_ cosmos.Context, _ common.Address, _ common.Chain) (common.PubKey, error) {
	return common.EmptyPubKey, kaboom
}
func (k KVStoreDummy) SetVault(_ cosmos.Context, _ Vault) error { return kaboom }
func (k KVStoreDummy) GetVault(_ cosmos.Context, _ common.PubKey) (Vault, error) {
	return Vault{}, kaboom
}

func (k KVStoreDummy) GetVaultV129(_ cosmos.Context, _ common.PubKey, _ common.Chain) (Vault, error) {
	return Vault{}, kaboom
}
func (k KVStoreDummy) GetAsgardVaults(_ cosmos.Context) (Vaults, error) { return nil, kaboom }
func (k KVStoreDummy) GetAsgardVaultsByStatus(_ cosmos.Context, _ VaultStatus) (Vaults, error) {
	return nil, kaboom
}

func (k KVStoreDummy) RemoveFromAsgardIndex(ctx cosmos.Context, pubkey common.PubKey) error {
	return kaboom
}

func (k KVStoreDummy) GetLeastSecure(_ cosmos.Context, _ Vaults, _ int64) Vault  { return Vault{} }
func (k KVStoreDummy) GetMostSecure(_ cosmos.Context, _ Vaults, _ int64) Vault   { return Vault{} }
func (k KVStoreDummy) SortBySecurity(_ cosmos.Context, _ Vaults, _ int64) Vaults { return nil }
func (k KVStoreDummy) GetPendingOutbounds(_ cosmos.Context, _ common.Asset) []TxOutItem {
	return nil
}

func (k KVStoreDummy) GetPendingOutboundsByChain(_ cosmos.Context, _ common.Chain) []TxOutItem {
	return nil
}
func (k KVStoreDummy) DeleteVault(_ cosmos.Context, _ common.PubKey) error { return kaboom }

func (k KVStoreDummy) HasValidVaultPools(_ cosmos.Context) (bool, error)         { return false, kaboom }
func (k KVStoreDummy) AddPoolFeeToReserve(_ cosmos.Context, _ cosmos.Uint) error { return kaboom }
func (k KVStoreDummy) AddBondFeeToReserve(_ cosmos.Context, _ cosmos.Uint) error { return kaboom }
func (k KVStoreDummy) GetNetwork(_ cosmos.Context) (Network, error)              { return Network{}, kaboom }
func (k KVStoreDummy) SetNetwork(_ cosmos.Context, _ Network) error              { return kaboom }

func (k KVStoreDummy) GetPOL(_ cosmos.Context) (ProtocolOwnedLiquidity, error) {
	return ProtocolOwnedLiquidity{}, kaboom
}

func (k KVStoreDummy) SetPOL(_ cosmos.Context, _ ProtocolOwnedLiquidity) error {
	return kaboom
}

func (k KVStoreDummy) GetPOLReserveDeposit(_ cosmos.Context, _ common.Asset) (POLReserveDeposit, error) {
	return POLReserveDeposit{}, kaboom
}

func (k KVStoreDummy) SetPOLReserveDeposit(_ cosmos.Context, _ POLReserveDeposit) error {
	return kaboom
}

func (k KVStoreDummy) GetPOLReserveDepositIterator(_ cosmos.Context) cosmos.Iterator { return nil }

func (k KVStoreDummy) IsPOLReserveEligiblePool(_ cosmos.Context, _ common.Asset) bool {
	return false
}

func (k KVStoreDummy) AddPOLReserveCycleFee(_ cosmos.Context, _ common.Asset, _ uint64) {}

func (k KVStoreDummy) RotatePOLReserveCycleFee(_ cosmos.Context, _ common.Asset) {}

func (k KVStoreDummy) GetPOLReserveEffectiveFee(_ cosmos.Context, _ common.Asset) (uint64, error) {
	return 0, kaboom
}

func (k KVStoreDummy) AddAffiliateLiquidityFee(_ cosmos.Context, _ string, _ cosmos.Uint) error {
	return kaboom
}

func (k KVStoreDummy) GetAffiliateLiquidityFees(_ cosmos.Context) []AffiliateLiquidityFee {
	return nil
}

func (k KVStoreDummy) DeleteAffiliateLiquidityFees(_ cosmos.Context) {}

func (k KVStoreDummy) SetTssKeysignFailVoter(_ cosmos.Context, tss TssKeysignFailVoter) {
}

func (k KVStoreDummy) GetTssKeysignFailVoterIterator(_ cosmos.Context) cosmos.Iterator {
	return nil
}

func (k KVStoreDummy) GetTssKeysignFailVoter(_ cosmos.Context, _ string) (TssKeysignFailVoter, error) {
	return TssKeysignFailVoter{}, kaboom
}

func (k KVStoreDummy) GetGas(_ cosmos.Context, _ common.Asset) ([]cosmos.Uint, error) {
	return nil, kaboom
}
func (k KVStoreDummy) SetGas(_ cosmos.Context, _ common.Asset, _ []cosmos.Uint) {}
func (k KVStoreDummy) GetGasIterator(ctx cosmos.Context) cosmos.Iterator        { return nil }

func (k KVStoreDummy) SetErrataTxVoter(_ cosmos.Context, _ ErrataTxVoter)        {}
func (k KVStoreDummy) GetErrataTxVoterIterator(_ cosmos.Context) cosmos.Iterator { return nil }
func (k KVStoreDummy) GetErrataTxVoter(_ cosmos.Context, _ common.TxID, _ common.Chain) (ErrataTxVoter, error) {
	return ErrataTxVoter{}, kaboom
}
func (k KVStoreDummy) SetBanVoter(_ cosmos.Context, _ BanVoter) {}
func (k KVStoreDummy) GetBanVoter(_ cosmos.Context, _ cosmos.AccAddress) (BanVoter, error) {
	return BanVoter{}, kaboom
}

func (k KVStoreDummy) GetBanVoterIterator(ctx cosmos.Context) cosmos.Iterator {
	return nil
}
func (k KVStoreDummy) SetForgiveSlashVoter(_ cosmos.Context, _ ForgiveSlashVoter) {}
func (k KVStoreDummy) GetForgiveSlashVoter(_ cosmos.Context, _ cosmos.AccAddress) (ForgiveSlashVoter, error) {
	return ForgiveSlashVoter{}, kaboom
}

func (k KVStoreDummy) AddToOutboundFeeWithheldCacao(ctx cosmos.Context, outAsset common.Asset, withheld cosmos.Uint) error {
	return kaboom
}

func (k KVStoreDummy) AddToOutboundFeeSpentCacao(ctx cosmos.Context, outAsset common.Asset, spent cosmos.Uint) error {
	return kaboom
}

func (k KVStoreDummy) GetOutboundFeeWithheldCacao(ctx cosmos.Context, outAsset common.Asset) (cosmos.Uint, error) {
	return cosmos.ZeroUint(), kaboom
}

func (k KVStoreDummy) GetOutboundFeeWithheldCacaoIterator(ctx cosmos.Context) cosmos.Iterator {
	return nil
}

func (k KVStoreDummy) GetOutboundFeeSpentCacao(ctx cosmos.Context, outAsset common.Asset) (cosmos.Uint, error) {
	return cosmos.ZeroUint(), kaboom
}

func (k KVStoreDummy) GetOutboundFeeSpentCacaoIterator(ctx cosmos.Context) cosmos.Iterator {
	return nil
}

func (k KVStoreDummy) SetSwapQueueItem(ctx cosmos.Context, msg MsgSwap, i int) error { return kaboom }
func (k KVStoreDummy) GetSwapQueueIterator(ctx cosmos.Context) cosmos.Iterator       { return nil }
func (k KVStoreDummy) RemoveSwapQueueItem(ctx cosmos.Context, _ common.TxID, _ int)  {}
func (k KVStoreDummy) GetSwapQueueItem(ctx cosmos.Context, txID common.TxID, _ int) (MsgSwap, error) {
	return MsgSwap{}, kaboom
}

func (k KVStoreDummy) HasSwapQueueItem(ctx cosmos.Context, txID common.TxID, _ int) bool {
	return false
}
func (k KVStoreDummy) SetOrderBookItem(ctx cosmos.Context, msg MsgSwap) error      { return kaboom }
func (k KVStoreDummy) GetOrderBookItemIterator(ctx cosmos.Context) cosmos.Iterator { return nil }
func (k KVStoreDummy) RemoveOrderBookItem(ctx cosmos.Context, _ common.TxID) error {
	return kaboom
}

func (k KVStoreDummy) GetOrderBookItem(ctx cosmos.Context, txID common.TxID) (MsgSwap, error) {
	return MsgSwap{}, kaboom
}

func (k KVStoreDummy) HasOrderBookItem(ctx cosmos.Context, txID common.TxID) bool { return false }
func (k KVStoreDummy) GetOrderBookIndexIterator(_ cosmos.Context, _ types.OrderType, _, _ common.Asset) cosmos.Iterator {
	return nil
}

func (k KVStoreDummy) SetOrderBookIndex(_ cosmos.Context, _ MsgSwap) error {
	return kaboom
}

func (k KVStoreDummy) GetOrderBookIndex(_ cosmos.Context, _ MsgSwap) (common.TxIDs, error) {
	return nil, kaboom
}

func (k KVStoreDummy) HasOrderBookIndex(_ cosmos.Context, _ MsgSwap) (bool, error) {
	return false, kaboom
}

func (k KVStoreDummy) RemoveOrderBookIndex(_ cosmos.Context, _ MsgSwap) error {
	return kaboom
}

func (k KVStoreDummy) SetOrderBookProcessor(ctx cosmos.Context, record []bool) error {
	return kaboom
}

// GetOrderBookProcessor - get a list of asset pairs to process
func (k KVStoreDummy) GetOrderBookProcessor(ctx cosmos.Context) ([]bool, error) {
	return nil, kaboom
}

func (k KVStoreDummy) GetMimir(_ cosmos.Context, key string) (int64, error) { return -1, kaboom }
func (k KVStoreDummy) GetMimirWithRef(_ cosmos.Context, template, key string) (int64, error) {
	return 0, kaboom
}
func (k KVStoreDummy) SetMimir(_ cosmos.Context, key string, value int64) {}
func (k KVStoreDummy) GetNodeMimirs(ctx cosmos.Context, key string) (NodeMimirs, error) {
	return NodeMimirs{}, kaboom
}

func (k KVStoreDummy) SetNodeMimir(_ cosmos.Context, key string, value int64, acc cosmos.AccAddress) error {
	return kaboom
}
func (k KVStoreDummy) DeleteNodeMimirs(_ cosmos.Context, key string) {}
func (k KVStoreDummy) PurgeOperationalNodeMimirs(_ cosmos.Context)   {}
func (k KVStoreDummy) DeleteNodeMimir(_ cosmos.Context, key string, acc cosmos.AccAddress) error {
	return kaboom
}
func (k KVStoreDummy) SetAdminMimirLock(_ cosmos.Context, key string)          {}
func (k KVStoreDummy) HasAdminMimirLock(_ cosmos.Context, key string) bool     { return false }
func (k KVStoreDummy) DeleteAdminMimirLock(_ cosmos.Context, key string)       {}
func (k KVStoreDummy) DeleteMimir(_ cosmos.Context, key string) error          { return kaboom }
func (k KVStoreDummy) GetMimirIterator(ctx cosmos.Context) cosmos.Iterator     { return nil }
func (k KVStoreDummy) GetNodeMimirIterator(ctx cosmos.Context) cosmos.Iterator { return nil }
func (k KVStoreDummy) GetNodePauseChain(ctx cosmos.Context, acc cosmos.AccAddress) int64 {
	return int64(-1)
}
func (k KVStoreDummy) SetNodePauseChain(ctx cosmos.Context, acc cosmos.AccAddress) {}
func (k KVStoreDummy) IsOperationalMimir(key string) bool {
	key = strings.ToUpper(key)
	// Simplified representation.
	return strings.Contains(key, "HALT") || strings.Contains(key, "PAUSE")
}

func (k KVStoreDummy) GetNetworkFee(ctx cosmos.Context, chain common.Chain) (NetworkFee, error) {
	return NetworkFee{}, kaboom
}

func (k KVStoreDummy) SaveNetworkFee(ctx cosmos.Context, chain common.Chain, networkFee NetworkFee) error {
	return kaboom
}

func (k KVStoreDummy) GetNetworkFeeIterator(ctx cosmos.Context) cosmos.Iterator {
	return nil
}

func (k KVStoreDummy) SetObservedNetworkFeeVoter(ctx cosmos.Context, networkFeeVoter ObservedNetworkFeeVoter) {
}

func (k KVStoreDummy) GetObservedNetworkFeeVoterIterator(ctx cosmos.Context, chain common.Chain) cosmos.Iterator {
	return nil
}

func (k KVStoreDummy) GetObservedNetworkFeeVoter(ctx cosmos.Context, height int64, chain common.Chain, rate int64) (ObservedNetworkFeeVoter, error) {
	return ObservedNetworkFeeVoter{}, nil
}

func (k KVStoreDummy) SetLastObserveHeight(ctx cosmos.Context, chain common.Chain, address cosmos.AccAddress, height int64) error {
	return kaboom
}

func (k KVStoreDummy) GetLastObserveHeight(ctx cosmos.Context, address cosmos.AccAddress) (map[common.Chain]int64, error) {
	return nil, kaboom
}

func (k KVStoreDummy) ForceSetLastObserveHeight(ctx cosmos.Context, chain common.Chain, address cosmos.AccAddress, height int64) error {
	return kaboom
}

func (k KVStoreDummy) ForceSetLastChainHeight(ctx cosmos.Context, chain common.Chain, height int64) error {
	return kaboom
}

func (k KVStoreDummy) SetTssKeygenMetric(_ cosmos.Context, metric *TssKeygenMetric) {
}

func (k KVStoreDummy) GetTssKeygenMetric(_ cosmos.Context, key common.PubKey) (*TssKeygenMetric, error) {
	return nil, kaboom
}

func (k KVStoreDummy) SetTssKeysignMetric(_ cosmos.Context, metric *TssKeysignMetric) {
}

func (k KVStoreDummy) GetTssKeysignMetric(_ cosmos.Context, txID common.TxID) (*TssKeysignMetric, error) {
	return nil, kaboom
}

func (k KVStoreDummy) GetLatestTssKeysignMetric(_ cosmos.Context) (*TssKeysignMetric, error) {
	return nil, kaboom
}
func (k KVStoreDummy) SetChainContract(ctx cosmos.Context, cc ChainContract) {}
func (k KVStoreDummy) GetChainContract(ctx cosmos.Context, chain common.Chain) (ChainContract, error) {
	return ChainContract{}, kaboom
}

func (k KVStoreDummy) GetChainContractIterator(ctx cosmos.Context) cosmos.Iterator {
	return nil
}

func (k KVStoreDummy) GetChainContracts(ctx cosmos.Context, chains common.Chains) []ChainContract {
	return nil
}
func (k KVStoreDummy) SetSolvencyVoter(_ cosmos.Context, _ SolvencyVoter) {}
func (k KVStoreDummy) GetSolvencyVoter(_ cosmos.Context, _ common.TxID, _ common.Chain) (SolvencyVoter, error) {
	return SolvencyVoter{}, kaboom
}

func (k KVStoreDummy) SetHaltChainExInfoVoter(_ cosmos.Context, _ HaltChainExInfoVoter) {}
func (k KVStoreDummy) GetHaltChainExInfoVoter(_ cosmos.Context, _ common.TxID, _ int64, _ common.Chain) (HaltChainExInfoVoter, error) {
	return HaltChainExInfoVoter{}, kaboom
}

func (k KVStoreDummy) MAYANameExists(ctx cosmos.Context, _ string) bool { return false }
func (k KVStoreDummy) GetMAYAName(ctx cosmos.Context, _ string) (MAYAName, error) {
	return MAYAName{}, kaboom
}

func (k KVStoreDummy) GetMAYANameRecord(ctx cosmos.Context, _ string) (MAYAName, error) {
	return MAYAName{}, kaboom
}

func (k KVStoreDummy) IsModuleAccount(_ cosmos.Context, _ cosmos.AccAddress) bool {
	return false
}
func (k KVStoreDummy) SetMAYAName(ctx cosmos.Context, name MAYAName)          {}
func (k KVStoreDummy) GetMAYANameIterator(ctx cosmos.Context) cosmos.Iterator { return nil }

func (k KVStoreDummy) DeleteMAYAName(ctx cosmos.Context, _ string) error { return kaboom }

func (k KVStoreDummy) SetAffiliateCollector(_ cosmos.Context, _ AffiliateFeeCollector) {}
func (k KVStoreDummy) GetAffiliateCollector(_ cosmos.Context, _ string) (AffiliateFeeCollector, error) {
	return AffiliateFeeCollector{}, kaboom
}

func (k KVStoreDummy) GetAffiliateCollectorIterator(_ cosmos.Context) cosmos.Iterator {
	return nil
}

func (k KVStoreDummy) GetAffiliateCollectors(_ cosmos.Context) ([]AffiliateFeeCollector, error) {
	return nil, kaboom
}

// Deprecated: Use SetAffiliateCollector for normal versioned writes.
// Retained for pre-1.135 execution, migration, and legacy genesis handling.
func (k KVStoreDummy) SetLegacyAffiliateCollector(_ cosmos.Context, _ AffiliateFeeCollector) {}

// Deprecated: Use GetAffiliateCollector with a MAYAName for named collectors.
// Retained for pre-1.135 execution, migration, and legacy genesis handling.
func (k KVStoreDummy) GetLegacyAffiliateCollector(_ cosmos.Context, _ cosmos.AccAddress) (AffiliateFeeCollector, error) {
	return AffiliateFeeCollector{}, kaboom
}

// Deprecated: Use GetAffiliateCollectorIterator for named collectors.
// Retained for pre-1.135 execution, migration, and legacy genesis handling.
func (k KVStoreDummy) GetLegacyAffiliateCollectorIterator(_ cosmos.Context) cosmos.Iterator {
	return nil
}

// Deprecated: Use GetAffiliateCollectors for named collectors.
// Retained for pre-1.135 execution, migration, and legacy genesis handling.
func (k KVStoreDummy) GetLegacyAffiliateCollectors(_ cosmos.Context) ([]AffiliateFeeCollector, error) {
	return nil, kaboom
}

// Deprecated: Only for cleanup after successful legacy collector migration.
func (k KVStoreDummy) DeleteLegacyAffiliateCollector(_ cosmos.Context, _ cosmos.AccAddress) {}

func (k KVStoreDummy) DistributeMayaFund(ctx cosmos.Context, constAccessor constants.ConstantValues) {
}

func (k KVStoreDummy) InvariantRoutes() []common.InvariantRoute {
	return nil
}

func (k KVStoreDummy) DynamicInflation(ctx cosmos.Context, constAccessor constants.ConstantValues) error {
	return nil
}

func (k KVStoreDummy) CalcNodeLiquidityBond(ctx cosmos.Context, na NodeAccount) (cosmos.Uint, error) {
	return cosmos.ZeroUint(), nil
}

func (k KVStoreDummy) CalcNodeBondProvidersLiquidityBond(ctx cosmos.Context, na NodeAccount) (cosmos.Uint, []cosmos.Uint, error) {
	return cosmos.ZeroUint(), nil, nil
}

func (k KVStoreDummy) CalcLPLiquidityBond(ctx cosmos.Context, bondAddr common.Address, nodeAddr cosmos.AccAddress) (cosmos.Uint, error) {
	return cosmos.ZeroUint(), nil
}

func (k KVStoreDummy) GetLPLiquidityBond(ctx cosmos.Context, bondAddr common.Address, nodeAddr cosmos.AccAddress) (cosmos.Uint, LiquidityProviders, error) {
	return cosmos.ZeroUint(), nil, nil
}

func (k KVStoreDummy) CalcTotalBondableLiquidity(ctx cosmos.Context, addr common.Address) (cosmos.Uint, error) {
	return cosmos.ZeroUint(), nil
}

func (k KVStoreDummy) GetConstants() constants.ConstantValues {
	return constants.GetConstantValues(semver.MustParse("9999999.0.0"))
}

func (k KVStoreDummy) GetConfigInt64(ctx cosmos.Context, key constants.ConstantName) int64 {
	return -1
}

func (k KVStoreDummy) GetSwapperCloutIterator(ctx cosmos.Context) cosmos.Iterator    { return nil }
func (k KVStoreDummy) SetSwapperClout(ctx cosmos.Context, record SwapperClout) error { return kaboom }
func (k KVStoreDummy) GetSwapperClout(ctx cosmos.Context, addr common.Address) (SwapperClout, error) {
	return SwapperClout{}, kaboom
}
func (k KVStoreDummy) IsTradingHalt(ctx cosmos.Context, msg cosmos.Msg) bool            { return false }
func (k KVStoreDummy) IsGlobalTradingHalted(ctx cosmos.Context) bool                    { return false }
func (k KVStoreDummy) IsChainTradingHalted(ctx cosmos.Context, chain common.Chain) bool { return false }
func (k KVStoreDummy) IsChainHalted(ctx cosmos.Context, chain common.Chain) bool        { return false }
func (k KVStoreDummy) IsPoolTradingHalted(ctx cosmos.Context, asset common.Asset) bool  { return false }
func (k KVStoreDummy) IsLPPaused(ctx cosmos.Context, chain common.Chain) bool           { return false }
func (k KVStoreDummy) IsChurningHalted(ctx cosmos.Context) bool                         { return false }

func (k KVStoreDummy) AnchorMedian(ctx cosmos.Context, assets []common.Asset) cosmos.Uint {
	return cosmos.ZeroUint()
}
func (k KVStoreDummy) DollarsPerRune(ctx cosmos.Context) cosmos.Uint { return cosmos.ZeroUint() }
func (k KVStoreDummy) RunePerDollar(ctx cosmos.Context) cosmos.Uint  { return cosmos.ZeroUint() }

func (k KVStoreDummy) GetNativeTxFee(ctx cosmos.Context) cosmos.Uint { return cosmos.ZeroUint() }

func (k KVStoreDummy) GetOutboundTxFee(ctx cosmos.Context) cosmos.Uint { return cosmos.ZeroUint() }

func (k KVStoreDummy) GetSurplusForTargetMultiplier(ctx cosmos.Context, targetMultiplierBps cosmos.Uint) cosmos.Uint {
	return cosmos.ZeroUint()
}

func (k KVStoreDummy) GetMAYANameRegisterFee(ctx cosmos.Context) cosmos.Uint {
	return cosmos.ZeroUint()
}

func (k KVStoreDummy) GetMAYANamePerBlockFee(ctx cosmos.Context) cosmos.Uint {
	return cosmos.ZeroUint()
}

// a mock cosmos.Iterator implementation for testing purposes
type DummyIterator struct {
	cosmos.Iterator
	placeholder int
	keys        [][]byte
	values      [][]byte
	err         error
}

func NewDummyIterator() *DummyIterator {
	return &DummyIterator{
		keys:   make([][]byte, 0),
		values: make([][]byte, 0),
	}
}

func (iter *DummyIterator) AddItem(key, value []byte) {
	iter.keys = append(iter.keys, key)
	iter.values = append(iter.values, value)
}

func (iter *DummyIterator) Next() {
	iter.placeholder++
}

func (iter *DummyIterator) Valid() bool {
	return iter.placeholder < len(iter.keys)
}

func (iter *DummyIterator) Key() []byte {
	return iter.keys[iter.placeholder]
}

func (iter *DummyIterator) Value() []byte {
	return iter.values[iter.placeholder]
}

func (iter *DummyIterator) Close() error {
	iter.placeholder = 0
	return nil
}

func (iter *DummyIterator) Error() error {
	return iter.err
}

func (iter *DummyIterator) Domain() (start, end []byte) {
	return nil, nil
}
