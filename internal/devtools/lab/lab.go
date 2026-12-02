package lab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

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
}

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
	root := NewRoot()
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
func NewRoot() *cobra.Command {
	root := &cobra.Command{
		Use:   "infraweave-lab",
		Short: "Run and inspect the acceptance suites",
		Long: "infraweave-lab reads the suite files of test/lab/suites, which the acceptance\n" +
			"harness reads too, and prints the suites and the CI matrix built from them.",
		Version:       buildinfo.Version(),
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	root.PersistentFlags().String("config", "", "YAML config file (unknown keys are rejected)")
	root.AddCommand(newSuite(), newMatrix())
	return root
}

// ErrConfig is returned for settings that do not load.
var ErrConfig = errors.New("config")

// load reads the settings of cmd. Only setting flags bind: --config,
// --help and --version are not settings, and UnmarshalExact would reject
// them as unknown keys.
func load(cmd *cobra.Command) (*Config, error) {
	v := viper.New()
	var bindErr error
	cmd.Flags().VisitAll(func(fl *pflag.Flag) {
		if fl.Name == "config" || fl.Name == "help" || fl.Name == "version" {
			return
		}
		bindErr = errors.Join(bindErr, v.BindPFlag(fl.Name, fl))
	})
	if bindErr != nil {
		return nil, fmt.Errorf("%w: bind flags: %w", ErrConfig, bindErr)
	}
	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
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
