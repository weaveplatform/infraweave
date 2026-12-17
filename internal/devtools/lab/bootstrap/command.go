package bootstrap

import (
	"fmt"

	"github.com/spf13/cobra"
)

// NewCommand returns the bootstrap command; load reads its settings and t
// is what it reaches the world through.
func NewCommand(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "bootstrap <root>/<cloud>",
		Short: "Apply a one-time cloud root on remote state and write its GitHub environment secrets",
		Long: "bootstrap applies one of the one-time roots under " + RootsDirectory + ", such as\n" +
			"landing-zone/aws or objectstore/gcp, whose state lives in infraweave-lab's state bucket,\n" +
			"and writes the GitHub environment secrets that " + MappingFile + " maps\n" +
			"from its outputs.\n\n" +
			"Preflight checks, naming the check that fails, that the root's terraform.tfvars\n" +
			"sets every required variable, that the infraweave-lab AWS profile signs in as the\n" +
			"infraweave-lab-operator user, that the state bucket and every prerequisite root's\n" +
			"state exist, and that the root's GitHub environment does. bootstrap then prints\n" +
			"the plan, redacted, and applies it only after you type the root's name; an empty\n" +
			"plan applies nothing. There is no flag that skips the confirmation, and it refuses\n" +
			"to run in CI. The secrets' values go from Terraform's JSON output to the GitHub API,\n" +
			"sealed to the environment's key, through your gh login; they are never printed,\n" +
			"logged or passed as an argument.\n\n" +
			"--check applies nothing: it lists, per environment, the mapped secrets the\n" +
			"environment lacks, then prints per root \"applied\" or \"not applied\" by whether its\n" +
			"state is in the state bucket, and fails when any secret or state is missing. It reads\n" +
			"the bucket as the state profile. The runbook is in\n" +
			"docs/testing/bootstrap.md.",
		Example: "  # Apply objectstore/aws and write the object-storage-drivers environment's AWS secrets\n" +
			"  infraweave-lab bootstrap objectstore/aws\n\n" +
			"  # Which mapped secrets do the environments lack?\n" +
			"  infraweave-lab bootstrap --check\n" +
			"  infraweave-lab bootstrap --check kek/gcp",
		Args: func(cmd *cobra.Command, args []string) error {
			if check, _ := cmd.Flags().GetBool("check"); check {
				return cobra.MaximumNArgs(1)(cmd, args)
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			settings, err := load(cmd)
			if err != nil {
				return err
			}
			s, err := newSession(settings, t, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			if check, _ := cmd.Flags().GetBool("check"); check {
				name := ""
				if len(args) == 1 {
					name = args[0]
				}
				return s.redactor.ScrubError(s.check(cmd.Context(), name)) //nolint:wrapcheck // the message is check's, scrubbed
			}
			return s.redactor.ScrubError(s.bootstrap(cmd.Context(), args[0])) //nolint:wrapcheck // the message is bootstrap's, scrubbed
		},
	}
	cmd.Flags().Bool("check", false, "List the mapped secrets each environment lacks and each root whose state is\n"+
		"missing, and apply nothing.\n"+
		"Values: with no argument, every environment the mapping names; with <root>/<cloud>,\n"+
		"that root's environment, secrets and state alone.\n"+
		"Default: off; bootstrap plans and applies the root.\n"+
		"When: after bootstrapping a root, and before the weekly cloud runs, to prove every\n"+
		"secret they read is set. It fails when any is missing.")
	cmd.Flags().String("directory", "", "Private directory for the stage's provider data, log, saved plan and "+RecordFile+".\n"+
		"Values: a directory, created readable by its owner alone; the saved plan is deleted\n"+
		"once applied or refused.\n"+
		"Default: a new private temporary directory, whose path bootstrap prints.\n"+
		"When: to keep the log and "+RecordFile+" in a known place as the evidence of an apply.")
	cmd.Flags().String("repo", "", "GitHub repository whose environments get the secrets.\n"+
		"Values: owner/name.\n"+
		fmt.Sprintf("Default: %s.\n", DefaultRepository)+
		"When: to bootstrap a fork's environments.")
	cmd.Flags().String("state-bucket", "", "S3 bucket that holds every one-time root's state: init names it with\n"+
		"-backend-config=bucket=, and preflight and --check read it.\n"+
		"Values: an S3 bucket name, the bucket state/aws created.\n"+
		"Default: state.bucket in "+MappingFile+".\n"+
		"When: in a fork's test infrastructure, whose state/aws created a bucket of its own name, as S3\n"+
		"bucket names are global.")
	cmd.Flags().String("terraform", "", "Terraform executable that applies the root.\n"+
		"Values: a path, or a name on the PATH.\n"+
		"Default: terraform on the PATH.\n"+
		"When: to use a Terraform other than the one on the PATH, such as the release test/deps pins.")
	return cmd
}
