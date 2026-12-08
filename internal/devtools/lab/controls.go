package lab

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localk3scluster"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// gitBound bounds each git query controls asks.
const gitBound = 2 * time.Minute

// controller runs a platform's failure controls.
type controller interface {
	Run(ctx context.Context) (localk3scluster.Record, error)
}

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
		Short: "Prove a platform's two-owner failure controls",
		Long: "controls provisions two owners' deployments of a suite and proves the failure\n" +
			"controls verify cannot, since they provision and destroy: one owner's records\n" +
			"never reach the other's resources, and cleanup removes each owner alone. It\n" +
			"prints the help of kubernetes, the one platform with such controls.",
		Example: "  infraweave-lab controls kubernetes --directory /tmp/lab-controls",
		Args:    cobra.NoArgs,
		RunE:    func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	kubernetes := &cobra.Command{
		Use:   "kubernetes",
		Short: "Prove the kubernetes suite's cluster ownership and readiness controls",
		Long: "kubernetes provisions two owners' deployments of the kubernetes suite on\n" +
			"local-k3s-cluster into a new or empty --directory and requires: both verify; a manifest\n" +
			"naming the other owner fails attachment; a cleanup journal naming the other owner\n" +
			"is refused before anything is destroyed; a paused cluster fails verify and,\n" +
			"resumed, the same cluster verifies again; and destroying the first owner, then\n" +
			"cleaning it again, verifies absence while the second still verifies. It destroys\n" +
			"both owners on every exit path, writes controls.json, prints it, and fails naming\n" +
			"the first control that fails.\n\n" +
			"verify reads one deployment; controls kubernetes provisions and destroys two.",
		Example: "  infraweave-lab controls kubernetes --directory /tmp/lab-controls",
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
	cmd.AddCommand(kubernetes)
	return cmd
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
		return fmt.Errorf("%w: suite %s is on %s, and controls prove %s", ErrDeployment, s.ID(), s.ProvisionedTestInfrastructure, capabilityprofile.InfrastructureLocalK3sCluster)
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
