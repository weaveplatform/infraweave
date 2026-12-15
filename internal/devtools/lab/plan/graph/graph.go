package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// GOOS are the systems whose build graphs are joined: the unit tests run on
// all three, so a file built on any of them counts as its package's.
var GOOS = []string{"linux", "darwin", "windows"}

// Fields are the go list fields Load decodes.
const Fields = "ImportPath,Name,Dir,ForTest,Module,Error,DepsErrors," +
	"GoFiles,CgoFiles,IgnoredGoFiles,CFiles,CXXFiles,HFiles,SFiles,SysoFiles,FFiles,MFiles,SwigFiles,SwigCXXFiles,EmbedFiles," +
	"TestGoFiles,XTestGoFiles,TestEmbedFiles,XTestEmbedFiles,Imports,TestImports,XTestImports"

// ErrList is returned when go list fails or a package it lists has an
// error: a graph with a hole could select less than the change affects.
var ErrList = errors.New("go list")

// Runner runs go with args in dir under the extra environment env and
// returns its standard output.
type Runner func(ctx context.Context, dir string, env []string, args ...string) ([]byte, error)

// Package is one package of the main module, joined over GOOS.
type Package struct {
	ImportPath string
	// Dir is the package directory relative to the module root,
	// slash-separated.
	Dir string
	// Sources are the files, relative to Dir, whose change changes what the
	// package compiles to: Go files outside tests, including those every
	// system's build constraints exclude, other compiled files and embeds.
	Sources []string
	// Imports are the module packages the package's own code imports.
	Imports []string
	// TestImports are the module packages its in-package and external
	// tests import, beside Imports.
	TestImports []string
	// Crypto are the cryptographic packages, crypto, crypto/... ,
	// golang.org/x/crypto and golang.org/x/crypto/..., that its own code
	// or its tests import directly.
	Crypto []string
	// Unit, Acc and E2E report whether the tests declare a TestUnit, a
	// TestAcc other than TestAccFeatures, or a TestE2E function.
	Unit, Acc, E2E bool
	// Features reports whether the tests declare TestAccFeatures.
	Features bool
}

// Tested reports whether the package has a test binary worth selecting.
func (p *Package) Tested() bool { return p.Unit || p.Acc || p.E2E || p.Features }

// Graph is the main module's packages and their imports.
type Graph struct {
	Module   string
	packages map[string]*Package
	byDir    map[string]string
}

// listed is one object of go list -json.
type listed struct {
	ImportPath string
	Name       string
	Dir        string
	ForTest    string
	Module     *struct {
		Path string
		Main bool
	}
	Error      *struct{ Err string }
	DepsErrors []struct{ Err string }

	GoFiles, CgoFiles, IgnoredGoFiles, CFiles, CXXFiles, HFiles, SFiles, SysoFiles []string
	FFiles, MFiles, SwigFiles, SwigCXXFiles, EmbedFiles                            []string
	TestGoFiles, XTestGoFiles, TestEmbedFiles, XTestEmbedFiles                     []string
	Imports, TestImports, XTestImports                                             []string
}

// Load lists the module at root once per GOOS with go list -deps -test and
// joins the graphs. A failed run, or any listed package with an error,
// returns ErrList.
func Load(ctx context.Context, run Runner, root string) (*Graph, error) {
	g := &Graph{packages: map[string]*Package{}, byDir: map[string]string{}}
	tests := map[string][]string{}
	for _, goos := range GOOS {
		out, err := run(ctx, root, []string{"GOOS=" + goos, "GOWORK=off"}, "list", "-e", "-deps", "-test", "-json="+Fields, "./...")
		if err != nil {
			return nil, fmt.Errorf("%w (GOOS=%s): %w", ErrList, goos, err)
		}
		if err := g.add(root, goos, out, tests); err != nil {
			return nil, err
		}
	}
	if g.Module == "" {
		return nil, fmt.Errorf("%w: no package of the main module", ErrList)
	}
	for ip, p := range g.packages {
		p.Imports = g.inModule(p.Imports, ip)
		p.TestImports = g.inModule(p.TestImports, ip)
		slices.Sort(p.Crypto)
		p.Crypto = slices.Compact(p.Crypto)
		if err := p.scan(root, tests[ip]); err != nil {
			return nil, err
		}
	}
	return g, nil
}

func (g *Graph) add(root, goos string, out []byte, tests map[string][]string) error {
	dec := json.NewDecoder(bytes.NewReader(out))
	var all []listed
	for {
		var l listed
		//nolint:musttag // go list names its fields as its Go struct does, which encoding/json matches untagged
		if err := dec.Decode(&l); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return fmt.Errorf("%w (GOOS=%s): decode: %w", ErrList, goos, err)
		}
		if l.Error != nil {
			return fmt.Errorf("%w (GOOS=%s): %s: %s", ErrList, goos, l.ImportPath, l.Error.Err)
		}
		if len(l.DepsErrors) > 0 {
			return fmt.Errorf("%w (GOOS=%s): %s: %s", ErrList, goos, l.ImportPath, l.DepsErrors[0].Err)
		}
		all = append(all, l)
	}
	listedPaths := map[string]bool{}
	for _, l := range all {
		listedPaths[l.ImportPath] = true
	}
	for _, l := range all {
		testMain := l.Name == "main" && listedPaths[strings.TrimSuffix(l.ImportPath, ".test")] && strings.HasSuffix(l.ImportPath, ".test")
		if l.Module == nil || !l.Module.Main || l.ForTest != "" || strings.Contains(l.ImportPath, " [") || testMain {
			continue
		}
		g.Module = l.Module.Path
		rel, err := filepath.Rel(root, l.Dir)
		if err != nil {
			return fmt.Errorf("%w: %s lies outside %s", ErrList, l.Dir, root)
		}
		p := g.packages[l.ImportPath]
		if p == nil {
			p = &Package{ImportPath: l.ImportPath, Dir: filepath.ToSlash(rel)}
			g.packages[l.ImportPath] = p
			g.byDir[p.Dir] = l.ImportPath
		}
		var testFiles []string
		for _, f := range l.IgnoredGoFiles {
			if strings.HasSuffix(f, "_test.go") {
				testFiles = append(testFiles, f)
			} else {
				p.Sources = append(p.Sources, f)
			}
		}
		for _, files := range [][]string{
			l.GoFiles, l.CgoFiles, l.CFiles, l.CXXFiles, l.HFiles, l.SFiles, l.SysoFiles,
			l.FFiles, l.MFiles, l.SwigFiles, l.SwigCXXFiles, l.EmbedFiles,
		} {
			p.Sources = append(p.Sources, files...)
		}
		p.Imports = append(p.Imports, l.Imports...)
		p.TestImports = append(p.TestImports, l.TestImports...)
		p.TestImports = append(p.TestImports, l.XTestImports...)
		for _, imports := range [][]string{l.Imports, l.TestImports, l.XTestImports} {
			p.Crypto = append(p.Crypto, slices.DeleteFunc(slices.Clone(imports), func(ip string) bool { return !Cryptographic(ip) })...)
		}
		tests[l.ImportPath] = append(tests[l.ImportPath], l.TestGoFiles...)
		tests[l.ImportPath] = append(tests[l.ImportPath], l.XTestGoFiles...)
		tests[l.ImportPath] = append(tests[l.ImportPath], testFiles...)
		slices.Sort(p.Sources)
		p.Sources = slices.Compact(p.Sources)
	}
	return nil
}

// Cryptographic reports whether importPath is crypto, a package below it,
// golang.org/x/crypto or a package below that: the packages the certified
// FIPS 140-3 module governs or that implement algorithms it may refuse.
func Cryptographic(importPath string) bool {
	for _, root := range []string{"crypto", "golang.org/x/crypto"} {
		if importPath == root || strings.HasPrefix(importPath, root+"/") {
			return true
		}
	}
	return false
}

// inModule keeps the module packages of imports other than self, sorted
// and distinct.
func (g *Graph) inModule(imports []string, self string) []string {
	var out []string
	for _, ip := range imports {
		if _, ok := g.packages[ip]; ok && ip != self {
			out = append(out, ip)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// testFunc matches the name of a test function;
// TestUnitRepositoryTestNames holds every one to the TestUnit, TestAcc and
// TestE2E prefixes.
var testFunc = regexp.MustCompile(`^Test(Unit|Acc|E2E)\w*$`)

// scan parses the test files and reads only their top-level functions: a
// test file that quotes Go source, as a checker's fixture does, would
// otherwise declare the tests its strings contain.
func (p *Package) scan(root string, files []string) error {
	slices.Sort(files)
	fset := token.NewFileSet()
	for _, f := range slices.Compact(files) {
		name := path.Join(p.Dir, f)
		file, err := parser.ParseFile(fset, filepath.Join(root, filepath.FromSlash(name)), nil, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("%w: parse %s: %w", ErrList, name, err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			m := testFunc.FindStringSubmatch(fn.Name.Name)
			switch {
			case m == nil:
			case m[0] == "TestAccFeatures":
				p.Features = true
			case m[1] == "Unit":
				p.Unit = true
			case m[1] == "Acc":
				p.Acc = true
			default:
				p.E2E = true
			}
		}
	}
	return nil
}

// Package returns the module package importPath, or nil.
func (g *Graph) Package(importPath string) *Package { return g.packages[importPath] }

// Packages are every module package, ordered by import path.
func (g *Graph) Packages() []*Package {
	out := make([]*Package, 0, len(g.packages))
	for _, p := range g.packages {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b *Package) int { return strings.Compare(a.ImportPath, b.ImportPath) })
	return out
}

// Owner returns the package a repository path belongs to, and whether the
// path is one of its Sources. A path belongs to the package of its
// directory, or else of the nearest directory above it that holds one; a
// path under no package belongs to none. A Go file that is not a test and
// is listed nowhere, as a deleted one is, counts as a source.
func (g *Graph) Owner(file string) (*Package, bool) {
	for dir := path.Dir(file); ; dir = path.Dir(dir) {
		if ip, ok := g.byDir[dir]; ok {
			p := g.packages[ip]
			rel := strings.TrimPrefix(file, dir+"/")
			if dir == "." {
				rel = file
			}
			goSource := path.Dir(file) == dir && strings.HasSuffix(file, ".go") && !strings.HasSuffix(file, "_test.go")
			return p, goSource || slices.Contains(p.Sources, rel)
		}
		if dir == "." {
			return nil, false
		}
	}
}

// InDir returns the package in dir, relative to the module root, or nil.
func (g *Graph) InDir(dir string) *Package { return g.packages[g.byDir[dir]] }

// Links returns every module package a binary of from links, each mapped
// to the package that imports it on a shortest path from from, which maps
// to "". With tests, from's test files' imports count too: the closure of
// its test binary. A package in avoid is neither entered nor returned.
func (g *Graph) Links(from string, tests bool, avoid map[string]bool) map[string]string {
	p := g.packages[from]
	if p == nil {
		return nil
	}
	seen := map[string]string{from: ""}
	queue := []string{from}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		next := g.packages[cur].Imports
		if cur == from && tests {
			next = append(slices.Clone(next), p.TestImports...)
		}
		for _, ip := range next {
			if _, ok := seen[ip]; !ok && !avoid[ip] {
				seen[ip] = cur
				queue = append(queue, ip)
			}
		}
	}
	return seen
}

// Chain is the import path from the root of links to to, the root first,
// or nil when links does not reach to.
func Chain(links map[string]string, to string) []string {
	if _, ok := links[to]; !ok {
		return nil
	}
	out := []string{to}
	for cur := links[to]; cur != ""; cur = links[cur] {
		out = append(out, cur)
	}
	slices.Reverse(out)
	return out
}

// Go runs the go command found on PATH.
func Go(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
