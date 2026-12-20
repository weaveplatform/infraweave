package lab

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localk3scluster"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// gitBound bounds each git query controls asks.
const gitBound = 2 * time.Minute

// controller runs a platform's failure controls.
type controller interface {
	Run(ctx context.Context) (localk3scluster.Record, error)
}

// cloudController runs the managed cloud platform's failure controls.
type cloudController interface {
	Run(ctx context.Context) (managedcloudplatform.ControlsRecord, error)
}

// cloudControls are the managed cloud platform's controls that base
// configures.
func cloudControls(base managedcloudplatform.Controls) cloudController { return &base }

// clusterControls are the controls of the local-k3s-cluster infrastructure the
// settings c configure.
func clusterControls(c *Config, root string, base localk3scluster.Controls) controller {
	p := localk3scluster.New(c.Run.services(), root)
	cluster, _ := p.Cluster.(*localk3scluster.Cluster)
	base.Platform, base.Cluster = p, cluster
	return &base
}

func newControls(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "controls",
		Short: "Prove a provisioned test infrastructure's failure controls",
		Long: "controls provisions several owners' deployments and proves the failure controls\n" +
			"verify cannot, since they provision and destroy: one owner's records never\n" +
			"reach the other's resources, and cleanup removes each owner alone. It prints the\n" +
			"help of its subcommands: kubernetes proves local-k3s-cluster, and\n" +
			"managed-cloud-platform proves the managed cloud platform on the fake provider.",
		Example: "  infraweave-lab controls kubernetes --directory /tmp/infraweave-lab-controls\n" +
			"  infraweave-lab controls managed-cloud-platform --directory /tmp/cloud-controls",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	kubernetes := &cobra.Command{
		Use:   "kubernetes",
		Short: "Prove local-k3s-cluster's cluster ownership and readiness controls",
		Long: "kubernetes provisions two owners' deployments of the kubernetes-worker-execution\n" +
			"capability profile on local-k3s-cluster into a new or empty --directory and\n" +
			"requires: both verify; a manifest naming the other owner fails attachment; a\n" +
			"cleanup journal naming the other owner\n" +
			"is refused before anything is destroyed; a paused cluster fails verify and,\n" +
			"resumed, the same cluster verifies again; and destroying the first owner, then\n" +
			"cleaning it again, verifies absence while the second still verifies. It destroys\n" +
			"both owners on every exit path, writes controls.json, prints it, and fails naming\n" +
			"the first control that fails.\n\n" +
			"verify reads one deployment; controls kubernetes provisions and destroys two.",
		Example: "  infraweave-lab controls kubernetes --directory /tmp/infraweave-lab-controls",
		Args:    cobra.NoArgs,
		RunE:    func(cmd *cobra.Command, _ []string) error { return t.controlsRun(cmd, "kubernetes-worker-execution") },
	}
	kubernetes.Flags().String("directory", "", "")
	setting(kubernetes, "directory", "run.directory", "Directory to provision both owners' deployments into, one subdirectory each,\n"+
		"with controls.json beside them.\n"+
		"Values: a new or empty directory. One with anything in it is refused, so an\n"+
		"earlier deployment is never adopted.\n"+
		"Default: none; it is required.\n"+
		"When: always.")
	dockerServicesFlags(kubernetes)
	cmd.AddCommand(kubernetes, newCloudControls(t))
	return cmd
}

func newCloudControls(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "managed-cloud-platform",
		Short: "Prove the managed cloud platform's controls on the fake provider",
		Long: "managed-cloud-platform proves, for every hosting environment with a managed cloud\n" +
			"platform, a complete provision, verify, failure and teardown on the fake\n" +
			"provider: the fixture roots stand in for the cloud roots and apply with real\n" +
			"Terraform into a fake cloud directory per worker pool cloud, the runner's\n" +
			"services root starts Dex on Docker behind a loopback tunnel, and onboarding,\n" +
			"kubectl, each cluster's API and the GitHub API are stand-ins on loopback. Into a new or empty --directory,\n" +
			"one subdirectory per hosting environment, it requires in order: preflight\n" +
			"passes, naming every worker pool cloud and the github-app prerequisite ok, and\n" +
			"with the App's webhook leased fails naming the App and provisions nothing; up\n" +
			"and attach verify the manifest and keep the journal in the run-state store; a\n" +
			"journal naming another owner is refused before anything is destroyed; a second\n" +
			"deployment whose last worker pool cloud's cluster root fails fails up, and its\n" +
			"teardown leaves nothing on any cloud; a fresh process given only the first\n" +
			"owner and the store resumes and tears down, offboarding skipped, every readback\n" +
			"empty and the run state gone; and a resource put back under the owner's label\n" +
			"fails a further teardown, which names it. It tears down every deployment on\n" +
			"every exit path, writes controls.json, prints it, and fails naming the first\n" +
			"control that fails. It reaches no cloud and needs no secret. Its down\n" +
			"subcommand takes down the runner services a cancelled run left.",
		Example: "  infraweave-lab controls managed-cloud-platform --directory /tmp/cloud-controls\n" +
			"  infraweave-lab controls managed-cloud-platform down --directory /tmp/cloud-controls",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return t.cloudControlsRun(cmd) },
	}
	cmd.Flags().String("directory", "", "")
	setting(cmd, "directory", "run.directory", "Directory to provision every hosting environment's deployments into, one\n"+
		"subdirectory each, with controls.json beside them.\n"+
		"Values: a new or empty directory. One with anything in it is refused, so an\n"+
		"earlier deployment is never adopted.\n"+
		"Default: none; it is required.\n"+
		"When: always.")
	dockerServicesFlags(cmd)
	cmd.AddCommand(newCloudControlsDown(t))
	return cmd
}

func newCloudControlsDown(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "down",
		Short: "Take down the runner services a managed-cloud-platform controls run left",
		Long: "down finds every journal, deployment.json, below --directory and takes down each\n" +
			"one that is not of kind managed-cloud-platform, as down --directory does: the\n" +
			"runner's services, such as Dex on Docker, that a cancelled controls run left. It\n" +
			"leaves every managed-cloud-platform journal and names it, since that journal's\n" +
			"teardown reaches its clouds' real providers, and its fake clouds are files below\n" +
			"the directory. It prints each directory it takes down or leaves and each\n" +
			"cleanup.json, takes down every other journal after one fails, and fails naming\n" +
			"each teardown that failed. A --directory that does not exist holds no deployment.",
		Example: "  infraweave-lab controls managed-cloud-platform down --directory /tmp/cloud-controls",
		Args:    cobra.NoArgs,
		RunE:    func(cmd *cobra.Command, _ []string) error { return t.cloudControlsDown(cmd) },
	}
	cmd.Flags().String("directory", "", "")
	setting(cmd, "directory", "run.directory", "Directory a controls managed-cloud-platform run provisioned into.\n"+
		"Values: a directory, searched at every depth for deployment.json.\n"+
		"Default: none; it is required.\n"+
		"When: always, after the controls, even when they were cancelled.")
	dockerServicesFlags(cmd)
	return cmd
}

// cloudControlsDown takes down every journal below the directory cmd
// names that is not a managed cloud platform's, and leaves those.
func (t tools) cloudControlsDown(cmd *cobra.Command) error {
	c, err := load(cmd)
	if err != nil {
		return err
	}
	if c.Run.Directory == "" {
		return fmt.Errorf("%w: --directory is required", ErrDeployment)
	}
	var journals []string
	err = filepath.WalkDir(c.Run.Directory, func(path string, d fs.DirEntry, err error) error {
		switch {
		case path == c.Run.Directory && errors.Is(err, fs.ErrNotExist):
			return fs.SkipAll
		case err != nil:
			return err
		case !d.IsDir() && d.Name() == journal.File:
			journals = append(journals, filepath.Dir(path))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	out := cmd.OutOrStdout()
	if len(journals) == 0 {
		_, _ = fmt.Fprintf(out, "no deployment below %s\n", c.Run.Directory)
		return nil
	}
	var failed error
	for _, dir := range journals {
		j, err := journal.Read(dir)
		if err == nil && j.Kind == journal.KindManagedCloudPlatform {
			_, _ = fmt.Fprintf(out, "leaves %s: its managed-cloud-platform journal's teardown reaches the clouds' real providers\n", dir)
			continue
		}
		if err == nil {
			_, _ = fmt.Fprintf(out, "takes down %s\n", dir)
			each := *c
			each.Run.Directory = dir
			var p remover
			var r testinfrastructure.Run
			if p, r, err = t.deployed(cmd, &each); err == nil {
				var cleanup journal.Cleanup
				cleanup, err = p.Down(cmd.Context(), r)
				_ = printJSON(cmd, cleanup)
			}
		}
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("%s: %w", dir, err))
		}
	}
	if failed != nil {
		return fmt.Errorf("down: %w", failed)
	}
	return nil
}

func (t tools) cloudControlsRun(cmd *cobra.Command) error {
	c, err := load(cmd)
	if err != nil {
		return err
	}
	if c.Run.Directory == "" {
		return fmt.Errorf("%w: --directory is required", ErrDeployment)
	}
	root, err := repositoryRoot(t.dir)
	if err != nil {
		return err
	}
	base := managedcloudplatform.Controls{
		Root: root, Terraform: c.Run.Terraform, Docker: c.Run.Docker, Commands: t.commands,
		Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{}),
	}
	if base.Directory, err = runDirectory(root, c.Run.Directory, capabilityprofile.Definition{}); err != nil {
		return err
	}
	controls := t.cloudControls
	if controls == nil {
		controls = cloudControls
	}
	record, err := controls(base).Run(cmd.Context())
	if perr := printJSON(cmd, record); err == nil {
		err = perr
	}
	if err != nil {
		return fmt.Errorf("controls: %w", err)
	}
	return nil
}

func (t tools) controlsRun(cmd *cobra.Command, name string) error {
	c, err := load(cmd)
	if err != nil {
		return err
	}
	if c.Run.Directory == "" {
		return fmt.Errorf("%w: --directory is required", ErrDeployment)
	}
	cat, err := capabilityprofile.Load()
	if err != nil {
		return fmt.Errorf("capability profile files: %w", err)
	}
	s, err := cat.Definition(capabilityprofile.HostingEnvironmentLocalMachine, name)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	if s.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureLocalK3sCluster {
		return fmt.Errorf(
			"%w: capability profile %s is on %s, and controls prove %s",
			ErrDeployment,
			s.ID(),
			s.ProvisionedTestInfrastructure,
			capabilityprofile.InfrastructureLocalK3sCluster,
		)
	}
	root, err := repositoryRoot(t.dir)
	if err != nil {
		return err
	}
	base := localk3scluster.Controls{Suite: s, Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{})}
	if base.Directory, err = runDirectory(root, c.Run.Directory, s); err != nil {
		return err
	}
	if base.Revision, base.Dirty, err = t.revision(cmd.Context(), root); err != nil {
		return err
	}
	record, err := t.controls(c, root, base).Run(cmd.Context())
	if perr := printJSON(cmd, record); err == nil {
		err = perr
	}
	if err != nil {
		return fmt.Errorf("controls: %w", err)
	}
	return nil
}

// revision is the checked-out commit and whether the working tree differs
// from it.
func (t tools) revision(ctx context.Context, root string) (string, bool, error) {
	var head, status bytes.Buffer
	for _, q := range []struct {
		args []string
		out  *bytes.Buffer
	}{{[]string{"-C", root, "rev-parse", "HEAD"}, &head}, {[]string{"-C", root, "status", "--porcelain"}, &status}} {
		if err := command.Run(ctx, t.commands, command.Spec{Path: t.git, Args: q.args, Stdout: q.out, Bound: gitBound}); err != nil {
			return "", false, fmt.Errorf("%w: git %s: %w", ErrDeployment, strings.Join(q.args[2:], " "), err)
		}
	}
	return strings.TrimSpace(head.String()), strings.TrimSpace(status.String()) != "", nil
}
