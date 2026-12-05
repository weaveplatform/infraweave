package lab

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/containers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kubecluster"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/trace"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// RunSettings are run's settings, the run section of infraweave-lab's
// configuration: INFRAWEAVE_LAB_RUN_TAGS sets run.tags.
type RunSettings struct {
	// Platform runs the suite on another platform than its file names.
	Platform string `mapstructure:"platform"`
	// Provider selects the VCS suite's provider.
	Provider string `mapstructure:"provider"`
	// Tags narrows the suite's scenarios with a Cucumber tag expression.
	Tags string `mapstructure:"tags"`
	// Features are the feature files, relative to test/acceptance, the run
	// reads instead of the suite's features.
	Features []string `mapstructure:"features"`
	// Stress is INFRAWEAVE_ACCEPT_STRESS for the run.
	Stress string `mapstructure:"stress"`
	// Directory is the run directory. Cloud suites default to an owner
	// directory under DefaultRunDirectory/<suite>.
	Directory string `mapstructure:"directory"`
	// Plan is a plan file whose acc section the native suite runs.
	Plan string `mapstructure:"plan"`
	// RecordFeatures records each feature's coverage apart and writes the
	// run's feature map, features.json, into the run directory.
	RecordFeatures bool     `mapstructure:"record-features"`
	Packages       []string `mapstructure:"packages"`
	Full           bool     `mapstructure:"full"`
	// Root is the Terraform root the dockerservices and kubecluster
	// platforms apply; a relative path is relative to the repository, and
	// empty is dockerservices.DefaultRoot.
	Root string `mapstructure:"root"`
	// Terraform and Docker are the executables the dockerservices and
	// kubecluster platforms run; empty is terraform and docker on the
	// PATH.
	Terraform       string   `mapstructure:"terraform"`
	Docker          string   `mapstructure:"docker"`
	CloudInputs     []string `mapstructure:"cloud-inputs"`
	Cloud           string   `mapstructure:"cloud"`
	WorkerArtifacts string   `mapstructure:"worker-artifacts"`
	ServerImage     string   `mapstructure:"server-image"`
	StateBucket     string   `mapstructure:"state-bucket"`
	StateRegion     string   `mapstructure:"state-region"`
	StateProfile    string   `mapstructure:"state-profile"`
	Owner           string   `mapstructure:"owner"`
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
}

func defaultTools() tools {
	return tools{commands: command.Exec{}, goTool: "go", git: "git", platforms: registry, controls: clusterControls, environ: os.Environ}
}

// registry holds every platform infraweave-lab provides.
func registry(c *Config, root string) *platform.Registry {
	var r platform.Registry
	r.Register(suite.PlatformContainers, containers.Platform{})
	r.Register(suite.PlatformDockerServices, dockerservices.New(c.Run.services(), root))
	r.Register(suite.PlatformKubeCluster, kubecluster.New(c.Run.services(), root))
	return &r
}

func newRun(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run <suite>",
		Short: "Run a suite's scenarios or packages",
		Long: "run runs one suite of test/lab/suites and fails unless it passes:\n\n" +
			"  - a features suite on platform containers runs TestAccFeatures, as make accept\n" +
			"    PARTITION=<partition> does: testcontainers starts what each scenario needs,\n" +
			"    and the coverage and cucumber.json go to cover/accept;\n" +
			"  - a features suite on any other platform, its own or --platform's, runs\n" +
			"    TestE2EFeatures: the platform provisions a deployment, the scenarios run\n" +
			"    against its manifest acceptance.json, and the platform removes the deployment\n" +
			"    and verifies its absence on every exit; the coverage goes to coverage/ in the\n" +
			"    run directory;\n" +
			"  - the native suite, of kind packages, runs every TestAcc test but\n" +
			"    TestAccFeatures, as make accept-native does, or only the acc packages of\n" +
			"    --plan, with the coverage in cover/native.\n\n" +
			"--features runs exactly the listed feature files of the suite's partition.\n" +
			"--record-features gives each feature its own GOCOVERDIR, writes the feature map,\n" +
			"features.json, into the run directory, and merges the coverage into cover/accept.\n\n" +
			"A features run passes only when at least one scenario ran and every step passed,\n" +
			"so a skipped or undefined step fails it. The run directory receives the platform's\n" +
			"records, evidence/acceptance.log and result.json, which run also prints to\n" +
			"standard output; progress lines go to standard error.",
		Example: "  # The core partition, as make accept PARTITION=core runs it\n" +
			"  infraweave-lab run core\n\n" +
			"  # The policies suite on Terraform-owned Docker services, under FIPS\n" +
			"  infraweave-lab run policies --fips --directory /tmp/lab-policies\n\n" +
			"  # Two feature files of the core partition, narrowed to one tag\n" +
			"  infraweave-lab run core --features features/stacks/destroy.feature,features/stacks/dependencies.feature --tags @case:success\n\n" +
			"  # The native packages a plan selects\n" +
			"  infraweave-lab plan > plan.json && infraweave-lab run native --plan plan.json",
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
	cmd.Flags().String("provider", "", "")
	setting("provider", "VCS provider to provision.\n"+
		"Values: github, gitlab, bitbucket-cloud, bitbucket-dc, azure-devops.\n"+
		"Default: none.\n"+
		"When: required for run vcs on the vcs platform.")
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
		"Default: "+DefaultRunDirectory+"/<suite> in the repository. Cloud suites use\n"+
		"a new <owner> subdirectory and VCS uses a new run directory. Other suites\n"+
		"empty their default directory first.\n"+
		"When: in CI, to place the run under the runner's temporary directory; locally,\n"+
		"to keep two runs' records side by side.")
	cmd.Flags().String("plan", "", "")
	setting("plan", "Plan file that selects this run's packages, feature files or suite.\n"+
		"Values: the JSON file infraweave-lab plan printed.\n"+
		"Default: none; run the complete suite.\n"+
		"When: to run only the workload selected for a change.")
	cmd.Flags().StringSlice("packages", nil, "")
	setting("packages", "Packages of the native acceptance suite.\n"+
		"Values: package patterns accepted by go test, comma-separated or repeated.\n"+
		"Default: ./... unless a local plan narrows it.\n"+
		"When: to override native package selection.")
	cmd.Flags().Bool("full", false, "")
	setting("full", "Run without test result caching and shuffle tests.\n"+
		"Values: true or false.\n"+
		"Default: false.\n"+
		"When: for a local full run, including make gate.")
	cmd.Flags().Bool("record-features", false, "")
	setting("record-features", "Give each feature its own GOCOVERDIR and write features.json, the feature map,\n"+
		"into the run directory, then merge the coverage into cover/accept.\n"+
		"Values: true or false. A working tree with uncommitted changes is refused,\n"+
		"because the map is keyed by the commit.\n"+
		"Default: false.\n"+
		"When: on merge-queue and main runs that refresh the selection maps.")
	cmd.Flags().Bool("fips", false, "Build and run under the certified FIPS 140-3 module: GOFIPS140=certified\n"+
		"and GODEBUG=fips140=only, as the Makefile's FIPS=1 sets.\n"+
		"Values: true or false.\n"+
		"Default: false.\n"+
		"When: to reproduce a FIPS shard; it is the fips setting, so INFRAWEAVE_LAB_FIPS\n"+
		"or fips in --config sets it too.")
	dockerServicesFlags(cmd)
	cloudRunFlags(cmd)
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
	if s.Kind == suite.KindCloudChecks {
		return t.runFixture(cmd, c, s)
	}
	if c.Run.Cloud != "" {
		return fmt.Errorf("%w: --cloud selects one cloud for objectstore-cloud or kek-cloud", ErrRun)
	}
	o := scenario.Options{
		Suite: s, Platform: suite.Platform(c.Run.Platform), Tags: c.Run.Tags, Features: c.Run.Features,
		FIPS: c.FIPS, Stress: c.Run.Stress, Environ: t.environ(), RecordFeatures: c.Run.RecordFeatures,
		Packages: c.Run.Packages, Full: c.Run.Full,
	}
	if o.Platform == "" {
		o.Platform = s.Platform
	}
	if c.Run.Owner != "" {
		if !managedCloud(o.Platform) {
			return fmt.Errorf("%w: --owner requires a managed cloud platform", ErrRun)
		}
		o.Owner = c.Run.Owner
	}
	if !slices.Contains(suite.Platforms, o.Platform) {
		return fmt.Errorf("%w: platform %q is not one of %v", ErrRun, o.Platform, suite.Platforms)
	}
	run, err := applyRunPlan(c.Run.Plan, &o)
	if err != nil {
		return err
	}
	if !run {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: nothing selected\n", s.Name)
		return nil
	}
	if o.Root, err = repositoryRoot(t.dir); err != nil {
		return err
	}
	p, err := t.suitePlatform(c, &o)
	if err != nil {
		return fmt.Errorf("%w: suite %s: %w", ErrRun, s.Name, err)
	}
	if managedCloud(o.Platform) {
		if o.Owner == "" {
			o.Owner = journal.NewOwner()
		}
		o.Directory, err = cloudRunDirectory(o.Root, c.Run.Directory, s.Name, o.Owner)
	} else {
		o.Directory, err = runDirectory(o.Root, c.Run.Directory, s.Name)
	}
	if err != nil {
		return err
	}
	if managedCloud(o.Platform) && c.Run.Directory == "" {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "cloud run directory %s\n", o.Directory)
	}
	lab := scenario.Lab{
		Commands: t.commands, Go: t.goTool, Git: t.git, Out: cmd.OutOrStdout(),
		Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{}),
	}
	result, err := lab.Run(cmd.Context(), p, o)
	if raw, merr := json.Marshal(result); merr == nil {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(raw))
	}
	if err != nil {
		return fmt.Errorf("%s: %w", s.Name, err)
	}
	return nil
}

func (t tools) suitePlatform(c *Config, o *scenario.Options) (platform.Platform, error) {
	if o.Suite.Kind == suite.KindCloudChecks {
		return nil, fmt.Errorf("%w: cloud fixtures use run %s", ErrRun, o.Suite.Name)
	}
	if o.Suite.Platform == suite.PlatformVCS && o.Platform != suite.PlatformVCS {
		return nil, fmt.Errorf("%w: run vcs uses the vcs platform and requires --provider", ErrRun)
	}
	if o.Platform != suite.PlatformVCS {
		if c.Run.Provider != "" {
			return nil, fmt.Errorf("%w: --provider is only for the vcs platform", ErrRun)
		}
		if managedCloud(o.Suite.Platform) || managedCloud(o.Platform) {
			if o.Platform != o.Suite.Platform {
				return nil, fmt.Errorf("%w: use the worker suite for the cloud you want to run", ErrRun)
			}
			return t.workerPlatform(c, o.Root)
		}
		//nolint:wrapcheck // the caller adds the suite name to the registry's error
		return t.platforms(c, o.Root).Lookup(o.Platform)
	}
	if o.Suite.Platform != suite.PlatformVCS {
		return nil, fmt.Errorf("%w: the vcs platform runs the vcs suite", ErrRun)
	}
	if c.Run.Provider == "" {
		return nil, fmt.Errorf("%w: --provider is required for the vcs platform", ErrRun)
	}
	p, err := vcsplatform.New(vcsplatform.Settings{
		Repository: o.Root, Terraform: c.Run.Terraform, Docker: c.Run.Docker, Go: t.goTool,
		Local: dockerservices.New(c.Run.services(), o.Root), Provider: c.Run.Provider, Runner: t.commands, Env: t.environ(),
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRun, err)
	}
	tags := "@lab:" + c.Run.Provider
	if o.Tags != "" {
		tags += " and (" + o.Tags + ")"
	}
	o.Tags = tags
	if len(o.Features) == 0 {
		selected := o.Suite
		selected.Tags = o.Tags
		if o.Suite.Tags != "" {
			selected.Tags = "(" + o.Suite.Tags + ") and (" + o.Tags + ")"
		}
		o.Features, err = plan.SuiteFeatures(o.Root, selected)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrRun, err)
		}
		// Source scenarios see the fixed history. Webhook and feedback
		// scenarios then push new commits to the same repositories.
		order := []string{"features/vcs/sources.feature", "features/vcs/webhooks.feature", "features/vcs/feedback.feature"}
		sort.SliceStable(o.Features, func(i, j int) bool {
			return featureOrder(order, o.Features[i]) < featureOrder(order, o.Features[j])
		})
	}
	return p, nil
}

func featureOrder(order []string, feature string) int {
	if i := slices.Index(order, feature); i >= 0 {
		return i
	}
	return len(order)
}

func applyRunPlan(file string, o *scenario.Options) (bool, error) {
	if file == "" || len(o.Packages) > 0 || len(o.Features) > 0 {
		return true, nil
	}
	selection, err := plan.Read(file)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrRun, err)
	}
	if selection.Everything != nil {
		return true, nil
	}
	if o.Suite.Kind == suite.KindPackages {
		packages, _, err := scenario.PlanPackages(file)
		if err != nil {
			return false, fmt.Errorf("%w: %w", ErrRun, err)
		}
		o.Packages = packages
		return len(packages) != 0, nil
	}
	for _, partition := range selection.Features.Partitions {
		if o.Platform == suite.PlatformContainers && partition.Name == o.Suite.Partition {
			for _, feature := range partition.Entries {
				o.Features = append(o.Features, feature.Name)
			}
			return len(o.Features) != 0, nil
		}
	}
	return slices.ContainsFunc(selection.Suites.Entries, func(entry plan.Entry) bool {
		return entry.Name == o.Suite.Name
	}), nil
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

// cloudRunDirectory reserves a default directory for one owner. A second
// invocation with the same owner cannot reuse the directory, even before
// the first has written its receipt.
func cloudRunDirectory(root, named, suiteName, owner string) (string, error) {
	if err := journal.CheckOwner(owner); err != nil {
		return "", fmt.Errorf("%w: %w", ErrRun, err)
	}
	if named != "" {
		return runDirectory(root, named, suiteName)
	}
	parent := filepath.Join(root, filepath.FromSlash(DefaultRunDirectory), suiteName)
	if err := mkdir(parent); err != nil {
		return "", err
	}
	directory := filepath.Join(parent, owner)
	if err := os.Mkdir(directory, 0o700); errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("%w: the cloud run directory %s already exists", ErrRun, directory)
	} else if err != nil {
		return "", fmt.Errorf("%w: create cloud run directory: %w", ErrRun, err)
	}
	return directory, nil
}

// runDirectory prepares the run directory: the one --directory names, new
// or empty, or the default, emptied as make accept empties cover/accept.
func runDirectory(root, named, suiteName string) (string, error) {
	if named == "" {
		dir := filepath.Join(root, filepath.FromSlash(DefaultRunDirectory), suiteName)
		if suiteName == "vcs" {
			if err := mkdir(dir); err != nil {
				return "", err
			}
			run, err := os.MkdirTemp(dir, "run-")
			if err != nil {
				return "", fmt.Errorf("%w: create VCS run in %s: %w", ErrRun, dir, err)
			}
			return run, nil
		}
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
