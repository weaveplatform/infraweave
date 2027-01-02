package baseline_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/baseline"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	first  = "1111111111111111111111111111111111111111"
	second = "2222222222222222222222222222222222222222"
	landed = "3333333333333333333333333333333333333333"
)

// corePartition is the tree's product-feature-acceptance
// parallel job partition whose artifact the tests write.
var corePartition = []string{"local-machine/product-feature-acceptance/core"}

// testModule copies testdata/cov to a new directory through repofiles, so
// Go's test cache keys the tests that build it on its files, which only
// the go build it starts reads otherwise.
func testModule(t *testing.T) string {
	t.Helper()
	module := filepath.Join(t.TempDir(), "cov")
	if err := os.CopyFS(module, repofiles.FS(t, filepath.Join(repofiles.Root(t), filepath.FromSlash("internal/devtools/lab/baseline/testdata/cov")))); err != nil {
		t.Fatal(err)
	}
	return module
}

// coverBinary builds testdata/cov with coverage of its packages a, b and c.
func coverBinary(t *testing.T) string {
	t.Helper()
	return coverBinaryFrom(t, testModule(t))
}

// coverBinaryFrom builds the module in dir with coverage of its packages.
func coverBinaryFrom(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "cov")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.CommandContext(t.Context(), "go", "build", "-cover", "-covermode=atomic",
		"-coverpkg=example.com/cov/...", "-o", bin, ".")
	build.Dir = dir
	build.Env = append(os.Environ(), "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build testdata/cov: %v\n%s", err, out)
	}
	return bin
}

// runCovered runs the binary with GOCOVERDIR dir, covering packages.
func runCovered(t *testing.T, bin, dir string, packages ...string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	run := exec.CommandContext(t.Context(), bin, packages...)
	run.Env = append(os.Environ(), "GOCOVERDIR="+dir)
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", bin, packages, err, out)
	}
}

func writeFile(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// covered are the packages with a statement that ran in the GOCOVERDIRs,
// read through textfmt.
func covered(t *testing.T, dirs ...string) []string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "profile.txt")
	cmd := exec.CommandContext(t.Context(), "go", "tool", "covdata", "textfmt", "-i="+strings.Join(dirs, ","), "-o="+file)
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("covdata textfmt: %v\n%s", err, out)
	}
	raw, err := repofiles.Read(t, file)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n")[1:] {
		fields := strings.Fields(line)
		if fields[len(fields)-1] == "0" {
			continue
		}
		pkg := filepath.ToSlash(filepath.Dir(strings.SplitN(fields[0], ":", 2)[0]))
		if !slices.Contains(out, pkg) {
			out = append(out, pkg)
		}
	}
	sort.Strings(out)
	return out
}

const profile = "mode: atomic\nexample.com/cov/a/a.go:3.20,5.2 1 1\n"

// layout is the Layout of testdata/cov, whose files changed since each
// commit are changed's.
func layout(changed map[string][]string) baseline.Layout {
	return baseline.Layout{
		Go: "go", Commands: command.Exec{}, Module: "example.com/cov",
		Changed: func(_ context.Context, commit string) ([]string, error) { return changed[commit], nil },
	}
}

// blocks are a text profile's lines of file, without the mode line.
func blocks(t *testing.T, profile, file string) []string {
	t.Helper()
	raw, err := repofiles.Read(t, profile)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n")[1:] {
		if strings.HasPrefix(line, file+":") {
			out = append(out, line)
		}
	}
	return out
}

// profiled are the packages with a statement that ran in a text profile.
func profiled(t *testing.T, profile string) []string {
	t.Helper()
	raw, err := repofiles.Read(t, profile)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n")[1:] {
		fields := strings.Fields(line)
		if fields[len(fields)-1] == "0" {
			continue
		}
		pkg := filepath.ToSlash(filepath.Dir(strings.SplitN(fields[0], ":", 2)[0]))
		if !slices.Contains(out, pkg) {
			out = append(out, pkg)
		}
	}
	sort.Strings(out)
	return out
}

// firstRun lays out the coverage artifacts of a run that ran the unit tests
// on two systems, the native packages, the core parallel job partition,
// whose test binary and subprocesses each wrote a GOCOVERDIR, and the
// policy-workflows and retired-profile capability profiles.
func firstRun(t *testing.T, bin string) string {
	t.Helper()
	run := t.TempDir()
	for _, a := range []string{"cover-unit-ubuntu-latest", "cover-unit-windows-latest", "cover-local-machine-go-acceptance-packages"} {
		writeFile(t, filepath.Join(run, a, baseline.ProfileFile), profile)
	}
	core := filepath.Join(run, "cover-local-machine-product-feature-acceptance-core")
	runCovered(t, bin, core, "c")
	runCovered(t, bin, filepath.Join(core, "server"), "a")
	runCovered(t, bin, filepath.Join(core, "worker"), "b")
	runCovered(t, bin, filepath.Join(core, "shared"), "b")
	writeFile(t, filepath.Join(core, "cucumber.json"), "[]")
	runCovered(t, bin, filepath.Join(run, "cover-local-machine-policy-workflows", "server"), "b")
	runCovered(t, bin, filepath.Join(run, "cover-local-machine-policy-workflows", "worker"), "c")
	runCovered(t, bin, filepath.Join(run, "cover-local-machine-retired-profile", "server"), "c")
	return run
}

func options(base, run, commit, out string, tree baseline.Tree) baseline.Options {
	return baseline.Options{Layout: layout(nil), Base: base, Run: run, Commit: commit, Output: out, Tree: tree}
}

func TestUnitMergeReplacesWhatTheRunRanKeepsTheRestAndDropsTheDeleted(t *testing.T) {
	bin := coverBinary(t)
	all := baseline.Tree{
		CapabilityProfiles:    []string{"local-machine/policy-workflows", "local-machine/retired-profile"},
		ParallelJobPartitions: corePartition,
	}
	base := filepath.Join(t.TempDir(), "base")
	r, err := baseline.Merge(t.Context(), options("", firstRun(t, bin), first, base, all))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"capability-profile/local-machine/policy-workflows", "capability-profile/local-machine/product-feature-acceptance/core",
		"capability-profile/local-machine/retired-profile",
		"go-acceptance-packages", "unit/ubuntu-latest", "unit/windows-latest",
	}
	if !slices.Equal(r.Ran, want) || len(r.Kept) != 0 || len(r.Dropped) != 0 {
		t.Fatalf("first merge = %+v", r)
	}
	metas, err := os.ReadDir(filepath.Join(base, baseline.MetaDir))
	if err != nil || len(metas) != 1 {
		t.Errorf("meta files %v, %v; want one copy of the one binary's", metas, err)
	}
	if got := covered(
		t,
		filepath.Join(base, baseline.EntriesDir, "capability-profile", "local-machine", "policy-workflows"),
		filepath.Join(base, baseline.MetaDir),
	); !slices.Equal(
		got,
		[]string{"example.com/cov", "example.com/cov/b", "example.com/cov/c"},
	) {
		t.Errorf("capability-profile/local-machine/policy-workflows covers %v; want its server's and worker's packages", got)
	}

	// The second run ran the unit tests on one system, native and some of
	// core's features, which covered c alone, so main's core entry stays
	// as a part; the retired capability profile is deleted.
	run := t.TempDir()
	writeFile(t, filepath.Join(run, "cover-unit-ubuntu-latest", baseline.ProfileFile), profile)
	writeFile(t, filepath.Join(run, "cover-local-machine-go-acceptance-packages", baseline.ProfileFile), profile)
	core := filepath.Join(run, "cover-local-machine-product-feature-acceptance-core")
	runCovered(t, bin, filepath.Join(core, "server"), "c")
	out := filepath.Join(t.TempDir(), "out")
	r, err = baseline.Merge(t.Context(), options(base, run, second, out,
		baseline.Tree{CapabilityProfiles: []string{"local-machine/policy-workflows"}, ParallelJobPartitions: corePartition}))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Ran, []string{
		"capability-profile/local-machine/product-feature-acceptance/core", "go-acceptance-packages", "unit/ubuntu-latest",
	}) ||
		!slices.Equal(r.Kept, []string{
			"capability-profile/local-machine/policy-workflows", "capability-profile/local-machine/product-feature-acceptance/core@" + first, "unit/windows-latest",
		}) ||
		!slices.Equal(r.Dropped, []string{"capability-profile/local-machine/retired-profile"}) || len(r.Superseded) != 0 {
		t.Fatalf("second merge = %+v", r)
	}
	b, err := baseline.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	const coreEntry = "capability-profile/local-machine/product-feature-acceptance/core"
	if b.Commit != second || b.Entries["capability-profile/local-machine/policy-workflows"].Commit != first ||
		b.Entries[coreEntry].Commit != second || b.Entries["go-acceptance-packages"].Kind != baseline.KindProfile ||
		b.Entries[coreEntry].Kind != baseline.KindCovdata {
		t.Errorf("baseline = %+v", b)
	}
	if got := covered(
		t,
		filepath.Join(out, baseline.EntriesDir, "capability-profile", "local-machine", "product-feature-acceptance", "core"),
		filepath.Join(out, baseline.MetaDir),
	); !slices.Equal(
		got,
		[]string{"example.com/cov", "example.com/cov/c"},
	) {
		t.Errorf("the core entry covers %v; want this run's, not main's", got)
	}

	cover := filepath.Join(t.TempDir(), "cover")
	if err := baseline.Expand(t.Context(), out, cover, layout(nil)); err != nil {
		t.Fatal(err)
	}
	if got := profiled(t, filepath.Join(cover, filepath.FromSlash(baseline.ExpandedProfile))); !slices.Equal(got,
		[]string{"example.com/cov", "example.com/cov/a", "example.com/cov/b", "example.com/cov/c"}) {
		t.Errorf("the expanded profile covers %v", got)
	}
	if err := baseline.Expand(t.Context(), out, cover, layout(nil)); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("Expand into a full directory = %v", err)
	}

	published := filepath.Join(t.TempDir(), "published")
	if err := baseline.Publish(out, published, landed, baseline.Tree{}); err != nil {
		t.Fatal(err)
	}
	p, err := baseline.Load(published)
	if err != nil {
		t.Fatal(err)
	}
	if p.Commit != landed || p.Entries["go-acceptance-packages"].Commit != landed || p.Entries["capability-profile/local-machine/policy-workflows"].Commit != first {
		t.Errorf("published = %+v", p)
	}
	if got := covered(
		t,
		filepath.Join(published, baseline.EntriesDir, "capability-profile", "local-machine", "policy-workflows"),
		filepath.Join(published, baseline.MetaDir),
	); len(
		got,
	) != 3 {
		t.Errorf("the published capability-profile/local-machine/policy-workflows covers %v", got)
	}
}

func TestUnitMergeRefusesWhatItCannotPlace(t *testing.T) {
	bin := coverBinary(t)
	tree := baseline.Tree{CapabilityProfiles: []string{"local-machine/policy-workflows"}, ParallelJobPartitions: corePartition}
	for name, setup := range map[string]func(run string){
		"an unknown artifact": func(run string) { writeFile(t, filepath.Join(run, "cover-unknown", "x"), "") },
		"a capability profile the tree lacks": func(run string) {
			runCovered(t, bin, filepath.Join(run, "cover-local-machine-kubernetes-worker-execution"), "a")
		},
		"a parallel job partition the tree lacks": func(run string) {
			runCovered(t, bin, filepath.Join(run, "cover-local-machine-product-feature-acceptance-runs"), "a")
		},
		"a capability profile name without its hosting environment": func(run string) {
			runCovered(t, bin, filepath.Join(run, "cover-policy-workflows"), "a")
		},
		"a unit artifact without its profile": func(run string) {
			writeFile(t, filepath.Join(run, "cover-unit-ubuntu-latest", "other.out"), profile)
		},
	} {
		run := t.TempDir()
		setup(run)
		if _, err := baseline.Merge(t.Context(), options("", run, first, t.TempDir(), tree)); !errors.Is(err, baseline.ErrBaseline) {
			t.Errorf("%s: %v", name, err)
		}
	}
	run := t.TempDir()
	writeFile(t, filepath.Join(run, "cover-local-machine-go-acceptance-packages", baseline.ProfileFile), profile)
	if _, err := baseline.Merge(t.Context(), options("", run, "HEAD", t.TempDir(), tree)); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("a commit that is no hash: %v", err)
	}
	full := t.TempDir()
	writeFile(t, filepath.Join(full, "x"), "")
	if _, err := baseline.Merge(t.Context(), options("", run, first, full, tree)); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("a full output directory: %v", err)
	}
	if _, err := baseline.Merge(t.Context(), options(t.TempDir(), run, first, t.TempDir(), tree)); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("a base without %s: %v", baseline.File, err)
	}
	if _, err := baseline.Merge(t.Context(), options("", filepath.Join(run, "missing"), first, t.TempDir(), tree)); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("a missing run directory: %v", err)
	}
	failing := options("", t.TempDir(), first, t.TempDir(), tree)
	runCovered(t, bin, filepath.Join(failing.Run, "cover-local-machine-policy-workflows"), "a")
	failing.Go = filepath.Join(t.TempDir(), "no-go")
	if _, err := baseline.Merge(t.Context(), failing); err == nil {
		t.Error("a failing covdata merge passed")
	}
}

func TestUnitLoadRefusesABaselineItDoesNotKnow(t *testing.T) {
	for name, content := range map[string]string{
		"another schema":   `{"schema": 1, "commit": "` + first + `", "entries": {"native": {"kind": "profile", "commit": "` + first + `"}}}`,
		"a retired prefix": `{"schema": 3, "commit": "` + first + `", "entries": {"suite/core": {"kind": "covdata", "commit": "` + first + `"}}}`,
		"an unknown key":   `{"schema": 3, "commit": "` + first + `", "entries": {}, "extra": 1}`,
		"no commit hash":   `{"schema": 3, "commit": "HEAD", "entries": {}}`,
		"an unknown entry": `{"schema": 3, "commit": "` + first + `", "entries": {"other/x": {"kind": "profile", "commit": "` + first + `"}}}`,
		"a feature entry":  `{"schema": 3, "commit": "` + first + `", "entries": {"feature/features/x.feature": {"kind": "covdata", "commit": "` + first + `"}}}`,
		"an escaping name": `{"schema": 3, "commit": "` + first + `", "entries": {"feature/../x": {"kind": "profile", "commit": "` + first + `"}}}`,
		"an unknown kind":  `{"schema": 3, "commit": "` + first + `", "entries": {"go-acceptance-packages": {"kind": "text", "commit": "` + first + `"}}}`,
		"an entry commit":  `{"schema": 3, "commit": "` + first + `", "entries": {"go-acceptance-packages": {"kind": "profile", "commit": "x"}}}`,
		"undecodable":      `{`,
	} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, baseline.File), content)
		if _, err := baseline.Load(dir); !errors.Is(err, baseline.ErrBaseline) {
			t.Errorf("%s: %v", name, err)
		}
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, baseline.File), `{"schema": 3, "commit": "`+first+`"}`)
	if b, err := baseline.Load(dir); err != nil || b.Entries == nil {
		t.Errorf("a baseline without entries = %+v, %v", b, err)
	}
	if err := baseline.Publish(dir, t.TempDir(), "main", baseline.Tree{}); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("Publish to a commit that is no hash: %v", err)
	}
	if err := baseline.Expand(t.Context(), t.TempDir(), t.TempDir(), layout(nil)); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("Expand of no baseline: %v", err)
	}
}

// archive zips files, by slash name.
func archive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// artifactGH serves the record main published for commit: its
// selection-maps artifact, ID 8, and its coverage-baseline artifact, ID 9,
// which downloads as zipped. Every other commit has a tree of its own and
// no pull request, so no record.
func artifactGH(commit string, zipped []byte) selection.GH {
	return func(_ context.Context, args ...string) ([]byte, error) {
		path := strings.TrimPrefix(args[len(args)-1], "repos/{owner}/{repo}/")
		onMain := `"workflow_run":{"id":70,"repository_id":1,"head_repository_id":1,"head_branch":"main"}`
		switch {
		case path == "actions/artifacts/9/zip":
			return zipped, nil
		case path == "actions/artifacts?name="+selection.ArtifactPrefix+commit+"&per_page=100":
			return []byte(`{"artifacts":[{"id":8,"name":"` + selection.ArtifactPrefix + commit + `","expired":false,` + onMain + `}]}`), nil
		case path == "actions/artifacts?name="+selection.BaselinePrefix+commit+"&per_page=100":
			return []byte(`{"artifacts":[{"id":9,"name":"` + selection.BaselinePrefix + commit + `","expired":false,` + onMain + `}]}`), nil
		case strings.HasPrefix(path, "actions/artifacts?name="):
			return []byte(`{"artifacts":[]}`), nil
		case strings.HasPrefix(path, "actions/workflows/"):
			return []byte(`{"workflow_runs":[]}`), nil
		case strings.HasPrefix(path, "git/commits/"):
			return []byte(`{"tree":{"sha":"tree-of-` + strings.TrimPrefix(path, "git/commits/") + `"}}`), nil
		case strings.HasPrefix(path, "commits/"):
			return []byte(`[]`), nil
		}
		return nil, errors.New("HTTP 404: " + path)
	}
}

func TestUnitFetchDownloadsTheCommitsBaseline(t *testing.T) {
	index := `{"schema": 3, "commit": "` + landed + `", "entries": {"go-acceptance-packages": {"kind": "profile", "commit": "` + landed + `"}}}`
	zipped := archive(t, map[string]string{baseline.File: index, "entries/go-acceptance-packages/coverage.out": profile, "entries/": ""})
	out := filepath.Join(t.TempDir(), "base")
	if err := baseline.Fetch(t.Context(), artifactGH(landed, zipped), baseline.Tree{}, landed, out); err != nil {
		t.Fatal(err)
	}
	if raw, err := repofiles.Read(t, filepath.Join(out, "entries", "go-acceptance-packages", baseline.ProfileFile)); err != nil || string(raw) != profile {
		t.Errorf("the native profile = %q, %v", raw, err)
	}
	for name, gh := range map[string]selection.GH{
		"another commit's":  artifactGH(first, archive(t, map[string]string{baseline.File: strings.ReplaceAll(index, landed, second)})),
		"an escaping name":  artifactGH(landed, archive(t, map[string]string{"../x": ""})),
		"not a zip":         artifactGH(landed, []byte("zip")),
		"no index":          artifactGH(landed, archive(t, map[string]string{"x": ""})),
		"a failing listing": func(context.Context, ...string) ([]byte, error) { return nil, errors.New("gh auth login") },
		"a failing download": func(ctx context.Context, args ...string) ([]byte, error) {
			if strings.HasSuffix(args[len(args)-1], "/zip") {
				return nil, errors.New("410")
			}
			return artifactGH(landed, nil)(ctx, args...)
		},
	} {
		commit := landed
		if name == "another commit's" {
			commit = first
		}
		if err := baseline.Fetch(t.Context(), gh, baseline.Tree{}, commit, filepath.Join(t.TempDir(), "base")); !errors.Is(err, baseline.ErrBaseline) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// handmade writes a baseline of commit first holding a native profile and
// the covdata entries named in counters, each with its counter files; a
// meta file is written for every hash in metas.
func handmade(t *testing.T, counters map[string][]string, metas ...string) string {
	t.Helper()
	dir := t.TempDir()
	entries := `"go-acceptance-packages": {"kind": "profile", "commit": "` + first + `"}`
	writeFile(t, filepath.Join(dir, baseline.EntriesDir, "go-acceptance-packages", baseline.ProfileFile), profile)
	for name, files := range counters {
		entries += `, "` + name + `": {"kind": "covdata", "commit": "` + first + `"}`
		for _, f := range files {
			writeFile(t, filepath.Join(dir, baseline.EntriesDir, filepath.FromSlash(name), f), "counters")
		}
	}
	for _, hash := range metas {
		writeFile(t, filepath.Join(dir, baseline.MetaDir, "covmeta."+hash), "meta")
	}
	writeFile(t, filepath.Join(dir, baseline.File), `{"schema": 3, "commit": "`+first+`", "entries": {`+entries+`}}`)
	return dir
}

func TestUnitABaselineMissingAFileOrClashingFailsWhateverReadsIt(t *testing.T) {
	whole := handmade(t, map[string][]string{"capability-profile/local-machine/product-feature-acceptance/core": {"covcounters.ab.1.2"}}, "ab")
	if err := baseline.Expand(t.Context(), whole, filepath.Join(t.TempDir(), "cover"), layout(nil)); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("Expand of counters covdata cannot read: %v", err)
	}
	noMeta := handmade(t, map[string][]string{"capability-profile/local-machine/product-feature-acceptance/core": {"covcounters.ab.1.2"}})
	if err := baseline.Expand(t.Context(), noMeta, filepath.Join(t.TempDir(), "cover"), layout(nil)); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("Expand without the counters' meta file: %v", err)
	}
	if err := baseline.Publish(noMeta, filepath.Join(t.TempDir(), "out"), landed, baseline.Tree{}); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("Publish without the counters' meta file: %v", err)
	}
	noProfile := handmade(t, nil)
	if err := os.Remove(filepath.Join(noProfile, baseline.EntriesDir, "go-acceptance-packages", baseline.ProfileFile)); err != nil {
		t.Fatal(err)
	}
	if err := baseline.Expand(t.Context(), noProfile, filepath.Join(t.TempDir(), "cover"), layout(nil)); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("Expand without a profile entry's profile: %v", err)
	}
	for name, content := range map[string]string{
		"an empty profile":          "",
		"a profile of mode set":     "mode: set\nexample.com/cov/a/a.go:3.20,5.2 1 1\n",
		"no mode line":              "example.com/cov/a/a.go:3.20,5.2 1 1\n",
		"a line that is no block":   "mode: atomic\nexample.com/cov/a/a.go 1 1\n",
		"a count that is no number": "mode: atomic\nexample.com/cov/a/a.go:3.20,5.2 1 x\n",
	} {
		dir := handmade(t, nil)
		writeFile(t, filepath.Join(dir, baseline.EntriesDir, "unit", "x", baseline.ProfileFile), content)
		writeFile(t, filepath.Join(dir, baseline.File), `{"schema": 3, "commit": "`+first+`", "entries": {`+
			`"go-acceptance-packages": {"kind": "profile", "commit": "`+first+`"}, "unit/x": {"kind": "profile", "commit": "`+first+`"}}}`)
		if err := baseline.Expand(t.Context(), dir, filepath.Join(t.TempDir(), "cover"), layout(nil)); !errors.Is(err, baseline.ErrBaseline) {
			t.Errorf("Expand of %s: %v", name, err)
		}
	}
	lost := baseline.Layout{Changed: func(context.Context, string) ([]string, error) { return nil, errors.New("bad object") }}
	if err := baseline.Expand(t.Context(), handmade(t, nil), filepath.Join(t.TempDir(), "cover"), lost); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("Expand of a commit the checkout lacks: %v", err)
	}
	noEntry := handmade(t, nil)
	if err := os.RemoveAll(filepath.Join(noEntry, baseline.EntriesDir, "go-acceptance-packages")); err != nil {
		t.Fatal(err)
	}
	if err := baseline.Publish(noEntry, filepath.Join(t.TempDir(), "out"), landed, baseline.Tree{}); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("Publish without an entry's directory: %v", err)
	}
	full := t.TempDir()
	writeFile(t, filepath.Join(full, "x"), "")
	if err := baseline.Publish(whole, full, landed, baseline.Tree{}); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("Publish into a full directory: %v", err)
	}
	file := filepath.Join(t.TempDir(), "file")
	writeFile(t, file, "")
	if err := baseline.Publish(whole, filepath.Join(file, "out"), landed, baseline.Tree{}); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("Publish below a file: %v", err)
	}

	// A stale meta file nothing names goes with the merge.
	stale := handmade(t, map[string][]string{"capability-profile/local-machine/product-feature-acceptance/core": {"covcounters.ab.1.2"}}, "ab", "cd")
	run := t.TempDir()
	writeFile(t, filepath.Join(run, "cover-local-machine-go-acceptance-packages", baseline.ProfileFile), profile)
	out := filepath.Join(t.TempDir(), "out")
	if _, err := baseline.Merge(t.Context(), options(stale, run, second, out, baseline.Tree{ParallelJobPartitions: corePartition})); err != nil {
		t.Fatal(err)
	}
	metas, err := os.ReadDir(filepath.Join(out, baseline.MetaDir))
	if err != nil || len(metas) != 1 || metas[0].Name() != "covmeta.ab" {
		t.Errorf("meta files after the merge: %v, %v", metas, err)
	}
	if _, err := baseline.Merge(
		t.Context(),
		options(noMeta, run, second, filepath.Join(t.TempDir(), "out"), baseline.Tree{ParallelJobPartitions: corePartition}),
	); !errors.Is(
		err,
		baseline.ErrBaseline,
	) {
		t.Errorf("Merge of a base without the counters' meta file: %v", err)
	}
}

func TestUnitFetchRefusesAnArchiveThatNamesAFileTwice(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for range 2 {
		w, err := zw.Create(baseline.File)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := baseline.Fetch(t.Context(), artifactGH(landed, buf.Bytes()), baseline.Tree{}, landed, filepath.Join(t.TempDir(), "base")); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("an archive naming %s twice: %v", baseline.File, err)
	}
	full := t.TempDir()
	writeFile(t, filepath.Join(full, "x"), "")
	if err := baseline.Fetch(t.Context(), artifactGH(landed, buf.Bytes()), baseline.Tree{}, landed, full); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("Fetch into a full directory: %v", err)
	}
}

// A feature recorded before a change to package a holds a's function at
// its old lines, uncovered; the tree under test has it two lines lower,
// covered by this run's feature. The old block is a statement the tree
// no longer has, and Expand leaves it out.
func TestUnitExpandDropsTheBlocksOfFilesChangedSinceAnEntrysCommit(t *testing.T) {
	old := coverBinary(t)
	module := testModule(t)
	writeFile(t, filepath.Join(module, "a", "a.go"),
		"// Package a is one package a run covers.\npackage a\n\n\n\n// Run returns the package name.\nfunc Run() string { return \"a\" }\n")
	current := coverBinaryFrom(t, module)

	tree := baseline.Tree{ParallelJobPartitions: corePartition}
	run := t.TempDir()
	core := filepath.Join(run, "cover-local-machine-product-feature-acceptance-core")
	runCovered(t, old, core, "c")
	runCovered(t, old, filepath.Join(core, "server"), "b")
	base := filepath.Join(t.TempDir(), "base")
	if _, err := baseline.Merge(t.Context(), options("", run, first, base, tree)); err != nil {
		t.Fatal(err)
	}
	run = t.TempDir()
	core = filepath.Join(run, "cover-local-machine-product-feature-acceptance-core")
	runCovered(t, current, core, "c")
	runCovered(t, current, filepath.Join(core, "server"), "a")
	out := filepath.Join(t.TempDir(), "out")
	if _, err := baseline.Merge(t.Context(), options(base, run, second, out, tree)); err != nil {
		t.Fatal(err)
	}

	stale := filepath.Join(t.TempDir(), "cover")
	if err := baseline.Expand(t.Context(), out, stale, layout(nil)); err != nil {
		t.Fatal(err)
	}
	if got := blocks(t, filepath.Join(stale, filepath.FromSlash(baseline.ExpandedProfile)), "example.com/cov/a/a.go"); len(got) != 2 {
		t.Fatalf("without the changed files, a.go's blocks = %v; want the old uncovered one beside the new", got)
	}
	cover := filepath.Join(t.TempDir(), "cover")
	if err := baseline.Expand(t.Context(), out, cover, layout(map[string][]string{first: {"a/a.go"}})); err != nil {
		t.Fatal(err)
	}
	expanded := filepath.Join(cover, filepath.FromSlash(baseline.ExpandedProfile))
	if got := blocks(t, expanded, "example.com/cov/a/a.go"); len(got) != 1 || !strings.HasPrefix(got[0], "example.com/cov/a/a.go:7.") ||
		strings.HasSuffix(got[0], " 0") {
		t.Errorf("a.go's blocks = %v; want this run's alone, covered", got)
	}
	if got := profiled(t, expanded); !slices.Equal(got, []string{"example.com/cov", "example.com/cov/a", "example.com/cov/b", "example.com/cov/c"}) {
		t.Errorf("the expanded profile covers %v; want the kept feature's b beside this run's a", got)
	}
}

// A run of some of a parallel job partition's features covers less
// through the test binary and the shared processes than main's run of all
// of them: main's parallel job partition entry stays as a part while it covers a block the newer entries
// lack, and goes once they cover all of it, or once each block it alone
// covers is of a file changed since its commit.
func TestUnitASuiteKeepsItsEarlierPartsWhileTheyCoverWhatTheNewerLack(t *testing.T) {
	bin := coverBinary(t)
	tree := baseline.Tree{ParallelJobPartitions: corePartition}
	partition := func(shared ...string) string {
		run := t.TempDir()
		core := filepath.Join(run, "cover-local-machine-product-feature-acceptance-core")
		runCovered(t, bin, filepath.Join(core, "server"), "a")
		runCovered(t, bin, filepath.Join(core, "shared"), shared...)
		return run
	}
	merge := func(base, run, commit string, l baseline.Layout) (string, *baseline.Report) {
		out := filepath.Join(t.TempDir(), "out")
		o := options(base, run, commit, out, tree)
		o.Layout = l
		r, err := baseline.Merge(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		return out, r
	}
	full, _ := merge("", partition("b", "c"), first, layout(nil))
	narrow, r := merge(full, partition("b"), second, layout(nil))
	if !slices.Equal(r.Kept, []string{"capability-profile/local-machine/product-feature-acceptance/core@" + first}) || len(r.Superseded) != 0 {
		t.Fatalf("after a narrower run: %+v", r)
	}
	both := []string{"capability-profile/local-machine/product-feature-acceptance/core@" + first, "capability-profile/local-machine/product-feature-acceptance/core@" + second}
	if _, r := merge(narrow, partition("b", "c"), landed, layout(nil)); !slices.Equal(slices.Sorted(slices.Values(r.Superseded)), both) || len(r.Kept) != 0 {
		t.Errorf("after a full run: %+v", r)
	}
	// Only the full run covered package c and main's branch for it.
	changed := layout(map[string][]string{first: {"c/c.go", "main.go"}})
	if _, r := merge(narrow, partition("b"), landed, changed); !slices.Equal(slices.Sorted(slices.Values(r.Superseded)), both) || len(r.Kept) != 0 {
		t.Errorf("after c and main changed: %+v", r)
	}
	if b, err := baseline.Load(narrow); err != nil || b.Entries["capability-profile/local-machine/product-feature-acceptance/core@"+first].Commit != first {
		t.Errorf("the narrow baseline = %+v, %v", b, err)
	}
	lost := layout(nil)
	lost.Changed = func(context.Context, string) ([]string, error) { return nil, errors.New("bad object") }
	if _, err := baseline.Merge(t.Context(), baseline.Options{
		Layout: lost, Base: full, Run: partition("b"), Commit: second, Output: t.TempDir(), Tree: tree,
	}); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("a part whose commit the checkout lacks: %v", err)
	}
	dir := handmade(t, nil)
	writeFile(t, filepath.Join(dir, baseline.File), `{"schema": 3, "commit": "`+first+`", "entries": {`+
		`"capability-profile/local-machine/product-feature-acceptance/core@`+second+`": {"kind": "covdata", "commit": "`+first+`"}}}`)
	if _, err := baseline.Load(dir); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("a part naming another commit than its own: %v", err)
	}
	writeFile(t, filepath.Join(dir, baseline.File), `{"schema": 3, "commit": "`+first+`", "entries": {`+
		`"go-acceptance-packages@`+first+`": {"kind": "profile", "commit": "`+first+`"}}}`)
	if _, err := baseline.Load(dir); !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("a part of no entry: %v", err)
	}
}

// A commit without a record is refused with ErrNoBaseline, which a caller
// tells from a failed lookup, and never served an ancestor's baseline.
func TestUnitFetchRefusesACommitWithoutARecord(t *testing.T) {
	err := baseline.Fetch(t.Context(), artifactGH(first, nil), baseline.Tree{}, landed, filepath.Join(t.TempDir(), "base"))
	if !errors.Is(err, baseline.ErrNoBaseline) || !errors.Is(err, selection.ErrNoRecord) || errors.Is(err, baseline.ErrBaseline) ||
		!strings.Contains(err.Error(), "no record of "+landed+": no pull-request run tested its tree") {
		t.Errorf("fetch of a commit without a record = %v; want ErrNoBaseline naming %s", err, landed)
	}
	failing := func(context.Context, ...string) ([]byte, error) { return nil, errors.New("HTTP 502") }
	err = baseline.Fetch(t.Context(), failing, baseline.Tree{}, landed, filepath.Join(t.TempDir(), "base"))
	if errors.Is(err, baseline.ErrNoBaseline) || !errors.Is(err, baseline.ErrBaseline) {
		t.Errorf("fetch with an API error = %v; want ErrBaseline, not ErrNoBaseline", err)
	}
}

// Before the publish workflow finishes, the landed pull request's run's
// baseline is the commit's: Fetch rekeys it from the merge commit the run
// tested to the commit, as baseline publish does, keeping the commits of
// entries older runs recorded.
func TestUnitFetchRekeysTheLandedRunsBaseline(t *testing.T) {
	merge, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	index := `{"schema": 3, "commit": "` + merge + `", "entries": {` +
		`"go-acceptance-packages": {"kind": "profile", "commit": "` + merge + `"},` +
		`"unit/linux": {"kind": "profile", "commit": "` + first + `"}}}`
	zipped := archive(t, map[string]string{
		baseline.File: index, "entries/go-acceptance-packages/coverage.out": profile, "entries/unit/linux/coverage.out": profile,
	})
	paths := map[string]string{
		"git/commits/" + landed:        `{"tree":{"sha":"t"}}`,
		"git/commits/" + merge:         `{"tree":{"sha":"t"}}`,
		"commits/" + landed + "/pulls": `[{"number":4,"merged_at":"2026-12-01T00:00:00Z"}]`,
		"pulls/4":                      `{"head":{"sha":"` + head + `"}}`,
		"actions/workflows/" + selection.GateWorkflow + "/runs?event=pull_request&status=success&head_sha=" + head + "&per_page=20": `{"workflow_runs":[{"id":10,"run_number":1,"run_attempt":1,"conclusion":"success"}]}`,
		"actions/runs/10/artifacts?per_page=100&page=1": `{"artifacts":[` +
			`{"id":23,"name":"` + selection.SelectionArtifact + `","expired":false},` +
			`{"id":21,"name":"` + selection.ArtifactPrefix + merge + `","expired":false},` +
			`{"id":22,"name":"` + selection.BaselinePrefix + merge + `","expired":false}]}`,
	}
	selected := merge
	gh := func(ctx context.Context, args ...string) ([]byte, error) {
		path := strings.TrimPrefix(args[len(args)-1], "repos/{owner}/{repo}/")
		if body, ok := paths[path]; ok {
			return []byte(body), nil
		}
		switch path {
		case "actions/artifacts/22/zip":
			return zipped, nil
		case "actions/artifacts/23/zip":
			return archive(t, map[string]string{selection.SelectionFile: `{"head":"` + selected + `","records":{"coverage":true,"reads":true}}`}), nil
		}
		return artifactGH(first, nil)(ctx, args...)
	}
	out := filepath.Join(t.TempDir(), "base")
	if err := baseline.Fetch(t.Context(), gh, baseline.Tree{}, landed, out); err != nil {
		t.Fatal(err)
	}
	b, err := baseline.Load(out)
	if err != nil || b.Commit != landed || b.Entries["go-acceptance-packages"].Commit != landed || b.Entries["unit/linux"].Commit != first {
		t.Errorf("fetched = %+v, %v; want the baseline of %s, the run's entry rekeyed and the older one kept", b, err, landed)
	}
	if err := baseline.Check(out, landed); err != nil {
		t.Errorf("the fetched baseline does not read back: %v", err)
	}
	paths["actions/runs/10/artifacts?per_page=100&page=1"] = strings.ReplaceAll(paths["actions/runs/10/artifacts?per_page=100&page=1"], merge, second)
	paths["git/commits/"+second] = `{"tree":{"sha":"t"}}`
	selected = second
	err = baseline.Fetch(t.Context(), func(ctx context.Context, args ...string) ([]byte, error) {
		if strings.HasSuffix(args[len(args)-1], "/22/zip") {
			return zipped, nil
		}
		return gh(ctx, args...)
	}, baseline.Tree{}, landed, filepath.Join(t.TempDir(), "base"))
	if !errors.Is(err, baseline.ErrBaseline) || !strings.Contains(err.Error(), "is the baseline of commit "+merge) {
		t.Errorf("a landed baseline of another merge commit: %v", err)
	}
}

// The vcs-provider-integration run's merge replaces that capability
// profile's entry and keeps main's as a part, so it reads the files changed since
// that part's commit. A checkout without that commit fails the merge
// partway, after the entries and meta files are written and before
// baseline.json is; Check refuses what is left, and with the history the
// merge's baseline passes it.
func TestUnitCheckRefusesWhatAMergeThatCannotReadAPartsHistoryLeaves(t *testing.T) {
	bin := coverBinary(t)
	tree := baseline.Tree{CapabilityProfiles: []string{"local-machine/vcs-provider-integration"}, ParallelJobPartitions: corePartition}
	lab := func() string {
		run := t.TempDir()
		runCovered(t, bin, filepath.Join(run, "cover-local-machine-vcs-provider-integration", "cover-local-machine-vcs-provider-integration-github", "source", "coverage"), "a")
		runCovered(
			t,
			bin,
			filepath.Join(run, "cover-local-machine-vcs-provider-integration", "cover-local-machine-vcs-provider-integration-azure-devops", "source", "coverage"),
			"b",
		)
		return run
	}
	main := filepath.Join(t.TempDir(), "main")
	if _, err := baseline.Merge(t.Context(), options("", lab(), first, main, tree)); err != nil {
		t.Fatal(err)
	}

	shallow := layout(nil)
	shallow.Changed = func(_ context.Context, commit string) ([]string, error) {
		if commit == first {
			return nil, errors.New("fatal: bad object " + commit)
		}
		return nil, nil
	}
	partial := filepath.Join(t.TempDir(), "partial")
	o := options(main, lab(), second, partial, tree)
	o.Layout = shallow
	if _, err := baseline.Merge(t.Context(), o); !errors.Is(err, baseline.ErrBaseline) || !strings.Contains(err.Error(), first) {
		t.Fatalf("merge without the part's commit = %v; want ErrBaseline naming %s", err, first)
	}
	left, err := os.ReadDir(partial)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(left))
	for _, e := range left {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{baseline.EntriesDir, baseline.MetaDir}) {
		t.Fatalf("the failed merge left %v; want the entries and meta an upload would publish", names)
	}
	if err := baseline.Check(partial, second); !errors.Is(err, baseline.ErrBaseline) || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Check of what the failed merge left = %v; want ErrBaseline for the missing %s", err, baseline.File)
	}

	merged := filepath.Join(t.TempDir(), "merged")
	r, err := baseline.Merge(t.Context(), options(main, lab(), second, merged, tree))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Ran, []string{"capability-profile/local-machine/vcs-provider-integration"}) {
		t.Errorf("the merge ran %v; want vcs-provider-integration's entry", r.Ran)
	}
	if err := baseline.Check(merged, second); err != nil {
		t.Errorf("Check of the merged baseline: %v", err)
	}
	if b, err := baseline.Load(merged); err != nil || b.Entries["capability-profile/local-machine/vcs-provider-integration"].Commit != second {
		t.Errorf("the merged baseline = %+v, %v; want vcs-provider-integration's entry at %s", b, err, second)
	}
	if err := baseline.Check(merged, first); !errors.Is(err, baseline.ErrBaseline) || !strings.Contains(err.Error(), first) {
		t.Errorf("Check for another commit = %v", err)
	}
}

func TestUnitCheckRefusesABaselineMissingAFileAGateReads(t *testing.T) {
	if err := baseline.Check(
		handmade(t, map[string][]string{"capability-profile/local-machine/product-feature-acceptance/core": {"covcounters.ab.1.2", "README"}}, "ab"),
		first,
	); err != nil {
		t.Errorf("Check of a whole baseline: %v", err)
	}
	noMeta := handmade(t, map[string][]string{"capability-profile/local-machine/product-feature-acceptance/core": {"covcounters.ab.1.2"}})
	if err := baseline.Check(
		noMeta,
		first,
	); !errors.Is(err, baseline.ErrBaseline) ||
		!strings.Contains(err.Error(), "capability-profile/local-machine/product-feature-acceptance/core") {
		t.Errorf("Check without the counters' meta file: %v", err)
	}
	noProfile := handmade(t, nil)
	if err := os.Remove(filepath.Join(noProfile, baseline.EntriesDir, "go-acceptance-packages", baseline.ProfileFile)); err != nil {
		t.Fatal(err)
	}
	if err := baseline.Check(noProfile, first); !errors.Is(err, baseline.ErrBaseline) || !strings.Contains(err.Error(), "go-acceptance-packages") {
		t.Errorf("Check without a profile entry's profile: %v", err)
	}
	noEntry := handmade(t, map[string][]string{"capability-profile/local-machine/product-feature-acceptance/core": {"covcounters.ab.1.2"}}, "ab")
	if err := os.RemoveAll(filepath.Join(noEntry, baseline.EntriesDir, "capability-profile", "local-machine", "product-feature-acceptance", "core")); err != nil {
		t.Fatal(err)
	}
	if err := baseline.Check(
		noEntry,
		first,
	); !errors.Is(err, baseline.ErrBaseline) ||
		!strings.Contains(err.Error(), "capability-profile/local-machine/product-feature-acceptance/core") {
		t.Errorf("Check without a covdata entry's directory: %v", err)
	}
}

// Every GOCOVERDIR of a parallel job partition's artifact, at its top or
// below, as any subprocess of its run writes it, makes the one entry of
// that parallel job partition, as a capability profile's artifact does;
// no entry is named for a feature.
func TestUnitCollectMakesOneEntryPerParallelJobPartition(t *testing.T) {
	bin := coverBinary(t)
	run := t.TempDir()
	core := filepath.Join(run, "cover-local-machine-product-feature-acceptance-core")
	runCovered(t, bin, core, "a")
	runCovered(t, bin, filepath.Join(core, "server"), "b")
	runCovered(t, bin, filepath.Join(core, "worker", "nested"), "c")
	collected, err := baseline.Collect(run, baseline.Tree{ParallelJobPartitions: corePartition})
	if err != nil {
		t.Fatal(err)
	}
	const entry = "capability-profile/local-machine/product-feature-acceptance/core"
	if names := slices.Sorted(maps.Keys(collected)); !slices.Equal(names, []string{entry}) {
		t.Fatalf("Collect = %v; want the one entry %s", names, entry)
	}
	out := filepath.Join(t.TempDir(), "out")
	if _, err := baseline.Merge(t.Context(), options("", run, first, out, baseline.Tree{ParallelJobPartitions: corePartition})); err != nil {
		t.Fatal(err)
	}
	b, err := baseline.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	for name := range b.Entries {
		if strings.HasPrefix(name, "feature/") {
			t.Errorf("the baseline holds the feature entry %s", name)
		}
	}
	if got := covered(t, filepath.Join(out, baseline.EntriesDir, filepath.FromSlash(entry)), filepath.Join(out, baseline.MetaDir)); !slices.Equal(got,
		[]string{"example.com/cov", "example.com/cov/a", "example.com/cov/b", "example.com/cov/c"}) {
		t.Errorf("%s covers %v; want every GOCOVERDIR of the artifact", entry, got)
	}
}

// A managed cloud platform run's artifact, the coverage one capability
// profile collected from the deployment, replaces that capability
// profile's entry alone; the entries of the hosting environment's other
// capability profiles stay as main recorded them.
func TestUnitACloudProfileIsItsOwnBaselineEntry(t *testing.T) {
	bin := coverBinary(t)
	tree := baseline.Tree{CapabilityProfiles: []string{"aws/cross-cloud-workers", "aws/second"}}
	run := t.TempDir()
	runCovered(t, bin, filepath.Join(run, "cover-aws-cross-cloud-workers", "server"), "a")
	runCovered(t, bin, filepath.Join(run, "cover-aws-second"), "b")
	base := filepath.Join(t.TempDir(), "base")
	if _, err := baseline.Merge(t.Context(), options("", run, first, base, tree)); err != nil {
		t.Fatal(err)
	}

	run = t.TempDir()
	runCovered(t, bin, filepath.Join(run, "cover-aws-second"), "b")
	collected, err := baseline.Collect(run, tree)
	if err != nil {
		t.Fatal(err)
	}
	const entry = "capability-profile/aws/second"
	if names := slices.Sorted(maps.Keys(collected)); !slices.Equal(names, []string{entry}) {
		t.Fatalf("Collect = %v; want the one entry %s", names, entry)
	}
	out := filepath.Join(t.TempDir(), "out")
	r, err := baseline.Merge(t.Context(), options(base, run, second, out, tree))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Ran, []string{entry}) || !slices.Equal(r.Kept, []string{"capability-profile/aws/cross-cloud-workers"}) || len(r.Dropped) != 0 ||
		!slices.Equal(r.Superseded, []string{entry + "@" + first}) {
		t.Fatalf("merge = %+v", r)
	}
	b, err := baseline.Load(out)
	if err != nil {
		t.Fatal(err)
	}
	if b.Entries[entry].Commit != second || b.Entries["capability-profile/aws/cross-cloud-workers"].Commit != first {
		t.Errorf("baseline = %+v", b)
	}
	for name, want := range map[string][]string{
		entry: {"example.com/cov", "example.com/cov/b"},
		"capability-profile/aws/cross-cloud-workers": {"example.com/cov", "example.com/cov/a"},
	} {
		if got := covered(t, filepath.Join(out, baseline.EntriesDir, filepath.FromSlash(name)), filepath.Join(out, baseline.MetaDir)); !slices.Equal(got, want) {
			t.Errorf("%s covers %v; want %v", name, got, want)
		}
	}
}
