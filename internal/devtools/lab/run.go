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
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/trace"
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
	// Plan is a plan file whose acc section the native suite runs.
	Plan string `mapstructure:"plan"`
	// RecordFeatures records each feature's coverage apart and writes the
	// run's feature map, features.json, into the run directory.
	RecordFeatures bool `mapstructure:"record-features"`
	// Root is the Terraform root the dockerservices platform applies; a
	// relative path is relative to the repository, and empty is
	// dockerservices.DefaultRoot.
	Root string `mapstructure:"root"`
	// Terraform and Docker are the executables the dockerservices platform
	// runs; empty is terraform and docker on the PATH.
	Terraform string `mapstructure:"terraform"`
	Docker    string `mapstructure:"docker"`
}

// services are the dockerservices platform's settings of s.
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
	// dir is where the repository is looked for; empty is the working
	// directory.
	dir     string
	environ func() []string
}

func defaultTools() tools {
	return tools{commands: command.Exec{}, goTool: "go", git: "git", platforms: registry, environ: os.Environ}
}

// registry holds every platform infraweave-lab provides.
func registry(c *Config, root string) *platform.Registry {
	var r platform.Registry
	r.Register(suite.PlatformContainers, containers.Platform{})
	r.Register(suite.PlatformDockerServices, dockerservices.New(c.Run.services(), root))
	return &r
}

func newRun(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run <suite>",
		Short: "Run a suite's scenarios or packages",
		Long: "run runs a suite of test/lab/suites on its platform, or on --platform: a suite on\n" +
			"platform containers through TestAccFeatures, as make accept PARTITION=<partition>\n" +
			"does, with coverage and cucumber.json in cover/accept; a suite on any other platform\n" +
			"through TestE2EFeatures, against the deployment its platform provisions; and the\n" +
			"native suite, of kind packages, as make accept-native does, or over the acc\n" +
			"packages of --plan. --features runs exactly the listed feature files of the\n" +
			"suite's partition. --record-features gives each feature its own GOCOVERDIR,\n" +
			"writes the feature map, features.json, and merges the coverage into cover/accept.\n" +
			"The run's log and result.json go to --directory.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return t.run(cmd, args[0]) },
	}
	setting := func(name, usage string) {
		_ = cmd.Flags().SetAnnotation(name, plan.SettingKey, []string{"run." + name})
		cmd.Flags().Lookup(name).Usage = usage
	}
	cmd.Flags().String("platform", "", "")
	setting("platform", "platform to run on (default: the suite's)")
	cmd.Flags().String("tags", "", "")
	setting("tags", "Cucumber tag expression that narrows the suite's scenarios (default: INFRAWEAVE_ACCEPT_TAGS)")
	cmd.Flags().StringSlice("features", nil, "")
	setting("features", "feature files, relative to test/acceptance, to run instead of the suite's features")
	cmd.Flags().String("stress", "", "")
	cmd.Flags().Lookup("stress").NoOptDefVal = scenario.DefaultStress
	setting("stress", "INFRAWEAVE_ACCEPT_STRESS for the run; alone, "+scenario.DefaultStress)
	cmd.Flags().String("directory", "", "")
	setting("directory", "new or empty run directory (default: "+DefaultRunDirectory+"/<suite>, emptied)")
	cmd.Flags().String("plan", "", "")
	setting("plan", "plan file whose acc packages the native suite runs")
	cmd.Flags().Bool("record-features", false, "")
	setting("record-features", "give each feature its own GOCOVERDIR and write features.json, the feature map, into the run directory")
	cmd.Flags().Bool("fips", false, "build and run under the certified FIPS 140-3 module, fips140=only")
	dockerServicesFlags(cmd)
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
		FIPS: c.FIPS, Stress: c.Run.Stress, Environ: t.environ(), RecordFeatures: c.Run.RecordFeatures,
	}
	if o.Platform == "" {
		o.Platform = s.Platform
	}
	if !slices.Contains(suite.Platforms, o.Platform) {
		return fmt.Errorf("%w: platform %q is not one of %v", ErrRun, o.Platform, suite.Platforms)
	}
	if c.Run.Plan != "" {
		if s.Kind != suite.KindPackages {
			return fmt.Errorf("%w: --plan selects the packages of a suite of kind %s, and %s runs features", ErrRun, suite.KindPackages, s.Name)
		}
		packages, reason, err := scenario.PlanPackages(c.Run.Plan)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrRun, err)
		}
		if len(packages) == 0 {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: nothing selected: %s\n", s.Name, reason)
			return nil
		}
		o.Packages = packages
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
	result, err := lab.Run(cmd.Context(), p, o)
	if raw, merr := json.Marshal(result); merr == nil {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(raw))
	}
	if err != nil {
		return fmt.Errorf("%s: %w", s.Name, err)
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

// runDirectory prepares the run directory: the one --directory names, new
// or empty, or the default, emptied as make accept empties cover/accept.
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
		Long: "progress prints the newest record of each progress.jsonl under the directory,\n" +
			"bounded and without request bodies or errors, as one JSON line, at once and every\n" +
			"30 seconds, while go test buffers a test's output.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := load(cmd); err != nil {
				return err
			}
			once, _ := cmd.Flags().GetBool("once")
			return trace.Watch(cmd.Context(), args[0], cmd.OutOrStdout(), trace.Interval, once) //nolint:wrapcheck // the trace names it
		},
	}
	cmd.Flags().Bool("once", false, "print one snapshot and exit")
	return cmd
}
