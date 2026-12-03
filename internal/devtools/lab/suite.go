package lab

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/test/lab/suite"
)

func newSuite() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "suite",
		Short: "List and show the suites of test/lab/suites",
		Long: "suite prints the suite files of test/lab/suites, which the binary embeds. A suite\n" +
			"is what run <suite> runs: its kind (features, or packages for native), its target,\n" +
			"its partition and tags, its platform, the Terraform roots it applies and, for a\n" +
			"managed cloud suite, its clouds and bounds. suite reads nothing else, writes\n" +
			"nothing and provisions nothing.",
		Example: "  infraweave-lab suite list\n" +
			"  infraweave-lab suite show policies",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "Print every suite with its target, partition and clouds",
		Long: "list prints one row per suite: its name, its target (process or deployed; - for a\n" +
			"suite of kind packages), its platform, its partition (- for every scenario outside\n" +
			"the labs), its tag expression and its clouds. Use it to find the suite to run and\n" +
			"the platform it provisions.",
		Example: "  infraweave-lab suite list",
		Args:    cobra.NoArgs,
		RunE:    listSuites,
	}, &cobra.Command{
		Use:   "show <suite>",
		Short: "Print one suite's definition",
		Long: "show prints one suite's file as YAML, with what the file implies: partitionTags,\n" +
			"the tags that place a scenario in its partition; platformCloud, the cloud a\n" +
			"managed cloud suite hosts its platform on; and digest, the SHA-256 of the file,\n" +
			"which a deployment journal records. It fails naming the suite when no file\n" +
			"defines it.",
		Example: "  infraweave-lab suite show kubernetes",
		Args:    cobra.ExactArgs(1),
		RunE:    showSuite,
	})
	return cmd
}

func catalog(cmd *cobra.Command) (*suite.Catalog, error) {
	if _, err := load(cmd); err != nil {
		return nil, err
	}
	c, err := suite.Load()
	if err != nil {
		return nil, fmt.Errorf("suite files: %w", err)
	}
	return c, nil
}

func listSuites(cmd *cobra.Command, _ []string) error {
	c, err := catalog(cmd)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "SUITE\tTARGET\tPLATFORM\tPARTITION\tTAGS\tCLOUDS")
	for _, s := range c.Suites() {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
			s.Name, dash(string(s.Target)), s.Platform, dash(s.Partition), dash(s.Tags), dash(strings.Join(s.Clouds, ",")))
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("print the suites: %w", err)
	}
	return nil
}

// shown is what suite show prints: the suite's file as decoded, with the
// name, the resolved platform cloud and the partition's selecting tags.
// hostCloud prints resolved, as platformCloud.
type shown struct {
	Name          string        `yaml:"name"`
	Kind          string        `yaml:"kind,omitempty"`
	Target        string        `yaml:"target,omitempty"`
	Partition     string        `yaml:"partition"`
	PartitionTags []string      `yaml:"partitionTags,omitempty"`
	Tags          string        `yaml:"tags"`
	Features      string        `yaml:"features,omitempty"`
	Platform      string        `yaml:"platform"`
	Roots         []string      `yaml:"roots,omitempty"`
	Clouds        []string      `yaml:"clouds,omitempty"`
	PlatformCloud string        `yaml:"platformCloud,omitempty"`
	Bounds        *suite.Bounds `yaml:"bounds,omitempty"`
	Optional      []string      `yaml:"optional,omitempty"`
	Digest        string        `yaml:"digest"`
}

func showSuite(cmd *cobra.Command, args []string) error {
	c, err := catalog(cmd)
	if err != nil {
		return err
	}
	s, err := c.Suite(args[0])
	if err != nil {
		return fmt.Errorf("show: %w", err)
	}
	out := shown{
		Name: s.Name, Kind: string(s.Kind), Target: string(s.Target), Partition: s.Partition, Tags: s.Tags, Features: s.Features,
		Platform: string(s.Platform), Roots: s.Roots, Clouds: s.Clouds, PlatformCloud: s.PlatformCloud(), Bounds: s.Bounds, Optional: s.Optional, Digest: s.Digest,
	}
	for _, p := range c.Partitions().Placing() {
		if p.Name == s.Partition {
			out.PartitionTags = p.Tags
		}
	}
	enc := yaml.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent(2)
	if err := enc.Encode(out); err != nil {
		return fmt.Errorf("print %s: %w", s.Name, err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("print %s: %w", s.Name, err)
	}
	return nil
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
