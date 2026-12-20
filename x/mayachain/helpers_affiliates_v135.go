package mayachain

import (
	"fmt"
	"strings"

	"gitlab.com/mayachain/mayanode/common"
	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

func skimAffiliateFeesV135(ctx cosmos.Context, mgr Manager, mainTx common.Tx, signer cosmos.AccAddress, memoStr string, maxTotalAffBps cosmos.Uint, fromModule string) (cosmos.Uint, error) {
	if mainTx.IsEmpty() {
		return cosmos.ZeroUint(), fmt.Errorf("main tx is empty")
	}
	if mainTx.Coins[0].IsEmpty() {
		return cosmos.ZeroUint(), fmt.Errorf("coin is empty")
	}
	memo, err := ParseMemoWithMAYANames(ctx, mgr.Keeper(), memoStr)
	if err != nil {
		ctx.Logger().Error("fail to parse swap memo", "memo", memoStr, "error", err)
		return cosmos.ZeroUint(), err
	}
	affiliates := memo.GetAffiliates()
	affiliatesBps := memo.GetAffiliatesBasisPoints()
	if len(affiliates) == 0 || len(affiliatesBps) == 0 {
		return cosmos.ZeroUint(), nil
	}
	root := virtualMAYANameV135(affiliates, affiliatesBps)
	var parsedNames map[string]types.MAYAName
	if swapMemo, ok := memo.(SwapMemo); ok {
		parsedNames = make(map[string]types.MAYAName)
		for _, name := range affiliates {
			key := strings.ToLower(name)
			if mn, exists := swapMemo.MAYANameCache[key]; exists {
				parsedNames[key] = mn
			}
		}
	}
	shares, _ := calculateVirtualRootAffiliateSharesV135WithCache(ctx, mgr, root, mainTx.Coins[0].Amount, maxTotalAffBps, parsedNames)
	swapIndex := 1
	totalDistributed := cosmos.ZeroUint()
	tickGranularity := uint64(mgr.Keeper().GetConfigInt64(ctx, constants.AffiliateFeeTickGranularity))
	for _, share := range shares {
		if share.amount.IsZero() {
			continue
		}
		distributed := distributeShare(ctx, mgr, share, mainTx, signer, &swapIndex, fromModule)
		totalDistributed = totalDistributed.Add(distributed)
		feeBpsTick := common.GetSafeShare(share.amount, mainTx.Coins[0].Amount,
			cosmos.NewUint(constants.MaxBasisPts).MulUint64(tickGranularity)).BigInt().Uint64()
		event := NewEventAffiliateFee(mainTx.ID, mainTx.Memo, share.mayaname.Name, share.cacaoDest,
			mainTx.Coins[0].Asset, feeBpsTick, mainTx.Coins[0].Amount, share.amount, share.parent,
			share.subFeeBps.BigInt().Uint64())
		if err = mgr.EventMgr().EmitEvent(ctx, event); err != nil {
			ctx.Logger().Error("fail to emit affiliate fee event", "error", err)
		}
		if share.mayaname.Name != "" && (share.mayaname.PreferredAsset.IsEmpty() || share.mayaname.PreferredAsset.IsNativeBase()) {
			if err = releaseAffiliateCollector(ctx, mgr, share.mayaname); err != nil {
				ctx.Logger().Error(fmt.Sprintf("failed to release affiliate collector funds for %s. Error: %s", share.mayaname.Name, err))
			}
		}
	}
	return totalDistributed, nil
}

func virtualMAYANameV135(affiliates []string, bps []cosmos.Uint) MAYAName {
	children := make([]types.MAYANameSubaffiliate, len(affiliates))
	for i := range affiliates {
		children[i] = types.MAYANameSubaffiliate{Name: affiliates[i], Bps: bps[i]}
	}
	return MAYAName{Name: "", PreferredAsset: common.EmptyAsset, Subaffiliates: children}
}

// Preflight counts expanded paths rather than unique vertices: a small DAG can
// otherwise produce exponentially many payouts. Each memo affiliate gets an
// independent bounded traversal so one affiliate cannot consume another's
// work budget.
func calculateNestedAffiliateSharesV135(ctx cosmos.Context, mgr Manager, mn MAYAName, amount, maxBps cosmos.Uint) ([]affiliateFeeShare, cosmos.Uint) {
	// Make a payout-only copy and cut unsafe edges from that copy. Cutting the
	// edge below the offending MAYAName makes it a leaf for this payout, while
	// preserving its own fee and unrelated siblings. The stored graph is never
	// changed by payout calculation.
	root, truncated := boundedPayoutMAYANameV135(mn)
	if truncated {
		ctx.Logger().Info("MAYAName payout capped legacy affiliate list", "mayaname", root.Name, "limit", mayaNameMaxWorkV135)
	}
	if root.Name == "" {
		if len(root.Subaffiliates) > mayaNameMaxWorkV135 {
			root.Subaffiliates = root.Subaffiliates[:mayaNameMaxWorkV135]
		}
		return calculateVirtualRootAffiliateSharesV135WithCache(ctx, mgr, root, amount, maxBps, nil)
	}
	graph, missing, load := newMAYANamePayoutGraphV135(ctx, mgr, root)
	root = graph[root.Name]
	prunedEdges := pruneUnsafeMAYANameBranchV135(root, graph, load)
	if prunedEdges > 0 {
		ctx.Logger().Info("skipped unsafe MAYAName affiliate branches for payout", "branches", prunedEdges)
	}
	return calculateValidatedAffiliateSharesV135(ctx, mgr, graph, missing, root, amount, maxBps)
}

func calculateVirtualRootAffiliateSharesV135WithCache(ctx cosmos.Context, mgr Manager, root MAYAName, amount, maxBps cosmos.Uint, parsedNames map[string]types.MAYAName) ([]affiliateFeeShare, cosmos.Uint) {
	remaining := maxBps
	if remaining.IsZero() {
		remaining = cosmos.NewUint(uint64(mgr.Keeper().GetConfigInt64(ctx, constants.MaxAffiliateFeeBasisPoints)))
	}
	shares := make([]affiliateFeeShare, 0)
	prunedEdges := 0
	for _, sub := range root.Subaffiliates {
		if remaining.IsZero() {
			break
		}
		branchRoot := MAYAName{Name: "", Subaffiliates: []types.MAYANameSubaffiliate{sub}}
		graph, missing, load := newMAYANamePayoutGraphV135WithCache(ctx, mgr, branchRoot, parsedNames)
		name := strings.ToLower(sub.Name)
		branch, exists, err := load(name)
		if err != nil {
			branchRoot.Subaffiliates = nil
			graph[branchRoot.Name] = branchRoot
			prunedEdges++
		} else if exists {
			prunedEdges += pruneUnsafeMAYANameBranchV135(branch, graph, load)
		}
		branchShares, branchRemaining := calculateValidatedAffiliateSharesV135(ctx, mgr, graph, missing, graph[branchRoot.Name], amount, remaining)
		shares = append(shares, branchShares...)
		remaining = branchRemaining
	}
	if prunedEdges > 0 {
		ctx.Logger().Info("skipped unsafe MAYAName affiliate branches for payout", "branches", prunedEdges)
	}
	return shares, remaining
}

func newMAYANamePayoutGraphV135(ctx cosmos.Context, mgr Manager, root MAYAName) (map[string]MAYAName, map[string]struct{}, func(string) (MAYAName, bool, error)) {
	return newMAYANamePayoutGraphV135WithCache(ctx, mgr, root, nil)
}

func newMAYANamePayoutGraphV135WithCache(ctx cosmos.Context, mgr Manager, root MAYAName, parsedNames map[string]types.MAYAName) (map[string]MAYAName, map[string]struct{}, func(string) (MAYAName, bool, error)) {
	graph := make(map[string]MAYAName)
	missing := make(map[string]struct{})
	var truncated bool
	root, truncated = boundedPayoutMAYANameV135(root)
	if truncated {
		ctx.Logger().Info("MAYAName payout capped legacy affiliate list", "mayaname", root.Name, "limit", mayaNameMaxWorkV135)
	}
	graph[root.Name] = root
	load := func(name string) (MAYAName, bool, error) {
		if n, ok := graph[name]; ok {
			return n, true, nil
		}
		if _, ok := missing[name]; ok {
			return MAYAName{}, false, nil
		}
		if mn, ok := parsedNames[name]; ok {
			mn, truncated = boundedPayoutMAYANameV135(mn)
			if truncated {
				ctx.Logger().Info("MAYAName payout capped legacy affiliate list", "mayaname", mn.Name, "limit", mayaNameMaxWorkV135)
			}
			graph[name] = mn
			return mn, true, nil
		}
		if !mgr.Keeper().MAYANameExists(ctx, name) {
			missing[name] = struct{}{}
			return MAYAName{}, false, nil
		}
		n, err := mgr.Keeper().GetMAYAName(ctx, name)
		if err != nil {
			return MAYAName{}, true, err
		}
		n, truncated = boundedPayoutMAYANameV135(n)
		if truncated {
			ctx.Logger().Info("MAYAName payout capped legacy affiliate list", "mayaname", n.Name, "limit", mayaNameMaxWorkV135)
		}
		graph[name] = n
		return n, true, nil
	}
	return graph, missing, load
}

// Payout honors legacy fanout up to the global edge-work limit. New v135
// updates remain capped at five direct children by validation, but silently
// applying that new limit to pre-existing records would change their fees.
func boundedPayoutMAYANameV135(mn MAYAName) (MAYAName, bool) {
	mn.Name = strings.ToLower(mn.Name)
	truncated := len(mn.Subaffiliates) > mayaNameMaxWorkV135
	children := mn.Subaffiliates
	if truncated {
		children = children[:mayaNameMaxWorkV135]
	}
	mn.Subaffiliates = append([]types.MAYANameSubaffiliate(nil), children...)
	for i := range mn.Subaffiliates {
		mn.Subaffiliates[i].Name = strings.ToLower(mn.Subaffiliates[i].Name)
	}
	return mn, truncated
}

func pruneUnsafeMAYANameBranchV135(root MAYAName, graph map[string]MAYAName, load func(string) (MAYAName, bool, error)) int {
	// A breadth-first, single-pass preflight gives each direct sibling a chance
	// to be loaded before any descendant can consume the work budget. The old
	// retry loop repeated a full 100-edge DFS after each pruned edge, multiplying
	// work and allowing a large first child to starve later siblings.
	type frame struct {
		name  string
		depth int
		path  []string
	}
	root, _ = boundedPayoutMAYANameV135(root)
	graph[root.Name] = root
	path := make([]string, 0, mayaNameMaxDepthV135)
	if root.Name != "" {
		path = append(path, root.Name)
	}
	rootDepth := 0
	if root.Name != "" {
		rootDepth = 1
	}
	queue := []frame{{name: root.Name, depth: rootDepth, path: path}}
	work, pruned := 0, 0
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		parent, ok := graph[current.name]
		if !ok {
			continue
		}
		for i := 0; i < len(parent.Subaffiliates); {
			if work == mayaNameMaxWorkV135 {
				// Keep already visited direct edges and turn the unvisited suffix
				// into no payouts. Cached descendants already queued remain payable
				// as leaves, so one expensive branch cannot suppress its siblings.
				pruned += len(parent.Subaffiliates) - i
				parent.Subaffiliates = parent.Subaffiliates[:i]
				graph[current.name] = parent
				for _, pending := range queue {
					if child, exists := graph[pending.name]; exists && len(child.Subaffiliates) != 0 {
						pruned += len(child.Subaffiliates)
						child.Subaffiliates = nil
						graph[pending.name] = child
					}
				}
				return pruned
			}
			work++
			sub := parent.Subaffiliates[i]
			name := strings.ToLower(sub.Name)
			circular := false
			for _, ancestor := range current.path {
				if ancestor == name {
					circular = true
					break
				}
			}
			if sub.Bps.GT(cosmos.NewUint(constants.MaxBasisPts)) || circular {
				parent.Subaffiliates = append(parent.Subaffiliates[:i], parent.Subaffiliates[i+1:]...)
				pruned++
				continue
			}
			child, exists, err := load(name)
			if err != nil {
				parent.Subaffiliates = append(parent.Subaffiliates[:i], parent.Subaffiliates[i+1:]...)
				pruned++
				continue
			}
			if !exists {
				i++
				continue
			}
			if current.depth >= mayaNameMaxDepthV135 {
				parent.Subaffiliates = append(parent.Subaffiliates[:i], parent.Subaffiliates[i+1:]...)
				pruned++
				continue
			}
			child, _ = boundedPayoutMAYANameV135(child)
			graph[name] = child
			childPath := make([]string, len(current.path)+1, mayaNameMaxDepthV135)
			copy(childPath, current.path)
			childPath[len(current.path)] = name
			queue = append(queue, frame{name: name, depth: current.depth + 1, path: childPath})
			i++
		}
		graph[current.name] = parent
	}
	return pruned
}

func calculateValidatedAffiliateSharesV135(ctx cosmos.Context, mgr Manager, graph map[string]MAYAName, missing map[string]struct{}, mayaname MAYAName, inputAmt, maxTotalAffBps cosmos.Uint) (shares []affiliateFeeShare, remainingAffBps cosmos.Uint) {
	affiliateFeeTickGranularity := uint64(mgr.Keeper().GetConfigInt64(ctx, constants.AffiliateFeeTickGranularity))
	var err error
	keeper := mgr.Keeper()
	maxBps := cosmos.NewUint(constants.MaxBasisPts) // 100%
	if mayaname.Name == "" {
		// for the root affiliates the total max allowed bps is maxTotalAffBps
		// if maxTotalAffBps is zero, use the default MaxAffiliateFeeBasisPoints = 2%
		if maxTotalAffBps.IsZero() {
			maxTotalAffBps = cosmos.NewUint(uint64(mgr.Keeper().GetConfigInt64(ctx, constants.MaxAffiliateFeeBasisPoints)))
		}
		remainingAffBps = maxTotalAffBps
	} else {
		// for sub-affiliates the total max allowed bps is MaxBasisPts (100%)
		remainingAffBps = maxBps
	}
	// get the direct subaffiliates of the MAYAName
	shares = make([]affiliateFeeShare, 0)
	for _, subAff := range mayaname.GetSubaffiliates() {
		var subAffMayaname MAYAName
		cacaoDest := common.NoAddress
		name := strings.ToLower(subAff.Name)
		if cached, ok := graph[name]; ok {
			subAffMayaname = cached
			// if preferred asset is set, leave the cacaDest empty (fee will be sent to affiliate collector)
			// else set it to cacao alias or owner
			if subAffMayaname.PreferredAsset.IsEmpty() {
				// fetch the cacao address of the mayaname
				cacaoDest = subAffMayaname.GetAlias(common.BASEChain)
				if cacaoDest.IsEmpty() {
					cacaoDest = common.Address(subAffMayaname.Owner.String())
					ctx.Logger().Info("affiliate MAYAName doesn't have native chain alias, owner will be used instead", "mayaname", subAffMayaname.Name, "owner", cacaoDest)
				}
			}
		} else if _, knownMissing := missing[name]; knownMissing {
			// if subaffiliate is not a mayaname, fetch the cacao address
			if cacaoDest, err = FetchAddress(ctx, keeper, subAff.Name, common.BASEChain); err != nil {
				// Skip unresolved aliases without mutating graph state.
				ctx.Logger().Info(fmt.Sprintf("invalid subaffiliate %s registered for %s, skipping it", subAff.Name, mayaname.Name))
				continue
			}
		} else {
			// v135 payout only follows records that passed bounded preflight.
			// Falling back to a keeper read here could reintroduce an unsafe
			// graph after the preflight deliberately stopped at its work cap.
			ctx.Logger().Info("skipping unvalidated MAYAName affiliate", "mayaname", subAff.Name)
			continue
		}
		// if the remaining bps (starting from 100%) is less than the current subaff bps means that
		/// the sum of subaffiliate shares exceed 100%, in this case ignore this and all subsequent subaffiliate
		if remainingAffBps.LT(subAff.Bps) {
			ctx.Logger().Error(fmt.Sprintf("sum of subaffiliate shares bps exceeds %s on subaffiliate %s", maxBps, subAff.Name))
			break
		}
		remainingAffBps = remainingAffBps.Sub(subAff.Bps)
		finalAffBps := subAff.Bps.MulUint64(affiliateFeeTickGranularity) // increase sub-affiliate bps calculation granularity for more precise distribution
		// process the subaffiliates if there are any
		if subAffMayaname.Name != "" && len(subAffMayaname.Subaffiliates) > 0 {
			// calculate the amount for this affiliate together with it's sub-affiliates
			subAmt := common.GetSafeShare(subAff.Bps, maxBps, inputAmt)
			// add subaffiliates' shares first
			subShares, remainingSubAffBps := calculateValidatedAffiliateSharesV135(ctx, mgr, graph, missing, subAffMayaname, subAmt, cosmos.ZeroUint())
			shares = append(shares, subShares...)
			// now add this affiliate as well with the remaining bps from subaffs (eg dog has subaff cat with subaffbps 40%, dog gets 60%)
			finalAffBps = remainingSubAffBps.Mul(subAff.Bps).QuoUint64(affiliateFeeTickGranularity)
		}
		subAmt := common.GetSafeShare(finalAffBps, maxBps.MulUint64(affiliateFeeTickGranularity), inputAmt)
		ctx.Logger().Debug("affiliate share calculated", "(sub)affiliate", subAff.Name, "bpsTicks", finalAffBps, "fee %", float64(finalAffBps.BigInt().Uint64())/float64(affiliateFeeTickGranularity/100), "input_amount", inputAmt, "aff_amount", subAmt)
		shares = append(shares, affiliateFeeShare{
			mayaname:  subAffMayaname,
			amount:    subAmt,
			cacaoDest: cacaoDest,
			// event fields
			parent:    mayaname.Name,
			subFeeBps: finalAffBps,
		})
	}

	return shares, remainingAffBps
}
