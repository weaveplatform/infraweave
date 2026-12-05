package misses

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
)

// Settings are the misses command's settings, the misses section of
// infraweave-lab's configuration.
type Settings struct {
	// Plans is the directory of the grouped pull requests' plan files.
	Plans string `mapstructure:"plans"`
	// Results is the directory of the queue run's results.
	Results string `mapstructure:"results"`
	// Output is the file the misses are written to as JSON; empty writes
	// none.
	Output string `mapstructure:"output"`
}

// ErrSettings is returned when --plans or --results names no directory.
var ErrSettings = errors.New("misses: --plans and --results name the directories to read")

// NewCommand returns the misses command; load reads its settings.
func NewCommand(load func(*cobra.Command) (Settings, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "misses --plans <directory> --results <directory>",
		Short: "Report the queue's failures that no grouped pull request's plan selected",
		Long: "misses reads the plans of the pull requests a merge queue group holds, each\n" +
			"recomputed against the queue's base, and the results the group's run left:\n" +
			"go test output, as -json events or text, and the partitions' cucumber.json. It\n" +
			"prints, as Markdown for the job summary, every package and feature that failed,\n" +
			"where it failed and which plans selected it. A failure no plan selected is a\n" +
			"miss, a selector bug, and --output lists the misses as JSON for the workflow to\n" +
			"open an issue for each. The report never fails for a failure: it exits 0\n" +
			"whatever failed, and 1 only when it cannot read the plans or results.",
		Example: "  # The merge queue's miss report, with each pull request's plan in plans/\n" +
			"  # and every job's results downloaded into results/\n" +
			"  infraweave-lab misses --plans plans --results results --output misses.json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Plans == "" || s.Results == "" {
				return ErrSettings
			}
			r, err := Build(s.Plans, s.Results)
			if err != nil {
				return err
			}
			if s.Output != "" {
				raw, err := evidence.MarshalJSON(r.Misses())
				if err != nil {
					return fmt.Errorf("%w: %w", ErrInput, err)
				}
				if err := evidence.WritePrivate(s.Output, raw); err != nil {
					return fmt.Errorf("%w: %w", ErrInput, err)
				}
			}
			return r.WriteMarkdown(cmd.OutOrStdout())
		},
	}
	cmd.Flags().String("plans", "", "Directory of the grouped pull requests' plan files.\n"+
		"Values: a directory of <label>.json files infraweave-lab plan wrote; the label\n"+
		"names the plan in the report, such as the pull request's number.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always.")
	cmd.Flags().String("results", "", "Directory of the queue run's results.\n"+
		"Values: a directory whose subdirectories, one per job, hold go test output and\n"+
		"cucumber.json files; the subdirectory names where each failure failed.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always.")
	cmd.Flags().String("output", "", "File to write the misses to as JSON.\n"+
		"Values: a path; its directory must exist, and an existing file is replaced.\n"+
		"Default: none; only the Markdown report prints.\n"+
		"When: in CI, for the step that opens or updates a selector-miss issue per miss.")
	return cmd
}
