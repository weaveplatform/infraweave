package affected

import (
	"fmt"
	"slices"
)

// everything are the paths whose change runs every package: the module's
// dependencies, how tests are run and gated, and the selection itself,
// which is not trusted to judge its own change.
var everything = []string{
	"go.mod",
	"go.sum",
	"Makefile",
	".github/**",
	".golangci.yml",
	".testcoverage.yml",
	MapFile,
	"tools/affected/**",
	"internal/devtools/affected/**",
}

// Selection is what a change selects: every package, with the reason, or
// the packages listed, which may be none.
type Selection struct {
	// All is set when every package runs.
	All bool
	// Reason says why All is set.
	Reason string
	// Packages are the selected import paths, sorted, when All is unset.
	Packages []string
}

// Everything is the selection of every package, for the reason given.
func Everything(format string, args ...any) Selection {
	return Selection{All: true, Reason: fmt.Sprintf(format, args...)}
}

// Has reports whether the selection runs the package.
func (s Selection) Has(importPath string) bool {
	return s.All || slices.Contains(s.Packages, importPath)
}

// Plan is an import graph and an input map that agree: every package the
// map names is in the graph.
type Plan struct {
	graph       *Graph
	m           *Map
	treeReaders []string
	// readers holds, for each input in the map's order, its packages'
	// import paths.
	readers [][]string
}

// NewPlan pairs a graph with an input map. It fails when the map names a
// directory that holds no package of the graph, which is a package that
// was moved or deleted, or one this operating system does not build.
func NewPlan(g *Graph, m *Map) (*Plan, error) {
	p := &Plan{graph: g, m: m}
	resolve := func(at string, dirs []string) ([]string, error) {
		out := make([]string, 0, len(dirs))
		for _, d := range dirs {
			pkg, ok := g.InDir(d)
			if !ok {
				return nil, fmt.Errorf("%w: %s: %s is not a package of %s", ErrMap, at, d, g.Module)
			}
			out = append(out, pkg.ImportPath)
		}
		return out, nil
	}
	var err error
	if p.treeReaders, err = resolve("treeReaders", m.TreeReaders); err != nil {
		return nil, err
	}
	for i, in := range m.Inputs {
		r, err := resolve(fmt.Sprintf("inputs[%d].packages", i), in.Packages)
		if err != nil {
			return nil, err
		}
		p.readers = append(p.readers, r)
	}
	return p, nil
}

// Graph is the plan's import graph.
func (p *Plan) Graph() *Graph { return p.graph }

// effect is what a change to one path does.
type effect struct {
	// all, when not empty, is why the path runs everything.
	all string
	// sources are the packages built from the path, whose dependents run
	// too.
	sources []string
	// readers are the packages whose tests read the path; their
	// dependents are untouched by it.
	readers []string
}

// effect classifies one changed path. The order is the fail-safe one: a
// run-everything path first, then everything known to depend on the path,
// and only a path nothing is known about falls to the documentation
// patterns, so a documentation pattern never hides a package's own file
// or a mapped input.
func (p *Plan) effect(file string) effect {
	if matches(everything, file) {
		return effect{all: file + " changed, which runs everything"}
	}
	var e effect
	owner, owned := p.graph.Owner(file)
	if owned {
		e.sources = append(e.sources, owner.ImportPath)
	}
	for _, pkg := range p.graph.Embedders(file) {
		e.sources = append(e.sources, pkg.ImportPath)
	}
	mapped := false
	for i, in := range p.m.Inputs {
		if matches(in.Paths, file) {
			mapped = true
			e.readers = append(e.readers, p.readers[i]...)
		}
	}
	if !owned && !mapped && !matches(p.m.Documentation, file) {
		return effect{all: file + " changed, which is in no package and not in " + MapFile}
	}
	return e
}

// Select answers what a change to the given paths selects: the packages
// built from a changed path and their dependents, the packages the map
// says read one, and the tree readers. Paths are slash-separated and
// relative to the module root; a deleted file's path counts as the file
// did. No changed path selects nothing.
func (p *Plan) Select(changed []string) Selection {
	changed = slices.Clone(changed)
	slices.Sort(changed)
	selected := map[string]bool{}
	for _, file := range slices.Compact(changed) {
		e := p.effect(file)
		if e.all != "" {
			return Everything("%s", e.all)
		}
		for _, src := range e.sources {
			for dep := range p.graph.Dependents(src) {
				selected[dep] = true
			}
		}
		for _, r := range e.readers {
			selected[r] = true
		}
	}
	if len(changed) > 0 {
		for _, r := range p.treeReaders {
			selected[r] = true
		}
	}
	s := Selection{Packages: make([]string, 0, len(selected))}
	for pkg := range selected {
		s.Packages = append(s.Packages, pkg)
	}
	slices.Sort(s.Packages)
	return s
}

// Reaches reports whether a change to file alone selects the package.
func (p *Plan) Reaches(file, importPath string) bool {
	if slices.Contains(p.treeReaders, importPath) {
		return true
	}
	e := p.effect(file)
	if e.all != "" || slices.Contains(e.readers, importPath) {
		return true
	}
	for _, src := range e.sources {
		if p.graph.Dependents(src)[importPath] {
			return true
		}
	}
	return false
}
