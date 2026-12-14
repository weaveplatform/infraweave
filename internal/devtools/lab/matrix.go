package lab

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// MatrixSettings are the matrix subcommands' settings, the matrix section
// of infraweave-lab's configuration. The hosting environment and the
// capability profile are run's selector settings.
type MatrixSettings struct {
	// Plan is a plan file whose selection the matrix keeps; empty keeps
	// every job.
	Plan string `mapstructure:"plan"`
	// Cadence is the run trigger cadence capability-profiles lists.
	Cadence string `mapstructure:"cadence"`
	// Names prints one name per line in place of the JSON matrix.
	Names bool `mapstructure:"names"`
}

// matrixSubcommands are the matrix subcommands, in the order matrix names
// them.
var matrixSubcommands = []string{"parallel-job-partitions", "capability-profiles", "version-control-providers"}

func newMatrix() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "matrix",
		Short: "Print a GitHub Actions matrix from the capability profile files",
		Long: "matrix prints a GitHub Actions matrix as one line of compact JSON,\n" +
			"{\"include\": [...]}, from the embedded capability profile files: every matrix of\n" +
			"capability profiles, parallel job partitions and version control providers\n" +
			"that a workflow runs comes from one of its subcommands. matrix alone fails,\n" +
			"naming them.",
		Example: "  infraweave-lab matrix parallel-job-partitions --plan plan.json\n" +
			"  infraweave-lab matrix capability-profiles --plan plan.json\n" +
			"  infraweave-lab matrix version-control-providers --hosting-environment local-machine \\\n" +
			"    --capability-profile vcs-provider-integration",
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return fmt.Errorf("%w: matrix needs a subcommand: %s", ErrSelection, strings.Join(matrixSubcommands, ", "))
		},
	}
	cmd.AddCommand(newParallelJobPartitionMatrix(), newCapabilityProfileMatrix(), newVersionControlProviderMatrix())
	return cmd
}

// matrixPlan reads the plan file the settings name, or returns nil.
func matrixPlan(cfg *Config) (*plan.Plan, error) {
	if cfg.Matrix.Plan == "" {
		return nil, nil //nolint:nilnil // no plan keeps every job
	}
	pl, err := plan.Read(cfg.Matrix.Plan)
	if err != nil {
		return nil, err //nolint:wrapcheck // plan.Read names the file
	}
	return pl, nil
}

// printMatrix writes m as one line of compact JSON.
func printMatrix(w io.Writer, m any) error {
	if err := json.NewEncoder(w).Encode(m); err != nil {
		return fmt.Errorf("print the matrix: %w", err)
	}
	return nil
}

// printNames writes each of names on a line of its own.
func printNames(w io.Writer, names []string) error {
	var b strings.Builder
	for _, n := range names {
		b.WriteString(n + "\n")
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the names: %w", err)
	}
	return nil
}

// matrixFlags adds the matrix settings names to cmd, each with usage.
func matrixFlags(cmd *cobra.Command, usage map[string]string) {
	for _, name := range []string{"plan", "cadence", "names"} {
		u, ok := usage[name]
		if !ok {
			continue
		}
		if name == "names" {
			cmd.Flags().Bool(name, false, "")
		} else {
			cmd.Flags().String(name, "", "")
		}
		setting(cmd, name, "matrix."+name, u)
	}
}

const planUsage = "Plan file whose selection the matrix keeps.\n" +
	"Values: the JSON file infraweave-lab plan printed.\n" +
	"Default: none; every job is kept.\n" +
	"When: in a pull request's CI, to start only the jobs its change selects."

func newParallelJobPartitionMatrix() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "parallel-job-partitions",
		Short: "Print the matrix of the parallel job partitions",
		Long: "parallel-job-partitions prints the GitHub Actions matrix of the acceptance\n" +
			"partitions: every pull request partition of\n" +
			"test/lab/hosting-environments/gherkin-placement.yaml in placement order, each with a 75-minute job\n" +
			"budget. --fips prints the certified FIPS jobs' matrix, which puts the\n" +
			"go-acceptance-packages shard first. --plan keeps only what a plan selects: each\n" +
			"parallel job partition the plan names, which its shard runs whole; under --fips, nothing unless the plan\n" +
			"selects FIPS, and then the go-acceptance-packages shard, which runs on Go's test cache, beside\n" +
			"those partitions. A plan that selects everything keeps every shard, and one that\n" +
			"selects nothing prints {\"include\":[]}. --names prints each parallel job\n" +
			"partition's name on a line of its own instead. It reads the embedded capability\n" +
			"profile files and the plan alone, and writes nothing.",
		Example: "  infraweave-lab matrix parallel-job-partitions\n" +
			"  infraweave-lab matrix parallel-job-partitions --fips\n\n" +
			"  # make accept: the parallel job partitions a plan selects, one per line\n" +
			"  infraweave-lab plan > plan.json && infraweave-lab matrix parallel-job-partitions --names --plan plan.json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, cfg, err := catalog(cmd)
			if err != nil {
				return err
			}
			pl, err := matrixPlan(cfg)
			if err != nil {
				return err
			}
			m := plan.ParallelJobPartitionMatrix(c.Placement(), cfg.FIPS, pl)
			if !cfg.Matrix.Names {
				return printMatrix(cmd.OutOrStdout(), m)
			}
			var names []string
			for _, s := range m["include"] {
				if s.ParallelJobPartition != "" {
					names = append(names, s.ParallelJobPartition)
				}
			}
			return printNames(cmd.OutOrStdout(), names)
		},
	}
	cmd.Flags().Bool("fips", false, "Print the matrix of the certified FIPS jobs, with the go-acceptance-packages\n"+
		"shard first.\n"+
		"Values: true or false.\n"+
		"Default: false: the parallel job partitions alone, as the non-FIPS accept jobs run\n"+
		"them.\n"+
		"When: where a workflow builds the FIPS jobs; it is the fips setting, so\n"+
		"INFRAWEAVE_LAB_FIPS or fips in --config sets it too.")
	matrixFlags(cmd, map[string]string{
		"plan": planUsage,
		"names": "Print one parallel job partition name per line in place of the JSON matrix.\n" +
			"Values: true or false.\n" +
			"Default: false: the JSON matrix.\n" +
			"When: in a shell loop over the parallel job partitions, as make accept runs them.",
	})
	return cmd
}

func newCapabilityProfileMatrix() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "capability-profiles",
		Short: "Print the matrix of the capability profiles of one run trigger cadence",
		Long: "capability-profiles prints the GitHub Actions matrix of the capability profiles of\n" +
			"one run trigger cadence, in catalogue order, each as {\"capabilityProfile\",\n" +
			"\"hostingEnvironment\", \"provisionedTestInfrastructure\", \"timeout\"}: the job's\n" +
			"budget in minutes, the file's ttlMinutes bound or 30. Of cadence pull-request,\n" +
			"the default, it lists the quality gate's matrix: each capability profile of\n" +
			"gherkin feature scenarios outside the parallel job partitions whose target is a\n" +
			"process and which no workflow of its own runs, and --plan keeps those the plan's\n" +
			"capability profile section names. Of any other cadence it lists every\n" +
			"capability profile of that cadence, and refuses --plan, which selects pull\n" +
			"request runs alone. --hosting-environment keeps one hosting environment's, and\n" +
			"--names prints each capability profile's name on a line of its own instead. It\n" +
			"reads the embedded capability profile files and the plan alone, and writes nothing.",
		Example: "  infraweave-lab matrix capability-profiles --plan plan.json\n" +
			"  infraweave-lab matrix capability-profiles --cadence weekly-if-changed --hosting-environment aws --names",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, cfg, err := catalog(cmd)
			if err != nil {
				return err
			}
			pl, err := matrixPlan(cfg)
			if err != nil {
				return err
			}
			m, err := plan.CapabilityProfileMatrix(c, plan.CapabilityProfileFilter{
				Cadence: capabilityprofile.Cadence(cfg.Matrix.Cadence), HostingEnvironment: cfg.Run.HostingEnvironment,
			}, pl)
			if err != nil {
				return err //nolint:wrapcheck // plan.ErrMatrix names the refusal
			}
			if !cfg.Matrix.Names {
				return printMatrix(cmd.OutOrStdout(), m)
			}
			var names []string
			for _, j := range m["include"] {
				names = append(names, j.CapabilityProfile)
			}
			return printNames(cmd.OutOrStdout(), names)
		},
	}
	cadences := make([]string, 0, len(capabilityprofile.Cadences))
	for _, c := range capabilityprofile.Cadences {
		cadences = append(cadences, string(c))
	}
	matrixFlags(cmd, map[string]string{
		"plan": planUsage,
		"cadence": "Run trigger cadence whose capability profiles the matrix lists.\n" +
			"Values: " + strings.Join(cadences, ", ") + ".\n" +
			"Default: pull-request: the quality gate's matrix.\n" +
			"When: in a scheduled workflow, to list the capability profiles it decides between.",
		"names": "Print one capability profile name per line in place of the JSON matrix.\n" +
			"Values: true or false.\n" +
			"Default: false: the JSON matrix.\n" +
			"When: in a shell loop over the capability profiles, as a scheduled workflow's\nchanged job runs them.",
	})
	selectorFlags(cmd, nil, flagHostingEnvironment)
	return cmd
}

func newVersionControlProviderMatrix() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "version-control-providers",
		Short: "Print the matrix of a capability profile's version control providers",
		Long: "version-control-providers prints the GitHub Actions matrix of the runs of a\n" +
			"capability profile on hosted-vcs-providers: one entry per version control\n" +
			"provider infraweave-lab reaches, in its registry's order, each as\n" +
			"{\"versionControlProvider\", \"optional\"}, optional when the capability profile\n" +
			"file lists the provider under optionalVersionControlProviders. It fails for a\n" +
			"capability profile on any other infrastructure. It reads the embedded capability\n" +
			"profile files alone, and writes nothing.",
		Example: "  infraweave-lab matrix version-control-providers --hosting-environment local-machine \\\n" +
			"    --capability-profile vcs-provider-integration",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, cfg, err := catalog(cmd)
			if err != nil {
				return err
			}
			d, err := selected(c, cfg.Run)
			if err != nil {
				return err
			}
			m, err := plan.VersionControlProviderMatrix(d, VersionControlProviders())
			if err != nil {
				return err //nolint:wrapcheck // plan.ErrMatrix names the refusal
			}
			return printMatrix(cmd.OutOrStdout(), m)
		},
	}
	selectorFlags(cmd, []string{flagHostingEnvironment, flagCapabilityProfile}, flagHostingEnvironment, flagCapabilityProfile)
	return cmd
}
