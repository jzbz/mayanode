package static

import (
	"fmt"
	"testing"

	"gitlab.com/mayachain/mayanode/common"
)

func TestInsolvencyUsesBoundedConcurrencyAndSingleRearmRepresentative(t *testing.T) {
	suite := Insolvency()
	if got, want := len(suite.Children), insolvencyConcurrency; got != want {
		t.Fatalf("expected %d concurrency lanes, got %d", want, got)
	}

	expected := make(map[string]bool)
	for _, chain := range Chains {
		if !chain.Equals(common.XRDChain) {
			expected[fmt.Sprintf("Insolvency-%s", chain)] = true
		}
	}

	seen := make(map[string]bool)
	rearmActors := 0
	for _, lane := range suite.Children {
		actor := lane
		for len(actor.Children) > 0 {
			if len(actor.Children) != 1 {
				t.Fatalf("lane %s branches to %d actors", lane.Name, len(actor.Children))
			}
			actor = actor.Children[0]
			if !expected[actor.Name] {
				t.Fatalf("unexpected actor %s", actor.Name)
			}
			if seen[actor.Name] {
				t.Fatalf("actor %s appears more than once", actor.Name)
			}
			seen[actor.Name] = true

			if len(actor.Ops) == 13 {
				rearmActors++
				if got, want := actor.Name, fmt.Sprintf("Insolvency-%s", insolvencyCadenceRearmChain); got != want {
					t.Fatalf("expected cadence re-arm on %s, got %s", want, got)
				}
			} else if got, want := len(actor.Ops), 8; got != want {
				t.Fatalf("expected %d standard operations for %s, got %d", want, actor.Name, got)
			}
		}
	}

	if got, want := len(seen), len(expected); got != want {
		t.Fatalf("expected %d insolvency actors, got %d", want, got)
	}
	if got, want := rearmActors, 1; got != want {
		t.Fatalf("expected %d cadence re-arm actor, got %d", want, got)
	}
}
