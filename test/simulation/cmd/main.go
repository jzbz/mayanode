package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	prefix "gitlab.com/mayachain/mayanode/cmd"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/test/simulation/actors"
	"gitlab.com/mayachain/mayanode/test/simulation/actors/features"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/cardano"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/dag"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/decred"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/evm"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/solana"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/thorchain"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/tron"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/utxo"
	"gitlab.com/mayachain/mayanode/test/simulation/suites/static"
	"gitlab.com/mayachain/mayanode/test/simulation/watchers"
)

////////////////////////////////////////////////////////////////////////////////////////
// Config
////////////////////////////////////////////////////////////////////////////////////////

const (
	DefaultParallelism = "8"
)

var liteClientConstructors = map[common.Chain]LiteChainClientConstructor{
	common.ADAChain:  cardano.NewConstructor(chainRPCs[common.ADAChain]),
	common.ARBChain:  evm.NewConstructor(chainRPCs[common.ARBChain]),
	common.BSCChain:  evm.NewConstructor(chainRPCs[common.BSCChain]),
	common.BTCChain:  utxo.NewConstructor(chainRPCs[common.BTCChain]),
	common.BCHChain:  utxo.NewConstructor(chainRPCs[common.BCHChain]),
	common.DASHChain: utxo.NewConstructor(chainRPCs[common.DASHChain]),
	common.ETHChain:  evm.NewConstructor(chainRPCs[common.ETHChain]),
	common.SOLChain:  solana.NewConstructor(chainRPCs[common.SOLChain]),
	// common.KUJIChain: pkgcosmos.NewConstructor(chainRPCs[common.KUJIChain]), // Removed from simulation tests
	common.THORChain: thorchain.NewConstructor(chainRPCs[common.THORChain]),
	common.ZECChain:  utxo.NewConstructor(chainRPCs[common.ZECChain]),
}

////////////////////////////////////////////////////////////////////////////////////////
// Main
////////////////////////////////////////////////////////////////////////////////////////

func main() {
	log.Logger = log.Output(zerolog.ConsoleWriter{
		Out:        os.Stdout,
		TimeFormat: "3:04:05PM", // Include seconds in time format
	}).With().Caller().Logger()

	// init prefixes
	ccfg := cosmos.GetConfig()
	ccfg.SetBech32PrefixForAccount(prefix.Bech32PrefixAccAddr, prefix.Bech32PrefixAccPub)
	ccfg.SetBech32PrefixForValidator(prefix.Bech32PrefixValAddr, prefix.Bech32PrefixValPub)
	ccfg.SetBech32PrefixForConsensusNode(prefix.Bech32PrefixConsAddr, prefix.Bech32PrefixConsPub)
	ccfg.SetCoinType(prefix.BASEChainCoinType)
	ccfg.SetPurpose(prefix.BASEChainCoinPurpose)
	ccfg.Seal()

	// wait until bifrost is ready
	for {
		res, err := http.Get("http://localhost:6040/p2pid")
		if err == nil && res.StatusCode == 200 {
			break
		}
		log.Info().Msg("waiting for bifrost to be ready")
		time.Sleep(time.Second)
	}

	// wait until cardano is ready
	deadline := time.Now().Add(15 * time.Minute)
	for {
		if time.Now().After(deadline) {
			log.Fatal().Msg("timed out waiting for cardano to be ready")
		}
		res, err := http.Get(chainRPCs[common.ADAChain] + "/status")
		if err == nil && res.StatusCode == 200 {
			break
		}
		log.Info().Msg("waiting for cardano to be ready")
		time.Sleep(time.Second)
	}

	// TRON is opt-in (mocknet profile "tron", TRON_DISABLED=false on bifrost)
	if os.Getenv("SIM_TRON") == "true" {
		liteClientConstructors[common.TRONChain] = tron.NewConstructor(chainRPCs[common.TRONChain])
		static.Chains = append(static.Chains, common.TRONChain)
	}

	// DCR is opt-in (mocknet profile "decred", DCR_DISABLED=false on bifrost at v1.137.0+)
	if strings.EqualFold(os.Getenv("SIM_DCR"), "true") {
		waitForDCRVoterReadiness(envOrDefault("DCR_VOTER_CTL_ENDPOINT", "http://localhost:18657"))
		liteClientConstructors[common.DCRChain] = decred.NewConstructor(chainRPCs[common.DCRChain])
		static.Chains = append(static.Chains, common.DCRChain)
	}

	// combine all actor dags for the complete test run
	root := &Actor{Name: "root"}
	root.Append(static.Bootstrap())
	root.Append(static.Insolvency())
	root.Append(actors.NewSolvencyCheckActor())
	root.Append(static.Swaps())
	root.Append(static.ZecSwaps())
	root.Append(static.ZecMemoLimits())
	root.Append(static.Arbs())
	root.Append(features.DashInstantSend())
	root.Append(actors.NewHaltChainActor(common.THORChain))
	root.Append(actors.NewChurnActor())
	root.Append(static.Ragnarok())
	root.Append(features.Consolidate())
	root.Append(static.Ragnarok())

	// gather config from the environment
	parallelism := os.Getenv("PARALLELISM")
	if parallelism == "" {
		parallelism = DefaultParallelism
	}
	parallelismInt, err := strconv.Atoi(parallelism)
	if err != nil {
		log.Fatal().Err(err).Msg("failed to parse PARALLELISM")
	}

	cfg := InitConfig(parallelismInt)

	// start watchers
	for _, w := range []*Watcher{watchers.NewInvariants()} {
		log.Info().Str("watcher", w.Name).Msg("starting watcher")
		go func(w *Watcher) {
			err := w.Execute(cfg, log.Output(os.Stderr))
			if err != nil {
				log.Fatal().Err(err).Msg("watcher failed")
			}
		}(w)
	}

	// run the simulation
	dag.Execute(cfg, root, parallelismInt)
}

func waitForDCRVoterReadiness(ctlEndpoint string) {
	statusURL := strings.TrimRight(ctlEndpoint, "/") + "/status"
	deadline := time.Now().Add(5 * time.Minute)
	client := &http.Client{Timeout: 5 * time.Second}
	for {
		if time.Now().After(deadline) {
			log.Fatal().Str("url", statusURL).Msg("timed out waiting for decred regnet voter to be ready")
		}
		res, err := client.Get(statusURL)
		if err == nil && res.StatusCode == http.StatusOK {
			var status struct {
				Ready  bool   `json:"ready"`
				Height uint32 `json:"height"`
			}
			decErr := json.NewDecoder(res.Body).Decode(&status)
			res.Body.Close()
			if decErr == nil && status.Ready && status.Height > 0 {
				log.Info().Uint32("height", status.Height).Msg("decred regnet voter ready")
				return
			}
		} else if res != nil {
			res.Body.Close()
		}
		log.Info().Str("url", statusURL).Msg("waiting for decred regnet voter to be ready")
		time.Sleep(time.Second)
	}
}
