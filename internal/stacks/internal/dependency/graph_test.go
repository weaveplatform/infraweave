package dependency_test

import (
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/stacks/internal/dependency"
)

// TestUnitGraphCycle adds an edge to graphs of named stacks and checks
// the cycle it would close, from the edge's dependant back to it, or none.
func TestUnitGraphCycle(t *testing.T) {
	t.Parallel()
	ids := map[string]kernel.ULID{}
	id := func(name string) kernel.ULID {
		if _, ok := ids[name]; !ok {
			ids[name] = kernel.NewULID()
		}
		return ids[name]
	}
	names := func(path []kernel.ULID) []string {
		var out []string
		for _, u := range path {
			for n, v := range ids {
				if v == u {
					out = append(out, n)
				}
			}
		}
		return out
	}
	// Each edge "a>b" is a depending on b.
	edge := func(s string) dependency.Edge {
		return dependency.Edge{Stack: id(s[:1]), DependsOn: id(s[2:])}
	}
	for _, c := range []struct {
		name  string
		graph []string
		add   string
		want  []string
	}{
		{"an edge into an empty graph", nil, "a>b", nil},
		{"a stack depending on itself", nil, "a>a", []string{"a"}},
		{"a chain extended at its foot", []string{"a>b", "b>c"}, "c>d", nil},
		{"a chain closed at its head", []string{"a>b", "b>c"}, "c>a", []string{"c", "a", "b"}},
		{"the reverse of an edge", []string{"a>b"}, "b>a", []string{"b", "a"}},
		{"a diamond", []string{"a>b", "a>c", "b>d"}, "c>d", nil},
		{"a diamond closed from its foot", []string{"a>b", "a>c", "b>d", "c>d"}, "d>a", []string{"d", "a", "b"}},
		{"a shortcut beside a chain", []string{"a>b", "b>c"}, "a>c", nil},
		{"a cycle through the second branch", []string{"a>b", "a>c", "c>e", "b>d"}, "e>a", []string{"e", "a", "c"}},
		{"disjoint graphs joined", []string{"a>b", "c>d"}, "b>c", nil},
	} {
		edges := make([]dependency.Edge, 0, len(c.graph))
		for _, e := range c.graph {
			edges = append(edges, edge(e))
		}
		g := dependency.NewGraph(edges)
		if got := names(g.Cycle(edge(c.add))); !slices.Equal(got, c.want) {
			t.Errorf("%s: adding %s closes %v, want %v", c.name, c.add, got, c.want)
		}
	}
}
