package lab

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// ErrSelection is returned for a hosting environment, capability profile
// or parallel job partition the catalogue does not hold.
var ErrSelection = errors.New("selection")

// Selector flag names: the hosting environment and capability profile a
// command selects, and the parallel job partition run narrows it to.
const (
	flagHostingEnvironment   = "hosting-environment"
	flagCapabilityProfile    = "capability-profile"
	flagParallelJobPartition = "parallel-job-partition"
)

// selectorUsage is each selector flag's usage, so run, up and
// capability-profile describe them identically; required is appended as
// the Default: line.
var selectorUsage = map[string]string{
	flagHostingEnvironment: "Platform hosting environment of the capability profile: the directory of\n" +
		"test/lab/hosting-environments that holds its file.\n" +
		"Values: " + strings.Join(capabilityprofile.HostingEnvironments, ", ") + ".\n",
	flagCapabilityProfile: "Platform capability profile to select within the hosting environment: the\n" +
		"base name of its file, such as policy-workflows.\n" +
		"Values: a name capability-profile list prints for the hosting environment; a\n" +
		"missing or unknown name fails, listing the hosting environment's capability\n" +
		"profiles.\n",
	flagParallelJobPartition: "Pull request parallel job partition whose gherkin feature scenarios the run\n" +
		"takes, for a capability profile placed in the parallel job partitions, such as\n" +
		"product-feature-acceptance; any other capability profile refuses it.\n" +
		"Values: a parallel job partition of gherkin-placement.yaml, such as core or\nterraform.\n",
}

// selectorWhen is each selector flag's When: line.
var selectorWhen = map[string]string{
	flagHostingEnvironment:   "When: always, with --capability-profile.",
	flagCapabilityProfile:    "When: always, with --hosting-environment.",
	flagParallelJobPartition: "When: in each pull request job, which runs one parallel job partition; locally, to\nrun the parallel job partition a failing job ran.",
}

// selectorFlags adds the selector flags names to cmd as run settings. A
// name in required has no default; any other selects every value.
func selectorFlags(cmd *cobra.Command, required []string, names ...string) {
	for _, name := range names {
		def, when := "Default: none; it is required.", selectorWhen[name]
		switch {
		case slices.Contains(required, name):
		case name == flagParallelJobPartition:
			def = "Default: none; the run takes every parallel job partition's gherkin feature\nscenarios in one go test."
		default:
			def = "Default: none; every one is listed."
			when = "When: to list one hosting environment's capability profiles alone."
		}
		cmd.Flags().String(name, "", "")
		setting(cmd, name, "run."+name, selectorUsage[name]+def+"\n"+when)
	}
}

// selected is the definition the run settings rs select from cat. A
// missing or unknown hosting environment fails naming every hosting
// environment, and a missing or unknown capability profile naming the
// hosting environment's.
func selected(cat *capabilityprofile.Catalog, rs RunSettings) (capabilityprofile.Definition, error) {
	if !slices.Contains(capabilityprofile.HostingEnvironments, rs.HostingEnvironment) {
		return capabilityprofile.Definition{}, fmt.Errorf("%w: --%s %q is none of the hosting environments %s",
			ErrSelection, flagHostingEnvironment, rs.HostingEnvironment, strings.Join(capabilityprofile.HostingEnvironments, ", "))
	}
	d, err := cat.Definition(rs.HostingEnvironment, rs.CapabilityProfile)
	if rs.CapabilityProfile == "" || err != nil {
		var names []string
		for _, d := range cat.InHostingEnvironment(rs.HostingEnvironment) {
			names = append(names, d.Name)
		}
		return capabilityprofile.Definition{}, fmt.Errorf("%w: --%s %q is none of hosting environment %s's capability profiles %s",
			ErrSelection, flagCapabilityProfile, rs.CapabilityProfile, rs.HostingEnvironment, strings.Join(names, ", "))
	}
	return d, nil
}

// parallelJobPartition checks rs's parallel job partition against d and
// the pull request parallel job partitions of p.
func parallelJobPartition(d capabilityprofile.Definition, p *capabilityprofile.Placement, rs RunSettings) error {
	if rs.ParallelJobPartition == "" {
		return nil
	}
	if d.GherkinPlacement != capabilityprofile.PlacementParallelJobPartitions {
		return fmt.Errorf("%w: capability profile %s is not placed in the parallel job partitions, so --%s is refused",
			ErrSelection, d.ID(), flagParallelJobPartition)
	}
	var names []string
	for _, q := range p.ParallelJobPartitions {
		names = append(names, q.Name)
	}
	if !slices.Contains(names, rs.ParallelJobPartition) {
		return fmt.Errorf("%w: --%s %q is none of the pull request parallel job partitions %s",
			ErrSelection, flagParallelJobPartition, rs.ParallelJobPartition, strings.Join(names, ", "))
	}
	return nil
}

func newCapabilityProfile() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "capability-profile",
		Short: "List and show the capability profiles of test/lab/hosting-environments",
		Long: "capability-profile prints the capability profile files of\n" +
			"test/lab/hosting-environments, which the binary embeds. A capability profile is\n" +
			"what run --hosting-environment <hosting-environment> --capability-profile <name>\n" +
			"runs: what it runs (gherkin feature scenarios, or go-packages), its target, its\n" +
			"gherkin placement and tag expression, its provisioned test infrastructure, the\n" +
			"Terraform roots it applies and, for a managed cloud capability profile, its\n" +
			"worker pool clouds and bounds. capability-profile reads nothing else, writes\n" +
			"nothing and provisions nothing.",
		Example: "  infraweave-lab capability-profile list\n" +
			"  infraweave-lab capability-profile show --hosting-environment local-machine --capability-profile policy-workflows",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "Print every capability profile with its target, placement and clouds",
		Long: "list prints one row per capability profile, ordered by hosting environment and\n" +
			"name: its hosting environment, its name, its target (process or deployed; - for\n" +
			"one that runs go-packages), its provisioned test infrastructure, its gherkin\n" +
			"placement (- for every gherkin feature scenario outside the reserved groups),\n" +
			"its tag expression and its worker pool clouds. Use it to find the capability\n" +
			"profile to run and the infrastructure it provisions.",
		Example: "  infraweave-lab capability-profile list\n" +
			"  infraweave-lab capability-profile list --hosting-environment local-machine",
		Args: cobra.NoArgs,
		RunE: listCapabilityProfiles,
	}
	selectorFlags(list, nil, flagHostingEnvironment)
	show := &cobra.Command{
		Use:   "show",
		Short: "Print one capability profile's definition",
		Long: "show prints one capability profile's file as YAML, with what the file implies:\n" +
			"hostingEnvironment and capabilityProfile, its directory and name;\n" +
			"gherkinPlacementTags, the tags that place a gherkin feature scenario in its\n" +
			"placement; and digest, the SHA-256 of the file, which a deployment journal\n" +
			"records. It fails naming the hosting environment's capability profiles when no\n" +
			"file defines the one selected.",
		Example: "  infraweave-lab capability-profile show --hosting-environment local-machine --capability-profile kubernetes-worker-execution",
		Args:    cobra.NoArgs,
		RunE:    showCapabilityProfile,
	}
	selectorFlags(show, []string{flagHostingEnvironment, flagCapabilityProfile}, flagHostingEnvironment, flagCapabilityProfile)
	cmd.AddCommand(list, show)
	return cmd
}

func catalog(cmd *cobra.Command) (*capabilityprofile.Catalog, *Config, error) {
	c, err := load(cmd)
	if err != nil {
		return nil, nil, err
	}
	cat, err := capabilityprofile.Load()
	if err != nil {
		return nil, nil, fmt.Errorf("capability profile files: %w", err)
	}
	return cat, c, nil
}

func listCapabilityProfiles(cmd *cobra.Command, _ []string) error {
	cat, c, err := catalog(cmd)
	if err != nil {
		return err
	}
	definitions := cat.Definitions()
	if h := c.Run.HostingEnvironment; h != "" {
		if !slices.Contains(capabilityprofile.HostingEnvironments, h) {
			return fmt.Errorf("%w: --%s %q is none of the hosting environments %s",
				ErrSelection, flagHostingEnvironment, h, strings.Join(capabilityprofile.HostingEnvironments, ", "))
		}
		definitions = cat.InHostingEnvironment(h)
	}
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "HOSTING ENVIRONMENT\tCAPABILITY PROFILE\tTARGET\tPROVISIONED TEST INFRASTRUCTURE\tGHERKIN PLACEMENT\tGHERKIN TAG EXPRESSION\tWORKER POOL CLOUDS")
	for _, d := range definitions {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			d.HostingEnvironment, d.Name, dash(string(d.Target)), d.ProvisionedTestInfrastructure, dash(d.GherkinPlacement),
			dash(d.GherkinTagExpression), dash(strings.Join(d.WorkerPoolClouds, ",")))
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("print the capability profiles: %w", err)
	}
	return nil
}

// shown is what capability-profile show prints: the file as decoded, with
// its hosting environment, its name and the tags of its placement.
type shown struct {
	HostingEnvironment              string                    `yaml:"hostingEnvironment"`
	CapabilityProfile               string                    `yaml:"capabilityProfile"`
	Runs                            string                    `yaml:"runs,omitempty"`
	Target                          string                    `yaml:"target,omitempty"`
	GherkinPlacement                string                    `yaml:"gherkinPlacement"`
	GherkinPlacementTags            []string                  `yaml:"gherkinPlacementTags,omitempty"`
	GherkinTagExpression            string                    `yaml:"gherkinTagExpression"`
	GherkinFeaturePath              string                    `yaml:"gherkinFeaturePath,omitempty"`
	ProvisionedTestInfrastructure   string                    `yaml:"provisionedTestInfrastructure"`
	TerraformRoots                  []string                  `yaml:"terraformRoots,omitempty"`
	WorkerPoolClouds                []string                  `yaml:"workerPoolClouds,omitempty"`
	Bounds                          *capabilityprofile.Bounds `yaml:"bounds,omitempty"`
	OptionalVersionControlProviders []string                  `yaml:"optionalVersionControlProviders,omitempty"`
	RunTriggerCadence               string                    `yaml:"runTriggerCadence"`
	Digest                          string                    `yaml:"digest"`
}

func showCapabilityProfile(cmd *cobra.Command, _ []string) error {
	cat, c, err := catalog(cmd)
	if err != nil {
		return err
	}
	d, err := selected(cat, c.Run)
	if err != nil {
		return fmt.Errorf("show: %w", err)
	}
	out := shown{
		HostingEnvironment: d.HostingEnvironment, CapabilityProfile: d.Name, Runs: string(d.Runs), Target: string(d.Target),
		GherkinPlacement: d.GherkinPlacement, GherkinTagExpression: d.GherkinTagExpression, GherkinFeaturePath: d.GherkinFeaturePath,
		ProvisionedTestInfrastructure: string(d.ProvisionedTestInfrastructure), TerraformRoots: d.TerraformRoots, WorkerPoolClouds: d.WorkerPoolClouds,
		Bounds: d.Bounds, OptionalVersionControlProviders: d.OptionalVersionControlProviders, RunTriggerCadence: string(d.RunTriggerCadence),
		Digest: d.Digest,
	}
	placement := cat.Placement()
	for _, p := range placement.Placing() {
		pullRequest := slices.ContainsFunc(placement.ParallelJobPartitions, func(q capabilityprofile.PlacementGroup) bool { return q.Name == p.Name })
		if p.Name == d.GherkinPlacement || d.GherkinPlacement == capabilityprofile.PlacementParallelJobPartitions && pullRequest {
			out.GherkinPlacementTags = append(out.GherkinPlacementTags, p.Tags...)
		}
	}
	enc := yaml.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent(2)
	if err := enc.Encode(out); err != nil {
		return fmt.Errorf("print %s: %w", d.ID(), err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("print %s: %w", d.ID(), err)
	}
	return nil
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
