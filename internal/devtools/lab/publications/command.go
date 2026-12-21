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
	// Output is the file choose appends its outputs to.
	Output string `mapstructure:"output"`
	// Branch is the cloud run's branch; empty is main.
	Branch string `mapstructure:"branch"`
	// Run is the cloud run's own workflow run; zero reads none.
	Run int64 `mapstructure:"run"`
	// Plan writes whether the run publishes its commit itself instead of
	// the runs chosen.
	Plan bool `mapstructure:"plan"`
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
		Long: "publications chooses the runs of worker-artifacts.yml and server-image.yml\n" +
			"whose worker artifacts and server image a cloud run installs. choose takes the\n" +
			"cloud run's own publication of the commit under test, a standalone run that\n" +
			"published it, or an older one only when it would have built the same; with\n" +
			"--plan it says whether the cloud run publishes the commit itself first.",
		Example: "  infraweave-lab publications choose --commit \"$GITHUB_SHA\" --branch \"$GITHUB_REF_NAME\" \\\n" +
			"    --run \"$GITHUB_RUN_ID\" --output \"$GITHUB_OUTPUT\"",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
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
			"artifact --run uploaded of --commit, when --run publishes it itself; else the\n" +
			"successful run of --commit on --branch, then on main. When there is none, it\n" +
			"takes the workflow's newest successful run on --branch, then on main, only when\n" +
			"none of its image's inputs changed from the run's commit to --commit, by the rule\n" +
			"the test selection selects the gate's image jobs by: the Dockerfile, the binary\n" +
			"it copies and every package that links into it, the bake file, the image tool,\n" +
			"and for the worker artifacts the worker chart and the runner image lock.\n" +
			"Otherwise it refuses the publication, naming the changed paths, --commit and the\n" +
			"dispatch that publishes it, gh workflow run <workflow> --ref <--branch>, and\n" +
			"fails, so the run stops before it provisions anything. It appends\n" +
			strings.Join(names, "=<run> and ") + "=<run> to --output and prints a line per\n" +
			"publication naming its run and commit and why it is used. With --plan it fails\n" +
			"on no refusal: it prints the refusals and appends publish=true, or publish=false\n" +
			"when every publication is chosen, so the cloud run publishes --commit itself\n" +
			"exactly when it must. A read of GitHub or a diff that fails fails it either way,\n" +
			"as does a checkout that lacks the run's commit. It reads the runs with GH_TOKEN,\n" +
			"a token with actions: read, GH_REPO, owner/name, and GITHUB_API_URL, which\n" +
			"defaults to api.github.com.",
		Example: "  # Before the publication jobs: does this run publish its commit?\n" +
			"  infraweave-lab publications choose --plan --commit \"$GITHUB_SHA\" --branch \"$GITHUB_REF_NAME\" --output \"$GITHUB_OUTPUT\"\n\n" +
			"  # Before provisioning: the runs to download\n" +
			"  infraweave-lab publications choose --commit \"$GITHUB_SHA\" --branch \"$GITHUB_REF_NAME\" \\\n" +
			"    --run \"$GITHUB_RUN_ID\" --output \"$GITHUB_OUTPUT\"",
		Args: cobra.NoArgs,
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
			choice, err := Choose(cmd.Context(), runs, t.Rebuilt, Request{Commit: s.Commit, Branch: s.Branch, Run: s.Run}, cmd.OutOrStdout())
			if err != nil {
				return err
			}
			var lines strings.Builder
			switch {
			case s.Plan:
				for _, r := range choice.Refused {
					fmt.Fprintf(cmd.OutOrStdout(), "publish: %v\n", r)
				}
				fmt.Fprintf(&lines, "publish=%t\n", len(choice.Refused) > 0)
			case len(choice.Refused) > 0:
				return errors.Join(choice.Refused...)
			default:
				for _, c := range choice.Chosen {
					fmt.Fprintf(&lines, "%s=%d\n", c.Artifact, c.Run.ID)
				}
			}
			return appendTo(s.Output, lines.String())
		},
	}
	cmd.Flags().String("commit", "", "Commit under test, whose publications to choose.\n"+
		"Values: a full 40-hex commit hash.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, the commit the cloud run checked out.")
	cmd.Flags().String("output", "", "File to append the outputs to: each artifact's run, or with --plan publish.\n"+
		"Values: a file path; choose creates it when missing.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, $GITHUB_OUTPUT, which the later steps and jobs read.")
	cmd.Flags().String("branch", "", "Branch the cloud run runs on, whose publications come before main's.\n"+
		"Values: main or a cloud-run/* branch, as GITHUB_REF_NAME names it.\n"+
		"Default: main.\n"+
		"When: always in CI; the dispatch a refusal names publishes on it.")
	cmd.Flags().Int64("run", 0, "Workflow run of the cloud run, whose own publication of --commit comes first.\n"+
		"Values: a workflow run ID, GITHUB_RUN_ID.\n"+
		"Default: 0, which reads no run's artifacts.\n"+
		"When: after the run's publication jobs, so their artifacts are chosen.")
	cmd.Flags().Bool("plan", false, "Write publish=true or publish=false instead of the runs, failing on no refusal.\n"+
		"Values: true or false.\n"+
		"Default: false.\n"+
		"When: before the cloud run's publication jobs, which run on publish=true.")
	return cmd
}

// appendTo appends text to the file at path, creating it readable by its
// owner alone.
func appendTo(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // the output file the caller names
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPublication, err)
	}
	_, err = f.WriteString(text)
	if err := errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("%w: %w", ErrPublication, err)
	}
	return nil
}
