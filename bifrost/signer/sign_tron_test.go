package signer

import (
	"testing"

	"gitlab.com/mayachain/mayanode/common"
)

func TestAllowFutureObservation(t *testing.T) {
	for chain, want := range map[common.Chain]bool{
		common.ETHChain:  true,
		common.ARBChain:  true,
		common.TRONChain: true,
		common.BTCChain:  false,
		common.ZECChain:  false,
	} {
		if got := allowFutureObservation(chain); got != want {
			t.Errorf("%s: %t", chain, got)
		}
	}
}
