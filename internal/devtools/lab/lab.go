package lab

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/app"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/drift"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/featuremap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/fipsgate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/misses"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/mtimes"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/password"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/repo"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/internal/platform/buildinfo"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

// EnvPrefix prefixes every setting's environment variable:
// INFRAWEAVE_LAB_FIPS sets fips.
const EnvPrefix = "INFRAWEAVE_LAB"

// Config is every setting, from flag > INFRAWEAVE_LAB_* environment >
// --config file. A file key that names no setting is refused.
type Config struct {
	// FIPS selects the certified FIPS form of what a command prints or runs.
	FIPS bool `mapstructure:"fips"`
	// Plan holds plan's settings: INFRAWEAVE_LAB_PLAN_BASE sets plan.base.
	Plan plan.Settings `mapstructure:"plan"`
	// Matrix holds matrix's settings: INFRAWEAVE_LAB_MATRIX_PLAN sets
	// matrix.plan.
	Matrix MatrixSettings `mapstructure:"matrix"`
	// Run holds the settings of run, up, down and verify:
	// INFRAWEAVE_LAB_RUN_TAGS sets run.tags, INFRAWEAVE_LAB_RUN_ROOT
	// run.root.
	Run RunSettings `mapstructure:"run"`
	// Tunnel holds the tunnel commands' settings:
	// INFRAWEAVE_LAB_TUNNEL_SESSION_DIRECTORY sets tunnel.session-directory.
	Tunnel tunnel.Settings `mapstructure:"tunnel"`
	// App holds the app commands' settings; the App's credentials are no
	// setting and come from the environment alone.
	App app.Settings `mapstructure:"app"`
	// TLS holds the tls commands' settings.
	TLS pki.Settings `mapstructure:"tls"`
	// Password holds the password commands' settings.
	Password password.Settings `mapstructure:"password"`
	// Maps holds the maps commands' settings.
	Maps featuremap.Settings `mapstructure:"maps"`
	// Misses holds the misses command's settings.
	Misses misses.Settings `mapstructure:"misses"`
	// Bootstrap holds bootstrap's settings: INFRAWEAVE_LAB_BOOTSTRAP_REPO
	// sets bootstrap.repo.
	Bootstrap bootstrap.Settings `mapstructure:"bootstrap"`
	// Unit holds unit's settings: INFRAWEAVE_LAB_UNIT_PACKAGES sets
	// unit.packages.
	Unit UnitSettings `mapstructure:"unit"`
	// FIPSGate holds the fips-gate commands' settings:
	// INFRAWEAVE_LAB_FIPS_GATE_DIRECTORY sets fips-gate.directory.
	FIPSGate fipsgate.Settings `mapstructure:"fips-gate"`
}

// sections are the commands whose flags are settings of the section of
// the command's name: tunnel url's --session-directory is
// tunnel.session-directory.
var sections = []string{"tunnel", "app", "tls", "password", "maps", "misses", "bootstrap", "fips-gate"}

// Execute runs infraweave-lab with the process's arguments, cancelling the
// command's context on an interrupt or SIGTERM, and returns its exit code.
func Execute() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
}

// Run runs infraweave-lab with args, writing to stdout and stderr, and
// returns its exit code: 0, or 1 after printing the error.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	root := NewRoot() //nolint:contextcheck // RunE takes ctx from cmd.Context(), which ExecuteContext sets
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.ExecuteContext(ctx); err != nil {
		_, _ = fmt.Fprintln(stderr, "infraweave-lab:", err)
		return 1
	}
	return 0
}

// NewRoot returns the infraweave-lab command tree.
func NewRoot() *cobra.Command { return newRoot(defaultTools()) }

func newRoot(t tools) *cobra.Command {
	root := &cobra.Command{
		Use:   "infraweave-lab",
		Short: "Plan, run and provision the acceptance suites and prepare the labs' fixtures",
		Long: "infraweave-lab is the entry point to the acceptance suites, locally and in CI. It\n" +
			"reads the suite files of test/lab/suites, the definitions the acceptance harness\n" +
			"places scenarios by, and:\n\n" +
			"  - lists the suites and prints the CI matrix built from them (suite, matrix);\n" +
			"  - prints what a change selects, and why (plan);\n" +
			"  - runs the unit tests one package at a time on Go's test cache (unit);\n" +
			"  - runs a suite on its platform (run), or provisions, checks and removes a\n" +
			"    platform's deployment on its own (up, verify, down), and prints a running\n" +
			"    suite's progress (progress);\n" +
			"  - prepares the VCS lab's fixtures: its tunnel, its GitHub App, its TLS fixture\n" +
			"    and its password hashes (tunnel, app, tls, password);\n" +
			"  - applies the one-time cloud roots and writes the GitHub environment secrets\n" +
			"    their outputs feed (bootstrap);\n" +
			"  - sets each tracked file's modification time to its last commit's time, so Go's\n" +
			"    test cache hits in every checkout (mtimes);\n" +
			"  - records each certified FIPS shard's execution and requires every selected\n" +
			"    shard to pass (fips-gate).\n\n" +
			"Every setting is a flag, an INFRAWEAVE_LAB_* environment variable or a key of the\n" +
			"--config YAML file, in that order of precedence. Every command exits 0 when it\n" +
			"succeeds and 1, printing \"infraweave-lab: <error>\" to standard error, when it\n" +
			"fails.\n\n" +
			"The model, every setting and when to use each command are in\n" +
			"docs/testing/infraweave-lab.md.",
		Example: "  # What does my change select, and why?\n" +
			"  infraweave-lab plan --format text\n\n" +
			"  # Run the core partition's scenarios; make accept PARTITION=core does the same\n" +
			"  infraweave-lab run core\n\n" +
			"  # Provision the Docker services, check them and remove them\n" +
			"  infraweave-lab up policies --directory /tmp/lab-policies\n" +
			"  infraweave-lab verify --directory /tmp/lab-policies\n" +
			"  infraweave-lab down --directory /tmp/lab-policies",
		Version:       buildinfo.Version(),
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	root.PersistentFlags().String("config", "", "YAML file of settings: fips at the top, and the sections plan, unit, run,\n"+
		"tunnel, app, tls, password, maps, misses, bootstrap and fips-gate, whose keys are their\n"+
		"commands' flag names.\n"+
		"Values: the path of a YAML file. A key that names no setting fails the command.\n"+
		"Default: none; the settings come from flags and INFRAWEAVE_LAB_* variables alone.\n"+
		"When: to keep settings across commands, such as run.root and run.terraform for\n"+
		"up, verify and down; a flag or variable overrides the file.")
	root.AddCommand(newSuite(), newMatrix(), plan.NewCommand(func(cmd *cobra.Command) (plan.Settings, error) {
		c, err := load(cmd)
		if err != nil {
			return plan.Settings{}, err
		}
		return c.Plan, nil
	}, plan.Default()),
		newUnit(t), newRun(t), newUp(t), newDown(t), newVerify(t), newControls(t), newProgress(),
		tunnel.NewCommand(section(func(c *Config) tunnel.Settings { return c.Tunnel }), tunnel.Pinned),
		app.NewCommand(section(func(c *Config) app.Settings { return c.App }), os.Getenv, githubapp.NewAppHooks),
		pki.NewCommand(section(func(c *Config) pki.Settings { return c.TLS })),
		password.NewCommand(section(func(c *Config) password.Settings { return c.Password })),
		newMaps(),
		misses.NewCommand(section(func(c *Config) misses.Settings { return c.Misses })),
		bootstrap.NewCommand(section(func(c *Config) bootstrap.Settings { return c.Bootstrap }),
			bootstrap.DefaultTools(func() (string, error) { return repositoryRoot(t.dir) })),
		newFIPSGate(t), newMtimes(t),
	)
	return root
}

// newFIPSGate returns fips-gate, reading the run's identity from t's
// environment and the checkout's commit and tree from git in the
// repository holding the working directory.
func newFIPSGate(t tools) *cobra.Command {
	root := func() (string, error) { return repositoryRoot(t.dir) }
	return fipsgate.NewCommand(section(func(c *Config) fipsgate.Settings { return c.FIPSGate }), fipsgate.Tools{
		Getenv: func(key string) string {
			for _, kv := range slices.Backward(t.environ()) {
				if k, v, ok := strings.Cut(kv, "="); ok && k == key {
					return v
				}
			}
			return ""
		},
		Git:  t.gitIn(root),
		Root: root,
		Now:  time.Now,
	})
}

// newMtimes returns mtimes, which runs git in the repository holding the
// working directory.
func newMtimes(t tools) *cobra.Command {
	root := func() (string, error) { return repositoryRoot(t.dir) }
	check := func(cmd *cobra.Command) error {
		_, err := load(cmd)
		return err
	}
	return mtimes.NewCommand(check, mtimes.Tools{Git: t.gitIn(root), Root: root})
}

// gitIn runs git in the directory root returns, each query within
// gitBound, and returns its standard output.
func (t tools) gitIn(root func() (string, error)) func(ctx context.Context, args ...string) (string, error) {
	return func(ctx context.Context, args ...string) (string, error) {
		dir, err := root()
		if err != nil {
			return "", err
		}
		var out bytes.Buffer
		err = command.Run(ctx, t.commands, command.Spec{Path: t.git, Args: append([]string{"-C", dir}, args...), Stdout: &out, Bound: gitBound})
		return out.String(), err //nolint:wrapcheck // command names the git query
	}
}

// section returns a function that loads a command's settings and returns
// the part of them that pick selects.
func section[S any](pick func(*Config) S) func(*cobra.Command) (S, error) {
	return func(cmd *cobra.Command) (S, error) {
		c, err := load(cmd)
		if err != nil {
			var zero S
			return zero, err
		}
		return pick(c), nil
	}
}

// ErrConfig is returned for settings that do not load.
var ErrConfig = errors.New("config")

// load reads the settings of cmd. Only setting flags bind: --config,
// --help, --version, plan's --explain, progress's --once and bootstrap's
// --check are not settings, and UnmarshalExact would reject them as
// unknown keys. A flag annotated with plan.SettingKey binds the key it
// names, so plan's --base is plan.base and run's --tags run.tags, and a
// flag of a command under one of sections binds the key below that
// section.
func load(cmd *cobra.Command) (*Config, error) {
	v := viper.New()
	var bindErr error
	prefix := ""
	for c := cmd; c.HasParent(); c = c.Parent() {
		if !c.Parent().HasParent() && slices.Contains(sections, c.Name()) {
			prefix = c.Name() + "."
		}
	}
	cmd.Flags().VisitAll(func(fl *pflag.Flag) {
		key := prefix + fl.Name
		if keys := fl.Annotations[plan.SettingKey]; len(keys) == 1 {
			key = keys[0]
		} else if fl.Name == "config" || fl.Name == "help" || fl.Name == "version" || fl.Name == "explain" || fl.Name == "once" || fl.Name == "check" {
			return
		}
		bindErr = errors.Join(bindErr, v.BindPFlag(key, fl))
	})
	if bindErr != nil {
		return nil, fmt.Errorf("%w: bind flags: %w", ErrConfig, bindErr)
	}
	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_", ".", "_"))
	v.AutomaticEnv()
	if file, _ := cmd.Flags().GetString("config"); file != "" {
		v.SetConfigFile(file)
		v.SetConfigType("yaml")
		if err := v.ReadInConfig(); err != nil {
			return nil, fmt.Errorf("%w: read %s: %w", ErrConfig, file, err)
		}
	}
	var c Config
	if err := v.UnmarshalExact(&c); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return &c, nil
}

// newMaps returns maps with features and reads from featuremap, reads
// listing the tested packages of the repository holding the working
// directory, and check from drift; the three share the maps section.
func newMaps() *cobra.Command {
	load := section(func(c *Config) featuremap.Settings { return c.Maps })
	checker := drift.Default()
	tested := func(ctx context.Context) ([]string, error) {
		r, err := repo.Open(ctx, checker.Git, checker.Dir)
		if err != nil {
			return nil, err //nolint:wrapcheck // repo names the failure
		}
		return checker.Tested(ctx, r.Root)
	}
	cmd := featuremap.NewCommand(load, tested)
	cmd.AddCommand(drift.NewCommand(func(cmd *cobra.Command) (drift.Settings, error) {
		s, err := load(cmd)
		return drift.Settings{Directory: s.Directory, MaxAge: s.MaxAge}, err
	}, checker))
	return cmd
}
