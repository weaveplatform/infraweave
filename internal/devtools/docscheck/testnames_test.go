package docscheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"unicode"
	"unicode/utf8"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// testKinds are the test kinds: TestUnit needs nothing outside the test
// process, TestAcc only Docker on the runner, and TestE2E the
// infrastructure infraweave-lab provisions or a live service. make test
// selects -run '^TestUnit' and infraweave-lab run ... go-acceptance-packages
// selects -run '^TestAcc'; a TestE2E test runs only where a capability
// profile or a workflow names it. A test named otherwise runs nowhere.
//
// ref: decision 0016
// ref: docs/testing/README.md
var testKinds = []string{"TestUnit", "TestAcc", "TestE2E"}

// testNameProblems parses every _test.go file of the module rooted at fsys
// and names each top-level test whose name is not a test kind followed by an
// upper-case letter, a digit or nothing. That boundary matters because the
// make targets select by prefix: TestAccount would run as acceptance.
// Hidden directories, testdata, the build's outputs (cover, bin), installed
// dependencies (node_modules, vendor) and nested modules (a go.mod below
// the root, such as test/bannedcalls) are not part of the module and are
// skipped; Go's test cache keys the test on every directory it lists.
var notModule = []string{"testdata", "cover", "bin", "node_modules", "vendor"}

// eachTestFile parses every _test.go file of the module rooted at fsys, in
// walk order, and passes each to visit with the file set that positions it.
func eachTestFile(fsys fs.FS, visit func(fset *token.FileSet, f *ast.File)) error {
	fset := token.NewFileSet()
	return fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p == "." {
				return nil
			}
			if strings.HasPrefix(d.Name(), ".") || slices.Contains(notModule, d.Name()) {
				return fs.SkipDir
			}
			if _, err := fs.Stat(fsys, path.Join(p, "go.mod")); err == nil {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, "_test.go") {
			return nil
		}
		src, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(fset, p, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		visit(fset, f)
		return nil
	})
}

func testNameProblems(fsys fs.FS) ([]string, error) {
	var out []string
	err := eachTestFile(fsys, func(fset *token.FileSet, f *ast.File) {
		for _, fn := range topLevelTests(f) {
			if hasKind(fn.Name.Name) {
				continue
			}
			out = append(
				out,
				fset.Position(fn.Pos()).
					String()+
					": "+fn.Name.Name+" is not TestUnit…, TestAcc… or TestE2E…",
			)
		}
	})
	return out, err
}

// topLevelTests are the functions of f that go test runs.
func topLevelTests(f *ast.File) []*ast.FuncDecl {
	var out []*ast.FuncDecl
	for _, decl := range f.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && isTest(fn.Name.Name) {
			out = append(out, fn)
		}
	}
	return out
}

// e2eSkipProblems names each call to Skip, Skipf or SkipNow in the body of
// a TestE2E function, closures included. A skip reports a run that proved
// nothing as passed, so a TestE2E test fails on a missing prerequisite.
func e2eSkipProblems(fsys fs.FS) ([]string, error) {
	var out []string
	err := eachTestFile(fsys, func(fset *token.FileSet, f *ast.File) {
		for _, fn := range topLevelTests(f) {
			if !strings.HasPrefix(fn.Name.Name, "TestE2E") || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if ok && slices.Contains([]string{"Skip", "Skipf", "SkipNow"}, sel.Sel.Name) {
					out = append(out, fset.Position(call.Pos()).String()+": "+
						fn.Name.Name+" calls "+sel.Sel.Name+": a TestE2E test fails on a missing prerequisite")
				}
				return true
			})
		}
	})
	return out, err
}

// isTest reports whether go test runs a top-level function of this name:
// Test followed by nothing or by anything but a lower-case letter. TestMain
// is the package's entry point, not a test.
func isTest(name string) bool {
	rest, ok := strings.CutPrefix(name, "Test")
	if !ok || name == "TestMain" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return rest == "" || !unicode.IsLower(r)
}

func hasKind(name string) bool {
	for _, k := range testKinds {
		rest, ok := strings.CutPrefix(name, k)
		if !ok {
			continue
		}
		r, _ := utf8.DecodeRuneInString(rest)
		if rest == "" || unicode.IsUpper(r) || unicode.IsDigit(r) || r == '_' {
			return true
		}
	}
	return false
}

// TestUnitRepositoryTestNames holds every test of the module to a test
// kind. It reads the whole tree, so it runs in make docs-check alone.
func TestUnitRepositoryTestNames(t *testing.T) {
	got, err := testNameProblems(repofiles.FS(t, "."))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range got {
		t.Error(p)
	}
}

func TestUnitTestNameProblems(t *testing.T) {
	tree := fstest.MapFS{
		"go.mod": {},
		"a/a_test.go": {Data: []byte(`package a

import "testing"

func TestMain(m *testing.M) {}
func TestUnitParse(t *testing.T) {}
func TestAccFeatures(t *testing.T) {}
func TestUnit2(t *testing.T) {}
func TestFoo(t *testing.T) {}
func TestAccount(t *testing.T) {}
func TestE2EFeatures(t *testing.T) {}
func TestE2Example(t *testing.T) {}
func Testify(t *testing.T) {}
func helperTest(t *testing.T) {}

type s struct{}

func (s) TestNotTopLevel(t *testing.T) {}
`)},
		"a/a.go":                {Data: []byte("package a\n\nfunc TestNotATestFile() {}\n")},
		"a/testdata/x_test.go":  {Data: []byte("package x\n\nfunc TestIgnored(t *testing.T) {}\n")},
		".claude/w/x_test.go":   {Data: []byte("package x\n\nfunc TestIgnored(t *testing.T) {}\n")},
		"nested/go.mod":         {},
		"nested/x/x_test.go":    {Data: []byte("package x\n\nfunc TestIgnored(t *testing.T) {}\n")},
		"b/b_test.go":           {Data: []byte("package b\n\nfunc Test(t *testing.T) {}\n")},
		"broken/broken_test.go": {Data: []byte("package broken\n\nfunc {")},
	}
	broken := tree["broken/broken_test.go"]
	delete(tree, "broken/broken_test.go")
	got, err := testNameProblems(tree)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"a/a_test.go:9:1: TestFoo is not TestUnit…, TestAcc… or TestE2E…",
		"a/a_test.go:10:1: TestAccount is not TestUnit…, TestAcc… or TestE2E…",
		"a/a_test.go:12:1: TestE2Example is not TestUnit…, TestAcc… or TestE2E…",
		"b/b_test.go:3:1: Test is not TestUnit…, TestAcc… or TestE2E…",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	tree["broken/broken_test.go"] = broken
	if _, err := testNameProblems(tree); err == nil {
		t.Error("a test file that does not parse must fail")
	}
}

// TestUnitRepositoryE2ETestsNeverSkip holds every TestE2E test of the
// module to failing on a missing prerequisite. It reads the whole tree, so
// it runs in make docs-check alone.
func TestUnitRepositoryE2ETestsNeverSkip(t *testing.T) {
	got, err := e2eSkipProblems(repofiles.FS(t, "."))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range got {
		t.Error(p)
	}
}

func TestUnitE2ESkipProblems(t *testing.T) {
	tree := fstest.MapFS{
		"go.mod": {},
		"a/a_test.go": {Data: []byte(`package a

import "testing"

func TestE2EClean(t *testing.T) {
	t.Run("x", func(t *testing.T) { t.Fatal("missing") })
}

func TestE2EDirect(t *testing.T) {
	t.Skip("no")
}

func TestE2EClosure(t *testing.T) {
	t.Run("x", func(t *testing.T) {
		if true {
			t.Skipf("no %d", 1)
		}
		t.SkipNow()
	})
}

func TestUnitMayName(t *testing.T) {
	t.Skip("not an E2E test")
}
`)},
	}
	got, err := e2eSkipProblems(tree)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"a/a_test.go:10:2: TestE2EDirect calls Skip: a TestE2E test fails on a missing prerequisite",
		"a/a_test.go:16:4: TestE2EClosure calls Skipf: a TestE2E test fails on a missing prerequisite",
		"a/a_test.go:18:3: TestE2EClosure calls SkipNow: a TestE2E test fails on a missing prerequisite",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
