package misses

import (
	"errors"
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/test/lab/evidence"
)

// Settings are the misses command's settings, the misses section of
// infraweave-lab's configuration.
type Settings struct {
	// Plans is the directory of the grouped pull requests' plan files.
	Plans string `mapstructure:"plans"`
	// Results is the directory of the queue run's results.
	Results     string `mapstructure:"results"`
	BaseResults string `mapstructure:"base-results"`
	Candidates  bool   `mapstructure:"candidates"`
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
		Short: "Report feature and suite failures and confirm failures on the PR base",
		Long: "misses compares failed features and suites with their reruns on the pull request's base.\n" +
			"Without --base-results, use --candidates to enumerate failures to rerun.",
		Example: "  infraweave-lab misses --plans plans --results results --base-results base --output misses.json",
		Args:    cobra.NoArgs,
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
			failures := r.Misses()
			if s.Candidates || s.BaseResults != "" {
				failures = r.Failures
			}
			if s.BaseResults != "" {
				base, err := Build(s.Plans, s.BaseResults)
				if err != nil {
					return err
				}
				failures = confirmed(failures, base.Failures)
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "### Selection misses\n\n%d failed features or suites also failed on the base.\n", len(failures))
				for _, failure := range failures {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "- %s %s\n", failure.Kind, failure.Name)
				}
			}
			if s.Output != "" {
				raw, err := evidence.MarshalJSON(failures)
				if err != nil {
					return fmt.Errorf("%w: %w", ErrInput, err)
				}
				if err := evidence.WritePrivate(s.Output, raw); err != nil {
					return fmt.Errorf("%w: %w", ErrInput, err)
				}
			}
			if s.BaseResults != "" {
				return nil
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
	cmd.Flags().String("base-results", "", "Compare failures with the base commit's rerun.\n"+
		"Values: a directory with the same result layout.\n"+
		"Default: none.\nWhen: after rerunning the failed features and suites on the base.")
	cmd.Flags().Bool("candidates", false, "Write all failures to the output for a base rerun.\n"+
		"Values: true or false.\nDefault: false.\nWhen: before running on the base.")
	cmd.Flags().String("output", "", "File to write the misses to as JSON.\n"+
		"Values: a path; its directory must exist, and an existing file is replaced.\n"+
		"Default: none; only the Markdown report prints.\n"+
		"When: in CI, for the step that opens or updates a selector-miss issue per miss.")
	return cmd
}

// confirmed requires the same feature or suite to fail in the same job's
// cohort. Package test caching is Go's responsibility.
func confirmed(failures, base []Failure) []Failure {
	out := []Failure{}
	for _, f := range failures {
		if f.Kind == KindPackage {
			continue
		}
		if slices.ContainsFunc(base, func(b Failure) bool {
			return f.Kind == b.Kind && f.Name == b.Name &&
				slices.ContainsFunc(f.Sources, func(source string) bool { return slices.Contains(b.Sources, source) })
		}) {
			out = append(out, f)
		}
	}
	return out
}
