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

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/containers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/deployed"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kubecluster"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/trace"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/azuredevops"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/bitbucketcloud"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/bitbucketdc"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/gitlab"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// RunSettings are run's settings, the run section of infraweave-lab's
// configuration: INFRAWEAVE_LAB_RUN_TAGS sets run.tags.
type RunSettings struct {
	// Platform runs the suite on another platform than its file names.
	Platform string `mapstructure:"platform"`
	// Tags narrows the suite's scenarios with a Cucumber tag expression.
	Tags string `mapstructure:"tags"`
	// Features are the feature files, relative to test/acceptance, the run
	// reads instead of the suite's features.
	Features []string `mapstructure:"features"`
	// Stress is INFRAWEAVE_ACCEPT_STRESS for the run.
	Stress string `mapstructure:"stress"`
	// Directory is the run directory; empty is DefaultRunDirectory/<suite>.
	Directory string `mapstructure:"directory"`
	// Plan is a plan file whose selection the run keeps: the features it
	// selects in the suite's partition, and a suite on any platform but
	// containers only when it lists it.
	Plan string `mapstructure:"plan"`
	// RecordFeatures writes the run's feature map, features.json, into the
	// run directory: each feature's coverage apart on platform containers,
	// the whole run's as the suite's entry on any other.
	RecordFeatures bool `mapstructure:"record-features"`
	// All runs the native suite with Go's test cache off and its tests
	// shuffled.
	All bool `mapstructure:"all"`
	// Root is the Terraform root the dockerservices and kubecluster
	// platforms apply; a relative path is relative to the repository, and
	// empty is dockerservices.DefaultRoot.
	Root string `mapstructure:"root"`
	// Terraform and Docker are the executables the dockerservices and
	// kubecluster platforms run; empty is terraform and docker on the
	// PATH.
	Terraform string `mapstructure:"terraform"`
	Docker    string `mapstructure:"docker"`
	// Provider is the VCS provider a run on platform vcs reaches, as its
	// @lab: tag's suffix names it.
	Provider string `mapstructure:"provider"`
	// Summary is a file, such as $GITHUB_STEP_SUMMARY, the run appends
	// its outcome to as one Markdown line.
	Summary string `mapstructure:"summary"`
}

// services are the dockerservices and kubecluster platforms' settings of
// s.
func (s RunSettings) services() dockerservices.Settings {
	return dockerservices.Settings{Root: s.Root, Terraform: s.Terraform, Docker: s.Docker}
}

// DefaultRunDirectory holds a run's directory when --directory names none,
// relative to the repository: test/acceptance/out, whose contents a failed
// CI job uploads.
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
	platforms func(c *Config, root string) *platform.Registry
	// controls returns the failure controls of the kubecluster platform
	// a command run with c in the repository at root provisions, from
	// base, which names everything but that platform.
	controls func(c *Config, root string, base kubecluster.Controls) controller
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
func registry(c *Config, root string) *platform.Registry {
	var r platform.Registry
	r.Register(suite.PlatformContainers, containers.Platform{})
	services := dockerservices.New(c.Run.services(), root)
	services.Deployed = deployed.New(c.Run.services(), root)
	r.Register(suite.PlatformDockerServices, services)
	r.Register(suite.PlatformKubeCluster, kubecluster.New(c.Run.services(), root))
	r.Register(suite.PlatformVCS, vcsplatform.New(vcsplatform.Settings{Services: c.Run.services(), Provider: c.Run.Provider}, root, vcsProviders()))
	return &r
}

// vcsProviders are the providers platform vcs runs the vcs suite
// against; a new provider is its package and one line here.
func vcsProviders() *vcsplatform.Registry {
	return vcsplatform.MustRegistry(
		github.Provider{},
		gitlab.Provider{},
		bitbucketcloud.Provider{},
		azuredevops.Provider{},
		bitbucketdc.Provider{},
	)
}

func newRun(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run <suite>",
		Short: "Run a suite's scenarios or packages",
		Long: "run runs one suite of test/lab/suites and fails unless it passes:\n\n" +
			"  - a features suite on platform containers runs TestAccFeatures: testcontainers\n" +
			"    starts what each scenario needs, and the coverage and cucumber.json go to\n" +
			"    cover/accept;\n" +
			"  - a features suite on any other platform, its own or --platform's, runs\n" +
			"    TestE2EFeatures: the platform provisions a deployment, the scenarios run\n" +
			"    against its manifest acceptance.json, and the platform removes the deployment\n" +
			"    and verifies its absence on every exit; the coverage goes to coverage/ in the\n" +
			"    run directory;\n" +
			"  - the native suite, of kind packages, runs every TestAcc test but\n" +
			"    TestAccFeatures in every package, with the coverage in cover/native; Go's\n" +
			"    test cache decides which packages run again.\n\n" +
			"make accept and make accept-native call run; it is the only entry point to the\n" +
			"acceptance suites.\n\n" +
			"--features runs exactly the listed feature files of the suite's partition.\n" +
			"--plan runs what a plan selects: a suite on platform containers runs the\n" +
			"features the plan selects in its partition; any other suite runs only when the\n" +
			"plan lists it, over those features or, without any, whole. A suite with nothing\n" +
			"selected prints \"nothing selected\" and exits 0; the native suite always runs.\n" +
			"--record-features writes the feature map, features.json, into the run directory.\n" +
			"On platform containers it gives each feature its own GOCOVERDIR, kept below\n" +
			"cover/accept for the coverage baseline; on any other platform, whose servers are\n" +
			"not the harness's subprocesses, the whole run's coverage is the suite's entry.\n" +
			"--all runs the native suite with Go's test cache off and its tests shuffled, as\n" +
			"make accept ALL=1 and make gate do; a features suite always runs uncached.\n\n" +
			"A features run passes only when at least one scenario ran and every step passed,\n" +
			"so a skipped or undefined step fails it. The run directory receives the platform's\n" +
			"records, evidence/acceptance.log and result.json, which run also prints to\n" +
			"standard output; progress lines go to standard error.",
		Example: "  # The core partition; make accept PARTITION=core runs the same\n" +
			"  infraweave-lab run core\n\n" +
			"  # The policies suite on Terraform-owned Docker services, under FIPS\n" +
			"  infraweave-lab run policies --fips --directory /tmp/lab-policies\n\n" +
			"  # Two feature files of the core partition, narrowed to one tag\n" +
			"  infraweave-lab run core --features features/stacks/destroy.feature,features/stacks/dependencies.feature --tags @case:success\n\n" +
			"  # The core features a plan selects\n" +
			"  infraweave-lab plan > plan.json && infraweave-lab run core --plan plan.json",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return t.run(cmd, args[0]) },
	}
	setting := func(name, usage string) {
		_ = cmd.Flags().SetAnnotation(name, plan.SettingKey, []string{"run." + name})
		cmd.Flags().Lookup(name).Usage = usage
	}
	cmd.Flags().String("platform", "", "")
	setting("platform", "Platform to run the suite on, in place of the one its file names.\n"+platformValues+
		"Default: the suite's platform.\n"+
		"When: to run a containers suite's scenarios against Terraform-owned services,\n"+
		"such as run core --platform dockerservices.")
	cmd.Flags().String("tags", "", "")
	setting("tags", "Cucumber tag expression that narrows the suite's scenarios: the run takes the\n"+
		"scenarios that match both the suite's tags and this expression.\n"+
		"Values: a tag expression, such as '@case:success and not @vcs'.\n"+
		"Default: INFRAWEAVE_ACCEPT_TAGS from the environment, or no narrowing.\n"+
		"When: to run a few scenarios of a suite while you work on them.")
	cmd.Flags().StringSlice("features", nil, "")
	setting("features", "Feature files to run instead of the suite's features; the run fails unless\n"+
		"every scenario came from these files.\n"+
		"Values: paths relative to test/acceptance below the suite's features, comma\n"+
		"separated or repeated, such as features/stacks/destroy.feature. A path outside\n"+
		"the suite's features is refused.\n"+
		"Default: the suite's features.\n"+
		"When: to run the feature files a plan selects, or the one you are writing.")
	cmd.Flags().String("stress", "", "")
	cmd.Flags().Lookup("stress").NoOptDefVal = scenario.DefaultStress
	setting("stress", "Host stress the acceptance suite applies, as INFRAWEAVE_ACCEPT_STRESS.\n"+
		"Values: --stress=<list> of refuse=<share of signed uploads the object store\n"+
		"refuses, 0 to 1>, latency=<delay on each object store request> and\n"+
		"cpus=<CPUs for each run container>, each optional; --stress alone is\n"+
		scenario.DefaultStress+", make accept-stress's default.\n"+
		"Default: none; INFRAWEAVE_ACCEPT_STRESS from the environment, if set, applies.\n"+
		"When: to reproduce the weekly stress run, or a timing failure on a busy host.")
	cmd.Flags().String("directory", "", "")
	setting("directory", "Run directory: the platform's records, the deployment manifest, the evidence\n"+
		"and result.json, and the coverage of a run on any platform but containers.\n"+
		"Values: a new or empty directory. One with anything in it is refused, so an\n"+
		"earlier run is never adopted.\n"+
		"Default: "+DefaultRunDirectory+"/<suite> in the repository, emptied first.\n"+
		"When: in CI, to place the run under the runner's temporary directory; locally,\n"+
		"to keep two runs' records side by side.")
	cmd.Flags().String("plan", "", "")
	setting("plan", "Plan file whose selection the run keeps.\n"+
		"Values: the JSON file infraweave-lab plan printed. A suite on platform containers\n"+
		"runs the features the plan selects in its partition. Any other suite runs only\n"+
		"when the plan lists it, over those features or, without any, whole. A suite with\n"+
		"nothing selected prints \"nothing selected\" and exits 0. A plan that selects\n"+
		"everything runs the whole suite, and the native suite always runs: Go's test\n"+
		"cache decides its packages. --features with --plan is refused.\n"+
		"Default: none; the suite runs whole.\n"+
		"When: to run only what a change selects.")
	cmd.Flags().Bool("record-features", false, "")
	setting("record-features", "Write features.json, the feature map, into the run directory: on platform\n"+
		"containers each feature's coverage, from its own GOCOVERDIR below cover/accept;\n"+
		"on any other platform the whole run's, as the suite's entry.\n"+
		"Values: true or false. A working tree with uncommitted changes is refused,\n"+
		"because the map is keyed by the commit.\n"+
		"Default: false.\n"+
		"When: in every pull request's accept and lab-suite jobs, whose maps the next\n"+
		"plans read.")
	cmd.Flags().Bool("all", false, "")
	setting("all", "Turn Go's test cache off and shuffle the native suite's tests: -count=1\n"+
		"-shuffle=on. A features suite always runs uncached, so it refuses --all.\n"+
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
	cmd.Flags().String("provider", "", "")
	setting("provider", "VCS provider a run on platform vcs reaches; other platforms ignore it.\n"+
		"Values: "+strings.Join(vcsProviders().Names(), ", ")+", as each\n"+
		"provider's @lab: tag names it.\n"+
		"Default: none; a run on platform vcs fails without it.\n"+
		"When: run vcs --provider <provider>, once for each provider, as vcs-lab.yml's\n"+
		"matrix does.")
	cmd.Flags().String("summary", "", "")
	setting("summary", "File to append the run's outcome to, as one Markdown line: passed, failed with\n"+
		"what failed, or skipped with why.\n"+
		"Values: a path; the file is created when it does not exist.\n"+
		"Default: none; no summary is written.\n"+
		"When: in CI, naming $GITHUB_STEP_SUMMARY.")
	return cmd
}

func (t tools) run(cmd *cobra.Command, name string) error {
	c, err := load(cmd)
	if err != nil {
		return err
	}
	cat, err := suite.Load()
	if err != nil {
		return fmt.Errorf("suite files: %w", err)
	}
	s, err := cat.Suite(name)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRun, err)
	}
	o := scenario.Options{
		Suite: s, Platform: suite.Platform(c.Run.Platform), Tags: c.Run.Tags, Features: c.Run.Features,
		FIPS: c.FIPS, Stress: c.Run.Stress, Environ: t.environ(), RecordFeatures: c.Run.RecordFeatures, All: c.Run.All,
	}
	if o.Platform == "" {
		o.Platform = s.Platform
	}
	if !slices.Contains(suite.Platforms, o.Platform) {
		return fmt.Errorf("%w: platform %q is not one of %v", ErrRun, o.Platform, suite.Platforms)
	}
	if c.Run.Plan != "" {
		if len(c.Run.Features) > 0 {
			return fmt.Errorf("%w: --plan and --features both choose the features to run; give one", ErrRun)
		}
		pl, err := plan.Read(c.Run.Plan)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrRun, err)
		}
		features, reason := planned(pl, s)
		if reason != "" {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: nothing selected: %s\n", s.Name, reason)
			return nil
		}
		o.Features = features
	}
	if o.Root, err = repositoryRoot(t.dir); err != nil {
		return err
	}
	p, err := t.platforms(c, o.Root).Lookup(o.Platform)
	if err != nil {
		return fmt.Errorf("%w: suite %s: %w", ErrRun, s.Name, err)
	}
	if o.Directory, err = runDirectory(o.Root, c.Run.Directory, s.Name); err != nil {
		return err
	}
	lab := scenario.Lab{
		Commands: t.commands, Go: t.goTool, Git: t.git, Out: cmd.OutOrStdout(),
		Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{}),
	}
	var result journal.Result
	if runner, ok := p.(scenario.SuiteRunner); ok {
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
		return fmt.Errorf("%s: %w", s.Name, err)
	}
	return nil
}

// appendSummary appends the run's outcome to file as one Markdown line:
// passed with its census, skipped with why, or failed with the phases or
// error that failed it.
func appendSummary(file string, r journal.Result, err error) error {
	name := r.Suite
	if r.Provider != "" {
		name += " on " + r.Provider
	}
	var line string
	switch {
	case r.Skipped != "":
		line = fmt.Sprintf("- **%s skipped**, not passed: %s", name, r.Skipped)
	case err == nil && r.Passed:
		line = fmt.Sprintf("- **%s passed**", name)
		if r.Census != nil {
			line += fmt.Sprintf(": %d scenarios, %d steps", r.Scenarios, r.Steps)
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
// declares scenario.Module.
func repositoryRoot(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrRun, err)
	}
	for {
		if module(filepath.Join(dir, "go.mod")) == scenario.Module {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("%w: no directory above the working directory holds the go.mod of %s", ErrRun, scenario.Module)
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

// planned is what a plan selects of suite s: the feature files to run,
// nil for the whole suite, or the reason it selects nothing. The native
// suite always runs, since Go's test cache decides its packages, and so
// does every suite of a plan that selects everything. A suite on platform
// containers runs the features the plan selects in its partition below
// its own features, as the matrix's shards do, and nothing without them.
// Any other suite runs only when the plan lists it, and then those
// features too, or the whole suite when there are none: the plan groups
// features by pull request partition alone, so a lab suite, whose
// partition is none of those or which has none, runs whole, as does one
// the plan lists for a changed root.
func planned(pl *plan.Plan, s suite.Suite) ([]string, string) {
	if s.Kind == suite.KindPackages || pl.Everything != nil {
		return nil, ""
	}
	listed := slices.ContainsFunc(pl.Suites.Entries, func(e plan.Entry) bool { return e.Name == s.Name })
	if s.Platform != suite.PlatformContainers && !listed {
		if pl.Suites.Reason != "" {
			return nil, pl.Suites.Reason
		}
		return nil, "the plan does not list suite " + s.Name
	}
	var features []string
	for _, q := range pl.Features.Partitions {
		if q.Name != s.Partition {
			continue
		}
		for _, e := range q.Entries {
			if e.Name == s.Features || strings.HasPrefix(e.Name, s.Features+"/") {
				features = append(features, e.Name)
			}
		}
	}
	if len(features) == 0 && s.Platform == suite.PlatformContainers {
		if pl.Features.Reason != "" {
			return nil, pl.Features.Reason
		}
		return nil, "the plan selects none of suite " + s.Name + "'s features"
	}
	return features, ""
}

// runDirectory prepares the run directory: the one --directory names, new
// or empty, or the default, emptied first as a containers run empties
// cover/accept.
func runDirectory(root, named, suiteName string) (string, error) {
	if named == "" {
		dir := filepath.Join(root, filepath.FromSlash(DefaultRunDirectory), suiteName)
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
