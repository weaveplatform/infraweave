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
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kubecluster"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// gitBound bounds each git query controls asks.
const gitBound = 2 * time.Minute

// controller runs a platform's failure controls.
type controller interface {
	Run(ctx context.Context) (kubecluster.Record, error)
}

// clusterControls are the controls of the kubecluster platform the
// settings c configure.
func clusterControls(c *Config, root string, base kubecluster.Controls) controller {
	p := kubecluster.New(c.Run.services(), root)
	cluster, _ := p.Cluster.(*kubecluster.Cluster)
	base.Platform, base.Cluster = p, cluster
	return &base
}

func newControls(t tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "controls <suite>",
		Short: "Prove a cluster suite's ownership and readiness failure controls on two deployments",
		Long: "controls provisions two owners' deployments of a suite on platform kubecluster\n" +
			"into a new or empty --directory and requires: both verify; a manifest naming the\n" +
			"other owner fails attachment; a cleanup journal naming the other owner is refused\n" +
			"before anything is destroyed; a paused cluster fails verify and, resumed, the same\n" +
			"cluster verifies again; and destroying the first owner, then cleaning it again,\n" +
			"verifies absence while the second still verifies. It destroys both owners on every\n" +
			"exit path and writes controls.json.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return t.controlsRun(cmd, args[0]) },
	}
	cmd.Flags().String("directory", "", "")
	setting(cmd, "directory", "run.directory", "new or empty directory for both deployments (required)")
	dockerServicesFlags(cmd)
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
	cat, err := suite.Load()
	if err != nil {
		return fmt.Errorf("suite files: %w", err)
	}
	s, err := cat.Suite(name)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	if s.Platform != suite.PlatformKubeCluster {
		return fmt.Errorf("%w: suite %s is on platform %s, and controls prove platform %s", ErrDeployment, s.Name, s.Platform, suite.PlatformKubeCluster)
	}
	root, err := repositoryRoot(t.dir)
	if err != nil {
		return err
	}
	base := kubecluster.Controls{Suite: s, Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{})}
	if base.Directory, err = runDirectory(root, c.Run.Directory, s.Name); err != nil {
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
