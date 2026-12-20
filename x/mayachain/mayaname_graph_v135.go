package mayachain

import (
	"fmt"
	"strings"

	"gitlab.com/mayachain/mayanode/common/cosmos"
	"gitlab.com/mayachain/mayanode/constants"
	"gitlab.com/mayachain/mayanode/x/mayachain/types"
)

// Consensus limits; changing these requires a new network version. Work counts
// each expanded edge, including repeated visits through shared DAG descendants.
const (
	mayaNameMaxDepthV135    = 10
	mayaNameMaxChildrenV135 = 5
	mayaNameMaxWorkV135     = 100
)

type mayaNameGraphEdgeV135 struct {
	parent string
	index  int
}

func canonicalMAYANameV135(mn MAYAName) MAYAName {
	mn.Name = strings.ToLower(mn.Name)
	mn.Subaffiliates = append([]types.MAYANameSubaffiliate(nil), mn.Subaffiliates...)
	for i := range mn.Subaffiliates {
		mn.Subaffiliates[i].Name = strings.ToLower(mn.Subaffiliates[i].Name)
	}
	return mn
}

// Iterative DFS uses a path set for cycles and a global edge budget for DAG
// expansion. Completed vertices cannot be skipped: payout amounts and rounding
// depend on the incoming path. The returned edge is the first unsafe edge in
// stored order, allowing callers to reject or prune that exact branch.
func walkMAYANameGraphV135(root MAYAName, load func(string) (MAYAName, bool, error)) (mayaNameGraphEdgeV135, error) {
	type frame struct {
		name        MAYAName
		next, depth int
	}
	root = canonicalMAYANameV135(root)
	stack := []frame{{name: root, depth: 1}}
	if root.Name == "" {
		stack[0].depth = 0
	}
	path := map[string]bool{}
	if root.Name != "" {
		path[root.Name] = true
	}
	work := 0
	for len(stack) > 0 {
		f := &stack[len(stack)-1]
		if f.next >= len(f.name.Subaffiliates) {
			delete(path, f.name.Name)
			stack = stack[:len(stack)-1]
			continue
		}
		edge := mayaNameGraphEdgeV135{parent: f.name.Name, index: f.next}
		sub := f.name.Subaffiliates[f.next]
		f.next++
		work++
		if f.name.Name != "" && len(f.name.Subaffiliates) > mayaNameMaxChildrenV135 {
			return edge, fmt.Errorf("MAYAName %s exceeds %d subaffiliates at %s -> %s", f.name.Name, mayaNameMaxChildrenV135, f.name.Name, sub.Name)
		}
		if work > mayaNameMaxWorkV135 {
			return edge, fmt.Errorf("MAYAName graph exceeds %d expanded edges at %s -> %s", mayaNameMaxWorkV135, f.name.Name, sub.Name)
		}
		if sub.Bps.GT(cosmos.NewUint(constants.MaxBasisPts)) {
			return edge, fmt.Errorf("invalid MAYAName subaffiliate basis points")
		}
		name := strings.ToLower(sub.Name)
		if path[name] {
			return edge, fmt.Errorf("circular MAYAName reference: %s at %s -> %s", name, f.name.Name, sub.Name)
		}
		mn, exists, err := load(name)
		if err != nil {
			return edge, fmt.Errorf("load MAYAName %s: %w", name, err)
		}
		if !exists {
			continue
		}
		if f.depth >= mayaNameMaxDepthV135 {
			return edge, fmt.Errorf("MAYAName graph exceeds depth %d at %s -> %s", mayaNameMaxDepthV135, f.name.Name, sub.Name)
		}
		depth := f.depth + 1
		path[name] = true
		stack = append(stack, frame{name: canonicalMAYANameV135(mn), depth: depth})
	}
	return mayaNameGraphEdgeV135{}, nil
}
