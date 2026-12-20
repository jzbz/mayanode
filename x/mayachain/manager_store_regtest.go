//go:build regtest
// +build regtest

package mayachain

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strconv"
	"strings"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func migrateStoreV86(ctx cosmos.Context, mgr *Mgrs)    {}
func migrateStoreV88(ctx cosmos.Context, mgr Manager)  {}
func migrateStoreV90(ctx cosmos.Context, mgr Manager)  {}
func migrateStoreV96(ctx cosmos.Context, mgr Manager)  {}
func migrateStoreV102(ctx cosmos.Context, mgr Manager) {}
func migrateStoreV104(ctx cosmos.Context, mgr Manager) {}
func migrateStoreV105(ctx cosmos.Context, mgr Manager) {}
func migrateStoreV106(ctx cosmos.Context, mgr Manager) {}
func migrateStoreV107(ctx cosmos.Context, mgr Manager) {}
func migrateStoreV108(ctx cosmos.Context, mgr Manager) {}
func migrateStoreV109(ctx cosmos.Context, mgr Manager) {}
func migrateStoreV110(ctx cosmos.Context, mgr Manager) {}

func migrateStoreV111(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v111", "error", err)
		}
	}()

	// For any in-progress streaming swaps to non-RUNE Native coins,
	// mint the current Out amount to the Pool Module.
	var coinsToMint common.Coins

	iterator := mgr.Keeper().GetSwapQueueIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var msg MsgSwap
		if err := mgr.Keeper().Cdc().Unmarshal(iterator.Value(), &msg); err != nil {
			ctx.Logger().Error("fail to fetch swap msg from queue", "error", err)
			continue
		}

		if !msg.IsStreaming() || !msg.TargetAsset.IsNative() || msg.TargetAsset.IsBase() {
			continue
		}

		swp, err := mgr.Keeper().GetStreamingSwap(ctx, msg.Tx.ID)
		if err != nil {
			ctx.Logger().Error("fail to fetch streaming swap", "error", err)
			continue
		}

		if !swp.Out.IsZero() {
			mintCoin := common.NewCoin(msg.TargetAsset, swp.Out)
			coinsToMint = coinsToMint.Add(mintCoin)
		}
	}

	// The minted coins are for in-progress swaps, so keeping the "swap" in the event field and logs.
	var coinsToTransfer common.Coins
	for _, mintCoin := range coinsToMint {
		if err := mgr.Keeper().MintToModule(ctx, ModuleName, mintCoin); err != nil {
			ctx.Logger().Error("fail to mint coins during swap", "error", err)
		} else {
			// MintBurn event is not currently implemented, will ignore

			// mintEvt := NewEventMintBurn(MintSupplyType, mintCoin.Asset.Native(), mintCoin.Amount, "swap")
			// if err := mgr.EventMgr().EmitEvent(ctx, mintEvt); err != nil {
			// 	ctx.Logger().Error("fail to emit mint event", "error", err)
			// }
			coinsToTransfer = coinsToTransfer.Add(mintCoin)
		}
	}

	if err := mgr.Keeper().SendFromModuleToModule(ctx, ModuleName, AsgardName, coinsToTransfer); err != nil {
		ctx.Logger().Error("fail to move coins during swap", "error", err)
	}
}

func migrateStoreV112(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v112", "error", err)
		}
	}()

	// Mock ObservedTxVoter state from
	// https://mayanode.mayachain.info/mayachain/tx/details/6F4F5801E5BEA96BC521BB00A7542EACB5FBDC161FD43431FEF3245D93F9C0AB
	tx6F4F5801E5BEA96BC521BB00A7542EACB5FBDC161FD43431FEF3245D93F9C0AB := types.ObservedTxVoter{
		TxID: common.TxID("6F4F5801E5BEA96BC521BB00A7542EACB5FBDC161FD43431FEF3245D93F9C0AB"),
		Tx: types.ObservedTx{
			Tx: common.Tx{
				ID:          "6F4F5801E5BEA96BC521BB00A7542EACB5FBDC161FD43431FEF3245D93F9C0AB",
				Chain:       common.THORChain,
				FromAddress: common.Address("thor1kfqzcr8m73qd97z46wha2w8u6f22tj9dxyquj6"),
				Coins: common.Coins{
					{
						Asset:    common.RUNEAsset,
						Amount:   cosmos.NewUint(2000000000000),
						Decimals: 8,
					},
				},
				Gas: common.Gas{
					{
						Asset:  common.RUNEAsset,
						Amount: cosmos.NewUint(2000000),
					},
				},
				Memo: "=:ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48:0xAa287489e76B11B56dBa7ca03e155369400f3d65:9749038937200/3/0:ts:50",
			},
			ObservedPubKey: "tmayapub1addwnpepqfshsq2y6ejy2ysxmq4gj8n8mzuzyulk9wh4n946jv5w2vpwdn2yuz3v0gx",
			Signers:        []string{""},
			OutHashes:      []string{"0000000000000000000000000000000000000000000000000000000000000000"},
			Status:         types.Status_done,
		},
		Txs: types.ObservedTxs{
			{
				Tx: common.Tx{
					ID:          "6F4F5801E5BEA96BC521BB00A7542EACB5FBDC161FD43431FEF3245D93F9C0AB",
					Chain:       common.THORChain,
					FromAddress: common.Address("thor1kfqzcr8m73qd97z46wha2w8u6f22tj9dxyquj6"),
					Coins: common.Coins{
						{
							Asset:    common.RUNEAsset,
							Amount:   cosmos.NewUint(2000000000000),
							Decimals: 8,
						},
					},
					Gas: common.Gas{
						{
							Asset:  common.RUNEAsset,
							Amount: cosmos.NewUint(2000000),
						},
					},
					Memo: "=:ETH.USDC-0XA0B86991C6218B36C1D19D4A2E9EB0CE3606EB48:0xAa287489e76B11B56dBa7ca03e155369400f3d65:9749038937200/3/0:ts:50",
				},
				ObservedPubKey: "tmayapub1addwnpepqfshsq2y6ejy2ysxmq4gj8n8mzuzyulk9wh4n946jv5w2vpwdn2yuz3v0gx",
				Signers:        []string{""},
				OutHashes:      []string{"0000000000000000000000000000000000000000000000000000000000000000"},
				Status:         types.Status_done,
			},
		},
		Actions: []types.TxOutItem{
			{
				Chain:     common.BASEChain,
				ToAddress: common.Address("maya1rm0xppz0ypgr3zqymnrdtnnjs4kpxqgy8tfmuk"),
				Coin: common.Coin{
					Asset:  common.BaseAsset(),
					Amount: cosmos.NewUint(8888139344845),
				},
				Memo: "OUT:6F4F5801E5BEA96BC521BB00A7542EACB5FBDC161FD43431FEF3245D93F9C0AB",
				MaxGas: common.Gas{
					{
						Asset:    common.BaseAsset(),
						Amount:   cosmos.ZeroUint(),
						Decimals: 8,
					},
				},
				GasRate: 2000000000,
				InHash:  common.TxID("6F4F5801E5BEA96BC521BB00A7542EACB5FBDC161FD43431FEF3245D93F9C0AB"),
			},
		},
		OutTxs: common.Txs{
			{
				ID:        common.TxID("0000000000000000000000000000000000000000000000000000000000000000"),
				Chain:     common.BASEChain,
				ToAddress: common.Address("maya1rm0xppz0ypgr3zqymnrdtnnjs4kpxqgy8tfmuk"),
				Coins: common.Coins{
					{
						Asset:  common.BaseAsset(),
						Amount: cosmos.NewUint(8888139344845),
					},
				},
				Gas: common.Gas{
					{
						Asset:  common.BaseAsset(),
						Amount: cosmos.NewUint(2000000000),
					},
				},
				Memo: "OUT:6F4F5801E5BEA96BC521BB00A7542EACB5FBDC161FD43431FEF3245D93F9C0AB",
			},
		},
		FinalisedHeight: 1,
		UpdatedVault:    true,
	}
	mgr.Keeper().SetObservedTxInVoter(ctx, tx6F4F5801E5BEA96BC521BB00A7542EACB5FBDC161FD43431FEF3245D93F9C0AB)

	// https://mayanode.mayachain.info/mayachain/tx/details/80559CC3CCF2665531AAA7DD6B59F986721C6B76F1DD056DAE58DCC4878C5D56
	// Tx doesn't have planned "actions" nor "out_txs", send it with TryAddTxOutItem()
	var err error
	originalTxID := "80559CC3CCF2665531AAA7DD6B59F986721C6B76F1DD056DAE58DCC4878C5D56"
	maxGas, err := mgr.gasMgr.GetMaxGas(ctx, common.THORChain)
	if err != nil {
		ctx.Logger().Error("unable to GetMaxGas while retrying issue 1", "err", err)
	} else {
		gasRate := mgr.gasMgr.GetGasRate(ctx, common.THORChain)
		droppedRescue := types.TxOutItem{
			Chain:       common.THORChain,
			ToAddress:   common.Address("thor1sucvdnzcf4j6ynep4n4skjpq8tvqv8ags3a4ky"),
			VaultPubKey: common.PubKey("tmayapub1addwnpepqfshsq2y6ejy2ysxmq4gj8n8mzuzyulk9wh4n946jv5w2vpwdn2yuz3v0gx"),
			Coin: common.NewCoin(
				common.RUNEAsset,
				cosmos.NewUint(uint64(199757582857)),
			),
			Memo:    fmt.Sprintf("OUT:%s", originalTxID),
			InHash:  common.TxID(originalTxID),
			GasRate: int64(gasRate.Uint64()),
			MaxGas:  common.Gas{maxGas},
		}

		ok, err := mgr.txOutStore.TryAddTxOutItem(ctx, mgr, droppedRescue, cosmos.ZeroUint())
		if err != nil {
			ctx.Logger().Error("fail to retry THOR rescue tx", "error", err)
		}
		if !ok {
			ctx.Logger().Error("TryAddTxOutItem didn't success for tx")
		}
	}

	// https://mayanode.mayachain.info/mayachain/tx/details/6F4F5801E5BEA96BC521BB00A7542EACB5FBDC161FD43431FEF3245D93F9C0AB
	// Tx have planned "actions" but doesn't have "out_txs", send it with TryAddTxOutItem()
	originalTxID = "6F4F5801E5BEA96BC521BB00A7542EACB5FBDC161FD43431FEF3245D93F9C0AB"
	maxGas, err = mgr.gasMgr.GetMaxGas(ctx, common.ETHChain)
	if err != nil {
		ctx.Logger().Error("unable to GetMaxGas while retrying issue 1", "err", err)
	} else {
		gasRate := mgr.gasMgr.GetGasRate(ctx, common.ETHChain)
		droppedRescue := types.TxOutItem{
			Chain:       common.ETHChain,
			ToAddress:   common.Address("0xAa287489e76B11B56dBa7ca03e155369400f3d65"),
			VaultPubKey: common.PubKey("tmayapub1addwnpepqfshsq2y6ejy2ysxmq4gj8n8mzuzyulk9wh4n946jv5w2vpwdn2yuz3v0gx"), // regtests pubkey
			Coin: common.NewCoin(
				common.USDCAsset,
				// Check out value for https://mayanode.mayachain.info/mayachain/block?height=8292990
				cosmos.NewUint(uint64(9861109874700)),
			),
			Memo:    fmt.Sprintf("OUT:%s", originalTxID),
			InHash:  common.TxID(originalTxID),
			GasRate: int64(gasRate.Uint64()),
			MaxGas:  common.Gas{maxGas},
		}

		ok, err := mgr.txOutStore.TryAddTxOutItem(ctx, mgr, droppedRescue, cosmos.ZeroUint())
		if err != nil {
			ctx.Logger().Error("fail to retry THOR rescue tx", "error", err)
		}
		if !ok {
			ctx.Logger().Error("TryAddTxOutItem didn't success for tx")
		}
	}
}

func migrateStoreV113(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v113", "error", err)
		}
	}()

	txIds := common.TxIDs{}

	// Observed, but not paid txs
	observedTxIds := common.TxIDs{
		"431A6446957894DF77FA4220844990898F96BF46E1C8752910386A299AF72455",
	}

	for _, observedTxID := range observedTxIds {
		voter, err := mgr.K.GetObservedTxInVoter(ctx, observedTxID)
		if err != nil {
			ctx.Logger().Error("fail to get observed tx in voter", "error", err)
			continue
		}

		if len(voter.OutTxs) == 0 {
			continue
		}

		outboundTxID := voter.OutTxs[0].ID
		outVoter, err := mgr.K.GetObservedTxOutVoter(ctx, outboundTxID)
		if err != nil {
			ctx.Logger().Error("fail to get observed tx out voter", "error", err)
			continue
		}

		outVoter.SetReverted()
		voter.OutTxs = nil

		activeAsgards, err := mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
		if err != nil || len(activeAsgards) == 0 {
			ctx.Logger().Error("fail to get active asgard vaults", "error", err)
			return
		}

		// we actually know there's only one active asgard
		if len(voter.Actions) > 0 {
			coin := voter.Actions[0].Coin
			gas := voter.Actions[0].MaxGas.ToCoins().GetCoin(coin.Asset).Amount
			coin.Amount = coin.Amount.Add(gas)
			activeAsgards[0].AddFunds(common.Coins{coin})

			// add the amount back to the vault
			if err := mgr.Keeper().SetVault(ctx, activeAsgards[0]); err != nil {
				ctx.Logger().Error("fail to save asgard vault", "error", err, "hash", observedTxID)
			}
			mgr.K.SetObservedTxOutVoter(ctx, outVoter)
			mgr.K.SetObservedTxInVoter(ctx, voter)
			ctx.Logger().Info("vault added funds back", "vault", activeAsgards[0].PubKey, "amount", coin.Amount)

			txIds = append(txIds, observedTxID)
		}
	}

	requeueDanglingActions(ctx, mgr, txIds)
}

func migrateStoreV114(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v114", "error", err)
		}
	}()

	activeAsgards, err := mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	if err != nil || len(activeAsgards) == 0 {
		ctx.Logger().Error("fail to get active asgard vaults", "error", err)
		return
	}

	// https://mayanode.mayachain.info/mayachain/tx/details/83AEC95CE5BC2B4AE8835B23DE57ACDF14CC3B30B00095ADB9D7278840CABD2D
	coin := common.NewCoin(common.DASHAsset, cosmos.NewUint(616040018514))
	activeAsgards[0].AddFunds(common.Coins{coin})
	if err := mgr.Keeper().SetVault(ctx, activeAsgards[0]); err != nil {
		ctx.Logger().Error("fail to save asgard vault", "error", err)
	}
}

func migrateStoreV115(ctx cosmos.Context, mgr *Mgrs) {}
func migrateStoreV116(ctx cosmos.Context, mgr *Mgrs) {}

func migrateStoreV117(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v116", "error", err)
		}
	}()

	txID := common.TxID("FD4CA0CEEE107E4A077BB178BC0A031EEB5BE6E55B6F529EE65C5A1A2487A621")

	newDestinationAddrString := "0xEf1C6F153afaf86424fd984728d32535902F1c3D"
	newDestinationAddr, err := common.NewAddress(newDestinationAddrString, mgr.GetVersion())
	if err != nil {
		ctx.Logger().Error("fail to parse address", "error", err)
		return
	}

	newMemo := fmt.Sprintf("=:ETH.ETH:%s:0/1/10:wr:20", newDestinationAddrString)
	iterator := mgr.Keeper().GetSwapQueueIterator(ctx)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var msg MsgSwap
		if err := mgr.Keeper().Cdc().Unmarshal(iterator.Value(), &msg); err != nil {
			ctx.Logger().Error("fail to fetch swap msg from queue", "error", err)
			continue
		}

		if msg.IsStreaming() && msg.Tx.ID.Equals(txID) {
			ss := strings.Split(string(iterator.Key()), "-")
			i, err := strconv.Atoi(ss[len(ss)-1])
			if err != nil {
				ctx.Logger().Error("fail to parse swap queue msg index", "key", iterator.Key(), "error", err)
				continue
			}

			if i != 0 {
				mgr.Keeper().RemoveSwapQueueItem(ctx, msg.Tx.ID, i)
				ctx.Logger().Info("Swap Queue Item Removed", "index", i)
			} else {
				oldMsg := msg
				msg.Destination = newDestinationAddr
				msg.Tx.Memo = newMemo
				if err := mgr.Keeper().SetSwapQueueItem(ctx, msg, 0); err != nil {
					ctx.Logger().Error("fail to save swap msg to queue", "error", err)
				}
				ctx.Logger().Info("Swap Queue Item Changed", "old msg", oldMsg, "new msg", msg)
			}
		}
	}
}

func migrateStoreV118(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v118", "error", err)
		}
	}()

	fundCacaoPoolV118(ctx, mgr)
}

func fundCacaoPoolV118(ctx cosmos.Context, mgr *Mgrs) {
	if err := consolidateStagenetFundsV118(ctx, mgr); err != nil {
		ctx.Logger().Error("fail to consolidate stagenet funds", "error", err)
	}

	threeMillionCacao := cosmos.NewUint(uint64(3_000_000_0000000000))
	coinsToCacaoPool := common.NewCoin(common.BaseNative, threeMillionCacao)
	if err := mgr.Keeper().SendFromModuleToModule(ctx, ReserveName, CACAOPoolName, common.NewCoins(coinsToCacaoPool)); err != nil {
		ctx.Logger().Error("fail to move coins from Reserve to CACAOPool", "error", err)
	} else {
		cacaoPool, err := mgr.Keeper().GetCACAOPool(ctx)
		if err != nil {
			ctx.Logger().Error("fail to get cacao pool", "error", err)
		} else {
			cacaoPool.ReserveUnits = threeMillionCacao
			mgr.Keeper().SetCACAOPool(ctx, cacaoPool)
		}
	}
}

func consolidateStagenetFundsV118(ctx cosmos.Context, mgr *Mgrs) error {
	asgard := mgr.Keeper().GetModuleAccAddress(AsgardName)
	reserve := mgr.Keeper().GetModuleAccAddress(ReserveName)
	leftover, err := cosmos.AccAddressFromBech32("tmaya13wrmhnh2qe98rjse30pl7u6jxszjjwl4fd6gwn")
	if err != nil {
		return fmt.Errorf("fail to parse leftover address")
	}

	type wallet struct {
		acc  cosmos.AccAddress
		coin cosmos.Coin
	}

	leftoverAmount := cosmos.ZeroUint()
	wallets := make([]wallet, 0)

	mgr.coinKeeper.IterateAllBalances(ctx, func(addr sdk.AccAddress, coin sdk.Coin) bool {
		if coin.Denom == common.BaseAsset().Native() && !coin.Amount.IsZero() {
			if addr.Equals(leftover) {
				leftoverAmount = cosmos.NewUintFromBigInt(coin.Amount.BigInt())
			}

			wallets = append(wallets, wallet{
				acc:  addr,
				coin: coin,
			})
		}

		return false
	})

	// move everything to leftover except asgard, reserve
	for _, wallet := range wallets {
		amount := wallet.coin
		if !amount.IsZero() {
			if wallet.acc.Equals(asgard) || wallet.acc.Equals(reserve) || wallet.acc.Equals(leftover) {
				continue
			}
			ctx.Logger().Info("Sending cacao", "from", wallet.acc, "to", leftover, "amount", amount)
			if err = mgr.Keeper().SendCoins(ctx, wallet.acc, leftover, cosmos.NewCoins(wallet.coin)); err != nil {
				return fmt.Errorf("fail to send coins: %w", err)
			}

			leftoverAmount = leftoverAmount.Add(cosmos.NewUintFromBigInt(wallet.coin.Amount.BigInt()))
		}
	}

	desiredSupply := cosmos.NewUint(100_000_000_0000000000)
	supplyCoin := mgr.coinKeeper.GetSupply(ctx, common.BaseAsset().Native())
	supply := cosmos.NewUintFromBigInt(supplyCoin.Amount.BigInt())
	// all coins sent to leftover, amounts are calculated
	if supply.GT(desiredSupply) {
		excess := supply.Sub(desiredSupply)

		if leftoverAmount.LT(excess) {
			ctx.Logger().Error("Unable to burn desired excess, module accounts have more than accounts", "excess", excess, "leftover", leftoverAmount)
			excess = leftoverAmount
			leftoverAmount = cosmos.ZeroUint()
		} else {
			leftoverAmount = leftoverAmount.Sub(excess)
		}

		ctx.Logger().Info("Sending cacao excess amount to mayachain module for burning", "from", leftover, "amount", excess)
		if err = mgr.Keeper().SendFromAccountToModule(ctx, leftover, ModuleName, common.NewCoins(common.NewCoin(common.BaseNative, excess))); err != nil {
			return fmt.Errorf("fail to send from leftover to mayachain module: %w", err)
		}
		if err = mgr.Keeper().BurnFromModule(ctx, ModuleName, common.NewCoin(common.BaseNative, excess)); err != nil {
			return fmt.Errorf("fail to burn excess coins: %w", err)
		}
	}
	// send 3M cacao to Reserve if there is less than 3M
	ctx.Logger().Info("Leftover", "amount", leftoverAmount)
	amountToReserve := cosmos.NewUint(uint64(3_000_000_0000000000))
	reserveBalance := mgr.Keeper().GetRuneBalanceOfModule(ctx, ReserveName)
	if reserveBalance.LTE(amountToReserve) {
		ctx.Logger().Info("Reserve balance is less than 3M cacao", "Reserve", reserveBalance)
		if leftoverAmount.LT(amountToReserve) {
			amountToReserve = leftoverAmount
		}
		ctx.Logger().Info("Sending cacao from Leftover to Reserve for CacaoPool funding", "amounnt", amountToReserve)
		if err = mgr.Keeper().SendFromAccountToModule(ctx, leftover, ReserveName, common.NewCoins(common.NewCoin(common.BaseNative, amountToReserve))); err != nil {
			return fmt.Errorf("fail to send from 3M cacao to reserve module: %w", err)
		}
	}
	return nil
}

func migrateStoreV119(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v118", "error", err)
		}
	}()

	sender, err := cosmos.AccAddressFromBech32("tmaya18z343fsdlav47chtkyp0aawqt6sgxsh3g94648")
	if err != nil {
		ctx.Logger().Error("fail to parse sender address", "error", err)
		return
	}
	recipient, err := cosmos.AccAddressFromBech32("tmaya16nmqmg5qrd6f2pkte4skyv04pye23us0quhgwu")
	if err != nil {
		ctx.Logger().Error("fail to parse recipient address", "error", err)
		return
	}

	balances := mgr.Keeper().GetBalance(ctx, sender)

	if err := mgr.coinKeeper.SendCoinsFromAccountToModule(ctx, sender, ModuleName, balances); err != nil {
		ctx.Logger().Error("fail to send sender to module", "error", err)
		return
	}
	if err := mgr.coinKeeper.SendCoinsFromModuleToAccount(ctx, ModuleName, recipient, balances); err != nil {
		ctx.Logger().Error("fail to send module to recipient", "error", err)
		return
	}
}

func migrateStoreV120(ctx cosmos.Context, mgr *Mgrs) {}

func migrateStoreV121RemoveLp(ctx cosmos.Context, mgr *Mgrs) {
	lpAddressToRemove, err := common.NewAddress("tmaya1uuds8pd92qnnq0udw0rpg0szpgcslc9p8gps0z", mgr.GetVersion())
	if err != nil {
		ctx.Logger().Error("fail get address", "error", err)
		return
	}

	bondAddressAddressToRemove, err := common.NewAddress("tmaya13wrmhnh2qe98rjse30pl7u6jxszjjwl4fd6gwn", mgr.GetVersion())
	if err != nil {
		ctx.Logger().Error("fail get address", "error", err)
		return
	}

	removed, err := removeBondedNodeFromLP(ctx, mgr, BondedNodeRemovalParams{
		LPAddress:         lpAddressToRemove,
		BondedNodeAddress: bondAddressAddressToRemove,
		Asset:             common.BTCAsset,
	})
	if err != nil || !removed {
		ctx.Logger().Error("fail to remove bonded node from liquidity provider", "error", err)
	}
}

func migrateStoreV121DropSavers(ctx cosmos.Context, mgr *Mgrs) {
	activeAsgards, err := mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	if err != nil || len(activeAsgards) == 0 {
		ctx.Logger().Error("fail to get active asgard vaults", "error", err)
		return
	}
	vaultPubKey := activeAsgards[0].PubKey

	asgardAddress, err := mgr.Keeper().GetModuleAddress(AsgardName)
	if err != nil {
		ctx.Logger().Error("fail to get module address", "error", err)
		return
	}

	asgardAcc, err := cosmos.AccAddressFromBech32(asgardAddress.String())
	if err != nil {
		ctx.Logger().Error("fail to get module address", "error", err)
		return
	}

	asgardCoins := mgr.Keeper().GetBalance(ctx, asgardAcc)
	for _, coin := range asgardCoins {
		var sAsset common.Asset
		sAsset, err = common.NewAssetV122(coin.Denom)
		if err != nil {
			ctx.Logger().Error("fail to parse asset", "asset", coin.Denom, "error", err)
			continue
		}

		if !sAsset.IsSyntheticAsset() {
			ctx.Logger().Info("skipping non-synthetic asset", "asset", sAsset.String())
			continue
		}

		iterator := mgr.Keeper().GetLiquidityProviderIterator(ctx, sAsset)
		for ; iterator.Valid(); iterator.Next() {
			var lp types.LiquidityProvider
			mgr.Keeper().Cdc().MustUnmarshal(iterator.Value(), &lp)

			var pool types.Pool
			pool, err = mgr.Keeper().GetPool(ctx, sAsset)
			if err != nil {
				ctx.Logger().Error("fail to get pool for asset", "asset", sAsset.String(), "error", err)
				continue
			}
			redeemAmount := lp.GetSaversAssetRedeemValue(pool)
			if redeemAmount.IsZero() {
				ctx.Logger().Info("Dropping empty saver", "address", lp.AssetAddress.String())
				mgr.Keeper().RemoveLiquidityProvider(ctx, lp)
				continue
			}

			moduleBalance := mgr.Keeper().GetBalanceOfModule(ctx, AsgardName, sAsset.Native())
			if moduleBalance.LT(redeemAmount) {
				deficit := redeemAmount.Sub(moduleBalance)

				maxSynthPerAssetDepth := mgr.GetConstants().GetInt64Value(constants.MaxSynthPerAssetDepth)
				poolAssetDepth := pool.BalanceAsset
				maxSupply := cosmos.NewUint(uint64(maxSynthPerAssetDepth)).Mul(poolAssetDepth).QuoUint64(10000)
				synthSupply := mgr.Keeper().GetTotalSupply(ctx, sAsset)

				if (synthSupply.Add(deficit)).GT(maxSupply) {
					ctx.Logger().Error("synth supply is more than max allowed supply, skipping.", "Asset", sAsset.String(), "synth supply", synthSupply.String(), "deficit", deficit.String(), "max supply", maxSupply.String())
					continue
				}
				err = mgr.Keeper().MintToModule(ctx, ModuleName, common.NewCoin(sAsset, deficit))
				if err != nil {
					ctx.Logger().Error("fail to mint to module", "error", err)
					continue
				}
				err = mgr.Keeper().SendFromModuleToModule(ctx, ModuleName, AsgardName, common.NewCoins(common.NewCoin(sAsset, deficit)))
				if err != nil {
					ctx.Logger().Error("fail to send from module to asgard", "error", err)
					continue
				}
			}

			var addr common.Address
			addr, err = common.NewAddress(lp.AssetAddress.String(), mgr.Keeper().GetVersion())
			if err != nil {
				ctx.Logger().Error("fail to parse address", "address", lp.AssetAddress.String(), "error", err)
				continue
			}

			asset := sAsset.GetLayer1Asset()
			var maxGas common.Coin
			maxGas, err = mgr.GasMgr().GetMaxGas(ctx, asset.GetChain())
			if err != nil {
				ctx.Logger().Error("fail to get max gas", "error", err)
				continue
			}

			coin := common.NewCoin(sAsset, redeemAmount)

			txIDStr := makeTxID(asgardAddress, addr, common.Coins{coin}, "")
			var txID common.TxID
			txID, err = common.NewTxID(txIDStr)
			if err != nil {
				ctx.Logger().Error("fail to parse txID", "error", err, "txID", txID)
				continue
			}

			unobservedTxs := ObservedTxs{NewObservedTx(common.Tx{
				ID:          txID,
				Chain:       asset.GetChain(),
				FromAddress: asgardAddress,
				ToAddress:   addr,
				Coins: common.NewCoins(common.Coin{
					Asset:  asset,
					Amount: redeemAmount,
				}),
				Gas: common.Gas{common.Coin{
					Asset:  asset,
					Amount: maxGas.Amount,
				}},
			}, ctx.BlockHeight(), vaultPubKey, ctx.BlockHeight())}

			err = makeFakeTxInObservation(ctx, mgr, unobservedTxs)
			if err != nil {
				ctx.Logger().Error("failed to make tx in observation", "error", err)
			}

			memo := fmt.Sprintf("SWAP:%s:%s", asset.String(), addr.String())

			tx := common.NewTx(
				txID,
				asgardAddress,
				addr,
				common.Coins{coin},
				common.Gas{maxGas},
				memo,
			)

			swapMsg := NewMsgSwap(
				tx,
				asset,
				addr,
				cosmos.ZeroUint(),
				"",
				cosmos.ZeroUint(),
				"", "", nil,
				MarketOrder,
				0, 0,
				asgardAcc,
			)

			handler := NewSwapHandler(mgr)
			_, err = handler.Run(ctx, swapMsg)
			if err != nil {
				ctx.Logger().Error("Failed to run swap for saver refund", "error", err, "address", lp.AssetAddress.String())
				continue
			}

			mgr.Keeper().RemoveLiquidityProvider(ctx, lp)
		}
		iterator.Close()

		// deduct the remaining balance
		err = deductFromAsgardModule(ctx, mgr, sAsset)
		if err != nil {
			ctx.Logger().Error("fail to deduct from asgard module", "error", err)
			continue
		}
	}
}

func migrateStoreV121(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v121", "error", err)
		}
	}()
	migrateStoreV121RemoveLp(ctx, mgr)
	migrateStoreV121DropSavers(ctx, mgr)
}

// migrateStoreV122 is an empty migration for regtest
func migrateStoreV122(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Starting v122 store migration")
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v122", "error", err)
		}
	}()

	// Fix the LastObserveHeight for affected chains first
	migrateStoreV122FixLastObserveHeight(ctx, mgr)

	// Fix stuck transactions
	migrateStoreV122FinalizeStuckTxs(ctx, mgr)

	// Process payouts last
	migrateStoreV122Payouts(ctx, mgr)

	ctx.Logger().Info("Completed v122 store migration")
}

// migrateStoreV122FinalizeStuckTxs - finalize stuck transactions with incorrect external_confirmation_delay_height
func migrateStoreV122FinalizeStuckTxs(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Starting v122 migration to finalize stuck transactions")

	// Transaction IDs that need to be finalized
	stuckTxIDs := []string{
		"13d5c6a1dbfd6d8d4eb76b20512bdcab58d08acef1ade50241ea12044109f105", // TRUST
		"d8766cafb07465557becf5f23592ba0260457ac675cdb2ea2bab9fd8039d3c84",
		"60965f801abd1bee82a09b814b21145c5950c168b74341ebb07f7e379dfa900b",
		"84f4354cee98a5e53c6606784da34d9e6b109210fcaaec5ccac0d1f113d5a03b",
		"6811b8f6070ab71b5cfffabf1fb20ca43630cdc18f6d45e51059bc411f563645",
		"9c70fba436e6a4242bf207567efdeb0d52a75ccded2670cfbc4812c80afb821b", // Hyperion
	}

	// Map of txIDs that need destination address updates
	destinationUpdates := map[string]string{
		"d8766cafb07465557becf5f23592ba0260457ac675cdb2ea2bab9fd8039d3c84": "0xef1c6f153afaf86424fd984728d32535902f1c3d",
		"60965f801abd1bee82a09b814b21145c5950c168b74341ebb07f7e379dfa900b": "0xef1c6f153afaf86424fd984728d32535902f1c3d",
		"84f4354cee98a5e53c6606784da34d9e6b109210fcaaec5ccac0d1f113d5a03b": "0xef1c6f153afaf86424fd984728d32535902f1c3d",
	}

	for _, txIDStr := range stuckTxIDs {
		ctx.Logger().Info("Processing stuck transaction", "txid", txIDStr)

		txID, err := common.NewTxID(txIDStr)
		if err != nil {
			ctx.Logger().Error("fail to parse tx id", "error", err, "tx_id", txIDStr)
			continue
		}

		// Get the voter
		voter, err := mgr.Keeper().GetObservedTxInVoter(ctx, txID)
		if err != nil {
			ctx.Logger().Error("fail to get observed tx voter", "error", err, "tx_id", txIDStr)
			continue
		}

		ctx.Logger().Info("Found transaction voter",
			"tx_id", txIDStr,
			"consensus_height", voter.Height,
			"finalized_height", voter.FinalisedHeight,
			"consensus_finalise_height", voter.Tx.FinaliseHeight,
			"num_observations", len(voter.Txs),
			"consensus_block_height", voter.Tx.BlockHeight)

		// Check if already finalized
		if voter.FinalisedHeight > 0 {
			ctx.Logger().Info("Transaction already finalized", "tx_id", txIDStr, "finalized_height", voter.FinalisedHeight)
			continue
		}

		// Force finalize the transaction by setting the correct confirmation delay
		voter.FinalisedHeight = ctx.BlockHeight()

		// If no observations yet, we can't fix the heights
		if len(voter.Txs) == 0 {
			ctx.Logger().Info("No observations yet for transaction, skipping height fixes", "tx_id", txIDStr)
			// Save the voter with just the FinalisedHeight set
			mgr.Keeper().SetObservedTxInVoter(ctx, voter)
			continue
		}

		// Check if this transaction needs destination address and memo updates
		newDestination, needsMemoUpdate := destinationUpdates[txIDStr]

		// Fix the external confirmation delay height to the correct value (should be external_observed_height)
		// Fix ALL observations, not just the consensus one
		fixedCount := 0
		for i := range voter.Txs {
			oldFinaliseHeight := voter.Txs[i].FinaliseHeight
			if voter.Txs[i].FinaliseHeight == 11773983 || voter.Txs[i].FinaliseHeight == 11773978 || voter.Txs[i].FinaliseHeight == 11773976 {
				// Fix the incorrect finalise height - use same as block height for instant finalization
				voter.Txs[i].FinaliseHeight = voter.Txs[i].BlockHeight
				fixedCount++
				ctx.Logger().Info("Fixed observation confirmation delay",
					"tx_id", txIDStr,
					"observation_index", i,
					"observed_height", voter.Txs[i].BlockHeight,
					"old_finalise_height", oldFinaliseHeight,
					"new_finalise_height", voter.Txs[i].FinaliseHeight,
					"signers", len(voter.Txs[i].Signers))
			}

			// Update memo if needed
			if needsMemoUpdate && voter.Txs[i].Tx.Memo != "" {
				oldMemo := voter.Txs[i].Tx.Memo
				// Parse the memo and replace the destination address
				// Expected format: =:ASSET:DESTINATION:...
				memoParts := strings.Split(oldMemo, ":")
				if len(memoParts) >= 3 {
					memoParts[2] = newDestination
					newMemo := strings.Join(memoParts, ":")
					voter.Txs[i].Tx.Memo = newMemo
					ctx.Logger().Info("Updated transaction memo",
						"tx_id", txIDStr,
						"observation_index", i,
						"old_memo", oldMemo,
						"new_memo", newMemo)
				}
			}
		}

		// Also update the consensus Tx memo
		if needsMemoUpdate && voter.Tx.Tx.Memo != "" {
			oldMemo := voter.Tx.Tx.Memo
			memoParts := strings.Split(oldMemo, ":")
			if len(memoParts) >= 3 {
				memoParts[2] = newDestination
				newMemo := strings.Join(memoParts, ":")
				voter.Tx.Tx.Memo = newMemo
				ctx.Logger().Info("Updated consensus transaction memo",
					"tx_id", txIDStr,
					"old_memo", oldMemo,
					"new_memo", newMemo)
			}
		}

		// Fix the consensus transaction's FinaliseHeight
		// Use same height as block height for instant finalization
		oldConsensusHeight := voter.Tx.FinaliseHeight
		expectedHeight := voter.Tx.BlockHeight
		if voter.Tx.FinaliseHeight != expectedHeight {
			voter.Tx.FinaliseHeight = expectedHeight
			ctx.Logger().Info("Fixed consensus transaction finalise height",
				"tx_id", txIDStr,
				"observed_height", voter.Tx.BlockHeight,
				"old_finalise_height", oldConsensusHeight,
				"new_finalise_height", voter.Tx.FinaliseHeight)
		}

		if fixedCount > 0 {
			ctx.Logger().Info("Fixed confirmation delays for transaction",
				"tx_id", txIDStr,
				"total_observations", len(voter.Txs),
				"fixed_observations", fixedCount)
		}

		// Save the updated voter
		mgr.Keeper().SetObservedTxInVoter(ctx, voter)

		// If transaction is finalized but has no actions, process it
		if voter.FinalisedHeight > 0 && len(voter.Actions) == 0 && voter.Tx.Tx.Memo != "" {
			ctx.Logger().Info("Processing finalized transaction without actions", "tx_id", txIDStr)

			// Get signer address (use node account)
			nodeAccounts, err := mgr.Keeper().ListActiveValidators(ctx)
			if err != nil || len(nodeAccounts) == 0 {
				ctx.Logger().Error("Failed to get active validators", "error", err)
				continue
			}
			signer := nodeAccounts[0].NodeAddress

			// Process the transaction using the standard handler logic
			msg, txErr := processOneTxIn(ctx, mgr.GetVersion(), mgr.Keeper(), voter.Tx, signer)
			if txErr != nil {
				ctx.Logger().Error("fail to process inbound tx", "error", txErr.Error(), "tx_hash", voter.Tx.Tx.ID.String())
				if refundErr := refundTx(ctx, voter.Tx, mgr, CodeInvalidMemo, txErr.Error(), ""); refundErr != nil {
					ctx.Logger().Error("fail to refund", "error", refundErr.Error())
				}
				continue
			}

			// Handle the message based on its type
			if msg != nil {
				// If it's a swap, use addSwapDirect (all 6 transactions should be swaps)
				swapMsg, isSwap := msg.(*MsgSwap)
				if isSwap {
					ctx.Logger().Info("Adding swap to queue", "tx_id", txIDStr)
					addSwapDirect(ctx, mgr, *swapMsg)
				} else {
					ctx.Logger().Info("Transaction processed but not a swap", "tx_id", txIDStr)
				}
			}
		}

		// Log the final voter fields
		ctx.Logger().Info("Finalized stuck transaction",
			"tx_id", txIDStr,
			"consensus_height", voter.Height,
			"finalized_height", voter.FinalisedHeight,
			"consensus_tx_memo", voter.Tx.Tx.Memo,
			"consensus_tx_coins", voter.Tx.Tx.Coins.String(),
			"consensus_tx_gas", voter.Tx.Tx.Gas,
			"consensus_finalise_height", voter.Tx.FinaliseHeight,
			"num_observations", len(voter.Txs),
			"out_txs_count", len(voter.OutTxs))
	}

	ctx.Logger().Info("Completed v122 migration to finalize stuck transactions")

	// Fix the LastObserveHeight for nodes that observed these transactions
	migrateStoreV122FixLastObserveHeight(ctx, mgr)
}

// migrateStoreV122FixLastObserveHeight - fix incorrect LastObserveHeight that were set to MAYA heights instead of BTC/DASH heights
func migrateStoreV122FixLastObserveHeight(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Fixing LastObserveHeight for affected chains")

	// Reset BTC heights to the lowest block height we need to process (902454)
	ctx.Logger().Info("Resetting BTC observation heights", "height", 902454)
	resetObservationHeights(ctx, mgr, 122, common.BTCChain, 902454)

	// Reset DASH heights
	ctx.Logger().Info("Resetting DASH observation heights", "height", 2297619)
	resetObservationHeights(ctx, mgr, 122, common.DASHChain, 2297619)

	ctx.Logger().Info("Completed fixing LastObserveHeight")
}

// migrateStoreV122Payouts - process payouts for v122 migration
func migrateStoreV122Payouts(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Processing v122 payouts")

	// Payout BTC - 0.86 BTC to bcrt1qa7gg93dgwlulsrqf6qtage985ujhpu06l8ya9x
	btcFromAddr, err := common.NewAddress("bcrt1qa7gg93dgwlulsrqf6qtage985ujhpu06l8ya9x", mgr.GetVersion())
	if err != nil {
		ctx.Logger().Error("fail to parse BTC from address", "error", err)
		return
	}

	// Create streaming swap memo
	memo := "=:c:tmaya1a7gg93dgwlulsrqf6qtage985ujhpu06r4w0hm:0/1/0"
	btcCoins := common.NewCoins(common.NewCoin(common.BTCAsset, cosmos.NewUint(86000000))) // 0.86 BTC
	btcHash := makeTxID(btcFromAddr, btcFromAddr, btcCoins, memo)
	btcTxID, err := common.NewTxID(btcHash)
	if err != nil {
		ctx.Logger().Error("fail to create BTC tx id", "error", err)
		return
	}

	// Get vault for BTC
	activeAsgards, err := mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	if err != nil || len(activeAsgards) == 0 {
		ctx.Logger().Error("fail to get active asgard vaults", "error", err)
		return
	}
	vault := activeAsgards[0]
	vaultBTCAddress, err := vault.PubKey.GetAddress(common.BTCChain)
	if err != nil {
		ctx.Logger().Error("fail to get vault BTC address", "error", err)
		return
	}

	// Create fake BTC observation
	btcTx := common.Tx{
		ID:          btcTxID,
		Chain:       common.BTCChain,
		FromAddress: btcFromAddr,
		ToAddress:   vaultBTCAddress,
		Coins:       btcCoins,
		Gas: common.Gas{common.Coin{
			Asset:  common.BTCAsset,
			Amount: cosmos.NewUint(1000),
		}},
		Memo: memo,
	}

	// Get the last BTC chain height
	btcHeight, err := mgr.Keeper().GetLastChainHeight(ctx, common.BTCChain)
	if err != nil {
		ctx.Logger().Error("fail to get last BTC chain height", "error", err)
		btcHeight = 903536 // fallback to expected height
	}

	// Create and save the fake observation with same height for instant finalization
	btcObservedTx := NewObservedTx(btcTx, btcHeight, vault.PubKey, btcHeight)
	btcObservedTxs := ObservedTxs{btcObservedTx}
	if err = makeFakeTxInObservation(ctx, mgr, btcObservedTxs); err != nil {
		ctx.Logger().Error("fail to make BTC fake observation", "error", err)
	}

	// Payout RUNE - 25,422.69 RUNE to tthor1a7gg93dgwlulsrqf6qtage985ujhpu06rzsrpt
	runeFromAddr, err := common.NewAddress("tthor1a7gg93dgwlulsrqf6qtage985ujhpu06rzsrpt", mgr.GetVersion())
	if err != nil {
		ctx.Logger().Error("fail to parse RUNE from address", "error", err)
		return
	}

	// Create streaming swap memo
	runeCoins := common.NewCoins(common.NewCoin(common.RUNEAsset, cosmos.NewUint(2542269000000))) // 25,422.69 RUNE
	runeHash := makeTxID(runeFromAddr, runeFromAddr, runeCoins, memo)
	runeTxID, err := common.NewTxID(runeHash)
	if err != nil {
		ctx.Logger().Error("fail to create RUNE tx id", "error", err)
		return
	}

	// For THOR.RUNE we need to use the THOR chain
	vaultTHORAddress, err := vault.PubKey.GetAddress(common.THORChain)
	if err != nil {
		ctx.Logger().Error("fail to get vault THOR address", "error", err)
		return
	}

	// Create fake RUNE observation
	runeTx := common.Tx{
		ID:          runeTxID,
		Chain:       common.THORChain,
		FromAddress: runeFromAddr,
		ToAddress:   vaultTHORAddress,
		Coins:       runeCoins,
		Gas: common.Gas{common.Coin{
			Asset:  common.RUNEAsset,
			Amount: cosmos.NewUint(2000000),
		}},
		Memo: memo,
	}

	// Get the last THOR chain height
	thorHeight, err := mgr.Keeper().GetLastChainHeight(ctx, common.THORChain)
	if err != nil {
		ctx.Logger().Error("fail to get last THOR chain height", "error", err)
		thorHeight = 100000 // fallback to a reasonable height
	}

	// Create and save the fake observation with same height for instant finalization
	runeObservedTx := NewObservedTx(runeTx, thorHeight, vault.PubKey, thorHeight)
	runeObservedTxs := ObservedTxs{runeObservedTx}
	if err := makeFakeTxInObservation(ctx, mgr, runeObservedTxs); err != nil {
		ctx.Logger().Error("fail to make RUNE fake observation", "error", err)
	}

	ctx.Logger().Info("Completed v122 payouts",
		"btc_amount", "0.86 BTC",
		"btc_from", btcFromAddr,
		"btc_txid", btcTxID,
		"rune_amount", "25,422.69 RUNE",
		"rune_from", runeFromAddr,
		"rune_txid", runeTxID)
}

func migrateStoreV123FixInsolvency(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Migrating store to v123 - fixing insolvency amounts in asgard vault")

	// Get active asgard vaults
	retiringAsgards, err := mgr.Keeper().GetAsgardVaultsByStatus(ctx, RetiringVault)
	if err != nil || len(retiringAsgards) == 0 {
		ctx.Logger().Error("fail to get active asgard vaults", "error", err)
		return
	}

	if len(retiringAsgards) > 1 {
		stp := mgr.GetConstants().GetInt64Value(constants.SigningTransactionPeriod)
		retiringAsgards = mgr.Keeper().SortBySecurity(ctx, retiringAsgards, stp)
	}

	btcAmount := cosmos.NewUint(56000000)       // 0.56 BTC
	runeAmount := cosmos.NewUint(3100000000000) // 31,000 RUNE

	var vault Vault
	for _, v := range retiringAsgards {
		vaultBTC := v.GetCoin(common.BTCAsset)
		vaultRUNE := v.GetCoin(common.RUNEAsset)
		if vaultBTC.Amount.GTE(btcAmount) && vaultRUNE.Amount.GTE(runeAmount) {
			vault = v
			break
		}
	}

	if vault.IsEmpty() {
		ctx.Logger().Error("no vault has sufficient funds to fix insolvency",
			"required_btc", btcAmount, "required_rune", runeAmount)
		return
	}

	fixInsolvency(ctx, mgr, &vault, common.BTCAsset, btcAmount)
	fixInsolvency(ctx, mgr, &vault, common.RUNEAsset, runeAmount)

	ctx.Logger().Info("Completed v123 migration - fixed insolvency amounts")
}

func migrateStoreV123(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v123", "error", err)
		}
	}()

	migrateStoreV123FixInsolvency(ctx, mgr)
}

// /////////////////////
// -> drop remaining savers
// /////////////////////
func migrateStoreV124DropSavers(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Migrating store to v124 - dropping remaining savers")
	activeAsgards, err := mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	if err != nil || len(activeAsgards) == 0 {
		ctx.Logger().Error("fail to get active asgard vaults", "error", err)
		return
	}

	asgardAddress, err := mgr.Keeper().GetModuleAddress(AsgardName)
	if err != nil {
		ctx.Logger().Error("fail to get module address", "error", err)
		return
	}

	asgardAcc, err := cosmos.AccAddressFromBech32(asgardAddress.String())
	if err != nil {
		ctx.Logger().Error("fail to get module address", "error", err)
		return
	}

	pools, err := mgr.Keeper().GetPools(ctx)
	if err != nil {
		ctx.Logger().Error("fail to get pools", "error", err)
		return
	}

	assets := []common.Asset{}
	for _, p := range pools {
		if p.Asset.IsVaultAsset() {
			exists := false
			for _, a := range assets {
				if a.Equals(p.Asset) {
					exists = true
					break
				}
			}
			if !exists {
				assets = append(assets, p.Asset)
			}
		}
	}

	type SaverInfo struct {
		lp           types.LiquidityProvider
		sAsset       common.Asset
		pool         types.Pool
		redeemAmount cosmos.Uint
	}
	allSavers := []SaverInfo{}
	for _, sAsset := range assets {
		iterator := mgr.Keeper().GetLiquidityProviderIterator(ctx, sAsset)
		for ; iterator.Valid(); iterator.Next() {
			var lp types.LiquidityProvider
			mgr.Keeper().Cdc().MustUnmarshal(iterator.Value(), &lp)

			var pool types.Pool
			pool, err = mgr.Keeper().GetPool(ctx, sAsset)
			if err != nil {
				ctx.Logger().Error("fail to get pool for asset", "asset", sAsset.String(), "error", err)
				continue
			}
			redeemAmount := lp.GetSaversAssetRedeemValue(pool)
			if redeemAmount.IsZero() {
				ctx.Logger().Info("Dropping empty saver", "address", lp.AssetAddress.String())
				mgr.Keeper().RemoveLiquidityProvider(ctx, lp)
				continue
			}

			allSavers = append(allSavers, SaverInfo{
				lp:           lp,
				sAsset:       sAsset,
				pool:         pool,
				redeemAmount: redeemAmount,
			})
		}
		iterator.Close()
	}

	type AssetGroup struct {
		Asset             common.Asset
		Savers            []SaverInfo
		TotalRedeemAmount cosmos.Uint
	}

	var assetGroups []AssetGroup
	for _, sAsset := range assets {
		totalRedeemAmount := cosmos.ZeroUint()
		moduleBalance := mgr.Keeper().GetBalanceOfModule(ctx, AsgardName, sAsset.Native())
		assetSavers := []SaverInfo{}
		for _, saver := range allSavers {
			if saver.sAsset == sAsset {
				totalRedeemAmount = totalRedeemAmount.Add(saver.redeemAmount)
				assetSavers = append(assetSavers, saver)
			}
		}
		if moduleBalance.LT(totalRedeemAmount) {
			deficit := totalRedeemAmount.Sub(moduleBalance)
			err = mgr.Keeper().MintToModule(ctx, ModuleName, common.NewCoin(sAsset, deficit))
			if err != nil {
				ctx.Logger().Error("fail to mint to module", "error", err)
				continue
			}
			err = mgr.Keeper().SendFromModuleToModule(ctx, ModuleName, AsgardName, common.NewCoins(common.NewCoin(sAsset, deficit)))
			if err != nil {
				ctx.Logger().Error("fail to send from module to asgard", "error", err)
				continue
			}
		}

		assetGroups = append(assetGroups, AssetGroup{
			Asset:             sAsset,
			Savers:            assetSavers,
			TotalRedeemAmount: totalRedeemAmount,
		})
	}

	for _, assetGroup := range assetGroups {
		var pool types.Pool
		pool, err = mgr.Keeper().GetPool(ctx, assetGroup.Asset.GetLayer1Asset())
		if err != nil {
			ctx.Logger().Error("fail to get pool for asset", "asset", assetGroup.Asset.String(), "error", err)
			continue
		}
		totalRedeemable := pool.BalanceAsset
		fullCoverage := pool.BalanceAsset.GTE(assetGroup.TotalRedeemAmount)

		for _, saver := range assetGroup.Savers {
			var addr common.Address
			addr, err = common.NewAddress(saver.lp.AssetAddress.String(), mgr.Keeper().GetVersion())
			if err != nil {
				ctx.Logger().Error("fail to parse address", "address", saver.lp.AssetAddress.String(), "error", err)
				continue
			}

			redeemable := saver.redeemAmount
			if !fullCoverage {
				redeemable = saver.redeemAmount.Mul(totalRedeemable).Quo(assetGroup.TotalRedeemAmount)
			}
			if redeemable.IsZero() {
				continue
			}
			coin := common.NewCoin(assetGroup.Asset, redeemable)

			asset := assetGroup.Asset.GetLayer1Asset()
			memo := fmt.Sprintf("SWAP:%s:%s", asset.String(), addr.String())
			preimage := fmt.Sprintf("%s|%s|%s|%s", asgardAddress.String(), addr.String(), coin.String(), memo)

			var txID common.TxID
			txID, err = common.NewTxID(fmt.Sprintf("%X", sha256.Sum256([]byte(preimage))))
			if err != nil {
				ctx.Logger().Error("fail to parse txID", "error", err, "txID", txID)
				continue
			}
			ctxWithHash := ctx.WithTxBytes([]byte(preimage))
			ctx.Logger().Info("Saver refund", "coin", coin.String(), "address", addr.String(), "asset", asset.String(), "memo", memo)
			depositMsg := NewMsgDeposit(common.NewCoins(coin), memo, asgardAcc)
			depositHandler := NewDepositHandler(mgr)
			if _, err = depositHandler.Run(ctxWithHash, depositMsg); err != nil {
				ctx.Logger().Error("Failed to run deposit for saver refund", "error", err, "address", saver.lp.AssetAddress.String())
				continue
			}
			mgr.Keeper().RemoveLiquidityProvider(ctx, saver.lp)
		}
	}
}

func migrateStoreV124MintAztec(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Migrating store to v124 - minting MAYA.AZTEC")
	destinationAddrString := "tmaya13wrmhnh2qe98rjse30pl7u6jxszjjwl4fd6gwn"
	destinationAddr, err := cosmos.AccAddressFromBech32(destinationAddrString)
	if err != nil {
		ctx.Logger().Error("fail to parse target address for MAYA.AZTEC mint", "error", err)
		return
	}

	aztecCoin := common.NewCoin(common.AztecNative, cosmos.NewUint(10000000000))

	if err := mgr.Keeper().MintAndSendToAccount(ctx, destinationAddr, aztecCoin); err != nil {
		ctx.Logger().Error("fail to mint and send MAYA.AZTEC to target account", "error", err)
		return
	}

	ctx.Logger().Info("Successfully minted MAYA.AZTEC tokens",
		"amount", "10000000000",
		"target", destinationAddrString)
}

func migrateStoreV124InitSwapperClout(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to init swapper clout", "error", err)
		}
	}()

	ctx.Logger().Info("Migrating store to v124 - initializing swapper clout")

	// Test data for regression tests
	testCloutData := []struct {
		address string
		amount  cosmos.Uint
	}{
		{address: "tmaya1g98cy3n9mmjrpn0sxmn63lztelera37nrn4zh6", amount: cosmos.NewUint(1000000000)},
		{address: "bc1qjc9l0lq26223072n6p3f6wusj0snp0m9w9xtyz", amount: cosmos.NewUint(500000000)},
		{address: "0x429955635c4e0cf6c65d453f8c1d5e5ad0e1a0ee", amount: cosmos.NewUint(250000000)},
	}

	for _, item := range testCloutData {
		addr, err := common.NewAddress(item.address, mgr.GetVersion())
		if err != nil {
			ctx.Logger().Error("failed to parse address during init clout", "address", item.address, "error", err)
			continue
		}
		c := types.NewSwapperClout(addr)
		c.Score = item.amount
		if err := mgr.Keeper().SetSwapperClout(ctx, c); err != nil {
			ctx.Logger().Error("failed to set swapper clout", "address", item.address, "score", item.amount, "error", err)
		} else {
			ctx.Logger().Info("Initialized swapper clout", "address", item.address, "score", item.amount)
		}
	}

	ctx.Logger().Info("Successfully initialized swapper clout")
}

func migrateStoreV124FixSolvency(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Migrating store to v124 - fixing solvency amounts in asgard vault")

	// Get retiring asgard vaults
	retiringAsgards, err := mgr.Keeper().GetAsgardVaultsByStatus(ctx, RetiringVault)
	if err != nil || len(retiringAsgards) == 0 {
		ctx.Logger().Error("fail to get retiring asgard vaults", "error", err)
		return
	}

	if len(retiringAsgards) > 1 {
		stp := mgr.GetConstants().GetInt64Value(constants.SigningTransactionPeriod)
		retiringAsgards = mgr.Keeper().SortBySecurity(ctx, retiringAsgards, stp)
	}

	activeAsgards, err := mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	if err != nil || len(activeAsgards) == 0 {
		ctx.Logger().Error("fail to get active asgard vaults", "error", err)
		return
	}

	if len(activeAsgards) > 1 {
		stp := mgr.GetConstants().GetInt64Value(constants.SigningTransactionPeriod)
		activeAsgards = mgr.Keeper().SortBySecurity(ctx, activeAsgards, stp)
	}

	// KUJI.KUJI 34,855
	// total of txs:
	// D62829C3E63D82A7A761BFD8BC156B92ADBDE95859F32A052DFE44A08C248900
	// F217ECFE63D68FF2A0279A804EF70886D3FF522D333B6CFF58968AA227121EE8
	// Issue: It was observed but only reflected by fractions due to decimal precision
	assetKuji := common.NewCoin(common.KUJIAsset, cosmos.NewUint(34855807))
	retiringAsgards[0].SubFunds(common.NewCoins(assetKuji))
	activeAsgards[0].AddFunds(common.NewCoins(assetKuji))

	// KUJI.USK 550,784
	// total of txs:
	// 1E9CFFB59B808DD8C250856EAEC60D41F6765B0BA1DED1A1C73C06A20AC449BA
	// B664289CE8BC6FEFA69687666D90914E8091FD9E13A7D2561C76ADF3AE1EEC42
	// Issue: It was observed but only reflected by fractions due to decimal precision
	// check at height 13330680 vs 13330695
	// using new usk asset as current usk ticker is incorrect
	newUSKAsset, err := common.NewAsset("KUJI.USK")
	if err != nil {
		ctx.Logger().Error("fail to parse USK asset", "error", err)
		return
	}

	assetUSK := common.NewCoin(newUSKAsset, cosmos.NewUint(550784))
	retiringAsgards[0].SubFunds(common.NewCoins(assetUSK))
	activeAsgards[0].AddFunds(common.NewCoins(assetUSK))

	// ETH.ETH
	// total of tx:
	// 0xdda71421b93a00b1fb17dfd5f6b1300c61652a3db35788903cc8edd8fab87b46
	// Issue: 14 signers only, while it claims that there are 28 signers already
	// only with outbound for active vault, not a migration tx
	// 543498660
	assetEth := common.NewCoin(common.ETHAsset, cosmos.NewUint(543498660))
	activeAsgards[0].SubFunds(common.NewCoins(assetEth))

	// DASH.DASH
	// Total of missed tx value update:
	// 36.26406606
	// Issue: Outbound txs before observing migrate
	// It lead to loss because asgard balance was less than the outbound tx value
	// The diff is not significant because of deposits within same block range until migrate tx was observed
	// Block range: 13280355-13299851 migration finalized at 13315252
	assetDash := common.NewCoin(common.DASHAsset, cosmos.NewUint(3626406606))
	activeAsgards[0].SubFunds(common.NewCoins(assetDash))

	if err := mgr.Keeper().SetVault(ctx, retiringAsgards[0]); err != nil {
		msg := fmt.Sprintf("fail to save updates for the asgard vault with pubkey %s", retiringAsgards[0].PubKey.String())
		ctx.Logger().Error(msg, "error", err)
	}
	if err := mgr.Keeper().SetVault(ctx, activeAsgards[0]); err != nil {
		msg := fmt.Sprintf("fail to save updates for the asgard vault with pubkey %s", activeAsgards[0].PubKey.String())
		ctx.Logger().Error(msg, "error", err)
	}

	ctx.Logger().Info("Migrate store v124- fixing solvency amounts completed")
}

func migrateStoreV124PopulateDecimals(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Migrating store to v124 - correcting observed transaction amounts")

	// Map of TxID to correct amount in 1e8 format (test data for regtest)
	txAmountCorrections := map[string]cosmos.Uint{
		"0000000000000000000000000000000000000000000000000000000000000001": cosmos.NewUint(1161860000), // 11.618600 in 1e8 (test value)
		"0000000000000000000000000000000000000000000000000000000000000002": cosmos.NewUint(500000000),  // 5.0 in 1e8 (test value)
	}

	for txIDStr, correctAmount := range txAmountCorrections {
		txID, err := common.NewTxID(txIDStr)
		if err != nil {
			ctx.Logger().Error("fail to parse txID", "error", err, "txID", txIDStr)
			continue
		}

		// Process ObservedTxIn voter
		voterIn, err := mgr.Keeper().GetObservedTxInVoter(ctx, txID)
		if err != nil {
			ctx.Logger().Error("fail to get observed tx in voter", "error", err, "txID", txID)
		} else if len(voterIn.Txs) > 0 || !voterIn.Tx.Tx.ID.IsEmpty() {
			updateVoterAmount(ctx, &voterIn, correctAmount)
			mgr.Keeper().SetObservedTxInVoter(ctx, voterIn)
			ctx.Logger().Info("Updated observed tx in voter amount", "txID", txID, "amount", correctAmount)
		}

		// Process ObservedTxOut voter
		voterOut, err := mgr.Keeper().GetObservedTxOutVoter(ctx, txID)
		if err != nil {
			ctx.Logger().Error("fail to get observed tx out voter", "error", err, "txID", txID)
		} else if len(voterOut.Txs) > 0 || !voterOut.Tx.Tx.ID.IsEmpty() {
			updateVoterAmount(ctx, &voterOut, correctAmount)
			mgr.Keeper().SetObservedTxOutVoter(ctx, voterOut)
			ctx.Logger().Info("Updated observed tx out voter amount", "txID", txID, "amount", correctAmount)
		}
	}
}

func updateVoterAmount(ctx cosmos.Context, voter *ObservedTxVoter, correctAmount cosmos.Uint) {
	// Update main consensus tx coins
	if len(voter.Tx.Tx.Coins) > 0 {
		for i := range voter.Tx.Tx.Coins {
			voter.Tx.Tx.Coins[i].Amount = correctAmount
		}
	}

	// Update all observed txs coins
	for j := range voter.Txs {
		if len(voter.Txs[j].Tx.Coins) > 0 {
			for i := range voter.Txs[j].Tx.Coins {
				voter.Txs[j].Tx.Coins[i].Amount = correctAmount
			}
		}
	}
}

func migrateStoreV124(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v124", "error", err)
		}
	}()

	migrateStoreV124MintAztec(ctx, mgr)
	migrateStoreV124DropSavers(ctx, mgr)
	migrateStoreV124InitSwapperClout(ctx, mgr)
	migrateStoreV124FixSolvency(ctx, mgr)
	migrateStoreV124PopulateDecimals(ctx, mgr)
}

type RefundDroppedSaverV125 struct {
	txID   string
	toAddr string
	amount uint64
	asset  common.Asset
	chain  common.Chain
}

func migrateStoreV125RefundDroppedSavers(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Migrating store to v125 - refunding dropped savers")

	activeAsgards, err := mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	if err != nil || len(activeAsgards) == 0 {
		ctx.Logger().Error("fail to get active asgard vaults", "error", err)
		return
	}
	if len(activeAsgards) > 1 {
		signingTransactionPeriod := mgr.GetConstants().GetInt64Value(constants.SigningTransactionPeriod)
		activeAsgards = mgr.Keeper().SortBySecurity(ctx, activeAsgards, signingTransactionPeriod)
	}
	vaultPubKey := activeAsgards[0].PubKey

	txs := []RefundDroppedSaverV125{
		{
			txID:   "796738F702405E12CB64E27E791029685BAB67FCD373A498A8BF75705B7E0748",
			toAddr: "0x96d376f4b24e2e498bcd84fea77b2b18fbace851",
			amount: 503156,
			asset:  common.AETHAsset,
			chain:  common.ARBChain,
		},
	}

	for _, tx := range txs {
		txID, err := common.NewTxID(tx.txID)
		if err != nil {
			ctx.Logger().Error("fail to parse tx id", "error", err, "tx_id", tx.txID)
			continue
		}

		maxGas, err := mgr.GasMgr().GetMaxGas(ctx, tx.chain)
		if err != nil {
			ctx.Logger().Error("fail to get max gas", "error", err)
			continue
		}

		toi := TxOutItem{
			Chain:       tx.chain,
			InHash:      txID,
			ToAddress:   common.Address(tx.toAddr),
			Coin:        common.NewCoin(tx.asset, cosmos.NewUint(tx.amount)),
			MaxGas:      common.Gas{maxGas},
			GasRate:     int64(mgr.GasMgr().GetGasRate(ctx, tx.chain).Uint64()),
			VaultPubKey: vaultPubKey,
		}

		if err := mgr.TxOutStore().UnSafeAddTxOutItem(ctx, mgr, toi, ctx.BlockHeight()); err != nil {
			ctx.Logger().Error("fail to save tx out item for saver refund tx", "toi", toi, "error", err)
			continue
		}
	}

	// remove remaining synth assets from asgard
	moduleAddr := mgr.Keeper().GetModuleAccAddress(AsgardName)

	allBalances := mgr.Keeper().GetBalance(ctx, moduleAddr)

	for _, coin := range allBalances {
		asset, err := common.NewAsset(coin.Denom)
		if err != nil {
			continue
		}
		if asset.IsSyntheticAsset() {
			amount := cosmos.NewUintFromBigInt(coin.Amount.BigInt())
			if err := mgr.Keeper().SendFromModuleToModule(ctx, AsgardName, ModuleName, common.NewCoins(common.NewCoin(asset, amount))); err != nil {
				ctx.Logger().Error("fail to send from asgard to module", "error", err, "asset", asset.String(), "amount", coin.Amount)
				continue
			}
			if err := mgr.Keeper().BurnFromModule(ctx, ModuleName, common.NewCoin(asset, amount)); err != nil {
				ctx.Logger().Error("fail to burn synth asset", "error", err, "asset", asset.String(), "amount", coin.Amount)
				continue
			}
		}
	}

	ctx.Logger().Info("Completed v125 migration to refund dropped savers")
}

func migrateStoreV125UnbondBondProviders(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Migrating store to v125 - unbonding kuji")

	nodeAccounts := make(NodeAccounts, 0)
	naIterator := mgr.Keeper().GetNodeAccountIterator(ctx)
	defer naIterator.Close()
	for ; naIterator.Valid(); naIterator.Next() {
		var na NodeAccount
		if err := mgr.Keeper().Cdc().Unmarshal(naIterator.Value(), &na); err != nil {
			ctx.Logger().Error("fail to unmarshal node account", "error", err)
			continue
		}

		if na.Type == NodeTypeValidator {
			nodeAccounts = append(nodeAccounts, na)
		}
	}

	minBond := mgr.Keeper().GetConfigInt64(ctx, constants.MinimumBondInCacao)

	unbondAddresses := make([]unbondBondProvider, 0)
	for _, na := range nodeAccounts {
		totalUnbondAmount := cosmos.ZeroUint()
		bps, err := mgr.Keeper().GetBondProviders(ctx, na.NodeAddress)
		if err != nil {
			ctx.Logger().Error("fail to get bond providers", "error", err)
			continue
		}

		// Check bond providers for bonded kuji assets
		for _, bp := range bps.Providers {

			if !bp.HasBonded() {
				continue
			}

			var lps LiquidityProviders
			_, lps, err = mgr.Keeper().GetLPLiquidityBond(ctx, common.Address(bp.BondAddress.String()), na.NodeAddress)
			if err != nil {
				ctx.Logger().Error("fail to get bond provider liquidity", "error", err)
				continue
			}

			for _, lp := range lps {
				if lp.Asset.Chain.Equals(common.KUJIChain) {
					bondedUnits := lp.GetUnitsBondedToNode(na.NodeAddress)
					if !bondedUnits.IsZero() {
						var pool Pool
						pool, err = mgr.Keeper().GetPool(ctx, lp.Asset)
						if err == nil {
							cacaoValue := common.GetSafeShare(bondedUnits, pool.LPUnits, pool.BalanceCacao)
							cacaoFromAsset := pool.AssetValueInRune(common.GetSafeShare(bondedUnits, pool.LPUnits, pool.BalanceAsset))
							totalUnbondAmount = totalUnbondAmount.Add(cacaoValue).Add(cacaoFromAsset)
						}
					}
				}
			}

			unbondAddresses = append(unbondAddresses, unbondBondProvider{
				bondProviderAddress: bp.BondAddress.String(),
				nodeAccountAddress:  na.NodeAddress.String(),
			})
		}

		// verify that unbonding will not destablize the node
		nodeBondedAmount, err := mgr.Keeper().CalcNodeLiquidityBond(ctx, na)
		if err != nil {
			ctx.Logger().Error("fail to get node liquidity bond", "error", err)
			continue
		}
		if nodeBondedAmount.Sub(totalUnbondAmount).LT(cosmos.NewUint(uint64(minBond))) {
			ctx.Logger().Info("The remaining node bonded amount is less than the minimum bond", "node_bonded_amount", nodeBondedAmount.String(), "total_unbond_amount", totalUnbondAmount.String(), "minimum_bond", minBond)
			// not safe to unbond, remove the node from the list
			remainingBps := make([]unbondBondProvider, 0)
			for _, unbondAddress := range unbondAddresses {
				if unbondAddress.nodeAccountAddress == na.NodeAddress.String() {
					continue
				}
				remainingBps = append(remainingBps, unbondAddress)
			}
			unbondAddresses = remainingBps
		}

	}

	if len(unbondAddresses) == 0 {
		ctx.Logger().Info("No kuji bond providers found to unbond")
		return
	}

	ctx.Logger().Info("Unbonding kuji bond providers", "count", len(unbondAddresses))

	for _, unbondAddress := range unbondAddresses {
		nodeAcc, err := cosmos.AccAddressFromBech32(unbondAddress.nodeAccountAddress)
		if err != nil {
			ctx.Logger().Error("fail to parse address", "address", unbondAddress.nodeAccountAddress, "error", err)
			continue
		}

		bps, err := mgr.Keeper().GetBondProviders(ctx, nodeAcc)
		if err != nil {
			ctx.Logger().Error("fail to get bond providers", "address", nodeAcc, "error", err)
			continue
		}

		bpAcc, err := cosmos.AccAddressFromBech32(unbondAddress.bondProviderAddress)
		if err != nil {
			ctx.Logger().Error("fail to parse address", "address", unbondAddress.bondProviderAddress, "error", err)
			continue
		}

		// Get all LP positions for this bond provider
		_, lps, err := mgr.Keeper().GetLPLiquidityBond(ctx, common.Address(bpAcc.String()), nodeAcc)
		if err != nil {
			ctx.Logger().Error("fail to get bond provider liquidity", "error", err)
			continue
		}

		for _, lp := range lps {
			if lp.Asset.Chain.Equals(common.KUJIChain) {
				bondedUnits := lp.GetUnitsBondedToNode(nodeAcc)
				if !bondedUnits.IsZero() {
					ctx.Logger().Info("Unbonding KUJI LP bonded units",
						"bond_provider", bpAcc.String(),
						"asset", lp.Asset.String(),
						"units", bondedUnits.String(),
						"node_address", nodeAcc.String(),
					)

					lp.Unbond(nodeAcc, bondedUnits)

					mgr.Keeper().SetLiquidityProvider(ctx, lp)
				}
			}
		}

		providerBond, err := mgr.Keeper().CalcLPLiquidityBond(ctx, common.Address(bpAcc.String()), nodeAcc)
		if err != nil {
			ctx.Logger().Error("fail to get bond provider liquidity", "error", err)
			continue
		}

		if providerBond.IsZero() {
			// All LP units were unbonded, remove the provider
			bps.Unbond(bpAcc)
			if ok := bps.Remove(bpAcc); ok {
				ctx.Logger().Info("Removing bond provider no asset remaining bonded",
					"bond_provider", bpAcc.String())
				if err := mgr.Keeper().SetBondProviders(ctx, bps); err != nil {
					ctx.Logger().Error("fail to save bond providers", "address", bpAcc, "error", err)
				}
			}

		} else {
			ctx.Logger().Info("Provider bond is not zero, skipping", "amount", providerBond.String())
		}
	}

	ctx.Logger().Info("Completed unbonding kuji bond providers")
}

func migrateStoreV125RetryFailedOutbounds(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Migrating store to v125 - retrying failed outbounds")

	failedOutbounds := []failedOutbound{
		{
			txID:      common.TxID("846B538511EE39BD5BEA2A97545AC14E9928D0A932EA4E31A1F55846442BE284"),
			chain:     common.ARBChain,
			toAddress: common.Address("0xad249d9c23a3c59fe91367559ed5449cc4ebc983"),
			asset:     common.AUSDTAsset,
			amount:    cosmos.NewUint(8588331700),
		},
	}

	retryFailedOutbounds(ctx, mgr, failedOutbounds)
	ctx.Logger().Info("Completed v125 migration - retrying failed outbounds")
}

func migrateStoreV125(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v125", "error", err)
		}
	}()

	testCase := os.Getenv("TEST_CASE")
	if testCase == "RefundDroppedSaver" {
		migrateStoreV125RefundDroppedSavers(ctx, mgr)
	} else if testCase == "UnbondKujiProviders" {
		migrateStoreV125UnbondBondProviders(ctx, mgr)
	} else if testCase == "RetryFailedOutbounds" {
		migrateStoreV125RetryFailedOutbounds(ctx, mgr)
	}
}

func migrateStoreV126(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v126", "error", err)
		}
	}()
}

func migrateStoreV127RequeueDanglingAction(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Migrating store to v127 - requeue dangling action tx")

	destinationAddressString := "t1bNTTjS2T4PsZ9PV6nPXMWYkNWkhK4pYor"
	txHash := "5B27D8F834422C34C1AB9FF218ED662263AE3FFCB94F2B72A5D60CEA86747CAB"
	txID, err := common.NewTxID(txHash)
	if err != nil {
		ctx.Logger().Error("fail to parse tx hash", "error", err, "txHash", txHash)
		return
	}

	// update voter -->
	voter, err := mgr.Keeper().GetObservedTxInVoter(ctx, txID)
	if err != nil {
		ctx.Logger().Error("fail to get observed tx in voter", "error", err, "txID", txID)
		return
	}

	newMemo := fmt.Sprintf("=:z:%s:0/5/0:leo/lref:28/12", destinationAddressString)
	voter.Tx.Tx.Memo = newMemo

	for i, tx := range voter.Txs {
		tx.Tx.Memo = newMemo
		voter.Txs[i] = tx
	}

	for i := 0; i < len(voter.Actions); i++ {
		if voter.Actions[i].Chain.Equals(common.ZECChain) {
			destinationAddress, err := common.NewAddress(destinationAddressString, mgr.Keeper().GetVersion())
			if err != nil {
				ctx.Logger().Error("fail to parse address", "error", err)
				return
			}
			voter.Actions[i].ToAddress = destinationAddress
			break
		}
	}
	mgr.Keeper().SetObservedTxInVoter(ctx, voter)
	// <-- update voter

	requeueDanglingActions(ctx, mgr, common.TxIDs{txID})

	ctx.Logger().Info("Completed v127 migration - completed requeue dangling action tx")
}

func migrateStoreV127RemoveEd25519Pubkey(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Migrating store to v127 - removing ed25519 pubkey from all nodes")

	naIterator := mgr.Keeper().GetNodeAccountIterator(ctx)
	defer naIterator.Close()

	successCount := 0
	failCount := 0
	for ; naIterator.Valid(); naIterator.Next() {
		var na NodeAccount
		if err := mgr.Keeper().Cdc().Unmarshal(naIterator.Value(), &na); err != nil {
			ctx.Logger().Error("fail to unmarshal node account", "error", err)
			failCount++
			continue
		}

		if !na.PubKeySet.Ed25519.IsEmpty() {
			na.PubKeySet.Ed25519 = common.EmptyPubKey
			if err := mgr.Keeper().SetNodeAccount(ctx, na); err != nil {
				ctx.Logger().Error("fail to save node account", "error", err, "node_address", na.NodeAddress.String())
				failCount++
				continue
			}
			successCount++
		}
	}

	ctx.Logger().Info("Completed v127 migration - removed ed25519 pubkey", "success_count", successCount, "fail_count", failCount)
}

func migrateStoreV127RetryFailedOutbounds(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Migrating store to v127 - retrying failed outbounds")

	failedOutbounds := []failedOutbound{
		// Transaction: 779C0204693BF2F4B56B270F1A612B88927EA95F3AE92B550DA837CF384117D4
		// BTC.BTC swap to ARB.USDC
		// {"level":"error","toi.Coin":{"asset":"ARB.USDC-0XAF88D065E77C8CC2239327C5EDB3A432268E5831","amount":"782385681800"},"toi.InHash":"779C0204693BF2F4B56B270F1A612B88927EA95F3AE92B550DA837CF384117D4",
		// "time":"2025-11-25T15:59:57Z","caller":"/app/x/mayachain/helpers.go:1724","message":"fail to refund non-native tx, leaving coins in vault"}
		makeFailedOutbound(common.TxID("779C0204693BF2F4B56B270F1A612B88927EA95F3AE92B550DA837CF384117D4"), common.ARBChain, common.Address("0x9f15730c300450684fa1ac8582efecb8b0b810b3"), common.AUSDCAsset, cosmos.NewUint(782385681800)),
	}
	retryFailedOutbounds(ctx, mgr, failedOutbounds)
	ctx.Logger().Info("Completed v127 migration - retrying failed outbounds")
}

func migrateStoreV127FakeDeposits(ctx cosmos.Context, mgr *Mgrs) {
	type fakeDeposit struct {
		targetAsset     common.Asset
		destinationAddr string
		targetAmount    cosmos.Uint
	}

	deposits := []fakeDeposit{
		{
			targetAsset:     common.ETHAsset,
			destinationAddr: "0xA38805f679156391112A89d3ea0be94a27e5bC80",
			targetAmount:    cosmos.NewUint(774000000), // 7.74
		},
		{
			targetAsset:     common.ZECAsset,
			destinationAddr: "t1bNTTjS2T4PsZ9PV6nPXMWYkNWkhK4pYor",
			targetAmount:    cosmos.NewUint(5000000000), // 50
		},
		{
			targetAsset:     common.USDTAsset,
			destinationAddr: "0xA38805f679156391112A89d3ea0be94a27e5bC80",
			targetAmount:    cosmos.NewUint(1000000000000), // 10,000
		},
		{
			targetAsset:     common.DASHAsset,
			destinationAddr: "XuCStbhLFTy9euhhZPYdrQnSjGzRamu3Uk",
			targetAmount:    cosmos.NewUint(21900000000), // 219
		},
		{
			targetAsset:     common.AETHAsset,
			destinationAddr: "0xA38805f679156391112A89d3ea0be94a27e5bC80",
			targetAmount:    cosmos.NewUint(215000000), // 2.15
		},
		{
			targetAsset:     common.KUJIAsset,
			destinationAddr: "kujira1ce8twfde5faj732k77vpl0dpnsz9p3gyeeyppu",
			targetAmount:    cosmos.NewUint(2313862000000), // 23,138.62
		},
		{
			targetAsset:     common.USKAsset,
			destinationAddr: "kujira1ce8twfde5faj732k77vpl0dpnsz9p3gyeeyppu",
			targetAmount:    cosmos.NewUint(19000000000), // 190
		},
	}

	activeAsgards, err := mgr.Keeper().GetAsgardVaultsByStatus(ctx, ActiveVault)
	if err != nil || len(activeAsgards) == 0 {
		ctx.Logger().Error("fail to get active asgard vaults", "error", err)
		return
	}
	vault := activeAsgards[0]
	vaultPubKey := vault.PubKey

	for _, deposit := range deposits {
		// Generate unique TxID based on deposit details
		fromAddr, err := vaultPubKey.GetAddress(deposit.targetAsset.Chain)
		if err != nil {
			ctx.Logger().Error("fail to get vault address", "chain", deposit.targetAsset.Chain, "error", err)
			continue
		}

		toAddr, err := common.NewAddress(deposit.destinationAddr, mgr.GetVersion())
		if err != nil {
			ctx.Logger().Error("fail to parse destination address", "address", deposit.destinationAddr, "error", err)
			continue
		}

		coins := common.NewCoins(common.NewCoin(deposit.targetAsset, deposit.targetAmount))
		memo := fmt.Sprintf("=:%s:%s", deposit.targetAsset, toAddr)
		txHash := makeTxID(fromAddr, fromAddr, coins, memo)

		txID, err := common.NewTxID(txHash)
		if err != nil {
			ctx.Logger().Error("fail to create tx id", "error", err)
			continue
		}

		vaultAddress, err := vaultPubKey.GetAddress(deposit.targetAsset.Chain)
		if err != nil {
			ctx.Logger().Error("fail to get vault address for chain", "chain", deposit.targetAsset.Chain, "error", err)
			continue
		}

		chainHeight, err := mgr.Keeper().GetLastChainHeight(ctx, deposit.targetAsset.Chain)
		if err != nil {
			ctx.Logger().Error("fail to get chain height", "chain", deposit.targetAsset.Chain, "error", err)
			chainHeight = ctx.BlockHeight() // fallback
		}

		observedTx := NewObservedTx(
			common.Tx{
				ID:          txID,
				Chain:       deposit.targetAsset.Chain,
				FromAddress: vaultAddress, // Fake from address (vault)
				ToAddress:   vaultAddress, // To vault
				Coins:       coins,
				Gas: common.Gas{
					{
						Asset:  deposit.targetAsset.Chain.GetGasAsset(),
						Amount: cosmos.ZeroUint(),
					},
				},
				Memo: memo,
			},
			chainHeight,
			vaultPubKey,
			chainHeight,
		)

		observedTx.Status = types.Status_done

		voter := NewObservedTxVoter(txID, []ObservedTx{observedTx})
		voter.Tx = observedTx
		voter.Height = ctx.BlockHeight()
		voter.FinalisedHeight = ctx.BlockHeight()

		mgr.Keeper().SetObservedTxInVoter(ctx, voter)

		maxGas, err := mgr.GasMgr().GetMaxGas(ctx, deposit.targetAsset.Chain)
		if err != nil {
			ctx.Logger().Error("fail to get max gas", "chain", deposit.targetAsset.Chain, "error", err)
			continue
		}
		gasRate := mgr.GasMgr().GetGasRate(ctx, deposit.targetAsset.Chain)

		txOutItem := TxOutItem{
			Chain:       deposit.targetAsset.Chain,
			ToAddress:   toAddr,
			Coin:        common.NewCoin(deposit.targetAsset, deposit.targetAmount),
			InHash:      txID,
			MaxGas:      common.Gas{maxGas},
			GasRate:     int64(gasRate.Uint64()),
			Memo:        fmt.Sprintf("OUT:%s", txID),
			VaultPubKey: vaultPubKey,
		}

		err = mgr.TxOutStore().UnSafeAddTxOutItem(ctx, mgr, txOutItem, ctx.BlockHeight())
		if err != nil {
			ctx.Logger().Error("fail to add fake deposit outbound", "asset", deposit.targetAsset, "error", err)
			continue
		}

		ctx.Logger().Info("Created fake deposit",
			"asset", deposit.targetAsset,
			"amount", deposit.targetAmount,
			"destination", deposit.destinationAddr,
			"txID", txID)
	}

	ctx.Logger().Info("Completed v127 fake deposits migration", "count", len(deposits))
}

func migrateStoreV127(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v127", "error", err)
		}
	}()

	testCase := os.Getenv("TEST_CASE")

	if testCase == "RequeueDanglingAction" {
		migrateStoreV127RequeueDanglingAction(ctx, mgr)
	} else if testCase == "RemoveEd25519Pubkey" {
		migrateStoreV127RemoveEd25519Pubkey(ctx, mgr)
	} else if testCase == "RetryFailedOutbounds" {
		migrateStoreV127RetryFailedOutbounds(ctx, mgr)
	} else if testCase == "FakeDeposits" {
		migrateStoreV127FakeDeposits(ctx, mgr)
	}

	var err error
	if err = migrateLegacy1e8TransactionFeeRate(ctx, mgr); err != nil {
		ctx.Logger().Info("Fail to migrate Legacy 1e8 Transaction Fee Rates", "error", err)
	}
}

// migrateStoreV129CompensateAllPoolLPs injects CACAO from Reserve into each pool's
// balance to compensate LPs for the v127 double-fee-deduction bug.
//
// During v127 (blocks 14,945,597 to 15,215,533), non-MAYA pool swap fees were
// sent to Reserve at swap time AND again deducted via deductPoolRewardDeficit at
// end-of-block, causing 156% of fees to flow to Reserve instead of the normal 56%.
// The Reserve accumulated an excess of 10,797,661,914,330,906 base CACAO units
// (~1,079,766 CACAO) during this window.
//
// Compensation is distributed proportionally to each pool's cumulative swap fees
// during the bug window (blocks 14,945,597–15,215,533). This matches the harm
// mechanism: deductPoolRewardDeficit allocated the second deduction per pool in
// proportion to poolFees/totalFees, so harm scaled with fee volume, not depth.
// CACAO is injected directly into pool.BalanceCacao, benefiting all current LP
// holders proportionally upon withdrawal. MAYA.MAYA is excluded as its fees did
// not enter the liquidity fee accumulator (they went to MayaAutoBuyer instead).
func migrateStoreV129CompensateAllPoolLPs(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Processing v129 LP compensation for v127 double-fee bug across all pools")

	type poolEntry struct {
		asset           common.Asset
		feesInBugWindow uint64 // cumulative LP fees (CACAO base units) for v127 bug window
	}

	// Assets without predefined constants in common/asset.go.
	arbGLDAsset, err := common.NewAsset("ARB.GLD-0XAFD091F140C21770F4E5D53D26B2859AE97555AA")
	if err != nil {
		ctx.Logger().Error("fail to parse ARB.GLD asset for v127 compensation", "error", err)
		return
	}
	arbLEOAsset, err := common.NewAsset("ARB.LEO-0X93864D81175095DD93360FFA2A529B8642F76A6E")
	if err != nil {
		ctx.Logger().Error("fail to parse ARB.LEO asset for v127 compensation", "error", err)
		return
	}
	arbYUMAsset, err := common.NewAsset("ARB.YUM-0X9F41B34F42058A7B74672055A5FAE22C4B113FD1")
	if err != nil {
		ctx.Logger().Error("fail to parse ARB.YUM asset for v127 compensation", "error", err)
		return
	}
	ethMOCAAsset, err := common.NewAsset("ETH.MOCA-0X53312F85BBA24C8CB99CFFC13BF82420157230D3")
	if err != nil {
		ctx.Logger().Error("fail to parse ETH.MOCA asset for v127 compensation", "error", err)
		return
	}

	// Cumulative LP fees per pool during the v127 bug window (blocks 14,945,597–15,215,533).
	// Source: Midgard earnings history for the matching Unix timestamps:
	//
	//   GET https://midgard.mayachain.info/v2/history/earnings?from=1769449538&to=1771013059
	//
	// Each entry is pools[].totalLiquidityFeesRune from the response, in base CACAO units
	// (1 CACAO = 1_0000000000 base units). Numeric literals use an underscore at the
	// 10^10 boundary: e.g. 11139_3612491122 = 11,139 CACAO + 3,612,491,122 base units.
	// MAYA.MAYA is excluded — its fees bypassed the liquidity fee accumulator and went
	// to MayaAutoBuyer, so it was not double-deducted.
	pools := []poolEntry{
		{common.AETHAsset, 11139_3612491122},  //  11,139 CACAO
		{arbGLDAsset, 688333378},              //   0.069 CACAO (< 1 CACAO)
		{arbLEOAsset, 46_6893139118},          //      46 CACAO
		{common.AUSDCAsset, 6995_2427767419},  //   6,995 CACAO
		{common.AUSDTAsset, 4675_3016748120},  //   4,675 CACAO
		{common.AWBTCAsset, 74257_2639015920}, //  74,257 CACAO
		{common.AWSTETHAsset, 5_8525272390},   //       5 CACAO
		{arbYUMAsset, 156_1437627947},         //     156 CACAO
		{common.BTCAsset, 231397_4739705676},  // 231,397 CACAO
		{common.DASHAsset, 19777_2964467936},  //  19,777 CACAO
		{common.ETHAsset, 190022_8633768703},  // 190,022 CACAO
		{ethMOCAAsset, 5421_4502446551},       //   5,421 CACAO
		{common.USDCAsset, 58099_3911281263},  //  58,099 CACAO
		{common.USDTAsset, 149480_9378225223}, // 149,480 CACAO
		{common.WSTETHAsset, 2_4038947184},    //       2 CACAO
		{common.KUJIAsset, 18_3159962023},     //      18 CACAO
		{common.RUNEAsset, 75838_6117774525},  //  75,838 CACAO
		{common.XRDAsset, 1822_7287933617},    //   1,822 CACAO
		{common.ZECAsset, 308885_8310255040},  // 308,885 CACAO
	}

	// Reserve balance at the start and end of the v127 bug window, from:
	//
	//   GET https://mayanode.mayachain.info/mayachain/balance/module/reserve?height=14945597
	//   GET https://mayanode.mayachain.info/mayachain/balance/module/reserve?height=15215533
	//
	// Reserve CACAO at block 14,945,597 (bug start): 96,274,903,542,357
	// Reserve CACAO at block 15,215,533 (bug end):   10,893,936,817,873,263
	// Raw delta (end − start):                       10,797,661,914,330,906 base units (~1,079,766 CACAO)
	//
	// The raw delta includes ~3.4% of legitimate reserve accumulation from normal protocol
	// operations (e.g. gas fees) that would have occurred regardless of the bug. The true
	// bug-only excess is ~1,042,857 CACAO — confirmed by measuring the post-v128 normal
	// accumulation rate (~24,882 CACAO over 181,980 blocks), which extrapolates to ~36,908
	// CACAO over the 269,936-block v127 window (1,079,766 − 36,908 ≈ 1,042,858 CACAO).
	//
	// totalExcess is capped at 1,050,000 CACAO — below the raw delta but above the true
	// bug-only excess — because the Reserve balance at migration time (~1,063,947 CACAO)
	// is insufficient to cover the full raw delta after also reserving ~6,236 CACAO for
	// migrateStoreV129CompensateWithdrawnLPs (~1,063,947 − 6,236 = ~1,057,711 CACAO max).
	// At 1,050,000 CACAO this leaves ~7,711 CACAO headroom and still intentionally errs
	// in LPs' favor vs the true bug-only excess of ~1,042,857 CACAO.
	totalExcess := cosmos.NewUint(1050000_0000000000)

	// Sum of all 19 feesInBugWindow values above (1,138,043 CACAO).
	// poolShare = feesInBugWindow * totalExcess / totalAllFeesInWindow
	totalAllFeesInWindow := cosmos.NewUint(1138043_2285163155)

	// Compute proportional amounts.
	type poolAmount struct {
		asset  common.Asset
		amount cosmos.Uint
	}

	var poolAmounts []poolAmount
	totalToSend := cosmos.ZeroUint()

	for _, entry := range pools {
		amount := cosmos.NewUint(entry.feesInBugWindow).Mul(totalExcess).Quo(totalAllFeesInWindow)
		if amount.IsZero() {
			continue
		}
		poolAmounts = append(poolAmounts, poolAmount{entry.asset, amount})
		totalToSend = totalToSend.Add(amount)
	}

	if totalToSend.IsZero() {
		ctx.Logger().Info("No v127 compensation to send")
		return
	}

	// Pre-validate: fetch all pools before moving any funds. GetPool returns a
	// zero-value pool (no error) for non-existent pools, so PoolExist is used to
	// distinguish a genuinely missing pool from a KV unmarshal failure.
	type poolUpdate struct {
		pool   Pool
		amount cosmos.Uint
	}
	updates := make([]poolUpdate, 0, len(poolAmounts))
	for _, pa := range poolAmounts {
		if !mgr.Keeper().PoolExist(ctx, pa.asset) {
			ctx.Logger().Error("pool does not exist for v127 compensation, aborting migration", "pool", pa.asset.String())
			return
		}
		pool, err := mgr.Keeper().GetPool(ctx, pa.asset)
		if err != nil {
			ctx.Logger().Error("fail to get pool for v127 compensation, aborting migration", "pool", pa.asset.String(), "error", err)
			return
		}
		updates = append(updates, poolUpdate{pool, pa.amount})
	}

	// All pools validated — now commit the single Reserve → Asgard transfer.
	coin := common.NewCoin(common.BaseAsset(), totalToSend)
	if err := mgr.Keeper().SendFromModuleToModule(ctx, ReserveName, AsgardName, common.NewCoins(coin)); err != nil {
		ctx.Logger().Error("fail to send v127 compensation from reserve to asgard", "error", err)
		return
	}

	// Inject into each pre-fetched pool's CACAO balance.
	// SetPool failure here is theoretically unreachable (pool was just read), but
	// track any stranded amount so operators can detect and remediate.
	strandedTotal := cosmos.ZeroUint()
	for _, upd := range updates {
		upd.pool.BalanceCacao = upd.pool.BalanceCacao.Add(upd.amount)
		if err := mgr.Keeper().SetPool(ctx, upd.pool); err != nil {
			ctx.Logger().Error("fail to set pool for v127 compensation, CACAO stranded in Asgard",
				"pool", upd.pool.Asset.String(), "amount", upd.amount, "error", err)
			strandedTotal = strandedTotal.Add(upd.amount)
			continue
		}
		ctx.Logger().Info("Compensated pool for v127 bug", "pool", upd.pool.Asset.String(), "amount", upd.amount)
	}
	if !strandedTotal.IsZero() {
		ctx.Logger().Error("v129 migration completed with unattributed CACAO in Asgard", "stranded_total", strandedTotal)
	}

	ctx.Logger().Info("Completed v129 LP compensation across all pools", "total", totalToSend)
}

// migrateStoreV129CompensateWithdrawnLPs is the regtest version of the chaosnet function.
// It sends a fixed test amount to the pig test account to verify the compensation mechanism,
// since the regression test environment does not simulate the actual v127 bug-window withdrawals.
func migrateStoreV129CompensateWithdrawnLPs(ctx cosmos.Context, mgr *Mgrs) {
	ctx.Logger().Info("Processing v129 direct compensation for LPs who withdrew during v127 bug window")

	type lpEntry struct {
		address string
		amount  uint64 // base CACAO units (1 CACAO = 1_0000000000)
	}

	lps := []lpEntry{
		// pig test account — 1,000 CACAO test compensation
		{"tmaya1qk8c8sfrmfm0tkncs0zxeutc8v5mx3pjjcq6rv", 1000_0000000000},
	}

	// Pre-validate all addresses before transferring any funds.
	type parsedEntry struct {
		acc    cosmos.AccAddress
		amount cosmos.Uint
	}
	parsed := make([]parsedEntry, 0, len(lps))
	totalToSend := cosmos.ZeroUint()
	for _, lp := range lps {
		acc, err := cosmos.AccAddressFromBech32(lp.address)
		if err != nil {
			ctx.Logger().Error("fail to decode withdrawn LP address, aborting v129 compensation", "address", lp.address, "error", err)
			return
		}
		amount := cosmos.NewUint(lp.amount)
		parsed = append(parsed, parsedEntry{acc, amount})
		totalToSend = totalToSend.Add(amount)
	}

	if totalToSend.IsZero() {
		ctx.Logger().Info("No v127 withdrawn LP compensation to send")
		return
	}

	// Send each compensation directly from Reserve to the LP's Maya account.
	for i, entry := range parsed {
		coin := common.NewCoin(common.BaseAsset(), entry.amount)
		if err := mgr.Keeper().SendFromModuleToAccount(ctx, ReserveName, entry.acc, common.NewCoins(coin)); err != nil {
			ctx.Logger().Error("fail to send v127 withdrawn LP compensation from reserve",
				"address", lps[i].address, "amount", entry.amount, "error", err)
			continue
		}
		ctx.Logger().Info("Compensated withdrawn LP for v127 bug",
			"address", lps[i].address, "amount", entry.amount)
	}

	ctx.Logger().Info("Completed v129 withdrawn LP compensation", "total", totalToSend)
}

func migrateStoreV129(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v129", "error", err)
		}
	}()

	migrateStoreV129CompensateAllPoolLPs(ctx, mgr)
	migrateStoreV129CompensateWithdrawnLPs(ctx, mgr)
	if err := adjustAssetFeeMultipliers(ctx, mgr); err != nil {
		ctx.Logger().Error("fail to adjust asset fee multipliers", "error", err)
	}

	ctx.Logger().Info("Completed v129 store migration")
}

// migrateStoreV130 is the regtest version of the chaosnet function.
// It uses two test accounts (dog and fox) with small representative amounts across
// two assets (BTC.BTC and THOR.RUNE) to verify the LP-unit and bond restoration.
// Three entries simulate the multi-block pattern from mainnet: two separate slash
// amounts for dog/BTC (from different blocks) and one for fox/RUNE. Both LPs are
// bonded to the dog node so the test can verify per-node bond restoration.
func migrateStoreV130(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v130", "error", err)
		}
	}()

	polAccAddress, err := mgr.Keeper().GetModuleAddress(ReserveName)
	if err != nil {
		ctx.Logger().Error("fail to get Reserve module address for v130 slash compensation", "error", err)
		return
	}
	polAddress := common.Address(polAccAddress.String())

	type entry struct {
		lp    string
		node  string
		asset common.Asset
		units uint64
	}

	const dogNode = "tmaya1zf3gsk7edzwl9syyefvfhle37cjtql35hdgtzt"
	entries := []entry{
		// dog account (tmaya1zf3gsk7edzwl9syyefvfhle37cjtql35hdgtzt) — simulates two blocks of BTC slashes
		{"tmaya1zf3gsk7edzwl9syyefvfhle37cjtql35hdgtzt", dogNode, common.BTCAsset, 100_000_000},
		{"tmaya1zf3gsk7edzwl9syyefvfhle37cjtql35hdgtzt", dogNode, common.BTCAsset, 50_000_000},
		// fox account (tmaya13wrmhnh2qe98rjse30pl7u6jxszjjwl4fd6gwn) — simulates one block of RUNE slash
		{"tmaya13wrmhnh2qe98rjse30pl7u6jxszjjwl4fd6gwn", dogNode, common.RUNEAsset, 200_000_000},
	}

	var applied, skipped int
	totalRestored := cosmos.ZeroUint()
	totalDeducted := cosmos.ZeroUint()

	for _, e := range entries {
		lpAddr := common.Address(e.lp)
		units := cosmos.NewUint(e.units)

		// The slash called lp.Unbond(node, units), reducing the per-node bonded-units
		// bookkeeping as well as lp.Units. Restoring lp.Units alone would leave
		// CalcNodeLiquidityBond under-reporting the affected node's bond, so we also
		// re-bond the units to the same node (the exact inverse of the slash).
		nodeAcc, err := cosmos.AccAddressFromBech32(e.node)
		if err != nil {
			ctx.Logger().Error("fail to parse node address for v130 slash compensation",
				"node", e.node, "lp", e.lp, "asset", e.asset, "error", err)
			skipped++
			continue
		}

		lp, err := mgr.Keeper().GetLiquidityProvider(ctx, e.asset, lpAddr)
		if err != nil {
			ctx.Logger().Error("fail to get LP for v130 slash compensation",
				"lp", e.lp, "asset", e.asset, "error", err)
			skipped++
			continue
		}

		polLP, err := mgr.Keeper().GetLiquidityProvider(ctx, e.asset, polAddress)
		if err != nil {
			ctx.Logger().Error("fail to get POL LP for v130 slash compensation",
				"asset", e.asset, "error", err)
			skipped++
			continue
		}

		// POL must hold the units being returned. Capping the deduction while still
		// adding the full amount to the LP would grow the pool's total LP_units
		// (create units), breaking the redistribute-not-create invariant. This should
		// never happen (POL received these exact units during the slash), so skip the
		// entry loudly instead of silently under-compensating POL.
		if units.GT(polLP.Units) {
			ctx.Logger().Error("POL LP units insufficient for v130 slash revert, skipping entry",
				"lp", e.lp, "asset", e.asset, "needed", units, "available", polLP.Units)
			skipped++
			continue
		}

		lp.Units = lp.Units.Add(units)
		lp.Bond(nodeAcc, units)
		polLP.Units = polLP.Units.Sub(units)

		mgr.Keeper().SetLiquidityProviders(ctx, LiquidityProviders{lp, polLP})
		totalRestored = totalRestored.Add(units)
		totalDeducted = totalDeducted.Add(units)
		applied++
	}

	if skipped == 0 {
		ctx.Logger().Info("Completed v130 invalid XRD slash compensation",
			"applied", applied, "total", len(entries),
			"lp_units_restored", totalRestored.String(), "pol_units_deducted", totalDeducted.String())
	} else {
		ctx.Logger().Error("Completed v130 invalid XRD slash compensation with skipped entries",
			"applied", applied, "skipped", skipped, "total", len(entries),
			"lp_units_restored", totalRestored.String(), "pol_units_deducted", totalDeducted.String())
	}

	// Reschedule a stale ZEC outbound recorded on MAYAChain but absent from the
	// canonical ZEC chain (regtest equivalent of the mainnet hardfork rescue).
	// The voter/out tx are seeded by the store/reschedule-stale-outbound suite.
	rescheduleStaleOutbounds(ctx, mgr, []staleOutbound{
		{
			inboundHash:  "1111111111111111111111111111111111111111111111111111111111111111",
			staleOutHash: "2222222222222222222222222222222222222222222222222222222222222222",
		},
	})

	// Regression coverage for dropQueuedOutbounds + deductVaultCoin
	// (suites/store/drop-queued-ada-outbound).
	dropQueuedOutbounds(ctx, mgr, common.ADAChain, 1,
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	deductVaultCoin(ctx, mgr, common.ADAAsset, cosmos.NewUint(100000000))
}

// migrateStoreV131 mirrors the mainnet v131 migration: re-queue an ADA outbound whose
// Actions item was left dangling by the v1.130.0 recovery bug. The voter is seeded by
// the store/requeue-orphaned-ada-outbound suite; the call is a no-op otherwise.
func migrateStoreV131(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v131", "error", err)
		}
	}()

	inHash, err := common.NewTxID("4444444444444444444444444444444444444444444444444444444444444444")
	if err != nil {
		ctx.Logger().Error("fail to parse orphaned ADA outbound hash", "error", err)
		return
	}
	requeueDanglingActions(ctx, mgr, common.TxIDs{inHash})

	ctx.Logger().Info("Completed v131 store migration")
}

// migrateStoreV133 mirrors the mainnet v133 CACAO recovery migration on a
// regtest-scaled state. Bitol on !853 asked for a regression that exercises
// the actual recovery code path with mainnet-shaped state so the bank-module
// permission bugs caught in Fable-5.1 review (C1: mint must land in
// ModuleName not AsgardName, then SendFromModuleToModule → Asgard; and the
// mirror on the burn side: Y burn must route through ModuleName's Burner
// permission, not attempted directly on the attacker's account) are caught
// pre-tag if they ever regress.
//
// This variant is intentionally a scaled subset of the mainnet S0-S9 flow —
// enough to exercise every distinct on-chain primitive the mainnet migration
// uses, so a future edit that breaks any of them fails the regression suite
// before it can ship.
//
// Steps exercised (mirror mainnet's S-numbering, v9 basis Y=burn):
//
//	S0: precondition — HaltChainGlobal effective check.
//	S1: attacker LP zero via RemoveLiquidityProvider.
//	S2: honest LP zero + CacaoDepositValue capture for later make-good.
//	S3: attacker trade-account zero (units + pro-rata Depth debit).
//	S4: retire test ARB.LINK synth (SendFromModuleToModule → ModuleName,
//	    BurnFromModule) + RemovePool base and synth.
//	S7: BURN attacker Y — SendFromAccountToModule(attacker → ModuleName)
//	    + BurnFromModule(ModuleName). v9 basis: Y is cosmos-native burned,
//	    NOT seized to Asgard. Supply decrement.
//	S8: mint (M + make_good) to ModuleName, then SendFromModuleToModule →
//	    AsgardName. This is the C1-class code path.
//	S8b: send make_good from AsgardName → honest LP refund address.
//	S9: assert attacker CACAO == 0 (S7 landed) and asgard delta matches
//	    expected M inflow (Y did NOT flow into asgard under burn-Y).
//
// State is seeded by test/regression/suites/store/v133-cacao-recovery.yaml.
// If the required state is not present (running under a different suite),
// the fixture logs and returns nil so it does not falsely fail unrelated
// regression runs.
func migrateStoreV133(ctx cosmos.Context, mgr *Mgrs) error {
	// Regtest-scaled config. Addresses use tmaya1/regtest prefixes so
	// bech32 decode uses the regtest hrp. Amounts are small enough to be
	// readable in genesis YAML while still exercising cosmos.Uint math.
	//
	// Attacker = fox account (tmaya13wrmhnh2qe98rjse30pl7u6jxszjjwl4fd6gwn,
	// per v130 regtest fixture), honest LP = cat account
	// (tmaya1uuds8pd92qnnq0udw0rpg0szpgcslc9p8gps0z) — distinct from dog
	// (the node signer) so the tx-version-bump signer keeps enough CACAO
	// for its own gas after the S7 burn.
	//
	// Under Bitol !853 review !28: the regtest twin now calls the SHARED
	// migrateStoreV133WithParams (manager_store_v133_shared.go) rather
	// than duplicating an inline body — a divergence between the two
	// paths is exactly the class of bug the review flagged. The regtest
	// suite passes SkipModelledCutApply=true and SkipS9Invariants=true
	// so the fixture (which doesn't seed the mainnet 29-pool ledger) can
	// still exercise every distinct on-chain primitive (RemoveLP,
	// TradeAccount zero, RemovePool, Module burn/mint chain, refund
	// send) without needing to satisfy the mainnet invariant. Wrapper
	// asserts the asgard-delta expected under the regtest fixture below.
	const (
		regtestARBLinkAsset = "ARB.LINK-0X0000000000000000000000000000000000000133"
		regtestAttackerAddr = "tmaya13wrmhnh2qe98rjse30pl7u6jxszjjwl4fd6gwn" // fox
		regtestHonestLPAddr = "tmaya1uuds8pd92qnnq0udw0rpg0szpgcslc9p8gps0z" // cat
		// Treasury bech32 is not read by the shared body (asset
		// outbounds are locked off); kept only to populate the param.
		regtestTreasuryAddr = "tmaya1uuds8pd92qnnq0udw0rpg0szpgcslc9p8gps0z"
	)

	// Compute the asgard baseline before the migration runs so the
	// wrapper delta assert can reference it. If the halt-gate short-
	// circuit fires inside WithParams (unrelated regression run), the
	// delta assert also short-circuits below.
	haltGlobal, _ := mgr.Keeper().GetMimir(ctx, "HaltChainGlobal")
	if haltGlobal <= 0 || haltGlobal >= ctx.BlockHeight() {
		ctx.Logger().Info("v133 regtest: HaltChainGlobal not effective, skipping (unrelated regression run)",
			"haltGlobal", haltGlobal, "height", ctx.BlockHeight())
		return nil
	}
	asgardBefore := mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName)

	// Read attacker Y baseline for the wrapper log — WithParams reads it
	// too internally, but the wrapper's asgard-delta explanation names
	// yAmt and it's cheap to read once here.
	attackerAcc, err := sdk.AccAddressFromBech32(regtestAttackerAddr)
	if err != nil {
		return fmt.Errorf("v133 regtest: bad attacker address: %w", err)
	}
	attackerBal := mgr.Keeper().GetBalance(ctx, attackerAcc)
	yAmt := cosmos.ZeroUint()
	for _, c := range attackerBal {
		if c.Denom == common.BaseNative.Native() {
			yAmt = cosmos.NewUintFromBigInt(c.Amount.BigInt())
			break
		}
	}
	honestLPForMakeGood, err := mgr.Keeper().GetLiquidityProvider(ctx,
		func() common.Asset { a, _ := common.NewAsset(regtestARBLinkAsset); return a }(),
		common.Address(regtestHonestLPAddr))
	honestMakeGood := cosmos.ZeroUint()
	if err == nil && !honestLPForMakeGood.Units.IsZero() {
		honestMakeGood = honestLPForMakeGood.CacaoDepositValue
	}

	// mm chosen so the fixture exercises a mint-shape representative of
	// mainnet's M without needing to seed mainnet-scale state.
	// 1e14 base units = 10,000 CACAO at CacaoOne=1e10. Bitol !853 !2
	// (2026-09-24) confirmed the label is base units, not CACAO count.
	regtestMMintBase := cosmos.NewUint(1_000_000_00000000)

	// Two regtest paths (CoS 2026-09-25 ask for extended-fixture coverage):
	//
	// (a) MINIMAL fixture (default) — one ARB.LINK pool + LPs + trade
	//     account. Exercises S1/S2/S3/S4/S7/S8/S8b primitives without
	//     needing a mainnet-shape 29-pool ledger. Params skip the pin
	//     asserts (SkipModelledCutApply=true), the S9 sum invariant
	//     (SkipS9Invariants=true) and the GAP derivation
	//     (SkipGapDerivation=true) so a small-scale genesis is enough.
	//
	// (b) EXTENDED fixture (mimir V133TestExtended=1) — seeded with three
	//     modelled pools + one Staged-with-pending pool at REGTEST-scaled
	//     mainnet-shape balances (see V133RegtestPinnedCuts and its
	//     genesis fixture at test/regression/suites/store/
	//     v133-cacao-recovery-Aaluxx.yaml). Exercises the REAL cut apply,
	//     the physical 30M+LinkBCBurn burn, and the full S9 sum+supply
	//     invariant — no skips. Bitol !853 !28 merge-blocker satisfaction.
	extendedFixture, _ := mgr.Keeper().GetMimir(ctx, "V133TestExtended")

	var params V133MigrationParams
	if extendedFixture > 0 {
		params = v133ExtendedRegtestParams(regtestAttackerAddr, regtestHonestLPAddr, regtestTreasuryAddr)
	} else {
		params = V133MigrationParams{
			Pools:                  nil,
			ModelledPools:          nil,
			SkipModelledCutApply:   true,
			ExpectedStagedPools:    nil,
			TradeAssets:            []string{"ARB~ETH"},
			ARBLinkAsset:           regtestARBLinkAsset,
			AttackerAddr:           regtestAttackerAddr,
			HonestLPAddr:           regtestHonestLPAddr,
			TreasuryAddr:           regtestTreasuryAddr,
			Burn30MBase:            0,
			LinkBCBurn:             0,
			LinkBAStays:            0,
			ScheduleAssetOutbounds: false,
			HaltGateSkipOnMiss:     true,
			PoolPresenceSkipOnMiss: true,
			SkipS9Invariants:       true,
			OverrideMintM:          &regtestMMintBase,
			SkipGapDerivation:      true,
			LogTag:                 "v133-regtest-minimal",
		}
	}

	if err := migrateStoreV133WithParams(ctx, mgr, params); err != nil {
		return fmt.Errorf("v133 regtest: WithParams failed: %w", err)
	}

	// Wrapper assert: attacker CACAO == 0 (redundant with S9's own; kept
	// so a future change to SkipS9Invariants's behaviour still catches
	// a regression on this specific gate). Asgard-delta assert is
	// intentionally NOT re-run in the wrapper — the shared body's mint
	// under empty modelled cuts is scenario-dependent on the fixture
	// seed and the assertion belongs in the regression suite YAML, not
	// the migration wrapper.
	attackerBalAfter := mgr.Keeper().GetBalance(ctx, attackerAcc)
	for _, c := range attackerBalAfter {
		if c.Denom == common.BaseNative.Native() && c.Amount.GT(sdk.ZeroInt()) {
			return fmt.Errorf("v133 regtest wrapper: attacker still has %s CACAO", c.Amount)
		}
	}
	asgardAfter := mgr.Keeper().GetRuneBalanceOfModule(ctx, AsgardName)
	ctx.Logger().Info("v133 regtest migration COMPLETE (via shared WithParams)",
		"asgard_before", asgardBefore.String(),
		"asgard_after", asgardAfter.String(),
		"Y", yAmt.String(),
		"honest_make_good", honestMakeGood.String())
	return nil
}

// v133ExtendedRegtestParams returns a V133MigrationParams configured for
// the extended-fixture regtest suite (Bitol !853 !28 merge-blocker
// satisfaction). Exercises the REAL cut-apply path with regtest-scaled
// mainnet-shape balances:
//
//   - Three modelled pools (BTC.BTC cacao-heavy; ETH.ETH asset-heavy;
//     ZEC.ZEC cacao-add with asset cut, mirroring the mainnet ZEC gain)
//   - One Staged pool (BSC.BNB) with BalanceCacao=0 + BalanceAsset=0 +
//     PendingInboundCacao=100 base (the mainnet Staged-with-pending
//     class board 574 §NM flagged)
//   - Regtest ARB.LINK pool ragnaroked with LinkBCBurn = 500 CACAO
//
// Aggregate burn = 3 000 CACAO (Σ Sub − Σ Add) + LinkBCBurn 500 CACAO.
// Genesis seed lives at test/regression/suites/store/
// v133-cacao-recovery-Aaluxx.yaml which the fixture points at.
//
// SkipModelledCutApply / SkipS9Invariants / SkipGapDerivation are all
// FALSE — the extended fixture exercises the same S0 pin-drift asserts,
// S5 per-pool apply, S5b physical burn, and S9 pool_sum + supply-identity
// invariants that mainnet runs.
func v133ExtendedRegtestParams(attackerAddr, honestLPAddr, treasuryAddr string) V133MigrationParams {
	return V133MigrationParams{
		Pools: []string{
			"BSC.BNB",
			"BTC.BTC",
			"ETH.ETH",
			"ZEC.ZEC",
		},
		ModelledPools: []V133PoolCut{
			{
				Asset:           "BTC.BTC",
				HaltBC:          100_000_000_000_000, // 10,000 CACAO base
				HaltBA:          100,
				CacaoAddBase:    0,
				CacaoSubBase:    30_000_000_000_000, // 3,000 CACAO base
				AssetSubBase:    0,
				FinalCacaoBase:  70_000_000_000_000,
				RemovedUSDMicro: 0,
			},
			{
				Asset:           "ETH.ETH",
				HaltBC:          50_000_000_000_000, // 5,000 CACAO base
				HaltBA:          100_000_000,
				CacaoAddBase:    0,
				CacaoSubBase:    10_000_000_000_000, // 1,000 CACAO base
				AssetSubBase:    30_000_000,
				FinalCacaoBase:  40_000_000_000_000,
				RemovedUSDMicro: 0,
			},
			{
				Asset:           "ZEC.ZEC",
				HaltBC:          20_000_000_000_000, // 2,000 CACAO base
				HaltBA:          1_000_000,
				CacaoAddBase:    10_000_000_000_000, // +1,000 CACAO base
				CacaoSubBase:    0,
				AssetSubBase:    100_000,
				FinalCacaoBase:  30_000_000_000_000,
				RemovedUSDMicro: 0,
			},
		},
		SkipModelledCutApply: false,
		ExpectedStagedPools: map[string]bool{
			"BSC.BNB": true,
		},
		TradeAssets:            []string{"ARB~ETH"},
		ARBLinkAsset:           "ARB.LINK-0X0000000000000000000000000000000000000133",
		AttackerAddr:           attackerAddr,
		HonestLPAddr:           honestLPAddr,
		TreasuryAddr:           treasuryAddr,
		Burn30MBase:            30_000_000_000_000, // 3,000 CACAO base (regtest-scaled)
		LinkBCBurn:             5_000_000_000_000,  // 500 CACAO base
		LinkBAStays:            100_000_000,
		ScheduleAssetOutbounds: false,
		HaltGateSkipOnMiss:     false, // extended fixture MUST have HaltChainGlobal set
		PoolPresenceSkipOnMiss: false, // extended fixture MUST seed ARB.LINK
		SkipS9Invariants:       false, // REAL invariant check
		OverrideMintM:          nil,   // derive M = GAP + LinkBCBurn from live state
		SkipGapDerivation:      false, // REAL GAP derivation
		LogTag:                 "v133-regtest-Aaluxx",
	}
}

// v134RegtestDASHDust mirrors the two mainnet RetiringVaults from v134RetiringVaultDASHDust
// (same ledgers and dust) on regtest pubkeys, so the store/v134-dash-retiring-vault-dust suite
// runs the real correction against mainnet-like state.
var v134RegtestDASHDust = []v134DustDeduction{
	{PubKey: "tmayapub1addwnpepqv8lvvqmczr893yf7zyf7xtffccf032aprl8z09y3e3nfruedew854pe9l8", ExpectedBefore: 3930504, Dust: 5050}, // fox
	{PubKey: "tmayapub1addwnpepqwlkdxcyz8fnxk3xp0eqt89g6cxau2c4zp89yr2x2dy56s2zgu2jxh3dz30", ExpectedBefore: 5895754, Dust: 6060}, // cat
}

// v134RegtestActiveDASHDust mirrors v134ActiveVaultDASHDust on a regtest ActiveVault pubkey.
var v134RegtestActiveDASHDust = []v134DustDeduction{
	{PubKey: "tmayapub1addwnpepqg0rpnr9y7csa6rzy73w7ldfhlf5kthmn77xzeqx68mueh9pest9veux6c9", Dust: 3030}, // pig
}

// migrateStoreV134 mirrors the mainnet v134 DASH dust correction and node slash point reset.
// Suites without these vaults are unaffected by the dust correction: each deduction is guarded
// and skipped when the vault is absent. Suites that start below store version 134 run it in
// their first block, before any node has slash points, so the reset writes nothing there.
func migrateStoreV134(ctx cosmos.Context, mgr *Mgrs) {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v134", "error", err)
		}
	}()
	migrateStoreV134DeductUnspendableDASHDust(ctx, mgr, v134RegtestDASHDust)
	migrateStoreV134DeductActiveVaultDASHDust(ctx, mgr, v134RegtestActiveDASHDust)
	migrateStoreV134ResetAllNodeSlashPoints(ctx, mgr)
}

// migrateStoreV136 runs the mainnet BSC.BNB cleanup only when a suite asks for it
// with the V136TestStalePool mimir: store/v133-cacao-recovery-aaluxx seeds a
// Staged BSC.BNB pool with pending CACAO, starts below store version 136 and
// asserts that the v133 migration leaves that pool untouched. The BCH MAYAName
// alias cleanup always runs, as on every other network. The THOR.RUNE
// reconciliation is mainnet only.
func migrateStoreV136(ctx cosmos.Context, mgr *Mgrs) error {
	defer func() {
		if err := recover(); err != nil {
			ctx.Logger().Error("fail to migrate store to v136", "error", err)
		}
	}()
	if enabled, err := mgr.Keeper().GetMimir(ctx, "V136TestStalePool"); err == nil && enabled > 0 {
		migrateStoreV136RemoveStaleBSCPool(ctx, mgr)
	}
	migrateStoreV136BCHAliases(ctx, mgr)
	ctx.Logger().Info("Completed v136 store migration")
	return nil
}
