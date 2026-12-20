package evm

import (
	"fmt"
	"math/big"

	"gitlab.com/mayachain/mayanode/common"
)

// expectedChainIDs is the EIP-155 chain id bifrost must see for each EVM chain on
// each network. Stagenet runs against the mainnet chains. The mocknet values are
// the local dev nodes (geth --dev 1337, nitro --dev 412346, avalanche local 43112,
// BSC geth dev node with its own genesis 1397); every mocknet id is distinct so a
// signature for one mock chain is never valid on another.
var expectedChainIDs = map[common.ChainNetwork]map[common.Chain]int64{
	common.MainNet:  {common.ETHChain: 1, common.ARBChain: 42161, common.AVAXChain: 43114, common.BSCChain: 56},
	common.StageNet: {common.ETHChain: 1, common.ARBChain: 42161, common.AVAXChain: 43114, common.BSCChain: 56},
	common.MockNet:  {common.ETHChain: 1337, common.ARBChain: 412346, common.AVAXChain: 43112, common.BSCChain: 1397},
}

// ExpectedChainID returns the built-in chain id for chain on network.
func ExpectedChainID(network common.ChainNetwork, chain common.Chain) (int64, bool) {
	id, ok := expectedChainIDs[network][chain]
	return id, ok
}

// ResolveChainID pins the chain id bifrost signs and recovers senders with. The
// expected value is `configured` when positive, else the built-in value for the
// current network; a chain with neither refuses to start. The RPC's eth_chainId
// must match it: trusting the RPC would let a misconfigured or malicious endpoint
// (e.g. one EVM chain's RPC wired to another chain's client) make the vault sign
// transactions replayable on a different chain.
func ResolveChainID(chain common.Chain, configured int64, rpcChainID *big.Int) (*big.Int, error) {
	return resolveChainID(common.CurrentChainNetwork, chain, configured, rpcChainID)
}

func resolveChainID(network common.ChainNetwork, chain common.Chain, configured int64, rpcChainID *big.Int) (*big.Int, error) {
	if configured < 0 {
		return nil, fmt.Errorf("%s: invalid expected_chain_id %d", chain, configured)
	}
	expected := configured
	if expected == 0 {
		var ok bool
		if expected, ok = ExpectedChainID(network, chain); !ok {
			return nil, fmt.Errorf("%s: no expected chain id for network %d, set expected_chain_id", chain, network)
		}
	}
	if rpcChainID == nil || rpcChainID.Sign() <= 0 {
		return nil, fmt.Errorf("%s: invalid rpc chain id %v", chain, rpcChainID)
	}
	if !rpcChainID.IsInt64() || rpcChainID.Int64() != expected {
		return nil, fmt.Errorf("%s: rpc chain id %s does not match expected chain id %d", chain, rpcChainID, expected)
	}
	return big.NewInt(expected), nil
}
