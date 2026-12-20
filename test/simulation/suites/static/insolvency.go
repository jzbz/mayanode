package static

import (
	"fmt"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/test/simulation/actors"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

const insolvencyConcurrency = 3

var insolvencyCadenceRearmChain = common.BTCChain

////////////////////////////////////////////////////////////////////////////////////////
// Insolvency
////////////////////////////////////////////////////////////////////////////////////////

func Insolvency() *Actor {
	a := &Actor{
		Name: "Insolvency",
	}

	// Check every supported chain once. Arrange the actors in a fixed number of
	// serial lanes so the suite gets concurrency without overwhelming mocknet.
	chains := make([]common.Chain, 0, len(Chains))
	for _, chain := range Chains {
		if chain.Equals(common.XRDChain) {
			// XRD is intentionally excluded: InsolvencyActor only covers the
			// simulation-ignore memo flow and no longer implements an XRD path.
			continue
		}
		if chain.Equals(common.TRONChain) {
			// TRON is excluded explicitly: the insolvency flow needs a vault spend
			// the simulation wallet cannot make (TRON vault keys are TSS-only).
			continue
		}
		chains = append(chains, chain)
	}

	laneCount := insolvencyConcurrency
	if len(chains) < laneCount {
		laneCount = len(chains)
	}
	lanes := make([]*Actor, laneCount)
	for i := range lanes {
		lanes[i] = &Actor{Name: fmt.Sprintf("Insolvency-Lane-%d", i+1)}
		a.Children = append(a.Children, lanes[i])
	}

	for i, chain := range chains {
		verifyCadenceRearm := chain.Equals(insolvencyCadenceRearmChain)
		lanes[i%laneCount].Append(actors.NewInsolvencyActor(chain, verifyCadenceRearm))
	}

	return a
}
