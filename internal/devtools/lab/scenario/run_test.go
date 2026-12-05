package scenario_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/containers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/featuremap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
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
			file := env(&s, scenario.EnvCucumber)
			if file == "" {
				file = filepath.Join(strings.TrimPrefix(s.Args[len(s.Args)-1], "-test.gocoverdir="), scenario.CucumberFile)
			}
			if err := os.WriteFile(file, []byte(report), 0o600); err != nil {
				panic(err)
			}
			return code
		}
		return 0
	}}
}

func newRun(t *testing.T, name string) (scenario.Options, *bytes.Buffer) {
	t.Helper()
	var progress bytes.Buffer
	return scenario.Options{Suite: suiteNamed(t, name), Root: t.TempDir(), Directory: t.TempDir(), Environ: inherited}, &progress
}

func labOf(c *commands, out io.Writer, progress *bytes.Buffer) scenario.Lab {
	return scenario.Lab{Commands: c, Go: "go", Git: "git", Out: out, Progress: evidence.NewProgress(progress, &evidence.Redactor{})}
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
	o, progress := newRun(t, "identity")
	stale := filepath.Join(o.Root, "cover", "accept", "covcounters.stale")
	if err := os.MkdirAll(filepath.Dir(stale), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := goTest(passed, 0)
	var out bytes.Buffer
	result, err := labOf(c, &out, progress).Run(t.Context(), containers.Platform{}, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("cover/accept kept an earlier run's counters: %v", err)
	}
	if _, err := os.Stat(filepath.Join(o.Root, "cover", "accept", scenario.CucumberFile)); err != nil {
		t.Errorf("cucumber.json is not in cover/accept: %v", err)
	}
	log, err := repofiles.Read(t, filepath.Join(o.Directory, evidence.Directory, scenario.LogFile))
	if err != nil || !strings.Contains(string(log), "ok  \tgithub.com") || out.String() != string(log) {
		t.Errorf("acceptance.log %q (%v); streamed %q", log, err, out.String())
	}
	if got := readResult(t, o.Directory); !got.Passed || got.Suite != "identity" || got.Revision != revision || !got.Dirty ||
		got.Run == nil || got.Partition != "identity" || got.OPA != "v1.23.0" || got.Images["postgres_image"] != deps.ImagePostgres ||
		got.Census == nil || got.Scenarios != 1 || got.Steps != 2 || got.Cleanup != nil {
		t.Errorf("result.json = %+v", got)
	}
	if result.Error != "" || !strings.Contains(progress.String(), "identity TestAccFeatures passed after") {
		t.Errorf("result %+v; progress %q", result, progress.String())
	}
	if test := c.test(); test == nil || test.Dir != o.Root || test.Path != "go" {
		t.Errorf("go test ran as %+v", test)
	}
}

func TestUnitAFailedTestFailsTheRun(t *testing.T) {
	o, progress := newRun(t, "core")
	_, err := labOf(goTest(passed, 1), nil, progress).Run(t.Context(), containers.Platform{}, o)
	if !errors.Is(err, scenario.ErrFailed) {
		t.Fatalf("Run = %v", err)
	}
	if got := readResult(t, o.Directory); got.Passed || !strings.Contains(got.Error, "acceptance failed") || got.Census != nil {
		t.Errorf("result.json = %+v", got)
	}
	if !strings.Contains(progress.String(), "core     TestAccFeatures failed after") {
		t.Errorf("progress %q", progress.String())
	}
}

func TestUnitAContainersRunFailsOnASkippedOrUndefinedStep(t *testing.T) {
	for _, status := range []string{"skipped", "undefined"} {
		o, progress := newRun(t, "core")
		report := strings.Replace(passed, `"passed"}}]}]}]`, `"`+status+`"}}]}]}]`, 1)
		if _, err := labOf(goTest(report, 0), nil, progress).Run(t.Context(), containers.Platform{}, o); !errors.Is(err, scenario.ErrCensus) {
			t.Errorf("a %s step: %v", status, err)
		}
	}
}

func TestUnitAContainersRunFailsWithoutAScenario(t *testing.T) {
	o, progress := newRun(t, "core")
	if _, err := labOf(goTest(`[]`, 0), nil, progress).Run(t.Context(), containers.Platform{}, o); !errors.Is(err, scenario.ErrCensus) {
		t.Errorf("Run = %v", err)
	}
}

func TestUnitListedFeaturesMustBeAllThatRan(t *testing.T) {
	o, progress := newRun(t, "identity")
	o.Features = []string{"features/auth/api_keys_unavailable.feature"}
	_, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), containers.Platform{}, o)
	if !errors.Is(err, scenario.ErrCensus) || !strings.Contains(err.Error(), "features/auth/sessions_unavailable.feature ran") {
		t.Errorf("Run = %v", err)
	}
}

func TestUnitEveryListedFeatureMustRun(t *testing.T) {
	o, progress := newRun(t, "identity")
	o.Features = []string{"features/auth/sessions_unavailable.feature", "features/auth/api_keys_unavailable.feature"}
	_, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), containers.Platform{}, o)
	if !errors.Is(err, scenario.ErrCensus) || !strings.Contains(err.Error(), "lists features/auth/api_keys_unavailable.feature, and none") {
		t.Errorf("Run = %v", err)
	}
	o, progress = newRun(t, "identity")
	o.Features = []string{"features/auth/sessions_unavailable.feature", "features/auth/api_keys_unavailable.feature"}
	o.Tags = "@narrowed"
	if _, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), containers.Platform{}, o); err != nil {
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
	o, progress := newRun(t, "identity")
	o.RecordFeatures = true
	c := goTest(passed, 0)
	_, err := labOf(c, nil, progress).Run(t.Context(), containers.Platform{}, o)
	if !errors.Is(err, scenario.ErrOptions) || !strings.Contains(err.Error(), "the working tree changes go.mod") {
		t.Errorf("Run = %v", err)
	}
	if c.test() != nil {
		t.Error("go test ran on a dirty working tree")
	}
}

func TestUnitARecordedRunWritesTheFeatureMapBesideItsResult(t *testing.T) {
	o, progress := newRun(t, "identity")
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
	if _, err := labOf(c, nil, progress).Run(t.Context(), containers.Platform{}, o); err != nil {
		t.Fatal(err)
	}
	m, err := featuremap.Read(filepath.Join(o.Directory, selection.FeaturesFile))
	if err != nil {
		t.Fatal(err)
	}
	if f, ok := m.Features["features/auth/sessions_unavailable.feature"]; m.Commit != revision || !ok || !slices.Equal(f.Steps, []string{"example.com/steps/auth"}) {
		t.Errorf("features.json = %+v", m)
	}
	if _, err := os.Stat(filepath.Join(o.Root, "cover", "accept", featuremap.FeatureStepsFile)); err != nil {
		t.Errorf("the steps record is missing from cover/accept: %v", err)
	}
	if !strings.Contains(progress.String(), "recorded 1 features in") {
		t.Errorf("progress %q", progress.String())
	}
}

func TestUnitARecordedRunWithoutItsStepsRecordFails(t *testing.T) {
	o, progress := newRun(t, "identity")
	o.RecordFeatures = true
	if _, err := labOf(clean(goTest(passed, 0)), nil, progress).Run(t.Context(), containers.Platform{}, o); !errors.Is(err, featuremap.ErrRecord) {
		t.Errorf("Run = %v, want ErrRecord", err)
	}
}

func TestUnitTheNativeSuiteReadsNoCucumberReport(t *testing.T) {
	o, progress := newRun(t, "native")
	c := goTest("", 0)
	if _, err := labOf(c, nil, progress).Run(t.Context(), containers.Platform{}, o); err != nil {
		t.Fatal(err)
	}
	if test := c.test(); test == nil || !slices.ContainsFunc(test.Args, func(arg string) bool {
		return strings.HasPrefix(arg, "-coverprofile=") && strings.HasSuffix(filepath.ToSlash(arg), "/cover/native/coverage.out")
	}) {
		t.Errorf("go test ran as %+v", test)
	}
	if got := readResult(t, o.Directory); !got.Passed || got.Census != nil || got.Features != "" {
		t.Errorf("result.json = %+v", got)
	}
}

func servicesManifest(t *testing.T) deployment.Deployment {
	t.Helper()
	raw, err := repofiles.Read(t, "test/lab/deployment/testdata/deployment-services.json")
	if err != nil {
		t.Fatal(err)
	}
	d, err := deployment.DecodeDeployment(raw)
	if err != nil {
		t.Fatal(err)
	}
	return *d
}

func TestUnitALabRunHandsOverItsManifestAndCleansUp(t *testing.T) {
	o, progress := newRun(t, "policies")
	p := &lab{manifest: servicesManifest(t), owned: true, terraform: "1.17.2"}
	c := goTest(passed, 0)
	if _, err := labOf(c, nil, progress).Run(t.Context(), p, o); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(o.Directory, scenario.ManifestFile)
	if test := c.test(); env(test, deployment.EnvLabManifest) != manifest || !slices.Contains(test.Args, "^TestE2EFeatures$") {
		t.Errorf("go test ran as %+v", test)
	}
	d, err := deployment.ReadDeployment(manifest)
	if runtime.GOOS == "windows" {
		if !errors.Is(err, deployment.ErrLab) {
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

func TestUnitVCSPhasesShareOneDeploymentAndRedactEvidence(t *testing.T) {
	o, progress := newRun(t, "vcs")
	o.Platform = suite.PlatformVCS
	o.Features = []string{"features/vcs/sources.feature", "features/vcs/webhooks.feature"}
	const secret = "fixture-private-token"
	o.Redactor = &evidence.Redactor{}
	o.Redactor.Secret(secret, "[redacted]")
	m := servicesManifest(t)
	m.Suite, m.DeployedOn = "vcs", suite.PlatformVCS
	m.VCS = &deployment.VCSLab{
		PublicURL: "https://hooks.example.test", WebhookListen: "127.0.0.1:8765",
		HookJournals: filepath.Join(o.Directory, "hooks"), TerraformRoot: o.Root,
	}
	p := &lab{manifest: m, owned: true}
	c := goTest("", 0)
	answer := c.answer
	var phases []string
	c.answer = func(spec command.Spec, out io.Writer) int {
		if spec.Path == "go" && spec.Args[0] == "test" {
			feature := env(&spec, scenario.EnvFeatures)
			phases = append(phases, feature)
			_, _ = io.WriteString(out, secret)
			report := strings.Replace(passed, "features/auth/sessions_unavailable.feature", feature, 1)
			report = strings.Replace(report, `"type": "scenario"`, `"type": "scenario", "name":"`+secret+`"`, 1)
			if err := os.WriteFile(env(&spec, scenario.EnvCucumber), []byte(report), 0o600); err != nil {
				t.Fatal(err)
			}
			return 0
		}
		return answer(spec, out)
	}
	var out bytes.Buffer
	result, err := labOf(c, &out, progress).Run(t.Context(), p, o)
	if err != nil || !result.Passed || result.Scenarios != 2 || result.Steps != 4 {
		t.Fatalf("phased result = %+v, %v", result, err)
	}
	if !slices.Equal(phases, o.Features) || !slices.Equal(p.steps, []string{"preflight", "up", "attach", "down"}) {
		t.Errorf("phases %v, platform steps %v", phases, p.steps)
	}
	if strings.Contains(out.String(), secret) || !strings.Contains(out.String(), "[redacted]") {
		t.Error("the scenario subprocess's private output reached the run's stream")
	}
	for _, name := range []string{"01-sources", "02-webhooks"} {
		phase := filepath.Join(o.Directory, "phases", name)
		for _, file := range []string{scenario.CucumberFile, scenario.LogFile} {
			body, err := repofiles.Read(t, filepath.Join(phase, evidence.Directory, file))
			if err != nil || strings.Contains(string(body), secret) || !strings.Contains(string(body), "[redacted]") {
				t.Errorf("%s %s was not scrubbed: %v", name, file, err)
			}
		}
		if _, err := os.Stat(filepath.Join(o.Directory, scenario.CoverLab, name)); err != nil {
			t.Errorf("%s coverage: %v", name, err)
		}
	}
}

func TestUnitALabRunNeedsEveryStepPassed(t *testing.T) {
	o, progress := newRun(t, "policies")
	p := &lab{manifest: servicesManifest(t), owned: true}
	skipped := strings.Replace(passed, `"passed"}}]}]}]`, `"skipped"}}]}]}]`, 1)
	_, err := labOf(goTest(skipped, 0), nil, progress).Run(t.Context(), p, o)
	if !errors.Is(err, scenario.ErrCensus) || !strings.Contains(err.Error(), "1 of 2 steps passed") {
		t.Errorf("Run = %v", err)
	}
	if !slices.Equal(p.steps, []string{"preflight", "up", "attach", "diagnostics", "down"}) {
		t.Errorf("steps %v", p.steps)
	}
	for _, report := range []string{`[]`, `[{"uri": "f", "elements": [{"type": "scenario"}]}]`, `{`} {
		o, progress := newRun(t, "policies")
		if _, err := labOf(goTest(report, 0), nil, progress).Run(t.Context(), &lab{manifest: servicesManifest(t), owned: true}, o); !errors.Is(err, scenario.ErrCensus) {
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
		o, progress := newRun(t, "policies")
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

func TestUnitInterruptedWorkerProvisioningStillRunsCleanup(t *testing.T) {
	t.Parallel()
	o, progress := newRun(t, "workers-aws")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	p := &interruptedPlatform{lab: lab{owned: true}, interrupt: cancel}
	commands := goTest("", 0)
	_, err := labOf(commands, nil, progress).Run(ctx, p, o)
	if !errors.Is(err, context.Canceled) || commands.test() != nil ||
		!slices.Equal(p.steps, []string{"preflight", "up", "diagnostics", "down"}) {
		t.Fatalf("interrupted worker run reached %v and returned %v", p.steps, err)
	}
	got := readResult(t, o.Directory)
	var cleanup journal.Cleanup
	if got.Passed || got.Cleanup == nil || json.Unmarshal(*got.Cleanup, &cleanup) != nil || !cleanup.Passed {
		t.Fatalf("worker run did not record its successful cleanup after interruption: %+v", got)
	}
}

type interruptedPlatform struct {
	lab
	interrupt context.CancelFunc
}

func (p *interruptedPlatform) Up(ctx context.Context, r platform.Run) (journal.Deployment, error) {
	j, err := p.lab.Up(ctx, r)
	p.interrupt()
	return j, errors.Join(err, ctx.Err())
}

func (p *interruptedPlatform) Down(ctx context.Context, r platform.Run) (journal.Cleanup, error) {
	if _, deadline := ctx.Deadline(); deadline || ctx.Err() != nil {
		return journal.Cleanup{}, errors.New("cleanup inherited the interrupted work context")
	}
	return p.lab.Down(ctx, r)
}

func TestUnitAManifestTheSuiteCannotReadFailsTheRun(t *testing.T) {
	o, progress := newRun(t, "policies")
	p := &lab{manifest: deployment.Deployment{Schema: deployment.DeploymentSchema, Suite: "policies"}, owned: true}
	if _, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), p, o); !errors.Is(err, deployment.ErrLab) {
		t.Errorf("Run = %v", err)
	}
	o, progress = newRun(t, "policies")
	if _, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), &lab{}, o); !errors.Is(err, scenario.ErrOptions) {
		t.Errorf("a lab platform that hands over no manifest: %v", err)
	}
}

func TestUnitQueriesThatFailStopTheRun(t *testing.T) {
	for _, failing := range []string{"rev-parse", "status", "list"} {
		o, progress := newRun(t, "core")
		c := goTest(passed, 0)
		answer := c.answer
		c.answer = func(s command.Spec, out io.Writer) int {
			if slices.Contains(s.Args, failing) {
				return 128
			}
			return answer(s, out)
		}
		if _, err := labOf(c, nil, progress).Run(t.Context(), containers.Platform{}, o); !errors.Is(err, command.ErrExit) {
			t.Errorf("%s failing: %v", failing, err)
		}
	}
}

func TestUnitAnUnwritableRunDirectoryFailsTheRun(t *testing.T) {
	o, progress := newRun(t, "core")
	o.Directory = filepath.Join(o.Directory, "file")
	if err := os.WriteFile(o.Directory, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), containers.Platform{}, o); err == nil {
		t.Error("a run without its directory passed")
	}
	o, progress = newRun(t, "core")
	if err := os.WriteFile(filepath.Join(o.Root, "cover"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := labOf(goTest(passed, 0), nil, progress).Run(t.Context(), containers.Platform{}, o); err == nil {
		t.Error("a run without a coverage directory passed")
	}
}
