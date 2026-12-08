package acceptancerun_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/featuremap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localtestcontainers"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

const revision = "0123456789abcdef0123456789abcdef01234567"

// passed is a cucumber report of one feature whose scenario passed.
const passed = `[{"uri": "features/auth/sessions_unavailable.feature", "elements": [
  {"type": "background", "steps": [{"result": {"status": "passed"}}]},
  {"type": "scenario", "steps": [{"result": {"status": "passed"}}, {"result": {"status": "passed"}}]}]}]`

// goTest answers git and go list, and runs go test by writing report as
// its cucumber report and exiting with code.
func goTest(report string, code int) *commands {
	return &commands{answer: func(s command.Spec, out io.Writer) int {
		switch {
		case slices.Contains(s.Args, "rev-parse"):
			_, _ = io.WriteString(out, revision+"\n")
		case slices.Contains(s.Args, "status"):
			_, _ = io.WriteString(out, " M go.mod\n")
		case slices.Contains(s.Args, "list"):
			_, _ = io.WriteString(out, "v1.23.0\n")
		case s.Args[0] == "test":
			_, _ = io.WriteString(out, "ok  \tgithub.com/weaveplatform/infraweave/test/acceptance\n")
			if report == "" {
				return code
			}
			file := env(&s, acceptancerun.EnvCucumber)
			if file == "" {
				file = filepath.Join(strings.TrimPrefix(s.Args[len(s.Args)-1], "-test.gocoverdir="), acceptancerun.CucumberFile)
			}
			if err := os.WriteFile(file, []byte(report), 0o600); err != nil {
				panic(err)
			}
			return code
		}
		return 0
	}}
}

func newRun(t *testing.T, id string) (acceptancerun.Options, *bytes.Buffer) {
	t.Helper()
	var progress bytes.Buffer
	return acceptancerun.Options{Suite: suiteNamed(t, id), Root: t.TempDir(), Directory: t.TempDir(), Environ: inherited}, &progress
}

// newPartitionRun runs product-feature-acceptance's parallel job partition
// partition.
func newPartitionRun(t *testing.T, partition string) (acceptancerun.Options, *bytes.Buffer) {
	t.Helper()
	o, progress := newRun(t, "local-machine/product-feature-acceptance")
	o.ParallelJobPartition = partition
	return o, progress
}

func labOf(c *commands, out io.Writer, progress *bytes.Buffer) acceptancerun.Lab {
	return acceptancerun.Lab{Commands: c, Go: "go", Git: "git", Out: out, Progress: evidence.NewProgress(progress, &evidence.Redactor{})}
}

func readResult(t *testing.T, dir string) journal.Result {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(dir, journal.ResultFile))
	if err != nil {
		t.Fatal(err)
	}
	var r journal.Result
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestUnitAContainersRunWritesMakesLayoutAndResult(t *testing.T) {
	o, progress := newPartitionRun(t, "identity")
	stale := filepath.Join(o.Root, "cover", "accept", "covcounters.stale")
	if err := os.MkdirAll(filepath.Dir(stale), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := goTest(passed, 0)
	var out bytes.Buffer
	result, err := labOf(c, &out, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("cover/accept kept an earlier run's counters: %v", err)
	}
	if _, err := os.Stat(filepath.Join(o.Root, "cover", "accept", acceptancerun.CucumberFile)); err != nil {
		t.Errorf("cucumber.json is not in cover/accept: %v", err)
	}
	log, err := repofiles.Read(t, filepath.Join(o.Directory, evidence.Directory, acceptancerun.LogFile))
	if err != nil || !strings.Contains(string(log), "ok  \tgithub.com") || out.String() != string(log) {
		t.Errorf("acceptance.log %q (%v); streamed %q", log, err, out.String())
	}
	if got := readResult(t, o.Directory); !got.Passed || got.CapabilityProfile != "local-machine/product-feature-acceptance" || got.Revision != revision || !got.Dirty ||
		got.Run == nil || got.ParallelJobPartition != "identity" || got.OPA != "v1.23.0" || got.Images["postgres_image"] != deps.ImagePostgres ||
		got.Census == nil || got.GherkinFeatureScenarios != 1 || got.Steps != 2 || got.Cleanup != nil {
		t.Errorf("result.json = %+v", got)
	}
	if result.Error != "" || !strings.Contains(progress.String(), "local-machine/product-feature-acceptance TestAccFeatures passed after") {
		t.Errorf("result %+v; progress %q", result, progress.String())
	}
	if test := c.test(); test == nil || test.Dir != o.Root || test.Path != "go" {
		t.Errorf("go test ran as %+v", test)
	}
}

func TestUnitAFailedTestFailsTheRun(t *testing.T) {
	o, progress := newPartitionRun(t, "core")
	_, err := labOf(goTest(passed, 1), nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o)
	if !errors.Is(err, acceptancerun.ErrFailed) {
		t.Fatalf("Run = %v", err)
	}
	if got := readResult(t, o.Directory); got.Passed || !strings.Contains(got.Error, "acceptance failed") || got.Census != nil {
		t.Errorf("result.json = %+v", got)
	}
	if !strings.Contains(progress.String(), "local-machine/product-feature-acceptance TestAccFeatures failed after") {
		t.Errorf("progress %q", progress.String())
	}
}

func TestUnitAContainersRunFailsOnASkippedOrUndefinedStep(t *testing.T) {
	for _, status := range []string{"skipped", "undefined"} {
		o, progress := newPartitionRun(t, "core")
		report := strings.Replace(passed, `"passed"}}]}]}]`, `"`+status+`"}}]}]}]`, 1)
		if _, err := labOf(goTest(report, 0), nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o); !errors.Is(err, acceptancerun.ErrCensus) {
			t.Errorf("a %s step: %v", status, err)
		}
	}
}

func TestUnitAContainersRunFailsWithoutAScenario(t *testing.T) {
	o, progress := newPartitionRun(t, "core")
	if _, err := labOf(goTest(`[]`, 0), nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o); !errors.Is(err, acceptancerun.ErrCensus) {
		t.Errorf("Run = %v", err)
	}
}

func TestUnitListedFeaturesMustBeAllThatRan(t *testing.T) {
	o, progress := newPartitionRun(t, "identity")
	o.Features = []string{"features/auth/api_keys_unavailable.feature"}
	_, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o)
	if !errors.Is(err, acceptancerun.ErrCensus) || !strings.Contains(err.Error(), "features/auth/sessions_unavailable.feature ran") {
		t.Errorf("Run = %v", err)
	}
}

func TestUnitEveryListedFeatureMustRun(t *testing.T) {
	o, progress := newPartitionRun(t, "identity")
	o.Features = []string{"features/auth/sessions_unavailable.feature", "features/auth/api_keys_unavailable.feature"}
	_, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o)
	if !errors.Is(err, acceptancerun.ErrCensus) || !strings.Contains(err.Error(), "lists features/auth/api_keys_unavailable.feature, and none") {
		t.Errorf("Run = %v", err)
	}
	o, progress = newPartitionRun(t, "identity")
	o.Features = []string{"features/auth/sessions_unavailable.feature", "features/auth/api_keys_unavailable.feature"}
	o.Tags = "@narrowed"
	if _, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o); err != nil {
		t.Errorf("a tag-narrowed run of listed features = %v", err)
	}
}

// clean makes c answer git status with a clean working tree.
func clean(c *commands) *commands {
	answer := c.answer
	c.answer = func(s command.Spec, out io.Writer) int {
		if slices.Contains(s.Args, "status") {
			return 0
		}
		return answer(s, out)
	}
	return c
}

func TestUnitARecordedRunRefusesADirtyWorkingTree(t *testing.T) {
	o, progress := newPartitionRun(t, "identity")
	o.RecordFeatures = true
	c := goTest(passed, 0)
	_, err := labOf(c, nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o)
	if !errors.Is(err, acceptancerun.ErrOptions) || !strings.Contains(err.Error(), "the working tree changes go.mod") {
		t.Errorf("Run = %v", err)
	}
	if c.test() != nil {
		t.Error("go test ran on a dirty working tree")
	}
}

func TestUnitARecordedRunWritesTheFeatureMapBesideItsResult(t *testing.T) {
	o, progress := newPartitionRun(t, "identity")
	o.RecordFeatures = true
	c := clean(goTest(passed, 0))
	answer := c.answer
	c.answer = func(s command.Spec, out io.Writer) int {
		if s.Args[0] == "test" {
			cover := strings.TrimPrefix(s.Args[len(s.Args)-1], "-test.gocoverdir=")
			steps := `{"features/auth/sessions_unavailable.feature": ["example.com/steps/auth"]}`
			if err := os.WriteFile(filepath.Join(cover, featuremap.FeatureStepsFile), []byte(steps), 0o600); err != nil {
				panic(err)
			}
		}
		return answer(s, out)
	}
	if _, err := labOf(c, nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o); err != nil {
		t.Fatal(err)
	}
	m, err := featuremap.Read(filepath.Join(o.Directory, selection.FeaturesFile))
	if err != nil {
		t.Fatal(err)
	}
	if f, ok := m.Features["features/auth/sessions_unavailable.feature"]; m.Commit != revision || !ok || !slices.Equal(f.Steps, []string{"example.com/steps/auth"}) {
		t.Errorf("features.json = %+v", m)
	}
	if _, err := os.Stat(filepath.Join(o.Root, "cover", "accept", featuremap.FeatureStepsFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the steps record remains in cover/accept: %v", err)
	}
	if !strings.Contains(progress.String(), "recorded 1 features in") {
		t.Errorf("progress %q", progress.String())
	}
}

func TestUnitARecordedRunWithoutItsStepsRecordFails(t *testing.T) {
	o, progress := newPartitionRun(t, "identity")
	o.RecordFeatures = true
	if _, err := labOf(clean(goTest(passed, 0)), nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Run = %v, want ErrRecord", err)
	}
}

// packagesGo answers go list with two packages, each of whose go test
// writes a profile and exits with the code codes gives its name; any
// other go test exits fresh.
func packagesGo(codes map[string]int, fresh int) *commands {
	pass := goTest("", 0)
	return &commands{answer: func(s command.Spec, out io.Writer) int {
		switch {
		case len(s.Args) == 2 && s.Args[0] == "list":
			_, _ = io.WriteString(out, "example.com/m/a\nexample.com/m/b\n")
			return 0
		case s.Args[0] != "test":
			return pass.answer(s, out)
		}
		for _, a := range s.Args {
			if profile, ok := strings.CutPrefix(a, "-coverprofile="); ok {
				pkg := s.Args[len(s.Args)-1]
				if err := os.WriteFile(profile, []byte("mode: atomic\n"+pkg+"/x.go:1.1,2.2 1 1\n"), 0o600); err != nil {
					panic(err)
				}
				_, _ = io.WriteString(out, "ok  \t"+pkg+"\t(cached)\n")
				return codes[pkg]
			}
		}
		return fresh
	}}
}

func TestUnitTheNativeSuiteRunsEachPackageOnTheCacheAndReadsNoCucumberReport(t *testing.T) {
	o, progress := newRun(t, "local-machine/go-acceptance-packages")
	c := packagesGo(nil, 0)
	if _, err := labOf(c, nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o); err != nil {
		t.Fatal(err)
	}
	test := c.test()
	if test == nil || slices.Contains(test.Args, "-count=1") || !slices.ContainsFunc(test.Args, func(a string) bool {
		return strings.HasPrefix(a, "-coverprofile=")
	}) {
		t.Errorf("go test ran as %+v", test)
	}
	raw, err := repofiles.Read(t, filepath.Join(o.Root, filepath.FromSlash(acceptancerun.CoverNative), acceptancerun.ProfileFile))
	if err != nil || strings.Count(string(raw), "x.go") != 2 {
		t.Errorf("profile %s: %v", raw, err)
	}
	if !strings.Contains(progress.String(), "2 packages, 2 replayed from the cache, 0 failed") {
		t.Errorf("progress %q", progress.String())
	}
	if got := readResult(t, o.Directory); !got.Passed || got.Census != nil || got.Features != "" {
		t.Errorf("result.json = %+v", got)
	}
}

func TestUnitAFailedNativePackageOrFIPSCryptoModeCheckFailsTheRun(t *testing.T) {
	for name, tc := range map[string]struct {
		codes map[string]int
		fresh int
		runs  int
	}{
		"a package":   {codes: map[string]int{"example.com/m/b": 1}, runs: 2},
		"crypto mode": {fresh: 1, runs: 3},
	} {
		t.Run(name, func(t *testing.T) {
			o, progress := newRun(t, "local-machine/go-acceptance-packages")
			o.FIPS = true
			c := packagesGo(tc.codes, tc.fresh)
			if _, err := labOf(c, nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o); !errors.Is(err, acceptancerun.ErrFailed) {
				t.Errorf("Run = %v, want ErrFailed", err)
			}
			var tests [][]string
			for _, s := range c.specs {
				if s.Args[0] == "test" {
					tests = append(tests, s.Args)
				}
			}
			if len(tests) != tc.runs {
				t.Errorf("go test ran %d times: %v", len(tests), tests)
			}
		})
	}
	o, progress := newRun(t, "local-machine/go-acceptance-packages")
	o.FIPS = true
	c := packagesGo(nil, 0)
	if _, err := labOf(c, nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o); err != nil {
		t.Fatal(err)
	}
	last := c.specs[len(c.specs)-1]
	if !slices.Equal(last.Args[:6], []string{"test", "-count=1", "-timeout", "60m", "-run", "^" + acceptancerun.CryptoMode + "$"}) ||
		!strings.HasSuffix(filepath.ToSlash(last.Args[len(last.Args)-1]), "/cover/go-acceptance-packages") || env(&last, "GODEBUG") != "fips140=only" {
		t.Errorf("the crypto mode check ran as %v with %v", last.Args, last.Env)
	}
}

func TestUnitANativeRunWhoseGoListFailsIsNoTestFailure(t *testing.T) {
	o, progress := newRun(t, "local-machine/go-acceptance-packages")
	c := goTest("", 0)
	list := c.answer
	c.answer = func(s command.Spec, out io.Writer) int {
		if len(s.Args) == 2 && s.Args[0] == "list" {
			return 1
		}
		return list(s, out)
	}
	_, err := labOf(c, nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o)
	if err == nil || errors.Is(err, acceptancerun.ErrFailed) || !strings.Contains(err.Error(), "go list ./...") {
		t.Errorf("Run = %v", err)
	}
}

func servicesManifest(t *testing.T) deployment.Manifest {
	t.Helper()
	raw, err := repofiles.Read(t, "test/lab/deployment/testdata/manifest-services.json")
	if err != nil {
		t.Fatal(err)
	}
	d, err := deployment.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	return *d
}

func TestUnitALabRunHandsOverItsManifestAndCleansUp(t *testing.T) {
	o, progress := newRun(t, "local-machine/policy-workflows")
	p := &lab{manifest: servicesManifest(t), owned: true, terraform: "1.17.2"}
	c := goTest(passed, 0)
	if _, err := labOf(c, nil, progress).Run(t.Context(), p, o); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(o.Directory, acceptancerun.ManifestFile)
	if test := c.test(); env(test, deployment.EnvManifest) != manifest || !slices.Contains(test.Args, "^TestE2EFeatures$") {
		t.Errorf("go test ran as %+v", test)
	}
	d, err := deployment.Read(manifest)
	if runtime.GOOS == "windows" {
		if !errors.Is(err, deployment.ErrManifest) {
			t.Errorf("Windows has no owner-only mode, yet the manifest was read: %v", err)
		}
	} else if err != nil || d.Owner != p.manifest.Owner {
		t.Errorf("manifest %+v, %v", d, err)
	}
	if !slices.Equal(p.steps, []string{"preflight", "up", "attach", "down"}) {
		t.Errorf("steps %v", p.steps)
	}
	got := readResult(t, o.Directory)
	var cleanup journal.Cleanup
	if !got.Passed || got.TerraformVersion != "1.17.2" || got.Cleanup == nil || json.Unmarshal(*got.Cleanup, &cleanup) != nil || !cleanup.Passed {
		t.Errorf("result.json = %+v", got)
	}
}

// A lab run's servers are not the harness's subprocesses, so a recorded
// lab run writes the suite's entry: every package any GOCOVERDIR below the
// run's coverage covered.
func TestUnitARecordedLabRunWritesTheSuitesEntry(t *testing.T) {
	o, progress := newRun(t, "local-machine/policy-workflows")
	o.RecordFeatures = true
	c := clean(goTest(passed, 0))
	answer := c.answer
	c.answer = func(s command.Spec, out io.Writer) int {
		switch {
		case s.Args[0] == "test":
			server := filepath.Join(o.Directory, acceptancerun.CoverProvisioned, "server")
			if err := os.MkdirAll(server, 0o750); err != nil {
				panic(err)
			}
			if err := os.WriteFile(filepath.Join(server, "covmeta.1"), nil, 0o600); err != nil {
				panic(err)
			}
		case len(s.Args) > 2 && s.Args[1] == "covdata":
			profile := strings.TrimPrefix(s.Args[len(s.Args)-1], "-o=")
			if err := os.WriteFile(profile, []byte("mode: set\nexample.com/policies/eval.go:1.1,2.2 1 1\n"), 0o600); err != nil {
				panic(err)
			}
			return 0
		}
		return answer(s, out)
	}
	if _, err := labOf(c, nil, progress).Run(t.Context(), &lab{manifest: servicesManifest(t), owned: true}, o); err != nil {
		t.Fatal(err)
	}
	m, err := featuremap.Read(filepath.Join(o.Directory, selection.FeaturesFile))
	if err != nil {
		t.Fatal(err)
	}
	if e := m.CapabilityProfiles["local-machine/policy-workflows"]; m.Commit != revision || len(m.Features) != 0 || !slices.Equal(e.Packages, []string{"example.com/policies"}) {
		t.Errorf("features.json = %+v", m)
	}
	if !strings.Contains(progress.String(), "recorded suite local-machine/policy-workflows covering 1 packages in") {
		t.Errorf("progress %q", progress.String())
	}
	o, progress = newRun(t, "local-machine/policy-workflows")
	o.RecordFeatures = true
	if _, err := labOf(clean(goTest(passed, 0)), nil, progress).Run(t.Context(), &lab{manifest: servicesManifest(t), owned: true}, o); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("a recorded lab run without coverage = %v, want ErrRecord", err)
	}
}

func TestUnitAFinisherFinishesAfterPassingScenariosAndBeforeDown(t *testing.T) {
	o, progress := newRun(t, "local-machine/policy-workflows")
	p := &finishing{lab: &lab{manifest: servicesManifest(t), owned: true}}
	if _, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), p, o); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.steps, []string{"preflight", "up", "attach", "finish", "down"}) {
		t.Errorf("steps %v", p.steps)
	}
	o, progress = newRun(t, "local-machine/policy-workflows")
	p = &finishing{lab: &lab{manifest: servicesManifest(t), owned: true, fail: "finish"}}
	if _, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), p, o); !errors.Is(err, errStep) || !strings.Contains(err.Error(), "finish on") {
		t.Errorf("a failed finish = %v", err)
	}
	if !slices.Equal(p.steps, []string{"preflight", "up", "attach", "finish", "diagnostics", "down"}) {
		t.Errorf("steps %v", p.steps)
	}
	o, progress = newRun(t, "local-machine/policy-workflows")
	p = &finishing{lab: &lab{manifest: servicesManifest(t), owned: true}}
	if _, err := labOf(goTest(passed, 1), nil, progress).Run(t.Context(), p, o); err == nil {
		t.Fatal("a failed test passed")
	}
	if slices.Contains(p.steps, "finish") {
		t.Errorf("failed scenarios were finished before Down: %v", p.steps)
	}
}

func TestUnitALabRunNeedsEveryStepPassed(t *testing.T) {
	o, progress := newRun(t, "local-machine/policy-workflows")
	p := &lab{manifest: servicesManifest(t), owned: true}
	skipped := strings.Replace(passed, `"passed"}}]}]}]`, `"skipped"}}]}]}]`, 1)
	_, err := labOf(goTest(skipped, 0), nil, progress).Run(t.Context(), p, o)
	if !errors.Is(err, acceptancerun.ErrCensus) || !strings.Contains(err.Error(), "1 of 2 steps passed") {
		t.Errorf("Run = %v", err)
	}
	if !slices.Equal(p.steps, []string{"preflight", "up", "attach", "diagnostics", "down"}) {
		t.Errorf("steps %v", p.steps)
	}
	for _, report := range []string{`[]`, `[{"uri": "f", "elements": [{"type": "scenario"}]}]`, `{`} {
		o, progress := newRun(t, "local-machine/policy-workflows")
		if _, err := labOf(goTest(report, 0), nil, progress).Run(t.Context(), &lab{manifest: servicesManifest(t), owned: true}, o); !errors.Is(err, acceptancerun.ErrCensus) {
			t.Errorf("report %s: %v", report, err)
		}
	}
}

func TestUnitPlatformFailuresAreRecorded(t *testing.T) {
	for _, tc := range []struct {
		fail  string
		owned bool
		steps []string
	}{
		{"preflight", true, []string{"preflight"}},
		{"up", true, []string{"preflight", "up", "diagnostics", "down"}},
		{"up", false, []string{"preflight", "up"}},
		{"attach", true, []string{"preflight", "up", "attach", "diagnostics", "down"}},
		{"down", true, []string{"preflight", "up", "attach", "down", "diagnostics"}},
	} {
		o, progress := newRun(t, "local-machine/policy-workflows")
		p := &lab{manifest: servicesManifest(t), owned: tc.owned, fail: tc.fail}
		_, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), p, o)
		if !errors.Is(err, errStep) || !slices.Equal(p.steps, tc.steps) {
			t.Errorf("%s failing: %v after %v; want %v", tc.fail, err, p.steps, tc.steps)
		}
		got := readResult(t, o.Directory)
		if got.Passed || tc.fail == "down" && got.CleanupError == "" || tc.fail != "down" && got.Error == "" {
			t.Errorf("%s failing: result.json = %+v", tc.fail, got)
		}
	}
}

func TestUnitAManifestTheSuiteCannotReadFailsTheRun(t *testing.T) {
	o, progress := newRun(t, "local-machine/policy-workflows")
	p := &lab{manifest: deployment.Manifest{Schema: deployment.Schema, CapabilityProfile: "local-machine/policy-workflows"}, owned: true}
	if _, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), p, o); !errors.Is(err, deployment.ErrManifest) {
		t.Errorf("Run = %v", err)
	}
	o, progress = newRun(t, "local-machine/policy-workflows")
	if _, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), &lab{}, o); !errors.Is(err, acceptancerun.ErrOptions) {
		t.Errorf("an infrastructure that hands over no manifest: %v", err)
	}
}

func TestUnitQueriesThatFailStopTheRun(t *testing.T) {
	for _, failing := range []string{"rev-parse", "status", "list"} {
		o, progress := newPartitionRun(t, "core")
		c := goTest(passed, 0)
		answer := c.answer
		c.answer = func(s command.Spec, out io.Writer) int {
			if slices.Contains(s.Args, failing) {
				return 128
			}
			return answer(s, out)
		}
		if _, err := labOf(c, nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o); !errors.Is(err, command.ErrExit) {
			t.Errorf("%s failing: %v", failing, err)
		}
	}
}

func TestUnitAnUnwritableRunDirectoryFailsTheRun(t *testing.T) {
	o, progress := newPartitionRun(t, "core")
	o.Directory = filepath.Join(o.Directory, "file")
	if err := os.WriteFile(o.Directory, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o); err == nil {
		t.Error("a run without its directory passed")
	}
	o, progress = newPartitionRun(t, "core")
	if err := os.WriteFile(filepath.Join(o.Root, "cover"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), localtestcontainers.Provisioner{}, o); err == nil {
		t.Error("a run without a coverage directory passed")
	}
}
