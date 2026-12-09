package lab

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
)

// MatrixSettings are matrix's settings, the matrix section of
// infraweave-lab's configuration.
type MatrixSettings struct {
	// Plan is a plan file whose selection the matrix keeps; empty keeps
	// every shard.
	Plan string `mapstructure:"plan"`
}

func newMatrix() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "matrix",
		Short: "Print an acceptance CI matrix as compact JSON",
		Long: "matrix prints the GitHub Actions matrix of the acceptance partitions as one line\n" +
			"of JSON, {\"include\": [...]}: every pull request partition of\n" +
			"test/lab/hosting-environments/gherkin-placement.yaml in placement order, each with a 75-minute job\n" +
			"budget. --fips prints the certified FIPS jobs' matrix, which puts the\n" +
			"go-acceptance-packages shard first. --plan keeps only what a plan selects: each\n" +
			"parallel job partition the plan names, which its shard runs whole; under --fips, nothing unless the plan\n" +
			"selects FIPS, and then the go-acceptance-packages shard, which runs on Go's test cache, beside\n" +
			"those partitions. A plan that selects everything keeps every shard, and one that\n" +
			"selects nothing prints {\"include\":[]}. It reads the embedded capability profile files and the\n" +
			"plan alone, and writes nothing.",
		Example: "  infraweave-lab matrix\n" +
			"  infraweave-lab matrix --fips\n\n" +
			"  # CI: the shards a pull request's plan selects\n" +
			"  infraweave-lab plan > plan.json && infraweave-lab matrix --plan plan.json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, cfg, err := catalog(cmd)
			if err != nil {
				return err
			}
			var pl *plan.Plan
			if cfg.Matrix.Plan != "" {
				if pl, err = plan.Read(cfg.Matrix.Plan); err != nil {
					return err //nolint:wrapcheck // plan.Read names the file
				}
			}
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(plan.Matrix(c.Placement(), cfg.FIPS, pl)); err != nil {
				return fmt.Errorf("print the matrix: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().Bool("fips", false, "Print the matrix of the certified FIPS jobs, with the go-acceptance-packages\n"+
		"shard first.\n"+
		"Values: true or false.\n"+
		"Default: false: the parallel job partitions alone, as the non-FIPS accept jobs run\n"+
		"them.\n"+
		"When: where a workflow builds the FIPS jobs; it is the fips setting, so\n"+
		"INFRAWEAVE_LAB_FIPS or fips in --config sets it too.")
	cmd.Flags().String("plan", "", "Plan file whose selection the matrix keeps.\n"+
		"Values: the JSON file infraweave-lab plan printed.\n"+
		"Default: none; every shard is kept.\n"+
		"When: in a pull request's CI, to start only the shards its change selects.")
	_ = cmd.Flags().SetAnnotation("plan", plan.SettingKey, []string{"matrix.plan"})
	return cmd
}
