package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/platform/buildinfo"
)

// EnvPrefix prefixes every setting's environment variable:
// INFRAWEAVE_IMAGE_BAKE_VERSION sets bake.version.
const EnvPrefix = "INFRAWEAVE_IMAGE"

// module is the module whose go.mod marks the repository root.
const module = "github.com/weaveplatform/infraweave"

// Config is every setting, from flag > INFRAWEAVE_IMAGE_* environment >
// --config file, one section per command, whose keys are its flags.
type Config struct {
	Bake     BakeConfig             `mapstructure:"bake"`
	Binaries image.BinariesSettings `mapstructure:"binaries"`
	Chart    image.ChartSettings    `mapstructure:"chart"`
	Runner   RunnerConfig           `mapstructure:"runner"`
	Smoke    image.SmokeSettings    `mapstructure:"smoke"`
	Verify   image.VerifySettings   `mapstructure:"verify"`
	Manifest ManifestConfig         `mapstructure:"manifest"`
}

// ManifestConfig is the manifest command's section, one key per
// subcommand.
type ManifestConfig struct {
	Worker image.WorkerManifestSettings `mapstructure:"worker"`
	Server image.ManifestSettings       `mapstructure:"server"`
}

// BakeConfig is bake's section: the build's settings and the tool version a
// runner target is built at.
type BakeConfig struct {
	image.BakeSettings `mapstructure:",squash"`
	// RunnerVersion is the tool version of the one runner target named,
	// one of versions.json's approved versions; empty is its default.
	RunnerVersion string `mapstructure:"runner-version"`
}

// RunnerConfig is the runner command's section, one key per subcommand
// with flags.
type RunnerConfig struct {
	Generate struct {
		Check bool `mapstructure:"check"`
	} `mapstructure:"generate"`
	ValidateRevision struct {
		Base string `mapstructure:"base"`
	} `mapstructure:"validate-revision"`
	Refresh struct {
		Rebuild         bool `mapstructure:"rebuild"`
		VerifyUpstreams bool `mapstructure:"verify-upstreams"`
	} `mapstructure:"refresh"`
	Contract struct {
		Platform string `mapstructure:"platform"`
		Version  string `mapstructure:"version"`
	} `mapstructure:"contract"`
	Record struct {
		Output string `mapstructure:"output"`
	} `mapstructure:"record"`
}

// ErrConfig is returned for settings that do not load.
var ErrConfig = errors.New("config")

// errPair is returned for a label that is no key=value pair.
var errPair = errors.New("is no key=value pair")

// Execute runs infraweave-image with the process's arguments, cancelling
// the command's context on an interrupt or SIGTERM, and returns its exit
// code.
func Execute() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
}

// Run runs infraweave-image with args, writing to stdout and stderr, and
// returns 0, or 1 after printing the error.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	root := NewRoot() //nolint:contextcheck // RunE takes ctx from cmd.Context(), which ExecuteContext sets
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.ExecuteContext(ctx); err != nil {
		_, _ = fmt.Fprintln(stderr, "infraweave-image:", err)
		return 1
	}
	return 0
}

// NewRoot returns the infraweave-image command tree, whose commands run
// the executables on PATH in the repository holding the working
// directory.
func NewRoot() *cobra.Command { return newRoot(toolsIn(os.Getwd)) }

// toolsIn returns the executables on PATH, run in the repository holding
// the directory wd returns and writing to the command's output.
func toolsIn(wd func() (string, error)) func(*cobra.Command) (image.Tools, error) {
	return func(cmd *cobra.Command) (image.Tools, error) {
		dir, err := wd()
		if err != nil {
			return image.Tools{}, fmt.Errorf("%w: working directory: %w", ErrConfig, err)
		}
		root, err := repositoryRoot(dir)
		if err != nil {
			return image.Tools{}, err
		}
		t := image.DefaultTools(root)
		t.Stdout, t.Stderr = cmd.OutOrStdout(), cmd.ErrOrStderr()
		return t, nil
	}
}

// newRoot returns the command tree whose commands run on what tools
// returns.
func newRoot(tools func(*cobra.Command) (image.Tools, error)) *cobra.Command {
	root := &cobra.Command{
		Use:   "infraweave-image",
		Short: "Build, check and describe infraweave's images from deploy/docker-bake.hcl",
		Long: "infraweave-image builds the images deploy/docker-bake.hcl declares and does what\n" +
			"bake cannot: it sets the revision and each image's recipe label, loads one\n" +
			"platform into the daemon or pushes every platform with provenance and an SBOM,\n" +
			"and records what it built in images.json. smoke runs an image, verify checks a\n" +
			"pushed one, and manifest writes the contract a release published.\n\n" +
			"Every setting is a flag, an INFRAWEAVE_IMAGE_* environment variable or a key of\n" +
			"the --config YAML file, in that order of precedence: INFRAWEAVE_IMAGE_BAKE_TAG\n" +
			"and the key bake.tag set bake's --tag. Every command exits 0 when it succeeds\n" +
			"and 1, printing \"infraweave-image: <error>\" to standard error, when it fails.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       buildinfo.Version(),
	}
	root.PersistentFlags().String("config", "", "a YAML file of settings, keyed by command: bake.tag")
	root.AddCommand(newBake(tools))
	root.AddCommand(newPullRequest(tools))
	root.AddCommand(newBinaries(tools))
	root.AddCommand(newChart(tools))
	root.AddCommand(newRunner(tools))
	root.AddCommand(newSmoke(tools))
	root.AddCommand(newVerify(tools))
	root.AddCommand(newManifest(tools))
	return root
}

// load reads the settings of cmd: its flags bind the keys below the
// section of the command's path below the root, so bake's --tag is bake.tag,
// runner generate's --check runner.generate.check and manifest worker's
// --out manifest.worker.out. --config
// and --help are no settings, and UnmarshalExact would reject them as
// unknown keys.
func load(cmd *cobra.Command) (*Config, error) {
	v := viper.New()
	var bindErr error
	cmd.Flags().VisitAll(func(fl *pflag.Flag) {
		if fl.Name == "config" || fl.Name == "help" {
			return
		}
		bindErr = errors.Join(bindErr, v.BindPFlag(section(cmd)+"."+fl.Name, fl))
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
	hooks := viper.DecodeHook(mapstructure.ComposeDecodeHookFunc(
		mapstructure.StringToTimeDurationHookFunc(), mapstructure.StringToSliceHookFunc(","), stringToMap,
	))
	if err := v.UnmarshalExact(&c, hooks); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return &c, nil
}

// stringToMap decodes an environment variable's key=value,key=value into
// a map of strings, as a repeated flag of key=value pairs reads.
func stringToMap(from, to reflect.Type, data any) (any, error) {
	if from.Kind() != reflect.String || to != reflect.TypeFor[map[string]string]() {
		return data, nil
	}
	m := map[string]string{}
	s, _ := data.(string)
	for _, pair := range strings.Split(s, ",") {
		if pair == "" {
			continue
		}
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			return nil, fmt.Errorf("%q %w", pair, errPair)
		}
		m[k] = v
	}
	return m, nil
}

// repositoryRoot is the nearest directory at or above dir whose go.mod
// declares module.
func repositoryRoot(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrConfig, err)
	}
	for {
		if moduleOf(filepath.Join(dir, "go.mod")) == module {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("%w: no directory above the working directory holds the go.mod of %s", ErrConfig, module)
		}
		dir = parent
	}
}

// moduleOf is the module path a go.mod declares, or empty.
func moduleOf(file string) string {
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

// section is the key of cmd's settings: its path below the root, joined
// by dots.
func section(cmd *cobra.Command) string {
	path := strings.Fields(cmd.CommandPath())
	return strings.Join(path[1:], ".")
}
