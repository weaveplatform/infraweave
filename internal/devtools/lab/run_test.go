package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localtestcontainers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// fakeGo answers git and go list, and passes every go test, a features run with a report
// of one passed gherkin feature scenario.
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
	config := filepath.Join(t.TempDir(), "infraweave-lab.yaml")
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

// --test-selection runs go-acceptance-packages whole, and product-feature-acceptance
// whole when the test selection names its parallel job partition, or any with no
// --parallel-job-partition, with no feature list: the test selection selects whole
// parallel job partitions. A test selection that selects everything runs it whole
// too, and one that names another parallel job partition runs nothing.
func TestUnitRunWithASelectionRunsAWholeParallelJobPartition(t *testing.T) {
	repo := repository(t)
	file := func(body string) string {
		p := filepath.Join(t.TempDir(), "test-selection.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	schema := strconv.Itoa(testselection.Schema)
	core := `{"name": "core", "reasons": ["changed test/acceptance/features/a.feature, which places a gherkin feature scenario here"]}`
	runs := `{"name": "runs", "reasons": ["the shipped binary example.com/cmd/infraweave links example.com/internal/runs"]}`
	partition := []string{"--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core"}
	for name, tc := range map[string]struct {
		sel, out string
		args     []string
		// ran is whether go test ran; a run never receives a feature list.
		ran bool
	}{
		"native":           {sel: `{"schema": ` + schema + `}`, args: []string{"--hosting-environment", "local-machine", "--capability-profile", "go-acceptance-packages"}, ran: true},
		"none selected":    {sel: `{"schema": ` + schema + `, "features": {"parallelJobPartitions": [], "reason": "no changed path is covered"}}`, args: partition, out: "local-machine/product-feature-acceptance: nothing selected: no changed path is covered\n"},
		"another selected": {sel: `{"schema": ` + schema + `, "features": {"parallelJobPartitions": [` + runs + `]}}`, args: partition, out: "local-machine/product-feature-acceptance: nothing selected: the test selection does not select parallel job partition core\n"},
		"its own selected": {sel: `{"schema": ` + schema + `, "features": {"parallelJobPartitions": [` + runs + `, ` + core + `]}}`, args: partition, ran: true},
		"any, none named":  {sel: `{"schema": ` + schema + `, "features": {"parallelJobPartitions": [` + runs + `]}}`, args: partition[:4], ran: true},
		"none, none named": {sel: `{"schema": ` + schema + `, "features": {"parallelJobPartitions": []}}`, args: partition[:4], out: "local-machine/product-feature-acceptance: nothing selected: the test selection selects no parallel job partition\n"},
		"everything":       {sel: `{"schema": ` + schema + `, "everything": {"rule": "path", "detail": "changed go.mod"}}`, args: partition, ran: true},
	} {
		t.Run(name, func(t *testing.T) {
			tl, f := labTools(t, repo)
			args := append(append([]string{"run"}, tc.args...), "--test-selection", file(tc.sel), "--directory", filepath.Join(t.TempDir(), "run"))
			out, errOut, code := runWith(t, tl, args...)
			if code != 0 || tc.out != "" && out != tc.out {
				t.Fatalf("%v: %d %q %s", args, code, out, errOut)
			}
			if !tc.ran {
				if len(f.tests) != 0 {
					t.Errorf("%d tests ran", len(f.tests))
				}
				return
			}
			if len(f.tests) != 1 {
				t.Fatalf("%d tests ran: %s", len(f.tests), errOut)
			}
			if slices.ContainsFunc(f.tests[0].Env, func(kv string) bool { return strings.HasPrefix(kv, acceptancerun.EnvFeatures+"=") }) {
				t.Errorf("go test received a feature list: %v", f.tests[0].Env)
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
		"--test-selection",
		file(`{"schema": `+schema+`}`),
		"--features",
		"features/a.feature",
	); code != 1 ||
		!strings.Contains(errOut, "--test-selection and --features") {
		t.Errorf("--test-selection with --features: %d %s", code, errOut)
	}
	if _, errOut, code := runWith(
		t,
		tl,
		"run",
		"--hosting-environment",
		"local-machine",
		"--capability-profile",
		"go-acceptance-packages",
		"--test-selection",
		file("{"),
	); code != 1 ||
		!strings.Contains(errOut, "test selection") {
		t.Errorf("an unreadable sel: %d %s", code, errOut)
	}
}

// A capability profile outside the parallel job partitions runs whole when
// the test selection lists it, whatever parallel job partitions the test selection names, and
// not at all otherwise.
func TestUnitSelectionnedListsCapabilityProfilesOutsideTheParallelJobPartitions(t *testing.T) {
	cat, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	kubernetes, err := cat.ByID("local-machine/kubernetes-worker-execution")
	if err != nil {
		t.Fatal(err)
	}
	listed := testselection.Section{Entries: []testselection.Entry{{Name: "local-machine/kubernetes-worker-execution"}}}
	partitions := testselection.FeaturesSection{ParallelJobPartitions: []testselection.Entry{{Name: "core"}}}
	for name, tc := range map[string]struct {
		sel    testselection.Selection
		reason string
	}{
		"unlisted":           {sel: testselection.Selection{CapabilityProfiles: testselection.Section{Entries: []testselection.Entry{}, Reason: "no runner-local capability profile"}}, reason: "no runner-local capability profile"},
		"another listed":     {sel: testselection.Selection{CapabilityProfiles: testselection.Section{Entries: []testselection.Entry{{Name: "local-machine/policy-workflows"}}}}, reason: "the test selection does not list capability profile local-machine/kubernetes-worker-execution"},
		"unlisted, named":    {sel: testselection.Selection{Features: partitions}, reason: "the test selection does not list capability profile local-machine/kubernetes-worker-execution"},
		"listed":             {sel: testselection.Selection{CapabilityProfiles: listed}},
		"listed with others": {sel: testselection.Selection{CapabilityProfiles: listed, Features: partitions}},
	} {
		if reason := unselectedReason(&tc.sel, kubernetes, ""); reason != tc.reason {
			t.Errorf("%s: %q; want %q", name, reason, tc.reason)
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
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "nothing"}, `--capability-profile "nothing" is none of hosting environment local-machine's capability profiles chat-service-integration, deployed-server-journeys, go-acceptance-packages`},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core", "--provisioned-test-infrastructure", "laptop"}, `provisioned test infrastructure "laptop" is not one of`},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows"}, "capability profile local-machine/policy-workflows: the platform is not available to infraweave-lab: local-docker-services"},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core", "--provisioned-test-infrastructure", "local-k3s-cluster"}, "local-k3s-cluster (available: [local-testcontainers])"},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core", "--directory", used}, "is not empty; an existing run is never adopted"},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core", "--directory", notDir}, "run:"},
		{outside, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core"}, "holds the go.mod of " + acceptancerun.Module},
		{tl, []string{"run"}, `--hosting-environment "" is none of the hosting environments local-machine, aws, azure, gcp`},
		{tl, []string{"run", "core"}, "unknown command \"core\""},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core", "--server-image", "x@sha256:" + strings.Repeat("a", 64)}, "--server-image is for a run on managed-cloud-platform; local-testcontainers reads none of it"},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core", "--cloud-inputs", "aws=/a.json"}, "--cloud-inputs is for a run on managed-cloud-platform"},
		{tl, []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--parallel-job-partition", "core", "--config", filepath.Join(t.TempDir(), "missing.yaml")}, "config"},
	} {
		if _, errOut, code := runWith(t, tc.tools, tc.args...); code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.args, code, errOut, tc.want)
		}
	}
}

// --parallel-job-partition narrows only a capability profile placed in the
// parallel job partitions, and only to a pull request parallel job partition;
// without it product-feature-acceptance runs every parallel job partition in
// one go test.
func TestUnitRunRefusesAParallelJobPartitionForAnUnsplitCapabilityProfile(t *testing.T) {
	repo := repository(t)
	tl, f := labTools(t, repo)
	for args, want := range map[string]string{
		"policy-workflows core":                               "capability profile local-machine/policy-workflows is not placed in the parallel job partitions, so --parallel-job-partition is refused",
		"scim-protocol-compliance core":                       "capability profile local-machine/scim-protocol-compliance is not placed in the parallel job partitions",
		"product-feature-acceptance vcs-provider-integration": `--parallel-job-partition "vcs-provider-integration" is none of the pull request parallel job partitions terraform-plans, terraform-vcs`,
		"product-feature-acceptance nothing":                  `--parallel-job-partition "nothing" is none of the pull request parallel job partitions`,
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
		"aws": {"--cloud-inputs, --worker-artifacts, --server-image, --run-state are required for managed-cloud-platform"},
		"local-machine": {"hosting environment local-machine's capability profiles chat-service-integration, deployed-server-journeys, go-acceptance-packages, " +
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
	r := defaultTools().platforms(&Config{Run: RunSettings{Root: "roots/services", VersionControlProvider: "gitlab", ChatService: "slack"}}, "/repo")
	if got := r.Names(); !slices.Equal(got, []capabilityprofile.Infrastructure{
		capabilityprofile.InfrastructureLocalTestcontainers,
		capabilityprofile.InfrastructureLocalDockerServices,
		capabilityprofile.InfrastructureLocalK3sCluster,
		capabilityprofile.InfrastructureHostedVCSProviders,
		capabilityprofile.InfrastructureHostedChatServices,
		capabilityprofile.InfrastructureManagedCloudPlatform,
		capabilityprofile.InfrastructureBootstrappedCloudResources,
	}) {
		t.Errorf("platforms %v", got)
	}
	if p, err := r.Lookup(capabilityprofile.InfrastructureBootstrappedCloudResources); err != nil {
		t.Errorf("bootstrapped-cloud-resources = %v", err)
	} else if _, ok := p.(acceptancerun.SuiteRunner); !ok {
		t.Errorf("bootstrapped-cloud-resources = %T, which runs no capability profile itself", p)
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
		t.Error("the vcs platform runs no capability profile of its own")
	}
	p, _ = r.Lookup(capabilityprofile.InfrastructureHostedChatServices)
	cp, ok := p.(*hostedchatservices.Provisioner)
	if !ok || cp.Service != "slack" || !slices.Equal(cp.Registry.Names(), ChatServices()) {
		t.Fatalf("the chat platform is %+v", p)
	}
	if ds, ok := cp.Docker(&deployment.Chat{}).(*localdockerservices.Provisioner); !ok || ds.Root != filepath.Join("/repo", "roots", "services") {
		t.Errorf("the chat platform's Docker services are %+v", ds)
	}
}

// The shipped registry provisions managed-cloud-platform from the run's
// cloud settings, through a provider for every cloud a hosting
// environment can name.
func TestUnitRegistryProvidesManagedCloudPlatform(t *testing.T) {
	settings := RunSettings{
		CloudInputs: []string{"aws=/inputs/aws.json"}, WorkerArtifacts: "/worker-artifacts.json", ServerImage: "x@sha256:" + strings.Repeat("a", 64),
		JobTimeoutMinutes: 30, Terraform: "/bin/terraform", Docker: "/bin/docker",
		RunState: "s3://iw-lab-state-fixture", RunStateRole: "run-state-role", RunStateRegion: "eu-west-1",
		Coverage: true, CoverImages: []string{"/server-images.json", "/worker-images.json"},
	}
	tl := defaultTools()
	p, err := tl.platforms(&Config{Run: settings}, "/repo").Lookup(capabilityprofile.InfrastructureManagedCloudPlatform)
	if err != nil {
		t.Fatal(err)
	}
	m, ok := p.(*managedcloudplatform.Platform)
	if !ok {
		t.Fatalf("managed-cloud-platform is %T", p)
	}
	if m.Root != "/repo" || !reflect.DeepEqual(m.Settings, settings.cloud()) || m.Settings.RunState != settings.RunState || m.Terraform != "/bin/terraform" ||
		m.Docker != "/bin/docker" ||
		!m.Settings.Coverage || !slices.Equal(m.Settings.CoverImages, settings.CoverImages) {
		t.Errorf("managed-cloud-platform is %+v", m)
	}
	if got := m.Providers.IDs(); !slices.Equal(got, []string{"aws", "azure", "gcp"}) {
		t.Errorf("providers %v", got)
	}
}

// wholeRun records the options run hands the managed cloud platform's
// whole run and returns a result of two capability profiles, the first
// failed.
type wholeRun struct {
	testinfrastructure.Provisioner
	options []acceptancerun.Options
}

func (w *wholeRun) RunSuite(_ context.Context, _ acceptancerun.Lab, o acceptancerun.Options) (journal.Result, error) {
	w.options = append(w.options, o)
	return journal.Result{
		CapabilityProfile: o.Suite.HostingEnvironment, CleanupError: "the readback failed\nmore",
		Phases: []journal.Phase{
			{Name: "first", Error: "acceptance failed\nmore"},
			{Name: "second", Passed: true, Note: "audit pending: a combination"},
			{Name: "third", Skipped: "deployment unhealthy after first"},
		},
	}, errStep
}

// run on a cloud hosting environment without --capability-profile runs
// every capability profile on one deployment through the managed cloud
// platform's whole run; with one it runs that one alone; and it writes a
// summary line for each capability profile, with its note, and the
// cleanup.
func TestUnitRunOnACloudHostingEnvironmentUsesTheWholeRun(t *testing.T) {
	w := &wholeRun{}
	tl, _ := labTools(t, repository(t))
	tl.platforms = func(*Config, string) *testinfrastructure.Registry {
		var r testinfrastructure.Registry
		r.Register(capabilityprofile.InfrastructureManagedCloudPlatform, w)
		return &r
	}
	cloud := []string{
		"--cloud-inputs", "aws=/inputs/aws.json", "--worker-artifacts", "/worker-artifacts.json",
		"--server-image", "x@sha256:" + strings.Repeat("a", 64), "--run-state", runStateURI(t.TempDir()),
	}
	summary := filepath.Join(t.TempDir(), "summary.md")
	args := append([]string{"run", "--hosting-environment", "aws", "--directory", filepath.Join(t.TempDir(), "run"), "--summary", summary}, cloud...)
	if _, errOut, code := runWith(t, tl, args...); code != 1 || !strings.Contains(errOut, errStep.Error()) {
		t.Fatalf("run: %d %s", code, errOut)
	}
	raw, err := repofiles.Read(t, summary)
	want := "- aws · first: failed: acceptance failed\n- aws · second: passed (audit pending: a combination)\n- aws · third: skipped: deployment unhealthy after first\n" +
		"- aws · cleanup: failed: the readback failed\n"
	if err != nil || string(raw) != want {
		t.Errorf("summary = %q, %v; want %q", raw, err, want)
	}
	args = append([]string{
		"run", "--hosting-environment", "aws", "--capability-profile", "cross-cloud-workers", "--worker-pool-cloud", "gcp",
		"--directory", filepath.Join(t.TempDir(), "one"),
	}, cloud...)
	if _, _, code := runWith(t, tl, args...); code != 1 {
		t.Fatalf("run of one capability profile: %d", code)
	}
	if len(w.options) != 2 {
		t.Fatalf("RunSuite ran %d times", len(w.options))
	}
	if o := w.options[0]; o.Suite.HostingEnvironment != "aws" || o.CapabilityProfiles != nil || o.Dimensions != nil ||
		o.Platform != capabilityprofile.InfrastructureManagedCloudPlatform || !strings.HasSuffix(o.Directory, "run") {
		t.Errorf("the whole run had %+v", o)
	}
	if o := w.options[1]; !slices.Equal(o.CapabilityProfiles, []string{"cross-cloud-workers"}) || !slices.Equal(o.Dimensions["worker-pool-cloud"], []string{"gcp"}) {
		t.Errorf("the run of one capability profile had %+v", o)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--worker-pool-cloud", "gcp"}, "--worker-pool-cloud narrows one capability profile's run"},
		{[]string{"--features", "features/workers/cross_cloud_workers.feature"}, "a cloud run's coverage is collected from the deployment"},
	} {
		args := append(append([]string{"run", "--hosting-environment", "aws", "--directory", filepath.Join(t.TempDir(), "refused")}, cloud...), tc.args...)
		if _, errOut, code := runWith(t, tl, args...); code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.args, code, errOut, tc.want)
		}
	}
	if _, errOut, code := runWith(t, tl, "run", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows",
		"--worker-pool-cloud", "aws"); code != 1 || !strings.Contains(errOut, "--worker-pool-cloud is a dimension of a run on managed-cloud-platform") {
		t.Errorf("a dimension on local-machine: %d %s", code, errOut)
	}
	if len(w.options) != 2 {
		t.Errorf("a refused run reached RunSuite: %d", len(w.options))
	}
}

// cloudRun runs the run command with args on the aws hosting environment
// against a whole run that records its options, and returns them.
func cloudRun(t *testing.T, args ...string) (*wholeRun, string, int) {
	t.Helper()
	w := &wholeRun{}
	tl, _ := labTools(t, repository(t))
	tl.platforms = func(*Config, string) *testinfrastructure.Registry {
		var r testinfrastructure.Registry
		r.Register(capabilityprofile.InfrastructureManagedCloudPlatform, w)
		return &r
	}
	base := []string{
		"run", "--hosting-environment", "aws", "--directory", filepath.Join(t.TempDir(), "run"),
		"--cloud-inputs", "aws=/inputs/aws.json", "--worker-artifacts", "/worker-artifacts.json",
		"--server-image", "x@sha256:" + strings.Repeat("a", 64), "--run-state", runStateURI(t.TempDir()),
	}
	_, errOut, code := runWith(t, tl, append(base, args...)...)
	return w, errOut, code
}

// A run of cross-cloud-workers with --worker-pool-cloud hands its features
// run a tag expression that keeps only the gherkin feature scenarios
// tagged for the clouds it names.
func TestUnitWorkerPoolCloudNarrowsTheTagExpression(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--worker-pool-cloud", "gcp"}, "@worker-pool-cloud:gcp"},
		{[]string{"--worker-pool-cloud", "gcp", "--tags", "@target:deployed"}, "(@target:deployed) and @worker-pool-cloud:gcp"},
		{[]string{"--worker-pool-cloud", "aws,azure"}, "(@worker-pool-cloud:aws or @worker-pool-cloud:azure)"},
	} {
		w, errOut, code := cloudRun(t, append([]string{"--capability-profile", "cross-cloud-workers"}, tc.args...)...)
		if code != 1 || len(w.options) != 1 {
			t.Fatalf("%v: %d %s, %d runs", tc.args, code, errOut, len(w.options))
		}
		o := w.options[0]
		o.Root, o.Directory, o.Manifest = "/repo", "/run", "/run/acceptance.json"
		d, err := capabilityprofile.Load()
		if err != nil {
			t.Fatal(err)
		}
		if o.Suite, err = d.ByID("aws/cross-cloud-workers"); err != nil {
			t.Fatal(err)
		}
		inv, err := acceptancerun.Build(o)
		if err != nil {
			t.Fatal(err)
		}
		if got := lookupEnv(inv.Env, acceptancerun.EnvTags); got != tc.want || inv.Tags != tc.want {
			t.Errorf("%v: INFRAWEAVE_ACCEPT_TAGS = %q, tags %q; want %q", tc.args, got, inv.Tags, tc.want)
		}
	}
}

// A worker pool cloud the hosting environment attaches no pools on is
// refused before the run provisions anything.
func TestUnitAnUnknownWorkerPoolCloudIsRefusedBeforeProvisioning(t *testing.T) {
	w, errOut, code := cloudRun(t, "--capability-profile", "cross-cloud-workers", "--worker-pool-cloud", "gcp,oracle")
	want := `--worker-pool-cloud "oracle" is no worker pool cloud of aws/cross-cloud-workers; it attaches aws, azure, gcp`
	if code != 1 || !strings.Contains(errOut, want) {
		t.Errorf("run: %d %s; want %q", code, errOut, want)
	}
	if len(w.options) != 0 {
		t.Errorf("a refused run reached RunSuite: %+v", w.options)
	}
}

// lookupEnv is the value of the variable name in env.
func lookupEnv(env []string, name string) string {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, name+"="); ok {
			return v
		}
	}
	return ""
}

func TestUnitTheVCSPlatformRunsEveryProviderTheSuiteTags(t *testing.T) {
	want := []string{"github", "gitlab", "bitbucket-cloud", "azure-devops", "bitbucket-data-center"}
	if got := vcsProviders().Names(); !slices.Equal(got, want) {
		t.Errorf("providers %v, want %v", got, want)
	}
}

// suiteRunner is a platform that runs its capability profiles itself.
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
	if err != nil || string(raw) != "- **local-machine/vcs-provider-integration on gitlab passed**: 4 gherkin feature scenarios, 20 steps\n" {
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
		t.Error("a failed capability profile passed")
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
		{journal.Result{CapabilityProfile: "local-machine/chat-service-integration", ChatService: "slack", Passed: true}, nil, "- **local-machine/chat-service-integration on slack passed**"},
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
	Env map[string]string `yaml:"env"`
}

// matrix version-control-providers prints a run for each version control
// provider the registry holds, in its order, optional as the capability
// profile file lists it; vcs-provider-integration.yml's provider job runs
// that matrix.
func TestUnitVersionControlProviderMatrixIsTheRegistry(t *testing.T) {
	out, errOut, code := run(t, "matrix", "version-control-providers", "--hosting-environment", "local-machine",
		"--capability-profile", "vcs-provider-integration")
	var m struct {
		Include []testselection.VersionControlProviderJob `json:"include"`
	}
	if err := json.Unmarshal([]byte(out), &m); code != 0 || err != nil {
		t.Fatalf("matrix version-control-providers (%d, %v): %s %s", code, err, out, errOut)
	}
	d, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	vcs, err := d.Definition(capabilityprofile.HostingEnvironmentLocalMachine, "vcs-provider-integration")
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(m.Include))
	for _, j := range m.Include {
		names = append(names, j.VersionControlProvider)
		if j.Optional != slices.Contains(vcs.OptionalVersionControlProviders, j.VersionControlProvider) {
			t.Errorf("%s optional = %t; the capability profile file lists %v", j.VersionControlProvider, j.Optional, vcs.OptionalVersionControlProviders)
		}
	}
	if want := vcsProviders().Names(); !slices.Equal(names, want) {
		t.Errorf("the matrix runs %v; the registry's providers %v", names, want)
	}
}

// vcs-provider-integration.yml's provider job sets each provider's
// prerequisites from the hosted-vcs-providers environment's secret, for a
// credential, or variable that its spec names.
func TestUnitVersionControlProviderJobSetsEveryPrerequisite(t *testing.T) {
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

// chat-service-integration.yml's test job sets each service's prerequisites
// from the hosted-chat-services environment, on the run and on the cleanup
// alike.
func TestUnitChatServiceJobSetsEveryPrerequisite(t *testing.T) {
	raw, err := repofiles.Read(t, ".github/workflows/chat-service-integration.yml")
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]versionControlProviderJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	env := w.Jobs["chat-service-integration"].Env
	for _, s := range chatServices().Services() {
		for _, q := range s.Spec().Prerequisites {
			kind := "vars"
			if q.Secret {
				kind = "secrets"
			}
			if v := env[q.Env]; v != "${{ "+kind+"."+q.Setting+" }}" {
				t.Errorf("chat-service-integration.yml sets %s's %s to %q; want the hosted-chat-services environment's %s %s", s.Spec().Name, q.Env, v, kind, q.Setting)
			}
		}
	}
	directory := DefaultRunDirectory + "/local-machine/chat-service-integration"
	if env["RUN_DIRECTORY"] != directory || !strings.Contains(string(raw), "hashFiles('"+directory+"/deployment.json')") {
		t.Errorf("chat-service-integration.yml's run directory %q or its cleanup's hashFiles is not %s", env["RUN_DIRECTORY"], directory)
	}
}

// A run of cloud-credential-federation hands its features run a tag
// expression narrowed by each dimension flag it is given, and records each
// one in the result's narrowing.
func TestUnitEachFederationDimensionNarrowsTheTagExpression(t *testing.T) {
	const profile = "@cloud-credential-federation and @target:deployed"
	for _, tc := range []struct {
		args     []string
		want     string
		narrowed []string
	}{
		{
			[]string{"--credential-issuing-path", "infraweave-issued-oidc-token"},
			"(" + profile + ") and @credential-issuing-path:infraweave-issued-oidc-token",
			[]string{"credential-issuing-path=infraweave-issued-oidc-token"},
		},
		{
			[]string{"--run-deploys-into-cloud", "azure,gcp"},
			"(" + profile + ") and (@run-deploys-into-cloud:azure or @run-deploys-into-cloud:gcp)",
			[]string{"run-deploys-into-cloud=azure,gcp"},
		},
		{
			[]string{"--worker-pool-cloud", "gcp"},
			"(" + profile + ") and @worker-pool-cloud:gcp",
			[]string{"worker-pool-cloud=gcp"},
		},
		{
			[]string{
				"--credential-issuing-path", "infraweave-issued-oidc-token", "--worker-pool-cloud", "gcp",
				"--run-deploys-into-cloud", "azure",
			},
			"(((" + profile + ") and @credential-issuing-path:infraweave-issued-oidc-token) and @run-deploys-into-cloud:azure) and @worker-pool-cloud:gcp",
			[]string{"credential-issuing-path=infraweave-issued-oidc-token", "run-deploys-into-cloud=azure", "worker-pool-cloud=gcp"},
		},
	} {
		w, errOut, code := cloudRun(t, append([]string{"--capability-profile", "cloud-credential-federation"}, tc.args...)...)
		if code != 1 || len(w.options) != 1 {
			t.Fatalf("%v: %d %s, %d runs", tc.args, code, errOut, len(w.options))
		}
		o := w.options[0]
		if !slices.Equal(o.CapabilityProfiles, []string{"cloud-credential-federation"}) || !slices.Equal(o.Narrowed(), tc.narrowed) {
			t.Errorf("%v: capability profiles %v, narrowed %v; want %v", tc.args, o.CapabilityProfiles, o.Narrowed(), tc.narrowed)
		}
		o.Root, o.Directory, o.Manifest = "/repo", "/run", "/run/acceptance.json"
		inv, err := acceptancerun.Build(o)
		if err != nil {
			t.Fatal(err)
		}
		if got := lookupEnv(inv.Env, acceptancerun.EnvTags); got != tc.want || inv.Tags != tc.want {
			t.Errorf("%v: INFRAWEAVE_ACCEPT_TAGS = %q, tags %q; want %q", tc.args, got, inv.Tags, tc.want)
		}
	}
}

// A dimension value the capability profile does not declare, or a
// dimension it declares none of, is refused before the run provisions
// anything, naming the value and what the profile declares; so is a
// dimension flag without --capability-profile or off the managed cloud
// platform.
func TestUnitAnUndeclaredDimensionValueIsRefusedBeforeProvisioning(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{
			[]string{"--capability-profile", "cloud-credential-federation", "--run-deploys-into-cloud", "azure,mars"},
			`--run-deploys-into-cloud "mars" is no run-deploys-into-cloud value of aws/cloud-credential-federation; it declares aws, azure, gcp`,
		},
		{
			[]string{"--capability-profile", "cloud-credential-federation", "--credential-issuing-path", "static-key"},
			`--credential-issuing-path "static-key" is no credential-issuing-path value of aws/cloud-credential-federation; ` +
				"it declares infraweave-issued-oidc-token, server-assumed-cloud-role, worker-assumed-cloud-role",
		},
		{
			[]string{"--capability-profile", "cloud-credential-federation", "--worker-pool-cloud", "oracle"},
			`--worker-pool-cloud "oracle" is no worker-pool-cloud value of aws/cloud-credential-federation; it declares aws, azure, gcp`,
		},
		{
			[]string{"--capability-profile", "cross-cloud-workers", "--run-deploys-into-cloud", "aws"},
			"--run-deploys-into-cloud narrows a capability profile that declares the dimension run-deploys-into-cloud; " +
				"aws/cross-cloud-workers declares none",
		},
		{
			[]string{"--capability-profile", "vcs-provider-integration", "--version-control-provider", "bitbucket-data-center"},
			`--version-control-provider "bitbucket-data-center" is no version-control-provider value of aws/vcs-provider-integration; ` +
				"it declares github, gitlab, bitbucket-cloud, azure-devops",
		},
		{
			[]string{"--version-control-provider", "github"},
			"--version-control-provider narrows one capability profile's run; name it with --capability-profile",
		},
		{
			[]string{"--credential-issuing-path", "server-assumed-cloud-role"},
			"--credential-issuing-path narrows one capability profile's run; name it with --capability-profile",
		},
	} {
		w, errOut, code := cloudRun(t, tc.args...)
		if code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.args, code, errOut, tc.want)
		}
		if len(w.options) != 0 {
			t.Errorf("%v: a refused run reached RunSuite: %+v", tc.args, w.options)
		}
	}
	_, errOut, code := run(t, "run", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows",
		"--run-deploys-into-cloud", "aws")
	if code != 1 || !strings.Contains(errOut, "--run-deploys-into-cloud is a dimension of a run on managed-cloud-platform") {
		t.Errorf("a dimension on local-machine: %d %s", code, errOut)
	}
}

// run on a cloud hosting environment takes several capability profiles of
// its managed cloud platform, repeated or comma separated, on one
// deployment. A dimension flag narrows one capability profile, so beside
// several it is refused before anything is provisioned, as are a name the
// managed cloud platform does not list and several names off it.
func TestUnitACloudRunTakesSeveralCapabilityProfilesOnOneDeployment(t *testing.T) {
	w, _, code := cloudRun(t, "--capability-profile", "vcs-provider-integration,cross-cloud-workers")
	if code != 1 || len(w.options) != 1 {
		t.Fatalf("run of two capability profiles: %d, %d runs", code, len(w.options))
	}
	if o := w.options[0]; o.Suite.Name != "" || o.Suite.HostingEnvironment != "aws" || o.Dimensions != nil ||
		!slices.Equal(o.CapabilityProfiles, []string{"vcs-provider-integration", "cross-cloud-workers"}) ||
		o.Platform != capabilityprofile.InfrastructureManagedCloudPlatform {
		t.Errorf("the run of two capability profiles had %+v", o)
	}
	w, _, _ = cloudRun(t, "--capability-profile", "cross-cloud-workers", "--capability-profile", "deployed-server-journeys")
	if len(w.options) != 1 || !slices.Equal(w.options[0].CapabilityProfiles, []string{"cross-cloud-workers", "deployed-server-journeys"}) {
		t.Errorf("a repeated --capability-profile ran %+v", w.options)
	}
	out, errOut, code := func() (string, string, int) {
		tl, _ := labTools(t, repository(t))
		return runWith(t, tl, "run", "--hosting-environment", "aws", "--capability-profile", "vcs-provider-integration,cross-cloud-workers",
			"--dry-run", "--output", "json")
	}()
	var dry DryRun
	if code != 0 || json.Unmarshal([]byte(out), &dry) != nil || !slices.Equal(dry.CapabilityProfiles, []string{"aws/cross-cloud-workers", "aws/vcs-provider-integration"}) {
		t.Errorf("the dry run of two capability profiles: %d %s %s", code, out, errOut)
	}
	several := "cross-cloud-workers,vcs-provider-integration"
	for _, tc := range []struct {
		args []string
		want string
	}{
		{
			[]string{"--capability-profile", several, "--worker-pool-cloud", "gcp"},
			"--worker-pool-cloud narrows one capability profile's run, and --capability-profile names 2: cross-cloud-workers, vcs-provider-integration",
		},
		{
			[]string{"--capability-profile", several, "--version-control-provider", "github"},
			"--version-control-provider narrows one capability profile's run, and --capability-profile names 2",
		},
		{
			[]string{"--capability-profile", several, "--credential-issuing-path", "server-assumed-cloud-role"},
			"--credential-issuing-path narrows one capability profile's run, and --capability-profile names 2",
		},
		{
			[]string{"--capability-profile", several, "--run-deploys-into-cloud", "aws"},
			"--run-deploys-into-cloud narrows one capability profile's run, and --capability-profile names 2",
		},
		{
			[]string{"--capability-profile", "cross-cloud-workers,no-such-profile"},
			"aws's managed cloud platform lists no capability profile no-such-profile; it lists ",
		},
		{
			[]string{"--capability-profile", "cross-cloud-workers,object-storage-drivers"},
			"aws's managed cloud platform lists no capability profile object-storage-drivers",
		},
	} {
		w, errOut, code := cloudRun(t, tc.args...)
		if code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.args, code, errOut, tc.want)
		}
		if len(w.options) != 0 {
			t.Errorf("%v: a refused run reached RunSuite: %+v", tc.args, w.options)
		}
	}
	if _, errOut, code := run(t, "run", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows,scim-protocol-compliance"); code != 1 ||
		!strings.Contains(errOut, "local-machine has no managed cloud platform, so a run takes one capability profile; --capability-profile names 2") {
		t.Errorf("several capability profiles on local-machine: %d %s", code, errOut)
	}
	if _, errOut, code := run(
		t,
		"run",
		"--hosting-environment",
		"mars",
		"--capability-profile",
		"a,b",
	); code != 1 ||
		!strings.Contains(errOut, `unknown hosting environment "mars"`) {
		t.Errorf("several capability profiles on an unknown hosting environment: %d %s", code, errOut)
	}
}
