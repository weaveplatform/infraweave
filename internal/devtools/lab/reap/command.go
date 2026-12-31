package reap

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"
)

// NewCommand returns reap; load reads its settings.
func NewCommand(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reap",
		Short: "Destroy what an ended or expired cloud run left on every cloud, and read every cloud back",
		Long: "reap finds every owner the --run-state store or a cloud's owner labels name and\n" +
			"decides on each: a run whose workflow run is active is never taken; one whose\n" +
			"workflow run has ended is taken even inside its TTL; one whose workflow run GitHub\n" +
			"cannot find is taken only past its TTL; one started outside a workflow is taken\n" +
			"once its TTL has passed. A status it cannot read touches nothing. It tears a taken\n" +
			"run down through its run state, deletes directly what still carries the owner's\n" +
			"label, reads every cloud back until nothing names the owner, and only then\n" +
			"deletes the run state. It deletes the integration principals a cloud's filter\n" +
			"admits once they are older than the longest run, which name no owner. It deletes\n" +
			"each hosted VCS provider's run repositories more than a day old, as a run's own\n" +
			"sweep does, reads each back as absent, and skips a provider whose variables are\n" +
			"unset. It writes reap.json and result.json in --directory, prints one line per\n" +
			"owner, per principal sweep, per left custom role and per VCS provider, and fails when anything may\n" +
			"remain. It runs gh, which reads GH_TOKEN and GH_REPO.",
		Example: "  infraweave-lab reap --run-state s3://infraweave-lab-tfstate \\\n" +
			"    --cloud-identifiers \"$cloud=$RUNNER_TEMP/$cloud.json\" --directory \"$RUNNER_TEMP/reap\"",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			report, err := Reap(cmd.Context(), s, t)
			if err != nil {
				return err
			}
			for _, o := range report.Owners {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s %s %d destroyed %d remaining\n",
					o.Owner, o.Decision, len(o.StateDestroyed)+len(o.Deleted), len(o.Remaining))
			}
			for _, c := range report.Clouds {
				if p := c.Principals; p != nil {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s integration principals %d deleted %d kept %d remaining\n",
						c.Cloud, len(p.Deleted), len(p.Kept), len(p.Remaining))
				}
				if cr := c.CustomRoles; cr != nil {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s custom roles %d left\n", c.Cloud, len(cr.Left))
					for _, role := range cr.Left {
						_, _ = fmt.Fprintf(cmd.OutOrStdout(), "  %s\n", role.Name)
					}
				}
			}
			for _, v := range report.VCSProviders {
				switch {
				case v.Skipped != "":
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s stale run repositories skipped: %s\n", v.Provider, v.Skipped)
				case v.Error != "":
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s stale run repositories failed %d deleted %d remaining\n",
						v.Provider, len(v.Deleted), len(v.Remaining))
				default:
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s stale run repositories %d deleted %d remaining\n",
						v.Provider, len(v.Deleted), len(v.Remaining))
				}
			}
			if !report.Passed {
				return fmt.Errorf("%w: see %s", ErrRemaining, filepath.Join(s.Directory, ReportFile))
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringSlice("cloud-identifiers", nil, "Private identifiers file of each cloud reap reads and deletes in.\n"+
		"Values: <cloud>=<absolute path>, repeated or comma separated, once for every cloud\n"+
		"whose provider this build registers and for no other; each file a JSON object of\n"+
		"the cloud's identifiers, readable by its owner alone.\n"+
		"Default: none; a registered cloud without a file fails the command.\n"+
		"When: always, naming the files the reaper's workflow writes from its secrets.")
	f.String("run-state", "", "Run-state store whose runs/<owner>/ prefixes name the runs to reap and hold\n"+
		"their journals, variables and state.\n"+
		"Values: s3://<bucket>, the state bucket; or file:///<absolute directory>, a\n"+
		"directory store.\n"+
		"Default: none; it is required.\n"+
		"When: always, naming the store the runs were applied with.")
	f.String("run-state-role", "", "IAM role the S3 run-state store assumes from the reaper's credentials; a\n"+
		"file:// store ignores it.\n"+
		"Values: an IAM role ARN.\n"+
		"Default: none; the reaper's own credentials reach the bucket.\n"+
		"When: in CI, where only the run-state role reaches the bucket's runs/ prefix.")
	f.String("run-state-region", defaultRunStateRegion, "Region of the S3 run-state store's bucket; a file:// store ignores it.\n"+
		"Values: a region name.\n"+
		"When: when the state bucket lives in another region.")
	f.String("directory", "", "Directory reap writes reap.json, result.json and each resumed run's directory in.\n"+
		"Values: a new or empty directory; one with anything in it is refused.\n"+
		"Default: none; it is required.\n"+
		"When: always.")
	f.String("terraform", "terraform", "Terraform executable each resumed teardown runs.\n"+
		"Values: a path, or a name looked up on the PATH.\n"+
		"When: when the terraform on your PATH is not the pinned release.")
	f.Duration("bound", DefaultBound, "Time one owner's teardown, direct deletes and readback may take.\n"+
		"Values: a positive Go duration, such as 55m.\n"+
		"When: to give a slow cloud's deletes more time; past it, what remains is reported.")
	f.Bool("dry-run", false, "Decide on every owner and report what reap would take, and list what each VCS\n"+
		"provider's sweep would delete, changing nothing.\n"+
		"Values: true or false.\n"+
		"Default: false.\n"+
		"When: to see what the next scheduled reap would take.")
	return cmd
}
