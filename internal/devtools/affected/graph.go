package affected

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// ErrGraph is a module whose packages go list cannot describe in full.
var ErrGraph = errors.New("affected: read the import graph")

// listFields are the go list fields the graph is built from.
const listFields = "ImportPath,Dir,ForTest,Name,Module,Imports,TestImports,XTestImports," +
	"EmbedPatterns,TestEmbedPatterns,XTestEmbedPatterns,Error,Incomplete"

// Package is one package of the module.
type Package struct {
	// ImportPath is the name go test knows the package by.
	ImportPath string
	// Dir is the package's directory, slash-separated and relative to the
	// module root, which is ".".
	Dir string
	// Imports are the module's packages this one imports, from its own
	// files, its tests and its external tests.
	Imports []string
	// Embeds is set when the package, or a test of it, embeds files.
	Embeds bool
}

// Graph is the module's packages and which of them import which.
type Graph struct {
	// Module is the module's path.
	Module string

	packages  map[string]*Package
	byDir     map[string]*Package
	importers map[string][]string
	// dependents memoizes Dependents: the repository check asks for the
	// same few packages once for every file of the tree.
	dependents map[string]map[string]bool
}

// listed is one package as go list -json prints it. go list capitalizes
// its keys, which encoding/json matches whatever the case of a tag.
type listed struct {
	ImportPath string `json:"importPath"`
	Dir        string `json:"dir"`
	ForTest    string `json:"forTest"`
	Name       string `json:"name"`
	Module     *struct {
		Path string `json:"path"`
		Dir  string `json:"dir"`
		Main bool   `json:"main"`
	} `json:"module"`
	Imports            []string `json:"imports"`
	TestImports        []string `json:"testImports"`
	XTestImports       []string `json:"xTestImports"`
	EmbedPatterns      []string `json:"embedPatterns"`
	TestEmbedPatterns  []string `json:"testEmbedPatterns"`
	XTestEmbedPatterns []string `json:"xTestEmbedPatterns"`
	Error              *struct {
		Err string `json:"err"`
	} `json:"error"`
	Incomplete bool `json:"incomplete"`
}

// Load reads the import graph of the module rooted at root with
// go list -deps -test ./..., for the operating system and architecture it
// runs on. It fails, rather than answer a partial graph, when go list does
// or when any package it lists has an error.
func Load(ctx context.Context, root string) (*Graph, error) {
	cmd := exec.CommandContext(ctx, "go", "list", "-deps", "-test", "-json="+listFields, "./...")
	cmd.Dir = root
	// A go.work above the module would add packages CI never sees.
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w: go list: %w: %s", ErrGraph, err, strings.TrimSpace(stderr.String()))
	}
	return ParseGraph(bytes.NewReader(out))
}

// ParseGraph builds the graph from the output of
// go list -deps -test -json ./... . Each package's edges come from its
// plain entry, whose Imports, TestImports and XTestImports name every
// package its test binary is built from; the test variants and test
// binaries go list adds repeat them.
func ParseGraph(r io.Reader) (*Graph, error) {
	g := &Graph{
		packages:   map[string]*Package{},
		byDir:      map[string]*Package{},
		importers:  map[string][]string{},
		dependents: map[string]map[string]bool{},
	}
	imports := map[string][]string{}
	dirs := map[string]string{}
	dec := json.NewDecoder(r)
	for {
		var l listed
		if err := dec.Decode(&l); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("%w: decode go list: %w", ErrGraph, err)
		}
		if l.Error != nil {
			return nil, fmt.Errorf("%w: %s: %s", ErrGraph, l.ImportPath, strings.TrimSpace(l.Error.Err))
		}
		if l.Incomplete {
			return nil, fmt.Errorf("%w: %s or a package it imports has an error", ErrGraph, l.ImportPath)
		}
		if l.Module == nil || !l.Module.Main || l.ForTest != "" || strings.Contains(l.ImportPath, " ") {
			continue
		}
		rel, err := filepath.Rel(l.Module.Dir, l.Dir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("%w: %s is in %s, outside the module at %s", ErrGraph, l.ImportPath, l.Dir, l.Module.Dir)
		}
		g.Module = l.Module.Path
		dirs[l.ImportPath] = l.Dir
		imports[l.ImportPath] = slices.Concat(l.Imports, l.TestImports, l.XTestImports)
		g.packages[l.ImportPath] = &Package{
			ImportPath: l.ImportPath,
			Dir:        filepath.ToSlash(rel),
			Embeds:     len(l.EmbedPatterns)+len(l.TestEmbedPatterns)+len(l.XTestEmbedPatterns) > 0,
		}
	}
	// A test binary is listed as <package>.test in the package's own
	// directory; it is no package of its own.
	for p := range g.packages {
		of, isTest := strings.CutSuffix(p, ".test")
		if _, ok := g.packages[of]; isTest && ok && dirs[of] == dirs[p] {
			delete(g.packages, p)
		}
	}
	if len(g.packages) == 0 {
		return nil, fmt.Errorf("%w: go list names no package of the main module", ErrGraph)
	}
	for p, pkg := range g.packages {
		g.byDir[pkg.Dir] = pkg
		for _, imp := range imports[p] {
			if _, ok := g.packages[imp]; ok && imp != p && !slices.Contains(pkg.Imports, imp) {
				pkg.Imports = append(pkg.Imports, imp)
				g.importers[imp] = append(g.importers[imp], p)
			}
		}
		slices.Sort(pkg.Imports)
	}
	return g, nil
}

// Packages are the import paths of the module's packages, sorted.
func (g *Graph) Packages() []string {
	out := make([]string, 0, len(g.packages))
	for p := range g.packages {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// Package answers the package with the given import path.
func (g *Graph) Package(importPath string) (*Package, bool) {
	p, ok := g.packages[importPath]
	return p, ok
}

// InDir answers the package whose directory is dir, relative to the module
// root.
func (g *Graph) InDir(dir string) (*Package, bool) {
	p, ok := g.byDir[dir]
	return p, ok
}

// Owner answers the package a file belongs to: the one in the nearest
// directory at or above the file that holds a package. A file under
// testdata, or in any other directory without Go files, belongs to the
// package above it. file is slash-separated and relative to the module
// root.
func (g *Graph) Owner(file string) (*Package, bool) {
	for dir := path.Dir(file); ; dir = path.Dir(dir) {
		if p, ok := g.byDir[dir]; ok {
			return p, true
		}
		if dir == "." || dir == "/" {
			return nil, false
		}
	}
}

// Embedders are the packages that embed files and have file beneath their
// directory, the file's owner aside. An embed pattern reaches into the
// directories of the packages below it, and a deleted file is in no
// pattern's expansion any more, so every embedding package above a file
// counts as reading it.
func (g *Graph) Embedders(file string) []*Package {
	var out []*Package
	owner, _ := g.Owner(file)
	for _, p := range g.packages {
		if p.Embeds && p != owner && (p.Dir == "." || strings.HasPrefix(file, p.Dir+"/")) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b *Package) int { return strings.Compare(a.ImportPath, b.ImportPath) })
	return out
}

// Dependents are the package itself and every package that imports it,
// directly or through others, test imports included at every step. That
// is more than the packages whose test binaries link it: a package
// reached only through another's test import is counted too.
func (g *Graph) Dependents(importPath string) map[string]bool {
	if seen, ok := g.dependents[importPath]; ok {
		return seen
	}
	seen := map[string]bool{importPath: true}
	for queue := []string{importPath}; len(queue) > 0; queue = queue[1:] {
		for _, p := range g.importers[queue[0]] {
			if !seen[p] {
				seen[p] = true
				queue = append(queue, p)
			}
		}
	}
	g.dependents[importPath] = seen
	return seen
}
