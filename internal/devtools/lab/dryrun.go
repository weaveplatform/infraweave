package lab

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// Output formats of run --dry-run.
const (
	dryRunText = "text"
	dryRunJSON = "json"
)

// DryRun is what a real run would do, resolved from the same settings, the
// capability profile files and the test selection a real run reads.
type DryRun struct {
	HostingEnvironment string `json:"hostingEnvironment"`
	// CapabilityProfiles are the capability profiles the run takes, one, or,
	// on a cloud hosting environment given none, every profile of its
	// managed cloud platform.
	CapabilityProfiles            []string `json:"capabilityProfiles"`
	ProvisionedTestInfrastructure string   `json:"provisionedTestInfrastructure"`
	// Runs is gherkin-features or go-packages.
	Runs string `json:"runs"`
	// GherkinTagExpression is the capability profile's expression narrowed by
	// --tags and every dimension.
	GherkinTagExpression string              `json:"gherkinTagExpression,omitempty"`
	Dimensions           map[string][]string `json:"dimensions,omitempty"`
	Features             []string            `json:"features,omitempty"`
	// ParallelJobPartitions are the pull request parallel job partitions the
	// run takes, after the test selection narrows them.
	ParallelJobPartitions []string `json:"parallelJobPartitions,omitempty"`
	GoPackages            []string `json:"goPackages,omitempty"`
	// Narrowed names what narrows the run below its capability profile's file.
	Narrowed []string `json:"narrowed,omitempty"`
	// NothingSelected is why the test selection leaves the run with nothing,
	// which a real run prints and exits 0 on.
	NothingSelected string `json:"nothingSelected,omitempty"`
}

// dryRun prints the run that o, with the capability profile s, would start,
// after the refusals the real run applies before it provisions anything.
// It reads no repository and writes no run directory.
func (t tools) dryRun(
	cmd *cobra.Command,
	cat *capabilityprofile.Catalog,
	c *Config,
	s capabilityprofile.Definition,
	whole bool,
	o acceptancerun.Options,
	sel *testselection.Selection,
	nothing string,
) error {
	d := DryRun{
		HostingEnvironment:            s.HostingEnvironment,
		ProvisionedTestInfrastructure: string(o.Platform),
		Dimensions:                    o.Dimensions,
		Narrowed:                      o.Narrowed(),
		NothingSelected:               nothing,
	}
	switch {
	case whole:
		d.Runs = "gherkin-features"
		d.CapabilityProfiles = cloudProfiles(cat, s.HostingEnvironment, c.Run.CapabilityProfiles)
	default:
		inv, err := acceptancerun.Resolve(o)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrRun, err)
		}
		d.CapabilityProfiles = []string{s.ID()}
		d.GoPackages = inv.Packages
		if s.Runs == capabilityprofile.RunsGoPackages {
			d.Runs = string(capabilityprofile.RunsGoPackages)
		} else {
			d.Runs = "gherkin-features"
			d.GherkinTagExpression = inv.Tags
			d.Features = inv.Features
			d.ParallelJobPartitions = partitionsOf(cat, s, c.Run.ParallelJobPartition, sel)
		}
	}
	return writeDryRun(cmd.OutOrStdout(), c.Run.Output, d)
}

// cloudProfiles are the capability profiles of the managed cloud platform
// of a hosting environment, narrowed to those named.
func cloudProfiles(cat *capabilityprofile.Catalog, hostingEnvironment string, named []string) []string {
	var names []string
	for _, d := range cat.InHostingEnvironment(hostingEnvironment) {
		if d.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureManagedCloudPlatform {
			continue
		}
		if len(named) == 0 || slices.Contains(named, d.Name) {
			names = append(names, d.ID())
		}
	}
	return names
}

// partitionsOf are the parallel job partitions a capability profile placed
// in them runs: the one named, or every one, kept to those sel selects
// unless sel selects everything.
func partitionsOf(cat *capabilityprofile.Catalog, s capabilityprofile.Definition, named string, sel *testselection.Selection) []string {
	if s.GherkinPlacement != capabilityprofile.PlacementParallelJobPartitions {
		return nil
	}
	if named != "" {
		return []string{named}
	}
	var names []string
	for _, q := range cat.Placement().ParallelJobPartitions {
		if sel == nil || sel.Everything != nil || slices.ContainsFunc(sel.Features.ParallelJobPartitions, func(e testselection.Entry) bool { return e.Name == q.Name }) {
			names = append(names, q.Name)
		}
	}
	return names
}

func writeDryRun(w io.Writer, format string, d DryRun) error {
	if format == dryRunJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(d); err != nil {
			return fmt.Errorf("%w: print the dry run: %w", ErrRun, err)
		}
		return nil
	}
	var b strings.Builder
	line := func(label string, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%-34s %s\n", label+":", value)
		}
	}
	line("hosting environment", d.HostingEnvironment)
	line("capability profiles", strings.Join(d.CapabilityProfiles, ", "))
	line("provisioned test infrastructure", d.ProvisionedTestInfrastructure)
	line("runs", d.Runs)
	line("gherkin tag expression", d.GherkinTagExpression)
	for _, dim := range sortedKeys(d.Dimensions) {
		line("dimension "+dim, strings.Join(d.Dimensions[dim], ", "))
	}
	line("features", strings.Join(d.Features, ", "))
	line("parallel job partitions", strings.Join(d.ParallelJobPartitions, ", "))
	line("go packages", strings.Join(d.GoPackages, ", "))
	line("narrowed by", strings.Join(d.Narrowed, ", "))
	line("nothing selected", d.NothingSelected)
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("%w: print the dry run: %w", ErrRun, err)
	}
	return nil
}

func sortedKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
