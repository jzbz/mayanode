package actors

import (
	"fmt"
	"time"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/test/simulation/pkg/mayanode"
	. "gitlab.com/mayachain/mayanode/test/simulation/pkg/types"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

////////////////////////////////////////////////////////////////////////////////////////
// ChurnActor
////////////////////////////////////////////////////////////////////////////////////////

// ChurnActor assumes that the mocknet was started with multiple nodes.
type ChurnActor struct {
	Actor
}

func NewChurnActor() *Actor {
	a := &ChurnActor{
		Actor: Actor{
			Name: "Churn",
			Ops:  []Op{},
		},
	}
	a.Timeout = 5 * time.Minute

	a.Ops = append(a.Ops, a.startChurn)
	a.Ops = append(a.Ops, a.waitForChurnComplete)

	return &a.Actor
}

////////////////////////////////////////////////////////////////////////////////////////
// Ops
////////////////////////////////////////////////////////////////////////////////////////

func (a *ChurnActor) startChurn(config *OpConfig) OpResult {
	// should be one active node
	nodes, err := mayanode.GetNodes()
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to get nodes")
		return OpResult{
			Continue: false,
		}
	}
	if len(nodes) < 2 {
		a.Log().
			Info().
			Int("node_count", len(nodes)).
			Msg("skipping churn; not enough mayanode nodes")
		return OpResult{
			Finish: true,
		}
	}
	activeNodes := map[string]bool{}
	for _, node := range nodes {
		if node.Status == types.NodeStatus_Active.String() {
			activeNodes[node.NodeAddress] = true
		}
	}
	if len(activeNodes) > 1 {
		return OpResult{
			Finish: true,
			Error:  fmt.Errorf("should be one active node before churn"),
		}
	}

	// send mimir to unhalt churn
	node := config.NodeAccounts[0]
	if !node.Acquire() {
		a.Log().Error().Msg("failed to acquire node lock")
		return OpResult{
			Continue: false,
		}
	}
	defer node.Release()
	accAddr, err := node.PubKey(common.BASEChain).GetMayaAddress()
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to get thor address")
		return OpResult{
			Continue: false,
		}
	}

	mimir := types.NewMsgMimir("HALTCHURNING", 0, accAddr)
	txid, err := node.Mayachain.Broadcast(mimir)
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to broadcast mimir")
		return OpResult{
			Continue: false,
		}
	}
	a.Log().Info().Str("txid", txid.String()).Msg("broadcasted mimir")

	return OpResult{
		Continue: true,
	}
}

func (a *ChurnActor) waitForChurnComplete(config *OpConfig) OpResult {
	network, err := mayanode.GetNetwork()
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to get network")
		return OpResult{
			Continue: false,
		}
	}

	nodes, err := mayanode.GetNodes()
	if err != nil {
		a.Log().Error().Err(err).Msg("failed to get nodes")
		return OpResult{
			Continue: false,
		}
	}
	activeNodes := 0
	for _, node := range nodes {
		if node.Status == types.NodeStatus_Active.String() {
			activeNodes++
		}
	}
	if activeNodes <= 1 {
		a.Log().Info().Msg("waiting for churn to start")
		return OpResult{
			Continue: false,
		}
	}

	if !network.VaultsMigrating {
		a.Log().Info().Msg("churn ended")
		return OpResult{
			Continue: true,
		}
	}

	a.Log().Info().Msg("waiting for churn to end")
	return OpResult{
		Continue: false,
	}
}
