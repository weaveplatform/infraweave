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
	// Results is the directory of the pull request's results.
	Results string `mapstructure:"results"`
	// BaseResults is the directory of the reruns on the base.
	BaseResults string `mapstructure:"base-results"`
	// MergedResults is the directory of the merged pull requests' results;
	// empty compares with none.
	MergedResults string `mapstructure:"merged-results"`
	// Base is the commit the reruns tested.
	Base string `mapstructure:"base"`
	// Output is the file the misses are written to as JSON; empty writes
	// none.
	Output string `mapstructure:"output"`
}

// ErrSettings is returned when a setting the command needs is empty.
var ErrSettings = errors.New("misses: --results, --base-results and --base name the results and the base")

// NewCommand returns the misses command and its rerun subcommand; load
// reads their settings.
func NewCommand(load func(*cobra.Command) (Settings, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "misses --results <directory> --base-results <directory> --base <commit>",
		Short: "Confirm the pull request's failed features that fail on its base too",
		Long: "misses reads a pull request's results, a directory per job holding the\n" +
			"capability profiles' cucumber.json and result.json, and the reruns of its\n" +
			"failed features on its base, laid out alike. A feature that failed the same way\n" +
			"on the pull request and on the base, in the same gherkin feature scenario and the\n" +
			"same step of its own past setup, is a confirmed miss: an earlier change broke it while no test selection\n" +
			"selected it, and main is red. Each is a bug in the selector, which is fixed in\n" +
			"the selector's code. A feature that failed on the base in setup, a Before hook or\n" +
			"a dependency the Docker daemon would not start, or in another step, is listed as\n" +
			"not confirmed and is no miss. --merged-results holds the results of the pull\n" +
			"requests merged up to the base: a feature that one of them failed the same way was\n" +
			"selected and merged while failing, so main is red and it is no miss. --output writes the confirmed misses alone as JSON\n" +
			"for the selector-miss issue. It prints the report as Markdown for the job summary, exits\n" +
			"0 whatever failed, and 1 only when it cannot read the results or the base.\n\n" +
			"misses rerun lists the runs the base needs.",
		Example: "  # The pull request's results in results/ and the base's reruns in base/\n" +
			"  infraweave-lab misses --results results --base-results base --base \"$BASE\" \\\n" +
			"    --output misses.json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Results == "" || s.BaseResults == "" || s.Base == "" {
				return ErrSettings
			}
			r, err := Build(Inputs{Results: s.Results, BaseResults: s.BaseResults, MergedResults: s.MergedResults, Base: s.Base})
			if err != nil {
				return err
			}
			if s.Output != "" {
				raw, err := evidence.MarshalJSON(r.Output())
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
	cmd.Flags().String("results", "", "Directory of the pull request's results.\n"+
		"Values: a directory with a subdirectory per job, holding its cucumber.json files and\n"+
		"the result.json infraweave-lab's run wrote; the subdirectory names where each failure\n"+
		"failed.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always.")
	cmd.Flags().String("base-results", "", "Directory of the reruns on the base.\n"+
		"Values: a directory laid out as --results, one subdirectory per rerun.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always.")
	cmd.Flags().String("merged-results", "", "Directory of the merged pull requests' results.\n"+
		"Values: a directory with a subdirectory per pull request number, each laid out as\n"+
		"--results.\n"+
		"Default: none; every feature that fails on the base too is a confirmed miss.\n"+
		"When: in CI, with the newest pull requests merged up to the base.")
	cmd.Flags().String("base", "", "Commit the reruns tested: the pull request's base.\n"+
		"Values: a full 40-hex commit hash.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, the pull request's base commit.")
	cmd.Flags().String("output", "", "File to write the confirmed misses to as JSON.\n"+
		"Values: a path; its directory must exist, and an existing file is replaced.\n"+
		"Default: none; only the Markdown report prints.\n"+
		"When: in CI, for the selector-miss issue.")
	cmd.AddCommand(newRerun(load))
	return cmd
}

func newRerun(load func(*cobra.Command) (Settings, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rerun --results <directory>",
		Short: "List the runs the base needs for the pull request's failed features",
		Long: "rerun reads the pull request's results as misses does and prints, as JSON, one run\n" +
			"per capability profile, parallel job partition and FIPS mode with its failed\n" +
			"features:\n" +
			"[{\"capabilityProfile\": \"local-machine/product-feature-acceptance\",\n" +
			"  \"parallelJobPartition\": \"core\", \"fips\": false, \"features\": [\"features/x.feature\"]}].\n" +
			"parallelJobPartition is left out for a capability profile that ran none. A\n" +
			"failure whose result.json is missing names no capability profile and is left out.",
		Example: "  # Each run, for infraweave-lab run of its capability profile and features on the base\n" +
			"  infraweave-lab misses rerun --results results",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Results == "" {
				return ErrSettings
			}
			failures, err := Failed(s.Results)
			if err != nil {
				return err
			}
			raw, err := evidence.MarshalJSON(Reruns(failures))
			if err != nil {
				return fmt.Errorf("%w: %w", ErrInput, err)
			}
			_, err = cmd.OutOrStdout().Write(raw)
			return err //nolint:wrapcheck // a write to the caller's writer
		},
	}
	cmd.Flags().String("results", "", "Directory of the pull request's results.\n"+
		"Values: as misses --results.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always.")
	return cmd
}
