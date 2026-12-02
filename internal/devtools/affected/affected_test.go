package affected

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fixture is a module of ten packages, a chart, a script and documents,
// with its own input map.
var fixture = filepath.Join("testdata", "module")

// module is the fixture module's path.
const module = "example.test/fixture"

var (
	fixtureOnce  sync.Once
	fixtureGraph *Graph
	errFixture   error
)

// graph is the fixture module's import graph, loaded once for every test.
func graph(t *testing.T) *Graph {
	t.Helper()
	fixtureOnce.Do(func() { fixtureGraph, errFixture = Load(t.Context(), fixture) })
	if errFixture != nil {
		t.Fatal(errFixture)
	}
	return fixtureGraph
}

// plan pairs the fixture's graph with a map: the fixture's own when the
// YAML is empty.
func plan(t *testing.T, yml string) *Plan {
	t.Helper()
	m, err := ReadMap(filepath.Join(fixture, MapFile))
	if yml != "" {
		m, err = ParseMap([]byte(yml))
	}
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewPlan(graph(t), m)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// in prefixes each directory with the fixture module's path.
func in(dirs ...string) []string {
	out := make([]string, len(dirs))
	for i, d := range dirs {
		out[i] = module + "/" + d
	}
	return out
}

func TestUnitGraph(t *testing.T) {
	g := graph(t)
	if g.Module != module {
		t.Errorf("module = %q", g.Module)
	}
	want := in("app", "assets", "assets/nested", "cmd/tool", "core", "helper", "leaf", "mid", "reader", "xt")
	if got := g.Packages(); !slices.Equal(got, want) {
		t.Errorf("packages = %q, want %q", got, want)
	}
	for dir, imports := range map[string][]string{
		"core":     {},
		"app":      in("mid"),
		"cmd/tool": in("app"),
		// A package's imports include its tests' and its external tests'.
		"xt":     in("helper"),
		"reader": in("helper", "xt"),
	} {
		p, ok := g.InDir(dir)
		if !ok {
			t.Fatalf("no package in %s", dir)
		}
		if q, ok := g.Package(p.ImportPath); !ok || q != p || p.Dir != dir {
			t.Errorf("%s: by import path %v %v, dir %q", dir, q, ok, p.Dir)
		}
		if !slices.Equal(p.Imports, imports) && len(p.Imports)+len(imports) > 0 {
			t.Errorf("%s imports %q, want %q", dir, p.Imports, imports)
		}
		if p.Embeds {
			t.Errorf("%s embeds", dir)
		}
	}
	if p, _ := g.InDir("assets"); !p.Embeds {
		t.Error("assets does not embed")
	}
	if _, ok := g.InDir("docs"); ok {
		t.Error("docs is a package")
	}
	if _, ok := g.Package(module + "/reader.test"); ok {
		t.Error("a test binary is a package")
	}

	for file, dir := range map[string]string{
		"leaf/leaf.go":                "leaf",
		"leaf/leaf_test.go":           "leaf",
		"core/testdata/sample.json":   "core",
		"core/testdata/deep/x/y.json": "core",
		"assets/files/a.txt":          "assets",
		"assets/nested/data.txt":      "assets/nested",
		"cmd/tool/main.go":            "cmd/tool",
		"cmd/README.md":               "",
		"go.mod":                      "",
		"scripts/run.sh":              "",
		"":                            "",
	} {
		got := ""
		if p, ok := g.Owner(file); ok {
			got = p.Dir
		}
		if got != dir {
			t.Errorf("owner of %q = %q, want %q", file, got, dir)
		}
	}

	embedders := func(file string) []string {
		found := g.Embedders(file)
		out := make([]string, 0, len(found))
		for _, p := range found {
			out = append(out, p.Dir)
		}
		return out
	}
	if got := embedders("assets/nested/data.txt"); !slices.Equal(got, []string{"assets"}) {
		t.Errorf("embedders above a nested package = %q", got)
	}
	if got := embedders("assets/files/a.txt"); len(got) != 0 {
		t.Errorf("embedders of the owner's own file = %q", got)
	}
	if got := embedders("leaf/leaf.go"); len(got) != 0 {
		t.Errorf("embedders of leaf = %q", got)
	}

	dependents := func(dir string) []string {
		found := g.Dependents(module + "/" + dir)
		out := make([]string, 0, len(found))
		for p := range found {
			out = append(out, p)
		}
		slices.Sort(out)
		return out
	}
	for dir, want := range map[string][]string{
		"core":   in("app", "cmd/tool", "core", "leaf", "mid"),
		"leaf":   in("leaf"),
		"helper": in("helper", "reader", "xt"),
		// reader imports xt in a test, so it follows xt.
		"xt": in("reader", "xt"),
	} {
		if got := dependents(dir); !slices.Equal(got, want) {
			t.Errorf("dependents of %s = %q, want %q", dir, got, want)
		}
		if again := dependents(dir); !slices.Equal(again, want) {
			t.Errorf("dependents of %s, asked again = %q", dir, again)
		}
	}
}

func TestUnitParseGraph(t *testing.T) {
	const root = `{"ImportPath":"m","Dir":"/m","Name":"m","Module":{"Path":"m","Dir":"/m","Main":true},"Imports":["m/a","fmt","m"]}
{"ImportPath":"m/a","Dir":"/m/a","Name":"a","Module":{"Path":"m","Dir":"/m","Main":true},"TestImports":["m/b"],"XTestImports":["m/b"]}
{"ImportPath":"m/b","Dir":"/m/b","Name":"b","Module":{"Path":"m","Dir":"/m","Main":true},"XTestEmbedPatterns":["x"]}
{"ImportPath":"m/a.test","Dir":"/m/a","Name":"main","Module":{"Path":"m","Dir":"/m","Main":true},"Imports":["m/a [m/a.test]"]}
{"ImportPath":"m/a [m/a.test]","Dir":"/m/a","ForTest":"m/a","Name":"a","Module":{"Path":"m","Dir":"/m","Main":true}}
{"ImportPath":"m/c.test","Dir":"/m/c.test","Name":"c","Module":{"Path":"m","Dir":"/m","Main":true}}
{"ImportPath":"other/x","Dir":"/gomodcache/x","Name":"x","Module":{"Path":"other","Dir":"/gomodcache"}}
{"ImportPath":"fmt","Dir":"/goroot/fmt","Name":"fmt"}
`
	g, err := ParseGraph(strings.NewReader(root))
	if err != nil {
		t.Fatal(err)
	}
	// A package named like a test binary, in a directory of its own, is a
	// package.
	if got, want := g.Packages(), []string{"m", "m/a", "m/b", "m/c.test"}; !slices.Equal(got, want) {
		t.Errorf("packages = %q, want %q", got, want)
	}
	if p, ok := g.Owner("anything/at/all.txt"); !ok || p.Dir != "." {
		t.Errorf("a root package owns no stray file: %v %v", p, ok)
	}
	if p, _ := g.Package("m"); !slices.Equal(p.Imports, []string{"m/a"}) {
		t.Errorf("root imports = %q", p.Imports)
	}
	if p, _ := g.Package("m/a"); !slices.Equal(p.Imports, []string{"m/b"}) {
		t.Errorf("a imports = %q", p.Imports)
	}
	if got := g.Dependents("m/b"); len(got) != 3 || !got["m"] || !got["m/a"] {
		t.Errorf("dependents of b = %v", got)
	}
	if got := g.Embedders("b/x"); len(got) != 0 {
		t.Errorf("embedders of b's own file = %v", got)
	}
	if got := g.Embedders("b/sub/x"); len(got) != 0 {
		t.Errorf("embedders of a file b owns = %v", got)
	}

	for name, list := range map[string]string{
		"not JSON":           `{"ImportPath":`,
		"a package's error":  `{"ImportPath":"m","Dir":"/m","Module":{"Path":"m","Dir":"/m","Main":true},"Error":{"Err":"no Go files"}}`,
		"an incomplete one":  `{"ImportPath":"m","Dir":"/m","Module":{"Path":"m","Dir":"/m","Main":true},"Incomplete":true}`,
		"outside the module": `{"ImportPath":"m","Dir":"/elsewhere","Module":{"Path":"m","Dir":"/m","Main":true}}`,
		"no main module":     `{"ImportPath":"fmt","Dir":"/goroot/fmt"}`,
		"nothing":            ``,
	} {
		if _, err := ParseGraph(strings.NewReader(list)); !errors.Is(err, ErrGraph) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestUnitLoadFails(t *testing.T) {
	// A directory that is no module.
	if _, err := Load(t.Context(), t.TempDir()); !errors.Is(err, ErrGraph) {
		t.Errorf("err = %v", err)
	}
}

func TestUnitParseMap(t *testing.T) {
	m, err := ParseMap([]byte(`
documentation: ['docs/**', LICENSE]
treeReaders: [internal/check]
inputs:
  - paths: ['deploy/**', 'api/*.yaml']
    packages: [internal/chart, .]
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Documentation) != 2 || len(m.TreeReaders) != 1 || len(m.Inputs) != 1 ||
		len(m.Inputs[0].Paths) != 2 || m.Inputs[0].Packages[1] != "." {
		t.Errorf("map = %+v", m)
	}
	if m, err := ParseMap(nil); err != nil || len(m.Inputs) != 0 {
		t.Errorf("an empty map: %+v, %v", m, err)
	}

	for name, yml := range map[string]string{
		"an unknown key":            "docs: ['docs/**']",
		"an unknown input key":      "inputs: [{paths: [a], packages: [b], why: c}]",
		"not YAML":                  "inputs: [",
		"an input without paths":    "inputs: [{packages: [b]}]",
		"an input without packages": "inputs: [{paths: [a]}]",
		"an empty pattern":          "documentation: ['']",
		"an absolute pattern":       "documentation: [/docs]",
		"a pattern that climbs":     "documentation: ['../docs']",
		"a pattern that is ..":      "documentation: ['..']",
		"a pattern not clean":       "documentation: ['./docs']",
		"a backslash":               `documentation: ['docs\x']`,
		"a malformed pattern":       "inputs: [{paths: ['a/[b'], packages: [b]}]",
		"an empty package":          "treeReaders: ['']",
		"an absolute package":       "treeReaders: [/a]",
		"a package that climbs":     "inputs: [{paths: [a], packages: ['../b']}]",
		"a package that is ..":      "treeReaders: ['..']",
		"a package not clean":       "treeReaders: [a/]",
		"a package with backslash":  `treeReaders: ['a\b']`,
	} {
		if _, err := ParseMap([]byte(yml)); !errors.Is(err, ErrMap) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := ReadMap(filepath.Join(t.TempDir(), MapFile)); !errors.Is(err, ErrMap) {
		t.Errorf("a missing map: err = %v", err)
	}
}

func TestUnitNewPlan(t *testing.T) {
	if p := plan(t, ""); p.Graph() != graph(t) {
		t.Error("the plan answers another graph")
	}
	for name, yml := range map[string]string{
		"tree reader": "treeReaders: [gone]",
		"input":       "inputs: [{paths: ['charts/**'], packages: [reader, docs]}]",
	} {
		m, err := ParseMap([]byte(yml))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := NewPlan(graph(t), m); !errors.Is(err, ErrMap) {
			t.Errorf("%s names no package: err = %v", name, err)
		}
	}
}

func TestUnitSelect(t *testing.T) {
	const treeReader = "documentation: ['docs/**']\ntreeReaders: [xt]\ninputs: [{paths: ['charts/**'], packages: [core]}]"
	const docsRead = "documentation: ['docs/**']\ninputs: [{paths: ['docs/**'], packages: [reader]}, {paths: ['docs/*.md'], packages: [leaf]}]"
	for name, tc := range map[string]struct {
		yml     string
		changed []string
		want    []string
		// all, when set, is what the reason for running everything names.
		all string
	}{
		"a leaf":                    {changed: []string{"leaf/leaf.go"}, want: in("leaf")},
		"a leaf's test":             {changed: []string{"leaf/leaf_test.go"}, want: in("leaf")},
		"a widely imported package": {changed: []string{"core/core.go"}, want: in("app", "cmd/tool", "core", "leaf", "mid")},
		"testdata":                  {changed: []string{"core/testdata/sample.json"}, want: in("app", "cmd/tool", "core", "leaf", "mid")},
		"a package only tests import": {
			changed: []string{"helper/helper.go"},
			want:    in("helper", "reader", "xt"),
		},
		"a mapped file":   {changed: []string{"charts/values.yaml"}, want: in("reader")},
		"an unmapped one": {changed: []string{"scripts/run.sh"}, all: "scripts/run.sh changed, which is in no package"},
		"a deleted package, whose files no package owns any more": {
			changed: []string{"gone/gone.go", "leaf/leaf.go"},
			all:     "gone/gone.go",
		},
		"go.mod":                 {changed: []string{"go.mod"}, all: "go.mod changed, which runs everything"},
		"go.sum":                 {changed: []string{"leaf/leaf.go", "go.sum"}, all: "go.sum"},
		"the Makefile":           {changed: []string{"Makefile"}, all: "Makefile"},
		"a workflow":             {changed: []string{".github/workflows/quality-gate.yml"}, all: ".github/workflows/quality-gate.yml"},
		"the linter's settings":  {changed: []string{".golangci.yml"}, all: ".golangci.yml"},
		"the coverage gate":      {changed: []string{".testcoverage.yml"}, all: ".testcoverage.yml"},
		"the input map":          {changed: []string{MapFile}, all: MapFile},
		"the selection's shim":   {changed: []string{"tools/affected/main.go"}, all: "tools/affected/main.go"},
		"the selection":          {changed: []string{"internal/devtools/affected/select.go"}, all: "internal/devtools/affected/select.go"},
		"the first reason":       {changed: []string{"scripts/run.sh", "go.mod"}, all: "go.mod"},
		"documentation only":     {changed: []string{"docs/guide.md", "README.md", "docs/deep/er/notes.txt"}, want: nil},
		"documentation and code": {changed: []string{"docs/guide.md", "leaf/leaf.go", "leaf/leaf.go"}, want: in("leaf")},
		"a document in a package": {
			changed: []string{"leaf/NOTES.md"},
			want:    in("leaf"),
		},
		"no change":        {changed: nil, want: nil},
		"an embedded file": {changed: []string{"assets/files/a.txt"}, want: in("assets")},
		"a file beneath an embedding package": {
			changed: []string{"assets/nested/data.txt"},
			want:    in("assets", "assets/nested"),
		},
		"an empty path": {changed: []string{""}, all: "in no package"},

		"a tree reader runs on any change": {yml: treeReader, changed: []string{"docs/guide.md"}, want: in("xt")},
		"a tree reader, with code":         {yml: treeReader, changed: []string{"leaf/leaf.go"}, want: in("leaf", "xt")},
		"a tree reader, with no change":    {yml: treeReader, changed: nil, want: nil},
		"a reader's importers do not run":  {yml: treeReader, changed: []string{"charts/values.yaml"}, want: in("core", "xt")},
		"an input wins over documentation": {yml: docsRead, changed: []string{"docs/guide.md"}, want: in("leaf", "reader")},
		"one input of two":                 {yml: docsRead, changed: []string{"docs/a/b.md"}, want: in("reader")},
	} {
		got := plan(t, tc.yml).Select(tc.changed)
		if tc.all != "" {
			if !got.All || !strings.Contains(got.Reason, tc.all) || len(got.Packages) != 0 {
				t.Errorf("%s: selected %+v, want all because of %s", name, got, tc.all)
			}
			if !got.Has(module + "/leaf") {
				t.Errorf("%s: all leaves out a package", name)
			}
			continue
		}
		if got.All || !slices.Equal(got.Packages, tc.want) && len(got.Packages)+len(tc.want) > 0 {
			t.Errorf("%s: selected %+v, want %q", name, got, tc.want)
		}
		for _, p := range graph(t).Packages() {
			if got.Has(p) != slices.Contains(tc.want, p) {
				t.Errorf("%s: Has(%s) = %v", name, p, got.Has(p))
			}
			// A change to every path selects what a change to each
			// selects.
			if single := slices.ContainsFunc(tc.changed, func(file string) bool { return plan(t, tc.yml).Reaches(file, p) }); single != got.Has(p) {
				t.Errorf("%s: a path reaches %s: %v, and the selection has it: %v", name, p, single, got.Has(p))
			}
		}
	}
	if p := plan(t, ""); !p.Reaches("go.mod", module+"/leaf") || !p.Reaches("scripts/run.sh", module+"/leaf") {
		t.Error("a path that runs everything does not reach a package")
	}
}

// repo is a copy of the fixture module as a git repository with one
// commit.
func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(fixture)); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "init", "--quiet", "--initial-branch=main")
	// Windows runners convert line endings by default, which would make
	// what is committed differ from what the test wrote.
	gitRun(t, dir, "config", "core.autocrlf", "false")
	commit(t, dir, "base")
	return dir
}

// commit commits everything in the repository and tags the commit with
// the message.
func commit(t *testing.T, dir, message string) {
	t.Helper()
	gitRun(t, dir, "add", "--all")
	gitRun(t, dir, "-c", "user.name=test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false",
		"commit", "--quiet", "--no-verify", "--message", message)
	gitRun(t, dir, "-c", "tag.gpgsign=false", "tag", "--no-sign", message)
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func write(t *testing.T, dir, file, content string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(file))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUnitChanged(t *testing.T) {
	dir := repo(t)
	ctx := t.Context()
	if got, err := Changed(ctx, dir, "base", "HEAD"); err != nil || len(got) != 0 {
		t.Errorf("no change: %q, %v", got, err)
	}

	// A commit that edits, deletes, renames and adds.
	write(t, dir, "leaf/leaf.go", "// Package leaf is edited.\npackage leaf\n")
	gitRun(t, dir, "rm", "--quiet", "docs/guide.md")
	gitRun(t, dir, "mv", "charts/values.yaml", "charts/defaults.yaml")
	write(t, dir, "docs/new guide.md", "# New\n")
	commit(t, dir, "second")
	want := []string{"charts/defaults.yaml", "charts/values.yaml", "docs/guide.md", "docs/new guide.md", "leaf/leaf.go"}
	for _, head := range []string{"HEAD", "second", "main"} {
		if got, err := Changed(ctx, dir, "base", head); err != nil || !slices.Equal(got, want) {
			t.Errorf("to %s: %q, %v, want %q", head, got, err, want)
		}
	}
	if got, err := Changed(ctx, dir, "second", "HEAD"); err != nil || len(got) != 0 {
		t.Errorf("from the head itself: %q, %v", got, err)
	}

	// What the working tree holds beyond the head counts: staged,
	// unstaged and untracked, but not ignored.
	write(t, dir, "core/core.go", "// Package core is edited.\npackage core\n")
	write(t, dir, "mid/mid.go", "// Package mid is edited.\npackage mid\n")
	gitRun(t, dir, "add", "mid/mid.go")
	write(t, dir, "scripts/new.sh", "echo new\n")
	write(t, dir, ".git/info/exclude", "ignored/\n")
	write(t, dir, "ignored/file", "x\n")
	if got, err := Changed(ctx, dir, "second", "HEAD"); err != nil ||
		!slices.Equal(got, []string{"core/core.go", "mid/mid.go", "scripts/new.sh"}) {
		t.Errorf("the working tree: %q, %v", got, err)
	}
	if got, err := Changed(ctx, dir, "base", "HEAD"); err != nil || len(got) != len(want)+3 {
		t.Errorf("the commit and the working tree: %q, %v", got, err)
	}

	for name, tc := range map[string]struct{ dir, base, head string }{
		"no base":                      {dir, "", "HEAD"},
		"a base that does not resolve": {dir, "nowhere", "HEAD"},
		"a base that is an option":     {dir, "--all", "HEAD"},
		"a base that is no commit":     {dir, "HEAD^{tree}", "HEAD"},
		"no head":                      {dir, "base", ""},
		"a head that does not resolve": {dir, "base", "nowhere"},
		"a head not checked out":       {dir, "second", "base"},
		"below the repository's top":   {filepath.Join(dir, "leaf"), "base", "HEAD"},
		"no repository":                {t.TempDir(), "base", "HEAD"},
	} {
		if got, err := Changed(ctx, tc.dir, tc.base, tc.head); !errors.Is(err, ErrChange) || got != nil {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

func TestUnitFailed(t *testing.T) {
	const output = "ok  \texample.test/fixture/app\t0.169s\n" +
		"--- FAIL: TestUnitName (0.00s)\n" +
		"    leaf_test.go:7: FAIL example.test/fixture/indented said the test\r\n" +
		"FAIL\n" +
		"FAIL\texample.test/fixture/leaf\t0.436s\r\n" +
		"FAIL\texample.test/fixture/core [build failed]\n" +
		"FAIL example.test/fixture/core [setup failed]\n" +
		"FAIL\texample.test/fixtures/other\t0.1s\n" +
		"FAIL\texample.test/fixture\t0.1s\n" +
		"FAILED example.test/fixture/app\n" +
		"?   \texample.test/fixture/mid\t[no test files]\n" +
		"make: *** [test] Error 1\n" +
		"FAIL\texample.test/fixture/xt\t0.2s"
	got, err := Failed(strings.NewReader(output), module)
	if want := append([]string{module}, in("core", "leaf", "xt")...); err != nil || !slices.Equal(got, want) {
		t.Errorf("failed = %q, %v, want %q", got, err, want)
	}
	if got, err := Failed(strings.NewReader("ok\n"), module); err != nil || len(got) != 0 {
		t.Errorf("a passing run: %q, %v", got, err)
	}
	if _, err := Failed(failingReader{}, module); err == nil {
		t.Error("an output that cannot be read is no error")
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("closed") }

func TestUnitReport(t *testing.T) {
	some := Selection{Packages: in("core", "leaf")}
	for name, tc := range map[string]struct {
		report Report
		holds  bool
		says   []string
	}{
		"no run": {
			Report{Selection: some, Total: 10},
			true,
			[]string{"**Selection: 2 of 10 packages.**", "- `example.test/fixture/core`", "**Holds.** No full run to compare with."},
		},
		"a passing run": {
			Report{Selection: Selection{}, Total: 10, Outcome: OutcomeSuccess, Base: "abc", Head: "def", Changed: 3},
			true,
			[]string{"3 paths differ between `abc` and `def`", "**Selection: none of 10 packages.**", "**Holds.** The full run passed"},
		},
		"a skipped run": {
			Report{Selection: some, Outcome: OutcomeSkipped},
			true,
			[]string{"**Holds.** The full run was skipped"},
		},
		"a failure inside the selection": {
			Report{Selection: some, Outcome: OutcomeFailure, Failed: in("leaf")},
			true,
			[]string{"**Holds.** The full run failed in 1, all inside the selection."},
		},
		"a failure outside the selection": {
			Report{Selection: some, Outcome: OutcomeFailure, Failed: in("leaf", "mid", "xt")},
			false,
			[]string{"**Does not hold.** 2 failed outside the selection", "<summary>Failed outside the selection</summary>", "- `example.test/fixture/mid`"},
		},
		"a failure with nothing selected": {
			Report{Selection: Selection{}, Outcome: OutcomeFailure, Failed: in("leaf")},
			false,
			[]string{"**Does not hold.** 1 failed outside the selection"},
		},
		"a failure that names no package": {
			Report{Selection: some, Outcome: OutcomeFailure},
			false,
			[]string{"**Does not hold.** The full run failed and its output names no failed package"},
		},
		"a failure whose output is gone": {
			Report{Selection: some, Outcome: OutcomeFailure, FailedErr: errors.New("no such file")},
			false,
			[]string{"**Does not hold.** The full run failed and its output could not be read: no such file"},
		},
		"a failure with everything selected": {
			Report{Selection: Everything("go.mod changed"), Total: 10, Outcome: OutcomeFailure, FailedErr: errors.New("no such file")},
			true,
			[]string{"**Selection: all 10 packages**, because go.mod changed.", "**Holds.** The full run failed, and every package is selected"},
		},
	} {
		md := tc.report.Markdown()
		if _, holds := tc.report.Verdict(); holds != tc.holds {
			t.Errorf("%s: holds = %v", name, holds)
		}
		for _, s := range tc.says {
			if !strings.Contains(md, s) {
				t.Errorf("%s: the report lacks %q:\n%s", name, s, md)
			}
		}
		if !strings.HasPrefix(md, "### Packages the change affects (report only)\n") {
			t.Errorf("%s: the report starts %q", name, md)
		}
	}
}

func TestUnitRun(t *testing.T) {
	dir := repo(t)
	write(t, dir, "leaf/leaf.go", "// Package leaf is edited.\npackage leaf\n")
	commit(t, dir, "leaf")
	write(t, dir, "docs/guide.md", "# Edited\n")
	commit(t, dir, "docs")
	log := filepath.Join(t.TempDir(), "test.log")
	write(t, filepath.Dir(log), "test.log", "FAIL\t"+module+"/leaf\t0.1s\nFAIL\t"+module+"/mid\t0.1s\nFAIL\n")
	summary := filepath.Join(t.TempDir(), "summary.md")

	for name, tc := range map[string]struct {
		args   []string
		code   int
		stdout string
		stderr string
	}{
		"a leaf":                  {[]string{"-base", "base"}, ExitOK, module + "/leaf\n", ""},
		"documentation only":      {[]string{"-base", "leaf", "-head", "docs"}, ExitOK, "none\n", ""},
		"no base":                 {nil, ExitOK, "all\n", "affected: all, because affected: read the change: no base revision"},
		"a base that is not here": {[]string{"-base", "nowhere"}, ExitOK, "all\n", "revision nowhere does not resolve here"},
		"a head not checked out":  {[]string{"-base", "base", "-head", "leaf"}, ExitOK, "all\n", "head leaf is not the commit checked out"},
		"no module":               {[]string{"-C", t.TempDir(), "-base", "base"}, ExitOK, "all\n", "read the import graph"},
		"an unknown flag":         {[]string{"-nope"}, ExitUsage, "", "flag provided but not defined"},
		"an argument":             {[]string{"-base", "base", "extra"}, ExitUsage, "", `unexpected argument "extra"`},
		"an unknown outcome":      {[]string{"-base", "base", "-outcome", "passed"}, ExitUsage, "", `-outcome "passed"`},
		"a passing run": {
			[]string{"-base", "base", "-outcome", OutcomeSuccess},
			ExitOK, module + "/leaf\n", "affected: The full run passed",
		},
		"a cancelled run": {
			[]string{"-base", "base", "-outcome", OutcomeCancelled},
			ExitOK, module + "/leaf\n", "affected: The full run was cancelled",
		},
		"a failure outside the selection": {
			[]string{"-base", "base", "-outcome", OutcomeFailure, "-results", log},
			ExitReport, module + "/leaf\n", "affected: failed outside the selection: " + module + "/mid",
		},
		"a failure with no output": {
			[]string{"-base", "base", "-outcome", OutcomeFailure, "-results", filepath.Join(t.TempDir(), "none.log")},
			ExitReport, module + "/leaf\n", "its output could not be read",
		},
		"a failure with everything selected": {
			[]string{"-outcome", OutcomeFailure, "-results", log},
			ExitOK, "all\n", "every package is selected",
		},
		"a failure with no module": {
			[]string{"-C", t.TempDir(), "-base", "base", "-outcome", OutcomeFailure, "-results", log},
			ExitOK, "all\n", "every package is selected",
		},
		"a summary": {
			[]string{"-base", "base", "-summary", summary},
			ExitOK, module + "/leaf\n", "No full run to compare with",
		},
		"a summary, again": {
			[]string{"-base", "base", "-outcome", OutcomeFailure, "-results", log, "-summary", summary},
			ExitReport, module + "/leaf\n", "1 failed outside the selection",
		},
		"a summary that cannot be written": {
			[]string{"-base", "base", "-outcome", OutcomeSuccess, "-summary", t.TempDir()},
			ExitReport, module + "/leaf\n", "affected: write the summary",
		},
	} {
		var stdout, stderr strings.Builder
		args := tc.args
		if !slices.Contains(args, "-C") {
			args = append([]string{"-C", dir}, args...)
		}
		if code := Run(t.Context(), args, &stdout, &stderr); code != tc.code {
			t.Errorf("%s: exit %d, want %d: %s", name, code, tc.code, stderr.String())
		}
		if stdout.String() != tc.stdout {
			t.Errorf("%s: stdout %q, want %q", name, stdout.String(), tc.stdout)
		}
		if !strings.Contains(stderr.String(), tc.stderr) || tc.stderr == "" && stderr.Len() > 0 {
			t.Errorf("%s: stderr %q, want %q", name, stderr.String(), tc.stderr)
		}
	}

	// Each run with -summary appends its report.
	md, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(md), "### Packages the change affects"); n != 2 ||
		!strings.Contains(string(md), "2 paths differ between `base` and `HEAD`") ||
		!strings.Contains(string(md), "**Selection: 1 of 10 packages.**") ||
		!strings.Contains(string(md), "**Does not hold.**") {
		t.Errorf("%d reports in the summary:\n%s", n, md)
	}

	// A map that names a package the module lacks, and then no map.
	write(t, dir, MapFile, "treeReaders: [gone]\n")
	commit(t, dir, "map")
	var stdout, stderr strings.Builder
	if code := Run(t.Context(), []string{"-C", dir, "-base", "map"}, &stdout, &stderr); code != ExitOK ||
		stdout.String() != "all\n" || !strings.Contains(stderr.String(), "gone is not a package of "+module) {
		t.Errorf("a map naming no package: %q %q", stdout.String(), stderr.String())
	}
	gitRun(t, dir, "rm", "--quiet", MapFile)
	commit(t, dir, "mapless")
	stdout.Reset()
	stderr.Reset()
	if code := Run(t.Context(), []string{"-C", dir, "-base", "mapless"}, &stdout, &stderr); code != ExitOK ||
		stdout.String() != "all\n" || !strings.Contains(stderr.String(), "affected: input map") {
		t.Errorf("no map: %q %q", stdout.String(), stderr.String())
	}
}

func TestUnitReads(t *testing.T) {
	g := graph(t)
	reads, err := Reads(g, fixture)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range reads {
		if r.Line <= 0 || !strings.HasPrefix(r.Package, module+"/") {
			t.Errorf("read %+v", r)
		}
		got = append(got, r.File+": "+r.Pattern)
	}
	slices.Sort(got)
	want := []string{
		// Twice is a constant of both packages in the directory, so each
		// definition is read where it stands.
		"reader/external_test.go: scripts/**",
		"reader/reader_test.go: charts/**",

		"reader/reader_test.go: README.md",
		"reader/reader_test.go: charts/values.yaml",
		"reader/reader_test.go: leaf/leaf.go",

		"reader/reader_test.go: charts/values.yaml",
		"reader/reader_test.go: charts/**",
		"reader/reader_test.go: charts/**",
		"reader/reader_test.go: scripts/run.sh",
		"reader/reader_test.go: docs/guide.md",
		"reader/reader_test.go: core/testdata/*.json",
		"reader/reader_test.go: docs/**",
		"reader/reader_test.go: go.mod",
		"reader/reader_test.go: reader/testdata/own.txt",
		"reader/reader_test.go: assets/files/a.txt",
		"reader/reader_test.go: assets/*/**",
		"reader/reader_test.go: leaf/**",
		// c0 is ten names from its value, further than a name is
		// followed, so the name it is defined by is read in its place.
		"reader/reader_test.go: leaf/**",
		"reader/reader_test.go: mid/**",
		"reader/reader_test.go: mid/mid.go",
		"reader/reader_test.go: app/app.go",
		"reader/reader_test.go: ch*/values.yaml",

		// TestUnitShadows: a name assigned twice, or whose address is
		// taken, is read where each value stands.
		"reader/reader_test.go: xt/**",
		"reader/reader_test.go: helper/**",
		"reader/reader_test.go: cmd/**",
		"reader/reader_test.go: mid/**",
		"reader/reader_test.go: app/**",

		"reader/reader_test.go: core/**",

		"xt/xt_test.go: **",
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("reads:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The line is where the path is used, not where its name is defined.
	src, err := os.ReadFile(filepath.Join(fixture, "reader", "reader_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	line := 1 + strings.Count(string(src[:strings.Index(string(src), "read(t, Chart)")]), "\n")
	if !slices.ContainsFunc(reads, func(r Read) bool { return r.Pattern == "charts/values.yaml" && r.Line == line }) {
		t.Errorf("no read of the chart at line %d", line)
	}

	files := []string{
		".affected.yml", "README.md", "app/app.go", "assets/assets.go", "assets/files/a.txt", "assets/nested/data.txt",
		"assets/nested/nested.go", "charts/values.yaml", "cmd/tool/main.go", "core/core.go", "core/testdata/sample.json",
		"docs/guide.md", "go.mod", "helper/helper.go", "leaf/leaf.go", "mid/mid.go", "reader/reader.go",
		"reader/testdata/own.txt", "scripts/run.sh", "xt/xt.go",
	}
	unmapped := func(p *Plan) []string {
		found := p.Unmapped(reads, files)
		out := make([]string, 0, len(found))
		for _, u := range found {
			out = append(out, u.File+": "+u.Pattern+" -> "+strings.Join(u.Files, " "))
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	// The fixture's map leads only the chart back to reader. What runs
	// everything, go.mod and the unmapped script, is covered; so is
	// helper, which reader's tests import.
	wantUnmapped := []string{
		"reader/reader_test.go: README.md -> README.md",
		"reader/reader_test.go: app/** -> app/app.go",
		"reader/reader_test.go: app/app.go -> app/app.go",
		"reader/reader_test.go: assets/*/** -> assets/assets.go assets/files/a.txt assets/nested/data.txt assets/nested/nested.go",
		"reader/reader_test.go: assets/files/a.txt -> assets/files/a.txt",
		"reader/reader_test.go: cmd/** -> cmd/tool/main.go",
		"reader/reader_test.go: core/** -> core/core.go core/testdata/sample.json",
		"reader/reader_test.go: core/testdata/*.json -> core/testdata/sample.json",
		"reader/reader_test.go: docs/** -> docs/guide.md",
		"reader/reader_test.go: docs/guide.md -> docs/guide.md",
		"reader/reader_test.go: leaf/** -> leaf/leaf.go",
		"reader/reader_test.go: leaf/leaf.go -> leaf/leaf.go",
		"reader/reader_test.go: mid/** -> mid/mid.go",
		"reader/reader_test.go: mid/mid.go -> mid/mid.go",
		"xt/xt_test.go: ** -> README.md app/app.go assets/assets.go assets/files/a.txt assets/nested/data.txt " +
			"assets/nested/nested.go charts/values.yaml cmd/tool/main.go core/core.go core/testdata/sample.json " +
			"docs/guide.md leaf/leaf.go mid/mid.go reader/reader.go reader/testdata/own.txt",
	}
	if got := unmapped(plan(t, "")); !slices.Equal(got, wantUnmapped) {
		t.Errorf("unmapped:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(wantUnmapped, "\n"))
	}
	// A map that names reader for what its tests read, and xt as a
	// reader of the whole tree, covers every read.
	covered := `
treeReaders: [xt]
inputs:
  - paths: ['*.md', 'docs/**', 'app/**', 'assets/**', 'cmd/**', 'core/**', 'leaf/**', 'mid/**']
    packages: [reader]
`
	if got := unmapped(plan(t, covered)); len(got) != 0 {
		t.Errorf("unmapped under a map that covers every read:\n%s", strings.Join(got, "\n"))
	}
}

func TestUnitReadsFails(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(fixture)); err != nil {
		t.Fatal(err)
	}
	g := graph(t)
	whole, err := Reads(g, dir)
	if err != nil {
		t.Fatal(err)
	}
	// A file that does not parse defines no name, and the names of the
	// files beside it stand.
	write(t, dir, "helper/broken.go", "package helper\n\nfunc {\n")
	if reads, err := Reads(g, dir); err != nil || !slices.Equal(reads, whole) {
		t.Errorf("beside a file that does not parse: %d reads, %v, want %d", len(reads), err, len(whole))
	}
	// A test file that does not parse cannot be read at all.
	write(t, dir, "leaf/broken_test.go", "package leaf\n\nfunc {\n")
	if _, err := Reads(g, dir); err == nil || !strings.Contains(err.Error(), "broken_test.go") {
		t.Errorf("err = %v", err)
	}
}
