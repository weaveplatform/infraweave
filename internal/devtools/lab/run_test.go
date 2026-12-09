package lab

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localtestcontainers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/repofiles"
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
			if err := os.WriteFile(filepath.Join(cover, acceptancerun.CucumberFile), []byte(report), 0o600); err != nil {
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
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("// the module\nmodule "+acceptancerun.Module+"\n\ngo 1.27\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func labTools(t *testing.T, repo string) (tools, *fakeGo) {
	t.Helper()
	f := &fakeGo{}
	var r testinfrastructure.Registry
	r.Register(capabilityprofile.InfrastructureLocalTestcontainers, localtestcontainers.Provisioner{})
	return tools{
		commands:  f,
		goTool:    "go",
		git:       "git",
		platforms: func(*Config, string) *testinfrastructure.Registry { return &r },
		dir:       repo,
		environ:   func() []string { return []string{"PATH=/bin"} },
	}, f
}

func runWith(t *testing.T, tl tools, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := execute(context.Background(), newRoot(tl), args, &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestUnitRunOneParallelJobPartitionAsMakeAcceptDoes(t *testing.T) {
	repo := repository(t)
	tl, f := labTools(t, filepath.Join(repo, "test"))
	if err := os.MkdirAll(tl.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out, errOut, code := runWith(
			t,
			tl,
			"run",
			"--hosting-environment",
			"local-machine",
			"--capability-profile",
			"product-feature-acceptance",
			"--parallel-job-partition",
			"core",
			"--fips",
			"--stress",
			"--tags",
			"@op:viewer",
		)
		if code != 0 || !strings.Contains(out, `"capabilityProfile":"local-machine/product-feature-acceptance"`) ||
			!strings.Contains(errOut, "local-machine/product-feature-acceptance TestAccFeatures passed") {
			t.Fatalf("run core: %d\n%s\n%s", code, out, errOut)
		}
	}
	test := f.tests[len(f.tests)-1]
	for _, want := range []string{
		"INFRAWEAVE_ACCEPT_GHERKIN_PLACEMENT=core", "INFRAWEAVE_ACCEPT_TAGS=@op:viewer", "INFRAWEAVE_ACCEPT_STRESS=" + acceptancerun.DefaultStress,
		"GOFIPS140=certified", "GODEBUG=fips140=only", "PATH=/bin",
	} {
		if !slices.Contains(test.Env, want) {
			t.Errorf("go test's environment %v lacks %s", test.Env, want)
		}
	}
	if test.Dir != repo {
		t.Errorf("go test ran in %s; want the repository %s", test.Dir, repo)
	}
	for _, p := range []string{
		"cover/accept/cucumber.json", DefaultRunDirectory + "/local-machine/product-feature-acceptance/result.json",
		DefaultRunDirectory + "/local-machine/product-feature-acceptance/evidence/acceptance.log",
	} {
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
	if out, errOut, code := runWith(
		t,
		tl,
		"run",
		"--hosting-environment",
		"local-machine",
		"--capability-profile",
		"product-feature-acceptance",
		"--parallel-job-partition",
		"core",
		"--config",
		config,
		"--directory",
		filepath.Join(t.TempDir(), "new"),
	); code != 1 ||
		!strings.Contains(out, `"features":"features/auth/x.feature"`) ||
		!strings.Contains(errOut, "features/a.feature ran") {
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
		"native":            {plan: `{"schema": 2}`, args: []string{"--hosting-environment", "local-machine", "--capability-profile", "go-acceptance-packages"}},
		"no features":       {plan: `{"schema": 2, "features": {"parallelJobPartitions": [], "reason": "no changed path is covered"}}`, args: []string{"--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core"}, out: "local-machine/product-feature-acceptance: nothing selected: no changed path is covered\n", features: "-"},
		"another partition": {plan: `{"schema": 2, "capabilityProfiles": {"entries": [` + core + `]}, "features": {"parallelJobPartitions": [{"name": "runs", "entries": [{"name": "features/r.feature"}]}]}}`, args: []string{"--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core"}, out: "local-machine/product-feature-acceptance: nothing selected: the plan selects none of suite local-machine/product-feature-acceptance's features\n", features: "-"},
		"selected features": {plan: `{"schema": 2, "features": {"parallelJobPartitions": [` + selected + `]}}`, args: []string{"--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core"}, features: "features/a.feature"},
		"everything":        {plan: `{"schema": 2, "everything": {"rule": "path", "detail": "changed go.mod"}}`, args: []string{"--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core"}},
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
			i := slices.IndexFunc(f.tests[0].Env, func(kv string) bool { return strings.HasPrefix(kv, acceptancerun.EnvFeatures+"=") })
			got := ""
			if i >= 0 {
				got = strings.TrimPrefix(f.tests[0].Env[i], acceptancerun.EnvFeatures+"=")
			}
			if got != tc.features {
				t.Errorf("features %q; want %q", got, tc.features)
			}
			// native runs whole, each package go list names on the cache.
			if name == "native" && (slices.Contains(f.tests[0].Args, "-count=1") ||
				!slices.ContainsFunc(f.tests[0].Args, func(a string) bool { return strings.HasPrefix(a, "-coverprofile=") })) {
				t.Errorf("native ran %v", f.tests[0].Args)
			}
		})
	}
	tl, _ := labTools(t, repo)
	if _, errOut, code := runWith(
		t,
		tl,
		"run",
		"--hosting-environment",
		"local-machine",
		"--capability-profile",
		"product-feature-acceptance",
		"--parallel-job-partition",
		"core",
		"--plan",
		file(`{"schema": 2}`),
		"--features",
		"features/a.feature",
	); code != 1 ||
		!strings.Contains(errOut, "--plan and --features") {
		t.Errorf("--plan with --features: %d %s", code, errOut)
	}
	if _, errOut, code := runWith(
		t,
		tl,
		"run",
		"--hosting-environment",
		"local-machine",
		"--capability-profile",
		"go-acceptance-packages",
		"--plan",
		file("{"),
	); code != 1 ||
		!strings.Contains(errOut, "plan") {
		t.Errorf("an unreadable plan: %d %s", code, errOut)
	}
}

// A suite on any infrastructure but local-testcontainers runs only when the plan lists
// it, over the features the plan selects in its partition, or whole
// without any.
func TestUnitPlannedListsSuitesOffContainers(t *testing.T) {
	cat, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	kubernetes, err := cat.ByID("local-machine/kubernetes-worker-execution")
	if err != nil {
		t.Fatal(err)
	}
	listed := plan.Section{Entries: []plan.Entry{{Name: "local-machine/kubernetes-worker-execution"}}}
	lab := []plan.ParallelJobPartition{{Name: kubernetes.GherkinPlacement, Entries: []plan.Entry{{Name: "features/kube/pods.feature"}, {Name: "other/x.feature"}}}}
	for name, tc := range map[string]struct {
		plan     plan.Plan
		features []string
		reason   string
	}{
		"unlisted":            {plan: plan.Plan{CapabilityProfiles: plan.Section{Entries: []plan.Entry{}, Reason: "no runner-local suite"}}, reason: "no runner-local suite"},
		"another listed":      {plan: plan.Plan{CapabilityProfiles: plan.Section{Entries: []plan.Entry{{Name: "local-machine/policy-workflows"}}}}, reason: "the plan does not list suite local-machine/kubernetes-worker-execution"},
		"listed for a root":   {plan: plan.Plan{CapabilityProfiles: listed}},
		"listed with others":  {plan: plan.Plan{CapabilityProfiles: listed, Features: plan.FeaturesSection{ParallelJobPartitions: []plan.ParallelJobPartition{{Name: "core", Entries: []plan.Entry{{Name: "features/a.feature"}}}}}}},
		"listed with its own": {plan: plan.Plan{CapabilityProfiles: listed, Features: plan.FeaturesSection{ParallelJobPartitions: lab}}, features: []string{"features/kube/pods.feature"}},
	} {
		features, reason := planned(&tc.plan, kubernetes, "")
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
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "nothing"}, `--capability-profile "nothing" is none of hosting environment local-machine's capability profiles deployed-server-journeys, go-acceptance-packages`},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core", "--provisioned-test-infrastructure", "laptop"}, `provisioned test infrastructure "laptop" is not one of`},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows"}, "suite local-machine/policy-workflows: the platform is not available to infraweave-lab: local-docker-services"},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core", "--provisioned-test-infrastructure", "local-k3s-cluster"}, "local-k3s-cluster (available: [local-testcontainers])"},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core", "--directory", used}, "is not empty; an existing run is never adopted"},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core", "--directory", notDir}, "run:"},
		{outside, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core"}, "holds the go.mod of " + acceptancerun.Module},
		{tl, []string{"run"}, `--hosting-environment "" is none of the hosting environments local-machine, aws, azure, gcp`},
		{tl, []string{"run", "core"}, "unknown command \"core\""},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core", "--config", filepath.Join(t.TempDir(), "missing.yaml")}, "config"},
	} {
		if _, errOut, code := runWith(t, tc.tools, tc.args...); code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.args, code, errOut, tc.want)
		}
	}
}

// --parallel-job-partition narrows only a capability profile placed in the
// parallel job partitions, and only to a pull request partition; without
// it product-feature-acceptance runs every partition in one go test.
func TestUnitRunRefusesAParallelJobPartitionForAnUnsplitCapabilityProfile(t *testing.T) {
	repo := repository(t)
	tl, f := labTools(t, repo)
	for args, want := range map[string]string{
		"policy-workflows core":                               "capability profile local-machine/policy-workflows is not placed in the parallel job partitions, so --parallel-job-partition is refused",
		"scim-protocol-compliance core":                       "capability profile local-machine/scim-protocol-compliance is not placed in the parallel job partitions",
		"product-feature-acceptance vcs-provider-integration": `--parallel-job-partition "vcs-provider-integration" is none of the pull request partitions terraform-plans, terraform-vcs`,
		"product-feature-acceptance nothing":                  `--parallel-job-partition "nothing" is none of the pull request partitions`,
	} {
		profile, partition, _ := strings.Cut(args, " ")
		_, errOut, code := runWith(t, tl, "run", "--hosting-environment", "local-machine", "--capability-profile", profile,
			"--parallel-job-partition", partition, "--directory", filepath.Join(t.TempDir(), "run"))
		if code != 1 || !strings.Contains(errOut, want) {
			t.Errorf("%s: %d %s; want %q", args, code, errOut, want)
		}
	}
	if len(f.tests) != 0 {
		t.Errorf("a refused run ran %d tests", len(f.tests))
	}
	if _, errOut, code := runWith(t, tl, "run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance",
		"--directory", filepath.Join(t.TempDir(), "run")); code != 0 || len(f.tests) != 1 ||
		!slices.Contains(f.tests[0].Env, acceptancerun.EnvGherkinPlacement+"=") {
		t.Errorf("every parallel job partition: %d %s, ran %+v", code, errOut, f.tests)
	}
}

// A run without a capability profile fails naming the hosting
// environment's capability profiles, and one without a hosting environment
// names the hosting environments.
func TestUnitRunWithoutACapabilityProfileListsTheHostingEnvironments(t *testing.T) {
	tl, _ := labTools(t, repository(t))
	for args, want := range map[string][]string{
		"aws": {`--capability-profile "" is none of hosting environment aws's capability profiles cross-cloud-workers`},
		"local-machine": {"hosting environment local-machine's capability profiles deployed-server-journeys, go-acceptance-packages, " +
			"kubernetes-worker-execution, policy-workflows, product-feature-acceptance, scim-protocol-compliance, vcs-provider-integration"},
		"":       {`--hosting-environment "" is none of the hosting environments local-machine, aws, azure, gcp`},
		"google": {`--hosting-environment "google" is none of the hosting environments local-machine, aws, azure, gcp`},
	} {
		cmd := []string{"run"}
		if args != "" {
			cmd = append(cmd, "--hosting-environment", args)
		}
		_, errOut, code := runWith(t, tl, cmd...)
		for _, w := range want {
			if code != 1 || !strings.Contains(errOut, w) {
				t.Errorf("run %v: %d %s; want %q", cmd, code, errOut, w)
			}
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

func TestUnitTheShippedRegistryProvisionsEveryLocalInfrastructure(t *testing.T) {
	r := defaultTools().platforms(&Config{Run: RunSettings{Root: "roots/services", VersionControlProvider: "gitlab"}}, "/repo")
	if got := r.Names(); !slices.Equal(got, []capabilityprofile.Infrastructure{
		capabilityprofile.InfrastructureLocalTestcontainers,
		capabilityprofile.InfrastructureLocalDockerServices,
		capabilityprofile.InfrastructureLocalK3sCluster,
		capabilityprofile.InfrastructureHostedVCSProviders,
	}) {
		t.Errorf("platforms %v", got)
	}
	for _, name := range []capabilityprofile.Infrastructure{capabilityprofile.InfrastructureLocalDockerServices, capabilityprofile.InfrastructureLocalK3sCluster} {
		p, err := r.Lookup(name)
		if ds, ok := p.(*localdockerservices.Provisioner); err != nil || !ok || ds.Root != filepath.Join("/repo", "roots", "services") || ds.Name() != name {
			t.Errorf("%s = %+v, %v", name, p, err)
		}
	}
	p, _ := r.Lookup(capabilityprofile.InfrastructureHostedVCSProviders)
	vp, ok := p.(*hostedvcsproviders.Provisioner)
	if !ok || vp.Provider != "gitlab" || vp.Repository != "/repo" || vp.Services.Root != "roots/services" {
		t.Fatalf("the vcs platform is %+v", p)
	}
	if _, ok := p.(acceptancerun.SuiteRunner); !ok {
		t.Error("the vcs platform runs no suite of its own")
	}
}

func TestUnitTheVCSPlatformRunsEveryProviderTheSuiteTags(t *testing.T) {
	want := []string{"github", "gitlab", "bitbucket-cloud", "azure-devops", "bitbucket-data-center"}
	if got := vcsProviders().Names(); !slices.Equal(got, want) {
		t.Errorf("providers %v, want %v", got, want)
	}
}

// suiteRunner is a platform that runs its suites itself.
type suiteRunner struct {
	testinfrastructure.Provisioner
	result journal.Result
	err    error
}

func (s suiteRunner) RunSuite(context.Context, acceptancerun.Lab, acceptancerun.Options) (journal.Result, error) {
	return s.result, s.err
}

func TestUnitRunHandsASuiteToThePlatformThatRunsItAndSummarisesIt(t *testing.T) {
	repo := repository(t)
	tl, _ := labTools(t, repo)
	var r testinfrastructure.Registry
	r.Register(
		capabilityprofile.InfrastructureHostedVCSProviders,
		suiteRunner{
			result: journal.Result{
				CapabilityProfile:      "local-machine/vcs-provider-integration",
				VersionControlProvider: "gitlab",
				Passed:                 true,
				Census:                 &journal.Census{GherkinFeatureScenarios: 4, Steps: 20},
			},
		},
	)
	tl.platforms = func(*Config, string) *testinfrastructure.Registry { return &r }
	summary := filepath.Join(t.TempDir(), "summary.md")
	out, errOut, code := runWith(
		t,
		tl,
		"run",
		"--hosting-environment",
		"local-machine",
		"--capability-profile",
		"vcs-provider-integration",
		"--version-control-provider",
		"gitlab",
		"--summary",
		summary,
	)
	if code != 0 || !strings.Contains(out, `"versionControlProvider":"gitlab"`) {
		t.Fatalf("run vcs: %d\n%s\n%s", code, out, errOut)
	}
	raw, err := repofiles.Read(t, summary)
	if err != nil || string(raw) != "- **local-machine/vcs-provider-integration on gitlab passed**: 4 scenarios, 20 steps\n" {
		t.Errorf("the summary %q, %v", raw, err)
	}
	r.Register(
		capabilityprofile.InfrastructureHostedVCSProviders,
		suiteRunner{
			result: journal.Result{CapabilityProfile: "local-machine/vcs-provider-integration", VersionControlProvider: "github", Error: "up on vcs: start"},
			err:    acceptancerun.ErrFailed,
		},
	)
	if _, _, code := runWith(
		t,
		tl,
		"run",
		"--hosting-environment",
		"local-machine",
		"--capability-profile",
		"vcs-provider-integration",
		"--version-control-provider",
		"github",
		"--summary",
		summary,
	); code != 1 {
		t.Error("a failed suite passed")
	}
	if raw, _ := repofiles.Read(t, summary); !strings.HasSuffix(string(raw), "- **local-machine/vcs-provider-integration on github failed**: up on vcs: start\n") {
		t.Errorf("the summary %q", raw)
	}
}

func TestUnitTheSummaryLineSaysHowTheRunEnded(t *testing.T) {
	file := filepath.Join(t.TempDir(), "summary.md")
	for _, c := range []struct {
		result journal.Result
		err    error
		want   string
	}{
		{journal.Result{CapabilityProfile: "local-machine/vcs-provider-integration", VersionControlProvider: "bitbucket-data-center", Skipped: "no licence"}, nil, "- **local-machine/vcs-provider-integration on bitbucket-data-center skipped**, not passed: no licence"},
		{journal.Result{CapabilityProfile: "local-machine/product-feature-acceptance", Passed: true}, nil, "- **local-machine/product-feature-acceptance passed**"},
		{journal.Result{CapabilityProfile: "local-machine/vcs-provider-integration", VersionControlProvider: "github", Phases: []journal.Phase{{Name: "source", Passed: true}, {Name: "webhooks"}, {Name: "feedback"}}}, acceptancerun.ErrFailed, "- **local-machine/vcs-provider-integration on github failed**: webhooks, feedback"},
		{journal.Result{CapabilityProfile: "local-machine/vcs-provider-integration", Passed: true}, ErrRun, "- **local-machine/vcs-provider-integration failed**"},
		{journal.Result{CapabilityProfile: "local-machine/vcs-provider-integration", Error: "first\nsecond"}, ErrRun, "- **local-machine/vcs-provider-integration failed**: first"},
	} {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := appendSummary(file, c.result, c.err); err != nil {
			t.Fatal(err)
		}
		if raw, err := repofiles.Read(t, file); err != nil || string(raw) != c.want+"\n" {
			t.Errorf("%+v: %q, %v", c.result, raw, err)
		}
	}
	if err := appendSummary(t.TempDir(), journal.Result{}, nil); !errors.Is(err, ErrRun) {
		t.Errorf("a summary that is a directory = %v", err)
	}
}

// versionControlProviderJob is the part of vcs-provider-integration.yml's
// vcs-provider-integration job the registry decides.
type versionControlProviderJob struct {
	Strategy struct {
		Matrix struct {
			VersionControlProvider []string `yaml:"versionControlProvider"`
		} `yaml:"matrix"`
	} `yaml:"strategy"`
	Env map[string]string `yaml:"env"`
}

// vcs-provider-integration.yml runs a leg for each version control provider
// the registry lists, in its order, and sets each provider's prerequisites
// from the hosted-vcs-providers environment's secret, for a credential, or
// variable that its spec names.
func TestUnitTheVersionControlProviderMatrixIsTheRegistry(t *testing.T) {
	raw, err := repofiles.Read(t, ".github/workflows/vcs-provider-integration.yml")
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]versionControlProviderJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	job, ok := w.Jobs["vcs-provider-integration"]
	if !ok {
		t.Fatal("vcs-provider-integration.yml has no vcs-provider-integration job")
	}
	registry := vcsProviders()
	if got := job.Strategy.Matrix.VersionControlProvider; !slices.Equal(got, registry.Names()) {
		t.Errorf("vcs-provider-integration.yml's legs %v; the registry's providers %v", got, registry.Names())
	}
	for _, p := range registry.Providers() {
		for _, q := range p.Spec().Prerequisites {
			kind := "vars"
			if q.Secret {
				kind = "secrets"
			}
			if v := job.Env[q.Env]; v != "${{ "+kind+"."+q.Setting+" }}" {
				t.Errorf("vcs-provider-integration.yml sets %s's %s to %q; want the hosted-vcs-providers environment's %s %s", p.Spec().Name, q.Env, v, kind, q.Setting)
			}
		}
	}
	// The run directory is the default one, inside the workspace, where
	// hashFiles finds the journal a cancelled run left.
	directory := DefaultRunDirectory + "/local-machine/vcs-provider-integration"
	if job.Env["RUN_DIRECTORY"] != directory || !strings.Contains(string(raw), "hashFiles('"+directory+"/deployment.json')") {
		t.Errorf("vcs-provider-integration.yml's run directory %q or its cleanup's hashFiles is not %s", job.Env["RUN_DIRECTORY"], directory)
	}
}
