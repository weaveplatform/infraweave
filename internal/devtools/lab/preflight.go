package lab

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// ErrPreflightCommand is returned when preflight cannot start a review.
var ErrPreflightCommand = errors.New("infraweave-lab preflight")

func newPreflight(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "preflight",
		Short: "Check everything a cloud run needs before a reviewer approves it",
		Long: "preflight checks a run of managed-cloud-platform on the hosting environment\n" +
			"--hosting-environment names before anything billable is applied: every root's\n" +
			"committed versions.tf and .terraform.lock.hcl, the pinned Terraform, every cloud\n" +
			"provider's tools, each worker pool cloud's inputs, credentials, vCPU quota and\n" +
			"cluster, the release pins, the run state store, the lab zone, and what the run\n" +
			"needs outside the clouds: the lab GitHub App of the hosting environment, installed\n" +
			"for every repository with its webhook parked, and the gitlab.com token where a\n" +
			"selected capability profile uses it. It reports every problem at once and never\n" +
			"skips a cloud, writes review.json, redacted, to a new or empty --directory and\n" +
			"prints it, and exits non-zero on any problem. It mints an owner for the derived\n" +
			"names and prints it; a later run mints its own.\n\n" +
			"preflight applies nothing and parks no webhook.",
		Example: "  infraweave-lab preflight --hosting-environment aws --directory /tmp/lab-review \\\n" +
			"    --cloud-inputs aws=/secure/aws.json,azure=/secure/azure.json,gcp=/secure/gcp.json \\\n" +
			"    --worker-artifacts /tmp/worker-artifacts.json \\\n" +
			"    --server-image ghcr.io/weaveplatform/infraweave@sha256:<digest>",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return t.preflight(cmd) },
	}
	selectorFlags(cmd, []string{flagHostingEnvironment}, flagHostingEnvironment)
	hosting := cmd.Flags().Lookup(flagHostingEnvironment)
	hosting.Usage = strings.Replace(hosting.Usage, selectorWhen[flagHostingEnvironment],
		"When: always; a hosting environment whose environment.yaml has a managed cloud\nplatform.", 1)
	cmd.Flags().StringSlice("capability-profile", nil, "")
	setting(cmd, "capability-profile", "run.capability-profiles",
		"Capability profile of the hosting environment's managed cloud platform the run\n"+
			"selects, which decides the prerequisites outside the clouds it needs.\n"+
			"Values: a name the hosting environment's environment.yaml lists under\n"+
			"capabilityProfiles, repeated or comma separated.\n"+
			"Default: none; the run selects every listed capability profile and needs every\n"+
			"prerequisite.\n"+
			"When: to review a run of some of the capability profiles alone.")
	cmd.Flags().String("directory", "", "")
	setting(cmd, "directory", "run.directory", "Directory preflight writes review.json to.\n"+
		"Values: a new or empty directory.\n"+
		"Default: none; it is required.\n"+
		"When: always; the workflow uploads review.json for the reviewer.")
	cmd.Flags().Int("job-timeout-minutes", 0, "")
	setting(cmd, "job-timeout-minutes", "run.job-timeout-minutes",
		"Timeout of the CI job that runs the cloud run, in minutes.\n"+
			"Values: a whole number of minutes.\n"+
			"Default: 0, no timeout is stated.\n"+
			"When: in the managed-cloud-platform workflow, naming the job's timeout-minutes.")
	cloudRunFlags(cmd)
	return cmd
}

// preflight reviews a cloud run and prints review.json.
func (t tools) preflight(cmd *cobra.Command) error {
	cat, c, err := catalog(cmd)
	if err != nil {
		return err
	}
	if c.Run.Directory == "" {
		return fmt.Errorf("%w: --directory is required", ErrPreflightCommand)
	}
	env, err := cat.Environment(c.Run.HostingEnvironment)
	if err != nil || env.ManagedCloudPlatform == nil {
		var clouds []string
		for _, name := range capabilityprofile.HostingEnvironments {
			if e, err := cat.Environment(name); err == nil && e.ManagedCloudPlatform != nil {
				clouds = append(clouds, name)
			}
		}
		return fmt.Errorf("%w: --%s %q is none of the hosting environments with a managed cloud platform: %s",
			ErrPreflightCommand, flagHostingEnvironment, c.Run.HostingEnvironment, strings.Join(clouds, ", "))
	}
	for _, name := range c.Run.CapabilityProfiles {
		if !slices.Contains(env.ManagedCloudPlatform.CapabilityProfiles, name) {
			return fmt.Errorf("%w: --capability-profile %q is none of %s's managed cloud platform capability profiles: %s",
				ErrPreflightCommand, name, env.Name, strings.Join(env.ManagedCloudPlatform.CapabilityProfiles, ", "))
		}
	}
	root, err := repositoryRoot(t.dir)
	if err != nil {
		return err
	}
	dir, err := runDirectory(root, c.Run.Directory, capabilityprofile.Definition{})
	if err != nil {
		return err
	}
	owner := journal.NewOwner()
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "preflight owner %s\n", owner)
	providers := &provider.Registry{}
	if t.cloudProviders != nil {
		providers = t.cloudProviders()
	}
	p := &managedcloudplatform.Platform{
		Root: root, Terraform: c.Run.Terraform, Commands: t.commands, Git: t.git, Providers: providers,
		Settings: managedcloudplatform.Settings{
			CloudInputs: c.Run.CloudInputs, WorkerArtifacts: c.Run.WorkerArtifacts, ServerImage: c.Run.ServerImage,
			JobTimeoutMinutes: c.Run.JobTimeoutMinutes, CapabilityProfiles: c.Run.CapabilityProfiles,
		},
	}
	r := testinfrastructure.Run{
		Suite:    capabilityprofile.Definition{HostingEnvironment: env.Name},
		Platform: capabilityprofile.InfrastructureManagedCloudPlatform, Directory: dir, Owner: owner,
		Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{}),
	}
	_, failed := p.Preflight(cmd.Context(), r)
	review, err := os.ReadFile(filepath.Join(dir, managedcloudplatform.ReviewFile)) //nolint:gosec // the run directory preflight wrote
	if err != nil {
		return errors.Join(failed, fmt.Errorf("%w: read %s: %w", ErrPreflightCommand, managedcloudplatform.ReviewFile, err))
	}
	_, _ = cmd.OutOrStdout().Write(review)
	return failed //nolint:wrapcheck // ErrPreflight states the number of problems
}
