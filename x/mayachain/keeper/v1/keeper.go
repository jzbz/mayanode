package keeperv1

import (
	"fmt"
	"strings"

	"github.com/blang/semver"
	"github.com/cosmos/cosmos-sdk/codec"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	ibctransferkeeper "github.com/cosmos/ibc-go/v2/modules/apps/transfer/keeper"
	ibctransfertypes "github.com/cosmos/ibc-go/v2/modules/apps/transfer/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper/types"
	kvTypes "gitlab.com/mayachain/mayanode/x/mayachain/keeper/types"
)

// NOTE: Always end a dbPrefix with a slash ("/"). This is to ensure that there
// are no prefixes that contain another prefix. In the scenario where this is
// true, an iterator for a specific type, will get more than intended, and may
// include a different type. The slash is used to protect us from this
// scenario.
// Also, use underscores between words and use lowercase characters only

const (
	prefixStoreVersion             kvTypes.DbPrefix = "_ver/"
	prefixStorePatchVersion        kvTypes.DbPrefix = "_patch_ver/"
	prefixObservedTxIn             kvTypes.DbPrefix = "observed_tx_in/"
	prefixObservedTxOut            kvTypes.DbPrefix = "observed_tx_out/"
	prefixObservedLink             kvTypes.DbPrefix = "ob_link/"
	prefixPool                     kvTypes.DbPrefix = "pool/"
	prefixPoolLUVI                 kvTypes.DbPrefix = "luvi/"
	prefixTxOut                    kvTypes.DbPrefix = "txout/"
	prefixTotalLiquidityFee        kvTypes.DbPrefix = "total_liquidity_fee/"
	prefixPoolLiquidityFee         kvTypes.DbPrefix = "pool_liquidity_fee/"
	prefixLiquidityProvider        kvTypes.DbPrefix = "lp/"
	prefixLastChainHeight          kvTypes.DbPrefix = "last_chain_height/"
	prefixLastSignedHeight         kvTypes.DbPrefix = "last_signed_height/"
	prefixLastObserveHeight        kvTypes.DbPrefix = "last_observe_height/"
	prefixNodeAccount              kvTypes.DbPrefix = "node_account/"
	prefixBondProviders            kvTypes.DbPrefix = "bond_providers/"
	prefixVault                    kvTypes.DbPrefix = "vault/"
	prefixVaultAsgardIndex         kvTypes.DbPrefix = "vault_asgard_index/"
	prefixNetwork                  kvTypes.DbPrefix = "network/"
	prefixSwapperClout             types.DbPrefix   = "sclout/"
	prefixPOL                      kvTypes.DbPrefix = "pol/"
	prefixCACAOProvider            kvTypes.DbPrefix = "cacao_provider/"
	prefixCACAOPool                kvTypes.DbPrefix = "cacao_pool/"
	prefixTradeAccount             kvTypes.DbPrefix = "tr_acct/"
	prefixTradeUnit                kvTypes.DbPrefix = "tr_unit/"
	prefixStreamingSwap            kvTypes.DbPrefix = "stream/"
	prefixObservingAddresses       kvTypes.DbPrefix = "observing_addresses/"
	prefixTss                      kvTypes.DbPrefix = "tss/"
	prefixTssKeysignFailure        kvTypes.DbPrefix = "tssKeysignFailure/"
	prefixKeygen                   kvTypes.DbPrefix = "keygen/"
	prefixRagnarokHeight           kvTypes.DbPrefix = "ragnarokHeight/"
	prefixRagnarokNth              kvTypes.DbPrefix = "ragnarokNth/"
	prefixRagnarokPending          kvTypes.DbPrefix = "ragnarokPending/"
	prefixRagnarokPosition         kvTypes.DbPrefix = "ragnarokPosition/"
	prefixRagnarokPoolHeight       kvTypes.DbPrefix = "ragnarokPool/"
	prefixErrataTx                 kvTypes.DbPrefix = "errata/"
	prefixForgiveSlashVoter        kvTypes.DbPrefix = "forgive_slash/"
	prefixBanVoter                 kvTypes.DbPrefix = "ban/"
	prefixNodeSlashPoints          kvTypes.DbPrefix = "slash/"
	prefixNodeJail                 kvTypes.DbPrefix = "jail/"
	prefixSwapQueueItem            kvTypes.DbPrefix = "swapitem/"
	prefixOrderBookItem            kvTypes.DbPrefix = "o/"
	prefixOrderBookLimitIndex      kvTypes.DbPrefix = "olim/"
	prefixOrderBookMarketIndex     kvTypes.DbPrefix = "omark/"
	prefixOrderBookProcessor       kvTypes.DbPrefix = "oproc/"
	prefixOutboundFeeWithheldCacao types.DbPrefix   = "outbound_fee_withheld_cacao/"
	prefixOutboundFeeSpentCacao    types.DbPrefix   = "outbound_fee_spent_cacao/"
	prefixMimir                    kvTypes.DbPrefix = "mimir/"
	prefixNodeMimir                kvTypes.DbPrefix = "nodemimir/"
	prefixNodePauseChain           kvTypes.DbPrefix = "node_pause_chain/"
	prefixNetworkFee               kvTypes.DbPrefix = "network_fee/"
	prefixNetworkFeeVoter          kvTypes.DbPrefix = "network_fee_voter/"
	prefixTssKeygenMetric          kvTypes.DbPrefix = "tss_keygen_metric/"
	prefixTssKeysignMetric         kvTypes.DbPrefix = "tss_keysign_metric/"
	prefixTssKeysignMetricLatest   kvTypes.DbPrefix = "latest_tss_keysign_metric/"
	prefixChainContract            kvTypes.DbPrefix = "chain_contract/"
	prefixSolvencyVoter            kvTypes.DbPrefix = "solvency_voter/"
	prefixHaltChainExInfoVoter     kvTypes.DbPrefix = "exinfo_voter/"
	prefixMAYAName                 kvTypes.DbPrefix = "mayaname/"
	prefixAffiliateCollector       kvTypes.DbPrefix = "affcol_name/"
	prefixLegacyAffiliateCollector kvTypes.DbPrefix = "aff_col/"
	prefixRollingPoolLiquidityFee  kvTypes.DbPrefix = "rolling_pool_liquidity_fee/"
	prefixLiquidityAuctionTier     kvTypes.DbPrefix = "la_tier/"
	prefixVersion                  kvTypes.DbPrefix = "version/"
	prefixNativeAssetGas           kvTypes.DbPrefix = "native_asset_gas_fee/"
	prefixUnrescheduledOutbound    kvTypes.DbPrefix = "unrescheduled_outbound/"
	prefixLackSigningHeight        kvTypes.DbPrefix = "lack_signing_height/"
	prefixAdminMimirLock           kvTypes.DbPrefix = "admin_mimir_lock/"
	prefixPOLReserve               kvTypes.DbPrefix = "pol_reserve/"
	prefixPOLReserveCycleFee       kvTypes.DbPrefix = "pol_reserve_cycle_fee/"
	prefixPOLReservePrevCycleFee   kvTypes.DbPrefix = "pol_reserve_prev_cycle_fee/"
	prefixAffiliateLiquidityFee    kvTypes.DbPrefix = "affiliate_liquidity_fee/"
)

func dbError(ctx cosmos.Context, wrapper string, err error) error {
	err = fmt.Errorf("KVStore Error: %s: %w", wrapper, err)
	ctx.Logger().Error("keeper error", "error", err)
	return err
}

// KVStore Keeper maintains the link to data storage and exposes getter/setter methods for the various parts of the state machine
type KVStore struct {
	constAccessor constants.ConstantValues

	cdc               codec.BinaryCodec
	coinKeeper        bankkeeper.Keeper
	accountKeeper     authkeeper.AccountKeeper
	ibcTransferkeeper ibctransferkeeper.Keeper
	storeKey          cosmos.StoreKey // Unexposed key to access store from cosmos.Context
	version           semver.Version
}

// NewKVStore creates new instances of the thorchain Keeper
func NewKVStore(cdc codec.BinaryCodec, coinKeeper bankkeeper.Keeper, accountKeeper authkeeper.AccountKeeper, ibcTransferkeeper ibctransferkeeper.Keeper, storeKey cosmos.StoreKey, version semver.Version) KVStore {
	return KVStore{
		coinKeeper:        coinKeeper,
		accountKeeper:     accountKeeper,
		ibcTransferkeeper: ibcTransferkeeper,
		storeKey:          storeKey,
		cdc:               cdc,
		version:           version,
		constAccessor:     constants.GetConstantValues(version),
	}
}

// Cdc return the amino codec
func (k KVStore) Cdc() codec.BinaryCodec {
	return k.cdc
}

// GetVersion return the current version
func (k KVStore) GetVersion() semver.Version {
	return k.version
}

// WithVersion returns a copy of the keeper pinned to the given version, so
// every version-routed keeper method and the constants accessor resolve at
// that version instead of the construction version. The copy shares the
// underlying store handles. The ante handler uses this with the stored
// network version: ante results and store-read counts are consensus (GasUsed
// and Code are merkleized into LastResultsHash), so they must never resolve
// at the binary build version, which differs across a mixed validator set.
func (k KVStore) WithVersion(version semver.Version) KVStore {
	k.version = version
	k.constAccessor = constants.GetConstantValues(version)
	return k
}

func (k *KVStore) SetVersion(ver semver.Version) {
	k.version = ver
}

// GetKey return a key that can be used to store into key value store
func (k KVStore) GetKey(ctx cosmos.Context, prefix kvTypes.DbPrefix, key string) string {
	return fmt.Sprintf("%s/%s", prefix, strings.ToUpper(key))
}

// SetStoreVersion save the store version
func (k KVStore) SetStoreVersion(ctx cosmos.Context, value int64) {
	key := k.GetKey(ctx, prefixStoreVersion, "")
	store := ctx.KVStore(k.storeKey)
	ver := ProtoInt64{Value: value}
	store.Set([]byte(key), k.cdc.MustMarshal(&ver))
}

// SetStorePatchVersion saves the patch-level store version (stagenet use only).
func (k KVStore) SetStorePatchVersion(ctx cosmos.Context, value int64) {
	key := k.GetKey(ctx, prefixStorePatchVersion, "")
	store := ctx.KVStore(k.storeKey)
	ver := ProtoInt64{Value: value}
	store.Set([]byte(key), k.cdc.MustMarshal(&ver))
}

// GetStorePatchVersion returns the patch-level store version (stagenet use only).
// Returns 0 when no patch migration has run yet.
func (k KVStore) GetStorePatchVersion(ctx cosmos.Context) int64 {
	key := k.GetKey(ctx, prefixStorePatchVersion, "")
	store := ctx.KVStore(k.storeKey)
	if !store.Has([]byte(key)) {
		return 0
	}
	var ver ProtoInt64
	buf := store.Get([]byte(key))
	k.cdc.MustUnmarshal(buf, &ver)
	return ver.Value
}

// GetStoreVersion get the current key value store version
func (k KVStore) GetStoreVersion(ctx cosmos.Context) int64 {
	key := k.GetKey(ctx, prefixStoreVersion, "")
	store := ctx.KVStore(k.storeKey)
	if !store.Has([]byte(key)) {
		// thornode start at version 0.38.0, thus when there is no store version , it return 38
		return 38
	}
	var ver ProtoInt64
	buf := store.Get([]byte(key))
	k.cdc.MustUnmarshal(buf, &ver)
	return ver.Value
}

// getIterator - get an iterator for given prefix
func (k KVStore) getIterator(ctx cosmos.Context, prefix types.DbPrefix) cosmos.Iterator {
	store := ctx.KVStore(k.storeKey)
	return cosmos.KVStorePrefixIterator(store, []byte(prefix))
}

// del - delete data from the kvstore
func (k KVStore) del(ctx cosmos.Context, key string) {
	store := ctx.KVStore(k.storeKey)
	if store.Has([]byte(key)) {
		store.Delete([]byte(key))
	}
}

// has - kvstore has key
func (k KVStore) has(ctx cosmos.Context, key string) bool {
	store := ctx.KVStore(k.storeKey)
	return store.Has([]byte(key))
}

func (k KVStore) setInt64(ctx cosmos.Context, key string, record int64) {
	store := ctx.KVStore(k.storeKey)
	value := ProtoInt64{Value: record}
	buf := k.cdc.MustMarshal(&value)
	if buf == nil {
		store.Delete([]byte(key))
	} else {
		store.Set([]byte(key), buf)
	}
}

func (k KVStore) getInt64(ctx cosmos.Context, key string, record *int64) (bool, error) {
	store := ctx.KVStore(k.storeKey)
	if !store.Has([]byte(key)) {
		return false, nil
	}

	value := ProtoInt64{}
	bz := store.Get([]byte(key))
	if err := k.cdc.Unmarshal(bz, &value); err != nil {
		return true, dbError(ctx, fmt.Sprintf("Unmarshal kvstore: (%T) %s", record, key), err)
	}
	*record = value.GetValue()
	return true, nil
}

func (k KVStore) setUint64(ctx cosmos.Context, key string, record uint64) {
	store := ctx.KVStore(k.storeKey)
	value := ProtoUint64{Value: record}
	buf := k.cdc.MustMarshal(&value)
	if buf == nil {
		store.Delete([]byte(key))
	} else {
		store.Set([]byte(key), buf)
	}
}

func (k KVStore) getUint64(ctx cosmos.Context, key string, record *uint64) (bool, error) {
	store := ctx.KVStore(k.storeKey)
	if !store.Has([]byte(key)) {
		return false, nil
	}

	value := ProtoUint64{Value: *record}
	bz := store.Get([]byte(key))
	if err := k.cdc.Unmarshal(bz, &value); err != nil {
		return true, dbError(ctx, fmt.Sprintf("Unmarshal kvstore: (%T) %s", record, key), err)
	}
	*record = value.GetValue()
	return true, nil
}

func (k KVStore) setAccAddresses(ctx cosmos.Context, key string, record []cosmos.AccAddress) {
	store := ctx.KVStore(k.storeKey)
	value := ProtoAccAddresses{Value: record}
	buf := k.cdc.MustMarshal(&value)
	if buf == nil {
		store.Delete([]byte(key))
	} else {
		store.Set([]byte(key), buf)
	}
}

func (k KVStore) getAccAddresses(ctx cosmos.Context, key string, record *[]cosmos.AccAddress) (bool, error) {
	store := ctx.KVStore(k.storeKey)
	if !store.Has([]byte(key)) {
		return false, nil
	}

	var value ProtoAccAddresses
	bz := store.Get([]byte(key))
	if err := k.cdc.Unmarshal(bz, &value); err != nil {
		return true, dbError(ctx, fmt.Sprintf("Unmarshal kvstore: (%T) %s", record, key), err)
	}
	*record = value.Value
	return true, nil
}

func (k KVStore) setStrings(ctx cosmos.Context, key string, record []string) {
	store := ctx.KVStore(k.storeKey)
	value := ProtoStrings{Value: record}
	buf := k.cdc.MustMarshal(&value)
	if buf == nil {
		store.Delete([]byte(key))
	} else {
		store.Set([]byte(key), buf)
	}
}

func (k KVStore) getStrings(ctx cosmos.Context, key string, record *[]string) (bool, error) {
	store := ctx.KVStore(k.storeKey)
	if !store.Has([]byte(key)) {
		return false, nil
	}

	var value ProtoStrings
	bz := store.Get([]byte(key))
	if err := k.cdc.Unmarshal(bz, &value); err != nil {
		return true, dbError(ctx, fmt.Sprintf("Unmarshal kvstore: (%T) %s", record, key), err)
	}
	*record = value.Value
	return true, nil
}

func (k KVStore) setUint(ctx cosmos.Context, key string, record cosmos.Uint) {
	store := ctx.KVStore(k.storeKey)
	value := ProtoUint{Value: record}
	buf := k.cdc.MustMarshal(&value)
	if buf == nil {
		store.Delete([]byte(key))
	} else {
		store.Set([]byte(key), buf)
	}
}

func (k KVStore) getUint(ctx cosmos.Context, key string, record *cosmos.Uint) (bool, error) {
	store := ctx.KVStore(k.storeKey)
	if !store.Has([]byte(key)) {
		return false, nil
	}

	var value ProtoUint
	bz := store.Get([]byte(key))
	if err := k.cdc.Unmarshal(bz, &value); err != nil {
		return false, dbError(ctx, fmt.Sprintf("Unmarshal kvstore: (%T) %s", record, key), err)
	}
	*record = value.Value
	return true, nil
}

func (k KVStore) setBools(ctx cosmos.Context, key string, record []bool) {
	store := ctx.KVStore(k.storeKey)
	value := ProtoBools{Value: record}
	buf := k.cdc.MustMarshal(&value)
	if buf == nil {
		store.Delete([]byte(key))
	} else {
		store.Set([]byte(key), buf)
	}
}

func (k KVStore) getBools(ctx cosmos.Context, key string, record *[]bool) (bool, error) {
	store := ctx.KVStore(k.storeKey)

	var value ProtoBools
	bz := store.Get([]byte(key))
	if bz == nil {
		return false, nil
	}
	if err := k.cdc.Unmarshal(bz, &value); err != nil {
		return false, dbError(ctx, fmt.Sprintf("Unmarshal kvstore: (%T) %s", record, key), err)
	}
	if record == nil {
		return false, nil
	}
	*record = value.Value
	return true, nil
}

// GetRuneBalanceOfModule get the RUNE balance
func (k KVStore) GetRuneBalanceOfModule(ctx cosmos.Context, moduleName string) cosmos.Uint {
	return k.GetBalanceOfModule(ctx, moduleName, common.BaseNative.Native())
}

func (k KVStore) GetBalanceOfModule(ctx cosmos.Context, moduleName, denom string) cosmos.Uint {
	addr := k.accountKeeper.GetModuleAddress(moduleName)
	coin := k.coinKeeper.GetBalance(ctx, addr, denom)
	return cosmos.NewUintFromBigInt(coin.Amount.BigInt())
}

// SendFromModuleToModule transfer asset from one module to another
func (k KVStore) SendFromModuleToModule(ctx cosmos.Context, from, to string, coins common.Coins) error {
	cosmosCoins := make(cosmos.Coins, len(coins))
	for i, c := range coins {
		cosmosCoins[i] = cosmos.NewCoin(c.Asset.Native(), cosmos.NewIntFromBigInt(c.Amount.BigInt()))
	}
	return k.coinKeeper.SendCoinsFromModuleToModule(ctx, from, to, cosmosCoins)
}

func (k KVStore) SendCoins(ctx cosmos.Context, from, to cosmos.AccAddress, coins cosmos.Coins) error {
	return k.coinKeeper.SendCoins(ctx, from, to, coins)
}

func (k KVStore) AddCoins(ctx cosmos.Context, addr cosmos.AccAddress, coins cosmos.Coins) error {
	return k.coinKeeper.SendCoinsFromModuleToAccount(ctx, ModuleName, addr, coins)
}

// SendFromAccountToModule transfer fund from one account to a module
func (k KVStore) SendFromAccountToModule(ctx cosmos.Context, from cosmos.AccAddress, to string, coins common.Coins) error {
	cosmosCoins := make(cosmos.Coins, len(coins))
	for i, c := range coins {
		cosmosCoins[i] = cosmos.NewCoin(c.Asset.Native(), cosmos.NewIntFromBigInt(c.Amount.BigInt()))
	}
	return k.coinKeeper.SendCoinsFromAccountToModule(ctx, from, to, cosmosCoins)
}

// SendFromModuleToAccount transfer fund from module to an account
func (k KVStore) SendFromModuleToAccount(ctx cosmos.Context, from string, to cosmos.AccAddress, coins common.Coins) error {
	cosmosCoins := make(cosmos.Coins, len(coins))
	for i, c := range coins {
		cosmosCoins[i] = cosmos.NewCoin(c.Asset.Native(), cosmos.NewIntFromBigInt(c.Amount.BigInt()))
	}
	return k.coinKeeper.SendCoinsFromModuleToAccount(ctx, from, to, cosmosCoins)
}

func (k KVStore) BurnFromModule(ctx cosmos.Context, module string, coin common.Coin) error {
	coinToBurn, err := coin.Native()
	if err != nil {
		return fmt.Errorf("fail to parse coins: %w", err)
	}
	coinsToBurn := cosmos.Coins{coinToBurn}
	err = k.coinKeeper.BurnCoins(ctx, module, coinsToBurn)
	if err != nil {
		return fmt.Errorf("fail to burn assets: %w", err)
	}

	return nil
}

func (k KVStore) MintToModule(ctx cosmos.Context, module string, coin common.Coin) error {
	coinToMint, err := coin.Native()
	if err != nil {
		return fmt.Errorf("fail to parse coins: %w", err)
	}
	coinsToMint := cosmos.Coins{coinToMint}
	err = k.coinKeeper.MintCoins(ctx, module, coinsToMint)
	if err != nil {
		return fmt.Errorf("fail to mint assets: %w", err)
	}

	if k.GetVersion().GTE(semver.MustParse("1.95.0")) {
		// check if we've exceeded max rune supply cap. If we have, there could
		// be an issue (infinite mint bug/exploit), or maybe runway rune
		// hyperinflation. In any case, pause everything and allow the
		// community time to find a solution to the issue.
		coin := k.coinKeeper.GetSupply(ctx, common.BaseAsset().Native())
		maxAmt, _ := k.GetMimir(ctx, "MaxRuneSupply")
		if maxAmt > 0 && coin.Amount.GT(cosmos.NewInt(maxAmt)) {
			k.SetMimir(ctx, "HaltTrading", 1)
			k.SetMimir(ctx, "HaltChainGlobal", 1)
			k.SetMimir(ctx, "PauseLP", 1)
			k.SetMimir(ctx, "HaltTHORChain", 1)
			// From 1.135 nodes vote on operational keys; only admin lifts this breaker.
			if k.GetVersion().GTE(semver.MustParse("1.135.0")) {
				for _, key := range []string{"HaltTrading", "HaltChainGlobal", "PauseLP", "HaltTHORChain"} {
					k.SetAdminMimirLock(ctx, key)
				}
			}
		}
	}

	return nil
}

func (k KVStore) MintAndSendToAccount(ctx cosmos.Context, to cosmos.AccAddress, coin common.Coin) error {
	// Mint coins into the reserve
	if err := k.MintToModule(ctx, ModuleName, coin); err != nil {
		return err
	}
	return k.SendFromModuleToAccount(ctx, ModuleName, to, common.NewCoins(coin))
}

func (k KVStore) GetModuleAddress(module string) (common.Address, error) {
	return common.NewAddress(k.accountKeeper.GetModuleAddress(module).String(), k.GetVersion())
}

func (k KVStore) GetModuleAccAddress(module string) cosmos.AccAddress {
	return k.accountKeeper.GetModuleAddress(module)
}

// IsModuleAccount includes configured modules whose accounts are not yet
// created. The SDK version used by MAYA does not expose module permissions, so
// include the application module names explicitly and check only configured
// addresses. Keep this list aligned with app.maccPerms.
func (k KVStore) IsModuleAccount(ctx cosmos.Context, addr cosmos.AccAddress) bool {
	if addr.Empty() {
		return false
	}
	for _, name := range []string{
		authtypes.FeeCollectorName, minttypes.ModuleName,
		stakingtypes.BondedPoolName, stakingtypes.NotBondedPoolName,
		ibctransfertypes.ModuleName, ModuleName, AsgardName, BondName,
		ReserveName, MayaFund, AffiliateCollectorName, CACAOPoolName,
		MayaAutoBuyerName, POLReserveName, distrtypes.ModuleName, govtypes.ModuleName,
	} {
		if k.GetModuleAccAddress(name).Equals(addr) {
			return true
		}
	}
	_, module := k.GetAccount(ctx, addr).(authtypes.ModuleAccountI)
	return module
}

func (k KVStore) GetBalance(ctx cosmos.Context, addr cosmos.AccAddress) cosmos.Coins {
	return k.coinKeeper.GetAllBalances(ctx, addr)
}

func (k KVStore) HasCoins(ctx cosmos.Context, addr cosmos.AccAddress, coins cosmos.Coins) bool {
	balance := k.coinKeeper.GetAllBalances(ctx, addr)
	return balance.IsAllGTE(coins)
}

func (k KVStore) GetAccount(ctx cosmos.Context, addr cosmos.AccAddress) cosmos.Account {
	return k.accountKeeper.GetAccount(ctx, addr)
}

func (k KVStore) GetNativeTxFee(ctx cosmos.Context) cosmos.Uint {
	fee := k.GetConfigInt64(ctx, constants.NativeTransactionFee)
	return cosmos.NewUint(uint64(fee))
}

func (k KVStore) GetOutboundTxFee(ctx cosmos.Context) cosmos.Uint {
	fee := k.GetConfigInt64(ctx, constants.OutboundTransactionFee)
	return cosmos.NewUint(uint64(fee))
}

func (k KVStore) GetMAYANameRegisterFee(ctx cosmos.Context) cosmos.Uint {
	fee := k.GetConstants().GetInt64Value(constants.TNSRegisterFee)
	return cosmos.NewUint(uint64(fee))
}

func (k KVStore) GetMAYANamePerBlockFee(ctx cosmos.Context) cosmos.Uint {
	fee := k.GetConstants().GetInt64Value(constants.TNSFeePerBlock)
	return cosmos.NewUint(uint64(fee))
}

func (k KVStore) GetIBCTransferParams(ctx cosmos.Context) ibctransfertypes.Params {
	return k.ibcTransferkeeper.GetParams(ctx)
}

func (k KVStore) SetIBCTransferParams(ctx cosmos.Context, params ibctransfertypes.Params) {
	k.ibcTransferkeeper.SetParams(ctx, params)
}

func (k KVStore) GetMayaBalanceOfAddress(ctx cosmos.Context, address cosmos.AccAddress) cosmos.Int {
	return k.coinKeeper.GetBalance(ctx, address, common.MayaNative.Native()).Amount
}
