package dependency

import (
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Edge is one dependency as the cycle check reads it: Stack depends on
// DependsOn.
type Edge struct {
	Stack, DependsOn kernel.ULID
}

// Graph is an account's dependencies as adjacency lists: each stack's
// upstreams, in the order the edges were added.
type Graph map[kernel.ULID][]kernel.ULID

// NewGraph is the graph of edges.
func NewGraph(edges []Edge) Graph {
	g := Graph{}
	for _, e := range edges {
		g.Add(e)
	}
	return g
}

// Add adds e to g.
func (g Graph) Add(e Edge) { g[e.Stack] = append(g[e.Stack], e.DependsOn) }

// Cycle is the cycle adding e would close, each stack once, starting at
// e's stack, or nil when g stays acyclic with e. A stack depending on
// itself is the cycle of that stack alone.
//
// ref: report 18 § "4.3 Graph rules"
func (g Graph) Cycle(e Edge) []kernel.ULID {
	back := g.path(e.DependsOn, e.Stack)
	if back == nil {
		return nil
	}
	// back ends at e's stack, which the cycle starts at.
	return append([]kernel.ULID{e.Stack}, back[:len(back)-1]...)
}

// path is the shortest path from from to to along upstream edges, both
// ends included, or nil when to is not upstream of from. A breadth-first
// walk in edge order makes the reported cycle the same on every server.
func (g Graph) path(from, to kernel.ULID) []kernel.ULID {
	parent := map[kernel.ULID]kernel.ULID{from: from}
	queue := []kernel.ULID{from}
	for len(queue) > 0 {
		at := queue[0]
		queue = queue[1:]
		if at == to {
			var out []kernel.ULID
			for ; at != from; at = parent[at] {
				out = append(out, at)
			}
			out = append(out, from)
			for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
				out[i], out[j] = out[j], out[i]
			}
			return out
		}
		for _, next := range g[at] {
			if _, seen := parent[next]; !seen {
				parent[next] = at
				queue = append(queue, next)
			}
		}
	}
	return nil
}
