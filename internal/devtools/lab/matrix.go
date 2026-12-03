package lab

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// Shard is one job of the acceptance CI matrix.
type Shard struct {
	Shard     string `json:"shard"`
	Partition string `json:"partition"`
	Timeout   int    `json:"timeout"`
}

// JobBudget is every shard's Actions budget in minutes: the Makefile's
// sixty-minute Go package deadline for accept and accept-native, plus
// setup, compilation and coverage upload, so the Go deadline, which names
// the test still running, fires before Actions cancels the job. It matches
// test/acceptance/cmd/fips-matrix's jobBudget.
const JobBudget = 75

// Matrix is the GitHub Actions matrix of the acceptance shards: native
// first, then every pull request partition in placement order.
func Matrix(p *suite.Partitions) map[string][]Shard {
	jobs := make([]Shard, 0, 1+len(p.PullRequest))
	jobs = append(jobs, Shard{Shard: "native", Timeout: JobBudget})
	for _, q := range p.PullRequest {
		jobs = append(jobs, Shard{Shard: q.Name, Partition: q.Name, Timeout: JobBudget})
	}
	return map[string][]Shard{"include": jobs}
}

func newMatrix() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "matrix",
		Short: "Print the acceptance CI matrix as compact JSON",
		Long: "matrix prints the GitHub Actions matrix of the acceptance shards as one line of\n" +
			"JSON, {\"include\": [...]}: native first, then every pull request partition of\n" +
			"test/lab/suites/partitions.yaml in placement order, each with a 75-minute job\n" +
			"budget, byte for byte as test/acceptance/cmd/fips-matrix prints it. It reads the\n" +
			"embedded suite files alone and writes nothing.",
		Example: "  infraweave-lab matrix\n" +
			"  infraweave-lab matrix --fips",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := catalog(cmd)
			if err != nil {
				return err
			}
			// --fips prints the same shards: fips-matrix's matrix is the only
			// one built from the partitions, and it is the FIPS jobs'.
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(Matrix(c.Partitions())); err != nil {
				return fmt.Errorf("print the matrix: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().Bool("fips", false, "Print the matrix of the certified FIPS jobs.\n"+
		"Values: true or false. The FIPS jobs run the same shards, so the matrix is the same.\n"+
		"Default: false.\n"+
		"When: where a workflow builds the FIPS jobs; it is the fips setting, so\n"+
		"INFRAWEAVE_LAB_FIPS or fips in --config sets it too.")
	return cmd
}
