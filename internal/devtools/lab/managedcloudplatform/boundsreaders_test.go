package managedcloudplatform_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"reflect"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// boundsReaders are the fields of capabilityprofile.Bounds that the lab's
// non-test Go reads: through a parameter or receiver of that type, a local
// assigned from a .Bounds field, or a .Bounds.<field> chain. A field read
// nowhere is a bound a hosting environment's file sets and nothing
// enforces.
func boundsReaders(t *testing.T) map[string]bool {
	t.Helper()
	read := map[string]bool{}
	err := repofiles.Walk(t, "internal/devtools/lab", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".go" || strings.HasSuffix(p, "_test.go") {
			return err
		}
		src, err := repofiles.Read(t, p)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok {
				readsIn(fn, read)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return read
}

// readsIn records in read every Bounds field fn reads.
func readsIn(fn *ast.FuncDecl, read map[string]bool) {
	held := map[string]bool{}
	for _, list := range []*ast.FieldList{fn.Recv, fn.Type.Params} {
		if list == nil {
			continue
		}
		for _, field := range list.List {
			if isBoundsType(field.Type) {
				for _, name := range field.Names {
					held[name.Name] = true
				}
			}
		}
	}
	ast.Inspect(fn, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for i, rhs := range n.Rhs {
				if sel, ok := rhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Bounds" && i < len(n.Lhs) {
					if id, ok := n.Lhs[i].(*ast.Ident); ok {
						held[id.Name] = true
					}
				}
			}
		case *ast.SelectorExpr:
			switch x := n.X.(type) {
			case *ast.Ident:
				if held[x.Name] {
					read[n.Sel.Name] = true
				}
			case *ast.SelectorExpr:
				if x.Sel.Name == "Bounds" {
					read[n.Sel.Name] = true
				}
			}
		}
		return true
	})
}

// isBoundsType reports whether e names capabilityprofile.Bounds or a
// pointer to it.
func isBoundsType(e ast.Expr) bool {
	if star, ok := e.(*ast.StarExpr); ok {
		e = star.X
	}
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Bounds" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "capabilityprofile"
}

// Every field of a hosting environment's bounds has a reader in the lab,
// so no bound is parsed and left unenforced.
func TestUnitEveryBoundHasAReader(t *testing.T) {
	read := boundsReaders(t)
	ty := reflect.TypeFor[capabilityprofile.Bounds]()
	for field := range ty.Fields() {
		if name := field.Name; !read[name] {
			t.Errorf("capabilityprofile.Bounds.%s has no reader outside the tests", name)
		}
	}
}

// The detector counts the three forms of a read and nothing else: a field
// of another type with a bound's name is no reader.
func TestUnitABoundReadOnlyThroughAnotherTypeIsNoReader(t *testing.T) {
	const src = `package p

func check(b capabilityprofile.Bounds, d journal.Deployment) {
	_ = b.VCPUs
	_ = d.Parallelism
	m := e.Bounds
	_ = m.TTLMinutes
	_ = x.Bounds.PoolCapacity
}
`
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	read := map[string]bool{}
	readsIn(f.Decls[0].(*ast.FuncDecl), read)
	want := map[string]bool{"VCPUs": true, "TTLMinutes": true, "PoolCapacity": true}
	if !reflect.DeepEqual(read, want) {
		t.Errorf("read %v, want %v", read, want)
	}
}
