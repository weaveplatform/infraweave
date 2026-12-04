package lab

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
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/containers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

type vcsAttachPlatform struct {
	platform.Platform
	err error
}

func (p vcsAttachPlatform) Attach(context.Context, journal.Deployment) (deployment.Deployment, error) {
	return deployment.Deployment{Schema: 1, Owner: "iw-lab-vcs-test"}, p.err
}

func TestUnitVCSBridgeAddsPrivateSettingsWhenAttaching(t *testing.T) {
	dir := t.TempDir()
	settings := deployment.VCSLab{
		PublicURL: "https://hooks.example.test", WebhookListen: "127.0.0.1:8080",
		HookJournals: filepath.Join(dir, "hooks"), TerraformRoot: filepath.Join(dir, "terraform"),
	}
	file := filepath.Join(dir, "vcs.json")
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	vcs := suite.Suite{Platform: suite.PlatformVCS}
	local := suite.Suite{Platform: suite.PlatformDockerServices}
	base := vcsAttachPlatform{}
	if p, err := withVCSSettings(base, local, suite.PlatformDockerServices, ""); err != nil || p != base {
		t.Fatalf("ordinary Docker services = %v, %v", p, err)
	}
	for _, tc := range []struct {
		suite suite.Suite
		file  string
	}{
		{vcs, ""},
		{vcs, filepath.Join(dir, "missing.json")},
		{local, file},
	} {
		if _, err := withVCSSettings(base, tc.suite, suite.PlatformDockerServices, tc.file); err == nil {
			t.Errorf("accepted VCS settings %q for %s", tc.file, tc.suite.Platform)
		}
	}
	p, err := withVCSSettings(base, vcs, suite.PlatformDockerServices, file)
	if runtime.GOOS == "windows" {
		if !errors.Is(err, deployment.ErrLab) || !strings.Contains(err.Error(), "private (0600)") {
			t.Fatalf("owner-only VCS settings cannot be verified on Windows: %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	d, err := p.Attach(t.Context(), journal.Deployment{})
	if err != nil || d.Owner != "iw-lab-vcs-test" || d.VCS == nil || *d.VCS != settings {
		t.Fatalf("bridge attached %+v, %v", d, err)
	}
	attachFailure := errors.New("Docker services unavailable")
	p, err = withVCSSettings(vcsAttachPlatform{err: attachFailure}, vcs, suite.PlatformDockerServices, file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Attach(t.Context(), journal.Deployment{}); !errors.Is(err, attachFailure) {
		t.Fatalf("bridge hid the attachment failure: %v", err)
	}
}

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
