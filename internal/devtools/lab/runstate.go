package lab

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// ErrRunState is returned for a managed-cloud-platform run without a
// run-state store.
var ErrRunState = errors.New("run state")

// DefaultRunStateRegion is the region of the state bucket when
// --run-state-region names none.
const DefaultRunStateRegion = "eu-north-1"

// runStateFlags adds the run-state store's settings to cmd.
func runStateFlags(cmd *cobra.Command) {
	cmd.Flags().String("run-state", "", "")
	setting(cmd, "run-state", "run.run-state",
		"Run-state store a managed-cloud-platform run keeps its journal, each stage's\n"+
			"variables and the state of a stage on the local backend in, below\n"+
			"runs/<owner>/, so a fresh process can clean the run up; other infrastructures\n"+
			"ignore it.\n"+
			"Values: s3://<bucket>, the state bucket, whose S3 backend then keeps each stage's\n"+
			"state; or file:///<absolute directory>, a directory store whose stages stay on\n"+
			"the local backend.\n"+
			"Default: none; a managed-cloud-platform run fails without it. No bucket is\n"+
			"built in.\n"+
			"When: on every managed-cloud-platform run, naming bootstrap.yaml's state.bucket.")
	cmd.Flags().String("run-state-role", "", "")
	setting(cmd, "run-state-role", "run.run-state-role",
		"IAM role the S3 run-state store and each stage's S3 backend assume from the\n"+
			"run's credentials; a file:// store ignores it.\n"+
			"Values: an IAM role ARN, such as WORKERS_AWS_RUN_STATE_ROLE's.\n"+
			"Default: none; the run's own credentials reach the bucket.\n"+
			"When: in CI, where only the run-state role reaches the bucket's runs/ prefix.")
	cmd.Flags().String("run-state-region", DefaultRunStateRegion, "")
	setting(cmd, "run-state-region", "run.run-state-region",
		"AWS region of the S3 run-state store's bucket; a file:// store ignores it.\n"+
			"Values: an AWS region name.\n"+
			"When: when the state bucket lives in another region.")
}

// checkRunState refuses a managed-cloud-platform run without a run-state
// store, and a run-state setting Open would refuse, before anything is
// provisioned.
func checkRunState(platform capabilityprofile.Infrastructure, s RunSettings) error {
	if s.RunState == "" {
		if platform == capabilityprofile.InfrastructureManagedCloudPlatform {
			return fmt.Errorf("%w: --run-state is required for %s", ErrRunState, platform)
		}
		return nil
	}
	return runstate.CheckURI(s.RunState, s.RunStateRole, s.RunStateRegion) //nolint:wrapcheck // the caller names the command
}
