package mayachain

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	abci "github.com/tendermint/tendermint/abci/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	keeperpkg "gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// NewGenesisState create a new instance of GenesisState
func NewGenesisState() GenesisState {
	return GenesisState{}
}

// ValidateGenesis validate genesis is valid or not
func ValidateGenesis(data GenesisState) error {
	for _, record := range data.Pools {
		if err := record.Valid(); err != nil {
			return err
		}
	}

	for _, record := range data.SwapperClout {
		if err := record.Valid(); err != nil {
			return err
		}
	}

	for _, record := range data.PolReserveDeposits {
		if err := record.Valid(); err != nil {
			return err
		}
	}

	for _, voter := range data.ObservedTxInVoters {
		if err := voter.Valid(common.LatestVersion); err != nil {
			return err
		}
	}

	for _, voter := range data.ObservedTxOutVoters {
		if err := voter.Valid(common.LatestVersion); err != nil {
			return err
		}
	}

	for _, out := range data.TxOuts {
		if err := out.Valid(); err != nil {
			return err
		}
	}

	for _, ta := range data.NodeAccounts {
		if err := ta.Valid(); err != nil {
			return err
		}
	}

	for _, pool := range data.Pools {
		if err := pool.Valid(); err != nil {
			return err
		}
	}

	for _, lp := range data.LiquidityProviders {
		if err := lp.Valid(); err != nil {
			return err
		}
	}

	for _, vault := range data.Vaults {
		if err := vault.Valid(); err != nil {
			return err
		}
	}

	if data.LastSignedHeight < 0 {
		return errors.New("last signed height cannot be negative")
	}
	for _, c := range data.LastChainHeights {
		if c.Height < 0 {
			return fmt.Errorf("invalid chain(%s) height", c.Chain)
		}
	}

	for _, item := range data.MsgSwaps {
		if err := item.ValidateBasic(); err != nil {
			return fmt.Errorf("invalid swap msg: %w", err)
		}
	}
	for _, nf := range data.NetworkFees {
		if err := nf.Valid(); err != nil {
			return fmt.Errorf("invalid network fee: %w", err)
		}
	}

	for _, item := range data.SwapQueueItems {
		if err := item.ValidateBasic(); err != nil {
			return fmt.Errorf("invalid swap msg: %w", err)
		}
	}

	for _, item := range data.StreamingSwaps {
		if err := item.Valid(); err != nil {
			return fmt.Errorf("invalid streaming swap: %w", err)
		}
	}

	for _, cc := range data.ChainContracts {
		if cc.IsEmpty() {
			return fmt.Errorf("chain contract cannot be empty")
		}
	}

	for _, n := range data.Mayanames {
		if len(n.Name) > 30 {
			return errors.New("MAYAName cannot exceed 30 characters")
		}
		if !IsValidMAYANameV1(n.Name) {
			return errors.New("invalid MAYAName")
		}
	}

	// Detect duplicates using keeper key normalization. The owner/ and name/ labels
	// distinguish legacy and named collectors in this map; they are not database prefixes.
	collectorKeys := make(map[string]bool)
	for _, collector := range data.AffiliateCollectors {
		if err := collector.Valid(common.LatestVersion); err != nil {
			return fmt.Errorf("invalid affiliate collector: %w", err)
		}
		key := "owner/" + collector.OwnerAddress.String()
		if collector.Name != "" {
			key = "name/" + strings.ToUpper(strings.ToLower(collector.Name))
		}
		if collectorKeys[key] {
			return fmt.Errorf("duplicate affiliate collector %q", key)
		}
		collectorKeys[key] = true
	}

	return nil
}

// DefaultGenesisState the default values THORNode put in the Genesis
func DefaultGenesisState() GenesisState {
	return GenesisState{
		Pools:                    make([]Pool, 0),
		NodeAccounts:             NodeAccounts{},
		BondProviders:            make([]BondProviders, 0),
		TxOuts:                   make([]TxOut, 0),
		LiquidityProviders:       make(LiquidityProviders, 0),
		Vaults:                   make(Vaults, 0),
		ObservedTxInVoters:       make(ObservedTxVoters, 0),
		ObservedTxOutVoters:      make(ObservedTxVoters, 0),
		LastSignedHeight:         0,
		LastChainHeights:         make([]LastChainHeight, 0),
		Network:                  NewNetwork(),
		POL:                      NewProtocolOwnedLiquidity(),
		MsgSwaps:                 make([]MsgSwap, 0),
		StreamingSwaps:           make(StreamingSwaps, 0),
		NetworkFees:              make([]NetworkFee, 0),
		ChainContracts:           make([]ChainContract, 0),
		Mayanames:                make([]MAYAName, 0),
		AffiliateCollectors:      []AffiliateFeeCollector{},
		StoreVersion:             38, // refer to func `GetStoreVersion` , let's keep it consistent
		SwapQueueItems:           make([]MsgSwap, 0),
		CacaoProviders:           make([]CACAOProvider, 0),
		CacaoPool:                NewCACAOPool(),
		SwapperClout:             make([]SwapperClout, 0),
		OutboundFeeWithheldCacao: common.Coins{},
		OutboundFeeSpentCacao:    common.Coins{},
		PolReserveDeposits:       make([]POLReserveDeposit, 0),
	}
}

// initGenesis read the data in GenesisState and apply it to data store
func initGenesis(ctx cosmos.Context, keeper keeperpkg.Keeper, data GenesisState) []abci.ValidatorUpdate {
	for _, record := range data.Pools {
		if err := keeper.SetPool(ctx, record); err != nil {
			panic(err)
		}
	}

	for _, lp := range data.LiquidityProviders {
		keeper.SetLiquidityProvider(ctx, lp)
	}

	validators := make([]abci.ValidatorUpdate, 0, len(data.NodeAccounts))
	for _, nodeAccount := range data.NodeAccounts {
		if nodeAccount.Status == NodeActive {
			// Only Active node will become validator
			pk, err := cosmos.GetEd25519ConsPubKey(nodeAccount.ValidatorConsPubKey)
			if err != nil {
				ctx.Logger().Error("fail to parse consensus public key", "key", nodeAccount.ValidatorConsPubKey, "error", err)
				panic(err)
			}
			validators = append(validators, abci.Ed25519ValidatorUpdate(pk.Bytes(), 100))
		}

		if err := keeper.SetNodeAccount(ctx, nodeAccount); err != nil {
			// we should panic
			panic(err)
		}
	}

	for _, vault := range data.Vaults {
		if err := keeper.SetVault(ctx, vault); err != nil {
			panic(err)
		}
	}

	for _, bp := range data.BondProviders {
		if err := keeper.SetBondProviders(ctx, bp); err != nil {
			panic(err)
		}
	}

	for _, clout := range data.SwapperClout {
		if err := keeper.SetSwapperClout(ctx, clout); err != nil {
			panic(err)
		}
	}

	for _, voter := range data.ObservedTxInVoters {
		keeper.SetObservedTxInVoter(ctx, voter)
	}

	for _, voter := range data.ObservedTxOutVoters {
		keeper.SetObservedTxOutVoter(ctx, voter)
	}

	for idx := range data.TxOuts {
		if err := keeper.SetTxOut(ctx, &data.TxOuts[idx]); err != nil {
			ctx.Logger().Error("fail to save tx out during genesis", "error", err)
			panic(err)
		}
	}

	if data.LastSignedHeight > 0 {
		if err := keeper.SetLastSignedHeight(ctx, data.LastSignedHeight); err != nil {
			panic(err)
		}
	}

	for _, c := range data.LastChainHeights {
		chain, err := common.NewChain(c.Chain)
		if err != nil {
			panic(err)
		}
		if err = keeper.SetLastChainHeight(ctx, chain, c.Height); err != nil {
			panic(err)
		}
	}

	for _, item := range data.SwapQueueItems {
		index := 0
		if keeper.HasSwapQueueItem(ctx, item.Tx.ID, 0) {
			index = 1
		}

		if err := keeper.SetSwapQueueItem(ctx, item, index); err != nil {
			panic(err)
		}
	}

	for _, item := range data.StreamingSwaps {
		keeper.SetStreamingSwap(ctx, item)
	}

	if err := keeper.SetNetwork(ctx, data.Network); err != nil {
		panic(err)
	}

	for i := range data.OutboundFeeWithheldCacao {
		if err := keeper.AddToOutboundFeeWithheldCacao(ctx, data.OutboundFeeWithheldCacao[i].Asset, data.OutboundFeeWithheldCacao[i].Amount); err != nil {
			panic(err)
		}
	}
	for i := range data.OutboundFeeSpentCacao {
		if err := keeper.AddToOutboundFeeSpentCacao(ctx, data.OutboundFeeSpentCacao[i].Asset, data.OutboundFeeSpentCacao[i].Amount); err != nil {
			panic(err)
		}
	}

	for _, deposit := range data.PolReserveDeposits {
		if err := keeper.SetPOLReserveDeposit(ctx, deposit); err != nil {
			panic(err)
		}
	}

	// FORK TODO: uncomment this on next fork
	// if err := keeper.SetPOL(ctx, data.POL); err != nil {
	// panic(err)
	// }

	for _, item := range data.MsgSwaps {
		if err := keeper.SetOrderBookItem(ctx, item); err != nil {
			panic(err)
		}
	}
	for _, nf := range data.NetworkFees {
		if err := keeper.SaveNetworkFee(ctx, nf.Chain, nf); err != nil {
			panic(err)
		}
	}

	for _, cc := range data.ChainContracts {
		keeper.SetChainContract(ctx, cc)
	}

	for _, n := range data.Mayanames {
		keeper.SetMAYAName(ctx, n)
	}

	// Mint coins into the reserve
	if data.Reserve > 0 {
		coin := common.NewCoin(common.BaseNative, cosmos.NewUint(data.Reserve))
		if err := keeper.MintToModule(ctx, ModuleName, coin); err != nil {
			panic(err)
		}
		if err := keeper.SendFromModuleToModule(ctx, ModuleName, ReserveName, common.NewCoins(coin)); err != nil {
			panic(err)
		}
	}

	// Mint coins into Asgard
	if data.Asgard > 0 {
		coin := common.NewCoin(common.BaseNative, cosmos.NewUint(data.Asgard))
		if err := keeper.MintToModule(ctx, ModuleName, coin); err != nil {
			panic(err)
		}
		if err := keeper.SendFromModuleToModule(ctx, ModuleName, AsgardName, common.NewCoins(coin)); err != nil {
			panic(err)
		}
	}

	// Mint coins into the maya fund
	if data.MayaFund > 0 {
		coin := common.NewCoin(common.BaseNative, cosmos.NewUint(data.MayaFund))
		if err := keeper.MintToModule(ctx, ModuleName, coin); err != nil {
			panic(err)
		}
		if err := keeper.SendFromModuleToModule(ctx, ModuleName, MayaFund, common.NewCoins(coin)); err != nil {
			panic(err)
		}
	}

	// Mint coins into the Affiliate collector module
	if data.AffiliateCollectorModule > 0 {
		coin := common.NewCoin(common.BaseNative, cosmos.NewUint(data.AffiliateCollectorModule))
		if err := keeper.MintToModule(ctx, ModuleName, coin); err != nil {
			panic(err)
		}
		if err := keeper.SendFromModuleToModule(ctx, ModuleName, AffiliateCollectorName, common.NewCoins(coin)); err != nil {
			panic(err)
		}
	}

	for _, admin := range ADMINS {
		addr, err := cosmos.AccAddressFromBech32(admin)
		if err != nil {
			panic(err)
		}
		mimir, _ := common.NewAsset("MAYA.MIMIR")
		coin := common.NewCoin(mimir, cosmos.NewUint(1000*common.One))
		// mint some gas asset
		err = keeper.MintToModule(ctx, ModuleName, coin)
		if err != nil {
			panic(err)
		}
		if err = keeper.SendFromModuleToAccount(ctx, ModuleName, addr, common.NewCoins(coin)); err != nil {
			panic(err)
		}
	}
	for _, item := range data.Mimirs {
		if len(item.Key) == 0 {
			continue
		}
		keeper.SetMimir(ctx, item.Key, item.Value)
	}
	// The app's genesis keeper is intentionally pinned to 0.0.0. Use a versioned
	// copy only for named collectors so unrelated genesis keeper behavior is unchanged.
	namedCollectorKeeper := keeperpkg.AtVersion(keeper, common.LatestVersion)
	for _, item := range data.AffiliateCollectors {
		if item.Name == "" {
			keeper.SetLegacyAffiliateCollector(ctx, item)
		} else {
			namedCollectorKeeper.SetAffiliateCollector(ctx, item)
		}
	}
	keeper.SetStoreVersion(ctx, data.StoreVersion)
	reserveAddr, _ := keeper.GetModuleAddress(ReserveName)
	ctx.Logger().Info("Reserve Module", "address", reserveAddr.String())
	bondAddr, _ := keeper.GetModuleAddress(BondName)
	ctx.Logger().Info("Bond    Module", "address", bondAddr.String())
	asgardAddr, _ := keeper.GetModuleAddress(AsgardName)
	ctx.Logger().Info("Asgard  Module", "address", asgardAddr.String())
	mayaAddr, _ := keeper.GetModuleAddress(MayaFund)
	ctx.Logger().Info("MayaFund Module", "address", mayaAddr.String())
	mayaAutoBuyerAddr, _ := keeper.GetModuleAddress(MayaAutoBuyerName)
	ctx.Logger().Info("MayaAutoBuyer Module", "address", mayaAutoBuyerAddr.String())

	return validators
}

func getLiquidityProviders(ctx cosmos.Context, k keeperpkg.Keeper, asset common.Asset) LiquidityProviders {
	liquidityProviders := make(LiquidityProviders, 0)
	iterator := k.GetLiquidityProviderIterator(ctx, asset)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var lp LiquidityProvider
		k.Cdc().MustUnmarshal(iterator.Value(), &lp)
		if lp.Units.IsZero() && lp.PendingCacao.IsZero() && lp.PendingAsset.IsZero() {
			continue
		}
		liquidityProviders = append(liquidityProviders, lp)
	}
	return liquidityProviders
}

func getValidPools(ctx cosmos.Context, k keeperpkg.Keeper) Pools {
	var pools Pools
	iterator := k.GetPoolIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var pool Pool
		k.Cdc().MustUnmarshal(iterator.Value(), &pool)
		if pool.IsEmpty() {
			continue
		}
		if pool.Status == PoolSuspended {
			continue
		}
		pools = append(pools, pool)
	}
	return pools
}

// ExportGenesis export the data in Genesis
func ExportGenesis(ctx cosmos.Context, k keeperpkg.Keeper) GenesisState {
	var iterator cosmos.Iterator
	pools := getValidPools(ctx, k)
	var liquidityProviders LiquidityProviders
	for _, pool := range pools {
		liquidityProviders = append(liquidityProviders, getLiquidityProviders(ctx, k, pool.Asset)...)
	}

	var nodeAccounts NodeAccounts
	iterator = k.GetNodeAccountIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var na NodeAccount
		k.Cdc().MustUnmarshal(iterator.Value(), &na)
		if na.IsEmpty() {
			continue
		}

		liquidityBond, err := k.CalcNodeLiquidityBond(ctx, na)
		if err != nil {
			ctx.Logger().Error("fail to get liquiditybond for node account:", na)
		}

		if liquidityBond.IsZero() {
			continue
		}
		nodeAccounts = append(nodeAccounts, na)
	}

	bps := make([]BondProviders, 0)
	for _, na := range nodeAccounts {
		bp, err := k.GetBondProviders(ctx, na.NodeAddress)
		if err != nil {
			panic(err)
		}
		bps = append(bps, bp)
	}

	var observedTxInVoters ObservedTxVoters
	var outs []TxOut
	startBlockHeight := ctx.BlockHeight()
	endBlockHeight := ctx.BlockHeight() + 17200

	for height := startBlockHeight; height < endBlockHeight; height++ {
		txOut, err := k.GetTxOut(ctx, height)
		if err != nil {
			ctx.Logger().Error("fail to get tx out", "error", err, "height", height)
			continue
		}
		if txOut.IsEmpty() {
			continue
		}
		includeTxOut := false
		for _, item := range txOut.TxArray {
			if item.OutHash.IsEmpty() {
				includeTxOut = true
			}
			if item.InHash.IsEmpty() || item.InHash.Equals(common.BlankTxID) {
				continue
			}
			var txInVoter ObservedTxVoter
			txInVoter, err = k.GetObservedTxInVoter(ctx, item.InHash)
			if err != nil {
				ctx.Logger().Error("fail to get observed tx in", "error", err, "hash", item.InHash.String())
				continue
			}
			observedTxInVoters = append(observedTxInVoters, txInVoter)
		}
		if includeTxOut {
			outs = append(outs, *txOut)
		}
	}

	lastSignedHeight, err := k.GetLastSignedHeight(ctx)
	if err != nil {
		panic(err)
	}

	chainHeights, err := k.GetLastChainHeights(ctx)
	if err != nil {
		panic(err)
	}
	lastChainHeights := make([]LastChainHeight, 0)
	// analyze-ignore(map-iteration)
	for k, v := range chainHeights {
		lastChainHeights = append(lastChainHeights, LastChainHeight{
			Chain:  k.String(),
			Height: v,
		})
	}
	// Let's sort it , so it is deterministic
	sort.Slice(lastChainHeights, func(i, j int) bool {
		return lastChainHeights[i].Chain < lastChainHeights[j].Chain
	})
	network, err := k.GetNetwork(ctx)
	if err != nil {
		panic(err)
	}

	pol, err := k.GetPOL(ctx)
	if err != nil {
		panic(err)
	}

	vaults := make(Vaults, 0)
	iterVault := k.GetVaultIterator(ctx)
	defer iterVault.Close()
	for ; iterVault.Valid(); iterVault.Next() {
		var vault Vault
		k.Cdc().MustUnmarshal(iterVault.Value(), &vault)
		if vault.Status == types.VaultStatus_InactiveVault || vault.Status == types.VaultStatus_InitVault {
			continue
		}
		vaults = append(vaults, vault)
	}

	swapMsgs := make([]MsgSwap, 0)
	iterMsgSwap := k.GetOrderBookItemIterator(ctx)
	defer iterMsgSwap.Close()
	for ; iterMsgSwap.Valid(); iterMsgSwap.Next() {
		var m MsgSwap
		k.Cdc().MustUnmarshal(iterMsgSwap.Value(), &m)
		swapMsgs = append(swapMsgs, m)
	}

	swapQ := make([]MsgSwap, 0)
	iterSwapQ := k.GetSwapQueueIterator(ctx)
	defer iterSwapQ.Close()
	for ; iterSwapQ.Valid(); iterSwapQ.Next() {
		var m MsgSwap
		k.Cdc().MustUnmarshal(iterSwapQ.Value(), &m)
		swapQ = append(swapQ, m)
	}

	streamSwaps := make([]StreamingSwap, 0)
	iterStreamingSwap := k.GetStreamingSwapIterator(ctx)
	defer iterStreamingSwap.Close()
	for ; iterStreamingSwap.Valid(); iterStreamingSwap.Next() {
		var s StreamingSwap
		k.Cdc().MustUnmarshal(iterStreamingSwap.Value(), &s)
		streamSwaps = append(streamSwaps, s)
	}

	networkFees := make([]NetworkFee, 0)
	iterNetworkFee := k.GetNetworkFeeIterator(ctx)
	defer iterNetworkFee.Close()
	for ; iterNetworkFee.Valid(); iterNetworkFee.Next() {
		var nf NetworkFee
		k.Cdc().MustUnmarshal(iterNetworkFee.Value(), &nf)
		networkFees = append(networkFees, nf)
	}

	chainContracts := make([]ChainContract, 0)
	iter := k.GetChainContractIterator(ctx)
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		var cc ChainContract
		k.Cdc().MustUnmarshal(iter.Value(), &cc)
		chainContracts = append(chainContracts, cc)
	}

	names := make([]MAYAName, 0)
	iterNames := k.GetMAYANameIterator(ctx)
	defer iterNames.Close()
	for ; iterNames.Valid(); iterNames.Next() {
		var n MAYAName
		k.Cdc().MustUnmarshal(iterNames.Value(), &n)
		names = append(names, n)
	}
	mimirs := make([]Mimir, 0)
	mimirIter := k.GetMimirIterator(ctx)
	defer mimirIter.Close()
	for ; mimirIter.Valid(); mimirIter.Next() {
		value := types.ProtoInt64{}
		if err = k.Cdc().Unmarshal(mimirIter.Value(), &value); err != nil {
			ctx.Logger().Error("fail to unmarshal mimir value", "error", err)
			continue
		}
		mimirs = append(mimirs, Mimir{
			Key:   strings.ReplaceAll(string(mimirIter.Key()), "mimir//", ""),
			Value: value.GetValue(),
		})
	}
	storeVersion := k.GetStoreVersion(ctx)

	affiliateCollectors, err := k.GetLegacyAffiliateCollectors(ctx)
	if err != nil {
		panic(err)
	}
	// Export runs without the managers' version refresh, just like genesis import.
	// Named records must be validated with the current schema rather than version 0.
	namedCollectorKeeper := keeperpkg.AtVersion(k, common.LatestVersion)
	namedCollectors, err := namedCollectorKeeper.GetAffiliateCollectors(ctx)
	if err != nil {
		panic(err)
	}
	affiliateCollectors = append(affiliateCollectors, namedCollectors...)

	clouts := make([]SwapperClout, 0)
	iterClouts := k.GetSwapperCloutIterator(ctx)
	defer iterClouts.Close()
	for ; iterClouts.Valid(); iterClouts.Next() {
		var addr common.Address
		parts := strings.Split(string(iterClouts.Key()), "/")
		addr, err = common.NewAddress(parts[len(parts)-1], GetCurrentVersion())
		if err != nil {
			continue
		}
		var clout SwapperClout
		clout, err = k.GetSwapperClout(ctx, addr)
		if err != nil {
			continue
		}
		clouts = append(clouts, clout)
	}

	// Use Coin struct to represent these Asset-Amount pairs.
	outboundFeeWithheldCacao := common.Coins{}
	outboundFeeSpentCacao := common.Coins{}
	iterOFWR := k.GetOutboundFeeWithheldCacaoIterator(ctx)
	defer iterOFWR.Close()
	for ; iterOFWR.Valid(); iterOFWR.Next() {
		var asset common.Asset
		parts := strings.Split(string(iterOFWR.Key()), "/")
		asset, err = common.NewAsset(parts[len(parts)-1])
		if err != nil {
			continue
		}
		var amount cosmos.Uint
		amount, err = k.GetOutboundFeeWithheldCacao(ctx, asset)
		if err != nil {
			continue
		}
		outboundFeeWithheldCacao = append(outboundFeeWithheldCacao, common.NewCoin(asset, amount))
	}
	iterOGRR := k.GetOutboundFeeSpentCacaoIterator(ctx)
	defer iterOGRR.Close()
	for ; iterOGRR.Valid(); iterOGRR.Next() {
		var asset common.Asset
		parts := strings.Split(string(iterOGRR.Key()), "/")
		asset, err = common.NewAsset(parts[len(parts)-1])
		if err != nil {
			continue
		}
		var amount cosmos.Uint
		amount, err = k.GetOutboundFeeSpentCacao(ctx, asset)
		if err != nil {
			continue
		}
		outboundFeeSpentCacao = append(outboundFeeSpentCacao, common.NewCoin(asset, amount))
	}

	polReserveDeposits := make([]POLReserveDeposit, 0)
	iterPOLReserve := k.GetPOLReserveDepositIterator(ctx)
	defer iterPOLReserve.Close()
	for ; iterPOLReserve.Valid(); iterPOLReserve.Next() {
		var deposit POLReserveDeposit
		k.Cdc().MustUnmarshal(iterPOLReserve.Value(), &deposit)
		polReserveDeposits = append(polReserveDeposits, deposit)
	}

	return GenesisState{
		Pools:                    pools,
		LiquidityProviders:       liquidityProviders,
		ObservedTxInVoters:       observedTxInVoters,
		TxOuts:                   outs,
		NodeAccounts:             nodeAccounts,
		BondProviders:            bps,
		Vaults:                   vaults,
		LastSignedHeight:         lastSignedHeight,
		LastChainHeights:         lastChainHeights,
		Network:                  network,
		POL:                      pol,
		MsgSwaps:                 swapMsgs,
		StreamingSwaps:           streamSwaps,
		NetworkFees:              networkFees,
		ChainContracts:           chainContracts,
		Mayanames:                names,
		Mimirs:                   mimirs,
		StoreVersion:             storeVersion,
		AffiliateCollectors:      affiliateCollectors,
		SwapQueueItems:           swapQ,
		SwapperClout:             clouts,
		OutboundFeeWithheldCacao: outboundFeeWithheldCacao,
		OutboundFeeSpentCacao:    outboundFeeSpentCacao,
		PolReserveDeposits:       polReserveDeposits,
	}
}
