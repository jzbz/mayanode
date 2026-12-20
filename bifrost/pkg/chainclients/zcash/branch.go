package zcash

import (
	"errors"
	"fmt"
	"strconv"

	"gitlab.com/mayachain/mayanode/bifrost/pkg/chainclients/zcash/rpc"
	"gitlab.com/mayachain/mayanode/chain/zec/go/zec"
)

// errNoZcashBranch means the node schedule cannot name a consensus branch for a
// height. Signing must fail closed: a wrong branch id makes every signature
// invalid (ZIP 244 commits the branch id to the txid and every sighash).
var errNoZcashBranch = errors.New("no zcash consensus branch for height")

func parseBranchID(hexID string) (uint32, error) {
	v, err := strconv.ParseUint(hexID, 16, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid zcash branch id %q: %w", hexID, err)
	}
	if v == 0 {
		return 0, fmt.Errorf("invalid zcash branch id %q", hexID)
	}
	return uint32(v), nil
}

// branchIDFromSchedule returns the consensus branch id active at height per the
// node's upgrade schedule: the upgrade with the highest activation height not
// above height. Upgrades sharing that activation height are resolved through the
// node's nextblock, then chaintip, branch; if neither names one, it is rejected.
func branchIDFromSchedule(info *rpc.BlockchainInfo, height uint32) (uint32, error) {
	if info == nil || len(info.Upgrades) == 0 {
		return 0, fmt.Errorf("%w %d: empty upgrade schedule", errNoZcashBranch, height)
	}
	best := int64(-1)
	var candidates []uint32
	for hexID, upgrade := range info.Upgrades {
		if upgrade.ActivationHeight < 0 || upgrade.ActivationHeight > int64(height) {
			continue
		}
		id, err := parseBranchID(hexID)
		if err != nil {
			return 0, err
		}
		switch {
		case upgrade.ActivationHeight > best:
			best = upgrade.ActivationHeight
			candidates = []uint32{id}
		case upgrade.ActivationHeight == best:
			candidates = append(candidates, id)
		}
	}
	switch len(candidates) {
	case 0:
		return 0, fmt.Errorf("%w %d: no upgrade active", errNoZcashBranch, height)
	case 1:
		return candidates[0], nil
	}
	// Prefer the node's next-block branch, then its tip branch.
	for _, hexID := range []string{info.Consensus.NextBlock, info.Consensus.ChainTip} {
		if hexID == "" {
			continue
		}
		id, err := parseBranchID(hexID)
		if err != nil {
			return 0, err
		}
		for _, cand := range candidates {
			if cand == id {
				return id, nil
			}
		}
	}
	return 0, fmt.Errorf("%w %d: ambiguous upgrades at activation height %d", errNoZcashBranch, height, best)
}

// branchActiveAtOrBefore reports whether branch was activated at or below height
// in the node's schedule. An unknown branch reports false.
func branchActiveAtOrBefore(info *rpc.BlockchainInfo, branch, height uint32) (bool, error) {
	if info == nil {
		return false, fmt.Errorf("%w %d: empty upgrade schedule", errNoZcashBranch, height)
	}
	for hexID, upgrade := range info.Upgrades {
		id, err := parseBranchID(hexID)
		if err != nil {
			return false, err
		}
		if id == branch && upgrade.ActivationHeight >= 0 && upgrade.ActivationHeight <= int64(height) {
			return true, nil
		}
	}
	return false, nil
}

const (
	zecBranchNU63 = uint32(0x37a5165b)
	zecBranchNU7  = uint32(0x77190ad9)
	zecBranchNU8  = uint32(0x42e13092)
)

// legacyCheckpointBranch returns the branch a checkpoint written before the
// branch id was recorded (bifrost <= 1.135.3) was actually signed under: the
// compiled activation schedule of librustzcash 993e39ff. That library had no
// NU7, so every height from NU6.3 on was signed under NU6.3, also after the
// network activated NU7. Resolving such a checkpoint from the zebra schedule
// instead would rebuild a different tx (ZIP-244 commits the branch id to the
// txid) than the one its UTXO reservation and signer cache refer to, and the
// dead NU6.3 attempt would never be reported branch-stale.
func (c *Client) legacyCheckpointBranch(height uint32) (uint32, error) {
	return legacyBranchForHeight(height, c.getChainCfg().Net)
}

// legacyBranchForHeight maps the linked library's compiled schedule onto the
// 993e39ff schedule. The linked library now compiles NU7 (and may later
// compile NU8); both post-date that library, so both map back to NU6.3.
func legacyBranchForHeight(height uint32, net zec.Network) (uint32, error) {
	branch, err := zec.BranchIdValueForHeight(height, net)
	if err != nil {
		return 0, fmt.Errorf("fail to get legacy branch id for checkpoint height %d: %w", height, err)
	}
	if branch == zecBranchNU7 || branch == zecBranchNU8 {
		return zecBranchNU63, nil
	}
	return branch, nil
}

// branchIDForHeight reads the consensus branch id for height from the local
// zebra node. Errors are returned, never defaulted, so callers fail closed.
func (c *Client) branchIDForHeight(height uint32) (uint32, error) {
	info, err := c.client.GetBlockchainInfo()
	if err != nil {
		return 0, fmt.Errorf("fail to get zcash upgrade schedule: %w", err)
	}
	return branchIDFromSchedule(info, height)
}
