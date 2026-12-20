package actors

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"gitlab.com/mayachain/mayanode/common"

	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/thorchain"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// HaltChainActor
////////////////////////////////////////////////////////////////////////////////////////

type HaltChainActor struct {
	Actor

	chain    common.Chain
	tcClient *thorchain.Client
	tcSigner *Account
}

const defaultThorSignerSeedPhrase = "cat cat cat cat cat cat cat cat cat cat cat cat cat cat cat cat cat cat cat cat cat cat cat crawl"

// Observed THORChain mimirs:
//	HaltChainGlobal, HaltTHORChain:
// 			if mimir > 0 then set maya.HaltTHORTrading to maya.height (halt TC on maya)
//  NodePauseChainGlobal:
// 			if mimir >= tc.height then set maya.HaltTHORTrading to maya.height (halt TC on maya)
//         	- NOTE: if NodePauseChainGlobal is X, and the THORChain block height is X-1, then the NodePauseChainGlobal halts
//  Halt<chain>Chain, Halt<chain>Trading, SolvencyHalt<chain>Chain:
// 			if mimir > 0 then set maya.HALT<chain>CHAINAGG to maya.height

func NewHaltChainActor(chain common.Chain) *Actor {
	a := &HaltChainActor{
		Actor: Actor{
			Name:    fmt.Sprintf("feature-HaltChain-%s", chain),
			Ops:     []Op{},
			Timeout: 5 * time.Minute,
		},
		chain: chain,
	}

	// setup
	a.Ops = append(a.Ops, a.setup)

	// helper
	mayaMimirToCheck := func(tcMimir string) string {
		switch tcMimir {
		case "HaltAVAXChain", "HaltAVAXTrading", "SolvencyHaltAVAXChain":
			return "HaltAVAXChainAgg"
		default:
			return "HaltTHORTrading"
		}
	}

	// add operations for all tested tc mimirs
	for _, tcMimir := range []string{"HaltChainGlobal", "HaltTHORChain", "NodePauseChainGlobal", "HaltAVAXChain", "HaltAVAXTrading", "SolvencyHaltAVAXChain"} {
		// show start log
		a.Ops = append(
			a.Ops,
			func(config *OpConfig) OpResult {
				a.Log().Info().Str("mimir", tcMimir).Msg("Halt chain test started")
				return types.OpResult{Continue: true}
			},
		)
		// set mimir on TC
		a.Ops = append(
			a.Ops,
			func(tcMimir string) Op {
				return func(config *OpConfig) OpResult {
					// set some past tc height
					tcHeight := 2
					if tcMimir == "NodePauseChainGlobal" {
						// in case of NodePauseChainGlobal set some future height
						tcHeight = 99999999999
					}
					return a.setTCMimir(config, tcMimir, int64(tcHeight))
				}
			}(tcMimir),
		)
		// verify appropriate mimir is set on maya
		a.Ops = append(
			a.Ops,
			func(tcMimir string) Op {
				return func(config *OpConfig) OpResult {
					return a.verifyMayaMimir(config, mayaMimirToCheck(tcMimir), 1)
				}
			}(tcMimir),
		)
		// reset mimir on TC
		a.Ops = append(
			a.Ops,
			func(tcMimir string) Op {
				return func(config *OpConfig) OpResult {
					return a.setTCMimir(config, tcMimir, 0)
				}
			}(tcMimir),
		)
		// verify appropriate mimir was reset on maya
		a.Ops = append(
			a.Ops,
			func(tcMimir string) Op {
				return func(config *OpConfig) OpResult {
					return a.verifyMayaMimir(config, mayaMimirToCheck(tcMimir), 0)
				}
			}(tcMimir),
		)
		// show finish log
		a.Ops = append(
			a.Ops,
			func(config *OpConfig) OpResult {
				a.Log().Info().Str("mimir", tcMimir).Msg("Halt chain test finished")
				return types.OpResult{Continue: true}
			},
		)
	}
	// show success log
	a.Ops = append(
		a.Ops,
		func(config *OpConfig) OpResult {
			a.Log().Info().Msg("All Mimirs tested. Halt chain test finished")
			return types.OpResult{Continue: true}
		},
	)

	return &a.Actor
}

////////////////////////////////////////////////////////////////////////////////////////
// Ops
////////////////////////////////////////////////////////////////////////////////////////

func (a *HaltChainActor) setup(config *types.OpConfig) types.OpResult {
	if !a.chain.Equals(common.THORChain) {
		return types.OpResult{
			Error:  errors.New("only THORChain is supported in HaltChainActor"),
			Finish: true,
		}
	}

	seedPhrase := os.Getenv("THOR_SIGNER_SEED_PHRASE")
	if seedPhrase == "" {
		seedPhrase = defaultThorSignerSeedPhrase
		a.Log().Warn().Msg("THOR_SIGNER_SEED_PHRASE not set; defaulting to cat mnemonic")
	}

	a.tcSigner = types.NewAccount(seedPhrase, map[common.Chain]LiteChainClientConstructor{
		common.THORChain: thorchain.NewConstructor(thorGRPCHost()),
	})

	client, ok := a.tcSigner.ChainClients[a.chain]
	if !ok {
		return types.OpResult{
			Error:  errors.New("failed to create THORChain signer client"),
			Finish: true,
		}
	}

	a.tcClient, ok = client.(*thorchain.Client)
	if !ok {
		return types.OpResult{
			Error:  errors.New("failed to cast to THORChain client"),
			Finish: true,
		}
	}

	addr, err := a.tcSigner.GetAddress(common.THORChain)
	if err != nil {
		return types.OpResult{
			Error:  fmt.Errorf("failed to get THORChain signer address: %w", err),
			Finish: true,
		}
	}
	a.Log().Info().Stringer("thor_signer_address", addr).Msg("THORChain signer derived from THOR_SIGNER_SEED_PHRASE")

	return types.OpResult{
		Continue: true,
	}
}

func thorGRPCHost() string {
	host := os.Getenv("THOR_GRPC_HOST")
	if host == "" {
		return "localhost:9090"
	}
	host = strings.TrimPrefix(host, "http://")
	host = strings.TrimPrefix(host, "https://")
	return host
}

func (a *HaltChainActor) setTCMimir(config *types.OpConfig, mimir string, value int64) types.OpResult {
	mimir = strings.ToUpper(mimir)
	err := a.tcClient.SetMimir(mimir, value)
	if err != nil {
		return types.OpResult{
			Error:  fmt.Errorf("failed to set THORChain mimir: %w", err),
			Finish: true,
		}
	}

	return types.OpResult{
		Continue: true,
	}
}

func (a *HaltChainActor) verifyMayaMimir(config *types.OpConfig, mimir string, shouldBeNonZero int) types.OpResult {
	mimir = strings.ToUpper(mimir)
	val, err := mayanode.GetMimir(mimir)
	if err != nil {
		a.Log().Error().Err(err).Str("key", mimir).Msg("failed to get mimir")
		return OpResult{
			Finish: true,
		}
	}
	// correct if both are > 0 or if both are 0 or negative
	correct := (shouldBeNonZero > 0) == (val > 0)

	a.Log().Info().Str("key", mimir).Int64("value", val).Int("shouldBeNonZero", shouldBeNonZero).Msg("Mimir check on Mayanode")
	if correct {
		a.Log().Info().Str("key", mimir).Int64("value", val).Msg("as expected")
	}

	return OpResult{
		Continue: correct,
	}
}
