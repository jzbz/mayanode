package static

import (
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/test/simulation/actors"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// Swaps
////////////////////////////////////////////////////////////////////////////////////////

func Swaps() *Actor {
	a := &Actor{
		Name: "Swaps",
	}

	// check every gas asset swap route
	for _, sourceChain := range Chains {
		for _, targetChain := range Chains {
			// skip swap to self
			if sourceChain.Equals(targetChain) {
				continue
			}
			// OUT:<SOL tx id> does not fit the 80-byte memo of BTC, DASH and
			// transparent ZEC: those routes are refunded (see docs/chains/solana.md)
			if sourceChain.Equals(common.SOLChain) && (targetChain.Equals(common.BTCChain) ||
				targetChain.Equals(common.DASHChain) || targetChain.Equals(common.ZECChain)) {
				continue
			}

			a.Children = append(
				a.Children, actors.NewSwapActor(sourceChain.GetGasAsset(), targetChain.GetGasAsset()),
			)
		}
	}

	// Add ZEC shielded address test
	a.Children = append(a.Children, actors.NewZECShieldedLPActor())

	return a
}
