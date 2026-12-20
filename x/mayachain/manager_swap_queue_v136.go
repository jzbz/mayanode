package mayachain

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/keeper"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// SwapQueueV136 streams preferred asset payouts. It reuses the queue fetch,
// scoring and cleanup of SwapQueueVCUR and only replaces EndBlock, which must
// settle streaming payouts from the affiliate collector:
//   - a stream that fails before swapping anything returns its whole deposit
//     to the MAYAName's collector;
//   - later failed sub-swaps are recorded and the stream continues;
//   - on completion the output is paid to the alias once and the unswapped
//     remainder returns to the MAYAName's collector.
type SwapQueueV136 struct {
	*SwapQueueVCUR
}

// newSwapQueueV136 create a new swap queue manager
func newSwapQueueV136(k keeper.Keeper) *SwapQueueV136 {
	return &SwapQueueV136{SwapQueueVCUR: newSwapQueueVCUR(k)}
}

// EndBlock trigger the real swap to be processed
func (vm *SwapQueueV136) EndBlock(ctx cosmos.Context, mgr Manager) error {
	handler := NewInternalHandler(mgr)

	minSwapsPerBlock, err := vm.k.GetMimir(ctx, constants.MinSwapsPerBlock.String())
	if minSwapsPerBlock < 0 || err != nil {
		minSwapsPerBlock = mgr.GetConstants().GetInt64Value(constants.MinSwapsPerBlock)
	}
	maxSwapsPerBlock, err := vm.k.GetMimir(ctx, constants.MaxSwapsPerBlock.String())
	if maxSwapsPerBlock < 0 || err != nil {
		maxSwapsPerBlock = mgr.GetConstants().GetInt64Value(constants.MaxSwapsPerBlock)
	}
	synthVirtualDepthMult, err := vm.k.GetMimir(ctx, constants.VirtualMultSynthsBasisPoints.String())
	if synthVirtualDepthMult < 1 || err != nil {
		synthVirtualDepthMult = mgr.GetConstants().GetInt64Value(constants.VirtualMultSynthsBasisPoints)
	}

	swaps, err := vm.FetchQueue(ctx, mgr)
	if err != nil {
		ctx.Logger().Error("fail to fetch swap queue from store", "error", err)
		return err
	}
	swaps, err = vm.scoreMsgs(ctx, swaps, synthVirtualDepthMult, mgr)
	if err != nil {
		ctx.Logger().Error("fail to fetch swap items", "error", err)
		// continue, don't exit, just do them out of order (instead of not at all)
	}
	swaps = swaps.Sort()

	for i := int64(0); i < vm.getTodoNum(int64(len(swaps)), minSwapsPerBlock, maxSwapsPerBlock); i++ {
		pick := swaps[i]
		// grab swp BEFORE a streaming swap modified the msg.Tx.Coins[0].Amount
		// value. This is used later to refund the correct amount
		swp := pick.msg.GetStreamingSwap()

		collectorPayout := isPreferredAssetCollectorSwap(vm.k, pick.msg)
		triggerRefund := false
		_, handleErr := handler(ctx, &pick.msg)
		if handleErr != nil {
			ctx.Logger().Error("fail to swap", "msg", pick.msg.Tx.String(), "error", handleErr)
			switch {
			case collectorPayout && !pick.msg.IsStreaming():
				// These internal swaps spend accrued affiliate fees. Restore the CACAO and
				// the MAYAName's collector balance instead of issuing a normal refund.
				// Restoration and queue removal are atomic; if cleanup fails, keep the
				// swap queued for retry without committing a partial restoration.
				if restoreErr := vm.cleanupFailedPreferredAssetSwap(ctx, mgr, pick); restoreErr != nil {
					ctx.Logger().Error("failed preferred asset swap retained for retry", "error", restoreErr)
				}
				continue
			case collectorPayout:
				// A streaming payout that has not swapped anything yet returns its
				// whole deposit to the collector, never through a refund outbound.
				// pick.msg.Tx.Coins[0].Amount may already hold the sub-swap size,
				// so restore the deposit of the stream record.
				if vm.k.StreamingSwapExists(ctx, pick.msg.Tx.ID) {
					var getErr error
					swp, getErr = vm.k.GetStreamingSwap(ctx, pick.msg.Tx.ID)
					if getErr != nil {
						ctx.Logger().Error("fail to fetch streaming swap", "error", getErr)
						return getErr
					}
				}
				if swp.In.IsZero() && swp.Out.IsZero() {
					if restoreErr := vm.cleanupFailedStreamingPreferredAssetSwap(ctx, mgr, pick, swp.Deposit); restoreErr != nil {
						ctx.Logger().Error("failed preferred asset swap retained for retry", "error", restoreErr)
					}
					continue
				}
				// A completed stream is still queued only when settling its
				// remainder failed; its outbound is already scheduled, so retry
				// just the settlement (the handler rejects completed streams).
				if swp.Valid() == nil && swp.IsDone() {
					reason := "streaming partial refund (remainder/price target)"
					if n := len(swp.FailedSwapReasons); n > 0 {
						reason = swp.FailedSwapReasons[n-1]
					}
					if settleErr := vm.settleStreamingPreferredAssetSwap(ctx, mgr, pick, swp, reason); settleErr != nil {
						ctx.Logger().Error("preferred asset swap settlement retained for retry", "error", settleErr)
					}
					continue
				}
				// Otherwise the failed sub-swap is recorded below and the stream
				// continues; the unswapped remainder is returned on completion.
			default:
				var refundErr error
				triggerRefund = !pick.msg.IsStreaming()

				if pick.msg.IsStreaming() {
					if vm.k.StreamingSwapExists(ctx, pick.msg.Tx.ID) {
						var getErr error
						swp, getErr = vm.k.GetStreamingSwap(ctx, pick.msg.Tx.ID)
						if getErr != nil {
							ctx.Logger().Error("fail to fetch streaming swap", "error", getErr)
							return getErr
						}
					}

					// if we haven't made any swaps yet, its safe to do a regular
					// refund. Otherwise allow later code to do partial refunds
					triggerRefund = swp.In.IsZero() && swp.Out.IsZero()
					if triggerRefund {
						// revert the tx amount to the be original deposit amount
						pick.msg.Tx.Coins[0].Amount = swp.Deposit
						vm.k.RemoveStreamingSwap(ctx, pick.msg.Tx.ID)
						vm.k.RemoveSwapQueueItem(ctx, pick.msg.Tx.ID, pick.index)
					}
				}

				// !857 oversolvency sweep — system-initiated swap; source coin
				// is already vault-held (index-only pool.BalanceAsset add on
				// success). A failed drain must NOT refund via TxOutStore:
				// with 2+ active vaults (mainnet has 2) TxOutStore would pick
				// a different vault and burn L1 gas on an Asgard→Asgard
				// REFUND: transfer. Detected via Signer = ReserveName module
				// account, matching how createSwapToOverSolvency signs. The
				// surplus is re-detected at the next interval so a failed
				// drain is just a no-op tick, not a stuck refund. Applies to
				// both streaming and non-streaming variants of the sweep (the
				// current design uses StreamInterval=1/StreamQuantity=1, so
				// the streaming branch is taken; guarding here — AFTER the
				// two branches set triggerRefund — covers both permanently.
				// Bitol review on !857 (2026-09-24).
				reserveAddr := mgr.Keeper().GetModuleAccAddress(ReserveName)
				if !reserveAddr.Empty() && pick.msg.Signer.Equals(reserveAddr) {
					triggerRefund = false
					ctx.Logger().Info("oversolvency: skipping refund on failed system sweep",
						"tx_id", pick.msg.Tx.ID, "reason", handleErr.Error(),
						"asset", pick.msg.Tx.Coins[0].Asset, "amount", pick.msg.Tx.Coins[0].Amount)
				}

				if triggerRefund {
					// Get the full ObservedTx from the TxID, for the vault ObservedPubKey to first try to refund from.
					voter, voterErr := mgr.Keeper().GetObservedTxInVoter(ctx, pick.msg.Tx.ID)
					if voterErr == nil && !voter.Tx.IsEmpty() {
						// if this was a streaming swap and triggerRefund is true,
						// then this is s first-attempt streaming refund (no partials yet)
						// and we are refunding the entire deposit
						if pick.msg.IsStreaming() {
							// save refund metadata on the inbound voter
							if voterErr == nil {
								// for first-attempt streaming refund, pick.msg.Tx.Coins[0].Amount has been reset to the original deposit
								amt := pick.msg.Tx.Coins[0].Amount
								voter.StreamingRefund = NewStreamingRefundMetadata(ctx.BlockHeight(), amt, false, handleErr.Error())
								ctx.Logger().Info("streaming swap first attempt refund metadata created", "metadata", voter.StreamingRefund)
								mgr.Keeper().SetObservedTxInVoter(ctx, voter)
							}
						}

						refundErr = refundTx(ctx, ObservedTx{Tx: pick.msg.Tx, ObservedPubKey: voter.Tx.ObservedPubKey}, mgr, CodeSwapFail, handleErr.Error(), "")
					} else {
						// If the full ObservedTx could not be retrieved, proceed with just the MsgSwap's Tx (no ObservedPubKey).
						ctx.Logger().Error("fail to get non-empty observed tx", "error", voterErr)
						refundErr = refundTx(ctx, ObservedTx{Tx: pick.msg.Tx}, mgr, CodeSwapFail, handleErr.Error(), "")
					}

					if refundErr != nil {
						ctx.Logger().Error("fail to refund swap", "error", refundErr)
					}
				}
			}
		}

		if pick.msg.IsStreaming() {
			// zlyzol review !857 (2026-09-25): the earlier failure-cleanup at
			// line ~149 (`swp.In.IsZero() && swp.Out.IsZero()` branch) removes
			// the streaming record + queue item, and the oversolvency-sweep
			// guard at line ~185 then flips `triggerRefund` back to false. If
			// this streaming persist block still runs, GetStreamingSwap
			// returns a zero-valued record with no error (KV entry absent),
			// SetStreamingSwap below then writes that zero record back —
			// orphaned streaming state with no matching queue item, tripping
			// `StreamingSwapsInvariant`. Skip the persist entirely when the
			// record no longer exists.
			if !vm.k.StreamingSwapExists(ctx, pick.msg.Tx.ID) {
				continue
			}
			swp, err := vm.k.GetStreamingSwap(ctx, pick.msg.Tx.ID)
			if err != nil {
				ctx.Logger().Error("fail to fetch streaming swap", "error", err)
				return err
			}
			swp.Count += 1
			if handleErr != nil {
				swp.FailedSwaps = append(swp.FailedSwaps, swp.Count)
				swp.FailedSwapReasons = append(swp.FailedSwapReasons, handleErr.Error())
			}
			swp.LastHeight = ctx.BlockHeight()
			if !triggerRefund {
				mgr.Keeper().SetStreamingSwap(ctx, swp)
			}
			if swp.Valid() == nil && swp.IsDone() && collectorPayout {
				// Pay the alias once. The stream record and queue item stay until
				// the remainder is settled, so a failed settlement retries without
				// scheduling the outbound again.
				if !swp.Out.IsZero() {
					toi := TxOutItem{
						Chain:     pick.msg.TargetAsset.GetChain(),
						InHash:    pick.msg.Tx.ID,
						ToAddress: pick.msg.Destination,
						Coin:      common.NewCoin(pick.msg.TargetAsset, swp.Out),
					}
					if _, outErr := mgr.TxOutStore().TryAddTxOutItem(ctx, mgr, toi, cosmos.ZeroUint()); outErr != nil {
						ctx.Logger().Error("fail streaming swap outbound", "error", outErr)
						unrefundableCoinCleanup(ctx, mgr, toi, "failed_outbound")
					}
				}
				reason := "streaming partial refund (remainder/price target)"
				if handleErr != nil {
					reason = handleErr.Error()
				}
				if settleErr := vm.settleStreamingPreferredAssetSwap(ctx, mgr, pick, swp, reason); settleErr != nil {
					ctx.Logger().Error("preferred asset swap settlement retained for retry", "error", settleErr)
				}
				continue
			}
			if swp.Valid() == nil && swp.IsDone() {
				vm.k.RemoveSwapQueueItem(ctx, pick.msg.Tx.ID, pick.index)
				vm.k.RemoveStreamingSwap(ctx, pick.msg.Tx.ID)

				// Schedule the outbound
				if !swp.Out.IsZero() {
					dexAgg := ""
					if len(pick.msg.Aggregator) > 0 {
						dexAgg, err = FetchDexAggregator(
							mgr.GetVersion(),
							pick.msg.TargetAsset.GetChain(),
							pick.msg.Aggregator,
						)
						if err != nil {
							return err
						}
					}
					dexAggTargetAsset := pick.msg.AggregatorTargetAddress

					toi := TxOutItem{
						Chain:                 pick.msg.TargetAsset.GetChain(),
						InHash:                pick.msg.Tx.ID,
						ToAddress:             pick.msg.Destination,
						Coin:                  common.NewCoin(pick.msg.TargetAsset, swp.Out),
						Aggregator:            dexAgg,
						AggregatorTargetAsset: dexAggTargetAsset,
						AggregatorTargetLimit: pick.msg.AggregatorTargetLimit,
					}

					if _, err := mgr.TxOutStore().TryAddTxOutItem(ctx, mgr, toi, cosmos.ZeroUint()); err != nil {
						ctx.Logger().Error("fail streaming swap outbound", "error", err)
						unrefundableCoinCleanup(ctx, mgr, toi, "failed_outbound")
					}
				}

				var streamingRefundMetadata *types.StreamingRefundMetadata

				if swp.Deposit.GT(swp.In) {
					remainder := common.SafeSub(swp.Deposit, swp.In)
					source := pick.msg.Tx.Coins[0].Asset
					refundCoin := common.NewCoin(source, remainder)
					refundCoinTx := pick.msg.Tx
					refundCoinTx.Coins = common.NewCoins(refundCoin)
					// Save refund metadata on the inbound voter (partial refund on stream completion)
					reason := "streaming partial refund (remainder/price target)"
					if handleErr != nil {
						reason = handleErr.Error()
					}
					voter, voterErr := mgr.Keeper().GetObservedTxInVoter(ctx, pick.msg.Tx.ID)
					if voterErr == nil && !voter.Tx.IsEmpty() {
						streamingRefundMetadata = NewStreamingRefundMetadata(ctx.BlockHeight(), remainder, true, reason)
						voter.StreamingRefund = streamingRefundMetadata
						mgr.Keeper().SetObservedTxInVoter(ctx, voter)
						ctx.Logger().Info("streaming swap partial refund metadata created", "metadata", voter.StreamingRefund)
					} else {
						ctx.Logger().Error("fail to get non-empty observed tx", "error", voterErr)
					}
					// As this is a streaming swap's partial refund, the vault context may have changed, so do vault selection.
					if refundErr := refundTx(ctx, ObservedTx{Tx: refundCoinTx}, mgr, CodeSwapFail, reason, ""); refundErr != nil {
						ctx.Logger().Error("fail to partial-refund swap", "error", refundErr)
					}
				}

				evt := NewEventStreamingSwap(pick.msg.Tx.Coins[0].Asset, pick.msg.TargetAsset, swp, streamingRefundMetadata)
				if err := mgr.EventMgr().EmitEvent(ctx, evt); err != nil {
					ctx.Logger().Error("fail to emit streaming swap event", "error", err)
				}
			}
		} else {
			vm.k.RemoveSwapQueueItem(ctx, pick.msg.Tx.ID, pick.index)
		}
	}
	return nil
}

// Commit the returned deposit and the removal of the queue item and stream
// record together so a failed cleanup can retry.
func (vm *SwapQueueV136) cleanupFailedStreamingPreferredAssetSwap(ctx cosmos.Context, mgr Manager, pick swapItem, deposit cosmos.Uint) error {
	cacheCtx, commit := ctx.CacheContext()
	if err := returnPreferredAssetSwapCacaoV136(cacheCtx, mgr, pick.msg, deposit); err != nil {
		return err
	}
	vm.k.RemoveSwapQueueItem(cacheCtx, pick.msg.Tx.ID, pick.index)
	vm.k.RemoveStreamingSwap(cacheCtx, pick.msg.Tx.ID)
	commit()
	ctx.EventManager().EmitEvents(cacheCtx.EventManager().Events())
	return nil
}

// settleStreamingPreferredAssetSwap finishes a completed streaming payout whose
// outbound is already scheduled: it returns the CACAO the stream did not swap,
// removes the queue item and stream record and emits the streaming swap event,
// all or nothing. On error the stream stays queued and is settled again later.
func (vm *SwapQueueV136) settleStreamingPreferredAssetSwap(ctx cosmos.Context, mgr Manager, pick swapItem, swp StreamingSwap, reason string) error {
	cacheCtx, commit := ctx.CacheContext()
	var metadata *types.StreamingRefundMetadata
	if swp.Deposit.GT(swp.In) {
		remainder := common.SafeSub(swp.Deposit, swp.In)
		if err := returnPreferredAssetSwapCacaoV136(cacheCtx, mgr, pick.msg, remainder); err != nil {
			return err
		}
		metadata = NewStreamingRefundMetadata(cacheCtx.BlockHeight(), remainder, true, reason)
		voter, err := mgr.Keeper().GetObservedTxInVoter(cacheCtx, pick.msg.Tx.ID)
		if err == nil && !voter.Tx.IsEmpty() {
			voter.StreamingRefund = metadata
			mgr.Keeper().SetObservedTxInVoter(cacheCtx, voter)
		}
	}
	vm.k.RemoveSwapQueueItem(cacheCtx, pick.msg.Tx.ID, pick.index)
	vm.k.RemoveStreamingSwap(cacheCtx, pick.msg.Tx.ID)
	evt := NewEventStreamingSwap(pick.msg.Tx.Coins[0].Asset, pick.msg.TargetAsset, swp, metadata)
	if err := mgr.EventMgr().EmitEvent(cacheCtx, evt); err != nil {
		ctx.Logger().Error("fail to emit streaming swap event", "error", err)
	}
	commit()
	ctx.EventManager().EmitEvents(cacheCtx.EventManager().Events())
	return nil
}
