package lab

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/containers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// fakeGo answers git and go list, and passes every go test with a report
// of one passed scenario.
type fakeGo struct {
	mu    sync.Mutex
	tests []command.Spec
}

func (f *fakeGo) Start(s command.Spec) (command.Process, error) {
	out := s.Stdout
	switch {
	case slices.Contains(s.Args, "rev-parse"):
		_, _ = io.WriteString(out, "0123456789abcdef0123456789abcdef01234567\n")
	case slices.Contains(s.Args, "list"):
		_, _ = io.WriteString(out, "v1.23.0\n")
	case s.Args[0] == "test":
		f.mu.Lock()
		f.tests = append(f.tests, s)
		f.mu.Unlock()
		_, _ = io.WriteString(out, "ok\n")
		cover, feature := strings.CutPrefix(s.Args[len(s.Args)-1], "-test.gocoverdir=")
		if !feature {
			return done{}, nil
		}
		report := `[{"uri": "features/a.feature", "elements": [{"type": "scenario", "steps": [{"result": {"status": "passed"}}]}]}]`
		if err := os.WriteFile(filepath.Join(cover, scenario.CucumberFile), []byte(report), 0o600); err != nil {
			return nil, err
		}
	}
	return done{}, nil
}

type done struct{}

func (done) Done() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}
func (done) Wait() error                                  { return nil }
func (done) Terminate(time.Duration, time.Duration) error { return nil }

// repository is a directory whose go.mod declares the module.
func repository(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("// the module\nmodule "+scenario.Module+"\n\ngo 1.27\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func labTools(t *testing.T, repo string) (tools, *fakeGo) {
	t.Helper()
	f := &fakeGo{}
	var r platform.Registry
	r.Register(suite.PlatformContainers, containers.Platform{})
	return tools{
		commands:  f,
		goTool:    "go",
		git:       "git",
		platforms: func(*Config, string) *platform.Registry { return &r },
		dir:       repo,
		environ:   func() []string { return []string{"PATH=/bin"} },
	}, f
}

func runWith(t *testing.T, tl tools, args ...string) (string, string, int) {
	t.Helper()
	root := newRoot(tl)
	var out, errOut bytes.Buffer
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&errOut)
	code := 0
	if err := root.ExecuteContext(context.Background()); err != nil {
		errOut.WriteString("infraweave-lab: " + err.Error())
		code = 1
	}
	return out.String(), errOut.String(), code
}

func TestUnitWorkerRunUsesTheManagedCloudInputs(t *testing.T) {
	tl, f := labTools(t, repository(t))
	_, errOut, code := runWith(t, tl, "run", "workers-multicloud",
		"--cloud-inputs", "aws=/private/one.json", "--cloud-inputs", "aws=/private/two.json")
	if code != 1 || !strings.Contains(errOut, "--cloud-inputs names the same cloud twice") || len(f.tests) != 0 {
		t.Fatalf("worker run with duplicate cloud inputs: %d %s", code, errOut)
	}
}

func TestUnitWorkerRunUsesAnOwnerDirectoryAndPreservesEarlierRuns(t *testing.T) {
	repo := repository(t)
	tl, fake := labTools(t, repo)
	const selected = "workers-multicloud"
	suiteDir := filepath.Join(repo, DefaultRunDirectory, selected)
	if err := os.MkdirAll(suiteDir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(suiteDir, journal.File)
	if err := os.WriteFile(legacy, []byte("legacy receipt"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"iw-lab-first-run", "iw-lab-second-run"} {
		_, errOut, code := runWith(t, tl, "run", selected, "--owner", owner)
		directory := filepath.Join(suiteDir, owner)
		if code != 1 || !strings.Contains(errOut, "preflight") || !strings.Contains(errOut, directory) {
			t.Fatalf("worker run should stop at the fake preflight: %d %s", code, errOut)
		}
		path := filepath.Join(directory, journal.ResultFile)
		if _, err := os.Stat(path); err != nil {
			t.Errorf("worker run did not keep its own result: %v", err)
		}
	}
	if content, err := repofiles.Read(t, legacy); err != nil || string(content) != "legacy receipt" {
		t.Errorf("worker run replaced an earlier receipt: %q (%v)", content, err)
	}
	if _, errOut, code := runWith(t, tl, "run", selected, "--owner", "iw-lab-first-run"); code != 1 ||
		!strings.Contains(errOut, "already exists") {
		t.Errorf("worker run reused its owner's directory: %d %s", code, errOut)
	}
	if _, errOut, code := runWith(t, tl, "run", selected, "--owner", "../unowned"); code != 1 ||
		!strings.Contains(errOut, "invalid deployment owner") {
		t.Errorf("worker run accepted an invalid owner: %d %s", code, errOut)
	}
	if len(fake.tests) != 0 {
		t.Fatal("the failed preflights ran scenario tests")
	}
}

func TestUnitDefaultCloudRunDirectoryCanOnlyBeReservedOnce(t *testing.T) {
	t.Parallel()
	repo, owner := t.TempDir(), journal.NewOwner()
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := cloudRunDirectory(repo, "", "objectstore-cloud", owner)
			errs <- err
		}()
	}
	first, second := <-errs, <-errs
	if first != nil {
		first, second = second, first
	}
	if first != nil || second == nil || !strings.Contains(second.Error(), "already exists") {
		t.Fatalf("default cloud run directory reservations got %v and %v", first, second)
	}
}

func TestUnitVCSMissingProviderPrerequisitesAreRecorded(t *testing.T) {
	tl, fake := labTools(t, repository(t))
	for _, tt := range []struct {
		provider, missing string
		skip              bool
	}{
		{provider: "github", missing: "VCS_GITHUB_ADMIN_TOKEN"},
		{provider: "bitbucket-dc", missing: "VCS_BITBUCKET_DC_LICENSE", skip: true},
	} {
		t.Run(tt.provider, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "vcs")
			out, errOut, exit := runWith(t, tl, "run", "vcs", "--provider", tt.provider,
				"--features", "features/vcs/sources.feature", "--directory", directory)
			if (exit == 0) != tt.skip || !strings.Contains(out, `"passed":false`) || !strings.Contains(out, tt.missing) {
				t.Fatalf("run exit %d, result %s, error %s", exit, out, errOut)
			}
			if strings.Contains(out, `"skipped":true`) != tt.skip {
				t.Errorf("run did not record the expected skip: %s", out)
			}
			if _, err := os.Stat(filepath.Join(directory, "deployment.json")); !os.IsNotExist(err) {
				t.Errorf("preflight unexpectedly started a deployment: %v", err)
			}
		})
	}
	if len(fake.tests) != 0 {
		t.Error("preflight invoked tests without the provider's credentials")
	}
}

func TestUnitVCSRunSelectsTheProvidersFeaturesInOrder(t *testing.T) {
	repo := repository(t)
	directory := filepath.Join(repo, "test", "acceptance", "features", "vcs")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"sources", "webhooks", "feedback", "other"} {
		provider := "gitlab"
		if file == "other" {
			provider = "github"
		}
		feature := "@vcs-lab @lab:" + provider + " @case:fixture\nFeature: " + file + "\nScenario: fixture\nGiven a fixture\n"
		if err := os.WriteFile(filepath.Join(directory, file+".feature"), []byte(feature), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tl, _ := labTools(t, repo)
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := catalog.Suite("vcs")
	if err != nil {
		t.Fatal(err)
	}
	o := scenario.Options{Suite: s, Platform: suite.PlatformVCS, Root: repo, Tags: "@case:fixture"}
	config := &Config{Run: RunSettings{Provider: "gitlab"}}
	p, err := tl.suitePlatform(config, &o)
	want := []string{"features/vcs/sources.feature", "features/vcs/webhooks.feature", "features/vcs/feedback.feature"}
	if err != nil || p == nil || !slices.Equal(o.Features, want) || o.Tags != "@lab:gitlab and (@case:fixture)" {
		t.Fatalf("VCS feature selection = %v, tags %q, error %v", o.Features, o.Tags, err)
	}
	o.Features, o.Tags = nil, "unterminated and"
	if _, err := tl.suitePlatform(config, &o); err == nil {
		t.Fatal("an invalid tag expression passed")
	}
}

func TestUnitVCSRunDirectoryPreservesEarlierRunState(t *testing.T) {
	repo := repository(t)
	first, err := runDirectory(repo, "", "vcs")
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(first, "state")
	if err := os.WriteFile(state, []byte("owned"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := runDirectory(repo, "", "vcs")
	if err != nil || second == first {
		t.Fatalf("second directory = %q, %v", second, err)
	}
	info, err := os.Stat(state)
	if err != nil || info.Size() != int64(len("owned")) {
		t.Fatalf("earlier run state changed: %v, %v", info, err)
	}
}

func TestUnitRunNativeDefaultsToAllPackages(t *testing.T) {
	tl, goTool := labTools(t, repository(t))
	if _, out, exit := runWith(t, tl, "run", "native"); exit != 0 {
		t.Fatalf("run native failed: %s", out)
	}
	if len(goTool.tests) != 1 {
		t.Fatalf("native suite started %d Go test commands", len(goTool.tests))
	}
	args := goTool.tests[0].Args
	if args[len(args)-1] != "./..." {
		t.Errorf("native suite ran go %q, want all packages", args)
	}
}

func TestUnitRunCoreAsMakeAcceptDoes(t *testing.T) {
	repo := repository(t)
	tl, f := labTools(t, filepath.Join(repo, "test"))
	if err := os.MkdirAll(tl.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out, errOut, code := runWith(t, tl, "run", "core", "--fips", "--stress", "--tags", "@op:viewer")
		if code != 0 || !strings.Contains(out, `"batch":"core"`) || !strings.Contains(errOut, "core     TestAccFeatures passed") {
			t.Fatalf("run core: %d\n%s\n%s", code, out, errOut)
		}
	}
	test := f.tests[len(f.tests)-1]
	for _, want := range []string{
		"INFRAWEAVE_ACCEPT_PARTITION=core", "INFRAWEAVE_ACCEPT_TAGS=@op:viewer", "INFRAWEAVE_ACCEPT_STRESS=" + scenario.DefaultStress,
		"GOFIPS140=certified", "GODEBUG=fips140=only", "PATH=/bin",
	} {
		if !slices.Contains(test.Env, want) {
			t.Errorf("go test's environment %v lacks %s", test.Env, want)
		}
	}
	if test.Dir != repo {
		t.Errorf("go test ran in %s; want the repository %s", test.Dir, repo)
	}
	for _, p := range []string{"cover/accept/cucumber.json", DefaultRunDirectory + "/core/result.json", DefaultRunDirectory + "/core/evidence/acceptance.log"} {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(p))); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestUnitRunSettingsComeFromTheFileAndEnvironment(t *testing.T) {
	repo := repository(t)
	tl, f := labTools(t, repo)
	config := filepath.Join(t.TempDir(), "lab.yaml")
	if err := os.WriteFile(config, []byte("run:\n  tags: '@op:file'\n  features: [features/auth/x.feature]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INFRAWEAVE_LAB_RUN_STRESS", "cpus=1")
	if out, errOut, code := runWith(t, tl, "run", "core", "--config", config, "--directory", filepath.Join(t.TempDir(), "new")); code != 1 ||
		!strings.Contains(out, `"features":"features/auth/x.feature"`) || !strings.Contains(errOut, "features/a.feature ran") {
		t.Fatalf("run core: %d\n%s\n%s", code, out, errOut)
	}
	for _, want := range []string{"INFRAWEAVE_ACCEPT_TAGS=@op:file", "INFRAWEAVE_ACCEPT_STRESS=cpus=1", "INFRAWEAVE_ACCEPT_FEATURES=features/auth/x.feature"} {
		if !slices.Contains(f.tests[0].Env, want) {
			t.Errorf("go test's environment %v lacks %s", f.tests[0].Env, want)
		}
	}
}

func TestUnitRunNativeOverAPlan(t *testing.T) {
	repo := repository(t)
	tl, f := labTools(t, repo)
	plan := func(body string) string {
		p := filepath.Join(t.TempDir(), "plan.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	empty := plan(`{"schema": 1, "acc": {"entries": [], "reason": "no changed path is in a package with TestAcc tests"}}`)
	if out, _, code := runWith(t, tl, "run", "native", "--plan", empty); code != 0 ||
		out != "native: nothing selected\n" || len(f.tests) != 0 {
		t.Errorf("an empty plan: %d %q, %d tests", code, out, len(f.tests))
	}
	selected := plan(`{"schema": 1, "acc": {"entries": [{"name": "` + scenario.Module + `/internal/platform/sql"}]}}`)
	if _, errOut, code := runWith(t, tl, "run", "native", "--plan", selected); code != 0 || len(f.tests) != 1 ||
		!slices.Contains(f.tests[0].Args, scenario.Module+"/internal/platform/sql") || slices.Contains(f.tests[0].Args, "./...") {
		t.Errorf("a plan of one package: %d %s %v", code, errOut, f.tests)
	}
	if out, _, code := runWith(t, tl, "run", "core", "--plan", selected); code != 0 || out != "core: nothing selected\n" {
		t.Errorf("--plan for a features suite: %d %s", code, out)
	}
	if _, errOut, code := runWith(t, tl, "run", "native", "--plan", plan("{")); code != 1 || !strings.Contains(errOut, "plan") {
		t.Errorf("an unreadable plan: %d %s", code, errOut)
	}
}

func TestUnitRunRefusesWhatCannotStart(t *testing.T) {
	repo := repository(t)
	tl, _ := labTools(t, repo)
	used := filepath.Join(t.TempDir(), "used")
	if err := os.MkdirAll(filepath.Join(used, "evidence"), 0o700); err != nil {
		t.Fatal(err)
	}
	notDir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	outside, _ := labTools(t, t.TempDir())
	for _, tc := range []struct {
		tools tools
		args  []string
		want  string
	}{
		{tl, []string{"run", "nothing"}, `unknown suite "nothing"`},
		{tl, []string{"run", "core", "--platform", "laptop"}, `platform "laptop" is not one of`},
		{tl, []string{"run", "policies"}, "suite policies: the platform is not available to infraweave-lab: dockerservices"},
		{tl, []string{"run", "core", "--platform", "kubecluster"}, "kubecluster (available: [containers])"},
		{tl, []string{"run", "vcs"}, "--provider is required"},
		{tl, []string{"run", "vcs", "--provider", "unknown"}, `"unknown"`},
		{tl, []string{"run", "vcs", "--platform", "dockerservices"}, "run vcs uses the vcs platform"},
		{tl, []string{"run", "core", "--platform", "vcs"}, "the vcs platform runs the vcs suite"},
		{tl, []string{"run", "core", "--provider", "gitlab"}, "--provider is only for the vcs platform"},
		{tl, []string{"run", "core", "--directory", used}, "is not empty; an existing run is never adopted"},
		{tl, []string{"run", "core", "--directory", notDir}, "run:"},
		{outside, []string{"run", "core"}, "holds the go.mod of " + scenario.Module},
		{tl, []string{"run"}, "accepts 1 arg"},
		{tl, []string{"run", "core", "--config", filepath.Join(t.TempDir(), "missing.yaml")}, "config"},
	} {
		if _, errOut, code := runWith(t, tc.tools, tc.args...); code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.args, code, errOut, tc.want)
		}
	}
}

func TestUnitRepositoryRootReadsTheModuleLine(t *testing.T) {
	repo := repository(t)
	nested := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(repo, "a", "go.mod")
	if err := os.WriteFile(other, []byte("module \"example.com/other\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := repositoryRoot(nested); err != nil || got != repo {
		t.Errorf("repositoryRoot = %s, %v; want %s", got, err, repo)
	}
	if module(filepath.Join(repo, "missing")) != "" || module(other) != "example.com/other" {
		t.Error("module misread a go.mod")
	}
}

func TestUnitProgressPrintsOneSnapshot(t *testing.T) {
	out, errOut, code := run(t, "progress", t.TempDir(), "--once")
	if code != 0 || out != `acceptance progress {"traces": [], "phase": "waiting-for-progress"}`+"\n" {
		t.Errorf("progress: %d %q %s", code, out, errOut)
	}
	if _, errOut, code := run(t, "progress", t.TempDir(), "--once", "--config", filepath.Join(t.TempDir(), "missing.yaml")); code != 1 {
		t.Errorf("progress with a missing config: %d %s", code, errOut)
	}
}

func TestUnitTheShippedRegistryRunsContainersDockerServicesAndKubeCluster(t *testing.T) {
	r := defaultTools().platforms(&Config{Run: RunSettings{Root: "roots/services"}}, "/repo")
	if got := r.Names(); !slices.Equal(got, []suite.Platform{suite.PlatformContainers, suite.PlatformDockerServices, suite.PlatformKubeCluster}) {
		t.Errorf("platforms %v", got)
	}
	for _, name := range []suite.Platform{suite.PlatformDockerServices, suite.PlatformKubeCluster} {
		p, err := r.Lookup(name)
		if ds, ok := p.(*dockerservices.Platform); err != nil || !ok || ds.Root != filepath.Join("/repo", "roots", "services") || ds.Name() != name {
			t.Errorf("%s = %+v, %v", name, p, err)
		}
	}
}
