package coverflush

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/azureblob"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/gcs"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/s3"
)

// EnvPrefix prefixes every setting's environment variable:
// INFRAWEAVE_COVERFLUSH_UPLOAD_BUCKET sets upload.bucket.
const EnvPrefix = "INFRAWEAVE_COVERFLUSH"

// Config is every setting, from flag > INFRAWEAVE_COVERFLUSH_*
// environment > --config file, one section per command, whose keys are
// its flags.
type Config struct {
	Upload  UploadSettings  `mapstructure:"upload"`
	Archive ArchiveSettings `mapstructure:"archive"`
}

// Seams are what the commands reach beyond their settings.
type Seams struct {
	// Open opens upload's bucket; nil opens the driver the settings name
	// with the process's ambient cloud identity.
	Open func(ctx context.Context, s UploadSettings) (objectstore.Bucket, error)
	// Hostname names the instance the objects go under; nil is
	// os.Hostname.
	Hostname func() (string, error)
	// Processes are archive's; zero is LinuxProcesses.
	Processes Processes
	// Terminated returns a context done once the process is asked to
	// stop; nil is SIGTERM's and SIGINT's.
	Terminated func(ctx context.Context) (context.Context, context.CancelFunc)
}

// Execute runs infraweave-coverflush with the process's arguments and
// returns its exit code.
func Execute() int {
	return Run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, Seams{})
}

// Run runs infraweave-coverflush with args, writing to stdout and stderr,
// and returns 0, or 1 after printing the error.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer, seams Seams) int {
	root := NewCommand(seams) //nolint:contextcheck // RunE takes ctx from cmd.Context(), which ExecuteContext sets
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.ExecuteContext(ctx); err != nil {
		_, _ = fmt.Fprintln(stderr, "infraweave-coverflush:", err)
		return 1
	}
	return 0
}

// NewCommand returns the infraweave-coverflush command tree.
func NewCommand(seams Seams) *cobra.Command {
	root := &cobra.Command{
		Use:   "infraweave-coverflush",
		Short: "Move a -cover infraweave's coverage out of its container",
		Long: "infraweave-coverflush ships in the -cover server and worker images alone. It\n" +
			"moves the covmeta and covcounters files the instrumented infraweave writes to\n" +
			"GOCOVERDIR out of a container that has no shell:\n\n" +
			"  - upload, a sidecar of a server task, waits for SIGTERM, then for the\n" +
			"    server's counters, and uploads them to the deployment's bucket;\n" +
			"  - hold, a sidecar of a worker controller Pod, waits for SIGTERM and holds\n" +
			"    the shared coverage volume for archive;\n" +
			"  - archive, run in that sidecar through kubectl exec, signals the controller\n" +
			"    and writes a tar of its new counters to standard output.\n\n" +
			"Every setting is a flag, an " + EnvPrefix + "_* environment variable or a key\n" +
			"of the --config YAML file, in that order of precedence. Every command exits 0\n" +
			"when it succeeds and 1, printing \"infraweave-coverflush: <error>\", when it\n" +
			"fails.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().String("config", "", "a YAML file of settings, keyed by command: upload.bucket")
	root.AddCommand(newUpload(seams), newHold(seams), newArchive(seams))
	return root
}

func newUpload(seams Seams) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "upload",
		Short: "Upload the server's coverage to its bucket once it is asked to stop",
		Long: "upload blocks until SIGTERM, then waits until a covcounters.* file is in --dir\n" +
			"or --wait passes, and uploads every covmeta.* and covcounters.* file to\n" +
			"<prefix>/<hostname>/<file name> with the process's ambient cloud identity. It\n" +
			"deletes nothing and exits 0 once every upload succeeded.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := load(cmd)
			if err != nil {
				return err
			}
			s := c.Upload
			if err := s.check(); err != nil {
				return err
			}
			host, err := hostname(seams)()
			if err != nil {
				return fmt.Errorf("%w: %w", ErrCoverage, err)
			}
			b, err := opener(seams)(cmd.Context(), s)
			if err != nil {
				return fmt.Errorf("%w: open the bucket: %w", ErrCoverage, err)
			}
			term, stop := terminated(seams)(cmd.Context())
			defer stop()
			return Upload(cmd.Context(), term.Done(), s, b, host, cmd.ErrOrStderr())
		},
	}
	cmd.Flags().String("dir", "", "the GOCOVERDIR the server writes to")
	cmd.Flags().String("driver", "", "the object store driver: s3, gcs or azureblob")
	cmd.Flags().String("bucket", "", "the bucket, or the Blob Storage container")
	cmd.Flags().String("region", "", "the S3 bucket's region")
	cmd.Flags().String("account-url", "", "the Blob Storage account's URL")
	cmd.Flags().String("prefix", "", "the key prefix the objects go under, before the host name")
	cmd.Flags().Duration("wait", DefaultUploadWait, "how long to wait for the counters after SIGTERM")
	return cmd
}

func newHold(seams Seams) *cobra.Command {
	return &cobra.Command{
		Use:   "hold",
		Short: "Block until SIGTERM, holding a Pod's coverage volume for archive",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := load(cmd); err != nil {
				return err
			}
			term, stop := terminated(seams)(cmd.Context())
			defer stop()
			Hold(term)
			return nil
		},
	}
}

func newArchive(seams Seams) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "archive",
		Short: "Signal the instrumented process and write a tar of its new counters",
		Long: "archive sends SIGTERM to every process whose /proc/<pid>/comm is --process,\n" +
			"waits until a covcounters.* file that was not in --dir when it started is\n" +
			"there, and writes a tar of --dir's covmeta.* files and those new counters\n" +
			"files to standard output.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := load(cmd)
			if err != nil {
				return err
			}
			if err := c.Archive.check(); err != nil {
				return err
			}
			ps := seams.Processes
			if ps.Signal == nil {
				ps = LinuxProcesses()
			}
			return Archive(cmd.Context(), c.Archive, ps, cmd.OutOrStdout())
		},
	}
	cmd.Flags().String("dir", "", "the GOCOVERDIR the signalled process writes to")
	cmd.Flags().String("process", "", "the command name of every process to signal")
	cmd.Flags().Duration("wait", DefaultArchiveWait, "how long to wait for the new counters")
	return cmd
}

func hostname(seams Seams) func() (string, error) {
	if seams.Hostname != nil {
		return seams.Hostname
	}
	return os.Hostname
}

func terminated(seams Seams) func(context.Context) (context.Context, context.CancelFunc) {
	if seams.Terminated != nil {
		return seams.Terminated
	}
	return func(ctx context.Context) (context.Context, context.CancelFunc) {
		return signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	}
}

func opener(seams Seams) func(context.Context, UploadSettings) (objectstore.Bucket, error) {
	if seams.Open != nil {
		return seams.Open
	}
	return Open
}

// Open opens the bucket s names through its driver, with the process's
// ambient cloud identity: the SDK's default chain, Application Default
// Credentials or azidentity's default chain.
func Open(ctx context.Context, s UploadSettings) (objectstore.Bucket, error) {
	part := objectstore.Defaults().PartSize
	var (
		b   objectstore.Bucket
		err error
	)
	switch s.Driver {
	case DriverS3:
		b, err = s3.New(ctx, objectstore.S3Config{Bucket: s.Bucket, Region: s.Region}, "", part)
	case DriverGCS:
		b, err = gcs.New(ctx, objectstore.GCSConfig{Bucket: s.Bucket}, "", part, gcs.Options{})
	case DriverAzureBlob:
		b, err = azureblob.New(objectstore.AzureBlobConfig{AccountURL: s.AccountURL, Container: s.Bucket}, "", part, azureblob.Options{})
	default:
		return nil, fmt.Errorf("%w: --driver %q", ErrSettings, s.Driver)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrCoverage, s.Driver, err)
	}
	return b, nil
}

// load reads the settings of cmd: its flags bind the keys below its
// name, so upload's --bucket is upload.bucket. --config and --help are no
// settings, and UnmarshalExact would reject them as unknown keys.
func load(cmd *cobra.Command) (*Config, error) {
	v := viper.New()
	var bindErr error
	cmd.Flags().VisitAll(func(fl *pflag.Flag) {
		if fl.Name == "config" || fl.Name == "help" {
			return
		}
		bindErr = errors.Join(bindErr, v.BindPFlag(cmd.Name()+"."+fl.Name, fl))
	})
	if bindErr != nil {
		return nil, fmt.Errorf("%w: bind flags: %w", ErrSettings, bindErr)
	}
	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_", ".", "_"))
	v.AutomaticEnv()
	if file, _ := cmd.Flags().GetString("config"); file != "" {
		v.SetConfigFile(file)
		v.SetConfigType("yaml")
		if err := v.ReadInConfig(); err != nil {
			return nil, fmt.Errorf("%w: read %s: %w", ErrSettings, file, err)
		}
	}
	var c Config
	if err := v.UnmarshalExact(&c, viper.DecodeHook(mapstructure.StringToTimeDurationHookFunc())); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSettings, err)
	}
	return &c, nil
}
