package static

import (
	"fmt"

	"github.com/rs/zerolog/log"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/test/simulation/actors"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// Ragnarok
////////////////////////////////////////////////////////////////////////////////////////

func Ragnarok() *Actor {
	a := &Actor{
		Name: "Ragnarok",
	}

	// Setup step shared by all scenarios: allow more bond providers so the bonded
	// liquidity path can add a provider without hitting default limits.
	setup := &Actor{
		Name: "Ragnarok-Setup",
		Ops: []Op{
			func(config *OpConfig) OpResult {
				admin := config.AdminAccount
				if !admin.Acquire() {
					return OpResult{Continue: false}
				}
				defer admin.Release()

				accAddr, err := admin.GetMayaAddress()
				if err != nil {
					return OpResult{Finish: true, Error: err}
				}

				mimirMsg := types.NewMsgMimir(constants.MaxBondProviders.String(), 10, accAddr)
				txid, err := admin.Mayachain.Broadcast(mimirMsg)
				if err != nil {
					log.Error().Err(err).Msg("failed to broadcast MaxBondProviders mimir")
					return OpResult{Continue: false}
				}

				log.Info().Stringer("txid", txid).Int64("value", 10).Msg("broadcasted MaxBondProviders mimir")
				return OpResult{Continue: true}
			},
		},
	}

	a.Children = append(a.Children, setup)

	// Ragnarok all pools in a single serialized chain so mimirs and pool state
	// changes don't overlap between assets.
	//
	// We alternate test paths across chains to exercise both behaviors in one run:
	// - Even index: TestRagnarokWithUnbond bonds LP units to block ragnarok, then
	//   enables RagnarokWithBondEnabled to allow withdrawals and verifies refunds.
	// - Odd index: TestRagnarokWithForcedLPWithdraw pauses LPs to force withdrawal
	//   failures, confirms the pool remains, then enables RagnarokForceRemoveLP to
	//   force-remove LPs and let ragnarok complete (refunds are not expected here).
	// Assets outside the bondable liquidity pools list always take the forced path,
	// since their LP units cannot be bonded.
	bondable := types.GetLiquidityPools(constants.SWVersion)
	prev := setup
	for i, chain := range Chains {
		asset := chain.GetGasAsset()
		testPath := actors.TestRagnarokWithUnbond
		if i%2 == 1 || !common.ContainsAsset(asset, bondable) {
			testPath = actors.TestRagnarokWithForcedLPWithdraw
		}
		child := actors.NewRagnarokPoolActor(asset, testPath)
		prev.Children = append(prev.Children, child)

		// Per-asset verification: pool removed or gas-asset pool suspended with
		// zero CACAO after ragnarok completes.
		verifyChain := &Actor{
			Name: fmt.Sprintf("Ragnarok-Verify-%s", asset),
			Ops: []Op{
				func(config *OpConfig) OpResult {
					pool, err := mayanode.GetPool(asset)
					if err != nil {
						if mayanode.IsPoolNotFound(err) {
							return OpResult{Finish: true}
						}
						return OpResult{Finish: true, Error: err}
					}
					if asset.IsGasAsset() && pool.Status == "Suspended" && pool.BalanceCacao == "0" {
						return OpResult{Finish: true}
					}
					return OpResult{Finish: true, Error: fmt.Errorf("pool %s not removed", asset)}
				},
			},
		}
		child.Children = append(child.Children, verifyChain)
		prev = verifyChain
	}

	// Final verification: no non-gas pools should remain after all ragnarok runs.
	verify := &Actor{
		Name: "Ragnarok-Verify",
		Ops: []Op{
			func(config *OpConfig) OpResult {
				pools, err := mayanode.GetPools()
				if err != nil {
					return OpResult{Finish: true, Error: err}
				}

				// Gas asset pools remain suspended (not removed) after ragnarok with zero CACAO balance and possible dust asset balance on Ragnarok
				remaining := 0
				for _, pool := range pools {
					if pool.Status != "Suspended" || pool.BalanceCacao != "0" {
						remaining++
						continue
					}
					asset, err := common.NewAsset(pool.Asset)
					if err != nil || !asset.IsGasAsset() {
						remaining++
					}
				}

				// no non-gas pools should remain after ragnarok
				if remaining != 0 {
					return OpResult{
						Finish: true,
						Error:  fmt.Errorf("found %d pools after ragnarok", remaining),
					}
				}

				return OpResult{Finish: true}
			},
		},
	}
	prev.Children = append(prev.Children, verify)

	return a
}
