package lab

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/deployedserver"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/azuredevops"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/bitbucketcloud"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/bitbucketdatacenter"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/gitlab"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localk3scluster"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localtestcontainers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/trace"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// RunSettings are run's settings, the run section of infraweave-lab's
// configuration: INFRAWEAVE_LAB_RUN_TAGS sets run.tags.
type RunSettings struct {
	// HostingEnvironment and CapabilityProfile select the definition of
	// test/lab/hosting-environments that run, up and capability-profile
	// show act on.
	HostingEnvironment string `mapstructure:"hosting-environment"`
	CapabilityProfile  string `mapstructure:"capability-profile"`
	// ParallelJobPartition is the pull request partition a capability
	// profile placed in the parallel job partitions runs; empty runs them
	// all.
	ParallelJobPartition string `mapstructure:"parallel-job-partition"`
	// ProvisionedTestInfrastructure stands up another infrastructure than
	// the capability profile's file names.
	ProvisionedTestInfrastructure string `mapstructure:"provisioned-test-infrastructure"`
	// Tags narrows the suite's scenarios with a Cucumber tag expression.
	Tags string `mapstructure:"tags"`
	// Features are the feature files, relative to test/acceptance, the run
	// reads instead of the suite's features.
	Features []string `mapstructure:"features"`
	// Stress is INFRAWEAVE_ACCEPT_STRESS for the run.
	Stress string `mapstructure:"stress"`
	// Directory is the run directory; empty is
	// DefaultRunDirectory/<hosting-environment>/<capability-profile>.
	Directory string `mapstructure:"directory"`
	// Plan is a plan file whose selection the run keeps: the features it
	// selects in the suite's partition, and a suite on any infrastructure but
	// local-testcontainers only when it lists it.
	Plan string `mapstructure:"plan"`
	// RecordFeatures writes the run's feature map, features.json, into the
	// run directory: each feature's coverage apart on local-testcontainers,
	// the whole run's as the suite's entry on any other.
	RecordFeatures bool `mapstructure:"record-features"`
	// All runs the native suite with Go's test cache off and its tests
	// shuffled.
	All bool `mapstructure:"all"`
	// Root is the Terraform root the local-docker-services and
	// local-k3s-cluster infrastructures apply; a relative path is relative
	// to the repository, and empty is localdockerservices.DefaultRoot.
	Root string `mapstructure:"root"`
	// Terraform and Docker are the executables the local-docker-services
	// and local-k3s-cluster infrastructures run; empty is terraform and
	// docker on the PATH.
	Terraform string `mapstructure:"terraform"`
	Docker    string `mapstructure:"docker"`
	// VersionControlProvider is the provider a run on hosted-vcs-providers
	// reaches, as its @version-control-provider: tag's suffix names it.
	VersionControlProvider string `mapstructure:"version-control-provider"`
	// Summary is a file, such as $GITHUB_STEP_SUMMARY, the run appends
	// its outcome to as one Markdown line.
	Summary string `mapstructure:"summary"`
}

// services are the local-docker-services and local-k3s-cluster
// infrastructures' settings of
// s.
func (s RunSettings) services() localdockerservices.Settings {
	return localdockerservices.Settings{Root: s.Root, Terraform: s.Terraform, Docker: s.Docker}
}

// DefaultRunDirectory holds a run's directory when --directory names none,
// relative to the repository: <hosting-environment>/<capability-profile>
// below it, in test/acceptance/out, whose contents a failed CI job uploads.
const DefaultRunDirectory = "test/acceptance/out/lab"

// ErrRun is returned for a run that cannot start.
var ErrRun = errors.New("run")

// tools are what run starts its commands through.
type tools struct {
	commands command.Runner
	goTool   string
	git      string
	// platforms returns the platforms a command run with c in the
	// repository at root can run a suite on.
	platforms func(c *Config, root string) *testinfrastructure.Registry
	// controls returns the failure controls of the local-k3s-cluster infrastructure
	// a command run with c in the repository at root provisions, from
	// base, which names everything but that infrastructure.
	controls func(c *Config, root string, base localk3scluster.Controls) controller
	// dir is where the repository is looked for; empty is the working
	// directory.
	dir     string
	environ func() []string
	// gh returns gh run in the repository at root; nil is the gh on PATH.
	gh func(root string) selection.GH
}

func defaultTools() tools {
	return tools{commands: command.Exec{}, goTool: "go", git: "git", platforms: registry, controls: clusterControls, environ: os.Environ}
}

// registry holds every platform infraweave-lab provides.
func registry(c *Config, root string) *testinfrastructure.Registry {
	var r testinfrastructure.Registry
	r.Register(capabilityprofile.InfrastructureLocalTestcontainers, localtestcontainers.Provisioner{})
	services := localdockerservices.New(c.Run.services(), root)
	services.Deployed = deployedserver.New(c.Run.services(), root)
	r.Register(capabilityprofile.InfrastructureLocalDockerServices, services)
	r.Register(capabilityprofile.InfrastructureLocalK3sCluster, localk3scluster.New(c.Run.services(), root))
	r.Register(
		capabilityprofile.InfrastructureHostedVCSProviders,
		hostedvcsproviders.New(hostedvcsproviders.Settings{Services: c.Run.services(), Provider: c.Run.VersionControlProvider}, root, vcsProviders()),
	)
	return &r
}

// vcsProviders are the providers hosted-vcs-providers runs the vcs suite
// against; a new provider is its package and one line here.
func vcsProviders() *hostedvcsproviders.Registry {
	return hostedvcsproviders.MustRegistry(
		github.Provider{},
		gitlab.Provider{},
		bitbucketcloud.Provider{},
		azuredevops.Provider{},
		bitbucketdatacenter.Provider{},
	)
}

func newRun(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run a capability profile's gherkin feature scenarios or Go packages",
		Long: "run runs one capability profile of test/lab/hosting-environments, selected by\n" +
			"--hosting-environment and --capability-profile, and fails unless it passes:\n\n" +
			"  - a capability profile of gherkin feature scenarios on local-testcontainers runs\n" +
			"    TestAccFeatures: testcontainers starts what each scenario needs, and the\n" +
			"    coverage and cucumber.json go to cover/accept;\n" +
			"  - one on any other infrastructure, its own or the one the flag below names,\n" +
			"    runs TestE2EFeatures:\n" +
			"    the platform provisions a deployment, the scenarios run against its manifest\n" +
			"    acceptance.json, and the platform removes the deployment and verifies its\n" +
			"    absence on every exit; the coverage goes to coverage/ in the run directory;\n" +
			"  - go-acceptance-packages, which runs go-packages, runs every TestAcc test but\n" +
			"    TestAccFeatures in every package, with the coverage in cover/go-acceptance-packages; Go's\n" +
			"    test cache decides which packages run again.\n\n" +
			"make accept and make accept-go-packages call run; it is the only entry point to\n" +
			"the acceptance runs. product-feature-acceptance is placed in the pull request's\n" +
			"parallel job partitions: --parallel-job-partition runs one of them, as each pull\n" +
			"request job does, and without it the run takes them all in one go test.\n\n" +
			"--features runs exactly the listed feature files of the placement.\n" +
			"--plan runs what a plan selects: a capability profile on local-testcontainers runs\n" +
			"the features the plan selects in its partition; any other runs only when the\n" +
			"plan lists it, over those features or, without any, whole. One with nothing\n" +
			"selected prints \"nothing selected\" and exits 0; go-acceptance-packages always\n" +
			"runs. --record-features writes the feature map, features.json, into the run\n" +
			"directory. On local-testcontainers it gives each feature its own GOCOVERDIR, kept\n" +
			"below cover/accept for the coverage baseline; on any other infrastructure, whose\n" +
			"servers are not the harness's subprocesses, the whole run's coverage is the\n" +
			"capability profile's entry. --all runs go-acceptance-packages with Go's test\n" +
			"cache off and its tests shuffled, as make accept ALL=1 and make gate do; gherkin\n" +
			"feature scenarios always run uncached.\n\n" +
			"A run of gherkin feature scenarios passes only when at least one ran and every\n" +
			"step passed, so a skipped or undefined step fails it. The run directory receives\n" +
			"the platform's records, evidence/acceptance.log and result.json, which run also\n" +
			"prints to standard output; progress lines go to standard error.",
		Example: "  # The core parallel job partition; make accept PARALLEL_JOB_PARTITION=core runs the same\n" +
			"  infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition core\n\n" +
			"  # The policy workflows on Terraform-owned Docker services, under FIPS\n" +
			"  infraweave-lab run --hosting-environment local-machine --capability-profile policy-workflows --fips --directory /tmp/lab-policies\n\n" +
			"  # Two feature files of the core partition, narrowed to one tag\n" +
			"  infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance --parallel-job-partition core \\\n" +
			"    --features features/stacks/destroy.feature,features/stacks/dependencies.feature --tags @case:success\n\n" +
			"  # The core features a plan selects\n" +
			"  infraweave-lab plan > plan.json && infraweave-lab run --hosting-environment local-machine \\\n" +
			"    --capability-profile product-feature-acceptance --parallel-job-partition core --plan plan.json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return t.run(cmd) },
	}
	required := []string{flagHostingEnvironment, flagCapabilityProfile}
	selectorFlags(cmd, required, flagHostingEnvironment, flagCapabilityProfile, flagParallelJobPartition)
	setting := func(name, usage string) {
		_ = cmd.Flags().SetAnnotation(name, plan.SettingKey, []string{"run." + name})
		cmd.Flags().Lookup(name).Usage = usage
	}
	cmd.Flags().String("provisioned-test-infrastructure", "", "")
	setting("provisioned-test-infrastructure", "Provisioned test infrastructure to run the capability profile on, in place of the\n"+
		"one its file names.\n"+infrastructureValues+
		"Default: the capability profile's provisioned test infrastructure.\n"+
		"When: to run a local-testcontainers capability profile's gherkin feature scenarios\n"+
		"against Terraform-owned services, such as product-feature-acceptance on\n"+
		"local-docker-services.")
	cmd.Flags().String("tags", "", "")
	setting("tags", "Cucumber tag expression that narrows the capability profile's gherkin feature\n"+
		"scenarios: the run takes those that match both the capability profile's tag\n"+
		"expression and this one.\n"+
		"Values: a tag expression, such as '@case:success and not @vcs'.\n"+
		"Default: INFRAWEAVE_ACCEPT_TAGS from the environment, or no narrowing.\n"+
		"When: to run a few gherkin feature scenarios of a capability profile while you\n"+
		"work on them.")
	cmd.Flags().StringSlice("features", nil, "")
	setting("features", "Feature files to run instead of the capability profile's features; the run\n"+
		"fails unless every gherkin feature scenario came from these files.\n"+
		"Values: paths relative to test/acceptance below the capability profile's feature\n"+
		"path, comma separated or repeated, such as features/stacks/destroy.feature. A\n"+
		"path outside the capability profile's feature path is refused.\n"+
		"Default: the capability profile's features.\n"+
		"When: to run the feature files a plan selects, or the one you are writing.")
	cmd.Flags().String("stress", "", "")
	cmd.Flags().Lookup("stress").NoOptDefVal = acceptancerun.DefaultStress
	setting("stress", "Host stress the acceptance run applies, as INFRAWEAVE_ACCEPT_STRESS.\n"+
		"Values: --stress=<list> of refuse=<share of signed uploads the object store\n"+
		"refuses, 0 to 1>, latency=<delay on each object store request> and\n"+
		"cpus=<CPUs for each run container>, each optional; --stress alone is\n"+
		acceptancerun.DefaultStress+", make accept-stress's default.\n"+
		"Default: none; INFRAWEAVE_ACCEPT_STRESS from the environment, if set, applies.\n"+
		"When: to reproduce the weekly stress run, or a timing failure on a busy host.")
	cmd.Flags().String("directory", "", "")
	setting("directory", "Run directory: the platform's records, the deployment manifest, the evidence\n"+
		"and result.json, and the coverage of a run on any infrastructure but local-testcontainers.\n"+
		"Values: a new or empty directory. One with anything in it is refused, so an\n"+
		"earlier run is never adopted.\n"+
		"Default: "+DefaultRunDirectory+"/<hosting-environment>/<capability-profile> in the\n"+
		"repository, emptied first.\n"+
		"When: in CI, to place the run under the runner's temporary directory; locally,\n"+
		"to keep two runs' records side by side.")
	cmd.Flags().String("plan", "", "")
	setting("plan", "Plan file whose selection the run keeps.\n"+
		"Values: the JSON file infraweave-lab plan printed. A capability profile on\n"+
		"local-testcontainers runs the features the plan selects in its parallel job\n"+
		"partition. Any other capability profile runs only when the plan lists it, over\n"+
		"those features or, without any, whole. A capability profile with nothing\n"+
		"selected prints \"nothing selected\" and exits 0. A plan that selects everything\n"+
		"runs the whole capability profile, and go-acceptance-packages always runs: Go's\n"+
		"test cache decides its packages. --features with --plan is refused.\n"+
		"Default: none; the capability profile runs whole.\n"+
		"When: to run only what a change selects.")
	cmd.Flags().Bool("record-features", false, "")
	setting("record-features", "Write features.json, the feature map, into the run directory: on\n"+
		"local-testcontainers each feature's coverage, from its own GOCOVERDIR below cover/accept;\n"+
		"on any other infrastructure the whole run's, as the capability profile's entry.\n"+
		"Values: true or false. A working tree with uncommitted changes is refused,\n"+
		"because the map is keyed by the commit.\n"+
		"Default: false.\n"+
		"When: in every pull request's product-feature-acceptance, local-machine-capability-profile\n"+
		"and deployed-server-journeys jobs, whose maps the next plans read.")
	cmd.Flags().Bool("all", false, "")
	setting("all", "Turn Go's test cache off and shuffle go-acceptance-packages' tests: -count=1\n"+
		"-shuffle=on. A capability profile of gherkin feature scenarios always runs\n"+
		"uncached, so it refuses --all.\n"+
		"Values: true or false.\n"+
		"Default: false: the cache replays every unchanged package.\n"+
		"When: in a local full run, as make accept ALL=1 and make gate do; never in CI.")
	cmd.Flags().Bool("fips", false, "Build and run under the certified FIPS 140-3 module: GOFIPS140=certified\n"+
		"and GODEBUG=fips140=only, as the Makefile's FIPS=1 sets.\n"+
		"Values: true or false.\n"+
		"Default: false.\n"+
		"When: to reproduce a FIPS shard; it is the fips setting, so INFRAWEAVE_LAB_FIPS\n"+
		"or fips in --config sets it too.")
	dockerServicesFlags(cmd)
	cmd.Flags().String("version-control-provider", "", "")
	setting("version-control-provider", "Version control provider a run on hosted-vcs-providers reaches; other infrastructures\n"+
		"ignore it.\n"+
		"Values: "+strings.Join(vcsProviders().Names(), ", ")+", as each\n"+
		"provider's @version-control-provider: tag names it.\n"+
		"Default: none; a run on hosted-vcs-providers fails without it.\n"+
		"When: with --capability-profile vcs-provider-integration, once for each\n"+
		"provider, as vcs-provider-integration.yml's matrix does.")
	cmd.Flags().String("summary", "", "")
	setting("summary", "File to append the run's outcome to, as one Markdown line: passed, failed with\n"+
		"what failed, or skipped with why.\n"+
		"Values: a path; the file is created when it does not exist.\n"+
		"Default: none; no summary is written.\n"+
		"When: in CI, naming $GITHUB_STEP_SUMMARY.")
	return cmd
}

func (t tools) run(cmd *cobra.Command) error {
	cat, c, err := catalog(cmd)
	if err != nil {
		return err
	}
	s, err := selected(cat, c.Run)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRun, err)
	}
	if err := parallelJobPartition(s, cat.Placement(), c.Run); err != nil {
		return fmt.Errorf("%w: %w", ErrRun, err)
	}
	o := acceptancerun.Options{
		Suite:                s,
		ParallelJobPartition: c.Run.ParallelJobPartition,
		Platform:             capabilityprofile.Infrastructure(c.Run.ProvisionedTestInfrastructure),
		Tags:                 c.Run.Tags,
		Features:             c.Run.Features,
		FIPS:                 c.FIPS,
		Stress:               c.Run.Stress,
		Environ:              t.environ(),
		RecordFeatures:       c.Run.RecordFeatures,
		All:                  c.Run.All,
	}
	if o.Platform == "" {
		o.Platform = s.ProvisionedTestInfrastructure
	}
	if !slices.Contains(capabilityprofile.Infrastructures, o.Platform) {
		return fmt.Errorf("%w: provisioned test infrastructure %q is not one of %v", ErrRun, o.Platform, capabilityprofile.Infrastructures)
	}
	if c.Run.Plan != "" {
		if len(c.Run.Features) > 0 {
			return fmt.Errorf("%w: --plan and --features both choose the features to run; give one", ErrRun)
		}
		pl, err := plan.Read(c.Run.Plan)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrRun, err)
		}
		features, reason := planned(pl, s, c.Run.ParallelJobPartition)
		if reason != "" {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: nothing selected: %s\n", s.ID(), reason)
			return nil
		}
		o.Features = features
	}
	if o.Root, err = repositoryRoot(t.dir); err != nil {
		return err
	}
	p, err := t.platforms(c, o.Root).Lookup(o.Platform)
	if err != nil {
		return fmt.Errorf("%w: suite %s: %w", ErrRun, s.ID(), err)
	}
	if o.Directory, err = runDirectory(o.Root, c.Run.Directory, s); err != nil {
		return err
	}
	lab := acceptancerun.Lab{
		Commands: t.commands, Go: t.goTool, Git: t.git, Out: cmd.OutOrStdout(),
		Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{}),
	}
	var result journal.Result
	if runner, ok := p.(acceptancerun.SuiteRunner); ok {
		result, err = runner.RunSuite(cmd.Context(), lab, o)
	} else {
		result, err = lab.Run(cmd.Context(), p, o)
	}
	if raw, merr := json.Marshal(result); merr == nil {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(raw))
	}
	if c.Run.Summary != "" {
		err = errors.Join(err, appendSummary(c.Run.Summary, result, err))
	}
	if err != nil {
		return fmt.Errorf("%s: %w", s.ID(), err)
	}
	return nil
}

// appendSummary appends the run's outcome to file as one Markdown line:
// passed with its census, skipped with why, or failed with the phases or
// error that failed it.
func appendSummary(file string, r journal.Result, err error) error {
	name := r.CapabilityProfile
	if r.VersionControlProvider != "" {
		name += " on " + r.VersionControlProvider
	}
	var line string
	switch {
	case r.Skipped != "":
		line = fmt.Sprintf("- **%s skipped**, not passed: %s", name, r.Skipped)
	case err == nil && r.Passed:
		line = fmt.Sprintf("- **%s passed**", name)
		if r.Census != nil {
			line += fmt.Sprintf(": %d scenarios, %d steps", r.GherkinFeatureScenarios, r.Steps)
		}
	default:
		var failed []string
		for _, ph := range r.Phases {
			if !ph.Passed {
				failed = append(failed, ph.Name)
			}
		}
		line = fmt.Sprintf("- **%s failed**", name)
		if len(failed) > 0 {
			line += ": " + strings.Join(failed, ", ")
		} else if r.Error != "" {
			line += ": " + strings.SplitN(r.Error, "\n", 2)[0]
		}
	}
	f, ferr := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600) //nolint:gosec // the summary file the caller names
	if ferr != nil {
		return fmt.Errorf("%w: the summary: %w", ErrRun, ferr)
	}
	_, werr := fmt.Fprintln(f, line)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("%w: the summary: %w", ErrRun, werr)
	}
	return nil
}

// repositoryRoot is the nearest directory at or above dir whose go.mod
// declares acceptancerun.Module.
func repositoryRoot(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrRun, err)
	}
	for {
		if module(filepath.Join(dir, "go.mod")) == acceptancerun.Module {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("%w: no directory above the working directory holds the go.mod of %s", ErrRun, acceptancerun.Module)
		}
		dir = parent
	}
}

// module is the module path a go.mod declares, or empty.
func module(file string) string {
	f, err := os.Open(file) //nolint:gosec // a go.mod above the working directory
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		if m, ok := strings.CutPrefix(strings.TrimSpace(lines.Text()), "module "); ok {
			return strings.Trim(strings.TrimSpace(m), `"`)
		}
	}
	return ""
}

// planned is what a plan selects of suite s, narrowed to the parallel job
// partition partition when s is placed in them: the feature files to run,
// nil for the whole suite, or the reason it selects nothing. The native
// suite always runs, since Go's test cache decides its packages, and so
// does every suite of a plan that selects everything. A suite on
// local-testcontainers runs the features the plan selects in its partition below
// its own features, as the matrix's shards do, and nothing without them.
// Any other suite runs only when the plan lists it, and then those
// features too, or the whole suite when there are none: the plan groups
// features by pull request partition alone, so a lab suite, whose
// partition is none of those or which has none, runs whole, as does one
// the plan lists for a changed root. A definition placed in the parallel
// job partitions takes partition's features, or every partition's when
// partition is empty.
func planned(pl *plan.Plan, s capabilityprofile.Definition, partition string) ([]string, string) {
	if s.Runs == capabilityprofile.RunsGoPackages || pl.Everything != nil {
		return nil, ""
	}
	listed := slices.ContainsFunc(pl.CapabilityProfiles.Entries, func(e plan.Entry) bool { return e.Name == s.ID() })
	if s.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureLocalTestcontainers && !listed {
		if pl.CapabilityProfiles.Reason != "" {
			return nil, pl.CapabilityProfiles.Reason
		}
		return nil, "the plan does not list suite " + s.ID()
	}
	var features []string
	for _, q := range pl.Features.ParallelJobPartitions {
		switch {
		case s.GherkinPlacement != capabilityprofile.PlacementParallelJobPartitions:
			if q.Name != s.GherkinPlacement {
				continue
			}
		case partition != "" && q.Name != partition:
			continue
		}
		for _, e := range q.Entries {
			if e.Name == s.GherkinFeaturePath || strings.HasPrefix(e.Name, s.GherkinFeaturePath+"/") {
				features = append(features, e.Name)
			}
		}
	}
	if len(features) == 0 && s.ProvisionedTestInfrastructure == capabilityprofile.InfrastructureLocalTestcontainers {
		if pl.Features.Reason != "" {
			return nil, pl.Features.Reason
		}
		return nil, "the plan selects none of suite " + s.ID() + "'s features"
	}
	return features, ""
}

// runDirectory prepares the run directory: the one --directory names, new
// or empty, or the default, DefaultRunDirectory/<hosting-environment>/<name>
// of d, emptied first as a local-testcontainers run empties cover/accept.
func runDirectory(root, named string, d capabilityprofile.Definition) (string, error) {
	if named == "" {
		dir := filepath.Join(root, filepath.FromSlash(DefaultRunDirectory), d.HostingEnvironment, d.Name)
		if err := os.RemoveAll(dir); err != nil {
			return "", fmt.Errorf("%w: empty %s: %w", ErrRun, dir, err)
		}
		return dir, mkdir(dir)
	}
	dir, err := filepath.Abs(named)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrRun, err)
	}
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) > 0 {
		return "", fmt.Errorf("%w: the run directory %s is not empty; an existing run is never adopted", ErrRun, dir)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%w: %w", ErrRun, err)
	}
	return dir, mkdir(dir)
}

func mkdir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("%w: %w", ErrRun, err)
	}
	return nil
}

func newProgress() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "progress <directory>",
		Short: "Print the acceptance progress traces under a directory every 30 seconds",
		Long: "progress prints the newest record of the first eight progress.jsonl files under\n" +
			"the directory as one line, \"acceptance progress\" and JSON, at once and every 30\n" +
			"seconds until it is interrupted. go test buffers a test's output until the test\n" +
			"ends, and the acceptance suite appends to progress.jsonl as each scenario and\n" +
			"step runs, so progress shows where a running suite is. Each record keeps only\n" +
			"bounded scalar fields, never a request body or an error. It reads the trace\n" +
			"files alone and writes nothing.",
		Example: "  # Beside a running suite\n" +
			"  infraweave-lab progress test/acceptance/out\n\n" +
			"  # One snapshot\n" +
			"  infraweave-lab progress test/acceptance/out --once",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := load(cmd); err != nil {
				return err
			}
			once, _ := cmd.Flags().GetBool("once")
			return trace.Watch(cmd.Context(), args[0], cmd.OutOrStdout(), trace.Interval, once) //nolint:wrapcheck // the trace names it
		},
	}
	cmd.Flags().Bool("once", false, "Print one snapshot and exit.\n"+
		"Values: true or false.\n"+
		"Default: false: print a snapshot every 30 seconds until interrupted.\n"+
		"When: in a script that wants the progress as it stands; it is no setting, so no\n"+
		"variable or file key sets it.")
	return cmd
}
