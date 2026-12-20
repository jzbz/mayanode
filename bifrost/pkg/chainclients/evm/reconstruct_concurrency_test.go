package evm

import (
	"sync"
	"testing"
	"time"

	"gitlab.com/mayachain/mayanode/bifrost/pubkeymanager"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

type reconstructPubKeyValidator struct {
	*pubkeymanager.MockPoolAddressValidator
	pubkeys common.PubKeys
}

func (v reconstructPubKeyValidator) GetAlgoPubKeys(common.SigningAlgo) common.PubKeys {
	return v.pubkeys
}

// TestReconstructLiabilitiesNonPositiveConcurrency: a 0 concurrency used to
// block on the first semaphore send (signing never became ready) and a
// negative one panicked making the channel.
func TestReconstructLiabilitiesNonPositiveConcurrency(t *testing.T) {
	for _, concurrency := range []int{0, -1} {
		stop := make(chan struct{})
		close(stop) // vault workers return at once
		c := &EVMClient{
			cfg: config.BifrostChainConfiguration{ChainID: common.ARBChain},
			pubkeyMgr: reconstructPubKeyValidator{
				MockPoolAddressValidator: pubkeymanager.NewMockPoolAddressValidator(),
				pubkeys:                  common.PubKeys{types.GetRandomPubKey(), types.GetRandomPubKey()},
			},
			wg:       &sync.WaitGroup{},
			stopchan: stop,
		}
		c.cfg.ReconstructLiabilitiesConcurrency = concurrency
		c.wg.Add(1)
		done := make(chan struct{})
		go func() {
			defer close(done)
			c.reconstructLiabilities()
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("concurrency %d: reconstructLiabilities did not return", concurrency)
		}
	}
}
