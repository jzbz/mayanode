package evm

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/rpc"

	stypes "gitlab.com/mayachain/mayanode/bifrost/mayaclient/types"
	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/config"
)

// finalityMode is how the client decides that an inbound block is final.
type finalityMode string

const (
	// finalityInstant treats every scanned block as final (no confirmations).
	finalityInstant finalityMode = "instant"
	// finalityConfirmations waits for a fixed number of blocks on top of the inbound.
	finalityConfirmations finalityMode = "confirmations"
	// finalityFinalized waits until the RPC "finalized" tag reaches the inbound block.
	finalityFinalized finalityMode = "finalized"

	// finalizedHeightRefresh bounds how often the finalized tag is queried while
	// observations are waiting on it.
	finalizedHeightRefresh = time.Second
)

// confirmationPolicy is the resolved finality rule for one chain.
type confirmationPolicy struct {
	mode finalityMode
	// confirmations is reported as ConfirmationRequired for every observation in the
	// "confirmations" and "finalized" modes. It sets the observed finalise height, so
	// it must be a constant that every node agrees on.
	confirmations int64
}

// defaultConfirmationPolicies holds the chains whose finality rule is known. Any other
// chain must configure `finality` (and `confirmations`) explicitly or the client
// refuses to start; it never guesses. Off mocknet the confirmations of a listed
// chain cannot be changed by configuration (see resolveConfirmationPolicyFor).
var defaultConfirmationPolicies = map[common.Chain]confirmationPolicy{
	common.AVAXChain: {mode: finalityInstant},
	common.ARBChain:  {mode: finalityInstant},
	// BEP-126 fast finality, with THORNode's 3 confirmations as the voted value
	common.BSCChain: {mode: finalityFinalized, confirmations: 3},
}

// resolveConfirmationPolicy returns the policy for the current network.
func resolveConfirmationPolicy(cfg config.BifrostChainConfiguration) (confirmationPolicy, error) {
	return resolveConfirmationPolicyFor(common.CurrentChainNetwork, cfg)
}

// resolveConfirmationPolicyFor returns the policy from configuration, falling back to
// the chain's built-in default when `finality` is empty.
//
// The confirmations value is reported with every observation and sets the voted
// finalise height, so a node that changes it never matches the others' votes. Off
// mocknet, a chain with a built-in rule must therefore keep the built-in
// confirmations whatever finality mode it is configured with (the mode only changes
// how long this node waits before observing); a different value refuses to start.
// Mocknet configures its own value on every node.
func resolveConfirmationPolicyFor(network common.ChainNetwork, cfg config.BifrostChainConfiguration) (confirmationPolicy, error) {
	policy, err := configuredConfirmationPolicy(cfg)
	if err != nil {
		return confirmationPolicy{}, err
	}
	if builtin, ok := defaultConfirmationPolicies[cfg.ChainID]; ok && network != common.MockNet &&
		policy.confirmations != builtin.confirmations {
		return confirmationPolicy{}, fmt.Errorf("chain %s: finality %s with %d confirmations differs from the network's %d confirmations, which set the voted finalise height: remove the finality/confirmations override",
			cfg.ChainID, policy.mode, policy.confirmations, builtin.confirmations)
	}
	return policy, nil
}

// configuredConfirmationPolicy returns the policy from configuration, falling back to
// the chain's built-in default when `finality` is empty.
func configuredConfirmationPolicy(cfg config.BifrostChainConfiguration) (confirmationPolicy, error) {
	mode := finalityMode(strings.ToLower(strings.TrimSpace(cfg.Finality)))
	if mode == "" {
		policy, ok := defaultConfirmationPolicies[cfg.ChainID]
		if !ok {
			return confirmationPolicy{}, fmt.Errorf("no finality rule for chain %s: set finality (instant|confirmations|finalized) and confirmations", cfg.ChainID)
		}
		return policy, nil
	}
	switch mode {
	case finalityInstant:
		if cfg.Confirmations != 0 {
			return confirmationPolicy{}, fmt.Errorf("chain %s: confirmations must be 0 with instant finality", cfg.ChainID)
		}
		return confirmationPolicy{mode: mode}, nil
	case finalityConfirmations, finalityFinalized:
		if cfg.Confirmations < 1 {
			return confirmationPolicy{}, fmt.Errorf("chain %s: %s finality requires confirmations >= 1", cfg.ChainID, mode)
		}
		return confirmationPolicy{mode: mode, confirmations: cfg.Confirmations}, nil
	default:
		return confirmationPolicy{}, fmt.Errorf("chain %s: unknown finality %q", cfg.ChainID, cfg.Finality)
	}
}

// finalizedHeightSource is the slice of the RPC the finalized mode needs.
type finalizedHeightSource interface {
	GetFinalizedHeight() (int64, error)
}

// JSON-RPC error codes that are a definite "not supported" answer to the probe:
// the method does not exist, or the params (the "finalized" block tag) are
// rejected, which is how nodes without the tag answer.
const (
	rpcCodeMethodNotFound = -32601
	rpcCodeInvalidParams  = -32602
)

var (
	// finalizedProbeAttempts bounds the startup probe of the finalized tag; a
	// transient answer (rate limit, syncing node, transport error) is retried.
	finalizedProbeAttempts = 5
	// finalizedProbeBackoff is the pause between two probe attempts.
	finalizedProbeBackoff = 2 * time.Second
)

// isFinalizedTagUnsupported reports whether err is the node's definite answer that
// it does not serve the "finalized" tag. Any other JSON-RPC error (-32005 limit
// exceeded, -32000 header not found while syncing, ...) or a transport failure is
// transient and must not downgrade the finality rule.
func isFinalizedTagUnsupported(err error) bool {
	var rpcErr rpc.Error
	if !errors.As(err, &rpcErr) {
		return false
	}
	switch rpcErr.ErrorCode() {
	case rpcCodeMethodNotFound, rpcCodeInvalidParams:
		return true
	default:
		return false
	}
}

// finalityTracker evaluates readiness for a confirmation policy.
type finalityTracker struct {
	policy confirmationPolicy
	rpc    finalizedHeightSource

	// fallbackReason is set when the finalized mode fell back to confirmations
	// because the node does not serve the tag.
	fallbackReason error

	mu             sync.Mutex
	finalizedAt    time.Time
	finalizedCache int64
}

// newFinalityTracker resolves the policy and, for the finalized mode, probes the RPC.
// Only a definite "unsupported" answer (see isFinalizedTagUnsupported) makes the
// tracker fall back to `confirmations`; any other failure is retried a few times
// and then returned, so the client does not start with a silently weaker rule
// (the chain loader retries a client that failed to start).
func newFinalityTracker(cfg config.BifrostChainConfiguration, source finalizedHeightSource) (*finalityTracker, error) {
	policy, err := resolveConfirmationPolicy(cfg)
	if err != nil {
		return nil, err
	}
	t := &finalityTracker{policy: policy, rpc: source}
	if policy.mode != finalityFinalized {
		return t, nil
	}
	if source == nil {
		return nil, fmt.Errorf("chain %s: finalized finality requires an rpc", cfg.ChainID)
	}
	var height int64
	for attempt := 1; ; attempt++ {
		height, err = source.GetFinalizedHeight()
		if err == nil || isFinalizedTagUnsupported(err) || attempt >= finalizedProbeAttempts {
			break
		}
		time.Sleep(finalizedProbeBackoff)
	}
	switch {
	case err == nil:
		t.finalizedCache = height
		t.finalizedAt = time.Now()
	case isFinalizedTagUnsupported(err):
		t.policy.mode = finalityConfirmations
		t.fallbackReason = err
	default:
		return nil, fmt.Errorf("chain %s: fail to probe finalized block tag after %d attempts: %w", cfg.ChainID, finalizedProbeAttempts, err)
	}
	return t, nil
}

// confirmationsRequired is the ConfirmationRequired value for every deck.
func (t *finalityTracker) confirmationsRequired() int64 {
	return t.policy.confirmations
}

// ready reports whether every item of txIn is final. scannerHeight is the height the
// block scanner is processing.
func (t *finalityTracker) ready(txIn stypes.TxIn, scannerHeight int64) (bool, error) {
	if len(txIn.TxArray) == 0 || txIn.MemPool {
		return true, nil
	}
	// the deck holds one block; use the highest item height defensively
	height := txIn.TxArray[0].BlockHeight
	for _, item := range txIn.TxArray {
		if item.BlockHeight > height {
			height = item.BlockHeight
		}
	}
	switch t.policy.mode {
	case finalityInstant:
		return true, nil
	case finalityConfirmations:
		return scannerHeight-height >= txIn.ConfirmationRequired, nil
	case finalityFinalized:
		finalized, err := t.finalizedHeight(height)
		if err != nil {
			return false, err
		}
		return finalized >= height, nil
	default:
		return false, fmt.Errorf("unknown finality %q", t.policy.mode)
	}
}

// finalizedHeight returns the cached finalized height, refreshing it (at most once per
// finalizedHeightRefresh) while it is below the height being waited on.
func (t *finalityTracker) finalizedHeight(want int64) (int64, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finalizedCache >= want || time.Since(t.finalizedAt) < finalizedHeightRefresh {
		return t.finalizedCache, nil
	}
	height, err := t.rpc.GetFinalizedHeight()
	if err != nil {
		return t.finalizedCache, err
	}
	t.finalizedAt = time.Now()
	// the finalized tag never moves backwards; ignore a lagging RPC answer
	if height > t.finalizedCache {
		t.finalizedCache = height
	}
	return t.finalizedCache, nil
}
