package lab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/featuremap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/githubapp"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/password"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/internal/platform/buildinfo"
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
	// Run holds the settings of run, up, down and verify:
	// INFRAWEAVE_LAB_RUN_TAGS sets run.tags, INFRAWEAVE_LAB_RUN_ROOT
	// run.root.
	Run RunSettings `mapstructure:"run"`
	// Tunnel holds the tunnel commands' settings:
	// INFRAWEAVE_LAB_TUNNEL_SESSION_DIRECTORY sets tunnel.session-directory.
	Tunnel tunnel.Settings `mapstructure:"tunnel"`
	// App holds the app commands' settings; the App's credentials are no
	// setting and come from the environment alone.
	App githubapp.Settings `mapstructure:"app"`
	// TLS holds the tls commands' settings.
	TLS pki.Settings `mapstructure:"tls"`
	// Password holds the password commands' settings.
	Password password.Settings `mapstructure:"password"`
	// Maps holds the maps commands' settings.
	Maps featuremap.Settings `mapstructure:"maps"`
}

// sections are the commands whose flags are settings of the section of
// the command's name: tunnel url's --session-directory is
// tunnel.session-directory.
var sections = []string{"tunnel", "app", "tls", "password", "maps"}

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
		Short: "Run and inspect the acceptance suites",
		Long: "infraweave-lab reads the suite files of test/lab/suites, which the acceptance\n" +
			"harness reads too, and prints the suites and the CI matrix built from them. It\n" +
			"runs the suites, runs the VCS lab's tunnel, sets up and checks its GitHub App,\n" +
			"issues its TLS fixture and hashes the passwords its deployments sign in with.",
		Version:       buildinfo.Version(),
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	root.PersistentFlags().String("config", "", "YAML config file (unknown keys are rejected)")
	root.AddCommand(newSuite(), newMatrix(), plan.NewCommand(func(cmd *cobra.Command) (plan.Settings, error) {
		c, err := load(cmd)
		if err != nil {
			return plan.Settings{}, err
		}
		return c.Plan, nil
	}, plan.Default()),
		newRun(t), newUp(t), newDown(t), newVerify(t), newProgress(),
		tunnel.NewCommand(section(func(c *Config) tunnel.Settings { return c.Tunnel }), tunnel.Pinned),
		githubapp.NewCommand(section(func(c *Config) githubapp.Settings { return c.App }), os.Getenv, githubapp.NewAppHooks),
		pki.NewCommand(section(func(c *Config) pki.Settings { return c.TLS })),
		password.NewCommand(section(func(c *Config) password.Settings { return c.Password })),
		featuremap.NewCommand(section(func(c *Config) featuremap.Settings { return c.Maps })),
	)
	return root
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
// --help, --version, plan's --explain and progress's --once are not
// settings, and UnmarshalExact would reject them as unknown keys. A flag
// annotated with plan.SettingKey binds the key it names, so plan's --base
// is plan.base and run's --tags run.tags, and a flag of a command under
// one of sections binds the key below that section.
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
		} else if fl.Name == "config" || fl.Name == "help" || fl.Name == "version" || fl.Name == "explain" || fl.Name == "once" {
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
