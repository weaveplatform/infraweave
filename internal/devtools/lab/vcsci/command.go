package vcsci

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var errWorkflow = errors.New("VCS workflow") //nolint:staticcheck // the workflow's name is an initialism

// NewCommand returns the VCS workflow's selection and reporting commands.
func NewCommand(root func() (string, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use: "vcs", Short: "Select and report runs of the VCS workflow",
		Long:    "vcs selects scheduled or dispatched provider runs, reports their outcomes and joins their coverage in GitHub Actions.",
		Example: "  infraweave-lab vcs plan all",
		Args:    cobra.NoArgs,
		RunE:    func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(&cobra.Command{
		Use:     "plan <provider|all>",
		Short:   "Select the VCS workflow's providers",
		Long:    "plan writes the provider matrix and Terraform pin to GITHUB_OUTPUT. A schedule compares the checkout with the last completed nightly VCS coverage run on main. A dispatch always runs the selected providers.",
		Example: "  infraweave-lab vcs plan all",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := root()
			if err != nil {
				return err
			}
			return planRun(cmd.Context(), dir, args[0], os.Getenv)
		},
	}, &cobra.Command{
		Use: "report <provider> <directory> <outcome>", Short: "Report a VCS provider's result",
		Long:    "report records a run's result in GITHUB_STEP_SUMMARY and opens or updates its failure issue. It reads only the specified run's result.json.",
		Example: "  infraweave-lab vcs report gitlab /tmp/vcs-gitlab success",
		Args:    cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			return reportRun(cmd.Context(), args[0], args[1], args[2], os.Getenv)
		},
	}, &cobra.Command{
		Use:     "coverage <artifacts> <output>",
		Short:   "Join provider coverage from one nightly run",
		Long:    "coverage verifies the results of all providers of this revision and writes a compact VCS suite profile and its revision. An optional skipped provider supplies no coverage.",
		Example: "  infraweave-lab vcs coverage /tmp/vcs-downloads /tmp/vcs-baseline",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return mergeCoverage(cmd.Context(), args[0], args[1], os.Getenv("GITHUB_SHA"))
		},
	})
	return cmd
}

func appendOutput(file, text string) error {
	if file == "" {
		return fmt.Errorf("%w: GitHub Actions output file is required", errWorkflow)
	}
	out, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("open GitHub Actions output: %w", err)
	}
	_, err = out.WriteString(text)
	closeErr := out.Close()
	if err != nil {
		return fmt.Errorf("write GitHub Actions output: %w", err)
	}
	if closeErr != nil {
		return fmt.Errorf("close GitHub Actions output: %w", closeErr)
	}
	return nil
}
