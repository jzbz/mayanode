package types

import (
	"errors"
	"testing"

	. "gopkg.in/check.v1"
)

func Test(t *testing.T) { TestingT(t) }

type ActorSuite struct{}

var _ = Suite(&ActorSuite{})

func (s *ActorSuite) TestInit(c *C) {
	root := &Actor{Name: "root"}
	child1 := &Actor{Name: "child1"}
	child2 := &Actor{Name: "child2"}
	grandchild1 := &Actor{Name: "grandchild1"}
	grandchild2 := &Actor{Name: "grandchild2"}

	root.Children = []*Actor{child1, child2}
	child1.Children = []*Actor{grandchild1}
	child2.Children = []*Actor{grandchild2}

	root.InitRoot()

	// init the atomics
	c.Assert(child1.started, NotNil)
	c.Assert(child1.finished, NotNil)
	c.Assert(grandchild2.started, NotNil)
	c.Assert(grandchild2.finished, NotNil)

	// ensure parents are set
	c.Assert(child1.parents, DeepEquals, []*Actor{root})
	c.Assert(grandchild2.parents, DeepEquals, []*Actor{child2})
}

func (s *ActorSuite) TestWalkDepthFirst(c *C) {
	root := &Actor{Name: "root"}
	child1 := &Actor{Name: "child1"}
	child2 := &Actor{Name: "child2"}
	grandchild1 := &Actor{Name: "grandchild1"}
	grandchild2 := &Actor{Name: "grandchild2"}

	root.Children = []*Actor{child1, child2}
	child1.Children = []*Actor{grandchild1}
	child2.Children = []*Actor{grandchild2}

	root.InitRoot()

	var visited []string
	root.WalkDepthFirst(func(a *Actor) bool {
		visited = append(visited, a.Name)
		return a.Execute(nil) == nil
	})

	expected := []string{"root", "child1", "grandchild1", "child2", "grandchild2"}
	c.Assert(visited, DeepEquals, expected)
}

func (s *ActorSuite) TestWalkDepthFirstFail(c *C) {
	opFail := func(config *OpConfig) OpResult {
		return OpResult{Continue: false, Finish: true, Error: errors.New("foo")}
	}

	root := &Actor{Name: "root"}
	child1 := &Actor{Name: "child1"}
	child2 := &Actor{Name: "child2", Ops: []Op{opFail}}
	child3 := &Actor{Name: "child3"}
	grandchild1 := &Actor{Name: "grandchild1"}
	grandchild2 := &Actor{Name: "grandchild2"}
	grandchild3 := &Actor{Name: "grandchild3"}

	root.Children = []*Actor{child1, child2, child3}
	child1.Children = []*Actor{grandchild1}
	child2.Children = []*Actor{grandchild2}
	child3.Children = []*Actor{grandchild3}

	root.InitRoot()

	var visited []string
	root.WalkDepthFirst(func(a *Actor) bool {
		visited = append(visited, a.Name)
		return a.Execute(nil) == nil
	})

	expected := []string{"root", "child1", "grandchild1", "child2"}
	c.Assert(visited, DeepEquals, expected)
}

func (s *ActorSuite) TestWalkBreadthFirst(c *C) {
	root := &Actor{Name: "root"}
	child1 := &Actor{Name: "child1"}
	child2 := &Actor{Name: "child2"}
	grandchild1 := &Actor{Name: "grandchild1"}
	grandchild2 := &Actor{Name: "grandchild2"}

	root.Children = []*Actor{child1, child2}
	child1.Children = []*Actor{grandchild1}
	child2.Children = []*Actor{grandchild2}

	root.InitRoot()

	var visited []string
	root.WalkBreadthFirst(func(a *Actor) bool {
		visited = append(visited, a.Name)
		return a.Execute(nil) == nil
	})

	expected := []string{"root", "child1", "child2", "grandchild1", "grandchild2"}
	c.Assert(visited, DeepEquals, expected)
}

func (s *ActorSuite) TestAppendAndWalkDeduplicateSharedLeaves(c *C) {
	// Build a DAG where two parents share the same leaf.
	leaf := &Actor{Name: "leaf"}
	parent1 := &Actor{Name: "parent1", Children: []*Actor{leaf}}
	parent2 := &Actor{Name: "parent2", Children: []*Actor{leaf}}
	root := &Actor{Name: "root", Children: []*Actor{parent1, parent2}}

	// Append a child to the root. This should append to the unique leaf exactly once.
	child := &Actor{Name: "child"}
	root.Append(child)

	// The shared leaf should have exactly one child edge to 'child'.
	c.Assert(len(leaf.Children), Equals, 1)
	c.Assert(leaf.Children[0], Equals, child)

	// The child's parents should include the leaf exactly once.
	c.Assert(len(child.Parents()), Equals, 1)
	c.Assert(child.Parents()[0], Equals, leaf)

	// Walkers should visit each actor exactly once even with shared nodes.
	visitedDF := map[*Actor]int{}
	root.WalkDepthFirst(func(a *Actor) bool {
		visitedDF[a]++
		return true
	})
	for actor, n := range visitedDF {
		c.Assert(n, Equals, 1, Commentf("depth-first visited %s %d times", actor.Name, n))
	}

	visitedBF := map[*Actor]int{}
	root.WalkBreadthFirst(func(a *Actor) bool {
		visitedBF[a]++
		return true
	})
	for actor, n := range visitedBF {
		c.Assert(n, Equals, 1, Commentf("breadth-first visited %s %d times", actor.Name, n))
	}

	// Appending the same child again should not duplicate edges.
	root.Append(child)
	c.Assert(len(leaf.Children), Equals, 1)
	c.Assert(len(child.Parents()), Equals, 1)

	// Appending a different child should attach to the new leaves (now 'child'),
	// not to 'leaf' which is no longer a leaf after the first append.
	child2 := &Actor{Name: "child2"}
	root.Append(child2)
	c.Assert(len(leaf.Children), Equals, 1)
	c.Assert(leaf.Children[0], Equals, child)
	c.Assert(len(child.Children), Equals, 1)
	c.Assert(child.Children[0], Equals, child2)
	c.Assert(len(child2.Parents()), Equals, 1)
	c.Assert(child2.Parents()[0], Equals, child)
}
