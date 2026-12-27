package apiusage

import (
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

// Module is the import path every package read belongs under.
const Module = "github.com/weaveplatform/infraweave"

const (
	apiPackage = Module + "/internal/platform/gen/api"
	appPackage = Module + "/internal/app"
)

var errOutside = errors.New("apiusage: outside the module")

// source is one type-checked package. info is nil for a package that does
// not import the generated API, which cannot name its fields.
type source struct {
	files []*ast.File
	info  *types.Info
}

// loader type-checks the module's packages from source, each once.
type loader struct {
	fsys    fs.FS
	ctx     build.Context
	fset    *token.FileSet
	types   map[string]*types.Package
	sources map[string]*source
	err     error // the first package of the module that does not parse
}

func newLoader(fsys fs.FS) *loader {
	l := &loader{
		fsys: fsys, ctx: build.Default, fset: token.NewFileSet(),
		types: map[string]*types.Package{}, sources: map[string]*source{},
	}
	// The files a build selects must not depend on the machine that reads
	// them.
	l.ctx.GOOS, l.ctx.GOARCH, l.ctx.CgoEnabled = "linux", "amd64", false
	l.ctx.BuildTags, l.ctx.ToolTags = nil, nil
	l.ctx.JoinPath = path.Join
	l.ctx.OpenFile = func(name string) (io.ReadCloser, error) { return fsys.Open(name) }
	return l
}

// Import implements types.Importer. go/types gives an import that fails an
// empty package and goes on, which is what a package outside the module
// needs.
func (l *loader) Import(p string) (*types.Package, error) {
	if pkg, ok := l.types[p]; ok {
		return pkg, nil
	}
	dir, ok := strings.CutPrefix(p, Module+"/")
	if !ok {
		return nil, errOutside
	}
	src, err := l.parse(dir)
	if err != nil {
		if l.err == nil {
			l.err = err
		}
		return nil, err
	}
	conf := types.Config{
		Importer: l,
		// A package outside the module is missing, so errors are expected
		// throughout; what they leave untyped is handled where it is used.
		Error:            func(error) {},
		IgnoreFuncBodies: src.info == nil,
	}
	pkg, _ := conf.Check(p, l.fset, src.files, src.info)
	l.types[p], l.sources[p] = pkg, src
	return pkg, nil
}

func (l *loader) parse(dir string) (*source, error) {
	entries, err := fs.ReadDir(l.fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("apiusage: %w", err)
	}
	src := &source{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if ok, err := l.ctx.MatchFile(dir, name); err != nil {
			return nil, fmt.Errorf("apiusage: %s/%s: %w", dir, name, err)
		} else if !ok {
			continue
		}
		file := path.Join(dir, name)
		data, err := fs.ReadFile(l.fsys, file)
		if err != nil {
			return nil, fmt.Errorf("apiusage: %w", err)
		}
		f, err := parser.ParseFile(l.fset, file, data, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("apiusage: %w", err)
		}
		src.files = append(src.files, f)
		for _, im := range f.Imports {
			if p, _ := strconv.Unquote(im.Path.Value); p == apiPackage && src.info == nil {
				src.info = &types.Info{
					Types:      map[ast.Expr]types.TypeAndValue{},
					Uses:       map[*ast.Ident]types.Object{},
					Selections: map[*ast.SelectorExpr]*types.Selection{},
				}
			}
		}
	}
	return src, nil
}
