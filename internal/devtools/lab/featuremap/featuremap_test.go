package featuremap_test

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/featuremap"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

const commit = "0123456789abcdef0123456789abcdef01234567"

// coverBinary builds testdata/cov with coverage of its packages a, b and c,
// from a copy made through repofiles, so Go's test cache keys the tests
// on its files, which only the go build it starts reads otherwise.
func coverBinary(t *testing.T) string {
	t.Helper()
	module := filepath.Join(t.TempDir(), "module")
	if err := os.CopyFS(module, repofiles.FS(t, filepath.Join(repofiles.Root(t), "internal", "devtools", "lab", "featuremap", "testdata", "cov"))); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "cov")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.CommandContext(t.Context(), "go", "build", "-cover", "-covermode=atomic",
		"-coverpkg=example.com/cov/...", "-o", bin, ".")
	build.Dir = module
	build.Env = append(os.Environ(), "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build testdata/cov: %v\n%s", err, out)
	}
	return bin
}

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

func profile(t *testing.T, dir string) []string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "profile.txt")
	cmd := exec.CommandContext(t.Context(), "go", "tool", "covdata", "textfmt", "-i="+dir, "-o="+file)
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("covdata textfmt: %v\n%s", err, out)
	}
	raw, err := repofiles.Read(t, file)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	sort.Strings(lines)
	return lines
}

func recorder() featuremap.Recorder {
	return featuremap.Recorder{Commands: command.Exec{}, Go: "go"}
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

func TestUnitRecordMapsEachFeatureAndKeepsTheCoverageOfAnUnrecordedRun(t *testing.T) {
	bin := coverBinary(t)
	plain := t.TempDir()
	runCovered(t, bin, plain, "c")
	runCovered(t, bin, plain, "a", "b")
	runCovered(t, bin, plain, "b")
	runCovered(t, bin, plain, "c")

	cover := filepath.Join(t.TempDir(), "accept")
	runCovered(t, bin, cover, "c")
	runCovered(t, bin, filepath.Join(cover, featuremap.FeatureCoverDir, "features", "stacks", "stack_create.feature"), "a", "b")
	runCovered(t, bin, filepath.Join(cover, featuremap.FeatureCoverDir, "features", "auth", "sessions.feature"), "b")
	runCovered(t, bin, filepath.Join(cover, featuremap.SharedCoverDir), "c")
	if err := os.MkdirAll(filepath.Join(cover, featuremap.FeatureCoverDir, "features", "auth", "idle.feature"), 0o750); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(cover, featuremap.FeatureStepsFile), `{
		"features/stacks/stack_create.feature": ["example.com/steps/stacks", "example.com/steps/api"],
		"features/auth/sessions.feature": ["example.com/steps/auth"],
		"features/auth/idle.feature": ["example.com/steps/auth"]
	}`)

	file := filepath.Join(t.TempDir(), selection.FeaturesFile)
	m, err := recorder().Record(t.Context(), cover, commit, file)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]selection.Feature{
		"features/stacks/stack_create.feature": {
			Packages: []string{"example.com/cov", "example.com/cov/a", "example.com/cov/b", "example.com/cov/c"},
			Steps:    []string{"example.com/steps/api", "example.com/steps/stacks"},
		},
		"features/auth/sessions.feature": {
			Packages: []string{"example.com/cov", "example.com/cov/b", "example.com/cov/c"},
			Steps:    []string{"example.com/steps/auth"},
		},
		"features/auth/idle.feature": {
			Packages: []string{"example.com/cov", "example.com/cov/c"},
			Steps:    []string{"example.com/steps/auth"},
		},
	}
	assertFeatures(t, m, want)
	written, err := featuremap.Read(file)
	if err != nil {
		t.Fatal(err)
	}
	assertFeatures(t, written, want)
	dirs := []string{
		cover,
		filepath.Join(cover, featuremap.FeatureCoverDir, "features", "stacks", "stack_create.feature"),
		filepath.Join(cover, featuremap.FeatureCoverDir, "features", "auth", "sessions.feature"),
		filepath.Join(cover, featuremap.SharedCoverDir),
	}
	if got, want := profile(t, strings.Join(dirs, ",")), profile(t, plain); !slices.Equal(got, want) {
		t.Errorf("the recorded run's coverage differs from the unrecorded run's:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func assertFeatures(t *testing.T, m *selection.Features, want map[string]selection.Feature) {
	t.Helper()
	if m.Schema != selection.Schema || m.Commit != commit || len(m.Features) != len(want) {
		t.Fatalf("map = %+v, want %d features at %s", m, len(want), commit)
	}
	for name, w := range want {
		got := m.Features[name]
		if !slices.Equal(got.Packages, w.Packages) || !slices.Equal(got.Steps, w.Steps) {
			t.Errorf("%s = %+v, want %+v", name, got, w)
		}
	}
}

func TestUnitMapCreditsAFeatureWithoutStepsRecordAndNoSharedProcess(t *testing.T) {
	bin := coverBinary(t)
	cover := t.TempDir()
	runCovered(t, bin, filepath.Join(cover, featuremap.FeatureCoverDir, "features", "a.feature"), "a")
	writeFile(t, filepath.Join(cover, featuremap.FeatureStepsFile), `{}`)
	m, err := recorder().Map(t.Context(), cover, commit)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Features["features/a.feature"]; !slices.Equal(got.Packages, []string{"example.com/cov", "example.com/cov/a"}) || got.Steps == nil || len(got.Steps) != 0 {
		t.Errorf("features/a.feature = %+v", got)
	}
}

func TestUnitMapRefusesAnIncompleteRecord(t *testing.T) {
	cover := t.TempDir()
	if _, err := recorder().Map(t.Context(), cover, commit); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Map without %s = %v, want ErrRecord", featuremap.FeatureStepsFile, err)
	}
	writeFile(t, filepath.Join(cover, featuremap.FeatureStepsFile), `[`)
	if _, err := recorder().Map(t.Context(), cover, commit); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Map of an undecodable steps record = %v, want ErrRecord", err)
	}
	writeFile(t, filepath.Join(cover, featuremap.FeatureStepsFile), `{"features/a.feature": []}`)
	if _, err := recorder().Map(t.Context(), cover, "HEAD"); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Map at a commit that is no hash = %v, want ErrRecord", err)
	}
	writeFile(t, filepath.Join(cover, featuremap.FeatureStepsFile), `{"../a.feature": []}`)
	if _, err := recorder().Map(t.Context(), cover, commit); !errors.Is(err, selection.ErrMaps) {
		t.Errorf("Map of a feature outside test/acceptance = %v, want ErrMaps", err)
	}
}

// commands answers every command with exit status code and stderr.
type commands struct {
	code   int
	stderr string
	specs  []command.Spec
}

func (c *commands) Start(s command.Spec) (command.Process, error) {
	c.specs = append(c.specs, s)
	if s.Stderr != nil {
		_, _ = io.WriteString(s.Stderr, c.stderr)
	}
	p := &process{done: make(chan struct{})}
	if c.code != 0 {
		p.err = &command.ExitError{Code: c.code}
	}
	close(p.done)
	return p, nil
}

type process struct {
	done chan struct{}
	err  error
}

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

func TestUnitCovdataFailuresFailTheRecord(t *testing.T) {
	cover := t.TempDir()
	writeFile(t, filepath.Join(cover, featuremap.FeatureCoverDir, "features", "a.feature", "covmeta.1"), "")
	writeFile(t, filepath.Join(cover, featuremap.FeatureStepsFile), `{"features/a.feature": []}`)
	failing := featuremap.Recorder{Commands: &commands{code: 1, stderr: "bad counters"}, Go: "go"}
	if _, err := failing.Map(context.Background(), cover, commit); !errors.Is(err, featuremap.ErrRecord) || !strings.Contains(err.Error(), "bad counters") {
		t.Errorf("Map with a failing textfmt = %v", err)
	}
	if _, err := failing.Record(context.Background(), cover, commit, filepath.Join(t.TempDir(), "features.json")); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Record with a failing textfmt = %v", err)
	}
	silent := featuremap.Recorder{Commands: &commands{}, Go: "go"}
	if _, err := silent.Covered(context.Background(), filepath.Join(cover, featuremap.FeatureCoverDir, "features", "a.feature")); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Covered without the profile textfmt writes = %v, want ErrRecord", err)
	}
}

func TestUnitRecordFailsToWriteIntoAMissingDirectory(t *testing.T) {
	cover := t.TempDir()
	writeFile(t, filepath.Join(cover, featuremap.FeatureStepsFile), `{"features/a.feature": []}`)
	file := filepath.Join(t.TempDir(), "missing", "features.json")
	if _, err := recorder().Record(t.Context(), cover, commit, file); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Record into a missing directory = %v, want ErrRecord", err)
	}
}

func TestUnitRanPackagesReadsOnlyCountedBlocks(t *testing.T) {
	cover := t.TempDir()
	dir := filepath.Join(cover, "fake")
	writeFile(t, filepath.Join(dir, "covmeta.1"), "")
	for name, tc := range map[string]struct {
		profile string
		want    []string
		fails   bool
	}{
		"counted and not": {profile: "mode: atomic\nexample.com/x/a.go:1.1,2.2 1 3\nexample.com/y/b.go:1.1,2.2 1 0\n\n", want: []string{"example.com/x"}},
		"wrong fields":    {profile: "mode: atomic\nexample.com/x/a.go:1.1,2.2 1\n", fails: true},
		"no colon":        {profile: "mode: atomic\nexample.com/x/a.go 1 1\n", fails: true},
		"line too long":   {profile: strings.Repeat("x", 2*1024*1024), fails: true},
	} {
		fake := featuremap.Recorder{Commands: profileWriter(tc.profile), Go: "go"}
		got, err := fake.Covered(t.Context(), dir)
		if tc.fails {
			if !errors.Is(err, featuremap.ErrRecord) {
				t.Errorf("%s: Covered = %v, %v; want ErrRecord", name, got, err)
			}
			continue
		}
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: Covered = %v, %v; want %v", name, got, err, tc.want)
		}
	}
}

// profileWriter answers covdata textfmt by writing profile to its -o file.
type profileWriter string

func (p profileWriter) Start(s command.Spec) (command.Process, error) {
	for _, a := range s.Args {
		if file, ok := strings.CutPrefix(a, "-o="); ok {
			if err := os.WriteFile(file, []byte(p), 0o600); err != nil {
				return nil, err
			}
		}
	}
	proc := &process{done: make(chan struct{})}
	close(proc.done)
	return proc, nil
}

// A deployed suite's servers write their own GOCOVERDIRs below the run's
// cover directory; the suite's entry covers what ran in any of them.
func TestUnitRecordSuiteCoversEveryGOCOVERDIRBelowTheRun(t *testing.T) {
	bin := coverBinary(t)
	cover := filepath.Join(t.TempDir(), "coverage")
	runCovered(t, bin, filepath.Join(cover, "server"), "a")
	runCovered(t, bin, filepath.Join(cover, "workers", "pod-1"), "b")
	if err := os.MkdirAll(filepath.Join(cover, "empty"), 0o750); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), selection.FeaturesFile)
	m, err := recorder().RecordCapabilityProfile(t.Context(), cover, "local-machine/kubernetes-worker-execution", commit, file)
	if err != nil {
		t.Fatal(err)
	}
	written, err := featuremap.Read(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, got := range []*selection.Features{m, written} {
		k := got.CapabilityProfiles["local-machine/kubernetes-worker-execution"]
		if got.Commit != commit || len(got.Features) != 0 || len(got.CapabilityProfiles) != 1 || k.Commit != commit ||
			!slices.Equal(k.Packages, []string{"example.com/cov", "example.com/cov/a", "example.com/cov/b"}) {
			t.Errorf("suite map = %+v", got)
		}
	}
	if _, err := recorder().RecordCapabilityProfile(t.Context(), filepath.Join(cover, "empty"), "local-machine/kubernetes-worker-execution", commit, file); !errors.Is(
		err,
		featuremap.ErrRecord,
	) ||
		!strings.Contains(err.Error(), "covered no package") {
		t.Errorf("a run without coverage = %v", err)
	}
	failing := featuremap.Recorder{Commands: &commands{code: 1, stderr: "bad counters"}, Go: "go"}
	if _, err := failing.RecordCapabilityProfile(t.Context(), cover, "local-machine/kubernetes-worker-execution", commit, file); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("a failing covdata = %v", err)
	}
	if _, err := recorder().RecordCapabilityProfile(t.Context(), cover, "local-machine/kubernetes-worker-execution", commit, filepath.Join(t.TempDir(), "none", "x.json")); !errors.Is(
		err,
		featuremap.ErrRecord,
	) {
		t.Errorf("an unwritable map = %v", err)
	}
	if dirs, err := featuremap.CoverDirs(filepath.Join(cover, "missing")); err != nil || len(dirs) != 0 {
		t.Errorf("CoverDirs of a missing directory = %v, %v", dirs, err)
	}
}

func TestUnitCoveredIsEmptyWithoutCoverage(t *testing.T) {
	got, err := recorder().Covered(t.Context(), filepath.Join(t.TempDir(), "missing"))
	if err != nil || len(got) != 0 {
		t.Errorf("Covered of a missing directory = %v, %v", got, err)
	}
	file := filepath.Join(t.TempDir(), "file")
	writeFile(t, file, "")
	if _, err := recorder().Covered(t.Context(), file); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Covered of a file = %v, want ErrRecord", err)
	}
}

func TestUnitJoinUnionsThePartitionsMaps(t *testing.T) {
	terraform := &selection.Features{Schema: selection.Schema, Commit: commit, Features: map[string]selection.Feature{
		"features/state/backend.feature": {Packages: []string{"p/state", "p/runs"}, Steps: []string{"s/state"}},
		"features/stacks/a.feature":      {Packages: []string{"p/stacks"}, Steps: []string{"s/stacks"}},
	}}
	runs := &selection.Features{Schema: selection.Schema, Commit: commit, Features: map[string]selection.Feature{
		"features/state/backend.feature": {Packages: []string{"p/runs", "p/workers"}, Steps: []string{"s/workers", "s/state"}},
	}}
	got, err := featuremap.Join(terraform, runs)
	if err != nil {
		t.Fatal(err)
	}
	backend := got.Features["features/state/backend.feature"]
	if !slices.Equal(backend.Packages, []string{"p/runs", "p/state", "p/workers"}) || !slices.Equal(backend.Steps, []string{"s/state", "s/workers"}) {
		t.Errorf("joined backend.feature = %+v", backend)
	}
	if a := got.Features["features/stacks/a.feature"]; !slices.Equal(a.Packages, []string{"p/stacks"}) {
		t.Errorf("joined a.feature = %+v", a)
	}
	other := &selection.Features{Schema: selection.Schema, Commit: strings.Repeat("f", 40), Features: map[string]selection.Feature{}}
	if _, err := featuremap.Join(terraform, other); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Join of two commits = %v, want ErrRecord", err)
	}
	if _, err := featuremap.Join(); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Join of nothing = %v, want ErrRecord", err)
	}
	bad := &selection.Features{Schema: selection.Schema, Commit: commit, Features: map[string]selection.Feature{"a.txt": {}}}
	if _, err := featuremap.Join(bad); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Join of a map naming no .feature = %v, want ErrRecord", err)
	}
}

// Write gives a suite without a commit the map's.
func TestUnitWriteGivesASuiteTheMapsCommit(t *testing.T) {
	file := filepath.Join(t.TempDir(), selection.FeaturesFile)
	m := &selection.Features{
		Schema: selection.Schema, Commit: commit, Features: map[string]selection.Feature{},
		CapabilityProfiles: map[string]selection.CapabilityProfile{"local-machine/kubernetes-worker-execution": {Packages: []string{"p"}}},
	}
	if err := featuremap.Write(file, m); err != nil {
		t.Fatal(err)
	}
	if got, err := featuremap.Read(file); err != nil || got.CapabilityProfiles["local-machine/kubernetes-worker-execution"].Commit != commit {
		t.Errorf("written = %+v, %v", got, err)
	}
}

func TestUnitJoinUnionsTheSuitesMaps(t *testing.T) {
	first := &selection.Features{
		Schema: selection.Schema, Commit: commit, Features: map[string]selection.Feature{},
		CapabilityProfiles: map[string]selection.CapabilityProfile{"local-machine/kubernetes-worker-execution": {Packages: []string{"p/b", "p/a"}}},
	}
	second := &selection.Features{
		Schema:   selection.Schema,
		Commit:   commit,
		Features: map[string]selection.Feature{},
		CapabilityProfiles: map[string]selection.CapabilityProfile{
			"local-machine/kubernetes-worker-execution": {Packages: []string{"p/c"}},
			"local-machine/policy-workflows":            {Packages: []string{"p/p"}},
		},
	}
	got, err := featuremap.Join(first, second)
	if err != nil {
		t.Fatal(err)
	}
	if k, p := got.CapabilityProfiles["local-machine/kubernetes-worker-execution"], got.CapabilityProfiles["local-machine/policy-workflows"]; !slices.Equal(
		k.Packages,
		[]string{"p/a", "p/b", "p/c"},
	) ||
		k.Commit != commit ||
		!slices.Equal(p.Packages, []string{"p/p"}) {
		t.Errorf("joined suites = %+v", got.CapabilityProfiles)
	}
	empty := &selection.Features{
		Schema: selection.Schema, Commit: commit, Features: map[string]selection.Feature{},
		CapabilityProfiles: map[string]selection.CapabilityProfile{"local-machine/kubernetes-worker-execution": {Packages: []string{}}},
	}
	if _, err := featuremap.Join(
		empty,
	); !errors.Is(err, featuremap.ErrRecord) ||
		!strings.Contains(err.Error(), "suite local-machine/kubernetes-worker-execution covers no package") {
		t.Errorf("Join of an empty suite = %v", err)
	}
	misnamed := &selection.Features{
		Schema: selection.Schema, Commit: commit, Features: map[string]selection.Feature{},
		CapabilityProfiles: map[string]selection.CapabilityProfile{"Kube/rnetes": {Packages: []string{"p"}}},
	}
	if _, err := featuremap.Join(misnamed); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Join of a misnamed suite = %v", err)
	}
}

func TestUnitReadRefusesAnInvalidMap(t *testing.T) {
	dir := t.TempDir()
	if _, err := featuremap.Read(filepath.Join(dir, "missing.json")); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Read of a missing file = %v, want ErrRecord", err)
	}
	file := filepath.Join(dir, "features.json")
	writeFile(t, file, `{"schema": 2}`)
	if _, err := featuremap.Read(file); !errors.Is(err, selection.ErrMaps) {
		t.Errorf("Read of schema 2 = %v, want ErrMaps", err)
	}
	if err := featuremap.Write(file, &selection.Features{Schema: selection.Schema, Commit: "x"}); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Write of an invalid map = %v, want ErrRecord", err)
	}
}
