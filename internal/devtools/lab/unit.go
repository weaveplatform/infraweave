package lab

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/mtimes"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/perpackage"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
)

// UnitSettings are unit's settings, the unit section of infraweave-lab's
// configuration.
type UnitSettings struct {
	// Packages are the go list patterns run, space separated.
	Packages string `mapstructure:"packages"`
	// Profile is the merged coverage profile, relative to the repository
	// root unless absolute.
	Profile string `mapstructure:"profile"`
	// All runs with the cache off and the tests shuffled.
	All bool `mapstructure:"all"`
	// Parallel is how many packages run at once; zero is the CPU count.
	Parallel int `mapstructure:"parallel"`
}

// UnitProfile is unit's default profile, where make cover finds it.
const UnitProfile = "cover/unit/coverage.out"

// unitFlags are every package's go test flags: the race detector and the
// TestUnit tests, both of which Go's test cache keeps. The repository-wide
// tests, TestUnitRepository..., read the whole tree, so a change to any
// file would rerun them and select their package: they run once, in make
// docs-check, and record no reads.
var unitFlags = []string{"-race", "-run", "^TestUnit", "-skip", "^TestUnitRepository"}

// fullRunFlags turn the cache off and shuffle the tests, so a full run
// shows a test that depends on order.
var fullRunFlags = []string{"-count=1", "-shuffle=on"}

// runVariablePrefixes begin the names of the variables GitHub Actions sets
// for one run: its ref and head branch, its run ID and attempt, and each
// step's files, such as GITHUB_OUTPUT. Go's test cache keys a test on the
// value of every variable it reads, as t.Setenv does before it sets one, so
// a test that read one would rerun on every pull request. A TestUnit test
// needs nothing of the run, so unit runs the tests without them, as on a
// developer's machine.
var runVariablePrefixes = []string{"GITHUB_", "RUNNER_", "ACTIONS_"}

// unitEnviron is env without the variables runVariablePrefixes name.
// Windows names variables case-insensitively, so the names compare in
// upper case.
func unitEnviron(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(runVariablePrefixes, func(p string) bool {
			return strings.HasPrefix(strings.ToUpper(name), p)
		})
	})
}

func newUnit(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "unit",
		Short: "Run every TestUnit test, one go test per package on Go's test cache",
		Long: "unit runs go test -race -run '^TestUnit' -skip '^TestUnitRepository' once per\n" +
			"package of --packages, a CPU count at a time, each with the module-wide\n" +
			"-coverpkg, and merges their coverage profiles into --profile. The\n" +
			"repository-wide tests it skips read the whole tree; make docs-check runs them.\n" +
			"One invocation per package keeps each package's cache\n" +
			"entry keyed on its own test binary, so Go reruns only the packages whose test\n" +
			"binary, opened files or read variables changed and replays the rest, coverage\n" +
			"included. The tests run without the variables GitHub Actions sets for a run,\n" +
			"GITHUB_*, RUNNER_* and ACTIONS_*, so no pull request's ref reruns a package.\n" +
			"Each package's output prints whole as it finishes. --all turns the\n" +
			"cache off and shuffles the tests, as make test ALL=1 and make gate do; CI never\n" +
			"shuffles. --fips runs under the certified FIPS 140-3 module.",
		Example: "  # make test\n" +
			"  infraweave-lab unit\n\n" +
			"  # make test ALL=1\n" +
			"  infraweave-lab unit --all\n\n" +
			"  infraweave-lab unit --packages './internal/devtools/... ./pkg/sdk'",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := load(cmd)
			if err != nil {
				return err
			}
			return t.unit(cmd, c)
		},
	}
	setting := func(name, key string) {
		_ = cmd.Flags().SetAnnotation(name, testselection.SettingKey, []string{key})
	}
	cmd.Flags().String("packages", "./...", "Packages to run, as go list patterns.\n"+
		"Values: space-separated patterns relative to the repository root.\n"+
		"Default: ./..., every package.\n"+
		"When: to run part of the module, as make test PACKAGES= does.")
	setting("packages", "unit.packages")
	cmd.Flags().String("profile", UnitProfile, "File the merged coverage profile is written to.\n"+
		"Values: a path, relative to the repository root unless absolute.\n"+
		"Default: "+UnitProfile+", where make cover finds it.\n"+
		"When: to keep a profile apart from make cover's.")
	setting("profile", "unit.profile")
	cmd.Flags().Bool("all", false, "Turn Go's test cache off and shuffle the tests: -count=1 -shuffle=on.\n"+
		"Values: true or false.\n"+
		"Default: false: the cache replays every unchanged package.\n"+
		"When: in a local full run, as make test ALL=1 and make gate do; never in CI.")
	setting("all", "unit.all")
	cmd.Flags().Int("parallel", 0, "Packages run at once.\n"+
		"Values: a count; 0 is the number of CPUs.\n"+
		"Default: 0.\n"+
		"When: to spare a busy machine.")
	setting("parallel", "unit.parallel")
	cmd.Flags().Bool("fips", false, "Build and run under the certified FIPS 140-3 module: GOFIPS140=certified\n"+
		"and GODEBUG=fips140=only, as the Makefile's FIPS=1 sets, on a cache of its own.\n"+
		"Values: true or false.\n"+
		"Default: false.\n"+
		"When: in the fips-unit job and make test FIPS=1.")
	setting("fips", "fips")
	return cmd
}

// unit runs c's unit tests in the repository holding the working
// directory.
func (t tools) unit(cmd *cobra.Command, c *Config) error {
	root, err := repositoryRoot(t.dir)
	if err != nil {
		return err
	}
	profile := c.Unit.Profile
	if !filepath.IsAbs(profile) {
		profile = filepath.Join(root, filepath.FromSlash(profile))
	}
	flags := unitFlags
	if c.Unit.All {
		flags = slices.Concat(fullRunFlags, unitFlags)
	}
	// A listing of the root holds the stats of its directories, whose times
	// move as git takes its index lock, as the go run that started this
	// command may have, and as earlier runs write their outputs; the
	// children's git commands take no optional lock.
	if _, err := mtimes.StampRoot(root); err != nil {
		return fmt.Errorf("unit: %w", err)
	}
	env := append(unitEnviron(t.environ()), "GOWORK=off", acceptancerun.EnvNoGitLocks)
	if c.FIPS {
		env = append(env, acceptancerun.FIPSEnv...)
	}
	res, err := perpackage.Run(cmd.Context(), t.commands, perpackage.Options{
		Go: t.goTool, Dir: root, Env: env, Module: acceptancerun.Module, Flags: flags,
		Packages: strings.Fields(c.Unit.Packages), Profile: profile, Parallel: c.Unit.Parallel, Out: cmd.OutOrStdout(),
	})
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "unit: %d packages, %d replayed from the cache, %d failed\n",
		len(res.Packages), res.Cached, len(res.Failed))
	if err != nil {
		return fmt.Errorf("unit: %w", err)
	}
	return nil
}
