package revision

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
)

// Settings are the revision commands' settings, the revision section of
// infraweave-lab's configuration.
type Settings struct {
	// Directory is where record writes revision.json.
	Directory string `mapstructure:"directory"`
}

// Tools are what the commands read beyond their settings.
type Tools struct {
	// Getenv reads the run's identity.
	Getenv func(string) string
	// Git runs git in the checkout and returns its standard output.
	Git func(ctx context.Context, args ...string) (string, error)
}

// NewCommand returns revision and its record subcommand; load reads their
// settings.
func NewCommand(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "revision",
		Short: "Record the revision a job tested",
		Long: "revision records the source and run a job tested, for its validation- artifact.\n" +
			"record writes revision.json; fips-gate record writes the same file with the\n" +
			"same writer beside a FIPS shard's receipt.",
		Example: "  infraweave-lab revision record --directory \"$RUNNER_TEMP/validation\"",
		Args:    cobra.NoArgs,
		RunE:    func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newRecord(load, t))
	return cmd
}

func newRecord(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "record",
		Short: "Write revision.json, the source and run a job tested",
		Long: "record writes revision.json into --directory: the pull request's head and base\n" +
			"from PR_HEAD and PR_BASE, the checkout's commit and tree from git rev-parse, and\n" +
			"the run from GITHUB_RUN_ID and GITHUB_RUN_ATTEMPT. A scheduled or dispatched run\n" +
			"gives its own commit as PR_HEAD and an empty PR_BASE. It fails when PR_HEAD,\n" +
			"GITHUB_RUN_ID or a positive GITHUB_RUN_ATTEMPT is missing, or git cannot name\n" +
			"the checkout.",
		Example: "  PR_HEAD=\"$HEAD\" PR_BASE=\"$BASE\" infraweave-lab revision record --directory \"$RUNNER_TEMP/validation\"",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Directory == "" {
				return fmt.Errorf("%w: --directory is required", ErrRevision)
			}
			src, err := Identity(t.Getenv, func(args ...string) (string, error) { return t.Git(cmd.Context(), args...) })
			if err != nil {
				return err
			}
			return Write(s.Directory, src)
		},
	}
	cmd.Flags().String("directory", "", "Directory to write revision.json into.\n"+
		"Values: a directory; record creates it.\n"+
		"Default: none; it is required.\n"+
		"When: always; upload revision.json as the job's validation- artifact.")
	return cmd
}
