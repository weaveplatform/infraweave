package graph

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

const module = "example.com/fixture/"

// fixture is the test selection's fixture module, listed once.
var fixture = sync.OnceValues(func() (*Graph, error) {
	root, err := filepath.Abs(filepath.Join("..", "testdata", "module"))
	if err != nil {
		return nil, err
	}
	return Load(context.Background(), Go, root)
})

func load(t *testing.T) *Graph {
	t.Helper()
	g, err := fixture()
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestUnitLoadJoinsEverySystem(t *testing.T) {
	g := load(t)
	if g.Module != "example.com/fixture" {
		t.Errorf("module %q", g.Module)
	}
	os := g.Package(module + "internal/osfile")
	for _, f := range []string{"osfile.go", "osfile_darwin.go", "osfile_fips.go", "osfile_linux.go", "osfile_windows.go"} {
		if !slices.Contains(os.Sources, f) {
			t.Errorf("osfile sources %v lack %s", os.Sources, f)
		}
	}
	web := g.Package(module + "internal/web")
	if !slices.Contains(web.Sources, "static/app.css") || web.Dir != "internal/web" || g.InDir("internal/web") != web {
		t.Errorf("web = %+v", web)
	}
	mid := g.Package(module + "internal/mid")
	if !slices.Equal(mid.Imports, []string{module + "internal/leaf"}) ||
		!slices.Equal(mid.TestImports, []string{module + "internal/fixturetest"}) {
		t.Errorf("mid imports %v, tests %v", mid.Imports, mid.TestImports)
	}
	for name, want := range map[string][4]bool{
		"internal/store":  {true, true, false, false},
		"internal/e2e":    {false, false, true, false},
		"test/acceptance": {false, true, false, true},
		"internal/lonely": {},
	} {
		p := g.Package(module + name)
		if got := [4]bool{p.Unit, p.Acc, p.E2E, p.Features}; got != want {
			t.Errorf("%s kinds %v; want %v", name, got, want)
		}
		if p.Tested() != (want != [4]bool{}) {
			t.Errorf("%s tested %v", name, p.Tested())
		}
	}
	if seal := g.Package(module + "internal/seal"); !slices.Equal(seal.Crypto, []string{"crypto/hmac", "crypto/sha256"}) || mid.Crypto != nil {
		t.Errorf("crypto imports: seal %v, mid %v", seal.Crypto, mid.Crypto)
	}
	if ps := g.Packages(); len(ps) != 27 || ps[0].ImportPath != module+"cmd/infraweave" {
		t.Errorf("%d packages, first %s", len(ps), ps[0].ImportPath)
	}
	if g.Package("fmt") != nil || g.InDir("docs") != nil {
		t.Error("a package outside the module")
	}
}

func TestUnitCryptographicIsCryptoAndXCrypto(t *testing.T) {
	for ip, want := range map[string]bool{
		"crypto": true, "crypto/sha256": true, "crypto/internal/fips140/aes": true,
		"golang.org/x/crypto": true, "golang.org/x/crypto/ssh": true,
		"cryptography": false, "golang.org/x/cryptography": false, "example.com/crypto": false, "hash/crc32": false,
	} {
		if got := Cryptographic(ip); got != want {
			t.Errorf("Cryptographic(%s) = %v", ip, got)
		}
	}
}

func TestUnitOwner(t *testing.T) {
	g := load(t)
	for file, want := range map[string]struct {
		pkg    string
		source bool
	}{
		"internal/leaf/leaf.go":            {"internal/leaf", true},
		"internal/leaf/gone.go":            {"internal/leaf", true},
		"internal/leaf/leaf_test.go":       {"internal/leaf", false},
		"internal/leaf/testdata/input.txt": {"internal/leaf", false},
		"internal/web/static/app.css":      {"internal/web", true},
		"internal/web/static/new.css":      {"internal/web", false},
		"internal/osfile/osfile_fips.go":   {"internal/osfile", true},
		"docs/guide.md":                    {"", false},
		"go.mod":                           {"", false},
	} {
		p, source := g.Owner(file)
		got := ""
		if p != nil {
			got = strings.TrimPrefix(p.ImportPath, module)
		}
		if got != want.pkg || source != want.source {
			t.Errorf("Owner(%s) = %s, %v; want %s, %v", file, got, source, want.pkg, want.source)
		}
	}
	root := &Graph{packages: map[string]*Package{"m": {ImportPath: "m", Dir: ".", Sources: []string{"x.go"}}}, byDir: map[string]string{".": "m"}}
	if p, source := root.Owner("x.go"); p == nil || !source {
		t.Error("a root package does not own its files")
	}
	if p, source := root.Owner("docs/readme.md"); p == nil || source {
		t.Error("a root package does not own the tree below it")
	}
}

func TestUnitLinksAndChain(t *testing.T) {
	g := load(t)
	top := g.Links(module+"internal/top", true, nil)
	if got := Chain(top, module+"internal/base"); !slices.Equal(got, []string{
		module + "internal/top", module + "internal/mid", module + "internal/leaf", module + "internal/base",
	}) {
		t.Errorf("chain %v", got)
	}
	mid := g.Links(module+"internal/mid", true, nil)
	if _, ok := mid[module+"internal/fixturetest"]; !ok {
		t.Error("mid's test binary does not link fixturetest")
	}
	if _, ok := g.Links(module+"internal/mid", false, nil)[module+"internal/fixturetest"]; ok {
		t.Error("mid's own binary links its tests' helper")
	}
	avoid := map[string]bool{module + "test/acceptance/steps/stacks": true, module + "test/acceptance/steps/policies": true}
	runner := g.Links(module+"test/acceptance", true, avoid)
	if _, ok := runner[module+"pkg/sdk"]; ok || runner[module+"test/acceptance/harness"] == "" {
		t.Errorf("the runner past its steps: %v", runner)
	}
	if g.Links("fmt", true, nil) != nil || Chain(top, "fmt") != nil {
		t.Error("links of a package outside the module")
	}
}

func TestUnitLoadFailures(t *testing.T) {
	root, _ := filepath.Abs(filepath.Join("..", "testdata", "module"))
	for name, out := range map[string]string{
		"package error":    `{"ImportPath":"x","Error":{"Err":"no Go files"}}`,
		"dependency error": `{"ImportPath":"x","DepsErrors":[{"Err":"missing"}]}`,
		"not JSON":         `{`,
		"no main module":   `{"ImportPath":"fmt"}`,
		"outside the root": `{"ImportPath":"x","Dir":"` + filepath.ToSlash(filepath.VolumeName(root)) + `relative","Module":{"Path":"x","Main":true}}`,
		"unreadable test":  `{"ImportPath":"x","Dir":"` + filepath.ToSlash(root) + `/missing","Module":{"Path":"x","Main":true},"TestGoFiles":["x_test.go"]}`,
	} {
		run := func(context.Context, string, []string, ...string) ([]byte, error) { return []byte(out), nil }
		if _, err := Load(context.Background(), run, root); !errors.Is(err, ErrList) {
			t.Errorf("%s: %v", name, err)
		}
	}
	failing := func(context.Context, string, []string, ...string) ([]byte, error) { return nil, errors.New("exit 1") }
	if _, err := Load(context.Background(), failing, root); !errors.Is(err, ErrList) {
		t.Errorf("a failed go list: %v", err)
	}
	if _, err := Go(context.Background(), root, nil, "no-such-command"); err == nil || !strings.Contains(err.Error(), "go no-such-command") {
		t.Errorf("a failing go: %v", err)
	}
}
