package publications

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
)

// Settings are the publications commands' settings, the publications
// section of infraweave-lab's configuration.
type Settings struct {
	// Commit is the commit under test.
	Commit string `mapstructure:"commit"`
	// Output is the file choose appends each artifact's run to.
	Output string `mapstructure:"output"`
}

// Tools are what the commands read beyond their settings.
type Tools struct {
	// Getenv reads GH_TOKEN, GH_REPO and GITHUB_API_URL.
	Getenv func(string) string
	// Rebuilt names the images the change from a commit to the checkout
	// rebuilds.
	Rebuilt func(ctx context.Context, base string) ([]testselection.Rebuild, error)
}

// fullCommit is a full commit hash.
var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// NewCommand returns publications and its choose subcommand; load reads
// their settings.
func NewCommand(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "publications",
		Short: "Choose the published worker artifacts and server image a cloud run installs",
		Long: "publications chooses the runs of worker-artifacts.yml and server-image.yml on main\n" +
			"whose worker artifacts and server image a cloud run installs. choose takes the\n" +
			"run that published the commit under test, or an older one only when it would\n" +
			"have built the same.",
		Example: "  infraweave-lab publications choose --commit \"$GITHUB_SHA\" --output \"$GITHUB_OUTPUT\"",
		Args:    cobra.NoArgs,
		RunE:    func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newChoose(load, t))
	return cmd
}

func newChoose(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	names := make([]string, 0, len(Publications))
	for _, p := range Publications {
		names = append(names, p.Artifact)
	}
	cmd := &cobra.Command{
		Use:   "choose --commit <commit under test> --output <file>",
		Short: "Choose the run of each publication a cloud run installs, before it provisions",
		Long: "choose takes, for each of worker-artifacts.yml and server-image.yml, the\n" +
			"successful run on main that published --commit. When --commit has none, it takes\n" +
			"the workflow's newest successful run on main only when none of its image's\n" +
			"inputs changed from the run's commit to --commit, by the rule the test\n" +
			"selection selects the gate's image jobs by: the Dockerfile, the binary it copies\n" +
			"and every package that links into it, the bake file, the image tool, and for\n" +
			"the worker artifacts the worker chart and the runner image lock. Otherwise it\n" +
			"fails, naming the changed paths, --commit and the dispatch that publishes it,\n" +
			"gh workflow run <workflow> --ref main, so the run stops before it provisions\n" +
			"anything; it fails too when a workflow has no successful run on main, or the\n" +
			"checkout lacks the run's commit. It appends " + strings.Join(names, "=<run> and ") + "=<run>\n" +
			"to --output and prints a line per publication naming its run and commit and why\n" +
			"it is used. It reads the runs with GH_TOKEN, a token with actions: read,\n" +
			"GH_REPO, owner/name, and GITHUB_API_URL, which defaults to api.github.com, and\n" +
			"diffs the checkout, which must hold both commits.",
		Example: "  infraweave-lab publications choose --commit \"$GITHUB_SHA\" --output \"$GITHUB_OUTPUT\"",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			switch {
			case !fullCommit.MatchString(s.Commit):
				return fmt.Errorf("%w: --commit %q is not a full commit hash", ErrPublication, s.Commit)
			case s.Output == "":
				return fmt.Errorf("%w: --output names no file", ErrPublication)
			}
			token := t.Getenv("GH_TOKEN")
			if token == "" {
				return fmt.Errorf("%w: GH_TOKEN is unset; choose reads the runs with it", ErrPublication)
			}
			runs, err := NewRuns(token, t.Getenv("GH_REPO"), t.Getenv("GITHUB_API_URL"))
			if err != nil {
				return err
			}
			chosen, err := Choose(cmd.Context(), runs, t.Rebuilt, s.Commit, cmd.OutOrStdout())
			if err != nil {
				return err
			}
			var lines strings.Builder
			for _, c := range chosen {
				fmt.Fprintf(&lines, "%s=%d\n", c.Artifact, c.Run.ID)
			}
			f, err := os.OpenFile(s.Output, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // the output file the caller names
			if err != nil {
				return fmt.Errorf("%w: %w", ErrPublication, err)
			}
			_, err = f.WriteString(lines.String())
			if err := errors.Join(err, f.Close()); err != nil {
				return fmt.Errorf("%w: %w", ErrPublication, err)
			}
			return nil
		},
	}
	cmd.Flags().String("commit", "", "Commit under test, whose publications to choose.\n"+
		"Values: a full 40-hex commit hash.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, the commit the cloud run checked out.")
	cmd.Flags().String("output", "", "File to append each artifact's run to, one artifact=run line each.\n"+
		"Values: a file path; choose creates it when missing.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, $GITHUB_OUTPUT, so the download step reads the runs.")
	return cmd
}
