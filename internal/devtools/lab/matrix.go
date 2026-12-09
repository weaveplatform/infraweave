package lab

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// MatrixSettings are matrix's settings, the matrix section of
// infraweave-lab's configuration.
type MatrixSettings struct {
	// Plan is a plan file whose selection the matrix keeps; empty keeps
	// every shard.
	Plan string `mapstructure:"plan"`
}

// The local-machine capability profiles whose jobs an acceptance CI matrix
// lists, by their names under test/lab/hosting-environments/local-machine.
const (
	// GoAcceptancePackages is the FIPS matrix's shard of the Go
	// acceptance packages, which runs no parallel job partition.
	GoAcceptancePackages = "go-acceptance-packages"
	// ProductFeatureAcceptance runs the parallel job partitions.
	ProductFeatureAcceptance = "product-feature-acceptance"
)

// Shard is one job of an acceptance CI matrix.
type Shard struct {
	Shard string `json:"shard"`
	// CapabilityProfile is the name of the local-machine capability
	// profile the shard runs.
	CapabilityProfile string `json:"capabilityProfile"`
	// ParallelJobPartition is the parallel job partition the shard runs;
	// empty for GoAcceptancePackages.
	ParallelJobPartition string `json:"parallelJobPartition,omitempty"`
	Timeout              int    `json:"timeout"`
	// Features are the feature files, relative to test/acceptance and
	// comma separated, the shard runs; empty runs its whole parallel job
	// partition.
	Features string `json:"features,omitempty"`
}

// JobBudget is every shard's Actions budget in minutes: the sixty-minute
// Go package deadline of a partition and of the native suite, plus setup,
// compilation and coverage upload, so the Go deadline, which names the
// test still running, fires before Actions cancels the job.
const JobBudget = 75

// Matrix is the GitHub Actions matrix of the acceptance shards:
// go-acceptance-packages first under FIPS, where it is a shard of the
// matrix (without FIPS it is a job of its own), then every parallel job
// partition in placement order. With a plan that does not select everything, it keeps
// each partition only with the features the plan selects in it, which the
// shard lists; under FIPS it keeps no shard unless the plan selects FIPS,
// and then go-acceptance-packages, which runs on Go's test cache, beside
// those partitions.
func Matrix(p *capabilityprofile.Placement, fips bool, pl *plan.Plan) map[string][]Shard {
	narrow := pl != nil && pl.Everything == nil
	jobs := make([]Shard, 0, 1+len(p.ParallelJobPartitions))
	if fips && narrow && !pl.FIPS.Selected {
		return map[string][]Shard{"include": jobs}
	}
	if fips {
		jobs = append(jobs, Shard{Shard: GoAcceptancePackages, CapabilityProfile: GoAcceptancePackages, Timeout: JobBudget})
	}
	for _, q := range p.ParallelJobPartitions {
		s := Shard{Shard: q.Name, CapabilityProfile: ProductFeatureAcceptance, ParallelJobPartition: q.Name, Timeout: JobBudget}
		if narrow {
			i := slices.IndexFunc(pl.Features.ParallelJobPartitions, func(f plan.ParallelJobPartition) bool { return f.Name == q.Name })
			if i < 0 || len(pl.Features.ParallelJobPartitions[i].Entries) == 0 {
				continue
			}
			names := make([]string, 0, len(pl.Features.ParallelJobPartitions[i].Entries))
			for _, e := range pl.Features.ParallelJobPartitions[i].Entries {
				names = append(names, e.Name)
			}
			s.Features = strings.Join(names, ",")
		}
		jobs = append(jobs, s)
	}
	return map[string][]Shard{"include": jobs}
}

func newMatrix() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "matrix",
		Short: "Print an acceptance CI matrix as compact JSON",
		Long: "matrix prints the GitHub Actions matrix of the acceptance partitions as one line\n" +
			"of JSON, {\"include\": [...]}: every pull request partition of\n" +
			"test/lab/hosting-environments/gherkin-placement.yaml in placement order, each with a 75-minute job\n" +
			"budget. --fips prints the certified FIPS jobs' matrix, which puts the\n" +
			"go-acceptance-packages shard first. --plan keeps only what a plan selects: each partition with a\n" +
			"selected feature, listing those features; under --fips, nothing unless the plan\n" +
			"selects FIPS, and then the go-acceptance-packages shard, which runs on Go's test cache, beside\n" +
			"those partitions. A plan that selects everything keeps every shard, and one that\n" +
			"selects nothing prints {\"include\":[]}. It reads the embedded suite files and the\n" +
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
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(Matrix(c.Placement(), cfg.FIPS, pl)); err != nil {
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
