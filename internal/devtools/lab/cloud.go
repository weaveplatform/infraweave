package lab

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/aws"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/google"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

const (
	defaultStateBucket = "infraweave-lab-tfstate"
	defaultStateRegion = "eu-north-1"
)

func managedCloud(on suite.Platform) bool {
	return on == suite.PlatformAWS || on == suite.PlatformAzure || on == suite.PlatformGoogle || on == suite.PlatformMulticloud
}

func cloudStateFlags(cmd *cobra.Command) {
	cmd.Flags().String("state-bucket", defaultStateBucket, "")
	setting(cmd, "state-bucket", "run.state-bucket", "Bucket holding private cloud run state and recovery records.\n"+
		"Values: an S3 bucket name.\nDefault: "+defaultStateBucket+".\nWhen: for cloud suite runs and their cleanup.")
	cmd.Flags().String("state-region", defaultStateRegion, "")
	setting(cmd, "state-region", "run.state-region", "Region of the private cloud run state bucket.\n"+
		"Values: an AWS region.\nDefault: "+defaultStateRegion+".\nWhen: for cloud suite runs and their cleanup.")
	cmd.Flags().String("state-profile", "infraweave-lab", "")
	setting(cmd, "state-profile", "run.state-profile", "AWS profile scoped to the cloud suite run state.\n"+
		"Values: a named AWS profile.\nDefault: infraweave-lab.\nWhen: use the workflow state profile in CI.")
	cmd.Flags().String("owner", "", "")
	setting(cmd, "owner", "run.owner", "Cloud run owner, also used to find the remote recovery record.\n"+
		"Values: iw-lab- followed by 32 lower-case hexadecimal digits.\n"+
		"Default: run generates an owner. Down reads it from the local receipt.\n"+
		"When: CI keeps the owner across runner loss. Supply it to down from a replacement runner.")
}

func cloudRunFlags(cmd *cobra.Command) {
	cloudStateFlags(cmd)
	cmd.Flags().String("cloud", "", "")
	setting(cmd, "cloud", "run.cloud", "Cloud to exercise in an object-store or KEK suite.\n"+
		"Values: aws, azure or google.\nDefault: inferred from one --cloud-inputs entry.\n"+
		"When: for an objectstore-cloud or kek-cloud run.")
	cmd.Flags().StringSlice("cloud-inputs", nil, "")
	setting(cmd, "cloud-inputs", "run.cloud-inputs", "Private Terraform inputs for the selected clouds.\n"+
		"Values: cloud=/absolute/path.json per cloud, as repeated flags or a comma-separated list.\n"+
		"Default: none.\nWhen: for each cloud in a cloud suite.")
	cmd.Flags().String("worker-artifacts", "", "")
	setting(cmd, "worker-artifacts", "run.worker-artifacts", "Published worker artifacts for this cloud worker run.\n"+
		"Values: path to worker-artifacts.json.\nDefault: none.\nWhen: for every cloud worker suite.")
	cmd.Flags().String("server-image", "", "")
	setting(cmd, "server-image", "run.server-image", "Published server image for this cloud worker run.\n"+
		"Values: path to server-image.json.\nDefault: none.\nWhen: for every cloud worker suite.")
}

func (t tools) workerPlatform(c *Config, repository string) (*cloudplatform.Platform, error) {
	paths := make(map[string]string, len(c.Run.CloudInputs))
	for _, entry := range c.Run.CloudInputs {
		name, path, ok := strings.Cut(entry, "=")
		if !ok || !slices.Contains(suite.Clouds, name) || path == "" {
			return nil, fmt.Errorf("%w: --cloud-inputs requires cloud=/absolute/path.json", ErrRun)
		}
		if _, exists := paths[name]; exists {
			return nil, fmt.Errorf("%w: --cloud-inputs names the same cloud twice", ErrRun)
		}
		paths[name] = path
	}
	providers := map[string]cloudplatform.WorkerProvider{
		string(suite.PlatformAWS):    aws.Provider{Runner: t.commands},
		string(suite.PlatformAzure):  azure.Provider{Runner: t.commands},
		string(suite.PlatformGoogle): google.Provider{Runner: t.commands},
	}
	local := dockerservices.New(c.Run.services(), repository)
	local.Runner = t.commands
	settings := cloudplatform.Settings{
		Repository: repository, Git: t.git, WorkerArtifacts: c.Run.WorkerArtifacts, ServerImage: c.Run.ServerImage,
		State:  runstate.Settings{Bucket: c.Run.StateBucket, Region: c.Run.StateRegion, Profile: c.Run.StateProfile},
		Inputs: paths, Providers: providers, Local: local, Runner: t.commands,
	}
	return cloudplatform.New(settings), nil
}

func (t tools) workerRecovery(
	c *Config, root, directory string, j *journal.Deployment, progress *evidence.Progress, worker *cloudplatform.Platform,
) (platform.Platform, platform.Run, error) {
	catalog, err := suite.Load()
	if err != nil {
		return nil, platform.Run{}, fmt.Errorf("load the worker suites: %w", err)
	}
	selected, err := catalog.Suite(j.Suite)
	if err != nil || !managedCloud(selected.Platform) || string(selected.Platform) != j.Platform {
		return nil, platform.Run{}, fmt.Errorf("%w: the journal of kind %s must name its worker suite and platform", ErrDeployment, j.Kind)
	}
	if worker == nil {
		worker, err = t.workerPlatform(c, root)
		if err != nil {
			return nil, platform.Run{}, err
		}
	}
	r := platform.Run{
		Suite: selected, Platform: selected.Platform, Directory: directory, Owner: j.Owner, Revision: j.Revision, Progress: progress,
	}
	return worker, r, nil
}
