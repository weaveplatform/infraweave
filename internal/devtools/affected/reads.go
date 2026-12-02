package affected

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// maxDepth bounds how many names one path expression is followed
// through, so that two names defined by each other end.
const maxDepth = 8

// acceptancePrefix starts the name of every acceptance test. The unit
// run, go test -run '^TestUnit', never runs one, and acceptance tests are
// not selected by change, so what only they read is no input of the
// selection.
const acceptancePrefix = "TestAcc"

// Read is a path that a test file names and that exists in the
// repository: a file, a directory's whole tree or a glob.
type Read struct {
	// Package is the import path of the test file's package.
	Package string
	// File is the test file, relative to the module root, and Line where
	// in it the path is named.
	File string
	Line int
	// Pattern matches the files named, as the input map's patterns do.
	Pattern string
}

// Reads answers the paths that the test files of the graph's packages
// name, as far as reading them tells, for the module at root. It reads
// every string a test file spells out: a literal, literals joined with +
// or with path.Join or filepath.Join, and a constant or variable of the
// module that is one of those, where it is defined once. A string whose
// start is known and whose end is not counts as its directory. Each is
// taken as a path relative to the test's directory and kept when it names
// something in the repository, so a string that only happens to spell an
// existing path is answered too.
//
// The body of a TestAcc function is left out; what it shares with unit
// tests, a helper or a package-level name, is read.
//
// It does not see a path that is computed, read from the environment or
// built in a file that is not a test, nor a file reached without naming
// it, as a subprocess does.
func Reads(g *Graph, root string) ([]Read, error) {
	s := &scanner{
		graph: g, root: root, fset: token.NewFileSet(),
		files: map[string]*parsed{}, packages: map[string]map[string]*decl{},
	}
	for _, importPath := range g.Packages() {
		pkg, _ := g.Package(importPath)
		names, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(pkg.Dir), "*_test.go"))
		if err != nil {
			return nil, fmt.Errorf("affected: list the tests of %s: %w", pkg.Dir, err)
		}
		for _, name := range names {
			if err := s.file(pkg, name); err != nil {
				return nil, err
			}
		}
	}
	return s.reads, nil
}

type scanner struct {
	graph *Graph
	root  string
	fset  *token.FileSet
	// files holds each file as it parsed, so that a definition is the
	// same node wherever it is met.
	files map[string]*parsed
	// packages holds, by directory, each package-level constant and
	// variable with a value; a name defined more than once is nil.
	packages map[string]map[string]*decl
	reads    []Read
}

// decl is a value and the file that gives its names their meaning.
type decl struct {
	value ast.Expr
	in    *source
}

// source is one file's meaning for names: its directory relative to the
// module root and what it imports, by the name it uses for each.
type source struct {
	dir     string
	imports map[string]string
}

// parsed is one file, or why it does not parse.
type parsed struct {
	file *ast.File
	src  *source
	err  error
}

// scope is where a path expression is read: a file and, inside a
// function, the function's names.
type scope struct {
	in *source
	// locals are the function's names that are defined once and never
	// assigned again; shadowed are its other names, which hide the
	// package's.
	locals   map[string]ast.Expr
	shadowed map[string]bool
}

func (s *scanner) parse(file, dir string) (*ast.File, *source, error) {
	if p, ok := s.files[file]; ok {
		return p.file, p.src, p.err
	}
	f, err := parser.ParseFile(s.fset, file, nil, parser.SkipObjectResolution)
	if err != nil {
		err = fmt.Errorf("affected: parse %s: %w", file, err)
		s.files[file] = &parsed{err: err}
		return nil, nil, err
	}
	src := &source{dir: dir, imports: map[string]string{}}
	s.files[file] = &parsed{file: f, src: src}
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		name := path.Base(p)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		src.imports[name] = p
	}
	return f, src, nil
}

// packageDecls indexes the package-level constants and variables of the
// Go files in dir.
func (s *scanner) packageDecls(dir string) map[string]*decl {
	if decls, ok := s.packages[dir]; ok {
		return decls
	}
	decls := map[string]*decl{}
	s.packages[dir] = decls
	names, _ := filepath.Glob(filepath.Join(s.root, filepath.FromSlash(dir), "*.go"))
	for _, name := range names {
		f, src, err := s.parse(name, dir)
		if err != nil {
			// A file that does not parse defines nothing that is known.
			continue
		}
		for _, d := range f.Decls {
			gen, ok := d.(*ast.GenDecl)
			if !ok || gen.Tok == token.IMPORT {
				continue
			}
			for _, spec := range gen.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Names) != len(vs.Values) {
					continue
				}
				for i, n := range vs.Names {
					if _, dup := decls[n.Name]; dup {
						decls[n.Name] = nil
						continue
					}
					decls[n.Name] = &decl{value: vs.Values[i], in: src}
				}
			}
		}
	}
	return decls
}

// file collects the reads of one test file.
func (s *scanner) file(pkg *Package, name string) error {
	f, src, err := s.parse(name, pkg.Dir)
	if err != nil {
		return err
	}
	rel := path.Join(pkg.Dir, filepath.Base(name))
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}
			s.walk(pkg, rel, scope{in: src}, d)
		case *ast.FuncDecl:
			if d.Body != nil && (d.Recv != nil || !strings.HasPrefix(d.Name.Name, acceptancePrefix)) {
				s.walk(pkg, rel, functionScope(src, d), d.Body)
			}
		}
	}
	return nil
}

// functionScope reads which names a function defines.
func functionScope(src *source, fn *ast.FuncDecl) scope {
	declared := map[string]int{}
	values := map[string]ast.Expr{}
	assigned := map[string]bool{}
	fields := func(lists ...*ast.FieldList) {
		for _, l := range lists {
			if l == nil {
				continue
			}
			for _, f := range l.List {
				for _, n := range f.Names {
					declared[n.Name]++
				}
			}
		}
	}
	define := func(lhs []ast.Expr, rhs []ast.Expr) {
		for i, e := range lhs {
			if id, ok := e.(*ast.Ident); ok {
				declared[id.Name]++
				if len(lhs) == len(rhs) {
					values[id.Name] = rhs[i]
				}
			}
		}
	}
	fields(fn.Recv, fn.Type.Params, fn.Type.Results)
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			fields(n.Type.Params, n.Type.Results)
		case *ast.AssignStmt:
			if n.Tok == token.DEFINE {
				define(n.Lhs, n.Rhs)
				break
			}
			for _, e := range n.Lhs {
				if id, ok := e.(*ast.Ident); ok {
					assigned[id.Name] = true
				}
			}
		case *ast.IncDecStmt:
			if id, ok := n.X.(*ast.Ident); ok {
				assigned[id.Name] = true
			}
		case *ast.RangeStmt:
			if n.Tok == token.DEFINE {
				define([]ast.Expr{n.Key, n.Value}, nil)
			}
		case *ast.ValueSpec:
			lhs := make([]ast.Expr, len(n.Names))
			for i, id := range n.Names {
				lhs[i] = id
			}
			define(lhs, n.Values)
		case *ast.UnaryExpr:
			// A name whose address is taken can be written through it.
			if id, ok := n.X.(*ast.Ident); ok && n.Op == token.AND {
				assigned[id.Name] = true
			}
		}
		return true
	})
	sc := scope{in: src, locals: map[string]ast.Expr{}, shadowed: map[string]bool{}}
	for name, n := range declared {
		if v, ok := values[name]; ok && n == 1 && !assigned[name] {
			sc.locals[name] = v
		} else {
			sc.shadowed[name] = true
		}
	}
	return sc
}

// defines reports whether the scope resolves name to exactly value, which
// makes the definition a step towards a path rather than a path in use.
func (s *scanner) defines(sc scope, name string, value ast.Expr) bool {
	if sc.locals != nil {
		return sc.locals[name] == value
	}
	d := s.packageDecls(sc.in.dir)[name]
	return d != nil && d.value == value
}

// walk records every path expression under n that is in use. The value
// that defines a name is skipped when the name resolves to it: the
// places the name is used are read instead, with whatever they add.
func (s *scanner) walk(pkg *Package, file string, sc scope, n ast.Node) {
	values := func(names []*ast.Ident, exprs []ast.Expr) {
		for i, e := range exprs {
			if len(names) == len(exprs) && names[i] != nil && s.defines(sc, names[i].Name, e) {
				// Read at the depth a use of the name reads the value
				// at, so the value is skipped only when a use reads it.
				if _, _, ok := s.eval(e, sc, 1); ok {
					continue
				}
			}
			s.walk(pkg, file, sc, e)
		}
	}
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ValueSpec:
			values(n.Names, n.Values)
			return false
		case *ast.AssignStmt:
			names := make([]*ast.Ident, len(n.Lhs))
			for i, e := range n.Lhs {
				if id, ok := e.(*ast.Ident); ok {
					names[i] = id
					continue
				}
				s.walk(pkg, file, sc, e)
			}
			if n.Tok != token.DEFINE {
				names = nil
			}
			values(names, n.Rhs)
			return false
		case *ast.KeyValueExpr:
			if _, ok := n.Key.(*ast.Ident); !ok {
				s.walk(pkg, file, sc, n.Key)
			}
			s.walk(pkg, file, sc, n.Value)
			return false
		case *ast.Field:
			// A struct tag is no path.
			return false
		case ast.Expr:
			if str, complete, ok := s.eval(n, sc, 0); ok {
				s.record(pkg, file, n, str, complete)
				return false
			}
			if sel, ok := n.(*ast.SelectorExpr); ok {
				s.walk(pkg, file, sc, sel.X)
				return false
			}
		}
		return true
	})
}

// eval reads a string expression. complete is unset when only the start
// of the string is known.
func (s *scanner) eval(e ast.Expr, sc scope, depth int) (str string, complete, ok bool) {
	if depth > maxDepth {
		return "", false, false
	}
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false, false
		}
		str, err := strconv.Unquote(e.Value)
		return str, true, err == nil
	case *ast.ParenExpr:
		return s.eval(e.X, sc, depth)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false, false
		}
		left, complete, ok := s.eval(e.X, sc, depth)
		if !ok || !complete {
			return left, false, ok
		}
		right, complete, ok := s.eval(e.Y, sc, depth)
		if !ok {
			return left, false, true
		}
		return left + right, complete, true
	case *ast.CallExpr:
		return s.evalCall(e, sc, depth)
	case *ast.Ident:
		if v, ok := sc.locals[e.Name]; ok {
			return s.eval(v, sc, depth+1)
		}
		if sc.shadowed[e.Name] {
			return "", false, false
		}
		return s.evalDecl(s.packageDecls(sc.in.dir)[e.Name], depth)
	case *ast.SelectorExpr:
		x, isName := e.X.(*ast.Ident)
		if !isName || sc.shadowed[x.Name] || sc.locals[x.Name] != nil {
			return "", false, false
		}
		pkg, ok := s.graph.Package(sc.in.imports[x.Name])
		if !ok {
			return "", false, false
		}
		return s.evalDecl(s.packageDecls(pkg.Dir)[e.Sel.Name], depth)
	}
	return "", false, false
}

func (s *scanner) evalDecl(d *decl, depth int) (string, bool, bool) {
	if d == nil {
		return "", false, false
	}
	return s.eval(d.value, scope{in: d.in}, depth+1)
}

// evalCall reads path.Join and filepath.Join, whose known leading
// elements are the start of the path, and the calls that hand a path back
// in another spelling.
func (s *scanner) evalCall(call *ast.CallExpr, sc scope, depth int) (string, bool, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || len(call.Args) == 0 {
		return "", false, false
	}
	x, ok := sel.X.(*ast.Ident)
	if !ok || sc.shadowed[x.Name] || (sc.in.imports[x.Name] != "path" && sc.in.imports[x.Name] != "path/filepath") {
		return "", false, false
	}
	switch sel.Sel.Name {
	case "Clean", "FromSlash", "ToSlash":
		return s.eval(call.Args[0], sc, depth)
	case "Join":
	default:
		return "", false, false
	}
	var parts []string
	for i, arg := range call.Args {
		part, complete, ok := s.eval(arg, sc, depth)
		if !ok {
			if i == 0 {
				return "", false, false
			}
			return strings.Join(parts, "/") + "/", false, true
		}
		parts = append(parts, part)
		if !complete {
			return strings.Join(parts, "/"), false, true
		}
	}
	return strings.Join(parts, "/"), true, true
}

// record keeps the string as a read when it names something in the
// repository.
func (s *scanner) record(pkg *Package, file string, at ast.Node, str string, complete bool) {
	str = strings.ReplaceAll(str, `\`, "/")
	if !complete {
		// Only the directory of an unfinished path is certain.
		i := strings.LastIndex(str, "/")
		if i < 0 {
			return
		}
		str = str[:i+1]
	}
	if str == "" || strings.HasPrefix(str, "/") || strings.ContainsAny(str, "\x00\n") {
		return
	}
	joined := path.Join(pkg.Dir, str)
	if joined == ".." || strings.HasPrefix(joined, "../") {
		return
	}
	segments := strings.Split(joined, "/")
	fixed := len(segments)
	for i, seg := range segments {
		if strings.ContainsAny(seg, "*?[{") {
			fixed = i
			break
		}
	}
	info, err := os.Stat(filepath.Join(s.root, filepath.FromSlash(path.Join(segments[:fixed]...))))
	if err != nil {
		return
	}
	pattern := joined
	switch {
	case fixed < len(segments):
		if !info.IsDir() || !doublestar.ValidatePattern(pattern) {
			return
		}
		if !complete {
			pattern += "/**"
		}
	case joined == ".":
		pattern = "**"
	case info.IsDir():
		pattern += "/**"
	case !complete:
		// A path continued beneath a file names nothing.
		return
	}
	s.reads = append(s.reads, Read{
		Package: pkg.ImportPath,
		File:    file,
		Line:    s.fset.Position(at.Pos()).Line,
		Pattern: pattern,
	})
}

// Unmapped is a read the plan does not cover: a change to one of the
// files it names would not select the package that reads it.
type Unmapped struct {
	Read
	// Files are the files the read names whose change leaves the
	// package unselected.
	Files []string
}

// Unmapped answers the reads the plan does not cover, given the
// repository's files, slash-separated and relative to the module root. A
// file is covered when it belongs to the reading package, or when a
// change to it alone selects that package: through the import graph, the
// input map, or because it runs everything.
func (p *Plan) Unmapped(reads []Read, files []string) []Unmapped {
	var out []Unmapped
	for _, r := range reads {
		u := Unmapped{Read: r}
		prefix, tree := strings.CutSuffix(r.Pattern, "**")
		tree = tree && !strings.ContainsAny(prefix, "*?[{")
		for _, f := range files {
			if tree {
				if !strings.HasPrefix(f, prefix) {
					continue
				}
			} else if ok, _ := doublestar.Match(r.Pattern, f); !ok {
				continue
			}
			if owner, ok := p.graph.Owner(f); ok && owner.ImportPath == r.Package {
				continue
			}
			if !p.Reaches(f, r.Package) {
				u.Files = append(u.Files, f)
			}
		}
		if len(u.Files) > 0 {
			slices.Sort(u.Files)
			out = append(out, u)
		}
	}
	return out
}
