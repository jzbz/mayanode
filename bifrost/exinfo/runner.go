package exinfo

import (
	"time"

	"github.com/rs/zerolog/log"
	"gitlab.com/mayachain/mayanode/constants"
)

// runner uses one Maya-paced ticker because cadence is enforced by each reporter.
func (d *dispatcher) runner() {
	logger := log.Logger.With().Str("module", "exinfo_runner").Logger()
	logger.Info().Msg("runner started")
	defer func() {
		d.wg.Done()
		logger.Info().Msg("runner stopped")
	}()

	interval := constants.MayachainBlockTime
	if interval <= 0 {
		logger.Error().Dur("interval", interval).Msg("exinfo runner disabled: non-positive Maya block time")
		<-d.stopper
		return
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			d.processRunnerTick()
		case <-d.stopper:
			return
		}
	}
}

// processRunnerTick enqueues one height-less task for each configured chain.
func (d *dispatcher) processRunnerTick() {
	for _, client := range d.chains {
		chain := client.GetChain()
		d.logger.Debug().Stringer("chain", chain).Msg("runner triggered check for chain")
		d.enqueueProcess(chain, fromRunner, 0)
	}
}
