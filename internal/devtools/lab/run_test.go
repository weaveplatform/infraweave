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
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// fakeGo answers git and go list, and passes every go test, a features run with a report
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
		// A features run hands its coverage directory last; a packages
		// run names its package there and writes no report.
		cover, features := strings.CutPrefix(s.Args[len(s.Args)-1], "-test.gocoverdir=")
		report := `[{"uri": "features/a.feature", "elements": [{"type": "scenario", "steps": [{"result": {"status": "passed"}}]}]}]`
		if features {
			if err := os.WriteFile(filepath.Join(cover, scenario.CucumberFile), []byte(report), 0o600); err != nil {
				return nil, err
			}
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

func TestUnitRunCoreAsMakeAcceptDoes(t *testing.T) {
	repo := repository(t)
	tl, f := labTools(t, filepath.Join(repo, "test"))
	if err := os.MkdirAll(tl.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out, errOut, code := runWith(t, tl, "run", "core", "--fips", "--stress", "--tags", "@op:viewer")
		if code != 0 || !strings.Contains(out, `"suite":"core"`) || !strings.Contains(errOut, "core     TestAccFeatures passed") {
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

// --plan runs the native suite whole, and a containers suite over the
// features the plan selects in its partition, or not at all without them;
// a plan that selects everything runs the whole suite.
func TestUnitRunKeepsWhatAPlanSelects(t *testing.T) {
	repo := repository(t)
	file := func(body string) string {
		p := filepath.Join(t.TempDir(), "plan.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	core := `{"name": "core", "reasons": ["runs selected feature features/a.feature"]}`
	selected := `{"name": "core", "entries": [{"name": "features/a.feature"}, {"name": "elsewhere/b.feature"}]}`
	for name, tc := range map[string]struct {
		plan, out string
		args      []string
		// features is the INFRAWEAVE_ACCEPT_FEATURES go test receives;
		// empty when the suite runs whole, "-" when no test runs.
		features string
	}{
		"native":            {plan: `{"schema": 1}`, args: []string{"native"}},
		"no features":       {plan: `{"schema": 1, "features": {"partitions": [], "reason": "no changed path is covered"}}`, args: []string{"core"}, out: "core: nothing selected: no changed path is covered\n", features: "-"},
		"another partition": {plan: `{"schema": 1, "suites": {"entries": [` + core + `]}, "features": {"partitions": [{"name": "runs", "entries": [{"name": "features/r.feature"}]}]}}`, args: []string{"core"}, out: "core: nothing selected: the plan selects none of suite core's features\n", features: "-"},
		"selected features": {plan: `{"schema": 1, "features": {"partitions": [` + selected + `]}}`, args: []string{"core"}, features: "features/a.feature"},
		"everything":        {plan: `{"schema": 1, "everything": {"rule": "path", "detail": "changed go.mod"}}`, args: []string{"core"}},
	} {
		t.Run(name, func(t *testing.T) {
			tl, f := labTools(t, repo)
			args := append(append([]string{"run"}, tc.args...), "--plan", file(tc.plan), "--directory", filepath.Join(t.TempDir(), "run"))
			out, errOut, code := runWith(t, tl, args...)
			if code != 0 || tc.out != "" && out != tc.out {
				t.Fatalf("%v: %d %q %s", args, code, out, errOut)
			}
			if tc.features == "-" {
				if len(f.tests) != 0 {
					t.Errorf("%d tests ran", len(f.tests))
				}
				return
			}
			if len(f.tests) != 1 {
				t.Fatalf("%d tests ran: %s", len(f.tests), errOut)
			}
			i := slices.IndexFunc(f.tests[0].Env, func(kv string) bool { return strings.HasPrefix(kv, scenario.EnvFeatures+"=") })
			got := ""
			if i >= 0 {
				got = strings.TrimPrefix(f.tests[0].Env[i], scenario.EnvFeatures+"=")
			}
			if got != tc.features {
				t.Errorf("features %q; want %q", got, tc.features)
			}
			// native runs whole, each package go list names on the cache.
			if tc.args[0] == "native" && (slices.Contains(f.tests[0].Args, "-count=1") ||
				!slices.ContainsFunc(f.tests[0].Args, func(a string) bool { return strings.HasPrefix(a, "-coverprofile=") })) {
				t.Errorf("native ran %v", f.tests[0].Args)
			}
		})
	}
	tl, _ := labTools(t, repo)
	if _, errOut, code := runWith(t, tl, "run", "core", "--plan", file(`{"schema": 1}`), "--features", "features/a.feature"); code != 1 ||
		!strings.Contains(errOut, "--plan and --features") {
		t.Errorf("--plan with --features: %d %s", code, errOut)
	}
	if _, errOut, code := runWith(t, tl, "run", "native", "--plan", file("{")); code != 1 || !strings.Contains(errOut, "plan") {
		t.Errorf("an unreadable plan: %d %s", code, errOut)
	}
}

// A suite on any platform but containers runs only when the plan lists
// it, over the features the plan selects in its partition, or whole
// without any.
func TestUnitPlannedListsSuitesOffContainers(t *testing.T) {
	cat, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	kubernetes, err := cat.Suite("kubernetes")
	if err != nil {
		t.Fatal(err)
	}
	listed := plan.Section{Entries: []plan.Entry{{Name: "kubernetes"}}}
	lab := []plan.Partition{{Name: kubernetes.Partition, Entries: []plan.Entry{{Name: "features/kube/pods.feature"}, {Name: "other/x.feature"}}}}
	for name, tc := range map[string]struct {
		plan     plan.Plan
		features []string
		reason   string
	}{
		"unlisted":            {plan: plan.Plan{Suites: plan.Section{Entries: []plan.Entry{}, Reason: "no runner-local suite"}}, reason: "no runner-local suite"},
		"another listed":      {plan: plan.Plan{Suites: plan.Section{Entries: []plan.Entry{{Name: "policies"}}}}, reason: "the plan does not list suite kubernetes"},
		"listed for a root":   {plan: plan.Plan{Suites: listed}},
		"listed with others":  {plan: plan.Plan{Suites: listed, Features: plan.FeaturesSection{Partitions: []plan.Partition{{Name: "core", Entries: []plan.Entry{{Name: "features/a.feature"}}}}}}},
		"listed with its own": {plan: plan.Plan{Suites: listed, Features: plan.FeaturesSection{Partitions: lab}}, features: []string{"features/kube/pods.feature"}},
	} {
		features, reason := planned(&tc.plan, kubernetes)
		if !slices.Equal(features, tc.features) || reason != tc.reason {
			t.Errorf("%s: %v %q; want %v %q", name, features, reason, tc.features, tc.reason)
		}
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

func TestUnitTheShippedRegistryRunsContainersDockerServicesKubeClusterAndVCS(t *testing.T) {
	r := defaultTools().platforms(&Config{Run: RunSettings{Root: "roots/services", VCS: "/lab/vcs-lab.json"}}, "/repo")
	if got := r.Names(); !slices.Equal(got, []suite.Platform{
		suite.PlatformContainers, suite.PlatformDockerServices, suite.PlatformKubeCluster, suite.PlatformVCS,
	}) {
		t.Errorf("platforms %v", got)
	}
	for _, name := range []suite.Platform{suite.PlatformDockerServices, suite.PlatformKubeCluster, suite.PlatformVCS} {
		p, err := r.Lookup(name)
		if ds, ok := p.(*dockerservices.Platform); err != nil || !ok || ds.Root != filepath.Join("/repo", "roots", "services") || ds.Name() != name {
			t.Errorf("%s = %+v, %v", name, p, err)
		}
	}
	p, _ := r.Lookup(suite.PlatformVCS)
	if ds, _ := p.(*dockerservices.Platform); ds.VCS != vcsplatform.File("/lab/vcs-lab.json") {
		t.Errorf("the vcs platform reads %v", ds.VCS)
	}
}
